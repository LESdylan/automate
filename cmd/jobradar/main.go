package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/infrastructure/httpapi"
	"github.com/LESdylan/automate/internal/infrastructure/mock"
	"github.com/LESdylan/automate/internal/runtime"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

const resetClockAction = "reset-clock"

var errReported = errors.New("failure already reported")

type cliOptions struct {
	configPath string
	command    string
	action     string
	reason     string
	actor      string
	operation  string
	target     string
	allowOver  bool
	once       bool
}

func run(ctx context.Context, args []string, out, logs io.Writer) int {
	var level slog.LevelVar
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: &level}))
	cli, code, done := parseCLI(ctx, args, out, logger)
	if done {
		return code
	}
	c, ok := loadConfiguredRuntime(ctx, cli.configPath, &level, logger)
	if !ok {
		return 1
	}
	if handled, exitCode := runStandaloneCommand(ctx, c, cli, out, logger); handled {
		return exitCode
	}
	opts := []runtime.Option{runtime.WithVersion(version)}
	if cli.command != "tick" {
		opts = append(opts, runtime.AllowWebhook())
	}
	r, err := runtime.New(ctx, c, logger, opts...)
	if err != nil {
		msg := "runtime initialization failed"
		if errors.Is(err, runtime.ErrWebhookMode) {
			msg = err.Error()
		}
		logger.ErrorContext(ctx, msg)
		return 1
	}
	defer func() { _ = r.Close() }()
	return dispatchRuntimeCommand(ctx, c, r, cli, out, logger)
}

