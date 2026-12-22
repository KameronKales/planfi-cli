package planning_test

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

const (
	packetTestSHA6 = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	packetTestSHA7 = "1111111111111111111111111111111111111111111111111111111111111111"
)

func seedWorkedOwnershipEstateHousehold(t *testing.T, reverseOrder bool) *planning.Household {
	t.Helper()
	h := seedFullWorkedCase3Household(t, reverseOrder)
	ctx := context.Background()

	// Add an irrevocable trust entity + instrument, a non-round bps beneficiary split,
	// a trust document, and a W-2 tax document to cover all estate checklist and
	// tax-document exclusion requirements.
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload: planning.HouseholdEntity{
			ID:          "irrev-trust-entity",
			Kind:        planning.HouseholdEntityTrust,
			DisplayName: "Example Irrevocable Life Insurance Trust",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(irrev-trust-entity): %v", err)
	}
	if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
		Payload: planning.EstateInstrument{
			ID:          "irrev-trust",
			Kind:        planning.EstateInstrumentIrrevocableTrust,
			SubjectRefs: []planning.AssetRef{"entity:irrev-trust-entity"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleGrantor, EntityRef: "entity:alice", Priority: 1},
				{Role: planning.EstateRoleTrustee, EntityRef: "entity:bob", Priority: 1},
				{Role: planning.EstateRoleSuccessorTrustee, EntityRef: "entity:child", Priority: 2},
			},
		},
		EffectiveAt: "2025-01-15",
	}); err != nil {
		t.Fatalf("SaveEstateInstrument(irrev-trust): %v", err)
	}

	// Update acct-401k edge with exact non-round bps split (3333 / 6667) on contingent tier
	// while keeping primary bob 10000 so OwnershipPacket/EstatePacket display exact bps.
	existing401k, err := h.GetOwnershipEdge(ctx, "account:acct-401k")
	if err != nil {
		t.Fatalf("GetOwnershipEdge(acct-401k): %v", err)
	}
	if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
		ExpectedRevision: existing401k.Revision,
		Payload: planning.OwnershipEdge{
			AssetRef:       "account:acct-401k",
			CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alice"}},
			TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alice"}},
			FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
			Owners:         []planning.OwnershipShare{{EntityRef: "entity:alice", Bps: 10000}},
			Beneficiaries: planning.BeneficiaryDesignations{
				Applicability: planning.BeneficiaryApplicabilityDesignated,
				Primary:       []planning.OwnershipShare{{EntityRef: "entity:bob", Bps: 10000}},
				Contingent: []planning.OwnershipShare{
					{EntityRef: "entity:child", Bps: 3333},
					{EntityRef: "entity:child-2", Bps: 6667},
				},
			},
			VerifiedAsOf: "2026-01-15",
		},
		EffectiveAt: "2025-03-01",
	}); err != nil {
		t.Fatalf("SaveOwnershipEdge(acct-401k): %v", err)
	}

	extraDocs := []planning.DocumentRef{
		{
			ID:            "doc-trust-inst",
			Kind:          planning.DocumentKindTrust,
			Title:         "Executed Revocable Trust Agreement",
			URI:           "file:///Users/alice/vault/trust.pdf",
			SHA256:        packetTestSHA6,
			EffectiveDate: "2025-01-15",
			VerifiedAt:    "2026-01-15T12:00:00Z",
			LinkedRefs:    []planning.AssetRef{"entity:family-trust"},
		},
		{
			ID:            "doc-w2",
			Kind:          planning.DocumentKindW2,
			Title:         "CANARY_W2_TAX_FORM",
			URI:           "file:///Users/alice/vault/w2.pdf",
			SHA256:        packetTestSHA7,
			EffectiveDate: "2026-01-31",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
	}
	if reverseOrder {
		slices.Reverse(extraDocs)
	}
	for _, doc := range extraDocs {
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			Payload:     doc,
			EffectiveAt: doc.EffectiveDate,
		}); err != nil {
			t.Fatalf("SaveDocumentRef(%s): %v", doc.ID, err)
		}
	}

	return h
}

