package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/LESdylan/automate/internal/domain/sources"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

const (
	TelegramPolling = "polling"
	TelegramWebhook = "webhook"
)

var ErrWebhookSecret = errors.New("telegram webhook secret missing or malformed")

type Limit struct {
	Resource          string `json:"resource"`
	Period            string `json:"period"`
	Class             string `json:"class"`
	Limit             int64  `json:"limit"`
	CutoffBasisPoints int    `json:"cutoff_basis_points"`
}

func (l *Limit) UnmarshalJSON(data []byte) error {
	type plain Limit
	var value plain
	if err := decode(data, &value); err != nil {
		return fmt.Errorf("limit: %w", err)
	}
	*l = Limit(value)
	return nil
}

type UsageMapping struct {
	Resource  string `json:"resource"`
	Service   string `json:"service"`
	UsageType string `json:"usage_type"`
	Unit      string `json:"unit"`
}

type AIConfig struct {
	Enabled        bool    `json:"enabled"`
	BaseURL        string  `json:"base_url"`
	Model          string  `json:"model"`
	Timeout        string  `json:"timeout"`
	MaxPerTick     int     `json:"max_per_tick"`
	MaxPerDay      int     `json:"max_per_day"`
	MinUnknown     int     `json:"min_unknown"`
	HighValueScore int     `json:"high_value_score"`
	MinConfidence  float64 `json:"min_confidence"`
	AllowRemote    bool    `json:"allow_remote"`
}

func (a AIConfig) Every() (time.Duration, error) {
	d, err := time.ParseDuration(a.Timeout)
	if err != nil {
		return 0, fmt.Errorf("ai timeout: %w", err)
	}
	return d, nil
}

type FreeTier struct {
	Interval string         `json:"interval"`
	MaxPages int            `json:"max_pages"`
	PageSize int            `json:"page_size"`
	Mappings []UsageMapping `json:"mappings"`
}

func (f FreeTier) Every() (time.Duration, error) {
	d, err := time.ParseDuration(f.Interval)
	if err != nil {
		return 0, fmt.Errorf("free tier interval: %w", err)
	}
	return d, nil
}

type Config struct {
	Storage struct {
		Driver     string `json:"driver"`
		Path       string `json:"path"`
		Table      string `json:"table"`
		Endpoint   string `json:"endpoint"`
		Region     string `json:"region"`
		DSNEnv     string `json:"dsn_env"`
		DSN        string `json:"-"`
		ReadUnits  int64  `json:"read_units"`
		WriteUnits int64  `json:"write_units"`
	} `json:"storage"`
	AWS struct {
		Region             string   `json:"region"`
		Endpoint           string   `json:"endpoint"`
		Emulation          bool     `json:"emulation"`
		ScheduleName       string   `json:"schedule_name"`
		TelegramTokenParam string   `json:"telegram_token_param"`
		MemoryMB           int      `json:"memory_mb"`
		LogLineBytes       int64    `json:"log_line_bytes"`
		FreeTier           FreeTier `json:"free_tier"`
	} `json:"aws"`
	Tick struct {
		Interval time.Duration
		Deadline time.Duration
		LeaseTTL time.Duration
	} `json:"-"`
	Governor struct {
		Limits          []Limit `json:"limits"`
		RequireSnapshot bool    `json:"require_snapshot"`
		MaxClockAdvance string  `json:"max_clock_advance"`
	} `json:"governor"`
	HTTP struct {
		Listen                   string `json:"listen"`
		Enabled                  bool   `json:"enabled"`
		TokenEnv                 string `json:"token_env"`
		Token                    string `json:"-"`
		MaxBodyBytes             int64  `json:"max_body_bytes"`
		MaxQueryBytes            int    `json:"max_query_bytes"`
		MaxHeaderBytes           int    `json:"max_header_bytes"`
		MaxInFlight              int    `json:"max_in_flight"`
		AuthRateLimit            int    `json:"auth_rate_limit"`
		RetryAfterSeconds        int    `json:"retry_after_seconds"`
		ReadTimeoutSeconds       int    `json:"read_timeout_seconds"`
		WriteTimeoutSeconds      int    `json:"write_timeout_seconds"`
		IdleTimeoutSeconds       int    `json:"idle_timeout_seconds"`
		ReadHeaderTimeoutSeconds int    `json:"read_header_timeout_seconds"`
	} `json:"http"`
	Metrics struct {
		Enabled bool   `json:"enabled"`
		Listen  string `json:"listen"`
	} `json:"metrics"`
	AI        AIConfig `json:"ai"`
	Providers struct {
		Greenhouse           string            `json:"greenhouse"`
		Lever                string            `json:"lever"`
		Ashby                string            `json:"ashby"`
		Workable             string            `json:"workable"`
		Himalayas            string            `json:"himalayas"`
		Feeds                map[string]string `json:"feeds"`
		AllowPrivateNetworks bool              `json:"allow_private_networks"`
		UserAgent            string            `json:"user_agent"`
	} `json:"providers"`
	Telegram struct {
		APIBaseURL                    string  `json:"api_base_url"`
		TokenEnv                      string  `json:"token_env"`
		Token                         string  `json:"-"`
		AllowedUserIDs                []int64 `json:"allowed_user_ids"`
		AdminUserIDs                  []int64 `json:"admin_user_ids"`
		ChatID                        int64   `json:"chat_id"`
		MaxMessagesPerTick            int     `json:"max_messages_per_tick"`
		MaxNotificationsPerUserPerDay int     `json:"max_notifications_per_user_per_day"`
		PlacePhotos                   bool    `json:"place_photos"`
		Mode                          string  `json:"mode"`
		Webhook                       struct {
			Listen    string `json:"listen"`
			Path      string `json:"path"`
			SecretEnv string `json:"secret_env"`
			Secret    string `json:"-"`
		} `json:"webhook"`
	} `json:"telegram"`
	Discovery struct {
		NotifyThreshold          int          `json:"notify_threshold"`
		MaxPostingAgeDays        int          `json:"max_posting_age_days"`
		MaxSources               int          `json:"max_sources"`
		SourceBudget             string       `json:"source_budget"`
		MaxMatchesPerUserPerTick int          `json:"max_matches_per_user_per_tick"`
		UserIDs                  []string     `json:"user_ids"`
		Seeds                    []SourceSeed `json:"seeds"`
	} `json:"discovery"`
	SourceDiscovery struct {
		Enabled               bool     `json:"enabled"`
		AutoActivate          bool     `json:"auto_activate"`
		MaxValidationsPerTick int      `json:"max_validations_per_tick"`
		MaxIntakePerTick      int      `json:"max_intake_per_tick"`
		MaxPerDay             int64    `json:"max_per_day"`
		MaxPending            int      `json:"max_pending"`
		CandidateFiles        []string `json:"candidate_files"`
	} `json:"source_discovery"`
	Candidate Candidate `json:"candidate"`
	Users     []User    `json:"users"`
	Log       struct {
		Level string `json:"level"`
	} `json:"log"`
}

