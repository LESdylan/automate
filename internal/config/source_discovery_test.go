package config

import (
	"strings"
	"testing"
)

func TestSourceDiscoveryDefaultsOff(t *testing.T) {
	c := Default()
	if c.SourceDiscovery.Enabled || c.SourceDiscovery.AutoActivate {
		t.Fatalf("source discovery must be off by default: %+v", c.SourceDiscovery)
	}
	if c.SourceDiscovery.MaxValidationsPerTick != 1 || c.SourceDiscovery.MaxIntakePerTick != 5 || c.SourceDiscovery.MaxPerDay != 20 || c.SourceDiscovery.MaxPending != 200 {
		t.Fatalf("defaults = %+v", c.SourceDiscovery)
	}
	for _, l := range c.Policy().Limits {
		if l.Resource == "source_validation_requests" {
			t.Fatal("the dedicated resource must not be declared while discovery is disabled")
		}
	}
}

func TestSourceDiscoveryPolicyAddsDedicatedResource(t *testing.T) {
	c := Default()
	c.SourceDiscovery.Enabled = true
	c.SourceDiscovery.MaxPerDay = 20
	found := false
	for _, l := range c.Policy().Limits {
		if l.Resource == "source_validation_requests" {
			found = true
			if l.Period != "day" || l.Limit != 20 {
				t.Fatalf("dedicated limit = %+v, want a daily limit of 20", l)
			}
		}
	}
	if !found {
		t.Fatal("enabled discovery must declare the dedicated daily resource")
	}
}

func TestSourceDiscoveryParse(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	data := `{"source_discovery":{"enabled":true,"auto_activate":true,"max_validations_per_tick":2,"max_intake_per_tick":7,"max_per_day":15,"max_pending":50,"candidate_files":["/tmp/a.txt","/tmp/b.txt"]},"telegram":{"allowed_user_ids":[42],"admin_user_ids":[42]}}`
	c, err := Parse(t.Context(), []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	d := c.SourceDiscovery
	if !d.Enabled || !d.AutoActivate || d.MaxValidationsPerTick != 2 || d.MaxIntakePerTick != 7 || d.MaxPerDay != 15 || d.MaxPending != 50 || len(d.CandidateFiles) != 2 {
		t.Fatalf("source discovery = %+v", d)
	}
	if len(c.Telegram.AdminUserIDs) != 1 || c.Telegram.AdminUserIDs[0] != 42 {
		t.Fatalf("admin ids = %+v", c.Telegram.AdminUserIDs)
	}
}

func TestSourceDiscoveryValidation(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{"valid auto activate", `{"source_discovery":{"enabled":true,"auto_activate":true}}`, true},
		{"valid with admin", `{"source_discovery":{"enabled":true},"telegram":{"allowed_user_ids":[42],"admin_user_ids":[42]}}`, true},
		{"zero validations", `{"source_discovery":{"max_validations_per_tick":0}}`, false},
		{"zero intake", `{"source_discovery":{"max_intake_per_tick":0}}`, false},
		{"zero daily", `{"source_discovery":{"max_per_day":0}}`, false},
		{"zero pending", `{"source_discovery":{"max_pending":0}}`, false},
		{"too many files", `{"source_discovery":{"candidate_files":["a","b","c","d","e","f"]}}`, false},
		{"five files", `{"source_discovery":{"candidate_files":["a","b","c","d","e"]}}`, true},
		{"empty file path", `{"source_discovery":{"candidate_files":[""]}}`, false},
		{"bad admin id", `{"telegram":{"admin_user_ids":[0]}}`, false},
		{"admin not in allowlist", `{"telegram":{"allowed_user_ids":[7],"admin_user_ids":[42]}}`, false},
		{"admin subset of allowlist", `{"telegram":{"allowed_user_ids":[7,42],"admin_user_ids":[42]}}`, true},
		{"nobody could approve", `{"source_discovery":{"enabled":true,"auto_activate":false}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(t.Context(), []byte(tc.data))
			if (err == nil) != tc.ok {
				t.Fatalf("ok = %v, want %v: %v", err == nil, tc.ok, err)
			}
		})
	}
}

func TestSourceDiscoveryApprovalMessages(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		name, data, want string
	}{
		{"nobody could approve", `{"source_discovery":{"enabled":true,"auto_activate":false}}`, "nobody could approve"},
		{"admin outside allowlist", `{"telegram":{"allowed_user_ids":[7],"admin_user_ids":[42]}}`, "subset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(t.Context(), []byte(tc.data))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want a message containing %q", err, tc.want)
			}
		})
	}
}
