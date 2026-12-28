package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

// TaxLossHarvestingExternalPurchase describes a caller-supplied security
// purchase in an external or unmodeled account (such as a spouse's account or
// an outside IRA) checked within the inclusive 30-day lookback window
// [asOf - 30 days, asOf].
type TaxLossHarvestingExternalPurchase struct {
	AccountID   string   `json:"accountId"`
	AccountKind string   `json:"accountKind"`
	Owners      []string `json:"owners"`
	Symbol      string   `json:"symbol"`
	Date        string   `json:"date"`
	EventID     string   `json:"eventId,omitempty"`
}

func (p *TaxLossHarvestingExternalPurchase) UnmarshalJSON(raw []byte) error {
	type wire struct {
		AccountID   string   `json:"accountId"`
		AccountKind string   `json:"accountKind"`
		Owners      []string `json:"owners"`
		Symbol      string   `json:"symbol"`
		Date        string   `json:"date"`
		EventID     *string  `json:"eventId,omitempty"`
	}
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	if w.EventID != nil && !inventoryLabel(*w.EventID) {
		return contractjson.At("eventId", errors.New("supply a nonempty eventId without surrounding whitespace or control characters"))
	}
	*p = TaxLossHarvestingExternalPurchase{
		AccountID:   w.AccountID,
		AccountKind: w.AccountKind,
		Owners:      w.Owners,
		Symbol:      w.Symbol,
		Date:        w.Date,
	}
	if w.EventID != nil {
		p.EventID = *w.EventID
	}
	return nil
}

// ScreenTaxLossHarvestingRequest names the proposed sale date and inclusive
// household observation cutoff for a read-only tax-loss harvesting screen,
// along with optional external-account purchases and caller-declared
// substantially identical symbol groups.
type ScreenTaxLossHarvestingRequest struct {
	AsOf                   string                              `json:"asOf"`
	ExternalPurchases      []TaxLossHarvestingExternalPurchase `json:"externalPurchases,omitempty"`
	EquivalentSymbolGroups [][]string                          `json:"equivalentSymbolGroups,omitempty"`
}

func (q *ScreenTaxLossHarvestingRequest) UnmarshalJSON(raw []byte) error {
	type wire ScreenTaxLossHarvestingRequest
	return contractjson.Object(raw, (*wire)(q))
}

// ScreenTaxLossHarvestingResult reports open taxable US-equity lots showing a
// gross loss at a same-day saved quote, along with saved 30-day lookback
// same-symbol purchase flags and valuation or purchase-coverage diagnostics.
type ScreenTaxLossHarvestingResult struct {
	AsOf                 string                        `json:"asOf"`
	LookbackFrom         string                        `json:"lookbackFrom"`
	ForwardWindowThrough string                        `json:"forwardWindowThrough"`
	ValuationStatus      string                        `json:"valuationStatus"`
	GrossLoss            Balance                       `json:"grossLoss"`
	PurchaseCoverage     string                        `json:"purchaseCoverage"`
	Candidates           []TaxLossHarvestingCandidate  `json:"candidates"`
	Issues               []TaxLossHarvestingDiagnostic `json:"issues"`
}

// TaxLossHarvestingCandidate represents an independent hypothetical full sale
// of one open tracked taxable US-equity lot with zero sale fees.
type TaxLossHarvestingCandidate struct {
	AccountID          string                      `json:"accountId"`
	StatementAsOf      string                      `json:"statementAsOf"`
	LotID              string                      `json:"lotId"`
	Symbol             string                      `json:"symbol"`
	Acquired           string                      `json:"acquired"`
	Shares             ShareQuantity               `json:"shares"`
	Term               string                      `json:"term"`
	Quote              QuoteObservation            `json:"quote"`
	CostBasis          USD                         `json:"costBasis"`
	MarketValue        USD                         `json:"marketValue"`
	UnrealizedGainLoss USD                         `json:"unrealizedGainLoss"`
	LookbackClearsOn   string                      `json:"lookbackClearsOn,omitempty"`
	Conflicts          []TaxLossHarvestingConflict `json:"conflicts"`
}

// TaxLossHarvestingConflict identifies a matching purchase within the
// inclusive 30-day lookback window [asOf - 30 days, asOf].
type TaxLossHarvestingConflict struct {
	AccountID          string `json:"accountId"`
	AccountKind        string `json:"accountKind"`
	Date               string `json:"date"`
	Source             string `json:"source"`
	PotentialTreatment string `json:"potentialTreatment"`
	EventID            string `json:"eventId,omitempty"`
	Symbol             string `json:"symbol,omitempty"`
}

// TaxLossHarvestingDiagnostic reports a valuation or purchase-coverage gap.
type TaxLossHarvestingDiagnostic struct {
	Scope     string     `json:"scope"`
	Code      string     `json:"code"`
	AccountID string     `json:"accountId,omitempty"`
	LotID     string     `json:"lotId,omitempty"`
	Symbol    string     `json:"symbol,omitempty"`
	QuoteAsOf *time.Time `json:"quoteAsOf,omitempty"`
}

type tlhLotRef struct {
	accountID string
	lotID     string
}

type tlhTransferEdge struct {
	src            tlhLotRef
	remainedInFrom bool
}

type tlhAccountSnapshot struct {
	id         string
	history    []InvestmentAccountDetail
	snap       InvestmentAccountDetail
	hasSnap    bool
	hasUndated bool
	undated    InvestmentAccountDetail
}

type tlhPurchaseEvent struct {
	accountID   string
	accountKind string
	owners      []string
	symbol      string
	date        string
	source      string // "buy" | "drip" | "lot" | "reported_date" | "external"
	eventID     string
	origin      *tlhLotRef
	inputIndex  int
}

