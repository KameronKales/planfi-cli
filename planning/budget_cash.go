package planning

import (
	"context"
	"errors"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
)

// BudgetCashAction determines how a saved scenario uses Budget cash.
type BudgetCashAction string

const (
	LinkBudgetCash    BudgetCashAction = "link"
	CopyBudgetCash    BudgetCashAction = "copy"
	UnlinkBudgetCash  BudgetCashAction = "unlink"
	InspectBudgetCash BudgetCashAction = "status"
)

// BudgetCashRequest identifies the scenario and how to select its cash.
// For link or copy, Month accepts YYYY-MM, opening, current, or latest (the default,
// meaning the latest reconciled month). Omit Month for unlink and status.
// Link, copy and unlink require the current scenario Revision. Omit it for status.
type BudgetCashRequest struct {
	Revision int64            `json:"revision,omitempty"`
	Scenario string           `json:"scenario"`
	Action   BudgetCashAction `json:"action"`
	Month    string           `json:"month,omitempty"`
}

// BudgetCashEvidence identifies the Budget balance that supplied the scenario's cash.
type BudgetCashEvidence struct {
	Selector string `json:"selector"`
	Kind     string `json:"kind"`
	AsOf     string `json:"asOf"`
	Amount   USD    `json:"amount"`
}

// BudgetCashSelection records whether the scenario refreshes cash on forecast.
// A known observation with Linked false identifies a one-time copy.
type BudgetCashSelection struct {
	Revision    int64                           `json:"revision"`
	Scenario    string                          `json:"scenario"`
	Linked      bool                            `json:"linked"`
	Observation Observation[BudgetCashEvidence] `json:"observation"`
}

// UseBudgetCash links, copies, unlinks, or inspects Budget cash in this household.
// The evidence and any change to the scenario are read and committed together.
func (h *Household) UseBudgetCash(ctx context.Context, req BudgetCashRequest) (BudgetCashSelection, error) {
	if err := validScenarioID(req.Scenario); err != nil {
		return BudgetCashSelection{}, err
	}
	if req.Action == InspectBudgetCash && req.Revision != 0 {
		return BudgetCashSelection{}, contractjson.Invalid(errors.New("status does not take a revision"))
	}
	if req.Action != InspectBudgetCash && req.Revision <= 0 {
		return BudgetCashSelection{}, contractjson.Invalid(errors.New("link, copy and unlink require a positive scenario revision"))
	}
	if req.Action == InspectBudgetCash {
		return transaction(ctx, h.db.View, func(tx household.Reader) (BudgetCashSelection, error) {
			selection, err := invest.InspectBudgetCash(tx, req.Scenario, req.Month, time.Now())
			if err != nil {
				return BudgetCashSelection{}, err
			}
			return budgetCashSelectionFromInvest(selection), nil
		})
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (BudgetCashSelection, error) {
		selection, err := invest.SelectBudgetCash(tx, req.Scenario, string(req.Action), req.Month, time.Now(), req.Revision)
		if err != nil {
			return BudgetCashSelection{}, err
		}
		return budgetCashSelectionFromInvest(selection), nil
	})
}

func budgetCashSelectionFromInvest(selection invest.CashSelection) BudgetCashSelection {
	out := BudgetCashSelection{Revision: selection.Revision, Scenario: selection.Scenario, Linked: selection.Linked}
	if o := selection.Observation; o != nil {
		out.Observation = Observation[BudgetCashEvidence]{value: BudgetCashEvidence{
			Selector: o.Selector, Kind: o.Kind, AsOf: o.AsOf, Amount: USDFromCents(o.Cents),
		}, known: true}
	}
	return out
}
