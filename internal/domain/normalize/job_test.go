package normalize

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
)

func at() time.Time { return time.Unix(1700000000, 0).UTC() }

func src() sources.Source {
	return sources.Source{SourceID: "lever:acme", CompanyID: "co-1", CompanyName: "Acme", Provider: sources.Lever, Token: "acme"}
}

func build(t *testing.T, p jobs.Posting) jobs.Job {
	t.Helper()
	j, err := Job(DefaultLexicon(), src(), p, at())
	if err != nil {
		t.Fatalf("Job: %v", err)
	}
	return j
}

func TestJobIdentityAndClocks(t *testing.T) {
	p := jobs.Posting{ExternalID: "42", Title: new("Go Developer"), PublishedAt: new(at().Add(-time.Hour)), ProviderUpdatedAt: new(at().Add(-time.Minute))}
	j := build(t, p)
	if j.JobID != jobs.NewID("lever:acme", "42") || j.ExternalID != "42" || j.SourceID != "lever:acme" || j.CompanyID != "co-1" || j.CompanyName != "Acme" {
		t.Errorf("identity: %+v", j)
	}
	if !j.FirstObservedAt.Equal(at()) || !j.LastObservedAt.Equal(at()) || !j.LastUpdatedAt.Equal(at()) {
		t.Errorf("observations: %+v", j)
	}
	if j.PublishedAt == nil || !j.PublishedAt.Equal(at().Add(-time.Hour)) || j.ProviderUpdatedAt == nil || !j.ProviderUpdatedAt.Equal(at().Add(-time.Minute)) {
		t.Errorf("provider clocks: %+v", j)
	}
	if j.Status != jobs.Active || j.Validate() != nil || j.ContentHash != jobs.ContentHash(j) {
		t.Errorf("status or hash: %+v", j)
	}
}

func TestJobUnknowns(t *testing.T) {
	j := build(t, jobs.Posting{ExternalID: "42"})
	for name, got := range map[string]any{
		"title": j.Title, "excerpt": j.Excerpt, "original": j.OriginalApplicationURL, "canonical": j.CanonicalURL,
		"required": j.RequiredSkills, "preferred": j.PreferredSkills, "languages": j.Languages, "location": j.Location,
		"country": j.Country, "remote": j.RemotePolicy, "seniority": j.Seniority, "employment": j.EmploymentType,
		"category": j.Category, "restrictions": j.RemoteEligibilityRestrictions,
		"expMin": j.ExperienceMinYears, "expMax": j.ExperienceMaxYears,
		"salaryMin": j.SalaryMin, "salaryMax": j.SalaryMax, "currency": j.Currency, "period": j.SalaryPeriod,
		"published": j.PublishedAt, "providerUpdated": j.ProviderUpdatedAt, "expired": j.ExpiredAt, "expires": j.ExpiresAt,
		"repost": j.RepostOf, "possible": j.PossibleDuplicateOf,
	} {
		if !reflect.ValueOf(got).IsNil() {
			t.Errorf("%s: expected unknown, got %v", name, got)
		}
	}
	if j.Validate() != nil || j.ContentHash == "" {
		t.Errorf("validate or hash: %+v", j)
	}
}

func TestJobURLs(t *testing.T) {
	apply := "https://jobs.lever.co/acme/abc/apply?utm_source=x"
	listing := "https://boards.greenhouse.io/acme/jobs/1?gh_src=feed"
	canonicalListing := "https://boards.greenhouse.io/acme/jobs/1"
	j := build(t, jobs.Posting{ExternalID: "42", ApplyURL: new(apply), ListingURL: new(listing)})
	if *j.OriginalApplicationURL != apply || *j.CanonicalURL != canonicalListing {
		t.Errorf("listing canonical, application preserved: %+v", j)
	}
	j = build(t, jobs.Posting{ExternalID: "42", ApplyURL: new(apply)})
	if *j.OriginalApplicationURL != apply || *j.CanonicalURL != "https://jobs.lever.co/acme/abc/apply" {
		t.Errorf("application fallback: %+v", j)
	}
	j = build(t, jobs.Posting{ExternalID: "42", ListingURL: new(listing)})
	if *j.OriginalApplicationURL != listing || *j.CanonicalURL != canonicalListing {
		t.Errorf("listing only: %+v", j)
	}
}

