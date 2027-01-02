package notify

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/telegram"
)

const (
	textLimit        = 4095
	valueLimit       = 160
	listItems        = 8
	listItemLimit    = 40
	explanationLimit = 1200
	explanationCost  = 7
	maxJobIDBytes    = 56
)

func Render(job jobs.Job, match candidates.JobMatch, company string, now time.Time) app.Message {
	return render(job, match, company, now, nil)
}

func RenderWithPhoto(job jobs.Job, match candidates.JobMatch, company string, now time.Time, photo *app.PlacePhoto) app.Message {
	return render(job, match, company, now, photo)
}

func render(job jobs.Job, match candidates.JobMatch, company string, now time.Time, photo *app.PlacePhoto) app.Message {
	head, tail := headLines(job, match, company, now), gapLines(match)
	hasPhoto := photo != nil && photo.URL != ""
	if hasPhoto {
		tail = append(tail, photoLine(*photo))
	}
	explanation := clipRunes(match.Explanation, explanationLimit)
	for {
		fixed := joinLines(head, tail)
		budget := textLimit - utf8.RuneCountInString(fixed) - explanationCost
		if budget >= 0 {
			msg := app.Message{Text: assemble(head, fitExplanation(explanation, budget), tail), Buttons: buttons(job)}
			if hasPhoto {
				msg.PreviewURL = photo.URL
			}
			return msg
		}
		var trimmed bool
		head, tail, hasPhoto, trimmed = trimLine(head, tail, hasPhoto)
		if !trimmed {
			return app.Message{Text: fixed, Buttons: buttons(job)}
		}
	}
}

func trimLine(head, tail []string, hasPhoto bool) ([]string, []string, bool, bool) {
	if len(tail) > 0 {
		if hasPhoto && len(tail) == 1 {
			hasPhoto = false
		}
		return head, tail[:len(tail)-1], hasPhoto, true
	}
	if len(head) > 0 {
		return head[:len(head)-1], tail, hasPhoto, true
	}
	return head, tail, hasPhoto, false
}

func Place(job jobs.Job) string {
	if job.Location == nil || len(*job.Location) == 0 {
		return ""
	}
	first := (*job.Location)[0]
	if before, _, ok := strings.Cut(first, ","); ok {
		first = before
	}
	first = strings.TrimSpace(first)
	if first == "" || utf8.RuneCountInString(first) > valueLimit || strings.Contains(strings.ToLower(first), "remote") {
		return ""
	}
	return first
}

func photoLine(photo app.PlacePhoto) string {
	return "Photo: " + telegram.Link(photo.PageURL, photo.Credit) + ", Wikimedia Commons"
}

func headLines(job jobs.Job, match candidates.JobMatch, company string, now time.Time) []string {
	var lines []string
	add := func(label, value string) {
		if value == "" {
			return
		}
		lines = append(lines, label+telegram.Escape(value))
	}
	add("Title: ", clipRunes(deref(job.Title), valueLimit))
	name := company
	if strings.TrimSpace(name) == "" {
		name = job.CompanyName
	}
	add("Company: ", clipRunes(name, valueLimit))
	add("Location: ", list(job.Location))
	if job.RemotePolicy != nil {
		add("Remote: ", string(*job.RemotePolicy))
	}
	if job.EmploymentType != nil {
		add("Employment: ", string(*job.EmploymentType))
	}
	if match.JobID != "" {
		add("Match: ", strconv.FormatFloat(match.Score, 'f', -1, 64)+"/100")
	}
	add("Skills: ", list(job.RequiredSkills))
	add("Experience: ", experience(job))
	add("Salary: ", salary(job.Salary))
	if job.PublishedAt != nil {
		add("Posted: ", posted(*job.PublishedAt, now))
	} else if !job.FirstObservedAt.IsZero() {
		add("First seen: ", posted(job.FirstObservedAt, now))
	}
	if label, ok := sources.Attribution(job.SourceID); ok && job.CanonicalURL != nil && *job.CanonicalURL != "" {
		lines = append(lines, "Source: "+telegram.Link(*job.CanonicalURL, label))
	}
	return lines
}

func gapLines(match candidates.JobMatch) []string {
	gaps := list(&match.MissingSkills)
	if gaps == "" {
		return nil
	}
	return []string{"Gaps: " + telegram.Escape(gaps)}
}

func joinLines(head, tail []string) string {
	lines := make([]string, 0, len(head)+len(tail))
	lines = append(lines, head...)
	lines = append(lines, tail...)
	return strings.Join(lines, "\n")
}

