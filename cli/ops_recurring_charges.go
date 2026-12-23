package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.DetectRecurringChargesRequest, planning.DetectRecurringChargesReport](
		"budget",
		"detect-recurring-charges",
		"Detect unscheduled recurring charges (biweekly, monthly, quarterly, annual) and subscription price creep from imported bank postings without mutating household state.",
		"read",
	))
	registerOperationDispatcher(dispatchRecurringChargesOp)
	registerOperationSchema("detect-recurring-charges", detectRecurringChargesSchema)
}

func dispatchRecurringChargesOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "detect-recurring-charges":
		var q planning.DetectRecurringChargesRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.DetectRecurringCharges(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}

func detectRecurringChargesSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	nonNegativeUSD := func() schema {
		return schema{"allOf": []schema{
			planwire.USDSchema(),
			{"properties": schema{"amount": schema{"type": "string", "pattern": `^([^-]|-0(\.0{1,2})?$)`}}},
		}}
	}

	if request {
		fields["asOf"] = schema{
			"oneOf": []schema{
				{"type": "string", "const": ""},
				{
					"type":    "string",
					"format":  "date",
					"pattern": `^(19|20|21)[0-9]{2}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$`,
				},
			},
		}
		fields["lookbackMonths"] = schema{"type": "integer", "minimum": 2, "maximum": 36}
		fields["destination"] = schema{"type": "string", "pattern": `^(\S(.*\S)?)?$`}
		fields["includeScheduled"] = schema{"type": "boolean"}
		return
	}

	fields["fromDate"] = schema{"type": "string", "format": "date"}
	fields["asOf"] = schema{"type": "string", "format": "date"}
	fields["lookbackMonths"] = schema{"type": "integer", "minimum": 2, "maximum": 36}
	fields["destination"] = schema{"type": "string", "minLength": 1}
	fields["evidenceStatus"] = schema{"type": "string", "enum": []string{"complete", "insufficient_history", "no_bank_postings"}}
	fields["scannedPostingCount"] = schema{"type": "integer", "minimum": 0}
	fields["suppressedScheduled"] = schema{"type": "integer", "minimum": 0}
	fields["totalAnnualizedCost"] = nonNegativeUSD()
	fields["totalAnnualizedCreep"] = planwire.USDSchema()

	candSchema := fields["candidates"].(schema)["items"].(schema)
	candFields := candSchema["properties"].(schema)
	candFields["merchant"] = schema{"type": "string", "minLength": 1}
	candFields["destination"] = schema{"type": "string", "minLength": 1}
	candFields["cadence"] = schema{"type": "string", "enum": []string{"biweekly", "monthly", "quarterly", "annual"}}
	candFields["medianIntervalDays"] = schema{"type": "integer", "minimum": 12}
	candFields["occurrences"] = schema{"type": "integer", "minimum": 2}
	candFields["firstDate"] = schema{"type": "string", "format": "date"}
	candFields["firstAmount"] = nonNegativeUSD()
	candFields["latestDate"] = schema{"type": "string", "format": "date"}
	candFields["latestAmount"] = nonNegativeUSD()
	candFields["averageAmount"] = nonNegativeUSD()
	candFields["priceStatus"] = schema{"type": "string", "enum": []string{"unchanged", "increased", "decreased"}}
	candFields["activityStatus"] = schema{"type": "string", "enum": []string{"active", "stale_or_canceled"}}
	candFields["priceDelta"] = planwire.USDSchema()
	candFields["priceDeltaBps"] = schema{"type": "integer"}
	candFields["estimatedAnnualCost"] = nonNegativeUSD()
	candFields["annualizedPriceDelta"] = planwire.USDSchema()
	candFields["nextExpectedDate"] = schema{"type": "string", "format": "date"}
	candFields["scheduledEntryId"] = schema{"type": "string", "minLength": 1}
	candFields["fitIds"] = schema{
		"type":     "array",
		"minItems": 2,
		"items":    schema{"type": "string", "minLength": 1},
	}
}
