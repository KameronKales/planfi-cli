package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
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
					OpeningBalance:      edu529USDPtr(tc.openingCents),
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
			OpeningBalance:      edu529USDPtr(9999),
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
			OpeningBalance: edu529USDPtr(8000),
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
			OpeningBalance:      edu529USDPtr(8000),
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
			OpeningBalance:         edu529USDPtr(105),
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
			OpeningBalance:      edu529USDPtr(10000),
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
			OpeningBalance:         edu529USDPtr(1200000),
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
			OpeningBalance:      edu529USDPtr(10000),
			AnnualReturnBps:     edu529IntPtr(10000),
			TuitionInflationBps: edu529IntPtr(10000),
			Years:               overflowYears,
		})
		if err == nil {
			t.Fatal("expected arithmetic overflow error")
		}
	})
}

func openEdu529TestHousehold(t *testing.T, backend string) *planning.Household {
	t.Helper()
	var (
		h   *planning.Household
		err error
	)
	switch backend {
	case "memory":
		h, err = planning.WithStore(memory.New())
	case "sqlite":
		requireSQLite(t)
		h, err = planning.Open(t.Context(), filepath.Join(t.TempDir(), "edu529.sqlite"))
	default:
		t.Fatalf("unknown backend %q", backend)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func TestInventory529AccountValidation(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h := openEdu529TestHousehold(t, backend)

			// Valid 529 account with openedOn, contributionBasis (including loss position), and beneficiary.
			saved, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:                "edu-529",
					Name:              "College 529",
					Owners:            []string{"Finch"},
					Institution:       "Birch State 529",
					Kind:              "529",
					OpenedOn:          "2011-07-01",
					AsOf:              "2025-07-01",
					Balance:           planning.KnownBalance(planning.USDFromCents(8000)),
					ContributionBasis: edu529USDPtr(10000), // loss position allowed
					Beneficiary:       "Alex",
				},
			})
			if err != nil {
				t.Fatalf("save valid 529 failed: %v", err)
			}
			got, err := h.InvestmentAccount(ctx, "edu-529")
			if err != nil {
				t.Fatalf("read 529 failed: %v", err)
			}
			if got.Account.Kind != "529" || got.Account.OpenedOn != "2011-07-01" ||
				got.Account.Beneficiary != "Alex" ||
				got.Account.ContributionBasis == nil || got.Account.ContributionBasis.Cents() != 10000 ||
				got.Revision != saved.Revision {
				t.Fatalf("round-trip mismatch: %+v", got)
			}

			// Undated 529 account stub with beneficiary is valid without asOf.
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "edu-undated-ben",
					Name:        "Undated Beneficiary 529",
					Owners:      []string{"Finch"},
					Institution: "Birch State 529",
					Kind:        "529",
					Beneficiary: "Blair",
				},
			}); err != nil {
				t.Fatalf("save undated beneficiary 529 failed: %v", err)
			}

			// Confirmed $0.00 basis is valid.
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:                "edu-zero-basis",
					Name:              "Zero Basis 529",
					Owners:            []string{"Finch"},
					Institution:       "Birch State 529",
					Kind:              "529",
					AsOf:              "2025-07-01",
					Balance:           planning.KnownBalance(planning.USDFromCents(0)),
					ContributionBasis: edu529USDPtr(0),
				},
			}); err != nil {
				t.Fatalf("save $0.00 basis 529 failed: %v", err)
			}

			// All 5 required invalid cases return ErrInvalidInput with exact pointers.
			invalidCases := []struct {
				name        string
				account     planning.InvestmentAccount
				wantPointer string
			}{
				{
					name: "multi-owner-529",
					account: planning.InvestmentAccount{
						ID:          "bad-owners",
						Name:        "Joint 529",
						Owners:      []string{"Finch", "River"},
						Institution: "Birch",
						Kind:        "529",
					},
					wantPointer: "/account/owners",
				},
				{
					name: "openedOn-after-asOf",
					account: planning.InvestmentAccount{
						ID:          "bad-opened",
						Name:        "Future Open 529",
						Owners:      []string{"Finch"},
						Institution: "Birch",
						Kind:        "529",
						OpenedOn:    "2025-07-02",
						AsOf:        "2025-07-01",
						Balance:     planning.KnownBalance(planning.USDFromCents(100)),
					},
					wantPointer: "/account/openedOn",
				},
				{
					name: "invalid-openedOn-date",
					account: planning.InvestmentAccount{
						ID:          "bad-opened-date",
						Name:        "Bad Date 529",
						Owners:      []string{"Finch"},
						Institution: "Birch",
						Kind:        "529",
						OpenedOn:    "2025-02-30",
					},
					wantPointer: "/account/openedOn",
				},
				{
					name: "negative-contributionBasis",
					account: planning.InvestmentAccount{
						ID:                "bad-neg-basis",
						Name:              "Neg Basis 529",
						Owners:            []string{"Finch"},
						Institution:       "Birch",
						Kind:              "529",
						AsOf:              "2025-07-01",
						Balance:           planning.KnownBalance(planning.USDFromCents(100)),
						ContributionBasis: edu529USDPtr(-1),
					},
					wantPointer: "/account/contributionBasis",
				},
				{
					name: "contributionBasis-on-non-529",
					account: planning.InvestmentAccount{
						ID:                "bad-kind-basis",
						Name:              "Brokerage With 529 Basis",
						Owners:            []string{"Finch"},
						Institution:       "Birch",
						Kind:              "brokerage",
						AsOf:              "2025-07-01",
						Balance:           planning.KnownBalance(planning.USDFromCents(100)),
						ContributionBasis: edu529USDPtr(50),
					},
					wantPointer: "/account/contributionBasis",
				},
				{
					name: "contributionBasis-without-asOf",
					account: planning.InvestmentAccount{
						ID:                "bad-no-asof",
						Name:              "Undated Basis 529",
						Owners:            []string{"Finch"},
						Institution:       "Birch",
						Kind:              "529",
						ContributionBasis: edu529USDPtr(50),
					},
					wantPointer: "/account/asOf",
				},
				{
					name: "beneficiary-on-brokerage",
					account: planning.InvestmentAccount{
						ID:          "bad-ben-brokerage",
						Name:        "Brokerage With Beneficiary",
						Owners:      []string{"Finch"},
						Institution: "Birch",
						Kind:        "brokerage",
						Beneficiary: "Alex",
					},
					wantPointer: "/account/beneficiary",
				},
				{
					name: "beneficiary-on-hsa",
					account: planning.InvestmentAccount{
						ID:          "bad-ben-hsa",
						Name:        "HSA With Beneficiary",
						Owners:      []string{"Finch"},
						Institution: "Birch",
						Kind:        "hsa",
						Beneficiary: "Alex",
					},
					wantPointer: "/account/beneficiary",
				},
				{
					name: "beneficiary-on-traditional-ira",
					account: planning.InvestmentAccount{
						ID:          "bad-ben-ira",
						Name:        "IRA With Beneficiary",
						Owners:      []string{"Finch"},
						Institution: "Birch",
						Kind:        "traditional-ira",
						Beneficiary: "Alex",
					},
					wantPointer: "/account/beneficiary",
				},
				{
					name: "beneficiary-whitespace-only",
					account: planning.InvestmentAccount{
						ID:          "bad-ben-ws",
						Name:        "Whitespace Beneficiary 529",
						Owners:      []string{"Finch"},
						Institution: "Birch",
						Kind:        "529",
						Beneficiary: "   ",
					},
					wantPointer: "/account/beneficiary",
				},
				{
					name: "beneficiary-surrounding-whitespace",
					account: planning.InvestmentAccount{
						ID:          "bad-ben-pad",
						Name:        "Padded Beneficiary 529",
						Owners:      []string{"Finch"},
						Institution: "Birch",
						Kind:        "529",
						Beneficiary: " Alex",
					},
					wantPointer: "/account/beneficiary",
				},
				{
					name: "beneficiary-control-char",
					account: planning.InvestmentAccount{
						ID:          "bad-ben-ctrl",
						Name:        "Control Beneficiary 529",
						Owners:      []string{"Finch"},
						Institution: "Birch",
						Kind:        "529",
						Beneficiary: "Alex\n",
					},
					wantPointer: "/account/beneficiary",
				},
			}
			for _, tc := range invalidCases {
				t.Run(tc.name, func(t *testing.T) {
					_, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: tc.account})
					if !errors.Is(err, planning.ErrInvalidInput) {
						t.Fatalf("expected ErrInvalidInput, got %v", err)
					}
					ptr, ok := planning.InputPointer(err)
					if !ok || ptr != tc.wantPointer {
						t.Fatalf("pointer = %q (ok=%v), want %q (err=%v)", ptr, ok, tc.wantPointer, err)
					}
				})
			}
		})
	}
}

func TestHouseholdCompare529FundingParity(t *testing.T) {
	ctx := context.Background()
	inlineReq := loadCase2Request(t)
	inlineRes, err := planning.Compare529Funding(ctx, inlineReq)
	if err != nil {
		t.Fatalf("inline Compare529Funding failed: %v", err)
	}
	if inlineRes.Account != nil {
		t.Fatalf("expected nil Account on inline result, got %+v", inlineRes.Account)
	}

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h := openEdu529TestHousehold(t, backend)

			// Inline request through Household delegates directly without setting Account.
			hhInlineRes, err := h.Compare529Funding(ctx, inlineReq)
			if err != nil {
				t.Fatalf("household inline delegate failed: %v", err)
			}
			if !reflect.DeepEqual(hhInlineRes, inlineRes) {
				t.Fatalf("household inline mismatch:\ngot:  %+v\nwant: %+v", hhInlineRes, inlineRes)
			}

			// F1: Save edu-529 matching examples/compare-529-funding.json.
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:                "edu-529",
					Name:              "College 529",
					Owners:            []string{"Finch"},
					Institution:       "Birch State 529",
					Kind:              "529",
					OpenedOn:          "2011-07-01",
					AsOf:              "2025-07-01",
					Balance:           planning.KnownBalance(planning.USDFromCents(1000000)),
					ContributionBasis: edu529USDPtr(800000),
				},
			}); err != nil {
				t.Fatal(err)
			}

			stateBefore, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			rolloverCopy := *inlineReq.Rollover
			rolloverCopy.AccountOpenedOn = ""
			savedReq := planning.Education529ComparisonRequest{
				AccountID:              "edu-529",
				AnnualReturnBps:        inlineReq.AnnualReturnBps,
				TuitionInflationBps:    inlineReq.TuitionInflationBps,
				Years:                  inlineReq.Years,
				OrdinaryFederalRateBps: inlineReq.OrdinaryFederalRateBps,
				Rollover:               &rolloverCopy,
			}
			savedRes, err := h.Compare529Funding(ctx, savedReq)
			if err != nil {
				t.Fatalf("saved Compare529Funding failed: %v", err)
			}
			// Caller's Rollover struct must never be mutated.
			if rolloverCopy.AccountOpenedOn != "" {
				t.Fatalf("caller Rollover was mutated: AccountOpenedOn=%q", rolloverCopy.AccountOpenedOn)
			}

			wantAccount := &planning.Education529AccountSource{
				AccountID:       "edu-529",
				Revision:        "1",
				AsOf:            "2025-07-01",
				StatementAsOf:   "2025-07-01",
				BalanceSource:   "account",
				BasisSource:     "statement",
				OpenedOnSource:  "account",
				BasisAnchorDate: "2025-07-01",
			}
			if !reflect.DeepEqual(savedRes.Account, wantAccount) {
				t.Fatalf("account provenance mismatch:\ngot:  %+v\nwant: %+v", savedRes.Account, wantAccount)
			}
			// Every non-Account field must match inline parity byte-for-byte.
			savedWithoutAccount := savedRes
			savedWithoutAccount.Account = nil
			if !reflect.DeepEqual(savedWithoutAccount, inlineRes) {
				t.Fatalf("saved vs inline parity mismatch:\nsaved:  %+v\ninline: %+v", savedWithoutAccount, inlineRes)
			}

			// Repeat read must produce identical result and leave HouseholdState unchanged.
			savedRes2, err := h.Compare529Funding(ctx, savedReq)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(savedRes2, savedRes) {
				t.Fatalf("repeat read differed:\n1: %+v\n2: %+v", savedRes, savedRes2)
			}
			stateAfter, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(stateBefore, stateAfter) {
				t.Fatalf("read-only compare-529-funding changed household state:\nbefore: %+v\nafter:  %+v", stateBefore, stateAfter)
			}
		})
	}
}

