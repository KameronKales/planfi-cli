package factorycontrol

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// LearningEntry represents one active rule parsed from docs/factory-learnings.md.
type LearningEntry struct {
	Date    string `json:"date"`
	Area    string `json:"area"`
	Trigger string `json:"trigger"`
	Rule    string `json:"rule"`
	Status  string `json:"status"`
}

// RepoOpEntry maps a registered CLI operation to its exact domain, Go request/result
// types, household access mode, schema registration file, and handler dispatcher file.
type RepoOpEntry struct {
	Name            string `json:"name"`
	Domain          string `json:"domain"`
	RequestType     string `json:"request_type,omitempty"`
	ResultType      string `json:"result_type,omitempty"`
	HouseholdAccess string `json:"household_access,omitempty"`
	SchemaFile      string `json:"schema_file,omitempty"`
	HandlerFile     string `json:"handler_file,omitempty"`
}

// RepoMap is a deterministic, compiler-derived index of PlanFi's operations,
// storage migrations, conformance groups, docs, and active domain-scoped learnings.
// Generated on the fly at HEAD so it is never stale and never causes git conflicts.
type RepoMap struct {
	GeneratedAt       string          `json:"generated_at"`
	DomainFilter      string          `json:"domain_filter,omitempty"`
	AreaFilter        string          `json:"area_filter,omitempty"`
	OperationCount    int             `json:"operation_count"`
	Operations        []RepoOpEntry   `json:"operations"`
	StorageMigrations []string        `json:"storage_migrations"`
	ConformanceGroups []string        `json:"conformance_groups"`
	Docs              []string        `json:"docs"`
	ActiveLearnings   []LearningEntry `json:"active_learnings"`
}

// RepoMapOptions filters the generated RepoMap for focused worker context.
type RepoMapOptions struct {
	Domain string
	Area   string
	Now    time.Time
}

// BuildRepoMap deterministically derives a RepoMap from the repository at root
// using Go's AST parser and filesystem metadata (zero LLM calls).
func BuildRepoMap(root string, opts RepoMapOptions) (RepoMap, error) {
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	domainFilter := strings.ToLower(strings.TrimSpace(opts.Domain))
	areaFilter := strings.ToLower(strings.TrimSpace(opts.Area))

	handlers, err := scanOpHandlers(filepath.Join(root, "cli"))
	if err != nil {
		return RepoMap{}, err
	}
	ops, err := scanOpDefinitions(filepath.Join(root, "cli"), handlers, domainFilter)
	if err != nil {
		return RepoMap{}, err
	}
	migrations := globRelative(root, filepath.Join("internal", "storage", "*.sql"))
	conformance := globRelative(root, filepath.Join("examples", "financial-cases", "groups", "*.json"))
	docs := globRelative(root, filepath.Join("docs", "*.md"))
	learnings, err := ParseActiveLearnings(filepath.Join(root, "docs", "factory-learnings.md"), areaFilter)
	if err != nil && !os.IsNotExist(err) {
		return RepoMap{}, err
	}

	return RepoMap{
		GeneratedAt:       now.UTC().Format(time.RFC3339),
		DomainFilter:      domainFilter,
		AreaFilter:        areaFilter,
		OperationCount:    len(ops),
		Operations:        ops,
		StorageMigrations: migrations,
		ConformanceGroups: conformance,
		Docs:              docs,
		ActiveLearnings:   learnings,
	}, nil
}

// FormatRepoMapMarkdown renders a compact Markdown view of RepoMap suitable for
// direct injection into worker prompts.
func FormatRepoMapMarkdown(m RepoMap) string {
	var b strings.Builder
	b.WriteString("# PlanFi Deterministic Repo & Contract Map\n\n")
	fmt.Fprintf(&b, "- Operations indexed: **%d**\n", m.OperationCount)
	fmt.Fprintf(&b, "- Storage migrations: **%d** (latest: `%s`)\n", len(m.StorageMigrations), lastOrNone(m.StorageMigrations))
	fmt.Fprintf(&b, "- Conformance groups: **%d**\n", len(m.ConformanceGroups))
	if len(m.ActiveLearnings) > 0 {
		b.WriteString("\n## Active Factory Learnings (Domain-Scoped Invariants)\n\n")
		for _, l := range m.ActiveLearnings {
			fmt.Fprintf(&b, "- **[%s]** %s -> %s\n", l.Area, l.Trigger, l.Rule)
		}
	}
	if len(m.Operations) > 0 {
		b.WriteString("\n## Registered Operations\n\n")
		b.WriteString("| Domain | Operation | Request | Result | Handler |\n")
		b.WriteString("| --- | --- | --- | --- | --- |\n")
		for _, op := range m.Operations {
			fmt.Fprintf(&b, "| %s | `%s` | `%s` | `%s` | `%s` |\n", op.Domain, op.Name, op.RequestType, op.ResultType, op.HandlerFile)
		}
	}
	return b.String()
}

func lastOrNone(xs []string) string {
	if len(xs) == 0 {
		return "none"
	}
	return xs[len(xs)-1]
}

