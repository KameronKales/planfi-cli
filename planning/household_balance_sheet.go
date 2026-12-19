package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"slices"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// householdBalanceSheetAsOfTx computes the canonical read-only exact-cent USD
// household balance sheet as of asOf inside a single household.Reader snapshot.
//
// It unifies Budget cash (anchored at the latest confirmed ReconcileMonth close
// when available), bank and credit card registers, multi-currency native-budget
// accounts, transfers in transit, lender escrow, non-archived investment
// accounts, lender loans, active real estate properties (valued strictly from
// realEstateMarketValues; purchase price is never substituted), and active C0
// OtherAssets (preserving explicit known $0.00 valuations).
func householdBalanceSheetAsOfTx(
	ctx context.Context,
	tx household.Reader,
	asOf string,
	realEstateMarketValues map[string]USD,
) (MonthlyCloseBalanceSheet, error) {
	if err := ctx.Err(); err != nil {
		return MonthlyCloseBalanceSheet{}, err
	}
	if tx == nil {
		return MonthlyCloseBalanceSheet{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := validateInsurancePolicyCivilDate("asOf", asOf); err != nil {
		return MonthlyCloseBalanceSheet{}, contractjson.At("asOf", err)
	}
	cleanMarketValues, err := validateRiskSlugUSDMap("realEstateMarketValues", realEstateMarketValues)
	if err != nil {
		return MonthlyCloseBalanceSheet{}, err
	}

	quotes, err := currencyRecords[StatementQuote](tx, "rate")
	if err != nil {
		return MonthlyCloseBalanceSheet{}, err
	}
	rates := indexCurrencyRates(quotes)

	p, err := budget.Records(ctx, tx)
	if err != nil {
		return MonthlyCloseBalanceSheet{}, err
	}

	b := &balanceSheetBuilder{
		asOf:        asOf,
		rates:       rates,
		accounts:    []MonthlyCloseBalanceSheetAccount{},
		missingRefs: []string{},
	}

	if err := b.addCashAndLoans(ctx, tx, p); err != nil {
		return MonthlyCloseBalanceSheet{}, err
	}
	if err := b.addInvestments(tx); err != nil {
		return MonthlyCloseBalanceSheet{}, err
	}
	if err := b.addRealEstate(tx, cleanMarketValues); err != nil {
		return MonthlyCloseBalanceSheet{}, err
	}
	if err := b.addOtherAssets(tx); err != nil {
		return MonthlyCloseBalanceSheet{}, err
	}

	return b.finish()
}

type balanceSheetBuilder struct {
	asOf        string
	rates       currencyRates
	accounts    []MonthlyCloseBalanceSheetAccount
	missingRefs []string
}

func (b *balanceSheetBuilder) addKnown(sleeve, source, id, date string, native *CurrencyAmount, val USD) {
	var nativeCopy *CurrencyAmount
	if native != nil {
		cp := *native
		nativeCopy = &cp
	}
	b.accounts = append(b.accounts, MonthlyCloseBalanceSheetAccount{
		Sleeve: sleeve,
		Source: source,
		ID:     id,
		Date:   date,
		Native: nativeCopy,
		Value:  KnownBalance(val),
	})
}

func (b *balanceSheetBuilder) addMissing(sleeve, source, id, date string, native *CurrencyAmount, reason, missingRef string) {
	if reason == "" {
		reason = "unknown-value"
	}
	var nativeCopy *CurrencyAmount
	if native != nil {
		cp := *native
		nativeCopy = &cp
	}
	b.accounts = append(b.accounts, MonthlyCloseBalanceSheetAccount{
		Sleeve:        sleeve,
		Source:        source,
		ID:            id,
		Date:          date,
		Native:        nativeCopy,
		Value:         Balance{},
		MissingReason: reason,
	})
	b.missingRefs = append(b.missingRefs, missingRef)
}

func (b *balanceSheetBuilder) addCashAndLoans(ctx context.Context, tx household.Reader, p budget.Plan) error {
	useOpening := p.Balance != nil && p.Balance.Date <= b.asOf

	// 1a. Household cash anchored at latest confirmed ReconcileMonth close
	// (with closeMonthEnd <= asOf && >= p.Balance.Date), else p.Balance.
	if useOpening {
		anchorDate := p.Balance.Date
		anchorCents := p.Balance.Cents
		fromClose := false
		for _, c := range p.Closes {
			_, closeEnd, err := monthlyCloseMonthBounds(c.Month)
			if err != nil {
				return fmt.Errorf("stored budget close %q: %w", c.Month, err)
			}
			if closeEnd <= b.asOf && closeEnd >= p.Balance.Date {
				if !fromClose || closeEnd > anchorDate {
					fromClose = true
					anchorDate = closeEnd
					anchorCents = c.Actual
				}
			}
		}

		n := anchorCents
		var err error
		for _, r := range p.BankPostings {
			if r.Deleted || r.CreditCard || (r.TransferID != "" && !r.CardPayment) || r.Date > b.asOf {
				continue
			}
			if fromClose {
				if r.Date <= anchorDate {
					continue
				}
			} else if r.Date < anchorDate {
				continue
			}
			n, err = checkedCurrencySum(n, r.Cents)
			if err != nil {
				return err
			}
		}
		native := currencyAmount("USD", n)
		b.addKnown(BalanceSheetSleeveCash, "budget-opening", "household-cash", anchorDate, &native, USDFromCents(n))
	}

	// 1b. Bank register balances (credit card registers always; non-card deposit
	// registers only when household-cash opening is unavailable on asOf).
	destinations := map[string]bool{}
	for _, o := range p.BankLedgerBalances {
		if o.Date <= b.asOf {
			destinations[o.Destination] = true
		}
	}
	for _, c := range p.BankCloses {
		if c.Date <= b.asOf {
			destinations[c.Destination] = true
		}
	}
	for _, row := range p.BankPostings {
		if row.Date > b.asOf || row.Deleted {
			continue
		}
		destinations[row.Destination] = true
	}

	cards := map[string]bool{}
	for _, r := range p.BankPostings {
		if r.CreditCard {
			cards[r.Destination] = true
		}
	}

	destIDs := make([]string, 0, len(destinations))
	for id := range destinations {
		destIDs = append(destIDs, id)
	}
	slices.Sort(destIDs)

	for _, id := range destIDs {
		if useOpening && !cards[id] {
			continue
		}
		m, date, err := registerBalance(p, id, b.asOf)
		if err != nil {
			return err
		}
		if m == nil {
			b.addMissing(BalanceSheetSleeveCash, "bank-register", id, date, nil, "missing-balance", "bank-register:"+id)
			continue
		}
		cents, err := m.minor()
		if err != nil {
			return err
		}
		b.addKnown(BalanceSheetSleeveCash, "bank-register", id, date, m, USDFromCents(cents))
	}

	// 1c. Multi-currency native-budget accounts and unsettled transfers in transit
	// (reusing currency_report.go + currency_transit.go helpers directly).
	cb := currencyReportBuilder{
		result: HouseholdCurrencyReport{
			AsOf:       b.asOf,
			Currency:   "USD",
			Accounts:   []CurrencyAccountValue{},
			Categories: []CurrencyCategory{},
			Postings:   []CurrencySpendingLine{},
		},
		rates:   b.rates,
		targets: map[string]CurrencyAmount{},
	}
	if err := cb.nativeBudget(tx, p); err != nil {
		return err
	}
	if err := cb.addInTransit(p, useOpening); err != nil {
		return err
	}
	for _, acct := range cb.result.Accounts {
		if acct.Reported.Value != nil {
			cents, err := acct.Reported.Value.minor()
			if err != nil {
				return err
			}
			b.addKnown(BalanceSheetSleeveCash, acct.Source, acct.ID, acct.Date, acct.Native, USDFromCents(cents))
			continue
		}
		b.addMissing(BalanceSheetSleeveCash, acct.Source, acct.ID, acct.Date, acct.Native, acct.Reported.Reason, acct.Source+":"+acct.ID)
	}

	// 1d & 3. Lender loans (debt sleeve, positive magnitude) and lender escrow
	// (cash sleeve, restricted cash).
	for _, l := range p.LenderLoans {
		if l.Date > b.asOf {
			continue
		}
		v, err := lenderReport(ctx, p, LoanRegisterRequest{LoanID: l.ID, Date: b.asOf})
		if err != nil {
			return err
		}
		debtNative := currencyAmount("USD", v.RemainingDebt.Cents())
		b.addKnown(BalanceSheetSleeveDebt, "lender-loan", l.ID, l.Date, &debtNative, v.RemainingDebt)

		if v.Escrow != nil {
			escrowNative := currencyAmount("USD", v.Escrow.Balance.Cents())
			b.addKnown(BalanceSheetSleeveCash, "lender-escrow", l.ID, l.Date, &escrowNative, v.Escrow.Balance)
		}
	}
	return nil
}

func (b *balanceSheetBuilder) addInvestments(tx household.Reader) error {
	return scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
		history, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}
		d, ok := valuationAsOf(history, b.asOf)
		if !ok {
			if !current.Account.Archived && current.Account.AsOf == "" {
				b.addMissing(
					BalanceSheetSleeveInvestments,
					"invest",
					current.Account.ID,
					"",
					nil,
					"missing-statement-date",
					"invest:"+current.Account.ID,
				)
			}
			return nil
		}
		if d.Account.Archived {
			return nil
		}

		localRates := b.rates
		var native *CurrencyAmount
		if d.NativeStatement != nil {
			m := CurrencyAmount{
				Currency: d.NativeStatement.Currency,
				Amount:   d.NativeStatement.Amount,
			}
			native = &m
			if d.NativeStatement.Quote != nil {
				q := *d.NativeStatement.Quote
				k := currencyPairKey(q.BaseCurrency, q.QuoteCurrency)
				if !slices.ContainsFunc(localRates[k], func(r StatementQuote) bool {
					return r.Date == q.Date && r.Source == q.Source
				}) {
					cloned := maps.Clone(localRates)
					pair := append(slices.Clone(cloned[k]), q)
					cloned[k] = indexCurrencyRates(pair)[k]
					localRates = cloned
				}
			}
		} else if v, known := d.Account.Balance.Value(); known {
			m := currencyAmount("USD", v.Cents())
			native = &m
		}

		if native == nil {
			b.addMissing(
				BalanceSheetSleeveInvestments,
				"invest",
				d.Account.ID,
				d.Account.AsOf,
				nil,
				"missing-balance",
				"invest:"+d.Account.ID,
			)
			return nil
		}

		reported, err := valueCurrency(*native, "USD", b.asOf, localRates)
		if err != nil {
			return err
		}
		if reported.Value != nil {
			cents, err := reported.Value.minor()
			if err != nil {
				return err
			}
			b.addKnown(BalanceSheetSleeveInvestments, "invest", d.Account.ID, d.Account.AsOf, native, USDFromCents(cents))
			return nil
		}
		b.addMissing(
			BalanceSheetSleeveInvestments,
			"invest",
			d.Account.ID,
			d.Account.AsOf,
			native,
			reported.Reason,
			"invest:"+d.Account.ID,
		)
		return nil
	})
}

