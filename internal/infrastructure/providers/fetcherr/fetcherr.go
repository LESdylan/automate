package fetcherr

import (
	"errors"
	"time"

	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
)

type Error struct {
	Provider   string
	Kind       httpfetch.Kind
	RetryAfter time.Duration
	Err        error
}

func (e *Error) Error() string {
	if e.Err == nil {
		return e.Provider + " " + string(e.Kind)
	}
	return e.Provider + " " + string(e.Kind) + ": " + e.Err.Error()
}

func (e *Error) Unwrap() error { return e.Err }

func Classify(provider string, err error) *Error {
	var failure httpfetch.Error
	if !errors.As(err, &failure) {
		return &Error{Provider: provider, Kind: httpfetch.Transient, Err: err}
	}
	return &Error{
		Provider:   provider,
		Kind:       vocabulary(failure.Kind),
		RetryAfter: failure.RetryAfter,
		Err:        err,
	}
}

func Malformed(provider string, err error) *Error {
	return &Error{Provider: provider, Kind: httpfetch.Malformed, Err: err}
}

func Forbidden(provider string, err error) *Error {
	return &Error{Provider: provider, Kind: httpfetch.Forbidden, Err: err}
}

func RetryAfter(err error) time.Duration {
	var failure *Error
	if errors.As(err, &failure) {
		return failure.RetryAfter
	}
	var transport httpfetch.Error
	if errors.As(err, &transport) {
		return transport.RetryAfter
	}
	return 0
}

func KindOf(err error) httpfetch.Kind {
	var failure *Error
	if errors.As(err, &failure) {
		return failure.Kind
	}
	var transport httpfetch.Error
	if errors.As(err, &transport) {
		return vocabulary(transport.Kind)
	}
	return ""
}

func vocabulary(kind httpfetch.Kind) httpfetch.Kind {
	if kind == httpfetch.Blocked {
		return httpfetch.Forbidden
	}
	return kind
}
