package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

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

type Config struct {
	Storage struct {
		Driver string `json:"driver"`
		Path   string `json:"path"`
	} `json:"storage"`
	Tick struct {
		Interval time.Duration
		Deadline time.Duration
		LeaseTTL time.Duration
	} `json:"-"`
	Governor struct {
		Limits          []Limit `json:"limits"`
		RequireSnapshot bool    `json:"require_snapshot"`
	} `json:"governor"`
	HTTP struct {
		Listen string `json:"listen"`
	} `json:"http"`
	Providers struct {
		Greenhouse           string `json:"greenhouse"`
		Lever                string `json:"lever"`
		Ashby                string `json:"ashby"`
		AllowPrivateNetworks bool   `json:"allow_private_networks"`
	} `json:"providers"`
	Telegram struct {
		APIBaseURL         string  `json:"api_base_url"`
		TokenEnv           string  `json:"token_env"`
		Token              string  `json:"-"`
		AllowedUserIDs     []int64 `json:"allowed_user_ids"`
		ChatID             int64   `json:"chat_id"`
		MaxMessagesPerTick int     `json:"max_messages_per_tick"`
	} `json:"telegram"`
	Discovery struct {
		NotifyThreshold int          `json:"notify_threshold"`
		MaxSources      int          `json:"max_sources"`
		SourceBudget    string       `json:"source_budget"`
		UserIDs         []string     `json:"user_ids"`
		Seeds           []SourceSeed `json:"seeds"`
	} `json:"discovery"`
	Candidate struct {
		UserID                  string   `json:"user_id"`
		TelegramUserID          string   `json:"telegram_user_id"`
		ChatID                  string   `json:"chat_id"`
		Enabled                 bool     `json:"enabled"`
		AlertsEnabled           bool     `json:"alerts_enabled"`
		Threshold               float64  `json:"threshold"`
		AcceptedSeniorityLevels []string `json:"accepted_seniority_levels"`
		Categories              []string `json:"categories"`
		Titles                  []string `json:"titles"`
		Skills                  []string `json:"skills"`
		Languages               []string `json:"languages"`
		Countries               []string `json:"countries"`
		ExperienceYears         *float64 `json:"experience_years"`
		Seniority               string   `json:"seniority"`
		Locations               []string `json:"locations"`
		RemotePolicies          []string `json:"remote_policies"`
		EmploymentTypes         []string `json:"employment_types"`
	} `json:"candidate"`
	Log struct {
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
	c.Tick.Interval, c.Tick.Deadline, c.Tick.LeaseTTL = time.Minute, 12*time.Second, time.Minute
	c.Governor.Limits = []Limit{{"scheduler_invocations", "month", "billing", 14_000_000, 9000}}
	c.HTTP.Listen = "127.0.0.1:8080"
	c.Providers.Greenhouse = "https://boards-api.greenhouse.io"
	c.Providers.Lever = "https://api.lever.co"
	c.Providers.Ashby = "https://api.ashbyhq.com"
	c.Telegram.APIBaseURL = "https://api.telegram.org"
	c.Telegram.TokenEnv = "JOBRADAR_TELEGRAM_TOKEN"
	c.Telegram.MaxMessagesPerTick = 10
	c.Discovery.NotifyThreshold = 60
	c.Discovery.MaxSources = 20
	c.Discovery.SourceBudget = "2s"
	c.Candidate.AlertsEnabled = true
	c.Candidate.Threshold = 60
	c.Log.Level = "info"
	return c
}

func (c Config) Redacted() map[string]any {
	return map[string]any{
		"driver":                 c.Storage.Driver,
		"interval":               c.Tick.Interval.String(),
		"level":                  c.Log.Level,
		"allow_private_networks": c.Providers.AllowPrivateNetworks,
		"require_snapshot":       c.Governor.RequireSnapshot,
	}
}

func (c Config) Policy() rg.Policy {
	p := rg.Policy{RequireSnapshot: c.Governor.RequireSnapshot, ReservationTTL: c.Tick.LeaseTTL}
	for _, l := range c.Governor.Limits {
		p.Limits = append(p.Limits, rg.Limit{Resource: l.Resource, Period: l.Period, Class: l.Class, Limit: l.Limit, CutoffBasisPoints: l.CutoffBasisPoints})
	}
	return p
}

func (c Config) Validate() error {
	switch c.Storage.Driver {
	case "memory":
	case "sqlite":
		if strings.TrimSpace(c.Storage.Path) == "" {
			return errors.New("sqlite storage path required")
		}
	case "dynamodb":
		return fmt.Errorf("%s not built in this binary", c.Storage.Driver)
	default:
		return errors.New("invalid storage driver")
	}
	if c.Tick.Interval <= 0 || c.Tick.Deadline <= 0 || c.Tick.LeaseTTL < c.Tick.Deadline {
		return errors.New("invalid tick durations")
	}
	if _, port, err := net.SplitHostPort(c.HTTP.Listen); err != nil {
		return fmt.Errorf("http listen address: %w", err)
	} else if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return fmt.Errorf("http port: %w", err)
	}
	for _, raw := range []string{c.Providers.Greenhouse, c.Providers.Lever, c.Providers.Ashby} {
		if raw == "" {
			continue
		}
		if err := validateAPIBaseURL(raw, c.Providers.AllowPrivateNetworks); err != nil {
			return err
		}
	}
	if err := validateAPIBaseURL(c.Telegram.APIBaseURL, c.Providers.AllowPrivateNetworks); err != nil {
		return err
	}
	if err := c.validateDiscovery(); err != nil {
		return err
	}
	if ok, _ := regexp.MatchString("^[A-Za-z_][A-Za-z0-9_]*$", c.Telegram.TokenEnv); !ok {
		return errors.New("invalid token environment variable name")
	}
	for _, id := range c.Telegram.AllowedUserIDs {
		if id <= 0 {
			return errors.New("invalid Telegram user ID")
		}
	}
	if c.Telegram.MaxMessagesPerTick <= 0 {
		return errors.New("invalid per-tick message cap")
	}
	if err := c.validateCandidate(); err != nil {
		return err
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(c.Log.Level)); err != nil {
		return fmt.Errorf("log level: %w", err)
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

func (c Config) validateDiscovery() error {
	if c.Discovery.NotifyThreshold < 0 || c.Discovery.NotifyThreshold > 100 {
		return errors.New("invalid notify threshold")
	}
	if c.Discovery.MaxSources <= 0 {
		return errors.New("invalid max sources per tick")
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
	for _, seed := range c.Discovery.Seeds {
		if _, err := sources.NewID(sources.Provider(seed.Provider), seed.Token); err != nil {
			return fmt.Errorf("seed source: %w", err)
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

func (c Config) validateCandidate() error {
	k := c.Candidate
	if k.UserID == "" {
		if k.TelegramUserID != "" || k.ChatID != "" {
			return errors.New("candidate user ID required")
		}
		return nil
	}
	id, err := strconv.ParseInt(k.TelegramUserID, 10, 64)
	if err != nil || id <= 0 {
		return errors.New("invalid candidate Telegram user ID")
	}
	if err := c.CandidateProfile().Validate(); err != nil {
		return fmt.Errorf("candidate profile: %w", err)
	}
	if err := c.CandidatePreferences().Validate(); err != nil {
		return fmt.Errorf("candidate preferences: %w", err)
	}
	return nil
}

func (c Config) CandidateUser() candidates.User {
	user := candidates.User{UserID: c.Candidate.UserID, TelegramUserID: c.Candidate.TelegramUserID, Enabled: c.Candidate.Enabled}
	if c.Candidate.ChatID != "" {
		user.ChatID = new(c.Candidate.ChatID)
	}
	return user
}

func (c Config) CandidateProfile() candidates.CandidateProfile {
	k := c.Candidate
	profile := candidates.CandidateProfile{UserID: k.UserID, AcceptedSeniorityLevels: slices.Clone(k.AcceptedSeniorityLevels)}
	for _, field := range []struct {
		values []string
		target **[]string
	}{
		{k.Categories, &profile.Categories},
		{k.Titles, &profile.Titles},
		{k.Skills, &profile.Skills},
		{k.Languages, &profile.Languages},
		{k.Countries, &profile.Countries},
	} {
		if field.values != nil {
			*field.target = new(slices.Clone(field.values))
		}
	}
	if k.ExperienceYears != nil {
		profile.ExperienceYears = new(*k.ExperienceYears)
	}
	if k.Seniority != "" {
		profile.Seniority = new(k.Seniority)
	}
	return profile
}

func (c Config) CandidatePreferences() candidates.UserPreferences {
	k := c.Candidate
	threshold := k.Threshold
	if threshold == 0 {
		threshold = float64(c.Discovery.NotifyThreshold)
	}
	prefs := candidates.UserPreferences{UserID: k.UserID, AlertsEnabled: k.AlertsEnabled, Threshold: threshold}
	for _, field := range []struct {
		values []string
		target **[]string
	}{
		{k.Locations, &prefs.Locations},
		{k.RemotePolicies, &prefs.RemotePolicies},
		{k.EmploymentTypes, &prefs.EmploymentTypes},
	} {
		if field.values != nil {
			*field.target = new(slices.Clone(field.values))
		}
	}
	return prefs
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
	c := Default()
	if err := ctx.Err(); err != nil {
		return Config{}, err
	}
	if path == "" {
		path = os.Getenv("JOBRADAR_CONFIG")
	}
	raw := &struct {
		*Config
		Tick struct {
			Interval string `json:"interval"`
			Deadline string `json:"deadline"`
			LeaseTTL string `json:"lease_ttl"`
		} `json:"tick"`
	}{Config: &c}
	raw.Tick.Interval, raw.Tick.Deadline, raw.Tick.LeaseTTL = c.Tick.Interval.String(), c.Tick.Deadline.String(), c.Tick.LeaseTTL.String()
	if path != "" {
		root, err := os.OpenRoot(filepath.Dir(path))
		if err != nil {
			return Config{}, fmt.Errorf("open config directory: %w", err)
		}
		defer func() { _ = root.Close() }()
		data, err := root.ReadFile(filepath.Base(path))
		if err != nil {
			return Config{}, fmt.Errorf("open config: %w", err)
		}

		if err := decode(data, &raw); err != nil {
			return Config{}, fmt.Errorf("config: %w", err)
		}
		if raw == nil {
			return Config{}, errors.New("expected configuration object")
		}
	}
	for key, dest := range map[string]*string{
		"STORAGE_DRIVER": &c.Storage.Driver, "STORAGE_PATH": &c.Storage.Path, "HTTP_LISTEN": &c.HTTP.Listen,
		"PROVIDERS_GREENHOUSE": &c.Providers.Greenhouse, "PROVIDERS_LEVER": &c.Providers.Lever, "PROVIDERS_ASHBY": &c.Providers.Ashby,
		"TELEGRAM_API_BASE_URL": &c.Telegram.APIBaseURL, "TELEGRAM_TOKEN_ENV": &c.Telegram.TokenEnv, "LOG_LEVEL": &c.Log.Level,
		"TICK_INTERVAL": &raw.Tick.Interval, "TICK_DEADLINE": &raw.Tick.Deadline, "TICK_LEASE_TTL": &raw.Tick.LeaseTTL,
	} {
		if v, ok := os.LookupEnv("JOBRADAR_" + key); ok {
			*dest = v
		}
	}
	for key, dest := range map[string]any{
		"GOVERNOR_LIMITS":                  &c.Governor.Limits,
		"GOVERNOR_REQUIRE_SNAPSHOT":        &c.Governor.RequireSnapshot,
		"PROVIDERS_ALLOW_PRIVATE_NETWORKS": &c.Providers.AllowPrivateNetworks,
		"TELEGRAM_ALLOWED_USER_IDS":        &c.Telegram.AllowedUserIDs,
	} {
		if v, ok := os.LookupEnv("JOBRADAR_" + key); ok {
			if err := decode([]byte(v), dest); err != nil {
				return Config{}, fmt.Errorf("%s: %w", key, err)
			}
		}
	}
	for dest, v := range map[*time.Duration]string{&c.Tick.Interval: raw.Tick.Interval, &c.Tick.Deadline: raw.Tick.Deadline, &c.Tick.LeaseTTL: raw.Tick.LeaseTTL} {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("tick duration: %w", err)
		}
		*dest = d
	}
	c.Telegram.Token = os.Getenv(c.Telegram.TokenEnv)
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}
