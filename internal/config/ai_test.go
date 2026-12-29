package config

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

const aiLimits = `[
	{"resource":"scheduler_invocations","period":"month","class":"billing","limit":14000000,"cutoff_basis_points":9000},
	{"resource":"inference_operations","period":"month","class":"application","limit":1860,"cutoff_basis_points":9000}
]`

func TestMetricsDefaults(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	c, err := Load(t.Context(), "")
	if err != nil || c.Metrics.Enabled || c.Metrics.Listen != "127.0.0.1:9090" {
		t.Fatalf("metrics defaults: %+v %v", c.Metrics, err)
	}
}

func TestMetricsValidation(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{"disabled by default", `{}`, true},
		{"enabled loopback", `{"metrics":{"enabled":true,"listen":"127.0.0.1:9090"}}`, true},
		{"enabled private", `{"metrics":{"enabled":true,"listen":"10.0.0.5:9090"}}`, true},
		{"enabled without port", `{"metrics":{"enabled":true,"listen":"127.0.0.1"}}`, false},
		{"enabled bad port", `{"metrics":{"enabled":true,"listen":"127.0.0.1:70000"}}`, false},
		{"disabled bad listen", `{"metrics":{"listen":"nonsense"}}`, false},
		{"unknown field", `{"metrics":{"port":9090}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Parse(t.Context(), []byte(tc.data))
			if (err == nil) != tc.ok {
				t.Fatalf("%s: ok=%v err=%v", tc.name, err == nil, err)
			}
			if tc.ok && tc.name == "enabled loopback" && !c.Metrics.Enabled {
				t.Fatalf("metrics not enabled: %+v", c.Metrics)
			}
		})
	}
}

func TestMetricsEnvOverride(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	t.Setenv("JOBRADAR_METRICS_ENABLED", "true")
	t.Setenv("JOBRADAR_METRICS_LISTEN", "127.0.0.1:9191")
	c, err := Parse(t.Context(), nil)
	if err != nil || !c.Metrics.Enabled || c.Metrics.Listen != "127.0.0.1:9191" {
		t.Fatalf("metrics override: %+v %v", c.Metrics, err)
	}
}

func TestAIDefaults(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	c, err := Load(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	ai := c.AI
	if ai.Enabled || ai.BaseURL != "" || ai.Model != "" || ai.AllowRemote {
		t.Fatalf("ai must be off by default: %+v", ai)
	}
	if ai.MaxPerTick != 5 || ai.MaxPerDay != 60 || ai.MinUnknown != 2 || ai.HighValueScore != 75 || ai.MinConfidence != 0.8 {
		t.Fatalf("ai band and caps: %+v", ai)
	}
	d, err := ai.Every()
	if err != nil || d != 10*time.Second {
		t.Fatalf("ai timeout: %v %v", d, err)
	}
}

func TestAIValidation(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{"disabled by default", `{}`, true},
		{"disabled ignores the endpoint", `{"ai":{"base_url":"https://inference.example","model":"m"}}`, true},
		{"enabled without base url", `{"ai":{"enabled":true,"model":"m"},"governor":{"limits":` + aiLimits + `}}`, false},
		{"enabled without model", `{"ai":{"enabled":true,"base_url":"http://127.0.0.1:11434"},"governor":{"limits":` + aiLimits + `}}`, false},
		{"enabled without limit", `{"ai":{"enabled":true,"base_url":"http://127.0.0.1:11434","model":"m"}}`, false},
		{"loopback", `{"ai":{"enabled":true,"base_url":"http://127.0.0.1:11434","model":"m"},"governor":{"limits":` + aiLimits + `}}`, true},
		{"localhost", `{"ai":{"enabled":true,"base_url":"http://localhost:11434","model":"m"},"governor":{"limits":` + aiLimits + `}}`, true},
		{"private", `{"ai":{"enabled":true,"base_url":"http://192.168.1.20:11434","model":"m"},"governor":{"limits":` + aiLimits + `}}`, true},
		{"remote refused", `{"ai":{"enabled":true,"base_url":"https://inference.example","model":"m"},"governor":{"limits":` + aiLimits + `}}`, false},
		{"link local refused", `{"ai":{"enabled":true,"base_url":"http://169.254.169.254","model":"m"},"governor":{"limits":` + aiLimits + `}}`, false},
		{"public address refused", `{"ai":{"enabled":true,"base_url":"http://8.8.8.8:11434","model":"m"},"governor":{"limits":` + aiLimits + `}}`, false},
		{"remote allowed explicitly", `{"ai":{"enabled":true,"base_url":"https://inference.example","model":"m","allow_remote":true},"governor":{"limits":` + aiLimits + `}}`, true},
		{"service name refused", `{"ai":{"enabled":true,"base_url":"http://ollama:11434","model":"m"},"governor":{"limits":` + aiLimits + `}}`, false},
		{"ftp refused", `{"ai":{"enabled":true,"base_url":"ftp://127.0.0.1:11434","model":"m"},"governor":{"limits":` + aiLimits + `}}`, false},
		{"path refused", `{"ai":{"enabled":true,"base_url":"http://127.0.0.1:11434/api","model":"m"},"governor":{"limits":` + aiLimits + `}}`, false},
		{"credentials refused", `{"ai":{"enabled":true,"base_url":"http://user:pass@127.0.0.1:11434","model":"m"},"governor":{"limits":` + aiLimits + `}}`, false},
		{"blank model refused", `{"ai":{"enabled":true,"base_url":"http://127.0.0.1:11434","model":" "},"governor":{"limits":` + aiLimits + `}}`, false},
		{"bad timeout", `{"ai":{"timeout":"soon"}}`, false},
		{"zero timeout", `{"ai":{"timeout":"0s"}}`, false},
		{"negative cap", `{"ai":{"max_per_tick":-1}}`, false},
		{"negative day cap", `{"ai":{"max_per_day":-1}}`, false},
		{"zero unknown band", `{"ai":{"min_unknown":0}}`, false},
		{"score above range", `{"ai":{"high_value_score":101}}`, false},
		{"confidence above range", `{"ai":{"min_confidence":1.5}}`, false},
		{"unknown field", `{"ai":{"temperature":0}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Parse(t.Context(), []byte(tc.data))
			if (err == nil) != tc.ok {
				t.Fatalf("%s: ok=%v err=%v", tc.name, err == nil, err)
			}
			if tc.ok && tc.name == "loopback" && (!c.AI.Enabled || c.AI.BaseURL != "http://127.0.0.1:11434") {
				t.Fatalf("ai not enabled: %+v", c.AI)
			}
		})
	}
}

