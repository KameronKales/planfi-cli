package planning

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

func decodeBaselinePlanStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[BaselineFinancialPlan], error) {
	var zero VersionedEnvelope[BaselineFinancialPlan]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored baseline plan record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored baseline plan record revision")
	}
	env, err := DecodeVersioned[BaselineFinancialPlan]([]byte(stored.Envelope), BaselinePlanSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored baseline plan revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeBaselinePlanCurrentRecord(env VersionedEnvelope[BaselineFinancialPlan], rev int64) ([]byte, json.RawMessage, error) {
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

func readActiveBaselinePlan(tx household.Reader, id string) (int64, VersionedEnvelope[BaselineFinancialPlan], error) {
	var zero VersionedEnvelope[BaselineFinancialPlan]
	raw, err := tx.Get(storage.K(baselinePlanCollection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, errNotFound(fmt.Sprintf("baseline financial plan %q not found", id))
		}
		return 0, zero, err
	}
	rev, env, err := decodeBaselinePlanStoredEnvelope(raw)
	if err != nil {
		return 0, zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, errNotFound(fmt.Sprintf("baseline financial plan %q not found", id))
	}
	if env.Payload.ID != id {
		return 0, zero, fmt.Errorf("stored baseline plan payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, fmt.Errorf("invalid stored baseline plan payload: %w", err)
	}
	env.Payload = canon
	return rev, env, nil
}

func readActiveBaselinePlansTx(tx household.Reader) ([]VersionedEnvelope[BaselineFinancialPlan], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	rows, err := storage.Scan(tx, baselinePlanCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[BaselineFinancialPlan], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeBaselinePlanStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored baseline plan payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored baseline plan payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[BaselineFinancialPlan]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func readBaselinePlanAsOfTx(tx household.Reader, id, asOf string) (*VersionedEnvelope[BaselineFinancialPlan], bool, error) {
	if tx == nil {
		return nil, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateBaselinePlanID(id); err != nil {
		return nil, false, contractjson.At("planId", err)
	}
	if err := validateOtherAssetEffectiveAt(asOf); err != nil {
		return nil, false, contractjson.At("asOf", err)
	}
	storedEnv, err := storage.ReadAsOf[BaselineFinancialPlan](
		tx,
		baselinePlanRevisionCollection,
		[]string{id},
		storage.AsOfQuery{EffectiveDate: asOf},
		BaselinePlanSchemaVersion,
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
		return nil, false, fmt.Errorf("stored baseline plan payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return nil, false, fmt.Errorf("invalid stored baseline plan payload: %w", err)
	}
	env.Payload = canon
	return &env, true, nil
}

func listBaselinePlansAsOfTx(tx household.Reader, asOf string) ([]VersionedEnvelope[BaselineFinancialPlan], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := validateOtherAssetEffectiveAt(asOf); err != nil {
		return nil, contractjson.At("asOf", err)
	}
	records, err := storage.ScanAsOf[BaselineFinancialPlan](
		tx,
		baselinePlanRevisionCollection,
		nil,
		storage.AsOfQuery{EffectiveDate: asOf},
		BaselinePlanSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[BaselineFinancialPlan], 0, len(records))
	for _, rec := range records {
		env := fromStorageEnvelope(rec.Envelope)
		if len(rec.EntityParts) != 1 || env.Payload.ID != rec.EntityParts[0] {
			return nil, fmt.Errorf("stored baseline plan payload id %q does not match key %v", env.Payload.ID, rec.EntityParts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored baseline plan payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[BaselineFinancialPlan]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func selectDefaultOrSoleBaselinePlan(candidates []VersionedEnvelope[BaselineFinancialPlan], asOf string) (VersionedEnvelope[BaselineFinancialPlan], error) {
	var zero VersionedEnvelope[BaselineFinancialPlan]
	active := make([]VersionedEnvelope[BaselineFinancialPlan], 0, len(candidates))
	for _, env := range candidates {
		if env.Status == EnvelopeStatusActive && env.Payload.Status == BaselinePlanStatusActive {
			active = append(active, env)
		}
	}
	for _, env := range active {
		if env.Payload.ID == BaselinePlanDefaultID {
			return env, nil
		}
	}
	if len(active) == 1 {
		return active[0], nil
	}
	if len(active) == 0 {
		if asOf != "" {
			return zero, errNotFound(fmt.Sprintf("no active baseline financial plan found as of %s", asOf))
		}
		return zero, errNotFound("no active baseline financial plan found")
	}
	ids := make([]string, len(active))
	for i, env := range active {
		ids[i] = env.Payload.ID
	}
	slices.Sort(ids)
	return zero, contractjson.At("planId", fmt.Errorf("multiple active baseline financial plans exist (%s); specify planId", baselinePlanTrimmedStringsJoined(ids)))
}

func resolveBaselinePlanTx(tx household.Reader, planID, asOf string) (VersionedEnvelope[BaselineFinancialPlan], error) {
	var zero VersionedEnvelope[BaselineFinancialPlan]
	if planID != "" {
		if asOf == "" {
			_, env, err := readActiveBaselinePlan(tx, planID)
			return env, err
		}
		env, ok, err := readBaselinePlanAsOfTx(tx, planID, asOf)
		if err != nil {
			return zero, err
		}
		if !ok {
			return zero, errNotFound(fmt.Sprintf("baseline financial plan %q not found as of %s", planID, asOf))
		}
		return *env, nil
	}
	if asOf == "" {
		active, err := readActiveBaselinePlansTx(tx)
		if err != nil {
			return zero, err
		}
		return selectDefaultOrSoleBaselinePlan(active, "")
	}
	activeAsOf, err := listBaselinePlansAsOfTx(tx, asOf)
	if err != nil {
		return zero, err
	}
	return selectDefaultOrSoleBaselinePlan(activeAsOf, asOf)
}

func getBaselinePlanTx(tx household.Reader, req GetBaselinePlanRequest) (VersionedEnvelope[BaselineFinancialPlan], error) {
	if tx == nil {
		return VersionedEnvelope[BaselineFinancialPlan]{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[BaselineFinancialPlan]{}, err
	}
	return resolveBaselinePlanTx(tx, req.PlanID, req.AsOf)
}

func listBaselinePlanRevisionsTx(tx household.Reader, req ListBaselinePlanRevisionsRequest) ([]VersionedEnvelope[BaselineFinancialPlan], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}

	planID := req.PlanID
	if planID == "" {
		env, err := resolveBaselinePlanTx(tx, "", "")
		switch {
		case err == nil:
			planID = env.Payload.ID
		case errors.Is(err, ErrNotFound):
			allRows, scanErr := tx.Scan(baselinePlanRevisionCollection, household.ScanOptions{})
			if scanErr != nil {
				return nil, scanErr
			}
			idSet := map[string]struct{}{}
			for _, row := range allRows {
				if len(row.Parts) == 2 {
					idSet[row.Parts[0]] = struct{}{}
				}
			}
			if _, hasDefault := idSet[BaselinePlanDefaultID]; hasDefault {
				planID = BaselinePlanDefaultID
			} else if len(idSet) == 1 {
				for id := range idSet {
					planID = id
				}
			} else if len(idSet) == 0 {
				return nil, errNotFound("no baseline financial plan revisions found")
			} else {
				ids := make([]string, 0, len(idSet))
				for id := range idSet {
					ids = append(ids, id)
				}
				slices.Sort(ids)
				return nil, contractjson.At("planId", fmt.Errorf("multiple baseline financial plans exist in history (%s); specify planId", baselinePlanTrimmedStringsJoined(ids)))
			}
		default:
			return nil, err
		}
	}

	rows, err := tx.Scan(baselinePlanRevisionCollection, household.ScanOptions{Prefix: []string{planID}})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errNotFound(fmt.Sprintf("baseline financial plan %q not found", planID))
	}

	type revItem struct {
		rev int64
		env VersionedEnvelope[BaselineFinancialPlan]
	}
	items := make([]revItem, 0, len(rows))
	for _, row := range rows {
		if len(row.Parts) != 2 || row.Parts[0] != planID {
			return nil, fmt.Errorf("invalid stored baseline plan revision key %v", row.Parts)
		}
		keyRev, err := storage.ParseRevisionKey(row.Parts[1])
		if err != nil {
			return nil, fmt.Errorf("invalid stored baseline plan revision key %v: %w", row.Parts, err)
		}
		rev, env, err := decodeBaselinePlanStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if rev != keyRev {
			return nil, fmt.Errorf("stored baseline plan revision %d does not match key revision %d", rev, keyRev)
		}
		if env.Payload.ID != planID {
			return nil, fmt.Errorf("stored baseline plan revision payload id %q does not match key %q", env.Payload.ID, planID)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored baseline plan revision payload: %w", err)
		}
		env.Payload = canon
		items = append(items, revItem{rev: rev, env: env})
	}
	slices.SortFunc(items, func(a, b revItem) int {
		return cmp.Compare(a.rev, b.rev)
	})
	out := make([]VersionedEnvelope[BaselineFinancialPlan], len(items))
	for i, item := range items {
		out[i] = item.env
	}
	return out, nil
}

// saveBaselinePlanTx creates, replaces, or monotonically re-adopts a
// BaselineFinancialPlan inside an existing write transaction using C0
// WriteDual on v1/baselineplan and v1/baselineplanrev.
func saveBaselinePlanTx(tx household.Writer, now time.Time, req SaveBaselinePlanRequest) (VersionedEnvelope[BaselineFinancialPlan], error) {
	var zero VersionedEnvelope[BaselineFinancialPlan]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	newPayloadRaw, err := json.Marshal(canonReq.Payload)
	if err != nil {
		return zero, err
	}

	id := canonReq.Payload.ID
	var (
		nextRev int64
		curEnv  VersionedEnvelope[BaselineFinancialPlan]
		isNoOp  bool
	)
	curRev, activeEnv, err := readActiveBaselinePlan(tx, id)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision.IsEmpty() {
			return zero, errAlreadyExists(fmt.Sprintf("baseline financial plan %q already exists", id))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("baseline financial plan %q is at revision %s", id, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		curPayloadRaw, marshalErr := json.Marshal(activeEnv.Payload)
		if marshalErr != nil {
			return zero, marshalErr
		}
		if bytes.Equal(newPayloadRaw, curPayloadRaw) &&
			canonReq.EffectiveAt == activeEnv.EffectiveAt &&
			canonReq.ActorEntityID == activeEnv.ActorEntityID &&
			canonReq.SourceDocID == activeEnv.SourceDocID &&
			canonReq.ProposalID == activeEnv.ProposalID {
			curEnv = activeEnv
			isNoOp = true
		}
	case errors.Is(err, ErrNotFound):
		latestRev, histErr := storage.LatestRevision(tx, baselinePlanRevisionCollection, []string{id})
		if histErr != nil {
			return zero, histErr
		}
		if latestRev == 0 {
			if !canonReq.ExpectedRevision.IsEmpty() {
				return zero, errNotFound(fmt.Sprintf("baseline financial plan %q not found", id))
			}
			nextRev = 1
		} else {
			latestKey := household.Key{
				Collection: baselinePlanRevisionCollection,
				Parts:      []string{id, storage.FormatRevisionKey(latestRev)},
			}
			rawLatest, getErr := tx.Get(latestKey)
			if getErr != nil {
				return zero, getErr
			}
			_, latestEnv, decErr := decodeBaselinePlanStoredEnvelope(rawLatest)
			if decErr != nil {
				return zero, decErr
			}
			if latestEnv.Status != EnvelopeStatusTombstoned {
				return zero, fmt.Errorf("stored baseline plan %q latest revision %d has status %q without active current row", id, latestRev, latestEnv.Status)
			}
			if canonReq.ExpectedRevision.IsEmpty() {
				if latestRev == math.MaxInt64 {
					return zero, contractjson.At("expectedRevision", errors.New("revision exceeds maximum counter value"))
				}
				nextRev = latestRev + 1
			} else {
				nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, latestRev)
				if err != nil {
					if errors.Is(err, ErrRevisionConflict) {
						return zero, errRevisionConflict(fmt.Sprintf("archived baseline financial plan %q is at revision %s", id, RevisionFromInt64(latestRev)))
					}
					return zero, err
				}
			}
		}
	default:
		return zero, err
	}

	if isNoOp {
		return curEnv, nil
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[BaselineFinancialPlan]{
		SchemaVersion: BaselinePlanSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       canonReq.Payload,
	}
	currentBytes, payloadRaw, err := encodeBaselinePlanCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  baselinePlanCurrentCollection,
		RevisionCollection: baselinePlanRevisionCollection,
		EntityParts:        []string{id},
		CurrentValue:       currentBytes,
		SchemaVersion:      BaselinePlanSchemaVersion,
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

// archiveBaselinePlanTx tombstones an active BaselineFinancialPlan inside an
// existing write transaction at req.ExpectedRevision == N using C0
// TombstoneDual on v1/baselineplan and v1/baselineplanrev.
func archiveBaselinePlanTx(tx household.Writer, now time.Time, req ArchiveBaselinePlanRequest) (VersionedEnvelope[BaselineFinancialPlan], error) {
	var zero VersionedEnvelope[BaselineFinancialPlan]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveBaselinePlan(tx, req.ID)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("baseline financial plan %q is at revision %s", req.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  baselinePlanCurrentCollection,
		RevisionCollection: baselinePlanRevisionCollection,
		EntityParts:        []string{req.ID},
		SchemaVersion:      BaselinePlanSchemaVersion,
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
	return VersionedEnvelope[BaselineFinancialPlan]{
		SchemaVersion: BaselinePlanSchemaVersion,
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

// SaveBaselinePlan creates, replaces, or monotonically re-adopts a maintained
// BaselineFinancialPlan in one atomic transaction over v1/baselineplan and
// append-only v1/baselineplanrev using C0 WriteDual.
func (h *Household) SaveBaselinePlan(ctx context.Context, req SaveBaselinePlanRequest) (VersionedEnvelope[BaselineFinancialPlan], error) {
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[BaselineFinancialPlan]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[BaselineFinancialPlan], error) {
		return saveBaselinePlanTx(tx, time.Now().UTC(), req)
	})
}

// GetBaselinePlan returns the BaselineFinancialPlan resolved by req.PlanID
// (defaulting to active "default" or the sole active plan when omitted). When
// req.AsOf is supplied (YYYY-MM-DD), resolves bi-temporally from
// v1/baselineplanrev via storage.ReadAsOf / storage.ScanAsOf.
func (h *Household) GetBaselinePlan(ctx context.Context, req GetBaselinePlanRequest) (VersionedEnvelope[BaselineFinancialPlan], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[BaselineFinancialPlan]{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[BaselineFinancialPlan], error) {
		return getBaselinePlanTx(tx, req)
	})
}

// ListBaselinePlanRevisions returns the full append-only revision history for
// one BaselineFinancialPlan in ascending revision order.
func (h *Household) ListBaselinePlanRevisions(ctx context.Context, req ListBaselinePlanRevisionsRequest) ([]VersionedEnvelope[BaselineFinancialPlan], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[BaselineFinancialPlan], error) {
		return listBaselinePlanRevisionsTx(tx, req)
	})
}

// ArchiveBaselinePlan tombstones the active BaselineFinancialPlan identified by
// req.ID at req.ExpectedRevision == N in one atomic transaction via
// storage.TombstoneDual, preserving immutable revision history.
func (h *Household) ArchiveBaselinePlan(ctx context.Context, req ArchiveBaselinePlanRequest) (VersionedEnvelope[BaselineFinancialPlan], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[BaselineFinancialPlan]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[BaselineFinancialPlan], error) {
		return archiveBaselinePlanTx(tx, time.Now().UTC(), req)
	})
}

// EvaluateBaselinePlan materializes a maintained BaselineFinancialPlan against
// authoritative household observations as of req.AsOf inside ONE read-only
// snapshot transaction. It never writes to baseline_plan or mutates
// user-selected forward assumptions, surfaces exact staleness and missing-input
// diagnostics without fabricating values, and emits a reproducible
// revision-linked BaselinePlanReceipt.
func (h *Household) EvaluateBaselinePlan(ctx context.Context, req EvaluateBaselinePlanRequest) (BaselinePlanEvaluationResult, error) {
	if err := ctx.Err(); err != nil {
		return BaselinePlanEvaluationResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (BaselinePlanEvaluationResult, error) {
		return evaluateBaselinePlanTx(ctx, tx, h.path, canon)
	})
}

type baselineDiagCollector struct {
	diags        []BaselineDiagnostic
	seenDiag     map[string]struct{}
	missing      []string
	seenMissing  map[string]struct{}
	boundRevList []BaselineBoundRevision
	seenBoundRev map[string]struct{}
}

func newBaselineDiagCollector() *baselineDiagCollector {
	return &baselineDiagCollector{
		diags:        []BaselineDiagnostic{},
		seenDiag:     map[string]struct{}{},
		missing:      []string{},
		seenMissing:  map[string]struct{}{},
		boundRevList: []BaselineBoundRevision{},
		seenBoundRev: map[string]struct{}{},
	}
}

func (c *baselineDiagCollector) addDiag(code BaselineDiagnosticCode, severity BaselineDiagnosticSeverity, subjectRef, msg string) {
	key := string(code) + "|" + subjectRef
	if _, exists := c.seenDiag[key]; exists {
		return
	}
	c.seenDiag[key] = struct{}{}
	c.diags = append(c.diags, BaselineDiagnostic{
		Code:       code,
		Severity:   severity,
		SubjectRef: subjectRef,
		Message:    msg,
	})
}

func (c *baselineDiagCollector) addMissing(token string) {
	if _, exists := c.seenMissing[token]; exists {
		return
	}
	c.seenMissing[token] = struct{}{}
	c.missing = append(c.missing, token)
}

func (c *baselineDiagCollector) addBoundRevision(rev BaselineBoundRevision) {
	key := rev.Domain + "|" + rev.ID + "|" + rev.Revision.String() + "|" + rev.AsOf
	if _, exists := c.seenBoundRev[key]; exists {
		return
	}
	c.seenBoundRev[key] = struct{}{}
	c.boundRevList = append(c.boundRevList, rev)
}

func evaluateBaselinePlanTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	req EvaluateBaselinePlanRequest,
) (BaselinePlanEvaluationResult, error) {
	if err := ctx.Err(); err != nil {
		return BaselinePlanEvaluationResult{}, err
	}
	if tx == nil {
		return BaselinePlanEvaluationResult{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}

	planEnv, err := resolveBaselinePlanTx(tx, canon.PlanID, canon.AsOf)
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}
	plan := planEnv.Payload

	state, err := stateSummaryTx(tx)
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}

	fullBS, err := householdBalanceSheetAsOfTx(ctx, tx, canon.AsOf, canon.RealEstateMarketValues)
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}

	budgetPlan, err := budget.Records(ctx, tx)
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}

	col := newBaselineDiagCollector()
	col.addBoundRevision(BaselineBoundRevision{
		Domain:   "baseline-plan",
		ID:       plan.ID,
		Revision: planEnv.Revision,
		AsOf:     planEnv.EffectiveAt,
	})

	// 1. Assumption staleness boundary: strictly > maxAssumptionAgeDays.
	assumptionAgeDays, err := civilDaysBetween(plan.Assumptions.AssumptionsReviewedAt, canon.AsOf)
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}
	maxAssumpAge := plan.Assumptions.EffectiveMaxAssumptionAgeDays()
	maxObsAge := plan.Assumptions.EffectiveMaxObservationAgeDays()
	assumptionsStale := assumptionAgeDays > maxAssumpAge
	if assumptionsStale {
		col.addDiag(
			BaselineDiagnosticStaleAssumptions,
			BaselineDiagnosticSeverityWarning,
			"baseline-plan:"+plan.ID,
			fmt.Sprintf("assumptions reviewed on %s are %d days old as of %s (exceeds maxAssumptionAgeDays %d)", plan.Assumptions.AssumptionsReviewedAt, assumptionAgeDays, canon.AsOf, maxAssumpAge),
		)
	}

	// Build scoped observed balance sheet from canonical fullBS without mutating assumptions.
	bsBuilder := &balanceSheetBuilder{
		asOf:        canon.AsOf,
		accounts:    []MonthlyCloseBalanceSheetAccount{},
		missingRefs: []string{},
	}
	appendBSAccount := func(acct MonthlyCloseBalanceSheetAccount) {
		if _, known := acct.Value.Value(); known {
			v, _ := acct.Value.Value()
			bsBuilder.addKnown(acct.Sleeve, acct.Source, acct.ID, acct.Date, acct.Native, v)
		} else {
			bsBuilder.addMissing(acct.Sleeve, acct.Source, acct.ID, acct.Date, acct.Native, acct.MissingReason, balanceSheetAccountMissingRef(acct))
		}
	}

	// 2. Bind lender loans first so live_budget_cash knows which lender-escrow accounts belong to bound loans.
	activeLoans := make(map[string]budget.LenderLoan, len(budgetPlan.LenderLoans))
	for _, l := range budgetPlan.LenderLoans {
		if l.Archived || l.Date > canon.AsOf {
			continue
		}
		activeLoans[l.ID] = l
	}
	boundLoanIDSet := map[string]struct{}{}
	if plan.Bindings.BindAllActiveLoans {
		for id := range activeLoans {
			boundLoanIDSet[id] = struct{}{}
		}
	}
	for _, id := range plan.Bindings.LenderLoanIDs {
		boundLoanIDSet[id] = struct{}{}
	}
	boundLoanIDs := sortedBaselineStringSet(boundLoanIDSet)
	resolvedLoans := make([]budget.LenderLoan, 0, len(boundLoanIDs))
	budgetBound := len(boundLoanIDs) > 0
	for _, id := range boundLoanIDs {
		loan, ok := activeLoans[id]
		if !ok {
			col.addDiag(
				BaselineDiagnosticMissingObservation,
				BaselineDiagnosticSeverityWarning,
				"lender-loan:"+id,
				fmt.Sprintf("bound lender loan %q is not active as of %s", id, canon.AsOf),
			)
			col.addMissing("missing_observation:lender-loan:" + id)
			continue
		}
		resolvedLoans = append(resolvedLoans, loan)
		for _, acct := range fullBS.Accounts {
			if acct.Sleeve == BalanceSheetSleeveDebt && acct.Source == "lender-loan" && acct.ID == id {
				appendBSAccount(acct)
			}
		}
	}

	// 3. Bind household cash per budgetCashMode.
	budgetCashAsOf := ""
	switch plan.Bindings.BudgetCashMode {
	case BaselineBudgetCashModeLive:
		budgetBound = true
		foundCash := false
		for _, acct := range fullBS.Accounts {
			if acct.Sleeve != BalanceSheetSleeveCash {
				continue
			}
			if acct.Source == "lender-escrow" {
				if _, ok := boundLoanIDSet[acct.ID]; !ok {
					continue
				}
			}
			appendBSAccount(acct)
			if acct.Source == "budget-opening" && acct.Date > budgetCashAsOf {
				budgetCashAsOf = acct.Date
			}
			if _, known := acct.Value.Value(); known {
				if acct.Source != "lender-escrow" {
					foundCash = true
				}
			} else {
				ref := balanceSheetAccountMissingRef(acct)
				col.addDiag(
					BaselineDiagnosticMissingObservation,
					BaselineDiagnosticSeverityWarning,
					ref,
					fmt.Sprintf("bound cash account %q is missing a balance as of %s (%s)", acct.ID, canon.AsOf, acct.MissingReason),
				)
				col.addMissing("missing_observation:" + ref)
			}
		}
		if !foundCash {
			col.addDiag(
				BaselineDiagnosticMissingObservation,
				BaselineDiagnosticSeverityWarning,
				"budget:household-cash",
				fmt.Sprintf("no observed Budget opening cash or cash register balance is available on or before %s", canon.AsOf),
			)
			col.addMissing("missing_observation:budget:household-cash")
		}
	case BaselineBudgetCashModeLatestMonthlyClose:
		closeEnv, closeEnd, foundClose, err := latestMonthlyCloseOnOrBeforeTx(tx, canon.AsOf)
		if err != nil {
			return BaselinePlanEvaluationResult{}, err
		}
		if !foundClose {
			col.addDiag(
				BaselineDiagnosticMissingObservation,
				BaselineDiagnosticSeverityWarning,
				"monthly-close:latest",
				fmt.Sprintf("no persisted MonthlyClose exists on or before %s for budgetCashMode latest_monthly_close", canon.AsOf),
			)
			col.addMissing("missing_observation:monthly-close:latest")
		} else {
			col.addBoundRevision(BaselineBoundRevision{
				Domain:   "monthly-close",
				ID:       closeEnv.Payload.Month,
				Revision: closeEnv.Revision,
				AsOf:     closeEnd,
			})
			closeAge, err := civilDaysBetween(closeEnd, canon.AsOf)
			if err != nil {
				return BaselinePlanEvaluationResult{}, err
			}
			if closeAge > maxObsAge {
				col.addDiag(
					BaselineDiagnosticStaleObservation,
					BaselineDiagnosticSeverityWarning,
					"monthly-close:"+closeEnv.Payload.Month,
					fmt.Sprintf("latest monthly close %s (%s) is %d days old as of %s (exceeds maxObservationAgeDays %d)", closeEnv.Payload.Month, closeEnd, closeAge, canon.AsOf, maxObsAge),
				)
			}
			for _, acct := range closeEnv.Payload.BalanceSheet.Accounts {
				if acct.Sleeve != BalanceSheetSleeveCash {
					continue
				}
				appendBSAccount(acct)
				if _, known := acct.Value.Value(); !known {
					ref := balanceSheetAccountMissingRef(acct)
					col.addDiag(
						BaselineDiagnosticMissingObservation,
						BaselineDiagnosticSeverityWarning,
						ref,
						fmt.Sprintf("monthly close %s cash account %q has missing value (%s)", closeEnv.Payload.Month, acct.ID, acct.MissingReason),
					)
					col.addMissing("missing_observation:" + ref)
				}
			}
		}
	case BaselineBudgetCashModeNone:
		// Intentionally bind no cash accounts.
	}

	// 4. Bind investment accounts & check valuation / quote staleness.
	invAsOfByID := map[string]InvestmentAccountDetail{}
	invCurrentRevByID := map[string]Revision{}
	invNoDateByID := map[string]InvestmentAccountDetail{}
	if err := scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
		invCurrentRevByID[current.Account.ID] = current.Revision
		history, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}
		d, ok := valuationAsOf(history, canon.AsOf)
		if !ok {
			if !current.Account.Archived && current.Account.AsOf == "" {
				invNoDateByID[current.Account.ID] = current
			}
			return nil
		}
		if d.Account.Archived {
			return nil
		}
		invAsOfByID[d.Account.ID] = d
		return nil
	}); err != nil {
		return BaselinePlanEvaluationResult{}, err
	}

	boundInvIDSet := map[string]struct{}{}
	if plan.Bindings.BindAllActiveInvestmentAccounts {
		for id := range invAsOfByID {
			boundInvIDSet[id] = struct{}{}
		}
		for id := range invNoDateByID {
			boundInvIDSet[id] = struct{}{}
		}
	}
	for _, id := range plan.Bindings.InvestmentAccountIDs {
		boundInvIDSet[id] = struct{}{}
	}
	boundInvIDs := sortedBaselineStringSet(boundInvIDSet)

	// Load dated quotes once if any bound investment account has non-cash holdings.
	var quoteBySymbol map[string]QuoteObservation
	needQuotes := false
	for _, id := range boundInvIDs {
		if d, ok := invAsOfByID[id]; ok {
			for _, h := range d.Account.Holdings {
				if h.AssetClass != RebalancingHoldingsAssetClassKindCash && h.Value.Cents() > 0 && strings.TrimSpace(h.Symbol) != "" {
					needQuotes = true
					break
				}
			}
		}
		if needQuotes {
			break
		}
	}
	if needQuotes {
		datedQuotes, err := quotesAsOfTx(tx, storage.AsOfQuery{EffectiveDate: canon.AsOf}, nil, nil)
		if err != nil {
			return BaselinePlanEvaluationResult{}, err
		}
		quoteBySymbol = make(map[string]QuoteObservation, len(datedQuotes))
		for _, q := range datedQuotes {
			quoteBySymbol[q.Symbol] = q
		}
	}

	for _, id := range boundInvIDs {
		if d, ok := invAsOfByID[id]; ok {
			col.addBoundRevision(BaselineBoundRevision{
				Domain:   "investment-account",
				ID:       id,
				Revision: d.Revision,
				AsOf:     d.Account.AsOf,
			})
			matched := false
			for _, acct := range fullBS.Accounts {
				if acct.Sleeve == BalanceSheetSleeveInvestments && acct.ID == id {
					matched = true
					appendBSAccount(acct)
					if _, known := acct.Value.Value(); !known {
						ref := balanceSheetAccountMissingRef(acct)
						col.addDiag(
							BaselineDiagnosticMissingObservation,
							BaselineDiagnosticSeverityWarning,
							ref,
							fmt.Sprintf("bound investment account %q has missing balance as of %s (%s)", id, canon.AsOf, acct.MissingReason),
						)
						col.addMissing("missing_observation:" + ref)
					}
				}
			}
			if !matched {
				col.addDiag(
					BaselineDiagnosticMissingObservation,
					BaselineDiagnosticSeverityWarning,
					"invest:"+id,
					fmt.Sprintf("bound investment account %q has no balance sheet observation as of %s", id, canon.AsOf),
				)
				col.addMissing("missing_observation:invest:" + id)
			}
			if d.Account.AsOf != "" {
				age, err := civilDaysBetween(d.Account.AsOf, canon.AsOf)
				if err != nil {
					return BaselinePlanEvaluationResult{}, err
				}
				if age > maxObsAge {
					col.addDiag(
						BaselineDiagnosticStaleObservation,
						BaselineDiagnosticSeverityWarning,
						"investment-account:"+id,
						fmt.Sprintf("investment account %q valuation dated %s is %d days old as of %s (exceeds maxObservationAgeDays %d)", id, d.Account.AsOf, age, canon.AsOf, maxObsAge),
					)
				}
			}
			for _, h := range d.Account.Holdings {
				if h.AssetClass == RebalancingHoldingsAssetClassKindCash || h.Value.Cents() <= 0 || strings.TrimSpace(h.Symbol) == "" {
					continue
				}
				sym := strings.ToUpper(strings.TrimSpace(h.Symbol))
				if norm, err := quotes.NormalizeSymbol(h.Symbol); err == nil {
					sym = norm
				}
				if _, overridden := canon.SymbolPrices[sym]; overridden {
					continue
				}
				if q, hasQ := quoteBySymbol[sym]; hasQ {
					qDate := q.AsOf.UTC().Format(time.DateOnly)
					qAge, err := civilDaysBetween(qDate, canon.AsOf)
					if err != nil {
						return BaselinePlanEvaluationResult{}, err
					}
					if qAge > maxObsAge {
						col.addDiag(
							BaselineDiagnosticStaleObservation,
							BaselineDiagnosticSeverityWarning,
							"quote:"+sym,
							fmt.Sprintf("quote for held symbol %s dated %s is %d days old as of %s (exceeds maxObservationAgeDays %d)", sym, qDate, qAge, canon.AsOf, maxObsAge),
						)
					}
				}
			}
			continue
		}
		if d, ok := invNoDateByID[id]; ok {
			col.addBoundRevision(BaselineBoundRevision{
				Domain:   "investment-account",
				ID:       id,
				Revision: d.Revision,
			})
			for _, acct := range fullBS.Accounts {
				if acct.Sleeve == BalanceSheetSleeveInvestments && acct.ID == id {
					appendBSAccount(acct)
				}
			}
			col.addDiag(
				BaselineDiagnosticMissingObservation,
				BaselineDiagnosticSeverityWarning,
				"invest:"+id,
				fmt.Sprintf("bound investment account %q has no statement date on or before %s", id, canon.AsOf),
			)
			col.addMissing("missing_observation:invest:" + id)
			continue
		}
		col.addDiag(
			BaselineDiagnosticMissingObservation,
			BaselineDiagnosticSeverityWarning,
			"investment-account:"+id,
			fmt.Sprintf("bound investment account %q not found or archived as of %s", id, canon.AsOf),
		)
		col.addMissing("missing_observation:investment-account:" + id)
	}

	// 5. Bind real estate properties (strictly without purchase-price substitution).
	propRecords, err := realEstatePropertiesAsOfTx(tx, storage.AsOfQuery{EffectiveDate: canon.AsOf}, nil, RealEstatePropertyFilter{})
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}
	activeProps := make(map[string]RealEstatePropertyRecord, len(propRecords))
	for _, rec := range propRecords {
		if rec.Property.Archived || rec.Property.PurchaseDate > canon.AsOf {
			continue
		}
		activeProps[rec.Property.ID] = rec
	}
	boundPropIDSet := map[string]struct{}{}
	if plan.Bindings.BindAllActiveProperties {
		for id := range activeProps {
			boundPropIDSet[id] = struct{}{}
		}
	}
	for _, id := range plan.Bindings.RealEstatePropertyIDs {
		boundPropIDSet[id] = struct{}{}
	}
	boundPropIDs := sortedBaselineStringSet(boundPropIDSet)
	for _, id := range boundPropIDs {
		rec, ok := activeProps[id]
		if !ok {
			col.addDiag(
				BaselineDiagnosticMissingObservation,
				BaselineDiagnosticSeverityWarning,
				"property:"+id,
				fmt.Sprintf("bound real estate property %q not found or not active as of %s", id, canon.AsOf),
			)
			col.addMissing("missing_observation:property:" + id)
			continue
		}
		col.addBoundRevision(BaselineBoundRevision{
			Domain:   "real-estate-property",
			ID:       id,
			Revision: rec.Revision,
			AsOf:     rec.Property.PurchaseDate,
		})
		for _, acct := range fullBS.Accounts {
			if acct.Sleeve == BalanceSheetSleeveRealEstate && acct.ID == id {
				appendBSAccount(acct)
				if _, known := acct.Value.Value(); !known {
					col.addDiag(
						BaselineDiagnosticMissingObservation,
						BaselineDiagnosticSeverityWarning,
						"property:"+id,
						fmt.Sprintf("bound real estate property %q lacks a supplied market value as of %s; purchase price is not substituted", id, canon.AsOf),
					)
					col.addMissing("missing_observation:property:" + id)
				}
			}
		}
	}

	// 6. Bind C0 OtherAssets.
	otherAssetRecords, err := ScanAsOf[OtherAsset](
		tx,
		otherAssetRevisionCollection,
		nil,
		AsOfQuery{EffectiveDate: canon.AsOf},
		OtherAssetSchemaVersion,
		nil,
	)
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}
	activeOtherByID := make(map[string]VersionedEnvelope[OtherAsset], len(otherAssetRecords))
	for _, rec := range otherAssetRecords {
		activeOtherByID[rec.Envelope.Payload.ID] = rec.Envelope
	}
	boundOtherIDSet := map[string]struct{}{}
	if plan.Bindings.BindAllActiveOtherAssets {
		for id := range activeOtherByID {
			boundOtherIDSet[id] = struct{}{}
		}
	}
	for _, id := range plan.Bindings.OtherAssetIDs {
		boundOtherIDSet[id] = struct{}{}
	}
	boundOtherIDs := sortedBaselineStringSet(boundOtherIDSet)
	for _, id := range boundOtherIDs {
		env, ok := activeOtherByID[id]
		if !ok {
			col.addDiag(
				BaselineDiagnosticMissingObservation,
				BaselineDiagnosticSeverityWarning,
				"other-asset:"+id,
				fmt.Sprintf("bound other asset %q not found as of %s", id, canon.AsOf),
			)
			col.addMissing("missing_observation:other-asset:" + id)
			continue
		}
		col.addBoundRevision(BaselineBoundRevision{
			Domain:   "other-asset",
			ID:       id,
			Revision: env.Revision,
			AsOf:     env.Payload.ValuedAsOf,
		})
		for _, acct := range fullBS.Accounts {
			if acct.Sleeve == BalanceSheetSleeveOtherAssets && acct.ID == id {
				appendBSAccount(acct)
				if _, known := acct.Value.Value(); !known {
					col.addDiag(
						BaselineDiagnosticMissingObservation,
						BaselineDiagnosticSeverityWarning,
						"other:"+id,
						fmt.Sprintf("bound other asset %q lacks a valuation on or before %s", id, canon.AsOf),
					)
					col.addMissing("missing_observation:other:" + id)
				} else if env.Payload.ValuedAsOf != "" {
					age, err := civilDaysBetween(env.Payload.ValuedAsOf, canon.AsOf)
					if err != nil {
						return BaselinePlanEvaluationResult{}, err
					}
					if age > maxObsAge {
						col.addDiag(
							BaselineDiagnosticStaleObservation,
							BaselineDiagnosticSeverityWarning,
							"other-asset:"+id,
							fmt.Sprintf("other asset %q valuation dated %s is %d days old as of %s (exceeds maxObservationAgeDays %d)", id, env.Payload.ValuedAsOf, age, canon.AsOf, maxObsAge),
						)
					}
				}
			}
		}
	}

	// 7. Bind HouseholdGoals and check required assumptions for bound active goals.
	goalsAsOf, err := listHouseholdGoalsTx(tx, ListHouseholdGoalsRequest{AsOf: canon.AsOf})
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}
	goalsByID := make(map[string]VersionedEnvelope[HouseholdGoal], len(goalsAsOf))
	for _, env := range goalsAsOf {
		goalsByID[env.Payload.ID] = env
	}
	boundGoalIDSet := map[string]struct{}{}
	if plan.Bindings.BindAllActiveGoals {
		for _, env := range goalsAsOf {
			if env.Payload.Status == GoalStatusActive {
				boundGoalIDSet[env.Payload.ID] = struct{}{}
			}
		}
	}
	for _, id := range plan.Bindings.GoalIDs {
		boundGoalIDSet[id] = struct{}{}
	}
	boundGoalIDs := sortedBaselineStringSet(boundGoalIDSet)
	resolvedBoundGoalIDs := make([]string, 0, len(boundGoalIDs))
	for _, id := range boundGoalIDs {
		env, ok := goalsByID[id]
		if !ok {
			col.addDiag(
				BaselineDiagnosticMissingObservation,
				BaselineDiagnosticSeverityWarning,
				"household-goal:"+id,
				fmt.Sprintf("bound household goal %q not found as of %s", id, canon.AsOf),
			)
			col.addMissing("missing_observation:household-goal:" + id)
			continue
		}
		resolvedBoundGoalIDs = append(resolvedBoundGoalIDs, id)
		col.addBoundRevision(BaselineBoundRevision{
			Domain:   "household-goal",
			ID:       id,
			Revision: env.Revision,
			AsOf:     env.EffectiveAt,
		})
		checkBaselineGoalAssumptions(env.Payload, plan.Assumptions, canon.AsOf, invAsOfByID, col)
	}

	// 8. Bind HouseholdLifeEvents.
	eventsAsOf, err := listLifeEventsTx(tx, ListLifeEventsRequest{AsOf: canon.AsOf})
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}
	eventsByID := make(map[string]VersionedEnvelope[HouseholdLifeEvent], len(eventsAsOf))
	for _, env := range eventsAsOf {
		eventsByID[env.Payload.ID] = env
	}
	boundEventIDSet := map[string]struct{}{}
	if plan.Bindings.BindAllPlannedLifeEvents {
		for _, env := range eventsAsOf {
			if env.Payload.Status == LifeEventStatusPlanned || env.Payload.Status == LifeEventStatusOccurred {
				boundEventIDSet[env.Payload.ID] = struct{}{}
			}
		}
	}
	for _, id := range plan.Bindings.LifeEventIDs {
		boundEventIDSet[id] = struct{}{}
	}
	boundEventIDs := sortedBaselineStringSet(boundEventIDSet)
	resolvedBoundEventIDs := make([]string, 0, len(boundEventIDs))
	for _, id := range boundEventIDs {
		env, ok := eventsByID[id]
		if !ok {
			col.addDiag(
				BaselineDiagnosticMissingObservation,
				BaselineDiagnosticSeverityWarning,
				"household-life-event:"+id,
				fmt.Sprintf("bound household life event %q not found as of %s", id, canon.AsOf),
			)
			col.addMissing("missing_observation:household-life-event:" + id)
			continue
		}
		resolvedBoundEventIDs = append(resolvedBoundEventIDs, id)
		col.addBoundRevision(BaselineBoundRevision{
			Domain:   "household-life-event",
			ID:       id,
			Revision: env.Revision,
			AsOf:     env.EffectiveAt,
		})
	}

	// 9. Derive monthly cash flows (observed_budget | assumed | unknown).
	cashFlow, err := computeBaselineCashFlow(ctx, canon.AsOf, plan, budgetPlan, resolvedLoans, col)
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}

	if budgetBound ||
		plan.Bindings.IncomeSource == BaselineCashFlowSourceBudgetRecurring ||
		plan.Bindings.ExpenseSource == BaselineCashFlowSourceBudgetRecurring {
		col.addBoundRevision(BaselineBoundRevision{
			Domain:   "budget",
			ID:       "cursor",
			Revision: Revision(strconv.FormatInt(state.BudgetCursor, 10)),
			AsOf:     budgetCashAsOf,
		})
	}

	// 10. Bind optional Invest scenario and emit deterministic ForecastReceipt when requested.
	var forecastReceipt *ForecastReceipt
	boundScenarioID := ""
	if plan.Bindings.ScenarioID != "" {
		asOfTime, err := parseStrictISODate(canon.AsOf)
		if err != nil {
			return BaselinePlanEvaluationResult{}, err
		}
		scen, err := invest.EffectiveScenario(tx, plan.Bindings.ScenarioID, asOfTime)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				col.addDiag(
					BaselineDiagnosticMissingObservation,
					BaselineDiagnosticSeverityWarning,
					"scenario:"+plan.Bindings.ScenarioID,
					fmt.Sprintf("bound scenario %q not found", plan.Bindings.ScenarioID),
				)
				col.addMissing("missing_observation:scenario:" + plan.Bindings.ScenarioID)
			} else {
				return BaselinePlanEvaluationResult{}, err
			}
		} else {
			boundScenarioID = scen.ID
			col.addBoundRevision(BaselineBoundRevision{
				Domain:   "scenario",
				ID:       scen.ID,
				Revision: RevisionFromInt64(scen.Revision),
			})
			if canon.IncludeForecastReceipt {
				// Only pass bound investment accounts whose current stored revision
				// matches the asOf snapshot so historical evaluations never leak
				// valuations recorded after canon.AsOf into applyInventorySelection.
				receiptInvIDs := make([]string, 0, len(boundInvIDs))
				allAtCurrent := true
				for _, id := range boundInvIDs {
					d, ok := invAsOfByID[id]
					if !ok || invCurrentRevByID[id] != d.Revision {
						allAtCurrent = false
						continue
					}
					receiptInvIDs = append(receiptInvIDs, id)
				}
				if !allAtCurrent {
					receiptInvIDs = nil
				}
				fr, err := buildBaselineForecastReceiptTx(ctx, tx, dbPath, scen.ID, receiptInvIDs, plan.Assumptions.HorizonMonths, asOfTime)
				if err != nil {
					return BaselinePlanEvaluationResult{}, err
				}
				forecastReceipt = &fr
			}
		}
	}

	observedBS, err := bsBuilder.finish()
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}

	// Sort diagnostics, missing inputs, and bound revisions deterministically.
	slices.SortFunc(col.diags, func(a, b BaselineDiagnostic) int {
		if c := cmp.Compare(string(a.Code), string(b.Code)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.SubjectRef, b.SubjectRef); c != 0 {
			return c
		}
		return cmp.Compare(a.Message, b.Message)
	})
	missingInputs := nonNilSortedStrings(col.missing)
	slices.SortFunc(col.boundRevList, func(a, b BaselineBoundRevision) int {
		if c := cmp.Compare(a.Domain, b.Domain); c != 0 {
			return c
		}
		if c := cmp.Compare(a.ID, b.ID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Revision.String(), b.Revision.String()); c != 0 {
			return c
		}
		return cmp.Compare(a.AsOf, b.AsOf)
	})

	completeness := BaselineCompletenessComplete
	if len(missingInputs) > 0 {
		completeness = BaselineCompletenessPartial
	}

	// 11. Compute deterministic assumptionsDigest (strictly over canonical assumptions),
	// observationsDigest, and integrityDigest.
	assumptionsDigest, err := computeBaselineAssumptionsDigest(plan.Assumptions)
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}
	observationsDigest, err := computeBaselineObservationsDigest(baselineObservationsHashInput{
		AsOf:                      canon.AsOf,
		BudgetCashMode:            plan.Bindings.BudgetCashMode,
		ObservedBalanceSheet:      observedBS,
		CashFlow:                  cashFlow,
		BoundScenarioID:           boundScenarioID,
		BoundInvestmentAccountIDs: nonNilSortedStrings(boundInvIDs),
		BoundLenderLoanIDs:        nonNilSortedStrings(boundLoanIDs),
		BoundPropertyIDs:          nonNilSortedStrings(boundPropIDs),
		BoundOtherAssetIDs:        nonNilSortedStrings(boundOtherIDs),
		BoundGoalIDs:              nonNilSortedStrings(resolvedBoundGoalIDs),
		BoundLifeEventIDs:         nonNilSortedStrings(resolvedBoundEventIDs),
	})
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}

	receipt := BaselinePlanReceipt{
		ReceiptVersion:       BaselinePlanReceiptVersion,
		EngineVersion:        engine.Version(),
		PlanID:               plan.ID,
		PlanRevision:         planEnv.Revision,
		AsOf:                 canon.AsOf,
		HouseholdStateDigest: state.Digest,
		BoundRevisions:       col.boundRevList,
		AssumptionsDigest:    assumptionsDigest,
		ObservationsDigest:   observationsDigest,
		ForecastReceipt:      forecastReceipt,
	}
	receipt.IntegrityDigest, err = computeBaselineReceiptIntegrityDigest(receipt)
	if err != nil {
		return BaselinePlanEvaluationResult{}, err
	}

	return BaselinePlanEvaluationResult{
		Plan:                 planEnv,
		AsOf:                 canon.AsOf,
		Completeness:         completeness,
		AssumptionsStale:     assumptionsStale,
		AssumptionAgeDays:    assumptionAgeDays,
		ObservedBalanceSheet: observedBS,
		CashFlow:             cashFlow,
		BoundGoalIDs:         nonNilSortedStrings(resolvedBoundGoalIDs),
		BoundLifeEventIDs:    nonNilSortedStrings(resolvedBoundEventIDs),
		MissingInputs:        missingInputs,
		Diagnostics:          col.diags,
		Receipt:              receipt,
	}, nil
}