func TestHouseholdCompare529FundingLedgerAndHistory(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h := openEdu529TestHousehold(t, backend)

			// F2: Zero-balance opening statement + non-round flows + boundary flows.
			rev1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "edu-ledger",
					Name:        "Ledger 529",
					Owners:      []string{"Finch"},
					Institution: "Birch State 529",
					Kind:        "529",
					OpenedOn:    "2011-07-01",
					AsOf:        "2011-07-01",
					Balance:     planning.KnownBalance(planning.USDFromCents(0)),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range []planning.InvestmentFlow{
				{ID: "f0", Date: "2011-07-01", ToAccount: "edu-ledger", Amount: planning.USDFromCents(50000)},  // same day as anchor close -> excluded
				{ID: "f1", Date: "2011-07-02", ToAccount: "edu-ledger", Amount: planning.USDFromCents(500001)}, // $5,000.01
				{ID: "f2", Date: "2018-03-15", ToAccount: "edu-ledger", Amount: planning.USDFromCents(300002)}, // $3,000.02
				{ID: "f3", Date: "2026-07-02", ToAccount: "edu-ledger", Amount: planning.USDFromCents(99900)},  // after asOf -> excluded
			} {
				if _, err := h.SaveInvestmentFlow(ctx, f); err != nil {
					t.Fatal(err)
				}
			}
			rev2, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Revision: rev1.Revision,
				Account: planning.InvestmentAccount{
					ID:          "edu-ledger",
					Name:        "Ledger 529",
					Owners:      []string{"Finch"},
					Institution: "Birch State 529",
					Kind:        "529",
					OpenedOn:    "2011-07-01",
					AsOf:        "2026-07-01",
					Balance:     planning.KnownBalance(planning.USDFromCents(1000007)), // $10,000.07
				},
			})
			if err != nil {
				t.Fatal(err)
			}

			res, err := h.Compare529Funding(ctx, planning.Education529ComparisonRequest{
				AccountID:              "edu-ledger",
				AsOf:                   "2026-07-01",
				Years:                  []planning.Education529YearInput{},
				OrdinaryFederalRateBps: edu529IntPtr(2200),
				Rollover: &planning.Education529RolloverInput{
					SeasonedBalance: edu529USDPtr(0),
				},
			})
			if err != nil {
				t.Fatalf("F2 failed: %v", err)
			}
			if res.Status != "complete" {
				t.Fatalf("F2 status = %q, issues = %+v", res.Status, res.Issues)
			}
			assertKnownUSD(t, "F2 leftoverBasis", res.LeftoverBasis, 800003)
			assertKnownUSD(t, "F2 leftoverEarnings", res.LeftoverEarnings, 200004)
			assertKnownUSD(t, "F2 ordinaryFederalTax", res.Liquidation.OrdinaryFederalTax, 44001)
			assertKnownUSD(t, "F2 additionalFederalTax", res.Liquidation.AdditionalFederalTax, 20000)
			assertKnownUSD(t, "F2 netCash", res.Liquidation.NetCash, 936006)
			if res.Account == nil || res.Account.Revision != rev2.Revision ||
				res.Account.BasisSource != "ledger" || res.Account.BasisAnchorDate != "2011-07-01" ||
				res.Account.BalanceSource != "account" || res.Account.OpenedOnSource != "account" {
				t.Fatalf("F2 account provenance = %+v", res.Account)
			}

			// Mid-life contributionBasis anchor + subsequent deposit + historical asOf + backdated same-date revision correction.
			r1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:                "edu-hist",
					Name:              "History 529",
					Owners:            []string{"Finch"},
					Institution:       "Birch State 529",
					Kind:              "529",
					OpenedOn:          "2010-01-01",
					AsOf:              "2025-12-31",
					Balance:           planning.KnownBalance(planning.USDFromCents(1000000)),
					ContributionBasis: edu529USDPtr(700000),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
				ID:        "hist-dep",
				Date:      "2026-03-01",
				ToAccount: "edu-hist",
				Amount:    planning.USDFromCents(100000),
			}); err != nil {
				t.Fatal(err)
			}
			r2, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Revision: r1.Revision,
				Account: planning.InvestmentAccount{
					ID:          "edu-hist",
					Name:        "History 529",
					Owners:      []string{"Finch"},
					Institution: "Birch State 529",
					Kind:        "529",
					OpenedOn:    "2010-01-01",
					AsOf:        "2026-06-30",
					Balance:     planning.KnownBalance(planning.USDFromCents(1150000)),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			// Backdated same-date revision correction on 2025-12-31 updates basis from $7,000.00 to $7,500.00 and balance to $10,200.00.
			r3, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Revision: r2.Revision,
				Account: planning.InvestmentAccount{
					ID:                "edu-hist",
					Name:              "History 529",
					Owners:            []string{"Finch"},
					Institution:       "Birch State 529",
					Kind:              "529",
					OpenedOn:          "2010-01-01",
					AsOf:              "2025-12-31",
					Balance:           planning.KnownBalance(planning.USDFromCents(1020000)),
					ContributionBasis: edu529USDPtr(750000),
				},
			})
			if err != nil {
				t.Fatal(err)
			}

			// Querying 2026-06-30 rolls forward from the corrected 2025-12-31 anchor ($7,500 + $1,000 = $8,500).
			resMid, err := h.Compare529Funding(ctx, planning.Education529ComparisonRequest{
				AccountID:              "edu-hist",
				AsOf:                   "2026-06-30",
				Years:                  []planning.Education529YearInput{},
				OrdinaryFederalRateBps: edu529IntPtr(2000),
				Rollover:               &planning.Education529RolloverInput{SeasonedBalance: edu529USDPtr(0)},
			})
			if err != nil {
				t.Fatalf("mid-life anchor failed: %v", err)
			}
			assertKnownUSD(t, "mid-life leftoverBasis", resMid.LeftoverBasis, 850000)
			assertKnownUSD(t, "mid-life leftoverEarnings", resMid.LeftoverEarnings, 300000)
			if resMid.Account.Revision != r2.Revision || resMid.Account.BasisSource != "ledger" || resMid.Account.BasisAnchorDate != "2025-12-31" {
				t.Fatalf("unexpected mid-life provenance: %+v", resMid.Account)
			}

			// Querying historical 2025-12-31 ignores later 2026-06-30 statement & 2026-03-01 flow, and picks higher revision r3.
			resHist, err := h.Compare529Funding(ctx, planning.Education529ComparisonRequest{
				AccountID:           "edu-hist",
				AsOf:                "2025-12-31",
				AnnualReturnBps:     edu529IntPtr(0),
				TuitionInflationBps: edu529IntPtr(0),
				Years: []planning.Education529YearInput{
					{Contribution: planning.USDFromCents(0), QualifiedExpenseAtAsOfPrices: planning.USDFromCents(0)},
				},
				OrdinaryFederalRateBps: edu529IntPtr(2000),
				Rollover:               &planning.Education529RolloverInput{SeasonedBalance: edu529USDPtr(0)},
			})
			if err != nil {
				t.Fatalf("historical asOf failed: %v", err)
			}
			if resHist.LeftoverBalance.Cents() != 1020000 {
				t.Fatalf("historical leftoverBalance = %s, want 10200.00", resHist.LeftoverBalance)
			}
			assertKnownUSD(t, "historical leftoverBasis", resHist.LeftoverBasis, 750000)
			if resHist.Account.Revision != r3.Revision || resHist.Account.StatementAsOf != "2025-12-31" || resHist.Account.BasisSource != "statement" {
				t.Fatalf("unexpected historical provenance: %+v", resHist.Account)
			}
		})
	}
}

