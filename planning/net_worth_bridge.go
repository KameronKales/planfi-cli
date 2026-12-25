package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// NetWorthBridge decomposes net worth changes over a half-open (fromDate, toDate]
// window or between two persisted MonthlyClose records strictly to the integer
// USD cent inside a single read-only household snapshot transaction.
//
// The 7-term accounting identity always holds to the exact cent
// (ReconciledToCent == true):
//
//	knownOpeningNetWorth + netCashSavings + marketReturn + debtPrincipalPaydown
//	  + assetValuationDelta - taxesAndFees + unexplainedResidual == knownClosingNetWorth
func (h *Household) NetWorthBridge(ctx context.Context, req NetWorthBridgeRequest) (NetWorthBridgeResult, error) {
	if err := ctx.Err(); err != nil {
		return NetWorthBridgeResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (NetWorthBridgeResult, error) {
		return netWorthBridgeTx(ctx, tx, canon)
	})
}

func netWorthBridgeTx(
	ctx context.Context,
	tx household.Reader,
	req NetWorthBridgeRequest,
) (NetWorthBridgeResult, error) {
	if err := ctx.Err(); err != nil {
		return NetWorthBridgeResult{}, err
	}
	if tx == nil {
		return NetWorthBridgeResult{}, contractjson.Invalid(errors.New("household reader is required"))
	}

	var (
		fromDate, toDate   string
		openingBS, closeBS MonthlyCloseBalanceSheet
		err                error
	)

	if req.FromCloseMonth != "" {
		fromEnv, err := readPersistedMonthlyCloseTx(tx, req.FromCloseMonth)
		if err != nil {
			return NetWorthBridgeResult{}, err
		}
		toEnv, err := readPersistedMonthlyCloseTx(tx, req.ToCloseMonth)
		if err != nil {
			return NetWorthBridgeResult{}, err
		}
		fromDate = fromEnv.Payload.MonthEnd
		toDate = toEnv.Payload.MonthEnd
		openingBS = fromEnv.Payload.BalanceSheet
		closeBS = toEnv.Payload.BalanceSheet
	} else {
		fromDate = req.FromDate
		toDate = req.ToDate
		openingBS, err = householdBalanceSheetAsOfTx(ctx, tx, fromDate, req.FromRealEstateMarketValues)
		if err != nil {
			return NetWorthBridgeResult{}, remapRealEstateMarketValueErr(err, "fromRealEstateMarketValues")
		}
		closeBS, err = householdBalanceSheetAsOfTx(ctx, tx, toDate, req.ToRealEstateMarketValues)
		if err != nil {
			return NetWorthBridgeResult{}, remapRealEstateMarketValueErr(err, "toRealEstateMarketValues")
		}
	}

	quotes, err := currencyRecords[StatementQuote](tx, "rate")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	rates := indexCurrencyRates(quotes)

	p, err := budget.Records(ctx, tx)
	if err != nil {
		return NetWorthBridgeResult{}, err
	}

	nativeAccounts, err := currencyRecords[CurrencyAccount](tx, "account")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	nativeAccountsByID := make(map[string]CurrencyAccount, len(nativeAccounts))
	for _, a := range nativeAccounts {
		nativeAccountsByID[a.ID] = a
	}

	nativePostings, err := currencyRecords[CurrencyPosting](tx, "posting")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}

	taxFeeSet := buildTaxAndFeeCategorySet(req.ExtraTaxAndFeeCategories)
	missingInputs := collectBalanceSheetMissingInputs(openingBS, closeBS)

	// Index known opening and closing accounts by (sleeve, source, id).
	type accountKey struct {
		sleeve, source, id string
	}
	openKnown := make(map[accountKey]int64, len(openingBS.Accounts))
	closeKnown := make(map[accountKey]int64, len(closeBS.Accounts))
	openInv := make(map[string]int64)
	closeInv := make(map[string]int64)
	allInvIDs := make(map[string]bool)
	closeLoanIDs := make(map[string]bool)

	openFXCash := new(big.Int)
	closeFXCash := new(big.Int)
	hasFXCash := false

	for _, acct := range openingBS.Accounts {
		if acct.Source == "invest" {
			allInvIDs[acct.ID] = true
		}
		val, known := acct.Value.Value()
		if !known {
			continue
		}
		openKnown[accountKey{acct.Sleeve, acct.Source, acct.ID}] = val.Cents()
		if acct.Sleeve == BalanceSheetSleeveInvestments && acct.Source == "invest" {
			openInv[acct.ID] = val.Cents()
		}
		if acct.Sleeve == BalanceSheetSleeveCash && acct.Native != nil && acct.Native.Currency != "USD" {
			hasFXCash = true
			openFXCash.Add(openFXCash, big.NewInt(val.Cents()))
		}
	}
	for _, acct := range closeBS.Accounts {
		if acct.Source == "invest" {
			allInvIDs[acct.ID] = true
		}
		if acct.Sleeve == BalanceSheetSleeveDebt && acct.Source == "lender-loan" {
			closeLoanIDs[acct.ID] = true
		}
		val, known := acct.Value.Value()
		if !known {
			continue
		}
		closeKnown[accountKey{acct.Sleeve, acct.Source, acct.ID}] = val.Cents()
		if acct.Sleeve == BalanceSheetSleeveInvestments && acct.Source == "invest" {
			closeInv[acct.ID] = val.Cents()
		}
		if acct.Sleeve == BalanceSheetSleeveCash && acct.Native != nil && acct.Native.Currency != "USD" {
			hasFXCash = true
			closeFXCash.Add(closeFXCash, big.NewInt(val.Cents()))
		}
	}

	// 1. Investment flows and brokerage activity (commissions, dividends, interest) in (fromDate, toDate].
	netExternalInvestFlow := new(big.Int)
	invNetFlowByAcct := make(map[string]*big.Int)
	addInvFlow := func(id string, delta int64) {
		acc := invNetFlowByAcct[id]
		if acc == nil {
			acc = new(big.Int)
			invNetFlowByAcct[id] = acc
		}
		acc.Add(acc, big.NewInt(delta))
	}

	flowRows, err := storage.Scan(tx, "investflow")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	for _, row := range flowRows {
		var rec investmentFlowRecord
		if err := json.Unmarshal(row.Value, &rec); err != nil {
			return NetWorthBridgeResult{}, err
		}
		var f InvestmentFlow
		if err := json.Unmarshal([]byte(rec.Document), &f); err != nil {
			return NetWorthBridgeResult{}, err
		}
		if f.Date <= fromDate || f.Date > toDate {
			continue
		}
		inFrom := f.FromAccount != "" && allInvIDs[f.FromAccount]
		inTo := f.ToAccount != "" && allInvIDs[f.ToAccount]
		if !inFrom && !inTo {
			continue
		}
		if inTo {
			addInvFlow(f.ToAccount, f.Amount.Cents())
		}
		if inFrom {
			addInvFlow(f.FromAccount, -f.Amount.Cents())
		}
		if inTo && !inFrom {
			netExternalInvestFlow.Add(netExternalInvestFlow, big.NewInt(f.Amount.Cents()))
		} else if inFrom && !inTo {
			netExternalInvestFlow.Sub(netExternalInvestFlow, big.NewInt(f.Amount.Cents()))
		}
	}

	commByAcct := make(map[string]*big.Int)
	divByAcct := make(map[string]*big.Int)
	intByAcct := make(map[string]*big.Int)
	totalBrokerageComm := new(big.Int)

	sortedInvIDs := make([]string, 0, len(allInvIDs))
	for id := range allInvIDs {
		sortedInvIDs = append(sortedInvIDs, id)
	}
	slices.Sort(sortedInvIDs)

	for _, id := range sortedInvIDs {
		hist, err := readValuations(tx, id)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) && req.FromCloseMonth != "" {
				continue
			}
			return NetWorthBridgeResult{}, err
		}
		acctComm := new(big.Int)
		acctDiv := new(big.Int)
		acctInt := new(big.Int)
		for _, d := range hist {
			if !d.isBrokerageActivity() || d.Account.AsOf <= fromDate || d.Account.AsOf > toDate {
				continue
			}
			if d.Execution != nil {
				acctComm.Add(acctComm, big.NewInt(d.Execution.Trade.Commission.Cents()))
			}
			if d.Dividend != nil {
				acctDiv.Add(acctDiv, big.NewInt(d.Dividend.Dividend.Amount.Cents()))
				if d.Dividend.Dividend.Reinvestment != nil {
					acctComm.Add(acctComm, big.NewInt(d.Dividend.Dividend.Reinvestment.Commission.Cents()))
				}
			}
			if d.Interest != nil {
				acctInt.Add(acctInt, big.NewInt(d.Interest.Interest.Amount.Cents()))
			}
		}
		commByAcct[id] = acctComm
		divByAcct[id] = acctDiv
		intByAcct[id] = acctInt
		totalBrokerageComm.Add(totalBrokerageComm, acctComm)
	}

	// 2. Market return for investment accounts with known USD valuations on BOTH endpoints.
	marketReturnBig := new(big.Int)
	recordedDividendsBig := new(big.Int)
	recordedInterestBig := new(big.Int)
	for _, id := range sortedInvIDs {
		openVal, okOpen := openInv[id]
		closeVal, okClose := closeInv[id]
		if !okOpen || !okClose {
			continue
		}
		acctReturn := new(big.Int).Sub(big.NewInt(closeVal), big.NewInt(openVal))
		if flow := invNetFlowByAcct[id]; flow != nil {
			acctReturn.Sub(acctReturn, flow)
		}
		if comm := commByAcct[id]; comm != nil {
			acctReturn.Add(acctReturn, comm)
		}
		marketReturnBig.Add(marketReturnBig, acctReturn)
		if div := divByAcct[id]; div != nil {
			recordedDividendsBig.Add(recordedDividendsBig, div)
		}
		if interest := intByAcct[id]; interest != nil {
			recordedInterestBig.Add(recordedInterestBig, interest)
		}
	}
	priceAndOtherReturnBig := new(big.Int).Sub(marketReturnBig, recordedDividendsBig)
	priceAndOtherReturnBig.Sub(priceAndOtherReturnBig, recordedInterestBig)

	// 3. Debt principal paydown from non-deleted LoanPayment postings in (fromDate, toDate].
	debtPrincipalPaydownBig := new(big.Int)
	for _, r := range p.BankPostings {
		if r.Deleted || r.Date <= fromDate || r.Date > toDate || r.LoanPayment == nil {
			continue
		}
		if !closeLoanIDs[r.LoanPayment.LoanID] {
			continue
		}
		debtPrincipalPaydownBig.Add(debtPrincipalPaydownBig, big.NewInt(r.LoanPayment.Principal))
	}

	// 4. Asset valuation delta across RealEstateProperties and OtherAssets valued on BOTH endpoints.
	assetValuationDeltaBig := new(big.Int)
	for key, closeVal := range closeKnown {
		if key.sleeve != BalanceSheetSleeveRealEstate && key.sleeve != BalanceSheetSleeveOtherAssets {
			continue
		}
		openVal, ok := openKnown[key]
		if !ok {
			continue
		}
		assetValuationDeltaBig.Add(assetValuationDeltaBig, big.NewInt(closeVal))
		assetValuationDeltaBig.Sub(assetValuationDeltaBig, big.NewInt(openVal))
	}

	// 5. Cash flows, taxes/fees, and FX cash attribution over (fromDate, toDate].
	cashTaxesBig := new(big.Int)
	cashFeesBig := new(big.Int)
	escrowTaxesBig := new(big.Int)
	escrowAllBig := new(big.Int)
	recordCashTaxOrFee := func(cat string, cents int64) {
		if strings.Contains(cat, "fee") {
			cashFeesBig.Add(cashFeesBig, big.NewInt(cents))
		} else {
			cashTaxesBig.Add(cashTaxesBig, big.NewInt(cents))
		}
	}

	for _, d := range p.EscrowDisbursements {
		if d.Date <= fromDate || d.Date > toDate {
			continue
		}
		escrowAllBig.Add(escrowAllBig, big.NewInt(d.Cents))
		cat := strings.ToLower(strings.TrimSpace(d.Category))
		if taxFeeSet[cat] {
			escrowTaxesBig.Add(escrowTaxesBig, big.NewInt(d.Cents))
		}
	}

	hasLedgerPostings := false
	for _, r := range p.BankPostings {
		if !r.Deleted && r.Date > fromDate && r.Date <= toDate {
			hasLedgerPostings = true
			break
		}
	}
	if !hasLedgerPostings {
		for _, v := range nativePostings {
			if v.Date > fromDate && v.Date <= toDate {
				hasLedgerPostings = true
				break
			}
		}
	}

	operatingCashFlowBig := new(big.Int)
	fxPostingsUSDBig := new(big.Int)
	fxTransfersUSDBig := new(big.Int)

	if hasLedgerPostings {
		for _, r := range p.BankPostings {
			if r.Deleted || r.Date <= fromDate || r.Date > toDate {
				continue
			}
			if r.TransferID != "" || r.NativeTransferID != "" || r.CardPayment {
				continue
			}
			operatingCashFlowBig.Add(operatingCashFlowBig, big.NewInt(r.Cents))
			if r.CrossAccountLink != nil {
				switch r.CrossAccountLink.Kind {
				case budget.CrossAccountLinkInvestmentContribution, budget.CrossAccountLinkInvestmentWithdrawal:
					if r.CrossAccountLink.FeeCents > 0 {
						recordCashTaxOrFee("transfer-fee", r.CrossAccountLink.FeeCents)
					}
					continue
				case budget.CrossAccountLinkPayrollNetDeposit:
					continue
				}
			}
			if r.LoanPayment != nil {
				// Escrow is restricted cash inside the Cash sleeve; adding it back
				// leaves P&I as the cash outflow so +debtPrincipalPaydown leaves net interest.
				operatingCashFlowBig.Add(operatingCashFlowBig, big.NewInt(r.LoanPayment.Escrow))
			}
			post := attributedPosting(p, r)
			for _, part := range spendingParts(post) {
				cat := strings.ToLower(strings.TrimSpace(part.Category))
				if !taxFeeSet[cat] {
					continue
				}
				delta := part.Amount.Cents()
				if post.Kind == "refund" {
					delta = -delta
				}
				recordCashTaxOrFee(cat, delta)
			}
		}

		for _, v := range nativePostings {
			if v.Kind == "transfer" {
				if v.BankLeg != nil {
					settleDate := max(v.Date, v.BankLeg.Date)
					if settleDate > fromDate && settleDate <= toDate {
						if fromAcct, ok := nativeAccountsByID[v.Account]; ok && fromAcct.Opening.Currency != "USD" {
							if v.Received != nil && v.Received.Currency == "USD" {
								m, err := v.Received.minor()
								if err != nil {
									return NetWorthBridgeResult{}, err
								}
								fxTransfersUSDBig.Sub(fxTransfersUSDBig, big.NewInt(m))
							}
						} else if toAcct, ok := nativeAccountsByID[v.To]; ok && toAcct.Opening.Currency != "USD" {
							if v.Amount.Currency == "USD" {
								m, err := v.Amount.minor()
								if err != nil {
									return NetWorthBridgeResult{}, err
								}
								fxTransfersUSDBig.Add(fxTransfersUSDBig, big.NewInt(m))
							}
						}
					}
				} else if v.Date > fromDate && v.Date <= toDate {
					fromAcct, hasFrom := nativeAccountsByID[v.Account]
					toAcct, hasTo := nativeAccountsByID[v.To]
					fromForeign := hasFrom && fromAcct.Opening.Currency != "USD"
					toForeign := hasTo && toAcct.Opening.Currency != "USD"
					if fromForeign && !toForeign && v.Received != nil && v.Received.Currency == "USD" {
						m, err := v.Received.minor()
						if err != nil {
							return NetWorthBridgeResult{}, err
						}
						fxTransfersUSDBig.Sub(fxTransfersUSDBig, big.NewInt(m))
					} else if !fromForeign && toForeign && v.Amount.Currency == "USD" {
						m, err := v.Amount.minor()
						if err != nil {
							return NetWorthBridgeResult{}, err
						}
						fxTransfersUSDBig.Add(fxTransfersUSDBig, big.NewInt(m))
					}
				}
				continue
			}
			if v.Date <= fromDate || v.Date > toDate {
				continue
			}
			acct, hasAcct := nativeAccountsByID[v.Account]
			isForeign := hasAcct && acct.Opening.Currency != "USD"
			switch v.Kind {
			case "income":
				cv, err := valueCurrency(v.Amount, "USD", v.Date, rates)
				if err != nil {
					return NetWorthBridgeResult{}, err
				}
				if cv.Value == nil {
					missingInputs = append(missingInputs, "missing-rate:currency-posting:"+v.ID)
					continue
				}
				usdCents, err := cv.Value.minor()
				if err != nil {
					return NetWorthBridgeResult{}, err
				}
				operatingCashFlowBig.Add(operatingCashFlowBig, big.NewInt(usdCents))
				if isForeign {
					fxPostingsUSDBig.Add(fxPostingsUSDBig, big.NewInt(usdCents))
				}
			case "expense", "refund":
				parts := v.Allocations
				if len(parts) == 0 {
					parts = []CurrencyPostingAllocation{{Category: v.Category, Amount: v.Amount}}
				}
				for _, part := range parts {
					cv, err := valueCurrency(part.Amount, "USD", v.Date, rates)
					if err != nil {
						return NetWorthBridgeResult{}, err
					}
					if cv.Value == nil {
						missingInputs = append(missingInputs, "missing-rate:currency-posting:"+v.ID)
						continue
					}
					usdCents, err := cv.Value.minor()
					if err != nil {
						return NetWorthBridgeResult{}, err
					}
					signedCash := -usdCents
					taxDelta := usdCents
					if v.Kind == "refund" {
						signedCash = usdCents
						taxDelta = -usdCents
					}
					operatingCashFlowBig.Add(operatingCashFlowBig, big.NewInt(signedCash))
					if isForeign {
						fxPostingsUSDBig.Add(fxPostingsUSDBig, big.NewInt(signedCash))
					}
					cat := strings.ToLower(strings.TrimSpace(part.Category))
					if taxFeeSet[cat] {
						recordCashTaxOrFee(cat, taxDelta)
					}
				}
			}
		}
	} else {
		// Pure scheduled-Budget fallback via calendarFor over (fromDate, toDate].
		entryCategory := make(map[string]string, len(p.Entries))
		for _, e := range p.Entries {
			entryCategory[e.ID] = strings.ToLower(strings.TrimSpace(e.Category))
		}
		if err := accumulateScheduledBudgetCash(ctx, p, fromDate, toDate, entryCategory, taxFeeSet, operatingCashFlowBig, recordCashTaxOrFee); err != nil {
			return NetWorthBridgeResult{}, err
		}
	}

	// Foreign-currency native accounts opened strictly mid-period: their opening
	// balance translated on open date is an unrecorded cash opening, not FX gain.
	fxNewAccountOpeningsBig := new(big.Int)
	for _, a := range nativeAccounts {
		if a.Opening.Currency == "USD" || a.Date <= fromDate || a.Date > toDate {
			continue
		}
		cv, err := valueCurrency(a.Opening, "USD", a.Date, rates)
		if err != nil {
			return NetWorthBridgeResult{}, err
		}
		if cv.Value != nil {
			usdCents, err := cv.Value.minor()
			if err != nil {
				return NetWorthBridgeResult{}, err
			}
			fxNewAccountOpeningsBig.Add(fxNewAccountOpeningsBig, big.NewInt(usdCents))
		}
	}

	cashTaxesAndFeesBig := new(big.Int).Add(cashTaxesBig, cashFeesBig)
	cashTaxesAndFeesBig.Add(cashTaxesAndFeesBig, escrowTaxesBig)

	taxesAndFeesBig := new(big.Int).Add(cashTaxesAndFeesBig, totalBrokerageComm)

	netCashSavingsBig := new(big.Int).Set(operatingCashFlowBig)
	netCashSavingsBig.Sub(netCashSavingsBig, escrowAllBig)
	netCashSavingsBig.Add(netCashSavingsBig, netExternalInvestFlow)
	netCashSavingsBig.Add(netCashSavingsBig, cashTaxesAndFeesBig)

	// 6. Sleeve deltas and exact-cent residual decomposition.
	cashDeltaBig := new(big.Int).Sub(big.NewInt(closeBS.Cash.KnownTotal.Cents()), big.NewInt(openingBS.Cash.KnownTotal.Cents()))
	invDeltaBig := new(big.Int).Sub(big.NewInt(closeBS.Investments.KnownTotal.Cents()), big.NewInt(openingBS.Investments.KnownTotal.Cents()))
	debtDeltaBig := new(big.Int).Sub(big.NewInt(closeBS.Debt.KnownTotal.Cents()), big.NewInt(openingBS.Debt.KnownTotal.Cents()))
	realEstateDeltaBig := new(big.Int).Sub(big.NewInt(closeBS.RealEstate.KnownTotal.Cents()), big.NewInt(openingBS.RealEstate.KnownTotal.Cents()))
	otherAssetsDeltaBig := new(big.Int).Sub(big.NewInt(closeBS.OtherAssets.KnownTotal.Cents()), big.NewInt(openingBS.OtherAssets.KnownTotal.Cents()))

	// Per-sleeve residuals summing identically to unexplainedResidual:
	//   R_assets = (ΔRE + ΔOA) - assetValuationDelta
	//   R_debt   = (-ΔD) - debtPrincipalPaydown
	//   R_inv    = ΔI - netExternalInvestFlow - marketReturn + brokerageCommissions
	//   R_cashFX = ΔC - (netCashSavings - netExternalInvestFlow - cashTaxesAndFees)
	//   R_fx     = ΔC_fx - fxPostingsUSD - fxTransfersUSD - fxNewAccountOpeningsUSD (when hasFXCash)
	//   R_cash   = R_cashFX - R_fx
	assetsResidualBig := new(big.Int).Add(realEstateDeltaBig, otherAssetsDeltaBig)
	assetsResidualBig.Sub(assetsResidualBig, assetValuationDeltaBig)

	debtResidualBig := new(big.Int).Neg(debtDeltaBig)
	debtResidualBig.Sub(debtResidualBig, debtPrincipalPaydownBig)

	invResidualBig := new(big.Int).Sub(invDeltaBig, netExternalInvestFlow)
	invResidualBig.Sub(invResidualBig, marketReturnBig)
	invResidualBig.Add(invResidualBig, totalBrokerageComm)

	expectedCashChangeBig := new(big.Int).Sub(netCashSavingsBig, netExternalInvestFlow)
	expectedCashChangeBig.Sub(expectedCashChangeBig, cashTaxesAndFeesBig)
	cashAndFXResidualBig := new(big.Int).Sub(cashDeltaBig, expectedCashChangeBig)

	fxResidualBig := new(big.Int)
	if hasFXCash {
		fxResidualBig.Sub(closeFXCash, openFXCash)
		fxResidualBig.Sub(fxResidualBig, fxPostingsUSDBig)
		fxResidualBig.Sub(fxResidualBig, fxTransfersUSDBig)
		fxResidualBig.Sub(fxResidualBig, fxNewAccountOpeningsBig)
	}
	cashResidualBig := new(big.Int).Sub(cashAndFXResidualBig, fxResidualBig)

	knownOpeningBig := big.NewInt(openingBS.KnownNetWorth.Cents())
	knownClosingBig := big.NewInt(closeBS.KnownNetWorth.Cents())
	knownChangeBig := new(big.Int).Sub(knownClosingBig, knownOpeningBig)

	attributedChangeBig := new(big.Int).Set(netCashSavingsBig)
	attributedChangeBig.Add(attributedChangeBig, marketReturnBig)
	attributedChangeBig.Add(attributedChangeBig, debtPrincipalPaydownBig)
	attributedChangeBig.Add(attributedChangeBig, assetValuationDeltaBig)
	attributedChangeBig.Sub(attributedChangeBig, taxesAndFeesBig)

	unexplainedResidualBig := new(big.Int).Sub(knownChangeBig, attributedChangeBig)

	// Any non-zero discrepancy between sleeve sum and unexplainedResidual would indicate
	// an inconsistent balance sheet snapshot; isolate it into cashResidualBig if ever present.
	sleeveResidualSum := new(big.Int).Add(cashResidualBig, fxResidualBig)
	sleeveResidualSum.Add(sleeveResidualSum, invResidualBig)
	sleeveResidualSum.Add(sleeveResidualSum, debtResidualBig)
	sleeveResidualSum.Add(sleeveResidualSum, assetsResidualBig)
	if diff := new(big.Int).Sub(unexplainedResidualBig, sleeveResidualSum); diff.Sign() != 0 {
		cashResidualBig.Add(cashResidualBig, diff)
	}

	cashReason := NetWorthBridgeReasonCashDelta
	if !hasLedgerPostings && hasBudgetCloseInWindow(p.Closes, fromDate, toDate) {
		cashReason = NetWorthBridgeReasonBudgetReconciliationVariance
	}

	residualBreakdown := []NetWorthBridgeResidualItem{}
	addResidual := func(sleeve string, amt *big.Int, reason string) error {
		if amt.Sign() == 0 {
			return nil
		}
		usdAmt, err := bigIntToUSD(amt, sleeve+" residual")
		if err != nil {
			return err
		}
		residualBreakdown = append(residualBreakdown, NetWorthBridgeResidualItem{
			Sleeve: sleeve,
			Amount: usdAmt,
			Reason: reason,
		})
		return nil
	}
	if err := addResidual(NetWorthBridgeResidualSleeveCash, cashResidualBig, cashReason); err != nil {
		return NetWorthBridgeResult{}, err
	}
	if err := addResidual(NetWorthBridgeResidualSleeveFX, fxResidualBig, NetWorthBridgeReasonCashFXRevaluation); err != nil {
		return NetWorthBridgeResult{}, err
	}
	if err := addResidual(NetWorthBridgeResidualSleeveInvestments, invResidualBig, NetWorthBridgeReasonUnfundedMidPeriodInvestment); err != nil {
		return NetWorthBridgeResult{}, err
	}
	if err := addResidual(NetWorthBridgeResidualSleeveDebt, debtResidualBig, NetWorthBridgeReasonDebtOriginationOrChange); err != nil {
		return NetWorthBridgeResult{}, err
	}
	if err := addResidual(NetWorthBridgeResidualSleeveAssets, assetsResidualBig, NetWorthBridgeReasonAssetAddedOrRemoved); err != nil {
		return NetWorthBridgeResult{}, err
	}
	slices.SortFunc(residualBreakdown, func(a, b NetWorthBridgeResidualItem) int {
		if c := cmp.Compare(netWorthBridgeResidualSleeveRank(a.Sleeve), netWorthBridgeResidualSleeveRank(b.Sleeve)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Reason, b.Reason); c != 0 {
			return c
		}
		return cmp.Compare(a.Detail, b.Detail)
	})

	slices.Sort(missingInputs)
	missingInputs = slices.Compact(missingInputs)
	if missingInputs == nil {
		missingInputs = []string{}
	}

	// Convert checked big.Int values to USD.
	knownChangeUSD, err := bigIntToUSD(knownChangeBig, "knownNetWorthChange")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	netCashSavingsUSD, err := bigIntToUSD(netCashSavingsBig, "netCashSavings")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	marketReturnUSD, err := bigIntToUSD(marketReturnBig, "marketReturn")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	debtPaydownUSD, err := bigIntToUSD(debtPrincipalPaydownBig, "debtPrincipalPaydown")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	assetDeltaUSD, err := bigIntToUSD(assetValuationDeltaBig, "assetValuationDelta")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	taxesAndFeesUSD, err := bigIntToUSD(taxesAndFeesBig, "taxesAndFees")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	unexplainedUSD, err := bigIntToUSD(unexplainedResidualBig, "unexplainedResidual")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	recordedDivUSD, err := bigIntToUSD(recordedDividendsBig, "recordedDividends")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	recordedIntUSD, err := bigIntToUSD(recordedInterestBig, "recordedInterest")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	priceReturnUSD, err := bigIntToUSD(priceAndOtherReturnBig, "priceAndOtherReturn")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	cashTaxesUSD, err := bigIntToUSD(cashTaxesBig, "cashTaxes")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	cashFeesUSD, err := bigIntToUSD(cashFeesBig, "cashFees")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	escrowTaxesUSD, err := bigIntToUSD(escrowTaxesBig, "escrowTaxes")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	brokerageCommUSD, err := bigIntToUSD(totalBrokerageComm, "brokerageCommissions")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}

	buildSleeveDelta := func(openSleeve, closeSleeve MonthlyCloseBalanceSheetSleeve, deltaBig *big.Int, name string) (NetWorthBridgeSleeveDelta, error) {
		deltaUSD, err := bigIntToUSD(deltaBig, name+" sleeve delta")
		if err != nil {
			return NetWorthBridgeSleeveDelta{}, err
		}
		return NetWorthBridgeSleeveDelta{
			Opening:  openSleeve.KnownTotal,
			Closing:  closeSleeve.KnownTotal,
			Delta:    deltaUSD,
			Complete: openSleeve.Complete && closeSleeve.Complete,
		}, nil
	}

	cashSleeveDelta, err := buildSleeveDelta(openingBS.Cash, closeBS.Cash, cashDeltaBig, "cash")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	invSleeveDelta, err := buildSleeveDelta(openingBS.Investments, closeBS.Investments, invDeltaBig, "investments")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	debtSleeveDelta, err := buildSleeveDelta(openingBS.Debt, closeBS.Debt, debtDeltaBig, "debt")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	reSleeveDelta, err := buildSleeveDelta(openingBS.RealEstate, closeBS.RealEstate, realEstateDeltaBig, "realEstate")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}
	oaSleeveDelta, err := buildSleeveDelta(openingBS.OtherAssets, closeBS.OtherAssets, otherAssetsDeltaBig, "otherAssets")
	if err != nil {
		return NetWorthBridgeResult{}, err
	}

	openingNW := openingBS.NetWorth
	closingNW := closeBS.NetWorth
	var netWorthChange Balance
	_, openNWKnown := openingNW.Value()
	_, closeNWKnown := closingNW.Value()
	if openNWKnown && closeNWKnown {
		netWorthChange = KnownBalance(knownChangeUSD)
	}
	complete := openNWKnown && closeNWKnown && len(missingInputs) == 0

	// Final exact-cent identity check in big.Int.
	lhs := big.NewInt(openingBS.KnownNetWorth.Cents())
	lhs.Add(lhs, big.NewInt(netCashSavingsUSD.Cents()))
	lhs.Add(lhs, big.NewInt(marketReturnUSD.Cents()))
	lhs.Add(lhs, big.NewInt(debtPaydownUSD.Cents()))
	lhs.Add(lhs, big.NewInt(assetDeltaUSD.Cents()))
	lhs.Sub(lhs, big.NewInt(taxesAndFeesUSD.Cents()))
	lhs.Add(lhs, big.NewInt(unexplainedUSD.Cents()))
	reconciledToCent := lhs.Cmp(big.NewInt(closeBS.KnownNetWorth.Cents())) == 0

	return NetWorthBridgeResult{
		FromDate:             fromDate,
		ToDate:               toDate,
		FromCloseMonth:       req.FromCloseMonth,
		ToCloseMonth:         req.ToCloseMonth,
		Currency:             "USD",
		Complete:             complete,
		ReconciledToCent:     reconciledToCent,
		OpeningNetWorth:      openingNW,
		ClosingNetWorth:      closingNW,
		NetWorthChange:       netWorthChange,
		KnownOpeningNetWorth: openingBS.KnownNetWorth,
		KnownClosingNetWorth: closeBS.KnownNetWorth,
		KnownNetWorthChange:  knownChangeUSD,
		NetCashSavings:       netCashSavingsUSD,
		MarketReturn:         marketReturnUSD,
		DebtPrincipalPaydown: debtPaydownUSD,
		AssetValuationDelta:  assetDeltaUSD,
		TaxesAndFees:         taxesAndFeesUSD,
		UnexplainedResidual:  unexplainedUSD,
		Sleeves: NetWorthBridgeSleeves{
			Cash:        cashSleeveDelta,
			Investments: invSleeveDelta,
			Debt:        debtSleeveDelta,
			RealEstate:  reSleeveDelta,
			OtherAssets: oaSleeveDelta,
		},
		MarketReturnBreakdown: MarketReturnBreakdown{
			RecordedDividends:   recordedDivUSD,
			RecordedInterest:    recordedIntUSD,
			PriceAndOtherReturn: priceReturnUSD,
		},
		TaxesAndFeesBreakdown: TaxesAndFeesBreakdown{
			CashTaxes:            cashTaxesUSD,
			CashFees:             cashFeesUSD,
			EscrowTaxes:          escrowTaxesUSD,
			BrokerageCommissions: brokerageCommUSD,
		},
		ResidualBreakdown: residualBreakdown,
		MissingInputs:     missingInputs,
	}, nil
}

