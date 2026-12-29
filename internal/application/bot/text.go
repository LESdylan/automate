package bot

import (
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/univers42/jobRadar42/internal/infrastructure/telegram"
)

const replyLimit = 4095

func escape(s string) string { return telegram.Escape(s) }

func clip(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	n := 0
	for i := range s {
		if n == limit {
			return s[:i]
		}
		n++
	}
	return s
}

func fitReply(text string) string {
	if utf8.RuneCountInString(text) <= replyLimit {
		return text
	}
	var b strings.Builder
	for _, line := range strings.Split(text, "\n") {
		line = clip(line, replyLimit-2)
		if utf8.RuneCountInString(b.String())+utf8.RuneCountInString(line)+1 > replyLimit-1 {
			break
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(line)
	}
	b.WriteString("\n…")
	return b.String()
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func instant(t *time.Time) string {
	if t == nil {
		return "not stated"
	}
	return stamp(*t)
}

func joined(values []string) string {
	if len(values) == 0 {
		return "none"
	}
	return escape(strings.Join(values, ", "))
}

func optional(values *[]string) string {
	if values == nil {
		return "not stated"
	}
	return joined(*values)
}

func counted(n int64, truncated bool) string {
	if truncated {
		return strconv.FormatInt(n, 10) + "+"
	}
	return strconv.FormatInt(n, 10)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
