package planning

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
)

func evalBalanceSheet(t *testing.T, h *Household, asOf string, marketValues map[string]USD) (MonthlyCloseBalanceSheet, error) {
	t.Helper()
	return transaction(context.Background(), h.db.View, func(tx household.Reader) (MonthlyCloseBalanceSheet, error) {
		return householdBalanceSheetAsOfTx(context.Background(), tx, asOf, marketValues)
	})
}

func openBalanceSheetStores(t *testing.T) []struct {
	name string
	open func(t *testing.T) *Household
} {
	t.Helper()
	return []struct {
		name string
		open func(t *testing.T) *Household
	}{
		{
			name: "memory",
			open: func(t *testing.T) *Household {
				t.Helper()
				h, err := WithStore(memory.New())
				if err != nil {
					t.Fatalf("WithStore(memory): %v", err)
				}
				t.Cleanup(func() { _ = h.Close() })
				return h
			},
		},
		{
			name: "sqlite",
			open: func(t *testing.T) *Household {
				t.Helper()
				requireSQLite(t)
				h, err := Open(context.Background(), filepath.Join(t.TempDir(), "household.db"))
				if err != nil {
					t.Fatalf("Open(sqlite): %v", err)
				}
				t.Cleanup(func() { _ = h.Close() })
				return h
			},
		},
	}
}

func testCardOFX(acctID, dtStart, dtEnd, ledgerBal, dtAsOf string, txns ...string) string {
	var b strings.Builder
	b.WriteString("OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n")
	b.WriteString("<OFX>\n")
	b.WriteString("<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>" + dtAsOf + "120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>\n")
	b.WriteString("<CREDITCARDMSGSRSV1><CCSTMTTRNRS><TRNUID>test-cc<STATUS><CODE>0<SEVERITY>INFO</STATUS>\n")
	b.WriteString("<CCSTMTRS><CURDEF>USD<CCACCTFROM><ACCTID>" + acctID + "</CCACCTFROM>\n")
	b.WriteString("<BANKTRANLIST><DTSTART>" + dtStart + "000000<DTEND>" + dtEnd + "120000\n")
	for _, txn := range txns {
		b.WriteString(txn + "\n")
	}
	b.WriteString("</BANKTRANLIST><LEDGERBAL><BALAMT>" + ledgerBal + "<DTASOF>" + dtAsOf + "120000</LEDGERBAL></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>\n")
	return b.String()
}

func testOFXTrn(kind, dateCompact, amt, fitID, name string) string {
	return fmt.Sprintf("<STMTTRN><TRNTYPE>%s<DTPOSTED>%s120000<TRNAMT>%s<FITID>%s<NAME>%s</STMTTRN>", kind, dateCompact, amt, fitID, name)
}

