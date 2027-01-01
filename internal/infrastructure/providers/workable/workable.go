package workable

import (
	"context"
	"strings"

	"github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/snapshot"
)

const defaultBaseURL = "https://apply.workable.com"

type Adapter struct {
	client  *httpfetch.Client
	baseURL string
}

func New(client *httpfetch.Client, baseURL string) *Adapter {
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	return &Adapter{client: client, baseURL: strings.TrimRight(baseURL, "/")}
}

func (a *Adapter) Fetch(ctx context.Context, source sources.Source, cache sources.CacheState) ([]jobs.Posting, sources.CacheState, bool, application.FetchStats, error) {
	return snapshot.Fetch(ctx, a.client, snapshot.Board{
		Provider: sources.Workable,
		Name:     "workable",
		URL:      func(token string) string { return a.baseURL + "/api/v1/widget/accounts/" + token + "?details=true" },
		Decode:   decode,
	}, source, cache)
}
