package lever

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/sources"
)

func fetchOne(t *testing.T, body string) jobs.Posting {
	t.Helper()
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	postings, _, _, _, err := adapter.Fetch(context.Background(), sourceFor("aurora"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(postings) != 1 {
		t.Fatalf("postings = %+v, want one", postings)
	}
	return postings[0]
}

func postingWith(t *testing.T, fields string) jobs.Posting {
	t.Helper()
	return fetchOne(t, `[{"id":"live-1"`+fields+`}]`)
}

func TestFetchLiveTitleAndDescription(t *testing.T) {
	for _, c := range []struct {
		name   string
		fields string
		want   *string
	}{
		{"plain only", `,"descriptionPlain":"Base."`, new("Base.")},
		{"lists only", `,"lists":[{"text":"Head","content":"<p>Body</p>"}]`, new("Head\n\n<p>Body</p>")},
		{"additional only", `,"additionalPlain":"Tail."`, new("Tail.")},
		{
			"every part in order",
			`,"descriptionPlain":"Base.","lists":[{"text":"H1","content":"C1"},{"text":"H2","content":"C2"}],"additionalPlain":"Tail."`,
			new("Base.\n\nH1\n\nC1\n\nH2\n\nC2\n\nTail."),
		},
		{"blank parts dropped", `,"descriptionPlain":"  ","lists":[{"text":"Head","content":""}],"additionalPlain":" "`, new("Head")},
		{"html description ignored", `,"description":"<p>Markup</p>"`, nil},
		{"nothing", ``, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := postingWith(t, c.fields)
			if !reflect.DeepEqual(got.Description, c.want) {
				t.Errorf("description = %v, want %v", got.Description, c.want)
			}
		})
	}
	got := postingWith(t, `,"text":"Senior Widget Engineer"`)
	if got.Title == nil || *got.Title != "Senior Widget Engineer" {
		t.Errorf("title = %v, want the posting text", got.Title)
	}
}

func TestFetchLiveLocations(t *testing.T) {
	for _, c := range []struct {
		name   string
		fields string
		want   *[]string
	}{
		{"all locations win", `,"categories":{"allLocations":["Remote","Paris, France"],"location":"Lyon"}`, &[]string{"Remote", "Paris, France"}},
		{"single all location", `,"categories":{"allLocations":["Remote"],"location":"Lyon"}`, &[]string{"Remote"}},
		{"empty all locations fall back", `,"categories":{"allLocations":[],"location":"Lyon"}`, &[]string{"Lyon"}},
		{"location only", `,"categories":{"location":"Lyon"}`, &[]string{"Lyon"}},
		{"blank location", `,"categories":{"location":"   "}`, nil},
		{"no categories", ``, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := postingWith(t, c.fields)
			if !reflect.DeepEqual(got.Locations, c.want) {
				t.Errorf("locations = %v, want %v", got.Locations, c.want)
			}
		})
	}
}

func TestFetchLiveDepartmentAndCountry(t *testing.T) {
	for _, c := range []struct {
		name           string
		fields         string
		wantDepartment *string
		wantCountry    *string
		wantType       *string
	}{
		{"department wins", `,"categories":{"department":"Engineering","team":"Widgets"},"country":"FR"`, new("Engineering"), new("FR"), nil},
		{"team fallback", `,"categories":{"team":"Widgets"}`, new("Widgets"), nil, nil},
		{"blank department falls back", `,"categories":{"department":"  ","team":"Widgets"}`, new("Widgets"), nil, nil},
		{"commitment is the type text", `,"categories":{"commitment":"Regular Full Time (Salary)"}`, nil, nil, new("Regular Full Time (Salary)")},
		{"nothing", ``, nil, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := postingWith(t, c.fields)
			if !reflect.DeepEqual(got.Department, c.wantDepartment) {
				t.Errorf("department = %v, want %v", got.Department, c.wantDepartment)
			}
			if !reflect.DeepEqual(got.CountryCode, c.wantCountry) {
				t.Errorf("country = %v, want %v", got.CountryCode, c.wantCountry)
			}
			if !reflect.DeepEqual(got.EmploymentType, c.wantType) {
				t.Errorf("employment type = %v, want %v", got.EmploymentType, c.wantType)
			}
		})
	}
}

func TestFetchLiveSalaryRange(t *testing.T) {
	for _, c := range []struct {
		name   string
		fields string
		want   jobs.Salary
	}{
		{
			"yearly",
			`,"salaryRange":{"currency":"EUR","interval":"per-year-salary","min":60000,"max":80000}`,
			jobs.Salary{SalaryMin: new("60000"), SalaryMax: new("80000"), Currency: new("EUR"), SalaryPeriod: new(jobs.Yearly)},
		},
		{
			"other interval leaves the period unknown",
			`,"salaryRange":{"currency":"USD","interval":"per-hour-salary","min":40,"max":60}`,
			jobs.Salary{SalaryMin: new("40"), SalaryMax: new("60"), Currency: new("USD")},
		},
		{
			"min only",
			`,"salaryRange":{"currency":"EUR","interval":"per-year-salary","min":60000}`,
			jobs.Salary{SalaryMin: new("60000"), Currency: new("EUR"), SalaryPeriod: new(jobs.Yearly)},
		},
		{
			"max only",
			`,"salaryRange":{"currency":"EUR","interval":"per-year-salary","max":80000}`,
			jobs.Salary{SalaryMax: new("80000"), Currency: new("EUR"), SalaryPeriod: new(jobs.Yearly)},
		},
		{
			"no bounds",
			`,"salaryRange":{"currency":"EUR","interval":"per-year-salary"}`,
			jobs.Salary{Currency: new("EUR"), SalaryPeriod: new(jobs.Yearly)},
		},
		{"null", `,"salaryRange":null`, jobs.Salary{}},
		{"absent", ``, jobs.Salary{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := postingWith(t, c.fields)
			var disclosed jobs.Salary
			if len(got.Compensation) > 0 {
				if err := json.Unmarshal(got.Compensation, &disclosed); err != nil {
					t.Fatalf("compensation %s does not decode as jobs.Salary: %v", got.Compensation, err)
				}
			}
			if !reflect.DeepEqual(disclosed, c.want) {
				t.Errorf("compensation = %s, want %+v", got.Compensation, c.want)
			}
		})
	}
}

func TestFetchLiveWorkplaceType(t *testing.T) {
	for _, c := range []struct {
		name   string
		fields string
		want   *string
	}{
		{"remote", `,"workplaceType":"remote"`, new("remote")},
		{"hybrid", `,"workplaceType":"hybrid"`, new("hybrid")},
		{"onsite", `,"workplaceType":"onsite"`, new("onsite")},
		{"unspecified is unknown", `,"workplaceType":"unspecified"`, nil},
		{"absent", ``, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := postingWith(t, c.fields)
			if !reflect.DeepEqual(got.WorkplaceType, c.want) {
				t.Errorf("workplace type = %v, want %v", got.WorkplaceType, c.want)
			}
		})
	}
}
