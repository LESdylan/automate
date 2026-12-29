package automation

import (
	"strings"
	"time"

	"github.com/univers42/jobRadar42/internal/domain/applications"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/domain/matching"
)

type Health struct {
	Status string `json:"status"`
	Paused bool   `json:"paused"`
	Mode   string `json:"mode"`
}

type EventPage struct {
	Events     []events.Envelope `json:"events"`
	NextCursor *string           `json:"next_cursor"`
}

type AckRequest struct {
	Consumer string `json:"consumer"`
	After    string `json:"after"`
}

type AckResult struct {
	Consumer string `json:"consumer"`
	After    string `json:"after"`
}

type Verdict struct {
	Result   string  `json:"result"`
	Score    float64 `json:"score"`
	Evidence string  `json:"evidence,omitempty"`
}

type Verdicts struct {
	Category       Verdict `json:"category"`
	Seniority      Verdict `json:"seniority"`
	EmploymentType Verdict `json:"employment_type"`
	Geography      Verdict `json:"geography"`
	Skills         Verdict `json:"skills"`
	Experience     Verdict `json:"experience"`
	Languages      Verdict `json:"languages"`
}

type Match struct {
	UserID        string    `json:"user_id"`
	JobID         string    `json:"job_id"`
	Score         float64   `json:"score"`
	Rejected      bool      `json:"rejected"`
	MatchedAt     time.Time `json:"matched_at"`
	Explanation   string    `json:"explanation"`
	MatchedSkills []string  `json:"matched_skills"`
	MissingSkills []string  `json:"missing_skills"`
	Verdicts      Verdicts  `json:"verdicts"`
}

type MatchPage struct {
	Matches    []Match `json:"matches"`
	NextCursor *string `json:"next_cursor"`
}

func verdictOf(v candidates.Verdict) Verdict {
	out := Verdict{Result: string(v.Result), Score: v.Score}
	if v.Evidence != nil {
		out.Evidence = clip(*v.Evidence, 512)
	}
	if out.Result == "" {
		out.Result = string(candidates.Unknown)
		out.Score = 0.5
	}
	return out
}

func unknownVerdict() Verdict {
	return Verdict{Result: string(candidates.Unknown), Score: 0.5}
}

func verdictsOf(m candidates.JobMatch) Verdicts {
	out := Verdicts{
		Category: unknownVerdict(), Seniority: unknownVerdict(), EmploymentType: unknownVerdict(),
		Geography: unknownVerdict(), Skills: unknownVerdict(), Experience: unknownVerdict(), Languages: unknownVerdict(),
	}
	for name, v := range m.Verdicts {
		switch matching.Dimension(name) {
		case matching.Category:
			out.Category = verdictOf(v)
		case matching.Seniority:
			out.Seniority = verdictOf(v)
		case matching.EmploymentType:
			out.EmploymentType = verdictOf(v)
		case matching.Geography:
			out.Geography = verdictOf(v)
		case matching.Skills:
			out.Skills = verdictOf(v)
		case matching.Experience:
			out.Experience = verdictOf(v)
		case matching.Languages:
			out.Languages = verdictOf(v)
		}
	}
	return out
}

func capped(values []string, limit int) []string {
	if values == nil {
		return []string{}
	}
	if len(values) > limit {
		values = values[:limit]
	}
	return values
}

func matchOf(m candidates.JobMatch) Match {
	return Match{
		UserID: m.UserID, JobID: m.JobID, Score: m.Score, Rejected: m.Rejected, MatchedAt: m.MatchedAt.UTC(),
		Explanation: clip(m.Explanation, 4096), Verdicts: verdictsOf(m),
		MatchedSkills: capped(m.MatchedSkills, 100), MissingSkills: capped(m.MissingSkills, 100),
	}
}

type RecordedTransition struct {
	From     *string   `json:"from"`
	To       string    `json:"to"`
	At       time.Time `json:"at"`
	Actor    string    `json:"actor"`
	ActionID string    `json:"action_id"`
}

type Application struct {
	UserID         string               `json:"user_id"`
	JobID          string               `json:"job_id"`
	State          string               `json:"state"`
	ChangedAt      time.Time            `json:"changed_at"`
	NeedsAttention bool                 `json:"needs_attention"`
	History        []RecordedTransition `json:"history"`
}

type ApplicationPage struct {
	Applications []Application `json:"applications"`
	NextCursor   *string       `json:"next_cursor"`
}

type ApplicationQuery struct {
	UserID         string
	State          string
	NeedsAttention *bool
	After          string
	Limit          int
}

func (s *Service) applicationOf(a applications.Application) Application {
	history := a.History
	if len(history) > 256 {
		history = history[len(history)-256:]
	}
	out := Application{
		UserID: a.UserID, JobID: a.JobID, State: string(a.State), ChangedAt: a.ChangedAt.UTC(),
		NeedsAttention: s.needsAttention(a), History: make([]RecordedTransition, 0, len(history)),
	}
	for _, h := range history {
		var from *string
		if h.From != nil {
			from = new(string(*h.From))
		}
		out.History = append(out.History, RecordedTransition{
			From: from, To: string(h.To), At: h.At.UTC(), Actor: h.Actor, ActionID: h.ActionID,
		})
	}
	return out
}

