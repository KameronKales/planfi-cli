package planning

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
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

func TestBrokerageLotHoldingTermBoundaries(t *testing.T) {
	cases := []struct {
		name string
		lot  BrokerageLot
		asOf string
		want string
	}{
		{
			name: "tacked-replacement-long",
			lot:  BrokerageLot{ID: "repl", Acquired: "2026-11-15", HoldingPeriodStart: "2025-06-01", Shares: 10},
			asOf: "2026-12-01",
			want: "long",
		},
		{
			name: "untacked-control-short",
			lot:  BrokerageLot{ID: "fresh", Acquired: "2026-11-15", Shares: 10},
			asOf: "2026-12-01",
			want: "short",
		},
		{
			name: "tacked-exact-one-year-anniversary-short",
			lot:  BrokerageLot{ID: "anniv", Acquired: "2026-11-15", HoldingPeriodStart: "2025-12-01", Shares: 10},
			asOf: "2026-12-01",
			want: "short",
		},
		{
			name: "tacked-day-after-anniversary-long",
			lot:  BrokerageLot{ID: "anniv-plus-1", Acquired: "2026-11-15", HoldingPeriodStart: "2025-12-01", Shares: 10},
			asOf: "2026-12-02",
			want: "long",
		},
		{
			name: "tacked-leap-day-before-anniversary-short",
			lot:  BrokerageLot{ID: "leap-short", Acquired: "2025-02-01", HoldingPeriodStart: "2024-02-29", Shares: 10},
			asOf: "2025-02-28",
			want: "short",
		},
		{
			name: "tacked-leap-day-after-anniversary-long",
			lot:  BrokerageLot{ID: "leap-long", Acquired: "2025-02-01", HoldingPeriodStart: "2024-02-29", Shares: 10},
			asOf: "2025-03-01",
			want: "long",
		},
		{
			name: "tacked-equals-acquired-short",
			lot:  BrokerageLot{ID: "same-short", Acquired: "2025-12-01", HoldingPeriodStart: "2025-12-01", Shares: 10},
			asOf: "2026-12-01",
			want: "short",
		},
		{
			name: "tacked-equals-acquired-long",
			lot:  BrokerageLot{ID: "same-long", Acquired: "2025-12-01", HoldingPeriodStart: "2025-12-01", Shares: 10},
			asOf: "2026-12-02",
			want: "long",
		},
		{
			name: "inherited-always-long",
			lot:  BrokerageLot{ID: "estate", Acquired: "2026-11-15", AcquisitionType: BrokerageInherited, Shares: 10},
			asOf: "2026-12-01",
			want: "long",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.lot.holdingTerm(tc.asOf); got != tc.want {
				t.Fatalf("holdingTerm(%s) = %q, want %q", tc.asOf, got, tc.want)
			}
		})
	}
}

