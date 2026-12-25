package planning

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func nwbAssertIdentity(t *testing.T, res NetWorthBridgeResult) {
	t.Helper()
	if !res.ReconciledToCent {
		t.Fatalf("expected ReconciledToCent=true, got false")
	}
	if err := res.Validate(); err != nil {
		t.Fatalf("NetWorthBridgeResult.Validate failed: %v", err)
	}
	gotClosing := res.KnownOpeningNetWorth.Cents() +
		res.NetCashSavings.Cents() +
		res.MarketReturn.Cents() +
		res.DebtPrincipalPaydown.Cents() +
		res.AssetValuationDelta.Cents() -
		res.TaxesAndFees.Cents() +
		res.UnexplainedResidual.Cents()
	if gotClosing != res.KnownClosingNetWorth.Cents() {
		t.Fatalf("waterfall identity mismatch: LHS=%d != KnownClosingNetWorth=%d", gotClosing, res.KnownClosingNetWorth.Cents())
	}
	var resSum int64
	for _, item := range res.ResidualBreakdown {
		resSum += item.Amount.Cents()
	}
	if resSum != res.UnexplainedResidual.Cents() {
		t.Fatalf("residualBreakdown sum=%d != unexplainedResidual=%d", resSum, res.UnexplainedResidual.Cents())
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal(NetWorthBridgeResult): %v", err)
	}
	var roundTrip NetWorthBridgeResult
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatalf("strict json.Unmarshal(NetWorthBridgeResult): %v\nraw=%s", err, raw)
	}
}

// seedWorkedCase2Household builds the canonical C7 Section 4.2 Case 2 household:
//   - Opening (2026-05-31): Checking $10,000.00, Card -$500.00, Escrow $2,000.00 (C=$11,500.00);
//     Brokerage I=$50,000.00; Mortgage D=$200,000.00; Home $400,000.00 + Car $20,000.00 (A=$420,000.00)
//     -> Opening Net Worth = $281,500.00.
//   - June events in (2026-05-31, 2026-06-30]:
//     1. Paycheck +$6,000.00 (checking)
//     2. Groceries -$1,500.00 (checking) + -$700.00 (card)
//     3. Paired card payment (CardPayment: true): -$500.00 (checking), +$500.00 (card)
//     4. Federal estimated tax -$1,000.00 (checking, category: "taxes")
//     5. Mortgage payment -$1,800.00 (checking): principal $600, interest $900, escrow $300
//     6. Escrow property tax disbursement -$400.00 (category: "property-tax")
//     7. Checking -> Brokerage transfer: -$1,500.00 (checking) + InvestmentFlow +$1,500.00 (brok-1)
//     8. Brokerage trade commission $9.95 + gross market return +$1,209.95 -> closing $52,700.00
//     9. Home $400,000 -> $403,000 (+$3,000), Car $20,000 -> $19,650 (-$350)
//   - June budget close: ReconcileMonth("2026-06", juneCheckingCloseCents)
func seedWorkedCase2Household(t *testing.T, h *Household, juneCheckingCloseCents int64) {
	t.Helper()
	ctx := context.Background()

	// Opening Budget cash on 2026-05-01 and reconciled May close ($10,000.00).
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(1000000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(1000000), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-05): %v", err)
	}

	// Credit card register: -$500.00 balance on 2026-05-31.
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "cc-bank",
		AccountID:   "cc-acct",
		Destination: "card-1",
		Statement: testCardOFX("cc-acct", "20260501", "20260531", "-500.00", "20260531",
			testOFXTrn("DEBIT", "20260520", "-500.00", "card-may-1", "May Groceries"),
		),
	}); err != nil {
		t.Fatalf("ImportBankStatement(card-1 May): %v", err)
	}

	// June card statement: +$500.00 payment (CardPayment: true) and -$700.00 groceries -> -$700.00 closing.
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "cc-bank",
		AccountID:   "cc-acct",
		Destination: "card-1",
		Statement: testCardOFX("cc-acct", "20260601", "20260630", "-700.00", "20260630",
			testOFXTrn("CREDIT", "20260605", "500.00", "card-jun-pay", "Card Payment"),
			testOFXTrn("DEBIT", "20260612", "-700.00", "card-jun-groc", "Market"),
		),
		Transfers: map[string]BankTransferSelection{
			"card-jun-pay": {ID: "card-pay-jun", Counterparty: "checking-1", CardPayment: true},
		},
	}); err != nil {
		t.Fatalf("ImportBankStatement(card-1 June): %v", err)
	}

	// June checking statement (OFX) containing all 6 checking events:
	// 1. Paycheck +$6,000.00
	// 2. Groceries -$1,500.00
	// 3. Card payment -$500.00 (paired with card-1 CardPayment: true)
	// 4. Federal estimated tax -$1,000.00 (attributed to "taxes")
	// 5. Mortgage payment -$1,800.00 (split via RecordLoanPayment: $600 principal, $900 interest, $300 escrow)
	// 7. Checking -> Brokerage transfer -$1,500.00
	checkingOFX := "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n" +
		"<OFX><SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20260630120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>" +
		"<BANKMSGSRSV1><STMTTRNRS><TRNUID>chk-jun<STATUS><CODE>0<SEVERITY>INFO</STATUS><STMTRS><CURDEF>USD" +
		"<BANKACCTFROM><BANKID>chk-bank<ACCTID>chk-acct<ACCTTYPE>CHECKING</BANKACCTFROM>" +
		"<BANKTRANLIST><DTSTART>20260601000000<DTEND>20260630120000\n" +
		testOFXTrn("CREDIT", "20260601", "6000.00", "jun-paycheck", "Employer Payroll") + "\n" +
		testOFXTrn("DEBIT", "20260604", "-1500.00", "jun-groceries", "Groceries") + "\n" +
		testOFXTrn("DEBIT", "20260605", "-500.00", "chk-card-pay", "Card Payment") + "\n" +
		testOFXTrn("DEBIT", "20260606", "-1800.00", "jun-mortgage", "Lender Servicer") + "\n" +
		testOFXTrn("DEBIT", "20260610", "-1500.00", "jun-brok-xfer", "Vanguard Brokerage Transfer") + "\n" +
		testOFXTrn("DEBIT", "20260615", "-1000.00", "jun-tax", "US Treasury") + "\n" +
		"</BANKTRANLIST><LEDGERBAL><BALAMT>9700.00<DTASOF>20260630120000</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>\n"
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "chk-bank",
		AccountID:   "chk-acct",
		Destination: "checking-1",
		Statement:   checkingOFX,
		Transfers: map[string]BankTransferSelection{
			"chk-card-pay": {ID: "card-pay-jun", Counterparty: "card-1", CardPayment: true},
		},
	}); err != nil {
		t.Fatalf("ImportBankStatement(checking-1 June): %v", err)
	}
	junSpending, err := h.CategorySpending(ctx, CategorySpendingRequest{Month: "2026-06"})
	if err != nil {
		t.Fatalf("CategorySpending(2026-06): %v", err)
	}
	postingRev := func(fitID string) Revision {
		for _, row := range junSpending.Postings {
			if row.Destination == "checking-1" && row.FITID == fitID {
				return row.Revision
			}
		}
		t.Fatalf("missing imported checking posting %q", fitID)
		return ""
	}
	if _, err := h.AttributeBankPosting(ctx, AttributeBankPostingRequest{
		Destination: "checking-1",
		FITID:       "jun-groceries",
		Revision:    postingRev("jun-groceries"),
		Allocations: []PostingAllocation{{Category: "groceries", Amount: USDFromCents(150000)}},
	}); err != nil {
		t.Fatalf("AttributeBankPosting(groceries): %v", err)
	}
	if _, err := h.AttributeBankPosting(ctx, AttributeBankPostingRequest{
		Destination: "checking-1",
		FITID:       "jun-tax",
		Revision:    postingRev("jun-tax"),
		Allocations: []PostingAllocation{{Category: "taxes", Amount: USDFromCents(100000)}},
	}); err != nil {
		t.Fatalf("AttributeBankPosting(tax): %v", err)
	}
	if _, err := h.AttributeBankPosting(ctx, AttributeBankPostingRequest{
		Destination: "checking-1",
		FITID:       "jun-brok-xfer",
		Revision:    postingRev("jun-brok-xfer"),
		Allocations: []PostingAllocation{{Category: "investing", Amount: USDFromCents(150000)}},
	}); err != nil {
		t.Fatalf("AttributeBankPosting(brok-xfer): %v", err)
	}

	// 5. Mortgage loan ($200,000.00 principal, $2,000.00 opening escrow on 2026-05-01)
	//    + June mortgage payment (-$1,800.00 checking: $600 principal, $900 interest, $300 escrow).
	if _, err := h.SaveLenderLoan(ctx, LenderLoan{
		ID:            "mortgage-1",
		Date:          "2026-05-01",
		Principal:     USDFromCents(20000000),
		OpeningEscrow: mcUSDPtr(200000),
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	if _, err := h.RecordLoanPayment(ctx, RecordLoanPaymentRequest{
		Destination: "checking-1",
		FITID:       "jun-mortgage",
		Revision:    postingRev("jun-mortgage"),
		LoanID:      "mortgage-1",
		Principal:   USDFromCents(60000),
		Interest:    USDFromCents(90000),
		Escrow:      mcUSDPtr(30000),
	}); err != nil {
		t.Fatalf("RecordLoanPayment: %v", err)
	}

	// 6. Escrow property tax disbursement ($400.00, category: "property-tax").
	if _, err := h.RecordEscrowDisbursement(ctx, EscrowDisbursement{
		LoanID:   "mortgage-1",
		ID:       "escrow-tax-jun",
		Date:     "2026-06-20",
		Category: "property-tax",
		Amount:   USDFromCents(40000),
	}); err != nil {
		t.Fatalf("RecordEscrowDisbursement: %v", err)
	}

	// 8. Brokerage account: $50,000.00 on 2026-05-31, deposit $1,500.00 on 2026-06-10,
	//    trade with $9.95 commission on 2026-06-10, closing $52,700.00 on 2026-06-30.
	brokMay, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "brok-1",
			Name:        "Taxable Brokerage",
			Owners:      []string{"household"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-05-31",
			Balance:     KnownBalance(USDFromCents(5000000)),
			Holdings: []InvestmentHolding{
				{Name: "Settlement Cash", AssetClass: "cash", Value: USDFromCents(500000)},
				{Symbol: "VTI", Name: "Vanguard Total Stock", AssetClass: "us_equity", Value: USDFromCents(4500000), CostBasis: mcUSDPtr(4500000), Lot: &BrokerageLot{ID: "lot-init", Acquired: "2025-01-15", Shares: 450}},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(May): %v", err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID:        "flow-jun-1",
		Date:      "2026-06-10",
		ToAccount: "brok-1",
		Amount:    USDFromCents(150000),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow: %v", err)
	}
	// Record brokerage cash after $1,500 deposit, then execute trade with $9.95 commission.
	brokFunded, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "brok-1",
			Name:        "Taxable Brokerage",
			Owners:      []string{"household"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-10",
			Balance:     KnownBalance(USDFromCents(5150000)),
			Holdings: []InvestmentHolding{
				{Name: "Settlement Cash", AssetClass: "cash", Value: USDFromCents(650000)},
				{Symbol: "VTI", Name: "Vanguard Total Stock", AssetClass: "us_equity", Value: USDFromCents(4500000), CostBasis: mcUSDPtr(4500000), Lot: &BrokerageLot{ID: "lot-init", Acquired: "2025-01-15", Shares: 450}},
			},
		},
		Revision: brokMay.Revision,
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(June funded): %v", err)
	}
	brokTraded, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account:  "brok-1",
		Revision: brokFunded.Revision,
		Trade: BrokerageTrade{
			ID:         "trade-jun-1",
			Date:       "2026-06-10",
			Side:       "buy",
			Symbol:     "VTI",
			Shares:     10,
			Price:      USDFromCents(10000),
			Commission: USDFromCents(995),
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageTrade: %v", err)
	}
	// Closing 2026-06-30 valuation: $52,700.00 ($50,000 + $1,500 - $9.95 + $1,209.95).
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "brok-1",
			Name:        "Taxable Brokerage",
			Owners:      []string{"household"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-30",
			Balance:     KnownBalance(USDFromCents(5270000)),
		},
		Revision: brokTraded.Revision,
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(June close): %v", err)
	}

	// 9. Home RealEstateProperty (PurchasePrice $350,000.00 must never be substituted) + Car OtherAsset.
	if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
		Property: RealEstateProperty{
			ID:                        "home-1",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "household",
			PurchaseDate:              "2024-01-15",
			PurchasePrice:             USDFromCents(35000000),
			PrimaryResidenceStartDate: "2024-01-15",
			PrimaryResidenceEndDate:   "2026-12-31",
			LenderLoanID:              "mortgage-1",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}

	carValMay := USDFromCents(2000000)
	carEnv, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
		EffectiveAt: "2026-05-31",
		Payload: OtherAsset{
			ID:           "car-1",
			Name:         "Family Vehicle",
			Kind:         OtherAssetVehicle,
			ValuationUSD: &carValMay,
			ValuedAsOf:   "2026-05-31",
		},
	})
	if err != nil {
		t.Fatalf("SaveOtherAsset(May): %v", err)
	}
	carValJun := USDFromCents(1965000)
	if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
		EffectiveAt:      "2026-06-30",
		ExpectedRevision: carEnv.Revision,
		Payload: OtherAsset{
			ID:           "car-1",
			Name:         "Family Vehicle",
			Kind:         OtherAssetVehicle,
			ValuationUSD: &carValJun,
			ValuedAsOf:   "2026-06-30",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset(June): %v", err)
	}

	// June confirmed Budget close.
	if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(juneCheckingCloseCents), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-06): %v", err)
	}
}

