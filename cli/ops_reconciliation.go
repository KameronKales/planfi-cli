package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.FinancialCompletenessRequest, planning.FinancialCompletenessReport](
		"close",
		"assess-financial-completeness",
		"Evaluate read-only, bi-temporally reproducible whole-household financial completeness across all 8 canonical domains and 10 canonical states, consuming A1 SyncCoverage watermarks, domain reconcilers, and C6 ExceptionState authorizations.",
		"read",
	))
	registerOperation(operation[planning.HouseholdReconciliationRequest, planning.HouseholdReconciliationResult](
		"close",
		"preview-household-reconciliation",
		"Run a strictly read-only copy-on-write dry-run preview of the 5-stage whole-household reconciliation pipeline (closed-month protection, unambiguous cross-account/payroll pairing, verified merchant rules, post-pass completeness, and C6 ExceptionState lifecycle transitions) with zero storage mutations.",
		"read",
	))
	registerOperation(operation[planning.HouseholdReconciliationRequest, planning.HouseholdReconciliationResult](
		"close",
		"reconcile-household",
		"Atomically and idempotently execute the 5-stage whole-household reconciliation pass (protecting closed MonthlyClose months, applying unambiguous intra-bank/cross-account/payroll links and verified merchant rules, evaluating completeness, and upserting or auto-resolving C6 ExceptionState records).",
		"write",
	))

	registerOperationDispatcher(dispatchReconciliationOp)
}

func dispatchReconciliationOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "assess-financial-completeness":
		var q planning.FinancialCompletenessRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.AssessFinancialCompleteness(ctx, q)
		})
		return res, err, true
	case "preview-household-reconciliation":
		var q planning.HouseholdReconciliationRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.PreviewHouseholdReconciliation(ctx, q)
		})
		return res, err, true
	case "reconcile-household":
		var q planning.HouseholdReconciliationRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ReconcileHousehold(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
