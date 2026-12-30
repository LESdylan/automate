package postgres

import (
	"reflect"
	"slices"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/tests/contracts"
)

func persistedSource(now time.Time) sources.Source {
	return sources.Source{
		SourceID: "lever:board", Token: "board", Provider: sources.Lever, CompanyID: "company",
		CompanyName: "Acme", Host: "jobs.lever.co", BoardURL: "https://jobs.lever.co/board",
		State: sources.Active, Priority: sources.High, Enabled: true,
		GeographicCoverage: new([]string{}), AccessRestrictions: nil,
		LastSuccessfulAt: new(now), NextScheduledAt: new(now.Add(time.Minute)),
		PollingInterval: 5 * time.Minute, FailureCount: 2,
		RelevantJobRate: new(0.0), PublicationFrequency: new(0.5),
		BaselineComplete: true,
		Cache: sources.CacheState{
			Pages:        map[string]sources.PageCache{"p": {ETag: new("tag"), BodyHash: new("hash")}},
			SnapshotHash: new("snapshot"),
		},
	}
}

func persistedDelta(now time.Time) app.JobDelta {
	job := jobs.Job{
		JobID: "job-1", ExternalID: "ext-1", SourceID: "lever:board", CompanyID: "company", CompanyName: "Acme",
		Title: new("Backend Engineer"), Excerpt: new("excerpt"),
		CanonicalURL:       new("https://example.com/apply"),
		RequiredSkills:     new([]string{}),
		ExperienceMinYears: new(0.0),
		Location:           new([]string{"Paris"}),
		Salary:             jobs.Salary{SalaryMin: new("0")},
		ProviderUpdatedAt:  new(now),
		FirstObservedAt:    now, LastObservedAt: now, LastUpdatedAt: now,
		ContentHash: "hash", Status: jobs.Active,
	}
	member := sources.Membership{
		SourceID: job.SourceID, ExternalID: job.ExternalID, JobID: job.JobID,
		ContentHash: "hash", State: "active", PendingMatch: true, Silent: true,
	}
	return app.JobDelta{Job: job, Member: member, Add: []jobs.DedupKey{{Kind: "U", Hash: "url", JobID: job.JobID}}}
}

func seedPersistenceDB(t *testing.T, schema string, now time.Time) (sources.Source, app.JobDelta, domain.SchedulerLease, rg.Reservation) {
	t.Helper()
	ctx := t.Context()
	first := openOptions(t, Options{Schema: schema})
	source := persistedSource(now)
	if err := first.Sources().PutSource(ctx, source, 0); err != nil {
		t.Fatal(err)
	}
	delta := persistedDelta(now)
	if err := first.Jobs().ApplyDelta(ctx, delta); err != nil {
		t.Fatal(err)
	}
	lease, err := first.State().AcquireLease(ctx, "tick", "owner-1", time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.State().AdvanceTelegramOffset(ctx, 42, nil); err != nil {
		t.Fatal(err)
	}
	governor, err := rg.New(first.Governor(), func() time.Time { return now }, rg.Policy{
		Limits: []rg.Limit{{Resource: "requests", Period: "month", Limit: 1000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	reservation, err := governor.Reserve(ctx, "tick-1", rg.ResourceCost{"requests": 3})
	if err != nil {
		t.Fatal(err)
	}
	closeDB(t, first)
	return source, delta, lease, reservation
}

func TestPersistenceAcrossReopen(t *testing.T) {
	schema := testSchema()
	cleanupSchema(t, testDSN(t), schema)
	ctx := t.Context()
	now := contracts.Now()
	source, delta, lease, reservation := seedPersistenceDB(t, schema, now)

	second := openOptions(t, Options{Schema: schema})
	defer closeDB(t, second)
	source.Version = 1
	delta.Job.Version = 1
	delta.Member.Version = 1
	periods := []string{"M#1970-01", "D#1970-01-01"}
	for _, tc := range []struct {
		name string
		read func() (any, error)
		want any
	}{
		{"source", func() (any, error) { return second.Sources().GetSource(ctx, source.SourceID) }, source},
		{"job", func() (any, error) { return second.Jobs().GetJob(ctx, delta.Job.JobID) }, delta.Job},
		{"membership", func() (any, error) {
			page, err := second.Jobs().ListMemberships(ctx, delta.Member.SourceID, 10, "")
			if err != nil || len(page.Items) != 1 {
				return page, err
			}
			return page.Items[0], nil
		}, delta.Member},
		{"dedup", func() (any, error) {
			page, err := second.Jobs().ListDedup(ctx, "U", "url", 10, "")
			if err != nil || len(page.Items) != 1 {
				return page, err
			}
			return page.Items[0], nil
		}, jobs.DedupKey{Kind: "U", Hash: "url", JobID: delta.Job.JobID, Version: 1}},
		{"lease", func() (any, error) { return second.State().GetLease(ctx, "tick") }, lease},
		{"offset", func() (any, error) { return second.State().GetTelegramOffset(ctx) }, domain.TelegramOffset{NextUpdateID: new(int64(42)), Version: 1}},
		{"reservation", func() (any, error) { return second.Governor().Get(ctx, "tick-1") }, reservation},
		{"counters", func() (any, error) {
			ledger, err := second.Governor().LoadCounters(ctx, periods, now, now.Add(-24*time.Hour))
			if err != nil {
				return ledger, err
			}
			return ledger.Periods[periods[0]].Claimed, nil
		}, rg.ResourceCost{"requests": 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.read()
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestMicrosecondPrecision(t *testing.T) {
	db := fresh(t)
	ctx := t.Context()
	at := contracts.Now().Add(123456 * time.Microsecond)
	if err := db.Jobs().PutJob(ctx, retentionJob("precise", at), 0); err != nil {
		t.Fatal(err)
	}
	got, err := db.Jobs().GetJob(ctx, "precise")
	if err != nil {
		t.Fatal(err)
	}
	if !got.FirstObservedAt.Equal(at) || !got.LastObservedAt.Equal(at) || !got.LastUpdatedAt.Equal(at) {
		t.Fatalf("%+v", got)
	}
	columns := queryColumn(t, db,
		"SELECT column_name FROM information_schema.columns WHERE table_schema = $1 AND data_type = 'timestamp with time zone' ORDER BY column_name",
		db.schema)
	for _, want := range []string{"first_observed_at", "last_observed_at", "last_updated_at", "valid_until", "due_at", "expires_at"} {
		if !slices.Contains(columns, want) {
			t.Fatalf("%s is not timestamptz: %v", want, columns)
		}
	}
}
