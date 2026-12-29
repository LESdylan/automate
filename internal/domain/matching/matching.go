package matching

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
)

type Dimension string

const (
	Category       Dimension = "category"
	Seniority      Dimension = "seniority"
	EmploymentType Dimension = "employment_type"
	Geography      Dimension = "geography"
	Skills         Dimension = "skills"
	Experience     Dimension = "experience"
	Languages      Dimension = "languages"
)

type Weights struct {
	Skills, Seniority, Geography, Experience, Languages int
}

func DefaultWeights() Weights {
	return Weights{Skills: 30, Seniority: 25, Geography: 20, Experience: 15, Languages: 10}
}

func (w Weights) Validate() error {
	if w.Skills < 0 || w.Seniority < 0 || w.Geography < 0 || w.Experience < 0 || w.Languages < 0 {
		return errors.New("weights must be non-negative")
	}
	if w.total() <= 0 {
		return errors.New("weights must sum above zero")
	}
	return nil
}

func (w Weights) total() int64 {
	return int64(w.Skills) + int64(w.Seniority) + int64(w.Geography) + int64(w.Experience) + int64(w.Languages)
}

func (w Weights) weight(d Dimension) int {
	switch d {
	case Skills:
		return w.Skills
	case Seniority:
		return w.Seniority
	case Geography:
		return w.Geography
	case Experience:
		return w.Experience
	case Languages:
		return w.Languages
	default:
		return 0
	}
}

type Config struct {
	Weights             Weights
	NotifyThreshold     int
	UnknownScore        float64
	ExperienceTolerance int
	HardDimensions      []Dimension
}

func DefaultConfig() Config {
	return Config{
		Weights:             DefaultWeights(),
		NotifyThreshold:     60,
		UnknownScore:        0.5,
		ExperienceTolerance: 2,
		HardDimensions:      []Dimension{Category, Seniority, Geography, Languages},
	}
}

func (c Config) Validate() error {
	if err := c.Weights.Validate(); err != nil {
		return err
	}
	if c.NotifyThreshold < 0 || c.NotifyThreshold > 100 {
		return errors.New("notify threshold must be within 0..100")
	}
	if math.IsNaN(c.UnknownScore) || c.UnknownScore < 0 || c.UnknownScore > 1 {
		return errors.New("unknown score must be within 0..1")
	}
	if c.ExperienceTolerance < 0 {
		return errors.New("experience tolerance must be non-negative")
	}
	for _, d := range c.HardDimensions {
		if !d.valid() {
			return fmt.Errorf("invalid hard dimension %q", d)
		}
	}
	return nil
}

func (d Dimension) valid() bool {
	switch d {
	case Category, Seniority, EmploymentType, Geography, Skills, Experience, Languages:
		return true
	default:
		return false
	}
}

type DimensionResult struct {
	Dimension Dimension
	Verdict   candidates.Result
	Score     float64
	Reason    string
}

type Result struct {
	Score         int
	Notify        bool
	Rejected      bool
	RejectedBy    []Dimension
	Dimensions    []DimensionResult
	MatchedSkills []string
	MissingSkills []string
	Explanation   []string
}

func Evaluate(cfg Config, profile candidates.CandidateProfile, preferences candidates.UserPreferences, job jobs.Job) Result {
	if err := cfg.Validate(); err != nil {
		return Result{Rejected: true, Explanation: []string{"configuration rejected: " + err.Error()}}
	}
	skills, matched, missing := evaluateSkills(cfg, profile, job)
	category := evaluateCategory(cfg, profile, job)
	exclusion := excludedBy(preferences, job)
	if exclusion != "" {
		category = dimensionResult(Category, candidates.Incompatible, 0, exclusion)
	}
	dimensions := []DimensionResult{
		category,
		evaluateSeniority(cfg, profile, job),
		evaluateEmploymentType(cfg, preferences, job),
		evaluateGeography(cfg, profile, preferences, job),
		skills,
		evaluateExperience(cfg, profile, job),
		evaluateLanguages(cfg, profile, job),
	}
	hard := make(map[Dimension]bool, len(cfg.HardDimensions))
	for _, d := range cfg.HardDimensions {
		hard[d] = true
	}
	if exclusion != "" {
		hard[Category] = true
	}
	var rejectedBy []Dimension
	weighted := 0.0
	for _, d := range dimensions {
		weighted += float64(cfg.Weights.weight(d.Dimension)) * d.Score
		if d.Verdict == candidates.Incompatible && hard[d.Dimension] {
			rejectedBy = append(rejectedBy, d.Dimension)
		}
	}
	score := clampScore(100 * weighted / float64(cfg.Weights.total()))
	rejected := len(rejectedBy) > 0
	result := Result{
		Score:         score,
		Notify:        !rejected && score >= cfg.NotifyThreshold,
		Rejected:      rejected,
		RejectedBy:    rejectedBy,
		Dimensions:    dimensions,
		MatchedSkills: matched,
		MissingSkills: missing,
	}
	result.Explanation = explain(cfg, result)
	return result
}

func clampScore(value float64) int {
	rounded := math.Round(value)
	if rounded < 0 {
		return 0
	}
	if rounded > 100 {
		return 100
	}
	return int(rounded)
}

func explain(cfg Config, result Result) []string {
	lines := make([]string, 0, len(result.Dimensions)+4)
	for _, d := range result.Dimensions {
		lines = append(lines, fmt.Sprintf("%s: %s (%.2f): %s", d.Dimension, d.Verdict, d.Score, d.Reason))
	}
	if len(result.MatchedSkills) > 0 {
		lines = append(lines, "matched skills: "+strings.Join(result.MatchedSkills, ", "))
	}
	if len(result.MissingSkills) > 0 {
		lines = append(lines, "missing skills: "+strings.Join(result.MissingSkills, ", "))
	}
	if result.Rejected {
		lines = append(lines, "rejected by hard dimensions: "+joinDimensions(result.RejectedBy))
	}
	lines = append(lines, fmt.Sprintf("score %d, threshold %d, notify %t", result.Score, cfg.NotifyThreshold, result.Notify))
	return lines
}

func joinDimensions(dimensions []Dimension) string {
	parts := make([]string, 0, len(dimensions))
	for _, d := range dimensions {
		parts = append(parts, string(d))
	}
	return strings.Join(parts, ", ")
}
