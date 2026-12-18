package planning

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
)

func mandateIntPtr(v int) *int { return &v }

func mandateUSDPtr(cents int64) *USD {
	u := USDFromCents(cents)
	return &u
}

func mandateBalancePtr(b Balance) *Balance { return &b }

func sampleMandateEvalTargets() []MandateAllocationTarget {
	return []MandateAllocationTarget{
		{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
		{AssetClass: "intl_equity", TargetBps: 2000, BandBps: 500},
		{AssetClass: "bonds", TargetBps: 2000, BandBps: 500},
	}
}

func makeFiveRules(statuses [5]string, materials [5]bool) []MandateRuleEvaluation {
	order := mandateCanonicalRuleOrder()
	rules := make([]MandateRuleEvaluation, MandateRuleCount)
	for i := 0; i < MandateRuleCount; i++ {
		rules[i] = MandateRuleEvaluation{
			RuleID:      order[i],
			Status:      statuses[i],
			Material:    materials[i],
			ObservedUSD: KnownBalance(USDFromCents(0)),
			TargetUSD:   KnownBalance(USDFromCents(0)),
			VarianceUSD: KnownBalance(USDFromCents(0)),
			Message:     "ok",
			Diagnostics: []MandateRuleDiagnostic{},
		}
	}
	return rules
}

func TestEvaluateMandateTypes(t *testing.T) {
	t.Parallel()

	t.Run("canonical rule IDs and status constants", func(t *testing.T) {
		if MandateRuleCount != 5 {
			t.Fatalf("MandateRuleCount = %d, want 5", MandateRuleCount)
		}
		wantOrder := [5]string{
			MandateRuleCashReserve,
			MandateRuleMonthlyInvestTarget,
			MandateRuleAllocationTargets,
			MandateRuleMaxSingleStock,
			MandateRuleUmbrellaCoverage,
		}
		if got := mandateCanonicalRuleOrder(); got != wantOrder {
			t.Fatalf("mandateCanonicalRuleOrder() = %v, want %v", got, wantOrder)
		}
		for _, id := range wantOrder {
			if !IsValidMandateRuleID(id) {
				t.Fatalf("expected rule ID %q to be valid", id)
			}
		}
		for _, bad := range []string{"", "cashReserve", "unknown", " cash_reserve "} {
			if IsValidMandateRuleID(bad) {
				t.Fatalf("expected rule ID %q to be invalid", bad)
			}
		}

		for _, status := range []string{
			MandateStatusPass,
			MandateStatusWarn,
			MandateStatusBreach,
			MandateStatusIncomplete,
			MandateStatusNotApplicable,
		} {
			if !IsValidMandateStatus(status) {
				t.Fatalf("expected status %q to be valid", status)
			}
		}
		for _, bad := range []string{"", "PASS", "warning", "error", " pass "} {
			if IsValidMandateStatus(bad) {
				t.Fatalf("expected status %q to be invalid", bad)
			}
		}
	})

	t.Run("JSON round-trip for EvaluateMandateRequest and EvaluateMandateResult", func(t *testing.T) {
		req := EvaluateMandateRequest{
			AsOf:       "2026-06-15",
			Month:      "2026-06",
			AccountIDs: []string{"brokerage-b", "brokerage-a"},
			RealEstateMarketValues: map[string]USD{
				"primary-home": USDFromCents(75000000),
			},
			NetWorthOverrideUSD: mandateUSDPtr(100000000),
			SymbolPrices: map[string]UnitPrice{
				"acme": mustUnitPrice(t, "125.50"),
			},
			EmployerSymbols:           []string{"acme"},
			ExcludeDiversifiedSymbols: []string{"vti"},
			LiquidCashOverrideUSD:     mandateUSDPtr(3000000),
		}
		canonReq, err := req.Canonical()
		if err != nil {
			t.Fatalf("Canonical failed: %v", err)
		}
		rawReq, err := json.Marshal(canonReq)
		if err != nil {
			t.Fatalf("Marshal request failed: %v", err)
		}
		var rtReq EvaluateMandateRequest
		if err := json.Unmarshal(rawReq, &rtReq); err != nil {
			t.Fatalf("Unmarshal request failed: %v", err)
		}
		if !slices.Equal(rtReq.AccountIDs, []string{"brokerage-b", "brokerage-a"}) {
			t.Fatalf("AccountIDs order not preserved: got %v", rtReq.AccountIDs)
		}
		if !slices.Equal(rtReq.EmployerSymbols, []string{"ACME"}) {
			t.Fatalf("EmployerSymbols = %v, want [ACME]", rtReq.EmployerSymbols)
		}
		if !slices.Equal(rtReq.ExcludeDiversifiedSymbols, []string{"VTI"}) {
			t.Fatalf("ExcludeDiversifiedSymbols = %v, want [VTI]", rtReq.ExcludeDiversifiedSymbols)
		}

		rules := makeFiveRules(
			[5]string{MandateStatusBreach, MandateStatusWarn, MandateStatusPass, MandateStatusIncomplete, MandateStatusNotApplicable},
			[5]bool{true, false, false, false, false},
		)
		rules[0].SecondaryVarianceUSD = mandateBalancePtr(KnownBalance(USDFromCents(-1000001)))
		rules[2].ObservedBps = mandateIntPtr(6000)
		rules[2].TargetBps = mandateIntPtr(6000)
		rules[2].VarianceBps = mandateIntPtr(0)
		rules[2].SubjectRef = "us_equity"
		rules[2].AllocationDetails = []MandateAllocationEvaluation{
			{
				AssetClass:  "us_equity",
				TargetBps:   6000,
				BandBps:     500,
				ActualBps:   6000,
				DriftBps:    0,
				ObservedUSD: USDFromCents(6000000),
				TargetUSD:   USDFromCents(6000000),
				VarianceUSD: USDFromCents(0),
				Status:      MandateStatusPass,
				Material:    false,
			},
		}
		rules[3].ObservedUSD = Balance{}
		rules[3].TargetUSD = Balance{}
		rules[3].VarianceUSD = Balance{}
		rules[3].Diagnostics = []MandateRuleDiagnostic{
			{
				Code:       "missing_quote",
				SubjectRef: "ACME",
				Message:    "Missing quote for ACME",
			},
		}

		summary, overall, complete, err := summarizeMandateRules(rules)
		if err != nil {
			t.Fatalf("summarizeMandateRules failed: %v", err)
		}
		res := EvaluateMandateResult{
			AsOf:                "2026-06-15",
			Month:               "2026-06",
			SnapshotDigest:      "sha256:0123456789abcdef",
			MandateRevision:     RevisionFromInt64(2),
			MandateEffectiveAt:  "2026-01-01",
			AlertMaterialityUSD: USDFromCents(50000),
			TaxPriorityOrder:    []string{TaxPriorityEmergencyCash, TaxPriority401kMatch},
			FamilyPriorities:    []string{},
			OverallStatus:       overall,
			Complete:            complete,
			Summary:             summary,
			Rules:               rules,
		}
		rawRes, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("Marshal result failed: %v", err)
		}
		if !strings.Contains(string(rawRes), `"familyPriorities":[]`) {
			t.Fatalf("expected non-null empty familyPriorities array in %s", string(rawRes))
		}
		if !strings.Contains(string(rawRes), `"diagnostics":[]`) {
			t.Fatalf("expected non-null empty diagnostics array in %s", string(rawRes))
		}
		if !strings.Contains(string(rawRes), `"varianceBps":0`) {
			t.Fatalf("expected explicit 0 varianceBps pointer to serialize in %s", string(rawRes))
		}

		var rtRes EvaluateMandateResult
		if err := json.Unmarshal(rawRes, &rtRes); err != nil {
			t.Fatalf("Unmarshal result failed: %v", err)
		}
		if rtRes.OverallStatus != MandateStatusBreach || rtRes.Complete {
			t.Fatalf("unexpected round-trip overall=%q complete=%v", rtRes.OverallStatus, rtRes.Complete)
		}
		if rtRes.Summary != summary {
			t.Fatalf("summary mismatch: got %+v, want %+v", rtRes.Summary, summary)
		}
		if len(rtRes.Rules) != 5 || len(rtRes.Rules[2].AllocationDetails) != 1 || len(rtRes.Rules[3].Diagnostics) != 1 {
			t.Fatalf("rules round-trip mismatch: %+v", rtRes.Rules)
		}
		if rtRes.FamilyPriorities == nil || len(rtRes.FamilyPriorities) != 0 {
			t.Fatalf("expected non-nil empty FamilyPriorities, got %#v", rtRes.FamilyPriorities)
		}
	})

	t.Run("result types reject unknown fields and null slice elements", func(t *testing.T) {
		var s MandateComplianceSummary
		err := json.Unmarshal([]byte(`{"totalRules":5,"passCount":5,"warnCount":0,"breachCount":0,"incompleteCount":0,"notApplicableCount":0,"materialBreachCount":0,"materialWarnCount":0,"extra":1}`), &s)
		assertMandateInvalidPointer(t, err, "/extra")

		var rule MandateRuleEvaluation
		err = json.Unmarshal([]byte(`{"ruleId":"cash_reserve","status":"pass","material":false,"observedUsd":{"status":"unknown"},"targetUsd":{"status":"unknown"},"varianceUsd":{"status":"unknown"},"message":"ok","diagnostics":[null]}`), &rule)
		assertMandateInvalidPointer(t, err, "/diagnostics/0")

		err = json.Unmarshal([]byte(`{"ruleId":"allocation_targets","status":"pass","material":false,"observedUsd":{"status":"unknown"},"targetUsd":{"status":"unknown"},"varianceUsd":{"status":"unknown"},"message":"ok","allocationDetails":[null],"diagnostics":[]}`), &rule)
		assertMandateInvalidPointer(t, err, "/allocationDetails/0")

		var res EvaluateMandateResult
		err = json.Unmarshal([]byte(`{"asOf":"2026-06-15","month":"2026-06","snapshotDigest":"sha256:abc","mandateRevision":"1","mandateEffectiveAt":"2026-01-01","alertMaterialityUsd":{"currency":"USD","amount":"500.00"},"taxPriorityOrder":["emergency_cash"],"familyPriorities":[null],"overallStatus":"pass","complete":true,"summary":{"totalRules":5,"passCount":5,"warnCount":0,"breachCount":0,"incompleteCount":0,"notApplicableCount":0,"materialBreachCount":0,"materialWarnCount":0},"rules":[]}`), &res)
		assertMandateInvalidPointer(t, err, "/familyPriorities/0")

		err = json.Unmarshal([]byte(`{"asOf":"2026-06-15","month":"2026-06","snapshotDigest":"sha256:abc","mandateRevision":"1","mandateEffectiveAt":"2026-01-01","alertMaterialityUsd":{"currency":"USD","amount":"500.00"},"taxPriorityOrder":["emergency_cash"],"familyPriorities":[],"overallStatus":"pass","complete":true,"summary":{"totalRules":5,"passCount":5,"warnCount":0,"breachCount":0,"incompleteCount":0,"notApplicableCount":0,"materialBreachCount":0,"materialWarnCount":0},"rules":[null]}`), &res)
		assertMandateInvalidPointer(t, err, "/rules/0")
	})
}

