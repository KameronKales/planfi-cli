package planning

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
)

func TestHouseholdCurrencyRateSelectionAndPrecision(t *testing.T) {
	usdgbp := StatementQuote{"USD", "GBP", "0.50", "2026-01-01", "manual"}
	eurusd := StatementQuote{"EUR", "USD", "1.20", "2026-01-08", "ECB"}
	eurgbp := StatementQuote{"EUR", "GBP", "0.80", "2026-01-08", "ECB"}
	next := StatementQuote{"GBP", "USD", "2", "2026-01-09", "manual"}
	for _, tc := range []struct {
		name, from, to, amount, date, want string
		rates                              []StatementQuote
		legs                               int
	}{
		{"earlier", "USD", "GBP", "120.00", "2026-01-07", "60.00", []StatementQuote{usdgbp, eurusd, eurgbp}, 1},
		{"newer cross", "USD", "GBP", "120.00", "2026-01-08", "80.00", []StatementQuote{usdgbp, eurusd, eurgbp}, 2},
		{"reverse cross", "GBP", "USD", "80.00", "2026-01-08", "120.00", []StatementQuote{usdgbp, eurusd, eurgbp}, 2},
		{"newer inverse", "USD", "GBP", "120.00", "2026-01-09", "60.00", []StatementQuote{usdgbp, eurusd, eurgbp, next}, 1},
		{"same date prefers direct", "USD", "GBP", "120.00", "2026-01-08", "60.00", []StatementQuote{{"GBP", "USD", "2", "2026-01-08", "manual"}, eurusd, eurgbp}, 1},
		{"no future quotes", "USD", "GBP", "120.00", "2026-01-07", "", []StatementQuote{eurusd, eurgbp}, 0},
		{"different dates", "USD", "GBP", "120.00", "2026-01-08", "", []StatementQuote{eurusd, {"EUR", "GBP", "0.80", "2026-01-07", "ECB"}}, 0},
		{"different sources", "USD", "GBP", "120.00", "2026-01-08", "", []StatementQuote{eurusd, {"EUR", "GBP", "0.80", "2026-01-08", "different"}}, 0},
		{"known zero", "EUR", "JPY", "0.00", "2026-01-01", "0", nil, 0},
		{"negative yen tie", "EUR", "JPY", "-0.50", "2026-01-08", "-1", []StatementQuote{{"EUR", "JPY", "1", "2026-01-08", "manual"}}, 1},
		{"three decimal currency", "EUR", "KWD", "1.01", "2026-01-08", "0.505", []StatementQuote{{"KWD", "EUR", "2", "2026-01-08", "manual"}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, path, known, err := convertCurrency(CurrencyAmount{tc.from, tc.amount}, tc.to, tc.date, indexCurrencyRates(tc.rates))
			if err != nil || known != (tc.want != "") || len(path) != tc.legs || got.Amount != tc.want {
				t.Fatalf("amount=%+v legs=%v known=%t err=%v", got, path, known, err)
			}
		})
	}
	for _, m := range []CurrencyAmount{{"JPY", "1.1"}, {"USD", "01.00"}, {"XYZ", "3"}, {"USD", "92233720368547758.08"}} {
		if _, err := m.minor(); err == nil {
			t.Fatal(m)
		}
	}
	if _, _, _, err := convertCurrency(CurrencyAmount{"USD", "92233720368547758.07"}, "EUR", "2026-01-08", indexCurrencyRates([]StatementQuote{{"USD", "EUR", "2", "2026-01-08", "manual"}})); err == nil {
		t.Fatal("accepted overflow")
	}
	if _, err := checkedCurrencySum(math.MinInt64, -1); err == nil {
		t.Fatal("accepted underflow")
	}
}