func checkBaselineGoalAssumptions(
	goal HouseholdGoal,
	assumptions BaselinePlanAssumptions,
	asOf string,
	invByID map[string]InvestmentAccountDetail,
	col *baselineDiagCollector,
) {
	if goal.Status != GoalStatusActive {
		return
	}
	if goal.TargetAmountBasis == GoalTargetBasisRealToday && assumptions.InflationBps == nil {
		col.addDiag(
			BaselineDiagnosticMissingAssumption,
			BaselineDiagnosticSeverityWarning,
			"assumptions.inflationBps",
			fmt.Sprintf("bound active real_today goal %q requires assumptions.inflationBps", goal.ID),
		)
		col.addMissing("missing_assumption:inflationBps")
	}

	// Goals with immediate liquidity horizon (N=0) do not compound returns.
	effectiveTarget := goal.EffectiveTargetDate()
	if goal.Category == GoalCategoryEmergencyReserve && effectiveTarget == "" {
		return
	}
	if effectiveTarget != "" {
		if n, err := GoalHorizonMonths(asOf, effectiveTarget); err == nil && n == 0 {
			return
		}
	}

	for _, src := range goal.FundingSources {
		if src.ExpectedAnnualReturnBps != nil {
			continue
		}
		var (
			field string
			bps   *int
		)
		switch src.SourceKind {
		case GoalFundingSourceBudgetCash, GoalFundingSourceEnvelope, GoalFundingSourceSinkingFundBill, GoalFundingSourceDedicatedCashOverride:
			field, bps = "expectedReturnsBps.cashBps", assumptions.ExpectedReturnsBps.CashBps
		case GoalFundingSourceRealEstateEquity:
			field, bps = "expectedReturnsBps.realEstateAppreciationBps", assumptions.ExpectedReturnsBps.RealEstateAppreciationBps
		case GoalFundingSourceInvestmentAccount:
			kind := "brokerage"
			if d, ok := invByID[src.SourceRef]; ok {
				kind = d.Account.Kind
			}
			field, bps = assumptions.ExpectedReturnsBps.ReturnForInvestmentAccountKind(kind)
		default:
			continue
		}
		if bps == nil {
			col.addDiag(
				BaselineDiagnosticMissingAssumption,
				BaselineDiagnosticSeverityWarning,
				"assumptions."+field,
				fmt.Sprintf("bound active goal %q funding source (%s:%s) requires assumptions.%s", goal.ID, src.SourceKind, src.SourceRef, field),
			)
			col.addMissing("missing_assumption:" + field)
		}
	}
}