func TestEvaluateMandateValidation(t *testing.T) {
	t.Parallel()

	t.Run("valid minimal and canonical requests", func(t *testing.T) {
		var minimal EvaluateMandateRequest
		if err := json.Unmarshal([]byte(`{"asOf":"2026-06-15"}`), &minimal); err != nil {
			t.Fatalf("Unmarshal minimal failed: %v", err)
		}
		if minimal.Month != "" {
			t.Fatalf("expected omitted Month to stay empty, got %q", minimal.Month)
		}
		if minimal.EffectiveMonth() != "2026-06" {
			t.Fatalf("EffectiveMonth() = %q, want 2026-06", minimal.EffectiveMonth())
		}

		var withPriorMonth EvaluateMandateRequest
		if err := json.Unmarshal([]byte(`{
			"asOf":"2026-06-15",
			"month":"2026-05",
			"accountIds":["acct-z","acct-a"],
			"realEstateMarketValues":{"home":{"currency":"USD","amount":"0.00"}},
			"netWorthOverrideUsd":{"currency":"USD","amount":"0.00"},
			"symbolPrices":{"msft":{"currency":"USD","amount":"410.25"},"aapl":{"currency":"USD","amount":"215.00"}},
			"employerSymbols":[" msft ","aapl"],
			"excludeDiversifiedSymbols":["vxus","vti"],
			"liquidCashOverrideUsd":{"currency":"USD","amount":"0.00"}
		}`), &withPriorMonth); err != nil {
			t.Fatalf("Unmarshal full failed: %v", err)
		}
		if withPriorMonth.EffectiveMonth() != "2026-05" {
			t.Fatalf("EffectiveMonth() = %q, want 2026-05", withPriorMonth.EffectiveMonth())
		}
		if !slices.Equal(withPriorMonth.AccountIDs, []string{"acct-z", "acct-a"}) {
			t.Fatalf("AccountIDs = %v, want [acct-z acct-a]", withPriorMonth.AccountIDs)
		}
		if !slices.Equal(withPriorMonth.EmployerSymbols, []string{"AAPL", "MSFT"}) {
			t.Fatalf("EmployerSymbols = %v, want [AAPL MSFT]", withPriorMonth.EmployerSymbols)
		}
		if !slices.Equal(withPriorMonth.ExcludeDiversifiedSymbols, []string{"VTI", "VXUS"}) {
			t.Fatalf("ExcludeDiversifiedSymbols = %v, want [VTI VXUS]", withPriorMonth.ExcludeDiversifiedSymbols)
		}
		if _, ok := withPriorMonth.SymbolPrices["MSFT"]; !ok {
			t.Fatalf("expected normalized MSFT key in SymbolPrices: %+v", withPriorMonth.SymbolPrices)
		}
		if withPriorMonth.NetWorthOverrideUSD == nil || withPriorMonth.NetWorthOverrideUSD.Cents() != 0 {
			t.Fatalf("expected $0.00 NetWorthOverrideUSD, got %+v", withPriorMonth.NetWorthOverrideUSD)
		}
		if withPriorMonth.LiquidCashOverrideUSD == nil || withPriorMonth.LiquidCashOverrideUSD.Cents() != 0 {
			t.Fatalf("expected $0.00 LiquidCashOverrideUSD, got %+v", withPriorMonth.LiquidCashOverrideUSD)
		}

		// Canonical clones maps, slices, and pointers so caller mutation cannot alias.
		orig := EvaluateMandateRequest{
			AsOf:                      "2026-06-15",
			AccountIDs:                []string{"a1"},
			RealEstateMarketValues:    map[string]USD{"home": USDFromCents(50000000)},
			NetWorthOverrideUSD:       mandateUSDPtr(100000000),
			SymbolPrices:              map[string]UnitPrice{"acme": mustUnitPrice(t, "100.00")},
			EmployerSymbols:           []string{"acme"},
			ExcludeDiversifiedSymbols: []string{"vti"},
			LiquidCashOverrideUSD:     mandateUSDPtr(2000000),
		}
		canon, err := orig.Canonical()
		if err != nil {
			t.Fatalf("Canonical failed: %v", err)
		}
		orig.AccountIDs[0] = "mutated"
		orig.RealEstateMarketValues["home"] = USDFromCents(1)
		*orig.NetWorthOverrideUSD = USDFromCents(1)
		orig.SymbolPrices["acme"] = mustUnitPrice(t, "1.00")
		orig.EmployerSymbols[0] = "MUTATED"
		orig.ExcludeDiversifiedSymbols[0] = "MUTATED"
		*orig.LiquidCashOverrideUSD = USDFromCents(1)

		if canon.AccountIDs[0] != "a1" ||
			canon.RealEstateMarketValues["home"].Cents() != 50000000 ||
			canon.NetWorthOverrideUSD.Cents() != 100000000 ||
			canon.SymbolPrices["ACME"] != mustUnitPrice(t, "100.00") ||
			canon.EmployerSymbols[0] != "ACME" ||
			canon.ExcludeDiversifiedSymbols[0] != "VTI" ||
			canon.LiquidCashOverrideUSD.Cents() != 2000000 {
			t.Fatalf("Canonical aliased caller state: %+v", canon)
		}
	})

	t.Run("JSON validation rejects invalid inputs with exact RFC 6901 pointers", func(t *testing.T) {
		cases := []struct {
			name        string
			raw         string
			wantPointer string
		}{
			{
				name:        "missing asOf",
				raw:         `{}`,
				wantPointer: "/asOf",
			},
			{
				name:        "invalid asOf format",
				raw:         `{"asOf":"2026-6-15"}`,
				wantPointer: "/asOf",
			},
			{
				name:        "invalid asOf leap day",
				raw:         `{"asOf":"2026-02-29"}`,
				wantPointer: "/asOf",
			},
			{
				name:        "asOf before 1900",
				raw:         `{"asOf":"1899-12-31"}`,
				wantPointer: "/asOf",
			},
			{
				name:        "asOf after 2199",
				raw:         `{"asOf":"2200-01-01"}`,
				wantPointer: "/asOf",
			},
			{
				name:        "explicit blank month",
				raw:         `{"asOf":"2026-06-15","month":""}`,
				wantPointer: "/month",
			},
			{
				name:        "explicit whitespace month",
				raw:         `{"asOf":"2026-06-15","month":"   "}`,
				wantPointer: "/month",
			},
			{
				name:        "invalid month format",
				raw:         `{"asOf":"2026-06-15","month":"2026-6"}`,
				wantPointer: "/month",
			},
			{
				name:        "month out of calendar range",
				raw:         `{"asOf":"2026-06-15","month":"2026-13"}`,
				wantPointer: "/month",
			},
			{
				name:        "month after asOf month",
				raw:         `{"asOf":"2026-06-15","month":"2026-07"}`,
				wantPointer: "/month",
			},
			{
				name:        "month in next year after asOf",
				raw:         `{"asOf":"2026-12-31","month":"2027-01"}`,
				wantPointer: "/month",
			},
			{
				name:        "unknown JSON field",
				raw:         `{"asOf":"2026-06-15","extraField":true}`,
				wantPointer: "/extraField",
			},
			{
				name:        "duplicate top-level JSON field",
				raw:         `{"asOf":"2026-06-15","asOf":"2026-06-15"}`,
				wantPointer: "/asOf",
			},
			{
				name:        "null optional field",
				raw:         `{"asOf":"2026-06-15","month":null}`,
				wantPointer: "/month",
			},
			{
				name:        "empty accountIds array",
				raw:         `{"asOf":"2026-06-15","accountIds":[]}`,
				wantPointer: "/accountIds",
			},
			{
				name:        "null element in accountIds",
				raw:         `{"asOf":"2026-06-15","accountIds":["acct-1",null]}`,
				wantPointer: "/accountIds/1",
			},
			{
				name:        "blank accountId",
				raw:         `{"asOf":"2026-06-15","accountIds":[""]}`,
				wantPointer: "/accountIds/0",
			},
			{
				name:        "accountId with surrounding whitespace",
				raw:         `{"asOf":"2026-06-15","accountIds":[" acct-1"]}`,
				wantPointer: "/accountIds/0",
			},
			{
				name:        "duplicate accountIds",
				raw:         `{"asOf":"2026-06-15","accountIds":["acct-1","acct-2","acct-1"]}`,
				wantPointer: "/accountIds/2",
			},
			{
				name:        "negative netWorthOverrideUsd",
				raw:         `{"asOf":"2026-06-15","netWorthOverrideUsd":{"currency":"USD","amount":"-0.01"}}`,
				wantPointer: "/netWorthOverrideUsd",
			},
			{
				name:        "negative liquidCashOverrideUsd",
				raw:         `{"asOf":"2026-06-15","liquidCashOverrideUsd":{"currency":"USD","amount":"-10.00"}}`,
				wantPointer: "/liquidCashOverrideUsd",
			},
			{
				name:        "negative realEstateMarketValues entry",
				raw:         `{"asOf":"2026-06-15","realEstateMarketValues":{"primary-home":{"currency":"USD","amount":"-1.00"}}}`,
				wantPointer: "/realEstateMarketValues/primary-home",
			},
			{
				name:        "invalid realEstateMarketValues slug",
				raw:         `{"asOf":"2026-06-15","realEstateMarketValues":{"Primary Home":{"currency":"USD","amount":"500000.00"}}}`,
				wantPointer: "/realEstateMarketValues/Primary Home",
			},
			{
				name:        "duplicate key in realEstateMarketValues",
				raw:         `{"asOf":"2026-06-15","realEstateMarketValues":{"home":{"currency":"USD","amount":"100.00"},"home":{"currency":"USD","amount":"200.00"}}}`,
				wantPointer: "/realEstateMarketValues/home",
			},
			{
				name:        "zero symbolPrices entry",
				raw:         `{"asOf":"2026-06-15","symbolPrices":{"ACME":{"currency":"USD","amount":"0.00"}}}`,
				wantPointer: "/symbolPrices/ACME",
			},
			{
				name:        "negative symbolPrices entry",
				raw:         `{"asOf":"2026-06-15","symbolPrices":{"ACME":{"currency":"USD","amount":"-5.00"}}}`,
				wantPointer: "/symbolPrices/ACME",
			},
			{
				name:        "duplicate normalized symbolPrices key",
				raw:         `{"asOf":"2026-06-15","symbolPrices":{"ACME":{"currency":"USD","amount":"10.00"},"acme":{"currency":"USD","amount":"10.00"}}}`,
				wantPointer: "/symbolPrices/acme",
			},
			{
				name:        "duplicate normalized employerSymbols",
				raw:         `{"asOf":"2026-06-15","employerSymbols":["ACME","acme"]}`,
				wantPointer: "/employerSymbols/1",
			},
			{
				name:        "invalid excludeDiversifiedSymbols entry",
				raw:         `{"asOf":"2026-06-15","excludeDiversifiedSymbols":[""]}`,
				wantPointer: "/excludeDiversifiedSymbols/0",
			},
			{
				name:        "duplicate excludeDiversifiedSymbols",
				raw:         `{"asOf":"2026-06-15","excludeDiversifiedSymbols":["vti","VTI"]}`,
				wantPointer: "/excludeDiversifiedSymbols/1",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var req EvaluateMandateRequest
				err := json.Unmarshal([]byte(tc.raw), &req)
				assertMandateInvalidPointer(t, err, tc.wantPointer)
			})
		}
	})

	t.Run("Go Validate rejects invalid struct fields with exact pointers", func(t *testing.T) {
		assertMandateInvalidPointer(t, (EvaluateMandateRequest{AsOf: "2026-06-15", Month: "2026-07"}).Validate(), "/month")
		assertMandateInvalidPointer(t, (EvaluateMandateRequest{AsOf: "2026-06-15", AccountIDs: []string{}}).Validate(), "/accountIds")
		assertMandateInvalidPointer(t, (EvaluateMandateRequest{AsOf: "2026-06-15", AccountIDs: []string{"a", "a"}}).Validate(), "/accountIds/1")
		assertMandateInvalidPointer(t, (EvaluateMandateRequest{AsOf: "2026-06-15", AccountIDs: []string{"a\nb"}}).Validate(), "/accountIds/0")
		assertMandateInvalidPointer(t, (EvaluateMandateRequest{AsOf: "2026-06-15", NetWorthOverrideUSD: mandateUSDPtr(-1)}).Validate(), "/netWorthOverrideUsd")
		assertMandateInvalidPointer(t, (EvaluateMandateRequest{AsOf: "2026-06-15", LiquidCashOverrideUSD: mandateUSDPtr(-1)}).Validate(), "/liquidCashOverrideUsd")
	})
}

