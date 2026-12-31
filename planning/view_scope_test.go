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

func assertViewScopeInvalidPointer(t *testing.T, err error, wantPtr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ErrInvalidInput at %q, got nil", wantPtr)
	}
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	gotPtr, ok := planning.InputPointer(err)
	if !ok || gotPtr != wantPtr {
		t.Fatalf("InputPointer(err) = (%q, %v), want (%q, true); err=%v", gotPtr, ok, wantPtr, err)
	}
}

func TestViewScopeParseAndJSONValidation(t *testing.T) {
	validScopes := []planning.ViewScope{
		planning.ViewScopeFull,
		planning.ViewScopeSpouse,
		planning.ViewScopeCPA,
		planning.ViewScopeEstateAttorney,
		planning.ViewScopeInsuranceBroker,
		planning.ViewScopeExecutor,
	}
	if !reflect.DeepEqual(planning.AllViewScopes(), validScopes) {
		t.Fatalf("AllViewScopes() = %v, want %v", planning.AllViewScopes(), validScopes)
	}
	// Mutating returned slice must not affect subsequent calls.
	all := planning.AllViewScopes()
	all[0] = "mutated"
	if planning.AllViewScopes()[0] != planning.ViewScopeFull {
		t.Fatalf("AllViewScopes returned shared backing slice")
	}

	for _, want := range validScopes {
		got, err := planning.ParseViewScope(string(want))
		if err != nil {
			t.Fatalf("ParseViewScope(%q) unexpected error: %v", want, err)
		}
		if got != want || !got.IsValid() || got.String() != string(want) {
			t.Fatalf("ParseViewScope(%q) = %q, IsValid=%v", want, got, got.IsValid())
		}
		if (want == planning.ViewScopeFull) == got.IsRestricted() {
			t.Fatalf("ViewScope(%q).IsRestricted() = %v", want, got.IsRestricted())
		}
		raw, err := json.Marshal(want)
		if err != nil {
			t.Fatalf("Marshal(%q): %v", want, err)
		}
		var roundTrip planning.ViewScope
		if err := json.Unmarshal(raw, &roundTrip); err != nil || roundTrip != want {
			t.Fatalf("Unmarshal(%s) = (%q, %v), want (%q, nil)", raw, roundTrip, err, want)
		}
	}

	invalidRaw := []string{
		"",
		" ",
		"  cpa",
		"cpa ",
		" full\n",
		"FULL",
		"CPA",
		"Spouse",
		"Estate_Attorney",
		"estate-attorney",
		"insurance-broker",
		"admin",
		"owner",
		"null",
		"cpa\x00",
	}
	for _, raw := range invalidRaw {
		if _, err := planning.ParseViewScope(raw); err == nil {
			t.Fatalf("ParseViewScope(%q) unexpectedly succeeded", raw)
		} else {
			assertViewScopeInvalidPointer(t, err, "/viewScope")
		}
		if planning.ViewScope(raw).IsValid() {
			t.Fatalf("ViewScope(%q).IsValid() = true, want false", raw)
		}
		if !planning.ViewScope(raw).IsRestricted() {
			t.Fatalf("invalid ViewScope(%q).IsRestricted() = false, want true (fail closed)", raw)
		}
		if _, err := json.Marshal(planning.ViewScope(raw)); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("Marshal(invalid %q) err = %v, want ErrInvalidInput", raw, err)
		}
	}

	// Direct JSON unmarshaling rejects null, non-strings, blank, uppercase, padded, and unknown.
	for _, badJSON := range []string{
		`null`,
		`""`,
		`" "`,
		`"CPA"`,
		`" cpa"`,
		`"admin"`,
		`123`,
		`true`,
		`{}`,
		`[]`,
	} {
		var vs planning.ViewScope
		if err := json.Unmarshal([]byte(badJSON), &vs); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("Unmarshal(%s) err = %v, want ErrInvalidInput", badJSON, err)
		}
	}

	// ResolveViewScope defaults empty string and rejects explicit invalid values.
	resolved, err := planning.ResolveViewScope("", planning.ViewScopeCPA)
	if err != nil || resolved != planning.ViewScopeCPA {
		t.Fatalf("ResolveViewScope('', cpa) = (%q, %v), want (cpa, nil)", resolved, err)
	}
	resolved, err = planning.ResolveViewScope(planning.ViewScopeExecutor, planning.ViewScopeCPA)
	if err != nil || resolved != planning.ViewScopeExecutor {
		t.Fatalf("ResolveViewScope(executor, cpa) = (%q, %v), want (executor, nil)", resolved, err)
	}
	if _, err := planning.ResolveViewScope("BAD", planning.ViewScopeFull); err == nil {
		t.Fatalf("ResolveViewScope(BAD) expected error")
	} else {
		assertViewScopeInvalidPointer(t, err, "/viewScope")
	}
	if _, err := planning.ResolveViewScope("", "BAD"); err == nil {
		t.Fatalf("ResolveViewScope('', BAD) expected error")
	} else {
		assertViewScopeInvalidPointer(t, err, "/viewScope")
	}
}

func TestViewScopeProjectionMetaStaticAndSorted(t *testing.T) {
	const wantNotice = "ViewScope is a deterministic read-only output redaction projection, not caller authentication, household isolation, or write authorization."
	if planning.ViewScopeAuthorizationBoundaryNotice != wantNotice {
		t.Fatalf("ViewScopeAuthorizationBoundaryNotice = %q, want %q", planning.ViewScopeAuthorizationBoundaryNotice, wantNotice)
	}

	for _, scope := range planning.AllViewScopes() {
		meta, err := planning.NewScopeProjectionMeta(scope)
		if err != nil {
			t.Fatalf("NewScopeProjectionMeta(%q): %v", scope, err)
		}
		if err := meta.Validate(); err != nil {
			t.Fatalf("meta(%q).Validate(): %v", scope, err)
		}
		if meta.ViewScope != scope {
			t.Fatalf("meta.ViewScope = %q, want %q", meta.ViewScope, scope)
		}
		if meta.AuthorizationBoundaryNotice != wantNotice {
			t.Fatalf("meta.AuthorizationBoundaryNotice mismatch for %q", scope)
		}
		if meta.PolicyOmittedDomains == nil {
			t.Fatalf("meta(%q).PolicyOmittedDomains is nil, want non-nil slice", scope)
		}
		if scope == planning.ViewScopeFull {
			if len(meta.PolicyOmittedDomains) != 0 {
				t.Fatalf("full PolicyOmittedDomains = %v, want empty []", meta.PolicyOmittedDomains)
			}
		} else {
			if len(meta.PolicyOmittedDomains) == 0 {
				t.Fatalf("restricted scope %q PolicyOmittedDomains is empty", scope)
			}
			if !slices.IsSorted(meta.PolicyOmittedDomains) {
				t.Fatalf("scope %q PolicyOmittedDomains not sorted: %v", scope, meta.PolicyOmittedDomains)
			}
		}

		// JSON round-trip preserves non-null [] for full and passes strict UnmarshalJSON.
		raw, err := json.Marshal(meta)
		if err != nil {
			t.Fatalf("Marshal(meta %q): %v", scope, err)
		}
		if scope == planning.ViewScopeFull && !strings.Contains(string(raw), `"policyOmittedDomains":[]`) {
			t.Fatalf("full meta JSON did not emit empty array: %s", raw)
		}
		var decoded planning.ScopeProjectionMeta
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("Unmarshal(meta %q): %v", scope, err)
		}
		if !reflect.DeepEqual(decoded, meta) {
			t.Fatalf("round-trip meta mismatch for %q: got %+v, want %+v", scope, decoded, meta)
		}

		// Mutating returned slice must not corrupt policy state.
		if len(meta.PolicyOmittedDomains) > 0 {
			orig := meta.PolicyOmittedDomains[0]
			meta.PolicyOmittedDomains[0] = "MUTATED"
			fresh := planning.ScopePolicyOmittedDomains(scope)
			if fresh[0] != orig {
				t.Fatalf("ScopePolicyOmittedDomains(%q) returned shared backing slice", scope)
			}
		}
	}

	// Invalid scope fails closed.
	if _, err := planning.NewScopeProjectionMeta("admin"); err == nil {
		t.Fatalf("NewScopeProjectionMeta(admin) expected error")
	} else {
		assertViewScopeInvalidPointer(t, err, "/viewScope")
	}
	if got := planning.ScopePolicyOmittedDomains("admin"); !reflect.DeepEqual(got, []string{"all"}) {
		t.Fatalf("ScopePolicyOmittedDomains(admin) = %v, want [all]", got)
	}

	// ScopeProjectionMeta.Validate catches bad notice, nil slice, and unsorted domains.
	badNotice := planning.ScopeProjectionMeta{
		ViewScope:                   planning.ViewScopeFull,
		PolicyOmittedDomains:        []string{},
		AuthorizationBoundaryNotice: "custom",
	}
	assertViewScopeInvalidPointer(t, badNotice.Validate(), "/authorizationBoundaryNotice")

	nilDomains := planning.ScopeProjectionMeta{
		ViewScope:                   planning.ViewScopeFull,
		PolicyOmittedDomains:        nil,
		AuthorizationBoundaryNotice: planning.ViewScopeAuthorizationBoundaryNotice,
	}
	assertViewScopeInvalidPointer(t, nilDomains.Validate(), "/policyOmittedDomains")

	unsortedDomains := planning.ScopeProjectionMeta{
		ViewScope:                   planning.ViewScopeCPA,
		PolicyOmittedDomains:        []string{"z-domain", "a-domain"},
		AuthorizationBoundaryNotice: planning.ViewScopeAuthorizationBoundaryNotice,
	}
	assertViewScopeInvalidPointer(t, unsortedDomains.Validate(), "/policyOmittedDomains/1")
}