type SourceSeed struct {
	Provider    string `json:"provider"`
	Token       string `json:"token"`
	CompanyName string `json:"company_name"`
	Priority    string `json:"priority"`
}

func Default() Config {
	var c Config
	c.Storage.Driver = "memory"
	c.Storage.DSNEnv = "JOBRADAR_POSTGRES_DSN"
	c.Storage.ReadUnits, c.Storage.WriteUnits = 10, 15
	c.AWS.MemoryMB, c.AWS.LogLineBytes = 256, 400
	c.AWS.FreeTier = FreeTier{Interval: "6h", MaxPages: 10, PageSize: 100}
	c.Tick.Interval, c.Tick.Deadline, c.Tick.LeaseTTL = time.Minute, 12*time.Second, time.Minute
	c.Governor.Limits = []Limit{{"scheduler_invocations", "month", "billing", 14_000_000, 9000}}
	c.HTTP.Listen = "127.0.0.1:8080"
	c.HTTP.TokenEnv = "JOBRADAR_API_TOKEN"
	c.HTTP.MaxBodyBytes, c.HTTP.MaxQueryBytes, c.HTTP.MaxHeaderBytes = 256*1024, 8*1024, 8*1024
	c.HTTP.MaxInFlight, c.HTTP.AuthRateLimit, c.HTTP.RetryAfterSeconds = 8, 5, 30
	c.HTTP.ReadTimeoutSeconds, c.HTTP.WriteTimeoutSeconds = 10, 15
	c.HTTP.IdleTimeoutSeconds, c.HTTP.ReadHeaderTimeoutSeconds = 60, 10
	c.Metrics.Listen = "127.0.0.1:9090"
	c.AI = AIConfig{Timeout: "10s", MaxPerTick: 5, MaxPerDay: 60, MinUnknown: 2, HighValueScore: 75, MinConfidence: 0.8}
	c.Providers.Greenhouse = "https://boards-api.greenhouse.io"
	c.Providers.Lever = "https://api.lever.co"
	c.Providers.Ashby = "https://api.ashbyhq.com"
	c.Providers.Workable = "https://apply.workable.com"
	c.Providers.Himalayas = "https://himalayas.app"
	c.Providers.UserAgent = "jobradar (job alert bot; personal use; low volume)"
	c.Telegram.APIBaseURL = "https://api.telegram.org"
	c.Telegram.TokenEnv = "JOBRADAR_TELEGRAM_TOKEN"
	c.Telegram.MaxMessagesPerTick = 10
	c.Telegram.PlacePhotos = true
	c.Telegram.Mode = TelegramPolling
	c.Telegram.Webhook.Listen = "127.0.0.1:8443"
	c.Telegram.Webhook.Path = "/telegram/webhook"
	c.Telegram.Webhook.SecretEnv = "JOBRADAR_TELEGRAM_WEBHOOK_SECRET"
	c.Discovery.NotifyThreshold = 60
	c.Discovery.MaxPostingAgeDays = 30
	c.Discovery.MaxSources = 20
	c.Discovery.SourceBudget = "2s"
	c.SourceDiscovery.MaxValidationsPerTick = 1
	c.SourceDiscovery.MaxIntakePerTick = 5
	c.SourceDiscovery.MaxPerDay = 20
	c.SourceDiscovery.MaxPending = 200
	c.Candidate = defaultCandidate()
	c.Log.Level = "info"
	return c
}

