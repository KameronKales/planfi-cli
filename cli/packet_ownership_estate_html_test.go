package cli

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

var (
	htmlTagRe       = regexp.MustCompile(`<[^>]+>`)
	htmlEventAttrRe = regexp.MustCompile(`(?i)\s+on[a-z]+\s*=`)
	htmlExternalRe  = regexp.MustCompile(`(?i)(?:https?://|<link\b|<img\b|<iframe\b|@import\b|url\s*\(\s*['"]?https?|\bsrc\s*=|\bhref\s*=)`)
)

func seedPacketHTMLWorkedHousehold(t *testing.T) *planning.Household {
	t.Helper()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	ctx := context.Background()
	boolTrue := true
	usdZero := planning.USDFromCents(0)

	for _, ent := range []planning.HouseholdEntity{
		{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Example"},
		{ID: "bob", Kind: planning.HouseholdEntityPerson, DisplayName: "Bob Example"},
		{ID: "child", Kind: planning.HouseholdEntityPerson, DisplayName: "Charlie Example"},
		{ID: "child-2", Kind: planning.HouseholdEntityPerson, DisplayName: "Dana Example"},
		{ID: "family-trust", Kind: planning.HouseholdEntityTrust, DisplayName: "Example Family Revocable Trust"},
		{ID: "irrev-trust-entity", Kind: planning.HouseholdEntityTrust, DisplayName: "Example Irrevocable Trust"},
	} {
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{Payload: ent, EffectiveAt: "2025-01-01"}); err != nil {
			t.Fatalf("SaveHouseholdEntity(%s): %v", ent.ID, err)
		}
	}

	for _, inst := range []planning.EstateInstrument{
		{
			ID:          "rev-trust",
			Kind:        planning.EstateInstrumentRevocableTrust,
			SubjectRefs: []planning.AssetRef{"entity:family-trust"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleGrantor, EntityRef: "entity:alice", Priority: 1},
				{Role: planning.EstateRoleTrustee, EntityRef: "entity:alice", Priority: 1},
				{Role: planning.EstateRoleSuccessorTrustee, EntityRef: "entity:bob", Priority: 2},
			},
		},
		{
			ID:          "irrev-trust",
			Kind:        planning.EstateInstrumentIrrevocableTrust,
			SubjectRefs: []planning.AssetRef{"entity:irrev-trust-entity"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleTrustee, EntityRef: "entity:bob", Priority: 1},
			},
		},
		{
			ID:          "family-will",
			Kind:        planning.EstateInstrumentWill,
			SubjectRefs: []planning.AssetRef{"entity:alice"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleExecutor, EntityRef: "entity:bob", Priority: 1},
				{Role: planning.EstateRoleGuardian, EntityRef: "entity:bob", Priority: 1, WardRef: "entity:child"},
			},
		},
		{
			ID:          "fin-poa",
			Kind:        planning.EstateInstrumentFinPOA,
			SubjectRefs: []planning.AssetRef{"entity:alice"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleAgent, EntityRef: "entity:bob", Priority: 1},
			},
		},
		{
			ID:          "med-poa-canary",
			Kind:        planning.EstateInstrumentMedPOA,
			SubjectRefs: []planning.AssetRef{"entity:alice"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleAgent, EntityRef: "entity:bob", Priority: 1},
			},
		},
	} {
		if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{Payload: inst, EffectiveAt: "2025-01-15"}); err != nil {
			t.Fatalf("SaveEstateInstrument(%s): %v", inst.ID, err)
		}
	}

	for _, acct := range []planning.InvestmentAccount{
		{
			ID:          "acct-taxable",
			Name:        "Joint Taxable Brokerage",
			Owners:      []string{"Alice", "Bob"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(25_000_000)),
		},
		{
			ID:          "acct-401k",
			Name:        "Alice 401(k)",
			Owners:      []string{"Alice"},
			Institution: "Fidelity",
			Kind:        "401k",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(15_000_000)),
		},
	} {
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct}); err != nil {
			t.Fatalf("SaveInvestmentAccount(%s): %v", acct.ID, err)
		}
	}

	for _, prop := range []planning.RealEstateProperty{
		{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Family Trust",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             planning.USDFromCents(40_000_000),
		},
		{
			ID:            "cabin",
			Name:          "Lake Cabin",
			Kind:          "rental",
			Owner:         "Alice",
			PurchaseDate:  "2022-07-01",
			InServiceDate: "2022-07-01",
			PurchasePrice: planning.USDFromCents(20_000_000),
		},
	} {
		if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop}); err != nil {
			t.Fatalf("SaveRealEstateProperty(%s): %v", prop.ID, err)
		}
	}

	// Utility bill canary + daily bank swipe canary.
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "util-elec",
		Name:      "Home Electric Utility",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2024-01-01",
		Category:  "utilities",
		Amount:    planning.USDFromCents(18_500),
		ObligationMeta: &planning.RecurringObligationMeta{
			LinkedPropertyID:   "home",
			Provider:           "Metro Electric",
			AccountNumberLast4: "7391",
			Autopay:            &boolTrue,
			PaymentMethodRef:   "account:acct-checking",
			PortalURL:          "https://CANARY-UTIL.example/pay",
			Notes:              "CANARY_BILL_NOTE",
		},
	}, ""); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "canary-fitid-999",
		Destination: "canary-acct-8842",
		Date:        "2026-06-10",
		Payee:       "CANARY_CARD_SWIPE_PHARMACY",
		Amount:      planning.USDFromCents(-4250),
	}); err != nil {
		t.Fatalf("SaveManualPosting: %v", err)
	}

	// Known $0.00 vehicle with custodyNote canary.
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:           "car",
			Kind:         planning.OtherAssetVehicle,
			Name:         "Family Sedan",
			ValuationUSD: &usdZero,
			ValuedAsOf:   "2026-06-15",
			CustodyNote:  "CANARY_CUSTODY_SAFE_LOCATION",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}

	// Insurance policy with policyNumber canary and exact-bps beneficiaries.
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		Payload: planning.InsurancePolicy{
			ID:                "pol-life",
			Kind:              planning.InsurancePolicyTermLife,
			Carrier:           "Acme Life Insurance",
			PolicyNumber:      "CANARY_POL_44210",
			EmployerSponsored: false,
			InsuredEntityID:   "alice",
			OwnerEntityID:     "alice",
			CoverageAmount:    planning.USDFromCents(100_000_000),
			Deductible:        planning.USDFromCents(0),
			AnnualPremium:     planning.USDFromCents(95_000),
			RenewalDate:       "2027-01-01",
			TermEndDate:       "2035-01-01",
			Beneficiaries: &planning.PolicyBeneficiaries{
				Primary: []planning.PolicyBeneficiaryShare{
					{EntityID: "bob", Bps: 10000},
				},
				Contingent: []planning.PolicyBeneficiaryShare{
					{EntityID: "child", Bps: 3333},
					{EntityID: "child-2", Bps: 6667},
				},
			},
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}

	// Ownership edges: funded, pending (5000/5000), intentionally_outside, and $0.00 car.
	for _, edge := range []planning.OwnershipEdge{
		{
			AssetRef:       "property:home",
			CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:family-trust"}},
			TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:family-trust"}},
			FundingStatus:  planning.OwnershipFundingFunded,
			Owners:         []planning.OwnershipShare{{EntityRef: "entity:family-trust", Bps: 10000}},
			Beneficiaries:  planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
			VerifiedAsOf:   "2026-01-15",
		},
		{
			AssetRef:       "account:acct-taxable",
			CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alice", "entity:bob"}},
			TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:family-trust"}},
			FundingStatus:  planning.OwnershipFundingPending,
			Owners: []planning.OwnershipShare{
				{EntityRef: "entity:alice", Bps: 5000},
				{EntityRef: "entity:bob", Bps: 5000},
			},
			Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
			TransferEvidence: planning.TransferEvidenceSurvivorship,
			VerifiedAsOf:     "2026-01-15",
		},
		{
			AssetRef:       "other:car",
			CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alice"}},
			TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alice"}},
			FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
			Owners:         []planning.OwnershipShare{{EntityRef: "entity:alice", Bps: 10000}},
			Beneficiaries:  planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
			VerifiedAsOf:   "2026-01-15",
		},
	} {
		if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{Payload: edge, EffectiveAt: "2025-02-01"}); err != nil {
			t.Fatalf("SaveOwnershipEdge(%s): %v", edge.AssetRef, err)
		}
	}

	// Documents: med POA (local URI canary), deed, 1040 & W-2 (must be excluded), will.
	for _, doc := range []planning.DocumentRef{
		{
			ID:            "doc-med-poa",
			Kind:          planning.DocumentKindPOA,
			POAType:       planning.POATypeMedical,
			Title:         "CANARY_MED_POA_DIRECTIVE",
			URI:           "file:///Users/alice/vault/CANARY_LOCAL_URI.pdf",
			SHA256:        strings.Repeat("a", 64),
			EffectiveDate: "2025-01-15",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		{
			ID:            "doc-deed",
			Kind:          planning.DocumentKindDeed,
			Title:         "Primary Residence Trust Deed",
			URI:           "file:///Users/alice/vault/deed.pdf",
			SHA256:        strings.Repeat("b", 64),
			EffectiveDate: "2025-01-20",
			VerifiedAt:    "2026-01-10T12:00:00Z",
			LinkedRefs:    []planning.AssetRef{"property:home"},
		},
		{
			ID:            "doc-1040",
			Kind:          planning.DocumentKind1040,
			TaxYear:       2025,
			Title:         "2025 Federal Return",
			URI:           "file:///Users/alice/vault/1040.pdf",
			SHA256:        strings.Repeat("c", 64),
			EffectiveDate: "2025-04-15",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		{
			ID:            "doc-w2",
			Kind:          planning.DocumentKindW2,
			Title:         "CANARY_W2_TAX_FORM",
			URI:           "file:///Users/alice/vault/w2.pdf",
			SHA256:        strings.Repeat("d", 64),
			EffectiveDate: "2026-01-31",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
	} {
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{Payload: doc, EffectiveAt: doc.EffectiveDate}); err != nil {
			t.Fatalf("SaveDocumentRef(%s): %v", doc.ID, err)
		}
	}

	// Advisor contacts with private notes canary.
	for _, contact := range []planning.AdvisorContact{
		{
			ID:         "adv-attorney",
			Role:       planning.AdvisorRoleEstateAttorney,
			Name:       "Jordan Counsel",
			Firm:       "Estate Law PC",
			Email:      "jordan@estate.example",
			Notes:      "CANARY_ADVISOR_PRIVATE_NOTE",
			LinkedRefs: []planning.AssetRef{"entity:family-trust"},
		},
		{
			ID:    "adv-cpa",
			Role:  planning.AdvisorRoleCPA,
			Name:  "Pat Tax",
			Notes: "CANARY_CPA_PRIVATE_NOTE",
		},
	} {
		if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{Payload: contact, EffectiveAt: "2025-01-01"}); err != nil {
			t.Fatalf("SaveAdvisorContact(%s): %v", contact.ID, err)
		}
	}

	return h
}