func TestNetWorthBridgeWorkedCase2A(t *testing.T) {
	ctx := context.Background()

	for _, backend := range openBalanceSheetStores(t) {
		t.Run(backend.name, func(t *testing.T) {
			h := backend.open(t)
			seedWorkedCase2Household(t, h, 970000)

			res, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
				FromDate:                   "2026-05-31",
				ToDate:                     "2026-06-30",
				FromRealEstateMarketValues: map[string]USD{"home-1": USDFromCents(40000000)},
				ToRealEstateMarketValues:   map[string]USD{"home-1": USDFromCents(40300000)},
			})
			if err != nil {
				t.Fatalf("NetWorthBridge(Case 2A): %v", err)
			}
			nwbAssertIdentity(t, res)

			if !res.Complete {
				t.Fatalf("Complete = false, want true (missingInputs=%v)", res.MissingInputs)
			}
			if res.Currency != "USD" {
				t.Fatalf("Currency = %q, want USD", res.Currency)
			}
			if res.KnownOpeningNetWorth.Cents() != 28150000 {
				t.Fatalf("KnownOpeningNetWorth = %s, want $281,500.00", res.KnownOpeningNetWorth)
			}
			if res.KnownClosingNetWorth.Cents() != 28685000 {
				t.Fatalf("KnownClosingNetWorth = %s, want $286,850.00", res.KnownClosingNetWorth)
			}
			if res.KnownNetWorthChange.Cents() != 535000 {
				t.Fatalf("KnownNetWorthChange = %s, want $5,350.00", res.KnownNetWorthChange)
			}
			if openVal, ok := res.OpeningNetWorth.Value(); !ok || openVal.Cents() != 28150000 {
				t.Fatalf("OpeningNetWorth = (%s, %t), want ($281,500.00, true)", openVal, ok)
			}
			if closeVal, ok := res.ClosingNetWorth.Value(); !ok || closeVal.Cents() != 28685000 {
				t.Fatalf("ClosingNetWorth = (%s, %t), want ($286,850.00, true)", closeVal, ok)
			}
			if chgVal, ok := res.NetWorthChange.Value(); !ok || chgVal.Cents() != 535000 {
				t.Fatalf("NetWorthChange = (%s, %t), want ($5,350.00, true)", chgVal, ok)
			}

			// Verify all 6 waterfall attribution buckets to the exact integer cent.
			if res.NetCashSavings.Cents() != 230000 {
				t.Fatalf("NetCashSavings = %s, want $2,300.00", res.NetCashSavings)
			}
			if res.MarketReturn.Cents() != 120995 {
				t.Fatalf("MarketReturn = %s, want $1,209.95", res.MarketReturn)
			}
			if res.DebtPrincipalPaydown.Cents() != 60000 {
				t.Fatalf("DebtPrincipalPaydown = %s, want $600.00", res.DebtPrincipalPaydown)
			}
			if res.AssetValuationDelta.Cents() != 265000 {
				t.Fatalf("AssetValuationDelta = %s, want $2,650.00", res.AssetValuationDelta)
			}
			if res.TaxesAndFees.Cents() != 140995 {
				t.Fatalf("TaxesAndFees = %s, want $1,409.95", res.TaxesAndFees)
			}
			if res.UnexplainedResidual.Cents() != 0 {
				t.Fatalf("UnexplainedResidual = %s, want $0.00 (breakdown=%+v)", res.UnexplainedResidual, res.ResidualBreakdown)
			}
			if len(res.ResidualBreakdown) != 0 {
				t.Fatalf("ResidualBreakdown = %+v, want empty slice", res.ResidualBreakdown)
			}
			if len(res.MissingInputs) != 0 {
				t.Fatalf("MissingInputs = %v, want empty slice", res.MissingInputs)
			}

			// Verify TaxesAndFeesBreakdown and MarketReturnBreakdown.
			if res.TaxesAndFeesBreakdown.CashTaxes.Cents() != 100000 ||
				res.TaxesAndFeesBreakdown.CashFees.Cents() != 0 ||
				res.TaxesAndFeesBreakdown.EscrowTaxes.Cents() != 40000 ||
				res.TaxesAndFeesBreakdown.BrokerageCommissions.Cents() != 995 {
				t.Fatalf("TaxesAndFeesBreakdown = %+v, want {1000.00, 0.00, 400.00, 9.95}", res.TaxesAndFeesBreakdown)
			}
			if res.MarketReturnBreakdown.RecordedDividends.Cents() != 0 ||
				res.MarketReturnBreakdown.RecordedInterest.Cents() != 0 ||
				res.MarketReturnBreakdown.PriceAndOtherReturn.Cents() != 120995 {
				t.Fatalf("MarketReturnBreakdown = %+v, want {0.00, 0.00, 1209.95}", res.MarketReturnBreakdown)
			}

			// Verify sleeve totals.
			if res.Sleeves.Cash.Opening.Cents() != 1150000 || res.Sleeves.Cash.Closing.Cents() != 1090000 || res.Sleeves.Cash.Delta.Cents() != -60000 {
				t.Fatalf("Sleeves.Cash = %+v, want {11500.00, 10900.00, -600.00}", res.Sleeves.Cash)
			}
			if res.Sleeves.Investments.Opening.Cents() != 5000000 || res.Sleeves.Investments.Closing.Cents() != 5270000 || res.Sleeves.Investments.Delta.Cents() != 270000 {
				t.Fatalf("Sleeves.Investments = %+v, want {50000.00, 52700.00, 2700.00}", res.Sleeves.Investments)
			}
			if res.Sleeves.Debt.Opening.Cents() != 20000000 || res.Sleeves.Debt.Closing.Cents() != 19940000 || res.Sleeves.Debt.Delta.Cents() != -60000 {
				t.Fatalf("Sleeves.Debt = %+v, want {200000.00, 199400.00, -600.00}", res.Sleeves.Debt)
			}
			if res.Sleeves.RealEstate.Opening.Cents() != 40000000 || res.Sleeves.RealEstate.Closing.Cents() != 40300000 || res.Sleeves.RealEstate.Delta.Cents() != 300000 {
				t.Fatalf("Sleeves.RealEstate = %+v, want {400000.00, 403000.00, 3000.00}", res.Sleeves.RealEstate)
			}
			if res.Sleeves.OtherAssets.Opening.Cents() != 2000000 || res.Sleeves.OtherAssets.Closing.Cents() != 1965000 || res.Sleeves.OtherAssets.Delta.Cents() != -35000 {
				t.Fatalf("Sleeves.OtherAssets = %+v, want {20000.00, 19650.00, -350.00}", res.Sleeves.OtherAssets)
			}
		})
	}
}