func TestJobCategory(t *testing.T) {
	for _, c := range []struct {
		name       string
		department *string
		want       *string
	}{
		{"absent", nil, nil},
		{"blank", new("   "), nil},
		{"normalized", new("  Engineering  "), new("engineering")},
		{"markup", new("<p>People &amp; Talent</p>"), new("people & talent")},
	} {
		t.Run(c.name, func(t *testing.T) {
			j := build(t, jobs.Posting{ExternalID: "42", Department: c.department})
			if !reflect.DeepEqual(j.Category, c.want) {
				t.Errorf("category = %v, want %v", j.Category, c.want)
			}
		})
	}
}

func TestJobCountryCode(t *testing.T) {
	for _, c := range []struct {
		name      string
		title     string
		locations *[]string
		code      *string
		want      *string
	}{
		{"code wins over text", "Software Engineer - France", nil, new("US"), new("US")},
		{"code wins over location", "", &[]string{"Paris, France"}, new("DE"), new("DE")},
		{"code trimmed and uppercased", "", nil, new(" fr "), new("FR")},
		{"blank code falls back", "", &[]string{"Paris, France"}, new("   "), new("FR")},
		{"no code keeps the guess", "", &[]string{"Paris, France"}, nil, new("FR")},
		{"no evidence", "", nil, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			j := build(t, jobs.Posting{ExternalID: "42", Title: new(c.title), Locations: c.locations, CountryCode: c.code})
			if !reflect.DeepEqual(j.Country, c.want) {
				t.Errorf("country = %v, want %v", j.Country, c.want)
			}
		})
	}
}

func TestJobTitleLocation(t *testing.T) {
	j := build(t, jobs.Posting{ExternalID: "42", Title: new("<p>Senior  Go Developer</p>"), Locations: &[]string{" Paris ", "Lyon", "paris", ""}})
	if *j.Title != "senior go developer" || !reflect.DeepEqual(*j.Location, []string{"paris", "lyon"}) {
		t.Errorf("title/location: %+v", j)
	}
	j = build(t, jobs.Posting{ExternalID: "42", Locations: &[]string{}})
	if j.Location == nil || len(*j.Location) != 0 {
		t.Errorf("empty list must stay known: %+v", j.Location)
	}
}

func TestJobExcerptField(t *testing.T) {
	j := build(t, jobs.Posting{ExternalID: "42", Description: new(strings.Repeat("word ", 400))})
	if j.Excerpt == nil || len(*j.Excerpt) > 1024 || !utf8.ValidString(*j.Excerpt) {
		t.Errorf("excerpt: %+v", j.Excerpt)
	}
	j = build(t, jobs.Posting{ExternalID: "42", Description: new("  <p>Hello</p>  ")})
	if *j.Excerpt != "hello" {
		t.Errorf("excerpt normalization: %q", *j.Excerpt)
	}
}