func TestEvaluateMandateAllocationBand(t *testing.T) {
	t.Parallel()

	targets := sampleMandateEvalTargets()
	const materialityCents int64 = 100000 // $1,000.00

	t.Run("Case M-3a: exact band boundary ($65,000.00 warn vs $65,000.01 breach)", func(t *testing.T) {
		// $65,000.00 / $100,000.00 -> D == B (100% of band >= 80%) -> warn, material=true.
		warnOut, err := evaluateMandateAllocationBands(
			targets,
			map[string]int64{
				"us_equity":   6500000,
				"intl_equity": 1750000,
				"bonds":       1750000,
			},
			materialityCents,
		)
		if err != nil {
			t.Fatalf("M-3a warn failed: %v", err)
		}
		if warnOut.Status != MandateStatusWarn {
			t.Fatalf("M-3a ($65,000.00) status = %q, want warn", warnOut.Status)
		}
		if !warnOut.Material {
			t.Fatalf("M-3a ($65,000.00) material = false, want true")
		}
		if warnOut.Worst.AssetClass != "us_equity" ||
			warnOut.Worst.ActualBps != 6500 ||
			warnOut.Worst.DriftBps != 500 ||
			warnOut.Worst.TargetUSD.Cents() != 6000000 ||
			warnOut.Worst.VarianceUSD.Cents() != 500000 {
			t.Fatalf("M-3a ($65,000.00) worst = %+v", warnOut.Worst)
		}
		// Details must be sorted ascending by assetClass.
		if len(warnOut.Details) != 3 ||
			warnOut.Details[0].AssetClass != "bonds" ||
			warnOut.Details[1].AssetClass != "intl_equity" ||
			warnOut.Details[2].AssetClass != "us_equity" {
			t.Fatalf("details not sorted ascending by assetClass: %+v", warnOut.Details)
		}

		// $65,000.01 / $100,000.00 -> rounded actualBps is STILL 6500, but exact
		// big.Int D = 5,000,010,000 > B = 5,000,000,000 -> breach!
		breachOut, err := evaluateMandateAllocationBands(
			targets,
			map[string]int64{
				"us_equity":   6500001,
				"intl_equity": 1749999,
				"bonds":       1750000,
			},
			materialityCents,
		)
		if err != nil {
			t.Fatalf("M-3a breach failed: %v", err)
		}
		if breachOut.Status != MandateStatusBreach {
			t.Fatalf("M-3a ($65,000.01) status = %q, want breach", breachOut.Status)
		}
		if !breachOut.Material {
			t.Fatalf("M-3a ($65,000.01) material = false, want true")
		}
		if breachOut.Worst.AssetClass != "us_equity" ||
			breachOut.Worst.ActualBps != 6500 ||
			breachOut.Worst.DriftBps != 500 ||
			breachOut.Worst.VarianceUSD.Cents() != 500001 {
			t.Fatalf("M-3a ($65,000.01) worst = %+v", breachOut.Worst)
		}

		// Symmetric negative drift boundary: $55,000.00 warn vs $54,999.99 breach.
		negWarn, err := evaluateMandateAllocationBands(
			targets,
			map[string]int64{"us_equity": 5500000, "intl_equity": 2250000, "bonds": 2250000},
			materialityCents,
		)
		if err != nil {
			t.Fatalf("negative warn failed: %v", err)
		}
		if negWarn.Status != MandateStatusWarn || negWarn.Worst.VarianceUSD.Cents() != -500000 || !negWarn.Material {
			t.Fatalf("negative warn mismatch: %+v", negWarn)
		}
		negBreach, err := evaluateMandateAllocationBands(
			targets,
			map[string]int64{"us_equity": 5499999, "intl_equity": 2250001, "bonds": 2250000},
			materialityCents,
		)
		if err != nil {
			t.Fatalf("negative breach failed: %v", err)
		}
		if negBreach.Status != MandateStatusBreach || negBreach.Worst.VarianceUSD.Cents() != -500001 || !negBreach.Material {
			t.Fatalf("negative breach mismatch: %+v", negBreach)
		}
	})

	t.Run("Case M-3b: 80% warning boundary ($63,999.99 pass vs $64,000.00 warn)", func(t *testing.T) {
		// $63,999.99 / $100,000.00 -> rounded actualBps is 6400 (80% of 500 bps),
		// but exact big.Int 5*3,999,990,000 < 4*5,000,000,000 -> pass!
		passOut, err := evaluateMandateAllocationBands(
			targets,
			map[string]int64{
				"us_equity":   6399999,
				"intl_equity": 1800001,
				"bonds":       1800000,
			},
			materialityCents,
		)
		if err != nil {
			t.Fatalf("M-3b pass failed: %v", err)
		}
		if passOut.Status != MandateStatusPass {
			t.Fatalf("M-3b ($63,999.99) status = %q, want pass", passOut.Status)
		}
		if passOut.Material {
			t.Fatalf("M-3b ($63,999.99) material = true, want false")
		}
		if passOut.Worst.AssetClass != "us_equity" || passOut.Worst.ActualBps != 6400 || passOut.Worst.VarianceUSD.Cents() != 399999 {
			t.Fatalf("M-3b ($63,999.99) worst = %+v", passOut.Worst)
		}

		// Exact 80% threshold: $64,000.00 -> 5*4e9 == 4*5e9 -> warn!
		warnOut, err := evaluateMandateAllocationBands(
			targets,
			map[string]int64{
				"us_equity":   6400000,
				"intl_equity": 1800000,
				"bonds":       1800000,
			},
			materialityCents,
		)
		if err != nil {
			t.Fatalf("M-3b exact 80%% warn failed: %v", err)
		}
		if warnOut.Status != MandateStatusWarn || !warnOut.Material || warnOut.Worst.VarianceUSD.Cents() != 400000 {
			t.Fatalf("M-3b exact 80%% mismatch: %+v", warnOut)
		}
	})

	t.Run("Case M-3c: unmandated asset class (other=$200 breach, material=false)", func(t *testing.T) {
		out, err := evaluateMandateAllocationBands(
			targets,
			map[string]int64{
				"us_equity":   6000000,
				"intl_equity": 1990000,
				"bonds":       1990000,
				"other":       20000, // $200.00 < $1,000.00 materiality
			},
			materialityCents,
		)
		if err != nil {
			t.Fatalf("M-3c failed: %v", err)
		}
		if out.Status != MandateStatusBreach {
			t.Fatalf("M-3c status = %q, want breach", out.Status)
		}
		if out.Material {
			t.Fatalf("M-3c material = true, want false ($200 < $1,000)")
		}
		if out.Worst.AssetClass != "other" ||
			out.Worst.TargetBps != 0 ||
			out.Worst.BandBps != 0 ||
			out.Worst.ActualBps != 20 ||
			out.Worst.DriftBps != 20 ||
			out.Worst.ObservedUSD.Cents() != 20000 ||
			out.Worst.TargetUSD.Cents() != 0 ||
			out.Worst.VarianceUSD.Cents() != 20000 ||
			out.Worst.Material {
			t.Fatalf("M-3c worst mismatch: %+v", out.Worst)
		}
		if len(out.Details) != 4 || out.Details[2].AssetClass != "other" {
			t.Fatalf("M-3c details ordering mismatch: %+v", out.Details)
		}
	})

	t.Run("zero bandBps exact match passes and +1 cent breaches", func(t *testing.T) {
		zeroBandTargets := []MandateAllocationTarget{
			{AssetClass: "us_equity", TargetBps: 6000, BandBps: 0},
			{AssetClass: "bonds", TargetBps: 4000, BandBps: 0},
		}
		exact, err := evaluateMandateAllocationBands(
			zeroBandTargets,
			map[string]int64{"us_equity": 6000000, "bonds": 4000000},
			materialityCents,
		)
		if err != nil || exact.Status != MandateStatusPass || exact.Material {
			t.Fatalf("zero band exact match failed: out=%+v err=%v", exact, err)
		}
		offByCent, err := evaluateMandateAllocationBands(
			zeroBandTargets,
			map[string]int64{"us_equity": 6000001, "bonds": 3999999},
			0, // $0.00 materiality makes any breach material
		)
		if err != nil || offByCent.Status != MandateStatusBreach || !offByCent.Material {
			t.Fatalf("zero band +1c failed: out=%+v err=%v", offByCent, err)
		}
	})

	t.Run("worst-class tie-break without offsetting drift cancellation", func(t *testing.T) {
		// Equal and opposite breaches: bonds -$6,000 (-600 bps) vs us_equity +$6,000 (+600 bps).
		// Must NOT cancel to $0.00; tie-breaker selects "bonds" (assetClass asc).
		offsetTargets := []MandateAllocationTarget{
			{AssetClass: "us_equity", TargetBps: 5000, BandBps: 500},
			{AssetClass: "bonds", TargetBps: 5000, BandBps: 500},
		}
		out, err := evaluateMandateAllocationBands(
			offsetTargets,
			map[string]int64{"us_equity": 5600000, "bonds": 4400000},
			materialityCents,
		)
		if err != nil {
			t.Fatalf("offsetting breaches failed: %v", err)
		}
		if out.Status != MandateStatusBreach || !out.Material {
			t.Fatalf("expected material breach, got %+v", out)
		}
		if out.Worst.AssetClass != "bonds" || out.Worst.VarianceUSD.Cents() != -600000 || out.Worst.DriftBps != -600 {
			t.Fatalf("expected deterministic bonds tie-break without cancellation, got %+v", out.Worst)
		}

		// Rule-level Material is true if ANY detail is material, even when the
		// worst-status class (unmandated other=$200 breach) is itself non-material.
		mixed, err := evaluateMandateAllocationBands(
			targets,
			map[string]int64{
				"us_equity":   6450000, // +$4,500 warn, material=true
				"intl_equity": 1765000,
				"bonds":       1765000,
				"other":       20000, // +$200 breach, material=false
			},
			materialityCents,
		)
		if err != nil {
			t.Fatalf("mixed materiality failed: %v", err)
		}
		if mixed.Status != MandateStatusBreach || mixed.Worst.AssetClass != "other" || mixed.Worst.Material {
			t.Fatalf("expected worst=other non-material breach, got %+v", mixed)
		}
		if !mixed.Material {
			t.Fatalf("expected rule-level Material=true because us_equity warn is material")
		}

		// Direct tie-break verification across all 4 keys:
		// severity desc -> abs(varianceCents) desc -> abs(driftBps) desc -> assetClass asc.
		worst, ok := selectWorstMandateAllocation([]MandateAllocationEvaluation{
			{AssetClass: "us_equity", Status: MandateStatusWarn, VarianceUSD: USDFromCents(900000), DriftBps: 900},
			{AssetClass: "reit", Status: MandateStatusBreach, VarianceUSD: USDFromCents(-100000), DriftBps: -100},
			{AssetClass: "cash", Status: MandateStatusBreach, VarianceUSD: USDFromCents(200000), DriftBps: 150},
			{AssetClass: "intl_equity", Status: MandateStatusBreach, VarianceUSD: USDFromCents(-200000), DriftBps: -250},
			{AssetClass: "bonds", Status: MandateStatusBreach, VarianceUSD: USDFromCents(200000), DriftBps: 250},
		})
		if !ok || worst.AssetClass != "bonds" {
			t.Fatalf("expected bonds via 4-key tie-break, got %+v (ok=%v)", worst, ok)
		}
	})

	t.Run("non-round denominator and large portfolio avoid overflow and float drift", func(t *testing.T) {
		// Prime-ish cents total: $333.33 (33333 cents), 50/50 split.
		splitTargets := []MandateAllocationTarget{
			{AssetClass: "us_equity", TargetBps: 5000, BandBps: 500},
			{AssetClass: "bonds", TargetBps: 5000, BandBps: 500},
		}
		out, err := evaluateMandateAllocationBands(
			splitTargets,
			map[string]int64{"us_equity": 16667, "bonds": 16666},
			100,
		)
		if err != nil {
			t.Fatalf("prime denominator failed: %v", err)
		}
		if out.Status != MandateStatusPass || out.Details[1].TargetUSD.Cents() != 16667 || out.Details[1].ActualBps != 5000 {
			t.Fatalf("unexpected prime denominator outcome: %+v", out)
		}

		// Huge $10B portfolio ($1,000,000,000,000 cents = 1e12 cents) where int64
		// observed*10000*5 would approach overflow without math/big.
		const tenBillionCents int64 = 1_000_000_000_000
		huge, err := evaluateMandateAllocationBands(
			splitTargets,
			map[string]int64{
				"us_equity": 550_000_000_001, // 55% + $0.01 -> breach!
				"bonds":     449_999_999_999,
			},
			100000,
		)
		if err != nil {
			t.Fatalf("huge portfolio failed: %v", err)
		}
		if huge.Status != MandateStatusBreach || huge.Worst.AssetClass != "bonds" || huge.Worst.VarianceUSD.Cents() != -50_000_000_001 {
			t.Fatalf("huge portfolio mismatch (total=%d): %+v", tenBillionCents, huge)
		}
	})

	t.Run("invalid inputs and overflow guards", func(t *testing.T) {
		if _, err := evaluateMandateAllocationBands(targets, map[string]int64{"us_equity": 100}, -1); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for negative materiality, got %v", err)
		}
		if _, err := evaluateMandateAllocationBands(targets, map[string]int64{}, 0); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for zero portfolio, got %v", err)
		}
		if _, err := evaluateMandateAllocationBands(targets, map[string]int64{"us_equity": -1}, 0); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for negative observed cents, got %v", err)
		}
		if _, err := evaluateMandateAllocationBands(targets, map[string]int64{"crypto": 100}, 0); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for invalid asset class, got %v", err)
		}
		if _, err := evaluateMandateAllocationBands(targets, map[string]int64{"us_equity": math.MaxInt64, "bonds": 1}, 0); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for cent sum overflow, got %v", err)
		}
		if !isMaterialMandateVariance(math.MinInt64, 1) {
			t.Fatalf("expected MinInt64 variance to be safely classified as material")
		}
		if isMaterialMandateVariance(100, -1) {
			t.Fatalf("expected negative materiality threshold to return false")
		}
	})
}

