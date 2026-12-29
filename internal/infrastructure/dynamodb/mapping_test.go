package dynamodb

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	sdk "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
	"github.com/univers42/jobRadar42/tests/contracts"
)

func exampleJob() jobs.Job {
	now := contracts.Now()
	return jobs.Job{JobID: strings.Repeat("a", 32), ExternalID: "posting#42", SourceID: "lever:example", CompanyID: "example", CompanyName: "Example", Title: new("Go developer"), RequiredSkills: new([]string{"Go", "SQL"}), PreferredSkills: new([]string{}), RelocationSupport: new(false), Location: new([]string{"Paris"}), ContentHash: strings.Repeat("b", 64), Status: jobs.Active, FirstObservedAt: now, LastObservedAt: now, LastUpdatedAt: now, Excerpt: new(strings.Repeat("Backend engineering. ", 16))}
}

func TestMappingAndSize(t *testing.T) {
	now := contracts.Now()
	j := exampleJob()
	src := sources.Source{SourceID: j.SourceID, Token: "example", CompanyID: j.CompanyID, CompanyName: j.CompanyName, Provider: sources.Lever, LastSuccessfulAt: &now, NextScheduledAt: new(now.Add(time.Hour)), PollingInterval: time.Hour, Enabled: true, Priority: sources.Normal, State: sources.Active, Cache: sources.CacheState{Pages: map[string]sources.PageCache{"list": {ETag: new("etag")}}}}
	member := sources.Membership{SourceID: j.SourceID, ExternalID: j.ExternalID, JobID: j.JobID, ContentHash: j.ContentHash, State: "active", PendingMatch: true}
	m, out, _ := notification()
	for _, tc := range []struct {
		name  string
		k     key
		v     any
		limit int
	}{
		{"source", key{"SRC", src.SourceID}, &src, 400},
		{"membership", memberKey(member), &member, 400},
		{"job", jobKey(j.JobID), &j, 1024},
		{"match", userKey(m.UserID, app.MatchKey(m)), &m, 400},
		{"outbox", outboxKey(now, out.ID), &out, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := reflect.ValueOf(tc.v).Elem()
			value.FieldByName("Version").SetInt(1)
			row, err := encode(tc.k, tc.v, 1)
			check(t, err, nil)
			size := 0
			for name, a := range row {
				size += len(name)
				switch x := a.(type) {
				case *types.AttributeValueMemberS:
					size += len(x.Value)
				case *types.AttributeValueMemberB:
					size += len(x.Value)
				case *types.AttributeValueMemberN:
					size += len(x.Value) + 1
				case *types.AttributeValueMemberBOOL:
					size++
				default:
					t.Fatalf("unmeasured field %s", name)
				}
			}
			t.Logf("%s: %d bytes", tc.name, size)
			if size > tc.limit {
				t.Fatalf("exceeded %d bytes", tc.limit)
			}
			ptr := reflect.New(value.Type()).Interface()
			check(t, decode(row, ptr), nil)
			if !reflect.DeepEqual(ptr, tc.v) {
				t.Fatalf("got %+v, want %+v", ptr, tc.v)
			}
		})
	}
}

func TestKeysAndCursor(t *testing.T) {
	now := contracts.Now()
	for _, tc := range []struct{ got, want key }{
		{memberKey(sources.Membership{SourceID: "a#", ExternalID: "#b"}), key{"SRC#a#", "J##b"}},
		{dedupKey(jobs.DedupKey{Kind: "U", Hash: "x#y", JobID: "a"}), key{"DEDUP#U#x#y", "a"}},
		{outboxKey(now, "#id"), key{"OUTBOX", "19700101000000.000000000##id"}},
		{jobKey("a"), key{"JOB#a", "META"}},
	} {
		if tc.got != tc.want {
			t.Fatal(tc)
		}
	}
	q := query{pk: "USER#u", prefix: "FB#"}
	token := q.cursor("table", "FB#a")
	for _, tc := range []struct {
		q            query
		table, token string
		want         error
	}{
		{q, "table", token, nil}, {q, "table", token + "a", app.ErrInvalidCursor},
		{q, "table", "!" + token, app.ErrInvalidCursor}, {q, "another", token, app.ErrInvalidCursor},
		{query{pk: "USER#u", prefix: "APP#"}, "table", token, app.ErrInvalidCursor},
		{query{pk: "USER#v", prefix: "FB#"}, "table", token, app.ErrInvalidCursor},
	} {
		sk, err := tc.q.resume(tc.table, tc.token)
		check(t, err, tc.want)
		if err == nil && sk != "FB#a" {
			t.Fatal(sk)
		}
	}
}

type counterClient struct {
	API
	row item
	err error
}

func (c counterClient) GetItem(_ context.Context, in *sdk.GetItemInput, _ ...func(*sdk.Options)) (*sdk.GetItemOutput, error) {
	if in.ReturnConsumedCapacity != types.ReturnConsumedCapacityTotal {
		return nil, errors.New("missing TOTAL")
	}
	return &sdk.GetItemOutput{Item: c.row}, c.err
}

func TestUnreliable(t *testing.T) {
	for _, c := range []counterClient{
		{err: context.DeadlineExceeded}, {err: &types.ProvisionedThroughputExceededException{}},
		{row: item{"v": num(1)}}, {row: item{"v": num(1), "claimed": str("broken"), "used": costMap(rg.ResourceCost{})}},
		{row: item{"v": num(1), "claimed": costMap(rg.ResourceCost{"a": 1}), "used": costMap(rg.ResourceCost{"a": 2})}},
	} {
		_, err := New(c, "table").LoadCounters(t.Context(), []string{"M#1970-01"}, contracts.Now(), contracts.Now().Add(-24*time.Hour))
		check(t, err, rg.ErrUnreliable)
		if c.err != nil && !errors.Is(err, c.err) {
			t.Fatal(err)
		}
		var throttled *types.ProvisionedThroughputExceededException
		if errors.As(c.err, &throttled) {
			check(t, err, ErrThrottled)
		}
	}
}
