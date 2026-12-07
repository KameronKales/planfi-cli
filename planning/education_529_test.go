package planning_test

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func edu529IntPtr(v int) *int    { return &v }
func edu529BoolPtr(v bool) *bool { return &v }
func edu529USDPtr(c int64) *planning.USD {
	v := planning.USDFromCents(c)
	return &v
}

func assertKnownUSD(t *testing.T, label string, got planning.Balance, wantCents int64) {
	t.Helper()
	v, ok := got.Value()
	if !ok {
		t.Fatalf("%s: expected known %s, got unknown", label, planning.USDFromCents(wantCents))
	}
	if v.Cents() != wantCents {
		t.Fatalf("%s: got %s, want %s", label, v, planning.USDFromCents(wantCents))
	}
}

func assertUnknownUSD(t *testing.T, label string, got planning.Balance) {
	t.Helper()
	if v, ok := got.Value(); ok {
		t.Fatalf("%s: expected unknown, got known %s", label, v)
	}
}

func loadCase2Request(t *testing.T) planning.Education529ComparisonRequest {
	t.Helper()
	raw, err := os.ReadFile("../examples/compare-529-funding.json")
	if err != nil {
		t.Fatal(err)
	}
	var req planning.Education529ComparisonRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatal(err)
	}
	return req
}

func TestCompare529FundingWorkedCase(t *testing.T) {
	req := loadCase2Request(t)
	res, err := planning.Compare529Funding(context.Background(), req)
	if err != nil {
		t.Fatalf("Compare529Funding failed: %v", err)
	}

	wantExclusions := []string{
		"state_tax_recapture",
		"state_penalty",
		"niit",
		"additional_tax_exception",
		"beneficiary_change",
	}
	if res.Status != "complete" {
		t.Fatalf("status = %q, want complete (issues=%+v)", res.Status, res.Issues)
	}
	if res.DecisionDate != "2026-07-01" || res.DecisionYear != 2026 {
		t.Fatalf("decision = %s (%d), want 2026-07-01 (2026)", res.DecisionDate, res.DecisionYear)
	}
	if res.RulesVersion == "" {
		t.Fatal("expected non-empty rulesVersion")
	}
	if len(res.Issues) != 0 {
		t.Fatalf("expected 0 issues, got %+v", res.Issues)
	}
	if !reflect.DeepEqual(res.Exclusions, wantExclusions) {
		t.Fatalf("exclusions = %v, want %v", res.Exclusions, wantExclusions)
	}

	if len(res.Rows) != 1 {
		t.Fatalf("rows len = %d, want 1", len(res.Rows))
	}
	row := res.Rows[0]
	if row.Date != "2026-07-01" ||
		row.OpeningBalance.Cents() != 1000000 ||
		row.Growth.Cents() != 100000 ||
		row.Contribution.Cents() != 100000 ||
		row.Expense.Cents() != 420000 ||
		row.Funded.Cents() != 420000 ||
		row.Shortfall.Cents() != 0 ||
		row.ClosingBalance.Cents() != 780000 {
		t.Fatalf("unexpected row[0]: %+v", row)
	}
	assertKnownUSD(t, "row[0].closingBasis", row.ClosingBasis, 585000)

	if res.TotalExpense.Cents() != 420000 ||
		res.TotalFunded.Cents() != 420000 ||
		res.TotalShortfall.Cents() != 0 ||
		res.LeftoverBalance.Cents() != 780000 {
		t.Fatalf("unexpected totals: expense=%s funded=%s shortfall=%s leftover=%s",
			res.TotalExpense, res.TotalFunded, res.TotalShortfall, res.LeftoverBalance)
	}
	assertKnownUSD(t, "leftoverBasis", res.LeftoverBasis, 585000)
	assertKnownUSD(t, "leftoverEarnings", res.LeftoverEarnings, 195000)

	if res.Liquidation.Status != "complete" || res.Liquidation.Gross.Cents() != 780000 {
		t.Fatalf("unexpected liquidation header: %+v", res.Liquidation)
	}
	assertKnownUSD(t, "liquidation.taxableEarnings", res.Liquidation.TaxableEarnings, 195000)
	assertKnownUSD(t, "liquidation.ordinaryFederalTax", res.Liquidation.OrdinaryFederalTax, 42900)
	assertKnownUSD(t, "liquidation.additionalFederalTax", res.Liquidation.AdditionalFederalTax, 19500)
	assertKnownUSD(t, "liquidation.netCash", res.Liquidation.NetCash, 717600)

	if res.Rollover.Status != "complete" {
		t.Fatalf("rollover status = %q, want complete", res.Rollover.Status)
	}
	assertKnownUSD(t, "rollover.transferable", res.Rollover.Transferable, 600000)
	assertKnownUSD(t, "rollover.retained529", res.Rollover.Retained529, 180000)

	// Zero marginal rate gives known $0.00 ordinary federal tax.
	zeroRate := req
	zeroRate.OrdinaryFederalRateBps = edu529IntPtr(0)
	resZero, err := planning.Compare529Funding(context.Background(), zeroRate)
	if err != nil {
		t.Fatal(err)
	}
	if resZero.Status != "complete" || resZero.Liquidation.Status != "complete" {
		t.Fatalf("zero rate status = %s / %s", resZero.Status, resZero.Liquidation.Status)
	}
	assertKnownUSD(t, "zero-rate ordinaryFederalTax", resZero.Liquidation.OrdinaryFederalTax, 0)
	assertKnownUSD(t, "zero-rate additionalFederalTax", resZero.Liquidation.AdditionalFederalTax, 19500)
	assertKnownUSD(t, "zero-rate netCash", resZero.Liquidation.NetCash, 760500)
}

