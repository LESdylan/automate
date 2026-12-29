package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/application/tick"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

const testSecret = "123456:secret-token"

type fakeRunner struct {
	mu       sync.Mutex
	calls    int
	closed   int
	report   tick.Report
	cost     rg.ResourceCost
	err      error
	panics   any
	deadline time.Time
	started  time.Time
}

func (f *fakeRunner) RunMeasured(ctx context.Context, started time.Time) (tick.Report, rg.ResourceCost, error) {
	f.mu.Lock()
	f.calls++
	f.deadline, _ = ctx.Deadline()
	f.started = started
	f.mu.Unlock()
	if f.panics != nil {
		panic(f.panics)
	}
	return f.report, f.cost, f.err
}

func (f *fakeRunner) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed++
	return nil
}

func testHandler(logs *bytes.Buffer, build func(context.Context) (invocation, error)) *handler {
	return &handler{log: slog.New(slog.NewJSONHandler(logs, nil)), margin: 3 * time.Second, build: build}
}

func invoke(t *testing.T, h *handler, ctx context.Context) error {
	t.Helper()
	_, err := h.Invoke(ctx, []byte(`{"source":"aws.scheduler"}`))
	return err
}

func TestOneTickPerEventAndColdStartReuse(t *testing.T) {
	var logs bytes.Buffer
	rt := &fakeRunner{report: tick.Report{Outcome: "completed", Mode: rg.Normal}, cost: rg.ResourceCost{"dynamodb_write_units": 9}}
	var builds int
	h := testHandler(&logs, func(context.Context) (invocation, error) {
		builds++
		return invocation{rt: rt, secret: testSecret, memoryMB: 256}, nil
	})
	for range 3 {
		if err := invoke(t, h, t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if rt.calls != 3 || builds != 1 {
		t.Fatalf("ticks = %d, builds = %d", rt.calls, builds)
	}
	if lines := strings.Count(strings.TrimSpace(logs.String()), "\n") + 1; lines != 3 {
		t.Fatalf("expected one summary line per invocation: %s", logs.String())
	}
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if !strings.Contains(line, `"outcome":"completed"`) || !strings.Contains(line, `"lambda_requests":1`) || !strings.Contains(line, `"dynamodb_write_units":9`) {
			t.Fatalf("summary line = %s", line)
		}
	}
}

func TestDeadlineFromTheInvocationContext(t *testing.T) {
	for _, tc := range []struct {
		name       string
		remaining  time.Duration
		wantBudget time.Duration
	}{
		{"full timeout", 15 * time.Second, 12 * time.Second},
		{"cold start ate time", 8 * time.Second, 5 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			rt := &fakeRunner{report: tick.Report{Outcome: "completed"}}
			h := testHandler(&logs, func(context.Context) (invocation, error) {
				return invocation{rt: rt, memoryMB: 256}, nil
			})
			ctx, cancel := context.WithTimeout(t.Context(), tc.remaining)
			defer cancel()
			before := time.Now()
			if err := invoke(t, h, ctx); err != nil {
				t.Fatal(err)
			}
			got := rt.deadline.Sub(before)
			if got < tc.wantBudget-250*time.Millisecond || got > tc.wantBudget+250*time.Millisecond {
				t.Fatalf("work budget = %s, want about %s", got, tc.wantBudget)
			}
			if rt.started.Before(before) {
				t.Fatal("invocation start not passed to the runtime")
			}
		})
	}
}

func TestNoTimeLeft(t *testing.T) {
	var logs bytes.Buffer
	rt := &fakeRunner{}
	h := testHandler(&logs, func(context.Context) (invocation, error) {
		return invocation{rt: rt, memoryMB: 256}, nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := invoke(t, h, ctx); err == nil {
		t.Fatal("expected an error when the margin consumes the invocation")
	}
	if rt.calls != 0 {
		t.Fatal("ran a tick without time")
	}
}

func TestRefusalIsNotALambdaError(t *testing.T) {
	for _, outcome := range []string{"skipped_quota", "skipped_paused", "skipped_overlap", "skipped_duplicate"} {
		t.Run(outcome, func(t *testing.T) {
			var logs bytes.Buffer
			rt := &fakeRunner{report: tick.Report{Outcome: outcome, Mode: rg.Paused}, err: fmt.Errorf("reserve tick: %w", rg.ErrQuotaExceeded)}
			h := testHandler(&logs, func(context.Context) (invocation, error) {
				return invocation{rt: rt, memoryMB: 256}, nil
			})
			if err := invoke(t, h, t.Context()); err != nil {
				t.Fatalf("refusal returned a Lambda error: %v", err)
			}
			if !strings.Contains(logs.String(), `"outcome":"`+outcome+`"`) || !strings.Contains(logs.String(), `"lambda_requests":1`) {
				t.Fatalf("summary = %s", logs.String())
			}
		})
	}
}

func TestTickFailureIsReturned(t *testing.T) {
	var logs bytes.Buffer
	rt := &fakeRunner{report: tick.Report{Outcome: "failed"}, err: errors.New("storage unavailable")}
	h := testHandler(&logs, func(context.Context) (invocation, error) {
		return invocation{rt: rt, memoryMB: 256}, nil
	})
	if err := invoke(t, h, t.Context()); err == nil {
		t.Fatal("expected the tick error to surface")
	}
}

func TestPanicIsRecovered(t *testing.T) {
	var logs bytes.Buffer
	rt := &fakeRunner{panics: "boom " + testSecret}
	h := testHandler(&logs, func(context.Context) (invocation, error) {
		return invocation{rt: rt, secret: testSecret, memoryMB: 256}, nil
	})
	err := invoke(t, h, t.Context())
	if err == nil {
		t.Fatal("expected a panic to become an error")
	}
	if strings.Contains(err.Error(), testSecret) || strings.Contains(logs.String(), testSecret) {
		t.Fatalf("secret leaked: err = %v, logs = %s", err, logs.String())
	}
	if !strings.Contains(logs.String(), "panic") {
		t.Fatalf("panic not logged: %s", logs.String())
	}
	if err := invoke(t, h, t.Context()); err == nil {
		t.Fatal("the handler stayed broken after a panic")
	}
}

func TestSecretNeverInLogsOrErrors(t *testing.T) {
	var logs bytes.Buffer
	rt := &fakeRunner{
		report: tick.Report{Outcome: "failed"},
		err:    fmt.Errorf("telegram getUpdates: https://api.telegram.org/bot%s/getUpdates failed", testSecret),
	}
	h := testHandler(&logs, func(context.Context) (invocation, error) {
		return invocation{rt: rt, secret: testSecret, memoryMB: 256}, nil
	})
	err := invoke(t, h, t.Context())
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), testSecret) || strings.Contains(logs.String(), testSecret) {
		t.Fatalf("secret leaked: err = %v, logs = %s", err, logs.String())
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Fatalf("error not redacted: %v", err)
	}
}

