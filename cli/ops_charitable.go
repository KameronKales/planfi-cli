package cli

import (
	"context"
	"encoding/json"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.CharitableGivingComparisonRequest, planning.CharitableGivingComparisonResult](
		"forecast",
		"compare-charitable-giving",
		"Compare equal-horizon charitable giving strategies (annual cash, appreciated long-term brokerage lots, DAF bunching, and IRA QCDs) under 2026+ OBBBA federal tax rules, inline or with read-only household hydration.",
		"read",
	))
	registerOperationDispatcher(dispatchCharitableOp)
}

func dispatchCharitableOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "compare-charitable-giving":
		var q planning.CharitableGivingComparisonRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		if charitableRequestNeedsHousehold(q) {
			res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
				return h.CompareCharitableGiving(ctx, q)
			})
			return res, err, true
		}
		res, err := planning.CompareCharitableGiving(ctx, q)
		return res, err, true
	default:
		return nil, nil, false
	}
}

func charitableRequestNeedsHousehold(q planning.CharitableGivingComparisonRequest) bool {
	return (q.IncludeHouseholdBrokerageLots != nil && *q.IncludeHouseholdBrokerageLots) ||
		len(q.BrokerageAccountIDs) > 0 ||
		len(q.IRAAccountIDs) > 0 ||
		q.ScenarioID != ""
}