func TestOwnershipPacketRequestValidation(t *testing.T) {
	var valid planning.OwnershipPacketRequest
	if err := json.Unmarshal([]byte(`{"asOf":"2026-06-15"}`), &valid); err != nil {
		t.Fatalf("valid unmarshal failed: %v", err)
	}
	if got := valid.EffectiveViewScope(); got != planning.ViewScopeEstateAttorney {
		t.Fatalf("default EffectiveViewScope = %q, want %q", got, planning.ViewScopeEstateAttorney)
	}

	cases := []struct {
		name    string
		raw     string
		wantPtr string
	}{
		{name: "missing_asOf", raw: `{}`, wantPtr: "/asOf"},
		{name: "invalid_asOf", raw: `{"asOf":"2026-02-30"}`, wantPtr: "/asOf"},
		{name: "unknown_scope", raw: `{"asOf":"2026-06-15","viewScope":"admin"}`, wantPtr: "/viewScope"},
		{name: "blank_scope", raw: `{"asOf":"2026-06-15","viewScope":""}`, wantPtr: "/viewScope"},
		{name: "null_scope", raw: `{"asOf":"2026-06-15","viewScope":null}`, wantPtr: "/viewScope"},
		{name: "bad_property_slug", raw: `{"asOf":"2026-06-15","realEstateMarketValues":{"BAD SLUG":"100.00"}}`, wantPtr: "/realEstateMarketValues/BAD SLUG"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var req planning.OwnershipPacketRequest
			err := json.Unmarshal([]byte(tc.raw), &req)
			assertGraphInvalidPointer(t, err, tc.wantPtr)
		})
	}
}

func TestEstatePacketRequestValidation(t *testing.T) {
	var valid planning.EstatePacketRequest
	if err := json.Unmarshal([]byte(`{"asOf":"2026-06-15"}`), &valid); err != nil {
		t.Fatalf("valid unmarshal failed: %v", err)
	}
	if got := valid.EffectiveViewScope(); got != planning.ViewScopeEstateAttorney {
		t.Fatalf("default EffectiveViewScope = %q, want %q", got, planning.ViewScopeEstateAttorney)
	}

	cases := []struct {
		name    string
		raw     string
		wantPtr string
	}{
		{name: "missing_asOf", raw: `{}`, wantPtr: "/asOf"},
		{name: "unknown_scope", raw: `{"asOf":"2026-06-15","viewScope":"root"}`, wantPtr: "/viewScope"},
		{name: "blank_scope", raw: `{"asOf":"2026-06-15","viewScope":""}`, wantPtr: "/viewScope"},
		{name: "null_scope", raw: `{"asOf":"2026-06-15","viewScope":null}`, wantPtr: "/viewScope"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var req planning.EstatePacketRequest
			err := json.Unmarshal([]byte(tc.raw), &req)
			assertGraphInvalidPointer(t, err, tc.wantPtr)
		})
	}
}

