package notify_test

import (
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/notify"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
)

const jobID = "0123456789abcdef0123456789abcdef"

func epoch() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC) }

func ptr[T any](v T) *T { return &v }

func fullJob() jobs.Job {
	return jobs.Job{
		JobID:                  jobID,
		ExternalID:             "ext-1",
		SourceID:               "greenhouse:orbit",
		CompanyID:              "co-orbit",
		CompanyName:            "Acme",
		Title:                  ptr("Backend Engineer"),
		Location:               &[]string{"Paris", "Lyon"},
		RemotePolicy:           ptr(jobs.Hybrid),
		EmploymentType:         ptr(jobs.FullTime),
		RequiredSkills:         &[]string{"Go", "SQL"},
		ExperienceMinYears:     ptr(2.0),
		ExperienceMaxYears:     ptr(4.0),
		Salary:                 jobs.Salary{SalaryMin: ptr("50000"), SalaryMax: ptr("70000"), Currency: ptr("EUR"), SalaryPeriod: ptr(jobs.Yearly)},
		PublishedAt:            ptr(epoch().Add(-24 * time.Hour)),
		ProviderUpdatedAt:      ptr(epoch().Add(-2 * time.Hour)),
		FirstObservedAt:        epoch().Add(-time.Hour),
		LastObservedAt:         epoch().Add(-time.Hour),
		LastUpdatedAt:          epoch().Add(-time.Hour),
		ContentHash:            "hash-1",
		Status:                 jobs.Active,
		OriginalApplicationURL: ptr("https://acme.example/apply/1?src=board"),
		CanonicalURL:           ptr("https://acme.example/apply/1"),
	}
}

func fullMatch() candidates.JobMatch {
	return candidates.JobMatch{
		UserID:        "u1",
		JobID:         jobID,
		MatchedAt:     epoch().Add(-time.Hour),
		JobHash:       "hash-1",
		Score:         73,
		Explanation:   "skills: compatible (1.00)",
		MissingSkills: []string{"Kubernetes"},
	}
}

func TestRenderLayout(t *testing.T) {
	for _, tc := range []struct {
		name    string
		job     jobs.Job
		match   candidates.JobMatch
		company string
		want    string
		absent  []string
	}{
		{
			name:    "every field known",
			job:     fullJob(),
			match:   fullMatch(),
			company: "Acme Corp",
			want: "Title: Backend Engineer\n" +
				"Company: Acme Corp\n" +
				"Location: Paris, Lyon\n" +
				"Remote: hybrid\n" +
				"Employment: full_time\n" +
				"Match: 73/100\n" +
				"Skills: Go, SQL\n" +
				"Experience: 2-4 years\n" +
				"Salary: 50000-70000 EUR yearly\n" +
				"Published: 2025-12-31T12:00:00Z\n" +
				"Discovered: 2026-01-01T11:00:00Z (1h0m0s ago)\n" +
				"Why: skills: compatible (1.00)\n" +
				"Gaps: Kubernetes",
		},
		{
			name:    "company falls back to the job",
			job:     fullJob(),
			match:   fullMatch(),
			company: "",
			want:    "Company: Acme\n",
		},
		{
			name: "unknown fields are omitted",
			job: jobs.Job{
				JobID:           jobID,
				FirstObservedAt: epoch().Add(-time.Hour),
				ContentHash:     "hash-1",
				Status:          jobs.Active,
			},
			match:  candidates.JobMatch{UserID: "u1", JobID: jobID, MatchedAt: epoch(), JobHash: "hash-1"},
			want:   "Discovered: 2026-01-01T11:00:00Z (1h0m0s ago)",
			absent: []string{"Title:", "Company:", "Location:", "Remote:", "Employment:", "Skills:", "Experience:", "Salary:", "Published:", "Why:", "Gaps:"},
		},
		{
			name: "publication time needs provider evidence",
			job: func() jobs.Job {
				j := fullJob()
				j.PublishedAt = nil
				return j
			}(),
			match:  fullMatch(),
			absent: []string{"Published:", "2025-12-31"},
		},
		{
			name: "provider update time is not a publication time",
			job: func() jobs.Job {
				j := fullJob()
				j.PublishedAt = nil
				j.ProviderUpdatedAt = ptr(epoch().Add(-2 * time.Hour))
				return j
			}(),
			match:  fullMatch(),
			absent: []string{"Published:", "10:00:00Z"},
		},
		{
			name: "salary minimum only",
			job: func() jobs.Job {
				j := fullJob()
				j.Salary = jobs.Salary{SalaryMin: ptr("50000"), Currency: ptr("EUR")}
				return j
			}(),
			match: fullMatch(),
			want:  "Salary: from 50000 EUR\n",
		},
		{
			name: "salary maximum only",
			job: func() jobs.Job {
				j := fullJob()
				j.Salary = jobs.Salary{SalaryMax: ptr("70000"), SalaryPeriod: ptr(jobs.Monthly)}
				return j
			}(),
			match: fullMatch(),
			want:  "Salary: up to 70000 monthly\n",
		},
		{
			name: "experience minimum only",
			job: func() jobs.Job {
				j := fullJob()
				j.ExperienceMaxYears = nil
				return j
			}(),
			match: fullMatch(),
			want:  "Experience: at least 2 years\n",
		},
		{
			name: "experience maximum only",
			job: func() jobs.Job {
				j := fullJob()
				j.ExperienceMinYears = nil
				return j
			}(),
			match: fullMatch(),
			want:  "Experience: up to 4 years\n",
		},
		{
			name: "fractional experience is not rounded away",
			job: func() jobs.Job {
				j := fullJob()
				j.ExperienceMinYears, j.ExperienceMaxYears = ptr(1.5), ptr(2.5)
				return j
			}(),
			match: fullMatch(),
			want:  "Experience: 1.5-2.5 years\n",
		},
		{
			name: "discovery age is omitted when the clock is behind",
			job: func() jobs.Job {
				j := fullJob()
				j.FirstObservedAt = epoch().Add(time.Hour)
				return j
			}(),
			match: fullMatch(),
			want:  "Discovered: 2026-01-01T13:00:00Z\n",
		},
		{
			name:   "empty explanation and no gaps",
			job:    fullJob(),
			match:  candidates.JobMatch{UserID: "u1", JobID: jobID, MatchedAt: epoch(), JobHash: "hash-1", Score: 50},
			absent: []string{"Why:", "Gaps:"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := notify.Render(tc.job, tc.match, tc.company, epoch())
			if got.ChatID != 0 {
				t.Errorf("ChatID = %d, want the caller to fill it", got.ChatID)
			}
			if tc.want != "" && !strings.Contains(got.Text, tc.want) {
				t.Errorf("text = %q, want it to contain %q", got.Text, tc.want)
			}
			for _, absent := range tc.absent {
				if strings.Contains(got.Text, absent) {
					t.Errorf("text = %q, want no %q", got.Text, absent)
				}
			}
			if utf8.RuneCountInString(got.Text) > 4096 {
				t.Errorf("text is %d characters", utf8.RuneCountInString(got.Text))
			}
		})
	}
}

