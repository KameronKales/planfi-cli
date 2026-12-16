package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/projection"
	"github.com/KameronKales/planfi-cli/planning"
)

func usdPtr(t *testing.T, s string) *planning.USD {
	t.Helper()
	v := usd(t, s)
	return &v
}

func zeroPMI() *planning.MortgagePMIQuote {
	return &planning.MortgagePMIQuote{Monthly: planning.USD{}, Months: 0}
}

func baseInlineRefinanceRequest(t *testing.T) planning.MortgageRefinanceRequest {
	t.Helper()
	return planning.MortgageRefinanceRequest{
		AsOf:                   "2026-01-31",
		CurrentBalance:         usdPtr(t, "300000.00"),
		CurrentAnnualRate:      new(0.07),
		CurrentRemainingMonths: new(264),
		NewAnnualRate:          0.0575,
		NewTermMonths:          360,
		ClosingCostMode:        "upfront_cash",
		ClosingCosts:           usd(t, "5000.00"),
		DiscountPoints:         usdPtr(t, "1000.00"),
		CurrentPMI:             zeroPMI(),
		NewPMI:                 zeroPMI(),
		HorizonMonths:          60,
	}
}

func assertIntPtr(t *testing.T, name string, got *int, want *int) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Fatalf("%s: expected nil, got %d", name, *got)
		}
		return
	}
	if got == nil {
		t.Fatalf("%s: expected %d, got nil", name, *want)
	}
	if *got != *want {
		t.Fatalf("%s: expected %d, got %d", name, *want, *got)
	}
}

func intPtr(v int) *int { return &v }

func TestMortgageRefinanceAC1FourQuotesAndCrossings(t *testing.T) {
	ctx := t.Context()

	type quoteCase struct {
		name              string
		mutate            func(*planning.MortgageRefinanceRequest)
		wantKeepPI        string
		wantKeepInterest  string
		wantKeepOutlay    string
		wantRefiPI        string
		wantCFBreakEven   *int
		wantNWBreakEven   *int
		wantNWReversal    *int
		wantHorizonNW     string
		wantOldPayoffNW   string
		wantFullPayoffNW  string
		wantFullPayoffMon int
	}

	cases := []quoteCase{
		{
			name:              "5.75% 360m upfront",
			mutate:            func(q *planning.MortgageRefinanceRequest) {},
			wantKeepPI:        "2230.27",
			wantKeepInterest:  "288792.81",
			wantKeepOutlay:    "588792.81",
			wantRefiPI:        "1750.72",
			wantCFBreakEven:   intPtr(13),
			wantNWBreakEven:   intPtr(21),
			wantNWReversal:    intPtr(239),
			wantHorizonNW:     "10102.58",
			wantOldPayoffNW:   "-13859.98",
			wantFullPayoffNW:  "-47465.15",
			wantFullPayoffMon: 360,
		},
		{
			name: "5.75% 360m rolled in",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.ClosingCostMode = "rolled_in"
			},
			wantKeepPI:        "2230.27",
			wantKeepInterest:  "288792.81",
			wantKeepOutlay:    "588792.81",
			wantRefiPI:        "1785.73",
			wantCFBreakEven:   intPtr(1),
			wantNWBreakEven:   intPtr(23),
			wantNWReversal:    intPtr(227),
			wantHorizonNW:     "8435.92",
			wantOldPayoffNW:   "-19794.27",
			wantFullPayoffNW:  "-54073.07",
			wantFullPayoffMon: 360,
		},
		{
			name: "5.25% 180m upfront",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.NewAnnualRate = 0.0525
				q.NewTermMonths = 180
			},
			wantKeepPI:        "2230.27",
			wantKeepInterest:  "288792.81",
			wantKeepOutlay:    "588792.81",
			wantRefiPI:        "2411.63",
			wantCFBreakEven:   intPtr(198),
			wantNWBreakEven:   intPtr(14),
			wantNWReversal:    nil,
			wantHorizonNW:     "23960.77",
			wantOldPayoffNW:   "148698.53",
			wantFullPayoffNW:  "148698.53",
			wantFullPayoffMon: 264,
		},
		{
			name: "5.75% 360m upfront drop PMI",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.CurrentPMI = &planning.MortgagePMIQuote{Monthly: usd(t, "180.00"), Months: 36}
				q.NewPMI = zeroPMI()
			},
			wantKeepPI:        "2230.27",
			wantKeepInterest:  "288792.81",
			wantKeepOutlay:    "595272.81",
			wantRefiPI:        "1750.72",
			wantCFBreakEven:   intPtr(10),
			wantNWBreakEven:   intPtr(13),
			wantNWReversal:    intPtr(252),
			wantHorizonNW:     "16582.58",
			wantOldPayoffNW:   "-7379.98",
			wantFullPayoffNW:  "-40985.15",
			wantFullPayoffMon: 360,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := baseInlineRefinanceRequest(t)
			tc.mutate(&req)
			res, err := planning.CompareMortgageRefinance(ctx, req)
			if err != nil {
				t.Fatalf("CompareMortgageRefinance: %v", err)
			}
			if res.Status != "complete" {
				t.Fatalf("status: got %q, want complete", res.Status)
			}
			if _, known := res.RecordedPrincipal.Value(); known {
				t.Fatalf("inline request should report unknown recordedPrincipal")
			}
			if res.Keep == nil || res.Refinance == nil || res.AtHorizon == nil || res.AtOldPayoff == nil || res.AtFullPayoff == nil {
				t.Fatalf("complete result missing required sections: %+v", res)
			}
			if res.Keep.MonthlyPI.String() != tc.wantKeepPI {
				t.Fatalf("keep.monthlyPI: got %s, want %s", res.Keep.MonthlyPI, tc.wantKeepPI)
			}
			if res.Keep.TotalInterest.String() != tc.wantKeepInterest {
				t.Fatalf("keep.totalInterest: got %s, want %s", res.Keep.TotalInterest, tc.wantKeepInterest)
			}
			if res.Keep.TotalCashOutlay.String() != tc.wantKeepOutlay {
				t.Fatalf("keep.totalCashOutlay: got %s, want %s", res.Keep.TotalCashOutlay, tc.wantKeepOutlay)
			}
			if res.Refinance.MonthlyPI.String() != tc.wantRefiPI {
				t.Fatalf("refinance.monthlyPI: got %s, want %s", res.Refinance.MonthlyPI, tc.wantRefiPI)
			}
			assertIntPtr(t, "cashFlowBreakEvenMonth", res.CashFlowBreakEvenMonth, tc.wantCFBreakEven)
			assertIntPtr(t, "netWorthBreakEvenMonth", res.NetWorthBreakEvenMonth, tc.wantNWBreakEven)
			assertIntPtr(t, "netWorthReversalMonth", res.NetWorthReversalMonth, tc.wantNWReversal)
			if res.AtHorizon.NetWorthSavings.String() != tc.wantHorizonNW {
				t.Fatalf("atHorizon.netWorthSavings: got %s, want %s", res.AtHorizon.NetWorthSavings, tc.wantHorizonNW)
			}
			if res.AtOldPayoff.Month != 264 || res.AtOldPayoff.NetWorthSavings.String() != tc.wantOldPayoffNW {
				t.Fatalf("atOldPayoff: got m=%d nw=%s, want m=264 nw=%s", res.AtOldPayoff.Month, res.AtOldPayoff.NetWorthSavings, tc.wantOldPayoffNW)
			}
			if res.AtFullPayoff.Month != tc.wantFullPayoffMon || res.AtFullPayoff.NetWorthSavings.String() != tc.wantFullPayoffNW {
				t.Fatalf("atFullPayoff: got m=%d nw=%s, want m=%d nw=%s", res.AtFullPayoff.Month, res.AtFullPayoff.NetWorthSavings, tc.wantFullPayoffMon, tc.wantFullPayoffNW)
			}
		})
	}

	// Detailed checks on Quote 1 at month 60 and crossing at months 20/21.
	req60 := baseInlineRefinanceRequest(t)
	res60, err := planning.CompareMortgageRefinance(ctx, req60)
	if err != nil {
		t.Fatal(err)
	}
	if res60.AtHorizon.KeepCashOutlay.String() != "133816.20" || res60.AtHorizon.RefinanceCashOutlay.String() != "111043.20" {
		t.Fatalf("month 60 outlays: got %s / %s", res60.AtHorizon.KeepCashOutlay, res60.AtHorizon.RefinanceCashOutlay)
	}
	if res60.AtHorizon.KeepRemainingPrincipal.String() != "265616.07" || res60.AtHorizon.RefinanceRemainingPrincipal.String() != "278286.49" {
		t.Fatalf("month 60 balances: got %s / %s", res60.AtHorizon.KeepRemainingPrincipal, res60.AtHorizon.RefinanceRemainingPrincipal)
	}
	if res60.AtHorizon.CashFlowSavings.String() != "22773.00" || res60.AtHorizon.NetWorthSavings.String() != "10102.58" {
		t.Fatalf("month 60 savings: got cf=%s nw=%s", res60.AtHorizon.CashFlowSavings, res60.AtHorizon.NetWorthSavings)
	}

	req20 := baseInlineRefinanceRequest(t)
	req20.HorizonMonths = 20
	res20, err := planning.CompareMortgageRefinance(ctx, req20)
	if err != nil {
		t.Fatal(err)
	}
	if res20.AtHorizon.NetWorthSavings.String() != "-7.86" {
		t.Fatalf("month 20 nw savings: got %s, want -7.86", res20.AtHorizon.NetWorthSavings)
	}
	assertIntPtr(t, "month20 horizon preserves cashFlowBreakEvenMonth", res20.CashFlowBreakEvenMonth, intPtr(13))
	assertIntPtr(t, "month20 horizon preserves netWorthBreakEvenMonth", res20.NetWorthBreakEvenMonth, intPtr(21))
	assertIntPtr(t, "month20 horizon preserves netWorthReversalMonth", res20.NetWorthReversalMonth, intPtr(239))

	req21 := baseInlineRefinanceRequest(t)
	req21.HorizonMonths = 21
	res21, err := planning.CompareMortgageRefinance(ctx, req21)
	if err != nil {
		t.Fatal(err)
	}
	if res21.AtHorizon.NetWorthSavings.String() != "276.81" {
		t.Fatalf("month 21 nw savings: got %s, want 276.81", res21.AtHorizon.NetWorthSavings)
	}

	// Rolled-in month 0 snapshot: $0.00 cash saving and -$6,000.00 net-worth saving.
	reqRoll0 := baseInlineRefinanceRequest(t)
	reqRoll0.ClosingCostMode = "rolled_in"
	reqRoll0.HorizonMonths = 0
	resRoll0, err := planning.CompareMortgageRefinance(ctx, reqRoll0)
	if err != nil {
		t.Fatal(err)
	}
	if resRoll0.AtHorizon.Month != 0 || resRoll0.AtHorizon.CashFlowSavings.String() != "0.00" || resRoll0.AtHorizon.NetWorthSavings.String() != "-6000.00" {
		t.Fatalf("rolled-in month 0: %+v", resRoll0.AtHorizon)
	}
}

func TestMortgageRefinanceAC2CentTieAndMaturityBoundaries(t *testing.T) {
	ctx := t.Context()

	// $10.07 over 2 months at 0%: $5.04 then $5.03. Zero fees => crossings 1/1, reversal null.
	reqZero := planning.MortgageRefinanceRequest{
		AsOf:                   "2026-01-31",
		CurrentBalance:         usdPtr(t, "10.07"),
		CurrentAnnualRate:      new(0.0),
		CurrentRemainingMonths: new(2),
		NewAnnualRate:          0,
		NewTermMonths:          2,
		ClosingCostMode:        "upfront_cash",
		ClosingCosts:           usd(t, "0.00"),
		CurrentPMI:             zeroPMI(),
		NewPMI:                 zeroPMI(),
		HorizonMonths:          1,
	}
	resZero, err := planning.CompareMortgageRefinance(ctx, reqZero)
	if err != nil {
		t.Fatal(err)
	}
	if resZero.Keep.MonthlyPI.String() != "5.04" || resZero.Refinance.MonthlyPI.String() != "5.04" {
		t.Fatalf("expected $5.04 regular P&I, got keep=%s refi=%s", resZero.Keep.MonthlyPI, resZero.Refinance.MonthlyPI)
	}
	if resZero.AtHorizon.KeepCashOutlay.String() != "5.04" || resZero.AtHorizon.KeepRemainingPrincipal.String() != "5.03" {
		t.Fatalf("month 1 should charge $5.04 leaving $5.03, got outlay=%s bal=%s", resZero.AtHorizon.KeepCashOutlay, resZero.AtHorizon.KeepRemainingPrincipal)
	}
	if resZero.AtFullPayoff.KeepCashOutlay.String() != "10.07" || resZero.AtFullPayoff.NetWorthSavings.String() != "0.00" {
		t.Fatalf("month 2 final: outlay=%s nw=%s", resZero.AtFullPayoff.KeepCashOutlay, resZero.AtFullPayoff.NetWorthSavings)
	}
	assertIntPtr(t, "zero-fee cf break-even", resZero.CashFlowBreakEvenMonth, intPtr(1))
	assertIntPtr(t, "zero-fee nw break-even", resZero.NetWorthBreakEvenMonth, intPtr(1))
	assertIntPtr(t, "zero-fee nw reversal", resZero.NetWorthReversalMonth, nil)

	// Same loan with $0.01 upfront: both crossings null, final savings -$0.01.
	reqCent := reqZero
	reqCent.ClosingCosts = usd(t, "0.01")
	resCent, err := planning.CompareMortgageRefinance(ctx, reqCent)
	if err != nil {
		t.Fatal(err)
	}
	assertIntPtr(t, "one-cent cf break-even", resCent.CashFlowBreakEvenMonth, nil)
	assertIntPtr(t, "one-cent nw break-even", resCent.NetWorthBreakEvenMonth, nil)
	assertIntPtr(t, "one-cent nw reversal", resCent.NetWorthReversalMonth, nil)
	if resCent.AtFullPayoff.NetWorthSavings.String() != "-0.01" || resCent.AtFullPayoff.CashFlowSavings.String() != "-0.01" {
		t.Fatalf("one-cent final savings: cf=%s nw=%s", resCent.AtFullPayoff.CashFlowSavings, resCent.AtFullPayoff.NetWorthSavings)
	}
	// Verify JSON emits explicit null for nullable crossing fields when complete.
	rawCent, err := json.Marshal(resCent)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rawCent, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"cashFlowBreakEvenMonth", "netWorthBreakEvenMonth", "netWorthReversalMonth"} {
		v, ok := decoded[k]
		if !ok || v != nil {
			t.Fatalf("expected %s: null in complete JSON, got present=%v val=%v", k, ok, v)
		}
	}

	// Half-cent interest rounding: $1.00 at 6% for 1 month => 0.5c rounds half-up to $0.01.
	reqHalf := planning.MortgageRefinanceRequest{
		AsOf:                   "2026-01-31",
		CurrentBalance:         usdPtr(t, "1.00"),
		CurrentAnnualRate:      new(0.06),
		CurrentRemainingMonths: new(1),
		NewAnnualRate:          0,
		NewTermMonths:          1,
		ClosingCostMode:        "upfront_cash",
		ClosingCosts:           usd(t, "0.00"),
		CurrentPMI:             zeroPMI(),
		NewPMI:                 zeroPMI(),
		HorizonMonths:          1,
	}
	resHalf, err := planning.CompareMortgageRefinance(ctx, reqHalf)
	if err != nil {
		t.Fatal(err)
	}
	if resHalf.Keep.TotalInterest.String() != "0.01" || resHalf.Keep.MonthlyPI.String() != "1.01" || resHalf.Keep.TotalCashOutlay.String() != "1.01" {
		t.Fatalf("half-cent keep: %+v", resHalf.Keep)
	}

	// $100 at 0% over 4 months: $50 override pays off at month 2; $24 gives payment_schedule_mismatch.
	reqOverride := planning.MortgageRefinanceRequest{
		AsOf:                   "2026-01-31",
		CurrentBalance:         usdPtr(t, "100.00"),
		CurrentAnnualRate:      new(0.0),
		CurrentRemainingMonths: new(4),
		CurrentMonthlyPI:       usdPtr(t, "50.00"),
		NewAnnualRate:          0,
		NewTermMonths:          4,
		ClosingCostMode:        "upfront_cash",
		ClosingCosts:           usd(t, "0.00"),
		CurrentPMI:             &planning.MortgagePMIQuote{Monthly: usd(t, "10.00"), Months: 3},
		NewPMI:                 zeroPMI(),
		HorizonMonths:          4,
	}
	resOver50, err := planning.CompareMortgageRefinance(ctx, reqOverride)
	if err != nil {
		t.Fatal(err)
	}
	if resOver50.Status != "complete" || resOver50.Keep.PayoffMonth != 2 || resOver50.AtOldPayoff.Month != 2 {
		t.Fatalf("$50 override should pay off at month 2: %+v", resOver50)
	}
	// Quoted PMI for 3 months stops at earlier payoff (month 2 inclusive) => $20.00, not $30.00.
	if resOver50.Keep.TotalPMI.String() != "20.00" {
		t.Fatalf("expected PMI to stop at early payoff month 2 ($20.00), got %s", resOver50.Keep.TotalPMI)
	}
	// Interest and outlay stay frozen after payoff (month 4 equals month 2 for keep).
	if resOver50.AtHorizon.KeepCashOutlay != resOver50.AtOldPayoff.KeepCashOutlay || resOver50.AtHorizon.KeepRemainingPrincipal.Cents() != 0 {
		t.Fatalf("keep should stay frozen after payoff: m2=%+v m4=%+v", resOver50.AtOldPayoff, resOver50.AtHorizon)
	}

	reqOver24 := reqOverride
	reqOver24.CurrentMonthlyPI = usdPtr(t, "24.00")
	resOver24, err := planning.CompareMortgageRefinance(ctx, reqOver24)
	if err != nil {
		t.Fatal(err)
	}
	if resOver24.Status != "unsupported" || !slices.Equal(resOver24.Reasons, []string{"payment_schedule_mismatch"}) {
		t.Fatalf("$24 override should return unsupported payment_schedule_mismatch, got %+v", resOver24)
	}

	// Multi-month schedule where ordinary cent payment cannot reduce first-month principal ($0.01 at 0% for 3 months => PMT=$0.00).
	reqTiny := reqZero
	reqTiny.CurrentBalance = usdPtr(t, "0.01")
	reqTiny.CurrentRemainingMonths = new(3)
	reqTiny.NewTermMonths = 3
	resTiny, err := planning.CompareMortgageRefinance(ctx, reqTiny)
	if err != nil {
		t.Fatal(err)
	}
	if resTiny.Status != "unsupported" || !slices.Equal(resTiny.Reasons, []string{"payment_schedule_mismatch"}) {
		t.Fatalf("tiny balance multi-month schedule should return payment_schedule_mismatch, got %+v", resTiny)
	}

	// Quoted PMI expires after month 36 even when debt continues (Quote 4 check: 36 * $180 = $6,480.00).
	reqPMI36 := baseInlineRefinanceRequest(t)
	reqPMI36.CurrentPMI = &planning.MortgagePMIQuote{Monthly: usd(t, "180.00"), Months: 36}
	reqPMI36.HorizonMonths = 37
	resPMI36, err := planning.CompareMortgageRefinance(ctx, reqPMI36)
	if err != nil {
		t.Fatal(err)
	}
	if resPMI36.Keep.TotalPMI.String() != "6480.00" {
		t.Fatalf("expected 36 months of PMI ($6480.00), got %s", resPMI36.Keep.TotalPMI)
	}
	// At month 37 keep outlay should be 37*2230.27 + 36*180.00 = 82519.99 + 6480.00 = 88999.99.
	if resPMI36.AtHorizon.KeepCashOutlay.String() != "88999.99" {
		t.Fatalf("month 37 keep outlay should reflect expired PMI ($88999.99), got %s", resPMI36.AtHorizon.KeepCashOutlay)
	}
}

