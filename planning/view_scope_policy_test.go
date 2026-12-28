package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestVisibilityPolicyStrictParserRejections(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantPtr string
	}{
		{
			name:    "missing schemaVersion",
			raw:     `{"baseScope":"cpa"}`,
			wantPtr: "/schemaVersion",
		},
		{
			name:    "wrong schemaVersion zero",
			raw:     `{"schemaVersion":0}`,
			wantPtr: "/schemaVersion",
		},
		{
			name:    "wrong schemaVersion two",
			raw:     `{"schemaVersion":2}`,
			wantPtr: "/schemaVersion",
		},
		{
			name:    "unknown top-level key",
			raw:     `{"schemaVersion":1,"unknownKey":true}`,
			wantPtr: "/unknownKey",
		},
		{
			name:    "duplicate top-level key",
			raw:     `{"schemaVersion":1,"baseScope":"cpa","baseScope":"spouse"}`,
			wantPtr: "/baseScope",
		},
		{
			name:    "explicit null baseScope",
			raw:     `{"schemaVersion":1,"baseScope":null}`,
			wantPtr: "/baseScope",
		},
		{
			name:    "output-only custom baseScope rejected",
			raw:     `{"schemaVersion":1,"baseScope":"custom"}`,
			wantPtr: "/baseScope",
		},
		{
			name:    "uppercase baseScope rejected",
			raw:     `{"schemaVersion":1,"baseScope":"CPA"}`,
			wantPtr: "/baseScope",
		},
		{
			name:    "unknown allowDomains token",
			raw:     `{"schemaVersion":1,"allowDomains":["document-ref","bogus-domain"]}`,
			wantPtr: "/allowDomains/1",
		},
		{
			name:    "unknown denyDomains token",
			raw:     `{"schemaVersion":1,"denyDomains":["not-a-domain"]}`,
			wantPtr: "/denyDomains/0",
		},
		{
			name:    "duplicate allowDomains token",
			raw:     `{"schemaVersion":1,"allowDomains":["quote","quote"]}`,
			wantPtr: "/allowDomains/1",
		},
		{
			name:    "null element in allowDomains",
			raw:     `{"schemaVersion":1,"allowDomains":[null]}`,
			wantPtr: "/allowDomains/0",
		},
		{
			name:    "unknown allowFieldGroups token",
			raw:     `{"schemaVersion":1,"allowFieldGroups":["document_uri","bogus_field"]}`,
			wantPtr: "/allowFieldGroups/1",
		},
		{
			name:    "unknown denyFieldGroups token",
			raw:     `{"schemaVersion":1,"denyFieldGroups":["bad_group"]}`,
			wantPtr: "/denyFieldGroups/0",
		},
		{
			name:    "unknown graphNodeKinds token",
			raw:     `{"schemaVersion":1,"allowGraphNodeKinds":["entity","alien"]}`,
			wantPtr: "/allowGraphNodeKinds/1",
		},
		{
			name:    "unknown graphEdgeKinds token",
			raw:     `{"schemaVersion":1,"denyGraphEdgeKinds":["telepathy"]}`,
			wantPtr: "/denyGraphEdgeKinds/0",
		},
		{
			name:    "unknown healthFlagCategories token",
			raw:     `{"schemaVersion":1,"allowHealthFlagCategories":["documents","bogus"]}`,
			wantPtr: "/allowHealthFlagCategories/1",
		},
		{
			name:    "unknown documentKinds token",
			raw:     `{"schemaVersion":1,"allowDocumentKinds":["1040","not_a_doc"]}`,
			wantPtr: "/allowDocumentKinds/1",
		},
		{
			name:    "null in documentKinds",
			raw:     `{"schemaVersion":1,"denyDocumentKinds":[null]}`,
			wantPtr: "/denyDocumentKinds/0",
		},
		{
			name:    "unknown estateInstrumentKinds token",
			raw:     `{"schemaVersion":1,"allowEstateInstrumentKinds":["will","scroll"]}`,
			wantPtr: "/allowEstateInstrumentKinds/1",
		},
		{
			name:    "unknown advisorRoles token",
			raw:     `{"schemaVersion":1,"denyAdvisorRoles":["wizard"]}`,
			wantPtr: "/denyAdvisorRoles/0",
		},
		{
			name:    "unknown decisionCategories token",
			raw:     `{"schemaVersion":1,"allowDecisionCategories":["tax","gambling"]}`,
			wantPtr: "/allowDecisionCategories/1",
		},
		{
			name:    "unknown otherAssetKinds token",
			raw:     `{"schemaVersion":1,"denyOtherAssetKinds":["spaceship"]}`,
			wantPtr: "/denyOtherAssetKinds/0",
		},
		{
			name:    "invalid allowAssetRefs token",
			raw:     `{"schemaVersion":1,"allowAssetRefs":["account:good","badref"]}`,
			wantPtr: "/allowAssetRefs/1",
		},
		{
			name:    "non-canonical percent encoding in denyAssetRefs",
			raw:     `{"schemaVersion":1,"denyAssetRefs":["account:%61"]}`,
			wantPtr: "/denyAssetRefs/0",
		},
		{
			name:    "empty taxYears array rejected",
			raw:     `{"schemaVersion":1,"taxYears":[]}`,
			wantPtr: "/taxYears",
		},
		{
			name:    "taxYears below 1900 rejected",
			raw:     `{"schemaVersion":1,"taxYears":[2026,1899]}`,
			wantPtr: "/taxYears/1",
		},
		{
			name:    "taxYears above 2199 rejected",
			raw:     `{"schemaVersion":1,"taxYears":[2200]}`,
			wantPtr: "/taxYears/0",
		},
		{
			name:    "taxYears non-integer float rejected",
			raw:     `{"schemaVersion":1,"taxYears":[2026.5]}`,
			wantPtr: "/taxYears/0",
		},
		{
			name:    "taxYears null element rejected",
			raw:     `{"schemaVersion":1,"taxYears":[null]}`,
			wantPtr: "/taxYears/0",
		},
		{
			name:    "empty effectiveRange object rejected",
			raw:     `{"schemaVersion":1,"effectiveRange":{}}`,
			wantPtr: "/effectiveRange",
		},
		{
			name:    "unknown key inside effectiveRange rejected",
			raw:     `{"schemaVersion":1,"effectiveRange":{"from":"2026-01-01","extra":"x"}}`,
			wantPtr: "/effectiveRange/extra",
		},
		{
			name:    "blank from in effectiveRange rejected",
			raw:     `{"schemaVersion":1,"effectiveRange":{"from":""}}`,
			wantPtr: "/effectiveRange/from",
		},
		{
			name:    "invalid calendar date in effectiveRange until rejected",
			raw:     `{"schemaVersion":1,"effectiveRange":{"until":"2026-02-30"}}`,
			wantPtr: "/effectiveRange/until",
		},
		{
			name:    "inverted civil date effectiveRange rejected",
			raw:     `{"schemaVersion":1,"effectiveRange":{"from":"2026-06-16","until":"2026-06-15"}}`,
			wantPtr: "/effectiveRange",
		},
		{
			name:    "inverted RFC3339 effectiveRange rejected",
			raw:     `{"schemaVersion":1,"effectiveRange":{"from":"2026-06-15T12:00:01Z","until":"2026-06-15T12:00:00Z"}}`,
			wantPtr: "/effectiveRange",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := planning.ParseVisibilityPolicyJSON([]byte(tc.raw))
			assertViewScopeInvalidPointer(t, err, tc.wantPtr)
		})
	}

	// Non-object / empty / trailing JSON rejected fail closed.
	for _, bad := range []string{"", "[]", "null", `"full"`, `{"schemaVersion":1}{}`} {
		if _, err := planning.ParseVisibilityPolicyJSON([]byte(bad)); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("ParseVisibilityPolicyJSON(%q) err = %v, want ErrInvalidInput", bad, err)
		}
	}

	// Direct Go struct validation catches invalid fields with exact RFC 6901 pointers.
	emptyTaxYearsPolicy := planning.VisibilityPolicy{
		SchemaVersion: 1,
		BaseScope:     planning.ViewScopeFull,
		TaxYears:      []int{},
	}
	_, err := planning.CompileVisibilityPolicy(emptyTaxYearsPolicy)
	assertViewScopeInvalidPointer(t, err, "/taxYears")

	// Go-to-JSON-to-parser regression: marshaling explicit empty TaxYears: []int{}
	// must NOT omit taxYears and turn a rejected policy into unrestricted full visibility.
	encodedEmptyTaxYears, err := json.Marshal(emptyTaxYearsPolicy)
	if err != nil {
		t.Fatalf("Marshal(emptyTaxYearsPolicy): %v", err)
	}
	if !strings.Contains(string(encodedEmptyTaxYears), `"taxYears":[]`) {
		t.Fatalf("Marshal(emptyTaxYearsPolicy) dropped empty taxYears: %s", encodedEmptyTaxYears)
	}
	_, err = planning.ParseVisibilityPolicyJSON(encodedEmptyTaxYears)
	assertViewScopeInvalidPointer(t, err, "/taxYears")
	emptyTaxYearsFile := filepath.Join(t.TempDir(), "empty-tax-years.json")
	if err := os.WriteFile(emptyTaxYearsFile, encodedEmptyTaxYears, 0o600); err != nil {
		t.Fatalf("write empty-tax-years.json: %v", err)
	}
	_, err = planning.ParseVisibilityPolicyFile(emptyTaxYearsFile)
	assertViewScopeInvalidPointer(t, err, "/taxYears")

	// Nil TaxYears remains omitted on JSON marshal and parses as unrestricted.
	nilTaxYearsPolicy := planning.VisibilityPolicy{
		SchemaVersion: 1,
		BaseScope:     planning.ViewScopeFull,
		TaxYears:      nil,
	}
	encodedNilTaxYears, err := json.Marshal(nilTaxYearsPolicy)
	if err != nil {
		t.Fatalf("Marshal(nilTaxYearsPolicy): %v", err)
	}
	if strings.Contains(string(encodedNilTaxYears), "taxYears") {
		t.Fatalf("Marshal(nilTaxYearsPolicy) unexpectedly emitted taxYears: %s", encodedNilTaxYears)
	}
	parsedNilTaxYears, err := planning.ParseVisibilityPolicyJSON(encodedNilTaxYears)
	if err != nil {
		t.Fatalf("ParseVisibilityPolicyJSON(nilTaxYears): %v", err)
	}
	compiledNilTaxYears, err := planning.CompileVisibilityPolicy(parsedNilTaxYears)
	if err != nil || compiledNilTaxYears.HasTaxYearFilter() || !compiledNilTaxYears.IsFull() {
		t.Fatalf("nilTaxYears round-trip unexpected: full=%v taxFilter=%v err=%v", compiledNilTaxYears.IsFull(), compiledNilTaxYears.HasTaxYearFilter(), err)
	}

	_, err = planning.CompileVisibilityPolicy(planning.VisibilityPolicy{
		SchemaVersion:  1,
		EffectiveRange: &planning.VisibilityEffectiveRange{From: "2026-07-01", Until: "2026-06-01"},
	})
	assertViewScopeInvalidPointer(t, err, "/effectiveRange")

	// Simultaneous viewScope + visibilityPolicy fails closed at /visibilityPolicy.
	validPolicy := planning.VisibilityPolicy{SchemaVersion: 1, BaseScope: planning.ViewScopeCPA}
	_, err = planning.ResolveRequestVisibilityPolicy(planning.ViewScopeCPA, &validPolicy, planning.ViewScopeFull)
	assertViewScopeInvalidPointer(t, err, "/visibilityPolicy")

	// Nested policy error via ResolveRequestVisibilityPolicy prefixes /visibilityPolicy.
	badPolicy := planning.VisibilityPolicy{SchemaVersion: 1, AllowDomains: []string{"bogus"}}
	_, err = planning.ResolveRequestVisibilityPolicy("", &badPolicy, planning.ViewScopeFull)
	assertViewScopeInvalidPointer(t, err, "/visibilityPolicy/allowDomains/0")

	// Omitted both viewScope and visibilityPolicy resolves to defaultScope.
	resolved, err := planning.ResolveRequestVisibilityPolicy("", nil, planning.ViewScopeExecutor)
	if err != nil {
		t.Fatalf("ResolveRequestVisibilityPolicy default: %v", err)
	}
	if preset, ok := resolved.PresetScope(); !ok || preset != planning.ViewScopeExecutor {
		t.Fatalf("resolved preset = (%q, %v), want (executor, true)", preset, ok)
	}
}

