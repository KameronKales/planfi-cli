package factorycontrol

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var cohesionIDCandidateRe = regexp.MustCompile(`COH-[1-9][0-9]*`)

func isCohesionTokenBoundary(s string, idx int) bool {
	if idx < 0 || idx >= len(s) {
		return true
	}
	b := s[idx]
	return !((b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-')
}

// CollectStructuralDuplicateScan runs a strictly read-only, count-only Go AST
// structural duplicate-primitive scanner over configurable repository paths
// (defaulting to PlanFi's layout) with zero imports of cli/ or planning/
// (ADR-0003).
//
// planning/architecture_test.go remains the authoritative binary CI pass/fail
// gate; CollectStructuralDuplicateScan produces portable, longitudinal
// factory-structural-duplicate-scan/v1 telemetry counts without fuzzy-name
// false positives on legitimately distinct financial operations.
func CollectStructuralDuplicateScan(repoRoot string, opts StructuralDuplicateScanOptions) (StructuralDuplicateScan, error) {
	root, err := validateExistingDir(repoRoot, "repoRoot")
	if err != nil {
		return StructuralDuplicateScan{}, err
	}

	explicitOpsDir := strings.TrimSpace(opts.OpsDir) != ""
	opsDirRaw := strings.TrimSpace(opts.OpsDir)
	if opsDirRaw == "" {
		opsDirRaw = defaultOpsDir
	}
	opsDir, err := normalizeRepoRelDir(opsDirRaw)
	if err != nil {
		return StructuralDuplicateScan{}, fmt.Errorf("invalid ops_dir %q: %w", opts.OpsDir, err)
	}

	opsPattern := strings.TrimSpace(opts.OpsFilePattern)
	if opsPattern == "" {
		opsPattern = defaultOpsFilePattern
	}
	if _, err := path.Match(opsPattern, "ops.go"); err != nil {
		return StructuralDuplicateScan{}, fmt.Errorf("invalid ops_file_pattern %q: %w", opsPattern, err)
	}

	explicitPlanningDir := strings.TrimSpace(opts.PlanningDir) != ""
	planningDirRaw := strings.TrimSpace(opts.PlanningDir)
	if planningDirRaw == "" {
		planningDirRaw = defaultPlanningDir
	}
	planningDir, err := normalizeRepoRelDir(planningDirRaw)
	if err != nil {
		return StructuralDuplicateScan{}, fmt.Errorf("invalid planning_dir %q: %w", opts.PlanningDir, err)
	}

	bannedPattern := strings.TrimSpace(opts.BannedDeclPattern)
	if bannedPattern == "" {
		bannedPattern = defaultBannedDeclPattern
	}
	bannedRe, err := regexp.Compile(bannedPattern)
	if err != nil {
		return StructuralDuplicateScan{}, fmt.Errorf("invalid banned_decl_pattern %q: %w", bannedPattern, err)
	}

	deprecatedAliases, duplicateOps, err := scanOpsDirDuplicates(root, opsDir, opsPattern, explicitOpsDir)
	if err != nil {
		return StructuralDuplicateScan{}, err
	}

	bannedDecls, err := scanPlanningDirBannedDecls(root, planningDir, bannedRe, explicitPlanningDir)
	if err != nil {
		return StructuralDuplicateScan{}, err
	}

	cohesionIDs, err := scanTrackedCohesionRemediations(root)
	if err != nil {
		return StructuralDuplicateScan{}, err
	}

	return StructuralDuplicateScan{
		Schema:                           FactoryStructuralDuplicateScanSchemaV1,
		DeprecatedOpAliasesCount:         len(deprecatedAliases),
		BannedPatternDeclarationsCount:   len(bannedDecls),
		DuplicateOpNamesCount:            len(duplicateOps),
		TrackedCohesionRemediationsCount: len(cohesionIDs),
		DeprecatedOpAliases:              deprecatedAliases,
		DuplicateOpNames:                 duplicateOps,
		BannedPatternDeclarations:        bannedDecls,
		CohesionIDs:                      cohesionIDs,
	}, nil
}

func scanOpsDirDuplicates(repoRoot, opsDir, opsFilePattern string, requireExists bool) (deprecatedAliases, duplicateOps []string, err error) {
	absDir := repoRoot
	if opsDir != "" {
		absDir = filepath.Join(repoRoot, filepath.FromSlash(opsDir))
	}
	entries, err := os.ReadDir(absDir)
	if err != nil {
		if os.IsNotExist(err) && !requireExists {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("read ops_dir %q: %w", opsDir, err)
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	opCounts := make(map[string]int)
	deprecatedSet := make(map[string]bool)

	for _, ent := range entries {
		if ent.IsDir() || !matchesOpsFileName(ent.Name(), opsFilePattern) {
			continue
		}
		fullPath := filepath.Join(absDir, ent.Name())
		src, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, nil, fmt.Errorf("read %s: %w", ent.Name(), err)
		}
		relSlash := ent.Name()
		if opsDir != "" {
			relSlash = path.Join(opsDir, ent.Name())
		}
		ops, err := parseOpsFromGoSource(relSlash, src)
		if err != nil {
			return nil, nil, fmt.Errorf("parse %s: %w", relSlash, err)
		}
		for _, op := range ops {
			opCounts[op.Name]++
			if op.Deprecated {
				deprecatedSet[op.Name] = true
			}
		}
	}

	for name := range deprecatedSet {
		deprecatedAliases = append(deprecatedAliases, name)
	}
	sort.Strings(deprecatedAliases)

	for name, count := range opCounts {
		if count > 1 {
			duplicateOps = append(duplicateOps, name)
		}
	}
	sort.Strings(duplicateOps)

	return deprecatedAliases, duplicateOps, nil
}

func scanPlanningDirBannedDecls(repoRoot, planningDir string, bannedRe *regexp.Regexp, requireExists bool) ([]string, error) {
	absDir := repoRoot
	if planningDir != "" {
		absDir = filepath.Join(repoRoot, filepath.FromSlash(planningDir))
	}
	entries, err := os.ReadDir(absDir)
	if err != nil {
		if os.IsNotExist(err) && !requireExists {
			return nil, nil
		}
		return nil, fmt.Errorf("read planning_dir %q: %w", planningDir, err)
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	fset := token.NewFileSet()
	var findings []string

	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") {
			continue
		}
		fullPath := filepath.Join(absDir, ent.Name())
		src, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", ent.Name(), err)
		}
		relSlash := ent.Name()
		if planningDir != "" {
			relSlash = path.Join(planningDir, ent.Name())
		}
		file, err := parser.ParseFile(fset, relSlash, normalizeLFBytes(src), parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", relSlash, err)
		}
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Name != nil && bannedRe.MatchString(d.Name.Name) {
					findings = append(findings, relSlash+":"+d.Name.Name)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.ValueSpec:
						for _, name := range s.Names {
							if name != nil && bannedRe.MatchString(name.Name) {
								findings = append(findings, relSlash+":"+name.Name)
							}
						}
					case *ast.TypeSpec:
						if s.Name != nil && bannedRe.MatchString(s.Name.Name) {
							findings = append(findings, relSlash+":"+s.Name.Name)
						}
					}
				}
			}
		}
	}

	sort.Strings(findings)
	return findings, nil
}

