package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func decodeEvidenceRefStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[EvidenceRef], error) {
	var zero VersionedEnvelope[EvidenceRef]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored evidence ref: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored evidence ref revision")
	}
	env, err := DecodeVersioned[EvidenceRef]([]byte(stored.Envelope), EvidenceRefSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored evidence ref revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeEvidenceRefCurrentRecord(env VersionedEnvelope[EvidenceRef], rev int64) ([]byte, json.RawMessage, error) {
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

func normalizeStoredEvidenceRef(id string, env VersionedEnvelope[EvidenceRef]) (VersionedEnvelope[EvidenceRef], error) {
	var zero VersionedEnvelope[EvidenceRef]
	if env.Payload.ID != id {
		return zero, fmt.Errorf("stored evidence ref payload id %q does not match key %q", env.Payload.ID, id)
	}
	if err := env.Payload.ValidateStored(); err != nil {
		return zero, fmt.Errorf("invalid stored evidence ref payload: %w", err)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return zero, fmt.Errorf("invalid stored evidence ref payload: %w", err)
	}
	env.Payload = canon
	return env, nil
}

// readActiveEvidenceRefTx reads the current active VersionedEnvelope[EvidenceRef]
// for id from v1/evidenceref inside an existing read or write transaction.
// It returns ErrNotFound when absent or tombstoned, and fails closed with
// ErrUnsupportedSchemaVersion when schemaVersion > EvidenceRefSchemaVersion.
func readActiveEvidenceRefTx(tx household.Reader, id string) (int64, VersionedEnvelope[EvidenceRef], error) {
	var zero VersionedEnvelope[EvidenceRef]
	if tx == nil {
		return 0, zero, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateEvidenceID(id); err != nil {
		return 0, zero, contractjson.At("id", err)
	}
	raw, err := tx.Get(household.Key{Collection: evidenceRefCollection, Parts: []string{id}})
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, errNotFound(fmt.Sprintf("evidence ref %q not found", id))
		}
		return 0, zero, err
	}
	rev, env, err := decodeEvidenceRefStoredEnvelope(raw)
	if err != nil {
		return 0, zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, errNotFound(fmt.Sprintf("evidence ref %q not found", id))
	}
	env, err = normalizeStoredEvidenceRef(id, env)
	if err != nil {
		return 0, zero, err
	}
	return rev, env, nil
}

func listActiveEvidenceRefsTx(tx household.Reader) ([]VersionedEnvelope[EvidenceRef], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	rows, err := tx.Scan(evidenceRefCollection, household.ScanOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[EvidenceRef], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeEvidenceRefStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 {
			return nil, fmt.Errorf("invalid stored evidence ref key %v", row.Parts)
		}
		env, err = normalizeStoredEvidenceRef(row.Parts[0], env)
		if err != nil {
			return nil, err
		}
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[EvidenceRef]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func readEvidenceRefAsOfTx(tx household.Reader, id, asOf string) (*VersionedEnvelope[EvidenceRef], bool, error) {
	if tx == nil {
		return nil, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateEvidenceID(id); err != nil {
		return nil, false, contractjson.At("id", err)
	}
	if err := validateDocumentCivilDate(asOf); err != nil {
		return nil, false, contractjson.At("asOf", err)
	}
	records, err := storage.ScanAsOf[EvidenceRef](
		tx,
		evidenceRefRevisionCollection,
		[]string{id},
		storage.AsOfQuery{EffectiveDate: asOf},
		EvidenceRefSchemaVersion,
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
		return nil, false, fmt.Errorf("unexpected evidence ref key %v for id %q", rec.EntityParts, id)
	}
	env, err := normalizeStoredEvidenceRef(id, fromStorageEnvelope(rec.Envelope))
	if err != nil {
		return nil, false, err
	}
	return &env, true, nil
}

// listEvidenceRefsAsOfTx bi-temporally resolves all active EvidenceRef
// envelopes effective on or before civil date asOf from v1/evidencerefrev via
// C0 storage.ScanAsOf, ordered ascending by EvidenceRef.ID.
func listEvidenceRefsAsOfTx(tx household.Reader, asOf string) ([]VersionedEnvelope[EvidenceRef], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := validateDocumentCivilDate(asOf); err != nil {
		return nil, contractjson.At("asOf", err)
	}
	records, err := storage.ScanAsOf[EvidenceRef](
		tx,
		evidenceRefRevisionCollection,
		nil,
		storage.AsOfQuery{EffectiveDate: asOf},
		EvidenceRefSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[EvidenceRef], 0, len(records))
	for _, rec := range records {
		if len(rec.EntityParts) != 1 {
			return nil, fmt.Errorf("invalid stored evidence ref revision key %v", rec.EntityParts)
		}
		env, err := normalizeStoredEvidenceRef(rec.EntityParts[0], fromStorageEnvelope(rec.Envelope))
		if err != nil {
			return nil, err
		}
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[EvidenceRef]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func changeProposalOpEvidenceTargetRef(op ChangeProposalOperation) (EvidenceTargetRef, bool, error) {
	if len(op.TargetRef.KeyParts) != 1 {
		return "", false, nil
	}
	keyPart := op.TargetRef.KeyParts[0]
	var kind EvidenceTargetKind
	switch op.Op {
	case ChangeProposalOpSaveHouseholdEntity, ChangeProposalOpArchiveHouseholdEntity:
		kind = EvidenceTargetEntity
	case ChangeProposalOpSaveEstateInstrument, ChangeProposalOpArchiveEstateInstrument:
		kind = EvidenceTargetInstrument
	case ChangeProposalOpSaveOwnershipEdge, ChangeProposalOpArchiveOwnershipEdge:
		kind = EvidenceTargetOwnership
	case ChangeProposalOpSaveDocumentRef, ChangeProposalOpArchiveDocumentRef:
		kind = EvidenceTargetDoc
	case ChangeProposalOpSaveOtherAsset, ChangeProposalOpArchiveOtherAsset:
		kind = EvidenceTargetOther
	case ChangeProposalOpSaveInsurancePolicy, ChangeProposalOpArchiveInsurancePolicy:
		kind = EvidenceTargetPolicy
	case ChangeProposalOpSaveHouseholdMandate, ChangeProposalOpArchiveHouseholdMandate:
		kind = EvidenceTargetMandate
	default:
		return "", false, nil
	}
	ref, err := FormatEvidenceTargetRef(kind, keyPart)
	if err != nil {
		return "", false, err
	}
	return ref, true, nil
}

func proposalCreatesEvidenceTargetTx(tx household.Reader, proposalID string, targetRef EvidenceTargetRef) (bool, error) {
	if proposalID == "" {
		return false, nil
	}
	if err := ValidateChangeProposalID(proposalID); err != nil {
		return false, nil
	}
	_, propEnv, err := readActiveChangeProposal(tx, proposalID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	if propEnv.Payload.Status != ChangeProposalStatusPending {
		return false, nil
	}
	created := false
	for _, op := range propEnv.Payload.Operations {
		opTarget, ok, err := changeProposalOpEvidenceTargetRef(op)
		if err != nil || !ok || opTarget != targetRef {
			continue
		}
		if IsChangeProposalSaveOp(op.Op) && op.ExpectedRevision.IsEmpty() {
			created = true
		} else if IsChangeProposalArchiveOp(op.Op) {
			created = false
		}
	}
	return created, nil
}

// validateEvidenceTargetTx enforces active target referential integrity across
// all 15 canonical EvidenceTargetKind values inside an existing transaction.
// Canonical record kinds (account, property, other, grant, entity, policy,
// instrument, ownership, mandate, doc, card, loan, scenario) must reference an
// active non-archived record unless proposalID references an active pending C6
// ChangeProposal containing a create operation for that exact target.
func validateEvidenceTargetTx(ctx context.Context, tx household.Reader, targetRef EvidenceTargetRef, proposalID string) error {
	if tx == nil {
		return contractjson.Invalid(errors.New("household reader is required"))
	}
	canonRef, kind, rawID, err := parseEvidenceTargetRefParts(string(targetRef))
	if err != nil {
		return err
	}
	if err := ValidateNoCredentialMaterial("", rawID); err != nil {
		return err
	}

	checkPendingCreate := func(ref EvidenceTargetRef, notFoundErr error) error {
		if proposalID != "" {
			ok, propErr := proposalCreatesEvidenceTargetTx(tx, proposalID, ref)
			if propErr != nil {
				return propErr
			}
			if ok {
				return nil
			}
		}
		return contractjson.Invalid(notFoundErr)
	}

	switch kind {
	case EvidenceTargetBank:
		if !budget.ValidEnvelopeID(rawID) {
			return contractjson.Invalid(errors.New("bank target destination must be a valid budget destination slug"))
		}
		return nil

	case EvidenceTargetTax:
		_, entityID, err := ParseTaxEvidenceTargetID(rawID)
		if err != nil {
			return err
		}
		if entityID == "" {
			return nil
		}
		if _, _, err := readActiveHouseholdEntity(tx, entityID); err != nil {
			if errors.Is(err, ErrNotFound) {
				entRef, fmtErr := FormatEvidenceTargetRef(EvidenceTargetEntity, entityID)
				if fmtErr != nil {
					return fmtErr
				}
				return checkPendingCreate(entRef, fmt.Errorf("tax target entity %q does not exist or is archived", entityID))
			}
			return err
		}
		return nil

	case EvidenceTargetCard:
		budgetPlan, err := budget.Records(ctx, tx)
		if err != nil {
			return err
		}
		for _, c := range budgetPlan.Cards {
			if c.ID == rawID {
				return nil
			}
		}
		return checkPendingCreate(canonRef, fmt.Errorf("saved card %q does not exist", rawID))

	case EvidenceTargetAccount:
		acct, err := readInvestmentAccount(tx, rawID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return checkPendingCreate(canonRef, fmt.Errorf("investment account %q does not exist", rawID))
			}
			return err
		}
		if acct.Account.Archived {
			return checkPendingCreate(canonRef, fmt.Errorf("investment account %q is archived", rawID))
		}
		return nil

	case EvidenceTargetLoan:
		budgetPlan, err := budget.Records(ctx, tx)
		if err != nil {
			return err
		}
		loan, err := findLenderLoan(budgetPlan, rawID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return checkPendingCreate(canonRef, fmt.Errorf("lender loan %q does not exist", rawID))
			}
			return err
		}
		if loan.Archived {
			return checkPendingCreate(canonRef, fmt.Errorf("lender loan %q is archived", rawID))
		}
		return nil

	case EvidenceTargetProperty:
		prop, err := readRealEstateProperty(tx, rawID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return checkPendingCreate(canonRef, fmt.Errorf("real estate property %q does not exist", rawID))
			}
			return err
		}
		if prop.Property.Archived {
			return checkPendingCreate(canonRef, fmt.Errorf("real estate property %q is archived", rawID))
		}
		return nil

	case EvidenceTargetOther:
		if _, _, err := readActiveOtherAsset(tx, rawID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return checkPendingCreate(canonRef, fmt.Errorf("other asset %q does not exist or is archived", rawID))
			}
			return err
		}
		return nil

	case EvidenceTargetGrant:
		grant, err := readEquityGrant(tx, rawID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return checkPendingCreate(canonRef, fmt.Errorf("equity grant %q does not exist", rawID))
			}
			return err
		}
		if grant.Grant.Archived {
			return checkPendingCreate(canonRef, fmt.Errorf("equity grant %q is archived", rawID))
		}
		return nil

	case EvidenceTargetEntity:
		if _, _, err := readActiveHouseholdEntity(tx, rawID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return checkPendingCreate(canonRef, fmt.Errorf("household entity %q does not exist or is archived", rawID))
			}
			return err
		}
		return nil

	case EvidenceTargetPolicy:
		if _, _, err := readActiveInsurancePolicy(tx, rawID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return checkPendingCreate(canonRef, fmt.Errorf("insurance policy %q does not exist or is archived", rawID))
			}
			return err
		}
		return nil

	case EvidenceTargetInstrument:
		if _, _, err := readActiveEstateInstrument(tx, rawID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return checkPendingCreate(canonRef, fmt.Errorf("estate instrument %q does not exist or is archived", rawID))
			}
			return err
		}
		return nil

	case EvidenceTargetOwnership:
		assetRef, err := ParseAssetRef(rawID)
		if err != nil {
			return err
		}
		if !assetRef.Kind().IsAsset() {
			return contractjson.Invalid(errors.New("ownership target assetRef must have kind account, property, policy, grant, or other"))
		}
		if _, _, err := readActiveOwnershipEdge(tx, assetRef); err != nil {
			if errors.Is(err, ErrNotFound) {
				return checkPendingCreate(canonRef, fmt.Errorf("ownership edge %q does not exist or is archived", assetRef))
			}
			return err
		}
		return nil

	case EvidenceTargetMandate:
		if rawID != HouseholdMandateDefaultID {
			return contractjson.Invalid(fmt.Errorf("mandate target ID must be %q", HouseholdMandateDefaultID))
		}
		if _, _, err := readActiveHouseholdMandate(tx); err != nil {
			if errors.Is(err, ErrNotFound) {
				return checkPendingCreate(canonRef, errors.New("household mandate does not exist or is archived"))
			}
			return err
		}
		return nil

	case EvidenceTargetDoc:
		if _, _, err := readActiveDocumentRef(tx, rawID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return checkPendingCreate(canonRef, fmt.Errorf("document ref %q does not exist or is archived", rawID))
			}
			return err
		}
		return nil

	case EvidenceTargetScenario:
		if err := validScenarioID(rawID); err != nil {
			return err
		}
		header, err := storage.Get[storage.ScenarioHeader](tx, storage.K("scenario", rawID))
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return checkPendingCreate(canonRef, fmt.Errorf("scenario %q does not exist", rawID))
			}
			return err
		}
		if header.ArchivedAt != nil {
			return checkPendingCreate(canonRef, fmt.Errorf("scenario %q is archived", rawID))
		}
		return nil

	default:
		return contractjson.Invalid(fmt.Errorf("unsupported evidence target kind %q", kind))
	}
}

