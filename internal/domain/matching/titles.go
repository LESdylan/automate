package matching

import (
	"slices"
	"strings"
	"unicode"
)

var titleTokenAliases = map[string]string{
	"developer":     "engineer",
	"programmer":    "engineer",
	"ingenieur":     "engineer",
	"developpeur":   "engineer",
	"ingeniero":     "engineer",
	"desarrollador": "engineer",
	"programador":   "engineer",
}

var titleTokenPairs = map[string]string{
	"full stack": "fullstack",
	"back end":   "backend",
	"front end":  "frontend",
}

func titleWords(value string) []string {
	var words []string
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			words = append(words, b.String())
			b.Reset()
		}
	}
	for _, r := range normalize(value) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '+' || r == '#' {
			b.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	return words
}

func titleTokens(value string) []string {
	words := titleWords(value)
	var out []string
	for i := 0; i < len(words); i++ {
		if i+1 < len(words) {
			if merged, ok := titleTokenPairs[words[i]+" "+words[i+1]]; ok {
				out = append(out, merged)
				i++
				continue
			}
		}
		if alias, ok := titleTokenAliases[words[i]]; ok {
			out = append(out, alias)
			continue
		}
		out = append(out, words[i])
	}
	return out
}

func titleCovers(accepted, title string) bool {
	want, have := titleTokens(accepted), titleTokens(title)
	if len(want) == 0 {
		return false
	}
	return containsAll(have, want)
}

func containsAll(have, want []string) bool {
	for _, token := range want {
		if !slices.Contains(have, token) {
			return false
		}
	}
	return true
}
