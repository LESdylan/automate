package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain"
	"github.com/univers42/jobRadar42/internal/domain/events"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

const settledAttempts = 2

type UsageReader interface {
	GetUsage(ctx context.Context) (rg.UsageReport, error)
	Limits() []rg.Limit
}

type reported struct {
	period   string
	attempts int
}

func (c *Control) Observe(ctx context.Context) (Status, rg.UsageReport, error) {
	usage, err := c.deps.Usage.GetUsage(ctx)
	status, err := c.status(ctx, usage.Mode, err)
	return status, usage, err
}

func (c *Control) ReportQuota(ctx context.Context, usage rg.UsageReport, readAt time.Time) error {
	c.quotas.Lock()
	defer c.quotas.Unlock()
	now := c.deps.Clock.Now()
	var failures []error
	for _, limit := range c.deps.Usage.Limits() {
		period := limit.PeriodKey(now)
		if period != limit.PeriodKey(readAt) {
			continue
		}
		if err := c.reportLimit(ctx, usage, limit, period, now); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (c *Control) reportLimit(ctx context.Context, usage rg.UsageReport, limit rg.Limit, period string, now time.Time) error {
	mode := usage.ResourceMode(limit.Resource)
	kind, build := events.QuotaCritical, events.QuotaCriticalPayload
	switch mode {
	case rg.Normal:
		return nil
	case rg.Optimized:
		kind, build = events.QuotaWarning, events.QuotaWarningPayload
	}
	slot := string(kind) + "/" + limit.Resource
	last := c.levels[slot]
	if last.period != period {
		last = reported{period: period}
	}
	if last.attempts >= settledAttempts {
		return nil
	}
	payload, ok := build(quotaOf(usage, limit), usage.Projected[limit.Resource], string(mode))
	if !ok {
		return nil
	}
	event, err := quotaEvent(kind, slot+"/"+period, payload, now)
	if err != nil {
		return err
	}
	err = c.deps.Events.AppendEvent(ctx, event)
	switch {
	case err == nil:
		last.attempts = settledAttempts
	case errors.Is(err, app.ErrConflict):
		last.attempts++
	default:
		return fmt.Errorf("append %s for %s: %w", kind, limit.Resource, err)
	}
	c.levels[slot] = last
	return nil
}

func quotaOf(usage rg.UsageReport, limit rg.Limit) domain.ResourceQuota {
	name := limit.Resource
	return domain.ResourceQuota{
		Name: name, Unit: domain.ResourceUnit(name), Period: limit.Period, Class: limit.Class,
		Limit: limit.Limit, Cutoff: limit.Cutoff(), EmergencyCutoff: limit.EmergencyCutoff(),
		Claimed: usage.Claimed[name], Used: usage.Used[name],
	}
}

func quotaEvent(kind events.Type, key string, payload map[string]any, now time.Time) (events.Envelope, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return events.Envelope{}, fmt.Errorf("encode %s: %w", kind, err)
	}
	event, err := events.NewEnvelope(events.Envelope{
		ID: events.NewID(now, key), Type: kind, SchemaVersion: 1, OccurredAt: now,
		CorrelationID: key, IdempotencyKey: key, Payload: data,
	})
	if err != nil {
		return events.Envelope{}, fmt.Errorf("build %s: %w", kind, err)
	}
	return event, nil
}
