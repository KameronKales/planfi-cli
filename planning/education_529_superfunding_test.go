package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestPlan529SuperfundingSingleAndMarried(t *testing.T) {
	ctx := context.Background()

	t.Run("single-donor-max-2026-and-year3-death", func(t *testing.T) {
		res, err := planning.Plan529Superfunding(ctx, planning.Education529SuperfundingRequest{
			TaxYear:                    2026,
			ContributionPerBeneficiary: planning.USDFromCents(9500000),
		})
		if err != nil {
			t.Fatalf("Plan529Superfunding failed: %v", err)
		}
		if res.Status != "complete" || res.DonorCount != 1 || res.BeneficiaryCount != 1 ||
			!res.ElectionApplied || !res.Form709Required || len(res.Issues) != 0 {
			t.Fatalf("unexpected header: %+v", res)
		}
		assertKnownUSD(t, "annualExclusionPerDonor", res.AnnualExclusionPerDonor, 1900000)
		assertKnownUSD(t, "annualExclusionPerBeneficiary", res.AnnualExclusionPerBeneficiary, 1900000)
		assertKnownUSD(t, "fiveYearMaxPerDonor", res.FiveYearMaxPerDonor, 9500000)
		assertKnownUSD(t, "fiveYearMaxPerBeneficiary", res.FiveYearMaxPerBeneficiary, 9500000)
		assertKnownUSD(t, "electedAmountPerBeneficiary", res.ElectedAmountPerBeneficiary, 9500000)
		assertKnownUSD(t, "immediateYear1ExcessPerBeneficiary", res.ImmediateYear1ExcessPerBeneficiary, 0)
		assertKnownUSD(t, "totalTaxableGift", res.TotalTaxableGift, 0)

		if len(res.AnnualSchedule) != 5 {
			t.Fatalf("expected 5 annual rows, got %d", len(res.AnnualSchedule))
		}
		for i, row := range res.AnnualSchedule {
			wantBasis := "projected_flat"
			if i == 0 {
				wantBasis = "statutory"
			}
			if row.YearNumber != i+1 || row.TaxYear != 2026+i || row.ExclusionBasis != wantBasis ||
				row.Reported529GiftPerBeneficiary.Cents() != 1900000 ||
				row.RemainingAnnualExclusionPerBeneficiary.Cents() != 0 ||
				row.TaxableGiftPerBeneficiary.Cents() != 0 {
				t.Fatalf("annual row %d mismatch: %+v", i, row)
			}
		}

		// IRC §529(c)(4)(C) estate inclusion schedule on death in years 1-5:
		// Year 1 (2026): $76k; Year 2 (2027): $57k; Year 3 (2028): $38k; Year 4 (2029): $19k; Year 5 (2030): $0.
		wantIncl := []int64{7600000, 5700000, 3800000, 1900000, 0}
		wantComp := []int64{1900000, 3800000, 5700000, 7600000, 9500000}
		if len(res.EstateInclusionSchedule) != 5 {
			t.Fatalf("expected 5 estate rows, got %d", len(res.EstateInclusionSchedule))
		}
		for i, row := range res.EstateInclusionSchedule {
			if row.YearNumber != i+1 || row.DeathTaxYear != 2026+i || row.RemainingPostDeathYears != 4-i ||
				row.CompletedGiftPerBeneficiary.Cents() != wantComp[i] ||
				row.EstateInclusionPerDonorPerBeneficiary.Cents() != wantIncl[i] ||
				row.CombinedEstateInclusionPerBeneficiary.Cents() != wantIncl[i] ||
				row.TotalEstateInclusionPerDonor.Cents() != wantIncl[i] ||
				row.TotalCombinedEstateInclusion.Cents() != wantIncl[i] {
				t.Fatalf("estate row %d mismatch: %+v", i, row)
			}
		}
	})

	t.Run("gift-splitting-married-max-2026-and-year3-death", func(t *testing.T) {
		res, err := planning.Plan529Superfunding(ctx, planning.Education529SuperfundingRequest{
			TaxYear:                    2026,
			GiftSplitting:              true,
			ContributionPerBeneficiary: planning.USDFromCents(19000000),
			BeneficiaryCount:           2,
		})
		if err != nil {
			t.Fatalf("Plan529Superfunding failed: %v", err)
		}
		if res.Status != "complete" || !res.GiftSplitting || res.DonorCount != 2 || res.BeneficiaryCount != 2 ||
			!res.ElectionApplied || !res.Form709Required {
			t.Fatalf("unexpected header: %+v", res)
		}
		assertKnownUSD(t, "annualExclusionPerBeneficiary", res.AnnualExclusionPerBeneficiary, 3800000)
		assertKnownUSD(t, "fiveYearMaxPerBeneficiary", res.FiveYearMaxPerBeneficiary, 19000000)
		if res.TotalContribution.Cents() != 38000000 {
			t.Fatalf("totalContribution = %s, want 380000.00", res.TotalContribution)
		}
		assertKnownUSD(t, "totalTaxableGift", res.TotalTaxableGift, 0)

		// Year 3 (2028) death: 2/5 of $190,000 = $76,000 combined per beneficiary,
		// $38,000 per deceased spouse per beneficiary ($76,000 across 2 beneficiaries).
		y3 := res.EstateInclusionSchedule[2]
		if y3.DeathTaxYear != 2028 || y3.RemainingPostDeathYears != 2 ||
			y3.CompletedGiftPerBeneficiary.Cents() != 11400000 ||
			y3.EstateInclusionPerDonorPerBeneficiary.Cents() != 3800000 ||
			y3.CombinedEstateInclusionPerBeneficiary.Cents() != 7600000 ||
			y3.TotalEstateInclusionPerDonor.Cents() != 7600000 ||
			y3.TotalCombinedEstateInclusion.Cents() != 15200000 {
			t.Fatalf("year 3 estate row mismatch: %+v", y3)
		}
	})

	t.Run("partial-superfunding-with-remaining-exclusion-and-other-gifts", func(t *testing.T) {
		res, err := planning.Plan529Superfunding(ctx, planning.Education529SuperfundingRequest{
			TaxYear:                        2026,
			ContributionPerBeneficiary:     planning.USDFromCents(6000000),
			OtherAnnualGiftsPerBeneficiary: edu529USDPtr(200000),
		})
		if err != nil {
			t.Fatalf("Plan529Superfunding failed: %v", err)
		}
		for i, row := range res.AnnualSchedule {
			if row.AllocatedElected529GiftPerBeneficiary.Cents() != 1200000 ||
				row.OtherGiftsPerBeneficiary.Cents() != 200000 ||
				row.TotalGiftsPerBeneficiary.Cents() != 1400000 ||
				row.RemainingAnnualExclusionPerBeneficiary.Cents() != 500000 ||
				row.TaxableGiftPerBeneficiary.Cents() != 0 {
				t.Fatalf("row %d mismatch: %+v", i, row)
			}
		}
		if res.EstateInclusionSchedule[2].EstateInclusionPerDonorPerBeneficiary.Cents() != 2400000 {
			t.Fatalf("year 3 inclusion = %s, want 24000.00", res.EstateInclusionSchedule[2].EstateInclusionPerDonorPerBeneficiary)
		}
	})

	t.Run("over-five-year-cap-year1-excess-excluded-from-estate-pullback", func(t *testing.T) {
		// Single donor contributes $110,000 per beneficiary across 2 beneficiaries:
		// $95,000 elected (5 x $19,000) + $15,000 immediate Year 1 excess ($30,000 total taxable gift).
		// On Year 3 death, only 2/5 of the elected $95,000 ($38,000 per beneficiary, $76,000 total)
		// is included in gross estate; $72,000 per beneficiary ($57k + $15k) remains completed.
		res, err := planning.Plan529Superfunding(ctx, planning.Education529SuperfundingRequest{
			TaxYear:                    2026,
			ContributionPerBeneficiary: planning.USDFromCents(11000000),
			BeneficiaryCount:           2,
		})
		if err != nil {
			t.Fatalf("Plan529Superfunding failed: %v", err)
		}
		assertKnownUSD(t, "electedAmountPerBeneficiary", res.ElectedAmountPerBeneficiary, 9500000)
		assertKnownUSD(t, "immediateYear1ExcessPerBeneficiary", res.ImmediateYear1ExcessPerBeneficiary, 1500000)
		assertKnownUSD(t, "totalTaxableGiftPerBeneficiary", res.TotalTaxableGiftPerBeneficiary, 1500000)
		assertKnownUSD(t, "totalTaxableGift", res.TotalTaxableGift, 3000000)

		y1 := res.AnnualSchedule[0]
		if y1.AllocatedElected529GiftPerBeneficiary.Cents() != 1900000 ||
			y1.ImmediateExcess529GiftPerBeneficiary.Cents() != 1500000 ||
			y1.Reported529GiftPerBeneficiary.Cents() != 3400000 ||
			y1.TaxableGiftPerBeneficiary.Cents() != 1500000 ||
			y1.RemainingAnnualExclusionPerBeneficiary.Cents() != 0 {
			t.Fatalf("year 1 annual row mismatch: %+v", y1)
		}
		y3 := res.EstateInclusionSchedule[2]
		if y3.CompletedGiftPerBeneficiary.Cents() != 7200000 ||
			y3.EstateInclusionPerDonorPerBeneficiary.Cents() != 3800000 ||
			y3.TotalEstateInclusionPerDonor.Cents() != 7600000 {
			t.Fatalf("year 3 estate row mismatch: %+v", y3)
		}
	})

	t.Run("non-divisible-cent-exact-split-and-sub-exclusion-no-election", func(t *testing.T) {
		res, err := planning.Plan529Superfunding(ctx, planning.Education529SuperfundingRequest{
			TaxYear:                    2026,
			ContributionPerBeneficiary: planning.USDFromCents(5000001),
		})
		if err != nil {
			t.Fatalf("odd-cent split failed: %v", err)
		}
		var sum int64
		for _, row := range res.AnnualSchedule {
			sum += row.AllocatedElected529GiftPerBeneficiary.Cents()
		}
		if sum != 5000001 || res.AnnualSchedule[0].AllocatedElected529GiftPerBeneficiary.Cents() != 1000001 ||
			res.AnnualSchedule[4].AllocatedElected529GiftPerBeneficiary.Cents() != 1000000 {
			t.Fatalf("odd-cent split mismatch: sum=%d rows=%+v", sum, res.AnnualSchedule)
		}
		for i, e := range res.EstateInclusionSchedule {
			if e.CompletedGiftPerBeneficiary.Cents()+e.CombinedEstateInclusionPerBeneficiary.Cents() != 5000001 {
				t.Fatalf("estate invariant broken at row %d: %+v", i, e)
			}
		}

		// Sub-exclusion single ($15,000): no 5-year election, no Form 709 required.
		subSingle, err := planning.Plan529Superfunding(ctx, planning.Education529SuperfundingRequest{
			TaxYear:                    2026,
			ContributionPerBeneficiary: planning.USDFromCents(1500000),
		})
		if err != nil {
			t.Fatalf("sub-exclusion single failed: %v", err)
		}
		if subSingle.ElectionApplied || subSingle.Form709Required ||
			subSingle.AnnualSchedule[0].RemainingAnnualExclusionPerBeneficiary.Cents() != 400000 ||
			subSingle.AnnualSchedule[1].RemainingAnnualExclusionPerBeneficiary.Cents() != 1900000 ||
			subSingle.EstateInclusionSchedule[0].CombinedEstateInclusionPerBeneficiary.Cents() != 0 {
			t.Fatalf("unexpected sub-exclusion single: %+v", subSingle)
		}

		// Sub-exclusion married gift-splitting ($30,000 <= $38,000): no 5-year election, Form 709 required for §2513 split.
		subSplit, err := planning.Plan529Superfunding(ctx, planning.Education529SuperfundingRequest{
			TaxYear:                    2026,
			GiftSplitting:              true,
			ContributionPerBeneficiary: planning.USDFromCents(3000000),
		})
		if err != nil {
			t.Fatalf("sub-exclusion split failed: %v", err)
		}
		if subSplit.ElectionApplied || !subSplit.Form709Required ||
			subSplit.AnnualSchedule[0].RemainingAnnualExclusionPerBeneficiary.Cents() != 800000 {
			t.Fatalf("unexpected sub-exclusion split: %+v", subSplit)
		}
	})

	t.Run("unsupported-year-and-required-treatments", func(t *testing.T) {
		res2027, err := planning.Plan529Superfunding(ctx, planning.Education529SuperfundingRequest{
			TaxYear:                    2027,
			ContributionPerBeneficiary: planning.USDFromCents(9500000),
		})
		if err != nil {
			t.Fatalf("2027 request returned error: %v", err)
		}
		if res2027.Status != "unsupported" || len(res2027.AnnualSchedule) != 0 || len(res2027.EstateInclusionSchedule) != 0 ||
			len(res2027.Issues) != 1 || res2027.Issues[0].Code != "unsupported_year" || res2027.Issues[0].Pointer != "/taxYear" {
			t.Fatalf("unexpected 2027 unsupported result: %+v", res2027)
		}
		if _, ok := res2027.AnnualExclusionPerDonor.Value(); ok {
			t.Fatalf("expected unknown annualExclusionPerDonor for 2027, got %+v", res2027.AnnualExclusionPerDonor)
		}

		resGST, err := planning.Plan529Superfunding(ctx, planning.Education529SuperfundingRequest{
			TaxYear:                    2026,
			ContributionPerBeneficiary: planning.USDFromCents(9500000),
			RequiredTreatments:         []string{"gst_tax_allocation"},
		})
		if err != nil {
			t.Fatalf("gst treatment request returned error: %v", err)
		}
		if resGST.Status != "unsupported" || len(resGST.Issues) != 1 ||
			resGST.Issues[0].Code != "unsupported_treatment" || resGST.Issues[0].Pointer != "/requiredTreatments/0" ||
			len(resGST.AnnualSchedule) != 5 {
			t.Fatalf("unexpected gst treatment result: %+v", resGST)
		}
	})

	t.Run("strict-json-and-validation-errors", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			raw         string
			wantPointer string
		}{
			{"missing-taxYear", `{"contributionPerBeneficiary":{"currency":"USD","amount":"95000.00"}}`, "/taxYear"},
			{"zero-beneficiaries", `{"taxYear":2026,"beneficiaryCount":0,"contributionPerBeneficiary":{"currency":"USD","amount":"95000.00"}}`, "/beneficiaryCount"},
			{"unknown-field", `{"taxYear":2026,"bogus":true,"contributionPerBeneficiary":{"currency":"USD","amount":"95000.00"}}`, "/bogus"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var req planning.Education529SuperfundingRequest
				err := json.Unmarshal([]byte(tc.raw), &req)
				if !errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("expected ErrInvalidInput, got %v", err)
				}
				ptr, ok := planning.InputPointer(err)
				if !ok || ptr != tc.wantPointer {
					t.Fatalf("pointer = %q (%v), want %q (err=%v)", ptr, ok, tc.wantPointer, err)
				}
			})
		}

		for _, tc := range []struct {
			name        string
			req         planning.Education529SuperfundingRequest
			wantPointer string
		}{
			{"taxYear-too-low", planning.Education529SuperfundingRequest{TaxYear: 1990, ContributionPerBeneficiary: planning.USDFromCents(100)}, "/taxYear"},
			{"negative-contribution", planning.Education529SuperfundingRequest{TaxYear: 2026, ContributionPerBeneficiary: planning.USDFromCents(-1)}, "/contributionPerBeneficiary"},
			{"negative-other-gifts", planning.Education529SuperfundingRequest{TaxYear: 2026, ContributionPerBeneficiary: planning.USDFromCents(100), OtherAnnualGiftsPerBeneficiary: edu529USDPtr(-1)}, "/otherAnnualGiftsPerBeneficiary"},
			{"unknown-treatment", planning.Education529SuperfundingRequest{TaxYear: 2026, ContributionPerBeneficiary: planning.USDFromCents(100), RequiredTreatments: []string{"bogus"}}, "/requiredTreatments/0"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := planning.Plan529Superfunding(ctx, tc.req)
				if !errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("expected ErrInvalidInput, got %v", err)
				}
				ptr, ok := planning.InputPointer(err)
				if !ok || ptr != tc.wantPointer {
					t.Fatalf("pointer = %q (%v), want %q (err=%v)", ptr, ok, tc.wantPointer, err)
				}
			})
		}
	})
}