func TestCurrencyBudgetTransactions(t *testing.T) {
	h, _ := WithStore(memory.New())
	defer h.Close()
	ctx := t.Context()
	if _, err := h.SetReportingCurrency(ctx, ReportingCurrency{Currency: "EUR"}); err != nil {
		t.Fatal(err)
	}
	q := SaveCurrencyBudgetRecordsRequest{Accounts: []CurrencyAccount{{"cash", "2026-01-01", CurrencyAmount{"EUR", "100.00"}}, {"card", "2026-01-01", CurrencyAmount{"GBP", "-5.00"}}}, Targets: []CurrencyBudgetTarget{{Month: "2026-01", Category: "food", Target: CurrencyAmount{"GBP", "25.00"}}}}
	to := CurrencyAmount{"GBP", "8.00"}
	q.Postings = []CurrencyPosting{
		{ID: "shop", Date: "2026-01-08", Account: "cash", Kind: "expense", Amount: CurrencyAmount{"EUR", "20.00"}, Category: "food"},
		{ID: "refund", Date: "2026-01-08", Account: "cash", Kind: "refund", Amount: CurrencyAmount{"EUR", "2.50"}, Category: "food"},
		{ID: "pair", Date: "2026-01-09", Account: "cash", Kind: "transfer", Amount: CurrencyAmount{"EUR", "10.00"}, To: "card", Received: &to},
	}
	for i := 0; i < 2; i++ {
		s, err := h.SaveCurrencyBudgetRecords(ctx, q)
		if err != nil || i == 0 && s.Saved != 6 || i == 1 && s.Unchanged != 6 {
			t.Fatal(s, err)
		}
	}
	rate := StatementQuote{"EUR", "GBP", "0.80", "2026-01-08", "custodian"}
	newRate := StatementQuote{"EUR", "GBP", "0.90", "2026-01-31", "custodian"}
	if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{Rates: []StatementQuote{rate}}); err != nil {
		t.Fatal(err)
	}
	collision := rate
	collision.Rate = "0.70"
	if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{Rates: []StatementQuote{newRate, collision}}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatal(err)
	}
	got, err := h.HouseholdCurrencyReport(ctx, HouseholdCurrencyReportRequest{"2026-01-31"})
	if err != nil || got.NetWorth.Value.Amount != "76.25" || len(got.Postings) != 2 || got.Categories[0].RemainingNative.Value.Amount != "11.00" || got.Categories[0].Remaining.Value.Amount != "13.75" {
		t.Fatalf("%+v %v", got, err)
	}
	if got.MissingAccountCount != 0 || len(got.Accounts) != 2 || got.Accounts[0].Native.Amount != "3.00" || got.Accounts[1].Native.Amount != "72.50" {
		t.Fatalf("%+v", got.Accounts)
	}
	bad := q.Postings[2]
	bad.ID = "bad"
	bad.To = bad.Account
	if _, err = h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{Postings: []CurrencyPosting{bad}}); err == nil {
		t.Fatal("same-account transfer accepted")
	}
	edit := q.Targets[0]
	old := edit.Target
	edit.Previous = &old
	edit.Target.Amount = "30.00"
	if _, err = h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{Targets: []CurrencyBudgetTarget{edit}}); err != nil {
		t.Fatal(err)
	}
	edit.Target.Amount = "31.00"
	if _, err = h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{Targets: []CurrencyBudgetTarget{edit}}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatal(err)
	}
}
func TestCurrencyReportFromExistingBankEvidence(t *testing.T) {
	raw := budget.Plan{Balance: &budget.SavedBalance{Balance: budget.Balance{Date: "2026-01-01", Cents: 10000}}, BankPostings: []budget.BankPosting{
		{Destination: "checking", FITID: "grocer", Date: "2026-01-02", Cents: -2000, Allocations: []budget.PostingAllocation{{Category: "food", Cents: 2000}}},
		{Destination: "checking", FITID: "to-card", Date: "2026-01-03", Cents: -500, TransferID: "pair", CardPayment: true},
		{Destination: "card", FITID: "payment", Date: "2026-01-03", Cents: 500, CreditCard: true, TransferID: "pair", CardPayment: true},
	}, BankLedgerBalances: []budget.BankLedgerBalance{{Destination: "card", Date: "2026-01-01", Cents: -1000}}}
	b := currencyReportBuilder{result: HouseholdCurrencyReport{AsOf: "2026-01-31", Currency: "USD"}, targets: map[string]CurrencyAmount{"food": {"USD", "25.00"}}}
	if err := b.existingBudget(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
	if err := b.finish(); err != nil {
		t.Fatal(err)
	}
	if b.result.NetWorth.Value.Amount != "70.00" || len(b.result.Accounts) != 2 || len(b.result.Postings) != 1 || b.result.Categories[0].Remaining.Value.Amount != "5.00" {
		t.Fatalf("%+v", b.result)
	}
	raw.BankLedgerBalances = append(raw.BankLedgerBalances, budget.BankLedgerBalance{Destination: "checking", Date: "2026-01-04", Cents: 7500})
	b.result = HouseholdCurrencyReport{AsOf: "2026-01-31", Currency: "USD"}
	if err := b.existingBudget(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
	if err := b.finish(); err != nil {
		t.Fatal(err)
	}
	if b.result.NetWorth.Value.Amount != "70.00" || b.result.Accounts[1].Source != "budget-opening" || len(b.result.Accounts[1].Components) != 1 || b.result.Accounts[1].Components[0].Native.Amount != "75.00" {
		t.Fatal(b.result)
	}

	// Multi-category USD split expands across categories without double-counting account cash.
	splitRaw := budget.Plan{
		Balance: &budget.SavedBalance{Balance: budget.Balance{Date: "2026-01-01", Cents: 20000}},
		BankPostings: []budget.BankPosting{{
			Destination: "checking",
			FITID:       "split-usd",
			Date:        "2026-01-05",
			Cents:       -14000,
			Allocations: []budget.PostingAllocation{
				{Category: "food", Cents: 9000},
				{Category: "household", Cents: 5000},
			},
		}},
	}
	sb := currencyReportBuilder{result: HouseholdCurrencyReport{AsOf: "2026-01-31", Currency: "USD"}}
	if err := sb.existingBudget(t.Context(), splitRaw); err != nil {
		t.Fatal(err)
	}
	if err := sb.finish(); err != nil {
		t.Fatal(err)
	}
	if sb.result.NetWorth.Value.Amount != "60.00" || len(sb.result.Categories) != 2 {
		t.Fatalf("unexpected multi-category USD split currency report: %+v", sb.result)
	}
	catTotals := map[string]string{}
	for _, c := range sb.result.Categories {
		catTotals[c.Category] = c.Spending.Value.Amount
	}
	if catTotals["food"] != "90.00" || catTotals["household"] != "50.00" {
		t.Fatalf("expected food=90.00 and household=50.00, got %+v", catTotals)
	}
}

func TestCurrencyAccountIdentityAndObservedZero(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []string{"loan", "invest", "bank"} {
		for _, nativeFirst := range []bool{true, false} {
			h, _ := WithStore(memory.New())
			native := func() error {
				_, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{Accounts: []CurrencyAccount{{"shared-id", "2026-01-01", CurrencyAmount{"EUR", "0.00"}}}})
				return err
			}
			legacy := func() error {
				switch kind {
				case "loan":
					_, err := h.SaveLenderLoan(ctx, LenderLoan{ID: "shared-id", Date: "2026-01-01", Principal: USDFromCents(10000)})
					return err
				case "invest":
					_, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: InvestmentAccount{ID: "shared-id", Name: "Shared", Institution: "Example", Kind: "brokerage", AsOf: "2026-01-01", Owners: []string{"Robin"}, Balance: KnownBalance(USDFromCents(10000))}})
					return err
				default:
					q := testFXBankRequest()
					q.Destination = "shared-id"
					_, err := h.ImportBankStatement(ctx, q)
					return err
				}
			}
			first, second := legacy, native
			if nativeFirst {
				first, second = native, legacy
			}
			if err := first(); err != nil {
				t.Fatal(kind, nativeFirst, err)
			}
			if err := second(); err == nil {
				t.Fatal("accepted duplicate ID", kind, nativeFirst)
			}
			if nativeFirst {
				r, err := h.HouseholdCurrencyReport(ctx, HouseholdCurrencyReportRequest{"2026-01-01"})
				if err != nil || r.NetWorth.Value == nil || r.NetWorth.Value.Amount != "0.00" {
					t.Fatal(r, err)
				}
			}
			h.Close()
		}
	}
}

