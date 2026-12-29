package main

import (
	"context"
	"fmt"
	"io"
	"math"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/univers42/jobRadar42/internal/config"
)

const (
	monthDays               = 31
	requestsPerHostSecond   = 2
	providerHosts           = 3
	governanceWritesPerTick = 8
	sourceRecordBytes       = 250
	readUnitBytes           = 8000
	logRetentionDays        = 7
	dynamoAllowanceUnits    = 25
	logAllowanceBytes       = 5_000_000_000
	defaultCutoffBasis      = 9000
)

type scenarioInput struct {
	name                  string
	users, companies      int
	high, medium          int
	normal, low           int
	tickSeconds           float64
	sourceReadUnits       int64
	writeRate             float64
	writeRateIsLowerBound bool
}

func scenarioInputs() []scenarioInput {
	return []scenarioInput{
		{name: "A", users: 1, companies: 100, high: 20, medium: 30, normal: 50, low: 0, tickSeconds: 2.5, sourceReadUnits: 3, writeRate: 0.24},
		{name: "B", users: 1, companies: 500, high: 40, medium: 110, normal: 250, low: 100, tickSeconds: 5, sourceReadUnits: 16, writeRate: 0.46},
		{name: "C", users: 100, companies: 1000, high: 60, medium: 240, normal: 500, low: 200, tickSeconds: 10, sourceReadUnits: 31, writeRate: 1},
		{name: "D", users: 1000, companies: 10000, high: 200, medium: 1800, normal: 5000, low: 3000, tickSeconds: 15, sourceReadUnits: 312, writeRate: 4, writeRateIsLowerBound: true},
	}
}

type estimateRow struct {
	resource  string
	value     float64
	allowance float64
	formula   string
}

type scenarioEstimate struct {
	name                       string
	users, companies           int
	ticks, hours, seconds      int64
	requestsPerHour            int64
	requestsPerMonth           int64
	acceptedRequests           int64
	requestCeiling             int64
	lambdaRequests             int64
	lambdaGBSeconds            int64
	requiredGBSeconds          int64
	schedulerInvocations       int64
	readUnits, writeUnits      int64
	readCapacityHours          int64
	writeCapacityHours         int64
	sourceReadUnits            int64
	requiredSourceRCU          float64
	writeRate                  float64
	writeRateIsLowerBound      bool
	writeUnitsPerMonth         int64
	baseWriteUnits             int64
	additionalWrites           int64
	sourceReadUnitsMonth       int64
	logBytes, retainedLogBytes int64
	rows                       []estimateRow
	shares                     map[string]float64
	over                       []string
}

func allowance(c config.Config, resource string) (int64, int, error) {
	for _, l := range c.Governor.Limits {
		if l.Resource == resource {
			if l.Limit <= 0 || l.Period != "month" {
				return 0, 0, fmt.Errorf("allowance for %s must be a positive monthly limit", resource)
			}
			basis := l.CutoffBasisPoints
			if basis == 0 {
				basis = defaultCutoffBasis
			}
			return l.Limit, basis, nil
		}
	}
	return 0, 0, fmt.Errorf("missing governor limit for %s", resource)
}

