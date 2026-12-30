package sqlstore

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/sources"
)

const timeLayout = "20060102150405.000000000"

func Stamp(t time.Time) string { return t.UTC().Format(timeLayout) }

func (d Dialect) timePtrArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return d.TimeArg(*t)
}

type nullTime struct {
	scan  func(any) (time.Time, error)
	value time.Time
	valid bool
}

func (d Dialect) timeTarget() nullTime { return nullTime{scan: d.ScanTime} }

func (n *nullTime) Scan(src any) error {
	if src == nil {
		n.valid = false
		n.value = time.Time{}
		return nil
	}
	t, err := n.scan(src)
	if err != nil {
		return err
	}
	n.value = t
	n.valid = true
	return nil
}

func (n nullTime) instant() time.Time {
	if !n.valid {
		return time.Time{}
	}
	return n.value
}

func (n nullTime) instantPtr() *time.Time {
	if !n.valid {
		return nil
	}
	t := n.value
	return &t
}

func text(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	return &v.String
}

func number(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	return &v.Float64
}

func integer(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	return &v.Int64
}

func optionalText(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

func optionalNumber(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func optionalInteger(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func optionalEnum[T ~string](v *T) any {
	if v == nil {
		return nil
	}
	return string(*v)
}

func enumPtr[T ~string](v sql.NullString) *T {
	if !v.Valid {
		return nil
	}
	t := T(v.String)
	return &t
}

type encoder struct{ err error }

func (e *encoder) json(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		e.err = errors.Join(e.err, fmt.Errorf("encode column: %w", err))
		return nil
	}
	if string(raw) == "null" {
		return nil
	}
	return string(raw)
}

type decoder struct{ err error }

func (d *decoder) json(v sql.NullString, dst any) {
	raw := "null"
	if v.Valid {
		raw = v.String
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		d.err = errors.Join(d.err, fmt.Errorf("decode column: %w", err))
	}
}

func Scope(name string, values ...string) string {
	for _, v := range values {
		name += fmt.Sprintf("/%d:%s", len(v), v)
	}
	return name + "\x00"
}

func resume(query, after, cursor string) (string, error) {
	if cursor == "" {
		return after, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	key, ok := strings.CutPrefix(string(raw), query)
	if err != nil || !ok || key <= after {
		return "", app.ErrInvalidCursor
	}
	return key, nil
}

func bounds(query, after, through string, limit int, cursor string) (string, error) {
	key, err := resume(query, after, cursor)
	if limit <= 0 || err != nil || through != "" && key >= through {
		return "", app.ErrInvalidCursor
	}
	return key, nil
}

type entry[T any] struct {
	key   string
	value T
}

func pageOf[T any](query string, rows []entry[T], limit int, visible func(T) (T, bool)) app.Page[T] {
	var out app.Page[T]
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	for _, r := range rows {
		v := r.value
		if visible != nil {
			var ok bool
			if v, ok = visible(v); !ok {
				continue
			}
		}
		out.Items = append(out.Items, v)
	}
	if more {
		out.Cursor = base64.RawURLEncoding.EncodeToString([]byte(query + rows[limit-1].key))
	}
	return out
}

func invert(digits string) string {
	raw := []byte(digits)
	for i, d := range raw {
		if d >= '0' && d <= '9' {
			raw[i] = '9' - (d - '0')
		}
	}
	return string(raw)
}

func splitMatchKey(key string) (string, string, bool) {
	body, ok := strings.CutPrefix(key, "MATCH#")
	if !ok || len(body) <= len(timeLayout) || body[len(timeLayout)] != '#' {
		return "", "", false
	}
	return body[:len(timeLayout)], body[len(timeLayout)+1:], true
}

func matchedAt(inverted string) (time.Time, error) {
	t, err := time.Parse(timeLayout, invert(inverted))
	if err != nil {
		return time.Time{}, fmt.Errorf("decode match time: %w", err)
	}
	return time.Unix(t.Unix(), int64(t.Nanosecond())).UTC(), nil
}

func memberPointer(m sources.Membership) string { return m.SourceID + "#" + m.ExternalID }

func splitMemberPointer(key string) (string, string, bool) {
	sourceID, externalID, ok := strings.Cut(key, "#")
	if !ok || sourceID == "" || externalID == "" {
		return "", "", false
	}
	return sourceID, externalID, true
}

func outboxKey(at time.Time, id string) string { return Stamp(at) + "#" + id }

func splitOutboxKey(key string) (time.Time, string, bool) {
	if len(key) <= len(timeLayout) || key[len(timeLayout)] != '#' {
		return time.Time{}, "", false
	}
	at, err := time.Parse(timeLayout, key[:len(timeLayout)])
	if err != nil {
		return time.Time{}, "", false
	}
	return at.UTC(), key[len(timeLayout)+1:], true
}
