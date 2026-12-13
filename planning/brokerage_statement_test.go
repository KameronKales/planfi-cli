package planning_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func newTestBrokerageHousehold(t *testing.T, id, asOf string, cashCents int64) (*planning.Household, planning.InvestmentAccountDetail) {
	t.Helper()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	cash := planning.USDFromCents(cashCents)
	acct, err := h.SaveInvestmentAccount(context.Background(), planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          id,
			Name:        "Oak Taxable Brokerage",
			Owners:      []string{"Finch"},
			Institution: "Synthetic Custodian",
			Kind:        "brokerage",
			AsOf:        asOf,
			Balance:     planning.KnownBalance(cash),
			Holdings: []planning.InvestmentHolding{
				{Name: "Settled Cash", AssetClass: "cash", Value: cash},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return h, acct
}

func standardBrokerageMapping() *planning.BrokerageCSVMapping {
	return &planning.BrokerageCSVMapping{
		Currency:           "USD",
		DateFormat:         "YYYY-MM-DD",
		DateColumn:         "Date",
		ActionColumn:       "Action",
		SymbolColumn:       "Symbol",
		SharesColumn:       "Shares",
		PriceColumn:        "Price",
		CommissionColumn:   "Commission",
		AmountColumn:       "Amount",
		CostBasisColumn:    "CostBasis",
		TaxCharacterColumn: "TaxChar",
		ReferenceColumn:    "Ref",
		AmountFormat:       "currency",
	}
}

func mustStmtShares(t *testing.T, s string) planning.ShareQuantity {
	t.Helper()
	q, err := planning.ParseShareQuantity(s)
	if err != nil {
		t.Fatalf("ParseShareQuantity(%q): %v", s, err)
	}
	return q
}

func findCashCents(t *testing.T, d planning.InvestmentAccountDetail) int64 {
	t.Helper()
	for _, h := range d.Account.Holdings {
		if h.AssetClass == "cash" && h.Lot == nil {
			return h.Value.Cents()
		}
	}
	t.Fatalf("no settled cash holding in %+v", d.Account.Holdings)
	return 0
}

func findLot(d planning.InvestmentAccountDetail, lotID string) (planning.InvestmentHolding, bool) {
	for _, h := range d.Account.Holdings {
		if h.Lot != nil && h.Lot.ID == lotID {
			return h, true
		}
	}
	return planning.InvestmentHolding{}, false
}

func TestBrokerageStatementWorkedExampleAndIdempotency(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestBrokerageHousehold(t, "oak-taxable", "2026-01-01", 1000000) // $10,000.00

	csvPayload := strings.Join([]string{
		"Date,Action,Symbol,Shares,Price,Commission,Amount,CostBasis,TaxChar,Ref",
		`2024-06-15,opening_lot,VTI,10,$200.00,$0.00,,"$2,000.00",,lot-open-1`,
		`2026-01-10,buy,VTI,5.5,$240.10,$1.07,"($1,321.62)",,,buy-1`,
		`2026-02-01,dividend,VTI,,,,$42.15,,qualified,div-1`,
		`2026-02-15,drip,VTI,0.25,$250.00,$0.00,$62.50,,qualified,drip-1`,
		`2026-02-28,interest,,,,,$10.07,,,int-1`,
		`2026-03-10,sell,VTI,12,$260.00,$1.20,"$3,118.80",,,sell-1`,
	}, "\n") + "\n"

	// 1. Default lotReliefPolicy is spec_id -> sell without lotSelections returns needs-lot-selection & ready=false.
	reqNoSel := planning.BrokerageStatementRequest{
		Account:    "oak-taxable",
		Revision:   acct.Revision,
		Statement:  csvPayload,
		CSVMapping: standardBrokerageMapping(),
	}
	prev, err := h.PreviewBrokerageStatement(ctx, reqNoSel)
	if err != nil {
		t.Fatalf("PreviewBrokerageStatement: %v", err)
	}
	if prev.Ready || prev.AppliedCount != 0 || prev.DuplicateCount != 0 || len(prev.Rows) != 6 {
		t.Fatalf("unexpected default spec_id preview: %+v", prev)
	}
	if prev.Rows[5].Status != "needs-lot-selection" {
		t.Fatalf("expected row 5 status needs-lot-selection, got %+v", prev.Rows[5])
	}
	if _, err := h.ImportBrokerageStatement(ctx, reqNoSel); err == nil {
		t.Fatal("expected ImportBrokerageStatement to fail closed when ready=false")
	}
	afterBlocked, err := h.InvestmentAccount(ctx, "oak-taxable")
	if err != nil || afterBlocked.Revision != "1" || findCashCents(t, afterBlocked) != 1000000 {
		t.Fatalf("account mutated after blocked import: %+v err=%v", afterBlocked, err)
	}

	// 2. Supply explicit spec_id lotSelections splitting sell-1 across lot-open-1 (10 sh) and buy-1 (2 sh).
	req := reqNoSel
	req.LotReliefPolicy = "spec_id"
	req.LotSelections = map[string][]planning.BrokerageLotSelection{
		"sell-1": {
			{LotID: "lot-open-1", Shares: mustStmtShares(t, "10")},
			{LotID: "buy-1", Shares: mustStmtShares(t, "2")},
		},
	}
	prevReady, err := h.PreviewBrokerageStatement(ctx, req)
	if err != nil {
		t.Fatalf("PreviewBrokerageStatement(ready): %v", err)
	}
	if !prevReady.Ready || prevReady.AppliedCount != 0 || prevReady.Revision != "1" {
		t.Fatalf("expected ready preview at rev 1, got %+v", prevReady)
	}
	sellRow := prevReady.Rows[5]
	if len(sellRow.LotRelief) != 2 {
		t.Fatalf("expected 2 lot relief legs, got %+v", sellRow.LotRelief)
	}
	// Independently derived exact-cent checks:
	// Leg 1: 10 sh from lot-open-1 (acquired 2024-06-15, long): gross $2600 - $1.00 comm = $2599.00, basis $2000.00, gain $599.00
	// Leg 2: 2 sh from buy-1 (acquired 2026-01-10, short): gross $520 - $0.20 comm = $519.80, basis round(132162*2/5.5)=$480.59, gain $39.21
	if sellRow.LotRelief[0].LotID != "lot-open-1" || sellRow.LotRelief[0].Term != "long" ||
		sellRow.LotRelief[0].AllocatedBasis.Cents() != 200000 || sellRow.LotRelief[0].RealizedGain.Cents() != 59900 {
		t.Fatalf("leg 1 mismatch: %+v", sellRow.LotRelief[0])
	}
	if sellRow.LotRelief[1].LotID != "buy-1" || sellRow.LotRelief[1].Term != "short" ||
		sellRow.LotRelief[1].AllocatedBasis.Cents() != 48059 || sellRow.LotRelief[1].RealizedGain.Cents() != 3921 {
		t.Fatalf("leg 2 mismatch: %+v", sellRow.LotRelief[1])
	}

	// 3. Atomic import.
	imp, err := h.ImportBrokerageStatement(ctx, req)
	if err != nil {
		t.Fatalf("ImportBrokerageStatement: %v", err)
	}
	// 1 opening + 1 buy + 1 div + 1 drip + 1 interest + 2 sell legs = 7 snapshots -> revision 1 + 7 = 8
	if !imp.Ready || imp.AppliedCount != 6 || imp.DuplicateCount != 0 || imp.Revision != "8" {
		t.Fatalf("unexpected import result: %+v", imp)
	}

	got, err := h.InvestmentAccount(ctx, "oak-taxable")
	if err != nil {
		t.Fatal(err)
	}
	// Settled cash: 10000.00 - 1321.62 + 42.15 + 0.00 + 10.07 + 3118.80 = 11849.40
	if cash := findCashCents(t, got); cash != 1184940 {
		t.Fatalf("want cash 1184940 cents ($11,849.40), got %d", cash)
	}
	if _, exists := findLot(got, "lot-open-1"); exists {
		t.Fatal("lot-open-1 should be fully closed")
	}
	buyLot, ok := findLot(got, "buy-1")
	if !ok || buyLot.Lot.Quantity().String() != "3.5" || buyLot.CostBasis.Cents() != 84103 {
		t.Fatalf("unexpected remaining buy-1 lot: ok=%v lot=%+v", ok, buyLot)
	}
	dripLot, ok := findLot(got, "drip-1")
	if !ok || dripLot.Lot.Quantity().String() != "0.25" || dripLot.CostBasis.Cents() != 6250 {
		t.Fatalf("unexpected drip-1 lot: ok=%v lot=%+v", ok, dripLot)
	}

	// 4. Re-import at current revision -> 0 applied, 6 duplicates, unchanged revision/cash/holdings.
	reimpReq := req
	reimpReq.Revision = got.Revision
	reimp, err := h.ImportBrokerageStatement(ctx, reimpReq)
	if err != nil {
		t.Fatalf("re-import failed: %v", err)
	}
	if !reimp.Ready || reimp.AppliedCount != 0 || reimp.DuplicateCount != 6 || reimp.Revision != got.Revision {
		t.Fatalf("unexpected re-import result: %+v", reimp)
	}
	if len(reimp.Rows[5].LotRelief) != 2 || reimp.Rows[5].LotRelief[1].AllocatedBasis.Cents() != 48059 {
		t.Fatalf("expected stored lotRelief on duplicate sell, got %+v", reimp.Rows[5].LotRelief)
	}

	// 5. Blind idempotent retry with original revision=1 also produces 0 applied, 6 duplicates.
	retryRes, err := h.ImportBrokerageStatement(ctx, req)
	if err != nil {
		t.Fatalf("blind retry failed: %v", err)
	}
	if !retryRes.Ready || retryRes.AppliedCount != 0 || retryRes.DuplicateCount != 6 || retryRes.Revision != got.Revision {
		t.Fatalf("unexpected blind retry result: %+v", retryRes)
	}

	// 6. Conflicting terms for an existing activity ID fail closed with status=conflict.
	conflictReq := reimpReq
	conflictReq.Statement = strings.Replace(csvPayload, "$10.07", "$10.08", 1)
	conflictPrev, err := h.PreviewBrokerageStatement(ctx, conflictReq)
	if err != nil {
		t.Fatalf("conflict preview error: %v", err)
	}
	if conflictPrev.Ready || conflictPrev.Rows[4].Status != "conflict" {
		t.Fatalf("expected conflict on altered int-1 amount, got %+v", conflictPrev.Rows[4])
	}
	if _, err := h.ImportBrokerageStatement(ctx, conflictReq); err == nil {
		t.Fatal("expected conflict import to fail closed")
	}
	afterConflict, _ := h.InvestmentAccount(ctx, "oak-taxable")
	if afterConflict.Revision != got.Revision || findCashCents(t, afterConflict) != 1184940 {
		t.Fatalf("account mutated on conflict: %+v", afterConflict)
	}
}

func TestBrokerageStatementLotReliefPoliciesAndInherited(t *testing.T) {
	ctx := t.Context()

	// Three lots of VTI where FIFO, LIFO, and HIFO each select a DIFFERENT lot:
	//   lot-a: acquired 2024-01-10, 5 sh, $300/sh ($1,500.00) -> FIFO
	//   lot-c: acquired 2024-06-15, 5 sh, $350/sh ($1,750.00) -> HIFO
	//   lot-b: acquired 2025-06-15, 5 sh, $200/sh ($1,000.00) -> LIFO
	// Selling 7 shares on 2026-03-01 at $280.00 with $0.70 commission (net $1,959.30):
	//   FIFO: 5 sh lot-a ($0.50 comm, basis $1500, gain -$100.50 long) + 2 sh lot-c ($0.20 comm, basis $700, gain -$140.20 long)
	//   LIFO: 5 sh lot-b ($0.50 comm, basis $1000, gain +$399.50 short) + 2 sh lot-c ($0.20 comm, basis $700, gain -$140.20 long)
	//   HIFO: 5 sh lot-c ($0.50 comm, basis $1750, gain -$350.50 long) + 2 sh lot-a ($0.20 comm, basis $600, gain -$40.20 long)
	baseCSV := strings.Join([]string{
		"Date,Action,Symbol,Shares,Price,Commission,Amount,CostBasis,TaxChar,Ref",
		`2024-01-10,opening_lot,VTI,5,$300.00,$0.00,,"$1,500.00",,lot-a`,
		`2024-06-15,opening_lot,VTI,5,$350.00,$0.00,,"$1,750.00",,lot-c`,
		`2025-06-15,opening_lot,VTI,5,$200.00,$0.00,,"$1,000.00",,lot-b`,
		`2026-03-01,sell,VTI,7,$280.00,$0.70,"$1,959.30",,,sell-7`,
	}, "\n") + "\n"

	cases := []struct {
		policy    string
		leg1Lot   string
		leg1Term  string
		leg1Basis int64
		leg1Gain  int64
		leg2Lot   string
		leg2Basis int64
		leg2Gain  int64
	}{
		{"fifo", "lot-a", "long", 150000, -10050, "lot-c", 70000, -14020},
		{"lifo", "lot-b", "short", 100000, 39950, "lot-c", 70000, -14020},
		{"hifo", "lot-c", "long", 175000, -35050, "lot-a", 60000, -4020},
	}

	for _, tc := range cases {
		t.Run(tc.policy, func(t *testing.T) {
			h, acct := newTestBrokerageHousehold(t, "policy-"+tc.policy, "2026-01-01", 500000)
			res, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
				Account:         "policy-" + tc.policy,
				Revision:        acct.Revision,
				Statement:       baseCSV,
				CSVMapping:      standardBrokerageMapping(),
				LotReliefPolicy: tc.policy,
			})
			if err != nil {
				t.Fatalf("import(%s): %v", tc.policy, err)
			}
			legs := res.Rows[3].LotRelief
			if len(legs) != 2 {
				t.Fatalf("expected 2 legs, got %+v", legs)
			}
			if legs[0].LotID != tc.leg1Lot || legs[0].Term != tc.leg1Term || legs[0].AllocatedBasis.Cents() != tc.leg1Basis || legs[0].RealizedGain.Cents() != tc.leg1Gain {
				t.Fatalf("%s leg 1 mismatch: got %+v", tc.policy, legs[0])
			}
			if legs[1].LotID != tc.leg2Lot || legs[1].AllocatedBasis.Cents() != tc.leg2Basis || legs[1].RealizedGain.Cents() != tc.leg2Gain {
				t.Fatalf("%s leg 2 mismatch: got %+v", tc.policy, legs[1])
			}
		})
	}

	// Inherited opening lot sold within 1 year retains long-term character under IRC §1223(9).
	t.Run("inherited-long-term", func(t *testing.T) {
		h, acct := newTestBrokerageHousehold(t, "inh-broker", "2026-01-01", 100000)
		m := standardBrokerageMapping()
		m.AcquisitionTypeColumn = "AcqType"
		csv := strings.Join([]string{
			"Date,Action,Symbol,Shares,Price,Commission,Amount,CostBasis,TaxChar,AcqType,Ref",
			"2025-11-01,opening_lot,VTI,4,$250.00,$0.00,,$1000.00,,inherited,inh-1",
			"2026-02-01,sell,VTI,4,$260.00,$0.00,$1040.00,,,,sell-inh",
		}, "\n") + "\n"
		res, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
			Account:         "inh-broker",
			Revision:        acct.Revision,
			Statement:       csv,
			CSVMapping:      m,
			LotReliefPolicy: "fifo",
		})
		if err != nil {
			t.Fatalf("inherited import failed: %v", err)
		}
		leg := res.Rows[1].LotRelief[0]
		if leg.Term != "long" || leg.AcquisitionType != planning.BrokerageInherited || leg.RealizedGain.Cents() != 4000 {
			t.Fatalf("expected long-term inherited gain $40.00, got %+v", leg)
		}
	})
}

