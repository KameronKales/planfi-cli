package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.EnvelopeFundingRequest, planning.EnvelopeFundingResult](
		"envelopes",
		"preview-envelope-funding",
		"Preview one-step monthly envelope funding from saved USD category spending targets without modifying the household.",
		"read",
	))
	registerOperation(operation[planning.ApplyEnvelopeFundingRequest, planning.ApplyEnvelopeFundingResult](
		"envelopes",
		"apply-envelope-funding",
		"Atomically fund underfunded category envelopes from unassigned cash according to saved USD category spending targets.",
		"write",
	))
	registerOperationDispatcher(dispatchEnvelopeFundingOps)
	registerOperationSchema("preview-envelope-funding", previewEnvelopeFundingSchema)
	registerOperationSchema("apply-envelope-funding", applyEnvelopeFundingSchema)
}

func dispatchEnvelopeFundingOps(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "preview-envelope-funding":
		var q planning.EnvelopeFundingRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.PreviewEnvelopeFunding(ctx, q)
		})
		return res, err, true
	case "apply-envelope-funding":
		var q planning.ApplyEnvelopeFundingRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ApplyEnvelopeFunding(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}

func previewEnvelopeFundingSchema(root schema, request bool) {
	envelopeFundingSchema(root, request, false)
}

func applyEnvelopeFundingSchema(root schema, request bool) {
	envelopeFundingSchema(root, request, true)
}

func envelopeFundingSchema(root schema, request bool, isApply bool) {
	fields := root["properties"].(schema)
	datePattern := `^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$`
	monthPattern := `^(19|20|21)[0-9]{2}-(0[1-9]|1[0-2])$`
	slugPattern := `^[a-z0-9][a-z0-9-]{0,63}$`
	policyEnum := []string{"priority", "fail"}
	if request {
		fields["date"] = schema{"type": "string", "format": "date", "pattern": datePattern, "description": "Funding date (YYYY-MM-DD); target month is date[:7]."}
		fields["priorities"] = schema{
			"type":        "array",
			"items":       schema{"type": "string", "pattern": slugPattern},
			"description": "Optional category IDs to fund first in order; remaining saved USD targets follow alphabetically.",
		}
		fields["shortfallPolicy"] = schema{"type": "string", "enum": policyEnum, "description": "Partial-funding policy: priority (default) or fail."}
		if isApply {
			fields["batchId"] = schema{"type": "string", "pattern": slugPattern, "description": "Optional deterministic move ID prefix; defaults to fund-<date>."}
		}
		return
	}

	fields["date"] = schema{"type": "string", "format": "date"}
	fields["month"] = schema{"type": "string", "pattern": monthPattern}
	fields["shortfallPolicy"] = schema{"type": "string", "enum": policyEnum}
	itemProps := fields["items"].(schema)["items"].(schema)["properties"].(schema)
	itemProps["category"] = schema{"type": "string", "pattern": slugPattern}
	itemProps["status"] = schema{"type": "string", "enum": []string{"already_funded", "funded", "partial", "unfunded"}}
	if isApply {
		fields["batchId"] = schema{"type": "string", "pattern": slugPattern}
	}
}
