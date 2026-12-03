package planning

import (
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
)

func TestSecurityAttributionCashAndTransfers(t *testing.T) {
	usd := USDFromCents
	mark := func(id, date string, value int64) InvestmentAccountDetail {
		return InvestmentAccountDetail{Account: InvestmentAccount{ID: id, AsOf: date, Balance: KnownBalance(usd(value)), Holdings: []InvestmentHolding{{Name: "Named", Symbol: "A", Value: usd(value)}}}, HoldingsStatus: "reconciled"}
	}
	const start, mid, end = "2025-01-01", "2025-01-15", "2025-02-01"
	q := PortfolioPerformanceRequest{AccountIDs: []string{"first", "second"}, From: start, Through: end, SecurityAttribution: "complete-records"}
	movement := &BrokerageLotMovement{Symbol: "A", TransferValue: usd(5000), Transfer: BrokerageLotTransferRequest{FromAccount: "first", ToAccount: "second", Date: mid}}
	moved := func(id string) InvestmentAccountDetail {
		return InvestmentAccountDetail{Account: InvestmentAccount{ID: id, AsOf: mid}, Transfer: movement}
	}
	fill := InvestmentAccountDetail{Account: InvestmentAccount{ID: "second", AsOf: mid}, Execution: &BrokerageExecution{Trade: BrokerageTrade{Symbol: "A", Side: "buy", Date: mid, Commission: usd(1)}, CashChange: usd(-2001)}}
	a := []InvestmentAccountDetail{mark("first", start, 5000), moved("first"), mark("first", end, 0)}
	b := []InvestmentAccountDetail{mark("second", start, 0), moved("second"), fill, mark("second", end, 7500)}
	flow := InvestmentFlow{FromAccount: "first", ToAccount: "second", Date: mid, Kind: "in-kind", Amount: usd(5000)}
	p := PortfolioPerformanceResult{Household: InvestmentPerformance{Opening: KnownBalance(usd(10000)), InvestmentGain: KnownBalance(usd(499))}, Flows: []InvestmentFlow{flow}}
	report, err := securityAttribution(q, [][]InvestmentAccountDetail{a, b}, p)
	if err != nil || len(report.Securities) != 1 {
		t.Fatal(report, err)
	}
	item := report.Securities[0]
	if item.NetInKindReceived != usd(0) || item.Gain != usd(499) || item.TradingAndDividendCash != usd(-2001) || item.OpeningPortfolioPoints == nil || *item.OpeningPortfolioPoints != 4.99 || report.RemainingGain != KnownBalance(usd(0)) {
		t.Fatal(report)
	}
	q.AccountIDs = []string{"second"}
	report, err = securityAttribution(q, [][]InvestmentAccountDetail{b}, p)
	if err != nil || report.Securities[0].NetInKindReceived != usd(5000) || report.Securities[0].Gain != usd(499) || report.Securities[0].OpeningPortfolioPoints != nil {
		t.Fatal(report, err)
	}
}

func TestSecurityAttributionRequiresRecords(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	a := InvestmentAccount{ID: "house", Name: "Household", Institution: "Synthetic", Kind: "brokerage", Owners: []string{"Sam"}, AsOf: "2025-01-01", Balance: KnownBalance(USDFromCents(10000)), Holdings: []InvestmentHolding{{Name: "Unnamed position", Value: USDFromCents(5000)}}}
	_, err = h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: a})
	if err != nil {
		t.Fatal(err)
	}
	a.AsOf = "2025-12-31"
	_, err = h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: a, Revision: 1})
	if err != nil {
		t.Fatal(err)
	}
	q := PortfolioPerformanceRequest{AccountIDs: []string{"house"}, From: "2025-01-01", Through: a.AsOf}
	ordinary, err := h.PortfolioPerformance(ctx, q)
	if err != nil || ordinary.SecurityAttribution != nil {
		t.Fatal(ordinary, err)
	}
	q.SecurityAttribution = "guess"
	if _, err = h.PortfolioPerformance(ctx, q); err == nil {
		t.Fatal("accepted unknown attribution mode")
	}
	q.SecurityAttribution = "complete-records"
	reported, err := h.PortfolioPerformance(ctx, q)
	if err != nil || reported.SecurityAttribution.Unavailable == "" || len(reported.SecurityAttribution.Securities) != 0 || reported.SecurityAttribution.RemainingGain != (Balance{}) {
		t.Fatal(reported, err)
	}
}