func (b *balanceSheetBuilder) addRealEstate(tx household.Reader, marketValues map[string]USD) error {
	sq := storage.AsOfQuery{EffectiveDate: b.asOf}
	propRecords, err := realEstatePropertiesAsOfTx(tx, sq, nil, RealEstatePropertyFilter{IncludeArchived: true})
	if err != nil {
		return err
	}

	activeList := make([]RealEstateProperty, 0, len(propRecords))
	activeByID := make(map[string]RealEstateProperty, len(propRecords))
	inactiveByID := make(map[string]RealEstateProperty)

	for _, rec := range propRecords {
		prop := rec.Property
		if prop.Archived || prop.PurchaseDate > b.asOf {
			inactiveByID[prop.ID] = prop
			continue
		}
		activeList = append(activeList, prop)
		activeByID[prop.ID] = prop
	}

	// Reject any market value supplied for an unknown, archived, or future property.
	if len(marketValues) > 0 {
		ids := make([]string, 0, len(marketValues))
		for id := range marketValues {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			if _, ok := activeByID[id]; ok {
				continue
			}
			if inactive, existed := inactiveByID[id]; existed {
				if inactive.Archived {
					return contractjson.At("realEstateMarketValues", contractjson.At(id, fmt.Errorf("real estate property %q is archived as of %s", id, b.asOf)))
				}
				return contractjson.At("realEstateMarketValues", contractjson.At(id, fmt.Errorf("real estate property %q is not yet purchased as of %s", id, b.asOf)))
			}
			return contractjson.At("realEstateMarketValues", contractjson.At(id, fmt.Errorf("unknown real estate property %q", id)))
		}
	}

	// Strictly value active properties from marketValues; never substitute purchase price.
	for _, prop := range activeList {
		if val, ok := marketValues[prop.ID]; ok {
			native := currencyAmount("USD", val.Cents())
			b.addKnown(BalanceSheetSleeveRealEstate, "real-estate", prop.ID, b.asOf, &native, val)
			continue
		}
		b.addMissing(
			BalanceSheetSleeveRealEstate,
			"real-estate",
			prop.ID,
			"",
			nil,
			"missing-real-estate-valuation",
			"property:"+prop.ID,
		)
	}
	return nil
}

