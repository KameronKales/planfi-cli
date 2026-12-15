package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.MerchantRuleApplyRequest, planning.MerchantRuleApplyResult](
		"bank", "preview-merchant-rules",
		"Preview how saved merchant rules match existing eligible bank purchase postings without modifying the household.", "read",
	))
	registerOperation(operation[planning.MerchantRuleApplyRequest, planning.MerchantRuleApplyResult](
		"bank", "apply-merchant-rules",
		"Atomically apply saved merchant rules to existing eligible bank purchase postings.", "write",
	))
	registerOperationDispatcher(dispatchMerchantRuleApplyOps)
	registerOperationSchema("preview-merchant-rules", merchantRuleApplySchema)
	registerOperationSchema("apply-merchant-rules", merchantRuleApplySchema)
}

func dispatchMerchantRuleApplyOps(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "preview-merchant-rules":
		var q planning.MerchantRuleApplyRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.PreviewMerchantRules(ctx, q)
		})
		return res, err, true
	case "apply-merchant-rules":
		var q planning.MerchantRuleApplyRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ApplyMerchantRules(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}

func merchantRuleApplySchema(root schema, request bool) {
	fields := root["properties"].(schema)
	scopeEnum := []string{"uncategorized", "rule_attributed", "all"}
	datePattern := `^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$`
	if request {
		fields["fromDate"] = schema{"type": "string", "format": "date", "pattern": datePattern, "description": "Inclusive lower date bound (YYYY-MM-DD)."}
		fields["throughDate"] = schema{"type": "string", "format": "date", "pattern": datePattern, "description": "Inclusive upper date bound (YYYY-MM-DD)."}
		fields["scope"] = schema{"type": "string", "enum": scopeEnum, "description": "Posting eligibility scope: uncategorized (default), rule_attributed, or all."}
		fields["ruleIds"] = schema{
			"type":        "array",
			"items":       schema{"type": "string", "minLength": 1},
			"description": "Optional list of enabled saved merchant rule IDs to evaluate.",
		}
		return
	}

	fields["scope"] = schema{"type": "string", "enum": scopeEnum}
	for _, countField := range []string{
		"evaluatedCount",
		"matchedCount",
		"appliedCount",
		"unchangedCount",
		"conflictCount",
		"unmatchedCount",
	} {
		fields[countField] = schema{"type": "integer", "minimum": 0}
	}

	rowSchema := fields["rows"].(schema)["items"].(schema)
	rowFields := rowSchema["properties"].(schema)
	rowFields["date"] = schema{"type": "string", "format": "date"}
	rowFields["status"] = schema{"type": "string", "enum": []string{"matched", "applied", "unchanged", "conflict"}}
}
