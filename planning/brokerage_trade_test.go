package planning

import (
	"math"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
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

func TestFractionalTransfersConservePreviouslyRoundedCent(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	usd := USDFromCents
	micros, err := ParseShareQuantity("0.000100")
	if err != nil {
		t.Fatal(err)
	}
	half, err := ParseShareQuantity("0.000050")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"source", "first", "second"} {
		a := InvestmentAccount{ID: id, Name: id, Owners: []string{"Avery"}, Kind: "brokerage", Institution: id, AsOf: "2026-01-01", Balance: KnownBalance(usd(0))}
		if id == "source" {
			lot := &BrokerageLot{ID: "penny", Acquired: "2020-01-01"}
			lot.SetQuantity(micros)
			a.Holdings = []InvestmentHolding{{Name: "Micro", Symbol: "M", AssetClass: "us_equity", Value: usd(1), CostBasis: new(usd(1)), Lot: lot}}
			a.Balance = KnownBalance(usd(1))
		}
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: a}); err != nil {
			t.Fatal(err)
		}
	}
	for i, id := range []string{"first", "second"} {
		q := BrokerageLotTransferRequest{ID: "moved-" + id, Date: "2026-01-01", FromAccount: "source", ToAccount: id, FromRevision: RevisionFromInt64(int64(i + 1)), ToRevision: "1", LotID: "penny", Shares: half, Price: usd(10000)}
		r, err := h.TransferBrokerageLot(ctx, q)
		if err != nil || r.Movement.TransferValue.Cents() != int64(1-i) || r.Movement.AllocatedBasis.Cents() != int64(1-i) {
			t.Fatal(r, err)
		}
	}
}
