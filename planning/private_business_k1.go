package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// privateBusinessK1PointerError attaches an RFC 6901 JSON Pointer to a sentinel
// error (such as ErrAlreadyExists) without wrapping ErrInvalidInput so CLI and
// MCP error mapping preserve the sentinel error code alongside the pointer.
type privateBusinessK1PointerError struct {
	pointer string
	err     error
}

func (e *privateBusinessK1PointerError) Error() string        { return e.err.Error() }
func (e *privateBusinessK1PointerError) Unwrap() error        { return e.err }
func (e *privateBusinessK1PointerError) InputPointer() string { return e.pointer }

func decodePrivateBusinessK1StoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[PrivateBusinessK1], error) {
	var zero VersionedEnvelope[PrivateBusinessK1]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored private business k1 record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored private business k1 record revision")
	}
	env, err := DecodeVersioned[PrivateBusinessK1]([]byte(stored.Envelope), PrivateBusinessK1SchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored private business k1 revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodePrivateBusinessK1CurrentRecord(env VersionedEnvelope[PrivateBusinessK1], rev int64) ([]byte, json.RawMessage, error) {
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

func privateBusinessK1IntPtrEqual(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func privateBusinessK1ItemsEqual(a, b PrivateBusinessK1Items) bool {
	return a.OrdinaryBusinessIncome.Cents() == b.OrdinaryBusinessIncome.Cents() &&
		a.NetRentalRealEstateIncome.Cents() == b.NetRentalRealEstateIncome.Cents() &&
		a.OtherNetRentalIncome.Cents() == b.OtherNetRentalIncome.Cents() &&
		a.GuaranteedPayments.Cents() == b.GuaranteedPayments.Cents() &&
		a.InterestIncome.Cents() == b.InterestIncome.Cents() &&
		a.OrdinaryDividends.Cents() == b.OrdinaryDividends.Cents() &&
		a.QualifiedDividends.Cents() == b.QualifiedDividends.Cents() &&
		a.NetShortTermCapitalGain.Cents() == b.NetShortTermCapitalGain.Cents() &&
		a.NetLongTermCapitalGain.Cents() == b.NetLongTermCapitalGain.Cents() &&
		a.Section1231Gain.Cents() == b.Section1231Gain.Cents() &&
		a.Section179Deduction.Cents() == b.Section179Deduction.Cents() &&
		otherAssetUSDEqual(a.QBISection199AIncome, b.QBISection199AIncome) &&
		a.Distributions.Cents() == b.Distributions.Cents() &&
		a.FederalTaxWithheld.Cents() == b.FederalTaxWithheld.Cents() &&
		a.StateTaxWithheld.Cents() == b.StateTaxWithheld.Cents() &&
		a.StateCode == b.StateCode
}

func privateBusinessCapitalAccountsEqual(a, b *PrivateBusinessCapitalAccount) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Method == b.Method &&
		a.BeginningCapital.Cents() == b.BeginningCapital.Cents() &&
		a.Contributions.Cents() == b.Contributions.Cents() &&
		a.CurrentYearNetIncomeLoss.Cents() == b.CurrentYearNetIncomeLoss.Cents() &&
		a.OtherIncreaseDecrease.Cents() == b.OtherIncreaseDecrease.Cents() &&
		a.Distributions.Cents() == b.Distributions.Cents() &&
		a.EndingCapital.Cents() == b.EndingCapital.Cents()
}

func privateBusinessK1sEqual(a, b PrivateBusinessK1) bool {
	return a.ID == b.ID &&
		a.AssetID == b.AssetID &&
		a.TaxYear == b.TaxYear &&
		a.EntityForm == b.EntityForm &&
		a.Status == b.Status &&
		a.ActivityType == b.ActivityType &&
		privateBusinessK1IntPtrEqual(a.OwnershipPctBps, b.OwnershipPctBps) &&
		privateBusinessK1ItemsEqual(a.Items, b.Items) &&
		privateBusinessCapitalAccountsEqual(a.CapitalAccount, b.CapitalAccount) &&
		slices.Equal(a.DocumentRefIDs, b.DocumentRefIDs) &&
		a.Notes == b.Notes
}

func readActivePrivateBusinessK1(tx household.Reader, id string) (int64, VersionedEnvelope[PrivateBusinessK1], error) {
	var zero VersionedEnvelope[PrivateBusinessK1]
	raw, err := tx.Get(storage.K(privateBusinessK1Collection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, errNotFound(fmt.Sprintf("private business k1 %q not found", id))
		}
		return 0, zero, err
	}
	rev, env, err := decodePrivateBusinessK1StoredEnvelope(raw)
	if err != nil {
		return 0, zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, errNotFound(fmt.Sprintf("private business k1 %q not found", id))
	}
	if env.Payload.ID != id {
		return 0, zero, fmt.Errorf("stored private business k1 payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, fmt.Errorf("invalid stored private business k1 payload: %w", err)
	}
	env.Payload = canon
	return rev, env, nil
}

func listActivePrivateBusinessK1sTx(tx household.Reader, req ListPrivateBusinessK1sRequest) ([]VersionedEnvelope[PrivateBusinessK1], error) {
	rows, err := storage.Scan(tx, privateBusinessK1Collection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[PrivateBusinessK1], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodePrivateBusinessK1StoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored private business k1 payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored private business k1 payload: %w", err)
		}
		env.Payload = canon
		if req.TaxYear != 0 && env.Payload.TaxYear != req.TaxYear {
			continue
		}
		if req.AssetID != "" && env.Payload.AssetID != req.AssetID {
			continue
		}
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[PrivateBusinessK1]) int {
		if c := cmp.Compare(a.Payload.TaxYear, b.Payload.TaxYear); c != 0 {
			return c
		}
		if c := strings.Compare(a.Payload.AssetID, b.Payload.AssetID); c != 0 {
			return c
		}
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func resolvePrivateBusinessAsset(tx household.Reader, assetID string) error {
	_, assetEnv, err := readActiveOtherAsset(tx, assetID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return contractjson.At("payload", contractjson.At("assetId", fmt.Errorf("other asset %q does not exist or is archived", assetID)))
		}
		return err
	}
	if assetEnv.Payload.Kind != OtherAssetPrivateBusiness {
		return contractjson.At("payload", contractjson.At("assetId", fmt.Errorf("other asset %q has kind %q; expected %q", assetID, assetEnv.Payload.Kind, OtherAssetPrivateBusiness)))
	}
	return nil
}

func savePrivateBusinessK1Tx(tx household.Writer, now time.Time, req SavePrivateBusinessK1Request) (VersionedEnvelope[PrivateBusinessK1], error) {
	var zero VersionedEnvelope[PrivateBusinessK1]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	origDocRefIDs := slices.Clone(req.Payload.DocumentRefIDs)
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	payload := canonReq.Payload
	id := payload.ID

	var (
		nextRev int64
		curEnv  VersionedEnvelope[PrivateBusinessK1]
		isNoOp  bool
	)
	curRev, activeEnv, err := readActivePrivateBusinessK1(tx, id)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision.IsEmpty() {
			return zero, errAlreadyExists(fmt.Sprintf("private business k1 %q already exists", id))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("private business k1 %q is at revision %s", id, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		if privateBusinessK1sEqual(payload, activeEnv.Payload) &&
			canonReq.EffectiveAt == activeEnv.EffectiveAt &&
			canonReq.ActorEntityID == activeEnv.ActorEntityID &&
			canonReq.SourceDocID == activeEnv.SourceDocID &&
			canonReq.ProposalID == activeEnv.ProposalID {
			curEnv = activeEnv
			isNoOp = true
		}
	case errors.Is(err, ErrNotFound):
		latestRev, histErr := storage.LatestRevision(tx, privateBusinessK1RevisionCollection, []string{id})
		if histErr != nil {
			return zero, histErr
		}
		if latestRev > 0 {
			latestKey := household.Key{
				Collection: privateBusinessK1RevisionCollection,
				Parts:      []string{id, storage.FormatRevisionKey(latestRev)},
			}
			if rawLatest, getErr := tx.Get(latestKey); getErr == nil {
				if _, _, decErr := decodePrivateBusinessK1StoredEnvelope(rawLatest); decErr != nil {
					return zero, decErr
				}
			} else if !errors.Is(getErr, household.ErrNotFound) {
				return zero, getErr
			}
			if canonReq.ExpectedRevision.IsEmpty() {
				return zero, errAlreadyExists(fmt.Sprintf("private business k1 %q is archived and its ID remains reserved", id))
			}
			return zero, errNotFound(fmt.Sprintf("private business k1 %q not found", id))
		}
		if !canonReq.ExpectedRevision.IsEmpty() {
			return zero, errNotFound(fmt.Sprintf("private business k1 %q not found", id))
		}
		nextRev = 1
	default:
		return zero, err
	}

	if err := resolvePrivateBusinessAsset(tx, payload.AssetID); err != nil {
		return zero, err
	}

	// Active uniqueness invariant: at most one active PrivateBusinessK1 per (assetId, taxYear).
	existingForAssetYear, err := listActivePrivateBusinessK1sTx(tx, ListPrivateBusinessK1sRequest{
		TaxYear: payload.TaxYear,
		AssetID: payload.AssetID,
	})
	if err != nil {
		return zero, err
	}
	for _, other := range existingForAssetYear {
		if other.Payload.ID != id {
			return zero, &privateBusinessK1PointerError{
				pointer: "/payload/taxYear",
				err: errAlreadyExists(fmt.Sprintf(
					"active private business k1 %q already exists for asset %q and tax year %d",
					other.Payload.ID,
					payload.AssetID,
					payload.TaxYear,
				)),
			}
		}
	}

	if err := resolveOtherAssetDocumentRefs(tx, origDocRefIDs); err != nil {
		return zero, err
	}

	if isNoOp {
		return curEnv, nil
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[PrivateBusinessK1]{
		SchemaVersion: PrivateBusinessK1SchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       payload,
	}
	currentBytes, payloadRaw, err := encodePrivateBusinessK1CurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  privateBusinessK1CurrentCollection,
		RevisionCollection: privateBusinessK1RevisionCollection,
		EntityParts:        []string{id},
		CurrentValue:       currentBytes,
		SchemaVersion:      PrivateBusinessK1SchemaVersion,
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

// SavePrivateBusinessK1 creates or replaces a PrivateBusinessK1 in one atomic
// transaction over v1/privatebusinessk1 and append-only v1/privatebusinessk1rev
// using C0 WriteDual.
//
// Validation (exact-cent Form 1065 Item L / Form 7203 rollforward identity,
// entity-form rules, IRC §1(h)(11) dividend bounds, IRC §1367(a)(2) S-corp
// basis floor, and offline secret screening) runs before opening a write
// transaction. Inside the transaction, SavePrivateBusinessK1 verifies that
// payload.assetId resolves to an active OtherAsset with Kind ==
// OtherAssetPrivateBusiness, enforces at most one active K-1 per (assetId,
// taxYear) (returning ErrAlreadyExists at /payload/taxYear on a second distinct
// id), and verifies that every ID in documentRefIds resolves to an active
// DocumentRef.
//
// Omit ExpectedRevision to create (returning ErrAlreadyExists for active or
// archived IDs); supply the observed C0 revision to replace (supporting
// estimated -> final -> amended updates while preserving full C0 revision
// history, returning ErrRevisionConflict on mismatch, or returning the current
// envelope unchanged on a guarded idempotent no-op).
func (h *Household) SavePrivateBusinessK1(ctx context.Context, req SavePrivateBusinessK1Request) (VersionedEnvelope[PrivateBusinessK1], error) {
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[PrivateBusinessK1]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[PrivateBusinessK1], error) {
		return savePrivateBusinessK1Tx(tx, time.Now().UTC(), req)
	})
}

// GetPrivateBusinessK1 returns the current active VersionedEnvelope for req.ID,
// or ErrNotFound when the key is missing or archived.
func (h *Household) GetPrivateBusinessK1(ctx context.Context, req GetPrivateBusinessK1Request) (VersionedEnvelope[PrivateBusinessK1], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[PrivateBusinessK1]{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[PrivateBusinessK1], error) {
		_, env, err := readActivePrivateBusinessK1(tx, req.ID)
		return env, err
	})
}

// ListPrivateBusinessK1s returns active PrivateBusinessK1 envelopes sorted
// ascending by (taxYear, assetId, id), optionally filtered conjunctively by
// TaxYear and/or AssetID, hiding tombstoned records. Returns an empty non-nil
// slice on zero matches.
func (h *Household) ListPrivateBusinessK1s(ctx context.Context, req ListPrivateBusinessK1sRequest) ([]VersionedEnvelope[PrivateBusinessK1], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[PrivateBusinessK1], error) {
		return listActivePrivateBusinessK1sTx(tx, req)
	})
}

func archivePrivateBusinessK1Tx(tx household.Writer, now time.Time, req ArchivePrivateBusinessK1Request) (VersionedEnvelope[PrivateBusinessK1], error) {
	var zero VersionedEnvelope[PrivateBusinessK1]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActivePrivateBusinessK1(tx, req.ID)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("private business k1 %q is at revision %s", req.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  privateBusinessK1CurrentCollection,
		RevisionCollection: privateBusinessK1RevisionCollection,
		EntityParts:        []string{req.ID},
		SchemaVersion:      PrivateBusinessK1SchemaVersion,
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
	return VersionedEnvelope[PrivateBusinessK1]{
		SchemaVersion: PrivateBusinessK1SchemaVersion,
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

// ArchivePrivateBusinessK1 tombstones an active PrivateBusinessK1 at its
// observed revision in one atomic transaction using C0 TombstoneDual, removing
// it from active reads and listings while preserving immutable revision history
// and reserving its ID.
func (h *Household) ArchivePrivateBusinessK1(ctx context.Context, req ArchivePrivateBusinessK1Request) (VersionedEnvelope[PrivateBusinessK1], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[PrivateBusinessK1]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[PrivateBusinessK1], error) {
		return archivePrivateBusinessK1Tx(tx, time.Now().UTC(), req)
	})
}
