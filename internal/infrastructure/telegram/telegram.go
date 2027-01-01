package telegram

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	app "github.com/LESdylan/automate/internal/application"
)

const (
	defaultBaseURL      = "https://api.telegram.org"
	defaultTimeout      = 10 * time.Second
	defaultMaxBodyBytes = 8 << 20
	idleConnTimeout     = 90 * time.Second
	maxTextRunes        = 4096
	maxButtonRows       = 8
	maxButtonsPerRow    = 3
	maxCallbackBytes    = 64
	maxUpdateLimit      = 100
)

type Config struct {
	BaseURL      string
	Token        string
	Timeout      time.Duration
	MaxBodyBytes int64
	HTTPClient   *http.Client
}

type Client struct {
	cfg        Config
	httpClient *http.Client
}

var _ app.Messenger = (*Client)(nil)

func New(cfg Config) (*Client, error) {
	if cfg.Token == "" || strings.ContainsAny(cfg.Token, "/\\?# \t\r\n") {
		return nil, errors.New("telegram: invalid bot token")
	}
	if cfg.Timeout < 0 || cfg.MaxBodyBytes < 0 {
		return nil, errors.New("telegram: negative limit")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultBaseURL
	}
	base, err := url.Parse(cfg.BaseURL)
	if err != nil || !base.IsAbs() || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" ||
		base.Scheme != "https" && base.Scheme != "http" {
		return nil, errors.New("telegram: invalid base URL")
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.Timeout == 0 {
		cfg.Timeout = defaultTimeout
	}
	if cfg.MaxBodyBytes == 0 {
		cfg.MaxBodyBytes = defaultMaxBodyBytes
	}
	client := &http.Client{Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: cfg.Timeout}).DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   cfg.Timeout,
		ResponseHeaderTimeout: cfg.Timeout,
		IdleConnTimeout:       idleConnTimeout,
	}}
	if cfg.HTTPClient != nil {
		override := *cfg.HTTPClient
		client = &override
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{cfg: cfg, httpClient: client}, nil
}

func Escape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	return strings.ReplaceAll(s, ">", "&gt;")
}

func Link(href, text string) string {
	return `<a href="` + strings.ReplaceAll(Escape(href), `"`, "&quot;") + `">` + Escape(text) + `</a>`
}

func (c *Client) Send(ctx context.Context, m app.Message) error {
	if err := validateMessage(m); err != nil {
		return err
	}
	preview := map[string]any{"is_disabled": true}
	if m.PreviewURL != "" {
		preview = map[string]any{
			"url":                m.PreviewURL,
			"prefer_large_media": true,
			"show_above_text":    true,
		}
	}
	body := map[string]any{
		"chat_id":              m.ChatID,
		"text":                 m.Text,
		"parse_mode":           "HTML",
		"link_preview_options": preview,
	}
	if len(m.Buttons) > 0 {
		rows := make([][]map[string]string, 0, len(m.Buttons))
		for _, row := range m.Buttons {
			buttons := make([]map[string]string, 0, len(row))
			for _, b := range row {
				button := map[string]string{"text": b.Text}
				if b.URL != "" {
					button["url"] = b.URL
				} else {
					button["callback_data"] = b.Data
				}
				buttons = append(buttons, button)
			}
			rows = append(rows, buttons)
		}
		body["reply_markup"] = map[string]any{"inline_keyboard": rows}
	}
	_, err := c.call(ctx, "sendMessage", body)
	return err
}

func (c *Client) Poll(ctx context.Context, offset int64, limit int) ([]app.Update, error) {
	if limit < 1 || limit > maxUpdateLimit {
		return nil, invalid("getUpdates", "limit must be between 1 and 100")
	}
	result, err := c.call(ctx, "getUpdates", map[string]any{
		"offset":          offset,
		"limit":           limit,
		"timeout":         0,
		"allowed_updates": allowedUpdates(),
	})
	if err != nil {
		return nil, err
	}
	var updates []apiUpdate
	if err := json.Unmarshal(result, &updates); err != nil {
		return nil, &Error{Method: "getUpdates", Description: "malformed updates", Err: err, uncertain: true}
	}
	var out []app.Update
	for _, u := range updates {
		out = append(out, u.mapping())
	}
	slices.SortFunc(out, func(a, b app.Update) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

func (c *Client) Acknowledge(ctx context.Context, callbackID, text string) error {
	if callbackID == "" {
		return invalid("answerCallbackQuery", "callback query id is empty")
	}
	_, err := c.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": callbackID, "text": text})
	return err
}

func allowedUpdates() []string { return []string{"message", "callback_query"} }

func (c *Client) endpoint(method string) string {
	return c.cfg.BaseURL + "/bot" + c.cfg.Token + "/" + method
}

func (c *Client) call(ctx context.Context, method string, body any) (json.RawMessage, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, &Error{Method: method, Description: "encode request", Err: err, invalid: true}
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	resp, err := c.doRequest(ctx, method, payload)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return c.readResponse(method, resp)
}

func (c *Client) doRequest(ctx context.Context, method string, payload []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(method), bytes.NewReader(payload))
	if err != nil {
		return nil, &Error{Method: method, Err: c.safeCause(err), invalid: true}
	}
	req.Header.Set("Content-Type", "application/json")
	var sent atomic.Bool
	req.Body = &trackedBody{ReadCloser: req.Body, sent: &sent}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, &Error{Method: method, Err: c.safeCause(err), uncertain: sent.Load()}
	}
	return resp, nil
}