func TestViewScopePolicyMatrix(t *testing.T) {
	invalidScope := planning.ViewScope("unknown")

	// 1. EstateInstrument matrix.
	for _, scope := range planning.AllViewScopes() {
		for _, kind := range []planning.EstateInstrumentKind{
			planning.EstateInstrumentRevocableTrust,
			planning.EstateInstrumentIrrevocableTrust,
			planning.EstateInstrumentWill,
			planning.EstateInstrumentFinPOA,
			planning.EstateInstrumentMedPOA,
		} {
			got := planning.ScopeAllowsEstateInstrument(scope, kind)
			var want bool
			switch scope {
			case planning.ViewScopeFull, planning.ViewScopeSpouse, planning.ViewScopeExecutor, planning.ViewScopeEstateAttorney:
				want = true
			case planning.ViewScopeCPA:
				want = kind == planning.EstateInstrumentRevocableTrust || kind == planning.EstateInstrumentIrrevocableTrust
			case planning.ViewScopeInsuranceBroker:
				want = false
			}
			if got != want {
				t.Errorf("ScopeAllowsEstateInstrument(%q, %q) = %v, want %v", scope, kind, got, want)
			}
		}
		if planning.ScopeAllowsEstateInstrument(scope, "bogus") {
			t.Errorf("ScopeAllowsEstateInstrument(%q, bogus) = true, want false", scope)
		}
	}
	if planning.ScopeAllowsEstateInstrument(invalidScope, planning.EstateInstrumentRevocableTrust) {
		t.Errorf("invalid scope allowed EstateInstrument")
	}

	// 2. DocumentRef matrix (including POA subtypes and invalid kind/poaType combos).
	type docCase struct {
		kind    planning.DocumentKind
		poaType planning.POAType
	}
	docCases := []docCase{
		{planning.DocumentKindTrust, ""},
		{planning.DocumentKindWill, ""},
		{planning.DocumentKindPOA, planning.POATypeFinancial},
		{planning.DocumentKindPOA, planning.POATypeMedical},
		{planning.DocumentKindDeed, ""},
		{planning.DocumentKindPolicyDec, ""},
		{planning.DocumentKind1040, ""},
		{planning.DocumentKindW2, ""},
		{planning.DocumentKindPaystub, ""},
		{planning.DocumentKindStatement, ""},
		{planning.DocumentKindCapitalImprovement, ""},
		{planning.DocumentKindK1, ""},
		{planning.DocumentKind1099, ""},
		{planning.DocumentKindEstimatedTaxReceipt, ""},
	}
	cpaDocs := map[planning.DocumentKind]bool{
		planning.DocumentKind1040:                true,
		planning.DocumentKindW2:                  true,
		planning.DocumentKindPaystub:             true,
		planning.DocumentKindCapitalImprovement:  true,
		planning.DocumentKindStatement:           true,
		planning.DocumentKindTrust:               true,
		planning.DocumentKindDeed:                true,
		planning.DocumentKindK1:                  true,
		planning.DocumentKind1099:                true,
		planning.DocumentKindEstimatedTaxReceipt: true,
	}
	attorneyDocs := map[planning.DocumentKind]bool{
		planning.DocumentKindTrust:     true,
		planning.DocumentKindWill:      true,
		planning.DocumentKindPOA:       true,
		planning.DocumentKindDeed:      true,
		planning.DocumentKindPolicyDec: true,
	}
	for _, scope := range planning.AllViewScopes() {
		for _, tc := range docCases {
			got := planning.ScopeAllowsDocumentRef(scope, tc.kind, tc.poaType)
			var want bool
			switch scope {
			case planning.ViewScopeFull, planning.ViewScopeSpouse, planning.ViewScopeExecutor:
				want = true
			case planning.ViewScopeEstateAttorney:
				want = attorneyDocs[tc.kind]
			case planning.ViewScopeCPA:
				want = cpaDocs[tc.kind]
			case planning.ViewScopeInsuranceBroker:
				want = tc.kind == planning.DocumentKindPolicyDec
			}
			if got != want {
				t.Errorf("ScopeAllowsDocumentRef(%q, %q, %q) = %v, want %v", scope, tc.kind, tc.poaType, got, want)
			}
		}
		// Invalid combinations fail closed even under full.
		if planning.ScopeAllowsDocumentRef(scope, planning.DocumentKindPOA, "") {
			t.Errorf("POA without poaType allowed under %q", scope)
		}
		if planning.ScopeAllowsDocumentRef(scope, planning.DocumentKindDeed, planning.POATypeMedical) {
			t.Errorf("deed with poaType allowed under %q", scope)
		}
		if planning.ScopeAllowsDocumentRef(scope, "unknown", "") {
			t.Errorf("unknown DocumentKind allowed under %q", scope)
		}
	}
	if planning.ScopeAllowsDocumentRef(invalidScope, planning.DocumentKindDeed, "") {
		t.Errorf("invalid scope allowed DocumentRef")
	}

	// 3. AdvisorContact matrix.
	for _, scope := range planning.AllViewScopes() {
		for _, role := range []planning.AdvisorRole{
			planning.AdvisorRoleCPA,
			planning.AdvisorRoleEstateAttorney,
			planning.AdvisorRoleInsurance,
			planning.AdvisorRoleAdvisor,
			planning.AdvisorRoleHR,
		} {
			got := planning.ScopeAllowsAdvisorContact(scope, role)
			var want bool
			switch scope {
			case planning.ViewScopeFull, planning.ViewScopeSpouse, planning.ViewScopeExecutor:
				want = true
			case planning.ViewScopeEstateAttorney:
				want = role == planning.AdvisorRoleEstateAttorney
			case planning.ViewScopeCPA:
				want = role == planning.AdvisorRoleCPA
			case planning.ViewScopeInsuranceBroker:
				want = role == planning.AdvisorRoleInsurance
			}
			if got != want {
				t.Errorf("ScopeAllowsAdvisorContact(%q, %q) = %v, want %v", scope, role, got, want)
			}
		}
		if planning.ScopeAllowsAdvisorContact(scope, "bogus") {
			t.Errorf("bogus advisor role allowed under %q", scope)
		}
	}

	// 4. DecisionRecord matrix.
	allCategories := []planning.DecisionCategory{
		planning.DecisionCategoryCashReserve,
		planning.DecisionCategoryInvesting,
		planning.DecisionCategoryRebalancing,
		planning.DecisionCategoryTax,
		planning.DecisionCategoryRetirement,
		planning.DecisionCategoryDebt,
		planning.DecisionCategoryRealEstate,
		planning.DecisionCategoryInsurance,
		planning.DecisionCategoryEstate,
		planning.DecisionCategoryEducation,
		planning.DecisionCategoryHealthcare,
		planning.DecisionCategoryBudget,
		planning.DecisionCategoryOther,
	}
	for _, scope := range planning.AllViewScopes() {
		for _, cat := range allCategories {
			got := planning.ScopeAllowsDecisionRecord(scope, cat)
			var want bool
			switch scope {
			case planning.ViewScopeFull, planning.ViewScopeSpouse:
				want = true
			case planning.ViewScopeExecutor:
				want = cat == planning.DecisionCategoryEstate ||
					cat == planning.DecisionCategoryInsurance ||
					cat == planning.DecisionCategoryRealEstate ||
					cat == planning.DecisionCategoryCashReserve
			case planning.ViewScopeEstateAttorney:
				want = cat == planning.DecisionCategoryEstate
			case planning.ViewScopeCPA:
				want = cat == planning.DecisionCategoryTax || cat == planning.DecisionCategoryRetirement
			case planning.ViewScopeInsuranceBroker:
				want = cat == planning.DecisionCategoryInsurance
			}
			if got != want {
				t.Errorf("ScopeAllowsDecisionRecord(%q, %q) = %v, want %v", scope, cat, got, want)
			}
		}
		if planning.ScopeAllowsDecisionRecord(scope, "bogus") {
			t.Errorf("bogus decision category allowed under %q", scope)
		}
	}

	// 5. OtherAsset matrix.
	for _, scope := range planning.AllViewScopes() {
		for _, kind := range []planning.OtherAssetKind{
			planning.OtherAssetPrivateBusiness,
			planning.OtherAssetVehicle,
			planning.OtherAssetBoat,
			planning.OtherAssetCollectible,
			planning.OtherAssetCryptoCustody,
			planning.OtherAssetNote,
		} {
			got := planning.ScopeAllowsOtherAsset(scope, kind)
			want := true
			if scope == planning.ViewScopeInsuranceBroker {
				want = kind == planning.OtherAssetVehicle || kind == planning.OtherAssetBoat || kind == planning.OtherAssetCollectible
			}
			if got != want {
				t.Errorf("ScopeAllowsOtherAsset(%q, %q) = %v, want %v", scope, kind, got, want)
			}
		}
		if planning.ScopeAllowsOtherAsset(scope, "bogus") {
			t.Errorf("bogus other asset kind allowed under %q", scope)
		}
	}

	// 6. HealthFlagCategory matrix.
	for _, scope := range planning.AllViewScopes() {
		for _, cat := range []string{"ownership", "documents", "coverage", "continuity"} {
			got := planning.ScopeAllowsHealthFlagCategory(scope, cat)
			var want bool
			switch cat {
			case "ownership":
				want = scope == planning.ViewScopeFull || scope == planning.ViewScopeSpouse || scope == planning.ViewScopeExecutor || scope == planning.ViewScopeEstateAttorney
			case "documents":
				want = true
			case "coverage":
				want = scope == planning.ViewScopeFull || scope == planning.ViewScopeSpouse || scope == planning.ViewScopeExecutor || scope == planning.ViewScopeInsuranceBroker
			case "continuity":
				want = scope == planning.ViewScopeFull || scope == planning.ViewScopeSpouse || scope == planning.ViewScopeExecutor
			}
			if got != want {
				t.Errorf("ScopeAllowsHealthFlagCategory(%q, %q) = %v, want %v", scope, cat, got, want)
			}
		}
		if planning.ScopeAllowsHealthFlagCategory(scope, "unknown") {
			t.Errorf("unknown health flag category allowed under %q", scope)
		}
	}
	if planning.ScopeAllowsHealthFlagCategory(invalidScope, "documents") {
		t.Errorf("invalid scope allowed health flag category")
	}

	// 7. GraphNodeKind & GraphEdgeKind matrix.
	allNodeKinds := []string{
		"entity", "estate_instrument", "account", "property", "loan",
		"policy", "grant", "other_asset", "document", "contact", "obligation",
	}
	for _, scope := range planning.AllViewScopes() {
		for _, nk := range allNodeKinds {
			got := planning.ScopeAllowsGraphNodeKind(scope, nk)
			want := true
			switch nk {
			case "estate_instrument", "account", "loan", "grant":
				want = scope != planning.ViewScopeInsuranceBroker
			case "policy":
				want = scope != planning.ViewScopeCPA
			case "obligation":
				want = scope == planning.ViewScopeFull || scope == planning.ViewScopeSpouse || scope == planning.ViewScopeExecutor
			}
			if got != want {
				t.Errorf("ScopeAllowsGraphNodeKind(%q, %q) = %v, want %v", scope, nk, got, want)
			}
		}
		if planning.ScopeAllowsGraphNodeKind(scope, "bogus") {
			t.Errorf("bogus node kind allowed under %q", scope)
		}
	}

	allEdgeKinds := []string{
		"ownership", "trust_funding", "fiduciary_appointment", "beneficiary",
		"insured_by", "insures_asset", "secured_by", "payment_autopay",
		"document_provenance", "advisor_link",
	}
	for _, scope := range planning.AllViewScopes() {
		for _, ek := range allEdgeKinds {
			got := planning.ScopeAllowsGraphEdgeKind(scope, ek)
			want := true
			switch ek {
			case "ownership", "secured_by":
				want = scope != planning.ViewScopeInsuranceBroker
			case "trust_funding", "fiduciary_appointment":
				want = scope == planning.ViewScopeFull || scope == planning.ViewScopeSpouse || scope == planning.ViewScopeExecutor || scope == planning.ViewScopeEstateAttorney
			case "beneficiary", "insured_by", "insures_asset":
				want = scope != planning.ViewScopeCPA
			case "payment_autopay":
				want = scope == planning.ViewScopeFull || scope == planning.ViewScopeSpouse || scope == planning.ViewScopeExecutor
			}
			if got != want {
				t.Errorf("ScopeAllowsGraphEdgeKind(%q, %q) = %v, want %v", scope, ek, got, want)
			}
		}
		if planning.ScopeAllowsGraphEdgeKind(scope, "bogus") {
			t.Errorf("bogus edge kind allowed under %q", scope)
		}
	}

	// 8. AuditLog domain matrix & field-level helpers.
	for _, domain := range planning.AuditLogCoveredDomains() {
		if !planning.ScopeAllowsAuditDomain(planning.ViewScopeFull, domain) {
			t.Errorf("full scope denied registered audit domain %q", domain)
		}
		if planning.ScopeAllowsAuditDomain(invalidScope, domain) {
			t.Errorf("invalid scope allowed audit domain %q", domain)
		}
	}
	if planning.ScopeAllowsAuditDomain(planning.ViewScopeFull, "not-a-domain") {
		t.Errorf("full scope allowed unknown audit domain")
	}
	if !reflect.DeepEqual(planning.AuditLogCoveredDomainsForScope(planning.ViewScopeFull), planning.AuditLogCoveredDomains()) {
		t.Errorf("AuditLogCoveredDomainsForScope(full) != AuditLogCoveredDomains()")
	}
	if got := planning.AuditLogCoveredDomainsForScope(invalidScope); got == nil || len(got) != 0 {
		t.Errorf("AuditLogCoveredDomainsForScope(invalid) = %#v, want non-nil empty slice", got)
	}
	for _, scope := range planning.AllViewScopes() {
		if planning.ScopeAllowsDocumentURI(scope) != (scope == planning.ViewScopeFull) {
			t.Errorf("ScopeAllowsDocumentURI(%q) mismatch", scope)
		}
		if planning.ScopeAllowsBankRegister(scope) != (scope == planning.ViewScopeFull) {
			t.Errorf("ScopeAllowsBankRegister(%q) mismatch", scope)
		}
		wantNotes := scope == planning.ViewScopeFull || scope == planning.ViewScopeSpouse
		if planning.ScopeAllowsAdvisorNotes(scope) != wantNotes {
			t.Errorf("ScopeAllowsAdvisorNotes(%q) = %v, want %v", scope, planning.ScopeAllowsAdvisorNotes(scope), wantNotes)
		}
		wantProposal := scope == planning.ViewScopeFull || scope == planning.ViewScopeSpouse || scope == planning.ViewScopeExecutor
		if planning.ScopeAllowsAuditProposalID(scope) != wantProposal {
			t.Errorf("ScopeAllowsAuditProposalID(%q) = %v, want %v", scope, planning.ScopeAllowsAuditProposalID(scope), wantProposal)
		}
		if planning.ScopeAllowsInsurancePolicyNumber(scope) != wantProposal {
			t.Errorf("ScopeAllowsInsurancePolicyNumber(%q) mismatch", scope)
		}
		if planning.ScopeAllowsPropertyUtilities(scope) != wantProposal {
			t.Errorf("ScopeAllowsPropertyUtilities(%q) mismatch", scope)
		}
		if planning.ScopeAllowsOtherAssetCustodyNote(scope) != wantProposal {
			t.Errorf("ScopeAllowsOtherAssetCustodyNote(%q) mismatch", scope)
		}
		if planning.ScopeAllowsDecisionRationale(scope) != wantProposal {
			t.Errorf("ScopeAllowsDecisionRationale(%q) mismatch", scope)
		}
		wantBasis := wantProposal || scope == planning.ViewScopeCPA
		if planning.ScopeAllowsOtherAssetCostBasis(scope) != wantBasis {
			t.Errorf("ScopeAllowsOtherAssetCostBasis(%q) mismatch", scope)
		}
		if planning.ScopeAllowsPropertyCostBasis(scope) != wantBasis {
			t.Errorf("ScopeAllowsPropertyCostBasis(%q) mismatch", scope)
		}
		wantAppt := wantProposal || scope == planning.ViewScopeEstateAttorney
		if planning.ScopeAllowsEstateAppointments(scope) != wantAppt {
			t.Errorf("ScopeAllowsEstateAppointments(%q) mismatch", scope)
		}
	}
}

