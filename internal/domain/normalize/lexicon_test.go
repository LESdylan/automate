package normalize

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/univers42/jobRadar42/internal/domain/jobs"
)

func TestDefaultLexicon(t *testing.T) {
	lex := DefaultLexicon()
	for _, code := range []string{"en", "fr", "es"} {
		lang, ok := lex.Languages[code]
		if !ok {
			t.Fatalf("missing language %s", code)
		}
		if len(lang.Seniority) == 0 || len(lang.Employment) == 0 || len(lang.Remote) == 0 ||
			len(lang.Experience) == 0 || len(lang.ExperienceMin) == 0 || len(lang.Languages) == 0 ||
			len(lang.Skills) == 0 || len(lang.Required) == 0 || len(lang.Preferred) == 0 {
			t.Errorf("%s: incomplete lexicon", code)
		}
	}
}

func TestLexiconJSON(t *testing.T) {
	data, err := json.Marshal(DefaultLexicon())
	if err != nil {
		t.Fatal(err)
	}
	var lex Lexicon
	if err := json.Unmarshal(data, &lex); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(lex, DefaultLexicon()) {
		t.Error("round trip differs")
	}
}

func TestCustomLexicon(t *testing.T) {
	var lex Lexicon
	raw := `{"languages":{"en":{"seniority":[{"value":"junior","words":["junior"]}],"skills":[{"name":"go","aliases":["golang"]}]}}}`
	if err := json.Unmarshal([]byte(raw), &lex); err != nil {
		t.Fatal(err)
	}
	j, err := Job(lex, src(), jobs.Posting{ExternalID: "42", Title: new("Junior Golang Engineer")}, at())
	if err != nil {
		t.Fatal(err)
	}
	if j.Seniority == nil || *j.Seniority != jobs.Junior || j.RequiredSkills == nil || !reflect.DeepEqual(*j.RequiredSkills, []string{"go"}) {
		t.Errorf("custom lexicon: %+v", j)
	}
	j, err = Job(lex, src(), jobs.Posting{ExternalID: "42", Title: new("Senior Engineer")}, at())
	if err != nil || j.Seniority != nil {
		t.Errorf("unlisted term must stay unknown: %v %v", j.Seniority, err)
	}
}