func TestNetWorthBridgeWorkedCase2B(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	// +$12.34 cash reconciliation plug ($9,712.34 instead of $9,700.00).
	seedWorkedCase2Household(t, h, 971234)

	res, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromDate:                   "2026-05-31",
		ToDate:                     "2026-06-30",
		FromRealEstateMarketValues: map[string]USD{"home-1": USDFromCents(40000000)},
		ToRealEstateMarketValues:   map[string]USD{"home-1": USDFromCents(40300000)},
	})
	if err != nil {
		t.Fatalf("NetWorthBridge(Case 2B): %v", err)
	}
	nwbAssertIdentity(t, res)

	if !res.Complete {
		t.Fatalf("Complete = false, want true")
	}
	if res.KnownClosingNetWorth.Cents() != 28686234 {
		t.Fatalf("KnownClosingNetWorth = %s, want $286,862.34", res.KnownClosingNetWorth)
	}
	// All 5 attribution buckets MUST stay fixed at Case 2A figures.
	if res.NetCashSavings.Cents() != 230000 ||
		res.MarketReturn.Cents() != 120995 ||
		res.DebtPrincipalPaydown.Cents() != 60000 ||
		res.AssetValuationDelta.Cents() != 265000 ||
		res.TaxesAndFees.Cents() != 140995 {
		t.Fatalf("Case 2B mutated attribution buckets: savings=%s market=%s debt=%s asset=%s tax=%s",
			res.NetCashSavings, res.MarketReturn, res.DebtPrincipalPaydown, res.AssetValuationDelta, res.TaxesAndFees)
	}
	if res.UnexplainedResidual.Cents() != 1234 {
		t.Fatalf("UnexplainedResidual = %s, want $12.34", res.UnexplainedResidual)
	}
	if len(res.ResidualBreakdown) != 1 ||
		res.ResidualBreakdown[0].Sleeve != NetWorthBridgeResidualSleeveCash ||
		res.ResidualBreakdown[0].Amount.Cents() != 1234 ||
		res.ResidualBreakdown[0].Reason != NetWorthBridgeReasonCashDelta {
		t.Fatalf("ResidualBreakdown = %+v, want [{cash 12.34 cash_reconciliation_or_unrecorded_cash_delta}]", res.ResidualBreakdown)
	}
}

func TestNetWorthBridgeWorkedCase2C(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	seedWorkedCase2Household(t, h, 970000)

	// Omit home-1 from ToRealEstateMarketValues: purchase price ($350,000) must NEVER be substituted.
	res, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromDate:                   "2026-05-31",
		ToDate:                     "2026-06-30",
		FromRealEstateMarketValues: map[string]USD{"home-1": USDFromCents(40000000)},
	})
	if err != nil {
		t.Fatalf("NetWorthBridge(Case 2C): %v", err)
	}
	nwbAssertIdentity(t, res)

	if res.Complete {
		t.Fatalf("Complete = true, want false")
	}
	if openVal, ok := res.OpeningNetWorth.Value(); !ok || openVal.Cents() != 28150000 {
		t.Fatalf("OpeningNetWorth = (%s, %t), want ($281,500.00, true)", openVal, ok)
	}
	if _, ok := res.ClosingNetWorth.Value(); ok {
		t.Fatalf("ClosingNetWorth must be unknown when home-1 is unvalued")
	}
	if _, ok := res.NetWorthChange.Value(); ok {
		t.Fatalf("NetWorthChange must be unknown when closing endpoint is incomplete")
	}
	if len(res.MissingInputs) != 1 || res.MissingInputs[0] != "missing-real-estate-valuation:property:home-1" {
		t.Fatalf("MissingInputs = %v, want [missing-real-estate-valuation:property:home-1]", res.MissingInputs)
	}
	// Closing known net worth omits home-1 entirely ($286,850 - $403,000 = -$116,150; never substitutes $350,000 purchase price).
	if res.KnownClosingNetWorth.Cents() != -11615000 {
		t.Fatalf("KnownClosingNetWorth = %s, want -$116,150.00", res.KnownClosingNetWorth)
	}
	// AssetValuationDelta includes only car-1 (-$350.00), while home-1's missing valuation surfaces in assets residual (-$400,000.00).
	if res.AssetValuationDelta.Cents() != -35000 {
		t.Fatalf("AssetValuationDelta = %s, want -$350.00", res.AssetValuationDelta)
	}
	if res.UnexplainedResidual.Cents() != -40000000 {
		t.Fatalf("UnexplainedResidual = %s, want -$400,000.00", res.UnexplainedResidual)
	}
	if len(res.ResidualBreakdown) != 1 ||
		res.ResidualBreakdown[0].Sleeve != NetWorthBridgeResidualSleeveAssets ||
		res.ResidualBreakdown[0].Amount.Cents() != -40000000 {
		t.Fatalf("ResidualBreakdown = %+v, want [{assets -400000.00 asset_added_or_removed_mid_period}]", res.ResidualBreakdown)
	}
}

func TestNetWorthBridgePayroll401kAndBrokerageIncomeBreakdown(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(500000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	// Extra fee category + tax refund test alongside payroll-to-401(k).
	if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
		ID:          "jun-wire-fee",
		Destination: "checking-1",
		Date:        "2026-06-05",
		Amount:      USDFromCents(-2500),
		Payee:       "Wire Fee",
		Category:    "wire-fee",
	}); err != nil {
		t.Fatalf("SaveManualPosting(wire-fee): %v", err)
	}
	taxRef, err := h.SaveManualPosting(ctx, ManualPostingRequest{
		ID:          "jun-tax-refund",
		Destination: "checking-1",
		Date:        "2026-06-06",
		Amount:      USDFromCents(20000),
		Payee:       "State Tax Refund",
	})
	if err != nil {
		t.Fatalf("SaveManualPosting(tax refund): %v", err)
	}
	if _, err := h.AttributeBankPosting(ctx, AttributeBankPostingRequest{
		Destination: "checking-1",
		FITID:       taxRef.FITID,
		Revision:    taxRef.Revision,
		Allocations: []PostingAllocation{{Category: "state-tax", Amount: USDFromCents(20000)}},
	}); err != nil {
		t.Fatalf("AttributeBankPosting(tax refund): %v", err)
	}

	// 401(k) receiving direct payroll contribution ($1,000.00, no checking debit -> positive netCashSavings!).
	k401, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID: "401k-1", Name: "Employer 401k", Owners: []string{"household"},
			Institution: "Fidelity", Kind: "401k", AsOf: "2026-05-31",
			Balance: KnownBalance(USDFromCents(1000000)),
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(401k May): %v", err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID: "payroll-401k-jun", Date: "2026-06-15", ToAccount: "401k-1", Amount: USDFromCents(100000),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow(401k): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID: "401k-1", Name: "Employer 401k", Owners: []string{"household"},
			Institution: "Fidelity", Kind: "401k", AsOf: "2026-06-30",
			Balance: KnownBalance(USDFromCents(1120000)), // +$200.00 market gain
		},
		Revision: k401.Revision,
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(401k June): %v", err)
	}

	// Taxable brokerage with dividend + DRIP commission ($2.50) + interest ($15.00) + price gain ($50.00).
	brok, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID: "brok-1", Name: "Brokerage", Owners: []string{"household"},
			Institution: "Vanguard", Kind: "brokerage", AsOf: "2026-05-31",
			Balance: KnownBalance(USDFromCents(2000000)),
			Holdings: []InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: USDFromCents(100000)},
				{Symbol: "VTI", Name: "VTI", AssetClass: "us_equity", Value: USDFromCents(1900000), CostBasis: mcUSDPtr(1900000), Lot: &BrokerageLot{ID: "lot-1", Acquired: "2025-01-01", Shares: 190}},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(brok May): %v", err)
	}
	brokDiv, err := h.PostBrokerageDividend(ctx, PostBrokerageDividendRequest{
		Account:  "brok-1",
		Revision: brok.Revision,
		Dividend: BrokerageDividend{
			ID:           "div-1",
			Date:         "2026-06-15",
			Symbol:       "VTI",
			Amount:       USDFromCents(12000), // $120.00 dividend
			TaxCharacter: "qualified",
			Reinvestment: &BrokerageReinvestment{
				Shares:     1,
				Price:      USDFromCents(10000),
				Commission: USDFromCents(250), // $2.50 DRIP commission
			},
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageDividend: %v", err)
	}
	brokInt, err := h.PostBrokerageInterest(ctx, PostBrokerageInterestRequest{
		Account:  "brok-1",
		Revision: brokDiv.Revision,
		Interest: BrokerageInterest{
			ID:     "int-1",
			Date:   "2026-06-25",
			Amount: USDFromCents(1500), // $15.00 interest
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageInterest: %v", err)
	}
	// Closing balance: $20,000 + $120 - $2.50 + $15 + $50 price gain = $20,182.50.
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID: "brok-1", Name: "Brokerage", Owners: []string{"household"},
			Institution: "Vanguard", Kind: "brokerage", AsOf: "2026-06-30",
			Balance: KnownBalance(USDFromCents(2018250)),
		},
		Revision: brokInt.Revision,
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(brok June): %v", err)
	}

	res, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromDate:                 "2026-05-31",
		ToDate:                   "2026-06-30",
		ExtraTaxAndFeeCategories: []string{"wire-fee"},
	})
	if err != nil {
		t.Fatalf("NetWorthBridge: %v", err)
	}
	nwbAssertIdentity(t, res)

	// Payroll-to-401(k) registers as +$1,000.00 netCashSavings; wire-fee and state-tax refund are in taxesAndFees (not savings).
	if res.NetCashSavings.Cents() != 100000 {
		t.Fatalf("NetCashSavings = %s, want $1,000.00", res.NetCashSavings)
	}
	// TaxesAndFees: cashTaxes -$200.00 (refund) + cashFees $25.00 (wire-fee) + brokerageCommissions $2.50 = -$172.50.
	if res.TaxesAndFeesBreakdown.CashTaxes.Cents() != -20000 ||
		res.TaxesAndFeesBreakdown.CashFees.Cents() != 2500 ||
		res.TaxesAndFeesBreakdown.BrokerageCommissions.Cents() != 250 ||
		res.TaxesAndFees.Cents() != -17250 {
		t.Fatalf("TaxesAndFees = %s (%+v), want -$172.50 {-200, 25, 0, 2.50}", res.TaxesAndFees, res.TaxesAndFeesBreakdown)
	}
	// MarketReturn: 401k ($200) + brokerage ($182.50 + $2.50 comm = $185) = $385.00;
	// dividends $120.00, interest $15.00, priceAndOther $250.00.
	if res.MarketReturn.Cents() != 38500 ||
		res.MarketReturnBreakdown.RecordedDividends.Cents() != 12000 ||
		res.MarketReturnBreakdown.RecordedInterest.Cents() != 1500 ||
		res.MarketReturnBreakdown.PriceAndOtherReturn.Cents() != 25000 {
		t.Fatalf("MarketReturn = %s (%+v), want $385.00 {120, 15, 250}", res.MarketReturn, res.MarketReturnBreakdown)
	}
	if res.UnexplainedResidual.Cents() != 0 {
		t.Fatalf("UnexplainedResidual = %s, want $0.00 (breakdown=%+v)", res.UnexplainedResidual, res.ResidualBreakdown)
	}
}

