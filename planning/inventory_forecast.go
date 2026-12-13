package planning

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
)

// InventoryForecastRequest selects dated inventory balances as opening amounts
// for one projection of a saved scenario. The selection is not persisted.
type InventoryForecastRequest struct {
	ReimbursementClaims   *ReimbursementClaimsSelection `json:"reimbursementClaims,omitempty"`
	BrokerageAllocation   *BrokerageAllocationPolicy    `json:"brokerageAllocation,omitempty"`
	LoanLiabilities       []LoanRegisterRequest         `json:"loanLiabilities,omitempty"`
	CardLiabilities       []CardLiabilitySelection      `json:"cardLiabilities,omitempty"`
	Scenario              string                        `json:"scenario"`
	AccountIDs            []string                      `json:"accountIds,omitempty"`
	ExpectedRevisions     map[string]Revision           `json:"expectedRevisions,omitempty"`
	Months                int                           `json:"months"`
	ExpectedSourceVersion *ForecastSourceVersion        `json:"expectedSourceVersion,omitempty"`
}

// BrokerageAllocationPolicy separates explicitly classified cash from the
// remainder of the brokerage portfolio. CashAnnualReturn is a decimal rate net of fees.
type BrokerageAllocationPolicy struct {
	CashAnnualReturn float64 `json:"cashAnnualReturn"`
}

func (p *BrokerageAllocationPolicy) UnmarshalJSON(raw []byte) error {
	type wire BrokerageAllocationPolicy
	return contractjson.Object(raw, (*wire)(p))
}

// BrokerageOpening reports where the statement went. Unclassified is the part
// of Invested without an identified asset class, including any unitemized balance.
type BrokerageOpening struct {
	SettledCash  USD `json:"settledCash"`
	Invested     USD `json:"invested"`
	Unclassified USD `json:"unclassified"`
}

// InventoryForecastSource identifies the exact statement balance used at a
// JSON Pointer into the effective planning document.
type InventoryForecastSource struct {
	DesignatedRothBasis    *USD              `json:"designatedRothBasis,omitempty"`
	DesignatedRothBalance  *USD              `json:"designatedRothBalance,omitempty"`
	BrokerageAllocation    *BrokerageOpening `json:"brokerageAllocation,omitempty"`
	ReconciliationRevision Revision          `json:"reconciliationRevision,omitempty"`
	Kind                   string            `json:"kind,omitempty"`
	AccountID              string            `json:"accountId"`
	Employer               string            `json:"employer,omitempty"`
	AsOf                   string            `json:"asOf"`
	Revision               Revision          `json:"revision"`
	Amount                 USD               `json:"amount"`
	Target                 string            `json:"target"`
}

// ForecastBudgetSource identifies the effective linked or copied cash observation.
type ForecastBudgetSource struct {
	Selector string `json:"selector"`
	Kind     string `json:"kind"`
	AsOf     string `json:"asOf"`
	Amount   USD    `json:"amount"`
	// Revision identifies the contents of the observed balance, including date and selector.
	Revision Revision `json:"revision"`
}

// ForecastSourceVersion identifies the scenario, effective Budget observation and
// selected statement revisions for this household. Pass it back unchanged to
// accept a fresh calculation only while those sources still match a prior preview.
type ForecastSourceVersion struct {
	ContentDigest      string              `json:"contentDigest"`
	Scenario           string              `json:"scenario"`
	ScenarioRevision   Revision            `json:"scenarioRevision"`
	BudgetCashRevision Revision            `json:"budgetCashRevision"` // Empty when the scenario uses its own cash.
	AccountRevisions   map[string]Revision `json:"accountRevisions"`
}

type InventoryForecastResult struct {
	BudgetExpenseSchedule *BudgetExpenseSchedule    `json:"budgetExpenseSchedule,omitempty"`
	SourceVersion         ForecastSourceVersion     `json:"sourceVersion"`
	BudgetCashSource      *ForecastBudgetSource     `json:"budgetCashSource,omitempty"`
	Scenario              string                    `json:"scenario"`
	ScenarioRevision      Revision                  `json:"scenarioRevision"`
	Sources               []InventoryForecastSource `json:"sources"`
	Rows                  []MonthBalance            `json:"rows"`
}