func extractInlineSVG(t *testing.T, htmlDoc string) string {
	t.Helper()
	start := strings.Index(htmlDoc, "<svg ")
	end := strings.Index(htmlDoc, "</svg>")
	if start < 0 || end < 0 || end <= start {
		t.Fatalf("HTML document missing inline <svg>...</svg>")
	}
	return htmlDoc[start:end+len("</svg>")] + "\n"
}

func assertValidXMLFragment(t *testing.T, svg string) {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(svg))
	for {
		_, err := dec.Token()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("inline SVG is not valid XML: %v", err)
		}
	}
}

func assertNoHTMLEventAttributes(t *testing.T, label, out string) {
	t.Helper()
	for _, tag := range htmlTagRe.FindAllString(out, -1) {
		if htmlEventAttrRe.MatchString(tag) {
			t.Fatalf("%s: tag contains forbidden inline event handler attribute: %s", label, tag)
		}
	}
}

func stripSVGNamespace(s string) string {
	return strings.ReplaceAll(s, `xmlns="http://www.w3.org/2000/svg"`, "")
}

func assertStrictPacketCSPAndNoExternalResources(t *testing.T, label, out string) {
	t.Helper()
	if !strings.HasPrefix(out, "<!doctype html>\n<html lang=\"en\">") {
		t.Fatalf("%s: expected HTML5 document prefix", label)
	}
	wantMeta := `<meta http-equiv="Content-Security-Policy" content="` + expectedReviewHTMLCSP + `">`
	if !strings.Contains(out, wantMeta) {
		t.Fatalf("%s: missing exact strict CSP meta header %q", label, wantMeta)
	}
	lower := strings.ToLower(out)
	for _, forbiddenTag := range []string{"<script", "<foreignobject", "javascript:"} {
		if strings.Contains(lower, forbiddenTag) {
			t.Fatalf("%s: contains forbidden token %q", label, forbiddenTag)
		}
	}
	assertNoHTMLEventAttributes(t, label, out)
	if match := htmlExternalRe.FindString(stripSVGNamespace(out)); match != "" {
		t.Fatalf("%s: contains forbidden external/link/href/src pattern %q", label, match)
	}
	for _, cssRule := range []string{"@media (prefers-color-scheme:dark)", "@media print", `id="scope-privacy-banner"`} {
		if !strings.Contains(out, cssRule) {
			t.Fatalf("%s: missing expected CSS/banner marker %q", label, cssRule)
		}
	}
}

