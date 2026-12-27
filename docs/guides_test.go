package docs

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestListAndReadGuides(t *testing.T) {
	guideList, err := List(false)
	if err != nil {
		t.Fatalf("List(false) failed: %v", err)
	}
	if len(guideList) < 46 {
		t.Fatalf("List(false) returned %d guides, want >= 46", len(guideList))
	}
	if guideList[0].Topic != "start" || guideList[0].Title != "Your first session" {
		t.Fatalf("List(false)[0] = %+v, want {Topic:start Title:Your first session}", guideList[0])
	}

	for _, item := range guideList {
		if item.Topic == "README" {
			t.Fatalf("List(false) exposed raw README topic")
		}
		if item.Title == "" || strings.HasPrefix(item.Title, "# ") || strings.Contains(item.Title, "\r") {
			t.Fatalf("guide %q has malformed title %q", item.Topic, item.Title)
		}
		doc, err := Read(item.Topic, false)
		if err != nil {
			t.Fatalf("Read(%q, false) failed: %v", item.Topic, err)
		}
		if doc.Kind != "guide" || doc.Topic != item.Topic || doc.Title != item.Title {
			t.Fatalf("Read(%q, false) metadata mismatch: got %+v, want kind=guide topic=%q title=%q", item.Topic, doc, item.Topic, item.Title)
		}
		if strings.TrimSpace(doc.Markdown) == "" {
			t.Fatalf("Read(%q, false) returned empty markdown", item.Topic)
		}
	}

	for _, tc := range []struct {
		topic     string
		wantTitle string
	}{
		{"start", "Your first session"},
		{"integration", ""},
		{"operation-go", "Go contracts and SDK for the installed CLI"},
		{"mission", "PlanFi Product North Star"},
		{"architecture-principles", "Agent-First Architectural Principles"},
	} {
		doc, err := Read(tc.topic, false)
		if err != nil {
			t.Fatalf("Read(%q, false) failed: %v", tc.topic, err)
		}
		if doc.Kind != "guide" || doc.Topic != tc.topic || strings.TrimSpace(doc.Markdown) == "" {
			t.Fatalf("unexpected guide doc for %q: %+v", tc.topic, doc)
		}
		if doc.Title == "" || strings.Contains(doc.Title, "\r") {
			t.Fatalf("Read(%q, false) malformed title: %q", tc.topic, doc.Title)
		}
		if tc.wantTitle != "" && doc.Title != tc.wantTitle {
			t.Fatalf("Read(%q, false) title = %q, want %q", tc.topic, doc.Title, tc.wantTitle)
		}
	}
}

func TestListAndReadExamples(t *testing.T) {
	exampleList, err := List(true)
	if err != nil {
		t.Fatalf("List(true) failed: %v", err)
	}
	if len(exampleList) < 55 {
		t.Fatalf("List(true) returned %d examples, want >= 55", len(exampleList))
	}

	sawDatedHousehold := false
	for _, item := range exampleList {
		if item.Title == "" || strings.HasPrefix(item.Title, "# ") || strings.Contains(item.Title, "\r") {
			t.Fatalf("example %q has malformed title %q", item.Topic, item.Title)
		}
		if item.Topic == "dated-household" {
			sawDatedHousehold = true
		}
		doc, err := Read(item.Topic, true)
		if err != nil {
			t.Fatalf("Read(%q, true) failed: %v", item.Topic, err)
		}
		if doc.Kind != "example" || doc.Topic != item.Topic || doc.Title != item.Title {
			t.Fatalf("Read(%q, true) metadata mismatch: got %+v, want kind=example topic=%q title=%q", item.Topic, doc, item.Topic, item.Title)
		}
		if strings.TrimSpace(doc.Markdown) == "" {
			t.Fatalf("Read(%q, true) returned empty markdown", item.Topic)
		}
	}
	if !sawDatedHousehold {
		t.Fatal("List(true) did not include dated-household")
	}
}

func TestGuideTitleCRLFSafe(t *testing.T) {
	got := guideTitle([]byte("# Your first session\r\n\r\nBody text\r\n"))
	if got != "Your first session" {
		t.Fatalf("guideTitle CRLF = %q, want %q", got, "Your first session")
	}
}

func TestGuideShowAlignment(t *testing.T) {
	checkAlignment := func(t *testing.T, args []string, expected []GuideInfo) {
		t.Helper()
		var buf bytes.Buffer
		if err := Show(args, &buf); err != nil {
			t.Fatalf("Show(%v): %v", args, err)
		}
		maxWidth := 0
		for _, g := range expected {
			if w := utf8.RuneCountInString(g.Topic); w > maxWidth {
				maxWidth = w
			}
		}
		wantTitleCol := maxWidth + 4

		var rows []string
		for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
			if strings.HasPrefix(line, "  ") {
				rows = append(rows, line)
			}
		}
		if len(rows) != len(expected) {
			t.Fatalf("Show(%v) row count = %d, want %d", args, len(rows), len(expected))
		}
		for i, line := range rows {
			g := expected[i]
			prefix := "  " + g.Topic
			if !strings.HasPrefix(line, prefix) {
				t.Fatalf("row %d = %q, want prefix %q", i, line, prefix)
			}
			// Check at least 2 spaces between topic and title and exact title column.
			titleCol := strings.Index(line[len(prefix):], g.Title)
			if titleCol < 2 {
				t.Fatalf("row %d (%s) has <2 spaces before title: %q", i, g.Topic, line)
			}
			actualCol := utf8.RuneCountInString(line[:len(prefix)+titleCol])
			if actualCol != wantTitleCol {
				t.Fatalf("row %d (%s) title starts at column %d, want %d: %q", i, g.Topic, actualCol, wantTitleCol, line)
			}
		}
	}

	allGuides, err := List(false)
	if err != nil {
		t.Fatalf("List(false): %v", err)
	}
	checkAlignment(t, nil, allGuides)

	allExamples, err := List(true)
	if err != nil {
		t.Fatalf("List(true): %v", err)
	}
	checkAlignment(t, []string{"example"}, allExamples)

	filtered529, err := Search("529", false)
	if err != nil {
		t.Fatalf("Search(529): %v", err)
	}
	if len(filtered529) == 0 {
		t.Fatalf("Search(529) returned empty")
	}
	checkAlignment(t, []string{"-search", "529"}, filtered529)
}

