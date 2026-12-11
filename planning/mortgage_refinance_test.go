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
		CurrentAnnualRate:      0.07,
		CurrentRemainingMonths: 264,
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
		CurrentAnnualRate:      0,
		CurrentRemainingMonths: 2,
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
		CurrentAnnualRate:      0.06,
		CurrentRemainingMonths: 1,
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
		CurrentAnnualRate:      0,
		CurrentRemainingMonths: 4,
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
	reqTiny.CurrentRemainingMonths = 3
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
		cedarRev := ""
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
		cedarReq.CurrentRemainingMonths = 12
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
		{"negative rate", func(q *planning.MortgageRefinanceRequest) { q.CurrentAnnualRate = -0.01 }, "/currentAnnualRate"},
		{"negative term", func(q *planning.MortgageRefinanceRequest) { q.NewTermMonths = -12 }, "/newTermMonths"},
		{"term > 600", func(q *planning.MortgageRefinanceRequest) { q.CurrentRemainingMonths = 601 }, "/currentRemainingMonths"},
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
			CurrentAnnualRate:      0,
			CurrentRemainingMonths: 2,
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
				CurrentAnnualRate:      0,
				CurrentRemainingMonths: 12,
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
			h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "refi-npv.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			runParity(t, h)
		})
	})
}