func TestPacketOwnershipAndEstateHTMLWorkedCase3AndSVGParity(t *testing.T) {
	ctx := context.Background()
	h := seedPacketHTMLWorkedHousehold(t)

	ownPkt, err := h.BuildOwnershipPacket(ctx, planning.OwnershipPacketRequest{
		AsOf: "2026-06-15",
		RealEstateMarketValues: map[string]planning.USD{
			"home": planning.USDFromCents(45_000_000),
		},
	})
	if err != nil {
		t.Fatalf("BuildOwnershipPacket: %v", err)
	}
	estPkt, err := h.BuildEstatePacket(ctx, planning.EstatePacketRequest{
		AsOf: "2026-06-15",
		RealEstateMarketValues: map[string]planning.USD{
			"home": planning.USDFromCents(45_000_000),
		},
	})
	if err != nil {
		t.Fatalf("BuildEstatePacket: %v", err)
	}

	var ownBuf1, ownBuf2, estBuf1, estBuf2 bytes.Buffer
	if err := RenderOwnershipPacketHTML(&ownBuf1, ownPkt); err != nil {
		t.Fatalf("RenderOwnershipPacketHTML(1): %v", err)
	}
	if err := RenderOwnershipPacketHTML(&ownBuf2, ownPkt); err != nil {
		t.Fatalf("RenderOwnershipPacketHTML(2): %v", err)
	}
	if err := RenderEstatePacketHTML(&estBuf1, estPkt); err != nil {
		t.Fatalf("RenderEstatePacketHTML(1): %v", err)
	}
	if err := RenderEstatePacketHTML(&estBuf2, estPkt); err != nil {
		t.Fatalf("RenderEstatePacketHTML(2): %v", err)
	}

	ownHTML := ownBuf1.String()
	estHTML := estBuf1.String()
	if ownHTML != ownBuf2.String() {
		t.Fatalf("RenderOwnershipPacketHTML is not byte-deterministic")
	}
	if estHTML != estBuf2.String() {
		t.Fatalf("RenderEstatePacketHTML is not byte-deterministic")
	}

	assertStrictPacketCSPAndNoExternalResources(t, "ownership", ownHTML)
	assertStrictPacketCSPAndNoExternalResources(t, "estate", estHTML)

	// Standalone SVG parity: embedded <svg> matches pkt.SVG and RenderHouseholdGraphSVG(pkt.Graph).
	ownEmbeddedSVG := extractInlineSVG(t, ownHTML)
	estEmbeddedSVG := extractInlineSVG(t, estHTML)
	assertValidXMLFragment(t, ownEmbeddedSVG)
	assertValidXMLFragment(t, estEmbeddedSVG)
	if ownEmbeddedSVG != ownPkt.SVG {
		t.Fatalf("Ownership HTML embedded SVG differs from OwnershipPacket.SVG")
	}
	if estEmbeddedSVG != estPkt.SVG {
		t.Fatalf("Estate HTML embedded SVG differs from EstatePacket.SVG")
	}

	// Worked Case 3 estate_attorney negative control on both HTML documents.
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
		"CANARY_LOCAL_URI",
		"file:///Users/alice",
		"CANARY_ADVISOR_PRIVATE_NOTE",
		"CANARY_CPA_PRIVATE_NOTE",
		"CANARY_CUSTODY_SAFE_LOCATION",
		"2025 Federal Return",
		"CANARY_W2_TAX_FORM",
		"Pat Tax",
	}
	for _, needle := range forbidden {
		if strings.Contains(ownHTML, needle) {
			t.Fatalf("Ownership HTML leaked forbidden canary %q", needle)
		}
		if strings.Contains(estHTML, needle) {
			t.Fatalf("Estate HTML leaked forbidden canary %q", needle)
		}
	}

	// Positive content verification: exact bps, med_poa, guardian ward, known $0.00 vs Unavailable,
	// Scope/Privacy banner notice, and estate attorney contact.
	for _, want := range []string{
		planning.ViewScopeAuthorizationBoundaryNotice,
		"estate_attorney",
		"med-poa-canary",
		"med_poa",
		"50.00%",
		"5000 bps",
		"33.33%",
		"3333 bps",
		"66.67%",
		"6667 bps",
		"pending_trust_retitling",
		"$0.00",
		"Unavailable",
	} {
		if !strings.Contains(ownHTML, want) {
			t.Fatalf("Ownership HTML missing expected content %q", want)
		}
		if !strings.Contains(estHTML, want) {
			t.Fatalf("Estate HTML missing expected content %q", want)
		}
	}
	for _, wantEstate := range []string{
		"CANARY_MED_POA_DIRECTIVE",
		"Primary Residence Trust Deed",
		"Jordan Counsel",
		"Estate Law PC",
		"irrev-trust",
		"Charlie Example",
	} {
		if !strings.Contains(estHTML, wantEstate) {
			t.Fatalf("Estate HTML missing expected content %q", wantEstate)
		}
	}
}

