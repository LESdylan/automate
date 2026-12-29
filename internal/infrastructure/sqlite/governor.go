package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"time"

	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

const expiredBatch = 1000

const governorColumns = "mode, reason, margin_since, pause_paused, pause_manual, pause_reason, pause_actor, pause_changed_at, snapshot_period, snapshot_sampled_at, snapshot_actual, snapshot_forecast, snapshot_limits, version"

const saveGovernorSQL = "INSERT INTO governor_state (state_key, " + governorColumns + ") VALUES ('GOVERNOR', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(state_key) DO UPDATE SET mode = excluded.mode, reason = excluded.reason, margin_since = excluded.margin_since, pause_paused = excluded.pause_paused, pause_manual = excluded.pause_manual, pause_reason = excluded.pause_reason, pause_actor = excluded.pause_actor, pause_changed_at = excluded.pause_changed_at, snapshot_period = excluded.snapshot_period, snapshot_sampled_at = excluded.snapshot_sampled_at, snapshot_actual = excluded.snapshot_actual, snapshot_forecast = excluded.snapshot_forecast, snapshot_limits = excluded.snapshot_limits, version = excluded.version WHERE governor_state.version = excluded.version - 1"

func governorState(ctx context.Context, s session) (rg.State, error) {
	var v rg.State
	var margin, changed, sampled sql.NullInt64
	var actual, forecast, limits sql.NullString
	err := s.QueryRowContext(ctx, "SELECT "+governorColumns+" FROM governor_state WHERE state_key = 'GOVERNOR'").
		Scan(&v.Mode, &v.Reason, &margin, &v.Pause.Paused, &v.Pause.Manual, &v.Pause.Reason, &v.Pause.Actor,
			&changed, &v.Snapshot.Period, &sampled, &actual, &forecast, &limits, &v.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return rg.State{}, nil
	}
	if err != nil {
		return rg.State{}, err
	}
	var d decoder
	d.json(actual, &v.Snapshot.Actual)
	d.json(forecast, &v.Snapshot.Forecast)
	d.json(limits, &v.Snapshot.Limits)
	if d.err != nil {
		return rg.State{}, d.err
	}
	v.MarginSince, v.Pause.ChangedAt, v.Snapshot.SampledAt = instant(margin), instant(changed), instant(sampled)
	return v, nil
}

func saveGovernor(ctx context.Context, s session, v rg.State) error {
	var e encoder
	args := []any{string(v.Mode), v.Reason, milliseconds(v.MarginSince),
		v.Pause.Paused, v.Pause.Manual, v.Pause.Reason, v.Pause.Actor, milliseconds(v.Pause.ChangedAt),
		v.Snapshot.Period, milliseconds(v.Snapshot.SampledAt),
		e.json(v.Snapshot.Actual), e.json(v.Snapshot.Forecast), e.json(v.Snapshot.Limits), v.Version}
	if e.err != nil {
		return e.err
	}
	return written(exec(ctx, s, saveGovernorSQL, args...))
}

func checkGovernor(stored, want rg.State) error {
	if stored.Version != want.Version {
		return rg.ErrConflict
	}
	if want.Version == math.MaxInt64 {
		return rg.ErrInvalid
	}
	return nil
}

func increment(dst, amount rg.ResourceCost) error {
	for name, n := range amount {
		if n < 0 || dst[name] > math.MaxInt64-n {
			return fmt.Errorf("%w: amount for %s", rg.ErrInvalid, name)
		}
		dst[name] += n
	}
	return nil
}

func (s store) LoadState(ctx context.Context) (rg.State, error) {
	if err := ctx.Err(); err != nil {
		return rg.State{}, err
	}
	return governorState(ctx, s.db.handle)
}

