package planning

import (
	"cmp"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

// assessHouseholdConcentration evaluates single-stock and employer-equity
// portfolio concentration in exact integer cents and exact basis points inside
// a single read-only household transaction as of asOf.
//
// Anti-Double-Count Rule:
//   - Brokerage InvestmentAccount holdings capture settled shares (vested RSUs,
//     exercised ISOs, purchased ESPP shares).
//   - Saved EquityGrant records add strictly unsettled exposure: unvested RSU
//     tranches (vestDate > asOf) and unexpired ISO intrinsic spread
//     (totalShares * max(0, price - strikePrice)). Vested RSU tranches
//     (vestDate <= asOf) and purchased ESPP shares (purchaseDate <= asOf) are
//     excluded from grant exposure and accumulated in settledGrantSharesExcluded.
func assessHouseholdConcentration(
	tx household.Reader,
	asOf string,
	req AssessHouseholdRiskRequest,
) (ConcentrationDiagnostic, []RiskDiagnostic, error) {
	if err := validateInsurancePolicyCivilDate("asOf", asOf); err != nil {
		return ConcentrationDiagnostic{}, nil, contractjson.At("asOf", err)
	}
	if req.AsOf == "" {
		req.AsOf = asOf
	}
	canon, err := req.Canonical()
	if err != nil {
		return ConcentrationDiagnostic{}, nil, err
	}

	singleStockThresholdBps := canon.effectiveSingleStockThresholdBps()
	employerEquityThresholdBps := canon.effectiveEmployerEquityThresholdBps()

	employerSymbols := make(map[string]bool, len(canon.EmployerSymbols))
	for _, sym := range canon.EmployerSymbols {
		employerSymbols[sym] = true
	}
	diversifiedSymbols := make(map[string]bool, len(canon.ExcludeDiversifiedSymbols))
	for _, sym := range canon.ExcludeDiversifiedSymbols {
		diversifiedSymbols[sym] = true
	}

	var (
		knownBrokerageCents      int64
		missingBalanceAccountIDs []string
		unitemizedAccountIDs     []string
		unitemizedBalances       = map[string]USD{}
		brokerageValueCents      = map[string]int64{}
		allSymbols               = map[string]bool{}
	)

	err = scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
		revisions, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}
		d, found := valuationAsOf(revisions, asOf)
		if !found {
			if !current.Account.Archived && current.Account.AsOf == "" {
				missingBalanceAccountIDs = append(missingBalanceAccountIDs, current.Account.ID)
			}
			return nil
		}
		if d.Account.Archived {
			return nil
		}
		balance, known := d.Account.Balance.Value()
		if !known {
			missingBalanceAccountIDs = append(missingBalanceAccountIDs, d.Account.ID)
			return nil
		}
		knownBrokerageCents, err = checkedAdd64(knownBrokerageCents, balance.Cents())
		if err != nil {
			return err
		}
		if balance.Cents() > 0 && d.HoldingsStatus == "unitemized" {
			unitemizedAccountIDs = append(unitemizedAccountIDs, d.Account.ID)
			unitemizedBalances[d.Account.ID] = balance
		}
		for _, holding := range d.Account.Holdings {
			sym := normalizeConcentrationSymbol(holding.Symbol)
			if sym == "" {
				continue
			}
			brokerageValueCents[sym], err = checkedAdd64(brokerageValueCents[sym], holding.Value.Cents())
			if err != nil {
				return err
			}
			allSymbols[sym] = true
		}
		return nil
	})
	if err != nil {
		return ConcentrationDiagnostic{}, nil, err
	}

	slices.Sort(missingBalanceAccountIDs)
	slices.Sort(unitemizedAccountIDs)

	sq := storage.AsOfQuery{EffectiveDate: asOf}
	grantRecords, err := equityGrantsAsOfTx(tx, sq, nil, EquityGrantFilter{})
	if err != nil {
		return ConcentrationDiagnostic{}, nil, err
	}
	quoteObs, err := quotesAsOfTx(tx, sq, nil, nil)
	if err != nil {
		return ConcentrationDiagnostic{}, nil, err
	}
	storedQuotes := make(map[string]UnitPrice, len(quoteObs))
	for _, obs := range quoteObs {
		sym := normalizeConcentrationSymbol(obs.Symbol)
		if sym != "" {
			storedQuotes[sym] = obs.Price
		}
	}

	var (
		grantValueCents            = map[string]int64{}
		totalGrantCents            int64
		settledGrantSharesExcluded ShareQuantity
		missingQuotesSet           = map[string]bool{}
	)

	for _, rec := range grantRecords {
		g := rec.Grant
		if g.Archived || g.GrantDate > asOf {
			continue
		}
		sym := normalizeConcentrationSymbol(g.Symbol)
		if sym == "" {
			continue
		}
		switch g.Kind {
		case "rsu":
			employerSymbols[sym] = true
			var unvestedShares ShareQuantity
			for _, tr := range g.VestingSchedule {
				if tr.VestDate <= asOf {
					settledGrantSharesExcluded, err = addShareQuantities(settledGrantSharesExcluded, tr.Shares)
					if err != nil {
						return ConcentrationDiagnostic{}, nil, err
					}
				} else {
					unvestedShares, err = addShareQuantities(unvestedShares, tr.Shares)
					if err != nil {
						return ConcentrationDiagnostic{}, nil, err
					}
				}
			}
			if !unvestedShares.isValidPositive() {
				continue
			}
			price, ok := resolveConcentrationUnitPrice(sym, canon.SymbolPrices, storedQuotes)
			if !ok {
				missingQuotesSet[sym] = true
				continue
			}
			valCents, err := shareRatTimesPriceCents(unvestedShares, price)
			if err != nil {
				return ConcentrationDiagnostic{}, nil, err
			}
			grantValueCents[sym], err = checkedAdd64(grantValueCents[sym], valCents)
			if err != nil {
				return ConcentrationDiagnostic{}, nil, err
			}
			totalGrantCents, err = checkedAdd64(totalGrantCents, valCents)
			if err != nil {
				return ConcentrationDiagnostic{}, nil, err
			}
			allSymbols[sym] = true

		case "iso":
			if g.ExpirationDate != "" && g.ExpirationDate < asOf {
				continue
			}
			employerSymbols[sym] = true
			price, ok := resolveConcentrationUnitPrice(sym, canon.SymbolPrices, storedQuotes)
			if !ok {
				missingQuotesSet[sym] = true
				continue
			}
			valCents, err := isoIntrinsicSpreadCents(g.TotalShares, price, *g.StrikePrice)
			if err != nil {
				return ConcentrationDiagnostic{}, nil, err
			}
			grantValueCents[sym], err = checkedAdd64(grantValueCents[sym], valCents)
			if err != nil {
				return ConcentrationDiagnostic{}, nil, err
			}
			totalGrantCents, err = checkedAdd64(totalGrantCents, valCents)
			if err != nil {
				return ConcentrationDiagnostic{}, nil, err
			}
			allSymbols[sym] = true

		case "espp":
			employerSymbols[sym] = true
			if g.PurchaseDate != "" && g.PurchaseDate <= asOf {
				settledGrantSharesExcluded, err = addShareQuantities(settledGrantSharesExcluded, g.TotalShares)
				if err != nil {
					return ConcentrationDiagnostic{}, nil, err
				}
			}
		}
	}

	var missingQuoteSymbols []string
	for sym := range missingQuotesSet {
		missingQuoteSymbols = append(missingQuoteSymbols, sym)
	}
	slices.Sort(missingQuoteSymbols)

	diags := make([]RiskDiagnostic, 0)
	for _, acctID := range missingBalanceAccountIDs {
		diags = append(diags, RiskDiagnostic{
			Domain:     RiskDomainConcentration,
			Severity:   RiskSeverityWarning,
			Code:       "missing_investment_balances",
			SubjectRef: "account:" + acctID,
			Message:    fmt.Sprintf("investment account %q has an unknown balance as of %s", acctID, asOf),
		})
	}
	for _, acctID := range unitemizedAccountIDs {
		diags = append(diags, RiskDiagnostic{
			Domain:     RiskDomainConcentration,
			Severity:   RiskSeverityInfo,
			Code:       "unitemized_investment_accounts",
			SubjectRef: "account:" + acctID,
			Message:    fmt.Sprintf("investment account %q has a known balance (%s) without itemized holdings; concentration may be understated", acctID, unitemizedBalances[acctID].String()),
		})
	}
	for _, sym := range missingQuoteSymbols {
		diags = append(diags, RiskDiagnostic{
			Domain:     RiskDomainConcentration,
			Severity:   RiskSeverityWarning,
			Code:       "missing_equity_grant_quote",
			SubjectRef: "symbol:" + sym,
			Message:    fmt.Sprintf("missing price quote for employer equity symbol %s as of %s", sym, asOf),
		})
	}

	hasMissingBalance := len(missingBalanceAccountIDs) > 0
	hasMissingQuote := len(missingQuoteSymbols) > 0
	denominatorKnown := !hasMissingBalance && !hasMissingQuote

	out := ConcentrationDiagnostic{
		SingleStockThresholdBps:    singleStockThresholdBps,
		EmployerEquityThresholdBps: employerEquityThresholdBps,
		KnownBrokerageAssetsUSD:    USDFromCents(knownBrokerageCents),
		SettledGrantSharesExcluded: settledGrantSharesExcluded,
		UnitemizedAccountIDs:       slices.Clip(unitemizedAccountIDs),
		MissingBalanceAccountIDs:   slices.Clip(missingBalanceAccountIDs),
		MissingQuoteSymbols:        slices.Clip(missingQuoteSymbols),
		Positions:                  []ConcentrationPosition{},
		Diagnostics:                []RiskDiagnostic{},
	}

	if !hasMissingBalance {
		out.TotalBrokerageAssetsUSD = KnownBalance(USDFromCents(knownBrokerageCents))
	}
	if !hasMissingQuote {
		out.TotalEmployerGrantExposureUSD = KnownBalance(USDFromCents(totalGrantCents))
	}

	var denominatorCents int64
	if denominatorKnown {
		denominatorCents, err = checkedAdd64(knownBrokerageCents, totalGrantCents)
		if err != nil {
			return ConcentrationDiagnostic{}, nil, err
		}
		out.TotalPortfolioDenominatorUSD = KnownBalance(USDFromCents(denominatorCents))
	}

	symbols := make([]string, 0, len(allSymbols))
	for sym := range allSymbols {
		if missingQuotesSet[sym] {
			continue
		}
		symbols = append(symbols, sym)
	}
	slices.Sort(symbols)

	positions := make([]ConcentrationPosition, 0, len(symbols))
	for _, sym := range symbols {
		brokCents := brokerageValueCents[sym]
		grCents := grantValueCents[sym]
		combCents, err := checkedAdd64(brokCents, grCents)
		if err != nil {
			return ConcentrationDiagnostic{}, nil, err
		}
		pos := ConcentrationPosition{
			Symbol:            sym,
			BrokerageValueUSD: USDFromCents(brokCents),
			GrantValueUSD:     USDFromCents(grCents),
			CombinedValueUSD:  USDFromCents(combCents),
			IsEmployerEquity:  employerSymbols[sym],
			IsDiversified:     diversifiedSymbols[sym],
		}
		if denominatorKnown && denominatorCents > 0 {
			bps, err := computeRiskBps(combCents, denominatorCents)
			if err != nil {
				return ConcentrationDiagnostic{}, nil, err
			}
			pos.ConcentrationBps = &bps
			if !pos.IsDiversified && bps > singleStockThresholdBps {
				pos.BreachesSingleStockThreshold = true
				diags = append(diags, RiskDiagnostic{
					Domain:     RiskDomainConcentration,
					Severity:   RiskSeverityAction,
					Code:       "single_stock_concentration_breach",
					SubjectRef: "symbol:" + sym,
					Message:    fmt.Sprintf("symbol %s is %d bps of portfolio, exceeding single-stock threshold of %d bps", sym, bps, singleStockThresholdBps),
				})
			}
		}
		positions = append(positions, pos)
	}

	slices.SortFunc(positions, func(a, b ConcentrationPosition) int {
		if c := cmp.Compare(b.CombinedValueUSD.Cents(), a.CombinedValueUSD.Cents()); c != 0 {
			return c
		}
		return cmp.Compare(a.Symbol, b.Symbol)
	})
	out.Positions = positions

	if denominatorKnown {
		var totalEmployerEquityCents int64
		for _, pos := range positions {
			if !pos.IsEmployerEquity {
				continue
			}
			totalEmployerEquityCents, err = checkedAdd64(totalEmployerEquityCents, pos.CombinedValueUSD.Cents())
			if err != nil {
				return ConcentrationDiagnostic{}, nil, err
			}
		}
		out.TotalEmployerEquityUSD = KnownBalance(USDFromCents(totalEmployerEquityCents))
		if denominatorCents > 0 {
			empBps, err := computeRiskBps(totalEmployerEquityCents, denominatorCents)
			if err != nil {
				return ConcentrationDiagnostic{}, nil, err
			}
			out.EmployerEquityConcentrationBps = &empBps
			if empBps > employerEquityThresholdBps {
				out.BreachesEmployerEquityThreshold = true
				diags = append(diags, RiskDiagnostic{
					Domain:     RiskDomainConcentration,
					Severity:   RiskSeverityAction,
					Code:       "employer_equity_concentration_breach",
					SubjectRef: "employer_equity",
					Message:    fmt.Sprintf("employer equity exposure is %d bps of portfolio, exceeding threshold of %d bps", empBps, employerEquityThresholdBps),
				})
			}
		}
	}

	switch {
	case hasMissingBalance || hasMissingQuote:
		out.Status = RiskStatusIncomplete
	case denominatorCents == 0:
		out.Status = RiskStatusNotApplicable
	default:
		out.Status = RiskStatusReady
	}

	sortRiskDiagnostics(diags)
	out.Diagnostics = slices.Clone(diags)
	if out.Diagnostics == nil {
		out.Diagnostics = []RiskDiagnostic{}
	}
	return out, diags, nil
}