func TestSeniority(t *testing.T) {
	for _, c := range []struct {
		title string
		want  *jobs.Seniority
	}{
		{"Junior Software Engineer", new(jobs.Junior)},
		{"Senior Platform Engineer", new(jobs.Senior)},
		{"Staff Security Engineer", new(jobs.Staff)},
		{"Principal AI Engineer", new(jobs.Principal)},
		{"Lead DevOps Engineer", new(jobs.Lead)},
		{"Engineering Manager", new(jobs.Manager)},
		{"Director of Engineering", new(jobs.Director)},
		{"Entry Level Developer", new(jobs.Entry)},
		{"Graduate Software Engineer", new(jobs.Entry)},
		{"Software Engineering Intern", new(jobs.Intern)},
		{"Mid-level Backend Engineer", new(jobs.Mid)},
		{"Associate Software Engineer", new(jobs.Associate)},
		{"Développeur Java confirmé", new(jobs.Senior)},
		{"Développeur débutant", new(jobs.Entry)},
		{"Stagiaire développeur", new(jobs.Intern)},
		{"Ingénieur DevOps senior", new(jobs.Senior)},
		{"Lead technique", new(jobs.Lead)},
		{"Desarrollador Python junior", new(jobs.Junior)},
		{"Ingeniero de Software senior", new(jobs.Senior)},
		{"Becario de desarrollo", new(jobs.Intern)},
		{"Gerente de Ingeniería", new(jobs.Manager)},
		{"Software Engineer", nil},
		{"Engineer at an early stage startup", nil},
		{"Data Entry Clerk", nil},
		{"Engineer (Associate degree required)", nil},
		{"Enterprise Account Executive - DACH", nil},
		{"Executive Assistant to the CEO", nil},
		{"Chief Technology Officer", new(jobs.Executive)},
		{"Engineering Manager - Canada", new(jobs.Manager)},
		{"Senior Manager, Platform", new(jobs.Manager)},
		{"Product Support Specialist - Americas", nil},
		{"Backend Engineer, Source Code", nil},
		{"Associate Backend Engineer", new(jobs.Associate)},
		{"Associate Product Manager", new(jobs.Associate)},
		{"Junior Talent Operations Specialist", new(jobs.Junior)},
		{"Senior Staff Engineer", new(jobs.Staff)},
		{"Ingénieur logiciel senior", new(jobs.Senior)},
		{"Desarrollador junior", new(jobs.Junior)},
		{"Ejecutivo de cuentas", nil},
		{"Asistente ejecutivo", nil},
		{"Chief Executive Officer", new(jobs.Executive)},
	} {
		j := build(t, jobs.Posting{ExternalID: "42", Title: new(c.title)})
		if !reflect.DeepEqual(j.Seniority, c.want) {
			t.Errorf("%q: got %v want %v", c.title, j.Seniority, c.want)
		}
	}
	j := build(t, jobs.Posting{ExternalID: "42", Title: new("Software Engineer"), Description: new("We are looking for a senior engineer.")})
	if j.Seniority != nil {
		t.Errorf("the description set seniority: %v", j.Seniority)
	}
	j = build(t, jobs.Posting{ExternalID: "42", Description: new("Reporting to the Engineering Manager, you will lead the team.")})
	if j.Seniority != nil {
		t.Errorf("a description without a title set seniority: %v", j.Seniority)
	}
}

func TestEmployment(t *testing.T) {
	for _, c := range []struct {
		text string
		want *jobs.EmploymentType
	}{
		{"This is a full-time position.", new(jobs.FullTime)},
		{"Poste en temps plein", new(jobs.FullTime)},
		{"Puesto de jornada completa", new(jobs.FullTime)},
		{"CDI", new(jobs.FullTime)},
		{"CDD", new(jobs.Contract)},
		{"Contrat en alternance", new(jobs.Apprenticeship)},
		{"Prácticas profesionales", new(jobs.Internship)},
		{"Part time role", new(jobs.PartTime)},
		{"Freelance mission", new(jobs.Contract)},
		{"Mission en interim", new(jobs.Temporary)},
		{"Temporary position", new(jobs.Temporary)},
		{"Apprenticeship available", new(jobs.Apprenticeship)},
		{"We work on apprentissage automatique projects.", nil},
		{"Proyectos de aprendizaje automático.", nil},
		{"Great team.", nil},
	} {
		j := build(t, jobs.Posting{ExternalID: "42", Description: new(c.text)})
		if !reflect.DeepEqual(j.EmploymentType, c.want) {
			t.Errorf("%q: got %v want %v", c.text, j.EmploymentType, c.want)
		}
	}
	j := build(t, jobs.Posting{ExternalID: "42", EmploymentType: new("FullTime")})
	if j.EmploymentType == nil || *j.EmploymentType != jobs.FullTime {
		t.Errorf("structured: %v", j.EmploymentType)
	}
}