func TestGuideSearch(t *testing.T) {
	lower, err := Search("wash sale", false)
	if err != nil {
		t.Fatalf("Search(wash sale): %v", err)
	}
	upper, err := Search("WASH SALE", false)
	if err != nil {
		t.Fatalf("Search(WASH SALE): %v", err)
	}
	if len(lower) == 0 || len(lower) != len(upper) {
		t.Fatalf("case-insensitive search mismatch: lower=%d upper=%d", len(lower), len(upper))
	}
	for i := range lower {
		if lower[i] != upper[i] {
			t.Fatalf("search order mismatch at %d: %+v vs %+v", i, lower[i], upper[i])
		}
	}
	hasTopic := func(items []GuideInfo, topic string) bool {
		for _, g := range items {
			if g.Topic == topic {
				return true
			}
		}
		return false
	}
	if !hasTopic(lower, "invest") || !hasTopic(lower, "invest-brokerage") {
		t.Fatalf("Search(wash sale) missing invest or invest-brokerage: %+v", lower)
	}

	startMatches, err := Search("start", false)
	if err != nil {
		t.Fatalf("Search(start): %v", err)
	}
	if !hasTopic(startMatches, "start") {
		t.Fatalf("Search(start) missing canonical start topic")
	}

	for _, query := range []string{"trust boundaries", "composability"} {
		matches, err := Search(query, false)
		if err != nil {
			t.Fatalf("Search(%q): %v", query, err)
		}
		if !hasTopic(matches, "architecture-principles") {
			t.Fatalf("Search(%q) missing architecture-principles: %+v", query, matches)
		}
	}

	ex529, err := Search("529", true)
	if err != nil {
		t.Fatalf("Search(529, true): %v", err)
	}
	if !hasTopic(ex529, "529-rollover-window") {
		t.Fatalf("Search(529, true) missing 529-rollover-window")
	}
	if hasTopic(ex529, "operations") {
		t.Fatalf("Search(529, true) included non-walkthrough guide")
	}

	exOwnership, err := Search("ownership", true)
	if err != nil {
		t.Fatalf("Search(ownership, true): %v", err)
	}
	if !hasTopic(exOwnership, "household-ownership") {
		t.Fatalf("Search(ownership, true) missing household-ownership")
	}

	exDocuments, err := Search("provenance", true)
	if err != nil {
		t.Fatalf("Search(provenance, true): %v", err)
	}
	if !hasTopic(exDocuments, "document-provenance") {
		t.Fatalf("Search(provenance, true) missing document-provenance")
	}

	exPropertyPlumbing, err := Search("property-summary", true)
	if err != nil {
		t.Fatalf("Search(property-summary, true): %v", err)
	}
	if !hasTopic(exPropertyPlumbing, "other-assets-property-plumbing") {
		t.Fatalf("Search(property-summary, true) missing other-assets-property-plumbing")
	}

	exHouseholdRisk, err := Search("assess-household-risk", true)
	if err != nil {
		t.Fatalf("Search(assess-household-risk, true): %v", err)
	}
	if !hasTopic(exHouseholdRisk, "household-risk") {
		t.Fatalf("Search(assess-household-risk, true) missing household-risk")
	}

	exHouseholdMandate, err := Search("evaluate-mandate", true)
	if err != nil {
		t.Fatalf("Search(evaluate-mandate, true): %v", err)
	}
	if !hasTopic(exHouseholdMandate, "household-mandate") {
		t.Fatalf("Search(evaluate-mandate, true) missing household-mandate")
	}

	exGovernance, err := Search("stage-change-proposal", true)
	if err != nil {
		t.Fatalf("Search(stage-change-proposal, true): %v", err)
	}
	if !hasTopic(exGovernance, "governance-proposals-decisions") {
		t.Fatalf("Search(stage-change-proposal, true) missing governance-proposals-decisions")
	}

	exMonthlyClose, err := Search("monthly-close-status", true)
	if err != nil {
		t.Fatalf("Search(monthly-close-status, true): %v", err)
	}
	if !hasTopic(exMonthlyClose, "monthly-close-net-worth-bridge") {
		t.Fatalf("Search(monthly-close-status, true) missing monthly-close-net-worth-bridge")
	}

	exDataSources, err := Search("assess-source-coverage", true)
	if err != nil {
		t.Fatalf("Search(assess-source-coverage, true): %v", err)
	}
	if !hasTopic(exDataSources, "data-source-ingestion") {
		t.Fatalf("Search(assess-source-coverage, true) missing data-source-ingestion")
	}

	exPackets, err := Search("export-packet", true)
	if err != nil {
		t.Fatalf("Search(export-packet, true): %v", err)
	}
	if !hasTopic(exPackets, "view-scope-graph-packets") {
		t.Fatalf("Search(export-packet, true) missing view-scope-graph-packets")
	}

	exGoals, err := Search("evaluate-goal-feasibility", true)
	if err != nil {
		t.Fatalf("Search(evaluate-goal-feasibility, true): %v", err)
	}
	if !hasTopic(exGoals, "household-goals-baseline-plan") {
		t.Fatalf("Search(evaluate-goal-feasibility, true) missing household-goals-baseline-plan")
	}

	exReconciliation, err := Search("reconcile-household", true)
	if err != nil {
		t.Fatalf("Search(reconcile-household, true): %v", err)
	}
	if !hasTopic(exReconciliation, "household-reconciliation") {
		t.Fatalf("Search(reconcile-household, true) missing household-reconciliation")
	}

	exEvidence, err := Search("discover-missing-evidence", true)
	if err != nil {
		t.Fatalf("Search(discover-missing-evidence, true): %v", err)
	}
	if !hasTopic(exEvidence, "field-level-evidence-intake") {
		t.Fatalf("Search(discover-missing-evidence, true) missing field-level-evidence-intake")
	}

	allGuides, err := List(false)
	if err != nil {
		t.Fatalf("List(false): %v", err)
	}
	for _, q := range []string{"", "   "} {
		got, err := Search(q, false)
		if err != nil {
			t.Fatalf("Search(%q): %v", q, err)
		}
		if len(got) != len(allGuides) {
			t.Fatalf("Search(%q) len = %d, want %d", q, len(got), len(allGuides))
		}
	}

	none, err := Search("zzznomatch999", false)
	if err != nil {
		t.Fatalf("Search(zzznomatch999): %v", err)
	}
	if none == nil || len(none) != 0 {
		t.Fatalf("Search(zzznomatch999) = %#v, want non-nil empty slice", none)
	}

	var buf bytes.Buffer
	if err := Show([]string{"-search", "zzznomatch999"}, &buf); err != nil {
		t.Fatalf("Show zero-match: %v", err)
	}
	if got, want := buf.String(), "No guides matching \"zzznomatch999\".\n"; got != want {
		t.Fatalf("Show zero-match = %q, want %q", got, want)
	}

	buf.Reset()
	if err := Show([]string{"example", "-search", "zzznomatch999"}, &buf); err != nil {
		t.Fatalf("Show example zero-match: %v", err)
	}
	if got, want := buf.String(), "No guide examples matching \"zzznomatch999\".\n"; got != want {
		t.Fatalf("Show example zero-match = %q, want %q", got, want)
	}
}