func TestHouseholdCompare529FundingOverrides(t *testing.T) {
	ctx := context.Background()
	h := openEdu529TestHousehold(t, "sqlite")

	// F3: Loss position ($80 balance, $100 basis) vs observable $0.00 openingBasis override.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:                "edu-loss",
			Name:              "Loss 529",
			Owners:            []string{"Finch"},
			Institution:       "Birch State 529",
			Kind:              "529",
			OpenedOn:          "2011-07-01",
			AsOf:              "2026-07-01",
			Balance:           planning.KnownBalance(planning.USDFromCents(8000)),
			ContributionBasis: edu529USDPtr(10000),
		},
	}); err != nil {
		t.Fatal(err)
	}

	f3a, err := h.Compare529Funding(ctx, planning.Education529ComparisonRequest{
		AccountID:              "edu-loss",
		Years:                  []planning.Education529YearInput{},
		OrdinaryFederalRateBps: edu529IntPtr(2200),
		Rollover:               &planning.Education529RolloverInput{SeasonedBalance: edu529USDPtr(0)},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertKnownUSD(t, "F3a leftoverEarnings", f3a.LeftoverEarnings, -2000)
	assertKnownUSD(t, "F3a taxableEarnings", f3a.Liquidation.TaxableEarnings, 0)
	assertKnownUSD(t, "F3a netCash", f3a.Liquidation.NetCash, 8000)
	if f3a.Account.BasisSource != "statement" {
		t.Fatalf("F3a basisSource = %q, want statement", f3a.Account.BasisSource)
	}

	f3b, err := h.Compare529Funding(ctx, planning.Education529ComparisonRequest{
		AccountID:              "edu-loss",
		OpeningBasis:           edu529USDPtr(0), // explicit $0.00 override
		Years:                  []planning.Education529YearInput{},
		OrdinaryFederalRateBps: edu529IntPtr(2200),
		Rollover:               &planning.Education529RolloverInput{SeasonedBalance: edu529USDPtr(0)},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertKnownUSD(t, "F3b leftoverEarnings", f3b.LeftoverEarnings, 8000)
	assertKnownUSD(t, "F3b ordinaryFederalTax", f3b.Liquidation.OrdinaryFederalTax, 1760)
	assertKnownUSD(t, "F3b additionalFederalTax", f3b.Liquidation.AdditionalFederalTax, 800)
	assertKnownUSD(t, "F3b netCash", f3b.Liquidation.NetCash, 5440)
	if f3b.Liquidation.Gross.Cents() != 8000 || f3b.Account.BasisSource != "override" || f3b.Account.BasisAnchorDate != "" {
		t.Fatalf("F3b mismatch: gross=%s account=%+v", f3b.Liquidation.Gross, f3b.Account)
	}

	// Explicit $0.00 openingBalance override.
	zeroBal, err := h.Compare529Funding(ctx, planning.Education529ComparisonRequest{
		AccountID:              "edu-loss",
		OpeningBalance:         edu529USDPtr(0),
		Years:                  []planning.Education529YearInput{},
		OrdinaryFederalRateBps: edu529IntPtr(2200),
	})
	if err != nil {
		t.Fatal(err)
	}
	if zeroBal.LeftoverBalance.Cents() != 0 || zeroBal.Account.BalanceSource != "override" {
		t.Fatalf("zero balance override mismatch: leftover=%s account=%+v", zeroBal.LeftoverBalance, zeroBal.Account)
	}

	// F4: Opening-date override across 15-year cliff.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:                "edu-cliff",
			Name:              "Cliff 529",
			Owners:            []string{"Finch"},
			Institution:       "Birch State 529",
			Kind:              "529",
			OpenedOn:          "2011-07-01",
			AsOf:              "2026-07-01",
			Balance:           planning.KnownBalance(planning.USDFromCents(1200000)),
			ContributionBasis: edu529USDPtr(1200000),
		},
	}); err != nil {
		t.Fatal(err)
	}

	callerRollover := &planning.Education529RolloverInput{
		SameBeneficiarySinceOpening:      edu529BoolPtr(true),
		BeneficiaryAgeAtYearEnd:          edu529IntPtr(25),
		SeasonedBalance:                  edu529USDPtr(1200000),
		BeneficiaryCompensation:          edu529USDPtr(1000000),
		TraditionalContributionsThisYear: edu529USDPtr(0),
		RothContributionsThisYear:        edu529USDPtr(0),
		PriorRolloversThisYear:           edu529USDPtr(0),
		PriorLifetimeRollovers:           edu529USDPtr(0),
	}
	f4a, err := h.Compare529Funding(ctx, planning.Education529ComparisonRequest{
		AccountID:              "edu-cliff",
		Years:                  []planning.Education529YearInput{},
		OrdinaryFederalRateBps: edu529IntPtr(2200),
		Rollover:               callerRollover,
	})
	if err != nil {
		t.Fatal(err)
	}
	if callerRollover.AccountOpenedOn != "" {
		t.Fatalf("callerRollover mutated: %+v", callerRollover)
	}
	assertKnownUSD(t, "F4a transferable", f4a.Rollover.Transferable, 750000)
	assertKnownUSD(t, "F4a retained529", f4a.Rollover.Retained529, 450000)
	assertKnownUSD(t, "F4a liquidation.netCash", f4a.Liquidation.NetCash, 1200000)
	if f4a.Account.OpenedOnSource != "account" {
		t.Fatalf("F4a openedOnSource = %q, want account", f4a.Account.OpenedOnSource)
	}

	overrideRollover := *callerRollover
	overrideRollover.AccountOpenedOn = "2011-07-02"
	f4b, err := h.Compare529Funding(ctx, planning.Education529ComparisonRequest{
		AccountID:              "edu-cliff",
		Years:                  []planning.Education529YearInput{},
		OrdinaryFederalRateBps: edu529IntPtr(2200),
		Rollover:               &overrideRollover,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertKnownUSD(t, "F4b transferable", f4b.Rollover.Transferable, 0)
	assertKnownUSD(t, "F4b retained529", f4b.Rollover.Retained529, 1200000)
	assertKnownUSD(t, "F4b liquidation.netCash", f4b.Liquidation.NetCash, 1200000)
	if f4b.Account.OpenedOnSource != "override" {
		t.Fatalf("F4b openedOnSource = %q, want override", f4b.Account.OpenedOnSource)
	}
}

func TestHouseholdCompare529FundingIncompleteAndSeasoning(t *testing.T) {
	ctx := context.Background()
	inlineReq := loadCase2Request(t)

	newSavedReq := func(accountID string) planning.Education529ComparisonRequest {
		rCopy := *inlineReq.Rollover
		rCopy.AccountOpenedOn = ""
		return planning.Education529ComparisonRequest{
			AccountID:              accountID,
			AnnualReturnBps:        inlineReq.AnnualReturnBps,
			TuitionInflationBps:    inlineReq.TuitionInflationBps,
			Years:                  inlineReq.Years,
			OrdinaryFederalRateBps: inlineReq.OrdinaryFederalRateBps,
			Rollover:               &rCopy,
		}
	}

	checkF5Incomplete := func(t *testing.T, res planning.Education529ComparisonResult, wantMsgSubstr string) {
		t.Helper()
		if res.Status != "insufficient_input" || res.Liquidation.Status != "insufficient_input" || res.Rollover.Status != "complete" {
			t.Fatalf("statuses = top:%s liq:%s roll:%s (issues=%+v)", res.Status, res.Liquidation.Status, res.Rollover.Status, res.Issues)
		}
		if res.LeftoverBalance.Cents() != 780000 {
			t.Fatalf("leftoverBalance = %s, want 7800.00", res.LeftoverBalance)
		}
		assertUnknownUSD(t, "leftoverBasis", res.LeftoverBasis)
		assertUnknownUSD(t, "leftoverEarnings", res.LeftoverEarnings)
		assertUnknownUSD(t, "liquidation.netCash", res.Liquidation.NetCash)
		assertKnownUSD(t, "rollover.transferable", res.Rollover.Transferable, 600000)
		if res.Account == nil || res.Account.BasisSource != "unknown" || res.Account.BasisAnchorDate != "" {
			t.Fatalf("unexpected account provenance: %+v", res.Account)
		}
		if len(res.Issues) != 1 || res.Issues[0].Code != "missing_evidence" || res.Issues[0].Pointer != "/openingBasis" ||
			!strings.Contains(strings.ToLower(res.Issues[0].Message), wantMsgSubstr) {
			t.Fatalf("unexpected issues (want %q): %+v", wantMsgSubstr, res.Issues)
		}
	}

	t.Run("F5a-no-anchor-and-recovery", func(t *testing.T) {
		h := openEdu529TestHousehold(t, "sqlite")
		r1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          "edu-no-anchor",
				Name:        "No Anchor 529",
				Owners:      []string{"Finch"},
				Institution: "Birch",
				Kind:        "529",
				OpenedOn:    "2011-07-01",
				AsOf:        "2025-07-01",
				Balance:     planning.KnownBalance(planning.USDFromCents(1000000)),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
			ID:        "dep-pre",
			Date:      "2025-06-01",
			ToAccount: "edu-no-anchor",
			Amount:    planning.USDFromCents(100000),
		}); err != nil {
			t.Fatal(err)
		}
		res, err := h.Compare529Funding(ctx, newSavedReq("edu-no-anchor"))
		if err != nil {
			t.Fatal(err)
		}
		checkF5Incomplete(t, res, "no verified contributionbasis")

		// Adding a 2025-07-01 revision with contributionBasis: $8,000.00 restores complete / $7,176.00.
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Revision: r1.Revision,
			Account: planning.InvestmentAccount{
				ID:                "edu-no-anchor",
				Name:              "No Anchor 529",
				Owners:            []string{"Finch"},
				Institution:       "Birch",
				Kind:              "529",
				OpenedOn:          "2011-07-01",
				AsOf:              "2025-07-01",
				Balance:           planning.KnownBalance(planning.USDFromCents(1000000)),
				ContributionBasis: edu529USDPtr(800000),
			},
		}); err != nil {
			t.Fatal(err)
		}
		recovered, err := h.Compare529Funding(ctx, newSavedReq("edu-no-anchor"))
		if err != nil {
			t.Fatal(err)
		}
		if recovered.Status != "complete" || recovered.Account.BasisSource != "statement" {
			t.Fatalf("expected recovery complete, got status=%s account=%+v", recovered.Status, recovered.Account)
		}
		assertKnownUSD(t, "recovered netCash", recovered.Liquidation.NetCash, 717600)
	})

	t.Run("F5b-unallocated-withdrawal-and-recovery", func(t *testing.T) {
		h := openEdu529TestHousehold(t, "memory")
		r1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          "edu-wd",
				Name:        "Withdrawal 529",
				Owners:      []string{"Finch"},
				Institution: "Birch",
				Kind:        "529",
				OpenedOn:    "2011-07-01",
				AsOf:        "2011-07-01",
				Balance:     planning.KnownBalance(planning.USDFromCents(0)),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range []planning.InvestmentFlow{
			{ID: "dep-1", Date: "2015-01-10", ToAccount: "edu-wd", Amount: planning.USDFromCents(1200000)},
			{ID: "wd-1", Date: "2024-09-01", FromAccount: "edu-wd", Amount: planning.USDFromCents(300000)},
		} {
			if _, err := h.SaveInvestmentFlow(ctx, f); err != nil {
				t.Fatal(err)
			}
		}
		r2, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Revision: r1.Revision,
			Account: planning.InvestmentAccount{
				ID:          "edu-wd",
				Name:        "Withdrawal 529",
				Owners:      []string{"Finch"},
				Institution: "Birch",
				Kind:        "529",
				OpenedOn:    "2011-07-01",
				AsOf:        "2025-07-01",
				Balance:     planning.KnownBalance(planning.USDFromCents(1000000)),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		res, err := h.Compare529Funding(ctx, newSavedReq("edu-wd"))
		if err != nil {
			t.Fatal(err)
		}
		checkF5Incomplete(t, res, "withdrawal")

		// Subsequent statement with contributionBasis restores complete.
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Revision: r2.Revision,
			Account: planning.InvestmentAccount{
				ID:                "edu-wd",
				Name:              "Withdrawal 529",
				Owners:            []string{"Finch"},
				Institution:       "Birch",
				Kind:              "529",
				OpenedOn:          "2011-07-01",
				AsOf:              "2025-07-01",
				Balance:           planning.KnownBalance(planning.USDFromCents(1000000)),
				ContributionBasis: edu529USDPtr(800000),
			},
		}); err != nil {
			t.Fatal(err)
		}
		recovered, err := h.Compare529Funding(ctx, newSavedReq("edu-wd"))
		if err != nil {
			t.Fatal(err)
		}
		if recovered.Status != "complete" {
			t.Fatalf("expected complete after statement basis, got %s (%+v)", recovered.Status, recovered.Issues)
		}
		assertKnownUSD(t, "recovered netCash", recovered.Liquidation.NetCash, 717600)
	})

	t.Run("F5c-inbound-transfer-and-recovery", func(t *testing.T) {
		h := openEdu529TestHousehold(t, "memory")
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          "edu-a",
				Name:        "Source 529",
				Owners:      []string{"Finch"},
				Institution: "Birch",
				Kind:        "529",
				AsOf:        "2011-07-01",
				Balance:     planning.KnownBalance(planning.USDFromCents(800000)),
			},
		}); err != nil {
			t.Fatal(err)
		}
		r1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          "edu-b",
				Name:        "Target 529",
				Owners:      []string{"Finch"},
				Institution: "Birch",
				Kind:        "529",
				OpenedOn:    "2011-07-01",
				AsOf:        "2011-07-01",
				Balance:     planning.KnownBalance(planning.USDFromCents(0)),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
			ID:          "xfer-1",
			Date:        "2020-01-15",
			FromAccount: "edu-a",
			ToAccount:   "edu-b",
			Amount:      planning.USDFromCents(800000),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Revision: r1.Revision,
			Account: planning.InvestmentAccount{
				ID:          "edu-b",
				Name:        "Target 529",
				Owners:      []string{"Finch"},
				Institution: "Birch",
				Kind:        "529",
				OpenedOn:    "2011-07-01",
				AsOf:        "2025-07-01",
				Balance:     planning.KnownBalance(planning.USDFromCents(1000000)),
			},
		}); err != nil {
			t.Fatal(err)
		}
		res, err := h.Compare529Funding(ctx, newSavedReq("edu-b"))
		if err != nil {
			t.Fatal(err)
		}
		checkF5Incomplete(t, res, "inbound transfer")
	})

	t.Run("F6a-immature-saved-account-omitted-rollover", func(t *testing.T) {
		h := openEdu529TestHousehold(t, "sqlite")
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:                "edu-young",
				Name:              "Young 529",
				Owners:            []string{"Finch"},
				Institution:       "Birch",
				Kind:              "529",
				OpenedOn:          "2020-07-01",
				AsOf:              "2025-07-01",
				Balance:           planning.KnownBalance(planning.USDFromCents(1000000)),
				ContributionBasis: edu529USDPtr(800000),
			},
		}); err != nil {
			t.Fatal(err)
		}
		res, err := h.Compare529Funding(ctx, planning.Education529ComparisonRequest{
			AccountID:              "edu-young",
			AnnualReturnBps:        inlineReq.AnnualReturnBps,
			TuitionInflationBps:    inlineReq.TuitionInflationBps,
			Years:                  inlineReq.Years,
			OrdinaryFederalRateBps: inlineReq.OrdinaryFederalRateBps,
			// Rollover omitted!
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != "complete" || res.Rollover.Status != "complete" || res.Liquidation.Status != "complete" {
			t.Fatalf("F6a statuses = top:%s roll:%s liq:%s (issues=%+v)", res.Status, res.Rollover.Status, res.Liquidation.Status, res.Issues)
		}
		assertKnownUSD(t, "F6a transferable", res.Rollover.Transferable, 0)
		assertKnownUSD(t, "F6a retained529", res.Rollover.Retained529, 780000)
		if res.Account.OpenedOnSource != "account" {
			t.Fatalf("F6a openedOnSource = %q, want account", res.Account.OpenedOnSource)
		}
	})

	t.Run("F6b-seasoned-balance-never-inferred-from-old-deposits", func(t *testing.T) {
		h := openEdu529TestHousehold(t, "sqlite")
		r1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          "edu-mature",
				Name:        "Mature 529",
				Owners:      []string{"Finch"},
				Institution: "Birch",
				Kind:        "529",
				OpenedOn:    "2011-07-01",
				AsOf:        "2011-07-01",
				Balance:     planning.KnownBalance(planning.USDFromCents(0)),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
			ID:        "old-dep",
			Date:      "2015-01-10", // > 5 years old!
			ToAccount: "edu-mature",
			Amount:    planning.USDFromCents(800000),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Revision: r1.Revision,
			Account: planning.InvestmentAccount{
				ID:          "edu-mature",
				Name:        "Mature 529",
				Owners:      []string{"Finch"},
				Institution: "Birch",
				Kind:        "529",
				OpenedOn:    "2011-07-01",
				AsOf:        "2025-07-01",
				Balance:     planning.KnownBalance(planning.USDFromCents(1000000)),
			},
		}); err != nil {
			t.Fatal(err)
		}
		req := newSavedReq("edu-mature")
		req.Rollover.SeasonedBalance = nil // omitted
		res, err := h.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != "insufficient_input" || res.Rollover.Status != "insufficient_input" || res.Liquidation.Status != "complete" {
			t.Fatalf("F6b statuses = top:%s roll:%s liq:%s", res.Status, res.Rollover.Status, res.Liquidation.Status)
		}
		assertUnknownUSD(t, "F6b transferable", res.Rollover.Transferable)
		assertKnownUSD(t, "F6b liquidation.netCash", res.Liquidation.NetCash, 717600)
		if len(res.Issues) != 1 || res.Issues[0].Code != "missing_evidence" || res.Issues[0].Pointer != "/rollover/seasonedBalance" {
			t.Fatalf("F6b issues = %+v", res.Issues)
		}
	})
}

