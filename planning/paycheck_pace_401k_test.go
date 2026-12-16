package planning

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

func mustPaycheckLimits2026(t *testing.T) specialist.PaycheckLimits2026 {
	t.Helper()
	limits, err := specialist.ResolvePaycheckLimits2026()
	if err != nil {
		t.Fatalf("ResolvePaycheckLimits2026: %v", err)
	}
	return limits
}

func assertPaycheckInvalidPointer(t *testing.T, err error, wantPtr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected invalid_input error at %q, got nil", wantPtr)
	}
	if !errors.Is(err, contractjson.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput at %q, got %T: %v", wantPtr, err, err)
	}
	gotPtr, ok := contractjson.Pointer(err)
	if !ok || gotPtr != wantPtr {
		t.Fatalf("error pointer = %q (ok=%v), want %q (err=%v)", gotPtr, ok, wantPtr, err)
	}
}

func baseSinglePaycheckRequest() PaycheckPaceRequest {
	return PaycheckPaceRequest{
		TaxYear:      2026,
		FilingStatus: "single",
		Earners: []PaycheckEarnerInput{
			{
				ID:                                   "primary",
				Age:                                  38,
				RemainingPayPeriods:                  10,
				GrossPerPaycheck:                     USDFromCents(500000),
				YTDGross:                             USDFromCents(7500000),
				YTDFederalWithholding:                USDFromCents(600000),
				CurrentFederalWithholdingPerPaycheck: USDFromCents(40000),
			},
		},
	}
}

func hasPaycheckWarningCode(warnings []PaycheckWarning, code string) bool {
	for _, w := range warnings {
		if w.Code == code {
			return true
		}
	}
	return false
}

func TestPaycheckPaceValidationStrictJSONAndPointers(t *testing.T) {
	limits := mustPaycheckLimits2026(t)

	// 1. Valid minimal JSON defaults taxYear to 2026 and passes validation.
	validRaw := []byte(`{
		"filingStatus": "single",
		"earners": [{
			"id": "primary",
			"age": 38,
			"remainingPayPeriods": 10,
			"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
			"ytdGross": {"currency": "USD", "amount": "75000.00"},
			"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
			"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"}
		}]
	}`)
	var decoded PaycheckPaceRequest
	if err := json.Unmarshal(validRaw, &decoded); err != nil {
		t.Fatalf("valid minimal JSON unmarshal: %v", err)
	}
	if decoded.TaxYear != 2026 {
		t.Fatalf("default taxYear = %d, want 2026", decoded.TaxYear)
	}
	if yr, err := validatePaycheckPaceRequest(decoded, limits); err != nil || yr != 2026 {
		t.Fatalf("validatePaycheckPaceRequest(valid) = (%d, %v), want (2026, nil)", yr, err)
	}

	// Valid single-earner MFJ with spouseAge and valid two-earner MFJ with primarySpouseHsaFamilyShare.
	mfjSingle := baseSinglePaycheckRequest()
	mfjSingle.FilingStatus = "married_joint"
	spouse65 := 65
	mfjSingle.SpouseAge = &spouse65
	if _, err := validatePaycheckPaceRequest(mfjSingle, limits); err != nil {
		t.Fatalf("validatePaycheckPaceRequest(single-earner MFJ + spouseAge): %v", err)
	}

	mfjTwo := baseSinglePaycheckRequest()
	mfjTwo.FilingStatus = "married_joint"
	mfjTwo.Earners[0].HSA = &PaycheckHSAInput{Coverage: PaycheckHSACoverageFamily, EligibleMonths: 12}
	e2 := mfjTwo.Earners[0]
	e2.ID = "spouse"
	e2.HSA = &PaycheckHSAInput{Coverage: PaycheckHSACoverageSelfOnly, EligibleMonths: 12}
	mfjTwo.Earners = append(mfjTwo.Earners, e2)
	maxShare := USDFromCents(875000)
	mfjTwo.PrimarySpouseHSAFamilyShare = &maxShare
	if _, err := validatePaycheckPaceRequest(mfjTwo, limits); err != nil {
		t.Fatalf("validatePaycheckPaceRequest(two-earner MFJ exact max family HSA share): %v", err)
	}

	// 2. Strict JSON decoding rejects unknown fields, duplicate keys, nulls, missing required fields, and bad taxYear.
	jsonCases := []struct {
		name    string
		raw     string
		wantPtr string
	}{
		{
			name:    "unknown_top_level_field",
			raw:     `{"filingStatus":"single","unknownField":1,"earners":[]}`,
			wantPtr: "/unknownField",
		},
		{
			name:    "duplicate_top_level_key",
			raw:     `{"filingStatus":"single","filingStatus":"married_joint","earners":[]}`,
			wantPtr: "/filingStatus",
		},
		{
			name:    "null_optional_spouseAge",
			raw:     `{"filingStatus":"married_joint","spouseAge":null,"earners":[]}`,
			wantPtr: "/spouseAge",
		},
		{
			name:    "missing_required_filingStatus",
			raw:     `{"earners":[]}`,
			wantPtr: "/filingStatus",
		},
		{
			name:    "explicit_taxYear_zero",
			raw:     `{"taxYear":0,"filingStatus":"single","earners":[]}`,
			wantPtr: "/taxYear",
		},
		{
			name:    "explicit_taxYear_2025",
			raw:     `{"taxYear":2025,"filingStatus":"single","earners":[]}`,
			wantPtr: "/taxYear",
		},
		{
			name: "unknown_nested_earner_field",
			raw: `{"filingStatus":"single","earners":[{
				"id":"e1","age":30,"remainingPayPeriods":10,
				"grossPerPaycheck":{"currency":"USD","amount":"1000.00"},
				"ytdGross":{"currency":"USD","amount":"1000.00"},
				"ytdFederalWithholding":{"currency":"USD","amount":"100.00"},
				"currentFederalWithholdingPerPaycheck":{"currency":"USD","amount":"100.00"},
				"bogus":true
			}]}`,
			wantPtr: "/earners/0/bogus",
		},
		{
			name: "null_nested_k401",
			raw: `{"filingStatus":"single","earners":[{
				"id":"e1","age":30,"remainingPayPeriods":10,
				"grossPerPaycheck":{"currency":"USD","amount":"1000.00"},
				"ytdGross":{"currency":"USD","amount":"1000.00"},
				"ytdFederalWithholding":{"currency":"USD","amount":"100.00"},
				"currentFederalWithholdingPerPaycheck":{"currency":"USD","amount":"100.00"},
				"k401":null
			}]}`,
			wantPtr: "/earners/0/k401",
		},
		{
			name: "unknown_k401_match_tier_field",
			raw: `{"filingStatus":"single","earners":[{
				"id":"e1","age":30,"remainingPayPeriods":10,
				"grossPerPaycheck":{"currency":"USD","amount":"1000.00"},
				"ytdGross":{"currency":"USD","amount":"1000.00"},
				"ytdFederalWithholding":{"currency":"USD","amount":"100.00"},
				"currentFederalWithholdingPerPaycheck":{"currency":"USD","amount":"100.00"},
				"k401":{"employerMatch":{"tiers":[{"matchRateBps":10000,"upToGrossPctBps":400,"extra":1}]}}
			}]}`,
			wantPtr: "/earners/0/k401/employerMatch/tiers/0/extra",
		},
		{
			name: "missing_hsa_coverage",
			raw: `{"filingStatus":"single","earners":[{
				"id":"e1","age":30,"remainingPayPeriods":10,
				"grossPerPaycheck":{"currency":"USD","amount":"1000.00"},
				"ytdGross":{"currency":"USD","amount":"1000.00"},
				"ytdFederalWithholding":{"currency":"USD","amount":"100.00"},
				"currentFederalWithholdingPerPaycheck":{"currency":"USD","amount":"100.00"},
				"hsa":{"eligibleMonths":12}
			}]}`,
			wantPtr: "/earners/0/hsa/coverage",
		},
		{
			name: "unknown_priorEmployer_field",
			raw: `{"filingStatus":"single","earners":[{
				"id":"e1","age":30,"remainingPayPeriods":10,
				"grossPerPaycheck":{"currency":"USD","amount":"1000.00"},
				"ytdGross":{"currency":"USD","amount":"1000.00"},
				"ytdFederalWithholding":{"currency":"USD","amount":"100.00"},
				"currentFederalWithholdingPerPaycheck":{"currency":"USD","amount":"100.00"},
				"priorEmployer":{"oops":1}
			}]}`,
			wantPtr: "/earners/0/priorEmployer/oops",
		},
		{
			name: "missing_priorYear_returnFiled",
			raw: `{"filingStatus":"single","earners":[{
				"id":"e1","age":30,"remainingPayPeriods":10,
				"grossPerPaycheck":{"currency":"USD","amount":"1000.00"},
				"ytdGross":{"currency":"USD","amount":"1000.00"},
				"ytdFederalWithholding":{"currency":"USD","amount":"100.00"},
				"currentFederalWithholdingPerPaycheck":{"currency":"USD","amount":"100.00"}
			}],"priorYear":{"totalTax":{"currency":"USD","amount":"1000.00"}}}`,
			wantPtr: "/priorYear/returnFiled",
		},
	}

	for _, tc := range jsonCases {
		t.Run("json/"+tc.name, func(t *testing.T) {
			var req PaycheckPaceRequest
			err := json.Unmarshal([]byte(tc.raw), &req)
			assertPaycheckInvalidPointer(t, err, tc.wantPtr)
		})
	}
}