// ForecastWithAccounts reads the saved scenario, effective Budget cash, market
// data and selected account revisions in one household snapshot. Brokerage
// statements collectively replace the opening stock balance. An IRA statement
// replaces only its corresponding modeled account's prior December balance.
func (h *Household) ForecastWithAccounts(ctx context.Context, q InventoryForecastRequest) (InventoryForecastResult, error) {
	inputs, result, err := h.inventoryInputs(ctx, q, nil)
	if err != nil {
		return InventoryForecastResult{}, err
	}
	rows, err := project(ctx, inputs.Scenario.Input, q.Months, inputs.History)
	if err != nil {
		return InventoryForecastResult{}, err
	}
	result.Rows = rows
	return result, nil
}

// Canonicalize selection order so presenting the same statements in another
// order has no effect. Bind their amounts as well as their local revisions.
func forecastContentDigest(plan json.RawMessage, selected []InventoryForecastSource) (string, error) {
	sources := slices.Clone(selected)
	slices.SortFunc(sources, func(a, b InventoryForecastSource) int {
		if c := cmp.Compare(a.AccountID, b.AccountID); c != 0 {
			return c
		}
		return cmp.Compare(a.Target, b.Target)
	})
	encoded, err := json.Marshal(struct {
		Plan    json.RawMessage
		Sources []InventoryForecastSource
	}{plan, sources})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(encoded)), nil
}

