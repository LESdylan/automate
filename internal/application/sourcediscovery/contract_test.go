package sourcediscovery_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"sync"
	"testing"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/sourcediscovery"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/greenhouse"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

type payloadSchema struct {
	Properties struct {
		Payload struct {
			Required   []string `json:"required"`
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		} `json:"payload"`
	} `json:"properties"`
}

func loadPayloadSchema(t *testing.T, name string) payloadSchema {
	t.Helper()
	data, err := fs.ReadFile(os.DirFS("../../../api/schemas"), name)
	if err != nil {
		t.Fatal(err)
	}
	var schema payloadSchema
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	return schema
}

func TestEventSchemasAllowEverySourceState(t *testing.T) {
	want := []string{"active", "backoff", "open", "half_open", "disabled", "pending", "validated", "rejected"}
	for _, path := range []string{"source.discovered.json", "source.failed.json"} {
		got := loadPayloadSchema(t, path).Properties.Payload.Properties["state"].Enum
		if !slices.Equal(got, want) {
			t.Errorf("%s state enum = %v, want %v", path, got, want)
		}
	}
}

func TestDiscoveredEventMatchesPublishedSchema(t *testing.T) {
	schema := loadPayloadSchema(t, "source.discovered.json")
	for _, auto := range []bool{false, true} {
		f := newSDFixture(t, sourcediscovery.Config{AutoActivate: auto, MaxPending: 200, MaxSources: 20})
		f.provider(sources.Greenhouse).postings = []jobs.Posting{posting("1")}
		if _, err := f.svc.Propose(t.Context(), "greenhouse:acme"); err != nil {
			t.Fatal(err)
		}
		f.runStep(t, rg.Normal)
		page, err := f.store.ListEvents(t.Context(), "", 100, "")
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("events = %+v %v, want one", page.Items, err)
		}
		assertPayloadMatchesSchema(t, schema, page.Items[0].Payload)
	}
}

func assertPayloadMatchesSchema(t *testing.T, schema payloadSchema, raw []byte) {
	t.Helper()
	var payload map[string]string
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	for _, name := range schema.Properties.Payload.Required {
		if payload[name] == "" {
			t.Errorf("payload %v lacks %s", payload, name)
		}
	}
	for name, value := range payload {
		property, ok := schema.Properties.Payload.Properties[name]
		if !ok {
			t.Errorf("payload carries %s, which the schema forbids", name)
		}
		if len(property.Enum) > 0 && !slices.Contains(property.Enum, value) {
			t.Errorf("%s = %q, want one of %v", name, value, property.Enum)
		}
	}
}

type flakySources struct {
	app.SourceStore
	fail bool
}

func (s *flakySources) GetSource(ctx context.Context, id string) (sources.Source, error) {
	if s.fail {
		return sources.Source{}, errors.New("store down")
	}
	return s.SourceStore.GetSource(ctx, id)
}

func TestIntakeKeepsEntryWhenStoreFails(t *testing.T) {
	for _, tc := range []struct {
		name  string
		queue func(*sourcediscovery.Service)
	}{
		{name: "file line", queue: func(s *sourcediscovery.Service) { s.QueueFileLines([]string{"greenhouse:one"}) }},
		{name: "job link", queue: func(s *sourcediscovery.Service) {
			s.RecordJobURLs("lever:own", jobWithURL("lever:own", "https://boards.greenhouse.io/one", ""))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSDFixture(t, sourcediscovery.Config{})
			store := &flakySources{SourceStore: f.store, fail: true}
			svc, err := sourcediscovery.New(sourcediscovery.Deps{
				Sources: store, Events: f.store, Providers: f.providers, Governor: f.gov, Clock: f.clock,
			}, sourcediscovery.Config{})
			if err != nil {
				t.Fatal(err)
			}
			tc.queue(svc)
			if err := svc.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err == nil {
				t.Fatal("the store failure was hidden")
			}
			store.fail = false
			if err := svc.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
				t.Fatal(err)
			}
			if countStored(t, f.store, []string{"one"}) != 1 {
				t.Fatal("the queued entry was lost after a store failure")
			}
		})
	}
}

func TestValidationRequestsOnlyTheProviderEndpoint(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jobs":[]}`))
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client, err := httpfetch.New(httpfetch.Config{
		AllowedHosts: []string{u.Hostname()}, AllowPrivateNetworks: true, PerHostRate: 1000, PerHostBurst: 1000,
	}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := newSDFixture(t, sourcediscovery.Config{})
	f.providers[sources.Greenhouse] = greenhouse.New(client, srv.URL)
	if _, err := f.svc.Propose(t.Context(), "https://job-boards.greenhouse.io/acme"); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 0 {
		t.Fatalf("proposing a candidate requested %v", paths)
	}
	f.runStep(t, rg.Normal)
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(paths, []string{"/v1/boards/acme/jobs"}) {
		t.Fatalf("requested %v, want only the documented board endpoint", paths)
	}
}