func TestPaycheckPaceValidationSemanticRules(t *testing.T) {
	limits := mustPaycheckLimits2026(t)

	neg := USDFromCents(-1)
	intPtr := func(v int) *int { return &v }
	usdPtr := func(cents int64) *USD { v := USDFromCents(cents); return &v }

	cases := []struct {
		name    string
		mutate  func(*PaycheckPaceRequest)
		wantPtr string
	}{
		{
			name:    "unsupported_taxYear_2027",
			mutate:  func(r *PaycheckPaceRequest) { r.TaxYear = 2027 },
			wantPtr: "/taxYear",
		},
		{
			name:    "invalid_filingStatus",
			mutate:  func(r *PaycheckPaceRequest) { r.FilingStatus = "married_filing_jointly" },
			wantPtr: "/filingStatus",
		},
		{
			name:    "empty_earners",
			mutate:  func(r *PaycheckPaceRequest) { r.Earners = nil },
			wantPtr: "/earners",
		},
		{
			name: "two_earners_on_single",
			mutate: func(r *PaycheckPaceRequest) {
				e2 := r.Earners[0]
				e2.ID = "second"
				r.Earners = append(r.Earners, e2)
			},
			wantPtr: "/earners",
		},
		{
			name: "two_earners_on_mfs",
			mutate: func(r *PaycheckPaceRequest) {
				r.FilingStatus = "married_separate"
				e2 := r.Earners[0]
				e2.ID = "second"
				r.Earners = append(r.Earners, e2)
			},
			wantPtr: "/earners",
		},
		{
			name: "two_earners_on_hoh",
			mutate: func(r *PaycheckPaceRequest) {
				r.FilingStatus = "head_of_household"
				e2 := r.Earners[0]
				e2.ID = "second"
				r.Earners = append(r.Earners, e2)
			},
			wantPtr: "/earners",
		},
		{
			name: "spouseAge_on_single",
			mutate: func(r *PaycheckPaceRequest) {
				r.SpouseAge = intPtr(65)
			},
			wantPtr: "/spouseAge",
		},
		{
			name: "spouseAge_with_two_earners_mfj",
			mutate: func(r *PaycheckPaceRequest) {
				r.FilingStatus = "married_joint"
				e2 := r.Earners[0]
				e2.ID = "spouse"
				r.Earners = append(r.Earners, e2)
				r.SpouseAge = intPtr(65)
			},
			wantPtr: "/spouseAge",
		},
		{
			name: "spouseAge_out_of_range",
			mutate: func(r *PaycheckPaceRequest) {
				r.FilingStatus = "married_joint"
				r.SpouseAge = intPtr(121)
			},
			wantPtr: "/spouseAge",
		},
		{
			name:    "blank_earner_id",
			mutate:  func(r *PaycheckPaceRequest) { r.Earners[0].ID = "   " },
			wantPtr: "/earners/0/id",
		},
		{
			name:    "untrimmed_earner_id",
			mutate:  func(r *PaycheckPaceRequest) { r.Earners[0].ID = " primary" },
			wantPtr: "/earners/0/id",
		},
		{
			name: "duplicate_earner_id",
			mutate: func(r *PaycheckPaceRequest) {
				r.FilingStatus = "married_joint"
				r.Earners = append(r.Earners, r.Earners[0])
			},
			wantPtr: "/earners/1/id",
		},
		{
			name:    "earner_age_negative",
			mutate:  func(r *PaycheckPaceRequest) { r.Earners[0].Age = -1 },
			wantPtr: "/earners/0/age",
		},
		{
			name:    "remainingPayPeriods_negative",
			mutate:  func(r *PaycheckPaceRequest) { r.Earners[0].RemainingPayPeriods = -1 },
			wantPtr: "/earners/0/remainingPayPeriods",
		},
		{
			name:    "remainingPayPeriods_gt_53",
			mutate:  func(r *PaycheckPaceRequest) { r.Earners[0].RemainingPayPeriods = 54 },
			wantPtr: "/earners/0/remainingPayPeriods",
		},
		{
			name:    "negative_grossPerPaycheck",
			mutate:  func(r *PaycheckPaceRequest) { r.Earners[0].GrossPerPaycheck = neg },
			wantPtr: "/earners/0/grossPerPaycheck",
		},
		{
			name:    "negative_expectedSupplementalWithholding",
			mutate:  func(r *PaycheckPaceRequest) { r.Earners[0].ExpectedSupplementalWithholding = &neg },
			wantPtr: "/earners/0/expectedSupplementalWithholding",
		},
		{
			name: "negative_k401_priorYearEmployerFicaWages",
			mutate: func(r *PaycheckPaceRequest) {
				r.Earners[0].K401 = &Paycheck401kInput{PriorYearEmployerFICAWages: &neg}
			},
			wantPtr: "/earners/0/k401/priorYearEmployerFicaWages",
		},
		{
			name: "match_tiers_empty",
			mutate: func(r *PaycheckPaceRequest) {
				r.Earners[0].K401 = &Paycheck401kInput{EmployerMatch: &Paycheck401kMatchInput{Tiers: nil}}
			},
			wantPtr: "/earners/0/k401/employerMatch/tiers",
		},
		{
			name: "match_tiers_too_many",
			mutate: func(r *PaycheckPaceRequest) {
				tier := Paycheck401kMatchTier{MatchRateBps: 5000, UpToGrossPctBps: 100}
				r.Earners[0].K401 = &Paycheck401kInput{
					EmployerMatch: &Paycheck401kMatchInput{Tiers: []Paycheck401kMatchTier{tier, tier, tier, tier}},
				}
			},
			wantPtr: "/earners/0/k401/employerMatch/tiers",
		},
		{
			name: "match_tier_rate_out_of_range",
			mutate: func(r *PaycheckPaceRequest) {
				r.Earners[0].K401 = &Paycheck401kInput{
					EmployerMatch: &Paycheck401kMatchInput{
						Tiers: []Paycheck401kMatchTier{{MatchRateBps: 20001, UpToGrossPctBps: 400}},
					},
				}
			},
			wantPtr: "/earners/0/k401/employerMatch/tiers/0/matchRateBps",
		},
		{
			name: "match_tier_gross_pct_zero",
			mutate: func(r *PaycheckPaceRequest) {
				r.Earners[0].K401 = &Paycheck401kInput{
					EmployerMatch: &Paycheck401kMatchInput{
						Tiers: []Paycheck401kMatchTier{{MatchRateBps: 10000, UpToGrossPctBps: 0}},
					},
				}
			},
			wantPtr: "/earners/0/k401/employerMatch/tiers/0/upToGrossPctBps",
		},
		{
			name: "match_tiers_sum_exceeds_10000_bps",
			mutate: func(r *PaycheckPaceRequest) {
				r.Earners[0].K401 = &Paycheck401kInput{
					EmployerMatch: &Paycheck401kMatchInput{
						Tiers: []Paycheck401kMatchTier{
							{MatchRateBps: 10000, UpToGrossPctBps: 6000},
							{MatchRateBps: 5000, UpToGrossPctBps: 4001},
						},
					},
				}
			},
			wantPtr: "/earners/0/k401/employerMatch/tiers",
		},
		{
			name: "hsa_invalid_coverage",
			mutate: func(r *PaycheckPaceRequest) {
				r.Earners[0].HSA = &PaycheckHSAInput{Coverage: "individual", EligibleMonths: 12}
			},
			wantPtr: "/earners/0/hsa/coverage",
		},
		{
			name: "hsa_eligibleMonths_gt_12",
			mutate: func(r *PaycheckPaceRequest) {
				r.Earners[0].HSA = &PaycheckHSAInput{Coverage: "self_only", EligibleMonths: 13}
			},
			wantPtr: "/earners/0/hsa/eligibleMonths",
		},
		{
			name: "hsa_eligibleMonths_zero_with_lastMonthRule",
			mutate: func(r *PaycheckPaceRequest) {
				r.Earners[0].HSA = &PaycheckHSAInput{Coverage: "self_only", EligibleMonths: 0, LastMonthRule: true}
			},
			wantPtr: "/earners/0/hsa/eligibleMonths",
		},
		{
			name: "negative_priorEmployer_ytdPreTax401k",
			mutate: func(r *PaycheckPaceRequest) {
				r.Earners[0].PriorEmployer = &PaycheckPriorEmployerInput{YTDPreTax401k: neg}
			},
			wantPtr: "/earners/0/priorEmployer/ytdPreTax401k",
		},
		{
			name: "primarySpouseHsaFamilyShare_on_single",
			mutate: func(r *PaycheckPaceRequest) {
				r.PrimarySpouseHSAFamilyShare = usdPtr(400000)
			},
			wantPtr: "/primarySpouseHsaFamilyShare",
		},
		{
			name: "primarySpouseHsaFamilyShare_exceeds_cap",
			mutate: func(r *PaycheckPaceRequest) {
				r.FilingStatus = "married_joint"
				r.Earners[0].HSA = &PaycheckHSAInput{Coverage: "family", EligibleMonths: 12}
				e2 := r.Earners[0]
				e2.ID = "spouse"
				e2.HSA = &PaycheckHSAInput{Coverage: "family", EligibleMonths: 12}
				r.Earners = append(r.Earners, e2)
				r.PrimarySpouseHSAFamilyShare = usdPtr(875001)
			},
			wantPtr: "/primarySpouseHsaFamilyShare",
		},
		{
			name:    "negative_household_otherOrdinaryIncome",
			mutate:  func(r *PaycheckPaceRequest) { r.OtherOrdinaryIncome = neg },
			wantPtr: "/otherOrdinaryIncome",
		},
		{
			name: "negative_priorYear_agi",
			mutate: func(r *PaycheckPaceRequest) {
				r.PriorYear = &PaycheckPriorYearInput{ReturnFiled: true, AGI: neg}
			},
			wantPtr: "/priorYear/agi",
		},
		{
			name:    "unknown_requiredTaxTreatment",
			mutate:  func(r *PaycheckPaceRequest) { r.RequiredTaxTreatments = []string{"qbi_deduction"} },
			wantPtr: "/requiredTaxTreatments/0",
		},
		{
			name:    "duplicate_requiredTaxTreatment",
			mutate:  func(r *PaycheckPaceRequest) { r.RequiredTaxTreatments = []string{"state_tax", "state_tax"} },
			wantPtr: "/requiredTaxTreatments/1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := baseSinglePaycheckRequest()
			tc.mutate(&req)
			_, err := validatePaycheckPaceRequest(req, limits)
			assertPaycheckInvalidPointer(t, err, tc.wantPtr)
		})
	}
}