func (c Config) Redacted() map[string]any {
	return map[string]any{
		"driver":                 c.Storage.Driver,
		"table":                  c.Storage.Table,
		"region":                 c.Storage.Region,
		"emulation":              c.AWS.Emulation,
		"interval":               c.Tick.Interval.String(),
		"level":                  c.Log.Level,
		"allow_private_networks": c.Providers.AllowPrivateNetworks,
		"require_snapshot":       c.Governor.RequireSnapshot,
		"telegram_mode":          c.Telegram.Mode,
		"metrics_enabled":        c.Metrics.Enabled,
		"ai_enabled":             c.AI.Enabled,
	}
}

func (c Config) Policy() rg.Policy {
	p := rg.Policy{RequireSnapshot: c.Governor.RequireSnapshot, ReservationTTL: c.Tick.LeaseTTL, MaxClockAdvance: c.maxClockAdvance()}
	seen := make(map[string]bool, len(c.Governor.Limits))
	for _, l := range c.Governor.Limits {
		seen[l.Resource] = true
		p.Limits = append(p.Limits, rg.Limit{Resource: l.Resource, Period: l.Period, Class: l.Class, Limit: l.Limit, CutoffBasisPoints: l.CutoffBasisPoints})
	}
	if c.SourceDiscovery.Enabled && !seen["source_validation_requests"] {
		p.Limits = append(p.Limits, rg.Limit{Resource: "source_validation_requests", Period: "day", Class: "external_api", Limit: c.SourceDiscovery.MaxPerDay, CutoffBasisPoints: 9000})
	}
	return p
}

func (c Config) maxClockAdvance() time.Duration {
	if c.Governor.MaxClockAdvance == "" {
		return 0
	}
	d, err := time.ParseDuration(c.Governor.MaxClockAdvance)
	if err != nil || d < 0 {
		return 0
	}
	return d
}

const envVarNamePattern = "^[A-Za-z_][A-Za-z0-9_]*$"