func testFXBankRequest() BankStatementRequest {
	return BankStatementRequest{BankID: "demo", AccountID: "100", Destination: "checking", Statement: "Date,Payee,Amount,Ref\n2026-01-10,Household transfer,-120.00,FX1\n2026-01-22,Returned funds,24.00,FX2\n", CSVMapping: &BankCSVMapping{Currency: "USD", DateFormat: "YYYY-MM-DD", DateColumn: "Date", PayeeColumn: "Payee", AmountColumn: "Amount", ReferenceColumn: "Ref"}}
}
func TestCurrencyMixedBankTransfers(t *testing.T) {
	ctx := t.Context()
	h, _ := WithStore(memory.New())
	defer h.Close()
	if _, err := h.ImportBankStatement(ctx, testFXBankRequest()); err != nil {
		t.Fatal(err)
	}
	eur := CurrencyAmount{"EUR", "100.00"}
	q := SaveCurrencyBudgetRecordsRequest{Accounts: []CurrencyAccount{{"eu", "2026-01-01", CurrencyAmount{"EUR", "0.00"}}}, Postings: []CurrencyPosting{{ID: "x", Date: "2026-01-12", Account: "checking", Kind: "transfer", To: "eu", Amount: CurrencyAmount{"USD", "120.00"}, Received: &eur, BankLeg: &CurrencyBankLeg{"FX1", "2026-01-10"}}}}
	if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{Rates: []StatementQuote{{"EUR", "USD", "1.20", "2026-01-01", "bank"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveCurrencyBudgetRecords(ctx, q); err != nil {
		t.Fatal(err)
	}
	if s, err := h.SaveCurrencyBudgetRecords(ctx, q); err != nil || s.Unchanged != 2 {
		t.Fatal(s, err)
	}
	spending, err := h.CategorySpending(ctx, CategorySpendingRequest{"2026-01"})
	if err != nil || spending.Net.Cents() != 0 {
		t.Fatal(spending, err)
	}
	close := USDFromCents(10400)
	j, err := h.ExportBankJournal(ctx, BankJournalRequest{Destination: "checking", Opening: &DatedCash{Date: "2026-01-01", Amount: USDFromCents(20000)}, Through: "2026-01-31", BankClose: &close})
	if err != nil || !strings.Contains(j.Journal, "Equity:Clearing:Transfers") || strings.Contains(j.Journal, "Expenses:Uncategorized") {
		t.Fatal(j, err)
	}
	replay := q.Postings[0]
	replay.ID = "other"
	if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{Postings: []CurrencyPosting{replay}}); err == nil {
		t.Fatal("second claim on same bank leg")
	}
	rec := CurrencyAmount{"USD", "24.00"}
	reverse := CurrencyPosting{ID: "back", Date: "2026-01-20", Kind: "transfer", Account: "eu", To: "checking", Amount: CurrencyAmount{"EUR", "20.00"}, Received: &rec, BankLeg: &CurrencyBankLeg{"FX2", "2026-01-22"}}
	if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{Postings: []CurrencyPosting{reverse}}); err != nil {
		t.Fatal(err)
	}
	for _, date := range []string{"2026-01-11", "2026-01-21", "2026-01-31"} {
		r, err := h.HouseholdCurrencyReport(ctx, HouseholdCurrencyReportRequest{date})
		if err != nil || len(r.Postings) != 0 {
			t.Fatal(date, r, err)
		}
		expected := "120.00"
		if date == "2026-01-31" {
			expected = "96.00"
		}
		if r.KnownNetWorth.Amount != expected {
			t.Fatal(date, r)
		}
	}
	if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{UnlinkBankTransfers: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	spending, err = h.CategorySpending(ctx, CategorySpendingRequest{"2026-01"})
	if err != nil || spending.Net.Cents() != 12000 {
		t.Fatal(spending, err)
	}
	bad := q.Postings[0]
	bad.BankLeg = &CurrencyBankLeg{"FX1", "2026-01-11"}
	if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{Postings: []CurrencyPosting{bad}}); err == nil {
		t.Fatal("different settlement date")
	}
	bad.BankLeg = q.Postings[0].BankLeg
	bad.Amount.Amount = "119.99"
	if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{Postings: []CurrencyPosting{bad}}); err == nil {
		t.Fatal("different signed amount")
	}
}

