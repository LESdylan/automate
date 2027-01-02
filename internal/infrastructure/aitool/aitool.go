//go:build linux || darwin

package aitool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/LESdylan/automate/internal/application/workshop"
)

const (
	defaultToolTimeout = 5 * time.Minute
	maxOutputBytes     = 64 * 1024
)

type Spec struct {
	Name        string
	Program     string
	Args        []string
	PromptIndex int
	Timeout     time.Duration
}

type Runner struct {
	spec Spec
}

func New(spec Spec) *Runner {
	if spec.Timeout <= 0 {
		spec.Timeout = defaultToolTimeout
	}
	return &Runner{spec: spec}
}

func DefaultTools() []workshop.Tool {
	return []workshop.Tool{
		New(Spec{
			Name:        "antigravity",
			Program:     "agy",
			Args:        []string{"--print", "", "--mode", "plan", "--sandbox", "--print-timeout", "280s"},
			PromptIndex: 1,
		}),
	}
}

func (r *Runner) Name() string {
	return r.spec.Name
}

func (r *Runner) Available() bool {
	_, err := exec.LookPath(r.spec.Program)
	return err == nil
}

func (r *Runner) Run(ctx context.Context, prompt string) (string, error) {
	resolved, err := exec.LookPath(r.spec.Program)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", r.spec.Name, err)
	}
	workDir, err := os.MkdirTemp("", "jobradar-workshop-*")
	if err != nil {
		return "", fmt.Errorf("create workdir: %w", err)
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	args := r.buildArgs(prompt)
	runCtx, cancel := context.WithTimeout(ctx, r.spec.Timeout)
	defer cancel()

	cmd := &exec.Cmd{
		Path:        resolved,
		Args:        append([]string{resolved}, args...),
		Dir:         workDir,
		Env:         filteredEnv(os.Environ()),
		Stderr:      io.Discard,
		SysProcAttr: &syscall.SysProcAttr{Setpgid: true},
	}

	return r.execute(runCtx, cancel, cmd)
}

func (r *Runner) execute(runCtx context.Context, cancel context.CancelFunc, cmd *exec.Cmd) (string, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("stdout pipe %s: %w", r.spec.Name, err)
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start %s: %w", r.spec.Name, err)
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		select {
		case <-runCtx.Done():
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		case <-done:
		}
	}()

	out, readErr := io.ReadAll(io.LimitReader(stdout, maxOutputBytes))
	if len(out) >= maxOutputBytes {
		cancel()
		_ = cmd.Wait()
		close(done)
		wg.Wait()
		return "", fmt.Errorf("tool %s output reached %d byte limit", r.spec.Name, maxOutputBytes)
	}

	waitErr := cmd.Wait()
	close(done)
	wg.Wait()
	if ctxErr := runCtx.Err(); ctxErr != nil {
		return "", fmt.Errorf("tool %s: %w", r.spec.Name, ctxErr)
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return "", fmt.Errorf("tool %s exited with code %d", r.spec.Name, exitErr.ExitCode())
		}
		return "", fmt.Errorf("wait %s: %w", r.spec.Name, waitErr)
	}
	if readErr != nil {
		return "", fmt.Errorf("read %s output: %w", r.spec.Name, readErr)
	}
	return string(out), nil
}

func (r *Runner) buildArgs(prompt string) []string {
	args := slices.Clone(r.spec.Args)
	if r.spec.PromptIndex >= 0 && r.spec.PromptIndex < len(args) {
		args[r.spec.PromptIndex] = prompt
	}
	return args
}

func filteredEnv(environ []string) []string {
	var out []string
	for _, entry := range environ {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if key == "HOME" || key == "PATH" || key == "USER" || key == "LANG" || strings.HasPrefix(key, "XDG_") {
			out = append(out, entry)
		}
	}
	return out
}
