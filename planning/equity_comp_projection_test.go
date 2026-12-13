package planning_test

import (
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

var wantEquityCompExclusions = []string{
	"amt_credit_carryforward",
	"capital_loss_deduction_limit",
	"fica_payroll_tax",
	"iso_disqualifying_disposition",
	"itemized_deductions",
	"qsbs_section_1202",
	"section_83b_election",
	"state_tax",
}

func equityUSDPtr(t *testing.T, s string) *planning.USD {
	t.Helper()
	v := usd(t, s)
	return &v
}

func equitySharePtr(q planning.ShareQuantity) *planning.ShareQuantity {
	return &q
}

func assertUSDExact(t *testing.T, field string, got planning.USD, want string) {
	t.Helper()
	w := usd(t, want)
	if got.Cents() != w.Cents() {
		t.Fatalf("%s = %s (%d cents), want %s (%d cents)", field, got.String(), got.Cents(), w.String(), w.Cents())
	}
}

func assertProjectionEnvelope(t *testing.T, res planning.EquityCompProjectionResult, wantStatus, wantGrantID, wantGrantKind, wantEventKind string) {
	t.Helper()
	if res.Status != wantStatus {
		t.Fatalf("status = %q, want %q (issues=%+v)", res.Status, wantStatus, res.Issues)
	}
	if res.RulesVersion != "2026.7" {
		t.Fatalf("rulesVersion = %q, want 2026.7", res.RulesVersion)
	}
	if res.GrantID != wantGrantID || res.GrantKind != wantGrantKind || res.EventKind != wantEventKind {
		t.Fatalf("metadata = (%q,%q,%q), want (%q,%q,%q)", res.GrantID, res.GrantKind, res.EventKind, wantGrantID, wantGrantKind, wantEventKind)
	}
	if !reflect.DeepEqual(res.Exclusions, wantEquityCompExclusions) {
		t.Fatalf("exclusions = %v, want %v", res.Exclusions, wantEquityCompExclusions)
	}
	if res.Issues == nil {
		t.Fatal("issues must never be nil")
	}
	if wantStatus == "complete" && len(res.Issues) != 0 {
		t.Fatalf("complete status must have empty issues, got %+v", res.Issues)
	}
	if wantStatus != "complete" {
		if res.RSUVest != nil || res.ISOExerciseHold != nil || res.ISOQualSale != nil || res.ESPPSale != nil {
			t.Fatalf("non-complete status %q must omit all projection payloads, got %+v", wantStatus, res)
		}
		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("marshal non-complete result: %v", err)
		}
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("unmarshal non-complete result: %v", err)
		}
		for _, k := range []string{"rsuVest", "isoExerciseHold", "isoQualifyingSale", "esppSale"} {
			if _, exists := obj[k]; exists {
				t.Fatalf("non-complete JSON must omit %q, got %s", k, string(raw))
			}
		}
	}
}

func f1RSUGrant(t *testing.T) planning.EquityGrant {
	t.Helper()
	return planning.EquityGrant{
		ID:          "rsu-acme-2025",
		Kind:        "rsu",
		Symbol:      "ACME",
		Owner:       "Alex Rivera",
		Employer:    "Acme Corp",
		GrantDate:   "2025-02-15",
		TotalShares: planning.WholeShares(1000),
		VestingSchedule: []planning.EquityVestTranche{
			{ID: "t1", VestDate: "2026-02-15", Shares: planning.WholeShares(250)},
			{ID: "t2", VestDate: "2026-08-15", Shares: planning.WholeShares(250)},
			{ID: "t3", VestDate: "2027-02-15", Shares: planning.WholeShares(500)},
		},
	}
}

func f2ISOGrant(t *testing.T) planning.EquityGrant {
	t.Helper()
	return planning.EquityGrant{
		ID:             "iso-acme-2024",
		Kind:           "iso",
		Symbol:         "ACME",
		Owner:          "Alex Rivera",
		Employer:       "Acme Corp",
		GrantDate:      "2024-03-01",
		TotalShares:    planning.WholeShares(4000),
		StrikePrice:    equityPricePtr(t, "10.00"),
		ExpirationDate: "2034-03-01",
	}
}

func f3ESPPGrant(t *testing.T) planning.EquityGrant {
	t.Helper()
	return planning.EquityGrant{
		ID:            "espp-acme-2024h1",
		Kind:          "espp",
		Symbol:        "ACME",
		Owner:         "Alex Rivera",
		Employer:      "Acme Corp",
		GrantDate:     "2024-05-01",
		TotalShares:   mustShareQty(t, "117.647059"),
		PurchaseDate:  "2024-11-01",
		OfferingFMV:   equityPricePtr(t, "100.00"),
		PurchaseFMV:   equityPricePtr(t, "120.00"),
		PurchasePrice: equityPricePtr(t, "85.00"),
		DiscountBps:   intPtr(1500),
		Lookback:      equityBoolPtr(true),
	}
}

