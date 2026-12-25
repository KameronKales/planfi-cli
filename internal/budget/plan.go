package budget

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// RecurringObligationMeta holds strictly optional operational metadata for a
// recurring expense entry. It has no effect on scheduled cash flows or balances.
type RecurringObligationMeta struct {
	LinkedPropertyID   string `json:"linkedPropertyId,omitempty"`
	Provider           string `json:"provider,omitempty"`
	AccountNumberLast4 string `json:"accountNumberLast4,omitempty"`
	Autopay            *bool  `json:"autopay,omitempty"`
	PaymentMethodRef   string `json:"paymentMethodRef,omitempty"`
	PortalURL          string `json:"portalUrl,omitempty"`
	Notes              string `json:"notes,omitempty"`
}

func (m *RecurringObligationMeta) clone() *RecurringObligationMeta {
	if m == nil {
		return nil
	}
	cp := *m
	if m.Autopay != nil {
		v := *m.Autopay
		cp.Autopay = &v
	}
	return &cp
}

func (m *RecurringObligationMeta) normalized() *RecurringObligationMeta {
	if m == nil {
		return nil
	}
	cp := m.clone()
	if cp.Provider != "" {
		cp.Provider = strings.TrimSpace(cp.Provider)
	}
	return cp
}

// All currency is integer USD cents. All dates are civil dates, parsed at UTC
// midnight so that an interval of 14 days stays 14 days across DST changes.
type Entry struct {
	CardID          string                   `json:"card_id,omitempty" jsonschema:"For a monthly expense charged to a saved card: start_date is the first charge date; cash leaves on the card payment date."`
	ID              string                   `json:"id" jsonschema:"Stable lowercase slug, e.g. rent or primary-pay. Reuse it when editing."`
	Category        string                   `json:"category,omitempty" jsonschema:"Optional lowercase grouping such as credit-card, paycheck, or childcare"`
	PayDays         []int                    `json:"pay_days,omitempty" jsonschema:"For semimonthly income only: two distinct nominal days in ascending order, e.g. [15,30]"`
	NextWeekday     bool                     `json:"next_weekday,omitempty" jsonschema:"Roll Saturday or Sunday forward to Monday for weekly and calendar-month schedules. No holiday adjustments."`
	PreviousWeekday bool                     `json:"previous_weekday,omitempty" jsonschema:"For weekly or calendar-month schedules: move Saturday or Sunday back to Friday after clamping to month end. No holiday adjustments."`
	Name            string                   `json:"name"`
	Kind            string                   `json:"kind" jsonschema:"income or expense"`
	Amount          int64                    `json:"amount_cents" jsonschema:"Positive USD cents per occurrence"`
	Frequency       string                   `json:"frequency" jsonschema:"once, weekly, monthly, quarterly or annual; income can also be biweekly or semimonthly"`
	Start           string                   `json:"start_date" jsonschema:"First nominal date eligible, YYYY-MM-DD; for monthly and biweekly this also anchors the schedule"`
	End             string                   `json:"end_date,omitempty" jsonschema:"Optional last eligible date inclusive"`
	ObligationMeta  *RecurringObligationMeta `json:"obligationMeta,omitempty"`
}
type Balance struct {
	Date  string `json:"as_of" jsonschema:"YYYY-MM-DD. Opening cash before that day's planned income and bills."`
	Cents int64  `json:"cash_cents" jsonschema:"Total household opening cash in signed USD cents"`
}
type SavedEntry struct {
	Overrides map[string]int64 `json:"monthly_bill_overrides,omitempty"`
	Entry
	Statement *Statement `json:"statement,omitempty"`
	Revision  string     `json:"revision"`
}
type SavedBalance struct {
	Balance
	Revision string `json:"revision"`
}
type Plan struct {
	ReimbursementClaims map[string]ReimbursementRecord `json:"-"`
	EscrowDisbursements []EscrowDisbursement           `json:"-"`
	LenderLoans         []LenderLoan                   `json:"-"`
	MerchantRules       []MerchantRule                 `json:"-"`
	SpendingTargets     []SpendingTarget               `json:"-"`
	EnvelopeMoves       []EnvelopeMove                 `json:"-"`
	BankCorrections     []BankCorrection               `json:"-"`
	BankLedgerBalances  []BankLedgerBalance            `json:"-"`
	BankCloses          []BankClose                    `json:"-"`
	CSVReferences       map[string]string              `json:"-"`
	BankPostings        []BankPosting                  `json:"-"`
	Transfers           []Transfer                     `json:"transfers,omitempty"`
	cursor              int64
	Closes              []MonthClose    `json:"month_end_checks"`
	Allowances          []CardAllowance `json:"card_allowances"`
	Cards               []SavedCard     `json:"cards"`
	Balance             *SavedBalance   `json:"starting_cash"`
	Entries             []SavedEntry    `json:"entries"`
}
type CashFlow struct {
	Transfers int64 `json:"net_transfer_cents,omitempty"`
	Income    int64 `json:"income_cents"`
	Expenses  int64 `json:"expense_cents"`
	Net       int64 `json:"net_change_cents"`
}
type Month struct {
	CashAvailability
	Check *MonthClose `json:"month_end_check,omitempty"`
	CashFlow
	Month   string `json:"month"`
	Opening int64  `json:"opening_cents"`
	Closing int64  `json:"closing_cents"`
}
type Forecast struct {
	CashAvailability
	From    string  `json:"from"`
	Through string  `json:"through"`
	Ending  int64   `json:"cash_on_hand_cents"`
	Months  []Month `json:"monthly"`
}

