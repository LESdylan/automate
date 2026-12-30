package normalize

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/LESdylan/automate/internal/domain/jobs"
)

type termMatch struct {
	pos, end int
	value    string
	lang     string
	order    int
}

type guard struct {
	prev, next map[string]bool
	nextDigits bool
}

var wordGuards = map[string]guard{
	"stage":         {prev: wordSet("early", "seed", "late", "series", "growth", "pre", "startup")},
	"associate":     {next: wordSet("s", "degree", "degrees")},
	"entry":         {prev: wordSet("data")},
	"apprentissage": {next: wordSet("automatique", "profond", "statistique", "supervise", "non")},
	"aprendizaje":   {next: wordSet("automático", "profundo", "supervisado", "no")},
	"go": {
		prev: wordSet("to", "will", "can", "should", "must", "we", "you", "lets", "let", "please", "gonna", "going"),
		next: wordSet("to", "above", "beyond", "the", "live", "forward", "back", "on", "off", "out", "in", "up", "down", "through", "over", "under", "around", "ahead", "further", "getter", "getters", "going", "gone", "went"),
	},
	"rest":   {prev: wordSet("at"), next: wordSet("of")},
	"swift":  {next: wordSet("and", "learner", "decision", "decisions", "action", "actions", "response", "responses")},
	"react":  {prev: wordSet("to", "will", "can", "should", "must", "ability"), next: wordSet("to", "quickly", "fast", "positively", "accordingly")},
	"spark":  {next: wordSet("innovation", "joy", "creativity", "interest", "change")},
	"spring": {prev: wordSet("in", "during", "by", "each", "every"), nextDigits: true},
}

var negations = wordSet("not", "no", "non", "pas", "sin", "never", "jamais", "nunca", "sans", "without", "neither", "ni")

func wordSet(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[Text(w)] = true
	}
	return m
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '+' || r == '#' || r == '&'
}

func boundaryOK(text string, start, end int) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(text[:start])
		if isWordRune(r) {
			return false
		}
	}
	if end < len(text) {
		r, _ := utf8.DecodeRuneInString(text[end:])
		if isWordRune(r) {
			return false
		}
	}
	return true
}

func cleanWord(w string) string {
	return strings.Trim(w, ".,;:!?()[]\"'")
}

func prevWord(text string, pos int) string {
	fields := strings.Fields(text[:pos])
	if len(fields) == 0 {
		return ""
	}
	return cleanWord(fields[len(fields)-1])
}

func nextWord(text string, pos int) string {
	fields := strings.Fields(text[pos:])
	if len(fields) == 0 {
		return ""
	}
	return cleanWord(fields[0])
}

func guarded(text string, start, end int, word string) bool {
	g, ok := wordGuards[word]
	if !ok {
		return false
	}
	if g.prev[prevWord(text, start)] {
		return true
	}
	next := nextWord(text, end)
	if g.next[next] {
		return true
	}
	if g.nextDigits && next != "" && strings.IndexFunc(next, func(r rune) bool { return !unicode.IsDigit(r) }) < 0 {
		return true
	}
	return false
}

func negated(text string, start, end int) bool {
	prev := strings.Fields(text[:start])
	for i := len(prev) - 1; i >= 0 && i >= len(prev)-3; i-- {
		if negations[cleanWord(prev[i])] {
			return true
		}
	}
	next := strings.Fields(text[end:])
	return len(next) > 0 && negations[cleanWord(next[0])]
}

func findWord(text, word string) []int {
	var out []int
	if word == "" {
		return out
	}
	for off := 0; off+len(word) <= len(text); {
		i := strings.Index(text[off:], word)
		if i < 0 {
			break
		}
		p := off + i
		if boundaryOK(text, p, p+len(word)) && !guarded(text, p, p+len(word), word) {
			out = append(out, p)
		}
		off = p + len(word)
	}
	return out
}

