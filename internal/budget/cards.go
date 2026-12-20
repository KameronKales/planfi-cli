package budget

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const maxCardAuthorizedUsers = 20

type Card struct {
	ID                       string   `json:"id" jsonschema:"Stable lowercase card slug"`
	Name                     string   `json:"name"`
	CloseDay                 int      `json:"closing_day" jsonschema:"Monthly statement closing day from 1 to 31"`
	DueDay                   int      `json:"payment_day" jsonschema:"Payment day in the following calendar month from 1 to 31"`
	AutopayAccountID         string   `json:"autopayAccountId,omitempty"`
	PrimaryHolderEntityRef   string   `json:"primaryHolderEntityRef,omitempty"`
	AuthorizedUserEntityRefs []string `json:"authorizedUserEntityRefs,omitempty"`
}

func (c Card) normalized() Card {
	out := c
	if len(c.AuthorizedUserEntityRefs) == 0 {
		out.AuthorizedUserEntityRefs = nil
	} else {
		out.AuthorizedUserEntityRefs = slices.Clone(c.AuthorizedUserEntityRefs)
		slices.Sort(out.AuthorizedUserEntityRefs)
	}
	return out
}

type SavedCard struct {
	Card
	Revision string `json:"revision,omitempty" jsonschema:"Omit to create. Supply the current revision from list_plan to edit."`
}

type Statement struct {
	PurchaseAmount *int64 `json:"purchase_cents,omitempty"`
	Extra          *int64 `json:"extraordinary_cents,omitempty"`
	CardID         string `json:"card_id"`
	Close          string `json:"statement_close_date"`
	Purchase       string `json:"purchase_date,omitempty"`
}

// CardStatementInput books or revises a full card statement total in its payment month.
type CardStatementInput struct {
	PurchaseAmount *int64 `json:"purchase_cents,omitempty" jsonschema:"Amount committed on the optional purchase date, up to the statement total. The rest is committed at statement close. Omit on edits to retain the original purchase amount."`
	Extra          *int64 `json:"extraordinary_cents,omitempty" jsonschema:"Portion of the full total in addition to the ordinary allowance. For a new purchase-dated entry defaults to its full amount, otherwise zero. On edits omission preserves the existing exceptional amount up to the new total."`
	CardID         string `json:"card_id" jsonschema:"Card slug from list_plan.cards"`
	Month          string `json:"payment_month" jsonschema:"YYYY-MM when cash leaves the account"`
	Amount         int64  `json:"amount_cents" jsonschema:"Full total for this statement in USD cents; zero is allowed"`
	Purchase       string `json:"purchase_date,omitempty" jsonschema:"Optional date of a specific purchase in this statement cycle"`
	Revision       string `json:"revision,omitempty" jsonschema:"To replace a booked total supply its entry revision from list_plan"`
}

type statementInput = CardStatementInput

var statementID = regexp.MustCompile(`^@statement/[a-z0-9][a-z0-9-]{0,63}/[0-9]{4}-[0-9]{2}$`)

