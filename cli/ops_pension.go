package cli

import (
	"context"
	"encoding/json"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.PensionElectionRequest, planning.PensionElectionResult](
		"forecast",
		"compare-pension-elections",
		"Compare defined-benefit pension annuity tiers (single-life and joint-and-survivor with COLA), Traditional IRA lump-sum rollover, and opt-in taxable lump-sum cash-out across a longevity matrix with 2026+ federal widow's-tax transitions, RMDs, IRC §72(t) penalties, implied IRR, and IRS Table 4 actuarial EPV.",
		"read",
	))
	registerOperationDispatcher(dispatchPensionOp)
}

func dispatchPensionOp(ctx context.Context, _ string, op string, raw []byte) (any, error, bool) {
	switch op {
	case "compare-pension-elections":
		var q planning.PensionElectionRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		res, err := planning.ComparePensionElections(ctx, q)
		return res, err, true
	default:
		return nil, nil, false
	}
}
