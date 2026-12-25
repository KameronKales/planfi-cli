package planning

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

func evaluateNormalizedLiabilityBalances(
	ctx context.Context,
	sourceEnv VersionedEnvelope[DataSource],
	req IngestNormalizedBatchRequest,
	importedAt string,
	seenBatchIDs map[sourceDomainExternalKey]struct{},
	budgetPlan budget.Plan,
	eval *ingestBatchEvaluation,
) error {
	sourceID := sourceEnv.Payload.ID
	for i, item := range req.LiabilityBalances {
		if err := ctx.Err(); err != nil {
			return err
		}
		auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainLiabilities, item.TargetRef)
		if err != nil {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), err))
		}
		_, loanID, err := auth.TargetRef.Split()
		if err != nil {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		loan, err := findLenderLoan(budgetPlan, loanID)
		if err != nil {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef",
				fmt.Errorf("lender loan %q does not exist", loanID))))
		}
		if loan.Archived {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef",
				fmt.Errorf("lender loan %q is archived", loanID))))
		}
		if item.EffectiveDate < loan.Date {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), contractjson.At("effectiveDate",
				fmt.Errorf("effectiveDate %s precedes loan opening date %s", item.EffectiveDate, loan.Date))))
		}

		recID, err := FormatSourceRecordID(sourceID, DataSourceDomainLiabilities, item.ExternalRecordID)
		if err != nil {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), err))
		}
		prov := liabilityBalanceFieldProvenance(item, auth, req.SourceDocID)
		canonRef := "lender-loan:" + loanID + "/" + item.EffectiveDate

		dupKey := sourceDomainExternalKey{sourceID: sourceID, domain: DataSourceDomainLiabilities, externalID: item.ExternalRecordID}
		if _, dup := seenBatchIDs[dupKey]; dup {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:         IngestItemTypeLiabilityBalance,
				Domain:           DataSourceDomainLiabilities,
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

		digest, err := liabilityBalancePayloadDigest(item)
		if err != nil {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), err))
		}

		// Same-source externalRecordId idempotency / mutation guard.
		if existing, exists := eval.overlay.get(recID); exists {
			if existing.LifecycleState == SourceRecordStatePosted && existing.PayloadDigest == digest && existing.TargetRef == auth.TargetRef {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeLiabilityBalance,
					Domain:             DataSourceDomainLiabilities,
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
			fieldPath := "/payload"
			existingVal := existing.PayloadDigest
			incomingVal := digest
			if existing.TargetRef != auth.TargetRef {
				fieldPath = "/targetRef"
				existingVal = string(existing.TargetRef)
				incomingVal = string(auth.TargetRef)
			} else if existing.Amount != nil && existing.Amount.Cents() != item.RemainingBalance.Cents() {
				fieldPath = "/remainingBalance"
				existingVal = existing.Amount.String()
				incomingVal = item.RemainingBalance.String()
			} else if existing.EffectiveDate != item.EffectiveDate {
				fieldPath = "/effectiveDate"
				existingVal = existing.EffectiveDate
				incomingVal = item.EffectiveDate
			}
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeLiabilityBalance,
				Domain:             DataSourceDomainLiabilities,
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
					ResolutionHint:        "Posted liability balance externalRecordId is immutable; use a new externalRecordId.",
				},
				FieldProvenance: prov,
			})
			continue
		}

		// Validate against canonical LenderLoan principal and escrow register as of effectiveDate.
		_, canonicalRemaining, err := lenderPrincipalAsOf(budgetPlan, loan, item.EffectiveDate)
		if err != nil {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), err))
		}
		if item.RemainingBalance.Cents() != canonicalRemaining.Cents() {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeLiabilityBalance,
				Domain:             DataSourceDomainLiabilities,
				TargetRef:          auth.TargetRef,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusConflict,
				LifecycleState:     SourceRecordStatePosted,
				CanonicalRecordRef: canonRef,
				SourceRecordID:     recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictReconciliationMismatch,
					FieldPath:             "/remainingBalance",
					ExistingValue:         canonicalRemaining.String(),
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.RemainingBalance.String(),
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Reported remainingBalance diverges from the canonical LenderLoan register as of effectiveDate; record missing loan payments or reconcile principal before retrying.",
				},
				FieldProvenance: prov,
			})
			continue
		}

		if item.EscrowBalance != nil {
			escrowRep, err := escrowReport(budgetPlan, loan, item.EffectiveDate)
			if err != nil {
				return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), err))
			}
			canonicalEscrow := USDFromCents(0)
			if escrowRep != nil {
				canonicalEscrow = escrowRep.Balance
			}
			if item.EscrowBalance.Cents() != canonicalEscrow.Cents() {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeLiabilityBalance,
					Domain:             DataSourceDomainLiabilities,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictReconciliationMismatch,
						FieldPath:             "/escrowBalance",
						ExistingValue:         canonicalEscrow.String(),
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         item.EscrowBalance.String(),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Reported escrowBalance diverges from the canonical LenderLoan escrow register as of effectiveDate; record missing escrow contributions or disbursements before retrying.",
					},
					FieldProvenance: prov,
				})
				continue
			}
		}

		existingPosted := eval.overlay.postedRecordsForTargetDomainDate(DataSourceDomainLiabilities, auth.TargetRef, item.EffectiveDate)
		outcomeStatus := IngestItemStatusApplied
		if len(existingPosted) > 0 {
			outcomeStatus = IngestItemStatusCorroborated
		}

		amt := USDFromCents(item.RemainingBalance.Cents())
		rec := SourceRecord{
			ID:                 recID,
			SourceID:           sourceID,
			ExternalRecordID:   item.ExternalRecordID,
			TargetRef:          auth.TargetRef,
			Domain:             DataSourceDomainLiabilities,
			LifecycleState:     SourceRecordStatePosted,
			EffectiveDate:      item.EffectiveDate,
			ObservedAt:         item.ObservedAt,
			ImportedAt:         importedAt,
			SourceDocID:        req.SourceDocID,
			ValuationPolicy:    auth.ValuationPolicy,
			AuthorityRank:      auth.AuthorityRank,
			Amount:             &amt,
			CanonicalRecordRef: canonRef,
			PayloadDigest:      digest,
			FieldProvenance:    prov,
		}
		eval.overlay.stage(rec)
		eval.recordOutcome(IngestItemOutcome{
			ItemType:           IngestItemTypeLiabilityBalance,
			Domain:             DataSourceDomainLiabilities,
			TargetRef:          auth.TargetRef,
			ExternalRecordID:   item.ExternalRecordID,
			Status:             outcomeStatus,
			LifecycleState:     SourceRecordStatePosted,
			CanonicalRecordRef: canonRef,
			SourceRecordID:     recID,
			FieldProvenance:    prov,
		})
	}
	return nil
}