func computeEstimates(c config.Config) ([]scenarioEstimate, error) {
	if c.Tick.Interval <= 0 || c.Tick.Deadline <= 0 || c.AWS.MemoryMB <= 0 || c.AWS.LogLineBytes <= 0 || c.Storage.ReadUnits <= 0 || c.Storage.WriteUnits <= 0 {
		return nil, fmt.Errorf("estimate needs tick, memory, log and capacity settings")
	}
	requestLimit, requestCutoff, err := allowance(c, "lambda_requests")
	if err != nil {
		return nil, err
	}
	computeLimit, computeCutoff, err := allowance(c, "lambda_gb_seconds")
	if err != nil {
		return nil, err
	}
	schedulerLimit, schedulerCutoff, err := allowance(c, "scheduler_invocations")
	if err != nil {
		return nil, err
	}
	month := monthDays * 24 * time.Hour
	ticks := int64(month / c.Tick.Interval)
	if ticks <= 0 {
		return nil, fmt.Errorf("tick interval %s is longer than the modeled month", c.Tick.Interval)
	}
	hours := int64(monthDays * 24)
	seconds := hours * 3600
	usable := c.Tick.Deadline.Seconds()
	timeout := usable + 3
	memoryGB := float64(c.AWS.MemoryMB) / 1024
	perTickCeiling := int64(requestsPerHostSecond * providerHosts * usable)
	requestCeiling := perTickCeiling * ticks
	readMonthly := c.Storage.ReadUnits * seconds
	writeMonthly := c.Storage.WriteUnits * seconds
	logAllowance := float64(logAllowanceBytes)
	dynamoAllowance := float64(dynamoAllowanceUnits)
	cutoff := func(basis int) float64 { return float64(basis) / 10000 }

	var estimates []scenarioEstimate
	for _, in := range scenarioInputs() {
		rate := float64(12*in.high+3*in.medium+in.normal) + float64(in.low)/4
		e := scenarioEstimate{
			name: in.name, users: in.users, companies: in.companies,
			ticks: ticks, hours: hours, seconds: seconds,
			requestsPerHour: int64(math.Round(rate)), requestsPerMonth: int64(math.Round(rate)) * hours,
			requestCeiling: requestCeiling,
			lambdaRequests: ticks, schedulerInvocations: ticks,
			readUnits: c.Storage.ReadUnits, writeUnits: c.Storage.WriteUnits,
			readCapacityHours: c.Storage.ReadUnits * hours, writeCapacityHours: c.Storage.WriteUnits * hours,
			sourceReadUnits: in.sourceReadUnits, requiredSourceRCU: float64(in.sourceReadUnits) / usable,
			writeRate: in.writeRate, writeRateIsLowerBound: in.writeRateIsLowerBound,
			sourceReadUnitsMonth: in.sourceReadUnits * ticks,
			logBytes:             ticks * c.AWS.LogLineBytes,
			retainedLogBytes:     logRetentionDays * 1440 * c.AWS.LogLineBytes,
			shares:               map[string]float64{},
		}
		e.acceptedRequests = min(e.requestsPerMonth, requestCeiling)
		cappedSeconds := float64(ticks) * math.Min(in.tickSeconds, timeout)
		e.lambdaGBSeconds = int64(math.Round(cappedSeconds * memoryGB))
		fullCoverage := float64(e.requestsPerMonth) / (requestsPerHostSecond * providerHosts) * memoryGB
		e.requiredGBSeconds = max(e.lambdaGBSeconds, int64(math.Round(fullCoverage)))
		e.writeUnitsPerMonth = int64(math.Round(in.writeRate * float64(seconds)))
		e.baseWriteUnits = governanceWritesPerTick*ticks + e.requestsPerMonth
		e.additionalWrites = e.writeUnitsPerMonth - e.baseWriteUnits
		e.rows = []estimateRow{
			{"lambda_requests", float64(ticks), float64(requestLimit), "T x 1"},
			{"lambda_gb_seconds", float64(e.lambdaGBSeconds), float64(computeLimit), "T x min(t, timeout) x memory"},
			{"lambda_gb_seconds_required", float64(e.requiredGBSeconds), float64(computeLimit), "max(capped, P / 6 x memory)"},
			{"scheduler_invocations", float64(ticks), float64(schedulerLimit), "T x 1 schedule x 1 attempt"},
			{"dynamodb_read_units", float64(e.readUnits), dynamoAllowance, "provisioned RCU"},
			{"dynamodb_read_capacity_hours", float64(e.readCapacityHours), dynamoAllowance * float64(hours), "RCU x H"},
			{"dynamodb_write_units", float64(e.writeUnits), dynamoAllowance, "provisioned WCU"},
			{"dynamodb_write_capacity_hours", float64(e.writeCapacityHours), dynamoAllowance * float64(hours), "WCU x H"},
			{"dynamodb_source_rcu_required", e.requiredSourceRCU, dynamoAllowance, "source read units / usable seconds"},
			{"dynamodb_source_read_units_month", float64(e.sourceReadUnitsMonth), float64(readMonthly), "source read units x T"},
			{"dynamodb_write_rate_required", in.writeRate, float64(e.writeUnits), "average WCU/s / provisioned WCU"},
			{"dynamodb_write_units_month", float64(e.writeUnitsPerMonth), float64(writeMonthly), "WCU/s x S"},
			{"log_bytes", float64(e.logBytes), logAllowance, "T x log line bytes"},
			{"log_bytes_retained", float64(e.retainedLogBytes), logAllowance, "7 x 1440 x log line bytes"},
		}
		for _, row := range e.rows {
			e.shares[row.resource] = row.value / row.allowance * 100
		}
		for _, check := range []struct {
			resource string
			value    float64
			limit    float64
			basis    int
		}{
			{"lambda_requests", float64(ticks), float64(requestLimit), requestCutoff},
			{"lambda_gb_seconds_required", float64(e.requiredGBSeconds), float64(computeLimit), computeCutoff},
			{"scheduler_invocations", float64(ticks), float64(schedulerLimit), schedulerCutoff},
			{"dynamodb_read_units", max(float64(e.readUnits), e.requiredSourceRCU), dynamoAllowance, defaultCutoffBasis},
			{"dynamodb_write_units", float64(e.writeUnits), dynamoAllowance, defaultCutoffBasis},
			{"log_bytes", float64(e.logBytes), logAllowance, defaultCutoffBasis},
		} {
			if ceiling := check.limit * cutoff(check.basis); check.value > ceiling {
				e.over = append(e.over, fmt.Sprintf("%s %s > %s", check.resource, number(check.value), number(ceiling)))
			}
		}
		estimates = append(estimates, e)
	}
	return estimates, nil
}

