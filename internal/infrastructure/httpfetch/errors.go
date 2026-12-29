package httpfetch

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type Kind string

const (
	NotFound    Kind = "not_found"
	Forbidden   Kind = "forbidden"
	RateLimited Kind = "rate_limited"
	TooLarge    Kind = "too_large"
	Malformed   Kind = "malformed"
	Transient   Kind = "transient"
	Blocked     Kind = "blocked"
	Canceled    Kind = "canceled"
)

type Error struct {
	Kind       Kind
	Status     int
	RetryAfter time.Duration
	Err        error
}

func (e Error) Error() string {
	switch {
	case e.Err != nil && e.Status != 0:
		return fmt.Sprintf("httpfetch %s (status %d): %s", e.Kind, e.Status, e.Err)
	case e.Err != nil:
		return fmt.Sprintf("httpfetch %s: %s", e.Kind, e.Err)
	case e.Status != 0:
		return fmt.Sprintf("httpfetch %s (status %d)", e.Kind, e.Status)
	default:
		return "httpfetch " + string(e.Kind)
	}
}

func (e Error) Unwrap() error {
	return e.Err
}

func (e Error) As(target any) bool {
	if pointer, ok := target.(**Error); ok {
		*pointer = &e
		return true
	}
	return false
}

func statusKind(status int) Kind {
	switch {
	case status == http.StatusNotFound || status == http.StatusGone:
		return NotFound
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return Forbidden
	case status == http.StatusTooManyRequests:
		return RateLimited
	case status == http.StatusRequestEntityTooLarge:
		return TooLarge
	case status >= 500:
		return Transient
	default:
		return Malformed
	}
}

func parseRetryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		switch {
		case seconds < 0:
			return 0, false
		case int64(seconds) > int64(math.MaxInt64)/int64(time.Second):
			return time.Duration(math.MaxInt64), true
		default:
			return time.Duration(seconds) * time.Second, true
		}
	}
	if when, err := http.ParseTime(value); err == nil {
		delay := when.Sub(now)
		if delay < 0 {
			delay = 0
		}
		return delay, true
	}
	return 0, false
}