type tlhScreenOptions struct {
	externalEvents []tlhPurchaseEvent
	equivalentMap  map[string]int
	hasExternal    bool
	hasEquivalents bool
}

type tlhCandidateWork struct {
	candidate TaxLossHarvestingCandidate
	owners    []string
}

type tlhDiagnosticKey struct {
	scope     string
	code      string
	accountID string
	lotID     string
	symbol    string
	quoteAsOf int64
	hasQuote  bool
}

type tlhDiagnosticSet struct {
	seen  map[tlhDiagnosticKey]bool
	items []TaxLossHarvestingDiagnostic
}

func newTLHDiagnosticSet() *tlhDiagnosticSet {
	return &tlhDiagnosticSet{
		seen:  map[tlhDiagnosticKey]bool{},
		items: []TaxLossHarvestingDiagnostic{},
	}
}

func (s *tlhDiagnosticSet) add(d TaxLossHarvestingDiagnostic) {
	k := tlhDiagnosticKey{
		scope:     d.Scope,
		code:      d.Code,
		accountID: d.AccountID,
		lotID:     d.LotID,
		symbol:    d.Symbol,
	}
	if d.QuoteAsOf != nil {
		utc := d.QuoteAsOf.UTC()
		d.QuoteAsOf = &utc
		k.hasQuote = true
		k.quoteAsOf = utc.UnixNano()
	}
	if s.seen[k] {
		return
	}
	s.seen[k] = true
	s.items = append(s.items, d)
}

func screenAsOfDates(asOf string) (lookbackFrom, forwardThrough string, err error) {
	if len(asOf) != len(time.DateOnly) {
		return "", "", contractjson.At("asOf", errors.New("supply the sale date as YYYY-MM-DD"))
	}
	d, err := time.Parse(time.DateOnly, asOf)
	if err != nil || d.Format(time.DateOnly) != asOf || d.Year() < 1 || d.Year() > 9999 {
		return "", "", contractjson.At("asOf", errors.New("supply the sale date as YYYY-MM-DD"))
	}
	lb := d.AddDate(0, 0, -30)
	fw := d.AddDate(0, 0, 30)
	afterFw := d.AddDate(0, 0, 31)
	if lb.Year() < 1 || lb.Year() > 9999 || fw.Year() < 1 || fw.Year() > 9999 || afterFw.Year() < 1 || afterFw.Year() > 9999 {
		return "", "", contractjson.At("asOf", errors.New("sale date and derived 30-day window dates must be representable in YYYY-MM-DD"))
	}
	return lb.Format(time.DateOnly), fw.Format(time.DateOnly), nil
}

func normalizeScreenSymbol(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if sym, err := quotes.NormalizeSymbol(trimmed); err == nil {
		return sym
	}
	return strings.ToUpper(trimmed)
}

func validISODate(raw string) bool {
	if len(raw) != len(time.DateOnly) {
		return false
	}
	d, err := time.Parse(time.DateOnly, raw)
	return err == nil && d.Format(time.DateOnly) == raw && d.Year() >= 1 && d.Year() <= 9999
}

func parseScreenTLHOptions(q ScreenTaxLossHarvestingRequest) (tlhScreenOptions, error) {
	var opts tlhScreenOptions
	if len(q.ExternalPurchases) > 0 {
		opts.hasExternal = true
		opts.externalEvents = make([]tlhPurchaseEvent, 0, len(q.ExternalPurchases))
		for i, p := range q.ExternalPurchases {
			idx := strconv.Itoa(i)
			if !inventoryLabel(p.AccountID) {
				return tlhScreenOptions{}, contractjson.At("externalPurchases", contractjson.At(idx, contractjson.At("accountId", errors.New("supply a nonempty label without surrounding whitespace or control characters"))))
			}
			if !investmentKind(p.AccountKind) {
				return tlhScreenOptions{}, contractjson.At("externalPurchases", contractjson.At(idx, contractjson.At("accountKind", errors.New("use 401k, 403b, 457b, traditional-ira, roth-ira, hsa, 529, brokerage or other"))))
			}
			if len(p.Owners) == 0 {
				return tlhScreenOptions{}, contractjson.At("externalPurchases", contractjson.At(idx, contractjson.At("owners", errors.New("supply at least one owner"))))
			}
			if len(p.Owners) > 1 && p.AccountKind != "brokerage" && p.AccountKind != "other" {
				return tlhScreenOptions{}, contractjson.At("externalPurchases", contractjson.At(idx, contractjson.At("owners", errors.New("supply one owner for this individual account type"))))
			}
			for j, owner := range p.Owners {
				if !inventoryLabel(owner) {
					return tlhScreenOptions{}, contractjson.At("externalPurchases", contractjson.At(idx, contractjson.At("owners", contractjson.At(strconv.Itoa(j), errors.New("supply a nonempty owner name without surrounding whitespace or control characters")))))
				}
				if slices.ContainsFunc(p.Owners[:j], func(o string) bool { return strings.EqualFold(owner, o) }) {
					return tlhScreenOptions{}, contractjson.At("externalPurchases", contractjson.At(idx, contractjson.At("owners", contractjson.At(strconv.Itoa(j), errors.New("duplicate owner name")))))
				}
			}
			sym, err := quotes.NormalizeSymbol(p.Symbol)
			if err != nil {
				return tlhScreenOptions{}, contractjson.At("externalPurchases", contractjson.At(idx, contractjson.At("symbol", err)))
			}
			if !validISODate(p.Date) {
				return tlhScreenOptions{}, contractjson.At("externalPurchases", contractjson.At(idx, contractjson.At("date", errors.New("supply the purchase date as YYYY-MM-DD"))))
			}
			if p.EventID != "" && !inventoryLabel(p.EventID) {
				return tlhScreenOptions{}, contractjson.At("externalPurchases", contractjson.At(idx, contractjson.At("eventId", errors.New("supply a nonempty eventId without surrounding whitespace or control characters"))))
			}
			opts.externalEvents = append(opts.externalEvents, tlhPurchaseEvent{
				accountID:   p.AccountID,
				accountKind: p.AccountKind,
				owners:      slices.Clone(p.Owners),
				symbol:      sym,
				date:        p.Date,
				source:      "external",
				eventID:     p.EventID,
				inputIndex:  i,
			})
		}
	}
	if len(q.EquivalentSymbolGroups) > 0 {
		opts.hasEquivalents = true
		opts.equivalentMap = map[string]int{}
		for i, group := range q.EquivalentSymbolGroups {
			gIdx := strconv.Itoa(i)
			if len(group) < 2 {
				return tlhScreenOptions{}, contractjson.At("equivalentSymbolGroups", contractjson.At(gIdx, errors.New("supply at least two distinct symbols per equivalent symbol group")))
			}
			seenInGroup := make(map[string]bool, len(group))
			for j, rawSym := range group {
				sIdx := strconv.Itoa(j)
				sym, err := quotes.NormalizeSymbol(rawSym)
				if err != nil {
					return tlhScreenOptions{}, contractjson.At("equivalentSymbolGroups", contractjson.At(gIdx, contractjson.At(sIdx, err)))
				}
				if seenInGroup[sym] {
					return tlhScreenOptions{}, contractjson.At("equivalentSymbolGroups", contractjson.At(gIdx, contractjson.At(sIdx, errors.New("duplicate symbol in equivalent symbol group"))))
				}
				if _, exists := opts.equivalentMap[sym]; exists {
					return tlhScreenOptions{}, contractjson.At("equivalentSymbolGroups", contractjson.At(gIdx, contractjson.At(sIdx, errors.New("symbol already appears in another equivalent symbol group; combine equivalent symbols into one group"))))
				}
				seenInGroup[sym] = true
				opts.equivalentMap[sym] = i
			}
		}
	}
	return opts, nil
}

