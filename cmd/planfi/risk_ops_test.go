package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/planning"
)

func riskIntPtr(v int) *int { return &v }

func riskUSDPtr(cents int64) *planning.USD {
	v := planning.USDFromCents(cents)
	return &v
}

func mustRiskUnitPrice(t *testing.T, raw string) planning.UnitPrice {
	t.Helper()
	p, err := planning.ParseUnitPrice(raw)
	if err != nil {
		t.Fatalf("ParseUnitPrice(%q): %v", raw, err)
	}
	return p
}

func seedRiskCasesR1ThroughR4Household(t *testing.T, dbPath string) {
	t.Helper()
	ctx := context.Background()
	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer h.Close()

	for _, person := range []struct{ id, name string }{
		{"alex", "Alex Rivera"},
		{"sam", "Sam Rivera"},
	} {
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			EffectiveAt: "2025-01-01",
			Payload: planning.HouseholdEntity{
				ID:          person.id,
				Kind:        planning.HouseholdEntityPerson,
				DisplayName: person.name,
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity(%s): %v", person.id, err)
		}
	}

	// Cash: $29,999.99 (Case R-4 1-cent boundary).
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(2_999_999), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}

	// Recurring expenses ($5,000.00/mo baseline, $4,000.00/mo reduced) + recurring income ($180,000.00/yr).
	for _, e := range []planning.Entry{
		{ID: "housing", Name: "Housing", Kind: planning.Expense, Amount: planning.USDFromCents(300_000), Frequency: planning.Monthly, StartDate: "2025-01-01"},
		{ID: "groceries", Name: "Groceries", Kind: planning.Expense, Amount: planning.USDFromCents(80_000), Frequency: planning.Monthly, StartDate: "2025-01-01"},
		{ID: "term-prem", Name: "Term Life Premium", Kind: planning.Expense, Amount: planning.USDFromCents(240_000), Frequency: planning.Annual, StartDate: "2025-01-01"},
		{ID: "dining", Name: "Dining", Kind: planning.Expense, Category: "dining", Amount: planning.USDFromCents(60_000), Frequency: planning.Monthly, StartDate: "2025-01-01"},
		{ID: "travel", Name: "Travel", Kind: planning.Expense, Category: "travel", Amount: planning.USDFromCents(120_000), Frequency: planning.Quarterly, StartDate: "2025-01-01"},
		{ID: "salary", Name: "Salary", Kind: planning.Income, Amount: planning.USDFromCents(1_500_000), Frequency: planning.Monthly, StartDate: "2025-01-01"},
	} {
		if _, err := h.SaveEntry(ctx, e, ""); err != nil {
			t.Fatalf("SaveEntry(%s): %v", e.ID, err)
		}
	}

	// Case R-3 Brokerage ($800,000.00: ACME $100k, VTI $700k) + EquityGrants (unsettled $220k) + Quote ACME $150.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "taxable-main",
			Name:        "Taxable Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(80_000_000)),
			Holdings: []planning.InvestmentHolding{
				{Name: "Acme Corp", Symbol: "ACME", Value: planning.USDFromCents(10_000_000)},
				{Name: "Vanguard Total Stock", Symbol: "VTI", Value: planning.USDFromCents(70_000_000)},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID: "acme-rsu", Kind: "rsu", Symbol: "ACME", Owner: "Alex", GrantDate: "2024-06-01",
			TotalShares: planning.WholeShares(2000),
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "t1", VestDate: "2025-06-01", Shares: planning.WholeShares(1000)},
				{ID: "t2", VestDate: "2027-06-01", Shares: planning.WholeShares(1000)},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(acme-rsu): %v", err)
	}
	strike80 := mustRiskUnitPrice(t, "80.00")
	if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID: "acme-iso", Kind: "iso", Symbol: "ACME", Owner: "Alex", GrantDate: "2024-06-01",
			ExpirationDate: "2034-06-01", TotalShares: planning.WholeShares(1000), StrikePrice: &strike80,
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(acme-iso): %v", err)
	}
	strike250 := mustRiskUnitPrice(t, "250.00")
	if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID: "acme-iso-uw", Kind: "iso", Symbol: "ACME", Owner: "Alex", GrantDate: "2024-06-01",
			ExpirationDate: "2034-06-01", TotalShares: planning.WholeShares(500), StrikePrice: &strike250,
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(acme-iso-uw): %v", err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
		Symbol: "ACME", AsOf: time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC), Price: mustRiskUnitPrice(t, "150.00"), Source: "test",
	}}); err != nil {
		t.Fatalf("SaveQuotes: %v", err)
	}

	// Case R-1 OtherAsset ($100,000.00), RealEstateProperty main-home (purchasePrice $450k), Mortgage ($400,000.00).
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID: "art-1", Name: "Fine Art", Kind: planning.OtherAssetCollectible,
			ValuationUSD: riskUSDPtr(10_000_000), ValuedAsOf: "2026-06-01",
		},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID: "main-home", Name: "Main Home", Kind: "primary_residence", Owner: "Alex",
			PurchaseDate: "2020-01-01", PurchasePrice: planning.USDFromCents(45_000_000),
			PrimaryResidenceStartDate: "2020-01-01", PrimaryResidenceEndDate: "2050-01-01",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID: "mort-1", Date: "2026-06-01", Principal: planning.USDFromCents(40_000_000),
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}

	// Policies covering R-1 (umb-1), R-2 (term-port, term-emp, term-exp), and R-4 (ltd-emp).
	ben := &planning.PolicyBeneficiaries{
		Primary: []planning.PolicyBeneficiaryShare{{EntityID: "sam", Bps: 10000}},
	}
	for _, p := range []planning.InsurancePolicy{
		{
			ID: "umb-1", Kind: planning.InsurancePolicyUmbrella, Carrier: "SafeCo", PolicyNumber: "UM-9001",
			EmployerSponsored: false, InsuredEntityID: "alex", OwnerEntityID: "alex",
			CoverageAmount: planning.USDFromCents(100_000_000), Deductible: planning.USDFromCents(0), AnnualPremium: planning.USDFromCents(0),
			RenewalDate: "2026-01-01",
		},
		{
			ID: "term-port", Kind: planning.InsurancePolicyTermLife, Carrier: "Acme Life", PolicyNumber: "TL-9002",
			EmployerSponsored: false, InsuredEntityID: "alex", OwnerEntityID: "alex",
			LinkedExpenseID: "term-prem", CoverageAmount: planning.USDFromCents(100_000_000),
			Deductible: planning.USDFromCents(0), AnnualPremium: planning.USDFromCents(240_000),
			RenewalDate: "2026-01-01", TermEndDate: "2028-06-15", Beneficiaries: ben,
		},
		{
			ID: "term-emp", Kind: planning.InsurancePolicyTermLife, Carrier: "Group Life", PolicyNumber: "GE-9003",
			EmployerSponsored: true, InsuredEntityID: "alex", OwnerEntityID: "alex",
			CoverageAmount: planning.USDFromCents(80_000_000), Deductible: planning.USDFromCents(0), AnnualPremium: planning.USDFromCents(0),
			RenewalDate: "2026-01-01", TermEndDate: "2035-12-31", Beneficiaries: ben,
		},
		{
			ID: "term-exp", Kind: planning.InsurancePolicyTermLife, Carrier: "Old Life", PolicyNumber: "EX-9004",
			EmployerSponsored: false, InsuredEntityID: "alex", OwnerEntityID: "alex",
			CoverageAmount: planning.USDFromCents(50_000_000), Deductible: planning.USDFromCents(0), AnnualPremium: planning.USDFromCents(0),
			RenewalDate: "2025-06-14", TermEndDate: "2026-06-14", Beneficiaries: ben,
		},
		{
			ID: "ltd-emp", Kind: planning.InsurancePolicyDisability, Carrier: "Group LTD", PolicyNumber: "LD-9005",
			EmployerSponsored: true, InsuredEntityID: "alex", OwnerEntityID: "alex",
			CoverageAmount: planning.USDFromCents(9_600_000), Deductible: planning.USDFromCents(0), AnnualPremium: planning.USDFromCents(0),
			RenewalDate: "2026-01-01",
		},
	} {
		if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
			Payload: p, EffectiveAt: "2025-01-01",
		}); err != nil {
			t.Fatalf("SaveInsurancePolicy(%s): %v", p.ID, err)
		}
	}
}

