package cli_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("scenarios", runScenariosOperationContracts)
}

func runScenariosOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject
	usd := h.usd
	empty := object{}

	h.run("set-opening-cash", object{"date": "2024-02-01", "amount": usd})
	h.run("save-lender-loan", object{
		"id":                 "mortgage-defaults",
		"date":               "2024-01-01",
		"principal":          object{"currency": "USD", "amount": "300000.00"},
		"defaultApr":         0.07,
		"defaultMinPayment":  object{"currency": "USD", "amount": "2230.27"},
		"originalTermMonths": 264,
		"monthlyPI":          object{"currency": "USD", "amount": "2235.00"},
		"pmi":                object{"monthly": object{"currency": "USD", "amount": "180.00"}, "months": 36},
	})
	brokerage := object{"id": "synthetic-joint", "name": "Joint", "kind": "brokerage", "owners": []string{"Finch", "River"}, "institution": "Cinder", "asOf": "2026-01-31", "balance": object{"status": "known", "value": usd}}
	h.run("save-investment-account", object{"account": brokerage})

	id := object{"scenario": "base"}
	initial := h.run("create-scenario", object{"scenario": "base", "plan": h.plan}).(object)
	selected := object{"scenario": "base", "accountIds": []string{"synthetic-joint"}, "expectedRevisions": object{"synthetic-joint": "1"}, "months": 2}
	h.run("replay-forecast", h.run("saved-forecast-receipt", selected))
	h.run("get-scenario", id)
	h.run("extract-scenario", id)
	h.run("list-scenarios", empty)
	link := h.run("use-budget-cash", object{"scenario": "base", "action": "link", "month": "2024-02", "revision": initial["revision"]}).(object)
	if err := h.validateRequest("use-budget-cash", object{"scenario": "base", "action": "unlink"}); err == nil {
		t.Fatal("use-budget-cash schema accepted malformed unlink request without revision")
	}

	stateRes := h.run("household-state", object{}).(object)
	for _, key := range []string{"digest", "budget", "budgetCursor", "bank", "envelopes", "loans", "scenarios", "scenarioRevisions", "accounts", "accountRevisions", "quotes", "currency", "reportingCurrency", "reference", "reviews", "householdEntities", "estateInstruments", "ownershipEdges", "documents", "advisors", "otherAssets", "insurancePolicies", "householdMandate", "changeProposals", "decisionRecords", "exceptionStates", "monthlyCloses", "dataSources", "syncCoverages", "sourceRecords", "householdGoals", "householdLifeEvents", "baselinePlans", "taxYearPositions", "privateBusinessK1s", "evidenceRefs", "extractionIntakes", "closePolicy", "standingAuthorizations", "standingAuthUsages"} {
		if _, ok := stateRes[key]; !ok {
			t.Fatalf("household-state missing expected key %q in %+v", key, stateRes)
		}
	}
	if _, ok := stateRes["latestQuoteAsOf"]; ok {
		t.Fatalf("household-state unexpectedly set latestQuoteAsOf before any quotes were saved: %+v", stateRes["latestQuoteAsOf"])
	}
	initialChanges := h.run("household-changes", object{}).(object)
	if initialChanges["fullResyncRequired"] != true {
		t.Fatalf("expected fullResyncRequired=true when since is omitted, got %+v", initialChanges)
	}
	noChanges := h.run("household-changes", object{"since": stateRes}).(object)
	if noChanges["fullResyncRequired"] != false {
		t.Fatalf("expected fullResyncRequired=false on repeat state, got %+v", noChanges)
	}
	// Pre-A3 (v26) polling token omitting closePolicy, standingAuthorizations, and
	// standingAuthUsages must validate against the published household-changes
	// requestSchema and succeed without fullResyncRequired.
	v26Token := object{}
	for k, v := range stateRes {
		switch k {
		case "closePolicy", "standingAuthorizations", "standingAuthUsages":
			continue
		}
		v26Token[k] = v
	}
	v26Hasher := sha256.New()
	for _, dom := range []string{
		"budget", "bank", "envelopes", "loans", "scenarios", "accounts", "quotes", "currency",
		"reference", "reviews", "householdEntities", "estateInstruments", "ownershipEdges",
		"documents", "advisors", "otherAssets", "insurancePolicies", "householdMandate",
		"changeProposals", "decisionRecords", "exceptionStates", "monthlyCloses", "dataSources",
		"syncCoverages", "sourceRecords", "householdGoals", "householdLifeEvents", "baselinePlans",
		"taxYearPositions", "privateBusinessK1s", "evidenceRefs", "extractionIntakes",
	} {
		ds := stateRes[dom].(object)
		fmt.Fprintf(v26Hasher, "%s=%s\n", dom, ds["digest"].(string))
	}
	v26Token["digest"] = hex.EncodeToString(v26Hasher.Sum(nil))
	if err := h.validateRequest("household-changes", object{"since": v26Token}); err != nil {
		t.Fatalf("household-changes requestSchema rejected pre-A3 v26 token omitting A3 domains: %v", err)
	}
	v26Changes := h.run("household-changes", object{"since": v26Token}).(object)
	if v26Changes["fullResyncRequired"] != false {
		t.Fatalf("expected fullResyncRequired=false on pre-A3 v26 token, got %+v", v26Changes)
	}
	if changed, ok := v26Changes["changedDomains"].([]any); !ok || len(changed) != 0 {
		t.Fatalf("expected zero changedDomains on pre-A3 v26 token, got %+v", v26Changes["changedDomains"])
	}
	if freshState, ok := v26Changes["state"].(object); !ok || freshState["closePolicy"] == nil || freshState["standingAuthorizations"] == nil || freshState["standingAuthUsages"] == nil {
		t.Fatalf("expected fresh household-changes result.state to emit closePolicy, standingAuthorizations, and standingAuthUsages, got %+v", v26Changes["state"])
	}
	if err := h.validateRequest("household-changes", object{"unknownField": true}); err == nil {
		t.Fatal("household-changes schema accepted unknownField")
	}

	verifyRes := h.run("verify-household", object{}).(object)
	if verifyRes["valid"] != true {
		t.Fatalf("expected verify-household valid=true, got %+v", verifyRes)
	}
	if issues, ok := verifyRes["issues"].([]any); !ok || len(issues) != 0 {
		t.Fatalf("expected empty issues array from verify-household, got %+v", verifyRes["issues"])
	}
	if records, ok := verifyRes["records"].(object); !ok || records["scenario"] == nil {
		t.Fatalf("expected records map from verify-household, got %+v", verifyRes["records"])
	}
	if err := h.validateRequest("verify-household", object{"unknownField": true}); err == nil {
		t.Fatal("verify-household schema accepted unknownField")
	}
	invalidVerify := object{
		"valid":         false,
		"schemaVersion": 12,
		"records":       object{"scenario": 1},
		"issues":        []any{object{"code": "bogus_code", "collection": "scenario", "key": []any{"x"}, "message": "bad"}},
	}
	if err := h.validateResult("verify-household", invalidVerify); err == nil {
		t.Fatal("verify-household result schema accepted unknown issue code")
	}

	briefRes := h.run("household-opportunity-brief", h.examples["household-opportunity-brief"]).(object)
	if sections, ok := briefRes["sections"].([]any); !ok || len(sections) != 14 {
		t.Fatalf("expected 14 opportunity brief sections, got %+v", briefRes)
	}
	if _, hasMandate := briefRes["mandateApplied"]; hasMandate {
		t.Fatalf("expected mandateApplied omitted without mandate: %+v", briefRes)
	}
	for _, validReq := range []object{
		{"asOf": "2026-06-15", "alertMaterialityUsd": object{"currency": "USD", "amount": "0.00"}},
		{"asOf": "2026-06-15", "alertMaterialityUsd": object{"currency": "USD", "amount": "500.00"}},
		{"asOf": "2026-06-15", "householdRisk": object{"minUmbrellaCoverageRatioBps": 0}},
		{"asOf": "2026-06-15", "householdRisk": object{"minUmbrellaCoverageRatioBps": 15000}},
		{"asOf": "2026-06-15", "householdRisk": object{"minUmbrellaCoverageRatioBps": 100000}},
	} {
		if err := h.validateRequest("household-opportunity-brief", validReq); err != nil {
			t.Fatalf("household-opportunity-brief schema rejected valid request %+v: %v", validReq, err)
		}
	}
	for _, badReq := range []object{
		{"asOf": "2026-06-15", "alertMaterialityUsd": object{"currency": "USD", "amount": "-0.01"}},
		{"asOf": "2026-06-15", "householdRisk": object{"minUmbrellaCoverageRatioBps": -1}},
		{"asOf": "2026-06-15", "householdRisk": object{"minUmbrellaCoverageRatioBps": 100001}},
	} {
		if err := h.validateRequest("household-opportunity-brief", badReq); err == nil {
			t.Fatalf("household-opportunity-brief schema accepted invalid request %+v", badReq)
		}
	}
	briefWithMandate := object{}
	for k, v := range briefRes {
		briefWithMandate[k] = v
	}
	briefWithMandate["mandateApplied"] = object{
		"revision":    "1",
		"effectiveAt": "2026-06-01",
		"hydratedFields": []any{
			"alertMaterialityUsd",
			"cashCalendar.reserveFloor",
			"householdRisk.minUmbrellaCoverageRatioBps",
			"householdRisk.singleStockThresholdBps",
		},
	}
	if err := h.validateResult("household-opportunity-brief", briefWithMandate); err != nil {
		t.Fatalf("household-opportunity-brief result schema rejected valid mandateApplied: %v", err)
	}
	for _, badMandate := range []object{
		{"revision": "1", "effectiveAt": "2026-06-01", "hydratedFields": []any{}},
		{"revision": "1", "effectiveAt": "2026-06-01", "hydratedFields": []any{"unknownField"}},
		{"revision": "0", "effectiveAt": "2026-06-01", "hydratedFields": []any{"alertMaterialityUsd"}},
		{"revision": "1", "effectiveAt": "2026-06-01", "hydratedFields": []any{"alertMaterialityUsd"}, "extra": true},
	} {
		briefWithMandate["mandateApplied"] = badMandate
		if err := h.validateResult("household-opportunity-brief", briefWithMandate); err == nil {
			t.Fatalf("household-opportunity-brief result schema accepted malformed mandateApplied %+v", badMandate)
		}
	}
	h.run("household-opportunity-brief", object{
		"asOf": "2026-06-15",
		"socialSecurity": object{
			"spouses": []any{
				object{"birthDate": "1964-06-15", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2054-06"},
				object{"birthDate": "1964-06-15", "monthlyPia": object{"currency": "USD", "amount": "1500.00"}, "deathMonth": "2054-06"},
			},
			"claimPairs":             []any{object{"aAgeMonths": 744, "bAgeMonths": 744}, object{"aAgeMonths": 840, "bAgeMonths": 804}},
			"annualRealDiscountRate": 0.02,
		},
		"education529": object{
			"openingBalance":         object{"currency": "USD", "amount": "10000.00"},
			"openingBasis":           object{"currency": "USD", "amount": "4000.00"},
			"years":                  []any{},
			"ordinaryFederalRateBps": 2200,
			"rollover": object{
				"accountOpenedOn":                  "2008-01-15",
				"sameBeneficiarySinceOpening":      true,
				"beneficiaryAgeAtYearEnd":          24,
				"seasonedBalance":                  object{"currency": "USD", "amount": "10000.00"},
				"beneficiaryCompensation":          object{"currency": "USD", "amount": "20000.00"},
				"traditionalContributionsThisYear": object{"currency": "USD", "amount": "0.00"},
				"rothContributionsThisYear":        object{"currency": "USD", "amount": "0.00"},
				"priorRolloversThisYear":           object{"currency": "USD", "amount": "0.00"},
				"priorLifetimeRollovers":           object{"currency": "USD", "amount": "0.00"},
			},
		},
		"hsaStrategy": object{
			"startYear":                      2026,
			"ownerAge":                       45,
			"horizonYears":                   10,
			"state":                          "TX",
			"coverage":                       "self_only",
			"openingHsaBalance":              object{"currency": "USD", "amount": "10000.00"},
			"existingUnreimbursedReceipts":   object{"currency": "USD", "amount": "0.00"},
			"annualEmployerContribution":     object{"currency": "USD", "amount": "0.00"},
			"annualEmployeeContribution":     object{"currency": "USD", "amount": "0.00"},
			"annualQualifiedMedicalExpenses": object{"currency": "USD", "amount": "2000.00"},
			"annualMedicalExpenseGrowthRate": 0.0,
			"hsaAnnualReturn":                0.07,
			"alternativeAnnualReturn":        0.07,
			"alternativeAnnualYieldRate":     0.02,
			"alternativeYieldTaxKind":        "qualified_dividend",
			"currentOrdinaryMarginalRate":    0.24,
			"longTermCapitalGainsRate":       0.15,
			"terminalWithdrawalKind":         "qualified_medical",
		},
		"healthcareBridge": object{
			"coverageStartMonth": "2026-01",
			"medicareStartMonth": "2027-01",
			"state":              "CA",
			"householdSize":      1,
			"filingStatus":       "single",
			"ordinaryIncome":     object{"currency": "USD", "amount": "45000.00"},
			"marketplace": object{
				"monthlyEnrollmentPremium": object{"currency": "USD", "amount": "1221.30"},
				"monthlyBenchmarkPremium":  object{"currency": "USD", "amount": "1221.30"},
				"eligibility":              "eligible_federal_coverage",
			},
			"cobra": object{
				"monthlyPremium": object{"currency": "USD", "amount": "800.00"},
				"months":         12,
			},
			"cashFlow": object{
				"openingCash":         object{"currency": "USD", "amount": "5000.00"},
				"annualOtherSpending": object{"currency": "USD", "amount": "0.00"},
			},
		},
		"householdRisk": object{
			"netWorthOverrideUsd":      object{"currency": "USD", "amount": "1500000.00"},
			"annualHouseholdIncomeUsd": object{"currency": "USD", "amount": "180000.00"},
			"liquidCashOverrideUsd":    object{"currency": "USD", "amount": "20000.00"},
			"baselineMonthlySpendUsd":  object{"currency": "USD", "amount": "5000.00"},
		},
	})
	if err := h.validateRequest("household-opportunity-brief", object{"asOf": "2026-06-15", "extra": true}); err == nil {
		t.Fatal("schema accepted unknown field in household-opportunity-brief request")
	}
	if err := h.validateRequest("household-opportunity-brief", object{"asOf": "2026-06-15", "householdRisk": object{"asOf": "2026-06-15"}}); err == nil {
		t.Fatal("schema accepted asOf inside household-opportunity-brief householdRisk")
	}
	if err := h.validateRequest("household-opportunity-brief", object{"asOf": "2026-06-15", "householdRisk": object{"targetRunwayMonths": 0}}); err == nil {
		t.Fatal("schema accepted out-of-range targetRunwayMonths in household-opportunity-brief householdRisk")
	}
	if err := h.validateRequest("household-opportunity-brief", object{"asOf": "2026-06-15", "scenario": "   "}); err == nil {
		t.Fatal("schema accepted whitespace-only scenario in household-opportunity-brief request")
	}
	if err := h.validateRequest("household-opportunity-brief", object{
		"asOf": "2026-06-15",
		"mortgageRefinance": object{
			"loanId":                 "home-mtg",
			"currentBalance":         object{"currency": "USD", "amount": "300000.00"},
			"currentAnnualRate":      0.07,
			"currentRemainingMonths": 336,
			"newAnnualRate":          0.055,
			"newTermMonths":          360,
			"closingCostMode":        "upfront_cash",
			"closingCosts":           object{"currency": "USD", "amount": "4000.00"},
			"horizonMonths":          60,
		},
	}); err == nil {
		t.Fatal("schema accepted both loanId and currentBalance in household-opportunity-brief mortgageRefinance")
	}
	h.run("household-opportunity-brief", object{
		"asOf":     "2026-06-15",
		"scenario": "base",
		"debtPayoff": object{
			"extraMonthlyPayment": object{"currency": "USD", "amount": "100.00"},
		},
		"mortgageRefinance": object{
			"newAnnualRate":   0.055,
			"newTermMonths":   360,
			"closingCostMode": "upfront_cash",
			"closingCosts":    object{"currency": "USD", "amount": "4000.00"},
			"newPMI":          object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
			"horizonMonths":   60,
		},
		"education529": object{
			"years": []any{},
		},
	})

	h.run("review", object{"scenario": "base", "asOf": "2024-02-29"})
	months := object{"scenario": "base", "months": 2}
	h.run("saved-forecast", months)
	h.run("saved-forecast-summary", months)
	h.run("saved-backtest", object{"scenario": "base", "months": 12})
	if err := h.validateRequest("saved-backtest", object{"scenario": "base", "months": 12, "extra": true}); err == nil {
		t.Fatal("schema accepted unknown field in saved-backtest request")
	}
	h.run("saved-spending-paths", object{"scenario": "base", "months": 12, "seed": 42, "pathCount": 4})
	h.run("saved-spending-paths", object{"scenario": "base", "months": 12, "seed": 42, "pathCount": 4, "spendingPolicy": object{"kind": "percent_of_portfolio", "withdrawalRate": 0.04}})
	receipt := h.run("saved-forecast-receipt", months)
	h.run("replay-forecast", receipt)

	fork := h.run("fork-scenario", object{"source": "base", "target": "alt", "revision": link["revision"]}).(object)
	edit := h.run("edit-scenario", object{"scenario": "alt", "revision": fork["revision"], "path": "stocks.annualAppreciationRate", "value": 0.02}).(object)
	h.run("compare-scenarios", object{"baseline": "base", "alternative": "alt", "months": 2})
	h.run("archive-scenario", object{"scenario": "alt", "revision": edit["revision"]})

	h.run("save-quotes", object{"items": []object{{"symbol": "DEMO", "price": object{"currency": "USD", "amount": "40.00"}, "asOf": "2026-02-06T21:00:00Z", "source": "synthetic"}}})
	stateWithQuotes := h.run("household-state", object{}).(object)
	if got, ok := stateWithQuotes["latestQuoteAsOf"].(string); !ok || got == "" {
		t.Fatalf("household-state missing latestQuoteAsOf after save-quotes: %+v", stateWithQuotes)
	}
}

