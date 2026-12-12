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
	if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{[]StatementQuote{rate}}); err != nil {
		t.Fatal(err)
	}
	collision := rate
	collision.Rate = "0.70"
	if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{[]StatementQuote{newRate, collision}}); !errors.Is(err, ErrRevisionConflict) {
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
	if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{[]StatementQuote{{"EUR", "USD", "1.20", "2026-01-01", "bank"}}}); err != nil {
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