func TestNetWorthBridgeMultiCurrencyFXRevaluation(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(1000000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	// EUR 1,000.00 opened 2026-05-01; spend EUR 200.00 groceries on 2026-06-15; spend EUR 100.00 taxes on 2026-06-15.
	if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{
		Accounts: []CurrencyAccount{{
			ID:      "eur-checking",
			Date:    "2026-05-01",
			Opening: CurrencyAmount{Currency: "EUR", Amount: "1000.00"},
		}},
		Postings: []CurrencyPosting{
			{
				ID:       "eur-groc",
				Date:     "2026-06-15",
				Account:  "eur-checking",
				Kind:     "expense",
				Amount:   CurrencyAmount{Currency: "EUR", Amount: "200.00"},
				Category: "groceries",
			},
			{
				ID:       "eur-tax",
				Date:     "2026-06-15",
				Account:  "eur-checking",
				Kind:     "expense",
				Amount:   CurrencyAmount{Currency: "EUR", Amount: "100.00"},
				Category: "taxes",
			},
		},
	}); err != nil {
		t.Fatalf("SaveCurrencyBudgetRecords: %v", err)
	}
	if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
		Rates: []StatementQuote{
			{BaseCurrency: "EUR", QuoteCurrency: "USD", Rate: "1.1000", Date: "2026-05-31", Source: "ecb"},
			{BaseCurrency: "EUR", QuoteCurrency: "USD", Rate: "1.1200", Date: "2026-06-15", Source: "ecb"},
			{BaseCurrency: "EUR", QuoteCurrency: "USD", Rate: "1.1500", Date: "2026-06-30", Source: "ecb"},
		},
	}); err != nil {
		t.Fatalf("SaveExchangeRates: %v", err)
	}

	res, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromDate: "2026-05-31",
		ToDate:   "2026-06-30",
	})
	if err != nil {
		t.Fatalf("NetWorthBridge(FX): %v", err)
	}
	nwbAssertIdentity(t, res)

	// Opening: $10,000 + EUR 1,000 * 1.10 = $11,100.00
	// Closing: $10,000 + EUR 700 * 1.15 = $10,805.00 (delta = -$295.00)
	// Postings on 2026-06-15 @ 1.12: groceries -$224.00 (netCashSavings), taxes $112.00 (taxesAndFees) -> total flows -$336.00
	// FX revaluation: EUR 700 * (1.15-1.10) + EUR 300 * (1.12-1.10) = $35.00 + $6.00 = +$41.00!
	// Check: -$224.00 - $112.00 + $41.00 = -$295.00!
	if res.KnownOpeningNetWorth.Cents() != 1110000 || res.KnownClosingNetWorth.Cents() != 1080500 {
		t.Fatalf("net worth = (%s -> %s), want ($11,100.00 -> $10,805.00)", res.KnownOpeningNetWorth, res.KnownClosingNetWorth)
	}
	if res.NetCashSavings.Cents() != -22400 {
		t.Fatalf("NetCashSavings = %s, want -$224.00", res.NetCashSavings)
	}
	if res.TaxesAndFees.Cents() != 11200 || res.TaxesAndFeesBreakdown.CashTaxes.Cents() != 11200 {
		t.Fatalf("TaxesAndFees = %s (%+v), want $112.00 cashTaxes", res.TaxesAndFees, res.TaxesAndFeesBreakdown)
	}
	if res.UnexplainedResidual.Cents() != 4100 {
		t.Fatalf("UnexplainedResidual = %s, want $41.00", res.UnexplainedResidual)
	}
	if len(res.ResidualBreakdown) != 1 ||
		res.ResidualBreakdown[0].Sleeve != NetWorthBridgeResidualSleeveFX ||
		res.ResidualBreakdown[0].Amount.Cents() != 4100 ||
		res.ResidualBreakdown[0].Reason != NetWorthBridgeReasonCashFXRevaluation {
		t.Fatalf("ResidualBreakdown = %+v, want [{fx 41.00 cash_fx_revaluation}]", res.ResidualBreakdown)
	}
}

func TestNetWorthBridgeMidPeriodAdditionsAndInternalInvTransfer(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(1000000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}

	// Two existing investment accounts with an internal transfer between them (cancels to $0.00).
	invA, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID: "inv-a", Name: "Account A", Owners: []string{"household"},
			Institution: "Vanguard", Kind: "brokerage", AsOf: "2026-05-31",
			Balance: KnownBalance(USDFromCents(3000000)),
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(inv-a May): %v", err)
	}
	invB, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID: "inv-b", Name: "Account B", Owners: []string{"household"},
			Institution: "Fidelity", Kind: "brokerage", AsOf: "2026-05-31",
			Balance: KnownBalance(USDFromCents(1000000)),
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(inv-b May): %v", err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID: "internal-xfer-1", Date: "2026-06-10", FromAccount: "inv-a", ToAccount: "inv-b", Amount: USDFromCents(500000),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow(internal): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID: "inv-a", Name: "Account A", Owners: []string{"household"},
			Institution: "Vanguard", Kind: "brokerage", AsOf: "2026-06-30",
			Balance: KnownBalance(USDFromCents(2530000)), // -$5,000 xfer + $300 gain
		},
		Revision: invA.Revision,
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(inv-a June): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID: "inv-b", Name: "Account B", Owners: []string{"household"},
			Institution: "Fidelity", Kind: "brokerage", AsOf: "2026-06-30",
			Balance: KnownBalance(USDFromCents(1520000)), // +$5,000 xfer + $200 gain
		},
		Revision: invB.Revision,
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(inv-b June): %v", err)
	}

	// Mid-period newly opened investment account without opening mark ($4,000 unfunded -> investments residual, NOT marketReturn).
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID: "inv-new", Name: "New Account", Owners: []string{"household"},
			Institution: "Schwab", Kind: "brokerage", AsOf: "2026-06-20",
			Balance: KnownBalance(USDFromCents(400000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(inv-new): %v", err)
	}

	// Mid-period newly originated LenderLoan ($15,000 -> debt residual -$15,000, NOT negative debtPrincipalPaydown).
	if _, err := h.SaveLenderLoan(ctx, LenderLoan{
		ID:        "auto-loan-1",
		Date:      "2026-06-12",
		Principal: USDFromCents(1500000),
	}); err != nil {
		t.Fatalf("SaveLenderLoan(auto-loan-1): %v", err)
	}

	// Mid-period newly added OtherAsset ($18,000 -> assets residual +$18,000, NOT assetValuationDelta).
	boatVal := USDFromCents(1800000)
	if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
		EffectiveAt: "2026-06-12",
		Payload: OtherAsset{
			ID:           "boat-1",
			Name:         "Sailboat",
			Kind:         OtherAssetVehicle,
			ValuationUSD: &boatVal,
			ValuedAsOf:   "2026-06-12",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset(boat-1): %v", err)
	}

	res, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromDate: "2026-05-31",
		ToDate:   "2026-06-30",
	})
	if err != nil {
		t.Fatalf("NetWorthBridge(mid-period): %v", err)
	}
	nwbAssertIdentity(t, res)

	if res.NetCashSavings.Cents() != 0 {
		t.Fatalf("NetCashSavings = %s, want $0.00 (internal inv transfer cancels)", res.NetCashSavings)
	}
	if res.MarketReturn.Cents() != 50000 {
		t.Fatalf("MarketReturn = %s, want $500.00 (only inv-a + inv-b; inv-new excluded)", res.MarketReturn)
	}
	if res.DebtPrincipalPaydown.Cents() != 0 {
		t.Fatalf("DebtPrincipalPaydown = %s, want $0.00", res.DebtPrincipalPaydown)
	}
	if res.AssetValuationDelta.Cents() != 0 {
		t.Fatalf("AssetValuationDelta = %s, want $0.00", res.AssetValuationDelta)
	}
	// Total unexplained residual: +$4,000 (inv) - $15,000 (debt) + $18,000 (assets) = +$7,000.00.
	if res.UnexplainedResidual.Cents() != 700000 {
		t.Fatalf("UnexplainedResidual = %s, want $7,000.00", res.UnexplainedResidual)
	}
	if len(res.ResidualBreakdown) != 3 {
		t.Fatalf("len(ResidualBreakdown) = %d, want 3: %+v", len(res.ResidualBreakdown), res.ResidualBreakdown)
	}
	if res.ResidualBreakdown[0].Sleeve != NetWorthBridgeResidualSleeveInvestments || res.ResidualBreakdown[0].Amount.Cents() != 400000 ||
		res.ResidualBreakdown[1].Sleeve != NetWorthBridgeResidualSleeveDebt || res.ResidualBreakdown[1].Amount.Cents() != -1500000 ||
		res.ResidualBreakdown[2].Sleeve != NetWorthBridgeResidualSleeveAssets || res.ResidualBreakdown[2].Amount.Cents() != 1800000 {
		t.Fatalf("ResidualBreakdown = %+v, want [investments +4000, debt -15000, assets +18000]", res.ResidualBreakdown)
	}
}

