package planning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

const extractionIntakeEvidenceIDDomain = "planfi-c11-intake-evidence-id-v1"

func decodeExtractionIntakeStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[ExtractionIntake], error) {
	var zero VersionedEnvelope[ExtractionIntake]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored extraction intake: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored extraction intake revision")
	}
	env, err := DecodeVersioned[ExtractionIntake]([]byte(stored.Envelope), ExtractionIntakeSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored extraction intake revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeExtractionIntakeCurrentRecord(env VersionedEnvelope[ExtractionIntake], rev int64) ([]byte, json.RawMessage, error) {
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

func normalizeStoredExtractionIntake(id string, env VersionedEnvelope[ExtractionIntake]) (VersionedEnvelope[ExtractionIntake], error) {
	var zero VersionedEnvelope[ExtractionIntake]
	if env.Payload.ID != id {
		return zero, fmt.Errorf("stored extraction intake payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return zero, fmt.Errorf("invalid stored extraction intake payload: %w", err)
	}
	env.Payload = canon
	return env, nil
}

// readActiveExtractionIntakeTx reads the current active
// VersionedEnvelope[ExtractionIntake] for id from v1/extractionintake inside an
// existing read or write transaction. It returns ErrNotFound when absent or
// tombstoned, and fails closed with ErrUnsupportedSchemaVersion when
// schemaVersion > ExtractionIntakeSchemaVersion.
func readActiveExtractionIntakeTx(tx household.Reader, id string) (int64, VersionedEnvelope[ExtractionIntake], error) {
	var zero VersionedEnvelope[ExtractionIntake]
	if tx == nil {
		return 0, zero, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateExtractionIntakeID(id); err != nil {
		return 0, zero, contractjson.At("id", err)
	}
	raw, err := tx.Get(household.Key{Collection: extractionIntakeCollection, Parts: []string{id}})
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, errNotFound(fmt.Sprintf("extraction intake %q not found", id))
		}
		return 0, zero, err
	}
	rev, env, err := decodeExtractionIntakeStoredEnvelope(raw)
	if err != nil {
		return 0, zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, errNotFound(fmt.Sprintf("extraction intake %q not found", id))
	}
	env, err = normalizeStoredExtractionIntake(id, env)
	if err != nil {
		return 0, zero, err
	}
	return rev, env, nil
}

func listActiveExtractionIntakesTx(tx household.Reader) ([]VersionedEnvelope[ExtractionIntake], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	rows, err := tx.Scan(extractionIntakeCollection, household.ScanOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[ExtractionIntake], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeExtractionIntakeStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 {
			return nil, fmt.Errorf("invalid stored extraction intake key %v", row.Parts)
		}
		env, err = normalizeStoredExtractionIntake(row.Parts[0], env)
		if err != nil {
			return nil, err
		}
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[ExtractionIntake]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func readExtractionIntakeAsOfTx(tx household.Reader, id, asOf string) (*VersionedEnvelope[ExtractionIntake], bool, error) {
	if tx == nil {
		return nil, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateExtractionIntakeID(id); err != nil {
		return nil, false, contractjson.At("id", err)
	}
	if err := validateDocumentCivilDate(asOf); err != nil {
		return nil, false, contractjson.At("asOf", err)
	}
	records, err := storage.ScanAsOf[ExtractionIntake](
		tx,
		extractionIntakeRevisionCollection,
		[]string{id},
		storage.AsOfQuery{EffectiveDate: asOf},
		ExtractionIntakeSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, false, err
	}
	if len(records) == 0 {
		return nil, false, nil
	}
	rec := records[0]
	if len(rec.EntityParts) != 1 || rec.EntityParts[0] != id {
		return nil, false, fmt.Errorf("unexpected extraction intake key %v for id %q", rec.EntityParts, id)
	}
	env, err := normalizeStoredExtractionIntake(id, fromStorageEnvelope(rec.Envelope))
	if err != nil {
		return nil, false, err
	}
	return &env, true, nil
}

func listExtractionIntakesAsOfTx(tx household.Reader, asOf string) ([]VersionedEnvelope[ExtractionIntake], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := validateDocumentCivilDate(asOf); err != nil {
		return nil, contractjson.At("asOf", err)
	}
	records, err := storage.ScanAsOf[ExtractionIntake](
		tx,
		extractionIntakeRevisionCollection,
		nil,
		storage.AsOfQuery{EffectiveDate: asOf},
		ExtractionIntakeSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[ExtractionIntake], 0, len(records))
	for _, rec := range records {
		if len(rec.EntityParts) != 1 {
			return nil, fmt.Errorf("invalid stored extraction intake revision key %v", rec.EntityParts)
		}
		env, err := normalizeStoredExtractionIntake(rec.EntityParts[0], fromStorageEnvelope(rec.Envelope))
		if err != nil {
			return nil, err
		}
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[ExtractionIntake]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

type extractionFactDedupKey struct {
	targetRef      EvidenceTargetRef
	fieldPath      string
	canonicalValue string
	documentRefID  string
	documentSHA256 string
	locatorDigest  string
	effectiveDate  string
}

func extractionLocatorDigest(loc EvidenceLocator) string {
	h := sha256.New()
	writeLocatorDigestParts(h, &loc)
	return hex.EncodeToString(h.Sum(nil))
}

func makeExtractionFactDedupKey(
	targetRef EvidenceTargetRef,
	fieldPath string,
	canonicalValue string,
	documentRefID string,
	documentSHA256 string,
	locator EvidenceLocator,
	effectiveDate string,
) extractionFactDedupKey {
	return extractionFactDedupKey{
		targetRef:      targetRef,
		fieldPath:      fieldPath,
		canonicalValue: canonicalValue,
		documentRefID:  documentRefID,
		documentSHA256: documentSHA256,
		locatorDigest:  extractionLocatorDigest(locator),
		effectiveDate:  effectiveDate,
	}
}

func allocateIntakeEvidenceIDTx(tx household.Reader, intakeID string, key extractionFactDedupKey) (string, error) {
	h := sha256.New()
	writeDigestPart(h, "domain", extractionIntakeEvidenceIDDomain)
	writeDigestPart(h, "intakeId", intakeID)
	writeDigestPart(h, "targetRef", string(key.targetRef))
	writeDigestPart(h, "fieldPath", key.fieldPath)
	writeDigestPart(h, "canonicalValue", key.canonicalValue)
	writeDigestPart(h, "documentRefId", key.documentRefID)
	writeDigestPart(h, "documentSha256", key.documentSHA256)
	writeDigestPart(h, "locatorDigest", key.locatorDigest)
	writeDigestPart(h, "effectiveDate", key.effectiveDate)
	base := "ev-ext-" + hex.EncodeToString(h.Sum(nil))[:24]

	for attempt := 1; attempt <= 10000; attempt++ {
		candidate := base
		if attempt > 1 {
			candidate = fmt.Sprintf("%s-%d", base, attempt)
		}
		if _, err := tx.Get(household.Key{Collection: evidenceRefCollection, Parts: []string{candidate}}); err == nil {
			continue
		} else if !errors.Is(err, household.ErrNotFound) {
			return "", err
		}
		latestRev, err := storage.LatestRevision(tx, evidenceRefRevisionCollection, []string{candidate})
		if err != nil {
			return "", err
		}
		if latestRev == 0 {
			return candidate, nil
		}
	}
	return "", errors.New("unable to allocate unique evidence ref ID for extraction intake")
}

// assessIntakeConflictsTx immediately evaluates conflicts for every submitted
// (targetRef, fieldPath) pair via assessEvidenceConflictsTx, chunking filter
// slices to remain within AssessEvidenceConflictsRequest bounds even for a full
// 500-fact intake and filtering strictly to submitted pairs.
func assessIntakeConflictsTx(
	tx household.Reader,
	intakeEffectiveAt string,
	facts []ExtractedFieldFact,
) ([]EvidenceFieldAssessment, error) {
	pairMaxDate := make(map[evidenceSliceKey]string, len(facts))
	for _, fact := range facts {
		key := evidenceSliceKey{targetRef: fact.TargetRef, fieldPath: fact.FieldPath}
		eff := intakeEffectiveAt
		if fact.EffectiveDate > eff {
			eff = fact.EffectiveDate
		}
		if prev, ok := pairMaxDate[key]; !ok || eff > prev {
			pairMaxDate[key] = eff
		}
	}

	byAsOf := make(map[string][]evidenceSliceKey)
	for key, asOf := range pairMaxDate {
		byAsOf[asOf] = append(byAsOf[asOf], key)
	}
	asOfDates := make([]string, 0, len(byAsOf))
	for asOf := range byAsOf {
		asOfDates = append(asOfDates, asOf)
	}
	slices.Sort(asOfDates)

	conflicts := make([]EvidenceFieldAssessment, 0)
	includeSources := true

	for _, asOf := range asOfDates {
		pairs := byAsOf[asOf]
		slices.SortFunc(pairs, func(a, b evidenceSliceKey) int {
			if c := CompareEvidenceTargetRef(a.targetRef, b.targetRef); c != 0 {
				return c
			}
			return strings.Compare(a.fieldPath, b.fieldPath)
		})

		// Chunk pairs so each assessEvidenceConflictsTx request stays within
		// EvidenceConflictMaxTargets and EvidenceConflictMaxFieldPaths.
		start := 0
		for start < len(pairs) {
			targetSet := make(map[EvidenceTargetRef]struct{})
			fieldSet := make(map[string]struct{})
			requestedPairs := make(map[evidenceSliceKey]struct{})
			end := start
			for end < len(pairs) {
				p := pairs[end]
				_, hasT := targetSet[p.targetRef]
				_, hasF := fieldSet[p.fieldPath]
				if (!hasT && len(targetSet) >= EvidenceConflictMaxTargets) ||
					(!hasF && len(fieldSet) >= EvidenceConflictMaxFieldPaths) {
					break
				}
				targetSet[p.targetRef] = struct{}{}
				fieldSet[p.fieldPath] = struct{}{}
				requestedPairs[p] = struct{}{}
				end++
			}
			targetRefs := make([]EvidenceTargetRef, 0, len(targetSet))
			for t := range targetSet {
				targetRefs = append(targetRefs, t)
			}
			SortEvidenceTargetRefs(targetRefs)
			fieldPaths := make([]string, 0, len(fieldSet))
			for fp := range fieldSet {
				fieldPaths = append(fieldPaths, fp)
			}
			slices.Sort(fieldPaths)

			assessRes, err := assessEvidenceConflictsTx(tx, AssessEvidenceConflictsRequest{
				AsOf:                 asOf,
				TargetRefs:           targetRefs,
				FieldPaths:           fieldPaths,
				OnlyConflicts:        true,
				IncludeSourceRecords: &includeSources,
			})
			if err != nil {
				return nil, err
			}
			for _, field := range assessRes.Fields {
				key := evidenceSliceKey{targetRef: field.TargetRef, fieldPath: field.FieldPath}
				if _, ok := requestedPairs[key]; ok {
					conflicts = append(conflicts, field)
				}
			}
			start = end
		}
	}

	slices.SortFunc(conflicts, func(a, b EvidenceFieldAssessment) int {
		if c := CompareEvidenceTargetRef(a.TargetRef, b.TargetRef); c != 0 {
			return c
		}
		if c := strings.Compare(a.FieldPath, b.FieldPath); c != 0 {
			return c
		}
		return strings.Compare(a.EffectiveDate, b.EffectiveDate)
	})
	return conflicts, nil
}

func intakeDocumentExtractionTx(
	ctx context.Context,
	tx household.Writer,
	now time.Time,
	canonReq IntakeDocumentExtractionRequest,
	dryRun bool,
) (IntakeDocumentExtractionResult, error) {
	var zero IntakeDocumentExtractionResult
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}

	// 1. Validate active C2 DocumentRef existence and strict DocumentKind <-> DocumentProfile compatibility.
	_, docEnv, err := readActiveDocumentRef(tx, canonReq.DocumentRefID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return zero, contractjson.At("documentRefId", fmt.Errorf("document ref %q does not exist or is archived", canonReq.DocumentRefID))
		}
		return zero, err
	}
	if !canonReq.DocumentProfile.MatchesDocumentKind(docEnv.Payload.Kind) {
		return zero, contractjson.At("documentProfile", fmt.Errorf("documentProfile %q is not compatible with documentRef %q kind %q", canonReq.DocumentProfile, canonReq.DocumentRefID, docEnv.Payload.Kind))
	}
	documentSHA256 := docEnv.Payload.SHA256

	// 2. Validate optional active A1 DataSource.
	if canonReq.DataSourceID != "" {
		if _, _, err := loadActiveDataSourceTx(tx, canonReq.DataSourceID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return zero, contractjson.At("dataSourceId", fmt.Errorf("data source %q does not exist or is archived", canonReq.DataSourceID))
			}
			return zero, err
		}
	}

	// 3. Compute deterministic ContentDigest (order-invariant and independent of modelConfidenceBps).
	contentDigest, err := ComputeExtractionIntakeContentDigest(canonReq, documentSHA256)
	if err != nil {
		return zero, err
	}
	obsTime, err := ValidateDocumentUTCInstant(canonReq.ObservedAt)
	if err != nil {
		return zero, contractjson.At("observedAt", err)
	}

	// 4. Evaluate optional A1 previewNormalizedBatch strictly read-only (DryRun: true, applied: false).
	var normalizedPreview *IngestNormalizedBatchResult
	warnings := make([]string, 0)
	if canonReq.PreviewNormalizedBatch != nil {
		previewReq := *canonReq.PreviewNormalizedBatch
		previewReq.DryRun = true
		eval, evalErr := evaluateIngestNormalizedBatchTx(ctx, tx, now, previewReq)
		if evalErr != nil {
			return zero, contractjson.At("previewNormalizedBatch", evalErr)
		}
		previewRes := eval.result
		previewRes.DryRun = true
		previewRes.Applied = false
		previewRes.AppliedCount = 0
		normalizedPreview = &previewRes
		if !previewRes.Ready {
			warnings = append(warnings, "previewNormalizedBatch reported non-ready outcomes (dry-run only; zero writes applied)")
		}
	}

	// 5. Check existing ExtractionIntake for exact duplicate replay, conflict, or incremental update.
	var (
		nextRev  int64
		curEnv   VersionedEnvelope[ExtractionIntake]
		isCreate bool
	)
	curRev, activeEnv, err := readActiveExtractionIntakeTx(tx, canonReq.ID)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision.IsEmpty() {
			if activeEnv.Payload.ContentDigest == contentDigest {
				// Exact duplicate replay: zero writes, zero duplicate proposals.
				conflicts, conflictErr := assessIntakeConflictsTx(tx, activeEnv.EffectiveAt, canonReq.Facts)
				if conflictErr != nil {
					return zero, conflictErr
				}
				return IntakeDocumentExtractionResult{
					Status:               ExtractionIntakeStatusDuplicate,
					DryRun:               dryRun,
					Intake:               activeEnv,
					CreatedEvidenceRefs:  make([]VersionedEnvelope[EvidenceRef], 0),
					ReusedEvidenceIDs:    slices.Clone(activeEnv.Payload.ExtractedEvidenceIDs),
					CreatedEvidenceCount: 0,
					DuplicateFactCount:   len(canonReq.Facts),
					ConflictDetected:     len(conflicts) > 0,
					ConflictCount:        len(conflicts),
					Conflicts:            conflicts,
					StagedProposal:       nil,
					NormalizedPreview:    normalizedPreview,
					Warnings:             slices.Clone(activeEnv.Payload.Warnings),
				}, nil
			}
			return zero, errAlreadyExists(fmt.Sprintf("extraction intake %q already exists with different contentDigest; supply expectedRevision for incremental update", canonReq.ID))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("extraction intake %q is at revision %s", canonReq.ID, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		if activeEnv.Payload.DocumentRefID != canonReq.DocumentRefID {
			return zero, contractjson.At("documentRefId", fmt.Errorf("incremental update for extraction intake %q cannot change documentRefId from %q to %q", canonReq.ID, activeEnv.Payload.DocumentRefID, canonReq.DocumentRefID))
		}
		if activeEnv.Payload.DocumentProfile != canonReq.DocumentProfile {
			return zero, contractjson.At("documentProfile", fmt.Errorf("incremental update for extraction intake %q cannot change documentProfile from %q to %q", canonReq.ID, activeEnv.Payload.DocumentProfile, canonReq.DocumentProfile))
		}
		curEnv = activeEnv
	case errors.Is(err, ErrNotFound):
		latestRev, histErr := storage.LatestRevision(tx, extractionIntakeRevisionCollection, []string{canonReq.ID})
		if histErr != nil {
			return zero, histErr
		}
		if canonReq.ExpectedRevision.IsEmpty() {
			if latestRev > 0 {
				return zero, errAlreadyExists(fmt.Sprintf("extraction intake %q is archived and its ID remains reserved", canonReq.ID))
			}
			isCreate = true
			nextRev = 1
		} else {
			return zero, errNotFound(fmt.Sprintf("extraction intake %q not found", canonReq.ID))
		}
	default:
		return zero, err
	}

	intakeEffectiveAt := canonReq.EffectiveAt
	if intakeEffectiveAt == "" {
		intakeEffectiveAt = obsTime.UTC().Format("2006-01-02")
		if !isCreate && curEnv.EffectiveAt > intakeEffectiveAt {
			intakeEffectiveAt = curEnv.EffectiveAt
		}
	}

	sourceDocID := canonReq.SourceDocID
	if sourceDocID == "" {
		sourceDocID = canonReq.DocumentRefID
	}

	// 6. Stage optional C6 ChangeProposal first (inside the same atomic tx or
	// dryRun overlay) without mutating any canonical household table, so facts
	// referencing newly proposed C1-C5 targets pass target validation cleanly.
	var stagedProposal *StageChangeProposalResult
	if canonReq.ProposedChanges != nil {
		stageReq := canonReq.ProposedChanges.ToStageRequest(canonReq.DocumentRefID)
		staged, stageErr := stageChangeProposalTx(tx, now, stageReq)
		if stageErr != nil {
			return zero, contractjson.At("proposedChanges", stageErr)
		}
		stagedProposal = &staged
	}

	effectiveProposalID := canonReq.ProposalID
	if stagedProposal != nil {
		effectiveProposalID = stagedProposal.Proposal.Payload.ID
	}
	stagedProposalID := ""
	if stagedProposal != nil {
		stagedProposalID = stagedProposal.Proposal.Payload.ID
	} else if !isCreate {
		stagedProposalID = curEnv.Payload.StagedProposalID
	}

	// 7. Build active fact deduplication index across existing non-rejected,
	// non-superseded EvidenceRefs for (documentRefId, documentSha256).
	existingEvs, err := listActiveEvidenceRefsTx(tx)
	if err != nil {
		return zero, err
	}
	dedupIndex := make(map[extractionFactDedupKey]string)
	for _, env := range existingEvs {
		ev := env.Payload
		if ev.DocumentRefID != canonReq.DocumentRefID || ev.DocumentSHA256 != documentSHA256 || ev.Locator == nil {
			continue
		}
		if ev.VerificationStatus == EvidenceVerificationRejected || ev.VerificationStatus == EvidenceVerificationSuperseded {
			continue
		}
		key := makeExtractionFactDedupKey(
			ev.TargetRef,
			ev.FieldPath,
			ev.CanonicalValue,
			ev.DocumentRefID,
			ev.DocumentSHA256,
			*ev.Locator,
			ev.EffectiveDate,
		)
		if _, exists := dedupIndex[key]; !exists {
			dedupIndex[key] = ev.ID
		}
	}

	intakeEvidenceIDSet := make(map[string]struct{}, len(canonReq.Facts))
	if !isCreate {
		for _, id := range curEnv.Payload.ExtractedEvidenceIDs {
			intakeEvidenceIDSet[id] = struct{}{}
		}
	}

	// 8. Persist each new fact strictly as qualityState=unverified_extraction
	// and verificationStatus=unverified regardless of modelConfidenceBps, or
	// reuse the existing active EvidenceRef ID on exact 7-tuple match.
	createdEvidenceRefs := make([]VersionedEnvelope[EvidenceRef], 0, len(canonReq.Facts))
	reusedIDSet := make(map[string]struct{})
	duplicateFactCount := 0

	for i, fact := range canonReq.Facts {
		canonicalVal, valErr := fact.Value.CanonicalValue()
		if valErr != nil {
			return zero, contractjson.At("facts", contractjson.At(strconv.Itoa(i), contractjson.At("value", valErr)))
		}
		key := makeExtractionFactDedupKey(
			fact.TargetRef,
			fact.FieldPath,
			canonicalVal,
			canonReq.DocumentRefID,
			documentSHA256,
			fact.Locator,
			fact.EffectiveDate,
		)
		if existingID, dup := dedupIndex[key]; dup {
			duplicateFactCount++
			reusedIDSet[existingID] = struct{}{}
			intakeEvidenceIDSet[existingID] = struct{}{}
			continue
		}

		evID, idErr := allocateIntakeEvidenceIDTx(tx, canonReq.ID, key)
		if idErr != nil {
			return zero, idErr
		}
		locCopy := fact.Locator
		evPayload := EvidenceRef{
			ID:                 evID,
			TargetRef:          fact.TargetRef,
			FieldPath:          fact.FieldPath,
			Value:              fact.Value,
			DocumentRefID:      canonReq.DocumentRefID,
			DocumentSHA256:     documentSHA256,
			Locator:            &locCopy,
			EffectiveDate:      fact.EffectiveDate,
			ObservedAt:         canonReq.ObservedAt,
			ExtractionMethod:   canonReq.ExtractionMethod,
			QualityState:       EvidenceQualityUnverifiedExtraction,
			VerificationStatus: EvidenceVerificationUnverified,
			ModelConfidenceBps: cloneIntPtr(fact.ModelConfidenceBps),
			ExtractionAgent:    canonReq.ExtractionAgent,
			IntakeID:           canonReq.ID,
			Notes:              fact.Notes,
		}
		createdEnv, saveErr := saveEvidenceRefTx(ctx, tx, now, SaveEvidenceRefRequest{
			Payload:       evPayload,
			EffectiveAt:   fact.EffectiveDate,
			ActorEntityID: canonReq.ActorEntityID,
			SourceDocID:   sourceDocID,
			ProposalID:    effectiveProposalID,
		})
		if saveErr != nil {
			return zero, contractjson.At("facts", contractjson.At(strconv.Itoa(i), saveErr))
		}
		createdEvidenceRefs = append(createdEvidenceRefs, createdEnv)
		dedupIndex[key] = createdEnv.Payload.ID
		intakeEvidenceIDSet[createdEnv.Payload.ID] = struct{}{}
	}

	if len(intakeEvidenceIDSet) > ExtractionIntakeMaxFacts {
		return zero, contractjson.At("facts", fmt.Errorf("total extractedEvidenceIds (%d) exceeds maximum of %d entries", len(intakeEvidenceIDSet), ExtractionIntakeMaxFacts))
	}
	extractedEvidenceIDs := make([]string, 0, len(intakeEvidenceIDSet))
	for id := range intakeEvidenceIDSet {
		extractedEvidenceIDs = append(extractedEvidenceIDs, id)
	}
	slices.Sort(extractedEvidenceIDs)

	var reusedEvidenceIDs []string
	if len(reusedIDSet) > 0 {
		reusedEvidenceIDs = make([]string, 0, len(reusedIDSet))
		for id := range reusedIDSet {
			reusedEvidenceIDs = append(reusedEvidenceIDs, id)
		}
		slices.Sort(reusedEvidenceIDs)
	}

	// 9. Immediately surface any conflicts across submitted (targetRef, fieldPath)
	// slices via assessEvidenceConflictsTx without corrupting verified records.
	conflicts, err := assessIntakeConflictsTx(tx, intakeEffectiveAt, canonReq.Facts)
	if err != nil {
		return zero, err
	}

	var storedWarnings []string
	if len(warnings) > 0 {
		storedWarnings = warnings
	}

	// 10. Persist ExtractionIntake envelope via C0 WriteDual (or in-memory
	// overlay when dryRun is true).
	intakePayload, err := (ExtractionIntake{
		ID:                   canonReq.ID,
		DocumentRefID:        canonReq.DocumentRefID,
		DocumentSHA256:       documentSHA256,
		DocumentProfile:      canonReq.DocumentProfile,
		DataSourceID:         canonReq.DataSourceID,
		ExtractionMethod:     canonReq.ExtractionMethod,
		ExtractionAgent:      canonReq.ExtractionAgent,
		Completeness:         canonReq.Completeness,
		ContentDigest:        contentDigest,
		ExtractedEvidenceIDs: extractedEvidenceIDs,
		UnextractedFields:    canonReq.UnextractedFields,
		StagedProposalID:     stagedProposalID,
		ConflictCount:        len(conflicts),
		Warnings:             storedWarnings,
		ObservedAt:           canonReq.ObservedAt,
		Notes:                canonReq.Notes,
	}).Canonical()
	if err != nil {
		return zero, err
	}

	intakeEnv := VersionedEnvelope[ExtractionIntake]{
		SchemaVersion: ExtractionIntakeSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   intakeEffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   sourceDocID,
		ProposalID:    effectiveProposalID,
		Payload:       intakePayload,
	}
	currentBytes, payloadRaw, err := encodeExtractionIntakeCurrentRecord(intakeEnv, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  extractionIntakeCollection,
		RevisionCollection: extractionIntakeRevisionCollection,
		EntityParts:        []string{intakePayload.ID},
		CurrentValue:       currentBytes,
		SchemaVersion:      ExtractionIntakeSchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        intakeEffectiveAt,
		RecordedAt:         now,
		ActorEntityID:      canonReq.ActorEntityID,
		SourceDocID:        sourceDocID,
		ProposalID:         effectiveProposalID,
		Payload:            payloadRaw,
	}); err != nil {
		return zero, err
	}

	status := ExtractionIntakeStatusCreated
	switch {
	case dryRun:
		status = ExtractionIntakeStatusPreview
	case !isCreate:
		status = ExtractionIntakeStatusUpdated
	}

	return IntakeDocumentExtractionResult{
		Status:               status,
		DryRun:               dryRun,
		Intake:               intakeEnv,
		CreatedEvidenceRefs:  createdEvidenceRefs,
		ReusedEvidenceIDs:    reusedEvidenceIDs,
		CreatedEvidenceCount: len(createdEvidenceRefs),
		DuplicateFactCount:   duplicateFactCount,
		ConflictDetected:     len(conflicts) > 0,
		ConflictCount:        len(conflicts),
		Conflicts:            conflicts,
		StagedProposal:       stagedProposal,
		NormalizedPreview:    normalizedPreview,
		Warnings:             slices.Clone(intakePayload.Warnings),
	}, nil
}

// IntakeDocumentExtraction validates and processes a provider-independent
// ExtractionIntake/v1 submission across all 8 C11 household document profiles.
//
// Every created EvidenceRef is persisted strictly as
// qualityState=unverified_extraction and verificationStatus=unverified
// regardless of advisory modelConfidenceBps, and canonical household tables are
// never mutated. Optional proposedChanges stages a pending C6 ChangeProposal
// via stageChangeProposalTx with RFC 6901 DiffPreview; optional
// previewNormalizedBatch executes strictly read-only with DryRun: true via
// evaluateIngestNormalizedBatchTx. When req.DryRun is true, all evaluation runs
// inside h.db.View over an in-memory overlay with zero storage writes; when
// false, all writes run inside one atomic h.db.Update transaction.
func (h *Household) IntakeDocumentExtraction(ctx context.Context, req IntakeDocumentExtractionRequest) (IntakeDocumentExtractionResult, error) {
	var zero IntakeDocumentExtractionResult
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	now := normalizeTxNow(time.Now().UTC())
	if canonReq.DryRun {
		return transaction(ctx, h.db.View, func(tx household.Reader) (IntakeDocumentExtractionResult, error) {
			overlay := newOverlayReaderWriter(tx)
			return intakeDocumentExtractionTx(ctx, overlay, now, canonReq, true)
		})
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (IntakeDocumentExtractionResult, error) {
		return intakeDocumentExtractionTx(ctx, tx, now, canonReq, false)
	})
}

// GetExtractionIntake returns the ExtractionIntake envelope identified by
// req.ID. When req.AsOf is empty it reads the current active row from
// v1/extractionintake; when req.AsOf is supplied (YYYY-MM-DD) it resolves
// bi-temporally from v1/extractionintakerev via C0 ScanAsOf.
func (h *Household) GetExtractionIntake(ctx context.Context, req GetExtractionIntakeRequest) (VersionedEnvelope[ExtractionIntake], error) {
	var zero VersionedEnvelope[ExtractionIntake]
	if err := req.Validate(); err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[ExtractionIntake], error) {
		if req.AsOf == "" {
			_, env, err := readActiveExtractionIntakeTx(tx, req.ID)
			return env, err
		}
		env, ok, err := readExtractionIntakeAsOfTx(tx, req.ID, req.AsOf)
		if err != nil {
			return zero, err
		}
		if !ok {
			return zero, errNotFound(fmt.Sprintf("extraction intake %q not found as of %s", req.ID, req.AsOf))
		}
		return *env, nil
	})
}

func extractionIntakeMatchesFilter(in ExtractionIntake, req ListExtractionIntakesRequest) bool {
	if req.DocumentRefID != "" && in.DocumentRefID != req.DocumentRefID {
		return false
	}
	if req.DocumentProfile != "" && in.DocumentProfile != req.DocumentProfile {
		return false
	}
	if req.DataSourceID != "" && in.DataSourceID != req.DataSourceID {
		return false
	}
	if req.Completeness != "" && in.Completeness != req.Completeness {
		return false
	}
	return true
}

// ListExtractionIntakes returns ExtractionIntake envelopes sorted ascending by
// ID, filtered conjunctively by optional documentRefId, documentProfile,
// dataSourceId, completeness, and bi-temporal asOf. Returns a non-nil empty
// slice on zero matches.
func (h *Household) ListExtractionIntakes(ctx context.Context, req ListExtractionIntakesRequest) ([]VersionedEnvelope[ExtractionIntake], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[ExtractionIntake], error) {
		var (
			all []VersionedEnvelope[ExtractionIntake]
			err error
		)
		if req.AsOf == "" {
			all, err = listActiveExtractionIntakesTx(tx)
		} else {
			all, err = listExtractionIntakesAsOfTx(tx, req.AsOf)
		}
		if err != nil {
			return nil, err
		}
		out := make([]VersionedEnvelope[ExtractionIntake], 0, len(all))
		for _, env := range all {
			if extractionIntakeMatchesFilter(env.Payload, req) {
				out = append(out, env)
			}
		}
		return out, nil
	})
}