func TestVisibilityPolicyBoundedFileLoader(t *testing.T) {
	dir := t.TempDir()

	// 1. Valid file loads cleanly.
	validPath := filepath.Join(dir, "valid-policy.json")
	validJSON := `{"schemaVersion":1,"baseScope":"cpa","taxYears":[2026],"denyDomains":["hsa-receipt"]}`
	if err := os.WriteFile(validPath, []byte(validJSON), 0o600); err != nil {
		t.Fatalf("write valid policy: %v", err)
	}
	pol, err := planning.ParseVisibilityPolicyFile(validPath)
	if err != nil {
		t.Fatalf("ParseVisibilityPolicyFile(valid): %v", err)
	}
	if pol.BaseScope != planning.ViewScopeCPA || !reflect.DeepEqual(pol.TaxYears, []int{2026}) {
		t.Fatalf("parsed policy mismatch: %+v", pol)
	}

	// 2. Missing file fails closed with ErrInvalidInput (never falls back to full).
	if _, err := planning.ParseVisibilityPolicyFile(filepath.Join(dir, "does-not-exist.json")); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("missing file err = %v, want ErrInvalidInput", err)
	}

	// 3. Empty path fails closed.
	if _, err := planning.ParseVisibilityPolicyFile("   "); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("blank path err = %v, want ErrInvalidInput", err)
	}

	// 4. Directory path fails closed.
	if _, err := planning.ParseVisibilityPolicyFile(dir); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("directory path err = %v, want ErrInvalidInput", err)
	}

	// 5. Malformed JSON fails closed.
	badPath := filepath.Join(dir, "malformed.json")
	if err := os.WriteFile(badPath, []byte(`{"schemaVersion":1,"unknown":1}`), 0o600); err != nil {
		t.Fatalf("write malformed: %v", err)
	}
	_, err = planning.ParseVisibilityPolicyFile(badPath)
	assertViewScopeInvalidPointer(t, err, "/unknown")

	// 6. Oversized file (> 64 KiB) fails closed.
	if planning.MaxVisibilityPolicyFileBytes != 64<<10 {
		t.Fatalf("MaxVisibilityPolicyFileBytes = %d, want %d", planning.MaxVisibilityPolicyFileBytes, 64<<10)
	}
	oversizedPath := filepath.Join(dir, "oversized.json")
	padding := strings.Repeat(" ", planning.MaxVisibilityPolicyFileBytes)
	oversized := []byte(`{"schemaVersion":1}` + padding)
	if len(oversized) <= planning.MaxVisibilityPolicyFileBytes {
		t.Fatalf("test fixture not oversized: %d", len(oversized))
	}
	if err := os.WriteFile(oversizedPath, oversized, 0o600); err != nil {
		t.Fatalf("write oversized: %v", err)
	}
	if _, err := planning.ParseVisibilityPolicyFile(oversizedPath); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("oversized file err = %v, want ErrInvalidInput", err)
	}

	// 7. Exact 64 KiB boundary valid file succeeds.
	exactPath := filepath.Join(dir, "exact-64k.json")
	core := `{"schemaVersion":1,"baseScope":"cpa"}`
	exact := []byte(core + strings.Repeat(" ", planning.MaxVisibilityPolicyFileBytes-len(core)))
	if len(exact) != planning.MaxVisibilityPolicyFileBytes {
		t.Fatalf("exact fixture len = %d, want %d", len(exact), planning.MaxVisibilityPolicyFileBytes)
	}
	if err := os.WriteFile(exactPath, exact, 0o600); err != nil {
		t.Fatalf("write exact 64k: %v", err)
	}
	if _, err := planning.ParseVisibilityPolicyFile(exactPath); err != nil {
		t.Fatalf("exact 64 KiB file failed unexpectedly: %v", err)
	}
}