func TestPaycheckPaceUnsupportedFailClosedAndWarningSort(t *testing.T) {
	limits := mustPaycheckLimits2026(t)
	allSix := []string{
		PaycheckTreatmentStateTax,
		PaycheckTreatmentAMT,
		PaycheckTreatmentSelfEmploymentTax,
		PaycheckTreatmentForeignEarnedIncome,
		PaycheckTreatmentNonCalendarPayrollYear,
		PaycheckTreatmentHSAMidYearCoverage,
	}

	// Canonical 6 exclusions match the exact 6 boundary codes and return a defensive copy.
	exclusions := paycheckPaceCanonicalExclusions()
	if len(exclusions) != 6 {
		t.Fatalf("len(exclusions) = %d, want 6", len(exclusions))
	}
	for i, want := range allSix {
		if exclusions[i] != want {
			t.Fatalf("exclusions[%d] = %q, want %q", i, exclusions[i], want)
		}
	}
	exclusions[0] = "mutated"
	if paycheckPaceCanonicalExclusions()[0] != PaycheckTreatmentStateTax {
		t.Fatalf("paycheckPaceCanonicalExclusions did not return a fresh copy")
	}

	// Empty requiredTaxTreatments does not fail closed.
	baseReq := baseSinglePaycheckRequest()
	if _, unsup := evaluatePaycheckPaceUnsupported(baseReq, 2026, limits.RulesVersion); unsup {
		t.Fatalf("expected unsupported=false when requiredTaxTreatments is empty")
	}

	// Each of the 6 requiredTaxTreatments fails closed individually.
	for _, code := range allSix {
		t.Run("single/"+code, func(t *testing.T) {
			req := baseSinglePaycheckRequest()
			req.RequiredTaxTreatments = []string{code}
			taxYear, err := validatePaycheckPaceRequest(req, limits)
			if err != nil {
				t.Fatalf("validatePaycheckPaceRequest(%s): %v", code, err)
			}
			res, unsup := evaluatePaycheckPaceUnsupported(req, taxYear, limits.RulesVersion)
			if !unsup {
				t.Fatalf("expected unsupported=true for %s", code)
			}
			if res.Status != PaycheckPaceStatusUnsupported {
				t.Fatalf("status = %q, want unsupported", res.Status)
			}
			if res.FederalTax != nil || res.SafeHarbor != nil || len(res.Earners) != 0 || res.HouseholdHSA != nil {
				t.Fatalf("unsupported response must omit numeric summaries: %+v", res)
			}
			if res.Warnings == nil || len(res.Warnings) != 0 {
				t.Fatalf("unsupported response warnings = %#v, want non-nil empty slice", res.Warnings)
			}
			if len(res.UnsupportedElections) != 1 ||
				res.UnsupportedElections[0].Code != code ||
				res.UnsupportedElections[0].Pointer != "/requiredTaxTreatments/0" ||
				res.UnsupportedElections[0].Message == "" {
				t.Fatalf("unsupportedElections = %+v", res.UnsupportedElections)
			}

			// Verify JSON wire format omits numeric summary keys.
			encoded, err := json.Marshal(res)
			if err != nil {
				t.Fatalf("json.Marshal(unsupported): %v", err)
			}
			var rawMap map[string]any
			if err := json.Unmarshal(encoded, &rawMap); err != nil {
				t.Fatalf("json.Unmarshal(unsupported): %v", err)
			}
			for _, forbidden := range []string{"federalTax", "safeHarbor", "earners", "householdHsa", "exclusions", "assumptions"} {
				if _, exists := rawMap[forbidden]; exists {
					t.Fatalf("unsupported JSON must omit %q, got %s", forbidden, string(encoded))
				}
			}
		})
	}

	// All 6 combined preserve exact request indices /requiredTaxTreatments/0..5.
	combinedReq := baseSinglePaycheckRequest()
	combinedReq.RequiredTaxTreatments = append([]string(nil), allSix...)
	if _, err := validatePaycheckPaceRequest(combinedReq, limits); err != nil {
		t.Fatalf("validate all 6 requiredTaxTreatments: %v", err)
	}
	resAll, unsup := evaluatePaycheckPaceUnsupported(combinedReq, 2026, limits.RulesVersion)
	if !unsup || len(resAll.UnsupportedElections) != 6 {
		t.Fatalf("expected 6 unsupportedElections, got unsup=%v len=%d", unsup, len(resAll.UnsupportedElections))
	}
	for i, code := range allSix {
		got := resAll.UnsupportedElections[i]
		wantPtr := "/requiredTaxTreatments/" + string(rune('0'+i))
		if got.Code != code || got.Pointer != wantPtr {
			t.Fatalf("unsupportedElections[%d] = %+v, want code=%q ptr=%q", i, got, code, wantPtr)
		}
	}

	// Deterministic warning sorting by (severity, code, earnerId).
	warnings := []PaycheckWarning{
		{Severity: PaycheckWarningSeverityInfo, Code: PaycheckWarningHSALastMonthTestingPeriod, EarnerID: "spouse-b", Message: "b"},
		{Severity: PaycheckWarningSeverityWarning, Code: PaycheckWarningEarly401kCapOutMatchForfeiture, EarnerID: "spouse-b", Message: "b"},
		{Severity: PaycheckWarningSeverityHigh, Code: PaycheckWarningProjected402gExcessDeferral, EarnerID: "spouse-b", Message: "b"},
		{Severity: PaycheckWarningSeverityWarning, Code: PaycheckWarningEarly401kCapOutMatchForfeiture, EarnerID: "spouse-a", Message: "a"},
		{Severity: PaycheckWarningSeverityHigh, Code: PaycheckWarningProjected402gExcessDeferral, EarnerID: "spouse-a", Message: "a"},
		{Severity: PaycheckWarningSeverityWarning, Code: PaycheckWarningSection415cCapReached, EarnerID: "spouse-a", Message: "a"},
	}
	sortPaycheckWarnings(warnings)
	wantOrder := []struct {
		sev  string
		code string
		id   string
	}{
		{PaycheckWarningSeverityHigh, PaycheckWarningProjected402gExcessDeferral, "spouse-a"},
		{PaycheckWarningSeverityHigh, PaycheckWarningProjected402gExcessDeferral, "spouse-b"},
		{PaycheckWarningSeverityWarning, PaycheckWarningEarly401kCapOutMatchForfeiture, "spouse-a"},
		{PaycheckWarningSeverityWarning, PaycheckWarningEarly401kCapOutMatchForfeiture, "spouse-b"},
		{PaycheckWarningSeverityWarning, PaycheckWarningSection415cCapReached, "spouse-a"},
		{PaycheckWarningSeverityInfo, PaycheckWarningHSALastMonthTestingPeriod, "spouse-b"},
	}
	for i, w := range wantOrder {
		got := warnings[i]
		if got.Severity != w.sev || got.Code != w.code || got.EarnerID != w.id {
			t.Fatalf("warnings[%d] = (%s, %s, %s), want (%s, %s, %s)", i, got.Severity, got.Code, got.EarnerID, w.sev, w.code, w.id)
		}
	}
}

