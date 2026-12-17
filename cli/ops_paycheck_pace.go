package cli

import (
	"context"
	"encoding/json"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.PaycheckPaceRequest, planning.PaycheckPaceResult](
		"forecast",
		"check-paycheck-pace",
		"Check mid-year U.S. W-2 paycheck federal tax withholding drift, IRC §6654 safe harbor, Form W-4 Step 4(c) adjustments, 401(k) deferral and employer-match cap-out pace, and IRC §223 HSA contribution pace.",
		"read",
	))
	registerOperationDispatcher(dispatchPaycheckPaceOp)
}

func dispatchPaycheckPaceOp(ctx context.Context, _ string, op string, raw []byte) (any, error, bool) {
	switch op {
	case "check-paycheck-pace":
		var q planning.PaycheckPaceRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		res, err := planning.CheckPaycheckPace(ctx, q)
		return res, err, true
	default:
		return nil, nil, false
	}
}