type resolvedEvidenceDataSource struct {
	ValuationPolicy ValuationPolicy
	AuthorityRank   *int
}

func resolveEvidenceDataSourceTx(tx household.Reader, payload EvidenceRef) (resolvedEvidenceDataSource, error) {
	var zero resolvedEvidenceDataSource
	if payload.DataSourceID == "" {
		return zero, nil
	}
	_, dsEnv, err := loadActiveDataSourceTx(tx, payload.DataSourceID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return zero, contractjson.At("payload", contractjson.At("dataSourceId", fmt.Errorf("data source %q does not exist or is archived", payload.DataSourceID)))
		}
		return zero, err
	}
	if !slices.Contains(dsEnv.Payload.SupportedDomains, payload.DataSourceDomain) {
		return zero, contractjson.At("payload", contractjson.At("dataSourceDomain", fmt.Errorf("data source %q does not support domain %q", payload.DataSourceID, payload.DataSourceDomain)))
	}

	out := resolvedEvidenceDataSource{
		ValuationPolicy: effectiveDataSourceValuationPolicy(dsEnv.Payload, nil, payload.DataSourceDomain),
		AuthorityRank:   cloneIntPtr(payload.AuthorityRank),
	}

	if payload.DataSourceDomain.IsGlobal() {
		res, err := resolveBindingAuthorityTx(tx, payload.DataSourceID, payload.DataSourceDomain, "")
		if err != nil {
			return zero, contractjson.At("payload", err)
		}
		out.ValuationPolicy = res.ValuationPolicy
		if res.HasExplicitRank {
			if payload.AuthorityRank != nil && *payload.AuthorityRank != res.AuthorityRank {
				return zero, contractjson.At("payload", contractjson.At("authorityRank", fmt.Errorf("authorityRank %d contradicts active data source %q global authority rank %d for domain %q", *payload.AuthorityRank, payload.DataSourceID, res.AuthorityRank, payload.DataSourceDomain)))
			}
			rank := res.AuthorityRank
			out.AuthorityRank = &rank
		}
	} else if srcRef, ok := SourceTargetFromEvidenceTarget(payload.TargetRef); ok {
		res, err := resolveBindingAuthorityTx(tx, payload.DataSourceID, payload.DataSourceDomain, srcRef)
		if err != nil {
			return zero, contractjson.At("payload", err)
		}
		out.ValuationPolicy = res.ValuationPolicy
		if payload.AuthorityRank != nil && *payload.AuthorityRank != res.AuthorityRank {
			return zero, contractjson.At("payload", contractjson.At("authorityRank", fmt.Errorf("authorityRank %d contradicts active data source %q binding rank %d for (%s, %s)", *payload.AuthorityRank, payload.DataSourceID, res.AuthorityRank, srcRef, payload.DataSourceDomain)))
		}
		rank := res.AuthorityRank
		out.AuthorityRank = &rank
	}

	if payload.SourceRecordID != "" {
		_, srEnv, ok, err := loadSourceRecordTx(tx, payload.SourceRecordID)
		if err != nil {
			return zero, err
		}
		if !ok {
			return zero, contractjson.At("payload", contractjson.At("sourceRecordId", fmt.Errorf("source record %q does not exist or is archived", payload.SourceRecordID)))
		}
		if srEnv.Payload.SourceID != payload.DataSourceID {
			return zero, contractjson.At("payload", contractjson.At("sourceRecordId", fmt.Errorf("source record %q belongs to data source %q, not %q", payload.SourceRecordID, srEnv.Payload.SourceID, payload.DataSourceID)))
		}
		if srEnv.Payload.Domain != payload.DataSourceDomain {
			return zero, contractjson.At("payload", contractjson.At("sourceRecordId", fmt.Errorf("source record %q belongs to domain %q, not %q", payload.SourceRecordID, srEnv.Payload.Domain, payload.DataSourceDomain)))
		}
		if !srEnv.Payload.TargetRef.IsEmpty() {
			srcRef, ok := SourceTargetFromEvidenceTarget(payload.TargetRef)
			if !ok || srEnv.Payload.TargetRef != srcRef {
				return zero, contractjson.At("payload", contractjson.At("sourceRecordId", fmt.Errorf("source record %q targets %q, not %q", payload.SourceRecordID, srEnv.Payload.TargetRef, payload.TargetRef)))
			}
		}
	}

	return out, nil
}

