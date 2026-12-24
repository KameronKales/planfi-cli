package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

type dispatchedProposalOp struct {
	diff      ChangeProposalOperationDiff
	committed CommittedProposalRevision
}

type proposalDispatchMeta struct {
	index         int
	op            ChangeProposalOperation
	effectiveAt   string
	actorEntityID string
	sourceDocID   string
	proposalID    string
}

func cloneAuditLogTargetRef(ref AuditLogTargetRef) AuditLogTargetRef {
	return AuditLogTargetRef{
		Domain:   ref.Domain,
		KeyParts: slices.Clone(ref.KeyParts),
	}
}

func dispatchSaveProposalOp[T any](
	tx household.Writer,
	meta proposalDispatchMeta,
	readBefore func(household.Reader) (int64, VersionedEnvelope[T], error),
	checkTargetMatch func(T, string) error,
	save func(household.Writer, T) (VersionedEnvelope[T], error),
) (dispatchedProposalOp, error) {
	var zero dispatchedProposalOp
	if len(meta.op.TargetRef.KeyParts) != 1 {
		return zero, contractjson.At("targetRef", contractjson.At("keyParts", errors.New("expected exactly 1 keyPart")))
	}
	keyPart := meta.op.TargetRef.KeyParts[0]

	var (
		beforeExists bool
		beforeRev    Revision
		beforeRaw    json.RawMessage
	)
	if _, curEnv, err := readBefore(tx); err == nil {
		raw, marshalErr := json.Marshal(curEnv.Payload)
		if marshalErr != nil {
			return zero, marshalErr
		}
		beforeExists = true
		beforeRev = curEnv.Revision
		beforeRaw = raw
	} else if !errors.Is(err, ErrNotFound) {
		return zero, err
	}

	var payload T
	if err := json.Unmarshal(meta.op.Payload, &payload); err != nil {
		return zero, contractjson.At("payload", err)
	}
	if checkTargetMatch != nil {
		if err := checkTargetMatch(payload, keyPart); err != nil {
			return zero, err
		}
	}

	afterEnv, err := save(tx, payload)
	if err != nil {
		return zero, err
	}

	afterRaw, err := json.Marshal(afterEnv.Payload)
	if err != nil {
		return zero, err
	}
	fieldChanges, err := computeCanonicalFieldChanges(beforeRaw, afterRaw)
	if err != nil {
		return zero, err
	}

	action := ChangeProposalActionCreate
	if beforeExists {
		if len(fieldChanges) == 0 {
			action = ChangeProposalActionNoop
		} else {
			action = ChangeProposalActionUpdate
		}
	}

	return dispatchedProposalOp{
		diff: ChangeProposalOperationDiff{
			Index:            meta.index,
			Op:               meta.op.Op,
			TargetRef:        cloneAuditLogTargetRef(meta.op.TargetRef),
			Action:           action,
			CurrentRevision:  beforeRev,
			ExpectedRevision: meta.op.ExpectedRevision,
			EffectiveAt:      meta.effectiveAt,
			FieldChanges:     fieldChanges,
		},
		committed: CommittedProposalRevision{
			Index:       meta.index,
			Op:          meta.op.Op,
			TargetRef:   cloneAuditLogTargetRef(meta.op.TargetRef),
			Revision:    afterEnv.Revision,
			Status:      afterEnv.Status,
			EffectiveAt: afterEnv.EffectiveAt,
			RecordedAt:  afterEnv.RecordedAt,
		},
	}, nil
}

