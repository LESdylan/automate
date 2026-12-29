package runtime

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	mrand "math/rand/v2"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/control"
	"github.com/univers42/jobRadar42/internal/application/discovery"
	"github.com/univers42/jobRadar42/internal/application/tick"
	"github.com/univers42/jobRadar42/internal/config"
	"github.com/univers42/jobRadar42/internal/domain/matching"
	"github.com/univers42/jobRadar42/internal/domain/normalize"
	"github.com/univers42/jobRadar42/internal/domain/scheduling"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	"github.com/univers42/jobRadar42/internal/infrastructure/httpfetch"
	"github.com/univers42/jobRadar42/internal/infrastructure/memory"
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/ashby"
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/greenhouse"
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/lever"
	"github.com/univers42/jobRadar42/internal/infrastructure/sqlite"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
	"github.com/univers42/jobRadar42/pkg/resourcegovernor/memstore"
)

const purgeInterval = time.Hour

type clock struct{}

func (clock) Now() time.Time { return time.Now().UTC() }

type Runtime struct {
	Control    *control.Control
	Governor   *rg.Governor
	store      app.StateStore
	sources    app.SourceStore
	jobs       app.JobStore
	notifier   *memory.Notifier
	lastTick   atomic.Pointer[time.Time]
	interval   time.Duration
	purge      func(context.Context, time.Time) (int64, error)
	purgeEvery time.Duration
	close      func() error
	log        *slog.Logger
	execute    func(context.Context, string, time.Time) (tick.Report, error)
}

type storage struct {
	state   app.StateStore
	sources app.SourceStore
	jobs    app.JobStore
	matches app.MatchStore
	outbox  app.OutboxStore
	events  app.EventStore
	ledger  rg.Store
	purge   func(context.Context, time.Time) (int64, error)
	close   func() error
}

func openStorage(ctx context.Context, c config.Config) (storage, error) {
	if c.Storage.Driver == "sqlite" {
		db, err := sqlite.Open(ctx, c.Storage.Path)
		if err != nil {
			return storage{}, fmt.Errorf("open storage: %w", err)
		}
		return storage{
			state: db.State(), sources: db.Sources(), jobs: db.Jobs(), matches: db.Matches(),
			outbox: db.Outbox(), events: db.Events(), ledger: db.Governor(), purge: db.Purge, close: db.Close,
		}, nil
	}
	store := memory.New(clock{})
	return storage{state: store, sources: store, jobs: store, matches: store, outbox: store, events: store, ledger: memstore.New()}, nil
}

func New(ctx context.Context, c config.Config, logger *slog.Logger) (*Runtime, error) {
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("runtime config: %w", err)
	}
	s, err := openStorage(ctx, c)
	if err != nil {
		return nil, err
	}
	g, err := rg.New(s.ledger, time.Now, c.Policy())
	if err != nil {
		if s.close != nil {
			_ = s.close()
		}
		return nil, fmt.Errorf("create governor: %w", err)
	}
	store := s.state
	cost, free := rg.ResourceCost{}, rg.ResourceCost{}
	for _, l := range c.Governor.Limits {
		free[l.Resource] = 0
		cost[l.Resource] = 0
		switch l.Resource {
		case "ticks", "heartbeats", "scheduler_invocations":
			cost[l.Resource] = 1
		}
	}
	var chatID int64
	if len(c.Telegram.AllowedUserIDs) > 0 {
		chatID = c.Telegram.AllowedUserIDs[0]
	}
	notifier := &memory.Notifier{}
	ctl := control.New(control.Deps{Store: store, Governor: g, Notifier: notifier, ChatID: chatID, NoticeCost: free})
	disc, err := buildDiscovery(ctx, c, s)
	if err != nil {
		if s.close != nil {
			_ = s.close()
		}
		return nil, err
	}
	r := &Runtime{Control: ctl, Governor: g, store: store, sources: s.sources, jobs: s.jobs, notifier: notifier, interval: c.Tick.Interval, purge: s.purge, purgeEvery: purgeInterval, close: s.close, log: logger}
	r.execute = tick.New(tick.Config{Deadline: c.Tick.Deadline, LeaseName: "tick", LeaseTTL: c.Tick.LeaseTTL, WorstCase: cost, ControlCost: free, Measure: measureCost(cost)},
		tick.Deps{Governor: g, State: store, Reservations: s.ledger, Control: ctl}, controlStep{ctl}, disc, heartbeat{store}).Execute
	return r, nil
}

