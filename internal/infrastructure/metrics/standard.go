package metrics

import (
	"fmt"

	"github.com/univers42/jobRadar42/internal/domain/scheduling"
)

type Families struct {
	Ticks           Counter
	TickDuration    Histogram
	StepDuration    Histogram
	OperatingMode   Gauge
	GovernorUsed    Gauge
	GovernorClaimed Gauge
	GovernorLimit   Gauge
	Reservations    Counter
	Fetches         Counter
	FetchBytes      Counter
	JobsProcessed   Counter
	Matches         Counter
	Notifications   Counter
	OutboxDepth     Gauge
	TelegramUpdates Counter
	APIRequests     Counter
	BuildInfo       Gauge
}

func Standard(r *Registry) (Families, error) {
	s := registrar{r: r}
	var f Families
	f.Ticks = s.counter("jobradar_ticks_total", "Ticks by outcome.", "outcome")
	f.TickDuration = s.histogram("jobradar_tick_duration_seconds", "Tick duration in seconds.", tickBuckets())
	f.StepDuration = s.histogram("jobradar_step_duration_seconds", "Step duration in seconds by step.", stepBuckets(), "step")
	f.OperatingMode = s.gauge("jobradar_operating_mode", "Operating mode, 1 for the active mode and 0 for the others.", "mode")
	f.GovernorUsed = s.gauge("jobradar_governor_used", "Governor units used by resource and period.", "resource", "period")
	f.GovernorClaimed = s.gauge("jobradar_governor_claimed", "Governor units claimed, used plus outstanding reservations.", "resource", "period")
	f.GovernorLimit = s.gauge("jobradar_governor_limit", "Governor limit by resource and period.", "resource", "period")
	f.Reservations = s.counter("jobradar_reservations_total", "Reservations by outcome.", "outcome")
	f.Fetches = s.counter("jobradar_fetches_total", "Fetches by provider and outcome.", "provider", "outcome")
	f.FetchBytes = s.counter("jobradar_fetch_bytes_total", "Fetch bytes by provider and direction.", "provider", "direction")
	f.JobsProcessed = s.counter("jobradar_jobs_processed_total", "Jobs processed by provider and result.", "provider", "result")
	f.Matches = s.counter("jobradar_matches_total", "Matches by result.", "result")
	f.Notifications = s.counter("jobradar_notifications_total", "Notifications by outcome.", "outcome")
	f.OutboxDepth = s.gauge("jobradar_outbox_depth", "Notifications waiting in the outbox.")
	f.TelegramUpdates = s.counter("jobradar_telegram_updates_total", "Telegram updates by kind and authorisation.", "kind", "authorisation")
	f.APIRequests = s.counter("jobradar_api_requests_total", "API requests by operation and status class.", "operation", "status_class")
	f.BuildInfo = s.gauge("jobradar_build_info", "Build information, always 1, labelled with the version.", "version")
	if s.err != nil {
		return Families{}, fmt.Errorf("metrics: standard families: %w", s.err)
	}
	for _, mode := range modes() {
		f.OperatingMode.With(mode).Set(0)
	}
	return f, nil
}

type registrar struct {
	r   *Registry
	err error
}

func (s *registrar) counter(name, help string, labels ...string) Counter {
	if s.err != nil {
		return Counter{}
	}
	h, err := s.r.Counter(name, help, labels...)
	s.err = err
	return h
}

func (s *registrar) gauge(name, help string, labels ...string) Gauge {
	if s.err != nil {
		return Gauge{}
	}
	h, err := s.r.Gauge(name, help, labels...)
	s.err = err
	return h
}

func (s *registrar) histogram(name, help string, buckets []float64, labels ...string) Histogram {
	if s.err != nil {
		return Histogram{}
	}
	h, err := s.r.Histogram(name, help, buckets, labels...)
	s.err = err
	return h
}

func modes() []string {
	return []string{
		string(scheduling.ModeNormal),
		string(scheduling.ModeOptimized),
		string(scheduling.ModeRestricted),
		string(scheduling.ModeCritical),
		string(scheduling.ModePaused),
	}
}

func tickBuckets() []float64 {
	return []float64{0.25, 0.5, 1, 2, 4, 6, 8, 10, 12}
}

func stepBuckets() []float64 {
	return []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2, 4, 8}
}
