package fetcherr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
)

func assertClassifiedError(t *testing.T, failure *Error, cause error, wantKind httpfetch.Kind, wantRetry time.Duration, wantTransport bool) {
	t.Helper()
	if failure.Provider != "lever" {
		t.Errorf("Provider = %q, want lever", failure.Provider)
	}
	if failure.Kind != wantKind {
		t.Errorf("Kind = %v, want %v", failure.Kind, wantKind)
	}
	if failure.RetryAfter != wantRetry {
		t.Errorf("RetryAfter = %v, want %v", failure.RetryAfter, wantRetry)
	}
	if !errors.Is(failure, cause) {
		t.Errorf("error %v lost the cause", failure)
	}
	var transport httpfetch.Error
	if got := errors.As(failure, &transport); got != wantTransport {
		t.Errorf("errors.As reached httpfetch.Error = %v, want %v", got, wantTransport)
	}
	if !strings.Contains(failure.Error(), "lever") || !strings.Contains(failure.Error(), string(wantKind)) {
		t.Errorf("Error() = %q, want the provider and the kind", failure.Error())
	}
}

func TestClassify(t *testing.T) {
	for _, c := range []struct {
		name          string
		cause         error
		wantKind      httpfetch.Kind
		wantRetry     time.Duration
		wantTransport bool
	}{
		{
			name:          "not found",
			cause:         httpfetch.Error{Kind: httpfetch.NotFound, Status: 404},
			wantKind:      httpfetch.NotFound,
			wantTransport: true,
		},
		{
			name:          "forbidden",
			cause:         httpfetch.Error{Kind: httpfetch.Forbidden, Status: 403},
			wantKind:      httpfetch.Forbidden,
			wantTransport: true,
		},
		{
			name:          "blocked destination becomes forbidden",
			cause:         httpfetch.Error{Kind: httpfetch.Blocked, Err: errors.New(`host "boards.other.test" is not allowed`)},
			wantKind:      httpfetch.Forbidden,
			wantTransport: true,
		},
		{
			name:          "rate limited keeps the cooldown duration",
			cause:         httpfetch.Error{Kind: httpfetch.RateLimited, Status: 429, RetryAfter: 9 * time.Second},
			wantKind:      httpfetch.RateLimited,
			wantRetry:     9 * time.Second,
			wantTransport: true,
		},
		{
			name:          "blocked keeps a cooldown duration",
			cause:         httpfetch.Error{Kind: httpfetch.Blocked, RetryAfter: time.Minute},
			wantKind:      httpfetch.Forbidden,
			wantRetry:     time.Minute,
			wantTransport: true,
		},
		{
			name:          "too large",
			cause:         httpfetch.Error{Kind: httpfetch.TooLarge, Status: 200},
			wantKind:      httpfetch.TooLarge,
			wantTransport: true,
		},
		{
			name:          "malformed",
			cause:         httpfetch.Error{Kind: httpfetch.Malformed, Status: 400},
			wantKind:      httpfetch.Malformed,
			wantTransport: true,
		},
		{
			name:          "transient",
			cause:         httpfetch.Error{Kind: httpfetch.Transient, Status: 503},
			wantKind:      httpfetch.Transient,
			wantTransport: true,
		},
		{
			name:          "canceled",
			cause:         httpfetch.Error{Kind: httpfetch.Canceled, Err: context.Canceled},
			wantKind:      httpfetch.Canceled,
			wantTransport: true,
		},
		{
			name:      "unknown cause is transient",
			cause:     errors.New("connection reset by peer"),
			wantKind:  httpfetch.Transient,
			wantRetry: 0,
		},
		{
			name:          "wrapped transport error",
			cause:         fmt.Errorf("get board: %w", httpfetch.Error{Kind: httpfetch.RateLimited, Status: 429, RetryAfter: 2 * time.Minute}),
			wantKind:      httpfetch.RateLimited,
			wantRetry:     2 * time.Minute,
			wantTransport: true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			failure := Classify("lever", c.cause)
			assertClassifiedError(t, failure, c.cause, c.wantKind, c.wantRetry, c.wantTransport)
		})
	}
}

