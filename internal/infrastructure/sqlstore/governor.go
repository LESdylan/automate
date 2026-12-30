package sqlstore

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

func (d Dialect) scanGovernor(row scanner) (rg.State, error) {
	var v rg.State
	margin, changed, sampled := d.timeTarget(), d.timeTarget(), d.timeTarget()
	var actual, forecast, limits, opened, last, latest, recovery sql.NullString
	err := row.Scan(&v.Mode, &v.Reason, &margin, &v.Pause.Paused, &v.Pause.Manual, &v.Pause.Reason, &v.Pause.Actor,
		&changed, &v.Snapshot.Period, &sampled, &actual, &forecast, &limits, &opened, &last, &latest, &recovery, &v.Version)
	if err != nil {
		return rg.State{}, err
	}
	var dec decoder
	dec.json(actual, &v.Snapshot.Actual)
	dec.json(forecast, &v.Snapshot.Forecast)
	dec.json(limits, &v.Snapshot.Limits)
	dec.json(opened, &v.OpenedPeriods)
	dec.json(last, &v.LastActedAt)
	dec.json(latest, &v.LatestLedgerDay)
	dec.json(recovery, &v.LastRecovery)
	if dec.err != nil {
		return rg.State{}, dec.err
	}
	v.MarginSince, v.Pause.ChangedAt, v.Snapshot.SampledAt = margin.instant(), changed.instant(), sampled.instant()
	return v, nil
}

func (db *DB) governorState(ctx context.Context, s session, query string) (rg.State, error) {
	v, err := db.dialect.scanGovernor(s.QueryRowContext(ctx, query))
	if errors.Is(err, sql.ErrNoRows) {
		return rg.State{}, nil
	}
	return v, err
}

func (db *DB) saveGovernor(ctx context.Context, s session, v rg.State, cutoff time.Time) error {
	if !cutoff.IsZero() {
		at := db.dialect.TimeArg(cutoff)
		for _, query := range []string{db.stmts.purgeReservations, db.stmts.purgeLedger, db.stmts.compactLedger} {
			if _, err := db.exec(ctx, s, query, at, expiredBatch); err != nil {
				return fmt.Errorf("governor retention: %w", err)
			}
		}
	}
	if v.PrunePeriods(cutoff) {
		var raw sql.NullString
		if err := s.QueryRowContext(ctx, db.stmts.openPeriods).Scan(&raw); err != nil {
			return fmt.Errorf("read open periods: %w", err)
		}
		var dec decoder
		var held map[string]bool
		dec.json(raw, &held)
		if dec.err != nil {
			return dec.err
		}
		maps.Copy(v.OpenedPeriods, held)
	}
	var e encoder
	args := []any{string(v.Mode), v.Reason, db.dialect.TimeArg(v.MarginSince),
		v.Pause.Paused, v.Pause.Manual, v.Pause.Reason, v.Pause.Actor, db.dialect.TimeArg(v.Pause.ChangedAt),
		v.Snapshot.Period, db.dialect.TimeArg(v.Snapshot.SampledAt),
		e.json(v.Snapshot.Actual), e.json(v.Snapshot.Forecast), e.json(v.Snapshot.Limits), e.json(v.OpenedPeriods), e.json(v.LastActedAt), e.json(v.LatestLedgerDay), e.json(v.LastRecovery), v.Version}
	if e.err != nil {
		return e.err
	}
	return written(db.exec(ctx, s, db.stmts.saveGovernor, args...))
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
	return s.db.governorState(ctx, s.db.handle, s.db.stmts.selectGovernor)
}

func (s store) SaveState(ctx context.Context, desired rg.State) error {
	return s.db.writeGovernor(ctx, func(tx *sql.Tx) error {
		state := desired
		stored, err := s.db.governorState(ctx, tx, s.db.stmts.selectGovernorLock)
		if err != nil {
			return err
		}
		if err := checkGovernor(stored, state); err != nil {
			return err
		}
		cutoff := state.PreserveAccounting(stored)
		state.Version++
		return s.db.saveGovernor(ctx, tx, state, cutoff)
	})
}