func dispatchArchiveProposalOp[T any](
	tx household.Writer,
	meta proposalDispatchMeta,
	readBefore func(household.Reader) (int64, VersionedEnvelope[T], error),
	archive func(household.Writer) (VersionedEnvelope[T], error),
) (dispatchedProposalOp, error) {
	var zero dispatchedProposalOp
	if len(meta.op.TargetRef.KeyParts) != 1 {
		return zero, contractjson.At("targetRef", contractjson.At("keyParts", errors.New("expected exactly 1 keyPart")))
	}

	var (
		beforeRev Revision
		beforeRaw json.RawMessage
	)
	if _, curEnv, err := readBefore(tx); err == nil {
		raw, marshalErr := json.Marshal(curEnv.Payload)
		if marshalErr != nil {
			return zero, marshalErr
		}
		beforeRev = curEnv.Revision
		beforeRaw = raw
	} else if !errors.Is(err, ErrNotFound) {
		return zero, err
	}

	afterEnv, err := archive(tx)
	if err != nil {
		return zero, err
	}

	fieldChanges, err := computeCanonicalFieldChanges(beforeRaw, nil)
	if err != nil {
		return zero, err
	}

	return dispatchedProposalOp{
		diff: ChangeProposalOperationDiff{
			Index:            meta.index,
			Op:               meta.op.Op,
			TargetRef:        cloneAuditLogTargetRef(meta.op.TargetRef),
			Action:           ChangeProposalActionArchive,
			CurrentRevision:  beforeRev,
			ExpectedRevision: meta.op.ExpectedRevision,
			EffectiveAt:      meta.effectiveAt,
			FieldChanges:     fieldChanges,
		},
		committed: CommittedProposalRevision{
			Index:       meta.index,
			Op:          meta.op.Op,
			TargetRef:   cloneAuditLogTargetRef(meta.op.TargetRef),
			Revision:    afterEnv.Revision,
			Status:      afterEnv.Status,
			EffectiveAt: afterEnv.EffectiveAt,
			RecordedAt:  afterEnv.RecordedAt,
		},
	}, nil
}

func checkProposalPayloadIDMatch(payloadID, keyPart string) error {
	if payloadID != keyPart {
		return contractjson.At("payload", contractjson.At("id", fmt.Errorf("payload id %q must match targetRef keyPart %q", payloadID, keyPart)))
	}
	return nil
}