func TestBrokerageLotTackedJSONAndValidation(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Ordinary lot omits new optional fields on wire (100% backward-compatible).
	plain := BrokerageLot{ID: "plain", Acquired: "2026-11-15", Shares: 5}
	rawPlain, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawPlain), "holdingPeriodStart") || strings.Contains(string(rawPlain), "washSaleBasisAdjustment") {
		t.Fatalf("ordinary lot serialized optional wash-sale fields: %s", rawPlain)
	}

	// Zero washSaleBasisAdjustment stays observable when explicitly provided.
	zero := USDFromCents(0)
	tacked := BrokerageLot{ID: "repl", Acquired: "2026-11-15", HoldingPeriodStart: "2025-06-01", WashSaleBasisAdjustment: &zero, Shares: 5}
	rawTacked, err := json.Marshal(tacked)
	if err != nil {
		t.Fatal(err)
	}
	var decoded BrokerageLot
	if err := json.Unmarshal(rawTacked, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.equal(tacked) || decoded.WashSaleBasisAdjustment == nil || decoded.WashSaleBasisAdjustment.Cents() != 0 {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", decoded, tacked)
	}

	// Explicit empty string or null holdingPeriodStart fails JSON unmarshal with exact pointer.
	for _, raw := range []string{
		`{"id":"x","acquired":"2026-11-15","holdingPeriodStart":"","shares":1}`,
		`{"id":"x","acquired":"2026-11-15","holdingPeriodStart":null,"shares":1}`,
	} {
		var bad BrokerageLot
		err := json.Unmarshal([]byte(raw), &bad)
		if !errors.Is(err, contractjson.ErrInvalidInput) {
			t.Fatalf("%s: expected ErrInvalidInput, got %v", raw, err)
		}
		if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/holdingPeriodStart" {
			t.Fatalf("%s: expected pointer /holdingPeriodStart, got %q (%v)", raw, ptr, err)
		}
	}

	usd := USDFromCents
	makeAccount := func(lot *BrokerageLot, basis USD) InvestmentAccount {
		return InvestmentAccount{
			ID: "broker", Name: "Broker", Kind: "brokerage", Institution: "Example",
			Owners: []string{"Alex"}, AsOf: "2026-12-01", Balance: KnownBalance(usd(85000)),
			Holdings: []InvestmentHolding{{
				Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity",
				Value: usd(85000), CostBasis: &basis, Lot: lot,
			}},
		}
	}

	negAdj := usd(-100)
	invalidCases := []struct {
		name    string
		lot     *BrokerageLot
		basis   USD
		pointer string
	}{
		{
			name:    "holdingPeriodStart-after-acquired",
			lot:     &BrokerageLot{ID: "bad-after", Acquired: "2026-11-15", HoldingPeriodStart: "2026-11-16", Shares: 10},
			basis:   usd(100000),
			pointer: "/account/holdings/0/lot/holdingPeriodStart",
		},
		{
			name:    "holdingPeriodStart-non-leap-feb-29",
			lot:     &BrokerageLot{ID: "bad-feb29", Acquired: "2026-11-15", HoldingPeriodStart: "2025-02-29", Shares: 10},
			basis:   usd(100000),
			pointer: "/account/holdings/0/lot/holdingPeriodStart",
		},
		{
			name:    "holdingPeriodStart-malformed-month",
			lot:     &BrokerageLot{ID: "bad-month", Acquired: "2026-11-15", HoldingPeriodStart: "2025-13-01", Shares: 10},
			basis:   usd(100000),
			pointer: "/account/holdings/0/lot/holdingPeriodStart",
		},
		{
			name:    "holdingPeriodStart-unpadded",
			lot:     &BrokerageLot{ID: "bad-pad", Acquired: "2026-11-15", HoldingPeriodStart: "2025-6-1", Shares: 10},
			basis:   usd(100000),
			pointer: "/account/holdings/0/lot/holdingPeriodStart",
		},
		{
			name:    "holdingPeriodStart-text",
			lot:     &BrokerageLot{ID: "bad-text", Acquired: "2026-11-15", HoldingPeriodStart: "not-a-date", Shares: 10},
			basis:   usd(100000),
			pointer: "/account/holdings/0/lot/holdingPeriodStart",
		},
		{
			name:    "washSaleBasisAdjustment-negative",
			lot:     &BrokerageLot{ID: "bad-neg", Acquired: "2026-11-15", HoldingPeriodStart: "2025-06-01", WashSaleBasisAdjustment: &negAdj, Shares: 10},
			basis:   usd(100000),
			pointer: "/account/holdings/0/lot/washSaleBasisAdjustment",
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: makeAccount(tc.lot, tc.basis)})
			if !errors.Is(err, contractjson.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if ptr, ok := contractjson.Pointer(err); !ok || ptr != tc.pointer {
				t.Fatalf("expected pointer %q, got %q (err: %v)", tc.pointer, ptr, err)
			}
		})
	}
}

