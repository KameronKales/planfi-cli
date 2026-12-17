//go:build !planfi_nosqlite

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
)

const (
	scaleAsOf  = "2026-06-15"
	scaleMonth = "2026-06"
)

func scaleUSD(tb testing.TB, amount string) planning.USD {
	tb.Helper()
	u, err := planning.ParseUSD(amount)
	if err != nil {
		tb.Fatalf("ParseUSD(%q): %v", amount, err)
	}
	return u
}

func scalePrice(tb testing.TB, amount string) planning.UnitPrice {
	tb.Helper()
	p, err := planning.ParseUnitPrice(amount)
	if err != nil {
		tb.Fatalf("ParseUnitPrice(%q): %v", amount, err)
	}
	return p
}

func buildScaleScenarioPlan(tb testing.TB, initialStocks, initialCash string, spend string, returnRate float64) planning.Plan {
	tb.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "examples", "marketplace-household.json"))
	if err != nil {
		tb.Fatalf("read marketplace-household.json: %v", err)
	}
	var doc struct {
		Plan planning.Plan `json:"plan"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		tb.Fatalf("unmarshal marketplace-household.json: %v", err)
	}
	plan := doc.Plan
	plan.Age = new(62.0)
	plan.RetirementAge = new(62.0)
	plan.Years = 30
	plan.LifeExpectancy = new(90.0)
	plan.Stocks.InitialValue = scaleUSD(tb, initialStocks)
	plan.Stocks.MonthlyContribution = scaleUSD(tb, "0.00")
	plan.Stocks.AnnualAppreciationRate = returnRate
	plan.Cash = &planning.Cash{
		InitialValue:           scaleUSD(tb, initialCash),
		MonthlyContribution:    scaleUSD(tb, "0.00"),
		AnnualAppreciationRate: 0,
	}

	magi := scaleUSD(tb, spend)
	plan.DesiredAnnualSpend = &magi
	plan.HouseholdRMD.FirstCalendarYear = 2026
	plan.HouseholdRMD.FilingStatus = planning.FilingStatusSingle
	plan.HouseholdRMD.OtherOrdinaryIncome = magi
	plan.HouseholdRMD.Conversions = nil
	owner := "Alex"
	tradID := "trad-1"
	zeroBasis := scaleUSD(tb, "0.00")
	plan.HouseholdRMD.Accounts = []planning.HouseholdIRA{{
		ID:                        &tradID,
		OwnerID:                   &owner,
		BirthYear:                 1964,
		PriorDecemberBalance:      scaleUSD(tb, "180000.00"),
		AnnualReturn:              0,
		OpeningNondeductibleBasis: &zeroBasis,
	}}
	plan.HouseholdRMD.RothAccounts = []planning.HouseholdRothIRA{{
		ID:             "roth-1",
		OwnerID:        owner,
		OpeningBalance: scaleUSD(tb, "35000.00"),
		AnnualReturn:   0,
	}}
	plan.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
		TaxpayerBirthDates: []string{"1964-06-15"},
	}
	plan.HouseholdRMD.IncomeTaxFunding.SocialSecurityTax = &planning.SocialSecurityTaxElection{
		AnnualTaxExemptInterest: scaleUSD(tb, "0.00"),
		WithholdingRate:         0,
	}
	plan.HouseholdRMD.MarketplaceCoverage.StartMonth = "2026-01"
	plan.HouseholdRMD.MarketplaceCoverage.EndMonth = "2026-12"

	age62 := 62.0
	zero := scaleUSD(tb, "0.00")
	notWorking := planning.EarnersWorkStatusKindNotWorking
	plan.Earners = []planning.Earner{{
		Name:          &owner,
		Age:           age62,
		RetirementAge: &age62,
		AnnualSalary:  &zero,
		WorkStatus:    &notWorking,
	}}
	earnerIdx := planning.Integer(0)
	fra := 67.0
	plan.SocialSecurity = []planning.SocialSecurity{{
		EarnerIndex:   &earnerIdx,
		StartAge:      67,
		FRA:           &fra,
		MonthlyAmount: scaleUSD(tb, "2500.00"),
	}}
	plan.LifeEvents = []planning.LifeEvent{{
		Type:        planning.LifeEventsTypeKindEarnerDeath,
		Year:        28.0 + 5.0/12.0,
		EarnerIndex: 0,
	}}

	cov := planning.EarnersTaxAdvantagedAccountsHSACoverageTypeKindIndividual
	filing := planning.FilingStatusSingle
	hsaBal := scaleUSD(tb, "18500.00")
	hsaContrib := scaleUSD(tb, "0.00")
	hsaRet := 0.07
	medSpend := scaleUSD(tb, "2500.00")
	margRate := 0.22
	taxableInc := scaleUSD(tb, spend)
	mode := planning.HSARetirementDrawdownModeKindMedicalFirst
	plan.HSARetirement = &planning.HSARetirement{
		CurrentAge:                  62,
		RetirementAge:               65,
		CoverageType:                &cov,
		FilingStatus:                &filing,
		CurrentHSABalance:           &hsaBal,
		AnnualContribution:          &hsaContrib,
		ExpectedReturn:              &hsaRet,
		AnnualQualifiedMedicalSpend: &medSpend,
		MarginalRateOverride:        &margRate,
		CurrentTaxableIncome:        &taxableInc,
		DrawdownMode:                &mode,
	}
	return plan
}

// seedScaleHousehold deterministically populates a realistic 10-year household
// inside tb.TempDir() using public planning.Household APIs only.
func seedScaleHousehold(tb testing.TB) (string, *planning.Household) {
	tb.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(tb.TempDir(), "scale-10y.sqlite")

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		tb.Fatalf("planning.Open(%s): %v", dbPath, err)
	}
	tb.Cleanup(func() {
		_ = h.Close()
	})

	// 1. Opening cash anchored at 2016-08-01 so the 120-month cashHorizon covers
	// through 2026-08-01 (enabling full 119-month forecast for 2026-06 and
	// 30-day CashCalendar coverage through 2026-07-31).
	if _, err := h.SetOpeningCash(ctx, "2016-08-01", scaleUSD(tb, "25000.00"), ""); err != nil {
		tb.Fatalf("SetOpeningCash: %v", err)
	}

	// 2. 50 recurring budget entries (2 income streams + 48 expenses).
	budgetEntries := make([]planning.Entry, 0, 50)
	budgetEntries = append(budgetEntries,
		planning.Entry{
			ID:        "paycheck-primary",
			Name:      "Primary Payroll",
			Kind:      "income",
			Frequency: "monthly",
			StartDate: "2016-08-01",
			Amount:    scaleUSD(tb, "5600.00"),
		},
		planning.Entry{
			ID:        "paycheck-secondary",
			Name:      "Secondary Payroll",
			Kind:      "income",
			Frequency: "monthly",
			StartDate: "2016-08-15",
			Amount:    scaleUSD(tb, "3400.00"),
		},
		planning.Entry{
			ID:        "internet",
			Name:      "Fiber Internet",
			Kind:      "expense",
			Frequency: "monthly",
			StartDate: "2016-08-05",
			Amount:    scaleUSD(tb, "80.00"),
		},
	)
	expenseFreqs := []planning.Frequency{"monthly", "monthly", "monthly", "quarterly", "annual"}
	expenseCategories := []string{"housing", "utilities", "groceries", "transport", "insurance", "health", "family", "subscriptions"}
	for i := 1; i <= 47; i++ {
		day := (i % 27) + 1
		if day == 5 && i < 10 {
			day = 6
		}
		freq := expenseFreqs[i%len(expenseFreqs)]
		cents := int64(2500 + (i*317)%9500)
		if i == 1 {
			cents = 210000 // mortgage/housing payment
			freq = "monthly"
			day = 20
		}
		budgetEntries = append(budgetEntries, planning.Entry{
			ID:        fmt.Sprintf("expense-%02d", i),
			Name:      fmt.Sprintf("Recurring %s %02d", expenseCategories[i%len(expenseCategories)], i),
			Kind:      "expense",
			Category:  expenseCategories[i%len(expenseCategories)],
			Frequency: freq,
			StartDate: fmt.Sprintf("2016-08-%02d", day),
			Amount:    planning.USDFromCents(cents),
		})
	}
	for _, entry := range budgetEntries {
		if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
			tb.Fatalf("SaveEntry(%s): %v", entry.ID, err)
		}
	}

	// 3. 5,040 bank postings spanning 120 calendar months (2016-07..2026-06),
	// 42 postings/month, imported in 10 deterministic annual CSV batches (504 rows each).
	csvMapping := &planning.BankCSVMapping{
		AccountType:     "deposit",
		Currency:        "USD",
		DateFormat:      "YYYY-MM-DD",
		DateColumn:      "Date",
		PayeeColumn:     "Payee",
		ReferenceColumn: "Ref",
		AmountColumn:    "Amount",
	}
	merchants := []string{
		"Corner Market", "Metro Transit", "City Electric", "Green Pharmacy",
		"Northside Bakery", "Harbor Hardware", "Parkside Cafe", "Valley Clinic",
		"Summit Books", "Lakeview Fuel", "Cedar Cleaners", "Bayfront Grocer",
	}
	startMonth := time.Date(2016, 7, 1, 0, 0, 0, 0, time.UTC)
	for batch := 0; batch < 10; batch++ {
		var csvBuf strings.Builder
		csvBuf.Grow(504 * 64)
		csvBuf.WriteString("Date,Payee,Ref,Amount\n")
		for mOff := 0; mOff < 12; mOff++ {
			monthIdx := batch*12 + mOff
			mt := startMonth.AddDate(0, monthIdx, 0)
			ym := mt.Format("2006-01")
			maxDay := 28
			if ym == scaleMonth {
				maxDay = 15 // no future-dated postings after scaleAsOf (2026-06-15)
			}

			// 2 paychecks + 1 Fiber Internet bill + 39 merchant debits = 42 postings/month.
			fmt.Fprintf(&csvBuf, "%s-01,Employer Payroll A,fit-%03d-01,2800.00\n", ym, monthIdx)
			fmt.Fprintf(&csvBuf, "%s-15,Employer Payroll B,fit-%03d-02,2800.00\n", ym, monthIdx)

			internetAmt := "-80.00"
			if ym == scaleMonth {
				internetAmt = "-95.43" // exact +$15.43 variance vs $80.00 scheduled
			}
			fmt.Fprintf(&csvBuf, "%s-05,Fiber Internet Autopay,fit-%03d-03,%s\n", ym, monthIdx, internetAmt)

			for p := 4; p <= 42; p++ {
				day := ((p - 4) % maxDay) + 1
				merchant := merchants[(monthIdx+p)%len(merchants)]
				cents := int64(1250 + ((monthIdx*37 + p*53) % 14500))
				fmt.Fprintf(&csvBuf, "%s-%02d,%s,fit-%03d-%02d,-%d.%02d\n",
					ym, day, merchant, monthIdx, p, cents/100, cents%100)
			}
		}
		if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
			Destination: "checking",
			BankID:      "bank-scale",
			AccountID:   "checking-main",
			Statement:   csvBuf.String(),
			CSVMapping:  csvMapping,
		}); err != nil {
			tb.Fatalf("ImportBankStatement(batch %d): %v", batch, err)
		}
	}

	// 4. Brokerage tax lots & trades (>= 500 across 2 taxable accounts) + 4 tax-advantaged accounts + 5 quotes.
	type tickerSpec struct {
		symbol string
		name   string
		price  string
		cents  int64
	}
	tickers := []tickerSpec{
		{symbol: "VTI", name: "Vanguard Total Stock Market ETF", price: "240.00", cents: 24000},
		{symbol: "VXUS", name: "Vanguard Total International Stock ETF", price: "60.00", cents: 6000},
		{symbol: "BND", name: "Vanguard Total Bond Market ETF", price: "72.00", cents: 7200},
		{symbol: "SCHD", name: "Schwab US Dividend Equity ETF", price: "80.00", cents: 8000},
		{symbol: "QQQ", name: "Invesco QQQ Trust", price: "450.00", cents: 45000},
	}

	seedTaxable := func(id, name string, lotCount int) {
		holdings := make([]planning.InvestmentHolding, 0, lotCount+1)
		settledCash := scaleUSD(tb, "50000.00")
		holdings = append(holdings, planning.InvestmentHolding{
			Name:       "Settled Cash",
			AssetClass: "cash",
			Value:      settledCash,
		})
		totalCents := settledCash.Cents()
		baseDate := time.Date(2016, 8, 10, 0, 0, 0, 0, time.UTC)
		for i := 0; i < lotCount; i++ {
			tk := tickers[i%len(tickers)]
			shares := int64(2 + (i % 8))
			valCents := shares * tk.cents
			// Deterministic mix of gains (~65%) and unrealized losses (~35%) to exercise TLH.
			var basisCents int64
			if i%3 == 0 {
				basisCents = valCents + int64(15000+(i%7)*4500)
			} else {
				basisCents = valCents - int64(8000+(i%5)*2500)
				if basisCents < 1000 {
					basisCents = valCents
				}
			}
			basis := planning.USDFromCents(basisCents)
			acqDate := baseDate.AddDate(0, 0, i*14)
			if acqDate.After(time.Date(2026, 4, 25, 0, 0, 0, 0, time.UTC)) {
				acqDate = time.Date(2026, 4, 25, 0, 0, 0, 0, time.UTC)
			}
			holdings = append(holdings, planning.InvestmentHolding{
				Name:       tk.name,
				Symbol:     tk.symbol,
				AssetClass: planning.RebalancingHoldingsAssetClassKindUsEquity,
				Value:      planning.USDFromCents(valCents),
				CostBasis:  &basis,
				Lot: &planning.BrokerageLot{
					ID:       fmt.Sprintf("%s-lot-%03d", id, i+1),
					Acquired: acqDate.Format(time.DateOnly),
					Shares:   shares,
				},
			})
			totalCents += valCents
		}
		saved, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          id,
				Name:        name,
				Owners:      []string{"Alex"},
				Institution: "Example Brokerage",
				Kind:        "brokerage",
				AsOf:        "2026-05-01",
				Balance:     planning.KnownBalance(planning.USDFromCents(totalCents)),
				Holdings:    holdings,
			},
		})
		if err != nil {
			tb.Fatalf("SaveInvestmentAccount(%s): %v", id, err)
		}

		// Post 10 buy trades from 2026-05-05 through 2026-06-15 (including recent
		// purchases within 30 days of 2026-06-15 for TLH wash-sale lookback).
		rev := saved.Revision
		tradeDates := []string{
			"2026-05-05", "2026-05-10", "2026-05-15", "2026-05-20", "2026-05-25",
			"2026-05-29", "2026-06-02", "2026-06-06", "2026-06-10", "2026-06-15",
		}
		for i, td := range tradeDates {
			tk := tickers[i%len(tickers)]
			next, err := h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
				Account:  id,
				Revision: rev,
				Trade: planning.BrokerageTrade{
					ID:         fmt.Sprintf("%s-buy-%02d", id, i+1),
					Date:       td,
					Side:       "buy",
					Symbol:     tk.symbol,
					Shares:     3,
					Price:      planning.USDFromCents(tk.cents),
					Commission: planning.USD{},
				},
			})
			if err != nil {
				tb.Fatalf("PostBrokerageTrade(%s, %d): %v", id, i+1, err)
			}
			rev = next.Revision
		}
	}

	seedTaxable("taxable-core", "Core Taxable Brokerage", 250)
	seedTaxable("taxable-satellite", "Satellite Taxable Brokerage", 230)

	// Tax-advantaged accounts: Traditional IRA, Roth IRA, 529, HSA.
	basis529 := scaleUSD(tb, "17000.00")
	otherAccounts := []planning.InvestmentAccount{
		{
			ID:          "trad-ira",
			Name:        "Traditional IRA",
			Owners:      []string{"Alex"},
			Institution: "Example IRA",
			Kind:        "traditional-ira",
			OpenedOn:    "2016-09-01",
			AsOf:        scaleAsOf,
			Balance:     planning.KnownBalance(scaleUSD(tb, "180000.00")),
		},
		{
			ID:          "roth-ira",
			Name:        "Roth IRA",
			Owners:      []string{"Alex"},
			Institution: "Example IRA",
			Kind:        "roth-ira",
			OpenedOn:    "2017-04-01",
			AsOf:        scaleAsOf,
			Balance:     planning.KnownBalance(scaleUSD(tb, "35000.00")),
		},
		{
			ID:                "kid-529",
			Name:              "College 529",
			Owners:            []string{"Alex"},
			Institution:       "Example 529",
			Kind:              "529",
			OpenedOn:          "2018-09-01",
			AsOf:              scaleAsOf,
			Balance:           planning.KnownBalance(scaleUSD(tb, "24500.00")),
			ContributionBasis: &basis529,
		},
		{
			ID:          "hsa-family",
			Name:        "Family HSA",
			Owners:      []string{"Alex"},
			Institution: "Example HSA",
			Kind:        "hsa",
			OpenedOn:    "2019-01-01",
			AsOf:        scaleAsOf,
			Balance:     planning.KnownBalance(scaleUSD(tb, "18500.00")),
		},
	}
	for _, acct := range otherAccounts {
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct}); err != nil {
			tb.Fatalf("SaveInvestmentAccount(%s): %v", acct.ID, err)
		}
	}

	// 5 dated quotes at 2026-06-15T20:00:00Z so TLH has complete same-day valuations.
	quoteAsOf := time.Date(2026, 6, 15, 20, 0, 0, 0, time.UTC)
	quotes := make([]planning.QuoteObservation, 0, len(tickers))
	for _, tk := range tickers {
		quotes = append(quotes, planning.QuoteObservation{
			Symbol: tk.symbol,
			AsOf:   quoteAsOf,
			Price:  scalePrice(tb, tk.price),
			Source: "synthetic-scale-10y",
		})
	}
	if _, err := h.SaveQuotes(ctx, quotes); err != nil {
		tb.Fatalf("SaveQuotes: %v", err)
	}

	// 5. 5 saved scenarios built from complete Invest plan schema.
	scenarios := []struct {
		id     string
		stocks string
		cash   string
		spend  string
		ret    float64
	}{
		{id: "default", stocks: "120000.00", cash: "100000.00", spend: "62500.00", ret: 0.07},
		{id: "early-retirement", stocks: "145000.00", cash: "110000.00", spend: "58000.00", ret: 0.065},
		{id: "conservative-growth", stocks: "120000.00", cash: "125000.00", spend: "60000.00", ret: 0.05},
		{id: "higher-spend", stocks: "130000.00", cash: "90000.00", spend: "74000.00", ret: 0.07},
		{id: "roth-ladder", stocks: "150000.00", cash: "105000.00", spend: "62500.00", ret: 0.07},
	}
	for _, sc := range scenarios {
		if _, err := h.CreateScenario(ctx, sc.id, buildScaleScenarioPlan(tb, sc.stocks, sc.cash, sc.spend, sc.ret)); err != nil {
			tb.Fatalf("CreateScenario(%s): %v", sc.id, err)
		}
	}

	// 6. 3 lender loans (mortgage originated 2021-06-15 with 360mo term & PMI, high-APR card, auto loan).
	mortAPR := 0.06875
	mortMin := scaleUSD(tb, "2365.00")
	mortTerm := 360
	cardAPR := 0.2299
	cardMin := scaleUSD(tb, "165.00")
	autoAPR := 0.059
	autoMin := scaleUSD(tb, "310.00")
	loans := []planning.LenderLoan{
		{
			ID:                 "mortgage-home",
			Date:               "2021-06-15",
			Principal:          scaleUSD(tb, "360000.00"),
			DefaultAPR:         &mortAPR,
			DefaultMinPayment:  &mortMin,
			OriginalTermMonths: &mortTerm,
			PMI: &planning.MortgagePMIQuote{
				Monthly: scaleUSD(tb, "180.00"),
				Months:  84,
			},
		},
		{
			ID:                "card-high-apr",
			Date:              "2025-01-15",
			Principal:         scaleUSD(tb, "4800.00"),
			DefaultAPR:        &cardAPR,
			DefaultMinPayment: &cardMin,
		},
		{
			ID:                "auto-loan",
			Date:              "2024-03-15",
			Principal:         scaleUSD(tb, "14200.00"),
			DefaultAPR:        &autoAPR,
			DefaultMinPayment: &autoMin,
		},
	}
	for _, loan := range loans {
		if _, err := h.SaveLenderLoan(ctx, loan); err != nil {
			tb.Fatalf("SaveLenderLoan(%s): %v", loan.ID, err)
		}
	}

	// 7. 4 equity grants (2 RSU, 1 ISO, 1 ESPP).
	isoStrike := scalePrice(tb, "85.00")
	esppOffer := scalePrice(tb, "110.00")
	esppFMV := scalePrice(tb, "132.00")
	esppBuy := scalePrice(tb, "93.50")
	esppDisc := 1500
	esppLookback := true
	grants := []planning.EquityGrant{
		{
			ID:          "rsu-2023",
			Kind:        "rsu",
			Symbol:      "ACME",
			Owner:       "Alex",
			Employer:    "Acme Corp",
			GrantDate:   "2023-02-15",
			TotalShares: planning.WholeShares(400),
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "tr-1", VestDate: "2024-02-15", Shares: planning.WholeShares(100)},
				{ID: "tr-2", VestDate: "2025-02-15", Shares: planning.WholeShares(100)},
				{ID: "tr-3", VestDate: "2026-02-15", Shares: planning.WholeShares(100)},
				{ID: "tr-4", VestDate: "2027-02-15", Shares: planning.WholeShares(100)},
			},
		},
		{
			ID:          "rsu-2025",
			Kind:        "rsu",
			Symbol:      "ACME",
			Owner:       "Alex",
			Employer:    "Acme Corp",
			GrantDate:   "2025-02-15",
			TotalShares: planning.WholeShares(240),
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "tr-1", VestDate: "2026-02-15", Shares: planning.WholeShares(60)},
				{ID: "tr-2", VestDate: "2027-02-15", Shares: planning.WholeShares(60)},
				{ID: "tr-3", VestDate: "2028-02-15", Shares: planning.WholeShares(60)},
				{ID: "tr-4", VestDate: "2029-02-15", Shares: planning.WholeShares(60)},
			},
		},
		{
			ID:             "iso-2022",
			Kind:           "iso",
			Symbol:         "ACME",
			Owner:          "Alex",
			Employer:       "Acme Corp",
			GrantDate:      "2022-05-01",
			TotalShares:    planning.WholeShares(600),
			StrikePrice:    &isoStrike,
			ExpirationDate: "2032-05-01",
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "tr-1", VestDate: "2023-05-01", Shares: planning.WholeShares(150)},
				{ID: "tr-2", VestDate: "2024-05-01", Shares: planning.WholeShares(150)},
				{ID: "tr-3", VestDate: "2025-05-01", Shares: planning.WholeShares(150)},
				{ID: "tr-4", VestDate: "2026-05-01", Shares: planning.WholeShares(150)},
			},
		},
		{
			ID:            "espp-2025h2",
			Kind:          "espp",
			Symbol:        "ACME",
			Owner:         "Alex",
			Employer:      "Acme Corp",
			GrantDate:     "2025-07-01",
			PurchaseDate:  "2025-12-31",
			TotalShares:   planning.WholeShares(120),
			OfferingFMV:   &esppOffer,
			PurchaseFMV:   &esppFMV,
			PurchasePrice: &esppBuy,
			DiscountBps:   &esppDisc,
			Lookback:      &esppLookback,
		},
	}
	for _, g := range grants {
		if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: g}); err != nil {
			tb.Fatalf("SaveEquityGrant(%s): %v", g.ID, err)
		}
	}

	// 8. 12 HSA receipts linked to hsa-family across 2020-2026 (mix of unreimbursed and partially reimbursed).
	for i := 0; i < 12; i++ {
		year := 2020 + (i / 2)
		month := 3 + (i%2)*5
		if year == 2026 && month > 5 {
			month = 5
		}
		amtCents := int64(45000 + i*12500)
		receipt := planning.HSAReceipt{
			ID:           fmt.Sprintf("hsa-qme-%02d", i+1),
			HSAAccountID: "hsa-family",
			ServiceDate:  fmt.Sprintf("%04d-%02d-10", year, month),
			Provider:     fmt.Sprintf("Clinic %02d", i+1),
			Description:  "Qualified medical expense",
			Amount:       planning.USDFromCents(amtCents),
		}
		if i%3 == 0 {
			receipt.ReimbursedAmount = planning.USDFromCents(amtCents / 2)
			receipt.ReimbursedOn = fmt.Sprintf("%04d-%02d-20", year, month)
		}
		if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{Receipt: receipt}); err != nil {
			tb.Fatalf("SaveHSAReceipt(%s): %v", receipt.ID, err)
		}
	}

	// 9. 2 real estate properties (primary-home linked to mortgage-home + rental-duplex).
	properties := []planning.RealEstateProperty{
		{
			ID:                        "primary-home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alex",
			PurchaseDate:              "2021-06-15",
			PurchasePrice:             scaleUSD(tb, "520000.00"),
			ClosingCosts:              scaleUSD(tb, "9500.00"),
			LandValue:                 scaleUSD(tb, "110000.00"),
			CapitalImprovements:       scaleUSD(tb, "18000.00"),
			PrimaryResidenceStartDate: "2021-06-15",
			PrimaryResidenceEndDate:   scaleAsOf,
			LenderLoanID:              "mortgage-home",
		},
		{
			ID:                  "rental-duplex",
			Name:                "Maple Street Duplex",
			Kind:                "rental",
			Owner:               "Alex",
			PurchaseDate:        "2020-02-01",
			PurchasePrice:       scaleUSD(tb, "310000.00"),
			ClosingCosts:        scaleUSD(tb, "6200.00"),
			LandValue:           scaleUSD(tb, "65000.00"),
			CapitalImprovements: scaleUSD(tb, "12000.00"),
			InServiceDate:       "2020-03-01",
		},
	}
	for _, prop := range properties {
		if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop}); err != nil {
			tb.Fatalf("SaveRealEstateProperty(%s): %v", prop.ID, err)
		}
	}

	return dbPath, h
}

type scaleOpMetrics struct {
	elapsed   time.Duration
	allocByte uint64
}

func measureScaleOp(fn func()) scaleOpMetrics {
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	fn()
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	var delta uint64
	if after.TotalAlloc >= before.TotalAlloc {
		delta = after.TotalAlloc - before.TotalAlloc
	}
	return scaleOpMetrics{
		elapsed:   elapsed,
		allocByte: delta,
	}
}

func scaleCeiling(base time.Duration, raceMultiplier time.Duration) time.Duration {
	if scaleRaceDetectorEnabled {
		return base * raceMultiplier
	}
	return base
}

func scaleAllocCeiling(base uint64, raceMultiplier uint64) uint64 {
	if scaleRaceDetectorEnabled {
		return base * raceMultiplier
	}
	return base
}

func scaleOpportunityBriefRequest(tb testing.TB) planning.OpportunityBriefRequest {
	tb.Helper()
	return planning.OpportunityBriefRequest{
		AsOf: scaleAsOf,
		MortgageRefinance: &planning.MortgageRefinanceBriefInput{
			LoanID:          "mortgage-home",
			NewAnnualRate:   0.055,
			NewTermMonths:   360,
			ClosingCostMode: "upfront_cash",
			ClosingCosts:    scaleUSD(tb, "4500.00"),
			NewPMI:          &planning.MortgagePMIQuote{Monthly: scaleUSD(tb, "0.00"), Months: 0},
			HorizonMonths:   60,
		},
	}
}

func TestScaleHouseholdSmoke(t *testing.T) {
	if testing.Short() {
		t.Skip("10-year SQLite household scale test")
	}
	ctx := context.Background()
	seedStart := time.Now()
	dbPath, h := seedScaleHousehold(t)
	seedElapsed := time.Since(seedStart)
	t.Logf("seedScaleHousehold (10y SQLite): %s", seedElapsed)

	// S-1: Verify(ctx)
	var verifyRes planning.HouseholdVerification
	var verifyErr error
	mVerify := measureScaleOp(func() {
		verifyRes, verifyErr = h.Verify(ctx)
	})
	if verifyErr != nil {
		t.Fatalf("Verify: %v", verifyErr)
	}
	if !verifyRes.Valid || len(verifyRes.Issues) != 0 {
		t.Fatalf("S-1 Verify invalid: valid=%v issues=%+v", verifyRes.Valid, verifyRes.Issues)
	}
	if verifyRes.SchemaVersion != 14 {
		t.Fatalf("S-1 SchemaVersion = %d, want 14", verifyRes.SchemaVersion)
	}
	if verifyRes.Records["plan"] < 5090 {
		t.Fatalf("S-1 Records[plan] = %d, want >= 5090", verifyRes.Records["plan"])
	}
	if verifyRes.Records["scenario"] != 5 {
		t.Fatalf("S-1 Records[scenario] = %d, want 5", verifyRes.Records["scenario"])
	}
	if verifyRes.Records["investment_account"] < 6 {
		t.Fatalf("S-1 Records[investment_account] = %d, want >= 6", verifyRes.Records["investment_account"])
	}
	if verifyRes.Records["investment_valuation"] < 26 {
		t.Fatalf("S-1 Records[investment_valuation] = %d, want >= 26", verifyRes.Records["investment_valuation"])
	}
	if verifyRes.Records["equity_grant"] != 4 {
		t.Fatalf("S-1 Records[equity_grant] = %d, want 4", verifyRes.Records["equity_grant"])
	}
	if verifyRes.Records["hsa_receipt"] != 12 {
		t.Fatalf("S-1 Records[hsa_receipt] = %d, want 12", verifyRes.Records["hsa_receipt"])
	}
	if verifyRes.Records["real_estate_property"] != 2 {
		t.Fatalf("S-1 Records[real_estate_property] = %d, want 2", verifyRes.Records["real_estate_property"])
	}
	if verifyRes.Records["quote"] != 5 {
		t.Fatalf("S-1 Records[quote] = %d, want 5", verifyRes.Records["quote"])
	}

	// S-2: StateSummary(ctx)
	var stateRes planning.HouseholdState
	var stateErr error
	mState := measureScaleOp(func() {
		stateRes, stateErr = h.StateSummary(ctx)
	})
	if stateErr != nil {
		t.Fatalf("StateSummary: %v", stateErr)
	}
	if stateRes.Digest == "" {
		t.Fatalf("S-2 StateSummary returned empty Digest")
	}
	if stateRes.Bank.Count < 5040 {
		t.Fatalf("S-2 Bank.Count = %d, want >= 5040", stateRes.Bank.Count)
	}
	if stateRes.Budget.Count < 50 {
		t.Fatalf("S-2 Budget.Count = %d, want >= 50", stateRes.Budget.Count)
	}
	if stateRes.Loans.Count < 3 {
		t.Fatalf("S-2 Loans.Count = %d, want >= 3", stateRes.Loans.Count)
	}
	if stateRes.Scenarios.Count < 5 || len(stateRes.ScenarioRevisions) != 5 {
		t.Fatalf("S-2 Scenarios.Count=%d len(ScenarioRevisions)=%d, want 5", stateRes.Scenarios.Count, len(stateRes.ScenarioRevisions))
	}
	if len(stateRes.AccountRevisions) < 6 {
		t.Fatalf("S-2 len(AccountRevisions) = %d, want >= 6", len(stateRes.AccountRevisions))
	}
	if stateRes.Quotes.Count != 5 {
		t.Fatalf("S-2 Quotes.Count = %d, want 5", stateRes.Quotes.Count)
	}
	stateRes2, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary (repeat): %v", err)
	}
	if stateRes2.Digest != stateRes.Digest {
		t.Fatalf("S-2 StateSummary Digest mismatch across repeated calls: %q vs %q", stateRes.Digest, stateRes2.Digest)
	}

	// S-3: MonthlyBudget(ctx, "2026-06")
	var budgetRes planning.BudgetMonth
	var budgetErr error
	mBudget := measureScaleOp(func() {
		budgetRes, budgetErr = h.MonthlyBudget(ctx, scaleMonth)
	})
	if budgetErr != nil {
		t.Fatalf("MonthlyBudget: %v", budgetErr)
	}
	if _, ok := budgetRes.Opening.Value(); !ok {
		t.Fatalf("S-3 MonthlyBudget opening balance unknown")
	}
	if _, ok := budgetRes.Closing.Value(); !ok {
		t.Fatalf("S-3 MonthlyBudget closing balance unknown")
	}
	if budgetRes.Income.Cents() <= 0 || budgetRes.Expenses.Cents() <= 0 {
		t.Fatalf("S-3 MonthlyBudget expected positive income & expenses, got income=%s expenses=%s", budgetRes.Income, budgetRes.Expenses)
	}

	// S-4: BillVariance(ctx, {Month: "2026-06", AsOf: "2026-06-15"})
	var varianceRes planning.BillVarianceReport
	var varianceErr error
	mVariance := measureScaleOp(func() {
		varianceRes, varianceErr = h.BillVariance(ctx, planning.BillVarianceRequest{
			Month: scaleMonth,
			AsOf:  scaleAsOf,
		})
	})
	if varianceErr != nil {
		t.Fatalf("BillVariance: %v", varianceErr)
	}
	if varianceRes.EvidenceStatus == "no_bank_postings" || varianceRes.BankPostingCount == 0 {
		t.Fatalf("S-4 BillVariance missing bank evidence: status=%q count=%d", varianceRes.EvidenceStatus, varianceRes.BankPostingCount)
	}
	var foundInternet bool
	for _, item := range varianceRes.Items {
		if item.EntryID == "internet" {
			foundInternet = true
			if item.Status != "amount_changed" {
				t.Fatalf("S-4 internet status = %q, want amount_changed", item.Status)
			}
			if item.Scheduled != scaleUSD(t, "80.00") {
				t.Fatalf("S-4 internet scheduled = %s, want $80.00", item.Scheduled)
			}
			actualUSD, ok := item.Actual.Value()
			if !ok || actualUSD != scaleUSD(t, "95.43") {
				t.Fatalf("S-4 internet actual = (%v, %s), want (true, $95.43)", ok, actualUSD)
			}
			varUSD, ok := item.Variance.Value()
			if !ok || varUSD != scaleUSD(t, "15.43") {
				t.Fatalf("S-4 internet variance = (%v, %s), want (true, $15.43)", ok, varUSD)
			}
		}
	}
	if !foundInternet {
		t.Fatalf("S-4 BillVariance missing internet item")
	}

	// S-5: OpportunityBrief(ctx, {AsOf: "2026-06-15", MortgageRefinance: ...})
	var briefRes planning.OpportunityBriefResult
	var briefErr error
	briefReq := scaleOpportunityBriefRequest(t)
	mBrief := measureScaleOp(func() {
		briefRes, briefErr = h.OpportunityBrief(ctx, briefReq)
	})
	if briefErr != nil {
		t.Fatalf("OpportunityBrief: %v", briefErr)
	}
	if len(briefRes.Sections) != 11 {
		t.Fatalf("S-5 OpportunityBrief sections = %d, want 11", len(briefRes.Sections))
	}
	readySections := []string{
		"cash_calendar",
		"bill_variance",
		"tax_loss_harvesting",
		"roth_conversion",
		"debt_payoff",
		"mortgage_refinance",
		"rmd_qcd",
		"social_security",
		"hsa_strategy",
		"healthcare_bridge",
	}
	for _, secName := range readySections {
		sec := findSectionByName(t, briefRes, secName)
		if sec.Status != "ready" {
			t.Fatalf("S-5 section %q status = %q (diagnostics=%+v), want ready", secName, sec.Status, sec.Diagnostics)
		}
	}
	edSec := findSectionByName(t, briefRes, "education_529")
	if edSec.Status != "not_applicable" || len(edSec.Diagnostics) == 0 || edSec.Diagnostics[0].Code != "account_under_15_years" {
		t.Fatalf("S-5 section education_529 = %+v, want hydrated account_under_15_years", edSec)
	}
	if len(briefRes.Opportunities) == 0 {
		t.Fatalf("S-5 OpportunityBrief returned 0 opportunities")
	}
	if briefRes.SnapshotDigest != stateRes.Digest {
		t.Fatalf("S-5 OpportunityBrief SnapshotDigest = %q, want %q", briefRes.SnapshotDigest, stateRes.Digest)
	}

	// S-6: planfi review --html -as-of 2026-06-15
	var htmlOut bytes.Buffer
	var reviewErr error
	mReview := measureScaleOp(func() {
		reviewErr = cli.Run(ctx, []string{"--db", dbPath, "review", "--html", "-as-of", scaleAsOf}, strings.NewReader(""), &htmlOut)
	})
	if reviewErr != nil {
		t.Fatalf("cli.Run(review --html): %v\nstdout:\n%s", reviewErr, htmlOut.String())
	}
	htmlStr := htmlOut.String()
	for _, want := range []string{
		"<!doctype html>",
		reviewHTMLStrictCSP,
		`<details class="completeness" id="domain-completeness">`,
		`data-metric="budget-opening-cash">`,
		`data-metric="budget-closing-cash">`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Fatalf("S-6 review --html missing %q", want)
		}
	}
	if strings.Contains(htmlStr, `data-metric="budget-opening-cash">Unavailable</div>`) ||
		strings.Contains(htmlStr, `data-metric="budget-closing-cash">Unavailable</div>`) {
		t.Fatalf("S-6 review --html rendered Unavailable for budget opening/closing cash")
	}
	if strings.Contains(htmlStr, `id="bills-empty"`) {
		t.Fatalf("S-6 review --html rendered empty upcoming bills section")
	}
	if strings.Contains(strings.ToLower(htmlStr), "<script") ||
		strings.Contains(htmlStr, "http://") ||
		strings.Contains(htmlStr, "https://") {
		t.Fatalf("S-6 review --html violated zero-script / zero-external-URL security posture")
	}

	// Log measured metrics and enforce conservative regression ceilings.
	// Ceilings are calibrated ~3.5x-5x above ARM Cortex-A72 (Raspberry Pi 4)
	// single-core baselines so shared Linux/macOS/Windows CI runners and SBCs
	// remain flake-free while superlinear O(N^2) regressions fail loudly.
	type check struct {
		name     string
		metrics  scaleOpMetrics
		maxTime  time.Duration
		maxAlloc uint64
	}
	checks := []check{
		{
			name:     "verify-household",
			metrics:  mVerify,
			maxTime:  scaleCeiling(10*time.Second, 4),
			maxAlloc: scaleAllocCeiling(180<<20, 3),
		},
		{
			name:     "household-state",
			metrics:  mState,
			maxTime:  scaleCeiling(8*time.Second, 4),
			maxAlloc: scaleAllocCeiling(150<<20, 3),
		},
		{
			name:     "budget-month",
			metrics:  mBudget,
			maxTime:  scaleCeiling(8*time.Second, 4),
			maxAlloc: scaleAllocCeiling(150<<20, 3),
		},
		{
			name:     "bill-variance",
			metrics:  mVariance,
			maxTime:  scaleCeiling(6*time.Second, 4),
			maxAlloc: scaleAllocCeiling(110<<20, 3),
		},
		{
			name:     "household-opportunity-brief",
			metrics:  mBrief,
			maxTime:  scaleCeiling(30*time.Second, 4),
			maxAlloc: scaleAllocCeiling(600<<20, 3),
		},
		{
			name:     "review-html",
			metrics:  mReview,
			maxTime:  scaleCeiling(35*time.Second, 4),
			maxAlloc: scaleAllocCeiling(850<<20, 3),
		},
	}
	for _, c := range checks {
		t.Logf("%-28s elapsed=%-12s (ceiling=%s)  alloc=%.2f MiB (ceiling=%.2f MiB)",
			c.name,
			c.metrics.elapsed.Round(time.Microsecond),
			c.maxTime,
			float64(c.metrics.allocByte)/(1024*1024),
			float64(c.maxAlloc)/(1024*1024),
		)
		if c.metrics.elapsed > c.maxTime {
			t.Errorf("%s elapsed %s exceeded regression ceiling %s", c.name, c.metrics.elapsed, c.maxTime)
		}
		if c.metrics.allocByte > c.maxAlloc {
			t.Errorf("%s heap allocations %.2f MiB exceeded regression ceiling %.2f MiB",
				c.name, float64(c.metrics.allocByte)/(1024*1024), float64(c.maxAlloc)/(1024*1024))
		}
	}
}

func BenchmarkScaleHouseholdState(b *testing.B) {
	ctx := context.Background()
	_, h := seedScaleHousehold(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := h.StateSummary(ctx); err != nil {
			b.Fatalf("StateSummary: %v", err)
		}
	}
}

func BenchmarkScaleVerifyHousehold(b *testing.B) {
	ctx := context.Background()
	_, h := seedScaleHousehold(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := h.Verify(ctx)
		if err != nil || !res.Valid {
			b.Fatalf("Verify: err=%v valid=%v", err, res.Valid)
		}
	}
}

func BenchmarkScaleOpportunityBrief(b *testing.B) {
	ctx := context.Background()
	_, h := seedScaleHousehold(b)
	req := scaleOpportunityBriefRequest(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := h.OpportunityBrief(ctx, req); err != nil {
			b.Fatalf("OpportunityBrief: %v", err)
		}
	}
}

func BenchmarkScaleReviewHTML(b *testing.B) {
	ctx := context.Background()
	dbPath, _ := seedScaleHousehold(b)
	args := []string{"--db", dbPath, "review", "--html", "-as-of", scaleAsOf}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var out bytes.Buffer
		if err := cli.Run(ctx, args, strings.NewReader(""), &out); err != nil {
			b.Fatalf("review --html: %v", err)
		}
	}
}

func BenchmarkScaleBudgetMonth(b *testing.B) {
	ctx := context.Background()
	_, h := seedScaleHousehold(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := h.MonthlyBudget(ctx, scaleMonth); err != nil {
			b.Fatalf("MonthlyBudget: %v", err)
		}
	}
}

func BenchmarkScaleBillVariance(b *testing.B) {
	ctx := context.Background()
	_, h := seedScaleHousehold(b)
	req := planning.BillVarianceRequest{Month: scaleMonth, AsOf: scaleAsOf}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := h.BillVariance(ctx, req); err != nil {
			b.Fatalf("BillVariance: %v", err)
		}
	}
}
