package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

type HouseholdCurrencyReportRequest struct {
	AsOf string `json:"asOf"`
}

// CurrencyValue retains the selected quote path and distinguishes missing evidence from an observed zero.
type CurrencyValue struct {
	Status string           `json:"status"`
	Value  *CurrencyAmount  `json:"value,omitempty"`
	Reason string           `json:"reason,omitempty"`
	Rates  []StatementQuote `json:"rates,omitempty"`
}
type CurrencyRegisterComponent struct {
	ID     string          `json:"id"`
	Date   string          `json:"date,omitempty"`
	Native *CurrencyAmount `json:"native,omitempty"`
}
type CurrencyAccountValue struct {
	Components []CurrencyRegisterComponent `json:"components,omitempty"`
	Source     string                      `json:"source"`
	ID         string                      `json:"id"`
	Date       string                      `json:"date,omitempty"`
	Native     *CurrencyAmount             `json:"native,omitempty"`
	Reported   CurrencyValue               `json:"reported"`
}
type CurrencySpendingLine struct {
	Account          string         `json:"account"`
	ID               string         `json:"id"`
	Date             string         `json:"date"`
	Category         string         `json:"category"`
	Native           CurrencyAmount `json:"native"`
	Reported         CurrencyValue  `json:"reported"`
	InBudgetCurrency *CurrencyValue `json:"inBudgetCurrency,omitempty"`
}
type CurrencyCategory struct {
	Category        string          `json:"category"`
	Spending        CurrencyValue   `json:"spending"`
	Target          *CurrencyAmount `json:"target,omitempty"`
	SpendingNative  *CurrencyValue  `json:"spendingNative,omitempty"`
	RemainingNative *CurrencyValue  `json:"remainingNative,omitempty"`
	Remaining       *CurrencyValue  `json:"remaining,omitempty"`
}
type CurrencyTransferDetail struct {
	ID         string           `json:"id"`
	From       string           `json:"from"`
	To         string           `json:"to"`
	DebitDate  string           `json:"debitDate"`
	CreditDate string           `json:"creditDate"`
	Debited    *CurrencyAmount  `json:"debited,omitempty"`
	Received   *CurrencyAmount  `json:"received,omitempty"`
	BankLeg    *CurrencyBankLeg `json:"bankLeg,omitempty"`
	Status     string           `json:"status"`
}
type HouseholdCurrencyReport struct {
	Transfers           []CurrencyTransferDetail `json:"transfers,omitempty"`
	AsOf                string                   `json:"asOf"`
	Currency            string                   `json:"currency"`
	Accounts            []CurrencyAccountValue   `json:"accounts"`
	Postings            []CurrencySpendingLine   `json:"postings"`
	Categories          []CurrencyCategory       `json:"categories"`
	KnownNetWorth       CurrencyAmount           `json:"knownNetWorth"`
	NetWorth            CurrencyValue            `json:"netWorth"`
	MissingAccountCount int                      `json:"missingAccountCount"`
}

func knownCurrency(v CurrencyAmount) CurrencyValue { return CurrencyValue{Status: "known", Value: &v} }
func missingCurrency(reason string) CurrencyValue {
	return CurrencyValue{Status: "unknown", Reason: reason}
}
func checkedCurrencySum(a, b int64) (int64, error) {
	if b > 0 && a > math.MaxInt64-b || b < 0 && a < math.MinInt64-b {
		return 0, errors.New("currency sum exceeds signed 64-bit minor units")
	}
	return a + b, nil
}
func valueCurrency(v CurrencyAmount, to, date string, rates currencyRates) (CurrencyValue, error) {
	money, path, ok, err := convertCurrency(v, to, date, rates)
	if err != nil {
		return CurrencyValue{}, err
	}
	if !ok {
		return missingCurrency("missing-rate"), nil
	}
	result := knownCurrency(money)
	result.Rates = path
	return result, nil
}

