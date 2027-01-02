package dynamodb

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/LESdylan/automate/internal/domain"
	"github.com/LESdylan/automate/internal/domain/applications"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/domain/tasks"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

type item = map[string]types.AttributeValue
type key struct{ pk, sk string }

func (k key) item() item { return item{"PK": str(k.pk), "SK": str(k.sk)} }

func str(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }

func num(v int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(v, 10)}
}

func stringAttr(row item, name string) string {
	if v, ok := row[name].(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}

func integer(a types.AttributeValue) (int64, error) {
	v, ok := a.(*types.AttributeValueMemberN)
	if !ok {
		return 0, errors.New("expected numeric attribute")
	}
	n, err := strconv.ParseInt(v.Value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("read number: %w", err)
	}
	return n, nil
}

const layout = "20060102150405.000000000"

func stamp(at time.Time) string { return at.UTC().Format(layout) }

func jobKey(id string) key { return key{"JOB#" + id, "META"} }

func memberKey(m sources.Membership) key { return key{"SRC#" + m.SourceID, "J#" + m.ExternalID} }

func jobMemberKey(m sources.Membership) key {
	return key{"JOB#" + m.JobID, "M#" + m.SourceID + "#" + m.ExternalID}
}

func dedupKey(k jobs.DedupKey) key { return key{"DEDUP#" + k.Kind + "#" + k.Hash, k.JobID} }

func userKey(id, sk string) key { return key{"USER#" + id, sk} }

func outboxKey(at time.Time, id string) key { return key{"OUTBOX", stamp(at) + "#" + id} }

func leaseKey(name string) key { return key{"SYS", "LEASE#" + name} }

func ledgerKey(day time.Time) key {
	return key{day.UTC().Format("LEDGER#2006-01"), day.UTC().Format(time.DateOnly)}
}

func expires(value any) *time.Time {
	switch v := value.(type) {
	case *jobs.Job:
		if v.ExpiredAt != nil {
			end := v.ExpiredAt.Add(90 * 24 * time.Hour)
			if v.ExpiresAt == nil || end.Before(*v.ExpiresAt) {
				return &end
			}
		}
		return v.ExpiresAt
	case *sources.Membership:
		if v.EndedAt != nil {
			return new(v.EndedAt.Add(90 * 24 * time.Hour))
		}
	case *candidates.NotificationOutbox:
		return &v.ExpiresAt
	case *events.Envelope:
		return v.ExpiresAt
	case *rg.Reservation:
		if v.SettledAt != nil {
			return new(v.SettledAt.Add(7 * 24 * time.Hour))
		}
	case *tasks.Task:
		return &v.ExpiresAt
	}
	return nil
}

type verdicts map[string]candidates.Verdict

type verdict struct {
	Result   string  `json:"r,omitempty"`
	Score    float64 `json:"s,omitempty"`
	Evidence *string `json:"e,omitempty"`
}

func (v verdicts) MarshalJSON() ([]byte, error) {
	compact := make(map[string]verdict, len(v))
	for name, d := range v {
		var result string
		switch d.Result {
		case candidates.Compatible:
			result = "+"
		case candidates.Incompatible:
			result = "-"
		case candidates.Unknown:
		default:
			return nil, fmt.Errorf("invalid verdict %q", d.Result)
		}
		compact[name] = verdict{Result: result, Score: d.Score, Evidence: d.Evidence}
	}
	return json.Marshal(compact)
}

func (v *verdicts) UnmarshalJSON(data []byte) error {
	var compact map[string]verdict
	if err := json.Unmarshal(data, &compact); err != nil {
		return fmt.Errorf("decode verdicts: %w", err)
	}
	*v = make(verdicts, len(compact))
	for name, d := range compact {
		result := candidates.Unknown
		switch d.Result {
		case "+":
			result = candidates.Compatible
		case "-":
			result = candidates.Incompatible
		case "":
		default:
			return fmt.Errorf("invalid stored verdict %q", d.Result)
		}
		(*v)[name] = candidates.Verdict{Result: result, Score: d.Score, Evidence: d.Evidence}
	}
	return nil
}

type fields map[string]any

func attributes(value any) (fields, *int64, error) {
	switch v := value.(type) {
	case *sources.Source:
		return fields{"c": &v.CompanyID, "n": &v.CompanyName, "p": &v.Provider, "t": &v.Token, "h": &v.Host, "u": &v.BoardURL, "g": &v.GeographicCoverage,
			"e": &v.Enabled, "r": &v.Priority, "s": &v.State, "a": &v.AccessRestrictions, "ls": &v.LastSuccessfulAt, "la": &v.LastAttemptedAt, "ns": &v.NextScheduledAt,
			"i": &v.PollingInterval, "f": &v.FailureCount, "jr": &v.RelevantJobRate, "pf": &v.PublicationFrequency, "rl": &v.Reliability, "ra": &v.RankedAt,
			"cd": &v.CooldownUntil, "b": &v.BaselineComplete, "sp": &v.SyncPending, "ca": &v.Cache, "rm": &v.RematchAfter}, &v.Version, nil
	case *sources.Company:
		return fields{"n": &v.Name, "c": &v.Countries, "r": &v.Restrictions}, &v.Version, nil
	case *sources.Membership:
		return fields{"j": &v.JobID, "h": &v.ContentHash, "s": &v.State, "a": &v.AliasOf, "e": &v.EndedAt, "p": &v.PendingMatch, "q": &v.Silent}, &v.Version, nil
	case *jobs.Job:
		return fields{"x": &v.ExternalID, "s": &v.SourceID, "c": &v.CompanyID, "n": &v.CompanyName, "u": &v.OriginalApplicationURL, "cu": &v.CanonicalURL,
			"t": &v.Title, "e": &v.Excerpt, "rs": &v.RequiredSkills, "ps": &v.PreferredSkills, "mn": &v.ExperienceMinYears, "mx": &v.ExperienceMaxYears,
			"sn": &v.Seniority, "et": &v.EmploymentType, "ct": &v.Category, "l": &v.Languages, "lo": &v.Location, "co": &v.Country, "rp": &v.RemotePolicy,
			"rl": &v.RelocationSupport, "re": &v.RemoteEligibilityRestrictions, "pay": &v.Salary, "p": &v.PublishedAt, "pu": &v.ProviderUpdatedAt,
			"f": &v.FirstObservedAt, "o": &v.LastObservedAt, "a": &v.LastUpdatedAt, "h": &v.ContentHash, "st": &v.Status, "ed": &v.ExpiredAt,
			"ex": &v.ExpiresAt, "ro": &v.RepostOf, "du": &v.PossibleDuplicateOf}, &v.Version, nil
	case *jobs.DedupKey:
		return nil, &v.Version, nil
	case *candidates.User:
		return fields{"t": &v.TelegramUserID, "c": &v.ChatID, "e": &v.Enabled}, &v.Version, nil
	case *candidates.CandidateProfile:
		return fields{"c": &v.Categories, "t": &v.Titles, "s": &v.Skills, "e": &v.ExperienceYears, "sn": &v.Seniority, "l": &v.Languages,
			"co": &v.Countries, "r": &v.RemoteEligibility, "a": &v.AcceptedSeniorityLevels, "sa": &v.SkillAliases, "k": &v.ChatKeys}, &v.Version, nil
	case *candidates.UserPreferences:
		return fields{"c": &v.CompanyIDs, "e": &v.EmploymentTypes, "l": &v.Locations, "r": &v.RemotePolicies, "h": &v.HardDimensions, "w": &v.Weights,
			"t": &v.Threshold, "a": &v.AlertsEnabled, "xc": &v.ExcludedCompanyIDs, "xt": &v.ExcludedTitleKeywords, "ar": &v.AcceptsRelocation, "k": &v.ChatKeys}, &v.Version, nil
	case *candidates.JobMatch:
		return fields{"h": &v.JobHash, "pv": &v.ProfileVersion, "wv": &v.PreferencesVersion, "d": (*verdicts)(&v.Verdicts), "s": &v.Score, "r": &v.Rejected,
			"e": &v.Explanation, "ms": &v.MatchedSkills, "xs": &v.MissingSkills, "i": &v.IntentID, "n": &v.Notification}, &v.Version, nil
	case *applications.Application:
		return fields{"s": &v.State, "t": &v.ChangedAt, "h": &v.History}, &v.Version, nil
	case *candidates.UserFeedback:
		return fields{"p": &v.Preference, "t": &v.ChangedAt, "a": &v.ActionID}, &v.Version, nil
	case *candidates.NotificationOutbox:
		return fields{"u": &v.UserID, "j": &v.JobID, "k": &v.MatchKey, "a": &v.Attempts, "s": &v.DispatchState, "p": &v.Payload, "x": &v.ExpiresAt}, &v.Version, nil
	case *events.Envelope:
		return fields{"t": &v.Type, "sv": &v.SchemaVersion, "o": &v.OccurredAt, "c": &v.CorrelationID, "u": &v.UserID, "i": &v.IdempotencyKey, "p": &v.Payload, "x": &v.ExpiresAt}, nil, nil
	case *stateRecord:
		return fields{"p": &v.Paused, "m": &v.ManualPause, "r": &v.Reason, "a": &v.Actor, "t": &v.ChangedAt, "o": &v.Mode, "s": &v.MarginSince,
			"n": &v.NoticeVersion, "c": &v.EventCount, "h": &v.HostCooldowns, "l": &v.lost, "z": &v.latest, "x": &v.nextExpiry}, &v.Version, nil
	case *domain.SchedulerLease:
		return fields{"o": &v.Owner, "f": &v.Fence, "a": &v.AcquiredAt, "u": &v.ValidUntil}, &v.Version, nil
	case *domain.Cursor:
		return fields{"a": &v.After}, &v.Version, nil
	case *domain.TelegramOffset:
		return fields{"n": &v.NextUpdateID}, &v.Version, nil
	case *rg.State:
		return fields{"m": &v.Mode, "r": &v.Reason, "s": &v.MarginSince, "p": &v.Pause, "u": &v.Snapshot, "o": &v.OpenedPeriods, "l": &v.LastActedAt, "d": &v.LatestLedgerDay, "c": &v.LastRecovery}, &v.Version, nil
	case *rg.Reservation:
		return fields{"p": &v.Periods, "r": &v.Reserved, "a": &v.Actual, "s": &v.State, "u": &v.ValidUntil, "b": &v.StartedAt, "t": &v.SettledAt, "e": &v.Emergency, "x": &v.StartBlocked}, nil, nil
	case *ledgerDay:
		return fields{"t": &v.totals, "b": &v.legacy, "h": &v.hours}, &v.version, nil
	case *tasks.Task:
		return fields{"r": &v.Recipe, "u": &v.UserID, "j": &v.JobID, "s": &v.State, "a": &v.Attempts,
			"p": &v.PartsSent, "f": &v.Failed, "rs": &v.Result, "t": &v.Tool,
			"ca": &v.CreatedAt, "ua": &v.UpdatedAt, "ex": &v.ExpiresAt}, &v.Version, nil
	}
	return nil, nil, fmt.Errorf("unknown item %T", value)
}

func identity(k key, value any) error {
	user := strings.TrimPrefix(k.pk, "USER#")
	switch v := value.(type) {
	case *sources.Source:
		v.SourceID = k.sk
	case *sources.Company:
		v.CompanyID = strings.TrimPrefix(k.pk, "CO#")
	case *sources.Membership:
		if strings.HasPrefix(k.pk, "JOB#") {
			v.JobID = strings.TrimPrefix(k.pk, "JOB#")
			v.SourceID, v.ExternalID, _ = strings.Cut(strings.TrimPrefix(k.sk, "M#"), "#")
		} else {
			v.SourceID, v.ExternalID = strings.TrimPrefix(k.pk, "SRC#"), strings.TrimPrefix(k.sk, "J#")
		}
	case *jobs.Job:
		v.JobID = strings.TrimPrefix(k.pk, "JOB#")
	case *jobs.DedupKey:
		v.Kind, v.Hash, _ = strings.Cut(strings.TrimPrefix(k.pk, "DEDUP#"), "#")
		v.JobID = k.sk
	case *candidates.User:
		v.UserID = user
	case *candidates.CandidateProfile:
		v.UserID = user
	case *candidates.UserPreferences:
		v.UserID = user
	case *candidates.JobMatch:
		t, id, _ := strings.Cut(strings.TrimPrefix(k.sk, "MATCH#"), "#")
		raw := []byte(t)
		for i, c := range raw {
			if c >= '0' && c <= '9' {
				raw[i] = '9' - (c - '0')
			}
		}
		at, err := time.Parse(layout, string(raw))
		if err != nil {
			return fmt.Errorf("read match key: %w", err)
		}
		v.UserID, v.JobID, v.MatchedAt = user, id, at
	case *applications.Application:
		v.UserID, v.JobID = user, strings.TrimPrefix(k.sk, "APP#")
	case *candidates.UserFeedback:
		v.UserID, v.JobID = user, strings.TrimPrefix(k.sk, "FB#")
	case *candidates.NotificationOutbox:
		t, id, _ := strings.Cut(k.sk, "#")
		at, err := time.Parse(layout, t)
		if err != nil {
			return fmt.Errorf("read outbox key: %w", err)
		}
		v.ID, v.DueAt = id, at
	case *events.Envelope:
		v.ID = k.sk
	case *domain.SchedulerLease:
		v.Name = strings.TrimPrefix(k.sk, "LEASE#")
	case *domain.Cursor:
		v.Consumer = strings.TrimPrefix(k.sk, "CURSOR#")
	case *rg.Reservation:
		v.ID = k.sk
	case *tasks.Task:
		v.TaskID = k.sk
	}
	return nil
}

func encode(k key, value any, version int64) (item, error) {
	row := k.item()
	row["v"] = num(version)
	if ttl := expires(value); ttl != nil {
		row["ttl"] = num(ttl.Unix())
	}
	attrs, _, err := attributes(value)
	if err != nil {
		return nil, err
	}
	for name, ptr := range attrs {
		field := reflect.ValueOf(ptr).Elem()
		if field.IsZero() {
			continue
		}
		switch field.Kind() {
		case reflect.String:
			row[name] = str(field.String())
		case reflect.Int64:
			row[name] = num(field.Int())
		case reflect.Bool:
			row[name] = &types.AttributeValueMemberBOOL{Value: field.Bool()}
		default:
			if payload, ok := ptr.(*json.RawMessage); ok {
				row[name] = &types.AttributeValueMemberB{Value: *payload}
				continue
			}
			data, err := json.Marshal(ptr)
			if err != nil {
				return nil, fmt.Errorf("encode %T.%s: %w", value, name, err)
			}
			row[name] = &types.AttributeValueMemberB{Value: data}
		}
	}
	return row, nil
}

func decodeAttr(field reflect.Value, ptr any, a types.AttributeValue, value any, name string) error {
	switch x := a.(type) {
	case *types.AttributeValueMemberS:
		if field.Kind() != reflect.String {
			return fmt.Errorf("unexpected string %s", name)
		}
		field.SetString(x.Value)
	case *types.AttributeValueMemberN:
		n, err := integer(x)
		if err != nil {
			return err
		}
		if field.Kind() != reflect.Int64 {
			return fmt.Errorf("unexpected number %s", name)
		}
		field.SetInt(n)
	case *types.AttributeValueMemberBOOL:
		if field.Kind() != reflect.Bool {
			return fmt.Errorf("unexpected boolean %s", name)
		}
		field.SetBool(x.Value)
	case *types.AttributeValueMemberB:
		if payload, ok := ptr.(*json.RawMessage); ok {
			*payload = x.Value
			return nil
		}
		if err := json.Unmarshal(x.Value, ptr); err != nil {
			return fmt.Errorf("decode %T.%s: %w", value, name, err)
		}
	default:
		return fmt.Errorf("invalid %T.%s", value, name)
	}
	return nil
}

func decode(row item, value any) error {
	attrs, version, err := attributes(value)
	if err != nil {
		return err
	}
	n, err := integer(row["v"])
	if err != nil {
		return fmt.Errorf("decode version: %w", err)
	}
	if n <= 0 {
		return errors.New("invalid stored version")
	}
	if version != nil {
		*version = n
	}
	for name, ptr := range attrs {
		a, ok := row[name]
		if !ok {
			continue
		}
		if err := decodeAttr(reflect.ValueOf(ptr).Elem(), ptr, a, value, name); err != nil {
			return err
		}
	}
	return identity(key{stringAttr(row, "PK"), stringAttr(row, "SK")}, value)
}
