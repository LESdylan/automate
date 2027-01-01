package ashby

import (
	"cmp"

	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/snapshot"
)

const defaultBaseURL = "https://api.ashbyhq.com"

func New(client *httpfetch.Client, baseURL string) *snapshot.Adapter {
	return snapshot.New(client, snapshot.Board{
		Provider: sources.Ashby,
		BaseURL:  cmp.Or(baseURL, defaultBaseURL),
		Path:     func(token string) string { return "/posting-api/job-board/" + token + "?includeCompensation=true" },
		Decode:   decode,
	})
}