func TestViewScopeRedactDocumentRefAndAdvisorContactCanaries(t *testing.T) {
	const (
		canaryURI   = "file:///Users/alice/vault/CANARY_LOCAL_URI.pdf"
		canaryMed   = "CANARY_MED_POA_DIRECTIVE"
		canaryNotes = "CANARY_ADVISOR_PRIVATE_NOTE"
	)

	medPOADoc := planning.DocumentRef{
		ID:            "med-poa-canary",
		Kind:          planning.DocumentKindPOA,
		POAType:       planning.POATypeMedical,
		Title:         canaryMed,
		URI:           canaryURI,
		SHA256:        testDocSHA1,
		EffectiveDate: "2026-01-15",
		LinkedRefs:    []planning.AssetRef{"entity:alice", "policy:pol-1"},
	}
	deedDoc := planning.DocumentRef{
		ID:            "deed-home",
		Kind:          planning.DocumentKindDeed,
		Title:         "Home Deed",
		URI:           canaryURI,
		SHA256:        testDocSHA2,
		EffectiveDate: "2025-05-01",
		LinkedRefs:    []planning.AssetRef{"property:home", "policy:pol-1", "entity:alice"},
	}
	policyDecDoc := planning.DocumentRef{
		ID:            "policy-dec-1",
		Kind:          planning.DocumentKindPolicyDec,
		Title:         "Umbrella Policy Dec",
		URI:           canaryURI,
		SHA256:        testDocSHA3,
		EffectiveDate: "2026-01-01",
		LinkedRefs:    []planning.AssetRef{"policy:pol-1", "account:hidden-acct"},
	}

	visibleCPA := map[planning.AssetRef]struct{}{
		"property:home": {},
		"entity:alice":  {},
	}
	visibleBroker := map[planning.AssetRef]struct{}{
		"policy:pol-1": {},
	}

	// Medical POA excluded under cpa and insurance_broker; allowed (without URI) under spouse, executor, estate_attorney.
	for _, scope := range []planning.ViewScope{planning.ViewScopeCPA, planning.ViewScopeInsuranceBroker, "invalid"} {
		if _, ok := planning.RedactDocumentRef(medPOADoc, scope, visibleCPA); ok {
			t.Fatalf("medPOADoc should be rejected under scope %q", scope)
		}
	}
	for _, scope := range []planning.ViewScope{
		planning.ViewScopeFull,
		planning.ViewScopeSpouse,
		planning.ViewScopeExecutor,
		planning.ViewScopeEstateAttorney,
	} {
		proj, ok := planning.RedactDocumentRef(medPOADoc, scope, visibleCPA)
		if !ok {
			t.Fatalf("medPOADoc unexpectedly rejected under %q", scope)
		}
		raw, err := json.Marshal(proj)
		if err != nil {
			t.Fatalf("Marshal proj: %v", err)
		}
		if scope == planning.ViewScopeFull {
			if proj.URI != canaryURI {
				t.Fatalf("full scope dropped URI")
			}
		} else {
			if proj.URI != "" || strings.Contains(string(raw), "CANARY_LOCAL_URI") {
				t.Fatalf("scope %q leaked DocumentRef.URI: %s", scope, raw)
			}
		}
		// LinkedRefs filtered to visibleCPA only (policy:pol-1 stripped).
		if !reflect.DeepEqual(proj.LinkedRefs, []planning.AssetRef{"entity:alice"}) {
			t.Fatalf("scope %q LinkedRefs = %v, want [entity:alice]", scope, proj.LinkedRefs)
		}
	}

	// Deed under CPA strips URI and hidden policy ref, keeps visible sorted refs, and does not mutate source.
	origLinks := slices.Clone(deedDoc.LinkedRefs)
	cpaDeed, ok := planning.RedactDocumentRef(deedDoc, planning.ViewScopeCPA, visibleCPA)
	if !ok {
		t.Fatalf("deedDoc should be allowed under cpa")
	}
	if cpaDeed.URI != "" {
		t.Fatalf("cpa deed retained URI %q", cpaDeed.URI)
	}
	if !reflect.DeepEqual(cpaDeed.LinkedRefs, []planning.AssetRef{"entity:alice", "property:home"}) {
		t.Fatalf("cpa deed LinkedRefs = %v", cpaDeed.LinkedRefs)
	}
	// Mutate projected slice and confirm source DocumentRef is untouched.
	cpaDeed.LinkedRefs[0] = "entity:mutated"
	if !reflect.DeepEqual(deedDoc.LinkedRefs, origLinks) || deedDoc.URI != canaryURI {
		t.Fatalf("RedactDocumentRef mutated input DocumentRef")
	}

	// Nil visibleNodeRefs on restricted scope fails closed to empty non-nil LinkedRefs;
	// nil on full retains all sorted refs.
	nilVisCPA, ok := planning.RedactDocumentRef(deedDoc, planning.ViewScopeCPA, nil)
	if !ok || nilVisCPA.LinkedRefs == nil || len(nilVisCPA.LinkedRefs) != 0 {
		t.Fatalf("restricted scope with nil visibleNodeRefs = (%+v, %v), want empty non-nil LinkedRefs", nilVisCPA.LinkedRefs, ok)
	}
	nilVisFull, ok := planning.RedactDocumentRef(deedDoc, planning.ViewScopeFull, nil)
	if !ok || len(nilVisFull.LinkedRefs) != 3 {
		t.Fatalf("full scope with nil visibleNodeRefs = (%+v, %v), want 3 sorted refs", nilVisFull.LinkedRefs, ok)
	}

	// Broker sees only policy_dec with hidden account ref stripped and URI stripped.
	if _, ok := planning.RedactDocumentRef(deedDoc, planning.ViewScopeInsuranceBroker, visibleBroker); ok {
		t.Fatalf("deedDoc should be excluded for insurance_broker")
	}
	brokerDec, ok := planning.RedactDocumentRef(policyDecDoc, planning.ViewScopeInsuranceBroker, visibleBroker)
	if !ok || brokerDec.URI != "" || !reflect.DeepEqual(brokerDec.LinkedRefs, []planning.AssetRef{"policy:pol-1"}) {
		t.Fatalf("broker policyDec = (%+v, %v)", brokerDec, ok)
	}

	// AdvisorContact redaction across all 6 scopes.
	cpaContact := planning.AdvisorContact{
		ID:         "cpa-1",
		Role:       planning.AdvisorRoleCPA,
		Name:       "Morgan CPA",
		Firm:       "North Tax",
		Email:      "morgan@northtax.test",
		Phone:      "555-0100",
		Notes:      canaryNotes,
		LinkedRefs: []planning.AssetRef{"entity:alice", "policy:pol-1"},
	}
	origContactLinks := slices.Clone(cpaContact.LinkedRefs)

	// Excluded for estate_attorney and insurance_broker.
	for _, scope := range []planning.ViewScope{planning.ViewScopeEstateAttorney, planning.ViewScopeInsuranceBroker, "invalid"} {
		if _, ok := planning.RedactAdvisorContact(cpaContact, scope, visibleCPA); ok {
			t.Fatalf("cpaContact should be excluded under %q", scope)
		}
	}
	// Allowed with Notes stripped for executor and cpa; Notes preserved for full and spouse.
	for _, scope := range []planning.ViewScope{
		planning.ViewScopeFull,
		planning.ViewScopeSpouse,
		planning.ViewScopeExecutor,
		planning.ViewScopeCPA,
	} {
		proj, ok := planning.RedactAdvisorContact(cpaContact, scope, visibleCPA)
		if !ok {
			t.Fatalf("cpaContact unexpectedly excluded under %q", scope)
		}
		raw, err := json.Marshal(proj)
		if err != nil {
			t.Fatalf("Marshal contact: %v", err)
		}
		wantNotes := scope == planning.ViewScopeFull || scope == planning.ViewScopeSpouse
		if wantNotes {
			if proj.Notes != canaryNotes {
				t.Fatalf("scope %q dropped advisor notes", scope)
			}
		} else {
			if proj.Notes != "" || strings.Contains(string(raw), canaryNotes) {
				t.Fatalf("scope %q leaked advisor notes: %s", scope, raw)
			}
		}
		if !reflect.DeepEqual(proj.LinkedRefs, []planning.AssetRef{"entity:alice"}) {
			t.Fatalf("scope %q contact LinkedRefs = %v, want [entity:alice]", scope, proj.LinkedRefs)
		}
		proj.LinkedRefs[0] = "entity:mutated"
	}
	if !reflect.DeepEqual(cpaContact.LinkedRefs, origContactLinks) || cpaContact.Notes != canaryNotes {
		t.Fatalf("RedactAdvisorContact mutated input AdvisorContact")
	}
}