func seedPersistedMonthlyClose(t *testing.T, h *Household, month string, bs MonthlyCloseBalanceSheet, schemaVersion int) {
	t.Helper()
	ctx := context.Background()
	start, end, err := monthlyCloseMonthBounds(month)
	if err != nil {
		t.Fatalf("monthlyCloseMonthBounds(%s): %v", month, err)
	}
	digest := strings.Repeat("a", 64)
	payload := MonthlyClose{
		Month:          month,
		MonthStart:     start,
		MonthEnd:       end,
		ClosedAsOf:     end,
		SnapshotDigest: digest,
		DomainDigests:  map[string]string{"budget": digest},
		Gates: []MonthlyCloseGateResult{
			{Code: MonthlyCloseGateBudgetClose, Blocking: true, Status: MonthlyCloseGateStatusPass, Message: "reconciled"},
			{Code: MonthlyCloseGateBankReconciliation, Blocking: true, Status: MonthlyCloseGateStatusPass, Message: "reconciled"},
			{Code: MonthlyCloseGateCardStatements, Blocking: true, Status: MonthlyCloseGateStatusPass, Message: "entered"},
			{Code: MonthlyCloseGateQuoteFreshness, Blocking: true, Status: MonthlyCloseGateStatusPass, Message: "fresh"},
			{Code: MonthlyCloseGateSweepReview, Blocking: false, Status: MonthlyCloseGateStatusNotApplicable, Message: "n/a"},
			{Code: MonthlyCloseGateMandateCompliance, Blocking: false, Status: MonthlyCloseGateStatusNotApplicable, Message: "n/a"},
		},
		BalanceSheet: bs,
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal(MonthlyClose): %v", err)
	}
	envJSON, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
		SchemaVersion: schemaVersion,
		Revision:      "1",
		Status:        storage.EnvelopeStatusActive,
		EffectiveAt:   end,
		RecordedAt:    time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
		Payload:       json.RawMessage(rawPayload),
	})
	if err != nil {
		t.Fatalf("storage.EncodeEnvelope: %v", err)
	}
	rowBytes, err := json.Marshal(storage.RevisionRecord{
		Revision: 1,
		Envelope: string(envJSON),
	})
	if err != nil {
		t.Fatalf("json.Marshal(RevisionRecord): %v", err)
	}
	if err := h.db.Update(ctx, func(w household.Writer) error {
		if err := w.Put(household.Key{Collection: monthlyCloseCollection, Parts: []string{month}}, rowBytes); err != nil {
			return err
		}
		return w.Put(household.Key{Collection: monthlyCloseRevisionCollection, Parts: []string{month, storage.FormatRevisionKey(1)}}, rowBytes)
	}); err != nil {
		t.Fatalf("seed monthly close %s: %v", month, err)
	}
}

func TestNetWorthBridgeSavedCloseMode(t *testing.T) {
	ctx := context.Background()

	for _, backend := range openBalanceSheetStores(t) {
		t.Run(backend.name, func(t *testing.T) {
			h := backend.open(t)
			seedWorkedCase2Household(t, h, 970000)

			// Persist immutable May and June MonthlyClose envelopes with their exact balance sheets.
			mayBS, err := evalBalanceSheet(t, h, "2026-05-31", map[string]USD{"home-1": USDFromCents(40000000)})
			if err != nil {
				t.Fatalf("evalBalanceSheet(May): %v", err)
			}
			junBS, err := evalBalanceSheet(t, h, "2026-06-30", map[string]USD{"home-1": USDFromCents(40300000)})
			if err != nil {
				t.Fatalf("evalBalanceSheet(June): %v", err)
			}
			seedPersistedMonthlyClose(t, h, "2026-05", mayBS, MonthlyCloseSchemaVersion)
			seedPersistedMonthlyClose(t, h, "2026-06", junBS, MonthlyCloseSchemaVersion)

			res, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
				FromCloseMonth: "2026-05",
				ToCloseMonth:   "2026-06",
			})
			if err != nil {
				t.Fatalf("NetWorthBridge(saved-close): %v", err)
			}
			nwbAssertIdentity(t, res)

			if res.FromCloseMonth != "2026-05" || res.ToCloseMonth != "2026-06" {
				t.Fatalf("close months = (%q, %q), want (2026-05, 2026-06)", res.FromCloseMonth, res.ToCloseMonth)
			}
			if res.FromDate != "2026-05-31" || res.ToDate != "2026-06-30" {
				t.Fatalf("dates = (%q, %q), want (2026-05-31, 2026-06-30)", res.FromDate, res.ToDate)
			}
			if !res.Complete || res.KnownOpeningNetWorth.Cents() != 28150000 || res.KnownClosingNetWorth.Cents() != 28685000 ||
				res.NetCashSavings.Cents() != 230000 || res.MarketReturn.Cents() != 120995 ||
				res.DebtPrincipalPaydown.Cents() != 60000 || res.AssetValuationDelta.Cents() != 265000 ||
				res.TaxesAndFees.Cents() != 140995 || res.UnexplainedResidual.Cents() != 0 {
				t.Fatalf("saved-close bridge mismatch: %+v", res)
			}

			// Missing saved close month returns ErrNotFound.
			if _, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
				FromCloseMonth: "2026-04",
				ToCloseMonth:   "2026-06",
			}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("missing saved close err = %v, want ErrNotFound", err)
			}

			// Future schemaVersion fails closed with ErrUnsupportedSchemaVersion.
			seedPersistedMonthlyClose(t, h, "2026-07", junBS, 2)
			if _, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
				FromCloseMonth: "2026-06",
				ToCloseMonth:   "2026-07",
			}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("future schemaVersion err = %v, want ErrUnsupportedSchemaVersion", err)
			}
		})
	}
}

func TestNetWorthBridgePureScheduledBudgetFallback(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	// Zero bank postings, zero native postings: pure scheduled Budget entries.
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(1000000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveEntry(ctx, Entry{
		ID: "paycheck", Name: "Paycheck", Kind: "income",
		Amount: USDFromCents(500000), Frequency: "monthly", StartDate: "2026-05-15",
	}, ""); err != nil {
		t.Fatalf("SaveEntry(paycheck): %v", err)
	}
	if _, err := h.SaveEntry(ctx, Entry{
		ID: "rent", Name: "Rent", Kind: "expense", Category: "housing",
		Amount: USDFromCents(200000), Frequency: "monthly", StartDate: "2026-05-01",
	}, ""); err != nil {
		t.Fatalf("SaveEntry(rent): %v", err)
	}
	if _, err := h.SaveEntry(ctx, Entry{
		ID: "est-tax", Name: "Q2 Estimated Tax", Kind: "expense", Category: "estimated-tax",
		Amount: USDFromCents(50000), Frequency: "once", StartDate: "2026-06-15",
	}, ""); err != nil {
		t.Fatalf("SaveEntry(est-tax): %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(1300000), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-05): %v", err)
	}
	// Exact scheduled June closing: $13,000 + $5,000 - $2,000 - $500 = $15,500.00.
	junRev, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(1550000), "")
	if err != nil {
		t.Fatalf("ReconcileMonth(2026-06): %v", err)
	}

	res, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromDate: "2026-05-31",
		ToDate:   "2026-06-30",
	})
	if err != nil {
		t.Fatalf("NetWorthBridge(pure Budget): %v", err)
	}
	nwbAssertIdentity(t, res)

	if res.NetCashSavings.Cents() != 300000 { // $5,000 - $2,000
		t.Fatalf("NetCashSavings = %s, want $3,000.00", res.NetCashSavings)
	}
	if res.TaxesAndFees.Cents() != 50000 || res.TaxesAndFeesBreakdown.CashTaxes.Cents() != 50000 {
		t.Fatalf("TaxesAndFees = %s, want $500.00", res.TaxesAndFees)
	}
	if res.UnexplainedResidual.Cents() != 0 {
		t.Fatalf("UnexplainedResidual = %s, want $0.00", res.UnexplainedResidual)
	}

	// Update June Budget close with +$25.00 reconciliation variance -> budget_reconciliation_variance.
	if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(1552500), junRev.Reconciliation.Revision); err != nil {
		t.Fatalf("ReconcileMonth(2026-06 variance): %v", err)
	}
	resVar, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromDate: "2026-05-31",
		ToDate:   "2026-06-30",
	})
	if err != nil {
		t.Fatalf("NetWorthBridge(pure Budget variance): %v", err)
	}
	nwbAssertIdentity(t, resVar)
	if resVar.UnexplainedResidual.Cents() != 2500 ||
		len(resVar.ResidualBreakdown) != 1 ||
		resVar.ResidualBreakdown[0].Sleeve != NetWorthBridgeResidualSleeveCash ||
		resVar.ResidualBreakdown[0].Reason != NetWorthBridgeReasonBudgetReconciliationVariance {
		t.Fatalf("variance ResidualBreakdown = %+v, want [{cash 25.00 budget_reconciliation_variance}]", resVar.ResidualBreakdown)
	}
}

