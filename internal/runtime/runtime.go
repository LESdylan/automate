package runtime

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	mrand "math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/bot"
	"github.com/univers42/jobRadar42/internal/application/control"
	"github.com/univers42/jobRadar42/internal/application/discovery"
	"github.com/univers42/jobRadar42/internal/application/notify"
	"github.com/univers42/jobRadar42/internal/application/sourcediscovery"
	"github.com/univers42/jobRadar42/internal/application/tick"
	"github.com/univers42/jobRadar42/internal/config"
	"github.com/univers42/jobRadar42/internal/domain"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/domain/matching"
	"github.com/univers42/jobRadar42/internal/domain/normalize"
	"github.com/univers42/jobRadar42/internal/domain/scheduling"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	awsclient "github.com/univers42/jobRadar42/internal/infrastructure/aws/client"
	"github.com/univers42/jobRadar42/internal/infrastructure/aws/freetier"
	"github.com/univers42/jobRadar42/internal/infrastructure/aws/schedule"
	"github.com/univers42/jobRadar42/internal/infrastructure/dynamodb"
	"github.com/univers42/jobRadar42/internal/infrastructure/httpfetch"
	"github.com/univers42/jobRadar42/internal/infrastructure/memory"
	"github.com/univers42/jobRadar42/internal/infrastructure/postgres"
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/ashby"
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/greenhouse"
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/lever"
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/rss"
	"github.com/univers42/jobRadar42/internal/infrastructure/sqlite"
	"github.com/univers42/jobRadar42/internal/infrastructure/telegram"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
	"github.com/univers42/jobRadar42/pkg/resourcegovernor/memstore"
)

const purgeInterval = time.Hour
const lambdaMargin = 3 * time.Second
const fetchRequestsPerSecond = 2
const fetchBurstPerHost = 4

func worstCaseFetchRequests(c config.Config) int64 {
	perHost := fetchBurstPerHost + int64(math.Ceil(fetchRequestsPerSecond*c.Tick.Deadline.Seconds()))
	return int64(len(providerHosts(c))) * perHost
}

type clock struct{}

func (clock) Now() time.Time { return time.Now().UTC() }

type settings struct {
	version string
	webhook bool
}

type Option func(*settings)

func WithVersion(version string) Option {
	return func(s *settings) { s.version = version }
}

type Runtime struct {
	Control      *control.Control
	Governor     *rg.Governor
	store        app.StateStore
	sources      app.SourceStore
	jobs         app.JobStore
	matches      app.MatchStore
	applications app.ApplicationStore
	events       app.EventStore
	notifier     *memory.Notifier
	lastTick     atomic.Pointer[time.Time]
	interval     time.Duration
	purge        func(context.Context, time.Time) (int64, error)
	purgeEvery   time.Duration
	close        func() error
	log          *slog.Logger
	execute      func(context.Context, string, time.Time) (tick.Report, error)
	metrics      *recorder
	notify       *notify.Step
	ai           *aiStep
	meter        *dynamodb.Meter
	memoryMB     int
	cost         rg.ResourceCost
	started      atomic.Pointer[time.Time]
	measured     atomic.Pointer[rg.ResourceCost]
	lifecycle    context.Context
	runs         sync.WaitGroup
	webhook      *telegram.Webhook
}

type storage struct {
	state        app.StateStore
	sources      app.SourceStore
	jobs         app.JobStore
	matches      app.MatchStore
	applications app.ApplicationStore
	outbox       app.OutboxStore
	events       app.EventStore
	ledger       rg.Store
	meter        *dynamodb.Meter
	purge        func(context.Context, time.Time) (int64, error)
	close        func() error
}

func awsOptions(c config.Config) awsclient.Options {
	region := c.AWS.Region
	if region == "" {
		region = c.Storage.Region
	}
	return awsclient.Options{Region: region, Endpoint: c.AWS.Endpoint, Emulation: c.AWS.Emulation}
}