func symbolsEquivalent(a, b string, eqMap map[string]int) bool {
	if a == b {
		return true
	}
	if len(eqMap) == 0 {
		return false
	}
	ga, okA := eqMap[a]
	gb, okB := eqMap[b]
	return okA && okB && ga == gb
}

func tlhPurchaseCoverage(opts tlhScreenOptions) string {
	switch {
	case opts.hasExternal && opts.hasEquivalents:
		return "saved_and_external_with_equivalent_groups"
	case opts.hasExternal:
		return "saved_and_external_same_symbol"
	case opts.hasEquivalents:
		return "saved_with_equivalent_groups"
	default:
		return "saved_same_symbol_only"
	}
}

func inDateWindow(date, from, through string) bool {
	return date != "" && date >= from && date <= through
}

func shareValueAtUnitPrice(q ShareQuantity, price UnitPrice) (USD, error) {
	raw := price.String()
	if strings.HasPrefix(raw, "-") {
		return USD{}, errors.New("quote price must be positive")
	}
	whole, frac, _ := strings.Cut(raw, ".")
	digits := whole + frac
	priceInt, ok := new(big.Int).SetString(digits, 10)
	if !ok || priceInt.Sign() <= 0 {
		return USD{}, errors.New("quote price must be positive")
	}
	num := new(big.Int).Mul(q.units(), priceInt)
	num.Mul(num, big.NewInt(100))
	den := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(6+len(frac))), nil)
	cents := roundRatio(num, den)
	if !cents.IsInt64() {
		return USD{}, errors.New("market value exceeds supported USD range")
	}
	return USDFromCents(cents.Int64()), nil
}

func readDatedQuotes(ctx context.Context, tx household.Reader) (map[string]QuoteObservation, error) {
	records, err := storage.Scan(tx, "quote")
	if err != nil {
		return nil, err
	}
	out := make(map[string]QuoteObservation, len(records))
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var item storage.Quote
		if err := json.Unmarshal(record.Value, &item); err != nil {
			return nil, err
		}
		if item.AsOf == nil {
			continue
		}
		stamp, err := time.Parse(time.RFC3339Nano, *item.AsOf)
		if err != nil {
			return nil, err
		}
		price, err := ParseUnitPrice(strconv.FormatFloat(item.Price, 'f', -1, 64))
		if err != nil {
			return nil, err
		}
		symbol := normalizeScreenSymbol(record.Parts[0])
		out[symbol] = QuoteObservation{
			Symbol: symbol,
			Price:  price,
			AsOf:   stamp.UTC(),
			Source: item.Source,
		}
	}
	return out, nil
}

func isOutOfScopeForTaxableLotValuation(h InvestmentHolding) bool {
	if settledUSD(h) {
		return true
	}
	switch h.AssetClass {
	case "intl_equity", "bonds", "reit":
		return true
	}
	return false
}

func sameSingleOwner(a, b []string) bool {
	return len(a) == 1 && len(b) == 1 && strings.EqualFold(a[0], b[0])
}

func classifyWashTreatment(candOwners, evOwners []string, accountKind string, ambiguous bool) string {
	if ambiguous || !sameSingleOwner(candOwners, evOwners) {
		return "review_required"
	}
	switch accountKind {
	case "brokerage":
		return "taxable_deferral"
	case "traditional-ira", "roth-ira":
		return "ira_permanent_disallowance"
	default:
		return "review_required"
	}
}