func TestMortgageRefinanceAC3SavedReadAndStandaloneParity(t *testing.T) {
	ctx := t.Context()

	runStore := func(t *testing.T, h *planning.Household) {
		t.Helper()
		// Start at $300,100.07 with $777.77 escrow on 2026-01-01.
		loan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID:            "birch",
			Date:          "2026-01-01",
			Principal:     usd(t, "300100.07"),
			OpeningEscrow: usdPtr(t, "777.77"),
		})
		if err != nil {
			t.Fatal(err)
		}
		// Record two manual checking debits: Jan 31 ($125.50) and Feb 1 ($125.50).
		pJan, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
			Destination: "checking",
			ID:          "pay-jan",
			Date:        "2026-01-31",
			Payee:       "Mortgage Servicer",
			Amount:      usd(t, "-125.50"),
		})
		if err != nil {
			t.Fatal(err)
		}
		pFeb, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
			Destination: "checking",
			ID:          "pay-feb",
			Date:        "2026-02-01",
			Payee:       "Mortgage Servicer",
			Amount:      usd(t, "-125.50"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
			LoanID:      "birch",
			Destination: "checking",
			FITID:       pJan.FITID,
			Revision:    pJan.Revision,
			Principal:   usd(t, "100.00"),
			Interest:    usd(t, "20.00"),
			Escrow:      usdPtr(t, "5.50"),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
			LoanID:      "birch",
			Destination: "checking",
			FITID:       pFeb.FITID,
			Revision:    pFeb.Revision,
			Principal:   usd(t, "100.00"),
			Interest:    usd(t, "20.00"),
			Escrow:      usdPtr(t, "5.50"),
		}); err != nil {
			t.Fatal(err)
		}

		reg, err := h.LoanRegister(ctx, planning.LoanRegisterRequest{LoanID: "birch", Date: "2026-01-31"})
		if err != nil {
			t.Fatal(err)
		}
		if reg.RemainingDebt.String() != "300000.07" {
			t.Fatalf("loan-register remainingDebt: got %s, want 300000.07", reg.RemainingDebt)
		}

		stateBefore, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}

		savedReq := baseInlineRefinanceRequest(t)
		savedReq.CurrentBalance = nil
		savedReq.LoanID = "birch"

		savedRes, err := h.CompareMortgageRefinance(ctx, savedReq)
		if err != nil {
			t.Fatal(err)
		}
		val, known := savedRes.RecordedPrincipal.Value()
		if !known || val.String() != "300000.07" {
			t.Fatalf("recordedPrincipal: got known=%v val=%s, want 300000.07", known, val)
		}

		// Standalone inline $300,000.07 call must match every financial output.
		inlineReq := baseInlineRefinanceRequest(t)
		inlineReq.CurrentBalance = usdPtr(t, "300000.07")
		inlineRes, err := planning.CompareMortgageRefinance(ctx, inlineReq)
		if err != nil {
			t.Fatal(err)
		}
		if *savedRes.Keep != *inlineRes.Keep || *savedRes.Refinance != *inlineRes.Refinance ||
			*savedRes.AtHorizon != *inlineRes.AtHorizon || *savedRes.AtOldPayoff != *inlineRes.AtOldPayoff || *savedRes.AtFullPayoff != *inlineRes.AtFullPayoff {
			t.Fatalf("saved vs inline financial mismatch:\nsaved=%+v\ninline=%+v", savedRes, inlineRes)
		}
		assertIntPtr(t, "parity cf", savedRes.CashFlowBreakEvenMonth, inlineRes.CashFlowBreakEvenMonth)
		assertIntPtr(t, "parity nw", savedRes.NetWorthBreakEvenMonth, inlineRes.NetWorthBreakEvenMonth)
		assertIntPtr(t, "parity rev", savedRes.NetWorthReversalMonth, inlineRes.NetWorthReversalMonth)

		// Repeat read: identical result and unchanged revisions.
		savedRes2, err := h.CompareMortgageRefinance(ctx, savedReq)
		if err != nil {
			t.Fatal(err)
		}
		b1, _ := json.Marshal(savedRes)
		b2, _ := json.Marshal(savedRes2)
		if string(b1) != string(b2) {
			t.Fatalf("repeated read drifted:\n%s\nvs\n%s", b1, b2)
		}
		stateAfter, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		sb1, _ := json.Marshal(stateBefore)
		sb2, _ := json.Marshal(stateAfter)
		if string(sb1) != string(sb2) {
			t.Fatalf("read changed household revisions")
		}

		// Active replacement and deletion via OFX bank correction on a separate loan.
		if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID:        "cedar",
			Date:      "2026-01-01",
			Principal: usd(t, "1000.00"),
		}); err != nil {
			t.Fatal(err)
		}
		ofxBase := `OFXHEADER:100
<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>011000015</BANKID><ACCTID>4411</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM><BANKTRANLIST>
<STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20260115</DTPOSTED><TRNAMT>-110.00</TRNAMT><FITID>CEDAR1</FITID><NAME>Servicer</NAME></STMTTRN>
</BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>`
		if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
			BankID:      "011000015",
			AccountID:   "4411",
			Destination: "ofx-checking",
			Statement:   ofxBase,
		}); err != nil {
			t.Fatalf("import ofx: %v", err)
		}
		sp, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
		if err != nil {
			t.Fatal(err)
		}
		var cedarRev planning.Revision
		for _, post := range sp.Postings {
			if post.FITID == "CEDAR1" {
				cedarRev = post.Revision
			}
		}
		if cedarRev == "" {
			t.Fatal("missing CEDAR1 posting revision")
		}
		if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
			LoanID:      "cedar",
			Destination: "ofx-checking",
			FITID:       "CEDAR1",
			Revision:    cedarRev,
			Principal:   usd(t, "100.00"),
			Interest:    usd(t, "10.00"),
		}); err != nil {
			t.Fatal(err)
		}
		cedarReq := savedReq
		cedarReq.LoanID = "cedar"
		cedarReq.CurrentRemainingMonths = new(12)
		cedarReq.NewTermMonths = 12
		cedarReq.HorizonMonths = 12
		cedarRes1, err := h.CompareMortgageRefinance(ctx, cedarReq)
		if err != nil {
			t.Fatal(err)
		}
		if v, ok := cedarRes1.RecordedPrincipal.Value(); !ok || v.String() != "900.00" {
			t.Fatalf("cedar initial recordedPrincipal: ok=%v val=%s", ok, v)
		}
		// REPLACE CEDAR1 with $160 debit ($150 principal, $10 interest) -> $850.00 remaining.
		ofxRepl := strings.Replace(strings.Replace(ofxBase, "<FITID>CEDAR1</FITID>", "<FITID>CEDAR2</FITID><CORRECTFITID>CEDAR1</CORRECTFITID><CORRECTACTION>REPLACE</CORRECTACTION>", 1), "-110.00", "-160.00", 1)
		replReq := planning.BankStatementRequest{
			BankID:          "011000015",
			AccountID:       "4411",
			Destination:     "ofx-checking",
			Statement:       ofxRepl,
			LoanCorrections: map[string]planning.LoanPaymentSplit{"CEDAR2": {LoanID: "cedar", Principal: usd(t, "150.00"), Interest: usd(t, "10.00")}},
		}
		prev, err := h.PreviewBankStatement(ctx, replReq)
		if err != nil || prev.Rows[0].Correction == nil {
			t.Fatalf("preview replace: %+v %v", prev, err)
		}
		replReq.ConfirmCorrections = map[string]string{"CEDAR2": prev.Rows[0].Correction.ConfirmationToken}
		if _, err := h.ImportBankStatement(ctx, replReq); err != nil {
			t.Fatal(err)
		}
		cedarRes2, err := h.CompareMortgageRefinance(ctx, cedarReq)
		if err != nil {
			t.Fatal(err)
		}
		if v, ok := cedarRes2.RecordedPrincipal.Value(); !ok || v.String() != "850.00" {
			t.Fatalf("cedar replaced recordedPrincipal: ok=%v val=%s", ok, v)
		}
		// DELETE CEDAR2 -> deleted posting contributes zero to principal reduction ($1000.00 remaining).
		ofxDel := strings.Replace(ofxBase, "<FITID>CEDAR1</FITID>", "<FITID>CEDAR3</FITID><CORRECTFITID>CEDAR2</CORRECTFITID><CORRECTACTION>DELETE</CORRECTACTION>", 1)
		delReq := planning.BankStatementRequest{BankID: "011000015", AccountID: "4411", Destination: "ofx-checking", Statement: ofxDel}
		prevDel, err := h.PreviewBankStatement(ctx, delReq)
		if err != nil || prevDel.Rows[0].Correction == nil {
			t.Fatalf("preview delete: %+v %v", prevDel, err)
		}
		delReq.ConfirmCorrections = map[string]string{"CEDAR3": prevDel.Rows[0].Correction.ConfirmationToken}
		if _, err := h.ImportBankStatement(ctx, delReq); err != nil {
			t.Fatal(err)
		}
		cedarRes3, err := h.CompareMortgageRefinance(ctx, cedarReq)
		if err != nil {
			t.Fatal(err)
		}
		if v, ok := cedarRes3.RecordedPrincipal.Value(); !ok || v.String() != "1000.00" {
			t.Fatalf("cedar deleted recordedPrincipal: ok=%v val=%s", ok, v)
		}

		// Pre-opening date returns invalid_input at /asOf.
		preReq := savedReq
		preReq.AsOf = "2025-12-31"
		if _, err := h.CompareMortgageRefinance(ctx, preReq); err == nil {
			t.Fatal("expected error for pre-opening asOf")
		} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/asOf" {
			t.Fatalf("expected /asOf pointer, got ok=%v ptr=%q err=%v", ok, ptr, err)
		}

		// Missing loan returns ErrNotFound.
		missReq := savedReq
		missReq.LoanID = "missing-loan"
		if _, err := h.CompareMortgageRefinance(ctx, missReq); !errors.Is(err, household.ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}

		// Paid-off loan returns no_outstanding_balance with known $0.00 recordedPrincipal.
		if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID:        "paidoff",
			Date:      "2026-01-01",
			Principal: usd(t, "100.00"),
		}); err != nil {
			t.Fatal(err)
		}
		pOff, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
			Destination: "checking",
			ID:          "pay-off",
			Date:        "2026-01-15",
			Payee:       "Lender",
			Amount:      usd(t, "-100.00"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
			LoanID:      "paidoff",
			Destination: "checking",
			FITID:       pOff.FITID,
			Revision:    pOff.Revision,
			Principal:   usd(t, "100.00"),
			Interest:    usd(t, "0.00"),
		}); err != nil {
			t.Fatal(err)
		}
		paidReq := savedReq
		paidReq.LoanID = "paidoff"
		paidRes, err := h.CompareMortgageRefinance(ctx, paidReq)
		if err != nil {
			t.Fatal(err)
		}
		if paidRes.Status != "no_outstanding_balance" {
			t.Fatalf("expected no_outstanding_balance, got %+v", paidRes)
		}
		if pv, ok := paidRes.RecordedPrincipal.Value(); !ok || pv.String() != "0.00" {
			t.Fatalf("expected known 0.00 recordedPrincipal, got ok=%v val=%s", ok, pv)
		}

		// Archived loan returns invalid_input at /loanId.
		if _, err := h.ArchiveLenderLoan(ctx, loan.ID, loan.Revision); err != nil {
			t.Fatal(err)
		}
		if _, err := h.CompareMortgageRefinance(ctx, savedReq); err == nil {
			t.Fatal("expected error for archived loan")
		} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/loanId" {
			t.Fatalf("expected /loanId pointer for archived loan, got ok=%v ptr=%q err=%v", ok, ptr, err)
		}
	}

	t.Run("memory", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		runStore(t, h)
	})

	t.Run("sqlite", func(t *testing.T) {
		requireSQLite(t)
		h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "refi.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		runStore(t, h)
	})
}