func (c Config) Validate() error {
	for _, check := range []func() error{
		c.validateStorage,
		c.validateAWS,
		c.validateTick,
		c.validateHTTPListen,
		c.validateHTTP,
		c.validateMetrics,
		c.validateAI,
		c.validateProviders,
		c.validateFeeds,
		c.validateTelegramAPI,
		c.validateDiscovery,
		c.validateSourceDiscovery,
		c.validateTelegram,
		c.validateWebhook,
		c.validateCandidate,
		c.validateUsers,
		c.validateLogLevel,
		c.validateGovernor,
	} {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func (c Config) validateStorage() error {
	switch c.Storage.Driver {
	case "memory":
		return nil
	case "sqlite":
		if strings.TrimSpace(c.Storage.Path) == "" {
			return errors.New("sqlite storage path required")
		}
		return nil
	case "dynamodb":
		return c.validateDynamoDB()
	case "postgres":
		if ok, _ := regexp.MatchString(envVarNamePattern, c.Storage.DSNEnv); !ok {
			return errors.New("invalid postgres DSN environment variable name")
		}
		if c.Storage.DSN == "" {
			return errors.New("the postgres driver requires a DSN in " + c.Storage.DSNEnv)
		}
		return nil
	default:
		return errors.New("invalid storage driver")
	}
}

func (c Config) validateDynamoDB() error {
	if strings.TrimSpace(c.Storage.Table) == "" {
		return errors.New("dynamodb table name required")
	}
	if strings.TrimSpace(c.Storage.Region) == "" {
		return errors.New("dynamodb region required")
	}
	if c.Storage.ReadUnits <= 0 || c.Storage.WriteUnits <= 0 {
		return errors.New("invalid provisioned capacity")
	}
	if c.Storage.Endpoint != "" {
		return validateEndpoint(c.Storage.Endpoint)
	}
	return nil
}

func (c Config) validateTick() error {
	if c.Tick.Interval <= 0 || c.Tick.Deadline <= 0 || c.Tick.LeaseTTL < c.Tick.Deadline {
		return errors.New("invalid tick durations")
	}
	return nil
}

func (c Config) validateHTTPListen() error {
	if _, port, err := net.SplitHostPort(c.HTTP.Listen); err != nil {
		return fmt.Errorf("http listen address: %w", err)
	} else if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return fmt.Errorf("http port: %w", err)
	}
	return nil
}

func (c Config) validateProviders() error {
	if err := validateUserAgent(c.Providers.UserAgent); err != nil {
		return err
	}
	for _, raw := range []string{c.Providers.Greenhouse, c.Providers.Lever, c.Providers.Ashby, c.Providers.Workable, c.Providers.Himalayas} {
		if raw == "" {
			continue
		}
		if err := validateAPIBaseURL(raw, c.Providers.AllowPrivateNetworks); err != nil {
			return err
		}
	}
	return nil
}

func validateUserAgent(agent string) error {
	if agent == "" || len(agent) > 200 {
		return errors.New("providers.user_agent must hold 1 to 200 characters")
	}
	for _, r := range agent {
		if r < ' ' || r > '~' {
			return errors.New("providers.user_agent must be printable ASCII")
		}
	}
	return nil
}

func (c Config) validateTelegramAPI() error {
	return validateAPIBaseURL(c.Telegram.APIBaseURL, c.Providers.AllowPrivateNetworks)
}

func (c Config) validateTelegram() error {
	if ok, _ := regexp.MatchString(envVarNamePattern, c.Telegram.TokenEnv); !ok {
		return errors.New("invalid token environment variable name")
	}
	for _, id := range c.Telegram.AllowedUserIDs {
		if id <= 0 {
			return errors.New("invalid Telegram user ID")
		}
	}
	for _, id := range c.Telegram.AdminUserIDs {
		if id <= 0 {
			return errors.New("invalid Telegram admin user ID")
		}
		if !slices.Contains(c.Telegram.AllowedUserIDs, id) {
			return errors.New("telegram admin user IDs must be a subset of allowed user IDs")
		}
	}
	if c.Telegram.MaxMessagesPerTick <= 0 {
		return errors.New("invalid per-tick message cap")
	}
	if c.Telegram.MaxNotificationsPerUserPerDay < 0 {
		return errors.New("invalid daily limit of notifications per user")
	}
	return nil
}

func (c Config) validateLogLevel() error {
	var level slog.Level
	if err := level.UnmarshalText([]byte(c.Log.Level)); err != nil {
		return fmt.Errorf("log level: %w", err)
	}
	return nil
}

func (c Config) validateGovernor() error {
	if c.Governor.MaxClockAdvance != "" {
		if d, err := time.ParseDuration(c.Governor.MaxClockAdvance); err != nil || d < 0 {
			return errors.New("invalid governor max clock advance")
		}
	}
	for _, l := range c.Governor.Limits {
		switch l.Class {
		case "billing", "service", "local", "application", "external", "external_api":
		default:
			return errors.New("invalid governor class")
		}
	}
	if err := c.Policy().Validate(); err != nil {
		return fmt.Errorf("governor: %w", err)
	}
	return nil
}

func (c Config) validateWebhook() error {
	hook := c.Telegram.Webhook
	if _, port, err := net.SplitHostPort(hook.Listen); err != nil {
		return fmt.Errorf("telegram webhook listen address: %w", err)
	} else if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return fmt.Errorf("telegram webhook port: %w", err)
	}
	if ok, _ := regexp.MatchString(`^(/[A-Za-z0-9._~-]+)+$`, hook.Path); !ok || path.Clean(hook.Path) != hook.Path {
		return errors.New("invalid telegram webhook path")
	}
	if ok, _ := regexp.MatchString(envVarNamePattern, hook.SecretEnv); !ok {
		return errors.New("invalid webhook secret environment variable name")
	}
	switch c.Telegram.Mode {
	case TelegramPolling:
		return nil
	case TelegramWebhook:
		return c.CheckWebhookSecret()
	}
	return errors.New("invalid telegram mode")
}

func (c Config) CheckWebhookSecret() error {
	if ok, _ := regexp.MatchString("^[A-Za-z0-9_-]{1,256}$", c.Telegram.Webhook.Secret); !ok {
		return fmt.Errorf("%w: %s must hold 1 to 256 characters of A-Z a-z 0-9 _ -", ErrWebhookSecret, c.Telegram.Webhook.SecretEnv)
	}
	return nil
}

func validateAPIBaseURL(raw string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && (u.Scheme != "http" || !allowPrivate) {
		return errors.New("invalid API base URL")
	}
	ip := net.ParseIP(u.Hostname())
	if !allowPrivate && (strings.EqualFold(u.Hostname(), "localhost") || ip != nil && (!ip.IsGlobalUnicast() || ip.IsPrivate())) {
		return errors.New("private API address disabled")
	}
	return nil
}