func TestProjectEquityCompRSUReferenceCasesAndParity(t *testing.T) {
	ctx := t.Context()
	grant := f1RSUGrant(t)

	t.Run("F1a_under_withheld_24_to_32", func(t *testing.T) {
		req := planning.EquityCompProjectionRequest{
			Grant: &grant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
				PriorSupplementalWages:        equityUSDPtr(t, "0.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:       "rsu_vest",
				TrancheIDs: []string{"t1"},
				VestFMV:    equityPricePtr(t, "210.03"),
			},
		}
		res, err := planning.ProjectEquityComp(ctx, req)
		if err != nil {
			t.Fatalf("ProjectEquityComp F1a: %v", err)
		}
		assertProjectionEnvelope(t, res, "complete", "rsu-acme-2025", "rsu", "rsu_vest")
		if res.GrantRevision != nil {
			t.Fatalf("inline GrantRevision = %v, want nil", res.GrantRevision)
		}
		rsu := res.RSUVest
		if rsu == nil {
			t.Fatal("missing rsuVest payload")
		}
		if rsu.Shares.String() != "250" {
			t.Fatalf("shares = %s, want 250", rsu.Shares.String())
		}
		if len(rsu.Tranches) != 1 || rsu.Tranches[0].TrancheID != "t1" || rsu.Tranches[0].VestDate != "2026-02-15" {
			t.Fatalf("unexpected tranches: %+v", rsu.Tranches)
		}
		assertUSDExact(t, "tranches[0].grossValue", rsu.Tranches[0].GrossValue, "52507.50")
		assertUSDExact(t, "grossVestValue", rsu.GrossVestValue, "52507.50")
		assertUSDExact(t, "ordinaryIncome", rsu.OrdinaryIncome, "52507.50")
		assertUSDExact(t, "federalOrdinaryTax", rsu.FederalOrdinaryTax, "15060.40")
		if rsu.WithholdingMethod != "statutory_supplemental" {
			t.Fatalf("withholdingMethod = %q, want statutory_supplemental", rsu.WithholdingMethod)
		}
		assertUSDExact(t, "federalWithheld", rsu.FederalWithheld, "11551.65")
		assertUSDExact(t, "withholdingGap", rsu.WithholdingGap, "3508.75")
		assertUSDExact(t, "netValueAfterWithheld", rsu.NetValueAfterWithheld, "40955.85")
		assertUSDExact(t, "netAfterTaxValue", rsu.NetAfterTaxValue, "37447.10")
	})

	t.Run("F1b_1M_supplemental_cliff_and_half_cent_rounding", func(t *testing.T) {
		req := planning.EquityCompProjectionRequest{
			Grant: &grant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "980000.00"),
				PriorSupplementalWages:        equityUSDPtr(t, "980000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:       "rsu_vest",
				TrancheIDs: []string{"t1"},
				VestFMV:    equityPricePtr(t, "210.03"),
			},
		}
		res, err := planning.ProjectEquityComp(ctx, req)
		if err != nil {
			t.Fatalf("ProjectEquityComp F1b: %v", err)
		}
		assertProjectionEnvelope(t, res, "complete", "rsu-acme-2025", "rsu", "rsu_vest")
		rsu := res.RSUVest
		assertUSDExact(t, "grossVestValue", rsu.GrossVestValue, "52507.50")
		assertUSDExact(t, "federalOrdinaryTax", rsu.FederalOrdinaryTax, "19427.78")
		assertUSDExact(t, "federalWithheld", rsu.FederalWithheld, "16427.78")
		assertUSDExact(t, "withholdingGap", rsu.WithholdingGap, "3000.00")
		assertUSDExact(t, "netValueAfterWithheld", rsu.NetValueAfterWithheld, "36079.72")
		assertUSDExact(t, "netAfterTaxValue", rsu.NetAfterTaxValue, "33079.72")
	})

	t.Run("F1c_over_withheld_negative_gap", func(t *testing.T) {
		req := planning.EquityCompProjectionRequest{
			Grant: &grant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "30000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:       "rsu_vest",
				TrancheIDs: []string{"t1"},
				VestFMV:    equityPricePtr(t, "40.00"),
			},
		}
		res, err := planning.ProjectEquityComp(ctx, req)
		if err != nil {
			t.Fatalf("ProjectEquityComp F1c: %v", err)
		}
		assertProjectionEnvelope(t, res, "complete", "rsu-acme-2025", "rsu", "rsu_vest")
		rsu := res.RSUVest
		assertUSDExact(t, "grossVestValue", rsu.GrossVestValue, "10000.00")
		assertUSDExact(t, "federalOrdinaryTax", rsu.FederalOrdinaryTax, "1200.00")
		assertUSDExact(t, "federalWithheld", rsu.FederalWithheld, "2200.00")
		assertUSDExact(t, "withholdingGap", rsu.WithholdingGap, "-1000.00")
		assertUSDExact(t, "netValueAfterWithheld", rsu.NetValueAfterWithheld, "7800.00")
		assertUSDExact(t, "netAfterTaxValue", rsu.NetAfterTaxValue, "8800.00")
	})

	t.Run("custom_withholdingRateBps_3000_override", func(t *testing.T) {
		req := planning.EquityCompProjectionRequest{
			Grant: &grant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
				WithholdingRateBps:            intPtr(3000),
			},
			Event: planning.EquityCompEvent{
				Kind:       "rsu_vest",
				TrancheIDs: []string{"t1"},
				VestFMV:    equityPricePtr(t, "210.03"),
			},
		}
		res, err := planning.ProjectEquityComp(ctx, req)
		if err != nil {
			t.Fatalf("ProjectEquityComp override: %v", err)
		}
		rsu := res.RSUVest
		if rsu.WithholdingMethod != "caller_override" {
			t.Fatalf("withholdingMethod = %q, want caller_override", rsu.WithholdingMethod)
		}
		// 30% of $52,507.50 = $15,752.25; ordinary tax = $15,060.40 -> gap = -$691.85.
		assertUSDExact(t, "federalWithheld", rsu.FederalWithheld, "15752.25")
		assertUSDExact(t, "withholdingGap", rsu.WithholdingGap, "-691.85")
		assertUSDExact(t, "netValueAfterWithheld", rsu.NetValueAfterWithheld, "36755.25")
	})

	t.Run("default_multi_tranche_2026_selection_and_shares_override", func(t *testing.T) {
		// Default selection picks t1 + t2 (2026-02-15 and 2026-08-15 = 500 sh) and excludes t3 (2027).
		req := planning.EquityCompProjectionRequest{
			Grant: &grant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "100000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:    "rsu_vest",
				VestFMV: equityPricePtr(t, "100.00"),
			},
		}
		res, err := planning.ProjectEquityComp(ctx, req)
		if err != nil {
			t.Fatalf("ProjectEquityComp default multi-tranche: %v", err)
		}
		rsu := res.RSUVest
		if rsu.Shares.String() != "500" || len(rsu.Tranches) != 2 {
			t.Fatalf("got shares=%s tranches=%+v, want 500 across 2 tranches", rsu.Shares.String(), rsu.Tranches)
		}
		if rsu.Tranches[0].TrancheID != "t1" || rsu.Tranches[1].TrancheID != "t2" {
			t.Fatalf("tranches order = %+v, want [t1, t2]", rsu.Tranches)
		}
		// $50,000.00 stacked above $100,000.00: $5,700@22% ($1,254.00) + $44,300@24% ($10,632.00) = $11,886.00.
		assertUSDExact(t, "grossVestValue", rsu.GrossVestValue, "50000.00")
		assertUSDExact(t, "federalOrdinaryTax", rsu.FederalOrdinaryTax, "11886.00")
		assertUSDExact(t, "federalWithheld", rsu.FederalWithheld, "11000.00")
		assertUSDExact(t, "withholdingGap", rsu.WithholdingGap, "886.00")

		// Explicit trancheIds in reverse order still sort ascending by vestDate, trancheId.
		reqRev := req
		reqRev.Event.TrancheIDs = []string{"t2", "t1"}
		resRev, err := planning.ProjectEquityComp(ctx, reqRev)
		if err != nil {
			t.Fatalf("ProjectEquityComp reversed trancheIds: %v", err)
		}
		if !reflect.DeepEqual(resRev, res) {
			t.Fatalf("reversed trancheIds mismatch:\ngot:  %+v\nwant: %+v", resRev, res)
		}

		// Explicit shares override (500 sh) matches dollar math with single unlabelled tranche row.
		reqShares := req
		reqShares.Event.Shares = equitySharePtr(planning.WholeShares(500))
		resShares, err := planning.ProjectEquityComp(ctx, reqShares)
		if err != nil {
			t.Fatalf("ProjectEquityComp shares override: %v", err)
		}
		if len(resShares.RSUVest.Tranches) != 1 || resShares.RSUVest.Tranches[0].TrancheID != "" || resShares.RSUVest.Tranches[0].VestDate != "" {
			t.Fatalf("shares override tranches = %+v, want single unlabelled tranche", resShares.RSUVest.Tranches)
		}
		assertUSDExact(t, "shares override withholdingGap", resShares.RSUVest.WithholdingGap, "886.00")
	})

	t.Run("inline_vs_saved_parity_and_zero_mutations", func(t *testing.T) {
		for _, backend := range []string{"memory", "sqlite"} {
			t.Run(backend, func(t *testing.T) {
				var h *planning.Household
				var err error
				if backend == "memory" {
					h, err = planning.WithStore(memory.New())
				} else {
					requireSQLite(t)
					h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "eq.sqlite"))
				}
				if err != nil {
					t.Fatal(err)
				}
				defer h.Close()

				saved, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: grant})
				if err != nil {
					t.Fatalf("SaveEquityGrant: %v", err)
				}
				summaryBefore, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatalf("StateSummary before: %v", err)
				}

				tc := planning.EquityCompTaxContext{
					TaxYear:                       2026,
					FilingStatus:                  "single",
					BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
				}
				ev := planning.EquityCompEvent{
					Kind:       "rsu_vest",
					TrancheIDs: []string{"t1"},
					VestFMV:    equityPricePtr(t, "210.03"),
				}
				inlineRes, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
					Grant:      &grant,
					TaxContext: tc,
					Event:      ev,
				})
				if err != nil {
					t.Fatalf("inline ProjectEquityComp: %v", err)
				}
				savedRes, err := h.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
					GrantID:    saved.Grant.ID,
					TaxContext: tc,
					Event:      ev,
				})
				if err != nil {
					t.Fatalf("saved ProjectEquityComp: %v", err)
				}
				if savedRes.GrantRevision == nil || *savedRes.GrantRevision != saved.Revision {
					t.Fatalf("saved GrantRevision = %v, want %s", savedRes.GrantRevision, saved.Revision)
				}
				// Differ ONLY by GrantRevision.
				savedNoRev := savedRes
				savedNoRev.GrantRevision = nil
				if !reflect.DeepEqual(savedNoRev, inlineRes) {
					t.Fatalf("saved vs inline mismatch:\nsaved:  %+v\ninline: %+v", savedNoRev, inlineRes)
				}

				// Second call and check zero mutations on grant revision and household state.
				if _, err := h.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
					GrantID:    saved.Grant.ID,
					TaxContext: tc,
					Event:      ev,
				}); err != nil {
					t.Fatalf("second saved ProjectEquityComp: %v", err)
				}
				afterGrant, err := h.GetEquityGrant(ctx, saved.Grant.ID)
				if err != nil {
					t.Fatalf("GetEquityGrant after: %v", err)
				}
				if !reflect.DeepEqual(afterGrant, saved) {
					t.Fatalf("grant mutated during projection: got %+v want %+v", afterGrant, saved)
				}
				summaryAfter, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatalf("StateSummary after: %v", err)
				}
				if !reflect.DeepEqual(summaryAfter, summaryBefore) {
					t.Fatalf("household state mutated: before=%+v after=%+v", summaryBefore, summaryAfter)
				}
			})
		}
	})
}