func TestGuideReadAndShowParity(t *testing.T) {
	var indexBuf bytes.Buffer
	if err := Show(nil, &indexBuf); err != nil {
		t.Fatalf("Show(nil) failed: %v", err)
	}
	if !strings.Contains(indexBuf.String(), "Usage: planfi guide [-search TEXT] | planfi guide TOPIC") || !strings.Contains(indexBuf.String(), "start") {
		t.Fatalf("unexpected Show(nil) output: %s", indexBuf.String())
	}

	cases := []struct {
		name    string
		topic   string
		example bool
		args    []string
		kind    string
	}{
		{"start", "start", false, []string{"start"}, "guide"},
		{"operations", "operations", false, []string{"operations"}, "guide"},
		{"mission", "mission", false, []string{"mission"}, "guide"},
		{"architecture-principles", "architecture-principles", false, []string{"architecture-principles"}, "guide"},
		{"dated-household", "dated-household", true, []string{"example", "dated-household"}, "example"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Read(tc.topic, tc.example)
			if err != nil {
				t.Fatalf("Read(%q, %v): %v", tc.topic, tc.example, err)
			}
			if doc.Kind != tc.kind || doc.Topic != tc.topic || doc.Title == "" || doc.Markdown == "" {
				t.Fatalf("unexpected doc metadata: %+v", doc)
			}
			var plain bytes.Buffer
			if err := Show(tc.args, &plain); err != nil {
				t.Fatalf("Show(%v): %v", tc.args, err)
			}
			if plain.String() != doc.Markdown {
				t.Fatalf("plain Show output differs from Read Markdown")
			}

			var rawJSON bytes.Buffer
			if err := ShowJSON(tc.args, &rawJSON); err != nil {
				t.Fatalf("ShowJSON(%v): %v", tc.args, err)
			}
			var decoded GuideDocument
			if err := json.Unmarshal(rawJSON.Bytes(), &decoded); err != nil {
				t.Fatalf("unmarshal ShowJSON: %v", err)
			}
			if decoded != doc {
				t.Fatalf("ShowJSON decoded %+v != Read %+v", decoded, doc)
			}
		})
	}
}

func TestGuideErrors(t *testing.T) {
	notFoundCases := []struct {
		topic   string
		example bool
	}{
		{"nonexistent-topic-xyz", false},
		{"nonexistent-example-xyz", true},
		{"no-such-guide", false},
		{"operations.md", false},
		{"architecture-principles.md", false},
		{"dated-household", false},
		{"operations", true},
		{"start", true},
		{"README", false},
	}
	for _, tc := range notFoundCases {
		_, err := Read(tc.topic, tc.example)
		if !errors.Is(err, ErrGuideNotFound) {
			t.Fatalf("Read(%q, %v) err = %v, want ErrGuideNotFound", tc.topic, tc.example, err)
		}
	}

	invalidTopicCases := []struct {
		topic   string
		example bool
	}{
		{"", false},
		{"   ", false},
		{".", false},
		{"..", true},
		{"../AGENTS", false},
		{"../README", false},
		{"walkthroughs/forecast", false},
		{"walkthroughs/dated-household", false},
		{`a\b`, false},
		{" start", false},
		{"start ", false},
		{" start ", false},
	}
	for _, tc := range invalidTopicCases {
		_, err := Read(tc.topic, tc.example)
		if !errors.Is(err, ErrInvalidTopic) {
			t.Fatalf("Read(%q, %v) err = %v, want ErrInvalidTopic", tc.topic, tc.example, err)
		}
	}

	invalidArgCases := [][]string{
		{"-bogus"},
		{"-search"},
		{"-search", "529", "operations"},
		{"example", "-search", "529", "dated-household"},
		{"a", "b"},
		{"example", "a", "b"},
	}
	for _, args := range invalidArgCases {
		var buf bytes.Buffer
		if err := Show(args, &buf); !errors.Is(err, ErrInvalidArgs) {
			t.Fatalf("Show(%v) err = %v, want ErrInvalidArgs", args, err)
		}
		buf.Reset()
		if err := ShowJSON(args, &buf); !errors.Is(err, ErrInvalidArgs) {
			t.Fatalf("ShowJSON(%v) err = %v, want ErrInvalidArgs", args, err)
		}
	}
}