func TestCompare529FundingLedgerAndTaxBoundaries(t *testing.T) {
	ctx := context.Background()

	t.Run("one-cent-shortfall-vs-exact-funding", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			openingCents  int64
			wantFunded    int64
			wantShortfall int64
		}{
			{"shortfall-one-cent", 9999, 9999, 1},
			{"exact-funded", 10000, 10000, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := planning.Education529ComparisonRequest{
					AsOf:                "2025-07-01",
					OpeningBalance:      planning.USDFromCents(tc.openingCents),
					OpeningBasis:        edu529USDPtr(10000),
					AnnualReturnBps:     edu529IntPtr(0),
					TuitionInflationBps: edu529IntPtr(0),
					Years: []planning.Education529YearInput{
						{Contribution: planning.USDFromCents(0), QualifiedExpenseAtAsOfPrices: planning.USDFromCents(10000)},
					},
				}
				res, err := planning.Compare529Funding(ctx, req)
				if err != nil {
					t.Fatal(err)
				}
				if res.Status != "complete" {
					t.Fatalf("status = %q, issues = %+v", res.Status, res.Issues)
				}
				if res.TotalFunded.Cents() != tc.wantFunded || res.TotalShortfall.Cents() != tc.wantShortfall || res.LeftoverBalance.Cents() != 0 {
					t.Fatalf("funded=%s shortfall=%s leftover=%s", res.TotalFunded, res.TotalShortfall, res.LeftoverBalance)
				}
				// Full distribution closes the ledger and clears remaining basis.
				assertKnownUSD(t, "closingBasis", res.Rows[0].ClosingBasis, 0)
				assertKnownUSD(t, "leftoverBasis", res.LeftoverBasis, 0)
				assertKnownUSD(t, "leftoverEarnings", res.LeftoverEarnings, 0)
				assertKnownUSD(t, "liquidation.netCash", res.Liquidation.NetCash, 0)
				assertKnownUSD(t, "rollover.transferable", res.Rollover.Transferable, 0)
			})
		}
	})

	t.Run("later-deposit-does-not-cure-recorded-shortfall", func(t *testing.T) {
		req := planning.Education529ComparisonRequest{
			AsOf:                "2024-07-01",
			OpeningBalance:      planning.USDFromCents(9999),
			OpeningBasis:        edu529USDPtr(10000),
			AnnualReturnBps:     edu529IntPtr(0),
			TuitionInflationBps: edu529IntPtr(0),
			Years: []planning.Education529YearInput{
				{Contribution: planning.USDFromCents(0), QualifiedExpenseAtAsOfPrices: planning.USDFromCents(10000)},
				{Contribution: planning.USDFromCents(5000), QualifiedExpenseAtAsOfPrices: planning.USDFromCents(0)},
			},
			OrdinaryFederalRateBps: edu529IntPtr(2200),
			Rollover: &planning.Education529RolloverInput{
				AccountOpenedOn:                  "2010-07-01",
				SameBeneficiarySinceOpening:      edu529BoolPtr(true),
				BeneficiaryAgeAtYearEnd:          edu529IntPtr(25),
				SeasonedBalance:                  edu529USDPtr(0),
				BeneficiaryCompensation:          edu529USDPtr(1000000),
				TraditionalContributionsThisYear: edu529USDPtr(0),
				RothContributionsThisYear:        edu529USDPtr(0),
				PriorRolloversThisYear:           edu529USDPtr(0),
				PriorLifetimeRollovers:           edu529USDPtr(0),
			},
		}
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.TotalShortfall.Cents() != 1 || res.Rows[0].Shortfall.Cents() != 1 || res.Rows[1].Shortfall.Cents() != 0 {
			t.Fatalf("shortfall mismatch: total=%s r0=%s r1=%s", res.TotalShortfall, res.Rows[0].Shortfall, res.Rows[1].Shortfall)
		}
		if res.LeftoverBalance.Cents() != 5000 {
			t.Fatalf("leftover = %s, want 50.00", res.LeftoverBalance)
		}
		assertKnownUSD(t, "leftoverBasis", res.LeftoverBasis, 5000)
		assertKnownUSD(t, "leftoverEarnings", res.LeftoverEarnings, 0)
	})

	t.Run("empty-schedule-loss-liquidation-known-zero-tax", func(t *testing.T) {
		req := planning.Education529ComparisonRequest{
			AsOf:           "2026-07-01",
			OpeningBalance: planning.USDFromCents(8000),
			OpeningBasis:   edu529USDPtr(10000),
			Years:          []planning.Education529YearInput{},
			Rollover: &planning.Education529RolloverInput{
				BeneficiaryCompensation: edu529USDPtr(0),
			},
		}
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.DecisionDate != "2026-07-01" || len(res.Rows) != 0 {
			t.Fatalf("expected empty rows on asOf, got date=%s rows=%d", res.DecisionDate, len(res.Rows))
		}
		assertKnownUSD(t, "leftoverBasis", res.LeftoverBasis, 10000)
		assertKnownUSD(t, "leftoverEarnings", res.LeftoverEarnings, -2000)
		if res.Liquidation.Status != "complete" {
			t.Fatalf("liquidation status = %q, issues=%+v", res.Liquidation.Status, res.Issues)
		}
		assertKnownUSD(t, "taxableEarnings", res.Liquidation.TaxableEarnings, 0)
		assertKnownUSD(t, "ordinaryFederalTax", res.Liquidation.OrdinaryFederalTax, 0)
		assertKnownUSD(t, "additionalFederalTax", res.Liquidation.AdditionalFederalTax, 0)
		assertKnownUSD(t, "netCash", res.Liquidation.NetCash, 8000)
	})

	t.Run("partial-draw-in-loss-returns-basis", func(t *testing.T) {
		req := planning.Education529ComparisonRequest{
			AsOf:                "2025-07-01",
			OpeningBalance:      planning.USDFromCents(8000),
			OpeningBasis:        edu529USDPtr(10000),
			AnnualReturnBps:     edu529IntPtr(0),
			TuitionInflationBps: edu529IntPtr(0),
			Years: []planning.Education529YearInput{
				{Contribution: planning.USDFromCents(0), QualifiedExpenseAtAsOfPrices: planning.USDFromCents(3000)},
			},
		}
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.LeftoverBalance.Cents() != 5000 {
			t.Fatalf("leftover = %s, want 50.00", res.LeftoverBalance)
		}
		assertKnownUSD(t, "closingBasis", res.Rows[0].ClosingBasis, 7000)
		assertKnownUSD(t, "leftoverBasis", res.LeftoverBasis, 7000)
		assertKnownUSD(t, "leftoverEarnings", res.LeftoverEarnings, -2000)
		assertKnownUSD(t, "taxableEarnings", res.Liquidation.TaxableEarnings, 0)
		assertKnownUSD(t, "netCash", res.Liquidation.NetCash, 5000)
	})

	t.Run("rounding-half-away-from-zero", func(t *testing.T) {
		req := planning.Education529ComparisonRequest{
			AsOf:                   "2026-07-01",
			OpeningBalance:         planning.USDFromCents(105),
			OpeningBasis:           edu529USDPtr(100),
			Years:                  []planning.Education529YearInput{},
			OrdinaryFederalRateBps: edu529IntPtr(0),
			Rollover: &planning.Education529RolloverInput{
				BeneficiaryCompensation: edu529USDPtr(0),
			},
		}
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != "complete" {
			t.Fatalf("status = %q, issues=%+v", res.Status, res.Issues)
		}
		assertKnownUSD(t, "taxableEarnings", res.Liquidation.TaxableEarnings, 5)
		assertKnownUSD(t, "ordinaryFederalTax", res.Liquidation.OrdinaryFederalTax, 0)
		assertKnownUSD(t, "additionalFederalTax", res.Liquidation.AdditionalFederalTax, 1)
		assertKnownUSD(t, "netCash", res.Liquidation.NetCash, 104)
	})

	t.Run("feb-29-anniversary-normalization", func(t *testing.T) {
		req := planning.Education529ComparisonRequest{
			AsOf:                "2024-02-29",
			OpeningBalance:      planning.USDFromCents(10000),
			OpeningBasis:        edu529USDPtr(10000),
			AnnualReturnBps:     edu529IntPtr(0),
			TuitionInflationBps: edu529IntPtr(500),
			Years: []planning.Education529YearInput{
				{Contribution: planning.USDFromCents(0), QualifiedExpenseAtAsOfPrices: planning.USDFromCents(0)},
				{Contribution: planning.USDFromCents(0), QualifiedExpenseAtAsOfPrices: planning.USDFromCents(10000)},
			},
		}
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Rows[0].Date != "2025-03-01" || res.Rows[1].Date != "2026-03-01" || res.DecisionDate != "2026-03-01" {
			t.Fatalf("unexpected dates: r0=%s r1=%s decision=%s", res.Rows[0].Date, res.Rows[1].Date, res.DecisionDate)
		}
		// 100.00 * (1.05)^2 = 110.25 exactly.
		if res.Rows[1].Expense.Cents() != 11025 {
			t.Fatalf("year 2 inflated expense = %s, want 110.25", res.Rows[1].Expense)
		}
	})

	t.Run("missing-opening-basis-on-positive-opening-balance", func(t *testing.T) {
		req := loadCase2Request(t)
		req.OpeningBasis = nil
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != "insufficient_input" || res.Liquidation.Status != "insufficient_input" || res.Rollover.Status != "complete" {
			t.Fatalf("statuses = top:%s liq:%s roll:%s", res.Status, res.Liquidation.Status, res.Rollover.Status)
		}
		if res.LeftoverBalance.Cents() != 780000 || res.Liquidation.Gross.Cents() != 780000 {
			t.Fatalf("funding balance not preserved: leftover=%s gross=%s", res.LeftoverBalance, res.Liquidation.Gross)
		}
		assertUnknownUSD(t, "row[0].closingBasis", res.Rows[0].ClosingBasis)
		assertUnknownUSD(t, "leftoverBasis", res.LeftoverBasis)
		assertUnknownUSD(t, "leftoverEarnings", res.LeftoverEarnings)
		assertUnknownUSD(t, "liquidation.taxableEarnings", res.Liquidation.TaxableEarnings)
		assertUnknownUSD(t, "liquidation.ordinaryFederalTax", res.Liquidation.OrdinaryFederalTax)
		assertUnknownUSD(t, "liquidation.additionalFederalTax", res.Liquidation.AdditionalFederalTax)
		assertUnknownUSD(t, "liquidation.netCash", res.Liquidation.NetCash)
		assertKnownUSD(t, "rollover.transferable", res.Rollover.Transferable, 600000)
		assertKnownUSD(t, "rollover.retained529", res.Rollover.Retained529, 180000)
		if len(res.Issues) != 1 || res.Issues[0].Code != "missing_evidence" || res.Issues[0].Pointer != "/openingBasis" {
			t.Fatalf("unexpected issues: %+v", res.Issues)
		}
	})
}