func parseCLI(ctx context.Context, args []string, out io.Writer, logger *slog.Logger) (cliOptions, int, bool) {
	flags := flag.NewFlagSet("jobradar", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", "", "JSON file")
	if flags.Parse(args) != nil || flags.NArg() == 0 {
		logger.ErrorContext(ctx, "expected tick, serve, admin, mock, estimate, health, workshop or version")
		return cliOptions{}, 2, true
	}
	cli := cliOptions{
		command: flags.Arg(0),
	}
	rest := flags.Args()[1:]
	if cli.command == "version" && len(rest) == 0 {
		if _, err := fmt.Fprintln(out, version); err != nil {
			return cliOptions{}, 1, true
		}
		return cli, 0, true
	}
	if cli.command == "estimate" {
		flags.BoolVar(&cli.allowOver, "allow-over", false, "report scenarios above the cutoff without failing")
	}
	if cli.command == "workshop" {
		flags.BoolVar(&cli.once, "once", false, "run one workshop pass and exit")
	}
	if flags.Parse(rest) != nil {
		return cliOptions{}, 2, true
	}
	cli.configPath = *path
	rest = flags.Args()
	if cli.command == "admin" && len(rest) > 0 {
		if !parseAdminCLI(ctx, flags, rest, &cli, logger) {
			return cliOptions{}, 2, true
		}
		cli.configPath = *path
		return cli, 0, false
	}
	if cli.command != "admin" && len(rest) != 0 {
		return cliOptions{}, 2, true
	}
	return cli, 0, false
}

func parseAdminCLI(ctx context.Context, flags *flag.FlagSet, rest []string, cli *cliOptions, logger *slog.Logger) bool {
	cli.action = rest[0]
	rest = rest[1:]
	switch cli.action {
	case "pause":
		flags.StringVar(&cli.reason, "reason", "", "pause reason")
	case "telegram-webhook":
		if !parseWebhookAdminCLI(flags, &rest, cli) {
			return false
		}
	case resetClockAction:
		flags.StringVar(&cli.actor, "actor", "", "reset actor")
		flags.StringVar(&cli.reason, "reason", "", "reset reason")
	}
	if flags.Parse(rest) != nil || flags.NArg() != 0 {
		return false
	}
	if cli.action == resetClockAction && (strings.TrimSpace(cli.actor) == "" || strings.TrimSpace(cli.reason) == "") {
		logger.ErrorContext(ctx, "reset-clock requires -actor and -reason")
		return false
	}
	return true
}

func parseWebhookAdminCLI(flags *flag.FlagSet, rest *[]string, cli *cliOptions) bool {
	if len(*rest) == 0 {
		return false
	}
	cli.operation, *rest = (*rest)[0], (*rest)[1:]
	switch cli.operation {
	case "set":
		flags.StringVar(&cli.target, "url", "", "public https URL")
	case "delete", "info":
	default:
		return false
	}
	return true
}

func loadConfiguredRuntime(ctx context.Context, configPath string, level *slog.LevelVar, logger *slog.Logger) (config.Config, bool) {
	c, err := config.Load(ctx, configPath)
	if err != nil {
		msg := "invalid configuration"
		if errors.Is(err, config.ErrWebhookSecret) {
			msg = err.Error()
		}
		logger.ErrorContext(ctx, msg)
		return config.Config{}, false
	}
	var configured slog.Level
	if err := configured.UnmarshalText([]byte(c.Log.Level)); err != nil {
		return config.Config{}, false
	}
	level.Set(configured)
	logger.DebugContext(ctx, "configuration", "config", c.Redacted())
	return c, true
}

func runStandaloneCommand(ctx context.Context, c config.Config, cli cliOptions, out io.Writer, logger *slog.Logger) (bool, int) {
	var err error
	var errMsg string
	switch {
	case cli.command == "health":
		err = probe(ctx, c.HTTP.Listen)
		errMsg = "health probe failed"
	case cli.command == "estimate":
		err = estimate(ctx, c, out, cli.allowOver)
		errMsg = "estimate failed"
	case cli.command == "admin" && cli.action == "create-table":
		err = createTable(ctx, c, out)
		errMsg = "create table failed"
	case cli.command == "admin" && cli.action == "telegram-webhook":
		err = telegramWebhook(ctx, c, cli.operation, cli.target, out)
		errMsg = "telegram webhook command failed"
	case cli.command == "workshop":
		err = runWorkshop(ctx, c, cli.once, logger)
		errMsg = "workshop failed"
	default:
		return false, 0
	}
	if err != nil {
		logger.ErrorContext(ctx, errMsg, "error", err)
		return true, 1
	}
	return true, 0
}

func dispatchRuntimeCommand(ctx context.Context, c config.Config, r *runtime.Runtime, cli cliOptions, out io.Writer, logger *slog.Logger) int {
	var err error
	switch cli.command {
	case "tick":
		_, err = r.Run(ctx)
	case "admin":
		err = admin(ctx, r, cli.action, cli.reason, cli.actor, out)
	case "serve", "mock":
		err = runServerCommand(ctx, c, r, cli.command, logger)
	default:
		logger.ErrorContext(ctx, "unknown command")
		return 2
	}
	if err == nil {
		return 0
	}
	if cli.command != "tick" && !errors.Is(err, errReported) {
		logger.ErrorContext(ctx, "command failed", "command", cli.command)
	}
	return 1
}

func runServerCommand(ctx context.Context, c config.Config, r *runtime.Runtime, command string, logger *slog.Logger) error {
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, "tcp", c.HTTP.Listen)
	if err != nil {
		return err
	}
	if command == "mock" {
		return serve(ctx, l, mockHandler(r), nil, logger)
	}
	h := health(r)
	var opts []func(*http.Server)
	if c.HTTP.Enabled {
		api, apiErr := buildAPI(r, c)
		if apiErr != nil {
			logger.ErrorContext(ctx, "automation API initialization failed", "error", apiErr)
			return errReported
		}
		h.Handle("/", api.Handler())
		opts = append(opts, api.Apply)
	}
	stopMetrics, metricsErr := startMetrics(ctx, c, r, logger)
	if metricsErr != nil {
		logger.ErrorContext(ctx, "metrics listener failed", "error", metricsErr)
		return errReported
	}
	schedule, listenErr := scheduler(ctx, r, c, logger)
	if listenErr != nil {
		if stopMetrics != nil {
			stopMetrics()
		}
		_ = l.Close()
		logger.ErrorContext(ctx, "telegram webhook initialization failed", "error", listenErr)
		return errReported
	}
	err = serve(ctx, l, h, schedule, logger, opts...)
	if stopMetrics != nil {
		stopMetrics()
	}
	return err
}

func admin(ctx context.Context, r *runtime.Runtime, action, reason, actor string, out io.Writer) error {
	var result any
	var err error
	switch action {
	case "pause":
		if strings.TrimSpace(reason) == "" {
			return errors.New("missing reason")
		}
		err = r.Control.Pause(ctx, reason, "admin")
	case "resume":
		err = r.Control.Resume(ctx, "admin")
	case resetClockAction:
		if err = r.Governor.ResetClock(ctx, time.Now().UTC(), actor, reason); err == nil {
			result, err = r.Control.Status(ctx)
		}
	case "status":
	case "usage":
		result, err = r.Governor.GetUsage(ctx)
	default:
		return errors.New("unknown admin action")
	}
	if result == nil && err == nil {
		result, err = r.Control.Status(ctx)
	}
	if err != nil {
		if errors.Is(err, rg.ErrClock) {
			_ = json.NewEncoder(out).Encode(map[string]any{"clock": "refused", "remedy": "admin reset-clock"})
		}
		return fmt.Errorf("admin: %w", err)
	}
	if err := json.NewEncoder(out).Encode(result); err != nil {
		return fmt.Errorf("admin output: %w", err)
	}
	return nil
}

