package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

var wantRealEstateExclusions = []string{
	"capital_loss_deduction_limit",
	"commercial_39yr_macrs",
	"cost_segregation",
	"itemized_deductions",
	"passive_loss_469",
	"section_1031_exchange",
	"section_121_nonqualified_use",
	"section_121_partial_exclusion",
	"state_tax",
}

func assertRealEstateEnvelope(
	t *testing.T,
	res planning.RealEstateProjectionResult,
	wantStatus, wantPropID, wantPropKind string,
) {
	t.Helper()
	if res.Status != wantStatus {
		t.Fatalf("status = %q, want %q (issues=%+v)", res.Status, wantStatus, res.Issues)
	}
	if res.RulesVersion != "2026.7" {
		t.Fatalf("rulesVersion = %q, want 2026.7", res.RulesVersion)
	}
	if res.PropertyID != wantPropID || res.PropertyKind != wantPropKind {
		t.Fatalf("metadata = (%q,%q), want (%q,%q)", res.PropertyID, res.PropertyKind, wantPropID, wantPropKind)
	}
	if !reflect.DeepEqual(res.Exclusions, wantRealEstateExclusions) {
		t.Fatalf("exclusions = %v, want %v", res.Exclusions, wantRealEstateExclusions)
	}
	if res.Issues == nil {
		t.Fatal("issues must never be nil")
	}
	if wantStatus == "complete" {
		if len(res.Issues) != 0 {
			t.Fatalf("complete status must have empty issues, got %+v", res.Issues)
		}
		if res.Projection == nil {
			t.Fatal("complete status must include projection payload")
		}
		return
	}
	if res.Projection != nil {
		t.Fatalf("non-complete status %q must omit projection payload, got %+v", wantStatus, res.Projection)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal non-complete result: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("unmarshal non-complete result: %v", err)
	}
	if _, exists := obj["projection"]; exists {
		t.Fatalf("non-complete JSON must omit projection, got %s", string(raw))
	}
}

func assertProjectionIdentities(t *testing.T, p *planning.RealEstateSaleProjection) {
	t.Helper()
	if p.TotalBasis.Cents()-p.AccumulatedDepreciation.Cents() != p.AdjustedBasis.Cents() {
		t.Fatalf("adjustedBasis identity failed: %s - %s != %s", p.TotalBasis, p.AccumulatedDepreciation, p.AdjustedBasis)
	}
	if p.GrossSaleProceeds.Cents()-p.SellingCosts.Cents()-p.AdjustedBasis.Cents() != p.RealizedGain.Cents() {
		t.Fatalf("realizedGain identity failed: %s - %s - %s != %s", p.GrossSaleProceeds, p.SellingCosts, p.AdjustedBasis, p.RealizedGain)
	}
	if p.RecaptureTax.Cents()+p.FederalCapitalGainsTax.Cents()+p.NIITTax.Cents() != p.TotalFederalTax.Cents() {
		t.Fatalf("totalFederalTax identity failed: %s + %s + %s != %s", p.RecaptureTax, p.FederalCapitalGainsTax, p.NIITTax, p.TotalFederalTax)
	}
	if p.GrossSaleProceeds.Cents()-p.SellingCosts.Cents()-p.LinkedLoanPayoff.Cents()-p.TotalFederalTax.Cents() != p.NetSaleProceeds.Cents() {
		t.Fatalf("netSaleProceeds identity failed: %s - %s - %s - %s != %s", p.GrossSaleProceeds, p.SellingCosts, p.LinkedLoanPayoff, p.TotalFederalTax, p.NetSaleProceeds)
	}
	if p.RealizedGain.Cents() > 0 {
		if p.Unrecaptured1250Gain.Cents()+p.Section121Exclusion.Cents()+p.TaxableCapitalGain.Cents() != p.RealizedGain.Cents() {
			t.Fatalf("gain decomposition identity failed: %s + %s + %s != %s", p.Unrecaptured1250Gain, p.Section121Exclusion, p.TaxableCapitalGain, p.RealizedGain)
		}
	}
}

