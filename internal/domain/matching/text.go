package matching

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

func normalize(s string) string {
	var b strings.Builder
	pendingSpace := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) {
			pendingSpace = b.Len() > 0
			continue
		}
		if pendingSpace {
			b.WriteByte(' ')
			pendingSpace = false
		}
		b.WriteRune(foldAccent(r))
	}
	return b.String()
}

func foldAccent(r rune) rune {
	switch r {
	case 'à', 'á', 'â', 'ã', 'ä', 'å':
		return 'a'
	case 'ç':
		return 'c'
	case 'è', 'é', 'ê', 'ë':
		return 'e'
	case 'ì', 'í', 'î', 'ï':
		return 'i'
	case 'ñ':
		return 'n'
	case 'ò', 'ó', 'ô', 'õ', 'ö':
		return 'o'
	case 'ù', 'ú', 'û', 'ü':
		return 'u'
	case 'ý', 'ÿ':
		return 'y'
	default:
		return r
	}
}

func canonicalSkill(s string) string {
	n := normalize(s)
	switch n {
	case "golang":
		return "go"
	case "js":
		return "javascript"
	case "ts":
		return "typescript"
	case "node", "nodejs":
		return "node.js"
	case "postgres":
		return "postgresql"
	case "k8s":
		return "kubernetes"
	case "py", "python3":
		return "python"
	case "reactjs", "react.js":
		return "react"
	case "vuejs", "vue.js":
		return "vue"
	case "csharp":
		return "c#"
	case "dotnet":
		return ".net"
	case "gcp", "google cloud platform":
		return "google cloud"
	case "amazon web services":
		return "aws"
	default:
		return n
	}
}

func canonicalLanguage(s string) string {
	n := normalize(s)
	switch n {
	case "en", "eng", "anglais", "ingles":
		return "english"
	case "fr", "fra", "fre", "francais", "frances":
		return "french"
	case "es", "spa", "espagnol", "espanol", "castellano":
		return "spanish"
	case "de", "deu", "ger", "deutsch", "allemand", "aleman":
		return "german"
	case "it", "ita", "italien", "italiano":
		return "italian"
	case "pt", "por", "portugais":
		return "portuguese"
	case "nl", "nld", "neerlandais", "holandes":
		return "dutch"
	default:
		return n
	}
}

func negated(s string) bool {
	_, ok := negation(s)
	return ok
}

func negation(s string) (string, bool) {
	n := normalize(s)
	for _, prefix := range []string{"no ", "not ", "non ", "sans ", "sin ", "pas de ", "pas d'", "aucun ", "aucune ", "ningun ", "ninguna ", "kein ", "keine "} {
		if strings.HasPrefix(n, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(n, prefix)), true
		}
	}
	for _, suffix := range []string{" not required", " non requis", " no requerido", " pas requis"} {
		if strings.HasSuffix(n, suffix) {
			return strings.TrimSpace(strings.TrimSuffix(n, suffix)), true
		}
	}
	return "", false
}

func seniorityRank(level string) (int, bool) {
	switch normalize(level) {
	case "intern":
		return 0, true
	case "entry":
		return 1, true
	case "junior":
		return 2, true
	case "associate":
		return 3, true
	case "mid":
		return 4, true
	case "senior":
		return 5, true
	case "lead":
		return 6, true
	case "staff":
		return 7, true
	case "principal":
		return 8, true
	case "manager":
		return 9, true
	case "director":
		return 10, true
	case "executive":
		return 11, true
	default:
		return 0, false
	}
}

func years(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func derefStrings(values *[]string) []string {
	if values == nil {
		return nil
	}
	return *values
}

func normalizedSet(values []string, canonical func(string) string) []string {
	var out []string
	for _, v := range values {
		n := canonical(v)
		if n == "" || slices.Contains(out, n) {
			continue
		}
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

func textSet(values []string) []string {
	return normalizedSet(values, normalize)
}

func skillResolver(aliases map[string][]string) func(string) string {
	if len(aliases) == 0 {
		return canonicalSkill
	}
	overrides := make(map[string]string)
	for _, name := range slices.Sorted(maps.Keys(aliases)) {
		target := canonicalSkill(name)
		if target == "" {
			continue
		}
		for _, alias := range aliases[name] {
			if key := normalize(alias); key != "" {
				overrides[key] = target
			}
		}
	}
	return func(raw string) string {
		if name, ok := overrides[normalize(raw)]; ok {
			return name
		}
		return canonicalSkill(raw)
	}
}

func languageSet(values []string) []string {
	return normalizedSet(values, canonicalLanguage)
}

func mandatory(values []string, canonical func(string) string) ([]string, []string) {
	var kept, ignored []string
	for _, v := range values {
		if subject, ok := negation(v); ok {
			n := canonical(subject)
			if n != "" && !slices.Contains(ignored, n) {
				ignored = append(ignored, n)
			}
			continue
		}
		n := canonical(v)
		if n == "" || slices.Contains(kept, n) {
			continue
		}
		kept = append(kept, n)
	}
	slices.Sort(kept)
	slices.Sort(ignored)
	return kept, difference(ignored, kept)
}

func membership(values []string) map[string]bool {
	m := make(map[string]bool, len(values))
	for _, v := range values {
		m[v] = true
	}
	return m
}

func partition(values []string, known map[string]bool) ([]string, []string) {
	var matched, missing []string
	for _, v := range values {
		if known[v] {
			matched = append(matched, v)
			continue
		}
		missing = append(missing, v)
	}
	return matched, missing
}

func union(a, b []string) []string {
	var out []string
	for _, v := range a {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	for _, v := range b {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}

func difference(a, b []string) []string {
	var out []string
	for _, v := range a {
		if !slices.Contains(b, v) {
			out = append(out, v)
		}
	}
	return out
}