func readPersistedMonthlyCloseTx(tx household.Reader, month string) (VersionedEnvelope[MonthlyClose], error) {
	env, found, err := readActiveMonthlyCloseTx(tx, month)
	if err != nil {
		return VersionedEnvelope[MonthlyClose]{}, err
	}
	if !found {
		return VersionedEnvelope[MonthlyClose]{}, errNotFound(fmt.Sprintf("saved monthly close %q not found", month))
	}
	return env, nil
}

func remapRealEstateMarketValueErr(err error, targetField string) error {
	if err == nil {
		return nil
	}
	ptr, ok := contractjson.Pointer(err)
	if !ok {
		return err
	}
	const prefix = "/realEstateMarketValues/"
	if strings.HasPrefix(ptr, prefix) {
		id := strings.TrimPrefix(ptr, prefix)
		return contractjson.At(targetField, contractjson.At(id, errors.New(err.Error())))
	}
	if ptr == "/realEstateMarketValues" {
		return contractjson.At(targetField, errors.New(err.Error()))
	}
	return err
}

func buildTaxAndFeeCategorySet(extra []string) map[string]bool {
	set := make(map[string]bool, len(defaultTaxAndFeeCategories)+len(extra))
	for _, c := range defaultTaxAndFeeCategories {
		set[c] = true
	}
	for _, c := range extra {
		set[c] = true
	}
	return set
}