func TestRedactForecastReceiptAndReplaySafety(t *testing.T) {
	ctx := t.Context()
	planBytes, err := os.ReadFile(filepath.Join("..", "examples", "plan.json"))
	if err != nil {
		t.Fatalf("read examples/plan.json: %v", err)
	}
	var samplePlan planning.Plan
	if err := json.Unmarshal(planBytes, &samplePlan); err != nil {
		t.Fatalf("unmarshal examples/plan.json: %v", err)
	}

	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	if _, err := h.CreateScenario(ctx, "canary-scenario-main", samplePlan); err != nil {
		t.Fatalf("CreateScenario: %v", err)
	}
	receipt, err := h.ForecastWithReceipt(ctx, "canary-scenario-main", 12)
	if err != nil {
		t.Fatalf("ForecastWithReceipt: %v", err)
	}
	// Baseline: original receipt replays cleanly.
	if _, err := planning.ReplayForecast(ctx, receipt); err != nil {
		t.Fatalf("baseline ReplayForecast failed: %v", err)
	}

	// Attach synthetic AccountSources/BudgetCashSource copy to exercise full deep-clone & stripping.
	receiptWithSources := receipt
	rothBasis := planning.USDFromCents(12345)
	receiptWithSources.AccountSources = []planning.InventoryForecastSource{{
		AccountID:           "CANARY_ACCT_8842",
		AsOf:                "2026-06-15",
		Revision:            "1",
		Amount:              planning.USDFromCents(5000000),
		Target:              "/assets/brokerage",
		DesignatedRothBasis: &rothBasis,
	}}
	receiptWithSources.BudgetCashSource = &planning.ForecastBudgetSource{
		Selector: "CANARY_BUDGET_CHECKING",
		Kind:     "checking",
		AsOf:     "2026-06-15",
		Amount:   planning.USDFromCents(1250000),
		Revision: "2",
	}

	// 1. Full scope preserves everything with Redacted=false and deep-clones without mutating input.
	fullRed := planning.RedactForecastReceipt(receiptWithSources, planning.ViewScopeFull)
	if fullRed.Redacted {
		t.Fatalf("fullRed.Redacted = true, want false")
	}
	if fullRed.IntegrityDigest != receiptWithSources.IntegrityDigest || fullRed.OriginalIntegrityDigest != "" {
		t.Fatalf("fullRed digest fields unexpected: digest=%q orig=%q", fullRed.IntegrityDigest, fullRed.OriginalIntegrityDigest)
	}
	if len(fullRed.Rows) != len(receiptWithSources.Rows) || len(fullRed.EffectivePlan) == 0 || len(fullRed.History) == 0 {
		t.Fatalf("fullRed missing expected receipt fields")
	}
	if err := fullRed.ScopeMeta.Validate(); err != nil {
		t.Fatalf("fullRed.ScopeMeta.Validate: %v", err)
	}
	// Mutating fullRed slices/pointers must not mutate input receiptWithSources.
	fullRed.EffectivePlan[0] = 'X'
	fullRed.Rows[0].NetWorth = planning.USDFromCents(999)
	*fullRed.AccountSources[0].DesignatedRothBasis = planning.USDFromCents(1)
	fullRed.BudgetCashSource.Selector = "MUTATED"
	if receiptWithSources.EffectivePlan[0] == 'X' ||
		receiptWithSources.Rows[0].NetWorth == planning.USDFromCents(999) ||
		*receiptWithSources.AccountSources[0].DesignatedRothBasis == planning.USDFromCents(1) ||
		receiptWithSources.BudgetCashSource.Selector == "MUTATED" {
		t.Fatalf("RedactForecastReceipt(full) aliased input receipt")
	}

	// 2. Spouse scope keeps scenario/months/rows & metadata, strips internal snapshots, clears IntegrityDigest.
	spouseRed := planning.RedactForecastReceipt(receiptWithSources, planning.ViewScopeSpouse)
	if !spouseRed.Redacted {
		t.Fatalf("spouseRed.Redacted = false, want true")
	}
	if spouseRed.IntegrityDigest != "" {
		t.Fatalf("spouseRed.IntegrityDigest = %q, want empty", spouseRed.IntegrityDigest)
	}
	if spouseRed.OriginalIntegrityDigest != receiptWithSources.IntegrityDigest {
		t.Fatalf("spouseRed.OriginalIntegrityDigest = %q, want %q", spouseRed.OriginalIntegrityDigest, receiptWithSources.IntegrityDigest)
	}
	if spouseRed.Scenario != "canary-scenario-main" || spouseRed.Months != 12 || len(spouseRed.Rows) != 13 {
		t.Fatalf("spouseRed missing expected summary fields: scenario=%q months=%d rows=%d", spouseRed.Scenario, spouseRed.Months, len(spouseRed.Rows))
	}
	if spouseRed.EffectivePlan != nil || spouseRed.History != nil || spouseRed.Quotes != nil ||
		spouseRed.RentalMarkets != nil || spouseRed.AccountSources != nil || spouseRed.BudgetCashSource != nil {
		t.Fatalf("spouseRed failed to strip internal snapshot fields")
	}
	spouseJSON, err := json.Marshal(spouseRed)
	if err != nil {
		t.Fatalf("Marshal(spouseRed): %v", err)
	}
	for _, forbidden := range []string{"CANARY_ACCT_8842", "CANARY_BUDGET_CHECKING", `"effectivePlan"`, `"history"`, `"integrityDigest"`} {
		if strings.Contains(string(spouseJSON), forbidden) {
			t.Fatalf("spouseRed JSON leaked %s: %s", forbidden, spouseJSON)
		}
	}

	// 3. External/executor scopes emit strictly metadata-only envelope and reject replay.
	for _, scope := range []planning.ViewScope{
		planning.ViewScopeCPA,
		planning.ViewScopeEstateAttorney,
		planning.ViewScopeInsuranceBroker,
		planning.ViewScopeExecutor,
	} {
		red := planning.RedactForecastReceipt(receiptWithSources, scope)
		if !red.Redacted || red.IntegrityDigest != "" || red.OriginalIntegrityDigest != receiptWithSources.IntegrityDigest {
			t.Fatalf("scope %q redacted envelope header invalid: %+v", scope, red)
		}
		if red.EngineVersion != receipt.EngineVersion || red.TaxRulesVersion != receipt.TaxRulesVersion || !red.CalculatedAt.Equal(receipt.CalculatedAt) {
			t.Fatalf("scope %q lost non-sensitive receipt metadata", scope)
		}
		if red.Scenario != "" || red.ScenarioRevision != "" || red.Months != 0 ||
			red.EffectivePlan != nil || red.History != nil || red.Quotes != nil ||
			red.RentalMarkets != nil || red.AccountSources != nil || red.BudgetCashSource != nil || red.Rows != nil {
			t.Fatalf("scope %q retained non-metadata receipt fields: %+v", scope, red)
		}
		raw, err := json.Marshal(red)
		if err != nil {
			t.Fatalf("Marshal(%q): %v", scope, err)
		}
		for _, forbidden := range []string{
			"canary-scenario-main",
			"CANARY_ACCT_8842",
			"CANARY_BUDGET_CHECKING",
			`"effectivePlan"`,
			`"history"`,
			`"quotes"`,
			`"rows"`,
			`"integrityDigest"`,
		} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("scope %q redacted receipt JSON leaked %s: %s", scope, forbidden, raw)
			}
		}

		// Replay-rejection safety: redacted JSON cannot unmarshal as ForecastReceipt.
		var asReceipt planning.ForecastReceipt
		if err := json.Unmarshal(raw, &asReceipt); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("scope %q redacted JSON unexpectedly unmarshaled as ForecastReceipt: err=%v", scope, err)
		}
	}

	// Unknown scope fails closed to metadata-only in Go and refuses invalid ViewScope JSON marshaling.
	unknownRed := planning.RedactForecastReceipt(receiptWithSources, planning.ViewScope("unknown"))
	if !unknownRed.Redacted || unknownRed.IntegrityDigest != "" || unknownRed.Rows != nil || unknownRed.EffectivePlan != nil || unknownRed.Scenario != "" {
		t.Fatalf("unknown scope did not fail closed to metadata-only: %+v", unknownRed)
	}
	if _, err := json.Marshal(unknownRed); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("Marshal(unknownRed) err = %v, want ErrInvalidInput", err)
	}

	// Even attempting to feed spouseRed's fields into ReplayForecast fails closed.
	var asReceipt planning.ForecastReceipt
	if err := json.Unmarshal(spouseJSON, &asReceipt); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("spouse redacted JSON unexpectedly unmarshaled as ForecastReceipt: err=%v", err)
	}
	masquerade := planning.ForecastReceipt{
		ReceiptVersion:   6,
		EngineVersion:    spouseRed.EngineVersion,
		TaxRulesVersion:  spouseRed.TaxRulesVersion,
		CalculatedAt:     spouseRed.CalculatedAt,
		IntegrityDigest:  spouseRed.IntegrityDigest, // cleared ""
		Scenario:         spouseRed.Scenario,
		ScenarioRevision: spouseRed.ScenarioRevision,
		Months:           spouseRed.Months,
		Rows:             spouseRed.Rows,
	}
	if _, err := planning.ReplayForecast(ctx, masquerade); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("ReplayForecast on masqueraded spouse receipt err = %v, want ErrInvalidInput", err)
	}

	// Original receipt still replays cleanly after all redactions.
	if _, err := planning.ReplayForecast(ctx, receipt); err != nil {
		t.Fatalf("original receipt ReplayForecast failed after redaction: %v", err)
	}
}

