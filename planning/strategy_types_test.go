package planning

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const testStrategyDigest64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func sampleValidCandidateAction(id string) CandidateFinancialAction {
	return CandidateFinancialAction{
		ID:               id,
		Kind:             "hsa_contribution",
		SourceOp:         "compare-hsa-strategy",
		SourceItemID:     "hsa_strategy:invest_and_defer",
		Title:            "Contribute to Pat family HSA",
		Summary:          "Fund 2026 family HSA headroom from liquid household cash.",
		AffectedAccounts: []string{"hsa-pat", "household-cash"},
		AffectedEntities: []string{"pat"},
		ResourceEffects: []ActionResourceEffect{
			{
				ResourceRef:   StrategyResourceHouseholdCash,
				Amount:        USDFromCents(325000),
				Timing:        StrategyTimingUpfront,
				Direction:     StrategyDirectionDebit,
				EffectiveDate: "2026-06-15",
			},
		},
		BucketEffects: []ActionBucketEffect{
			{
				BucketRef:       "hsa:2026:pat",
				TaxYear:         2026,
				Amount:          USDFromCents(325000),
				EffectiveDate:   "2026-06-15",
				StatutoryRuleID: StatutoryRuleHSAContributionLimit,
				SubjectEntityID: "pat",
			},
		},
		TaxEffects: &ActionTaxEffects{
			TaxYear:                2026,
			OrdinaryIncomeDelta:    KnownBalance(USDFromCents(-325000)),
			LTCGDelta:              KnownBalance(USDFromCents(0)),
			TaxPaidFromResourceRef: StrategyResourceHouseholdCash,
		},
		PortfolioEffects: []ActionPortfolioDelta{
			{
				AccountID:   "hsa-pat",
				AssetClass:  "us_equity",
				Symbol:      "vti",
				AmountDelta: USDFromCents(325000),
			},
		},
		CashFlowImpact: ActionCashFlowImpact{
			MonthlyDelta: KnownBalance(USDFromCents(0)),
			OneTimeDelta: Balance{},
		},
		Horizon: ActionHorizon{
			StartDate:     "2026-06-15",
			EndDate:       "2026-12-31",
			HorizonMonths: 7,
		},
		ExpectedNetWorthDelta: KnownBalance(USDFromCents(71500)),
		GoalIDs:               []string{"goal-retire", "goal-health"},
		EvidenceRefs:          []string{"ev-hsa-2026"},
		DependsOn:             []string{},
		IncompatibleWith:      []string{},
		Authorization: ActionAuthorizationSpec{
			Requirement:               StrategyAuthExplicitHumanApproval,
			RequiredApproverEntityIDs: []string{"sam", "pat"},
		},
		Provenance: ActionEngineProvenance{
			HouseholdStateDigest: testStrategyDigest64,
			AsOf:                 "2026-06-15",
			AssumptionsDigest:    "sha256:" + testStrategyDigest64,
			Caveats:              []string{"excludes_state_tax", "hsa_hdhp_required"},
		},
	}
}

func assertStrategyInvalidPointer(t *testing.T, err error, wantPtr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error at %q, got nil", wantPtr)
	}
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	gotPtr, ok := contractjson.Pointer(err)
	if !ok {
		t.Fatalf("expected RFC 6901 pointer %q, got no pointer on error: %v", wantPtr, err)
	}
	if gotPtr != wantPtr {
		t.Fatalf("error pointer = %q, want %q (err: %v)", gotPtr, wantPtr, err)
	}
}

