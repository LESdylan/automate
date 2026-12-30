package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain"
)

func owns(current, want domain.SchedulerLease) bool {
	return current.Owner != nil && want.Owner != nil && *current.Owner == *want.Owner && current.Fence == want.Fence
}

type stateRow struct {
	state       domain.SystemState
	lostThrough string
}

const stateColumns = "paused, manual_pause, reason, actor, changed_at, mode, margin_since, notice_version, event_count, host_cooldowns, events_lost_through, version"

const saveStateSQL = "INSERT INTO system_state (state_key, " + stateColumns + ") VALUES ('STATE', $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) ON CONFLICT (state_key) DO UPDATE SET paused = excluded.paused, manual_pause = excluded.manual_pause, reason = excluded.reason, actor = excluded.actor, changed_at = excluded.changed_at, mode = excluded.mode, margin_since = excluded.margin_since, notice_version = excluded.notice_version, event_count = excluded.event_count, host_cooldowns = excluded.host_cooldowns, events_lost_through = excluded.events_lost_through, version = excluded.version WHERE system_state.version = excluded.version - 1"

func readState(ctx context.Context, s session) (stateRow, error) {
	var r stateRow
	var reason, actor, cooldowns sql.NullString
	var changed, margin sql.NullTime
	var notice sql.NullInt64
	err := s.QueryRowContext(ctx, "SELECT "+stateColumns+" FROM system_state WHERE state_key = 'STATE' FOR UPDATE").
		Scan(&r.state.Paused, &r.state.ManualPause, &reason, &actor, &changed, &r.state.Mode, &margin,
			&notice, &r.state.EventCount, &cooldowns, &r.lostThrough, &r.state.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return stateRow{}, nil
	}
	if err != nil {
		return stateRow{}, err
	}
	var d decoder
	stamps := map[string]int64{}
	d.json(cooldowns, &stamps)
	if d.err != nil {
		return stateRow{}, d.err
	}
	if cooldowns.Valid {
		r.state.HostCooldowns = make(map[string]time.Time, len(stamps))
		for host, at := range stamps {
			r.state.HostCooldowns[host] = time.UnixMicro(at).UTC()
		}
	}
	r.state.Reason, r.state.Actor = text(reason), text(actor)
	r.state.ChangedAt, r.state.MarginSince = utcPtr(changed), utcPtr(margin)
	r.state.NoticeVersion = integer(notice)
	return r, nil
}

func saveState(ctx context.Context, s session, r stateRow) error {
	var e encoder
	stamps := map[string]int64{}
	for host, at := range r.state.HostCooldowns {
		stamps[host] = at.UnixMicro()
	}
	var cooldowns any
	if r.state.HostCooldowns != nil {
		cooldowns = e.json(stamps)
	}
	args := []any{
		r.state.Paused, r.state.ManualPause, optionalText(r.state.Reason), optionalText(r.state.Actor),
		instantPtr(r.state.ChangedAt), r.state.Mode, instantPtr(r.state.MarginSince),
		optionalInteger(r.state.NoticeVersion), r.state.EventCount, cooldowns, r.lostThrough, r.state.Version,
	}
	if e.err != nil {
		return e.err
	}
	return written(exec(ctx, s, saveStateSQL, args...))
}

func (s store) GetState(ctx context.Context) (domain.SystemState, error) {
	var out domain.SystemState
	err := s.db.write(ctx, func(tx *sql.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, err := readState(ctx, tx)
		if err != nil {
			return err
		}
		if row.state.Version == 0 {
			return app.ErrNotFound
		}
		next, err := s.reconcileEvents(ctx, tx, row)
		if err != nil {
			return err
		}
		out = next.state
		return nil
	})
	return out, err
}