func TestOwnershipPacketWorkedCaseAndStandaloneSVGParity(t *testing.T) {
	ctx := context.Background()
	h1 := seedWorkedOwnershipEstateHousehold(t, false)
	h2 := seedWorkedOwnershipEstateHousehold(t, true)

	req := planning.OwnershipPacketRequest{
		AsOf: "2026-06-15",
		RealEstateMarketValues: map[string]planning.USD{
			"home": planning.USDFromCents(45_000_000),
		},
	}

	pkt1, err := h1.BuildOwnershipPacket(ctx, req)
	if err != nil {
		t.Fatalf("BuildOwnershipPacket(h1): %v", err)
	}
	pkt2, err := h2.BuildOwnershipPacket(ctx, req)
	if err != nil {
		t.Fatalf("BuildOwnershipPacket(h2): %v", err)
	}

	// Insertion-order invariance across reverse-seeded store.
	raw1, err := json.Marshal(pkt1)
	if err != nil {
		t.Fatalf("marshal pkt1: %v", err)
	}
	raw2, err := json.Marshal(pkt2)
	if err != nil {
		t.Fatalf("marshal pkt2: %v", err)
	}
	if !bytes.Equal(raw1, raw2) {
		t.Fatalf("OwnershipPacket is not insertion-order invariant")
	}

	// Default scope must be estate_attorney.
	if pkt1.ScopeMeta.ViewScope != planning.ViewScopeEstateAttorney {
		t.Fatalf("default scope = %q, want %q", pkt1.ScopeMeta.ViewScope, planning.ViewScopeEstateAttorney)
	}

	// Standalone SVG parity with RenderHouseholdGraphSVG(pkt1.Graph).
	standaloneSVG, err := planning.RenderHouseholdGraphSVG(pkt1.Graph)
	if err != nil {
		t.Fatalf("RenderHouseholdGraphSVG: %v", err)
	}
	if pkt1.SVG != standaloneSVG {
		t.Fatalf("OwnershipPacket.SVG differs from standalone RenderHouseholdGraphSVG")
	}
	if !strings.HasPrefix(pkt1.SVG, "<svg ") || !strings.Contains(pkt1.SVG, "</svg>") {
		t.Fatalf("OwnershipPacket.SVG is not valid <svg> markup")
	}

	// Verify exact-bps formatting (5000 -> 50.00%, 3333 -> 33.33%, 6667 -> 66.67%).
	var foundTaxable bool
	for _, row := range pkt1.AssetTitling {
		if row.AssetRef == "account:acct-taxable" {
			foundTaxable = true
			if row.FundingStatus != planning.OwnershipFundingPending {
				t.Fatalf("acct-taxable fundingStatus = %q, want pending", row.FundingStatus)
			}
			if len(row.Owners) != 2 || row.Owners[0].Bps != 5000 || row.Owners[0].Percent != "50.00%" || row.Owners[1].Bps != 5000 || row.Owners[1].Percent != "50.00%" {
				t.Fatalf("unexpected acct-taxable owners: %+v", row.Owners)
			}
			if !slices.Contains(row.FindingCodes, planning.OwnershipFindingPendingTrustRetitling) {
				t.Fatalf("expected pending_trust_retitling on acct-taxable, got %v", row.FindingCodes)
			}
		}
	}
	if !foundTaxable {
		t.Fatalf("missing account:acct-taxable in OwnershipPacket.AssetTitling")
	}

	var found401kBen, foundHomePolicyBen bool
	for _, row := range pkt1.Beneficiaries {
		if row.AssetRef == "account:acct-401k" && row.Source == "ownership_edge" {
			found401kBen = true
			if len(row.Primary) != 1 || row.Primary[0].Bps != 10000 || row.Primary[0].Percent != "100.00%" {
				t.Fatalf("unexpected 401k primary beneficiaries: %+v", row.Primary)
			}
			if len(row.Contingent) != 2 || row.Contingent[0].Bps != 3333 || row.Contingent[0].Percent != "33.33%" || row.Contingent[1].Bps != 6667 || row.Contingent[1].Percent != "66.67%" {
				t.Fatalf("unexpected 401k contingent beneficiaries: %+v", row.Contingent)
			}
		}
		if row.AssetRef == "policy:pol-home" && row.Source == "insurance_policy" {
			foundHomePolicyBen = true
			if len(row.Primary) != 1 || row.Primary[0].Bps != 10000 || row.Primary[0].Percent != "100.00%" {
				t.Fatalf("unexpected pol-home primary beneficiaries: %+v", row.Primary)
			}
		}
	}
	if !found401kBen || !foundHomePolicyBen {
		t.Fatalf("missing expected beneficiary rows: 401k=%v pol-home=%v", found401kBen, foundHomePolicyBen)
	}

	// Verify OwnershipAudit findings are surfaced.
	if pkt1.OwnershipAudit.AssetsReviewed == 0 || len(pkt1.OwnershipAudit.Findings) == 0 {
		t.Fatalf("expected non-empty OwnershipAudit findings, got %+v", pkt1.OwnershipAudit)
	}

	// Verify unvalued cabin appears in completeness.missingInputs while valued home does not.
	if pkt1.Completeness.Complete {
		t.Fatalf("expected incomplete due to unvalued cabin & art")
	}
	if !slices.Contains(pkt1.Completeness.MissingInputs, "property:cabin") {
		t.Fatalf("expected property:cabin in missingInputs, got %v", pkt1.Completeness.MissingInputs)
	}
	if slices.Contains(pkt1.Completeness.MissingInputs, "property:home") {
		t.Fatalf("did not expect valued property:home in missingInputs")
	}
}