func TestPaycheckPace401kCaseAAndAdjacentControlA2(t *testing.T) {
	limits := mustPaycheckLimits2026(t)

	makeCaseA := func(hasTrueUp bool) PaycheckEarnerInput {
		return PaycheckEarnerInput{
			ID:                                   "primary",
			Age:                                  38,
			RemainingPayPeriods:                  10,
			GrossPerPaycheck:                     USDFromCents(500000),  // $5,000.00
			YTDGross:                             USDFromCents(7500000), // $75,000.00
			YTDFederalWithholding:                USDFromCents(600000),
			CurrentFederalWithholdingPerPaycheck: USDFromCents(40000),
			K401: &Paycheck401kInput{
				YTDPreTaxDeferral:        USDFromCents(1850000), // $18,500.00
				CurrentPreTaxPerPaycheck: USDFromCents(150000),  // $1,500.00
				EmployerMatch: &Paycheck401kMatchInput{
					Tiers:     []Paycheck401kMatchTier{{MatchRateBps: 10000, UpToGrossPctBps: 400}},
					HasTrueUp: hasTrueUp,
				},
			},
		}
	}

	// Case A: hasTrueUp: false -> caps out in pay period 4, forfeits $1,200.00 match.
	evA, err := evaluatePaycheck401k(makeCaseA(false), limits)
	if err != nil {
		t.Fatalf("evaluatePaycheck401k(Case A): %v", err)
	}
	rA := evA.result
	if rA.BaseLimit.Cents() != 2450000 || rA.CatchupLimit.Cents() != 0 ||
		rA.EffectiveCatchupLimit.Cents() != 0 || rA.TotalElectiveLimit.Cents() != 2450000 {
		t.Fatalf("Case A limits = %+v", rA)
	}
	if rA.IRSCapOutPayPeriod == nil || *rA.IRSCapOutPayPeriod != 4 {
		t.Fatalf("Case A irsCapOutPayPeriod = %v, want 4", rA.IRSCapOutPayPeriod)
	}
	if rA.CurrentEmployerCapOutPayPeriod == nil || *rA.CurrentEmployerCapOutPayPeriod != 4 {
		t.Fatalf("Case A currentEmployerCapOutPayPeriod = %v, want 4", rA.CurrentEmployerCapOutPayPeriod)
	}
	if rA.ProjectedRemainingEmployerMatch.Cents() != 80000 {
		t.Fatalf("Case A projectedRemainingEmployerMatch = %s, want 800.00", rA.ProjectedRemainingEmployerMatch)
	}
	if rA.ProjectedForfeitedEmployerMatch.Cents() != 120000 {
		t.Fatalf("Case A projectedForfeitedEmployerMatch = %s, want 1200.00", rA.ProjectedForfeitedEmployerMatch)
	}
	if rA.RecommendedPerPaycheckToHitCap == nil || rA.RecommendedPerPaycheckToHitCap.Cents() != 60000 || rA.RecommendedPerPaycheckRemainderCents != 0 {
		t.Fatalf("Case A recommended = (%v, rem=%d), want (600.00, 0)", rA.RecommendedPerPaycheckToHitCap, rA.RecommendedPerPaycheckRemainderCents)
	}
	if rA.MinimumPerPaycheckForFullMatch == nil || rA.MinimumPerPaycheckForFullMatch.Cents() != 20000 {
		t.Fatalf("Case A minimumPerPaycheckForFullMatch = %v, want 200.00", rA.MinimumPerPaycheckForFullMatch)
	}
	if evA.taxExcludedPreTaxCents != 2450000 {
		t.Fatalf("Case A taxExcludedPreTaxCents = %d, want 2450000", evA.taxExcludedPreTaxCents)
	}
	if !hasPaycheckWarningCode(evA.warnings, PaycheckWarningEarly401kCapOutMatchForfeiture) {
		t.Fatalf("Case A missing early_401k_cap_out_match_forfeiture warning: %+v", evA.warnings)
	}

	// Adjacent control A2: hasTrueUp: true -> $0.00 forfeiture and no forfeiture warning.
	evA2, err := evaluatePaycheck401k(makeCaseA(true), limits)
	if err != nil {
		t.Fatalf("evaluatePaycheck401k(Case A2): %v", err)
	}
	if evA2.result.ProjectedForfeitedEmployerMatch.Cents() != 0 {
		t.Fatalf("Case A2 projectedForfeitedEmployerMatch = %s, want 0.00", evA2.result.ProjectedForfeitedEmployerMatch)
	}
	if hasPaycheckWarningCode(evA2.warnings, PaycheckWarningEarly401kCapOutMatchForfeiture) {
		t.Fatalf("Case A2 unexpectedly emitted forfeiture warning: %+v", evA2.warnings)
	}
	if evA2.result.ProjectedRemainingEmployerMatch.Cents() != 80000 || evA2.taxExcludedPreTaxCents != evA.taxExcludedPreTaxCents {
		t.Fatalf("Case A2 diverged from Case A outside forfeiture: %+v", evA2.result)
	}
}