// ScreenTaxLossHarvesting inspects all active taxable brokerage accounts in a
// single read transaction for open tracked US-equity lots with an unrealized
// gross loss at a same-day saved quote, and flags matching purchases across
// saved household accounts and optional external purchases within the inclusive
// 30-day lookback window.
func (h *Household) ScreenTaxLossHarvesting(ctx context.Context, q ScreenTaxLossHarvestingRequest) (ScreenTaxLossHarvestingResult, error) {
	lookbackFrom, forwardThrough, err := screenAsOfDates(q.AsOf)
	if err != nil {
		return ScreenTaxLossHarvestingResult{}, err
	}
	opts, err := parseScreenTLHOptions(q)
	if err != nil {
		return ScreenTaxLossHarvestingResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (ScreenTaxLossHarvestingResult, error) {
		return screenTaxLossHarvestingTx(ctx, tx, q.AsOf, lookbackFrom, forwardThrough, opts)
	})
}

func screenTaxLossHarvestingTx(ctx context.Context, tx household.Reader, asOf, lookbackFrom, forwardThrough string, opts tlhScreenOptions) (ScreenTaxLossHarvestingResult, error) {
	if err := ctx.Err(); err != nil {
		return ScreenTaxLossHarvestingResult{}, err
	}
	quotesBySymbol, err := readDatedQuotes(ctx, tx)
	if err != nil {
		return ScreenTaxLossHarvestingResult{}, err
	}
	accounts, err := readTLHAccountSnapshots(ctx, tx, asOf)
	if err != nil {
		return ScreenTaxLossHarvestingResult{}, err
	}
	if len(opts.externalEvents) > 0 {
		savedIdentities := collectSavedTLHTradeIdentities(accounts, asOf)
		for _, ev := range opts.externalEvents {
			if ev.eventID == "" {
				continue
			}
			if savedIdentities[tlhLotRef{accountID: ev.accountID, lotID: ev.eventID}] {
				return ScreenTaxLossHarvestingResult{}, contractjson.At(
					"externalPurchases",
					contractjson.At(
						strconv.Itoa(ev.inputIndex),
						contractjson.At("eventId", errors.New("external purchase repeats a saved household trade or lot identity")),
					),
				)
			}
		}
	}
	resolveOrigin := buildTLHOriginResolver(accounts, asOf)

	diags := newTLHDiagnosticSet()
	var candidates []tlhCandidateWork
	var totalLoss USD

	// Evaluate active accounts for valuation diagnostics, purchase-coverage diagnostics, and candidate lots.
	for _, acct := range accounts {
		if err := ctx.Err(); err != nil {
			return ScreenTaxLossHarvestingResult{}, err
		}
		if !acct.hasSnap {
			if acct.hasUndated && !acct.undated.Account.Archived {
				if acct.undated.Account.Kind == "brokerage" {
					diags.add(TaxLossHarvestingDiagnostic{Scope: "valuation", Code: "undated_account", AccountID: acct.id})
				}
				diags.add(TaxLossHarvestingDiagnostic{Scope: "purchases", Code: "undated_account", AccountID: acct.id})
			}
			continue
		}
		a := acct.snap.Account
		if a.Archived {
			continue
		}
		isBrokerage := a.Kind == "brokerage"
		if a.AsOf < asOf {
			if isBrokerage {
				diags.add(TaxLossHarvestingDiagnostic{Scope: "valuation", Code: "older_statement", AccountID: acct.id})
			}
			diags.add(TaxLossHarvestingDiagnostic{Scope: "purchases", Code: "older_statement", AccountID: acct.id})
		}
		bal, knownBal := a.Balance.Value()
		if !knownBal || acct.snap.ItemizedValue.Cents() != bal.Cents() {
			if isBrokerage {
				diags.add(TaxLossHarvestingDiagnostic{Scope: "valuation", Code: "unitemized_balance", AccountID: acct.id})
			}
			diags.add(TaxLossHarvestingDiagnostic{Scope: "purchases", Code: "unitemized_balance", AccountID: acct.id})
		}
		if !isBrokerage {
			continue
		}

		for _, holding := range a.Holdings {
			if holding.Lot == nil {
				if isOutOfScopeForTaxableLotValuation(holding) {
					continue
				}
				sym := normalizeScreenSymbol(holding.Symbol)
				diags.add(TaxLossHarvestingDiagnostic{Scope: "valuation", Code: "untracked_holding", AccountID: acct.id, Symbol: sym})
				if holding.CostBasis == nil {
					diags.add(TaxLossHarvestingDiagnostic{Scope: "valuation", Code: "missing_basis", AccountID: acct.id, Symbol: sym})
				}
				continue
			}
			if holding.AssetClass != "us_equity" || holding.Lot.Quantity().cmp(ShareQuantity{}) <= 0 {
				continue
			}
			sym := normalizeScreenSymbol(holding.Symbol)
			quote, ok := quotesBySymbol[sym]
			if !ok {
				diags.add(TaxLossHarvestingDiagnostic{Scope: "valuation", Code: "missing_quote", AccountID: acct.id, LotID: holding.Lot.ID, Symbol: sym})
				continue
			}
			quoteDate := quote.AsOf.UTC().Format(time.DateOnly)
			if quoteDate < asOf {
				t := quote.AsOf.UTC()
				diags.add(TaxLossHarvestingDiagnostic{Scope: "valuation", Code: "stale_quote", AccountID: acct.id, LotID: holding.Lot.ID, Symbol: sym, QuoteAsOf: &t})
				continue
			}
			if quoteDate > asOf {
				t := quote.AsOf.UTC()
				diags.add(TaxLossHarvestingDiagnostic{Scope: "valuation", Code: "future_quote", AccountID: acct.id, LotID: holding.Lot.ID, Symbol: sym, QuoteAsOf: &t})
				continue
			}
			marketValue, err := shareValueAtUnitPrice(holding.Lot.Quantity(), quote.Price)
			if err != nil {
				return ScreenTaxLossHarvestingResult{}, err
			}
			basis := *holding.CostBasis
			diff := marketValue.Cents() - basis.Cents()
			if diff >= 0 {
				continue
			}
			if diff == math.MinInt64 {
				return ScreenTaxLossHarvestingResult{}, errors.New("unrealized loss exceeds supported USD range")
			}
			totalLoss, err = addMoney(totalLoss, USDFromCents(-diff))
			if err != nil {
				return ScreenTaxLossHarvestingResult{}, err
			}
			candidates = append(candidates, tlhCandidateWork{
				candidate: TaxLossHarvestingCandidate{
					AccountID:          acct.id,
					StatementAsOf:      a.AsOf,
					LotID:              holding.Lot.ID,
					Symbol:             sym,
					Acquired:           holding.Lot.Acquired,
					Shares:             holding.Lot.Quantity(),
					Term:               holding.Lot.holdingTerm(asOf),
					Quote:              quote,
					CostBasis:          basis,
					MarketValue:        marketValue,
					UnrealizedGainLoss: USDFromCents(diff),
					Conflicts:          []TaxLossHarvestingConflict{},
				},
				owners: a.Owners,
			})
		}
	}

	// Collect household purchase evidence within [lookbackFrom, asOf].
	identifiedEvents, reportedEvents := collectTLHPurchaseEvents(accounts, asOf, lookbackFrom, resolveOrigin, diags)

	// Match purchase evidence to each candidate lot.
	type acctSymDate struct{ accountID, symbol, date string }
	for i := range candidates {
		cw := &candidates[i]
		c := &cw.candidate
		cRef := tlhLotRef{accountID: c.AccountID, lotID: c.LotID}
		cOrigin, cMoved, cPartial := resolveOrigin(cRef)

		if cPartial && inDateWindow(c.Acquired, lookbackFrom, asOf) {
			diags.add(TaxLossHarvestingDiagnostic{
				Scope:     "purchases",
				Code:      "ambiguous_acquisition",
				AccountID: c.AccountID,
				LotID:     c.LotID,
				Symbol:    c.Symbol,
			})
		}

		includedIdentifiedDays := map[acctSymDate]bool{}
		excludedSelfDays := map[acctSymDate]bool{}
		conflictSymbol := func(evSym string) string {
			if evSym != c.Symbol {
				return evSym
			}
			return ""
		}

		for _, ev := range identifiedEvents {
			if !symbolsEquivalent(ev.symbol, c.Symbol, opts.equivalentMap) {
				continue
			}
			dayKey := acctSymDate{ev.accountID, ev.symbol, ev.date}
			if !cPartial && *ev.origin == cOrigin {
				excludedSelfDays[dayKey] = true
				continue
			}
			if cPartial && !cMoved && *ev.origin == cRef {
				excludedSelfDays[dayKey] = true
				continue
			}
			ambiguous := cPartial && cMoved && *ev.origin == cOrigin
			includedIdentifiedDays[dayKey] = true
			c.Conflicts = append(c.Conflicts, TaxLossHarvestingConflict{
				AccountID:          ev.accountID,
				AccountKind:        ev.accountKind,
				Date:               ev.date,
				Source:             ev.source,
				PotentialTreatment: classifyWashTreatment(cw.owners, ev.owners, ev.accountKind, ambiguous),
				EventID:            ev.eventID,
				Symbol:             conflictSymbol(ev.symbol),
			})
		}

		for _, ev := range reportedEvents {
			if !symbolsEquivalent(ev.symbol, c.Symbol, opts.equivalentMap) {
				continue
			}
			dayKey := acctSymDate{ev.accountID, ev.symbol, ev.date}
			if includedIdentifiedDays[dayKey] {
				// Redundant date-only mention attributable to an identified conflict on the same account/symbol/day.
				continue
			}
			ambiguous := excludedSelfDays[dayKey]
			if ambiguous {
				diags.add(TaxLossHarvestingDiagnostic{
					Scope:     "purchases",
					Code:      "ambiguous_acquisition",
					AccountID: c.AccountID,
					LotID:     c.LotID,
					Symbol:    c.Symbol,
				})
			}
			c.Conflicts = append(c.Conflicts, TaxLossHarvestingConflict{
				AccountID:          ev.accountID,
				AccountKind:        ev.accountKind,
				Date:               ev.date,
				Source:             ev.source,
				PotentialTreatment: classifyWashTreatment(cw.owners, ev.owners, ev.accountKind, ambiguous),
				Symbol:             conflictSymbol(ev.symbol),
			})
		}

		for _, ev := range opts.externalEvents {
			if !inDateWindow(ev.date, lookbackFrom, asOf) || !symbolsEquivalent(ev.symbol, c.Symbol, opts.equivalentMap) {
				continue
			}
			c.Conflicts = append(c.Conflicts, TaxLossHarvestingConflict{
				AccountID:          ev.accountID,
				AccountKind:        ev.accountKind,
				Date:               ev.date,
				Source:             ev.source,
				PotentialTreatment: classifyWashTreatment(cw.owners, ev.owners, ev.accountKind, false),
				EventID:            ev.eventID,
				Symbol:             conflictSymbol(ev.symbol),
			})
		}

		slices.SortFunc(c.Conflicts, func(a, b TaxLossHarvestingConflict) int {
			if n := cmp.Compare(a.Date, b.Date); n != 0 {
				return n
			}
			if n := cmp.Compare(a.AccountID, b.AccountID); n != 0 {
				return n
			}
			if n := cmp.Compare(a.Source, b.Source); n != 0 {
				return n
			}
			if n := cmp.Compare(a.EventID, b.EventID); n != 0 {
				return n
			}
			if n := cmp.Compare(a.Symbol, b.Symbol); n != 0 {
				return n
			}
			if n := cmp.Compare(a.AccountKind, b.AccountKind); n != 0 {
				return n
			}
			return cmp.Compare(a.PotentialTreatment, b.PotentialTreatment)
		})
		if len(c.Conflicts) > 0 {
			latest, _ := time.Parse(time.DateOnly, c.Conflicts[len(c.Conflicts)-1].Date)
			c.LookbackClearsOn = latest.AddDate(0, 0, 31).Format(time.DateOnly)
		}
	}

	// Sort candidates and diagnostics deterministically.
	finalCandidates := make([]TaxLossHarvestingCandidate, len(candidates))
	for i, cw := range candidates {
		finalCandidates[i] = cw.candidate
	}
	slices.SortFunc(finalCandidates, func(a, b TaxLossHarvestingCandidate) int {
		if n := cmp.Compare(a.AccountID, b.AccountID); n != 0 {
			return n
		}
		return cmp.Compare(a.LotID, b.LotID)
	})

	issues := diags.items
	slices.SortFunc(issues, func(a, b TaxLossHarvestingDiagnostic) int {
		if n := cmp.Compare(a.Scope, b.Scope); n != 0 {
			return n
		}
		if n := cmp.Compare(a.Code, b.Code); n != 0 {
			return n
		}
		if n := cmp.Compare(a.AccountID, b.AccountID); n != 0 {
			return n
		}
		if n := cmp.Compare(a.LotID, b.LotID); n != 0 {
			return n
		}
		return cmp.Compare(a.Symbol, b.Symbol)
	})

	valuationIncomplete := slices.ContainsFunc(issues, func(d TaxLossHarvestingDiagnostic) bool {
		return d.Scope == "valuation"
	})
	res := ScreenTaxLossHarvestingResult{
		AsOf:                 asOf,
		LookbackFrom:         lookbackFrom,
		ForwardWindowThrough: forwardThrough,
		ValuationStatus:      "complete",
		GrossLoss:            KnownBalance(totalLoss),
		PurchaseCoverage:     tlhPurchaseCoverage(opts),
		Candidates:           finalCandidates,
		Issues:               issues,
	}
	if valuationIncomplete {
		res.ValuationStatus = "incomplete"
		res.GrossLoss = Balance{}
	}
	return res, nil
}