func TestVisibilityPolicyPrecedenceAndCanonicalDigest(t *testing.T) {
	// 1. Omitted baseScope starts deny-all (never full).
	denyAll, err := planning.CompileVisibilityPolicy(planning.VisibilityPolicy{SchemaVersion: 1})
	if err != nil {
		t.Fatalf("compile deny-all: %v", err)
	}
	if denyAll.IsFull() || !denyAll.IsRestricted() {
		t.Fatalf("omitted baseScope must be restricted, not full")
	}
	for _, d := range planning.AllVisibilityDomains() {
		if denyAll.AllowsDomain(d) {
			t.Fatalf("deny-all allowed domain %q", d)
		}
	}
	for _, fg := range planning.AllVisibilityFieldGroups() {
		if denyAll.AllowsFieldGroup(fg) {
			t.Fatalf("deny-all allowed field group %q", fg)
		}
	}
	if denyAll.AllowsGraphNodeKind(planning.GraphNodeEntity) ||
		denyAll.AllowsGraphEdgeKind(planning.GraphEdgeOwnership) ||
		denyAll.AllowsHealthFlagCategory(planning.GraphFlagCategoryDocuments) ||
		denyAll.AllowsDocumentRef(planning.DocumentKind1040, "") ||
		denyAll.AllowsEstateInstrument(planning.EstateInstrumentWill) ||
		denyAll.AllowsAdvisorContact(planning.AdvisorRoleCPA) ||
		denyAll.AllowsDecisionRecord(planning.DecisionCategoryTax) ||
		denyAll.AllowsOtherAsset(planning.OtherAssetVehicle) {
		t.Fatalf("deny-all allowed a record kind")
	}

	// 2. deny* strictly overrides allow* and baseScope.
	overridePol, err := planning.CompileVisibilityPolicy(planning.VisibilityPolicy{
		SchemaVersion:             1,
		BaseScope:                 planning.ViewScopeFull,
		AllowDomains:              []string{"hsa-receipt", "quote"},
		DenyDomains:               []string{"hsa-receipt", "quote"},
		AllowFieldGroups:          []planning.VisibilityFieldGroup{planning.VisibilityFieldDocumentURI},
		DenyFieldGroups:           []planning.VisibilityFieldGroup{planning.VisibilityFieldDocumentURI},
		AllowDocumentKinds:        []planning.DocumentKind{planning.DocumentKind1040},
		DenyDocumentKinds:         []planning.DocumentKind{planning.DocumentKind1040},
		AllowAssetRefs:            []planning.AssetRef{"account:acct-1", "account:acct-2", "doc:d1"},
		DenyAssetRefs:             []planning.AssetRef{"account:acct-2", "doc:d1", "doc:d2"},
		AllowGraphNodeKinds:       []planning.GraphNodeKind{planning.GraphNodeAccount},
		DenyGraphNodeKinds:        []planning.GraphNodeKind{planning.GraphNodeAccount},
		AllowGraphEdgeKinds:       []planning.GraphEdgeKind{planning.GraphEdgeOwnership},
		DenyGraphEdgeKinds:        []planning.GraphEdgeKind{planning.GraphEdgeOwnership},
		AllowHealthFlagCategories: []planning.GraphHealthFlagCategory{planning.GraphFlagCategoryCoverage},
		DenyHealthFlagCategories:  []planning.GraphHealthFlagCategory{planning.GraphFlagCategoryCoverage},
	})
	if err != nil {
		t.Fatalf("compile overridePol: %v", err)
	}
	if overridePol.AllowsDomain("hsa-receipt") || overridePol.AllowsDomain("quote") {
		t.Fatalf("denyDomains failed to override allowDomains/baseScope")
	}
	if overridePol.AllowsFieldGroup(planning.VisibilityFieldDocumentURI) {
		t.Fatalf("denyFieldGroups failed to override allowFieldGroups/baseScope")
	}
	if overridePol.AllowsDocumentRef(planning.DocumentKind1040, "") {
		t.Fatalf("denyDocumentKinds failed to override allowDocumentKinds/baseScope")
	}
	if overridePol.AllowsGraphNodeKind(planning.GraphNodeAccount) ||
		overridePol.AllowsGraphEdgeKind(planning.GraphEdgeOwnership) ||
		overridePol.AllowsHealthFlagCategory(planning.GraphFlagCategoryCoverage) {
		t.Fatalf("deny kind lists failed to override allow/baseScope")
	}
	if !overridePol.AllowsAssetRef("account:acct-1") || overridePol.AllowsAssetRef("account:acct-2") || overridePol.AllowsAssetRef("doc:d1") {
		t.Fatalf("denyAssetRefs failed to override allowAssetRefs")
	}
	if !overridePol.IsDocumentRefExplicitlyDenied("doc:d1") || !overridePol.IsDocumentRefExplicitlyDenied("doc:d2") {
		t.Fatalf("explicit doc:* denials not retained in allowlist mode")
	}

	// 3. Canonical PolicyDigest is lowercase 64-hex and invariant to slice/key permutations and timezone offsets.
	rawA := `{
		"schemaVersion": 1,
		"baseScope": "cpa",
		"allowDomains": ["insurance-policy", "baseline-plan"],
		"denyDomains": ["quote", "hsa-receipt"],
		"allowAssetRefs": ["account:acct-b", "entity:alex", "account:acct-a"],
		"denyAssetRefs": ["account:acct-b", "doc:d-2", "doc:d-1"],
		"taxYears": [2026, 2025, 2026],
		"effectiveRange": {"from": "2026-01-01T00:00:00Z", "until": "2026-12-31"}
	}`
	rawB := `{
		"effectiveRange": {"until": "2026-12-31T23:59:59.999999999Z", "from": "2025-12-31T19:00:00-05:00"},
		"taxYears": [2025, 2026],
		"denyAssetRefs": ["doc:d-1", "doc:d-2"],
		"allowAssetRefs": ["entity:alex", "account:acct-a"],
		"denyDomains": ["hsa-receipt", "quote"],
		"allowDomains": ["baseline-plan", "insurance-policy"],
		"baseScope": "cpa",
		"schemaVersion": 1
	}`
	polA, err := planning.ParseVisibilityPolicyJSON([]byte(rawA))
	if err != nil {
		t.Fatalf("parse rawA: %v", err)
	}
	polB, err := planning.ParseVisibilityPolicyJSON([]byte(rawB))
	if err != nil {
		t.Fatalf("parse rawB: %v", err)
	}
	compA, err := planning.CompileVisibilityPolicy(polA)
	if err != nil {
		t.Fatalf("compile A: %v", err)
	}
	compB, err := planning.CompileVisibilityPolicy(polB)
	if err != nil {
		t.Fatalf("compile B: %v", err)
	}
	if len(compA.Digest()) != 64 {
		t.Fatalf("digest len = %d, want 64", len(compA.Digest()))
	}
	if compA.Digest() != compB.Digest() {
		t.Fatalf("equivalent policies produced different digests:\nA=%s\nB=%s", compA.Digest(), compB.Digest())
	}

	// All 6 presets have distinct digests and return caller-owned isolated structs.
	seenDigests := make(map[string]planning.ViewScope, 6)
	for _, scope := range planning.AllViewScopes() {
		cp, err := planning.CompileViewScope(scope)
		if err != nil {
			t.Fatalf("CompileViewScope(%q): %v", scope, err)
		}
		if prev, dup := seenDigests[cp.Digest()]; dup {
			t.Fatalf("preset %q collided digest with %q", scope, prev)
		}
		seenDigests[cp.Digest()] = scope
	}

	// Preset lookup isolation: whole-struct overwrite of one CompileViewScope result
	// must NOT mutate another lookup, future lookups, or legacy ScopeAllows* helpers.
	cpa1, err := planning.CompileViewScope(planning.ViewScopeCPA)
	if err != nil {
		t.Fatalf("CompileViewScope(cpa) #1: %v", err)
	}
	cpa2, err := planning.CompileViewScope(planning.ViewScopeCPA)
	if err != nil {
		t.Fatalf("CompileViewScope(cpa) #2: %v", err)
	}
	fullLookup, err := planning.CompileViewScope(planning.ViewScopeFull)
	if err != nil {
		t.Fatalf("CompileViewScope(full): %v", err)
	}
	if cpa1 == cpa2 {
		t.Fatalf("CompileViewScope(cpa) returned shared pointer address across lookups")
	}
	cpaOrigDigest := cpa2.Digest()
	*cpa1 = *fullLookup
	if cpa2.Digest() != cpaOrigDigest || cpa2.IsFull() {
		t.Fatalf("overwriting cpa1 corrupted existing cpa2 lookup")
	}
	cpa3, err := planning.CompileViewScope(planning.ViewScopeCPA)
	if err != nil {
		t.Fatalf("CompileViewScope(cpa) #3: %v", err)
	}
	if cpa3.Digest() != cpaOrigDigest || cpa3.IsFull() || cpa3.AllowsDomain("insurance-policy") || cpa3.AllowsFieldGroup(planning.VisibilityFieldDocumentURI) {
		t.Fatalf("overwriting cpa1 corrupted subsequent CompileViewScope(cpa) lookups")
	}
	if planning.ScopeAllowsAuditDomain(planning.ViewScopeCPA, "insurance-policy") ||
		planning.ScopeAllowsDocumentURI(planning.ViewScopeCPA) ||
		planning.ScopeAllowsEstateInstrument(planning.ViewScopeCPA, planning.EstateInstrumentWill) {
		t.Fatalf("overwriting cpa1 corrupted legacy ScopeAllows* helpers")
	}
}