func TestProjectEquityCompISOAMTAndQualifyingSale(t *testing.T) {
	ctx := t.Context()
	grant := f2ISOGrant(t)

	t.Run("F2a_26pct_AMT_baseline", func(t *testing.T) {
		res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant: &grant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:         "iso_exercise_hold",
				Shares:       equitySharePtr(planning.WholeShares(1000)),
				ExerciseDate: "2026-04-01",
				ExerciseFMV:  equityPricePtr(t, "50.00"),
			},
		})
		if err != nil {
			t.Fatalf("ProjectEquityComp F2a: %v", err)
		}
		assertProjectionEnvelope(t, res, "complete", "iso-acme-2024", "iso", "iso_exercise_hold")
		iso := res.ISOExerciseHold
		assertUSDExact(t, "exerciseCost", iso.ExerciseCost, "10000.00")
		assertUSDExact(t, "exerciseValue", iso.ExerciseValue, "50000.00")
		assertUSDExact(t, "amtPreferenceSpread", iso.AMTPreferenceSpread, "40000.00")
		assertUSDExact(t, "standardDeductionAddback", iso.StandardDeductionAddback, "16100.00")
		assertUSDExact(t, "amti", iso.AMTI, "206100.00")
		assertUSDExact(t, "amtExemption", iso.AMTExemption, "90100.00")
		assertUSDExact(t, "amtTaxableExcess", iso.AMTTaxableExcess, "116000.00")
		assertUSDExact(t, "tentativeMinimumTax", iso.TentativeMinimumTax, "30160.00")
		assertUSDExact(t, "regularTax", iso.RegularTax, "28598.00")
		assertUSDExact(t, "baselineAmt", iso.BaselineAMT, "0.00")
		assertUSDExact(t, "amtOwed", iso.AMTOwed, "1562.00")
		assertUSDExact(t, "incrementalAmt", iso.IncrementalAMT, "1562.00")
		assertUSDExact(t, "totalCashOutlay", iso.TotalCashOutlay, "11562.00")
	})

	t.Run("F2b_single_OBBBA_50pct_phaseout_and_28pct_tier", func(t *testing.T) {
		res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant: &grant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "250000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:         "iso_exercise_hold",
				Shares:       equitySharePtr(planning.WholeShares(4000)),
				ExerciseDate: "2026-04-01",
				ExerciseFMV:  equityPricePtr(t, "85.00"),
			},
		})
		if err != nil {
			t.Fatalf("ProjectEquityComp F2b-single: %v", err)
		}
		iso := res.ISOExerciseHold
		assertUSDExact(t, "amtPreferenceSpread", iso.AMTPreferenceSpread, "300000.00")
		assertUSDExact(t, "amti", iso.AMTI, "566100.00")
		assertUSDExact(t, "amtExemption", iso.AMTExemption, "57050.00")
		assertUSDExact(t, "amtTaxableExcess", iso.AMTTaxableExcess, "509050.00")
		assertUSDExact(t, "tentativeMinimumTax", iso.TentativeMinimumTax, "137644.00")
		assertUSDExact(t, "regularTax", iso.RegularTax, "56456.00")
		assertUSDExact(t, "amtOwed", iso.AMTOwed, "81188.00")
		assertUSDExact(t, "incrementalAmt", iso.IncrementalAMT, "81188.00")
		assertUSDExact(t, "totalCashOutlay", iso.TotalCashOutlay, "121188.00")
	})

	t.Run("F2b_mfj_no_phaseout", func(t *testing.T) {
		res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant: &grant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "married_joint",
				BaselineOrdinaryTaxableIncome: usd(t, "250000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:         "iso_exercise_hold",
				Shares:       equitySharePtr(planning.WholeShares(4000)),
				ExerciseDate: "2026-04-01",
				ExerciseFMV:  equityPricePtr(t, "85.00"),
			},
		})
		if err != nil {
			t.Fatalf("ProjectEquityComp F2b-mfj: %v", err)
		}
		iso := res.ISOExerciseHold
		assertUSDExact(t, "standardDeductionAddback", iso.StandardDeductionAddback, "32200.00")
		assertUSDExact(t, "amti", iso.AMTI, "582200.00")
		assertUSDExact(t, "amtExemption", iso.AMTExemption, "140200.00")
		assertUSDExact(t, "amtTaxableExcess", iso.AMTTaxableExcess, "442000.00")
		assertUSDExact(t, "tentativeMinimumTax", iso.TentativeMinimumTax, "118870.00")
		assertUSDExact(t, "regularTax", iso.RegularTax, "45196.00")
		assertUSDExact(t, "amtOwed", iso.AMTOwed, "73674.00")
		assertUSDExact(t, "totalCashOutlay", iso.TotalCashOutlay, "113674.00")
	})

	t.Run("head_of_household_ISO_AMT", func(t *testing.T) {
		res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant: &grant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "head_of_household",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:         "iso_exercise_hold",
				Shares:       equitySharePtr(planning.WholeShares(1000)),
				ExerciseDate: "2026-04-01",
				ExerciseFMV:  equityPricePtr(t, "50.00"),
			},
		})
		if err != nil {
			t.Fatalf("ProjectEquityComp HoH ISO: %v", err)
		}
		iso := res.ISOExerciseHold
		// HoH 2026 std ded = $24,150; AMTI = $150,000 + $24,150 + $40,000 = $214,150; exemption = $90,100;
		// excess = $124,050; TMT = 26% * $124,050 = $32,253.00.
		// HoH reg tax on $150,000: 17700*10% + 49750*12% + 38250*22% + 44300*24% = 1770 + 5970 + 8415 + 10632 = $26,787.00.
		// Baseline AMTI = $174,150 -> excess $84,050 -> TMT $21,853.00 < $26,787.00 -> baselineAmt $0.00.
		// AMT owed = $32,253.00 - $26,787.00 = $5,466.00.
		assertUSDExact(t, "standardDeductionAddback", iso.StandardDeductionAddback, "24150.00")
		assertUSDExact(t, "amti", iso.AMTI, "214150.00")
		assertUSDExact(t, "amtExemption", iso.AMTExemption, "90100.00")
		assertUSDExact(t, "tentativeMinimumTax", iso.TentativeMinimumTax, "32253.00")
		assertUSDExact(t, "regularTax", iso.RegularTax, "26787.00")
		assertUSDExact(t, "amtOwed", iso.AMTOwed, "5466.00")
		assertUSDExact(t, "totalCashOutlay", iso.TotalCashOutlay, "15466.00")
	})

	t.Run("underwater_ISO_zero_spread", func(t *testing.T) {
		res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant: &grant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:         "iso_exercise_hold",
				Shares:       equitySharePtr(planning.WholeShares(1000)),
				ExerciseDate: "2026-04-01",
				ExerciseFMV:  equityPricePtr(t, "7.50"),
			},
		})
		if err != nil {
			t.Fatalf("ProjectEquityComp underwater ISO: %v", err)
		}
		iso := res.ISOExerciseHold
		assertUSDExact(t, "exerciseCost", iso.ExerciseCost, "10000.00")
		assertUSDExact(t, "exerciseValue", iso.ExerciseValue, "7500.00")
		assertUSDExact(t, "amtPreferenceSpread", iso.AMTPreferenceSpread, "0.00")
		assertUSDExact(t, "incrementalAmt", iso.IncrementalAMT, "0.00")
		assertUSDExact(t, "totalCashOutlay", iso.TotalCashOutlay, "10000.00")
	})

	t.Run("F2c_qualifying_sale_vs_exact_anniversary_disqualifying", func(t *testing.T) {
		baseReq := planning.EquityCompProjectionRequest{
			Grant: &grant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
				BaselineMAGI:                  equityUSDPtr(t, "166100.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:         "iso_qualifying_sale",
				Shares:       equitySharePtr(planning.WholeShares(1000)),
				ExerciseDate: "2025-03-01",
				SaleDate:     "2026-03-01",
				SaleFMV:      equityPricePtr(t, "100.00"),
			},
		}

		// Exact anniversary 2026-03-01 is disqualifying -> status unsupported.
		disqRes, err := planning.ProjectEquityComp(ctx, baseReq)
		if err != nil {
			t.Fatalf("ProjectEquityComp F2c disqualifying: %v", err)
		}
		assertProjectionEnvelope(t, disqRes, "unsupported", "iso-acme-2024", "iso", "iso_qualifying_sale")
		if len(disqRes.Issues) != 1 || disqRes.Issues[0].Code != "iso_disqualifying_disposition" || disqRes.Issues[0].Pointer != "/event/saleDate" {
			t.Fatalf("unexpected disqualifying issues: %+v", disqRes.Issues)
		}

		// One day later (2026-03-02) is qualifying.
		qualReq := baseReq
		qualReq.Event.SaleDate = "2026-03-02"
		qualRes, err := planning.ProjectEquityComp(ctx, qualReq)
		if err != nil {
			t.Fatalf("ProjectEquityComp F2c qualifying: %v", err)
		}
		assertProjectionEnvelope(t, qualRes, "complete", "iso-acme-2024", "iso", "iso_qualifying_sale")
		qs := qualRes.ISOQualSale
		assertUSDExact(t, "grossProceeds", qs.GrossProceeds, "100000.00")
		assertUSDExact(t, "regularCostBasis", qs.RegularCostBasis, "10000.00")
		assertUSDExact(t, "longTermCapitalGain", qs.LongTermCapitalGain, "90000.00")
		assertUSDExact(t, "federalCapitalGainsTax", qs.FederalCapitalGainsTax, "13500.00")
		assertUSDExact(t, "niitTax", qs.NIITTax, "2131.80")
		assertUSDExact(t, "totalFederalTax", qs.TotalFederalTax, "15631.80")
		assertUSDExact(t, "netSaleProceeds", qs.NetSaleProceeds, "84368.20")

		// 2-year grant holding met (2026-06-01 > 2026-03-01), but 1-year exercise holding NOT met (exercised 2025-06-01 -> exact anniversary 2026-06-01).
		exAnnivReq := baseReq
		exAnnivReq.Event.ExerciseDate = "2025-06-01"
		exAnnivReq.Event.SaleDate = "2026-06-01"
		exAnnivRes, err := planning.ProjectEquityComp(ctx, exAnnivReq)
		if err != nil {
			t.Fatalf("ProjectEquityComp F2c exercise-anniversary disqualifying: %v", err)
		}
		assertProjectionEnvelope(t, exAnnivRes, "unsupported", "iso-acme-2024", "iso", "iso_qualifying_sale")
		if len(exAnnivRes.Issues) != 1 || exAnnivRes.Issues[0].Code != "iso_disqualifying_disposition" {
			t.Fatalf("expected iso_disqualifying_disposition, got %+v", exAnnivRes.Issues)
		}
	})
}

