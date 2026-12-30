package schematest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/LESdylan/automate/internal/domain/events"
)

func Check(t testing.TB, envelopes ...events.Envelope) {
	t.Helper()
	if len(envelopes) == 0 {
		t.Error("no event to validate")
	}
	for _, e := range envelopes {
		wire, err := json.Marshal(e)
		if err != nil {
			t.Errorf("%s: encode: %v", e.Type, err)
			continue
		}
		for _, name := range []string{"envelope", string(e.Type)} {
			schema, err := read(name)
			if err == nil {
				err = validate(schema, wire)
			}
			if err != nil {
				t.Errorf("%s does not conform to %s.json: %v\n%s", e.Type, name, err, wire)
			}
		}
	}
}

func Properties(name events.Type) ([]string, error) {
	raw, err := read(string(name))
	if err != nil {
		return nil, err
	}
	var schema struct {
		Properties struct {
			Payload struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"payload"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, fmt.Errorf("decode schema %s: %w", name, err)
	}
	var out []string
	for field := range schema.Properties.Payload.Properties {
		out = append(out, field)
	}
	slices.Sort(out)
	return out, nil
}

func read(name string) ([]byte, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("working directory: %w", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("find module root: %w", err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, errors.New("module root not found")
		}
		dir = parent
	}
	root, err := os.OpenRoot(filepath.Join(dir, "api", "schemas"))
	if err != nil {
		return nil, fmt.Errorf("open schemas: %w", err)
	}
	defer func() { _ = root.Close() }()
	raw, err := root.ReadFile(name + ".json")
	if err != nil {
		return nil, fmt.Errorf("read schema: %w", err)
	}
	return raw, nil
}

func decode(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, fmt.Errorf("decode JSON: %w", err)
	}
	return v, nil
}

type document struct {
	root map[string]any
}

func compile(raw []byte) (document, error) {
	v, err := decode(raw)
	if err != nil {
		return document{}, fmt.Errorf("schema: %w", err)
	}
	root, ok := v.(map[string]any)
	if !ok {
		return document{}, errors.New("schema: not an object")
	}
	doc := document{root: root}
	if err := doc.verify(root); err != nil {
		return document{}, fmt.Errorf("schema: %w", err)
	}
	return doc, nil
}

func (d document) verify(node any) error {
	schema, ok := node.(map[string]any)
	if !ok {
		return errors.New("subschema is not an object")
	}
	for keyword, arg := range schema {
		if err := d.verifyKeyword(keyword, arg); err != nil {
			return err
		}
	}
	return nil
}

func (d document) verifyKeyword(keyword string, arg any) error {
	var valid bool
	switch keyword {
	case "$schema", "title", "description", "format":
		_, valid = arg.(string)
	case "const":
		valid = true
	case "enum":
		_, valid = arg.([]any)
	case "required":
		_, valid = stringList(arg)
	case "type":
		valid = validTypeSpec(arg)
	case "pattern":
		s, isString := arg.(string)
		_, err := regexp.Compile(s)
		valid = isString && err == nil
	case "minLength", "maxLength", "minimum", "maximum", "minItems", "maxItems":
		_, valid = number(arg)
	case "additionalProperties":
		_, valid = arg.(bool)
	case "$ref":
		_, err := d.resolve(arg)
		valid = err == nil
	case "items":
		return d.verify(arg)
	case "properties", "$defs":
		return d.verifyChildren(arg, keyword)
	default:
		return fmt.Errorf("unsupported keyword %q", keyword)
	}
	if !valid {
		return fmt.Errorf("unsupported value for %q", keyword)
	}
	return nil
}

func validTypeSpec(arg any) bool {
	names, isList := stringList(arg)
	if name, isString := arg.(string); isString {
		names, isList = []string{name}, true
	}
	return isList && !slices.ContainsFunc(names, func(n string) bool {
		return !slices.Contains([]string{"object", "array", "string", "integer", "number", "boolean", "null"}, n)
	})
}

func (d document) verifyChildren(arg any, keyword string) error {
	children, isObject := arg.(map[string]any)
	if !isObject {
		return fmt.Errorf("unsupported value for %q", keyword)
	}
	for _, child := range children {
		if err := d.verify(child); err != nil {
			return err
		}
	}
	return nil
}

func (d document) resolve(ref any) (map[string]any, error) {
	s, _ := ref.(string)
	name, ok := strings.CutPrefix(s, "#/$defs/")
	defs, _ := d.root["$defs"].(map[string]any)
	target, found := defs[name].(map[string]any)
	if !ok || !found {
		return nil, fmt.Errorf("unresolved reference %q", s)
	}
	return target, nil
}

