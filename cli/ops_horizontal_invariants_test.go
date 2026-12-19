package cli

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestAllRegisteredOpsVisibleInFormatOpsUsage(t *testing.T) {
	usage := formatOpsUsage()
	for _, op := range operationDefinitions {
		if !strings.Contains(usage, "  "+op.Name+" ") && !strings.Contains(usage, "  "+op.Name+"\n") {
			t.Errorf("registered operation %q (domain %q) is missing from formatOpsUsage()", op.Name, op.Domain)
		}
	}
}

func TestNoDuplicateRegisteredOpNames(t *testing.T) {
	seen := make(map[string]string, len(operationDefinitions))
	for _, op := range operationDefinitions {
		if prevDomain, exists := seen[op.Name]; exists {
			t.Errorf("duplicate registered operation name %q (domains %q and %q)", op.Name, prevDomain, op.Domain)
		}
		seen[op.Name] = op.Domain
	}
}

func TestAllRegisteredOpsValidHouseholdAccess(t *testing.T) {
	for _, op := range operationDefinitions {
		if !slices.Contains(operationAccessModes, op.HouseholdAccess) {
			t.Errorf("registered operation %q (domain %q) has invalid householdAccess %q; allowed: %v", op.Name, op.Domain, op.HouseholdAccess, operationAccessModes)
		}
	}
}

func TestFormatOpsUsageDomainCoverage(t *testing.T) {
	usage := formatOpsUsage()
	lines := strings.Split(usage, "\n")

	orderIndex := make(map[string]int, len(opsUsageDomainOrder))
	for i, domain := range opsUsageDomainOrder {
		if prev, dup := orderIndex[domain]; dup {
			t.Fatalf("duplicate domain %q in opsUsageDomainOrder (indices %d and %d)", domain, prev, i)
		}
		orderIndex[domain] = i
	}

	for _, domain := range operationDomains {
		if _, ok := orderIndex[domain]; !ok {
			t.Errorf("domain %q in operationDomains is missing from opsUsageDomainOrder", domain)
		}
	}

	domainLine := make(map[string]int, len(operationDomains))
	for idx, line := range lines {
		if slices.Contains(operationDomains, line) {
			if _, exists := domainLine[line]; exists {
				t.Errorf("domain header %q appears more than once in formatOpsUsage()", line)
			}
			domainLine[line] = idx
		}
	}

	prevLine := -1
	for _, domain := range opsUsageDomainOrder {
		lineIdx, ok := domainLine[domain]
		if !ok {
			t.Errorf("domain %q in opsUsageDomainOrder is missing as a header in formatOpsUsage()", domain)
			continue
		}
		if lineIdx <= prevLine {
			t.Errorf("domain %q appeared at line %d, out of canonical opsUsageDomainOrder (previous line %d)", domain, lineIdx, prevLine)
		}
		prevLine = lineIdx
	}
}

func TestFormatOpsUsageGroupedAndSortedByDomain(t *testing.T) {
	usage := formatOpsUsage()
	domainSet := make(map[string]bool, len(operationDomains))
	for _, d := range operationDomains {
		domainSet[d] = true
	}

	opsByDomain := make(map[string][]string)
	currentDomain := ""
	for _, line := range strings.Split(usage, "\n") {
		if domainSet[line] {
			currentDomain = line
			continue
		}
		if line == "" {
			currentDomain = ""
			continue
		}
		if currentDomain == "" {
			continue
		}
		// Operation lines start with exactly two leading spaces followed by the operation name.
		// Indented footnote continuation lines start with four or more spaces.
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") {
			fields := strings.Fields(line)
			if len(fields) > 0 {
				opsByDomain[currentDomain] = append(opsByDomain[currentDomain], fields[0])
			}
		}
	}

	// Verify alphabetical sorting within each domain section.
	for domain, names := range opsByDomain {
		if !slices.IsSorted(names) {
			t.Errorf("operations in domain %q are not sorted alphabetically: %v", domain, names)
		}
	}

	// Verify every registered operation appears under its own domain header.
	opDomainFound := make(map[string]string, len(operationDefinitions))
	for domain, names := range opsByDomain {
		for _, name := range names {
			if prev, dup := opDomainFound[name]; dup {
				t.Errorf("operation %q appeared under multiple domains (%q and %q) in formatOpsUsage()", name, prev, domain)
			}
			opDomainFound[name] = domain
		}
	}
	for _, op := range operationDefinitions {
		gotDomain, ok := opDomainFound[op.Name]
		if !ok {
			t.Errorf("registered operation %q (domain %q) not found under any domain header in formatOpsUsage()", op.Name, op.Domain)
			continue
		}
		if gotDomain != op.Domain {
			t.Errorf("registered operation %q appeared under domain %q, want %q", op.Name, gotDomain, op.Domain)
		}
	}
}

