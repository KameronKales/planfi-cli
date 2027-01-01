package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

type balanceSheetAccountKey struct {
	Sleeve string
	Source string
	ID     string
}

func balanceSheetAccountEqual(a, b MonthlyCloseBalanceSheetAccount) bool {
	if a.Sleeve != b.Sleeve || a.Source != b.Source || a.ID != b.ID ||
		a.Date != b.Date || a.MissingReason != b.MissingReason {
		return false
	}
	av, aKnown := a.Value.Value()
	bv, bKnown := b.Value.Value()
	if aKnown != bKnown {
		return false
	}
	if aKnown && av.Cents() != bv.Cents() {
		return false
	}
	if (a.Native == nil) != (b.Native == nil) {
		return false
	}
	if a.Native != nil && *a.Native != *b.Native {
		return false
	}
	return true
}

// computeGrossBalanceSheetDelta computes the exact-cent gross unsigned
// balance-sheet delta Σ |post_a - pre_a| comparing accounts by
// (Sleeve, Source, ID) across preBS and postBS (ADR-0007 INV-0007-08).
//
// Identical accounts contribute $0.00. Any changed, added, or removed account
// whose pre or post Value is unknown returns unknown (Balance{}) and NEVER
// coerces unknown to $0.00. Intermediate summation uses math/big.Int and fails
// closed to unknown if the gross sum exceeds int64 cents.
func computeGrossBalanceSheetDelta(preBS, postBS MonthlyCloseBalanceSheet) Balance {
	preByKey := make(map[balanceSheetAccountKey]MonthlyCloseBalanceSheetAccount, len(preBS.Accounts))
	for _, acct := range preBS.Accounts {
		k := balanceSheetAccountKey{Sleeve: acct.Sleeve, Source: acct.Source, ID: acct.ID}
		if _, dup := preByKey[k]; dup {
			return Balance{}
		}
		preByKey[k] = acct
	}
	postByKey := make(map[balanceSheetAccountKey]MonthlyCloseBalanceSheetAccount, len(postBS.Accounts))
	for _, acct := range postBS.Accounts {
		k := balanceSheetAccountKey{Sleeve: acct.Sleeve, Source: acct.Source, ID: acct.ID}
		if _, dup := postByKey[k]; dup {
			return Balance{}
		}
		postByKey[k] = acct
	}

	keys := make([]balanceSheetAccountKey, 0, len(preByKey)+len(postByKey))
	for k := range preByKey {
		keys = append(keys, k)
	}
	for k := range postByKey {
		if _, exists := preByKey[k]; !exists {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b balanceSheetAccountKey) int {
		if c := strings.Compare(a.Sleeve, b.Sleeve); c != 0 {
			return c
		}
		if c := strings.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})

	total := new(big.Int)
	diff := new(big.Int)
	for _, k := range keys {
		preAcct, inPre := preByKey[k]
		postAcct, inPost := postByKey[k]
		switch {
		case inPre && inPost:
			if balanceSheetAccountEqual(preAcct, postAcct) {
				continue
			}
			preVal, preKnown := preAcct.Value.Value()
			postVal, postKnown := postAcct.Value.Value()
			if !preKnown || !postKnown {
				return Balance{}
			}
			diff.Sub(big.NewInt(postVal.Cents()), big.NewInt(preVal.Cents()))
			diff.Abs(diff)
			total.Add(total, diff)
		case inPost:
			postVal, postKnown := postAcct.Value.Value()
			if !postKnown {
				return Balance{}
			}
			diff.SetInt64(postVal.Cents())
			diff.Abs(diff)
			total.Add(total, diff)
		case inPre:
			preVal, preKnown := preAcct.Value.Value()
			if !preKnown {
				return Balance{}
			}
			diff.SetInt64(preVal.Cents())
			diff.Abs(diff)
			total.Add(total, diff)
		}
	}

	if !total.IsInt64() {
		return Balance{}
	}
	return KnownBalance(USDFromCents(total.Int64()))
}

// heldPositionQuoteState aggregates non-archived held quantities by normalized
// security symbol. If any non-archived holding for a symbol has positive value
// without a tracked share lot, unquantified[sym] is true so quote materiality
// fails closed with unknown rather than understating impact.
type heldPositionQuoteState struct {
	sharesBySymbol map[string]*big.Rat
	unquantified   map[string]bool
}

