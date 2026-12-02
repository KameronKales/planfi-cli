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

// BankReconciliationRequest selects posted items for a bank's statement ending Date.
// Opening is the bank account balance before any posting on its opening date.
// A subsequent statement starts with the previous completed receipt.
type BankReconciliationRequest struct {
	Destination string     `json:"destination"`
	Date        string     `json:"date"`
	Opening     *DatedCash `json:"opening,omitempty"`
	BankClose   *USD       `json:"bankClose,omitempty"`
	// Omitting this field selects every eligible posting. An explicit empty
	// selection clears no items. Outstanding items may clear in a later period.
	ClearedFITIDs *[]string `json:"clearedFitIds,omitempty"`
}

type BankReconciliationItem struct {
	FITID         string `json:"fitId"`
	OriginalFITID string `json:"originalFitId,omitempty"`
	Date          string `json:"date"`
	Payee         string `json:"payee"`
	Amount        USD    `json:"amount"`
}

type BankReconciliation struct {
	Destination string     `json:"destination"`
	Date        string     `json:"date"`
	Opening     *DatedCash `json:"opening,omitempty"`
	BankClose   Balance    `json:"bankClose"`
	Calculated  Balance    `json:"calculated"`
	// Difference is the bank close less the calculated register close.
	Difference  Balance                  `json:"difference"`
	Selected    []BankReconciliationItem `json:"selected"`
	Outstanding []BankReconciliationItem `json:"outstanding"`
	Status      string                   `json:"status"`
	// On a closed date these values show the current effect of later corrections.
	// Calculated and Difference continue to carry the signed, completed receipt.
	CurrentCalculated *USD     `json:"currentCalculated,omitempty"`
	CurrentDifference *USD     `json:"currentDifference,omitempty"`
	CorrectionIDs     []string `json:"correctionIds,omitempty"`
}

// BankReconciliations returns immutable completed receipts in statement date order.
func (h *Household) BankReconciliations(ctx context.Context, destination string) ([]BankReconciliation, error) {
	if strings.TrimSpace(destination) == "" {
		return nil, contractjson.At("destination", errors.New("supply a bank destination"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]BankReconciliation, error) {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return nil, err
		}
		return bankCloseHistory(plan, destination)
	})
}
func bankCloseHistory(plan budget.Plan, destination string) ([]BankReconciliation, error) {
	result := []BankReconciliation{}
	for _, b := range plan.BankCloses {
		if b.Destination != destination {
			continue
		}
		var receipt BankReconciliation
		if err := json.Unmarshal(b.Receipt, &receipt); err != nil {
			return nil, err
		}
		result = append(result, receipt)
	}
	slices.SortFunc(result, func(a, b BankReconciliation) int { return strings.Compare(a.Date, b.Date) })
	return result, nil
}

// PreviewBankReconciliation compares the selected account's register with its own bank observation.
func (h *Household) PreviewBankReconciliation(ctx context.Context, q BankReconciliationRequest) (BankReconciliation, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) (BankReconciliation, error) { return reviewBankClose(ctx, tx, q) })
}

// FinishBankReconciliation records the evidence only at a known zero difference.
// Repeating a completed request returns the original receipt without a cash posting.
func (h *Household) FinishBankReconciliation(ctx context.Context, q BankReconciliationRequest) (BankReconciliation, error) {
	return transaction(ctx, h.db.Update, func(tx household.Writer) (BankReconciliation, error) {
		report, err := reviewBankClose(ctx, tx, q)
		if err != nil || report.Status == "reconciled" {
			return report, err
		}
		if report.Status != "balanced" {
			return report, fmt.Errorf("cannot finish bank reconciliation: %s", report.Status)
		}
		report.Status = "reconciled"
		raw, err := json.Marshal(report)
		if err != nil {
			return report, err
		}
		return report, budget.SaveBankClose(ctx, tx, budget.BankClose{Destination: q.Destination, Date: q.Date, Receipt: raw})
	})
}

func validBankDate(s string) bool {
	d, err := time.Parse(time.DateOnly, s)
	return err == nil && d.Year() >= 1900 && d.Year() <= 2199
}