var (
	slug               = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,63}$")
	refSlug            = regexp.MustCompile("^[a-z0-9][a-z0-9._-]{0,63}$")
	accountLast4Re     = regexp.MustCompile("^[0-9]{4}$")
	paymentMethodRefRe = regexp.MustCompile("^(account|card):[a-z0-9][a-z0-9._-]{0,63}$")
)

const (
	maxAmount                   = 100_000_000_00
	maxObligationProviderBytes  = 120
	maxObligationPortalURLBytes = 2048
	maxObligationNotesBytes     = 1024
)

func date(s string) (time.Time, error) {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil || d.Year() < 1900 || d.Year() > 2199 {
		return time.Time{}, errors.New("use a calendar date YYYY-MM-DD from 1900 through 2199")
	}
	return d, nil
}
func (b Balance) validate() error {
	if _, err := date(b.Date); err != nil {
		return contractjson.At("date", err)
	}
	if b.Cents < -maxAmount || b.Cents > maxAmount {
		return contractjson.At("amount", errors.New("opening cash is outside the supported range"))
	}
	return nil
}
func (e Entry) validate() error {
	if !slug.MatchString(e.ID) {
		return contractjson.At("id", errors.New("provide a lowercase slug ID"))
	}
	if strings.TrimSpace(e.Name) == "" || len(e.Name) > 160 {
		return contractjson.At("name", errors.New("provide a lowercase slug ID and a name of 1–160 bytes"))
	}
	if e.Kind != "income" && e.Kind != "expense" {
		return contractjson.At("kind", errors.New("kind must be income or expense"))
	}
	if e.Amount <= 0 || e.Amount > maxAmount {
		return contractjson.At("amount", errors.New("amount_cents must be positive and at most 10 billion cents"))
	}
	if e.CardID != "" && (!slug.MatchString(e.CardID) || e.Kind != "expense" || e.Frequency != "monthly") {
		return contractjson.At("cardId", errors.New("card_id requires a monthly expense and a valid saved card ID"))
	}
	if e.Category != "" && !slug.MatchString(e.Category) {
		return contractjson.At("category", errors.New("category must be a lowercase slug"))
	}
	switch e.Frequency {
	case "once", "weekly", "monthly", "quarterly", "annual":
	case "biweekly", "semimonthly":
		if e.Kind != "income" {
			return contractjson.At("frequency", errors.New("biweekly and semimonthly are income schedules"))
		}
	default:
		return contractjson.At("frequency", errors.New("unsupported frequency"))
	}
	if e.Frequency == "semimonthly" {
		if len(e.PayDays) != 2 || e.PayDays[0] < 1 || e.PayDays[1] > 31 || e.PayDays[0] >= e.PayDays[1] {
			return contractjson.At("payDays", errors.New("provide two ascending pay_days from 1 to 31"))
		}
	} else if len(e.PayDays) != 0 {
		return contractjson.At("payDays", errors.New("pay_days is for semimonthly income"))
	}
	if e.NextWeekday && e.PreviousWeekday {
		return contractjson.At("nextWeekday", errors.New("choose next_weekday or previous_weekday"))
	}
	if e.NextWeekday && (e.Frequency == "once" || e.Frequency == "biweekly") {
		return contractjson.At("nextWeekday", errors.New("next_weekday requires a weekly or calendar-month schedule"))
	}
	if e.PreviousWeekday && (e.Frequency == "once" || e.Frequency == "biweekly") {
		return contractjson.At("previousWeekday", errors.New("previous_weekday requires a weekly or calendar-month schedule"))
	}
	if _, err := date(e.Start); err != nil {
		return contractjson.At("startDate", err)
	}
	if e.End != "" {
		if _, err := date(e.End); err != nil {
			return contractjson.At("endDate", err)
		}
		if e.End < e.Start {
			return contractjson.At("endDate", errors.New("end_date precedes start_date"))
		}
	}
	if e.ObligationMeta != nil {
		if err := e.ObligationMeta.validate(e); err != nil {
			return err
		}
	}
	return nil
}

