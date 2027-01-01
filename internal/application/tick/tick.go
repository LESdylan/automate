package tick

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync/atomic"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

type Config struct {
	Deadline    time.Duration
	LeaseName   string
	LeaseTTL    time.Duration
	WorstCase   rg.ResourceCost
	ControlCost rg.ResourceCost
	Measure     func(elapsed time.Duration, counters Counters) rg.ResourceCost
	Spent       func() bool
}

type Deps struct {
	Governor     app.Governor
	State        app.StateStore
	Reservations interface {
		Get(ctx context.Context, id string) (rg.Reservation, error)
	}
	Control interface {
		WorkContext(ctx context.Context) (context.Context, context.CancelFunc)
	}
}

type Step interface {
	Name() string
	Control() bool
	Run(ctx context.Context, run *Run) error
}

type Counters struct {
	Requests, BytesIn, BytesOut, Messages, Items int64
}

func (c *Counters) Add(v Counters) {
	atomic.AddInt64(&c.Requests, v.Requests)
	atomic.AddInt64(&c.BytesIn, v.BytesIn)
	atomic.AddInt64(&c.BytesOut, v.BytesOut)
	atomic.AddInt64(&c.Messages, v.Messages)
	atomic.AddInt64(&c.Items, v.Items)
}

func (c *Counters) Snapshot() Counters {
	return Counters{
		Requests: atomic.LoadInt64(&c.Requests),
		BytesIn:  atomic.LoadInt64(&c.BytesIn),
		BytesOut: atomic.LoadInt64(&c.BytesOut),
		Messages: atomic.LoadInt64(&c.Messages),
		Items:    atomic.LoadInt64(&c.Items),
	}
}

type Run struct {
	Mode     rg.OperatingMode
	Counters Counters
	deadline time.Time
	spent    func() bool
}

func (r *Run) Remaining() time.Duration { return max(0, time.Until(r.deadline)) }

func (r *Run) Spent() bool { return r.spent != nil && r.spent() }

type StepReport struct {
	Name     string
	Duration time.Duration
	Error    error
}
type Report struct {
	Outcome  string
	Mode     rg.OperatingMode
	Steps    []StepReport
	Counters Counters
}

type Tick struct {
	cfg   Config
	deps  Deps
	steps []Step
}

func New(cfg Config, deps Deps, steps ...Step) *Tick {
	cfg.WorstCase = maps.Clone(cfg.WorstCase)
	cfg.ControlCost = maps.Clone(cfg.ControlCost)
	return &Tick{cfg: cfg, deps: deps, steps: slices.Clone(steps)}
}

func (t *Tick) mode(ctx context.Context) (rg.OperatingMode, error) {
	p, err := t.deps.Governor.PauseState(ctx)
	if err != nil {
		return rg.Paused, fmt.Errorf("read pause: %w", err)
	}
	mode, err := t.deps.Governor.GetOperatingMode(ctx)
	if err != nil {
		return rg.Paused, fmt.Errorf("read mode: %w", err)
	}
	state, err := t.deps.State.GetState(ctx)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return rg.Paused, fmt.Errorf("read system state: %w", err)
	}
	if p.Paused || state.Paused || state.ManualPause || state.Mode == string(rg.Paused) {
		return rg.Paused, nil
	}
	return mode, nil
}

func (t *Tick) validConfig() bool {
	return t.cfg.Deadline > 0 && t.cfg.LeaseTTL >= t.cfg.Deadline && t.cfg.Measure != nil &&
		t.deps.Reservations != nil && t.deps.State != nil && t.deps.Governor != nil
}

func (t *Tick) Execute(ctx context.Context, id string, now time.Time) (report Report, err error) {
	if !t.validConfig() {
		report.Outcome = "failed"
		return report, fmt.Errorf("tick configuration: %w", rg.ErrInvalid)
	}
	work, cancel := context.WithTimeout(ctx, t.cfg.Deadline)
	defer cancel()
	defer func() {
		if errors.Is(err, context.DeadlineExceeded) {
			report.Outcome = "deadline_exceeded"
		} else if err != nil {
			report.Outcome = "failed"
		}
	}()
	report.Mode, err = t.mode(work)
	if err != nil {
		return report, err
	}
	owner := rand.Text()
	if err = t.control(work, owner, &report); err != nil || report.Outcome != "" {
		return report, err
	}
	lease, err := t.deps.State.AcquireLease(work, t.cfg.LeaseName, owner, t.cfg.LeaseTTL, now)
	if errors.Is(err, app.ErrConflict) {
		report.Outcome = "skipped_overlap"
		return report, nil
	}
	if err != nil {
		return report, fmt.Errorf("acquire lease: %w", err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), t.cfg.Deadline)
		defer stop()
		if releaseErr := t.deps.State.ReleaseLease(cleanup, lease); releaseErr != nil {
			err = errors.Join(err, fmt.Errorf("release lease: %w", releaseErr))
		}
	}()
	if err = t.deps.Governor.SettleExpired(work, now); err != nil {
		return report, fmt.Errorf("settle expired: %w", err)
	}
	ordinary := app.WithLease(work, lease)
	if t.deps.Control != nil {
		var stop context.CancelFunc
		ordinary, stop = t.deps.Control.WorkContext(ordinary)
		defer stop()
	}
	return t.executeOrdinary(work, ordinary, id, report)
}

