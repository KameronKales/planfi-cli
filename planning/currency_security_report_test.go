package planning

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
)

func securityFXFixture(t *testing.T, name string, dest any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "examples", "security-currency", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(b, dest); err != nil {
		t.Fatal(err)
	}
}

func TestCurrencySecurityReport(t *testing.T) {
	for _, withPurchase := range []bool{false, true} {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close() })
		ctx := t.Context()
		var q CurrencySecurityReportRequest
		securityFXFixture(t, "report", &q)
		var rates SaveExchangeRatesRequest
		securityFXFixture(t, "rates", &rates)
		if _, err := h.SetReportingCurrency(ctx, ReportingCurrency{Currency: "GBP"}); err != nil {
			t.Fatal(err)
		}
		save := func(name string) {
			t.Helper()
			var v SaveInvestmentAccountRequest
			securityFXFixture(t, name, &v)
			if _, err := h.SaveInvestmentAccount(ctx, v); err != nil {
				t.Fatal(err)
			}
		}
		save("opening")
		if withPurchase {
			var v PostBrokerageTradeRequest
			securityFXFixture(t, "buy", &v)
			if _, err := h.PostBrokerageTrade(ctx, v); err != nil {
				t.Fatal(err)
			}
			save("after-purchase")
		} else {
			save("closing")
		}

		if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{Rates: rates.Rates[1:]}); err != nil {
			t.Fatal(err)
		}
		r, err := h.CurrencySecurityReport(ctx, q)
		if err != nil || r.FilteredGain.Status != "unknown" || !strings.Contains(r.Unavailable, q.From) || len(r.Rows) != 0 {
			t.Fatal(r, err)
		}
		if _, err := h.SaveExchangeRates(ctx, rates); err != nil {
			t.Fatal(err)
		}
		r, err = h.CurrencySecurityReport(ctx, q)
		if err != nil || len(r.Rows) != 1 || r.Currency != "GBP" {
			t.Fatal(r, err)
		}
		row := r.Rows[0]
		if r.HouseholdGain.Value.Amount != "-8.00" || row.Opening.Amount != "80.00" || row.AnnualizedMoneyWeightedReturn == nil {
			t.Fatal(r)
		}
		if withPurchase {
			if row.Closing.Amount != "112.00" || row.TradingAndDividendCash.Amount != "-37.50" || row.Gain.Amount != "-5.50" || r.RemainingGain.Value.Amount != "-2.50" || len(r.RateEvidence) != 3 || r.RateEvidence[1].Date != "2025-07-02" {
				t.Fatal(r)
			}
			// Substitute the reported root into the independent future-value equation.
			factor := 1 + *row.AnnualizedMoneyWeightedReturn
			if math.Abs(80*factor+37.50*math.Pow(factor, 182.0/365)-112) > 1e-6 {
				t.Fatal(row)
			}
		} else if row.Closing.Amount != "77.00" || row.Gain.Amount != "-3.00" || r.RemainingGain.Value.Amount != "-5.00" || math.Abs(*row.AnnualizedMoneyWeightedReturn+0.0375) > 1e-9 || len(r.RateEvidence) != 2 {
			t.Fatal(r)
		}
		if r.RateEvidence[0].Rates[0].Source != "Synthetic household statement" {
			t.Fatal(r.RateEvidence)
		}
		q.View.Outcome = "gain"
		r, err = h.CurrencySecurityReport(ctx, q)
		if err != nil || len(r.Rows) != 0 || r.FilteredGain.Value.Amount != "0.00" || r.SecurityCount != 1 {
			t.Fatal(r, err)
		}
		q.Currency = "USD"
		r, err = h.CurrencySecurityReport(ctx, q)
		if err != nil || len(r.Rows) != 1 || r.Rows[0].Gain.Amount != "10.00" || len(r.RateEvidence) != 0 {
			t.Fatal(r, err)
		}
		q.Currency = "INVALID"
		if _, err = h.CurrencySecurityReport(ctx, q); err == nil {
			t.Fatal("accepted unknown currency")
		}
		q.Currency = "GBP"
		q.CompleteRecords = false
		if _, err = h.CurrencySecurityReport(ctx, q); err == nil {
			t.Fatal("accepted incomplete records")
		}
	}
}

