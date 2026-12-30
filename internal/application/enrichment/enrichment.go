package enrichment

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/matching"
	"github.com/LESdylan/automate/internal/domain/normalize"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

const (
	MaxRequirements     = 16
	MaxRequirementBytes = 80
	MaxReasonBytes      = 200
)

type Config struct {
	Enabled         bool
	MinUnknown      int
	HighValueScore  int
	MinConfidence   float64
	MaxPerTick      int
	MaxPerDay       int
	MaxExcerptBytes int
	Matching        matching.Config
}

func DefaultConfig() Config {
	return Config{
		MinUnknown:      2,
		HighValueScore:  75,
		MinConfidence:   0.8,
		MaxPerTick:      5,
		MaxPerDay:       60,
		MaxExcerptBytes: normalize.DefaultExcerptLimit,
		Matching:        matching.DefaultConfig(),
	}
}

func (c Config) Validate() error {
	if c.MinUnknown < 1 {
		return errors.New("enrichment: minimum unknown dimensions must be positive")
	}
	if c.HighValueScore < 0 || c.HighValueScore > 100 {
		return errors.New("enrichment: high value score must be within 0..100")
	}
	if math.IsNaN(c.MinConfidence) || c.MinConfidence < 0 || c.MinConfidence > 1 {
		return errors.New("enrichment: minimum confidence must be within 0..1")
	}
	if c.MaxPerTick < 0 || c.MaxPerDay < 0 || c.MaxExcerptBytes < 0 {
		return errors.New("enrichment: bounds must be non-negative")
	}
	return c.Matching.Validate()
}

type DimensionVerdict struct {
	Dimension matching.Dimension `json:"dimension"`
	Verdict   candidates.Result  `json:"verdict"`
}

type MatchSummary struct {
	Score    int                  `json:"score"`
	Verdicts []DimensionVerdict   `json:"verdicts"`
	Unknown  []matching.Dimension `json:"unknown"`
}

type CandidateSummary struct {
	Skills           []string `json:"skills"`
	Seniority        string   `json:"seniority"`
	Languages        []string `json:"languages"`
	RemotePreference []string `json:"remote_preference"`
}

type Request struct {
	JobID          string           `json:"job_id"`
	ContentHash    string           `json:"content_hash"`
	ProfileVersion int64            `json:"profile_version"`
	Title          string           `json:"title"`
	Company        string           `json:"company"`
	Excerpt        string           `json:"excerpt"`
	Match          MatchSummary     `json:"match"`
	Candidate      CandidateSummary `json:"candidate"`
}

type Verdict struct {
	Dimension matching.Dimension `json:"dimension"`
	Verdict   candidates.Result  `json:"verdict"`
	Reason    string             `json:"reason"`
}

type Result struct {
	Verdicts     []Verdict `json:"verdicts"`
	Requirements []string  `json:"requirements"`
	Confidence   float64   `json:"confidence"`
	Model        string    `json:"model"`
	InputHash    string    `json:"input_hash"`
}

type Analyzer interface {
	Analyze(ctx context.Context, req Request) (Result, error)
}

type Noop struct{}

func (Noop) Analyze(context.Context, Request) (Result, error) { return Result{}, nil }

func NewRequest(cfg Config, profile candidates.CandidateProfile, prefs candidates.UserPreferences, job jobs.Job, match matching.Result) Request {
	req := Request{
		JobID:          job.JobID,
		ContentHash:    job.ContentHash,
		ProfileVersion: profile.Version,
		Title:          deref(job.Title),
		Company:        job.CompanyName,
		Excerpt:        bound(deref(job.Excerpt), excerptLimit(cfg)),
		Match:          MatchSummary{Score: match.Score},
		Candidate: CandidateSummary{
			Skills:           cloneStrings(profile.Skills),
			Seniority:        deref(profile.Seniority),
			Languages:        cloneStrings(profile.Languages),
			RemotePreference: cloneStrings(prefs.RemotePolicies),
		},
	}
	for _, d := range match.Dimensions {
		req.Match.Verdicts = append(req.Match.Verdicts, DimensionVerdict{Dimension: d.Dimension, Verdict: d.Verdict})
		if d.Verdict == candidates.Unknown {
			req.Match.Unknown = append(req.Match.Unknown, d.Dimension)
		}
	}
	return req
}

func Select(cfg Config, match matching.Result, mode rg.OperatingMode) bool {
	if !cfg.Enabled || cfg.Validate() != nil {
		return false
	}
	if mode != rg.Normal && mode != rg.Optimized {
		return false
	}
	if match.Rejected {
		return false
	}
	unknown := 0
	for _, d := range match.Dimensions {
		if d.Verdict == candidates.Unknown {
			unknown++
		}
	}
	return unknown >= cfg.MinUnknown || match.Score >= cfg.HighValueScore
}