func TestHouseholdCompare529FundingErrors(t *testing.T) {
	ctx := context.Background()
	h := openEdu529TestHousehold(t, "sqlite")

	// Seed accounts covering error boundaries.
	rArch, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "edu-archived",
			Name:        "Archived 529",
			Owners:      []string{"Finch"},
			Institution: "Birch",
			Kind:        "529",
			AsOf:        "2025-07-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(10000)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ArchiveInvestmentAccount(ctx, "edu-archived", rArch.Revision); err != nil {
		t.Fatal(err)
	}
	for _, acct := range []planning.InvestmentAccount{
		{ID: "brok-1", Name: "Brokerage", Owners: []string{"Finch"}, Institution: "Birch", Kind: "brokerage", AsOf: "2025-07-01", Balance: planning.KnownBalance(planning.USDFromCents(10000))},
		{ID: "other-1", Name: "Other", Owners: []string{"Finch"}, Institution: "Birch", Kind: "other", AsOf: "2025-07-01", Balance: planning.KnownBalance(planning.USDFromCents(10000))},
		{ID: "edu-undated", Name: "Undated 529", Owners: []string{"Finch"}, Institution: "Birch", Kind: "529"},
		{ID: "edu-unknown-bal", Name: "Unknown Bal 529", Owners: []string{"Finch"}, Institution: "Birch", Kind: "529", AsOf: "2025-07-01"},
		{ID: "edu-f7", Name: "F7 529", Owners: []string{"Finch"}, Institution: "Birch", Kind: "529", OpenedOn: "2011-07-01", AsOf: "2025-06-30", Balance: planning.KnownBalance(planning.USDFromCents(1000000)), ContributionBasis: edu529USDPtr(800000)},
	} {
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
		ID:        "f7-dep",
		Date:      "2025-07-01",
		ToAccount: "edu-f7",
		Amount:    planning.USDFromCents(100000),
	}); err != nil {
		t.Fatal(err)
	}

	// Missing accountId returns household.ErrNotFound (not ErrInvalidInput) at /accountId.
	_, err = h.Compare529Funding(ctx, planning.Education529ComparisonRequest{
		AccountID: "does-not-exist",
		Years:     []planning.Education529YearInput{},
	})
	if !errors.Is(err, household.ErrNotFound) || errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("missing accountId err = %v, want ErrNotFound without ErrInvalidInput", err)
	}
	if ptr, ok := planning.InputPointer(err); !ok || ptr != "/accountId" {
		t.Fatalf("missing accountId pointer = %q (%v), want /accountId", ptr, ok)
	}

	// Stateless Compare529Funding rejects AccountID != "".
	_, err = planning.Compare529Funding(ctx, planning.Education529ComparisonRequest{
		AccountID: "edu-f7",
		Years:     []planning.Education529YearInput{},
	})
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("stateless accountId err = %v, want ErrInvalidInput", err)
	}
	if ptr, ok := planning.InputPointer(err); !ok || ptr != "/accountId" {
		t.Fatalf("stateless accountId pointer = %q (%v), want /accountId", ptr, ok)
	}

	// Invalid household requests.
	invalidCases := []struct {
		name        string
		req         planning.Education529ComparisonRequest
		wantPointer string
	}{
		{
			name:        "archived-529",
			req:         planning.Education529ComparisonRequest{AccountID: "edu-archived", Years: []planning.Education529YearInput{}},
			wantPointer: "/accountId",
		},
		{
			name:        "non-529-brokerage",
			req:         planning.Education529ComparisonRequest{AccountID: "brok-1", Years: []planning.Education529YearInput{}},
			wantPointer: "/accountId",
		},
		{
			name:        "non-529-other",
			req:         planning.Education529ComparisonRequest{AccountID: "other-1", Years: []planning.Education529YearInput{}},
			wantPointer: "/accountId",
		},
		{
			name:        "undated-529-omitted-asOf",
			req:         planning.Education529ComparisonRequest{AccountID: "edu-undated", Years: []planning.Education529YearInput{}},
			wantPointer: "/asOf",
		},
		{
			name:        "asOf-before-first-statement-without-override",
			req:         planning.Education529ComparisonRequest{AccountID: "edu-f7", AsOf: "2025-06-29", Years: []planning.Education529YearInput{}},
			wantPointer: "/asOf",
		},
		{
			name:        "unknown-balance-without-override",
			req:         planning.Education529ComparisonRequest{AccountID: "edu-unknown-bal", Years: []planning.Education529YearInput{}},
			wantPointer: "/accountId",
		},
		{
			name:        "F7a-post-statement-unreflected-flow",
			req:         planning.Education529ComparisonRequest{AccountID: "edu-f7", AsOf: "2025-07-01", Years: []planning.Education529YearInput{}},
			wantPointer: "/asOf",
		},
		{
			name:        "whitespace-accountId",
			req:         planning.Education529ComparisonRequest{AccountID: "  ", Years: []planning.Education529YearInput{}},
			wantPointer: "/accountId",
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.Compare529Funding(ctx, tc.req)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			ptr, ok := planning.InputPointer(err)
			if !ok || ptr != tc.wantPointer {
				t.Fatalf("pointer = %q (%v), want %q (err=%v)", ptr, ok, tc.wantPointer, err)
			}
		})
	}

	// F7(b): Passing explicit openingBalance: $11,000.00 succeeds with rolled-forward $9,000.00 basis.
	f7b, err := h.Compare529Funding(ctx, planning.Education529ComparisonRequest{
		AccountID:              "edu-f7",
		AsOf:                   "2025-07-01",
		OpeningBalance:         edu529USDPtr(1100000),
		AnnualReturnBps:        edu529IntPtr(0),
		TuitionInflationBps:    edu529IntPtr(0),
		Years:                  []planning.Education529YearInput{{Contribution: planning.USDFromCents(0), QualifiedExpenseAtAsOfPrices: planning.USDFromCents(0)}},
		OrdinaryFederalRateBps: edu529IntPtr(2200),
		Rollover:               &planning.Education529RolloverInput{SeasonedBalance: edu529USDPtr(0)},
	})
	if err != nil {
		t.Fatalf("F7b failed: %v", err)
	}
	assertKnownUSD(t, "F7b leftoverBasis", f7b.LeftoverBasis, 900000)
	assertKnownUSD(t, "F7b leftoverEarnings", f7b.LeftoverEarnings, 200000)
	if f7b.Account.BalanceSource != "override" || f7b.Account.BasisSource != "ledger" || f7b.Account.BasisAnchorDate != "2025-06-30" {
		t.Fatalf("F7b account provenance = %+v", f7b.Account)
	}

	// Wire JSON rejects explicitly blank accountId and asOf.
	for _, wireTC := range []struct {
		name        string
		raw         string
		wantPointer string
	}{
		{"blank-accountId", `{"accountId":"","years":[]}`, "/accountId"},
		{"whitespace-accountId", `{"accountId":"   ","years":[]}`, "/accountId"},
		{"blank-asOf", `{"accountId":"edu-f7","asOf":"","years":[]}`, "/asOf"},
	} {
		t.Run(wireTC.name, func(t *testing.T) {
			var req planning.Education529ComparisonRequest
			err := json.Unmarshal([]byte(wireTC.raw), &req)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			ptr, ok := planning.InputPointer(err)
			if !ok || ptr != wireTC.wantPointer {
				t.Fatalf("pointer = %q (%v), want %q (err=%v)", ptr, ok, wireTC.wantPointer, err)
			}
		})
	}
}

