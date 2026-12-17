package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

type ownershipIDRequest struct {
	ID string `json:"id"`
}

type ownershipEdgeRefRequest struct {
	AssetRef planning.AssetRef `json:"assetRef"`
}

func init() {
	registerOperation(operation[planning.SaveHouseholdEntityRequest, planning.VersionedEnvelope[planning.HouseholdEntity]](
		"ownership",
		"save-household-entity",
		"Create or replace a versioned household entity (person, trust, LLC, or estate) with optimistic expectedRevision locking.",
		"write",
	))
	registerOperation(operation[ownershipIDRequest, planning.VersionedEnvelope[planning.HouseholdEntity]](
		"ownership",
		"get-household-entity",
		"Read one active household entity envelope by stable ID.",
		"read",
	))
	registerOperation(operation[struct{}, []planning.VersionedEnvelope[planning.HouseholdEntity]](
		"ownership",
		"list-household-entities",
		"List active household entity envelopes ordered by ascending ID, hiding tombstoned records.",
		"read",
	))
	registerOperation(operation[planning.ArchiveHouseholdEntityRequest, planning.VersionedEnvelope[planning.HouseholdEntity]](
		"ownership",
		"archive-household-entity",
		"Tombstone an active household entity at its observed revision while reserving its ID and blocking if still referenced.",
		"write",
	))

	registerOperation(operation[planning.SaveEstateInstrumentRequest, planning.VersionedEnvelope[planning.EstateInstrument]](
		"ownership",
		"save-estate-instrument",
		"Create or replace a versioned estate instrument (trust, will, or POA) and its role appointments with optimistic expectedRevision locking.",
		"write",
	))
	registerOperation(operation[ownershipIDRequest, planning.VersionedEnvelope[planning.EstateInstrument]](
		"ownership",
		"get-estate-instrument",
		"Read one active estate instrument envelope by stable ID.",
		"read",
	))
	registerOperation(operation[struct{}, []planning.VersionedEnvelope[planning.EstateInstrument]](
		"ownership",
		"list-estate-instruments",
		"List active estate instrument envelopes ordered by ascending ID, hiding tombstoned records.",
		"read",
	))
	registerOperation(operation[planning.ArchiveEstateInstrumentRequest, planning.VersionedEnvelope[planning.EstateInstrument]](
		"ownership",
		"archive-estate-instrument",
		"Tombstone an active estate instrument at its observed revision while preserving immutable revision history and reserving its ID.",
		"write",
	))

	registerOperation(operation[planning.SaveOwnershipEdgeRequest, planning.VersionedEnvelope[planning.OwnershipEdge]](
		"ownership",
		"save-ownership-edge",
		"Create or replace a versioned asset ownership edge (titling, funding status, exact basis-point shares, beneficiaries, and transfer evidence) with optimistic expectedRevision locking.",
		"write",
	))
	registerOperation(operation[ownershipEdgeRefRequest, planning.VersionedEnvelope[planning.OwnershipEdge]](
		"ownership",
		"get-ownership-edge",
		"Read one active ownership edge envelope by canonical assetRef.",
		"read",
	))
	registerOperation(operation[struct{}, []planning.VersionedEnvelope[planning.OwnershipEdge]](
		"ownership",
		"list-ownership-edges",
		"List active ownership edge envelopes ordered by ascending canonical assetRef, hiding tombstoned records.",
		"read",
	))
	registerOperation(operation[planning.ArchiveOwnershipEdgeRequest, planning.VersionedEnvelope[planning.OwnershipEdge]](
		"ownership",
		"archive-ownership-edge",
		"Tombstone an active ownership edge at its observed revision while preserving immutable revision history and reserving its canonical assetRef.",
		"write",
	))

	registerOperation(operation[planning.OwnershipAuditRequest, planning.OwnershipAuditResult](
		"ownership",
		"audit-ownership",
		"Audit current household asset titling, trust funding status, beneficiary designations, retirement/HSA titling, and probate-review evidence in a read-only snapshot.",
		"read",
	))

	registerOperationDispatcher(dispatchOwnershipOp)
}

func dispatchOwnershipOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "save-household-entity":
		var q planning.SaveHouseholdEntityRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveHouseholdEntity(ctx, q)
		})
		return res, err, true
	case "get-household-entity":
		var q ownershipIDRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetHouseholdEntity(ctx, q.ID)
		})
		return res, err, true
	case "list-household-entities":
		var q struct{}
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListHouseholdEntities(ctx)
		})
		return res, err, true
	case "archive-household-entity":
		var q planning.ArchiveHouseholdEntityRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveHouseholdEntity(ctx, q)
		})
		return res, err, true
	case "save-estate-instrument":
		var q planning.SaveEstateInstrumentRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveEstateInstrument(ctx, q)
		})
		return res, err, true
	case "get-estate-instrument":
		var q ownershipIDRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetEstateInstrument(ctx, q.ID)
		})
		return res, err, true
	case "list-estate-instruments":
		var q struct{}
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListEstateInstruments(ctx)
		})
		return res, err, true
	case "archive-estate-instrument":
		var q planning.ArchiveEstateInstrumentRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveEstateInstrument(ctx, q)
		})
		return res, err, true
	case "save-ownership-edge":
		var q planning.SaveOwnershipEdgeRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveOwnershipEdge(ctx, q)
		})
		return res, err, true
	case "get-ownership-edge":
		var q ownershipEdgeRefRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetOwnershipEdge(ctx, q.AssetRef)
		})
		return res, err, true
	case "list-ownership-edges":
		var q struct{}
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListOwnershipEdges(ctx)
		})
		return res, err, true
	case "archive-ownership-edge":
		var q planning.ArchiveOwnershipEdgeRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveOwnershipEdge(ctx, q)
		})
		return res, err, true
	case "audit-ownership":
		var q planning.OwnershipAuditRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.AuditHouseholdOwnership(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
