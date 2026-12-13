package cli

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

type savedForecastRequest struct {
	Scenario string `json:"scenario"`
	Months   int    `json:"months"`
}

type savedReceiptRequest struct {
	ReimbursementClaims   *planning.ReimbursementClaimsSelection `json:"reimbursementClaims,omitempty"`
	BrokerageAllocation   *planning.BrokerageAllocationPolicy    `json:"brokerageAllocation,omitempty"`
	LoanLiabilities       []planning.LoanRegisterRequest         `json:"loanLiabilities,omitempty"`
	CardLiabilities       []planning.CardLiabilitySelection      `json:"cardLiabilities,omitempty"`
	Scenario              string                                 `json:"scenario"`
	Months                int                                    `json:"months"`
	AccountIDs            []string                               `json:"accountIds,omitempty"`
	ExpectedRevisions     map[string]planning.Revision           `json:"expectedRevisions,omitempty"`
	ExpectedSourceVersion *planning.ForecastSourceVersion        `json:"expectedSourceVersion,omitempty"`
}

type reviewRequest struct {
	Scenario string `json:"scenario"`
	AsOf     string `json:"asOf"`
}

type scenarioRequest struct {
	Scenario string          `json:"scenario"`
	Plan     json.RawMessage `json:"plan"`
}

type listScenariosRequest struct {
	IncludeArchived bool `json:"includeArchived,omitempty"`
}

type scenarioIDRequest struct {
	Scenario string `json:"scenario"`
}

type forkScenarioRequest struct {
	Source   string            `json:"source"`
	Target   string            `json:"target"`
	Revision planning.Revision `json:"revision"`
}

type editScenarioRequest struct {
	Scenario string            `json:"scenario"`
	Revision planning.Revision `json:"revision"`
	Path     string            `json:"path"`
	Value    json.RawMessage   `json:"value"`
}

type compareScenariosRequest struct {
	Baseline    string `json:"baseline"`
	Alternative string `json:"alternative"`
	Months      int    `json:"months"`
}

type scenarioRevisionRequest struct {
	Scenario string            `json:"scenario"`
	Revision planning.Revision `json:"revision"`
}

func legacyExpectedRevisions(expected map[string]planning.Revision) (map[string]int64, error) {
	if len(expected) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(expected))
	for id := range expected {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	out := make(map[string]int64, len(expected))
	for _, id := range keys {
		rev := expected[id]
		if rev == "" || rev == "0" {
			return nil, contractjson.At("expectedRevisions", contractjson.At(id, errors.New("supply the observed revision")))
		}
		if n, err := strconv.ParseInt(string(rev), 10, 64); err == nil && n > 0 && planning.RevisionFromInt64(n) == rev {
			out[id] = n
		} else {
			out[id] = math.MaxInt64
		}
	}
	return out, nil
}

func dispatchScenarioOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "use-budget-cash":
		var q planning.BudgetCashRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.UseBudgetCash(ctx, q) })
		return res, err, true
	case "saved-forecast-receipt":
		var q savedReceiptRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			if q.ReimbursementClaims != nil || q.BrokerageAllocation != nil || q.AccountIDs != nil || q.ExpectedRevisions != nil || q.CardLiabilities != nil || q.LoanLiabilities != nil || q.ExpectedSourceVersion != nil {
				legacyExpected, err := legacyExpectedRevisions(q.ExpectedRevisions)
				if err != nil {
					return nil, err
				}
				return h.ForecastWithAccountsReceipt(ctx, planning.InventoryForecastRequest{ReimbursementClaims: q.ReimbursementClaims, BrokerageAllocation: q.BrokerageAllocation, Scenario: q.Scenario, Months: q.Months, CardLiabilities: q.CardLiabilities, LoanLiabilities: q.LoanLiabilities, AccountIDs: q.AccountIDs, ExpectedRevisions: legacyExpected, ExpectedSourceVersion: q.ExpectedSourceVersion})
			}
			return h.ForecastWithReceipt(ctx, q.Scenario, q.Months)
		})
		return res, err, true
	case "saved-backtest":
		var q planning.SavedBacktestRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.Backtest(ctx, q) })
		return res, err, true
	case "saved-spending-paths":
		var q planning.SavedSpendingPathsRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SimulateSpendingPaths(ctx, q) })
		return res, err, true
	case "saved-forecast", "saved-forecast-summary":
		var q savedForecastRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			rows, err := h.Forecast(ctx, q.Scenario, q.Months)
			if err == nil && op == "saved-forecast-summary" {
				return planning.SummarizeForecast(rows)
			}
			return rows, err
		})
		return res, err, true
	case "household-opportunity-brief":
		var q planning.OpportunityBriefRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.OpportunityBrief(ctx, q) })
		return res, err, true
	case "household-changes":
		var q planning.HouseholdChangesRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.StateChanges(ctx, q) })
		return res, err, true
	case "household-state":
		var q struct{}
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.StateSummary(ctx) })
		return res, err, true
	case "verify-household":
		var q struct{}
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.Verify(ctx) })
		return res, err, true
	case "review":
		var q reviewRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.Review(ctx, q.Scenario, q.AsOf) })
		return res, err, true
	case "list-scenarios":
		var q listScenariosRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ListScenarios(ctx, q.IncludeArchived) })
		return res, err, true
	case "get-scenario", "extract-scenario":
		var q scenarioIDRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			if op == "extract-scenario" {
				return h.ExtractScenario(ctx, q.Scenario)
			}
			return h.GetScenario(ctx, q.Scenario)
		})
		return res, err, true
	case "fork-scenario":
		var q forkScenarioRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ForkScenario(ctx, q.Source, q.Target, q.Revision) })
		return res, err, true
	case "edit-scenario":
		var q editScenarioRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.EditScenario(ctx, q.Scenario, q.Revision, q.Path, q.Value)
		})
		return res, err, true
	case "compare-scenarios":
		var q compareScenariosRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.CompareScenarios(ctx, q.Baseline, q.Alternative, q.Months)
		})
		return res, err, true
	case "archive-scenario":
		var q scenarioRevisionRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ArchiveScenario(ctx, q.Scenario, q.Revision) })
		return res, err, true
	case "create-scenario":
		var q scenarioRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			created, err := h.CreateScenarioDocument(ctx, q.Scenario, q.Plan)
			if _, ok := planning.InputPointer(err); ok {
				err = contractjson.At("plan", err)
			}
			return scenarioRevisionRequest{Scenario: created.Scenario, Revision: created.Revision}, err
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
