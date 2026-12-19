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

func decodeOtherAssetStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[OtherAsset], error) {
	var zero VersionedEnvelope[OtherAsset]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored other asset record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored other asset record revision")
	}
	env, err := DecodeVersioned[OtherAsset]([]byte(stored.Envelope), OtherAssetSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored other asset revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeOtherAssetCurrentRecord(env VersionedEnvelope[OtherAsset], rev int64) ([]byte, json.RawMessage, error) {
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

func cloneNormalizedOtherAsset(a OtherAsset) OtherAsset {
	out := a
	out.ValuationUSD = cloneOtherAssetUSD(a.ValuationUSD)
	out.CostBasisUSD = cloneOtherAssetUSD(a.CostBasisUSD)
	if len(a.DocumentRefIDs) == 0 {
		out.DocumentRefIDs = nil
	} else {
		out.DocumentRefIDs = slices.Clone(a.DocumentRefIDs)
		slices.Sort(out.DocumentRefIDs)
	}
	return out
}

func otherAssetUSDEqual(a, b *USD) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Cents() == b.Cents()
}

func otherAssetsEqual(a, b OtherAsset) bool {
	return a.ID == b.ID &&
		a.Kind == b.Kind &&
		a.Name == b.Name &&
		otherAssetUSDEqual(a.ValuationUSD, b.ValuationUSD) &&
		a.ValuedAsOf == b.ValuedAsOf &&
		otherAssetUSDEqual(a.CostBasisUSD, b.CostBasisUSD) &&
		a.CustodyNote == b.CustodyNote &&
		slices.Equal(a.DocumentRefIDs, b.DocumentRefIDs)
}

func readActiveOtherAsset(tx household.Reader, id string) (int64, VersionedEnvelope[OtherAsset], error) {
	raw, err := tx.Get(storage.K(otherAssetCollection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, VersionedEnvelope[OtherAsset]{}, errNotFound(fmt.Sprintf("other asset %q not found", id))
		}
		return 0, VersionedEnvelope[OtherAsset]{}, err
	}
	rev, env, err := decodeOtherAssetStoredEnvelope(raw)
	if err != nil {
		return 0, VersionedEnvelope[OtherAsset]{}, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, VersionedEnvelope[OtherAsset]{}, errNotFound(fmt.Sprintf("other asset %q not found", id))
	}
	if env.Payload.ID != id {
		return 0, VersionedEnvelope[OtherAsset]{}, fmt.Errorf("stored other asset payload id %q does not match key %q", env.Payload.ID, id)
	}
	env.Payload = cloneNormalizedOtherAsset(env.Payload)
	return rev, env, nil
}

func listActiveOtherAssetsTx(tx household.Reader, kind OtherAssetKind) ([]VersionedEnvelope[OtherAsset], error) {
	rows, err := storage.Scan(tx, otherAssetCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[OtherAsset], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeOtherAssetStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored other asset payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		env.Payload = cloneNormalizedOtherAsset(env.Payload)
		if kind != "" && env.Payload.Kind != kind {
			continue
		}
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[OtherAsset]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func resolveOtherAssetDocumentRefs(tx household.Reader, origDocRefIDs []string) error {
	for i, docID := range origDocRefIDs {
		if _, _, err := readActiveDocumentRef(tx, docID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payload", contractjson.At("documentRefIds", contractjson.At(strconv.Itoa(i), fmt.Errorf("document ref %q does not exist or is archived", docID))))
			}
			return err
		}
	}
	return nil
}

func saveOtherAssetTx(tx household.Writer, now time.Time, req SaveOtherAssetRequest) (VersionedEnvelope[OtherAsset], error) {
	var zero VersionedEnvelope[OtherAsset]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	origDocRefIDs := slices.Clone(req.Payload.DocumentRefIDs)
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	payload := cloneNormalizedOtherAsset(canonReq.Payload)
	id := payload.ID

	var nextRev int64
	curRev, curEnv, err := readActiveOtherAsset(tx, id)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision == "" {
			return zero, errAlreadyExists(fmt.Sprintf("other asset %q already exists", id))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("other asset %q is at revision %s", id, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		if otherAssetsEqual(payload, curEnv.Payload) &&
			canonReq.EffectiveAt == curEnv.EffectiveAt &&
			canonReq.ActorEntityID == curEnv.ActorEntityID &&
			canonReq.SourceDocID == curEnv.SourceDocID &&
			canonReq.ProposalID == curEnv.ProposalID {
			return curEnv, nil
		}
	case errors.Is(err, ErrNotFound):
		latestRev, histErr := storage.LatestRevision(tx, otherAssetRevisionCollection, []string{id})
		if histErr != nil {
			return zero, histErr
		}
		if canonReq.ExpectedRevision == "" {
			if latestRev > 0 {
				return zero, errAlreadyExists(fmt.Sprintf("other asset %q is archived and its ID remains reserved", id))
			}
			nextRev = 1
		} else {
			return zero, errNotFound(fmt.Sprintf("other asset %q not found", id))
		}
	default:
		return zero, err
	}

	if err := resolveOtherAssetDocumentRefs(tx, origDocRefIDs); err != nil {
		return zero, err
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[OtherAsset]{
		SchemaVersion: OtherAssetSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       payload,
	}
	currentBytes, payloadRaw, err := encodeOtherAssetCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  otherAssetCurrentCollection,
		RevisionCollection: otherAssetRevisionCollection,
		EntityParts:        []string{id},
		CurrentValue:       currentBytes,
		SchemaVersion:      OtherAssetSchemaVersion,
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

// SaveOtherAsset creates or replaces an OtherAsset in one transaction over
// v1/otherasset and append-only v1/otherassetrev using C0 WriteDual.
//
// Validation (including offline secret/BIP-39 rejection via
// ValidateNoSecretMaterial) runs before any write. Every ID in documentRefIds
// must resolve to an active C2 DocumentRef inside the same write transaction.
// Omit ExpectedRevision to create (returning ErrAlreadyExists for active or
// archived IDs); supply the current C0 revision to replace (returning
// ErrRevisionConflict on mismatch with zero revisions appended, or returning
// the current envelope unchanged on a guarded no-op).
func (h *Household) SaveOtherAsset(ctx context.Context, req SaveOtherAssetRequest) (VersionedEnvelope[OtherAsset], error) {
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[OtherAsset]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[OtherAsset], error) {
		return saveOtherAssetTx(tx, time.Now().UTC(), req)
	})
}

// GetOtherAsset returns the current active VersionedEnvelope for id, or
// ErrNotFound when the key is missing or archived.
func (h *Household) GetOtherAsset(ctx context.Context, id string) (VersionedEnvelope[OtherAsset], error) {
	if err := ValidateOtherAssetID(id); err != nil {
		return VersionedEnvelope[OtherAsset]{}, contractjson.At("id", err)
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[OtherAsset], error) {
		_, env, err := readActiveOtherAsset(tx, id)
		return env, err
	})
}

// ListOtherAssets returns active OtherAsset envelopes ordered by ascending ID,
// optionally filtered by one exact OtherAssetKind, hiding tombstoned records.
// Returns an empty non-nil slice on zero matches.
func (h *Household) ListOtherAssets(ctx context.Context, req ListOtherAssetsRequest) ([]VersionedEnvelope[OtherAsset], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[OtherAsset], error) {
		return listActiveOtherAssetsTx(tx, req.Kind)
	})
}

