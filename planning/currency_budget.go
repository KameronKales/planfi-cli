package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// CurrencyAccount is a register opening before that day's activity. Amounts owed are negative.
type CurrencyAccount struct {
	ID      string         `json:"id"`
	Date    string         `json:"date"`
	Opening CurrencyAmount `json:"opening"`
}

// CurrencyPostingAllocation attributes a positive share of a native expense or refund
// to one spending category in the posting's own currency.
type CurrencyPostingAllocation struct {
	Category string         `json:"category"`
	Amount   CurrencyAmount `json:"amount"`
}

func (p *CurrencyPostingAllocation) UnmarshalJSON(raw []byte) error {
	type wire CurrencyPostingAllocation
	return contractjson.Object(raw, (*wire)(p))
}

// CurrencyPosting carries original statement units. For a transfer both settled legs belong to this record.
type CurrencyPosting struct {
	BankLeg     *CurrencyBankLeg            `json:"bankLeg,omitempty"`
	ID          string                      `json:"id"`
	Date        string                      `json:"date"`
	Account     string                      `json:"account"`
	Kind        string                      `json:"kind"`
	Amount      CurrencyAmount              `json:"amount"`
	Category    string                      `json:"category,omitempty"`
	Allocations []CurrencyPostingAllocation `json:"allocations,omitempty"`
	To          string                      `json:"to,omitempty"`
	Received    *CurrencyAmount             `json:"received,omitempty"`
}
type CurrencyBudgetTarget struct {
	Month    string         `json:"month"`
	Category string         `json:"category"`
	Target   CurrencyAmount `json:"target"`
	// Previous allows a compare-and-swap edit of an existing native target.
	Previous *CurrencyAmount `json:"previous,omitempty"`
}
type SaveCurrencyBudgetRecordsRequest struct {
	UnlinkBankTransfers []string               `json:"unlinkBankTransfers,omitempty"`
	Accounts            []CurrencyAccount      `json:"accounts,omitempty"`
	Postings            []CurrencyPosting      `json:"postings,omitempty"`
	Targets             []CurrencyBudgetTarget `json:"targets,omitempty"`
}
type SaveCurrencyBudgetRecordsResult struct {
	Saved     int `json:"saved"`
	Unchanged int `json:"unchanged"`
}

func legacyDestinations(p budget.Plan) map[string]bool {
	names := map[string]bool{}
	for _, r := range p.BankPostings {
		names[r.Destination] = true
	}
	for _, r := range p.BankLedgerBalances {
		names[r.Destination] = true
	}
	for _, r := range p.BankCloses {
		names[r.Destination] = true
	}
	return names
}
func validateCurrencyPostingAllocations(parts []CurrencyPostingAllocation, currency string, totalMinor int64) error {
	if len(parts) == 0 {
		return contractjson.At("allocations", errors.New("supply at least one allocation or use category"))
	}
	remaining := totalMinor
	exceeded := false
	seen := make(map[string]bool, len(parts))
	for j, part := range parts {
		if !budget.ValidEnvelopeID(part.Category) {
			return atItem("allocations", j, contractjson.At("category", fmt.Errorf("supply a lowercase spending category: %q", part.Category)))
		}
		if seen[part.Category] {
			return atItem("allocations", j, contractjson.At("category", fmt.Errorf("duplicate allocation category: %q", part.Category)))
		}
		seen[part.Category] = true
		if part.Amount.Currency != currency {
			return atItem("allocations", j, contractjson.At("amount", fmt.Errorf("allocation currency %q must match posting currency %q", part.Amount.Currency, currency)))
		}
		m, err := part.Amount.minor()
		if err != nil {
			return atItem("allocations", j, contractjson.At("amount", err))
		}
		if m <= 0 {
			return atItem("allocations", j, contractjson.At("amount", errors.New("supply a positive allocation amount")))
		}
		if m > remaining {
			exceeded = true
		} else {
			remaining -= m
		}
	}
	if exceeded || remaining != 0 {
		return contractjson.At("allocations", errors.New("positive category allocations must add up to the posting amount in exact minor units"))
	}
	return nil
}

func nativePostingInput(p CurrencyPosting, accounts map[string]CurrencyAccount) error {
	if !inventoryLabel(p.ID) || !validBankDate(p.Date) {
		return errors.New("supply a posting ID and a valid civil date")
	}
	account, ok := accounts[p.Account]
	if !ok || p.Date < account.Date {
		return errors.New("source account must be open on the posting date")
	}
	n, err := p.Amount.minor()
	if err != nil || n <= 0 || p.Amount.Currency != account.Opening.Currency {
		return errors.New("supply a positive amount in the source account currency")
	}
	switch p.Kind {
	case "expense", "refund":
		if p.Category != "" && p.Allocations != nil {
			return contractjson.At("allocations", errors.New("supply either category or allocations, not both"))
		}
		if p.Allocations != nil {
			if err := validateCurrencyPostingAllocations(p.Allocations, p.Amount.Currency, n); err != nil {
				return err
			}
		} else if !budget.ValidEnvelopeID(p.Category) {
			return contractjson.At("category", errors.New("supply a lowercase spending category"))
		}
	case "income", "transfer":
		if p.Category != "" {
			return contractjson.At("category", errors.New("income and owned transfers have no expense category"))
		}
		if p.Allocations != nil {
			return contractjson.At("allocations", errors.New("income and owned transfers have no expense allocations"))
		}
	default:
		return contractjson.At("kind", errors.New("use expense, refund, income or transfer"))
	}
	if p.Kind != "transfer" {
		if p.To != "" || p.Received != nil {
			return errors.New("only a transfer can supply a receiving account and amount")
		}
		return nil
	}
	dest, ok := accounts[p.To]
	if !ok || p.To == p.Account || p.Date < dest.Date || p.Received == nil {
		return errors.New("supply a different open destination and its actual received amount")
	}
	m, err := p.Received.minor()
	if err != nil || m <= 0 || p.Received.Currency != dest.Opening.Currency {
		return errors.New("supply a positive amount in the destination currency")
	}
	if p.Amount.Currency == p.Received.Currency && m != n {
		return errors.New("same-currency transfer legs must match; record any fee as an expense")
	}
	return nil
}