func TestProjectEquityCompESPPReferenceCasesAndLeapYear(t *testing.T) {
	ctx := t.Context()
	grant := f3ESPPGrant(t)
	tc := planning.EquityCompTaxContext{
		TaxYear:                       2026,
		FilingStatus:                  "single",
		BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
		BaselineMAGI:                  equityUSDPtr(t, "196100.00"),
	}

	t.Run("F3a_qualifying_profit_2yr_plus_1d", func(t *testing.T) {
		res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant:      &grant,
			TaxContext: tc,
			Event: planning.EquityCompEvent{
				Kind:     "espp_sale",
				SaleDate: "2026-05-02",
				SaleFMV:  equityPricePtr(t, "140.00"),
			},
		})
		if err != nil {
			t.Fatalf("ProjectEquityComp F3a: %v", err)
		}
		assertProjectionEnvelope(t, res, "complete", "espp-acme-2024h1", "espp", "espp_sale")
		e := res.ESPPSale
		if e.Shares.String() != "117.647059" {
			t.Fatalf("shares = %s, want 117.647059", e.Shares.String())
		}
		if e.Disposition != "qualifying" || e.CapitalGainTerm != "long_term" {
			t.Fatalf("disposition/term = (%q,%q), want (qualifying, long_term)", e.Disposition, e.CapitalGainTerm)
		}
		assertUSDExact(t, "grossProceeds", e.GrossProceeds, "16470.59")
		assertUSDExact(t, "totalPurchaseCost", e.TotalPurchaseCost, "10000.00")
		assertUSDExact(t, "statutoryOfferingDiscount", e.StatutoryOfferingDiscount, "1764.71")
		assertUSDExact(t, "ordinaryIncome", e.OrdinaryIncome, "1764.71")
		assertUSDExact(t, "adjustedCostBasis", e.AdjustedCostBasis, "11764.71")
		assertUSDExact(t, "capitalGain", e.CapitalGain, "4705.88")
		assertUSDExact(t, "federalOrdinaryTax", e.FederalOrdinaryTax, "423.53")
		assertUSDExact(t, "federalCapitalGainsTax", e.FederalCapitalGainsTax, "705.88")
		assertUSDExact(t, "niitTax", e.NIITTax, "97.68")
		assertUSDExact(t, "totalFederalTax", e.TotalFederalTax, "1227.09")
		assertUSDExact(t, "netSaleProceeds", e.NetSaleProceeds, "15243.50")
	})

	t.Run("F3b_disqualifying_LT_profit_on_exact_2yr_anniversary", func(t *testing.T) {
		res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant:      &grant,
			TaxContext: tc,
			Event: planning.EquityCompEvent{
				Kind:     "espp_sale",
				SaleDate: "2026-05-01",
				SaleFMV:  equityPricePtr(t, "140.00"),
			},
		})
		if err != nil {
			t.Fatalf("ProjectEquityComp F3b: %v", err)
		}
		e := res.ESPPSale
		if e.Disposition != "disqualifying" || e.CapitalGainTerm != "long_term" {
			t.Fatalf("disposition/term = (%q,%q), want (disqualifying, long_term)", e.Disposition, e.CapitalGainTerm)
		}
		assertUSDExact(t, "ordinaryIncome", e.OrdinaryIncome, "4117.65")
		assertUSDExact(t, "adjustedCostBasis", e.AdjustedCostBasis, "14117.65")
		assertUSDExact(t, "capitalGain", e.CapitalGain, "2352.94")
		assertUSDExact(t, "federalOrdinaryTax", e.FederalOrdinaryTax, "988.24")
		assertUSDExact(t, "federalCapitalGainsTax", e.FederalCapitalGainsTax, "352.94")
		assertUSDExact(t, "niitTax", e.NIITTax, "89.41")
		assertUSDExact(t, "totalFederalTax", e.TotalFederalTax, "1430.59")
		assertUSDExact(t, "netSaleProceeds", e.NetSaleProceeds, "15040.00")
	})

	t.Run("F3c_disq_disqualifying_loss", func(t *testing.T) {
		res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant:      &grant,
			TaxContext: tc,
			Event: planning.EquityCompEvent{
				Kind:     "espp_sale",
				SaleDate: "2026-05-01",
				SaleFMV:  equityPricePtr(t, "75.00"),
			},
		})
		if err != nil {
			t.Fatalf("ProjectEquityComp F3c-disq: %v", err)
		}
		e := res.ESPPSale
		if e.Disposition != "disqualifying" || e.CapitalGainTerm != "long_term" {
			t.Fatalf("disposition/term = (%q,%q), want (disqualifying, long_term)", e.Disposition, e.CapitalGainTerm)
		}
		assertUSDExact(t, "grossProceeds", e.GrossProceeds, "8823.53")
		assertUSDExact(t, "ordinaryIncome", e.OrdinaryIncome, "4117.65")
		assertUSDExact(t, "adjustedCostBasis", e.AdjustedCostBasis, "14117.65")
		assertUSDExact(t, "capitalGain", e.CapitalGain, "-5294.12")
		assertUSDExact(t, "federalOrdinaryTax", e.FederalOrdinaryTax, "988.24")
		assertUSDExact(t, "federalCapitalGainsTax", e.FederalCapitalGainsTax, "0.00")
		assertUSDExact(t, "niitTax", e.NIITTax, "0.00")
		assertUSDExact(t, "totalFederalTax", e.TotalFederalTax, "988.24")
		assertUSDExact(t, "netSaleProceeds", e.NetSaleProceeds, "7835.29")
	})

	t.Run("F3c_qual_qualifying_loss", func(t *testing.T) {
		res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant:      &grant,
			TaxContext: tc,
			Event: planning.EquityCompEvent{
				Kind:     "espp_sale",
				SaleDate: "2026-05-02",
				SaleFMV:  equityPricePtr(t, "75.00"),
			},
		})
		if err != nil {
			t.Fatalf("ProjectEquityComp F3c-qual: %v", err)
		}
		e := res.ESPPSale
		if e.Disposition != "qualifying" || e.CapitalGainTerm != "long_term" {
			t.Fatalf("disposition/term = (%q,%q), want (qualifying, long_term)", e.Disposition, e.CapitalGainTerm)
		}
		assertUSDExact(t, "grossProceeds", e.GrossProceeds, "8823.53")
		assertUSDExact(t, "ordinaryIncome", e.OrdinaryIncome, "0.00")
		assertUSDExact(t, "adjustedCostBasis", e.AdjustedCostBasis, "10000.00")
		assertUSDExact(t, "capitalGain", e.CapitalGain, "-1176.47")
		assertUSDExact(t, "totalFederalTax", e.TotalFederalTax, "0.00")
		assertUSDExact(t, "netSaleProceeds", e.NetSaleProceeds, "8823.53")
	})

	t.Run("F3d_disqualifying_short_term_profit_no_double_rounding", func(t *testing.T) {
		stGrant := grant
		stGrant.PurchaseDate = "2025-11-01"
		res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant:      &stGrant,
			TaxContext: tc,
			Event: planning.EquityCompEvent{
				Kind:     "espp_sale",
				SaleDate: "2026-05-01",
				SaleFMV:  equityPricePtr(t, "140.00"),
			},
		})
		if err != nil {
			t.Fatalf("ProjectEquityComp F3d: %v", err)
		}
		e := res.ESPPSale
		if e.Disposition != "disqualifying" || e.CapitalGainTerm != "short_term" {
			t.Fatalf("disposition/term = (%q,%q), want (disqualifying, short_term)", e.Disposition, e.CapitalGainTerm)
		}
		assertUSDExact(t, "ordinaryIncome", e.OrdinaryIncome, "4117.65")
		assertUSDExact(t, "capitalGain", e.CapitalGain, "2352.94")
		assertUSDExact(t, "federalOrdinaryTax", e.FederalOrdinaryTax, "988.24")
		assertUSDExact(t, "federalCapitalGainsTax", e.FederalCapitalGainsTax, "564.70")
		assertUSDExact(t, "niitTax", e.NIITTax, "89.41")
		assertUSDExact(t, "totalFederalTax", e.TotalFederalTax, "1642.35")
		assertUSDExact(t, "netSaleProceeds", e.NetSaleProceeds, "14828.24")
	})

	t.Run("leap_year_Feb_29_anniversary_Rev_Rul_66_5", func(t *testing.T) {
		leapGrant := grant
		leapGrant.GrantDate = "2024-02-29"
		leapGrant.PurchaseDate = "2024-08-31"

		disqRes, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant:      &leapGrant,
			TaxContext: tc,
			Event: planning.EquityCompEvent{
				Kind:     "espp_sale",
				SaleDate: "2026-02-28",
				SaleFMV:  equityPricePtr(t, "140.00"),
			},
		})
		if err != nil {
			t.Fatalf("leap-year 2026-02-28: %v", err)
		}
		if disqRes.ESPPSale.Disposition != "disqualifying" {
			t.Fatalf("2026-02-28 disposition = %q, want disqualifying", disqRes.ESPPSale.Disposition)
		}

		qualRes, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant:      &leapGrant,
			TaxContext: tc,
			Event: planning.EquityCompEvent{
				Kind:     "espp_sale",
				SaleDate: "2026-03-01",
				SaleFMV:  equityPricePtr(t, "140.00"),
			},
		})
		if err != nil {
			t.Fatalf("leap-year 2026-03-01: %v", err)
		}
		if qualRes.ESPPSale.Disposition != "qualifying" {
			t.Fatalf("2026-03-01 disposition = %q, want qualifying", qualRes.ESPPSale.Disposition)
		}
	})

	t.Run("fractional_ShareQuantity_SQLite_and_JSON_roundtrip", func(t *testing.T) {
		requireSQLite(t)
		h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "espp.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		saved, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: grant})
		if err != nil {
			t.Fatalf("SaveEquityGrant ESPP: %v", err)
		}
		reqJSON, err := json.Marshal(planning.EquityCompProjectionRequest{
			GrantID:    saved.Grant.ID,
			TaxContext: tc,
			Event: planning.EquityCompEvent{
				Kind:     "espp_sale",
				SaleDate: "2026-05-02",
				SaleFMV:  equityPricePtr(t, "140.00"),
			},
		})
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		var decoded planning.EquityCompProjectionRequest
		if err := json.Unmarshal(reqJSON, &decoded); err != nil {
			t.Fatalf("unmarshal request: %v", err)
		}
		res, err := h.ProjectEquityComp(ctx, decoded)
		if err != nil {
			t.Fatalf("saved ESPP projection: %v", err)
		}
		if res.ESPPSale.Shares.String() != "117.647059" {
			t.Fatalf("SQLite round-trip shares = %s, want 117.647059", res.ESPPSale.Shares.String())
		}
		assertUSDExact(t, "SQLite F3a totalFederalTax", res.ESPPSale.TotalFederalTax, "1227.09")
		assertUSDExact(t, "SQLite F3a netSaleProceeds", res.ESPPSale.NetSaleProceeds, "15243.50")

		// Archived grant remains readable for read-only historical projection with updated revision.
		archived, err := h.ArchiveEquityGrant(ctx, saved.Grant.ID, saved.Revision)
		if err != nil {
			t.Fatalf("ArchiveEquityGrant: %v", err)
		}
		archRes, err := h.ProjectEquityComp(ctx, decoded)
		if err != nil {
			t.Fatalf("archived ESPP projection: %v", err)
		}
		if archRes.GrantRevision == nil || *archRes.GrantRevision != archived.Revision {
			t.Fatalf("archived GrantRevision = %v, want %s", archRes.GrantRevision, archived.Revision)
		}
		assertUSDExact(t, "archived F3a totalFederalTax", archRes.ESPPSale.TotalFederalTax, "1227.09")
	})

	t.Run("ESPP_qualifying_gain_capped_below_statutory_discount_and_partial_shares", func(t *testing.T) {
		// Sale at $95.00/sh for 50 shares: cost=$4,250.00, proceeds=$4,750.00, actualGain=$500.00 < statutoryDiscount ($750.00).
		// IRC §423(c): ordinaryIncome = min($500.00, $750.00) = $500.00, capitalGain = $0.00 -> baselineMagi not required.
		res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant: &grant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:     "espp_sale",
				Shares:   equitySharePtr(planning.WholeShares(50)),
				SaleDate: "2026-05-02",
				SaleFMV:  equityPricePtr(t, "95.00"),
			},
		})
		if err != nil {
			t.Fatalf("ESPP capped qualifying gain: %v", err)
		}
		e := res.ESPPSale
		if e.Disposition != "qualifying" || e.Shares.String() != "50" {
			t.Fatalf("got disposition=%q shares=%s", e.Disposition, e.Shares.String())
		}
		assertUSDExact(t, "statutoryOfferingDiscount", e.StatutoryOfferingDiscount, "750.00")
		assertUSDExact(t, "ordinaryIncome", e.OrdinaryIncome, "500.00")
		assertUSDExact(t, "capitalGain", e.CapitalGain, "0.00")
		assertUSDExact(t, "federalOrdinaryTax", e.FederalOrdinaryTax, "120.00")
		assertUSDExact(t, "federalCapitalGainsTax", e.FederalCapitalGainsTax, "0.00")
		assertUSDExact(t, "niitTax", e.NIITTax, "0.00")
		assertUSDExact(t, "netSaleProceeds", e.NetSaleProceeds, "4630.00")
	})
}