func openStorage(ctx context.Context, c config.Config) (storage, error) {
	switch c.Storage.Driver {
	case "sqlite":
		db, err := sqlite.Open(ctx, c.Storage.Path)
		if err != nil {
			return storage{}, fmt.Errorf("open storage: %w", err)
		}
		return storage{
			state: db.State(), sources: db.Sources(), jobs: db.Jobs(), matches: db.Matches(), applications: db.Applications(),
			outbox: db.Outbox(), events: db.Events(), ledger: db.Governor(), purge: db.Purge, close: db.Close,
		}, nil
	case "postgres":
		db, err := postgres.Open(ctx, c.Storage.DSN, postgres.Options{})
		if err != nil {
			return storage{}, fmt.Errorf("open postgres storage from %s: connection or schema initialization failed", c.Storage.DSNEnv)
		}
		return storage{
			state: db.State(), sources: db.Sources(), jobs: db.Jobs(), matches: db.Matches(), applications: db.Applications(),
			outbox: db.Outbox(), events: db.Events(), ledger: db.Governor(), purge: db.Purge, close: db.Close,
		}, nil
	case "dynamodb":
		client, err := awsclient.DynamoDB(ctx, awsclient.Options{Region: c.Storage.Region, Endpoint: c.Storage.Endpoint, Emulation: c.AWS.Emulation})
		if err != nil {
			return storage{}, fmt.Errorf("dynamodb client: %w", err)
		}
		store := dynamodb.New(client, c.Storage.Table)
		return storage{
			state: store, sources: store, jobs: store, matches: store, applications: store,
			outbox: store, events: store, ledger: store, meter: store.Meter(),
		}, nil
	}
	store := memory.New(clock{})
	return storage{state: store, sources: store, jobs: store, matches: store, applications: store, outbox: store, events: store, ledger: memstore.New()}, nil
}

var ErrWebhookMode = errors.New("telegram webhook mode")

func AllowWebhook() Option { return func(s *settings) { s.webhook = true } }

func checkWebhookMode(c config.Config, allowed bool) error {
	switch {
	case c.Telegram.Mode != config.TelegramWebhook:
		return nil
	case !allowed:
		return fmt.Errorf("%w needs a listener: run serve, or set telegram.mode to polling", ErrWebhookMode)
	case c.Telegram.Token == "":
		return fmt.Errorf("%w needs a bot token in %s", ErrWebhookMode, c.Telegram.TokenEnv)
	}
	return nil
}

func New(ctx context.Context, c config.Config, logger *slog.Logger, opts ...Option) (*Runtime, error) {
	var options settings
	for _, opt := range opts {
		opt(&options)
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("runtime config: %w", err)
	}
	if err := checkWebhookMode(c, options.webhook); err != nil {
		return nil, err
	}
	s, err := openStorage(ctx, c)
	if err != nil {
		return nil, err
	}
	return newWithStorage(ctx, c, logger, s, options)
}

