package ashby

import (
	"github.com/univers42/jobRadar42/internal/infrastructure/httpfetch"
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/fetcherr"
)

func forbidden(err error) *fetcherr.Error {
	return &fetcherr.Error{Provider: "ashby", Kind: httpfetch.Forbidden, Err: err}
}