func buildDiscovery(ctx context.Context, c config.Config, s storage) (*discovery.Step, error) {
	budget, err := time.ParseDuration(c.Discovery.SourceBudget)
	if err != nil {
		return nil, fmt.Errorf("source budget: %w", err)
	}
	providers, err := buildProviders(c)
	if err != nil {
		return nil, err
	}
	if err := seedSources(ctx, s, c); err != nil {
		return nil, err
	}
	cfg := discovery.Config{
		Policy:          scheduling.DefaultPolicy(),
		Lexicon:         normalize.DefaultLexicon(),
		Matching:        matching.DefaultConfig(),
		NotifyThreshold: c.Discovery.NotifyThreshold,
		UserIDs:         c.Discovery.UserIDs,
		SourceBudget:    budget,
		MaxSources:      c.Discovery.MaxSources,
	}
	deps := discovery.Deps{
		Sources:   s.sources,
		Jobs:      s.jobs,
		Matches:   s.matches,
		Outbox:    s.outbox,
		Events:    s.events,
		Providers: providers,
		Clock:     clock{},
		Jitter:    mrand.Float64,
	}
	return discovery.New(deps, cfg), nil
}

func buildProviders(c config.Config) (map[sources.Provider]app.Provider, error) {
	client, err := httpfetch.New(httpfetch.Config{
		AllowedHosts:         providerHosts(c),
		AllowPrivateNetworks: c.Providers.AllowPrivateNetworks,
	}, nil, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch client: %w", err)
	}
	return map[sources.Provider]app.Provider{
		sources.Greenhouse: greenhouse.New(client, c.Providers.Greenhouse),
		sources.Lever:      lever.New(client, c.Providers.Lever),
		sources.Ashby:      ashby.New(client, c.Providers.Ashby),
	}, nil
}

