package mock

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/univers42/jobRadar42/internal/application/enrichment"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/matching"
	"github.com/univers42/jobRadar42/internal/infrastructure/ollama"
)

func generateBody(t *testing.T, prompt string, stream bool) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"model":   "local-test",
		"prompt":  prompt,
		"stream":  stream,
		"format":  map[string]any{"type": "object"},
		"options": map[string]any{"temperature": 0},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(body)
}

func dataPrompt(unknown string) string {
	return "instructions\n" + dataOpen + "\n" + `{"job_id":"j","match":{"unknown":` + unknown + `}}` + "\n" + dataClose + "\n"
}

func TestOllamaEndpoint(t *testing.T) {
	h := New()
	w := request(t, h, "POST", "/api/generate", generateBody(t, dataPrompt(`["seniority","geography"]`), false), "", 200)
	var envelope struct {
		Model    string `json:"model"`
		Response string `json:"response"`
		Done     bool   `json:"done"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("envelope: %v", err)
	}
	if envelope.Model != "local-test" || !envelope.Done {
		t.Fatalf("envelope = %+v", envelope)
	}
	var answer struct {
		Verdicts []struct {
			Dimension string `json:"dimension"`
			Verdict   string `json:"verdict"`
			Reason    string `json:"reason"`
		} `json:"verdicts"`
		Requirements []string `json:"requirements"`
		Confidence   float64  `json:"confidence"`
	}
	if err := json.Unmarshal([]byte(envelope.Response), &answer); err != nil {
		t.Fatalf("answer: %v", err)
	}
	if len(answer.Verdicts) != 2 || answer.Verdicts[0].Dimension != "seniority" || answer.Verdicts[0].Reason == "" {
		t.Fatalf("verdicts = %+v", answer.Verdicts)
	}
	if answer.Confidence <= 0 || answer.Confidence > 1 || len(answer.Requirements) == 0 {
		t.Fatalf("answer = %+v", answer)
	}
	for _, tc := range []struct{ name, body string }{
		{"streaming", generateBody(t, dataPrompt(`[]`), true)},
		{"no data block", generateBody(t, "instructions only", false)},
		{"broken data", generateBody(t, "instructions\n"+dataOpen+"\nnot json\n"+dataClose+"\n", false)},
		{"early close", generateBody(t, "instructions\n"+dataOpen+"\n{}\n"+dataClose+"\n"+dataClose+"\n", false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request(t, h, "POST", "/api/generate", tc.body, "", 400)
		})
	}
}

func TestOllamaRoundTrip(t *testing.T) {
	server := httptest.NewServer(New())
	t.Cleanup(server.Close)
	client, err := ollama.New(ollama.Config{BaseURL: server.URL, Model: "local-test"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	req := enrichment.Request{
		JobID:       "j",
		ContentHash: "hash",
		Title:       "Backend Engineer",
		Company:     "Orbit Workshop",
		Excerpt:     "build services in go",
		Match: enrichment.MatchSummary{
			Score:   65,
			Unknown: []matching.Dimension{matching.Seniority},
		},
		Candidate: enrichment.CandidateSummary{Skills: []string{"go"}, Seniority: "mid"},
	}
	result, err := client.Analyze(t.Context(), req)
	if err != nil {
		t.Fatalf("analyze: %v", err)
	}
	if result.Model != "local-test" || result.InputHash != "hash" || result.Confidence <= 0 {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Verdicts) != 1 || result.Verdicts[0].Dimension != matching.Seniority || result.Verdicts[0].Verdict != candidates.Compatible {
		t.Fatalf("verdicts = %+v", result.Verdicts)
	}
}
