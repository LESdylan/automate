package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
)

const testToken = "1234567:TEST-TOKEN-abcdef"

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type recorded struct {
	method string
	path   string
	header http.Header
	body   map[string]any
}

type recorder struct {
	mu   sync.Mutex
	seen []recorded
}

func (r *recorder) add(v recorded) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, v)
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.seen)
}

func (r *recorder) last(t *testing.T) recorded {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.seen) == 0 {
		t.Fatal("no request recorded")
	}
	return r.seen[len(r.seen)-1]
}

func newServer(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func newClient(t *testing.T, cfg Config) *Client {
	t.Helper()
	if cfg.Token == "" {
		cfg.Token = testToken
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func serverClient(t *testing.T, cfg Config, h http.HandlerFunc) (*Client, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		rec.add(recorded{method: r.Method, path: r.URL.Path, header: r.Header.Clone(), body: body})
		h(w, r)
	})
	cfg.BaseURL = srv.URL
	return newClient(t, cfg), rec
}

func okHandler(result string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"result":`+result+`}`)
	}
}

func errorOf(t *testing.T, err error) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("error is not a telegram.Error: %v", err)
	}
	return e
}

func TestNew(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cfg     Config
		want    Config
		wantErr bool
	}{
		{name: "defaults", cfg: Config{Token: testToken}, want: Config{BaseURL: "https://api.telegram.org", Token: testToken, Timeout: 10 * time.Second, MaxBodyBytes: 8 << 20}},
		{name: "explicit", cfg: Config{BaseURL: "https://example.org/", Token: testToken, Timeout: time.Second, MaxBodyBytes: 64}, want: Config{BaseURL: "https://example.org", Token: testToken, Timeout: time.Second, MaxBodyBytes: 64}},
		{name: "empty token", cfg: Config{}, wantErr: true},
		{name: "token with slash", cfg: Config{Token: "123:abc/def"}, wantErr: true},
		{name: "token with space", cfg: Config{Token: "123:abc def"}, wantErr: true},
		{name: "relative base", cfg: Config{Token: testToken, BaseURL: "/bot"}, wantErr: true},
		{name: "base without host", cfg: Config{Token: testToken, BaseURL: "https:example.org"}, wantErr: true},
		{name: "base scheme", cfg: Config{Token: testToken, BaseURL: "ftp://example.org"}, wantErr: true},
		{name: "base with credentials", cfg: Config{Token: testToken, BaseURL: "https://user@example.org"}, wantErr: true},
		{name: "base with query", cfg: Config{Token: testToken, BaseURL: "https://example.org?a=1"}, wantErr: true},
		{name: "negative timeout", cfg: Config{Token: testToken, Timeout: -time.Second}, wantErr: true},
		{name: "negative cap", cfg: Config{Token: testToken, MaxBodyBytes: -1}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertNewClient(t, tc.cfg, tc.want, tc.wantErr)
		})
	}
}

func assertNewClient(t *testing.T, cfg, want Config, wantErr bool) {
	t.Helper()
	c, err := New(cfg)
	if wantErr {
		if err == nil {
			t.Fatal("expected an error")
		}
		if strings.Contains(err.Error(), cfg.Token) && cfg.Token != "" {
			t.Errorf("error leaks the token: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if c.cfg != want {
		t.Errorf("cfg = %+v, want %+v", c.cfg, want)
	}
	var _ app.Messenger = c
}

func TestRequests(t *testing.T) {
	for _, tc := range []struct {
		name   string
		call   func(context.Context, *Client) error
		method string
		body   map[string]any
		result string
	}{
		{
			name:   "send",
			call:   func(ctx context.Context, c *Client) error { return c.Send(ctx, app.Message{ChatID: 42, Text: "hello"}) },
			method: "sendMessage",
			body: map[string]any{
				"chat_id": float64(42), "text": "hello", "parse_mode": "HTML",
				"link_preview_options": map[string]any{"is_disabled": true},
			},
			result: `{"message_id":1}`,
		},
		{
			name: "send with preview url",
			call: func(ctx context.Context, c *Client) error {
				return c.Send(ctx, app.Message{ChatID: 42, Text: "hello", PreviewURL: "https://upload.wikimedia.org/960px-Madrid.jpg"})
			},
			method: "sendMessage",
			body: map[string]any{
				"chat_id": float64(42), "text": "hello", "parse_mode": "HTML",
				"link_preview_options": map[string]any{
					"url":                "https://upload.wikimedia.org/960px-Madrid.jpg",
					"prefer_large_media": true,
					"show_above_text":    true,
				},
			},
			result: `{"message_id":1}`,
		},
		{
			name: "send with buttons",
			call: func(ctx context.Context, c *Client) error {
				return c.Send(ctx, app.Message{ChatID: -42, Text: "<b>hi</b>", Buttons: [][]app.Button{
					{{Text: "Apply", URL: "https://example.org/apply"}},
					{{Text: "Save", Data: "save:1"}, {Text: "Ignore", Data: "ignore:1"}},
				}})
			},
			method: "sendMessage",
			body: map[string]any{
				"chat_id": float64(-42), "text": "<b>hi</b>", "parse_mode": "HTML",
				"link_preview_options": map[string]any{"is_disabled": true},
				"reply_markup": map[string]any{"inline_keyboard": []any{
					[]any{map[string]any{"text": "Apply", "url": "https://example.org/apply"}},
					[]any{map[string]any{"text": "Save", "callback_data": "save:1"}, map[string]any{"text": "Ignore", "callback_data": "ignore:1"}},
				}},
			},
			result: `{"message_id":1}`,
		},
		{
			name:   "poll",
			call:   func(ctx context.Context, c *Client) error { _, err := c.Poll(ctx, 7, 50); return err },
			method: "getUpdates",
			body: map[string]any{
				"offset": float64(7), "limit": float64(50), "timeout": float64(0),
				"allowed_updates": []any{"message", "callback_query"},
			},
			result: `[]`,
		},
		{
			name:   "acknowledge",
			call:   func(ctx context.Context, c *Client) error { return c.Acknowledge(ctx, "cb-1", "Saved") },
			method: "answerCallbackQuery",
			body:   map[string]any{"callback_query_id": "cb-1", "text": "Saved"},
			result: `true`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := serverClient(t, Config{}, okHandler(tc.result))
			if err := tc.call(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			assertRecordedRequest(t, rec.last(t), tc.method, tc.body)
		})
	}
}

func assertRecordedRequest(t *testing.T, got recorded, method string, body map[string]any) {
	t.Helper()
	if got.method != http.MethodPost {
		t.Errorf("method = %q, want POST", got.method)
	}
	if want := "/bot" + testToken + "/" + method; got.path != want {
		t.Errorf("path = %q, want %q", got.path, want)
	}
	if ct := got.header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type = %q", ct)
	}
	if !reflect.DeepEqual(got.body, body) {
		t.Errorf("body = %#v, want %#v", got.body, body)
	}
}

func TestPollMapping(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result string
		want   []app.Update
	}{
		{
			name:   "message",
			result: `[{"update_id":10,"message":{"message_id":5,"from":{"id":7},"chat":{"id":42},"text":"/help"}}]`,
			want:   []app.Update{{ID: 10, UserID: 7, ChatID: 42, Text: "/help", MessageID: 5}},
		},
		{
			name:   "callback",
			result: `[{"update_id":30,"callback_query":{"id":"cb-9","from":{"id":7},"data":"save:42","message":{"message_id":11,"chat":{"id":42},"text":"original"}}}]`,
			want:   []app.Update{{ID: 30, UserID: 7, ChatID: 42, Callback: "save:42", CallbackID: "cb-9", MessageID: 11}},
		},
		{
			name:   "unknown kind",
			result: `[{"update_id":20,"edited_message":{"message_id":6,"from":{"id":7},"chat":{"id":42},"text":"x"}},{"update_id":21,"channel_post":{"message_id":7}}]`,
			want:   []app.Update{{ID: 20}, {ID: 21}},
		},
		{
			name:   "ascending order",
			result: `[{"update_id":30},{"update_id":10},{"update_id":20}]`,
			want:   []app.Update{{ID: 10}, {ID: 20}, {ID: 30}},
		},
		{name: "empty", result: `[]`, want: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := serverClient(t, Config{}, okHandler(tc.result))
			got, err := c.Poll(t.Context(), 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("updates = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestAPIErrors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		body      string
		code      int
		retry     time.Duration
		permanent bool
	}{
		{
			name: "rate limited", status: 429,
			body: `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 5","parameters":{"retry_after":5}}`,
			code: 429, retry: 5 * time.Second,
		},
		{name: "unauthorized", status: 401, body: `{"ok":false,"error_code":401,"description":"Unauthorized"}`, code: 401, permanent: true},
		{name: "bad request", status: 400, body: `{"ok":false,"error_code":400,"description":"Bad Request: message text is empty"}`, code: 400, permanent: true},
		{name: "forbidden", status: 403, body: `{"ok":false,"error_code":403,"description":"Forbidden: bot was blocked by the user"}`, code: 403, permanent: true},
		{name: "not found", status: 404, body: `{"ok":false,"error_code":404,"description":"Not Found"}`, code: 404, permanent: true},
		{name: "server error", status: 500, body: `{"ok":false,"error_code":500,"description":"Internal Server Error"}`, code: 500},
		{name: "bad gateway", status: 502, body: ``, code: 502},
		{name: "unavailable", status: 503, body: ``, code: 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := serverClient(t, Config{}, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			err := c.Send(t.Context(), app.Message{ChatID: 42, Text: "hello"})
			e := errorOf(t, err)
			if e.Code != tc.code || e.Method != "sendMessage" {
				t.Errorf("error = %+v, want code %d", e, tc.code)
			}
			if got, ok := RetryAfter(err); got != tc.retry || ok != (tc.retry > 0) {
				t.Errorf("RetryAfter = %v, %v, want %v", got, ok, tc.retry)
			}
			if got := Permanent(err); got != tc.permanent {
				t.Errorf("Permanent = %v, want %v", got, tc.permanent)
			}
			if Uncertain(err) {
				t.Error("a complete API response is not uncertain")
			}
		})
	}
}