// Validate checks Entry's structural and metadata invariants without performing
// cross-record storage lookups.
func (e Entry) Validate() error {
	return e.validate()
}

func (m *RecurringObligationMeta) validate(e Entry) error {
	if e.Kind != "expense" {
		return contractjson.At("obligationMeta", errors.New("obligationMeta is only allowed on recurring expense entries"))
	}
	switch e.Frequency {
	case "weekly", "monthly", "quarterly", "annual":
	default:
		return contractjson.At("obligationMeta", errors.New("obligationMeta is only allowed on weekly, monthly, quarterly, or annual expense entries"))
	}
	if m.LinkedPropertyID == "" && m.Provider == "" && m.AccountNumberLast4 == "" &&
		m.Autopay == nil && m.PaymentMethodRef == "" && m.PortalURL == "" && m.Notes == "" {
		return contractjson.At("obligationMeta", errors.New("obligationMeta must set at least one field; omit obligationMeta to clear"))
	}
	if m.LinkedPropertyID != "" && !refSlug.MatchString(m.LinkedPropertyID) {
		return contractjson.At("obligationMeta", contractjson.At("linkedPropertyId", errors.New("linkedPropertyId must match ^[a-z0-9][a-z0-9._-]{0,63}$")))
	}
	if m.Provider != "" {
		if !utf8.ValidString(m.Provider) {
			return contractjson.At("obligationMeta", contractjson.At("provider", errors.New("provider must be valid UTF-8")))
		}
		if strings.IndexFunc(m.Provider, unicode.IsControl) >= 0 {
			return contractjson.At("obligationMeta", contractjson.At("provider", errors.New("provider must not contain control characters")))
		}
		trimmed := strings.TrimSpace(m.Provider)
		if len(trimmed) == 0 || len(trimmed) > maxObligationProviderBytes {
			return contractjson.At("obligationMeta", contractjson.At("provider", fmt.Errorf("provider must be 1–%d trimmed UTF-8 bytes", maxObligationProviderBytes)))
		}
	}
	if m.AccountNumberLast4 != "" && !accountLast4Re.MatchString(m.AccountNumberLast4) {
		return contractjson.At("obligationMeta", contractjson.At("accountNumberLast4", errors.New("accountNumberLast4 must be exactly 4 ASCII digits")))
	}
	if m.PaymentMethodRef != "" {
		if !paymentMethodRefRe.MatchString(m.PaymentMethodRef) {
			return contractjson.At("obligationMeta", contractjson.At("paymentMethodRef", errors.New("paymentMethodRef must match ^(account|card):[a-z0-9][a-z0-9._-]{0,63}$")))
		}
		if cardID, ok := strings.CutPrefix(m.PaymentMethodRef, "card:"); ok {
			if e.CardID != "" && cardID != e.CardID {
				return contractjson.At("obligationMeta", contractjson.At("paymentMethodRef", fmt.Errorf("paymentMethodRef %q contradicts entry cardId %q", m.PaymentMethodRef, e.CardID)))
			}
		} else if e.CardID != "" {
			return contractjson.At("obligationMeta", contractjson.At("paymentMethodRef", fmt.Errorf("paymentMethodRef %q cannot reference an account when entry cardId %q is set", m.PaymentMethodRef, e.CardID)))
		}
	}
	if m.PortalURL != "" {
		if err := validateObligationPortalURL(m.PortalURL); err != nil {
			return contractjson.At("obligationMeta", contractjson.At("portalUrl", err))
		}
	}
	if m.Notes != "" {
		if !utf8.ValidString(m.Notes) {
			return contractjson.At("obligationMeta", contractjson.At("notes", errors.New("notes must be valid UTF-8")))
		}
		if len(m.Notes) > maxObligationNotesBytes {
			return contractjson.At("obligationMeta", contractjson.At("notes", fmt.Errorf("notes must be at most %d UTF-8 bytes", maxObligationNotesBytes)))
		}
		for _, r := range m.Notes {
			if unicode.IsControl(r) && r != '\n' && r != '\t' {
				return contractjson.At("obligationMeta", contractjson.At("notes", errors.New("notes must not contain control characters other than newline and tab")))
			}
		}
	}
	return nil
}