func TestRemote(t *testing.T) {
	for _, c := range []struct {
		name string
		p    jobs.Posting
		want *jobs.RemotePolicy
	}{
		{"bool true", jobs.Posting{ExternalID: "42", Remote: new(true)}, new(jobs.Remote)},
		{"bool false", jobs.Posting{ExternalID: "42", Remote: new(false)}, nil},
		{"workplace hybrid", jobs.Posting{ExternalID: "42", WorkplaceType: new("Hybrid")}, new(jobs.Hybrid)},
		{"workplace onsite", jobs.Posting{ExternalID: "42", WorkplaceType: new("Onsite")}, new(jobs.Onsite)},
		{"conflict", jobs.Posting{ExternalID: "42", Remote: new(true), WorkplaceType: new("Onsite")}, nil},
		{"text remote", jobs.Posting{ExternalID: "42", Description: new("Fully remote role")}, new(jobs.Remote)},
		{"text fr", jobs.Posting{ExternalID: "42", Description: new("Poste en télétravail")}, new(jobs.Remote)},
		{"text es", jobs.Posting{ExternalID: "42", Description: new("Puesto de teletrabajo")}, new(jobs.Remote)},
		{"text hybrid", jobs.Posting{ExternalID: "42", Description: new("Mode hybride")}, new(jobs.Hybrid)},
		{"text onsite", jobs.Posting{ExternalID: "42", Description: new("Trabajo presencial")}, new(jobs.Onsite)},
		{"negated en", jobs.Posting{ExternalID: "42", Description: new("This role is not remote")}, nil},
		{"negated no", jobs.Posting{ExternalID: "42", Description: new("no remote work")}, nil},
		{"negated fr", jobs.Posting{ExternalID: "42", Description: new("pas de télétravail")}, nil},
		{"negated es", jobs.Posting{ExternalID: "42", Description: new("sin teletrabajo")}, nil},
		{"hybrid subsumes", jobs.Posting{ExternalID: "42", Description: new("hybrid (2 days remote)")}, new(jobs.Hybrid)},
		{"conflicting text", jobs.Posting{ExternalID: "42", Description: new("remote and onsite")}, nil},
		{"silent", jobs.Posting{ExternalID: "42", Description: new("Great team.")}, nil},
	} {
		j := build(t, c.p)
		if !reflect.DeepEqual(j.RemotePolicy, c.want) {
			t.Errorf("%s: got %v want %v", c.name, j.RemotePolicy, c.want)
		}
	}
}

func TestRemoteWorkplaceWordUnderTwoPoliciesIsUndecided(t *testing.T) {
	lexicon := DefaultLexicon()
	en := lexicon.Languages["en"]
	en.Remote = append(slices.Clone(en.Remote), Terms{Value: "hybrid", Words: []string{"flexible"}}, Terms{Value: "remote", Words: []string{"flexible"}})
	lexicon.Languages = maps.Clone(lexicon.Languages)
	lexicon.Languages["en"] = en
	j, err := Job(lexicon, src(), jobs.Posting{ExternalID: "42", WorkplaceType: new("Flexible")}, at())
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if j.RemotePolicy != nil {
		t.Errorf("got %v want undecided", *j.RemotePolicy)
	}
}

func TestExperience(t *testing.T) {
	for _, c := range []struct {
		text     string
		min, max *float64
	}{
		{"3+ years of experience", new(3.0), nil},
		{"5-7 years of experience", new(5.0), new(7.0)},
		{"3 to 5 years of experience", new(3.0), new(5.0)},
		{"at least 2 years of experience", new(2.0), nil},
		{"0-2 years of experience", new(0.0), new(2.0)},
		{"1.5 years of experience", new(1.5), nil},
		{"3 years of software engineering experience", new(3.0), nil},
		{"3 à 5 ans d'expérience", new(3.0), new(5.0)},
		{"au moins 2 ans d'expérience", new(2.0), nil},
		{"2 ans d'expérience", new(2.0), nil},
		{"3 a 5 años de experiencia", new(3.0), new(5.0)},
		{"al menos 2 años de experiencia", new(2.0), nil},
		{"mínimo 4 años de experiencia", new(4.0), nil},
		{"founded 3 years ago", nil, nil},
		{"We offer 3 years of training", nil, nil},
		{"Great team.", nil, nil},
	} {
		j := build(t, jobs.Posting{ExternalID: "42", Description: new(c.text)})
		if !reflect.DeepEqual(j.ExperienceMinYears, c.min) || !reflect.DeepEqual(j.ExperienceMaxYears, c.max) {
			t.Errorf("%q: got %v/%v want %v/%v", c.text, j.ExperienceMinYears, j.ExperienceMaxYears, c.min, c.max)
		}
	}
}

func TestLanguages(t *testing.T) {
	for _, c := range []struct {
		text string
		want *[]string
	}{
		{"English required", &[]string{"en"}},
		{"Fluent French and English", &[]string{"fr", "en"}},
		{"anglais courant", &[]string{"en"}},
		{"français obligatoire", &[]string{"fr"}},
		{"español nativo", &[]string{"es"}},
		{"English: C1", &[]string{"en"}},
		{"German required", &[]string{"de"}},
		{"nice to have: German", nil},
		{"no French required", nil},
		{"Requirements: English. Nice to have: Spanish.", &[]string{"en"}},
		{"We write documentation in English.", nil},
		{"Great team.", nil},
	} {
		j := build(t, jobs.Posting{ExternalID: "42", Description: new(c.text)})
		if !reflect.DeepEqual(j.Languages, c.want) {
			t.Errorf("%q: got %v want %v", c.text, j.Languages, c.want)
		}
	}
}