type currencyReportBuilder struct {
	result  HouseholdCurrencyReport
	rates   currencyRates
	targets map[string]CurrencyAmount
}

func (b *currencyReportBuilder) addAccount(source, id, date string, native *CurrencyAmount) error {
	row := CurrencyAccountValue{ID: id, Source: source, Date: date, Native: native, Reported: missingCurrency("missing-balance")}
	if native != nil {
		var err error
		row.Reported, err = valueCurrency(*native, b.result.Currency, b.result.AsOf, b.rates)
		if err != nil {
			return err
		}
	}
	b.result.Accounts = append(b.result.Accounts, row)
	return nil
}
func (b *currencyReportBuilder) addSpending(account, id, date, category string, v CurrencyAmount) error {
	if date > b.result.AsOf || date[:7] != b.result.AsOf[:7] {
		return nil
	}
	out, err := valueCurrency(v, b.result.Currency, date, b.rates)
	if err != nil {
		return err
	}
	b.result.Postings = append(b.result.Postings, CurrencySpendingLine{Account: account, ID: id, Date: date, Category: category, Native: v, Reported: out})
	return nil
}
func (b *currencyReportBuilder) nativeBudget(tx household.Reader, p budget.Plan) error {
	accounts, err := currencyRecords[CurrencyAccount](tx, "account")
	if err != nil {
		return err
	}
	postings, err := currencyRecords[CurrencyPosting](tx, "posting")
	if err != nil {
		return err
	}
	targets, err := currencyRecords[CurrencyBudgetTarget](tx, "target")
	if err != nil {
		return err
	}
	for _, t := range targets {
		if t.Month == b.result.AsOf[:7] {
			if _, ok := b.targets[t.Category]; ok {
				return fmt.Errorf("two targets for category %s", t.Category)
			}
			b.targets[t.Category] = t.Target
		}
	}
	sums := map[string]int64{}
	nativeIDs := map[string]bool{}
	occupied := legacyDestinations(p)
	for _, a := range accounts {
		nativeIDs[a.ID] = true
		if occupied[a.ID] {
			return fmt.Errorf("bank and native accounts share %q; reconcile the duplicate source", a.ID)
		}
		if a.Date <= b.result.AsOf {
			sums[a.ID], err = a.Opening.minor()
			if err != nil {
				return err
			}
		}
	}
	slices.SortFunc(postings, func(a, c CurrencyPosting) int {
		if a.Date != c.Date {
			return strings.Compare(a.Date, c.Date)
		}
		return strings.Compare(a.ID, c.ID)
	})
	for _, v := range postings {
		if v.Kind == "transfer" {
			from, to := v.Date, v.Date
			if v.BankLeg != nil {
				if nativeIDs[v.Account] {
					to = v.BankLeg.Date
				} else {
					from = v.BankLeg.Date
				}
			}
			if min(from, to) <= b.result.AsOf {
				transfer := CurrencyTransferDetail{ID: v.ID, From: v.Account, To: v.To, DebitDate: from, CreditDate: to, BankLeg: v.BankLeg, Status: "in-transit"}
				if from <= b.result.AsOf {
					transfer.Debited = &v.Amount
				}
				if to <= b.result.AsOf {
					transfer.Received = v.Received
				}
				if from <= b.result.AsOf && to <= b.result.AsOf {
					transfer.Status = "settled"
				}
				b.result.Transfers = append(b.result.Transfers, transfer)
			}
		}
		if v.BankLeg != nil {
			// The imported bank register already includes its observed USD leg. Apply
			// only the native cash leg here and carry ownership between settlement dates.
			account := v.To
			native := *v.Received
			n, err := native.minor()
			if err != nil {
				return err
			}
			sendingDate, receivingDate := v.BankLeg.Date, v.Date
			if nativeIDs[v.Account] {
				account = v.Account
				native = v.Amount
				n, err = native.minor()
				if err != nil {
					return err
				}
				n = -n
				sendingDate, receivingDate = v.Date, v.BankLeg.Date
			}
			if v.Date <= b.result.AsOf {
				sums[account], err = checkedCurrencySum(sums[account], n)
				if err != nil {
					return err
				}
			}
			var transit *CurrencyAmount
			if sendingDate <= b.result.AsOf && b.result.AsOf < receivingDate {
				m := v.Amount
				transit = &m
			}
			if receivingDate <= b.result.AsOf && b.result.AsOf < sendingDate {
				vMinor, err := v.Received.minor()
				if err != nil {
					return err
				}
				m := currencyAmount(v.Received.Currency, -vMinor)
				transit = &m
			}
			if transit != nil {
				if err := b.addAccount("transfer-in-transit", v.ID, min(sendingDate, receivingDate), transit); err != nil {
					return err
				}
			}
			continue
		}
		if v.Date > b.result.AsOf {
			continue
		}
		n, err := v.Amount.minor()
		if err != nil {
			return err
		}
		if v.Kind == "expense" || v.Kind == "transfer" {
			n = -n
		}
		sums[v.Account], err = checkedCurrencySum(sums[v.Account], n)
		if err != nil {
			return err
		}
		if v.Kind == "transfer" {
			m, err := v.Received.minor()
			if err != nil {
				return err
			}
			sums[v.To], err = checkedCurrencySum(sums[v.To], m)
			if err != nil {
				return err
			}
		}
		if v.Kind == "expense" || v.Kind == "refund" {
			if len(v.Allocations) > 0 {
				for _, part := range v.Allocations {
					partMinor, err := part.Amount.minor()
					if err != nil {
						return err
					}
					signed := partMinor
					if v.Kind == "refund" {
						signed = -partMinor
					}
					if err := b.addSpending(v.Account, v.ID, v.Date, part.Category, currencyAmount(part.Amount.Currency, signed)); err != nil {
						return err
					}
				}
			} else if err := b.addSpending(v.Account, v.ID, v.Date, v.Category, currencyAmount(v.Amount.Currency, -n)); err != nil {
				return err
			}
		}
	}
	for _, a := range accounts {
		if n, ok := sums[a.ID]; ok {
			m := currencyAmount(a.Opening.Currency, n)
			if err := b.addAccount("native-budget", a.ID, a.Date, &m); err != nil {
				return err
			}
		}
	}
	return nil
}