func TestHouseholdCompare529FundingBeneficiarySiblings(t *testing.T) {
	ctx := context.Background()
	inlineReq := loadCase2Request(t)
	inlineRes, err := planning.Compare529Funding(ctx, inlineReq)
	if err != nil {
		t.Fatal(err)
	}

	newSavedReq := func(accountID string) planning.Education529ComparisonRequest {
		rCopy := *inlineReq.Rollover
		rCopy.AccountOpenedOn = ""
		return planning.Education529ComparisonRequest{
			AccountID:              accountID,
			AnnualReturnBps:        inlineReq.AnnualReturnBps,
			TuitionInflationBps:    inlineReq.TuitionInflationBps,
			Years:                  inlineReq.Years,
			OrdinaryFederalRateBps: inlineReq.OrdinaryFederalRateBps,
			Rollover:               &rCopy,
		}
	}

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h := openEdu529TestHousehold(t, backend)

			// Seed a 2-beneficiary household (Alex and Blair) plus an untagged 529.
			for _, acct := range []planning.InvestmentAccount{
				{
					ID:                "edu-alex-1",
					Name:              "Alex Primary 529",
					Owners:            []string{"Finch"},
					Institution:       "Birch State 529",
					Kind:              "529",
					Beneficiary:       "Alex",
					OpenedOn:          "2011-07-01",
					AsOf:              "2025-07-01",
					Balance:           planning.KnownBalance(planning.USDFromCents(1000000)),
					ContributionBasis: edu529USDPtr(800000),
				},
				{
					ID:                "edu-blair-1",
					Name:              "Blair College 529",
					Owners:            []string{"Finch"},
					Institution:       "Birch State 529",
					Kind:              "529",
					Beneficiary:       "Blair",
					OpenedOn:          "2011-07-01",
					AsOf:              "2025-07-01",
					Balance:           planning.KnownBalance(planning.USDFromCents(1000000)),
					ContributionBasis: edu529USDPtr(800000),
				},
				{
					ID:                "edu-untagged",
					Name:              "Untagged 529",
					Owners:            []string{"Finch"},
					Institution:       "Birch State 529",
					Kind:              "529",
					OpenedOn:          "2011-07-01",
					AsOf:              "2025-07-01",
					Balance:           planning.KnownBalance(planning.USDFromCents(1000000)),
					ContributionBasis: edu529USDPtr(800000),
				},
			} {
				if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct}); err != nil {
					t.Fatal(err)
				}
			}

			// Distinct beneficiaries emit beneficiary provenance with no sibling warning.
			alexSolo, err := h.Compare529Funding(ctx, newSavedReq("edu-alex-1"))
			if err != nil {
				t.Fatal(err)
			}
			if alexSolo.Status != "complete" || alexSolo.Account == nil ||
				alexSolo.Account.Beneficiary != "Alex" ||
				len(alexSolo.Account.SiblingBeneficiaryAccountIDs) != 0 ||
				alexSolo.Account.SharedBeneficiaryWarning != "" {
				t.Fatalf("unexpected 2-beneficiary Alex provenance: %+v", alexSolo.Account)
			}
			alexWithoutAcct := alexSolo
			alexWithoutAcct.Account = nil
			if !reflect.DeepEqual(alexWithoutAcct, inlineRes) {
				t.Fatalf("2-beneficiary Alex calculation mismatch:\ngot:  %+v\nwant: %+v", alexWithoutAcct, inlineRes)
			}

			blairSolo, err := h.Compare529Funding(ctx, newSavedReq("edu-blair-1"))
			if err != nil {
				t.Fatal(err)
			}
			if blairSolo.Account == nil || blairSolo.Account.Beneficiary != "Blair" ||
				len(blairSolo.Account.SiblingBeneficiaryAccountIDs) != 0 ||
				blairSolo.Account.SharedBeneficiaryWarning != "" {
				t.Fatalf("unexpected 2-beneficiary Blair provenance: %+v", blairSolo.Account)
			}

			untaggedRes, err := h.Compare529Funding(ctx, newSavedReq("edu-untagged"))
			if err != nil {
				t.Fatal(err)
			}
			if untaggedRes.Account == nil || untaggedRes.Account.Beneficiary != "" ||
				len(untaggedRes.Account.SiblingBeneficiaryAccountIDs) != 0 ||
				untaggedRes.Account.SharedBeneficiaryWarning != "" {
				t.Fatalf("unexpected untagged provenance: %+v", untaggedRes.Account)
			}

			// Add two sibling 529 accounts sharing Alex (case-insensitive) plus an archived sibling.
			for _, acct := range []planning.InvestmentAccount{
				{
					ID:          "edu-alex-3",
					Name:        "Alex Secondary 529",
					Owners:      []string{"River"},
					Institution: "Cedar 529",
					Kind:        "529",
					Beneficiary: "Alex",
					AsOf:        "2025-08-01",
					Balance:     planning.KnownBalance(planning.USDFromCents(500000)),
				},
				{
					ID:          "edu-alex-2",
					Name:        "Alex Grandparent 529",
					Owners:      []string{"Finch"},
					Institution: "Oak 529",
					Kind:        "529",
					Beneficiary: "alex", // case-insensitive match
				},
			} {
				if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct}); err != nil {
					t.Fatal(err)
				}
			}
			archDetail, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "edu-alex-archived",
					Name:        "Archived Alex 529",
					Owners:      []string{"Finch"},
					Institution: "Birch",
					Kind:        "529",
					Beneficiary: "Alex",
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveInvestmentAccount(ctx, "edu-alex-archived", archDetail.Revision); err != nil {
				t.Fatal(err)
			}

			// Querying edu-alex-1 detects both active siblings in sorted order and surfaces the $35,000 cap warning.
			alexShared, err := h.Compare529Funding(ctx, newSavedReq("edu-alex-1"))
			if err != nil {
				t.Fatal(err)
			}
			if alexShared.Status != "complete" || len(alexShared.Issues) != 0 {
				t.Fatalf("shared-beneficiary provenance must preserve complete status: status=%s issues=%+v", alexShared.Status, alexShared.Issues)
			}
			wantSiblings := []string{"edu-alex-2", "edu-alex-3"}
			if alexShared.Account == nil || alexShared.Account.Beneficiary != "Alex" ||
				!reflect.DeepEqual(alexShared.Account.SiblingBeneficiaryAccountIDs, wantSiblings) {
				t.Fatalf("siblingBeneficiaryAccountIds = %+v, want %v", alexShared.Account, wantSiblings)
			}
			for _, substr := range []string{"Alex", "edu-alex-2", "edu-alex-3", "$35,000.00", "priorLifetimeRollovers"} {
				if !strings.Contains(alexShared.Account.SharedBeneficiaryWarning, substr) {
					t.Fatalf("sharedBeneficiaryWarning missing %q: %q", substr, alexShared.Account.SharedBeneficiaryWarning)
				}
			}

			// Accounting for $30,000.00 prior lifetime rollovers from a sibling caps remaining transfer at $5,000.00.
			cappedReq := newSavedReq("edu-alex-1")
			cappedReq.Rollover.PriorLifetimeRollovers = edu529USDPtr(3000000)
			cappedRes, err := h.Compare529Funding(ctx, cappedReq)
			if err != nil {
				t.Fatal(err)
			}
			if cappedRes.Status != "complete" {
				t.Fatalf("capped status = %s, issues=%+v", cappedRes.Status, cappedRes.Issues)
			}
			assertKnownUSD(t, "capped transferable", cappedRes.Rollover.Transferable, 500000)
			assertKnownUSD(t, "capped retained529", cappedRes.Rollover.Retained529, 280000)
			if !reflect.DeepEqual(cappedRes.Account.SiblingBeneficiaryAccountIDs, wantSiblings) {
				t.Fatalf("capped siblings = %v, want %v", cappedRes.Account.SiblingBeneficiaryAccountIDs, wantSiblings)
			}

			// Blair remains unaffected by Alex's sibling accounts.
			blairAfter, err := h.Compare529Funding(ctx, newSavedReq("edu-blair-1"))
			if err != nil {
				t.Fatal(err)
			}
			if len(blairAfter.Account.SiblingBeneficiaryAccountIDs) != 0 || blairAfter.Account.SharedBeneficiaryWarning != "" {
				t.Fatalf("Blair unexpectedly flagged as shared: %+v", blairAfter.Account)
			}

			// Inventory search finds active accounts by beneficiary label.
			inv, err := h.InvestmentAccounts(ctx, planning.InvestmentAccountFilter{Kind: "529", Search: "alex"})
			if err != nil {
				t.Fatal(err)
			}
			if len(inv.Accounts) != 3 {
				t.Fatalf("expected 3 active Alex 529 accounts, got %d", len(inv.Accounts))
			}
		})
	}
}

func makeMultiYear529Request(balanceCents, basisCents, seasonedCents int64, scheduleYears int) planning.Education529ComparisonRequest {
	return planning.Education529ComparisonRequest{
		AsOf:                   "2026-07-01",
		OpeningBalance:         edu529USDPtr(balanceCents),
		OpeningBasis:           edu529USDPtr(basisCents),
		Years:                  []planning.Education529YearInput{},
		OrdinaryFederalRateBps: edu529IntPtr(2200),
		Rollover: &planning.Education529RolloverInput{
			AccountOpenedOn:                  "2011-07-01",
			SameBeneficiarySinceOpening:      edu529BoolPtr(true),
			BeneficiaryAgeAtYearEnd:          edu529IntPtr(25),
			SeasonedBalance:                  edu529USDPtr(seasonedCents),
			BeneficiaryCompensation:          edu529USDPtr(1000000),
			TraditionalContributionsThisYear: edu529USDPtr(0),
			RothContributionsThisYear:        edu529USDPtr(0),
			PriorRolloversThisYear:           edu529USDPtr(0),
			PriorLifetimeRollovers:           edu529USDPtr(0),
			ScheduleYears:                    edu529IntPtr(scheduleYears),
		},
	}
}

func TestCompare529FundingMultiYearRolloverSchedule(t *testing.T) {
	ctx := context.Background()

	t.Run("30k-4-year-schedule", func(t *testing.T) {
		req := makeMultiYear529Request(3000000, 1800000, 3000000, 4)
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatalf("Compare529Funding failed: %v", err)
		}
		if res.Status != "complete" || res.Rollover.Status != "complete" {
			t.Fatalf("unexpected status: top=%s rollover=%s issues=%+v", res.Status, res.Rollover.Status, res.Issues)
		}
		assertKnownUSD(t, "rollover.transferable", res.Rollover.Transferable, 3000000)
		assertKnownUSD(t, "rollover.retained529", res.Rollover.Retained529, 0)
		if res.HybridLiquidation != nil {
			t.Fatalf("expected nil hybridLiquidation when omitted, got %+v", res.HybridLiquidation)
		}
		if len(res.Rollover.Schedule) != 4 {
			t.Fatalf("schedule len = %d, want 4", len(res.Rollover.Schedule))
		}
		wantDates := []string{"2026-07-01", "2027-07-01", "2028-07-01", "2029-07-01"}
		wantYears := []int{2026, 2027, 2028, 2029}
		wantBasis := []string{"statutory", "projected_flat", "projected_flat", "projected_flat"}
		wantCum := []int64{750000, 1500000, 2250000, 3000000}
		wantRemCap := []int64{2750000, 2000000, 1250000, 500000}
		wantRem529 := []int64{2250000, 1500000, 750000, 0}
		for i, row := range res.Rollover.Schedule {
			if row.Date != wantDates[i] || row.TaxYear != wantYears[i] || row.LimitBasis != wantBasis[i] {
				t.Fatalf("slot[%d] header = %+v", i, row)
			}
			assertKnownUSD(t, "annualLimit", row.AnnualLimit, 750000)
			if row.Transferable.Cents() != 750000 || row.CumulativeTransferred.Cents() != wantCum[i] || row.Remaining529.Cents() != wantRem529[i] {
				t.Fatalf("slot[%d] amounts = %+v", i, row)
			}
			assertKnownUSD(t, "remainingLifetimeCap", row.RemainingLifetimeCap, wantRemCap[i])
		}
	})

	t.Run("35k-5-year-lifetime-cap-exhaustion", func(t *testing.T) {
		req := makeMultiYear529Request(3500000, 2000000, 3500000, 5)
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatalf("Compare529Funding failed: %v", err)
		}
		assertKnownUSD(t, "rollover.transferable", res.Rollover.Transferable, 3500000)
		assertKnownUSD(t, "rollover.retained529", res.Rollover.Retained529, 0)
		if len(res.Rollover.Schedule) != 5 {
			t.Fatalf("schedule len = %d, want 5", len(res.Rollover.Schedule))
		}
		last := res.Rollover.Schedule[4]
		if last.Date != "2030-07-01" || last.TaxYear != 2030 || last.LimitBasis != "projected_flat" ||
			last.Transferable.Cents() != 500000 || last.CumulativeTransferred.Cents() != 3500000 || last.Remaining529.Cents() != 0 {
			t.Fatalf("slot[4] = %+v", last)
		}
		assertKnownUSD(t, "slot[4].remainingLifetimeCap", last.RemainingLifetimeCap, 0)

		// Year 6 after exhaustion transfers $0.00.
		req.Rollover.ScheduleYears = edu529IntPtr(6)
		res6, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatalf("6-year schedule failed: %v", err)
		}
		if len(res6.Rollover.Schedule) != 6 || res6.Rollover.Schedule[5].Transferable.Cents() != 0 {
			t.Fatalf("slot[5] = %+v", res6.Rollover.Schedule[5])
		}
	})

	t.Run("age-49-to-50-catchup-step-up", func(t *testing.T) {
		req := makeMultiYear529Request(2000000, 1500000, 2000000, 3)
		req.Rollover.BeneficiaryAgeAtYearEnd = edu529IntPtr(49)
		req.Rollover.BeneficiaryCompensation = edu529USDPtr(2000000)
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		assertKnownUSD(t, "slot[0].annualLimit", res.Rollover.Schedule[0].AnnualLimit, 750000)
		assertKnownUSD(t, "slot[1].annualLimit", res.Rollover.Schedule[1].AnnualLimit, 860000)
		assertKnownUSD(t, "slot[2].annualLimit", res.Rollover.Schedule[2].AnnualLimit, 860000)
		if res.Rollover.Schedule[0].Transferable.Cents() != 750000 ||
			res.Rollover.Schedule[1].Transferable.Cents() != 860000 ||
			res.Rollover.Schedule[2].Transferable.Cents() != 390000 {
			t.Fatalf("unexpected catch-up schedule: %+v", res.Rollover.Schedule)
		}
		assertKnownUSD(t, "rollover.transferable", res.Rollover.Transferable, 2000000)
	})

	t.Run("immature-slot-0-becomes-mature-slot-1", func(t *testing.T) {
		req := makeMultiYear529Request(1200000, 1000000, 1200000, 3)
		req.AsOf = "2026-06-30" // 1 day before 15th anniversary of 2011-07-01
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Rollover.Schedule[0].Transferable.Cents() != 0 ||
			res.Rollover.Schedule[1].Transferable.Cents() != 750000 ||
			res.Rollover.Schedule[2].Transferable.Cents() != 450000 {
			t.Fatalf("unexpected delayed maturity schedule: %+v", res.Rollover.Schedule)
		}
		assertKnownUSD(t, "rollover.transferable", res.Rollover.Transferable, 1200000)
		assertKnownUSD(t, "rollover.retained529", res.Rollover.Retained529, 0)
	})

	t.Run("immature-across-entire-schedule-binding-zero", func(t *testing.T) {
		req := makeMultiYear529Request(1200000, 1000000, 1200000, 3)
		req.Rollover.AccountOpenedOn = "2016-07-01" // 15th anniversary is 2031-07-01
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		assertKnownUSD(t, "rollover.transferable", res.Rollover.Transferable, 0)
		assertKnownUSD(t, "rollover.retained529", res.Rollover.Retained529, 1200000)
		if len(res.Rollover.Schedule) != 3 {
			t.Fatalf("expected 3 zero rows, got %d", len(res.Rollover.Schedule))
		}
		for i, row := range res.Rollover.Schedule {
			if row.Transferable.Cents() != 0 || row.Remaining529.Cents() != 1200000 {
				t.Fatalf("slot[%d] = %+v", i, row)
			}
		}
	})

	t.Run("current-year-ira-contributions-only-reduce-slot-0", func(t *testing.T) {
		req := makeMultiYear529Request(3000000, 2000000, 3000000, 5)
		req.Rollover.RothContributionsThisYear = edu529USDPtr(250000)
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		want := []int64{500000, 750000, 750000, 750000, 250000}
		for i, w := range want {
			if res.Rollover.Schedule[i].Transferable.Cents() != w {
				t.Fatalf("slot[%d] transferable = %s, want %s", i, res.Rollover.Schedule[i].Transferable, planning.USDFromCents(w))
			}
		}
		assertKnownUSD(t, "rollover.transferable", res.Rollover.Transferable, 3000000)
	})

	t.Run("scheduleYears-1-matches-single-date-and-emits-1-row", func(t *testing.T) {
		base := loadCase2Request(t)
		single, err := planning.Compare529Funding(ctx, base)
		if err != nil {
			t.Fatal(err)
		}
		if single.Rollover.Schedule != nil {
			t.Fatalf("expected nil schedule when scheduleYears omitted")
		}
		base.Rollover.ScheduleYears = edu529IntPtr(1)
		sched1, err := planning.Compare529Funding(ctx, base)
		if err != nil {
			t.Fatal(err)
		}
		if len(sched1.Rollover.Schedule) != 1 || sched1.Rollover.Schedule[0].LimitBasis != "statutory" ||
			sched1.Rollover.Schedule[0].Transferable.Cents() != 600000 {
			t.Fatalf("unexpected 1-year schedule: %+v", sched1.Rollover.Schedule)
		}
		assertKnownUSD(t, "transferable", sched1.Rollover.Transferable, 600000)
		assertKnownUSD(t, "retained529", sched1.Rollover.Retained529, 180000)
	})

	t.Run("invalid-scheduleYears-rejected", func(t *testing.T) {
		for _, bad := range []int{-1, 0, 11} {
			req := makeMultiYear529Request(3000000, 2000000, 3000000, bad)
			_, err := planning.Compare529Funding(ctx, req)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("scheduleYears=%d: expected ErrInvalidInput, got %v", bad, err)
			}
			ptr, ok := planning.InputPointer(err)
			if !ok || ptr != "/rollover/scheduleYears" {
				t.Fatalf("scheduleYears=%d: pointer = %q (%v), want /rollover/scheduleYears", bad, ptr, ok)
			}
		}
	})
}