func readTLHAccountSnapshots(ctx context.Context, tx household.Reader, asOf string) ([]tlhAccountSnapshot, error) {
	var accounts []tlhAccountSnapshot
	if err := scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		history, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}
		snap, hasSnap := valuationAsOf(history, asOf)
		item := tlhAccountSnapshot{
			id:      current.Account.ID,
			history: history,
			snap:    snap,
			hasSnap: hasSnap,
		}
		if !hasSnap {
			for _, d := range history {
				if d.Account.AsOf == "" && (!item.hasUndated || parseCanonicalCounterRevision(d.Revision) > parseCanonicalCounterRevision(item.undated.Revision)) {
					item.hasUndated = true
					item.undated = d
				}
			}
		}
		accounts = append(accounts, item)
		return nil
	}); err != nil {
		return nil, err
	}
	return accounts, nil
}

func collectSavedTLHTradeIdentities(accounts []tlhAccountSnapshot, asOf string) map[tlhLotRef]bool {
	ids := map[tlhLotRef]bool{}
	add := func(accountID, id string) {
		if accountID != "" && id != "" {
			ids[tlhLotRef{accountID: accountID, lotID: id}] = true
		}
	}
	for _, acct := range accounts {
		for _, d := range acct.history {
			if d.Account.AsOf == "" || d.Account.AsOf > asOf {
				continue
			}
			if d.Execution != nil && d.Execution.Trade.Side == "buy" {
				add(acct.id, d.Execution.Trade.ID)
			}
			if d.Dividend != nil && d.Dividend.Dividend.Reinvestment != nil {
				add(acct.id, d.Dividend.Dividend.ID)
			}
			for _, holding := range d.Account.Holdings {
				if holding.Lot != nil {
					add(acct.id, holding.Lot.ID)
				}
			}
		}
		if acct.hasUndated {
			for _, holding := range acct.undated.Account.Holdings {
				if holding.Lot != nil {
					add(acct.id, holding.Lot.ID)
				}
			}
		}
	}
	return ids
}