func collectBalanceSheetMissingInputs(openingBS, closeBS MonthlyCloseBalanceSheet) []string {
	out := []string{}
	addBS := func(bs MonthlyCloseBalanceSheet, side string) {
		if len(bs.Accounts) == 0 {
			out = append(out, "no-observed-accounts:"+side)
		}
		for _, acct := range bs.Accounts {
			if _, known := acct.Value.Value(); known {
				continue
			}
			reason := acct.MissingReason
			if reason == "" {
				reason = "unknown-value"
			}
			ref := balanceSheetAccountMissingRef(acct)
			out = append(out, reason+":"+ref)
		}
	}
	addBS(openingBS, "opening")
	addBS(closeBS, "closing")
	return out
}

func balanceSheetAccountMissingRef(acct MonthlyCloseBalanceSheetAccount) string {
	switch acct.Source {
	case "real-estate":
		return "property:" + acct.ID
	case "other-asset":
		return "other:" + acct.ID
	default:
		return acct.Source + ":" + acct.ID
	}
}

func accumulateScheduledBudgetCash(
	ctx context.Context,
	p budget.Plan,
	fromDate, toDate string,
	entryCategory map[string]string,
	taxFeeSet map[string]bool,
	operatingCashFlow *big.Int,
	recordTaxOrFee func(cat string, cents int64),
) error {
	fromTime, err := time.Parse(time.DateOnly, fromDate)
	if err != nil {
		return err
	}
	toTime, err := time.Parse(time.DateOnly, toDate)
	if err != nil {
		return err
	}
	startDay := fromTime.AddDate(0, 0, 1)
	if startDay.After(toTime) {
		return nil
	}
	curMonth := time.Date(startDay.Year(), startDay.Month(), 1, 0, 0, 0, 0, time.UTC)
	lastMonth := time.Date(toTime.Year(), toTime.Month(), 1, 0, 0, 0, 0, time.UTC)

	for !curMonth.After(lastMonth) {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunkEnd := curMonth.AddDate(0, 119, 0)
		if chunkEnd.After(lastMonth) {
			chunkEnd = lastMonth
		}
		cal, err := calendarFor(ctx, p, curMonth.Format("2006-01"), chunkEnd.Format("2006-01"), USD{})
		if err != nil {
			return err
		}
		for _, day := range cal.Days {
			if day.Date <= fromDate || day.Date > toDate {
				continue
			}
			for _, post := range day.Postings {
				if post.Kind == "owned-transfer" {
					continue
				}
				if post.Kind == "expense" {
					operatingCashFlow.Sub(operatingCashFlow, big.NewInt(post.Amount.Cents()))
					if cat := entryCategory[post.ID]; cat != "" && taxFeeSet[cat] {
						recordTaxOrFee(cat, post.Amount.Cents())
					}
				} else {
					operatingCashFlow.Add(operatingCashFlow, big.NewInt(post.Amount.Cents()))
				}
			}
		}
		curMonth = chunkEnd.AddDate(0, 1, 0)
	}
	return nil
}

func hasBudgetCloseInWindow(closes []budget.MonthClose, fromDate, toDate string) bool {
	for _, c := range closes {
		_, closeEnd, err := monthlyCloseMonthBounds(c.Month)
		if err != nil {
			continue
		}
		if closeEnd > fromDate && closeEnd <= toDate {
			return true
		}
	}
	return false
}

func bigIntToUSD(v *big.Int, label string) (USD, error) {
	if !v.IsInt64() {
		return USD{}, fmt.Errorf("%s exceeds signed 64-bit USD cents", label)
	}
	return USDFromCents(v.Int64()), nil
}