func TestEstatePacketWorkedCaseCompleteSchedule(t *testing.T) {
	ctx := context.Background()
	h1 := seedWorkedOwnershipEstateHousehold(t, false)
	h2 := seedWorkedOwnershipEstateHousehold(t, true)

	req := planning.EstatePacketRequest{
		AsOf: "2026-06-15",
		RealEstateMarketValues: map[string]planning.USD{
			"home": planning.USDFromCents(45_000_000),
		},
	}

	pkt1, err := h1.BuildEstatePacket(ctx, req)
	if err != nil {
		t.Fatalf("BuildEstatePacket(h1): %v", err)
	}
	pkt2, err := h2.BuildEstatePacket(ctx, req)
	if err != nil {
		t.Fatalf("BuildEstatePacket(h2): %v", err)
	}

	// Insertion-order invariance.
	raw1, _ := json.Marshal(pkt1)
	raw2, _ := json.Marshal(pkt2)
	if !bytes.Equal(raw1, raw2) {
		t.Fatalf("EstatePacket is not insertion-order invariant")
	}

	// Default scope & SVG parity.
	if pkt1.ScopeMeta.ViewScope != planning.ViewScopeEstateAttorney {
		t.Fatalf("default scope = %q, want %q", pkt1.ScopeMeta.ViewScope, planning.ViewScopeEstateAttorney)
	}
	standaloneSVG, err := planning.RenderHouseholdGraphSVG(pkt1.Graph)
	if err != nil {
		t.Fatalf("RenderHouseholdGraphSVG: %v", err)
	}
	if pkt1.SVG != standaloneSVG {
		t.Fatalf("EstatePacket.SVG differs from standalone RenderHouseholdGraphSVG")
	}

	// Verify all 5 EstateInstrument kinds + guardian wards are present.
	kindsSeen := make(map[planning.EstateInstrumentKind]bool)
	var foundGuardianWards int
	for _, inst := range pkt1.EstateInstruments {
		kindsSeen[inst.Kind] = true
		for _, appt := range inst.Appointments {
			if appt.Role == planning.EstateRoleGuardian && appt.WardRef != "" && appt.WardName != "" {
				foundGuardianWards++
			}
		}
	}
	for _, wantKind := range []planning.EstateInstrumentKind{
		planning.EstateInstrumentRevocableTrust,
		planning.EstateInstrumentIrrevocableTrust,
		planning.EstateInstrumentWill,
		planning.EstateInstrumentFinPOA,
		planning.EstateInstrumentMedPOA,
	} {
		if !kindsSeen[wantKind] {
			t.Fatalf("EstatePacket missing instrument kind %q", wantKind)
		}
	}
	if foundGuardianWards != 2 {
		t.Fatalf("expected 2 guardian ward appointments, got %d", foundGuardianWards)
	}

	// Verify TrustFundingAudit covers funded, pending, and intentionally_outside.
	fundingSeen := make(map[planning.OwnershipFundingStatus]bool)
	for _, row := range pkt1.TrustFundingAudit {
		fundingSeen[row.FundingStatus] = true
	}
	for _, status := range []planning.OwnershipFundingStatus{
		planning.OwnershipFundingFunded,
		planning.OwnershipFundingPending,
		planning.OwnershipFundingIntentionallyOutside,
	} {
		if !fundingSeen[status] {
			t.Fatalf("TrustFundingAudit missing fundingStatus %q", status)
		}
	}

	// Verify PropertyDeeds: home has linked active deed (URI stripped) & known valuation;
	// cabin has unknown valuation (never $200,000 purchasePrice) and no deed.
	if len(pkt1.PropertyDeeds) != 2 {
		t.Fatalf("expected 2 property deeds rows, got %d", len(pkt1.PropertyDeeds))
	}
	for _, pd := range pkt1.PropertyDeeds {
		switch pd.PropertyID {
		case "home":
			if v, ok := pd.Valuation.Value(); !ok || v.Cents() != 45_000_000 {
				t.Fatalf("home valuation = (%v, %v), want $450,000.00", v, ok)
			}
			if !pd.HasActiveDeed || len(pd.DeedDocuments) != 1 || pd.DeedDocuments[0].Document.URI != "" {
				t.Fatalf("unexpected home deeds: %+v", pd.DeedDocuments)
			}
		case "cabin":
			if _, ok := pd.Valuation.Value(); ok {
				t.Fatalf("unvalued cabin must have Known=false, never purchasePrice")
			}
			if pd.HasActiveDeed || len(pd.DeedDocuments) != 0 {
				t.Fatalf("expected no deed on cabin, got %+v", pd.DeedDocuments)
			}
		}
	}

	// Verify InsurancePolicies: policyNumber stripped under estate_attorney, owner/beneficiaries present.
	if len(pkt1.InsurancePolicies) != 3 {
		t.Fatalf("expected 3 insurance policies, got %d", len(pkt1.InsurancePolicies))
	}
	for _, pol := range pkt1.InsurancePolicies {
		if pol.PolicyNumber != "" {
			t.Fatalf("estate_attorney leaked policyNumber %q on %s", pol.PolicyNumber, pol.PolicyID)
		}
	}

	// Verify DocumentChecklist: ONLY trust, will, poa, deed, policy_dec; URI stripped; no 1040/W-2.
	docKinds := make(map[planning.DocumentKind]bool)
	for _, row := range pkt1.DocumentChecklist {
		docKinds[row.Document.Kind] = true
		if row.Document.URI != "" {
			t.Fatalf("estate_attorney leaked URI %q on doc %s", row.Document.URI, row.Document.ID)
		}
		if row.Document.Kind == planning.DocumentKind1040 || row.Document.Kind == planning.DocumentKindW2 {
			t.Fatalf("estate_attorney leaked tax document %s (%s)", row.Document.ID, row.Document.Kind)
		}
	}
	for _, wantKind := range []planning.DocumentKind{
		planning.DocumentKindTrust,
		planning.DocumentKindWill,
		planning.DocumentKindPOA,
		planning.DocumentKindDeed,
		planning.DocumentKindPolicyDec,
	} {
		if !docKinds[wantKind] {
			t.Fatalf("EstatePacket.DocumentChecklist missing kind %q", wantKind)
		}
	}

	// Verify AdvisorContacts: ONLY estate_attorney role, notes stripped.
	if len(pkt1.AdvisorContacts) != 1 || pkt1.AdvisorContacts[0].ID != "adv-attorney" {
		t.Fatalf("unexpected AdvisorContacts: %+v", pkt1.AdvisorContacts)
	}
	if pkt1.AdvisorContacts[0].Notes != "" {
		t.Fatalf("estate_attorney leaked advisor notes %q", pkt1.AdvisorContacts[0].Notes)
	}
}

