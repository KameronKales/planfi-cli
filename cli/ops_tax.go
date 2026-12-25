package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.SaveTaxYearPositionRequest, planning.VersionedEnvelope[planning.TaxYearPosition]](
		"tax",
		"save-tax-year-position",
		"Create or replace a versioned TaxYearPosition/v1 envelope (filing status, prior-year IRC §6654 safe-harbor anchor, carryforwards, dated estimated tax payments, withholding snapshots, deductions/credits, estimated current-year federal tax, and linked DocumentRef IDs) with optimistic expectedRevision locking and offline secret rejection.",
		"write",
	))
	registerOperation(operation[planning.GetTaxYearPositionRequest, planning.VersionedEnvelope[planning.TaxYearPosition]](
		"tax",
		"get-tax-year-position",
		"Read the current active TaxYearPosition/v1 envelope for one 4-digit tax year.",
		"read",
	))
	registerOperation(operation[planning.ListTaxYearPositionsRequest, []planning.VersionedEnvelope[planning.TaxYearPosition]](
		"tax",
		"list-tax-year-positions",
		"List active TaxYearPosition/v1 envelopes ordered ascending by taxYear, optionally bounded inclusively by fromTaxYear and/or throughTaxYear.",
		"read",
	))
	registerOperation(operation[planning.ArchiveTaxYearPositionRequest, planning.VersionedEnvelope[planning.TaxYearPosition]](
		"tax",
		"archive-tax-year-position",
		"Tombstone an active TaxYearPosition/v1 envelope at its observed expectedRevision while preserving immutable revision history for monotonic re-adoption.",
		"write",
	))
	registerOperation(operation[planning.SavePrivateBusinessK1Request, planning.VersionedEnvelope[planning.PrivateBusinessK1]](
		"tax",
		"save-private-business-k1",
		"Create or replace a versioned PrivateBusinessK1/v1 Schedule K-1 and optional tax-basis/stock-basis capital-account rollforward linked to an active private_business OtherAsset with optimistic expectedRevision locking, exact-cent rollforward validation, and offline secret rejection.",
		"write",
	))
	registerOperation(operation[planning.GetPrivateBusinessK1Request, planning.VersionedEnvelope[planning.PrivateBusinessK1]](
		"tax",
		"get-private-business-k1",
		"Read one active PrivateBusinessK1/v1 envelope by stable ID.",
		"read",
	))
	registerOperation(operation[planning.ListPrivateBusinessK1sRequest, []planning.VersionedEnvelope[planning.PrivateBusinessK1]](
		"tax",
		"list-private-business-k1s",
		"List active PrivateBusinessK1/v1 envelopes ordered by ascending taxYear, assetId, and id, optionally filtered conjunctively by taxYear and/or assetId.",
		"read",
	))
	registerOperation(operation[planning.ArchivePrivateBusinessK1Request, planning.VersionedEnvelope[planning.PrivateBusinessK1]](
		"tax",
		"archive-private-business-k1",
		"Tombstone an active PrivateBusinessK1/v1 envelope at its observed expectedRevision while preserving immutable revision history and reserving its ID.",
		"write",
	))
	registerOperation(operation[planning.ProjectTaxYearPositionRequest, planning.TaxYearPositionProjection](
		"tax",
		"project-tax-year-position",
		"Project a read-only, single-snapshot, exact-cent, URI-free TaxYearPositionProjection uniting persisted TaxYearPosition, PrivateBusinessK1s (with prior-year capital-account continuity), brokerage realized gains/dividends/interest, IRC §6654 safe harbor, HSA/equity/real-estate/account-flow evidence, and active tax-year DocumentRefs.",
		"read",
	))

	registerOperationDispatcher(dispatchTaxOp)
}

func dispatchTaxOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "save-tax-year-position":
		var q planning.SaveTaxYearPositionRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveTaxYearPosition(ctx, q)
		})
		return res, err, true
	case "get-tax-year-position":
		var q planning.GetTaxYearPositionRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetTaxYearPosition(ctx, q)
		})
		return res, err, true
	case "list-tax-year-positions":
		var q planning.ListTaxYearPositionsRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListTaxYearPositions(ctx, q)
		})
		return res, err, true
	case "archive-tax-year-position":
		var q planning.ArchiveTaxYearPositionRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveTaxYearPosition(ctx, q)
		})
		return res, err, true
	case "save-private-business-k1":
		var q planning.SavePrivateBusinessK1Request
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SavePrivateBusinessK1(ctx, q)
		})
		return res, err, true
	case "get-private-business-k1":
		var q planning.GetPrivateBusinessK1Request
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetPrivateBusinessK1(ctx, q)
		})
		return res, err, true
	case "list-private-business-k1s":
		var q planning.ListPrivateBusinessK1sRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListPrivateBusinessK1s(ctx, q)
		})
		return res, err, true
	case "archive-private-business-k1":
		var q planning.ArchivePrivateBusinessK1Request
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchivePrivateBusinessK1(ctx, q)
		})
		return res, err, true
	case "project-tax-year-position":
		var q planning.ProjectTaxYearPositionRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ProjectTaxYearPosition(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