func langCodes(langs map[string]Language) []string {
	codes := make([]string, 0, len(langs))
	for code := range langs {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	return codes
}

func findTerms(text string, langs map[string]Language, pick func(Language) []Terms) []termMatch {
	var out []termMatch
	for _, code := range langCodes(langs) {
		out = appendLanguageTerms(out, text, code, pick(langs[code]))
	}
	sortTermMatches(out)
	return out
}

func appendLanguageTerms(out []termMatch, text, code string, terms []Terms) []termMatch {
	for order, t := range terms {
		for _, w := range t.Words {
			kw := Text(w)
			for _, p := range findWord(text, kw) {
				out = append(out, termMatch{pos: p, end: p + len(kw), value: t.Value, lang: code, order: order})
			}
		}
	}
	return out
}

func sortTermMatches(out []termMatch) {
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.pos != b.pos {
			return a.pos < b.pos
		}
		if a.end != b.end {
			return a.end > b.end
		}
		if a.lang != b.lang {
			return a.lang < b.lang
		}
		return a.order < b.order
	})
}

type sectionMarker struct {
	pos       int
	preferred bool
}

type sections struct {
	markers []sectionMarker
}

func buildSections(text string, langs map[string]Language) sections {
	var s sections
	for _, code := range langCodes(langs) {
		lang := langs[code]
		for _, w := range lang.Required {
			for _, p := range findWord(text, Text(w)) {
				s.markers = append(s.markers, sectionMarker{pos: p})
			}
		}
		for _, w := range lang.Preferred {
			for _, p := range findWord(text, Text(w)) {
				s.markers = append(s.markers, sectionMarker{pos: p, preferred: true})
			}
		}
	}
	sort.Slice(s.markers, func(i, j int) bool { return s.markers[i].pos < s.markers[j].pos })
	return s
}

func (s sections) preferred(pos int) bool {
	out := false
	for _, m := range s.markers {
		if m.pos >= pos {
			break
		}
		out = m.preferred
	}
	return out
}

var lowSeniority = wordSet("intern", "entry", "junior", "associate")

type textSpan struct{ start, end int }

func seniorityRoles(text string, langs map[string]Language) []textSpan {
	var out []textSpan
	for _, code := range langCodes(langs) {
		for _, phrase := range langs[code].SeniorityRoles {
			kw := Text(phrase)
			for _, p := range findWord(text, kw) {
				out = append(out, textSpan{start: p, end: p + len(kw)})
			}
		}
	}
	return out
}

func covers(spans []textSpan, m termMatch) bool {
	for _, s := range spans {
		if s.start <= m.pos && m.end <= s.end {
			return true
		}
	}
	return false
}

func seniority(text string, langs map[string]Language) *jobs.Seniority {
	matches := findTerms(text, langs, func(l Language) []Terms { return l.Seniority })
	if len(matches) == 0 {
		return nil
	}
	roles := seniorityRoles(text, langs)
	var best termMatch
	found := false
	for _, m := range matches {
		if covers(roles, m) {
			continue
		}
		if !found || preferSeniority(m, best) {
			best, found = m, true
		}
	}
	if !found {
		return nil
	}
	return new(jobs.Seniority(best.value))
}

func preferSeniority(candidate, current termMatch) bool {
	if lowSeniority[candidate.value] != lowSeniority[current.value] {
		return lowSeniority[candidate.value]
	}
	if lowSeniority[candidate.value] {
		return candidate.order > current.order
	}
	return candidate.order < current.order
}

func structuredTermValues(raw *string, langs map[string]Language, pick func(Language) []Terms) []string {
	if raw == nil {
		return nil
	}
	var values []string
	value := Text(*raw)
	for _, code := range langCodes(langs) {
		for _, t := range pick(langs[code]) {
			for _, w := range t.Words {
				if Text(w) == value {
					values = append(values, t.Value)
				}
			}
		}
	}
	return values
}