func TestOwnershipPacketAndEstatePacketWorkedCase3NegativeControl(t *testing.T) {
	ctx := context.Background()
	h := seedWorkedOwnershipEstateHousehold(t, false)

	ownPkt, err := h.BuildOwnershipPacket(ctx, planning.OwnershipPacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildOwnershipPacket: %v", err)
	}
	estPkt, err := h.BuildEstatePacket(ctx, planning.EstatePacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildEstatePacket: %v", err)
	}

	ownJSON, err := json.Marshal(ownPkt)
	if err != nil {
		t.Fatalf("marshal OwnershipPacket: %v", err)
	}
	estJSON, err := json.Marshal(estPkt)
	if err != nil {
		t.Fatalf("marshal EstatePacket: %v", err)
	}

	// Worked Case 3 estate_attorney forbidden canaries: 0 bytes across both packets.
	forbidden := []string{
		"CANARY_CARD_SWIPE",
		"CANARY_FITID",
		"canary-fitid-999",
		"CANARY_ACCT",
		"canary-acct-8842",
		"7391",
		"CANARY-UTIL",
		"CANARY_BILL_NOTE",
		"CANARY_POL_44210",
		"POL-HOME-99",
		"POL-OLD-01",
		"CANARY_LOCAL_URI",
		"file:///Users/alice",
		"CANARY_ADVISOR_PRIVATE_NOTE",
		"CANARY_ATTORNEY_PRIVATE_NOTE",
		"CANARY_INS_PRIVATE_NOTE",
		"CANARY_CUSTODY_SAFE_LOCATION",
		"CANARY_CUSTODY_BIZ",
		"doc-1040",
		"2025 Federal Return",
		"doc-w2",
		"CANARY_W2_TAX_FORM",
		"adv-cpa",
		"adv-ins",
	}
	for _, needle := range forbidden {
		if strings.Contains(string(ownJSON), needle) {
			t.Fatalf("OwnershipPacket (estate_attorney) leaked forbidden canary %q", needle)
		}
		if strings.Contains(string(estJSON), needle) {
			t.Fatalf("EstatePacket (estate_attorney) leaked forbidden canary %q", needle)
		}
	}

	// Positive retention under estate_attorney: med_poa and ownership/beneficiary edges MUST remain.
	for _, want := range []string{"med-poa-canary", "med_poa", "50.00%", "33.33%", "66.67%", "CANARY_MED_POA_DIRECTIVE"} {
		if !strings.Contains(string(ownJSON), want) {
			t.Fatalf("OwnershipPacket (estate_attorney) missing retained token %q", want)
		}
		if !strings.Contains(string(estJSON), want) {
			t.Fatalf("EstatePacket (estate_attorney) missing retained token %q", want)
		}
	}

	// Zero-existence-oracle: adding excluded records (bank swipes, 1040/W-2 docs, CPA advisor,
	// utility bill) MUST produce byte-identical estate_attorney packets.
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "extra-fitid-2",
		Destination: "extra-checking-99",
		Date:        "2026-06-12",
		Payee:       "EXTRA_DAILY_COFFEE_SWIPE",
		Amount:      planning.USDFromCents(-650),
	}); err != nil {
		t.Fatalf("SaveManualPosting(extra): %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "doc-1040-extra",
			Kind:          planning.DocumentKind1040,
			TaxYear:       2024,
			Title:         "2024 Federal Return",
			URI:           "file:///Users/alice/vault/1040-2024.pdf",
			SHA256:        packetTestSHA7,
			EffectiveDate: "2025-04-15",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		EffectiveAt: "2025-04-15",
	}); err != nil {
		t.Fatalf("SaveDocumentRef(doc-1040-extra): %v", err)
	}
	if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
		Payload: planning.AdvisorContact{
			ID:    "adv-cpa-2",
			Role:  planning.AdvisorRoleCPA,
			Name:  "Extra CPA",
			Notes: "EXTRA_CPA_SECRET",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveAdvisorContact(extra): %v", err)
	}

	ownAfter, err := h.BuildOwnershipPacket(ctx, planning.OwnershipPacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildOwnershipPacket(after): %v", err)
	}
	estAfter, err := h.BuildEstatePacket(ctx, planning.EstatePacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildEstatePacket(after): %v", err)
	}
	ownAfterJSON, _ := json.Marshal(ownAfter)
	estAfterJSON, _ := json.Marshal(estAfter)
	if !bytes.Equal(ownJSON, ownAfterJSON) {
		t.Fatalf("OwnershipPacket violated zero-existence-oracle after adding excluded records")
	}
	if !bytes.Equal(estJSON, estAfterJSON) {
		t.Fatalf("EstatePacket violated zero-existence-oracle after adding excluded records")
	}

	// Explicit --scope full retains policyNumber, URI, and advisor notes while still
	// respecting the EstatePacket document/advisor role focus.
	estFull, err := h.BuildEstatePacket(ctx, planning.EstatePacketRequest{
		AsOf:      "2026-06-15",
		ViewScope: planning.ViewScopeFull,
	})
	if err != nil {
		t.Fatalf("BuildEstatePacket(full): %v", err)
	}
	estFullJSON, _ := json.Marshal(estFull)
	for _, wantFull := range []string{"CANARY_POL_44210", "CANARY_LOCAL_URI", "CANARY_ATTORNEY_PRIVATE_NOTE"} {
		if !strings.Contains(string(estFullJSON), wantFull) {
			t.Fatalf("EstatePacket(full) missing expected unredacted field %q", wantFull)
		}
	}

	// Explicit narrower scopes fail closed: cpa omits med_poa, policies, and beneficiaries;
	// insurance_broker omits ownership edges and estate instruments.
	ownCPA, err := h.BuildOwnershipPacket(ctx, planning.OwnershipPacketRequest{
		AsOf:      "2026-06-15",
		ViewScope: planning.ViewScopeCPA,
	})
	if err != nil {
		t.Fatalf("BuildOwnershipPacket(cpa): %v", err)
	}
	if len(ownCPA.Beneficiaries) != 0 || len(ownCPA.OwnershipAudit.Findings) != 0 {
		t.Fatalf("cpa scope should omit beneficiaries and ownership audit findings, got bens=%d findings=%d", len(ownCPA.Beneficiaries), len(ownCPA.OwnershipAudit.Findings))
	}
	ownCPAJSON, _ := json.Marshal(ownCPA)
	if strings.Contains(string(ownCPAJSON), "med-poa-canary") || strings.Contains(string(ownCPAJSON), "CANARY_MED_POA") {
		t.Fatalf("OwnershipPacket(cpa) leaked medical POA")
	}

	estBroker, err := h.BuildEstatePacket(ctx, planning.EstatePacketRequest{
		AsOf:      "2026-06-15",
		ViewScope: planning.ViewScopeInsuranceBroker,
	})
	if err != nil {
		t.Fatalf("BuildEstatePacket(insurance_broker): %v", err)
	}
	if len(estBroker.TrustFundingAudit) != 0 || len(estBroker.EstateInstruments) != 0 || len(estBroker.AdvisorContacts) != 0 {
		t.Fatalf("insurance_broker scope should omit trust funding, estate instruments, and attorney contacts")
	}
}

