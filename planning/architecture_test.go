package planning

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var bannedOverallDigestIdentRe = regexp.MustCompile(`(?i)^pre[a-z0-9_]*overalldigest$`)

// findBannedOverallDigestDecls uses go/parser + go/ast to detect any Go
// function, var, or const declaration matching the superseded
// pre*OverallDigest pattern without triggering on comments or string literals.
func findBannedOverallDigestDecls(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read directory %q: %w", dir, err)
	}

	fset := token.NewFileSet()
	var violations []string
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") {
			continue
		}
		fullPath := filepath.Join(dir, ent.Name())
		file, err := parser.ParseFile(fset, fullPath, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", ent.Name(), err)
		}
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Name != nil && bannedOverallDigestIdentRe.MatchString(d.Name.Name) {
					pos := fset.Position(d.Name.Pos())
					violations = append(violations, fmt.Sprintf("%s:%d: %s (register domains in householdStateDomains in planning/household_state.go instead; see #1040 and docs/household-sync.md)", ent.Name(), pos.Line, d.Name.Name))
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, name := range vs.Names {
						if name != nil && bannedOverallDigestIdentRe.MatchString(name.Name) {
							pos := fset.Position(name.Pos())
							violations = append(violations, fmt.Sprintf("%s:%d: %s (register domains in householdStateDomains in planning/household_state.go instead; see #1040 and docs/household-sync.md)", ent.Name(), pos.Line, name.Name))
						}
					}
				}
			}
		}
	}
	sort.Strings(violations)
	return violations, nil
}

func TestNoSupersededOverallDigestHelpers(t *testing.T) {
	violations, err := findBannedOverallDigestDecls(".")
	if err != nil {
		t.Fatalf("scan planning/: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("superseded pre*OverallDigest declarations found in planning/:\n%s", strings.Join(violations, "\n"))
	}

	if len(householdStateDomains) == 0 {
		t.Fatalf("householdStateDomains must not be empty")
	}
	seen := make(map[string]bool, len(householdStateDomains))
	for i, d := range householdStateDomains {
		if strings.TrimSpace(d.name) == "" {
			t.Fatalf("householdStateDomains[%d] has empty name", i)
		}
		if seen[d.name] {
			t.Fatalf("householdStateDomains has duplicate domain name %q", d.name)
		}
		seen[d.name] = true
		if d.get == nil {
			t.Fatalf("householdStateDomains[%d] (%q) has nil getter", i, d.name)
		}
	}

	t.Run("negative_func_decl", func(t *testing.T) {
		dir := t.TempDir()
		src := "package planning\n\nfunc preC11OverallDigest(s HouseholdState) string { return \"\" }\n"
		if err := os.WriteFile(filepath.Join(dir, "bad_func.go"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := findBannedOverallDigestDecls(dir)
		if err != nil {
			t.Fatalf("scan fixture: %v", err)
		}
		if len(got) != 1 || !strings.Contains(got[0], "bad_func.go:3: preC11OverallDigest") {
			t.Fatalf("expected violation for preC11OverallDigest, got %v", got)
		}
	})

	t.Run("negative_var_decl", func(t *testing.T) {
		dir := t.TempDir()
		src := "package planning\n\nvar preC12OverallDigest = func() string { return \"\" }\n"
		if err := os.WriteFile(filepath.Join(dir, "bad_var.go"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := findBannedOverallDigestDecls(dir)
		if err != nil {
			t.Fatalf("scan fixture: %v", err)
		}
		if len(got) != 1 || !strings.Contains(got[0], "bad_var.go:3: preC12OverallDigest") {
			t.Fatalf("expected violation for preC12OverallDigest, got %v", got)
		}
	})

	t.Run("false_positive_control_comments_and_strings", func(t *testing.T) {
		dir := t.TempDir()
		src := "package planning\n\n// Replaces legacy preC5OverallDigest..preA1OverallDigest ladder.\nvar note = \"preC11OverallDigest\"\n"
		if err := os.WriteFile(filepath.Join(dir, "prose.go"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := findBannedOverallDigestDecls(dir)
		if err != nil {
			t.Fatalf("scan fixture: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected zero violations on comment/string-only file, got %v", got)
		}
	})

	t.Run("false_positive_control_canonical_helper", func(t *testing.T) {
		dir := t.TempDir()
		src := "package planning\n\nfunc computeHouseholdOverallDigest() string { return \"\" }\n"
		if err := os.WriteFile(filepath.Join(dir, "good.go"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := findBannedOverallDigestDecls(dir)
		if err != nil {
			t.Fatalf("scan fixture: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected zero violations on canonical helper, got %v", got)
		}
	})
}