func validateObligationPortalURL(raw string) error {
	if !utf8.ValidString(raw) {
		return errors.New("portalUrl must be valid UTF-8")
	}
	if len(raw) > maxObligationPortalURLBytes {
		return fmt.Errorf("portalUrl must be at most %d UTF-8 bytes", maxObligationPortalURLBytes)
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return errors.New("portalUrl must not contain whitespace or control characters")
		}
	}
	if !strings.HasPrefix(raw, "https://") {
		return errors.New("portalUrl must use an https:// URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("portalUrl must be a valid https:// URL")
	}
	if u.Scheme != "https" || u.Opaque != "" {
		return errors.New("portalUrl must use an https:// URL")
	}
	if u.User != nil {
		return errors.New("portalUrl must not contain embedded credentials")
	}
	if u.Hostname() == "" {
		return errors.New("portalUrl must include a non-empty hostname")
	}
	return nil
}
func monthStart(d time.Time) time.Time {
	return time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// Clamp in the destination month without changing the original day anchor.
// CashCovers reports whether the recorded opening balance supports a projected cash
// observation on the given date, including the last covered day.
func (p Plan) CashCovers(day string) bool {
	if p.Balance == nil || day < p.Balance.Date {
		return false
	}
	opening, err := date(p.Balance.Date)
	return err == nil && day <= cashHorizon(opening).Format(time.DateOnly)
}

func cashHorizon(opening time.Time) time.Time { return shiftMonth(opening, 120) }

func shiftMonth(d time.Time, n int) time.Time {
	first := monthStart(d).AddDate(0, n, 0)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(d.Day(), last)-1)
}

// dueDates returns actual posting dates, after applying nominal schedule bounds.
func dueDates(e Entry, lo, hi time.Time) []time.Time {
	var results []time.Time
	eachOccurrence(e, lo, hi, func(_, posted time.Time) { results = append(results, posted) })
	return results
}

