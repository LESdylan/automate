package automation

import (
	"context"
	"fmt"

	"github.com/LESdylan/automate/internal/domain"
	"github.com/LESdylan/automate/internal/domain/applications"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

func (s *Service) Health(ctx context.Context) (Health, error) {
	mode, err := s.deps.Governor.GetOperatingMode(ctx)
	if err != nil {
		mode = rg.Paused
	}
	pause, _ := s.deps.Governor.PauseState(ctx)
	return Health{Status: "ok", Paused: pause.Paused || mode == rg.Paused, Mode: string(mode)}, nil
}

func classOf(class string) string {
	switch class {
	case "billing", "billing_quota":
		return "billing_quota"
	case "service", "service_limit":
		return "service_limit"
	case "local", "local_limit":
		return "local_limit"
	case "external_api", "external_api_limit":
		return "external_api_limit"
	default:
		return "application_limit"
	}
}

func ceiling(limit int64, basisPoints int) int64 {
	return limit/10000*int64(basisPoints) + limit%10000*int64(basisPoints)/10000
}

func (s *Service) Status(ctx context.Context) (StatusReport, error) {
	value, err := s.counted(ctx, rg.ResourceCost{ResourceReads: 1}, true, func(ctx context.Context) (any, rg.ResourceCost, error) {
		usage, err := s.deps.Governor.GetUsage(ctx)
		if err != nil {
			return StatusReport{}, rg.ResourceCost{ResourceReads: 1}, fmt.Errorf("read usage: %w", err)
		}
		pause, err := s.deps.Governor.PauseState(ctx)
		if err != nil {
			return StatusReport{}, rg.ResourceCost{ResourceReads: 1}, fmt.Errorf("read pause: %w", err)
		}
		report := StatusReport{
			Mode: string(usage.Mode), Paused: pause.Paused || usage.Mode == rg.Paused, ManualPause: pause.Manual,
			Resources: s.resourceStatuses(usage),
		}
		applyPauseMetadata(&report, pause)
		return report, rg.ResourceCost{ResourceReads: 1}, nil
	})
	if err != nil {
		return StatusReport{}, err
	}
	return value.(StatusReport), nil
}

func applyPauseMetadata(report *StatusReport, pause rg.PauseState) {
	if pause.Reason != "" {
		report.Reason = new(clip(pause.Reason, 512))
	}
	if pause.Actor != "" {
		report.Actor = new(clip(pause.Actor, 128))
	}
	if !pause.ChangedAt.IsZero() {
		report.ChangedAt = new(pause.ChangedAt.UTC())
	}
}

func (s *Service) resourceStatuses(usage rg.UsageReport) []ResourceStatus {
	out := make([]ResourceStatus, 0, len(s.cfg.Limits))
	for _, l := range s.cfg.Limits {
		cutoffBP, emergencyBP := l.CutoffBasisPoints, l.EmergencyBasisPoints
		if cutoffBP == 0 {
			cutoffBP = 9000
		}
		if emergencyBP == 0 {
			emergencyBP = 9500
		}
		used, claimed := usage.Used[l.Resource], usage.Claimed[l.Resource]
		forecast := max(usage.Projected[l.Resource], 0)
		utilization := float64(0)
		if l.Limit > 0 {
			utilization = 100 * float64(used) / float64(l.Limit)
		}
		out = append(out, ResourceStatus{
			Name: l.Resource, Unit: domain.ResourceUnit(l.Resource), Period: l.Period, Class: classOf(l.Class),
			Limit: l.Limit, Cutoff: ceiling(l.Limit, cutoffBP), EmergencyCutoff: ceiling(l.Limit, emergencyBP),
			Used: used, Claimed: claimed, Utilization: utilization, Forecast: forecast,
		})
	}
	return out
}

func (s *Service) Matches(ctx context.Context, userID, after string, limit int) (MatchPage, error) {
	if err := validLimit(limit); err != nil {
		return MatchPage{}, err
	}
	if err := validCursor(after); err != nil {
		return MatchPage{}, err
	}
	userID, err := s.scope(userID)
	if err != nil {
		return MatchPage{}, err
	}
	value, err := s.counted(ctx, rg.ResourceCost{ResourceReads: int64(limit)}, true, func(ctx context.Context) (any, rg.ResourceCost, error) {
		page, err := s.deps.Matches.ListMatches(ctx, userID, limit, after)
		if err != nil {
			return MatchPage{}, rg.ResourceCost{}, fmt.Errorf("list matches: %w", err)
		}
		out := MatchPage{Matches: make([]Match, 0, len(page.Items))}
		for _, m := range page.Items {
			out.Matches = append(out.Matches, matchOf(m))
		}
		if page.Cursor != "" {
			out.NextCursor = new(page.Cursor)
		}
		return out, rg.ResourceCost{ResourceReads: readUnits(len(page.Items) * 512)}, nil
	})
	if err != nil {
		return MatchPage{}, err
	}
	return value.(MatchPage), nil
}

func validApplicationState(state string) bool {
	if state == "" {
		return true
	}
	for _, s := range applicationStates {
		if state == s {
			return true
		}
	}
	return false
}

func (s *Service) Applications(ctx context.Context, q ApplicationQuery) (ApplicationPage, error) {
	if err := validLimit(q.Limit); err != nil {
		return ApplicationPage{}, err
	}
	if err := validCursor(q.After); err != nil {
		return ApplicationPage{}, err
	}
	if !validApplicationState(q.State) {
		return ApplicationPage{}, invalid("state is not a known application state")
	}
	userID, err := s.scope(q.UserID)
	if err != nil {
		return ApplicationPage{}, err
	}
	value, err := s.counted(ctx, rg.ResourceCost{ResourceReads: int64(q.Limit)}, true, func(ctx context.Context) (any, rg.ResourceCost, error) {
		page, err := s.deps.Applications.ListApplications(ctx, userID, q.Limit, q.After)
		if err != nil {
			return ApplicationPage{}, rg.ResourceCost{}, fmt.Errorf("list applications: %w", err)
		}
		out := ApplicationPage{Applications: s.filterApplications(page.Items, q)}
		if page.Cursor != "" {
			out.NextCursor = new(page.Cursor)
		}
		return out, rg.ResourceCost{ResourceReads: readUnits(len(page.Items) * 512)}, nil
	})
	if err != nil {
		return ApplicationPage{}, err
	}
	return value.(ApplicationPage), nil
}

func (s *Service) filterApplications(items []applications.Application, q ApplicationQuery) []Application {
	out := make([]Application, 0, len(items))
	for _, a := range items {
		if q.State != "" && string(a.State) != q.State {
			continue
		}
		record := s.applicationOf(a)
		if q.NeedsAttention != nil && record.NeedsAttention != *q.NeedsAttention {
			continue
		}
		out = append(out, record)
	}
	return out
}