func TestVisibilityPolicyLatticeLawsAndCeilingEnforcement(t *testing.T) {
	mustCompile := func(p planning.VisibilityPolicy) *planning.CompiledVisibilityPolicy {
		t.Helper()
		cp, err := planning.CompileVisibilityPolicy(p)
		if err != nil {
			t.Fatalf("CompileVisibilityPolicy(%+v): %v", p, err)
		}
		return cp
	}
	mustPreset := func(s planning.ViewScope) *planning.CompiledVisibilityPolicy {
		t.Helper()
		cp, err := planning.CompileViewScope(s)
		if err != nil {
			t.Fatalf("CompileViewScope(%q): %v", s, err)
		}
		return cp
	}

	full := mustPreset(planning.ViewScopeFull)
	spouse := mustPreset(planning.ViewScopeSpouse)
	cpa := mustPreset(planning.ViewScopeCPA)
	broker := mustPreset(planning.ViewScopeInsuranceBroker)

	// Representative policies spanning all lattice dimensions (allowlist, denylist, taxYears, effectiveRange).
	p1 := mustCompile(planning.VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      planning.ViewScopeCPA,
		AllowAssetRefs: []planning.AssetRef{"entity:alex", "account:a1", "account:a2"},
		DenyAssetRefs:  []planning.AssetRef{"doc:secret-1"},
		TaxYears:       []int{2025, 2026},
		EffectiveRange: &planning.VisibilityEffectiveRange{From: "2025-01-01", Until: "2026-12-31"},
	})
	p2 := mustCompile(planning.VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      planning.ViewScopeSpouse,
		DenyDomains:    []string{"hsa-receipt"},
		DenyAssetRefs:  []planning.AssetRef{"account:a2", "doc:secret-2"},
		TaxYears:       []int{2026, 2027},
		EffectiveRange: &planning.VisibilityEffectiveRange{From: "2026-01-01", Until: "2027-06-30"},
	})
	p3 := mustCompile(planning.VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      planning.ViewScopeExecutor,
		AllowAssetRefs: []planning.AssetRef{"entity:alex", "account:a1"},
		DenyAssetRefs:  []planning.AssetRef{"doc:secret-1", "doc:secret-2"},
		TaxYears:       []int{2026},
		EffectiveRange: &planning.VisibilityEffectiveRange{From: "2026-03-01", Until: "2026-09-30"},
	})
	disjointYears := mustCompile(planning.VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      planning.ViewScopeCPA,
		TaxYears:       []int{2024},
		EffectiveRange: &planning.VisibilityEffectiveRange{From: "2024-01-01", Until: "2024-12-31"},
	})

	samples := []*planning.CompiledVisibilityPolicy{full, spouse, cpa, broker, p1, p2, p3, disjointYears}

	// Reflexivity, idempotence, commutativity, lower-bound, and associativity across all sample pairs/triples.
	for _, a := range samples {
		if !a.IsSubsetOf(a) {
			t.Fatalf("reflexivity violated for %s", a.Digest())
		}
		if !a.IsSubsetOf(full) {
			t.Fatalf("policy %s is not subset of full", a.Digest())
		}
		idem := planning.IntersectVisibilityPolicies(a, a)
		if idem.Digest() != a.Digest() {
			t.Fatalf("idempotence violated: %s != %s", idem.Digest(), a.Digest())
		}
		for _, b := range samples {
			ab := planning.IntersectVisibilityPolicies(a, b)
			ba := planning.IntersectVisibilityPolicies(b, a)
			if ab.Digest() != ba.Digest() {
				t.Fatalf("commutativity violated: %s != %s", ab.Digest(), ba.Digest())
			}
			if !ab.IsSubsetOf(a) || !ab.IsSubsetOf(b) {
				t.Fatalf("lower-bound violated for Intersect(a, b)")
			}
			// Universal meet property: any c <= a and c <= b must satisfy c <= Intersect(a, b).
			for _, c := range samples {
				if c.IsSubsetOf(a) && c.IsSubsetOf(b) && !c.IsSubsetOf(ab) {
					t.Fatalf("universal meet property violated")
				}
			}
		}
	}
	// Associativity on representative triples.
	triples := [][3]*planning.CompiledVisibilityPolicy{
		{p1, p2, p3},
		{spouse, cpa, broker},
		{p1, p2, disjointYears},
		{full, p1, p2},
	}
	for _, tr := range triples {
		lhs := planning.IntersectVisibilityPolicies(planning.IntersectVisibilityPolicies(tr[0], tr[1]), tr[2])
		rhs := planning.IntersectVisibilityPolicies(tr[0], planning.IntersectVisibilityPolicies(tr[1], tr[2]))
		if lhs.Digest() != rhs.Digest() {
			t.Fatalf("associativity violated: %s != %s", lhs.Digest(), rhs.Digest())
		}
	}

	// Disjoint intersection produces empty taxYears and empty effectiveRange that fail closed.
	disjointMeet := planning.IntersectVisibilityPolicies(p1, disjointYears)
	if !disjointMeet.HasTaxYearFilter() || len(disjointMeet.TaxYears()) != 0 || disjointMeet.AllowsTaxYear(2026) || disjointMeet.AllowsTaxYear(2024) {
		t.Fatalf("disjoint taxYears intersection did not collapse to empty")
	}
	if _, _, _, _, empty := disjointMeet.EffectiveRangeBounds(); !empty || disjointMeet.AllowsCivilDate("2026-06-15") || disjointMeet.AllowsTimestamp(time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("disjoint effectiveRange intersection did not collapse to empty")
	}
	if !disjointMeet.IsSubsetOf(p1) || !disjointMeet.IsSubsetOf(disjointYears) {
		t.Fatalf("disjoint intersection must still be subset of both operands")
	}

	// EnforceVisibilityCeiling: widening across EVERY dimension fails with ErrScopeWideningDenied.
	baseCeiling := mustCompile(planning.VisibilityPolicy{
		SchemaVersion:              1,
		AllowDomains:               []string{"document-ref", "hsa-receipt"},
		AllowFieldGroups:           []planning.VisibilityFieldGroup{planning.VisibilityFieldPropertyCostBasis},
		AllowGraphNodeKinds:        []planning.GraphNodeKind{planning.GraphNodeDocument, planning.GraphNodeAccount},
		AllowGraphEdgeKinds:        []planning.GraphEdgeKind{planning.GraphEdgeDocumentProvenance},
		AllowHealthFlagCategories:  []planning.GraphHealthFlagCategory{planning.GraphFlagCategoryDocuments},
		AllowDocumentKinds:         []planning.DocumentKind{planning.DocumentKind1040, planning.DocumentKindW2},
		AllowEstateInstrumentKinds: []planning.EstateInstrumentKind{planning.EstateInstrumentRevocableTrust},
		AllowAdvisorRoles:          []planning.AdvisorRole{planning.AdvisorRoleCPA},
		AllowDecisionCategories:    []planning.DecisionCategory{planning.DecisionCategoryTax},
		AllowOtherAssetKinds:       []planning.OtherAssetKind{planning.OtherAssetVehicle},
		AllowAssetRefs:             []planning.AssetRef{"account:a1", "account:a2"},
		DenyAssetRefs:              []planning.AssetRef{"doc:blocked"},
		TaxYears:                   []int{2025, 2026},
		EffectiveRange:             &planning.VisibilityEffectiveRange{From: "2025-01-01", Until: "2026-12-31"},
	})

	// Valid narrowing succeeds.
	validNarrow := mustCompile(planning.VisibilityPolicy{
		SchemaVersion:              1,
		AllowDomains:               []string{"document-ref"},
		AllowFieldGroups:           []planning.VisibilityFieldGroup{planning.VisibilityFieldPropertyCostBasis},
		AllowGraphNodeKinds:        []planning.GraphNodeKind{planning.GraphNodeDocument},
		AllowGraphEdgeKinds:        []planning.GraphEdgeKind{planning.GraphEdgeDocumentProvenance},
		AllowHealthFlagCategories:  []planning.GraphHealthFlagCategory{planning.GraphFlagCategoryDocuments},
		AllowDocumentKinds:         []planning.DocumentKind{planning.DocumentKind1040},
		AllowEstateInstrumentKinds: []planning.EstateInstrumentKind{planning.EstateInstrumentRevocableTrust},
		AllowAdvisorRoles:          []planning.AdvisorRole{planning.AdvisorRoleCPA},
		AllowDecisionCategories:    []planning.DecisionCategory{planning.DecisionCategoryTax},
		AllowOtherAssetKinds:       []planning.OtherAssetKind{planning.OtherAssetVehicle},
		AllowAssetRefs:             []planning.AssetRef{"account:a1"},
		DenyAssetRefs:              []planning.AssetRef{"doc:blocked"},
		TaxYears:                   []int{2026},
		EffectiveRange:             &planning.VisibilityEffectiveRange{From: "2026-01-01", Until: "2026-06-30"},
	})
	if got, err := planning.EnforceVisibilityCeiling(baseCeiling, validNarrow); err != nil || got != validNarrow {
		t.Fatalf("EnforceVisibilityCeiling(validNarrow) = (%v, %v), want (validNarrow, nil)", got, err)
	}

	// Each single-dimension widening MUST fail with ErrScopeWideningDenied.
	wideningCases := []struct {
		name string
		mod  func(p *planning.VisibilityPolicy)
	}{
		{"domain", func(p *planning.VisibilityPolicy) { p.AllowDomains = append(p.AllowDomains, "quote") }},
		{"fieldGroup", func(p *planning.VisibilityPolicy) {
			p.AllowFieldGroups = append(p.AllowFieldGroups, planning.VisibilityFieldDocumentURI)
		}},
		{"graphNodeKind", func(p *planning.VisibilityPolicy) {
			p.AllowGraphNodeKinds = append(p.AllowGraphNodeKinds, planning.GraphNodePolicy)
		}},
		{"graphEdgeKind", func(p *planning.VisibilityPolicy) {
			p.AllowGraphEdgeKinds = append(p.AllowGraphEdgeKinds, planning.GraphEdgeOwnership)
		}},
		{"healthFlagCategory", func(p *planning.VisibilityPolicy) {
			p.AllowHealthFlagCategories = append(p.AllowHealthFlagCategories, planning.GraphFlagCategoryCoverage)
		}},
		{"documentKind", func(p *planning.VisibilityPolicy) {
			p.AllowDocumentKinds = append(p.AllowDocumentKinds, planning.DocumentKindWill)
		}},
		{"estateInstrumentKind", func(p *planning.VisibilityPolicy) {
			p.AllowEstateInstrumentKinds = append(p.AllowEstateInstrumentKinds, planning.EstateInstrumentWill)
		}},
		{"advisorRole", func(p *planning.VisibilityPolicy) {
			p.AllowAdvisorRoles = append(p.AllowAdvisorRoles, planning.AdvisorRoleInsurance)
		}},
		{"decisionCategory", func(p *planning.VisibilityPolicy) {
			p.AllowDecisionCategories = append(p.AllowDecisionCategories, planning.DecisionCategoryEstate)
		}},
		{"otherAssetKind", func(p *planning.VisibilityPolicy) {
			p.AllowOtherAssetKinds = append(p.AllowOtherAssetKinds, planning.OtherAssetCryptoCustody)
		}},
		{"allowAssetRefs extra ref", func(p *planning.VisibilityPolicy) {
			p.AllowAssetRefs = append(p.AllowAssetRefs, "account:a3")
		}},
		{"allowAssetRefs omitted (widens to denylist mode)", func(p *planning.VisibilityPolicy) {
			p.AllowAssetRefs = nil
		}},
		{"denyAssetRefs drops blocked doc", func(p *planning.VisibilityPolicy) {
			p.DenyAssetRefs = nil
		}},
		{"taxYears extra year", func(p *planning.VisibilityPolicy) {
			p.TaxYears = []int{2026, 2027}
		}},
		{"taxYears omitted (widens to all years)", func(p *planning.VisibilityPolicy) {
			p.TaxYears = nil
		}},
		{"effectiveRange earlier from", func(p *planning.VisibilityPolicy) {
			p.EffectiveRange = &planning.VisibilityEffectiveRange{From: "2024-12-31", Until: "2026-06-30"}
		}},
		{"effectiveRange later until", func(p *planning.VisibilityPolicy) {
			p.EffectiveRange = &planning.VisibilityEffectiveRange{From: "2026-01-01", Until: "2027-01-01"}
		}},
		{"effectiveRange omitted (widens to unbounded)", func(p *planning.VisibilityPolicy) {
			p.EffectiveRange = nil
		}},
	}

	for _, tc := range wideningCases {
		t.Run("widen_"+tc.name, func(t *testing.T) {
			reqPol := planning.VisibilityPolicy{
				SchemaVersion:              1,
				AllowDomains:               []string{"document-ref"},
				AllowFieldGroups:           []planning.VisibilityFieldGroup{planning.VisibilityFieldPropertyCostBasis},
				AllowGraphNodeKinds:        []planning.GraphNodeKind{planning.GraphNodeDocument},
				AllowGraphEdgeKinds:        []planning.GraphEdgeKind{planning.GraphEdgeDocumentProvenance},
				AllowHealthFlagCategories:  []planning.GraphHealthFlagCategory{planning.GraphFlagCategoryDocuments},
				AllowDocumentKinds:         []planning.DocumentKind{planning.DocumentKind1040},
				AllowEstateInstrumentKinds: []planning.EstateInstrumentKind{planning.EstateInstrumentRevocableTrust},
				AllowAdvisorRoles:          []planning.AdvisorRole{planning.AdvisorRoleCPA},
				AllowDecisionCategories:    []planning.DecisionCategory{planning.DecisionCategoryTax},
				AllowOtherAssetKinds:       []planning.OtherAssetKind{planning.OtherAssetVehicle},
				AllowAssetRefs:             []planning.AssetRef{"account:a1"},
				DenyAssetRefs:              []planning.AssetRef{"doc:blocked"},
				TaxYears:                   []int{2026},
				EffectiveRange:             &planning.VisibilityEffectiveRange{From: "2026-01-01", Until: "2026-06-30"},
			}
			tc.mod(&reqPol)
			compiledReq := mustCompile(reqPol)
			if compiledReq.IsSubsetOf(baseCeiling) {
				t.Fatalf("widened policy (%s) unexpectedly satisfied IsSubsetOf", tc.name)
			}
			if _, err := planning.EnforceVisibilityCeiling(baseCeiling, compiledReq); !errors.Is(err, planning.ErrScopeWideningDenied) {
				t.Fatalf("EnforceVisibilityCeiling(%s) err = %v, want ErrScopeWideningDenied", tc.name, err)
			}
		})
	}

	// Denylist ceiling denies account:secret -> denylist request missing account:secret fails, allowlist with account:secret fails.
	denyCeiling := mustCompile(planning.VisibilityPolicy{
		SchemaVersion: 1,
		BaseScope:     planning.ViewScopeFull,
		DenyAssetRefs: []planning.AssetRef{"account:secret"},
	})
	if _, err := planning.EnforceVisibilityCeiling(denyCeiling, full); !errors.Is(err, planning.ErrScopeWideningDenied) {
		t.Fatalf("full against denyCeiling err = %v, want ErrScopeWideningDenied", err)
	}
	allowSecret := mustCompile(planning.VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      planning.ViewScopeCPA,
		AllowAssetRefs: []planning.AssetRef{"account:secret"},
	})
	if _, err := planning.EnforceVisibilityCeiling(denyCeiling, allowSecret); !errors.Is(err, planning.ErrScopeWideningDenied) {
		t.Fatalf("allowSecret against denyCeiling err = %v, want ErrScopeWideningDenied", err)
	}
	allowOther := mustCompile(planning.VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      planning.ViewScopeCPA,
		AllowAssetRefs: []planning.AssetRef{"account:public"},
	})
	if _, err := planning.EnforceVisibilityCeiling(denyCeiling, allowOther); err != nil {
		t.Fatalf("allowOther against denyCeiling unexpected err: %v", err)
	}

	// Nil policies fail closed cleanly, and deny-all intersections satisfy ceiling
	// checks in both operand orders even when the ceiling explicitly denies documents.
	if _, err := planning.EnforceVisibilityCeiling(nil, full); !errors.Is(err, planning.ErrScopeWideningDenied) {
		t.Fatalf("nil ceiling err = %v, want ErrScopeWideningDenied", err)
	}
	if _, err := planning.EnforceVisibilityCeiling(full, nil); !errors.Is(err, planning.ErrScopeWideningDenied) {
		t.Fatalf("nil requested err = %v, want ErrScopeWideningDenied", err)
	}
	cpaDenyDocCeiling := mustCompile(planning.VisibilityPolicy{
		SchemaVersion: 1,
		BaseScope:     planning.ViewScopeCPA,
		DenyAssetRefs: []planning.AssetRef{"doc:secret-tax-doc"},
	})
	allowlistDenyDocCeiling := mustCompile(planning.VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      planning.ViewScopeCPA,
		AllowAssetRefs: []planning.AssetRef{"account:a1"},
		DenyAssetRefs:  []planning.AssetRef{"doc:secret-tax-doc"},
	})
	for _, tc := range []struct {
		name    string
		ceiling *planning.CompiledVisibilityPolicy
	}{
		{"full", full},
		{"cpa_deny_doc", cpaDenyDocCeiling},
		{"allowlist_deny_doc", allowlistDenyDocCeiling},
	} {
		leftNil := planning.IntersectVisibilityPolicies(nil, tc.ceiling)
		rightNil := planning.IntersectVisibilityPolicies(tc.ceiling, nil)
		if leftNil.IsFull() || leftNil.AllowsDomain("document-ref") || rightNil.IsFull() || rightNil.AllowsDomain("document-ref") {
			t.Fatalf("%s: nil intersection did not fail closed", tc.name)
		}
		if leftNil.Digest() != rightNil.Digest() {
			t.Fatalf("%s: Intersect(nil, ceiling) != Intersect(ceiling, nil)", tc.name)
		}
		if !leftNil.IsSubsetOf(tc.ceiling) || !rightNil.IsSubsetOf(tc.ceiling) {
			t.Fatalf("%s: deny-all nil intersection failed IsSubsetOf(ceiling)", tc.name)
		}
		if _, err := planning.EnforceVisibilityCeiling(tc.ceiling, leftNil); err != nil {
			t.Fatalf("%s: EnforceVisibilityCeiling(ceiling, Intersect(nil, ceiling)) err = %v", tc.name, err)
		}
		if _, err := planning.EnforceVisibilityCeiling(tc.ceiling, rightNil); err != nil {
			t.Fatalf("%s: EnforceVisibilityCeiling(ceiling, Intersect(ceiling, nil)) err = %v", tc.name, err)
		}
	}

	// Disjoint allowlists collapse to an empty allowlist that satisfies a doc-denying ceiling
	// and preserves lattice associativity.
	allowA1 := mustCompile(planning.VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      planning.ViewScopeCPA,
		AllowAssetRefs: []planning.AssetRef{"account:a1"},
	})
	allowA2 := mustCompile(planning.VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      planning.ViewScopeCPA,
		AllowAssetRefs: []planning.AssetRef{"account:a2"},
	})
	emptyAllowMeet := planning.IntersectVisibilityPolicies(allowA1, allowA2)
	if !emptyAllowMeet.IsSubsetOf(cpaDenyDocCeiling) {
		t.Fatalf("empty allowlist meet should be subset of cpaDenyDocCeiling")
	}
	if !emptyAllowMeet.IsDocumentRefExplicitlyDenied("doc:secret-tax-doc") {
		t.Fatalf("empty allowlist meet must treat all doc refs as denied")
	}
	assocLHS := planning.IntersectVisibilityPolicies(emptyAllowMeet, cpaDenyDocCeiling)
	assocRHS := planning.IntersectVisibilityPolicies(allowA1, planning.IntersectVisibilityPolicies(allowA2, cpaDenyDocCeiling))
	if assocLHS.Digest() != assocRHS.Digest() {
		t.Fatalf("empty allowlist associativity violated: %s != %s", assocLHS.Digest(), assocRHS.Digest())
	}
}