func TestProjectRealEstateR1PrimaryResidence(t *testing.T) {
	ctx := t.Context()

	t.Run("R1a_single_inline_and_saved_parity", func(t *testing.T) {
		prop := samplePrimaryProperty()
		loanPayoff := usd(t, "220000.00")
		baseMagi := usd(t, "166100.00")
		req := planning.RealEstateProjectionRequest{
			Property:          &prop,
			LoanPayoffBalance: &loanPayoff,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-07-15",
				GrossSaleProceeds: usd(t, "850000.00"),
				SellingCosts:      usd(t, "50000.00"),
			},
		}

		inlineRes, err := planning.ProjectRealEstate(ctx, req)
		if err != nil {
			t.Fatalf("ProjectRealEstate R1a-single failed: %v", err)
		}
		assertRealEstateEnvelope(t, inlineRes, "complete", prop.ID, "primary_residence")
		if inlineRes.PropertyRevision != nil {
			t.Fatalf("inline result must omit propertyRevision, got %v", *inlineRes.PropertyRevision)
		}
		p := inlineRes.Projection
		assertProjectionIdentities(t, p)
		assertUSDExact(t, "totalBasis", p.TotalBasis, "450000.00")
		assertUSDExact(t, "buildingClosingCosts", p.BuildingClosingCosts, "0.00")
		assertUSDExact(t, "depreciableBasis", p.DepreciableBasis, "0.00")
		if p.DepreciationMonths != 0 {
			t.Fatalf("depreciationMonths = %d, want 0", p.DepreciationMonths)
		}
		assertUSDExact(t, "accumulatedDepreciation", p.AccumulatedDepreciation, "0.00")
		assertUSDExact(t, "adjustedBasis", p.AdjustedBasis, "450000.00")
		assertUSDExact(t, "realizedGain", p.RealizedGain, "350000.00")
		if !p.Section121Eligible {
			t.Fatal("expected section121Eligible = true")
		}
		assertUSDExact(t, "section121ExclusionCap", p.Section121ExclusionCap, "250000.00")
		assertUSDExact(t, "section121Exclusion", p.Section121Exclusion, "250000.00")
		assertUSDExact(t, "unrecaptured1250Gain", p.Unrecaptured1250Gain, "0.00")
		assertUSDExact(t, "taxableCapitalGain", p.TaxableCapitalGain, "100000.00")
		if p.CapitalGainTerm != "long_term" {
			t.Fatalf("capitalGainTerm = %q, want long_term", p.CapitalGainTerm)
		}
		assertUSDExact(t, "recaptureTax", p.RecaptureTax, "0.00")
		assertUSDExact(t, "federalCapitalGainsTax", p.FederalCapitalGainsTax, "15000.00")
		assertUSDExact(t, "niitTax", p.NIITTax, "2511.80")
		assertUSDExact(t, "totalFederalTax", p.TotalFederalTax, "17511.80")
		assertUSDExact(t, "linkedLoanPayoff", p.LinkedLoanPayoff, "220000.00")
		assertUSDExact(t, "netSaleProceeds", p.NetSaleProceeds, "562488.20")

		// Saved-property parity and zero mutations.
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		saved, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop})
		if err != nil {
			t.Fatal(err)
		}
		stateBefore, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		savedReq := req
		savedReq.Property = nil
		savedReq.PropertyID = saved.Property.ID
		savedRes, err := h.ProjectRealEstate(ctx, savedReq)
		if err != nil {
			t.Fatalf("Household.ProjectRealEstate R1a-single failed: %v", err)
		}
		assertRealEstateEnvelope(t, savedRes, "complete", prop.ID, "primary_residence")
		if savedRes.PropertyRevision == nil || *savedRes.PropertyRevision != "1" {
			t.Fatalf("propertyRevision = %v, want 1", savedRes.PropertyRevision)
		}
		if !reflect.DeepEqual(savedRes.Projection, inlineRes.Projection) {
			t.Fatalf("saved/inline projection mismatch:\nsaved:  %+v\ninline: %+v", savedRes.Projection, inlineRes.Projection)
		}
		stateAfter, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(stateBefore, stateAfter) {
			t.Fatalf("ProjectRealEstate mutated household state:\nbefore: %+v\nafter:  %+v", stateBefore, stateAfter)
		}
	})

	t.Run("R1b_mfj_full_exclusion_and_omitted_magi", func(t *testing.T) {
		prop := samplePrimaryProperty()
		loanPayoff := usd(t, "220000.00")
		baseMagi := usd(t, "182200.00")
		req := planning.RealEstateProjectionRequest{
			Property:          &prop,
			LoanPayoffBalance: &loanPayoff,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "married_joint",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-07-15",
				GrossSaleProceeds: usd(t, "850000.00"),
				SellingCosts:      usd(t, "50000.00"),
			},
		}

		res, err := planning.ProjectRealEstate(ctx, req)
		if err != nil {
			t.Fatalf("ProjectRealEstate R1b-mfj failed: %v", err)
		}
		assertRealEstateEnvelope(t, res, "complete", prop.ID, "primary_residence")
		p := res.Projection
		assertProjectionIdentities(t, p)
		assertUSDExact(t, "realizedGain", p.RealizedGain, "350000.00")
		assertUSDExact(t, "section121ExclusionCap", p.Section121ExclusionCap, "500000.00")
		assertUSDExact(t, "section121Exclusion", p.Section121Exclusion, "350000.00")
		assertUSDExact(t, "taxableCapitalGain", p.TaxableCapitalGain, "0.00")
		assertUSDExact(t, "federalCapitalGainsTax", p.FederalCapitalGainsTax, "0.00")
		assertUSDExact(t, "niitTax", p.NIITTax, "0.00")
		assertUSDExact(t, "totalFederalTax", p.TotalFederalTax, "0.00")
		assertUSDExact(t, "netSaleProceeds", p.NetSaleProceeds, "580000.00")

		// Omitted baselineMagi with taxable gain == 0 still completes with niitTax $0.00 (AC15).
		reqNoMagi := req
		reqNoMagi.TaxContext.BaselineMAGI = nil
		resNoMagi, err := planning.ProjectRealEstate(ctx, reqNoMagi)
		if err != nil {
			t.Fatalf("R1b-mfj without baselineMagi failed: %v", err)
		}
		assertRealEstateEnvelope(t, resNoMagi, "complete", prop.ID, "primary_residence")
		assertUSDExact(t, "niitTax", resNoMagi.Projection.NIITTax, "0.00")
		assertUSDExact(t, "netSaleProceeds", resNoMagi.Projection.NetSaleProceeds, "580000.00")
	})

	t.Run("failed_2_of_5_year_ownership_and_use_boundaries", func(t *testing.T) {
		baseMagi := usd(t, "166100.00")
		// Case 1: Owned 1 day less than 2 years (2024-07-16..2026-07-15) -> $0.00 exclusion.
		shortOwn := samplePrimaryProperty()
		shortOwn.PurchaseDate = "2024-07-16"
		shortOwn.PrimaryResidenceStartDate = "2024-07-16"
		shortOwn.PrimaryResidenceEndDate = "2026-07-15"
		resFailOwn, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &shortOwn,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-07-15",
				GrossSaleProceeds: usd(t, "850000.00"),
				SellingCosts:      usd(t, "50000.00"),
			},
		})
		if err != nil {
			t.Fatalf("failed 2-of-5 ownership test errored: %v", err)
		}
		assertRealEstateEnvelope(t, resFailOwn, "complete", shortOwn.ID, "primary_residence")
		if resFailOwn.Projection.Section121Eligible {
			t.Fatal("expected section121Eligible = false when owned 1 day short of 2 years")
		}
		assertUSDExact(t, "section121ExclusionCap", resFailOwn.Projection.Section121ExclusionCap, "0.00")
		assertUSDExact(t, "section121Exclusion", resFailOwn.Projection.Section121Exclusion, "0.00")
		assertUSDExact(t, "taxableCapitalGain", resFailOwn.Projection.TaxableCapitalGain, "350000.00")
		// All $350,000 gain is LTCG in 15% bracket ($150k..$500k <= $545.5k): $52,500.00 LTCG.
		// MAGI = $166,100 + $350,000 = $516,100; NIIT = 3.8% * ($516,100 - $200,000) = 3.8% * $316,100 = $12,011.80.
		assertUSDExact(t, "federalCapitalGainsTax", resFailOwn.Projection.FederalCapitalGainsTax, "52500.00")
		assertUSDExact(t, "niitTax", resFailOwn.Projection.NIITTax, "12011.80")
		assertUSDExact(t, "totalFederalTax", resFailOwn.Projection.TotalFederalTax, "64511.80")
		assertProjectionIdentities(t, resFailOwn.Projection)

		// Exact 2-year ownership anniversary (2024-07-15..2026-07-15) -> eligible!
		exactOwn := shortOwn
		exactOwn.PurchaseDate = "2024-07-15"
		exactOwn.PrimaryResidenceStartDate = "2024-07-15"
		resPassOwn, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &exactOwn,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-07-15",
				GrossSaleProceeds: usd(t, "850000.00"),
				SellingCosts:      usd(t, "50000.00"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !resPassOwn.Projection.Section121Eligible {
			t.Fatal("expected section121Eligible = true on exact 2-year anniversary")
		}
		assertUSDExact(t, "section121Exclusion", resPassOwn.Projection.Section121Exclusion, "250000.00")

		// Case 2: Owned > 5 years, moved out 1 day too early for 2-of-5 use window.
		// Sale 2026-07-15 -> 5-year window [2021-07-15, 2026-07-15].
		// Primary use 2018-01-15..2023-07-14 -> clamped [2021-07-15, 2023-07-14] (1 day short of 2yr).
		staleUse := samplePrimaryProperty()
		staleUse.PurchaseDate = "2018-01-15"
		staleUse.PrimaryResidenceStartDate = "2018-01-15"
		staleUse.PrimaryResidenceEndDate = "2023-07-14"
		resFailUse, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &staleUse,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-07-15",
				GrossSaleProceeds: usd(t, "850000.00"),
				SellingCosts:      usd(t, "50000.00"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if resFailUse.Projection.Section121Eligible {
			t.Fatal("expected section121Eligible = false when primary use inside 5-year window is 1 day short")
		}
		assertUSDExact(t, "section121Exclusion", resFailUse.Projection.Section121Exclusion, "0.00")

		// One day later (2023-07-15) -> exactly 2 years inside [2021-07-15, 2026-07-15] -> eligible!
		staleUse.PrimaryResidenceEndDate = "2023-07-15"
		resPassUse, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &staleUse,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-07-15",
				GrossSaleProceeds: usd(t, "850000.00"),
				SellingCosts:      usd(t, "50000.00"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !resPassUse.Projection.Section121Eligible {
			t.Fatal("expected section121Eligible = true on exact 2-year use boundary inside 5-year window")
		}
		assertUSDExact(t, "section121Exclusion", resPassUse.Projection.Section121Exclusion, "250000.00")

		// Case 3: Leap-year Rev. Rul. 66-5 boundary (2024-02-29 -> 2026-02-28 eligible vs 2026-02-27 ineligible).
		leapProp := samplePrimaryProperty()
		leapProp.PurchaseDate = "2024-02-29"
		leapProp.PrimaryResidenceStartDate = "2024-02-29"
		leapProp.PrimaryResidenceEndDate = "2026-02-28"
		resLeapBefore, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &leapProp,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-02-27",
				GrossSaleProceeds: usd(t, "500000.00"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if resLeapBefore.Projection.Section121Eligible {
			t.Fatal("expected leap-year 2026-02-27 to fail 2-year test")
		}
		resLeapOn, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &leapProp,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-02-28",
				GrossSaleProceeds: usd(t, "500000.00"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !resLeapOn.Projection.Section121Eligible {
			t.Fatal("expected leap-year 2026-02-28 (Rev. Rul. 66-5 clamped anniversary) to pass 2-year test")
		}
	})

	t.Run("loss_sale_completes_without_baseline_magi", func(t *testing.T) {
		prop := samplePrimaryProperty() // $450,000 total basis
		res, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-07-15",
				GrossSaleProceeds: usd(t, "420000.00"),
				SellingCosts:      usd(t, "20000.00"),
			},
		})
		if err != nil {
			t.Fatalf("loss sale failed: %v", err)
		}
		assertRealEstateEnvelope(t, res, "complete", prop.ID, "primary_residence")
		p := res.Projection
		assertProjectionIdentities(t, p)
		assertUSDExact(t, "realizedGain", p.RealizedGain, "-50000.00")
		assertUSDExact(t, "section121Exclusion", p.Section121Exclusion, "0.00")
		assertUSDExact(t, "taxableCapitalGain", p.TaxableCapitalGain, "0.00")
		assertUSDExact(t, "niitTax", p.NIITTax, "0.00")
		assertUSDExact(t, "totalFederalTax", p.TotalFederalTax, "0.00")
		assertUSDExact(t, "netSaleProceeds", p.NetSaleProceeds, "400000.00")
	})

	t.Run("head_of_household_uses_250k_cap", func(t *testing.T) {
		prop := samplePrimaryProperty()
		baseMagi := usd(t, "166100.00")
		res, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "head_of_household",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-07-15",
				GrossSaleProceeds: usd(t, "850000.00"),
				SellingCosts:      usd(t, "50000.00"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		assertRealEstateEnvelope(t, res, "complete", prop.ID, "primary_residence")
		assertUSDExact(t, "section121ExclusionCap", res.Projection.Section121ExclusionCap, "250000.00")
		assertUSDExact(t, "section121Exclusion", res.Projection.Section121Exclusion, "250000.00")
		assertUSDExact(t, "federalCapitalGainsTax", res.Projection.FederalCapitalGainsTax, "15000.00")
		assertUSDExact(t, "niitTax", res.Projection.NIITTax, "2511.80")
	})
}

