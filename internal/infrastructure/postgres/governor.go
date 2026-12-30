package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

const expiredBatch = 1000

const governorColumns = "mode, reason, margin_since, pause_paused, pause_manual, pause_reason, pause_actor, pause_changed_at, snapshot_period, snapshot_sampled_at, snapshot_actual, snapshot_forecast, snapshot_limits, opened_periods, last_acted_at, latest_ledger_day, last_recovery, version"

const saveGovernorSQL = "INSERT INTO governor_state (state_key, " + governorColumns + ") VALUES ('GOVERNOR', $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18) ON CONFLICT (state_key) DO UPDATE SET mode = excluded.mode, reason = excluded.reason, margin_since = excluded.margin_since, pause_paused = excluded.pause_paused, pause_manual = excluded.pause_manual, pause_reason = excluded.pause_reason, pause_actor = excluded.pause_actor, pause_changed_at = excluded.pause_changed_at, snapshot_period = excluded.snapshot_period, snapshot_sampled_at = excluded.snapshot_sampled_at, snapshot_actual = excluded.snapshot_actual, snapshot_forecast = excluded.snapshot_forecast, snapshot_limits = excluded.snapshot_limits, opened_periods = excluded.opened_periods, last_acted_at = excluded.last_acted_at, latest_ledger_day = excluded.latest_ledger_day, last_recovery = excluded.last_recovery, version = excluded.version WHERE governor_state.version = excluded.version - 1"

func governorState(ctx context.Context, s session, lock bool) (rg.State, error) {
	var v rg.State
	var margin, changed, sampled sql.NullTime
	var actual, forecast, limits, opened, last, latest, recovery sql.NullString
	err := s.QueryRowContext(ctx, forUpdate(sqlSelect+governorColumns+" FROM governor_state WHERE state_key = 'GOVERNOR'", lock)).
		Scan(&v.Mode, &v.Reason, &margin, &v.Pause.Paused, &v.Pause.Manual, &v.Pause.Reason, &v.Pause.Actor,
			&changed, &v.Snapshot.Period, &sampled, &actual, &forecast, &limits, &opened, &last, &latest, &recovery, &v.Version)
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
	d.json(opened, &v.OpenedPeriods)
	d.json(last, &v.LastActedAt)
	d.json(latest, &v.LatestLedgerDay)
	d.json(recovery, &v.LastRecovery)
	if d.err != nil {
		return rg.State{}, d.err
	}
	v.MarginSince, v.Pause.ChangedAt, v.Snapshot.SampledAt = utc(margin), utc(changed), utc(sampled)
	return v, nil
}

const purgeReservationsSQL = "DELETE FROM resource_reservations WHERE reservation_id IN (SELECT reservation_id FROM resource_reservations WHERE expires_at IS NOT NULL AND expires_at <= $1 ORDER BY expires_at, reservation_id LIMIT $2)"

const purgeLedgerSQL = "DELETE FROM resource_usage_ledger WHERE (month, day) IN (SELECT month, day FROM resource_usage_ledger WHERE expires_at <= $1 ORDER BY expires_at, month, day LIMIT $2)"

const compactLedgerSQL = "UPDATE resource_usage_ledger SET buckets = NULL WHERE (month, day) IN (SELECT month, day FROM resource_usage_ledger WHERE buckets IS NOT NULL AND compact_at <= $1 ORDER BY compact_at, month, day LIMIT $2)"

