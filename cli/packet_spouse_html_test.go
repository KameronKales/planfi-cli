package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

const wantSpouseStrictCSP = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'none'; img-src 'none'; connect-src 'none'; font-src 'none'; base-uri 'none'; form-action 'none'">`

func assertSpouseHTMLSecurityInvariants(t *testing.T, htmlStr string) {
	t.Helper()
	if !strings.Contains(htmlStr, wantSpouseStrictCSP) {
		t.Errorf("HTML missing exact strict CSP meta header from cli/review_assets/digest.html")
	}
	if !strings.Contains(reviewDigestDocument, wantSpouseStrictCSP) {
		t.Fatalf("internal drift: reviewDigestDocument no longer matches wantSpouseStrictCSP")
	}
	lower := strings.ToLower(htmlStr)
	if strings.Contains(lower, "<script") {
		t.Errorf("HTML contains forbidden <script tag")
	}
	if strings.Contains(lower, "javascript:") {
		t.Errorf("HTML contains forbidden javascript: URI")
	}
	if strings.Contains(lower, "<foreignobject") {
		t.Errorf("HTML contains forbidden <foreignObject> element")
	}
	if htmlExternalRe.MatchString(htmlStr) {
		t.Errorf("HTML contains forbidden external resource reference or href/src: %q", htmlExternalRe.FindString(htmlStr))
	}
	for _, tag := range htmlTagRe.FindAllString(htmlStr, -1) {
		if htmlEventAttrRe.MatchString(tag) {
			t.Errorf("HTML tag contains forbidden inline event handler: %s", tag)
		}
	}
}

func seedSpouseHTMLWorkedCase2Household(t *testing.T) *planning.Household {
	t.Helper()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	ctx := context.Background()

	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(1_250_000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	var invRev planning.Revision
	for _, asOf := range []string{"2026-05-01", "2026-06-15"} {
		savedInv, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          "acct-brokerage",
				Name:        "Joint Taxable Brokerage",
				Owners:      []string{"Alice", "Bob"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        asOf,
				Balance:     planning.KnownBalance(planning.USDFromCents(10_000_000)),
			},
			Revision: invRev,
		})
		if err != nil {
			t.Fatalf("SaveInvestmentAccount(%s): %v", asOf, err)
		}
		invRev = savedInv.Revision
	}
	apr := 0.06
	term := 360
	pi := planning.USDFromCents(119_910)
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:                 "home-mortgage",
		Date:               "2020-05-01",
		Principal:          planning.USDFromCents(20_000_000),
		DefaultAPR:         &apr,
		OriginalTermMonths: &term,
		MonthlyPI:          &pi,
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             planning.USDFromCents(40_000_000),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	usdZero := planning.USDFromCents(0)
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.OtherAsset{
			ID:           "car",
			Kind:         planning.OtherAssetVehicle,
			Name:         "Family Sedan",
			ValuationUSD: &usdZero,
			ValuedAsOf:   "2026-05-01",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}
	return h
}

