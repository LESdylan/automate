package telegram

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		permanent bool
		uncertain bool
		retry     time.Duration
	}{
		{name: "nil"},
		{name: "other", err: errors.New("offline")},
		{name: "bad request", err: &Error{Code: 400}, permanent: true},
		{name: "unauthorized", err: &Error{Code: 401}, permanent: true},
		{name: "forbidden", err: &Error{Code: 403}, permanent: true},
		{name: "not found", err: &Error{Code: 404}, permanent: true},
		{name: "rate limited", err: &Error{Code: 429, RetryAfter: 3 * time.Second}, retry: 3 * time.Second},
		{name: "server error", err: &Error{Code: 500}},
		{name: "bad gateway", err: &Error{Code: 502}},
		{name: "redirect", err: &Error{Code: 302}},
		{name: "invalid", err: &Error{invalid: true}, permanent: true},
		{name: "uncertain", err: &Error{Code: 500, uncertain: true}, uncertain: true},
		{name: "wrapped", err: fmt.Errorf("send: %w", &Error{Code: 401}), permanent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Permanent(tc.err); got != tc.permanent {
				t.Errorf("Permanent = %v, want %v", got, tc.permanent)
			}
			if got := Uncertain(tc.err); got != tc.uncertain {
				t.Errorf("Uncertain = %v, want %v", got, tc.uncertain)
			}
			retry, ok := RetryAfter(tc.err)
			if retry != tc.retry || ok != (tc.retry > 0) {
				t.Errorf("RetryAfter = %v, %v, want %v", retry, ok, tc.retry)
			}
		})
	}
}

func TestErrorWrapping(t *testing.T) {
	cause := errors.New("connection reset by peer")
	wrapped := fmt.Errorf("deliver notice: %w", &Error{Method: "sendMessage", Code: 500, Err: cause, uncertain: true})
	var e *Error
	if !errors.As(wrapped, &e) {
		t.Fatal("errors.As did not find the error")
	}
	if e.Method != "sendMessage" || e.Code != 500 || !Uncertain(wrapped) {
		t.Errorf("error = %+v", e)
	}
	if !errors.Is(wrapped, cause) {
		t.Error("Unwrap lost the cause")
	}
}

func TestErrorMessage(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  *Error
		want []string
	}{
		{name: "empty", err: &Error{}, want: []string{"telegram"}},
		{name: "method", err: &Error{Method: "sendMessage"}, want: []string{"telegram", "sendMessage"}},
		{name: "code", err: &Error{Method: "getUpdates", Code: 429}, want: []string{"getUpdates", "429"}},
		{name: "description", err: &Error{Method: "sendMessage", Code: 400, Description: "Bad Request"}, want: []string{"sendMessage", "400", "Bad Request"}},
		{name: "cause", err: &Error{Method: "sendMessage", Err: errors.New("connection reset by peer")}, want: []string{"sendMessage", "connection reset by peer"}},
		{name: "retry", err: &Error{Method: "sendMessage", Code: 429, RetryAfter: 5 * time.Second}, want: []string{"429", "5s"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.err.Error()
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("Error() = %q, missing %q", got, want)
				}
			}
		})
	}
}

func TestRetryDelay(t *testing.T) {
	for _, tc := range []struct {
		seconds int64
		want    time.Duration
	}{
		{0, 0},
		{-1, 0},
		{5, 5 * time.Second},
		{9223372036, 9223372036 * time.Second},
		{9223372037, time.Duration(math.MaxInt64)},
		{math.MaxInt64, time.Duration(math.MaxInt64)},
	} {
		if got := retryDelay(tc.seconds); got != tc.want {
			t.Errorf("retryDelay(%d) = %v, want %v", tc.seconds, got, tc.want)
		}
	}
}
