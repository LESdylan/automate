package resourcegovernor_test

import (
	"testing"
	"time"

	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func TestResourceModeAgreesWithTheGovernor(t *testing.T) {
	for _, tc := range []struct {
		held int64
		want rg.OperatingMode
	}{{0, rg.Normal}, {49, rg.Normal}, {50, rg.Optimized}, {70, rg.Restricted}, {80, rg.Critical}, {90, rg.Paused}} {
		f := setup(t)
		if tc.held > 0 {
			_, err := f.Reserve(f.Context, "load", rg.ResourceCost{"units": tc.held})
			check(t, err, nil)
		}
		usage, err := f.GetUsage(f.Context)
		check(t, err, nil)
		if usage.Mode != tc.want || usage.ResourceMode("units") != tc.want || usage.ResourceMode("attempts") != rg.Normal || usage.ResourceMode("missing") != rg.Normal {
			t.Fatalf("held %d: governor %s, resource %s, want %s", tc.held, usage.Mode, usage.ResourceMode("units"), tc.want)
		}
	}
}

func TestLimitsAreNormalizedCopies(t *testing.T) {
	f := setup(t)
	limits := f.Limits()
	if len(limits) != 2 || limits[0].Cutoff() != 90 || limits[0].EmergencyCutoff() != 95 {
		t.Fatalf("limits = %+v", limits)
	}
	at := time.Date(2026, 1, 31, 23, 0, 0, 0, time.FixedZone("west", -7200))
	if limits[0].PeriodKey(at) != "M#2026-02" || limits[1].PeriodKey(at) != "D#2026-02-01" {
		t.Fatalf("period keys = %s %s", limits[0].PeriodKey(at), limits[1].PeriodKey(at))
	}
	limits[0].Limit = 1
	if f.Limits()[0].Limit != 100 {
		t.Fatal("the policy was changed through the accessor")
	}
}