// saveEvidenceRefTx validates and persists a C11 EvidenceRef inside an existing
// write transaction over v1/evidenceref and append-only v1/evidencerefrev via
// C0 WriteDual.
func saveEvidenceRefTx(ctx context.Context, tx household.Writer, now time.Time, req SaveEvidenceRefRequest) (VersionedEnvelope[EvidenceRef], error) {
	var zero VersionedEnvelope[EvidenceRef]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	payload := canonReq.Payload
	id := payload.ID

	var (
		nextRev  int64
		curEnv   VersionedEnvelope[EvidenceRef]
		isCreate bool
	)
	curRev, activeEnv, err := readActiveEvidenceRefTx(tx, id)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision.IsEmpty() {
			return zero, errAlreadyExists(fmt.Sprintf("evidence ref %q already exists", id))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("evidence ref %q is at revision %s", id, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		curEnv = activeEnv
	case errors.Is(err, ErrNotFound):
		latestRev, histErr := storage.LatestRevision(tx, evidenceRefRevisionCollection, []string{id})
		if histErr != nil {
			return zero, histErr
		}
		if canonReq.ExpectedRevision.IsEmpty() {
			if latestRev > 0 {
				return zero, errAlreadyExists(fmt.Sprintf("evidence ref %q is archived and its ID remains reserved", id))
			}
			isCreate = true
			nextRev = 1
		} else {
			return zero, errNotFound(fmt.Sprintf("evidence ref %q not found", id))
		}
	default:
		return zero, err
	}

	if isCreate {
		if payload.ExtractionMethod.IsAutomatedExtraction() {
			if payload.QualityState == EvidenceQualityAuthoritativeObserved {
				return zero, contractjson.At("payload", contractjson.At("qualityState", errors.New("automated extractions cannot be created directly as authoritative_observed without explicit human verification")))
			}
			if payload.VerificationStatus == EvidenceVerificationVerified {
				return zero, contractjson.At("payload", contractjson.At("verificationStatus", errors.New("automated extractions cannot be created directly as verified without explicit human verification")))
			}
		}
		if payload.QualityState == EvidenceQualityUnverifiedExtraction && payload.VerificationStatus != EvidenceVerificationUnverified {
			return zero, contractjson.At("payload", contractjson.At("verificationStatus", errors.New("unverified_extraction must be created with verificationStatus unverified")))
		}
	}

	if err := validateEvidenceTargetTx(ctx, tx, payload.TargetRef, canonReq.ProposalID); err != nil {
		return zero, contractjson.At("payload", contractjson.At("targetRef", err))
	}

	if payload.DocumentRefID != "" {
		_, docEnv, err := readActiveDocumentRef(tx, payload.DocumentRefID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return zero, contractjson.At("payload", contractjson.At("documentRefId", fmt.Errorf("document ref %q does not exist or is archived", payload.DocumentRefID)))
			}
			return zero, err
		}
		if payload.DocumentSHA256 != "" {
			if payload.DocumentSHA256 != docEnv.Payload.SHA256 {
				return zero, contractjson.At("payload", contractjson.At("documentSha256", errors.New("documentSha256 does not match active DocumentRef sha256")))
			}
		} else {
			payload.DocumentSHA256 = docEnv.Payload.SHA256
		}
	}

	hasObservedDataSource := false
	if payload.DataSourceID != "" {
		resolvedDS, err := resolveEvidenceDataSourceTx(tx, payload)
		if err != nil {
			return zero, err
		}
		payload.AuthorityRank = resolvedDS.AuthorityRank
		hasObservedDataSource = resolvedDS.ValuationPolicy == ValuationPolicyObserved
	}

	if payload.VerifiedByEntityID != "" {
		if _, _, err := readActiveHouseholdEntity(tx, payload.VerifiedByEntityID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return zero, contractjson.At("payload", contractjson.At("verifiedByEntityId", fmt.Errorf("verifying entity %q does not exist or is archived", payload.VerifiedByEntityID)))
			}
			return zero, err
		}
	}

	if payload.SupersededByEvidenceID != "" {
		if _, _, err := readActiveEvidenceRefTx(tx, payload.SupersededByEvidenceID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return zero, contractjson.At("payload", contractjson.At("supersededByEvidenceId", fmt.Errorf("superseding evidence ref %q does not exist or is archived", payload.SupersededByEvidenceID)))
			}
			return zero, err
		}
	}

	hasHumanVerification := payload.VerifiedByEntityID != "" && payload.VerifiedAt != ""
	if payload.QualityState == EvidenceQualityAuthoritativeObserved {
		if payload.ExtractionMethod.IsAutomatedExtraction() && !hasHumanVerification {
			return zero, contractjson.At("payload", contractjson.At("verifiedByEntityId", errors.New("automated extractions require explicit human verification (verifiedByEntityId and verifiedAt) for authoritative_observed")))
		}
		if !hasObservedDataSource && !(payload.DocumentRefID != "" && hasHumanVerification) {
			return zero, contractjson.At("payload", contractjson.At("qualityState", errors.New("authoritative_observed requires an active A1 DataSource with valuationPolicy observed or an active DocumentRef with explicit human verification")))
		}
	}

	payload, err = payload.Canonical()
	if err != nil {
		return zero, contractjson.At("payload", err)
	}
	if err := payload.ValidateStored(); err != nil {
		return zero, contractjson.At("payload", err)
	}

	if !isCreate {
		newPayloadRaw, err := json.Marshal(payload)
		if err != nil {
			return zero, err
		}
		curPayloadRaw, err := json.Marshal(curEnv.Payload)
		if err != nil {
			return zero, err
		}
		if bytes.Equal(newPayloadRaw, curPayloadRaw) &&
			canonReq.EffectiveAt == curEnv.EffectiveAt &&
			canonReq.ActorEntityID == curEnv.ActorEntityID &&
			canonReq.SourceDocID == curEnv.SourceDocID &&
			canonReq.ProposalID == curEnv.ProposalID {
			return curEnv, nil
		}
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[EvidenceRef]{
		SchemaVersion: EvidenceRefSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       payload,
	}
	currentBytes, payloadRaw, err := encodeEvidenceRefCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  evidenceRefCollection,
		RevisionCollection: evidenceRefRevisionCollection,
		EntityParts:        []string{id},
		CurrentValue:       currentBytes,
		SchemaVersion:      EvidenceRefSchemaVersion,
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

// SaveEvidenceRef creates (ExpectedRevision omitted) or updates
// (ExpectedRevision supplied) a versioned C11 EvidenceRef in one atomic
// transaction over v1/evidenceref and append-only v1/evidencerefrev via C0
// WriteDual.
func (h *Household) SaveEvidenceRef(ctx context.Context, req SaveEvidenceRefRequest) (VersionedEnvelope[EvidenceRef], error) {
	var zero VersionedEnvelope[EvidenceRef]
	if _, err := req.Canonical(); err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[EvidenceRef], error) {
		return saveEvidenceRefTx(ctx, tx, time.Now().UTC(), req)
	})
}