type Budget struct {
	cfg  Config
	day  string
	tick int
	used int
}

func NewBudget(cfg Config) *Budget { return &Budget{cfg: cfg} }

func (b *Budget) BeginTick() { b.tick = 0 }

func (b *Budget) Counts() (tick, day int) { return b.tick, b.used }

func (b *Budget) Admit(match matching.Result, mode rg.OperatingMode, now time.Time) bool {
	if !Select(b.cfg, match, mode) {
		return false
	}
	day := now.UTC().Format("2006-01-02")
	if day != b.day {
		b.day, b.used = day, 0
	}
	if b.tick >= b.cfg.MaxPerTick || b.used >= b.cfg.MaxPerDay {
		return false
	}
	b.tick++
	b.used++
	return true
}

func Apply(cfg Config, match matching.Result, result Result) matching.Result {
	if cfg.Validate() != nil || math.IsNaN(result.Confidence) || result.Confidence < cfg.MinConfidence {
		return match
	}
	out := match
	out.Dimensions = slices.Clone(match.Dimensions)
	changed := false
	for _, v := range result.Verdicts {
		if applyVerdict(out.Dimensions, v, result) {
			changed = true
		}
	}
	if !changed {
		return match
	}
	out.Score = score(cfg.Matching.Weights, out.Dimensions)
	out.Notify = !out.Rejected && out.Score >= cfg.Matching.NotifyThreshold
	out.Explanation = explain(cfg, out, result.Requirements)
	return out
}

func applyVerdict(dimensions []matching.DimensionResult, v Verdict, result Result) bool {
	if v.Verdict != candidates.Compatible && v.Verdict != candidates.Incompatible {
		return false
	}
	for i := range dimensions {
		d := &dimensions[i]
		if d.Dimension != v.Dimension || d.Verdict != candidates.Unknown {
			continue
		}
		d.Verdict, d.Score = v.Verdict, 1
		if v.Verdict == candidates.Incompatible {
			d.Score = 0
		}
		d.Reason = aiReason(result, v.Reason)
		return true
	}
	return false
}

func aiReason(result Result, reason string) string {
	marker := "ai"
	if result.Model != "" {
		marker += " " + result.Model
	}
	return marker + ": " + bound(reason, MaxReasonBytes)
}

func score(weights matching.Weights, dimensions []matching.DimensionResult) int {
	total := int64(weights.Skills) + int64(weights.Seniority) + int64(weights.Geography) + int64(weights.Experience) + int64(weights.Languages)
	if total <= 0 {
		return 0
	}
	weighted := 0.0
	for _, d := range dimensions {
		weighted += float64(weightOf(weights, d.Dimension)) * d.Score
	}
	return clamp(100 * weighted / float64(total))
}

func weightOf(w matching.Weights, d matching.Dimension) int {
	switch d {
	case matching.Skills:
		return w.Skills
	case matching.Seniority:
		return w.Seniority
	case matching.Geography:
		return w.Geography
	case matching.Experience:
		return w.Experience
	case matching.Languages:
		return w.Languages
	default:
		return 0
	}
}

func clamp(value float64) int {
	rounded := math.Round(value)
	if rounded < 0 {
		return 0
	}
	if rounded > 100 {
		return 100
	}
	return int(rounded)
}

func explain(cfg Config, m matching.Result, requirements []string) []string {
	lines := make([]string, 0, len(m.Dimensions)+5)
	for _, d := range m.Dimensions {
		lines = append(lines, fmt.Sprintf("%s: %s (%.2f): %s", d.Dimension, d.Verdict, d.Score, d.Reason))
	}
	if len(m.MatchedSkills) > 0 {
		lines = append(lines, "matched skills: "+strings.Join(m.MatchedSkills, ", "))
	}
	if len(m.MissingSkills) > 0 {
		lines = append(lines, "missing skills: "+strings.Join(m.MissingSkills, ", "))
	}
	if len(requirements) > 0 {
		lines = append(lines, "ai requirements: "+strings.Join(requirements[:min(len(requirements), MaxRequirements)], ", "))
	}
	if m.Rejected {
		parts := make([]string, 0, len(m.RejectedBy))
		for _, d := range m.RejectedBy {
			parts = append(parts, string(d))
		}
		lines = append(lines, "rejected by hard dimensions: "+strings.Join(parts, ", "))
	}
	lines = append(lines, fmt.Sprintf("score %d, threshold %d, notify %t", m.Score, cfg.Matching.NotifyThreshold, m.Notify))
	return lines
}

func excerptLimit(cfg Config) int {
	if cfg.MaxExcerptBytes > 0 {
		return cfg.MaxExcerptBytes
	}
	return normalize.DefaultExcerptLimit
}

func bound(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func cloneStrings(values *[]string) []string {
	if values == nil {
		return nil
	}
	return slices.Clone(*values)
}
