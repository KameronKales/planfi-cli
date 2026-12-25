package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func decodeTaxYearPositionStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[TaxYearPosition], error) {
	var zero VersionedEnvelope[TaxYearPosition]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored tax year position record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored tax year position record revision")
	}
	env, err := DecodeVersioned[TaxYearPosition]([]byte(stored.Envelope), TaxYearPositionSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored tax year position revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeTaxYearPositionCurrentRecord(env VersionedEnvelope[TaxYearPosition], rev int64) ([]byte, json.RawMessage, error) {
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

func priorYearSafeHarborEqual(a, b *PriorYearSafeHarborAnchor) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.ReturnFiled == b.ReturnFiled &&
		a.TotalTax.Cents() == b.TotalTax.Cents() &&
		a.AGI.Cents() == b.AGI.Cents() &&
		a.SourceDocumentRefID == b.SourceDocumentRefID
}

func taxYearCarryforwardsEqual(a, b *TaxYearCarryforwards) bool {
	if a == nil || b == nil {
		return a == b
	}
	return otherAssetUSDEqual(a.ShortTermCapitalLoss, b.ShortTermCapitalLoss) &&
		otherAssetUSDEqual(a.LongTermCapitalLoss, b.LongTermCapitalLoss) &&
		otherAssetUSDEqual(a.CharitableDeduction, b.CharitableDeduction) &&
		otherAssetUSDEqual(a.PassiveActivityLoss, b.PassiveActivityLoss) &&
		a.SourceDocumentRefID == b.SourceDocumentRefID
}

func estimatedTaxPaymentsEqual(a, b []EstimatedTaxPaymentRecord) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID ||
			a[i].Jurisdiction != b[i].Jurisdiction ||
			a[i].StateCode != b[i].StateCode ||
			a[i].Quarter != b[i].Quarter ||
			a[i].PaymentDate != b[i].PaymentDate ||
			a[i].Amount.Cents() != b[i].Amount.Cents() ||
			a[i].BankPostingFITID != b[i].BankPostingFITID ||
			a[i].DocumentRefID != b[i].DocumentRefID ||
			a[i].Notes != b[i].Notes {
			return false
		}
	}
	return true
}

func taxWithholdingSnapshotsEqual(a, b []TaxWithholdingSnapshot) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID ||
			a[i].Source != b[i].Source ||
			a[i].Jurisdiction != b[i].Jurisdiction ||
			a[i].StateCode != b[i].StateCode ||
			a[i].AsOf != b[i].AsOf ||
			!otherAssetUSDEqual(a[i].GrossIncome, b[i].GrossIncome) ||
			a[i].TaxWithheld.Cents() != b[i].TaxWithheld.Cents() ||
			!otherAssetUSDEqual(a[i].AdditionalMedicareWithheld, b[i].AdditionalMedicareWithheld) ||
			a[i].EarnerID != b[i].EarnerID ||
			a[i].DocumentRefID != b[i].DocumentRefID {
			return false
		}
	}
	return true
}

func taxYearDeductionsAndCreditsEqual(a, b *TaxYearDeductionsAndCredits) bool {
	if a == nil || b == nil {
		return a == b
	}
	return otherAssetUSDEqual(a.AboveTheLineDeductions, b.AboveTheLineDeductions) &&
		otherAssetUSDEqual(a.StateAndLocalTaxesPaid, b.StateAndLocalTaxesPaid) &&
		otherAssetUSDEqual(a.NonBrokerageCharitableCash, b.NonBrokerageCharitableCash) &&
		otherAssetUSDEqual(a.NonBrokerageCharitableNonCash, b.NonBrokerageCharitableNonCash) &&
		otherAssetUSDEqual(a.OtherItemizedDeductions, b.OtherItemizedDeductions) &&
		otherAssetUSDEqual(a.NonrefundableTaxCredits, b.NonrefundableTaxCredits) &&
		otherAssetUSDEqual(a.RefundableTaxCredits, b.RefundableTaxCredits)
}

