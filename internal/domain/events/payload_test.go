package events_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
)

func payloadJob() jobs.Job {
	at := time.Unix(100, 0).UTC()
	return jobs.Job{
		JobID: strings.Repeat("a", 32), CompanyID: "c1", Title: new("Engineer"), CanonicalURL: new("https://example.org/j"),
		ContentHash: strings.Repeat("b", 64), FirstObservedAt: at, LastObservedAt: at, ExpiredAt: &at, Status: jobs.Active,
	}
}

func TestJobPayloadsKeepUnknownAsNull(t *testing.T) {
	payload, ok := events.JobDiscoveredPayload(payloadJob(), "greenhouse:a")
	if !ok {
		t.Fatal("withheld")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"location", "remote_policy", "employment_type", "excerpt", "published_at"} {
		if got[field] != nil {
			t.Errorf("%s = %v, want null", field, got[field])
		}
	}
}

func TestJobPayloadsClipToSchemaLimits(t *testing.T) {
	job := payloadJob()
	job.Title = new(strings.Repeat("é", 600))
	job.Location = new(append([]string{"", strings.Repeat("x", 200)}, make([]string, 40)...))
	for i := range *job.Location {
		if i > 1 {
			(*job.Location)[i] = "p"
		}
	}
	got, _ := events.JobDiscoveredPayload(job, "greenhouse:a")
	title, _ := got["title"].(string)
	location, _ := got["location"].([]string)
	if len(title) != 512 || len(location) != 32 || len(location[0]) != 128 {
		t.Fatalf("title %d, locations %d", len(title), len(location))
	}
}

func TestJobPayloadsWithheld(t *testing.T) {
	for name, edit := range map[string]func(*jobs.Job){
		"no title":    func(j *jobs.Job) { j.Title = nil },
		"blank title": func(j *jobs.Job) { j.Title = new(" ") },
		"no url":      func(j *jobs.Job) { j.CanonicalURL = nil },
		"long url":    func(j *jobs.Job) { j.CanonicalURL = new("https://example.org/" + strings.Repeat("a", 2048)) },
	} {
		job := payloadJob()
		edit(&job)
		if _, ok := events.JobDiscoveredPayload(job, "greenhouse:a"); ok {
			t.Error(name)
		}
	}
	job := payloadJob()
	if _, ok := events.JobUpdatedPayload(job, job, "greenhouse:a"); ok {
		t.Error("update without any difference")
	}
	job.ExpiredAt = nil
	if _, ok := events.JobExpiredPayload(job, "greenhouse:a", "gone"); ok {
		t.Error("expiry without a time")
	}
}

func TestJobUpdatedPayloadNamesChangedFields(t *testing.T) {
	previous, job := payloadJob(), payloadJob()
	job.Title, job.ContentHash = new("Senior Engineer"), strings.Repeat("c", 64)
	job.Seniority, previous.Status = new(jobs.Senior), jobs.Expired
	got, ok := events.JobUpdatedPayload(previous, job, "greenhouse:a")
	if !ok || got["previous_content_hash"] != previous.ContentHash || got["content_hash"] != job.ContentHash {
		t.Fatalf("payload = %v", got)
	}
	if want := []string{"title", "seniority", "status"}; !reflect.DeepEqual(got["changed_fields"], want) {
		t.Fatalf("changed_fields = %v", got["changed_fields"])
	}
}