func TestCompare529FundingTransferCeilings(t *testing.T) {
	ctx := context.Background()
	base := func() planning.Education529ComparisonRequest {
		return planning.Education529ComparisonRequest{
			AsOf:                   "2026-07-01",
			OpeningBalance:         planning.USDFromCents(1200000),
			OpeningBasis:           edu529USDPtr(1200000),
			Years:                  []planning.Education529YearInput{},
			OrdinaryFederalRateBps: edu529IntPtr(2200),
			Rollover: &planning.Education529RolloverInput{
				AccountOpenedOn:                  "2011-07-01",
				SameBeneficiarySinceOpening:      edu529BoolPtr(true),
				BeneficiaryAgeAtYearEnd:          edu529IntPtr(25),
				SeasonedBalance:                  edu529USDPtr(1200000),
				BeneficiaryCompensation:          edu529USDPtr(1000000),
				TraditionalContributionsThisYear: edu529USDPtr(0),
				RothContributionsThisYear:        edu529USDPtr(0),
				PriorRolloversThisYear:           edu529USDPtr(0),
				PriorLifetimeRollovers:           edu529USDPtr(0),
			},
		}
	}

	for _, tc := range []struct {
		name             string
		mutate           func(*planning.Education529ComparisonRequest)
		wantTransferable int64
		wantRetained     int64
	}{
		{
			name: "day-before-15th-anniversary",
			mutate: func(r *planning.Education529ComparisonRequest) {
				r.AsOf = "2026-06-30"
			},
			wantTransferable: 0,
			wantRetained:     1200000,
		},
		{
			name:             "on-15th-anniversary",
			mutate:           func(r *planning.Education529ComparisonRequest) {},
			wantTransferable: 750000,
			wantRetained:     450000,
		},
		{
			name: "age-49-no-catchup",
			mutate: func(r *planning.Education529ComparisonRequest) {
				r.Rollover.BeneficiaryAgeAtYearEnd = edu529IntPtr(49)
			},
			wantTransferable: 750000,
			wantRetained:     450000,
		},
		{
			name: "age-50-catchup",
			mutate: func(r *planning.Education529ComparisonRequest) {
				r.Rollover.BeneficiaryAgeAtYearEnd = edu529IntPtr(50)
			},
			wantTransferable: 860000,
			wantRetained:     340000,
		},
		{
			name: "prior-lifetime-last-cent",
			mutate: func(r *planning.Education529ComparisonRequest) {
				r.Rollover.PriorLifetimeRollovers = edu529USDPtr(3499999)
			},
			wantTransferable: 1,
			wantRetained:     1199999,
		},
		{
			name: "prior-lifetime-exhausted",
			mutate: func(r *planning.Education529ComparisonRequest) {
				r.Rollover.PriorLifetimeRollovers = edu529USDPtr(3500000)
			},
			wantTransferable: 0,
			wantRetained:     1200000,
		},
		{
			name: "comp-and-other-ira-contributions",
			mutate: func(r *planning.Education529ComparisonRequest) {
				r.Rollover.BeneficiaryCompensation = edu529USDPtr(600000)
				r.Rollover.TraditionalContributionsThisYear = edu529USDPtr(50000)
				r.Rollover.RothContributionsThisYear = edu529USDPtr(25000)
				r.Rollover.PriorRolloversThisYear = edu529USDPtr(100000)
				r.Rollover.PriorLifetimeRollovers = edu529USDPtr(100000)
			},
			wantTransferable: 425000,
			wantRetained:     775000,
		},
		{
			name: "zero-compensation",
			mutate: func(r *planning.Education529ComparisonRequest) {
				r.Rollover.BeneficiaryCompensation = edu529USDPtr(0)
			},
			wantTransferable: 0,
			wantRetained:     1200000,
		},
		{
			name: "seasoned-after-recent-principal-and-loss",
			mutate: func(r *planning.Education529ComparisonRequest) {
				r.Rollover.SeasonedBalance = edu529USDPtr(400000)
			},
			wantTransferable: 400000,
			wantRetained:     800000,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := base()
			tc.mutate(&req)
			res, err := planning.Compare529Funding(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != "complete" || res.Rollover.Status != "complete" {
				t.Fatalf("status = %s / %s, issues = %+v", res.Status, res.Rollover.Status, res.Issues)
			}
			assertKnownUSD(t, "transferable", res.Rollover.Transferable, tc.wantTransferable)
			assertKnownUSD(t, "retained529", res.Rollover.Retained529, tc.wantRetained)
			// Liquidation remains invariant across rollover input changes.
			assertKnownUSD(t, "liquidation.netCash", res.Liquidation.NetCash, 1200000)
		})
	}

	t.Run("omit-seasoned-balance-makes-transfer-unknown", func(t *testing.T) {
		req := base()
		req.Rollover.SeasonedBalance = nil
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != "insufficient_input" || res.Rollover.Status != "insufficient_input" || res.Liquidation.Status != "complete" {
			t.Fatalf("statuses = top:%s roll:%s liq:%s", res.Status, res.Rollover.Status, res.Liquidation.Status)
		}
		assertUnknownUSD(t, "transferable", res.Rollover.Transferable)
		assertUnknownUSD(t, "retained529", res.Rollover.Retained529)
		assertKnownUSD(t, "liquidation.netCash", res.Liquidation.NetCash, 1200000)
		if len(res.Issues) != 1 || res.Issues[0].Code != "missing_evidence" || res.Issues[0].Pointer != "/rollover/seasonedBalance" {
			t.Fatalf("unexpected issues: %+v", res.Issues)
		}
	})
}