func TestHelpersReadThroughWrapping(t *testing.T) {
	cause := httpfetch.Error{Kind: httpfetch.Blocked, RetryAfter: 30 * time.Second, Err: errors.New("scheme is not allowed")}
	wrapped := fmt.Errorf("lever: get page: %w", Classify("lever", cause))

	if got := KindOf(wrapped); got != httpfetch.Forbidden {
		t.Errorf("KindOf = %v, want forbidden", got)
	}
	if got := RetryAfter(wrapped); got != 30*time.Second {
		t.Errorf("RetryAfter = %v, want 30s", got)
	}
	var failure *Error
	if !errors.As(wrapped, &failure) {
		t.Fatal("errors.As did not reach the provider error")
	}
	if failure.Provider != "lever" || failure.Kind != httpfetch.Forbidden {
		t.Errorf("failure = %+v", failure)
	}
	var transport httpfetch.Error
	if !errors.As(wrapped, &transport) {
		t.Fatal("errors.As did not reach the httpfetch error")
	}
	if transport.RetryAfter != 30*time.Second {
		t.Errorf("transport RetryAfter = %v, want 30s", transport.RetryAfter)
	}
}

func TestHelpersOnBareTransportError(t *testing.T) {
	for _, c := range []struct {
		name      string
		err       error
		wantKind  httpfetch.Kind
		wantRetry time.Duration
	}{
		{"blocked", httpfetch.Error{Kind: httpfetch.Blocked}, httpfetch.Forbidden, 0},
		{"rate limited", httpfetch.Error{Kind: httpfetch.RateLimited, RetryAfter: 9 * time.Second}, httpfetch.RateLimited, 9 * time.Second},
		{"unclassified", errors.New("connection reset by peer"), "", 0},
		{"nil", nil, "", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := KindOf(c.err); got != c.wantKind {
				t.Errorf("KindOf = %v, want %v", got, c.wantKind)
			}
			if got := RetryAfter(c.err); got != c.wantRetry {
				t.Errorf("RetryAfter = %v, want %v", got, c.wantRetry)
			}
		})
	}
}

func TestMalformed(t *testing.T) {
	cause := errors.New("decode board: unexpected end of JSON input")
	failure := Malformed("greenhouse", cause)
	if failure.Provider != "greenhouse" || failure.Kind != httpfetch.Malformed {
		t.Errorf("failure = %+v, want greenhouse malformed", failure)
	}
	if failure.RetryAfter != 0 {
		t.Errorf("RetryAfter = %v, want 0", failure.RetryAfter)
	}
	if !errors.Is(failure, cause) {
		t.Errorf("error %v lost the cause", failure)
	}
	if got := KindOf(fmt.Errorf("fetch: %w", failure)); got != httpfetch.Malformed {
		t.Errorf("KindOf = %v, want malformed", got)
	}
	if !strings.Contains(failure.Error(), "greenhouse malformed") {
		t.Errorf("Error() = %q", failure.Error())
	}
}

func TestErrorMessage(t *testing.T) {
	for _, c := range []struct {
		name string
		err  *Error
		want []string
	}{
		{
			name: "provider kind and cause",
			err:  &Error{Provider: "ashby", Kind: httpfetch.NotFound, Err: errors.New("board is gone")},
			want: []string{"ashby", "not_found", "board is gone"},
		},
		{
			name: "without a cause",
			err:  &Error{Provider: "ashby", Kind: httpfetch.Forbidden},
			want: []string{"ashby", "forbidden"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := c.err.Error()
			for _, want := range c.want {
				if !strings.Contains(got, want) {
					t.Errorf("Error() = %q, missing %q", got, want)
				}
			}
		})
	}
}

func TestCooldownIsADuration(t *testing.T) {
	failure := Classify("ashby", httpfetch.Error{Kind: httpfetch.RateLimited, Status: 429, RetryAfter: 9 * time.Second})
	first := RetryAfter(failure)
	time.Sleep(time.Millisecond)
	if second := RetryAfter(failure); second != first {
		t.Errorf("RetryAfter changed from %v to %v, want a fixed duration", first, second)
	}
}
