package httpfetch

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"testing"
	"time"
)

func TestSleepContext(t *testing.T) {
	t.Run("elapses", testSleepContextElapses)
	t.Run("non positive duration", testSleepContextNonPositive)
	t.Run("already canceled", testSleepContextAlreadyCanceled)
	t.Run("canceled while waiting", testSleepContextCanceledWhileWaiting)
}

func testSleepContextElapses(t *testing.T) {
	t.Helper()
	start := time.Now()
	if err := sleepContext(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("sleepContext: %v", err)
	}
	if elapsed := time.Since(start); elapsed < time.Millisecond {
		t.Errorf("returned after %v, want at least 1ms", elapsed)
	}
}

func testSleepContextNonPositive(t *testing.T) {
	t.Helper()
	if err := sleepContext(context.Background(), 0); err != nil {
		t.Errorf("sleepContext(0) = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(sleepContext(ctx, 0), context.Canceled) {
		t.Error("sleepContext(0) lost the cancellation")
	}
}

func testSleepContextAlreadyCanceled(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if !errors.Is(sleepContext(ctx, time.Minute), context.Canceled) {
		t.Error("sleepContext did not report cancellation")
	}
	if time.Since(start) > time.Second {
		t.Error("sleepContext waited despite a canceled context")
	}
}

func testSleepContextCanceledWhileWaiting(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- sleepContext(ctx, time.Minute) }()
	time.Sleep(5 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("sleepContext = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sleepContext ignored cancellation")
	}
}

func TestRandomJitter(t *testing.T) {
	for _, limit := range []time.Duration{
		0,
		-time.Second,
		time.Nanosecond,
		time.Microsecond,
		time.Millisecond,
		500 * time.Millisecond,
		time.Second,
		time.Duration(math.MaxInt64 / 2),
	} {
		seen := make(map[time.Duration]struct{})
		for range 200 {
			got := randomJitter(limit)
			if got < 0 || (limit > 0 && got > limit) {
				t.Fatalf("randomJitter(%v) = %v, out of range", limit, got)
			}
			seen[got] = struct{}{}
		}
		if limit > time.Microsecond && len(seen) < 2 {
			t.Errorf("randomJitter(%v) is constant", limit)
		}
		if limit <= 0 && len(seen) != 1 {
			t.Errorf("randomJitter(%v) returned %d distinct values, want only 0", limit, len(seen))
		}
	}
}

func TestNewWithoutInjectedFunctions(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})
	cfg := serverConfig(t, srv.URL)
	cl, err := New(cfg, nil, nil, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	got, err := cl.Get(context.Background(), Request{URL: srv.URL + "/"})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(got.Body) != "ok" || got.Attempts != 1 {
		t.Errorf("body = %q, attempts = %d", got.Body, got.Attempts)
	}
}