func TestBrokerageStatementExclusions(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestBrokerageHousehold(t, "excl-broker", "2026-01-01", 500000)
	m := standardBrokerageMapping()
	m.DescriptionColumn = "Desc"
	m.WashSaleColumn = "WashSale"
	m.BasisMethodColumn = "BasisMethod"

	csv := strings.Join([]string{
		"Date,Action,Symbol,Desc,Shares,Price,Commission,Amount,CostBasis,TaxChar,WashSale,BasisMethod,Ref",
		"2026-01-05,buy,SPAXX,Fidelity Govt Money Market,100,$1.00,$0.00,-$100.00,,,,,sweep-1",
		"2026-01-06,dividend,VMFXX,Vanguard Federal Money Market,,,,$5.25,,,,,sweep-2",
		"2026-01-07,buy,SWVXX,Schwab Value Advantage Money Fund,50,$1.00,$0.00,-$50.00,,,,,sweep-3",
		"2026-01-08,sell,VFIAX,Mutual fund sale,2,$500.00,$0.00,$1000.00,,,,average_cost,avg-1",
		"2026-01-09,sell,VTI,Equity sale with wash loss,1,$250.00,$0.00,$250.00,,,$12.50,,wash-1",
		"2026-01-10,dividend,VNQ,REIT distribution,,,,$20.00,,return_of_capital,,,roc-1",
	}, "\n") + "\n"

	req := planning.BrokerageStatementRequest{
		Account:         "excl-broker",
		Revision:        acct.Revision,
		Statement:       csv,
		CSVMapping:      m,
		LotReliefPolicy: "fifo",
	}
	prev, err := h.PreviewBrokerageStatement(ctx, req)
	if err != nil {
		t.Fatalf("PreviewBrokerageStatement: %v", err)
	}
	if prev.Ready || len(prev.Rows) != 6 {
		t.Fatalf("expected ready=false with 6 rows, got %+v", prev)
	}
	wantSubstrings := []string{
		"SPAXX/VMFXX/SWVXX",
		"SPAXX/VMFXX/SWVXX",
		"SPAXX/VMFXX/SWVXX",
		"1.1012-1(e)",
		"1091",
		"return of capital",
	}
	for i, want := range wantSubstrings {
		if prev.Rows[i].Status != "unsupported-row" || !strings.Contains(prev.Rows[i].Reason, want) {
			t.Fatalf("row %d: want unsupported-row containing %q, got %+v", i, want, prev.Rows[i])
		}
	}
	if _, err := h.ImportBrokerageStatement(ctx, req); err == nil {
		t.Fatal("expected import to fail closed on unsupported rows")
	}
	got, _ := h.InvestmentAccount(ctx, "excl-broker")
	if got.Revision != "1" || findCashCents(t, got) != 500000 {
		t.Fatalf("account mutated on excluded rows: %+v", got)
	}
}