func (s store) SaveState(ctx context.Context, state rg.State) error {
	return s.db.writeGovernor(ctx, func(tx *sql.Tx) error {
		stored, err := governorState(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkGovernor(stored, state); err != nil {
			return err
		}
		state.Version++
		return saveGovernor(ctx, tx, state)
	})
}

const saveCountersSQL = "INSERT INTO resource_quotas (period_key, claimed, used, version) VALUES (?, ?, ?, ?) ON CONFLICT(period_key) DO UPDATE SET claimed = excluded.claimed, used = excluded.used, version = excluded.version WHERE resource_quotas.version = excluded.version - 1"

func countersRow(ctx context.Context, s session, key string) (rg.Counters, error) {
	var c rg.Counters
	var claimed, used sql.NullString
	err := s.QueryRowContext(ctx, "SELECT claimed, used, version FROM resource_quotas WHERE period_key = ?", key).
		Scan(&claimed, &used, &c.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return rg.Counters{}, nil
	}
	if err != nil {
		return rg.Counters{}, err
	}
	var d decoder
	d.json(claimed, &c.Claimed)
	d.json(used, &c.Used)
	return c, d.err
}

func saveCounters(ctx context.Context, s session, key string, c rg.Counters) error {
	var e encoder
	args := []any{key, e.json(c.Claimed), e.json(c.Used), c.Version}
	if e.err != nil {
		return e.err
	}
	return written(exec(ctx, s, saveCountersSQL, args...))
}

type ledgerEntry struct {
	totals  rg.ResourceCost
	buckets map[int64]rg.ResourceCost
}

type ledgerDay struct{ month, day string }

func ledgerRow(ctx context.Context, s session, day time.Time) (ledgerEntry, error) {
	var entry ledgerEntry
	var totals, buckets sql.NullString
	err := s.QueryRowContext(ctx, "SELECT totals, buckets FROM resource_usage_ledger WHERE month = ? AND day = ?",
		day.Format("2006-01"), day.Format("2006-01-02")).Scan(&totals, &buckets)
	if errors.Is(err, sql.ErrNoRows) {
		return ledgerEntry{totals: rg.ResourceCost{}}, nil
	}
	if err != nil {
		return ledgerEntry{}, err
	}
	var d decoder
	d.json(totals, &entry.totals)
	stamps := map[string]rg.ResourceCost{}
	d.json(buckets, &stamps)
	if d.err != nil {
		return ledgerEntry{}, d.err
	}
	if buckets.Valid {
		entry.buckets = make(map[int64]rg.ResourceCost, len(stamps))
		for key, cost := range stamps {
			at, err := strconv.ParseInt(key, 10, 64)
			if err != nil {
				return ledgerEntry{}, fmt.Errorf("decode ledger bucket: %w", err)
			}
			entry.buckets[at] = cost
		}
	}
	if entry.totals == nil {
		entry.totals = rg.ResourceCost{}
	}
	return entry, nil
}

func saveLedger(ctx context.Context, s session, day time.Time, entry ledgerEntry) error {
	var e encoder
	stamps := map[string]rg.ResourceCost{}
	for at, cost := range entry.buckets {
		stamps[strconv.FormatInt(at, 10)] = cost
	}
	var buckets any
	if entry.buckets != nil {
		buckets = e.json(stamps)
	}
	args := []any{day.Format("2006-01"), day.Format("2006-01-02"), e.json(entry.totals), buckets,
		day.AddDate(0, 13, 0).UnixMilli(), day.Add(48 * time.Hour).UnixMilli()}
	if e.err != nil {
		return e.err
	}
	return written(exec(ctx, s, "INSERT INTO resource_usage_ledger (month, day, totals, buckets, expires_at, compact_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(month, day) DO UPDATE SET totals = excluded.totals, buckets = excluded.buckets, expires_at = excluded.expires_at, compact_at = excluded.compact_at", args...))
}

func (s store) LoadCounters(ctx context.Context, periods []string, now time.Time) (rg.Ledger, error) {
	l := rg.Ledger{Periods: make(map[string]rg.Counters), Recent: rg.ResourceCost{}, Observed: 24 * time.Hour}
	if err := ctx.Err(); err != nil {
		return rg.Ledger{}, err
	}
	for _, key := range periods {
		c, err := countersRow(ctx, s.db.handle, key)
		if err != nil {
			return rg.Ledger{}, err
		}
		l.Periods[key] = c
	}
	start := now.UTC().Add(-l.Observed)
	for _, day := range []time.Time{start, now.UTC()} {
		entry, err := ledgerRow(ctx, s.db.handle, day.Truncate(24*time.Hour))
		if err != nil {
			return rg.Ledger{}, err
		}
		for at, usage := range entry.buckets {
			moment := time.UnixMilli(at).UTC()
			if moment.After(start) && !moment.After(now) {
				if err := increment(l.Recent, usage); err != nil {
					return rg.Ledger{}, err
				}
			}
		}
	}
	return l, nil
}

const reservationColumns = "reservation_id, periods, reserved, actual, state, emergency, valid_until, started_at, settled_at"

const saveReservationSQL = "INSERT INTO resource_reservations (" + reservationColumns + ", expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(reservation_id) DO UPDATE SET periods = excluded.periods, reserved = excluded.reserved, actual = excluded.actual, state = excluded.state, emergency = excluded.emergency, valid_until = excluded.valid_until, started_at = excluded.started_at, settled_at = excluded.settled_at, expires_at = excluded.expires_at"

func scanReservation(row scanner) (rg.Reservation, error) {
	var r rg.Reservation
	var periods, reserved, actual sql.NullString
	var valid, started, settled sql.NullInt64
	if err := row.Scan(&r.ID, &periods, &reserved, &actual, &r.State, &r.Emergency, &valid, &started, &settled); err != nil {
		return rg.Reservation{}, err
	}
	var d decoder
	d.json(periods, &r.Periods)
	d.json(reserved, &r.Reserved)
	d.json(actual, &r.Actual)
	if d.err != nil {
		return rg.Reservation{}, d.err
	}
	r.ValidUntil, r.StartedAt, r.SettledAt = instant(valid), instantPtr(started), instantPtr(settled)
	return r, nil
}

func reservationRow(ctx context.Context, s session, id string) (rg.Reservation, bool, error) {
	r, err := scanReservation(s.QueryRowContext(ctx, "SELECT "+reservationColumns+" FROM resource_reservations WHERE reservation_id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return rg.Reservation{}, false, nil
	}
	return r, err == nil, err
}

func saveReservation(ctx context.Context, s session, r rg.Reservation) error {
	var e encoder
	var expires any
	if r.SettledAt != nil {
		expires = r.SettledAt.Add(7 * 24 * time.Hour).UnixMilli()
	}
	args := []any{r.ID, e.json(r.Periods), e.json(r.Reserved), e.json(r.Actual), r.State, r.Emergency,
		milliseconds(r.ValidUntil), millisecondsPtr(r.StartedAt), millisecondsPtr(r.SettledAt), expires}
	if e.err != nil {
		return e.err
	}
	return written(exec(ctx, s, saveReservationSQL, args...))
}

func cloneReservation(r rg.Reservation) rg.Reservation {
	r.Reserved, r.Actual, r.Periods = maps.Clone(r.Reserved), maps.Clone(r.Actual), slices.Clone(r.Periods)
	if r.StartedAt != nil {
		at := *r.StartedAt
		r.StartedAt = &at
	}
	if r.SettledAt != nil {
		at := *r.SettledAt
		r.SettledAt = &at
	}
	return r
}

func (s store) Get(ctx context.Context, id string) (rg.Reservation, error) {
	if err := ctx.Err(); err != nil {
		return rg.Reservation{}, err
	}
	r, found, err := reservationRow(ctx, s.db.handle, id)
	if err != nil {
		return rg.Reservation{}, err
	}
	if !found {
		return rg.Reservation{}, rg.ErrNotFound
	}
	return r, nil
}

func (s store) Create(ctx context.Context, r rg.Reservation, claims []rg.Claim, state rg.State) (rg.Reservation, error) {
	var out rg.Reservation
	err := s.db.writeGovernor(ctx, func(tx *sql.Tx) error {
		stored, found, err := reservationRow(ctx, tx, r.ID)
		if err != nil {
			return err
		}
		if found {
			out = stored
			return nil
		}
		current, err := governorState(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkGovernor(current, state); err != nil {
			return err
		}
		if r.ID == "" || r.State != rg.Open || r.StartedAt != nil || r.SettledAt != nil || len(r.Actual) != 0 ||
			len(r.Reserved) == 0 || r.ValidUntil.IsZero() || len(claims) != len(r.Periods) || len(claims) == 0 {
			return rg.ErrInvalid
		}
		pending := make(map[string]rg.Counters)
		for _, claim := range claims {
			key := claim.Period
			if _, duplicate := pending[key]; duplicate || !slices.Contains(r.Periods, key) {
				return rg.ErrInvalid
			}
			c, err := countersRow(ctx, tx, key)
			if err != nil {
				return err
			}
			if c.Version != claim.Version {
				return rg.ErrConflict
			}
			if c.Version == math.MaxInt64 {
				return rg.ErrInvalid
			}
			for name, maximum := range claim.MaxClaimed {
				if c.Claimed[name] > maximum {
					return &rg.QuotaError{Resource: name}
				}
			}
			next := rg.ResourceCost{}
			maps.Copy(next, c.Claimed)
			if err := increment(next, r.Reserved); err != nil {
				return err
			}
			c.Claimed, c.Version = next, c.Version+1
			pending[key] = c
		}
		for key, c := range pending {
			if err := saveCounters(ctx, tx, key, c); err != nil {
				return err
			}
		}
		if err := saveReservation(ctx, tx, r); err != nil {
			return err
		}
		state.Version++
		if err := saveGovernor(ctx, tx, state); err != nil {
			return err
		}
		out = cloneReservation(r)
		return nil
	})
	return out, err
}

func sameHold(a, b rg.Reservation) bool {
	return a.ID == b.ID && a.Emergency == b.Emergency && a.ValidUntil.Equal(b.ValidUntil) &&
		slices.Equal(a.Periods, b.Periods) && maps.Equal(a.Reserved, b.Reserved)
}

func sameStart(a, b rg.Reservation) bool {
	if a.StartedAt == nil || b.StartedAt == nil {
		return a.StartedAt == b.StartedAt
	}
	return a.StartedAt.Equal(*b.StartedAt)
}

func validTransition(old, next rg.Reservation) bool {
	if !sameHold(old, next) || old.State != rg.Open {
		return false
	}
	if next.State == rg.Open {
		return old.StartedAt == nil && next.StartedAt != nil && next.StartedAt.Before(old.ValidUntil) && next.SettledAt == nil && len(next.Actual) == 0
	}
	if next.SettledAt == nil || !sameStart(old, next) {
		return false
	}
	switch next.State {
	case rg.Committed:
		return true
	case rg.Released:
		return old.StartedAt == nil && len(next.Actual) == 0 && next.SettledAt.Before(old.ValidUntil)
	case rg.Settled:
		return !next.SettledAt.Before(old.ValidUntil) && maps.Equal(next.Actual, old.Reserved)
	}
	return false
}

func (s store) Transition(ctx context.Context, before, after rg.Reservation, state rg.State) error {
	return s.db.writeGovernor(ctx, func(tx *sql.Tx) error {
		stored, found, err := reservationRow(ctx, tx, before.ID)
		if err != nil {
			return err
		}
		if !found {
			return rg.ErrNotFound
		}
		current, err := governorState(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkGovernor(current, state); err != nil {
			return err
		}
		if before.State != rg.Open || !sameHold(stored, before) || !sameStart(stored, before) || !validTransition(stored, after) {
			return rg.ErrConflict
		}
		if after.State != rg.Open {
			pending := make(map[string]rg.Counters)
			for _, key := range stored.Periods {
				c, err := countersRow(ctx, tx, key)
				if err != nil {
					return err
				}
				adjusted, err := c.Adjust(stored.Reserved, after.Actual)
				if err != nil {
					return err
				}
				if adjusted.Version == math.MaxInt64 {
					return rg.ErrInvalid
				}
				adjusted.Version++
				pending[key] = adjusted
			}
			if len(after.Actual) > 0 {
				at := after.SettledAt.UTC()
				day := at.Truncate(24 * time.Hour)
				entry, err := ledgerRow(ctx, tx, day)
				if err != nil {
					return err
				}
				if err := increment(entry.totals, after.Actual); err != nil {
					return err
				}
				bucket := rg.ResourceCost{}
				maps.Copy(bucket, entry.buckets[at.UnixMilli()])
				if err := increment(bucket, after.Actual); err != nil {
					return err
				}
				if entry.buckets == nil {
					entry.buckets = make(map[int64]rg.ResourceCost)
				}
				entry.buckets[at.UnixMilli()] = bucket
				if err := saveLedger(ctx, tx, day, entry); err != nil {
					return err
				}
			}
			for key, c := range pending {
				if err := saveCounters(ctx, tx, key, c); err != nil {
					return err
				}
			}
		}
		if err := saveReservation(ctx, tx, after); err != nil {
			return err
		}
		state.Version++
		return saveGovernor(ctx, tx, state)
	})
}

func (s store) ListExpired(ctx context.Context, now time.Time) ([]rg.Reservation, error) {
	var out []rg.Reservation
	err := s.db.writeGovernor(ctx, func(tx *sql.Tx) error {
		if _, err := exec(ctx, tx, "DELETE FROM resource_reservations WHERE reservation_id IN (SELECT reservation_id FROM resource_reservations WHERE expires_at IS NOT NULL AND expires_at <= ? ORDER BY expires_at, reservation_id LIMIT ?)", now.UnixMilli(), expiredBatch); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT "+reservationColumns+" FROM resource_reservations WHERE state = ? AND valid_until <= ? ORDER BY valid_until, reservation_id LIMIT ?", rg.Open, now.UnixMilli(), expiredBatch)
		if err != nil {
			return fmt.Errorf("list expired reservations: %w", err)
		}
		entries, err := collect(rows, scanReservation, func(r rg.Reservation) string { return r.ID })
		if err != nil {
			return err
		}
		for _, e := range entries {
			out = append(out, e.value)
		}
		if _, err := exec(ctx, tx, "DELETE FROM resource_usage_ledger WHERE (month, day) IN (SELECT month, day FROM resource_usage_ledger WHERE expires_at <= ? ORDER BY expires_at, month, day LIMIT ?)", now.UnixMilli(), expiredBatch); err != nil {
			return err
		}
		days, err := tx.QueryContext(ctx, "SELECT month, day FROM resource_usage_ledger WHERE compact_at <= ? AND buckets IS NOT NULL ORDER BY compact_at, month, day LIMIT ?", now.UnixMilli(), expiredBatch)
		if err != nil {
			return fmt.Errorf("list compactable ledger days: %w", err)
		}
		compacted, err := collect(days, func(row scanner) (ledgerDay, error) {
			var v ledgerDay
			err := row.Scan(&v.month, &v.day)
			return v, err
		}, func(v ledgerDay) string { return v.day })
		if err != nil {
			return err
		}
		for _, e := range compacted {
			if _, err := exec(ctx, tx, "UPDATE resource_usage_ledger SET buckets = NULL WHERE month = ? AND day = ?", e.value.month, e.value.day); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}