func TestMortgageRefinanceAC4StatusErrorsOverflowAndCancel(t *testing.T) {
	ctx := t.Context()

	// Omit newPMI -> insufficient_input, missing: ["/newPMI"], no savings fields.
	reqMissing := baseInlineRefinanceRequest(t)
	reqMissing.NewPMI = nil
	resMissing, err := planning.CompareMortgageRefinance(ctx, reqMissing)
	if err != nil {
		t.Fatal(err)
	}
	if resMissing.Status != "insufficient_input" || !slices.Equal(resMissing.Missing, []string{"/newPMI"}) {
		t.Fatalf("expected insufficient_input [/newPMI], got %+v", resMissing)
	}
	if resMissing.Keep != nil || resMissing.Refinance != nil || resMissing.AtHorizon != nil {
		t.Fatalf("insufficient_input must withhold savings: %+v", resMissing)
	}
	rawMissing, _ := json.Marshal(resMissing)
	for _, forbidden := range []string{"cashFlowBreakEvenMonth", "netWorthBreakEvenMonth", "netWorthReversalMonth", "keep", "refinance", "atHorizon"} {
		if strings.Contains(string(rawMissing), `"`+forbidden+`"`) {
			t.Fatalf("insufficient_input JSON must omit %s: %s", forbidden, rawMissing)
		}
	}

	// Omit both PMIs -> current then new.
	reqMissingBoth := reqMissing
	reqMissingBoth.CurrentPMI = nil
	resMissingBoth, err := planning.CompareMortgageRefinance(ctx, reqMissingBoth)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resMissingBoth.Missing, []string{"/currentPMI", "/newPMI"}) {
		t.Fatalf("expected [/currentPMI /newPMI], got %v", resMissingBoth.Missing)
	}

	// Declare specialCircumstances -> unsupported with sorted unique reasons, withholding savings.
	reqUnsup := baseInlineRefinanceRequest(t)
	reqUnsup.SpecialCircumstances = []string{"tax_deduction", "cash_out"}
	resUnsup, err := planning.CompareMortgageRefinance(ctx, reqUnsup)
	if err != nil {
		t.Fatal(err)
	}
	if resUnsup.Status != "unsupported" || !slices.Equal(resUnsup.Reasons, []string{"cash_out", "tax_deduction"}) {
		t.Fatalf("expected unsupported [cash_out tax_deduction], got %+v", resUnsup)
	}
	rawUnsup, _ := json.Marshal(resUnsup)
	for _, forbidden := range []string{"cashFlowBreakEvenMonth", "keep", "atHorizon", "missing"} {
		if strings.Contains(string(rawUnsup), `"`+forbidden+`"`) {
			t.Fatalf("unsupported JSON must omit %s: %s", forbidden, rawUnsup)
		}
	}

	// Known zero inline principal -> no_outstanding_balance (even if PMI missing or specialCircumstances set).
	reqZeroBal := baseInlineRefinanceRequest(t)
	reqZeroBal.CurrentBalance = usdPtr(t, "0.00")
	reqZeroBal.NewPMI = nil
	reqZeroBal.SpecialCircumstances = []string{"cash_out"}
	resZeroBal, err := planning.CompareMortgageRefinance(ctx, reqZeroBal)
	if err != nil {
		t.Fatal(err)
	}
	if resZeroBal.Status != "no_outstanding_balance" {
		t.Fatalf("expected no_outstanding_balance, got %+v", resZeroBal)
	}

	// Boundary validation errors.
	badInputs := []struct {
		name    string
		mutate  func(*planning.MortgageRefinanceRequest)
		pointer string
	}{
		{"missing source", func(q *planning.MortgageRefinanceRequest) { q.CurrentBalance = nil }, ""},
		{"duplicate source", func(q *planning.MortgageRefinanceRequest) { q.LoanID = "birch" }, ""},
		{"rate off-grid", func(q *planning.MortgageRefinanceRequest) { q.NewAnnualRate = 0.0575001 }, "/newAnnualRate"},
		{"negative rate", func(q *planning.MortgageRefinanceRequest) { q.CurrentAnnualRate = new(-0.01) }, "/currentAnnualRate"},
		{"missing inline rate", func(q *planning.MortgageRefinanceRequest) { q.CurrentAnnualRate = nil }, "/currentAnnualRate"},
		{"negative term", func(q *planning.MortgageRefinanceRequest) { q.NewTermMonths = -12 }, "/newTermMonths"},
		{"term > 600", func(q *planning.MortgageRefinanceRequest) { q.CurrentRemainingMonths = new(601) }, "/currentRemainingMonths"},
		{"missing inline term", func(q *planning.MortgageRefinanceRequest) { q.CurrentRemainingMonths = nil }, "/currentRemainingMonths"},
		{"horizon > 600", func(q *planning.MortgageRefinanceRequest) { q.HorizonMonths = 601 }, "/horizonMonths"},
		{"unknown mode", func(q *planning.MortgageRefinanceRequest) { q.ClosingCostMode = "financed" }, "/closingCostMode"},
		{"unknown special circumstance", func(q *planning.MortgageRefinanceRequest) { q.SpecialCircumstances = []string{"heloc"} }, "/specialCircumstances/0"},
		{"duplicate special circumstance", func(q *planning.MortgageRefinanceRequest) { q.SpecialCircumstances = []string{"cash_out", "cash_out"} }, "/specialCircumstances/1"},
		{"pmi months > term", func(q *planning.MortgageRefinanceRequest) {
			q.CurrentPMI = &planning.MortgagePMIQuote{Monthly: usd(t, "100.00"), Months: 265}
		}, "/currentPMI/months"},
		{"pmi zero amount positive months", func(q *planning.MortgageRefinanceRequest) {
			q.NewPMI = &planning.MortgagePMIQuote{Monthly: usd(t, "0.00"), Months: 12}
		}, "/newPMI"},
		{"nonpositive currentMonthlyPI", func(q *planning.MortgageRefinanceRequest) {
			q.CurrentMonthlyPI = usdPtr(t, "0.00")
		}, "/currentMonthlyPI"},
	}
	for _, tc := range badInputs {
		t.Run(tc.name, func(t *testing.T) {
			req := baseInlineRefinanceRequest(t)
			tc.mutate(&req)
			_, err := planning.CompareMortgageRefinance(ctx, req)
			if err == nil {
				t.Fatalf("expected invalid_input error")
			}
			if tc.pointer != "" {
				if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.pointer {
					t.Fatalf("expected pointer %q, got ok=%v ptr=%q err=%v", tc.pointer, ok, ptr, err)
				}
			}
		})
	}

	// Overflow without wrapping (rolled-in opening principal and huge interest accumulation).
	reqOverflow := baseInlineRefinanceRequest(t)
	huge := planning.USDFromCents(math.MaxInt64 - 10)
	reqOverflow.CurrentBalance = &huge
	reqOverflow.ClosingCostMode = "rolled_in"
	if _, err := planning.CompareMortgageRefinance(ctx, reqOverflow); err == nil {
		t.Fatal("expected overflow error for rolled-in balance exceeding MaxInt64")
	}
	reqOverflowInt := baseInlineRefinanceRequest(t)
	reqOverflowInt.CurrentBalance = &huge
	reqOverflowInt.ClosingCosts = usd(t, "0.00")
	reqOverflowInt.DiscountPoints = nil
	if _, err := planning.CompareMortgageRefinance(ctx, reqOverflowInt); err == nil {
		t.Fatal("expected overflow error for interest/outlay exceeding MaxInt64")
	}

	// JSON wire validation checks (3-decimal fee, unsupported currency, empty loanId, null scalar, unknown key).
	badJSON := []struct {
		name    string
		payload string
		pointer string
	}{
		{"3-decimal fee", `{"asOf":"2026-01-31","currentBalance":{"currency":"USD","amount":"100.00"},"currentAnnualRate":0.05,"currentRemainingMonths":12,"newAnnualRate":0.04,"newTermMonths":12,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"10.001"},"currentPMI":{"monthly":{"currency":"USD","amount":"0.00"},"months":0},"newPMI":{"monthly":{"currency":"USD","amount":"0.00"},"months":0},"horizonMonths":12}`, "/closingCosts/amount"},
		{"unsupported currency", `{"asOf":"2026-01-31","currentBalance":{"currency":"EUR","amount":"100.00"},"currentAnnualRate":0.05,"currentRemainingMonths":12,"newAnnualRate":0.04,"newTermMonths":12,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"10.00"},"currentPMI":{"monthly":{"currency":"USD","amount":"0.00"},"months":0},"newPMI":{"monthly":{"currency":"USD","amount":"0.00"},"months":0},"horizonMonths":12}`, "/currentBalance/currency"},
		{"empty loanId", `{"asOf":"2026-01-31","loanId":"","currentAnnualRate":0.05,"currentRemainingMonths":12,"newAnnualRate":0.04,"newTermMonths":12,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"10.00"},"horizonMonths":12}`, "/loanId"},
		{"null required scalar", `{"asOf":"2026-01-31","currentBalance":{"currency":"USD","amount":"100.00"},"currentAnnualRate":0.05,"currentRemainingMonths":12,"newAnnualRate":0.04,"newTermMonths":12,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"10.00"},"horizonMonths":null}`, "/horizonMonths"},
		{"unknown key", `{"asOf":"2026-01-31","currentBalance":{"currency":"USD","amount":"100.00"},"currentAnnualRate":0.05,"currentRemainingMonths":12,"newAnnualRate":0.04,"newTermMonths":12,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"10.00"},"horizonMonths":12,"extra":1}`, "/extra"},
	}
	for _, tc := range badJSON {
		t.Run("json/"+tc.name, func(t *testing.T) {
			var q planning.MortgageRefinanceRequest
			err := json.Unmarshal([]byte(tc.payload), &q)
			if err == nil {
				t.Fatalf("expected JSON unmarshal error for %s", tc.name)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.pointer {
				t.Fatalf("expected pointer %q, got ok=%v ptr=%q err=%v", tc.pointer, ok, ptr, err)
			}
		})
	}

	// Canceled context discards partial results.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	resCancel, err := planning.CompareMortgageRefinance(canceled, baseInlineRefinanceRequest(t))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if resCancel.Status != "" || resCancel.Keep != nil {
		t.Fatalf("expected empty result on cancellation, got %+v", resCancel)
	}
}

func float64Ptr(v float64) *float64 { return &v }

func assertUSDPtr(t *testing.T, name string, got *planning.USD, want string) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: expected %s, got nil", name, want)
	}
	if got.String() != want {
		t.Fatalf("%s: got %s, want %s", name, got.String(), want)
	}
}