func taxYearPositionsEqual(a, b TaxYearPosition) bool {
	return a.TaxYear == b.TaxYear &&
		a.FilingStatus == b.FilingStatus &&
		priorYearSafeHarborEqual(a.PriorYearSafeHarbor, b.PriorYearSafeHarbor) &&
		taxYearCarryforwardsEqual(a.Carryforwards, b.Carryforwards) &&
		estimatedTaxPaymentsEqual(a.EstimatedTaxPayments, b.EstimatedTaxPayments) &&
		taxWithholdingSnapshotsEqual(a.WithholdingSnapshots, b.WithholdingSnapshots) &&
		taxYearDeductionsAndCreditsEqual(a.DeductionsAndCredits, b.DeductionsAndCredits) &&
		otherAssetUSDEqual(a.EstimatedCurrentYearFederalTax, b.EstimatedCurrentYearFederalTax) &&
		slices.Equal(a.DocumentRefIDs, b.DocumentRefIDs) &&
		a.Notes == b.Notes
}

func readActiveTaxYearPosition(tx household.Reader, taxYear int) (int64, VersionedEnvelope[TaxYearPosition], error) {
	var zero VersionedEnvelope[TaxYearPosition]
	key := formatTaxYearKey(taxYear)
	raw, err := tx.Get(storage.K(taxYearPositionCollection, key))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, errNotFound(fmt.Sprintf("tax year position %d not found", taxYear))
		}
		return 0, zero, err
	}
	rev, env, err := decodeTaxYearPositionStoredEnvelope(raw)
	if err != nil {
		return 0, zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, errNotFound(fmt.Sprintf("tax year position %d not found", taxYear))
	}
	if env.Payload.TaxYear != taxYear {
		return 0, zero, fmt.Errorf("stored tax year position payload taxYear %d does not match key %q", env.Payload.TaxYear, key)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, fmt.Errorf("invalid stored tax year position payload: %w", err)
	}
	env.Payload = canon
	return rev, env, nil
}

func listActiveTaxYearPositionsTx(tx household.Reader, req ListTaxYearPositionsRequest) ([]VersionedEnvelope[TaxYearPosition], error) {
	rows, err := storage.Scan(tx, taxYearPositionCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[TaxYearPosition], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeTaxYearPositionStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || formatTaxYearKey(env.Payload.TaxYear) != row.Parts[0] {
			return nil, fmt.Errorf("stored tax year position payload taxYear %d does not match key %v", env.Payload.TaxYear, row.Parts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored tax year position payload: %w", err)
		}
		env.Payload = canon
		if req.FromTaxYear != 0 && env.Payload.TaxYear < req.FromTaxYear {
			continue
		}
		if req.ThroughTaxYear != 0 && env.Payload.TaxYear > req.ThroughTaxYear {
			continue
		}
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[TaxYearPosition]) int {
		return cmp.Compare(a.Payload.TaxYear, b.Payload.TaxYear)
	})
	return out, nil
}

func resolveTaxYearPositionDocumentRefs(tx household.Reader, orig TaxYearPosition) error {
	if orig.PriorYearSafeHarbor != nil && orig.PriorYearSafeHarbor.SourceDocumentRefID != "" {
		docID := orig.PriorYearSafeHarbor.SourceDocumentRefID
		if _, _, err := readActiveDocumentRef(tx, docID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payload", contractjson.At("priorYearSafeHarbor", contractjson.At("sourceDocumentRefId", fmt.Errorf("document ref %q does not exist or is archived", docID))))
			}
			return err
		}
	}
	if orig.Carryforwards != nil && orig.Carryforwards.SourceDocumentRefID != "" {
		docID := orig.Carryforwards.SourceDocumentRefID
		if _, _, err := readActiveDocumentRef(tx, docID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payload", contractjson.At("carryforwards", contractjson.At("sourceDocumentRefId", fmt.Errorf("document ref %q does not exist or is archived", docID))))
			}
			return err
		}
	}
	for i, p := range orig.EstimatedTaxPayments {
		if p.DocumentRefID == "" {
			continue
		}
		if _, _, err := readActiveDocumentRef(tx, p.DocumentRefID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payload", contractjson.At("estimatedTaxPayments", contractjson.At(strconv.Itoa(i), contractjson.At("documentRefId", fmt.Errorf("document ref %q does not exist or is archived", p.DocumentRefID)))))
			}
			return err
		}
	}
	for i, s := range orig.WithholdingSnapshots {
		if s.DocumentRefID == "" {
			continue
		}
		if _, _, err := readActiveDocumentRef(tx, s.DocumentRefID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payload", contractjson.At("withholdingSnapshots", contractjson.At(strconv.Itoa(i), contractjson.At("documentRefId", fmt.Errorf("document ref %q does not exist or is archived", s.DocumentRefID)))))
			}
			return err
		}
	}
	return resolveOtherAssetDocumentRefs(tx, orig.DocumentRefIDs)
}

