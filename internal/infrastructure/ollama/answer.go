package ollama

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/univers42/jobRadar42/internal/application/enrichment"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/matching"
)

type wireVerdict struct {
	Dimension string `json:"dimension"`
	Verdict   string `json:"verdict"`
	Reason    string `json:"reason"`
}

type wireAnswer struct {
	Verdicts     []wireVerdict `json:"verdicts"`
	Requirements []string      `json:"requirements"`
	Confidence   *float64      `json:"confidence"`
}

func schema() map[string]any {
	dimensions := []string{
		string(matching.Category),
		string(matching.Seniority),
		string(matching.EmploymentType),
		string(matching.Geography),
		string(matching.Skills),
		string(matching.Experience),
		string(matching.Languages),
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"verdicts": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"dimension": map[string]any{"type": "string", "enum": dimensions},
						"verdict": map[string]any{"type": "string", "enum": []string{
							string(candidates.Compatible),
							string(candidates.Incompatible),
							string(candidates.Unknown),
						}},
						"reason": map[string]any{"type": "string", "maxLength": enrichment.MaxReasonBytes},
					},
					"required":             []string{"dimension", "verdict", "reason"},
					"additionalProperties": false,
				},
			},
			"requirements": map[string]any{
				"type":     "array",
				"maxItems": enrichment.MaxRequirements,
				"items":    map[string]any{"type": "string", "maxLength": enrichment.MaxRequirementBytes},
			},
			"confidence": map[string]any{"type": "number", "minimum": 0, "maximum": 1},
		},
		"required":             []string{"verdicts", "requirements", "confidence"},
		"additionalProperties": false,
	}
}

func invalidAnswer(err error) error {
	return Error{Kind: InvalidAnswer, Err: err}
}

func parseAnswer(raw string, req enrichment.Request, model string) (enrichment.Result, error) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var answer wireAnswer
	if err := decoder.Decode(&answer); err != nil {
		return enrichment.Result{}, invalidAnswer(fmt.Errorf("decode answer: %w", err))
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return enrichment.Result{}, invalidAnswer(errors.New("data after the answer"))
	}
	if answer.Confidence == nil {
		return enrichment.Result{}, invalidAnswer(errors.New("confidence is missing"))
	}
	confidence := *answer.Confidence
	if math.IsNaN(confidence) || math.IsInf(confidence, 0) || confidence < 0 || confidence > 1 {
		return enrichment.Result{}, invalidAnswer(fmt.Errorf("confidence %v is outside 0..1", confidence))
	}
	unknown := make(map[matching.Dimension]bool, len(req.Match.Unknown))
	for _, d := range req.Match.Unknown {
		unknown[d] = true
	}
	out := enrichment.Result{Confidence: confidence, Model: model, InputHash: req.ContentHash}
	seen := make(map[matching.Dimension]bool, len(answer.Verdicts))
	for _, v := range answer.Verdicts {
		dimension := matching.Dimension(v.Dimension)
		if !unknown[dimension] {
			return enrichment.Result{}, invalidAnswer(fmt.Errorf("dimension %q is not unknown for this job", v.Dimension))
		}
		if seen[dimension] {
			return enrichment.Result{}, invalidAnswer(fmt.Errorf("dimension %q is answered twice", v.Dimension))
		}
		verdict := candidates.Result(v.Verdict)
		if verdict != candidates.Compatible && verdict != candidates.Incompatible && verdict != candidates.Unknown {
			return enrichment.Result{}, invalidAnswer(fmt.Errorf("verdict %q is not one of the three values", v.Verdict))
		}
		if strings.TrimSpace(v.Reason) == "" || len(v.Reason) > enrichment.MaxReasonBytes {
			return enrichment.Result{}, invalidAnswer(fmt.Errorf("reason for %q is empty or longer than %d bytes", v.Dimension, enrichment.MaxReasonBytes))
		}
		seen[dimension] = true
		out.Verdicts = append(out.Verdicts, enrichment.Verdict{Dimension: dimension, Verdict: verdict, Reason: v.Reason})
	}
	if len(answer.Requirements) > enrichment.MaxRequirements {
		return enrichment.Result{}, invalidAnswer(fmt.Errorf("more than %d requirements", enrichment.MaxRequirements))
	}
	for _, requirement := range answer.Requirements {
		if strings.TrimSpace(requirement) == "" || len(requirement) > enrichment.MaxRequirementBytes {
			return enrichment.Result{}, invalidAnswer(fmt.Errorf("requirement is empty or longer than %d bytes", enrichment.MaxRequirementBytes))
		}
		out.Requirements = append(out.Requirements, requirement)
	}
	return out, nil
}
