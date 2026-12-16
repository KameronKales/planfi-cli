package cli

import (
	"context"
	"encoding/json"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

type realEstatePropertyIDRequest struct {
	ID string `json:"id"`
}

func init() {
	registerOperation(operation[planning.LenderLoan, planning.LenderLoan]("loans", "save-lender-loan", "Save a dated opening principal for a lender loan.", "write"))
	registerOperation(operation[deleteEntryRequest, planning.LenderLoan]("loans", "archive-lender-loan", "Archive a lender loan at its observed revision while retaining its register history.", "write"))
	registerOperation(operation[planning.ListLenderLoansRequest, []planning.LenderLoan]("loans", "list-lender-loans", "List saved lender loans sorted by ID, hiding archived loans unless includeArchived is true.", "read"))
	registerOperation(operation[planning.EscrowDisbursement, planning.EscrowDisbursement]("loans", "record-escrow-disbursement", "Record a servicer payment from restricted mortgage escrow.", "write"))
	registerOperation(operation[planning.RecordLoanPaymentRequest, planning.AttributedBankPosting]("loans", "record-loan-payment", "Apply reviewed principal and interest to an existing bank debit.", "write"))
	registerOperation(operation[planning.SaveReimbursementClaimRequest, planning.SavedReimbursementClaim]("loans", "save-reimbursement-claim", "Save a third-party claim against a checking purchase and its reviewed repayments and write-offs.", "write"))
	registerOperation(operation[planning.ReimbursementClaimsRequest, planning.ReimbursementClaimsReport]("loans", "list-reimbursement-claims", "Review outstanding claims, actual repayments and household cost at a dated close.", "read"))
	registerOperation(deprecatedOperation[planning.ReimbursementClaimsRequest, planning.ReimbursementClaimsReport]("loans", "reimbursement-claims", "list-reimbursement-claims", "Review outstanding claims, actual repayments and household cost at a dated close.", "read"))
	registerOperation(operation[planning.LoanRegisterRequest, planning.LoanRegisterReport]("loans", "get-loan-register", "Inspect dated payments, outstanding principal and cash less this loan.", "read"))
	registerOperation(deprecatedOperation[planning.LoanRegisterRequest, planning.LoanRegisterReport]("loans", "loan-register", "get-loan-register", "Inspect dated payments, outstanding principal and cash less this loan.", "read"))
	registerOperation(operation[planning.CompareDebtPayoffRequest, planning.CompareDebtPayoffReport]("loans", "compare-debt-payoff", "Compare minimums-only, avalanche and snowball debt payoff schedules across selected saved or inline loans.", "read"))
	registerOperation(operation[planning.CompareDebtVsInvestRequest, planning.CompareDebtVsInvestReport]("loans", "compare-debt-vs-invest", "Compare paying extra cash toward debt first (after-tax avalanche) vs investing extra cash immediately with LTCG tax and optional deductible debt interest.", "read"))
	registerOperation(operation[planning.MortgageRefinanceRequest, planning.MortgageRefinanceResult]("loans", "compare-mortgage-refinance", "Compare keeping an existing mortgage against a quoted refinance offer across break-even, horizon and payoff dates.", "read"))
	registerOperation(operation[planning.SaveRealEstatePropertyRequest, planning.RealEstatePropertyRecord]("loans", "save-real-estate-property", "Create or update a saved primary, rental, or converted real estate property with optimistic revision locking and optional LenderLoan validation.", "write"))
	registerOperation(operation[realEstatePropertyIDRequest, planning.RealEstatePropertyRecord]("loans", "get-real-estate-property", "Read one saved household real estate property by stable ID, including archived properties.", "read"))
	registerOperation(operation[planning.RealEstatePropertyFilter, []planning.RealEstatePropertyRecord]("loans", "list-real-estate-properties", "List saved household real estate properties sorted by ascending ID, hiding archived properties by default.", "read"))
	registerOperation(operation[archiveAccountRequest, planning.RealEstatePropertyRecord]("loans", "archive-real-estate-property", "Archive a saved household real estate property at its observed revision.", "write"))
	registerOperation(operation[planning.RealEstateProjectionRequest, planning.RealEstateProjectionResult]("loans", "project-real-estate", "Project exact-cent 2026 federal tax and net sale proceeds for primary residence IRC §121, 27.5-year residential rental MACRS and §1250 recapture, converted residences, and live linked LenderLoan payoff from an inline or saved property.", "read"))
	registerOperationDispatcher(dispatchLoanOp)
}

func dispatchLoanOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "save-real-estate-property":
		var q planning.SaveRealEstatePropertyRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveRealEstateProperty(ctx, q) })
		return res, err, true
	case "get-real-estate-property":
		var q realEstatePropertyIDRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.GetRealEstateProperty(ctx, q.ID) })
		return res, err, true
	case "list-real-estate-properties":
		var q planning.RealEstatePropertyFilter
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ListRealEstateProperties(ctx, q) })
		return res, err, true
	case "archive-real-estate-property":
		var q archiveAccountRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ArchiveRealEstateProperty(ctx, q.ID, q.Revision) })
		return res, err, true
	case "project-real-estate":
		var q planning.RealEstateProjectionRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		if q.PropertyID != "" && q.Property == nil {
			res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ProjectRealEstate(ctx, q) })
			return res, err, true
		}
		res, err := planning.ProjectRealEstate(ctx, q)
		return res, err, true
	case "compare-mortgage-refinance":
		var q planning.MortgageRefinanceRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		if q.LoanID != "" && q.CurrentBalance == nil {
			res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CompareMortgageRefinance(ctx, q) })
			return res, err, true
		}
		res, err := planning.CompareMortgageRefinance(ctx, q)
		return res, err, true
	case "archive-lender-loan":
		var q deleteEntryRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ArchiveLenderLoan(ctx, q.ID, q.Revision) })
		return res, err, true
	case "list-lender-loans":
		var q planning.ListLenderLoansRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ListLenderLoans(ctx, q) })
		return res, err, true
	case "save-lender-loan":
		var q planning.LenderLoan
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveLenderLoan(ctx, q) })
		return res, err, true
	case "record-escrow-disbursement":
		var q planning.EscrowDisbursement
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.RecordEscrowDisbursement(ctx, q) })
		return res, err, true
	case "record-loan-payment":
		var q planning.RecordLoanPaymentRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.RecordLoanPayment(ctx, q) })
		return res, err, true
	case "save-reimbursement-claim":
		var q planning.SaveReimbursementClaimRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveReimbursementClaim(ctx, q) })
		return res, err, true
	case "list-reimbursement-claims", "reimbursement-claims":
		var q planning.ReimbursementClaimsRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ReimbursementClaims(ctx, q) })
		return res, err, true
	case "get-loan-register", "loan-register":
		var q planning.LoanRegisterRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.LoanRegister(ctx, q) })
		return res, err, true
	case "compare-debt-payoff":
		var q planning.CompareDebtPayoffRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		if len(q.SavedLoans) == 0 {
			res, err := planning.CompareDebtPayoff(ctx, q)
			return res, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CompareDebtPayoff(ctx, q) })
		return res, err, true
	case "compare-debt-vs-invest":
		var q planning.CompareDebtVsInvestRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		if len(q.SavedLoans) == 0 {
			res, err := planning.CompareDebtVsInvest(ctx, q)
			return res, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CompareDebtVsInvest(ctx, q) })
		return res, err, true
	default:
		return nil, nil, false
	}
}
