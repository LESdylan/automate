package contracts_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/domain/events/schematest"
)

var eventTypes = []events.Type{
	events.JobDiscovered, events.JobUpdated, events.JobMatched, events.JobExpired,
	events.ApplicationCreated, events.ApplicationStatusChanged, events.SourceDiscovered, events.SourceFailed,
	events.QuotaWarning, events.QuotaCritical, events.SystemPaused, events.SystemResumed,
}

func knownEventFields(t *testing.T, text string) []string {
	t.Helper()
	var known []string
	for _, kind := range eventTypes {
		if !strings.Contains(text, "'"+string(kind)+"'") {
			continue
		}
		fields, err := schematest.Properties(kind)
		if err != nil {
			t.Fatal(err)
		}
		known = append(known, fields...)
	}
	return known
}

func checkWorkflowPayloadFields(t *testing.T, root *os.Root, name string, reference *regexp.Regexp) int {
	t.Helper()
	raw, err := root.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(raw) {
		t.Fatalf("%s is not JSON", name)
	}
	text := string(raw)
	if !strings.Contains(text, "/v1/events") {
		return 0
	}
	known := knownEventFields(t, text)
	matches := reference.FindAllStringSubmatch(text, -1)
	for _, match := range matches {
		if !slices.Contains(known, match[1]) {
			t.Errorf("%s reads payload.%s, absent from the schemas of the event types it reads", name, match[1])
		}
	}
	return len(matches)
}

func TestWorkflowPayloadFieldsExist(t *testing.T) {
	root, err := os.OpenRoot("../../automation/n8n/workflows")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	names, err := fs.Glob(root.FS(), "*.json")
	if err != nil || len(names) == 0 {
		t.Fatal(names, err)
	}
	reference := regexp.MustCompile(`\bpayload\.([a-z_]+)`)
	checked := 0
	for _, name := range names {
		checked += checkWorkflowPayloadFields(t, root, name, reference)
	}
	if checked == 0 {
		t.Fatal("no payload reference checked")
	}
}