func employment(structured *string, text string, langs map[string]Language) *jobs.EmploymentType {
	if values := structuredTermValues(structured, langs, func(l Language) []Terms { return l.Employment }); len(values) > 0 {
		return new(jobs.EmploymentType(values[0]))
	}
	matches := findTerms(text, langs, func(l Language) []Terms { return l.Employment })
	if len(matches) == 0 {
		return nil
	}
	return new(jobs.EmploymentType(matches[0].value))
}

func remotePolicy(remote *bool, workplace *string, text string, langs map[string]Language) *jobs.RemotePolicy {
	if policy, decided := structuredRemotePolicy(remote, workplace, langs); decided {
		return policy
	}
	values := map[jobs.RemotePolicy]bool{}
	for _, m := range findTerms(text, langs, func(l Language) []Terms { return l.Remote }) {
		if !negated(text, m.pos, m.end) {
			values[jobs.RemotePolicy(m.value)] = true
		}
	}
	if values[jobs.Hybrid] {
		return new(jobs.Hybrid)
	}
	if len(values) == 1 {
		for v := range values {
			return new(v)
		}
	}
	return nil
}

func structuredRemotePolicy(remote *bool, workplace *string, langs map[string]Language) (*jobs.RemotePolicy, bool) {
	var evidence []jobs.RemotePolicy
	for _, value := range structuredTermValues(workplace, langs, func(l Language) []Terms { return l.Remote }) {
		evidence = append(evidence, jobs.RemotePolicy(value))
	}
	if remote != nil && *remote {
		evidence = append(evidence, jobs.Remote)
	}
	if len(evidence) == 0 {
		return nil, false
	}
	for _, v := range evidence[1:] {
		if v != evidence[0] {
			return nil, true
		}
	}
	return new(evidence[0]), true
}

type experienceMatch struct {
	pos                int
	minYears, maxYears float64
	hasMax             bool
}

func experience(text string, langs map[string]Language) (*float64, *float64) {
	var best *experienceMatch
	for _, code := range langCodes(langs) {
		re, ok := compileExperienceRegex(langs[code])
		if !ok {
			continue
		}
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			if best != nil && m[0] >= best.pos {
				continue
			}
			if parsed, ok := parseExperienceMatch(text, m); ok {
				best = &parsed
			}
		}
	}
	if best == nil {
		return nil, nil
	}
	if best.hasMax {
		return new(best.minYears), new(best.maxYears)
	}
	return new(best.minYears), nil
}

func compileExperienceRegex(lang Language) (*regexp.Regexp, bool) {
	if len(lang.Experience) == 0 {
		return nil, false
	}
	markers := make([]string, 0, len(lang.ExperienceMin))
	for _, m := range lang.ExperienceMin {
		markers = append(markers, regexp.QuoteMeta(Text(m)))
	}
	phrases := make([]string, 0, len(lang.Experience))
	for _, p := range lang.Experience {
		phrases = append(phrases, regexp.QuoteMeta(Text(p)))
	}
	pattern := `\b(?:(` + strings.Join(markers, "|") + `)\s+)?(\d+(?:[.,]\d+)?)\s*(\+)?\s*(?:(?:-|–|—|to|a|et)\s*(\d+(?:[.,]\d+)?)\s*)?(?:` + strings.Join(phrases, "|") + `)\b`
	re, err := regexp.Compile(pattern)
	return re, err == nil
}

func parseExperienceMatch(text string, m []int) (experienceMatch, bool) {
	minYears, err := strconv.ParseFloat(strings.ReplaceAll(text[m[4]:m[5]], ",", "."), 64)
	if err != nil {
		return experienceMatch{}, false
	}
	f := experienceMatch{pos: m[0], minYears: minYears}
	if m[8] >= 0 && m[2] < 0 && m[6] < 0 {
		maxYears, err := strconv.ParseFloat(strings.ReplaceAll(text[m[8]:m[9]], ",", "."), 64)
		if err == nil {
			f.maxYears, f.hasMax = maxYears, true
		}
	}
	return f, true
}