func TestPacketSpouseHTML_WorkedCase2A_And_2B(t *testing.T) {
	h := seedSpouseHTMLWorkedCase2Household(t)
	ctx := context.Background()

	// === Worked Case 2A: unvalued home -> Unavailable, $0.00 vehicle -> literal $0.00 ===
	pkt2A, err := h.BuildSpousePacket(ctx, planning.SpousePacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildSpousePacket(2A): %v", err)
	}
	var buf2A bytes.Buffer
	if err := RenderSpousePacketHTML(&buf2A, pkt2A); err != nil {
		t.Fatalf("RenderSpousePacketHTML(2A): %v", err)
	}
	html2A := buf2A.String()
	assertSpouseHTMLSecurityInvariants(t, html2A)

	// Scope/Privacy Banner & completeness banner
	for _, want := range []string{
		`id="scope-privacy-banner"`,
		planning.ViewScopeAuthorizationBoundaryNotice,
		`id="completeness-banner"`,
		`<code>property:home</code>`,
		`data-metric="net-worth" data-known="false">Unavailable`,
		`Primary Residence`,
		`Family Sedan`,
		`data-item-source="other-asset" data-item-id="car"`,
		`data-known="true">$0.00`,
		`Reconciled to the cent`,
		`Not configured`,
	} {
		if !strings.Contains(html2A, want) {
			t.Errorf("Case 2A HTML missing %q", want)
		}
	}
	if strings.Contains(html2A, "$400,000.00") {
		t.Errorf("Case 2A HTML must NEVER substitute $400,000.00 purchase price for unvalued Primary Residence")
	}

	// Verify deterministic byte-identity on repeat render
	var buf2ARepeat bytes.Buffer
	if err := RenderSpousePacketHTML(&buf2ARepeat, pkt2A); err != nil {
		t.Fatalf("RenderSpousePacketHTML(2A repeat): %v", err)
	}
	if buf2ARepeat.String() != html2A {
		t.Fatalf("RenderSpousePacketHTML output is not byte-identical across repeat renders")
	}

	// === Worked Case 2B: realEstateMarketValues={"home":"450000.00"} -> $362,500.00 ===
	pkt2B, err := h.BuildSpousePacket(ctx, planning.SpousePacketRequest{
		AsOf:                   "2026-06-15",
		RealEstateMarketValues: map[string]planning.USD{"home": planning.USDFromCents(45_000_000)},
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(2B): %v", err)
	}
	var buf2B bytes.Buffer
	if err := RenderSpousePacketHTML(&buf2B, pkt2B); err != nil {
		t.Fatalf("RenderSpousePacketHTML(2B): %v", err)
	}
	html2B := buf2B.String()
	assertSpouseHTMLSecurityInvariants(t, html2B)

	if strings.Contains(html2B, `id="completeness-banner"`) {
		t.Errorf("Case 2B HTML should not emit incomplete-valuations banner when complete=true")
	}
	for _, want := range []string{
		`data-metric="net-worth" data-known="true">$362,500.00`,
		`data-metric="bridge-closing" data-known="true">$362,500.00`,
		`$450,000.00`,
		`data-known="true">$0.00`,
		`Reconciled to the cent`,
	} {
		if !strings.Contains(html2B, want) {
			t.Errorf("Case 2B HTML missing %q", want)
		}
	}
}

func TestPacketSpouseHTML_EmptyAndUnconfiguredMandate(t *testing.T) {
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	pkt, err := h.BuildSpousePacket(context.Background(), planning.SpousePacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildSpousePacket(empty): %v", err)
	}
	var buf bytes.Buffer
	if err := RenderSpousePacketHTML(&buf, pkt); err != nil {
		t.Fatalf("RenderSpousePacketHTML(empty): %v", err)
	}
	htmlStr := buf.String()
	assertSpouseHTMLSecurityInvariants(t, htmlStr)
	for _, want := range []string{
		`id="mandate-not-configured"`,
		`Not configured`,
		`id="balance-sheet-empty"`,
		`id="decisions-empty"`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Errorf("empty Spouse HTML missing %q", want)
		}
	}
}