func buildTLHOriginResolver(accounts []tlhAccountSnapshot, asOf string) func(tlhLotRef) (tlhLotRef, bool, bool) {
	edges := map[tlhLotRef]tlhTransferEdge{}
	outgoing := map[tlhLotRef]int{}
	seenTransfers := map[string]bool{}
	fromRemained := map[string]bool{}
	for _, acct := range accounts {
		for _, d := range acct.history {
			if d.Account.AsOf == "" || d.Account.AsOf > asOf || d.Transfer == nil {
				continue
			}
			m := d.Transfer
			if m.Transfer.FromAccount == acct.id {
				remained := slices.ContainsFunc(d.Account.Holdings, func(h InvestmentHolding) bool {
					return h.Lot != nil && h.Lot.ID == m.Transfer.LotID
				})
				fromRemained[m.Transfer.ID] = remained
			}
		}
	}
	for _, acct := range accounts {
		for _, d := range acct.history {
			if d.Account.AsOf == "" || d.Account.AsOf > asOf || d.Transfer == nil {
				continue
			}
			m := d.Transfer
			if seenTransfers[m.Transfer.ID] {
				continue
			}
			seenTransfers[m.Transfer.ID] = true
			src := tlhLotRef{accountID: m.Transfer.FromAccount, lotID: m.Transfer.LotID}
			dst := tlhLotRef{accountID: m.Transfer.ToAccount, lotID: m.DestinationLotID}
			edges[dst] = tlhTransferEdge{src: src, remainedInFrom: fromRemained[m.Transfer.ID]}
			outgoing[src]++
		}
	}
	return func(ref tlhLotRef) (origin tlhLotRef, moved bool, partial bool) {
		cur := ref
		visited := map[tlhLotRef]bool{cur: true}
		for {
			edge, ok := edges[cur]
			if !ok {
				break
			}
			moved = true
			if edge.remainedInFrom || outgoing[edge.src] > 1 {
				partial = true
			}
			if visited[edge.src] {
				partial = true
				break
			}
			visited[edge.src] = true
			cur = edge.src
		}
		if outgoing[ref] > 0 {
			partial = true
		}
		return cur, moved, partial
	}
}

