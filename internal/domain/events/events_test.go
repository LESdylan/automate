package events

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestEnvelope(t *testing.T) {
	base := Envelope{ID: "i", Type: JobUpdated, SchemaVersion: 1, OccurredAt: time.Unix(1, 0).UTC(), CorrelationID: "c", IdempotencyKey: "k", Payload: json.RawMessage("{}")}
	for _, kind := range []Type{"job.discovered", "job.updated", "job.matched", "job.expired", "application.created", "application.status_changed", "source.discovered", "source.failed", "quota.warning", "quota.critical", "system.paused", "system.resumed"} {
		e := base
		e.Type = kind
		got, err := NewEnvelope(e)
		if err != nil || got.Type != kind || got.UserID != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
	for name, edit := range map[string]func(*Envelope){
		"id":          func(e *Envelope) { e.ID = " " },
		"type":        func(e *Envelope) { e.Type = "job.other" },
		"schema":      func(e *Envelope) { e.SchemaVersion = 0 },
		"time":        func(e *Envelope) { e.OccurredAt = time.Time{} },
		"correlation": func(e *Envelope) { e.CorrelationID = "" },
		"key":         func(e *Envelope) { e.IdempotencyKey = "" },
		"user":        func(e *Envelope) { e.UserID = new("") },
		"payload":     func(e *Envelope) { e.Payload = json.RawMessage("{") },
	} {
		e := base
		edit(&e)
		if _, err := NewEnvelope(e); err == nil {
			t.Error(name)
		}
	}
}

func TestWireFields(t *testing.T) {
	for _, user := range []*string{nil, new("u")} {
		e := Envelope{ID: "i", Type: SystemPaused, SchemaVersion: 1, OccurredAt: time.Unix(1, 0).UTC(), CorrelationID: "c", UserID: user, IdempotencyKey: "k", Payload: json.RawMessage("{}")}
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"id", "type", "schema_version", "occurred_at", "correlation_id", "idempotency_key", "payload"} {
			if fields[key] == nil {
				t.Errorf("missing %s", key)
			}
		}
		if (fields["user_id"] == nil) != (user == nil) {
			t.Errorf("user_id in %s", data)
		}
	}
}

func TestNewID(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	long := strings.Repeat("k", 400)
	id := NewID(at, long)
	if len(id) > 128 {
		t.Fatalf("id length %d exceeds the contract limit", len(id))
	}
	if id != NewID(at, long) || id == NewID(at, long+"x") {
		t.Fatal("id must be stable for a key and differ between keys")
	}
	if earlier := NewID(at.Add(-time.Second), long); earlier >= id {
		t.Fatal("ids must sort by time")
	}
}