// ScheduledEvents returns scheduled occurrences for e whose posted dates fall
// in [lo, hi], with any monthly bill overrides applied, sorted chronologically.
func ScheduledEvents(e SavedEntry, lo, hi time.Time) []Event {
	var events []Event
	eachOccurrence(e.Entry, lo, hi, func(nominal, posted time.Time) {
		events = append(events, e.scheduledEvent(nominal, posted))
	})
	sort.SliceStable(events, func(i, j int) bool { return events[i].Date < events[j].Date })
	return events
}
func eachOccurrence(e Entry, lo, hi time.Time, visit func(nominal, posted time.Time)) {
	first, _ := date(e.Start)
	add := func(nominal time.Time) {
		if nominal.Before(first) || (e.End != "" && nominal.Format(time.DateOnly) > e.End) {
			return
		}
		due := nominal
		if e.PreviousWeekday {
			switch due.Weekday() {
			case time.Saturday:
				due = due.AddDate(0, 0, -1)
			case time.Sunday:
				due = due.AddDate(0, 0, -2)
			}
		}
		if e.NextWeekday {
			switch due.Weekday() {
			case time.Saturday:
				due = due.AddDate(0, 0, 2)
			case time.Sunday:
				due = due.AddDate(0, 0, 1)
			}
		}
		if !due.Before(lo) && !due.After(hi) {
			visit(nominal, due)
		}
	}
	// A nominal weekend outside the requested window can settle inside it.
	start, limit := lo, hi
	if e.NextWeekday {
		start = lo.AddDate(0, 0, -2)
	}
	if e.PreviousWeekday {
		limit = hi.AddDate(0, 0, 2)
	}
	switch e.Frequency {
	case "once":
		add(first)
	case "weekly", "biweekly":
		interval := 7
		if e.Frequency == "biweekly" {
			interval = 14
		}
		days := max(0, int((start.Unix()-first.Unix())/86400))
		offset := interval * ((days + interval - 1) / interval)
		for d := first.AddDate(0, 0, offset); !d.After(limit); d = d.AddDate(0, 0, interval) {
			add(d)
		}
	case "monthly", "semimonthly", "quarterly", "annual":
		interval := 1
		switch e.Frequency {
		case "quarterly":
			interval = 3
		case "annual":
			interval = 12
		}
		days := e.PayDays
		if e.Frequency != "semimonthly" {
			days = []int{first.Day()}
		}
		for m := monthStart(start); !m.After(limit); m = m.AddDate(0, 1, 0) {
			monthsSinceStart := 12*(m.Year()-first.Year()) + int(m.Month()) - int(first.Month())
			if monthsSinceStart < 0 || monthsSinceStart%interval != 0 {
				continue
			}
			last := m.AddDate(0, 1, -1).Day()
			for _, day := range days {
				add(m.AddDate(0, 0, min(day, last)-1))
			}
		}
	}
}

type Event struct {
	Adjustment *BillAdjustment `json:"bill_adjustment,omitempty"`
	Date       string          `json:"date"`
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Kind       string          `json:"kind"`
	Category   string          `json:"category,omitempty"`
	Amount     int64           `json:"amount_cents"`
}
type Calendar struct {
	Allowance AllowanceUsage `json:"card_allowance"`
	CashFlow
	CardPayments []CardPayment `json:"card_payments"`
	CardTotal    int64         `json:"card_total_cents"`
	Month        string        `json:"month"`
	Events       []Event       `json:"events"`
}

func calendar(p Plan, month string) (Calendar, error) {
	lo, err := date(month + "-01")
	if err != nil {
		return Calendar{}, errors.New("month must be YYYY-MM")
	}
	return calendarRange(p, lo, lo.AddDate(0, 1, -1)), nil
}

// periodFlow accounts for each posting exactly once. Calendar readers also collect its detail.
const estimateID = "@ordinary-card-estimate"

type forecastIndex struct {
	matched          map[[2]string]int
	postingsByMonth  map[string][]BankPosting
	transfersByMonth map[string][]Transfer
}

func buildForecastIndex(p Plan) *forecastIndex {
	idx := &forecastIndex{
		matched:          make(map[[2]string]int),
		postingsByMonth:  make(map[string][]BankPosting),
		transfersByMonth: make(map[string][]Transfer),
	}
	for _, b := range p.BankPostings {
		if b.Schedule != "" && b.CrossAccountLink == nil {
			idx.matched[[2]string{b.Schedule, b.MatchedDate()}]++
		}
		if b.Deleted || len(b.Date) < 7 {
			continue
		}
		ym := b.Date[:7]
		idx.postingsByMonth[ym] = append(idx.postingsByMonth[ym], b)
	}
	for _, t := range p.Transfers {
		if len(t.Date) < 7 {
			continue
		}
		ym := t.Date[:7]
		idx.transfersByMonth[ym] = append(idx.transfersByMonth[ym], t)
	}
	return idx
}

// Callers pass a single (possibly partial) calendar month.
func periodFlow(p Plan, lo, hi time.Time, cards cardMonth, visit func(Event)) CashFlow {
	return periodFlowIndexed(p, lo, hi, cards, visit, nil)
}