func reviewBankClose(ctx context.Context, tx household.Reader, q BankReconciliationRequest) (BankReconciliation, error) {
	r := BankReconciliation{Date: q.Date, Destination: q.Destination, Opening: q.Opening, Selected: []BankReconciliationItem{}, Outstanding: []BankReconciliationItem{}}
	if strings.TrimSpace(q.Destination) == "" {
		return r, contractjson.At("destination", errors.New("supply the mapped bank destination"))
	}
	if !validBankDate(q.Date) {
		return r, contractjson.At("date", errors.New("supply the statement end date as YYYY-MM-DD"))
	}
	if q.Opening != nil && (!validBankDate(q.Opening.Date) || q.Opening.Date > q.Date) {
		return r, contractjson.At("opening", errors.New("supply an opening date on or before the statement end"))
	}
	plan, err := budget.Records(ctx, tx)
	if err != nil {
		return r, err
	}
	if !slices.ContainsFunc(plan.BankPostings, func(p budget.BankPosting) bool { return p.Destination == q.Destination }) {
		return r, contractjson.At("destination", errors.New("unknown bank destination; import an owned account statement first"))
	}
	history, err := bankCloseHistory(plan, q.Destination)
	if err != nil {
		return r, err
	}
	recognized := map[string]USD{}
	tips := map[string]string{}
	for _, old := range history {
		if old.Date > q.Date {
			return r, errors.New("statements must be reconciled in date order")
		}
		for _, item := range old.Selected {
			root := item.OriginalFITID
			if root == "" {
				root = item.FITID
			}
			recognized[root], err = addMoney(recognized[root], item.Amount)
			if err != nil {
				return r, err
			}
			tips[root] = item.FITID
		}
		if old.Date == q.Date {
			if !matchesBankReceipt(old, q) {
				return r, errors.New("a different bank reconciliation is already recorded on this date")
			}
			return currentBankClose(old, plan, recognized, tips, history[0].Opening.Date)
		}
	}
	first := ""
	if len(history) > 0 {
		if q.Opening != nil {
			return r, contractjson.At("opening", errors.New("the prior completed statement supplies this opening balance"))
		}
		prior := history[len(history)-1]
		opening, _ := prior.BankClose.Value()
		r.Opening = &DatedCash{Date: prior.Date, Amount: opening}
		first = history[0].Opening.Date
	} else if r.Opening != nil {
		first = r.Opening.Date
	}
	closes := map[int64]bool{}
	for _, b := range plan.BankLedgerBalances {
		if b.Destination == q.Destination && b.Date == q.Date {
			closes[b.Cents] = true
		}
	}
	// Include original transfer evidence from pre-reconciliation households.
	for _, p := range plan.BankPostings {
		if p.Destination == q.Destination && p.CloseDate == q.Date {
			closes[p.CloseCents] = true
		}
	}
	if q.BankClose != nil {
		if len(closes) > 0 && !closes[q.BankClose.Cents()] {
			return r, contractjson.At("bankClose", errors.New("the supplied close disagrees with the imported statement balance"))
		}
		r.BankClose = KnownBalance(*q.BankClose)
	} else if len(closes) == 1 {
		for c := range closes {
			r.BankClose = KnownBalance(USDFromCents(c))
		}
	}
	selected := map[string]bool{}
	if q.ClearedFITIDs != nil {
		for _, id := range *q.ClearedFITIDs {
			if id == "" || selected[id] {
				return r, contractjson.At("clearedFitIds", errors.New("supply distinct nonempty bank transaction IDs"))
			}
			selected[id] = true
		}
	}
	for _, p := range plan.BankPostings {
		if p.Destination != q.Destination {
			continue
		}
		amount := effectiveBankAmount(p, first, q.Date)
		prior, wasSelected := recognized[p.FITID]
		if !wasSelected && (p.Deleted || p.Date < first || p.Date > q.Date) {
			continue
		}
		delta, err := moneyDifference(amount, prior)
		if err != nil {
			return r, err
		}
		if wasSelected && delta.Cents() == 0 && (p.LastCorrectionID == "" || tips[p.FITID] == p.LastCorrectionID) {
			continue
		}
		item := BankReconciliationItem{FITID: p.FITID, Date: p.Date, Payee: p.Name, Amount: delta}
		if p.LastCorrectionID != "" {
			item.FITID = p.LastCorrectionID
			item.OriginalFITID = p.FITID
		}
		if wasSelected && item.Date > q.Date {
			item.Date = q.Date
		}
		if q.ClearedFITIDs != nil && !selected[item.FITID] {
			r.Outstanding = append(r.Outstanding, item)
			continue
		}
		delete(selected, item.FITID)
		r.Selected = append(r.Selected, item)
	}
	if len(selected) > 0 {
		return r, contractjson.At("clearedFitIds", errors.New("a selected FITID is unknown, outside the statement or already cleared"))
	}
	byDate := func(a, b BankReconciliationItem) int {
		if a.Date == b.Date {
			return strings.Compare(a.FITID, b.FITID)
		}
		return strings.Compare(a.Date, b.Date)
	}
	slices.SortFunc(r.Selected, byDate)
	slices.SortFunc(r.Outstanding, byDate)
	if r.Opening == nil {
		r.Status = "missing-opening"
		return r, nil
	}
	total := r.Opening.Amount
	for _, p := range r.Selected {
		total, err = addMoney(total, p.Amount)
		if err != nil {
			return r, err
		}
	}
	r.Calculated = KnownBalance(total)
	close, known := r.BankClose.Value()
	if !known {
		r.Status = "missing-bank-close"
		if len(closes) > 1 {
			r.Status = "ambiguous-bank-close"
		}
		return r, nil
	}
	diff, err := moneyDifference(close, total)
	if err != nil {
		return r, err
	}
	r.Difference = KnownBalance(diff)
	r.Status = "balanced"
	if diff.cents != 0 {
		r.Status = "difference"
	}
	return r, nil
}
func effectiveBankAmount(p budget.BankPosting, start, end string) USD {
	if p.Deleted || p.Date < start || p.Date > end {
		return USDFromCents(0)
	}
	return USDFromCents(p.Cents)
}