func countersRow(ctx context.Context, s session, query, key string) (rg.Counters, error) {
	var c rg.Counters
	var claimed, used sql.NullString
	err := s.QueryRowContext(ctx, query, key).Scan(&claimed, &used, &c.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return rg.Counters{}, nil
	}
	if err != nil {
		return rg.Counters{}, fmt.Errorf("%w: %w", rg.ErrUnreliable, err)
	}
	var dec decoder
	dec.json(claimed, &c.Claimed)
	dec.json(used, &c.Used)
	if dec.err != nil {
		return rg.Counters{}, fmt.Errorf("%w: %w", rg.ErrUnreliable, dec.err)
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

func (db *DB) saveCounters(ctx context.Context, s session, key string, c rg.Counters) error {
	var e encoder
	args := []any{key, e.json(c.Claimed), e.json(c.Used), c.Version}
	if e.err != nil {
		return e.err
	}
	return written(db.exec(ctx, s, db.stmts.saveCounters, args...))
}

type ledgerEntry struct {
	totals  rg.ResourceCost
	buckets rg.HourlyUsage
}

func (d Dialect) decodeLedgerBuckets(buckets sql.NullString, stamps map[string]rg.ResourceCost, day time.Time, totals rg.ResourceCost) (rg.HourlyUsage, error) {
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
			if err := usage.Record(d.DecodeTimestamp(at), cost); err != nil {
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

func (db *DB) ledgerRow(ctx context.Context, s session, query string, day time.Time) (ledgerEntry, error) {
	var row ledgerEntry
	var totals, buckets sql.NullString
	err := s.QueryRowContext(ctx, query, day.Format("2006-01"), day.Format(time.DateOnly)).Scan(&totals, &buckets)
	if errors.Is(err, sql.ErrNoRows) {
		return ledgerEntry{totals: rg.ResourceCost{}}, nil
	}
	if err != nil {
		return ledgerEntry{}, fmt.Errorf("%w: %w", rg.ErrUnreliable, err)
	}
	var dec decoder
	dec.json(totals, &row.totals)
	stamps := map[string]rg.ResourceCost{}
	dec.json(buckets, &stamps)
	if dec.err != nil {
		return ledgerEntry{}, fmt.Errorf("%w: %w", rg.ErrUnreliable, dec.err)
	}
	if row.totals == nil {
		return ledgerEntry{}, fmt.Errorf("%w: missing totals for %s", rg.ErrUnreliable, day.Format(time.DateOnly))
	}
	if err := validCost(row.totals); err != nil {
		return ledgerEntry{}, err
	}
	row.buckets, err = db.dialect.decodeLedgerBuckets(buckets, stamps, day, row.totals)
	if err != nil {
		return ledgerEntry{}, err
	}
	return row, nil
}

func (db *DB) saveLedger(ctx context.Context, s session, day time.Time, row ledgerEntry) error {
	var e encoder
	stamps := map[string]rg.ResourceCost{}
	for _, bucket := range row.buckets {
		stamps[strconv.FormatInt(db.dialect.EncodeTimestamp(bucket.Last), 10)] = bucket.Cost
	}
	var buckets any
	if row.buckets != nil {
		buckets = e.json(stamps)
	}
	args := []any{day.Format("2006-01"), day.Format(time.DateOnly), e.json(row.totals), buckets,
		db.dialect.TimeArg(day.AddDate(0, 13, 0)), db.dialect.TimeArg(day.Add(rg.HourlyRetention))}
	if e.err != nil {
		return e.err
	}
	return written(db.exec(ctx, s, db.stmts.saveLedger, args...))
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
		c, err := countersRow(ctx, s.db.handle, s.db.stmts.selectCounters, key)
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
		row, err := s.db.ledgerRow(ctx, s.db.handle, s.db.stmts.selectLedger, day)
		if err != nil {
			return rg.Ledger{}, err
		}
		for _, bucket := range row.buckets {
			if err := l.AddBucket(bucket.Last, bucket.Cost); err != nil {
				return rg.Ledger{}, err
			}
		}
	}
	return l, nil
}

const reservationColumns = "reservation_id, periods, reserved, actual, state, emergency, valid_until, started_at, settled_at, start_blocked"

func (d Dialect) scanReservation(row scanner) (rg.Reservation, error) {
	var r rg.Reservation
	var periods, reserved, actual sql.NullString
	valid, started, settled := d.timeTarget(), d.timeTarget(), d.timeTarget()
	if err := row.Scan(&r.ID, &periods, &reserved, &actual, &r.State, &r.Emergency, &valid, &started, &settled, &r.StartBlocked); err != nil {
		return rg.Reservation{}, err
	}
	var dec decoder
	dec.json(periods, &r.Periods)
	dec.json(reserved, &r.Reserved)
	dec.json(actual, &r.Actual)
	if dec.err != nil {
		return rg.Reservation{}, dec.err
	}
	r.ValidUntil, r.StartedAt, r.SettledAt = valid.instant(), started.instantPtr(), settled.instantPtr()
	return r, nil
}

func (db *DB) reservationRow(ctx context.Context, s session, query, id string) (rg.Reservation, bool, error) {
	r, err := db.dialect.scanReservation(s.QueryRowContext(ctx, query, id))
	if errors.Is(err, sql.ErrNoRows) {
		return rg.Reservation{}, false, nil
	}
	return r, err == nil, err
}

func (db *DB) saveReservation(ctx context.Context, s session, r rg.Reservation) error {
	var e encoder
	var expires any
	if r.SettledAt != nil {
		expires = db.dialect.TimeArg(r.SettledAt.Add(7 * 24 * time.Hour))
	}
	args := []any{r.ID, e.json(r.Periods), e.json(r.Reserved), e.json(r.Actual), r.State, r.Emergency,
		db.dialect.TimeArg(r.ValidUntil), db.dialect.timePtrArg(r.StartedAt), db.dialect.timePtrArg(r.SettledAt), r.StartBlocked, expires}
	if e.err != nil {
		return e.err
	}
	return written(db.exec(ctx, s, db.stmts.saveReservation, args...))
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
	r, found, err := s.db.reservationRow(ctx, s.db.handle, s.db.stmts.selectReservation, id)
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

func (db *DB) claimCreatePeriod(ctx context.Context, tx *sql.Tx, r rg.Reservation, claim rg.Claim, current rg.State) (rg.Counters, error) {
	c, err := countersRow(ctx, tx, db.stmts.selectCountersLock, claim.Period)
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

func (db *DB) prepareCreateClaims(ctx context.Context, tx *sql.Tx, r rg.Reservation, claims []rg.Claim, current rg.State) (map[string]rg.Counters, error) {
	pending := make(map[string]rg.Counters)
	for _, claim := range claims {
		key := claim.Period
		if _, duplicate := pending[key]; duplicate || !slices.Contains(r.Periods, key) {
			return nil, rg.ErrInvalid
		}
		c, err := db.claimCreatePeriod(ctx, tx, r, claim, current)
		if err != nil {
			return nil, err
		}
		pending[key] = c
	}
	return pending, nil
}

func (db *DB) createReservationTx(ctx context.Context, tx *sql.Tx, r rg.Reservation, claims []rg.Claim, state rg.State) (rg.Reservation, error) {
	stored, found, err := db.reservationRow(ctx, tx, db.stmts.selectReservationLock, r.ID)
	if err != nil {
		return rg.Reservation{}, err
	}
	if found {
		return stored, nil
	}
	current, err := db.governorState(ctx, tx, db.stmts.selectGovernorLock)
	if err != nil {
		return rg.Reservation{}, err
	}
	if err := checkGovernor(current, state); err != nil {
		return rg.Reservation{}, err
	}
	if !validNewReservation(r, claims) {
		return rg.Reservation{}, rg.ErrInvalid
	}
	pending, err := db.prepareCreateClaims(ctx, tx, r, claims, current)
	if err != nil {
		return rg.Reservation{}, err
	}
	for _, key := range slices.Sorted(maps.Keys(pending)) {
		if err := db.saveCounters(ctx, tx, key, pending[key]); err != nil {
			return rg.Reservation{}, err
		}
	}
	if err := db.saveReservation(ctx, tx, r); err != nil {
		return rg.Reservation{}, err
	}
	cutoff := state.PreserveAccounting(current, r.Periods...)
	state.Version++
	if err := db.saveGovernor(ctx, tx, state, cutoff); err != nil {
		return rg.Reservation{}, err
	}
	return cloneReservation(r), nil
}

func (s store) Create(ctx context.Context, r rg.Reservation, claims []rg.Claim, state rg.State) (rg.Reservation, error) {
	var out rg.Reservation
	err := s.db.writeGovernor(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = s.db.createReservationTx(ctx, tx, r, claims, state)
		return err
	})
	return out, err
}

func (db *DB) recordTransitionLedger(ctx context.Context, tx *sql.Tx, change rg.Reservation, state *rg.State) error {
	if change.Actual.IsZero() {
		return nil
	}
	at := change.SettledAt.UTC()
	day := at.Truncate(24 * time.Hour)
	state.RecordLedgerDay(day)
	row, err := db.ledgerRow(ctx, tx, db.stmts.selectLedgerLock, day)
	if err != nil {
		return err
	}
	if err := increment(row.totals, change.Actual); err != nil {
		return err
	}
	if row.buckets == nil {
		row.buckets = rg.HourlyUsage{}
	}
	if err := row.buckets.Record(at, change.Actual); err != nil {
		return err
	}
	return db.saveLedger(ctx, tx, day, row)
}

func (db *DB) closeTransitionReservation(ctx context.Context, tx *sql.Tx, stored, after rg.Reservation, state *rg.State) error {
	change := stored.AccountingChange(after, state.LastActedAt)
	pending := make(map[string]rg.Counters)
	for _, key := range stored.Periods {
		c, err := countersRow(ctx, tx, db.stmts.selectCountersLock, key)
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
	if err := db.recordTransitionLedger(ctx, tx, change, state); err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(pending)) {
		if err := db.saveCounters(ctx, tx, key, pending[key]); err != nil {
			return err
		}
	}
	return nil
}

func (db *DB) transitionReservationTx(ctx context.Context, tx *sql.Tx, before, after rg.Reservation, state rg.State) error {
	stored, found, err := db.reservationRow(ctx, tx, db.stmts.selectReservationLock, before.ID)
	if err != nil {
		return err
	}
	if !found {
		return rg.ErrNotFound
	}
	current, err := db.governorState(ctx, tx, db.stmts.selectGovernorLock)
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
		if err := db.closeTransitionReservation(ctx, tx, stored, after, &state); err != nil {
			return err
		}
	}
	if err := db.saveReservation(ctx, tx, after); err != nil {
		return err
	}
	state.Version++
	return db.saveGovernor(ctx, tx, state, cutoff)
}

func (s store) Transition(ctx context.Context, before, after rg.Reservation, state rg.State) error {
	return s.db.writeGovernor(ctx, func(tx *sql.Tx) error {
		return s.db.transitionReservationTx(ctx, tx, before, after, state)
	})
}

func (s store) ListExpired(ctx context.Context, now time.Time) ([]rg.Reservation, error) {
	rows, err := s.db.handle.QueryContext(ctx, s.db.stmts.listExpiredReservations, rg.Open, s.db.dialect.TimeArg(now), expiredBatch)
	if err != nil {
		return nil, fmt.Errorf("list expired reservations: %w", err)
	}
	entries, err := collect(rows, s.db.dialect.scanReservation, func(r rg.Reservation) string { return r.ID })
	if err != nil {
		return nil, err
	}
	out := make([]rg.Reservation, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.value)
	}
	return out, nil
}
