package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.MonthEndSweepReviewRequest, planning.MonthEndSweepReviewResult](
		"budget",
		"month-end-sweep-review",
		"Compose month-end closing cash, next-open-month quote date resolution, outstanding card statements, reserve breakdown, and sweep readiness without mutating household state.",
		"read",
	))
	registerOperationDispatcher(dispatchSweepReviewOp)
	registerOperationSchema("month-end-sweep-review", monthEndSweepReviewSchema)
}

func dispatchSweepReviewOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "month-end-sweep-review":
		var q planning.MonthEndSweepReviewRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.MonthEndSweepReview(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}

func monthEndSweepReviewSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	monthPattern := `^(19|20|21)[0-9]{2}-(0[1-9]|1[0-2])$`
	if request {
		fields["month"] = schema{"type": "string", "pattern": monthPattern}
		fields["throughDate"] = schema{"type": "string", "format": "date"}
		fields["quoteDate"] = schema{"type": "string", "format": "date"}
		fields["reserveFloor"].(schema)["description"] = "Optional nonnegative unassigned cash reserve floor in USD. Omit to inherit the active HouseholdMandate cashReserveFloor."
		fields["shareBps"] = schema{"type": "integer", "minimum": 0, "maximum": 10000, "description": "Percentage in basis points, e.g. 5000 means 50 percent."}
		return
	}
	fields["month"] = schema{"type": "string", "pattern": monthPattern}
	fields["readiness"] = schema{"type": "string", "enum": []string{"ready", "provisional", "incomplete"}}
	fields["quoteDate"] = schema{"type": "string", "format": "date"}
	fields["quoteDateReason"] = schema{"type": "string", "enum": []string{"month_end", "next_open_month", "explicit"}}
	fields["throughDate"] = schema{"type": "string", "format": "date"}
	fields["fundingAccountStatus"] = schema{"type": "string", "enum": []string{"unavailable", "checked"}}
	fields["reserveBasis"] = schema{"type": "string", "const": "unassigned_cash"}

	closeProps := fields["close"].(schema)["properties"].(schema)
	closeProps["month"] = schema{"type": "string", "pattern": monthPattern}
	closeProps["closingDate"] = schema{"type": "string", "format": "date"}
	closeProps["closingSource"] = schema{"type": "string", "enum": []string{"reconciled", "projected", "unknown"}}

	destProps := fields["destination"].(schema)["properties"].(schema)
	destProps["status"] = schema{"type": "string", "enum": []string{"selected", "missing"}}

	coverageProps := fields["cashCoverage"].(schema)["properties"].(schema)
	coverageProps["status"] = schema{"type": "string", "enum": []string{"complete", "incomplete"}}
	for _, key := range []string{"from", "through", "firstUncoveredDate"} {
		coverageProps[key] = schema{"type": "string", "format": "date"}
	}

	for _, arrKey := range []string{"outstandingStatements", "cardInputs"} {
		cardProps := fields[arrKey].(schema)["items"].(schema)["properties"].(schema)
		cardProps["status"] = schema{"type": "string", "enum": []string{"entered", "entered_zero", "estimated", "missing"}}
		cardProps["paymentDate"] = schema{"type": "string", "format": "date"}
		cardProps["statementCloseDate"] = schema{"type": "string", "format": "date"}
	}

	fields["missingInputs"] = schema{
		"type": "array",
		"items": schema{
			"type": "string",
			"enum": []string{"cash_coverage", "destination_account", "funding_source", "opening_cash"},
		},
	}

	breakdownProps := fields["breakdown"].(schema)["properties"].(schema)
	breakdownProps["limitingDate"] = schema{"type": "string", "format": "date"}
	breakdownProps["reserveBasis"] = schema{"type": "string", "const": "unassigned_cash"}
	breakdownProps["shareBps"] = schema{"type": "integer", "minimum": 0, "maximum": 10000}
	breakdownProps["operatingCashLimit"].(schema)["properties"].(schema)["date"] = schema{"type": "string", "format": "date"}
	breakdownProps["fundingAccountStatus"] = schema{"type": "string", "enum": []string{"unavailable", "checked"}}
	breakdownProps["limitingConstraint"] = schema{"type": "string", "enum": []string{"household", "source", "both"}}

	investableSurplusResultSchema(fields["quote"].(schema), false)

	mandateSchema := fields["mandateApplied"].(schema)
	mandateSchema["description"] = "Provenance recorded when reserveFloor was hydrated from the active HouseholdMandate; omitted when reserveFloor was supplied explicitly."
	mandateProps := mandateSchema["properties"].(schema)
	mandateProps["revision"] = schema{"type": "string", "pattern": `^[1-9][0-9]*$`}
	mandateProps["effectiveAt"] = schema{"type": "string", "format": "date"}
	mandateProps["hydratedFields"] = schema{
		"type":        "array",
		"minItems":    1,
		"uniqueItems": true,
		"items":       schema{"type": "string", "enum": []string{"reserveFloor"}},
	}
}