func computeBaselineCashFlow(
	ctx context.Context,
	asOf string,
	plan BaselineFinancialPlan,
	budgetPlan budget.Plan,
	boundLoans []budget.LenderLoan,
	col *baselineDiagCollector,
) (BaselineObservedCashFlow, error) {
	deriveRecurringMonthly := func(kind string) (USD, bool, error) {
		var (
			annualSum int64
			count     int
		)
		for _, entry := range budgetPlan.Entries {
			if entry.Kind != kind {
				continue
			}
			if kind == "expense" && entry.Statement != nil {
				continue
			}
			if entry.Start > asOf || (entry.End != "" && entry.End < asOf) {
				continue
			}
			annualized, ok, err := annualizeRiskRecurringIncomeCents(entry.Amount, entry.Frequency)
			if err != nil {
				return USD{}, false, err
			}
			if !ok {
				continue
			}
			annualSum, err = checkedAdd64(annualSum, annualized)
			if err != nil {
				return USD{}, false, err
			}
			count++
		}
		if count == 0 {
			return USD{}, false, nil
		}
		monthlyCents, err := mulDivHalfToEven(annualSum, 1, 12)
		if err != nil {
			return USD{}, false, err
		}
		return USDFromCents(monthlyCents), true, nil
	}

	var incomeLine BaselineObservedCashFlowLine
	switch plan.Bindings.IncomeSource {
	case BaselineCashFlowSourceBudgetRecurring:
		monthly, ok, err := deriveRecurringMonthly("income")
		if err != nil {
			return BaselineObservedCashFlow{}, err
		}
		switch {
		case ok:
			incomeLine = BaselineObservedCashFlowLine{Amount: KnownBalance(monthly), Source: BaselineFlowSourceObservedBudget}
		case plan.Assumptions.AssumedMonthlyIncome != nil:
			incomeLine = BaselineObservedCashFlowLine{Amount: KnownBalance(*plan.Assumptions.AssumedMonthlyIncome), Source: BaselineFlowSourceAssumed}
		default:
			incomeLine = BaselineObservedCashFlowLine{Source: BaselineFlowSourceUnknown}
			col.addDiag(
				BaselineDiagnosticMissingObservation,
				BaselineDiagnosticSeverityWarning,
				"budget:recurring_income",
				fmt.Sprintf("no active recurring Budget income entries found as of %s and assumedMonthlyIncome is omitted", asOf),
			)
			col.addMissing("missing_observation:budget:recurring_income")
		}
	case BaselineCashFlowSourceAssumptionOnly:
		if plan.Assumptions.AssumedMonthlyIncome != nil {
			incomeLine = BaselineObservedCashFlowLine{Amount: KnownBalance(*plan.Assumptions.AssumedMonthlyIncome), Source: BaselineFlowSourceAssumed}
		} else {
			incomeLine = BaselineObservedCashFlowLine{Source: BaselineFlowSourceUnknown}
			col.addDiag(
				BaselineDiagnosticMissingAssumption,
				BaselineDiagnosticSeverityWarning,
				"assumptions.assumedMonthlyIncome",
				"incomeSource is assumption_only but assumptions.assumedMonthlyIncome is omitted",
			)
			col.addMissing("missing_assumption:assumedMonthlyIncome")
		}
	}

	var expenseLine BaselineObservedCashFlowLine
	switch plan.Bindings.ExpenseSource {
	case BaselineCashFlowSourceBudgetRecurring:
		monthly, ok, err := deriveRecurringMonthly("expense")
		if err != nil {
			return BaselineObservedCashFlow{}, err
		}
		switch {
		case ok:
			expenseLine = BaselineObservedCashFlowLine{Amount: KnownBalance(monthly), Source: BaselineFlowSourceObservedBudget}
		case plan.Assumptions.AssumedMonthlyExpenses != nil:
			expenseLine = BaselineObservedCashFlowLine{Amount: KnownBalance(*plan.Assumptions.AssumedMonthlyExpenses), Source: BaselineFlowSourceAssumed}
		default:
			expenseLine = BaselineObservedCashFlowLine{Source: BaselineFlowSourceUnknown}
			col.addDiag(
				BaselineDiagnosticMissingObservation,
				BaselineDiagnosticSeverityWarning,
				"budget:recurring_expenses",
				fmt.Sprintf("no active recurring Budget expense entries found as of %s and assumedMonthlyExpenses is omitted", asOf),
			)
			col.addMissing("missing_observation:budget:recurring_expenses")
		}
	case BaselineCashFlowSourceAssumptionOnly:
		if plan.Assumptions.AssumedMonthlyExpenses != nil {
			expenseLine = BaselineObservedCashFlowLine{Amount: KnownBalance(*plan.Assumptions.AssumedMonthlyExpenses), Source: BaselineFlowSourceAssumed}
		} else {
			expenseLine = BaselineObservedCashFlowLine{Source: BaselineFlowSourceUnknown}
			col.addDiag(
				BaselineDiagnosticMissingAssumption,
				BaselineDiagnosticSeverityWarning,
				"assumptions.assumedMonthlyExpenses",
				"expenseSource is assumption_only but assumptions.assumedMonthlyExpenses is omitted",
			)
			col.addMissing("missing_assumption:assumedMonthlyExpenses")
		}
	}

	var debtLine BaselineObservedCashFlowLine
	if plan.Assumptions.AssumedMonthlyDebtService != nil {
		debtLine = BaselineObservedCashFlowLine{
			Amount: KnownBalance(*plan.Assumptions.AssumedMonthlyDebtService),
			Source: BaselineFlowSourceAssumed,
		}
	} else {
		var (
			debtSumCents   int64
			missingPayment bool
		)
		for _, l := range boundLoans {
			rep, err := lenderReport(ctx, budgetPlan, LoanRegisterRequest{LoanID: l.ID, Date: asOf})
			if err != nil {
				return BaselineObservedCashFlow{}, err
			}
			if rep.RemainingDebt.Cents() <= 0 {
				continue
			}
			var pmtCents int64
			hasPmt := false
			if l.MonthlyPI != nil {
				pmtCents = *l.MonthlyPI
				hasPmt = true
			} else if l.DefaultMinPayment != nil {
				pmtCents = *l.DefaultMinPayment
				hasPmt = true
			}
			if !hasPmt {
				missingPayment = true
				col.addDiag(
					BaselineDiagnosticMissingObservation,
					BaselineDiagnosticSeverityWarning,
					"lender-loan:"+l.ID+":monthly_payment",
					fmt.Sprintf("bound active lender loan %q lacks monthlyPI/defaultMinPayment as of %s", l.ID, asOf),
				)
				col.addMissing("missing_observation:lender-loan:" + l.ID + ":monthly_payment")
				continue
			}
			debtSumCents, err = checkedAdd64(debtSumCents, pmtCents)
			if err != nil {
				return BaselineObservedCashFlow{}, err
			}
		}
		if missingPayment {
			debtLine = BaselineObservedCashFlowLine{Source: BaselineFlowSourceUnknown}
		} else {
			debtLine = BaselineObservedCashFlowLine{
				Amount: KnownBalance(USDFromCents(debtSumCents)),
				Source: BaselineFlowSourceObservedBudget,
			}
		}
	}

	var capLine BaselineObservedCashFlowLine
	if plan.Assumptions.AssumedMonthlySavingsCapacity != nil {
		capLine = BaselineObservedCashFlowLine{
			Amount: KnownBalance(*plan.Assumptions.AssumedMonthlySavingsCapacity),
			Source: BaselineFlowSourceAssumed,
		}
	} else {
		incVal, incOK := incomeLine.Amount.Value()
		expVal, expOK := expenseLine.Amount.Value()
		debtVal, debtOK := debtLine.Amount.Value()
		if incOK && expOK && debtOK {
			rem, err := checkedSub64(incVal.Cents(), expVal.Cents())
			if err != nil {
				return BaselineObservedCashFlow{}, err
			}
			capCents, err := checkedSub64(rem, debtVal.Cents())
			if err != nil {
				return BaselineObservedCashFlow{}, err
			}
			capSource := BaselineFlowSourceAssumed
			if incomeLine.Source == BaselineFlowSourceObservedBudget &&
				expenseLine.Source == BaselineFlowSourceObservedBudget &&
				debtLine.Source == BaselineFlowSourceObservedBudget {
				capSource = BaselineFlowSourceObservedBudget
			}
			capLine = BaselineObservedCashFlowLine{
				Amount: KnownBalance(USDFromCents(capCents)),
				Source: capSource,
			}
		} else {
			capLine = BaselineObservedCashFlowLine{Source: BaselineFlowSourceUnknown}
		}
	}

	return BaselineObservedCashFlow{
		MonthlyIncome:                   incomeLine,
		MonthlyExpenses:                 expenseLine,
		MonthlyDebtService:              debtLine,
		AvailableMonthlySavingsCapacity: capLine,
	}, nil
}

