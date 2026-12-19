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

// resolveActiveAssetRefTarget checks whether ref points to an active household
// target inside tx. Native targets (account, property, grant, entity) and C2
// documents (doc) must exist and be active. Household-declared external refs
// (policy, other) are preserved verbatim without dereferencing URIs.
func resolveActiveAssetRefTarget(tx household.Reader, ref AssetRef) (bool, string, error) {
	kind, rawID, err := ref.Split()
	if err != nil {
		return false, err.Error(), nil
	}
	switch kind {
	case AssetRefAccount:
		acct, err := readInvestmentAccount(tx, rawID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return false, fmt.Sprintf("native investment account %q does not exist", rawID), nil
			}
			return false, "", err
		}
		if acct.Account.Archived {
			return false, fmt.Sprintf("native investment account %q is archived", rawID), nil
		}
		return true, "", nil
	case AssetRefProperty:
		prop, err := readRealEstateProperty(tx, rawID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return false, fmt.Sprintf("native real estate property %q does not exist", rawID), nil
			}
			return false, "", err
		}
		if prop.Property.Archived {
			return false, fmt.Sprintf("native real estate property %q is archived", rawID), nil
		}
		return true, "", nil
	case AssetRefGrant:
		grant, err := readEquityGrant(tx, rawID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return false, fmt.Sprintf("native equity grant %q does not exist", rawID), nil
			}
			return false, "", err
		}
		if grant.Grant.Archived {
			return false, fmt.Sprintf("native equity grant %q is archived", rawID), nil
		}
		return true, "", nil
	case AssetRefEntity:
		if _, _, err := readActiveHouseholdEntity(tx, rawID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return false, fmt.Sprintf("household entity %q does not exist or is archived", rawID), nil
			}
			return false, "", err
		}
		return true, "", nil
	case AssetRefDoc:
		if _, _, err := readActiveDocumentRef(tx, rawID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return false, fmt.Sprintf("document ref %q does not exist or is archived", rawID), nil
			}
			return false, "", err
		}
		return true, "", nil
	case AssetRefPolicy, AssetRefOther:
		return true, "", nil
	default:
		return false, fmt.Sprintf("unsupported asset reference kind %q", kind), nil
	}
}

// resolveNewLinkedRefs validates every link in origRefs that was not already
// present in existingRefs against active native/doc targets inside tx while
// preserving C1 declared policy/other refs and retaining existing historical
// links to records archived after creation.
func resolveNewLinkedRefs(tx household.Reader, origRefs, existingRefs []AssetRef, selfRef AssetRef) error {
	var existing map[AssetRef]struct{}
	if len(existingRefs) > 0 {
		existing = make(map[AssetRef]struct{}, len(existingRefs))
		for _, ref := range existingRefs {
			existing[ref] = struct{}{}
		}
	}
	for i, ref := range origRefs {
		if selfRef != "" && ref == selfRef {
			return contractjson.At("payload", contractjson.At("linkedRefs", contractjson.At(strconv.Itoa(i), fmt.Errorf("document %q cannot link to itself", selfRef))))
		}
		if _, kept := existing[ref]; kept {
			continue
		}
		ok, reason, err := resolveActiveAssetRefTarget(tx, ref)
		if err != nil {
			return err
		}
		if !ok {
			return contractjson.At("payload", contractjson.At("linkedRefs", contractjson.At(strconv.Itoa(i), errors.New(reason))))
		}
	}
	return nil
}

func cloneNormalizedAdvisorContact(contact AdvisorContact) AdvisorContact {
	out := contact
	if len(contact.LinkedRefs) == 0 {
		out.LinkedRefs = []AssetRef{}
	} else {
		out.LinkedRefs = slices.Clone(contact.LinkedRefs)
		SortAssetRefs(out.LinkedRefs)
	}
	return out
}

func advisorContactsEqual(a, b AdvisorContact) bool {
	return a.ID == b.ID &&
		a.Role == b.Role &&
		a.Name == b.Name &&
		a.Firm == b.Firm &&
		a.Email == b.Email &&
		a.Phone == b.Phone &&
		a.Notes == b.Notes &&
		slices.Equal(a.LinkedRefs, b.LinkedRefs)
}

func readActiveAdvisorContact(tx household.Reader, id string) (int64, VersionedEnvelope[AdvisorContact], error) {
	raw, err := tx.Get(storage.K(advisorContactCollection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, VersionedEnvelope[AdvisorContact]{}, errNotFound(fmt.Sprintf("advisor contact %q not found", id))
		}
		return 0, VersionedEnvelope[AdvisorContact]{}, err
	}
	rev, env, err := decodeDocumentStoredEnvelope[AdvisorContact](raw)
	if err != nil {
		return 0, VersionedEnvelope[AdvisorContact]{}, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, VersionedEnvelope[AdvisorContact]{}, errNotFound(fmt.Sprintf("advisor contact %q not found", id))
	}
	if env.Payload.ID != id {
		return 0, VersionedEnvelope[AdvisorContact]{}, fmt.Errorf("stored advisor contact payload id %q does not match key %q", env.Payload.ID, id)
	}
	env.Payload = cloneNormalizedAdvisorContact(env.Payload)
	return rev, env, nil
}