func collectNonArchivedHeldPositionsTx(tx household.Reader) (heldPositionQuoteState, error) {
	if tx == nil {
		return heldPositionQuoteState{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	state := heldPositionQuoteState{
		sharesBySymbol: make(map[string]*big.Rat),
		unquantified:   make(map[string]bool),
	}
	err := scanInvestmentAccounts(tx, func(detail InvestmentAccountDetail) error {
		if detail.Account.Archived {
			return nil
		}
		for _, holding := range detail.Account.Holdings {
			if holding.AssetClass == RebalancingHoldingsAssetClassKindCash {
				continue
			}
			trimmed := strings.TrimSpace(holding.Symbol)
			if trimmed == "" {
				continue
			}
			sym, err := quotes.NormalizeSymbol(trimmed)
			if err != nil {
				sym = strings.ToUpper(trimmed)
			}
			if holding.Lot != nil {
				qty := holding.Lot.Quantity()
				if qty.cmp(ShareQuantity{}) <= 0 {
					continue
				}
				qRat := shareQuantityRat(qty)
				if existing, ok := state.sharesBySymbol[sym]; ok {
					existing.Add(existing, qRat)
				} else {
					state.sharesBySymbol[sym] = qRat
				}
				continue
			}
			// Positive statement-only holding without a share lot cannot be
			// mark-to-market priced from unit quotes alone -> fail closed.
			if holding.Value.Cents() > 0 {
				state.unquantified[sym] = true
			}
		}
		return nil
	})
	if err != nil {
		return heldPositionQuoteState{}, err
	}
	return state, nil
}

func readPriorDatedQuotesTx(tx household.Reader, symbols []string) (map[string]UnitPrice, error) {
	out := make(map[string]UnitPrice, len(symbols))
	for _, sym := range symbols {
		raw, err := tx.Get(storage.K("quote", sym))
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				continue
			}
			return nil, err
		}
		var item storage.Quote
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		if item.AsOf == nil || item.Price <= 0 {
			continue
		}
		price, err := ParseUnitPrice(strconv.FormatFloat(item.Price, 'f', -1, 64))
		if err != nil {
			return nil, err
		}
		out[sym] = price
	}
	return out, nil
}

// roundHeldValueCentsHalfEven computes round_half_even(quantity * price * 100)
// in exact rational arithmetic using math/big.Rat.
func roundHeldValueCentsHalfEven(quantity *big.Rat, price UnitPrice) (int64, error) {
	if quantity == nil || quantity.Sign() == 0 {
		return 0, nil
	}
	priceRat, err := unitPriceRat(price)
	if err != nil {
		return 0, err
	}
	centsRat := new(big.Rat).Mul(quantity, priceRat)
	centsRat.Mul(centsRat, big.NewRat(100, 1))
	return roundRatHalfToEven(centsRat)
}