func TestProjectRealEstateR2RentalAndLiveLenderLoan(t *testing.T) {
	ctx := t.Context()

	stores := []struct {
		name string
		open func(t *testing.T) *planning.Household
	}{
		{"memory", func(t *testing.T) *planning.Household {
			h, err := planning.WithStore(memory.New())
			if err != nil {
				t.Fatal(err)
			}
			return h
		}},
		{"sqlite", func(t *testing.T) *planning.Household {
			requireSQLite(t)
			h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "re-r2.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = h.Close() })
			return h
		}},
	}

	for _, st := range stores {
		t.Run(st.name+"_R2_live_lender_loan_and_inline_parity", func(t *testing.T) {
			h := st.open(t)

			// Open $400,000 LenderLoan on 2021-03-01 and record $50,000 principal payment
			// before saleDate (2026-06-15) plus a post-sale payment (2026-07-01) that
			// must NOT reduce payoff as of 2026-06-15.
			if _, err := h.SetOpeningCash(ctx, "2021-03-01", usd(t, "200000.00"), ""); err != nil {
				t.Fatal(err)
			}
			loan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:        "maple-mortgage",
				Date:      "2021-03-01",
				Principal: usd(t, "400000.00"),
			})
			if err != nil {
				t.Fatal(err)
			}
			payBefore, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          "maple-pay-2025",
				Destination: "checking",
				Date:        "2025-12-01",
				Payee:       "Maple Lender",
				Amount:      usd(t, "-65000.00"),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				LoanID:      loan.ID,
				Destination: "checking",
				FITID:       payBefore.FITID,
				Revision:    payBefore.Revision,
				Principal:   usd(t, "50000.00"),
				Interest:    usd(t, "15000.00"),
			}); err != nil {
				t.Fatal(err)
			}
			payAfter, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          "maple-pay-after-sale",
				Destination: "checking",
				Date:        "2026-07-01",
				Payee:       "Maple Lender",
				Amount:      usd(t, "-12000.00"),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				LoanID:      loan.ID,
				Destination: "checking",
				FITID:       payAfter.FITID,
				Revision:    payAfter.Revision,
				Principal:   usd(t, "10000.00"),
				Interest:    usd(t, "2000.00"),
			}); err != nil {
				t.Fatal(err)
			}

			prop := sampleRentalProperty(loan.ID)
			saved, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop})
			if err != nil {
				t.Fatal(err)
			}
			stateBefore, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			baseMagi := usd(t, "196100.00")
			savedRes, err := h.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
				PropertyID: saved.Property.ID,
				TaxContext: planning.RealEstateTaxContext{
					TaxYear:                       2026,
					FilingStatus:                  "single",
					BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
					BaselineMAGI:                  &baseMagi,
				},
				Sale: planning.RealEstateSaleEvent{
					SaleDate:          "2026-06-15",
					GrossSaleProceeds: usd(t, "620000.00"),
					SellingCosts:      usd(t, "37200.00"),
				},
			})
			if err != nil {
				t.Fatalf("Household.ProjectRealEstate R2 failed: %v", err)
			}
			assertRealEstateEnvelope(t, savedRes, "complete", prop.ID, "rental")
			if savedRes.PropertyRevision == nil || *savedRes.PropertyRevision != "1" {
				t.Fatalf("propertyRevision = %v, want 1", savedRes.PropertyRevision)
			}
			if savedRes.LenderLoanID != loan.ID {
				t.Fatalf("lenderLoanId = %q, want %q", savedRes.LenderLoanID, loan.ID)
			}

			p := savedRes.Projection
			assertProjectionIdentities(t, p)
			assertUSDExact(t, "totalBasis", p.TotalBasis, "515000.00")
			assertUSDExact(t, "buildingClosingCosts", p.BuildingClosingCosts, "12000.00")
			assertUSDExact(t, "depreciableBasis", p.DepreciableBasis, "412000.00")
			if p.DepreciationMonths != 63 {
				t.Fatalf("depreciationMonths = %d, want 63", p.DepreciationMonths)
			}
			assertUSDExact(t, "accumulatedDepreciation", p.AccumulatedDepreciation, "78654.55")
			assertUSDExact(t, "adjustedBasis", p.AdjustedBasis, "436345.45")
			assertUSDExact(t, "realizedGain", p.RealizedGain, "146454.55")
			if p.Section121Eligible {
				t.Fatal("rental property must have section121Eligible = false")
			}
			assertUSDExact(t, "section121ExclusionCap", p.Section121ExclusionCap, "0.00")
			assertUSDExact(t, "section121Exclusion", p.Section121Exclusion, "0.00")
			assertUSDExact(t, "unrecaptured1250Gain", p.Unrecaptured1250Gain, "78654.55")
			assertUSDExact(t, "taxableCapitalGain", p.TaxableCapitalGain, "67800.00")
			if p.CapitalGainTerm != "long_term" {
				t.Fatalf("capitalGainTerm = %q, want long_term", p.CapitalGainTerm)
			}
			assertUSDExact(t, "recaptureTax", p.RecaptureTax, "19445.89")
			assertUSDExact(t, "federalCapitalGainsTax", p.FederalCapitalGainsTax, "10170.00")
			assertUSDExact(t, "niitTax", p.NIITTax, "5417.07")
			assertUSDExact(t, "totalFederalTax", p.TotalFederalTax, "35032.96")
			assertUSDExact(t, "linkedLoanPayoff", p.LinkedLoanPayoff, "350000.00")
			assertUSDExact(t, "netSaleProceeds", p.NetSaleProceeds, "197767.04")

			// Verify zero household mutations.
			stateAfter, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(stateBefore, stateAfter) {
				t.Fatalf("ProjectRealEstate mutated household state:\nbefore: %+v\nafter:  %+v", stateBefore, stateAfter)
			}
			recAfter, err := h.GetRealEstateProperty(ctx, saved.Property.ID)
			if err != nil || recAfter.Revision != saved.Revision {
				t.Fatalf("property revision changed: %+v (%v)", recAfter, err)
			}

			// Verify inline/saved parity (standalone ProjectRealEstate without DB).
			inlineProp := sampleRentalProperty("")
			inlinePayoff := usd(t, "350000.00")
			inlineRes, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
				Property:          &inlineProp,
				LoanPayoffBalance: &inlinePayoff,
				TaxContext: planning.RealEstateTaxContext{
					TaxYear:                       2026,
					FilingStatus:                  "single",
					BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
					BaselineMAGI:                  &baseMagi,
				},
				Sale: planning.RealEstateSaleEvent{
					SaleDate:          "2026-06-15",
					GrossSaleProceeds: usd(t, "620000.00"),
					SellingCosts:      usd(t, "37200.00"),
				},
			})
			if err != nil {
				t.Fatalf("standalone ProjectRealEstate R2 failed: %v", err)
			}
			assertRealEstateEnvelope(t, inlineRes, "complete", inlineProp.ID, "rental")
			if inlineRes.PropertyRevision != nil || inlineRes.LenderLoanID != "" {
				t.Fatalf("inline result unexpected metadata: rev=%v loan=%q", inlineRes.PropertyRevision, inlineRes.LenderLoanID)
			}
			if !reflect.DeepEqual(savedRes.Projection, inlineRes.Projection) {
				t.Fatalf("R2 saved/inline projection mismatch:\nsaved:  %+v\ninline: %+v", savedRes.Projection, inlineRes.Projection)
			}

			// Verify inline property with lenderLoanId against Household resolves the live payoff too.
			inlineWithLoan := sampleRentalProperty(loan.ID)
			hhInlineRes, err := h.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
				Property: &inlineWithLoan,
				TaxContext: planning.RealEstateTaxContext{
					TaxYear:                       2026,
					FilingStatus:                  "single",
					BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
					BaselineMAGI:                  &baseMagi,
				},
				Sale: planning.RealEstateSaleEvent{
					SaleDate:          "2026-06-15",
					GrossSaleProceeds: usd(t, "620000.00"),
					SellingCosts:      usd(t, "37200.00"),
				},
			})
			if err != nil {
				t.Fatalf("Household.ProjectRealEstate inline-with-loan failed: %v", err)
			}
			if hhInlineRes.LenderLoanID != loan.ID || !reflect.DeepEqual(hhInlineRes.Projection, savedRes.Projection) {
				t.Fatalf("inline-with-loan parity mismatch: %+v", hhInlineRes)
			}
		})
	}

	t.Run("same_year_disposal_zero_depreciation_and_short_term_tax", func(t *testing.T) {
		prop := sampleRentalProperty("")
		prop.PurchaseDate = "2026-01-15"
		prop.InServiceDate = "2026-01-15"
		prop.ClosingCosts = usd(t, "0.00")
		baseMagi := usd(t, "160000.00")
		res, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-10-15",
				GrossSaleProceeds: usd(t, "520000.00"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		assertRealEstateEnvelope(t, res, "complete", prop.ID, "rental")
		p := res.Projection
		assertProjectionIdentities(t, p)
		if p.DepreciationMonths != 0 {
			t.Fatalf("same-year disposal must have 0 depreciationMonths, got %d", p.DepreciationMonths)
		}
		assertUSDExact(t, "accumulatedDepreciation", p.AccumulatedDepreciation, "0.00")
		assertUSDExact(t, "unrecaptured1250Gain", p.Unrecaptured1250Gain, "0.00")
		assertUSDExact(t, "taxableCapitalGain", p.TaxableCapitalGain, "20000.00")
		if p.CapitalGainTerm != "short_term" {
			t.Fatalf("capitalGainTerm = %q, want short_term", p.CapitalGainTerm)
		}
		// $20,000 STCG stacked at 24% bracket ($150k..$170k <= $201,775): $4,800.00.
		assertUSDExact(t, "federalCapitalGainsTax", p.FederalCapitalGainsTax, "4800.00")
		assertUSDExact(t, "niitTax", p.NIITTax, "0.00") // $160k + $20k = $180k <= $200k
	})

	t.Run("fully_depreciated_capped_at_depreciable_basis", func(t *testing.T) {
		prop := sampleRentalProperty("")
		prop.PurchaseDate = "1995-01-15"
		prop.InServiceDate = "1995-01-15"
		baseMagi := usd(t, "100000.00")
		res, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "0.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-07-15",
				GrossSaleProceeds: usd(t, "600000.00"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		p := res.Projection
		assertProjectionIdentities(t, p)
		if p.DepreciationMonths != 378 {
			t.Fatalf("depreciationMonths = %d, want 378", p.DepreciationMonths)
		}
		assertUSDExact(t, "accumulatedDepreciation", p.AccumulatedDepreciation, "412000.00")
		assertUSDExact(t, "adjustedBasis", p.AdjustedBasis, "103000.00")
	})

	t.Run("low_bracket_recapture_below_25_percent_cap_and_partial_gain", func(t *testing.T) {
		prop := sampleRentalProperty("")
		prop.ClosingCosts = usd(t, "0.00")
		// Depreciable basis = $400,000; 63 mos -> 40000000 * 63 / 330 = 7636363.636... -> $76,363.64
		// Adjusted basis = $500,000 - $76,363.64 = $423,636.36
		// Sale at $433,636.36 -> realized gain = $10,000.00 (< accumulated depreciation)
		// Unrecaptured §1250 = $10,000.00; baseOrd = $0.00 -> single 10% bracket (up to $12,400) -> $1,000.00!
		baseMagi := usd(t, "50000.00")
		res, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "0.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-06-15",
				GrossSaleProceeds: usd(t, "433636.36"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		p := res.Projection
		assertProjectionIdentities(t, p)
		assertUSDExact(t, "accumulatedDepreciation", p.AccumulatedDepreciation, "76363.64")
		assertUSDExact(t, "realizedGain", p.RealizedGain, "10000.00")
		assertUSDExact(t, "unrecaptured1250Gain", p.Unrecaptured1250Gain, "10000.00")
		assertUSDExact(t, "taxableCapitalGain", p.TaxableCapitalGain, "0.00")
		assertUSDExact(t, "recaptureTax", p.RecaptureTax, "1000.00")
		assertUSDExact(t, "federalCapitalGainsTax", p.FederalCapitalGainsTax, "0.00")
		assertUSDExact(t, "niitTax", p.NIITTax, "0.00")
	})
}

func TestProjectRealEstateR3ConvertedResidence(t *testing.T) {
	ctx := t.Context()
	prop := sampleConvertedProperty()
	baseMagi := usd(t, "196100.00")
	req := planning.RealEstateProjectionRequest{
		Property: &prop,
		TaxContext: planning.RealEstateTaxContext{
			TaxYear:                       2026,
			FilingStatus:                  "single",
			BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
			BaselineMAGI:                  &baseMagi,
		},
		Sale: planning.RealEstateSaleEvent{
			SaleDate:          "2026-07-15",
			GrossSaleProceeds: usd(t, "600000.00"),
			SellingCosts:      usd(t, "30000.00"),
		},
	}

	res, err := planning.ProjectRealEstate(ctx, req)
	if err != nil {
		t.Fatalf("ProjectRealEstate R3 failed: %v", err)
	}
	assertRealEstateEnvelope(t, res, "complete", prop.ID, "converted_residence")
	p := res.Projection
	assertProjectionIdentities(t, p)
	assertUSDExact(t, "totalBasis", p.TotalBasis, "400000.00")
	assertUSDExact(t, "buildingClosingCosts", p.BuildingClosingCosts, "0.00")
	assertUSDExact(t, "depreciableBasis", p.DepreciableBasis, "320000.00")
	if p.DepreciationMonths != 30 {
		t.Fatalf("depreciationMonths = %d, want 30", p.DepreciationMonths)
	}
	assertUSDExact(t, "accumulatedDepreciation", p.AccumulatedDepreciation, "29090.91")
	assertUSDExact(t, "adjustedBasis", p.AdjustedBasis, "370909.09")
	assertUSDExact(t, "realizedGain", p.RealizedGain, "199090.91")
	if !p.Section121Eligible {
		t.Fatal("expected section121Eligible = true for R3")
	}
	assertUSDExact(t, "section121ExclusionCap", p.Section121ExclusionCap, "250000.00")
	assertUSDExact(t, "unrecaptured1250Gain", p.Unrecaptured1250Gain, "29090.91")
	assertUSDExact(t, "section121Exclusion", p.Section121Exclusion, "170000.00")
	assertUSDExact(t, "taxableCapitalGain", p.TaxableCapitalGain, "0.00")
	assertUSDExact(t, "recaptureTax", p.RecaptureTax, "7054.98")
	assertUSDExact(t, "federalCapitalGainsTax", p.FederalCapitalGainsTax, "0.00")
	assertUSDExact(t, "niitTax", p.NIITTax, "957.25")
	assertUSDExact(t, "totalFederalTax", p.TotalFederalTax, "8012.23")
	assertUSDExact(t, "linkedLoanPayoff", p.LinkedLoanPayoff, "0.00")
	assertUSDExact(t, "netSaleProceeds", p.NetSaleProceeds, "561987.77")

	// Saved parity check for R3.
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop}); err != nil {
		t.Fatal(err)
	}
	savedReq := req
	savedReq.Property = nil
	savedReq.PropertyID = prop.ID
	savedRes, err := h.ProjectRealEstate(ctx, savedReq)
	if err != nil {
		t.Fatal(err)
	}
	if savedRes.PropertyRevision == nil || *savedRes.PropertyRevision != "1" || !reflect.DeepEqual(savedRes.Projection, res.Projection) {
		t.Fatalf("R3 saved/inline mismatch: %+v vs %+v", savedRes, res)
	}

	t.Run("converted_failing_2_of_5_with_pro_rata_closing_and_improvements", func(t *testing.T) {
		// Lived 2018-01-15..2022-01-15, rented 2022-01-15..2026-07-15 (54 mos).
		// 5-year window ending 2026-07-15 is [2021-07-15, 2026-07-15] -> only 6 mos primary use -> ineligible.
		// Purchase $300k, land $100k, closing $10k -> buildingClosing = round(10k * 200k / 300k) = $6,666.67.
		// Improvements $20k -> depreciableBasis = $200,000 + $6,666.67 + $20,000 = $226,666.67.
		// TotalBasis = $330,000.00.
		// AccumDepr = round(22666667 * 54 / 330) = round(1224000018 / 330) = round(3709090.9636...) = $37,090.91.
		conv := planning.RealEstateProperty{
			ID:                        "converted-pro-rata",
			Name:                      "Pro Rata Converted",
			Kind:                      "converted_residence",
			Owner:                     "Alex",
			PurchaseDate:              "2018-01-15",
			PurchasePrice:             usd(t, "300000.00"),
			ClosingCosts:              usd(t, "10000.00"),
			LandValue:                 usd(t, "100000.00"),
			CapitalImprovements:       usd(t, "20000.00"),
			PrimaryResidenceStartDate: "2018-01-15",
			PrimaryResidenceEndDate:   "2022-01-15",
			InServiceDate:             "2022-01-15",
		}
		res2, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &conv,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "500000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-07-15",
				GrossSaleProceeds: usd(t, "450000.00"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		assertRealEstateEnvelope(t, res2, "complete", conv.ID, "converted_residence")
		p2 := res2.Projection
		assertProjectionIdentities(t, p2)
		if p2.Section121Eligible {
			t.Fatal("expected converted residence with only 6 mos in 5-year window to be ineligible for §121")
		}
		assertUSDExact(t, "totalBasis", p2.TotalBasis, "330000.00")
		assertUSDExact(t, "buildingClosingCosts", p2.BuildingClosingCosts, "6666.67")
		assertUSDExact(t, "depreciableBasis", p2.DepreciableBasis, "226666.67")
		if p2.DepreciationMonths != 54 {
			t.Fatalf("depreciationMonths = %d, want 54", p2.DepreciationMonths)
		}
		assertUSDExact(t, "accumulatedDepreciation", p2.AccumulatedDepreciation, "37090.91")
		assertUSDExact(t, "adjustedBasis", p2.AdjustedBasis, "292909.09")
		assertUSDExact(t, "realizedGain", p2.RealizedGain, "157090.91")
		assertUSDExact(t, "unrecaptured1250Gain", p2.Unrecaptured1250Gain, "37090.91")
		assertUSDExact(t, "section121Exclusion", p2.Section121Exclusion, "0.00")
		assertUSDExact(t, "taxableCapitalGain", p2.TaxableCapitalGain, "120000.00")
		// baseOrd $500k -> u1250 $37,090.91 at 25% cap = $9,272.73 ($9,272.7275 half-away-from-zero).
		assertUSDExact(t, "recaptureTax", p2.RecaptureTax, "9272.73")
		// LTCG $120,000 stacked above $537,090.91 (single 15% top = $545,500.00):
		// $8,409.09 at 15% ($1,261.3635) + $111,590.91 at 20% ($22,318.1820) = $23,579.5455 -> $23,579.55.
		assertUSDExact(t, "federalCapitalGainsTax", p2.FederalCapitalGainsTax, "23579.55")
	})

	t.Run("context_canceled_and_nil_household", func(t *testing.T) {
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := planning.ProjectRealEstate(canceledCtx, req); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		var nilHH *planning.Household
		if _, err := nilHH.ProjectRealEstate(canceledCtx, req); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled on nil household, got %v", err)
		}
		_, err := nilHH.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			PropertyID: prop.ID, TaxContext: req.TaxContext, Sale: req.Sale,
		})
		assertRealEstateInvalidPointer(t, err, "/propertyId")
	})
}