func TestCompare529FundingHybridLiquidation(t *testing.T) {
	ctx := context.Background()

	t.Run("50k-leftover-35k-rollover-15k-liquidation", func(t *testing.T) {
		req := makeMultiYear529Request(5000000, 3000000, 5000000, 5)
		req.HybridLiquidation = true
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatalf("Compare529Funding failed: %v", err)
		}
		if res.Status != "complete" || res.HybridLiquidation == nil || res.HybridLiquidation.Status != "complete" {
			t.Fatalf("unexpected hybrid status: top=%s hybrid=%+v", res.Status, res.HybridLiquidation)
		}
		// Full liquidation baseline: $20k earnings -> $4,400 ord + $2,000 pen = $6,400 tax -> $43,600 net cash.
		assertKnownUSD(t, "liquidation.netCash", res.Liquidation.NetCash, 4360000)

		// Hybrid: $35k rolled over + $15k liquidated (40% earnings = $6,000; 22% ord = $1,320; 10% pen = $600; net = $13,080; total = $48,080).
		h := res.HybridLiquidation
		assertKnownUSD(t, "hybrid.rolloverTransferred", h.RolloverTransferred, 3500000)
		assertKnownUSD(t, "hybrid.gross", h.Gross, 1500000)
		assertKnownUSD(t, "hybrid.taxableEarnings", h.TaxableEarnings, 600000)
		assertKnownUSD(t, "hybrid.ordinaryFederalTax", h.OrdinaryFederalTax, 132000)
		assertKnownUSD(t, "hybrid.additionalFederalTax", h.AdditionalFederalTax, 60000)
		assertKnownUSD(t, "hybrid.netCash", h.NetCash, 1308000)
		assertKnownUSD(t, "hybrid.totalAfterTaxValue", h.TotalAfterTaxValue, 4808000)
		if h.PenaltyWaiverApplied != nil || h.PenaltyWaivedEarnings != nil {
			t.Fatalf("expected nil waiver fields when waiver omitted, got %+v", h)
		}
	})

	t.Run("50k-hybrid-with-partial-and-full-scholarship-waiver", func(t *testing.T) {
		// Partial waiver: $5,000 on $15,000 remainder -> $2,000 waived earnings -> $400 penalty (vs $600), $1,320 ord retained, $13,280 net, $48,280 total.
		req := makeMultiYear529Request(5000000, 3000000, 5000000, 5)
		req.HybridLiquidation = true
		req.LiquidationPenaltyWaiverAmount = edu529USDPtr(500000)
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		h := res.HybridLiquidation
		if h == nil || h.PenaltyWaiverApplied == nil || h.PenaltyWaivedEarnings == nil {
			t.Fatalf("expected populated hybrid waiver fields, got %+v", h)
		}
		assertKnownUSD(t, "hybrid.penaltyWaiverApplied", *h.PenaltyWaiverApplied, 500000)
		assertKnownUSD(t, "hybrid.penaltyWaivedEarnings", *h.PenaltyWaivedEarnings, 200000)
		assertKnownUSD(t, "hybrid.ordinaryFederalTax", h.OrdinaryFederalTax, 132000)
		assertKnownUSD(t, "hybrid.additionalFederalTax", h.AdditionalFederalTax, 40000)
		assertKnownUSD(t, "hybrid.netCash", h.NetCash, 1328000)
		assertKnownUSD(t, "hybrid.totalAfterTaxValue", h.TotalAfterTaxValue, 4828000)

		// Full waiver ($20,000 >= $15,000 remainder): $15,000 applied, $6,000 waived earnings, $0 penalty, $1,320 ord, $13,680 net, $48,680 total.
		req.LiquidationPenaltyWaiverAmount = edu529USDPtr(2000000)
		resFull, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		hf := resFull.HybridLiquidation
		assertKnownUSD(t, "hybridFull.penaltyWaiverApplied", *hf.PenaltyWaiverApplied, 1500000)
		assertKnownUSD(t, "hybridFull.penaltyWaivedEarnings", *hf.PenaltyWaivedEarnings, 600000)
		assertKnownUSD(t, "hybridFull.ordinaryFederalTax", hf.OrdinaryFederalTax, 132000)
		assertKnownUSD(t, "hybridFull.additionalFederalTax", hf.AdditionalFederalTax, 0)
		assertKnownUSD(t, "hybridFull.netCash", hf.NetCash, 1368000)
		assertKnownUSD(t, "hybridFull.totalAfterTaxValue", hf.TotalAfterTaxValue, 4868000)
	})

	t.Run("hybrid-zero-remainder-and-loss-remainder", func(t *testing.T) {
		// $30k fully rolled over -> $0 remainder -> $30k total after-tax value.
		reqZero := makeMultiYear529Request(3000000, 1800000, 3000000, 4)
		reqZero.HybridLiquidation = true
		resZero, err := planning.Compare529Funding(ctx, reqZero)
		if err != nil {
			t.Fatal(err)
		}
		assertKnownUSD(t, "hybridZero.gross", resZero.HybridLiquidation.Gross, 0)
		assertKnownUSD(t, "hybridZero.netCash", resZero.HybridLiquidation.NetCash, 0)
		assertKnownUSD(t, "hybridZero.totalAfterTaxValue", resZero.HybridLiquidation.TotalAfterTaxValue, 3000000)

		// $50k balance with $60k basis (loss): $35k rollover + $15k tax-free liquidation -> $50k total.
		reqLoss := makeMultiYear529Request(5000000, 6000000, 5000000, 5)
		reqLoss.HybridLiquidation = true
		resLoss, err := planning.Compare529Funding(ctx, reqLoss)
		if err != nil {
			t.Fatal(err)
		}
		assertKnownUSD(t, "hybridLoss.taxableEarnings", resLoss.HybridLiquidation.TaxableEarnings, 0)
		assertKnownUSD(t, "hybridLoss.ordinaryFederalTax", resLoss.HybridLiquidation.OrdinaryFederalTax, 0)
		assertKnownUSD(t, "hybridLoss.additionalFederalTax", resLoss.HybridLiquidation.AdditionalFederalTax, 0)
		assertKnownUSD(t, "hybridLoss.netCash", resLoss.HybridLiquidation.NetCash, 1500000)
		assertKnownUSD(t, "hybridLoss.totalAfterTaxValue", resLoss.HybridLiquidation.TotalAfterTaxValue, 5000000)
	})

	t.Run("hybrid-single-date-and-incomplete-unsupported-states", func(t *testing.T) {
		// Single-date hybrid on worked case: $6,000 rollover + $1,800 liquidation ($450 earnings, $99 ord, $45 pen, $1,656 net, $7,656 total).
		req := loadCase2Request(t)
		req.HybridLiquidation = true
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		assertKnownUSD(t, "singleHybrid.gross", res.HybridLiquidation.Gross, 180000)
		assertKnownUSD(t, "singleHybrid.taxableEarnings", res.HybridLiquidation.TaxableEarnings, 45000)
		assertKnownUSD(t, "singleHybrid.ordinaryFederalTax", res.HybridLiquidation.OrdinaryFederalTax, 9900)
		assertKnownUSD(t, "singleHybrid.additionalFederalTax", res.HybridLiquidation.AdditionalFederalTax, 4500)
		assertKnownUSD(t, "singleHybrid.netCash", res.HybridLiquidation.NetCash, 165600)
		assertKnownUSD(t, "singleHybrid.totalAfterTaxValue", res.HybridLiquidation.TotalAfterTaxValue, 765600)

		// Missing marginal rate preserves gross, taxableEarnings, additionalFederalTax, but withholds ordTax/netCash/totalAfterTaxValue.
		reqNoRate := req
		reqNoRate.OrdinaryFederalRateBps = nil
		resNoRate, err := planning.Compare529Funding(ctx, reqNoRate)
		if err != nil {
			t.Fatal(err)
		}
		if resNoRate.HybridLiquidation.Status != "insufficient_input" {
			t.Fatalf("status = %s, want insufficient_input", resNoRate.HybridLiquidation.Status)
		}
		assertKnownUSD(t, "noRate.additionalFederalTax", resNoRate.HybridLiquidation.AdditionalFederalTax, 4500)
		assertUnknownUSD(t, "noRate.ordinaryFederalTax", resNoRate.HybridLiquidation.OrdinaryFederalTax)
		assertUnknownUSD(t, "noRate.netCash", resNoRate.HybridLiquidation.NetCash)
		assertUnknownUSD(t, "noRate.totalAfterTaxValue", resNoRate.HybridLiquidation.TotalAfterTaxValue)

		// State recapture marks hybrid unsupported, retains federal taxes, withholds netCash & totalAfterTaxValue.
		reqState := req
		reqState.RequiredTreatments = []string{"state_tax_recapture"}
		resState, err := planning.Compare529Funding(ctx, reqState)
		if err != nil {
			t.Fatal(err)
		}
		if resState.HybridLiquidation.Status != "unsupported" {
			t.Fatalf("status = %s, want unsupported", resState.HybridLiquidation.Status)
		}
		assertKnownUSD(t, "state.ordinaryFederalTax", resState.HybridLiquidation.OrdinaryFederalTax, 9900)
		assertUnknownUSD(t, "state.netCash", resState.HybridLiquidation.NetCash)
		assertUnknownUSD(t, "state.totalAfterTaxValue", resState.HybridLiquidation.TotalAfterTaxValue)

		// Beneficiary change makes rollover and hybrid unsupported with unknown amounts.
		reqBen := loadCase2Request(t)
		reqBen.HybridLiquidation = true
		reqBen.Rollover.SameBeneficiarySinceOpening = edu529BoolPtr(false)
		resBen, err := planning.Compare529Funding(ctx, reqBen)
		if err != nil {
			t.Fatal(err)
		}
		if resBen.HybridLiquidation.Status != "unsupported" {
			t.Fatalf("status = %s, want unsupported", resBen.HybridLiquidation.Status)
		}
		assertUnknownUSD(t, "ben.gross", resBen.HybridLiquidation.Gross)
		assertUnknownUSD(t, "ben.totalAfterTaxValue", resBen.HybridLiquidation.TotalAfterTaxValue)

		// Out-of-edition 2027 decision year marks hybrid unsupported.
		req2027 := loadCase2Request(t)
		req2027.AsOf = "2026-07-01"
		req2027.HybridLiquidation = true
		res2027, err := planning.Compare529Funding(ctx, req2027)
		if err != nil {
			t.Fatal(err)
		}
		if res2027.HybridLiquidation == nil || res2027.HybridLiquidation.Status != "unsupported" {
			t.Fatalf("2027 hybrid = %+v", res2027.HybridLiquidation)
		}
		assertUnknownUSD(t, "2027.totalAfterTaxValue", res2027.HybridLiquidation.TotalAfterTaxValue)
	})
}