func TestGuideShowJSONEmptyArray(t *testing.T) {
	var buf bytes.Buffer
	if err := ShowJSON([]string{"-search", "zzznomatch999"}, &buf); err != nil {
		t.Fatalf("ShowJSON zero-match: %v", err)
	}
	if !strings.Contains(buf.String(), `"guides":[]`) {
		t.Fatalf("ShowJSON zero-match = %s, want literal []", buf.String())
	}
}

func TestArchitectureMapGuide(t *testing.T) {
	doc, err := Read("architecture-map", false)
	if err != nil {
		t.Fatalf("Read(architecture-map, false) failed: %v", err)
	}
	if doc.Kind != "guide" || doc.Topic != "architecture-map" || doc.Title != "PlanFi Domain Map and Trust Boundaries" {
		t.Fatalf("Read(architecture-map, false) metadata = %+v, want kind=guide topic=architecture-map title=%q", doc, "PlanFi Domain Map and Trust Boundaries")
	}
	if strings.TrimSpace(doc.Markdown) == "" {
		t.Fatal("Read(architecture-map, false) returned empty markdown")
	}
	if strings.Contains(doc.Markdown, "\r") {
		t.Fatal("architecture-map.md must use LF endings without CR")
	}

	hasTopic := func(items []GuideInfo, topic string) bool {
		for _, g := range items {
			if g.Topic == topic {
				return true
			}
		}
		return false
	}
	for _, query := range []string{"trust boundaries", "canonical"} {
		matches, err := Search(query, false)
		if err != nil {
			t.Fatalf("Search(%q, false) failed: %v", query, err)
		}
		if !hasTopic(matches, "architecture-map") {
			t.Fatalf("Search(%q, false) missing architecture-map: %+v", query, matches)
		}
	}

	var plain bytes.Buffer
	if err := Show([]string{"architecture-map"}, &plain); err != nil {
		t.Fatalf("Show([architecture-map]) failed: %v", err)
	}
	if plain.String() != doc.Markdown {
		t.Fatal("plain Show(architecture-map) differs from Read Markdown")
	}

	var rawJSON bytes.Buffer
	if err := ShowJSON([]string{"architecture-map"}, &rawJSON); err != nil {
		t.Fatalf("ShowJSON([architecture-map]) failed: %v", err)
	}
	var decoded GuideDocument
	if err := json.Unmarshal(rawJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal ShowJSON(architecture-map): %v", err)
	}
	if decoded != doc {
		t.Fatalf("ShowJSON(architecture-map) = %+v, want %+v", decoded, doc)
	}

	// Negative non-embedding assertions for docs/adr/: individual ADRs must stay
	// out of the embedded binary guide index.
	for _, topic := range []string{"adr/README", "adr/0000-adr-process"} {
		if _, err := Read(topic, false); !errors.Is(err, ErrInvalidTopic) {
			t.Fatalf("Read(%q, false) err = %v, want ErrInvalidTopic", topic, err)
		}
	}
	if _, err := Read("0000-adr-process", false); !errors.Is(err, ErrGuideNotFound) {
		t.Fatalf("Read(0000-adr-process, false) err = %v, want ErrGuideNotFound", err)
	}
	allGuides, err := List(false)
	if err != nil {
		t.Fatalf("List(false) failed: %v", err)
	}
	for _, item := range allGuides {
		if strings.HasPrefix(item.Topic, "adr") || strings.HasPrefix(item.Topic, "0000-") {
			t.Fatalf("List(false) unexpectedly exposed docs/adr entry %q", item.Topic)
		}
	}
}

func TestFactoryRolloutGuide(t *testing.T) {
	doc, err := Read("factory-rollout", false)
	if err != nil {
		t.Fatalf("Read(factory-rollout, false) failed: %v", err)
	}
	if doc.Kind != "guide" || doc.Topic != "factory-rollout" || doc.Title != "Architecture-Gate Rollout & Conflict Audit" {
		t.Fatalf("Read(factory-rollout, false) metadata = %+v", doc)
	}
	if strings.TrimSpace(doc.Markdown) == "" {
		t.Fatal("Read(factory-rollout, false) returned empty markdown")
	}
	if strings.Contains(doc.Markdown, "\r") || strings.HasPrefix(doc.Markdown, "\xef\xbb\xbf") {
		t.Fatal("factory-rollout.md must use LF endings without BOM")
	}

	requiredTokens := []string{
		"factory-rollout-audit/v1",
		"HOLD_NEW_DECOMPOSITION",
		"ARCH_GATE_MODE",
		"ENABLE_CAPABILITIES",
		"planfi-migration-target",
		"rollout-audit",
		"phase0_prereqs",
		"phase1_hold_shadow",
		"phase2_enforce",
		"Rollback",
	}
	for _, tok := range requiredTokens {
		if !strings.Contains(doc.Markdown, tok) {
			t.Fatalf("factory-rollout.md missing required generic section/token %q", tok)
		}
	}

	// Strict private-topology exclusion (B4 / AC-7).
	lower := strings.ToLower(doc.Markdown)
	forbiddenTokens := []string{
		"kubectl",
		"ghcr.io/",
		"platform/lab-services",
		"/var/lib/",
		"configmap.yaml",
		"controller.yaml",
		"pi1",
		"4870239",
	}
	for _, bad := range forbiddenTokens {
		if strings.Contains(lower, bad) {
			t.Fatalf("factory-rollout.md leaked private deployment topology token %q", bad)
		}
	}

	matches, err := Search("rollout-audit", false)
	if err != nil {
		t.Fatalf("Search(rollout-audit, false) failed: %v", err)
	}
	found := false
	for _, g := range matches {
		if g.Topic == "factory-rollout" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Search(rollout-audit, false) missing factory-rollout: %+v", matches)
	}

	var rawJSON bytes.Buffer
	if err := ShowJSON([]string{"factory-rollout"}, &rawJSON); err != nil {
		t.Fatalf("ShowJSON([factory-rollout]) failed: %v", err)
	}
	var decoded GuideDocument
	if err := json.Unmarshal(rawJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal ShowJSON(factory-rollout): %v", err)
	}
	if decoded != doc {
		t.Fatalf("ShowJSON(factory-rollout) = %+v, want %+v", decoded, doc)
	}
}