func (c Config) validateFeeds() error {
	if len(c.Providers.Feeds) > 50 {
		return errors.New("at most 50 feeds")
	}
	seen := make(map[string]bool, len(c.Providers.Feeds))
	for token, feed := range c.Providers.Feeds {
		if _, err := sources.NewID(sources.RSS, token); err != nil {
			return fmt.Errorf("feed %q: %w", token, err)
		}
		key := strings.ToLower(token)
		if seen[key] {
			return fmt.Errorf("feed %q is registered twice", key)
		}
		seen[key] = true
		u, err := url.Parse(feed)
		if err != nil || u.Hostname() == "" || u.User != nil {
			return fmt.Errorf("feed %q: invalid URL", token)
		}
		if u.Scheme != "https" && (u.Scheme != "http" || !c.Providers.AllowPrivateNetworks) {
			return fmt.Errorf("feed %q: https required", token)
		}
	}
	return nil
}

func (c Config) validateHTTP() error {
	if ok, _ := regexp.MatchString(envVarNamePattern, c.HTTP.TokenEnv); !ok {
		return errors.New("invalid API token environment variable name")
	}
	if c.HTTP.MaxBodyBytes <= 0 || c.HTTP.MaxQueryBytes <= 0 || c.HTTP.MaxHeaderBytes <= 0 {
		return errors.New("invalid HTTP size limits")
	}
	if c.HTTP.MaxInFlight <= 0 || c.HTTP.AuthRateLimit <= 0 || c.HTTP.RetryAfterSeconds <= 0 {
		return errors.New("invalid HTTP concurrency or rate limits")
	}
	if c.HTTP.ReadTimeoutSeconds <= 0 || c.HTTP.WriteTimeoutSeconds <= 0 || c.HTTP.IdleTimeoutSeconds <= 0 || c.HTTP.ReadHeaderTimeoutSeconds <= 0 {
		return errors.New("invalid HTTP timeouts")
	}
	if !c.HTTP.Enabled {
		return nil
	}
	if c.HTTP.Token == "" {
		return errors.New("the automation API requires a token in " + c.HTTP.TokenEnv)
	}
	limits := make(map[string]bool, len(c.Governor.Limits))
	for _, l := range c.Governor.Limits {
		limits[l.Resource] = true
	}
	for _, resource := range []string{"http_requests", "dynamodb_read_units", "dynamodb_write_units"} {
		if !limits[resource] {
			return errors.New("the automation API requires a governor limit for " + resource)
		}
	}
	return nil
}

func (c Config) validateMetrics() error {
	if _, port, err := net.SplitHostPort(c.Metrics.Listen); err != nil {
		return fmt.Errorf("metrics listen address: %w", err)
	} else if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return fmt.Errorf("metrics port: %w", err)
	}
	return nil
}

func (c Config) validateAI() error {
	if err := c.AI.validateBounds(); err != nil {
		return err
	}
	if !c.AI.Enabled {
		return nil
	}
	if strings.TrimSpace(c.AI.Model) == "" || strings.ContainsAny(c.AI.Model, " \t\r\n") {
		return errors.New("the AI stage requires a model name")
	}
	if err := validateAIBaseURL(c.AI.BaseURL, c.AI.AllowRemote); err != nil {
		return err
	}
	for _, l := range c.Governor.Limits {
		if l.Resource == "inference_operations" {
			return nil
		}
	}
	return errors.New("the AI stage requires a governor limit for inference_operations")
}

func (a AIConfig) validateBounds() error {
	timeout, err := a.Every()
	if err != nil {
		return err
	}
	if timeout <= 0 {
		return errors.New("invalid ai timeout")
	}
	if a.MaxPerTick < 0 || a.MaxPerDay < 0 {
		return errors.New("invalid ai analysis caps")
	}
	if a.MinUnknown < 1 {
		return errors.New("invalid ai ambiguity band")
	}
	if a.HighValueScore < 0 || a.HighValueScore > 100 {
		return errors.New("invalid ai high value score")
	}
	if math.IsNaN(a.MinConfidence) || a.MinConfidence < 0 || a.MinConfidence > 1 {
		return errors.New("invalid ai minimum confidence")
	}
	return nil
}

