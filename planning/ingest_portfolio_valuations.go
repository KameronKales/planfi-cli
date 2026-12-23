package planning

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

func evaluateNormalizedAccountValuations(
	ctx context.Context,
	tx household.Reader,
	sourceEnv VersionedEnvelope[DataSource],
	req IngestNormalizedBatchRequest,
	conflictPolicy IngestConflictPolicy,
	importedAt string,
	seenBatchIDs map[sourceDomainExternalKey]struct{},
	eval *ingestBatchEvaluation,
) error {
	sourceID := sourceEnv.Payload.ID
	for i, item := range req.AccountValuations {
		if err := ctx.Err(); err != nil {
			return err
		}
		canonRefTarget, err := ParseSourceTargetRef(string(item.TargetRef))
		if err != nil {
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		targetKind, targetID, err := canonRefTarget.Split()
		if err != nil {
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		auth, err := resolveAccountValuationAuthority(sourceEnv, targetKind, item)
		if err != nil {
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
		}

		var (
			acctState      *ingestAccountSimState
			otherState     *ingestOtherAssetSimState
			currentAsOf    string
			currentKnown   bool
			currentBalance USD
			currentCanon   string
		)

		switch targetKind {
		case SourceTargetAccount:
			if err := checkNativeDestination(tx, targetID); err != nil {
				return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
			}
			acctState, err = eval.loadAccountSim(tx, targetID)
			if err != nil {
				return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
			}
			if acctState.current.Account.Archived {
				return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef",
					fmt.Errorf("investment account %q is archived and cannot accept valuations", targetID))))
			}
			currentAsOf = acctState.current.Account.AsOf
			currentBalance, currentKnown = acctState.current.Account.Balance.Value()
			currentCanon = "investment-valuation:" + targetID + "/" + acctState.current.Revision.String()

		case SourceTargetOther:
			if len(item.Holdings) > 0 {
				return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("holdings",
					errors.New("holdings are not supported for other:* asset valuations"))))
			}
			if item.Balance.Cents() > OtherAssetMaxAmountCents {
				return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("balance",
					errors.New("balance exceeds maximum supported other-asset valuation of $1,000,000,000.00"))))
			}
			otherState, err = eval.loadOtherAssetSim(tx, targetID)
			if err != nil {
				return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
			}
			currentAsOf = otherState.env.Payload.ValuedAsOf
			if otherState.env.Payload.ValuationUSD != nil {
				currentKnown = true
				currentBalance = *otherState.env.Payload.ValuationUSD
			}
			currentCanon = "other-asset:" + targetID + "/" + otherState.env.Revision.String()

		default:
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef",
				errors.New("targetRef must be an account:<id> or other:<id> reference"))))
		}

		recID, err := FormatSourceRecordID(sourceID, auth.Domain, item.ExternalRecordID)
		if err != nil {
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
		}
		prov := accountValuationFieldProvenance(item, auth, req.SourceDocID)

		dupKey := sourceDomainExternalKey{sourceID: sourceID, domain: auth.Domain, externalID: item.ExternalRecordID}
		if _, dup := seenBatchIDs[dupKey]; dup {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:         IngestItemTypeAccountValuation,
				Domain:           auth.Domain,
				TargetRef:        auth.TargetRef,
				ExternalRecordID: item.ExternalRecordID,
				Status:           IngestItemStatusConflict,
				SourceRecordID:   recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictDuplicateExternalIDBatch,
					FieldPath:             "/externalRecordId",
					ExistingSourceID:      sourceID,
					ExistingAuthorityRank: auth.AuthorityRank,
					ExistingValue:         item.ExternalRecordID,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.ExternalRecordID,
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Deduplicate externalRecordId values within a single ingest-normalized-batch request.",
				},
				FieldProvenance: prov,
			})
			continue
		}
		seenBatchIDs[dupKey] = struct{}{}

		digest, err := accountValuationPayloadDigest(item)
		if err != nil {
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
		}

		// Same-source externalRecordId idempotency / mutation guard.
		if existing, exists := eval.overlay.get(recID); exists {
			if existing.LifecycleState == SourceRecordStatePosted && existing.PayloadDigest == digest && existing.TargetRef == auth.TargetRef {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeAccountValuation,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusDuplicate,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: existing.CanonicalRecordRef,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}
			if existing.LifecycleState != SourceRecordStateSuperseded || existing.PayloadDigest != digest || existing.TargetRef != auth.TargetRef {
				fieldPath := "/payload"
				existingVal := existing.PayloadDigest
				incomingVal := digest
				if existing.TargetRef != auth.TargetRef {
					fieldPath = "/targetRef"
					existingVal = string(existing.TargetRef)
					incomingVal = string(auth.TargetRef)
				} else if existing.Amount != nil && existing.Amount.Cents() != item.Balance.Cents() {
					fieldPath = "/balance"
					existingVal = existing.Amount.String()
					incomingVal = item.Balance.String()
				} else if existing.EffectiveDate != item.EffectiveDate {
					fieldPath = "/effectiveDate"
					existingVal = existing.EffectiveDate
					incomingVal = item.EffectiveDate
				}
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeAccountValuation,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     existing.LifecycleState,
					CanonicalRecordRef: existing.CanonicalRecordRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictMutatedPostedRecord,
						FieldPath:             fieldPath,
						ExistingSourceID:      existing.SourceID,
						ExistingAuthorityRank: existing.AuthorityRank,
						ExistingValue:         existingVal,
						ExistingObservedAt:    existing.ObservedAt,
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         incomingVal,
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Posted account valuation externalRecordId is immutable; use a new externalRecordId or supersede with a higher-authority source.",
					},
					FieldProvenance: prov,
				})
				continue
			}
		}

		// Out-of-order guard: older effectiveDate never regresses current balance (Financial Case 3c).
		if currentAsOf != "" && item.EffectiveDate < currentAsOf {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeAccountValuation,
				Domain:             auth.Domain,
				TargetRef:          auth.TargetRef,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusIgnoredStaleObservation,
				CanonicalRecordRef: currentCanon,
				SourceRecordID:     recID,
				FieldProvenance:    prov,
			})
			continue
		}

		// Preserve explicit $0.00 by always allocating a non-nil *USD.
		amt := USDFromCents(item.Balance.Cents())

		applyValuationWrite := func() (string, error) {
			if targetKind == SourceTargetAccount {
				nextAcct := cloneInvestmentAccountDetail(acctState.current).Account
				nextAcct.AsOf = item.EffectiveDate
				nextAcct.Balance = KnownBalance(amt)
				if len(item.Holdings) > 0 {
					nextAcct.Holdings = cloneInvestmentHoldings(item.Holdings)
				}
				nextRev := nextCounterRevision(acctState.current.Revision)
				nextDetail, err := investmentDetail(nextAcct, nextRev)
				if err != nil {
					return "", err
				}
				if acctState.current.Account.Kind == "hsa" {
					if err := validateHSAAccountUpdateReceipts(tx, nextDetail.Account); err != nil {
						return "", err
					}
				}
				nextDetail = cloneInvestmentAccountDetail(nextDetail)
				baseRev := acctState.current.Revision
				acctState.current = nextDetail
				acctState.history = append(acctState.history, nextDetail)
				eval.plannedAccountWrites = append(eval.plannedAccountWrites, plannedInvestmentAccountWrite{
					detail:       nextDetail,
					baseRevision: baseRev,
				})
				return "investment-valuation:" + targetID + "/" + nextDetail.Revision.String(), nil
			}

			nextOther := cloneNormalizedOtherAsset(otherState.env.Payload)
			valCopy := USDFromCents(amt.Cents())
			nextOther.ValuationUSD = &valCopy
			nextOther.ValuedAsOf = item.EffectiveDate
			effectiveAt := req.EffectiveAt
			if effectiveAt == "" {
				effectiveAt = item.EffectiveDate
			}
			saveReq := SaveOtherAssetRequest{
				ExpectedRevision: otherState.env.Revision,
				EffectiveAt:      effectiveAt,
				ActorEntityID:    req.ActorEntityID,
				SourceDocID:      req.SourceDocID,
				ProposalID:       req.ProposalID,
				Payload:          nextOther,
			}
			canonReq, err := saveReq.Canonical()
			if err != nil {
				return "", err
			}
			if err := resolveOtherAssetDocumentRefs(tx, nextOther.DocumentRefIDs); err != nil {
				return "", err
			}
			nextRev := otherState.rev + 1
			otherState.rev = nextRev
			otherState.env.Revision = RevisionFromInt64(nextRev)
			otherState.env.Payload = cloneNormalizedOtherAsset(canonReq.Payload)
			otherState.env.EffectiveAt = canonReq.EffectiveAt
			eval.plannedOtherAssetWrites = append(eval.plannedOtherAssetWrites, saveReq)
			return "other-asset:" + targetID + "/" + RevisionFromInt64(nextRev).String(), nil
		}

		// Same-date corroboration vs authority conflict / supersession.
		existingPosted := eval.overlay.postedValuationRecordsForTargetDate(auth.TargetRef, item.EffectiveDate)
		if len(existingPosted) > 0 {
			best := existingPosted[0]
			sameBalance := best.Amount != nil && best.Amount.Cents() == item.Balance.Cents()
			holdingsMismatch := false
			if sameBalance && targetKind == SourceTargetAccount && len(item.Holdings) > 0 && len(acctState.current.Account.Holdings) > 0 {
				probeAcct := acctState.current.Account
				probeAcct.AsOf = item.EffectiveDate
				probeAcct.Balance = KnownBalance(amt)
				probeAcct.Holdings = cloneInvestmentHoldings(item.Holdings)
				probeDetail, err := investmentDetail(probeAcct, nextCounterRevision(acctState.current.Revision))
				if err != nil {
					return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
				}
				if !reflect.DeepEqual(probeDetail.Account.Holdings, acctState.current.Account.Holdings) {
					holdingsMismatch = true
				}
			}

			if sameBalance && !holdingsMismatch {
				if targetKind == SourceTargetAccount && len(item.Holdings) > 0 && len(acctState.current.Account.Holdings) == 0 {
					nextRef, err := applyValuationWrite()
					if err != nil {
						return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
					}
					rec := SourceRecord{
						ID:                 recID,
						SourceID:           sourceID,
						ExternalRecordID:   item.ExternalRecordID,
						TargetRef:          auth.TargetRef,
						Domain:             auth.Domain,
						LifecycleState:     SourceRecordStatePosted,
						EffectiveDate:      item.EffectiveDate,
						ObservedAt:         item.ObservedAt,
						ImportedAt:         importedAt,
						SourceDocID:        req.SourceDocID,
						ValuationPolicy:    auth.ValuationPolicy,
						AuthorityRank:      auth.AuthorityRank,
						Amount:             &amt,
						CanonicalRecordRef: nextRef,
						PayloadDigest:      digest,
						FieldProvenance:    prov,
					}
					eval.overlay.stage(rec)
					eval.recordOutcome(IngestItemOutcome{
						ItemType:           IngestItemTypeAccountValuation,
						Domain:             auth.Domain,
						TargetRef:          auth.TargetRef,
						ExternalRecordID:   item.ExternalRecordID,
						Status:             IngestItemStatusApplied,
						LifecycleState:     SourceRecordStatePosted,
						CanonicalRecordRef: nextRef,
						SourceRecordID:     recID,
						FieldProvenance:    prov,
					})
					continue
				}
				rec := SourceRecord{
					ID:                 recID,
					SourceID:           sourceID,
					ExternalRecordID:   item.ExternalRecordID,
					TargetRef:          auth.TargetRef,
					Domain:             auth.Domain,
					LifecycleState:     SourceRecordStatePosted,
					EffectiveDate:      item.EffectiveDate,
					ObservedAt:         item.ObservedAt,
					ImportedAt:         importedAt,
					SourceDocID:        req.SourceDocID,
					ValuationPolicy:    auth.ValuationPolicy,
					AuthorityRank:      auth.AuthorityRank,
					Amount:             &amt,
					CanonicalRecordRef: currentCanon,
					PayloadDigest:      digest,
					FieldProvenance:    prov,
				}
				eval.overlay.stage(rec)
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeAccountValuation,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusCorroborated,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: currentCanon,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}

			fieldPath := "/balance"
			existingVal := ""
			incomingVal := item.Balance.String()
			if best.Amount != nil {
				existingVal = best.Amount.String()
			}
			if holdingsMismatch {
				fieldPath = "/holdings"
				existingVal = fmt.Sprintf("%d holdings", len(acctState.current.Account.Holdings))
				incomingVal = fmt.Sprintf("%d holdings", len(item.Holdings))
			}

			// Higher-authority incoming source (strictly lower authorityRank).
			if auth.AuthorityRank < best.AuthorityRank {
				if conflictPolicy == IngestConflictPolicyAuthoritativeSupersedes {
					for _, lower := range existingPosted {
						sup := lower
						sup.LifecycleState = SourceRecordStateSuperseded
						sup.ImportedAt = importedAt
						eval.overlay.stage(sup)
					}
					nextRef, err := applyValuationWrite()
					if err != nil {
						return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
					}
					rec := SourceRecord{
						ID:                 recID,
						SourceID:           sourceID,
						ExternalRecordID:   item.ExternalRecordID,
						TargetRef:          auth.TargetRef,
						Domain:             auth.Domain,
						LifecycleState:     SourceRecordStatePosted,
						EffectiveDate:      item.EffectiveDate,
						ObservedAt:         item.ObservedAt,
						ImportedAt:         importedAt,
						SourceDocID:        req.SourceDocID,
						ValuationPolicy:    auth.ValuationPolicy,
						AuthorityRank:      auth.AuthorityRank,
						Amount:             &amt,
						CanonicalRecordRef: nextRef,
						PayloadDigest:      digest,
						FieldProvenance:    prov,
					}
					eval.overlay.stage(rec)
					eval.recordOutcome(IngestItemOutcome{
						ItemType:           IngestItemTypeAccountValuation,
						Domain:             auth.Domain,
						TargetRef:          auth.TargetRef,
						ExternalRecordID:   item.ExternalRecordID,
						Status:             IngestItemStatusApplied,
						LifecycleState:     SourceRecordStatePosted,
						CanonicalRecordRef: nextRef,
						SourceRecordID:     recID,
						FieldProvenance:    prov,
					})
					continue
				}

				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeAccountValuation,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: currentCanon,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictAuthorityOverrideReq,
						FieldPath:             fieldPath,
						ExistingSourceID:      best.SourceID,
						ExistingAuthorityRank: best.AuthorityRank,
						ExistingValue:         existingVal,
						ExistingObservedAt:    best.ObservedAt,
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         incomingVal,
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Higher-authority source disagrees with a persisted lower-authority valuation; retry with conflictPolicy=\"authoritative_supersedes\" to supersede.",
					},
					FieldProvenance: prov,
				})
				continue
			}

			// Lower authority or same source disagreeing on the same date (Financial Case 3a).
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeAccountValuation,
				Domain:             auth.Domain,
				TargetRef:          auth.TargetRef,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusConflict,
				LifecycleState:     SourceRecordStatePosted,
				CanonicalRecordRef: currentCanon,
				SourceRecordID:     recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictAuthorityConflict,
					FieldPath:             fieldPath,
					ExistingSourceID:      best.SourceID,
					ExistingAuthorityRank: best.AuthorityRank,
					ExistingValue:         existingVal,
					ExistingObservedAt:    best.ObservedAt,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         incomingVal,
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Lower-authority source cannot overwrite an existing authoritative account valuation; reconcile the authoritative source first.",
				},
				FieldProvenance: prov,
			})
			continue
		}

		// No SourceRecord yet on this date, check existing canonical valuation on the exact same date.
		if currentKnown && currentAsOf == item.EffectiveDate {
			if currentBalance.Cents() != item.Balance.Cents() {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeAccountValuation,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: currentCanon,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictAuthorityConflict,
						FieldPath:             "/balance",
						ExistingValue:         currentBalance.String(),
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         item.Balance.String(),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Incoming valuation disagrees with an existing canonical valuation recorded for the same effectiveDate.",
					},
					FieldProvenance: prov,
				})
				continue
			}

			holdingsMismatch := false
			if targetKind == SourceTargetAccount && len(item.Holdings) > 0 && len(acctState.current.Account.Holdings) > 0 {
				probeAcct := acctState.current.Account
				probeAcct.AsOf = item.EffectiveDate
				probeAcct.Balance = KnownBalance(amt)
				probeAcct.Holdings = cloneInvestmentHoldings(item.Holdings)
				probeDetail, err := investmentDetail(probeAcct, nextCounterRevision(acctState.current.Revision))
				if err != nil {
					return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
				}
				if !reflect.DeepEqual(probeDetail.Account.Holdings, acctState.current.Account.Holdings) {
					holdingsMismatch = true
				}
			}
			if holdingsMismatch {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeAccountValuation,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: currentCanon,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictAuthorityConflict,
						FieldPath:             "/holdings",
						ExistingValue:         fmt.Sprintf("%d holdings", len(acctState.current.Account.Holdings)),
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         fmt.Sprintf("%d holdings", len(item.Holdings)),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Incoming holdings disagree with existing canonical holdings recorded for the same effectiveDate.",
					},
					FieldProvenance: prov,
				})
				continue
			}

			if targetKind != SourceTargetAccount || len(item.Holdings) == 0 || len(acctState.current.Account.Holdings) > 0 {
				rec := SourceRecord{
					ID:                 recID,
					SourceID:           sourceID,
					ExternalRecordID:   item.ExternalRecordID,
					TargetRef:          auth.TargetRef,
					Domain:             auth.Domain,
					LifecycleState:     SourceRecordStatePosted,
					EffectiveDate:      item.EffectiveDate,
					ObservedAt:         item.ObservedAt,
					ImportedAt:         importedAt,
					SourceDocID:        req.SourceDocID,
					ValuationPolicy:    auth.ValuationPolicy,
					AuthorityRank:      auth.AuthorityRank,
					Amount:             &amt,
					CanonicalRecordRef: currentCanon,
					PayloadDigest:      digest,
					FieldProvenance:    prov,
				}
				eval.overlay.stage(rec)
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeAccountValuation,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusCorroborated,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: currentCanon,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}
		}

		// Fresh newer (or initial) valuation (including explicit $0.00).
		nextRef, err := applyValuationWrite()
		if err != nil {
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
		}
		rec := SourceRecord{
			ID:                 recID,
			SourceID:           sourceID,
			ExternalRecordID:   item.ExternalRecordID,
			TargetRef:          auth.TargetRef,
			Domain:             auth.Domain,
			LifecycleState:     SourceRecordStatePosted,
			EffectiveDate:      item.EffectiveDate,
			ObservedAt:         item.ObservedAt,
			ImportedAt:         importedAt,
			SourceDocID:        req.SourceDocID,
			ValuationPolicy:    auth.ValuationPolicy,
			AuthorityRank:      auth.AuthorityRank,
			Amount:             &amt,
			CanonicalRecordRef: nextRef,
			PayloadDigest:      digest,
			FieldProvenance:    prov,
		}
		eval.overlay.stage(rec)
		eval.recordOutcome(IngestItemOutcome{
			ItemType:           IngestItemTypeAccountValuation,
			Domain:             auth.Domain,
			TargetRef:          auth.TargetRef,
			ExternalRecordID:   item.ExternalRecordID,
			Status:             IngestItemStatusApplied,
			LifecycleState:     SourceRecordStatePosted,
			CanonicalRecordRef: nextRef,
			SourceRecordID:     recID,
			FieldProvenance:    prov,
		})
	}
	return nil
}

