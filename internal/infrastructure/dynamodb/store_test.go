package dynamodb

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/dedup"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/storetest"
	"github.com/LESdylan/automate/tests/contracts"
	"github.com/aws/aws-sdk-go-v2/credentials"
	sdk "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

type guardedClient struct {
	*sdk.Client
	t *testing.T
}

type unsweptTables struct{ *sdk.Client }

func (unsweptTables) UpdateTimeToLive(context.Context, *sdk.UpdateTimeToLiveInput, ...func(*sdk.Options)) (*sdk.UpdateTimeToLiveOutput, error) {
	return &sdk.UpdateTimeToLiveOutput{}, nil
}

func (g guardedClient) Scan(context.Context, *sdk.ScanInput, ...func(*sdk.Options)) (*sdk.ScanOutput, error) {
	g.t.Error("unexpected Scan")
	return nil, errors.New("scan forbidden")
}

func (g guardedClient) GetItem(ctx context.Context, in *sdk.GetItemInput, opts ...func(*sdk.Options)) (*sdk.GetItemOutput, error) {
	if in.ReturnConsumedCapacity != types.ReturnConsumedCapacityTotal {
		g.t.Error("unmetered read")
	}
	return g.Client.GetItem(ctx, in, opts...)
}

func (g guardedClient) Query(ctx context.Context, in *sdk.QueryInput, opts ...func(*sdk.Options)) (*sdk.QueryOutput, error) {
	if in.ReturnConsumedCapacity != types.ReturnConsumedCapacityTotal || in.Limit == nil || *in.Limit <= 0 || in.IndexName != nil {
		g.t.Error("unmetered, unbounded or indexed query")
	}
	return g.Client.Query(ctx, in, opts...)
}

func (g guardedClient) PutItem(ctx context.Context, in *sdk.PutItemInput, opts ...func(*sdk.Options)) (*sdk.PutItemOutput, error) {
	if in.ReturnConsumedCapacity != types.ReturnConsumedCapacityTotal || in.ConditionExpression == nil {
		g.t.Error("unmetered or unconditional put")
	}
	return g.Client.PutItem(ctx, in, opts...)
}

func (g guardedClient) TransactWriteItems(ctx context.Context, in *sdk.TransactWriteItemsInput, opts ...func(*sdk.Options)) (*sdk.TransactWriteItemsOutput, error) {
	if in.ReturnConsumedCapacity != types.ReturnConsumedCapacityTotal || in.ClientRequestToken == nil || *in.ClientRequestToken == "" {
		g.t.Error("unmetered transaction or missing token")
	}
	for _, op := range in.TransactItems {
		if op.Put != nil && op.Put.ConditionExpression == nil || op.Delete != nil && op.Delete.ConditionExpression == nil || op.Update != nil && op.Update.ConditionExpression == nil {
			g.t.Error("unconditional transaction write")
		}
	}
	return g.Client.TransactWriteItems(ctx, in, opts...)
}

func check(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func fresh(t *testing.T) *Store {
	t.Helper()
	endpoint := os.Getenv("DYNAMODB_ENDPOINT")
	if endpoint == "" {
		t.Skip("DYNAMODB_ENDPOINT is unset")
	}
	client := sdk.New(sdk.Options{Region: "us-east-1", BaseEndpoint: &endpoint, Credentials: credentials.NewStaticCredentialsProvider("dummy", "dummy", "")})
	table := "radar" + rand.Text()
	check(t, CreateTable(t.Context(), unsweptTables{client}, table, 10, 15), nil)
	t.Cleanup(func() {
		_, err := client.DeleteTable(context.WithoutCancel(t.Context()), &sdk.DeleteTableInput{TableName: &table})
		if err != nil {
			t.Errorf("delete table: %v", err)
		}
	})
	s := New(guardedClient{client, t}, table)
	s.now = contracts.Now
	return s
}

func TestContracts(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"sources", func(t *testing.T) {
			contracts.RunSourceStore(t, func(t *testing.T) app.SourceStore { return fresh(t) })
		}},
		{"jobs", func(t *testing.T) { contracts.RunJobStore(t, func(t *testing.T) app.JobStore { return fresh(t) }) }},
		{"matches", func(t *testing.T) { contracts.RunMatchStore(t, func(t *testing.T) app.MatchStore { return fresh(t) }) }},
		{"applications", func(t *testing.T) {
			contracts.RunApplicationStore(t, func(t *testing.T) app.ApplicationStore { return fresh(t) })
		}},
		{"outbox", func(t *testing.T) {
			contracts.RunOutboxStore(t, func(t *testing.T) app.OutboxStore { return fresh(t) })
		}},
		{"events", func(t *testing.T) { contracts.RunEventStore(t, func(t *testing.T) app.EventStore { return fresh(t) }) }},
		{"state", func(t *testing.T) { contracts.RunStateStore(t, func(t *testing.T) app.StateStore { return fresh(t) }) }},
		{"tasks", func(t *testing.T) { contracts.RunTaskStore(t, func(t *testing.T) app.TaskStore { return fresh(t) }) }},
		{"governor", func(t *testing.T) { storetest.Run(t, func(t *testing.T) rg.Store { return fresh(t) }) }},
	} {
		t.Run(tc.name, tc.run)
	}
}