func TestArchitectureCohesionGuide(t *testing.T) {
	doc, err := Read("architecture-cohesion", false)
	if err != nil {
		t.Fatalf("Read(architecture-cohesion, false) failed: %v", err)
	}
	wantTitle := "Architectural Cohesion Audit & Queued-Spec Redesign Guide"
	if doc.Kind != "guide" || doc.Topic != "architecture-cohesion" || doc.Title != wantTitle {
		t.Fatalf("Read(architecture-cohesion, false) metadata = %+v, want kind=guide topic=architecture-cohesion title=%q", doc, wantTitle)
	}
	if strings.TrimSpace(doc.Markdown) == "" {
		t.Fatal("Read(architecture-cohesion, false) returned empty markdown")
	}
	if strings.Contains(doc.Markdown, "\r") || strings.HasPrefix(doc.Markdown, "\xef\xbb\xbf") {
		t.Fatal("architecture-cohesion.md must use LF endings without BOM")
	}

	requiredTokens := []string{
		"b0387de",
		"211 ops",
		"16 domains",
		"196 non-test",
		"252,088",
		"1,144 exported types",
		"206 methods",
		"022.sql",
		"ce72d35",
		"023.sql",
		"C6 Governance",
		"C8 Visibility",
		"A1 Ingestion",
		"A3 Standing Authorization",
		"A4 Strategy Composition",
		"A5 External Actions",
		"V7 Adversarial Conformance",
		"#1034",
		"planfi-api-gardener",
		"#1036",
		"#1011",
		"#1012",
		"#930",
		"#943",
		"#938",
		"#1030",
		"#941",
		"householdStateDomains",
		"evaluateMCPAccessPolicy",
		"ProposalStagingStore",
		"auditDomainScopeDispositions",
		"HouseholdState.Digest",
		"DecisionRecord",
		"ViewScope",
	}
	for _, tok := range requiredTokens {
		if !strings.Contains(doc.Markdown, tok) {
			t.Fatalf("architecture-cohesion.md missing required token/section %q", tok)
		}
	}

	// Merge-order safety with #1031/#1032: never emit Markdown links to #1031/#1032 paths.
	forbiddenMarkdownLinks := []string{
		"](mission.md",
		"](docs/mission.md",
		"](architecture-principles.md",
		"](docs/architecture-principles.md",
		"](architecture-map.md",
		"](docs/architecture-map.md",
		"](adr/",
		"](docs/adr/",
		"planfi-principal-architect/SKILL.md)",
	}
	for _, bad := range forbiddenMarkdownLinks {
		if strings.Contains(doc.Markdown, bad) {
			t.Fatalf("architecture-cohesion.md must reference #1031/#1032 paths in inline backticks, not Markdown link %q", bad)
		}
	}

	matches, err := Search("architecture-cohesion", false)
	if err != nil {
		t.Fatalf("Search(architecture-cohesion, false) failed: %v", err)
	}
	found := false
	for _, g := range matches {
		if g.Topic == "architecture-cohesion" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Search(architecture-cohesion, false) missing architecture-cohesion: %+v", matches)
	}

	var plain bytes.Buffer
	if err := Show([]string{"architecture-cohesion"}, &plain); err != nil {
		t.Fatalf("Show([architecture-cohesion]) failed: %v", err)
	}
	if plain.String() != doc.Markdown {
		t.Fatal("plain Show(architecture-cohesion) differs from Read Markdown")
	}

	var rawJSON bytes.Buffer
	if err := ShowJSON([]string{"architecture-cohesion"}, &rawJSON); err != nil {
		t.Fatalf("ShowJSON([architecture-cohesion]) failed: %v", err)
	}
	var decoded GuideDocument
	if err := json.Unmarshal(rawJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal ShowJSON(architecture-cohesion): %v", err)
	}
	if decoded != doc {
		t.Fatalf("ShowJSON(architecture-cohesion) = %+v, want %+v", decoded, doc)
	}
}