func TestOwnershipPacketAndEstatePacketEmptyHouseholdAndErrorSanitization(t *testing.T) {
	ctx := context.Background()
	h := graphNewHousehold(t)

	ownPkt, err := h.BuildOwnershipPacket(ctx, planning.OwnershipPacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildOwnershipPacket(empty): %v", err)
	}
	if ownPkt.Entities == nil || ownPkt.EstateInstruments == nil || ownPkt.AssetTitling == nil || ownPkt.Beneficiaries == nil || ownPkt.OwnershipAudit.Findings == nil {
		t.Fatalf("expected non-nil empty slices in OwnershipPacket")
	}
	if !strings.Contains(ownPkt.SVG, `data-empty="true"`) {
		t.Fatalf("expected empty fallback SVG for empty household")
	}

	estPkt, err := h.BuildEstatePacket(ctx, planning.EstatePacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildEstatePacket(empty): %v", err)
	}
	if estPkt.TrustFundingAudit == nil || estPkt.EstateInstruments == nil || estPkt.PropertyDeeds == nil || estPkt.InsurancePolicies == nil || estPkt.DocumentChecklist == nil || estPkt.AdvisorContacts == nil {
		t.Fatalf("expected non-nil empty slices in EstatePacket")
	}

	// Corrupt stored document with sensitive URI must be sanitized under estate_attorney.
	store := memory.New()
	if err := store.Update(ctx, func(tx household.Writer) error {
		corruptPayload := []byte(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":{"id":"doc-bad","kind":"poa","poaType":"medical","title":"CANARY_CORRUPT_TITLE","uri":"file:///Users/alice/CANARY_SECRET_PATH.pdf","sha256":"bad-sha","effectiveDate":"2026-01-01","linkedRefs":[]}}`)
		return tx.Put(household.Key{Collection: "v1/documentrefrev", Parts: []string{"doc-bad", storage.FormatRevisionKey(1)}}, corruptPayload)
	}); err != nil {
		t.Fatalf("seed corrupt doc: %v", err)
	}
	corruptH, err := planning.WithStore(store)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	_, err = corruptH.BuildEstatePacket(ctx, planning.EstatePacketRequest{AsOf: "2026-06-15"})
	if err == nil {
		t.Fatalf("expected error on corrupt stored document")
	}
	for _, secret := range []string{"CANARY_CORRUPT_TITLE", "CANARY_SECRET_PATH", "doc-bad", "file:///"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("sanitized EstatePacket error leaked %q: %v", secret, err)
		}
	}
}