func wordStarts(text string) []int {
	var starts []int
	inWord := false
	for i, r := range text {
		if unicode.IsSpace(r) {
			inWord = false
			continue
		}
		if !inWord {
			starts = append(starts, i)
			inWord = true
		}
	}
	return starts
}

func wordIndex(starts []int, pos int) int {
	return sort.Search(len(starts), func(i int) bool { return starts[i] > pos }) - 1
}

func languages(text string, langs map[string]Language, sec sections) *[]string {
	matches := findTerms(text, langs, func(l Language) []Terms { return l.Languages })
	if len(matches) == 0 {
		return nil
	}
	starts := wordStarts(text)
	markerWords := proficiencyMarkers(text, langs, starts)
	seen := map[string]bool{}
	var out []string
	for _, m := range matches {
		if seen[m.value] || negated(text, m.pos, m.end) || sec.preferred(m.pos) {
			continue
		}
		first, last := wordIndex(starts, m.pos), wordIndex(starts, m.end-1)
		if hasNearbyMarker(markerWords, first, last) {
			seen[m.value] = true
			out = append(out, m.value)
		}
	}
	return listOrNil(out)
}

func proficiencyMarkers(text string, langs map[string]Language, starts []int) map[int]bool {
	markerWords := map[int]bool{}
	for _, code := range langCodes(langs) {
		for _, w := range langs[code].Proficiency {
			for _, p := range findWord(text, Text(w)) {
				markerWords[wordIndex(starts, p)] = true
			}
		}
	}
	return markerWords
}

func hasNearbyMarker(markerWords map[int]bool, first, last int) bool {
	for w := first - 6; w <= last+6; w++ {
		if markerWords[w] {
			return true
		}
	}
	return false
}

type skillMatch struct {
	pos  int
	name string
}

func skills(text string, langs map[string]Language, sec sections) (*[]string, *[]string) {
	matches := collectSkillMatches(text, langs)
	req, pref := partitionSkills(matches, sec)
	return listOrNil(req), listOrNil(pref)
}

func collectSkillMatches(text string, langs map[string]Language) []skillMatch {
	var matches []skillMatch
	for _, code := range langCodes(langs) {
		for _, s := range langs[code].Skills {
			for _, alias := range s.Aliases {
				for _, p := range findWord(text, Text(alias)) {
					matches = append(matches, skillMatch{pos: p, name: s.Name})
				}
			}
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].pos != matches[j].pos {
			return matches[i].pos < matches[j].pos
		}
		return matches[i].name < matches[j].name
	})
	return matches
}

func partitionSkills(matches []skillMatch, sec sections) (req, preferred []string) {
	reqSeen, prefSeen := map[string]bool{}, map[string]bool{}
	var pref []string
	for _, m := range matches {
		if sec.preferred(m.pos) {
			if !reqSeen[m.name] && !prefSeen[m.name] {
				prefSeen[m.name] = true
				pref = append(pref, m.name)
			}
			continue
		}
		if !reqSeen[m.name] {
			reqSeen[m.name] = true
			req = append(req, m.name)
		}
	}
	for _, name := range pref {
		if !reqSeen[name] {
			preferred = append(preferred, name)
		}
	}
	return req, preferred
}

func listOrNil(values []string) *[]string {
	if len(values) == 0 {
		return nil
	}
	return &values
}

type countryNames struct {
	code  string
	names []string
}

