package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

type bankDestinationRequest struct {
	Destination string `json:"destination"`
}

func init() {
	registerOperation(operation[planning.BankRegisterChangesRequest, planning.BankRegisterChangesResult]("bank", "bank-register-changes", "Read a bank register snapshot or changed postings and removed IDs since an account cursor.", "read"))
	registerOperation(operation[planning.BankJournalRequest, planning.BankJournal]("bank", "export-bank-journal", "Write a checked single-account deposit journal; use --text for hledger output.", "read"))
	registerOperation(operation[planning.BankReconciliationRequest, planning.BankReconciliation]("bank", "preview-bank-reconciliation", "Compare one owned account with its dated statement.", "read"))
	registerOperation(operation[planning.BankReconciliationRequest, planning.BankReconciliation]("bank", "finish-bank-reconciliation", "Confirm a zero-difference account statement and preserve the selected postings.", "write"))
	registerOperation(operation[planning.BankCorrectionHistoryRequest, []planning.BankCorrectionEvidence]("bank", "bank-correction-history", "Read the confirmed correction chain for a bank posting.", "read"))
	registerOperation(operation[bankDestinationRequest, []planning.BankReconciliation]("bank", "list-bank-reconciliations", "List completed statement receipts for an owned account.", "read"))
	registerOperation(deprecatedOperation[bankDestinationRequest, []planning.BankReconciliation]("bank", "bank-reconciliations", "list-bank-reconciliations", "List completed statement receipts for an owned account.", "read"))
	registerOperation(operation[planning.ManualPostingRequest, planning.AttributedBankPosting]("bank", "save-manual-posting", "Create or revise a manual cash or card transaction directly on the household ledger.", "write"))
	registerOperation(operation[planning.VoidManualPostingRequest, planning.DeletedRecord]("bank", "void-manual-posting", "Void a manual transaction at its observed revision.", "write"))
	registerOperation(operation[planning.MerchantRule, planning.MerchantRule]("bank", "save-merchant-rule", "Create, edit or disable a merchant category rule at its current revision.", "write"))
	registerOperation(operation[deleteEntryRequest, planning.DeletedRecord]("bank", "delete-merchant-rule", "Delete a merchant category rule at its observed revision.", "write"))
	registerOperation(operation[struct{}, []planning.MerchantRule]("bank", "list-merchant-rules", "List merchant category rules and their current revisions.", "read"))
	registerOperation(deprecatedOperation[struct{}, []planning.MerchantRule]("bank", "merchant-rules", "list-merchant-rules", "List merchant category rules and their current revisions.", "read"))
	registerOperation(operation[planning.AttributeBankPostingRequest, planning.AttributedBankPosting]("bank", "attribute-bank-posting", "Replace category allocations for an observed purchase or refund at its current revision.", "write"))
	registerOperation(operation[struct{}, []planning.BankTransfer]("bank", "list-bank-transfers", "Read paired and pending transfers with their observed account movements.", "read"))
	registerOperation(deprecatedOperation[struct{}, []planning.BankTransfer]("bank", "bank-transfers", "list-bank-transfers", "Read paired and pending transfers with their observed account movements.", "read"))
	registerOperation(operation[planning.BankStatementRequest, planning.BankStatementResult]("bank", "import-bank-statement", "Apply a reviewed USD bank or credit-card statement in OFX/QFX, built-in institution CSV preset, or mapped CSV and explicitly confirmed corrections atomically.", "write"))
	registerOperation(operation[planning.BankStatementRequest, planning.BankStatementResult]("bank", "preview-bank-statement", "Preview bank and credit-card postings in OFX/QFX, built-in institution CSV preset, or mapped CSV, schedule matches, unresolved row identities, conflicts and bank correction evidence.", "read"))
	registerOperationDispatcher(dispatchBankOp)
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
