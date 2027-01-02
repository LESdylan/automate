package notify_test

import (
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/notify"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/normalize"
	"github.com/LESdylan/automate/internal/domain/sources"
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
				"Posted: 1 day ago (2025-12-31)\n" +
				"Why: skills: compatible (1.00)\n" +
				"Gaps: Kubernetes",
			absent: []string{"Published:", "Discovered:", "First seen:"},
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
			want:   "First seen: today (2026-01-01)",
			absent: []string{"Title:", "Company:", "Location:", "Remote:", "Employment:", "Skills:", "Experience:", "Salary:", "Posted:", "Published:", "Discovered:", "Why:", "Gaps:"},
		},
		{
			name: "publication time needs provider evidence",
			job: func() jobs.Job {
				j := fullJob()
				j.PublishedAt = nil
				return j
			}(),
			match:  fullMatch(),
			want:   "First seen: today (2026-01-01)\n",
			absent: []string{"Posted:", "Published:", "2025-12-31"},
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
			want:   "First seen: today (2026-01-01)\n",
			absent: []string{"Posted:", "Published:", "10:00:00Z"},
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
			name: "published after now prints date only",
			job: func() jobs.Job {
				j := fullJob()
				j.PublishedAt = ptr(epoch().Add(time.Hour))
				return j
			}(),
			match:  fullMatch(),
			want:   "Posted: 2026-01-01\n",
			absent: []string{"today", "ago", "First seen:"},
		},
		{
			name: "first seen after now prints date only",
			job: func() jobs.Job {
				j := fullJob()
				j.PublishedAt = nil
				j.FirstObservedAt = epoch().Add(time.Hour)
				return j
			}(),
			match:  fullMatch(),
			want:   "First seen: 2026-01-01\n",
			absent: []string{"today", "ago"},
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
			assertRenderLayout(t, got, tc.want, tc.absent)
		})
	}
}

func assertRenderLayout(t *testing.T, got app.Message, want string, absent []string) {
	t.Helper()
	if got.ChatID != 0 {
		t.Errorf("ChatID = %d, want the caller to fill it", got.ChatID)
	}
	if want != "" && !strings.Contains(got.Text, want) {
		t.Errorf("text = %q, want it to contain %q", got.Text, want)
	}
	for _, a := range absent {
		if strings.Contains(got.Text, a) {
			t.Errorf("text = %q, want no %q", got.Text, a)
		}
	}
	if utf8.RuneCountInString(got.Text) > 4096 {
		t.Errorf("text is %d characters", utf8.RuneCountInString(got.Text))
	}
}

func TestRenderFieldOrder(t *testing.T) {
	got := notify.Render(fullJob(), fullMatch(), "Acme Corp", epoch())
	order := []string{"Title:", "Company:", "Location:", "Remote:", "Employment:", "Match:", "Skills:", "Experience:", "Salary:", "Posted:", "Why:", "Gaps:"}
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
			assertRenderCapped(t, got, tc.explanation != "")
		})
	}
}

func assertRenderCapped(t *testing.T, got app.Message, hasExplanation bool) {
	t.Helper()
	if n := utf8.RuneCountInString(got.Text); n >= 4096 {
		t.Fatalf("text is %d characters, want under 4096", n)
	}
	if !strings.HasPrefix(got.Text, "Title: ") {
		t.Errorf("the title was trimmed before the explanation: %q", got.Text[:min(80, len(got.Text))])
	}
	if hasExplanation && !strings.Contains(got.Text, "Why: ") {
		t.Error("the explanation was dropped although it was the only long field")
	}
	for _, row := range got.Buttons {
		for _, b := range row {
			if len(b.Data) > 64 {
				t.Errorf("callback data is %d bytes: %q", len(b.Data), b.Data)
			}
		}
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
			if len(got.Buttons) != 3 {
				t.Fatalf("rows = %d, want 3", len(got.Buttons))
			}
			wantRow1 := []app.Button{{Text: "Save", Data: "save:" + jobID}, {Text: "Ignore", Data: "ignore:" + jobID}}
			if tc.wantApply != "" {
				wantRow1 = append([]app.Button{{Text: "Apply", URL: tc.wantApply}}, wantRow1...)
			}
			assertButtonRow(t, got.Buttons[0], wantRow1, "row 1")
			wantRow2 := []app.Button{
				{Text: "Mark as applied", Data: "applied:" + jobID},
				{Text: "More like this", Data: "more:" + jobID},
				{Text: "Less like this", Data: "less:" + jobID},
			}
			assertButtonRow(t, got.Buttons[1], wantRow2, "row 2")
			assertButtonRow(t, got.Buttons[2], []app.Button{{Text: "Draft application", Data: "prep:" + jobID}}, "row 3")
			assertButtonConstraints(t, got.Buttons)
		})
	}
}

func assertButtonRow(t *testing.T, got, want []app.Button, label string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %#v, want %#v", label, got, want)
	}
	for i, b := range want {
		if got[i] != b {
			t.Errorf("%s button %d = %#v, want %#v", label, i, got[i], b)
		}
	}
}