func TestFormatOpsUsageFootnotesValidAndRendered(t *testing.T) {
	registered := make(map[string]bool, len(operationDefinitions))
	for _, op := range operationDefinitions {
		registered[op.Name] = true
	}

	for opName, notes := range opsUsageFootnotes {
		if !registered[opName] {
			t.Errorf("opsUsageFootnotes key %q does not exist in operationDefinitions", opName)
		}
		if len(notes) == 0 {
			t.Errorf("opsUsageFootnotes key %q has no footnote lines", opName)
		}
	}

	requiredFootnoteOps := []string{
		"forecast",
		"saved-forecast-receipt",
		"use-budget-cash",
		"project-cash-calendar",
		"preview-bank-statement",
	}
	for _, opName := range requiredFootnoteOps {
		if len(opsUsageFootnotes[opName]) == 0 {
			t.Errorf("expected custom footnotes for %q in opsUsageFootnotes", opName)
		}
	}

	usage := formatOpsUsage()
	lines := strings.Split(usage, "\n")
	for opName, notes := range opsUsageFootnotes {
		prefix := "  " + opName + " "
		opIdx := -1
		for i, line := range lines {
			if strings.HasPrefix(line, prefix) {
				opIdx = i
				break
			}
		}
		if opIdx < 0 {
			t.Errorf("operation %q with footnotes not found in formatOpsUsage()", opName)
			continue
		}
		for j, note := range notes {
			idx := opIdx + 1 + j
			if idx >= len(lines) || strings.TrimSpace(lines[idx]) != note {
				got := "<EOF>"
				if idx < len(lines) {
					got = lines[idx]
				}
				t.Errorf("footnote %d for %q: got line %q, want %q", j, opName, got, note)
			}
		}
	}
}

func TestFormatOpsUsageNoAdditionalFallback(t *testing.T) {
	usage := formatOpsUsage()
	if strings.Contains(usage, "Additional registered operations") {
		t.Errorf("formatOpsUsage() must not contain the legacy 'Additional registered operations' fallback section")
	}
	if !strings.HasPrefix(usage, opsUsageHeader) {
		t.Errorf("formatOpsUsage() does not start with opsUsageHeader")
	}
	if !strings.HasSuffix(usage, opsUsageFooter) {
		t.Errorf("formatOpsUsage() does not end with opsUsageFooter")
	}
}