func TestMortgageRefinanceNPVOpportunityCost(t *testing.T) {
	ctx := t.Context()

	// 1. Omitted annualOpportunityRate leaves nominal output 100% unchanged and omits all NPV keys.
	t.Run("omitted_leaves_nominal_unchanged", func(t *testing.T) {
		req := baseInlineRefinanceRequest(t)
		res, err := planning.CompareMortgageRefinance(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.NPVBreakEvenMonth != nil || res.NPVReversalMonth != nil ||
			res.AtHorizon.NPVSavings != nil || res.AtOldPayoff.NPVSavings != nil || res.AtFullPayoff.NPVSavings != nil {
			t.Fatalf("omitted annualOpportunityRate must leave NPV fields nil: %+v", res)
		}
		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{"npvSavings", "npvBreakEvenMonth", "npvReversalMonth"} {
			if strings.Contains(string(raw), `"`+forbidden+`"`) {
				t.Fatalf("omitted annualOpportunityRate JSON must omit %s: %s", forbidden, raw)
			}
		}
	})

	// 2. annualOpportunityRate == 0 matches netWorthSavings to the exact cent across quotes and horizons.
	t.Run("zero_rate_exact_net_worth_parity", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*planning.MortgageRefinanceRequest)
		}{
			{"upfront_h60", func(q *planning.MortgageRefinanceRequest) {}},
			{"upfront_h0", func(q *planning.MortgageRefinanceRequest) { q.HorizonMonths = 0 }},
			{"upfront_h400_post_payoff", func(q *planning.MortgageRefinanceRequest) { q.HorizonMonths = 400 }},
			{"rolled_in_h60", func(q *planning.MortgageRefinanceRequest) { q.ClosingCostMode = "rolled_in" }},
			{"15y_upfront_no_reversal", func(q *planning.MortgageRefinanceRequest) {
				q.NewAnnualRate = 0.0525
				q.NewTermMonths = 180
			}},
			{"drop_pmi_upfront", func(q *planning.MortgageRefinanceRequest) {
				q.CurrentPMI = &planning.MortgagePMIQuote{Monthly: usd(t, "180.00"), Months: 36}
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				nomReq := baseInlineRefinanceRequest(t)
				tc.mutate(&nomReq)
				nomRes, err := planning.CompareMortgageRefinance(ctx, nomReq)
				if err != nil {
					t.Fatal(err)
				}
				npvReq := nomReq
				npvReq.AnnualOpportunityRate = float64Ptr(0)
				npvRes, err := planning.CompareMortgageRefinance(ctx, npvReq)
				if err != nil {
					t.Fatal(err)
				}
				assertIntPtr(t, "npvBreakEvenMonth", npvRes.NPVBreakEvenMonth, nomRes.NetWorthBreakEvenMonth)
				assertIntPtr(t, "npvReversalMonth", npvRes.NPVReversalMonth, nomRes.NetWorthReversalMonth)
				assertUSDPtr(t, "atHorizon.npvSavings", npvRes.AtHorizon.NPVSavings, nomRes.AtHorizon.NetWorthSavings.String())
				assertUSDPtr(t, "atOldPayoff.npvSavings", npvRes.AtOldPayoff.NPVSavings, nomRes.AtOldPayoff.NetWorthSavings.String())
				assertUSDPtr(t, "atFullPayoff.npvSavings", npvRes.AtFullPayoff.NPVSavings, nomRes.AtFullPayoff.NetWorthSavings.String())
			})
		}

		// One-cent fee case at r=0 emits explicit JSON null for both npvBreakEvenMonth and npvReversalMonth.
		reqCent := planning.MortgageRefinanceRequest{
			AsOf:                   "2026-01-31",
			CurrentBalance:         usdPtr(t, "10.07"),
			CurrentAnnualRate:      new(0.0),
			CurrentRemainingMonths: new(2),
			NewAnnualRate:          0,
			NewTermMonths:          2,
			ClosingCostMode:        "upfront_cash",
			ClosingCosts:           usd(t, "0.01"),
			CurrentPMI:             zeroPMI(),
			NewPMI:                 zeroPMI(),
			HorizonMonths:          2,
			AnnualOpportunityRate:  float64Ptr(0),
		}
		resCent, err := planning.CompareMortgageRefinance(ctx, reqCent)
		if err != nil {
			t.Fatal(err)
		}
		assertIntPtr(t, "one-cent npvBreakEvenMonth", resCent.NPVBreakEvenMonth, nil)
		assertIntPtr(t, "one-cent npvReversalMonth", resCent.NPVReversalMonth, nil)
		assertUSDPtr(t, "one-cent atFullPayoff.npvSavings", resCent.AtFullPayoff.NPVSavings, "-0.01")
		rawCent, err := json.Marshal(resCent)
		if err != nil {
			t.Fatal(err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(rawCent, &decoded); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"npvBreakEvenMonth", "npvReversalMonth"} {
			v, ok := decoded[k]
			if !ok || v != nil {
				t.Fatalf("expected %s: null in complete NPV JSON, got present=%v val=%v (%s)", k, ok, v, rawCent)
			}
		}
	})

	// 3. Independent 100-digit Decimal high-precision NPV verification at r=0.05, r=0.02 (reversal), and r=1.0.
	t.Run("high_precision_npv_derivations", func(t *testing.T) {
		cases := []struct {
			name        string
			rate        float64
			mutate      func(*planning.MortgageRefinanceRequest)
			wantBE      *int
			wantRev     *int
			wantHorizon string
			wantOld     string
			wantFull    string
		}{
			{
				name:        "sample_upfront_r5pct_h60",
				rate:        0.05,
				mutate:      func(q *planning.MortgageRefinanceRequest) {},
				wantBE:      intPtr(21),
				wantRev:     nil,
				wantHorizon: "9552.73",
				wantOld:     "25502.87",
				wantFull:    "23997.35",
			},
			{
				name:        "sample_upfront_r5pct_h0",
				rate:        0.05,
				mutate:      func(q *planning.MortgageRefinanceRequest) { q.HorizonMonths = 0 },
				wantBE:      intPtr(21),
				wantRev:     nil,
				wantHorizon: "-6000.00",
				wantOld:     "25502.87",
				wantFull:    "23997.35",
			},
			{
				name:        "sample_upfront_r5pct_h20_before_crossing",
				rate:        0.05,
				mutate:      func(q *planning.MortgageRefinanceRequest) { q.HorizonMonths = 20 },
				wantBE:      intPtr(21),
				wantRev:     nil,
				wantHorizon: "-125.10",
				wantOld:     "25502.87",
				wantFull:    "23997.35",
			},
			{
				name:        "sample_upfront_r5pct_h21_at_crossing",
				rate:        0.05,
				mutate:      func(q *planning.MortgageRefinanceRequest) { q.HorizonMonths = 21 },
				wantBE:      intPtr(21),
				wantRev:     nil,
				wantHorizon: "149.73",
				wantOld:     "25502.87",
				wantFull:    "23997.35",
			},
			{
				name:        "sample_upfront_r5pct_h400_post_payoff",
				rate:        0.05,
				mutate:      func(q *planning.MortgageRefinanceRequest) { q.HorizonMonths = 400 },
				wantBE:      intPtr(21),
				wantRev:     nil,
				wantHorizon: "23997.35",
				wantOld:     "25502.87",
				wantFull:    "23997.35",
			},
			{
				name:        "sample_upfront_r2pct_reverses_m310",
				rate:        0.02,
				mutate:      func(q *planning.MortgageRefinanceRequest) { q.HorizonMonths = 309 },
				wantBE:      intPtr(21),
				wantRev:     intPtr(310),
				wantHorizon: "0.63",
				wantOld:     "9568.40",
				wantFull:    "-3911.93",
			},
			{
				name:        "sample_upfront_r2pct_at_reversal_m310",
				rate:        0.02,
				mutate:      func(q *planning.MortgageRefinanceRequest) { q.HorizonMonths = 310 },
				wantBE:      intPtr(21),
				wantRev:     intPtr(310),
				wantHorizon: "-148.18",
				wantOld:     "9568.40",
				wantFull:    "-3911.93",
			},
			{
				name:        "sample_rolled_in_r5pct_h60",
				rate:        0.05,
				mutate:      func(q *planning.MortgageRefinanceRequest) { q.ClosingCostMode = "rolled_in" },
				wantBE:      intPtr(21),
				wantRev:     nil,
				wantHorizon: "9331.36",
				wantOld:     "24927.08",
				wantFull:    "23391.38",
			},
			{
				name: "15y_upfront_r5pct_shifts_breakeven_14_to_15",
				rate: 0.05,
				mutate: func(q *planning.MortgageRefinanceRequest) {
					q.NewAnnualRate = 0.0525
					q.NewTermMonths = 180
				},
				wantBE:      intPtr(15),
				wantRev:     nil,
				wantHorizon: "16364.71",
				wantOld:     "47080.90",
				wantFull:    "47080.90",
			},
			{
				name:        "sample_upfront_max_rate_100pct",
				rate:        1.0,
				mutate:      func(q *planning.MortgageRefinanceRequest) {},
				wantBE:      intPtr(34),
				wantRev:     nil,
				wantHorizon: "1416.69",
				wantOld:     "2064.63",
				wantFull:    "2064.66",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := baseInlineRefinanceRequest(t)
				tc.mutate(&req)
				req.AnnualOpportunityRate = float64Ptr(tc.rate)
				res, err := planning.CompareMortgageRefinance(ctx, req)
				if err != nil {
					t.Fatal(err)
				}
				if res.Status != "complete" {
					t.Fatalf("status: got %q, want complete", res.Status)
				}
				assertIntPtr(t, "npvBreakEvenMonth", res.NPVBreakEvenMonth, tc.wantBE)
				assertIntPtr(t, "npvReversalMonth", res.NPVReversalMonth, tc.wantRev)
				assertUSDPtr(t, "atHorizon.npvSavings", res.AtHorizon.NPVSavings, tc.wantHorizon)
				assertUSDPtr(t, "atOldPayoff.npvSavings", res.AtOldPayoff.NPVSavings, tc.wantOld)
				assertUSDPtr(t, "atFullPayoff.npvSavings", res.AtFullPayoff.NPVSavings, tc.wantFull)
			})
		}
	})

	// 4. Negative half-cent tie rounds half-away-from-zero:
	// $12.00 at 0% over 12 months vs $12.01 rolled-in ($1.00/mo x 11, $1.01 at m12)
	// at r=1.0 (exact w_12 = 0.5) => exact NPV(12) = -0.5 cents -> -$0.01;
	// with $0.03 rolled-in => exact NPV(12) = -1.5 cents -> -$0.02.
	t.Run("negative_half_cent_rounding_away_from_zero", func(t *testing.T) {
		for _, tc := range []struct {
			fee  string
			want string
		}{
			{"0.01", "-0.01"},
			{"0.03", "-0.02"},
		} {
			req := planning.MortgageRefinanceRequest{
				AsOf:                   "2026-01-31",
				CurrentBalance:         usdPtr(t, "12.00"),
				CurrentAnnualRate:      new(0.0),
				CurrentRemainingMonths: new(12),
				NewAnnualRate:          0,
				NewTermMonths:          12,
				ClosingCostMode:        "rolled_in",
				ClosingCosts:           usd(t, tc.fee),
				CurrentPMI:             zeroPMI(),
				NewPMI:                 zeroPMI(),
				HorizonMonths:          12,
				AnnualOpportunityRate:  float64Ptr(1.0),
			}
			res, err := planning.CompareMortgageRefinance(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			assertUSDPtr(t, "fee="+tc.fee+" atFullPayoff.npvSavings", res.AtFullPayoff.NPVSavings, tc.want)
		}
	})

	// 5. Rate grid boundaries (0.000001 valid; negative, >1, off-grid, NaN, Inf, null rejected at /annualOpportunityRate).
	t.Run("rate_boundaries_and_validation", func(t *testing.T) {
		reqMinGrid := baseInlineRefinanceRequest(t)
		reqMinGrid.AnnualOpportunityRate = float64Ptr(0.000001)
		resMinGrid, err := planning.CompareMortgageRefinance(ctx, reqMinGrid)
		if err != nil || resMinGrid.Status != "complete" || resMinGrid.AtHorizon.NPVSavings == nil {
			t.Fatalf("0.000001 grid step should succeed: res=%+v err=%v", resMinGrid, err)
		}

		badRates := []struct {
			name string
			rate float64
		}{
			{"negative", -0.000001},
			{"above_one", 1.000001},
			{"off_grid", 0.0500001},
			{"nan", math.NaN()},
			{"pos_inf", math.Inf(1)},
			{"neg_inf", math.Inf(-1)},
		}
		for _, tc := range badRates {
			req := baseInlineRefinanceRequest(t)
			req.AnnualOpportunityRate = float64Ptr(tc.rate)
			_, err := planning.CompareMortgageRefinance(ctx, req)
			if err == nil {
				t.Fatalf("%s: expected error", tc.name)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != "/annualOpportunityRate" {
				t.Fatalf("%s: expected pointer /annualOpportunityRate, got ok=%v ptr=%q err=%v", tc.name, ok, ptr, err)
			}
		}

		// JSON null annualOpportunityRate rejected at /annualOpportunityRate.
		var q planning.MortgageRefinanceRequest
		err = json.Unmarshal([]byte(`{"asOf":"2026-01-31","currentBalance":{"currency":"USD","amount":"100.00"},"currentAnnualRate":0.05,"currentRemainingMonths":12,"newAnnualRate":0.04,"newTermMonths":12,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"10.00"},"horizonMonths":12,"annualOpportunityRate":null}`), &q)
		if err == nil {
			t.Fatal("expected JSON unmarshal error for null annualOpportunityRate")
		}
		if ptr, ok := planning.InputPointer(err); !ok || ptr != "/annualOpportunityRate" {
			t.Fatalf("expected /annualOpportunityRate pointer, got ok=%v ptr=%q err=%v", ok, ptr, err)
		}
	})

	// 6. Non-complete statuses withhold NPV fields even when annualOpportunityRate is supplied.
	t.Run("non_complete_withholds_npv", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			mutate func(*planning.MortgageRefinanceRequest)
			status string
		}{
			{"no_outstanding_balance", func(q *planning.MortgageRefinanceRequest) { q.CurrentBalance = usdPtr(t, "0.00") }, "no_outstanding_balance"},
			{"unsupported", func(q *planning.MortgageRefinanceRequest) { q.SpecialCircumstances = []string{"opportunity_cost"} }, "unsupported"},
			{"insufficient_input", func(q *planning.MortgageRefinanceRequest) { q.NewPMI = nil }, "insufficient_input"},
		} {
			req := baseInlineRefinanceRequest(t)
			req.AnnualOpportunityRate = float64Ptr(0.05)
			tc.mutate(&req)
			res, err := planning.CompareMortgageRefinance(ctx, req)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if res.Status != tc.status {
				t.Fatalf("%s: got status %q, want %q", tc.name, res.Status, tc.status)
			}
			raw, _ := json.Marshal(res)
			for _, forbidden := range []string{"npvSavings", "npvBreakEvenMonth", "npvReversalMonth"} {
				if strings.Contains(string(raw), `"`+forbidden+`"`) {
					t.Fatalf("%s: JSON must omit %s: %s", tc.name, forbidden, raw)
				}
			}
		}
	})

	// 7. Saved lender loan + annualOpportunityRate matches inline parity on memory and SQLite.
	t.Run("saved_loan_npv_parity", func(t *testing.T) {
		runParity := func(t *testing.T, h *planning.Household) {
			t.Helper()
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:        "oak",
				Date:      "2026-01-01",
				Principal: usd(t, "300000.07"),
			}); err != nil {
				t.Fatal(err)
			}
			savedReq := baseInlineRefinanceRequest(t)
			savedReq.CurrentBalance = nil
			savedReq.LoanID = "oak"
			savedReq.AnnualOpportunityRate = float64Ptr(0.05)
			savedRes, err := h.CompareMortgageRefinance(ctx, savedReq)
			if err != nil {
				t.Fatal(err)
			}
			inlineReq := baseInlineRefinanceRequest(t)
			inlineReq.CurrentBalance = usdPtr(t, "300000.07")
			inlineReq.AnnualOpportunityRate = float64Ptr(0.05)
			inlineRes, err := planning.CompareMortgageRefinance(ctx, inlineReq)
			if err != nil {
				t.Fatal(err)
			}
			assertIntPtr(t, "parity npvBE", savedRes.NPVBreakEvenMonth, inlineRes.NPVBreakEvenMonth)
			assertIntPtr(t, "parity npvRev", savedRes.NPVReversalMonth, inlineRes.NPVReversalMonth)
			assertUSDPtr(t, "parity atHorizon.npvSavings", savedRes.AtHorizon.NPVSavings, inlineRes.AtHorizon.NPVSavings.String())
			assertUSDPtr(t, "parity atOldPayoff.npvSavings", savedRes.AtOldPayoff.NPVSavings, inlineRes.AtOldPayoff.NPVSavings.String())
			assertUSDPtr(t, "parity atFullPayoff.npvSavings", savedRes.AtFullPayoff.NPVSavings, inlineRes.AtFullPayoff.NPVSavings.String())
		}
		t.Run("memory", func(t *testing.T) {
			h, err := planning.WithStore(memory.New())
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			runParity(t, h)
		})
		t.Run("sqlite", func(t *testing.T) {
			requireSQLite(t)
			h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "refi-npv.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			runParity(t, h)
		})
	})
}

func TestMortgageRefinanceCashOutMonthZeroNeutrality(t *testing.T) {
	ctx := context.Background()

	// $50k cash-out with $0 fees: exact month-0 net-worth neutrality ($0.00) and $50,000.00 netCashProceeds.
	reqZeroFee := baseInlineRefinanceRequest(t)
	reqZeroFee.ClosingCosts = usd(t, "0.00")
	reqZeroFee.DiscountPoints = nil
	reqZeroFee.CashOutAmount = usdPtr(t, "50000.00")
	reqZeroFee.HorizonMonths = 0
	resZeroFee, err := planning.CompareMortgageRefinance(ctx, reqZeroFee)
	if err != nil {
		t.Fatal(err)
	}
	if resZeroFee.Status != "complete" {
		t.Fatalf("expected complete, got %+v", resZeroFee)
	}
	if resZeroFee.Refinance.OpeningPrincipal.String() != "350000.00" ||
		resZeroFee.Refinance.UpfrontCashCost.String() != "0.00" ||
		resZeroFee.Refinance.MonthlyPI.String() != "2042.50" {
		t.Fatalf("unexpected cash-out zero-fee refinance summary: %+v", resZeroFee.Refinance)
	}
	if resZeroFee.NetCashProceeds == nil || resZeroFee.NetCashProceeds.String() != "50000.00" {
		t.Fatalf("expected netCashProceeds=50000.00, got %+v", resZeroFee.NetCashProceeds)
	}
	if resZeroFee.AtHorizon.CashFlowSavings.String() != "0.00" || resZeroFee.AtHorizon.NetWorthSavings.String() != "0.00" {
		t.Fatalf("expected month-0 equity neutrality ($0.00), got %+v", resZeroFee.AtHorizon)
	}
	if resZeroFee.AtOldPayoff.NetWorthSavings.String() != "-57303.76" || resZeroFee.AtFullPayoff.NetWorthSavings.String() != "-96511.95" {
		t.Fatalf("unexpected zero-fee cash-out payoff savings: old=%+v full=%+v", resZeroFee.AtOldPayoff, resZeroFee.AtFullPayoff)
	}

	// $50k cash-out with $6,000 upfront fees: month-0 net worth changes ONLY by -$6,000.00 fees, netCashProceeds=$44,000.00.
	reqUpfront := baseInlineRefinanceRequest(t)
	reqUpfront.CashOutAmount = usdPtr(t, "50000.00")
	reqUpfront.HorizonMonths = 0
	resUpfront0, err := planning.CompareMortgageRefinance(ctx, reqUpfront)
	if err != nil {
		t.Fatal(err)
	}
	if resUpfront0.NetCashProceeds == nil || resUpfront0.NetCashProceeds.String() != "44000.00" {
		t.Fatalf("expected netCashProceeds=44000.00, got %+v", resUpfront0.NetCashProceeds)
	}
	if resUpfront0.AtHorizon.CashFlowSavings.String() != "-6000.00" || resUpfront0.AtHorizon.NetWorthSavings.String() != "-6000.00" {
		t.Fatalf("expected month-0 netWorthSavings=-6000.00 (neutral extracted cash), got %+v", resUpfront0.AtHorizon)
	}
	reqUpfront.HorizonMonths = 60
	resUpfront60, err := planning.CompareMortgageRefinance(ctx, reqUpfront)
	if err != nil {
		t.Fatal(err)
	}
	if resUpfront60.CashFlowBreakEvenMonth == nil || *resUpfront60.CashFlowBreakEvenMonth != 32 ||
		resUpfront60.NetWorthBreakEvenMonth != nil || resUpfront60.NetWorthReversalMonth != nil ||
		resUpfront60.AtHorizon.CashFlowSavings.String() != "5266.20" ||
		resUpfront60.AtHorizon.NetWorthSavings.String() != "-3785.70" ||
		resUpfront60.AtOldPayoff.NetWorthSavings.String() != "-63303.76" ||
		resUpfront60.AtFullPayoff.NetWorthSavings.String() != "-102511.95" {
		t.Fatalf("unexpected $50k upfront cash-out m60 result: %+v", resUpfront60)
	}

	// $50k cash-out with $6,000 rolled-in fees: refiPrincipal=$356,000.00, netCashProceeds=$50,000.00, month-0 NW=-$6,000.00.
	reqRolled := baseInlineRefinanceRequest(t)
	reqRolled.ClosingCostMode = "rolled_in"
	reqRolled.CashOutAmount = usdPtr(t, "50000.00")
	reqRolled.HorizonMonths = 0
	resRolled0, err := planning.CompareMortgageRefinance(ctx, reqRolled)
	if err != nil {
		t.Fatal(err)
	}
	if resRolled0.Refinance.OpeningPrincipal.String() != "356000.00" ||
		resRolled0.Refinance.UpfrontCashCost.String() != "0.00" ||
		resRolled0.Refinance.MonthlyPI.String() != "2077.52" ||
		resRolled0.NetCashProceeds == nil || resRolled0.NetCashProceeds.String() != "50000.00" ||
		resRolled0.AtHorizon.CashFlowSavings.String() != "0.00" ||
		resRolled0.AtHorizon.NetWorthSavings.String() != "-6000.00" {
		t.Fatalf("unexpected rolled-in $50k cash-out m0 result: %+v", resRolled0)
	}
	reqRolled.HorizonMonths = 60
	resRolled60, err := planning.CompareMortgageRefinance(ctx, reqRolled)
	if err != nil {
		t.Fatal(err)
	}
	if resRolled60.CashFlowBreakEvenMonth == nil || *resRolled60.CashFlowBreakEvenMonth != 1 ||
		resRolled60.NetWorthBreakEvenMonth != nil || resRolled60.NetWorthReversalMonth != nil ||
		resRolled60.AtHorizon.CashFlowSavings.String() != "9165.00" ||
		resRolled60.AtHorizon.NetWorthSavings.String() != "-5452.25" ||
		resRolled60.AtOldPayoff.NetWorthSavings.String() != "-69235.36" ||
		resRolled60.AtFullPayoff.NetWorthSavings.String() != "-109113.80" {
		t.Fatalf("unexpected rolled-in $50k cash-out m60 result: %+v", resRolled60)
	}

	// Zero-interest, zero-fee $50k cash-out is net-worth neutral at month 0, mid-term, and full payoff.
	reqZeroRate := planning.MortgageRefinanceRequest{
		AsOf:                   "2026-01-31",
		CurrentBalance:         usdPtr(t, "100000.00"),
		CurrentAnnualRate:      new(0.0),
		CurrentRemainingMonths: new(100),
		NewAnnualRate:          0,
		NewTermMonths:          100,
		ClosingCostMode:        "upfront_cash",
		ClosingCosts:           usd(t, "0.00"),
		CashOutAmount:          usdPtr(t, "50000.00"),
		CurrentPMI:             zeroPMI(),
		NewPMI:                 zeroPMI(),
		HorizonMonths:          50,
	}
	resZeroRate, err := planning.CompareMortgageRefinance(ctx, reqZeroRate)
	if err != nil {
		t.Fatal(err)
	}
	if resZeroRate.AtHorizon.NetWorthSavings.String() != "0.00" ||
		resZeroRate.AtOldPayoff.NetWorthSavings.String() != "0.00" ||
		resZeroRate.AtFullPayoff.NetWorthSavings.String() != "0.00" {
		t.Fatalf("expected 0%% zero-fee cash-out to be net-worth neutral everywhere, got %+v", resZeroRate)
	}

	// Cash-out smaller than upfront closing costs produces negative netCashProceeds while preserving -$6,000 month-0 NW.
	reqSmallCash := baseInlineRefinanceRequest(t)
	reqSmallCash.CashOutAmount = usdPtr(t, "2000.00")
	reqSmallCash.HorizonMonths = 0
	resSmallCash, err := planning.CompareMortgageRefinance(ctx, reqSmallCash)
	if err != nil {
		t.Fatal(err)
	}
	if resSmallCash.NetCashProceeds == nil || resSmallCash.NetCashProceeds.String() != "-4000.00" ||
		resSmallCash.AtHorizon.NetWorthSavings.String() != "-6000.00" {
		t.Fatalf("unexpected small cash-out result: %+v", resSmallCash)
	}

	// Explicit $0.00 cashOutAmount matches omitted cashOutAmount byte-for-byte and omits netCashProceeds.
	baseReq := baseInlineRefinanceRequest(t)
	baseRes, err := planning.CompareMortgageRefinance(ctx, baseReq)
	if err != nil {
		t.Fatal(err)
	}
	baseRaw, err := json.Marshal(baseRes)
	if err != nil {
		t.Fatal(err)
	}
	zeroCashReq := baseInlineRefinanceRequest(t)
	zeroCashReq.CashOutAmount = usdPtr(t, "0.00")
	zeroCashRes, err := planning.CompareMortgageRefinance(ctx, zeroCashReq)
	if err != nil {
		t.Fatal(err)
	}
	zeroCashRaw, err := json.Marshal(zeroCashRes)
	if err != nil {
		t.Fatal(err)
	}
	if string(baseRaw) != string(zeroCashRaw) || strings.Contains(string(zeroCashRaw), `"netCashProceeds"`) {
		t.Fatalf("expected $0.00 cashOutAmount to match omitted output identically:\nbase=%s\nzero=%s", baseRaw, zeroCashRaw)
	}
}