func assemble(head []string, explanation string, tail []string) string {
	lines := make([]string, 0, len(head)+len(tail)+1)
	lines = append(lines, head...)
	if explanation != "" {
		lines = append(lines, "Why: "+explanation)
	}
	lines = append(lines, tail...)
	return strings.Join(lines, "\n")
}

func fitExplanation(raw string, budget int) string {
	if raw == "" || budget <= 1 {
		return ""
	}
	var b strings.Builder
	used, truncated := 0, false
	for _, r := range raw {
		escaped := telegram.Escape(string(r))
		n := utf8.RuneCountInString(escaped)
		if used+n > budget-1 {
			truncated = true
			break
		}
		b.WriteString(escaped)
		used += n
	}
	if b.Len() == 0 {
		return ""
	}
	if truncated {
		b.WriteString("…")
	}
	return b.String()
}

func clipRunes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	n := 0
	for i := range s {
		if n == limit {
			return s[:i]
		}
		n++
	}
	return s
}

func list(values *[]string) string {
	if values == nil || len(*values) == 0 {
		return ""
	}
	parts := make([]string, 0, min(len(*values), listItems))
	for _, value := range *values {
		if len(parts) == listItems {
			break
		}
		if clipped := clipRunes(value, listItemLimit); clipped != "" {
			parts = append(parts, clipped)
		}
	}
	return strings.Join(parts, ", ")
}

func experience(job jobs.Job) string {
	low, high := job.ExperienceMinYears, job.ExperienceMaxYears
	switch {
	case low != nil && high != nil:
		if *low == *high {
			return years(*low)
		}
		return number(*low) + "-" + number(*high) + " years"
	case low != nil:
		return "at least " + years(*low)
	case high != nil:
		return "up to " + years(*high)
	default:
		return ""
	}
}

func years(v float64) string { return number(v) + " years" }

func number(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func salary(s jobs.Salary) string {
	var parts []string
	switch {
	case s.SalaryMin != nil && s.SalaryMax != nil:
		parts = append(parts, *s.SalaryMin+"-"+*s.SalaryMax)
	case s.SalaryMin != nil:
		parts = append(parts, "from "+*s.SalaryMin)
	case s.SalaryMax != nil:
		parts = append(parts, "up to "+*s.SalaryMax)
	}
	if s.Currency != nil && strings.TrimSpace(*s.Currency) != "" {
		parts = append(parts, strings.TrimSpace(*s.Currency))
	}
	if s.SalaryPeriod != nil {
		parts = append(parts, string(*s.SalaryPeriod))
	}
	return clipRunes(strings.Join(parts, " "), valueLimit)
}

func Age(t, now time.Time) string {
	if t.IsZero() || t.After(now) {
		return ""
	}
	switch days := jobs.DaysSince(t, now); days {
	case 0:
		return "today"
	case 1:
		return "1 day ago"
	default:
		return strconv.Itoa(days) + " days ago"
	}
}

func posted(t, now time.Time) string {
	date := t.UTC().Format("2006-01-02")
	if age := Age(t, now); age != "" {
		return age + " (" + date + ")"
	}
	return date
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func buttons(job jobs.Job) [][]app.Button {
	var row1, row2, row3 []app.Button
	if target := ApplyURL(job); target != "" {
		row1 = append(row1, app.Button{Text: "Apply", URL: target})
	}
	if len(job.JobID) <= maxJobIDBytes {
		row1 = append(row1,
			app.Button{Text: "Save", Data: "save:" + job.JobID},
			app.Button{Text: "Ignore", Data: "ignore:" + job.JobID})
		row2 = append(row2,
			app.Button{Text: "Mark as applied", Data: "applied:" + job.JobID},
			app.Button{Text: "More like this", Data: "more:" + job.JobID},
			app.Button{Text: "Less like this", Data: "less:" + job.JobID})
		row3 = append(row3, app.Button{Text: "Draft application", Data: "prep:" + job.JobID})
	}
	return slices.DeleteFunc([][]app.Button{row1, row2, row3}, func(row []app.Button) bool { return len(row) == 0 })
}

func ApplyURL(job jobs.Job) string {
	for _, raw := range []*string{job.OriginalApplicationURL, job.CanonicalURL} {
		if raw == nil {
			continue
		}
		u, err := url.Parse(*raw)
		if err != nil || !u.IsAbs() || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
			continue
		}
		return *raw
	}
	return ""
}
