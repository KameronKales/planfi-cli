package cli

import (
	"bytes"
	"context"
	"fmt"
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
			LenderLoanID:              "home-mortgage",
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
		`data-metric="bridge-opening" data-known="false">Unavailable`,
		`<code>missing-real-estate-valuation:property:home</code>`,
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

func TestPacketSpouseHTML_MandateUnvaluedDepositRegisterRedaction(t *testing.T) {
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	ctx := context.Background()

	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "canary-fitid-999",
		Destination: "canary-acct-8842",
		Date:        "2026-06-10",
		Payee:       "CANARY_SWIPE",
		Amount:      planning.USDFromCents(-4250),
	}); err != nil {
		t.Fatalf("SaveManualPosting: %v", err)
	}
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
			MinUmbrellaCoverageRatioBps: 10000,
			AlertMaterialityUSD:         planning.USDFromCents(50_000),
			TaxPriorityOrder:            []string{"401k_match"},
			FamilyPriorities:            []string{"Maintain liquid reserve"},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}

	pkt, err := h.BuildSpousePacket(ctx, planning.SpousePacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildSpousePacket: %v", err)
	}
	var buf bytes.Buffer
	if err := RenderSpousePacketHTML(&buf, pkt); err != nil {
		t.Fatalf("RenderSpousePacketHTML: %v", err)
	}
	htmlStr := buf.String()
	assertSpouseHTMLSecurityInvariants(t, htmlStr)

	for _, forbidden := range []string{"canary-acct-8842", "canary-fitid-999", "CANARY_SWIPE"} {
		if strings.Contains(htmlStr, forbidden) {
			t.Errorf("Spouse HTML leaked raw bank register canary %q", forbidden)
		}
	}
	for _, want := range []string{
		`data-rule-id="cash_reserve"`,
		`deposit cash valuation unavailable`,
		`Incomplete`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Errorf("Spouse HTML missing %q", want)
		}
	}
}

func TestPacketSpouseHTML_AllSixScopesStatusAndNoFabricatedZeros(t *testing.T) {
	h := seedSpouseHTMLWorkedCase2Household(t)
	ctx := context.Background()
	marketVals := map[string]planning.USD{"home": planning.USDFromCents(45_000_000)}

	for _, scope := range planning.AllViewScopes() {
		t.Run("scope="+string(scope), func(t *testing.T) {
			pkt, err := h.BuildSpousePacket(ctx, planning.SpousePacketRequest{
				AsOf:                   "2026-06-15",
				ViewScope:              scope,
				RealEstateMarketValues: marketVals,
			})
			if err != nil {
				t.Fatalf("BuildSpousePacket(%s): %v", scope, err)
			}
			var buf bytes.Buffer
			if err := RenderSpousePacketHTML(&buf, pkt); err != nil {
				t.Fatalf("RenderSpousePacketHTML(%s): %v", scope, err)
			}
			htmlStr := buf.String()
			assertSpouseHTMLSecurityInvariants(t, htmlStr)

			switch scope {
			case planning.ViewScopeInsuranceBroker:
				if strings.Contains(htmlStr, "Reconciled to the cent") {
					t.Errorf("insurance_broker HTML must NOT render 'Reconciled to the cent' badge for policy-omitted bridge")
				}
				for _, want := range []string{
					`data-bridge-status="policy_omitted"`,
					`id="bridge-policy-omitted"`,
					`Unavailable (policy)`,
					`data-sleeve="cash" data-policy-omitted="true"`,
					`data-sleeve="investments" data-policy-omitted="true"`,
					`data-sleeve="debt" data-policy-omitted="true"`,
					`Omitted by policy`,
					`data-metric="net-worth" data-known="false">Unavailable`,
					`data-metric="known-liabilities" data-known="false">Unavailable`,
					`data-item-source="other-asset" data-item-id="car"`,
					`data-known="true">$0.00`,
				} {
					if !strings.Contains(htmlStr, want) {
						t.Errorf("insurance_broker HTML missing %q", want)
					}
				}
				for _, forbidden := range []string{"acct-brokerage", "home-mortgage", "$200,000.00", "+ Net Cash Savings"} {
					if strings.Contains(htmlStr, forbidden) {
						t.Errorf("insurance_broker HTML must not contain %q", forbidden)
					}
				}
			case planning.ViewScopeEstateAttorney:
				if strings.Contains(htmlStr, "Reconciled to the cent") {
					t.Errorf("estate_attorney HTML must NOT render 'Reconciled to the cent' badge for policy-omitted bridge")
				}
				if strings.Contains(htmlStr, "$200,000.00") {
					t.Errorf("estate_attorney HTML leaked mortgage principal $200,000.00")
				}
				for _, want := range []string{
					`data-bridge-status="policy_omitted"`,
					`data-sleeve="cash" data-policy-omitted="true"`,
					`data-sleeve="debt" data-policy-omitted="true"`,
					`data-item-source="lender-loan" data-item-id="home-mortgage"`,
					`Secured by <code>home</code>`,
					`Balance omitted by scope policy`,
				} {
					if !strings.Contains(htmlStr, want) {
						t.Errorf("estate_attorney HTML missing %q", want)
					}
				}
			default:
				if !strings.Contains(htmlStr, `data-bridge-status="reconciled"`) {
					t.Errorf("scope %s HTML expected reconciled bridge badge", scope)
				}
			}
		})
	}
}