func collectTLHPurchaseEvents(
	accounts []tlhAccountSnapshot,
	asOf, lookbackFrom string,
	resolveOrigin func(tlhLotRef) (tlhLotRef, bool, bool),
	diags *tlhDiagnosticSet,
) ([]tlhPurchaseEvent, []tlhPurchaseEvent) {
	var identifiedEvents []tlhPurchaseEvent
	identifiedByOrigin := map[tlhLotRef]bool{}
	seenReceipt := map[string]bool{}

	// Pass 1: Retained buy and DRIP receipts through asOf (including subsequently sold or archived accounts).
	for _, acct := range accounts {
		if !acct.hasSnap {
			continue
		}
		acctKind := acct.snap.Account.Kind
		acctOwners := acct.snap.Account.Owners
		for _, d := range acct.history {
			if d.Account.AsOf == "" || d.Account.AsOf > asOf {
				continue
			}
			if d.Execution != nil && d.Execution.Trade.Side == "buy" {
				tr := d.Execution.Trade
				if inDateWindow(tr.Date, lookbackFrom, asOf) {
					key := acct.id + "\x00buy\x00" + tr.ID
					if !seenReceipt[key] {
						seenReceipt[key] = true
						ref := tlhLotRef{accountID: acct.id, lotID: tr.ID}
						identifiedByOrigin[ref] = true
						identifiedEvents = append(identifiedEvents, tlhPurchaseEvent{
							accountID:   acct.id,
							accountKind: acctKind,
							owners:      acctOwners,
							symbol:      normalizeScreenSymbol(tr.Symbol),
							date:        tr.Date,
							source:      "buy",
							eventID:     tr.ID,
							origin:      &ref,
						})
					}
				}
			}
			if d.Dividend != nil && d.Dividend.Dividend.Reinvestment != nil {
				dv := d.Dividend.Dividend
				if inDateWindow(dv.Date, lookbackFrom, asOf) {
					key := acct.id + "\x00drip\x00" + dv.ID
					if !seenReceipt[key] {
						seenReceipt[key] = true
						ref := tlhLotRef{accountID: acct.id, lotID: dv.ID}
						identifiedByOrigin[ref] = true
						identifiedEvents = append(identifiedEvents, tlhPurchaseEvent{
							accountID:   acct.id,
							accountKind: acctKind,
							owners:      acctOwners,
							symbol:      normalizeScreenSymbol(dv.Symbol),
							date:        dv.Date,
							source:      "drip",
							eventID:     dv.ID,
							origin:      &ref,
						})
					}
				}
			}
		}
	}

	// Pass 2: Ordinary open acquisition lots from applicable account snapshots (non-moved first, then moved).
	for _, onlyMoved := range []bool{false, true} {
		for _, acct := range accounts {
			if !acct.hasSnap {
				continue
			}
			a := acct.snap.Account
			for _, holding := range a.Holdings {
				if holding.Lot == nil || holding.Lot.AcquisitionType == BrokerageInherited {
					continue
				}
				if !inDateWindow(holding.Lot.Acquired, lookbackFrom, asOf) {
					continue
				}
				ref := tlhLotRef{accountID: acct.id, lotID: holding.Lot.ID}
				origin, moved, _ := resolveOrigin(ref)
				if moved != onlyMoved {
					continue
				}
				if identifiedByOrigin[origin] {
					continue
				}
				identifiedByOrigin[origin] = true
				origCopy := origin
				identifiedEvents = append(identifiedEvents, tlhPurchaseEvent{
					accountID:   acct.id,
					accountKind: a.Kind,
					owners:      a.Owners,
					symbol:      normalizeScreenSymbol(holding.Symbol),
					date:        holding.Lot.Acquired,
					source:      "lot",
					eventID:     holding.Lot.ID,
					origin:      &origCopy,
				})
			}
		}
	}

	// Pass 3: Reported purchase dates from applicable account snapshots and earlier dated snapshots in window.
	type reportedKey struct{ accountID, symbol, date string }
	seenReported := map[reportedKey]bool{}
	var reportedEvents []tlhPurchaseEvent
	addReported := func(acct tlhAccountSnapshot, sym, date string) {
		if !inDateWindow(date, lookbackFrom, asOf) {
			return
		}
		if sym == "" {
			if diags != nil {
				diags.add(TaxLossHarvestingDiagnostic{Scope: "purchases", Code: "missing_symbol", AccountID: acct.id})
			}
			return
		}
		rk := reportedKey{acct.id, sym, date}
		if seenReported[rk] {
			return
		}
		seenReported[rk] = true
		reportedEvents = append(reportedEvents, tlhPurchaseEvent{
			accountID:   acct.id,
			accountKind: acct.snap.Account.Kind,
			owners:      acct.snap.Account.Owners,
			symbol:      sym,
			date:        date,
			source:      "reported_date",
		})
	}

	for _, acct := range accounts {
		if !acct.hasSnap {
			continue
		}
		latestByDate := map[string]InvestmentAccountDetail{}
		for _, d := range acct.history {
			at := d.Account.AsOf
			if at == "" || at > asOf {
				continue
			}
			if prev, ok := latestByDate[at]; !ok || parseCanonicalCounterRevision(d.Revision) > parseCanonicalCounterRevision(prev.Revision) {
				latestByDate[at] = d
			}
		}
		var snapshots []InvestmentAccountDetail
		snapshots = append(snapshots, acct.snap)
		for at, d := range latestByDate {
			if at >= lookbackFrom && at < acct.snap.Account.AsOf {
				snapshots = append(snapshots, d)
			}
		}
		for _, d := range snapshots {
			for _, holding := range d.Account.Holdings {
				sym := normalizeScreenSymbol(holding.Symbol)
				for _, dt := range holding.RecentPurchaseDates {
					if holding.Lot != nil && holding.Lot.AcquisitionType != BrokerageInherited && dt == holding.Lot.Acquired {
						continue
					}
					addReported(acct, sym, dt)
				}
			}
		}
	}
	return identifiedEvents, reportedEvents
}