func newWithStorage(ctx context.Context, c config.Config, logger *slog.Logger, s storage, options settings) (*Runtime, error) {
	g, err := rg.New(s.ledger, time.Now, c.Policy())
	if err != nil {
		if s.close != nil {
			_ = s.close()
		}
		return nil, fmt.Errorf("create governor: %w", err)
	}
	if c.AWS.ScheduleName != "" {
		kill, err := buildScheduleSwitch(ctx, c)
		if err != nil {
			if s.close != nil {
				_ = s.close()
			}
			return nil, err
		}
		s.state = &hardStop{StateStore: s.state, disable: kill.Disable, log: logger}
	}
	store := s.state
	cost, free := rg.ResourceCost{}, rg.ResourceCost{}
	capacitySeconds := int64(max(c.Tick.Interval, time.Minute) / time.Second)
	for _, l := range c.Governor.Limits {
		free[l.Resource] = 0
		cost[l.Resource] = 0
		switch l.Resource {
		case "ticks", "heartbeats", "scheduler_invocations", "lambda_requests":
			cost[l.Resource] = 1
		case "lambda_gb_seconds":
			cost[l.Resource] = BilledGBSeconds(c.Tick.Deadline+lambdaMargin, c.AWS.MemoryMB)
		case "dynamodb_read_units":
			cost[l.Resource] = c.Storage.ReadUnits * capacitySeconds
		case "dynamodb_write_units":
			cost[l.Resource] = c.Storage.WriteUnits * capacitySeconds
		case "http_requests":
			cost[l.Resource] = worstCaseFetchRequests(c)
		case "inference_operations":
			if c.AI.Enabled {
				cost[l.Resource] = int64(c.AI.MaxPerTick)
			}
		}
	}
	var chatID int64
	if c.Telegram.ChatID != 0 {
		chatID = c.Telegram.ChatID
	} else if len(c.Telegram.AllowedUserIDs) > 0 {
		chatID = c.Telegram.AllowedUserIDs[0]
	}
	messenger, webhook, err := buildMessenger(c, logger)
	if err != nil {
		if s.close != nil {
			_ = s.close()
		}
		return nil, err
	}
	budget, err := time.ParseDuration(c.Discovery.SourceBudget)
	if err != nil {
		if s.close != nil {
			_ = s.close()
		}
		return nil, fmt.Errorf("source budget: %w", err)
	}
	notifier := &memory.Notifier{}
	var notices app.Notifier = notifier
	if messenger != nil {
		notices = messenger
	}
	ctl := control.New(control.Deps{Store: store, Governor: g, Notifier: notices, ChatID: chatID, NoticeCost: free, Usage: g, Events: s.events, Clock: clock{}})
	var rec *recorder
	if c.Metrics.Enabled {
		rec, err = newRecorder(ctx, c, g, s.outbox, logger, options.version)
		if err != nil {
			if s.close != nil {
				_ = s.close()
			}
			return nil, err
		}
	}
	providers, err := buildProviders(c, rec)
	if err != nil {
		if s.close != nil {
			_ = s.close()
		}
		return nil, err
	}
	var srcDisc *sourcediscovery.Service
	if c.SourceDiscovery.Enabled {
		srcDisc, err = buildSourceDiscovery(c, s, g, providers)
		if err != nil {
			if s.close != nil {
				_ = s.close()
			}
			return nil, err
		}
	}
	disc, err := buildDiscovery(ctx, c, s, providers, srcDisc)
	if err != nil {
		if s.close != nil {
			_ = s.close()
		}
		return nil, err
	}
	ai, err := buildAI(c, s, logger)
	if err != nil {
		if s.close != nil {
			_ = s.close()
		}
		return nil, err
	}
	if err := seedCandidate(ctx, s, c); err != nil {
		if s.close != nil {
			_ = s.close()
		}
		return nil, err
	}
	if err := queueCandidateFiles(c, srcDisc); err != nil {
		if s.close != nil {
			_ = s.close()
		}
		return nil, err
	}
	usage, err := buildUsageProvider(ctx, c, s.ledger)
	if err != nil {
		if s.close != nil {
			_ = s.close()
		}
		return nil, err
	}
	r := &Runtime{Control: ctl, Governor: g, store: store, sources: s.sources, jobs: s.jobs, matches: s.matches, applications: s.applications, events: s.events, notifier: notifier, interval: c.Tick.Interval, purge: s.purge, purgeEvery: purgeInterval, close: s.close, log: logger, metrics: rec, ai: ai, meter: s.meter, memoryMB: c.AWS.MemoryMB, cost: cost, lifecycle: ctx, webhook: webhook}
	steps := []tick.Step{controlStep{ctl: ctl, clock: clock{}, log: logger}}
	if usage != nil {
		steps = append(steps, usageStep{provider: usage, governor: g, log: logger})
	}
	if messenger != nil {
		steps = append(steps, buildBot(c, s, g, ctl, messenger, logger, srcDisc))
	}
	steps = append(steps, disc)
	if ai != nil {
		steps = append(steps, ai)
	}
	if c.SourceDiscovery.Enabled {
		steps = append(steps, srcDisc)
	}
	if messenger != nil {
		r.notify = buildNotify(c, s, messenger, logger, budget)
		steps = append(steps, r.notify)
	}
	steps = append(steps, heartbeat{store})
	r.execute = tick.New(tick.Config{Deadline: c.Tick.Deadline, LeaseName: "tick", LeaseTTL: c.Tick.LeaseTTL, WorstCase: cost, ControlCost: free, Measure: r.measure},
		tick.Deps{Governor: g, State: store, Reservations: s.ledger, Control: ctl}, steps...).Execute
	return r, nil
}