func TestTackedReplacementLotPartialSaleSplitTransferAndReconcile(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	usd := USDFromCents
	basis := usd(100007)
	washAdj := usd(20003)
	account := InvestmentAccount{
		ID: "primary", Name: "Primary", Kind: "brokerage", Institution: "Example",
		Owners: []string{"Alex"}, AsOf: "2026-12-01", Balance: KnownBalance(usd(90000)),
		Holdings: []InvestmentHolding{
			{Name: "Cash", AssetClass: "cash", Value: usd(5000)},
			{
				Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity",
				Value: usd(85000), CostBasis: &basis,
				Lot: &BrokerageLot{
					ID:                      "repl-1",
					Acquired:                "2026-11-15",
					HoldingPeriodStart:      "2025-06-01",
					WashSaleBasisAdjustment: &washAdj,
					Shares:                  10,
				},
			},
		},
	}
	saved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: account})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Account.Holdings[1].Term != "long" {
		t.Fatalf("expected derived long term on save, got %q", saved.Account.Holdings[1].Term)
	}

	// 2:1 split keeps holdingPeriodStart and total washSaleBasisAdjustment intact.
	split, err := h.PostBrokerageSplit(ctx, PostBrokerageSplitRequest{
		Account: "primary", Revision: saved.Revision,
		Split: BrokerageSplit{ID: "split-1", Date: "2026-12-01", Symbol: "DEMO", NewShares: 2, OldShares: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	splitLot := split.Account.Holdings[1].Lot
	if splitLot.Shares != 20 || splitLot.HoldingPeriodStart != "2025-06-01" || splitLot.WashSaleBasisAdjustment == nil || splitLot.WashSaleBasisAdjustment.Cents() != 20003 {
		t.Fatalf("unexpected post-split lot: %+v", splitLot)
	}

	// Partial sale of 5 of 20 shares allocates basis and washSaleBasisAdjustment pro-rata.
	sold, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account: "primary", Revision: split.Revision,
		Trade: BrokerageTrade{ID: "sell-1", Date: "2026-12-02", Side: "sell", Symbol: "DEMO", LotID: "repl-1", Shares: 5, Price: usd(4250)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ex := sold.Execution
	if ex.Term != "long" || ex.Acquired != "2026-11-15" || ex.HoldingPeriodStart != "2025-06-01" || ex.AllocatedBasis.Cents() != 25002 || ex.RealizedGain.Cents() != -3752 {
		t.Fatalf("unexpected execution: %+v", ex)
	}
	rem := sold.Account.Holdings[1]
	if rem.CostBasis.Cents() != 75005 || rem.Lot.HoldingPeriodStart != "2025-06-01" || rem.Lot.WashSaleBasisAdjustment == nil || rem.Lot.WashSaleBasisAdjustment.Cents() != 15002 {
		t.Fatalf("unexpected remaining lot after partial sale: basis=%v lot=%+v", rem.CostBasis, rem.Lot)
	}

	// Statement reconciliation rejects silently dropping or altering established holdingPeriodStart or washSaleBasisAdjustment.
	badStmt := SaveInvestmentAccountRequest{Account: sold.Account, Revision: sold.Revision, ReconcileTrades: true}
	badStmt.Account.AsOf = "2026-12-03"
	badStmt.Account.Holdings = append([]InvestmentHolding(nil), sold.Account.Holdings...)
	droppedStart := *rem.Lot
	droppedStart.HoldingPeriodStart = ""
	badStmt.Account.Holdings[1].Lot = &droppedStart
	if _, err := h.SaveInvestmentAccount(ctx, badStmt); err == nil {
		t.Fatal("reconciliation silently dropped holdingPeriodStart")
	}
	alteredStart := *rem.Lot
	alteredStart.HoldingPeriodStart = "2025-05-01"
	badStmt.Account.Holdings[1].Lot = &alteredStart
	if _, err := h.SaveInvestmentAccount(ctx, badStmt); err == nil {
		t.Fatal("reconciliation accepted altered holdingPeriodStart")
	}
	droppedAdj := *rem.Lot
	droppedAdj.WashSaleBasisAdjustment = nil
	badStmt.Account.Holdings[1].Lot = &droppedAdj
	if _, err := h.SaveInvestmentAccount(ctx, badStmt); err == nil {
		t.Fatal("reconciliation silently dropped washSaleBasisAdjustment")
	}
	alteredAdj := *rem.Lot
	wrongAdj := usd(15000)
	alteredAdj.WashSaleBasisAdjustment = &wrongAdj
	badStmt.Account.Holdings[1].Lot = &alteredAdj
	if _, err := h.SaveInvestmentAccount(ctx, badStmt); err == nil {
		t.Fatal("reconciliation accepted altered washSaleBasisAdjustment")
	}

	// Reconciliation succeeds when tacked metadata is preserved (even with a distinct *USD pointer).
	goodStmt := SaveInvestmentAccountRequest{Account: sold.Account, Revision: sold.Revision, ReconcileTrades: true}
	goodStmt.Account.AsOf = "2026-12-03"
	goodStmt.Account.Holdings = append([]InvestmentHolding(nil), sold.Account.Holdings...)
	clonedLot := *rem.Lot
	freshAdj := usd(15002)
	clonedLot.WashSaleBasisAdjustment = &freshAdj
	goodStmt.Account.Holdings[1].Lot = &clonedLot
	reconciled, err := h.SaveInvestmentAccount(ctx, goodStmt)
	if err != nil {
		t.Fatalf("reconciliation failed with matching tacked lot: %v", err)
	}

	// Partial in-kind transfer of 5 of 15 shares preserves holdingPeriodStart and conserves washSaleBasisAdjustment.
	receiver, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID: "secondary", Name: "Secondary", Kind: "brokerage", Institution: "Other",
			Owners: []string{"Alex"}, AsOf: "2026-12-03", Balance: KnownBalance(usd(0)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	moved, err := h.TransferBrokerageLot(ctx, BrokerageLotTransferRequest{
		ID: "xfer-1", Date: "2026-12-04", FromAccount: "primary", ToAccount: "secondary",
		FromRevision: reconciled.Revision, ToRevision: receiver.Revision,
		LotID: "repl-1", Shares: WholeShares(5), Price: usd(4250),
	})
	if err != nil {
		t.Fatal(err)
	}
	if moved.Movement.HoldingPeriodStart != "2025-06-01" || moved.Movement.AllocatedBasis.Cents() != 25002 {
		t.Fatalf("unexpected movement: %+v", moved.Movement)
	}
	srcLot := moved.FromAccount.Account.Holdings[1]
	dstLot := moved.ToAccount.Account.Holdings[1]
	if srcLot.Term != "long" || dstLot.Term != "long" ||
		srcLot.Lot.HoldingPeriodStart != "2025-06-01" || dstLot.Lot.HoldingPeriodStart != "2025-06-01" ||
		srcLot.Lot.WashSaleBasisAdjustment == nil || dstLot.Lot.WashSaleBasisAdjustment == nil ||
		dstLot.Lot.WashSaleBasisAdjustment.Cents() != 5001 || srcLot.Lot.WashSaleBasisAdjustment.Cents() != 10001 {
		t.Fatalf("transfer did not conserve tacked lot attributes: src=%+v dst=%+v", srcLot.Lot, dstLot.Lot)
	}
}

// Regression for PR #606 finding 1: adding previously absent holdingPeriodStart /
// washSaleBasisAdjustment to an existing lot whose core terms still match must
// not block subsequent sales, while established metadata and executed positions
// remain protected against conflicting edits.
func TestSupplyingAbsentTackedMetadataOnExistingLotAllowsSale(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	usd := USDFromCents
	basis := usd(100000)
	initial := InvestmentAccount{
		ID: "existing", Name: "Existing Taxable", Kind: "brokerage", Institution: "Example",
		Owners: []string{"Alex"}, AsOf: "2026-12-01", Balance: KnownBalance(usd(95000)),
		Holdings: []InvestmentHolding{
			{Name: "Cash", AssetClass: "cash", Value: usd(10000)},
			{
				Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity",
				Value: usd(85000), CostBasis: &basis,
				Lot: &BrokerageLot{
					ID:       "repl-1",
					Acquired: "2026-11-15",
					Shares:   10,
				},
			},
		},
	}
	saved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: initial})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Account.Holdings[1].Term != "short" {
		t.Fatalf("expected short term before tacked start is supplied, got %q", saved.Account.Holdings[1].Term)
	}

	// Unrelated $1 OTHER buy establishes a brokerage activity snapshot whose repl-1 lacks tacked metadata.
	bought, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account: "existing", Revision: saved.Revision,
		Trade: BrokerageTrade{ID: "buy-other", Date: "2026-12-01", Side: "buy", Symbol: "OTHER", Shares: 1, Price: usd(100)},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Statement adds previously absent holdingPeriodStart on repl-1 while core terms stay identical.
	updatedAcct := bought.Account
	updatedAcct.Holdings = append([]InvestmentHolding(nil), bought.Account.Holdings...)
	replLot := *updatedAcct.Holdings[1].Lot
	replLot.HoldingPeriodStart = "2025-06-01"
	updatedAcct.Holdings[1].Lot = &replLot
	annotated, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account:  updatedAcct,
		Revision: bought.Revision,
	})
	if err != nil {
		t.Fatalf("save supplying holdingPeriodStart failed: %v", err)
	}
	if annotated.Revision != "3" || annotated.Account.Holdings[1].Term != "long" {
		t.Fatalf("expected revision 3 with long term, got rev=%s term=%q", annotated.Revision, annotated.Account.Holdings[1].Term)
	}

	// Reconciling a statement that also adds previously absent washSaleBasisAdjustment succeeds.
	reconcileAcct := annotated.Account
	reconcileAcct.Holdings = append([]InvestmentHolding(nil), annotated.Account.Holdings...)
	replWithAdj := *reconcileAcct.Holdings[1].Lot
	adj := usd(20000)
	replWithAdj.WashSaleBasisAdjustment = &adj
	reconcileAcct.Holdings[1].Lot = &replWithAdj
	reconciled, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account:         reconcileAcct,
		Revision:        annotated.Revision,
		ReconcileTrades: true,
	})
	if err != nil {
		t.Fatalf("reconcileTrades supplying absent tacked metadata failed: %v", err)
	}

	// Subsequent sale of 10 DEMO shares at $85 succeeds with long-term character, $1,000 basis, -$150 loss.
	sold, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account: "existing", Revision: reconciled.Revision,
		Trade: BrokerageTrade{ID: "sell-repl", Date: "2026-12-01", Side: "sell", Symbol: "DEMO", LotID: "repl-1", Shares: 10, Price: usd(8500)},
	})
	if err != nil {
		t.Fatalf("sale after supplying holdingPeriodStart failed: %v", err)
	}
	if sold.Execution == nil || sold.Execution.Term != "long" || sold.Execution.Acquired != "2026-11-15" ||
		sold.Execution.HoldingPeriodStart != "2025-06-01" || sold.Execution.AllocatedBasis.Cents() != 100000 ||
		sold.Execution.RealizedGain.Cents() != -15000 {
		t.Fatalf("unexpected execution after supplying tacked metadata: %+v", sold.Execution)
	}

	// Conflicting edit to core position (basis changed) while supplying holdingPeriodStart still blocks trade.
	tampered := InvestmentAccount{
		ID: "tampered", Name: "Tampered", Kind: "brokerage", Institution: "Example",
		Owners: []string{"Alex"}, AsOf: "2026-12-01", Balance: KnownBalance(usd(95000)),
		Holdings: []InvestmentHolding{
			{Name: "Cash", AssetClass: "cash", Value: usd(10000)},
			{
				Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity",
				Value: usd(85000), CostBasis: new(usd(100000)),
				Lot: &BrokerageLot{ID: "repl-1", Acquired: "2026-11-15", Shares: 10},
			},
		},
	}
	tSaved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: tampered})
	if err != nil {
		t.Fatal(err)
	}
	tBought, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account: "tampered", Revision: tSaved.Revision,
		Trade: BrokerageTrade{ID: "buy-other", Date: "2026-12-01", Side: "buy", Symbol: "OTHER", Shares: 1, Price: usd(100)},
	})
	if err != nil {
		t.Fatal(err)
	}
	tMut := tBought.Account
	tMut.Holdings = append([]InvestmentHolding(nil), tBought.Account.Holdings...)
	tLot := *tMut.Holdings[1].Lot
	tLot.HoldingPeriodStart = "2025-06-01"
	tMut.Holdings[1].Lot = &tLot
	tMut.Holdings[1].CostBasis = new(usd(99900)) // altered basis must fail reconciliation and next sale
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: tMut, Revision: tBought.Revision, ReconcileTrades: true}); err == nil {
		t.Fatal("reconcileTrades accepted altered costBasis alongside new holdingPeriodStart")
	}
	tMutSaved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: tMut, Revision: tBought.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account: "tampered", Revision: tMutSaved.Revision,
		Trade: BrokerageTrade{ID: "sell-repl", Date: "2026-12-01", Side: "sell", Symbol: "DEMO", LotID: "repl-1", Shares: 10, Price: usd(8500)},
	}); err == nil {
		t.Fatal("post-brokerage-trade accepted altered costBasis alongside new holdingPeriodStart")
	}

	// Conflicting edit to an already established holdingPeriodStart blocks subsequent sale.
	estAcct := InvestmentAccount{
		ID: "established", Name: "Established", Kind: "brokerage", Institution: "Example",
		Owners: []string{"Alex"}, AsOf: "2026-12-01", Balance: KnownBalance(usd(95000)),
		Holdings: []InvestmentHolding{
			{Name: "Cash", AssetClass: "cash", Value: usd(10000)},
			{
				Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity",
				Value: usd(85000), CostBasis: new(usd(100000)),
				Lot: &BrokerageLot{ID: "repl-1", Acquired: "2026-11-15", HoldingPeriodStart: "2025-06-01", WashSaleBasisAdjustment: new(usd(20000)), Shares: 10},
			},
		},
	}
	eSaved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: estAcct})
	if err != nil {
		t.Fatal(err)
	}
	eBought, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account: "established", Revision: eSaved.Revision,
		Trade: BrokerageTrade{ID: "buy-other", Date: "2026-12-01", Side: "buy", Symbol: "OTHER", Shares: 1, Price: usd(100)},
	})
	if err != nil {
		t.Fatal(err)
	}
	eConflict := eBought.Account
	eConflict.Holdings = append([]InvestmentHolding(nil), eBought.Account.Holdings...)
	eLot := *eConflict.Holdings[1].Lot
	eLot.HoldingPeriodStart = "2025-05-01" // conflicts with established 2025-06-01
	eConflict.Holdings[1].Lot = &eLot
	eConflictSaved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: eConflict, Revision: eBought.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account: "established", Revision: eConflictSaved.Revision,
		Trade: BrokerageTrade{ID: "sell-repl", Date: "2026-12-01", Side: "sell", Symbol: "DEMO", LotID: "repl-1", Shares: 10, Price: usd(8500)},
	}); err == nil {
		t.Fatal("post-brokerage-trade accepted conflicting established holdingPeriodStart")
	}
}