func TestBodyCap(t *testing.T) {
	c, _ := serverClient(t, Config{MaxBodyBytes: 64}, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true,"result":"`+strings.Repeat("x", 128)+`"}`)
	})
	err := c.Send(t.Context(), app.Message{ChatID: 42, Text: "hello"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !Uncertain(err) {
		t.Errorf("oversized response is not uncertain: %v", err)
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("error leaks the token: %v", err)
	}
}

func TestTimeout(t *testing.T) {
	c, _ := serverClient(t, Config{Timeout: 10 * time.Millisecond}, func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		w.WriteHeader(http.StatusOK)
	})
	start := time.Now()
	err := c.Send(t.Context(), app.Message{ChatID: 42, Text: "hello"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("timeout took %v", elapsed)
	}
	if !Uncertain(err) {
		t.Error("a sent request that timed out is uncertain")
	}
}

func TestCanceledContext(t *testing.T) {
	c, rec := serverClient(t, Config{}, okHandler(`{"message_id":1}`))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := c.Send(ctx, app.Message{ChatID: 42, Text: "hello"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want canceled", err)
	}
	if rec.count() != 0 {
		t.Error("a canceled context still sent a request")
	}
	if Uncertain(err) {
		t.Error("a canceled context never sent the request")
	}
}

func TestRedirectNotFollowed(t *testing.T) {
	target := newServer(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("redirect was followed")
		w.WriteHeader(http.StatusOK)
	})
	for _, name := range []string{"default client", "client override"} {
		t.Run(name, func(t *testing.T) {
			cfg := Config{}
			if name == "client override" {
				cfg.HTTPClient = &http.Client{}
			}
			c, _ := serverClient(t, cfg, func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.URL+"/bot"+testToken+"/sendMessage", http.StatusFound)
			})
			err := c.Send(t.Context(), app.Message{ChatID: 42, Text: "hello"})
			e := errorOf(t, err)
			if e.Code != http.StatusFound {
				t.Errorf("code = %d, want 302", e.Code)
			}
			if strings.Contains(err.Error(), testToken) {
				t.Errorf("error leaks the token: %v", err)
			}
		})
	}
}

func closedAddr(t *testing.T) string {
	t.Helper()
	closed, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := closed.Addr().String()
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

func TestUncertain(t *testing.T) {
	address := closedAddr(t)
	for _, tc := range []struct {
		name      string
		cfg       Config
		handler   http.HandlerFunc
		uncertain bool
	}{
		{
			name: "connection refused",
			cfg:  Config{BaseURL: "http://" + address},
		},
		{
			name: "transport failure before send",
			cfg: Config{HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("dial failed")
			})}},
		},
		{
			name: "transport failure after send",
			cfg: Config{HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					return nil, err
				}
				return nil, errors.New("connection reset by peer")
			})}},
			uncertain: true,
		},
		{
			name: "truncated response",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				conn, buf, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 64\r\n\r\n{\"ok\":")
				_ = buf.Flush()
				_ = conn.Close()
			},
			uncertain: true,
		},
		{
			name: "api error",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request"}`)
			},
			uncertain: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertUncertainCase(t, tc.cfg, tc.handler, tc.uncertain)
		})
	}
}

