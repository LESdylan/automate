package runtime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/infrastructure/mock"
)

func TestHimalayasSearchEndToEnd(t *testing.T) {
	mockSrv := httptest.NewServer(mock.New())
	defer mockSrv.Close()

	var mu sync.Mutex
	var jobsPayload []map[string]any
	himalayasSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/jobs/api/search" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		payload := make([]map[string]any, len(jobsPayload))
		copy(payload, jobsPayload)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jobs":      payload,
			"updatedAt": time.Now().Unix(),
		})
	}))
	defer himalayasSrv.Close()

	c := telegramConfig(t, mockSrv.URL)
	c.Providers.Himalayas = himalayasSrv.URL
	c.Discovery.Seeds = []config.SourceSeed{
		{Provider: "himalayas", Token: "search", CompanyName: "Himalayas", Priority: "high"},
	}
	c.Candidate.Titles = []string{"Software Engineer"}
	c.Candidate.Countries = []string{"Spain"}
	c.Candidate.RemotePolicies = []string{"remote"}
	c.Candidate.AcceptedSeniorityLevels = []string{"entry", "junior"}

	r := newWiredRuntime(t, c)

	runCompletedTick(t, r)
	src, err := r.sources.GetSource(t.Context(), "himalayas:search")
	if err != nil || !src.BaselineComplete {
		t.Fatalf("baseline: %+v %v", src, err)
	}
	if got := len(mockSentMessages(t, mockSrv.URL)); got != 0 {
		t.Fatalf("the silent baseline sent %d messages", got)
	}

	listingURL := "https://himalayas.app/companies/boreal-cloud/jobs/junior-software-engineer"
	mu.Lock()
	jobsPayload = []map[string]any{
		{
			"title":                "Junior Software Engineer",
			"companyName":          "Boreal Cloud",
			"companySlug":          "boreal-cloud",
			"employmentType":       "Full Time",
			"seniority":            []string{"Entry-level"},
			"locationRestrictions": []string{"Spain"},
			"description":          "<p>Build cloud services in Go. Remote in Spain.</p>",
			"pubDate":              time.Now().Add(-time.Hour).Unix(),
			"applicationLink":      "https://boreal.example/apply?source=himalayas",
			"guid":                 listingURL,
		},
	}
	mu.Unlock()

	redueSource(t, r, "himalayas:search")
	runCompletedTick(t, r)

	messages := mockSentMessages(t, mockSrv.URL)
	var alerts []string
	for _, m := range messages {
		text := fmt.Sprint(m["text"])
		if strings.Contains(strings.ToLower(text), "junior software engineer") {
			alerts = append(alerts, text)
		}
	}
	if len(alerts) != 1 {
		t.Fatalf("alerts = %d, want 1 (messages=%+v)", len(alerts), messages)
	}
	if !strings.Contains(alerts[0], "Company: Boreal Cloud") {
		t.Fatalf("alert missing company:\n%s", alerts[0])
	}
	wantSource := `Source: <a href="` + listingURL + `">Himalayas</a>`
	if !strings.Contains(alerts[0], wantSource) {
		t.Fatalf("alert missing source line %q:\n%s", wantSource, alerts[0])
	}
}