func currentBankClose(old BankReconciliation, plan budget.Plan, recognized map[string]USD, tips map[string]string, start string) (BankReconciliation, error) {
	current, _ := old.Calculated.Value()
	for _, p := range plan.BankPostings {
		prior, selected := recognized[p.FITID]
		if p.Destination != old.Destination || !selected || p.LastCorrectionID == "" {
			continue
		}
		delta, err := moneyDifference(effectiveBankAmount(p, start, old.Date), prior)
		if err != nil {
			return old, err
		}
		if tips[p.FITID] == p.LastCorrectionID && delta.Cents() == 0 {
			continue
		}
		old.CorrectionIDs = append(old.CorrectionIDs, p.LastCorrectionID)
		current, err = addMoney(current, delta)
		if err != nil {
			return old, err
		}
	}
	if len(old.CorrectionIDs) > 0 {
		slices.Sort(old.CorrectionIDs)
		close, _ := old.BankClose.Value()
		diff, err := moneyDifference(close, current)
		if err != nil {
			return old, err
		}
		old.CurrentCalculated, old.CurrentDifference = &current, &diff
		old.Status = "changed-after-reconciliation"
	}
	return old, nil
}

func matchesBankReceipt(r BankReconciliation, q BankReconciliationRequest) bool {
	if q.Opening != nil && (r.Opening == nil || *r.Opening != *q.Opening) {
		return false
	}
	close, _ := r.BankClose.Value()
	if q.BankClose != nil && *q.BankClose != close {
		return false
	}
	if q.ClearedFITIDs == nil {
		return true
	}
	ids := make([]string, 0, len(r.Selected))
	for _, item := range r.Selected {
		ids = append(ids, item.FITID)
	}
	slices.Sort(ids)
	wanted := slices.Clone(*q.ClearedFITIDs)
	slices.Sort(wanted)
	return slices.Equal(ids, wanted)
}