func TestFactoryEscalationGuide(t *testing.T) {
	doc, err := Read("factory-escalation", false)
	if err != nil {
		t.Fatalf("Read(factory-escalation, false) failed: %v", err)
	}
	wantTitle := "Evidence-Bound Factory Escalation & Operator Guide"
	if doc.Kind != "guide" || doc.Topic != "factory-escalation" || doc.Title != wantTitle {
		t.Fatalf("Read(factory-escalation, false) metadata = %+v, want title %q", doc, wantTitle)
	}
	if strings.TrimSpace(doc.Markdown) == "" {
		t.Fatal("Read(factory-escalation, false) returned empty markdown")
	}
	if strings.Contains(doc.Markdown, "\r") || strings.HasPrefix(doc.Markdown, "\xef\xbb\xbf") {
		t.Fatal("factory-escalation.md must use LF endings without BOM")
	}

	requiredTokens := []string{
		"factory-escalation/v1",
		"factory-adjudication/v1",
		"evaluate-escalation",
		"/resume",
		"adaptive-v3",
		"indeterminate",
		"Rollback",
	}
	for _, tok := range requiredTokens {
		if !strings.Contains(doc.Markdown, tok) {
			t.Fatalf("factory-escalation.md missing required token %q", tok)
		}
	}

	lower := strings.ToLower(doc.Markdown)
	forbiddenTokens := []string{
		"kubectl",
		"ghcr.io/",
		"platform/lab-services",
		"/var/lib/",
		"configmap.yaml",
		"controller.yaml",
		"pi1",
	}
	for _, bad := range forbiddenTokens {
		if strings.Contains(lower, bad) {
			t.Fatalf("factory-escalation.md leaked private deployment topology token %q", bad)
		}
	}

	matches, err := Search("evaluate-escalation", false)
	if err != nil {
		t.Fatalf("Search(evaluate-escalation, false) failed: %v", err)
	}
	found := false
	for _, g := range matches {
		if g.Topic == "factory-escalation" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Search(evaluate-escalation, false) missing factory-escalation: %+v", matches)
	}

	var rawJSON bytes.Buffer
	if err := ShowJSON([]string{"factory-escalation"}, &rawJSON); err != nil {
		t.Fatalf("ShowJSON([factory-escalation]) failed: %v", err)
	}
	var decoded GuideDocument
	if err := json.Unmarshal(rawJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal ShowJSON(factory-escalation): %v", err)
	}
	if decoded != doc {
		t.Fatalf("ShowJSON(factory-escalation) = %+v, want %+v", decoded, doc)
	}
}

func TestFactoryRetryRecoveryGuide(t *testing.T) {
	doc, err := Read("factory-retry-recovery", false)
	if err != nil {
		t.Fatalf("Read(factory-retry-recovery, false) failed: %v", err)
	}
	wantTitle := "Bounded Work-Item Retries, Diagnostic Retention & P0 Preemption Guide"
	if doc.Kind != "guide" || doc.Topic != "factory-retry-recovery" || doc.Title != wantTitle {
		t.Fatalf("Read(factory-retry-recovery, false) metadata = %+v, want title %q", doc, wantTitle)
	}
	if strings.TrimSpace(doc.Markdown) == "" {
		t.Fatal("Read(factory-retry-recovery, false) returned empty markdown")
	}
	if strings.Contains(doc.Markdown, "\r") || strings.HasPrefix(doc.Markdown, "\xef\xbb\xbf") {
		t.Fatal("factory-retry-recovery.md must use LF endings without BOM")
	}

	requiredTokens := []string{
		"work-item-retry/v1",
		"job-diagnostic-log/v1",
		"p0-diagnostics/v1",
		"retry-golden-corpus/v1",
		"evaluate-retries",
		"WorkItemRetryPolicy",
		"hold_until_signal",
		"exempt_signal_recovery",
		"quarantine_override",
		"verified_remediation_recovery",
		"ControllerActorPermission",
		"KnownSecrets",
		"sanitizer_failed_closed",
		"DiagnosticRetentionPolicy",
		"factory_logs",
		"untrusted_worker_output",
		"preempted_stages",
		"in_flight_non_p0_count",
		"auto_resume_ready",
		"internal/factorycontrol/testdata/retry/v1/SHA256SUMS",
		"Rollback",
		"RC-1",
		"RC-2",
		"RC-3",
		"RC-4",
		"RC-5",
		"RC-6",
		"origin/wip/issue-1016",
		"2e6ded2f7f6af0debcfede0442a1781e65910e68",
		"go test ./planning -run MissingEvidence",
		"home-assistant-k3s#81",
	}
	for _, tok := range requiredTokens {
		if !strings.Contains(doc.Markdown, tok) {
			t.Fatalf("factory-retry-recovery.md missing required token %q", tok)
		}
	}

	lower := strings.ToLower(doc.Markdown)
	forbiddenTokens := []string{
		"kubectl",
		"ghcr.io/",
		"platform/lab-services",
		"/var/lib/",
		"configmap.yaml",
		"controller.yaml",
		"pi1",
		"4870239",
	}
	for _, bad := range forbiddenTokens {
		if strings.Contains(lower, bad) {
			t.Fatalf("factory-retry-recovery.md leaked private deployment topology token %q", bad)
		}
	}

	matches, err := Search("evaluate-retries", false)
	if err != nil {
		t.Fatalf("Search(evaluate-retries, false) failed: %v", err)
	}
	found := false
	for _, g := range matches {
		if g.Topic == "factory-retry-recovery" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Search(evaluate-retries, false) missing factory-retry-recovery: %+v", matches)
	}

	var plain bytes.Buffer
	if err := Show([]string{"factory-retry-recovery"}, &plain); err != nil {
		t.Fatalf("Show([factory-retry-recovery]) failed: %v", err)
	}
	if plain.String() != doc.Markdown {
		t.Fatal("plain Show(factory-retry-recovery) differs from Read Markdown")
	}

	var rawJSON bytes.Buffer
	if err := ShowJSON([]string{"factory-retry-recovery"}, &rawJSON); err != nil {
		t.Fatalf("ShowJSON([factory-retry-recovery]) failed: %v", err)
	}
	var decoded GuideDocument
	if err := json.Unmarshal(rawJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal ShowJSON(factory-retry-recovery): %v", err)
	}
	if decoded != doc {
		t.Fatalf("ShowJSON(factory-retry-recovery) = %+v, want %+v", decoded, doc)
	}
}

