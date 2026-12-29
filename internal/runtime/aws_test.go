package runtime

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/tick"
	"github.com/univers42/jobRadar42/internal/config"
	"github.com/univers42/jobRadar42/internal/domain"
	"github.com/univers42/jobRadar42/internal/domain/events"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func TestBilledGBSeconds(t *testing.T) {
	for _, tc := range []struct {
		name     string
		elapsed  time.Duration
		memoryMB int
		want     int64
	}{
		{"worst case tick", 15 * time.Second, 256, 4},
		{"usable window", 12 * time.Second, 256, 3},
		{"one millisecond", time.Millisecond, 256, 1},
		{"rounded up to the millisecond", 1500*time.Millisecond + 400*time.Microsecond, 256, 1},
		{"whole gigabyte", time.Second, 1024, 1},
		{"zero elapsed", 0, 256, 0},
		{"large memory", 2 * time.Second, 1536, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := BilledGBSeconds(tc.elapsed, tc.memoryMB); got != tc.want {
				t.Fatalf("BilledGBSeconds(%s, %d) = %d, want %d", tc.elapsed, tc.memoryMB, got, tc.want)
			}
		})
	}
}

func TestMeasureIncludesLambdaCost(t *testing.T) {
	r := &Runtime{cost: rg.ResourceCost{"lambda_requests": 0, "lambda_gb_seconds": 0, "scheduler_invocations": 0, "http_requests": 0}, memoryMB: 256}
	actual := r.measure(15*time.Second, tick.Counters{Requests: 7})
	if actual["lambda_requests"] != 1 || actual["lambda_gb_seconds"] != 4 || actual["scheduler_invocations"] != 1 || actual["http_requests"] != 7 {
		t.Fatalf("actual = %v", actual)
	}
	started := time.Now().Add(-30 * time.Second)
	r.started.Store(&started)
	if actual := r.measure(time.Second, tick.Counters{}); actual["lambda_gb_seconds"] != 8 {
		t.Fatalf("cold start not billed: %v", actual)
	}
}

type transitionStore struct {
	app.StateStore
	err   error
	calls int
}

func (s *transitionStore) AppendTransition(context.Context, domain.SystemState, int64, events.Envelope) error {
	s.calls++
	return s.err
}

func pausedEvent(id string) events.Envelope {
	return events.Envelope{ID: id, Type: events.SystemPaused, IdempotencyKey: id}
}

func TestHardStopDisablesOncePerStateChange(t *testing.T) {
	for _, tc := range []struct {
		name       string
		event      events.Envelope
		storeErr   error
		disableErr error
		wantCalls  int
		wantErr    bool
	}{
		{"pause", pausedEvent("system/1"), nil, nil, 1, false},
		{"resume", events.Envelope{ID: "system/2", Type: events.SystemResumed, IdempotencyKey: "system/2"}, nil, nil, 0, false},
		{"store failure", pausedEvent("system/1"), errors.New("write failed"), nil, 0, true},
		{"disable failure is logged", pausedEvent("system/1"), nil, errors.New("schedule denied"), 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &transitionStore{err: tc.storeErr}
			var calls int
			h := &hardStop{StateStore: store, log: slog.New(slog.DiscardHandler), disable: func(context.Context) error {
				calls++
				return tc.disableErr
			}}
			err := h.AppendTransition(t.Context(), domain.SystemState{}, 0, tc.event)
			if (err != nil) != tc.wantErr || calls != tc.wantCalls {
				t.Fatalf("err = %v, disable calls = %d", err, calls)
			}
			if tc.wantCalls == 1 {
				if err := h.AppendTransition(t.Context(), domain.SystemState{}, 1, tc.event); err != nil || calls != 1 {
					t.Fatalf("repeated transition disabled again: err = %v, calls = %d", err, calls)
				}
			}
		})
	}
}

func TestUsageStepKeepsGoingOnProviderError(t *testing.T) {
	failure := errors.New("throttled")
	for _, tc := range []struct {
		name         string
		providerErr  error
		reconcileErr error
		wantCalls    int
	}{
		{"provider error", failure, nil, 0},
		{"reconcile error", nil, failure, 1},
		{"success", nil, nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reconciler := &fakeReconciler{err: tc.reconcileErr}
			step := usageStep{provider: fakeUsage{err: tc.providerErr}, governor: reconciler, log: slog.New(slog.DiscardHandler)}
			if err := step.Run(t.Context(), &tick.Run{}); err != nil {
				t.Fatalf("usage step failed the tick: %v", err)
			}
			if reconciler.calls != tc.wantCalls {
				t.Fatalf("reconcile calls = %d, want %d", reconciler.calls, tc.wantCalls)
			}
		})
	}
}

type fakeUsage struct{ err error }

func (f fakeUsage) Usage(context.Context) (rg.UsageSnapshot, error) {
	return rg.UsageSnapshot{Period: "M#2026-03", SampledAt: time.Now()}, f.err
}

type fakeReconciler struct {
	calls int
	err   error
}

func (f *fakeReconciler) Reconcile(context.Context, rg.UsageSnapshot) error {
	f.calls++
	return f.err
}

func TestUsageProviderIsWiredIntoTheTick(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		_, _ = io.WriteString(w, `{"freeTierUsages":[{"service":"AWSLambda","usageType":"Lambda-Requests","unit":"Requests","actualUsageAmount":100,"forecastedUsageAmount":100,"limit":1000000}]}`)
	}))
	defer srv.Close()
	c := config.Default()
	c.Governor.Limits = []config.Limit{
		{Resource: "lambda_requests", Period: "month", Class: "billing", Limit: 1_000_000, CutoffBasisPoints: 9000},
		{Resource: "scheduler_invocations", Period: "month", Class: "billing", Limit: 14_000_000, CutoffBasisPoints: 9000},
	}
	c.AWS.Emulation, c.AWS.Endpoint, c.AWS.Region = true, srv.URL, "us-east-1"
	c.AWS.FreeTier.Mappings = []config.UsageMapping{{Resource: "lambda_requests", Service: "AWSLambda", UsageType: "Lambda-Requests", Unit: "Requests"}}
	r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	report, err := r.Run(t.Context())
	if err != nil || report.Outcome != "completed" {
		t.Fatalf("report = %+v, err = %v", report, err)
	}
	var names []string
	for _, step := range report.Steps {
		names = append(names, step.Name)
	}
	if !slices.Contains(names, "usage") || calls.Load() != 1 {
		t.Fatalf("steps = %v, provider calls = %d", names, calls.Load())
	}
	usage, err := r.Governor.GetUsage(t.Context())
	if err != nil || usage.Effective["lambda_requests"] < 100 {
		t.Fatalf("usage = %+v, err = %v", usage, err)
	}
	if _, err := r.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("provider called again inside the interval: %d", calls.Load())
	}
}