func TestHouseholdBalanceSheetAllFiveSleevesAndReconcileAnchor(t *testing.T) {
	ctx := context.Background()

	for _, backend := range openBalanceSheetStores(t) {
		t.Run(backend.name, func(t *testing.T) {
			h := backend.open(t)

			// 1. Opening Budget cash on 2025-05-01 ($8,000.00) + May paycheck (+$2,000.00)
			//    + confirmed ReconcileMonth("2025-05", $10,050.00) + June postings
			if _, err := h.SetOpeningCash(ctx, "2025-05-01", USDFromCents(800000), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
				ID:          "may-pay",
				Destination: "checking-1",
				Date:        "2025-05-15",
				Amount:      USDFromCents(200000),
				Payee:       "Employer",
			}); err != nil {
				t.Fatalf("SaveManualPosting(May paycheck): %v", err)
			}
			// Confirmed May close with explicit $10,050.00 actual cash (+$50.00 reconciliation adjustment)
			if _, err := h.ReconcileMonth(ctx, "2025-05", USDFromCents(1005000), ""); err != nil {
				t.Fatalf("ReconcileMonth(2025-05): %v", err)
			}
			// June postings AFTER May close: +$6,000.00 paycheck, -$1,500.00 groceries
			if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
				ID:          "jun-pay",
				Destination: "checking-1",
				Date:        "2025-06-05",
				Amount:      USDFromCents(600000),
				Payee:       "Employer",
			}); err != nil {
				t.Fatalf("SaveManualPosting(June paycheck): %v", err)
			}
			if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
				ID:          "jun-groc",
				Destination: "checking-1",
				Date:        "2025-06-10",
				Amount:      USDFromCents(-150000),
				Payee:       "Market",
				Category:    "groceries",
			}); err != nil {
				t.Fatalf("SaveManualPosting(June groceries): %v", err)
			}
			// Voided posting must be ignored
			voided, err := h.SaveManualPosting(ctx, ManualPostingRequest{
				ID:          "jun-void",
				Destination: "checking-1",
				Date:        "2025-06-12",
				Amount:      USDFromCents(-99900),
				Payee:       "Voided",
				Category:    "misc",
			})
			if err != nil {
				t.Fatalf("SaveManualPosting(voided): %v", err)
			}
			if _, err := h.VoidManualPosting(ctx, VoidManualPostingRequest{
				ID:          "jun-void",
				Destination: "checking-1",
				Revision:    voided.Revision,
			}); err != nil {
				t.Fatalf("VoidManualPosting: %v", err)
			}

			// Credit card register: -$500.00 ledger balance on 2025-05-31, -$700.00 purchase on 2025-06-15 -> -$1,200.00
			if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
				BankID:      "cc-bank",
				AccountID:   "cc-acct",
				Destination: "card-1",
				Statement: testCardOFX("cc-acct", "20250501", "20250531", "-500.00", "20250531",
					testOFXTrn("DEBIT", "20250520", "-500.00", "card-may-1", "Groceries"),
				),
			}); err != nil {
				t.Fatalf("ImportBankStatement(card-1 May): %v", err)
			}
			if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
				BankID:      "cc-bank",
				AccountID:   "cc-acct",
				Destination: "card-1",
				Statement: testCardOFX("cc-acct", "20250601", "20250630", "-1200.00", "20250630",
					testOFXTrn("DEBIT", "20250615", "-700.00", "card-jun-1", "Groceries"),
				),
			}); err != nil {
				t.Fatalf("ImportBankStatement(card-1 June): %v", err)
			}

			// 2. Multi-currency native-budget account: EUR 1,000.00 translated at 1.1234 -> $1,123.40
			if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{
				Accounts: []CurrencyAccount{{
					ID:      "eur-checking",
					Date:    "2025-05-01",
					Opening: CurrencyAmount{Currency: "EUR", Amount: "1000.00"},
				}},
			}); err != nil {
				t.Fatalf("SaveCurrencyBudgetRecords: %v", err)
			}
			if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
				Rates: []StatementQuote{{
					BaseCurrency:  "EUR",
					QuoteCurrency: "USD",
					Rate:          "1.1234",
					Date:          "2025-05-31",
					Source:        "ecb",
				}},
			}); err != nil {
				t.Fatalf("SaveExchangeRates: %v", err)
			}

			// 3. Investment account: $50,000.00 on 2025-05-31, $52,700.00 on 2025-06-30
			inv1, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
				Account: InvestmentAccount{
					ID:          "brok-1",
					Name:        "Taxable Brokerage",
					Owners:      []string{"household"},
					Institution: "Vanguard",
					Kind:        "brokerage",
					AsOf:        "2025-05-31",
					Balance:     KnownBalance(USDFromCents(5000000)),
				},
			})
			if err != nil {
				t.Fatalf("SaveInvestmentAccount(May): %v", err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
				Account: InvestmentAccount{
					ID:          "brok-1",
					Name:        "Taxable Brokerage",
					Owners:      []string{"household"},
					Institution: "Vanguard",
					Kind:        "brokerage",
					AsOf:        "2025-06-30",
					Balance:     KnownBalance(USDFromCents(5270000)),
				},
				Revision: inv1.Revision,
			}); err != nil {
				t.Fatalf("SaveInvestmentAccount(June): %v", err)
			}
			// Archived investment account must be excluded
			archInv, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
				Account: InvestmentAccount{
					ID:          "old-ira",
					Name:        "Closed IRA",
					Owners:      []string{"household"},
					Institution: "Vanguard",
					Kind:        "traditional-ira",
					AsOf:        "2025-05-01",
					Balance:     KnownBalance(USDFromCents(123456)),
				},
			})
			if err != nil {
				t.Fatalf("SaveInvestmentAccount(old-ira): %v", err)
			}
			if _, err := h.ArchiveInvestmentAccount(ctx, "old-ira", archInv.Revision); err != nil {
				t.Fatalf("ArchiveInvestmentAccount: %v", err)
			}

			// 4. Lender loan ($200,000.00) + escrow ($2,000.00) on 2025-05-01
			if _, err := h.SaveLenderLoan(ctx, LenderLoan{
				ID:            "mortgage-1",
				Date:          "2025-05-01",
				Principal:     USDFromCents(20000000),
				OpeningEscrow: mcUSDPtr(200000),
			}); err != nil {
				t.Fatalf("SaveLenderLoan: %v", err)
			}

			// 5. Real estate property (PurchasePrice = $350,000.00 must NEVER be substituted)
			if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
				Property: RealEstateProperty{
					ID:                        "home-1",
					Name:                      "Primary Home",
					Kind:                      "primary_residence",
					Owner:                     "household",
					PurchaseDate:              "2020-01-15",
					PurchasePrice:             USDFromCents(35000000),
					PrimaryResidenceStartDate: "2020-01-15",
					PrimaryResidenceEndDate:   "2026-12-31",
				},
			}); err != nil {
				t.Fatalf("SaveRealEstateProperty: %v", err)
			}

			// 6. OtherAssets: car valued at $20,000.00 AND explicit known $0.00 note
			if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
				EffectiveAt: "2025-05-01",
				Payload: OtherAsset{
					ID:           "car-1",
					Kind:         OtherAssetVehicle,
					Name:         "Family Wagon",
					ValuationUSD: mcUSDPtr(2000000),
					ValuedAsOf:   "2025-05-31",
				},
			}); err != nil {
				t.Fatalf("SaveOtherAsset(car-1): %v", err)
			}
			if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
				EffectiveAt: "2025-05-01",
				Payload: OtherAsset{
					ID:           "zero-note",
					Kind:         OtherAssetNote,
					Name:         "Paid-Off Family Note",
					ValuationUSD: mcUSDPtr(0),
					ValuedAsOf:   "2025-05-31",
				},
			}); err != nil {
				t.Fatalf("SaveOtherAsset(zero-note): %v", err)
			}

			// Check 1: Mid-May (2025-05-20) — before May ReconcileMonth close (2025-05-31):
			// household-cash anchors at p.Balance ($8,000) + May paycheck ($2,000) = $10,000.00
			bsMidMay, err := evalBalanceSheet(t, h, "2025-05-20", map[string]USD{
				"home-1": USDFromCents(40000000),
			})
			if err != nil {
				t.Fatalf("evalBalanceSheet(2025-05-20): %v", err)
			}
			var foundCash bool
			for _, acct := range bsMidMay.Accounts {
				if acct.Source == "budget-opening" && acct.ID == "household-cash" {
					foundCash = true
					val, ok := acct.Value.Value()
					if !ok || val.Cents() != 1000000 || acct.Date != "2025-05-01" {
						t.Fatalf("mid-May household-cash = (%v, %t, date=%q), want $10,000.00 anchored 2025-05-01", val, ok, acct.Date)
					}
				}
			}
			if !foundCash {
				t.Fatal("missing household-cash account on 2025-05-20")
			}

			// Check 2: On 2025-06-15 — anchors at confirmed May ReconcileMonth ($10,050.00)
			// plus June paycheck (+$6,000.00) minus June groceries (-$1,500.00) = $14,550.00!
			// (Voided -$999.00 ignored!)
			// Cash sleeve = household-cash ($14,550.00) + card-1 (-$1,200.00) + eur-checking ($1,123.40) + escrow ($2,000.00) = $16,473.40 (1,647,340 cents)
			// Investments = brok-1 ($50,000.00, May valuation <= 2025-06-15; archived old-ira excluded)
			// Debt = mortgage-1 ($200,000.00 positive magnitude)
			// Real estate = home-1 ($400,000.00 market value, NOT $350,000 purchase price)
			// Other assets = car-1 ($20,000.00) + zero-note ($0.00 known zero!) = $20,000.00
			// KnownNetWorth = 16,473.40 + 50,000.00 - 200,000.00 + 400,000.00 + 20,000.00 = $286,473.40 (28,647,340 cents)
			bsJun15, err := evalBalanceSheet(t, h, "2025-06-15", map[string]USD{
				"home-1": USDFromCents(40000000),
			})
			if err != nil {
				t.Fatalf("evalBalanceSheet(2025-06-15): %v", err)
			}
			if !bsJun15.Complete {
				t.Fatalf("expected complete balance sheet, missingRefs=%v", bsJun15.MissingValuationRefs)
			}
			if bsJun15.Cash.KnownTotal.Cents() != 1647340 {
				t.Fatalf("Cash.KnownTotal = %s, want 16473.40 (accounts: %+v)", bsJun15.Cash.KnownTotal, bsJun15.Accounts)
			}
			if bsJun15.Investments.KnownTotal.Cents() != 5000000 || bsJun15.Investments.AccountCount != 1 {
				t.Fatalf("Investments = %+v, want $50,000.00 across 1 account", bsJun15.Investments)
			}
			if bsJun15.Debt.KnownTotal.Cents() != 20000000 {
				t.Fatalf("Debt.KnownTotal = %s, want 200000.00", bsJun15.Debt.KnownTotal)
			}
			if bsJun15.RealEstate.KnownTotal.Cents() != 40000000 {
				t.Fatalf("RealEstate.KnownTotal = %s, want 400000.00", bsJun15.RealEstate.KnownTotal)
			}
			if bsJun15.OtherAssets.KnownTotal.Cents() != 2000000 || bsJun15.OtherAssets.AccountCount != 2 || bsJun15.OtherAssets.MissingCount != 0 {
				t.Fatalf("OtherAssets = %+v, want $20,000.00 across 2 accounts (including known $0.00)", bsJun15.OtherAssets)
			}
			if bsJun15.KnownNetWorth.Cents() != 28647340 {
				t.Fatalf("KnownNetWorth = %s, want 286473.40", bsJun15.KnownNetWorth)
			}
			if bsJun15.KnownAssets.Cents()-bsJun15.KnownLiabilities.Cents() != bsJun15.KnownNetWorth.Cents() {
				t.Fatalf("KnownAssets (%s) - KnownLiabilities (%s) != KnownNetWorth (%s)",
					bsJun15.KnownAssets, bsJun15.KnownLiabilities, bsJun15.KnownNetWorth)
			}
			nw, nwKnown := bsJun15.NetWorth.Value()
			if !nwKnown || nw.Cents() != 28647340 {
				t.Fatalf("NetWorth = (%s, %t), want (286473.40, true)", nw, nwKnown)
			}

			// Verify known $0.00 OtherAsset is explicitly observable
			var sawZeroAsset bool
			for _, acct := range bsJun15.Accounts {
				if acct.Source == "other-asset" && acct.ID == "zero-note" {
					sawZeroAsset = true
					v, ok := acct.Value.Value()
					if !ok || v.Cents() != 0 || acct.MissingReason != "" {
						t.Fatalf("zero-note = (%s, %t, reason=%q), want known $0.00", v, ok, acct.MissingReason)
					}
				}
			}
			if !sawZeroAsset {
				t.Fatal("expected zero-note OtherAsset in accounts")
			}

			// Check 3: Omitting realEstateMarketValues NEVER substitutes PurchasePrice ($350,000.00)!
			bsMissingRE, err := evalBalanceSheet(t, h, "2025-06-15", nil)
			if err != nil {
				t.Fatalf("evalBalanceSheet(missing RE): %v", err)
			}
			if bsMissingRE.Complete {
				t.Fatal("expected incomplete balance sheet when home-1 market value omitted")
			}
			if _, ok := bsMissingRE.NetWorth.Value(); ok {
				t.Fatal("expected unknown NetWorth when home-1 market value omitted")
			}
			if bsMissingRE.RealEstate.KnownTotal.Cents() != 0 || bsMissingRE.RealEstate.Complete || bsMissingRE.RealEstate.MissingCount != 1 {
				t.Fatalf("RealEstate sleeve = %+v, want $0.00 known and 1 missing (no purchase-price substitution)", bsMissingRE.RealEstate)
			}
			if bsMissingRE.KnownNetWorth.Cents() != 28647340-40000000 {
				t.Fatalf("KnownNetWorth without RE = %s, want %s", bsMissingRE.KnownNetWorth, USDFromCents(28647340-40000000))
			}
			if !slices.Equal(bsMissingRE.MissingValuationRefs, []string{"property:home-1"}) {
				t.Fatalf("MissingValuationRefs = %v, want [property:home-1]", bsMissingRE.MissingValuationRefs)
			}
			var sawMissingRE bool
			for _, acct := range bsMissingRE.Accounts {
				if acct.Source == "real-estate" && acct.ID == "home-1" {
					sawMissingRE = true
					if _, ok := acct.Value.Value(); ok || acct.MissingReason != "missing-real-estate-valuation" {
						t.Fatalf("missing RE account = %+v, want unknown with missing-real-estate-valuation", acct)
					}
				}
			}
			if !sawMissingRE {
				t.Fatal("expected unvalued home-1 row in accounts")
			}

			// Check 4: On 2025-06-30, brok-1 picks up June valuation ($52,700.00)
			bsJun30, err := evalBalanceSheet(t, h, "2025-06-30", map[string]USD{
				"home-1": USDFromCents(40300000),
			})
			if err != nil {
				t.Fatalf("evalBalanceSheet(2025-06-30): %v", err)
			}
			if bsJun30.Investments.KnownTotal.Cents() != 5270000 {
				t.Fatalf("2025-06-30 Investments = %s, want 52700.00", bsJun30.Investments.KnownTotal)
			}
			if bsJun30.RealEstate.KnownTotal.Cents() != 40300000 {
				t.Fatalf("2025-06-30 RealEstate = %s, want 403000.00", bsJun30.RealEstate.KnownTotal)
			}
		})
	}
}

