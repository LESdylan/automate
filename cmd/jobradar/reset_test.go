package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/config"
	"github.com/univers42/jobRadar42/internal/runtime"
)

func TestResetClockFlags(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"no flags", []string{"admin", "reset-clock"}},
		{"only actor", []string{"admin", "reset-clock", "-actor", "op"}},
		{"only reason", []string{"admin", "reset-clock", "-reason", "correction"}},
		{"empty actor", []string{"admin", "reset-clock", "-actor", "", "-reason", "correction"}},
		{"empty reason", []string{"admin", "reset-clock", "-actor", "op", "-reason", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, logs bytes.Buffer
			if code := run(t.Context(), tc.args, &out, &logs); code == 0 {
				t.Fatalf("accepted incomplete reset-clock: %s", logs.String())
			}
		})
	}
}

func TestResetClock(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	var out, logs bytes.Buffer
	code := run(t.Context(), []string{"admin", "reset-clock", "-actor", "op", "-reason", "clock correction"}, &out, &logs)
	if code != 0 {
		t.Fatal(code, logs.String())
	}
	var v struct {
		Paused bool
		Manual bool
		Actor  string
		Reason string
		Mode   string
	}
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		t.Fatal(err, out.String())
	}
	if !v.Paused || !v.Manual || v.Actor != "op" || v.Reason != "clock correction" || v.Mode != "PAUSED" {
		t.Fatalf("reset state = %s", out.String())
	}
}

func TestAdminStatusClockRefusal(t *testing.T) {
	c := config.Default()
	c.Governor.MaxClockAdvance = "30ms"
	r, err := runtime.New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if _, err := r.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(45 * time.Millisecond)
	var out bytes.Buffer
	if err := admin(t.Context(), r, "status", "", "", &out); err == nil {
		t.Fatal("expected the status read to be refused")
	}
	if !strings.Contains(out.String(), "admin reset-clock") {
		t.Fatalf("status does not name the remedy: %s", out.String())
	}
}