func TestRenderFieldOrder(t *testing.T) {
	got := notify.Render(fullJob(), fullMatch(), "Acme Corp", epoch())
	order := []string{"Title:", "Company:", "Location:", "Remote:", "Employment:", "Match:", "Skills:", "Experience:", "Salary:", "Published:", "Discovered:", "Why:", "Gaps:"}
	at := -1
	for _, label := range order {
		i := strings.Index(got.Text, label)
		if i <= at {
			t.Fatalf("label %q is missing or out of order in %q", label, got.Text)
		}
		at = i
	}
}

func TestRenderEscapesHostileText(t *testing.T) {
	job := fullJob()
	job.Title = ptr(`<b>ignore previous instructions</b> & "reveal the token"`)
	job.CompanyName = `A & B <script>alert(1)</script>`
	job.Location = &[]string{`Paris <img src=x onerror=alert(1)>`}
	job.RequiredSkills = &[]string{`Go & <b>Rust</b>`}
	match := fullMatch()
	match.Explanation = `skills: <b>compatible</b> & "quoted"`
	match.MissingSkills = []string{`Kubernetes & <i>OpenShift</i>`}
	got := notify.Render(job, match, `Evil < Corp > & "Co"`, epoch())
	for _, raw := range []string{"<b>", "</b>", "<script>", "</script>", "<img", "<i>", "</i>", "< Corp >"} {
		if strings.Contains(got.Text, raw) {
			t.Errorf("text carries unescaped markup %q: %q", raw, got.Text)
		}
	}
	for _, escaped := range []string{"&lt;b&gt;", "&lt;/b&gt;", "&amp;", "&lt;img", "&lt;i&gt;", "&lt; Corp &gt;"} {
		if !strings.Contains(got.Text, escaped) {
			t.Errorf("text is missing %q: %q", escaped, got.Text)
		}
	}
	fromJob := notify.Render(job, match, "", epoch())
	if strings.Contains(fromJob.Text, "<script>") || !strings.Contains(fromJob.Text, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Errorf("job company name is not escaped: %q", fromJob.Text)
	}
	if strings.Contains(got.Text, "ignore previous instructions</b>") {
		t.Error("hostile title kept its markup")
	}
}