func TestCurrencyPostingSplitAllocations(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	if _, err := h.SetReportingCurrency(ctx, ReportingCurrency{Currency: "EUR"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{Rates: []StatementQuote{
		{BaseCurrency: "EUR", QuoteCurrency: "JPY", Rate: "200", Date: "2026-01-01", Source: "synthetic"},
	}}); err != nil {
		t.Fatal(err)
	}

	baseReq := SaveCurrencyBudgetRecordsRequest{
		Accounts: []CurrencyAccount{
			{ID: "euro-cash", Date: "2026-01-01", Opening: CurrencyAmount{"EUR", "200.00"}},
			{ID: "yen-cash", Date: "2026-01-01", Opening: CurrencyAmount{"JPY", "5000"}},
		},
		Targets: []CurrencyBudgetTarget{
			{Month: "2026-01", Category: "groceries", Target: CurrencyAmount{"EUR", "100.00"}},
		},
		Postings: []CurrencyPosting{
			// Existing single-category record remains supported alongside splits.
			{ID: "eur-single", Date: "2026-01-05", Account: "euro-cash", Kind: "expense", Amount: CurrencyAmount{"EUR", "10.00"}, Category: "dining"},
			{
				ID:      "eur-split",
				Date:    "2026-01-10",
				Account: "euro-cash",
				Kind:    "expense",
				Amount:  CurrencyAmount{"EUR", "140.00"},
				Allocations: []CurrencyPostingAllocation{
					{Category: "household", Amount: CurrencyAmount{"EUR", "50.00"}},
					{Category: "groceries", Amount: CurrencyAmount{"EUR", "90.00"}},
				},
			},
			{
				ID:      "jpy-split",
				Date:    "2026-01-10",
				Account: "yen-cash",
				Kind:    "expense",
				Amount:  CurrencyAmount{"JPY", "1500"},
				Allocations: []CurrencyPostingAllocation{
					{Category: "groceries", Amount: CurrencyAmount{"JPY", "1000"}},
					{Category: "household", Amount: CurrencyAmount{"JPY", "500"}},
				},
			},
		},
	}
	res, err := h.SaveCurrencyBudgetRecords(ctx, baseReq)
	if err != nil || res.Saved != 6 || res.Unchanged != 0 {
		t.Fatalf("initial save = %+v, err=%v", res, err)
	}

	// Replaying with canonicalized (reordered) allocations is idempotent.
	replay := baseReq.Postings[1]
	replay.Allocations = []CurrencyPostingAllocation{
		{Category: "groceries", Amount: CurrencyAmount{"EUR", "90.00"}},
		{Category: "household", Amount: CurrencyAmount{"EUR", "50.00"}},
	}
	if s, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{Postings: []CurrencyPosting{replay}}); err != nil || s.Saved != 0 || s.Unchanged != 1 {
		t.Fatalf("idempotent reordered replay = %+v, err=%v", s, err)
	}

	// Conflicting split for an existing posting ID fails with ErrRevisionConflict.
	conflict := replay
	conflict.Allocations = []CurrencyPostingAllocation{
		{Category: "groceries", Amount: CurrencyAmount{"EUR", "80.00"}},
		{Category: "household", Amount: CurrencyAmount{"EUR", "60.00"}},
	}
	if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{Postings: []CurrencyPosting{conflict}}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict, got %v", err)
	}

	got, err := h.HouseholdCurrencyReport(ctx, HouseholdCurrencyReportRequest{AsOf: "2026-01-11"})
	if err != nil {
		t.Fatal(err)
	}
	acctNative := map[string]CurrencyAmount{}
	for _, a := range got.Accounts {
		if a.Native != nil {
			acctNative[a.ID] = *a.Native
		}
	}
	// Single deduction per account: 200.00 - 10.00 - 140.00 = 50.00 EUR; 5000 - 1500 = 3500 JPY.
	if acctNative["euro-cash"] != (CurrencyAmount{"EUR", "50.00"}) {
		t.Fatalf("euro-cash balance = %+v, want 50.00 EUR", acctNative["euro-cash"])
	}
	if acctNative["yen-cash"] != (CurrencyAmount{"JPY", "3500"}) {
		t.Fatalf("yen-cash balance = %+v, want 3500 JPY", acctNative["yen-cash"])
	}
	// Net worth: 50.00 EUR + 3500/200 (17.50 EUR) = 67.50 EUR.
	if got.NetWorth.Value == nil || got.NetWorth.Value.Amount != "67.50" {
		t.Fatalf("netWorth = %+v, want 67.50 EUR", got.NetWorth)
	}
	catSpend := map[string]string{}
	var groceriesRow CurrencyCategory
	for _, c := range got.Categories {
		catSpend[c.Category] = c.Spending.Value.Amount
		if c.Category == "groceries" {
			groceriesRow = c
		}
	}
	// groceries: 90.00 EUR + 1000/200 (5.00 EUR) = 95.00 EUR; household: 50.00 + 500/200 (2.50) = 52.50 EUR; dining: 10.00 EUR.
	if catSpend["dining"] != "10.00" || catSpend["groceries"] != "95.00" || catSpend["household"] != "52.50" {
		t.Fatalf("category totals = %+v", catSpend)
	}
	if groceriesRow.RemainingNative == nil || groceriesRow.RemainingNative.Value == nil || groceriesRow.RemainingNative.Value.Amount != "5.00" {
		t.Fatalf("groceries remainingNative = %+v, want 5.00 EUR", groceriesRow.RemainingNative)
	}
	if len(got.Postings) != 5 {
		t.Fatalf("expected 5 expanded spending lines, got %d: %+v", len(got.Postings), got.Postings)
	}

	// Verify JPY reporting shows exact native JPY split amounts (1000 + 500) alongside converted EUR lines.
	if _, err := h.SetReportingCurrency(ctx, ReportingCurrency{Currency: "JPY"}); err != nil {
		t.Fatal(err)
	}
	gotJPY, err := h.HouseholdCurrencyReport(ctx, HouseholdCurrencyReportRequest{AsOf: "2026-01-11"})
	if err != nil {
		t.Fatal(err)
	}
	jpyLines := map[string]CurrencyAmount{}
	for _, line := range gotJPY.Postings {
		if line.ID == "jpy-split" {
			jpyLines[line.Category] = line.Native
		}
	}
	if jpyLines["groceries"] != (CurrencyAmount{"JPY", "1000"}) || jpyLines["household"] != (CurrencyAmount{"JPY", "500"}) {
		t.Fatalf("unexpected JPY split lines: %+v", jpyLines)
	}
	// Restore EUR reporting currency and test a native split refund.
	if _, err := h.SetReportingCurrency(ctx, ReportingCurrency{Currency: "EUR"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{
		Postings: []CurrencyPosting{{
			ID:      "eur-split-refund",
			Date:    "2026-01-12",
			Account: "euro-cash",
			Kind:    "refund",
			Amount:  CurrencyAmount{"EUR", "30.00"},
			Allocations: []CurrencyPostingAllocation{
				{Category: "groceries", Amount: CurrencyAmount{"EUR", "20.00"}},
				{Category: "household", Amount: CurrencyAmount{"EUR", "10.00"}},
			},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	afterRefund, err := h.HouseholdCurrencyReport(ctx, HouseholdCurrencyReportRequest{AsOf: "2026-01-31"})
	if err != nil {
		t.Fatal(err)
	}
	// euro-cash increases once by +30.00 EUR -> 80.00 EUR; netWorth -> 80.00 + 17.50 = 97.50 EUR.
	if afterRefund.NetWorth.Value == nil || afterRefund.NetWorth.Value.Amount != "97.50" {
		t.Fatalf("afterRefund netWorth = %+v, want 97.50 EUR", afterRefund.NetWorth)
	}
	catSpend = map[string]string{}
	for _, c := range afterRefund.Categories {
		catSpend[c.Category] = c.Spending.Value.Amount
		if c.Category == "groceries" && (c.RemainingNative == nil || c.RemainingNative.Value == nil || c.RemainingNative.Value.Amount != "25.00") {
			t.Fatalf("groceries remaining after refund = %+v, want 25.00 EUR", c.RemainingNative)
		}
	}
	if catSpend["dining"] != "10.00" || catSpend["groceries"] != "75.00" || catSpend["household"] != "42.50" {
		t.Fatalf("category totals after refund = %+v", catSpend)
	}

	// Verify all invalid split inputs return ErrInvalidInput + exact RFC 6901 JSON pointer + zero mutation.
	jpyReceived := CurrencyAmount{"JPY", "1000"}
	invalidCases := []struct {
		name        string
		posting     CurrencyPosting
		wantPointer string
	}{
		{
			name: "both category and allocations",
			posting: CurrencyPosting{
				ID: "bad-both", Date: "2026-01-15", Account: "euro-cash", Kind: "expense",
				Amount: CurrencyAmount{"EUR", "140.00"}, Category: "groceries",
				Allocations: []CurrencyPostingAllocation{
					{Category: "groceries", Amount: CurrencyAmount{"EUR", "90.00"}},
					{Category: "household", Amount: CurrencyAmount{"EUR", "50.00"}},
				},
			},
			wantPointer: "/postings/1/allocations",
		},
		{
			name: "both category and empty allocations",
			posting: CurrencyPosting{
				ID: "bad-both-empty", Date: "2026-01-15", Account: "euro-cash", Kind: "expense",
				Amount: CurrencyAmount{"EUR", "10.00"}, Category: "groceries",
				Allocations: []CurrencyPostingAllocation{},
			},
			wantPointer: "/postings/1/allocations",
		},
		{
			name: "empty allocations without category",
			posting: CurrencyPosting{
				ID: "bad-empty", Date: "2026-01-15", Account: "euro-cash", Kind: "expense",
				Amount: CurrencyAmount{"EUR", "10.00"}, Allocations: []CurrencyPostingAllocation{},
			},
			wantPointer: "/postings/1/allocations",
		},
		{
			name: "mismatched currency EUR vs USD",
			posting: CurrencyPosting{
				ID: "bad-cur-eur", Date: "2026-01-15", Account: "euro-cash", Kind: "expense",
				Amount: CurrencyAmount{"EUR", "140.00"},
				Allocations: []CurrencyPostingAllocation{
					{Category: "groceries", Amount: CurrencyAmount{"EUR", "90.00"}},
					{Category: "household", Amount: CurrencyAmount{"USD", "50.00"}},
				},
			},
			wantPointer: "/postings/1/allocations/1/amount",
		},
		{
			name: "mismatched currency JPY vs EUR",
			posting: CurrencyPosting{
				ID: "bad-cur-jpy", Date: "2026-01-15", Account: "yen-cash", Kind: "expense",
				Amount: CurrencyAmount{"JPY", "1500"},
				Allocations: []CurrencyPostingAllocation{
					{Category: "groceries", Amount: CurrencyAmount{"JPY", "1000"}},
					{Category: "household", Amount: CurrencyAmount{"EUR", "5.00"}},
				},
			},
			wantPointer: "/postings/1/allocations/1/amount",
		},
		{
			name: "duplicate category",
			posting: CurrencyPosting{
				ID: "bad-dup", Date: "2026-01-15", Account: "euro-cash", Kind: "expense",
				Amount: CurrencyAmount{"EUR", "140.00"},
				Allocations: []CurrencyPostingAllocation{
					{Category: "groceries", Amount: CurrencyAmount{"EUR", "90.00"}},
					{Category: "groceries", Amount: CurrencyAmount{"EUR", "50.00"}},
				},
			},
			wantPointer: "/postings/1/allocations/1/category",
		},
		{
			name: "invalid category syntax",
			posting: CurrencyPosting{
				ID: "bad-cat", Date: "2026-01-15", Account: "euro-cash", Kind: "expense",
				Amount: CurrencyAmount{"EUR", "140.00"},
				Allocations: []CurrencyPostingAllocation{
					{Category: "Groceries", Amount: CurrencyAmount{"EUR", "90.00"}},
					{Category: "household", Amount: CurrencyAmount{"EUR", "50.00"}},
				},
			},
			wantPointer: "/postings/1/allocations/0/category",
		},
		{
			name: "zero minor units EUR",
			posting: CurrencyPosting{
				ID: "bad-zero-eur", Date: "2026-01-15", Account: "euro-cash", Kind: "expense",
				Amount: CurrencyAmount{"EUR", "140.00"},
				Allocations: []CurrencyPostingAllocation{
					{Category: "groceries", Amount: CurrencyAmount{"EUR", "140.00"}},
					{Category: "household", Amount: CurrencyAmount{"EUR", "0.00"}},
				},
			},
			wantPointer: "/postings/1/allocations/1/amount",
		},
		{
			name: "negative minor units mixed-sign EUR",
			posting: CurrencyPosting{
				ID: "bad-neg-eur", Date: "2026-01-15", Account: "euro-cash", Kind: "expense",
				Amount: CurrencyAmount{"EUR", "140.00"},
				Allocations: []CurrencyPostingAllocation{
					{Category: "groceries", Amount: CurrencyAmount{"EUR", "150.00"}},
					{Category: "household", Amount: CurrencyAmount{"EUR", "-10.00"}},
				},
			},
			wantPointer: "/postings/1/allocations/1/amount",
		},
		{
			name: "zero minor units JPY",
			posting: CurrencyPosting{
				ID: "bad-zero-jpy", Date: "2026-01-15", Account: "yen-cash", Kind: "expense",
				Amount: CurrencyAmount{"JPY", "1500"},
				Allocations: []CurrencyPostingAllocation{
					{Category: "groceries", Amount: CurrencyAmount{"JPY", "1500"}},
					{Category: "household", Amount: CurrencyAmount{"JPY", "0"}},
				},
			},
			wantPointer: "/postings/1/allocations/1/amount",
		},
		{
			name: "off-by-1-cent under EUR",
			posting: CurrencyPosting{
				ID: "bad-sum-eur-under", Date: "2026-01-15", Account: "euro-cash", Kind: "expense",
				Amount: CurrencyAmount{"EUR", "140.00"},
				Allocations: []CurrencyPostingAllocation{
					{Category: "groceries", Amount: CurrencyAmount{"EUR", "90.00"}},
					{Category: "household", Amount: CurrencyAmount{"EUR", "49.99"}},
				},
			},
			wantPointer: "/postings/1/allocations",
		},
		{
			name: "off-by-1-cent over EUR",
			posting: CurrencyPosting{
				ID: "bad-sum-eur-over", Date: "2026-01-15", Account: "euro-cash", Kind: "expense",
				Amount: CurrencyAmount{"EUR", "140.00"},
				Allocations: []CurrencyPostingAllocation{
					{Category: "groceries", Amount: CurrencyAmount{"EUR", "90.00"}},
					{Category: "household", Amount: CurrencyAmount{"EUR", "50.01"}},
				},
			},
			wantPointer: "/postings/1/allocations",
		},
		{
			name: "off-by-1-yen under JPY",
			posting: CurrencyPosting{
				ID: "bad-sum-jpy-under", Date: "2026-01-15", Account: "yen-cash", Kind: "expense",
				Amount: CurrencyAmount{"JPY", "1500"},
				Allocations: []CurrencyPostingAllocation{
					{Category: "groceries", Amount: CurrencyAmount{"JPY", "1000"}},
					{Category: "household", Amount: CurrencyAmount{"JPY", "499"}},
				},
			},
			wantPointer: "/postings/1/allocations",
		},
		{
			name: "off-by-1-yen over JPY",
			posting: CurrencyPosting{
				ID: "bad-sum-jpy-over", Date: "2026-01-15", Account: "yen-cash", Kind: "expense",
				Amount: CurrencyAmount{"JPY", "1500"},
				Allocations: []CurrencyPostingAllocation{
					{Category: "groceries", Amount: CurrencyAmount{"JPY", "1000"}},
					{Category: "household", Amount: CurrencyAmount{"JPY", "501"}},
				},
			},
			wantPointer: "/postings/1/allocations",
		},
		{
			name: "allocations on income",
			posting: CurrencyPosting{
				ID: "bad-income", Date: "2026-01-15", Account: "euro-cash", Kind: "income",
				Amount: CurrencyAmount{"EUR", "10.00"},
				Allocations: []CurrencyPostingAllocation{
					{Category: "groceries", Amount: CurrencyAmount{"EUR", "10.00"}},
				},
			},
			wantPointer: "/postings/1/allocations",
		},
		{
			name: "allocations on transfer",
			posting: CurrencyPosting{
				ID: "bad-transfer", Date: "2026-01-15", Account: "euro-cash", To: "yen-cash", Kind: "transfer",
				Amount: CurrencyAmount{"EUR", "5.00"}, Received: &jpyReceived,
				Allocations: []CurrencyPostingAllocation{
					{Category: "groceries", Amount: CurrencyAmount{"EUR", "5.00"}},
				},
			},
			wantPointer: "/postings/1/allocations",
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			// Include a valid account and valid posting ahead of the invalid posting to assert full rollback (zero mutation).
			_, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{
				Accounts: []CurrencyAccount{{ID: "should-rollback", Date: "2026-01-01", Opening: CurrencyAmount{"EUR", "1.00"}}},
				Postings: []CurrencyPosting{
					{ID: "valid-before-bad", Date: "2026-01-14", Account: "euro-cash", Kind: "expense", Amount: CurrencyAmount{"EUR", "1.00"}, Category: "dining"},
					tc.posting,
				},
			})
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			ptr, ok := InputPointer(err)
			if !ok || ptr != tc.wantPointer {
				t.Fatalf("pointer = %q (ok=%t), want %q (err=%v)", ptr, ok, tc.wantPointer, err)
			}
			// Verify zero mutation.
			check, err := h.HouseholdCurrencyReport(ctx, HouseholdCurrencyReportRequest{AsOf: "2026-01-31"})
			if err != nil {
				t.Fatal(err)
			}
			if len(check.Accounts) != len(afterRefund.Accounts) || len(check.Postings) != len(afterRefund.Postings) || check.NetWorth.Value.Amount != afterRefund.NetWorth.Value.Amount {
				t.Fatalf("invalid batch mutated household state:\ngot=%+v\nwant=%+v", check, afterRefund)
			}
		})
	}
}