func (t *Tick) executeOrdinary(work, ordinary context.Context, id string, report Report) (Report, error) {
	var err error
	report.Mode, err = t.mode(ordinary)
	if err != nil {
		return report, err
	}
	if report.Mode == rg.Paused {
		report.Outcome = "skipped_paused"
		return report, nil
	}
	if err = t.reserve(ordinary, id); err != nil {
		err = report.refusal(err)
		return report, err
	}
	start := time.Now()
	counts, stepErr := t.run(ordinary, false, &report)
	if errors.Is(stepErr, rg.ErrPaused) {
		report.Mode = rg.Paused
	}
	actual, stepErr := t.settle(work, start, counts, stepErr)
	commitErr := t.commit(work, id, actual)
	if stepErr != nil || commitErr != nil {
		return report, errors.Join(stepErr, commitErr)
	}
	report.Outcome = "completed"
	return report, nil
}

func (t *Tick) settle(work context.Context, start time.Time, counts Counters, stepErr error) (rg.ResourceCost, error) {
	actual := t.cfg.WorstCase
	if !errors.Is(stepErr, context.DeadlineExceeded) && work.Err() == nil {
		actual = t.cfg.Measure(time.Since(start), counts)
	}
	if cause := context.Cause(work); cause != nil {
		actual = t.cfg.WorstCase
		if !errors.Is(stepErr, cause) {
			stepErr = errors.Join(stepErr, cause)
		}
	}
	return actual, stepErr
}

func (r *Report) refusal(err error) error {
	switch {
	case errors.Is(err, rg.ErrPaused):
		r.Outcome = "skipped_paused"
		r.Mode = rg.Paused
	case errors.Is(err, rg.ErrQuotaExceeded):
		r.Outcome = "skipped_quota"
	case errors.Is(err, rg.ErrConflict):
		r.Outcome = "skipped_duplicate"
	default:
		return err
	}
	return nil
}

func (t *Tick) reserve(ctx context.Context, id string) error {
	_, err := t.deps.Reservations.Get(ctx, id)
	if err == nil {
		return rg.ErrConflict
	}
	if !errors.Is(err, rg.ErrNotFound) {
		return fmt.Errorf("lookup reservation: %w", err)
	}
	g := t.deps.Governor
	r, err := g.Reserve(ctx, id, t.cfg.WorstCase)
	if err != nil {
		return fmt.Errorf("reserve tick: %w", err)
	}
	if r.State != rg.Open || r.StartedAt != nil {
		return rg.ErrConflict
	}
	if err := g.MarkStarted(ctx, id); err != nil {
		return fmt.Errorf("start tick: %w", err)
	}
	return nil
}

func (t *Tick) control(ctx context.Context, owner string, report *Report) error {
	g := t.deps.Governor
	id := "control/" + owner
	r, err := g.ReserveEmergency(ctx, id, t.cfg.ControlCost)
	if err != nil {
		return report.refusal(fmt.Errorf("reserve control: %w", err))
	}
	if r.State != rg.Open || r.StartedAt != nil {
		return rg.ErrConflict
	}
	if err := g.MarkStarted(ctx, id); err != nil {
		return fmt.Errorf("start control: %w", err)
	}
	_, stepErr := t.run(ctx, true, report)
	return errors.Join(stepErr, t.commit(ctx, id, t.cfg.ControlCost))
}

func (t *Tick) commit(ctx context.Context, id string, cost rg.ResourceCost) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), t.cfg.Deadline)
	defer cancel()
	if err := t.deps.Governor.Commit(cleanup, id, cost); err != nil {
		return fmt.Errorf("commit %s: %w", id, err)
	}
	return nil
}

func (t *Tick) run(ctx context.Context, control bool, report *Report) (Counters, error) {
	deadline, _ := ctx.Deadline()
	run := &Run{Mode: report.Mode, deadline: deadline, spent: t.cfg.Spent}
	defer func() { report.Counters.Add(run.Counters.Snapshot()) }()
	var failures error
	for _, step := range t.steps {
		if step.Control() != control {
			continue
		}
		if err := context.Cause(ctx); err != nil {
			return run.Counters.Snapshot(), errors.Join(failures, err)
		}
		if !control {
			if err := t.refreshMode(ctx, run, report); err != nil {
				return run.Counters.Snapshot(), err
			}
		}
		err := t.runStep(ctx, step, run, report)
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("step %s: %w", step.Name(), err))
			if !control {
				break
			}
		}
	}
	return run.Counters.Snapshot(), failures
}

func (t *Tick) refreshMode(ctx context.Context, run *Run, report *Report) error {
	mode, err := t.mode(ctx)
	if err != nil {
		return err
	}
	run.Mode, report.Mode = mode, mode
	if mode == rg.Paused {
		return rg.ErrPaused
	}
	return nil
}

func (t *Tick) runStep(ctx context.Context, step Step, run *Run, report *Report) error {
	start := time.Now()
	err := step.Run(ctx, run)
	duration := time.Since(start)
	if cause := context.Cause(ctx); cause != nil {
		err = errors.Join(err, cause)
	} else if run.Remaining() == 0 {
		err = errors.Join(err, context.DeadlineExceeded)
	}
	report.Steps = append(report.Steps, StepReport{Name: step.Name(), Duration: duration, Error: err})
	return err
}
