package memory

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain"
	"github.com/LESdylan/automate/internal/domain/applications"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/domain/tasks"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

type FixedClock struct{ Time time.Time }

func (c FixedClock) Now() time.Time { return c.Time }

type StaticUsageProvider struct {
	Snapshot rg.UsageSnapshot
	Err      error
}

func (p StaticUsageProvider) Usage(ctx context.Context) (rg.UsageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return rg.UsageSnapshot{}, err
	}
	if p.Err != nil {
		return rg.UsageSnapshot{}, fmt.Errorf("read usage: %w", p.Err)
	}
	u := p.Snapshot
	u.Actual = maps.Clone(u.Actual)
	u.Forecast = maps.Clone(u.Forecast)
	u.Limits = maps.Clone(u.Limits)
	return u, nil
}

type Notifier struct {
	mu       sync.Mutex
	messages []app.Message
	Err      error
}

func (n *Notifier) Send(ctx context.Context, m app.Message) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	n.messages = append(n.messages, m)
	if n.Err != nil {
		return fmt.Errorf("send: %w", n.Err)
	}
	return nil
}
func (n *Notifier) Messages() []app.Message {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.messages)
}

type pair struct{ first, second string }

type Store struct {
	mu           sync.RWMutex
	clock        app.Clock
	state        domain.SystemState
	leases       map[string]domain.SchedulerLease
	cursors      map[string]domain.Cursor
	offset       domain.TelegramOffset
	sources      partition[sources.Source]
	companies    map[string]sources.Company
	members      partitions[string, sources.Membership]
	jobMembers   partitions[string, sources.Membership]
	jobs         map[string]jobs.Job
	dedup        partitions[pair, jobs.DedupKey]
	users        map[string]candidates.User
	telegram     map[string]string
	profiles     map[string]candidates.CandidateProfile
	prefs        map[string]candidates.UserPreferences
	matches      partitions[string, candidates.JobMatch]
	matchKeys    map[pair]string
	applications partitions[string, applications.Application]
	feedback     partitions[string, candidates.UserFeedback]
	outbox       partition[candidates.NotificationOutbox]
	intents      map[string]intent
	events       partition[events.Envelope]
	eventIDs     map[string]string
	expiry       partition[string]
	lostThrough  string
	tasks        map[string]tasks.Task
}

func New(clock app.Clock) *Store {
	return &Store{clock: clock, leases: make(map[string]domain.SchedulerLease), cursors: make(map[string]domain.Cursor),
		companies: make(map[string]sources.Company), members: make(partitions[string, sources.Membership]),
		jobMembers: make(partitions[string, sources.Membership]),
		jobs:       make(map[string]jobs.Job), dedup: make(partitions[pair, jobs.DedupKey]),
		users: make(map[string]candidates.User), telegram: make(map[string]string), profiles: make(map[string]candidates.CandidateProfile), prefs: make(map[string]candidates.UserPreferences),
		matches: make(partitions[string, candidates.JobMatch]), matchKeys: make(map[pair]string),
		applications: make(partitions[string, applications.Application]), feedback: make(partitions[string, candidates.UserFeedback]),
		intents: make(map[string]intent), eventIDs: make(map[string]string), tasks: make(map[string]tasks.Task)}
}

func (s *Store) writable(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if l, ok := app.LeaseFromContext(ctx); ok {
		current := s.leases[l.Name]
		if !owns(current, l) || !s.clock.Now().Before(current.ValidUntil) {
			return app.ErrConflict
		}
	}
	return nil
}

func ptr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	return new(*p)
}
func listCopy(p *[]string) *[]string {
	if p == nil {
		return nil
	}
	return new(slices.Clone(*p))
}
func lookup[T any](ctx context.Context, rows map[string]T, key string) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	value, ok := rows[key]
	if !ok {
		return zero, app.ErrNotFound
	}
	return value, nil
}

func checkVersion(got, expected int64) error {
	if got != expected || got == math.MaxInt64 {
		return app.ErrConflict
	}
	return nil
}

type partition[T any] struct {
	keys []string
	rows map[string]T
}

type partitions[K comparable, T any] map[K]*partition[T]

func (p partitions[K, T]) read(key K) *partition[T] {
	if part := p[key]; part != nil {
		return part
	}
	return &partition[T]{}
}
func (p partitions[K, T]) put(key K, id string, value T) {
	part := p.read(key)
	part.put(id, value)
	p[key] = part
}
func (p *partition[T]) put(id string, value T) {
	if p.rows == nil {
		p.rows = make(map[string]T)
	}
	if _, ok := p.rows[id]; !ok {
		i, _ := slices.BinarySearch(p.keys, id)
		p.keys = slices.Insert(p.keys, i, id)
	}
	p.rows[id] = value
}
func (p *partition[T]) remove(id string) {
	if i, ok := slices.BinarySearch(p.keys, id); ok {
		p.keys = slices.Delete(p.keys, i, i+1)
		delete(p.rows, id)
	}
}

func stamp(t time.Time) string { return t.UTC().Format("20060102150405.000000000") }
func scope(name string, values ...string) string {
	for _, v := range values {
		name += fmt.Sprintf("/%d:%s", len(v), v)
	}
	return name + "\x00"
}

func resumeKey(query, after, cursor string) (string, error) {
	if cursor == "" {
		return after, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	key, ok := strings.CutPrefix(string(raw), query)
	if err != nil || !ok || key <= after {
		return "", app.ErrInvalidCursor
	}
	return key, nil
}

type pageQuery[T any] struct {
	query   string
	after   string
	through string
	limit   int
	cursor  string
	visible func(T) (T, bool)
}

func page[T any](ctx context.Context, p *partition[T], q pageQuery[T]) (app.Page[T], error) {
	var out app.Page[T]
	if err := ctx.Err(); err != nil {
		return out, err
	}
	after, err := resumeKey(q.query, q.after, q.cursor)
	if q.limit <= 0 || err != nil || q.through != "" && after >= q.through {
		return out, app.ErrInvalidCursor
	}
	start, found := slices.BinarySearch(p.keys, after)
	if found {
		start++
	}
	end := len(p.keys)
	if q.through != "" {
		end, _ = slices.BinarySearch(p.keys, q.through)
	}
	if start >= end {
		return out, nil
	}
	stop := start + min(end-start, q.limit)
	for _, key := range p.keys[start:stop] {
		row := p.rows[key]
		if q.visible != nil {
			var ok bool
			row, ok = q.visible(row)
			if !ok {
				continue
			}
		}
		out.Items = append(out.Items, row)
	}
	if stop < end {
		out.Cursor = base64.RawURLEncoding.EncodeToString([]byte(q.query + p.keys[stop-1]))
	}
	return out, nil
}