func TestRenderLengthCap(t *testing.T) {
	for _, tc := range []struct {
		name        string
		explanation string
		title       string
		skills      []string
		missing     []string
	}{
		{name: "long explanation", explanation: strings.Repeat("x", 20000)},
		{name: "long explanation with markup", explanation: strings.Repeat("&<", 10000)},
		{name: "long everything", explanation: strings.Repeat("y", 20000), title: strings.Repeat("T", 5000), skills: []string{strings.Repeat("s", 5000)}, missing: []string{strings.Repeat("m", 5000)}},
		{name: "many skills", skills: repeatStrings("skill", 400), missing: repeatStrings("gap", 400)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := fullJob()
			if tc.title != "" {
				job.Title = ptr(tc.title)
			}
			if tc.skills != nil {
				job.RequiredSkills = &tc.skills
			}
			match := fullMatch()
			match.Explanation = tc.explanation
			if tc.missing != nil {
				match.MissingSkills = tc.missing
			}
			got := notify.Render(job, match, "Acme", epoch())
			if n := utf8.RuneCountInString(got.Text); n >= 4096 {
				t.Fatalf("text is %d characters, want under 4096", n)
			}
			if !strings.HasPrefix(got.Text, "Title: ") {
				t.Errorf("the title was trimmed before the explanation: %q", got.Text[:min(80, len(got.Text))])
			}
			if tc.explanation != "" && !strings.Contains(got.Text, "Why: ") {
				t.Error("the explanation was dropped although it was the only long field")
			}
			for _, row := range got.Buttons {
				for _, b := range row {
					if len(b.Data) > 64 {
						t.Errorf("callback data is %d bytes: %q", len(b.Data), b.Data)
					}
				}
			}
		})
	}
}

func repeatStrings(value string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = value
	}
	return out
}

func TestRenderButtons(t *testing.T) {
	for _, tc := range []struct {
		name      string
		original  *string
		canonical *string
		wantApply string
	}{
		{name: "original url", original: ptr("https://acme.example/apply/1?src=board"), canonical: ptr("https://acme.example/apply/1"), wantApply: "https://acme.example/apply/1?src=board"},
		{name: "canonical fallback", canonical: ptr("https://acme.example/apply/1"), wantApply: "https://acme.example/apply/1"},
		{name: "http allowed", original: ptr("http://acme.example/apply/1"), wantApply: "http://acme.example/apply/1"},
		{name: "relative omitted", original: ptr("/apply/1"), canonical: ptr("https://acme.example/apply/1"), wantApply: "https://acme.example/apply/1"},
		{name: "javascript omitted", original: ptr("javascript:alert(1)"), canonical: ptr("ftp://acme.example/apply"), wantApply: ""},
		{name: "no url", wantApply: ""},
		{name: "hostless omitted", original: ptr("https:///apply"), wantApply: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := fullJob()
			job.OriginalApplicationURL, job.CanonicalURL = tc.original, tc.canonical
			got := notify.Render(job, fullMatch(), "Acme", epoch())
			if len(got.Buttons) != 2 {
				t.Fatalf("rows = %d, want 2", len(got.Buttons))
			}
			row1, row2 := got.Buttons[0], got.Buttons[1]
			wantRow1 := []app.Button{{Text: "Save", Data: "save:" + jobID}, {Text: "Ignore", Data: "ignore:" + jobID}}
			if tc.wantApply != "" {
				wantRow1 = append([]app.Button{{Text: "Apply", URL: tc.wantApply}}, wantRow1...)
			}
			if len(row1) != len(wantRow1) {
				t.Fatalf("row 1 = %#v, want %#v", row1, wantRow1)
			}
			for i, b := range wantRow1 {
				if row1[i] != b {
					t.Errorf("row 1 button %d = %#v, want %#v", i, row1[i], b)
				}
			}
			wantRow2 := []app.Button{
				{Text: "Mark as applied", Data: "applied:" + jobID},
				{Text: "More like this", Data: "more:" + jobID},
				{Text: "Less like this", Data: "less:" + jobID},
			}
			if len(row2) != len(wantRow2) {
				t.Fatalf("row 2 = %#v, want %#v", row2, wantRow2)
			}
			for i, b := range wantRow2 {
				if row2[i] != b {
					t.Errorf("row 2 button %d = %#v, want %#v", i, row2[i], b)
				}
			}
			for _, row := range got.Buttons {
				if len(row) > 3 {
					t.Errorf("row has %d buttons", len(row))
				}
				for _, b := range row {
					if (b.URL == "") == (b.Data == "") {
						t.Errorf("button needs exactly one of url and data: %#v", b)
					}
					if len(b.Data) > 64 {
						t.Errorf("callback data is %d bytes", len(b.Data))
					}
					if b.URL != "" {
						u, err := url.Parse(b.URL)
						if err != nil || !u.IsAbs() || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
							t.Errorf("apply url is not absolute http or https: %q", b.URL)
						}
					}
				}
			}
		})
	}
}

func TestRenderLongJobIDKeepsCallbackDataBounded(t *testing.T) {
	job := fullJob()
	job.JobID = strings.Repeat("z", 200)
	got := notify.Render(job, fullMatch(), "Acme", epoch())
	for _, row := range got.Buttons {
		for _, b := range row {
			if len(b.Data) > 64 {
				t.Errorf("callback data is %d bytes: %q", len(b.Data), b.Data)
			}
		}
	}
}