func TestCompare529FundingMissingUnsupportedAndInvalid(t *testing.T) {
	ctx := context.Background()

	t.Run("omit-marginal-rate", func(t *testing.T) {
		req := loadCase2Request(t)
		req.OrdinaryFederalRateBps = nil
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != "insufficient_input" || res.Liquidation.Status != "insufficient_input" || res.Rollover.Status != "complete" {
			t.Fatalf("statuses = top:%s liq:%s roll:%s", res.Status, res.Liquidation.Status, res.Rollover.Status)
		}
		assertKnownUSD(t, "taxableEarnings", res.Liquidation.TaxableEarnings, 195000)
		assertUnknownUSD(t, "ordinaryFederalTax", res.Liquidation.OrdinaryFederalTax)
		assertKnownUSD(t, "additionalFederalTax", res.Liquidation.AdditionalFederalTax, 19500)
		assertUnknownUSD(t, "netCash", res.Liquidation.NetCash)
		assertKnownUSD(t, "transferable", res.Rollover.Transferable, 600000)
		assertKnownUSD(t, "retained529", res.Rollover.Retained529, 180000)
		if len(res.Issues) != 1 || res.Issues[0].Code != "missing_evidence" || res.Issues[0].Pointer != "/ordinaryFederalRateBps" {
			t.Fatalf("unexpected issues: %+v", res.Issues)
		}
	})

	t.Run("omit-compensation-vs-explicit-zero", func(t *testing.T) {
		req := loadCase2Request(t)
		req.Rollover.BeneficiaryCompensation = nil
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != "insufficient_input" || res.Rollover.Status != "insufficient_input" || res.Liquidation.Status != "complete" {
			t.Fatalf("statuses = top:%s roll:%s liq:%s", res.Status, res.Rollover.Status, res.Liquidation.Status)
		}
		assertUnknownUSD(t, "transferable", res.Rollover.Transferable)
		if len(res.Issues) != 1 || res.Issues[0].Code != "missing_evidence" || res.Issues[0].Pointer != "/rollover/beneficiaryCompensation" {
			t.Fatalf("unexpected issues: %+v", res.Issues)
		}

		req.Rollover.BeneficiaryCompensation = edu529USDPtr(0)
		resZero, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if resZero.Status != "complete" || resZero.Rollover.Status != "complete" {
			t.Fatalf("explicit zero statuses = top:%s roll:%s", resZero.Status, resZero.Rollover.Status)
		}
		assertKnownUSD(t, "transferable", resZero.Rollover.Transferable, 0)
		assertKnownUSD(t, "retained529", resZero.Rollover.Retained529, 780000)
	})

	t.Run("state-recapture-retains-federal-transfer-and-withholds-net-cash", func(t *testing.T) {
		req := loadCase2Request(t)
		req.RequiredTreatments = []string{"state_tax_recapture"}
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != "unsupported" || res.Rollover.Status != "unsupported" || res.Liquidation.Status != "unsupported" {
			t.Fatalf("statuses = top:%s roll:%s liq:%s", res.Status, res.Rollover.Status, res.Liquidation.Status)
		}
		if res.LeftoverBalance.Cents() != 780000 {
			t.Fatalf("ledger leftover = %s, want 7800.00", res.LeftoverBalance)
		}
		assertKnownUSD(t, "leftoverBasis", res.LeftoverBasis, 585000)
		assertKnownUSD(t, "rollover.transferable", res.Rollover.Transferable, 600000)
		assertKnownUSD(t, "rollover.retained529", res.Rollover.Retained529, 180000)
		assertKnownUSD(t, "liquidation.taxableEarnings", res.Liquidation.TaxableEarnings, 195000)
		assertKnownUSD(t, "liquidation.ordinaryFederalTax", res.Liquidation.OrdinaryFederalTax, 42900)
		assertKnownUSD(t, "liquidation.additionalFederalTax", res.Liquidation.AdditionalFederalTax, 19500)
		assertUnknownUSD(t, "liquidation.netCash", res.Liquidation.NetCash)
		if len(res.Issues) != 1 || res.Issues[0].Code != "unsupported_treatment" || res.Issues[0].Pointer != "/requiredTreatments/0" {
			t.Fatalf("unexpected issues: %+v", res.Issues)
		}
	})

	t.Run("beneficiary-change-marks-rollover-unsupported", func(t *testing.T) {
		req := loadCase2Request(t)
		req.Rollover.SameBeneficiarySinceOpening = edu529BoolPtr(false)
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != "unsupported" || res.Rollover.Status != "unsupported" || res.Liquidation.Status != "complete" {
			t.Fatalf("statuses = top:%s roll:%s liq:%s", res.Status, res.Rollover.Status, res.Liquidation.Status)
		}
		assertUnknownUSD(t, "rollover.transferable", res.Rollover.Transferable)
		assertUnknownUSD(t, "rollover.retained529", res.Rollover.Retained529)
		assertKnownUSD(t, "liquidation.netCash", res.Liquidation.NetCash, 717600)
		if len(res.Issues) != 1 || res.Issues[0].Code != "beneficiary_change" || res.Issues[0].Pointer != "/rollover/sameBeneficiarySinceOpening" {
			t.Fatalf("unexpected issues: %+v", res.Issues)
		}
	})

	t.Run("decision-year-2027-preserves-ledger-and-declines-federal-estimates", func(t *testing.T) {
		req := loadCase2Request(t)
		req.AsOf = "2026-07-01" // 1 year later -> decisionDate 2027-07-01
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.DecisionDate != "2027-07-01" || res.DecisionYear != 2027 {
			t.Fatalf("decision = %s (%d)", res.DecisionDate, res.DecisionYear)
		}
		if res.Status != "unsupported" || res.Rollover.Status != "unsupported" || res.Liquidation.Status != "unsupported" {
			t.Fatalf("statuses = top:%s roll:%s liq:%s", res.Status, res.Rollover.Status, res.Liquidation.Status)
		}
		if res.LeftoverBalance.Cents() != 780000 || len(res.Rows) != 1 {
			t.Fatalf("ledger not preserved: leftover=%s rows=%d", res.LeftoverBalance, len(res.Rows))
		}
		assertKnownUSD(t, "leftoverBasis", res.LeftoverBasis, 585000)
		assertKnownUSD(t, "leftoverEarnings", res.LeftoverEarnings, 195000)
		assertUnknownUSD(t, "rollover.transferable", res.Rollover.Transferable)
		assertUnknownUSD(t, "rollover.retained529", res.Rollover.Retained529)
		assertUnknownUSD(t, "liquidation.taxableEarnings", res.Liquidation.TaxableEarnings)
		assertUnknownUSD(t, "liquidation.ordinaryFederalTax", res.Liquidation.OrdinaryFederalTax)
		assertUnknownUSD(t, "liquidation.additionalFederalTax", res.Liquidation.AdditionalFederalTax)
		assertUnknownUSD(t, "liquidation.netCash", res.Liquidation.NetCash)
		if len(res.Issues) != 1 || res.Issues[0].Code != "unsupported_year" || res.Issues[0].Pointer != "/asOf" {
			t.Fatalf("unexpected issues: %+v", res.Issues)
		}
	})

	t.Run("unsupported-precedence-over-insufficient", func(t *testing.T) {
		req := loadCase2Request(t)
		req.OrdinaryFederalRateBps = nil
		req.Rollover.SameBeneficiarySinceOpening = edu529BoolPtr(false)
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != "unsupported" || res.Liquidation.Status != "insufficient_input" || res.Rollover.Status != "unsupported" {
			t.Fatalf("statuses = top:%s liq:%s roll:%s", res.Status, res.Liquidation.Status, res.Rollover.Status)
		}
		if len(res.Issues) != 2 || res.Issues[0].Pointer != "/ordinaryFederalRateBps" || res.Issues[1].Pointer != "/rollover/sameBeneficiarySinceOpening" {
			t.Fatalf("unexpected sorted issues: %+v", res.Issues)
		}
	})

	t.Run("invalid-requests-with-located-pointers", func(t *testing.T) {
		rawBase, err := os.ReadFile("../examples/compare-529-funding.json")
		if err != nil {
			t.Fatal(err)
		}
		cases := []struct {
			name        string
			raw         string
			wantPointer string
		}{
			{
				name:        "malformed-currency-precision",
				raw:         strings.Replace(string(rawBase), `"10000.00"`, `"10000.001"`, 1),
				wantPointer: "/openingBalance/amount",
			},
			{
				name:        "contradictory-transfer-history",
				raw:         strings.Replace(string(rawBase), `"priorRolloversThisYear": {`+"\n"+`      "currency": "USD",`+"\n"+`      "amount": "0.00"`, `"priorRolloversThisYear": {`+"\n"+`      "currency": "USD",`+"\n"+`      "amount": "100.00"`, 1),
				wantPointer: "/rollover/priorRolloversThisYear",
			},
			{
				name:        "lifetime-above-35000",
				raw:         strings.Replace(string(rawBase), `"priorLifetimeRollovers": {`+"\n"+`      "currency": "USD",`+"\n"+`      "amount": "0.00"`, `"priorLifetimeRollovers": {`+"\n"+`      "currency": "USD",`+"\n"+`      "amount": "35000.01"`, 1),
				wantPointer: "/rollover/priorLifetimeRollovers",
			},
			{
				name:        "seasoned-above-leftover",
				raw:         strings.Replace(string(rawBase), `"seasonedBalance": {`+"\n"+`      "currency": "USD",`+"\n"+`      "amount": "6000.00"`, `"seasonedBalance": {`+"\n"+`      "currency": "USD",`+"\n"+`      "amount": "7800.01"`, 1),
				wantPointer: "/rollover/seasonedBalance",
			},
			{
				name:        "opened-after-asOf",
				raw:         strings.Replace(string(rawBase), `"2011-07-01"`, `"2025-07-02"`, 1),
				wantPointer: "/rollover/accountOpenedOn",
			},
			{
				name:        "invalid-asOf-date",
				raw:         strings.Replace(string(rawBase), `"2025-07-01"`, `"2025-02-30"`, 1),
				wantPointer: "/asOf",
			},
			{
				name:        "negative-opening-balance",
				raw:         `{"asOf":"2026-07-01","openingBalance":{"currency":"USD","amount":"-1.00"},"years":[]}`,
				wantPointer: "/openingBalance",
			},
			{
				name:        "missing-annual-return-for-nonempty-years",
				raw:         `{"asOf":"2025-07-01","openingBalance":{"currency":"USD","amount":"100.00"},"tuitionInflationBps":0,"years":[{"contribution":{"currency":"USD","amount":"0.00"},"qualifiedExpenseAtAsOfPrices":{"currency":"USD","amount":"0.00"}}]}`,
				wantPointer: "/annualReturnBps",
			},
			{
				name:        "unknown-required-treatment",
				raw:         `{"asOf":"2026-07-01","openingBalance":{"currency":"USD","amount":"100.00"},"years":[],"requiredTreatments":["bogus"]}`,
				wantPointer: "/requiredTreatments/0",
			},
			{
				name:        "unknown-field",
				raw:         `{"asOf":"2026-07-01","openingBalance":{"currency":"USD","amount":"100.00"},"years":[],"extra":1}`,
				wantPointer: "/extra",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var req planning.Education529ComparisonRequest
				err := json.Unmarshal([]byte(tc.raw), &req)
				if err == nil {
					_, err = planning.Compare529Funding(ctx, req)
				}
				if err == nil {
					t.Fatalf("%s: expected error, got nil", tc.name)
				}
				ptr, ok := planning.InputPointer(err)
				if !ok || ptr != tc.wantPointer {
					t.Fatalf("%s: pointer = %q (ok=%v), want %q (err=%v)", tc.name, ptr, ok, tc.wantPointer, err)
				}
			})
		}

		// Arithmetic overflow must fail cleanly as an invalid request.
		overflowYears := make([]planning.Education529YearInput, 50)
		for i := range overflowYears {
			overflowYears[i] = planning.Education529YearInput{
				Contribution:                 planning.USDFromCents(0),
				QualifiedExpenseAtAsOfPrices: planning.USDFromCents(1000000000000000),
			}
		}
		_, err = planning.Compare529Funding(ctx, planning.Education529ComparisonRequest{
			AsOf:                "2025-07-01",
			OpeningBalance:      planning.USDFromCents(10000),
			AnnualReturnBps:     edu529IntPtr(10000),
			TuitionInflationBps: edu529IntPtr(10000),
			Years:               overflowYears,
		})
		if err == nil {
			t.Fatal("expected arithmetic overflow error")
		}
	})
}