// GetEvidenceRef returns the EvidenceRef envelope identified by req.ID. When
// req.AsOf is empty it reads the current active row from v1/evidenceref; when
// req.AsOf is supplied (YYYY-MM-DD) it resolves bi-temporally from
// v1/evidencerefrev via C0 ScanAsOf.
func (h *Household) GetEvidenceRef(ctx context.Context, req GetEvidenceRefRequest) (VersionedEnvelope[EvidenceRef], error) {
	var zero VersionedEnvelope[EvidenceRef]
	if err := req.Validate(); err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[EvidenceRef], error) {
		if req.AsOf == "" {
			_, env, err := readActiveEvidenceRefTx(tx, req.ID)
			return env, err
		}
		env, ok, err := readEvidenceRefAsOfTx(tx, req.ID, req.AsOf)
		if err != nil {
			return zero, err
		}
		if !ok {
			return zero, errNotFound(fmt.Sprintf("evidence ref %q not found as of %s", req.ID, req.AsOf))
		}
		return *env, nil
	})
}

func evidenceRefMatchesFilter(ev EvidenceRef, req ListEvidenceRefsRequest) bool {
	if !req.TargetRef.IsEmpty() && ev.TargetRef != req.TargetRef {
		return false
	}
	if req.FieldPath != "" && ev.FieldPath != req.FieldPath {
		return false
	}
	if req.DocumentRefID != "" && ev.DocumentRefID != req.DocumentRefID {
		return false
	}
	if req.DataSourceID != "" && ev.DataSourceID != req.DataSourceID {
		return false
	}
	if req.IntakeID != "" && ev.IntakeID != req.IntakeID {
		return false
	}
	if req.QualityState != "" && ev.QualityState != req.QualityState {
		return false
	}
	if req.VerificationStatus != "" && ev.VerificationStatus != req.VerificationStatus {
		return false
	}
	return true
}

