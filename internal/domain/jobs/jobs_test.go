package jobs

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestID(t *testing.T) {
	for _, c := range []struct{ source, external, want string }{
		{"lever:acme", "42", "aec8292b3d39b14d25a6bf24b84f29a3"},
		{"ashby:example", "abc", "97eacb06f2ec901bb6295669879db8a1"},
	} {
		for range 2 {
			if got := NewID(c.source, c.external); got != c.want {
				t.Errorf("%s: got %s", c.source, got)
			}
		}
	}
}

func sample() Job {
	at := time.Unix(100, 0).UTC()
	return Job{JobID: "j", SourceID: "s", ExternalID: "e", CompanyID: "c", Status: Active, Title: new("Go developer"), Location: new([]string{"New York"}), Excerpt: new("Build tools"), OriginalApplicationURL: new("https://example.org/A"), FirstObservedAt: at, LastObservedAt: at.Add(time.Hour), LastUpdatedAt: at.Add(time.Minute), ContentHash: "digest"}
}

func TestFacts(t *testing.T) {
	for _, known := range []bool{false, true} {
		j := sample()
		if known {
			j.ExperienceMinYears = new(0.0)
			j.Languages = new([]string{})
			j.PublishedAt = new(j.FirstObservedAt.Add(-time.Hour))
			j.ProviderUpdatedAt = new(j.FirstObservedAt.Add(-time.Minute))
		}
		if (j.ExperienceMinYears != nil) != known || (j.Languages != nil) != known || (j.PublishedAt != nil) != known || (j.ProviderUpdatedAt != nil) != known || j.Validate() != nil {
			t.Errorf("known=%v: %+v", known, j)
		}
		if known {
			clocks := []time.Time{*j.PublishedAt, *j.ProviderUpdatedAt, j.FirstObservedAt, j.LastUpdatedAt, j.LastObservedAt}
			for i := 1; i < len(clocks); i++ {
				if !clocks[i-1].Before(clocks[i]) {
					t.Errorf("clocks conflated at %d", i)
				}
			}
		}
	}
}

func TestContentHash(t *testing.T) {
	base := sample()
	for _, c := range []struct {
		name string
		edit func(*Job)
		same bool
	}{
		{"order", func(j *Job) {
			*j = Job{Excerpt: base.Excerpt, Location: base.Location, OriginalApplicationURL: base.OriginalApplicationURL, Title: base.Title}
		}, true},
		{"spacing", func(j *Job) {
			j.Title = new(" Go\t developer ")
			j.Location = new([]string{"New   York"})
			j.Excerpt = new(" Build\ntools")
		}, true},
		{"title", func(j *Job) { j.Title = new("Developer") }, false},
		{"location", func(j *Job) { j.Location = new([]string{"York"}) }, false},
		{"excerpt", func(j *Job) { j.Excerpt = new("Build services") }, false},
		{"url", func(j *Job) { j.OriginalApplicationURL = new("https://example.org/a") }, false},
		{"empty", func(j *Job) { j.Languages = new([]string{}) }, false},
		{"zero", func(j *Job) { j.ExperienceMinYears = new(0.0) }, false},
	} {
		j := base
		c.edit(&j)
		if (ContentHash(j) == ContentHash(base)) != c.same {
			t.Error(c.name)
		}
	}
}

func TestSalary(t *testing.T) {
	for _, c := range []struct {
		min, max *string
		ok       bool
	}{
		{nil, nil, true},
		{nil, new("0"), true},
		{new("1.1"), new("1.10"), true},
		{new("-1"), nil, false},
		{nil, new("-0.01"), false},
		{new("2"), new("10"), true},
		{new("1.00000000000000001"), new("1"), false},
		{new("1/2"), nil, false},
	} {
		s := Salary{SalaryMin: c.min, SalaryMax: c.max}
		if (s.Validate() == nil) != c.ok {
			t.Errorf("%+v", s)
		}
	}
}

func TestInvalidJob(t *testing.T) {
	for name, edit := range map[string]func(*Job){
		"id":         func(j *Job) { j.JobID = " " },
		"source":     func(j *Job) { j.SourceID = "" },
		"company":    func(j *Job) { j.CompanyID = "" },
		"external":   func(j *Job) { j.ExternalID = "" },
		"alias":      func(j *Job) { j.RepostOf = new("") },
		"status":     func(j *Job) { j.Status = "other" },
		"pay":        func(j *Job) { j.SalaryMax = new("-1") },
		"period":     func(j *Job) { j.SalaryPeriod = new(SalaryPeriod("other")) },
		"employment": func(j *Job) { j.EmploymentType = new(EmploymentType("other")) },
		"seniority":  func(j *Job) { j.Seniority = new(Seniority("other")) },
		"remote":     func(j *Job) { j.RemotePolicy = new(RemotePolicy("other")) },
		"experience": func(j *Job) { j.ExperienceMinYears = new(math.NaN()) },
		"excerpt":    func(j *Job) { j.Excerpt = new(strings.Repeat("a", 1025)) },
	} {
		j := sample()
		edit(&j)
		if j.Validate() == nil {
			t.Error(name)
		}
	}
}

func TestURL(t *testing.T) {
	for _, c := range []struct {
		url *string
		ok  bool
	}{{nil, true},
		{new("https://example.org/jobs"), true},
		{new("http://example.org"), false},
		{new("https:///path"), false},
		{new("/path"), false},
		{new("https://:443"), false},
		{new("https://%"), false}} {
		j := sample()
		j.OriginalApplicationURL = c.url
		p := Posting{ExternalID: "e", ApplyURL: c.url}
		if (j.Validate() == nil) != c.ok || (p.Validate() == nil) != c.ok {
			t.Errorf("%v", c.url)
		}
	}
}

func TestPostedWithin(t *testing.T) {
	now := time.Date(2027, 1, 31, 0, 30, 0, 0, time.UTC)
	at := func(day int, hour int) *time.Time {
		v := time.Date(2027, 1, day, hour, 0, 0, 0, time.UTC)
		return &v
	}
	seen := time.Date(2027, 1, 30, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		published *time.Time
		maxDays   int
		wantDays  int
		want      bool
	}{
		{"same calendar day", at(31, 0), 1, 0, true},
		{"late yesterday counts as one day", at(30, 23), 1, 1, true},
		{"on the limit", at(1, 23), 30, 30, true},
		{"one day past the limit", at(1, 23), 29, 30, false},
		{"no limit", at(1, 0), 0, 30, true},
		{"falls back to first observed", nil, 1, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := Job{PublishedAt: tc.published, FirstObservedAt: seen}
			if got := DaysSince(job.PostedAt(), now); got != tc.wantDays {
				t.Errorf("DaysSince = %d, want %d", got, tc.wantDays)
			}
			if got := job.PostedWithin(now, tc.maxDays); got != tc.want {
				t.Errorf("PostedWithin(%d) = %v, want %v", tc.maxDays, got, tc.want)
			}
		})
	}
}
