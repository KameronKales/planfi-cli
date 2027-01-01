package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func decodeChangeProposalStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[ChangeProposal], error) {
	var zero VersionedEnvelope[ChangeProposal]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored change proposal: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored change proposal revision")
	}
	env, err := DecodeVersioned[ChangeProposal]([]byte(stored.Envelope), ChangeProposalSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored change proposal revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeChangeProposalCurrentRecord(env VersionedEnvelope[ChangeProposal], rev int64) ([]byte, json.RawMessage, error) {
	payloadRaw, err := json.Marshal(env.Payload)
	if err != nil {
		return nil, nil, err
	}
	envJSON, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
		SchemaVersion: env.SchemaVersion,
		Revision:      env.Revision.String(),
		Status:        storage.EnvelopeStatus(env.Status),
		EffectiveAt:   env.EffectiveAt,
		RecordedAt:    env.RecordedAt,
		ActorEntityID: env.ActorEntityID,
		SourceDocID:   env.SourceDocID,
		ProposalID:    env.ProposalID,
		Payload:       json.RawMessage(payloadRaw),
	})
	if err != nil {
		return nil, nil, err
	}
	currentBytes, err := json.Marshal(storage.RevisionRecord{
		Revision: rev,
		Envelope: string(envJSON),
	})
	if err != nil {
		return nil, nil, err
	}
	return currentBytes, json.RawMessage(payloadRaw), nil
}