func TestPaycheckPace401kCasesC1C2C3AndNilFICAWarning(t *testing.T) {
	limits := mustPaycheckLimits2026(t)
	boolPtr := func(b bool) *bool { return &b }
	usdPtr := func(cents int64) *USD { v := USDFromCents(cents); return &v }

	makeCaseC := func(ficaWages *USD, planOffersRoth *bool) PaycheckEarnerInput {
		return PaycheckEarnerInput{
			ID:                                   "primary",
			Age:                                  61,
			RemainingPayPeriods:                  6,
			GrossPerPaycheck:                     USDFromCents(800000),
			YTDGross:                             USDFromCents(14400000),
			YTDFederalWithholding:                USDFromCents(1800000),
			CurrentFederalWithholdingPerPaycheck: USDFromCents(100000),
			K401: &Paycheck401kInput{
				YTDPreTaxDeferral:          USDFromCents(2200000), // $22,000.00
				CurrentPreTaxPerPaycheck:   USDFromCents(229167),  // $2,291.67
				PriorYearEmployerFICAWages: ficaWages,
				PlanOffersRoth:             planOffersRoth,
			},
		}
	}

	// Case C1: priorYearEmployerFicaWages = $150,000.01 -> mandatory Roth catch-up reclassifies $11,250.00.
	evC1, err := evaluatePaycheck401k(makeCaseC(usdPtr(15000001), nil), limits)
	if err != nil {
		t.Fatalf("evaluatePaycheck401k(Case C1): %v", err)
	}
	rC1 := evC1.result
	if !rC1.MandatoryRothCatchup || rC1.CatchupLimit.Cents() != 1125000 ||
		rC1.EffectiveCatchupLimit.Cents() != 1125000 || rC1.TotalElectiveLimit.Cents() != 3575000 {
		t.Fatalf("Case C1 limits/flags = %+v", rC1)
	}
	if rC1.ReclassifiedToRothCatchup.Cents() != 1125000 {
		t.Fatalf("Case C1 reclassifiedToRothCatchup = %s, want 11250.00", rC1.ReclassifiedToRothCatchup)
	}
	if rC1.ProjectedCombinedPreTaxDeferrals.Cents() != 2450000 || rC1.ProjectedCombinedRothDeferrals.Cents() != 1125000 {
		t.Fatalf("Case C1 preTax/roth = (%s, %s), want (24500.00, 11250.00)", rC1.ProjectedCombinedPreTaxDeferrals, rC1.ProjectedCombinedRothDeferrals)
	}
	if evC1.taxExcludedPreTaxCents != 2450000 {
		t.Fatalf("Case C1 taxExcludedPreTaxCents = %d, want 2450000", evC1.taxExcludedPreTaxCents)
	}
	if !hasPaycheckWarningCode(evC1.warnings, PaycheckWarningMandatoryRothCatchupReclassified) {
		t.Fatalf("Case C1 missing mandatory_roth_catchup_reclassification warning: %+v", evC1.warnings)
	}

	// Case C2: priorYearEmployerFicaWages = $150,000.00 -> NOT triggered (strictly > $150k); full $35,750.00 pre-tax.
	evC2, err := evaluatePaycheck401k(makeCaseC(usdPtr(15000000), nil), limits)
	if err != nil {
		t.Fatalf("evaluatePaycheck401k(Case C2): %v", err)
	}
	rC2 := evC2.result
	if rC2.MandatoryRothCatchup || rC2.ReclassifiedToRothCatchup.Cents() != 0 {
		t.Fatalf("Case C2 should not trigger mandatory Roth catch-up: %+v", rC2)
	}
	if rC2.ProjectedCombinedPreTaxDeferrals.Cents() != 3575000 || rC2.ProjectedCombinedRothDeferrals.Cents() != 0 {
		t.Fatalf("Case C2 preTax/roth = (%s, %s), want (35750.00, 0.00)", rC2.ProjectedCombinedPreTaxDeferrals, rC2.ProjectedCombinedRothDeferrals)
	}
	if evC2.taxExcludedPreTaxCents != 3575000 {
		t.Fatalf("Case C2 taxExcludedPreTaxCents = %d, want 3575000", evC2.taxExcludedPreTaxCents)
	}
	if len(evC2.warnings) != 0 {
		t.Fatalf("Case C2 unexpected warnings: %+v", evC2.warnings)
	}

	// Case C3: priorYearEmployerFicaWages = $150,000.01 + planOffersRoth: false -> cap drops to $24,500.00.
	evC3, err := evaluatePaycheck401k(makeCaseC(usdPtr(15000001), boolPtr(false)), limits)
	if err != nil {
		t.Fatalf("evaluatePaycheck401k(Case C3): %v", err)
	}
	rC3 := evC3.result
	if !rC3.MandatoryRothCatchup || rC3.CatchupLimit.Cents() != 1125000 ||
		rC3.EffectiveCatchupLimit.Cents() != 0 || rC3.TotalElectiveLimit.Cents() != 2450000 {
		t.Fatalf("Case C3 limits/flags = %+v", rC3)
	}
	if rC3.ReclassifiedToRothCatchup.Cents() != 0 || rC3.ProjectedCombinedDeferrals.Cents() != 2450000 {
		t.Fatalf("Case C3 deferrals/reclassified = (%s, %s), want (24500.00, 0.00)", rC3.ProjectedCombinedDeferrals, rC3.ReclassifiedToRothCatchup)
	}
	if !hasPaycheckWarningCode(evC3.warnings, PaycheckWarningMandatoryRothCatchupPlanLacks) {
		t.Fatalf("Case C3 missing mandatory_roth_catchup_plan_lacks_roth warning: %+v", evC3.warnings)
	}
	if hasPaycheckWarningCode(evC3.warnings, PaycheckWarningMandatoryRothCatchupReclassified) {
		t.Fatalf("Case C3 must not emit reclassification warning when plan lacks Roth: %+v", evC3.warnings)
	}

	// Nil priorYearEmployerFicaWages diagnostic warning when age >= 50 and projected > $24,500.00.
	evNil, err := evaluatePaycheck401k(makeCaseC(nil, nil), limits)
	if err != nil {
		t.Fatalf("evaluatePaycheck401k(nil FICA wages): %v", err)
	}
	if evNil.result.MandatoryRothCatchup || evNil.result.ReclassifiedToRothCatchup.Cents() != 0 {
		t.Fatalf("nil FICA wages must not trigger §603: %+v", evNil.result)
	}
	if !hasPaycheckWarningCode(evNil.warnings, PaycheckWarningPriorYearFICAWagesNotProvided) {
		t.Fatalf("expected prior_year_fica_wages_not_provided warning: %+v", evNil.warnings)
	}
}

