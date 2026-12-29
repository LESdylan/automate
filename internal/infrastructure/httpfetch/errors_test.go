package httpfetch

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestKindValues(t *testing.T) {
	for _, c := range []struct {
		kind Kind
		want string
	}{
		{NotFound, "not_found"},
		{Forbidden, "forbidden"},
		{RateLimited, "rate_limited"},
		{TooLarge, "too_large"},
		{Malformed, "malformed"},
		{Transient, "transient"},
		{Blocked, "blocked"},
		{Canceled, "canceled"},
	} {
		if string(c.kind) != c.want {
			t.Errorf("kind = %q, want %q", c.kind, c.want)
		}
	}
}

func TestErrorAs(t *testing.T) {
	cause := errors.New("connection reset by peer")
	inner := Error{Kind: Transient, Status: 502, RetryAfter: time.Second, Err: cause}
	wrapped := fmt.Errorf("fetch board: %w", inner)

	var value Error
	if !errors.As(wrapped, &value) {
		t.Fatal("errors.As did not find an Error value")
	}
	if value.Kind != Transient || value.Status != 502 || value.RetryAfter != time.Second {
		t.Errorf("value = %+v", value)
	}

	var pointer *Error
	if !errors.As(wrapped, &pointer) {
		t.Fatal("errors.As did not find an *Error")
	}
	if pointer == nil || pointer.Kind != Transient || pointer.Status != 502 {
		t.Errorf("pointer = %+v", pointer)
	}

	if !errors.Is(wrapped, cause) {
		t.Error("Unwrap lost the cause")
	}
}

func TestErrorMessage(t *testing.T) {
	for _, c := range []struct {
		name string
		err  Error
		want []string
	}{
		{"kind only", Error{Kind: Blocked}, []string{"blocked"}},
		{"kind and status", Error{Kind: NotFound, Status: 404}, []string{"not_found", "404"}},
		{"kind and cause", Error{Kind: Transient, Err: errors.New("dial tcp: timeout")}, []string{"transient", "dial tcp: timeout"}},
		{"all fields", Error{Kind: RateLimited, Status: 429, Err: errors.New("slow down")}, []string{"rate_limited", "429", "slow down"}},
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

func TestStatusKind(t *testing.T) {
	for _, c := range []struct {
		status int
		want   Kind
	}{
		{404, NotFound},
		{410, NotFound},
		{401, Forbidden},
		{403, Forbidden},
		{429, RateLimited},
		{413, TooLarge},
		{400, Malformed},
		{422, Malformed},
		{500, Transient},
		{502, Transient},
		{503, Transient},
		{504, Transient},
	} {
		if got := statusKind(c.status); got != c.want {
			t.Errorf("statusKind(%d) = %v, want %v", c.status, got, c.want)
		}
	}
}

func TestBackoffDelay(t *testing.T) {
	for _, c := range []struct {
		retries int
		want    time.Duration
	}{
		{0, 500 * time.Millisecond},
		{1, time.Second},
		{2, 2 * time.Second},
		{3, 4 * time.Second},
		{200, time.Duration(math.MaxInt64 / 2)},
	} {
		if got := backoffDelay(c.retries); got != c.want {
			t.Errorf("backoffDelay(%d) = %v, want %v", c.retries, got, c.want)
		}
	}
}