func TestNetWorthBridgeRequestValidationAndStrictJSON(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	invalidPayloads := []struct {
		name        string
		raw         string
		wantPointer string
	}{
		{
			name: "empty_object",
			raw:  `{}`,
		},
		{
			name: "mixed_date_and_close_modes",
			raw:  `{"fromDate":"2026-05-31","toDate":"2026-06-30","fromCloseMonth":"2026-05","toCloseMonth":"2026-06"}`,
		},
		{
			name:        "missing_toDate",
			raw:         `{"fromDate":"2026-05-31"}`,
			wantPointer: "/toDate",
		},
		{
			name:        "fromDate_equals_toDate",
			raw:         `{"fromDate":"2026-06-30","toDate":"2026-06-30"}`,
			wantPointer: "/toDate",
		},
		{
			name:        "fromDate_after_toDate",
			raw:         `{"fromDate":"2026-07-01","toDate":"2026-06-30"}`,
			wantPointer: "/toDate",
		},
		{
			name:        "fromCloseMonth_equals_toCloseMonth",
			raw:         `{"fromCloseMonth":"2026-06","toCloseMonth":"2026-06"}`,
			wantPointer: "/toCloseMonth",
		},
		{
			name:        "fromCloseMonth_after_toCloseMonth",
			raw:         `{"fromCloseMonth":"2026-07","toCloseMonth":"2026-06"}`,
			wantPointer: "/toCloseMonth",
		},
		{
			name:        "real_estate_override_in_saved_close_mode",
			raw:         `{"fromCloseMonth":"2026-05","toCloseMonth":"2026-06","toRealEstateMarketValues":{"home-1":{"currency":"USD","amount":"400000.00"}}}`,
			wantPointer: "/toRealEstateMarketValues",
		},
		{
			name:        "empty_real_estate_override_in_saved_close_mode",
			raw:         `{"fromCloseMonth":"2026-05","toCloseMonth":"2026-06","fromRealEstateMarketValues":{}}`,
			wantPointer: "/fromRealEstateMarketValues",
		},
		{
			name: "unknown_field",
			raw:  `{"fromDate":"2026-05-31","toDate":"2026-06-30","bogus":true}`,
		},
		{
			name:        "null_fromDate",
			raw:         `{"fromDate":null,"toDate":"2026-06-30"}`,
			wantPointer: "/fromDate",
		},
		{
			name:        "invalid_extra_tax_category",
			raw:         `{"fromDate":"2026-05-31","toDate":"2026-06-30","extraTaxAndFeeCategories":["bad category!"]}`,
			wantPointer: "/extraTaxAndFeeCategories/0",
		},
		{
			name:        "negative_real_estate_value",
			raw:         `{"fromDate":"2026-05-31","toDate":"2026-06-30","toRealEstateMarketValues":{"home-1":{"currency":"USD","amount":"-1.00"}}}`,
			wantPointer: "/toRealEstateMarketValues/home-1",
		},
	}

	for _, tc := range invalidPayloads {
		t.Run(tc.name, func(t *testing.T) {
			var req NetWorthBridgeRequest
			err := json.Unmarshal([]byte(tc.raw), &req)
			if err == nil {
				t.Fatalf("expected error for %s, got nil (req=%+v)", tc.name, req)
			}
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
			if tc.wantPointer != "" {
				ptr, ok := contractjson.Pointer(err)
				if !ok || ptr != tc.wantPointer {
					t.Fatalf("pointer = (%q, %t), want %q (err=%v)", ptr, ok, tc.wantPointer, err)
				}
			}
		})
	}

	// Unknown property ID in date mode returns ErrInvalidInput with remapped RFC 6901 pointer.
	_, err = h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromDate:                   "2026-05-31",
		ToDate:                     "2026-06-30",
		FromRealEstateMarketValues: map[string]USD{"ghost-prop": USDFromCents(100000)},
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown property err = %v, want ErrInvalidInput", err)
	}
	if ptr, _ := contractjson.Pointer(err); ptr != "/fromRealEstateMarketValues/ghost-prop" {
		t.Fatalf("unknown property pointer = %q, want /fromRealEstateMarketValues/ghost-prop", ptr)
	}

	_, err = h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromDate:                 "2026-05-31",
		ToDate:                   "2026-06-30",
		ToRealEstateMarketValues: map[string]USD{"ghost-prop": USDFromCents(100000)},
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown closing property err = %v, want ErrInvalidInput", err)
	}
	if ptr, _ := contractjson.Pointer(err); ptr != "/toRealEstateMarketValues/ghost-prop" {
		t.Fatalf("unknown closing property pointer = %q, want /toRealEstateMarketValues/ghost-prop", ptr)
	}

	// Strict result UnmarshalJSON rejects broken waterfall identity.
	badRes := NetWorthBridgeResult{
		FromDate:             "2026-05-31",
		ToDate:               "2026-06-30",
		Currency:             "USD",
		Complete:             true,
		ReconciledToCent:     true,
		OpeningNetWorth:      KnownBalance(USDFromCents(10000)),
		ClosingNetWorth:      KnownBalance(USDFromCents(15000)),
		NetWorthChange:       KnownBalance(USDFromCents(5000)),
		KnownOpeningNetWorth: USDFromCents(10000),
		KnownClosingNetWorth: USDFromCents(15000),
		KnownNetWorthChange:  USDFromCents(5000),
		NetCashSavings:       USDFromCents(4999), // off by 1 cent!
		ResidualBreakdown:    []NetWorthBridgeResidualItem{},
		MissingInputs:        []string{},
	}
	rawBad, _ := json.Marshal(badRes)
	var decoded NetWorthBridgeResult
	if err := json.Unmarshal(rawBad, &decoded); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("tampered NetWorthBridgeResult err = %v, want ErrInvalidInput", err)
	}
}

func TestNetWorthBridgeHalfOpenTiling(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	// Verify consecutive half-open windows (2026-04-30, 2026-05-31] and (2026-05-31, 2026-06-30]
	// tile with zero overlap and zero gap when events occur directly on boundary 2026-05-31.
	if _, err := h.SetOpeningCash(ctx, "2026-04-30", USDFromCents(1000000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
		ID: "may-boundary-pay", Destination: "checking-1", Date: "2026-05-31",
		Amount: USDFromCents(250000), Payee: "Employer",
	}); err != nil {
		t.Fatalf("SaveManualPosting(May 31): %v", err)
	}
	if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
		ID: "jun-boundary-exp", Destination: "checking-1", Date: "2026-06-30",
		Amount: USDFromCents(-40000), Payee: "Tax", Category: "taxes",
	}); err != nil {
		t.Fatalf("SaveManualPosting(June 30): %v", err)
	}

	b1, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{FromDate: "2026-04-30", ToDate: "2026-05-31"})
	if err != nil {
		t.Fatalf("NetWorthBridge(May): %v", err)
	}
	nwbAssertIdentity(t, b1)
	b2, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{FromDate: "2026-05-31", ToDate: "2026-06-30"})
	if err != nil {
		t.Fatalf("NetWorthBridge(June): %v", err)
	}
	nwbAssertIdentity(t, b2)
	bFull, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{FromDate: "2026-04-30", ToDate: "2026-06-30"})
	if err != nil {
		t.Fatalf("NetWorthBridge(Full): %v", err)
	}
	nwbAssertIdentity(t, bFull)

	// Exact tiling invariants: May 31 belongs strictly to b1; June 30 belongs strictly to b2.
	if b1.NetCashSavings.Cents() != 250000 || b2.NetCashSavings.Cents() != 0 {
		t.Fatalf("tiling NetCashSavings = (%s, %s), want ($2,500.00, $0.00)", b1.NetCashSavings, b2.NetCashSavings)
	}
	if b1.TaxesAndFees.Cents() != 0 || b2.TaxesAndFees.Cents() != 40000 {
		t.Fatalf("tiling TaxesAndFees = (%s, %s), want ($0.00, $400.00)", b1.TaxesAndFees, b2.TaxesAndFees)
	}
	if b1.NetCashSavings.Cents()+b2.NetCashSavings.Cents() != bFull.NetCashSavings.Cents() ||
		b1.TaxesAndFees.Cents()+b2.TaxesAndFees.Cents() != bFull.TaxesAndFees.Cents() ||
		b1.KnownClosingNetWorth.Cents() != b2.KnownOpeningNetWorth.Cents() ||
		b1.UnexplainedResidual.Cents() != 0 || b2.UnexplainedResidual.Cents() != 0 || bFull.UnexplainedResidual.Cents() != 0 {
		t.Fatalf("half-open tiling mismatch: b1=%+v b2=%+v full=%+v", b1, b2, bFull)
	}
}

