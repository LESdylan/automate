package httpapi

import (
	"bufio"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

type specOperation struct {
	id       string
	method   string
	path     string
	statuses []int
}

var (
	pathLine      = regexp.MustCompile(`^  (/[^:]*):$`)
	methodLine    = regexp.MustCompile(`^    (get|post|put|delete|patch|head|options):$`)
	operationLine = regexp.MustCompile(`^      operationId: (.+)$`)
	statusLine    = regexp.MustCompile(`^        '([0-9]{3})':$`)
)

func scanSpec(t *testing.T) []specOperation {
	t.Helper()
	file, err := os.Open("../../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	var out []specOperation
	var current *specOperation
	inPaths := false
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "paths:" {
			inPaths = true
			continue
		}
		if !inPaths {
			continue
		}
		if strings.HasPrefix(line, "components:") {
			break
		}
		if m := pathLine.FindStringSubmatch(line); m != nil {
			out = append(out, specOperation{path: m[1]})
			current = &out[len(out)-1]
			continue
		}
		if current == nil {
			continue
		}
		if m := methodLine.FindStringSubmatch(line); m != nil {
			current.method = strings.ToUpper(m[1])
			continue
		}
		if m := operationLine.FindStringSubmatch(line); m != nil {
			current.id = strings.TrimSpace(m[1])
			continue
		}
		if m := statusLine.FindStringSubmatch(line); m != nil {
			status, _ := strconv.Atoi(m[1])
			current.statuses = append(current.statuses, status)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestContractTableMatchesSpec(t *testing.T) {
	spec := scanSpec(t)
	if len(spec) == 0 {
		t.Fatal("no operations scanned from api/openapi.yaml")
	}
	specByID := make(map[string]specOperation, len(spec))
	for _, op := range spec {
		if op.id == "" || op.method == "" {
			t.Fatalf("spec operation missing id or method: %+v", op)
		}
		specByID[op.id] = op
	}
	tableByID := make(map[string]operation, len(operations))
	for _, op := range operations {
		tableByID[op.id] = op
	}
	for id, op := range tableByID {
		want, ok := specByID[id]
		if !ok {
			t.Errorf("operation %s is in the table but not in api/openapi.yaml", id)
			continue
		}
		if op.method != want.method || op.path != want.path {
			t.Errorf("operation %s: table %s %s, spec %s %s", id, op.method, op.path, want.method, want.path)
		}
	}
	for id := range specByID {
		if _, ok := tableByID[id]; !ok {
			t.Errorf("operation %s is in api/openapi.yaml but not in the table", id)
		}
	}
	if len(specByID) != len(operations) {
		t.Errorf("spec has %d operations, table has %d", len(specByID), len(operations))
	}
}

func TestContractSuccessShapes(t *testing.T) {
	spec := scanSpec(t)
	statusByID := make(map[string][]int, len(spec))
	for _, op := range spec {
		statusByID[op.id] = op.statuses
	}
	f := newHTTPFixture(t)
	for _, op := range operations {
		t.Run(op.id, func(t *testing.T) {
			statuses := statusByID[op.id]
			found := false
			for _, s := range statuses {
				if s == op.success {
					found = true
				}
			}
			if !found {
				t.Fatalf("success status %d not documented for %s", op.success, op.id)
			}
			rec := f.do(t, op.method, op.path, f.successBody(op.id), true)
			if rec.Code != op.success {
				t.Fatalf("%s: status %d, want %d: %s", op.id, rec.Code, op.success, rec.Body.String())
			}
			assertShape(t, op.id, rec.Body.Bytes())
		})
	}
}

func TestContractErrorStatuses(t *testing.T) {
	spec := scanSpec(t)
	for _, op := range operations {
		var documented []int
		for _, s := range spec {
			if s.id == op.id {
				documented = s.statuses
			}
		}
		for _, status := range documented {
			if status == op.success {
				continue
			}
			t.Run(op.id+"/"+strconv.Itoa(status), func(t *testing.T) {
				f := newHTTPFixture(t)
				rec := f.triggerError(t, op, status)
				if rec.Code != status {
					t.Fatalf("%s: status %d, want %d: %s", op.id, rec.Code, status, rec.Body.String())
				}
				assertErrorShape(t, rec.Body.Bytes())
				if status == 429 || status == 503 {
					if rec.Header().Get("Retry-After") == "" {
						t.Fatalf("%s: missing Retry-After on %d", op.id, status)
					}
				}
			})
		}
	}
}