func TestSanitizeErrorForScope(t *testing.T) {
	canaries := []string{
		"file:///Users/alice/vault/CANARY_LOCAL_URI.pdf",
		"CANARY_POL_44210",
		"CANARY_FITID_999",
		"CANARY_ACCT_8842",
		"CANARY_MED_POA_DIRECTIVE",
		"pat-secret@example.test",
		"555-0199-SECRET",
	}
	leakyStorageErr := fmt.Errorf("corrupt record %s", strings.Join(canaries, " | "))
	leakySchemaErr := fmt.Errorf("envelope %s: %w", strings.Join(canaries, " "), planning.ErrUnsupportedSchemaVersion)
	leakyInputAtPtr := contractjson.At("asOf", fmt.Errorf("bad value near %s", canaries[0]))
	leakyInputBadPtr := contractjson.At("file:///Users/alice/vault/CANARY_LOCAL_URI.pdf", errors.New("bad"))
	leakyInputNoPtr := contractjson.Invalid(errors.New("secret " + canaries[1]))
	leakyCanceled := fmt.Errorf("reading %s: %w", canaries[2], context.Canceled)
	leakyDeadline := fmt.Errorf("reading %s: %w", canaries[3], context.DeadlineExceeded)

	// Nil error stays nil for all scopes.
	for _, scope := range append(planning.AllViewScopes(), "unknown") {
		if got := planning.SanitizeErrorForScope(scope, nil); got != nil {
			t.Fatalf("SanitizeErrorForScope(%q, nil) = %v, want nil", scope, got)
		}
	}

	// Full scope preserves raw errors verbatim.
	if got := planning.SanitizeErrorForScope(planning.ViewScopeFull, leakyStorageErr); got != leakyStorageErr {
		t.Fatalf("full scope altered error: got %v", got)
	}

	// Restricted scopes and unknown scope strip every canary while preserving safe sentinels & pointers.
	restricted := []planning.ViewScope{
		planning.ViewScopeSpouse,
		planning.ViewScopeCPA,
		planning.ViewScopeEstateAttorney,
		planning.ViewScopeInsuranceBroker,
		planning.ViewScopeExecutor,
		planning.ViewScope("unknown"),
	}
	assertNoCanaries := func(t *testing.T, label string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: got nil error", label)
		}
		msg := err.Error()
		for _, c := range canaries {
			if strings.Contains(msg, c) {
				t.Fatalf("%s leaked canary %q in %q", label, c, msg)
			}
		}
	}

	for _, scope := range restricted {
		// 1. Storage/record error -> generic domain-safe message, zero canaries.
		gotStorage := planning.SanitizeErrorForScope(scope, leakyStorageErr)
		assertNoCanaries(t, string(scope)+"/storage", gotStorage)
		if gotStorage.Error() != "scoped read failed: corrupt stored metadata" {
			t.Fatalf("scope %q storage error = %q", scope, gotStorage.Error())
		}

		// 2. ErrUnsupportedSchemaVersion preserved, zero canaries.
		gotSchema := planning.SanitizeErrorForScope(scope, leakySchemaErr)
		assertNoCanaries(t, string(scope)+"/schema", gotSchema)
		if !errors.Is(gotSchema, planning.ErrUnsupportedSchemaVersion) {
			t.Fatalf("scope %q lost ErrUnsupportedSchemaVersion: %v", scope, gotSchema)
		}

		// 3. ErrInvalidInput with safe RFC 6901 pointer preserved, zero canaries.
		gotPtr := planning.SanitizeErrorForScope(scope, leakyInputAtPtr)
		assertNoCanaries(t, string(scope)+"/safe-ptr", gotPtr)
		assertViewScopeInvalidPointer(t, gotPtr, "/asOf")

		// 4. ErrInvalidInput with unsafe/URI pointer drops unsafe pointer, preserves ErrInvalidInput, zero canaries.
		gotBadPtr := planning.SanitizeErrorForScope(scope, leakyInputBadPtr)
		assertNoCanaries(t, string(scope)+"/unsafe-ptr", gotBadPtr)
		if !errors.Is(gotBadPtr, planning.ErrInvalidInput) {
			t.Fatalf("scope %q lost ErrInvalidInput on unsafe ptr", scope)
		}
		if ptr, ok := planning.InputPointer(gotBadPtr); ok {
			t.Fatalf("scope %q preserved unsafe pointer %q", scope, ptr)
		}

		// 5. ErrInvalidInput without pointer preserved, zero canaries.
		gotNoPtr := planning.SanitizeErrorForScope(scope, leakyInputNoPtr)
		assertNoCanaries(t, string(scope)+"/no-ptr", gotNoPtr)
		if !errors.Is(gotNoPtr, planning.ErrInvalidInput) {
			t.Fatalf("scope %q lost ErrInvalidInput on no-ptr error", scope)
		}

		// 6. context.Canceled and context.DeadlineExceeded preserved, zero canaries.
		gotCancel := planning.SanitizeErrorForScope(scope, leakyCanceled)
		assertNoCanaries(t, string(scope)+"/canceled", gotCancel)
		if !errors.Is(gotCancel, context.Canceled) {
			t.Fatalf("scope %q lost context.Canceled", scope)
		}
		gotDeadline := planning.SanitizeErrorForScope(scope, leakyDeadline)
		assertNoCanaries(t, string(scope)+"/deadline", gotDeadline)
		if !errors.Is(gotDeadline, context.DeadlineExceeded) {
			t.Fatalf("scope %q lost context.DeadlineExceeded", scope)
		}
	}

	// Sanity check: time package is exercised cleanly via a timestamped receipt fallback.
	metaOnly := planning.RedactForecastReceipt(planning.ForecastReceipt{
		EngineVersion:   "v0",
		TaxRulesVersion: "2026",
		CalculatedAt:    time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC),
		IntegrityDigest: "sha256:abc",
	}, planning.ViewScopeCPA)
	if !metaOnly.Redacted || metaOnly.OriginalIntegrityDigest != "sha256:abc" {
		t.Fatalf("unexpected metaOnly receipt: %+v", metaOnly)
	}
}