func validateAIBaseURL(raw string, allowRemote bool) error {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
		return errors.New("invalid ai base URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("ai base URL scheme must be http or https")
	}
	if allowRemote {
		return nil
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if strings.EqualFold(host, "localhost") || ip != nil && (ip.IsLoopback() || ip.IsPrivate()) {
		return nil
	}
	return errors.New("ai base URL must be loopback or private unless ai.allow_remote is true")
}

func validateEndpoint(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && u.Scheme != "http" {
		return errors.New("invalid AWS endpoint")
	}
	return nil
}

func (c Config) validateAWS() error {
	if c.AWS.Emulation && strings.TrimSpace(c.AWS.Endpoint) == "" {
		return errors.New("aws emulation requires an explicit endpoint")
	}
	if c.AWS.Endpoint != "" {
		if err := validateEndpoint(c.AWS.Endpoint); err != nil {
			return err
		}
	}
	if c.AWS.MemoryMB < 128 || c.AWS.MemoryMB > 10240 {
		return errors.New("invalid lambda memory")
	}
	if c.AWS.LogLineBytes <= 0 {
		return errors.New("invalid log line bound")
	}
	interval, err := c.AWS.FreeTier.Every()
	if err != nil || interval <= 0 {
		return errors.New("invalid free tier interval")
	}
	if c.AWS.FreeTier.MaxPages <= 0 || c.AWS.FreeTier.PageSize <= 0 || c.AWS.FreeTier.PageSize > 1000 {
		return errors.New("invalid free tier paging")
	}
	return c.validateFreeTierMappings()
}

func (c Config) validateFreeTierMappings() error {
	limits := make(map[string]Limit, len(c.Governor.Limits))
	for _, l := range c.Governor.Limits {
		limits[l.Resource] = l
	}
	seen := make(map[string]bool, len(c.AWS.FreeTier.Mappings))
	for _, m := range c.AWS.FreeTier.Mappings {
		if strings.TrimSpace(m.Resource) == "" || strings.TrimSpace(m.Service) == "" || strings.TrimSpace(m.UsageType) == "" || strings.TrimSpace(m.Unit) == "" {
			return errors.New("incomplete free tier mapping")
		}
		if seen[m.Resource] {
			return fmt.Errorf("duplicate free tier mapping for %s", m.Resource)
		}
		seen[m.Resource] = true
		if l, ok := limits[m.Resource]; !ok || l.Period != "month" {
			return fmt.Errorf("free tier mapping for %s needs a monthly governor limit", m.Resource)
		}
	}
	return nil
}

func (c Config) validateDiscovery() error {
	if c.Discovery.NotifyThreshold < 0 || c.Discovery.NotifyThreshold > 100 {
		return errors.New("invalid notify threshold")
	}
	if c.Discovery.MaxPostingAgeDays < 0 {
		return errors.New("invalid max posting age days")
	}
	if c.Discovery.MaxSources <= 0 {
		return errors.New("invalid max sources per tick")
	}
	if c.Discovery.MaxMatchesPerUserPerTick < 0 {
		return errors.New("invalid per-tick limit of matches per user")
	}
	budget, err := time.ParseDuration(c.Discovery.SourceBudget)
	if err != nil || budget <= 0 {
		return errors.New("invalid per-source budget")
	}
	for _, id := range c.Discovery.UserIDs {
		if strings.TrimSpace(id) == "" {
			return errors.New("invalid discovery user ID")
		}
	}
	return c.validateSeeds()
}

func (c Config) validateSeeds() error {
	registered := make(map[string]bool, len(c.Providers.Feeds))
	for token := range c.Providers.Feeds {
		registered[strings.ToLower(token)] = true
	}
	for _, seed := range c.Discovery.Seeds {
		if _, err := sources.NewID(sources.Provider(seed.Provider), seed.Token); err != nil {
			return fmt.Errorf("seed source: %w", err)
		}
		if sources.Provider(seed.Provider) == sources.RSS && !registered[strings.ToLower(seed.Token)] {
			return fmt.Errorf("seed source: rss token %q has no registered feed", seed.Token)
		}
		if seed.Priority == "" {
			continue
		}
		switch sources.Priority(seed.Priority) {
		case sources.High, sources.Medium, sources.Normal, sources.Low:
		default:
			return errors.New("invalid seed priority")
		}
	}
	return nil
}

func (c Config) validateSourceDiscovery() error {
	d := c.SourceDiscovery
	if d.MaxValidationsPerTick < 1 {
		return errors.New("invalid source discovery validations per tick")
	}
	if d.MaxIntakePerTick < 1 {
		return errors.New("invalid source discovery intake per tick")
	}
	if d.MaxPerDay < 1 {
		return errors.New("invalid source discovery daily limit")
	}
	if d.MaxPending < 1 {
		return errors.New("invalid source discovery pending limit")
	}
	if len(d.CandidateFiles) > 5 {
		return errors.New("at most 5 source discovery candidate files")
	}
	for _, path := range d.CandidateFiles {
		if strings.TrimSpace(path) == "" {
			return errors.New("empty source discovery candidate file path")
		}
	}
	if d.Enabled && !d.AutoActivate && len(c.Telegram.AdminUserIDs) == 0 {
		return errors.New("source discovery needs an admin: nobody could approve validated candidates")
	}
	return nil
}

func decode(input []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(input))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return fmt.Errorf("decode JSON: %w", err)
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("trailing JSON")
	}
	return nil
}

func Load(ctx context.Context, path string) (Config, error) {
	if err := ctx.Err(); err != nil {
		return Config{}, err
	}
	if path == "" {
		path = os.Getenv("JOBRADAR_CONFIG")
	}
	var data []byte
	if path != "" {
		root, err := os.OpenRoot(filepath.Dir(path))
		if err != nil {
			return Config{}, fmt.Errorf("open config directory: %w", err)
		}
		defer func() { _ = root.Close() }()
		data, err = root.ReadFile(filepath.Base(path))
		if err != nil {
			return Config{}, fmt.Errorf("open config: %w", err)
		}
	}
	return Parse(ctx, data)
}

