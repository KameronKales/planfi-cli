package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func dviUSD(t *testing.T, s string) planning.USD {
	t.Helper()
	v, err := planning.ParseUSD(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestCompareDebtVsInvestIndependentCases(t *testing.T) {
	ctx := t.Context()

	// Case 1: High-APR card + low-APR auto (AC1 pair), 7% return, 15% LTCG -> pay_debt_first wins by $2,058.58.
	rep1, err := planning.CompareDebtVsInvest(ctx, planning.CompareDebtVsInvestRequest{
		AsOf:                    "2026-01-31",
		ExtraMonthlyPayment:     dviUSD(t, "200.00"),
		ExpectedAnnualReturnBps: 700,
		CapitalGainsTaxRateBps:  1500,
		InlineLoans: []planning.InlineDebtVsInvestLoan{
			{ID: "card-high", Balance: dviUSD(t, "5000.00"), APR: 0.24, MinPayment: dviUSD(t, "150.00")},
			{ID: "auto-small", Balance: dviUSD(t, "2000.00"), APR: 0.06, MinPayment: dviUSD(t, "100.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep1.Status != planning.DebtVsInvestComplete ||
		rep1.MonthlyBudget.String() != "450.00" ||
		*rep1.HorizonMonths != 56 ||
		*rep1.HorizonMonth != "2030-09" ||
		*rep1.Winner != planning.DebtVsInvestWinnerPayDebtFirst ||
		rep1.NetWorthDelta.String() != "2058.58" ||
		rep1.PayDebtFirst.MonthsToDebtFree != 18 ||
		rep1.PayDebtFirst.DebtFreeMonth != "2027-07" ||
		rep1.PayDebtFirst.TotalInterestPaid.String() != "1056.26" ||
		rep1.PayDebtFirst.TotalInvested.String() != "17143.74" ||
		rep1.PayDebtFirst.EndingInvestmentGross.String() != "19135.95" ||
		rep1.PayDebtFirst.EndingUnrealizedGain.String() != "1992.21" ||
		rep1.PayDebtFirst.CapitalGainsTax.String() != "298.83" ||
		rep1.PayDebtFirst.EndingInvestmentAfterTax.String() != "18837.12" ||
		rep1.PayDebtFirst.EndingDebtBalance.String() != "0.00" ||
		rep1.PayDebtFirst.EndingNetWorth.String() != "18837.12" ||
		rep1.InvestExtra.MonthsToDebtFree != 56 ||
		rep1.InvestExtra.TotalInterestPaid.String() != "3434.68" ||
		rep1.InvestExtra.TotalInvested.String() != "14765.32" ||
		rep1.InvestExtra.EndingInvestmentGross.String() != "17133.82" ||
		rep1.InvestExtra.EndingUnrealizedGain.String() != "2368.50" ||
		rep1.InvestExtra.CapitalGainsTax.String() != "355.28" ||
		rep1.InvestExtra.EndingInvestmentAfterTax.String() != "16778.54" ||
		rep1.InvestExtra.EndingNetWorth.String() != "16778.54" {
		t.Fatalf("case 1 mismatch: %+v\npay=%+v\ninv=%+v", rep1, rep1.PayDebtFirst, rep1.InvestExtra)
	}
	for _, want := range []string{"state_tax", "amt"} {
		if !slices.Contains(rep1.Exclusions, want) {
			t.Fatalf("missing required exclusion %q in %v", want, rep1.Exclusions)
		}
	}

	// Case 2: Low-APR auto loan @ 4% vs 8% return + 15% LTCG -> invest_extra wins by $228.56 (-$228.56 delta).
	rep2, err := planning.CompareDebtVsInvest(ctx, planning.CompareDebtVsInvestRequest{
		AsOf:                    "2026-01-31",
		ExtraMonthlyPayment:     dviUSD(t, "250.00"),
		ExpectedAnnualReturnBps: 800,
		CapitalGainsTaxRateBps:  1500,
		InlineLoans: []planning.InlineDebtVsInvestLoan{
			{ID: "auto-low", Balance: dviUSD(t, "10000.00"), APR: 0.04, MinPayment: dviUSD(t, "300.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep2.Status != planning.DebtVsInvestComplete ||
		*rep2.HorizonMonths != 36 ||
		*rep2.Winner != planning.DebtVsInvestWinnerInvestExtra ||
		rep2.NetWorthDelta.String() != "-228.56" ||
		rep2.PayDebtFirst.EndingNetWorth.String() != "9917.01" ||
		rep2.InvestExtra.EndingNetWorth.String() != "10145.57" {
		t.Fatalf("case 2 mismatch: %+v", rep2)
	}

	// Case 3a vs 3b: Adjacent deductible interest boundary flips winner from pay_debt_first (+$398.01) to invest_extra (-$79.00).
	base3 := planning.CompareDebtVsInvestRequest{
		AsOf:                    "2026-01-31",
		ExtraMonthlyPayment:     dviUSD(t, "300.00"),
		ExpectedAnnualReturnBps: 600,
		CapitalGainsTaxRateBps:  1500,
		InlineLoans: []planning.InlineDebtVsInvestLoan{
			{ID: "mortgage", Balance: dviUSD(t, "25000.00"), APR: 0.065, MinPayment: dviUSD(t, "500.00"), MarginalTaxDeductionRateBps: 0},
		},
	}
	rep3a, err := planning.CompareDebtVsInvest(ctx, base3)
	if err != nil {
		t.Fatal(err)
	}
	if *rep3a.Winner != planning.DebtVsInvestWinnerPayDebtFirst || rep3a.NetWorthDelta.String() != "398.01" ||
		rep3a.PayDebtFirst.TotalInterestTaxSavings.String() != "0.00" || rep3a.InvestExtra.TotalInterestTaxSavings.String() != "0.00" {
		t.Fatalf("case 3a mismatch: %+v", rep3a)
	}
	base3.InlineLoans[0].MarginalTaxDeductionRateBps = 2400
	rep3b, err := planning.CompareDebtVsInvest(ctx, base3)
	if err != nil {
		t.Fatal(err)
	}
	if *rep3b.Winner != planning.DebtVsInvestWinnerInvestExtra || rep3b.NetWorthDelta.String() != "-79.00" ||
		rep3b.PayDebtFirst.TotalInterestTaxSavings.String() != "591.45" ||
		rep3b.PayDebtFirst.NetInterestCost.String() != "1872.91" ||
		rep3b.InvestExtra.TotalInterestTaxSavings.String() != "1016.35" ||
		rep3b.InvestExtra.NetInterestCost.String() != "3218.52" ||
		rep3b.PayDebtFirst.EndingNetWorth.String() != "21491.11" ||
		rep3b.InvestExtra.EndingNetWorth.String() != "21570.11" {
		t.Fatalf("case 3b mismatch: %+v\npay=%+v\ninv=%+v", rep3b, rep3b.PayDebtFirst, rep3b.InvestExtra)
	}

	// Case 4a vs 4b: Hand-verifiable 2-month breakeven loan at 12% APR = 1200 bps return.
	base4 := planning.CompareDebtVsInvestRequest{
		AsOf:                    "2026-01-31",
		ExtraMonthlyPayment:     dviUSD(t, "500.00"),
		ExpectedAnnualReturnBps: 1200,
		CapitalGainsTaxRateBps:  0,
		InlineLoans: []planning.InlineDebtVsInvestLoan{
			{ID: "bridge", Balance: dviUSD(t, "1000.00"), APR: 0.12, MinPayment: dviUSD(t, "510.00")},
		},
	}
	rep4a, err := planning.CompareDebtVsInvest(ctx, base4)
	if err != nil {
		t.Fatal(err)
	}
	if *rep4a.Winner != planning.DebtVsInvestWinnerTie || rep4a.NetWorthDelta.String() != "0.00" ||
		rep4a.PayDebtFirst.EndingNetWorth.String() != "1010.00" || rep4a.InvestExtra.EndingNetWorth.String() != "1010.00" {
		t.Fatalf("case 4a mismatch: %+v", rep4a)
	}
	base4.CapitalGainsTaxRateBps = 1500
	rep4b, err := planning.CompareDebtVsInvest(ctx, base4)
	if err != nil {
		t.Fatal(err)
	}
	if *rep4b.Winner != planning.DebtVsInvestWinnerPayDebtFirst || rep4b.NetWorthDelta.String() != "0.75" ||
		rep4b.InvestExtra.CapitalGainsTax.String() != "0.75" || rep4b.InvestExtra.EndingNetWorth.String() != "1009.25" {
		t.Fatalf("case 4b mismatch: %+v", rep4b)
	}

	// Case 5: Zero return invariance — netWorthDelta equals exact interestSavedVsBaseline ($2,378.42).
	rep5, err := planning.CompareDebtVsInvest(ctx, planning.CompareDebtVsInvestRequest{
		AsOf:                    "2026-01-31",
		ExtraMonthlyPayment:     dviUSD(t, "200.00"),
		ExpectedAnnualReturnBps: 0,
		CapitalGainsTaxRateBps:  1500,
		InlineLoans: []planning.InlineDebtVsInvestLoan{
			{ID: "card-high", Balance: dviUSD(t, "5000.00"), APR: 0.24, MinPayment: dviUSD(t, "150.00")},
			{ID: "auto-small", Balance: dviUSD(t, "2000.00"), APR: 0.06, MinPayment: dviUSD(t, "100.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep5.NetWorthDelta.String() != "2378.42" ||
		rep5.PayDebtFirst.EndingUnrealizedGain.String() != "0.00" ||
		rep5.InvestExtra.CapitalGainsTax.String() != "0.00" {
		t.Fatalf("case 5 mismatch: %+v", rep5)
	}

	// Case 6: After-tax Avalanche ordering targets 6.0% non-deductible auto ahead of 6.5% deductible mortgage (4.94% effective).
	rep6, err := planning.CompareDebtVsInvest(ctx, planning.CompareDebtVsInvestRequest{
		AsOf:                    "2026-01-31",
		ExtraMonthlyPayment:     dviUSD(t, "400.00"),
		ExpectedAnnualReturnBps: 550,
		CapitalGainsTaxRateBps:  1500,
		InlineLoans: []planning.InlineDebtVsInvestLoan{
			{ID: "mortgage-ded", Balance: dviUSD(t, "10000.00"), APR: 0.065, MinPayment: dviUSD(t, "300.00"), MarginalTaxDeductionRateBps: 2400},
			{ID: "auto-nonded", Balance: dviUSD(t, "10000.00"), APR: 0.06, MinPayment: dviUSD(t, "300.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if *rep6.Winner != planning.DebtVsInvestWinnerPayDebtFirst || rep6.NetWorthDelta.String() != "138.40" ||
		rep6.PayDebtFirst.MonthsToDebtFree != 22 ||
		rep6.PayDebtFirst.NetInterestCost.String() != "1000.52" ||
		rep6.PayDebtFirst.EndingNetWorth.String() != "16487.70" ||
		rep6.InvestExtra.EndingNetWorth.String() != "16349.30" {
		t.Fatalf("case 6 mismatch: %+v\npay=%+v\ninv=%+v", rep6, rep6.PayDebtFirst, rep6.InvestExtra)
	}
}

func TestCompareDebtVsInvestInfeasibleBaselines(t *testing.T) {
	ctx := t.Context()

	// Insufficient baseline payment even when extra payment would rescue avalanche.
	insuff, err := planning.CompareDebtVsInvest(ctx, planning.CompareDebtVsInvestRequest{
		AsOf:                    "2026-01-31",
		ExtraMonthlyPayment:     dviUSD(t, "1.00"),
		ExpectedAnnualReturnBps: 700,
		CapitalGainsTaxRateBps:  1500,
		InlineLoans: []planning.InlineDebtVsInvestLoan{
			{ID: "solo", Balance: dviUSD(t, "100.00"), APR: 0.12, MinPayment: dviUSD(t, "1.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if insuff.Status != planning.DebtVsInvestInsufficientPayment ||
		insuff.MonthsSimulated != 0 ||
		insuff.HorizonMonths != nil ||
		insuff.HorizonMonth != nil ||
		insuff.Winner != nil ||
		insuff.NetWorthDelta != nil ||
		insuff.PayDebtFirst != nil ||
		insuff.InvestExtra != nil ||
		!reflect.DeepEqual(insuff.RemainingLoanIDs, []string{"solo"}) ||
		!slices.Contains(insuff.Exclusions, "state_tax") ||
		!slices.Contains(insuff.Exclusions, "amt") {
		t.Fatalf("unexpected insufficient baseline report: %+v", insuff)
	}

	// Horizon exceeded after 1,200 months.
	over, err := planning.CompareDebtVsInvest(ctx, planning.CompareDebtVsInvestRequest{
		AsOf:                    "2026-01-31",
		ExtraMonthlyPayment:     dviUSD(t, "0.00"),
		ExpectedAnnualReturnBps: 700,
		CapitalGainsTaxRateBps:  1500,
		InlineLoans: []planning.InlineDebtVsInvestLoan{
			{ID: "over", Balance: dviUSD(t, "1200.01"), APR: 0, MinPayment: dviUSD(t, "1.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if over.Status != planning.DebtVsInvestHorizonExceeded ||
		over.MonthsSimulated != 1200 ||
		over.HorizonMonths != nil ||
		over.Winner != nil ||
		over.NetWorthDelta != nil ||
		!reflect.DeepEqual(over.RemainingLoanIDs, []string{"over"}) {
		t.Fatalf("unexpected horizon_exceeded report: %+v", over)
	}
}

func TestCompareDebtVsInvestSavedLoansAndParity(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Seed a loan with a non-round amount and record one on-date payment and one post-asOf payment.
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:        "card-high",
		Date:      "2026-01-01",
		Principal: dviUSD(t, "5510.07"),
	}); err != nil {
		t.Fatal(err)
	}
	ofx := `<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>011000015</BANKID><ACCTID>1001</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>PAYMENT</TRNTYPE><DTPOSTED>20260115</DTPOSTED><TRNAMT>-600.00</TRNAMT><FITID>p1</FITID><NAME>Card Pay Jan</NAME></STMTTRN><STMTTRN><TRNTYPE>PAYMENT</TRNTYPE><DTPOSTED>20260205</DTPOSTED><TRNAMT>-500.00</TRNAMT><FITID>p2</FITID><NAME>Card Pay Feb</NAME></STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>`
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		BankID:      "011000015",
		AccountID:   "1001",
		Destination: "checking",
		Statement:   ofx,
	}); err != nil {
		t.Fatal(err)
	}
	jan, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
	if err != nil {
		t.Fatal(err)
	}
	feb, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-02"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
		FITID:       "p1",
		Destination: "checking",
		Revision:    jan.Postings[0].Revision,
		LoanID:      "card-high",
		Principal:   dviUSD(t, "510.07"),
		Interest:    dviUSD(t, "89.93"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
		FITID:       "p2",
		Destination: "checking",
		Revision:    feb.Postings[0].Revision,
		LoanID:      "card-high",
		Principal:   dviUSD(t, "450.00"),
		Interest:    dviUSD(t, "50.00"),
	}); err != nil {
		t.Fatal(err)
	}

	// As of 2026-01-31, remaining principal on card-high is exactly $5,000.00 (Feb payment excluded).
	savedRep, err := h.CompareDebtVsInvest(ctx, planning.CompareDebtVsInvestRequest{
		AsOf:                    "2026-01-31",
		ExtraMonthlyPayment:     dviUSD(t, "200.00"),
		ExpectedAnnualReturnBps: 700,
		CapitalGainsTaxRateBps:  1500,
		SavedLoans: []planning.SavedDebtVsInvestLoan{
			{LoanID: "card-high", APR: 0.24, MinPayment: dviUSD(t, "150.00")},
		},
		InlineLoans: []planning.InlineDebtVsInvestLoan{
			{ID: "auto-small", Balance: dviUSD(t, "2000.00"), APR: 0.06, MinPayment: dviUSD(t, "100.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	inlineRep, err := planning.CompareDebtVsInvest(ctx, planning.CompareDebtVsInvestRequest{
		AsOf:                    "2026-01-31",
		ExtraMonthlyPayment:     dviUSD(t, "200.00"),
		ExpectedAnnualReturnBps: 700,
		CapitalGainsTaxRateBps:  1500,
		InlineLoans: []planning.InlineDebtVsInvestLoan{
			{ID: "card-high", Balance: dviUSD(t, "5000.00"), APR: 0.24, MinPayment: dviUSD(t, "150.00")},
			{ID: "auto-small", Balance: dviUSD(t, "2000.00"), APR: 0.06, MinPayment: dviUSD(t, "100.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(savedRep, inlineRep) {
		t.Fatalf("saved vs inline mismatch:\nsaved:  %+v\ninline: %+v", savedRep, inlineRep)
	}
}

func TestCompareDebtVsInvestValidationAndErrors(t *testing.T) {
	ctx := t.Context()

	validInline := []planning.InlineDebtVsInvestLoan{
		{ID: "auto", Balance: dviUSD(t, "1000.00"), APR: 0.06, MinPayment: dviUSD(t, "100.00")},
	}

	checks := []struct {
		name    string
		req     planning.CompareDebtVsInvestRequest
		pointer string
	}{
		{
			name:    "bad asOf",
			req:     planning.CompareDebtVsInvestRequest{AsOf: "2026-02-30", ExtraMonthlyPayment: dviUSD(t, "0.00"), InlineLoans: validInline},
			pointer: "/asOf",
		},
		{
			name:    "negative extra",
			req:     planning.CompareDebtVsInvestRequest{AsOf: "2026-01-31", ExtraMonthlyPayment: dviUSD(t, "-1.00"), InlineLoans: validInline},
			pointer: "/extraMonthlyPayment",
		},
		{
			name:    "negative return bps",
			req:     planning.CompareDebtVsInvestRequest{AsOf: "2026-01-31", ExtraMonthlyPayment: dviUSD(t, "0.00"), ExpectedAnnualReturnBps: -1, InlineLoans: validInline},
			pointer: "/expectedAnnualReturnBps",
		},
		{
			name:    "return bps over 10000",
			req:     planning.CompareDebtVsInvestRequest{AsOf: "2026-01-31", ExtraMonthlyPayment: dviUSD(t, "0.00"), ExpectedAnnualReturnBps: 10001, InlineLoans: validInline},
			pointer: "/expectedAnnualReturnBps",
		},
		{
			name:    "negative ltcg bps",
			req:     planning.CompareDebtVsInvestRequest{AsOf: "2026-01-31", ExtraMonthlyPayment: dviUSD(t, "0.00"), CapitalGainsTaxRateBps: -1, InlineLoans: validInline},
			pointer: "/capitalGainsTaxRateBps",
		},
		{
			name:    "ltcg bps over 10000",
			req:     planning.CompareDebtVsInvestRequest{AsOf: "2026-01-31", ExtraMonthlyPayment: dviUSD(t, "0.00"), CapitalGainsTaxRateBps: 10001, InlineLoans: validInline},
			pointer: "/capitalGainsTaxRateBps",
		},
		{
			name: "saved loans on standalone",
			req: planning.CompareDebtVsInvestRequest{
				AsOf: "2026-01-31", ExtraMonthlyPayment: dviUSD(t, "0.00"),
				SavedLoans: []planning.SavedDebtVsInvestLoan{{LoanID: "a", APR: 0.05, MinPayment: dviUSD(t, "50.00")}},
			},
			pointer: "/savedLoans",
		},
		{
			name:    "no loans",
			req:     planning.CompareDebtVsInvestRequest{AsOf: "2026-01-31", ExtraMonthlyPayment: dviUSD(t, "0.00")},
			pointer: "",
		},
		{
			name: "duplicate loan id",
			req: planning.CompareDebtVsInvestRequest{
				AsOf: "2026-01-31", ExtraMonthlyPayment: dviUSD(t, "0.00"),
				InlineLoans: []planning.InlineDebtVsInvestLoan{
					{ID: "dup", Balance: dviUSD(t, "100.00"), APR: 0.05, MinPayment: dviUSD(t, "50.00")},
					{ID: "dup", Balance: dviUSD(t, "200.00"), APR: 0.05, MinPayment: dviUSD(t, "50.00")},
				},
			},
			pointer: "/inlineLoans/1/id",
		},
		{
			name: "bad deduction rate bps",
			req: planning.CompareDebtVsInvestRequest{
				AsOf: "2026-01-31", ExtraMonthlyPayment: dviUSD(t, "0.00"),
				InlineLoans: []planning.InlineDebtVsInvestLoan{
					{ID: "m", Balance: dviUSD(t, "100.00"), APR: 0.05, MinPayment: dviUSD(t, "50.00"), MarginalTaxDeductionRateBps: 10001},
				},
			},
			pointer: "/inlineLoans/0/marginalTaxDeductionRateBps",
		},
		{
			name: "overflow pool",
			req: planning.CompareDebtVsInvestRequest{
				AsOf: "2026-01-31", ExtraMonthlyPayment: planning.USDFromCents(math.MaxInt64),
				InlineLoans: validInline,
			},
			pointer: "",
		},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			_, err := planning.CompareDebtVsInvest(ctx, tc.req)
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for %s, got %v", tc.name, err)
			}
			var ptr interface{ InputPointer() string }
			if tc.pointer != "" {
				if !errors.As(err, &ptr) || ptr.InputPointer() != tc.pointer {
					t.Fatalf("pointer for %s: got %q want %q (err=%v)", tc.name, func() string {
						if ptr == nil {
							return ""
						}
						return ptr.InputPointer()
					}(), tc.pointer, err)
				}
			}
		})
	}

	// Missing required JSON fields fail with precise pointers.
	for _, raw := range []struct {
		body    string
		pointer string
	}{
		{`{"asOf":"2026-01-31","expectedAnnualReturnBps":700,"capitalGainsTaxRateBps":1500,"inlineLoans":[{"id":"a","balance":{"currency":"USD","amount":"100.00"},"apr":0.06,"minPayment":{"currency":"USD","amount":"50.00"}}]}`, "/extraMonthlyPayment"},
		{`{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"0.00"},"capitalGainsTaxRateBps":1500,"inlineLoans":[{"id":"a","balance":{"currency":"USD","amount":"100.00"},"apr":0.06,"minPayment":{"currency":"USD","amount":"50.00"}}]}`, "/expectedAnnualReturnBps"},
		{`{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"0.00"},"expectedAnnualReturnBps":700,"inlineLoans":[{"id":"a","balance":{"currency":"USD","amount":"100.00"},"apr":0.06,"minPayment":{"currency":"USD","amount":"50.00"}}]}`, "/capitalGainsTaxRateBps"},
	} {
		var q planning.CompareDebtVsInvestRequest
		err := json.Unmarshal([]byte(raw.body), &q)
		if err == nil {
			t.Fatalf("expected unmarshal error for %s", raw.pointer)
		}
		var ptr interface{ InputPointer() string }
		if !errors.As(err, &ptr) || ptr.InputPointer() != raw.pointer {
			t.Fatalf("unmarshal pointer: got %v want %s", err, raw.pointer)
		}
	}

	// Canceled context fails cleanly.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := planning.CompareDebtVsInvest(canceled, planning.CompareDebtVsInvestRequest{
		AsOf: "2026-01-31", ExtraMonthlyPayment: dviUSD(t, "0.00"), InlineLoans: validInline,
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