func (s store) PutState(ctx context.Context, v domain.SystemState, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		row, err := readState(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkVersion(row.state.Version, expected); err != nil {
			return err
		}
		if err := v.Validate(); err != nil {
			return fmt.Errorf("state: %w", err)
		}
		v.Version, v.EventCount = expected+1, row.state.EventCount
		return saveState(ctx, tx, stateRow{state: v, lostThrough: row.lostThrough})
	})
}

const leaseColumns = "name, owner, fence, acquired_at, valid_until, version"

const saveLeaseSQL = "INSERT INTO scheduler_leases (" + leaseColumns + ") VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (name) DO UPDATE SET owner = excluded.owner, fence = excluded.fence, acquired_at = excluded.acquired_at, valid_until = excluded.valid_until, version = excluded.version WHERE scheduler_leases.version = excluded.version - 1"

func scanLease(row scanner) (domain.SchedulerLease, error) {
	var v domain.SchedulerLease
	var owner sql.NullString
	var acquired, valid sql.NullTime
	if err := row.Scan(&v.Name, &owner, &v.Fence, &acquired, &valid, &v.Version); err != nil {
		return domain.SchedulerLease{}, err
	}
	v.Owner, v.AcquiredAt, v.ValidUntil = text(owner), utc(acquired), utc(valid)
	return v, nil
}

func leaseRow(ctx context.Context, s session, name string, lock bool) (domain.SchedulerLease, error) {
	v, err := scanLease(s.QueryRowContext(ctx,
		forUpdate("SELECT "+leaseColumns+" FROM scheduler_leases WHERE name = $1", lock), name))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.SchedulerLease{}, nil
	}
	return v, err
}

func saveLease(ctx context.Context, s session, v domain.SchedulerLease) error {
	return written(exec(ctx, s, saveLeaseSQL, v.Name, optionalText(v.Owner), v.Fence, instant(v.AcquiredAt), instant(v.ValidUntil), v.Version))
}

func (s store) GetLease(ctx context.Context, name string) (domain.SchedulerLease, error) {
	v, err := leaseRow(ctx, s.db.handle, name, false)
	if err != nil {
		return domain.SchedulerLease{}, err
	}
	if v.Name == "" {
		return domain.SchedulerLease{}, app.ErrNotFound
	}
	return v, nil
}

func (s store) AcquireLease(ctx context.Context, name, owner string, ttl time.Duration, now time.Time) (domain.SchedulerLease, error) {
	var out domain.SchedulerLease
	err := s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		old, err := leaseRow(ctx, tx, name, true)
		if err != nil {
			return err
		}
		if old.Owner != nil && now.Before(old.ValidUntil) || old.Fence == math.MaxInt64 || ttl <= 0 {
			return app.ErrConflict
		}
		v := domain.SchedulerLease{
			Name: name, Owner: &owner, Fence: old.Fence + 1,
			AcquiredAt: now, ValidUntil: now.Add(ttl), Version: old.Version + 1,
		}
		if err := v.Validate(); err != nil {
			return fmt.Errorf("acquire lease: %w", err)
		}
		if err := saveLease(ctx, tx, v); err != nil {
			return err
		}
		out = v
		return nil
	})
	return out, err
}

func (s store) RenewLease(ctx context.Context, l domain.SchedulerLease, ttl time.Duration, now time.Time) (domain.SchedulerLease, error) {
	var out domain.SchedulerLease
	err := s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		v, err := leaseRow(ctx, tx, l.Name, true)
		if err != nil {
			return err
		}
		if !owns(v, l) || v.Version != l.Version || !now.Before(v.ValidUntil) || ttl <= 0 || now.Add(ttl).Before(v.ValidUntil) {
			return app.ErrConflict
		}
		v.ValidUntil, v.Version = now.Add(ttl), v.Version+1
		if err := saveLease(ctx, tx, v); err != nil {
			return err
		}
		out = v
		return nil
	})
	return out, err
}

