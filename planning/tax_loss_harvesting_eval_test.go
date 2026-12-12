package planning_test

import (
	"errors"
	"math"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestEvaluateTaxLossHarvestingMFSBracketNIITWashAndCarryforward(t *testing.T) {
	ctx := t.Context()

	// 1. MFS $1,500 ordinary-loss cap + partial 3.8% NIIT ($125,000 MFS threshold).
	// Ordinary income $130,000 (2026 MFS std ded $16,100 -> $113,900 taxable in 24% bracket $105,700..$201,775).
	// Harvested ST loss $5,000 -> $1,500 ordinary deduction ($360 ordinary tax saved), $3,500 ST carryforward.
	// AGI drops $130,000 -> $128,500 (above $125k MFS NIIT threshold with $10k NII): NIIT drops $190 -> $133 ($57 saved).
	// Total federal tax saved = $417.00.
	mfsRes, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:                  2026,
		FilingStatus:             "married_separate",
		OrdinaryIncome:           planning.USDFromCents(13000000),
		OtherNetInvestmentIncome: planning.USDFromCents(1000000),
		Lots: []planning.TLHEvaluationLot{{
			ID: "lot-st", Symbol: "VTI", Term: "short",
			CostBasis: planning.USDFromCents(1500000), MarketValue: planning.USDFromCents(1000000),
		}},
	})
	if err != nil || mfsRes.Status != "complete" {
		t.Fatalf("MFS evaluation failed: %+v (%v)", mfsRes, err)
	}
	if mfsRes.OrdinaryLossDeductionCap.Cents() != 150000 {
		t.Fatalf("expected MFS cap $1,500.00, got %s", mfsRes.OrdinaryLossDeductionCap)
	}
	if mfsRes.WithHarvest.OrdinaryIncomeDeduction.Cents() != 150000 ||
		mfsRes.WithHarvest.ShortTermCarryforward.Cents() != 350000 ||
		mfsRes.WithHarvest.LongTermCarryforward.Cents() != 0 {
		t.Fatalf("unexpected MFS deduction/carryforward: %+v", mfsRes.WithHarvest)
	}
	if mfsRes.TaxSavings.OrdinaryIncomeTaxSaved.Cents() != 36000 ||
		mfsRes.TaxSavings.NIITTaxSaved.Cents() != 5700 ||
		mfsRes.TaxSavings.TotalFederalTaxSaved.Cents() != 41700 {
		t.Fatalf("expected MFS tax savings $360 ord + $57 NIIT = $417, got %+v", mfsRes.TaxSavings)
	}
	if !slices.Equal(mfsRes.Exclusions, []string{"state_tax", "itemized_deductions"}) {
		t.Fatalf("unexpected exclusions: %v", mfsRes.Exclusions)
	}

	// 2. Single $3,000 cap crossing 24% -> 22% bracket ($105,700 top of 22% bracket; 2026 std ded $16,100).
	// Gross $123,000 - $16,100 = $106,900 taxable -> $1,200 @ 24% ($288) + $1,800 @ 22% ($396) = $684.00 saved.
	// Also tests IRC §1212(b) ST-before-LT carryforward consumption: $2,000 ST + $4,000 LT -> $0 ST CF, $3,000 LT CF.
	crossRes, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:        2026,
		FilingStatus:   "single",
		OrdinaryIncome: planning.USDFromCents(12300000),
		Lots: []planning.TLHEvaluationLot{
			{ID: "st-1", Symbol: "AAA", Term: "short", CostBasis: planning.USDFromCents(500000), MarketValue: planning.USDFromCents(300000)},
			{ID: "lt-1", Symbol: "BBB", Term: "long", CostBasis: planning.USDFromCents(900000), MarketValue: planning.USDFromCents(500000)},
		},
	})
	if err != nil || crossRes.Status != "complete" {
		t.Fatalf("bracket-crossing evaluation failed: %+v (%v)", crossRes, err)
	}
	if crossRes.WithHarvest.OrdinaryIncomeDeduction.Cents() != 300000 ||
		crossRes.WithHarvest.ShortTermCarryforward.Cents() != 0 ||
		crossRes.WithHarvest.LongTermCarryforward.Cents() != 300000 {
		t.Fatalf("expected $3,000 ded, $0 ST CF, $3,000 LT CF, got %+v", crossRes.WithHarvest)
	}
	if crossRes.TaxSavings.OrdinaryIncomeTaxSaved.Cents() != 68400 || crossRes.TaxSavings.TotalFederalTaxSaved.Cents() != 68400 {
		t.Fatalf("expected $684.00 bracket-crossing tax savings, got %+v", crossRes.TaxSavings)
	}

	// 3. Share-level wash-sale disallowance: taxable_deferral vs ira_permanent_disallowance.
	s100 := planning.WholeShares(100)
	s40 := planning.WholeShares(40)
	washRes, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:               2026,
		FilingStatus:          "single",
		OrdinaryIncome:        planning.USDFromCents(10000000),
		RealizedLongTermGains: planning.USDFromCents(500000),
		Lots: []planning.TLHEvaluationLot{
			{
				ID: "tax-wash", Symbol: "VTI", Term: "long", Shares: &s100,
				CostBasis: planning.USDFromCents(1100000), MarketValue: planning.USDFromCents(1000000),
				WashSaleReplacement: &planning.TLHWashSaleReplacement{AccountKind: "taxable", Shares: &s40},
			},
			{
				ID: "ira-wash", Symbol: "VXUS", Term: "long", Shares: &s100,
				CostBasis: planning.USDFromCents(1100000), MarketValue: planning.USDFromCents(1000000),
				WashSaleReplacement: &planning.TLHWashSaleReplacement{AccountKind: "ira", Shares: &s40},
			},
		},
	})
	if err != nil || washRes.Status != "complete" {
		t.Fatalf("wash evaluation failed: %+v (%v)", washRes, err)
	}
	if washRes.Lots[0].WashSaleTreatment != "taxable_deferral" ||
		washRes.Lots[0].DisallowedLoss.Cents() != 40000 ||
		washRes.Lots[0].AllowedLoss.Cents() != 60000 ||
		washRes.Lots[0].BasisAdjustment.Cents() != 40000 {
		t.Fatalf("unexpected taxable wash lot: %+v", washRes.Lots[0])
	}
	if washRes.Lots[1].WashSaleTreatment != "ira_permanent_disallowance" ||
		washRes.Lots[1].DisallowedLoss.Cents() != 40000 ||
		washRes.Lots[1].AllowedLoss.Cents() != 60000 ||
		washRes.Lots[1].BasisAdjustment.Cents() != 0 {
		t.Fatalf("unexpected IRA wash lot: %+v", washRes.Lots[1])
	}
	// Allowed LT loss = $1,200 offsetting $5,000 LTCG in 15% bracket -> $180.00 LTCG tax saved.
	if washRes.AllowedLongTermLoss.Cents() != 120000 || washRes.TotalBasisAdjustment.Cents() != 40000 ||
		washRes.TaxSavings.LongTermCapitalGainsTaxSaved.Cents() != 18000 {
		t.Fatalf("unexpected wash summary/savings: %+v %+v", washRes, washRes.TaxSavings)
	}

	// 4. Fail-closed unsupported checks: requiredTaxTreatments and taxYear != 2026.
	unsupRes, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:               2027,
		FilingStatus:          "single",
		OrdinaryIncome:        planning.USDFromCents(10000000),
		RequiredTaxTreatments: []string{"state_tax"},
	})
	if err != nil || unsupRes.Status != "unsupported" || len(unsupRes.Issues) != 2 {
		t.Fatalf("expected unsupported with 2 issues, got %+v (%v)", unsupRes, err)
	}

	// Standalone rejects asOf without Household.
	if _, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear: 2026, FilingStatus: "single", OrdinaryIncome: planning.USDFromCents(10000000), AsOf: "2026-12-01",
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for standalone asOf, got %v", err)
	}
}