// ListEvidenceRefs returns EvidenceRef envelopes sorted ascending by ID,
// filtered conjunctively by optional targetRef, fieldPath, documentRefId,
// dataSourceId, intakeId, qualityState, verificationStatus, and bi-temporal
// asOf. Returns a non-nil empty slice on zero matches.
func (h *Household) ListEvidenceRefs(ctx context.Context, req ListEvidenceRefsRequest) ([]VersionedEnvelope[EvidenceRef], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[EvidenceRef], error) {
		var (
			all []VersionedEnvelope[EvidenceRef]
			err error
		)
		if req.AsOf == "" {
			all, err = listActiveEvidenceRefsTx(tx)
		} else {
			all, err = listEvidenceRefsAsOfTx(tx, req.AsOf)
		}
		if err != nil {
			return nil, err
		}
		out := make([]VersionedEnvelope[EvidenceRef], 0, len(all))
		for _, env := range all {
			if evidenceRefMatchesFilter(env.Payload, req) {
				out = append(out, env)
			}
		}
		return out, nil
	})
}

func archiveEvidenceRefTx(tx household.Writer, now time.Time, req ArchiveEvidenceRefRequest) (VersionedEnvelope[EvidenceRef], error) {
	var zero VersionedEnvelope[EvidenceRef]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}
	curRev, curEnv, err := readActiveEvidenceRefTx(tx, req.ID)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("evidence ref %q is at revision %s", req.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  evidenceRefCollection,
		RevisionCollection: evidenceRefRevisionCollection,
		EntityParts:        []string{req.ID},
		SchemaVersion:      EvidenceRefSchemaVersion,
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
	return VersionedEnvelope[EvidenceRef]{
		SchemaVersion: EvidenceRefSchemaVersion,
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

// ArchiveEvidenceRef tombstones an active EvidenceRef at expectedRevision in
// one transaction using C0 TombstoneDual, removing it from active reads and
// listings while preserving immutable revision history and reserving its ID.
func (h *Household) ArchiveEvidenceRef(ctx context.Context, req ArchiveEvidenceRefRequest) (VersionedEnvelope[EvidenceRef], error) {
	var zero VersionedEnvelope[EvidenceRef]
	if err := req.Validate(); err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[EvidenceRef], error) {
		return archiveEvidenceRefTx(tx, time.Now().UTC(), req)
	})
}

