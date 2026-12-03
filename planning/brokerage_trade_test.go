package planning

import (
	"math"
	"testing"
)

func TestSpecificLotRoundingAndLimits(t *testing.T) {
	for _, a := range []struct{ basis, sold, held, want int64 }{{101, 1, 2, 51}, {50, 1, 1, 50}, {101, 1, 3, 34}, {math.MaxInt64, math.MaxInt64, math.MaxInt64, math.MaxInt64}} {
		if got := soldBasis(USDFromCents(a.basis), WholeShares(a.sold), WholeShares(a.held)).Cents(); got != a.want {
			t.Fatal(a, got)
		}
	}
	if _, err := shareValue(WholeShares(math.MaxInt64), USDFromCents(2)); err == nil {
		t.Fatal("overflow accepted")
	}
}

func TestExecutionMarksOnlyTradedSymbolAndSelectedLot(t *testing.T) {
	usd := USDFromCents
	firstBasis, secondBasis, otherBasis := usd(15101), usd(25000), usd(1000)
	a := InvestmentAccount{ID: "broker", Name: "Broker", Kind: "brokerage", Institution: "Example", Owners: []string{"Alex"}, AsOf: "2025-02-28", Balance: KnownBalance(usd(47000)), Holdings: []InvestmentHolding{
		{Name: "Cash", AssetClass: "cash", Value: usd(10000)},
		{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(18000), CostBasis: &firstBasis, Lot: &BrokerageLot{ID: "opening", Acquired: "2024-02-29", Shares: 3}},
		{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(18000), CostBasis: &secondBasis, Lot: &BrokerageLot{ID: "later", Acquired: "2024-03-01", Shares: 3}},
		{Name: "OTHER", Symbol: "OTHER", AssetClass: "us_equity", Value: usd(1000), CostBasis: &otherBasis, Lot: &BrokerageLot{ID: "other", Acquired: "2024-01-01", Shares: 1}},
	}}
	d, err := investmentDetail(a, 1)
	if err != nil {
		t.Fatal(err)
	}
	result, err := applyBrokerageTrade(d, BrokerageTrade{ID: "sell", Side: "sell", LotID: "opening", Date: "2025-03-01", Shares: 1, Symbol: "DEMO", Price: usd(7000), Commission: usd(100)})
	if err != nil {
		t.Fatal(err)
	}
	h := result.Account.Holdings
	if h[0].Value.Cents() != 16900 || h[1].Value.Cents() != 14000 || h[1].CostBasis.Cents() != 10067 || h[1].Term != "long" || h[2].Value.Cents() != 21000 || h[2].CostBasis.Cents() != 25000 || h[2].Term != "short" || h[3].Value.Cents() != 1000 || result.Execution.RealizedGain.Cents() != 1866 {
		t.Fatal(result)
	}
}