func TestHouseholdBalanceSheetCompletenessAndErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("empty household is incomplete with unknown netWorth", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()

		bs, err := evalBalanceSheet(t, h, "2025-06-30", nil)
		if err != nil {
			t.Fatalf("evalBalanceSheet: %v", err)
		}
		if bs.Complete {
			t.Fatal("expected empty household Complete == false")
		}
		if _, ok := bs.NetWorth.Value(); ok {
			t.Fatal("expected empty household NetWorth unknown")
		}
		if bs.KnownNetWorth.Cents() != 0 || len(bs.Accounts) != 0 || len(bs.MissingValuationRefs) != 0 {
			t.Fatalf("unexpected empty household sheet: %+v", bs)
		}
	})

	t.Run("missing FX rate, missing bank register balance, and unvalued OtherAsset mark netWorth unknown", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()

		// Bank register with postings only (no opening cash, no ledger balance, no close) -> missing-balance
		if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
			ID:          "pay-1",
			Destination: "checking-unanchored",
			Date:        "2025-06-05",
			Amount:      USDFromCents(50000),
			Payee:       "Employer",
		}); err != nil {
			t.Fatalf("SaveManualPosting: %v", err)
		}
		// Foreign native-budget account with NO FX rate -> missing-rate
		if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{
			Accounts: []CurrencyAccount{{
				ID:      "gbp-cash",
				Date:    "2025-06-01",
				Opening: CurrencyAmount{Currency: "GBP", Amount: "500.00"},
			}},
		}); err != nil {
			t.Fatalf("SaveCurrencyBudgetRecords: %v", err)
		}
		// Unvalued OtherAsset -> missing-valuation
		if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
			EffectiveAt: "2025-06-01",
			Payload: OtherAsset{
				ID:   "art-1",
				Kind: OtherAssetCollectible,
				Name: "Painting",
			},
		}); err != nil {
			t.Fatalf("SaveOtherAsset: %v", err)
		}
		// Investment account with foreign statement and no FX rate -> missing-rate
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "intl-brok",
				Name:        "Euro Brokerage",
				Owners:      []string{"household"},
				Institution: "IBKR",
				Kind:        "brokerage",
				AsOf:        "2025-06-30",
			},
			NativeStatement: &NativeStatementBalance{
				Currency: "EUR",
				Amount:   "2500.00",
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}

		bs, err := evalBalanceSheet(t, h, "2025-06-30", nil)
		if err != nil {
			t.Fatalf("evalBalanceSheet: %v", err)
		}
		if bs.Complete {
			t.Fatal("expected Complete == false")
		}
		if _, ok := bs.NetWorth.Value(); ok {
			t.Fatal("expected NetWorth unknown")
		}
		wantRefs := []string{
			"bank-register:checking-unanchored",
			"invest:intl-brok",
			"native-budget:gbp-cash",
			"other:art-1",
		}
		if !slices.Equal(bs.MissingValuationRefs, wantRefs) {
			t.Fatalf("MissingValuationRefs = %v, want %v", bs.MissingValuationRefs, wantRefs)
		}
		if bs.Cash.Complete || bs.Investments.Complete || bs.OtherAssets.Complete {
			t.Fatalf("expected incomplete cash/investments/otherAssets sleeves: cash=%+v inv=%+v other=%+v",
				bs.Cash, bs.Investments, bs.OtherAssets)
		}
	})

	t.Run("unknown, archived, or future realEstateMarketValues return ErrInvalidInput at /realEstateMarketValues/<id>", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()

		saved, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
			Property: RealEstateProperty{
				ID:                        "archived-home",
				Name:                      "Sold Home",
				Kind:                      "primary_residence",
				Owner:                     "household",
				PurchaseDate:              "2018-01-01",
				PurchasePrice:             USDFromCents(25000000),
				PrimaryResidenceStartDate: "2018-01-01",
				PrimaryResidenceEndDate:   "2025-05-01",
			},
		})
		if err != nil {
			t.Fatalf("SaveRealEstateProperty(archived): %v", err)
		}
		if _, err := h.ArchiveRealEstateProperty(ctx, "archived-home", saved.Revision); err != nil {
			t.Fatalf("ArchiveRealEstateProperty: %v", err)
		}
		if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
			Property: RealEstateProperty{
				ID:                        "future-home",
				Name:                      "Future Home",
				Kind:                      "primary_residence",
				Owner:                     "household",
				PurchaseDate:              "2031-08-01",
				PurchasePrice:             USDFromCents(50000000),
				PrimaryResidenceStartDate: "2031-08-01",
				PrimaryResidenceEndDate:   "2035-12-31",
			},
		}); err != nil {
			t.Fatalf("SaveRealEstateProperty(future): %v", err)
		}

		// ArchiveRealEstateProperty records effectiveAt = today (UTC), so evaluate on 2030-06-30
		// where archived-home is archived and future-home is not yet purchased.
		bs, err := evalBalanceSheet(t, h, "2030-06-30", nil)
		if err != nil {
			t.Fatalf("evalBalanceSheet(omit archived/future): %v", err)
		}
		if bs.RealEstate.AccountCount != 0 || len(bs.MissingValuationRefs) != 0 {
			t.Fatalf("expected 0 active real estate accounts, got %+v", bs.RealEstate)
		}

		cases := []struct {
			name        string
			asOf        string
			vals        map[string]USD
			wantPointer string
		}{
			{
				name:        "unknown property ID",
				asOf:        "2030-06-30",
				vals:        map[string]USD{"ghost-home": USDFromCents(30000000)},
				wantPointer: "/realEstateMarketValues/ghost-home",
			},
			{
				name:        "archived property ID",
				asOf:        "2030-06-30",
				vals:        map[string]USD{"archived-home": USDFromCents(30000000)},
				wantPointer: "/realEstateMarketValues/archived-home",
			},
			{
				name:        "future property ID",
				asOf:        "2030-06-30",
				vals:        map[string]USD{"future-home": USDFromCents(51000000)},
				wantPointer: "/realEstateMarketValues/future-home",
			},
			{
				name:        "negative market value",
				asOf:        "2030-06-30",
				vals:        map[string]USD{"ghost-home": USDFromCents(-100)},
				wantPointer: "/realEstateMarketValues/ghost-home",
			},
			{
				name:        "invalid asOf date",
				asOf:        "2025-02-29",
				vals:        nil,
				wantPointer: "/asOf",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := evalBalanceSheet(t, h, tc.asOf, tc.vals)
				if err == nil {
					t.Fatalf("expected error for %s", tc.name)
				}
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("expected ErrInvalidInput, got %v", err)
				}
				ptr, ok := InputPointer(err)
				if !ok || ptr != tc.wantPointer {
					t.Fatalf("InputPointer = (%q, %t), want %q (err: %v)", ptr, ok, tc.wantPointer, err)
				}
			})
		}
	})

	t.Run("explicit $0.00 OtherAsset alone yields complete balance sheet with known $0.00 netWorth", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()

		if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
			EffectiveAt: "2025-06-01",
			Payload: OtherAsset{
				ID:           "zero-car",
				Kind:         OtherAssetVehicle,
				Name:         "Scrap Vehicle",
				ValuationUSD: mcUSDPtr(0),
				ValuedAsOf:   "2025-06-01",
			},
		}); err != nil {
			t.Fatalf("SaveOtherAsset: %v", err)
		}
		bs, err := evalBalanceSheet(t, h, "2025-06-30", nil)
		if err != nil {
			t.Fatalf("evalBalanceSheet: %v", err)
		}
		if !bs.Complete {
			t.Fatalf("expected Complete == true, missingRefs=%v", bs.MissingValuationRefs)
		}
		nw, ok := bs.NetWorth.Value()
		if !ok || nw.Cents() != 0 {
			t.Fatalf("NetWorth = (%s, %t), want ($0.00, true)", nw, ok)
		}
	})
}

