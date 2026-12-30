package dynamodb

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const openReservationPK = "RSV#OPEN"

func governorKey() key { return key{"SYS", "GOVERNOR"} }

func (s *Store) LoadState(ctx context.Context) (rg.State, error) {
	row, err := s.get(ctx, governorKey())
	if err != nil || len(row) == 0 {
		return rg.State{}, err
	}
	if stringAttr(row, "PK") != governorKey().pk || stringAttr(row, "SK") != governorKey().sk {
		return rg.State{}, rg.ErrUnreliable
	}
	var state rg.State
	if err := decode(row, &state); err != nil {
		return rg.State{}, fmt.Errorf("%w: %w", rg.ErrUnreliable, err)
	}
	if state.OpenedPeriods == nil {
		return rg.State{}, rg.ErrUnreliable
	}
	if state.LatestLedgerDay.IsZero() {
		state.RecordLedgerDay(state.LastActedAt)
	}
	return state, nil
}

func (s *Store) prunePeriods(ctx context.Context, state *rg.State, cutoff time.Time, closing string) error {
	if !state.PrunePeriods(cutoff) {
		return nil
	}
	cursor := ""
	for {
		page, err := list[rg.Reservation](ctx, s, query{pk: openReservationPK}, 1000, cursor)
		if err != nil {
			return fmt.Errorf("%w: read open periods: %w", rg.ErrUnreliable, err)
		}
		for _, r := range page.Items {
			if r.ID != closing {
				for _, period := range r.Periods {
					state.OpenedPeriods[period] = true
				}
			}
		}
		cursor = page.Cursor
		if cursor == "" {
			return nil
		}
	}
}

func (s *Store) prepareState(ctx context.Context, state *rg.State) (time.Time, error) {
	if state.Version == math.MaxInt64 {
		return time.Time{}, rg.ErrInvalid
	}
	current, err := s.LoadState(ctx)
	if err != nil {
		return time.Time{}, err
	}
	if current.Version != state.Version {
		return time.Time{}, rg.ErrConflict
	}
	return state.PreserveAccounting(current), nil
}

func (s *Store) SaveState(ctx context.Context, v rg.State) error {
	cutoff, err := s.prepareState(ctx, &v)
	if err != nil {
		return err
	}
	if err := s.prunePeriods(ctx, &v, cutoff, ""); err != nil {
		return err
	}
	b := s.batch()
	b.put(governorKey(), &v, v.Version)
	return governorError(s.transact(ctx, b))
}

func costMap(c rg.ResourceCost) types.AttributeValue {
	attrs := make(item, len(c))
	for name, n := range c {
		attrs[name] = num(n)
	}
	return &types.AttributeValueMemberM{Value: attrs}
}

func readCost(a types.AttributeValue) (rg.ResourceCost, error) {
	m, ok := a.(*types.AttributeValueMemberM)
	if !ok {
		return nil, rg.ErrUnreliable
	}
	c := make(rg.ResourceCost, len(m.Value))
	for name, attr := range m.Value {
		n, err := integer(attr)
		if err != nil || n < 0 || strings.TrimSpace(name) == "" {
			return nil, rg.ErrUnreliable
		}
		c[name] = n
	}
	return c, nil
}

func (s *Store) counters(ctx context.Context, period string) (rg.Counters, error) {
	row, err := s.get(ctx, key{"QUOTA", period})
	if err != nil {
		return rg.Counters{}, fmt.Errorf("%w: %w", rg.ErrUnreliable, err)
	}
	if len(row) == 0 {
		return rg.Counters{}, nil
	}
	version, err := integer(row["v"])
	if err != nil || version <= 0 {
		return rg.Counters{}, rg.ErrUnreliable
	}
	claimed, err := readCost(row["claimed"])
	if err != nil || len(claimed) == 0 {
		return rg.Counters{}, rg.ErrUnreliable
	}
	used, err := readCost(row["used"])
	if err != nil {
		return rg.Counters{}, err
	}
	for name, n := range used {
		if limit, ok := claimed[name]; !ok || n > limit {
			return rg.Counters{}, rg.ErrUnreliable
		}
	}
	return rg.Counters{Version: version, Claimed: claimed, Used: used}, nil
}

