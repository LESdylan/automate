package config

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	c, err := Load(t.Context(), "")
	if err != nil || c.HTTP.Listen != "127.0.0.1:8080" || c.Tick.Interval != time.Minute || c.Providers.AllowPrivateNetworks || c.Storage.Driver != "memory" {
		t.Fatal(c, err)
	}
	for _, tc := range []struct{ name, data string }{
		{"incomplete", `{"governor":{"limits":[{"resource":"ticks"}]}}`},
		{"cutoff", `{"governor":{"limits":[{"resource":"ticks","period":"month","class":"application","limit":10,"cutoff_basis_points":9900}]}}`},
		{"unknown", `{"http":{"port":80}}`},
		{"secret", `{"telegram":{"token":"secret"}}`},
		{"duration", `{"tick":{"interval":"0s"}}`},
		{"lease", `{"tick":{"lease_ttl":"1s"}}`},
		{"driver", `{"storage":{"driver":"sqlite"}}`},
		{"dynamo", `{"storage":{"driver":"dynamodb"}}`},
		{"url", `{"providers":{"lever":"http://localhost"}}`},
		{"policy", `{"governor":{"limits":[]}}`},
		{"log", `{"log":{"level":"bad"}}`},
		{"trailing", "{}{}"},
		{"null", "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(t.Context(), file(t.Context(), t, tc.data))
			if err == nil {
				t.Fatal("accepted invalid config")
			}
		})
	}
}

func TestStorage(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{"memory", `{"storage":{"driver":"memory"}}`, true},
		{"sqlite", `{"storage":{"driver":"sqlite","path":"/data/jobradar.db"}}`, true},
		{"sqlite without path", `{"storage":{"driver":"sqlite","path":""}}`, false},
		{"dynamodb", `{"storage":{"driver":"dynamodb","path":"jobradar"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Load(t.Context(), file(t.Context(), t, tc.data))
			if (err == nil) != tc.ok || tc.ok && c.Storage.Driver == "" {
				t.Fatal(c, err)
			}
		})
	}
}

func file(_ context.Context, t *testing.T, data string) string {
	t.Helper()
	p := t.TempDir() + "/config.json"
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPrecedence(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", file(t.Context(), t, `{"tick":{"interval":"2m","deadline":"5s"},"telegram":{"token_env":"MY_TOKEN","allowed_user_ids":[42]}}`))
	t.Setenv("JOBRADAR_TICK_INTERVAL", "3m")
	t.Setenv("MY_TOKEN", "hidden-value")
	c, err := Load(t.Context(), "")
	if err != nil || c.Tick.Interval != 3*time.Minute || c.Tick.Deadline != 5*time.Second || c.Telegram.TokenEnv != "MY_TOKEN" {
		t.Fatal(c, err)
	}
	b, err := json.Marshal(c.Redacted())
	if err != nil || strings.Contains(string(b), "hidden-value") || strings.Contains(string(b), "MY_TOKEN") {
		t.Fatal(string(b), err)
	}
	if c, err = Load(t.Context(), "../../configs/jobradar.example.json"); err != nil || c.Tick.Deadline != 12*time.Second {
		t.Fatal(c, err)
	}
}