// registerBalance starts at the latest observed statement close and adds later effective postings.
// Without a close, existing USD postings can still support spending while the account remains unknown.
func registerBalance(p budget.Plan, id, asOf string) (*CurrencyAmount, string, error) {
	date := ""
	var n int64
	ambiguous := false
	for _, o := range p.BankLedgerBalances {
		if o.Destination != id || o.Date > asOf {
			continue
		}
		if o.Date > date {
			date, n, ambiguous = o.Date, o.Cents, false
		} else if date == o.Date && n != o.Cents {
			ambiguous = true
		}
	}
	// A completed register includes outstanding postings and subsequent corrections.
	// Reconstruct from its original observed opening, then apply every current row once.
	var first *BankReconciliation
	last := ""
	for _, c := range p.BankCloses {
		if c.Destination != id || c.Date > asOf {
			continue
		}
		var r BankReconciliation
		if err := json.Unmarshal(c.Receipt, &r); err != nil {
			return nil, "", err
		}
		if first == nil || c.Date < first.Date {
			first = &r
		}
		last = max(last, c.Date)
	}
	includeDate := false
	if first != nil && last >= date && first.Opening != nil {
		date, n, ambiguous, includeDate = first.Opening.Date, first.Opening.Amount.Cents(), false, true
	}
	if date == "" || ambiguous {
		return nil, date, nil
	}
	for _, post := range p.BankPostings {
		if post.Destination != id || post.Deleted || post.Date > asOf || post.Date < date || post.Date == date && !includeDate {
			continue
		}
		var err error
		n, err = checkedCurrencySum(n, post.Cents)
		if err != nil {
			return nil, date, err
		}
	}
	m := currencyAmount("USD", n)
	return &m, date, nil
}
func (b *currencyReportBuilder) existingBudget(ctx context.Context, p budget.Plan) error {
	asOf := b.result.AsOf
	destinations := map[string]bool{}
	for _, o := range p.BankLedgerBalances {
		if o.Date <= asOf {
			destinations[o.Destination] = true
		}
	}
	for _, c := range p.BankCloses {
		if c.Date <= asOf {
			destinations[c.Destination] = true
		}
	}
	for _, row := range p.BankPostings {
		if row.Date > asOf || row.Deleted {
			continue
		}
		destinations[row.Destination] = true
		if row.CardPayment || row.TransferID != "" {
			continue
		}
		post := attributedPosting(p, row)
		for _, part := range spendingParts(post) {
			n := part.Amount.Cents()
			if post.Kind == "refund" {
				n = -n
			}
			if err := b.addSpending(row.Destination, row.FITID, row.Date, part.Category, currencyAmount("USD", n)); err != nil {
				return err
			}
		}
	}
	// The household opening includes deposit accounts beyond those individually itemized.
	// Individual register closes are supporting components, never extra cash.
	cards := map[string]bool{}
	for _, r := range p.BankPostings {
		if r.CreditCard {
			cards[r.Destination] = true
		}
	}
	type bankValue struct {
		m    *CurrencyAmount
		date string
	}
	balances := map[string]bankValue{}
	var components []CurrencyRegisterComponent
	for id := range destinations {
		m, date, err := registerBalance(p, id, asOf)
		if err != nil {
			return err
		}
		balances[id] = bankValue{m, date}
		if !cards[id] {
			components = append(components, CurrencyRegisterComponent{ID: id, Date: date, Native: m})
		}
	}
	useOpening := p.Balance != nil && p.Balance.Date <= asOf
	for id, v := range balances {
		if useOpening && !cards[id] {
			continue
		}
		if err := b.addAccount("bank-register", id, v.date, v.m); err != nil {
			return err
		}
	}
	if useOpening {
		n := p.Balance.Cents
		var err error
		for _, r := range p.BankPostings {
			if !r.Deleted && !r.CreditCard && (r.TransferID == "" || r.CardPayment) && r.Date >= p.Balance.Date && r.Date <= asOf {
				n, err = checkedCurrencySum(n, r.Cents)
				if err != nil {
					return err
				}
			}
		}
		m := currencyAmount("USD", n)
		if err := b.addAccount("budget-opening", "household-cash", p.Balance.Date, &m); err != nil {
			return err
		}
		slices.SortFunc(components, func(a, b CurrencyRegisterComponent) int { return strings.Compare(a.ID, b.ID) })
		b.result.Accounts[len(b.result.Accounts)-1].Components = components
	}
	if err := b.addInTransit(p, useOpening); err != nil {
		return err
	}
	for _, d := range p.EscrowDisbursements {
		if err := b.addSpending(d.LoanID, d.ID, d.Date, d.Category, currencyAmount("USD", d.Cents)); err != nil {
			return err
		}
	}
	for _, l := range p.LenderLoans {
		if l.Date > asOf {
			continue
		}
		v, err := lenderReport(ctx, p, LoanRegisterRequest{l.ID, asOf})
		if err != nil {
			return err
		}
		m := currencyAmount("USD", -v.RemainingDebt.Cents())
		if err := b.addAccount("lender-loan", l.ID, l.Date, &m); err != nil {
			return err
		}
		if v.Escrow != nil {
			m := currencyAmount("USD", v.Escrow.Balance.Cents())
			if err := b.addAccount("lender-escrow", l.ID, l.Date, &m); err != nil {
				return err
			}
		}
	}
	return nil
}
func (b *currencyReportBuilder) investments(tx household.Reader) error {
	return scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
		h, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}
		d, ok := valuationAsOf(h, b.result.AsOf)
		if !ok {
			if current.Account.AsOf == "" {
				if err := b.addAccount("invest", current.Account.ID, "", nil); err != nil {
					return err
				}
				b.result.Accounts[len(b.result.Accounts)-1].Reported = missingCurrency("missing-statement-date")
			}
			return nil
		}
		var m *CurrencyAmount
		if d.NativeStatement != nil {
			m = &CurrencyAmount{d.NativeStatement.Currency, d.NativeStatement.Amount}
		} else if v, ok := d.Account.Balance.Value(); ok {
			n := currencyAmount("USD", v.Cents())
			m = &n
		}
		if d.NativeStatement != nil && d.NativeStatement.Quote != nil {
			// A custodian quote is evidence for this account only. Respect a saved provider
			// observation for the same source, date and pair if one already exists.
			q := *d.NativeStatement.Quote
			k := currencyPairKey(q.BaseCurrency, q.QuoteCurrency)
			if !slices.ContainsFunc(b.rates[k], func(r StatementQuote) bool { return r.Date == q.Date && r.Source == q.Source }) {
				local := maps.Clone(b.rates)
				pair := append(slices.Clone(local[k]), q)
				local[k] = indexCurrencyRates(pair)[k]
				original := b.rates
				b.rates = local
				defer func() { b.rates = original }()
			}
		}
		return b.addAccount("invest", d.Account.ID, d.Account.AsOf, m)
	})
}

