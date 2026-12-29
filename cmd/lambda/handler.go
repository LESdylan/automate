package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/univers42/jobRadar42/internal/application/tick"
	"github.com/univers42/jobRadar42/internal/runtime"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

const lambdaMargin = 3 * time.Second
const maxErrorBytes = 160

type runner interface {
	RunMeasured(context.Context, time.Time) (tick.Report, rg.ResourceCost, error)
	Close() error
}

type invocation struct {
	rt       runner
	secret   string
	memoryMB int
}

type handler struct {
	log    *slog.Logger
	margin time.Duration
	build  func(context.Context) (invocation, error)
	mu     sync.Mutex
	state  *invocation
}

type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

func (h *handler) start(ctx context.Context) (*invocation, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state != nil {
		return h.state, nil
	}
	built, err := h.build(ctx)
	if err != nil {
		return nil, err
	}
	h.state = &built
	return h.state, nil
}

func (h *handler) Invoke(ctx context.Context, _ []byte) (payload []byte, err error) {
	started := time.Now()
	state, err := h.start(ctx)
	if err != nil {
		return nil, h.fail(ctx, nil, started, tick.Report{Outcome: "failed"}, fmt.Errorf("cold start: %w", err))
	}
	defer func() {
		if v := recover(); v != nil {
			err = h.fail(ctx, state, started, tick.Report{Outcome: "failed"}, fmt.Errorf("lambda panic: %v", v))
		}
	}()
	work := ctx
	if deadline, ok := ctx.Deadline(); ok {
		budget := time.Until(deadline) - h.margin
		if budget <= 0 {
			return nil, h.fail(ctx, state, started, tick.Report{Outcome: "failed"}, errors.New("invocation has no time left"))
		}
		var cancel context.CancelFunc
		work, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	report, cost, runErr := state.rt.RunMeasured(work, started)
	if runErr != nil && !refused(report, runErr) {
		return nil, h.fail(ctx, state, started, report, runErr)
	}
	h.summary(ctx, state, started, report, cost, "")
	return nil, nil
}

func refused(report tick.Report, err error) bool {
	return strings.HasPrefix(report.Outcome, "skipped_") || errors.Is(err, rg.ErrQuotaExceeded) || errors.Is(err, rg.ErrPaused)
}

func (h *handler) fail(ctx context.Context, state *invocation, started time.Time, report tick.Report, cause error) error {
	text := h.redact(state, cause.Error())
	h.summary(ctx, state, started, report, nil, text)
	return &redactedError{msg: text, err: cause}
}

func (h *handler) redact(state *invocation, text string) string {
	if state != nil && state.secret != "" {
		text = strings.ReplaceAll(text, state.secret, "[redacted]")
	}
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > maxErrorBytes {
		text = strings.ToValidUTF8(text[:maxErrorBytes], "")
	}
	return text
}

func (h *handler) summary(ctx context.Context, state *invocation, started time.Time, report tick.Report, cost rg.ResourceCost, failure string) {
	elapsed := time.Since(started)
	var memoryMB int
	if state != nil {
		memoryMB = state.memoryMB
	}
	attrs := []any{
		"outcome", report.Outcome,
		"mode", string(report.Mode),
		"duration_ms", elapsed.Milliseconds(),
		"lambda_requests", int64(1),
		"lambda_gb_seconds", runtime.BilledGBSeconds(elapsed, memoryMB),
		"dynamodb_read_units", cost["dynamodb_read_units"],
		"dynamodb_write_units", cost["dynamodb_write_units"],
		"http_requests", cost["http_requests"],
		"http_bytes_in", cost["http_bytes_in"],
		"http_bytes_out", cost["http_bytes_out"],
		"notifications", cost["notifications"],
		"jobs_processed", cost["jobs_processed"],
	}
	if failure != "" {
		attrs = append(attrs, "error", failure)
	}
	h.log.InfoContext(ctx, "tick", attrs...)
}