func TestBrokerageStatementIDLessIdentityReview(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestBrokerageHousehold(t, "idless-broker", "2026-01-01", 500000)
	m := &planning.BrokerageCSVMapping{
		Currency:        "USD",
		DateFormat:      "YYYY-MM-DD",
		DateColumn:      "Date",
		ActionColumn:    "Action",
		SymbolColumn:    "Symbol",
		SharesColumn:    "Shares",
		PriceColumn:     "Price",
		ReferencePolicy: "review_missing",
		AmountFormat:    "currency",
	}
	// Two identical same-day buys with no reference column: must never silently collapse.
	csv := strings.Join([]string{
		"Date,Action,Symbol,Shares,Price",
		"2026-01-12,buy,VTI,2,$250.00",
		"2026-01-12,buy,VTI,2,$250.00",
	}, "\n") + "\n"

	req := planning.BrokerageStatementRequest{
		Account:    "idless-broker",
		Revision:   acct.Revision,
		Statement:  csv,
		CSVMapping: m,
	}
	prev, err := h.PreviewBrokerageStatement(ctx, req)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if prev.Ready || len(prev.Rows) != 2 {
		t.Fatalf("expected ready=false with 2 needs-reference rows, got %+v", prev)
	}
	r0, r1 := prev.Rows[0].ReferenceReview, prev.Rows[1].ReferenceReview
	if prev.Rows[0].Status != "needs-reference" || prev.Rows[1].Status != "needs-reference" || r0 == nil || r1 == nil || r0.RowToken == r1.RowToken {
		t.Fatalf("expected distinct row tokens for identical same-day buys: %+v %+v", prev.Rows[0], prev.Rows[1])
	}

	// Assigning the same FITID to both rows must fail closed.
	dupChoice := req
	dupChoice.RowReferences = map[string]planning.CSVReferenceChoice{
		r0.RowToken: {Action: "new", FITID: "same-id", CandidateVersion: r0.CandidateVersion},
		r1.RowToken: {Action: "new", FITID: "same-id", CandidateVersion: r1.CandidateVersion},
	}
	if _, err := h.PreviewBrokerageStatement(ctx, dupChoice); err == nil {
		t.Fatal("expected duplicate FITID assignment to fail")
	}

	// Assign distinct durable IDs and import atomically.
	resolvedReq := req
	resolvedReq.RowReferences = map[string]planning.CSVReferenceChoice{
		r0.RowToken: {Action: "new", FITID: "buy-line-2", CandidateVersion: r0.CandidateVersion},
		r1.RowToken: {Action: "new", FITID: "buy-line-3", CandidateVersion: r1.CandidateVersion},
	}
	imp, err := h.ImportBrokerageStatement(ctx, resolvedReq)
	if err != nil {
		t.Fatalf("import resolved ID-less rows: %v", err)
	}
	if !imp.Ready || imp.AppliedCount != 2 || imp.DuplicateCount != 0 || imp.Revision != "3" {
		t.Fatalf("unexpected import result: %+v", imp)
	}
	got, _ := h.InvestmentAccount(ctx, "idless-broker")
	if findCashCents(t, got) != 400000 {
		t.Fatalf("expected $4,000.00 remaining cash, got %d", findCashCents(t, got))
	}
	if _, ok := findLot(got, "buy-line-2"); !ok {
		t.Fatal("missing buy-line-2 lot")
	}
	if _, ok := findLot(got, "buy-line-3"); !ok {
		t.Fatal("missing buy-line-3 lot")
	}

	// Re-importing the exact same ID-less CSV WITHOUT rowReferences resolves saved tokens as duplicates!
	reimp, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:    "idless-broker",
		Revision:   got.Revision,
		Statement:  csv,
		CSVMapping: m,
	})
	if err != nil {
		t.Fatalf("re-import ID-less CSV: %v", err)
	}
	if !reimp.Ready || reimp.AppliedCount != 0 || reimp.DuplicateCount != 2 || reimp.Revision != got.Revision {
		t.Fatalf("expected 0 applied and 2 duplicates on ID-less re-import, got %+v", reimp)
	}
	if reimp.Rows[0].ReferenceReview == nil || reimp.Rows[0].ReferenceReview.SavedFITID != "buy-line-2" {
		t.Fatalf("expected SavedFITID=buy-line-2, got %+v", reimp.Rows[0].ReferenceReview)
	}
}

