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