func (c *Client) readResponse(method string, resp *http.Response) (json.RawMessage, error) {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, &Error{Method: method, Code: resp.StatusCode, Description: "redirect not followed"}
	}
	limit := c.cfg.MaxBodyBytes
	if limit < math.MaxInt64 {
		limit++
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, &Error{Method: method, Code: resp.StatusCode, Err: c.safeCause(err), uncertain: true}
	}
	if int64(len(raw)) > c.cfg.MaxBodyBytes {
		return nil, &Error{Method: method, Code: resp.StatusCode, Description: "response exceeds the body cap", uncertain: true}
	}
	return c.decodeEnvelope(method, resp.StatusCode, raw)
}

func (c *Client) decodeEnvelope(method string, status int, raw []byte) (json.RawMessage, error) {
	var envelope apiResponse
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.OK == nil {
		if status >= 200 && status < 300 {
			return nil, &Error{Method: method, Code: status, Description: "malformed response", uncertain: true}
		}
		return nil, &Error{Method: method, Code: status, Description: "unexpected response"}
	}
	if !*envelope.OK {
		code := envelope.ErrorCode
		if code == 0 {
			code = status
		}
		return nil, &Error{
			Method:      method,
			Code:        code,
			Description: c.redact(envelope.Description),
			RetryAfter:  retryDelay(envelope.Parameters.RetryAfter),
		}
	}
	return envelope.Result, nil
}

func CheckHTML(text string) error {
	for {
		_, after, found := strings.Cut(text, "<")
		if !found {
			return nil
		}
		name := strings.TrimPrefix(after, "/")
		end := strings.IndexAny(name, " >")
		if end < 0 || !supportedTag(name[:end]) {
			return invalid("sendMessage", "text has a < that does not open a supported tag")
		}
		text = after
	}
}

func supportedTag(name string) bool {
	switch name {
	case "a", "b", "blockquote", "code", "del", "em", "i", "ins", "pre", "s", "span", "strike", "strong", "tg-emoji", "tg-spoiler", "tg-time", "u":
		return true
	}
	return false
}

func validateMessage(m app.Message) error {
	switch {
	case m.Text == "":
		return invalid("sendMessage", "text is empty")
	case utf8.RuneCountInString(m.Text) > maxTextRunes:
		return invalid("sendMessage", "text is longer than 4096 characters")
	case len(m.Buttons) > maxButtonRows:
		return invalid("sendMessage", "more than 8 button rows")
	}
	if err := CheckHTML(m.Text); err != nil {
		return err
	}
	for _, row := range m.Buttons {
		if err := validateButtonRow(row); err != nil {
			return err
		}
	}
	return nil
}

func validateButtonRow(row []app.Button) error {
	if len(row) > maxButtonsPerRow {
		return invalid("sendMessage", "more than 3 buttons in a row")
	}
	for _, b := range row {
		if err := validateButton(b); err != nil {
			return err
		}
	}
	return nil
}

func validateButton(b app.Button) error {
	if (b.URL == "") == (b.Data == "") {
		return invalid("sendMessage", "button needs exactly one of url and callback data")
	}
	if len(b.Data) > maxCallbackBytes {
		return invalid("sendMessage", "callback data is longer than 64 bytes")
	}
	if b.URL == "" {
		return nil
	}
	target, err := url.Parse(b.URL)
	if err != nil || !target.IsAbs() || target.Host == "" || target.Scheme != "https" && target.Scheme != "http" {
		return invalid("sendMessage", "button url must be an absolute http or https url")
	}
	return nil
}

type trackedBody struct {
	io.ReadCloser
	sent *atomic.Bool
}

func (b *trackedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.sent.Store(true)
	}
	return n, err
}

type apiResponse struct {
	OK          *bool           `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  struct {
		RetryAfter int64 `json:"retry_after"`
	} `json:"parameters"`
}

type apiUser struct {
	ID int64 `json:"id"`
}

type apiChat struct {
	ID int64 `json:"id"`
}

type apiMessage struct {
	MessageID int64    `json:"message_id"`
	Text      string   `json:"text"`
	From      *apiUser `json:"from"`
	Chat      *apiChat `json:"chat"`
}

type apiCallback struct {
	ID      string      `json:"id"`
	Data    string      `json:"data"`
	From    *apiUser    `json:"from"`
	Message *apiMessage `json:"message"`
}

type apiUpdate struct {
	UpdateID int64        `json:"update_id"`
	Message  *apiMessage  `json:"message"`
	Callback *apiCallback `json:"callback_query"`
}

func (u apiUpdate) mapping() app.Update {
	out := app.Update{ID: u.UpdateID}
	switch {
	case u.Message != nil:
		out.Text, out.MessageID = u.Message.Text, u.Message.MessageID
		if u.Message.From != nil {
			out.UserID = u.Message.From.ID
		}
		if u.Message.Chat != nil {
			out.ChatID = u.Message.Chat.ID
		}
	case u.Callback != nil:
		out.Callback, out.CallbackID = u.Callback.Data, u.Callback.ID
		if u.Callback.From != nil {
			out.UserID = u.Callback.From.ID
		}
		if u.Callback.Message != nil {
			out.MessageID = u.Callback.Message.MessageID
			if u.Callback.Message.Chat != nil {
				out.ChatID = u.Callback.Message.Chat.ID
			}
		}
	}
	return out
}
