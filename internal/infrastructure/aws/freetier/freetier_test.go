package freetier

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/freetier"
	"github.com/aws/aws-sdk-go-v2/service/freetier/types"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

type fakeAPI struct {
	calls  int
	tokens []*string
	pages  []*sdk.GetFreeTierUsageOutput
	err    error
}

func (f *fakeAPI) GetFreeTierUsage(_ context.Context, in *sdk.GetFreeTierUsageInput, _ ...func(*sdk.Options)) (*sdk.GetFreeTierUsageOutput, error) {
	f.tokens = append(f.tokens, in.NextToken)
	if in.MaxResults == nil || *in.MaxResults <= 0 || *in.MaxResults > 1000 {
		return nil, errors.New("page size out of range")
	}
	if f.err != nil {
		return nil, f.err
	}
	page := f.pages[min(f.calls, len(f.pages)-1)]
	f.calls++
	return page, nil
}

type fakeStates struct {
	state rg.State
	err   error
}

func (f fakeStates) LoadState(context.Context) (rg.State, error) { return f.state, f.err }

func row(service, usageType, unit string, actual, forecast, limit float64) types.FreeTierUsage {
	return types.FreeTierUsage{
		Service: aws.String(service), UsageType: aws.String(usageType), Unit: aws.String(unit),
		ActualUsageAmount: actual, ForecastedUsageAmount: forecast, Limit: limit,
	}
}

func testConfig() Config {
	return Config{
		Interval: 6 * time.Hour,
		MaxPages: 4,
		PageSize: 100,
		Mappings: []Mapping{
			{Resource: "lambda_requests", Service: "AWSLambda", UsageType: "Lambda-Requests", Unit: "Requests"},
			{Resource: "lambda_gb_seconds", Service: "AWSLambda", UsageType: "Lambda-GB-Second", Unit: "GB-Second"},
		},
	}
}

func fixedClock(now time.Time) func() time.Time { return func() time.Time { return now } }

func TestUsagePagesAndMaps(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	api := &fakeAPI{pages: []*sdk.GetFreeTierUsageOutput{
		{
			NextToken: aws.String("page-2"),
			FreeTierUsages: []types.FreeTierUsage{
				row("AWSLambda", "Lambda-Requests", "Requests", 100.25, 200.5, 1000000),
				row("AmazonDynamoDB", "ReadCapacityUnit-Hrs", "RCU-Hours", 5, 5, 25),
			},
		},
		{
			FreeTierUsages: []types.FreeTierUsage{
				row("AWSLambda", "Lambda-GB-Second", "GB-Second", 10.5, 20.25, 400000),
			},
		},
	}}
	p, err := New(api, fakeStates{}, testConfig(), fixedClock(now))
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := p.Usage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if api.calls != 2 || api.tokens[0] != nil || api.tokens[1] == nil || *api.tokens[1] != "page-2" {
		t.Fatalf("calls = %d, tokens = %v", api.calls, api.tokens)
	}
	if snapshot.Period != "M#2026-03" || !snapshot.SampledAt.Equal(now) {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	for resource, want := range map[string]int64{"lambda_requests": 101, "lambda_gb_seconds": 11} {
		if snapshot.Actual[resource] != want {
			t.Errorf("actual[%s] = %d, want %d", resource, snapshot.Actual[resource], want)
		}
	}
	if snapshot.Forecast["lambda_requests"] != 201 || snapshot.Forecast["lambda_gb_seconds"] != 21 {
		t.Errorf("forecast = %v", snapshot.Forecast)
	}
	if snapshot.Limits["lambda_requests"] != 1000000 || snapshot.Limits["lambda_gb_seconds"] != 400000 {
		t.Errorf("limits = %v", snapshot.Limits)
	}
	if len(snapshot.Actual) != 2 {
		t.Errorf("unmapped rows leaked: %v", snapshot.Actual)
	}
}

func TestUsageSumsDuplicateRowsAndRejectsConflictingLimits(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		rows    []types.FreeTierUsage
		want    int64
		wantErr bool
	}{
		{"summed", []types.FreeTierUsage{
			row("AWSLambda", "Lambda-Requests", "Requests", 1, 2, 1000000),
			row("AWSLambda", "Lambda-Requests", "Requests", 2, 3, 1000000),
		}, 3, false},
		{"conflicting limits", []types.FreeTierUsage{
			row("AWSLambda", "Lambda-Requests", "Requests", 1, 2, 1000000),
			row("AWSLambda", "Lambda-Requests", "Requests", 2, 3, 999),
		}, 0, true},
		{"other unit ignored", []types.FreeTierUsage{
			row("AWSLambda", "Lambda-Requests", "Requests", 1, 2, 1000000),
			row("AWSLambda", "Lambda-Requests", "Count", 900, 900, 1000000),
		}, 1, false},
		{"negative amount", []types.FreeTierUsage{
			row("AWSLambda", "Lambda-Requests", "Requests", -1, 2, 1000000),
		}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			cfg.Mappings = cfg.Mappings[:1]
			rows := append([]types.FreeTierUsage{row("AWSLambda", "Lambda-GB-Second", "GB-Second", 0, 0, 400000)}, tc.rows...)
			api := &fakeAPI{pages: []*sdk.GetFreeTierUsageOutput{{FreeTierUsages: rows}}}
			p, err := New(api, fakeStates{}, cfg, fixedClock(now))
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := p.Usage(t.Context())
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
			if err == nil && snapshot.Actual["lambda_requests"] != tc.want {
				t.Fatalf("actual = %v, want %d", snapshot.Actual, tc.want)
			}
		})
	}
}

