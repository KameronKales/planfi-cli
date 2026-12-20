package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.CloseMonthRequest, planning.VersionedEnvelope[planning.MonthlyClose]](
		"close",
		"close-month",
		"Atomically verify MonthlyClose readiness across all 6 canonical checklist gates and persist an immutable revision-1 VersionedEnvelope[MonthlyClose] snapshot.",
		"write",
	))
	registerOperation(operation[planning.HouseholdDeadlinesRequest, planning.HouseholdDeadlinesResult](
		"close",
		"household-deadlines",
		"Aggregate upcoming and overdue household compliance deadlines across 10 canonical categories (bills, estimated taxes, RMDs, equity vesting, open enrollment, insurance renewals, property taxes, LLC filings, document expirations, and estate reviews) inside one read-only snapshot.",
		"read",
	))
	registerOperation(operation[planning.MonthlyCloseStatusRequest, planning.MonthlyCloseStatusResult](
		"close",
		"monthly-close-status",
		"Evaluate deterministic whole-household MonthlyClose readiness (open, needs_reconciliation, ready, or closed), 6-gate checklist, exact-cent balance sheet, optional sweep/mandate/review summaries, and post-close domain drift inside one read-only snapshot.",
		"read",
	))
	registerOperation(operation[planning.NetWorthBridgeRequest, planning.NetWorthBridgeResult](
		"close",
		"net-worth-bridge",
		"Decompose exact-cent household net worth change between two dates or two persisted MonthlyClose records into the 7-term waterfall identity with sleeve residual diagnostics.",
		"read",
	))

	registerOperationDispatcher(dispatchCloseOp)
}

func dispatchCloseOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "close-month":
		var q planning.CloseMonthRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.CloseMonth(ctx, q)
		})
		return res, err, true
	case "household-deadlines":
		var q planning.HouseholdDeadlinesRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.HouseholdDeadlines(ctx, q)
		})
		return res, err, true
	case "monthly-close-status":
		var q planning.MonthlyCloseStatusRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.MonthlyCloseStatus(ctx, q)
		})
		return res, err, true
	case "net-worth-bridge":
		var q planning.NetWorthBridgeRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.NetWorthBridge(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