func increment(dst, amount rg.ResourceCost) error {
	for name, n := range amount {
		if strings.TrimSpace(name) == "" || n < 0 || dst[name] > math.MaxInt64-n {
			return rg.ErrInvalid
		}
		dst[name] += n
	}
	return nil
}

func (b *batch) saveCounters(period string, c rg.Counters, bounds rg.ResourceCost) error {
	if c.Version == math.MaxInt64 {
		return rg.ErrInvalid
	}
	row := key{"QUOTA", period}.item()
	row["v"], row["claimed"], row["used"] = num(c.Version+1), costMap(c.Claimed), costMap(c.Used)
	p := b.putItem(row, c.Version)
	if c.Version > 0 && len(bounds) > 0 {
		p.ExpressionAttributeNames["#c"] = "claimed"
		for i, name := range slices.Sorted(maps.Keys(bounds)) {
			attr, limit := fmt.Sprintf("#r%d", i), fmt.Sprintf(":max%d", i)
			p.ExpressionAttributeNames[attr] = name
			p.ExpressionAttributeValues[limit] = num(bounds[name])
			*p.ConditionExpression += fmt.Sprintf(" AND (attribute_not_exists(#c.%[1]s) OR #c.%[1]s <= %[2]s)", attr, limit)
		}
	}
	return nil
}

type ledgerDay struct {
	totals  rg.ResourceCost
	buckets rg.HourlyUsage
	legacy  map[time.Time]rg.ResourceCost
	hours   map[int64]rg.ResourceCost
	version int64
}

func decodeLedgerBuckets(d *ledgerDay, at time.Time) error {
	d.buckets = rg.HourlyUsage{}
	day := at.UTC().Truncate(24 * time.Hour)
	for offset, cost := range d.hours {
		if offset < 0 || offset >= int64(24*time.Hour) || cost == nil || d.buckets.Record(day.Add(time.Duration(offset)), cost) != nil {
			return rg.ErrUnreliable
		}
	}
	for stamp, cost := range d.legacy {
		if ledgerKey(stamp) != ledgerKey(at) || cost == nil || d.buckets.Record(stamp, cost) != nil {
			return rg.ErrUnreliable
		}
	}
	sum := rg.ResourceCost{}
	for _, bucket := range d.buckets {
		if increment(sum, bucket.Cost) != nil {
			return rg.ErrUnreliable
		}
	}
	if !maps.Equal(sum, d.totals) {
		return rg.ErrUnreliable
	}
	return nil
}

func (s *Store) day(ctx context.Context, at time.Time) (ledgerDay, error) {
	d, err := optional[ledgerDay](ctx, s, ledgerKey(at))
	if err != nil {
		return ledgerDay{}, fmt.Errorf("%w: %w", rg.ErrUnreliable, err)
	}
	if d.version == 0 {
		return ledgerDay{totals: rg.ResourceCost{}, buckets: rg.HourlyUsage{}}, nil
	}
	if d.totals == nil || (d.hours == nil) == (d.legacy == nil) {
		return ledgerDay{}, rg.ErrUnreliable
	}
	if err := decodeLedgerBuckets(&d, at); err != nil {
		return ledgerDay{}, err
	}
	return d, nil
}

