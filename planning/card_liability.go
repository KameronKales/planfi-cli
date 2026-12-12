package planning

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
)

// CardLiabilitySelection replaces the opening balance of a named modeled debt
// using its reconciled card statement. Rate and payment assumptions remain the caller's.
type CardLiabilitySelection struct {
	Destination string `json:"destination"`
	Date        string `json:"date"`
}

func applyCardLiabilities(ctx context.Context, tx household.Reader, plan *Plan, cards []CardLiabilitySelection) ([]InventoryForecastSource, error) {
	register, err := budget.Records(ctx, tx)
	if err != nil {
		return nil, err
	}
	var sources []InventoryForecastSource
	chosen := map[string]bool{}
	for index, card := range cards {
		fail := func(message string) error { return atItem("cardLiabilities", index, errors.New(message)) }
		if chosen[card.Destination] || !validBankDate(card.Date) || card.Destination == "" {
			return nil, fail("select each named card once with a valid statement date")
		}
		chosen[card.Destination] = true
		if !slices.ContainsFunc(register.BankPostings, func(p budget.BankPosting) bool { return p.Destination == card.Destination && p.CreditCard }) {
			return nil, fail("select an imported credit card destination")
		}
		if len(sources) > 0 && sources[0].AsOf != card.Date {
			return nil, fail("select cards closing on the same date")
		}
		// A posting on only one side may already have reduced checking or card debt.
		// Require both dated bank observations before deriving a joint opening position.
		legs := map[string]int{}
		checking := map[string]bool{}
		for _, p := range register.BankPostings {
			if p.CardPayment && !p.Deleted && p.Date <= card.Date && (p.Destination == card.Destination || p.Counterparty == card.Destination) {
				legs[p.TransferID]++
				if !p.CreditCard {
					checking[p.Destination] = true
				}
			}
		}
		for _, n := range legs {
			if n != 2 {
				return nil, fail("a card payment is pending at this close; import and match its other leg")
			}
		}
		for dest := range checking {
			if _, e := reconciledCardClose(ctx, tx, register, dest, card.Date); e != nil {
				return nil, atItem("cardLiabilities", index, e)
			}
		}
		receipt, e := reconciledCardClose(ctx, tx, register, card.Destination, card.Date)
		if e != nil {
			return nil, atItem("cardLiabilities", index, e)
		}
		close, _ := receipt.Calculated.Value()
		if close.Cents() > 0 {
			return nil, fail("an issuer credit balance is an asset and cannot be projected as debt")
		}
		debt, err := moneyDifference(USD{}, close)
		if err != nil {
			return nil, err
		}
		target := -1
		for i, d := range plan.Debts {
			if d.Name == card.Destination {
				if target >= 0 {
					return nil, fail("multiple modeled debts share the card name")
				}
				target = i
			}
		}
		if target < 0 {
			return nil, fail("create one modeled debt with the card destination as its name and supply its rate and payment")
		}
		plan.Debts[target].Balance = debt
		// Bind the actual reconciled entries as well as the statement date and balance.
		encoded, err := json.Marshal(receipt)
		if err != nil {
			return nil, err
		}
		revision := Revision(fmt.Sprintf("sha256:%x", sha256.Sum256(encoded)))
		sources = append(sources, InventoryForecastSource{Kind: "reconciled-card", ReconciliationRevision: revision, AccountID: card.Destination, AsOf: card.Date, Amount: debt, Target: fmt.Sprintf("/debts/%d/balance", target)})
	}
	return sources, nil
}
func reconciledCardClose(ctx context.Context, tx household.Reader, register budget.Plan, dest, date string) (BankReconciliation, error) {
	r, err := reviewBankClose(ctx, tx, BankReconciliationRequest{Destination: dest, Date: date})
	if err != nil {
		return r, err
	}
	if r.Status != "reconciled" || len(r.Outstanding) > 0 {
		return r, fmt.Errorf("finish a zero-difference reconciliation for %q on %s with all outstanding items reviewed", dest, date)
	}
	history, err := bankCloseHistory(register, dest)
	if err != nil {
		return r, err
	}
	cleared := map[string]bool{}
	for _, old := range history {
		if old.Date > date {
			break
		}
		for _, item := range old.Selected {
			id := item.OriginalFITID
			if id == "" {
				id = item.FITID
			}
			cleared[id] = true
		}
	}
	// A prior receipt remains immutable when the bank delivers a backdated row.
	// Exclude that stale receipt from a fresh projection.
	for _, p := range register.BankPostings {
		if p.Destination == dest && !p.Deleted && p.Date >= history[0].Opening.Date && p.Date <= date && !cleared[p.FITID] {
			return r, fmt.Errorf("posting %q in %q has not cleared by %s; reconcile a later complete statement", p.FITID, dest, date)
		}
	}
	close, _ := r.BankClose.Value()
	for _, b := range register.BankLedgerBalances {
		if b.Destination == dest && b.Date == date && b.Cents != close.Cents() {
			return r, fmt.Errorf("conflicting bank closes for %q on %s; review the issuer statement", dest, date)
		}
	}
	return r, nil
}