func readActiveChangeProposal(tx household.Reader, id string) (int64, VersionedEnvelope[ChangeProposal], error) {
	var zero VersionedEnvelope[ChangeProposal]
	raw, err := tx.Get(storage.K(changeProposalCollection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, errNotFound(fmt.Sprintf("change proposal %q not found", id))
		}
		return 0, zero, err
	}
	rev, env, err := decodeChangeProposalStoredEnvelope(raw)
	if err != nil {
		return 0, zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, errNotFound(fmt.Sprintf("change proposal %q not found", id))
	}
	if env.Payload.ID != id {
		return 0, zero, fmt.Errorf("stored change proposal payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, fmt.Errorf("invalid stored change proposal payload: %w", err)
	}
	env.Payload = canon
	return rev, env, nil
}

func readActiveChangeProposalsTx(tx household.Reader) ([]VersionedEnvelope[ChangeProposal], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	rows, err := storage.Scan(tx, changeProposalCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[ChangeProposal], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeChangeProposalStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored change proposal payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored change proposal payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[ChangeProposal]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func readChangeProposalAsOfTx(tx household.Reader, id, asOf string) (*VersionedEnvelope[ChangeProposal], bool, error) {
	if tx == nil {
		return nil, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateChangeProposalID(id); err != nil {
		return nil, false, contractjson.At("id", err)
	}
	if err := validateDocumentCivilDate(asOf); err != nil {
		return nil, false, contractjson.At("asOf", err)
	}
	storedEnv, err := storage.ReadAsOf[ChangeProposal](
		tx,
		changeProposalRevisionCollection,
		[]string{id},
		storage.AsOfQuery{EffectiveDate: asOf},
		ChangeProposalSchemaVersion,
		nil,
	)
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	env := fromStorageEnvelope(storedEnv)
	if env.Payload.ID != id {
		return nil, false, fmt.Errorf("stored change proposal payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return nil, false, fmt.Errorf("invalid stored change proposal payload: %w", err)
	}
	env.Payload = canon
	return &env, true, nil
}

func listChangeProposalsAsOfTx(tx household.Reader, asOf string) ([]VersionedEnvelope[ChangeProposal], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := validateDocumentCivilDate(asOf); err != nil {
		return nil, contractjson.At("asOf", err)
	}
	records, err := storage.ScanAsOf[ChangeProposal](
		tx,
		changeProposalRevisionCollection,
		nil,
		storage.AsOfQuery{EffectiveDate: asOf},
		ChangeProposalSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[ChangeProposal], 0, len(records))
	for _, rec := range records {
		env := fromStorageEnvelope(rec.Envelope)
		if len(rec.EntityParts) != 1 || env.Payload.ID != rec.EntityParts[0] {
			return nil, fmt.Errorf("stored change proposal payload id %q does not match key %v", env.Payload.ID, rec.EntityParts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored change proposal payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[ChangeProposal]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func simulateChangeProposalTx(
	base household.Reader,
	now time.Time,
	proposalID string,
	defaultEffectiveAt string,
	sourceDocID string,
	actorEntityID string,
	ops []ChangeProposalOperation,
) (ChangeProposalDiffPreview, error, error) {
	var zero ChangeProposalDiffPreview
	overlay := newOverlayReaderWriter(base)

	sourceDocResolved := sourceDocID == ""
	if !sourceDocResolved {
		if _, _, err := readActiveDocumentRef(base, sourceDocID); err == nil {
			sourceDocResolved = true
		} else if !errors.Is(err, ErrNotFound) {
			return zero, nil, err
		}
	}

	diffs := make([]ChangeProposalOperationDiff, 0, len(ops))
	valErrs := make([]ChangeProposalValidationError, 0)
	var firstErr error

	for i, op := range ops {
		res, err := dispatchChangeProposalOpTx(overlay, now, i, op, defaultEffectiveAt, actorEntityID, sourceDocID, proposalID)
		if err != nil {
			if isFatalProposalTxError(err) {
				return zero, nil, err
			}
			if firstErr == nil {
				firstErr = wrapProposalOpError(i, op.Op, err)
			}
			valErrs = append(valErrs, proposalValidationErrorFromOpErr(i, err))
			continue
		}
		diffs = append(diffs, res.diff)
	}

	if !sourceDocResolved {
		if _, _, err := readActiveDocumentRef(overlay, sourceDocID); err != nil {
			if errors.Is(err, ErrNotFound) {
				srcErr := contractjson.At("sourceDocumentRefId", fmt.Errorf("source document ref %q does not exist or is archived", sourceDocID))
				if firstErr == nil {
					firstErr = srcErr
				}
				valErrs = append(valErrs, ChangeProposalValidationError{
					Pointer: "/sourceDocumentRefId",
					Code:    "invalid_input",
					Message: sanitizeProposalValidationMessage(srcErr.Error()),
				})
			} else {
				return zero, nil, err
			}
		}
	}

	preview, err := (ChangeProposalDiffPreview{
		ProposalID:       proposalID,
		Valid:            len(valErrs) == 0,
		OperationCount:   len(ops),
		Operations:       diffs,
		ValidationErrors: valErrs,
	}).Canonical()
	if err != nil {
		return zero, nil, err
	}
	return preview, firstErr, nil
}

func clampMonotonicProposalNow(now time.Time, proposedAt string) time.Time {
	now = normalizeTxNow(now)
	if proposedTime, err := ValidateDocumentUTCInstant(proposedAt); err == nil && now.Before(proposedTime) {
		return proposedTime
	}
	return now
}

// stageChangeProposalTx validates every operation in req sequentially against
// an in-memory copy-on-write overlay, rejects invalid proposals with zero
// storage writes, and persists valid pending proposals into v1/changeproposal
// and v1/changeproposalrev via C0 WriteDual inside an existing write
// transaction.
func stageChangeProposalTx(tx household.Writer, now time.Time, req StageChangeProposalRequest) (StageChangeProposalResult, error) {
	var zero StageChangeProposalResult
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	if _, _, err := readActiveChangeProposal(tx, canonReq.ID); err == nil {
		return zero, errAlreadyExists(fmt.Sprintf("change proposal %q already exists", canonReq.ID))
	} else if !errors.Is(err, ErrNotFound) {
		return zero, err
	}
	latestRev, err := storage.LatestRevision(tx, changeProposalRevisionCollection, []string{canonReq.ID})
	if err != nil {
		return zero, err
	}
	if latestRev > 0 {
		return zero, errAlreadyExists(fmt.Sprintf("change proposal %q already exists in revision history", canonReq.ID))
	}

	now = normalizeTxNow(now)
	preview, firstErr, fatalErr := simulateChangeProposalTx(
		tx,
		now,
		canonReq.ID,
		canonReq.EffectiveAt,
		canonReq.SourceDocumentRefID,
		canonReq.ActorEntityID,
		canonReq.Operations,
	)
	if fatalErr != nil {
		return zero, fatalErr
	}
	if !preview.Valid {
		return zero, firstErr
	}

	proposedAt := now.Format(time.RFC3339Nano)
	proposal, err := (ChangeProposal{
		ID:                  canonReq.ID,
		Status:              ChangeProposalStatusPending,
		Title:               canonReq.Title,
		Summary:             canonReq.Summary,
		SourceDocumentRefID: canonReq.SourceDocumentRefID,
		ProposedBy:          canonReq.ProposedBy,
		ProposedAt:          proposedAt,
		EffectiveAt:         canonReq.EffectiveAt,
		Operations:          canonReq.Operations,
	}).Canonical()
	if err != nil {
		return zero, err
	}

	env := VersionedEnvelope[ChangeProposal]{
		SchemaVersion: ChangeProposalSchemaVersion,
		Revision:      RevisionFromInt64(1),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   proposal.EffectiveAt,
		RecordedAt:    proposedAt,
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   proposal.SourceDocumentRefID,
		Payload:       proposal,
	}
	currentBytes, payloadRaw, err := encodeChangeProposalCurrentRecord(env, 1)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  changeProposalCurrentCollection,
		RevisionCollection: changeProposalRevisionCollection,
		EntityParts:        []string{proposal.ID},
		CurrentValue:       currentBytes,
		SchemaVersion:      ChangeProposalSchemaVersion,
		Revision:           1,
		EffectiveAt:        env.EffectiveAt,
		RecordedAt:         now,
		ActorEntityID:      env.ActorEntityID,
		SourceDocID:        env.SourceDocID,
		Payload:            payloadRaw,
	}); err != nil {
		return zero, err
	}

	return StageChangeProposalResult{
		Proposal:    env,
		DiffPreview: preview,
	}, nil
}

// StageChangeProposal validates every operation in req sequentially against an
// in-memory copy-on-write overlay, rejects invalid proposals with zero storage
// writes, and persists valid pending proposals into v1/changeproposal and
// v1/changeproposalrev via C0 WriteDual.
func (h *Household) StageChangeProposal(ctx context.Context, req StageChangeProposalRequest) (StageChangeProposalResult, error) {
	var zero StageChangeProposalResult
	if _, err := req.Canonical(); err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (StageChangeProposalResult, error) {
		return stageChangeProposalTx(tx, time.Now().UTC(), req)
	})
}

// PreviewChangeProposal runs a strictly read-only dry-run simulation against
// overlayReaderWriter for either an existing proposalId or an inline draft,
// returning deterministic RFC 6901 fieldChanges and per-operation
// validationErrors without mutating storage.
func (h *Household) PreviewChangeProposal(ctx context.Context, req PreviewChangeProposalRequest) (ChangeProposalDiffPreview, error) {
	var zero ChangeProposalDiffPreview
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (ChangeProposalDiffPreview, error) {
		now := normalizeTxNow(time.Now().UTC())
		if canonReq.Draft != nil {
			draft := canonReq.Draft
			preview, _, fatalErr := simulateChangeProposalTx(
				tx,
				now,
				draft.ID,
				draft.EffectiveAt,
				draft.SourceDocumentRefID,
				draft.ActorEntityID,
				draft.Operations,
			)
			if fatalErr != nil {
				return zero, fatalErr
			}
			return preview, nil
		}

		_, curEnv, err := readActiveChangeProposal(tx, canonReq.ProposalID)
		if err != nil {
			return zero, err
		}
		proposal := curEnv.Payload
		preview, _, fatalErr := simulateChangeProposalTx(
			tx,
			now,
			proposal.ID,
			proposal.EffectiveAt,
			proposal.SourceDocumentRefID,
			curEnv.ActorEntityID,
			proposal.Operations,
		)
		if fatalErr != nil {
			return zero, fatalErr
		}
		if proposal.Status != ChangeProposalStatusPending {
			statusErr := ChangeProposalValidationError{
				Pointer: "/status",
				Code:    "revision_conflict",
				Message: fmt.Sprintf("change proposal %q has status %q and cannot be committed", proposal.ID, proposal.Status),
			}
			preview.Valid = false
			preview.ValidationErrors = append([]ChangeProposalValidationError{statusErr}, preview.ValidationErrors...)
			preview, err = preview.Canonical()
			if err != nil {
				return zero, err
			}
		}
		return preview, nil
	})
}

// GetChangeProposal returns the ChangeProposal identified by req.ID. When
// req.AsOf is empty it reads the current active row from v1/changeproposal;
// when req.AsOf is supplied (YYYY-MM-DD) it resolves bi-temporally from
// v1/changeproposalrev via storage.ReadAsOf.
func (h *Household) GetChangeProposal(ctx context.Context, req GetChangeProposalRequest) (VersionedEnvelope[ChangeProposal], error) {
	var zero VersionedEnvelope[ChangeProposal]
	if err := req.Validate(); err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[ChangeProposal], error) {
		if req.AsOf == "" {
			_, env, err := readActiveChangeProposal(tx, req.ID)
			return env, err
		}
		env, ok, err := readChangeProposalAsOfTx(tx, req.ID, req.AsOf)
		if err != nil {
			return zero, err
		}
		if !ok {
			return zero, errNotFound(fmt.Sprintf("change proposal %q not found as of %s", req.ID, req.AsOf))
		}
		return *env, nil
	})
}

// ListChangeProposals returns ChangeProposal envelopes sorted ascending by ID,
// optionally filtered by status, sourceDocumentRefId, and bi-temporal asOf.
func (h *Household) ListChangeProposals(ctx context.Context, req ListChangeProposalsRequest) ([]VersionedEnvelope[ChangeProposal], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[ChangeProposal], error) {
		var (
			all []VersionedEnvelope[ChangeProposal]
			err error
		)
		if req.AsOf == "" {
			all, err = readActiveChangeProposalsTx(tx)
		} else {
			all, err = listChangeProposalsAsOfTx(tx, req.AsOf)
		}
		if err != nil {
			return nil, err
		}
		out := make([]VersionedEnvelope[ChangeProposal], 0, len(all))
		for _, env := range all {
			if req.Status != "" && env.Payload.Status != req.Status {
				continue
			}
			if req.SourceDocumentRefID != "" && env.Payload.SourceDocumentRefID != req.SourceDocumentRefID {
				continue
			}
			out = append(out, env)
		}
		return out, nil
	})
}

// CommitChangeProposal atomically applies all operations of a pending
// ChangeProposal inside a single h.db.Update transaction, stamping proposalId,
// sourceDocId, and actorEntityId onto every resulting C0 revision envelope,
// verifying either all approvedBy entity IDs (manual mode) or host-scoped
// standing authorization restricted strictly to {"advisor-contact"} with $0.00
// usage recording (standingAuth mode), and rolling back 100% of canonical and
// proposal writes on any failure.
func (h *Household) CommitChangeProposal(ctx context.Context, req CommitChangeProposalRequest) (CommitChangeProposalResult, error) {
	var zero CommitChangeProposalResult
	origApprovedBy := slices.Clone(req.ApprovedBy)
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}

	// Host-scope invariant: standingAuth requires a host-scoped *Household,
	// and a host-scoped *Household cannot bypass standingAuth via approvedBy.
	usingStandingAuth := canonReq.StandingAuth != nil
	if usingStandingAuth && !h.isStandingAuthScoped() {
		return zero, newStandingAuthDeniedError(StandingAuthReasonScopeRequired)
	}
	if !usingStandingAuth && h.isStandingAuthScoped() {
		return zero, newStandingAuthDeniedError(StandingAuthReasonScopeRequired)
	}

	var evalNow time.Time
	if usingStandingAuth {
		evalNow, err = h.standingAuthScope.sampleEvalInstant()
		if err != nil {
			return zero, err
		}
	}

	return transaction(ctx, h.db.Update, func(tx household.Writer) (CommitChangeProposalResult, error) {
		var clock resolvedStandingAuthClock
		if usingStandingAuth {
			clock, err = resolveStandingAuthClockTx(tx, evalNow)
			if err != nil {
				return zero, err
			}
		}

		curRev, curEnv, err := readActiveChangeProposal(tx, canonReq.ID)
		if err != nil {
			if usingStandingAuth && errors.Is(err, ErrNotFound) && canonReq.StandingAuth.ActorID != h.standingAuthScope.ActorID {
				return zero, newStandingAuthDeniedError(StandingAuthReasonActorIdentityMismatch)
			}
			return zero, err
		}
		if curEnv.Payload.Status != ChangeProposalStatusPending {
			return zero, errRevisionConflict(fmt.Sprintf("change proposal %q is already %s", canonReq.ID, curEnv.Payload.Status))
		}
		nextRev, err := checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("change proposal %q is at revision %s", canonReq.ID, RevisionFromInt64(curRev)))
			}
			return zero, err
		}

		proposal := curEnv.Payload
		commitEffectiveAt := canonReq.EffectiveAt
		if commitEffectiveAt == "" {
			commitEffectiveAt = proposal.EffectiveAt
		}

		var (
			now           time.Time
			actorEntityID string
			evalRes       EvaluateAuthorizationResult
			idemKey       string
			targetRefs    []string
		)

		if usingStandingAuth {
			domainSet := make(map[string]struct{}, len(proposal.Operations))
			proposalDomains := make([]string, 0, len(proposal.Operations))
			targetRefs = make([]string, 0, len(proposal.Operations))
			domainAsOf := commitEffectiveAt
			for _, op := range proposal.Operations {
				if op.EffectiveAt != "" && op.EffectiveAt > domainAsOf {
					domainAsOf = op.EffectiveAt
				}
				dom, ok := ChangeProposalOpDomain(op.Op)
				if !ok {
					dom = op.TargetRef.Domain
				}
				if _, seen := domainSet[dom]; !seen {
					domainSet[dom] = struct{}{}
					proposalDomains = append(proposalDomains, dom)
				}
				if len(op.TargetRef.KeyParts) > 0 {
					targetRefs = append(targetRefs, op.TargetRef.Domain+":"+op.TargetRef.KeyParts[0])
				}
			}
			slices.Sort(proposalDomains)

			expectedDigest := canonReq.StandingAuth.ExpectedSnapshotDigest
			if expectedDigest == "" {
				expectedDigest = canonReq.ExpectedSnapshotDigest
			}
			idemKey = canonReq.StandingAuth.IdempotencyKey
			if idemKey == "" {
				idemKey = fmt.Sprintf("commit-change-proposal:%s:%d", proposal.ID, nextRev)
			}
			zeroImpact := KnownBalance(USDFromCents(0))
			evalRes, err = evaluateStandingAuthForOpTx(tx, h.standingAuthScope, &clock, standingAuthOpEvalParams{
				StandingAuth:           canonReq.StandingAuth,
				OperationClass:         StandingAuthClassRoutineProposalCommit,
				OperationName:          "commit-change-proposal",
				DomainAsOf:             domainAsOf,
				Domains:                proposalDomains,
				ProposalDomains:        proposalDomains,
				ProposalID:             proposal.ID,
				Impact:                 &zeroImpact,
				ExpectedSnapshotDigest: expectedDigest,
				SourceDocID:            proposal.SourceDocumentRefID,
				IdempotencyKey:         idemKey,
			})
			if err != nil {
				return zero, err
			}
			for _, dom := range proposalDomains {
				rule := StandingAuthChangeProposalDomainPolicy(dom)
				if !rule.Allowed {
					return zero, newStandingAuthDeniedError(rule.DenyReason)
				}
			}
			now = clampMonotonicProposalNow(clock.EvalNow, proposal.ProposedAt)
			actorEntityID = canonReq.ActorEntityID
		} else {
			if canonReq.ExpectedSnapshotDigest != "" {
				state, stateErr := stateSummaryTx(tx)
				if stateErr != nil {
					return zero, stateErr
				}
				if state.Digest != canonReq.ExpectedSnapshotDigest {
					return zero, errRevisionConflict("expectedSnapshotDigest does not match current household snapshot")
				}
			}
			now = clampMonotonicProposalNow(time.Now().UTC(), proposal.ProposedAt)
			actorEntityID = canonReq.ActorEntityID
			if actorEntityID == "" {
				actorEntityID = canonReq.ApprovedBy[0]
			}
		}

		sourceDocResolved := proposal.SourceDocumentRefID == ""
		if !sourceDocResolved {
			if _, _, err := readActiveDocumentRef(tx, proposal.SourceDocumentRefID); err == nil {
				sourceDocResolved = true
			} else if !errors.Is(err, ErrNotFound) {
				return zero, err
			}
		}

		committedRevs := make([]CommittedProposalRevision, 0, len(proposal.Operations))
		for i, op := range proposal.Operations {
			res, opErr := dispatchChangeProposalOpTx(
				tx,
				now,
				i,
				op,
				proposal.EffectiveAt,
				actorEntityID,
				proposal.SourceDocumentRefID,
				proposal.ID,
			)
			if opErr != nil {
				return zero, wrapProposalOpError(i, op.Op, opErr)
			}
			committedRevs = append(committedRevs, res.committed)
		}

		if !sourceDocResolved {
			if _, _, err := readActiveDocumentRef(tx, proposal.SourceDocumentRefID); err != nil {
				if errors.Is(err, ErrNotFound) {
					return zero, contractjson.At("sourceDocumentRefId", fmt.Errorf("source document ref %q does not exist or is archived", proposal.SourceDocumentRefID))
				}
				return zero, err
			}
		}

		if !usingStandingAuth {
			for i, entityID := range origApprovedBy {
				if _, _, err := readActiveHouseholdEntity(tx, entityID); err != nil {
					if errors.Is(err, ErrNotFound) {
						return zero, contractjson.At("approvedBy", contractjson.At(strconv.Itoa(i), fmt.Errorf("approving entity %q does not exist or is archived", entityID)))
					}
					return zero, err
				}
			}
		}

		committedAt := now.Format(time.RFC3339Nano)
		updated := proposal
		updated.Status = ChangeProposalStatusCommitted
		if usingStandingAuth {
			updated.ApprovedBy = nil
			updated.StandingAuthID = evalRes.GrantID
			updated.StandingAuthRevision = evalRes.PolicyVersion
		} else {
			updated.ApprovedBy = canonReq.ApprovedBy
		}
		updated.CommittedAt = committedAt
		updated.CommittedRevisions = committedRevs
		updated, err = updated.Canonical()
		if err != nil {
			return zero, err
		}

		updatedEnv := VersionedEnvelope[ChangeProposal]{
			SchemaVersion: ChangeProposalSchemaVersion,
			Revision:      RevisionFromInt64(nextRev),
			Status:        EnvelopeStatusActive,
			EffectiveAt:   commitEffectiveAt,
			RecordedAt:    committedAt,
			ActorEntityID: actorEntityID,
			SourceDocID:   updated.SourceDocumentRefID,
			Payload:       updated,
		}
		currentBytes, payloadRaw, err := encodeChangeProposalCurrentRecord(updatedEnv, nextRev)
		if err != nil {
			return zero, err
		}
		if err := storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  changeProposalCurrentCollection,
			RevisionCollection: changeProposalRevisionCollection,
			EntityParts:        []string{updated.ID},
			CurrentValue:       currentBytes,
			SchemaVersion:      ChangeProposalSchemaVersion,
			Revision:           nextRev,
			EffectiveAt:        updatedEnv.EffectiveAt,
			RecordedAt:         now,
			ActorEntityID:      updatedEnv.ActorEntityID,
			SourceDocID:        updatedEnv.SourceDocID,
			Payload:            payloadRaw,
		}); err != nil {
			return zero, err
		}

		if usingStandingAuth {
			if _, err := recordStandingAuthUsageForEvalTx(
				tx,
				clock,
				evalRes,
				h.standingAuthScope.ActorID,
				StandingAuthClassRoutineProposalCommit,
				"commit-change-proposal",
				idemKey,
				USDFromCents(0),
				targetRefs,
				actorEntityID,
				updated.SourceDocumentRefID,
				updated.ID,
			); err != nil {
				return zero, err
			}
		}

		return CommitChangeProposalResult{
			Proposal:           updatedEnv,
			CommittedRevisions: updated.CommittedRevisions,
		}, nil
	})
}

