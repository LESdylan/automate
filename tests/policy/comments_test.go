package policy_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoSourcesCarryNoComments(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "go.mod")); statErr != nil {
		t.Fatalf("module root not found: %v", statErr)
	}
	fset := token.NewFileSet()
	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, entryErr error) error {
		if entryErr != nil {
			return entryErr
		}
		if entry.IsDir() {
			if shouldSkipCommentDir(path, root, entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".go") {
			return nil
		}
		return checkGoFileComments(t, fset, path)
	})
	if walkErr != nil {
		t.Fatal(walkErr)
	}
}

func shouldSkipCommentDir(path, root, name string) bool {
	return path != root && (strings.HasPrefix(name, ".") || name == "testdata" || name == "vendor")
}

func checkGoFileComments(t *testing.T, fset *token.FileSet, path string) error {
	t.Helper()
	file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
	if err != nil {
		return err
	}
	for _, group := range file.Comments {
		for _, comment := range group.List {
			if !strings.HasPrefix(comment.Text, "//go:") {
				t.Errorf("%s: comment found", fset.Position(comment.Pos()))
			}
		}
	}
	return nil
}