func TestVisibilityPolicyScopeProjectionMetaAndZeroDenyAssetRefLeakage(t *testing.T) {
	// 1. ViewScopeCustom is output-only: ParseViewScope and ViewScope.UnmarshalJSON reject it; IsRestricted is true.
	if planning.ViewScopeCustom != "custom" {
		t.Fatalf("ViewScopeCustom = %q, want custom", planning.ViewScopeCustom)
	}
	if planning.ViewScopeCustom.IsValid() {
		t.Fatalf("ViewScopeCustom.IsValid() = true, want false")
	}
	if !planning.ViewScopeCustom.IsRestricted() {
		t.Fatalf("ViewScopeCustom.IsRestricted() = false, want true")
	}
	if _, err := planning.ParseViewScope("custom"); err == nil {
		t.Fatalf("ParseViewScope(custom) unexpectedly succeeded")
	} else {
		assertViewScopeInvalidPointer(t, err, "/viewScope")
	}
	var vs planning.ViewScope
	if err := json.Unmarshal([]byte(`"custom"`), &vs); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("ViewScope.UnmarshalJSON(custom) err = %v, want ErrInvalidInput", err)
	}

	// 2. Custom policy with secret denyAssetRefs IDs never echoes raw IDs in PolicyOmittedDomains or JSON.
	const (
		secretAcct = "CANARY_SECRET_IRA_9921"
		secretDoc  = "CANARY_SECRET_TRUST_DOC"
		secretEnt  = "CANARY_PRIVATE_TRUST"
	)
	pol, err := planning.CompileVisibilityPolicy(planning.VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      planning.ViewScopeCPA,
		DenyDomains:    []string{"hsa-receipt"},
		AllowAssetRefs: []planning.AssetRef{"entity:" + secretEnt, "account:acct-visible"},
		DenyAssetRefs:  []planning.AssetRef{"account:" + secretAcct, "doc:" + secretDoc},
		TaxYears:       []int{2026},
		EffectiveRange: &planning.VisibilityEffectiveRange{From: "2026-01-01", Until: "2026-12-31"},
	})
	if err != nil {
		t.Fatalf("compile custom policy: %v", err)
	}
	meta, err := planning.NewScopeProjectionMetaForPolicy(pol)
	if err != nil {
		t.Fatalf("NewScopeProjectionMetaForPolicy: %v", err)
	}
	if err := meta.Validate(); err != nil {
		t.Fatalf("custom meta.Validate(): %v", err)
	}
	if meta.ViewScope != planning.ViewScopeCustom {
		t.Fatalf("meta.ViewScope = %q, want custom", meta.ViewScope)
	}
	if meta.PolicyDigest != pol.Digest() || len(meta.PolicyDigest) != 64 {
		t.Fatalf("meta.PolicyDigest = %q, want %q", meta.PolicyDigest, pol.Digest())
	}
	for _, wantTok := range []string{"hsa-receipt", "asset-ref-subset", "tax-year-window", "effective-date-window"} {
		if !slices.Contains(meta.PolicyOmittedDomains, wantTok) {
			t.Fatalf("PolicyOmittedDomains missing %q: %v", wantTok, meta.PolicyOmittedDomains)
		}
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("Marshal custom meta: %v", err)
	}
	for _, secret := range []string{secretAcct, secretDoc, secretEnt, "acct-visible"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("custom ScopeProjectionMeta leaked asset ref %q: %s", secret, raw)
		}
	}
	// JSON round-trip succeeds for custom ScopeProjectionMeta.
	var decoded planning.ScopeProjectionMeta
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal custom meta: %v", err)
	}
	if !reflect.DeepEqual(decoded, meta) {
		t.Fatalf("custom meta round-trip mismatch:\ngot:  %+v\nwant: %+v", decoded, meta)
	}

	// 3. ScopeProjectionMeta.Validate rejects custom without 64-hex digest and preset with policyDigest.
	missingDigest := planning.ScopeProjectionMeta{
		ViewScope:                   planning.ViewScopeCustom,
		PolicyOmittedDomains:        []string{"asset-ref-subset"},
		AuthorizationBoundaryNotice: planning.ViewScopeAuthorizationBoundaryNotice,
	}
	assertViewScopeInvalidPointer(t, missingDigest.Validate(), "/policyDigest")

	badDigest := missingDigest
	badDigest.PolicyDigest = strings.Repeat("Z", 64)
	assertViewScopeInvalidPointer(t, badDigest.Validate(), "/policyDigest")

	presetWithDigest := planning.ScopeProjectionMeta{
		ViewScope:                   planning.ViewScopeCPA,
		PolicyDigest:                pol.Digest(),
		PolicyOmittedDomains:        planning.ScopePolicyOmittedDomains(planning.ViewScopeCPA),
		AuthorizationBoundaryNotice: planning.ViewScopeAuthorizationBoundaryNotice,
	}
	assertViewScopeInvalidPointer(t, presetWithDigest.Validate(), "/policyDigest")

	// Nil policy fails closed.
	if _, err := planning.NewScopeProjectionMetaForPolicy(nil); err == nil {
		t.Fatalf("NewScopeProjectionMetaForPolicy(nil) succeeded, want error")
	} else {
		assertViewScopeInvalidPointer(t, err, "/visibilityPolicy")
	}
}