func TestFactoryArchMetricsGuide(t *testing.T) {
	doc, err := Read("factory-arch-metrics", false)
	if err != nil {
		t.Fatalf("Read(factory-arch-metrics, false) failed: %v", err)
	}
	wantTitle := "Architectural Rework, Contract Churn & Gate Latency Metrics Guide"
	if doc.Kind != "guide" || doc.Topic != "factory-arch-metrics" || doc.Title != wantTitle {
		t.Fatalf("Read(factory-arch-metrics, false) metadata = %+v, want title %q", doc, wantTitle)
	}
	if strings.TrimSpace(doc.Markdown) == "" {
		t.Fatal("Read(factory-arch-metrics, false) returned empty markdown")
	}
	if strings.Contains(doc.Markdown, "\r") || strings.HasPrefix(doc.Markdown, "\xef\xbb\xbf") {
		t.Fatal("factory-arch-metrics.md must use LF endings without BOM")
	}

	requiredTokens := []string{
		"ADR-0003",
		"factory-arch-metrics/v1",
		"factory-git-contract-window/v1",
		"factory-structural-duplicate-scan/v1",
		"planfi_factory_arch_prometheus/v1",
		"cmd/factory-control arch-metrics",
		"post_spec_redesigns",
		"superseded_slices",
		"public_contract_churn",
		"duplicate_primitives",
		"arch_corrective_work",
		"gate_latency_and_overhead",
		"indeterminate",
		"shipped_anchor_sha",
		"OpContractSignature",
		"planfi-arch-remediation",
		"ComputeSpecDigest",
		"marker_only_arch_corrective_share",
		"planfi_factory_arch_evidence_complete",
		"39",
		"ADR-0000",
		"low_risk_routine_trigger_rate",
		"internal/factorycontrol/testdata/arch_metrics/v1/SHA256SUMS",
		"KameronKales/home-assistant-k3s/factory",
		"Rollback",
	}
	for _, tok := range requiredTokens {
		if !strings.Contains(doc.Markdown, tok) {
			t.Fatalf("factory-arch-metrics.md missing required token %q", tok)
		}
	}

	lower := strings.ToLower(doc.Markdown)
	forbiddenTokens := []string{
		"kubectl",
		"ghcr.io/",
		"platform/lab-services",
		"/var/lib/",
		"configmap.yaml",
		"controller.yaml",
		"pi1",
		"4870239",
	}
	for _, bad := range forbiddenTokens {
		if strings.Contains(lower, bad) {
			t.Fatalf("factory-arch-metrics.md leaked private deployment topology token %q", bad)
		}
	}

	matches, err := Search("arch-metrics", false)
	if err != nil {
		t.Fatalf("Search(arch-metrics, false) failed: %v", err)
	}
	found := false
	for _, g := range matches {
		if g.Topic == "factory-arch-metrics" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Search(arch-metrics, false) missing factory-arch-metrics: %+v", matches)
	}

	var plain bytes.Buffer
	if err := Show([]string{"factory-arch-metrics"}, &plain); err != nil {
		t.Fatalf("Show([factory-arch-metrics]) failed: %v", err)
	}
	if plain.String() != doc.Markdown {
		t.Fatal("plain Show(factory-arch-metrics) differs from Read Markdown")
	}

	var rawJSON bytes.Buffer
	if err := ShowJSON([]string{"factory-arch-metrics"}, &rawJSON); err != nil {
		t.Fatalf("ShowJSON([factory-arch-metrics]) failed: %v", err)
	}
	var decoded GuideDocument
	if err := json.Unmarshal(rawJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal ShowJSON(factory-arch-metrics): %v", err)
	}
	if decoded != doc {
		t.Fatalf("ShowJSON(factory-arch-metrics) = %+v, want %+v", decoded, doc)
	}
}

func TestTaxYearPositionGuide(t *testing.T) {
	doc, err := Read("tax-year-position", false)
	if err != nil {
		t.Fatalf("Read(tax-year-position, false) failed: %v", err)
	}
	wantTitle := "Tax-year financial position and private-business K-1 evidence"
	if doc.Kind != "guide" || doc.Topic != "tax-year-position" || doc.Title != wantTitle {
		t.Fatalf("Read(tax-year-position, false) metadata = %+v, want kind=guide topic=tax-year-position title=%q", doc, wantTitle)
	}
	if strings.TrimSpace(doc.Markdown) == "" {
		t.Fatal("Read(tax-year-position, false) returned empty markdown")
	}
	if strings.Contains(doc.Markdown, "\r") || strings.HasPrefix(doc.Markdown, "\xef\xbb\xbf") {
		t.Fatal("tax-year-position.md must use LF endings without BOM")
	}

	requiredTokens := []string{
		"save-tax-year-position",
		"save-private-business-k1",
		"project-tax-year-position",
		"useTaxYearPosition",
		"household-deadlines",
		"household-opportunity-brief",
		"023.sql",
		"024.sql",
		"recorded_target_unknown",
		"state_tax_liability_unsupported",
	}
	for _, tok := range requiredTokens {
		if !strings.Contains(doc.Markdown, tok) {
			t.Fatalf("tax-year-position.md missing required token %q", tok)
		}
	}

	matches, err := Search("project-tax-year-position", false)
	if err != nil {
		t.Fatalf("Search(project-tax-year-position, false) failed: %v", err)
	}
	found := false
	for _, g := range matches {
		if g.Topic == "tax-year-position" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Search(project-tax-year-position, false) missing tax-year-position: %+v", matches)
	}

	var plain bytes.Buffer
	if err := Show([]string{"tax-year-position"}, &plain); err != nil {
		t.Fatalf("Show([tax-year-position]) failed: %v", err)
	}
	if plain.String() != doc.Markdown {
		t.Fatal("plain Show(tax-year-position) differs from Read Markdown")
	}

	var rawJSON bytes.Buffer
	if err := ShowJSON([]string{"tax-year-position"}, &rawJSON); err != nil {
		t.Fatalf("ShowJSON([tax-year-position]) failed: %v", err)
	}
	var decoded GuideDocument
	if err := json.Unmarshal(rawJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal ShowJSON(tax-year-position): %v", err)
	}
	if decoded != doc {
		t.Fatalf("ShowJSON(tax-year-position) = %+v, want %+v", decoded, doc)
	}
}