func saveTaxYearPositionTx(tx household.Writer, now time.Time, req SaveTaxYearPositionRequest) (VersionedEnvelope[TaxYearPosition], error) {
	var zero VersionedEnvelope[TaxYearPosition]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	origPayload := req.Payload
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	payload := canonReq.Payload
	taxYear := payload.TaxYear
	key := formatTaxYearKey(taxYear)

	var (
		nextRev int64
		curEnv  VersionedEnvelope[TaxYearPosition]
		isNoOp  bool
	)
	curRev, activeEnv, err := readActiveTaxYearPosition(tx, taxYear)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision.IsEmpty() {
			return zero, errAlreadyExists(fmt.Sprintf("tax year position %d already exists", taxYear))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("tax year position %d is at revision %s", taxYear, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		if taxYearPositionsEqual(payload, activeEnv.Payload) &&
			canonReq.EffectiveAt == activeEnv.EffectiveAt &&
			canonReq.ActorEntityID == activeEnv.ActorEntityID &&
			canonReq.SourceDocID == activeEnv.SourceDocID &&
			canonReq.ProposalID == activeEnv.ProposalID {
			curEnv = activeEnv
			isNoOp = true
		}
	case errors.Is(err, ErrNotFound):
		latestRev, histErr := storage.LatestRevision(tx, taxYearPositionRevisionCollection, []string{key})
		if histErr != nil {
			return zero, histErr
		}
		if latestRev == 0 {
			if !canonReq.ExpectedRevision.IsEmpty() {
				return zero, errNotFound(fmt.Sprintf("tax year position %d not found", taxYear))
			}
			nextRev = 1
		} else {
			latestKey := household.Key{
				Collection: taxYearPositionRevisionCollection,
				Parts:      []string{key, storage.FormatRevisionKey(latestRev)},
			}
			rawLatest, getErr := tx.Get(latestKey)
			if getErr != nil {
				return zero, getErr
			}
			_, latestEnv, decErr := decodeTaxYearPositionStoredEnvelope(rawLatest)
			if decErr != nil {
				return zero, decErr
			}
			if latestEnv.Status != EnvelopeStatusTombstoned {
				return zero, fmt.Errorf("stored tax year position %d latest revision %d has status %q without active current row", taxYear, latestRev, latestEnv.Status)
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
						return zero, errRevisionConflict(fmt.Sprintf("archived tax year position %d is at revision %s", taxYear, RevisionFromInt64(latestRev)))
					}
					return zero, err
				}
			}
		}
	default:
		return zero, err
	}

	if err := resolveTaxYearPositionDocumentRefs(tx, origPayload); err != nil {
		return zero, err
	}

	if isNoOp {
		return curEnv, nil
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[TaxYearPosition]{
		SchemaVersion: TaxYearPositionSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       payload,
	}
	currentBytes, payloadRaw, err := encodeTaxYearPositionCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  taxYearPositionCurrentCollection,
		RevisionCollection: taxYearPositionRevisionCollection,
		EntityParts:        []string{key},
		CurrentValue:       currentBytes,
		SchemaVersion:      TaxYearPositionSchemaVersion,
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

// SaveTaxYearPosition creates or replaces a TaxYearPosition in one atomic
// transaction over v1/taxyearposition and append-only v1/taxyearpositionrev
// using C0 WriteDual.
//
// Validation (exact-cent nonnegativity preserving known $0.00 vs nil pointers,
// date bounds, jurisdiction/stateCode and federal+w2 additionalMedicareWithheld
// constraints, canonical sorting, and offline secret screening) runs before
// opening a write transaction. Inside the transaction, SaveTaxYearPosition
// verifies that every referenced DocumentRef ID across
// priorYearSafeHarbor.sourceDocumentRefId, carryforwards.sourceDocumentRefId,
// estimatedTaxPayments[].documentRefId, withholdingSnapshots[].documentRefId,
// and documentRefIds resolves to an active DocumentRef.
//
// Omit ExpectedRevision to create (returning ErrAlreadyExists if the tax year
// is already active); supply the observed C0 revision to replace (returning
// ErrRevisionConflict on mismatch, or returning the current envelope unchanged
// on a guarded idempotent no-op). Because the canonical key is the natural
// 4-digit taxYear, saving an archived tax year again creates the next
// monotonic revision when ExpectedRevision is omitted or matches the tombstone
// revision.
func (h *Household) SaveTaxYearPosition(ctx context.Context, req SaveTaxYearPositionRequest) (VersionedEnvelope[TaxYearPosition], error) {
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[TaxYearPosition]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[TaxYearPosition], error) {
		return saveTaxYearPositionTx(tx, time.Now().UTC(), req)
	})
}

