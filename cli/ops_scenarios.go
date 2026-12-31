package cli

import (
	"context"
	"encoding/json"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[scenarioRevisionRequest, planning.ScenarioInfo]("scenarios", "archive-scenario", "Archive a saved scenario at its observed revision.", "write"))
	registerOperation(operation[compareScenariosRequest, planning.ForecastComparison]("scenarios", "compare-scenarios", "Compare two saved scenarios over the same horizon.", "read"))
	registerOperation(operation[scenarioRequest, scenarioRevisionRequest]("scenarios", "create-scenario", "Create an investment scenario with a canonical plan.", "write"))
	registerOperation(operation[editScenarioRequest, planning.ScenarioInfo]("scenarios", "edit-scenario", "Edit one plan field at the observed scenario revision.", "write"))
	registerOperation(operation[scenarioIDRequest, planning.Plan]("scenarios", "extract-scenario", "Export a plan with its current effective cash.", "read"))
	registerOperation(operation[forkScenarioRequest, planning.ScenarioInfo]("scenarios", "fork-scenario", "Create an independent alternative from a saved revision.", "write"))
	registerOperation(operation[scenarioIDRequest, planning.ScenarioRecord]("scenarios", "get-scenario", "Read a saved plan, revision and selected cash source.", "read"))
	registerOperation(operation[listScenariosRequest, []planning.ScenarioInfo]("scenarios", "list-scenarios", "List active scenarios or include archived scenarios.", "read"))
	registerOperation(operation[planning.OpportunityBriefRequest, planning.OpportunityBriefResult]("scenarios", "household-opportunity-brief", "Read a snapshot-consistent, urgency-prioritized household opportunity brief with per-section completeness across available domains.", "read"))
	registerOperation(operation[planning.HouseholdChangesRequest, planning.HouseholdChangesResult]("scenarios", "household-changes", "Poll incremental multi-domain household changes since a prior HouseholdState snapshot.", "read"))
	registerOperation(operation[struct{}, planning.HouseholdState]("scenarios", "household-state", "Read deterministic revision markers across all household domains in one snapshot.", "read"))
	registerOperation(operation[struct{}, planning.HouseholdVerification]("scenarios", "verify-household", "Verify JSON payloads and cross-collection referential integrity across all household collections without mutating state.", "read"))
	registerOperation(operation[reviewRequest, planning.Review]("scenarios", "review", "Preview a dated household review.", "read"))
	registerOperation(operation[planning.SavedBacktestRequest, planning.SavedBacktestResult]("scenarios", "saved-backtest", "Run rolling historical retirement backtesting against a saved scenario and its effective household inputs.", "read"))
	registerOperation(operation[savedForecastRequest, []planning.MonthBalance]("scenarios", "saved-forecast", "Project a saved scenario with its household inputs.", "read"))
	registerOperation(operation[savedReceiptRequest, planning.ForecastReceipt]("scenarios", "saved-forecast-receipt", "Capture portable forecast inputs. With selected accounts, expectedSourceVersion checks the sources you reviewed.", "read"))
	registerOperation(operation[savedForecastRequest, planning.ForecastSummary]("scenarios", "saved-forecast-summary", "Summarize funding and liquidity for a saved scenario.", "read"))
	registerOperation(operation[planning.SavedSpendingPathsRequest, planning.SavedSpendingPathsResult]("scenarios", "saved-spending-paths", "Run seeded sequence-of-returns stress tests against a saved scenario and its effective household inputs.", "read"))
	registerOperation(operation[planning.BudgetCashRequest, planning.BudgetCashSelection]("scenarios", "use-budget-cash", "Inspect, link, copy or unlink Budget cash for a scenario.", "action-dependent"))
	registerOperationDispatcher(dispatchScenarioOp)
	registerOperationSchema("use-budget-cash", useBudgetCashContractSchema)
	registerOperationSchema("household-changes", householdChangesContractSchema)
}

func householdChangesContractSchema(root schema, request bool) {
	if !request {
		return
	}
	props, ok := root["properties"].(schema)
	if !ok {
		return
	}
	since, ok := props["since"].(schema)
	if !ok {
		return
	}
	reqFields, ok := since["required"].([]string)
	if !ok {
		return
	}
	filtered := make([]string, 0, len(reqFields))
	for _, field := range reqFields {
		switch field {
		case "closePolicy", "standingAuthorizations", "standingAuthUsages":
			continue
		}
		filtered = append(filtered, field)
	}
	since["required"] = filtered
}

func useBudgetCashContractSchema(root schema, request bool) {
	if !request {
		return
	}
	// The Go request treats empty selectors and an empty inspection revision
	// as omitted. Actual writes always require the observed scenario revision.
	revision := schema{"type": "string", "minLength": 1}
	emptyMonth := schema{"const": ""}
	root["oneOf"] = []schema{
		{"properties": schema{"action": schema{"const": "status"}, "month": emptyMonth, "revision": schema{"const": ""}}},
		{"properties": schema{"action": schema{"const": "unlink"}, "month": emptyMonth, "revision": revision}, "required": []string{"revision"}},
		{"properties": schema{"action": schema{"enum": []string{"link", "copy"}}, "revision": revision,
			"month": schema{"type": "string", "pattern": "^(|opening|current|latest|(19[0-9]{2}|20[0-9]{2}|21[0-9]{2})-(0[1-9]|1[0-2]))$"}}, "required": []string{"revision"}},
	}
}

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
				return h.ForecastWithAccountsReceipt(ctx, planning.InventoryForecastRequest{ReimbursementClaims: q.ReimbursementClaims, BrokerageAllocation: q.BrokerageAllocation, Scenario: q.Scenario, Months: q.Months, CardLiabilities: q.CardLiabilities, LoanLiabilities: q.LoanLiabilities, AccountIDs: q.AccountIDs, ExpectedRevisions: q.ExpectedRevisions, ExpectedSourceVersion: q.ExpectedSourceVersion})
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