func TestSummaryIsBounded(t *testing.T) {
	var logs bytes.Buffer
	rt := &fakeRunner{report: tick.Report{Outcome: "failed"}, err: errors.New(strings.Repeat("x", 5000))}
	h := testHandler(&logs, func(context.Context) (invocation, error) {
		return invocation{rt: rt, memoryMB: 256}, nil
	})
	_ = invoke(t, h, t.Context())
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if len(line) > 1024 {
			t.Fatalf("summary line is %d bytes", len(line))
		}
	}
}

func TestInitFailureIsRetriedAndLogged(t *testing.T) {
	var logs bytes.Buffer
	failure := errors.New("configuration invalid")
	var builds int
	rt := &fakeRunner{report: tick.Report{Outcome: "completed"}}
	h := testHandler(&logs, func(context.Context) (invocation, error) {
		builds++
		if builds == 1 {
			return invocation{}, failure
		}
		return invocation{rt: rt, memoryMB: 256}, nil
	})
	if err := invoke(t, h, t.Context()); err == nil || !errors.Is(err, failure) {
		t.Fatalf("err = %v", err)
	}
	if err := invoke(t, h, t.Context()); err != nil || rt.calls != 1 {
		t.Fatalf("err = %v, calls = %d", err, rt.calls)
	}
}

func ssmServer(t *testing.T, secret string, calls *atomic.Int32, decryption *atomic.Bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if r.Header.Get("X-Amz-Target") == "AmazonSSM.GetParameter" {
			calls.Add(1)
			decryption.Store(strings.Contains(string(body), `"WithDecryption":true`))
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
			_, _ = fmt.Fprintf(w, `{"Parameter":{"Name":"jobradar/token","Type":"SecureString","Value":%q}}`, secret)
			return
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"__type":"ResourceNotFoundException","message":"no table in this test"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestColdStartReadsTheTokenOnceFromTheNamedParameter(t *testing.T) {
	var calls atomic.Int32
	var decryption atomic.Bool
	var logs bytes.Buffer
	srv := ssmServer(t, testSecret, &calls, &decryption)
	t.Setenv("JOBRADAR_CONFIG_JSON", `{"storage":{"driver":"dynamodb","table":"jobradar","region":"us-east-1","endpoint":"`+srv.URL+`"},"aws":{"emulation":true,"region":"us-east-1","endpoint":"`+srv.URL+`"}}`)
	t.Setenv("JOBRADAR_TABLE", "contract-table")
	t.Setenv("JOBRADAR_SCHEDULE_NAME", "")
	t.Setenv("JOBRADAR_TELEGRAM_TOKEN_PARAM", "jobradar/token")
	h := testHandler(&logs, load)
	for range 2 {
		_ = invoke(t, h, t.Context())
	}
	if calls.Load() != 1 || !decryption.Load() {
		t.Fatalf("parameter reads = %d, decryption = %v", calls.Load(), decryption.Load())
	}
	if strings.Contains(logs.String(), testSecret) {
		t.Fatalf("secret leaked into the logs: %s", logs.String())
	}
}

func TestLoadRequiresDynamoDBAndTheContractTable(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG_JSON", `{}`)
	t.Setenv("JOBRADAR_TABLE", "")
	t.Setenv("JOBRADAR_TELEGRAM_TOKEN_PARAM", "")
	t.Setenv("JOBRADAR_SCHEDULE_NAME", "")
	if _, err := load(t.Context()); err == nil {
		t.Fatal("accepted a lambda configuration without DynamoDB")
	}
	t.Setenv("JOBRADAR_CONFIG_JSON", `{"storage":{"driver":"dynamodb","region":"us-east-1","endpoint":"http://127.0.0.1:1"},"aws":{"emulation":true,"region":"us-east-1","endpoint":"http://127.0.0.1:1"}}`)
	t.Setenv("JOBRADAR_TABLE", "contract-table")
	built, err := load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if built.memoryMB != 256 || built.rt == nil {
		t.Fatalf("invocation = %+v", built)
	}
	if err := built.rt.Close(); err != nil {
		t.Fatal(err)
	}
}