func (c Card) validate() error {
	if !slug.MatchString(c.ID) {
		return contractjson.At("id", errors.New("provide a lowercase card slug and a name of 1–160 bytes"))
	}
	if strings.TrimSpace(c.Name) == "" || len(c.Name) > 160 {
		return contractjson.At("name", errors.New("provide a lowercase card slug and a name of 1–160 bytes"))
	}
	if c.CloseDay < 1 || c.CloseDay > 31 {
		return contractjson.At("closingDay", errors.New("closing_day and payment_day must be 1–31"))
	}
	if c.DueDay < 1 || c.DueDay > 31 {
		return contractjson.At("paymentDay", errors.New("closing_day and payment_day must be 1–31"))
	}
	if c.AutopayAccountID != "" && !refSlug.MatchString(c.AutopayAccountID) {
		return contractjson.At("autopayAccountId", errors.New("autopayAccountId must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	if c.PrimaryHolderEntityRef != "" && (!strings.HasPrefix(c.PrimaryHolderEntityRef, "entity:") || len(c.PrimaryHolderEntityRef) == len("entity:")) {
		return contractjson.At("primaryHolderEntityRef", errors.New("primaryHolderEntityRef must be a canonical entity:<id> reference"))
	}
	if len(c.AuthorizedUserEntityRefs) > maxCardAuthorizedUsers {
		return contractjson.At("authorizedUserEntityRefs", fmt.Errorf("authorizedUserEntityRefs exceeds maximum of %d entries", maxCardAuthorizedUsers))
	}
	if len(c.AuthorizedUserEntityRefs) > 0 {
		seen := make(map[string]struct{}, len(c.AuthorizedUserEntityRefs))
		for i, ref := range c.AuthorizedUserEntityRefs {
			if !strings.HasPrefix(ref, "entity:") || len(ref) == len("entity:") {
				return contractjson.At("authorizedUserEntityRefs", contractjson.At(strconv.Itoa(i), errors.New("authorizedUserEntityRefs entries must be canonical entity:<id> references")))
			}
			if c.PrimaryHolderEntityRef != "" && ref == c.PrimaryHolderEntityRef {
				return contractjson.At("authorizedUserEntityRefs", contractjson.At(strconv.Itoa(i), fmt.Errorf("authorizedUserEntityRef %q must not duplicate primaryHolderEntityRef", ref)))
			}
			if _, dup := seen[ref]; dup {
				return contractjson.At("authorizedUserEntityRefs", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate authorizedUserEntityRef %q", ref)))
			}
			seen[ref] = struct{}{}
		}
	}
	return nil
}

// Validate checks Card's structural and metadata invariants without performing
// cross-record storage lookups.
func (c Card) Validate() error {
	return c.validate()
}

func cardDate(month time.Time, day int) time.Time {
	return month.AddDate(0, 0, min(day, month.AddDate(0, 1, -1).Day())-1)
}

type CardCharge struct {
	ID     string `json:"entry_id"`
	Name   string `json:"name"`
	Date   string `json:"charge_date"`
	Amount int64  `json:"amount_cents"`
}

type CardPayment struct {
	EstimateRemainder int64        `json:"card_estimate_remainder_cents,omitempty"`
	Recurring         []CardCharge `json:"recurring_charges,omitempty"`
	Extraordinary     int64        `json:"extraordinary_cents"`
	CardID            string       `json:"card_id"`
	Name              string       `json:"name"`
	Close             string       `json:"statement_close_date"`
	Due               string       `json:"payment_date"`
	Amount            int64        `json:"amount_cents"`
	Entered           bool         `json:"statement_entered"`
}

func (c Card) payment(month time.Time) CardPayment {
	return CardPayment{CardID: c.ID, Name: c.Name,
		Close: cardDate(month.AddDate(0, -1, 0), c.CloseDay).Format(time.DateOnly),
		Due:   cardDate(month, c.DueDay).Format(time.DateOnly)}
}

// ValidateCardStatement validates input against p using the same rules as SaveCardStatement.
func ValidateCardStatement(p Plan, input CardStatementInput) error {
	_, err := input.booked(p)
	return err
}

func (i statementInput) booked(p Plan) (SavedEntry, error) {
	if !slug.MatchString(i.CardID) {
		return SavedEntry{}, contractjson.At("cardId", errors.New("provide a card ID, payment_month YYYY-MM, and a nonnegative total in cents within the supported range"))
	}
	month, err := date(i.Month + "-01")
	if err != nil || len(i.Month) != 7 {
		return SavedEntry{}, contractjson.At("paymentMonth", errors.New("provide a card ID, payment_month YYYY-MM, and a nonnegative total in cents within the supported range"))
	}
	if i.Amount < 0 || i.Amount > maxAmount {
		return SavedEntry{}, contractjson.At("amount", errors.New("provide a card ID, payment_month YYYY-MM, and a nonnegative total in cents within the supported range"))
	}
	if i.Extra != nil && (*i.Extra < 0 || *i.Extra > i.Amount) {
		return SavedEntry{}, contractjson.At("extraordinaryAmount", errors.New("extraordinary_cents must be between zero and the statement total"))
	}
	if i.PurchaseAmount != nil && (*i.PurchaseAmount < 0 || *i.PurchaseAmount > i.Amount) {
		return SavedEntry{}, contractjson.At("purchaseAmount", errors.New("purchase_cents must be between zero and the statement total"))
	}
	id := "@statement/" + i.CardID + "/" + i.Month
	for _, e := range p.Entries {
		if e.ID == id {
			if i.Revision != e.Revision {
				return SavedEntry{}, ErrRevisionConflict
			}
			if i.Purchase != "" && (e.Statement == nil || i.Purchase != e.Statement.Purchase) {
				return SavedEntry{}, contractjson.At("purchaseDate", errors.New("a total update preserves the original purchase and billing dates"))
			}
			s := *e.Statement
			extra := min(e.extraordinary(), i.Amount)
			if i.Extra != nil {
				extra = *i.Extra
			}
			knownPurchase := min(e.purchaseAmount(), i.Amount)
			if i.PurchaseAmount != nil {
				if s.Purchase == "" {
					return SavedEntry{}, contractjson.At("purchaseAmount", errors.New("purchase_cents requires a purchase date"))
				}
				knownPurchase = *i.PurchaseAmount
			}
			if s.Purchase != "" {
				s.PurchaseAmount = &knownPurchase
			}
			s.Extra = &extra
			e.Statement = &s
			e.Amount = i.Amount
			return e, nil
		}
	}
	for _, c := range p.Cards {
		if c.ID != i.CardID {
			continue
		}
		payment := c.payment(month)
		if i.PurchaseAmount != nil && i.Purchase == "" {
			return SavedEntry{}, contractjson.At("purchaseAmount", errors.New("purchase_cents requires a purchase date"))
		}
		if i.Purchase != "" {
			d, err := date(i.Purchase)
			if err != nil || i.Purchase > payment.Close || !d.After(cardDate(month.AddDate(0, -2, 0), c.CloseDay)) {
				return SavedEntry{}, contractjson.At("purchaseDate", errors.New("purchase_date falls outside this statement cycle"))
			}
		}
		entry := Entry{ID: id, Name: c.Name, Kind: "expense", Category: "credit-card", Frequency: "once", Amount: i.Amount, Start: payment.Due}
		return SavedEntry{Entry: entry, Statement: &Statement{CardID: c.ID, Close: payment.Close, Purchase: i.Purchase, Extra: i.Extra, PurchaseAmount: i.PurchaseAmount}}, nil
	}
	return SavedEntry{}, contractjson.At("cardId", errors.New("unknown card; list the cards or save its schedule first"))
}

type cardMonth struct {
	month      string
	payments   []CardPayment
	statements map[string]SavedEntry
	allowance  AllowanceUsage
}

// CardPayments resolves every saved card's cycle for the payment month.
func (p Plan) CardPayments(month time.Time) []CardPayment {
	return p.cardMonth(month).payments
}

func (pay CardPayment) inRange(lo, hi time.Time) bool {
	return pay.Due >= lo.Format(time.DateOnly) && pay.Due <= hi.Format(time.DateOnly)
}

// Resolve each payment cycle once for all consumers. A recorded statement,
// including an explicit zero, is authoritative for its payment month.
func (p Plan) cardMonth(month time.Time) cardMonth {
	out := cardMonth{month: month.Format("2006-01"), statements: make(map[string]SavedEntry)}
	prior := month.AddDate(0, -1, 0).Format("2006-01")
	priorCloses := make(map[string]string)
	schedules := make(map[string][]Entry)
	for _, e := range p.Entries {
		if e.CardID != "" {
			schedules[e.CardID] = append(schedules[e.CardID], e.Entry)
		}
		if e.Statement == nil {
			continue
		}
		switch e.Start[:7] {
		case out.month:
			out.statements[e.Statement.CardID] = e
		case prior:
			priorCloses[e.Statement.CardID] = e.Statement.Close
		}
	}
	for _, card := range p.Cards {
		pay := card.payment(month)
		if e, ok := out.statements[card.ID]; ok {
			pay.Name, pay.Close, pay.Due = e.Name, e.Statement.Close, e.Start
			pay.Amount, pay.Extraordinary, pay.Entered = e.Amount, e.extraordinary(), true
		}
		if charges := schedules[card.ID]; len(charges) > 0 {
			prev := cardDate(month.AddDate(0, -2, 0), card.CloseDay)
			if close, ok := priorCloses[card.ID]; ok {
				prev, _ = time.Parse(time.DateOnly, close)
			}
			end, _ := time.Parse(time.DateOnly, pay.Close)
			for _, e := range charges {
				for _, d := range dueDates(e, prev.AddDate(0, 0, 1), end) {
					pay.Recurring = append(pay.Recurring, CardCharge{e.ID, e.Name, d.Format(time.DateOnly), e.Amount})
					if !pay.Entered {
						pay.Amount += e.Amount
					}
				}
			}
		}
		if !pay.Entered {
			if estimate := effectiveAllowance(p, out.month, card.ID); estimate != nil {
				pay.EstimateRemainder = max(0, estimate.Amount-pay.Amount)
				pay.Amount += pay.EstimateRemainder
			}
		}
		out.payments = append(out.payments, pay)
	}
	out.allowance = allowanceFor(p, out.month, out.payments)
	return out
}
