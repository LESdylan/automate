package candidates

import (
	"math"
	"testing"
	"time"
)

func TestVerdict(t *testing.T) {
	for _, c := range []struct {
		result Result
		score  float64
		ok     bool
	}{
		{Compatible, 1, true},
		{Incompatible, 0, true},
		{Unknown, 0.5, true},
		{Unknown, 0, false},
		{"bad", 0, false},
		{Compatible, 1.1, false},
		{Compatible, math.NaN(), false},
		{Incompatible, -1, false},
	} {
		if ((Verdict{Result: c.result, Score: c.score}).Validate() == nil) != c.ok {
			t.Error(c)
		}
	}
}

func TestValidation(t *testing.T) {
	at := time.Unix(1, 0).UTC()
	for _, c := range []struct {
		entity interface{ Validate() error }
		ok     bool
	}{
		{User{UserID: "u", TelegramUserID: "t"}, true},
		{User{UserID: "u"}, false},
		{User{TelegramUserID: "t"}, false},
		{CandidateProfile{UserID: "u", ExperienceYears: new(0.0)}, true},
		{CandidateProfile{UserID: "u", Seniority: new("bad")}, false},
		{CandidateProfile{}, false},
		{UserPreferences{UserID: "u", EmploymentTypes: new([]string{"full_time"})}, true},
		{UserPreferences{UserID: "u", RemotePolicies: new([]string{"bad"})}, false},
		{UserPreferences{UserID: "u", HardDimensions: []string{"bad"}}, false},
		{UserPreferences{UserID: "u", CompanyIDs: []string{""}}, false},
		{JobMatch{UserID: "u", JobID: "j", MatchedAt: at, JobHash: "h", Verdicts: map[string]Verdict{"skills": {Result: Unknown, Score: 0.5}}}, true},
		{JobMatch{UserID: "u", JobID: "j", MatchedAt: at, JobHash: "h", Verdicts: map[string]Verdict{"skills": {Result: "bad"}}}, false},
		{UserFeedback{UserID: "u", JobID: "j", Preference: More, ChangedAt: at, ActionID: "a"}, true},
		{UserFeedback{UserID: "u", JobID: "j", Preference: "bad", ChangedAt: at, ActionID: "a"}, false},
		{Notification{}, false},
		{NotificationOutbox{}, false},
	} {
		if err := c.entity.Validate(); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c.entity, err)
		}
	}
}