func TestEvaluateTaxLossHarvestingHouseholdBacked(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "tlh-eval.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// Save a taxable brokerage with an unrealized $2,000 ST loss lot + same-day quote.
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "taxable", Name: "Taxable", Kind: "brokerage", Institution: "Example",
					Owners: []string{"Juniper"}, AsOf: "2026-12-01",
					Balance: planning.KnownBalance(planning.USDFromCents(1000000)),
					Holdings: []planning.InvestmentHolding{{
						Name: "DEMO Shares", Symbol: "DEMO", AssetClass: "us_equity",
						Value: planning.USDFromCents(1000000), CostBasis: func() *planning.USD { u := planning.USDFromCents(1000000); return &u }(),
						Term: "short",
						Lot:  &planning.BrokerageLot{ID: "demo-1", Acquired: "2026-06-01", Shares: 100},
					}},
				},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
				Symbol: "DEMO", AsOf: time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC), Price: mustUnitPrice(t, "80.00"), Source: "feed",
			}}); err != nil {
				t.Fatal(err)
			}

			res, err := h.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
				TaxYear:        2026,
				FilingStatus:   "married_separate",
				OrdinaryIncome: planning.USDFromCents(13000000),
				AsOf:           "2026-12-01",
			})
			if err != nil || res.Status != "complete" {
				t.Fatalf("household EvaluateTaxLossHarvesting failed: %+v (%v)", res, err)
			}
			// Gross loss $2,000 ($10,000 basis - $8,000 MV) -> MFS cap $1,500 -> $500 ST carryforward, $360 ordinary tax saved.
			if res.GrossHarvestedLoss.Cents() != 200000 ||
				res.WithHarvest.OrdinaryIncomeDeduction.Cents() != 150000 ||
				res.WithHarvest.ShortTermCarryforward.Cents() != 50000 ||
				res.TaxSavings.OrdinaryIncomeTaxSaved.Cents() != 36000 ||
				res.HouseholdValuationStatus != "complete" {
				t.Fatalf("unexpected household TLH result: %+v %+v %+v", res, res.WithHarvest, res.TaxSavings)
			}

			// Reject asOf year != taxYear with /asOf pointer.
			if _, err := h.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
				TaxYear:        2026,
				FilingStatus:   "single",
				OrdinaryIncome: planning.USDFromCents(10000000),
				AsOf:           "2025-12-01",
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for asOf year mismatch, got %v", err)
			}

			// Incomplete household valuation (no same-day quote on 2026-12-02) fails closed with status "incomplete".
			incompRes, err := h.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
				TaxYear:        2026,
				FilingStatus:   "single",
				OrdinaryIncome: planning.USDFromCents(10000000),
				AsOf:           "2026-12-02",
			})
			if err != nil {
				t.Fatalf("unexpected error for incomplete valuation: %v", err)
			}
			if incompRes.Status != "incomplete" || incompRes.Baseline != nil || incompRes.WithHarvest != nil || incompRes.TaxSavings != nil || len(incompRes.Issues) == 0 {
				t.Fatalf("expected fail-closed incomplete result, got %+v", incompRes)
			}

			// Spousal/401(k) purchase within 30 days produces review_required conflict -> conservatively disallowed (never "none").
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "spouse-taxable", Name: "Spouse Taxable", Kind: "brokerage", Institution: "Example",
					Owners: []string{"Rowan"}, AsOf: "2026-12-01",
					Balance: planning.KnownBalance(planning.USDFromCents(800000)),
					Holdings: []planning.InvestmentHolding{{
						Name: "DEMO Shares", Symbol: "DEMO", AssetClass: "us_equity",
						Value: planning.USDFromCents(800000), CostBasis: func() *planning.USD { u := planning.USDFromCents(800000); return &u }(),
						Term: "short",
						Lot:  &planning.BrokerageLot{ID: "demo-sp-1", Acquired: "2026-11-20", Shares: 100},
					}},
				},
			}); err != nil {
				t.Fatal(err)
			}
			revRes, err := h.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
				TaxYear:        2026,
				FilingStatus:   "single",
				OrdinaryIncome: planning.USDFromCents(10000000),
				AsOf:           "2026-12-01",
			})
			if err != nil || revRes.Status != "complete" || len(revRes.Lots) != 1 {
				t.Fatalf("expected complete result with 1 lot, got %+v (%v)", revRes, err)
			}
			if revRes.Lots[0].WashSaleTreatment != "review_required" ||
				revRes.Lots[0].DisallowedLoss.Cents() != 200000 ||
				revRes.Lots[0].AllowedLoss.Cents() != 0 ||
				revRes.Lots[0].BasisAdjustment.Cents() != 0 ||
				revRes.TaxSavings.TotalFederalTaxSaved.Cents() != 0 {
				t.Fatalf("expected review_required conservative disallowance, got lot=%+v savings=%+v", revRes.Lots[0], revRes.TaxSavings)
			}
		})
	}
}