func (s store) ReleaseLease(ctx context.Context, l domain.SchedulerLease) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		v, err := leaseRow(ctx, tx, l.Name, true)
		if err != nil {
			return err
		}
		if !owns(v, l) {
			return app.ErrConflict
		}
		v.Owner, v.Version = nil, v.Version+1
		return saveLease(ctx, tx, v)
	})
}

const saveCursorSQL = "INSERT INTO cursors (consumer, after_id, version) VALUES ($1, $2, $3) ON CONFLICT (consumer) DO UPDATE SET after_id = excluded.after_id, version = excluded.version WHERE cursors.version = excluded.version - 1"

func cursorRow(ctx context.Context, s session, consumer string, lock bool) (domain.Cursor, error) {
	var v domain.Cursor
	var after sql.NullString
	err := s.QueryRowContext(ctx, forUpdate("SELECT consumer, after_id, version FROM cursors WHERE consumer = $1", lock), consumer).
		Scan(&v.Consumer, &after, &v.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Cursor{}, nil
	}
	v.After = text(after)
	return v, err
}

func (s store) GetCursor(ctx context.Context, consumer string) (domain.Cursor, error) {
	v, err := cursorRow(ctx, s.db.handle, consumer, false)
	if err != nil {
		return domain.Cursor{}, err
	}
	if v.Consumer == "" {
		return domain.Cursor{}, app.ErrNotFound
	}
	return v, nil
}

func checkCursorAdvance(c domain.Cursor, after string, expected int64) (bool, error) {
	if err := checkVersion(c.Version, expected); err != nil {
		return false, err
	}
	if c.After != nil {
		if after < *c.After {
			return false, app.ErrConflict
		}
		if after == *c.After {
			return true, nil
		}
	}
	return false, nil
}

func (s store) AdvanceCursor(ctx context.Context, consumer, after string, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		c, err := cursorRow(ctx, tx, consumer, true)
		if err != nil {
			return err
		}
		if done, err := checkCursorAdvance(c, after, expected); err != nil || done {
			return err
		}
		next := domain.Cursor{Consumer: consumer, After: &after, Version: expected + 1}
		if err := next.Validate(); err != nil {
			return fmt.Errorf("advance cursor: %w", err)
		}
		return written(exec(ctx, tx, saveCursorSQL, next.Consumer, after, next.Version))
	})
}

const saveOffsetSQL = "INSERT INTO telegram_offsets (bot_key, next_update_id, version) VALUES ('OFFSET', $1, $2) ON CONFLICT (bot_key) DO UPDATE SET next_update_id = excluded.next_update_id, version = excluded.version WHERE telegram_offsets.version = excluded.version - 1"

func offsetRow(ctx context.Context, s session, lock bool) (domain.TelegramOffset, error) {
	var v domain.TelegramOffset
	var next sql.NullInt64
	err := s.QueryRowContext(ctx, forUpdate("SELECT next_update_id, version FROM telegram_offsets WHERE bot_key = 'OFFSET'", lock)).Scan(&next, &v.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.TelegramOffset{}, nil
	}
	v.NextUpdateID = integer(next)
	return v, err
}

func (s store) GetTelegramOffset(ctx context.Context) (domain.TelegramOffset, error) {
	v, err := offsetRow(ctx, s.db.handle, false)
	if err != nil {
		return domain.TelegramOffset{}, err
	}
	if v.NextUpdateID == nil {
		return domain.TelegramOffset{}, app.ErrNotFound
	}
	return v, nil
}

func (s store) AdvanceTelegramOffset(ctx context.Context, next int64, expected *int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		current, err := offsetRow(ctx, tx, true)
		if err != nil {
			return err
		}
		old := current.NextUpdateID
		if next < 0 || (old == nil) != (expected == nil) || old != nil && (*old != *expected || next < *old) {
			return app.ErrConflict
		}
		if old != nil && next == *old {
			return nil
		}
		return written(exec(ctx, tx, saveOffsetSQL, next, current.Version+1))
	})
}