func number(v float64) string {
	if v == math.Trunc(v) {
		return fmt.Sprintf("%d", int64(v))
	}
	return strings.TrimRight(fmt.Sprintf("%.4f", v), "0")
}

func printEstimates(out io.Writer, estimates []scenarioEstimate) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	var writeErr error
	printf := func(format string, args ...any) {
		if writeErr != nil {
			return
		}
		_, writeErr = fmt.Fprintf(w, format, args...)
	}
	for _, e := range estimates {
		printf("Scenario %s: %d user(s), %d companies\n", e.name, e.users, e.companies)
		printf("  T = %d x 24 x 60 = %d ticks, H = %d hours, S = %d seconds\n", monthDays, e.ticks, e.hours, e.seconds)
		printf("  board requests = %d/hour, %d/month, accepted %d/month, ceiling %d/month\n", e.requestsPerHour, e.requestsPerMonth, e.acceptedRequests, e.requestCeiling)
		printf("  writes = %d base + %d additional = %d/month%s\n", e.baseWriteUnits, e.additionalWrites, e.writeUnitsPerMonth, lowerBound(e.writeRateIsLowerBound))
		printf("  resource\tvalue\tallowance\tshare\tformula\n")
		for _, row := range e.rows {
			printf("  %s\t%s\t%s\t%.3f%%\t%s\n", row.resource, number(row.value), number(row.allowance), e.shares[row.resource], row.formula)
		}
		if len(e.over) == 0 {
			printf("  cutoff: within\n")
		} else {
			printf("  cutoff: exceeded: %s\n", strings.Join(e.over, "; "))
		}
	}
	if writeErr != nil {
		return fmt.Errorf("estimate output: %w", writeErr)
	}
	if err := w.Flush(); err != nil {
		return fmt.Errorf("estimate output: %w", err)
	}
	return nil
}

func lowerBound(b bool) string {
	if b {
		return " (lower bound, peak unknown)"
	}
	return ""
}

func estimate(ctx context.Context, c config.Config, out io.Writer, allowOver bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	estimates, err := computeEstimates(c)
	if err != nil {
		return err
	}
	if err := printEstimates(out, estimates); err != nil {
		return err
	}
	var over []string
	for _, e := range estimates {
		for _, reason := range e.over {
			over = append(over, "scenario "+e.name+": "+reason)
		}
	}
	if len(over) > 0 && !allowOver {
		return fmt.Errorf("above the safety cutoff: %s", strings.Join(over, "; "))
	}
	return nil
}
