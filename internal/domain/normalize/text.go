package normalize

import (
	"html"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const DefaultExcerptLimit = 1024

var (
	scriptStyle = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script\s*>|<style\b[^>]*>.*?</style\s*>`)
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	blockTags   = map[string]bool{
		"p": true, "div": true, "br": true, "li": true, "ul": true, "ol": true,
		"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
		"tr": true, "td": true, "th": true, "table": true, "section": true,
		"article": true, "header": true, "footer": true, "blockquote": true,
		"pre": true, "hr": true, "dl": true, "dt": true, "dd": true,
		"address": true, "figure": true, "figcaption": true, "main": true, "aside": true, "nav": true,
	}
	accentFold = map[rune]string{
		'à': "a", 'á': "a", 'â': "a", 'ã': "a", 'ä': "a", 'å': "a",
		'è': "e", 'é': "e", 'ê': "e", 'ë': "e",
		'ì': "i", 'í': "i", 'î': "i", 'ï': "i",
		'ò': "o", 'ó': "o", 'ô': "o", 'õ': "o", 'ö': "o", 'ø': "o",
		'ù': "u", 'ú': "u", 'û': "u", 'ü': "u",
		'ý': "y", 'ÿ': "y", 'ç': "c", 'ñ': "n",
		'œ': "oe", 'æ': "ae", 'ß': "ss", 'ł': "l", 'đ': "d",
	}
)

func Text(s string) string {
	s = stripHTML(s)
	s = html.UnescapeString(s)
	s = strings.ToLower(s)
	s = foldAccents(s)
	s = strings.ReplaceAll(s, "’", "'")
	return strings.Join(strings.Fields(s), " ")
}

func Excerpt(s string, limit int) string {
	if limit <= 0 {
		limit = DefaultExcerptLimit
	}
	t := Text(s)
	if len(t) <= limit {
		return t
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(t[cut]) {
		cut--
	}
	if t[cut] == ' ' {
		return t[:cut]
	}
	if i := strings.LastIndexByte(t[:cut], ' '); i >= 0 {
		return t[:i]
	}
	return t[:cut]
}

func stripHTML(s string) string {
	s = scriptStyle.ReplaceAllString(s, "")
	s = htmlComment.ReplaceAllString(s, "")
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '<' {
			b.WriteByte(s[i])
			i++
			continue
		}
		j := strings.IndexByte(s[i+1:], '>')
		if j < 0 || !tagLike(s[i+1:i+1+j]) {
			b.WriteByte(s[i])
			i++
			continue
		}
		if blockTags[tagName(s[i+1:i+1+j])] {
			b.WriteByte(' ')
		}
		i += j + 2
	}
	return b.String()
}

func tagLike(inner string) bool {
	if inner == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(inner)
	return unicode.IsLetter(r) || r == '/' || r == '!' || r == '?'
}

func tagName(inner string) string {
	inner = strings.TrimLeft(inner, "/ \t\r\n")
	var b strings.Builder
	for _, r := range inner {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			break
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func foldAccents(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if rep, ok := accentFold[r]; ok {
			b.WriteString(rep)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