// Regression for PR #606 finding 2: a replacement lot with a $100 purchase plus
// $200 disallowed wash-sale loss ($300 initial basis) followed by a $175
// nondividend distribution has $125 current basis and $200 washSaleBasisAdjustment.
// Both figures are valid on a broker statement and sale allocates $125 basis.
func TestWashSaleAdjustmentExceedingReducedCurrentBasis(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	usd := USDFromCents
	reducedBasis := usd(12500)
	washAdj := usd(20000)
	account := InvestmentAccount{
		ID: "roc-wash", Name: "ROC After Wash", Kind: "brokerage", Institution: "Example",
		Owners: []string{"Alex"}, AsOf: "2026-12-01", Balance: KnownBalance(usd(95000)),
		Holdings: []InvestmentHolding{
			{Name: "Cash", AssetClass: "cash", Value: usd(10000)},
			{
				Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity",
				Value: usd(85000), CostBasis: &reducedBasis,
				Lot: &BrokerageLot{
					ID:                      "repl-1",
					Acquired:                "2026-11-15",
					HoldingPeriodStart:      "2025-06-01",
					WashSaleBasisAdjustment: &washAdj,
					Shares:                  10,
				},
			},
		},
	}
	saved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: account})
	if err != nil {
		t.Fatalf("expected save with washSaleBasisAdjustment > reduced costBasis to succeed, got: %v", err)
	}
	if saved.Account.Holdings[1].Term != "long" ||
		saved.Account.Holdings[1].CostBasis.Cents() != 12500 ||
		saved.Account.Holdings[1].Lot.WashSaleBasisAdjustment == nil ||
		saved.Account.Holdings[1].Lot.WashSaleBasisAdjustment.Cents() != 20000 {
		t.Fatalf("unexpected saved holding: %+v", saved.Account.Holdings[1])
	}

	// Full sale allocates $125 current basis and realizes $725 long-term gain ($850 - $125).
	sold, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account: "roc-wash", Revision: saved.Revision,
		Trade: BrokerageTrade{ID: "sell-all", Date: "2026-12-01", Side: "sell", Symbol: "DEMO", LotID: "repl-1", Shares: 10, Price: usd(8500)},
	})
	if err != nil {
		t.Fatalf("full sale failed: %v", err)
	}
	if sold.Execution == nil || sold.Execution.Term != "long" ||
		sold.Execution.HoldingPeriodStart != "2025-06-01" ||
		sold.Execution.AllocatedBasis.Cents() != 12500 ||
		sold.Execution.RealizedGain.Cents() != 72500 {
		t.Fatalf("unexpected execution on reduced-basis wash lot: %+v", sold.Execution)
	}

	// Partial sale of 5 of 10 shares allocates $62.50 basis and leaves $62.50 basis + $100.00 adjustment.
	partialAcct := account
	partialAcct.ID = "roc-wash-partial"
	savedPartial, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: partialAcct})
	if err != nil {
		t.Fatal(err)
	}
	partSold, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account: "roc-wash-partial", Revision: savedPartial.Revision,
		Trade: BrokerageTrade{ID: "sell-half", Date: "2026-12-01", Side: "sell", Symbol: "DEMO", LotID: "repl-1", Shares: 5, Price: usd(8500)},
	})
	if err != nil {
		t.Fatalf("partial sale failed: %v", err)
	}
	rem := partSold.Account.Holdings[1]
	if partSold.Execution.AllocatedBasis.Cents() != 6250 || partSold.Execution.RealizedGain.Cents() != 36250 ||
		rem.CostBasis.Cents() != 6250 || rem.Lot.WashSaleBasisAdjustment == nil || rem.Lot.WashSaleBasisAdjustment.Cents() != 10000 {
		t.Fatalf("unexpected partial sale on reduced-basis wash lot: exec=%+v rem=%+v lot=%+v", partSold.Execution, rem, rem.Lot)
	}
}