func testBankOFX(acctID, dtStart, dtEnd, ledgerBal, dtAsOf string, txns ...string) string {
	var b strings.Builder
	b.WriteString("OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n")
	b.WriteString("<OFX>\n")
	b.WriteString("<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>" + dtAsOf + "120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>\n")
	b.WriteString("<BANKMSGSRSV1><STMTTRNRS><TRNUID>test-chk<STATUS><CODE>0<SEVERITY>INFO</STATUS>\n")
	b.WriteString("<STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>021000021<ACCTID>" + acctID + "<ACCTTYPE>CHECKING</BANKACCTFROM>\n")
	b.WriteString("<BANKTRANLIST><DTSTART>" + dtStart + "000000<DTEND>" + dtEnd + "120000\n")
	for _, txn := range txns {
		b.WriteString(txn + "\n")
	}
	b.WriteString("</BANKTRANLIST><LEDGERBAL><BALAMT>" + ledgerBal + "<DTASOF>" + dtAsOf + "120000</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>\n")
	return b.String()
}

func TestHouseholdBalanceSheetWorkedCase2AAndInTransit(t *testing.T) {
	ctx := context.Background()

	t.Run("worked case 2A opening and closing balance sheets with loan payment and escrow disbursement", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()

		// Opening state on 2026-05-31:
		// Checking $10,000.00, Card -$500.00, Escrow $2,000.00 (Cash = $11,500.00)
		// Brokerage $50,000.00, Mortgage $200,000.00, Home $400,000.00, Car $20,000.00
		// -> Opening NetWorth = $281,500.00 (28,150,000 cents)
		if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(1000000), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		if _, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(1000000), ""); err != nil {
			t.Fatalf("ReconcileMonth(2026-05): %v", err)
		}
		if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
			BankID:      "cc-bank",
			AccountID:   "cc-1",
			Destination: "card-1",
			Statement: testCardOFX("cc-1", "20260501", "20260531", "-500.00", "20260531",
				testOFXTrn("DEBIT", "20260520", "-500.00", "cc-may-1", "Groceries"),
			),
		}); err != nil {
			t.Fatalf("ImportBankStatement(card May): %v", err)
		}
		if _, err := h.SaveLenderLoan(ctx, LenderLoan{
			ID:            "mortgage-1",
			Date:          "2026-05-01",
			Principal:     USDFromCents(20000000),
			OpeningEscrow: mcUSDPtr(200000),
		}); err != nil {
			t.Fatalf("SaveLenderLoan: %v", err)
		}
		brok1, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "brok-1",
				Name:        "Taxable Brokerage",
				Owners:      []string{"household"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-05-31",
				Balance:     KnownBalance(USDFromCents(5000000)),
			},
		})
		if err != nil {
			t.Fatalf("SaveInvestmentAccount(May): %v", err)
		}
		if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
			Property: RealEstateProperty{
				ID:                        "home-1",
				Name:                      "Primary Home",
				Kind:                      "primary_residence",
				Owner:                     "household",
				PurchaseDate:              "2020-01-15",
				PurchasePrice:             USDFromCents(35000000),
				PrimaryResidenceStartDate: "2020-01-15",
				PrimaryResidenceEndDate:   "2030-12-31",
			},
		}); err != nil {
			t.Fatalf("SaveRealEstateProperty: %v", err)
		}
		car1, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
			EffectiveAt: "2026-05-31",
			Payload: OtherAsset{
				ID:           "car-1",
				Kind:         OtherAssetVehicle,
				Name:         "Family Car",
				ValuationUSD: mcUSDPtr(2000000),
				ValuedAsOf:   "2026-05-31",
			},
		})
		if err != nil {
			t.Fatalf("SaveOtherAsset(May): %v", err)
		}

		// Verify 2026-05-31 opening balance sheet == $281,500.00
		bsOpen, err := evalBalanceSheet(t, h, "2026-05-31", map[string]USD{"home-1": USDFromCents(40000000)})
		if err != nil {
			t.Fatalf("evalBalanceSheet(open): %v", err)
		}
		if !bsOpen.Complete || bsOpen.KnownNetWorth.Cents() != 28150000 {
			t.Fatalf("open = (complete=%t, netWorth=%s), want (true, 281500.00)", bsOpen.Complete, bsOpen.KnownNetWorth)
		}
		if bsOpen.Cash.KnownTotal.Cents() != 1150000 || bsOpen.Investments.KnownTotal.Cents() != 5000000 ||
			bsOpen.Debt.KnownTotal.Cents() != 20000000 || bsOpen.RealEstate.KnownTotal.Cents() != 40000000 ||
			bsOpen.OtherAssets.KnownTotal.Cents() != 2000000 {
			t.Fatalf("unexpected open sleeves: cash=%s inv=%s debt=%s re=%s other=%s",
				bsOpen.Cash.KnownTotal, bsOpen.Investments.KnownTotal, bsOpen.Debt.KnownTotal,
				bsOpen.RealEstate.KnownTotal, bsOpen.OtherAssets.KnownTotal)
		}

		// June ledger events:
		// Paycheck +$6,000, Groceries -$1,500, Card payment -$500 (on checking) / +$500 (on card),
		// Card purchase -$700, Tax -$1,000, Mortgage -$1,800 (P=$600, I=$900, E=$300),
		// Escrow disbursement -$400, Brokerage transfer -$1,500, ReconcileMonth("2026-06", $9,700.00)
		mortPost, err := h.SaveManualPosting(ctx, ManualPostingRequest{
			ID:          "jun-mort",
			Destination: "checking-manual",
			Date:        "2026-06-01",
			Amount:      USDFromCents(-180000),
			Payee:       "Mortgage Servicer",
		})
		if err != nil {
			t.Fatalf("SaveManualPosting(mortgage): %v", err)
		}
		if _, err := h.RecordLoanPayment(ctx, RecordLoanPaymentRequest{
			LoanID:      "mortgage-1",
			Destination: "checking-manual",
			FITID:       mortPost.FITID,
			Principal:   USDFromCents(60000),
			Interest:    USDFromCents(90000),
			Escrow:      mcUSDPtr(30000),
			Revision:    mortPost.Revision,
		}); err != nil {
			t.Fatalf("RecordLoanPayment: %v", err)
		}
		if _, err := h.RecordEscrowDisbursement(ctx, EscrowDisbursement{
			LoanID:   "mortgage-1",
			ID:       "prop-tax-q2",
			Date:     "2026-06-15",
			Category: "property-tax",
			Amount:   USDFromCents(40000),
		}); err != nil {
			t.Fatalf("RecordEscrowDisbursement: %v", err)
		}
		if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
			BankID:      "021000021",
			AccountID:   "chk-1",
			Destination: "checking-1",
			Statement: testBankOFX("chk-1", "20260601", "20260630", "9700.00", "20260630",
				testOFXTrn("DEBIT", "20260605", "-500.00", "chk-jun-cc-pay", "Card Payment"),
			),
			Transfers: map[string]BankTransferSelection{
				"chk-jun-cc-pay": {
					ID:           "cc-pay-jun",
					Counterparty: "card-1",
					CardPayment:  true,
				},
			},
		}); err != nil {
			t.Fatalf("ImportBankStatement(checking card payment): %v", err)
		}
		if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
			BankID:      "cc-bank",
			AccountID:   "cc-1",
			Destination: "card-1",
			Statement: testCardOFX("cc-1", "20260601", "20260630", "-700.00", "20260630",
				testOFXTrn("CREDIT", "20260605", "500.00", "cc-jun-pay", "Card Payment"),
				testOFXTrn("DEBIT", "20260612", "-700.00", "cc-jun-groc", "Groceries"),
			),
			Transfers: map[string]BankTransferSelection{
				"cc-jun-pay": {
					ID:           "cc-pay-jun",
					Counterparty: "checking-1",
					CardPayment:  true,
				},
			},
		}); err != nil {
			t.Fatalf("ImportBankStatement(card June): %v", err)
		}
		if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(970000), ""); err != nil {
			t.Fatalf("ReconcileMonth(2026-06): %v", err)
		}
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
			Revision: brok1.Revision,
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount(June): %v", err)
		}
		if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
			EffectiveAt:      "2026-06-30",
			ExpectedRevision: car1.Revision,
			Payload: OtherAsset{
				ID:           "car-1",
				Kind:         OtherAssetVehicle,
				Name:         "Family Car",
				ValuationUSD: mcUSDPtr(1965000),
				ValuedAsOf:   "2026-06-30",
			},
		}); err != nil {
			t.Fatalf("SaveOtherAsset(June): %v", err)
		}

		// Verify 2026-06-30 closing balance sheet == $286,850.00 (28,685,000 cents)
		bsClose, err := evalBalanceSheet(t, h, "2026-06-30", map[string]USD{"home-1": USDFromCents(40300000)})
		if err != nil {
			t.Fatalf("evalBalanceSheet(close): %v", err)
		}
		if !bsClose.Complete || bsClose.KnownNetWorth.Cents() != 28685000 {
			t.Fatalf("close = (complete=%t, netWorth=%s), want (true, 286850.00)", bsClose.Complete, bsClose.KnownNetWorth)
		}
		if bsClose.Cash.KnownTotal.Cents() != 1090000 || bsClose.Investments.KnownTotal.Cents() != 5270000 ||
			bsClose.Debt.KnownTotal.Cents() != 19940000 || bsClose.RealEstate.KnownTotal.Cents() != 40300000 ||
			bsClose.OtherAssets.KnownTotal.Cents() != 1965000 {
			t.Fatalf("unexpected close sleeves: cash=%s inv=%s debt=%s re=%s other=%s",
				bsClose.Cash.KnownTotal, bsClose.Investments.KnownTotal, bsClose.Debt.KnownTotal,
				bsClose.RealEstate.KnownTotal, bsClose.OtherAssets.KnownTotal)
		}
		// Re-evaluating 2026-05-31 after June mutations must remain bi-temporally identical!
		bsOpenReplay, err := evalBalanceSheet(t, h, "2026-05-31", map[string]USD{"home-1": USDFromCents(40000000)})
		if err != nil {
			t.Fatalf("evalBalanceSheet(open replay): %v", err)
		}
		if !bsOpenReplay.Complete || bsOpenReplay.KnownNetWorth.Cents() != 28150000 {
			t.Fatalf("open replay = (complete=%t, netWorth=%s), want (true, 281500.00)", bsOpenReplay.Complete, bsOpenReplay.KnownNetWorth)
		}
	})

	t.Run("non-card bank-register fallback, transfer-in-transit, and custodian FX quote", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()

		// No SetOpeningCash: balance sheet falls back to individual bank registers.
		// Checking debits -$500.00 card payment on 2026-06-30; card credits +$500.00 on 2026-07-02.
		if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
			BankID:      "021000021",
			AccountID:   "chk-1",
			Destination: "checking-1",
			Statement: testBankOFX("chk-1", "20260601", "20260630", "4500.00", "20260630",
				testOFXTrn("DEBIT", "20260630", "-500.00", "chk-cc-pay", "Card Payment"),
			),
			Transfers: map[string]BankTransferSelection{
				"chk-cc-pay": {
					ID:           "cc-xfer-1",
					Counterparty: "card-1",
					CardPayment:  true,
				},
			},
		}); err != nil {
			t.Fatalf("ImportBankStatement(checking): %v", err)
		}
		if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
			BankID:      "cc-bank",
			AccountID:   "cc-1",
			Destination: "card-1",
			Statement: testCardOFX("cc-1", "20260601", "20260630", "-500.00", "20260630",
				testOFXTrn("DEBIT", "20260615", "-500.00", "cc-groc", "Groceries"),
			),
		}); err != nil {
			t.Fatalf("ImportBankStatement(card 2026-06-30): %v", err)
		}
		if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
			BankID:      "cc-bank",
			AccountID:   "cc-1",
			Destination: "card-1",
			Statement: testCardOFX("cc-1", "20260701", "20260702", "0.00", "20260702",
				testOFXTrn("CREDIT", "20260702", "500.00", "cc-pay-in", "Card Payment"),
			),
			Transfers: map[string]BankTransferSelection{
				"cc-pay-in": {
					ID:           "cc-xfer-1",
					Counterparty: "checking-1",
					CardPayment:  true,
				},
			},
		}); err != nil {
			t.Fatalf("ImportBankStatement(card 2026-07-02): %v", err)
		}

		// Foreign investment with custodian-supplied FX quote (EUR 2,000.00 @ 1.1500 = $2,300.00)
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "eur-brok",
				Name:        "Euro Brokerage",
				Owners:      []string{"household"},
				Institution: "IBKR",
				Kind:        "brokerage",
				AsOf:        "2026-06-30",
			},
			NativeStatement: &NativeStatementBalance{
				Currency: "EUR",
				Amount:   "2000.00",
				Quote: &StatementQuote{
					BaseCurrency:  "EUR",
					QuoteCurrency: "USD",
					Rate:          "1.1500",
					Date:          "2026-06-30",
					Source:        "custodian",
				},
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount(eur-brok): %v", err)
		}

		// On 2026-06-30:
		// checking-1 = $4,500.00 (from ledger balance)
		// card-1 = -$500.00 (from 2026-06-30 ledger balance)
		// transfer-in-transit = +$500.00 (card payment debited checking on 2026-06-30, credits card on 2026-07-02)
		bsTransit, err := evalBalanceSheet(t, h, "2026-06-30", nil)
		if err != nil {
			t.Fatalf("evalBalanceSheet(2026-06-30): %v", err)
		}
		// Cash = checking-1 ($4,500) + card-1 (-$500) + transfer-in-transit (+$500) = $4,500.00
		// Investments = eur-brok ($2,300.00 via custodian quote)
		// Total NetWorth = $6,800.00 (680,000 cents)
		if !bsTransit.Complete || bsTransit.Cash.KnownTotal.Cents() != 450000 ||
			bsTransit.Investments.KnownTotal.Cents() != 230000 || bsTransit.KnownNetWorth.Cents() != 680000 {
			t.Fatalf("transit sheet = (complete=%t, cash=%s, inv=%s, nw=%s, accounts=%+v), want (true, 4500.00, 2300.00, 6800.00)",
				bsTransit.Complete, bsTransit.Cash.KnownTotal, bsTransit.Investments.KnownTotal, bsTransit.KnownNetWorth, bsTransit.Accounts)
		}
		var sawTransit bool
		for _, acct := range bsTransit.Accounts {
			if acct.Source == "transfer-in-transit" && acct.ID == "cc-xfer-1" {
				sawTransit = true
				v, ok := acct.Value.Value()
				if !ok || v.Cents() != 50000 {
					t.Fatalf("transfer-in-transit = (%s, %t), want ($500.00, true)", v, ok)
				}
			}
		}
		if !sawTransit {
			t.Fatal("expected transfer-in-transit cc-xfer-1 on 2026-06-30")
		}

		// On 2026-07-02 after card leg settles:
		// checking-1 ($4,500) + card-1 ($0) + no in-transit = $4,500.00 -> NetWorth still $6,800.00!
		bsSettled, err := evalBalanceSheet(t, h, "2026-07-02", nil)
		if err != nil {
			t.Fatalf("evalBalanceSheet(2026-07-02): %v", err)
		}
		if !bsSettled.Complete || bsSettled.Cash.KnownTotal.Cents() != 450000 || bsSettled.KnownNetWorth.Cents() != 680000 {
			t.Fatalf("settled sheet = (complete=%t, cash=%s, nw=%s), want (true, 4500.00, 6800.00)",
				bsSettled.Complete, bsSettled.Cash.KnownTotal, bsSettled.KnownNetWorth)
		}
		for _, acct := range bsSettled.Accounts {
			if acct.Source == "transfer-in-transit" {
				t.Fatalf("expected zero transfer-in-transit after settlement, got %+v", acct)
			}
		}
	})
}