func saveGovernor(ctx context.Context, s session, v rg.State, cutoff time.Time) error {
	if !cutoff.IsZero() {
		for _, query := range []string{purgeReservationsSQL, purgeLedgerSQL, compactLedgerSQL} {
			if _, err := exec(ctx, s, query, instant(cutoff), expiredBatch); err != nil {
				return fmt.Errorf("governor retention: %w", err)
			}
		}
	}
	if v.PrunePeriods(cutoff) {
		var raw sql.NullString
		if err := s.QueryRowContext(ctx, "SELECT json_object_agg(period, true)::text FROM resource_reservations CROSS JOIN LATERAL json_array_elements_text(periods::json) AS p(period) WHERE state = 'OPEN'").Scan(&raw); err != nil {
			return fmt.Errorf("read open periods: %w", err)
		}
		var d decoder
		var held map[string]bool
		d.json(raw, &held)
		if d.err != nil {
			return d.err
		}
		maps.Copy(v.OpenedPeriods, held)
	}
	var e encoder
	args := []any{string(v.Mode), v.Reason, instant(v.MarginSince),
		v.Pause.Paused, v.Pause.Manual, v.Pause.Reason, v.Pause.Actor, instant(v.Pause.ChangedAt),
		v.Snapshot.Period, instant(v.Snapshot.SampledAt),
		e.json(v.Snapshot.Actual), e.json(v.Snapshot.Forecast), e.json(v.Snapshot.Limits), e.json(v.OpenedPeriods), e.json(v.LastActedAt), e.json(v.LatestLedgerDay), e.json(v.LastRecovery), v.Version}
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

func validCost(c rg.ResourceCost) error {
	for name, n := range c {
		if strings.TrimSpace(name) == "" || n < 0 {
			return fmt.Errorf("%w: counter for %q", rg.ErrUnreliable, name)
		}
	}
	return nil
}

func (s store) LoadState(ctx context.Context) (rg.State, error) {
	if err := ctx.Err(); err != nil {
		return rg.State{}, err
	}
	return governorState(ctx, s.db.handle, false)
}

func (s store) SaveState(ctx context.Context, desired rg.State) error {
	return s.db.writeGovernor(ctx, func(tx *sql.Tx) error {
		state := desired
		stored, err := governorState(ctx, tx, true)
		if err != nil {
			return err
		}
		if err := checkGovernor(stored, state); err != nil {
			return err
		}
		cutoff := state.PreserveAccounting(stored)
		state.Version++
		return saveGovernor(ctx, tx, state, cutoff)
	})
}

const saveCountersSQL = "INSERT INTO resource_quotas (period_key, claimed, used, version) VALUES ($1, $2, $3, $4) ON CONFLICT (period_key) DO UPDATE SET claimed = excluded.claimed, used = excluded.used, version = excluded.version WHERE resource_quotas.version = excluded.version - 1"

func countersRow(ctx context.Context, s session, key string, lock bool) (rg.Counters, error) {
	var c rg.Counters
	var claimed, used sql.NullString
	err := s.QueryRowContext(ctx, forUpdate("SELECT claimed, used, version FROM resource_quotas WHERE period_key = $1", lock), key).
		Scan(&claimed, &used, &c.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return rg.Counters{}, nil
	}
	if err != nil {
		return rg.Counters{}, fmt.Errorf("%w: %w", rg.ErrUnreliable, err)
	}
	var d decoder
	d.json(claimed, &c.Claimed)
	d.json(used, &c.Used)
	if d.err != nil {
		return rg.Counters{}, fmt.Errorf("%w: %w", rg.ErrUnreliable, d.err)
	}
	if c.Version <= 0 || c.Claimed == nil {
		return rg.Counters{}, fmt.Errorf("%w: counters for %s", rg.ErrUnreliable, key)
	}
	if err := validCost(c.Claimed); err != nil {
		return rg.Counters{}, err
	}
	if err := validCost(c.Used); err != nil {
		return rg.Counters{}, err
	}
	for name, n := range c.Used {
		if n > c.Claimed[name] {
			return rg.Counters{}, fmt.Errorf("%w: usage above claim for %s", rg.ErrUnreliable, name)
		}
	}
	return c, nil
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
	buckets rg.HourlyUsage
}

func decodeLedgerBuckets(buckets sql.NullString, stamps map[string]rg.ResourceCost, day time.Time, totals rg.ResourceCost) (rg.HourlyUsage, error) {
	if buckets.Valid {
		usage := rg.HourlyUsage{}
		for key, cost := range stamps {
			at, err := strconv.ParseInt(key, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("%w: ledger bucket %s", rg.ErrUnreliable, key)
			}
			if err := validCost(cost); err != nil {
				return nil, err
			}
			if err := usage.Record(time.UnixMicro(at), cost); err != nil {
				return nil, fmt.Errorf("%w: %w", rg.ErrUnreliable, err)
			}
		}
		return usage, nil
	}
	if len(totals) > 0 {
		usage := rg.HourlyUsage{}
		if err := usage.Record(day.Add(24*time.Hour-time.Nanosecond), totals); err != nil {
			return nil, fmt.Errorf("%w: compacted day: %w", rg.ErrUnreliable, err)
		}
		return usage, nil
	}
	return nil, nil
}

func ledgerRow(ctx context.Context, s session, day time.Time, lock bool) (ledgerEntry, error) {
	var entry ledgerEntry
	var totals, buckets sql.NullString
	err := s.QueryRowContext(ctx,
		forUpdate("SELECT totals, buckets FROM resource_usage_ledger WHERE month = $1 AND day = $2", lock),
		day.Format("2006-01"), day.Format(time.DateOnly)).Scan(&totals, &buckets)
	if errors.Is(err, sql.ErrNoRows) {
		return ledgerEntry{totals: rg.ResourceCost{}}, nil
	}
	if err != nil {
		return ledgerEntry{}, fmt.Errorf("%w: %w", rg.ErrUnreliable, err)
	}
	var d decoder
	d.json(totals, &entry.totals)
	stamps := map[string]rg.ResourceCost{}
	d.json(buckets, &stamps)
	if d.err != nil {
		return ledgerEntry{}, fmt.Errorf("%w: %w", rg.ErrUnreliable, d.err)
	}
	if entry.totals == nil {
		return ledgerEntry{}, fmt.Errorf("%w: missing totals for %s", rg.ErrUnreliable, day.Format(time.DateOnly))
	}
	if err := validCost(entry.totals); err != nil {
		return ledgerEntry{}, err
	}
	entry.buckets, err = decodeLedgerBuckets(buckets, stamps, day, entry.totals)
	if err != nil {
		return ledgerEntry{}, err
	}
	return entry, nil
}

func saveLedger(ctx context.Context, s session, day time.Time, entry ledgerEntry) error {
	var e encoder
	stamps := map[string]rg.ResourceCost{}
	for _, bucket := range entry.buckets {
		stamps[strconv.FormatInt(bucket.Last.UnixMicro(), 10)] = bucket.Cost
	}
	var buckets any
	if entry.buckets != nil {
		buckets = e.json(stamps)
	}
	args := []any{day.Format("2006-01"), day.Format(time.DateOnly), e.json(entry.totals), buckets,
		instant(day.AddDate(0, 13, 0)), instant(day.Add(rg.HourlyRetention))}
	if e.err != nil {
		return e.err
	}
	return written(exec(ctx, s, "INSERT INTO resource_usage_ledger (month, day, totals, buckets, expires_at, compact_at) VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (month, day) DO UPDATE SET totals = excluded.totals, buckets = excluded.buckets, expires_at = excluded.expires_at, compact_at = excluded.compact_at", args...))
}

func (s store) LoadCounters(ctx context.Context, periods []string, now, start time.Time) (rg.Ledger, error) {
	l, err := rg.NewLedger(now, start)
	if err != nil {
		return rg.Ledger{}, err
	}
	state, err := s.LoadState(ctx)
	if err != nil {
		return rg.Ledger{}, fmt.Errorf("%w: %w", rg.ErrUnreliable, err)
	}
	for _, key := range periods {
		c, err := countersRow(ctx, s.db.handle, key, false)
		if err != nil {
			return rg.Ledger{}, err
		}
		if err := state.CheckCounter(key, c); err != nil {
			return rg.Ledger{}, err
		}
		l.Periods[key] = c
	}
	through := state.LedgerThrough(now)
	for day := l.FirstDay(); !day.After(through); day = day.Add(24 * time.Hour) {
		entry, err := ledgerRow(ctx, s.db.handle, day, false)
		if err != nil {
			return rg.Ledger{}, err
		}
		for _, bucket := range entry.buckets {
			if err := l.AddBucket(bucket.Last, bucket.Cost); err != nil {
				return rg.Ledger{}, err
			}
		}
	}
	return l, nil
}

const reservationColumns = "reservation_id, periods, reserved, actual, state, emergency, valid_until, started_at, settled_at, start_blocked"

const saveReservationSQL = "INSERT INTO resource_reservations (" + reservationColumns + ", expires_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) ON CONFLICT (reservation_id) DO UPDATE SET periods = excluded.periods, reserved = excluded.reserved, actual = excluded.actual, state = excluded.state, emergency = excluded.emergency, valid_until = excluded.valid_until, started_at = excluded.started_at, settled_at = excluded.settled_at, start_blocked = excluded.start_blocked, expires_at = excluded.expires_at"

func scanReservation(row scanner) (rg.Reservation, error) {
	var r rg.Reservation
	var periods, reserved, actual sql.NullString
	var valid, started, settled sql.NullTime
	if err := row.Scan(&r.ID, &periods, &reserved, &actual, &r.State, &r.Emergency, &valid, &started, &settled, &r.StartBlocked); err != nil {
		return rg.Reservation{}, err
	}
	var d decoder
	d.json(periods, &r.Periods)
	d.json(reserved, &r.Reserved)
	d.json(actual, &r.Actual)
	if d.err != nil {
		return rg.Reservation{}, d.err
	}
	r.ValidUntil, r.StartedAt, r.SettledAt = utc(valid), utcPtr(started), utcPtr(settled)
	return r, nil
}

func reservationRow(ctx context.Context, s session, id string, lock bool) (rg.Reservation, bool, error) {
	r, err := scanReservation(s.QueryRowContext(ctx,
		forUpdate(sqlSelect+reservationColumns+" FROM resource_reservations WHERE reservation_id = $1", lock), id))
	if errors.Is(err, sql.ErrNoRows) {
		return rg.Reservation{}, false, nil
	}
	return r, err == nil, err
}

func saveReservation(ctx context.Context, s session, r rg.Reservation) error {
	var e encoder
	var expires any
	if r.SettledAt != nil {
		expires = instant(r.SettledAt.Add(7 * 24 * time.Hour))
	}
	args := []any{r.ID, e.json(r.Periods), e.json(r.Reserved), e.json(r.Actual), r.State, r.Emergency,
		instant(r.ValidUntil), instantPtr(r.StartedAt), instantPtr(r.SettledAt), r.StartBlocked, expires}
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
	r, found, err := reservationRow(ctx, s.db.handle, id, false)
	if err != nil {
		return rg.Reservation{}, err
	}
	if !found {
		return rg.Reservation{}, rg.ErrNotFound
	}
	return r, nil
}

func validNewReservation(r rg.Reservation, claims []rg.Claim) bool {
	return r.ID != "" && r.State == rg.Open && !r.StartBlocked && r.StartedAt == nil && r.SettledAt == nil && len(r.Actual) == 0 &&
		len(r.Reserved) > 0 && !r.ValidUntil.IsZero() && len(claims) == len(r.Periods) && len(claims) > 0
}

func claimCreatePeriod(ctx context.Context, tx *sql.Tx, r rg.Reservation, claim rg.Claim, current rg.State) (rg.Counters, error) {
	c, err := countersRow(ctx, tx, claim.Period, true)
	if err != nil {
		return rg.Counters{}, err
	}
	if err := current.CheckCounter(claim.Period, c); err != nil {
		return rg.Counters{}, err
	}
	if c.Version != claim.Version {
		return rg.Counters{}, rg.ErrConflict
	}
	if c.Version == math.MaxInt64 {
		return rg.Counters{}, rg.ErrInvalid
	}
	for name, maximum := range claim.MaxClaimed {
		if c.Claimed[name] > maximum {
			return rg.Counters{}, &rg.QuotaError{Resource: name}
		}
	}
	next := rg.ResourceCost{}
	maps.Copy(next, c.Claimed)
	if err := increment(next, r.Reserved); err != nil {
		return rg.Counters{}, err
	}
	c.Claimed, c.Version = next, c.Version+1
	return c, nil
}

func prepareCreateClaims(ctx context.Context, tx *sql.Tx, r rg.Reservation, claims []rg.Claim, current rg.State) (map[string]rg.Counters, error) {
	pending := make(map[string]rg.Counters)
	for _, claim := range claims {
		key := claim.Period
		if _, duplicate := pending[key]; duplicate || !slices.Contains(r.Periods, key) {
			return nil, rg.ErrInvalid
		}
		c, err := claimCreatePeriod(ctx, tx, r, claim, current)
		if err != nil {
			return nil, err
		}
		pending[key] = c
	}
	return pending, nil
}

func createReservationTx(ctx context.Context, tx *sql.Tx, r rg.Reservation, claims []rg.Claim, state rg.State) (rg.Reservation, error) {
	stored, found, err := reservationRow(ctx, tx, r.ID, true)
	if err != nil {
		return rg.Reservation{}, err
	}
	if found {
		return stored, nil
	}
	current, err := governorState(ctx, tx, true)
	if err != nil {
		return rg.Reservation{}, err
	}
	if err := checkGovernor(current, state); err != nil {
		return rg.Reservation{}, err
	}
	if !validNewReservation(r, claims) {
		return rg.Reservation{}, rg.ErrInvalid
	}
	pending, err := prepareCreateClaims(ctx, tx, r, claims, current)
	if err != nil {
		return rg.Reservation{}, err
	}
	for _, key := range slices.Sorted(maps.Keys(pending)) {
		if err := saveCounters(ctx, tx, key, pending[key]); err != nil {
			return rg.Reservation{}, err
		}
	}
	if err := saveReservation(ctx, tx, r); err != nil {
		return rg.Reservation{}, err
	}
	cutoff := state.PreserveAccounting(current, r.Periods...)
	state.Version++
	if err := saveGovernor(ctx, tx, state, cutoff); err != nil {
		return rg.Reservation{}, err
	}
	return cloneReservation(r), nil
}

func (s store) Create(ctx context.Context, r rg.Reservation, claims []rg.Claim, state rg.State) (rg.Reservation, error) {
	var out rg.Reservation
	err := s.db.writeGovernor(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = createReservationTx(ctx, tx, r, claims, state)
		return err
	})
	return out, err
}