func TestEvaluateTaxLossHarvestingNIITAndUnusedStandardDeduction(t *testing.T) {
	ctx := t.Context()

	// 1. Treas. Reg. §1.1411-4(f)(4)(ii) (Form 8960): ordinary-income capital loss deduction ($3,000)
	// reduces Net Investment Income when otherNII < (MAGI - threshold).
	// Single, $250k ordinary, $10k other NII, $3k ST loss:
	// Baseline: AGI $250k, excess over $200k = $50k, NII = $10k -> NIIT = 3.8% * $10k = $380.00.
	// With harvest: AGI $247k, excess = $47k, NII = $10k - $3k = $7k -> NIIT = 3.8% * $7k = $266.00.
	// NIIT saved = $114.00.
	niitRes, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:                  2026,
		FilingStatus:             "single",
		OrdinaryIncome:           planning.USDFromCents(25000000),
		OtherNetInvestmentIncome: planning.USDFromCents(1000000),
		Lots: []planning.TLHEvaluationLot{{
			ID: "st-1", Symbol: "DEMO", Term: "short",
			CostBasis:   planning.USDFromCents(1300000),
			MarketValue: planning.USDFromCents(1000000),
		}},
	})
	if err != nil || niitRes.Status != "complete" {
		t.Fatalf("NIIT eval failed: %+v (%v)", niitRes, err)
	}
	if niitRes.Baseline.NIITTax.Cents() != 38000 ||
		niitRes.WithHarvest.NIITTax.Cents() != 26600 ||
		niitRes.TaxSavings.NIITTaxSaved.Cents() != 11400 {
		t.Fatalf("unexpected NIIT savings: baseline=%+v withHarvest=%+v savings=%+v",
			niitRes.Baseline, niitRes.WithHarvest, niitRes.TaxSavings)
	}

	// 2. Form 1040 QDCGTW: unused standard deduction reduces taxable LTCG before 0%/15%/20% brackets.
	// Single, $10k ordinary, $100k LTCG, 2026 std ded $16,100 ($6,100 unused against ordinary).
	// Baseline: total taxable = $110,000 - $16,100 = $93,900 all LTCG.
	// First $49,450 at 0%, remaining $44,450 at 15% = $6,667.50 (NOT $7,582.50).
	qdcRes, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:               2026,
		FilingStatus:          "single",
		OrdinaryIncome:        planning.USDFromCents(1000000),
		RealizedLongTermGains: planning.USDFromCents(10000000),
		Lots: []planning.TLHEvaluationLot{{
			ID: "lt-1", Symbol: "DEMO", Term: "long",
			CostBasis:   planning.USDFromCents(2000000),
			MarketValue: planning.USDFromCents(1000000),
		}},
	})
	if err != nil || qdcRes.Status != "complete" {
		t.Fatalf("QDCGTW eval failed: %+v (%v)", qdcRes, err)
	}
	if qdcRes.Baseline.LongTermCapitalGainsTax.Cents() != 666750 ||
		qdcRes.WithHarvest.LongTermCapitalGainsTax.Cents() != 516750 ||
		qdcRes.TaxSavings.LongTermCapitalGainsTaxSaved.Cents() != 150000 {
		t.Fatalf("unexpected QDCGTW LTCG tax: baseline=%+v withHarvest=%+v savings=%+v",
			qdcRes.Baseline, qdcRes.WithHarvest, qdcRes.TaxSavings)
	}
}

