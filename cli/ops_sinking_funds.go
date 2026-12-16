package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.SinkingFundTargetsRequest, planning.SinkingFundTargetsResult](
		"budget",
		"sinking-fund-targets",
		"Compute steady-state and catch-up monthly sinking-fund reserve targets and cash-flow shock alerts for upcoming quarterly and annual bills without mutating household state.",
		"read",
	))
	registerOperationDispatcher(dispatchSinkingFundsOp)
	registerOperationSchema("sinking-fund-targets", sinkingFundTargetsSchema)
}

func dispatchSinkingFundsOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "sinking-fund-targets":
		var q planning.SinkingFundTargetsRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SinkingFundTargets(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}

func sinkingFundTargetsSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	datePattern := `^(19|20|21)[0-9]{2}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$`
	nonNegativeUSD := func() schema {
		return schema{"allOf": []schema{
			planwire.USDSchema(),
			{"properties": schema{"amount": schema{"type": "string", "pattern": `^([^-]|-0(\.0{1,2})?$)`}}},
		}}
	}

	if request {
		fields["date"] = schema{"type": "string", "format": "date", "pattern": datePattern}
		fields["horizonMonths"] = schema{"type": "integer", "minimum": 1, "maximum": 36}
		return
	}

	fields["date"] = schema{"type": "string", "format": "date"}
	fields["horizonMonths"] = schema{"type": "integer", "minimum": 1, "maximum": 36}
	fields["horizonThrough"] = schema{"type": "string", "format": "date"}
	fields["completeness"] = schema{"type": "string", "enum": []string{"complete", "partial"}}
	fields["missingInputs"] = schema{
		"type": "array",
		"items": schema{
			"type": "string",
			"enum": []string{"opening_cash", "cash_coverage"},
		},
	}
	fields["totalSteadyStateMonthly"] = nonNegativeUSD()

	itemFields := fields["items"].(schema)["items"].(schema)["properties"].(schema)
	itemFields["billId"] = schema{"type": "string", "minLength": 1}
	itemFields["name"] = schema{"type": "string", "minLength": 1}
	itemFields["category"] = schema{"type": "string", "minLength": 1}
	itemFields["frequency"] = schema{"type": "string", "enum": []string{"quarterly", "annual"}}
	itemFields["cycleMonths"] = schema{"type": "integer", "enum": []int{3, 12}}
	itemFields["nextDueDate"] = schema{"type": "string", "format": "date"}
	itemFields["usualAmount"] = nonNegativeUSD()
	itemFields["nextAmount"] = nonNegativeUSD()
	itemFields["opportunities"] = schema{"type": "integer", "minimum": 1}
	itemFields["steadyStateMonthly"] = nonNegativeUSD()
	itemFields["status"] = schema{
		"type": "string",
		"enum": []string{
			"funded",
			"covered_by_commitments",
			"on_track",
			"catch_up_needed",
			"imminent_shortfall",
			"cash_unavailable",
		},
	}

	alertFields := fields["alerts"].(schema)["items"].(schema)["properties"].(schema)
	alertFields["kind"] = schema{
		"type": "string",
		"enum": []string{
			"imminent_shortfall",
			"catch_up_spike",
			"unassigned_shortfall",
			"uncategorized_bill",
		},
	}
	alertFields["severity"] = schema{"type": "string", "enum": []string{"high", "warning", "info"}}
	alertFields["billId"] = schema{"type": "string", "minLength": 1}
	alertFields["category"] = schema{"type": "string", "minLength": 1}
	alertFields["dueDate"] = schema{"type": "string", "format": "date"}
	alertFields["message"] = schema{"type": "string", "minLength": 1}
}