func TestPacketSpouseHTML_WorkedCase3_SpouseRedactionZeroLeakage(t *testing.T) {
	h := seedPacketHTMLWorkedHousehold(t)
	ctx := context.Background()

	// Also add an expiring DocumentRef with a local URI canary so deadlines touch it.
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.DocumentRef{
			ID:            "doc-canary-expiring",
			Kind:          planning.DocumentKindPOA,
			POAType:       planning.POATypeMedical,
			Title:         "Alice Expiring Directive",
			URI:           "file:///Users/alice/vault/CANARY_LOCAL_URI.pdf",
			SHA256:        strings.Repeat("b", 64),
			EffectiveDate: "2025-01-01",
			ExpiresOn:     "2026-06-28",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef: %v", err)
	}

	pkt, err := h.BuildSpousePacket(ctx, planning.SpousePacketRequest{
		AsOf: "2026-06-15",
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket: %v", err)
	}
	var buf bytes.Buffer
	if err := RenderSpousePacketHTML(&buf, pkt); err != nil {
		t.Fatalf("RenderSpousePacketHTML: %v", err)
	}
	htmlStr := buf.String()
	assertSpouseHTMLSecurityInvariants(t, htmlStr)

	forbidden := []string{
		"CANARY_LOCAL_URI",
		"file:///Users/",
		"canary-fitid-999",
		"CANARY_FITID_999",
		"canary-acct-8842",
		"CANARY_ACCT_8842",
		"CANARY_CARD_SWIPE_PHARMACY",
		"CANARY-UTIL",
		"CANARY_BILL_NOTE",
		"7391",
		"CANARY_POL_44210",
		"CANARY_ADVISOR_PRIVATE_NOTE",
		"CANARY_CUSTODY_SAFE_LOCATION",
	}
	for _, needle := range forbidden {
		if strings.Contains(htmlStr, needle) {
			t.Errorf("Spouse HTML leaked forbidden canary %q", needle)
		}
	}
}

func TestPacketSpouseHTML_WorkedCase4_XSSAndCSPNegativeControl(t *testing.T) {
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	ctx := context.Background()

	const (
		xssScript = `<script>alert(1)</script>`
		xssAttr   = `" onmouseover="x`
		xssSVG    = `</svg><script>alert(2)</script>`
		xssJS     = `javascript:alert(3)`
	)

	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(1_000_000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-xss",
			Name:        "Brokerage " + xssScript,
			Owners:      []string{"Alice"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(5_000_000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Home " + xssAttr,
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             planning.USDFromCents(30_000_000),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	usdZero := planning.USDFromCents(0)
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.OtherAsset{
			ID:           "car",
			Kind:         planning.OtherAssetVehicle,
			Name:         "Car " + xssSVG,
			ValuationUSD: &usdZero,
			ValuedAsOf:   "2026-05-01",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}
	if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.HouseholdMandate{
			CashReserveFloor:    planning.USDFromCents(500_000),
			CashReserveTarget:   planning.USDFromCents(1_500_000),
			MonthlyInvestTarget: planning.USDFromCents(200_000),
			AllocationTargets: []planning.MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
			},
			MaxSingleStockBps:           1500,
			MinUmbrellaCoverageRatioBps: 0,
			AlertMaterialityUSD:         planning.USDFromCents(50_000),
			TaxPriorityOrder:            []string{"401k_match"},
			FamilyPriorities:            []string{"Priority " + xssScript + " " + xssAttr},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}

	state, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	if _, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.DecisionRecord{
			ID:             "dec-xss",
			Title:          "Review " + xssScript,
			Status:         planning.DecisionStatusProposed,
			Category:       planning.DecisionCategoryCashReserve,
			SnapshotDigest: state.Digest,
			Summary:        "Summary " + xssAttr + " " + xssSVG,
			Rationale:      "Rationale " + xssSVG,
			Alternatives:   []planning.DecisionAlternative{},
			ApprovedBy:     []string{},
		},
	}); err != nil {
		t.Fatalf("SaveDecisionRecord: %v", err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "bill-xss",
		Name:      "Bill " + xssScript,
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2026-06-20",
		Category:  "utilities",
		Amount:    planning.USDFromCents(10_000),
	}, ""); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}

	pkt, err := h.BuildSpousePacket(ctx, planning.SpousePacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildSpousePacket(XSS): %v", err)
	}
	// Also test javascript: URI payload injected directly into decision summary
	pkt.PriorityDecisions = append(pkt.PriorityDecisions, planning.SpousePriorityDecision{
		Source:  planning.SpouseDecisionSourceRecord,
		ID:      "dec-js",
		Title:   "Click " + xssJS,
		Summary: "Link " + xssJS,
		Status:  string(planning.DecisionStatusProposed),
	})

	var buf bytes.Buffer
	if err := RenderSpousePacketHTML(&buf, pkt); err != nil {
		t.Fatalf("RenderSpousePacketHTML(XSS): %v", err)
	}
	htmlStr := buf.String()

	// Note: javascript: as plain escaped text inside <p> is safe because there is zero href=,
	// so check CSP + zero <script> + zero event handler attributes + zero href/src + zero raw payloads.
	if !strings.Contains(htmlStr, wantSpouseStrictCSP) {
		t.Errorf("XSS HTML missing exact strict CSP meta header")
	}
	lower := strings.ToLower(htmlStr)
	if strings.Contains(lower, "<script") {
		t.Errorf("XSS HTML contains unescaped <script tag")
	}
	if strings.Contains(lower, `href="javascript:`) || strings.Contains(lower, `href='javascript:`) {
		t.Errorf("XSS HTML contains forbidden href=javascript:")
	}
	if htmlExternalRe.MatchString(htmlStr) {
		t.Errorf("XSS HTML contains forbidden external reference or href/src: %q", htmlExternalRe.FindString(htmlStr))
	}
	for _, tag := range htmlTagRe.FindAllString(htmlStr, -1) {
		if htmlEventAttrRe.MatchString(tag) {
			t.Errorf("XSS HTML tag contains unescaped event handler attribute: %s", tag)
		}
	}
	for _, rawPayload := range []string{xssScript, xssAttr, xssSVG} {
		if strings.Contains(htmlStr, rawPayload) {
			t.Errorf("XSS HTML contains raw unescaped payload %q", rawPayload)
		}
	}
	// Verify HTML entity escaping occurred
	if !strings.Contains(htmlStr, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Errorf("expected escaped script text in Spouse HTML")
	}
}

