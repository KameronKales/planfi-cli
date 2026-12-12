package planning_test

import (
	"math"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/planning"
)

func buildRothPlanForTaxParity(t *testing.T, status planning.FilingStatus, otherOrdinaryCents int64) planning.Plan {
	t.Helper()
	plan := loadExamplePlan(t, "baseline-income-tax.json")
	plan.HouseholdRMD.Conversions = nil
	plan.HouseholdRMD.FilingStatus = status
	plan.HouseholdRMD.OtherOrdinaryIncome = planning.USDFromCents(otherOrdinaryCents)
	// Ensure large enough traditional IRA balance and cash for any probe up to $500k.
	bigIRA := planning.USDFromCents(100000000) // $1,000,000.00
	plan.HouseholdRMD.Accounts[0].PriorDecemberBalance = bigIRA
	if plan.HouseholdRMD.IncomeTaxFunding != nil {
		plan.HouseholdRMD.IncomeTaxFunding.AnnualFederalWithholding = planning.USDFromCents(0)
	}
	// Clear senior deductions so deduction equals pure statutory standard deduction.
	birthDates := []string{"1970-06-15"}
	if status == planning.FilingStatusMarriedJoint {
		birthDates = []string{"1970-06-15", "1970-06-15"}
	}
	plan.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
		TaxpayerBirthDates: birthDates,
	}
	if plan.Cash != nil {
		cashCopy := *plan.Cash
		cashCopy.InitialValue = planning.USDFromCents(50000000) // $500,000.00
		plan.Cash = &cashCopy
	}
	return plan
}

func equityRSURequestForParity(t *testing.T, status string, baseOrdCents, vestCents int64, priorSuppCents *int64) planning.EquityCompProjectionRequest {
	t.Helper()
	fmv, err := planning.ParseUnitPrice(planning.USDFromCents(vestCents).String())
	if err != nil {
		t.Fatalf("ParseUnitPrice(%d): %v", vestCents, err)
	}
	grant := planning.EquityGrant{
		ID:          "rsu-parity",
		Kind:        "rsu",
		Symbol:      "ACME",
		Owner:       "Alex Rivera",
		Employer:    "Acme Corp",
		GrantDate:   "2025-01-15",
		TotalShares: planning.WholeShares(10),
		VestingSchedule: []planning.EquityVestTranche{
			{ID: "t1", VestDate: "2026-06-15", Shares: planning.WholeShares(10)},
		},
	}
	shares := planning.WholeShares(1)
	var priorSupp *planning.USD
	if priorSuppCents != nil {
		v := planning.USDFromCents(*priorSuppCents)
		priorSupp = &v
	}
	return planning.EquityCompProjectionRequest{
		Grant: &grant,
		TaxContext: planning.EquityCompTaxContext{
			TaxYear:                       2026,
			FilingStatus:                  status,
			BaselineOrdinaryTaxableIncome: planning.USDFromCents(baseOrdCents),
			PriorSupplementalWages:        priorSupp,
		},
		Event: planning.EquityCompEvent{
			Kind:    "rsu_vest",
			Shares:  &shares,
			VestFMV: &fmv,
		},
	}
}

func equityISOQualSaleRequestForParity(t *testing.T, status string, baseOrdCents, ltcgCents, baseMagiCents int64) planning.EquityCompProjectionRequest {
	t.Helper()
	strike, err := planning.ParseUnitPrice("1.00")
	if err != nil {
		t.Fatal(err)
	}
	saleFMV, err := planning.ParseUnitPrice(planning.USDFromCents(100 + ltcgCents).String())
	if err != nil {
		t.Fatal(err)
	}
	grant := planning.EquityGrant{
		ID:             "iso-parity",
		Kind:           "iso",
		Symbol:         "ACME",
		Owner:          "Alex Rivera",
		Employer:       "Acme Corp",
		GrantDate:      "2023-01-10",
		TotalShares:    planning.WholeShares(10),
		StrikePrice:    &strike,
		ExpirationDate: "2033-01-10",
	}
	shares := planning.WholeShares(1)
	baseMagi := planning.USDFromCents(baseMagiCents)
	return planning.EquityCompProjectionRequest{
		Grant: &grant,
		TaxContext: planning.EquityCompTaxContext{
			TaxYear:                       2026,
			FilingStatus:                  status,
			BaselineOrdinaryTaxableIncome: planning.USDFromCents(baseOrdCents),
			BaselineMAGI:                  &baseMagi,
		},
		Event: planning.EquityCompEvent{
			Kind:         "iso_qualifying_sale",
			Shares:       &shares,
			ExerciseDate: "2024-02-01",
			SaleDate:     "2026-07-15",
			SaleFMV:      &saleFMV,
		},
	}
}

func realEstateInvestmentRequestForParity(
	status string,
	purchaseDate string,
	baseOrdCents, gainCents, baseMagiCents int64,
) planning.RealEstateProjectionRequest {
	const purchasePriceCents = int64(10000000) // $100,000.00
	// Placed in service in 2026 and sold in 2026 -> 0 MACRS mid-month months (no depreciation, no §121).
	prop := planning.RealEstateProperty{
		ID:            "rental-zero-depr-parity",
		Name:          "Parity Rental Parcel",
		Kind:          "rental",
		Owner:         "Alex Rivera",
		PurchaseDate:  purchaseDate,
		InServiceDate: "2026-01-15",
		PurchasePrice: planning.USDFromCents(purchasePriceCents),
		LandValue:     planning.USDFromCents(2000000),
	}
	baseMagi := planning.USDFromCents(baseMagiCents)
	return planning.RealEstateProjectionRequest{
		Property: &prop,
		TaxContext: planning.RealEstateTaxContext{
			TaxYear:                       2026,
			FilingStatus:                  status,
			BaselineOrdinaryTaxableIncome: planning.USDFromCents(baseOrdCents),
			BaselineMAGI:                  &baseMagi,
		},
		Sale: planning.RealEstateSaleEvent{
			SaleDate:          "2026-07-15",
			GrossSaleProceeds: planning.USDFromCents(purchasePriceCents + gainCents),
		},
	}
}