func TestMortgageRefinanceLTVBoundaryAndHPA78CrossCheck(t *testing.T) {
	ctx := context.Background()

	// 80.00% LTV boundary: $320,000.00 / $400,000.00 -> newLtvBps=8000, derivedNewPmiMonths=0, $0.00 PMI.
	req80 := baseInlineRefinanceRequest(t)
	req80.CurrentBalance = usdPtr(t, "320000.00")
	req80.AppraisedValue = usdPtr(t, "400000.00")
	req80.PMIDropRule = "hpa_78_scheduled"
	req80.NewPMI = &planning.MortgagePMIQuote{Monthly: usd(t, "180.00")}
	res80, err := planning.CompareMortgageRefinance(ctx, req80)
	if err != nil {
		t.Fatal(err)
	}
	if res80.Status != "complete" || res80.NewLtvBps == nil || *res80.NewLtvBps != 8000 ||
		res80.DerivedNewPMIMonths == nil || *res80.DerivedNewPMIMonths != 0 ||
		res80.Refinance.TotalPMI.String() != "0.00" ||
		res80.AtHorizon.NetWorthSavings.String() != "11176.05" {
		t.Fatalf("unexpected 80.00%% LTV boundary result: %+v", res80)
	}
	// At <= 80.00% LTV with hpa_78_scheduled, omitting newPMI still completes with 0 months PMI.
	req80Omit := req80
	req80Omit.NewPMI = nil
	res80Omit, err := planning.CompareMortgageRefinance(ctx, req80Omit)
	if err != nil {
		t.Fatal(err)
	}
	raw80, _ := json.Marshal(res80)
	raw80Omit, _ := json.Marshal(res80Omit)
	if string(raw80) != string(raw80Omit) || !strings.Contains(string(raw80Omit), `"derivedNewPmiMonths":0`) {
		t.Fatalf("expected omitted newPMI at 80.00%% LTV to match explicit quote identically:\nwith=%s\nomit=%s", raw80, raw80Omit)
	}

	// 80.01% LTV boundary: $320,040.00 / $400,000.00 -> newLtvBps=8001, derivedNewPmiMonths=22, totalPMI=$3,960.00.
	req8001 := baseInlineRefinanceRequest(t)
	req8001.CurrentBalance = usdPtr(t, "320040.00")
	req8001.AppraisedValue = usdPtr(t, "400000.00")
	req8001.PMIDropRule = "hpa_78_scheduled"
	req8001.NewPMI = &planning.MortgagePMIQuote{Monthly: usd(t, "180.00")}
	res8001, err := planning.CompareMortgageRefinance(ctx, req8001)
	if err != nil {
		t.Fatal(err)
	}
	if res8001.Status != "complete" || res8001.NewLtvBps == nil || *res8001.NewLtvBps != 8001 ||
		res8001.DerivedNewPMIMonths == nil || *res8001.DerivedNewPMIMonths != 22 ||
		res8001.Refinance.TotalPMI.String() != "3960.00" ||
		*res8001.NetWorthBreakEvenMonth != 33 ||
		res8001.AtHorizon.NetWorthSavings.String() != "7218.29" {
		t.Fatalf("unexpected 80.01%% LTV boundary result: %+v", res8001)
	}
	// At > 80.00% LTV with hpa_78_scheduled, omitting newPMI returns insufficient_input for /newPMI.
	req8001Omit := req8001
	req8001Omit.NewPMI = nil
	res8001Omit, err := planning.CompareMortgageRefinance(ctx, req8001Omit)
	if err != nil {
		t.Fatal(err)
	}
	if res8001Omit.Status != "insufficient_input" || !slices.Equal(res8001Omit.Missing, []string{"/newPMI"}) ||
		res8001Omit.NewLtvBps != nil || res8001Omit.DerivedNewPMIMonths != nil {
		t.Fatalf("expected insufficient_input withholding LTV/PMI fields at 80.01%% LTV without newPMI, got %+v", res8001Omit)
	}

	// Rolled-in fees pushing $320,000.00 + $40.00 = $320,040.00 across 80.00% -> 80.01% triggers HPA PMI.
	reqRolledCross := baseInlineRefinanceRequest(t)
	reqRolledCross.CurrentBalance = usdPtr(t, "320000.00")
	reqRolledCross.ClosingCostMode = "rolled_in"
	reqRolledCross.ClosingCosts = usd(t, "40.00")
	reqRolledCross.DiscountPoints = nil
	reqRolledCross.AppraisedValue = usdPtr(t, "400000.00")
	reqRolledCross.PMIDropRule = "hpa_78_scheduled"
	reqRolledCross.NewPMI = &planning.MortgagePMIQuote{Monthly: usd(t, "180.00")}
	resRolledCross, err := planning.CompareMortgageRefinance(ctx, reqRolledCross)
	if err != nil {
		t.Fatal(err)
	}
	if resRolledCross.NewLtvBps == nil || *resRolledCross.NewLtvBps != 8001 ||
		resRolledCross.DerivedNewPMIMonths == nil || *resRolledCross.DerivedNewPMIMonths != 22 ||
		resRolledCross.Refinance.TotalPMI.String() != "3960.00" {
		t.Fatalf("expected rolled-in fees crossing 80%% to derive 22 PMI months, got %+v", resRolledCross)
	}

	// Supplying appraisedValue WITHOUT pmiDropRule reports newLtvBps while preserving manual newPMI.
	reqManualLTV := baseInlineRefinanceRequest(t)
	reqManualLTV.CurrentBalance = usdPtr(t, "320040.00")
	reqManualLTV.AppraisedValue = usdPtr(t, "400000.00")
	reqManualLTV.NewPMI = &planning.MortgagePMIQuote{Monthly: usd(t, "180.00"), Months: 10}
	resManualLTV, err := planning.CompareMortgageRefinance(ctx, reqManualLTV)
	if err != nil {
		t.Fatal(err)
	}
	if resManualLTV.NewLtvBps == nil || *resManualLTV.NewLtvBps != 8001 ||
		resManualLTV.DerivedNewPMIMonths != nil ||
		resManualLTV.Refinance.TotalPMI.String() != "1800.00" {
		t.Fatalf("expected appraisedValue without hpa_78_scheduled to keep manual PMI months, got %+v", resManualLTV)
	}

	// Direct cross-check against internal/projection/mortgage_insurance.go across standard, boundary, cash-out, and midpoint cases.
	crossChecks := []struct {
		name            string
		balance         string
		cashOut         string
		appraised       string
		currentRate     float64
		rate            float64
		termMonths      int
		monthlyPMI      string
		wantLtvBps      int
		wantPMIMonths   int
		wantEndStatus   string
		wantTotalPMIStr string
	}{
		{"hpa-conformance-81k-100k", "81000.00", "", "100000.00", 0.07, 0.06, 120, "81.00", 8100, 5, "automatic_78", "405.00"},
		{"hpa-boundary-80.01pct", "320040.00", "", "400000.00", 0.07, 0.0575, 360, "180.00", 8001, 22, "automatic_78", "3960.00"},
		{"hpa-cashout-50k-87.50pct", "300000.00", "50000.00", "400000.00", 0.07, 0.0575, 360, "180.00", 8750, 84, "automatic_78", "15120.00"},
		{"hpa-midpoint-97k-100k", "97000.00", "", "100000.00", 0.13, 0.12, 360, "100.00", 9700, 180, "midpoint", "18000.00"},
	}
	for _, tc := range crossChecks {
		t.Run(tc.name, func(t *testing.T) {
			req := planning.MortgageRefinanceRequest{
				AsOf:                   "2026-01-31",
				CurrentBalance:         usdPtr(t, tc.balance),
				CurrentAnnualRate:      new(tc.currentRate),
				CurrentRemainingMonths: new(tc.termMonths),
				NewAnnualRate:          tc.rate,
				NewTermMonths:          tc.termMonths,
				ClosingCostMode:        "upfront_cash",
				ClosingCosts:           usd(t, "0.00"),
				AppraisedValue:         usdPtr(t, tc.appraised),
				PMIDropRule:            "hpa_78_scheduled",
				CurrentPMI:             zeroPMI(),
				NewPMI:                 &planning.MortgagePMIQuote{Monthly: usd(t, tc.monthlyPMI)},
				HorizonMonths:          12,
			}
			if tc.cashOut != "" {
				req.CashOutAmount = usdPtr(t, tc.cashOut)
			}
			res, err := planning.CompareMortgageRefinance(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != "complete" || res.NewLtvBps == nil || *res.NewLtvBps != tc.wantLtvBps ||
				res.DerivedNewPMIMonths == nil || *res.DerivedNewPMIMonths != tc.wantPMIMonths ||
				res.Refinance.TotalPMI.String() != tc.wantTotalPMIStr {
				t.Fatalf("refinance HPA result mismatch: got ltv=%v derived=%v totalPMI=%s", res.NewLtvBps, res.DerivedNewPMIMonths, res.Refinance.TotalPMI.String())
			}

			// Run internal/projection/mortgage_insurance.go on the identical opening principal, rate, term, appraised value, and monthly premium.
			openingDollars := float64(res.Refinance.OpeningPrincipal.Cents()) / 100.0
			appraisedDollars := float64(usd(t, tc.appraised).Cents()) / 100.0
			pmiDollars := float64(usd(t, tc.monthlyPMI).Cents()) / 100.0
			loan := map[string]any{
				"principal":          openingDollars,
				"annualInterestRate": tc.rate,
				"years":              float64(tc.termMonths) / 12.0,
				"privateMortgageInsurance": map[string]any{
					"originalValue":  appraisedDollars,
					"monthlyPremium": pmiDollars,
				},
			}
			hl := projection.NewHouseholdLoans([]any{map[string]any{"mortgage": loan}}, nil)
			billedMonths := 0
			var totalPMICents int64
			endStatus := ""
			firstUnbilled := 0
			for m := 1; m <= tc.termMonths; m++ {
				hm, err := hl.Month(m, 0, 0, 1_000_000.0, 0, 0)
				if err != nil {
					t.Fatal(err)
				}
				rec := hm.Insurance[0].(map[string]any)
				dueCents := int64(math.Round(rec["premiumDue"].(float64) * 100))
				if dueCents > 0 {
					billedMonths++
					totalPMICents += dueCents
				} else if firstUnbilled == 0 {
					firstUnbilled = m
					endStatus = rec["status"].(string)
					break
				}
			}
			if billedMonths != *res.DerivedNewPMIMonths ||
				firstUnbilled != *res.DerivedNewPMIMonths+1 ||
				endStatus != tc.wantEndStatus ||
				totalPMICents != res.Refinance.TotalPMI.Cents() {
				t.Fatalf("projection HPA cross-check mismatch: projection(billed=%d firstUnbilled=%d status=%q totalCents=%d) vs refinance(derived=%d totalCents=%d)",
					billedMonths, firstUnbilled, endStatus, totalPMICents, *res.DerivedNewPMIMonths, res.Refinance.TotalPMI.Cents())
			}
		})
	}
}

func TestMortgageRefinanceCashOutAndHPAValidationAndCompat(t *testing.T) {
	ctx := context.Background()

	// Omitted new fields preserve 100% backward compatibility (no new keys in JSON).
	baseRes, err := planning.CompareMortgageRefinance(ctx, baseInlineRefinanceRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(baseRes)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"netCashProceeds"`, `"newLtvBps"`, `"derivedNewPmiMonths"`} {
		if strings.Contains(string(raw), key) {
			t.Fatalf("omitted-field response unexpectedly emitted %s: %s", key, raw)
		}
	}

	// Non-complete statuses withhold netCashProceeds, newLtvBps, and derivedNewPmiMonths.
	reqUnsup := baseInlineRefinanceRequest(t)
	reqUnsup.CashOutAmount = usdPtr(t, "50000.00")
	reqUnsup.AppraisedValue = usdPtr(t, "400000.00")
	reqUnsup.PMIDropRule = "hpa_78_scheduled"
	reqUnsup.SpecialCircumstances = []string{"cash_out"}
	resUnsup, err := planning.CompareMortgageRefinance(ctx, reqUnsup)
	if err != nil {
		t.Fatal(err)
	}
	rawUnsup, _ := json.Marshal(resUnsup)
	if resUnsup.Status != "unsupported" || !slices.Equal(resUnsup.Reasons, []string{"cash_out"}) ||
		strings.Contains(string(rawUnsup), `"netCashProceeds"`) ||
		strings.Contains(string(rawUnsup), `"newLtvBps"`) ||
		strings.Contains(string(rawUnsup), `"derivedNewPmiMonths"`) {
		t.Fatalf("expected unsupported status to withhold derived fields: %s", rawUnsup)
	}

	reqZero := reqUnsup
	reqZero.CurrentBalance = usdPtr(t, "0.00")
	resZero, err := planning.CompareMortgageRefinance(ctx, reqZero)
	if err != nil {
		t.Fatal(err)
	}
	rawZero, _ := json.Marshal(resZero)
	if resZero.Status != "no_outstanding_balance" ||
		strings.Contains(string(rawZero), `"netCashProceeds"`) ||
		strings.Contains(string(rawZero), `"newLtvBps"`) ||
		strings.Contains(string(rawZero), `"derivedNewPmiMonths"`) {
		t.Fatalf("expected no_outstanding_balance to withhold derived fields: %s", rawZero)
	}

	// Validation boundary checks and RFC 6901 pointers.
	badInputs := []struct {
		name    string
		mutate  func(*planning.MortgageRefinanceRequest)
		pointer string
	}{
		{"negative cashOutAmount", func(q *planning.MortgageRefinanceRequest) { q.CashOutAmount = usdPtr(t, "-0.01") }, "/cashOutAmount"},
		{"zero appraisedValue", func(q *planning.MortgageRefinanceRequest) { q.AppraisedValue = usdPtr(t, "0.00") }, "/appraisedValue"},
		{"negative appraisedValue", func(q *planning.MortgageRefinanceRequest) { q.AppraisedValue = usdPtr(t, "-100000.00") }, "/appraisedValue"},
		{"unknown pmiDropRule", func(q *planning.MortgageRefinanceRequest) { q.PMIDropRule = "ltv_80_auto" }, "/pmiDropRule"},
		{"hpa_78_scheduled without appraisedValue", func(q *planning.MortgageRefinanceRequest) { q.PMIDropRule = "hpa_78_scheduled" }, "/appraisedValue"},
		{"hpa_78_scheduled zero monthly positive months", func(q *planning.MortgageRefinanceRequest) {
			q.AppraisedValue = usdPtr(t, "400000.00")
			q.PMIDropRule = "hpa_78_scheduled"
			q.NewPMI = &planning.MortgagePMIQuote{Monthly: usd(t, "0.00"), Months: 12}
		}, "/newPMI"},
		{"cashOutAmount overflow", func(q *planning.MortgageRefinanceRequest) {
			huge := planning.USDFromCents(math.MaxInt64 - 10)
			q.CashOutAmount = &huge
		}, ""},
	}
	for _, tc := range badInputs {
		t.Run("validate/"+tc.name, func(t *testing.T) {
			req := baseInlineRefinanceRequest(t)
			tc.mutate(&req)
			_, err := planning.CompareMortgageRefinance(ctx, req)
			if err == nil {
				t.Fatalf("expected invalid_input error")
			}
			if tc.pointer != "" {
				if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.pointer {
					t.Fatalf("expected pointer %q, got ok=%v ptr=%q err=%v", tc.pointer, ok, ptr, err)
				}
			}
		})
	}

	// JSON unmarshal checks for empty pmiDropRule and omitted months in manual vs HPA mode.
	var emptyRule planning.MortgageRefinanceRequest
	err = json.Unmarshal([]byte(`{"asOf":"2026-01-31","currentBalance":{"currency":"USD","amount":"100.00"},"currentAnnualRate":0.05,"currentRemainingMonths":12,"newAnnualRate":0.04,"newTermMonths":12,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"10.00"},"pmiDropRule":"","horizonMonths":12}`), &emptyRule)
	if err == nil {
		t.Fatal("expected empty pmiDropRule to fail unmarshal")
	}
	if ptr, ok := planning.InputPointer(err); !ok || ptr != "/pmiDropRule" {
		t.Fatalf("expected /pmiDropRule pointer, got ok=%v ptr=%q err=%v", ok, ptr, err)
	}

	var manualOmittedMonths planning.MortgageRefinanceRequest
	if err := json.Unmarshal([]byte(`{"asOf":"2026-01-31","currentBalance":{"currency":"USD","amount":"300000.00"},"currentAnnualRate":0.07,"currentRemainingMonths":264,"newAnnualRate":0.0575,"newTermMonths":360,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"5000.00"},"currentPMI":{"monthly":{"currency":"USD","amount":"0.00"},"months":0},"newPMI":{"monthly":{"currency":"USD","amount":"0.00"}},"horizonMonths":60}`), &manualOmittedMonths); err != nil {
		t.Fatalf("unexpected unmarshal error: %v", err)
	}
	if _, err := planning.CompareMortgageRefinance(ctx, manualOmittedMonths); err == nil {
		t.Fatal("expected omitted newPMI.months to fail in manual mode")
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/newPMI/months" {
		t.Fatalf("expected /newPMI/months pointer, got ok=%v ptr=%q err=%v", ok, ptr, err)
	}
}

func TestMortgageRefinanceCashOutAndHPACombinedWithNPV(t *testing.T) {
	ctx := t.Context()

	makeReq := func(rate float64, horizon int, withHPA bool) planning.MortgageRefinanceRequest {
		req := baseInlineRefinanceRequest(t)
		req.CashOutAmount = usdPtr(t, "50000.00")
		req.HorizonMonths = horizon
		req.AnnualOpportunityRate = float64Ptr(rate)
		if withHPA {
			req.AppraisedValue = usdPtr(t, "400000.00")
			req.PMIDropRule = "hpa_78_scheduled"
			req.NewPMI = &planning.MortgagePMIQuote{Monthly: usd(t, "180.00")}
		}
		return req
	}

	// 1. r == 0 matches netWorthSavings to the exact cent with cash-out + HPA PMI.
	nomReq := makeReq(0, 60, true)
	nomReq.AnnualOpportunityRate = nil
	nomRes, err := planning.CompareMortgageRefinance(ctx, nomReq)
	if err != nil {
		t.Fatal(err)
	}
	zeroRes, err := planning.CompareMortgageRefinance(ctx, makeReq(0, 60, true))
	if err != nil {
		t.Fatal(err)
	}
	assertIntPtr(t, "r=0 npvBreakEvenMonth", zeroRes.NPVBreakEvenMonth, nomRes.NetWorthBreakEvenMonth)
	assertIntPtr(t, "r=0 npvReversalMonth", zeroRes.NPVReversalMonth, nomRes.NetWorthReversalMonth)
	assertUSDPtr(t, "r=0 atHorizon.npvSavings", zeroRes.AtHorizon.NPVSavings, nomRes.AtHorizon.NetWorthSavings.String())
	assertUSDPtr(t, "r=0 atOldPayoff.npvSavings", zeroRes.AtOldPayoff.NPVSavings, nomRes.AtOldPayoff.NetWorthSavings.String())
	assertUSDPtr(t, "r=0 atFullPayoff.npvSavings", zeroRes.AtFullPayoff.NPVSavings, nomRes.AtFullPayoff.NetWorthSavings.String())

	// 2. Independently verified high-precision Decimal NPV values at r=0.05 and r=0.08
	// (including month-0 equity neutrality for extracted cash-out proceeds).
	cases := []struct {
		name        string
		rate        float64
		horizon     int
		withHPA     bool
		wantBE      *int
		wantRev     *int
		wantHorizon string
		wantOld     string
		wantFull    string
	}{
		{"cashout_nopmi_r5pct_m0", 0.05, 0, false, intPtr(24), nil, "-6000.00", "20705.40", "18948.86"},
		{"cashout_nopmi_r5pct_m60", 0.05, 60, false, intPtr(24), nil, "7708.23", "20705.40", "18948.86"},
		{"cashout_nopmi_r8pct_m60", 0.08, 60, false, intPtr(17), nil, "13132.09", "38960.11", "40970.79"},
		{"cashout_hpa84_r5pct_m0", 0.05, 0, true, intPtr(92), nil, "-6000.00", "7922.93", "6166.40"},
		{"cashout_hpa84_r5pct_m60", 0.05, 60, true, intPtr(92), nil, "-1855.86", "7922.93", "6166.40"},
		{"cashout_hpa84_r8pct_m60", 0.08, 60, true, intPtr(32), nil, "4196.01", "27307.74", "29318.42"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := planning.CompareMortgageRefinance(ctx, makeReq(tc.rate, tc.horizon, tc.withHPA))
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != "complete" {
				t.Fatalf("expected complete, got %q", res.Status)
			}
			assertIntPtr(t, "npvBreakEvenMonth", res.NPVBreakEvenMonth, tc.wantBE)
			assertIntPtr(t, "npvReversalMonth", res.NPVReversalMonth, tc.wantRev)
			assertUSDPtr(t, "atHorizon.npvSavings", res.AtHorizon.NPVSavings, tc.wantHorizon)
			assertUSDPtr(t, "atOldPayoff.npvSavings", res.AtOldPayoff.NPVSavings, tc.wantOld)
			assertUSDPtr(t, "atFullPayoff.npvSavings", res.AtFullPayoff.NPVSavings, tc.wantFull)
			if tc.withHPA {
				raw, err := json.Marshal(res)
				if err != nil {
					t.Fatal(err)
				}
				var decoded map[string]any
				if err := json.Unmarshal(raw, &decoded); err != nil {
					t.Fatal(err)
				}
				for _, key := range []string{"netCashProceeds", "newLtvBps", "derivedNewPmiMonths", "npvBreakEvenMonth", "npvReversalMonth"} {
					if _, ok := decoded[key]; !ok {
						t.Fatalf("combined cash-out + HPA + NPV JSON missing %q: %s", key, raw)
					}
				}
			}
		})
	}
}

func TestMortgageRefinanceFederalTaxMIDAndPoints(t *testing.T) {
	ctx := t.Context()

	// 1. Omitted federalTax leaves pre-tax output 100% unchanged and omits after-tax JSON keys.
	preReq := baseInlineRefinanceRequest(t)
	preRes, err := planning.CompareMortgageRefinance(ctx, preReq)
	if err != nil {
		t.Fatalf("pre-tax CompareMortgageRefinance: %v", err)
	}
	if preRes.AfterTaxBreakEvenMonth != nil || preRes.AfterTaxReversalMonth != nil ||
		preRes.AtHorizon.AfterTaxNetWorthSavings != nil ||
		preRes.AtOldPayoff.AfterTaxNetWorthSavings != nil ||
		preRes.AtFullPayoff.AfterTaxNetWorthSavings != nil {
		t.Fatalf("omitted federalTax must not populate after-tax fields: %+v", preRes)
	}
	preRaw, err := json.Marshal(preRes)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"afterTaxNetWorthSavings", "afterTaxBreakEvenMonth", "afterTaxReversalMonth"} {
		if strings.Contains(string(preRaw), forbidden) {
			t.Fatalf("omitted federalTax leaked %q into JSON: %s", forbidden, preRaw)
		}
	}

	// 2. itemizing: false (even with marginalRateBps and unamortizedOldPoints) and marginalRateBps == 0
	// produce after-tax == pre-tax identically across all snapshots and crossing months.
	for _, tc := range []struct {
		name string
		tax  *planning.MortgageRefinanceFederalTax
	}{
		{
			name: "itemizing false ignores rate and old points",
			tax: &planning.MortgageRefinanceFederalTax{
				MarginalRateBps:      2400,
				Itemizing:            false,
				UnamortizedOldPoints: usdPtr(t, "2400.00"),
			},
		},
		{
			name: "itemizing true at 0 bps equals pre-tax",
			tax: &planning.MortgageRefinanceFederalTax{
				MarginalRateBps:      0,
				Itemizing:            true,
				UnamortizedOldPoints: usdPtr(t, "2400.00"),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := baseInlineRefinanceRequest(t)
			req.FederalTax = tc.tax
			res, err := planning.CompareMortgageRefinance(ctx, req)
			if err != nil {
				t.Fatalf("CompareMortgageRefinance: %v", err)
			}
			assertIntPtr(t, "afterTaxBreakEvenMonth", res.AfterTaxBreakEvenMonth, res.NetWorthBreakEvenMonth)
			assertIntPtr(t, "afterTaxReversalMonth", res.AfterTaxReversalMonth, res.NetWorthReversalMonth)
			if res.AtHorizon.AfterTaxNetWorthSavings == nil || *res.AtHorizon.AfterTaxNetWorthSavings != res.AtHorizon.NetWorthSavings {
				t.Fatalf("atHorizon after-tax %v != pre-tax %v", res.AtHorizon.AfterTaxNetWorthSavings, res.AtHorizon.NetWorthSavings)
			}
			if res.AtOldPayoff.AfterTaxNetWorthSavings == nil || *res.AtOldPayoff.AfterTaxNetWorthSavings != res.AtOldPayoff.NetWorthSavings {
				t.Fatalf("atOldPayoff after-tax %v != pre-tax %v", res.AtOldPayoff.AfterTaxNetWorthSavings, res.AtOldPayoff.NetWorthSavings)
			}
			if res.AtFullPayoff.AfterTaxNetWorthSavings == nil || *res.AtFullPayoff.AfterTaxNetWorthSavings != res.AtFullPayoff.NetWorthSavings {
				t.Fatalf("atFullPayoff after-tax %v != pre-tax %v", res.AtFullPayoff.AfterTaxNetWorthSavings, res.AtFullPayoff.NetWorthSavings)
			}
		})
	}

	// 3. Independently derived $300k and $1M (75% pro-rated $750k cap) cases at 24%/35%,
	// rolled-in above cap, points amortization + old-points credit, and 15y no-reversal.
	type taxCase struct {
		name           string
		mutate         func(*planning.MortgageRefinanceRequest)
		wantATBreak    *int
		wantATRev      *int
		wantHorizonAT  string
		wantOldAT      string
		wantFullAT     string
		wantHorizonPre string
	}
	cases := []taxCase{
		{
			name: "300k 24% upfront month 26 before crossing",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.HorizonMonths = 26
				q.FederalTax = &planning.MortgageRefinanceFederalTax{MarginalRateBps: 2400, Itemizing: true}
			},
			wantATBreak:   intPtr(27),
			wantATRev:     intPtr(235),
			wantHorizonAT: "-147.74",
			wantOldAT:     "-11797.58",
			wantFullAT:    "-37273.51",
		},
		{
			name: "300k 24% upfront month 27 at crossing",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.HorizonMonths = 27
				q.FederalTax = &planning.MortgageRefinanceFederalTax{MarginalRateBps: 2400, Itemizing: true}
			},
			wantATBreak:   intPtr(27),
			wantATRev:     intPtr(235),
			wantHorizonAT: "62.33",
			wantOldAT:     "-11797.58",
			wantFullAT:    "-37273.51",
		},
		{
			name: "300k 24% upfront horizon 60",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.FederalTax = &planning.MortgageRefinanceFederalTax{MarginalRateBps: 2400, Itemizing: true}
			},
			wantATBreak:    intPtr(27),
			wantATRev:      intPtr(235),
			wantHorizonAT:  "6277.96",
			wantOldAT:      "-11797.58",
			wantFullAT:     "-37273.51",
			wantHorizonPre: "10102.58",
		},
		{
			name: "300k 35% upfront horizon 60",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.FederalTax = &planning.MortgageRefinanceFederalTax{MarginalRateBps: 3500, Itemizing: true}
			},
			wantATBreak:   intPtr(32),
			wantATRev:     intPtr(233),
			wantHorizonAT: "4525.01",
			wantOldAT:     "-10852.32",
			wantFullAT:    "-32602.35",
		},
		{
			name: "1M 24% upfront default 750k cap (75% pro-rated)",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.CurrentBalance = usdPtr(t, "1000000.00")
				q.FederalTax = &planning.MortgageRefinanceFederalTax{MarginalRateBps: 2400, Itemizing: true}
			},
			wantATBreak:    intPtr(8),
			wantATRev:      intPtr(247),
			wantHorizonAT:  "38053.74",
			wantOldAT:      "-27310.53",
			wantFullAT:     "-119101.42",
			wantHorizonPre: "47675.29",
		},
		{
			name: "1M 35% upfront default 750k cap (75% pro-rated)",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.CurrentBalance = usdPtr(t, "1000000.00")
				q.FederalTax = &planning.MortgageRefinanceFederalTax{MarginalRateBps: 3500, Itemizing: true}
			},
			wantATBreak:   intPtr(8),
			wantATRev:     intPtr(247),
			wantHorizonAT: "33643.86",
			wantOldAT:     "-25068.11",
			wantFullAT:    "-107588.16",
		},
		{
			name: "1M 35% upfront explicit 1M grandfathered cap (100% deductible)",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.CurrentBalance = usdPtr(t, "1000000.00")
				q.FederalTax = &planning.MortgageRefinanceFederalTax{
					MarginalRateBps:      3500,
					Itemizing:            true,
					AcquisitionDebtLimit: usdPtr(t, "1000000.00"),
				}
			},
			wantATBreak:   intPtr(10),
			wantATRev:     intPtr(246),
			wantHorizonAT: "28947.27",
			wantOldAT:     "-22775.34",
			wantFullAT:    "-95493.81",
		},
		{
			name: "1M 24% rolled_in (750k/1.006M refi cap)",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.CurrentBalance = usdPtr(t, "1000000.00")
				q.ClosingCostMode = "rolled_in"
				q.FederalTax = &planning.MortgageRefinanceFederalTax{MarginalRateBps: 2400, Itemizing: true}
			},
			wantATBreak:   intPtr(8),
			wantATRev:     intPtr(243),
			wantHorizonAT: "36387.13",
			wantOldAT:     "-33244.46",
			wantFullAT:    "-125708.54",
		},
		{
			name: "300k 24% points=$3600 + oldPoints=$2640 at month 0",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.DiscountPoints = usdPtr(t, "3600.00")
				q.HorizonMonths = 0
				q.FederalTax = &planning.MortgageRefinanceFederalTax{
					MarginalRateBps:      2400,
					Itemizing:            true,
					UnamortizedOldPoints: usdPtr(t, "2640.00"),
				}
			},
			wantATBreak:    intPtr(37),
			wantATRev:      intPtr(229),
			wantHorizonAT:  "-7966.40",
			wantOldAT:      "-13939.98",
			wantFullAT:     "-39249.51",
			wantHorizonPre: "-8600.00",
		},
		{
			name: "300k 24% points=$3600 + oldPoints=$2640 at month 60",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.DiscountPoints = usdPtr(t, "3600.00")
				q.FederalTax = &planning.MortgageRefinanceFederalTax{
					MarginalRateBps:      2400,
					Itemizing:            true,
					UnamortizedOldPoints: usdPtr(t, "2640.00"),
				}
			},
			wantATBreak:   intPtr(37),
			wantATRev:     intPtr(229),
			wantHorizonAT: "4271.56",
			wantOldAT:     "-13939.98",
			wantFullAT:    "-39249.51",
		},
		{
			name: "300k 24% 15y shorter term has null afterTaxReversalMonth",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.NewAnnualRate = 0.0525
				q.NewTermMonths = 180
				q.FederalTax = &planning.MortgageRefinanceFederalTax{MarginalRateBps: 2400, Itemizing: true}
			},
			wantATBreak:   intPtr(18),
			wantATRev:     nil,
			wantHorizonAT: "16850.19",
			wantOldAT:     "111810.88",
			wantFullAT:    "111810.88",
		},
		{
			name: "identity refi with oldPoints=$2400 accelerates credit at m0 and conserves at payoff",
			mutate: func(q *planning.MortgageRefinanceRequest) {
				q.NewAnnualRate = 0.07
				q.NewTermMonths = 264
				q.ClosingCosts = usd(t, "0.00")
				q.DiscountPoints = usdPtr(t, "0.00")
				q.FederalTax = &planning.MortgageRefinanceFederalTax{
					MarginalRateBps:      2400,
					Itemizing:            true,
					UnamortizedOldPoints: usdPtr(t, "2400.00"),
				}
			},
			wantATBreak:   intPtr(1),
			wantATRev:     nil,
			wantHorizonAT: "445.09",
			wantOldAT:     "0.00",
			wantFullAT:    "0.00",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := baseInlineRefinanceRequest(t)
			tc.mutate(&req)
			res, err := planning.CompareMortgageRefinance(ctx, req)
			if err != nil {
				t.Fatalf("CompareMortgageRefinance: %v", err)
			}
			if res.Status != "complete" {
				t.Fatalf("status: got %q, want complete", res.Status)
			}
			assertIntPtr(t, "afterTaxBreakEvenMonth", res.AfterTaxBreakEvenMonth, tc.wantATBreak)
			assertIntPtr(t, "afterTaxReversalMonth", res.AfterTaxReversalMonth, tc.wantATRev)
			if res.AtHorizon.AfterTaxNetWorthSavings == nil || res.AtHorizon.AfterTaxNetWorthSavings.String() != tc.wantHorizonAT {
				t.Fatalf("atHorizon.afterTaxNetWorthSavings: got %v, want %s", res.AtHorizon.AfterTaxNetWorthSavings, tc.wantHorizonAT)
			}
			if res.AtOldPayoff.AfterTaxNetWorthSavings == nil || res.AtOldPayoff.AfterTaxNetWorthSavings.String() != tc.wantOldAT {
				t.Fatalf("atOldPayoff.afterTaxNetWorthSavings: got %v, want %s", res.AtOldPayoff.AfterTaxNetWorthSavings, tc.wantOldAT)
			}
			if res.AtFullPayoff.AfterTaxNetWorthSavings == nil || res.AtFullPayoff.AfterTaxNetWorthSavings.String() != tc.wantFullAT {
				t.Fatalf("atFullPayoff.afterTaxNetWorthSavings: got %v, want %s", res.AtFullPayoff.AfterTaxNetWorthSavings, tc.wantFullAT)
			}
			if tc.wantHorizonPre != "" && res.AtHorizon.NetWorthSavings.String() != tc.wantHorizonPre {
				t.Fatalf("atHorizon.netWorthSavings: got %s, want %s", res.AtHorizon.NetWorthSavings, tc.wantHorizonPre)
			}
		})
	}

	// 4. Non-deductible PMI drop shifts after-tax savings by exact full PMI amount ($6,480.00).
	pmiReq := baseInlineRefinanceRequest(t)
	pmiReq.CurrentPMI = &planning.MortgagePMIQuote{Monthly: usd(t, "180.00"), Months: 36}
	pmiReq.FederalTax = &planning.MortgageRefinanceFederalTax{MarginalRateBps: 2400, Itemizing: true}
	pmiRes, err := planning.CompareMortgageRefinance(ctx, pmiReq)
	if err != nil {
		t.Fatalf("PMI + federalTax: %v", err)
	}
	// $6,277.96 + $6,480.00 = $12,757.96
	if pmiRes.AtHorizon.AfterTaxNetWorthSavings.String() != "12757.96" {
		t.Fatalf("PMI drop after-tax atHorizon: got %s, want 12757.96", pmiRes.AtHorizon.AfterTaxNetWorthSavings)
	}

	// 5. Explicit JSON null for afterTaxBreakEvenMonth and afterTaxReversalMonth when never reached.
	neverReq := baseInlineRefinanceRequest(t)
	neverReq.CurrentBalance = usdPtr(t, "10.07")
	neverReq.CurrentAnnualRate = new(0.0)
	neverReq.CurrentRemainingMonths = new(2)
	neverReq.NewAnnualRate = 0
	neverReq.NewTermMonths = 2
	neverReq.ClosingCosts = usd(t, "0.01")
	neverReq.DiscountPoints = usdPtr(t, "0.00")
	neverReq.HorizonMonths = 2
	neverReq.FederalTax = &planning.MortgageRefinanceFederalTax{MarginalRateBps: 2400, Itemizing: true}
	neverRes, err := planning.CompareMortgageRefinance(ctx, neverReq)
	if err != nil {
		t.Fatalf("never-breaks-even federalTax: %v", err)
	}
	assertIntPtr(t, "afterTaxBreakEvenMonth", neverRes.AfterTaxBreakEvenMonth, nil)
	assertIntPtr(t, "afterTaxReversalMonth", neverRes.AfterTaxReversalMonth, nil)
	neverRaw, err := json.Marshal(neverRes)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(neverRaw), `"afterTaxBreakEvenMonth":null`) || !strings.Contains(string(neverRaw), `"afterTaxReversalMonth":null`) {
		t.Fatalf("expected explicit JSON null after-tax crossing months: %s", neverRaw)
	}

	// 6. Validation errors and RFC 6901 pointers for federalTax.
	badTax := []struct {
		name    string
		mutate  func(*planning.MortgageRefinanceRequest)
		pointer string
	}{
		{"negative marginalRateBps", func(q *planning.MortgageRefinanceRequest) {
			q.FederalTax = &planning.MortgageRefinanceFederalTax{MarginalRateBps: -1, Itemizing: true}
		}, "/federalTax/marginalRateBps"},
		{"marginalRateBps > 10000", func(q *planning.MortgageRefinanceRequest) {
			q.FederalTax = &planning.MortgageRefinanceFederalTax{MarginalRateBps: 10001, Itemizing: true}
		}, "/federalTax/marginalRateBps"},
		{"negative acquisitionDebtLimit", func(q *planning.MortgageRefinanceRequest) {
			q.FederalTax = &planning.MortgageRefinanceFederalTax{MarginalRateBps: 2400, Itemizing: true, AcquisitionDebtLimit: usdPtr(t, "-0.01")}
		}, "/federalTax/acquisitionDebtLimit"},
		{"negative unamortizedOldPoints", func(q *planning.MortgageRefinanceRequest) {
			q.FederalTax = &planning.MortgageRefinanceFederalTax{MarginalRateBps: 2400, Itemizing: true, UnamortizedOldPoints: usdPtr(t, "-0.01")}
		}, "/federalTax/unamortizedOldPoints"},
	}
	for _, tc := range badTax {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			req := baseInlineRefinanceRequest(t)
			tc.mutate(&req)
			_, err := planning.CompareMortgageRefinance(ctx, req)
			if err == nil {
				t.Fatalf("expected invalid_input error for %s", tc.name)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.pointer {
				t.Fatalf("expected pointer %q, got ok=%v ptr=%q err=%v", tc.pointer, ok, ptr, err)
			}
		})
	}

	badTaxJSON := []struct {
		name    string
		payload string
		pointer string
	}{
		{"missing marginalRateBps", `{"asOf":"2026-01-31","currentBalance":{"currency":"USD","amount":"300000.00"},"currentAnnualRate":0.07,"currentRemainingMonths":264,"newAnnualRate":0.0575,"newTermMonths":360,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"5000.00"},"horizonMonths":60,"federalTax":{"itemizing":true}}`, "/federalTax/marginalRateBps"},
		{"missing itemizing", `{"asOf":"2026-01-31","currentBalance":{"currency":"USD","amount":"300000.00"},"currentAnnualRate":0.07,"currentRemainingMonths":264,"newAnnualRate":0.0575,"newTermMonths":360,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"5000.00"},"horizonMonths":60,"federalTax":{"marginalRateBps":2400}}`, "/federalTax/itemizing"},
		{"null federalTax", `{"asOf":"2026-01-31","currentBalance":{"currency":"USD","amount":"300000.00"},"currentAnnualRate":0.07,"currentRemainingMonths":264,"newAnnualRate":0.0575,"newTermMonths":360,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"5000.00"},"horizonMonths":60,"federalTax":null}`, "/federalTax"},
		{"unknown federalTax field", `{"asOf":"2026-01-31","currentBalance":{"currency":"USD","amount":"300000.00"},"currentAnnualRate":0.07,"currentRemainingMonths":264,"newAnnualRate":0.0575,"newTermMonths":360,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"5000.00"},"horizonMonths":60,"federalTax":{"marginalRateBps":2400,"itemizing":true,"stateRateBps":500}}`, "/federalTax/stateRateBps"},
	}
	for _, tc := range badTaxJSON {
		t.Run("json/"+tc.name, func(t *testing.T) {
			var q planning.MortgageRefinanceRequest
			err := json.Unmarshal([]byte(tc.payload), &q)
			if err == nil {
				t.Fatalf("expected JSON unmarshal error for %s", tc.name)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.pointer {
				t.Fatalf("expected pointer %q, got ok=%v ptr=%q err=%v", tc.pointer, ok, ptr, err)
			}
		})
	}
}

func TestMortgageRefinanceSavedDefaultsAndOverrides(t *testing.T) {
	ctx := t.Context()

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "refi-defaults.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// Save mortgage with contractual defaults: 7.00%, 264m, $180.00/36m PMI (P&I derived).
			savedLoan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:                 "birch-full",
				Date:               "2026-01-01",
				Principal:          usd(t, "300000.00"),
				DefaultAPR:         new(0.07),
				OriginalTermMonths: new(264),
				PMI:                &planning.MortgagePMIQuote{Monthly: usd(t, "180.00"), Months: 36},
			})
			if err != nil {
				t.Fatal(err)
			}
			if savedLoan.DefaultAPR == nil || *savedLoan.DefaultAPR != 0.07 ||
				savedLoan.OriginalTermMonths == nil || *savedLoan.OriginalTermMonths != 264 ||
				savedLoan.PMI == nil || savedLoan.PMI.Monthly.String() != "180.00" || savedLoan.PMI.Months != 36 {
				t.Fatalf("saved mortgage defaults not echoed: %+v", savedLoan)
			}

			// 1. Default fallback: omit currentAnnualRate, currentRemainingMonths, and currentPMI.
			// Must match AC1 Quote 4 (drop $180/mo PMI for 36m).
			resInherited, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:            "2026-01-31",
				LoanID:          "birch-full",
				NewAnnualRate:   0.0575,
				NewTermMonths:   360,
				ClosingCostMode: "upfront_cash",
				ClosingCosts:    usd(t, "5000.00"),
				DiscountPoints:  usdPtr(t, "1000.00"),
				NewPMI:          zeroPMI(),
				HorizonMonths:   60,
			})
			if err != nil {
				t.Fatal(err)
			}
			if resInherited.Status != "complete" ||
				resInherited.Keep.MonthlyPI.String() != "2230.27" ||
				resInherited.Keep.TotalPMI.String() != "6480.00" ||
				resInherited.AtHorizon.NetWorthSavings.String() != "16582.58" ||
				*resInherited.CashFlowBreakEvenMonth != 10 ||
				*resInherited.NetWorthBreakEvenMonth != 13 ||
				*resInherited.NetWorthReversalMonth != 252 {
				t.Fatalf("inherited refinance defaults mismatch: %+v", resInherited)
			}

			// 1b. Inherit saved monthlyPI alongside defaultApr, originalTermMonths, and pmi (exact parity with inline currentMonthlyPI).
			savedWithPI, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:                 "birch-pi",
				Date:               "2026-01-01",
				Principal:          usd(t, "100.00"),
				DefaultAPR:         new(0.0),
				OriginalTermMonths: new(4),
				MonthlyPI:          usdPtr(t, "50.00"),
				PMI:                &planning.MortgagePMIQuote{Monthly: usd(t, "10.00"), Months: 3},
			})
			if err != nil || savedWithPI.MonthlyPI == nil || savedWithPI.MonthlyPI.String() != "50.00" {
				t.Fatalf("saved loan with monthlyPI failed: %+v (%v)", savedWithPI, err)
			}
			resInheritedPI, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:            "2026-01-31",
				LoanID:          "birch-pi",
				NewAnnualRate:   0,
				NewTermMonths:   4,
				ClosingCostMode: "upfront_cash",
				ClosingCosts:    usd(t, "0.00"),
				NewPMI:          zeroPMI(),
				HorizonMonths:   4,
			})
			if err != nil {
				t.Fatal(err)
			}
			if resInheritedPI.Status != "complete" || resInheritedPI.Keep.MonthlyPI.String() != "50.00" || resInheritedPI.Keep.PayoffMonth != 2 || resInheritedPI.Keep.TotalPMI.String() != "20.00" {
				t.Fatalf("inherited monthlyPI/pmi mismatch: %+v", resInheritedPI)
			}

			// 2. Request override precedence: override currentPMI to zero ($0/0m) -> matches AC1 Quote 1 (+$10,102.58 at month 60).
			resOverridePMI, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:            "2026-01-31",
				LoanID:          "birch-full",
				NewAnnualRate:   0.0575,
				NewTermMonths:   360,
				ClosingCostMode: "upfront_cash",
				ClosingCosts:    usd(t, "5000.00"),
				DiscountPoints:  usdPtr(t, "1000.00"),
				CurrentPMI:      zeroPMI(),
				NewPMI:          zeroPMI(),
				HorizonMonths:   60,
			})
			if err != nil {
				t.Fatal(err)
			}
			if resOverridePMI.Status != "complete" ||
				resOverridePMI.Keep.TotalPMI.Cents() != 0 ||
				resOverridePMI.AtHorizon.NetWorthSavings.String() != "10102.58" ||
				*resOverridePMI.CashFlowBreakEvenMonth != 13 ||
				*resOverridePMI.NetWorthBreakEvenMonth != 21 ||
				*resOverridePMI.NetWorthReversalMonth != 239 {
				t.Fatalf("override currentPMI mismatch: %+v", resOverridePMI)
			}

			// Override currentAnnualRate to 0%, currentRemainingMonths to 4, currentMonthlyPI to $50, currentPMI to $0/0m
			// on a $100 loan saved with 7% / 360m / $180 PMI.
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:                 "small-override",
				Date:               "2026-01-01",
				Principal:          usd(t, "100.00"),
				DefaultAPR:         new(0.07),
				OriginalTermMonths: new(360),
				MonthlyPI:          usdPtr(t, "25.00"),
				PMI:                &planning.MortgagePMIQuote{Monthly: usd(t, "180.00"), Months: 36},
			}); err != nil {
				t.Fatal(err)
			}
			resZeroRateOverride, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:                   "2026-01-31",
				LoanID:                 "small-override",
				CurrentAnnualRate:      new(0.0),
				CurrentRemainingMonths: new(4),
				CurrentMonthlyPI:       usdPtr(t, "50.00"),
				NewAnnualRate:          0,
				NewTermMonths:          4,
				ClosingCostMode:        "upfront_cash",
				ClosingCosts:           usd(t, "0.00"),
				CurrentPMI:             zeroPMI(),
				NewPMI:                 zeroPMI(),
				HorizonMonths:          4,
			})
			if err != nil {
				t.Fatal(err)
			}
			if resZeroRateOverride.Status != "complete" || resZeroRateOverride.Keep.PayoffMonth != 2 || resZeroRateOverride.Keep.TotalInterest.Cents() != 0 || resZeroRateOverride.Keep.TotalPMI.Cents() != 0 {
				t.Fatalf("explicit zero rate/PMI override mismatch: %+v", resZeroRateOverride)
			}

			// Saved PMI (36m) exceeding overridden currentRemainingMonths (24m) returns invalid_input at /currentPMI/months.
			if _, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:                   "2026-01-31",
				LoanID:                 "birch-full",
				CurrentRemainingMonths: new(24),
				NewAnnualRate:          0.0575,
				NewTermMonths:          360,
				ClosingCostMode:        "upfront_cash",
				ClosingCosts:           usd(t, "5000.00"),
				NewPMI:                 zeroPMI(),
				HorizonMonths:          24,
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput when saved PMI exceeds overridden term, got %v", err)
			} else if ptr, _ := planning.InputPointer(err); ptr != "/currentPMI/months" {
				t.Fatalf("pointer = %q, want /currentPMI/months", ptr)
			}

			// 3. Missing-term rejections on bare saved loan.
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:        "bare-mortgage",
				Date:      "2026-01-01",
				Principal: usd(t, "200000.00"),
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:                   "2026-01-31",
				LoanID:                 "bare-mortgage",
				CurrentRemainingMonths: new(240),
				NewAnnualRate:          0.055,
				NewTermMonths:          240,
				ClosingCostMode:        "upfront_cash",
				ClosingCosts:           usd(t, "4000.00"),
				CurrentPMI:             zeroPMI(),
				NewPMI:                 zeroPMI(),
				HorizonMonths:          60,
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for missing defaultApr/currentAnnualRate, got %v", err)
			} else if ptr, _ := planning.InputPointer(err); ptr != "/currentAnnualRate" {
				t.Fatalf("pointer = %q, want /currentAnnualRate", ptr)
			}

			if _, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:              "2026-01-31",
				LoanID:            "bare-mortgage",
				CurrentAnnualRate: new(0.065),
				NewAnnualRate:     0.055,
				NewTermMonths:     240,
				ClosingCostMode:   "upfront_cash",
				ClosingCosts:      usd(t, "4000.00"),
				CurrentPMI:        zeroPMI(),
				NewPMI:            zeroPMI(),
				HorizonMonths:     60,
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for missing originalTermMonths/currentRemainingMonths, got %v", err)
			} else if ptr, _ := planning.InputPointer(err); ptr != "/currentRemainingMonths" {
				t.Fatalf("pointer = %q, want /currentRemainingMonths", ptr)
			}

			// Missing PMI on both loan and request still returns insufficient_input (not invalid_input).
			resMissingPMI, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:                   "2026-01-31",
				LoanID:                 "bare-mortgage",
				CurrentAnnualRate:      new(0.065),
				CurrentRemainingMonths: new(240),
				NewAnnualRate:          0.055,
				NewTermMonths:          240,
				ClosingCostMode:        "upfront_cash",
				ClosingCosts:           usd(t, "4000.00"),
				NewPMI:                 zeroPMI(),
				HorizonMonths:          60,
			})
			if err != nil {
				t.Fatal(err)
			}
			if resMissingPMI.Status != "insufficient_input" || !slices.Equal(resMissingPMI.Missing, []string{"/currentPMI"}) {
				t.Fatalf("expected insufficient_input [/currentPMI], got %+v", resMissingPMI)
			}
		})
	}
}

func TestMortgageRefinanceSeasonedLoanElapsedDefaults(t *testing.T) {
	ctx := t.Context()

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "refi-seasoned.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// 1. 360-month mortgage opened 2020-01-01 with $1,995.91 P&I and 36m PMI, evaluated 5 years later (2025-01-01).
			// Record reviewed principal paydown of $20,000.00 so remaining principal is $280,000.00.
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:                 "seasoned-360",
				Date:               "2020-01-01",
				Principal:          usd(t, "300000.00"),
				DefaultAPR:         new(0.07),
				OriginalTermMonths: new(360),
				MonthlyPI:          usdPtr(t, "1995.91"),
				PMI:                &planning.MortgagePMIQuote{Monthly: usd(t, "180.00"), Months: 36},
			}); err != nil {
				t.Fatal(err)
			}
			pay1, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				Destination: "checking",
				ID:          "seasoned-pay-1",
				Date:        "2024-12-15",
				Payee:       "Mortgage Servicer",
				Amount:      usd(t, "-20000.00"),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				LoanID:      "seasoned-360",
				Destination: "checking",
				FITID:       pay1.FITID,
				Revision:    pay1.Revision,
				Principal:   usd(t, "20000.00"),
				Interest:    usd(t, "0.00"),
			}); err != nil {
				t.Fatal(err)
			}

			// Elapsed = 60 months -> remaining term = 300, saved 36m PMI expired (dropped to $0/0m).
			resSeasoned, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:            "2025-01-01",
				LoanID:          "seasoned-360",
				NewAnnualRate:   0.0575,
				NewTermMonths:   360,
				ClosingCostMode: "upfront_cash",
				ClosingCosts:    usd(t, "6000.00"),
				NewPMI:          zeroPMI(),
				HorizonMonths:   60,
			})
			if err != nil {
				t.Fatal(err)
			}
			inlineSeasoned, err := planning.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:                   "2025-01-01",
				CurrentBalance:         usdPtr(t, "280000.00"),
				CurrentAnnualRate:      new(0.07),
				CurrentRemainingMonths: new(300),
				CurrentMonthlyPI:       usdPtr(t, "1995.91"),
				NewAnnualRate:          0.0575,
				NewTermMonths:          360,
				ClosingCostMode:        "upfront_cash",
				ClosingCosts:           usd(t, "6000.00"),
				CurrentPMI:             zeroPMI(),
				NewPMI:                 zeroPMI(),
				HorizonMonths:          60,
			})
			if err != nil {
				t.Fatal(err)
			}
			if resSeasoned.Status != "complete" || resSeasoned.Keep.TotalPMI.Cents() != 0 {
				t.Fatalf("expected complete seasoned comparison with expired PMI dropped to $0, got %+v", resSeasoned)
			}
			wantSeasoned := inlineSeasoned
			wantSeasoned.RecordedPrincipal = planning.KnownBalance(usd(t, "280000.00"))
			if *resSeasoned.Keep != *wantSeasoned.Keep || *resSeasoned.Refinance != *wantSeasoned.Refinance ||
				*resSeasoned.AtHorizon != *wantSeasoned.AtHorizon || *resSeasoned.AtOldPayoff != *wantSeasoned.AtOldPayoff ||
				*resSeasoned.AtFullPayoff != *wantSeasoned.AtFullPayoff {
				t.Fatalf("seasoned elapsed-adjusted comparison mismatch vs inline 300m/$0 PMI:\ngot=%+v\nwant=%+v", resSeasoned, wantSeasoned)
			}
			assertIntPtr(t, "seasoned cf", resSeasoned.CashFlowBreakEvenMonth, wantSeasoned.CashFlowBreakEvenMonth)
			assertIntPtr(t, "seasoned nw", resSeasoned.NetWorthBreakEvenMonth, wantSeasoned.NetWorthBreakEvenMonth)
			assertIntPtr(t, "seasoned rev", resSeasoned.NetWorthReversalMonth, wantSeasoned.NetWorthReversalMonth)

			// Verify unadjusted 360m / 36m PMI would have produced different totals (negative distinction check).
			inlineUnadjusted, err := planning.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:                   "2025-01-01",
				CurrentBalance:         usdPtr(t, "280000.00"),
				CurrentAnnualRate:      new(0.07),
				CurrentRemainingMonths: new(360),
				CurrentMonthlyPI:       usdPtr(t, "1995.91"),
				NewAnnualRate:          0.0575,
				NewTermMonths:          360,
				ClosingCostMode:        "upfront_cash",
				ClosingCosts:           usd(t, "6000.00"),
				CurrentPMI:             &planning.MortgagePMIQuote{Monthly: usd(t, "180.00"), Months: 36},
				NewPMI:                 zeroPMI(),
				HorizonMonths:          60,
			})
			if err != nil {
				t.Fatal(err)
			}
			if resSeasoned.AtHorizon.NetWorthSavings == inlineUnadjusted.AtHorizon.NetWorthSavings {
				t.Fatalf("expected elapsed-adjusted savings (%s) to differ from unadjusted 360m/36m PMI", resSeasoned.AtHorizon.NetWorthSavings)
			}

			// 2. Seasoned loan with partially remaining PMI (84m from 2020-01-01 -> 24m remaining at 2025-01-01)
			// and derived P&I over the remaining 300 months (no monthlyPI stored).
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:                 "seasoned-pmi-partial",
				Date:               "2020-01-01",
				Principal:          usd(t, "300000.00"),
				DefaultAPR:         new(0.07),
				OriginalTermMonths: new(360),
				PMI:                &planning.MortgagePMIQuote{Monthly: usd(t, "180.00"), Months: 84},
			}); err != nil {
				t.Fatal(err)
			}
			pay2, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				Destination: "checking",
				ID:          "seasoned-pay-2",
				Date:        "2024-12-15",
				Payee:       "Mortgage Servicer",
				Amount:      usd(t, "-20000.00"),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				LoanID:      "seasoned-pmi-partial",
				Destination: "checking",
				FITID:       pay2.FITID,
				Revision:    pay2.Revision,
				Principal:   usd(t, "20000.00"),
				Interest:    usd(t, "0.00"),
			}); err != nil {
				t.Fatal(err)
			}
			resPartialPMI, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:            "2025-01-01",
				LoanID:          "seasoned-pmi-partial",
				NewAnnualRate:   0.0575,
				NewTermMonths:   360,
				ClosingCostMode: "upfront_cash",
				ClosingCosts:    usd(t, "6000.00"),
				NewPMI:          zeroPMI(),
				HorizonMonths:   60,
			})
			if err != nil {
				t.Fatal(err)
			}
			inlinePartialPMI, err := planning.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:                   "2025-01-01",
				CurrentBalance:         usdPtr(t, "280000.00"),
				CurrentAnnualRate:      new(0.07),
				CurrentRemainingMonths: new(300),
				NewAnnualRate:          0.0575,
				NewTermMonths:          360,
				ClosingCostMode:        "upfront_cash",
				ClosingCosts:           usd(t, "6000.00"),
				CurrentPMI:             &planning.MortgagePMIQuote{Monthly: usd(t, "180.00"), Months: 24},
				NewPMI:                 zeroPMI(),
				HorizonMonths:          60,
			})
			if err != nil {
				t.Fatal(err)
			}
			if resPartialPMI.Status != "complete" ||
				resPartialPMI.Keep.PayoffMonth != 300 ||
				resPartialPMI.Keep.TotalPMI.String() != "4320.00" ||
				*resPartialPMI.Keep != *inlinePartialPMI.Keep ||
				*resPartialPMI.AtHorizon != *inlinePartialPMI.AtHorizon {
				t.Fatalf("partial seasoned PMI mismatch:\ngot=%+v\nwant=%+v", resPartialPMI, inlinePartialPMI)
			}

			// Verify household-opportunity-brief inherits the same elapsed-adjusted defaults.
			brief, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf: "2025-01-01",
				MortgageRefinance: &planning.MortgageRefinanceBriefInput{
					LoanID:          "seasoned-pmi-partial",
					NewAnnualRate:   0.0575,
					NewTermMonths:   360,
					ClosingCostMode: "upfront_cash",
					ClosingCosts:    usd(t, "6000.00"),
					NewPMI:          zeroPMI(),
					HorizonMonths:   60,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			foundRefi := false
			for _, item := range brief.Opportunities {
				if item.Section == "mortgage_refinance" {
					foundRefi = true
					val, ok := item.Metric.Value.Value()
					if !ok || val != resPartialPMI.AtHorizon.NetWorthSavings {
						t.Fatalf("opportunity-brief seasoned refinance metric = %+v, want %s", item.Metric, resPartialPMI.AtHorizon.NetWorthSavings)
					}
				}
			}
			if !foundRefi {
				t.Fatalf("expected mortgage_refinance opportunity item for seasoned loan, got sections=%+v opportunities=%+v", brief.Sections, brief.Opportunities)
			}

			// 3. Loan at or past original maturity (elapsed >= originalTermMonths) rejects omitted currentRemainingMonths
			// with invalid_input at /currentRemainingMonths, while explicit currentRemainingMonths override succeeds.
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:                 "seasoned-expired",
				Date:               "2020-01-01",
				Principal:          usd(t, "100000.00"),
				DefaultAPR:         new(0.06),
				OriginalTermMonths: new(60),
				PMI:                &planning.MortgagePMIQuote{Monthly: usd(t, "100.00"), Months: 36},
			}); err != nil {
				t.Fatal(err)
			}
			for _, asOf := range []string{"2025-01-01", "2025-06-01"} {
				if _, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
					AsOf:            asOf,
					LoanID:          "seasoned-expired",
					NewAnnualRate:   0.05,
					NewTermMonths:   60,
					ClosingCostMode: "upfront_cash",
					ClosingCosts:    usd(t, "2000.00"),
					NewPMI:          zeroPMI(),
					HorizonMonths:   24,
				}); !errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("asOf=%s: expected ErrInvalidInput when elapsed >= originalTermMonths, got %v", asOf, err)
				} else if ptr, _ := planning.InputPointer(err); ptr != "/currentRemainingMonths" {
					t.Fatalf("asOf=%s: pointer = %q, want /currentRemainingMonths", asOf, ptr)
				}
			}
			// Explicit currentRemainingMonths override succeeds even past originalTermMonths, with expired PMI dropped to $0/0m.
			resOverridePastTerm, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:                   "2025-01-01",
				LoanID:                 "seasoned-expired",
				CurrentRemainingMonths: new(24),
				NewAnnualRate:          0.05,
				NewTermMonths:          24,
				ClosingCostMode:        "upfront_cash",
				ClosingCosts:           usd(t, "1000.00"),
				NewPMI:                 zeroPMI(),
				HorizonMonths:          24,
			})
			if err != nil {
				t.Fatal(err)
			}
			if resOverridePastTerm.Status != "complete" || resOverridePastTerm.Keep.PayoffMonth != 24 || resOverridePastTerm.Keep.TotalPMI.Cents() != 0 {
				t.Fatalf("expected explicit term override past maturity to succeed with dropped PMI, got %+v", resOverridePastTerm)
			}

			// Explicit currentPMI exceeding derived elapsed-adjusted remaining term (60 - 48 = 12m at 2024-01-01) fails at /currentPMI/months.
			if _, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
				AsOf:            "2024-01-01",
				LoanID:          "seasoned-expired",
				NewAnnualRate:   0.05,
				NewTermMonths:   24,
				ClosingCostMode: "upfront_cash",
				ClosingCosts:    usd(t, "1000.00"),
				CurrentPMI:      &planning.MortgagePMIQuote{Monthly: usd(t, "100.00"), Months: 18},
				NewPMI:          zeroPMI(),
				HorizonMonths:   12,
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput when explicit currentPMI exceeds elapsed-adjusted remaining term, got %v", err)
			} else if ptr, _ := planning.InputPointer(err); ptr != "/currentPMI/months" {
				t.Fatalf("pointer = %q, want /currentPMI/months", ptr)
			}
		})
	}
}