// dispatchChangeProposalOpTx executes one canonicalized ChangeProposalOperation
// across the 22 authoritative C1-C5 and C10 C0 save/archive verbs against tx
// (either an overlayReaderWriter during dry-run or a live write transaction
// during commit).
func dispatchChangeProposalOpTx(
	tx household.Writer,
	now time.Time,
	index int,
	op ChangeProposalOperation,
	defaultEffectiveAt string,
	actorEntityID string,
	sourceDocID string,
	proposalID string,
) (dispatchedProposalOp, error) {
	if tx == nil {
		return dispatchedProposalOp{}, contractjson.Invalid(errors.New("household writer is required"))
	}
	if len(op.TargetRef.KeyParts) != 1 {
		return dispatchedProposalOp{}, contractjson.At("targetRef", contractjson.At("keyParts", errors.New("expected exactly 1 keyPart")))
	}
	effectiveAt := op.EffectiveAt
	if effectiveAt == "" {
		effectiveAt = defaultEffectiveAt
	}
	meta := proposalDispatchMeta{
		index:         index,
		op:            op,
		effectiveAt:   effectiveAt,
		actorEntityID: actorEntityID,
		sourceDocID:   sourceDocID,
		proposalID:    proposalID,
	}
	keyPart := op.TargetRef.KeyParts[0]

	switch op.Op {
	case ChangeProposalOpSaveHouseholdEntity:
		return dispatchSaveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[HouseholdEntity], error) {
				return readActiveHouseholdEntity(r, keyPart)
			},
			func(p HouseholdEntity, kp string) error { return checkProposalPayloadIDMatch(p.ID, kp) },
			func(w household.Writer, p HouseholdEntity) (VersionedEnvelope[HouseholdEntity], error) {
				return saveHouseholdEntityTx(w, now, SaveHouseholdEntityRequest{
					Payload:          p,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpArchiveHouseholdEntity:
		return dispatchArchiveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[HouseholdEntity], error) {
				return readActiveHouseholdEntity(r, keyPart)
			},
			func(w household.Writer) (VersionedEnvelope[HouseholdEntity], error) {
				return archiveHouseholdEntityTx(w, now, ArchiveHouseholdEntityRequest{
					ID:               keyPart,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpSaveEstateInstrument:
		return dispatchSaveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[EstateInstrument], error) {
				return readActiveEstateInstrument(r, keyPart)
			},
			func(p EstateInstrument, kp string) error { return checkProposalPayloadIDMatch(p.ID, kp) },
			func(w household.Writer, p EstateInstrument) (VersionedEnvelope[EstateInstrument], error) {
				return saveEstateInstrumentTx(w, now, SaveEstateInstrumentRequest{
					Payload:          p,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpArchiveEstateInstrument:
		return dispatchArchiveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[EstateInstrument], error) {
				return readActiveEstateInstrument(r, keyPart)
			},
			func(w household.Writer) (VersionedEnvelope[EstateInstrument], error) {
				return archiveEstateInstrumentTx(w, now, ArchiveEstateInstrumentRequest{
					ID:               keyPart,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpSaveOwnershipEdge:
		assetRef, err := ParseAssetRef(keyPart)
		if err != nil {
			return dispatchedProposalOp{}, contractjson.At("targetRef", contractjson.At("keyParts", contractjson.At("0", err)))
		}
		return dispatchSaveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[OwnershipEdge], error) {
				return readActiveOwnershipEdge(r, assetRef)
			},
			func(p OwnershipEdge, kp string) error {
				canonRef, parseErr := ParseAssetRef(string(p.AssetRef))
				if parseErr != nil {
					return contractjson.At("payload", contractjson.At("assetRef", parseErr))
				}
				if string(p.AssetRef) != kp || string(canonRef) != kp {
					return contractjson.At("payload", contractjson.At("assetRef", fmt.Errorf("payload assetRef %q must match targetRef keyPart %q", p.AssetRef, kp)))
				}
				return nil
			},
			func(w household.Writer, p OwnershipEdge) (VersionedEnvelope[OwnershipEdge], error) {
				return saveOwnershipEdgeTx(w, now, SaveOwnershipEdgeRequest{
					Payload:          p,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpArchiveOwnershipEdge:
		assetRef, err := ParseAssetRef(keyPart)
		if err != nil {
			return dispatchedProposalOp{}, contractjson.At("targetRef", contractjson.At("keyParts", contractjson.At("0", err)))
		}
		return dispatchArchiveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[OwnershipEdge], error) {
				return readActiveOwnershipEdge(r, assetRef)
			},
			func(w household.Writer) (VersionedEnvelope[OwnershipEdge], error) {
				return archiveOwnershipEdgeTx(w, now, ArchiveOwnershipEdgeRequest{
					AssetRef:         assetRef,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpSaveDocumentRef:
		return dispatchSaveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[DocumentRef], error) {
				return readActiveDocumentRef(r, keyPart)
			},
			func(p DocumentRef, kp string) error { return checkProposalPayloadIDMatch(p.ID, kp) },
			func(w household.Writer, p DocumentRef) (VersionedEnvelope[DocumentRef], error) {
				return saveDocumentRefTx(w, now, SaveDocumentRefRequest{
					Payload:          p,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpArchiveDocumentRef:
		return dispatchArchiveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[DocumentRef], error) {
				return readActiveDocumentRef(r, keyPart)
			},
			func(w household.Writer) (VersionedEnvelope[DocumentRef], error) {
				return archiveDocumentRefTx(w, now, ArchiveDocumentRefRequest{
					ID:               keyPart,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpSaveAdvisorContact:
		return dispatchSaveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[AdvisorContact], error) {
				return readActiveAdvisorContact(r, keyPart)
			},
			func(p AdvisorContact, kp string) error { return checkProposalPayloadIDMatch(p.ID, kp) },
			func(w household.Writer, p AdvisorContact) (VersionedEnvelope[AdvisorContact], error) {
				return saveAdvisorContactTx(w, now, SaveAdvisorContactRequest{
					Payload:          p,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpArchiveAdvisorContact:
		return dispatchArchiveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[AdvisorContact], error) {
				return readActiveAdvisorContact(r, keyPart)
			},
			func(w household.Writer) (VersionedEnvelope[AdvisorContact], error) {
				return archiveAdvisorContactTx(w, now, ArchiveAdvisorContactRequest{
					ID:               keyPart,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpSaveOtherAsset:
		return dispatchSaveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[OtherAsset], error) {
				return readActiveOtherAsset(r, keyPart)
			},
			func(p OtherAsset, kp string) error { return checkProposalPayloadIDMatch(p.ID, kp) },
			func(w household.Writer, p OtherAsset) (VersionedEnvelope[OtherAsset], error) {
				return saveOtherAssetTx(w, now, SaveOtherAssetRequest{
					Payload:          p,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpArchiveOtherAsset:
		return dispatchArchiveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[OtherAsset], error) {
				return readActiveOtherAsset(r, keyPart)
			},
			func(w household.Writer) (VersionedEnvelope[OtherAsset], error) {
				return archiveOtherAssetTx(w, now, ArchiveOtherAssetRequest{
					ID:               keyPart,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpSaveInsurancePolicy:
		return dispatchSaveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[InsurancePolicy], error) {
				return readActiveInsurancePolicy(r, keyPart)
			},
			func(p InsurancePolicy, kp string) error { return checkProposalPayloadIDMatch(p.ID, kp) },
			func(w household.Writer, p InsurancePolicy) (VersionedEnvelope[InsurancePolicy], error) {
				return saveInsurancePolicyTx(w, now, SaveInsurancePolicyRequest{
					Payload:          p,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpArchiveInsurancePolicy:
		return dispatchArchiveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[InsurancePolicy], error) {
				return readActiveInsurancePolicy(r, keyPart)
			},
			func(w household.Writer) (VersionedEnvelope[InsurancePolicy], error) {
				return archiveInsurancePolicyTx(w, now, ArchiveInsurancePolicyRequest{
					ID:               keyPart,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpSaveHouseholdMandate:
		return dispatchSaveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[HouseholdMandate], error) {
				return readActiveHouseholdMandate(r)
			},
			func(_ HouseholdMandate, kp string) error {
				if kp != HouseholdMandateDefaultID {
					return contractjson.At("targetRef", contractjson.At("keyParts", contractjson.At("0", fmt.Errorf("household-mandate keyPart must be %q", HouseholdMandateDefaultID))))
				}
				return nil
			},
			func(w household.Writer, p HouseholdMandate) (VersionedEnvelope[HouseholdMandate], error) {
				return saveHouseholdMandateTx(w, now, SaveHouseholdMandateRequest{
					Payload:          p,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpArchiveHouseholdMandate:
		return dispatchArchiveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[HouseholdMandate], error) {
				return readActiveHouseholdMandate(r)
			},
			func(w household.Writer) (VersionedEnvelope[HouseholdMandate], error) {
				return archiveHouseholdMandateTx(w, now, ArchiveHouseholdMandateRequest{
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpSaveHouseholdGoal:
		return dispatchSaveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[HouseholdGoal], error) {
				return readActiveHouseholdGoal(r, keyPart)
			},
			func(p HouseholdGoal, kp string) error { return checkProposalPayloadIDMatch(p.ID, kp) },
			func(w household.Writer, p HouseholdGoal) (VersionedEnvelope[HouseholdGoal], error) {
				return saveHouseholdGoalTx(w, now, SaveHouseholdGoalRequest{
					Payload:          p,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpArchiveHouseholdGoal:
		return dispatchArchiveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[HouseholdGoal], error) {
				return readActiveHouseholdGoal(r, keyPart)
			},
			func(w household.Writer) (VersionedEnvelope[HouseholdGoal], error) {
				return archiveHouseholdGoalTx(w, now, ArchiveHouseholdGoalRequest{
					ID:               keyPart,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpSaveLifeEvent:
		return dispatchSaveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[HouseholdLifeEvent], error) {
				return readActiveLifeEvent(r, keyPart)
			},
			func(p HouseholdLifeEvent, kp string) error { return checkProposalPayloadIDMatch(p.ID, kp) },
			func(w household.Writer, p HouseholdLifeEvent) (VersionedEnvelope[HouseholdLifeEvent], error) {
				return saveLifeEventTx(w, now, SaveLifeEventRequest{
					Payload:          p,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpArchiveLifeEvent:
		return dispatchArchiveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[HouseholdLifeEvent], error) {
				return readActiveLifeEvent(r, keyPart)
			},
			func(w household.Writer) (VersionedEnvelope[HouseholdLifeEvent], error) {
				return archiveLifeEventTx(w, now, ArchiveLifeEventRequest{
					ID:               keyPart,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpSaveBaselinePlan:
		return dispatchSaveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[BaselineFinancialPlan], error) {
				return readActiveBaselinePlan(r, keyPart)
			},
			func(p BaselineFinancialPlan, kp string) error { return checkProposalPayloadIDMatch(p.ID, kp) },
			func(w household.Writer, p BaselineFinancialPlan) (VersionedEnvelope[BaselineFinancialPlan], error) {
				return saveBaselinePlanTx(w, now, SaveBaselinePlanRequest{
					Payload:          p,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	case ChangeProposalOpArchiveBaselinePlan:
		return dispatchArchiveProposalOp(
			tx, meta,
			func(r household.Reader) (int64, VersionedEnvelope[BaselineFinancialPlan], error) {
				return readActiveBaselinePlan(r, keyPart)
			},
			func(w household.Writer) (VersionedEnvelope[BaselineFinancialPlan], error) {
				return archiveBaselinePlanTx(w, now, ArchiveBaselinePlanRequest{
					ID:               keyPart,
					EffectiveAt:      effectiveAt,
					ExpectedRevision: op.ExpectedRevision,
					ActorEntityID:    actorEntityID,
					SourceDocID:      sourceDocID,
					ProposalID:       proposalID,
				})
			},
		)

	default:
		return dispatchedProposalOp{}, contractjson.At("op", fmt.Errorf("unsupported change proposal operation %q", op.Op))
	}
}

func isFatalProposalTxError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrUnsupportedSchemaVersion) {
		return true
	}
	if errors.Is(err, ErrInvalidInput) ||
		errors.Is(err, ErrRevisionConflict) ||
		errors.Is(err, ErrAlreadyExists) ||
		errors.Is(err, ErrNotFound) {
		return false
	}
	return true
}

func wrapProposalOpError(index int, opName string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrRevisionConflict) ||
		errors.Is(err, ErrAlreadyExists) ||
		errors.Is(err, ErrNotFound) ||
		errors.Is(err, ErrUnsupportedSchemaVersion) {
		return fmt.Errorf("operations[%d] (%s): %w", index, opName, err)
	}
	if errors.Is(err, ErrInvalidInput) {
		return contractjson.At("operations", contractjson.At(strconv.Itoa(index), err))
	}
	return fmt.Errorf("operations[%d] (%s): %w", index, opName, err)
}

func proposalValidationErrorFromOpErr(index int, err error) ChangeProposalValidationError {
	opIdx := index
	prefix := fmt.Sprintf("/operations/%d", index)
	var code, pointer string
	switch {
	case errors.Is(err, ErrRevisionConflict):
		code = "revision_conflict"
		pointer = prefix + "/expectedRevision"
	case errors.Is(err, ErrAlreadyExists):
		code = "already_exists"
		pointer = prefix + "/targetRef"
	case errors.Is(err, ErrNotFound):
		code = "not_found"
		pointer = prefix + "/targetRef"
	case errors.Is(err, ErrUnsupportedSchemaVersion):
		code = "unsupported_schema_version"
		pointer = prefix + "/targetRef"
	default:
		code = "invalid_input"
		if inner, ok := contractjson.Pointer(err); ok {
			pointer = prefix + inner
		} else {
			pointer = prefix
		}
	}
	return ChangeProposalValidationError{
		OperationIndex: &opIdx,
		Pointer:        pointer,
		Code:           code,
		Message:        sanitizeProposalValidationMessage(err.Error()),
	}
}

func sanitizeProposalValidationMessage(msg string) string {
	var b strings.Builder
	b.Grow(len(msg))
	for _, r := range msg {
		if unicode.IsControl(r) {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	clean := strings.TrimSpace(b.String())
	if clean == "" {
		return "validation failed"
	}
	if len(clean) > ChangeProposalMaxSummaryBytes {
		// Trim to a UTF-8 rune boundary within ChangeProposalMaxSummaryBytes.
		cut := ChangeProposalMaxSummaryBytes
		for cut > 0 && (clean[cut]&0xC0) == 0x80 {
			cut--
		}
		clean = strings.TrimSpace(clean[:cut])
		if clean == "" {
			return "validation failed"
		}
	}
	if ValidateNoSecretMaterial("message", clean) != nil {
		return "validation failed (message redacted)"
	}
	return clean
}
