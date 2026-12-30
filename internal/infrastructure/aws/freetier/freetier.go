package freetier

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/freetier"
	"github.com/aws/aws-sdk-go-v2/service/freetier/types"
)

type API interface {
	GetFreeTierUsage(context.Context, *sdk.GetFreeTierUsageInput, ...func(*sdk.Options)) (*sdk.GetFreeTierUsageOutput, error)
}

type StateReader interface {
	LoadState(context.Context) (rg.State, error)
}

type Mapping struct {
	Resource  string
	Service   string
	UsageType string
	Unit      string
}

type Config struct {
	Interval time.Duration
	MaxPages int
	PageSize int
	Mappings []Mapping
}

type Provider struct {
	api    API
	states StateReader
	cfg    Config
	now    func() time.Time
}

func New(api API, states StateReader, cfg Config, now func() time.Time) (*Provider, error) {
	if api == nil || states == nil || now == nil || cfg.Interval <= 0 || cfg.MaxPages <= 0 || cfg.PageSize <= 0 || cfg.PageSize > 1000 || len(cfg.Mappings) == 0 {
		return nil, errors.New("invalid free tier provider")
	}
	seen := make(map[string]bool, len(cfg.Mappings))
	for _, m := range cfg.Mappings {
		if strings.TrimSpace(m.Resource) == "" || strings.TrimSpace(m.Service) == "" || strings.TrimSpace(m.UsageType) == "" || strings.TrimSpace(m.Unit) == "" {
			return nil, errors.New("incomplete free tier mapping")
		}
		if seen[m.Resource] {
			return nil, fmt.Errorf("duplicate free tier mapping for %s", m.Resource)
		}
		seen[m.Resource] = true
	}
	return &Provider{api: api, states: states, cfg: cfg, now: now}, nil
}

func (p *Provider) Usage(ctx context.Context) (rg.UsageSnapshot, error) {
	now := p.now().UTC()
	state, err := p.states.LoadState(ctx)
	if err != nil {
		return rg.UsageSnapshot{}, fmt.Errorf("read usage state: %w", err)
	}
	period := now.Format("M#2006-01")
	last := state.Snapshot
	if last.Period == period && !last.SampledAt.IsZero() && now.Sub(last.SampledAt) < p.cfg.Interval {
		return last, nil
	}
	rows, err := p.collect(ctx)
	if err != nil {
		return rg.UsageSnapshot{}, err
	}
	snapshot := rg.UsageSnapshot{Period: period, SampledAt: now, Actual: rg.ResourceCost{}, Forecast: rg.ResourceCost{}, Limits: rg.ResourceCost{}}
	for _, m := range p.cfg.Mappings {
		actual, forecast, limit, err := aggregateMapping(m, rows)
		if err != nil {
			return rg.UsageSnapshot{}, err
		}
		snapshot.Actual[m.Resource] = int64(math.Ceil(actual))
		snapshot.Forecast[m.Resource] = int64(math.Ceil(forecast))
		snapshot.Limits[m.Resource] = int64(math.Ceil(limit))
	}
	return snapshot, nil
}

func aggregateMapping(m Mapping, rows []types.FreeTierUsage) (actual, forecast, limit float64, err error) {
	matched := 0
	for _, row := range rows {
		if aws.ToString(row.Service) != m.Service || aws.ToString(row.UsageType) != m.UsageType || aws.ToString(row.Unit) != m.Unit {
			continue
		}
		if row.ActualUsageAmount < 0 || row.ForecastedUsageAmount < 0 || row.Limit < 0 {
			return 0, 0, 0, fmt.Errorf("negative usage amount for %s", m.Resource)
		}
		if matched > 0 && row.Limit != limit {
			return 0, 0, 0, fmt.Errorf("conflicting limits for %s", m.Resource)
		}
		actual += row.ActualUsageAmount
		forecast += row.ForecastedUsageAmount
		limit = row.Limit
		matched++
	}
	if matched == 0 {
		return 0, 0, 0, fmt.Errorf("no usage row for %s (%s %s %s)", m.Resource, m.Service, m.UsageType, m.Unit)
	}
	return actual, forecast, limit, nil
}

func (p *Provider) collect(ctx context.Context) ([]types.FreeTierUsage, error) {
	if p.cfg.PageSize < 1 || p.cfg.PageSize > 1000 {
		return nil, fmt.Errorf("page size %d outside the API range", p.cfg.PageSize)
	}
	pageSize := int32(p.cfg.PageSize)
	var rows []types.FreeTierUsage
	var token *string
	for page := 0; page < p.cfg.MaxPages; page++ {
		out, err := p.api.GetFreeTierUsage(ctx, &sdk.GetFreeTierUsageInput{MaxResults: aws.Int32(pageSize), NextToken: token})
		if err != nil {
			return nil, fmt.Errorf("get free tier usage: %w", err)
		}
		rows = append(rows, out.FreeTierUsages...)
		if out.NextToken == nil || *out.NextToken == "" {
			return rows, nil
		}
		token = out.NextToken
	}
	return nil, fmt.Errorf("free tier usage exceeded %d pages", p.cfg.MaxPages)
}