func TestVisibilityPolicyRegistryExhaustiveness(t *testing.T) {
	// 1. AllVisibilityDomains == 28 C0 auditLogSources + 4 non-C0 graph/packet domains = 32.
	c0 := planning.AuditLogCoveredDomains()
	nonC0Table := planning.NonAuditDomainScopeDispositionTableForTest()
	allDomains := planning.AllVisibilityDomains()
	if !slices.IsSorted(allDomains) {
		t.Fatalf("AllVisibilityDomains not sorted: %v", allDomains)
	}
	wantNonC0 := []string{"brokerage-lots", "brokerage-trades", "investment-account", "lender-loan"}
	gotNonC0 := make([]string, 0, len(nonC0Table))
	for d := range nonC0Table {
		gotNonC0 = append(gotNonC0, d)
	}
	slices.Sort(gotNonC0)
	if !reflect.DeepEqual(gotNonC0, wantNonC0) {
		t.Fatalf("non-C0 domains = %v, want %v", gotNonC0, wantNonC0)
	}
	wantAll := append(slices.Clone(c0), wantNonC0...)
	slices.Sort(wantAll)
	if !reflect.DeepEqual(allDomains, wantAll) || len(allDomains) != 32 {
		t.Fatalf("AllVisibilityDomains = %v (len=%d), want %v (len=32)", allDomains, len(allDomains), wantAll)
	}

	// 2. AllVisibilityFieldGroups == 21 finite groups with 1:1 coverage in fieldGroupScopeDispositions.
	allFG := planning.AllVisibilityFieldGroups()
	fgTable := planning.FieldGroupScopeDispositionTableForTest()
	if len(allFG) != 21 || len(fgTable) != 21 {
		t.Fatalf("VisibilityFieldGroup count: slice=%d table=%d, want 21", len(allFG), len(fgTable))
	}
	if !slices.IsSorted(allFG) {
		t.Fatalf("AllVisibilityFieldGroups not sorted: %v", allFG)
	}
	for _, fg := range allFG {
		if !fg.IsValid() {
			t.Errorf("VisibilityFieldGroup(%q).IsValid() = false", fg)
		}
		snap, ok := fgTable[fg]
		if !ok {
			t.Errorf("VisibilityFieldGroup %q missing from fieldGroupScopeDispositions", fg)
			continue
		}
		if err := planning.ValidateDocumentID(snap.OmittedToken); err != nil {
			t.Errorf("VisibilityFieldGroup %q invalid omittedToken %q: %v", fg, snap.OmittedToken, err)
		}
		if !snap.Allowed[planning.ViewScopeFull] {
			t.Errorf("VisibilityFieldGroup %q denied under ViewScopeFull", fg)
		}
		for _, scope := range planning.AllViewScopes() {
			cp, err := planning.CompileViewScope(scope)
			if err != nil {
				t.Fatalf("CompileViewScope(%q): %v", scope, err)
			}
			if cp.AllowsFieldGroup(fg) != snap.Allowed[scope] {
				t.Errorf("preset %q fieldGroup %q mismatch: compiled=%v table=%v", scope, fg, cp.AllowsFieldGroup(fg), snap.Allowed[scope])
			}
		}
	}
	// Unknown field group and unknown domain fail closed even on ViewScopeFull.
	full, err := planning.CompileViewScope(planning.ViewScopeFull)
	if err != nil {
		t.Fatalf("CompileViewScope(full): %v", err)
	}
	if full.AllowsFieldGroup("bogus_group") || full.AllowsDomain("bogus-domain") || full.AllowsAuditDomain("investment-account") {
		t.Fatalf("ViewScopeFull failed to reject unknown/non-C0 tokens")
	}
}

