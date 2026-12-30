package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	"github.com/LESdylan/automate/internal/infrastructure/mock"
	"github.com/LESdylan/automate/pkg/resourcegovernor/memstore"
)

func sourceDiscoveryConfig(t *testing.T, url string, auto bool) config.Config {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "candidates.txt")
	if err := os.WriteFile(file, []byte("https://boards.greenhouse.io/orbit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c := config.Default()
	c.Providers.Greenhouse = url
	c.Providers.Lever = url
	c.Providers.Ashby = url
	c.Providers.AllowPrivateNetworks = true
	c.SourceDiscovery.Enabled = true
	c.SourceDiscovery.AutoActivate = auto
	c.SourceDiscovery.CandidateFiles = []string{file}
	c.Telegram.AllowedUserIDs = []int64{1001}
	c.Telegram.AdminUserIDs = []int64{1001}
	return c
}

func TestSourceDiscoveryStepOrderAndValidation(t *testing.T) {
	srv := httptest.NewServer(mock.New())
	defer srv.Close()
	for _, auto := range []bool{false, true} {
		t.Run(fmt.Sprintf("auto_activate=%v", auto), func(t *testing.T) {
			assertSourceDiscoveryCase(t, srv.URL, auto)
		})
	}
}

func assertSourceDiscoveryCase(t *testing.T, srvURL string, auto bool) {
	t.Helper()
	c := sourceDiscoveryConfig(t, srvURL, auto)
	r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if _, err := r.sources.GetSource(t.Context(), "greenhouse:orbit"); !errors.Is(err, app.ErrNotFound) {
		t.Fatalf("startup stored the candidate before any tick: %v", err)
	}
	report, err := r.Run(t.Context())
	if err != nil || report.Outcome != "completed" {
		t.Fatal(report, err)
	}
	assertDiscoveryStepOrder(t, report.Steps)
	assertValidatedCandidate(t, r, auto)
	assertSourceDiscoveryUsage(t, r)
}

func assertDiscoveryStepOrder(t *testing.T, steps []tick.StepReport) {
	t.Helper()
	var names []string
	for _, step := range steps {
		names = append(names, step.Name)
	}
	collection, discovery := slices.Index(names, "discovery"), slices.Index(names, "source-discovery")
	if collection < 0 || discovery < 0 || discovery <= collection {
		t.Fatalf("step order = %v, want source-discovery after discovery", names)
	}
}

func assertValidatedCandidate(t *testing.T, r *Runtime, auto bool) {
	t.Helper()
	src, err := r.sources.GetSource(t.Context(), "greenhouse:orbit")
	if err != nil {
		t.Fatal(err)
	}
	want := sources.Validated
	if auto {
		want = sources.Active
	}
	if src.State != want {
		t.Fatalf("candidate = %+v, want %s", src, want)
	}
	if auto && (!src.Enabled || src.BaselineComplete || src.Priority != sources.Normal) {
		t.Fatalf("activated source = %+v, want enabled normal with a silent baseline", src)
	}
}

func assertSourceDiscoveryUsage(t *testing.T, r *Runtime) {
	t.Helper()
	usage, err := r.Governor.GetUsage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if usage.Used["source_validation_requests"] != 1 {
		t.Fatalf("dedicated usage = %d, want 1", usage.Used["source_validation_requests"])
	}
	if usage.Used["http_requests"] != 0 {
		t.Fatalf("validation spent the collection allowance: %d", usage.Used["http_requests"])
	}
}

func TestSourceDiscoveryOffByDefault(t *testing.T) {
	r, err := New(t.Context(), config.Default(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	report, err := r.Run(t.Context())
	if err != nil || report.Outcome != "completed" {
		t.Fatal(report, err)
	}
	for _, step := range report.Steps {
		if step.Name == "source-discovery" {
			t.Fatalf("source-discovery ran although disabled: %+v", report.Steps)
		}
	}
}

func TestSourceDiscoveryCandidateFileSkipsInvalidLines(t *testing.T) {
	srv := httptest.NewServer(mock.New())
	defer srv.Close()
	dir := t.TempDir()
	file := filepath.Join(dir, "candidates.txt")
	content := "https://boards.greenhouse.io/orbit\nhttps://evil.example/x\n\ngreenhouse:orbit\n"
	if err := os.WriteFile(file, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	c := config.Default()
	c.Providers.Greenhouse = srv.URL
	c.Providers.AllowPrivateNetworks = true
	c.SourceDiscovery.Enabled = true
	c.SourceDiscovery.CandidateFiles = []string{file}
	c.Telegram.AllowedUserIDs = []int64{1001}
	c.Telegram.AdminUserIDs = []int64{1001}
	r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if report, err := r.Run(t.Context()); err != nil || report.Outcome != "completed" {
		t.Fatal(report, err)
	}
	page, err := r.sources.ListSources(t.Context(), 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].SourceID != "greenhouse:orbit" || !page.Items[0].State.IsCandidate() {
		t.Fatalf("sources = %+v, want only the valid candidate", page.Items)
	}
}

type countingStore struct {
	app.SourceStore
	app.JobStore
	calls *atomic.Int64
}

func (c *countingStore) GetSource(ctx context.Context, id string) (sources.Source, error) {
	c.calls.Add(1)
	return c.SourceStore.GetSource(ctx, id)
}

func (c *countingStore) PutSource(ctx context.Context, src sources.Source, expected int64) error {
	c.calls.Add(1)
	return c.SourceStore.PutSource(ctx, src, expected)
}

func (c *countingStore) ListSources(ctx context.Context, limit int, cursor string) (app.Page[sources.Source], error) {
	c.calls.Add(1)
	return c.SourceStore.ListSources(ctx, limit, cursor)
}

func (c *countingStore) GetCompany(ctx context.Context, id string) (sources.Company, error) {
	c.calls.Add(1)
	return c.SourceStore.GetCompany(ctx, id)
}

func (c *countingStore) PutCompany(ctx context.Context, company sources.Company, expected int64) error {
	c.calls.Add(1)
	return c.SourceStore.PutCompany(ctx, company, expected)
}

func (c *countingStore) ListMemberships(ctx context.Context, sourceID string, limit int, cursor string) (app.Page[sources.Membership], error) {
	c.calls.Add(1)
	return c.JobStore.ListMemberships(ctx, sourceID, limit, cursor)
}

func (c *countingStore) ListJobMemberships(ctx context.Context, jobID string, limit int, cursor string) (app.Page[sources.Membership], error) {
	c.calls.Add(1)
	return c.JobStore.ListJobMemberships(ctx, jobID, limit, cursor)
}

func (c *countingStore) PutMembership(ctx context.Context, member sources.Membership, expected int64) error {
	c.calls.Add(1)
	return c.JobStore.PutMembership(ctx, member, expected)
}

func (c *countingStore) GetJob(ctx context.Context, id string) (jobs.Job, error) {
	c.calls.Add(1)
	return c.JobStore.GetJob(ctx, id)
}

func (c *countingStore) PutJob(ctx context.Context, job jobs.Job, expected int64) error {
	c.calls.Add(1)
	return c.JobStore.PutJob(ctx, job, expected)
}

func (c *countingStore) ListDedup(ctx context.Context, kind, hash string, limit int, cursor string) (app.Page[jobs.DedupKey], error) {
	c.calls.Add(1)
	return c.JobStore.ListDedup(ctx, kind, hash, limit, cursor)
}

func (c *countingStore) PutDedup(ctx context.Context, key jobs.DedupKey, expected int64) error {
	c.calls.Add(1)
	return c.JobStore.PutDedup(ctx, key, expected)
}

func (c *countingStore) DeleteDedup(ctx context.Context, key jobs.DedupKey, expected int64) error {
	c.calls.Add(1)
	return c.JobStore.DeleteDedup(ctx, key, expected)
}

func (c *countingStore) ApplyDelta(ctx context.Context, delta app.JobDelta) error {
	c.calls.Add(1)
	return c.JobStore.ApplyDelta(ctx, delta)
}

func TestNoStoreAccessDuringConstruction(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "candidates.txt")
	if err := os.WriteFile(file, []byte("https://boards.greenhouse.io/orbit\nlever:other\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c := config.Default()
	c.SourceDiscovery.Enabled = true
	c.SourceDiscovery.AutoActivate = true
	c.SourceDiscovery.CandidateFiles = []string{file}
	mem := memory.New(clock{})
	var calls atomic.Int64
	counting := &countingStore{SourceStore: mem, JobStore: mem, calls: &calls}
	s := storage{
		state: mem, sources: counting, jobs: counting, matches: mem, applications: mem,
		outbox: mem, events: mem, ledger: memstore.New(),
	}
	r, err := newWithStorage(t.Context(), c, slog.New(slog.DiscardHandler), s, settings{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if calls.Load() != 0 {
		t.Fatalf("runtime construction made %d source/job store calls, want 0", calls.Load())
	}
	if _, err := mem.GetSource(t.Context(), "greenhouse:orbit"); !errors.Is(err, app.ErrNotFound) {
		t.Fatalf("a candidate was stored at startup instead of queued: %v", err)
	}
}

func enqueueUpdate(t *testing.T, base string, id int64, text string) {
	t.Helper()
	body := fmt.Sprintf(`{"update_id":%d,"message":{"message_id":%d,"from":{"id":1001},"chat":{"id":1001},"text":%q}}`, id, id, text)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/_mock/updates", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueue update: status %d", resp.StatusCode)
	}
}

func TestBotDiscoveryCommandsWhenDisabled(t *testing.T) {
	srv := httptest.NewServer(mock.New())
	defer srv.Close()
	c := telegramConfig(t, srv.URL)
	if c.SourceDiscovery.Enabled {
		t.Fatal("this test requires source discovery to be disabled")
	}
	r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	for i, text := range []string{"/suggest greenhouse:newcorp", "/approve lever:newcorp", "/reject lever:newcorp"} {
		enqueueUpdate(t, srv.URL, int64(i+1), text)
	}
	if report, err := r.Run(t.Context()); err != nil || report.Outcome != "completed" {
		t.Fatal(report, err)
	}
	messages := mockSentMessages(t, srv.URL)
	if len(messages) != 3 {
		t.Fatalf("messages = %d, want one reply per command: %+v", len(messages), messages)
	}
	for _, m := range messages {
		if fmt.Sprint(m["text"]) != "Source discovery is not configured." {
			t.Fatalf("reply %v, want the not-configured notice", m["text"])
		}
	}
	page, err := r.sources.ListSources(t.Context(), 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].SourceID != "greenhouse:orbit" {
		t.Fatalf("sources = %+v, want nothing stored beyond the seed", page.Items)
	}
}