// GetTaxYearPosition returns the current active VersionedEnvelope for
// req.TaxYear, or ErrNotFound when the tax year is missing or archived.
func (h *Household) GetTaxYearPosition(ctx context.Context, req GetTaxYearPositionRequest) (VersionedEnvelope[TaxYearPosition], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[TaxYearPosition]{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[TaxYearPosition], error) {
		_, env, err := readActiveTaxYearPosition(tx, req.TaxYear)
		return env, err
	})
}

// ListTaxYearPositions returns active TaxYearPosition envelopes ordered
// ascending by taxYear, optionally bounded inclusively by FromTaxYear and/or
// ThroughTaxYear, hiding tombstoned records. Returns an empty non-nil slice on
// zero matches.
func (h *Household) ListTaxYearPositions(ctx context.Context, req ListTaxYearPositionsRequest) ([]VersionedEnvelope[TaxYearPosition], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[TaxYearPosition], error) {
		return listActiveTaxYearPositionsTx(tx, req)
	})
}

func archiveTaxYearPositionTx(tx household.Writer, now time.Time, req ArchiveTaxYearPositionRequest) (VersionedEnvelope[TaxYearPosition], error) {
	var zero VersionedEnvelope[TaxYearPosition]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveTaxYearPosition(tx, req.TaxYear)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("tax year position %d is at revision %s", req.TaxYear, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	key := formatTaxYearKey(req.TaxYear)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  taxYearPositionCurrentCollection,
		RevisionCollection: taxYearPositionRevisionCollection,
		EntityParts:        []string{key},
		SchemaVersion:      TaxYearPositionSchemaVersion,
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
	return VersionedEnvelope[TaxYearPosition]{
		SchemaVersion: TaxYearPositionSchemaVersion,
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

// ArchiveTaxYearPosition tombstones an active TaxYearPosition at its observed
// revision in one atomic transaction using C0 TombstoneDual, removing it from
// active reads and listings while preserving immutable revision history.
func (h *Household) ArchiveTaxYearPosition(ctx context.Context, req ArchiveTaxYearPositionRequest) (VersionedEnvelope[TaxYearPosition], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[TaxYearPosition]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[TaxYearPosition], error) {
		return archiveTaxYearPositionTx(tx, time.Now().UTC(), req)
	})
}