func TestBrokerageStatementNewestFirstAndValidation(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestBrokerageHousehold(t, "order-broker", "2026-01-01", 500000)

	// Newest-first CSV: sell on line 2 (2026-02-10), buy on line 3 (2026-02-05).
	csv := strings.Join([]string{
		"Date,Action,Symbol,Shares,Price,Commission,Amount,CostBasis,TaxChar,Ref",
		"2026-02-10,sell,VTI,2,$260.00,$0.00,$520.00,,,sell-1",
		"2026-02-05,buy,VTI,4,$250.00,$0.00,-$1000.00,,,buy-1",
	}, "\n") + "\n"

	imp, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:         "order-broker",
		Revision:        acct.Revision,
		Statement:       csv,
		CSVMapping:      standardBrokerageMapping(),
		LotReliefPolicy: "fifo",
	})
	if err != nil {
		t.Fatalf("newest-first import failed: %v", err)
	}
	if !imp.Ready || imp.AppliedCount != 2 || imp.Rows[0].CSVLine != 2 || imp.Rows[1].CSVLine != 3 {
		t.Fatalf("unexpected newest-first result: %+v", imp)
	}
	if len(imp.Rows[0].LotRelief) != 1 || imp.Rows[0].LotRelief[0].LotID != "buy-1" || imp.Rows[0].LotRelief[0].RealizedGain.Cents() != 2000 {
		t.Fatalf("expected sell on line 2 to relieve buy-1 with $20 gain, got %+v", imp.Rows[0].LotRelief)
	}

	// Stale revision on new activity returns ErrRevisionConflict.
	newCSV := strings.Join([]string{
		"Date,Action,Symbol,Shares,Price,Commission,Amount,CostBasis,TaxChar,Ref",
		"2026-02-15,interest,,,,,$5.00,,,int-stale",
	}, "\n") + "\n"
	_, err = h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:    "order-broker",
		Revision:   "1", // stale, current is 3
		Statement:  newCSV,
		CSVMapping: standardBrokerageMapping(),
	})
	if !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict, got %v", err)
	}

	// Invalid policy, lotSelections with fifo, European decimal comma, and mismatched amount fail closed.
	if _, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account: "order-broker", Revision: "3", Statement: newCSV, CSVMapping: standardBrokerageMapping(), LotReliefPolicy: "average_cost",
	}); err == nil {
		t.Fatal("expected error for invalid lotReliefPolicy")
	}
	if _, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account: "order-broker", Revision: "3", Statement: newCSV, CSVMapping: standardBrokerageMapping(), LotReliefPolicy: "fifo",
		LotSelections: map[string][]planning.BrokerageLotSelection{"sell-1": {{LotID: "buy-1", Shares: mustStmtShares(t, "1")}}},
	}); err == nil {
		t.Fatal("expected error for lotSelections combined with fifo")
	}
	euroCSV := "Date,Action,Symbol,Shares,Price,Commission,Amount,CostBasis,TaxChar,Ref\n2026-02-15,interest,,,,,\"10,07\",,,int-euro\n"
	if _, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account: "order-broker", Revision: "3", Statement: euroCSV, CSVMapping: standardBrokerageMapping(),
	}); err == nil {
		t.Fatal("expected error for European decimal comma amount")
	}
}