func TestEvaluateTaxLossHarvestingTaxRulesYearCaseGroupsAToC(t *testing.T) {
	ctx := t.Context()

	// Case Group A: ordinaryTaxable=$150,000.03, ltcgTaxable=$200,000.05, magi=$400,000.08, nii=$200,000.05.
	groupA := []struct {
		status       string
		wantOrdinary int64
		wantLTCG     int64
		wantNIIT     int64
	}{
		{"single", 2859801, 3000001, 760000},
		{"married_joint", 2242401, 3000001, 570000},
		{"married_separate", 2859801, 3215751, 760000},
		{"head_of_household", 2678701, 3000001, 760000},
	}
	for _, tc := range groupA {
		rules, err := specialist.ResolveTaxRulesYear(2026, tc.status, 0)
		if err != nil {
			t.Fatalf("ResolveTaxRulesYear(2026, %s): %v", tc.status, err)
		}
		res, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
			TaxYear:               2026,
			FilingStatus:          tc.status,
			OrdinaryIncome:        planning.USDFromCents(15000003 + rules.StandardDeductionCents),
			RealizedLongTermGains: planning.USDFromCents(20000005),
		})
		if err != nil || res.Status != "complete" {
			t.Fatalf("Group A %s EvaluateTaxLossHarvesting failed: %+v (%v)", tc.status, res, err)
		}
		if res.Baseline.OrdinaryIncomeTax.Cents() != tc.wantOrdinary {
			t.Fatalf("Group A %s ordinary tax = %d, want %d", tc.status, res.Baseline.OrdinaryIncomeTax.Cents(), tc.wantOrdinary)
		}
		if res.Baseline.LongTermCapitalGainsTax.Cents() != tc.wantLTCG {
			t.Fatalf("Group A %s stacked LTCG tax = %d, want %d", tc.status, res.Baseline.LongTermCapitalGainsTax.Cents(), tc.wantLTCG)
		}
		wantNIIT, err := rules.NIITTaxCents(15000003+rules.StandardDeductionCents+20000005, 20000005)
		if err != nil {
			t.Fatal(err)
		}
		if res.Baseline.NIITTax.Cents() != wantNIIT {
			t.Fatalf("Group A %s NIIT = %d, want %d", tc.status, res.Baseline.NIITTax.Cents(), wantNIIT)
		}

		// Exact MAGI=$400,000.08 ($200,000.03 ordinary + $200,000.05 LTCG) matches Group A NIIT.
		resMagi, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
			TaxYear:               2026,
			FilingStatus:          tc.status,
			OrdinaryIncome:        planning.USDFromCents(20000003),
			RealizedLongTermGains: planning.USDFromCents(20000005),
		})
		if err != nil || resMagi.Status != "complete" {
			t.Fatalf("Group A MAGI %s EvaluateTaxLossHarvesting failed: %+v (%v)", tc.status, resMagi, err)
		}
		if resMagi.Baseline.NIITTax.Cents() != tc.wantNIIT {
			t.Fatalf("Group A %s exact MAGI=$400,000.08 NIIT = %d, want %d", tc.status, resMagi.Baseline.NIITTax.Cents(), tc.wantNIIT)
		}
	}

	// Case Group B: MFS 35%->37% divergence vs Single (2026), ordinaryTaxable=$400,000.03.
	groupB := []struct {
		status       string
		wantOrdinary int64
	}{
		{"single", 10876926},
		{"married_joint", 8119601},
		{"married_separate", 10908226},
		{"head_of_household", 10696101},
	}
	var singleB, mfsB int64
	for _, tc := range groupB {
		rules, err := specialist.ResolveTaxRulesYear(2026, tc.status, 0)
		if err != nil {
			t.Fatal(err)
		}
		res, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
			TaxYear:        2026,
			FilingStatus:   tc.status,
			OrdinaryIncome: planning.USDFromCents(40000003 + rules.StandardDeductionCents),
		})
		if err != nil || res.Status != "complete" {
			t.Fatalf("Group B %s EvaluateTaxLossHarvesting failed: %+v (%v)", tc.status, res, err)
		}
		got := res.Baseline.OrdinaryIncomeTax.Cents()
		if got != tc.wantOrdinary {
			t.Fatalf("Group B %s ordinary tax = %d, want %d", tc.status, got, tc.wantOrdinary)
		}
		if tc.status == "single" {
			singleB = got
		}
		if tc.status == "married_separate" {
			mfsB = got
		}
	}
	if mfsB-singleB != 31300 {
		t.Fatalf("Group B MFS - single divergence = %d cents, want 31300 (+$313.00)", mfsB-singleB)
	}

	// Case Group C: 3-band stacked LTCG (0%/15%/20%), ordinaryTaxable=$45,000.01, ltcgTaxable=$510,000.03.
	groupC := []struct {
		status   string
		wantLTCG int64
	}{
		{"single", 7630751},
		{"married_joint", 6841501},
		{"married_separate", 8824001},
		{"head_of_household", 7332001},
	}
	for _, tc := range groupC {
		rules, err := specialist.ResolveTaxRulesYear(2026, tc.status, 0)
		if err != nil {
			t.Fatal(err)
		}
		res, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
			TaxYear:               2026,
			FilingStatus:          tc.status,
			OrdinaryIncome:        planning.USDFromCents(4500001 + rules.StandardDeductionCents),
			RealizedLongTermGains: planning.USDFromCents(51000003),
		})
		if err != nil || res.Status != "complete" {
			t.Fatalf("Group C %s EvaluateTaxLossHarvesting failed: %+v (%v)", tc.status, res, err)
		}
		if res.Baseline.LongTermCapitalGainsTax.Cents() != tc.wantLTCG {
			t.Fatalf("Group C %s 3-band LTCG = %d, want %d", tc.status, res.Baseline.LongTermCapitalGainsTax.Cents(), tc.wantLTCG)
		}
	}

	// Arithmetic overflow propagates cleanly as ErrInvalidInput.
	if _, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:               2026,
		FilingStatus:          "single",
		OrdinaryIncome:        planning.USDFromCents(math.MaxInt64),
		RealizedLongTermGains: planning.USDFromCents(100),
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on arithmetic overflow, got %v", err)
	}
}
