package main

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"github.com/LESdylan/automate/internal/config"
)

func referenceConfig(t *testing.T) config.Config {
	t.Helper()
	t.Setenv("JOBRADAR_CONFIG", "")
	c, err := config.Load(t.Context(), "../../configs/jobradar.aws.json")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

type scenarioExpectation struct {
	name                  string
	requestsPerHour       int64
	requestsPerMonth      int64
	lambdaGBSeconds       int64
	requiredGBSeconds     int64
	sourceReadUnits       int64
	sourceRCU             float64
	writeUnitsPerMonth    int64
	additionalWrites      int64
	writeRateIsLowerBound bool
	over                  bool
}

func assertScenarioEstimate(t *testing.T, e scenarioEstimate, want scenarioExpectation) {
	t.Helper()
	assertScenarioBaseline(t, e, want.name)
	assertScenarioRates(t, e, want)
	assertScenarioShares(t, e, want.requiredGBSeconds)
}

func assertScenarioBaseline(t *testing.T, e scenarioEstimate, name string) {
	t.Helper()
	if e.name != name {
		t.Fatalf("scenario = %s", e.name)
	}
	if e.ticks != 44640 || e.hours != 744 || e.seconds != 2678400 {
		t.Fatalf("planning interval = %d %d %d", e.ticks, e.hours, e.seconds)
	}
	if e.lambdaRequests != 44640 || e.schedulerInvocations != 44640 {
		t.Fatalf("invocations = %d %d", e.lambdaRequests, e.schedulerInvocations)
	}
	if e.readCapacityHours != 7440 || e.writeCapacityHours != 11160 || e.readUnits != 10 || e.writeUnits != 15 {
		t.Fatalf("provisioned capacity = %+v", e)
	}
	if e.logBytes != 17856000 || e.retainedLogBytes != 4032000 {
		t.Fatalf("logs = %d %d", e.logBytes, e.retainedLogBytes)
	}
}

func assertScenarioRates(t *testing.T, e scenarioEstimate, want scenarioExpectation) {
	t.Helper()
	if e.requestsPerHour != want.requestsPerHour || e.requestsPerMonth != want.requestsPerMonth {
		t.Fatalf("board requests = %d %d", e.requestsPerHour, e.requestsPerMonth)
	}
	if e.lambdaGBSeconds != want.lambdaGBSeconds || e.requiredGBSeconds != want.requiredGBSeconds {
		t.Fatalf("gb-seconds = %d %d", e.lambdaGBSeconds, e.requiredGBSeconds)
	}
	if e.sourceReadUnits != want.sourceReadUnits || math.Abs(e.requiredSourceRCU-want.sourceRCU) > 1e-9 {
		t.Fatalf("source reads = %d %f", e.sourceReadUnits, e.requiredSourceRCU)
	}
	if e.writeUnitsPerMonth != want.writeUnitsPerMonth || e.writeRateIsLowerBound != want.writeRateIsLowerBound {
		t.Fatalf("writes = %d %v", e.writeUnitsPerMonth, e.writeRateIsLowerBound)
	}
	if e.additionalWrites != want.additionalWrites {
		t.Fatalf("additional writes = %d, want %d", e.additionalWrites, want.additionalWrites)
	}
	if (len(e.over) > 0) != want.over {
		t.Fatalf("over cutoff = %v, want %v", e.over, want.over)
	}
}

func assertScenarioShares(t *testing.T, e scenarioEstimate, requiredGBSeconds int64) {
	t.Helper()
	for resource, want := range map[string]float64{
		"lambda_requests":       4.464,
		"scheduler_invocations": 44640.0 / 14000000 * 100,
		"dynamodb_read_units":   40,
		"dynamodb_write_units":  60,
		"log_bytes":             17856000.0 / 5000000000 * 100,
	} {
		if math.Abs(e.shares[resource]-want) > 1e-9 {
			t.Errorf("share[%s] = %f, want %f", resource, e.shares[resource], want)
		}
	}
	if want := float64(requiredGBSeconds) / 400000 * 100; math.Abs(e.shares["lambda_gb_seconds_required"]-want) > 1e-9 {
		t.Errorf("required compute share = %f, want %f", e.shares["lambda_gb_seconds_required"], want)
	}
}

func TestEstimatorMatchesTheDocumentedTables(t *testing.T) {
	c := referenceConfig(t)
	estimates, err := computeEstimates(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(estimates) != 4 {
		t.Fatalf("scenarios = %d", len(estimates))
	}
	for _, tc := range []scenarioExpectation{
		{"A", 380, 282720, 27900, 27900, 3, 0.25, 642816, 2976, false, false},
		{"B", 1085, 807240, 55800, 55800, 16, 16.0 / 12, 1232064, 67704, false, false},
		{"C", 1990, 1480560, 111600, 111600, 31, 31.0 / 12, 2678400, 840720, false, false},
		{"D", 13550, 10081200, 167400, 420050, 312, 26, 10713600, 275280, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertScenarioEstimate(t, estimates[tc.name[0]-'A'], tc)
		})
	}
}

func TestEstimatorCutoff(t *testing.T) {
	c := referenceConfig(t)
	for _, tc := range []struct {
		name      string
		allowOver bool
		wantErr   bool
	}{
		{"default", false, true},
		{"allow-over", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := estimate(t.Context(), c, &out, tc.allowOver)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
			text := out.String()
			for _, want := range []string{"Scenario A", "Scenario B", "Scenario C", "Scenario D", "44640", "27900", "55800", "111600", "167400", "420050", "17856000", "7440", "11160"} {
				if !strings.Contains(text, want) {
					t.Errorf("output missing %s", want)
				}
			}
			if !strings.Contains(text, "lambda_gb_seconds_required") {
				t.Error("output does not name the breached resource")
			}
		})
	}
}

func TestEstimatorNeedsAllowances(t *testing.T) {
	c := referenceConfig(t)
	c.Governor.Limits = nil
	if _, err := computeEstimates(c); err == nil {
		t.Fatal("accepted a configuration without allowances")
	}
}

func TestEstimatorFollowsTheConfiguredDeployment(t *testing.T) {
	c := referenceConfig(t)
	c.AWS.MemoryMB = 512
	c.Tick.Deadline = 6e9
	c.Storage.ReadUnits, c.Storage.WriteUnits = 20, 20
	estimates, err := computeEstimates(c)
	if err != nil {
		t.Fatal(err)
	}
	a := estimates[0]
	if a.lambdaGBSeconds != 55800 {
		t.Fatalf("gb-seconds = %d, want 44640 x 2.5 x 0.5", a.lambdaGBSeconds)
	}
	if a.readCapacityHours != 14880 || a.writeCapacityHours != 14880 {
		t.Fatalf("capacity hours = %d %d", a.readCapacityHours, a.writeCapacityHours)
	}
	if a.requiredSourceRCU != 0.5 {
		t.Fatalf("source rcu = %f, want 3 / 6", a.requiredSourceRCU)
	}
}