// computeHeldPositionQuoteDelta computes the exact-cent gross mark-to-market
// quote delta Σ_S |round_half_even(Q_S * P_new) - round_half_even(Q_S * P_old)|
// via math/big.Rat over non-archived holdings/lots (ADR-0007 INV-0007-08).
//
// Semantics:
//   - Q_S == 0 (unheld or only in archived accounts) -> $0.00 (even if no prior quote exists).
//   - Q_S > 0 with no prior quote -> unknown (Balance{}), never $0.00.
//   - Positive held security without tracked share lot -> unknown (Balance{}).
//   - Any negative/non-positive price or int64 overflow -> unknown (Balance{}).
func computeHeldPositionQuoteDelta(
	held heldPositionQuoteState,
	priorQuotes map[string]UnitPrice,
	newQuotes []QuoteObservation,
) Balance {
	if len(newQuotes) == 0 {
		return KnownBalance(USDFromCents(0))
	}

	// Deduplicate / normalize requested symbols in deterministic symbol order.
	newBySymbol := make(map[string]UnitPrice, len(newQuotes))
	symbols := make([]string, 0, len(newQuotes))
	for _, obs := range newQuotes {
		sym, err := quotes.NormalizeSymbol(obs.Symbol)
		if err != nil {
			return Balance{}
		}
		if _, dup := newBySymbol[sym]; dup {
			return Balance{}
		}
		newBySymbol[sym] = obs.Price
		symbols = append(symbols, sym)
	}
	slices.Sort(symbols)

	total := new(big.Int)
	diff := new(big.Int)
	for _, sym := range symbols {
		if held.unquantified[sym] {
			return Balance{}
		}
		qty, ok := held.sharesBySymbol[sym]
		if !ok || qty == nil || qty.Sign() == 0 {
			// Unheld security (Q == 0) contributes $0.00.
			continue
		}
		if qty.Sign() < 0 {
			return Balance{}
		}
		oldPrice, hasPrior := priorQuotes[sym]
		if !hasPrior {
			// Held security with no prior quote fails closed to unknown.
			return Balance{}
		}
		newPrice := newBySymbol[sym]
		oldCents, err := roundHeldValueCentsHalfEven(qty, oldPrice)
		if err != nil {
			return Balance{}
		}
		newCents, err := roundHeldValueCentsHalfEven(qty, newPrice)
		if err != nil {
			return Balance{}
		}
		diff.Sub(big.NewInt(newCents), big.NewInt(oldCents))
		diff.Abs(diff)
		total.Add(total, diff)
	}

	if !total.IsInt64() {
		return Balance{}
	}
	return KnownBalance(USDFromCents(total.Int64()))
}

// computeQuoteUpdateMaterialityTx reads non-archived held quantities and prior
// dated quotes inside an existing transaction (before SaveQuotes writes) and
// computes the exact-cent gross mark-to-market delta for newQuotes.
func computeQuoteUpdateMaterialityTx(tx household.Reader, newQuotes []QuoteObservation) (Balance, error) {
	if tx == nil {
		return Balance{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	held, err := collectNonArchivedHeldPositionsTx(tx)
	if err != nil {
		return Balance{}, err
	}
	symbols := make([]string, 0, len(newQuotes))
	for _, obs := range newQuotes {
		sym, normErr := quotes.NormalizeSymbol(obs.Symbol)
		if normErr != nil {
			return Balance{}, nil
		}
		symbols = append(symbols, sym)
	}
	prior, err := readPriorDatedQuotesTx(tx, symbols)
	if err != nil {
		return Balance{}, err
	}
	return computeHeldPositionQuoteDelta(held, prior, newQuotes), nil
}

// sumStandingAuthCumulativeUsageTx sums exact-cent unsigned absImpact in
// math/big.Int across all immutable StandingAuthorizationUsage receipts
// matching the isolated (grantId, operationClass, periodKey) bucket across ALL
// grant revisions 1..R (ADR-0007 INV-0007-04).
//
// When excludeIdempotencyKey is non-empty, any receipt matching that
// idempotencyKey is excluded so idempotent retries never double-count.
func sumStandingAuthCumulativeUsageTx(
	tx household.Reader,
	grantID string,
	opClass StandingAuthorizationClass,
	periodKey string,
	excludeIdempotencyKey string,
) (*big.Int, error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateStandingAuthGrantID(grantID); err != nil {
		return nil, contractjson.At("grantId", err)
	}
	if !opClass.IsValid() {
		return nil, contractjson.At("operationClass", errors.New("unknown standing authorization operation class"))
	}
	if err := validateStandingAuthPeriodKey(periodKey); err != nil {
		return nil, contractjson.At("periodKey", err)
	}
	usages, err := listStandingAuthUsagesTx(tx, grantID, opClass, periodKey)
	if err != nil {
		return nil, err
	}
	total := new(big.Int)
	for _, env := range usages {
		if excludeIdempotencyKey != "" && env.Payload.IdempotencyKey == excludeIdempotencyKey {
			continue
		}
		if env.Payload.AbsImpact.Cents() < 0 {
			return nil, fmt.Errorf("stored standing authorization usage %q has negative absImpact", env.Payload.ID)
		}
		total.Add(total, big.NewInt(env.Payload.AbsImpact.Cents()))
	}
	return total, nil
}