// TestCrossDomainTaxInvariantsPlanning verifies cent-exact cross-domain tax
// parity across TaxRulesYear, EvaluateTaxLossHarvesting, CompareRothConversions,
// ProjectEquityComp, ProjectRealEstate, and CompareMortgageRefinance for all
// supported filing statuses and Case Groups A-F (parent #637 / #643), plus
// negative-input and overflow-safety checks.
func TestCrossDomainTaxInvariantsPlanning(t *testing.T) {
	ctx := t.Context()

	t.Run("CaseGroupA_CrossDomainOrdinaryLTCGAndNIIT", func(t *testing.T) {
		const (
			ordTaxable = int64(15000003) // $150,000.03
			ltcg       = int64(20000005) // $200,000.05
			magi       = int64(40000008) // $400,000.08
			nii        = int64(20000005) // $200,000.05
		)
		cases := []struct {
			status       string
			wantOrdinary int64
			wantLTCG     int64
			wantNIIT     int64
			wantCombined int64
		}{
			{"single", 2859801, 3000001, 760000, 6619802},
			{"married_joint", 2242401, 3000001, 570000, 5812402},
			{"married_separate", 2859801, 3215751, 760000, 6835552},
			{"head_of_household", 2678701, 3000001, 760000, 6438702},
		}

		for _, tc := range cases {
			rules, err := specialist.ResolveTaxRulesYear(2026, tc.status, 0)
			if err != nil {
				t.Fatalf("ResolveTaxRulesYear(2026, %s): %v", tc.status, err)
			}

			// 1. Canonical TaxRulesYear.
			rOrd, err := rules.OrdinaryTaxCents(ordTaxable)
			if err != nil || rOrd != tc.wantOrdinary {
				t.Fatalf("TaxRulesYear Group A %s ordinary = (%d, %v), want %d", tc.status, rOrd, err, tc.wantOrdinary)
			}
			rLTCG, err := rules.LTCGTaxCents(ordTaxable, ltcg)
			if err != nil || rLTCG != tc.wantLTCG {
				t.Fatalf("TaxRulesYear Group A %s LTCG = (%d, %v), want %d", tc.status, rLTCG, err, tc.wantLTCG)
			}
			rNIIT, err := rules.NIITTaxCents(magi, nii)
			if err != nil || rNIIT != tc.wantNIIT {
				t.Fatalf("TaxRulesYear Group A %s NIIT = (%d, %v), want %d", tc.status, rNIIT, err, tc.wantNIIT)
			}
			if rOrd+rLTCG+rNIIT != tc.wantCombined {
				t.Fatalf("TaxRulesYear Group A %s combined = %d, want %d", tc.status, rOrd+rLTCG+rNIIT, tc.wantCombined)
			}

			// 2. EvaluateTaxLossHarvesting (all 4 canonical filing statuses).
			tlhRes, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
				TaxYear:               2026,
				FilingStatus:          tc.status,
				OrdinaryIncome:        planning.USDFromCents(ordTaxable + rules.StandardDeductionCents),
				RealizedLongTermGains: planning.USDFromCents(ltcg),
			})
			if err != nil || tlhRes.Status != "complete" {
				t.Fatalf("EvaluateTaxLossHarvesting Group A %s failed: %+v (%v)", tc.status, tlhRes, err)
			}
			if tlhRes.Baseline.OrdinaryIncomeTax.Cents() != tc.wantOrdinary {
				t.Fatalf("TLH Group A %s ordinary = %d, want %d", tc.status, tlhRes.Baseline.OrdinaryIncomeTax.Cents(), tc.wantOrdinary)
			}
			if tlhRes.Baseline.LongTermCapitalGainsTax.Cents() != tc.wantLTCG {
				t.Fatalf("TLH Group A %s LTCG = %d, want %d", tc.status, tlhRes.Baseline.LongTermCapitalGainsTax.Cents(), tc.wantLTCG)
			}
			tlhMagiRes, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
				TaxYear:               2026,
				FilingStatus:          tc.status,
				OrdinaryIncome:        planning.USDFromCents(magi - ltcg),
				RealizedLongTermGains: planning.USDFromCents(ltcg),
			})
			if err != nil || tlhMagiRes.Status != "complete" {
				t.Fatalf("EvaluateTaxLossHarvesting Group A MAGI %s failed: %+v (%v)", tc.status, tlhMagiRes, err)
			}
			if tlhMagiRes.Baseline.NIITTax.Cents() != tc.wantNIIT {
				t.Fatalf("TLH Group A %s NIIT = %d, want %d", tc.status, tlhMagiRes.Baseline.NIITTax.Cents(), tc.wantNIIT)
			}
			if tlhRes.Baseline.OrdinaryIncomeTax.Cents()+tlhRes.Baseline.LongTermCapitalGainsTax.Cents()+tlhMagiRes.Baseline.NIITTax.Cents() != tc.wantCombined {
				t.Fatalf("TLH Group A %s combined mismatch", tc.status)
			}

			// 3. CompareRothConversions (single, married_joint supported by Plan schema).
			if tc.status == "single" || tc.status == "married_joint" {
				fs := planning.FilingStatus(tc.status)
				pref := planning.USDFromCents(ltcg)
				niiUSD := planning.USDFromCents(nii)

				planOrd := buildRothPlanForTaxParity(t, fs, ordTaxable+rules.StandardDeductionCents)
				rothRes, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
					Plan:                planOrd,
					SourceID:            "traditional",
					DestinationID:       "roth",
					Month:               1,
					PreferentialIncome:  &pref,
					NetInvestmentIncome: &niiUSD,
				})
				if err != nil || rothRes.Status != "complete" {
					t.Fatalf("CompareRothConversions Group A %s failed: %+v (%v)", tc.status, rothRes, err)
				}
				baseCand := findCandidate(t, rothRes, "0.00")
				if baseCand.PreferentialTax == nil || baseCand.PreferentialTax.Cents() != tc.wantLTCG {
					t.Fatalf("CompareRothConversions Group A %s LTCG = %+v, want %d", tc.status, baseCand.PreferentialTax, tc.wantLTCG)
				}
				wantNIITOrdPlan, err := rules.NIITTaxCents(ordTaxable+rules.StandardDeductionCents+ltcg, nii)
				if err != nil {
					t.Fatal(err)
				}
				if baseCand.NIITTax == nil || baseCand.NIITTax.Cents() != wantNIITOrdPlan {
					t.Fatalf("CompareRothConversions Group A %s NIIT(ordPlan) = %+v, want %d", tc.status, baseCand.NIITTax, wantNIITOrdPlan)
				}
				if baseCand.FederalIncomeTax == nil || baseCand.FederalIncomeTax.Cents()-baseCand.PreferentialTax.Cents()-baseCand.NIITTax.Cents() != tc.wantOrdinary {
					t.Fatalf("CompareRothConversions Group A %s ordinary = %+v (total=%+v pref=%+v niit=%+v), want %d",
						tc.status,
						baseCand.FederalIncomeTax.Cents()-baseCand.PreferentialTax.Cents()-baseCand.NIITTax.Cents(),
						baseCand.FederalIncomeTax, baseCand.PreferentialTax, baseCand.NIITTax, tc.wantOrdinary)
				}

				planMagi := buildRothPlanForTaxParity(t, fs, magi-ltcg)
				rothMagiRes, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
					Plan:                planMagi,
					SourceID:            "traditional",
					DestinationID:       "roth",
					Month:               1,
					PreferentialIncome:  &pref,
					NetInvestmentIncome: &niiUSD,
				})
				if err != nil || rothMagiRes.Status != "complete" {
					t.Fatalf("CompareRothConversions Group A MAGI %s failed: %+v (%v)", tc.status, rothMagiRes, err)
				}
				magiCand := findCandidate(t, rothMagiRes, "0.00")
				if magiCand.NIITMAGI == nil || magiCand.NIITMAGI.Cents() != magi || magiCand.NIITTax == nil || magiCand.NIITTax.Cents() != tc.wantNIIT {
					t.Fatalf("CompareRothConversions Group A %s NIIT = (magi=%+v, niit=%+v), want (%d, %d)",
						tc.status, magiCand.NIITMAGI, magiCand.NIITTax, magi, tc.wantNIIT)
				}
				if (baseCand.FederalIncomeTax.Cents()-baseCand.PreferentialTax.Cents()-baseCand.NIITTax.Cents())+baseCand.PreferentialTax.Cents()+magiCand.NIITTax.Cents() != tc.wantCombined {
					t.Fatalf("CompareRothConversions Group A %s combined mismatch", tc.status)
				}
			}

			// 4. ProjectEquityComp (single, married_joint, head_of_household; married_separate -> unsupported).
			rsuReq := equityRSURequestForParity(t, tc.status, 0, ordTaxable, nil)
			rsuRes, err := planning.ProjectEquityComp(ctx, rsuReq)
			if err != nil {
				t.Fatalf("ProjectEquityComp Group A RSU %s err: %v", tc.status, err)
			}
			isoReq := equityISOQualSaleRequestForParity(t, tc.status, ordTaxable, ltcg, magi-ltcg)
			isoRes, err := planning.ProjectEquityComp(ctx, isoReq)
			if err != nil {
				t.Fatalf("ProjectEquityComp Group A ISO %s err: %v", tc.status, err)
			}
			if tc.status == "married_separate" {
				if rsuRes.Status != "unsupported" || isoRes.Status != "unsupported" {
					t.Fatalf("ProjectEquityComp married_separate must return status=unsupported, got rsu=%q iso=%q", rsuRes.Status, isoRes.Status)
				}
			} else {
				if rsuRes.Status != "complete" || rsuRes.RSUVest == nil {
					t.Fatalf("ProjectEquityComp Group A RSU %s not complete: %+v", tc.status, rsuRes)
				}
				if rsuRes.RSUVest.FederalOrdinaryTax.Cents() != tc.wantOrdinary {
					t.Fatalf("ProjectEquityComp Group A %s ordinary = %d, want %d", tc.status, rsuRes.RSUVest.FederalOrdinaryTax.Cents(), tc.wantOrdinary)
				}
				if isoRes.Status != "complete" || isoRes.ISOQualSale == nil {
					t.Fatalf("ProjectEquityComp Group A ISO %s not complete: %+v", tc.status, isoRes)
				}
				if isoRes.ISOQualSale.FederalCapitalGainsTax.Cents() != tc.wantLTCG {
					t.Fatalf("ProjectEquityComp Group A %s LTCG = %d, want %d", tc.status, isoRes.ISOQualSale.FederalCapitalGainsTax.Cents(), tc.wantLTCG)
				}
				if isoRes.ISOQualSale.NIITTax.Cents() != tc.wantNIIT {
					t.Fatalf("ProjectEquityComp Group A %s NIIT = %d, want %d", tc.status, isoRes.ISOQualSale.NIITTax.Cents(), tc.wantNIIT)
				}
				if gotCombined := rsuRes.RSUVest.FederalOrdinaryTax.Cents() + isoRes.ISOQualSale.FederalCapitalGainsTax.Cents() + isoRes.ISOQualSale.NIITTax.Cents(); gotCombined != tc.wantCombined {
					t.Fatalf("ProjectEquityComp Group A %s combined = %d, want %d", tc.status, gotCombined, tc.wantCombined)
				}
			}

			// 5. ProjectRealEstate (single, married_joint, head_of_household; married_separate -> unsupported).
			reSTReq := realEstateInvestmentRequestForParity(tc.status, "2026-01-15", 0, ordTaxable, 0)
			reSTRes, err := planning.ProjectRealEstate(ctx, reSTReq)
			if err != nil {
				t.Fatalf("ProjectRealEstate Group A ST %s err: %v", tc.status, err)
			}
			reLTReq := realEstateInvestmentRequestForParity(tc.status, "2020-01-15", ordTaxable, ltcg, magi-ltcg)
			reLTRes, err := planning.ProjectRealEstate(ctx, reLTReq)
			if err != nil {
				t.Fatalf("ProjectRealEstate Group A LT %s err: %v", tc.status, err)
			}
			if tc.status == "married_separate" {
				if reSTRes.Status != "unsupported" || reLTRes.Status != "unsupported" {
					t.Fatalf("ProjectRealEstate married_separate must return status=unsupported, got st=%q lt=%q", reSTRes.Status, reLTRes.Status)
				}
			} else {
				if reSTRes.Status != "complete" || reSTRes.Projection == nil {
					t.Fatalf("ProjectRealEstate Group A ST %s not complete: %+v", tc.status, reSTRes)
				}
				if reSTRes.Projection.CapitalGainTerm != "short_term" || reSTRes.Projection.FederalCapitalGainsTax.Cents() != tc.wantOrdinary {
					t.Fatalf("ProjectRealEstate Group A %s ST ordinary = (%q, %d), want (short_term, %d)",
						tc.status, reSTRes.Projection.CapitalGainTerm, reSTRes.Projection.FederalCapitalGainsTax.Cents(), tc.wantOrdinary)
				}
				if reLTRes.Status != "complete" || reLTRes.Projection == nil {
					t.Fatalf("ProjectRealEstate Group A LT %s not complete: %+v", tc.status, reLTRes)
				}
				if reLTRes.Projection.CapitalGainTerm != "long_term" || reLTRes.Projection.FederalCapitalGainsTax.Cents() != tc.wantLTCG {
					t.Fatalf("ProjectRealEstate Group A %s LTCG = (%q, %d), want (long_term, %d)",
						tc.status, reLTRes.Projection.CapitalGainTerm, reLTRes.Projection.FederalCapitalGainsTax.Cents(), tc.wantLTCG)
				}
				if reLTRes.Projection.NIITTax.Cents() != tc.wantNIIT {
					t.Fatalf("ProjectRealEstate Group A %s NIIT = %d, want %d", tc.status, reLTRes.Projection.NIITTax.Cents(), tc.wantNIIT)
				}
				if gotCombined := reSTRes.Projection.FederalCapitalGainsTax.Cents() + reLTRes.Projection.FederalCapitalGainsTax.Cents() + reLTRes.Projection.NIITTax.Cents(); gotCombined != tc.wantCombined {
					t.Fatalf("ProjectRealEstate Group A %s combined = %d, want %d", tc.status, gotCombined, tc.wantCombined)
				}
			}
		}
	})

	t.Run("CaseGroupB_Ordinary400000_03AndMFSDivergence", func(t *testing.T) {
		const ordTaxable = int64(40000003) // $400,000.03
		cases := []struct {
			status       string
			wantOrdinary int64
		}{
			{"single", 10876926},
			{"married_joint", 8119601},
			{"married_separate", 10908226},
			{"head_of_household", 10696101},
		}
		var singleTLH, mfsTLH int64
		for _, tc := range cases {
			rules, err := specialist.ResolveTaxRulesYear(2026, tc.status, 0)
			if err != nil {
				t.Fatal(err)
			}
			// 1. TaxRulesYear.
			if got, err := rules.OrdinaryTaxCents(ordTaxable); err != nil || got != tc.wantOrdinary {
				t.Fatalf("TaxRulesYear Group B %s = (%d, %v), want %d", tc.status, got, err, tc.wantOrdinary)
			}
			// 2. EvaluateTaxLossHarvesting.
			tlhRes, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
				TaxYear:        2026,
				FilingStatus:   tc.status,
				OrdinaryIncome: planning.USDFromCents(ordTaxable + rules.StandardDeductionCents),
			})
			if err != nil || tlhRes.Status != "complete" {
				t.Fatalf("TLH Group B %s failed: %+v (%v)", tc.status, tlhRes, err)
			}
			if got := tlhRes.Baseline.OrdinaryIncomeTax.Cents(); got != tc.wantOrdinary {
				t.Fatalf("TLH Group B %s = %d, want %d", tc.status, got, tc.wantOrdinary)
			}
			if tc.status == "single" {
				singleTLH = tlhRes.Baseline.OrdinaryIncomeTax.Cents()
			}
			if tc.status == "married_separate" {
				mfsTLH = tlhRes.Baseline.OrdinaryIncomeTax.Cents()
			}
			// 3. CompareRothConversions (single, married_joint).
			if tc.status == "single" || tc.status == "married_joint" {
				planB := buildRothPlanForTaxParity(t, planning.FilingStatus(tc.status), rules.StandardDeductionCents)
				rothB, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
					Plan:          planB,
					SourceID:      "traditional",
					DestinationID: "roth",
					Month:         1,
					Amounts:       []planning.USD{planning.USDFromCents(ordTaxable)},
				})
				if err != nil || rothB.Status != "complete" {
					t.Fatalf("CompareRothConversions Group B %s failed: %+v (%v)", tc.status, rothB, err)
				}
				candB := findCandidate(t, rothB, "400000.03")
				if candB.DeltaFederalIncomeTax == nil || candB.DeltaFederalIncomeTax.Cents() != tc.wantOrdinary {
					t.Fatalf("CompareRothConversions Group B %s = %+v, want %d", tc.status, candB.DeltaFederalIncomeTax, tc.wantOrdinary)
				}
			}
			// 4 & 5. ProjectEquityComp & ProjectRealEstate (single, married_joint, head_of_household).
			if tc.status != "married_separate" {
				rsuB, err := planning.ProjectEquityComp(ctx, equityRSURequestForParity(t, tc.status, 0, ordTaxable, nil))
				if err != nil || rsuB.Status != "complete" || rsuB.RSUVest.FederalOrdinaryTax.Cents() != tc.wantOrdinary {
					t.Fatalf("ProjectEquityComp Group B %s = (%+v, %v), want %d", tc.status, rsuB, err, tc.wantOrdinary)
				}
				reB, err := planning.ProjectRealEstate(ctx, realEstateInvestmentRequestForParity(tc.status, "2026-01-15", 0, ordTaxable, 0))
				if err != nil || reB.Status != "complete" || reB.Projection.FederalCapitalGainsTax.Cents() != tc.wantOrdinary {
					t.Fatalf("ProjectRealEstate Group B %s = (%+v, %v), want %d", tc.status, reB, err, tc.wantOrdinary)
				}
			}
		}
		if diff := mfsTLH - singleTLH; diff != 31300 {
			t.Fatalf("Group B MFS - single divergence = %d cents, want 31300 (+$313.00)", diff)
		}
	})

	t.Run("CaseGroupC_ThreeBandStackedLTCG", func(t *testing.T) {
		const (
			ordTaxable = int64(4500001)  // $45,000.01
			ltcg       = int64(51000003) // $510,000.03
		)
		cases := []struct {
			status   string
			wantLTCG int64
		}{
			{"single", 7630751},
			{"married_joint", 6841501},
			{"married_separate", 8824001},
			{"head_of_household", 7332001},
		}
		for _, tc := range cases {
			rules, err := specialist.ResolveTaxRulesYear(2026, tc.status, 0)
			if err != nil {
				t.Fatal(err)
			}
			// 1. TaxRulesYear.
			if got, err := rules.LTCGTaxCents(ordTaxable, ltcg); err != nil || got != tc.wantLTCG {
				t.Fatalf("TaxRulesYear Group C %s = (%d, %v), want %d", tc.status, got, err, tc.wantLTCG)
			}
			// 2. EvaluateTaxLossHarvesting.
			tlhC, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
				TaxYear:               2026,
				FilingStatus:          tc.status,
				OrdinaryIncome:        planning.USDFromCents(ordTaxable + rules.StandardDeductionCents),
				RealizedLongTermGains: planning.USDFromCents(ltcg),
			})
			if err != nil || tlhC.Status != "complete" || tlhC.Baseline.LongTermCapitalGainsTax.Cents() != tc.wantLTCG {
				t.Fatalf("TLH Group C %s = (%+v, %v), want %d", tc.status, tlhC, err, tc.wantLTCG)
			}
			// 3. CompareRothConversions (single, married_joint).
			if tc.status == "single" || tc.status == "married_joint" {
				pref := planning.USDFromCents(ltcg)
				planC := buildRothPlanForTaxParity(t, planning.FilingStatus(tc.status), ordTaxable+rules.StandardDeductionCents)
				rothC, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
					Plan:               planC,
					SourceID:           "traditional",
					DestinationID:      "roth",
					Month:              1,
					PreferentialIncome: &pref,
				})
				if err != nil || rothC.Status != "complete" {
					t.Fatalf("CompareRothConversions Group C %s failed: %+v (%v)", tc.status, rothC, err)
				}
				baseC := findCandidate(t, rothC, "0.00")
				if baseC.PreferentialTax == nil || baseC.PreferentialTax.Cents() != tc.wantLTCG {
					t.Fatalf("CompareRothConversions Group C %s = %+v, want %d", tc.status, baseC.PreferentialTax, tc.wantLTCG)
				}
			}
			// 4 & 5. ProjectEquityComp & ProjectRealEstate (single, married_joint, head_of_household).
			if tc.status != "married_separate" {
				isoC, err := planning.ProjectEquityComp(ctx, equityISOQualSaleRequestForParity(t, tc.status, ordTaxable, ltcg, ordTaxable))
				if err != nil || isoC.Status != "complete" || isoC.ISOQualSale.FederalCapitalGainsTax.Cents() != tc.wantLTCG {
					t.Fatalf("ProjectEquityComp Group C %s = (%+v, %v), want %d", tc.status, isoC, err, tc.wantLTCG)
				}
				reC, err := planning.ProjectRealEstate(ctx, realEstateInvestmentRequestForParity(tc.status, "2020-01-15", ordTaxable, ltcg, ordTaxable))
				if err != nil || reC.Status != "complete" || reC.Projection.FederalCapitalGainsTax.Cents() != tc.wantLTCG {
					t.Fatalf("ProjectRealEstate Group C %s = (%+v, %v), want %d", tc.status, reC, err, tc.wantLTCG)
				}
			}
		}
	})

	t.Run("CaseGroupD_ISOExerciseAMTParityWithTaxRulesYear", func(t *testing.T) {
		// Verify ProjectEquityComp(iso_exercise_hold) matches TaxRulesYear.TentativeMinimumTaxCents
		// across below-phaseout, partial-phaseout (non-round .01), and full-phaseout ($0 exemption) points.
		cases := []struct {
			status        string
			amtiCents     int64
			wantExemption int64
			wantExcess    int64
			wantTMT       int64
		}{
			{"single", 50000000, 9010000, 40990000, 10988200},
			{"single", 60000001, 4009999, 55990002, 15188201},
			{"single", 68020000, 0, 68020000, 18556600},
			{"married_joint", 100000000, 14020000, 85980000, 23585400},
			{"married_joint", 110000001, 9019999, 100980002, 27785401},
			{"married_joint", 128040000, 0, 128040000, 35362200},
			{"head_of_household", 60000001, 4009999, 55990002, 15188201},
		}
		strike, err := planning.ParseUnitPrice("1.00")
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range cases {
			rules, err := specialist.ResolveTaxRulesYear(2026, tc.status, 0)
			if err != nil {
				t.Fatal(err)
			}
			// Pick baseline ordinary taxable = $200,000.00; spread fills AMTI to exact tc.amtiCents.
			const baseOrd = int64(20000000)
			spread := tc.amtiCents - baseOrd - rules.StandardDeductionCents
			exFMV, err := planning.ParseUnitPrice(planning.USDFromCents(100 + spread).String())
			if err != nil {
				t.Fatal(err)
			}
			grant := planning.EquityGrant{
				ID:             "iso-amt-parity",
				Kind:           "iso",
				Symbol:         "ACME",
				Owner:          "Alex Rivera",
				Employer:       "Acme Corp",
				GrantDate:      "2024-01-15",
				TotalShares:    planning.WholeShares(10),
				StrikePrice:    &strike,
				ExpirationDate: "2034-01-15",
			}
			shares := planning.WholeShares(1)
			res, err := planning.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
				Grant: &grant,
				TaxContext: planning.EquityCompTaxContext{
					TaxYear:                       2026,
					FilingStatus:                  tc.status,
					BaselineOrdinaryTaxableIncome: planning.USDFromCents(baseOrd),
				},
				Event: planning.EquityCompEvent{
					Kind:         "iso_exercise_hold",
					Shares:       &shares,
					ExerciseDate: "2026-06-15",
					ExerciseFMV:  &exFMV,
				},
			})
			if err != nil || res.Status != "complete" || res.ISOExerciseHold == nil {
				t.Fatalf("Group D %s AMTI=%d failed: %+v (%v)", tc.status, tc.amtiCents, res, err)
			}
			got := res.ISOExerciseHold
			wantEx, wantExcess, wantTMT, err := rules.TentativeMinimumTaxCents(tc.amtiCents)
			if err != nil {
				t.Fatal(err)
			}
			if got.AMTI.Cents() != tc.amtiCents ||
				got.AMTExemption.Cents() != wantEx || got.AMTExemption.Cents() != tc.wantExemption ||
				got.AMTTaxableExcess.Cents() != wantExcess || got.AMTTaxableExcess.Cents() != tc.wantExcess ||
				got.TentativeMinimumTax.Cents() != wantTMT || got.TentativeMinimumTax.Cents() != tc.wantTMT {
				t.Fatalf("Group D %s AMTI=%d mismatch: got=(ex=%d, excess=%d, tmt=%d), want=(%d, %d, %d)",
					tc.status, tc.amtiCents,
					got.AMTExemption.Cents(), got.AMTTaxableExcess.Cents(), got.TentativeMinimumTax.Cents(),
					tc.wantExemption, tc.wantExcess, tc.wantTMT)
			}
		}
	})

	t.Run("CaseGroupE_SALTPhaseoutAnd2030Sunset", func(t *testing.T) {
		for _, status := range []string{"single", "married_joint", "head_of_household"} {
			yr2026, err := specialist.ResolveTaxRulesYear(2026, status, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, pt := range []struct{ magi, want int64 }{
				{50500000, 4040000},
				{55500000, 2540000},
				{62500000, 1000000},
			} {
				if got, err := yr2026.EffectiveSALTCapCents(pt.magi); err != nil || got != pt.want {
					t.Fatalf("Group E 2026 %s MAGI=%d = (%d, %v), want %d", status, pt.magi, got, err, pt.want)
				}
			}
			yr2030, err := specialist.ResolveTaxRulesYear(2030, status, 250)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := yr2030.EffectiveSALTCapCents(50000000); err != nil || got != 1000000 {
				t.Fatalf("Group E 2030 %s sunset = (%d, %v), want 1000000", status, got, err)
			}
		}
		mfs2026, err := specialist.ResolveTaxRulesYear(2026, "married_separate", 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, pt := range []struct{ magi, want int64 }{
			{25250000, 2020000},
			{30250000, 520000},
			{37250000, 500000},
		} {
			if got, err := mfs2026.EffectiveSALTCapCents(pt.magi); err != nil || got != pt.want {
				t.Fatalf("Group E 2026 MFS MAGI=%d = (%d, %v), want %d", pt.magi, got, err, pt.want)
			}
		}
	})

	t.Run("CaseGroupF_1250_121_Supplemental_MortgageDebtLimit_2027Indexing", func(t *testing.T) {
		// 1. Unrecaptured §1250 25% cap parity between ProjectRealEstate and TaxRulesYear.
		// Placed in service 2023-07-01, sold 2026-04-15 -> 33 mid-month months = 33/330 = 1/10 of depreciable basis.
		single2026, err := specialist.ResolveTaxRulesYear(2026, "single", 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name         string
			baseOrdCents int64
			u1250Cents   int64
			wantRecap    int64
		}{
			{"round", 19177500, 10000000, 2490000},
			{"non_round", 19177503, 10000005, 2490001},
		} {
			depreciableBasis := tc.u1250Cents * 10 // 33/330 = 1/10 -> exact accumulated depreciation == tc.u1250Cents
			landValue := int64(10000000)           // $100,000.00 land
			purchasePrice := depreciableBasis + landValue
			prop := planning.RealEstateProperty{
				ID:            "rental-1250-" + tc.name,
				Name:          "Parity Rental",
				Kind:          "rental",
				Owner:         "Alex Rivera",
				PurchaseDate:  "2023-07-01",
				InServiceDate: "2023-07-01",
				PurchasePrice: planning.USDFromCents(purchasePrice),
				LandValue:     planning.USDFromCents(landValue),
			}
			baseMagi := planning.USDFromCents(0)
			// Sell at original purchasePrice -> realizedGain == accumulatedDepr == u1250Cents (zero excess LTCG).
			res, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
				Property: &prop,
				TaxContext: planning.RealEstateTaxContext{
					TaxYear:                       2026,
					FilingStatus:                  "single",
					BaselineOrdinaryTaxableIncome: planning.USDFromCents(tc.baseOrdCents),
					BaselineMAGI:                  &baseMagi,
				},
				Sale: planning.RealEstateSaleEvent{
					SaleDate:          "2026-04-15",
					GrossSaleProceeds: planning.USDFromCents(purchasePrice),
				},
			})
			if err != nil || res.Status != "complete" || res.Projection == nil {
				t.Fatalf("Group F §1250 %s ProjectRealEstate failed: %+v (%v)", tc.name, res, err)
			}
			wantFromRules, err := single2026.Unrecaptured1250TaxCents(tc.baseOrdCents, tc.u1250Cents)
			if err != nil {
				t.Fatal(err)
			}
			if res.Projection.AccumulatedDepreciation.Cents() != tc.u1250Cents ||
				res.Projection.Unrecaptured1250Gain.Cents() != tc.u1250Cents ||
				res.Projection.RecaptureTax.Cents() != tc.wantRecap ||
				res.Projection.RecaptureTax.Cents() != wantFromRules {
				t.Fatalf("Group F §1250 %s mismatch: depr=%d u1250=%d recap=%d want=%d (rules=%d)",
					tc.name,
					res.Projection.AccumulatedDepreciation.Cents(),
					res.Projection.Unrecaptured1250Gain.Cents(),
					res.Projection.RecaptureTax.Cents(),
					tc.wantRecap, wantFromRules)
			}
		}

		// 2. IRC §121 exclusion caps parity between ProjectRealEstate and TaxRulesYear.
		for _, status := range []string{"single", "married_joint", "head_of_household"} {
			rules, err := specialist.ResolveTaxRulesYear(2026, status, 0)
			if err != nil {
				t.Fatal(err)
			}
			prop := planning.RealEstateProperty{
				ID:                        "primary-121-" + status,
				Name:                      "Parity Home",
				Kind:                      "primary_residence",
				Owner:                     "Alex Rivera",
				PurchaseDate:              "2020-01-15",
				PurchasePrice:             planning.USDFromCents(40000000),
				PrimaryResidenceStartDate: "2020-01-15",
				PrimaryResidenceEndDate:   "2026-07-15",
			}
			baseMagi := planning.USDFromCents(10000000)
			res, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
				Property: &prop,
				TaxContext: planning.RealEstateTaxContext{
					TaxYear:                       2026,
					FilingStatus:                  status,
					BaselineOrdinaryTaxableIncome: planning.USDFromCents(10000000),
					BaselineMAGI:                  &baseMagi,
				},
				Sale: planning.RealEstateSaleEvent{
					SaleDate:          "2026-07-15",
					GrossSaleProceeds: planning.USDFromCents(100000000), // $600k gain > both $250k and $500k caps
				},
			})
			if err != nil || res.Status != "complete" || res.Projection == nil {
				t.Fatalf("Group F §121 %s failed: %+v (%v)", status, res, err)
			}
			if !res.Projection.Section121Eligible ||
				res.Projection.Section121ExclusionCap.Cents() != rules.Section121ExclusionCapCents ||
				res.Projection.Section121Exclusion.Cents() != rules.Section121ExclusionCapCents {
				t.Fatalf("Group F §121 %s cap=%d excl=%d, want %d",
					status, res.Projection.Section121ExclusionCap.Cents(), res.Projection.Section121Exclusion.Cents(), rules.Section121ExclusionCapCents)
			}
		}

		// 3. Supplemental withholding $1M threshold parity between ProjectEquityComp and TaxRulesYear.
		priorSupp := int64(95000000) // $950,000.00
		vestCents := int64(10000001) // $100,000.01
		rsuSupp, err := planning.ProjectEquityComp(ctx, equityRSURequestForParity(t, "single", 0, vestCents, &priorSupp))
		if err != nil || rsuSupp.Status != "complete" || rsuSupp.RSUVest == nil {
			t.Fatalf("Group F supplemental withholding ProjectEquityComp failed: %+v (%v)", rsuSupp, err)
		}
		wantSupp, err := single2026.SupplementalWithholdingCents(priorSupp, vestCents)
		if err != nil {
			t.Fatal(err)
		}
		if rsuSupp.RSUVest.FederalWithheld.Cents() != 2950000 || rsuSupp.RSUVest.FederalWithheld.Cents() != wantSupp {
			t.Fatalf("Group F supplemental withholding = %d, want 2950000 (rules=%d)", rsuSupp.RSUVest.FederalWithheld.Cents(), wantSupp)
		}

		// 4. Mortgage acquisition debt limit parity: omitted AcquisitionDebtLimit uses DefaultMortgageAcquisitionDebtLimitCents(2026).
		defaultLimitCents, err := specialist.DefaultMortgageAcquisitionDebtLimitCents(2026)
		if err != nil || defaultLimitCents != 75000000 {
			t.Fatalf("DefaultMortgageAcquisitionDebtLimitCents(2026) = (%d, %v), want 75000000", defaultLimitCents, err)
		}
		bigBal := planning.USDFromCents(100000000) // $1,000,000.00 (> $750k statutory cap)
		oldRate := 0.07
		remMonths := 300
		zeroPMI := planning.MortgagePMIQuote{Monthly: planning.USDFromCents(0), Months: 0}
		buildRefi := func(limit *planning.USD) planning.MortgageRefinanceRequest {
			return planning.MortgageRefinanceRequest{
				AsOf:                   "2026-06-01",
				CurrentBalance:         &bigBal,
				CurrentAnnualRate:      &oldRate,
				CurrentRemainingMonths: &remMonths,
				NewAnnualRate:          0.055,
				NewTermMonths:          300,
				ClosingCostMode:        "upfront_cash",
				ClosingCosts:           planning.USDFromCents(500000),
				CurrentPMI:             &zeroPMI,
				NewPMI:                 &zeroPMI,
				HorizonMonths:          60,
				FederalTax: &planning.MortgageRefinanceFederalTax{
					MarginalRateBps:      3200,
					Itemizing:            true,
					AcquisitionDebtLimit: limit,
				},
			}
		}
		resDefault, err := planning.CompareMortgageRefinance(ctx, buildRefi(nil))
		if err != nil || resDefault.Status != "complete" || resDefault.AtHorizon.AfterTaxNetWorthSavings == nil {
			t.Fatalf("CompareMortgageRefinance default limit failed: %+v (%v)", resDefault, err)
		}
		explicitDefault := planning.USDFromCents(defaultLimitCents)
		resExplicit750, err := planning.CompareMortgageRefinance(ctx, buildRefi(&explicitDefault))
		if err != nil || resExplicit750.Status != "complete" || resExplicit750.AtHorizon.AfterTaxNetWorthSavings == nil {
			t.Fatalf("CompareMortgageRefinance explicit $750k failed: %+v (%v)", resExplicit750, err)
		}
		if resDefault.AtHorizon.AfterTaxNetWorthSavings.Cents() != resExplicit750.AtHorizon.AfterTaxNetWorthSavings.Cents() ||
			resDefault.AtOldPayoff.AfterTaxNetWorthSavings.Cents() != resExplicit750.AtOldPayoff.AfterTaxNetWorthSavings.Cents() ||
			resDefault.AtFullPayoff.AfterTaxNetWorthSavings.Cents() != resExplicit750.AtFullPayoff.AfterTaxNetWorthSavings.Cents() {
			t.Fatalf("CompareMortgageRefinance default limit drifted from DefaultMortgageAcquisitionDebtLimitCents(2026): default=%+v explicit=%+v",
				resDefault.AtHorizon, resExplicit750.AtHorizon)
		}
		explicit1M := planning.USDFromCents(100000000)
		resExplicit1M, err := planning.CompareMortgageRefinance(ctx, buildRefi(&explicit1M))
		if err != nil || resExplicit1M.Status != "complete" || resExplicit1M.AtHorizon.AfterTaxNetWorthSavings == nil {
			t.Fatalf("CompareMortgageRefinance explicit $1M failed: %+v (%v)", resExplicit1M, err)
		}
		if resDefault.AtHorizon.AfterTaxNetWorthSavings.Cents() == resExplicit1M.AtHorizon.AfterTaxNetWorthSavings.Cents() {
			t.Fatalf("expected $750k default acquisition debt cap to produce different after-tax savings than $1M cap on $1M balance")
		}

		// 5. 2027 indexing (250 bps) vs statutorily unindexed constants.
		s2027, err := specialist.ResolveTaxRulesYear(2027, "single", 250)
		if err != nil {
			t.Fatal(err)
		}
		if s2027.StandardDeductionCents != 1650300 ||
			s2027.AMTExemptionCents != 9235300 ||
			s2027.AMTPhaseoutStartCents != 51250000 ||
			s2027.AMT28BreakpointCents != 25061300 {
			t.Fatalf("Group F 2027 single indexed mismatch: %+v", s2027)
		}
		if s2027.NIITThresholdCents != single2026.NIITThresholdCents ||
			s2027.CapitalLossCapCents != single2026.CapitalLossCapCents ||
			s2027.MortgageAcquisitionDebtLimitCents != single2026.MortgageAcquisitionDebtLimitCents ||
			s2027.Section121ExclusionCapCents != single2026.Section121ExclusionCapCents ||
			s2027.SupplementalWithholdingThresholdCents != single2026.SupplementalWithholdingThresholdCents {
			t.Fatalf("Group F 2027 unindexed constants drifted from 2026")
		}
	})

	t.Run("NegativeInputsAndOverflowSafety", func(t *testing.T) {
		// Negative baseline ordinary income rejected by ProjectEquityComp & ProjectRealEstate.
		negRSU := equityRSURequestForParity(t, "single", -1, 10000, nil)
		if _, err := planning.ProjectEquityComp(ctx, negRSU); err == nil {
			t.Fatal("expected error for negative baselineOrdinaryTaxableIncome in ProjectEquityComp")
		}
		negRE := realEstateInvestmentRequestForParity("single", "2020-01-15", -1, 10000, 0)
		if _, err := planning.ProjectRealEstate(ctx, negRE); err == nil {
			t.Fatal("expected error for negative baselineOrdinaryTaxableIncome in ProjectRealEstate")
		}
		// Negative acquisitionDebtLimit rejected by CompareMortgageRefinance.
		negLimit := planning.USDFromCents(-1)
		bal := planning.USDFromCents(40000000)
		rate := 0.065
		rem := 300
		zeroPMI := planning.MortgagePMIQuote{Monthly: planning.USDFromCents(0), Months: 0}
		if _, err := planning.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
			AsOf:                   "2026-06-01",
			CurrentBalance:         &bal,
			CurrentAnnualRate:      &rate,
			CurrentRemainingMonths: &rem,
			NewAnnualRate:          0.055,
			NewTermMonths:          300,
			ClosingCostMode:        "upfront_cash",
			ClosingCosts:           planning.USDFromCents(300000),
			CurrentPMI:             &zeroPMI,
			NewPMI:                 &zeroPMI,
			HorizonMonths:          60,
			FederalTax: &planning.MortgageRefinanceFederalTax{
				MarginalRateBps:      2400,
				Itemizing:            true,
				AcquisitionDebtLimit: &negLimit,
			},
		}); err == nil || !strings.Contains(err.Error(), "acquisitionDebtLimit") {
			t.Fatalf("expected acquisitionDebtLimit error in CompareMortgageRefinance, got: %v", err)
		}

		// Int64 overflow safety in ProjectEquityComp (baseOrd + grossVest > MaxInt64) and
		// ProjectRealEstate (baseOrd + realizedGain > MaxInt64).
		overflowRSU := equityRSURequestForParity(t, "single", math.MaxInt64-50, 100, nil)
		if _, err := planning.ProjectEquityComp(ctx, overflowRSU); err == nil {
			t.Fatal("expected int64 overflow error in ProjectEquityComp")
		}
		overflowRE := realEstateInvestmentRequestForParity("single", "2020-01-15", math.MaxInt64-50, 10000, 0)
		if _, err := planning.ProjectRealEstate(ctx, overflowRE); err == nil {
			t.Fatal("expected int64 overflow error in ProjectRealEstate")
		}
	})
}