func hostFor(c config.Config, provider sources.Provider) string {
	var raw, production string
	switch provider {
	case sources.Greenhouse:
		raw, production = c.Providers.Greenhouse, "https://boards-api.greenhouse.io"
	case sources.Lever:
		raw, production = c.Providers.Lever, "https://api.lever.co"
	case sources.Ashby:
		raw, production = c.Providers.Ashby, "https://api.ashbyhq.com"
	}
	if raw == "" {
		raw = production
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func providerHosts(c config.Config) []string {
	seen := make(map[string]bool)
	var hosts []string
	for _, provider := range []sources.Provider{sources.Greenhouse, sources.Lever, sources.Ashby} {
		host := hostFor(c, provider)
		if host != "" && !seen[host] {
			seen[host] = true
			hosts = append(hosts, host)
		}
	}
	if c.Providers.Lever == "" && !seen["api.eu.lever.co"] {
		hosts = append(hosts, "api.eu.lever.co")
	}
	return hosts
}

func seedSources(ctx context.Context, s storage, c config.Config) error {
	for _, seed := range c.Discovery.Seeds {
		id, err := sources.NewID(sources.Provider(seed.Provider), seed.Token)
		if err != nil {
			return fmt.Errorf("seed source: %w", err)
		}
		priority := sources.Priority(seed.Priority)
		if priority == "" {
			priority = sources.Normal
		}
		companyID := "co-" + strings.ToLower(seed.Token)
		if _, err := s.sources.GetCompany(ctx, companyID); errors.Is(err, app.ErrNotFound) {
			if err := s.sources.PutCompany(ctx, sources.Company{CompanyID: companyID, Name: seed.CompanyName}, 0); err != nil {
				return fmt.Errorf("seed company: %w", err)
			}
		} else if err != nil {
			return fmt.Errorf("seed company: %w", err)
		}
		if _, err := s.sources.GetSource(ctx, id); errors.Is(err, app.ErrNotFound) {
			source := sources.Source{
				SourceID:    id,
				CompanyID:   companyID,
				CompanyName: seed.CompanyName,
				Provider:    sources.Provider(seed.Provider),
				Token:       seed.Token,
				Host:        hostFor(c, sources.Provider(seed.Provider)),
				Enabled:     true,
				Priority:    priority,
				State:       sources.Active,
			}
			if err := s.sources.PutSource(ctx, source, 0); err != nil {
				return fmt.Errorf("seed source: %w", err)
			}
		} else if err != nil {
			return fmt.Errorf("seed source: %w", err)
		}
	}
	return nil
}

func measureCost(cost rg.ResourceCost) func(time.Duration, tick.Counters) rg.ResourceCost {
	return func(_ time.Duration, counters tick.Counters) rg.ResourceCost {
		actual := rg.ResourceCost{}
		for resource := range cost {
			switch resource {
			case "ticks", "heartbeats", "scheduler_invocations":
				actual[resource] = 1
			case "http_requests":
				actual[resource] = counters.Requests
			case "http_bytes_in":
				actual[resource] = counters.BytesIn
			case "http_bytes_out":
				actual[resource] = counters.BytesOut
			case "jobs_processed":
				actual[resource] = counters.Items
			case "notifications":
				actual[resource] = counters.Messages
			default:
				actual[resource] = 0
			}
		}
		return actual
	}
}

func (r *Runtime) Close() error {
	if r.close == nil {
		return nil
	}
	return r.close()
}

type controlStep struct{ ctl *control.Control }

func (controlStep) Name() string { return "control" }

func (controlStep) Control() bool { return true }

func (s controlStep) Run(ctx context.Context, _ *tick.Run) error {
	if _, err := s.ctl.Status(ctx); err != nil {
		return fmt.Errorf("control status: %w", err)
	}
	return nil
}

type heartbeat struct{ store app.StateStore }

func (heartbeat) Name() string { return "heartbeat" }

func (heartbeat) Control() bool { return false }

func (s heartbeat) Run(ctx context.Context, run *tick.Run) error {
	state, err := s.store.GetState(ctx)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return fmt.Errorf("heartbeat state: %w", err)
	}
	if state.Paused || state.ManualPause {
		return rg.ErrPaused
	}
	state.Mode = string(run.Mode)
	if err := s.store.PutState(ctx, state, state.Version); err != nil {
		return fmt.Errorf("write heartbeat state: %w", err)
	}
	cursor, err := s.store.GetCursor(ctx, "heartbeat")
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return fmt.Errorf("heartbeat cursor: %w", err)
	}
	if err := s.store.AdvanceCursor(ctx, "heartbeat", time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z"), cursor.Version); err != nil {
		return fmt.Errorf("record heartbeat: %w", err)
	}
	return nil
}

func (r *Runtime) Run(ctx context.Context) (tick.Report, error) {
	id := rand.Text()
	report, err := r.execute(ctx, id, time.Now().UTC())
	r.lastTick.Store(new(time.Now()))
	level := slog.LevelInfo
	if err != nil {
		level = slog.LevelError
	}
	r.log.Log(ctx, level, "tick", "correlation_id", id, "outcome", report.Outcome, "mode", report.Mode)
	if err != nil {
		return report, fmt.Errorf("execute tick: %w", err)
	}
	return report, nil
}

func (r *Runtime) Serve(ctx context.Context) error {
	timer := time.NewTicker(r.interval)
	defer timer.Stop()
	var purged time.Time
	for ctx.Err() == nil {
		if r.purge != nil && (purged.IsZero() || time.Since(purged) >= r.purgeEvery) {
			purged = time.Now()
			if removed, err := r.purge(ctx, purged); err != nil {
				r.log.ErrorContext(ctx, "purge", "error", err)
			} else {
				r.log.DebugContext(ctx, "purge", "removed", removed)
			}
		}
		_, _ = r.Run(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
	}
	return nil
}

func (r *Runtime) Ready(ctx context.Context) (*time.Duration, error) {
	if _, err := r.store.GetState(ctx); err != nil && !errors.Is(err, app.ErrNotFound) {
		return nil, fmt.Errorf("read system state: %w", err)
	}
	at := r.lastTick.Load()
	if at == nil {
		return nil, nil
	}
	return new(time.Since(*at)), nil
}
