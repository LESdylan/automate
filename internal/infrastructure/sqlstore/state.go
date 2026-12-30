package sqlstore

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

func (db *DB) readState(ctx context.Context, s session) (stateRow, error) {
	var r stateRow
	var reason, actor, cooldowns sql.NullString
	changed, margin := db.dialect.timeTarget(), db.dialect.timeTarget()
	var notice sql.NullInt64
	err := s.QueryRowContext(ctx, db.stmts.readState).
		Scan(&r.state.Paused, &r.state.ManualPause, &reason, &actor, &changed, &r.state.Mode, &margin,
			&notice, &r.state.EventCount, &cooldowns, &r.lostThrough, &r.state.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return stateRow{}, nil
	}
	if err != nil {
		return stateRow{}, err
	}
	var dec decoder
	stamps := map[string]int64{}
	dec.json(cooldowns, &stamps)
	if dec.err != nil {
		return stateRow{}, dec.err
	}
	if cooldowns.Valid {
		r.state.HostCooldowns = make(map[string]time.Time, len(stamps))
		for host, at := range stamps {
			r.state.HostCooldowns[host] = db.dialect.DecodeTimestamp(at).UTC()
		}
	}
	r.state.Reason, r.state.Actor = text(reason), text(actor)
	r.state.ChangedAt, r.state.MarginSince = changed.instantPtr(), margin.instantPtr()
	r.state.NoticeVersion = integer(notice)
	return r, nil
}

func (db *DB) saveState(ctx context.Context, s session, r stateRow) error {
	var e encoder
	stamps := map[string]int64{}
	for host, at := range r.state.HostCooldowns {
		stamps[host] = db.dialect.EncodeTimestamp(at)
	}
	var cooldowns any
	if r.state.HostCooldowns != nil {
		cooldowns = e.json(stamps)
	}
	args := []any{
		r.state.Paused, r.state.ManualPause, optionalText(r.state.Reason), optionalText(r.state.Actor),
		db.dialect.timePtrArg(r.state.ChangedAt), r.state.Mode, db.dialect.timePtrArg(r.state.MarginSince),
		optionalInteger(r.state.NoticeVersion), r.state.EventCount, cooldowns, r.lostThrough, r.state.Version,
	}
	if e.err != nil {
		return e.err
	}
	return written(db.exec(ctx, s, db.stmts.saveState, args...))
}

func (s store) GetState(ctx context.Context) (domain.SystemState, error) {
	var out domain.SystemState
	err := s.db.write(ctx, func(tx *sql.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, err := s.db.readState(ctx, tx)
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
		row, err := s.db.readState(ctx, tx)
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
		return s.db.saveState(ctx, tx, stateRow{state: v, lostThrough: row.lostThrough})
	})
}

const leaseColumns = "name, owner, fence, acquired_at, valid_until, version"

func (d Dialect) scanLease(row scanner) (domain.SchedulerLease, error) {
	var v domain.SchedulerLease
	var owner sql.NullString
	acquired, valid := d.timeTarget(), d.timeTarget()
	if err := row.Scan(&v.Name, &owner, &v.Fence, &acquired, &valid, &v.Version); err != nil {
		return domain.SchedulerLease{}, err
	}
	v.Owner, v.AcquiredAt, v.ValidUntil = text(owner), acquired.instant(), valid.instant()
	return v, nil
}

func (db *DB) leaseRow(ctx context.Context, s session, query, name string) (domain.SchedulerLease, error) {
	v, err := db.dialect.scanLease(s.QueryRowContext(ctx, query, name))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.SchedulerLease{}, nil
	}
	return v, err
}

func (db *DB) saveLease(ctx context.Context, s session, v domain.SchedulerLease) error {
	return written(db.exec(ctx, s, db.stmts.saveLease, v.Name, optionalText(v.Owner), v.Fence, db.dialect.TimeArg(v.AcquiredAt), db.dialect.TimeArg(v.ValidUntil), v.Version))
}

func (s store) GetLease(ctx context.Context, name string) (domain.SchedulerLease, error) {
	v, err := s.db.leaseRow(ctx, s.db.handle, s.db.stmts.selectLease, name)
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
		old, err := s.db.leaseRow(ctx, tx, s.db.stmts.selectLeaseLock, name)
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
		if err := s.db.saveLease(ctx, tx, v); err != nil {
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
		v, err := s.db.leaseRow(ctx, tx, s.db.stmts.selectLeaseLock, l.Name)
		if err != nil {
			return err
		}
		if !owns(v, l) || v.Version != l.Version || !now.Before(v.ValidUntil) || ttl <= 0 || now.Add(ttl).Before(v.ValidUntil) {
			return app.ErrConflict
		}
		v.ValidUntil, v.Version = now.Add(ttl), v.Version+1
		if err := s.db.saveLease(ctx, tx, v); err != nil {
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
		v, err := s.db.leaseRow(ctx, tx, s.db.stmts.selectLeaseLock, l.Name)
		if err != nil {
			return err
		}
		if !owns(v, l) {
			return app.ErrConflict
		}
		v.Owner, v.Version = nil, v.Version+1
		return s.db.saveLease(ctx, tx, v)
	})
}

func cursorRow(ctx context.Context, s session, query, consumer string) (domain.Cursor, error) {
	var v domain.Cursor
	var after sql.NullString
	err := s.QueryRowContext(ctx, query, consumer).Scan(&v.Consumer, &after, &v.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Cursor{}, nil
	}
	v.After = text(after)
	return v, err
}

func (s store) GetCursor(ctx context.Context, consumer string) (domain.Cursor, error) {
	v, err := cursorRow(ctx, s.db.handle, s.db.stmts.selectCursor, consumer)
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
		c, err := cursorRow(ctx, tx, s.db.stmts.selectCursorLock, consumer)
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
		return written(s.db.exec(ctx, tx, s.db.stmts.saveCursor, next.Consumer, after, next.Version))
	})
}

func offsetRow(ctx context.Context, s session, query string) (domain.TelegramOffset, error) {
	var v domain.TelegramOffset
	var next sql.NullInt64
	err := s.QueryRowContext(ctx, query).Scan(&next, &v.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.TelegramOffset{}, nil
	}
	v.NextUpdateID = integer(next)
	return v, err
}

func (s store) GetTelegramOffset(ctx context.Context) (domain.TelegramOffset, error) {
	v, err := offsetRow(ctx, s.db.handle, s.db.stmts.selectOffset)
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
		current, err := offsetRow(ctx, tx, s.db.stmts.selectOffsetLock)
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
		return written(s.db.exec(ctx, tx, s.db.stmts.saveOffset, next, current.Version+1))
	})
}