type failNthPutStore struct {
	household.Store
	failAt int
}

type failNthPutWriter struct {
	household.Writer
	count  int
	failAt int
}

func (w *failNthPutWriter) Put(k household.Key, value []byte) error {
	w.count++
	if w.count == w.failAt {
		return errors.New("injected mid-transaction write failure")
	}
	return w.Writer.Put(k, value)
}

func (s *failNthPutStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	return s.Store.Update(ctx, func(tx household.Writer) error {
		return fn(&failNthPutWriter{Writer: tx, failAt: s.failAt})
	})
}

func TestBrokerageStatementAtomicRollbackOnMidTxFailure(t *testing.T) {
	ctx := t.Context()
	base := memory.New()
	wrapped := &failNthPutStore{Store: base}
	h, err := planning.WithStore(wrapped)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	cash := planning.USDFromCents(500000)
	acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "atomic-broker",
			Name:        "Atomic Broker",
			Owners:      []string{"Finch"},
			Institution: "Synthetic Custodian",
			Kind:        "brokerage",
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(cash),
			Holdings:    []planning.InvestmentHolding{{Name: "Settled Cash", AssetClass: "cash", Value: cash}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Inject a write failure on the 4th Put (after row 1 has already written revision 2).
	wrapped.failAt = 4
	csv := strings.Join([]string{
		"Date,Action,Symbol,Shares,Price,Commission,Amount,CostBasis,TaxChar,Ref",
		"2026-01-10,buy,VTI,2,$250.00,$0.00,-$500.00,,,buy-1",
		"2026-01-15,interest,,,,,$10.07,,,int-1",
	}, "\n") + "\n"
	_, err = h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:    "atomic-broker",
		Revision:   acct.Revision,
		Statement:  csv,
		CSVMapping: standardBrokerageMapping(),
	})
	if err == nil || !strings.Contains(err.Error(), "injected mid-transaction write failure") {
		t.Fatalf("expected injected mid-tx failure, got %v", err)
	}

	wrapped.failAt = 0
	got, err := h.InvestmentAccount(ctx, "atomic-broker")
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != "1" || findCashCents(t, got) != 500000 || len(got.Account.Holdings) != 1 {
		t.Fatalf("partial revision survived mid-tx failure: %+v", got)
	}
	vals, err := h.InvestmentValuations(ctx, "atomic-broker")
	if err != nil || len(vals) != 1 {
		t.Fatalf("expected 1 valuation after rollback, got %d err=%v", len(vals), err)
	}
}