func TestDeprecatedReadOpAliasesInvariants(t *testing.T) {
	expectedAliases := map[string]struct {
		canonical string
		domain    string
	}{
		"budget-records":        {canonical: "list-budget-records", domain: "budget"},
		"merchant-rules":        {canonical: "list-merchant-rules", domain: "bank"},
		"bank-reconciliations":  {canonical: "list-bank-reconciliations", domain: "bank"},
		"bank-transfers":        {canonical: "list-bank-transfers", domain: "bank"},
		"investment-valuations": {canonical: "list-investment-valuations", domain: "brokerage"},
		"loan-register":         {canonical: "get-loan-register", domain: "loans"},
		"reimbursement-claims":  {canonical: "list-reimbursement-claims", domain: "loans"},
	}

	byName := make(map[string]operationDefinition, len(operationDefinitions))
	for _, op := range operationDefinitions {
		byName[op.Name] = op
	}

	usageLines := strings.Split(formatOpsUsage(), "\n")
	findUsageLine := func(name string) string {
		prefix := "  " + name + " "
		for _, line := range usageLines {
			if strings.HasPrefix(line, prefix) {
				return line
			}
		}
		return ""
	}

	foundAliases := make(map[string]string)
	for _, op := range operationDefinitions {
		raw, err := json.Marshal(op.operationInfo)
		if err != nil {
			t.Fatalf("marshal operationInfo for %q: %v", op.Name, err)
		}
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("unmarshal operationInfo for %q: %v", op.Name, err)
		}

		if op.DeprecatedFor == "" {
			if _, hasKey := obj["deprecatedFor"]; hasKey {
				t.Errorf("canonical operation %q must omit deprecatedFor in JSON, got %s", op.Name, raw)
			}
			line := findUsageLine(op.Name)
			if strings.Contains(line, "(deprecated; use ") {
				t.Errorf("canonical operation %q should not carry deprecated notice in formatOpsUsage(): %q", op.Name, line)
			}
			continue
		}

		foundAliases[op.Name] = op.DeprecatedFor
		if got, _ := obj["deprecatedFor"].(string); got != op.DeprecatedFor {
			t.Errorf("deprecated operation %q JSON deprecatedFor = %q, want %q", op.Name, got, op.DeprecatedFor)
		}

		target, exists := byName[op.DeprecatedFor]
		if !exists {
			t.Errorf("deprecated operation %q targets unknown canonical operation %q", op.Name, op.DeprecatedFor)
			continue
		}
		if target.DeprecatedFor != "" {
			t.Errorf("deprecated operation %q targets %q which is itself deprecated for %q", op.Name, target.Name, target.DeprecatedFor)
		}
		if op.Domain != target.Domain {
			t.Errorf("alias %q domain %q != canonical %q domain %q", op.Name, op.Domain, target.Name, target.Domain)
		}
		if op.HouseholdAccess != target.HouseholdAccess {
			t.Errorf("alias %q householdAccess %q != canonical %q householdAccess %q", op.Name, op.HouseholdAccess, target.Name, target.HouseholdAccess)
		}
		if op.input != target.input {
			t.Errorf("alias %q input type %v != canonical %q input type %v", op.Name, op.input, target.Name, target.input)
		}
		if op.output != target.output {
			t.Errorf("alias %q output type %v != canonical %q output type %v", op.Name, op.output, target.Name, target.output)
		}

		aliasContract, err := describeOperation(op.Name, false)
		if err != nil {
			t.Fatalf("describeOperation(%q): %v", op.Name, err)
		}
		canonicalContract, err := describeOperation(target.Name, false)
		if err != nil {
			t.Fatalf("describeOperation(%q): %v", target.Name, err)
		}
		if !reflect.DeepEqual(aliasContract.Request, canonicalContract.Request) {
			t.Errorf("alias %q requestSchema differs from canonical %q", op.Name, target.Name)
		}
		if !reflect.DeepEqual(aliasContract.Result, canonicalContract.Result) {
			t.Errorf("alias %q resultSchema differs from canonical %q", op.Name, target.Name)
		}

		for _, name := range []string{op.Name, target.Name} {
			resDoc, err := resultDocument(name)
			if err != nil {
				t.Fatalf("resultDocument(%q): %v", name, err)
			}
			wantID := "urn:planfi:schema:" + name + ":result"
			if gotID, _ := resDoc["$id"].(string); gotID != wantID {
				t.Errorf("resultDocument(%q) $id = %q, want %q", name, gotID, wantID)
			}
		}

		aliasSample, err := exampleRequest(op.Name)
		if err != nil {
			t.Fatalf("exampleRequest(%q): %v", op.Name, err)
		}
		canonicalSample, err := exampleRequest(target.Name)
		if err != nil {
			t.Fatalf("exampleRequest(%q): %v", target.Name, err)
		}
		if !bytes.Equal(aliasSample, canonicalSample) {
			t.Errorf("exampleRequest(%q) = %s != exampleRequest(%q) = %s", op.Name, aliasSample, target.Name, canonicalSample)
		}

		line := findUsageLine(op.Name)
		wantTag := "(deprecated; use " + target.Name + ")"
		if !strings.Contains(line, wantTag) {
			t.Errorf("formatOpsUsage() line for alias %q = %q, want substring %q", op.Name, line, wantTag)
		}
	}

	if len(foundAliases) != len(expectedAliases) {
		t.Errorf("found %d deprecated aliases (%v), want %d", len(foundAliases), foundAliases, len(expectedAliases))
	}
	for alias, want := range expectedAliases {
		gotCanonical, ok := foundAliases[alias]
		if !ok {
			t.Errorf("expected deprecated alias %q -> %q not registered", alias, want.canonical)
			continue
		}
		if gotCanonical != want.canonical {
			t.Errorf("alias %q deprecatedFor = %q, want %q", alias, gotCanonical, want.canonical)
		}
		if canonicalDef, ok := byName[want.canonical]; !ok {
			t.Errorf("canonical operation %q not registered", want.canonical)
		} else if canonicalDef.Domain != want.domain {
			t.Errorf("canonical operation %q domain = %q, want %q", want.canonical, canonicalDef.Domain, want.domain)
		}
	}
}