func assertButtonConstraints(t *testing.T, rows [][]app.Button) {
	t.Helper()
	for _, row := range rows {
		if len(row) > 3 {
			t.Errorf("row has %d buttons", len(row))
		}
		for _, b := range row {
			assertButtonConstraint(t, b)
		}
	}
}

func assertButtonConstraint(t *testing.T, b app.Button) {
	t.Helper()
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

func TestAge(t *testing.T) {
	now := time.Date(2026, 1, 10, 0, 10, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		t    time.Time
		want string
	}{
		{"zero", time.Time{}, ""},
		{"after now", now.Add(time.Minute), ""},
		{"same day", time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC), "today"},
		{"yesterday late UTC", time.Date(2026, 1, 9, 23, 50, 0, 0, time.UTC), "1 day ago"},
		{"five days ago", time.Date(2026, 1, 5, 22, 0, 0, 0, time.UTC), "5 days ago"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := notify.Age(tc.t, now); got != tc.want {
				t.Errorf("Age(%v, %v) = %q, want %q", tc.t, now, got, tc.want)
			}
		})
	}
}

func TestPlace(t *testing.T) {
	for _, tc := range []struct {
		name     string
		location *[]string
		want     string
	}{
		{"nil", nil, ""},
		{"empty", &[]string{}, ""},
		{"city only", &[]string{"Madrid", "Barcelona"}, "Madrid"},
		{"city and country", &[]string{"  Madrid , Spain ", "Paris"}, "Madrid"},
		{"remote", &[]string{"Remote"}, ""},
		{"remote case insensitive", &[]string{"Hybrid (REMOTE), Spain"}, ""},
		{"empty before comma", &[]string{" , Spain"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := notify.Place(jobs.Job{Location: tc.location}); got != tc.want {
				t.Errorf("Place() = %q, want %q", got, tc.want)
			}
		})
	}
}

func makePlacePhoto(imgURL, pageURL, attr string) app.PlacePhoto {
	return app.PlacePhoto{URL: imgURL, PageURL: pageURL, Credit: attr}
}

func TestRenderWithPhotoRespectsTextLimit(t *testing.T) {
	match := fullMatch()
	match.Explanation = strings.Repeat("x", 1200)
	photo := makePlacePhoto(
		"https://upload.wikimedia.org/960px-Madrid.jpg",
		"https://commons.wikimedia.org/wiki/File:Madrid.jpg?a=1&b=2",
		"A & B <dev>, CC BY 2.0",
	)
	got := notify.RenderWithPhoto(fullJob(), match, "Acme Corp", epoch(), &photo)
	if got.PreviewURL != photo.URL {
		t.Fatalf("PreviewURL = %q, want %q", got.PreviewURL, photo.URL)
	}
	if utf8.RuneCountInString(got.Text) > 4095 {
		t.Fatalf("text length = %d, want <= 4095", utf8.RuneCountInString(got.Text))
	}
	wantLine := `Photo: <a href="https://commons.wikimedia.org/wiki/File:Madrid.jpg?a=1&amp;b=2">A &amp; B &lt;dev&gt;, CC BY 2.0</a>, Wikimedia Commons`
	if !strings.HasSuffix(got.Text, "\n"+wantLine) {
		t.Fatalf("text does not end with credit line:\n%s", got.Text)
	}
	noPhoto := notify.RenderWithPhoto(fullJob(), match, "Acme Corp", epoch(), nil)
	plain := notify.Render(fullJob(), match, "Acme Corp", epoch())
	if noPhoto.Text != plain.Text || noPhoto.PreviewURL != "" {
		t.Fatalf("nil photo altered message")
	}
}

func TestRenderHimalayasSourceAndApplyURL(t *testing.T) {
	applyLink := "https://northwind.example/apply?utm_source=himalayas&ref=job123&z=1"
	listingLink := "https://himalayas.app/companies/northwind-labs/jobs/go-engineer"
	src := sources.Source{
		SourceID:    "himalayas:search",
		CompanyID:   "co-search",
		CompanyName: "Himalayas",
		Provider:    sources.Himalayas,
		Token:       "search",
	}
	posting := jobs.Posting{
		ExternalID:  "northwind-labs/go-engineer",
		Title:       ptr("Go Engineer"),
		Company:     ptr("Northwind Labs"),
		CompanySlug: ptr("northwind-labs"),
		ListingURL:  ptr(listingLink),
		ApplyURL:    ptr(applyLink),
		Remote:      ptr(true),
	}
	job, err := normalize.Job(normalize.DefaultLexicon(), src, posting, epoch())
	if err != nil {
		t.Fatalf("normalize.Job: %v", err)
	}
	msg := notify.Render(job, fullMatch(), job.CompanyName, epoch())
	wantSource := `Source: <a href="` + listingLink + `">Himalayas</a>`
	if !strings.Contains(msg.Text, wantSource) {
		t.Fatalf("text = %q, want %q", msg.Text, wantSource)
	}
	if len(msg.Buttons) == 0 || len(msg.Buttons[0]) == 0 || msg.Buttons[0][0].URL != applyLink {
		t.Fatalf("buttons = %+v, want Apply URL %q", msg.Buttons, applyLink)
	}
}