func TestSkills(t *testing.T) {
	for _, c := range []struct {
		text             string
		required, prefer *[]string
	}{
		{"Requirements: Go, Kubernetes and AWS. Nice to have: Rust.", &[]string{"go", "kubernetes", "aws"}, &[]string{"rust"}},
		{"must have Python; bonus: Terraform", &[]string{"python"}, &[]string{"terraform"}},
		{"Golang and k8s", &[]string{"go", "kubernetes"}, nil},
		{"C++ and C#", &[]string{"c++", "c#"}, nil},
		{"C language experience", &[]string{"c"}, nil},
		{"Compétences requises : Python, Docker. Atouts : Kubernetes.", &[]string{"python", "docker"}, &[]string{"kubernetes"}},
		{"Requisitos: Go. Se valora: Rust.", &[]string{"go"}, &[]string{"rust"}},
		{"Go developer. Nice to have: Go.", &[]string{"go"}, nil},
		{"You will go to market with the team.", nil, nil},
		{"Experience with Go and Python", &[]string{"go", "python"}, nil},
		{"Great team.", nil, nil},
	} {
		j := build(t, jobs.Posting{ExternalID: "42", Description: new(c.text)})
		if !reflect.DeepEqual(j.RequiredSkills, c.required) || !reflect.DeepEqual(j.PreferredSkills, c.prefer) {
			t.Errorf("%q: got %v/%v want %v/%v", c.text, j.RequiredSkills, j.PreferredSkills, c.required, c.prefer)
		}
	}
}

func TestCountry(t *testing.T) {
	for _, c := range []struct {
		title     string
		locations *[]string
		want      *string
	}{
		{"", &[]string{"Paris, France"}, new("FR")},
		{"", &[]string{"Madrid, España"}, new("ES")},
		{"", &[]string{"Berlin, Germany"}, new("DE")},
		{"", &[]string{"London, United Kingdom"}, new("GB")},
		{"", &[]string{"New York, USA"}, new("US")},
		{"", &[]string{"Amsterdam, Netherlands"}, new("NL")},
		{"", &[]string{"Zürich, Switzerland"}, new("CH")},
		{"", &[]string{"Remote"}, nil},
		{"", &[]string{"Remote (Europe)"}, nil},
		{"", &[]string{"Paris, France", "Berlin, Germany"}, nil},
		{"Software Engineer - France", nil, new("FR")},
		{"Software Engineer", nil, nil},
	} {
		j := build(t, jobs.Posting{ExternalID: "42", Title: new(c.title), Locations: c.locations})
		if !reflect.DeepEqual(j.Country, c.want) {
			t.Errorf("%q %v: got %v want %v", c.title, c.locations, j.Country, c.want)
		}
	}
}

func TestSalary(t *testing.T) {
	for _, c := range []struct {
		name, raw          string
		min, max, currency *string
		period             *jobs.SalaryPeriod
	}{
		{"full", `{"salaryMin":"50000","salaryMax":"70000","currency":"EUR","salaryPeriod":"yearly"}`, new("50000"), new("70000"), new("EUR"), new(jobs.Yearly)},
		{"min only", `{"salaryMin":"50000"}`, new("50000"), nil, nil, nil},
		{"negative", `{"salaryMin":"-1"}`, nil, nil, nil, nil},
		{"inverted", `{"salaryMin":"70000","salaryMax":"50000"}`, nil, nil, nil, nil},
		{"bad period", `{"salaryPeriod":"annual"}`, nil, nil, nil, nil},
		{"keep min drop period", `{"salaryMin":"50000","salaryPeriod":"annual"}`, new("50000"), nil, nil, nil},
		{"malformed", `{`, nil, nil, nil, nil},
		{"numeric", `{"salaryMin":50000}`, nil, nil, nil, nil},
		{"currency trim", `{"currency":" EUR "}`, nil, nil, new("EUR"), nil},
	} {
		j := build(t, jobs.Posting{ExternalID: "42", Compensation: json.RawMessage(c.raw)})
		if !reflect.DeepEqual(j.SalaryMin, c.min) || !reflect.DeepEqual(j.SalaryMax, c.max) || !reflect.DeepEqual(j.Currency, c.currency) || !reflect.DeepEqual(j.SalaryPeriod, c.period) {
			t.Errorf("%s: got %+v", c.name, j.Salary)
		}
		if j.Validate() != nil {
			t.Errorf("%s: invalid job", c.name)
		}
	}
}