func recordTransitionLedger(ctx context.Context, tx *sql.Tx, change rg.Reservation, state *rg.State) error {
	if change.Actual.IsZero() {
		return nil
	}
	at := change.SettledAt.UTC()
	day := at.Truncate(24 * time.Hour)
	state.RecordLedgerDay(day)
	entry, err := ledgerRow(ctx, tx, day, true)
	if err != nil {
		return err
	}
	if err := increment(entry.totals, change.Actual); err != nil {
		return err
	}
	if entry.buckets == nil {
		entry.buckets = rg.HourlyUsage{}
	}
	if err := entry.buckets.Record(at, change.Actual); err != nil {
		return err
	}
	return saveLedger(ctx, tx, day, entry)
}

func closeTransitionReservation(ctx context.Context, tx *sql.Tx, stored, after rg.Reservation, state *rg.State) error {
	change := stored.AccountingChange(after, state.LastActedAt)
	pending := make(map[string]rg.Counters)
	for _, key := range stored.Periods {
		c, err := countersRow(ctx, tx, key, true)
		if err != nil {
			return err
		}
		adjusted, err := c.Adjust(change.Reserved, change.Actual)
		if err != nil {
			return err
		}
		if adjusted.Version == math.MaxInt64 {
			return rg.ErrInvalid
		}
		adjusted.Version++
		pending[key] = adjusted
	}
	if err := recordTransitionLedger(ctx, tx, change, state); err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(pending)) {
		if err := saveCounters(ctx, tx, key, pending[key]); err != nil {
			return err
		}
	}
	return nil
}