func TestProjectRealEstateFailClosedBoundaries(t *testing.T) {
	ctx := t.Context()
	baseMagi := usd(t, "196100.00")

	t.Run("unsupported_tax_years", func(t *testing.T) {
		for _, yr := range []int{2025, 2027} {
			prop := samplePrimaryProperty()
			prop.PrimaryResidenceEndDate = "2025-07-15"
			saleDate := "2025-07-15"
			if yr == 2027 {
				saleDate = "2027-07-15"
			}
			res, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
				Property: &prop,
				TaxContext: planning.RealEstateTaxContext{
					TaxYear:                       yr,
					FilingStatus:                  "single",
					BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
					BaselineMAGI:                  &baseMagi,
				},
				Sale: planning.RealEstateSaleEvent{
					SaleDate:          saleDate,
					GrossSaleProceeds: usd(t, "850000.00"),
				},
			})
			if err != nil {
				t.Fatalf("taxYear %d unexpected error: %v", yr, err)
			}
			assertRealEstateEnvelope(t, res, "unsupported", prop.ID, "primary_residence")
			if len(res.Issues) != 1 || res.Issues[0].Code != "unsupported_tax_year" || res.Issues[0].Pointer != "/taxContext/taxYear" {
				t.Fatalf("taxYear %d issues = %+v", yr, res.Issues)
			}
		}
	})

	t.Run("unsupported_married_separate", func(t *testing.T) {
		prop := samplePrimaryProperty()
		res, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "married_separate",
				BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-07-15",
				GrossSaleProceeds: usd(t, "850000.00"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		assertRealEstateEnvelope(t, res, "unsupported", prop.ID, "primary_residence")
		if len(res.Issues) != 1 || res.Issues[0].Code != "unsupported_filing_status" || res.Issues[0].Pointer != "/taxContext/filingStatus" {
			t.Fatalf("married_separate issues = %+v", res.Issues)
		}
	})

	t.Run("unsupported_required_tax_treatments", func(t *testing.T) {
		prop := samplePrimaryProperty()
		for _, treatment := range wantRealEstateExclusions {
			res, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
				Property: &prop,
				TaxContext: planning.RealEstateTaxContext{
					TaxYear:                       2026,
					FilingStatus:                  "single",
					BaselineOrdinaryTaxableIncome: usd(t, "150000.00"),
					BaselineMAGI:                  &baseMagi,
				},
				Sale: planning.RealEstateSaleEvent{
					SaleDate:          "2026-07-15",
					GrossSaleProceeds: usd(t, "850000.00"),
				},
				RequiredTaxTreatments: []string{treatment},
			})
			if err != nil {
				t.Fatalf("treatment %q unexpected error: %v", treatment, err)
			}
			assertRealEstateEnvelope(t, res, "unsupported", prop.ID, "primary_residence")
			if len(res.Issues) != 1 || res.Issues[0].Code != "unsupported_tax_treatment" || res.Issues[0].Pointer != "/requiredTaxTreatments/0" {
				t.Fatalf("treatment %q issues = %+v", treatment, res.Issues)
			}
		}
	})

	t.Run("unsupported_converted_pre_residence_nonqualified_use", func(t *testing.T) {
		// Rental first (2020-01-15), then moved in as primary residence (2023-01-15..2026-07-15).
		prop := sampleConvertedProperty()
		prop.InServiceDate = "2020-01-15"
		prop.PrimaryResidenceStartDate = "2023-01-15"
		prop.PrimaryResidenceEndDate = "2026-07-15"

		inlineRes, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-07-15",
				GrossSaleProceeds: usd(t, "600000.00"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		assertRealEstateEnvelope(t, inlineRes, "unsupported", prop.ID, "converted_residence")
		if len(inlineRes.Issues) != 1 || inlineRes.Issues[0].Code != "section_121_nonqualified_use" || inlineRes.Issues[0].Pointer != "/property/inServiceDate" {
			t.Fatalf("inline nonqualified use issues = %+v", inlineRes.Issues)
		}

		// Same check for saved property -> pointer /propertyId.
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop}); err != nil {
			t.Fatal(err)
		}
		savedRes, err := h.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			PropertyID: prop.ID,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-07-15",
				GrossSaleProceeds: usd(t, "600000.00"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		assertRealEstateEnvelope(t, savedRes, "unsupported", prop.ID, "converted_residence")
		if len(savedRes.Issues) != 1 || savedRes.Issues[0].Code != "section_121_nonqualified_use" || savedRes.Issues[0].Pointer != "/propertyId" {
			t.Fatalf("saved nonqualified use issues = %+v", savedRes.Issues)
		}

		// Overlapping rental during primary-residence period also triggers unsupported.
		overlap := sampleConvertedProperty()
		overlap.InServiceDate = "2022-06-01"
		overlapRes, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &overlap,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
				BaselineMAGI:                  &baseMagi,
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-07-15",
				GrossSaleProceeds: usd(t, "600000.00"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		assertRealEstateEnvelope(t, overlapRes, "unsupported", overlap.ID, "converted_residence")
		if len(overlapRes.Issues) != 1 || overlapRes.Issues[0].Code != "section_121_nonqualified_use" {
			t.Fatalf("overlap nonqualified use issues = %+v", overlapRes.Issues)
		}
	})

	t.Run("insufficient_input_missing_baseline_magi_when_taxable_gain_positive", func(t *testing.T) {
		cases := []struct {
			name string
			prop planning.RealEstateProperty
			sale planning.RealEstateSaleEvent
		}{
			{
				name: "R1a_taxable_ltcg_only",
				prop: samplePrimaryProperty(),
				sale: planning.RealEstateSaleEvent{
					SaleDate:          "2026-07-15",
					GrossSaleProceeds: usd(t, "850000.00"),
					SellingCosts:      usd(t, "50000.00"),
				},
			},
			{
				name: "R2_recapture_and_ltcg",
				prop: sampleRentalProperty(""),
				sale: planning.RealEstateSaleEvent{
					SaleDate:          "2026-06-15",
					GrossSaleProceeds: usd(t, "620000.00"),
					SellingCosts:      usd(t, "37200.00"),
				},
			},
			{
				name: "R3_recapture_only_zero_ltcg",
				prop: sampleConvertedProperty(),
				sale: planning.RealEstateSaleEvent{
					SaleDate:          "2026-07-15",
					GrossSaleProceeds: usd(t, "600000.00"),
					SellingCosts:      usd(t, "30000.00"),
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				res, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
					Property: &tc.prop,
					TaxContext: planning.RealEstateTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
					},
					Sale: tc.sale,
				})
				if err != nil {
					t.Fatal(err)
				}
				assertRealEstateEnvelope(t, res, "insufficient_input", tc.prop.ID, tc.prop.Kind)
				if len(res.Issues) != 1 || res.Issues[0].Code != "missing_baseline_magi" || res.Issues[0].Pointer != "/taxContext/baselineMagi" {
					t.Fatalf("missing baselineMagi issues = %+v", res.Issues)
				}
			})
		}
	})
}