func evidenceHasObservedBackingTx(tx household.Reader, ev EvidenceRef) (bool, error) {
	if ev.DocumentRefID != "" {
		if _, _, err := readActiveDocumentRef(tx, ev.DocumentRefID); err == nil {
			return true, nil
		} else if !errors.Is(err, ErrNotFound) {
			return false, err
		}
	}
	if ev.DataSourceID != "" {
		_, dsEnv, err := loadActiveDataSourceTx(tx, ev.DataSourceID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return false, nil
			}
			return false, err
		}
		if !slices.Contains(dsEnv.Payload.SupportedDomains, ev.DataSourceDomain) {
			return false, nil
		}
		valPolicy := effectiveDataSourceValuationPolicy(dsEnv.Payload, nil, ev.DataSourceDomain)
		if ev.DataSourceDomain.IsGlobal() {
			res, err := resolveBindingAuthorityTx(tx, ev.DataSourceID, ev.DataSourceDomain, "")
			if err != nil {
				if errors.Is(err, ErrInvalidInput) || errors.Is(err, ErrNotFound) {
					return false, nil
				}
				return false, err
			}
			valPolicy = res.ValuationPolicy
		} else if srcRef, ok := SourceTargetFromEvidenceTarget(ev.TargetRef); ok {
			res, err := resolveBindingAuthorityTx(tx, ev.DataSourceID, ev.DataSourceDomain, srcRef)
			if err != nil {
				if errors.Is(err, ErrInvalidInput) || errors.Is(err, ErrNotFound) {
					return false, nil
				}
				return false, err
			}
			valPolicy = res.ValuationPolicy
		}
		return valPolicy == ValuationPolicyObserved, nil
	}
	return false, nil
}