func scanTrackedCohesionRemediations(repoRoot string) ([]string, error) {
	guidePath := filepath.Join(repoRoot, "docs", "architecture-cohesion.md")
	raw, err := os.ReadFile(guidePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read architecture-cohesion guide: %w", err)
	}
	text := string(normalizeLFBytes(raw))
	indices := cohesionIDCandidateRe.FindAllStringIndex(text, -1)
	seen := make(map[string]bool)
	var ids []string
	for _, loc := range indices {
		start, end := loc[0], loc[1]
		if !isCohesionTokenBoundary(text, start-1) || !isCohesionTokenBoundary(text, end) {
			continue
		}
		id := text[start:end]
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		ni, erri := strconv.Atoi(strings.TrimPrefix(ids[i], "COH-"))
		nj, errj := strconv.Atoi(strings.TrimPrefix(ids[j], "COH-"))
		if erri == nil && errj == nil && ni != nj {
			return ni < nj
		}
		return ids[i] < ids[j]
	})
	return ids, nil
}

// parseOpsFromGoSource extracts canonical, file-path-independent
// OpContractSignature entries from Go source using go/parser + go/ast.
// Both operation[Req, Res](domain, name, desc, access) and
// deprecatedOperation[Req, Res](domain, name, canonical, desc, access) are
// captured, while descriptions, comments, and formatting are intentionally
// excluded from OpContractSignature.
func parseOpsFromGoSource(filename string, src []byte) ([]OpContractSignature, error) {
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, filename, normalizeLFBytes(src), parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}

	var ops []OpContractSignature
	ast.Inspect(parsed, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		idxList, ok := call.Fun.(*ast.IndexListExpr)
		if !ok || len(idxList.Indices) != 2 {
			return true
		}

		var calleeName string
		switch x := idxList.X.(type) {
		case *ast.Ident:
			calleeName = x.Name
		case *ast.SelectorExpr:
			calleeName = x.Sel.Name
		default:
			return true
		}

		reqType := strings.TrimSpace(types.ExprString(idxList.Indices[0]))
		resType := strings.TrimSpace(types.ExprString(idxList.Indices[1]))

		switch calleeName {
		case "operation":
			if len(call.Args) < 4 {
				return true
			}
			domain, ok1 := unquoteBasicLit(call.Args[0])
			name, ok2 := unquoteBasicLit(call.Args[1])
			access, ok4 := unquoteBasicLit(call.Args[3])
			if !ok1 || !ok2 || !ok4 || strings.TrimSpace(name) == "" {
				return true
			}
			ops = append(ops, OpContractSignature{
				Name:        name,
				Domain:      domain,
				RequestType: reqType,
				ResultType:  resType,
				Access:      access,
				Deprecated:  false,
			})
		case "deprecatedOperation":
			if len(call.Args) < 5 {
				return true
			}
			domain, ok1 := unquoteBasicLit(call.Args[0])
			name, ok2 := unquoteBasicLit(call.Args[1])
			replacement, ok3 := unquoteBasicLit(call.Args[2])
			access, ok5 := unquoteBasicLit(call.Args[4])
			if !ok1 || !ok2 || !ok3 || !ok5 || strings.TrimSpace(name) == "" {
				return true
			}
			ops = append(ops, OpContractSignature{
				Name:        name,
				Domain:      domain,
				RequestType: reqType,
				ResultType:  resType,
				Access:      access,
				Deprecated:  true,
				Replacement: replacement,
			})
		}
		return true
	})

	return ops, nil
}
