package normalize

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestText(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"lower", "Hello WORLD", "hello world"},
		{"space", "  a\t b\n\nc  ", "a b c"},
		{"tags", "<p>Hello <b>world</b></p>", "hello world"},
		{"blocks", "<p>one</p><p>two</p>", "one two"},
		{"inline", "Go<b>lang</b>", "golang"},
		{"break", "one<br>two<br/>three", "one two three"},
		{"entities", "Caf&eacute; &amp; th&#233; &#xE9;", "cafe & the e"},
		{"nbsp", "a&nbsp;b", "a b"},
		{"accents", "Élève à Paris", "eleve a paris"},
		{"decomposed", "e\u0301le\u0300ve", "eleve"},
		{"latin", "España française cœur œuvre Cæsar Straße", "espana francaise coeur oeuvre caesar strasse"},
		{"script", `<script>alert("x")</script><style>p{color:red}</style>Visible`, "visible"},
		{"comment", "a<!-- hidden -->b", "ab"},
		{"apostrophe", "d’expérience", "d'experience"},
		{"stray", "a < b", "a < b"},
		{"empty", "", ""},
		{"idempotent", "  Cafe\t au   lait ", "cafe au lait"},
	} {
		for range 2 {
			if got := Text(c.in); got != c.want {
				t.Errorf("%s: got %q want %q", c.name, got, c.want)
			}
		}
		if Text(Text(c.in)) != Text(c.in) {
			t.Errorf("%s: not idempotent", c.name)
		}
	}
}

func TestExcerpt(t *testing.T) {
	for _, c := range []struct {
		name, in string
		max      int
		want     string
	}{
		{"short", "Hello", 1024, "hello"},
		{"normalized", "<p>CafÉ</p>  tail", 1024, "cafe tail"},
		{"word break", "alpha beta gamma", 10, "alpha beta"},
		{"mid word", "alpha beta gamma", 9, "alpha"},
		{"exact", "alpha beta", 10, "alpha beta"},
		{"rune", "你好 世界", 4, "你"},
		{"rune word", "你好 世界 啊", 7, "你好"},
		{"long word", strings.Repeat("你", 100), 7, "你你"},
		{"empty", "", 10, ""},
	} {
		for range 2 {
			if got := Excerpt(c.in, c.max); got != c.want {
				t.Errorf("%s: got %q want %q", c.name, got, c.want)
			}
		}
	}
}

func TestExcerptBounds(t *testing.T) {
	corpus := "Le café est prêt à être servi, señor. 你好世界。" + strings.Repeat("mot ", 300) + "fin"
	for _, maxLen := range []int{-5, 0, 1, 2, 3, 7, 10, 63, 100, 1024, 4096} {
		got := Excerpt(corpus, maxLen)
		limit := maxLen
		if limit <= 0 {
			limit = 1024
		}
		if len(got) > limit || !utf8.ValidString(got) || strings.HasSuffix(got, " ") {
			t.Errorf("max=%d: len=%d valid=%v", maxLen, len(got), utf8.ValidString(got))
		}
		if !strings.HasPrefix(Text(corpus), got) {
			t.Errorf("max=%d: not a prefix", maxLen)
		}
	}
	if got := Excerpt(corpus, 0); len(got) > 1024 || len(got) == 0 {
		t.Errorf("default limit: len=%d", len(got))
	}
}
