package telegram

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var errTransport = errors.New("request failed")

type Error struct {
	Method      string
	Code        int
	Description string
	RetryAfter  time.Duration
	Err         error
	invalid     bool
	uncertain   bool
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString("telegram")
	if e.Method != "" {
		b.WriteString(" " + e.Method)
	}
	if e.Code != 0 {
		fmt.Fprintf(&b, " (code %d)", e.Code)
	}
	if e.RetryAfter > 0 {
		fmt.Fprintf(&b, " (retry after %s)", e.RetryAfter)
	}
	switch {
	case e.Description != "":
		b.WriteString(": " + e.Description)
	case e.Err != nil:
		b.WriteString(": " + e.Err.Error())
	}
	return b.String()
}

func (e *Error) Unwrap() error { return e.Err }

func Permanent(err error) bool {
	var e *Error
	if !errors.As(err, &e) {
		return false
	}
	if e.invalid {
		return true
	}
	switch e.Code {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return true
	}
	return false
}

func Uncertain(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.uncertain
}

func RetryAfter(err error) (time.Duration, bool) {
	var e *Error
	if !errors.As(err, &e) || e.RetryAfter <= 0 {
		return 0, false
	}
	return e.RetryAfter, true
}

func invalid(method, description string) *Error {
	return &Error{Method: method, Description: description, invalid: true}
}

func retryDelay(seconds int64) time.Duration {
	if seconds <= 0 {
		return 0
	}
	if seconds > int64(math.MaxInt64)/int64(time.Second) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(seconds) * time.Second
}

func (c *Client) safeCause(err error) error {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		err = uerr.Err
	}
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	}
	if strings.Contains(err.Error(), c.cfg.Token) || strings.Contains(err.Error(), c.cfg.BaseURL) {
		return errTransport
	}
	return err
}

func (c *Client) redact(s string) string {
	return strings.ReplaceAll(s, c.cfg.Token, "[redacted]")
}