func TestPacketSpouseHTML_ConfiguredMandateDecisionsAndDeadlines(t *testing.T) {
	if err := RenderSpousePacketHTML(nil, planning.SpousePacket{}); err == nil {
		t.Fatalf("expected error for nil writer")
	}

	h := seedSpouseHTMLWorkedCase2Household(t)
	ctx := context.Background()

	if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.HouseholdMandate{
			CashReserveFloor:    planning.USDFromCents(1_000_000),
			CashReserveTarget:   planning.USDFromCents(2_000_000),
			MonthlyInvestTarget: planning.USDFromCents(500_000),
			AllocationTargets: []planning.MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
			},
			MaxSingleStockBps:           1500,
			MinUmbrellaCoverageRatioBps: 0,
			AlertMaterialityUSD:         planning.USDFromCents(50_000),
			TaxPriorityOrder:            []string{"401k_match", "hsa"},
			FamilyPriorities:            []string{"Maintain 6-month cash cushion"},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}

	state, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	if _, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.DecisionRecord{
			ID:             "dec-cash-topup",
			Title:          "Top up cash reserve",
			Status:         planning.DecisionStatusProposed,
			Category:       planning.DecisionCategoryCashReserve,
			SnapshotDigest: state.Digest,
			Summary:        "Transfer $7,500 into savings.",
			Rationale:      "Reach $20,000 target.",
			Alternatives:   []planning.DecisionAlternative{},
			ApprovedBy:     []string{},
		},
	}); err != nil {
		t.Fatalf("SaveDecisionRecord: %v", err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "summer-tuition",
		Name:      "Summer Tuition Payment",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2026-06-25",
		Category:  "education",
		Amount:    planning.USDFromCents(2_500_000),
	}, ""); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}

	pkt, err := h.BuildSpousePacket(ctx, planning.SpousePacketRequest{
		AsOf:                   "2026-06-15",
		RealEstateMarketValues: map[string]planning.USD{"home": planning.USDFromCents(45_000_000)},
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket: %v", err)
	}

	var buf bytes.Buffer
	if err := RenderSpousePacketHTML(&buf, pkt); err != nil {
		t.Fatalf("RenderSpousePacketHTML: %v", err)
	}
	htmlStr := buf.String()
	assertSpouseHTMLSecurityInvariants(t, htmlStr)

	for _, want := range []string{
		`Maintain 6-month cash cushion`,
		`data-rule-id="cash_reserve"`,
		`data-rule-id="monthly_invest_target"`,
		`data-rule-id="allocation_targets"`,
		`data-rule-id="max_single_stock"`,
		`data-rule-id="umbrella_coverage"`,
		`data-decision-source="decision_record" data-decision-id="dec-cash-topup"`,
		`data-decision-source="opportunity_brief"`,
		`Summer Tuition Payment`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Errorf("configured Spouse HTML missing %q", want)
		}
	}
}