func TestEvaluateMandateSummary(t *testing.T) {
	t.Parallel()

	t.Run("all pass and not_applicable precedence", func(t *testing.T) {
		rules := makeFiveRules(
			[5]string{MandateStatusPass, MandateStatusNotApplicable, MandateStatusPass, MandateStatusNotApplicable, MandateStatusPass},
			[5]bool{false, false, false, false, false},
		)
		summary, overall, complete, err := summarizeMandateRules(rules)
		if err != nil {
			t.Fatalf("summarizeMandateRules failed: %v", err)
		}
		if overall != MandateStatusPass || !complete {
			t.Fatalf("got overall=%q complete=%v, want pass/true", overall, complete)
		}
		want := MandateComplianceSummary{
			TotalRules:         5,
			PassCount:          3,
			NotApplicableCount: 2,
		}
		if summary != want {
			t.Fatalf("summary = %+v, want %+v", summary, want)
		}

		// All 5 not_applicable still yields OverallStatus=pass and Complete=true.
		allNA := makeFiveRules(
			[5]string{MandateStatusNotApplicable, MandateStatusNotApplicable, MandateStatusNotApplicable, MandateStatusNotApplicable, MandateStatusNotApplicable},
			[5]bool{},
		)
		naSummary, naOverall, naComplete, err := summarizeMandateRules(allNA)
		if err != nil || naOverall != MandateStatusPass || !naComplete || naSummary.NotApplicableCount != 5 || naSummary.TotalRules != 5 {
			t.Fatalf("all not_applicable mismatch: summary=%+v overall=%q complete=%v err=%v", naSummary, naOverall, naComplete, err)
		}
	})

	t.Run("precedence breach > warn > incomplete > pass and Complete == (IncompleteCount == 0)", func(t *testing.T) {
		// Incomplete without warn or breach -> incomplete, complete=false.
		incRules := makeFiveRules(
			[5]string{MandateStatusPass, MandateStatusPass, MandateStatusIncomplete, MandateStatusPass, MandateStatusNotApplicable},
			[5]bool{},
		)
		s1, o1, c1, err := summarizeMandateRules(incRules)
		if err != nil {
			t.Fatalf("incomplete failed: %v", err)
		}
		if o1 != MandateStatusIncomplete || c1 || s1.IncompleteCount != 1 || s1.TotalRules != 5 {
			t.Fatalf("incomplete mismatch: summary=%+v overall=%q complete=%v", s1, o1, c1)
		}

		// Warn + incomplete -> warn wins over incomplete, complete=false.
		warnRules := makeFiveRules(
			[5]string{MandateStatusWarn, MandateStatusWarn, MandateStatusIncomplete, MandateStatusPass, MandateStatusNotApplicable},
			[5]bool{true, false, false, false, false},
		)
		s2, o2, c2, err := summarizeMandateRules(warnRules)
		if err != nil {
			t.Fatalf("warn+incomplete failed: %v", err)
		}
		if o2 != MandateStatusWarn || c2 || s2.WarnCount != 2 || s2.MaterialWarnCount != 1 || s2.IncompleteCount != 1 {
			t.Fatalf("warn+incomplete mismatch: summary=%+v overall=%q complete=%v", s2, o2, c2)
		}

		// Breach + warn + incomplete -> breach wins over warn and incomplete, complete=false.
		breachRules := makeFiveRules(
			[5]string{MandateStatusBreach, MandateStatusBreach, MandateStatusWarn, MandateStatusIncomplete, MandateStatusPass},
			[5]bool{true, false, true, false, false},
		)
		s3, o3, c3, err := summarizeMandateRules(breachRules)
		if err != nil {
			t.Fatalf("breach+warn+incomplete failed: %v", err)
		}
		want3 := MandateComplianceSummary{
			TotalRules:          5,
			PassCount:           1,
			WarnCount:           1,
			BreachCount:         2,
			IncompleteCount:     1,
			NotApplicableCount:  0,
			MaterialBreachCount: 1,
			MaterialWarnCount:   1,
		}
		if o3 != MandateStatusBreach || c3 || s3 != want3 {
			t.Fatalf("breach+warn+incomplete mismatch: summary=%+v (want %+v) overall=%q complete=%v", s3, want3, o3, c3)
		}

		// Breach with zero incomplete -> breach, complete=true.
		breachComplete := makeFiveRules(
			[5]string{MandateStatusBreach, MandateStatusPass, MandateStatusPass, MandateStatusPass, MandateStatusPass},
			[5]bool{false, false, false, false, false},
		)
		s4, o4, c4, err := summarizeMandateRules(breachComplete)
		if err != nil {
			t.Fatalf("breach complete failed: %v", err)
		}
		if o4 != MandateStatusBreach || !c4 || s4.BreachCount != 1 || s4.MaterialBreachCount != 0 {
			t.Fatalf("breach complete mismatch: summary=%+v overall=%q complete=%v", s4, o4, c4)
		}
	})

	t.Run("enforces fixed 5-rule count, canonical order, and valid status", func(t *testing.T) {
		// Too few rules.
		if _, _, _, err := summarizeMandateRules(makeFiveRules([5]string{MandateStatusPass, MandateStatusPass, MandateStatusPass, MandateStatusPass, MandateStatusPass}, [5]bool{})[:4]); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for 4 rules, got %v", err)
		}

		// Out-of-order rules.
		swapped := makeFiveRules([5]string{MandateStatusPass, MandateStatusPass, MandateStatusPass, MandateStatusPass, MandateStatusPass}, [5]bool{})
		swapped[0], swapped[1] = swapped[1], swapped[0]
		_, _, _, err := summarizeMandateRules(swapped)
		assertMandateInvalidPointer(t, err, "/rules/0")

		// Invalid status.
		badStatus := makeFiveRules([5]string{MandateStatusPass, MandateStatusPass, "bogus", MandateStatusPass, MandateStatusPass}, [5]bool{})
		_, _, _, err = summarizeMandateRules(badStatus)
		assertMandateInvalidPointer(t, err, "/rules/2")
	})
}