func TestCandidateFinancialAction(t *testing.T) {
	t.Run("no_standing_authorization_eligible_or_recommended_wire_fields", func(t *testing.T) {
		// INV-0009-06: CandidateFinancialAction/v1 and ActionAuthorizationSpec MUST
		// omit any standingAuthorizationEligible field (owned by A3 #930/#1175).
		for _, typ := range []reflect.Type{
			reflect.TypeOf(CandidateFinancialAction{}),
			reflect.TypeOf(ActionAuthorizationSpec{}),
		} {
			for i := 0; i < typ.NumField(); i++ {
				f := typ.Field(i)
				if strings.Contains(strings.ToLower(f.Name), "standingauthorization") ||
					strings.Contains(strings.ToLower(f.Tag.Get("json")), "standingauthorization") {
					t.Fatalf("forbidden standingAuthorization wire field %s.%s (tag %q)", typ.Name(), f.Name, f.Tag.Get("json"))
				}
			}
		}
		// ADR-0009: StrategyEvaluation must never label rank #1 as "recommended".
		evalType := reflect.TypeOf(StrategyEvaluation{})
		for i := 0; i < evalType.NumField(); i++ {
			f := evalType.Field(i)
			if strings.EqualFold(f.Name, "Recommended") || strings.HasPrefix(strings.ToLower(f.Tag.Get("json")), "recommended") {
				t.Fatalf("forbidden recommended wire field %s.%s (tag %q)", evalType.Name(), f.Name, f.Tag.Get("json"))
			}
		}

		// Reject wire JSON attempting to pass standingAuthorizationEligible (false or true).
		for _, val := range []string{"false", "true"} {
			raw := `{
				"id": "act-1",
				"sourceOp": "caller_supplied",
				"title": "Action",
				"summary": "Summary",
				"horizon": {"startDate": "2026-06-15", "horizonMonths": 12},
				"authorization": {
					"requirement": "explicit_human_approval",
					"standingAuthorizationEligible": ` + val + `
				},
				"provenance": {
					"householdStateDigest": "` + testStrategyDigest64 + `",
					"asOf": "2026-06-15",
					"caveats": []
				}
			}`
			var act CandidateFinancialAction
			err := json.Unmarshal([]byte(raw), &act)
			assertStrategyInvalidPointer(t, err, "/authorization/standingAuthorizationEligible")
		}
	})

	t.Run("canonical_round_trip_sorting_and_descriptive_kind", func(t *testing.T) {
		src := sampleValidCandidateAction("act-hsa-pat")
		// Duplicate unsorted entries to verify deterministic sorting & deduplication.
		src.AffectedAccounts = []string{"hsa-pat", "household-cash", "hsa-pat"}
		src.GoalIDs = []string{"goal-z", "goal-a", "goal-z"}
		src.Kind = "advisor_custom_allocation.v2"

		raw, err := json.Marshal(src)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if strings.Contains(string(raw), "standingAuthorizationEligible") {
			t.Fatalf("marshaled JSON unexpectedly contains standingAuthorizationEligible: %s", raw)
		}

		var decoded CandidateFinancialAction
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("unmarshal valid action: %v", err)
		}
		if decoded.Kind != "advisor_custom_allocation.v2" {
			t.Fatalf("kind = %q, want custom slug preserved", decoded.Kind)
		}
		if want := []string{"household-cash", "hsa-pat"}; !reflect.DeepEqual(decoded.AffectedAccounts, want) {
			t.Fatalf("affectedAccounts = %v, want %v", decoded.AffectedAccounts, want)
		}
		if want := []string{"goal-a", "goal-z"}; !reflect.DeepEqual(decoded.GoalIDs, want) {
			t.Fatalf("goalIds = %v, want %v", decoded.GoalIDs, want)
		}
		if want := []string{"pat", "sam"}; !reflect.DeepEqual(decoded.Authorization.RequiredApproverEntityIDs, want) {
			t.Fatalf("requiredApproverEntityIds = %v, want %v", decoded.Authorization.RequiredApproverEntityIDs, want)
		}
		if len(decoded.PortfolioEffects) != 1 || decoded.PortfolioEffects[0].Symbol != "VTI" {
			t.Fatalf("expected normalized uppercase symbol VTI, got %+v", decoded.PortfolioEffects)
		}

		// Omitting descriptive kind altogether is valid (INV-0009-01).
		src.Kind = ""
		canon, err := src.Canonical()
		if err != nil {
			t.Fatalf("empty kind should be valid: %v", err)
		}
		if canon.Kind != "" {
			t.Fatalf("expected empty kind, got %q", canon.Kind)
		}
	})

	t.Run("strict_json_decoding_and_rfc6901_pointers", func(t *testing.T) {
		validBase := func(overrides string) string {
			return `{
				"id": "act-1",
				"sourceOp": "caller_supplied",
				"title": "Action title",
				"summary": "Action summary",
				"horizon": {"startDate": "2026-06-15", "horizonMonths": 12},
				"authorization": {"requirement": "explicit_human_approval"},
				"provenance": {"householdStateDigest": "` + testStrategyDigest64 + `", "asOf": "2026-06-15", "caveats": []}` + overrides + `
			}`
		}

		cases := []struct {
			name    string
			raw     string
			wantPtr string
		}{
			{
				name:    "unknown_top_level_field",
				raw:     validBase(`, "unexpectedField": true`),
				wantPtr: "/unexpectedField",
			},
			{
				name:    "duplicate_key",
				raw:     validBase(`, "title": "Duplicate"`),
				wantPtr: "/title",
			},
			{
				name:    "null_in_non_nullable_field",
				raw:     validBase(`, "taxEffects": null`),
				wantPtr: "/taxEffects",
			},
			{
				name:    "null_in_string_slice",
				raw:     validBase(`, "goalIds": ["goal-1", null]`),
				wantPtr: "/goalIds/1",
			},
			{
				name:    "null_in_struct_slice",
				raw:     validBase(`, "resourceEffects": [null]`),
				wantPtr: "/resourceEffects/0",
			},
			{
				name:    "control_char_in_title",
				raw:     `{"id":"act-1","sourceOp":"caller_supplied","title":"Bad\u0007Title","summary":"Ok","horizon":{"startDate":"2026-06-15","horizonMonths":12},"authorization":{"requirement":"explicit_human_approval"},"provenance":{"householdStateDigest":"` + testStrategyDigest64 + `","asOf":"2026-06-15","caveats":[]}}`,
				wantPtr: "/title",
			},
			{
				name:    "secret_material_in_summary",
				raw:     `{"id":"act-1","sourceOp":"caller_supplied","title":"Ok","summary":"-----BEGIN PRIVATE KEY----- MIIEvQIBADAN","horizon":{"startDate":"2026-06-15","horizonMonths":12},"authorization":{"requirement":"explicit_human_approval"},"provenance":{"householdStateDigest":"` + testStrategyDigest64 + `","asOf":"2026-06-15","caveats":[]}}`,
				wantPtr: "/summary",
			},
			{
				name:    "zero_resource_effect_amount",
				raw:     validBase(`, "resourceEffects": [{"resourceRef": "household-cash", "amount": {"currency": "USD", "amount": "0.00"}, "timing": "upfront", "direction": "debit"}]`),
				wantPtr: "/resourceEffects/0/amount",
			},
			{
				name:    "negative_resource_effect_amount",
				raw:     validBase(`, "resourceEffects": [{"resourceRef": "household-cash", "amount": {"currency": "USD", "amount": "-1.00"}, "timing": "upfront", "direction": "debit"}]`),
				wantPtr: "/resourceEffects/0/amount",
			},
			{
				name:    "zero_bucket_effect_amount",
				raw:     validBase(`, "bucketEffects": [{"bucketRef": "hsa:2026:pat", "taxYear": 2026, "amount": {"currency": "USD", "amount": "0.00"}}]`),
				wantPtr: "/bucketEffects/0/amount",
			},
			{
				name:    "unsupported_statutory_rule_id",
				raw:     validBase(`, "bucketEffects": [{"bucketRef": "b1", "taxYear": 2026, "amount": {"currency": "USD", "amount": "100.00"}, "statutoryRuleId": "bogus_rule"}]`),
				wantPtr: "/bucketEffects/0/statutoryRuleId",
			},
			{
				name:    "zero_portfolio_delta",
				raw:     validBase(`, "portfolioEffects": [{"accountId": "brok-1", "assetClass": "us_equity", "amountDelta": {"currency": "USD", "amount": "0.00"}}]`),
				wantPtr: "/portfolioEffects/0/amountDelta",
			},
			{
				name:    "invalid_asset_class",
				raw:     validBase(`, "portfolioEffects": [{"accountId": "brok-1", "assetClass": "crypto", "amountDelta": {"currency": "USD", "amount": "500.00"}}]`),
				wantPtr: "/portfolioEffects/0/assetClass",
			},
			{
				name:    "invalid_action_id",
				raw:     `{"id":"-bad-id","sourceOp":"caller_supplied","title":"Ok","summary":"Ok","horizon":{"startDate":"2026-06-15","horizonMonths":12},"authorization":{"requirement":"explicit_human_approval"},"provenance":{"householdStateDigest":"` + testStrategyDigest64 + `","asOf":"2026-06-15","caveats":[]}}`,
				wantPtr: "/id",
			},
			{
				name:    "malformed_horizon_start_date",
				raw:     `{"id":"act-1","sourceOp":"caller_supplied","title":"Ok","summary":"Ok","horizon":{"startDate":"2026-02-30","horizonMonths":12},"authorization":{"requirement":"explicit_human_approval"},"provenance":{"householdStateDigest":"` + testStrategyDigest64 + `","asOf":"2026-06-15","caveats":[]}}`,
				wantPtr: "/horizon/startDate",
			},
			{
				name:    "horizon_end_before_start",
				raw:     `{"id":"act-1","sourceOp":"caller_supplied","title":"Ok","summary":"Ok","horizon":{"startDate":"2026-06-15","endDate":"2026-06-14","horizonMonths":12},"authorization":{"requirement":"explicit_human_approval"},"provenance":{"householdStateDigest":"` + testStrategyDigest64 + `","asOf":"2026-06-15","caveats":[]}}`,
				wantPtr: "/horizon/endDate",
			},
			{
				name:    "invalid_provenance_digest",
				raw:     `{"id":"act-1","sourceOp":"caller_supplied","title":"Ok","summary":"Ok","horizon":{"startDate":"2026-06-15","horizonMonths":12},"authorization":{"requirement":"explicit_human_approval"},"provenance":{"householdStateDigest":"not-a-64-hex-digest","asOf":"2026-06-15","caveats":[]}}`,
				wantPtr: "/provenance/householdStateDigest",
			},
			{
				name:    "invalid_eligibility_flag",
				raw:     validBase(`, "taxEffects": {"taxYear": 2026, "eligibilityFlags": ["unknown_flag"]}`),
				wantPtr: "/taxEffects/eligibilityFlags/0",
			},
			{
				name:    "self_dependency",
				raw:     validBase(`, "dependsOn": ["act-1"]`),
				wantPtr: "/dependsOn/0",
			},
			{
				name:    "self_incompatibility",
				raw:     validBase(`, "incompatibleWith": ["act-1"]`),
				wantPtr: "/incompatibleWith/0",
			},
			{
				name:    "depends_and_incompatible_same_target",
				raw:     validBase(`, "dependsOn": ["act-2"], "incompatibleWith": ["act-2"]`),
				wantPtr: "/incompatibleWith/0",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var act CandidateFinancialAction
				err := json.Unmarshal([]byte(tc.raw), &act)
				assertStrategyInvalidPointer(t, err, tc.wantPtr)
				if tc.name == "secret_material_in_summary" && strings.Contains(err.Error(), "MIIEvQIBADAN") {
					t.Fatalf("secret rejection echoed raw secret material: %v", err)
				}
			})
		}

		// Negative portfolio sell delta is valid.
		var sellAct CandidateFinancialAction
		sellRaw := validBase(`, "portfolioEffects": [{"accountId": "brok-1", "assetClass": "us_equity", "symbol": "ACME", "amountDelta": {"currency": "USD", "amount": "-2500.00"}}]`)
		if err := json.Unmarshal([]byte(sellRaw), &sellAct); err != nil {
			t.Fatalf("negative portfolio sell delta should be accepted: %v", err)
		}
		if sellAct.PortfolioEffects[0].AmountDelta.Cents() != -250000 {
			t.Fatalf("got %d cents, want -250000", sellAct.PortfolioEffects[0].AmountDelta.Cents())
		}
	})

	t.Run("catalog_cycles_and_symmetric_conflicts", func(t *testing.T) {
		a := sampleValidCandidateAction("act-a")
		b := sampleValidCandidateAction("act-b")
		c := sampleValidCandidateAction("act-c")

		// 3-node cycle A -> B -> C -> A must fail closed with RFC 6901 pointer.
		a.DependsOn = []string{"act-b"}
		b.DependsOn = []string{"act-c"}
		c.DependsOn = []string{"act-a"}
		if _, err := ValidateCandidateActionCatalog([]CandidateFinancialAction{a, b, c}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected dependency cycle error, got %v", err)
		} else if ptr, ok := contractjson.Pointer(err); !ok || !strings.HasSuffix(ptr, "/dependsOn") {
			t.Fatalf("expected pointer ending in /dependsOn, got %q (ok=%v, err=%v)", ptr, ok, err)
		}

		// Symmetric incompatibility: if A lists B, canonical catalog symmetrizes B -> A.
		x := sampleValidCandidateAction("act-refi-30yr")
		y := sampleValidCandidateAction("act-refi-15yr")
		x.IncompatibleWith = []string{"act-refi-15yr"}
		y.IncompatibleWith = []string{}
		if !AreActionsIncompatible(x, y) || !AreActionsIncompatible(y, x) {
			t.Fatal("expected AreActionsIncompatible to be symmetric")
		}
		canon, err := ValidateCandidateActionCatalog([]CandidateFinancialAction{x, y})
		if err != nil {
			t.Fatalf("unexpected error on valid symmetric conflict catalog: %v", err)
		}
		if canon[0].ID != "act-refi-15yr" || canon[1].ID != "act-refi-30yr" {
			t.Fatalf("expected catalog sorted by ID ascending, got %q, %q", canon[0].ID, canon[1].ID)
		}
		if !reflect.DeepEqual(canon[0].IncompatibleWith, []string{"act-refi-30yr"}) {
			t.Fatalf("expected symmetrized incompatibleWith on %q, got %v", canon[0].ID, canon[0].IncompatibleWith)
		}

		// Symmetric conflict + dependency contradiction: A depends on B while B excludes A.
		depA := sampleValidCandidateAction("act-convert")
		depB := sampleValidCandidateAction("act-nondeductible")
		depA.DependsOn = []string{"act-nondeductible"}
		depB.IncompatibleWith = []string{"act-convert"}
		if _, err := ValidateCandidateActionCatalog([]CandidateFinancialAction{depA, depB}); err == nil {
			t.Fatal("expected contradiction error when A dependsOn B and B incompatibleWith A")
		} else {
			assertStrategyInvalidPointer(t, err, "/0/dependsOn")
		}

		// Duplicate action ID rejected with pointer.
		dup1 := sampleValidCandidateAction("act-dup")
		dup2 := sampleValidCandidateAction("act-dup")
		_, err = ValidateCandidateActionCatalog([]CandidateFinancialAction{dup1, dup2})
		assertStrategyInvalidPointer(t, err, "/1/id")
	})

	t.Run("shared_limits_ytd_and_evaluate_request_contracts", func(t *testing.T) {
		// StrategyYTDBucketInput preserves known $0.00 vs omitted nil employerYtd.
		var ytdNil StrategyYTDBucketInput
		if err := json.Unmarshal([]byte(`{
			"bucketRef": "hsa:2026:pat",
			"taxYear": 2026,
			"statutoryRuleId": "hsa_contribution_limit",
			"subjectEntityId": "pat",
			"employeeYtd": {"currency": "USD", "amount": "3000.00"}
		}`), &ytdNil); err != nil {
			t.Fatalf("unmarshal ytdNil: %v", err)
		}
		if ytdNil.EmployerYTD != nil {
			t.Fatalf("expected nil EmployerYTD when omitted, got %v", *ytdNil.EmployerYTD)
		}

		var ytdZero StrategyYTDBucketInput
		if err := json.Unmarshal([]byte(`{
			"bucketRef": "hsa:2026:pat",
			"taxYear": 2026,
			"employeeYtd": {"currency": "USD", "amount": "3000.00"},
			"employerYtd": {"currency": "USD", "amount": "0.00"}
		}`), &ytdZero); err != nil {
			t.Fatalf("unmarshal ytdZero: %v", err)
		}
		if ytdZero.EmployerYTD == nil || ytdZero.EmployerYTD.Cents() != 0 {
			t.Fatalf("expected known $0.00 EmployerYTD, got %v", ytdZero.EmployerYTD)
		}

		// Explicit null employerYtd must be rejected.
		var ytdNull StrategyYTDBucketInput
		err := json.Unmarshal([]byte(`{
			"bucketRef": "hsa:2026:pat",
			"taxYear": 2026,
			"employeeYtd": {"currency": "USD", "amount": "3000.00"},
			"employerYtd": null
		}`), &ytdNull)
		assertStrategyInvalidPointer(t, err, "/employerYtd")

		// StrategyResourceLimit and StrategyBucketLimit date window validation.
		var badResLim StrategyResourceLimit
		err = json.Unmarshal([]byte(`{
			"resourceRef": "account:ira-42",
			"maxDebit": {"currency": "USD", "amount": "5000.00"},
			"timing": "upfront",
			"startDate": "2026-09-30",
			"endDate": "2026-07-01"
		}`), &badResLim)
		assertStrategyInvalidPointer(t, err, "/endDate")

		var badBucketLim StrategyBucketLimit
		err = json.Unmarshal([]byte(`{
			"bucketRef": "q3-cap",
			"taxYear": 2026,
			"maxTotal": {"currency": "USD", "amount": "2999.99"},
			"ytdUsed": {"currency": "USD", "amount": "-0.01"}
		}`), &badBucketLim)
		assertStrategyInvalidPointer(t, err, "/ytdUsed")

		// CompositeStrategy rejects priorityOrder ID not in actionIds and duplicate actionIds.
		var badStrat CompositeStrategy
		err = json.Unmarshal([]byte(`{
			"id": "s1",
			"name": "Strategy 1",
			"actionIds": ["act-1"],
			"priorityOrder": ["act-missing"]
		}`), &badStrat)
		assertStrategyInvalidPointer(t, err, "/priorityOrder/0")

		err = json.Unmarshal([]byte(`{
			"id": "s1",
			"name": "Strategy 1",
			"actionIds": ["act-1", "act-1"]
		}`), &badStrat)
		assertStrategyInvalidPointer(t, err, "/actionIds/1")

		// EvaluateCompositeStrategiesRequest defaults allocationBandBreachSeverity to blocking_on_worsen
		// and validates action catalog references.
		act := sampleValidCandidateAction("act-1")
		req := EvaluateCompositeStrategiesRequest{
			AsOf: "2026-06-15",
			Actions: []CandidateFinancialAction{
				act,
			},
			Strategies: []CompositeStrategy{
				{ID: "s1", Name: "Primary", ActionIDs: []string{"act-1"}},
				{ID: "s0", Name: "Baseline", ActionIDs: []string{}},
			},
		}
		canonReq, err := req.Canonical()
		if err != nil {
			t.Fatalf("canonical evaluate request: %v", err)
		}
		if canonReq.AllocationBandBreachSeverity != StrategyAllocationBreachBlockingOnWorsen {
			t.Fatalf("default severity = %q, want %q", canonReq.AllocationBandBreachSeverity, StrategyAllocationBreachBlockingOnWorsen)
		}

		// Unknown strategy actionId fails closed when includeBaselineOpportunityActions is false.
		req.Strategies[0].ActionIDs = []string{"act-unknown"}
		_, err = req.Canonical()
		assertStrategyInvalidPointer(t, err, "/strategies/0/actionIds/0")

		// Unknown filing status fails closed.
		req.Strategies[0].ActionIDs = []string{"act-1"}
		req.FilingStatus = "invalid_status"
		_, err = req.Canonical()
		assertStrategyInvalidPointer(t, err, "/filingStatus")
	})
}
