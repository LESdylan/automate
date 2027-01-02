package sources

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

type Provider string
type State string
type Priority string

const (
	Greenhouse Provider = "greenhouse"
	Lever      Provider = "lever"
	Ashby      Provider = "ashby"
	Workable   Provider = "workable"
	Himalayas  Provider = "himalayas"
	RSS        Provider = "rss"
	Active     State    = "active"
	Backoff    State    = "backoff"
	Open       State    = "open"
	HalfOpen   State    = "half_open"
	Disabled   State    = "disabled"
	Pending    State    = "pending"
	Validated  State    = "validated"
	Rejected   State    = "rejected"
	High       Priority = "high"
	Medium     Priority = "medium"
	Normal     Priority = "normal"
	Low        Priority = "low"
)

func (s State) IsCandidate() bool {
	switch s {
	case Pending, Validated, Rejected:
		return true
	default:
		return false
	}
}

type Company struct {
	CompanyID, Name         string
	Countries, Restrictions *[]string
	Version                 int64
}

type PageCache struct{ ETag, LastModified, BodyHash *string }
type CacheState struct {
	Pages        map[string]PageCache
	SnapshotHash *string
}

type Source struct {
	SourceID, CompanyID, CompanyName                   string
	Provider                                           Provider
	Token, Host, BoardURL                              string
	GeographicCoverage                                 *[]string
	Enabled                                            bool
	Priority                                           Priority
	State                                              State
	AccessRestrictions                                 *[]string
	LastSuccessfulAt, LastAttemptedAt, NextScheduledAt *time.Time
	PollingInterval                                    time.Duration
	FailureCount                                       int64
	RelevantJobRate, PublicationFrequency, Reliability *float64
	RankedAt, CooldownUntil                            *time.Time
	BaselineComplete, SyncPending                      bool
	Cache                                              CacheState
	RematchAfter                                       *string
	Version                                            int64
}

type Membership struct {
	SourceID, ExternalID, JobID, ContentHash, State string
	AliasOf                                         *string
	EndedAt                                         *time.Time
	PendingMatch, Silent                            bool
	Version                                         int64
}

func NewID(provider Provider, token string) (string, error) {
	provider = Provider(strings.ToLower(string(provider)))
	switch provider {
	case Greenhouse, Lever, Ashby, Workable, Himalayas, RSS:
	default:
		return "", errors.New("invalid provider")
	}
	if len(token) < 1 || len(token) > 64 || strings.Trim(token, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") != "" {
		return "", errors.New("invalid board token")
	}
	return string(provider) + ":" + strings.ToLower(token), nil
}

func MinInterval(provider Provider) time.Duration {
	if provider == Himalayas {
		return 4 * time.Hour
	}
	return 0
}

func Attribution(sourceID string) (string, bool) {
	if strings.HasPrefix(sourceID, string(Himalayas)+":") {
		return "Himalayas", true
	}
	return "", false
}

func (c Company) Validate() error {
	if strings.TrimSpace(c.CompanyID) == "" {
		return errors.New("missing company ID")
	}
	return nil
}

func (s Source) Validate() error {
	id, err := NewID(s.Provider, s.Token)
	if err != nil {
		return fmt.Errorf("source identity: %w", err)
	}
	if id != s.SourceID || strings.TrimSpace(s.CompanyID) == "" {
		return errors.New("invalid source or company ID")
	}
	switch s.State {
	case Active, Backoff, Open, HalfOpen, Disabled, Pending, Validated, Rejected:
	default:
		return errors.New("invalid source state")
	}
	switch s.Priority {
	case High, Medium, Normal, Low:
	default:
		return errors.New("invalid priority")
	}
	if s.FailureCount < 0 || s.PollingInterval < 0 {
		return errors.New("negative failure count or interval")
	}
	for _, n := range []*float64{s.RelevantJobRate, s.PublicationFrequency, s.Reliability} {
		if n != nil && (math.IsNaN(*n) || math.IsInf(*n, 0) || *n < 0) {
			return errors.New("invalid source metric")
		}
	}
	return nil
}

func (m Membership) Validate() error {
	for _, id := range []string{m.SourceID, m.ExternalID, m.JobID, m.ContentHash} {
		if strings.TrimSpace(id) == "" {
			return errors.New("missing membership identity or hash")
		}
	}
	if m.AliasOf != nil && strings.TrimSpace(*m.AliasOf) == "" {
		return errors.New("invalid alias")
	}
	if m.State != "active" && m.State != "expired" {
		return errors.New("invalid membership state")
	}
	return nil
}