// SaveCurrencyBudgetRecords records native openings, transactions, and monthly budgets in one transaction.
func (h *Household) SaveCurrencyBudgetRecords(ctx context.Context, q SaveCurrencyBudgetRecordsRequest) (SaveCurrencyBudgetRecordsResult, error) {
	if len(q.Accounts)+len(q.Postings)+len(q.Targets)+len(q.UnlinkBankTransfers) == 0 {
		return SaveCurrencyBudgetRecordsResult{}, contractjson.Invalid(errors.New("supply accounts, postings or monthly targets"))
	}
	return transaction(ctx, h.db.Update, func(w household.Writer) (SaveCurrencyBudgetRecordsResult, error) {
		var result SaveCurrencyBudgetRecordsResult
		count := func(changed bool) {
			if changed {
				result.Saved++
			} else {
				result.Unchanged++
			}
		}
		plan, err := budget.Records(ctx, w)
		if err != nil {
			return result, err
		}
		occupied := legacyDestinations(plan)
		for _, l := range plan.LenderLoans {
			occupied[l.ID] = true
		}
		known, err := currencyRecords[CurrencyAccount](w, "account")
		if err != nil {
			return result, err
		}
		accounts := map[string]CurrencyAccount{}
		for _, a := range known {
			accounts[a.ID] = a
		}
		for i, a := range q.Accounts {
			if !inventoryLabel(a.ID) || !validBankDate(a.Date) || occupied[a.ID] {
				return result, atItem("accounts", i, errors.New("supply a distinct account ID outside existing bank destinations and a valid opening date"))
			}
			if _, err := readInvestmentAccount(w, a.ID); err == nil {
				return result, atItem("accounts", i, errors.New("existing investment account uses this ID"))
			} else if !errors.Is(err, household.ErrNotFound) {
				return result, err
			}
			if _, err := a.Opening.minor(); err != nil {
				return result, atItem("accounts", i, err)
			}
			ch, err := saveCurrencyRecord(w, "account", a.ID, a)
			if err != nil {
				return result, atItem("accounts", i, err)
			}
			count(ch)
			accounts[a.ID] = a
		}
		for i, id := range q.UnlinkBankTransfers {
			ch, err := unlinkCurrencyPosting(ctx, w, id, &plan)
			if err != nil {
				return result, atItem("unlinkBankTransfers", i, err)
			}
			count(ch)
		}
		for i, p := range q.Postings {
			if err := linkCurrencyPosting(ctx, w, p, accounts, &plan); err != nil {
				return result, atItem("postings", i, err)
			}
			stored := p
			if len(stored.Allocations) > 0 {
				stored.Allocations = slices.Clone(stored.Allocations)
				slices.SortFunc(stored.Allocations, func(a, b CurrencyPostingAllocation) int {
					return strings.Compare(a.Category, b.Category)
				})
			}
			ch, err := saveCurrencyRecord(w, "posting", stored.ID, stored)
			if err != nil {
				return result, atItem("postings", i, err)
			}
			count(ch)
		}
		for i, t := range q.Targets {
			if _, err := (CategorySpendingPlanRequest{Month: t.Month, Category: t.Category}).monthEnd(); err != nil {
				return result, atItem("targets", i, err)
			}
			n, err := t.Target.minor()
			if err != nil || n < 0 {
				return result, atItem("targets", i, errors.New("supply a nonnegative category limit in its native currency"))
			}
			for _, v := range plan.SpendingTargets {
				if v.Category == t.Category && v.Month == t.Month {
					return result, atItem("targets", i, errors.New("this month and category already have a Budget target"))
				}
			}
			key := t.Month + "/" + t.Category
			previous := t.Previous
			t.Previous = nil
			if previous != nil {
				k := currencyKey("target", key)
				b, err := w.Get(k)
				if err != nil {
					return result, atItem("targets", i, err)
				}
				var oldRec currencyRecord
				if err := json.Unmarshal(b, &oldRec); err != nil {
					return result, err
				}
				var old CurrencyBudgetTarget
				if err := json.Unmarshal([]byte(oldRec.Document), &old); err != nil {
					return result, err
				}
				if old.Target == t.Target {
					count(false)
					continue
				}
				if old.Target != *previous {
					return result, atItem("targets", i, ErrRevisionConflict)
				}
				docBytes, currentBytes, err := encodeCurrencyRecord(t)
				if err != nil {
					return result, err
				}
				if err = writeCurrencyRecordDual(w, "target", key, docBytes, currentBytes, &oldRec, time.Now().UTC()); err != nil {
					return result, err
				}
				count(true)
				continue
			}
			ch, err := saveCurrencyRecord(w, "target", key, t)
			if err != nil {
				return result, atItem("targets", i, err)
			}
			count(ch)
		}
		return result, nil
	})
}

// A USD bank import and a native register cannot describe the same destination.
func checkNativeDestination(r household.Reader, destination string) error {
	if strings.TrimSpace(destination) == "" {
		return nil
	}
	_, err := r.Get(currencyKey("account", destination))
	if errors.Is(err, household.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return contractjson.Invalid(fmt.Errorf("destination %q already has a native-currency register", destination))
}