func TestRevisionWireSchemaStringType(t *testing.T) {
	w := wireSchema{}
	wantString := schema{"type": "string"}
	if got := w.describe(reflect.TypeFor[planning.Revision]()); !reflect.DeepEqual(got, wantString) {
		t.Fatalf("wireSchema.describe(planning.Revision) = %#v, want %#v", got, wantString)
	}
	if got := w.describe(reflect.TypeFor[*planning.Revision]()); !reflect.DeepEqual(got, wantString) {
		t.Fatalf("wireSchema.describe(*planning.Revision) = %#v, want %#v", got, wantString)
	}
	wantMap := schema{"type": "object", "additionalProperties": wantString}
	if got := w.describe(reflect.TypeFor[map[string]planning.Revision]()); !reflect.DeepEqual(got, wantMap) {
		t.Fatalf("wireSchema.describe(map[string]planning.Revision) = %#v, want %#v", got, wantMap)
	}

	// Verify migrated string-backed operations emit JSON Schema "type": "string" for their revision fields.
	checks := []struct {
		op    string
		side  string
		field string
	}{
		{"set-opening-cash", "request", "revision"},
		{"set-opening-cash", "result", "revision"},
		{"save-entry", "request", "revision"},
		{"save-entry", "result", "revision"},
		{"delete-entry", "request", "revision"},
		{"reconcile-month", "request", "revision"},
		{"set-bill-override", "request", "revision"},
		{"set-bill-override", "result", "revision"},
		{"save-merchant-rule", "request", "revision"},
		{"save-merchant-rule", "result", "revision"},
		{"delete-merchant-rule", "request", "revision"},
		{"save-manual-posting", "request", "revision"},
		{"save-manual-posting", "result", "revision"},
		{"void-manual-posting", "request", "revision"},
		{"attribute-bank-posting", "request", "revision"},
		{"attribute-bank-posting", "result", "revision"},
		{"preview-bank-statement", "request", "ruleSetRevision"},
		{"preview-bank-statement", "result", "ruleSetRevision"},
		{"preview-merchant-rules", "request", "ruleSetRevision"},
		{"preview-merchant-rules", "request", "snapshotRevision"},
		{"preview-merchant-rules", "result", "ruleSetRevision"},
		{"preview-merchant-rules", "result", "snapshotRevision"},
		{"apply-merchant-rules", "request", "ruleSetRevision"},
		{"apply-merchant-rules", "request", "snapshotRevision"},
		{"apply-merchant-rules", "result", "ruleSetRevision"},
		{"apply-merchant-rules", "result", "snapshotRevision"},
		{"save-category-spending-target", "request", "revision"},
		{"save-category-spending-target", "result", "revision"},
		{"delete-category-spending-target", "request", "revision"},
		{"save-lender-loan", "request", "revision"},
		{"save-lender-loan", "result", "revision"},
		{"archive-lender-loan", "request", "revision"},
		{"archive-lender-loan", "result", "revision"},
		{"record-loan-payment", "request", "revision"},
		{"record-loan-payment", "result", "revision"},
		{"record-escrow-disbursement", "request", "revision"},
		{"record-escrow-disbursement", "result", "revision"},
	}
	for _, tc := range checks {
		doc, err := describeOperation(tc.op, false)
		if err != nil {
			t.Fatalf("describeOperation(%q): %v", tc.op, err)
		}
		target := doc.Request
		if tc.side == "result" {
			target = doc.Result
		}
		props, _ := target["properties"].(schema)
		fieldSchema, ok := props[tc.field].(schema)
		if !ok {
			t.Errorf("%s %s schema missing property %q", tc.op, tc.side, tc.field)
			continue
		}
		if gotType, _ := fieldSchema["type"].(string); gotType != "string" {
			t.Errorf("%s %s property %q type = %q, want \"string\"", tc.op, tc.side, tc.field, gotType)
		}
	}
}