func evaluateNormalizedPayrollObservations(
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
payrollLoop:
	for i, item := range req.PayrollObservations {
		if err := ctx.Err(); err != nil {
			return err
		}
		auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainPayroll, item.TargetRef)
		if err != nil {
			return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
		}
		_, entityID, err := auth.TargetRef.Split()
		if err != nil {
			return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		if _, _, err := readActiveHouseholdEntity(tx, entityID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef",
					fmt.Errorf("household entity %q does not exist or is archived", entityID))))
			}
			return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
		}
		employer, err := normalizeBoundedSingleLine("employer", item.Employer, 160)
		if err != nil {
			return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
		}

		recID, err := FormatSourceRecordID(sourceID, DataSourceDomainPayroll, item.ExternalRecordID)
		if err != nil {
			return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
		}
		prov := payrollObservationFieldProvenance(item, auth, req.SourceDocID)
		canonRef := "source-record:" + recID

		dupKey := sourceDomainExternalKey{sourceID: sourceID, domain: DataSourceDomainPayroll, externalID: item.ExternalRecordID}
		if _, dup := seenBatchIDs[dupKey]; dup {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:         IngestItemTypePayrollObservation,
				Domain:           DataSourceDomainPayroll,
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

		digest, err := payrollObservationPayloadDigest(item, employer)
		if err != nil {
			return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
		}

		// Same-source externalRecordId idempotency / mutation guard.
		if existing, exists := eval.overlay.get(recID); exists {
			if existing.LifecycleState == SourceRecordStatePosted && existing.PayloadDigest == digest && existing.TargetRef == auth.TargetRef {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypePayrollObservation,
					Domain:             DataSourceDomainPayroll,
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
				} else if existing.Amount != nil && existing.Amount.Cents() != item.NetPay.Cents() {
					fieldPath = "/netPay"
					existingVal = existing.Amount.String()
					incomingVal = item.NetPay.String()
				} else if existing.EffectiveDate != item.EffectiveDate {
					fieldPath = "/effectiveDate"
					existingVal = existing.EffectiveDate
					incomingVal = item.EffectiveDate
				}
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypePayrollObservation,
					Domain:             DataSourceDomainPayroll,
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
						ResolutionHint:        "Posted payroll observation externalRecordId is immutable; use a new externalRecordId or supersede with a higher-authority source.",
					},
					FieldProvenance: prov,
				})
				continue
			}
		}

		// Exact-cent payroll conservation check (Financial Case 4).
		var deductionSum USD
		anyItemized := false
		for _, d := range []*USD{
			item.FederalTaxWithheld,
			item.StateTaxWithheld,
			item.SocialSecurityTax,
			item.MedicareTax,
			item.PreTaxRetirement,
			item.RothRetirement,
			item.HSAContribution,
			item.HealthInsurance,
			item.OtherDeductions,
		} {
			if d == nil {
				continue
			}
			anyItemized = true
			deductionSum, err = addMoney(deductionSum, *d)
			if err != nil {
				return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
			}
		}
		if anyItemized {
			expectedNet, err := moneyDifference(item.GrossPay, deductionSum)
			if err != nil {
				return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
			}
			if expectedNet.Cents() != item.NetPay.Cents() {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypePayrollObservation,
					Domain:             DataSourceDomainPayroll,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictArithmeticContradiction,
						FieldPath:             "/netPay",
						ExistingValue:         expectedNet.String(),
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         item.NetPay.String(),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Exact-cent payroll conservation violated: grossPay minus itemized deductions must equal netPay.",
					},
					FieldProvenance: prov,
				})
				continue
			}
		} else if item.NetPay.Cents() > item.GrossPay.Cents() {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypePayrollObservation,
				Domain:             DataSourceDomainPayroll,
				TargetRef:          auth.TargetRef,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusConflict,
				LifecycleState:     SourceRecordStatePosted,
				CanonicalRecordRef: canonRef,
				SourceRecordID:     recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictArithmeticContradiction,
					FieldPath:             "/netPay",
					ExistingValue:         item.GrossPay.String(),
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.NetPay.String(),
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "netPay cannot exceed grossPay.",
				},
				FieldProvenance: prov,
			})
			continue
		}

		// Multi-source corroboration vs authority conflict across distinct payroll sources on same (entity, date).
		existingPosted := eval.overlay.postedRecordsForTargetDomainDate(DataSourceDomainPayroll, auth.TargetRef, item.EffectiveDate)
		otherSourcePosted := make([]SourceRecord, 0, len(existingPosted))
		for _, r := range existingPosted {
			if r.SourceID != sourceID {
				otherSourcePosted = append(otherSourcePosted, r)
			}
		}

		amt := USDFromCents(item.NetPay.Cents())
		payrollBreakdown := &PayrollSourceBreakdown{
			Employer:           employer,
			GrossPay:           item.GrossPay,
			NetPay:             item.NetPay,
			FederalTaxWithheld: cloneOtherAssetUSD(item.FederalTaxWithheld),
			StateTaxWithheld:   cloneOtherAssetUSD(item.StateTaxWithheld),
			SocialSecurityTax:  cloneOtherAssetUSD(item.SocialSecurityTax),
			MedicareTax:        cloneOtherAssetUSD(item.MedicareTax),
			PreTaxRetirement:   cloneOtherAssetUSD(item.PreTaxRetirement),
			RothRetirement:     cloneOtherAssetUSD(item.RothRetirement),
			HSAContribution:    cloneOtherAssetUSD(item.HSAContribution),
			HealthInsurance:    cloneOtherAssetUSD(item.HealthInsurance),
			OtherDeductions:    cloneOtherAssetUSD(item.OtherDeductions),
		}
		if len(otherSourcePosted) > 0 {
			for _, other := range otherSourcePosted {
				if other.PayloadDigest == digest {
					rec := SourceRecord{
						ID:                 recID,
						SourceID:           sourceID,
						ExternalRecordID:   item.ExternalRecordID,
						TargetRef:          auth.TargetRef,
						Domain:             DataSourceDomainPayroll,
						LifecycleState:     SourceRecordStatePosted,
						EffectiveDate:      item.EffectiveDate,
						ObservedAt:         item.ObservedAt,
						ImportedAt:         importedAt,
						SourceDocID:        req.SourceDocID,
						ValuationPolicy:    auth.ValuationPolicy,
						AuthorityRank:      auth.AuthorityRank,
						Amount:             &amt,
						CanonicalRecordRef: other.CanonicalRecordRef,
						PayloadDigest:      digest,
						FieldProvenance:    prov,
						PayrollBreakdown:   payrollBreakdown,
					}
					eval.overlay.stage(rec)
					eval.recordOutcome(IngestItemOutcome{
						ItemType:           IngestItemTypePayrollObservation,
						Domain:             DataSourceDomainPayroll,
						TargetRef:          auth.TargetRef,
						ExternalRecordID:   item.ExternalRecordID,
						Status:             IngestItemStatusCorroborated,
						LifecycleState:     SourceRecordStatePosted,
						CanonicalRecordRef: other.CanonicalRecordRef,
						SourceRecordID:     recID,
						FieldProvenance:    prov,
					})
					continue payrollLoop
				}
			}

			best := otherSourcePosted[0]
			existingVal := best.PayloadDigest
			if best.Amount != nil {
				existingVal = best.Amount.String()
			}
			if auth.AuthorityRank < best.AuthorityRank {
				if conflictPolicy == IngestConflictPolicyAuthoritativeSupersedes {
					for _, lower := range otherSourcePosted {
						sup := lower
						sup.LifecycleState = SourceRecordStateSuperseded
						sup.ImportedAt = importedAt
						eval.overlay.stage(sup)
					}
					rec := SourceRecord{
						ID:                 recID,
						SourceID:           sourceID,
						ExternalRecordID:   item.ExternalRecordID,
						TargetRef:          auth.TargetRef,
						Domain:             DataSourceDomainPayroll,
						LifecycleState:     SourceRecordStatePosted,
						EffectiveDate:      item.EffectiveDate,
						ObservedAt:         item.ObservedAt,
						ImportedAt:         importedAt,
						SourceDocID:        req.SourceDocID,
						ValuationPolicy:    auth.ValuationPolicy,
						AuthorityRank:      auth.AuthorityRank,
						Amount:             &amt,
						CanonicalRecordRef: canonRef,
						PayloadDigest:      digest,
						FieldProvenance:    prov,
						PayrollBreakdown:   payrollBreakdown,
					}
					eval.overlay.stage(rec)
					eval.recordOutcome(IngestItemOutcome{
						ItemType:           IngestItemTypePayrollObservation,
						Domain:             DataSourceDomainPayroll,
						TargetRef:          auth.TargetRef,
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
					ItemType:           IngestItemTypePayrollObservation,
					Domain:             DataSourceDomainPayroll,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictAuthorityOverrideReq,
						FieldPath:             "/netPay",
						ExistingSourceID:      best.SourceID,
						ExistingAuthorityRank: best.AuthorityRank,
						ExistingValue:         existingVal,
						ExistingObservedAt:    best.ObservedAt,
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         item.NetPay.String(),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Higher-authority payroll source disagrees with a lower-authority observation for the same entity and date; retry with conflictPolicy=\"authoritative_supersedes\" to supersede.",
					},
					FieldProvenance: prov,
				})
				continue
			}

			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypePayrollObservation,
				Domain:             DataSourceDomainPayroll,
				TargetRef:          auth.TargetRef,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusConflict,
				LifecycleState:     SourceRecordStatePosted,
				CanonicalRecordRef: canonRef,
				SourceRecordID:     recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictAuthorityConflict,
					FieldPath:             "/netPay",
					ExistingSourceID:      best.SourceID,
					ExistingAuthorityRank: best.AuthorityRank,
					ExistingValue:         existingVal,
					ExistingObservedAt:    best.ObservedAt,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.NetPay.String(),
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Lower-authority payroll source cannot overwrite an authoritative payroll observation for the same entity and date.",
				},
				FieldProvenance: prov,
			})
			continue
		}

		rec := SourceRecord{
			ID:                 recID,
			SourceID:           sourceID,
			ExternalRecordID:   item.ExternalRecordID,
			TargetRef:          auth.TargetRef,
			Domain:             DataSourceDomainPayroll,
			LifecycleState:     SourceRecordStatePosted,
			EffectiveDate:      item.EffectiveDate,
			ObservedAt:         item.ObservedAt,
			ImportedAt:         importedAt,
			SourceDocID:        req.SourceDocID,
			ValuationPolicy:    auth.ValuationPolicy,
			AuthorityRank:      auth.AuthorityRank,
			Amount:             &amt,
			CanonicalRecordRef: canonRef,
			PayloadDigest:      digest,
			FieldProvenance:    prov,
			PayrollBreakdown:   payrollBreakdown,
		}
		eval.overlay.stage(rec)
		eval.recordOutcome(IngestItemOutcome{
			ItemType:           IngestItemTypePayrollObservation,
			Domain:             DataSourceDomainPayroll,
			TargetRef:          auth.TargetRef,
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