func latestMonthlyCloseOnOrBeforeTx(tx household.Reader, asOf string) (VersionedEnvelope[MonthlyClose], string, bool, error) {
	var zero VersionedEnvelope[MonthlyClose]
	months, err := listRecentClosedMonthsTx(tx)
	if err != nil {
		return zero, "", false, err
	}
	for _, m := range months {
		_, monthEnd, err := monthlyCloseMonthBounds(m)
		if err != nil {
			return zero, "", false, err
		}
		if monthEnd > asOf {
			continue
		}
		env, found, err := readActiveMonthlyCloseTx(tx, m)
		if err != nil {
			return zero, "", false, err
		}
		if found {
			return env, monthEnd, true, nil
		}
	}
	return zero, "", false, nil
}

func buildBaselineForecastReceiptTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	scenarioID string,
	boundInvIDs []string,
	months int,
	asOfTime time.Time,
) (ForecastReceipt, error) {
	var evidence invest.MarketEvidence
	inputs, err := invest.ScenarioInputs(tx, dbPath, scenarioID, asOfTime, &evidence)
	if err != nil {
		return ForecastReceipt{}, err
	}
	if len(boundInvIDs) > 0 {
		planDoc, decErr := decodeStoredPlan(inputs.Scenario.Input)
		if decErr == nil {
			q := InventoryForecastRequest{
				Scenario:   scenarioID,
				AccountIDs: boundInvIDs,
				Months:     months,
			}
			if sources, selErr := applyInventorySelection(ctx, tx, &planDoc, q); selErr == nil && len(sources) > 0 {
				var cash *ForecastBudgetSource
				cashCompatible := true
				if obs := invest.EffectiveBudgetCash(inputs.Scenario.Input); obs != nil {
					encoded, mErr := json.Marshal(obs)
					if mErr == nil {
						cashRev := Revision(fmt.Sprintf("sha256:%x", sha256.Sum256(encoded)))
						cash = &ForecastBudgetSource{
							Selector: obs.Selector,
							Kind:     obs.Kind,
							AsOf:     obs.AsOf,
							Amount:   USDFromCents(obs.Cents),
							Revision: cashRev,
						}
						cutoff := cash.AsOf
						if cash.Kind == "opening" {
							if day, pErr := time.Parse(time.DateOnly, cash.AsOf); pErr == nil {
								cutoff = day.AddDate(0, 0, -1).Format(time.DateOnly)
							}
						}
						if cutoff != sources[0].AsOf {
							cashCompatible = false
						}
					}
				}
				if cashCompatible {
					if engDoc, engErr := planDoc.engineDocument(); engErr == nil {
						invInputs := inputs
						invInputs.Scenario.Input = engDoc
						return makeForecastReceipt(ctx, invInputs, months, evidence, sources, cash)
					}
				}
			}
		}
	}
	return makeForecastReceipt(ctx, inputs, months, evidence, nil, nil)
}

