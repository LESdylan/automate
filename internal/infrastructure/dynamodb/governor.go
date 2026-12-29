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

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/univers42/jobRadar42/internal/domain"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func governorKey() key { return key{"SYS", "GOVERNOR"} }

func (s *Store) LoadState(ctx context.Context) (rg.State, error) {
	return optional[rg.State](ctx, s, governorKey())
}

func (s *Store) SaveState(ctx context.Context, v rg.State) error {
	if v.Version == math.MaxInt64 {
		return rg.ErrInvalid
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
	buckets map[time.Time]rg.ResourceCost
	version int64
}

func (s *Store) day(ctx context.Context, at time.Time) (ledgerDay, error) {
	d, err := optional[ledgerDay](ctx, s, ledgerKey(at))
	if err != nil {
		return ledgerDay{}, fmt.Errorf("%w: %w", rg.ErrUnreliable, err)
	}
	if d.version == 0 {
		return ledgerDay{totals: rg.ResourceCost{}, buckets: map[time.Time]rg.ResourceCost{}}, nil
	}
	if d.totals == nil || d.buckets == nil {
		return ledgerDay{}, rg.ErrUnreliable
	}
	sum := rg.ResourceCost{}
	for t, bucket := range d.buckets {
		if ledgerKey(t) != ledgerKey(at) || bucket == nil || increment(sum, bucket) != nil {
			return ledgerDay{}, rg.ErrUnreliable
		}
	}
	if !maps.Equal(sum, d.totals) {
		return ledgerDay{}, rg.ErrUnreliable
	}
	return d, nil
}

func (s *Store) LoadCounters(ctx context.Context, periods []string, now time.Time) (rg.Ledger, error) {
	l := rg.Ledger{Periods: map[string]rg.Counters{}, Recent: rg.ResourceCost{}, Observed: 24 * time.Hour}
	for _, period := range periods {
		c, err := s.counters(ctx, period)
		if err != nil {
			return rg.Ledger{}, err
		}
		l.Periods[period] = c
	}
	start := now.UTC().Add(-l.Observed)
	for _, at := range []time.Time{start, now.UTC()} {
		d, err := s.day(ctx, at)
		if err != nil {
			return rg.Ledger{}, err
		}
		for t, cost := range d.buckets {
			if t.After(start) && !t.After(now) && increment(l.Recent, cost) != nil {
				return rg.Ledger{}, rg.ErrUnreliable
			}
		}
	}
	return l, nil
}

func (s *Store) recordUsage(ctx context.Context, b *batch, after rg.Reservation) error {
	at := after.SettledAt.UTC()
	d, err := s.day(ctx, at)
	if err != nil {
		return err
	}
	if err := increment(d.totals, after.Actual); err != nil {
		return err
	}
	if d.buckets[at] == nil {
		d.buckets[at] = rg.ResourceCost{}
	}
	if err := increment(d.buckets[at], after.Actual); err != nil {
		return err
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

func (s *Store) Create(ctx context.Context, r rg.Reservation, claims []rg.Claim, state rg.State) (rg.Reservation, error) {
	var zero rg.Reservation
	if r.ID == "" {
		return zero, rg.ErrInvalid
	}
	stored, err := s.Get(ctx, r.ID)
	if !errors.Is(err, rg.ErrNotFound) {
		return stored, err
	}
	if r.State != rg.Open || r.StartedAt != nil || r.SettledAt != nil || len(r.Actual) > 0 || len(r.Reserved) == 0 || r.ValidUntil.IsZero() || len(claims) == 0 || len(claims) != len(r.Periods) || state.Version == math.MaxInt64 {
		return zero, rg.ErrInvalid
	}
	b := s.batch()
	b.put(governorKey(), &state, state.Version)
	b.put(key{"RSV", r.ID}, &r, 0)
	seen := map[string]bool{}
	for _, claim := range claims {
		key := claim.Period
		if key == "" || seen[key] || !slices.Contains(r.Periods, key) {
			return zero, rg.ErrInvalid
		}
		seen[key] = true
		c, err := s.counters(ctx, key)
		if err != nil {
			return zero, err
		}
		if c.Version != claim.Version {
			return zero, rg.ErrConflict
		}
		for name, maxBefore := range claim.MaxClaimed {
			if c.Claimed[name] > maxBefore {
				return zero, &rg.QuotaError{Resource: name}
			}
		}
		if c.Claimed == nil {
			c.Claimed = rg.ResourceCost{}
		}
		if err := increment(c.Claimed, r.Reserved); err != nil {
			return zero, err
		}
		if err := b.saveCounters(key, c, claim.MaxClaimed); err != nil {
			return zero, err
		}
	}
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

func sameHold(a, b rg.Reservation) bool {
	return a.ID == b.ID && a.Emergency == b.Emergency && a.ValidUntil.Equal(b.ValidUntil) && slices.Equal(a.Periods, b.Periods) && maps.Equal(a.Reserved, b.Reserved)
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

func (s *Store) Transition(ctx context.Context, before, after rg.Reservation, state rg.State) error {
	stored, version, err := s.reservation(ctx, before.ID)
	if err != nil {
		return err
	}
	if before.State != rg.Open || !sameHold(stored, before) || !sameStart(stored, before) || !validTransition(stored, after) {
		return rg.ErrConflict
	}
	if state.Version == math.MaxInt64 {
		return rg.ErrInvalid
	}
	b := s.batch()
	b.put(governorKey(), &state, state.Version)
	b.put(key{"RSV", stored.ID}, &after, version)
	if after.State != rg.Open {
		for _, period := range stored.Periods {
			c, err := s.counters(ctx, period)
			if err != nil {
				return err
			}
			adjusted, err := c.Adjust(stored.Reserved, after.Actual)
			if err != nil {
				return fmt.Errorf("adjust %s: %w", period, err)
			}
			if err := b.saveCounters(period, adjusted, nil); err != nil {
				return err
			}
		}
		if len(after.Actual) > 0 {
			if err := s.recordUsage(ctx, b, after); err != nil {
				return err
			}
		}
	}
	return governorError(s.transact(ctx, b))
}

func (s *Store) ListExpired(ctx context.Context, now time.Time) ([]rg.Reservation, error) {
	k := key{"SYS", "RSV#CURSOR"}
	checkpoint, err := optional[domain.Cursor](ctx, s, k)
	if err != nil {
		return nil, err
	}
	start := ""
	if checkpoint.After != nil {
		start = *checkpoint.After
	}
	cursor := start
	var out []rg.Reservation
	wrapped := false
	for {
		p, err := list[rg.Reservation](ctx, s, query{pk: "RSV"}, 1000, cursor)
		if err != nil {
			return nil, err
		}
		for _, r := range p.Items {
			if r.State == rg.Open && !now.Before(r.ValidUntil) {
				out = append(out, r)
			}
		}
		cursor = p.Cursor
		if len(out) > 0 {
			break
		}
		if cursor == "" {
			if start == "" || wrapped {
				break
			}
			wrapped = true
		}
	}
	if cursor != start {
		checkpoint.After = nil
		if cursor != "" {
			checkpoint.After = &cursor
		}
		b := s.batch()
		b.put(k, &checkpoint, checkpoint.Version)
		if err := s.transact(ctx, b); err != nil {
			return nil, governorError(err)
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
