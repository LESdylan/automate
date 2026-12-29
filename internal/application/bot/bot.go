package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/sourcediscovery"
	"github.com/univers42/jobRadar42/internal/application/tick"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

const (
	defaultUpdateLimit   = 100
	defaultListLimit     = 5
	defaultScanLimit     = 200
	defaultArgumentLimit = 128
	pageSize             = 100
	noProfile            = "No candidate profile is linked to this Telegram user."
)

type Control interface {
	Pause(ctx context.Context, reason, actor string) error
	Resume(ctx context.Context, actor string) error
}

type Usage interface {
	GetUsage(ctx context.Context) (rg.UsageReport, error)
}

type Deps struct {
	Messenger    app.Messenger
	State        app.StateStore
	Sources      app.SourceStore
	Jobs         app.JobStore
	Matches      app.MatchStore
	Applications app.ApplicationStore
	Governor     app.Governor
	Usage        Usage
	Control      Control
	Discovery    *sourcediscovery.Service
	Clock        app.Clock
	Log          *slog.Logger
}

type Config struct {
	AllowedUserIDs []int64
	AdminUserIDs   []int64
	UserIDs        []string
	Hosts          map[sources.Provider]string
	UpdateLimit    int
	ListLimit      int
	ScanLimit      int
	ArgumentLimit  int
}

type Result struct {
	Updates, Unauthorized, Commands, Callbacks int64
}

type Step struct {
	deps         Deps
	cfg          Config
	updates      atomic.Int64
	unauthorized atomic.Int64
	commands     atomic.Int64
	callbacks    atomic.Int64
}

func New(deps Deps, cfg Config) *Step {
	cfg.AllowedUserIDs = slices.Clone(cfg.AllowedUserIDs)
	cfg.AdminUserIDs = slices.Clone(cfg.AdminUserIDs)
	cfg.UserIDs = slices.Clone(cfg.UserIDs)
	if cfg.UpdateLimit <= 0 {
		cfg.UpdateLimit = defaultUpdateLimit
	}
	if cfg.ListLimit <= 0 {
		cfg.ListLimit = defaultListLimit
	}
	if cfg.ScanLimit <= 0 {
		cfg.ScanLimit = defaultScanLimit
	}
	if cfg.ArgumentLimit <= 0 {
		cfg.ArgumentLimit = defaultArgumentLimit
	}
	if deps.Log == nil {
		deps.Log = slog.New(slog.DiscardHandler)
	}
	return &Step{deps: deps, cfg: cfg}
}

func (s *Step) Name() string { return "telegram" }

func (s *Step) Control() bool { return true }

func (s *Step) Result() Result {
	return Result{
		Updates:      s.updates.Load(),
		Unauthorized: s.unauthorized.Load(),
		Commands:     s.commands.Load(),
		Callbacks:    s.callbacks.Load(),
	}
}

func (s *Step) Run(ctx context.Context, run *tick.Run) error {
	s.updates.Store(0)
	s.unauthorized.Store(0)
	s.commands.Store(0)
	s.callbacks.Store(0)
	offset, err := s.deps.State.GetTelegramOffset(ctx)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return fmt.Errorf("read telegram offset: %w", err)
	}
	var next int64
	var expected *int64
	if offset.NextUpdateID != nil {
		next, expected = *offset.NextUpdateID, offset.NextUpdateID
	}
	updates, err := s.deps.Messenger.Poll(ctx, next, s.cfg.UpdateLimit)
	if err != nil {
		return fmt.Errorf("poll telegram: %w", err)
	}
	for _, update := range updates {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.updates.Add(1)
		if !slices.Contains(s.cfg.AllowedUserIDs, update.UserID) {
			s.unauthorized.Add(1)
		} else if err := s.handle(ctx, run, update); err != nil {
			return err
		}
		following := update.ID + 1
		if err := s.deps.State.AdvanceTelegramOffset(ctx, following, expected); err != nil {
			return fmt.Errorf("advance telegram offset to %d: %w", following, err)
		}
		expected = new(following)
	}
	return nil
}

func (s *Step) handle(ctx context.Context, run *tick.Run, update app.Update) error {
	if update.Callback != "" || update.CallbackID != "" {
		s.callbacks.Add(1)
		return s.callback(ctx, update)
	}
	if strings.TrimSpace(update.Text) == "" {
		return nil
	}
	s.commands.Add(1)
	return s.command(ctx, run, update)
}

func (s *Step) reply(ctx context.Context, run *tick.Run, chatID int64, text string) error {
	if err := s.deps.Messenger.Send(ctx, app.Message{ChatID: chatID, Text: fitReply(text)}); err != nil {
		return fmt.Errorf("send telegram reply: %w", err)
	}
	run.Counters.Add(tick.Counters{Messages: 1})
	return nil
}

func (s *Step) user(ctx context.Context, update app.Update) (string, error) {
	identity := strconv.FormatInt(update.UserID, 10)
	for _, id := range s.cfg.UserIDs {
		user, err := s.deps.Matches.GetUser(ctx, id)
		if errors.Is(err, app.ErrNotFound) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("load user %s: %w", id, err)
		}
		if user.TelegramUserID == identity || user.ChatID != nil && *user.ChatID == identity {
			return id, nil
		}
	}
	return "", nil
}

func actorOf(update app.Update) string { return strconv.FormatInt(update.UserID, 10) }

func (s *Step) isAdmin(update app.Update) bool {
	return slices.Contains(s.cfg.AdminUserIDs, update.UserID)
}

func actionID(update app.Update, action string) string {
	return "telegram/" + strconv.FormatInt(update.ID, 10) + "/" + action
}

func collect[T any](ctx context.Context, limit int, fetch func(context.Context, int, string) (app.Page[T], error)) ([]T, bool, error) {
	var out []T
	cursor := ""
	for {
		page, err := fetch(ctx, pageSize, cursor)
		if err != nil {
			return nil, false, err
		}
		out = append(out, page.Items...)
		if page.Cursor == "" {
			return out, false, nil
		}
		if len(out) >= limit {
			return out, true, nil
		}
		cursor = page.Cursor
	}
}