func archiveOtherAssetTx(tx household.Writer, now time.Time, req ArchiveOtherAssetRequest) (VersionedEnvelope[OtherAsset], error) {
	var zero VersionedEnvelope[OtherAsset]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveOtherAsset(tx, req.ID)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("other asset %q is at revision %s", req.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  otherAssetCurrentCollection,
		RevisionCollection: otherAssetRevisionCollection,
		EntityParts:        []string{req.ID},
		SchemaVersion:      OtherAssetSchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        req.EffectiveAt,
		RecordedAt:         now,
		ActorEntityID:      req.ActorEntityID,
		SourceDocID:        req.SourceDocID,
		ProposalID:         req.ProposalID,
		Payload:            json.RawMessage(payloadRaw),
	}); err != nil {
		return zero, err
	}
	return VersionedEnvelope[OtherAsset]{
		SchemaVersion: OtherAssetSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusTombstoned,
		EffectiveAt:   req.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: req.ActorEntityID,
		SourceDocID:   req.SourceDocID,
		ProposalID:    req.ProposalID,
		Payload:       curEnv.Payload,
	}, nil
}

// ArchiveOtherAsset tombstones an active OtherAsset at its observed revision in
// one transaction using C0 TombstoneDual, removing it from active reads and
// listings while preserving immutable revision history and reserving its ID.
func (h *Household) ArchiveOtherAsset(ctx context.Context, req ArchiveOtherAssetRequest) (VersionedEnvelope[OtherAsset], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[OtherAsset]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[OtherAsset], error) {
		return archiveOtherAssetTx(tx, time.Now().UTC(), req)
	})
}
