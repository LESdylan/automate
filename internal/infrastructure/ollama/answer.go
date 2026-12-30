package ollama

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/LESdylan/automate/internal/application/enrichment"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/matching"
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
	answer, err := decodeAnswer(raw)
	if err != nil {
		return enrichment.Result{}, err
	}
	confidence, err := validateConfidence(answer.Confidence)
	if err != nil {
		return enrichment.Result{}, err
	}
	verdicts, err := parseVerdicts(answer.Verdicts, req.Match.Unknown)
	if err != nil {
		return enrichment.Result{}, err
	}
	requirements, err := parseRequirements(answer.Requirements)
	if err != nil {
		return enrichment.Result{}, err
	}
	return enrichment.Result{
		Verdicts:     verdicts,
		Requirements: requirements,
		Confidence:   confidence,
		Model:        model,
		InputHash:    req.ContentHash,
	}, nil
}

func decodeAnswer(raw string) (wireAnswer, error) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var answer wireAnswer
	if err := decoder.Decode(&answer); err != nil {
		return wireAnswer{}, invalidAnswer(fmt.Errorf("decode answer: %w", err))
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return wireAnswer{}, invalidAnswer(errors.New("data after the answer"))
	}
	return answer, nil
}

func validateConfidence(p *float64) (float64, error) {
	if p == nil {
		return 0, invalidAnswer(errors.New("confidence is missing"))
	}
	confidence := *p
	if math.IsNaN(confidence) || math.IsInf(confidence, 0) || confidence < 0 || confidence > 1 {
		return 0, invalidAnswer(fmt.Errorf("confidence %v is outside 0..1", confidence))
	}
	return confidence, nil
}

func parseVerdicts(raw []wireVerdict, unknownDims []matching.Dimension) ([]enrichment.Verdict, error) {
	unknown := make(map[matching.Dimension]bool, len(unknownDims))
	for _, d := range unknownDims {
		unknown[d] = true
	}
	seen := make(map[matching.Dimension]bool, len(raw))
	var out []enrichment.Verdict
	for _, v := range raw {
		verdict, err := parseVerdict(v, unknown, seen)
		if err != nil {
			return nil, err
		}
		seen[verdict.Dimension] = true
		out = append(out, verdict)
	}
	return out, nil
}

func parseVerdict(v wireVerdict, unknown, seen map[matching.Dimension]bool) (enrichment.Verdict, error) {
	dimension := matching.Dimension(v.Dimension)
	if !unknown[dimension] {
		return enrichment.Verdict{}, invalidAnswer(fmt.Errorf("dimension %q is not unknown for this job", v.Dimension))
	}
	if seen[dimension] {
		return enrichment.Verdict{}, invalidAnswer(fmt.Errorf("dimension %q is answered twice", v.Dimension))
	}
	verdict := candidates.Result(v.Verdict)
	if verdict != candidates.Compatible && verdict != candidates.Incompatible && verdict != candidates.Unknown {
		return enrichment.Verdict{}, invalidAnswer(fmt.Errorf("verdict %q is not one of the three values", v.Verdict))
	}
	if strings.TrimSpace(v.Reason) == "" || len(v.Reason) > enrichment.MaxReasonBytes {
		return enrichment.Verdict{}, invalidAnswer(fmt.Errorf("reason for %q is empty or longer than %d bytes", v.Dimension, enrichment.MaxReasonBytes))
	}
	return enrichment.Verdict{Dimension: dimension, Verdict: verdict, Reason: v.Reason}, nil
}

func parseRequirements(raw []string) ([]string, error) {
	if len(raw) > enrichment.MaxRequirements {
		return nil, invalidAnswer(fmt.Errorf("more than %d requirements", enrichment.MaxRequirements))
	}
	var out []string
	for _, requirement := range raw {
		if strings.TrimSpace(requirement) == "" || len(requirement) > enrichment.MaxRequirementBytes {
			return nil, invalidAnswer(fmt.Errorf("requirement is empty or longer than %d bytes", enrichment.MaxRequirementBytes))
		}
		out = append(out, requirement)
	}
	return out, nil
}