func TestPaycheckPace401kCaseDPriorEmployerExcess(t *testing.T) {
	limits := mustPaycheckLimits2026(t)
	earner := PaycheckEarnerInput{
		ID:                                   "primary",
		Age:                                  40,
		RemainingPayPeriods:                  10,
		GrossPerPaycheck:                     USDFromCents(600000),
		YTDGross:                             USDFromCents(6000000),
		ExpectedSupplementalPay:              USDFromCents(3000000),
		YTDFederalWithholding:                USDFromCents(900000),
		CurrentFederalWithholdingPerPaycheck: USDFromCents(90000),
		K401: &Paycheck401kInput{
			YTDPreTaxDeferral:        USDFromCents(800000), // $8,000.00
			CurrentPreTaxPerPaycheck: USDFromCents(100000), // $1,000.00
		},
		PriorEmployer: &PaycheckPriorEmployerInput{
			YTDGross:              USDFromCents(11000000),
			YTDPreTax401k:         USDFromCents(1200000), // $12,000.00
			YTDFederalWithholding: USDFromCents(1800000),
		},
	}

	ev, err := evaluatePaycheck401k(earner, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheck401k(Case D): %v", err)
	}
	r := ev.result
	if r.CombinedYTDDeferrals.Cents() != 2000000 {
		t.Fatalf("Case D combinedYtdDeferrals = %s, want 20000.00", r.CombinedYTDDeferrals)
	}
	if r.ProjectedCurrentEmployerDeferrals.Cents() != 1800000 || r.ProjectedCombinedDeferrals.Cents() != 3000000 {
		t.Fatalf("Case D projected current/combined = (%s, %s), want (18000.00, 30000.00)", r.ProjectedCurrentEmployerDeferrals, r.ProjectedCombinedDeferrals)
	}
	if r.ProjectedExcessDeferral.Cents() != 550000 {
		t.Fatalf("Case D projectedExcessDeferral = %s, want 5500.00", r.ProjectedExcessDeferral)
	}
	if r.RemainingIRSRoom.Cents() != 450000 {
		t.Fatalf("Case D remainingIrsRoom = %s, want 4500.00", r.RemainingIRSRoom)
	}
	if r.RecommendedPerPaycheckToHitCap == nil || r.RecommendedPerPaycheckToHitCap.Cents() != 45000 || r.RecommendedPerPaycheckRemainderCents != 0 {
		t.Fatalf("Case D recommended = (%v, rem=%d), want (450.00, 0)", r.RecommendedPerPaycheckToHitCap, r.RecommendedPerPaycheckRemainderCents)
	}
	if r.IRSCapOutPayPeriod == nil || *r.IRSCapOutPayPeriod != 5 {
		t.Fatalf("Case D irsCapOutPayPeriod = %v, want 5", r.IRSCapOutPayPeriod)
	}
	if r.CurrentEmployerCapOutPayPeriod != nil {
		t.Fatalf("Case D currentEmployerCapOutPayPeriod = %v, want nil", *r.CurrentEmployerCapOutPayPeriod)
	}
	if ev.taxExcludedPreTaxCents != 2450000 {
		t.Fatalf("Case D taxExcludedPreTaxCents = %d, want 2450000 (excess deferral taxable)", ev.taxExcludedPreTaxCents)
	}
	if !hasPaycheckWarningCode(ev.warnings, PaycheckWarningProjected402gExcessDeferral) {
		t.Fatalf("Case D missing projected_402g_excess_deferral warning: %+v", ev.warnings)
	}
}