type householdWashEvidence struct {
	asOf             string
	lookbackFrom     string
	resolveOrigin    func(tlhLotRef) (tlhLotRef, bool, bool)
	identifiedEvents []tlhPurchaseEvent
	reportedEvents   []tlhPurchaseEvent
}

func collectHouseholdWashEvidence(ctx context.Context, tx household.Reader, asOf string) (*householdWashEvidence, error) {
	if asOf == "" {
		return nil, nil
	}
	lookbackFrom, _, err := screenAsOfDates(asOf)
	if err != nil {
		return nil, nil
	}
	accounts, err := readTLHAccountSnapshots(ctx, tx, asOf)
	if err != nil {
		return nil, err
	}
	resolveOrigin := buildTLHOriginResolver(accounts, asOf)
	identified, reported := collectTLHPurchaseEvents(accounts, asOf, lookbackFrom, resolveOrigin, nil)
	return &householdWashEvidence{
		asOf:             asOf,
		lookbackFrom:     lookbackFrom,
		resolveOrigin:    resolveOrigin,
		identifiedEvents: identified,
		reportedEvents:   reported,
	}, nil
}

func washTreatmentPriority(treatment string) int {
	switch treatment {
	case "ira_permanent_disallowance":
		return 3
	case "review_required":
		return 2
	case "taxable_deferral":
		return 1
	default:
		return 0
	}
}

func (e *householdWashEvidence) conflictsForHolding(accountID string, owners []string, h InvestmentHolding) ([]string, string) {
	if e == nil {
		return h.RecentPurchaseDates, ""
	}
	sym := normalizeScreenSymbol(h.Symbol)
	if sym == "" {
		var dates []string
		for _, dt := range h.RecentPurchaseDates {
			if inDateWindow(dt, e.lookbackFrom, e.asOf) {
				dates = append(dates, dt)
			}
		}
		if len(dates) == 0 {
			return nil, ""
		}
		slices.Sort(dates)
		return slices.Compact(dates), classifyWashTreatment(owners, owners, "brokerage", false)
	}

	type acctSymDate struct{ accountID, symbol, date string }
	includedIdentifiedDays := map[acctSymDate]bool{}
	excludedSelfDays := map[acctSymDate]bool{}
	var dates []string
	bestTreatment := ""
	addConflict := func(date, treatment string) {
		dates = append(dates, date)
		if washTreatmentPriority(treatment) > washTreatmentPriority(bestTreatment) {
			bestTreatment = treatment
		}
	}

	var cRef, cOrigin tlhLotRef
	var cMoved, cPartial bool
	hasLot := h.Lot != nil
	if hasLot {
		cRef = tlhLotRef{accountID: accountID, lotID: h.Lot.ID}
		cOrigin, cMoved, cPartial = e.resolveOrigin(cRef)
	}

	for _, ev := range e.identifiedEvents {
		if ev.symbol != sym {
			continue
		}
		dayKey := acctSymDate{ev.accountID, ev.symbol, ev.date}
		if hasLot {
			if !cPartial && *ev.origin == cOrigin {
				excludedSelfDays[dayKey] = true
				continue
			}
			if cPartial && !cMoved && *ev.origin == cRef {
				excludedSelfDays[dayKey] = true
				continue
			}
		}
		ambiguous := hasLot && cPartial && cMoved && *ev.origin == cOrigin
		includedIdentifiedDays[dayKey] = true
		addConflict(ev.date, classifyWashTreatment(owners, ev.owners, ev.accountKind, ambiguous))
	}

	for _, ev := range e.reportedEvents {
		if ev.symbol != sym {
			continue
		}
		dayKey := acctSymDate{ev.accountID, ev.symbol, ev.date}
		if includedIdentifiedDays[dayKey] {
			continue
		}
		ambiguous := hasLot && excludedSelfDays[dayKey]
		addConflict(ev.date, classifyWashTreatment(owners, ev.owners, ev.accountKind, ambiguous))
	}

	if len(dates) == 0 {
		return nil, ""
	}
	slices.Sort(dates)
	return slices.Compact(dates), bestTreatment
}