func evaluateNormalizedQuotes(
	ctx context.Context,
	tx household.Reader,
	sourceEnv VersionedEnvelope[DataSource],
	req IngestNormalizedBatchRequest,
	conflictPolicy IngestConflictPolicy,
	importedAt string,
	seenBatchIDs map[sourceDomainExternalKey]struct{},
	eval *ingestBatchEvaluation,
) error {
	sourceID := sourceEnv.Payload.ID
	for i, item := range req.Quotes {
		if err := ctx.Err(); err != nil {
			return err
		}
		auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainPrices, "")
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), err))
		}
		symbol, err := quotes.NormalizeSymbol(item.Symbol)
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), contractjson.At("symbol", err)))
		}
		priceFloat, err := planwire.ExactNumber(item.Price.String())
		if err != nil || priceFloat <= 0 {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), contractjson.At("price", errors.New("supply a positive USD price within engine precision"))))
		}
		asOfTime, err := storage.ValidateRecordedAt(item.AsOf)
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), contractjson.At("asOf", contractjson.Invalid(err))))
		}
		if asOfTime.UTC().Year() < 1 || asOfTime.UTC().Year() > 9999 {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), contractjson.At("asOf", errors.New("supply a market observation timestamp"))))
		}
		quoteRow, err := quotes.Validate(quotes.Quote{
			Symbol: symbol,
			Price:  priceFloat,
			AsOf:   asOfTime.UTC(),
			Source: sourceID,
		})
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), err))
		}
		canonPrice, err := ParseUnitPrice(strconv.FormatFloat(quoteRow.Price, 'f', -1, 64))
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), contractjson.At("price", err)))
		}
		asOfStamp := quoteRow.AsOf.UTC().Format("2006-01-02T15:04:05.000000000Z")
		effectiveDate := quoteRow.AsOf.UTC().Format("2006-01-02")
		canonRef := "quote:" + symbol + "/" + asOfStamp

		recID, err := FormatSourceRecordID(sourceID, DataSourceDomainPrices, item.ExternalRecordID)
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), err))
		}
		prov := quoteFieldProvenance(item, effectiveDate, auth, req.SourceDocID)

		dupKey := sourceDomainExternalKey{sourceID: sourceID, domain: DataSourceDomainPrices, externalID: item.ExternalRecordID}
		if _, dup := seenBatchIDs[dupKey]; dup {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:         IngestItemTypeQuote,
				Domain:           DataSourceDomainPrices,
				ExternalRecordID: item.ExternalRecordID,
				Status:           IngestItemStatusConflict,
				SourceRecordID:   recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictDuplicateExternalIDBatch,
					FieldPath:             "/externalRecordId",
					ExistingSourceID:      sourceID,
					ExistingAuthorityRank: auth.AuthorityRank,
					ExistingValue:         item.ExternalRecordID,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.ExternalRecordID,
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Deduplicate externalRecordId values within a single ingest-normalized-batch request.",
				},
				FieldProvenance: prov,
			})
			continue
		}
		seenBatchIDs[dupKey] = struct{}{}

		digest, err := quotePayloadDigest(symbol, canonPrice, asOfStamp)
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), err))
		}

		// Same-source externalRecordId idempotency / mutation guard.
		if existing, exists := eval.overlay.get(recID); exists {
			if existing.LifecycleState == SourceRecordStatePosted && existing.PayloadDigest == digest {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeQuote,
					Domain:             DataSourceDomainPrices,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusDuplicate,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: existing.CanonicalRecordRef,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}
			if existing.LifecycleState != SourceRecordStateSuperseded || existing.PayloadDigest != digest {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeQuote,
					Domain:             DataSourceDomainPrices,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     existing.LifecycleState,
					CanonicalRecordRef: existing.CanonicalRecordRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictMutatedPostedRecord,
						FieldPath:             "/price",
						ExistingSourceID:      existing.SourceID,
						ExistingAuthorityRank: existing.AuthorityRank,
						ExistingValue:         existing.PayloadDigest,
						ExistingObservedAt:    existing.ObservedAt,
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         canonPrice.String(),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Posted quote externalRecordId is immutable; use a new externalRecordId or supersede with a higher-authority price source.",
					},
					FieldProvenance: prov,
				})
				continue
			}
		}

		existingQuote, err := eval.loadQuoteSim(tx, symbol)
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), err))
		}

		// Out-of-order stale-quote guard (monotonicity).
		if existingQuote != nil && existingQuote.AsOf != nil && compareQuoteAsOf(quoteRow.AsOf, asOfStamp, *existingQuote.AsOf) < 0 {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeQuote,
				Domain:             DataSourceDomainPrices,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusIgnoredStaleObservation,
				CanonicalRecordRef: "quote:" + symbol + "/" + *existingQuote.AsOf,
				SourceRecordID:     recID,
				FieldProvenance:    prov,
			})
			continue
		}

		// Same-timestamp corroboration vs globalAuthorityRank conflict / supersession.
		if existingQuote != nil && existingQuote.AsOf != nil && compareQuoteAsOf(quoteRow.AsOf, asOfStamp, *existingQuote.AsOf) == 0 {
			existingPrice, priceErr := ParseUnitPrice(strconv.FormatFloat(existingQuote.Price, 'f', -1, 64))
			existingPriceStr := strconv.FormatFloat(existingQuote.Price, 'f', -1, 64)
			if priceErr == nil {
				existingPriceStr = existingPrice.String()
			}
			if existingQuote.Price == quoteRow.Price {
				rec := SourceRecord{
					ID:                 recID,
					SourceID:           sourceID,
					ExternalRecordID:   item.ExternalRecordID,
					Domain:             DataSourceDomainPrices,
					LifecycleState:     SourceRecordStatePosted,
					EffectiveDate:      effectiveDate,
					ObservedAt:         item.ObservedAt,
					ImportedAt:         importedAt,
					SourceDocID:        req.SourceDocID,
					ValuationPolicy:    auth.ValuationPolicy,
					AuthorityRank:      auth.AuthorityRank,
					CanonicalRecordRef: canonRef,
					PayloadDigest:      digest,
					FieldProvenance:    prov,
				}
				eval.overlay.stage(rec)
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeQuote,
					Domain:             DataSourceDomainPrices,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusCorroborated,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}

			existingPosted := eval.overlay.postedQuotesForCanonicalRef(canonRef)
			if len(existingPosted) > 0 {
				best := existingPosted[0]
				if auth.AuthorityRank < best.AuthorityRank {
					if conflictPolicy == IngestConflictPolicyAuthoritativeSupersedes {
						for _, lower := range existingPosted {
							sup := lower
							sup.LifecycleState = SourceRecordStateSuperseded
							sup.ImportedAt = importedAt
							eval.overlay.stage(sup)
						}
						stampCopy := asOfStamp
						eval.quoteSim[symbol] = &storage.Quote{
							Price:  quoteRow.Price,
							AsOf:   &stampCopy,
							Source: sourceID,
						}
						eval.plannedQuotes = append(eval.plannedQuotes, quoteRow)
						rec := SourceRecord{
							ID:                 recID,
							SourceID:           sourceID,
							ExternalRecordID:   item.ExternalRecordID,
							Domain:             DataSourceDomainPrices,
							LifecycleState:     SourceRecordStatePosted,
							EffectiveDate:      effectiveDate,
							ObservedAt:         item.ObservedAt,
							ImportedAt:         importedAt,
							SourceDocID:        req.SourceDocID,
							ValuationPolicy:    auth.ValuationPolicy,
							AuthorityRank:      auth.AuthorityRank,
							CanonicalRecordRef: canonRef,
							PayloadDigest:      digest,
							FieldProvenance:    prov,
						}
						eval.overlay.stage(rec)
						eval.recordOutcome(IngestItemOutcome{
							ItemType:           IngestItemTypeQuote,
							Domain:             DataSourceDomainPrices,
							ExternalRecordID:   item.ExternalRecordID,
							Status:             IngestItemStatusApplied,
							LifecycleState:     SourceRecordStatePosted,
							CanonicalRecordRef: canonRef,
							SourceRecordID:     recID,
							FieldProvenance:    prov,
						})
						continue
					}

					eval.recordOutcome(IngestItemOutcome{
						ItemType:           IngestItemTypeQuote,
						Domain:             DataSourceDomainPrices,
						ExternalRecordID:   item.ExternalRecordID,
						Status:             IngestItemStatusConflict,
						LifecycleState:     SourceRecordStatePosted,
						CanonicalRecordRef: canonRef,
						SourceRecordID:     recID,
						Conflict: &IngestItemConflict{
							Code:                  IngestConflictAuthorityOverrideReq,
							FieldPath:             "/price",
							ExistingSourceID:      best.SourceID,
							ExistingAuthorityRank: best.AuthorityRank,
							ExistingValue:         existingPriceStr,
							ExistingObservedAt:    best.ObservedAt,
							IncomingSourceID:      sourceID,
							IncomingAuthorityRank: auth.AuthorityRank,
							IncomingValue:         canonPrice.String(),
							IncomingObservedAt:    item.ObservedAt,
							ResolutionHint:        "Higher-authority price source disagrees with a lower-authority quote at the same timestamp; retry with conflictPolicy=\"authoritative_supersedes\" to supersede.",
						},
						FieldProvenance: prov,
					})
					continue
				}

				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeQuote,
					Domain:             DataSourceDomainPrices,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictAuthorityConflict,
						FieldPath:             "/price",
						ExistingSourceID:      best.SourceID,
						ExistingAuthorityRank: best.AuthorityRank,
						ExistingValue:         existingPriceStr,
						ExistingObservedAt:    best.ObservedAt,
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         canonPrice.String(),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Lower-authority price source cannot overwrite a higher-authority quote at the same timestamp.",
					},
					FieldProvenance: prov,
				})
				continue
			}

			// Quote existed from legacy SaveQuotes without a SourceRecord.
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeQuote,
				Domain:             DataSourceDomainPrices,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusConflict,
				LifecycleState:     SourceRecordStatePosted,
				CanonicalRecordRef: canonRef,
				SourceRecordID:     recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictAuthorityConflict,
					FieldPath:             "/price",
					ExistingSourceID:      existingQuote.Source,
					ExistingValue:         existingPriceStr,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         canonPrice.String(),
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Incoming quote disagrees with an existing canonical quote at the same timestamp.",
				},
				FieldProvenance: prov,
			})
			continue
		}

		// Fresh newer quote.
		stampCopy := asOfStamp
		eval.quoteSim[symbol] = &storage.Quote{
			Price:  quoteRow.Price,
			AsOf:   &stampCopy,
			Source: sourceID,
		}
		eval.plannedQuotes = append(eval.plannedQuotes, quoteRow)
		rec := SourceRecord{
			ID:                 recID,
			SourceID:           sourceID,
			ExternalRecordID:   item.ExternalRecordID,
			Domain:             DataSourceDomainPrices,
			LifecycleState:     SourceRecordStatePosted,
			EffectiveDate:      effectiveDate,
			ObservedAt:         item.ObservedAt,
			ImportedAt:         importedAt,
			SourceDocID:        req.SourceDocID,
			ValuationPolicy:    auth.ValuationPolicy,
			AuthorityRank:      auth.AuthorityRank,
			CanonicalRecordRef: canonRef,
			PayloadDigest:      digest,
			FieldProvenance:    prov,
		}
		eval.overlay.stage(rec)
		eval.recordOutcome(IngestItemOutcome{
			ItemType:           IngestItemTypeQuote,
			Domain:             DataSourceDomainPrices,
			ExternalRecordID:   item.ExternalRecordID,
			Status:             IngestItemStatusApplied,
			LifecycleState:     SourceRecordStatePosted,
			CanonicalRecordRef: canonRef,
			SourceRecordID:     recID,
			FieldProvenance:    prov,
		})
	}
	return nil
}
