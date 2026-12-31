package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func decodeStandingAuthStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[StandingAuthorization], error) {
	var zero VersionedEnvelope[StandingAuthorization]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored standing authorization: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored standing authorization revision")
	}
	env, err := DecodeVersioned[StandingAuthorization]([]byte(stored.Envelope), StandingAuthorizationSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored standing authorization revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeStandingAuthCurrentRecord(env VersionedEnvelope[StandingAuthorization], rev int64) ([]byte, json.RawMessage, error) {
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

func decodeStandingAuthUsageStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[StandingAuthorizationUsage], error) {
	var zero VersionedEnvelope[StandingAuthorizationUsage]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored standing authorization usage: %w", err)
	}
	if stored.Revision != 1 {
		return 0, zero, fmt.Errorf("invalid stored standing authorization usage revision %d (must be 1)", stored.Revision)
	}
	env, err := DecodeVersioned[StandingAuthorizationUsage]([]byte(stored.Envelope), StandingAuthorizationUsageSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored standing authorization usage revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeStandingAuthUsageCurrentRecord(env VersionedEnvelope[StandingAuthorizationUsage], rev int64) ([]byte, json.RawMessage, error) {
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

func readActiveStandingAuthorization(tx household.Reader, id string) (int64, VersionedEnvelope[StandingAuthorization], error) {
	var zero VersionedEnvelope[StandingAuthorization]
	raw, err := tx.Get(storage.K(standingAuthorizationCollection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, errNotFound(fmt.Sprintf("standing authorization %q not found", id))
		}
		return 0, zero, err
	}
	rev, env, err := decodeStandingAuthStoredEnvelope(raw)
	if err != nil {
		return 0, zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, errNotFound(fmt.Sprintf("standing authorization %q not found", id))
	}
	if env.Payload.ID != id {
		return 0, zero, fmt.Errorf("stored standing authorization payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, fmt.Errorf("invalid stored standing authorization payload: %w", err)
	}
	env.Payload = canon
	return rev, env, nil
}

func readActiveStandingAuthorizationsTx(tx household.Reader) ([]VersionedEnvelope[StandingAuthorization], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	rows, err := storage.Scan(tx, standingAuthorizationCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[StandingAuthorization], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeStandingAuthStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored standing authorization payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored standing authorization payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[StandingAuthorization]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func readStandingAuthorizationAsOfTx(tx household.Reader, id, asOf string) (*VersionedEnvelope[StandingAuthorization], bool, error) {
	if tx == nil {
		return nil, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateStandingAuthGrantID(id); err != nil {
		return nil, false, contractjson.At("id", err)
	}
	if err := validateOtherAssetEffectiveAt(asOf); err != nil {
		return nil, false, contractjson.At("asOf", err)
	}
	storedEnv, err := storage.ReadAsOf[StandingAuthorization](
		tx,
		standingAuthorizationRevisionCollection,
		[]string{id},
		storage.AsOfQuery{EffectiveDate: asOf},
		StandingAuthorizationSchemaVersion,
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
		return nil, false, fmt.Errorf("stored standing authorization payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return nil, false, fmt.Errorf("invalid stored standing authorization payload: %w", err)
	}
	env.Payload = canon
	return &env, true, nil
}

func listStandingAuthorizationsAsOfTx(tx household.Reader, asOf string) ([]VersionedEnvelope[StandingAuthorization], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := validateOtherAssetEffectiveAt(asOf); err != nil {
		return nil, contractjson.At("asOf", err)
	}
	records, err := storage.ScanAsOf[StandingAuthorization](
		tx,
		standingAuthorizationRevisionCollection,
		nil,
		storage.AsOfQuery{EffectiveDate: asOf},
		StandingAuthorizationSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[StandingAuthorization], 0, len(records))
	for _, rec := range records {
		env := fromStorageEnvelope(rec.Envelope)
		if len(rec.EntityParts) != 1 || env.Payload.ID != rec.EntityParts[0] {
			return nil, fmt.Errorf("stored standing authorization payload id %q does not match key %v", env.Payload.ID, rec.EntityParts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored standing authorization payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[StandingAuthorization]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func readStandingAuthorizationRevisionTx(tx household.Reader, grantID string, rev int64) (VersionedEnvelope[StandingAuthorization], error) {
	var zero VersionedEnvelope[StandingAuthorization]
	key := household.Key{
		Collection: standingAuthorizationRevisionCollection,
		Parts:      []string{grantID, storage.FormatRevisionKey(rev)},
	}
	raw, err := tx.Get(key)
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return zero, errNotFound(fmt.Sprintf("standing authorization %q revision %d not found", grantID, rev))
		}
		return zero, err
	}
	_, env, err := decodeStandingAuthStoredEnvelope(raw)
	if err != nil {
		return zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return zero, errNotFound(fmt.Sprintf("standing authorization %q revision %d is not active", grantID, rev))
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return zero, fmt.Errorf("invalid stored standing authorization payload: %w", err)
	}
	env.Payload = canon
	return env, nil
}

func cloneStandingAuthLimits(src map[StandingAuthorizationClass]StandingAuthorizationClassLimit) map[StandingAuthorizationClass]StandingAuthorizationClassLimit {
	if src == nil {
		return nil
	}
	out := make(map[StandingAuthorizationClass]StandingAuthorizationClassLimit, len(src))
	for k, v := range src {
		out[k] = StandingAuthorizationClassLimit{
			Single:     cloneUSDPtr(v.Single),
			Cumulative: cloneUSDPtr(v.Cumulative),
		}
	}
	return out
}

func cloneStandingAuthEvidence(src StandingAuthorizationEvidence) StandingAuthorizationEvidence {
	return StandingAuthorizationEvidence{
		RequireSourceDocID:            src.RequireSourceDocID,
		RequireCompletenessCloseReady: src.RequireCompletenessCloseReady,
		RequireVerifiedEvidenceRefs:   src.RequireVerifiedEvidenceRefs,
		MinAuthorityRank:              cloneIntPtr(src.MinAuthorityRank),
		RequiredSourceDomains:         slices.Clone(src.RequiredSourceDomains),
	}
}

func cloneStandingAuthorization(src StandingAuthorization) StandingAuthorization {
	return StandingAuthorization{
		ID:                src.ID,
		Title:             src.Title,
		Limits:            cloneStandingAuthLimits(src.Limits),
		AuthorizedActors:  slices.Clone(src.AuthorizedActors),
		PermittedDomains:  slices.Clone(src.PermittedDomains),
		PermittedAccounts: slices.Clone(src.PermittedAccounts),
		RequiredEvidence:  cloneStandingAuthEvidence(src.RequiredEvidence),
		CumulativePeriod:  src.CumulativePeriod,
		EffectiveFrom:     src.EffectiveFrom,
		ExpiresAt:         src.ExpiresAt,
		RevokedAt:         src.RevokedAt,
		RevokedBy:         src.RevokedBy,
		RevocationReason:  src.RevocationReason,
		ProhibitedActions: slices.Clone(src.ProhibitedActions),
		ApprovedBy:        slices.Clone(src.ApprovedBy),
		SnapshotDigest:    src.SnapshotDigest,
	}
}

func standingAuthWideningError(msg string, path ...string) error {
	err := errors.New(StandingAuthReasonGrantWideningRequiresNewGrantID + ": " + msg)
	for i := len(path) - 1; i >= 0; i-- {
		err = contractjson.At(path[i], err)
	}
	return contractjson.At("payload", err)
}

func sliceIsSubset[T comparable](sub, super []T) bool {
	if len(sub) == 0 {
		return true
	}
	set := make(map[T]struct{}, len(super))
	for _, v := range super {
		set[v] = struct{}{}
	}
	for _, v := range sub {
		if _, ok := set[v]; !ok {
			return false
		}
	}
	return true
}

// checkStandingAuthorizationNarrowing enforces strict structural-diff
// monotonic narrowing between canonicalized prev and next active
// StandingAuthorization payloads (ADR-0007 INV-0007-04).
//
// Rather than performing a field-by-field spot check, it constructs a cloned
// verified copy of prev, applies only edits proven to be equal or strictly
// narrower across every grant axis (including every Limits class key and cap),
// and closes with a full structural DeepEqual + canonical JSON equality check
// against next so any unhandled or sneaked-in widening (e.g., a title-only edit
// sneaking in a changed Limits key or cap) fails closed with ErrInvalidInput
// carrying StandingAuthReasonGrantWideningRequiresNewGrantID.
func checkStandingAuthorizationNarrowing(prev, next StandingAuthorization) error {
	verified := cloneStandingAuthorization(prev)

	// 1. ID is immutable.
	if next.ID != prev.ID {
		return standingAuthWideningError("grant id cannot change in place", "id")
	}

	// 2. Title may be updated (already validated by Canonical).
	verified.Title = next.Title

	// 3. Limits: structural map diff across all keys.
	//    next.Limits keys must be a subset of prev.Limits keys; for each
	//    retained monetary class, single <= prev.single and cumulative <= prev.cumulative.
	nextLimitKeys := make([]StandingAuthorizationClass, 0, len(next.Limits))
	for cls := range next.Limits {
		nextLimitKeys = append(nextLimitKeys, cls)
	}
	slices.Sort(nextLimitKeys)
	for _, cls := range nextLimitKeys {
		prevLim, existed := prev.Limits[cls]
		if !existed {
			return standingAuthWideningError(fmt.Sprintf("cannot add operation class %q to an existing grant", cls), "limits", string(cls))
		}
		nextLim := next.Limits[cls]
		if cls.ImpactRequired() {
			if prevLim.Single == nil || nextLim.Single == nil || nextLim.Single.Cents() > prevLim.Single.Cents() {
				return standingAuthWideningError(fmt.Sprintf("cannot increase single limit for class %q", cls), "limits", string(cls), "single")
			}
			if prevLim.Cumulative == nil || nextLim.Cumulative == nil || nextLim.Cumulative.Cents() > prevLim.Cumulative.Cents() {
				return standingAuthWideningError(fmt.Sprintf("cannot increase cumulative limit for class %q", cls), "limits", string(cls), "cumulative")
			}
		} else if !reflect.DeepEqual(prevLim, nextLim) {
			return standingAuthWideningError(fmt.Sprintf("cannot modify ungated class %q limit entry", cls), "limits", string(cls))
		}
	}
	verified.Limits = cloneStandingAuthLimits(next.Limits)

	// 4. AuthorizedActors: next ⊆ prev.
	if !sliceIsSubset(next.AuthorizedActors, prev.AuthorizedActors) {
		return standingAuthWideningError("cannot add authorizedActors to an existing grant", "authorizedActors")
	}
	verified.AuthorizedActors = slices.Clone(next.AuthorizedActors)

	// 5. PermittedDomains: if prev is constrained (non-empty), next must stay non-empty and next ⊆ prev.
	if len(prev.PermittedDomains) > 0 {
		if len(next.PermittedDomains) == 0 || !sliceIsSubset(next.PermittedDomains, prev.PermittedDomains) {
			return standingAuthWideningError("cannot widen permittedDomains on an existing grant", "permittedDomains")
		}
	}
	verified.PermittedDomains = slices.Clone(next.PermittedDomains)

	// 6. PermittedAccounts: if prev is constrained (non-empty), next must stay non-empty and next ⊆ prev.
	if len(prev.PermittedAccounts) > 0 {
		if len(next.PermittedAccounts) == 0 || !sliceIsSubset(next.PermittedAccounts, prev.PermittedAccounts) {
			return standingAuthWideningError("cannot widen permittedAccounts on an existing grant", "permittedAccounts")
		}
	}
	verified.PermittedAccounts = slices.Clone(next.PermittedAccounts)

	// 7. RequiredEvidence: nested structural diff (strictly equal or stricter).
	verifiedEv := cloneStandingAuthEvidence(prev.RequiredEvidence)
	if prev.RequiredEvidence.RequireSourceDocID && !next.RequiredEvidence.RequireSourceDocID {
		return standingAuthWideningError("cannot disable requireSourceDocId on an existing grant", "requiredEvidence", "requireSourceDocId")
	}
	verifiedEv.RequireSourceDocID = next.RequiredEvidence.RequireSourceDocID

	if prev.RequiredEvidence.RequireCompletenessCloseReady && !next.RequiredEvidence.RequireCompletenessCloseReady {
		return standingAuthWideningError("cannot disable requireCompletenessCloseReady on an existing grant", "requiredEvidence", "requireCompletenessCloseReady")
	}
	verifiedEv.RequireCompletenessCloseReady = next.RequiredEvidence.RequireCompletenessCloseReady

	if prev.RequiredEvidence.RequireVerifiedEvidenceRefs && !next.RequiredEvidence.RequireVerifiedEvidenceRefs {
		return standingAuthWideningError("cannot disable requireVerifiedEvidenceRefs on an existing grant", "requiredEvidence", "requireVerifiedEvidenceRefs")
	}
	verifiedEv.RequireVerifiedEvidenceRefs = next.RequiredEvidence.RequireVerifiedEvidenceRefs

	if prev.RequiredEvidence.MinAuthorityRank != nil {
		if next.RequiredEvidence.MinAuthorityRank == nil || *next.RequiredEvidence.MinAuthorityRank > *prev.RequiredEvidence.MinAuthorityRank {
			return standingAuthWideningError("cannot clear or loosen minAuthorityRank on an existing grant", "requiredEvidence", "minAuthorityRank")
		}
	}
	verifiedEv.MinAuthorityRank = cloneIntPtr(next.RequiredEvidence.MinAuthorityRank)

	if !sliceIsSubset(prev.RequiredEvidence.RequiredSourceDomains, next.RequiredEvidence.RequiredSourceDomains) {
		return standingAuthWideningError("cannot remove requiredSourceDomains on an existing grant", "requiredEvidence", "requiredSourceDomains")
	}
	verifiedEv.RequiredSourceDomains = slices.Clone(next.RequiredEvidence.RequiredSourceDomains)

	if !reflect.DeepEqual(verifiedEv, next.RequiredEvidence) {
		return standingAuthWideningError("unrecognized requiredEvidence change cannot be applied in place", "requiredEvidence")
	}
	verified.RequiredEvidence = verifiedEv

	// 8. CumulativePeriod is immutable after rev 1.
	if next.CumulativePeriod != prev.CumulativePeriod {
		return standingAuthWideningError("cumulativePeriod is immutable after revision 1", "cumulativePeriod")
	}

	// 9. EffectiveFrom: next >= prev (cannot move start date earlier).
	if next.EffectiveFrom < prev.EffectiveFrom {
		return standingAuthWideningError("cannot move effectiveFrom earlier on an existing grant", "effectiveFrom")
	}
	verified.EffectiveFrom = next.EffectiveFrom

	// 10. ExpiresAt: next <= prev (cannot extend expiry later).
	if next.ExpiresAt > prev.ExpiresAt {
		return standingAuthWideningError("cannot extend expiresAt on an existing grant", "expiresAt")
	}
	verified.ExpiresAt = next.ExpiresAt

	// 11. ProhibitedActions: prev ⊆ next (cannot remove any prohibited action).
	if !sliceIsSubset(prev.ProhibitedActions, next.ProhibitedActions) {
		return standingAuthWideningError("cannot remove prohibitedActions from an existing grant", "prohibitedActions")
	}
	verified.ProhibitedActions = slices.Clone(next.ProhibitedActions)

	// 12. ApprovedBy may reflect the active entities approving the narrowing revision.
	verified.ApprovedBy = slices.Clone(next.ApprovedBy)

	// 13. SnapshotDigest: adding a pin is narrowing; clearing or swapping an existing pin fails closed.
	if prev.SnapshotDigest != "" && next.SnapshotDigest != prev.SnapshotDigest {
		return standingAuthWideningError("cannot clear or replace an existing snapshotDigest pin in place", "snapshotDigest")
	}
	verified.SnapshotDigest = next.SnapshotDigest

	// 14. Structural-diff closure check: verified MUST structurally and wire-equally match next.
	if !reflect.DeepEqual(verified, next) {
		return standingAuthWideningError("grant payload contains a change not permitted under monotonic narrowing")
	}
	verifiedRaw, err := json.Marshal(verified)
	if err != nil {
		return err
	}
	nextRaw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if !bytes.Equal(verifiedRaw, nextRaw) {
		return standingAuthWideningError("canonical grant representation diverges from verified narrowing")
	}
	return nil
}

func resolveStandingAuthApprovedBy(tx household.Reader, origApprovedBy []string) error {
	for i, entityID := range origApprovedBy {
		if _, _, err := readActiveHouseholdEntity(tx, entityID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payload", contractjson.At("approvedBy", contractjson.At(strconv.Itoa(i), fmt.Errorf("approving entity %q does not exist or is archived", entityID))))
			}
			return err
		}
	}
	return nil
}

func saveStandingAuthorizationTx(tx household.Writer, now time.Time, req SaveStandingAuthorizationRequest) (VersionedEnvelope[StandingAuthorization], error) {
	var zero VersionedEnvelope[StandingAuthorization]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	origApprovedBy := slices.Clone(req.Payload.ApprovedBy)
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	newPayloadRaw, err := json.Marshal(canonReq.Payload)
	if err != nil {
		return zero, err
	}

	id := canonReq.Payload.ID
	var nextRev int64
	curRev, curEnv, err := readActiveStandingAuthorization(tx, id)
	switch {
	case err == nil:
		// Revoked grants are permanently terminal: reject all re-saves with ErrRevisionConflict.
		if curEnv.Payload.RevokedAt != "" {
			return zero, errRevisionConflict(fmt.Sprintf("standing authorization %q is revoked and permanently terminal", id))
		}
		if canonReq.ExpectedRevision.IsEmpty() {
			return zero, errAlreadyExists(fmt.Sprintf("standing authorization %q already exists", id))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("standing authorization %q is at revision %s", id, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		curPayloadRaw, marshalErr := json.Marshal(curEnv.Payload)
		if marshalErr != nil {
			return zero, marshalErr
		}
		if bytes.Equal(newPayloadRaw, curPayloadRaw) &&
			canonReq.EffectiveAt == curEnv.EffectiveAt &&
			canonReq.ActorEntityID == curEnv.ActorEntityID &&
			canonReq.SourceDocID == curEnv.SourceDocID &&
			canonReq.ProposalID == curEnv.ProposalID {
			if err := resolveStandingAuthApprovedBy(tx, origApprovedBy); err != nil {
				return zero, err
			}
			return curEnv, nil
		}
		if err := checkStandingAuthorizationNarrowing(curEnv.Payload, canonReq.Payload); err != nil {
			return zero, err
		}
	case errors.Is(err, ErrNotFound):
		latestRev, histErr := storage.LatestRevision(tx, standingAuthorizationRevisionCollection, []string{id})
		if histErr != nil {
			return zero, histErr
		}
		if latestRev == 0 {
			if !canonReq.ExpectedRevision.IsEmpty() {
				return zero, errNotFound(fmt.Sprintf("standing authorization %q not found", id))
			}
			nextRev = 1
		} else {
			return zero, errRevisionConflict(fmt.Sprintf("standing authorization %q has existing terminal history at revision %s; issue a new grant id", id, RevisionFromInt64(latestRev)))
		}
	default:
		return zero, err
	}

	if err := resolveStandingAuthApprovedBy(tx, origApprovedBy); err != nil {
		return zero, err
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[StandingAuthorization]{
		SchemaVersion: StandingAuthorizationSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       canonReq.Payload,
	}
	currentBytes, payloadRaw, err := encodeStandingAuthCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  standingAuthorizationCurrentCollection,
		RevisionCollection: standingAuthorizationRevisionCollection,
		EntityParts:        []string{id},
		CurrentValue:       currentBytes,
		SchemaVersion:      StandingAuthorizationSchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        canonReq.EffectiveAt,
		RecordedAt:         now,
		ActorEntityID:      canonReq.ActorEntityID,
		SourceDocID:        canonReq.SourceDocID,
		ProposalID:         canonReq.ProposalID,
		Payload:            payloadRaw,
	}); err != nil {
		return zero, err
	}
	return env, nil
}

// SaveStandingAuthorization creates (revision 1) or monotonically narrows
// (revision N+1 at expectedRevision == N) a StandingAuthorization in one atomic
// transaction over v1/standingauthorization and v1/standingauthorizationrev.
//
// Active grant updates enforce a strict structural-diff narrowing check: any
// widening—including title-only edits that sneak in a changed Limits key or
// cap—fails closed with ErrInvalidInput (grant_widening_requires_new_grant_id).
// Revoked grants are permanently terminal and reject any re-save with
// ErrRevisionConflict. Every entity ID in payload.approvedBy must resolve to an
// active HouseholdEntity at save time.
func (h *Household) SaveStandingAuthorization(ctx context.Context, req SaveStandingAuthorizationRequest) (VersionedEnvelope[StandingAuthorization], error) {
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[StandingAuthorization]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[StandingAuthorization], error) {
		return saveStandingAuthorizationTx(tx, time.Now().UTC(), req)
	})
}

// GetStandingAuthorization returns the StandingAuthorization identified by
// req.ID. When req.AsOf is empty it reads the current row from
// v1/standingauthorization; when req.AsOf is supplied (YYYY-MM-DD) it resolves
// bi-temporally from v1/standingauthorizationrev via storage.ReadAsOf.
func (h *Household) GetStandingAuthorization(ctx context.Context, req GetStandingAuthorizationRequest) (VersionedEnvelope[StandingAuthorization], error) {
	var zero VersionedEnvelope[StandingAuthorization]
	if err := req.Validate(); err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[StandingAuthorization], error) {
		if req.AsOf == "" {
			_, env, err := readActiveStandingAuthorization(tx, req.ID)
			return env, err
		}
		env, ok, err := readStandingAuthorizationAsOfTx(tx, req.ID, req.AsOf)
		if err != nil {
			return zero, err
		}
		if !ok {
			return zero, errNotFound(fmt.Sprintf("standing authorization %q not found as of %s", req.ID, req.AsOf))
		}
		return *env, nil
	})
}

// ListStandingAuthorizations returns StandingAuthorization envelopes sorted
// ascending by ID, optionally filtered by actorId, operationClass, revocation
// inclusion (revoked grants excluded by default), and bi-temporal asOf date.
func (h *Household) ListStandingAuthorizations(ctx context.Context, req ListStandingAuthorizationsRequest) ([]VersionedEnvelope[StandingAuthorization], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[StandingAuthorization], error) {
		var (
			all []VersionedEnvelope[StandingAuthorization]
			err error
		)
		if req.AsOf == "" {
			all, err = readActiveStandingAuthorizationsTx(tx)
		} else {
			all, err = listStandingAuthorizationsAsOfTx(tx, req.AsOf)
		}
		if err != nil {
			return nil, err
		}
		out := make([]VersionedEnvelope[StandingAuthorization], 0, len(all))
		for _, env := range all {
			if !req.IncludeRevoked && env.Payload.RevokedAt != "" {
				continue
			}
			if req.ActorID != "" && !slices.Contains(env.Payload.AuthorizedActors, req.ActorID) {
				continue
			}
			if req.OperationClass != "" {
				if _, ok := env.Payload.Limits[req.OperationClass]; !ok {
					continue
				}
			}
			out = append(out, env)
		}
		return out, nil
	})
}

func revokeStandingAuthorizationTx(tx household.Writer, now time.Time, req RevokeStandingAuthorizationRequest) (VersionedEnvelope[StandingAuthorization], error) {
	var zero VersionedEnvelope[StandingAuthorization]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveStandingAuthorization(tx, canonReq.ID)
	if err != nil {
		return zero, err
	}
	if curEnv.Payload.RevokedAt != "" {
		return zero, errRevisionConflict(fmt.Sprintf("standing authorization %q is already revoked", canonReq.ID))
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("standing authorization %q is at revision %s", canonReq.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	if _, _, err := readActiveHouseholdEntity(tx, canonReq.RevokedBy); err != nil {
		if errors.Is(err, ErrNotFound) {
			return zero, contractjson.At("revokedBy", fmt.Errorf("revoking entity %q does not exist or is archived", canonReq.RevokedBy))
		}
		return zero, err
	}

	revokedPayload := cloneStandingAuthorization(curEnv.Payload)
	revokedPayload.RevokedAt = canonReq.RevokedAt
	revokedPayload.RevokedBy = canonReq.RevokedBy
	revokedPayload.RevocationReason = canonReq.RevocationReason
	revokedPayload, err = revokedPayload.Canonical()
	if err != nil {
		return zero, err
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[StandingAuthorization]{
		SchemaVersion: StandingAuthorizationSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       revokedPayload,
	}
	currentBytes, payloadRaw, err := encodeStandingAuthCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  standingAuthorizationCurrentCollection,
		RevisionCollection: standingAuthorizationRevisionCollection,
		EntityParts:        []string{canonReq.ID},
		CurrentValue:       currentBytes,
		SchemaVersion:      StandingAuthorizationSchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        canonReq.EffectiveAt,
		RecordedAt:         now,
		ActorEntityID:      canonReq.ActorEntityID,
		SourceDocID:        canonReq.SourceDocID,
		ProposalID:         canonReq.ProposalID,
		Payload:            payloadRaw,
	}); err != nil {
		return zero, err
	}
	return env, nil
}

// RevokeStandingAuthorization permanently and terminally revokes an active
// StandingAuthorization at req.ExpectedRevision == N by writing revision N+1
// with RevokedAt, RevokedBy, and optional RevocationReason. Once revoked, any
// subsequent SaveStandingAuthorization or RevokeStandingAuthorization on the
// same grant ID fails with ErrRevisionConflict.
func (h *Household) RevokeStandingAuthorization(ctx context.Context, req RevokeStandingAuthorizationRequest) (VersionedEnvelope[StandingAuthorization], error) {
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[StandingAuthorization]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[StandingAuthorization], error) {
		return revokeStandingAuthorizationTx(tx, time.Now().UTC(), req)
	})
}

// recordStandingAuthorizationUsageTx atomically records an immutable rev-1
// StandingAuthorizationUsage consumption receipt inside an existing write
// transaction. It enforces deterministic usage ID derivation, verifies the
// referenced active grant revision and periodKey binding, and rejects any
// attempt to mutate an existing usage receipt with ErrRevisionConflict.
func recordStandingAuthorizationUsageTx(
	tx household.Writer,
	now time.Time,
	usage StandingAuthorizationUsage,
	actorEntityID, sourceDocID, proposalID string,
) (VersionedEnvelope[StandingAuthorizationUsage], error) {
	var zero VersionedEnvelope[StandingAuthorizationUsage]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	canonUsage, err := usage.Canonical()
	if err != nil {
		return zero, err
	}
	expectedID, err := StandingAuthUsageID(canonUsage.GrantID, canonUsage.PeriodKey, canonUsage.OperationClass, canonUsage.IdempotencyKey)
	if err != nil {
		return zero, err
	}
	if canonUsage.ID != expectedID {
		return zero, contractjson.At("id", fmt.Errorf("usage id %q does not match deterministic id %q", canonUsage.ID, expectedID))
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", actorEntityID); err != nil {
		return zero, err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", sourceDocID); err != nil {
		return zero, err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", proposalID); err != nil {
		return zero, err
	}

	grantRevNum, err := storage.ParseCanonicalRevision(canonUsage.GrantRevision.String())
	if err != nil {
		return zero, contractjson.At("grantRevision", err)
	}
	grantEnv, err := readStandingAuthorizationRevisionTx(tx, canonUsage.GrantID, grantRevNum)
	if err != nil {
		return zero, err
	}
	wantPeriodKey, err := StandingAuthPeriodKey(grantEnv.Payload.CumulativePeriod, canonUsage.RecordedAsOf)
	if err != nil {
		return zero, err
	}
	if canonUsage.PeriodKey != wantPeriodKey {
		return zero, contractjson.At("periodKey", fmt.Errorf("periodKey %q does not match grant cumulativePeriod %q for recordedAsOf %s (want %q)", canonUsage.PeriodKey, grantEnv.Payload.CumulativePeriod, canonUsage.RecordedAsOf, wantPeriodKey))
	}

	newPayloadRaw, err := json.Marshal(canonUsage)
	if err != nil {
		return zero, err
	}

	// Immutable rev-1 check: identical replay is idempotent; any conflicting write fails closed.
	if existingRaw, getErr := tx.Get(storage.K(standingAuthUsageCollection, canonUsage.ID)); getErr == nil {
		_, existingEnv, decErr := decodeStandingAuthUsageStoredEnvelope(existingRaw)
		if decErr != nil {
			return zero, decErr
		}
		existingPayloadRaw, mErr := json.Marshal(existingEnv.Payload)
		if mErr != nil {
			return zero, mErr
		}
		if bytes.Equal(existingPayloadRaw, newPayloadRaw) {
			return existingEnv, nil
		}
		return zero, errRevisionConflict(fmt.Sprintf("standing authorization usage %q is immutable at revision 1", canonUsage.ID))
	} else if !errors.Is(getErr, household.ErrNotFound) {
		return zero, getErr
	}
	latestRev, histErr := storage.LatestRevision(tx, standingAuthUsageRevisionCollection, []string{canonUsage.ID})
	if histErr != nil {
		return zero, histErr
	}
	if latestRev != 0 {
		return zero, errRevisionConflict(fmt.Sprintf("standing authorization usage %q already has revision history %d", canonUsage.ID, latestRev))
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[StandingAuthorizationUsage]{
		SchemaVersion: StandingAuthorizationUsageSchemaVersion,
		Revision:      RevisionFromInt64(1),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonUsage.RecordedAsOf,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: actorEntityID,
		SourceDocID:   sourceDocID,
		ProposalID:    proposalID,
		Payload:       canonUsage,
	}
	currentBytes, payloadRaw, err := encodeStandingAuthUsageCurrentRecord(env, 1)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  standingAuthUsageCurrentCollection,
		RevisionCollection: standingAuthUsageRevisionCollection,
		EntityParts:        []string{canonUsage.ID},
		CurrentValue:       currentBytes,
		SchemaVersion:      StandingAuthorizationUsageSchemaVersion,
		Revision:           1,
		EffectiveAt:        canonUsage.RecordedAsOf,
		RecordedAt:         now,
		ActorEntityID:      actorEntityID,
		SourceDocID:        sourceDocID,
		ProposalID:         proposalID,
		Payload:            payloadRaw,
	}); err != nil {
		return zero, err
	}
	return env, nil
}

// listStandingAuthUsagesTx scans immutable rev-1 StandingAuthorizationUsage
// receipts inside an existing transaction, optionally filtering by grantID,
// operationClass, and periodKey, sorted ascending by usage ID.
func listStandingAuthUsagesTx(
	tx household.Reader,
	grantID string,
	opClass StandingAuthorizationClass,
	periodKey string,
) ([]VersionedEnvelope[StandingAuthorizationUsage], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	rows, err := storage.Scan(tx, standingAuthUsageCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[StandingAuthorizationUsage], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeStandingAuthUsageStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored standing authorization usage payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored standing authorization usage payload: %w", err)
		}
		env.Payload = canon
		if grantID != "" && env.Payload.GrantID != grantID {
			continue
		}
		if opClass != "" && env.Payload.OperationClass != opClass {
			continue
		}
		if periodKey != "" && env.Payload.PeriodKey != periodKey {
			continue
		}
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[StandingAuthorizationUsage]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}