func (b *currencyReportBuilder) otherAssets(tx household.Reader) error {
	records, err := ScanAsOf[OtherAsset](
		tx,
		otherAssetRevisionCollection,
		nil,
		AsOfQuery{EffectiveDate: b.result.AsOf},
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
		if a.ValuationUSD != nil && a.ValuedAsOf != "" && a.ValuedAsOf <= b.result.AsOf {
			m := currencyAmount("USD", a.ValuationUSD.Cents())
			if err := b.addAccount("other-asset", a.ID, a.ValuedAsOf, &m); err != nil {
				return err
			}
			continue
		}
		b.result.Accounts = append(b.result.Accounts, CurrencyAccountValue{
			Source:   "other-asset",
			ID:       a.ID,
			Date:     a.ValuedAsOf,
			Native:   nil,
			Reported: missingCurrency("missing-valuation"),
		})
	}
	return nil
}

type currencyTotal struct {
	minor   int64
	unknown bool
}

func (s *currencyTotal) add(v CurrencyValue) error {
	if v.Value == nil {
		s.unknown = true
		return nil
	}
	n, err := v.Value.minor()
	if err != nil {
		return err
	}
	s.minor, err = checkedCurrencySum(s.minor, n)
	return err
}
func (s currencyTotal) value(c string) CurrencyValue {
	if s.unknown {
		return missingCurrency("incomplete-inputs")
	}
	return knownCurrency(currencyAmount(c, s.minor))
}
func (b *currencyReportBuilder) finish() error {
	r := &b.result
	var net currencyTotal
	for _, a := range r.Accounts {
		if err := net.add(a.Reported); err != nil {
			return err
		}
		if a.Reported.Value == nil {
			r.MissingAccountCount++
		}
	}
	r.KnownNetWorth = currencyAmount(r.Currency, net.minor)
	r.NetWorth = net.value(r.Currency)
	if len(r.Accounts) == 0 {
		r.NetWorth = missingCurrency("no-observed-accounts")
	}
	slices.SortFunc(r.Accounts, func(a, c CurrencyAccountValue) int {
		if a.Source != c.Source {
			return strings.Compare(a.Source, c.Source)
		}
		return strings.Compare(a.ID, c.ID)
	})
	slices.SortFunc(r.Postings, func(a, c CurrencySpendingLine) int {
		if a.Date != c.Date {
			return strings.Compare(a.Date, c.Date)
		}
		if a.Account != c.Account {
			return strings.Compare(a.Account, c.Account)
		}
		if a.ID != c.ID {
			return strings.Compare(a.ID, c.ID)
		}
		return strings.Compare(a.Category, c.Category)
	})
	type totals struct{ base, native currencyTotal }
	groups := map[string]*totals{}
	for cat := range b.targets {
		groups[cat] = &totals{}
	}
	for i := range r.Postings {
		line := &r.Postings[i]
		g := groups[line.Category]
		if g == nil {
			g = &totals{}
			groups[line.Category] = g
		}
		if err := g.base.add(line.Reported); err != nil {
			return err
		}
		if t, ok := b.targets[line.Category]; ok {
			value, err := valueCurrency(line.Native, t.Currency, line.Date, b.rates)
			if err != nil {
				return err
			}
			line.InBudgetCurrency = &value
			if err = g.native.add(value); err != nil {
				return err
			}
		}
	}
	for cat, g := range groups {
		row := CurrencyCategory{Category: cat, Spending: g.base.value(r.Currency)}
		if t, ok := b.targets[cat]; ok {
			row.Target = &t
			native := g.native.value(t.Currency)
			row.SpendingNative = &native
			rem := missingCurrency("incomplete-inputs")
			converted := rem
			if native.Value != nil {
				n, err := t.minor()
				if err != nil {
					return err
				}
				if g.native.minor == math.MinInt64 {
					return errors.New("budget variance exceeds signed minor units")
				}
				n, err = checkedCurrencySum(n, -g.native.minor)
				if err != nil {
					return err
				}
				m := currencyAmount(t.Currency, n)
				rem = knownCurrency(m)
				converted, err = valueCurrency(m, r.Currency, r.AsOf, b.rates)
				if err != nil {
					return err
				}
			}
			row.RemainingNative = &rem
			row.Remaining = &converted
		}
		r.Categories = append(r.Categories, row)
	}
	slices.SortFunc(r.Categories, func(a, c CurrencyCategory) int { return strings.Compare(a.Category, c.Category) })
	return nil
}