func listActiveAdvisorContactsTx(tx household.Reader, filter ListAdvisorContactsRequest) ([]VersionedEnvelope[AdvisorContact], error) {
	rows, err := storage.Scan(tx, advisorContactCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[AdvisorContact], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeDocumentStoredEnvelope[AdvisorContact](row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored advisor contact payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		env.Payload = cloneNormalizedAdvisorContact(env.Payload)
		if filter.Role != "" && env.Payload.Role != filter.Role {
			continue
		}
		if filter.LinkedRef != "" && !slices.Contains(env.Payload.LinkedRefs, filter.LinkedRef) {
			continue
		}
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[AdvisorContact]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func saveAdvisorContactTx(tx household.Writer, now time.Time, req SaveAdvisorContactRequest) (VersionedEnvelope[AdvisorContact], error) {
	var zero VersionedEnvelope[AdvisorContact]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	origLinkedRefs := slices.Clone(req.Payload.LinkedRefs)
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	payload := cloneNormalizedAdvisorContact(canonReq.Payload)

	id := payload.ID
	var nextRev int64
	var existingLinks []AssetRef
	curRev, curEnv, err := readActiveAdvisorContact(tx, id)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision == "" {
			return zero, errAlreadyExists(fmt.Sprintf("advisor contact %q already exists", id))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("advisor contact %q is at revision %s", id, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		if advisorContactsEqual(payload, curEnv.Payload) &&
			canonReq.EffectiveAt == curEnv.EffectiveAt &&
			canonReq.ActorEntityID == curEnv.ActorEntityID &&
			canonReq.SourceDocID == curEnv.SourceDocID &&
			canonReq.ProposalID == curEnv.ProposalID {
			return curEnv, nil
		}
		existingLinks = curEnv.Payload.LinkedRefs
	case errors.Is(err, ErrNotFound):
		latestRev, histErr := storage.LatestRevision(tx, advisorContactRevisionCollection, []string{id})
		if histErr != nil {
			return zero, histErr
		}
		if canonReq.ExpectedRevision == "" {
			if latestRev > 0 {
				return zero, errAlreadyExists(fmt.Sprintf("advisor contact %q is archived and its ID remains reserved", id))
			}
			nextRev = 1
		} else {
			return zero, errNotFound(fmt.Sprintf("advisor contact %q not found", id))
		}
	default:
		return zero, err
	}

	if err := resolveNewLinkedRefs(tx, origLinkedRefs, existingLinks, ""); err != nil {
		return zero, err
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[AdvisorContact]{
		SchemaVersion: documentSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       payload,
	}
	currentBytes, payloadRaw, err := encodeDocumentCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  advisorContactCurrentCollection,
		RevisionCollection: advisorContactRevisionCollection,
		EntityParts:        []string{id},
		CurrentValue:       currentBytes,
		SchemaVersion:      documentSchemaVersion,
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

// SaveAdvisorContact creates or replaces an AdvisorContact in one transaction
// over v1/advisorcontact and append-only v1/advisorcontactrev using C0
// WriteDual. Omit ExpectedRevision to create (returning ErrAlreadyExists for
// active or archived IDs); supply the current C0 revision to replace
// (returning ErrRevisionConflict on mismatch with zero revisions appended, or
// returning the current envelope unchanged on a guarded no-op). New links are
// resolved against active native targets and active DocumentRefs inside the
// write transaction while preserving declared policy/other refs and existing
// historical links to archived records.
func (h *Household) SaveAdvisorContact(ctx context.Context, req SaveAdvisorContactRequest) (VersionedEnvelope[AdvisorContact], error) {
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[AdvisorContact]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[AdvisorContact], error) {
		return saveAdvisorContactTx(tx, time.Now().UTC(), req)
	})
}

// GetAdvisorContact returns the current active VersionedEnvelope for req.ID,
// or ErrNotFound when the key is missing or archived.
func (h *Household) GetAdvisorContact(ctx context.Context, req GetAdvisorContactRequest) (VersionedEnvelope[AdvisorContact], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[AdvisorContact]{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[AdvisorContact], error) {
		_, env, err := readActiveAdvisorContact(tx, req.ID)
		return env, err
	})
}

// ListAdvisorContacts returns active AdvisorContact envelopes ordered by
// ascending ID, filtered conjunctively (exact AND matching) by optional Role
// and optional canonical C1 AssetRef LinkedRef, hiding tombstoned records.
// Returns an empty non-nil slice on zero matches.
func (h *Household) ListAdvisorContacts(ctx context.Context, req ListAdvisorContactsRequest) ([]VersionedEnvelope[AdvisorContact], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[AdvisorContact], error) {
		return listActiveAdvisorContactsTx(tx, req)
	})
}

func archiveAdvisorContactTx(tx household.Writer, now time.Time, req ArchiveAdvisorContactRequest) (VersionedEnvelope[AdvisorContact], error) {
	var zero VersionedEnvelope[AdvisorContact]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveAdvisorContact(tx, req.ID)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("advisor contact %q is at revision %s", req.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  advisorContactCurrentCollection,
		RevisionCollection: advisorContactRevisionCollection,
		EntityParts:        []string{req.ID},
		SchemaVersion:      documentSchemaVersion,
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
	return VersionedEnvelope[AdvisorContact]{
		SchemaVersion: documentSchemaVersion,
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

// ArchiveAdvisorContact tombstones an active AdvisorContact at its observed
// revision in one transaction using C0 TombstoneDual, removing it from active
// reads and listings while preserving immutable revision history and reserving
// its ID.
func (h *Household) ArchiveAdvisorContact(ctx context.Context, req ArchiveAdvisorContactRequest) (VersionedEnvelope[AdvisorContact], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[AdvisorContact]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[AdvisorContact], error) {
		return archiveAdvisorContactTx(tx, time.Now().UTC(), req)
	})
}