func TestCompare529FundingScholarshipPenaltyWaiver(t *testing.T) {
	ctx := context.Background()

	t.Run("zero-partial-full-excess-waiver-boundaries", func(t *testing.T) {
		for _, tc := range []struct {
			name           string
			waiverCents    int64
			wantApplied    int64
			wantWaivedEarn int64
			wantOrdTax     int64
			wantAddTax     int64
			wantNetCash    int64
		}{
			{"zero-waiver", 0, 0, 0, 42900, 19500, 717600},
			{"partial-50pct-waiver", 390000, 390000, 97500, 42900, 9750, 727350},
			{"exact-full-waiver", 780000, 780000, 195000, 42900, 0, 737100},
			{"excess-full-waiver-clamped", 1500000, 780000, 195000, 42900, 0, 737100},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := loadCase2Request(t)
				req.LiquidationPenaltyWaiverAmount = edu529USDPtr(tc.waiverCents)
				res, err := planning.Compare529Funding(ctx, req)
				if err != nil {
					t.Fatal(err)
				}
				if res.Status != "complete" || res.Liquidation.Status != "complete" {
					t.Fatalf("status = %s/%s issues=%+v", res.Status, res.Liquidation.Status, res.Issues)
				}
				if res.Liquidation.PenaltyWaiverApplied == nil || res.Liquidation.PenaltyWaiverApplied.Cents() != tc.wantApplied {
					t.Fatalf("penaltyWaiverApplied = %+v, want %d", res.Liquidation.PenaltyWaiverApplied, tc.wantApplied)
				}
				if res.Liquidation.PenaltyWaivedEarnings == nil {
					t.Fatal("expected non-nil penaltyWaivedEarnings")
				}
				assertKnownUSD(t, "penaltyWaivedEarnings", *res.Liquidation.PenaltyWaivedEarnings, tc.wantWaivedEarn)
				assertKnownUSD(t, "ordinaryFederalTax", res.Liquidation.OrdinaryFederalTax, tc.wantOrdTax)
				assertKnownUSD(t, "additionalFederalTax", res.Liquidation.AdditionalFederalTax, tc.wantAddTax)
				assertKnownUSD(t, "netCash", res.Liquidation.NetCash, tc.wantNetCash)
			})
		}
	})

	t.Run("non-round-proportional-waiver-rounding", func(t *testing.T) {
		// $3.00 gross, $2.00 basis ($1.00 earnings), $1.00 waiver -> waived = round(100*100/300) = 33c, penalty-subject = 67c, 10% penalty = 7c.
		req := planning.Education529ComparisonRequest{
			AsOf:                           "2026-07-01",
			OpeningBalance:                 edu529USDPtr(300),
			OpeningBasis:                   edu529USDPtr(200),
			Years:                          []planning.Education529YearInput{},
			OrdinaryFederalRateBps:         edu529IntPtr(0),
			LiquidationPenaltyWaiverAmount: edu529USDPtr(100),
			Rollover:                       &planning.Education529RolloverInput{SeasonedBalance: edu529USDPtr(0)},
		}
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		assertKnownUSD(t, "penaltyWaivedEarnings", *res.Liquidation.PenaltyWaivedEarnings, 33)
		assertKnownUSD(t, "additionalFederalTax", res.Liquidation.AdditionalFederalTax, 7)
		assertKnownUSD(t, "ordinaryFederalTax", res.Liquidation.OrdinaryFederalTax, 0)
		assertKnownUSD(t, "netCash", res.Liquidation.NetCash, 293)
	})

	t.Run("missing-rate-preserves-waived-penalty-and-negative-waiver-rejected", func(t *testing.T) {
		req := loadCase2Request(t)
		req.OrdinaryFederalRateBps = nil
		req.LiquidationPenaltyWaiverAmount = edu529USDPtr(390000)
		res, err := planning.Compare529Funding(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		assertKnownUSD(t, "penaltyWaivedEarnings", *res.Liquidation.PenaltyWaivedEarnings, 97500)
		assertKnownUSD(t, "additionalFederalTax", res.Liquidation.AdditionalFederalTax, 9750)
		assertUnknownUSD(t, "ordinaryFederalTax", res.Liquidation.OrdinaryFederalTax)
		assertUnknownUSD(t, "netCash", res.Liquidation.NetCash)

		reqNeg := loadCase2Request(t)
		reqNeg.LiquidationPenaltyWaiverAmount = edu529USDPtr(-1)
		_, err = planning.Compare529Funding(ctx, reqNeg)
		if !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput, got %v", err)
		}
		ptr, ok := planning.InputPointer(err)
		if !ok || ptr != "/liquidationPenaltyWaiverAmount" {
			t.Fatalf("pointer = %q (%v), want /liquidationPenaltyWaiverAmount", ptr, ok)
		}
	})

	t.Run("saved-household-529-parity-with-multiyear-hybrid-and-waiver", func(t *testing.T) {
		h := openEdu529TestHousehold(t, "memory")
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:                "edu-hybrid",
				Name:              "College 529",
				Owners:            []string{"Finch"},
				Institution:       "Birch State 529",
				Kind:              "529",
				OpenedOn:          "2011-07-01",
				Balance:           planning.KnownBalance(planning.USDFromCents(5000000)),
				AsOf:              "2026-07-01",
				ContributionBasis: edu529USDPtr(3000000),
			},
		}); err != nil {
			t.Fatal(err)
		}
		inlineReq := makeMultiYear529Request(5000000, 3000000, 5000000, 5)
		inlineReq.HybridLiquidation = true
		inlineReq.LiquidationPenaltyWaiverAmount = edu529USDPtr(500000)
		inlineRes, err := planning.Compare529Funding(ctx, inlineReq)
		if err != nil {
			t.Fatal(err)
		}
		savedReq := inlineReq
		savedReq.AccountID = "edu-hybrid"
		savedReq.AsOf = ""
		savedReq.OpeningBalance = nil
		savedReq.OpeningBasis = nil
		rollCopy := *inlineReq.Rollover
		rollCopy.AccountOpenedOn = ""
		savedReq.Rollover = &rollCopy
		savedRes, err := h.Compare529Funding(ctx, savedReq)
		if err != nil {
			t.Fatal(err)
		}
		if savedRes.Account == nil || savedRes.Account.AccountID != "edu-hybrid" || savedRes.Account.OpenedOnSource != "account" {
			t.Fatalf("unexpected account provenance: %+v", savedRes.Account)
		}
		savedRes.Account = nil
		if !reflect.DeepEqual(savedRes, inlineRes) {
			t.Fatalf("saved vs inline parity mismatch:\nsaved:  %+v\ninline: %+v", savedRes, inlineRes)
		}
	})
}