func (s *Service) needsAttention(a applications.Application) bool {
	if a.State != applications.Applied && a.State != applications.Interview {
		return false
	}
	return !s.now().Before(a.ChangedAt.Add(s.cfg.FollowUpAfter))
}

type ApplicationStatusRequest struct {
	UserID string  `json:"user_id,omitempty"`
	JobID  string  `json:"job_id"`
	To     string  `json:"to"`
	Actor  string  `json:"actor"`
	Note   *string `json:"note,omitempty"`
}

type ApplicationStatusResult struct {
	UserID    string    `json:"user_id"`
	JobID     string    `json:"job_id"`
	State     string    `json:"state"`
	ChangedAt time.Time `json:"changed_at"`
}

type IngestPosting struct {
	ExternalID        string    `json:"external_id"`
	Title             string    `json:"title"`
	ListingURL        *string   `json:"listing_url,omitempty"`
	ApplyURL          *string   `json:"apply_url,omitempty"`
	Excerpt           *string   `json:"excerpt,omitempty"`
	Locations         *[]string `json:"locations,omitempty"`
	Remote            *bool     `json:"remote,omitempty"`
	WorkplaceType     *string   `json:"workplace_type,omitempty"`
	EmploymentType    *string   `json:"employment_type,omitempty"`
	Language          *string   `json:"language,omitempty"`
	PublishedAt       *string   `json:"published_at,omitempty"`
	ProviderUpdatedAt *string   `json:"provider_updated_at,omitempty"`
	SalaryMin         *string   `json:"salary_min,omitempty"`
	SalaryMax         *string   `json:"salary_max,omitempty"`
	Currency          *string   `json:"currency,omitempty"`
	SalaryPeriod      *string   `json:"salary_period,omitempty"`
}

type IngestRequest struct {
	SourceID string          `json:"source_id"`
	Postings []IngestPosting `json:"postings"`
}

type IngestResultItem struct {
	ExternalID string  `json:"external_id"`
	JobID      *string `json:"job_id"`
	Status     string  `json:"status"`
	Reason     *string `json:"reason"`
}

type IngestResult struct {
	Results []IngestResultItem `json:"results"`
}

type SourceCandidate struct {
	Provider    string `json:"provider"`
	Token       string `json:"token"`
	CompanyName string `json:"company_name,omitempty"`
}

type SourceCandidatesRequest struct {
	Candidates []SourceCandidate `json:"candidates"`
}

type SourceCandidateResult struct {
	SourceID         string  `json:"source_id"`
	Provider         string  `json:"provider"`
	Token            string  `json:"token"`
	ValidationResult string  `json:"validation_result"`
	State            string  `json:"state"`
	Reason           *string `json:"reason"`
}

type SourceCandidatesResult struct {
	Candidates []SourceCandidateResult `json:"candidates"`
}

type ResourceStatus struct {
	Name            string  `json:"name"`
	Unit            string  `json:"unit"`
	Period          string  `json:"period"`
	Class           string  `json:"class"`
	Limit           int64   `json:"limit"`
	Cutoff          int64   `json:"cutoff"`
	EmergencyCutoff int64   `json:"emergency_cutoff"`
	Used            int64   `json:"used"`
	Claimed         int64   `json:"claimed"`
	Utilization     float64 `json:"utilization"`
	Forecast        int64   `json:"forecast"`
}

type StatusReport struct {
	Mode        string           `json:"mode"`
	Paused      bool             `json:"paused"`
	ManualPause bool             `json:"manual_pause"`
	Reason      *string          `json:"reason"`
	Actor       *string          `json:"actor"`
	ChangedAt   *time.Time       `json:"changed_at"`
	Resources   []ResourceStatus `json:"resources"`
}

type EnrichmentFields struct {
	Title              *string   `json:"title,omitempty"`
	Seniority          *string   `json:"seniority,omitempty"`
	EmploymentType     *string   `json:"employment_type,omitempty"`
	RemotePolicy       *string   `json:"remote_policy,omitempty"`
	RequiredSkills     *[]string `json:"required_skills,omitempty"`
	PreferredSkills    *[]string `json:"preferred_skills,omitempty"`
	ExperienceMinYears *float64  `json:"experience_min_years,omitempty"`
	ExperienceMaxYears *float64  `json:"experience_max_years,omitempty"`
	Languages          *[]string `json:"languages,omitempty"`
	Location           *[]string `json:"location,omitempty"`
}

type EnrichmentRequest struct {
	JobID         string           `json:"job_id"`
	Model         string           `json:"model"`
	SchemaVersion int              `json:"schema_version"`
	Fields        EnrichmentFields `json:"fields"`
}

type EnrichmentResult struct {
	JobID  string  `json:"job_id"`
	Status string  `json:"status"`
	Reason *string `json:"reason"`
}

type RunRequest struct {
	Reason string `json:"reason,omitempty"`
}

type RunResult struct {
	Status string `json:"status"`
	RunID  string `json:"run_id"`
}

func clip(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && (value[cut]&0xC0) == 0x80 {
		cut--
	}
	return value[:cut]
}

func joinExplanation(lines []string) string {
	return clip(strings.Join(lines, "\n"), 4096)
}