func TestOpportunityBriefMandateHydrationCLI(t *testing.T) {
	requireSQLite(t)
	db := filepath.Join(t.TempDir(), "brief-mandate.sqlite")
	cfg := cli.Config{}

	var spec struct {
		RequestSchema jsonschema.Schema `json:"requestSchema"`
		ResultSchema  jsonschema.Schema `json:"resultSchema"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "household-opportunity-brief"), &spec); err != nil {
		t.Fatalf("schema household-opportunity-brief: %v", err)
	}
	reqSchema, err := spec.RequestSchema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve requestSchema: %v", err)
	}
	resSchema, err := spec.ResultSchema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve resultSchema: %v", err)
	}

	// Seed opening cash of $10,000.00 on 2026-06-01 and a scheduled bill of $300.00 due 2026-06-10
	// (leaving lowest cash $9,700.00 -> breaches a $10,000 mandate floor by $300.00, which is below a $500 materiality threshold).
	mustCommand(t, cfg, db, `{"date":"2026-06-01","amount":{"currency":"USD","amount":"10000.00"}}`, "ops", "set-opening-cash")
	mustCommand(t, cfg, db, `{
		"entry": {
			"id": "util-june",
			"name": "Utilities",
			"kind": "expense",
			"category": "utilities",
			"frequency": "monthly",
			"startDate": "2026-06-10",
			"amount": {"currency": "USD", "amount": "300.00"}
		}
	}`, "ops", "save-entry")

	// Mode 1: No mandate -> $0.00 reserve floor (no breach), 13 sections, mandateApplied omitted.
	baseReq := `{"asOf":"2026-06-15","householdRisk":{"netWorthOverrideUsd":{"currency":"USD","amount":"1000000.00"}}}`
	var reqAny any
	if err := json.Unmarshal([]byte(baseReq), &reqAny); err != nil {
		t.Fatal(err)
	}
	if err := reqSchema.Validate(reqAny); err != nil {
		t.Fatalf("base request schema: %v", err)
	}
	baseRaw := mustCommand(t, cfg, db, baseReq, "ops", "household-opportunity-brief")
	var baseAny map[string]any
	if err := json.Unmarshal(baseRaw, &baseAny); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(baseAny); err != nil {
		t.Fatalf("base result schema: %v", err)
	}
	if _, hasMandate := baseAny["mandateApplied"]; hasMandate {
		t.Fatalf("expected mandateApplied omitted without mandate: %s", baseRaw)
	}

	// Save active mandate effective 2026-06-01: cashReserveFloor=$10,000, alertMaterialityUsd=$500,
	// maxSingleStockBps=800, minUmbrellaCoverageRatioBps=15000.
	h, err := planning.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveHouseholdMandate(context.Background(), planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.HouseholdMandate{
			CashReserveFloor:    planning.USDFromCents(10_000_00),
			CashReserveTarget:   planning.USDFromCents(20_000_00),
			MonthlyInvestTarget: planning.USDFromCents(1_000_00),
			AllocationTargets: []planning.MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
			},
			MaxSingleStockBps:           800,
			MinUmbrellaCoverageRatioBps: 15000,
			TaxPriorityOrder:            []string{planning.TaxPriorityEmergencyCash},
			AlertMaterialityUSD:         planning.USDFromCents(500_00),
			FamilyPriorities:            []string{},
		},
	}); err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	// Mode 2: Active mandate hydrates all 4 fields, tags $300 cash breach belowMateriality=true without dropping it,
	// scales umbrella gap to $2,000,000 (above $500 materiality -> belowMateriality omitted), keeps 14 sections.
	hydRaw := mustCommand(t, cfg, db, baseReq, "ops", "household-opportunity-brief")
	var hydAny map[string]any
	if err := json.Unmarshal(hydRaw, &hydAny); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(hydAny); err != nil {
		t.Fatalf("hydrated result schema: %v", err)
	}
	var hydRes planning.OpportunityBriefResult
	if err := json.Unmarshal(hydRaw, &hydRes); err != nil {
		t.Fatal(err)
	}
	if len(hydRes.Sections) != 14 {
		t.Fatalf("sections len = %d, want 14", len(hydRes.Sections))
	}
	if hydRes.MandateApplied == nil || hydRes.MandateApplied.Revision != "1" || hydRes.MandateApplied.EffectiveAt != "2026-06-01" ||
		!slices.Equal(hydRes.MandateApplied.HydratedFields, []string{
			"alertMaterialityUsd",
			"cashCalendar.reserveFloor",
			"householdRisk.minUmbrellaCoverageRatioBps",
			"householdRisk.singleStockThresholdBps",
		}) {
		t.Fatalf("unexpected mandateApplied: %+v", hydRes.MandateApplied)
	}
	var sawCashBreach, sawUmbrellaGap bool
	for _, it := range hydRes.Opportunities {
		switch it.Kind {
		case "cash_reserve_breach":
			sawCashBreach = true
			if !it.BelowMateriality {
				t.Fatalf("expected $300 cash_reserve_breach to have belowMateriality=true: %+v", it)
			}
		case "risk_umbrella_liability_gap":
			sawUmbrellaGap = true
			if it.BelowMateriality {
				t.Fatalf("expected $2,000,000 umbrella gap to have belowMateriality=false: %+v", it)
			}
			if val, ok := it.Metric.Value.Value(); !ok || val.Cents() != 200_000_000 {
				t.Fatalf("hydrated umbrella gap = %+v, want $2,000,000.00", it.Metric.Value)
			}
		}
	}
	if !sawCashBreach || !sawUmbrellaGap {
		t.Fatalf("expected both cash_reserve_breach and risk_umbrella_liability_gap in %+v", hydRes.Opportunities)
	}

	// Mode 3: Full explicit override ($0.00 reserveFloor, $0.00 materiality, explicit risk thresholds including 0)
	// honors overrides 100% and omits mandateApplied.
	overrideReq := `{
		"asOf": "2026-06-15",
		"alertMaterialityUsd": {"currency": "USD", "amount": "0.00"},
		"cashCalendar": {"reserveFloor": {"currency": "USD", "amount": "0.00"}},
		"householdRisk": {
			"netWorthOverrideUsd": {"currency": "USD", "amount": "1000000.00"},
			"singleStockThresholdBps": 2500,
			"minUmbrellaCoverageRatioBps": 0
		}
	}`
	var ovReqAny any
	if err := json.Unmarshal([]byte(overrideReq), &ovReqAny); err != nil {
		t.Fatal(err)
	}
	if err := reqSchema.Validate(ovReqAny); err != nil {
		t.Fatalf("override request schema: %v", err)
	}
	overrideRaw := mustCommand(t, cfg, db, overrideReq, "ops", "household-opportunity-brief")
	var overrideAny map[string]any
	if err := json.Unmarshal(overrideRaw, &overrideAny); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(overrideAny); err != nil {
		t.Fatalf("override result schema: %v", err)
	}
	if _, hasMandate := overrideAny["mandateApplied"]; hasMandate {
		t.Fatalf("expected mandateApplied omitted on full explicit override: %s", overrideRaw)
	}
	var overrideRes planning.OpportunityBriefResult
	if err := json.Unmarshal(overrideRaw, &overrideRes); err != nil {
		t.Fatal(err)
	}
	if len(overrideRes.Opportunities) != 0 {
		t.Fatalf("expected 0 opportunities with $0 floor and 0 bps umbrella ratio, got %+v", overrideRes.Opportunities)
	}
}

func TestOpportunityBriefTaxYearPositionDraft202012Schema(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "brief-tax-year.sqlite")
	ctx := t.Context()

	var contract struct {
		ResultSchema json.RawMessage `json:"resultSchema"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "household-opportunity-brief"), &contract); err != nil {
		t.Fatalf("ops schema household-opportunity-brief: %v", err)
	}
	var resS jsonschema.Schema
	if err := json.Unmarshal(contract.ResultSchema, &resS); err != nil {
		t.Fatalf("unmarshal resultSchema: %v", err)
	}
	resSchema, err := resS.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve resultSchema: %v", err)
	}

	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	val := planning.USDFromCents(150_000_00)
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.OtherAsset{
			ID:           "cedar-lp",
			Name:         "Cedar Partners LP",
			Kind:         planning.OtherAssetPrivateBusiness,
			ValuationUSD: &val,
			ValuedAsOf:   "2026-01-01",
		},
	}); err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt: "2026-03-01",
		Payload: planning.PrivateBusinessK1{
			ID:           "k1-cedar-2025",
			AssetID:      "cedar-lp",
			TaxYear:      2025,
			EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
			Status:       planning.PrivateBusinessK1StatusFinal,
			ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			CapitalAccount: &planning.PrivateBusinessCapitalAccount{
				Method:           planning.PrivateBusinessCapitalMethodTaxBasis,
				BeginningCapital: planning.USDFromCents(100_000_00),
				EndingCapital:    planning.USDFromCents(100_000_00),
			},
		},
	}); err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt: "2026-06-15",
		Payload: planning.PrivateBusinessK1{
			ID:           "k1-cedar-2026",
			AssetID:      "cedar-lp",
			TaxYear:      2026,
			EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
			Status:       planning.PrivateBusinessK1StatusEstimated,
			ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			CapitalAccount: &planning.PrivateBusinessCapitalAccount{
				Method:           planning.PrivateBusinessCapitalMethodTaxBasis,
				BeginningCapital: planning.USDFromCents(100_000_01),
				EndingCapital:    planning.USDFromCents(100_000_01),
			},
		},
	}); err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	if _, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2026-01-15",
		Payload: planning.TaxYearPosition{
			TaxYear:      2026,
			FilingStatus: planning.TaxYearFilingStatusSingle,
			PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
				ReturnFiled: true,
				AGI:         planning.USDFromCents(120_000_00),
				TotalTax:    planning.USDFromCents(20_000_00),
			},
			EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
				{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-14", Amount: planning.USDFromCents(5_000_00)},
			},
		},
	}); err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	_ = h.Close()

	raw := mustCommand(t, cfg, db, `{"asOf":"2026-06-20","alertMaterialityUsd":{"currency":"USD","amount":"100.00"},"quietMode":true,"includeSuppressed":true}`, "ops", "household-opportunity-brief")
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(obj); err != nil {
		t.Fatalf("tax_year_position opportunity brief failed Draft 2020-12 schema: %v\n%s", err, raw)
	}
	var res planning.OpportunityBriefResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Sections) != 14 || res.Sections[13].Section != "tax_year_position" || res.Sections[13].Status != "incomplete" {
		t.Fatalf("unexpected sections[13]: %+v", res.Sections)
	}
	if res.QuietSummary == nil || res.QuietSummary.SuppressedByMateriality != 1 {
		t.Fatalf("expected +$0.01 K-1 continuity delta suppressed by materiality, got %+v", res.QuietSummary)
	}
}