func (s *Store) LoadCounters(ctx context.Context, periods []string, now, start time.Time) (rg.Ledger, error) {
	l, err := rg.NewLedger(now, start)
	if err != nil {
		return rg.Ledger{}, err
	}
	state, err := s.LoadState(ctx)
	if err != nil {
		return rg.Ledger{}, fmt.Errorf("%w: %w", rg.ErrUnreliable, err)
	}
	for _, key := range periods {
		c, err := s.counters(ctx, key)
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
		entry, err := s.day(ctx, day)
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

func (s *Store) recordUsage(ctx context.Context, b *batch, after rg.Reservation) error {
	if after.Actual.IsZero() {
		return nil
	}
	at := after.SettledAt.UTC()
	d, err := s.day(ctx, at)
	if err != nil {
		return err
	}
	if err := increment(d.totals, after.Actual); err != nil {
		return err
	}
	if err := d.buckets.Record(at, after.Actual); err != nil {
		return err
	}
	d.legacy = nil
	d.hours = make(map[int64]rg.ResourceCost, len(d.buckets))
	for _, bucket := range d.buckets {
		d.hours[int64(bucket.Last.Sub(at.Truncate(24*time.Hour)))] = bucket.Cost
	}
	if d.version == math.MaxInt64 {
		return rg.ErrInvalid
	}
	row, err := encode(ledgerKey(at), &d, d.version+1)
	if err != nil {
		return err
	}
	row["ttl"] = num(at.Truncate(24*time.Hour).AddDate(0, 13, 0).Unix())
	b.putItem(row, d.version)
	return nil
}

func (s *Store) reservation(ctx context.Context, id string) (rg.Reservation, int64, error) {
	var r rg.Reservation
	row, err := s.get(ctx, key{"RSV", id})
	if err != nil {
		return r, 0, err
	}
	if len(row) == 0 {
		return r, 0, rg.ErrNotFound
	}
	if err := decode(row, &r); err != nil {
		return r, 0, err
	}
	if r.RetentionExpired(s.now()) {
		return rg.Reservation{}, 0, rg.ErrNotFound
	}
	version, err := integer(row["v"])
	return r, version, err
}

func (s *Store) Get(ctx context.Context, id string) (rg.Reservation, error) {
	r, _, err := s.reservation(ctx, id)
	return r, err
}

func validCreateReservation(r rg.Reservation, claims []rg.Claim, state rg.State) bool {
	return r.State == rg.Open && !r.StartBlocked && r.StartedAt == nil && r.SettledAt == nil && len(r.Actual) == 0 && len(r.Reserved) > 0 && !r.ValidUntil.IsZero() && len(claims) > 0 && len(claims) == len(r.Periods) && state.Version != math.MaxInt64
}

func (s *Store) applyCreateClaim(ctx context.Context, b *batch, r rg.Reservation, claim rg.Claim, state rg.State) error {
	c, err := s.counters(ctx, claim.Period)
	if err != nil {
		return err
	}
	if err := state.CheckCounter(claim.Period, c); err != nil {
		return err
	}
	if c.Version != claim.Version {
		return rg.ErrConflict
	}
	for name, maxBefore := range claim.MaxClaimed {
		if c.Claimed[name] > maxBefore {
			return &rg.QuotaError{Resource: name}
		}
	}
	if c.Claimed == nil {
		c.Claimed = rg.ResourceCost{}
	}
	if err := increment(c.Claimed, r.Reserved); err != nil {
		return err
	}
	return b.saveCounters(claim.Period, c, claim.MaxClaimed)
}

func (s *Store) applyCreateClaims(ctx context.Context, b *batch, r rg.Reservation, claims []rg.Claim, state rg.State) error {
	seen := map[string]bool{}
	for _, claim := range claims {
		key := claim.Period
		if key == "" || seen[key] || !slices.Contains(r.Periods, key) {
			return rg.ErrInvalid
		}
		seen[key] = true
		if err := s.applyCreateClaim(ctx, b, r, claim, state); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Create(ctx context.Context, r rg.Reservation, claims []rg.Claim, state rg.State) (rg.Reservation, error) {
	var zero rg.Reservation
	if r.ID == "" {
		return zero, rg.ErrInvalid
	}
	stored, err := s.Get(ctx, r.ID)
	if !errors.Is(err, rg.ErrNotFound) {
		return stored, err
	}
	if !validCreateReservation(r, claims, state) {
		return zero, rg.ErrInvalid
	}
	cutoff, err := s.prepareState(ctx, &state)
	if err != nil {
		return zero, err
	}
	b := s.batch()
	b.put(key{"RSV", r.ID}, &r, 0)
	if err := s.applyCreateClaims(ctx, b, r, claims, state); err != nil {
		return zero, err
	}
	if err := s.prunePeriods(ctx, &state, cutoff, ""); err != nil {
		return zero, err
	}
	for _, period := range r.Periods {
		state.OpenedPeriods[period] = true
	}
	b.put(governorKey(), &state, state.Version)
	if err := governorError(s.transact(ctx, b)); err != nil {
		if errors.Is(err, rg.ErrConflict) {
			existing, readErr := s.Get(ctx, r.ID)
			if !errors.Is(readErr, rg.ErrNotFound) {
				return existing, readErr
			}
		}
		return zero, err
	}
	r.Periods, r.Reserved, r.Actual = slices.Clone(r.Periods), maps.Clone(r.Reserved), maps.Clone(r.Actual)
	return r, nil
}

func (s *Store) closeReservation(ctx context.Context, b *batch, stored, after rg.Reservation, version int64, state *rg.State) error {
	change := stored.AccountingChange(after, state.LastActedAt)
	if stored.State == rg.Open {
		b.remove(key{openReservationPK, stored.ID}, version)
	}
	for _, period := range stored.Periods {
		c, err := s.counters(ctx, period)
		if err != nil {
			return err
		}
		adjusted, err := c.Adjust(change.Reserved, change.Actual)
		if err != nil {
			return fmt.Errorf("adjust %s: %w", period, err)
		}
		if err := b.saveCounters(period, adjusted, nil); err != nil {
			return err
		}
	}
	if err := s.recordUsage(ctx, b, change); err != nil {
		return err
	}
	if !change.Actual.IsZero() {
		state.RecordLedgerDay(*change.SettledAt)
	}
	return nil
}

func (s *Store) Transition(ctx context.Context, before, after rg.Reservation, state rg.State) error {
	stored, version, err := s.reservation(ctx, before.ID)
	if err != nil {
		return err
	}
	if !stored.AllowsTransition(before, after) {
		return rg.ErrConflict
	}
	cutoff, err := s.prepareState(ctx, &state)
	if err != nil {
		return err
	}
	closing := ""
	if after.State != rg.Open {
		closing = stored.ID
	}
	if err := s.prunePeriods(ctx, &state, cutoff, closing); err != nil {
		return err
	}
	b := s.batch()
	b.put(key{"RSV", stored.ID}, &after, version)
	if after.State != rg.Open {
		if err := s.closeReservation(ctx, b, stored, after, version, &state); err != nil {
			return err
		}
	}
	b.put(governorKey(), &state, state.Version)
	return governorError(s.transact(ctx, b))
}

func (s *Store) ListExpired(ctx context.Context, now time.Time) ([]rg.Reservation, error) {
	cursor := ""
	var out []rg.Reservation
	for {
		p, err := list[rg.Reservation](ctx, s, query{pk: openReservationPK}, 1000, cursor)
		if err != nil {
			return nil, err
		}
		for _, r := range p.Items {
			if r.State == rg.Open && !now.Before(r.ValidUntil) {
				out = append(out, r)
			}
		}
		cursor = p.Cursor
		if cursor == "" {
			break
		}
	}
	slices.SortFunc(out, func(a, b rg.Reservation) int {
		if a.ValidUntil.Equal(b.ValidUntil) {
			return strings.Compare(a.ID, b.ID)
		}
		return a.ValidUntil.Compare(b.ValidUntil)
	})
	return out, nil
}
