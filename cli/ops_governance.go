package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.ArchiveDecisionRecordRequest, planning.VersionedEnvelope[planning.DecisionRecord]](
		"governance",
		"archive-decision-record",
		"Tombstone an active household DecisionRecord at its observed expectedRevision while preserving immutable revision history for bi-temporal replay and audit-log inspection.",
		"write",
	))
	registerOperation(operation[planning.ArchiveExceptionStateRequest, planning.VersionedEnvelope[planning.ExceptionState]](
		"governance",
		"archive-exception-state",
		"Tombstone an active alert ExceptionState at its observed expectedRevision while preserving immutable revision history for bi-temporal replay and audit-log inspection.",
		"write",
	))
	registerOperation(operation[planning.CommitChangeProposalRequest, planning.CommitChangeProposalResult](
		"governance",
		"commit-change-proposal",
		"Atomically apply all operations in a pending ChangeProposal after explicit human approval, stamping proposalId and optional sourceDocId provenance onto every resulting C0 revision envelope.",
		"write",
	))
	registerOperation(operation[planning.GetChangeProposalRequest, planning.VersionedEnvelope[planning.ChangeProposal]](
		"governance",
		"get-change-proposal",
		"Read one active ChangeProposal envelope by canonical ID, or resolve its bi-temporal revision effective as of an optional YYYY-MM-DD civil date.",
		"read",
	))
	registerOperation(operation[planning.GetDecisionRecordRequest, planning.VersionedEnvelope[planning.DecisionRecord]](
		"governance",
		"get-decision-record",
		"Read one active DecisionRecord envelope by canonical ID, or resolve its bi-temporal revision effective as of an optional YYYY-MM-DD civil date.",
		"read",
	))
	registerOperation(operation[planning.GetExceptionStateRequest, planning.VersionedEnvelope[planning.ExceptionState]](
		"governance",
		"get-exception-state",
		"Read one active ExceptionState envelope by canonical fingerprint, or resolve its bi-temporal revision effective as of an optional YYYY-MM-DD civil date.",
		"read",
	))
	registerOperation(operation[planning.ListChangeProposalsRequest, []planning.VersionedEnvelope[planning.ChangeProposal]](
		"governance",
		"list-change-proposals",
		"List active ChangeProposal envelopes ordered by ascending ID, optionally filtered by status, sourceDocumentRefId, and bi-temporal asOf civil date.",
		"read",
	))
	registerOperation(operation[planning.ListDecisionRecordsRequest, []planning.VersionedEnvelope[planning.DecisionRecord]](
		"governance",
		"list-decision-records",
		"List active DecisionRecord envelopes ordered by ascending ID, optionally filtered by status, category, and bi-temporal asOf civil date.",
		"read",
	))
	registerOperation(operation[planning.ListExceptionStatesRequest, []planning.VersionedEnvelope[planning.ExceptionState]](
		"governance",
		"list-exception-states",
		"List active ExceptionState envelopes ordered by ascending fingerprint, optionally filtered by status, fingerprint prefix, and bi-temporal asOf civil date.",
		"read",
	))
	registerOperation(operation[planning.PreviewChangeProposalRequest, planning.ChangeProposalDiffPreview](
		"governance",
		"preview-change-proposal",
		"Evaluate read-only dry-run validation and deterministic RFC 6901 leaf-level diffPreview for either a staged proposalId or an inline draft without mutating canonical household state.",
		"read",
	))
	registerOperation(operation[planning.RejectChangeProposalRequest, planning.VersionedEnvelope[planning.ChangeProposal]](
		"governance",
		"reject-change-proposal",
		"Transition a pending ChangeProposal to rejected at its observed expectedRevision with rejection provenance and zero mutations to canonical household records.",
		"write",
	))
	registerOperation(operation[planning.SaveDecisionRecordRequest, planning.VersionedEnvelope[planning.DecisionRecord]](
		"governance",
		"save-decision-record",
		"Create or replace a versioned household DecisionRecord capturing rationale, alternatives, approving entities, snapshotDigest, and optional execution verificationRule with optimistic expectedRevision locking.",
		"write",
	))
	registerOperation(operation[planning.SaveExceptionStateRequest, planning.VersionedEnvelope[planning.ExceptionState]](
		"governance",
		"save-exception-state",
		"Create or replace a versioned alert ExceptionState (open, acknowledged, snoozed with strict snoozedUntil civil date, or resolved) keyed by canonical fingerprint with optimistic expectedRevision locking.",
		"write",
	))
	registerOperation(operation[planning.StageChangeProposalRequest, planning.StageChangeProposalResult](
		"governance",
		"stage-change-proposal",
		"Validate a multi-record C1-C5 and C10 ChangeProposal batch via dry-run overlay simulation and persist a pending proposal envelope with its deterministic diffPreview.",
		"write",
	))
	registerOperation(operation[planning.VerifyDecisionExecutionRequest, planning.VerifyDecisionExecutionResult](
		"governance",
		"verify-decision-execution",
		"Deterministically verify approved or executed DecisionRecords against subsequent bank postings, brokerage flows, brokerage trades, or paycheck observations in exact integer cents inside one read-only snapshot.",
		"read",
	))

	registerOperationDispatcher(dispatchGovernanceOp)
}

func dispatchGovernanceOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "archive-decision-record":
		var q planning.ArchiveDecisionRecordRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveDecisionRecord(ctx, q)
		})
		return res, err, true
	case "archive-exception-state":
		var q planning.ArchiveExceptionStateRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveExceptionState(ctx, q)
		})
		return res, err, true
	case "commit-change-proposal":
		var q planning.CommitChangeProposalRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.CommitChangeProposal(ctx, q)
		})
		return res, err, true
	case "get-change-proposal":
		var q planning.GetChangeProposalRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetChangeProposal(ctx, q)
		})
		return res, err, true
	case "get-decision-record":
		var q planning.GetDecisionRecordRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetDecisionRecord(ctx, q)
		})
		return res, err, true
	case "get-exception-state":
		var q planning.GetExceptionStateRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetExceptionState(ctx, q)
		})
		return res, err, true
	case "list-change-proposals":
		var q planning.ListChangeProposalsRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListChangeProposals(ctx, q)
		})
		return res, err, true
	case "list-decision-records":
		var q planning.ListDecisionRecordsRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListDecisionRecords(ctx, q)
		})
		return res, err, true
	case "list-exception-states":
		var q planning.ListExceptionStatesRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListExceptionStates(ctx, q)
		})
		return res, err, true
	case "preview-change-proposal":
		var q planning.PreviewChangeProposalRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.PreviewChangeProposal(ctx, q)
		})
		return res, err, true
	case "reject-change-proposal":
		var q planning.RejectChangeProposalRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.RejectChangeProposal(ctx, q)
		})
		return res, err, true
	case "save-decision-record":
		var q planning.SaveDecisionRecordRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveDecisionRecord(ctx, q)
		})
		return res, err, true
	case "save-exception-state":
		var q planning.SaveExceptionStateRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveExceptionState(ctx, q)
		})
		return res, err, true
	case "stage-change-proposal":
		var q planning.StageChangeProposalRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.StageChangeProposal(ctx, q)
		})
		return res, err, true
	case "verify-decision-execution":
		var q planning.VerifyDecisionExecutionRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.VerifyDecisionExecution(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
