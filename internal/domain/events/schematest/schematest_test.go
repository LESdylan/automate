package schematest

import (
	"strings"
	"testing"
)

func TestKeywords(t *testing.T) {
	for name, tc := range map[string]struct{ schema, good, bad string }{
		"type":                 {`{"type":"string"}`, `"a"`, `1`},
		"type list":            {`{"type":["integer","null"]}`, `null`, `"a"`},
		"integer":              {`{"type":"integer"}`, `3`, `3.5`},
		"required":             {`{"required":["a"]}`, `{"a":1}`, `{}`},
		"properties":           {`{"properties":{"a":{"type":"string"}}}`, `{"a":"x"}`, `{"a":1}`},
		"additionalProperties": {`{"properties":{"a":{}},"additionalProperties":false}`, `{"a":1}`, `{"b":1}`},
		"enum":                 {`{"enum":["a",null]}`, `null`, `"b"`},
		"const":                {`{"const":"a"}`, `"a"`, `"b"`},
		"pattern":              {`{"pattern":"^[a-z]+$"}`, `"ab"`, `"a1"`},
		"minLength":            {`{"minLength":2}`, `"éé"`, `"é"`},
		"maxLength":            {`{"maxLength":2}`, `"éé"`, `"abc"`},
		"minimum":              {`{"minimum":1}`, `1`, `0`},
		"maximum":              {`{"maximum":1}`, `0.5`, `1.5`},
		"items":                {`{"items":{"type":"string"}}`, `["a"]`, `[1]`},
		"minItems":             {`{"minItems":1}`, `[1]`, `[]`},
		"maxItems":             {`{"maxItems":1}`, `[1]`, `[1,2]`},
		"ref":                  {`{"$defs":{"s":{"type":"string"}},"properties":{"a":{"$ref":"#/$defs/s"}}}`, `{"a":"x"}`, `{"a":1}`},
		"format ignored":       {`{"type":"string","format":"date-time"}`, `"x"`, `1`},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validate([]byte(tc.schema), []byte(tc.good)); err != nil {
				t.Errorf("good value: %v", err)
			}
			if err := validate([]byte(tc.schema), []byte(tc.bad)); err == nil {
				t.Errorf("bad value accepted")
			}
		})
	}
}

func TestUnsupportedSchemaFails(t *testing.T) {
	for name, schema := range map[string]string{
		"unknown keyword":        `{"oneOf":[]}`,
		"unreached unknown":      `{"properties":{"a":{"not":{}}}}`,
		"unknown in items":       `{"items":{"uniqueItems":true}}`,
		"unknown in defs":        `{"$defs":{"a":{"anyOf":[]}}}`,
		"schema additional":      `{"additionalProperties":{"type":"string"}}`,
		"unknown type":           `{"type":"float"}`,
		"unresolved ref":         `{"$ref":"#/$defs/missing"}`,
		"remote ref":             `{"$ref":"https://example.invalid/s"}`,
		"malformed keyword type": `{"minLength":"1"}`,
	} {
		t.Run(name, func(t *testing.T) {
			err := validate([]byte(schema), []byte(`{}`))
			if err == nil || !strings.Contains(err.Error(), "schema") {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestPublishedSchemasAreSupported(t *testing.T) {
	names := []string{"envelope", "job.discovered", "job.updated", "job.matched", "job.expired", "application.created", "application.status_changed", "source.discovered", "source.failed", "quota.warning", "quota.critical", "system.paused", "system.resumed"}
	for _, name := range names {
		raw, err := read(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := compile(raw); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
