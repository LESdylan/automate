package workable

import (
	"cmp"

	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/snapshot"
)

const defaultBaseURL = "https://apply.workable.com"

func New(client *httpfetch.Client, baseURL string) *snapshot.Adapter {
	return snapshot.New(client, snapshot.Board{
		Provider: sources.Workable,
		BaseURL:  cmp.Or(baseURL, defaultBaseURL),
		Path:     func(token string) string { return "/api/v1/widget/accounts/" + token + "?details=true" },
		Decode:   decode,
	})
}