// Regression for PR #606 review 2 finding 2: after an intervening statement
// establishes holdingPeriodStart and/or washSaleBasisAdjustment on an existing
// lot (post-activity), a subsequent reconciled statement or next brokerage
// activity must not allow dropping or replacing that established metadata with
// conflicting values, while still allowing first-time enrichment and recovery.
func TestInterveningStatementMetadataCannotBeDroppedOrReplaced(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	usd := USDFromCents
	initial := InvestmentAccount{
		ID: "existing", Name: "Existing", Kind: "brokerage", Institution: "Example",
		Owners: []string{"Alex"}, AsOf: "2026-12-01", Balance: KnownBalance(usd(95000)),
		Holdings: []InvestmentHolding{
			{Name: "Cash", AssetClass: "cash", Value: usd(10000)},
			{
				Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity",
				Value: usd(85000), CostBasis: new(usd(100000)),
				Lot: &BrokerageLot{ID: "repl-1", Acquired: "2026-11-15", Shares: 10},
			},
		},
	}
	saved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: initial})
	if err != nil {
		t.Fatal(err)
	}
	// Unrelated $1 OTHER buy establishes last brokerage activity with empty tacked metadata on repl-1.
	bought, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account: "existing", Revision: saved.Revision,
		Trade: BrokerageTrade{ID: "buy-other", Date: "2026-12-01", Side: "buy", Symbol: "OTHER", Shares: 1, Price: usd(100)},
	})
	if err != nil {
		t.Fatal(err)
	}

	cloneWithLot := func(base InvestmentAccount, holdingPeriodStart string, washAdj *USD) InvestmentAccount {
		a := base
		a.Holdings = append([]InvestmentHolding(nil), base.Holdings...)
		lot := *a.Holdings[1].Lot
		lot.HoldingPeriodStart = holdingPeriodStart
		lot.WashSaleBasisAdjustment = cloneUSD(washAdj)
		a.Holdings[1].Lot = &lot
		return a
	}

	// First enrichment: supply holdingPeriodStart (reconcileTrades=false).
	annotated, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account:  cloneWithLot(bought.Account, "2025-06-01", nil),
		Revision: bought.Revision,
	})
	if err != nil {
		t.Fatalf("first enrichment (holdingPeriodStart) failed: %v", err)
	}

	// Second enrichment: keep holdingPeriodStart and add $200 washSaleBasisAdjustment (reconcileTrades=true).
	adj200 := usd(20000)
	reconciled, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account:         cloneWithLot(annotated.Account, "2025-06-01", &adj200),
		Revision:        annotated.Revision,
		ReconcileTrades: true,
	})
	if err != nil {
		t.Fatalf("second enrichment (washSaleBasisAdjustment) failed: %v", err)
	}

	// 1. Reconciled statement omitting BOTH established fields must fail.
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account:         cloneWithLot(reconciled.Account, "", nil),
		Revision:        reconciled.Revision,
		ReconcileTrades: true,
	}); err == nil {
		t.Fatal("reconcileTrades accepted dropping both holdingPeriodStart and washSaleBasisAdjustment")
	}

	// 2. Reconciled statement omitting only holdingPeriodStart must fail.
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account:         cloneWithLot(reconciled.Account, "", &adj200),
		Revision:        reconciled.Revision,
		ReconcileTrades: true,
	}); err == nil {
		t.Fatal("reconcileTrades accepted dropping established holdingPeriodStart")
	}

	// 3. Reconciled statement omitting only washSaleBasisAdjustment must fail.
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account:         cloneWithLot(reconciled.Account, "2025-06-01", nil),
		Revision:        reconciled.Revision,
		ReconcileTrades: true,
	}); err == nil {
		t.Fatal("reconcileTrades accepted dropping established washSaleBasisAdjustment")
	}

	// 4. Reconciled statement with conflicting holdingPeriodStart must fail.
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account:         cloneWithLot(reconciled.Account, "2025-05-01", &adj200),
		Revision:        reconciled.Revision,
		ReconcileTrades: true,
	}); err == nil {
		t.Fatal("reconcileTrades accepted conflicting holdingPeriodStart replacement")
	}

	// 5. Reconciled statement with conflicting washSaleBasisAdjustment must fail.
	adj150 := usd(15000)
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account:         cloneWithLot(reconciled.Account, "2025-06-01", &adj150),
		Revision:        reconciled.Revision,
		ReconcileTrades: true,
	}); err == nil {
		t.Fatal("reconcileTrades accepted conflicting washSaleBasisAdjustment replacement")
	}

	// 6. Reconciled statement preserving both established fields succeeds.
	preserved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account:         cloneWithLot(reconciled.Account, "2025-06-01", &adj200),
		Revision:        reconciled.Revision,
		ReconcileTrades: true,
	})
	if err != nil {
		t.Fatalf("reconcileTrades preserving established metadata failed: %v", err)
	}

	// 7. Unreconciled statement dropping established metadata blocks subsequent sale.
	droppedRaw, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account:  cloneWithLot(preserved.Account, "", nil),
		Revision: preserved.Revision,
	})
	if err != nil {
		t.Fatalf("unreconciled statement save failed: %v", err)
	}
	if _, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account: "existing", Revision: droppedRaw.Revision,
		Trade: BrokerageTrade{ID: "sell-after-drop", Date: "2026-12-01", Side: "sell", Symbol: "DEMO", LotID: "repl-1", Shares: 10, Price: usd(8500)},
	}); err == nil {
		t.Fatal("post-brokerage-trade accepted sale after unreconciled statement dropped established metadata")
	}

	// 8. Unreconciled statement replacing established metadata with conflicting date blocks subsequent sale.
	conflictRaw, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account:  cloneWithLot(droppedRaw.Account, "2025-05-01", &adj200),
		Revision: droppedRaw.Revision,
	})
	if err != nil {
		t.Fatalf("unreconciled conflicting statement save failed: %v", err)
	}
	if _, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account: "existing", Revision: conflictRaw.Revision,
		Trade: BrokerageTrade{ID: "sell-after-conflict", Date: "2026-12-01", Side: "sell", Symbol: "DEMO", LotID: "repl-1", Shares: 10, Price: usd(8500)},
	}); err == nil {
		t.Fatal("post-brokerage-trade accepted sale after unreconciled statement replaced established holdingPeriodStart")
	}

	// 9. Recovery: reconciled statement restoring established metadata succeeds and allows long-term sale.
	restored, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account:         cloneWithLot(conflictRaw.Account, "2025-06-01", &adj200),
		Revision:        conflictRaw.Revision,
		ReconcileTrades: true,
	})
	if err != nil {
		t.Fatalf("recovery reconcileTrades restoring established metadata failed: %v", err)
	}
	sold, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account: "existing", Revision: restored.Revision,
		Trade: BrokerageTrade{ID: "sell-repl", Date: "2026-12-01", Side: "sell", Symbol: "DEMO", LotID: "repl-1", Shares: 10, Price: usd(8500)},
	})
	if err != nil {
		t.Fatalf("sale after restoring established metadata failed: %v", err)
	}
	if sold.Execution == nil || sold.Execution.Term != "long" || sold.Execution.HoldingPeriodStart != "2025-06-01" ||
		sold.Execution.AllocatedBasis.Cents() != 100000 || sold.Execution.RealizedGain.Cents() != -15000 {
		t.Fatalf("unexpected execution after recovery: %+v", sold.Execution)
	}
}