func buildScheduleSwitch(ctx context.Context, c config.Config) (*schedule.Switch, error) {
	client, err := awsclient.Scheduler(ctx, awsOptions(c))
	if err != nil {
		return nil, fmt.Errorf("scheduler client: %w", err)
	}
	return schedule.New(client, c.AWS.ScheduleName), nil
}

func buildUsageProvider(ctx context.Context, c config.Config, ledger rg.Store) (app.UsageProvider, error) {
	if len(c.AWS.FreeTier.Mappings) == 0 {
		return nil, nil
	}
	interval, err := c.AWS.FreeTier.Every()
	if err != nil {
		return nil, err
	}
	client, err := awsclient.FreeTier(ctx, awsOptions(c))
	if err != nil {
		return nil, fmt.Errorf("free tier client: %w", err)
	}
	mappings := make([]freetier.Mapping, 0, len(c.AWS.FreeTier.Mappings))
	for _, m := range c.AWS.FreeTier.Mappings {
		mappings = append(mappings, freetier.Mapping{Resource: m.Resource, Service: m.Service, UsageType: m.UsageType, Unit: m.Unit})
	}
	provider, err := freetier.New(client, ledger, freetier.Config{Interval: interval, MaxPages: c.AWS.FreeTier.MaxPages, PageSize: c.AWS.FreeTier.PageSize, Mappings: mappings}, time.Now)
	if err != nil {
		return nil, fmt.Errorf("free tier provider: %w", err)
	}
	return provider, nil
}

func buildMessenger(c config.Config, logger *slog.Logger) (app.Messenger, *telegram.Webhook, error) {
	if c.Telegram.Token == "" {
		return nil, nil, nil
	}
	client, err := telegram.New(telegram.Config{BaseURL: c.Telegram.APIBaseURL, Token: c.Telegram.Token})
	if err != nil {
		return nil, nil, fmt.Errorf("telegram client: %w", err)
	}
	if c.Telegram.Mode != config.TelegramWebhook {
		return client, nil, nil
	}
	inbox := &telegram.Inbox{}
	webhook, err := telegram.NewWebhook(telegram.WebhookConfig{
		Path:           c.Telegram.Webhook.Path,
		Secret:         c.Telegram.Webhook.Secret,
		AllowedUserIDs: c.Telegram.AllowedUserIDs,
		Log:            logger,
	}, inbox)
	if err != nil {
		return nil, nil, err
	}
	return inbox.Messenger(client), webhook, nil
}

func buildBot(c config.Config, s storage, g *rg.Governor, ctl *control.Control, messenger app.Messenger, logger *slog.Logger, srcDisc *sourcediscovery.Service) *bot.Step {
	hosts := make(map[sources.Provider]string, 3)
	for _, provider := range []sources.Provider{sources.Greenhouse, sources.Lever, sources.Ashby} {
		hosts[provider] = hostFor(c, provider)
	}
	return bot.New(bot.Deps{
		Messenger:    messenger,
		State:        s.state,
		Sources:      s.sources,
		Jobs:         s.jobs,
		Matches:      s.matches,
		Applications: s.applications,
		Governor:     g,
		Usage:        g,
		Control:      ctl,
		Discovery:    srcDisc,
		Clock:        clock{},
		Log:          logger,
	}, bot.Config{
		AllowedUserIDs: c.Telegram.AllowedUserIDs,
		AdminUserIDs:   c.Telegram.AdminUserIDs,
		UserIDs:        c.Discovery.UserIDs,
		Hosts:          hosts,
	})
}