func mockHandler(r *runtime.Runtime) http.Handler {
	mux := health(r)
	mux.Handle("/", mock.New())
	return mux
}

func buildAPI(r *runtime.Runtime, c config.Config) (*httpapi.API, error) {
	svc, err := r.Automation(c)
	if err != nil {
		return nil, err
	}
	return httpapi.New(httpapi.Config{
		Token:             c.HTTP.Token,
		MaxBodyBytes:      c.HTTP.MaxBodyBytes,
		MaxQueryBytes:     c.HTTP.MaxQueryBytes,
		MaxHeaderBytes:    c.HTTP.MaxHeaderBytes,
		MaxInFlight:       c.HTTP.MaxInFlight,
		AuthRateLimit:     c.HTTP.AuthRateLimit,
		RetryAfterSeconds: c.HTTP.RetryAfterSeconds,
		ReadTimeout:       time.Duration(c.HTTP.ReadTimeoutSeconds) * time.Second,
		WriteTimeout:      time.Duration(c.HTTP.WriteTimeoutSeconds) * time.Second,
		IdleTimeout:       time.Duration(c.HTTP.IdleTimeoutSeconds) * time.Second,
		ReadHeaderTimeout: time.Duration(c.HTTP.ReadHeaderTimeoutSeconds) * time.Second,
	}, svc)
}

func probe(ctx context.Context, listen string) error {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("health address: %w", err)
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ready := url.URL{Scheme: "http", Host: net.JoinHostPort(host, port), Path: "/readyz"}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ready.String(), nil)
	if err != nil {
		return fmt.Errorf("health request: %w", err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("health probe: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("health status: %d", res.StatusCode)
	}
	return nil
}

func health(r *runtime.Runtime) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"alive":true}`)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, req *http.Request) {
		age, err := r.Ready(req.Context())
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		var seconds *float64
		if age != nil {
			seconds = new(age.Seconds())
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ready": err == nil, "last_tick_age_seconds": seconds})
	})
	return mux
}

func serve(ctx context.Context, l net.Listener, h http.Handler, schedule func(context.Context) error, logger *slog.Logger, opts ...func(*http.Server)) error {
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return work }}
	for _, opt := range opts {
		opt(srv)
	}
	httpDone := make(chan error, 1)
	go func() { httpDone <- srv.Serve(l) }()
	scheduled := make(chan error, 1)
	if schedule != nil {
		go func() { scheduled <- schedule(work) }()
	}
	logger.InfoContext(ctx, "listening", "address", l.Addr().String())
	var err error
	select {
	case <-ctx.Done():
	case err = <-httpDone:
		httpDone = nil
	case err = <-scheduled:
		scheduled = nil
	}
	cancel()
	shutdown, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer stop()
	if e := srv.Shutdown(shutdown); e != nil {
		_ = srv.Close()
		return fmt.Errorf("shutdown: %w", e)
	}
	if httpDone != nil {
		if e := <-httpDone; !errors.Is(e, http.ErrServerClosed) {
			err = errors.Join(err, e)
		}
	}
	if schedule != nil && scheduled != nil {
		select {
		case e := <-scheduled:
			err = errors.Join(err, e)
		case <-shutdown.Done():
			return fmt.Errorf("scheduler shutdown: %w", shutdown.Err())
		}
	}
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}

func runWorkshop(ctx context.Context, c config.Config, once bool, logger *slog.Logger) error {
	runner, closeFn, err := runtime.NewWorkshop(ctx, c, logger)
	if err != nil {
		return err
	}
	defer func() { _ = closeFn() }()

	runPass := func() error {
		start := time.Now()
		res, runErr := runner.RunOnce(ctx)
		dur := time.Since(start)
		if runErr != nil {
			logger.ErrorContext(ctx, "workshop run", "task_id", res.TaskID, "tool", res.Tool, "outcome", res.Outcome, "duration", dur, "error", runErr)
			return runErr
		}
		level := slog.LevelInfo
		if res.Outcome == "idle" {
			level = slog.LevelDebug
		}
		logger.Log(ctx, level, "workshop run", "task_id", res.TaskID, "tool", res.Tool, "outcome", res.Outcome, "duration", dur)
		return nil
	}
	if once {
		return runPass()
	}
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		_ = runPass()
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