func TestAIEnvOverride(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	t.Setenv("JOBRADAR_GOVERNOR_LIMITS", aiLimits)
	t.Setenv("JOBRADAR_AI_ENABLED", "true")
	t.Setenv("JOBRADAR_AI_BASE_URL", "http://127.0.0.1:11434")
	t.Setenv("JOBRADAR_AI_MODEL", "local-model")
	t.Setenv("JOBRADAR_AI_TIMEOUT", "3s")
	t.Setenv("JOBRADAR_AI_MAX_PER_TICK", "2")
	t.Setenv("JOBRADAR_AI_MAX_PER_DAY", "7")
	t.Setenv("JOBRADAR_AI_MIN_UNKNOWN", "3")
	t.Setenv("JOBRADAR_AI_HIGH_VALUE_SCORE", "80")
	t.Setenv("JOBRADAR_AI_MIN_CONFIDENCE", "0.9")
	c, err := Parse(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := c.AI.Every()
	if !c.AI.Enabled || c.AI.Model != "local-model" || d != 3*time.Second || c.AI.MaxPerTick != 2 || c.AI.MaxPerDay != 7 || c.AI.MinUnknown != 3 || c.AI.HighValueScore != 80 || c.AI.MinConfidence != 0.9 {
		t.Fatalf("ai override: %+v", c.AI)
	}
}

func TestAIFlatOverride(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	c, err := Parse(t.Context(), []byte(`{"AI_ENABLED":"true","AI_BASE_URL":"http://127.0.0.1:11434","AI_MODEL":"m","GOVERNOR_LIMITS":`+strconv.Quote(aiLimits)+`}`))
	if err != nil || !c.AI.Enabled || c.AI.Model != "m" {
		t.Fatalf("flat override: %+v %v", c.AI, err)
	}
}

func TestAIRedacted(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	c, err := Parse(t.Context(), []byte(`{"ai":{"enabled":true,"base_url":"http://127.0.0.1:11434","model":"m"},"metrics":{"enabled":true},"governor":{"limits":`+aiLimits+`}}`))
	if err != nil {
		t.Fatal(err)
	}
	redacted := c.Redacted()
	if redacted["ai_enabled"] != true || redacted["metrics_enabled"] != true {
		t.Fatalf("redacted: %+v", redacted)
	}
	for key, value := range redacted {
		if strings.Contains(key, "token") || strings.Contains(strings.ToLower(key), "base_url") {
			t.Fatalf("redacted leaks %s=%v", key, value)
		}
	}
}
