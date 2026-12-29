package sourcediscovery_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/application/sourcediscovery"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/domain/events/schematest"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	"github.com/univers42/jobRadar42/internal/infrastructure/httpfetch"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func onlyEvent(t *testing.T, f sdFixture, kind events.Type) events.Envelope {
	t.Helper()
	page, err := f.store.ListEvents(t.Context(), "", 100, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].Type != kind {
		t.Fatalf("events = %+v %v, want one %s", page.Items, err, kind)
	}
	e := page.Items[0]
	schematest.Check(t, e)
	key := string(kind) + "/greenhouse:acme"
	if kind == events.SourceDiscovered {
		var p struct{ State string }
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatal(err)
		}
		key += "/" + p.State
	}
	if e.IdempotencyKey != key || e.ID != events.NewID(e.OccurredAt, key) || e.CorrelationID != "source-discovery/greenhouse:acme" {
		t.Fatalf("identity changed: id %q key %q correlation %q", e.ID, e.IdempotencyKey, e.CorrelationID)
	}
	return e
}

func rejection(t *testing.T, e events.Envelope) (kind string, status *int, raw string) {
	t.Helper()
	var p struct {
		Kind   string `json:"failure_kind"`
		Status *int   `json:"http_status"`
	}
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		t.Fatal(err)
	}
	return p.Kind, p.Status, string(e.Payload)
}

func TestValidationEventsConform(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		auto bool
		kind string
	}{
		"validated":      {},
		"auto activated": {auto: true},
		"not found":      {err: fetchFailure(httpfetch.NotFound), kind: "not_found"},
		"malformed":      {err: fetchFailure(httpfetch.Malformed), kind: "malformed"},
		"forbidden":      {err: fetchFailure(httpfetch.Forbidden), kind: "forbidden"},
		"blocked":        {err: fetchFailure(httpfetch.Blocked), kind: "blocked"},
		"too large":      {err: fetchFailure(httpfetch.TooLarge), kind: "too_large"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSDFixture(t, sourcediscovery.Config{AutoActivate: tc.auto, MaxPending: 200, MaxSources: 20})
			f.provider(sources.Greenhouse).err = tc.err
			if _, err := f.svc.Propose(t.Context(), "greenhouse:acme"); err != nil {
				t.Fatal(err)
			}
			f.runStep(t, rg.Normal)
			if tc.kind == "" {
				onlyEvent(t, f, events.SourceDiscovered)
				return
			}
			if kind, _, raw := rejection(t, onlyEvent(t, f, events.SourceFailed)); kind != tc.kind {
				t.Fatalf("payload = %s", raw)
			}
		})
	}
}

func TestExhaustedAttemptsEventCarriesLastStatus(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	f.provider(sources.Greenhouse).err = httpfetch.Error{Kind: httpfetch.Transient, Status: 503}
	if _, err := f.svc.Propose(t.Context(), "greenhouse:acme"); err != nil {
		t.Fatal(err)
	}
	for _, wait := range []time.Duration{0, time.Hour, 2 * time.Hour} {
		f.clock.advance(wait)
		f.runStep(t, rg.Normal)
	}
	kind, status, raw := rejection(t, onlyEvent(t, f, events.SourceFailed))
	if kind != "attempts_exhausted" || status == nil || *status != 503 {
		t.Fatalf("payload = %s", raw)
	}
}

func TestAdminDecisionEventsConform(t *testing.T) {
	for name, approve := range map[string]bool{"approve": true, "reject": false} {
		t.Run(name, func(t *testing.T) {
			f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
			f.seedSource(t, "greenhouse:acme", sources.Validated, false)
			var err error
			if approve {
				_, err = f.svc.Approve(t.Context(), "greenhouse:acme", strings.Repeat("a", 200))
			} else {
				_, err = f.svc.Reject(t.Context(), "greenhouse:acme", "telegram:1", "spam board")
			}
			if err != nil {
				t.Fatal(err)
			}
			if approve {
				onlyEvent(t, f, events.SourceDiscovered)
				return
			}
			kind, status, raw := rejection(t, onlyEvent(t, f, events.SourceFailed))
			if kind != "rejected_by_admin" || status != nil || strings.Contains(raw, "spam") || strings.Contains(raw, "telegram") {
				t.Fatalf("payload = %s", raw)
			}
		})
	}
}
