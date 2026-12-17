package planning

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
)

// CurrencyBankLeg identifies an already imported USD posting. Its amount, direction
// and date must match the USD side of the transfer. The native posting uses its own date.
type CurrencyBankLeg struct {
	FITID string `json:"fitId"`
	Date  string `json:"date"`
}

func linkedBankPosting(p CurrencyPosting, accounts map[string]CurrencyAccount, plan *budget.Plan) (*budget.BankPosting, string, error) {
	if p.BankLeg == nil || p.Kind != "transfer" || p.Received == nil || !inventoryLabel(p.BankLeg.FITID) || !validBankDate(p.BankLeg.Date) {
		return nil, "", errors.New("supply a transfer, the imported original fitId, and its posted date")
	}
	_, fromNative := accounts[p.Account]
	_, toNative := accounts[p.To]
	if fromNative == toNative {
		return nil, "", errors.New("a linked transfer requires one native register and one imported USD bank register")
	}
	id := p.Account
	amount := p.Amount
	sign := int64(-1)
	if fromNative {
		id = p.To
		amount = *p.Received
		sign = 1
	}
	n, err := amount.minor()
	if err != nil || amount.Currency != "USD" || n <= 0 {
		return nil, "", errors.New("supply the positive settled USD amount for the imported bank leg")
	}
	for i := range plan.BankPostings {
		row := &plan.BankPostings[i]
		if row.FITID != p.BankLeg.FITID || row.Destination != id {
			continue
		}
		if row.Deleted || row.Date != p.BankLeg.Date || row.Cents != sign*n {
			return nil, "", errors.New("the active original bank posting must match date, direction and settled amount")
		}
		if row.TransferID != "" || row.CardPayment || row.LoanPayment != nil || row.Schedule != "" || row.NativeTransferID != "" && row.NativeTransferID != p.ID {
			return nil, "", errors.New("bank posting already belongs to another transfer, schedule or loan")
		}
		return row, id, nil
	}
	return nil, "", errors.New("import the original USD bank posting before linking it")
}
func linkCurrencyPosting(ctx context.Context, w household.Writer, p CurrencyPosting, accounts map[string]CurrencyAccount, plan *budget.Plan) error {
	if p.BankLeg == nil {
		return nativePostingInput(p, accounts)
	}
	row, id, err := linkedBankPosting(p, accounts, plan)
	if err != nil {
		return err
	}
	// This ephemeral entry validates the existing bank side; the persisted posting remains the sole cash leg.
	accounts[id] = CurrencyAccount{ID: id, Date: "1900-01-01", Opening: currencyAmount("USD", 0)}
	err = nativePostingInput(p, accounts)
	delete(accounts, id)
	if err != nil {
		return err
	}
	if row.NativeTransferID == p.ID {
		return nil
	}
	row.NativeTransferID = p.ID
	return budget.SaveBankPosting(ctx, w, *row)
}
func unlinkCurrencyPosting(ctx context.Context, w household.Writer, id string, plan *budget.Plan) (bool, error) {
	if !inventoryLabel(id) {
		return false, errors.New("supply a transfer ID")
	}
	key := currencyKey("posting", id)
	raw, err := w.Get(key)
	if errors.Is(err, household.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var oldRec currencyRecord
	if err := json.Unmarshal(raw, &oldRec); err != nil {
		return false, err
	}
	var p CurrencyPosting
	if err := json.Unmarshal([]byte(oldRec.Document), &p); err != nil {
		return false, err
	}
	if p.BankLeg == nil {
		return false, errors.New("only a linked bank transfer can be unlinked")
	}
	for i := range plan.BankPostings {
		r := &plan.BankPostings[i]
		if r.NativeTransferID != id {
			continue
		}
		r.NativeTransferID = ""
		if err := budget.SaveBankPosting(ctx, w, *r); err != nil {
			return false, err
		}
		if err := tombstoneCurrencyRecordDual(w, "posting", id, oldRec, p.Date, time.Now().UTC()); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, errors.New("linked bank posting is missing")
}