func TestProjectEquityCompFailClosedBoundariesAC6(t *testing.T) {
	ctx := t.Context()
	rsuGrant := f1RSUGrant(t)
	isoGrant := f2ISOGrant(t)
	esppGrant := f3ESPPGrant(t)

	t.Run("unsupported_tax_year_2025_and_2027", func(t *testing.T) {
		for _, yr := range []int{2025, 2027} {
			res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
				Grant: &rsuGrant,
				TaxContext: planning.EquityCompTaxContext{
					TaxYear:                       yr,
					FilingStatus:                  "single",
					BaselineOrdinaryTaxableIncome: usd(t, "100000.00"),
				},
				Event: planning.EquityCompEvent{
					Kind:    "rsu_vest",
					Shares:  equitySharePtr(planning.WholeShares(100)),
					VestFMV: equityPricePtr(t, "50.00"),
				},
			})
			if err != nil {
				t.Fatalf("taxYear %d err: %v", yr, err)
			}
			assertProjectionEnvelope(t, res, "unsupported", rsuGrant.ID, "rsu", "rsu_vest")
			if len(res.Issues) != 1 || res.Issues[0].Code != "unsupported_tax_year" || res.Issues[0].Pointer != "/taxContext/taxYear" {
				t.Fatalf("taxYear %d issues = %+v", yr, res.Issues)
			}
		}
	})

	t.Run("unsupported_married_separate", func(t *testing.T) {
		res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant: &rsuGrant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "married_separate",
				BaselineOrdinaryTaxableIncome: usd(t, "100000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:       "rsu_vest",
				TrancheIDs: []string{"t1"},
				VestFMV:    equityPricePtr(t, "100.00"),
			},
		})
		if err != nil {
			t.Fatalf("married_separate err: %v", err)
		}
		assertProjectionEnvelope(t, res, "unsupported", rsuGrant.ID, "rsu", "rsu_vest")
		if len(res.Issues) != 1 || res.Issues[0].Code != "unsupported_filing_status" || res.Issues[0].Pointer != "/taxContext/filingStatus" {
			t.Fatalf("married_separate issues = %+v", res.Issues)
		}
	})

	t.Run("unsupported_requiredTaxTreatments", func(t *testing.T) {
		for _, excl := range wantEquityCompExclusions {
			res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
				Grant: &rsuGrant,
				TaxContext: planning.EquityCompTaxContext{
					TaxYear:                       2026,
					FilingStatus:                  "single",
					BaselineOrdinaryTaxableIncome: usd(t, "100000.00"),
				},
				Event: planning.EquityCompEvent{
					Kind:       "rsu_vest",
					TrancheIDs: []string{"t1"},
					VestFMV:    equityPricePtr(t, "100.00"),
				},
				RequiredTaxTreatments: []string{excl},
			})
			if err != nil {
				t.Fatalf("requiredTaxTreatments %q err: %v", excl, err)
			}
			assertProjectionEnvelope(t, res, "unsupported", rsuGrant.ID, "rsu", "rsu_vest")
			if len(res.Issues) != 1 || res.Issues[0].Code != "unsupported_tax_treatment" || res.Issues[0].Pointer != "/requiredTaxTreatments/0" {
				t.Fatalf("requiredTaxTreatments %q issues = %+v", excl, res.Issues)
			}
		}
	})

	t.Run("insufficient_input_missing_baselineMagi_when_capitalGain_positive", func(t *testing.T) {
		// ISO qualifying sale with positive LTCG and omitted baselineMagi.
		isoRes, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant: &isoGrant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:         "iso_qualifying_sale",
				Shares:       equitySharePtr(planning.WholeShares(1000)),
				ExerciseDate: "2025-03-01",
				SaleDate:     "2026-03-02",
				SaleFMV:      equityPricePtr(t, "100.00"),
			},
		})
		if err != nil {
			t.Fatalf("ISO missing MAGI err: %v", err)
		}
		assertProjectionEnvelope(t, isoRes, "insufficient_input", isoGrant.ID, "iso", "iso_qualifying_sale")
		if len(isoRes.Issues) != 1 || isoRes.Issues[0].Code != "missing_baseline_magi" || isoRes.Issues[0].Pointer != "/taxContext/baselineMagi" {
			t.Fatalf("ISO missing MAGI issues = %+v", isoRes.Issues)
		}

		// ESPP sale with positive capital gain and omitted baselineMagi.
		esppRes, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant: &esppGrant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:     "espp_sale",
				SaleDate: "2026-05-02",
				SaleFMV:  equityPricePtr(t, "140.00"),
			},
		})
		if err != nil {
			t.Fatalf("ESPP missing MAGI err: %v", err)
		}
		assertProjectionEnvelope(t, esppRes, "insufficient_input", esppGrant.ID, "espp", "espp_sale")
		if len(esppRes.Issues) != 1 || esppRes.Issues[0].Code != "missing_baseline_magi" || esppRes.Issues[0].Pointer != "/taxContext/baselineMagi" {
			t.Fatalf("ESPP missing MAGI issues = %+v", esppRes.Issues)
		}
	})

	t.Run("omitted_baselineMagi_completes_when_capitalGain_nonpositive", func(t *testing.T) {
		// ISO qualifying sale at a loss ($8 < $10 strike).
		isoLossRes, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant: &isoGrant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:         "iso_qualifying_sale",
				Shares:       equitySharePtr(planning.WholeShares(1000)),
				ExerciseDate: "2025-03-01",
				SaleDate:     "2026-03-02",
				SaleFMV:      equityPricePtr(t, "8.00"),
			},
		})
		if err != nil {
			t.Fatalf("ISO loss without MAGI err: %v", err)
		}
		assertProjectionEnvelope(t, isoLossRes, "complete", isoGrant.ID, "iso", "iso_qualifying_sale")
		assertUSDExact(t, "longTermCapitalGain", isoLossRes.ISOQualSale.LongTermCapitalGain, "-2000.00")
		assertUSDExact(t, "niitTax", isoLossRes.ISOQualSale.NIITTax, "0.00")
		assertUSDExact(t, "netSaleProceeds", isoLossRes.ISOQualSale.NetSaleProceeds, "8000.00")

		// ESPP disqualifying loss (F3c-disq) without baselineMagi completes with niitTax $0.00.
		esppLossRes, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant: &esppGrant,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:     "espp_sale",
				SaleDate: "2026-05-01",
				SaleFMV:  equityPricePtr(t, "75.00"),
			},
		})
		if err != nil {
			t.Fatalf("ESPP loss without MAGI err: %v", err)
		}
		assertProjectionEnvelope(t, esppLossRes, "complete", esppGrant.ID, "espp", "espp_sale")
		assertUSDExact(t, "niitTax", esppLossRes.ESPPSale.NIITTax, "0.00")
		assertUSDExact(t, "totalFederalTax", esppLossRes.ESPPSale.TotalFederalTax, "988.24")
	})

	t.Run("insufficient_input_zero_2026_RSU_tranches", func(t *testing.T) {
		futureRSU := rsuGrant
		futureRSU.VestingSchedule = []planning.EquityVestTranche{
			{ID: "t3", VestDate: "2027-02-15", Shares: planning.WholeShares(500)},
		}
		res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
			Grant: &futureRSU,
			TaxContext: planning.EquityCompTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "100000.00"),
			},
			Event: planning.EquityCompEvent{
				Kind:    "rsu_vest",
				VestFMV: equityPricePtr(t, "100.00"),
			},
		})
		if err != nil {
			t.Fatalf("zero 2026 RSU tranches err: %v", err)
		}
		assertProjectionEnvelope(t, res, "insufficient_input", futureRSU.ID, "rsu", "rsu_vest")
		if len(res.Issues) != 1 || res.Issues[0].Code != "no_vesting_tranches_in_tax_year" || res.Issues[0].Pointer != "/event" {
			t.Fatalf("zero 2026 tranches issues = %+v", res.Issues)
		}
	})
}