func assertUncertainCase(t *testing.T, cfg Config, handler http.HandlerFunc, uncertain bool) {
	t.Helper()
	var c *Client
	if handler != nil {
		c, _ = serverClient(t, cfg, handler)
	} else {
		cfg.Token = testToken
		c = newClient(t, cfg)
	}
	err := c.Send(t.Context(), app.Message{ChatID: 42, Text: "hello"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := Uncertain(err); got != uncertain {
		t.Errorf("Uncertain = %v, want %v (%v)", got, uncertain, err)
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("error leaks the token: %v", err)
	}
}

func TestTokenAbsentFromErrors(t *testing.T) {
	leaking := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("Post %q: %w", r.URL, errors.New("boom"))
	})
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		call    func(context.Context, *Client) error
	}{
		{
			name: "send",
			call: func(ctx context.Context, c *Client) error { return c.Send(ctx, app.Message{ChatID: 42, Text: "hello"}) },
		},
		{
			name: "poll",
			call: func(ctx context.Context, c *Client) error { _, err := c.Poll(ctx, 0, 10); return err },
		},
		{
			name: "acknowledge",
			call: func(ctx context.Context, c *Client) error { return c.Acknowledge(ctx, "cb", "") },
		},
		{
			name: "description",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"bad token `+testToken+`"}`)
			},
			call: func(ctx context.Context, c *Client) error { return c.Send(ctx, app.Message{ChatID: 42, Text: "hello"}) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c *Client
			if tc.handler != nil {
				c, _ = serverClient(t, Config{}, tc.handler)
			} else {
				c = newClient(t, Config{HTTPClient: &http.Client{Transport: leaking}})
			}
			assertNoToken(t, tc.call(t.Context(), c))
		})
	}
}

func assertNoToken(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error")
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		msg := e.Error()
		if strings.Contains(msg, testToken) || strings.Contains(msg, "://") || strings.Contains(msg, "/bot") {
			t.Errorf("error leaks the request URL: %q", msg)
		}
	}
}

func TestResponseBodyArrivingAfterHeadersIsRead(t *testing.T) {
	c, _ := serverClient(t, Config{}, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(20 * time.Millisecond)
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	})
	if err := c.Acknowledge(t.Context(), "callback", "done"); err != nil {
		t.Fatalf("late body: %v", err)
	}
}

func TestSendValidation(t *testing.T) {
	one := func(b app.Button) [][]app.Button { return [][]app.Button{{b}} }
	long := strings.Repeat("a", 4096)
	for _, tc := range []struct {
		name string
		text string
		rows [][]app.Button
		ok   bool
	}{
		{name: "empty text"},
		{name: "too long", text: long + "a"},
		{name: "too many runes", text: strings.Repeat("é", 4097)},
		{name: "rune limit", text: strings.Repeat("é", 4096), ok: true},
		{name: "byte limit", text: long, ok: true},
		{name: "too many rows", text: "x", rows: make([][]app.Button, 9)},
		{name: "row limit", text: "x", rows: make([][]app.Button, 8), ok: true},
		{name: "too many buttons", text: "x", rows: [][]app.Button{make([]app.Button, 4)}},
		{name: "button limit", text: "x", rows: [][]app.Button{{{Text: "a", Data: "1"}, {Text: "b", Data: "2"}, {Text: "c", Data: "3"}}}, ok: true},
		{name: "long callback data", text: "x", rows: one(app.Button{Text: "a", Data: strings.Repeat("d", 65)})},
		{name: "callback data limit", text: "x", rows: one(app.Button{Text: "a", Data: strings.Repeat("d", 64)}), ok: true},
		{name: "multibyte callback data", text: "x", rows: one(app.Button{Text: "a", Data: strings.Repeat("é", 33)})},
		{name: "url and data", text: "x", rows: one(app.Button{Text: "a", URL: "https://example.org", Data: "1"})},
		{name: "neither url nor data", text: "x", rows: one(app.Button{Text: "a"})},
		{name: "relative url", text: "x", rows: one(app.Button{Text: "a", URL: "/apply"})},
		{name: "schemeless url", text: "x", rows: one(app.Button{Text: "a", URL: "example.org/apply"})},
		{name: "opaque url", text: "x", rows: one(app.Button{Text: "a", URL: "https:example.org"})},
		{name: "ftp url", text: "x", rows: one(app.Button{Text: "a", URL: "ftp://example.org/apply"})},
		{name: "javascript url", text: "x", rows: one(app.Button{Text: "a", URL: "javascript:alert(1)"})},
		{name: "https url", text: "x", rows: one(app.Button{Text: "a", URL: "https://example.org/apply"}), ok: true},
		{name: "http url", text: "x", rows: one(app.Button{Text: "a", URL: "http://example.org/apply"}), ok: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertSendValidation(t, tc.text, tc.rows, tc.ok)
		})
	}
}

func assertSendValidation(t *testing.T, text string, rows [][]app.Button, ok bool) {
	t.Helper()
	c, rec := serverClient(t, Config{}, okHandler(`{"message_id":1}`))
	err := c.Send(t.Context(), app.Message{ChatID: 42, Text: text, Buttons: rows})
	if ok {
		if err != nil {
			t.Fatal(err)
		}
		if rec.count() != 1 {
			t.Errorf("requests = %d, want 1", rec.count())
		}
		return
	}
	if err == nil {
		t.Fatal("expected a validation error")
	}
	if !Permanent(err) {
		t.Errorf("validation error is not permanent: %v", err)
	}
	if Uncertain(err) {
		t.Errorf("validation error is uncertain: %v", err)
	}
	if rec.count() != 0 {
		t.Errorf("invalid input sent %d requests", rec.count())
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("error leaks the token: %v", err)
	}
}

func TestPollValidation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		limit int
		ok    bool
	}{
		{name: "zero", limit: 0},
		{name: "negative", limit: -1},
		{name: "above maximum", limit: 101},
		{name: "minimum", limit: 1, ok: true},
		{name: "maximum", limit: 100, ok: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := serverClient(t, Config{}, okHandler(`[]`))
			_, err := c.Poll(t.Context(), 0, tc.limit)
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !Permanent(err) || Uncertain(err) || rec.count() != 0 {
				t.Errorf("err = %v, requests = %d", err, rec.count())
			}
		})
	}
}

func TestAcknowledgeValidation(t *testing.T) {
	c, rec := serverClient(t, Config{}, okHandler(`true`))
	err := c.Acknowledge(t.Context(), "", "Saved")
	if !Permanent(err) || Uncertain(err) || rec.count() != 0 {
		t.Errorf("err = %v, requests = %d", err, rec.count())
	}
}

func TestLink(t *testing.T) {
	for _, tc := range []struct{ href, text, want string }{
		{"https://example.com/a?b=1&c=2", "A & B <x>", `<a href="https://example.com/a?b=1&amp;c=2">A &amp; B &lt;x&gt;</a>`},
		{`https://example.com/a" onclick="x`, "t", `<a href="https://example.com/a&quot; onclick=&quot;x">t</a>`},
	} {
		if got := Link(tc.href, tc.text); got != tc.want {
			t.Errorf("Link(%q, %q) = %q, want %q", tc.href, tc.text, got, tc.want)
		}
	}
}

