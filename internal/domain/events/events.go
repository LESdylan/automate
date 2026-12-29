package events

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Type string

const (
	JobDiscovered            Type = "job.discovered"
	JobUpdated               Type = "job.updated"
	JobMatched               Type = "job.matched"
	JobExpired               Type = "job.expired"
	ApplicationCreated       Type = "application.created"
	ApplicationStatusChanged Type = "application.status_changed"
	SourceDiscovered         Type = "source.discovered"
	SourceFailed             Type = "source.failed"
	QuotaWarning             Type = "quota.warning"
	QuotaCritical            Type = "quota.critical"
	SystemPaused             Type = "system.paused"
	SystemResumed            Type = "system.resumed"
)

type Envelope struct {
	ID             string          `json:"id"`
	Type           Type            `json:"type"`
	SchemaVersion  int64           `json:"schema_version"`
	OccurredAt     time.Time       `json:"occurred_at"`
	CorrelationID  string          `json:"correlation_id"`
	UserID         *string         `json:"user_id,omitempty"`
	IdempotencyKey string          `json:"idempotency_key"`
	Payload        json.RawMessage `json:"payload"`
	ExpiresAt      *time.Time      `json:"-"`
}

type IntegrationEvent = Envelope

func (e Envelope) Validate() error {
	switch e.Type {
	case JobDiscovered, JobUpdated, JobMatched, JobExpired, ApplicationCreated, ApplicationStatusChanged, SourceDiscovered, SourceFailed, QuotaWarning, QuotaCritical, SystemPaused, SystemResumed:
	default:
		return fmt.Errorf("unknown event type %q", e.Type)
	}
	if strings.TrimSpace(e.ID) == "" || strings.TrimSpace(e.CorrelationID) == "" || strings.TrimSpace(e.IdempotencyKey) == "" || e.UserID != nil && strings.TrimSpace(*e.UserID) == "" {
		return errors.New("missing event identifier or key")
	}
	if e.SchemaVersion <= 0 || e.OccurredAt.IsZero() {
		return errors.New("missing schema version or occurrence time")
	}
	if !json.Valid(e.Payload) {
		return errors.New("invalid JSON payload")
	}
	return nil
}

func NewEnvelope(e Envelope) (Envelope, error) {
	if err := e.Validate(); err != nil {
		return Envelope{}, fmt.Errorf("new envelope: %w", err)
	}
	e.OccurredAt = e.OccurredAt.UTC()
	return e, nil
}

func NewID(at time.Time, key string) string {
	sum := sha256.Sum256([]byte(key))
	return at.UTC().Format("20060102150405.000000000") + "#" + hex.EncodeToString(sum[:16])
}