func TestCompare529FundingK12AndStudentLoanCaps(t *testing.T) {
	ctx := context.Background()

	t.Run("k12-2025-10k-and-2026-20k-statutory-cap-boundaries", func(t *testing.T) {
		// Spanning 2025 ($10,000 TCJA cap) and 2026 ($20,000 OBBBA Pub. L. 119-21 cap)
		// with 0% return and 0% tuition inflation; decision year 2026.
		// Opening $50,000 ($40,000 basis, 80% basis / 20% earnings):
		// - Year 1 (2025-07-01): K-12 $12,000 -> $10,000 qualified, $2,000 excess.
		//   Closing balance $40,000; pro-rata earnings paid = 10000*10000/50000 = $2,000;
		//   basis reduced by $8,000 -> closing basis $32,000.
		// - Year 2 (2026-07-01): K-12 $22,000 -> $20,000 qualified, $2,000 excess.
		//   Closing balance $20,000; pro-rata earnings paid = 20000*8000/40000 = $4,000;
		//   basis reduced by $16,000 -> closing basis $16,000.
		res, err := planning.Compare529Funding(ctx, planning.Education529ComparisonRequest{
			AsOf:                "2024-07-01",
			OpeningBalance:      edu529USDPtr(5000000),
			OpeningBasis:        edu529USDPtr(4000000),
			AnnualReturnBps:     edu529IntPtr(0),
			TuitionInflationBps: edu529IntPtr(0),
			Years: []planning.Education529YearInput{
				{
					Contribution:                 planning.USDFromCents(0),
					QualifiedExpenseAtAsOfPrices: planning.USDFromCents(0),
					K12ExpenseAtAsOfPrices:       edu529USDPtr(1200000),
				},
				{
					Contribution:                 planning.USDFromCents(0),
					QualifiedExpenseAtAsOfPrices: planning.USDFromCents(0),
					K12ExpenseAtAsOfPrices:       edu529USDPtr(2200000),
				},
			},
			OrdinaryFederalRateBps: edu529IntPtr(2200),
			Rollover:               &planning.Education529RolloverInput{SeasonedBalance: edu529USDPtr(0)},
		})
		if err != nil {
			t.Fatalf("Compare529Funding failed: %v", err)
		}
		if res.Status != "complete" || len(res.Rows) != 2 {
			t.Fatalf("unexpected status/rows: status=%q len=%d issues=%+v", res.Status, len(res.Rows), res.Issues)
		}
		// Row 0 (2025): $10,000 cap
		r0 := res.Rows[0]
		if r0.Date != "2025-07-01" || r0.K12AnnualCap == nil || r0.K12AnnualCap.Cents() != 1000000 ||
			r0.K12Expense.Cents() != 1200000 || r0.K12Qualified.Cents() != 1000000 || r0.K12Excess.Cents() != 200000 ||
			r0.Funded.Cents() != 1000000 || r0.Shortfall.Cents() != 200000 || r0.ClosingBalance.Cents() != 4000000 {
			t.Fatalf("row 0 mismatch: %+v", r0)
		}
		assertKnownUSD(t, "row 0 closingBasis", r0.ClosingBasis, 3200000)

		// Row 1 (2026): $20,000 cap
		r1 := res.Rows[1]
		if r1.Date != "2026-07-01" || r1.K12AnnualCap == nil || r1.K12AnnualCap.Cents() != 2000000 ||
			r1.K12Expense.Cents() != 2200000 || r1.K12Qualified.Cents() != 2000000 || r1.K12Excess.Cents() != 200000 ||
			r1.Funded.Cents() != 2000000 || r1.Shortfall.Cents() != 200000 || r1.ClosingBalance.Cents() != 2000000 {
			t.Fatalf("row 1 mismatch: %+v", r1)
		}
		assertKnownUSD(t, "row 1 closingBasis", r1.ClosingBasis, 1600000)

		if res.CapSummary == nil {
			t.Fatal("expected non-nil CapSummary")
		}
		if res.CapSummary.TotalK12Expense.Cents() != 3400000 ||
			res.CapSummary.TotalK12Qualified.Cents() != 3000000 ||
			res.CapSummary.TotalK12Excess.Cents() != 400000 ||
			res.CapSummary.TotalNonQualifiedExcess.Cents() != 400000 ||
			res.CapSummary.RemainingStudentLoanCap.Cents() != 1000000 {
			t.Fatalf("unexpected CapSummary: %+v", res.CapSummary)
		}
		if res.TotalExpense.Cents() != 3400000 || res.TotalFunded.Cents() != 3000000 || res.TotalShortfall.Cents() != 400000 {
			t.Fatalf("unexpected totals: expense=%s funded=%s shortfall=%s", res.TotalExpense, res.TotalFunded, res.TotalShortfall)
		}
		if res.LeftoverBalance.Cents() != 2000000 {
			t.Fatalf("leftoverBalance = %s, want 20000.00", res.LeftoverBalance)
		}
	})

	t.Run("k12-exact-one-cent-boundary-and-inflation", func(t *testing.T) {
		// 2026 K-12 expense at asOf prices = $19,047.62 with +500 bps inflation:
		// 1904762 * 10500 / 10000 = 2000000.1 -> rounds to $20,000.00 (exact cap, $0.00 excess).
		// $19,047.63 * 1.05 = 2000001.15 -> rounds to $20,000.01 ($0.01 excess).
		for _, tc := range []struct {
			baseCents   int64
			wantExpense int64
			wantQual    int64
			wantExcess  int64
		}{
			{1904762, 2000000, 2000000, 0},
			{1904763, 2000001, 2000000, 1},
		} {
			res, err := planning.Compare529Funding(ctx, planning.Education529ComparisonRequest{
				AsOf:                "2025-07-01",
				OpeningBalance:      edu529USDPtr(3000000),
				OpeningBasis:        edu529USDPtr(3000000),
				AnnualReturnBps:     edu529IntPtr(0),
				TuitionInflationBps: edu529IntPtr(500),
				Years: []planning.Education529YearInput{
					{
						Contribution:                 planning.USDFromCents(0),
						QualifiedExpenseAtAsOfPrices: planning.USDFromCents(0),
						K12ExpenseAtAsOfPrices:       edu529USDPtr(tc.baseCents),
					},
				},
				OrdinaryFederalRateBps: edu529IntPtr(2200),
				Rollover:               &planning.Education529RolloverInput{SeasonedBalance: edu529USDPtr(0)},
			})
			if err != nil {
				t.Fatalf("base=%d failed: %v", tc.baseCents, err)
			}
			row := res.Rows[0]
			if row.K12Expense.Cents() != tc.wantExpense || row.K12Qualified.Cents() != tc.wantQual || row.K12Excess.Cents() != tc.wantExcess {
				t.Fatalf("base=%d got (%d, %d, %d), want (%d, %d, %d)",
					tc.baseCents, row.K12Expense.Cents(), row.K12Qualified.Cents(), row.K12Excess.Cents(),
					tc.wantExpense, tc.wantQual, tc.wantExcess)
			}
		}
	})

	t.Run("student-loan-10k-multiyear-exhaustion-nominal-not-inflated", func(t *testing.T) {
		// Prior lifetime repayments = $2,000.00 -> $8,000.00 remaining cap.
		// Tuition inflation is +500 bps, which must NOT inflate nominal studentLoanRepayment.
		// Year 1 (2024): $5,000 -> $5,000 qualified, $0 excess, $3,000 remaining.
		// Year 2 (2025): $4,500 -> $3,000 qualified, $1,500 excess, $0 remaining.
		// Year 3 (2026): $1,000 -> $0 qualified, $1,000 excess, $0 remaining.
		res, err := planning.Compare529Funding(ctx, planning.Education529ComparisonRequest{
			AsOf:                               "2023-07-01",
			OpeningBalance:                     edu529USDPtr(2000000),
			OpeningBasis:                       edu529USDPtr(1500000),
			AnnualReturnBps:                    edu529IntPtr(0),
			TuitionInflationBps:                edu529IntPtr(500),
			PriorLifetimeStudentLoanRepayments: edu529USDPtr(200000),
			Years: []planning.Education529YearInput{
				{Contribution: planning.USDFromCents(0), QualifiedExpenseAtAsOfPrices: planning.USDFromCents(0), StudentLoanRepayment: edu529USDPtr(500000)},
				{Contribution: planning.USDFromCents(0), QualifiedExpenseAtAsOfPrices: planning.USDFromCents(0), StudentLoanRepayment: edu529USDPtr(450000)},
				{Contribution: planning.USDFromCents(0), QualifiedExpenseAtAsOfPrices: planning.USDFromCents(0), StudentLoanRepayment: edu529USDPtr(100000)},
			},
			OrdinaryFederalRateBps: edu529IntPtr(2200),
			Rollover:               &planning.Education529RolloverInput{SeasonedBalance: edu529USDPtr(0)},
		})
		if err != nil {
			t.Fatalf("Compare529Funding failed: %v", err)
		}
		if res.Status != "complete" || len(res.Rows) != 3 {
			t.Fatalf("unexpected status=%q len=%d issues=%+v", res.Status, len(res.Rows), res.Issues)
		}
		want := [][4]int64{
			{500000, 500000, 0, 300000},
			{450000, 300000, 150000, 0},
			{100000, 0, 100000, 0},
		}
		for i, w := range want {
			r := res.Rows[i]
			if r.StudentLoanExpense.Cents() != w[0] || r.StudentLoanQualified.Cents() != w[1] ||
				r.StudentLoanExcess.Cents() != w[2] || r.RemainingStudentLoanCap.Cents() != w[3] {
				t.Fatalf("row %d student loan = (%d,%d,%d,%d), want %v",
					i, r.StudentLoanExpense.Cents(), r.StudentLoanQualified.Cents(), r.StudentLoanExcess.Cents(), r.RemainingStudentLoanCap.Cents(), w)
			}
		}
		if res.CapSummary == nil ||
			res.CapSummary.PriorStudentLoanRepayments.Cents() != 200000 ||
			res.CapSummary.TotalStudentLoanExpense.Cents() != 1050000 ||
			res.CapSummary.TotalStudentLoanQualified.Cents() != 800000 ||
			res.CapSummary.TotalStudentLoanExcess.Cents() != 250000 ||
			res.CapSummary.TotalNonQualifiedExcess.Cents() != 250000 ||
			res.CapSummary.RemainingStudentLoanCap.Cents() != 0 {
			t.Fatalf("unexpected CapSummary: %+v", res.CapSummary)
		}
		if res.LeftoverBalance.Cents() != 1200000 {
			t.Fatalf("leftoverBalance = %s, want 12000.00", res.LeftoverBalance)
		}
	})

	t.Run("insufficient-balance-does-not-consume-unfunded-student-loan-cap", func(t *testing.T) {
		// Opening $3,000, Year 1 requests $6,000 loan repayment -> only $3,000 actually funded from 529.
		// Remaining lifetime cap must be $7,000 (not $4,000), and Year 2 contribution of $7,000 funds $7,000 loan repayment cleanly!
		res, err := planning.Compare529Funding(ctx, planning.Education529ComparisonRequest{
			AsOf:                "2024-07-01",
			OpeningBalance:      edu529USDPtr(300000),
			OpeningBasis:        edu529USDPtr(300000),
			AnnualReturnBps:     edu529IntPtr(0),
			TuitionInflationBps: edu529IntPtr(0),
			Years: []planning.Education529YearInput{
				{Contribution: planning.USDFromCents(0), QualifiedExpenseAtAsOfPrices: planning.USDFromCents(0), StudentLoanRepayment: edu529USDPtr(600000)},
				{Contribution: planning.USDFromCents(700000), QualifiedExpenseAtAsOfPrices: planning.USDFromCents(0), StudentLoanRepayment: edu529USDPtr(700000)},
			},
			OrdinaryFederalRateBps: edu529IntPtr(2200),
			Rollover:               &planning.Education529RolloverInput{SeasonedBalance: edu529USDPtr(0)},
		})
		if err != nil {
			t.Fatalf("Compare529Funding failed: %v", err)
		}
		if res.Rows[0].StudentLoanQualified.Cents() != 300000 || res.Rows[0].RemainingStudentLoanCap.Cents() != 700000 || res.Rows[0].Shortfall.Cents() != 300000 {
			t.Fatalf("row 0 unexpected: %+v", res.Rows[0])
		}
		if res.Rows[1].StudentLoanQualified.Cents() != 700000 || res.Rows[1].RemainingStudentLoanCap.Cents() != 0 || res.Rows[1].Shortfall.Cents() != 0 {
			t.Fatalf("row 1 unexpected: %+v", res.Rows[1])
		}
	})

	t.Run("cap-input-validation-errors", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			req         planning.Education529ComparisonRequest
			wantPointer string
		}{
			{
				name: "negative-prior-student-loan",
				req: planning.Education529ComparisonRequest{
					AsOf:                               "2026-07-01",
					OpeningBalance:                     edu529USDPtr(100000),
					PriorLifetimeStudentLoanRepayments: edu529USDPtr(-1),
					Years:                              []planning.Education529YearInput{},
				},
				wantPointer: "/priorLifetimeStudentLoanRepayments",
			},
			{
				name: "prior-student-loan-over-10k",
				req: planning.Education529ComparisonRequest{
					AsOf:                               "2026-07-01",
					OpeningBalance:                     edu529USDPtr(100000),
					PriorLifetimeStudentLoanRepayments: edu529USDPtr(1000001),
					Years:                              []planning.Education529YearInput{},
				},
				wantPointer: "/priorLifetimeStudentLoanRepayments",
			},
			{
				name: "negative-k12",
				req: planning.Education529ComparisonRequest{
					AsOf:                "2025-07-01",
					OpeningBalance:      edu529USDPtr(100000),
					AnnualReturnBps:     edu529IntPtr(0),
					TuitionInflationBps: edu529IntPtr(0),
					Years: []planning.Education529YearInput{
						{K12ExpenseAtAsOfPrices: edu529USDPtr(-100)},
					},
				},
				wantPointer: "/years/0/k12ExpenseAtAsOfPrices",
			},
			{
				name: "negative-student-loan",
				req: planning.Education529ComparisonRequest{
					AsOf:                "2025-07-01",
					OpeningBalance:      edu529USDPtr(100000),
					AnnualReturnBps:     edu529IntPtr(0),
					TuitionInflationBps: edu529IntPtr(0),
					Years: []planning.Education529YearInput{
						{StudentLoanRepayment: edu529USDPtr(-100)},
					},
				},
				wantPointer: "/years/0/studentLoanRepayment",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := planning.Compare529Funding(ctx, tc.req)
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