func transitionReservationTx(ctx context.Context, tx *sql.Tx, before, after rg.Reservation, state rg.State) error {
	stored, found, err := reservationRow(ctx, tx, before.ID, true)
	if err != nil {
		return err
	}
	if !found {
		return rg.ErrNotFound
	}
	current, err := governorState(ctx, tx, true)
	if err != nil {
		return err
	}
	if err := checkGovernor(current, state); err != nil {
		return err
	}
	cutoff := state.PreserveAccounting(current)
	if !stored.AllowsTransition(before, after) {
		return rg.ErrConflict
	}
	if after.State != rg.Open {
		if err := closeTransitionReservation(ctx, tx, stored, after, &state); err != nil {
			return err
		}
	}
	if err := saveReservation(ctx, tx, after); err != nil {
		return err
	}
	state.Version++
	return saveGovernor(ctx, tx, state, cutoff)
}

func (s store) Transition(ctx context.Context, before, after rg.Reservation, state rg.State) error {
	return s.db.writeGovernor(ctx, func(tx *sql.Tx) error {
		return transitionReservationTx(ctx, tx, before, after, state)
	})
}

func (s store) ListExpired(ctx context.Context, now time.Time) ([]rg.Reservation, error) {
	rows, err := s.db.handle.QueryContext(ctx,
		sqlSelect+reservationColumns+" FROM resource_reservations WHERE state = $1 AND valid_until <= $2 ORDER BY valid_until, reservation_id LIMIT $3",
		rg.Open, instant(now), expiredBatch)
	if err != nil {
		return nil, fmt.Errorf("list expired reservations: %w", err)
	}
	entries, err := collect(rows, scanReservation, func(r rg.Reservation) string { return r.ID })
	if err != nil {
		return nil, err
	}
	out := make([]rg.Reservation, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.value)
	}
	return out, nil
}