func TestEscape(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"plain text", "plain text"},
		{"a & b", "a &amp; b"},
		{"<b>bold</b>", "&lt;b&gt;bold&lt;/b&gt;"},
		{"&lt;", "&amp;lt;"},
		{"a<b>c&d", "a&lt;b&gt;c&amp;d"},
	} {
		if got := Escape(tc.in); got != tc.want {
			t.Errorf("Escape(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSendRefusesTextTelegramCannotParse(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		ok         bool
	}{
		{name: "placeholder in angle brackets", text: "Usage: /addcompany <provider> <token>"},
		{name: "bare less-than", text: "salary < 50000"},
		{name: "unterminated tag", text: "see <b"},
		{name: "unsupported closing tag", text: "done</provider>"},
		{name: "escaped placeholder", text: "Usage: /addcompany &lt;provider&gt;", ok: true},
		{name: "supported tags", text: `<b>Role</b> at <a href="https://example.com">Acme</a>`, ok: true},
		{name: "no markup", text: "Saved", ok: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := serverClient(t, Config{}, okHandler(`{"message_id":1}`))
			err := c.Send(t.Context(), app.Message{ChatID: 1, Text: tc.text})
			if tc.ok {
				if err != nil || rec.count() != 1 {
					t.Errorf("err = %v, requests = %d", err, rec.count())
				}
				return
			}
			if !Permanent(err) || Uncertain(err) || rec.count() != 0 {
				t.Errorf("err = %v, requests = %d", err, rec.count())
			}
		})
	}
}