func TestPacketSpouseHTML_PopulatedHouseholdBoundedOnePagePrint(t *testing.T) {
	h := seedSpouseHTMLWorkedCase2Household(t)
	ctx := context.Background()

	// Add 95 additional investment accounts so the household has 100 total balance-sheet items
	// (5 from worked case + 95 investment accounts = 100 holdings).
	for i := 1; i <= 95; i++ {
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          fmt.Sprintf("acct-extra-%03d", i),
				Name:        fmt.Sprintf("Extra Account %03d", i),
				Owners:      []string{"Alice"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     planning.KnownBalance(planning.USDFromCents(int64(i) * 100_000)),
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount(%d): %v", i, err)
		}
	}

	// Configure a mandate with 8 priorities, 3 decisions, and 5 deadlines to stress-test 1-page print bounds.
	priorities := make([]string, 0, 8)
	for i := 1; i <= 8; i++ {
		priorities = append(priorities, fmt.Sprintf("Family priority %d", i))
	}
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
			FamilyPriorities:            priorities,
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}
	state, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	for i := 1; i <= 3; i++ {
		if _, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
			EffectiveAt: "2026-06-01",
			Payload: planning.DecisionRecord{
				ID:             fmt.Sprintf("dec-%d", i),
				Title:          fmt.Sprintf("Executive Decision %d", i),
				Status:         planning.DecisionStatusProposed,
				Category:       planning.DecisionCategoryCashReserve,
				SnapshotDigest: state.Digest,
				Summary:        "Compact summary for executive briefing.",
				Rationale:      "Concise rationale.",
				Alternatives:   []planning.DecisionAlternative{},
				ApprovedBy:     []string{},
			},
		}); err != nil {
			t.Fatalf("SaveDecisionRecord(%d): %v", i, err)
		}
	}
	for i := 1; i <= 6; i++ {
		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID:        fmt.Sprintf("bill-%d", i),
			Name:      fmt.Sprintf("Upcoming Bill %d", i),
			Kind:      planning.Expense,
			Frequency: planning.Monthly,
			StartDate: fmt.Sprintf("2026-06-%02d", 16+i),
			Category:  "utilities",
			Amount:    planning.USDFromCents(15_000),
		}, ""); err != nil {
			t.Fatalf("SaveEntry(%d): %v", i, err)
		}
	}

	pkt, err := h.BuildSpousePacket(ctx, planning.SpousePacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildSpousePacket(100 holdings): %v", err)
	}
	if len(pkt.BalanceSheet.Items) != 100 {
		t.Fatalf("len(BalanceSheet.Items) = %d, want 100", len(pkt.BalanceSheet.Items))
	}

	var buf bytes.Buffer
	if err := RenderSpousePacketHTML(&buf, pkt); err != nil {
		t.Fatalf("RenderSpousePacketHTML(100 holdings): %v", err)
	}
	htmlStr := buf.String()
	assertSpouseHTMLSecurityInvariants(t, htmlStr)

	// Extract the primary #key-holdings-summary table (the only holdings table printed)
	// and verify it contains strictly spousePrintMaxHoldingRows (6) rows, NOT 100.
	startIdx := strings.Index(htmlStr, `id="key-holdings-summary"`)
	endIdx := strings.Index(htmlStr, `id="holdings-summary-note"`)
	if startIdx < 0 || endIdx <= startIdx {
		t.Fatalf("expected #key-holdings-summary followed by #holdings-summary-note")
	}
	summaryTable := htmlStr[startIdx:endIdx]
	summaryRows := strings.Count(summaryTable, `<tr data-item-source=`)
	if summaryRows != spousePrintMaxHoldingRows {
		t.Fatalf("printed summary table row count = %d, want bounded %d", summaryRows, spousePrintMaxHoldingRows)
	}
	// Unvalued primary residence AND largest holdings MUST be included in the representative summary.
	for _, wantInSummary := range []string{`data-item-id="home"`, `data-item-id="home-mortgage"`, `data-item-id="acct-brokerage"`} {
		if !strings.Contains(summaryTable, wantInSummary) {
			t.Errorf("representative print summary missing %q", wantInSummary)
		}
	}

	// Verify overflow note, screen-only drawer, and 1-page print CSS rules.
	for _, want := range []string{
		`Showing 6 of 100 representative holdings (94 additional holdings are summarized in Balance Sheet Sleeves above).`,
		`<details class="overflow-drawer screen-only" id="holdings-overflow-details">`,
		`@page{size:letter portrait;margin:.28in}`,
		`.screen-only{display:none!important}`,
		`.print-two-col{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1.3fr);gap:.3rem;align-items:start}`,
		`+4 more`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Errorf("100-holding HTML missing %q", want)
		}
	}

	// Verify overflow drawer holds the remaining 94 rows (hidden in @media print).
	drawerIdx := strings.Index(htmlStr, `id="holdings-overflow-details"`)
	drawerEnd := strings.Index(htmlStr[drawerIdx:], `</details>`)
	if drawerIdx < 0 || drawerEnd < 0 {
		t.Fatalf("expected #holdings-overflow-details drawer")
	}
	drawerHTML := htmlStr[drawerIdx : drawerIdx+drawerEnd]
	overflowRows := strings.Count(drawerHTML, `<tr data-item-source=`)
	if overflowRows != 94 {
		t.Fatalf("overflow drawer row count = %d, want 94", overflowRows)
	}

	// Content-driven 1-page US Letter print height verification (printable height =
	// 11in - 0.56in = 751.68pt; printable width = 8.5in - 0.56in = 571.68pt).
	// Computes line-wrapped vertical height from the actual rendered content of every
	// printed section so unbounded tables or text growth fail the 1-page budget.
	doc := buildSpousePacketHTMLDoc(pkt)
	wrapLines := func(text string, charsPerLine int) int {
		if len(text) == 0 {
			return 0
		}
		return (len(text) + charsPerLine - 1) / charsPerLine
	}
	headerPt := 34.0 + 26.0 // title block + scope privacy banner
	if !doc.Complete {
		headerPt += 26.0 + float64(wrapLines(strings.Join(doc.MissingInputs, ", "), 120))*8.0
	}
	holdingsTablePt := 12.0
	for _, row := range doc.BalanceSheet.SummaryItems {
		lines := wrapLines(row.Label, 48)
		if row.MissingReason != "" {
			lines += wrapLines(row.MissingReason, 52)
		}
		if row.SecuredPropertyID != "" {
			lines++
		}
		holdingsTablePt += 3.5 + float64(max(1, lines))*7.8
	}
	balanceSheetPt := 18.0 + 32.0 + 12.0 + 32.0 + 12.0 + holdingsTablePt + 11.0

	bridgePt := 26.0 + 10.0*11.5 // 10-row waterfall table (header + 7 rows + 2 footer)
	if len(doc.Bridge.MissingInputs) > 0 {
		bridgePt += 9.0 * float64(wrapLines(strings.Join(doc.Bridge.MissingInputs, ", "), 52))
	}
	mandatePt := 28.0 + 13.0 // header + summary + bounded 4-pill priority row
	for _, rule := range doc.Mandate.Rules {
		msgLines := wrapLines(rule.Message, 34)
		mandatePt += 3.5 + float64(max(1, msgLines))*7.8
	}
	bridgeAndMandatePt := max(bridgePt, mandatePt)

	maxDecisionCardPt := 0.0
	for _, d := range doc.PriorityDecisions {
		cardPt := 22.0 + float64(wrapLines(d.Title, 32))*9.2 + float64(wrapLines(d.Summary, 38))*8.2
		if d.Rationale != "" {
			cardPt += float64(wrapLines(d.Rationale, 40)) * 7.6
		}
		if d.HasMetric {
			cardPt += 8.0
		}
		if cardPt > maxDecisionCardPt {
			maxDecisionCardPt = cardPt
		}
	}
	decisionsPt := 20.0 + maxDecisionCardPt

	deadlinesPt := 34.0 + 12.0 // header + window + category pills + table header
	for _, dl := range doc.Deadlines.Highlights {
		lines := wrapLines(dl.Title, 52)
		if dl.Description != "" {
			lines += wrapLines(dl.Description, 58)
		}
		deadlinesPt += 3.5 + float64(max(1, lines))*7.8
	}
	footerPt := 14.0
	totalPrintPt := headerPt + balanceSheetPt + bridgeAndMandatePt + decisionsPt + deadlinesPt + footerPt
	const letterPrintableHeightPt = (11.0 - 0.56) * 72.0 // 751.68pt
	if totalPrintPt > letterPrintableHeightPt {
		t.Fatalf("populated 100-holding print height %.1fpt exceeds 1 US Letter page (%.1fpt) [header=%.1f bs=%.1f bridge/mandate=%.1f decisions=%.1f deadlines=%.1f]",
			totalPrintPt, letterPrintableHeightPt, headerPt, balanceSheetPt, bridgeAndMandatePt, decisionsPt, deadlinesPt)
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
