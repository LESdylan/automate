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
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/univers42/jobRadar42/internal/config"
	"github.com/univers42/jobRadar42/internal/infrastructure/httpapi"
	"github.com/univers42/jobRadar42/internal/infrastructure/mock"
	"github.com/univers42/jobRadar42/internal/runtime"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, out, logs io.Writer) int {
	var level slog.LevelVar
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: &level}))
	flags := flag.NewFlagSet("jobradar", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", "", "JSON file")
	if flags.Parse(args) != nil || flags.NArg() == 0 {
		logger.ErrorContext(ctx, "expected tick, serve, admin, mock, estimate, health or version")
		return 2
	}
	command := flags.Arg(0)
	rest := flags.Args()[1:]
	if command == "version" && len(rest) == 0 {
		if _, err := fmt.Fprintln(out, version); err != nil {
			return 1
		}
		return 0
	}
	var allowOver bool
	if command == "estimate" {
		flags.BoolVar(&allowOver, "allow-over", false, "report scenarios above the cutoff without failing")
	}
	if flags.Parse(rest) != nil {
		return 2
	}
	rest = flags.Args()
	var action, reason, actor, operation, target string
	if command == "admin" && len(rest) > 0 {
		action = rest[0]
		if action == "pause" {
			flags.StringVar(&reason, "reason", "", "pause reason")
		}
		rest = rest[1:]
		if action == "telegram-webhook" {
			if len(rest) == 0 {
				return 2
			}
			operation, rest = rest[0], rest[1:]
			switch operation {
			case "set":
				flags.StringVar(&target, "url", "", "public https URL")
			case "delete", "info":
			default:
				return 2
			}
		}
		if action == "reset-clock" {
			flags.StringVar(&actor, "actor", "", "reset actor")
			flags.StringVar(&reason, "reason", "", "reset reason")
		}
		if flags.Parse(rest) != nil || flags.NArg() != 0 {
			return 2
		}
		if action == "reset-clock" && (strings.TrimSpace(actor) == "" || strings.TrimSpace(reason) == "") {
			logger.ErrorContext(ctx, "reset-clock requires -actor and -reason")
			return 2
		}
	}
	if command != "admin" && len(rest) != 0 {
		return 2
	}
	c, err := config.Load(ctx, *path)
	if err != nil {
		msg := "invalid configuration"
		if strings.Contains(err.Error(), "not built in this binary") {
			msg = "storage driver not built in this binary"
		}
		if errors.Is(err, config.ErrWebhookSecret) {
			msg = err.Error()
		}
		logger.ErrorContext(ctx, msg)
		return 1
	}
	var configured slog.Level
	if err := configured.UnmarshalText([]byte(c.Log.Level)); err != nil {
		return 1
	}
	level.Set(configured)
	logger.DebugContext(ctx, "configuration", "config", c.Redacted())
	if command == "health" {
		if err := probe(ctx, c.HTTP.Listen); err != nil {
			logger.ErrorContext(ctx, "health probe failed", "error", err)
			return 1
		}
		return 0
	}
	if command == "estimate" {
		if err := estimate(ctx, c, out, allowOver); err != nil {
			logger.ErrorContext(ctx, "estimate failed", "error", err)
			return 1
		}
		return 0
	}
	if command == "admin" && action == "create-table" {
		if err := createTable(ctx, c, out); err != nil {
			logger.ErrorContext(ctx, "create table failed", "error", err)
			return 1
		}
		return 0
	}
	if command == "admin" && action == "telegram-webhook" {
		if err := telegramWebhook(ctx, c, operation, target, out); err != nil {
			logger.ErrorContext(ctx, "telegram webhook command failed", "error", err)
			return 1
		}
		return 0
	}
	opts := []runtime.Option{runtime.WithVersion(version)}
	if command != "tick" {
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
	switch command {
	case "tick":
		_, err = r.Run(ctx)
	case "admin":
		err = admin(ctx, r, action, reason, actor, out)
	case "serve", "mock":
		var lc net.ListenConfig
		var l net.Listener
		l, err = lc.Listen(ctx, "tcp", c.HTTP.Listen)
		if err == nil {
			if command == "mock" {
				err = serve(ctx, l, mockHandler(r), nil, logger)
			} else {
				h := health(r)
				var opts []func(*http.Server)
				if c.HTTP.Enabled {
					api, apiErr := buildAPI(r, c)
					if apiErr != nil {
						logger.ErrorContext(ctx, "automation API initialization failed", "error", apiErr)
						return 1
					}
					h.Handle("/", api.Handler())
					opts = append(opts, api.Apply)
				}
				stopMetrics, metricsErr := startMetrics(ctx, c, r, logger)
				if metricsErr != nil {
					logger.ErrorContext(ctx, "metrics listener failed", "error", metricsErr)
					return 1
				}
				schedule, listenErr := scheduler(ctx, r, c, logger)
				if listenErr != nil {
					stopMetrics()
					_ = l.Close()
					logger.ErrorContext(ctx, "telegram webhook initialization failed", "error", listenErr)
					return 1
				}
				err = serve(ctx, l, h, schedule, logger, opts...)
				stopMetrics()
			}
		}
	default:
		logger.ErrorContext(ctx, "unknown command")
		return 2
	}
	if err != nil {
		if command != "tick" {
			logger.ErrorContext(ctx, "command failed", "command", command)
		}
		return 1
	}
	return 0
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
	case "reset-clock":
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/readyz", nil)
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
