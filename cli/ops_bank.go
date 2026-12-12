package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

type bankDestinationRequest struct {
	Destination string `json:"destination"`
}

func dispatchBankOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "export-bank-journal":
		var q planning.BankJournalRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ExportBankJournal(ctx, q) })
		return res, err, true
	case "preview-bank-reconciliation", "finish-bank-reconciliation":
		var q planning.BankReconciliationRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			if op == "finish-bank-reconciliation" {
				return h.FinishBankReconciliation(ctx, q)
			}
			return h.PreviewBankReconciliation(ctx, q)
		})
		return res, err, true
	case "bank-register-changes":
		var q planning.BankRegisterChangesRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.BankRegisterChanges(ctx, q) })
		return res, err, true
	case "bank-correction-history":
		var q planning.BankCorrectionHistoryRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.BankCorrectionHistory(ctx, q) })
		return res, err, true
	case "list-bank-reconciliations", "bank-reconciliations":
		var q bankDestinationRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.BankReconciliations(ctx, q.Destination) })
		return res, err, true
	case "delete-merchant-rule":
		var q deleteEntryRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.DeleteMerchantRule(ctx, q.ID, q.Revision) })
		return res, err, true
	case "save-manual-posting":
		var q planning.ManualPostingRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveManualPosting(ctx, q) })
		return res, err, true
	case "void-manual-posting":
		var q planning.VoidManualPostingRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.VoidManualPosting(ctx, q) })
		return res, err, true
	case "save-merchant-rule":
		var q planning.MerchantRule
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveMerchantRule(ctx, q) })
		return res, err, true
	case "list-merchant-rules", "merchant-rules":
		var q struct{}
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.MerchantRules(ctx) })
		return res, err, true
	case "attribute-bank-posting":
		var q planning.AttributeBankPostingRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.AttributeBankPosting(ctx, q) })
		return res, err, true
	case "list-bank-transfers", "bank-transfers":
		var q struct{}
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.BankTransfers(ctx) })
		return res, err, true
	case "preview-bank-statement", "import-bank-statement":
		var q planning.BankStatementRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			if op == "preview-bank-statement" {
				return h.PreviewBankStatement(ctx, q)
			}
			return h.ImportBankStatement(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
