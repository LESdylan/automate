//go:build linux || darwin

package aitool_test

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/infrastructure/aitool"
)

func TestHelperProcess(t *testing.T) {
	idx := slices.Index(os.Args, "--helper-mode")
	if idx < 0 || idx+2 >= len(os.Args) {
		return
	}
	mode := os.Args[idx+1]
	arg := os.Args[idx+2]
	switch mode {
	case "env-and-cwd":
		cwd, _ := os.Getwd()
		info, _ := os.Stat(cwd)
		fmt.Printf("cwd=%s mode=%04o\n", cwd, info.Mode().Perm())
		for _, e := range os.Environ() {
			fmt.Println(e)
		}
	case "oversize":
		_, _ = os.Stdout.WriteString(strings.Repeat("x", 64*1024))
	case "nonzero":
		_, _ = os.Stdout.WriteString("secret-output-must-not-appear")
		os.Exit(7)
	case "sleep-grandchild":
		cmd := exec.CommandContext(context.Background(), "sleep", "30")
		if err := cmd.Start(); err != nil {
			os.Exit(3)
		}
		root, err := os.OpenRoot(arg)
		if err != nil {
			os.Exit(4)
		}
		_ = root.WriteFile("grandchild.pid", []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
		_ = root.Close()
		time.Sleep(30 * time.Second)
	}
	os.Exit(0)
}

func helperRunner(t *testing.T, mode string, timeout time.Duration) *aitool.Runner {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return aitool.New(aitool.Spec{
		Name:        "fake",
		Program:     exe,
		Args:        []string{"-test.run=^TestHelperProcess$", "--", "--helper-mode", mode, ""},
		PromptIndex: 4,
		Timeout:     timeout,
	})
}

func TestRunnerEnvAndWorkdirCleanup(t *testing.T) {
	t.Setenv("AWS_SECRET_ACCESS_KEY", "super-secret")
	t.Setenv("TELEGRAM_BOT_TOKEN", "12345:secret")
	t.Setenv("XDG_CONFIG_HOME", "/tmp/xdg-test")

	r := helperRunner(t, "env-and-cwd", 5*time.Second)
	if !r.Available() {
		t.Fatal("Available() = false, want true")
	}
	out, err := r.Run(t.Context(), "ignored")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	var cwd string
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if after, ok := strings.CutPrefix(line, "cwd="); ok {
			fields := strings.Fields(after)
			cwd = fields[0]
			if len(fields) < 2 || fields[1] != "mode=0700" {
				t.Fatalf("unexpected workdir info: %q", line)
			}
			continue
		}
		key, _, _ := strings.Cut(line, "=")
		if strings.HasPrefix(key, "AWS_") || strings.HasPrefix(key, "TELEGRAM_") {
			t.Fatalf("leaked forbidden env var %q", key)
		}
	}
	if cwd == "" {
		t.Fatal("missing cwd in output")
	}
	if _, err := os.Stat(cwd); !os.IsNotExist(err) {
		t.Fatalf("workdir %q still exists: %v", cwd, err)
	}
	if !strings.Contains(out, "XDG_CONFIG_HOME=/tmp/xdg-test") {
		t.Fatalf("missing XDG_CONFIG_HOME in output: %s", out)
	}
}

func TestRunnerOutputLimit(t *testing.T) {
	r := helperRunner(t, "oversize", 5*time.Second)
	out, err := r.Run(t.Context(), "ignored")
	if err == nil || out != "" {
		t.Fatalf("expected error and empty output, got out=%q err=%v", out, err)
	}
}

func TestRunnerNonZeroExit(t *testing.T) {
	r := helperRunner(t, "nonzero", 5*time.Second)
	out, err := r.Run(t.Context(), "ignored")
	if err == nil || out != "" {
		t.Fatalf("expected error and empty output, got out=%q err=%v", out, err)
	}
	if !strings.Contains(err.Error(), "7") {
		t.Fatalf("error %q does not contain exit code 7", err.Error())
	}
	if strings.Contains(err.Error(), "secret-output-must-not-appear") {
		t.Fatalf("error %q leaked stdout", err.Error())
	}
}

func TestRunnerTimeoutKillsGroup(t *testing.T) {
	dir := t.TempDir()
	r := helperRunner(t, "sleep-grandchild", 500*time.Millisecond)
	_, err := r.Run(context.Background(), dir)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	root, openErr := os.OpenRoot(dir)
	if openErr != nil {
		t.Fatalf("open root: %v", openErr)
	}
	defer func() { _ = root.Close() }()
	raw, readErr := fs.ReadFile(root.FS(), "grandchild.pid")
	if readErr != nil {
		t.Fatalf("read grandchild pid: %v", readErr)
	}
	pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if convErr != nil {
		t.Fatalf("parse pid %q: %v", raw, convErr)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("grandchild process %d is still alive", pid)
}

func TestDefaultTools(t *testing.T) {
	tools := aitool.DefaultTools()
	if len(tools) != 1 || tools[0].Name() != "antigravity" {
		t.Fatalf("DefaultTools = %+v", tools)
	}
}