func TestCurrencySecurityExternalFlowAndPrecision(t *testing.T) {
	h, _ := WithStore(memory.New())
	defer h.Close()
	ctx := t.Context()
	var q CurrencySecurityReportRequest
	securityFXFixture(t, "report", &q)
	for _, n := range []string{"opening", "closing"} {
		var req SaveInvestmentAccountRequest
		securityFXFixture(t, n, &req)
		if _, err := h.SaveInvestmentAccount(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{ID: "outside", Date: "2025-07-02", ToAccount: "house", Amount: USDFromCents(1000)}); err != nil {
		t.Fatal(err)
	}
	// 1 USD = 100, 120, and 110 JPY. Account gain in yen equals 17,600−15,000−1,200.
	rates := SaveExchangeRatesRequest{}
	for i, day := range []string{q.From, "2025-07-02", q.Through} {
		rates.Rates = append(rates.Rates, StatementQuote{BaseCurrency: "USD", QuoteCurrency: "JPY", Date: day, Rate: []string{"100", "120", "110"}[i], Source: "Synthetic JPY observation"})
	}
	if _, err := h.SaveExchangeRates(ctx, rates); err != nil {
		t.Fatal(err)
	}
	q.Currency = "JPY"
	r, err := h.CurrencySecurityReport(ctx, q)
	if err != nil || r.HouseholdGain.Value.Amount != "1400" || r.Rows[0].Gain.Amount != "2100" || r.RemainingGain.Value.Amount != "-700" || r.Rows[0].OpeningPortfolioPoints != nil {
		t.Fatal(r, err)
	}
	q.AccountIDs = append(q.AccountIDs, q.AccountIDs[0])
	if _, err = h.CurrencySecurityReport(ctx, q); err == nil {
		t.Fatal("accepted duplicate account")
	}
}

func TestCurrencySecurityZeroRoundingAndDatedActivity(t *testing.T) {
	const first, middle, last = "2024-12-31", "2025-07-02", "2025-12-31"
	fx := &securityExchange{currency: "GBP", paths: map[string][]StatementQuote{}, rates: indexCurrencyRates([]StatementQuote{
		{BaseCurrency: "USD", QuoteCurrency: "GBP", Date: first, Rate: "0.80", Source: "Open"},
		{BaseCurrency: "USD", QuoteCurrency: "GBP", Date: middle, Rate: "0.75", Source: "Settlement"},
		{BaseCurrency: "USD", QuoteCurrency: "GBP", Date: last, Rate: "0.70", Source: "Close"},
	})}
	usd := USDFromCents
	mark := func(d string, n int64) InvestmentAccountDetail {
		return InvestmentAccountDetail{Account: InvestmentAccount{ID: "family", AsOf: d, Holdings: []InvestmentHolding{{Symbol: "A", Value: usd(n)}}}}
	}
	movement := &BrokerageLotMovement{Symbol: "A", TransferValue: usd(2000), Transfer: BrokerageLotTransferRequest{FromAccount: "outside", ToAccount: "family", Date: middle}}
	history := []InvestmentAccountDetail{mark(first, 10000),
		{Account: InvestmentAccount{ID: "family", AsOf: middle}, Transfer: movement},
		{Account: InvestmentAccount{ID: "family", AsOf: middle}, Dividend: &BrokerageDividendReceipt{Dividend: BrokerageDividend{Symbol: "A", Date: middle}, CashChange: usd(400)}},
		mark(last, 12500)}
	q := PortfolioPerformanceRequest{AccountIDs: []string{"family"}, From: first, Through: last}
	p := PortfolioPerformanceResult{Household: InvestmentPerformance{Opening: KnownBalance(usd(8000)), InvestmentGain: KnownBalance(usd(-450))}}
	result, err := securityAttribution(q, [][]InvestmentAccountDetail{history}, p, fx)
	if err != nil || len(result.Securities) != 1 {
		t.Fatal(result, err)
	}
	row := result.Securities[0]
	// £87.50−£80 + £3 distribution − £15 transferred-in principal = −£4.50.
	if row.NetInKindReceived.Cents() != 1500 || row.TradingAndDividendCash.Cents() != 300 || row.Gain.Cents() != -450 {
		t.Fatal(row)
	}
	zero, err := fx.translate(USD{}, "1900-01-01")
	if err != nil || zero.Cents() != 0 || len(fx.paths) != 3 {
		t.Fatal(zero, err, fx.paths)
	}
	fx.currency = "BHD"
	fx.rates = indexCurrencyRates([]StatementQuote{{BaseCurrency: "USD", QuoteCurrency: "BHD", Date: first, Rate: "0.35", Source: "Synthetic"}})
	for _, n := range []int64{-1, 1} {
		amount, err := fx.translate(usd(n), first)
		if err != nil || amount.Cents() != 4*n {
			t.Fatal(amount, err)
		}
	}
}