func TestNetWorthBridgeNativeCurrencyTransferFXIsolation(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	// Native USD account transfers $1,100.00 into native EUR account receiving EUR 1,000.00 on 2026-06-15.
	// Closing EUR/USD rate on 2026-06-30 is 1.15 -> EUR 1,000.00 = $1,150.00.
	// Total cash delta = -$1,100.00 + $1,150.00 = +$50.00, all isolated under sleeve "fx" (zero cash residual).
	received := CurrencyAmount{Currency: "EUR", Amount: "1000.00"}
	if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{
		Accounts: []CurrencyAccount{
			{
				ID:      "usd-native",
				Date:    "2026-05-01",
				Opening: CurrencyAmount{Currency: "USD", Amount: "2000.00"},
			},
			{
				ID:      "eur-native",
				Date:    "2026-05-01",
				Opening: CurrencyAmount{Currency: "EUR", Amount: "0.00"},
			},
		},
		Postings: []CurrencyPosting{
			{
				ID:       "usd-to-eur",
				Date:     "2026-06-15",
				Account:  "usd-native",
				To:       "eur-native",
				Kind:     "transfer",
				Amount:   CurrencyAmount{Currency: "USD", Amount: "1100.00"},
				Received: &received,
			},
		},
	}); err != nil {
		t.Fatalf("SaveCurrencyBudgetRecords: %v", err)
	}
	if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
		Rates: []StatementQuote{
			{BaseCurrency: "EUR", QuoteCurrency: "USD", Rate: "1.1000", Date: "2026-05-31", Source: "ecb"},
			{BaseCurrency: "EUR", QuoteCurrency: "USD", Rate: "1.1500", Date: "2026-06-30", Source: "ecb"},
		},
	}); err != nil {
		t.Fatalf("SaveExchangeRates: %v", err)
	}

	res, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromDate: "2026-05-31",
		ToDate:   "2026-06-30",
	})
	if err != nil {
		t.Fatalf("NetWorthBridge(native transfer FX): %v", err)
	}
	nwbAssertIdentity(t, res)

	if res.KnownOpeningNetWorth.Cents() != 200000 || res.KnownClosingNetWorth.Cents() != 205000 {
		t.Fatalf("net worth = (%s -> %s), want ($2,000.00 -> $2,050.00)", res.KnownOpeningNetWorth, res.KnownClosingNetWorth)
	}
	if res.NetCashSavings.Cents() != 0 {
		t.Fatalf("NetCashSavings = %s, want $0.00", res.NetCashSavings)
	}
	if res.UnexplainedResidual.Cents() != 5000 {
		t.Fatalf("UnexplainedResidual = %s, want $50.00", res.UnexplainedResidual)
	}
	if len(res.ResidualBreakdown) != 1 ||
		res.ResidualBreakdown[0].Sleeve != NetWorthBridgeResidualSleeveFX ||
		res.ResidualBreakdown[0].Amount.Cents() != 5000 ||
		res.ResidualBreakdown[0].Reason != NetWorthBridgeReasonCashFXRevaluation {
		t.Fatalf("ResidualBreakdown = %+v, want [{fx 50.00 cash_fx_revaluation}]", res.ResidualBreakdown)
	}
}

func TestNetWorthBridgeSavedCloseEndToEndWithCloseMonth(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	// Seed a clean two-month household with a mortgage, non-tax escrow insurance disbursement,
	// and real CloseMonth() commits for 2026-05 and 2026-06.
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(1000000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(1000000), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-05): %v", err)
	}
	if _, err := h.SaveLenderLoan(ctx, LenderLoan{
		ID:            "mortgage-1",
		Date:          "2026-05-01",
		Principal:     USDFromCents(10000000),
		OpeningEscrow: mcUSDPtr(150000),
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	// Close 2026-05 using the real CloseMonth engine.
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{
		Month: "2026-05",
		AsOf:  "2026-06-01",
	}); err != nil {
		t.Fatalf("CloseMonth(2026-05): %v", err)
	}

	// June activity: +$4,000 paycheck, -$1,200 mortgage payment ($400 principal, $600 interest, $200 escrow),
	// -$300 non-tax escrow disbursement (homeowners-insurance), -$200 escrow property tax disbursement.
	if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
		ID:          "jun-pay",
		Destination: "checking-1",
		Date:        "2026-06-01",
		Amount:      USDFromCents(400000),
		Payee:       "Employer",
	}); err != nil {
		t.Fatalf("SaveManualPosting(pay): %v", err)
	}
	mortPost, err := h.SaveManualPosting(ctx, ManualPostingRequest{
		ID:          "jun-mort",
		Destination: "checking-1",
		Date:        "2026-06-05",
		Amount:      USDFromCents(-120000),
		Payee:       "Servicer",
	})
	if err != nil {
		t.Fatalf("SaveManualPosting(mort): %v", err)
	}
	if _, err := h.RecordLoanPayment(ctx, RecordLoanPaymentRequest{
		Destination: "checking-1",
		FITID:       mortPost.FITID,
		Revision:    mortPost.Revision,
		LoanID:      "mortgage-1",
		Principal:   USDFromCents(40000),
		Interest:    USDFromCents(60000),
		Escrow:      mcUSDPtr(20000),
	}); err != nil {
		t.Fatalf("RecordLoanPayment: %v", err)
	}
	if _, err := h.RecordEscrowDisbursement(ctx, EscrowDisbursement{
		LoanID:   "mortgage-1",
		ID:       "escrow-ins-jun",
		Date:     "2026-06-15",
		Category: "homeowners-insurance",
		Amount:   USDFromCents(30000),
	}); err != nil {
		t.Fatalf("RecordEscrowDisbursement(insurance): %v", err)
	}
	if _, err := h.RecordEscrowDisbursement(ctx, EscrowDisbursement{
		LoanID:   "mortgage-1",
		ID:       "escrow-tax-jun",
		Date:     "2026-06-20",
		Category: "property-tax",
		Amount:   USDFromCents(20000),
	}); err != nil {
		t.Fatalf("RecordEscrowDisbursement(tax): %v", err)
	}
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking-1",
		Date:        "2026-06-30",
		Opening:     &DatedCash{Date: "2026-05-01", Amount: USDFromCents(1000000)},
		BankClose:   mcUSDPtr(1280000),
	}); err != nil {
		t.Fatalf("FinishBankReconciliation: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(1280000), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-06): %v", err)
	}
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{
		Month: "2026-06",
		AsOf:  "2026-07-01",
	}); err != nil {
		t.Fatalf("CloseMonth(2026-06): %v", err)
	}

	res, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromCloseMonth: "2026-05",
		ToCloseMonth:   "2026-06",
	})
	if err != nil {
		t.Fatalf("NetWorthBridge(CloseMonth E2E): %v", err)
	}
	nwbAssertIdentity(t, res)

	// Opening NW: $10,000 + $1,500 escrow - $100,000 debt = -$88,500.00
	// Closing NW: $12,800 + $1,200 escrow - $99,600 debt = -$85,600.00 (delta = +$2,900.00)
	// NetCashSavings: +$4,000 - $1,000 (P&I) - $300 (non-tax escrow insurance) = +$2,700.00
	// DebtPrincipalPaydown: +$400.00
	// TaxesAndFees: $200.00 (escrow property tax only; insurance stays in netCashSavings!)
	// Check: -$88,500 + $2,700 + $400 - $200 = -$85,600.00, residual = $0.00!
	if !res.Complete || res.KnownOpeningNetWorth.Cents() != -8850000 || res.KnownClosingNetWorth.Cents() != -8560000 {
		t.Fatalf("net worth = (%s -> %s, complete=%t), want (-$88,500.00 -> -$85,600.00, true)",
			res.KnownOpeningNetWorth, res.KnownClosingNetWorth, res.Complete)
	}
	if res.NetCashSavings.Cents() != 270000 {
		t.Fatalf("NetCashSavings = %s, want $2,700.00", res.NetCashSavings)
	}
	if res.DebtPrincipalPaydown.Cents() != 40000 {
		t.Fatalf("DebtPrincipalPaydown = %s, want $400.00", res.DebtPrincipalPaydown)
	}
	if res.TaxesAndFees.Cents() != 20000 || res.TaxesAndFeesBreakdown.EscrowTaxes.Cents() != 20000 {
		t.Fatalf("TaxesAndFees = %s (%+v), want $200.00 escrowTaxes", res.TaxesAndFees, res.TaxesAndFeesBreakdown)
	}
	if res.UnexplainedResidual.Cents() != 0 {
		t.Fatalf("UnexplainedResidual = %s, want $0.00 (breakdown=%+v)", res.UnexplainedResidual, res.ResidualBreakdown)
	}
}