func TestVisibilityPolicyRedactionAndCaseF4(t *testing.T) {
	ctx := t.Context()

	// 1. RedactDocumentRefWithPolicy & RedactAdvisorContactWithPolicy.
	const (
		canaryURI   = "file:///vault/CANARY_SECRET_DOC.pdf"
		canaryNotes = "CANARY_SECRET_NOTES"
	)
	doc2026 := planning.DocumentRef{
		ID:            "doc-1099-2026",
		Kind:          planning.DocumentKind1099,
		Title:         "2026 1099-B",
		URI:           canaryURI,
		SHA256:        testDocSHA1,
		EffectiveDate: "2026-02-15",
		TaxYear:       2026,
		LinkedRefs:    []planning.AssetRef{"account:acct-a", "account:acct-b"},
	}
	doc2025 := planning.DocumentRef{
		ID:            "doc-1099-2025",
		Kind:          planning.DocumentKind1099,
		Title:         "2025 1099-B",
		URI:           canaryURI,
		SHA256:        testDocSHA2,
		EffectiveDate: "2025-02-15",
		TaxYear:       2025,
		LinkedRefs:    []planning.AssetRef{"account:acct-a"},
	}
	docNoTaxYear := planning.DocumentRef{
		ID:            "doc-w2-missing-yr",
		Kind:          planning.DocumentKindW2,
		Title:         "W2 missing taxYear",
		URI:           canaryURI,
		SHA256:        testDocSHA3,
		EffectiveDate: "2026-02-01",
		LinkedRefs:    []planning.AssetRef{"account:acct-a"},
	}
	evergreenDeed := planning.DocumentRef{
		ID:            "doc-deed",
		Kind:          planning.DocumentKindDeed,
		Title:         "Home Deed",
		URI:           canaryURI,
		SHA256:        testDocSHA2,
		EffectiveDate: "2026-01-10",
		LinkedRefs:    []planning.AssetRef{"account:acct-a"},
	}
	unlinkedDoc := planning.DocumentRef{
		ID:            "doc-unlinked",
		Kind:          planning.DocumentKind1099,
		Title:         "Unlinked 1099",
		URI:           canaryURI,
		SHA256:        testDocSHA1,
		EffectiveDate: "2026-02-15",
		TaxYear:       2026,
	}
	blockedDoc := planning.DocumentRef{
		ID:            "doc-blocked",
		Kind:          planning.DocumentKind1099,
		Title:         "Blocked 1099",
		URI:           canaryURI,
		SHA256:        testDocSHA1,
		EffectiveDate: "2026-02-15",
		TaxYear:       2026,
		LinkedRefs:    []planning.AssetRef{"account:acct-a"},
	}

	pol, err := planning.CompileVisibilityPolicy(planning.VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      planning.ViewScopeCPA,
		AllowAssetRefs: []planning.AssetRef{"account:acct-a", "doc:doc-unlinked"},
		DenyAssetRefs:  []planning.AssetRef{"doc:doc-blocked"},
		TaxYears:       []int{2026},
		EffectiveRange: &planning.VisibilityEffectiveRange{From: "2026-01-01", Until: "2026-12-31"},
	})
	if err != nil {
		t.Fatalf("compile doc policy: %v", err)
	}
	visible := map[planning.AssetRef]struct{}{
		"account:acct-a": {},
		"account:acct-b": {},
	}

	proj, ok := planning.RedactDocumentRefWithPolicy(doc2026, pol, visible)
	if !ok || proj.URI != "" || !reflect.DeepEqual(proj.LinkedRefs, []planning.AssetRef{"account:acct-a"}) {
		t.Fatalf("doc2026 projection unexpected: (%+v, %v)", proj, ok)
	}
	// Out-of-window tax year rejected.
	if _, ok := planning.RedactDocumentRefWithPolicy(doc2025, pol, visible); ok {
		t.Fatalf("doc2025 should be rejected by taxYears [2026]")
	}
	// Tax-specific doc with missing taxYear fails closed.
	if _, ok := planning.RedactDocumentRefWithPolicy(docNoTaxYear, pol, visible); ok {
		t.Fatalf("tax-specific doc with missing taxYear should fail closed")
	}
	// Evergreen legal doc retained when taxYear==0 and effectiveDate passes effectiveRange.
	if _, ok := planning.RedactDocumentRefWithPolicy(evergreenDeed, pol, visible); !ok {
		t.Fatalf("evergreenDeed within effectiveRange should be allowed")
	}
	// Evergreen legal doc outside effectiveRange rejected.
	oldDeed := evergreenDeed
	oldDeed.EffectiveDate = "2020-05-01"
	if _, ok := planning.RedactDocumentRefWithPolicy(oldDeed, pol, visible); ok {
		t.Fatalf("oldDeed outside effectiveRange should be rejected")
	}
	// Unlinked doc explicitly listed in allowAssetRefs is allowed.
	if _, ok := planning.RedactDocumentRefWithPolicy(unlinkedDoc, pol, visible); !ok {
		t.Fatalf("explicitly allowed unlinked doc should be allowed")
	}
	// Unlinked doc NOT in allowAssetRefs fails closed.
	unlinkedOther := unlinkedDoc
	unlinkedOther.ID = "doc-other-unlinked"
	if _, ok := planning.RedactDocumentRefWithPolicy(unlinkedOther, pol, visible); ok {
		t.Fatalf("unlinked doc not in allowAssetRefs should fail closed")
	}
	// Explicitly denied doc:<id> rejected even when linked to an allowed account!
	if _, ok := planning.RedactDocumentRefWithPolicy(blockedDoc, pol, visible); ok {
		t.Fatalf("blockedDoc in denyAssetRefs must be rejected even when linked to allowed account")
	}
	// Nil policy fails closed.
	if _, ok := planning.RedactDocumentRefWithPolicy(doc2026, nil, visible); ok {
		t.Fatalf("nil policy allowed doc2026")
	}

	// Denied owning domains fail closed even when subtype kind/role is permitted
	// (both explicit denyDomains on full base and omitted baseScope granting only subtype).
	denyDocAndAdvisorDomains, err := planning.CompileVisibilityPolicy(planning.VisibilityPolicy{
		SchemaVersion: 1,
		BaseScope:     planning.ViewScopeFull,
		DenyDomains:   []string{"document-ref", "advisor-contact"},
	})
	if err != nil {
		t.Fatalf("compile denyDocAndAdvisorDomains: %v", err)
	}
	subtypeOnlyPolicy, err := planning.CompileVisibilityPolicy(planning.VisibilityPolicy{
		SchemaVersion:      1,
		AllowDocumentKinds: []planning.DocumentKind{planning.DocumentKind1099},
		AllowAdvisorRoles:  []planning.AdvisorRole{planning.AdvisorRoleCPA},
	})
	if err != nil {
		t.Fatalf("compile subtypeOnlyPolicy: %v", err)
	}
	domainAndSubtypePolicy, err := planning.CompileVisibilityPolicy(planning.VisibilityPolicy{
		SchemaVersion:      1,
		AllowDomains:       []string{"document-ref", "advisor-contact"},
		AllowDocumentKinds: []planning.DocumentKind{planning.DocumentKind1099},
		AllowAdvisorRoles:  []planning.AdvisorRole{planning.AdvisorRoleCPA},
	})
	if err != nil {
		t.Fatalf("compile domainAndSubtypePolicy: %v", err)
	}
	cpaContact := planning.AdvisorContact{
		ID:         "cpa-1",
		Role:       planning.AdvisorRoleCPA,
		Name:       "Pat CPA",
		Notes:      canaryNotes,
		LinkedRefs: []planning.AssetRef{"account:acct-a", "account:acct-b"},
	}
	for _, tc := range []struct {
		name   string
		policy *planning.CompiledVisibilityPolicy
	}{
		{"full_with_denyDomains", denyDocAndAdvisorDomains},
		{"omitted_base_subtype_only", subtypeOnlyPolicy},
	} {
		if _, ok := planning.RedactDocumentRefWithPolicy(doc2026, tc.policy, visible); ok {
			t.Fatalf("%s: RedactDocumentRefWithPolicy unexpectedly allowed doc when document-ref domain is denied", tc.name)
		}
		if _, ok := planning.RedactAdvisorContactWithPolicy(cpaContact, tc.policy, visible); ok {
			t.Fatalf("%s: RedactAdvisorContactWithPolicy unexpectedly allowed contact when advisor-contact domain is denied", tc.name)
		}
	}
	if _, ok := planning.RedactDocumentRefWithPolicy(doc2026, domainAndSubtypePolicy, visible); !ok {
		t.Fatalf("domainAndSubtypePolicy unexpectedly rejected doc2026")
	}
	if _, ok := planning.RedactAdvisorContactWithPolicy(cpaContact, domainAndSubtypePolicy, visible); !ok {
		t.Fatalf("domainAndSubtypePolicy unexpectedly rejected cpaContact")
	}

	// Custom policy explicitly allowing document_uri emits URI; advisor_notes controls Notes.
	polWithURIAndNotes, err := planning.CompileVisibilityPolicy(planning.VisibilityPolicy{
		SchemaVersion:    1,
		BaseScope:        planning.ViewScopeCPA,
		AllowFieldGroups: []planning.VisibilityFieldGroup{planning.VisibilityFieldDocumentURI, planning.VisibilityFieldAdvisorNotes},
	})
	if err != nil {
		t.Fatalf("compile polWithURIAndNotes: %v", err)
	}
	projURI, ok := planning.RedactDocumentRefWithPolicy(doc2026, polWithURIAndNotes, visible)
	if !ok || projURI.URI != canaryURI {
		t.Fatalf("custom policy allowing document_uri dropped URI: (%+v, %v)", projURI, ok)
	}
	projContact, ok := planning.RedactAdvisorContactWithPolicy(cpaContact, polWithURIAndNotes, visible)
	if !ok || projContact.Notes != canaryNotes {
		t.Fatalf("custom policy allowing advisor_notes dropped Notes: (%+v, %v)", projContact, ok)
	}
	// AdvisorContact in allowlist mode with no surviving visible LinkedRef fails closed.
	unlinkedContact := cpaContact
	unlinkedContact.LinkedRefs = []planning.AssetRef{"account:acct-b"}
	if _, ok := planning.RedactAdvisorContactWithPolicy(unlinkedContact, pol, visible); ok {
		t.Fatalf("contact without visible linked ref in allowlist mode should fail closed")
	}
	if _, ok := planning.RedactAdvisorContactWithPolicy(cpaContact, nil, visible); ok {
		t.Fatalf("nil policy allowed advisor contact")
	}

	// 2. Case F-4: RedactForecastReceiptWithPolicy.
	planBytes, err := os.ReadFile(filepath.Join("..", "examples", "plan.json"))
	if err != nil {
		t.Fatalf("read examples/plan.json: %v", err)
	}
	var samplePlan planning.Plan
	if err := json.Unmarshal(planBytes, &samplePlan); err != nil {
		t.Fatalf("unmarshal plan.json: %v", err)
	}
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, err := h.CreateScenario(ctx, "case-f4", samplePlan); err != nil {
		t.Fatalf("CreateScenario: %v", err)
	}
	receipt, err := h.ForecastWithReceipt(ctx, "case-f4", 12)
	if err != nil {
		t.Fatalf("ForecastWithReceipt: %v", err)
	}

	// Case F-4: {baseScope: "full", denyDomains: ["quote"]} is non-full -> Redacted=true, IntegrityDigest cleared!
	fullMinusQuote, err := planning.CompileVisibilityPolicy(planning.VisibilityPolicy{
		SchemaVersion: 1,
		BaseScope:     planning.ViewScopeFull,
		DenyDomains:   []string{"quote"},
	})
	if err != nil {
		t.Fatalf("compile fullMinusQuote: %v", err)
	}
	redF4 := planning.RedactForecastReceiptWithPolicy(receipt, fullMinusQuote)
	if !redF4.Redacted {
		t.Fatalf("Case F-4: fullMinusQuote.Redacted = false, want true")
	}
	if redF4.IntegrityDigest != "" {
		t.Fatalf("Case F-4: IntegrityDigest = %q, want empty", redF4.IntegrityDigest)
	}
	if redF4.OriginalIntegrityDigest != receipt.IntegrityDigest {
		t.Fatalf("Case F-4: OriginalIntegrityDigest = %q, want %q", redF4.OriginalIntegrityDigest, receipt.IntegrityDigest)
	}
	if redF4.ScopeMeta.ViewScope != planning.ViewScopeCustom || redF4.ScopeMeta.PolicyDigest != fullMinusQuote.Digest() {
		t.Fatalf("Case F-4: ScopeMeta = %+v", redF4.ScopeMeta)
	}
	if len(redF4.EffectivePlan) == 0 || len(redF4.Rows) != len(receipt.Rows) {
		t.Fatalf("Case F-4: expected EffectivePlan and Rows when receipt_inputs and receipt_rows are allowed")
	}
	// Replay-rejection safety.
	redF4JSON, err := json.Marshal(redF4)
	if err != nil {
		t.Fatalf("Marshal redF4: %v", err)
	}
	var asReceipt planning.ForecastReceipt
	if err := json.Unmarshal(redF4JSON, &asReceipt); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("Case F-4: redacted JSON unexpectedly unmarshaled as ForecastReceipt: %v", err)
	}

	// Gate receipt_inputs and receipt_rows independently.
	inputsOnly, err := planning.CompileVisibilityPolicy(planning.VisibilityPolicy{
		SchemaVersion:    1,
		AllowFieldGroups: []planning.VisibilityFieldGroup{planning.VisibilityFieldReceiptInputs},
	})
	if err != nil {
		t.Fatalf("compile inputsOnly: %v", err)
	}
	redInputsOnly := planning.RedactForecastReceiptWithPolicy(receipt, inputsOnly)
	if !redInputsOnly.Redacted || redInputsOnly.IntegrityDigest != "" || len(redInputsOnly.EffectivePlan) == 0 || redInputsOnly.Rows != nil || redInputsOnly.Scenario != "" {
		t.Fatalf("inputsOnly redaction mismatch: redacted=%v digest=%q planLen=%d rows=%v scenario=%q",
			redInputsOnly.Redacted, redInputsOnly.IntegrityDigest, len(redInputsOnly.EffectivePlan), redInputsOnly.Rows, redInputsOnly.Scenario)
	}

	rowsOnly, err := planning.CompileVisibilityPolicy(planning.VisibilityPolicy{
		SchemaVersion:    1,
		AllowFieldGroups: []planning.VisibilityFieldGroup{planning.VisibilityFieldReceiptRows},
	})
	if err != nil {
		t.Fatalf("compile rowsOnly: %v", err)
	}
	redRowsOnly := planning.RedactForecastReceiptWithPolicy(receipt, rowsOnly)
	if !redRowsOnly.Redacted || redRowsOnly.IntegrityDigest != "" || redRowsOnly.EffectivePlan != nil || len(redRowsOnly.Rows) != len(receipt.Rows) || redRowsOnly.Scenario != "case-f4" {
		t.Fatalf("rowsOnly redaction mismatch: redacted=%v digest=%q plan=%v rowsLen=%d scenario=%q",
			redRowsOnly.Redacted, redRowsOnly.IntegrityDigest, redRowsOnly.EffectivePlan, len(redRowsOnly.Rows), redRowsOnly.Scenario)
	}

	// Nil policy fails closed to a valid, JSON-serializable metadata-only envelope.
	redNil := planning.RedactForecastReceiptWithPolicy(receipt, nil)
	if !redNil.Redacted || redNil.IntegrityDigest != "" || redNil.OriginalIntegrityDigest != receipt.IntegrityDigest || redNil.EffectivePlan != nil || redNil.Rows != nil {
		t.Fatalf("nil policy receipt redaction did not fail closed: %+v", redNil)
	}
	if err := redNil.ScopeMeta.Validate(); err != nil {
		t.Fatalf("nil policy ScopeMeta.Validate(): %v", err)
	}
	if redNil.ScopeMeta.ViewScope != planning.ViewScopeCustom || len(redNil.ScopeMeta.PolicyDigest) != 64 {
		t.Fatalf("nil policy ScopeMeta unexpected: %+v", redNil.ScopeMeta)
	}
	redNilJSON, err := json.Marshal(redNil)
	if err != nil {
		t.Fatalf("Marshal(RedactForecastReceiptWithPolicy(receipt, nil)): %v", err)
	}
	var roundTripNil planning.RedactedForecastReceipt
	if err := json.Unmarshal(redNilJSON, &roundTripNil); err != nil {
		t.Fatalf("Unmarshal nil-policy redacted receipt: %v", err)
	}
	if !roundTripNil.Redacted || roundTripNil.IntegrityDigest != "" ||
		roundTripNil.OriginalIntegrityDigest != receipt.IntegrityDigest ||
		!reflect.DeepEqual(roundTripNil.ScopeMeta, redNil.ScopeMeta) ||
		!roundTripNil.CalculatedAt.Equal(redNil.CalculatedAt) ||
		roundTripNil.EngineVersion != redNil.EngineVersion ||
		roundTripNil.TaxRulesVersion != redNil.TaxRulesVersion {
		t.Fatalf("nil-policy receipt JSON round-trip mismatch:\ngot:  %+v\nwant: %+v", roundTripNil, redNil)
	}
	var asReceiptFromNil planning.ForecastReceipt
	if err := json.Unmarshal(redNilJSON, &asReceiptFromNil); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("nil-policy redacted receipt unexpectedly unmarshaled as ForecastReceipt: %v", err)
	}

	// 3. SanitizeErrorForPolicy & SanitizeErrorForScope preserve ErrScopeWideningDenied,
	// known request-field RFC 6901 pointers & schema-defined array indices, context errors,
	// and ErrUnsupportedSchemaVersion while truncating dynamic map keys / unknown fields
	// and stripping canaries from both err.Error() and InputPointer(err).
	fullPol, _ := planning.CompileViewScope(planning.ViewScopeFull)
	const secret = "CANARY_DB_KEY_7731"
	const secretPropID = "secret-beach-villa-42"
	rawStorageErr := fmt.Errorf("corrupt %s", secret)
	if got := planning.SanitizeErrorForPolicy(fullPol, rawStorageErr); got != rawStorageErr {
		t.Fatalf("full policy altered error: %v", got)
	}

	pointerCases := []struct {
		name       string
		err        error
		wantPtr    string
		wantHasPtr bool
		forbidden  string
	}{
		{
			name:       "known nested policy field",
			err:        contractjson.At("visibilityPolicy", contractjson.At("taxYears", fmt.Errorf("bad %s", secret))),
			wantPtr:    "/visibilityPolicy/taxYears",
			wantHasPtr: true,
			forbidden:  secret,
		},
		{
			name:       "known schema-defined array index",
			err:        contractjson.At("visibilityPolicy", contractjson.At("allowAssetRefs", contractjson.At("2", fmt.Errorf("bad %s", secret)))),
			wantPtr:    "/visibilityPolicy/allowAssetRefs/2",
			wantHasPtr: true,
			forbidden:  secret,
		},
		{
			name:       "known targetRef keyParts array index",
			err:        contractjson.At("targetRef", contractjson.At("keyParts", contractjson.At("1", fmt.Errorf("bad %s", secret)))),
			wantPtr:    "/targetRef/keyParts/1",
			wantHasPtr: true,
			forbidden:  secret,
		},
		{
			name:       "dynamic map key truncated to safe parent",
			err:        contractjson.At("realEstateMarketValues", contractjson.At(secretPropID, fmt.Errorf("unknown real estate property %q", secretPropID))),
			wantPtr:    "/realEstateMarketValues",
			wantHasPtr: true,
			forbidden:  secretPropID,
		},
		{
			name:       "unknown nested field truncated to safe parent",
			err:        contractjson.At("visibilityPolicy", contractjson.At("secretUnknownField", errors.New("unknown field"))),
			wantPtr:    "/visibilityPolicy",
			wantHasPtr: true,
			forbidden:  "secretUnknownField",
		},
		{
			name:       "non-index segment under array truncated to array parent",
			err:        contractjson.At("visibilityPolicy", contractjson.At("allowAssetRefs", contractjson.At(secretPropID, errors.New("bad")))),
			wantPtr:    "/visibilityPolicy/allowAssetRefs",
			wantHasPtr: true,
			forbidden:  secretPropID,
		},
		{
			name:       "unknown top-level field drops pointer",
			err:        contractjson.At(secretPropID, errors.New("unknown top-level")),
			wantPtr:    "",
			wantHasPtr: false,
			forbidden:  secretPropID,
		},
	}

	for _, p := range []*planning.CompiledVisibilityPolicy{fullMinusQuote, pol, nil} {
		if got := planning.SanitizeErrorForPolicy(p, nil); got != nil {
			t.Fatalf("nil error became %v", got)
		}
		gotStorage := planning.SanitizeErrorForPolicy(p, rawStorageErr)
		if strings.Contains(gotStorage.Error(), secret) {
			t.Fatalf("SanitizeErrorForPolicy leaked secret in storage error: %q", gotStorage.Error())
		}
		gotWiden := planning.SanitizeErrorForPolicy(p, fmt.Errorf("detail %s: %w", secret, planning.ErrScopeWideningDenied))
		if !errors.Is(gotWiden, planning.ErrScopeWideningDenied) || strings.Contains(gotWiden.Error(), secret) {
			t.Fatalf("SanitizeErrorForPolicy widening error = %v", gotWiden)
		}
		for _, pc := range pointerCases {
			got := planning.SanitizeErrorForPolicy(p, pc.err)
			if !errors.Is(got, planning.ErrInvalidInput) {
				t.Fatalf("SanitizeErrorForPolicy(%s) lost ErrInvalidInput: %v", pc.name, got)
			}
			gotPtr, hasPtr := planning.InputPointer(got)
			if hasPtr != pc.wantHasPtr || gotPtr != pc.wantPtr {
				t.Fatalf("SanitizeErrorForPolicy(%s) pointer = (%q, %v), want (%q, %v); err=%v", pc.name, gotPtr, hasPtr, pc.wantPtr, pc.wantHasPtr, got)
			}
			if strings.Contains(got.Error(), pc.forbidden) || strings.Contains(gotPtr, pc.forbidden) {
				t.Fatalf("SanitizeErrorForPolicy(%s) leaked %q in msg=%q ptr=%q", pc.name, pc.forbidden, got.Error(), gotPtr)
			}
		}
		gotCancel := planning.SanitizeErrorForPolicy(p, fmt.Errorf("%s: %w", secret, context.Canceled))
		if !errors.Is(gotCancel, context.Canceled) || strings.Contains(gotCancel.Error(), secret) {
			t.Fatalf("SanitizeErrorForPolicy canceled = %v", gotCancel)
		}
		gotSchema := planning.SanitizeErrorForPolicy(p, fmt.Errorf("%s: %w", secret, planning.ErrUnsupportedSchemaVersion))
		if !errors.Is(gotSchema, planning.ErrUnsupportedSchemaVersion) || strings.Contains(gotSchema.Error(), secret) {
			t.Fatalf("SanitizeErrorForPolicy schema = %v", gotSchema)
		}
	}

	// Verify SanitizeErrorForScope applies the exact same pointer sanitization.
	for _, pc := range pointerCases {
		got := planning.SanitizeErrorForScope(planning.ViewScopeCPA, pc.err)
		if !errors.Is(got, planning.ErrInvalidInput) {
			t.Fatalf("SanitizeErrorForScope(%s) lost ErrInvalidInput: %v", pc.name, got)
		}
		gotPtr, hasPtr := planning.InputPointer(got)
		if hasPtr != pc.wantHasPtr || gotPtr != pc.wantPtr {
			t.Fatalf("SanitizeErrorForScope(%s) pointer = (%q, %v), want (%q, %v); err=%v", pc.name, gotPtr, hasPtr, pc.wantPtr, pc.wantHasPtr, got)
		}
		if strings.Contains(got.Error(), pc.forbidden) || strings.Contains(gotPtr, pc.forbidden) {
			t.Fatalf("SanitizeErrorForScope(%s) leaked %q in msg=%q ptr=%q", pc.name, pc.forbidden, got.Error(), gotPtr)
		}
	}
}

