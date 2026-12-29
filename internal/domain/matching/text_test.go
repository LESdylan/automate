package matching

import "testing"

func TestNormalize(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"  Go  ", "go"},
		{"BACKEND", "backend"},
		{"A\t B\nC", "a b c"},
		{"Français", "francais"},
		{"Sénior", "senior"},
		{"Inglés", "ingles"},
		{"C++", "c++"},
		{"Node.JS", "node.js"},
		{"développement  backend", "developpement backend"},
		{"ÀÂÄÃÅ", "aaaaa"},
		{"à", "a"},
		{"ÌÍÎÏ", "iiii"},
		{"Ñ", "n"},
		{"ÒÓÔÕÖ", "ooooo"},
		{"ÙÚÛÜ", "uuuu"},
		{"ÝŸ", "yy"},
	} {
		if got := normalize(c.in); got != c.want {
			t.Errorf("normalize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCanonicalSkill(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string
	}{
		{"Golang", "go"},
		{"go", "go"},
		{"JS", "javascript"},
		{"TypeScript", "typescript"},
		{"ts", "typescript"},
		{"nodejs", "node.js"},
		{"node", "node.js"},
		{"Postgres", "postgresql"},
		{"k8s", "kubernetes"},
		{"python3", "python"},
		{"py", "python"},
		{"ReactJS", "react"},
		{"react.js", "react"},
		{"VueJS", "vue"},
		{"vue.js", "vue"},
		{"csharp", "c#"},
		{"dotnet", ".net"},
		{"GCP", "google cloud"},
		{"Google Cloud Platform", "google cloud"},
		{"Amazon Web Services", "aws"},
		{"Rust", "rust"},
		{"  ", ""},
	} {
		if got := canonicalSkill(c.in); got != c.want {
			t.Errorf("canonicalSkill(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCanonicalLanguage(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string
	}{
		{"English", "english"},
		{"EN", "english"},
		{"eng", "english"},
		{"Anglais", "english"},
		{"Inglés", "english"},
		{"Français", "french"},
		{"FR", "french"},
		{"fra", "french"},
		{"fre", "french"},
		{"Francés", "french"},
		{"Español", "spanish"},
		{"es", "spanish"},
		{"spa", "spanish"},
		{"Espagnol", "spanish"},
		{"castellano", "spanish"},
		{"Deutsch", "german"},
		{"de", "german"},
		{"deu", "german"},
		{"ger", "german"},
		{"Allemand", "german"},
		{"alemán", "german"},
		{"Italiano", "italian"},
		{"it", "italian"},
		{"ita", "italian"},
		{"Italien", "italian"},
		{"pt", "portuguese"},
		{"por", "portuguese"},
		{"Portugais", "portuguese"},
		{"Nederlands", "nederlands"},
		{"nl", "dutch"},
		{"nld", "dutch"},
		{"Néerlandais", "dutch"},
		{"holandés", "dutch"},
		{"Klingon", "klingon"},
	} {
		if got := canonicalLanguage(c.in); got != c.want {
			t.Errorf("canonicalLanguage(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestNegated(t *testing.T) {
	for _, c := range []struct {
		in   string
		want bool
	}{
		{"no Java", true},
		{"not Rust", true},
		{"sans Java", true},
		{"sin Java", true},
		{"pas de Java", true},
		{"Java not required", true},
		{"Java", false},
		{"node.js", false},
		{"nosql", false},
		{"non-relational databases", false},
		{"", false},
	} {
		if got := negated(c.in); got != c.want {
			t.Errorf("negated(%q) = %t, want %t", c.in, got, c.want)
		}
	}
}

func TestSeniorityRank(t *testing.T) {
	levels := []string{"intern", "entry", "junior", "associate", "mid", "senior", "lead", "staff", "principal", "manager", "director", "executive"}
	for i, level := range levels {
		rank, ok := seniorityRank(level)
		if !ok || rank != i {
			t.Errorf("seniorityRank(%q) = %d %t, want %d true", level, rank, ok, i)
		}
	}
	if _, ok := seniorityRank("guru"); ok {
		t.Error("seniorityRank accepted an unknown level")
	}
	if rank, ok := seniorityRank("Sénior"); !ok || rank != 5 {
		t.Errorf("seniorityRank(Sénior) = %d %t", rank, ok)
	}
}
