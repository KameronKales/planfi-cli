package planning

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var bannedOverallDigestIdentRE = regexp.MustCompile(`(?i)^pre[a-z0-9_]*overalldigest$`)

func findBannedOverallDigestDecls(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read directory %q: %w", dir, err)
	}

	fset := token.NewFileSet()
	var violations []string
	recordViolation := func(filename string, ident *ast.Ident) {
		if ident == nil || !bannedOverallDigestIdentRE.MatchString(ident.Name) {
			return
		}
		pos := fset.Position(ident.Pos())
		violations = append(violations, fmt.Sprintf(
			"%s:%d: %s — register post-base domains in householdStateDomains (planning/household_state.go, #1040, docs/household-sync.md) instead of introducing legacy pre*OverallDigest helpers",
			filename, pos.Line, ident.Name,
		))
	}

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		file, err := parser.ParseFile(fset, fullPath, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", entry.Name(), err)
		}
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				recordViolation(entry.Name(), d.Name)
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, ident := range vs.Names {
						recordViolation(entry.Name(), ident)
					}
				}
			}
		}
	}

	slices.Sort(violations)
	return violations, nil
}

func TestNoSupersededOverallDigestHelpers(t *testing.T) {
	violations, err := findBannedOverallDigestDecls(".")
	if err != nil {
		t.Fatalf("findBannedOverallDigestDecls(\".\") failed: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("found banned superseded pre*OverallDigest declaration(s) in planning/:\n%s", strings.Join(violations, "\n"))
	}

	if len(householdStateDomains) == 0 {
		t.Fatalf("householdStateDomains must not be empty")
	}
	seen := make(map[string]struct{}, len(householdStateDomains))
	for i, spec := range householdStateDomains {
		if strings.TrimSpace(spec.name) == "" {
			t.Fatalf("householdStateDomains[%d] has empty domain name", i)
		}
		if _, dup := seen[spec.name]; dup {
			t.Fatalf("householdStateDomains contains duplicate domain name %q", spec.name)
		}
		seen[spec.name] = struct{}{}
		if spec.get == nil {
			t.Fatalf("householdStateDomains[%d] (%q) has nil getter", i, spec.name)
		}
	}

	writeGoFixture := func(t *testing.T, dir, name, src string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatalf("write fixture %s: %v", name, err)
		}
	}

	t.Run("negative_func_decl", func(t *testing.T) {
		dir := t.TempDir()
		writeGoFixture(t, dir, "bad_func.go", "package sample\n\nfunc preC11OverallDigest(s HouseholdState) string { return \"\" }\n")
		got, err := findBannedOverallDigestDecls(dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("got %d violations (%v), want 1", len(got), got)
		}
		if !strings.HasPrefix(got[0], "bad_func.go:3: preC11OverallDigest") {
			t.Fatalf("violation = %q, want prefix %q", got[0], "bad_func.go:3: preC11OverallDigest")
		}
		if !strings.Contains(got[0], "householdStateDomains") {
			t.Fatalf("violation = %q, want remediation mentioning householdStateDomains", got[0])
		}
	})

	t.Run("negative_var_decl", func(t *testing.T) {
		dir := t.TempDir()
		writeGoFixture(t, dir, "bad_var.go", "package sample\n\nvar preC12OverallDigest = func() string { return \"\" }\n")
		got, err := findBannedOverallDigestDecls(dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("got %d violations (%v), want 1", len(got), got)
		}
		if !strings.HasPrefix(got[0], "bad_var.go:3: preC12OverallDigest") {
			t.Fatalf("violation = %q, want prefix %q", got[0], "bad_var.go:3: preC12OverallDigest")
		}
		if !strings.Contains(got[0], "householdStateDomains") {
			t.Fatalf("violation = %q, want remediation mentioning householdStateDomains", got[0])
		}
	})

	t.Run("negative_case_insensitive_decls", func(t *testing.T) {
		dir := t.TempDir()
		writeGoFixture(t, dir, "bad_case.go", "package sample\n\nfunc PreC13OverallDigest() string { return \"\" }\nconst preLegacyOverallDigest = \"x\"\n")
		got, err := findBannedOverallDigestDecls(dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("got %d violations (%v), want 2", len(got), got)
		}
		if !strings.HasPrefix(got[0], "bad_case.go:3: PreC13OverallDigest") || !strings.HasPrefix(got[1], "bad_case.go:4: preLegacyOverallDigest") {
			t.Fatalf("unexpected violations: %v", got)
		}
	})

	t.Run("false_positive_comments_and_strings", func(t *testing.T) {
		dir := t.TempDir()
		src := "package sample\n\n// Replaces legacy preC5OverallDigest..preA1OverallDigest ladder.\nconst note = \"preC11OverallDigest\"\n"
		writeGoFixture(t, dir, "comments.go", src)
		got, err := findBannedOverallDigestDecls(dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected zero violations for comments/strings, got: %v", got)
		}
	})

	t.Run("false_positive_clean_helper", func(t *testing.T) {
		dir := t.TempDir()
		writeGoFixture(t, dir, "clean.go", "package sample\n\nfunc computeHouseholdOverallDigest() string { return \"\" }\n")
		got, err := findBannedOverallDigestDecls(dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected zero violations for clean helper, got: %v", got)
		}
	})
}