var countryTable = []countryNames{
	{"FR", []string{"france", "francia"}},
	{"ES", []string{"spain", "espagne", "espana"}},
	{"DE", []string{"germany", "allemagne", "alemania", "deutschland"}},
	{"IT", []string{"italy", "italie", "italia"}},
	{"PT", []string{"portugal"}},
	{"NL", []string{"netherlands", "pays-bas", "paises bajos", "holland", "holanda"}},
	{"BE", []string{"belgium", "belgique", "belgica"}},
	{"IE", []string{"ireland", "irlande", "irlanda"}},
	{"LU", []string{"luxembourg", "luxemburgo"}},
	{"CH", []string{"switzerland", "suisse", "suiza"}},
	{"AT", []string{"austria", "autriche"}},
	{"GB", []string{"united kingdom", "uk", "great britain", "royaume-uni", "reino unido", "gran bretana", "england", "angleterre", "inglaterra", "scotland", "ecosse", "escocia", "wales", "gales", "northern ireland"}},
	{"US", []string{"united states", "usa", "etats-unis", "estados unidos"}},
	{"CA", []string{"canada"}},
	{"MX", []string{"mexico", "mexique"}},
	{"BR", []string{"brazil", "bresil", "brasil"}},
	{"AR", []string{"argentina", "argentine"}},
	{"CL", []string{"chile", "chili"}},
	{"CO", []string{"colombia", "colombie"}},
	{"PL", []string{"poland", "pologne", "polonia"}},
	{"SE", []string{"sweden", "suede", "suecia"}},
	{"NO", []string{"norway", "norvege", "noruega"}},
	{"DK", []string{"denmark", "danemark", "dinamarca"}},
	{"FI", []string{"finland", "finlande", "finlandia"}},
	{"GR", []string{"greece", "grece", "grecia"}},
	{"RO", []string{"romania", "roumanie", "rumania"}},
	{"BG", []string{"bulgaria", "bulgarie"}},
	{"HR", []string{"croatia", "croatie", "croacia"}},
	{"SI", []string{"slovenia", "slovenie", "eslovenia"}},
	{"SK", []string{"slovakia", "slovaquie", "eslovaquia"}},
	{"CZ", []string{"czech republic", "czechia", "republique tcheque", "chequia", "republica checa"}},
	{"HU", []string{"hungary", "hongrie", "hungria"}},
	{"EE", []string{"estonia", "estonie"}},
	{"LV", []string{"latvia", "lettonie", "letonia"}},
	{"LT", []string{"lithuania", "lituanie", "lituania"}},
	{"MT", []string{"malta", "malte"}},
	{"CY", []string{"cyprus", "chypre", "chipre"}},
	{"IS", []string{"iceland", "islande", "islandia"}},
	{"LI", []string{"liechtenstein"}},
	{"AD", []string{"andorra", "andorre"}},
	{"MC", []string{"monaco"}},
	{"SM", []string{"san marino", "saint-marin"}},
	{"AU", []string{"australia", "australie"}},
	{"NZ", []string{"new zealand", "nouvelle-zelande", "nueva zelanda"}},
	{"JP", []string{"japan", "japon"}},
	{"CN", []string{"china", "chine"}},
	{"IN", []string{"india", "inde"}},
	{"SG", []string{"singapore", "singapour", "singapur"}},
	{"IL", []string{"israel"}},
	{"AE", []string{"united arab emirates", "emirats arabes unis", "emiratos arabes unidos", "uae"}},
	{"ZA", []string{"south africa", "afrique du sud", "sudafrica"}},
	{"TR", []string{"turkey", "turquie", "turquia"}},
	{"UA", []string{"ukraine"}},
	{"RU", []string{"russia", "russie", "rusia"}},
}

func country(text string) *string {
	found := map[string]bool{}
	for _, c := range countryTable {
		for _, name := range c.names {
			if len(findWord(text, name)) > 0 {
				found[c.code] = true
				break
			}
		}
	}
	if len(found) != 1 {
		return nil
	}
	for code := range found {
		return new(code)
	}
	return nil
}

func relocationSupport(text string, langs map[string]Language) *bool {
	var support *bool
	for _, m := range findTerms(text, langs, func(l Language) []Terms { return l.Relocation }) {
		start := strings.LastIndexAny(text[:m.pos], ".!?;") + 1
		if m.value == "false" || negated(text[start:], m.pos-start, m.end-start) {
			return new(false)
		}
		if m.value == "true" {
			support = new(true)
		}
	}
	return support
}