func (b *balanceSheetBuilder) addOtherAssets(tx household.Reader) error {
	records, err := ScanAsOf[OtherAsset](
		tx,
		otherAssetRevisionCollection,
		nil,
		AsOfQuery{EffectiveDate: b.asOf},
		OtherAssetSchemaVersion,
		nil,
	)
	if err != nil {
		return err
	}
	for _, rec := range records {
		if len(rec.EntityParts) != 1 || rec.EntityParts[0] == "" {
			return fmt.Errorf("unexpected other asset entity key %v", rec.EntityParts)
		}
		a := rec.Envelope.Payload
		if a.ID != rec.EntityParts[0] {
			return fmt.Errorf("stored other asset payload id %q does not match key %q", a.ID, rec.EntityParts[0])
		}
		if err := a.Validate(); err != nil {
			return fmt.Errorf("corrupt other asset %q: %s", a.ID, err.Error())
		}
		if a.ValuationUSD != nil && a.ValuedAsOf != "" && a.ValuedAsOf <= b.asOf {
			val := *a.ValuationUSD
			native := currencyAmount("USD", val.Cents())
			b.addKnown(BalanceSheetSleeveOtherAssets, "other-asset", a.ID, a.ValuedAsOf, &native, val)
			continue
		}
		b.addMissing(
			BalanceSheetSleeveOtherAssets,
			"other-asset",
			a.ID,
			a.ValuedAsOf,
			nil,
			"missing-valuation",
			"other:"+a.ID,
		)
	}
	return nil
}