func TestPacketOwnershipAndEstateHTMLWorkedCase4XSSAndCSP(t *testing.T) {
	xss1 := `<script>alert(1)</script>`
	xss2 := `" onmouseover="x`
	xss3 := `</svg><script>alert(2)</script>`
	xss4 := `javascript:alert(3)`
	combined := xss1 + ` ` + xss2 + ` ` + xss3 + ` ` + xss4

	meta, err := planning.NewScopeProjectionMeta(planning.ViewScopeEstateAttorney)
	if err != nil {
		t.Fatalf("NewScopeProjectionMeta: %v", err)
	}
	valZero := planning.KnownBalance(planning.USDFromCents(0))
	bps5000 := 5000
	graph := planning.HouseholdGraphResult{
		SchemaVersion: planning.HouseholdGraphSchemaVersion,
		AsOf:          "2026-06-15",
		GraphDigest:   strings.Repeat("a", 64),
		ScopeMeta:     meta,
		Completeness:  planning.GraphCompleteness{Complete: true, MissingInputs: []string{}},
		Nodes: []planning.GraphNode{
			{
				ID:      "entity:alice",
				Kind:    planning.GraphNodeEntity,
				Subtype: "person",
				Label:   "Alice " + combined,
			},
			{
				ID:        "property:home",
				Kind:      planning.GraphNodeProperty,
				Subtype:   "primary_residence",
				Label:     "Home " + combined,
				Valuation: &valZero,
			},
		},
		Edges: []planning.GraphEdge{
			{
				Kind:       planning.GraphEdgeOwnership,
				FromNodeID: "entity:alice",
				ToNodeID:   "property:home",
				Label:      "50.00% " + combined,
				Bps:        &bps5000,
			},
		},
		HealthFlags: []planning.GraphHealthFlag{
			{
				Code:     "pending_trust_retitling",
				Severity: planning.GraphFlagSeverityAction,
				Category: planning.GraphFlagCategoryOwnership,
				NodeID:   "property:home",
				Message:  "Flag " + combined,
			},
		},
		Summary: planning.GraphSummary{
			NodeCount:       2,
			EdgeCount:       1,
			HealthFlagCount: 1,
		},
	}

	titling := planning.PacketTitlingSummary{
		Kind:        planning.OwnershipTitleIndividual,
		HolderRefs:  []planning.AssetRef{"entity:alice"},
		HolderNames: []string{"Alice " + combined},
	}
	share := planning.PacketShareRow{
		EntityRef:  "entity:alice",
		EntityName: "Alice " + combined,
		Bps:        10000,
		Percent:    "100.00%",
	}
	titlingRow := planning.PacketAssetTitlingRow{
		AssetRef:                 "property:home",
		AssetKind:                "property",
		AssetLabel:               "Home " + combined,
		Valuation:                &valZero,
		CurrentTitling:           titling,
		TargetTitling:            titling,
		FundingStatus:            planning.OwnershipFundingIntentionallyOutside,
		Owners:                   []planning.PacketShareRow{share},
		BeneficiaryApplicability: planning.BeneficiaryApplicabilityNotApplicable,
		TransferEvidence:         planning.TransferEvidenceNone,
		FindingCodes:             []planning.OwnershipAuditFindingCode{planning.OwnershipFindingPendingTrustRetitling},
	}

	ownPkt := planning.OwnershipPacket{
		SchemaVersion: planning.OwnershipEstatePacketSchemaVersion,
		AsOf:          "2026-06-15",
		ScopeMeta:     meta,
		Completeness:  graph.Completeness,
		Graph:         graph,
		// Deliberately inject malicious raw SVG to prove RenderOwnershipPacketHTML
		// strictly re-renders from planning.RenderHouseholdGraphSVG(packet.Graph).
		SVG: `<script>alert("tampered")</script>`,
		Entities: []planning.PacketEntityRow{
			{ID: "alice", Ref: "entity:alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice " + combined},
		},
		EstateInstruments: []planning.PacketInstrumentRow{
			{
				ID:           "will-1",
				Kind:         planning.EstateInstrumentWill,
				SubjectRefs:  []planning.AssetRef{"entity:alice"},
				SubjectNames: []string{"Alice " + combined},
				Appointments: []planning.PacketAppointmentRow{
					{Role: planning.EstateRoleGuardian, Priority: 1, EntityRef: "entity:alice", EntityName: "Alice " + combined, WardRef: "entity:alice", WardName: "Ward " + combined},
				},
			},
		},
		AssetTitling: []planning.PacketAssetTitlingRow{titlingRow},
		Beneficiaries: []planning.PacketBeneficiaryRow{
			{AssetRef: "property:home", AssetKind: "property", AssetLabel: "Home " + combined, Source: "ownership_edge", Applicability: planning.BeneficiaryApplicabilityDesignated, Primary: []planning.PacketShareRow{share}},
		},
		OwnershipAudit: planning.OwnershipAuditResult{
			Complete:       true,
			AssetsReviewed: 1,
			Findings: []planning.OwnershipAuditFinding{
				{Ref: "property:home", Code: planning.OwnershipFindingPendingTrustRetitling, Path: "/currentTitling"},
			},
		},
	}

	estPkt := planning.EstatePacket{
		SchemaVersion:     planning.OwnershipEstatePacketSchemaVersion,
		AsOf:              "2026-06-15",
		ScopeMeta:         meta,
		Completeness:      graph.Completeness,
		Graph:             graph,
		SVG:               `<script>alert("tampered")</script>`,
		TrustFundingAudit: []planning.PacketAssetTitlingRow{titlingRow},
		OwnershipAudit:    ownPkt.OwnershipAudit,
		EstateInstruments: ownPkt.EstateInstruments,
		PropertyDeeds: []planning.PacketPropertyDeedRow{
			{
				PropertyID:       "home",
				PropertyRef:      "property:home",
				Name:             "Home " + combined,
				Kind:             "primary_residence",
				PurchaseDate:     "2020-05-01",
				Valuation:        valZero,
				HasOwnershipEdge: true,
				CurrentTitling:   &titling,
				TargetTitling:    &titling,
				FundingStatus:    planning.OwnershipFundingIntentionallyOutside,
				TransferEvidence: planning.TransferEvidenceNone,
				DeedDocuments: []planning.PacketDocumentRow{
					{
						Document: planning.ProjectedDocumentRef{
							ID:            "doc-deed",
							Kind:          planning.DocumentKindDeed,
							Title:         "Deed " + combined,
							SHA256:        strings.Repeat("b", 64),
							EffectiveDate: "2025-01-01",
							LinkedRefs:    []planning.AssetRef{"property:home"},
						},
						Status: "current",
					},
				},
				HasActiveDeed: true,
			},
		},
		InsurancePolicies: []planning.PacketInsuranceRow{
			{
				PolicyID:             "pol-1",
				PolicyRef:            "policy:pol-1",
				Kind:                 planning.InsurancePolicyTermLife,
				Carrier:              "Carrier " + combined,
				InsuredEntityRef:     "entity:alice",
				InsuredEntityName:    "Alice " + combined,
				OwnerEntityRef:       "entity:alice",
				OwnerEntityName:      "Alice " + combined,
				CoverageAmount:       planning.USDFromCents(50_000_000),
				Deductible:           planning.USDFromCents(0),
				AnnualPremium:        planning.USDFromCents(50_000),
				RenewalDate:          "2027-01-01",
				Status:               "active",
				PrimaryBeneficiaries: []planning.PacketShareRow{share},
			},
		},
		DocumentChecklist: []planning.PacketDocumentRow{
			{
				Document: planning.ProjectedDocumentRef{
					ID:            "doc-poa",
					Kind:          planning.DocumentKindPOA,
					POAType:       planning.POATypeMedical,
					Title:         "Doc " + combined,
					SHA256:        strings.Repeat("c", 64),
					EffectiveDate: "2025-01-01",
					LinkedRefs:    []planning.AssetRef{"entity:alice"},
				},
				Status: "unverified",
			},
		},
		AdvisorContacts: []planning.ProjectedAdvisorContact{
			{
				ID:         "adv-1",
				Role:       planning.AdvisorRoleEstateAttorney,
				Name:       "Counsel " + combined,
				Firm:       "Firm " + combined,
				Email:      "counsel@example.com",
				LinkedRefs: []planning.AssetRef{"entity:alice"},
			},
		},
	}

	var ownBuf, estBuf bytes.Buffer
	if err := RenderOwnershipPacketHTML(&ownBuf, ownPkt); err != nil {
		t.Fatalf("RenderOwnershipPacketHTML(xss): %v", err)
	}
	if err := RenderEstatePacketHTML(&estBuf, estPkt); err != nil {
		t.Fatalf("RenderEstatePacketHTML(xss): %v", err)
	}

	for name, out := range map[string]string{
		"ownership-xss": ownBuf.String(),
		"estate-xss":    estBuf.String(),
	} {
		// Check strict CSP, zero <script, zero event handlers, zero external URLs.
		if !strings.Contains(out, `<meta http-equiv="Content-Security-Policy" content="`+expectedReviewHTMLCSP+`">`) {
			t.Fatalf("%s: missing exact strict CSP meta header", name)
		}
		lower := strings.ToLower(out)
		for _, bad := range []string{"<script", "<foreignobject", `href="javascript:`, `href='javascript:`, "alert(\"tampered\")"} {
			if strings.Contains(lower, bad) {
				t.Fatalf("%s: leaked forbidden XSS pattern %q", name, bad)
			}
		}
		assertNoHTMLEventAttributes(t, name, out)
		if match := htmlExternalRe.FindString(stripSVGNamespace(out)); match != "" {
			t.Fatalf("%s: leaked external/href/src pattern %q", name, match)
		}
		for _, rawPayload := range []string{xss1, xss2, xss3} {
			if strings.Contains(out, rawPayload) {
				t.Fatalf("%s: leaked raw unescaped payload %q", name, rawPayload)
			}
		}
		if !strings.Contains(out, "&lt;script&gt;alert(1)&lt;/script&gt;") {
			t.Fatalf("%s: expected escaped script payload in output", name)
		}
		assertValidXMLFragment(t, extractInlineSVG(t, out))
	}
}
