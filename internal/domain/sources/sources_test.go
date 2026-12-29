package sources

import (
	"strings"
	"testing"
)

func TestID(t *testing.T) {
	for _, c := range []struct {
		provider    Provider
		token, want string
	}{
		{"GreenHouse", "A_b-42", "greenhouse:a_b-42"},
		{Lever, strings.Repeat("A", 64), "lever:" + strings.Repeat("a", 64)},
		{Ashby, "X", "ashby:x"},
		{RSS, "A_b-42", "rss:a_b-42"},
		{"RSS", "Aurora", "rss:aurora"},
		{RSS, "", ""},
		{RSS, strings.Repeat("x", 65), ""},
		{RSS, "a/b", ""},
		{Lever, "", ""},
		{Lever, strings.Repeat("x", 65), ""},
		{Lever, "a/b", ""},
		{Lever, "a\n", ""},
		{Lever, "é", ""},
		{"other", "x", ""},
	} {
		for range 2 {
			got, err := NewID(c.provider, c.token)
			if got != c.want || (err != nil) != (c.want == "") {
				t.Errorf("%q: %q %v", c.token, got, err)
			}
		}
	}
}

func TestSource(t *testing.T) {
	for _, state := range []State{Active, Backoff, Open, HalfOpen, Disabled, "bad"} {
		for _, priority := range []Priority{High, Medium, Normal, Low, "bad"} {
			s := Source{SourceID: "lever:a", CompanyID: "c", Provider: Lever, Token: "A", State: state, Priority: priority}
			if (s.Validate() == nil) != (state != "bad" && priority != "bad") {
				t.Errorf("%+v", s)
			}
			s.SourceID = ""
			if s.Validate() == nil {
				t.Error("empty source")
			}
		}
	}
	for _, id := range []string{"", " ", "c"} {
		if ((Company{CompanyID: id}).Validate() == nil) != (id == "c") {
			t.Error(id)
		}
	}
}