func TestPaycheckPace401kBoundariesUnderContributor401a17And415c(t *testing.T) {
	limits := mustPaycheckLimits2026(t)

	// 1. Under-contributor gets zero false-positive match forfeiture even with hasTrueUp: false.
	underContrib := PaycheckEarnerInput{
		ID:                                   "under",
		Age:                                  35,
		RemainingPayPeriods:                  10,
		GrossPerPaycheck:                     USDFromCents(500000),
		YTDGross:                             USDFromCents(5000000),
		YTDFederalWithholding:                USDFromCents(500000),
		CurrentFederalWithholdingPerPaycheck: USDFromCents(50000),
		K401: &Paycheck401kInput{
			YTDPreTaxDeferral:        USDFromCents(100000), // $1,000.00
			CurrentPreTaxPerPaycheck: USDFromCents(10000),  // $100.00 (2% < 4% match cap)
			EmployerMatch: &Paycheck401kMatchInput{
				Tiers:     []Paycheck401kMatchTier{{MatchRateBps: 10000, UpToGrossPctBps: 400}},
				HasTrueUp: false,
			},
		},
	}
	evUnder, err := evaluatePaycheck401k(underContrib, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheck401k(under-contributor): %v", err)
	}
	if evUnder.result.ProjectedForfeitedEmployerMatch.Cents() != 0 {
		t.Fatalf("under-contributor forfeited match = %s, want 0.00", evUnder.result.ProjectedForfeitedEmployerMatch)
	}
	if evUnder.result.ProjectedRemainingEmployerMatch.Cents() != 100000 {
		t.Fatalf("under-contributor remaining match = %s, want 1000.00", evUnder.result.ProjectedRemainingEmployerMatch)
	}
	if len(evUnder.warnings) != 0 {
		t.Fatalf("under-contributor unexpected warnings: %+v", evUnder.warnings)
	}

	// 2. IRC §401(a)(17) $360,000.00 compensation cap stops employer match once YTD + elapsed >= $360k.
	// ytdGross = $340,000.00, grossPerPaycheck = $30,000.00, 3 remaining periods:
	//   p=1: matchableComp = min($30k, $20k) = $20,000.00 -> 5% tierCap = $1,000.00 -> match = $1,000.00
	//   p=2,3: matchableComp = $0.00 -> match = $0.00
	sec401a17 := PaycheckEarnerInput{
		ID:                                   "exec",
		Age:                                  45,
		RemainingPayPeriods:                  3,
		GrossPerPaycheck:                     USDFromCents(3000000),  // $30,000.00
		YTDGross:                             USDFromCents(34000000), // $340,000.00
		YTDFederalWithholding:                USDFromCents(8000000),
		CurrentFederalWithholdingPerPaycheck: USDFromCents(700000),
		K401: &Paycheck401kInput{
			YTDPreTaxDeferral:        USDFromCents(1500000), // $15,000.00
			CurrentPreTaxPerPaycheck: USDFromCents(200000),  // $2,000.00/period
			EmployerMatch: &Paycheck401kMatchInput{
				Tiers:     []Paycheck401kMatchTier{{MatchRateBps: 10000, UpToGrossPctBps: 500}},
				HasTrueUp: false,
			},
		},
	}
	ev401a17, err := evaluatePaycheck401k(sec401a17, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheck401k(§401(a)(17)): %v", err)
	}
	if ev401a17.result.ProjectedRemainingEmployerMatch.Cents() != 100000 {
		t.Fatalf("§401(a)(17) remaining match = %s, want 1000.00", ev401a17.result.ProjectedRemainingEmployerMatch)
	}
	if ev401a17.result.ProjectedForfeitedEmployerMatch.Cents() != 0 {
		t.Fatalf("§401(a)(17) forfeited match = %s, want 0.00", ev401a17.result.ProjectedForfeitedEmployerMatch)
	}

	// 3. IRC §415(c) $72,000.00 annual additions cap caps remaining employer match and emits section_415c_cap_reached.
	// Age 45: cap = $72,000.00. ytdEmp=$20,000 + ytdMatch=$46,000 + remEmp=$4,500 = $70,500 -> match capped at $1,500.00 (vs $4,000.00 uncapped).
	sec415c := PaycheckEarnerInput{
		ID:                                   "cap415c",
		Age:                                  45,
		RemainingPayPeriods:                  4,
		GrossPerPaycheck:                     USDFromCents(1000000),  // $10,000.00
		YTDGross:                             USDFromCents(20000000), // $200,000.00
		YTDFederalWithholding:                USDFromCents(4000000),
		CurrentFederalWithholdingPerPaycheck: USDFromCents(200000),
		K401: &Paycheck401kInput{
			YTDPreTaxDeferral:        USDFromCents(2000000), // $20,000.00
			YTDEmployerMatch:         USDFromCents(4600000), // $46,000.00
			CurrentPreTaxPerPaycheck: USDFromCents(112500),  // $1,125.00 × 4 = $4,500.00
			EmployerMatch: &Paycheck401kMatchInput{
				Tiers:     []Paycheck401kMatchTier{{MatchRateBps: 10000, UpToGrossPctBps: 1000}}, // $1,000/period uncapped
				HasTrueUp: true,
			},
		},
	}
	ev415c, err := evaluatePaycheck401k(sec415c, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheck401k(§415(c)): %v", err)
	}
	if ev415c.result.ProjectedRemainingEmployerMatch.Cents() != 150000 {
		t.Fatalf("§415(c) remaining match = %s, want 1500.00", ev415c.result.ProjectedRemainingEmployerMatch)
	}
	if !hasPaycheckWarningCode(ev415c.warnings, PaycheckWarningSection415cCapReached) {
		t.Fatalf("§415(c) missing section_415c_cap_reached warning: %+v", ev415c.warnings)
	}

	// Age 55 adds $8,000.00 effective catch-up on top of $72,000.00 -> $80,000.00 §415(c) cap allows full $4,000.00 match.
	sec415cCatchup := sec415c
	sec415cCatchup.Age = 55
	ev415c55, err := evaluatePaycheck401k(sec415cCatchup, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheck401k(§415(c) age 55): %v", err)
	}
	if ev415c55.result.ProjectedRemainingEmployerMatch.Cents() != 400000 {
		t.Fatalf("§415(c) age 55 remaining match = %s, want 4000.00", ev415c55.result.ProjectedRemainingEmployerMatch)
	}
	if hasPaycheckWarningCode(ev415c55.warnings, PaycheckWarningSection415cCapReached) {
		t.Fatalf("§415(c) age 55 unexpectedly emitted cap warning: %+v", ev415c55.warnings)
	}

	// 4. Multi-tier match + exact floor remainderCents + partial cap-out mixed pre-tax/Roth split.
	multiTier := PaycheckEarnerInput{
		ID:                                   "multi",
		Age:                                  52, // $24,500 + $8,000 = $32,500 cap
		RemainingPayPeriods:                  3,
		GrossPerPaycheck:                     USDFromCents(750007), // non-round $7,500.07
		YTDGross:                             USDFromCents(10000000),
		YTDFederalWithholding:                USDFromCents(1500000),
		CurrentFederalWithholdingPerPaycheck: USDFromCents(120000),
		K401: &Paycheck401kInput{
			YTDPreTaxDeferral:          USDFromCents(3150000), // $31,500.00 -> $1,000.00 remaining IRS room ($333.33 rem 1c)
			CurrentPreTaxPerPaycheck:   USDFromCents(40000),   // $400.00 pre-tax
			CurrentRothPerPaycheck:     USDFromCents(20000),   // $200.00 Roth ($600 total -> p1=$600, p2=$400 partial: 2/3 pre-tax = $266.67, roth = $133.33)
			PriorYearEmployerFICAWages: func() *USD { v := USDFromCents(10000000); return &v }(),
			EmployerMatch: &Paycheck401kMatchInput{
				Tiers: []Paycheck401kMatchTier{
					{MatchRateBps: 10000, UpToGrossPctBps: 300}, // 100% of 3% = $225.00
					{MatchRateBps: 5000, UpToGrossPctBps: 200},  // 50% of 2% = 50% of $150.00 = $75.00
				},
				HasTrueUp: false,
			},
		},
	}
	evMulti, err := evaluatePaycheck401k(multiTier, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheck401k(multi-tier): %v", err)
	}
	// Remainder: $1,000.00 / 3 = $333.33 rem 1c.
	if evMulti.result.RecommendedPerPaycheckToHitCap == nil ||
		evMulti.result.RecommendedPerPaycheckToHitCap.Cents() != 33333 ||
		evMulti.result.RecommendedPerPaycheckRemainderCents != 1 {
		t.Fatalf("multi-tier recommended = (%v, rem=%d), want (333.33, 1)", evMulti.result.RecommendedPerPaycheckToHitCap, evMulti.result.RecommendedPerPaycheckRemainderCents)
	}
	// minimumPerPaycheckForFullMatch = round(750007*300/10000) + round(750007*200/10000) = 22500 + 15000 = 37500 ($375.00).
	if evMulti.result.MinimumPerPaycheckForFullMatch == nil || evMulti.result.MinimumPerPaycheckForFullMatch.Cents() != 37500 {
		t.Fatalf("multi-tier minimumPerPaycheckForFullMatch = %v, want 375.00", evMulti.result.MinimumPerPaycheckForFullMatch)
	}
	// Partial cap-out on p=2: $400.00 * (400/600) = $266.666... -> $266.67 pre-tax, $133.33 Roth.
	// Total pre-tax = $31,500 + $400 + $266.67 = $32,166.67; total Roth = $200 + $133.33 = $333.33.
	if evMulti.result.ProjectedCombinedPreTaxDeferrals.Cents() != 3216667 || evMulti.result.ProjectedCombinedRothDeferrals.Cents() != 33333 {
		t.Fatalf("multi-tier split = (%s, %s), want (32166.67, 333.33)", evMulti.result.ProjectedCombinedPreTaxDeferrals, evMulti.result.ProjectedCombinedRothDeferrals)
	}

	// 5. remainingPayPeriods == 0 yields nil recommendedPerPaycheckToHitCap and 0 remainder.
	zeroRem := underContrib
	zeroRem.RemainingPayPeriods = 0
	evZero, err := evaluatePaycheck401k(zeroRem, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheck401k(zero remaining): %v", err)
	}
	if evZero.result.RecommendedPerPaycheckToHitCap != nil || evZero.result.RecommendedPerPaycheckRemainderCents != 0 {
		t.Fatalf("zero remaining recommended = (%v, %d), want (nil, 0)", evZero.result.RecommendedPerPaycheckToHitCap, evZero.result.RecommendedPerPaycheckRemainderCents)
	}
	if evZero.result.ProjectedRemainingEmployerMatch.Cents() != 0 || evZero.result.ProjectedForfeitedEmployerMatch.Cents() != 0 {
		t.Fatalf("zero remaining match/forfeiture = (%s, %s), want (0.00, 0.00)", evZero.result.ProjectedRemainingEmployerMatch, evZero.result.ProjectedForfeitedEmployerMatch)
	}

	// 6. Statutory 2026 401(k) catch-up age boundaries (49, 50, 59, 60, 63, 64) and age<50 §603 immunity.
	ageCases := []struct {
		age         int
		wantCatchup int64
		wantTotal   int64
		wantMand    bool
	}{
		{49, 0, 2450000, false},
		{50, 800000, 3250000, true},
		{59, 800000, 3250000, true},
		{60, 1125000, 3575000, true},
		{63, 1125000, 3575000, true},
		{64, 800000, 3250000, true},
	}
	highFICA := USDFromCents(20000000)
	for _, ac := range ageCases {
		in := underContrib
		in.Age = ac.age
		in.K401 = &Paycheck401kInput{
			PriorYearEmployerFICAWages: &highFICA,
		}
		ev, err := evaluatePaycheck401k(in, limits)
		if err != nil {
			t.Fatalf("evaluatePaycheck401k(age=%d): %v", ac.age, err)
		}
		if ev.result.CatchupLimit.Cents() != ac.wantCatchup ||
			ev.result.TotalElectiveLimit.Cents() != ac.wantTotal ||
			ev.result.MandatoryRothCatchup != ac.wantMand {
			t.Fatalf("age=%d got (catchup=%s, total=%s, mand=%v), want (%d, %d, %v)",
				ac.age, ev.result.CatchupLimit, ev.result.TotalElectiveLimit, ev.result.MandatoryRothCatchup,
				ac.wantCatchup, ac.wantTotal, ac.wantMand)
		}
	}
}