func TestConcurrentReservations(t *testing.T) {
	s := fresh(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	g, err := rg.New(s, contracts.Now, rg.Policy{Limits: []rg.Limit{{Resource: "requests", Period: "month", Limit: 100}}})
	check(t, err, nil)
	var wg sync.WaitGroup
	var results [50]error
	for i := range results {
		wg.Go(func() {
			_, results[i] = g.Reserve(ctx, fmt.Sprintf("hold-%d", i), rg.ResourceCost{"requests": 10})
		})
	}
	wg.Wait()
	var granted int64
	for _, err := range results {
		if err == nil {
			granted++
		} else if !errors.Is(err, rg.ErrQuotaExceeded) && !errors.Is(err, rg.ErrPaused) && !errors.Is(err, rg.ErrConflict) {
			t.Fatal(err)
		}
	}
	keys := []string{"M#1970-01", "D#1970-01-01"}
	l, err := s.LoadCounters(ctx, keys, contracts.Now(), contracts.Now().Add(-24*time.Hour))
	check(t, err, nil)
	for _, k := range keys {
		c := l.Periods[k]
		if granted != 9 || c.Claimed["requests"] != granted*10 || c.Used["requests"] != 0 {
			t.Fatalf("%d grants, %s: %+v", granted, k, c)
		}
	}
}

func notification() (candidates.JobMatch, candidates.NotificationOutbox, candidates.Notification) {
	now := contracts.Now()
	m := candidates.JobMatch{
		UserID: "u", JobID: strings.Repeat("a", 32), MatchedAt: now, JobHash: strings.Repeat("b", 64),
		ProfileVersion: 1, PreferencesVersion: 1, Score: 85, MatchedSkills: []string{"Go", "SQL"},
		Verdicts: map[string]candidates.Verdict{
			"category":        {Result: candidates.Compatible, Score: 1},
			"seniority":       {Result: candidates.Compatible, Score: 1},
			"employment_type": {Result: candidates.Unknown, Score: 0.5},
			"geography":       {Result: candidates.Compatible, Score: 1},
			"skills":          {Result: candidates.Compatible, Score: 1, Evidence: new("Go and SQL")},
			"experience":      {Result: candidates.Unknown, Score: 0.5},
			"languages":       {Result: candidates.Incompatible, Score: 0},
		},
		Explanation: "Go and SQL",
	}
	out := candidates.NotificationOutbox{
		ID: strings.Repeat("c", 32), JobID: m.JobID, UserID: m.UserID,
		MatchKey: app.MatchKey(m), DueAt: now, ExpiresAt: now.Add(30 * 24 * time.Hour),
		DispatchState: "pending", Payload: "Go developer, remote",
	}
	n := candidates.Notification{
		ID: out.ID, JobID: m.JobID, UserID: m.UserID, ChatID: "chat",
		CreatedAt: now, ExpiresAt: out.ExpiresAt, Status: "pending",
	}
	return m, out, n
}

func TestConflictsAndMeter(t *testing.T) {
	s, ctx := fresh(t), t.Context()
	m, out, n := notification()
	e := events.Envelope{ID: "resume", IdempotencyKey: "resume", Type: events.SystemResumed, OccurredAt: contracts.Now(), SchemaVersion: 1, CorrelationID: "control", Payload: []byte("{}")}
	state := domain.SystemState{Mode: "NORMAL"}
	check(t, s.PutMatch(ctx, m, 0), nil)
	check(t, s.AppendTransition(ctx, state, 0, e), nil)
	for _, tc := range []struct {
		name  string
		write func() error
	}{
		{"user", func() error { return s.PutUser(ctx, candidates.User{UserID: "u", TelegramUserID: "tg"}, 1) }},
		{"preferences", func() error { return s.PutPreferences(ctx, candidates.UserPreferences{UserID: "u"}, 1) }},
		{"dedup", func() error { return s.PutDedup(ctx, jobs.DedupKey{Kind: "U", Hash: "hash", JobID: "j"}, 1) }},
		{"transition", func() error { return s.AppendTransition(ctx, state, 0, e) }},
		{"transition replay", func() error { return s.AppendTransition(ctx, state, 1, e) }},
		{"enqueue", func() error { return s.Enqueue(ctx, out, n, 2) }},
	} {
		if err := tc.write(); !errors.Is(err, app.ErrConflict) {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
	got, err := s.GetState(ctx)
	check(t, err, nil)
	if got.Version != 1 || got.EventCount != 1 {
		t.Fatal(got)
	}
	check(t, s.Enqueue(ctx, out, n, 1), nil)
	_, err = s.Claim(ctx, out.DueAt, out.ID, 1)
	check(t, err, nil)
	check(t, s.Retry(ctx, out.DueAt, out.ID, 1, out.DueAt), app.ErrConflict)
	check(t, s.MarkUncertain(ctx, out.DueAt, out.ID, 1), app.ErrConflict)
	usage := s.Meter().Snapshot()
	if usage.Read <= 0 || usage.Write <= 0 {
		t.Fatal(usage)
	}
	s.Meter().Reset()
	if zero := s.Meter().Snapshot(); zero.Read != 0 || zero.Write != 0 {
		t.Fatal(zero)
	}
}

func TestRetention(t *testing.T) {
	s, ctx := fresh(t), t.Context()
	now := contracts.Now()
	m, out, n := notification()
	check(t, s.PutMatch(ctx, m, 0), nil)
	check(t, s.Enqueue(ctx, out, n, 1), nil)
	j := exampleJob()
	j.ExpiredAt, j.Status = &now, jobs.Expired
	member := sources.Membership{SourceID: j.SourceID, ExternalID: j.ExternalID, JobID: j.JobID, ContentHash: j.ContentHash, EndedAt: &now, State: "expired"}
	d := jobs.DedupKey{Kind: "K", Hash: "bucket", JobID: j.JobID}
	check(t, s.ApplyDelta(ctx, app.JobDelta{Job: j, Member: member, Add: []jobs.DedupKey{d}}), nil)
	e := events.Envelope{ID: "one", IdempotencyKey: "one", Type: events.JobMatched, OccurredAt: now, SchemaVersion: 1, CorrelationID: "one", Payload: []byte("{}")}
	check(t, s.AppendEvent(ctx, e), nil)
	r := rg.Reservation{ID: "hold", Periods: []string{"M#1970-01"}, Reserved: rg.ResourceCost{"a": 1}, State: rg.Open, ValidUntil: now.Add(time.Hour)}
	_, err := s.Create(ctx, r, []rg.Claim{{Period: r.Periods[0], MaxClaimed: rg.ResourceCost{"a": 0}}}, rg.State{})
	check(t, err, nil)
	raw, err := s.get(ctx, key{"RSV", r.ID})
	check(t, err, nil)
	if raw["ttl"] != nil {
		t.Fatal(raw)
	}
	done := r
	done.SettledAt, done.State, done.Actual = &now, rg.Committed, r.Reserved
	check(t, s.Transition(ctx, r, done, rg.State{Version: 1}), nil)
	for _, tc := range []struct {
		k  key
		at time.Time
	}{
		{key{"OUTBOX", stamp(now) + "#" + out.ID}, out.ExpiresAt},
		{key{"JOB#" + j.JobID, "META"}, now.AddDate(0, 0, 90)},
		{key{"SRC#" + j.SourceID, "J#" + j.ExternalID}, now.AddDate(0, 0, 90)},
		{key{"DEDUP#K#bucket", j.JobID}, now.AddDate(0, 0, 90)},
		{key{"EVT", "one"}, now.AddDate(0, 0, 7)},
		{key{"RSV", r.ID}, now.AddDate(0, 0, 7)},
		{key{"LEDGER#1970-01", "1970-01-01"}, now.AddDate(0, 13, 0)},
	} {
		item, err := s.get(ctx, tc.k)
		check(t, err, nil)
		ttl, ok := item["ttl"].(*types.AttributeValueMemberN)
		if !ok || ttl.Value != fmt.Sprint(tc.at.Unix()) {
			t.Fatalf("%v ttl: %v", tc.k, ttl)
		}
	}
}

func TestPointerRetention(t *testing.T) {
	s, ctx := fresh(t), t.Context()
	j := exampleJob()
	d := jobs.DedupKey{Kind: "K", Hash: dedup.KeysOf(j).IdentityKey, JobID: j.JobID}
	check(t, s.PutJob(ctx, j, 0), nil)
	check(t, s.PutDedup(ctx, d, 0), nil)
	for _, tc := range []struct {
		version int64
		status  jobs.Status
		at      *time.Time
	}{
		{1, jobs.Expired, new(contracts.Now())},
		{2, jobs.Active, nil},
	} {
		j.Status, j.ExpiredAt = tc.status, tc.at
		check(t, s.PutJob(ctx, j, tc.version), nil)
		row, err := s.get(ctx, dedupKey(d))
		check(t, err, nil)
		if tc.at == nil {
			if row["ttl"] != nil {
				t.Fatal("live pointer retained TTL")
			}
		} else {
			ttl, err := integer(row["ttl"])
			check(t, err, nil)
			if ttl != tc.at.AddDate(0, 0, 90).Unix() {
				t.Fatal(ttl)
			}
		}
	}
}

func TestDeltaRollbackAtCommit(t *testing.T) {
	s, ctx := fresh(t), t.Context()
	j := exampleJob()
	m := sources.Membership{SourceID: j.SourceID, ExternalID: j.ExternalID, JobID: j.JobID, ContentHash: j.ContentHash, State: "active"}
	d := jobs.DedupKey{Kind: "K", Hash: "old", JobID: j.JobID}
	check(t, s.ApplyDelta(ctx, app.JobDelta{Job: j, Member: m, Add: []jobs.DedupKey{d}}), nil)
	j.Version, m.Version, d.Version = 1, 1, 2
	j.Title, m.PendingMatch = new("Updated"), true
	check(t, s.ApplyDelta(ctx, app.JobDelta{Job: j, Member: m, Remove: []jobs.DedupKey{d}}), app.ErrConflict)
	got, err := s.GetJob(ctx, j.JobID)
	check(t, err, nil)
	members, err := s.ListMemberships(ctx, j.SourceID, 1, "")
	check(t, err, nil)
	if got.Version != 1 || *got.Title == *j.Title || len(members.Items) != 1 || members.Items[0].PendingMatch {
		t.Fatal(got, members)
	}
}

func TestEventExpiryGap(t *testing.T) {
	for _, physical := range []bool{false, true} {
		t.Run(fmt.Sprint(physical), func(t *testing.T) {
			s, ctx := fresh(t), t.Context()
			for _, id := range []string{"a", "b"} {
				e := events.Envelope{ID: id, IdempotencyKey: id, Type: events.JobMatched, OccurredAt: contracts.Now(), SchemaVersion: 1, CorrelationID: id, Payload: []byte("{}")}
				check(t, s.AppendEvent(ctx, e), nil)
				if physical {
					b := s.batch()
					b.remove(key{"EVT", id}, 1)
					b.remove(eventGuard(e), 1)
					check(t, s.transact(ctx, b), nil)
				}
			}
			s.now = func() time.Time { return contracts.Now().AddDate(0, 0, 7) }
			_, err := s.ListEvents(ctx, "a", 1, "")
			check(t, err, app.ErrCursorGap)
			state, err := s.GetState(ctx)
			check(t, err, nil)
			if state.EventCount != 0 {
				t.Fatal(state)
			}
		})
	}
}

type countingClient struct {
	API
	gets, queries int
}

func (c *countingClient) GetItem(ctx context.Context, in *sdk.GetItemInput, opts ...func(*sdk.Options)) (*sdk.GetItemOutput, error) {
	c.gets++
	return c.API.GetItem(ctx, in, opts...)
}

func (c *countingClient) Query(ctx context.Context, in *sdk.QueryInput, opts ...func(*sdk.Options)) (*sdk.QueryOutput, error) {
	c.queries++
	return c.API.Query(ctx, in, opts...)
}

func TestBoundedRecoveryReads(t *testing.T) {
	s, ctx := fresh(t), t.Context()
	m, out, n := notification()
	check(t, s.PutMatch(ctx, m, 0), nil)
	check(t, s.Enqueue(ctx, out, n, 1), nil)
	j := exampleJob()
	owner := sources.Membership{SourceID: j.SourceID, ExternalID: j.ExternalID, JobID: j.JobID, ContentHash: j.ContentHash, State: "active"}
	check(t, s.ApplyDelta(ctx, app.JobDelta{Job: j, Member: owner}), nil)
	alias := sources.Membership{SourceID: "lever:other", ExternalID: "z", JobID: j.JobID, ContentHash: j.ContentHash, State: "active", AliasOf: new(j.JobID)}
	check(t, s.PutMembership(ctx, alias, 0), nil)
	counter := &countingClient{API: s.client}
	bounded := New(counter, s.table)
	bounded.now = s.now
	got, err := bounded.GetMatchByJob(ctx, m.UserID, m.JobID)
	check(t, err, nil)
	if got.JobID != m.JobID || got.IntentID == nil || counter.queries != 0 || counter.gets > 2 {
		t.Fatalf("match by job: %+v gets=%d queries=%d", got, counter.gets, counter.queries)
	}
	_, err = bounded.GetMatchByJob(ctx, m.UserID, "missing")
	check(t, err, app.ErrNotFound)
	counter.gets, counter.queries = 0, 0
	page, err := bounded.ListJobMemberships(ctx, j.JobID, 10, "")
	check(t, err, nil)
	if len(page.Items) != 2 || counter.queries != 1 || counter.gets != 0 {
		t.Fatalf("job memberships: %+v gets=%d queries=%d", page.Items, counter.gets, counter.queries)
	}
	if page.Items[0].SourceID != j.SourceID || page.Items[1].SourceID != alias.SourceID || page.Items[1].ExternalID != alias.ExternalID {
		t.Fatalf("order: %+v", page.Items)
	}
	alias.State, alias.EndedAt = "expired", new(contracts.Now())
	check(t, s.PutMembership(ctx, alias, 1), nil)
	page, err = bounded.ListJobMemberships(ctx, j.JobID, 10, "")
	check(t, err, nil)
	if len(page.Items) != 2 || page.Items[1].State != "expired" {
		t.Fatalf("closed alias: %+v", page.Items)
	}
}

func TestReservationRecovery(t *testing.T) {
	s, ctx := fresh(t), t.Context()
	now := contracts.Now()
	for i := 0; i < 1001; i++ {
		r := rg.Reservation{ID: fmt.Sprintf("hold-%04d", i), State: rg.Open, ValidUntil: now, Periods: []string{"M#1970-01"}, Reserved: rg.ResourceCost{"a": 1}}
		if i == 1000 {
			r.ValidUntil = now.Add(-time.Minute)
		}
		check(t, s.save(ctx, key{"RSV", r.ID}, &r, 0), nil)
	}
	for _, tc := range []struct {
		at    time.Time
		count int
		first string
	}{{now, 1001, "hold-1000"}, {now, 1001, "hold-1000"}, {now.Add(-time.Minute), 1, "hold-1000"}} {
		s = New(s.client, s.table)
		holds, err := s.ListExpired(ctx, tc.at)
		check(t, err, nil)
		if s.Meter().Snapshot().Write != 0 {
			t.Fatal("listing expired holds wrote state")
		}
		if len(holds) != tc.count || holds[0].ID != tc.first {
			t.Fatalf("expected %d holds starting with %s, got %d", tc.count, tc.first, len(holds))
		}
	}
}
