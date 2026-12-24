package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.SaveHouseholdGoalRequest, planning.VersionedEnvelope[planning.HouseholdGoal]](
		"goals",
		"save-household-goal",
		"Create, replace, or monotonically re-adopt a versioned HouseholdGoal/v1 envelope with optimistic expectedRevision locking, dependency DAG acyclicity enforcement, and offline secret rejection.",
		"write",
	))
	registerOperation(operation[planning.GetHouseholdGoalRequest, planning.VersionedEnvelope[planning.HouseholdGoal]](
		"goals",
		"get-household-goal",
		"Read one HouseholdGoal/v1 envelope by ID, either the current active revision or a bi-temporal asOf snapshot.",
		"read",
	))
	registerOperation(operation[planning.ListHouseholdGoalsRequest, []planning.VersionedEnvelope[planning.HouseholdGoal]](
		"goals",
		"list-household-goals",
		"List HouseholdGoal/v1 envelopes sorted ascending by ID, optionally filtered by bi-temporal asOf, category, status, priority, entityId, and includeArchived.",
		"read",
	))
	registerOperation(operation[planning.ArchiveHouseholdGoalRequest, planning.VersionedEnvelope[planning.HouseholdGoal]](
		"goals",
		"archive-household-goal",
		"Tombstone an active HouseholdGoal/v1 at its observed expectedRevision while preserving immutable revision history for bi-temporal replay and monotonic re-adoption.",
		"write",
	))
	registerOperation(operation[planning.SaveLifeEventRequest, planning.VersionedEnvelope[planning.HouseholdLifeEvent]](
		"goals",
		"save-life-event",
		"Create, replace, or monotonically re-adopt a versioned HouseholdLifeEvent/v1 envelope (11 canonical kinds, non-inference taxTreatment) with optimistic expectedRevision locking and offline secret rejection.",
		"write",
	))
	registerOperation(operation[planning.GetLifeEventRequest, planning.VersionedEnvelope[planning.HouseholdLifeEvent]](
		"goals",
		"get-life-event",
		"Read one HouseholdLifeEvent/v1 envelope by ID, either the current active revision or a bi-temporal asOf snapshot.",
		"read",
	))
	registerOperation(operation[planning.ListLifeEventsRequest, []planning.VersionedEnvelope[planning.HouseholdLifeEvent]](
		"goals",
		"list-life-events",
		"List HouseholdLifeEvent/v1 envelopes sorted ascending by ID, optionally filtered by bi-temporal asOf, kind, status, entityId, goalId, and includeArchived.",
		"read",
	))
	registerOperation(operation[planning.ArchiveLifeEventRequest, planning.VersionedEnvelope[planning.HouseholdLifeEvent]](
		"goals",
		"archive-life-event",
		"Tombstone an active HouseholdLifeEvent/v1 at its observed expectedRevision while preserving immutable revision history for bi-temporal replay and monotonic re-adoption.",
		"write",
	))
	registerOperation(operation[planning.ComposeLifeEventsRequest, planning.ComposeLifeEventsResult](
		"goals",
		"compose-life-events",
		"Deterministically compose selected HouseholdLifeEvent/v1 records inside one read-only snapshot into exact-cent monthly cash/capacity impacts, mapped Invest Plan.LifeEvents, optional non-mutating scenario overlay, unmapped diagnostics, and explicit missingInputs.",
		"read",
	))

	registerOperationDispatcher(dispatchGoalsOp)
}

func dispatchGoalsOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "save-household-goal":
		var q planning.SaveHouseholdGoalRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveHouseholdGoal(ctx, q)
		})
		return res, err, true
	case "get-household-goal":
		var q planning.GetHouseholdGoalRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetHouseholdGoal(ctx, q)
		})
		return res, err, true
	case "list-household-goals":
		var q planning.ListHouseholdGoalsRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListHouseholdGoals(ctx, q)
		})
		return res, err, true
	case "archive-household-goal":
		var q planning.ArchiveHouseholdGoalRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveHouseholdGoal(ctx, q)
		})
		return res, err, true
	case "save-life-event":
		var q planning.SaveLifeEventRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveLifeEvent(ctx, q)
		})
		return res, err, true
	case "get-life-event":
		var q planning.GetLifeEventRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetLifeEvent(ctx, q)
		})
		return res, err, true
	case "list-life-events":
		var q planning.ListLifeEventsRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListLifeEvents(ctx, q)
		})
		return res, err, true
	case "archive-life-event":
		var q planning.ArchiveLifeEventRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveLifeEvent(ctx, q)
		})
		return res, err, true
	case "compose-life-events":
		var q planning.ComposeLifeEventsRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ComposeLifeEvents(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