type baselineObservationsHashInput struct {
	AsOf                      string                   `json:"asOf"`
	BudgetCashMode            BaselineBudgetCashMode   `json:"budgetCashMode"`
	ObservedBalanceSheet      MonthlyCloseBalanceSheet `json:"observedBalanceSheet"`
	CashFlow                  BaselineObservedCashFlow `json:"cashFlow"`
	BoundScenarioID           string                   `json:"boundScenarioId,omitempty"`
	BoundInvestmentAccountIDs []string                 `json:"boundInvestmentAccountIds"`
	BoundLenderLoanIDs        []string                 `json:"boundLenderLoanIds"`
	BoundPropertyIDs          []string                 `json:"boundPropertyIds"`
	BoundOtherAssetIDs        []string                 `json:"boundOtherAssetIds"`
	BoundGoalIDs              []string                 `json:"boundGoalIds"`
	BoundLifeEventIDs         []string                 `json:"boundLifeEventIds"`
}

func computeBaselineAssumptionsDigest(assumptions BaselinePlanAssumptions) (string, error) {
	canon, err := assumptions.Canonical()
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(canon)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func computeBaselineObservationsDigest(in baselineObservationsHashInput) (string, error) {
	raw, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func computeBaselineReceiptIntegrityDigest(r BaselinePlanReceipt) (string, error) {
	r.IntegrityDigest = ""
	raw, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func sortedBaselineStringSet(m map[string]struct{}) []string {
	if len(m) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