func verifyEvidenceRefTx(tx household.Writer, now time.Time, req VerifyEvidenceRefRequest) (VersionedEnvelope[EvidenceRef], error) {
	var zero VersionedEnvelope[EvidenceRef]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}
	curRev, curEnv, err := readActiveEvidenceRefTx(tx, req.ID)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("evidence ref %q is at revision %s", req.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}
	if _, _, err := readActiveHouseholdEntity(tx, req.VerifiedByEntityID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return zero, contractjson.At("verifiedByEntityId", fmt.Errorf("verifying entity %q does not exist or is archived", req.VerifiedByEntityID))
		}
		return zero, err
	}
	if curEnv.Payload.VerificationStatus == EvidenceVerificationSuperseded {
		return zero, errRevisionConflict(fmt.Sprintf("evidence ref %q is already superseded by %q", req.ID, curEnv.Payload.SupersededByEvidenceID))
	}

	updated := curEnv.Payload
	updated.VerifiedByEntityID = req.VerifiedByEntityID
	updated.VerifiedAt = req.VerifiedAt
	if req.VerificationNote != "" {
		updated.VerificationNote = req.VerificationNote
	}
	updated.SupersededByEvidenceID = ""

	switch req.Action {
	case VerifyEvidenceActionReject:
		updated.VerificationStatus = EvidenceVerificationRejected
	case VerifyEvidenceActionVerify:
		updated.VerificationStatus = EvidenceVerificationVerified
		switch {
		case req.PromoteQualityState != "":
			updated.QualityState = req.PromoteQualityState
		case updated.QualityState == EvidenceQualityUnverifiedExtraction:
			hasObserved, err := evidenceHasObservedBackingTx(tx, updated)
			if err != nil {
				return zero, err
			}
			if hasObserved {
				updated.QualityState = EvidenceQualityAuthoritativeObserved
			} else {
				updated.QualityState = EvidenceQualityManualAttested
			}
		}
		if updated.QualityState == EvidenceQualityAuthoritativeObserved {
			hasObserved, err := evidenceHasObservedBackingTx(tx, updated)
			if err != nil {
				return zero, err
			}
			if !hasObserved {
				return zero, contractjson.At("promoteQualityState", errors.New("authoritative_observed requires an active DocumentRef with human verification or an active observed DataSource"))
			}
		}
	default:
		return zero, contractjson.At("action", errors.New("action must be verify or reject"))
	}

	canonUpdated, err := updated.Canonical()
	if err != nil {
		return zero, err
	}
	if err := canonUpdated.ValidateStored(); err != nil {
		return zero, err
	}
	if canonUpdated.EvidenceDigest != curEnv.Payload.EvidenceDigest {
		return zero, errors.New("verify evidence ref unexpectedly changed evidenceDigest")
	}

	effectiveAt := req.EffectiveAt
	if effectiveAt == "" {
		effectiveAt = curEnv.EffectiveAt
	}
	actorEntityID := req.ActorEntityID
	if actorEntityID == "" {
		actorEntityID = req.VerifiedByEntityID
	}
	sourceDocID := req.SourceDocID
	if sourceDocID == "" {
		sourceDocID = curEnv.SourceDocID
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[EvidenceRef]{
		SchemaVersion: EvidenceRefSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   effectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: actorEntityID,
		SourceDocID:   sourceDocID,
		ProposalID:    req.ProposalID,
		Payload:       canonUpdated,
	}
	currentBytes, payloadRaw, err := encodeEvidenceRefCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  evidenceRefCollection,
		RevisionCollection: evidenceRefRevisionCollection,
		EntityParts:        []string{req.ID},
		CurrentValue:       currentBytes,
		SchemaVersion:      EvidenceRefSchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        effectiveAt,
		RecordedAt:         now,
		ActorEntityID:      actorEntityID,
		SourceDocID:        sourceDocID,
		ProposalID:         req.ProposalID,
		Payload:            payloadRaw,
	}); err != nil {
		return zero, err
	}
	return env, nil
}

// VerifyEvidenceRef records an explicit human verify or reject decision against
// an active EvidenceRef at expectedRevision using an active C1 HouseholdEntity,
// preserving tamper-evident DocumentSHA256 and EvidenceDigest while appending
// immutable v1/evidencerefrev history.
func (h *Household) VerifyEvidenceRef(ctx context.Context, req VerifyEvidenceRefRequest) (VersionedEnvelope[EvidenceRef], error) {
	var zero VersionedEnvelope[EvidenceRef]
	if err := req.Validate(); err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[EvidenceRef], error) {
		return verifyEvidenceRefTx(tx, time.Now().UTC(), req)
	})
}