func validate(schema, value []byte) error {
	doc, err := compile(schema)
	if err != nil {
		return err
	}
	v, err := decode(value)
	if err != nil {
		return err
	}
	return doc.check(doc.root, v, "$")
}

func (d document) check(schema map[string]any, v any, path string) error {
	for keyword, arg := range schema {
		if err := d.checkKeyword(schema, keyword, arg, v, path); err != nil {
			return err
		}
	}
	return nil
}

func (d document) checkKeyword(schema map[string]any, keyword string, arg, v any, path string) error {
	switch keyword {
	case "$ref":
		target, err := d.resolve(arg)
		if err != nil {
			return err
		}
		return d.check(target, v, path)
	case "items":
		return d.checkItems(arg, v, path)
	case "required":
		return checkRequired(arg, v, path)
	case "properties":
		return d.checkProperties(arg, v, path)
	case "additionalProperties":
		return checkAdditionalProperties(schema, arg, v, path)
	default:
		if !checkScalarKeyword(keyword, arg, v) {
			return fmt.Errorf("%s: violates %s", path, keyword)
		}
		return nil
	}
}

func (d document) checkItems(arg, v any, path string) error {
	list, _ := v.([]any)
	item, _ := arg.(map[string]any)
	for i, x := range list {
		if err := d.check(item, x, path+"["+strconv.Itoa(i)+"]"); err != nil {
			return err
		}
	}
	return nil
}

func checkRequired(arg, v any, path string) error {
	object, is := v.(map[string]any)
	if !is {
		return nil
	}
	names, _ := stringList(arg)
	for _, name := range names {
		if _, present := object[name]; !present {
			return fmt.Errorf("%s: missing %q", path, name)
		}
	}
	return nil
}

func (d document) checkProperties(arg, v any, path string) error {
	object, _ := v.(map[string]any)
	children, _ := arg.(map[string]any)
	for name, child := range children {
		x, present := object[name]
		if !present {
			continue
		}
		sub, _ := child.(map[string]any)
		if err := d.check(sub, x, path+"."+name); err != nil {
			return err
		}
	}
	return nil
}

func checkAdditionalProperties(schema map[string]any, arg, v any, path string) error {
	if allowed, _ := arg.(bool); allowed {
		return nil
	}
	object, _ := v.(map[string]any)
	declared, _ := schema["properties"].(map[string]any)
	for name := range object {
		if _, known := declared[name]; !known {
			return fmt.Errorf("%s: unexpected property %q", path, name)
		}
	}
	return nil
}

func checkScalarKeyword(keyword string, arg, v any) bool {
	switch keyword {
	case "type":
		names, _ := stringList(arg)
		if name, single := arg.(string); single {
			names = []string{name}
		}
		return slices.ContainsFunc(names, func(n string) bool { return isType(n, v) })
	case "const":
		return equal(arg, v)
	case "enum":
		list, _ := arg.([]any)
		return slices.ContainsFunc(list, func(x any) bool { return equal(x, v) })
	case "pattern":
		if s, is := v.(string); is {
			pattern, _ := arg.(string)
			return regexp.MustCompile(pattern).MatchString(s)
		}
	case "minLength", "maxLength":
		if s, is := v.(string); is {
			return bounded(keyword, float64(utf8.RuneCountInString(s)), arg)
		}
	case "minItems", "maxItems":
		if list, is := v.([]any); is {
			return bounded(keyword, float64(len(list)), arg)
		}
	case "minimum", "maximum":
		if n, is := number(v); is {
			return bounded(keyword, n, arg)
		}
	}
	return true
}

func stringList(v any) ([]string, bool) {
	list, ok := v.([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		s, isString := x.(string)
		ok = ok && isString
		out = append(out, s)
	}
	return out, ok
}

func number(v any) (float64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := n.Float64()
	return f, err == nil
}

func bounded(keyword string, got float64, limit any) bool {
	n, _ := number(limit)
	if strings.HasPrefix(keyword, "min") {
		return got >= n
	}
	return got <= n
}

func isType(name string, v any) bool {
	switch x := v.(type) {
	case nil:
		return name == "null"
	case bool:
		return name == "boolean"
	case string:
		return name == "string"
	case []any:
		return name == "array"
	case map[string]any:
		return name == "object"
	case json.Number:
		if name == "integer" {
			_, err := strconv.ParseInt(x.String(), 10, 64)
			return err == nil
		}
		return name == "number"
	}
	return false
}

func equal(a, b any) bool {
	left, errLeft := json.Marshal(a)
	right, errRight := json.Marshal(b)
	return errLeft == nil && errRight == nil && bytes.Equal(left, right)
}