func periodFlowIndexed(p Plan, lo, hi time.Time, cards cardMonth, visit func(Event), idx *forecastIndex) CashFlow {
	var flow CashFlow
	from, through := lo.Format(time.DateOnly), hi.Format(time.DateOnly)
	var matched map[[2]string]int
	var postings []BankPosting
	var transfers []Transfer
	if idx != nil {
		matched = idx.matched
		ym := from[:7]
		postings = idx.postingsByMonth[ym]
		transfers = idx.transfersByMonth[ym]
	} else {
		matched = make(map[[2]string]int)
		for _, b := range p.BankPostings {
			if b.Schedule != "" && b.CrossAccountLink == nil {
				matched[[2]string{b.Schedule, b.MatchedDate()}]++
			}
		}
		postings = p.BankPostings
		transfers = p.Transfers
	}
	for _, b := range postings {
		if b.Deleted {
			continue
		}

		if b.Date < from || b.Date > through {
			continue
		}
		event := Event{Date: b.Date, ID: "@bank/" + b.Key, Name: b.Name, Kind: "income", Amount: b.Cents}
		// A movement between household-owned accounts changes the bank legs,
		// but the household retains ownership while either leg is in transit.
		if b.CreditCard {
			continue
		} // Purchases and refunds affect category spending and card debt, not deposit cash.
		if b.CrossAccountLink != nil {
			switch b.CrossAccountLink.Kind {
			case CrossAccountLinkInvestmentContribution:
				flow.Transfers -= b.CrossAccountLink.PrincipalCents
				if b.CrossAccountLink.FeeCents > 0 {
					flow.Expenses += b.CrossAccountLink.FeeCents
				}
				if visit != nil {
					visit(Event{
						Date:     b.Date,
						ID:       "@bank/" + b.Key,
						Name:     b.Name,
						Kind:     "transfer",
						Category: "investment-transfer",
						Amount:   -b.CrossAccountLink.PrincipalCents,
					})
					if b.CrossAccountLink.FeeCents > 0 {
						visit(Event{
							Date:     b.Date,
							ID:       "@bank/" + b.Key + "#fee",
							Name:     b.Name + " (transfer fee)",
							Kind:     "expense",
							Category: "transfer-fee",
							Amount:   b.CrossAccountLink.FeeCents,
						})
					}
				}
				continue
			case CrossAccountLinkInvestmentWithdrawal:
				flow.Transfers += b.CrossAccountLink.PrincipalCents
				if b.CrossAccountLink.FeeCents > 0 {
					flow.Expenses += b.CrossAccountLink.FeeCents
				}
				if visit != nil {
					visit(Event{
						Date:     b.Date,
						ID:       "@bank/" + b.Key,
						Name:     b.Name,
						Kind:     "transfer",
						Category: "investment-transfer",
						Amount:   b.CrossAccountLink.PrincipalCents,
					})
					if b.CrossAccountLink.FeeCents > 0 {
						visit(Event{
							Date:     b.Date,
							ID:       "@bank/" + b.Key + "#fee",
							Name:     b.Name + " (transfer fee)",
							Kind:     "expense",
							Category: "transfer-fee",
							Amount:   b.CrossAccountLink.FeeCents,
						})
					}
				}
				continue
			case CrossAccountLinkPayrollNetDeposit:
				flow.Income += b.Cents
				if visit != nil {
					event.Kind = "income"
					event.Category = "payroll"
					event.Amount = b.Cents
					visit(event)
				}
				continue
			}
		}
		if b.CardPayment || b.NativeTransferID != "" {
			flow.Transfers += b.Cents
			if visit != nil {
				event.Kind = "transfer"
				event.Category = "card-payment"
				if b.NativeTransferID != "" {
					event.Category = "native-transfer"
				}
				visit(event)
			}
			continue
		}
		if b.TransferID != "" {
			if visit != nil {
				event.Kind = "owned-transfer"
				event.Name = b.Destination + " (" + b.TransferID + ")"
				visit(event)
			}
			continue
		}
		if b.Cents < 0 {
			event.Kind, event.Amount = "expense", -b.Cents
			flow.Expenses += event.Amount
		} else if len(b.Allocations) > 0 {
			event.Kind = "refund"
			flow.Expenses -= event.Amount
		} else {
			flow.Income += event.Amount
		}
		if visit != nil {
			visit(event)
		}
	}
	for _, e := range p.Entries {
		if e.CardID != "" || e.Statement != nil {
			continue
		}
		eachOccurrence(e.Entry, lo, hi, func(nominal, posted time.Time) {
			event := e.scheduledEvent(nominal, posted)
			key := [2]string{event.ID, event.Date}
			if matched[key] > 0 {
				matched[key]--
				return
			}
			if e.Kind == "income" {
				flow.Income += event.Amount
			} else {
				flow.Expenses += event.Amount
			}
			if visit != nil {
				visit(event)
			}
		})
	}
	for _, pay := range cards.payments {
		if !pay.inRange(lo, hi) || (!pay.Entered && pay.Amount == 0) {
			continue
		}
		flow.Expenses += pay.Amount
		if visit != nil {
			visit(Event{Date: pay.Due, ID: "@statement/" + pay.CardID + "/" + cards.month, Name: pay.Name, Kind: "expense", Category: "credit-card", Amount: pay.Amount})
		}
	}
	// Only the unfilled portion is projected, at the end of its payment month.
	if last := monthStart(lo).AddDate(0, 1, -1); hi.Equal(last) {
		amount := cards.allowance.Remaining
		flow.Expenses += amount
		if amount > 0 && visit != nil {
			visit(Event{Date: last.Format(time.DateOnly), ID: estimateID, Name: "Remaining ordinary card estimate", Category: "card-estimate", Kind: "expense", Amount: amount})
		}
	}
	for _, t := range transfers {
		if t.Date < from || t.Date > through {
			continue
		}
		flow.Transfers += t.CashChange
		if visit != nil {
			name := t.label
			if name == "" {
				name = "Brokerage transfer · " + t.Scenario
			}
			visit(Event{Date: t.Date, ID: "@transfer/" + t.ID, Name: name, Kind: "transfer", Category: "internal-transfer", Amount: t.CashChange})
		}
	}
	flow.Net = flow.Income - flow.Expenses + flow.Transfers
	return flow
}
func calendarRange(p Plan, lo, hi time.Time) Calendar {
	out := Calendar{Month: lo.Format("2006-01"), Events: []Event{}, CardPayments: []CardPayment{}}
	cards := p.cardMonth(monthStart(lo))
	out.Allowance = cards.allowance
	out.CashFlow = periodFlow(p, lo, hi, cards, func(e Event) {
		out.Events = append(out.Events, e)
	})
	for _, payment := range cards.payments {
		if !payment.inRange(lo, hi) {
			payment.Amount, payment.Extraordinary, payment.EstimateRemainder, payment.Entered, payment.Recurring = 0, 0, 0, false, nil
		}
		out.CardPayments = append(out.CardPayments, payment)
		out.CardTotal += payment.Amount
	}
	sort.SliceStable(out.CardPayments, func(i, j int) bool { return out.CardPayments[i].Due < out.CardPayments[j].Due })
	sort.SliceStable(out.Events, func(i, j int) bool { return out.Events[i].Date < out.Events[j].Date })
	return out
}
func forecast(p Plan, through time.Time) (Forecast, error) {
	if p.Balance == nil {
		return Forecast{}, errors.New("set starting cash and its opening date first")
	}
	start, err := date(p.Balance.Date)
	if err != nil {
		return Forecast{}, err
	}
	if through.Before(start) || through.After(cashHorizon(start)) {
		return Forecast{}, fmt.Errorf("forecast through date must lie within ten years of opening cash on %s", p.Balance.Date)
	}
	idx := buildForecastIndex(p)
	f := Forecast{From: p.Balance.Date, Through: through.Format(time.DateOnly), Ending: p.Balance.Cents}
	for lo := start; !lo.After(through); lo = monthStart(lo).AddDate(0, 1, 0) {
		hi := monthStart(lo).AddDate(0, 1, -1)
		if hi.After(through) {
			hi = through
		}
		flow := periodFlowIndexed(p, lo, hi, p.cardMonth(monthStart(lo)), nil, idx)
		m := Month{CashFlow: flow, Month: lo.Format("2006-01"), Opening: f.Ending, Closing: f.Ending + flow.Net}
		if hi.Equal(monthStart(lo).AddDate(0, 1, -1)) {
			m.Check = p.closeFor(m.Month)
			if m.Check != nil {
				m.Closing = m.Check.Actual
			}
		}
		m.CashAvailability = availability(p, hi.Format(time.DateOnly), m.Closing)
		f.CashAvailability = m.CashAvailability
		f.Ending = m.Closing
		f.Months = append(f.Months, m)
	}
	return f, nil
}