func TestViewScopeAuditDomainRegistryExhaustiveness(t *testing.T) {
	covered := planning.AuditLogCoveredDomains()
	dispositions := planning.AuditDomainScopeDispositionTableForTest()

	// (a) Bidirectional 1:1 key equality between AuditLogCoveredDomains() and
	// auditDomainScopeDispositions.
	if !slices.IsSorted(covered) {
		t.Fatalf("AuditLogCoveredDomains() is not sorted ascending: %v", covered)
	}
	coveredSet := make(map[string]struct{}, len(covered))
	for _, domain := range covered {
		if _, dup := coveredSet[domain]; dup {
			t.Fatalf("AuditLogCoveredDomains() contains duplicate domain %q", domain)
		}
		coveredSet[domain] = struct{}{}
		if _, ok := dispositions[domain]; !ok {
			t.Errorf("registered AuditLog domain %q is missing from auditDomainScopeDispositions", domain)
		}
	}
	tableKeys := make([]string, 0, len(dispositions))
	for domain := range dispositions {
		tableKeys = append(tableKeys, domain)
		if _, ok := coveredSet[domain]; !ok {
			t.Errorf("auditDomainScopeDispositions contains unregistered domain %q not in AuditLogCoveredDomains()", domain)
		}
	}
	slices.Sort(tableKeys)
	if !reflect.DeepEqual(tableKeys, covered) {
		t.Fatalf("auditDomainScopeDispositions keys = %v, want exact 1:1 equality with AuditLogCoveredDomains() = %v", tableKeys, covered)
	}

	// (b) 100% behavioral parity across all 28 registered domains x 6
	// AllViewScopes() for ScopeAllowsAuditDomain,
	// AuditLogCoveredDomainsForScope, ScopePolicyOmittedDomains, and
	// NewScopeProjectionMeta.
	wantAllDomains := []string{
		"advisor-contact",
		"baseline-plan",
		"change-proposal",
		"close-policy",
		"data-source",
		"decision-record",
		"document-ref",
		"equity-grant",
		"estate-instrument",
		"evidence-ref",
		"exception-state",
		"extraction-intake",
		"household-currency-record",
		"household-entity",
		"household-goal",
		"household-life-event",
		"household-mandate",
		"hsa-receipt",
		"insurance-policy",
		"monthly-close",
		"other-asset",
		"ownership-edge",
		"private-business-k1",
		"quote",
		"real-estate-property",
		"scenario",
		"source-record",
		"standing-authorization",
		"standing-authorization-usage",
		"sync-coverage",
		"tax-year-position",
	}
	if !reflect.DeepEqual(covered, wantAllDomains) {
		t.Fatalf("AuditLogCoveredDomains() = %v (len=%d), want %v (len=%d)", covered, len(covered), wantAllDomains, len(wantAllDomains))
	}

	wantAllowedByScope := map[planning.ViewScope][]string{
		planning.ViewScopeFull: wantAllDomains,
		planning.ViewScopeSpouse: {
			"advisor-contact",
			"baseline-plan",
			"change-proposal",
			"decision-record",
			"document-ref",
			"equity-grant",
			"estate-instrument",
			"exception-state",
			"household-entity",
			"household-goal",
			"household-life-event",
			"household-mandate",
			"hsa-receipt",
			"insurance-policy",
			"monthly-close",
			"other-asset",
			"ownership-edge",
			"private-business-k1",
			"quote",
			"real-estate-property",
			"scenario",
			"tax-year-position",
		},
		planning.ViewScopeExecutor: {
			"advisor-contact",
			"decision-record",
			"document-ref",
			"equity-grant",
			"estate-instrument",
			"household-entity",
			"insurance-policy",
			"other-asset",
			"ownership-edge",
			"real-estate-property",
		},
		planning.ViewScopeEstateAttorney: {
			"advisor-contact",
			"decision-record",
			"document-ref",
			"equity-grant",
			"estate-instrument",
			"household-entity",
			"insurance-policy",
			"other-asset",
			"ownership-edge",
			"real-estate-property",
		},
		planning.ViewScopeCPA: {
			"advisor-contact",
			"decision-record",
			"document-ref",
			"equity-grant",
			"estate-instrument",
			"household-entity",
			"hsa-receipt",
			"other-asset",
			"private-business-k1",
			"real-estate-property",
			"tax-year-position",
		},
		planning.ViewScopeInsuranceBroker: {
			"advisor-contact",
			"decision-record",
			"document-ref",
			"household-entity",
			"insurance-policy",
			"other-asset",
			"real-estate-property",
		},
	}

	wantOmittedByScope := map[planning.ViewScope][]string{
		planning.ViewScopeFull: {},
		planning.ViewScopeSpouse: {
			"bank-register",
			"close-policy",
			"data-source",
			"document-uri",
			"evidence-ref",
			"extraction-intake",
			"household-currency-record",
			"source-record",
			"standing-authorization",
			"standing-authorization-usage",
			"sync-coverage",
		},
		planning.ViewScopeExecutor: {
			"advisor-notes",
			"bank-register",
			"baseline-plan",
			"brokerage-trades",
			"change-proposal",
			"close-policy",
			"data-source",
			"document-uri",
			"evidence-ref",
			"exception-state",
			"extraction-intake",
			"household-currency-record",
			"household-goal",
			"household-life-event",
			"household-mandate",
			"hsa-receipt",
			"monthly-close",
			"private-business-k1",
			"quote",
			"scenario",
			"source-record",
			"standing-authorization",
			"standing-authorization-usage",
			"sync-coverage",
			"tax-year-position",
		},
		planning.ViewScopeEstateAttorney: {
			"advisor-notes",
			"bank-register",
			"baseline-plan",
			"brokerage-lots",
			"change-proposal",
			"close-policy",
			"data-source",
			"document-uri",
			"evidence-ref",
			"exception-state",
			"extraction-intake",
			"household-currency-record",
			"household-goal",
			"household-life-event",
			"household-mandate",
			"hsa-receipt",
			"monthly-close",
			"other-asset-custody-note",
			"policy-number",
			"private-business-k1",
			"property-cost-basis",
			"property-utilities",
			"quote",
			"scenario",
			"source-record",
			"standing-authorization",
			"standing-authorization-usage",
			"sync-coverage",
			"tax-documents",
			"tax-year-position",
		},
		planning.ViewScopeCPA: {
			"advisor-notes",
			"bank-register",
			"baseline-plan",
			"change-proposal",
			"close-policy",
			"data-source",
			"document-uri",
			"estate-appointments",
			"estate-will-and-poa",
			"evidence-ref",
			"exception-state",
			"extraction-intake",
			"household-currency-record",
			"household-goal",
			"household-life-event",
			"household-mandate",
			"insurance-policy",
			"monthly-close",
			"other-asset-custody-note",
			"ownership-beneficiaries",
			"property-utilities",
			"quote",
			"scenario",
			"source-record",
			"standing-authorization",
			"standing-authorization-usage",
			"sync-coverage",
		},
		planning.ViewScopeInsuranceBroker: {
			"advisor-notes",
			"bank-register",
			"baseline-plan",
			"brokerage-lots",
			"change-proposal",
			"close-policy",
			"data-source",
			"document-uri",
			"equity-grant",
			"estate-instrument",
			"evidence-ref",
			"exception-state",
			"extraction-intake",
			"household-currency-record",
			"household-goal",
			"household-life-event",
			"household-mandate",
			"hsa-receipt",
			"investment-account",
			"lender-loan",
			"monthly-close",
			"non-insurable-other-assets",
			"other-asset-custody-note",
			"ownership-edge",
			"policy-number",
			"private-business-k1",
			"property-cost-basis",
			"property-utilities",
			"quote",
			"scenario",
			"source-record",
			"standing-authorization",
			"standing-authorization-usage",
			"sync-coverage",
			"tax-documents",
			"tax-year-position",
		},
	}

	allScopes := planning.AllViewScopes()
	if len(allScopes) != 6 {
		t.Fatalf("AllViewScopes() len = %d, want 6", len(allScopes))
	}

	for _, scope := range allScopes {
		wantAllowed, ok := wantAllowedByScope[scope]
		if !ok {
			t.Fatalf("missing parity expectation for scope %q", scope)
		}
		allowedSet := make(map[string]bool, len(wantAllowed))
		for _, d := range wantAllowed {
			allowedSet[d] = true
		}

		gotCoveredForScope := planning.AuditLogCoveredDomainsForScope(scope)
		if !reflect.DeepEqual(gotCoveredForScope, wantAllowed) {
			t.Errorf("AuditLogCoveredDomainsForScope(%q) = %v, want %v", scope, gotCoveredForScope, wantAllowed)
		}

		gotOmitted := planning.ScopePolicyOmittedDomains(scope)
		wantOmitted := wantOmittedByScope[scope]
		if !reflect.DeepEqual(gotOmitted, wantOmitted) {
			t.Errorf("ScopePolicyOmittedDomains(%q) = %v, want %v", scope, gotOmitted, wantOmitted)
		}

		meta, err := planning.NewScopeProjectionMeta(scope)
		if err != nil {
			t.Fatalf("NewScopeProjectionMeta(%q) unexpected error: %v", scope, err)
		}
		if err := meta.Validate(); err != nil {
			t.Fatalf("NewScopeProjectionMeta(%q).Validate() unexpected error: %v", scope, err)
		}
		if meta.ViewScope != scope ||
			!reflect.DeepEqual(meta.PolicyOmittedDomains, wantOmitted) ||
			meta.AuthorizationBoundaryNotice != planning.ViewScopeAuthorizationBoundaryNotice {
			t.Errorf("NewScopeProjectionMeta(%q) = %+v, want viewScope=%q omitted=%v notice=%q",
				scope, meta, scope, wantOmitted, planning.ViewScopeAuthorizationBoundaryNotice)
		}

		omittedSet := make(map[string]bool, len(gotOmitted))
		for _, tok := range gotOmitted {
			omittedSet[tok] = true
		}

		for _, domain := range covered {
			gotAllow := planning.ScopeAllowsAuditDomain(scope, domain)
			if gotAllow != allowedSet[domain] {
				t.Errorf("ScopeAllowsAuditDomain(%q, %q) = %v, want %v", scope, domain, gotAllow, allowedSet[domain])
			}

			if scope == planning.ViewScopeFull {
				// (d) Allowed domain under full scope must not appear omitted.
				if omittedSet[domain] {
					t.Errorf("full scope lists allowed domain %q in ScopePolicyOmittedDomains", domain)
				}
				continue
			}

			disp, ok := dispositions[domain][scope]
			if !ok {
				t.Fatalf("auditDomainScopeDispositions[%q] missing entry for restricted scope %q", domain, scope)
			}
			if !disp.Defined {
				t.Errorf("auditDomainScopeDispositions[%q][%q] is not explicitly defined", domain, scope)
			}
			if disp.Allow != gotAllow {
				t.Errorf("disposition table mismatch for (%q, %q): table.Allow=%v, ScopeAllowsAuditDomain=%v", scope, domain, disp.Allow, gotAllow)
			}

			if disp.Allow {
				// (d) Zero allowed (scope, domain) pairs appear as omitted or
				// declare a contradictory omission token.
				if disp.OmittedToken != "" {
					t.Errorf("allowed pair (%q, %q) declares non-empty omittedToken %q", scope, domain, disp.OmittedToken)
				}
				if omittedSet[domain] {
					t.Errorf("allowed pair (%q, %q) contradicts ScopePolicyOmittedDomains(%q): domain appears omitted", scope, domain, scope)
				}
			} else {
				// (c) Every denied (scope, domain) pair has its declared omission
				// token present in ScopePolicyOmittedDomains(scope).
				if disp.EffectiveOmittedToken == "" {
					t.Errorf("denied pair (%q, %q) has empty effective omitted token", scope, domain)
				}
				if !omittedSet[disp.EffectiveOmittedToken] {
					t.Errorf("denied pair (%q, %q) omission token %q missing from ScopePolicyOmittedDomains(%q) = %v",
						scope, domain, disp.EffectiveOmittedToken, scope, gotOmitted)
				}
			}
		}
	}

	// Verify explicit alias mapping for cpa / ownership-edge.
	cpaOwnership := dispositions["ownership-edge"][planning.ViewScopeCPA]
	if !cpaOwnership.Defined || cpaOwnership.Allow || cpaOwnership.OmittedToken != "ownership-beneficiaries" || cpaOwnership.EffectiveOmittedToken != "ownership-beneficiaries" {
		t.Fatalf("cpa/ownership-edge disposition = %+v, want explicit deny with alias 'ownership-beneficiaries'", cpaOwnership)
	}

	// (e) Fail-closed behavior on unknown scopes ('', 'bogus') and unknown
	// domains ('not-a-domain') even under ViewScopeFull.
	unknownScopes := []planning.ViewScope{"", "bogus", "FULL", " cpa"}
	unknownDomains := []string{"not-a-domain", "", "bank-register", "ownership-beneficiaries"}

	for _, badScope := range unknownScopes {
		for _, domain := range append(slices.Clone(covered), unknownDomains...) {
			if planning.ScopeAllowsAuditDomain(badScope, domain) {
				t.Errorf("ScopeAllowsAuditDomain(%q, %q) = true, want false (fail closed)", badScope, domain)
			}
		}
		if got := planning.AuditLogCoveredDomainsForScope(badScope); got == nil || len(got) != 0 {
			t.Errorf("AuditLogCoveredDomainsForScope(%q) = %#v, want non-nil empty slice", badScope, got)
		}
		if got := planning.ScopePolicyOmittedDomains(badScope); !reflect.DeepEqual(got, []string{"all"}) {
			t.Errorf("ScopePolicyOmittedDomains(%q) = %v, want [all]", badScope, got)
		}
		if _, err := planning.NewScopeProjectionMeta(badScope); err == nil {
			t.Errorf("NewScopeProjectionMeta(%q) succeeded, want ErrInvalidInput", badScope)
		} else {
			assertViewScopeInvalidPointer(t, err, "/viewScope")
		}
	}

	for _, scope := range allScopes {
		for _, badDomain := range unknownDomains {
			if planning.ScopeAllowsAuditDomain(scope, badDomain) {
				t.Errorf("ScopeAllowsAuditDomain(%q, %q) = true, want false (fail closed)", scope, badDomain)
			}
		}
	}
}