func TestUsageErrors(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	throttled := &types.ThrottlingException{Message: aws.String("slow down")}
	for _, tc := range []struct {
		name   string
		api    *fakeAPI
		states fakeStates
		cfg    Config
	}{
		{"throttling", &fakeAPI{err: throttled}, fakeStates{}, testConfig()},
		{"page bound", &fakeAPI{pages: []*sdk.GetFreeTierUsageOutput{{NextToken: aws.String("more")}}}, fakeStates{}, testConfig()},
		{"missing row", &fakeAPI{pages: []*sdk.GetFreeTierUsageOutput{{}}}, fakeStates{}, testConfig()},
		{"state unreadable", &fakeAPI{}, fakeStates{err: errors.New("ledger down")}, testConfig()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := New(tc.api, tc.states, tc.cfg, fixedClock(now))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.Usage(t.Context()); err == nil {
				t.Fatal("expected an error")
			} else if tc.api.err != nil && !errors.Is(err, tc.api.err) {
				t.Fatalf("error not wrapped: %v", err)
			}
			if tc.name == "page bound" && tc.api.calls != tc.cfg.MaxPages {
				t.Fatalf("calls = %d, want %d", tc.api.calls, tc.cfg.MaxPages)
			}
		})
	}
}

func TestUsageCallInterval(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	fresh := rg.UsageSnapshot{Period: "M#2026-03", SampledAt: now.Add(-time.Hour), Actual: rg.ResourceCost{"lambda_requests": 5}, Forecast: rg.ResourceCost{"lambda_requests": 5}, Limits: rg.ResourceCost{"lambda_requests": 1000000}}
	for _, tc := range []struct {
		name      string
		snapshot  rg.UsageSnapshot
		wantCalls int
	}{
		{"cold start within the interval", fresh, 0},
		{"interval elapsed", rg.UsageSnapshot{Period: fresh.Period, SampledAt: now.Add(-7 * time.Hour)}, 2},
		{"previous period", rg.UsageSnapshot{Period: "M#2026-02", SampledAt: now.Add(-time.Hour)}, 2},
		{"no snapshot", rg.UsageSnapshot{}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &fakeAPI{pages: []*sdk.GetFreeTierUsageOutput{
				{NextToken: aws.String("page-2"), FreeTierUsages: []types.FreeTierUsage{row("AWSLambda", "Lambda-Requests", "Requests", 1, 1, 1000000)}},
				{FreeTierUsages: []types.FreeTierUsage{row("AWSLambda", "Lambda-GB-Second", "GB-Second", 1, 1, 400000)}},
			}}
			p, err := New(api, fakeStates{state: rg.State{Snapshot: tc.snapshot}}, testConfig(), fixedClock(now))
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := p.Usage(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if api.calls != tc.wantCalls {
				t.Fatalf("calls = %d, want %d", api.calls, tc.wantCalls)
			}
			if tc.wantCalls == 0 && !snapshot.SampledAt.Equal(fresh.SampledAt) {
				t.Fatalf("stored snapshot not reused: %+v", snapshot)
			}
		})
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  Config
	}{
		{"no interval", Config{MaxPages: 1, PageSize: 10, Mappings: testConfig().Mappings}},
		{"no pages", Config{Interval: time.Hour, PageSize: 10, Mappings: testConfig().Mappings}},
		{"page size above the API limit", Config{Interval: time.Hour, MaxPages: 1, PageSize: 1001, Mappings: testConfig().Mappings}},
		{"no mappings", Config{Interval: time.Hour, MaxPages: 1, PageSize: 10}},
		{"incomplete mapping", Config{Interval: time.Hour, MaxPages: 1, PageSize: 10, Mappings: []Mapping{{Resource: "lambda_requests"}}}},
		{"duplicate mapping", Config{Interval: time.Hour, MaxPages: 1, PageSize: 10, Mappings: []Mapping{testConfig().Mappings[0], testConfig().Mappings[0]}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := New(&fakeAPI{}, fakeStates{}, tc.cfg, time.Now); err == nil {
				t.Fatal("accepted invalid config")
			}
		})
	}
}