func TestRiskOpsCasesR1ThroughR5GoCLIMCPParity(t *testing.T) {
	c := isolatedCLI(t)
	ctx := context.Background()

	callCLIOp := func(t *testing.T, db, op string, body any) json.RawMessage {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		return operationResult(t, c, string(raw), "--db", db, "ops", op, "-")
	}

	t.Run("cases_R1_through_R4_exact_parity_and_MCP_controls", func(t *testing.T) {
		db := filepath.Join(t.TempDir(), "risk-r1-r4.sqlite")
		seedRiskCasesR1ThroughR4Household(t, db)

		h, err := planning.Open(ctx, db)
		if err != nil {
			t.Fatal(err)
		}

		// Incomplete request (omitting realEstateMarketValues -> umbrella incomplete, Complete=false).
		reqIncomplete := planning.AssessHouseholdRiskRequest{
			AsOf:                      "2026-06-15",
			ExcludeDiversifiedSymbols: []string{"VTI"},
			DiscretionaryCategories:   []string{"dining", "travel"},
			TargetRunwayMonths:        riskIntPtr(6),
		}
		goInc, err := h.AssessHouseholdRisk(ctx, reqIncomplete)
		if err != nil {
			t.Fatalf("Go AssessHouseholdRisk(incomplete): %v", err)
		}

		// Complete request (R-1 through R-4 simultaneously).
		reqComplete := reqIncomplete
		reqComplete.RealEstateMarketValues = map[string]planning.USD{
			"main-home": planning.USDFromCents(50_000_000),
		}
		goComp, err := h.AssessHouseholdRisk(ctx, reqComplete)
		if err != nil {
			t.Fatalf("Go AssessHouseholdRisk(complete): %v", err)
		}

		// Case R-4 boundary: liquidCashOverrideUsd = $30,000.00 clears the $0.01 shortfall.
		reqRunwayClear := reqComplete
		reqRunwayClear.LiquidCashOverrideUSD = riskUSDPtr(3_000_000)
		goClear, err := h.AssessHouseholdRisk(ctx, reqRunwayClear)
		if err != nil {
			t.Fatalf("Go AssessHouseholdRisk(runwayClear): %v", err)
		}

		goGet, err := h.GetInsurancePolicy(ctx, "term-port")
		if err != nil {
			t.Fatalf("Go GetInsurancePolicy: %v", err)
		}
		empTrue := true
		goListEmp, err := h.ListInsurancePolicies(ctx, planning.ListInsurancePoliciesRequest{
			EmployerSponsored: &empTrue,
		})
		if err != nil {
			t.Fatalf("Go ListInsurancePolicies: %v", err)
		}
		if err := h.Close(); err != nil {
			t.Fatal(err)
		}

		// Verify canonical exact-cent and exact-bps values on Go results before parity comparison.
		if goInc.Complete || goInc.Umbrella.Status != planning.RiskStatusIncomplete || goInc.Umbrella.KnownNetWorthUSD.Cents() != 52_999_999 {
			t.Fatalf("unexpected R-1 incomplete Go result: complete=%v status=%s knownNW=%s", goInc.Complete, goInc.Umbrella.Status, goInc.Umbrella.KnownNetWorthUSD)
		}
		if !goComp.Complete {
			t.Fatalf("expected Complete=true for R-1..R-4")
		}
		// R-1: netWorth=$1,029,999.99, rawGap=$29,999.99, recommended=$2,000,000.00, recGap=$1,000,000.00, ratio=9709 bps
		if nw, ok := goComp.Umbrella.NetWorthUSD.Value(); !ok || nw.Cents() != 102_999_999 {
			t.Fatalf("R-1 netWorthUsd = %+v, want $1,029,999.99", goComp.Umbrella.NetWorthUSD)
		}
		if goComp.Umbrella.CoverageRatioBps == nil || *goComp.Umbrella.CoverageRatioBps != 9709 {
			t.Fatalf("R-1 coverageRatioBps = %v, want 9709", goComp.Umbrella.CoverageRatioBps)
		}
		// R-2: totalLifeCoverageGap=$0.00, portableLifeCoverageGap=$800,000.00
		if gap, ok := goComp.LifeAndExpiry.PortableLifeCoverageGapUSD.Value(); !ok || gap.Cents() != 80_000_000 {
			t.Fatalf("R-2 portableLifeCoverageGapUsd = %+v, want $800,000.00", goComp.LifeAndExpiry.PortableLifeCoverageGapUSD)
		}
		// R-3: ACME 3137 bps, settledGrantSharesExcluded=1000
		if goComp.Concentration.EmployerEquityConcentrationBps == nil || *goComp.Concentration.EmployerEquityConcentrationBps != 3137 {
			t.Fatalf("R-3 employerEquityConcentrationBps = %v, want 3137", goComp.Concentration.EmployerEquityConcentrationBps)
		}
		if goComp.Concentration.SettledGrantSharesExcluded.String() != "1000" {
			t.Fatalf("R-3 settledGrantSharesExcluded = %s, want 1000", goComp.Concentration.SettledGrantSharesExcluded)
		}
		// R-4: $29,999.99 -> 5 full months, 600 hundredths, $0.01 shortfall, meets=false; $30,000.00 -> $0.00 shortfall, meets=true
		if goComp.JobLossRunway.BaselineFullMonths == nil || *goComp.JobLossRunway.BaselineFullMonths != 5 ||
			goComp.JobLossRunway.BaselineRunwayMonthsHundredths == nil || *goComp.JobLossRunway.BaselineRunwayMonthsHundredths != 600 ||
			goComp.JobLossRunway.MeetsBaselineTarget == nil || *goComp.JobLossRunway.MeetsBaselineTarget {
			t.Fatalf("R-4 baseline runway unexpected: %+v", goComp.JobLossRunway)
		}
		if sf, ok := goComp.JobLossRunway.BaselineShortfallUSD.Value(); !ok || sf.Cents() != 1 {
			t.Fatalf("R-4 baselineShortfallUsd = %+v, want $0.01", goComp.JobLossRunway.BaselineShortfallUSD)
		}
		if sf, ok := goClear.JobLossRunway.BaselineShortfallUSD.Value(); !ok || sf.Cents() != 0 ||
			goClear.JobLossRunway.MeetsBaselineTarget == nil || !*goClear.JobLossRunway.MeetsBaselineTarget {
			t.Fatalf("R-4 $30,000.00 boundary unexpected: %+v", goClear.JobLossRunway)
		}

		// CLI --json parity checks.
		assertJSONEqual(t, "CLI get-insurance-policy", goGet, callCLIOp(t, db, "get-insurance-policy", map[string]any{"id": "term-port"}))
		assertJSONEqual(t, "CLI list-insurance-policies", goListEmp, callCLIOp(t, db, "list-insurance-policies", map[string]any{"employerSponsored": true}))
		assertJSONEqual(t, "CLI assess-household-risk (incomplete)", goInc, callCLIOp(t, db, "assess-household-risk", reqIncomplete))
		assertJSONEqual(t, "CLI assess-household-risk (complete R-1..R-4)", goComp, callCLIOp(t, db, "assess-household-risk", reqComplete))
		assertJSONEqual(t, "CLI assess-household-risk (R-4 $30k boundary)", goClear, callCLIOp(t, db, "assess-household-risk", reqRunwayClear))

		// Default read-only planfi mcp parity + write blocking with zero DB mutation.
		beforeBytes, err := os.ReadFile(db)
		if err != nil {
			t.Fatal(err)
		}
		roFrames := runC3MCPSession(t, []string{"--db", db, "mcp"},
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			mcpCallOpRequest(2, "get-insurance-policy", map[string]any{"id": "term-port"}),
			mcpCallOpRequest(3, "list-insurance-policies", map[string]any{"employerSponsored": true}),
			mcpCallOpRequest(4, "assess-household-risk", reqIncomplete),
			mcpCallOpRequest(5, "assess-household-risk", reqComplete),
			mcpCallOpRequest(6, "assess-household-risk", reqRunwayClear),
			mcpCallOpRequest(7, "household-opportunity-brief", map[string]any{"asOf": "2026-06-15"}),
			mcpCallOpRequest(8, "save-insurance-policy", map[string]any{
				"effectiveAt": "2026-06-15",
				"payload": map[string]any{
					"id": "home-1", "kind": "home", "carrier": "SafeHome", "policyNumber": "HM-1",
					"employerSponsored": false, "insuredEntityId": "alex", "ownerEntityId": "alex",
					"coverageAmount": map[string]any{"currency": "USD", "amount": "500000.00"},
					"deductible":     map[string]any{"currency": "USD", "amount": "2500.00"},
					"annualPremium":  map[string]any{"currency": "USD", "amount": "1800.00"},
					"renewalDate":    "2026-06-01",
				},
			}),
			mcpCallOpRequest(9, "archive-insurance-policy", map[string]any{
				"id": "term-exp", "effectiveAt": "2026-06-15", "expectedRevision": "1",
			}),
		)
		if len(roFrames) != 9 {
			t.Fatalf("read-only MCP returned %d frames, want 9", len(roFrames))
		}
		for _, tc := range []struct {
			idx   int
			label string
			want  any
		}{
			{1, "MCP get-insurance-policy", goGet},
			{2, "MCP list-insurance-policies", goListEmp},
			{3, "MCP assess-household-risk (incomplete)", goInc},
			{4, "MCP assess-household-risk (complete R-1..R-4)", goComp},
			{5, "MCP assess-household-risk (R-4 $30k boundary)", goClear},
		} {
			callRes, obj := decodeC3MCPToolResult(t, roFrames[tc.idx])
			if callRes.IsError {
				t.Fatalf("%s failed: %+v", tc.label, obj)
			}
			resRaw, err := json.Marshal(obj["result"])
			if err != nil {
				t.Fatal(err)
			}
			assertJSONEqual(t, tc.label, tc.want, resRaw)
		}
		briefCall, briefObj := decodeC3MCPToolResult(t, roFrames[6])
		if briefCall.IsError {
			t.Fatalf("MCP household-opportunity-brief failed: %+v", briefObj)
		}
		const wantBlockedMsg = "Write operations require starting planfi mcp with --allow-writes."
		for _, tc := range []struct {
			idx int
			op  string
		}{
			{7, "save-insurance-policy"},
			{8, "archive-insurance-policy"},
		} {
			callRes, obj := decodeC3MCPToolResult(t, roFrames[tc.idx])
			if !callRes.IsError || obj["code"] != "write_not_permitted" || obj["operation"] != tc.op || obj["message"] != wantBlockedMsg {
				t.Fatalf("read-only MCP %s = isError:%v %+v, want write_not_permitted", tc.op, callRes.IsError, obj)
			}
		}
		afterROBytes, err := os.ReadFile(db)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(beforeBytes, afterROBytes) {
			t.Fatal("read-only MCP mutated SQLite database bytes")
		}

		// --allow-writes permits save-insurance-policy (including R-1 umbrella upgrade to $2M) and archive-insurance-policy.
		rwFrames := runC3MCPSession(t, []string{"--db", db, "mcp", "--allow-writes"},
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			mcpCallOpRequest(2, "save-insurance-policy", map[string]any{
				"effectiveAt":      "2026-06-15",
				"expectedRevision": "1",
				"payload": map[string]any{
					"id": "umb-1", "kind": "umbrella", "carrier": "SafeCo", "policyNumber": "UM-9001",
					"employerSponsored": false, "insuredEntityId": "alex", "ownerEntityId": "alex",
					"coverageAmount": map[string]any{"currency": "USD", "amount": "2000000.00"},
					"deductible":     map[string]any{"currency": "USD", "amount": "0.00"},
					"annualPremium":  map[string]any{"currency": "USD", "amount": "750.00"},
					"renewalDate":    "2026-06-01",
				},
			}),
			mcpCallOpRequest(3, "archive-insurance-policy", map[string]any{
				"id": "term-exp", "effectiveAt": "2026-06-15", "expectedRevision": "1",
			}),
			mcpCallOpRequest(4, "assess-household-risk", reqComplete),
		)
		if len(rwFrames) != 4 {
			t.Fatalf("allow-writes MCP returned %d frames, want 4", len(rwFrames))
		}
		for idx := 1; idx <= 3; idx++ {
			callRes, obj := decodeC3MCPToolResult(t, rwFrames[idx])
			if callRes.IsError {
				t.Fatalf("allow-writes MCP step %d failed: %+v", idx, obj)
			}
		}

		// Confirm upgraded umbrella ($2,000,000.00 vs $1,029,999.99) clears both gaps (19417 bps) across Go, CLI, and MCP.
		h2, err := planning.Open(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		goUpgraded, err := h2.AssessHouseholdRisk(ctx, reqComplete)
		_ = h2.Close()
		if err != nil {
			t.Fatalf("Go AssessHouseholdRisk after upgrade: %v", err)
		}
		if rg, ok := goUpgraded.Umbrella.RecommendedGapUSD.Value(); !ok || rg.Cents() != 0 {
			t.Fatalf("upgraded recommendedGapUsd = %+v, want $0.00", goUpgraded.Umbrella.RecommendedGapUSD)
		}
		if goUpgraded.PolicySummary.ExpiredPolicyCount != 0 {
			t.Fatalf("after archiving term-exp, expiredPolicyCount = %d, want 0", goUpgraded.PolicySummary.ExpiredPolicyCount)
		}
		assertJSONEqual(t, "CLI assess-household-risk after MCP writes", goUpgraded, callCLIOp(t, db, "assess-household-risk", reqComplete))
		_, mcpUpgradedObj := decodeC3MCPToolResult(t, rwFrames[3])
		mcpUpgradedRaw, _ := json.Marshal(mcpUpgradedObj["result"])
		assertJSONEqual(t, "MCP assess-household-risk after MCP writes", goUpgraded, mcpUpgradedRaw)
	})

	t.Run("case_R5_zero_delta_budget_and_calendar_replay", func(t *testing.T) {
		db := filepath.Join(t.TempDir(), "risk-r5.sqlite")
		h, err := planning.Open(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-01",
			Payload:     planning.HouseholdEntity{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Example"},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(1_500_000), ""); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID: "umb-prem", Name: "Umbrella Annual Premium", Kind: planning.Expense, Category: "insurance",
			Frequency: planning.Annual, StartDate: "2026-06-05", Amount: planning.USDFromCents(42_500),
		}, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID: "paycheck", Name: "Salary", Kind: planning.Income,
			Frequency: planning.Monthly, StartDate: "2026-06-01", Amount: planning.USDFromCents(800_000),
		}, ""); err != nil {
			t.Fatal(err)
		}
		beforeMonth, err := h.MonthlyBudget(ctx, "2026-06")
		if err != nil {
			t.Fatal(err)
		}
		beforeCal, err := h.CashCalendar(ctx, planning.CashCalendarPeriod{Month: "2026-06", ReserveFloor: planning.USDFromCents(0)})
		if err != nil {
			t.Fatal(err)
		}
		if err := h.Close(); err != nil {
			t.Fatal(err)
		}
		calReq := map[string]any{
			"month":        "2026-06",
			"reserveFloor": map[string]any{"currency": "USD", "amount": "0.00"},
		}

		// Save, edit, and archive an insurance policy linked to umb-prem via CLI ops.
		callCLIOp(t, db, "save-insurance-policy", map[string]any{
			"effectiveAt": "2026-06-01",
			"payload": map[string]any{
				"id": "umb-r5", "kind": "umbrella", "carrier": "SafeCo", "policyNumber": "UMB-R5",
				"employerSponsored": false, "insuredEntityId": "alex", "ownerEntityId": "alex",
				"linkedExpenseId": "umb-prem",
				"coverageAmount":  map[string]any{"currency": "USD", "amount": "1000000.00"},
				"deductible":      map[string]any{"currency": "USD", "amount": "0.00"},
				"annualPremium":   map[string]any{"currency": "USD", "amount": "425.00"},
				"renewalDate":     "2026-06-05",
			},
		})
		assertJSONEqual(t, "R-5 budget-month after save", beforeMonth, callCLIOp(t, db, "budget-month", map[string]any{"month": "2026-06"}))
		assertJSONEqual(t, "R-5 budget-calendar after save", beforeCal, callCLIOp(t, db, "budget-calendar", calReq))

		callCLIOp(t, db, "save-insurance-policy", map[string]any{
			"effectiveAt":      "2026-06-02",
			"expectedRevision": "1",
			"payload": map[string]any{
				"id": "umb-r5", "kind": "umbrella", "carrier": "SafeCo", "policyNumber": "UMB-R5",
				"employerSponsored": false, "insuredEntityId": "alex", "ownerEntityId": "alex",
				"linkedExpenseId": "umb-prem",
				"coverageAmount":  map[string]any{"currency": "USD", "amount": "2000000.00"},
				"deductible":      map[string]any{"currency": "USD", "amount": "0.00"},
				"annualPremium":   map[string]any{"currency": "USD", "amount": "650.00"},
				"renewalDate":     "2026-06-05",
			},
		})
		assertJSONEqual(t, "R-5 budget-month after edit", beforeMonth, callCLIOp(t, db, "budget-month", map[string]any{"month": "2026-06"}))
		assertJSONEqual(t, "R-5 budget-calendar after edit", beforeCal, callCLIOp(t, db, "budget-calendar", calReq))

		callCLIOp(t, db, "archive-insurance-policy", map[string]any{
			"id": "umb-r5", "effectiveAt": "2026-06-15", "expectedRevision": "2",
		})
		assertJSONEqual(t, "R-5 budget-month after archive", beforeMonth, callCLIOp(t, db, "budget-month", map[string]any{"month": "2026-06"}))
		assertJSONEqual(t, "R-5 budget-calendar after archive", beforeCal, callCLIOp(t, db, "budget-calendar", calReq))
	})
}
