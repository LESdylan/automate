package ashby

import (
	"errors"
	"fmt"
	"time"

	"github.com/univers42/jobRadar42/internal/infrastructure/httpfetch"
)

type fetchError struct {
	kind     string
	cooldown time.Time
	err      error
}

func fetchFailure(kind string, err error) *fetchError {
	return &fetchError{kind: kind, err: fmt.Errorf("ashby %s: %w", kind, err)}
}

func malformed(err error) *fetchError {
	return fetchFailure(string(httpfetch.Malformed), err)
}

func (e *fetchError) Error() string { return e.err.Error() }

func (e *fetchError) Kind() string { return e.kind }

func (e *fetchError) CooldownUntil() (time.Time, bool) {
	if e.cooldown.IsZero() {
		return time.Time{}, false
	}
	return e.cooldown, true
}

func (e *fetchError) Unwrap() error { return e.err }

func classify(err error) error {
	var failure httpfetch.Error
	if !errors.As(err, &failure) {
		return fetchFailure(string(httpfetch.Transient), err)
	}
	kind := string(failure.Kind)
	if failure.Kind == httpfetch.Blocked {
		kind = string(httpfetch.Forbidden)
	}
	classified := fetchFailure(kind, err)
	if failure.RetryAfter > 0 {
		classified.cooldown = time.Now().Add(failure.RetryAfter)
	}
	return classified
}