func TestProjectRealEstateInvalidInputsAndLoanErrors(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}

	// Setup saved active loan, saved archived loan (archived after property linkage), and saved property.
	activeLoan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:        "later-loan",
		Date:      "2026-07-01",
		Principal: usd(t, "300000.00"),
	})
	if err != nil {
		t.Fatal(err)
	}
	toArchiveLoan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:        "archived-loan",
		Date:      "2021-03-01",
		Principal: usd(t, "300000.00"),
	})
	if err != nil {
		t.Fatal(err)
	}
	propWithLaterLoan := sampleRentalProperty(activeLoan.ID)
	propWithLaterLoan.ID = "rental-later-loan"
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: propWithLaterLoan}); err != nil {
		t.Fatal(err)
	}
	propWithArchivedLoan := sampleRentalProperty(toArchiveLoan.ID)
	propWithArchivedLoan.ID = "rental-archived-loan"
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: propWithArchivedLoan}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ArchiveLenderLoan(ctx, toArchiveLoan.ID, toArchiveLoan.Revision); err != nil {
		t.Fatal(err)
	}

	baseMagi := usd(t, "196100.00")
	validTC := planning.RealEstateTaxContext{
		TaxYear:                       2026,
		FilingStatus:                  "single",
		BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
		BaselineMAGI:                  &baseMagi,
	}
	validSale := planning.RealEstateSaleEvent{
		SaleDate:          "2026-06-15",
		GrossSaleProceeds: usd(t, "620000.00"),
		SellingCosts:      usd(t, "37200.00"),
	}

	t.Run("strict_json_decoding", func(t *testing.T) {
		var req planning.RealEstateProjectionRequest
		err := json.Unmarshal([]byte(`{"unknownField":1}`), &req)
		assertRealEstateInvalidPointer(t, err, "/unknownField")

		err = json.Unmarshal([]byte(`{"propertyId":"   ","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"amount":"0","currency":"USD"}},"sale":{"saleDate":"2026-06-15","grossSaleProceeds":{"amount":"100","currency":"USD"}}}`), &req)
		assertRealEstateInvalidPointer(t, err, "/propertyId")

		err = json.Unmarshal([]byte(`{"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"amount":"0","currency":"USD"},"extra":1},"sale":{"saleDate":"2026-06-15","grossSaleProceeds":{"amount":"100","currency":"USD"}}}`), &req)
		assertRealEstateInvalidPointer(t, err, "/taxContext/extra")

		err = json.Unmarshal([]byte(`{"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"amount":"0","currency":"USD"}},"sale":{"saleDate":"  ","grossSaleProceeds":{"amount":"100","currency":"USD"}}}`), &req)
		assertRealEstateInvalidPointer(t, err, "/sale/saleDate")

		err = json.Unmarshal([]byte(`{"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"amount":"0","currency":"USD"}},"sale":{"saleDate":"2026-06-15","grossSaleProceeds":{"amount":"100","currency":"USD"},"bogus":true}}`), &req)
		assertRealEstateInvalidPointer(t, err, "/sale/bogus")
	})

	t.Run("property_and_loan_conflicts", func(t *testing.T) {
		prop := samplePrimaryProperty()
		// Both propertyId and property.
		_, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			PropertyID: prop.ID, Property: &prop, TaxContext: validTC, Sale: validSale,
		})
		assertRealEstateInvalidPointer(t, err, "/propertyId")

		_, err = h.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			PropertyID: prop.ID, Property: &prop, TaxContext: validTC, Sale: validSale,
		})
		assertRealEstateInvalidPointer(t, err, "/propertyId")

		// Neither propertyId nor property.
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			TaxContext: validTC, Sale: validSale,
		})
		assertRealEstateInvalidPointer(t, err, "/property")

		_, err = h.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			TaxContext: validTC, Sale: validSale,
		})
		assertRealEstateInvalidPointer(t, err, "/property")

		// Standalone with propertyId.
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			PropertyID: prop.ID, TaxContext: validTC, Sale: validSale,
		})
		assertRealEstateInvalidPointer(t, err, "/propertyId")

		// Standalone with inline property.lenderLoanId.
		rentalWithLoan := sampleRentalProperty(activeLoan.ID)
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &rentalWithLoan, TaxContext: validTC, Sale: validSale,
		})
		assertRealEstateInvalidPointer(t, err, "/property/lenderLoanId")

		// Both loanPayoffBalance and lenderLoanId (saved & inline).
		payoff := usd(t, "100000.00")
		_, err = h.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			PropertyID: propWithLaterLoan.ID, LoanPayoffBalance: &payoff, TaxContext: validTC,
			Sale: planning.RealEstateSaleEvent{SaleDate: "2026-08-01", GrossSaleProceeds: usd(t, "620000.00")},
		})
		assertRealEstateInvalidPointer(t, err, "/loanPayoffBalance")

		_, err = h.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &rentalWithLoan, LoanPayoffBalance: &payoff, TaxContext: validTC, Sale: validSale,
		})
		assertRealEstateInvalidPointer(t, err, "/loanPayoffBalance")

		// Negative loanPayoffBalance.
		negPayoff := usd(t, "-1.00")
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop, LoanPayoffBalance: &negPayoff, TaxContext: validTC, Sale: validSale,
		})
		assertRealEstateInvalidPointer(t, err, "/loanPayoffBalance")

		// Invalid propertyId slug.
		_, err = h.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			PropertyID: "BAD_ID", TaxContext: validTC, Sale: validSale,
		})
		assertRealEstateInvalidPointer(t, err, "/propertyId")

		// Missing propertyId -> household.ErrNotFound.
		if _, err := h.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			PropertyID: "missing-prop", TaxContext: validTC, Sale: validSale,
		}); !errors.Is(err, household.ErrNotFound) {
			t.Fatalf("expected ErrNotFound for missing propertyId, got %v", err)
		}

		// Inline property referencing missing lenderLoanId -> household.ErrNotFound.
		missingLoanProp := sampleRentalProperty("nonexistent-loan")
		if _, err := h.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &missingLoanProp, TaxContext: validTC, Sale: validSale,
		}); !errors.Is(err, household.ErrNotFound) {
			t.Fatalf("expected ErrNotFound for missing lenderLoanId, got %v", err)
		}

		// Saved property referencing archived loan -> invalid_input at /propertyId.
		_, err = h.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			PropertyID: propWithArchivedLoan.ID, TaxContext: validTC, Sale: validSale,
		})
		assertRealEstateInvalidPointer(t, err, "/propertyId")

		// Inline property referencing archived loan -> invalid_input at /property/lenderLoanId.
		inlineArchivedLoanProp := sampleRentalProperty(toArchiveLoan.ID)
		_, err = h.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &inlineArchivedLoanProp, TaxContext: validTC, Sale: validSale,
		})
		assertRealEstateInvalidPointer(t, err, "/property/lenderLoanId")

		// saleDate < loan.Date -> invalid_input at /sale/saleDate.
		_, err = h.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			PropertyID: propWithLaterLoan.ID, TaxContext: validTC, Sale: validSale, // 2026-06-15 < 2026-07-01
		})
		assertRealEstateInvalidPointer(t, err, "/sale/saleDate")
	})

	t.Run("sale_tax_context_and_treatments_validation", func(t *testing.T) {
		prop := sampleConvertedProperty()
		prop.PurchaseDate = "2026-03-01"
		prop.PrimaryResidenceStartDate = "2026-04-01"
		prop.PrimaryResidenceEndDate = "2026-05-01"
		prop.InServiceDate = "2026-06-01"

		// saleDate < purchaseDate
		_, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop, TaxContext: validTC,
			Sale: planning.RealEstateSaleEvent{SaleDate: "2026-02-15", GrossSaleProceeds: usd(t, "500000.00")},
		})
		assertRealEstateInvalidPointer(t, err, "/sale/saleDate")

		// saleDate < primaryResidenceStartDate
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop, TaxContext: validTC,
			Sale: planning.RealEstateSaleEvent{SaleDate: "2026-03-15", GrossSaleProceeds: usd(t, "500000.00")},
		})
		assertRealEstateInvalidPointer(t, err, "/sale/saleDate")

		// saleDate < inServiceDate
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop, TaxContext: validTC,
			Sale: planning.RealEstateSaleEvent{SaleDate: "2026-05-15", GrossSaleProceeds: usd(t, "500000.00")},
		})
		assertRealEstateInvalidPointer(t, err, "/sale/saleDate")

		// saleDate outside taxYear
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop, TaxContext: validTC,
			Sale: planning.RealEstateSaleEvent{SaleDate: "2025-07-15", GrossSaleProceeds: usd(t, "500000.00")},
		})
		assertRealEstateInvalidPointer(t, err, "/sale/saleDate")

		// missing saleDate
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop, TaxContext: validTC,
			Sale: planning.RealEstateSaleEvent{GrossSaleProceeds: usd(t, "500000.00")},
		})
		assertRealEstateInvalidPointer(t, err, "/sale/saleDate")

		// zero grossSaleProceeds
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop, TaxContext: validTC,
			Sale: planning.RealEstateSaleEvent{SaleDate: "2026-07-15"},
		})
		assertRealEstateInvalidPointer(t, err, "/sale/grossSaleProceeds")

		// negative sellingCosts
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop, TaxContext: validTC,
			Sale: planning.RealEstateSaleEvent{SaleDate: "2026-07-15", GrossSaleProceeds: usd(t, "500000.00"), SellingCosts: usd(t, "-1.00")},
		})
		assertRealEstateInvalidPointer(t, err, "/sale/sellingCosts")

		// bad taxYear, bad filingStatus, negative baselineOrdinaryTaxableIncome, negative baselineMagi
		badTC := validTC
		badTC.TaxYear = 0
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{Property: &prop, TaxContext: badTC, Sale: validSale})
		assertRealEstateInvalidPointer(t, err, "/taxContext/taxYear")

		badTC = validTC
		badTC.FilingStatus = "widow"
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{Property: &prop, TaxContext: badTC, Sale: validSale})
		assertRealEstateInvalidPointer(t, err, "/taxContext/filingStatus")

		badTC = validTC
		badTC.BaselineOrdinaryTaxableIncome = usd(t, "-1.00")
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{Property: &prop, TaxContext: badTC, Sale: validSale})
		assertRealEstateInvalidPointer(t, err, "/taxContext/baselineOrdinaryTaxableIncome")

		negMagi := usd(t, "-1.00")
		badTC = validTC
		badTC.BaselineMAGI = &negMagi
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{Property: &prop, TaxContext: badTC, Sale: validSale})
		assertRealEstateInvalidPointer(t, err, "/taxContext/baselineMagi")

		// Unknown and duplicate requiredTaxTreatments
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop, TaxContext: validTC, Sale: validSale,
			RequiredTaxTreatments: []string{"not_a_treatment"},
		})
		assertRealEstateInvalidPointer(t, err, "/requiredTaxTreatments/0")

		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop, TaxContext: validTC, Sale: validSale,
			RequiredTaxTreatments: []string{"state_tax", "state_tax"},
		})
		assertRealEstateInvalidPointer(t, err, "/requiredTaxTreatments/1")
	})

	t.Run("int64_overflow_returns_invalid_input", func(t *testing.T) {
		prop := sampleRentalProperty("")
		huge := planning.USDFromCents(math.MaxInt64 - 10)
		// Baseline ordinary income + unrecaptured 1250 overflows int64 -> /taxContext/baselineOrdinaryTaxableIncome.
		_, err := planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: huge,
				BaselineMAGI:                  &baseMagi,
			},
			Sale: validSale,
		})
		assertRealEstateInvalidPointer(t, err, "/taxContext/baselineOrdinaryTaxableIncome")

		// Baseline MAGI + totalTaxableGain overflows int64 -> /taxContext/baselineMagi.
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property: &prop,
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: usd(t, "180000.00"),
				BaselineMAGI:                  &huge,
			},
			Sale: validSale,
		})
		assertRealEstateInvalidPointer(t, err, "/taxContext/baselineMagi")

		// Huge sellingCosts + huge loanPayoffBalance underflow -> /loanPayoffBalance.
		_, err = planning.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
			Property:          &prop,
			LoanPayoffBalance: &huge,
			TaxContext:        validTC,
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-06-15",
				GrossSaleProceeds: usd(t, "100.00"),
				SellingCosts:      usd(t, "500000.00"),
			},
		})
		assertRealEstateInvalidPointer(t, err, "/loanPayoffBalance")
	})
}
