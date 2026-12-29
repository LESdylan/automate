package metrics

import (
	"strconv"
	"strings"
	"testing"
)

func TestStandardFamilies(t *testing.T) {
	r := NewRegistry()
	f, err := Standard(r)
	if err != nil {
		t.Fatalf("register standard families: %v", err)
	}
	for _, c := range []struct {
		sample string
		kind   string
		record func()
	}{
		{sample: `jobradar_ticks_total{outcome="ok"} 1`, kind: "counter", record: func() { f.Ticks.With("ok").Inc() }},
		{sample: `jobradar_tick_duration_seconds_count 1`, kind: "histogram", record: func() { f.TickDuration.With().Observe(0.5) }},
		{sample: `jobradar_step_duration_seconds_count{step="fetch"} 1`, kind: "histogram", record: func() { f.StepDuration.With("fetch").Observe(0.5) }},
		{sample: `jobradar_operating_mode{mode="NORMAL"} 1`, kind: "gauge", record: func() { f.OperatingMode.With("NORMAL").Set(1) }},
		{sample: `jobradar_governor_used{resource="gb_seconds",period="month"} 10`, kind: "gauge", record: func() { f.GovernorUsed.With("gb_seconds", "month").Set(10) }},
		{sample: `jobradar_governor_claimed{resource="gb_seconds",period="month"} 12`, kind: "gauge", record: func() { f.GovernorClaimed.With("gb_seconds", "month").Set(12) }},
		{sample: `jobradar_governor_limit{resource="gb_seconds",period="month"} 400000`, kind: "gauge", record: func() { f.GovernorLimit.With("gb_seconds", "month").Set(400000) }},
		{sample: `jobradar_reservations_total{outcome="committed"} 1`, kind: "counter", record: func() { f.Reservations.With("committed").Inc() }},
		{sample: `jobradar_fetches_total{provider="ashby",outcome="ok"} 1`, kind: "counter", record: func() { f.Fetches.With("ashby", "ok").Inc() }},
		{sample: `jobradar_fetch_bytes_total{provider="ashby",direction="in"} 1024`, kind: "counter", record: func() { f.FetchBytes.With("ashby", "in").Add(1024) }},
		{sample: `jobradar_jobs_processed_total{provider="ashby",result="new"} 1`, kind: "counter", record: func() { f.JobsProcessed.With("ashby", "new").Inc() }},
		{sample: `jobradar_matches_total{result="notified"} 1`, kind: "counter", record: func() { f.Matches.With("notified").Inc() }},
		{sample: `jobradar_notifications_total{outcome="sent"} 1`, kind: "counter", record: func() { f.Notifications.With("sent").Inc() }},
		{sample: `jobradar_outbox_depth 4`, kind: "gauge", record: func() { f.OutboxDepth.With().Set(4) }},
		{sample: `jobradar_telegram_updates_total{kind="command",authorisation="allowed"} 1`, kind: "counter", record: func() { f.TelegramUpdates.With("command", "allowed").Inc() }},
		{sample: `jobradar_api_requests_total{operation="list_jobs",status_class="2xx"} 1`, kind: "counter", record: func() { f.APIRequests.With("list_jobs", "2xx").Inc() }},
		{sample: `jobradar_build_info{version="dev"} 1`, kind: "gauge", record: func() { f.BuildInfo.With("dev").Set(1) }},
	} {
		t.Run(c.sample, func(t *testing.T) {
			c.record()
			out := exposition(t, r)
			if !strings.Contains(out, c.sample+"\n") {
				t.Fatalf("missing sample %q in:\n%s", c.sample, out)
			}
			name := strings.SplitN(c.sample, "{", 2)[0]
			name = strings.SplitN(name, " ", 2)[0]
			name = strings.TrimSuffix(name, "_count")
			if !strings.Contains(out, "# TYPE "+name+" "+c.kind+"\n") {
				t.Fatalf("missing type line for %s (%s) in:\n%s", name, c.kind, out)
			}
		})
	}
}

func TestStandardModeSeries(t *testing.T) {
	r := NewRegistry()
	f, err := Standard(r)
	if err != nil {
		t.Fatalf("register standard families: %v", err)
	}
	modes := []string{"NORMAL", "OPTIMIZED", "RESTRICTED", "CRITICAL", "PAUSED"}
	out := exposition(t, r)
	for _, m := range modes {
		if !strings.Contains(out, "jobradar_operating_mode{mode=\""+m+"\"} 0\n") {
			t.Fatalf("mode %s not exported at 0:\n%s", m, out)
		}
	}
	f.OperatingMode.With("RESTRICTED").Set(1)
	out = exposition(t, r)
	for _, m := range modes {
		want := "0"
		if m == "RESTRICTED" {
			want = "1"
		}
		if !strings.Contains(out, "jobradar_operating_mode{mode=\""+m+"\"} "+want+"\n") {
			t.Fatalf("mode %s not %s:\n%s", m, want, out)
		}
	}
}

func TestStandardIsIdempotent(t *testing.T) {
	r := NewRegistry()
	first, err := Standard(r)
	if err != nil {
		t.Fatalf("register standard families: %v", err)
	}
	second, err := Standard(r)
	if err != nil {
		t.Fatalf("register standard families twice: %v", err)
	}
	first.Ticks.With("ok").Inc()
	second.Ticks.With("ok").Inc()
	if got := exposition(t, r); !strings.Contains(got, "jobradar_ticks_total{outcome=\"ok\"} 2\n") {
		t.Fatalf("handles do not share series:\n%s", got)
	}
}

func TestStandardJobResultVocabulary(t *testing.T) {
	r := NewRegistry()
	f, err := Standard(r)
	if err != nil {
		t.Fatalf("register standard families: %v", err)
	}
	for _, result := range []string{"new", "updated", "unchanged", "duplicate", "expired", "skipped"} {
		f.JobsProcessed.With("greenhouse", result).Inc()
	}
	out := exposition(t, r)
	for _, result := range []string{"new", "updated", "unchanged", "duplicate", "expired", "skipped"} {
		if !strings.Contains(out, "jobradar_jobs_processed_total{provider=\"greenhouse\",result=\""+result+"\"} 1\n") {
			t.Fatalf("result %s missing:\n%s", result, out)
		}
	}
}

func TestStandardDoesNotExceedDefaultCardinality(t *testing.T) {
	r := NewRegistry()
	f, err := Standard(r)
	if err != nil {
		t.Fatalf("register standard families: %v", err)
	}
	for i := range 300 {
		f.Fetches.With("ashby", "o"+strconv.Itoa(i)).Inc()
	}
	out := exposition(t, r)
	if !strings.Contains(out, "jobradar_fetches_total{provider=\"other\",outcome=\"other\"} 100\n") {
		t.Fatalf("overflow series missing or wrong:\n%s", out)
	}
	if !strings.Contains(out, "jobradar_metrics_overflow_total 100\n") {
		t.Fatalf("overflow counter wrong:\n%s", out)
	}
}