func (h *Household) inventoryInputs(ctx context.Context, q InventoryForecastRequest, evidence *invest.MarketEvidence) (invest.ForecastInputs, InventoryForecastResult, error) {
	var result InventoryForecastResult
	if err := validScenarioID(q.Scenario); err != nil {
		return invest.ForecastInputs{}, result, contractjson.At("scenario", err)
	}
	if err := validateMonths(q.Months); err != nil {
		return invest.ForecastInputs{}, result, err
	}
	var sources []InventoryForecastSource
	var cash *ForecastBudgetSource
	inputs, err := transaction(ctx, h.db.View, func(tx household.Reader) (invest.ForecastInputs, error) {
		inputs, err := invest.ScenarioInputs(tx, h.path, q.Scenario, time.Now().UTC(), evidence)
		if err != nil {
			if q.ExpectedSourceVersion != nil && errors.Is(err, budget.ErrExpenseSource) {
				return inputs, fmt.Errorf("%w: %v", staleForecastSource("Budget expense"), err)
			}
			return inputs, err
		}
		plan, err := decodeStoredPlan(inputs.Scenario.Input)
		if err != nil {
			return inputs, err
		}
		if len(q.AccountIDs) == 0 && len(q.CardLiabilities) == 0 && len(q.LoanLiabilities) == 0 && q.ReimbursementClaims == nil && plan.BudgetExpenseSchedule == nil {
			if q.ExpectedSourceVersion != nil {
				return inputs, staleForecastSource("account or Budget expense selection")
			}
			return inputs, contractjson.At("accountIds", errors.New("select at least one inventory account ID, reconciled card, lender liability, reimbursement claim or linked Budget expense"))
		}
		var cashRevision Revision
		if obs := invest.EffectiveBudgetCash(inputs.Scenario.Input); obs != nil {
			encoded, err := json.Marshal(obs)
			if err != nil {
				return inputs, err
			}
			cashRevision = Revision(fmt.Sprintf("sha256:%x", sha256.Sum256(encoded)))
			cash = &ForecastBudgetSource{Selector: obs.Selector, Kind: obs.Kind, AsOf: obs.AsOf, Amount: USDFromCents(obs.Cents), Revision: cashRevision}
		}
		if v := q.ExpectedSourceVersion; v != nil {
			switch {
			case v.Scenario != inputs.Scenario.ID || v.ScenarioRevision != RevisionFromInt64(inputs.Scenario.Revision):
				return inputs, staleForecastSource("scenario")
			case v.BudgetCashRevision != cashRevision:
				return inputs, staleForecastSource("effective Budget cash")
			case len(v.AccountRevisions) != len(q.AccountIDs):
				return inputs, staleForecastSource("account selection")
			}
		}
		sources, err = applyInventorySelection(ctx, tx, &plan, q)
		if err != nil {
			return inputs, err
		}
		if len(q.CardLiabilities) > 0 {
			selected, err := applyCardLiabilities(ctx, tx, &plan, q.CardLiabilities)
			if err != nil && q.ExpectedSourceVersion != nil && ctx.Err() == nil && errors.Is(err, ErrInvalidInput) {
				return inputs, fmt.Errorf("%w: %s", staleForecastSource("card statement"), err)
			}
			if err != nil {
				return inputs, err
			}
			if len(sources) > 0 && sources[0].AsOf != selected[0].AsOf {
				return inputs, errors.New("investment and card statements must close on the same date")
			}
			sources = append(sources, selected...)
		}
		if len(q.LoanLiabilities) > 0 {
			sources, err = applyLoanLiabilities(ctx, tx, &plan, q.LoanLiabilities, sources)
			if err != nil {
				return inputs, err
			}
			if cash == nil {
				return inputs, errors.New("select dated Budget cash before forecasting lender liabilities")
			}
		}
		if q.ReimbursementClaims != nil {
			sources, err = applyClaimReceivables(ctx, tx, &plan, *q.ReimbursementClaims, sources)
			if err != nil {
				if q.ExpectedSourceVersion != nil && errors.Is(err, ErrInvalidInput) {
					return inputs, fmt.Errorf("%w: %v", staleForecastSource("reimbursement claims"), err)
				}
				return inputs, contractjson.At("reimbursementClaims", err)
			}
		}
		if plan.BudgetExpenseSchedule != nil && len(sources) > 0 {
			first, _ := time.Parse("2006-01", plan.BudgetExpenseSchedule.FirstMonth)
			if sources[0].AsOf != first.AddDate(0, 0, -1).Format(time.DateOnly) {
				return inputs, contractjson.At("budgetExpenseSchedule.firstMonth", errors.New("select statements closing immediately before the first forecast month"))
			}
		}
		if len(q.CardLiabilities) > 0 && cash == nil {
			return inputs, errors.New("select dated Budget cash before forecasting reconciled card liabilities")
		}
		if cash != nil && len(sources) > 0 {
			cutoff := cash.AsOf
			if cash.Kind == "opening" {
				day, err := time.Parse(time.DateOnly, cash.AsOf)
				if err != nil {
					return inputs, err
				}
				cutoff = day.AddDate(0, 0, -1).Format(time.DateOnly)
			}
			if len(q.LoanLiabilities) > 0 && cutoff != sources[0].AsOf {
				return inputs, atItem("loanLiabilities", 0, fmt.Errorf("loan closes on %s but the selected Budget cash closes on %s", sources[0].AsOf, cutoff))
			}
			if q.ReimbursementClaims != nil && cutoff != q.ReimbursementClaims.Date {
				return inputs, contractjson.At("reimbursementClaims.date", fmt.Errorf("select claims at the Budget cash close %s", cutoff))
			}
			if len(q.AccountIDs) == 0 && cutoff != sources[0].AsOf {
				return inputs, atItem("cardLiabilities", 0, fmt.Errorf("card closes on %s but the selected Budget cash closes on %s", sources[0].AsOf, cutoff))
			}
			if cutoff != sources[0].AsOf {
				return inputs, atItem("accountIds", 0, fmt.Errorf("account %q closes on %s; Budget %s cash (%s) is dated %s. Select a statement at the same close (%s) or change the Budget selection", sources[0].AccountID, sources[0].AsOf, cash.Kind, cash.Selector, cash.AsOf, cutoff))
			}
		}
		inputs.Scenario.Input, err = plan.engineDocument()
		if err != nil {
			return inputs, err
		}
		digest, err := forecastContentDigest(inputs.Scenario.Input, sources)
		if err != nil {
			return inputs, err
		}
		if v := q.ExpectedSourceVersion; v != nil && v.ContentDigest != digest {
			return inputs, staleForecastSource("scenario, Budget expense or selected statement contents")
		}
		version := ForecastSourceVersion{Scenario: inputs.Scenario.ID, ScenarioRevision: RevisionFromInt64(inputs.Scenario.Revision),
			ContentDigest: digest, BudgetCashRevision: cashRevision, AccountRevisions: make(map[string]Revision, len(sources))}
		for _, source := range sources {
			if source.Kind == "reimbursement-claim" || source.Kind == "reconciled-card" || source.Kind == "lender-loan" {
				continue
			}
			version.AccountRevisions[source.AccountID] = source.Revision
		}
		result = InventoryForecastResult{BudgetExpenseSchedule: plan.BudgetExpenseSchedule, SourceVersion: version, Scenario: version.Scenario, ScenarioRevision: version.ScenarioRevision, Sources: sources, BudgetCashSource: cash}
		return inputs, nil
	})
	return inputs, result, err
}

func staleForecastSource(source string) error {
	return fmt.Errorf("%w: %s differs from the reviewed forecast. Refresh the forecast and review its sourceVersion before accepting it", ErrRevisionConflict, source)
}

