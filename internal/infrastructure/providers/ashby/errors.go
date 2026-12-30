package ashby

import (
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
)

func forbidden(err error) *fetcherr.Error {
	return &fetcherr.Error{Provider: "ashby", Kind: httpfetch.Forbidden, Err: err}
}