func TestVisibilityPolicySixPresetBitForBitParity(t *testing.T) {
	ctx := t.Context()

	// 1. ScopeProjectionMeta JSON parity for all 6 presets (policyDigest omitted).
	for _, scope := range planning.AllViewScopes() {
		cp, err := planning.CompileViewScope(scope)
		if err != nil {
			t.Fatalf("CompileViewScope(%q): %v", scope, err)
		}
		preset, ok := cp.PresetScope()
		if !ok || preset != scope {
			t.Fatalf("CompileViewScope(%q).PresetScope() = (%q, %v)", scope, preset, ok)
		}
		if (scope == planning.ViewScopeFull) != cp.IsFull() {
			t.Fatalf("CompileViewScope(%q).IsFull() = %v", scope, cp.IsFull())
		}
		wantMeta, err := planning.NewScopeProjectionMeta(scope)
		if err != nil {
			t.Fatalf("NewScopeProjectionMeta(%q): %v", scope, err)
		}
		gotMeta, err := planning.NewScopeProjectionMetaForPolicy(cp)
		if err != nil {
			t.Fatalf("NewScopeProjectionMetaForPolicy(%q): %v", scope, err)
		}
		wantJSON, err := json.Marshal(wantMeta)
		if err != nil {
			t.Fatalf("Marshal wantMeta(%q): %v", scope, err)
		}
		gotJSON, err := json.Marshal(gotMeta)
		if err != nil {
			t.Fatalf("Marshal gotMeta(%q): %v", scope, err)
		}
		if string(gotJSON) != string(wantJSON) {
			t.Fatalf("ScopeProjectionMeta JSON drift for %q:\ngot:  %s\nwant: %s", scope, gotJSON, wantJSON)
		}
		if strings.Contains(string(gotJSON), "policyDigest") {
			t.Fatalf("preset %q JSON unexpectedly emitted policyDigest: %s", scope, gotJSON)
		}
	}

	// 2. RedactDocumentRef / RedactAdvisorContact / RedactForecastReceipt bit-for-bit parity across all 6 presets.
	sampleDoc := planning.DocumentRef{
		ID:            "doc-deed-1",
		Kind:          planning.DocumentKindDeed,
		Title:         "Home Deed",
		URI:           "file:///vault/deed.pdf",
		SHA256:        testDocSHA1,
		EffectiveDate: "2025-05-01",
		LinkedRefs:    []planning.AssetRef{"property:home", "entity:alice"},
	}
	sampleContact := planning.AdvisorContact{
		ID:         "adv-1",
		Role:       planning.AdvisorRoleCPA,
		Name:       "Pat CPA",
		Notes:      "Private note",
		LinkedRefs: []planning.AssetRef{"entity:alice"},
	}
	visible := map[planning.AssetRef]struct{}{"property:home": {}, "entity:alice": {}}

	planBytes, err := os.ReadFile(filepath.Join("..", "examples", "plan.json"))
	if err != nil {
		t.Fatalf("read plan.json: %v", err)
	}
	var samplePlan planning.Plan
	if err := json.Unmarshal(planBytes, &samplePlan); err != nil {
		t.Fatalf("unmarshal plan.json: %v", err)
	}
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, err := h.CreateScenario(ctx, "parity-main", samplePlan); err != nil {
		t.Fatalf("CreateScenario: %v", err)
	}
	receipt, err := h.ForecastWithReceipt(ctx, "parity-main", 6)
	if err != nil {
		t.Fatalf("ForecastWithReceipt: %v", err)
	}

	for _, scope := range planning.AllViewScopes() {
		cp, _ := planning.CompileViewScope(scope)

		d1, ok1 := planning.RedactDocumentRef(sampleDoc, scope, visible)
		d2, ok2 := planning.RedactDocumentRefWithPolicy(sampleDoc, cp, visible)
		if ok1 != ok2 || !reflect.DeepEqual(d1, d2) {
			t.Fatalf("RedactDocumentRef parity mismatch for %q", scope)
		}

		c1, ok1 := planning.RedactAdvisorContact(sampleContact, scope, visible)
		c2, ok2 := planning.RedactAdvisorContactWithPolicy(sampleContact, cp, visible)
		if ok1 != ok2 || !reflect.DeepEqual(c1, c2) {
			t.Fatalf("RedactAdvisorContact parity mismatch for %q", scope)
		}

		r1, err1 := json.Marshal(planning.RedactForecastReceipt(receipt, scope))
		r2, err2 := json.Marshal(planning.RedactForecastReceiptWithPolicy(receipt, cp))
		if err1 != nil || err2 != nil || string(r1) != string(r2) {
			t.Fatalf("RedactForecastReceipt JSON parity mismatch for %q: err1=%v err2=%v", scope, err1, err2)
		}
	}
}