// RejectChangeProposal transitions a pending ChangeProposal to rejected at
// curRev+1 without mutating any canonical household tables.
func (h *Household) RejectChangeProposal(ctx context.Context, req RejectChangeProposalRequest) (VersionedEnvelope[ChangeProposal], error) {
	var zero VersionedEnvelope[ChangeProposal]
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[ChangeProposal], error) {
		curRev, curEnv, err := readActiveChangeProposal(tx, canonReq.ID)
		if err != nil {
			return zero, err
		}
		if curEnv.Payload.Status != ChangeProposalStatusPending {
			return zero, errRevisionConflict(fmt.Sprintf("change proposal %q is already %s", canonReq.ID, curEnv.Payload.Status))
		}
		nextRev, err := checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("change proposal %q is at revision %s", canonReq.ID, RevisionFromInt64(curRev)))
			}
			return zero, err
		}

		now := clampMonotonicProposalNow(time.Now().UTC(), curEnv.Payload.ProposedAt)
		rejectedAt := now.Format(time.RFC3339Nano)
		rejectEffectiveAt := canonReq.EffectiveAt
		if rejectEffectiveAt == "" {
			rejectEffectiveAt = curEnv.Payload.EffectiveAt
		}
		updated := curEnv.Payload
		updated.Status = ChangeProposalStatusRejected
		updated.RejectedBy = canonReq.RejectedBy
		updated.RejectedAt = rejectedAt
		updated.RejectionReason = canonReq.RejectionReason
		updated, err = updated.Canonical()
		if err != nil {
			return zero, err
		}

		updatedEnv := VersionedEnvelope[ChangeProposal]{
			SchemaVersion: ChangeProposalSchemaVersion,
			Revision:      RevisionFromInt64(nextRev),
			Status:        EnvelopeStatusActive,
			EffectiveAt:   rejectEffectiveAt,
			RecordedAt:    rejectedAt,
			ActorEntityID: canonReq.ActorEntityID,
			SourceDocID:   updated.SourceDocumentRefID,
			Payload:       updated,
		}
		currentBytes, payloadRaw, err := encodeChangeProposalCurrentRecord(updatedEnv, nextRev)
		if err != nil {
			return zero, err
		}
		if err := storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  changeProposalCurrentCollection,
			RevisionCollection: changeProposalRevisionCollection,
			EntityParts:        []string{updated.ID},
			CurrentValue:       currentBytes,
			SchemaVersion:      ChangeProposalSchemaVersion,
			Revision:           nextRev,
			EffectiveAt:        updatedEnv.EffectiveAt,
			RecordedAt:         now,
			ActorEntityID:      updatedEnv.ActorEntityID,
			SourceDocID:        updatedEnv.SourceDocID,
			Payload:            payloadRaw,
		}); err != nil {
			return zero, err
		}
		return updatedEnv, nil
	})
}