// ParseActiveLearnings extracts active (non-promoted) rows from docs/factory-learnings.md,
// optionally filtered by area (e.g. "cli", "planning", "storage", "invest", "ci", "packaging").
func ParseActiveLearnings(path, areaFilter string) ([]LearningEntry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	areaFilter = strings.ToLower(strings.TrimSpace(areaFilter))
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	inTable := false
	out := []LearningEntry{}
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") {
			inTable = false
			continue
		}
		cells := splitMarkdownRow(line)
		if len(cells) != 5 {
			continue
		}
		if strings.EqualFold(cells[0], "Date") && strings.EqualFold(cells[1], "Area") {
			inTable = true
			continue
		}
		if inTable && strings.HasPrefix(cells[0], "---") {
			continue
		}
		if !inTable {
			continue
		}
		if cells[4] != "active" {
			continue
		}
		if areaFilter != "" && !strings.EqualFold(cells[1], areaFilter) {
			continue
		}
		out = append(out, LearningEntry{
			Date:    cells[0],
			Area:    cells[1],
			Trigger: cells[2],
			Rule:    cells[3],
			Status:  cells[4],
		})
	}
	return out, nil
}

func globRelative(root, pattern string) []string {
	matches, err := filepath.Glob(filepath.Join(root, pattern))
	if err != nil || len(matches) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if rel, err := filepath.Rel(root, m); err == nil {
			out = append(out, filepath.ToSlash(rel))
		}
	}
	sort.Strings(out)
	return out
}

func scanOpHandlers(cliDir string) (map[string]string, error) {
	matches, err := filepath.Glob(filepath.Join(cliDir, "ops*.go"))
	if err != nil {
		return nil, err
	}
	handlers := map[string]string{}
	sort.Strings(matches)
	fset := token.NewFileSet()
	for _, file := range matches {
		base := filepath.Base(file)
		if strings.HasSuffix(base, "_test.go") || strings.HasSuffix(base, "_schema.go") ||
			base == "ops.go" || base == "ops_typescript.go" || base == "ops_python.go" {
			continue
		}
		parsed, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", file, err)
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name == nil || !strings.HasPrefix(fn.Name.Name, "dispatch") || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				cc, ok := n.(*ast.CaseClause)
				if !ok {
					return true
				}
				for _, expr := range cc.List {
					if name, ok := unquoteBasicLit(expr); ok && name != "" {
						if _, exists := handlers[name]; !exists {
							handlers[name] = "cli/" + base
						}
					}
				}
				return true
			})
		}
	}
	return handlers, nil
}

func scanOpDefinitions(cliDir string, handlers map[string]string, domainFilter string) ([]RepoOpEntry, error) {
	matches, err := filepath.Glob(filepath.Join(cliDir, "ops*.go"))
	if err != nil {
		return nil, err
	}
	sort.Strings(matches)
	fset := token.NewFileSet()
	seen := map[string]bool{}
	ops := make([]RepoOpEntry, 0, 128)

	for _, file := range matches {
		base := filepath.Base(file)
		if strings.HasSuffix(base, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", file, err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			// Match operation[Req, Res]("domain", "name", "desc", "access")
			var reqType, resType string
			switch fn := call.Fun.(type) {
			case *ast.IndexListExpr:
				ident, ok := fn.X.(*ast.Ident)
				if !ok || ident.Name != "operation" || len(fn.Indices) != 2 {
					return true
				}
				reqType = formatTypeExpr(fn.Indices[0])
				resType = formatTypeExpr(fn.Indices[1])
			default:
				return true
			}
			if len(call.Args) < 4 {
				return true
			}
			domain, ok1 := unquoteBasicLit(call.Args[0])
			name, ok2 := unquoteBasicLit(call.Args[1])
			access, _ := unquoteBasicLit(call.Args[3])
			if !ok1 || !ok2 || name == "" || seen[name] {
				return true
			}
			if domainFilter != "" && !strings.EqualFold(domain, domainFilter) {
				return true
			}
			seen[name] = true
			ops = append(ops, RepoOpEntry{
				Name:            name,
				Domain:          domain,
				RequestType:     reqType,
				ResultType:      resType,
				HouseholdAccess: access,
				SchemaFile:      "cli/" + base,
				HandlerFile:     handlers[name],
			})
			return true
		})
	}
	sort.Slice(ops, func(i, j int) bool {
		if ops[i].Domain != ops[j].Domain {
			return ops[i].Domain < ops[j].Domain
		}
		return ops[i].Name < ops[j].Name
	})
	return ops, nil
}

func unquoteBasicLit(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return s, true
}

func formatTypeExpr(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.SelectorExpr:
		return formatTypeExpr(t.X) + "." + t.Sel.Name
	case *ast.ArrayType:
		return "[]" + formatTypeExpr(t.Elt)
	case *ast.StarExpr:
		return "*" + formatTypeExpr(t.X)
	case *ast.StructType:
		return "struct{}"
	case *ast.MapType:
		return "map[" + formatTypeExpr(t.Key) + "]" + formatTypeExpr(t.Value)
	default:
		return ""
	}
}
