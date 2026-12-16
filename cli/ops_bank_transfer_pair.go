package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.BankTransferMatchPreviewRequest, planning.BankTransferMatchPreviewResult](
		"bank", "preview-bank-transfer-matches",
		"Preview candidate opposite-sign bank transfer and credit-card payment pairs across already-imported accounts without modifying the household.", "read",
	))
	registerOperation(operation[planning.PairBankTransfersRequest, planning.PairBankTransfersResult](
		"bank", "pair-bank-transfers",
		"Atomically pair already-imported bank postings into owned transfers or credit-card payments.", "write",
	))
	registerOperationDispatcher(dispatchBankTransferPairOps)
	registerOperationSchema("preview-bank-transfer-matches", previewBankTransferMatchesSchema)
	registerOperationSchema("pair-bank-transfers", pairBankTransfersSchema)
}

func dispatchBankTransferPairOps(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "preview-bank-transfer-matches":
		var q planning.BankTransferMatchPreviewRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.PreviewBankTransferMatches(ctx, q)
		})
		return res, err, true
	case "pair-bank-transfers":
		var q planning.PairBankTransfersRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.PairBankTransfers(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}

func previewBankTransferMatchesSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	datePattern := `^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$`
	if request {
		fields["maxDayDelta"] = schema{
			"type":        "integer",
			"minimum":     0,
			"maximum":     30,
			"description": "Maximum absolute posting-date difference in days between debit and credit legs (default 5; range 0..30).",
		}
		fields["destinations"] = schema{
			"type":        "array",
			"items":       schema{"type": "string", "minLength": 1},
			"description": "Optional list of destinations; keeps pairs where at least one leg belongs to one of these destinations.",
		}
		fields["startDate"] = schema{"type": "string", "format": "date", "pattern": datePattern, "description": "Inclusive lower posting-date bound for both legs (YYYY-MM-DD)."}
		fields["endDate"] = schema{"type": "string", "format": "date", "pattern": datePattern, "description": "Inclusive upper posting-date bound for both legs (YYYY-MM-DD)."}
		return
	}

	fields["maxDayDelta"] = schema{"type": "integer", "minimum": 0, "maximum": 30}
	fields["unambiguousCount"] = schema{"type": "integer", "minimum": 0}
	fields["ambiguousCount"] = schema{"type": "integer", "minimum": 0}

	candSchema := fields["candidates"].(schema)["items"].(schema)
	candFields := candSchema["properties"].(schema)
	candFields["matchKind"] = schema{"type": "string", "enum": []string{"unmatched-pair", "pending-completion"}}
	candFields["status"] = schema{"type": "string", "enum": []string{"unambiguous", "ambiguous"}}
	candFields["dayDelta"] = schema{"type": "integer", "minimum": 0}
	for _, legKey := range []string{"debit", "credit"} {
		legFields := candFields[legKey].(schema)["properties"].(schema)
		legFields["date"] = schema{"type": "string", "format": "date"}
	}
}

func pairBankTransfersSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	if request {
		pairsSchema := fields["pairs"].(schema)
		pairsSchema["minItems"] = 1
		itemFields := pairsSchema["items"].(schema)["properties"].(schema)
		itemFields["transferId"] = schema{"type": "string", "minLength": 1}
		for _, legKey := range []string{"debit", "credit"} {
			legFields := itemFields[legKey].(schema)["properties"].(schema)
			legFields["destination"] = schema{"type": "string", "minLength": 1}
			legFields["fitId"] = schema{"type": "string", "minLength": 1}
		}
		return
	}
	fields["pairedCount"] = schema{"type": "integer", "minimum": 0}
}