func contractName(key string) string {
	switch key {
	case "STORAGE_TABLE":
		return "JOBRADAR_TABLE"
	case "AWS_SCHEDULE_NAME":
		return "JOBRADAR_SCHEDULE_NAME"
	case "AWS_TELEGRAM_TOKEN_PARAM":
		return "JOBRADAR_TELEGRAM_TOKEN_PARAM"
	}
	return ""
}

func overrideKey(key string) bool {
	if key == "" || key[0] < 'A' || key[0] > 'Z' {
		return false
	}
	for i := range len(key) {
		switch ch := key[i]; {
		case ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9', ch == '_':
		default:
			return false
		}
	}
	return true
}

type rawTickStrings = struct {
	Interval string `json:"interval"`
	Deadline string `json:"deadline"`
	LeaseTTL string `json:"lease_ttl"`
}

func Parse(ctx context.Context, data []byte) (Config, error) {
	if err := ctx.Err(); err != nil {
		return Config{}, err
	}
	c := Default()
	raw := &struct {
		*Config
		Tick rawTickStrings `json:"tick"`
	}{Config: &c}
	raw.Tick = rawTickStrings{
		Interval: c.Tick.Interval.String(),
		Deadline: c.Tick.Deadline.String(),
		LeaseTTL: c.Tick.LeaseTTL.String(),
	}
	overrides, err := parseConfigPayload(data, raw)
	if err != nil {
		return Config{}, err
	}
	lookup := func(key string) (string, bool) {
		if alias := contractName(key); alias != "" {
			if v, ok := os.LookupEnv(alias); ok {
				return v, true
			}
		}
		if v, ok := overrides[key]; ok {
			return v, true
		}
		return os.LookupEnv("JOBRADAR_" + key)
	}
	applyStringOverrides(&c, &raw.Tick, lookup)
	if err := applyTypedOverrides(&c, lookup); err != nil {
		return Config{}, err
	}
	if err := applyTickDurations(&c, raw.Tick); err != nil {
		return Config{}, err
	}
	c.Telegram.Token = os.Getenv(c.Telegram.TokenEnv)
	c.Telegram.Webhook.Secret = os.Getenv(c.Telegram.Webhook.SecretEnv)
	c.HTTP.Token = os.Getenv(c.HTTP.TokenEnv)
	c.Storage.DSN = os.Getenv(c.Storage.DSNEnv)
	c.Derive()
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

func parseConfigPayload(data []byte, raw any) (map[string]string, error) {
	overrides := make(map[string]string)
	if len(data) == 0 {
		return overrides, nil
	}
	var fields map[string]json.RawMessage
	if err := decode(data, &fields); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if fields == nil {
		return nil, errors.New("expected configuration object")
	}
	if isFlatOverrides(fields) {
		for key, value := range fields {
			var text string
			if err := json.Unmarshal(value, &text); err != nil {
				return nil, fmt.Errorf("config %s: %w", key, err)
			}
			overrides[key] = text
		}
		return overrides, nil
	}
	if err := decode(data, raw); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return overrides, nil
}

func isFlatOverrides(fields map[string]json.RawMessage) bool {
	if len(fields) == 0 {
		return false
	}
	for key := range fields {
		if !overrideKey(key) {
			return false
		}
	}
	return true
}

func applyStringOverrides(c *Config, tick *rawTickStrings, lookup func(string) (string, bool)) {
	for key, dest := range map[string]*string{
		"STORAGE_DRIVER": &c.Storage.Driver, "STORAGE_PATH": &c.Storage.Path, "HTTP_LISTEN": &c.HTTP.Listen,
		"STORAGE_TABLE": &c.Storage.Table, "STORAGE_ENDPOINT": &c.Storage.Endpoint, "STORAGE_REGION": &c.Storage.Region,
		"STORAGE_DSN_ENV": &c.Storage.DSNEnv, "GOVERNOR_MAX_CLOCK_ADVANCE": &c.Governor.MaxClockAdvance,
		"AWS_REGION": &c.AWS.Region, "AWS_ENDPOINT": &c.AWS.Endpoint, "AWS_SCHEDULE_NAME": &c.AWS.ScheduleName,
		"AWS_TELEGRAM_TOKEN_PARAM": &c.AWS.TelegramTokenParam,
		"PROVIDERS_GREENHOUSE":     &c.Providers.Greenhouse, "PROVIDERS_LEVER": &c.Providers.Lever, "PROVIDERS_ASHBY": &c.Providers.Ashby, "PROVIDERS_WORKABLE": &c.Providers.Workable, "PROVIDERS_HIMALAYAS": &c.Providers.Himalayas,
		"PROVIDERS_USER_AGENT":  &c.Providers.UserAgent,
		"TELEGRAM_API_BASE_URL": &c.Telegram.APIBaseURL, "TELEGRAM_TOKEN_ENV": &c.Telegram.TokenEnv, "LOG_LEVEL": &c.Log.Level,
		"HTTP_TOKEN_ENV": &c.HTTP.TokenEnv,
		"TELEGRAM_MODE":  &c.Telegram.Mode, "TELEGRAM_WEBHOOK_LISTEN": &c.Telegram.Webhook.Listen,
		"TELEGRAM_WEBHOOK_PATH": &c.Telegram.Webhook.Path, "TELEGRAM_WEBHOOK_SECRET_ENV": &c.Telegram.Webhook.SecretEnv,
		"METRICS_LISTEN": &c.Metrics.Listen, "AI_BASE_URL": &c.AI.BaseURL, "AI_MODEL": &c.AI.Model, "AI_TIMEOUT": &c.AI.Timeout,
		"TICK_INTERVAL": &tick.Interval, "TICK_DEADLINE": &tick.Deadline, "TICK_LEASE_TTL": &tick.LeaseTTL,
	} {
		if v, ok := lookup(key); ok {
			*dest = v
		}
	}
}

func applyTypedOverrides(c *Config, lookup func(string) (string, bool)) error {
	for key, dest := range map[string]any{
		"GOVERNOR_LIMITS":                  &c.Governor.Limits,
		"GOVERNOR_REQUIRE_SNAPSHOT":        &c.Governor.RequireSnapshot,
		"PROVIDERS_ALLOW_PRIVATE_NETWORKS": &c.Providers.AllowPrivateNetworks,
		"TELEGRAM_ALLOWED_USER_IDS":        &c.Telegram.AllowedUserIDs,
		"TELEGRAM_ADMIN_USER_IDS":          &c.Telegram.AdminUserIDs,
		"TELEGRAM_PLACE_PHOTOS":            &c.Telegram.PlacePhotos,
		"SOURCE_DISCOVERY":                 &c.SourceDiscovery,
		"STORAGE_READ_UNITS":               &c.Storage.ReadUnits,
		"STORAGE_WRITE_UNITS":              &c.Storage.WriteUnits,
		"AWS_EMULATION":                    &c.AWS.Emulation,
		"AWS_MEMORY_MB":                    &c.AWS.MemoryMB,
		"AWS_LOG_LINE_BYTES":               &c.AWS.LogLineBytes,
		"AWS_FREE_TIER":                    &c.AWS.FreeTier,
		"HTTP_ENABLED":                     &c.HTTP.Enabled,
		"HTTP_MAX_BODY_BYTES":              &c.HTTP.MaxBodyBytes,
		"HTTP_MAX_QUERY_BYTES":             &c.HTTP.MaxQueryBytes,
		"HTTP_MAX_HEADER_BYTES":            &c.HTTP.MaxHeaderBytes,
		"HTTP_MAX_IN_FLIGHT":               &c.HTTP.MaxInFlight,
		"HTTP_AUTH_RATE_LIMIT":             &c.HTTP.AuthRateLimit,
		"HTTP_RETRY_AFTER_SECONDS":         &c.HTTP.RetryAfterSeconds,
		"HTTP_READ_TIMEOUT_SECONDS":        &c.HTTP.ReadTimeoutSeconds,
		"HTTP_WRITE_TIMEOUT_SECONDS":       &c.HTTP.WriteTimeoutSeconds,
		"HTTP_IDLE_TIMEOUT_SECONDS":        &c.HTTP.IdleTimeoutSeconds,
		"HTTP_READ_HEADER_TIMEOUT_SECONDS": &c.HTTP.ReadHeaderTimeoutSeconds,
		"METRICS_ENABLED":                  &c.Metrics.Enabled,
		"AI_ENABLED":                       &c.AI.Enabled,
		"AI_ALLOW_REMOTE":                  &c.AI.AllowRemote,
		"AI_MAX_PER_TICK":                  &c.AI.MaxPerTick,
		"AI_MAX_PER_DAY":                   &c.AI.MaxPerDay,
		"AI_MIN_UNKNOWN":                   &c.AI.MinUnknown,
		"AI_HIGH_VALUE_SCORE":              &c.AI.HighValueScore,
		"AI_MIN_CONFIDENCE":                &c.AI.MinConfidence,
	} {
		if v, ok := lookup(key); ok {
			if err := decode([]byte(v), dest); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
		}
	}
	return nil
}

func applyTickDurations(c *Config, tick rawTickStrings) error {
	for dest, v := range map[*time.Duration]string{
		&c.Tick.Interval: tick.Interval,
		&c.Tick.Deadline: tick.Deadline,
		&c.Tick.LeaseTTL: tick.LeaseTTL,
	} {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("tick duration: %w", err)
		}
		*dest = d
	}
	return nil
}