func TestNetWorthBridgeCrossAccountLinkCase3AndPayroll(t *testing.T) {
	ctx := t.Context()

	seedCase3 := func(t *testing.T, withPayroll, withStaleFeeAlloc bool) *Household {
		t.Helper()
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })

		// Checking opening: $20,000.00 on 2026-05-01, reconciled 2026-05 close = $20,000.00.
		if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(2000000), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		if _, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(2000000), ""); err != nil {
			t.Fatalf("ReconcileMonth(2026-05): %v", err)
		}

		// Brokerage vanguard-taxable opening: $30,000.00 on 2026-05-31.
		brokMay, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "vanguard-taxable",
				Name:        "Vanguard Taxable",
				Owners:      []string{"household"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-05-31",
				Balance:     KnownBalance(USDFromCents(3000000)),
			},
		})
		if err != nil {
			t.Fatalf("SaveInvestmentAccount(May): %v", err)
		}

		// Outbound wire 2026-06-12: -$5,025.00 checking ($5,000.00 principal + $25.00 fee),
		// brokerage InvestmentFlow 2026-06-13 +$5,000.00.
		if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
			ID:        "flow-wire-out",
			Date:      "2026-06-13",
			ToAccount: "vanguard-taxable",
			Amount:    USDFromCents(500000),
		}); err != nil {
			t.Fatalf("SaveInvestmentFlow(out): %v", err)
		}
		// Inbound wire 2026-06-20/22: brokerage InvestmentFlow -$2,000.00,
		// checking credit +$1,980.00 ($2,000.00 principal - $20.00 fee).
		if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
			ID:          "flow-wire-in",
			Date:        "2026-06-20",
			FromAccount: "vanguard-taxable",
			Amount:      USDFromCents(200000),
		}); err != nil {
			t.Fatalf("SaveInvestmentFlow(in): %v", err)
		}
		// Brokerage closing (0% market return): $30,000 + $5,000 - $2,000 = $33,000.00.
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Revision: brokMay.Revision,
			Account: InvestmentAccount{
				ID:          "vanguard-taxable",
				Name:        "Vanguard Taxable",
				Owners:      []string{"household"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-30",
				Balance:     KnownBalance(USDFromCents(3300000)),
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount(June): %v", err)
		}

		outPosting := budget.BankPosting{
			Bank:        "chk-bank",
			Account:     "chk-acct",
			Destination: "checking",
			FITID:       "wire-out-1",
			Key:         "checking/wire-out-1",
			Date:        "2026-06-12",
			Name:        "Vanguard Wire",
			Cents:       -502500,
			CrossAccountLink: &budget.CrossAccountLink{
				Kind:             budget.CrossAccountLinkInvestmentContribution,
				LinkID:           "xlink-wire-out",
				TargetRef:        "account:vanguard-taxable",
				InvestmentFlowID: "flow-wire-out",
				PrincipalCents:   500000,
				FeeCents:         2500,
			},
		}
		if withStaleFeeAlloc {
			// Legacy fee allocation on the posting must not double-count transfer-fee.
			outPosting.Allocations = []budget.PostingAllocation{{Category: "fees", Cents: 502500}}
		}
		inPosting := budget.BankPosting{
			Bank:        "chk-bank",
			Account:     "chk-acct",
			Destination: "checking",
			FITID:       "wire-in-1",
			Key:         "checking/wire-in-1",
			Date:        "2026-06-22",
			Name:        "Vanguard Wire",
			Cents:       198000,
			CrossAccountLink: &budget.CrossAccountLink{
				Kind:             budget.CrossAccountLinkInvestmentWithdrawal,
				LinkID:           "xlink-wire-in",
				TargetRef:        "account:vanguard-taxable",
				InvestmentFlowID: "flow-wire-in",
				PrincipalCents:   200000,
				FeeCents:         2000,
			},
		}

		if err := h.db.Update(ctx, func(tx household.Writer) error {
			if err := budget.SaveBankPosting(ctx, tx, outPosting); err != nil {
				return err
			}
			if err := budget.SaveBankPosting(ctx, tx, inPosting); err != nil {
				return err
			}
			if withPayroll {
				return budget.SaveBankPosting(ctx, tx, budget.BankPosting{
					Bank:        "chk-bank",
					Account:     "chk-acct",
					Destination: "checking",
					FITID:       "payroll-jun-1",
					Key:         "checking/payroll-jun-1",
					Date:        "2026-06-15",
					Name:        "Employer Payroll",
					Cents:       350000,
					CrossAccountLink: &budget.CrossAccountLink{
						Kind:           budget.CrossAccountLinkPayrollNetDeposit,
						LinkID:         "xlink-payroll-1",
						TargetRef:      "entity:primary",
						SourceRecordID: "src-pay-jun-1",
						PrincipalCents: 350000,
					},
				})
			}
			return nil
		}); err != nil {
			t.Fatalf("seed bank postings: %v", err)
		}

		checkingClose := int64(1695500)
		if withPayroll {
			checkingClose += 350000
		}
		if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(checkingClose), ""); err != nil {
			t.Fatalf("ReconcileMonth(2026-06): %v", err)
		}
		return h
	}

	t.Run("case3-wire-fees-exact-conservation", func(t *testing.T) {
		h := seedCase3(t, false, false)

		res, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
			FromDate: "2026-05-31",
			ToDate:   "2026-06-30",
		})
		if err != nil {
			t.Fatalf("NetWorthBridge: %v", err)
		}
		nwbAssertIdentity(t, res)

		if !res.Complete {
			t.Fatalf("expected Complete=true, missing=%v", res.MissingInputs)
		}
		if res.KnownOpeningNetWorth.Cents() != 5000000 || res.KnownClosingNetWorth.Cents() != 4995500 || res.KnownNetWorthChange.Cents() != -4500 {
			t.Fatalf("net worth = (%s -> %s, delta=%s), want ($50,000.00 -> $49,955.00, -$45.00)",
				res.KnownOpeningNetWorth, res.KnownClosingNetWorth, res.KnownNetWorthChange)
		}
		if res.Sleeves.Cash.Delta.Cents() != -304500 || res.Sleeves.Investments.Delta.Cents() != 300000 {
			t.Fatalf("sleeve deltas = (cash=%s, inv=%s), want (-$3,045.00, $3,000.00)",
				res.Sleeves.Cash.Delta, res.Sleeves.Investments.Delta)
		}
		if res.NetCashSavings.Cents() != 0 {
			t.Fatalf("NetCashSavings = %s, want $0.00", res.NetCashSavings)
		}
		if res.MarketReturn.Cents() != 0 {
			t.Fatalf("MarketReturn = %s, want $0.00", res.MarketReturn)
		}
		if res.TaxesAndFees.Cents() != 4500 || res.TaxesAndFeesBreakdown.CashFees.Cents() != 4500 {
			t.Fatalf("TaxesAndFees = %s (%+v), want $45.00 cashFees", res.TaxesAndFees, res.TaxesAndFeesBreakdown)
		}
		if res.UnexplainedResidual.Cents() != 0 || len(res.ResidualBreakdown) != 0 {
			t.Fatalf("UnexplainedResidual = %s (breakdown=%+v), want $0.00 with zero cash/inv residuals",
				res.UnexplainedResidual, res.ResidualBreakdown)
		}

		// Verify BudgetMonth, CashCalendar, and ExportBankJournal agree to the exact cent.
		bm, err := h.MonthlyBudget(ctx, "2026-06")
		if err != nil {
			t.Fatalf("BudgetMonth: %v", err)
		}
		if bm.Income.Cents() != 0 || bm.Expenses.Cents() != 4500 || bm.Transfers.Cents() != -300000 || bm.NetChange.Cents() != -304500 {
			t.Fatalf("BudgetMonth = %+v, want Income=$0.00 Expenses=$45.00 Transfers=-$3,000.00 Net=-$3,045.00", bm)
		}
		cal, err := h.CashCalendar(ctx, CashCalendarPeriod{Month: "2026-06"})
		if err != nil {
			t.Fatalf("CashCalendar: %v", err)
		}
		lastDay := cal.Days[len(cal.Days)-1]
		if closing, ok := lastDay.Closing.Value(); !ok || closing.Cents() != 1695500 {
			t.Fatalf("CashCalendar 2026-06-30 closing = %+v, want $16,955.00", lastDay.Closing)
		}
		bankClose := USDFromCents(1695500)
		j, err := h.ExportBankJournal(ctx, BankJournalRequest{
			Destination: "checking",
			Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(2000000)},
			Through:     "2026-06-30",
			BankClose:   &bankClose,
		})
		if err != nil {
			t.Fatalf("ExportBankJournal: %v", err)
		}
		for _, want := range []string{
			"Assets:Bank:checking  -5025.00 USD\n  Equity:Clearing:Transfers  5000.00 USD\n  Expenses:Fees  25.00 USD\n",
			"Assets:Bank:checking  1980.00 USD\n  Equity:Clearing:Transfers  -2000.00 USD\n  Expenses:Fees  20.00 USD\n",
		} {
			if !strings.Contains(j.Journal, want) {
				t.Fatalf("ExportBankJournal missing %q in:\n%s", want, j.Journal)
			}
		}
	})

	t.Run("case3-plus-payroll-net-deposit", func(t *testing.T) {
		h := seedCase3(t, true, false)

		res, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
			FromDate: "2026-05-31",
			ToDate:   "2026-06-30",
		})
		if err != nil {
			t.Fatalf("NetWorthBridge: %v", err)
		}
		nwbAssertIdentity(t, res)

		if res.NetCashSavings.Cents() != 350000 {
			t.Fatalf("NetCashSavings = %s, want $3,500.00", res.NetCashSavings)
		}
		if res.TaxesAndFees.Cents() != 4500 {
			t.Fatalf("TaxesAndFees = %s, want $45.00", res.TaxesAndFees)
		}
		if res.UnexplainedResidual.Cents() != 0 || len(res.ResidualBreakdown) != 0 {
			t.Fatalf("UnexplainedResidual = %s (breakdown=%+v), want $0.00", res.UnexplainedResidual, res.ResidualBreakdown)
		}

		bm, err := h.MonthlyBudget(ctx, "2026-06")
		if err != nil {
			t.Fatalf("BudgetMonth: %v", err)
		}
		if bm.Income.Cents() != 350000 || bm.Expenses.Cents() != 4500 || bm.Transfers.Cents() != -300000 || bm.NetChange.Cents() != 45500 {
			t.Fatalf("BudgetMonth = %+v, want Income=$3,500.00 Expenses=$45.00 Transfers=-$3,000.00 Net=$455.00", bm)
		}
	})

	t.Run("stale-fee-allocation-not-double-counted", func(t *testing.T) {
		h := seedCase3(t, false, true)

		res, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
			FromDate: "2026-05-31",
			ToDate:   "2026-06-30",
		})
		if err != nil {
			t.Fatalf("NetWorthBridge: %v", err)
		}
		nwbAssertIdentity(t, res)

		if res.NetCashSavings.Cents() != 0 || res.TaxesAndFees.Cents() != 4500 || res.UnexplainedResidual.Cents() != 0 {
			t.Fatalf("got savings=%s taxesAndFees=%s residual=%s, want $0.00 / $45.00 / $0.00",
				res.NetCashSavings, res.TaxesAndFees, res.UnexplainedResidual)
		}
	})
}