// HouseholdCurrencyReport reads one committed household snapshot. Net worth uses closing rates;
// this month's actual expenses and refunds use the original posting dates.
func (h *Household) HouseholdCurrencyReport(ctx context.Context, q HouseholdCurrencyReportRequest) (HouseholdCurrencyReport, error) {
	if !validBankDate(q.AsOf) {
		return HouseholdCurrencyReport{}, contractjson.At("asOf", errors.New("supply a civil reporting date"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (HouseholdCurrencyReport, error) {
		var empty HouseholdCurrencyReport
		c, err := reportingCurrency(tx)
		if err != nil {
			return empty, err
		}
		quotes, err := currencyRecords[StatementQuote](tx, "rate")
		if err != nil {
			return empty, err
		}
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		b := currencyReportBuilder{result: HouseholdCurrencyReport{AsOf: q.AsOf, Currency: c, Accounts: []CurrencyAccountValue{}, Categories: []CurrencyCategory{}, Postings: []CurrencySpendingLine{}}, rates: indexCurrencyRates(quotes), targets: map[string]CurrencyAmount{}}
		for _, t := range p.SpendingTargets {
			if t.Month == q.AsOf[:7] {
				b.targets[t.Category] = currencyAmount("USD", t.Cents)
			}
		}
		if err = b.nativeBudget(tx, p); err != nil {
			return empty, err
		}
		if err = b.existingBudget(ctx, p); err != nil {
			return empty, err
		}
		if err = b.investments(tx); err != nil {
			return empty, err
		}
		if err = b.otherAssets(tx); err != nil {
			return empty, err
		}
		if err = b.finish(); err != nil {
			return empty, err
		}
		return b.result, nil
	})
}