func (b *balanceSheetBuilder) finish() (MonthlyCloseBalanceSheet, error) {
	slices.SortFunc(b.accounts, func(x, y MonthlyCloseBalanceSheetAccount) int {
		if c := cmp.Compare(balanceSheetSleeveRank(x.Sleeve), balanceSheetSleeveRank(y.Sleeve)); c != 0 {
			return c
		}
		if c := cmp.Compare(x.Source, y.Source); c != 0 {
			return c
		}
		if c := cmp.Compare(x.ID, y.ID); c != 0 {
			return c
		}
		return cmp.Compare(x.Date, y.Date)
	})

	slices.Sort(b.missingRefs)
	b.missingRefs = slices.Compact(b.missingRefs)
	if b.missingRefs == nil {
		b.missingRefs = []string{}
	}

	type sleeveAccum struct {
		known   *big.Int
		count   int
		missing int
	}
	newAccum := func() *sleeveAccum {
		return &sleeveAccum{known: new(big.Int)}
	}

	sleeves := map[string]*sleeveAccum{
		BalanceSheetSleeveCash:        newAccum(),
		BalanceSheetSleeveInvestments: newAccum(),
		BalanceSheetSleeveDebt:        newAccum(),
		BalanceSheetSleeveRealEstate:  newAccum(),
		BalanceSheetSleeveOtherAssets: newAccum(),
	}

	knownAssetsBig := new(big.Int)
	knownLiabilitiesBig := new(big.Int)

	for _, acct := range b.accounts {
		acc := sleeves[acct.Sleeve]
		if acc == nil {
			return MonthlyCloseBalanceSheet{}, fmt.Errorf("unexpected balance sheet sleeve %q", acct.Sleeve)
		}
		acc.count++
		val, known := acct.Value.Value()
		if !known {
			acc.missing++
			continue
		}
		cents := val.Cents()
		acc.known.Add(acc.known, big.NewInt(cents))

		if acct.Sleeve == BalanceSheetSleeveDebt {
			if cents >= 0 {
				knownLiabilitiesBig.Add(knownLiabilitiesBig, big.NewInt(cents))
			} else {
				abs := new(big.Int).Neg(big.NewInt(cents))
				knownAssetsBig.Add(knownAssetsBig, abs)
			}
		} else {
			if cents >= 0 {
				knownAssetsBig.Add(knownAssetsBig, big.NewInt(cents))
			} else {
				if cents == math.MinInt64 {
					knownLiabilitiesBig.Add(knownLiabilitiesBig, new(big.Int).Neg(big.NewInt(cents)))
				} else {
					knownLiabilitiesBig.Add(knownLiabilitiesBig, big.NewInt(-cents))
				}
			}
		}
	}

	buildSleeve := func(name string) (MonthlyCloseBalanceSheetSleeve, error) {
		acc := sleeves[name]
		if !acc.known.IsInt64() {
			return MonthlyCloseBalanceSheetSleeve{}, fmt.Errorf("%s sleeve total exceeds signed 64-bit USD cents", name)
		}
		knownTotal := USDFromCents(acc.known.Int64())
		complete := acc.missing == 0
		var total Balance
		if complete {
			total = KnownBalance(knownTotal)
		}
		return MonthlyCloseBalanceSheetSleeve{
			KnownTotal:   knownTotal,
			Total:        total,
			AccountCount: acc.count,
			MissingCount: acc.missing,
			Complete:     complete,
		}, nil
	}

	cashSleeve, err := buildSleeve(BalanceSheetSleeveCash)
	if err != nil {
		return MonthlyCloseBalanceSheet{}, err
	}
	investSleeve, err := buildSleeve(BalanceSheetSleeveInvestments)
	if err != nil {
		return MonthlyCloseBalanceSheet{}, err
	}
	debtSleeve, err := buildSleeve(BalanceSheetSleeveDebt)
	if err != nil {
		return MonthlyCloseBalanceSheet{}, err
	}
	realEstateSleeve, err := buildSleeve(BalanceSheetSleeveRealEstate)
	if err != nil {
		return MonthlyCloseBalanceSheet{}, err
	}
	otherAssetsSleeve, err := buildSleeve(BalanceSheetSleeveOtherAssets)
	if err != nil {
		return MonthlyCloseBalanceSheet{}, err
	}

	if !knownAssetsBig.IsInt64() {
		return MonthlyCloseBalanceSheet{}, errors.New("knownAssets exceeds signed 64-bit USD cents")
	}
	if !knownLiabilitiesBig.IsInt64() {
		return MonthlyCloseBalanceSheet{}, errors.New("knownLiabilities exceeds signed 64-bit USD cents")
	}
	knownNetWorthBig := new(big.Int).Sub(knownAssetsBig, knownLiabilitiesBig)
	if !knownNetWorthBig.IsInt64() {
		return MonthlyCloseBalanceSheet{}, errors.New("knownNetWorth exceeds signed 64-bit USD cents")
	}

	knownNetWorth := USDFromCents(knownNetWorthBig.Int64())
	complete := len(b.missingRefs) == 0 && len(b.accounts) > 0
	var netWorth Balance
	if complete {
		netWorth = KnownBalance(knownNetWorth)
	}

	return MonthlyCloseBalanceSheet{
		AsOf:                 b.asOf,
		Currency:             "USD",
		Complete:             complete,
		KnownAssets:          USDFromCents(knownAssetsBig.Int64()),
		KnownLiabilities:     USDFromCents(knownLiabilitiesBig.Int64()),
		KnownNetWorth:        knownNetWorth,
		NetWorth:             netWorth,
		Cash:                 cashSleeve,
		Investments:          investSleeve,
		Debt:                 debtSleeve,
		RealEstate:           realEstateSleeve,
		OtherAssets:          otherAssetsSleeve,
		Accounts:             b.accounts,
		MissingValuationRefs: b.missingRefs,
	}, nil
}

func balanceSheetSleeveRank(sleeve string) int {
	switch sleeve {
	case BalanceSheetSleeveCash:
		return 0
	case BalanceSheetSleeveInvestments:
		return 1
	case BalanceSheetSleeveDebt:
		return 2
	case BalanceSheetSleeveRealEstate:
		return 3
	case BalanceSheetSleeveOtherAssets:
		return 4
	default:
		return 5
	}
}
