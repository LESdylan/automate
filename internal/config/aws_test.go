package config

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func dynamoDocument(extra string) string {
	base := `{"storage":{"driver":"dynamodb","table":"jobradar","region":"us-east-1"`
	if extra != "" {
		base += "," + extra
	}
	return base + "}}"
}

func TestDynamoDBStorage(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{"table and region", dynamoDocument(""), true},
		{"endpoint", dynamoDocument(`"endpoint":"http://127.0.0.1:8000"`), true},
		{"capacity", dynamoDocument(`"read_units":10,"write_units":15`), true},
		{"no table", `{"storage":{"driver":"dynamodb","region":"us-east-1"}}`, false},
		{"no region", `{"storage":{"driver":"dynamodb","table":"jobradar"}}`, false},
		{"zero read units", dynamoDocument(`"read_units":0`), false},
		{"zero write units", dynamoDocument(`"write_units":0`), false},
		{"endpoint without scheme", dynamoDocument(`"endpoint":"127.0.0.1:8000"`), false},
		{"endpoint with credentials", dynamoDocument(`"endpoint":"http://user:pass@127.0.0.1:8000"`), false},
		{"endpoint with query", dynamoDocument(`"endpoint":"http://127.0.0.1:8000/?x=1"`), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Parse(t.Context(), []byte(tc.data))
			if (err == nil) != tc.ok {
				t.Fatal(tc.data, err)
			}
			if tc.ok && c.Storage.Driver != "dynamodb" {
				t.Fatal(c.Storage)
			}
		})
	}
}

func TestEmulationRequiresAnEndpoint(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{"emulation without endpoint", `{"aws":{"emulation":true}}`, false},
		{"emulation with blank endpoint", `{"aws":{"emulation":true,"endpoint":"  "}}`, false},
		{"emulation with endpoint", `{"aws":{"emulation":true,"endpoint":"http://127.0.0.1:8000"}}`, true},
		{"no emulation", `{"aws":{"emulation":false}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Parse(t.Context(), []byte(tc.data))
			if (err == nil) != tc.ok {
				t.Fatal(tc.data, err)
			}
			if tc.ok && c.AWS.Emulation && c.AWS.Endpoint == "" {
				t.Fatal(c.AWS)
			}
		})
	}
}

func TestAWSDefaults(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	c, err := Parse(t.Context(), []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.AWS.MemoryMB != 256 || c.AWS.LogLineBytes != 400 || c.AWS.FreeTier.Interval != "6h" || c.AWS.FreeTier.MaxPages <= 0 || c.AWS.FreeTier.PageSize <= 0 || c.AWS.FreeTier.PageSize > 1000 {
		t.Fatalf("aws = %+v", c.AWS)
	}
	if c.Storage.ReadUnits != 10 || c.Storage.WriteUnits != 15 {
		t.Fatalf("capacity = %+v", c.Storage)
	}
	if _, err := c.AWS.FreeTier.Every(); err != nil {
		t.Fatal(err)
	}
}

func TestFreeTierValidation(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	const limits = `"governor":{"limits":[{"resource":"lambda_requests","period":"month","class":"billing","limit":1000000}]}`
	const mapping = `{"resource":"lambda_requests","service":"AWSLambda","usage_type":"Requests","unit":"Requests"}`
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{"mapped", "{" + limits + `,"aws":{"free_tier":{"mappings":[` + mapping + "]}}}", true},
		{"unmapped resource", `{"aws":{"free_tier":{"mappings":[` + mapping + "]}}}", false},
		{"no service", "{" + limits + `,"aws":{"free_tier":{"mappings":[{"resource":"lambda_requests","usage_type":"Requests","unit":"Requests"}]}}}`, false},
		{"no usage type", "{" + limits + `,"aws":{"free_tier":{"mappings":[{"resource":"lambda_requests","service":"AWSLambda","unit":"Requests"}]}}}`, false},
		{"no unit", "{" + limits + `,"aws":{"free_tier":{"mappings":[{"resource":"lambda_requests","service":"AWSLambda","usage_type":"Requests"}]}}}`, false},
		{"duplicate resource", "{" + limits + `,"aws":{"free_tier":{"mappings":[` + mapping + "," + mapping + "]}}}", false},
		{"bad interval", `{"aws":{"free_tier":{"interval":"0s"}}}`, false},
		{"bad page size", `{"aws":{"free_tier":{"page_size":1001}}}`, false},
		{"zero pages", `{"aws":{"free_tier":{"max_pages":0}}}`, false},
		{"bad memory", `{"aws":{"memory_mb":0}}`, false},
		{"memory above the service limit", `{"aws":{"memory_mb":10241}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(t.Context(), []byte(tc.data)); (err == nil) != tc.ok {
				t.Fatal(tc.data, err)
			}
		})
	}
}

func TestParseFlatOverrides(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	data := `{"STORAGE_DRIVER":"dynamodb","STORAGE_TABLE":"jobradar","STORAGE_REGION":"us-east-1","STORAGE_ENDPOINT":"http://127.0.0.1:8000","TICK_INTERVAL":"2m","AWS_EMULATION":"true","AWS_ENDPOINT":"http://127.0.0.1:8000","AWS_MEMORY_MB":"512"}`
	c, err := Parse(t.Context(), []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if c.Storage.Driver != "dynamodb" || c.Storage.Table != "jobradar" || c.Storage.Endpoint != "http://127.0.0.1:8000" || c.Tick.Interval != 2*time.Minute || !c.AWS.Emulation || c.AWS.MemoryMB != 512 {
		t.Fatalf("config = %+v", c)
	}
}

func TestParseContractEnvironment(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	t.Setenv("JOBRADAR_TABLE", "contract-table")
	t.Setenv("JOBRADAR_SCHEDULE_NAME", "contract-schedule")
	t.Setenv("JOBRADAR_TELEGRAM_TOKEN_PARAM", "contract/param")
	c, err := Parse(t.Context(), []byte(`{"storage":{"driver":"dynamodb","region":"us-east-1"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Storage.Table != "contract-table" || c.AWS.ScheduleName != "contract-schedule" || c.AWS.TelegramTokenParam != "contract/param" {
		t.Fatalf("config = %+v %+v", c.Storage, c.AWS)
	}
}

func TestParseRejectsMalformedJSON(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, data := range []string{`{`, `{}{}`, `null`, `{"storage":{"unknown":1}}`} {
		if _, err := Parse(t.Context(), []byte(data)); err == nil {
			t.Fatalf("accepted %s", data)
		}
	}
}

func TestRedactedHidesTheToken(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	t.Setenv("JOBRADAR_TELEGRAM_TOKEN", "hidden-value")
	c, err := Parse(t.Context(), []byte(dynamoDocument(`"endpoint":"http://127.0.0.1:8000"`)))
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range c.Redacted() {
		if strings.Contains(key, "token") || strings.Contains(fmt.Sprint(value), "hidden-value") {
			t.Fatal(key, value)
		}
	}
}