func TestProjectEquityCompInvalidInputsAndOverflowAC7(t *testing.T) {
	ctx := t.Context()
	rsuGrant := f1RSUGrant(t)
	isoGrant := f2ISOGrant(t)
	esppGrant := f3ESPPGrant(t)

	// 1. Strict JSON decoding errors with RFC 6901 pointers.
	jsonCases := []struct {
		name    string
		payload string
		wantPtr string
	}{
		{
			name:    "unknown_top_level_field",
			payload: `{"grantId":"rsu-acme-2025","extra":true,"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"100000.00"}},"event":{"kind":"rsu_vest","vestFmv":{"currency":"USD","amount":"100.00"}}}`,
			wantPtr: "/extra",
		},
		{
			name:    "unknown_taxContext_field",
			payload: `{"grantId":"rsu-acme-2025","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"100000.00"},"state":"CA"},"event":{"kind":"rsu_vest","vestFmv":{"currency":"USD","amount":"100.00"}}}`,
			wantPtr: "/taxContext/state",
		},
		{
			name:    "unknown_event_field",
			payload: `{"grantId":"rsu-acme-2025","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"100000.00"}},"event":{"kind":"rsu_vest","vestFmv":{"currency":"USD","amount":"100.00"},"bogus":1}}`,
			wantPtr: "/event/bogus",
		},
		{
			name:    "null_optional_field",
			payload: `{"grantId":"rsu-acme-2025","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"100000.00"},"baselineMagi":null},"event":{"kind":"rsu_vest","vestFmv":{"currency":"USD","amount":"100.00"}}}`,
			wantPtr: "/taxContext/baselineMagi",
		},
		{
			name:    "explicit_blank_grantId",
			payload: `{"grantId":"","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"100000.00"}},"event":{"kind":"rsu_vest","vestFmv":{"currency":"USD","amount":"100.00"}}}`,
			wantPtr: "/grantId",
		},
		{
			name:    "explicit_blank_saleDate",
			payload: `{"grantId":"espp-acme-2024h1","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"100000.00"}},"event":{"kind":"espp_sale","saleDate":"","saleFmv":{"currency":"USD","amount":"140.00"}}}`,
			wantPtr: "/event/saleDate",
		},
		{
			name:    "explicit_blank_exerciseDate",
			payload: `{"grantId":"iso-acme-2024","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"100000.00"}},"event":{"kind":"iso_exercise_hold","shares":100,"exerciseDate":"","exerciseFmv":{"currency":"USD","amount":"50.00"}}}`,
			wantPtr: "/event/exerciseDate",
		},
		{
			name:    "duplicate_key_on_taxContext",
			payload: `{"grantId":"rsu-acme-2025","taxContext":{"taxYear":2026,"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"100000.00"}},"event":{"kind":"rsu_vest","vestFmv":{"currency":"USD","amount":"100.00"}}}`,
			wantPtr: "/taxContext/taxYear",
		},
	}
	for _, tc := range jsonCases {
		t.Run("json_"+tc.name, func(t *testing.T) {
			var req planning.EquityCompProjectionRequest
			err := json.Unmarshal([]byte(tc.payload), &req)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("got err=%v, want ErrInvalidInput", err)
			}
			ptr, ok := planning.InputPointer(err)
			if !ok || ptr != tc.wantPtr {
				t.Fatalf("pointer=(%q,%v), want %q (err=%v)", ptr, ok, tc.wantPtr, err)
			}
		})
	}

	// 2. Semantic validation & int64 overflow with zero writes on a household store.
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: rsuGrant}); err != nil {
		t.Fatal(err)
	}
	summaryBefore, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}

	validTC := planning.EquityCompTaxContext{
		TaxYear:                       2026,
		FilingStatus:                  "single",
		BaselineOrdinaryTaxableIncome: usd(t, "100000.00"),
	}

	hugeRSU := rsuGrant
	hugeRSU.TotalShares = planning.WholeShares(1_000_000_000_000)
	hugeRSU.VestingSchedule = []planning.EquityVestTranche{
		{ID: "t1", VestDate: "2026-02-15", Shares: planning.WholeShares(1_000_000_000_000)},
	}

	overflowTC := validTC
	overflowTC.BaselineOrdinaryTaxableIncome = planning.USDFromCents(math.MaxInt64 - 10)

	overflowSuppTC := validTC
	maxSupp := planning.USDFromCents(math.MaxInt64 - 10)
	overflowSuppTC.PriorSupplementalWages = &maxSupp

	overflowMAGITC := validTC
	maxMAGI := planning.USDFromCents(math.MaxInt64 - 10)
	overflowMAGITC.BaselineMAGI = &maxMAGI

	cases := []struct {
		name       string
		standalone bool
		req        planning.EquityCompProjectionRequest
		wantErr    error
		wantPtr    string
	}{
		{
			name: "both_grantId_and_grant",
			req: planning.EquityCompProjectionRequest{
				GrantID:    rsuGrant.ID,
				Grant:      &rsuGrant,
				TaxContext: validTC,
				Event:      planning.EquityCompEvent{Kind: "rsu_vest", VestFMV: equityPricePtr(t, "100.00")},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/grantId",
		},
		{
			name: "neither_grantId_nor_grant",
			req: planning.EquityCompProjectionRequest{
				TaxContext: validTC,
				Event:      planning.EquityCompEvent{Kind: "rsu_vest", VestFMV: equityPricePtr(t, "100.00")},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/grant",
		},
		{
			name:       "standalone_grantId_rejected",
			standalone: true,
			req: planning.EquityCompProjectionRequest{
				GrantID:    rsuGrant.ID,
				TaxContext: validTC,
				Event:      planning.EquityCompEvent{Kind: "rsu_vest", VestFMV: equityPricePtr(t, "100.00")},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/grantId",
		},
		{
			name: "missing_saved_grantId_returns_not_found",
			req: planning.EquityCompProjectionRequest{
				GrantID:    "does-not-exist",
				TaxContext: validTC,
				Event:      planning.EquityCompEvent{Kind: "rsu_vest", VestFMV: equityPricePtr(t, "100.00")},
			},
			wantErr: household.ErrNotFound,
		},
		{
			name: "event_grant_kind_mismatch_rsu_with_iso_event",
			req: planning.EquityCompProjectionRequest{
				Grant:      &rsuGrant,
				TaxContext: validTC,
				Event: planning.EquityCompEvent{
					Kind:         "iso_exercise_hold",
					Shares:       equitySharePtr(planning.WholeShares(100)),
					ExerciseDate: "2026-04-01",
					ExerciseFMV:  equityPricePtr(t, "50.00"),
				},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/event/kind",
		},
		{
			name: "event_grant_kind_mismatch_iso_with_espp_event",
			req: planning.EquityCompProjectionRequest{
				Grant:      &isoGrant,
				TaxContext: validTC,
				Event: planning.EquityCompEvent{
					Kind:     "espp_sale",
					SaleDate: "2026-05-02",
					SaleFMV:  equityPricePtr(t, "140.00"),
				},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/event/kind",
		},
		{
			name: "rsu_tranche_outside_taxYear",
			req: planning.EquityCompProjectionRequest{
				Grant:      &rsuGrant,
				TaxContext: validTC,
				Event: planning.EquityCompEvent{
					Kind:       "rsu_vest",
					TrancheIDs: []string{"t3"}, // vests 2027-02-15
					VestFMV:    equityPricePtr(t, "100.00"),
				},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/event/trancheIds/0",
		},
		{
			name: "rsu_trancheIds_and_shares_mutually_exclusive",
			req: planning.EquityCompProjectionRequest{
				Grant:      &rsuGrant,
				TaxContext: validTC,
				Event: planning.EquityCompEvent{
					Kind:       "rsu_vest",
					TrancheIDs: []string{"t1"},
					Shares:     equitySharePtr(planning.WholeShares(100)),
					VestFMV:    equityPricePtr(t, "100.00"),
				},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/event/shares",
		},
		{
			name: "iso_exerciseDate_outside_taxYear",
			req: planning.EquityCompProjectionRequest{
				Grant:      &isoGrant,
				TaxContext: validTC,
				Event: planning.EquityCompEvent{
					Kind:         "iso_exercise_hold",
					Shares:       equitySharePtr(planning.WholeShares(1000)),
					ExerciseDate: "2025-04-01",
					ExerciseFMV:  equityPricePtr(t, "50.00"),
				},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/event/exerciseDate",
		},
		{
			name: "iso_qualifying_saleDate_outside_taxYear",
			req: planning.EquityCompProjectionRequest{
				Grant:      &isoGrant,
				TaxContext: validTC,
				Event: planning.EquityCompEvent{
					Kind:         "iso_qualifying_sale",
					Shares:       equitySharePtr(planning.WholeShares(1000)),
					ExerciseDate: "2025-03-01",
					SaleDate:     "2025-06-01",
					SaleFMV:      equityPricePtr(t, "100.00"),
				},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/event/saleDate",
		},
		{
			name: "espp_saleDate_outside_taxYear",
			req: planning.EquityCompProjectionRequest{
				Grant:      &esppGrant,
				TaxContext: validTC,
				Event: planning.EquityCompEvent{
					Kind:     "espp_sale",
					SaleDate: "2025-12-01",
					SaleFMV:  equityPricePtr(t, "140.00"),
				},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/event/saleDate",
		},
		{
			name: "unknown_requiredTaxTreatment",
			req: planning.EquityCompProjectionRequest{
				Grant:                 &rsuGrant,
				TaxContext:            validTC,
				Event:                 planning.EquityCompEvent{Kind: "rsu_vest", TrancheIDs: []string{"t1"}, VestFMV: equityPricePtr(t, "100.00")},
				RequiredTaxTreatments: []string{"unknown_flag"},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/requiredTaxTreatments/0",
		},
		{
			name: "duplicate_requiredTaxTreatment",
			req: planning.EquityCompProjectionRequest{
				Grant:                 &rsuGrant,
				TaxContext:            validTC,
				Event:                 planning.EquityCompEvent{Kind: "rsu_vest", TrancheIDs: []string{"t1"}, VestFMV: equityPricePtr(t, "100.00")},
				RequiredTaxTreatments: []string{"state_tax", "state_tax"},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/requiredTaxTreatments/1",
		},
		{
			name: "empty_trancheIds_rejected",
			req: planning.EquityCompProjectionRequest{
				Grant:      &rsuGrant,
				TaxContext: validTC,
				Event:      planning.EquityCompEvent{Kind: "rsu_vest", TrancheIDs: []string{}, VestFMV: equityPricePtr(t, "100.00")},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/event/trancheIds",
		},
		{
			name: "withholdingRateBps_out_of_range",
			req: planning.EquityCompProjectionRequest{
				Grant: &rsuGrant,
				TaxContext: planning.EquityCompTaxContext{
					TaxYear:                       2026,
					FilingStatus:                  "single",
					BaselineOrdinaryTaxableIncome: usd(t, "100000.00"),
					WithholdingRateBps:            intPtr(10001),
				},
				Event: planning.EquityCompEvent{Kind: "rsu_vest", TrancheIDs: []string{"t1"}, VestFMV: equityPricePtr(t, "100.00")},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/taxContext/withholdingRateBps",
		},
		{
			name: "int64_overflow_share_value",
			req: planning.EquityCompProjectionRequest{
				Grant:      &hugeRSU,
				TaxContext: validTC,
				Event: planning.EquityCompEvent{
					Kind:       "rsu_vest",
					TrancheIDs: []string{"t1"},
					VestFMV:    equityPricePtr(t, "999999999.99"),
				},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/event/vestFmv",
		},
		{
			name: "int64_overflow_baseline_ordinary_plus_vest",
			req: planning.EquityCompProjectionRequest{
				Grant:      &rsuGrant,
				TaxContext: overflowTC,
				Event: planning.EquityCompEvent{
					Kind:       "rsu_vest",
					TrancheIDs: []string{"t1"},
					VestFMV:    equityPricePtr(t, "100.00"),
				},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/taxContext/baselineOrdinaryTaxableIncome",
		},
		{
			name: "int64_overflow_prior_supplemental_wages",
			req: planning.EquityCompProjectionRequest{
				Grant:      &rsuGrant,
				TaxContext: overflowSuppTC,
				Event: planning.EquityCompEvent{
					Kind:       "rsu_vest",
					TrancheIDs: []string{"t1"},
					VestFMV:    equityPricePtr(t, "100.00"),
				},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/taxContext/priorSupplementalWages",
		},
		{
			name: "int64_overflow_baselineMagi_plus_capitalGain",
			req: planning.EquityCompProjectionRequest{
				Grant:      &isoGrant,
				TaxContext: overflowMAGITC,
				Event: planning.EquityCompEvent{
					Kind:         "iso_qualifying_sale",
					Shares:       equitySharePtr(planning.WholeShares(1000)),
					ExerciseDate: "2025-03-01",
					SaleDate:     "2026-03-02",
					SaleFMV:      equityPricePtr(t, "100.00"),
				},
			},
			wantErr: planning.ErrInvalidInput,
			wantPtr: "/taxContext/baselineMagi",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.standalone {
				_, err = planning.ProjectEquityComp(ctx, tc.req)
			} else {
				_, err = h.ProjectEquityComp(ctx, tc.req)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err=%v, want %v", err, tc.wantErr)
			}
			if tc.wantPtr != "" {
				ptr, ok := planning.InputPointer(err)
				if !ok || ptr != tc.wantPtr {
					t.Fatalf("pointer=(%q,%v), want %q (err=%v)", ptr, ok, tc.wantPtr, err)
				}
			}
		})
	}

	// Verify zero writes after all invalid calls.
	summaryAfter, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(summaryAfter, summaryBefore) {
		t.Fatalf("invalid projection calls mutated store: before=%+v after=%+v", summaryBefore, summaryAfter)
	}

	// Verify exclusions remain strictly sorted and immutable.
	if !slices.IsSorted(wantEquityCompExclusions) {
		t.Fatal("expected exclusions list must be sorted")
	}
}