func TestHouseholdReconciliationWalkthrough(t *testing.T) {
	doc, err := Read("household-reconciliation", true)
	if err != nil {
		t.Fatalf("Read(household-reconciliation, true) failed: %v", err)
	}
	wantTitle := "Reconcile a whole household, verify 10-state completeness, and close with the 7th gate offline"
	if doc.Kind != "example" || doc.Topic != "household-reconciliation" || doc.Title != wantTitle {
		t.Fatalf("Read(household-reconciliation, true) metadata = %+v, want kind=example topic=household-reconciliation title=%q", doc, wantTitle)
	}
	if strings.TrimSpace(doc.Markdown) == "" {
		t.Fatal("Read(household-reconciliation, true) returned empty markdown")
	}
	if strings.Contains(doc.Markdown, "\r") || strings.HasPrefix(doc.Markdown, "\xef\xbb\xbf") {
		t.Fatal("household-reconciliation.md must use LF endings without BOM")
	}

	requiredTokens := []string{
		"assess-financial-completeness",
		"preview-household-reconciliation",
		"reconcile-household",
		"requireFinancialCompleteness",
		"financial_completeness",
		"missing_coverage",
		"complete_reconciled",
		"closedMonthsProtected",
		"write_not_permitted",
	}
	for _, tok := range requiredTokens {
		if !strings.Contains(doc.Markdown, tok) {
			t.Fatalf("household-reconciliation.md missing required token %q", tok)
		}
	}

	var plain bytes.Buffer
	if err := Show([]string{"example", "household-reconciliation"}, &plain); err != nil {
		t.Fatalf("Show([example household-reconciliation]) failed: %v", err)
	}
	if plain.String() != doc.Markdown {
		t.Fatal("plain Show(example household-reconciliation) differs from Read Markdown")
	}

	var rawJSON bytes.Buffer
	if err := ShowJSON([]string{"example", "household-reconciliation"}, &rawJSON); err != nil {
		t.Fatalf("ShowJSON([example household-reconciliation]) failed: %v", err)
	}
	var decoded GuideDocument
	if err := json.Unmarshal(rawJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal ShowJSON(example household-reconciliation): %v", err)
	}
	if decoded != doc {
		t.Fatalf("ShowJSON(example household-reconciliation) = %+v, want %+v", decoded, doc)
	}
}

func TestFieldLevelEvidenceIntakeWalkthrough(t *testing.T) {
	doc, err := Read("field-level-evidence-intake", true)
	if err != nil {
		t.Fatalf("Read(field-level-evidence-intake, true) failed: %v", err)
	}
	wantTitle := "Track field-level financial evidence, resolve conflicts, and intake document extractions offline"
	if doc.Kind != "example" || doc.Topic != "field-level-evidence-intake" || doc.Title != wantTitle {
		t.Fatalf("Read(field-level-evidence-intake, true) metadata = %+v, want kind=example topic=field-level-evidence-intake title=%q", doc, wantTitle)
	}
	if strings.TrimSpace(doc.Markdown) == "" {
		t.Fatal("Read(field-level-evidence-intake, true) returned empty markdown")
	}
	if strings.Contains(doc.Markdown, "\r") || strings.HasPrefix(doc.Markdown, "\xef\xbb\xbf") {
		t.Fatal("field-level-evidence-intake.md must use LF endings without BOM")
	}

	requiredTokens := []string{
		"save-evidence-ref",
		"verify-evidence-ref",
		"assess-evidence-conflicts",
		"resolve-evidence-conflict",
		"intake-document-extraction",
		"discover-missing-evidence",
		"unverified_extraction",
		"authority_resolvable",
		"source_document_changed",
		"write_not_permitted",
	}
	for _, tok := range requiredTokens {
		if !strings.Contains(doc.Markdown, tok) {
			t.Fatalf("field-level-evidence-intake.md missing required token %q", tok)
		}
	}

	var plain bytes.Buffer
	if err := Show([]string{"example", "field-level-evidence-intake"}, &plain); err != nil {
		t.Fatalf("Show([example field-level-evidence-intake]) failed: %v", err)
	}
	if plain.String() != doc.Markdown {
		t.Fatal("plain Show(example field-level-evidence-intake) differs from Read Markdown")
	}

	var rawJSON bytes.Buffer
	if err := ShowJSON([]string{"example", "field-level-evidence-intake"}, &rawJSON); err != nil {
		t.Fatalf("ShowJSON([example field-level-evidence-intake]) failed: %v", err)
	}
	var decoded GuideDocument
	if err := json.Unmarshal(rawJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal ShowJSON(example field-level-evidence-intake): %v", err)
	}
	if decoded != doc {
		t.Fatalf("ShowJSON(example field-level-evidence-intake) = %+v, want %+v", decoded, doc)
	}
}