func buildNotify(c config.Config, s storage, messenger app.Messenger, logger *slog.Logger, budget time.Duration) *notify.Step {
	return notify.New(notify.Deps{
		Outbox:   s.outbox,
		Jobs:     s.jobs,
		Matches:  s.matches,
		Notifier: messenger,
		Clock:    clock{},
		Log:      logger,
	}, notify.Config{MaxMessages: c.Telegram.MaxMessagesPerTick, MessageBudget: budget})
}

func buildDiscovery(ctx context.Context, c config.Config, s storage, providers map[sources.Provider]app.Provider, srcDisc *sourcediscovery.Service) (*discovery.Step, error) {
	budget, err := time.ParseDuration(c.Discovery.SourceBudget)
	if err != nil {
		return nil, fmt.Errorf("source budget: %w", err)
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
	if srcDisc != nil {
		deps.ReportJobURLs = srcDisc.RecordJobURLs
	}
	return discovery.New(deps, cfg), nil
}

func buildProviders(c config.Config, rec *recorder) (map[sources.Provider]app.Provider, error) {
	client, err := httpfetch.New(httpfetch.Config{
		AllowedHosts:         providerHosts(c),
		AllowPrivateNetworks: c.Providers.AllowPrivateNetworks,
		PerHostRate:          fetchRequestsPerSecond,
		PerHostBurst:         fetchBurstPerHost,
	}, nil, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch client: %w", err)
	}
	providers := map[sources.Provider]app.Provider{
		sources.Greenhouse: greenhouse.New(client, c.Providers.Greenhouse),
		sources.Lever:      lever.New(client, c.Providers.Lever),
		sources.Ashby:      ashby.New(client, c.Providers.Ashby),
	}
	if len(c.Providers.Feeds) > 0 {
		adapter, err := rss.New(client, c.Providers.Feeds)
		if err != nil {
			return nil, fmt.Errorf("rss provider: %w", err)
		}
		providers[sources.RSS] = adapter
	}
	if rec != nil {
		for name, provider := range providers {
			providers[name] = instrumentedProvider{provider: name, inner: provider, rec: rec}
		}
	}
	return providers, nil
}

func buildSourceDiscovery(c config.Config, s storage, g *rg.Governor, providers map[sources.Provider]app.Provider) (*sourcediscovery.Service, error) {
	return sourcediscovery.New(sourcediscovery.Deps{
		Sources: s.sources, Events: s.events, Providers: providers, Governor: g, Clock: clock{},
	}, sourcediscovery.Config{
		AutoActivate:          c.SourceDiscovery.AutoActivate,
		MaxValidationsPerTick: c.SourceDiscovery.MaxValidationsPerTick,
		MaxIntakePerTick:      c.SourceDiscovery.MaxIntakePerTick,
		MaxPending:            c.SourceDiscovery.MaxPending,
		MaxSources:            c.Discovery.MaxSources,
	})
}

func queueCandidateFiles(c config.Config, svc *sourcediscovery.Service) error {
	if svc == nil {
		return nil
	}
	var lines []string
	for _, path := range c.SourceDiscovery.CandidateFiles {
		fileLines, err := readCandidateFile(path)
		if err != nil {
			return err
		}
		lines = append(lines, fileLines...)
	}
	svc.QueueFileLines(lines)
	return nil
}

func readCandidateFile(path string) ([]string, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("open candidate directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	file, err := root.Open(filepath.Base(path))
	if err != nil {
		return nil, fmt.Errorf("open candidate file: %w", err)
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	var lines []string
	for count := 0; scanner.Scan(); count++ {
		if count >= 1000 {
			break
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read candidate file: %w", err)
	}
	return lines, nil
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
	for _, feed := range c.Providers.Feeds {
		u, err := url.Parse(feed)
		if err != nil {
			continue
		}
		host := strings.ToLower(u.Hostname())
		if host != "" && !seen[host] {
			seen[host] = true
			hosts = append(hosts, host)
		}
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

func seedCandidate(ctx context.Context, s storage, c config.Config) error {
	if c.Candidate.UserID == "" {
		return nil
	}
	user := c.CandidateUser()
	if _, err := s.matches.GetUser(ctx, user.UserID); errors.Is(err, app.ErrNotFound) {
		if err := s.matches.PutUser(ctx, user, 0); err != nil {
			return fmt.Errorf("seed candidate user: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("seed candidate user: %w", err)
	}
	profile := c.CandidateProfile()
	storedProfile, err := s.matches.GetProfile(ctx, profile.UserID)
	if errors.Is(err, app.ErrNotFound) {
		if err := s.matches.PutProfile(ctx, profile, 0); err != nil {
			return fmt.Errorf("seed candidate profile: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("seed candidate profile: %w", err)
	} else {
		profile.Version = storedProfile.Version
		if !reflect.DeepEqual(profile, storedProfile) {
			if err := s.matches.PutProfile(ctx, profile, storedProfile.Version); err != nil {
				return fmt.Errorf("update candidate profile: %w", err)
			}
		}
	}
	prefs := c.CandidatePreferences()
	storedPrefs, err := s.matches.GetPreferences(ctx, prefs.UserID)
	if errors.Is(err, app.ErrNotFound) {
		if err := s.matches.PutPreferences(ctx, prefs, 0); err != nil {
			return fmt.Errorf("seed candidate preferences: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("seed candidate preferences: %w", err)
	} else {
		prefs.Version = storedPrefs.Version
		if !reflect.DeepEqual(prefs, storedPrefs) {
			if err := s.matches.PutPreferences(ctx, prefs, storedPrefs.Version); err != nil {
				return fmt.Errorf("update candidate preferences: %w", err)
			}
		}
	}
	return nil
}

func BilledGBSeconds(elapsed time.Duration, memoryMB int) int64 {
	if elapsed <= 0 || memoryMB <= 0 {
		return 0
	}
	millis := int64(elapsed / time.Millisecond)
	if elapsed%time.Millisecond != 0 {
		millis++
	}
	const unitsPerGBSecond = 1024 * 1000
	return (millis*int64(memoryMB) + unitsPerGBSecond - 1) / unitsPerGBSecond
}

func (r *Runtime) measure(elapsed time.Duration, counters tick.Counters) rg.ResourceCost {
	billed := elapsed
	if started := r.started.Load(); started != nil {
		billed = max(billed, time.Since(*started))
	}
	var capacity dynamodb.Capacity
	if r.meter != nil {
		capacity = r.meter.Snapshot()
		r.meter.Reset()
	}
	actual := rg.ResourceCost{}
	for resource := range r.cost {
		switch resource {
		case "ticks", "heartbeats", "scheduler_invocations", "lambda_requests":
			actual[resource] = 1
		case "lambda_gb_seconds":
			actual[resource] = BilledGBSeconds(billed, r.memoryMB)
		case "dynamodb_read_units":
			actual[resource] = int64(math.Ceil(capacity.Read))
		case "dynamodb_write_units":
			actual[resource] = int64(math.Ceil(capacity.Write))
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
		case "inference_operations":
			if r.ai != nil {
				actual[resource] = r.ai.dispatched.Load()
			}
		default:
			actual[resource] = r.cost[resource]
		}
	}
	clone := maps.Clone(actual)
	r.measured.Store(&clone)
	return actual
}

func (r *Runtime) Webhook() *telegram.Webhook { return r.webhook }

func (r *Runtime) Close() error {
	r.runs.Wait()
	if r.close == nil {
		return nil
	}
	return r.close()
}

type controlStep struct {
	ctl   *control.Control
	clock app.Clock
	log   *slog.Logger
}

func (controlStep) Name() string { return "control" }

func (controlStep) Control() bool { return true }

func (s controlStep) Run(ctx context.Context, _ *tick.Run) error {
	at := s.clock.Now()
	_, usage, err := s.ctl.Observe(ctx)
	if err != nil {
		return fmt.Errorf("control status: %w", err)
	}
	if err := s.ctl.ReportQuota(ctx, usage, at); err != nil {
		s.log.WarnContext(ctx, "quota events", "error", err)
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
	report, _, err := r.RunMeasured(ctx, time.Now())
	return report, err
}

func (r *Runtime) RunMeasured(ctx context.Context, started time.Time) (tick.Report, rg.ResourceCost, error) {
	r.started.Store(&started)
	r.measured.Store(nil)
	if r.ai != nil {
		r.ai.dispatched.Store(0)
	}
	id := rand.Text()
	begin := time.Now()
	report, err := r.execute(ctx, id, time.Now().UTC())
	elapsed := time.Since(begin)
	r.lastTick.Store(new(time.Now()))
	if r.metrics != nil {
		r.metrics.tick(report.Outcome, elapsed, report.Steps, report.Mode)
		if r.notify != nil {
			notices := r.notify.Result()
			r.metrics.notifications(notices.Sent, notices.Failed)
		}
	}
	level := slog.LevelInfo
	if err != nil {
		level = slog.LevelError
	}
	var measured rg.ResourceCost
	if last := r.measured.Load(); last != nil {
		measured = *last
	}
	attrs := []any{"correlation_id", id, "outcome", report.Outcome, "mode", report.Mode}
	if r.meter != nil {
		attrs = append(attrs, "dynamodb_read_units", measured["dynamodb_read_units"], "dynamodb_write_units", measured["dynamodb_write_units"])
	}
	if errors.Is(err, rg.ErrClock) {
		attrs = append(attrs, "clock", "refused", "remedy", "admin reset-clock")
	}
	r.log.Log(ctx, level, "tick", attrs...)
	if err != nil {
		return report, measured, fmt.Errorf("execute tick: %w", err)
	}
	return report, measured, nil
}

type hardStop struct {
	app.StateStore
	disable func(context.Context) error
	log     *slog.Logger
	mu      sync.Mutex
	last    string
}

func (h *hardStop) AppendTransition(ctx context.Context, state domain.SystemState, expected int64, event events.Envelope) error {
	if err := h.StateStore.AppendTransition(ctx, state, expected, event); err != nil {
		return err
	}
	if event.Type != events.SystemPaused {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last == event.IdempotencyKey {
		return nil
	}
	h.last = event.IdempotencyKey
	if err := h.disable(ctx); err != nil {
		h.log.ErrorContext(ctx, "hard stop", "error", err)
	}
	return nil
}

type usageStep struct {
	provider app.UsageProvider
	governor interface {
		Reconcile(context.Context, rg.UsageSnapshot) error
	}
	log *slog.Logger
}

func (usageStep) Name() string { return "usage" }

func (usageStep) Control() bool { return true }

func (s usageStep) Run(ctx context.Context, _ *tick.Run) error {
	snapshot, err := s.provider.Usage(ctx)
	if err != nil {
		s.log.WarnContext(ctx, "usage refresh", "error", err)
		return nil
	}
	if err := s.governor.Reconcile(ctx, snapshot); err != nil {
		s.log.WarnContext(ctx, "usage reconcile", "error", err)
	}
	return nil
}

func (r *Runtime) Serve(ctx context.Context) error {
	if r.metrics != nil {
		r.metrics.begin()
	}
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