func TestJobErrors(t *testing.T) {
	for name, c := range map[string]struct {
		source  sources.Source
		posting jobs.Posting
		at      time.Time
	}{
		"external": {src(), jobs.Posting{}, at()},
		"http":     {src(), jobs.Posting{ExternalID: "42", ApplyURL: new("http://example.org")}, at()},
		"relative": {src(), jobs.Posting{ExternalID: "42", ApplyURL: new("/rel")}, at()},
		"zero at":  {src(), jobs.Posting{ExternalID: "42"}, time.Time{}},
		"source":   {sources.Source{CompanyID: "co-1"}, jobs.Posting{ExternalID: "42"}, at()},
		"company":  {sources.Source{SourceID: "lever:acme"}, jobs.Posting{ExternalID: "42"}, at()},
	} {
		if _, err := Job(DefaultLexicon(), c.source, c.posting, c.at); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestJobDeterminism(t *testing.T) {
	p := jobs.Posting{
		ExternalID: "42",
		Title:      new("Senior Go Developer"),
		ApplyURL:   new("https://jobs.lever.co/acme/abc?utm_source=x"),
		Description: new("Requirements: Go, Kubernetes and AWS. 5+ years of experience. English required. " +
			"Nice to have: Rust. Fully remote. Full-time. Salary disclosed."),
		Locations:      &[]string{"Paris, France"},
		Remote:         new(true),
		EmploymentType: new("FullTime"),
		Compensation:   json.RawMessage(`{"salaryMin":"50000","salaryMax":"70000","currency":"EUR","salaryPeriod":"yearly"}`),
		PublishedAt:    new(at().Add(-time.Hour)),
	}
	want := build(t, p)
	for range 10 {
		if got := build(t, p); !reflect.DeepEqual(got, want) {
			t.Fatalf("nondeterministic job")
		}
	}
	var lex Lexicon
	data, err := json.Marshal(DefaultLexicon())
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &lex); err != nil {
		t.Fatal(err)
	}
	got, err := Job(lex, src(), p, at())
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded lexicon differs: %v", err)
	}
	a := build(t, jobs.Posting{ExternalID: "42", Title: new("Go"), Description: new("<p>Go   developer</p>"), ApplyURL: new("https://example.org/a")})
	b := build(t, jobs.Posting{ExternalID: "42", Title: new("Go"), Description: new("Go developer"), ApplyURL: new("https://example.org/a")})
	if a.ContentHash != b.ContentHash {
		t.Errorf("formatting changed hash")
	}
}

func TestJobPostingCompanyOverride(t *testing.T) {
	source := sources.Source{SourceID: "himalayas:search", CompanyID: "co-search", CompanyName: "Himalayas", Provider: sources.Himalayas, Token: "search"}
	for _, tc := range []struct {
		name            string
		company         *string
		slug            *string
		wantCompanyID   string
		wantCompanyName string
	}{
		{name: "both set", company: new("Northwind Labs"), slug: new("Northwind-Labs"), wantCompanyID: "co-northwind-labs", wantCompanyName: "Northwind Labs"},
		{name: "both nil", wantCompanyID: "co-search", wantCompanyName: "Himalayas"},
		{name: "blank ignored", company: new("  "), slug: new(" "), wantCompanyID: "co-search", wantCompanyName: "Himalayas"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j, err := Job(DefaultLexicon(), source, jobs.Posting{ExternalID: "northwind-labs/go", Company: tc.company, CompanySlug: tc.slug}, at())
			if err != nil {
				t.Fatalf("Job: %v", err)
			}
			if j.CompanyID != tc.wantCompanyID || j.CompanyName != tc.wantCompanyName {
				t.Fatalf("got (%q, %q), want (%q, %q)", j.CompanyID, j.CompanyName, tc.wantCompanyID, tc.wantCompanyName)
			}
		})
	}
}