func TestUniformRevisionSchemaType(t *testing.T) {
	resolveLocalRef := func(root map[string]any, node map[string]any) map[string]any {
		seen := make(map[string]bool)
		cur := node
		for {
			ref, ok := cur["$ref"].(string)
			if !ok || !strings.HasPrefix(ref, "#/$defs/") || seen[ref] {
				return cur
			}
			seen[ref] = true
			name := strings.TrimPrefix(ref, "#/$defs/")
			defs, _ := root["$defs"].(map[string]any)
			target, ok := defs[name].(map[string]any)
			if !ok {
				return cur
			}
			cur = target
		}
	}

	isStringSchema := func(root map[string]any, node map[string]any) bool {
		resolved := resolveLocalRef(root, node)
		if gotType, ok := resolved["type"].(string); ok && gotType == "string" {
			return true
		}
		if _, ok := resolved["const"].(string); ok {
			return true
		}
		return false
	}

	revisionPropsChecked := 0
	revisionsMapsChecked := 0

	var walk func(opName, side, path string, root map[string]any, node any)
	walk = func(opName, side, path string, root map[string]any, node any) {
		obj, ok := node.(map[string]any)
		if !ok {
			return
		}
		if defs, ok := obj["$defs"].(map[string]any); ok {
			for defName, defSchema := range defs {
				walk(opName, side, path+"/$defs/"+defName, root, defSchema)
			}
		}
		if props, ok := obj["properties"].(map[string]any); ok {
			for propName, rawProp := range props {
				propPath := path + "/properties/" + propName
				// In Draft 2020-12 JSON Schema, boolean schema `false` inside a
				// conditional/oneOf branch forbids the property in that branch.
				if forbidden, isBool := rawProp.(bool); isBool && !forbidden {
					continue
				}
				propSchema, isObj := rawProp.(map[string]any)
				if propName == "revision" || strings.HasSuffix(propName, "Revision") {
					revisionPropsChecked++
					if !isObj || !isStringSchema(root, propSchema) {
						t.Errorf("%s %s %s: revision property must have schema type == \"string\" (or string const), got %#v", opName, side, propPath, rawProp)
					}
				} else if strings.HasSuffix(propName, "Revisions") {
					revisionsMapsChecked++
					if !isObj {
						t.Errorf("%s %s %s: revisions property must be a schema object, got %#v", opName, side, propPath, rawProp)
					} else {
						resolved := resolveLocalRef(root, propSchema)
						gotType, _ := resolved["type"].(string)
						switch gotType {
						case "object":
							addl, hasAddl := resolved["additionalProperties"].(map[string]any)
							if !hasAddl || !isStringSchema(root, addl) {
								t.Errorf("%s %s %s: revisions map property must have additionalProperties.type == \"string\", got %#v", opName, side, propPath, resolved)
							}
						case "array":
							itemSchema, hasItems := resolved["items"].(map[string]any)
							if !hasItems {
								t.Errorf("%s %s %s: revisions array property must define items schema, got %#v", opName, side, propPath, resolved)
							} else {
								resolvedItem := resolveLocalRef(root, itemSchema)
								itemType, _ := resolvedItem["type"].(string)
								itemProps, _ := resolvedItem["properties"].(map[string]any)
								revProp, hasRev := itemProps["revision"].(map[string]any)
								if !isStringSchema(root, resolvedItem) && !(itemType == "object" && hasRev && isStringSchema(root, revProp)) {
									t.Errorf("%s %s %s: revisions array items must be string or object with string revision field, got %#v", opName, side, propPath, resolvedItem)
								}
							}
						default:
							t.Errorf("%s %s %s: revisions property must be type \"object\" or \"array\", got %#v", opName, side, propPath, resolved)
						}
					}
				}
				walk(opName, side, propPath, root, rawProp)
			}
		}
		if items, ok := obj["items"]; ok {
			switch it := items.(type) {
			case map[string]any:
				walk(opName, side, path+"/items", root, it)
			case []any:
				for i, elem := range it {
					walk(opName, side, path+"/items["+string(rune('0'+i))+"]", root, elem)
				}
			}
		}
		if addl, ok := obj["additionalProperties"].(map[string]any); ok {
			walk(opName, side, path+"/additionalProperties", root, addl)
		}
		for _, kw := range []string{"oneOf", "anyOf", "allOf"} {
			if branches, ok := obj[kw].([]any); ok {
				for _, branch := range branches {
					walk(opName, side, path+"/"+kw, root, branch)
				}
			}
		}
		for _, kw := range []string{"if", "then", "else", "not"} {
			if sub, ok := obj[kw].(map[string]any); ok {
				walk(opName, side, path+"/"+kw, root, sub)
			}
		}
		if dep, ok := obj["dependentSchemas"].(map[string]any); ok {
			for k, sub := range dep {
				walk(opName, side, path+"/dependentSchemas/"+k, root, sub)
			}
		}
	}

	if len(operationDefinitions) == 0 {
		t.Fatal("operationDefinitions is empty")
	}

	for _, op := range operationDefinitions {
		doc, err := describeOperation(op.Name, false)
		if err != nil {
			t.Fatalf("describeOperation(%q): %v", op.Name, err)
		}
		for _, entry := range []struct {
			side   string
			schema schema
		}{
			{"request", doc.Request},
			{"result", doc.Result},
		} {
			raw, err := json.Marshal(entry.schema)
			if err != nil {
				t.Fatalf("marshal %s %s schema: %v", op.Name, entry.side, err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("unmarshal %s %s schema: %v", op.Name, entry.side, err)
			}
			walk(op.Name, entry.side, "#", decoded, decoded)
		}
	}

	if revisionPropsChecked < 50 {
		t.Fatalf("expected at least 50 revision properties checked across catalog, checked %d", revisionPropsChecked)
	}
	if revisionsMapsChecked < 5 {
		t.Fatalf("expected at least 5 *Revisions map properties checked across catalog, checked %d", revisionsMapsChecked)
	}
}

func TestRegisterOperationSchemaDuplicatePanics(t *testing.T) {
	const testKey = "__test-duplicate-schema-op__"
	delete(customOperationSchemas, testKey)
	defer delete(customOperationSchemas, testKey)

	// Empty name and nil function must be safe no-ops.
	registerOperationSchema("", func(schema, bool) {})
	registerOperationSchema(testKey, nil)
	if _, exists := customOperationSchemas[testKey]; exists {
		t.Fatalf("nil schema refiner should not register %q", testKey)
	}

	registerOperationSchema(testKey, func(schema, bool) {})

	var panicked any
	func() {
		defer func() {
			panicked = recover()
		}()
		registerOperationSchema(testKey, func(schema, bool) {})
	}()
	if panicked == nil {
		t.Fatalf("expected duplicate registerOperationSchema(%q) to panic", testKey)
	}
	if msg, ok := panicked.(string); !ok || !strings.Contains(msg, testKey) {
		t.Fatalf("unexpected panic value: %#v", panicked)
	}
}

func TestPlanRefNotMutatedByForecastSchema(t *testing.T) {
	wantPlanRef := schema{"$ref": "#/$defs/Plan"}
	for _, opName := range []string{"forecast", "forecast-summary", "validate-forecast"} {
		for _, compact := range []bool{false, true} {
			if _, err := describeOperation(opName, compact); err != nil {
				t.Fatalf("describeOperation(%q, %v): %v", opName, compact, err)
			}
			if !reflect.DeepEqual(planRef, wantPlanRef) {
				t.Fatalf("planRef mutated after describeOperation(%q, %v): got %#v, want %#v", opName, compact, planRef, wantPlanRef)
			}
		}
	}

	doc, err := describeOperation("create-scenario", false)
	if err != nil {
		t.Fatalf("describeOperation(create-scenario): %v", err)
	}
	props, ok := doc.Request["properties"].(schema)
	if !ok {
		t.Fatalf("create-scenario request schema missing properties")
	}
	planProp, ok := props["plan"].(schema)
	if !ok {
		t.Fatalf("create-scenario request schema missing plan property")
	}
	if !reflect.DeepEqual(planProp, wantPlanRef) {
		t.Fatalf("create-scenario plan property = %#v, want %#v", planProp, wantPlanRef)
	}
}
