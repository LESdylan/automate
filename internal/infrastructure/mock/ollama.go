package mock

import (
	"encoding/json"
	"net/http"
	"strings"
)

const (
	dataOpen  = "<<<JOB_DATA"
	dataClose = "JOB_DATA>>>"
)

func (s *server) generate(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Model   string          `json:"model"`
		Prompt  string          `json:"prompt"`
		Stream  bool            `json:"stream"`
		Format  json.RawMessage `json:"format"`
		Options map[string]any  `json:"options"`
	}
	if !read(r.Context(), r, &request) || request.Model == "" || request.Stream || len(request.Format) == 0 {
		w.WriteHeader(400)
		return
	}
	data, ok := dataBlock(request.Prompt)
	if !ok {
		w.WriteHeader(400)
		return
	}
	var payload struct {
		Match struct {
			Unknown []string `json:"unknown"`
		} `json:"match"`
	}
	if json.Unmarshal([]byte(data), &payload) != nil {
		w.WriteHeader(400)
		return
	}
	verdicts := []object{}
	for _, dimension := range payload.Match.Unknown {
		verdicts = append(verdicts, object{"dimension": dimension, "verdict": "compatible", "reason": "mock posting evidence"})
	}
	answer, err := json.Marshal(object{"verdicts": verdicts, "requirements": []string{"go", "postgresql"}, "confidence": 0.9})
	if err != nil {
		w.WriteHeader(500)
		return
	}
	reply(r.Context(), w, object{"model": request.Model, "response": string(answer), "done": true})
}

func dataBlock(prompt string) (string, bool) {
	if strings.Count(prompt, dataOpen) != 1 || strings.Count(prompt, dataClose) != 1 {
		return "", false
	}
	start := strings.Index(prompt, dataOpen) + len(dataOpen)
	end := strings.Index(prompt, dataClose)
	if end < start {
		return "", false
	}
	return strings.TrimSpace(prompt[start:end]), true
}
