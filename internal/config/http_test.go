package config

import (
	"strings"
	"testing"
)

const apiLimits = `[
	{"resource":"scheduler_invocations","period":"month","class":"billing","limit":14000000,"cutoff_basis_points":9000},
	{"resource":"http_requests","period":"month","class":"application","limit":3214080,"cutoff_basis_points":9000},
	{"resource":"dynamodb_read_units","period":"month","class":"application","limit":26784000,"cutoff_basis_points":9000},
	{"resource":"dynamodb_write_units","period":"month","class":"application","limit":40176000,"cutoff_basis_points":9000}
]`

func TestAutomationAPIEnablement(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	t.Setenv("JOBRADAR_API_TOKEN", "")
	for _, tc := range []struct {
		name, data, token string
		ok                bool
	}{
		{"disabled by default", `{}`, "", true},
		{"enabled without token", `{"http":{"enabled":true},"governor":{"limits":` + apiLimits + `}}`, "", false},
		{"enabled without limits", `{"http":{"enabled":true}}`, "secret", false},
		{"enabled with token and limits", `{"http":{"enabled":true},"governor":{"limits":` + apiLimits + `}}`, "secret", true},
		{"bad token env name", `{"http":{"token_env":"bad-name"}}`, "", false},
		{"bad size limit", `{"http":{"max_body_bytes":0}}`, "", false},
		{"bad timeout", `{"http":{"read_timeout_seconds":0}}`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("JOBRADAR_API_TOKEN", tc.token)
			c, err := Parse(t.Context(), []byte(tc.data))
			if (err == nil) != tc.ok {
				t.Fatalf("%s: ok=%v err=%v", tc.name, err == nil, err)
			}
			if tc.ok && tc.name == "enabled with token and limits" {
				if !c.HTTP.Enabled || c.HTTP.Token != "secret" {
					t.Fatalf("token not resolved from the environment: %+v", c.HTTP)
				}
			}
		})
	}
}

func TestAutomationAPIEnvOverride(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	t.Setenv("JOBRADAR_API_TOKEN", "secret")
	t.Setenv("JOBRADAR_HTTP_ENABLED", "true")
	t.Setenv("JOBRADAR_GOVERNOR_LIMITS", apiLimits)
	t.Setenv("JOBRADAR_HTTP_MAX_IN_FLIGHT", "4")
	c, err := Parse(t.Context(), nil)
	if err != nil || !c.HTTP.Enabled || c.HTTP.MaxInFlight != 4 {
		t.Fatalf("env override: %+v %v", c.HTTP, err)
	}
}

func TestAutomationAPITokenNeverSerialized(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	t.Setenv("JOBRADAR_API_TOKEN", "secret")
	if _, err := Parse(t.Context(), []byte(`{"http":{"token":"secret"}}`)); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("a token in the config file must be rejected: %v", err)
	}
}