func normalizeConcentrationSymbol(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if sym, err := quotes.NormalizeSymbol(trimmed); err == nil {
		return sym
	}
	return strings.ToUpper(trimmed)
}

func resolveConcentrationUnitPrice(sym string, overrides, stored map[string]UnitPrice) (UnitPrice, bool) {
	if p, ok := overrides[sym]; ok {
		return p, true
	}
	if p, ok := stored[sym]; ok {
		return p, true
	}
	return UnitPrice{}, false
}

func shareQuantityRat(q ShareQuantity) *big.Rat {
	return new(big.Rat).SetFrac(q.units(), big.NewInt(sharesPerUnit))
}

func roundDollarsRatToCents(dollars *big.Rat) (int64, error) {
	centsRat := new(big.Rat).Mul(dollars, big.NewRat(100, 1))
	return roundHalfAwayFromZero(centsRat.Num(), centsRat.Denom())
}

func shareRatTimesPriceCents(shares ShareQuantity, price UnitPrice) (int64, error) {
	priceRat, err := unitPriceRat(price)
	if err != nil {
		return 0, err
	}
	dollars := new(big.Rat).Mul(shareQuantityRat(shares), priceRat)
	return roundDollarsRatToCents(dollars)
}

func isoIntrinsicSpreadCents(shares ShareQuantity, price, strikePrice UnitPrice) (int64, error) {
	priceRat, err := unitPriceRat(price)
	if err != nil {
		return 0, err
	}
	strikeRat, err := unitPriceRat(strikePrice)
	if err != nil {
		return 0, err
	}
	spread := new(big.Rat).Sub(priceRat, strikeRat)
	if spread.Sign() <= 0 {
		return 0, nil
	}
	dollars := new(big.Rat).Mul(shareQuantityRat(shares), spread)
	return roundDollarsRatToCents(dollars)
}