func applyInventorySelection(ctx context.Context, tx household.Reader, p *Plan, q InventoryForecastRequest) ([]InventoryForecastSource, error) {
	if err := validateExpectedRevisions("expectedRevisions", q.ExpectedRevisions); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(q.AccountIDs))
	sources := make([]InventoryForecastSource, 0, len(q.AccountIDs))
	var brokerage, settled USD
	hasBrokerage := false
	policy := q.BrokerageAllocation
	if policy != nil && (math.IsNaN(policy.CashAnnualReturn) || policy.CashAnnualReturn < -1 || policy.CashAnnualReturn > 1) {
		return nil, contractjson.At("brokerageAllocation", errors.New("use a decimal cash annual return between -1 and 1"))
	}
	const stockTarget = "/stocks/initialValue"
	for i, id := range q.AccountIDs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if seen[id] {
			return nil, atItem("accountIds", i, fmt.Errorf("account %q selected twice", id))
		}
		seen[id] = true
		if v := q.ExpectedSourceVersion; v != nil {
			if _, selected := v.AccountRevisions[id]; !selected {
				return nil, staleForecastSource("account selection")
			}
		}
		detail, err := readInvestmentAccount(tx, id)
		if err != nil {
			return nil, atItem("accountIds", i, fmt.Errorf("read account %q: %w", id, err))
		}
		if v := q.ExpectedSourceVersion; v != nil && v.AccountRevisions[id] != detail.Revision {
			return nil, staleForecastSource(fmt.Sprintf("investment account %q", id))
		}
		if rev, ok := q.ExpectedRevisions[id]; ok && rev != detail.Revision {
			return nil, &locatedError{
				pointer: "/expectedRevisions/" + contractjson.Escape(id),
				cause:   fmt.Errorf("%w: account %q has revision %s; review its current statement", ErrRevisionConflict, id, detail.Revision),
			}
		}
		a := detail.Account
		amount, known := a.Balance.Value()
		if !known {
			return nil, atItem("accountIds", i, fmt.Errorf("record a statement balance for %q before forecasting", id))
		}
		if len(sources) > 0 && a.AsOf != sources[0].AsOf {
			return nil, atItem("accountIds", i, errors.New("use balances from the same statement date"))
		}
		target, err := inventoryTarget(p, a, amount)
		if err != nil {
			return nil, atItem("accountIds", i, err)
		}
		source := InventoryForecastSource{
			AccountID: id, Employer: a.Employer, AsOf: a.AsOf, Revision: detail.Revision, Amount: amount, Target: target,
			DesignatedRothBalance: a.DesignatedRothBalance, DesignatedRothBasis: a.DesignatedRothBasis,
		}
		if target == stockTarget {
			hasBrokerage = true
			if policy != nil {
				allocation, err := classifyBrokerage(detail, amount)
				if err != nil {
					return nil, atItem("accountIds", i, err)
				}
				source.BrokerageAllocation = &allocation
				settled, err = addMoney(settled, allocation.SettledCash)
				if err != nil {
					return nil, atItem("accountIds", i, err)
				}
			}
			brokerage, err = addMoney(brokerage, amount)
			if err != nil {
				return nil, atItem("accountIds", i, err)
			}
			p.Stocks.InitialValue = brokerage
		}
		if detail.Transfer != nil {
			source.Kind = "transfer-estimate"
		} else if detail.Execution != nil {
			source.Kind = "trade-estimate"
		} else if detail.Dividend != nil {
			source.Kind = "dividend-estimate"
		} else if detail.Interest != nil {
			source.Kind = "interest-estimate"
		} else if detail.Split != nil {
			source.Kind = "split-estimate"
		}
		sources = append(sources, source)
	}
	if policy != nil {
		if !hasBrokerage {
			return nil, contractjson.At("brokerageAllocation", errors.New("select at least one brokerage account"))
		}
		p.Stocks.SettledCash = &StocksSettledCash{OpeningBalance: settled, AnnualReturn: policy.CashAnnualReturn}
	}
	for id := range q.ExpectedRevisions {
		if !seen[id] {
			return nil, contractjson.At("expectedRevisions", fmt.Errorf("account %q is not selected", id))
		}
	}
	return sources, nil
}

func classifyBrokerage(detail InvestmentAccountDetail, amount USD) (BrokerageOpening, error) {
	if detail.ItemizedValue.cents > amount.cents {
		return BrokerageOpening{}, fmt.Errorf("holding values for %q exceed the statement balance; reconcile the statement before projecting its allocation", detail.Account.ID)
	}
	opening := BrokerageOpening{Unclassified: USDFromCents(amount.cents - detail.ItemizedValue.cents)}
	for _, holding := range detail.Account.Holdings {
		switch {
		case holding.Lot == nil && settledUSD(holding):
			opening.SettledCash.cents += holding.Value.cents
		case holding.AssetClass == "":
			opening.Unclassified.cents += holding.Value.cents
		}
	}
	opening.Invested = USDFromCents(amount.cents - opening.SettledCash.cents)
	return opening, nil
}

// Household IRA rows have tax and owner assumptions independent of brokerage.
// Indexed paths report exactly which modeled balance an IRA statement replaces.
func inventoryTarget(p *Plan, a InvestmentAccount, amount USD) (string, error) {
	if cfg := p.HouseholdBenefits; cfg != nil {
		for i, modeled := range cfg.Accounts {
			if modeled.ID != a.ID {
				continue
			}
			if string(modeled.Kind) != a.Kind || len(a.Owners) != 1 || a.Owners[0] != modeled.OwnerID {
				return "", fmt.Errorf("account %q must have the same kind and owner in householdBenefits", a.ID)
			}
			if modeled.Employer != nil && *modeled.Employer != a.Employer {
				return "", fmt.Errorf("account %q must match the modeled employer %q", a.ID, *modeled.Employer)
			}
			if want := fmt.Sprintf("%04d-12-31", cfg.FirstCalendarYear-1); a.AsOf != want {
				return "", fmt.Errorf("account %q needs its %s statement for this scenario", a.ID, want)
			}
			if a.DesignatedRothBalance != nil || modeled.DesignatedRoth != nil {
				if a.DesignatedRothBalance == nil || modeled.DesignatedRoth == nil {
					return "", fmt.Errorf("account %q needs both a statement designatedRothBalance and a modeled designatedRoth breakdown; specify zero only when confirmed by the statement", a.ID)
				}
				cfg.Accounts[i].DesignatedRoth.OpeningBalance = *a.DesignatedRothBalance
				if a.DesignatedRothBasis != nil {
					cfg.Accounts[i].DesignatedRoth.OpeningBasis = a.DesignatedRothBasis
				}
			}
			cfg.Accounts[i].OpeningBalance = amount
			return fmt.Sprintf("/householdBenefits/accounts/%d/openingBalance", i), nil
		}
	}
	r := p.HouseholdRMD
	if r != nil {
		for i, ira := range r.Accounts {
			if ira.ID == nil || *ira.ID != a.ID {
				continue
			}
			if a.Kind != "traditional-ira" || ira.OwnerID == nil || len(a.Owners) != 1 || a.Owners[0] != *ira.OwnerID {
				return "", fmt.Errorf("account %q must match the traditional IRA kind and owner in the scenario", a.ID)
			}
			if err := checkIRAStatementDate(a, r); err != nil {
				return "", err
			}
			r.Accounts[i].PriorDecemberBalance = amount
			return fmt.Sprintf("/householdRmd/accounts/%d/priorDecemberBalance", i), nil
		}
		for i, roth := range r.RothAccounts {
			if roth.ID != a.ID {
				continue
			}
			if a.Kind != "roth-ira" || len(a.Owners) != 1 || a.Owners[0] != roth.OwnerID {
				return "", fmt.Errorf("account %q must match the Roth IRA kind and owner in the scenario", a.ID)
			}
			if err := checkIRAStatementDate(a, r); err != nil {
				return "", err
			}
			r.RothAccounts[i].OpeningBalance = amount
			return fmt.Sprintf("/householdRmd/rothAccounts/%d/openingBalance", i), nil
		}
	}
	switch a.Kind {
	case "brokerage":
		if p.Stocks.SettledCash != nil || len(p.Stocks.IndividualHoldings) > 0 || p.Stocks.Statement != nil || p.Stocks.BudgetTransferAsOf != nil {
			return "", errors.New("use a scenario without a separate settled-cash allocation, brokerage holdings, a reconciled statement or posted brokerage transfers before selecting inventory brokerage balances")
		}
		return "/stocks/initialValue", nil
	case "401k", "hsa":
		return "", fmt.Errorf("model account %q in householdBenefits with the same kind, owner and ID before selecting it", a.ID)
	case "traditional-ira", "roth-ira":
		return "", fmt.Errorf("model account %q in householdRmd with the same ID and owner before selecting it", a.ID)
	default:
		return "", fmt.Errorf("account %q (%s) is available in inventory totals; forecasting supports brokerage, modeled traditional or Roth IRAs, pretax 401(k)s and HSAs", a.ID, a.Kind)
	}
}

func checkIRAStatementDate(a InvestmentAccount, r *HouseholdRMD) error {
	want := fmt.Sprintf("%04d-12-31", r.FirstCalendarYear-1)
	if a.AsOf != want {
		return fmt.Errorf("account %q needs its %s statement for this scenario", a.ID, want)
	}
	return nil
}
