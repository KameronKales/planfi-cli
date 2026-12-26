package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	humanApprovalReasonLegalGovernanceTaxTarget = "legal_governance_or_tax_target"
	humanApprovalReasonSensitiveFieldPath       = "sensitive_field_path"
	humanApprovalReasonManualAttestedConflict   = "manual_attested_conflict"
	humanApprovalReasonUnverifiedChallengesVer  = "unverified_challenges_verified"
	humanApprovalReasonCompetingUnverified      = "competing_unverified_observations"
	humanApprovalReasonUnrankedAuthoritative    = "unranked_authoritative_conflict"
	humanApprovalReasonEqualAuthorityRankTie    = "equal_authority_rank_tie"
	humanApprovalReasonDocumentDigestDrift      = "document_digest_drift"
)

type evidenceSliceKey struct {
	targetRef EvidenceTargetRef
	fieldPath string
}

type sourceRecordFieldKey struct {
	sourceRecordID string
	targetRef      EvidenceTargetRef
	fieldPath      string
}

type documentDigestState struct {
	active bool
	sha256 string
}

// evidencePrecedenceTier returns the deterministic 5-tier precedence order
// defined by C11 AC-2 with STRICTLY ZERO weight from modelConfidenceBps:
//
//  1. authoritative_observed backed by an active A1 DataSource with an explicit authorityRank
//  2. authoritative_observed backed by a verified DocumentRef (or unranked)
//  3. manual_attested (verified human attestation)
//  4. inferred / estimated
//  5. unverified_extraction
func evidencePrecedenceTier(obs EvidenceFieldObservation) int {
	switch obs.QualityState {
	case EvidenceQualityAuthoritativeObserved:
		if obs.DataSourceID != "" && obs.AuthorityRank != nil {
			return 1
		}
		return 2
	case EvidenceQualityManualAttested:
		return 3
	case EvidenceQualityInferred, EvidenceQualityEstimated:
		return 4
	case EvidenceQualityUnverifiedExtraction:
		return 5
	default:
		return 5
	}
}

func isVerifiedObservation(obs EvidenceFieldObservation) bool {
	return obs.VerificationStatus == EvidenceVerificationVerified &&
		(obs.QualityState == EvidenceQualityAuthoritativeObserved || obs.QualityState == EvidenceQualityManualAttested)
}

func evidenceQualitySubRank(q EvidenceQualityState) int {
	switch q {
	case EvidenceQualityAuthoritativeObserved:
		return 1
	case EvidenceQualityManualAttested:
		return 2
	case EvidenceQualityInferred:
		return 3
	case EvidenceQualityEstimated:
		return 4
	case EvidenceQualityUnverifiedExtraction:
		return 5
	default:
		return 6
	}
}

// compareEvidenceObservation orders observations deterministically by effective
// date (descending), 5-tier precedence (ascending), A1 authorityRank (ascending,
// ranked before unranked), persisted before projected, and EvidenceID
// (ascending). Advisory modelConfidenceBps is intentionally NEVER consulted.
func compareEvidenceObservation(a, b EvidenceFieldObservation) int {
	if c := strings.Compare(b.EffectiveDate, a.EffectiveDate); c != 0 {
		return c
	}
	if c := cmp.Compare(a.PrecedenceTier, b.PrecedenceTier); c != 0 {
		return c
	}
	if c := compareOptionalAuthorityRank(a.AuthorityRank, b.AuthorityRank); c != 0 {
		return c
	}
	if c := cmp.Compare(evidenceQualitySubRank(a.QualityState), evidenceQualitySubRank(b.QualityState)); c != 0 {
		return c
	}
	if a.ProjectedFromSource != b.ProjectedFromSource {
		if !a.ProjectedFromSource {
			return -1
		}
		return 1
	}
	return strings.Compare(a.EvidenceID, b.EvidenceID)
}

func compareOptionalAuthorityRank(a, b *int) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a != nil && b == nil:
		return -1
	case a == nil && b != nil:
		return 1
	default:
		return cmp.Compare(*a, *b)
	}
}

// fieldPathRequiresHumanApproval reports whether an RFC 6901 fieldPath touches
// beneficiary, trustee, executor, titling, or filing-status governance terms.
func fieldPathRequiresHumanApproval(fieldPath string) bool {
	lower := strings.ToLower(fieldPath)
	for _, term := range []string{
		"beneficiar",
		"trustee",
		"executor",
		"titling",
		"filingstatus",
		"filing_status",
		"filing-status",
	} {
		if strings.Contains(lower, term) {
			return true
		}
	}
	return false
}

func loadDocumentDigestStatesAsOfTx(tx household.Reader, asOf string) (map[string]documentDigestState, error) {
	records, err := storage.ScanAsOf[DocumentRef](
		tx,
		documentRefRevisionCollection,
		nil,
		storage.AsOfQuery{
			EffectiveDate:     asOf,
			IncludeTombstoned: true,
		},
		documentSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	out := make(map[string]documentDigestState, len(records))
	for _, rec := range records {
		if len(rec.EntityParts) != 1 || rec.EntityParts[0] == "" {
			return nil, fmt.Errorf("invalid stored document ref revision key %v", rec.EntityParts)
		}
		id := rec.EntityParts[0]
		out[id] = documentDigestState{
			active: rec.Envelope.Status == storage.EnvelopeStatusActive,
			sha256: rec.Envelope.Payload.SHA256,
		}
	}
	return out, nil
}

func loadCurrentDocumentDigestStatesTx(tx household.Reader) (map[string]documentDigestState, error) {
	rows, err := storage.Scan(tx, documentRefCollection)
	if err != nil {
		return nil, err
	}
	out := make(map[string]documentDigestState, len(rows))
	for _, row := range rows {
		if len(row.Parts) != 1 || row.Parts[0] == "" {
			return nil, fmt.Errorf("invalid stored document ref key %v", row.Parts)
		}
		_, env, err := decodeDocumentStoredEnvelope[DocumentRef](row.Value)
		if err != nil {
			return nil, err
		}
		out[row.Parts[0]] = documentDigestState{
			active: env.Status == EnvelopeStatusActive,
			sha256: env.Payload.SHA256,
		}
	}
	return out, nil
}

// checkDocumentDigestDriftTx detects whether ev's snapshotted DocumentSHA256
// has drifted from the referenced DocumentRef (updated SHA-256 or archived)
// without performing any filesystem I/O or exposing DocumentRef.URI.
func checkDocumentDigestDriftTx(
	tx household.Reader,
	docStates map[string]documentDigestState,
	docRefID string,
	snapshottedSHA256 string,
) (bool, error) {
	if docRefID == "" {
		return false, nil
	}
	if state, ok := docStates[docRefID]; ok {
		if !state.active {
			return true, nil
		}
		return state.sha256 != snapshottedSHA256, nil
	}
	// Fallback when DocumentRef's earliest revision has EffectiveAt > asOf:
	// inspect current active DocumentRef without leaking URI.
	_, curDoc, err := readActiveDocumentRef(tx, docRefID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return true, nil
		}
		return false, err
	}
	return curDoc.Payload.SHA256 != snapshottedSHA256, nil
}

func observationFromEvidenceEnvelope(env VersionedEnvelope[EvidenceRef], drift bool) EvidenceFieldObservation {
	ev := env.Payload
	val := ev.Value
	obs := EvidenceFieldObservation{
		EvidenceID:          ev.ID,
		Revision:            env.Revision,
		CanonicalValue:      ev.CanonicalValue,
		Value:               &val,
		EffectiveDate:       ev.EffectiveDate,
		ObservedAt:          ev.ObservedAt,
		ExtractionMethod:    ev.ExtractionMethod,
		QualityState:        ev.QualityState,
		VerificationStatus:  ev.VerificationStatus,
		DocumentRefID:       ev.DocumentRefID,
		DataSourceID:        ev.DataSourceID,
		DataSourceDomain:    ev.DataSourceDomain,
		SourceRecordID:      ev.SourceRecordID,
		AuthorityRank:       cloneIntPtr(ev.AuthorityRank),
		ModelConfidenceBps:  cloneIntPtr(ev.ModelConfidenceBps),
		DocumentDigestDrift: drift,
		ProjectedFromSource: false,
	}
	obs.PrecedenceTier = evidencePrecedenceTier(obs)
	return obs
}

func extractSourceRecordFieldValue(sr SourceRecord, fieldPath string, fp FieldProvenanceEntry) (EvidenceValue, bool) {
	switch fieldPath {
	case "/amount", "/balance", "/statementBalance", "/remainingBalance":
		if sr.Amount != nil {
			v := *sr.Amount
			return EvidenceValue{Kind: EvidenceValueUSD, USD: &v}, true
		}
	case "/effectiveDate", "/statementCloseDate", "/paymentDate":
		if fp.EffectiveDate != "" {
			return EvidenceValue{Kind: EvidenceValueDate, Date: fp.EffectiveDate}, true
		}
	case "/authorizedDate":
		if sr.AuthorizedDate != "" {
			return EvidenceValue{Kind: EvidenceValueDate, Date: sr.AuthorizedDate}, true
		}
	}
	if sr.PayrollBreakdown != nil {
		pb := sr.PayrollBreakdown
		switch fieldPath {
		case "/employer":
			emp := pb.Employer
			return EvidenceValue{Kind: EvidenceValueString, String: &emp}, true
		case "/grossPay":
			v := pb.GrossPay
			return EvidenceValue{Kind: EvidenceValueUSD, USD: &v}, true
		case "/netPay":
			v := pb.NetPay
			return EvidenceValue{Kind: EvidenceValueUSD, USD: &v}, true
		case "/federalTaxWithheld":
			if pb.FederalTaxWithheld != nil {
				v := *pb.FederalTaxWithheld
				return EvidenceValue{Kind: EvidenceValueUSD, USD: &v}, true
			}
		case "/stateTaxWithheld":
			if pb.StateTaxWithheld != nil {
				v := *pb.StateTaxWithheld
				return EvidenceValue{Kind: EvidenceValueUSD, USD: &v}, true
			}
		case "/socialSecurityTax":
			if pb.SocialSecurityTax != nil {
				v := *pb.SocialSecurityTax
				return EvidenceValue{Kind: EvidenceValueUSD, USD: &v}, true
			}
		case "/medicareTax":
			if pb.MedicareTax != nil {
				v := *pb.MedicareTax
				return EvidenceValue{Kind: EvidenceValueUSD, USD: &v}, true
			}
		case "/preTaxRetirement":
			if pb.PreTaxRetirement != nil {
				v := *pb.PreTaxRetirement
				return EvidenceValue{Kind: EvidenceValueUSD, USD: &v}, true
			}
		case "/rothRetirement":
			if pb.RothRetirement != nil {
				v := *pb.RothRetirement
				return EvidenceValue{Kind: EvidenceValueUSD, USD: &v}, true
			}
		case "/hsaContribution":
			if pb.HSAContribution != nil {
				v := *pb.HSAContribution
				return EvidenceValue{Kind: EvidenceValueUSD, USD: &v}, true
			}
		case "/healthInsurance":
			if pb.HealthInsurance != nil {
				v := *pb.HealthInsurance
				return EvidenceValue{Kind: EvidenceValueUSD, USD: &v}, true
			}
		case "/otherDeductions":
			if pb.OtherDeductions != nil {
				v := *pb.OtherDeductions
				return EvidenceValue{Kind: EvidenceValueUSD, USD: &v}, true
			}
		}
	}
	return EvidenceValue{}, false
}

func qualityStateFromValuationPolicy(policy ValuationPolicy) (EvidenceQualityState, EvidenceVerificationStatus) {
	switch policy {
	case ValuationPolicyObserved:
		return EvidenceQualityAuthoritativeObserved, EvidenceVerificationVerified
	case ValuationPolicyManualAttested:
		return EvidenceQualityManualAttested, EvidenceVerificationVerified
	case ValuationPolicyDerived:
		return EvidenceQualityInferred, EvidenceVerificationUnverified
	case ValuationPolicyEstimated:
		return EvidenceQualityEstimated, EvidenceVerificationUnverified
	default:
		return EvidenceQualityAuthoritativeObserved, EvidenceVerificationVerified
	}
}

func projectSourceRecordObservations(
	srEnvs []VersionedEnvelope[SourceRecord],
	asOf string,
	targetSet map[EvidenceTargetRef]struct{},
	fieldSet map[string]struct{},
	coveredByEvidence map[sourceRecordFieldKey]struct{},
) (map[evidenceSliceKey][]EvidenceFieldObservation, error) {
	grouped := make(map[evidenceSliceKey][]EvidenceFieldObservation)
	for _, env := range srEnvs {
		sr := env.Payload
		if sr.LifecycleState != SourceRecordStatePosted {
			continue
		}
		if sr.TargetRef.IsEmpty() || len(sr.FieldProvenance) == 0 {
			continue
		}
		targetRef, err := EvidenceTargetFromSourceTargetRef(sr.TargetRef)
		if err != nil {
			return nil, err
		}
		if len(targetSet) > 0 {
			if _, ok := targetSet[targetRef]; !ok {
				continue
			}
		}

		fieldPaths := make([]string, 0, len(sr.FieldProvenance))
		for fp := range sr.FieldProvenance {
			fieldPaths = append(fieldPaths, fp)
		}
		slices.Sort(fieldPaths)

		for _, fieldPath := range fieldPaths {
			if len(fieldSet) > 0 {
				if _, ok := fieldSet[fieldPath]; !ok {
					continue
				}
			}
			if ValidateEvidenceFieldPath(fieldPath) != nil {
				continue
			}
			entry := sr.FieldProvenance[fieldPath]
			if entry.EffectiveDate > asOf {
				continue
			}
			if _, covered := coveredByEvidence[sourceRecordFieldKey{
				sourceRecordID: sr.ID,
				targetRef:      targetRef,
				fieldPath:      fieldPath,
			}]; covered {
				continue
			}
			val, ok := extractSourceRecordFieldValue(sr, fieldPath, entry)
			if !ok {
				continue
			}
			canonVal, err := val.CanonicalValue()
			if err != nil {
				return nil, err
			}
			canonTypedVal, err := val.Canonical()
			if err != nil {
				return nil, err
			}

			quality, verStatus := qualityStateFromValuationPolicy(entry.ValuationPolicy)
			rank := entry.AuthorityRank
			if rank == 0 {
				rank = sr.AuthorityRank
			}
			sourceID := entry.SourceID
			if sourceID == "" {
				sourceID = sr.SourceID
			}
			obs := EvidenceFieldObservation{
				EvidenceID:          "source:" + sr.ID + fieldPath,
				Revision:            env.Revision,
				CanonicalValue:      canonVal,
				Value:               &canonTypedVal,
				EffectiveDate:       entry.EffectiveDate,
				ObservedAt:          entry.ObservedAt,
				ExtractionMethod:    EvidenceMethodAuthoritativeFeed,
				QualityState:        quality,
				VerificationStatus:  verStatus,
				DocumentRefID:       entry.SourceDocID,
				DataSourceID:        sourceID,
				DataSourceDomain:    sr.Domain,
				SourceRecordID:      sr.ID,
				AuthorityRank:       &rank,
				ProjectedFromSource: true,
			}
			obs.PrecedenceTier = evidencePrecedenceTier(obs)
			key := evidenceSliceKey{targetRef: targetRef, fieldPath: fieldPath}
			grouped[key] = append(grouped[key], obs)
		}
	}
	return grouped, nil
}

// evaluateEvidenceFieldSlice deterministically evaluates one (targetRef, fieldPath)
// slice across all eligible active observations with effectiveDate <= asOf.
func evaluateEvidenceFieldSlice(
	targetRef EvidenceTargetRef,
	fieldPath string,
	allObs []EvidenceFieldObservation,
) (EvidenceFieldAssessment, error) {
	if len(allObs) == 0 {
		return EvidenceFieldAssessment{
			TargetRef:             targetRef,
			FieldPath:             fieldPath,
			EffectiveState:        EffectiveEvidenceMissing,
			ConflictStatus:        EvidenceConflictStatusNone,
			ConflictCount:         0,
			RequiresHumanApproval: false,
			Observations:          []EvidenceFieldObservation{},
		}, nil
	}

	// Find latest effective date and most recent verified baseline date.
	latestDate := allObs[0].EffectiveDate
	latestVerifiedDate := ""
	for _, obs := range allObs {
		if obs.EffectiveDate > latestDate {
			latestDate = obs.EffectiveDate
		}
		if isVerifiedObservation(obs) && obs.EffectiveDate > latestVerifiedDate {
			latestVerifiedDate = obs.EffectiveDate
		}
	}

	latestObs := make([]EvidenceFieldObservation, 0, len(allObs))
	latestHasVerified := false
	for _, obs := range allObs {
		if obs.EffectiveDate == latestDate {
			latestObs = append(latestObs, obs)
			if isVerifiedObservation(obs) {
				latestHasVerified = true
			}
		}
	}

	participating := latestObs
	unverifiedPendingSupersession := false
	incumbentVerifiedID := ""

	// Check whether a newer unverified observation challenges an earlier verified baseline.
	if !latestHasVerified && latestVerifiedDate != "" && latestVerifiedDate < latestDate {
		incumbentObs := make([]EvidenceFieldObservation, 0)
		for _, obs := range allObs {
			if obs.EffectiveDate == latestVerifiedDate && isVerifiedObservation(obs) {
				incumbentObs = append(incumbentObs, obs)
			}
		}
		slices.SortFunc(incumbentObs, compareEvidenceObservation)
		if len(incumbentObs) > 0 {
			incumbentValues := make(map[string]struct{}, len(incumbentObs))
			for _, obs := range incumbentObs {
				incumbentValues[obs.CanonicalValue] = struct{}{}
			}
			disagrees := len(incumbentValues) > 1
			if !disagrees {
				incumbentVal := incumbentObs[0].CanonicalValue
				for _, obs := range latestObs {
					if obs.CanonicalValue != incumbentVal {
						disagrees = true
						break
					}
				}
			}
			if disagrees {
				unverifiedPendingSupersession = true
				incumbentVerifiedID = incumbentObs[0].EvidenceID
				participating = make([]EvidenceFieldObservation, 0, len(incumbentObs)+len(latestObs))
				participating = append(participating, incumbentObs...)
				participating = append(participating, latestObs...)
			}
		}
	}

	slices.SortFunc(participating, compareEvidenceObservation)

	// Collect document digest drift across participating observations.
	driftIDs := make([]string, 0)
	for _, obs := range participating {
		if obs.DocumentDigestDrift {
			driftIDs = append(driftIDs, obs.EvidenceID)
		}
	}
	slices.Sort(driftIDs)
	hasDrift := len(driftIDs) > 0
	if !hasDrift {
		driftIDs = nil
	}

	// Partition distinct canonical values.
	distinctValues := make(map[string]struct{}, len(participating))
	for _, obs := range participating {
		distinctValues[obs.CanonicalValue] = struct{}{}
	}

	// Non-conflicting path: all participating observations agree on exact CanonicalValue.
	if len(distinctValues) == 1 {
		best := participating[0]
		effectiveState := EffectiveEvidenceState(best.QualityState)
		conflictStatus := EvidenceConflictStatusNone
		var corrobIDs []string
		if len(participating) >= 2 {
			conflictStatus = EvidenceConflictStatusCorroborated
			corrobIDs = make([]string, 0, len(participating))
			for _, obs := range participating {
				corrobIDs = append(corrobIDs, obs.EvidenceID)
			}
			slices.Sort(corrobIDs)
		}
		var conflictCode EvidenceConflictCode
		if hasDrift {
			conflictCode = EvidenceConflictCodeDocumentDigestDrift
		}
		return EvidenceFieldAssessment{
			TargetRef:                targetRef,
			FieldPath:                fieldPath,
			EffectiveDate:            latestDate,
			EffectiveState:           effectiveState,
			ConflictStatus:           conflictStatus,
			ConflictCode:             conflictCode,
			ConflictCount:            0,
			DocumentDigestDrift:      hasDrift,
			DriftEvidenceIDs:         driftIDs,
			CorroboratingEvidenceIDs: corrobIDs,
			RequiresHumanApproval:    false,
			Observations:             participating,
		}, nil
	}

	// Conflicting path: >= 2 distinct exact canonical values.
	conflictCode := EvidenceConflictCodeValueDisagreement
	if unverifiedPendingSupersession {
		conflictCode = EvidenceConflictCodeUnverifiedPendingSupersede
	}

	// Compute exact integer-cent USD or integer bps disagreement deltas.
	values := make([]EvidenceValue, 0, len(participating))
	allHaveValues := true
	for _, obs := range participating {
		if obs.Value == nil {
			allHaveValues = false
			break
		}
		values = append(values, *obs.Value)
	}
	var deltaUSD *USD
	var deltaBps *int
	if allHaveValues {
		var err error
		deltaUSD, _, err = EvidenceSliceUSDDisagreementDelta(values)
		if err != nil {
			return EvidenceFieldAssessment{}, err
		}
		deltaBps, _, err = EvidenceSliceBpsDisagreementDelta(values)
		if err != nil {
			return EvidenceFieldAssessment{}, err
		}
	}

	// Classify participating quality states, verification status, and A1 ranks.
	hasVerified := false
	hasUnverified := false
	hasManualAttested := false
	allTier1Ranked := true
	var verifiedObs []EvidenceFieldObservation
	for _, obs := range participating {
		if isVerifiedObservation(obs) {
			hasVerified = true
			verifiedObs = append(verifiedObs, obs)
		} else {
			hasUnverified = true
		}
		if obs.QualityState == EvidenceQualityManualAttested {
			hasManualAttested = true
		}
		if obs.PrecedenceTier != 1 {
			allTier1Ranked = false
		}
	}

	// If same-date conflict includes both verified and unverified observations,
	// record the highest-precedence verified observation as incumbent when unambiguous.
	if incumbentVerifiedID == "" && hasVerified && hasUnverified {
		slices.SortFunc(verifiedObs, compareEvidenceObservation)
		verVals := make(map[string]struct{}, len(verifiedObs))
		for _, v := range verifiedObs {
			verVals[v.CanonicalValue] = struct{}{}
		}
		if len(verVals) == 1 {
			incumbentVerifiedID = verifiedObs[0].EvidenceID
		}
	}

	// Determine mandatory human-approval reasons (strictly zero modelConfidenceBps weight).
	reasonSet := make(map[string]struct{})
	if targetRef.Kind().RequiresHumanApproval() {
		reasonSet[humanApprovalReasonLegalGovernanceTaxTarget] = struct{}{}
	}
	if fieldPathRequiresHumanApproval(fieldPath) {
		reasonSet[humanApprovalReasonSensitiveFieldPath] = struct{}{}
	}
	if hasManualAttested {
		reasonSet[humanApprovalReasonManualAttestedConflict] = struct{}{}
	}
	if hasVerified && hasUnverified {
		reasonSet[humanApprovalReasonUnverifiedChallengesVer] = struct{}{}
	}
	if !hasVerified {
		reasonSet[humanApprovalReasonCompetingUnverified] = struct{}{}
	}
	if hasDrift {
		reasonSet[humanApprovalReasonDocumentDigestDrift] = struct{}{}
	}

	// Check strict unique lowest A1 authority rank ordering among Tier-1 observations.
	recommendedWinnerID := ""
	if hasVerified {
		if allTier1Ranked {
			minRank := *participating[0].AuthorityRank
			for _, obs := range participating[1:] {
				if *obs.AuthorityRank < minRank {
					minRank = *obs.AuthorityRank
				}
			}
			topRanked := make([]EvidenceFieldObservation, 0)
			topValues := make(map[string]struct{})
			for _, obs := range participating {
				if *obs.AuthorityRank == minRank {
					topRanked = append(topRanked, obs)
					topValues[obs.CanonicalValue] = struct{}{}
				}
			}
			if len(topValues) > 1 {
				reasonSet[humanApprovalReasonEqualAuthorityRankTie] = struct{}{}
			} else {
				slices.SortFunc(topRanked, compareEvidenceObservation)
				recommendedWinnerID = topRanked[0].EvidenceID
			}
		} else {
			// At least one verified observation is unranked (Tier 2/3) or mixed with unverified.
			if !hasManualAttested && !hasUnverified {
				reasonSet[humanApprovalReasonUnrankedAuthoritative] = struct{}{}
			}
			// Determine whether a strict precedence winner exists among verified observations.
			// Never recommend on a tie at the same precedence tier (or equal A1 rank).
			slices.SortFunc(verifiedObs, compareEvidenceObservation)
			bestTier := verifiedObs[0].PrecedenceTier
			topTierObs := make([]EvidenceFieldObservation, 0)
			for _, obs := range verifiedObs {
				if obs.PrecedenceTier == bestTier {
					topTierObs = append(topTierObs, obs)
				}
			}
			if bestTier == 1 {
				minRank := *topTierObs[0].AuthorityRank
				for _, obs := range topTierObs[1:] {
					if *obs.AuthorityRank < minRank {
						minRank = *obs.AuthorityRank
					}
				}
				topRanked := make([]EvidenceFieldObservation, 0)
				topValues := make(map[string]struct{})
				for _, obs := range topTierObs {
					if *obs.AuthorityRank == minRank {
						topRanked = append(topRanked, obs)
						topValues[obs.CanonicalValue] = struct{}{}
					}
				}
				if len(topValues) == 1 {
					recommendedWinnerID = topRanked[0].EvidenceID
				} else {
					reasonSet[humanApprovalReasonEqualAuthorityRankTie] = struct{}{}
				}
			} else {
				topValues := make(map[string]struct{}, len(topTierObs))
				for _, obs := range topTierObs {
					topValues[obs.CanonicalValue] = struct{}{}
				}
				if len(topValues) == 1 {
					recommendedWinnerID = topTierObs[0].EvidenceID
				}
			}
		}
	}

	reasons := make([]string, 0, len(reasonSet))
	for r := range reasonSet {
		reasons = append(reasons, r)
	}
	slices.Sort(reasons)

	requiresHuman := len(reasons) > 0
	conflictStatus := EvidenceConflictStatusAuthorityResolvable
	if requiresHuman {
		conflictStatus = EvidenceConflictStatusHumanApprovalRequired
	} else {
		reasons = nil
	}

	return EvidenceFieldAssessment{
		TargetRef:                   targetRef,
		FieldPath:                   fieldPath,
		EffectiveDate:               latestDate,
		EffectiveState:              EffectiveEvidenceConflicting,
		ConflictStatus:              conflictStatus,
		ConflictCode:                conflictCode,
		ConflictCount:               len(distinctValues) - 1,
		DocumentDigestDrift:         hasDrift,
		DriftEvidenceIDs:            driftIDs,
		IncumbentVerifiedEvidenceID: incumbentVerifiedID,
		RecommendedWinnerEvidenceID: recommendedWinnerID,
		RequiresHumanApproval:       requiresHuman,
		HumanApprovalReasons:        reasons,
		DisagreementDeltaUSD:        deltaUSD,
		DisagreementDeltaBps:        deltaBps,
		Observations:                participating,
	}, nil
}

// assessEvidenceConflictsTx evaluates active evidence quality states, exact
// disagreements, DocumentRef.SHA256 drift, and optional read-only A1
// SourceRecord.FieldProvenance projections as of req.AsOf inside an existing
// read or write transaction without writing storage rows or leaking local URIs.
func assessEvidenceConflictsTx(tx household.Reader, req AssessEvidenceConflictsRequest) (AssessEvidenceConflictsResult, error) {
	var zero AssessEvidenceConflictsResult
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household reader is required"))
	}
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}

	var targetSet map[EvidenceTargetRef]struct{}
	if len(canonReq.TargetRefs) > 0 {
		targetSet = make(map[EvidenceTargetRef]struct{}, len(canonReq.TargetRefs))
		for _, ref := range canonReq.TargetRefs {
			targetSet[ref] = struct{}{}
		}
	}
	var fieldSet map[string]struct{}
	if len(canonReq.FieldPaths) > 0 {
		fieldSet = make(map[string]struct{}, len(canonReq.FieldPaths))
		for _, fp := range canonReq.FieldPaths {
			fieldSet[fp] = struct{}{}
		}
	}

	evEnvs, err := listEvidenceRefsAsOfTx(tx, canonReq.AsOf)
	if err != nil {
		return zero, err
	}
	docStates, err := loadDocumentDigestStatesAsOfTx(tx, canonReq.AsOf)
	if err != nil {
		return zero, err
	}

	grouped := make(map[evidenceSliceKey][]EvidenceFieldObservation)
	coveredByEvidence := make(map[sourceRecordFieldKey]struct{})

	for _, env := range evEnvs {
		ev := env.Payload
		if ev.EffectiveDate > canonReq.AsOf {
			continue
		}
		if len(targetSet) > 0 {
			if _, ok := targetSet[ev.TargetRef]; !ok {
				continue
			}
		}
		if len(fieldSet) > 0 {
			if _, ok := fieldSet[ev.FieldPath]; !ok {
				continue
			}
		}
		// Record SourceRecord coverage even for rejected/superseded EvidenceRefs
		// so an explicitly adjudicated SourceRecord field does not resurrect as
		// a read-only A1 projection after resolution.
		if ev.SourceRecordID != "" {
			coveredByEvidence[sourceRecordFieldKey{
				sourceRecordID: ev.SourceRecordID,
				targetRef:      ev.TargetRef,
				fieldPath:      ev.FieldPath,
			}] = struct{}{}
		}
		if ev.VerificationStatus == EvidenceVerificationRejected || ev.VerificationStatus == EvidenceVerificationSuperseded {
			continue
		}
		drift, err := checkDocumentDigestDriftTx(tx, docStates, ev.DocumentRefID, ev.DocumentSHA256)
		if err != nil {
			return zero, err
		}
		obs := observationFromEvidenceEnvelope(env, drift)
		key := evidenceSliceKey{targetRef: ev.TargetRef, fieldPath: ev.FieldPath}
		grouped[key] = append(grouped[key], obs)
	}

	if canonReq.EffectiveIncludeSourceRecords() {
		srEnvs, err := listSourceRecordsAsOfTx(tx, canonReq.AsOf)
		if err != nil {
			return zero, err
		}
		projected, err := projectSourceRecordObservations(srEnvs, canonReq.AsOf, targetSet, fieldSet, coveredByEvidence)
		if err != nil {
			return zero, err
		}
		for key, obsList := range projected {
			grouped[key] = append(grouped[key], obsList...)
		}
	}

	// When both targetRefs and fieldPaths are explicitly requested, ensure every
	// requested (targetRef, fieldPath) pair is evaluated so absent pairs surface
	// EffectiveEvidenceMissing deterministically.
	if len(canonReq.TargetRefs) > 0 && len(canonReq.FieldPaths) > 0 {
		for _, targetRef := range canonReq.TargetRefs {
			for _, fieldPath := range canonReq.FieldPaths {
				key := evidenceSliceKey{targetRef: targetRef, fieldPath: fieldPath}
				if _, exists := grouped[key]; !exists {
					grouped[key] = nil
				}
			}
		}
	}

	keys := make([]evidenceSliceKey, 0, len(grouped))
	for key := range grouped {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b evidenceSliceKey) int {
		if c := CompareEvidenceTargetRef(a.targetRef, b.targetRef); c != 0 {
			return c
		}
		return strings.Compare(a.fieldPath, b.fieldPath)
	})

	fields := make([]EvidenceFieldAssessment, 0, len(keys))
	var summary AssessEvidenceConflictsSummary
	for _, key := range keys {
		assessment, err := evaluateEvidenceFieldSlice(key.targetRef, key.fieldPath, grouped[key])
		if err != nil {
			return zero, err
		}
		if canonReq.OnlyConflicts && assessment.EffectiveState != EffectiveEvidenceConflicting {
			continue
		}
		fields = append(fields, assessment)
		summary.TotalFields++
		if assessment.EffectiveState == EffectiveEvidenceConflicting {
			summary.ConflictingFields++
		}
		if assessment.ConflictStatus == EvidenceConflictStatusAuthorityResolvable {
			summary.AuthorityResolvableFields++
		}
		if assessment.RequiresHumanApproval {
			summary.HumanApprovalRequiredCount++
		}
		if assessment.ConflictStatus == EvidenceConflictStatusCorroborated {
			summary.CorroboratedFields++
		}
		if assessment.DocumentDigestDrift {
			summary.DocumentDigestDriftFields++
		}
	}

	return AssessEvidenceConflictsResult{
		AsOf:    canonReq.AsOf,
		Summary: summary,
		Fields:  fields,
	}, nil
}

// AssessEvidenceConflicts deterministically evaluates active field-level
// evidence quality states (all 7 EffectiveEvidenceState values), exact-cent/bps
// disagreements, DocumentRef.SHA256 drift, and optional read-only A1
// SourceRecord.FieldProvenance projections as of req.AsOf inside a single
// read-only snapshot transaction.
func (h *Household) AssessEvidenceConflicts(ctx context.Context, req AssessEvidenceConflictsRequest) (AssessEvidenceConflictsResult, error) {
	var zero AssessEvidenceConflictsResult
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (AssessEvidenceConflictsResult, error) {
		return assessEvidenceConflictsTx(tx, canonReq)
	})
}

type participatingEvidenceEntry struct {
	rev int64
	env VersionedEnvelope[EvidenceRef]
}

func resolveEvidenceConflictTx(
	tx household.Writer,
	now time.Time,
	req ResolveEvidenceConflictRequest,
) (ResolveEvidenceConflictResult, error) {
	var zero ResolveEvidenceConflictResult
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	resolvedTime, err := ValidateDocumentUTCInstant(canonReq.ResolvedAt)
	if err != nil {
		return zero, contractjson.At("resolvedAt", err)
	}
	loserAction := canonReq.EffectiveLoserAction()
	if loserAction == EvidenceLoserActionRejected && canonReq.ResolvedByEntityID == "" {
		return zero, contractjson.At("resolvedByEntityId", errors.New("resolvedByEntityId is required when loserAction is rejected"))
	}

	if canonReq.ResolvedByEntityID != "" {
		if _, _, err := readActiveHouseholdEntity(tx, canonReq.ResolvedByEntityID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return zero, contractjson.At("resolvedByEntityId", fmt.Errorf("resolving entity %q does not exist or is archived", canonReq.ResolvedByEntityID))
			}
			return zero, err
		}
	}

	// Load current active EvidenceRefs for (targetRef, fieldPath) with effectiveDate <= req.EffectiveDate.
	allActiveEvs, err := listActiveEvidenceRefsTx(tx)
	if err != nil {
		return zero, err
	}
	docStates, err := loadCurrentDocumentDigestStatesTx(tx)
	if err != nil {
		return zero, err
	}

	currentByID := make(map[string]participatingEvidenceEntry)
	sliceObs := make([]EvidenceFieldObservation, 0)
	coveredByEvidence := make(map[sourceRecordFieldKey]struct{})

	for _, env := range allActiveEvs {
		ev := env.Payload
		if ev.TargetRef != canonReq.TargetRef || ev.FieldPath != canonReq.FieldPath {
			continue
		}
		if ev.EffectiveDate > canonReq.EffectiveDate {
			continue
		}
		if ev.SourceRecordID != "" {
			coveredByEvidence[sourceRecordFieldKey{
				sourceRecordID: ev.SourceRecordID,
				targetRef:      ev.TargetRef,
				fieldPath:      ev.FieldPath,
			}] = struct{}{}
		}
		if ev.VerificationStatus == EvidenceVerificationRejected || ev.VerificationStatus == EvidenceVerificationSuperseded {
			continue
		}
		revInt, err := storage.ParseCanonicalRevision(env.Revision.String())
		if err != nil {
			return zero, err
		}
		drift, err := checkDocumentDigestDriftTx(tx, docStates, ev.DocumentRefID, ev.DocumentSHA256)
		if err != nil {
			return zero, err
		}
		obs := observationFromEvidenceEnvelope(env, drift)
		sliceObs = append(sliceObs, obs)
		currentByID[ev.ID] = participatingEvidenceEntry{rev: revInt, env: env}
	}

	// Also project active posted A1 SourceRecords for this slice so authority
	// checks see the complete active conflict picture.
	allActiveSRs, err := listActiveSourceRecordsTx(tx)
	if err != nil {
		return zero, err
	}
	targetSet := map[EvidenceTargetRef]struct{}{canonReq.TargetRef: {}}
	fieldSet := map[string]struct{}{canonReq.FieldPath: {}}
	projected, err := projectSourceRecordObservations(allActiveSRs, canonReq.EffectiveDate, targetSet, fieldSet, coveredByEvidence)
	if err != nil {
		return zero, err
	}
	sliceKey := evidenceSliceKey{targetRef: canonReq.TargetRef, fieldPath: canonReq.FieldPath}
	sliceObs = append(sliceObs, projected[sliceKey]...)

	assessment, err := evaluateEvidenceFieldSlice(canonReq.TargetRef, canonReq.FieldPath, sliceObs)
	if err != nil {
		return zero, err
	}
	if assessment.EffectiveState != EffectiveEvidenceConflicting || assessment.EffectiveDate != canonReq.EffectiveDate {
		return zero, contractjson.Invalid(fmt.Errorf("no active evidence conflict exists for (%s, %s, %s)", canonReq.TargetRef, canonReq.FieldPath, canonReq.EffectiveDate))
	}

	// Collect participating persisted active EvidenceRefs and observations.
	participating := make(map[string]participatingEvidenceEntry)
	participatingObsByID := make(map[string]EvidenceFieldObservation)
	participatingIDs := make([]string, 0, len(assessment.Observations))
	hasProjectedConflict := false
	for _, obs := range assessment.Observations {
		if obs.ProjectedFromSource {
			hasProjectedConflict = true
			continue
		}
		entry, ok := currentByID[obs.EvidenceID]
		if !ok {
			return zero, fmt.Errorf("missing active evidence ref %q during conflict resolution", obs.EvidenceID)
		}
		participating[obs.EvidenceID] = entry
		participatingObsByID[obs.EvidenceID] = obs
		participatingIDs = append(participatingIDs, obs.EvidenceID)
	}
	slices.Sort(participatingIDs)
	if len(participatingIDs) == 0 {
		return zero, contractjson.Invalid(errors.New("conflict has no persisted active evidence refs to resolve"))
	}

	// Validate winningEvidenceId membership before revision checks.
	if !canonReq.RejectAll {
		if _, ok := participating[canonReq.WinningEvidenceID]; !ok {
			return zero, contractjson.At("winningEvidenceId", fmt.Errorf("winningEvidenceId %q is not a participating active evidence record in this conflict", canonReq.WinningEvidenceID))
		}
	}

	// Fail closed with ErrRevisionConflict if any participating active EvidenceRef
	// is missing from expectedRevisions or has a stale revision.
	for _, id := range participatingIDs {
		entry := participating[id]
		expRev, ok := canonReq.ExpectedRevisions[id]
		if !ok {
			return zero, errRevisionConflict(fmt.Sprintf("expectedRevisions is missing participating active evidence ref %q (current revision %s)", id, entry.env.Revision))
		}
		if _, err := checkRequiredCounterRevision("expectedRevisions", expRev, entry.rev); err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("evidence ref %q is at revision %s", id, entry.env.Revision))
			}
			return zero, err
		}
	}

	// Reject any unexpected keys in expectedRevisions; surface ErrRevisionConflict
	// if a key matches a record on the same slice that already changed state.
	extraKeys := make([]string, 0)
	for id := range canonReq.ExpectedRevisions {
		if _, ok := participating[id]; !ok {
			extraKeys = append(extraKeys, id)
		}
	}
	slices.Sort(extraKeys)
	for _, id := range extraKeys {
		if _, existingEnv, err := readActiveEvidenceRefTx(tx, id); err == nil {
			if existingEnv.Payload.TargetRef == canonReq.TargetRef && existingEnv.Payload.FieldPath == canonReq.FieldPath {
				return zero, errRevisionConflict(fmt.Sprintf("evidence ref %q is no longer an active conflicting record (status %s, revision %s)", id, existingEnv.Payload.VerificationStatus, existingEnv.Revision))
			}
		} else if !errors.Is(err, ErrNotFound) {
			return zero, err
		}
		return zero, contractjson.At("expectedRevisions", contractjson.At(id, fmt.Errorf("evidence ref %q is not a participating active record in this conflict", id)))
	}

	// Enforce resolutionPolicy and human approval gates.
	if canonReq.ResolutionPolicy == EvidenceResolutionPolicyAuthorityPrecedence {
		if assessment.RequiresHumanApproval || assessment.ConflictStatus != EvidenceConflictStatusAuthorityResolvable {
			return zero, contractjson.At("resolutionPolicy", fmt.Errorf("conflict requires human_approval (%s); authority_precedence is not permitted", strings.Join(assessment.HumanApprovalReasons, ", ")))
		}
		winnerObs := participatingObsByID[canonReq.WinningEvidenceID]
		if winnerObs.PrecedenceTier != 1 || winnerObs.AuthorityRank == nil {
			return zero, contractjson.At("winningEvidenceId", fmt.Errorf("winningEvidenceId %q is not an A1 authority-ranked observation", canonReq.WinningEvidenceID))
		}
		minRank := *winnerObs.AuthorityRank
		for _, obs := range assessment.Observations {
			if obs.AuthorityRank != nil && *obs.AuthorityRank < minRank {
				minRank = *obs.AuthorityRank
			}
		}
		if *winnerObs.AuthorityRank != minRank {
			return zero, contractjson.At("winningEvidenceId", fmt.Errorf("winningEvidenceId %q has authorityRank %d which is lower authority than required minimum rank %d under authority_precedence", canonReq.WinningEvidenceID, *winnerObs.AuthorityRank, minRank))
		}
	}

	// Identify loser IDs and ensure non-rejectAll resolution actually resolves the conflict.
	loserIDs := make([]string, 0, len(participatingIDs))
	if canonReq.RejectAll {
		loserIDs = append(loserIDs, participatingIDs...)
	} else {
		winnerCanonicalVal := participating[canonReq.WinningEvidenceID].env.Payload.CanonicalValue
		for _, id := range participatingIDs {
			if id == canonReq.WinningEvidenceID {
				continue
			}
			entry := participating[id]
			if entry.env.Payload.CanonicalValue != winnerCanonicalVal || entry.env.Payload.VerificationStatus == EvidenceVerificationUnverified {
				loserIDs = append(loserIDs, id)
			}
		}
		if len(loserIDs) == 0 && hasProjectedConflict {
			return zero, contractjson.Invalid(errors.New("projected A1 SourceRecord observations are read-only and cannot be superseded; use rejectAll with human_approval to reject conflicting EvidenceRefs or persist the winning EvidenceRef"))
		}
	}

	now = normalizeTxNow(now)
	resolvedDate := resolvedTime.UTC().Format("2006-01-02")

	// Optionally stage a C6 ChangeProposal inside the same atomic transaction
	// without mutating any canonical household record directly.
	var stagedProposal *StageChangeProposalResult
	if canonReq.StageProposal != nil {
		staged, err := stageChangeProposalTx(tx, now, *canonReq.StageProposal)
		if err != nil {
			return zero, contractjson.At("stageProposal", err)
		}
		stagedProposal = &staged
	}

	effectiveProposalID := canonReq.ProposalID
	if effectiveProposalID == "" && stagedProposal != nil {
		effectiveProposalID = stagedProposal.Proposal.Payload.ID
	}

	maxWrittenEffectiveAt := canonReq.EffectiveDate
	writeEvidenceUpdate := func(entry participatingEvidenceEntry, updatedPayload EvidenceRef) (VersionedEnvelope[EvidenceRef], error) {
		var zeroEnv VersionedEnvelope[EvidenceRef]
		canonUpdated, err := updatedPayload.Canonical()
		if err != nil {
			return zeroEnv, err
		}
		if err := canonUpdated.ValidateStored(); err != nil {
			return zeroEnv, err
		}
		if canonUpdated.EvidenceDigest != entry.env.Payload.EvidenceDigest {
			return zeroEnv, errors.New("resolve evidence conflict unexpectedly changed evidenceDigest")
		}
		nextRev, err := checkRequiredCounterRevision("expectedRevisions", entry.env.Revision, entry.rev)
		if err != nil {
			return zeroEnv, err
		}

		writeEffectiveAt := canonReq.EffectiveAt
		if writeEffectiveAt == "" {
			writeEffectiveAt = resolvedDate
			if entry.env.EffectiveAt > writeEffectiveAt {
				writeEffectiveAt = entry.env.EffectiveAt
			}
		}
		if writeEffectiveAt > maxWrittenEffectiveAt {
			maxWrittenEffectiveAt = writeEffectiveAt
		}

		actorEntityID := canonReq.ActorEntityID
		if actorEntityID == "" {
			actorEntityID = canonReq.ResolvedByEntityID
		}
		if actorEntityID == "" {
			actorEntityID = entry.env.ActorEntityID
		}
		sourceDocID := canonReq.SourceDocID
		if sourceDocID == "" {
			sourceDocID = entry.env.SourceDocID
		}
		propID := effectiveProposalID
		if propID == "" {
			propID = entry.env.ProposalID
		}

		env := VersionedEnvelope[EvidenceRef]{
			SchemaVersion: EvidenceRefSchemaVersion,
			Revision:      RevisionFromInt64(nextRev),
			Status:        EnvelopeStatusActive,
			EffectiveAt:   writeEffectiveAt,
			RecordedAt:    now.Format(time.RFC3339Nano),
			ActorEntityID: actorEntityID,
			SourceDocID:   sourceDocID,
			ProposalID:    propID,
			Payload:       canonUpdated,
		}
		currentBytes, payloadRaw, err := encodeEvidenceRefCurrentRecord(env, nextRev)
		if err != nil {
			return zeroEnv, err
		}
		if err := storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  evidenceRefCollection,
			RevisionCollection: evidenceRefRevisionCollection,
			EntityParts:        []string{canonUpdated.ID},
			CurrentValue:       currentBytes,
			SchemaVersion:      EvidenceRefSchemaVersion,
			Revision:           nextRev,
			EffectiveAt:        writeEffectiveAt,
			RecordedAt:         now,
			ActorEntityID:      actorEntityID,
			SourceDocID:        sourceDocID,
			ProposalID:         propID,
			Payload:            payloadRaw,
		}); err != nil {
			return zeroEnv, err
		}
		return env, nil
	}

	// Update winning EvidenceRef when promoted or verified under human approval.
	var winningEnv *VersionedEnvelope[EvidenceRef]
	if !canonReq.RejectAll {
		winnerEntry := participating[canonReq.WinningEvidenceID]
		winnerPayload := winnerEntry.env.Payload
		needsWinnerWrite := false

		if canonReq.PromoteQualityState != "" {
			winnerPayload.VerificationStatus = EvidenceVerificationVerified
			winnerPayload.QualityState = canonReq.PromoteQualityState
			winnerPayload.VerifiedByEntityID = canonReq.ResolvedByEntityID
			winnerPayload.VerifiedAt = canonReq.ResolvedAt
			winnerPayload.VerificationNote = canonReq.Reason
			winnerPayload.SupersededByEvidenceID = ""
			needsWinnerWrite = true
		} else if winnerPayload.VerificationStatus == EvidenceVerificationUnverified {
			winnerPayload.VerificationStatus = EvidenceVerificationVerified
			winnerPayload.VerifiedByEntityID = canonReq.ResolvedByEntityID
			winnerPayload.VerifiedAt = canonReq.ResolvedAt
			winnerPayload.VerificationNote = canonReq.Reason
			winnerPayload.SupersededByEvidenceID = ""
			if winnerPayload.QualityState == EvidenceQualityUnverifiedExtraction {
				hasObserved, err := evidenceHasObservedBackingTx(tx, winnerPayload)
				if err != nil {
					return zero, err
				}
				if hasObserved {
					winnerPayload.QualityState = EvidenceQualityAuthoritativeObserved
				} else {
					winnerPayload.QualityState = EvidenceQualityManualAttested
				}
			}
			needsWinnerWrite = true
		}

		if needsWinnerWrite {
			if winnerPayload.QualityState == EvidenceQualityAuthoritativeObserved {
				hasObserved, err := evidenceHasObservedBackingTx(tx, winnerPayload)
				if err != nil {
					return zero, err
				}
				if !hasObserved {
					return zero, contractjson.At("promoteQualityState", errors.New("authoritative_observed requires an active DocumentRef with human verification or an active observed DataSource"))
				}
			}
			updatedWinner, err := writeEvidenceUpdate(winnerEntry, winnerPayload)
			if err != nil {
				return zero, err
			}
			winningEnv = &updatedWinner
		} else {
			curWinner := winnerEntry.env
			winningEnv = &curWinner
		}
	}

	// Transition every loser immutably to superseded or rejected.
	updatedLosers := make([]VersionedEnvelope[EvidenceRef], 0, len(loserIDs))
	for _, id := range loserIDs {
		entry := participating[id]
		loserPayload := entry.env.Payload
		loserPayload.VerificationNote = canonReq.Reason
		if canonReq.ResolvedByEntityID != "" {
			loserPayload.VerifiedByEntityID = canonReq.ResolvedByEntityID
			loserPayload.VerifiedAt = canonReq.ResolvedAt
		}
		if loserAction == EvidenceLoserActionRejected {
			loserPayload.VerificationStatus = EvidenceVerificationRejected
			loserPayload.SupersededByEvidenceID = ""
		} else {
			loserPayload.VerificationStatus = EvidenceVerificationSuperseded
			loserPayload.SupersededByEvidenceID = canonReq.WinningEvidenceID
		}
		updatedLoser, err := writeEvidenceUpdate(entry, loserPayload)
		if err != nil {
			return zero, err
		}
		updatedLosers = append(updatedLosers, updatedLoser)
	}

	// Evaluate remaining assessment post-resolution inside the same transaction.
	includeSources := true
	remainingRes, err := assessEvidenceConflictsTx(tx, AssessEvidenceConflictsRequest{
		AsOf:                 maxWrittenEffectiveAt,
		TargetRefs:           []EvidenceTargetRef{canonReq.TargetRef},
		FieldPaths:           []string{canonReq.FieldPath},
		IncludeSourceRecords: &includeSources,
	})
	if err != nil {
		return zero, err
	}
	var remainingAssessment *EvidenceFieldAssessment
	if len(remainingRes.Fields) > 0 {
		rem := remainingRes.Fields[0]
		remainingAssessment = &rem
	}

	return ResolveEvidenceConflictResult{
		TargetRef:           canonReq.TargetRef,
		FieldPath:           canonReq.FieldPath,
		EffectiveDate:       canonReq.EffectiveDate,
		ResolutionPolicy:    canonReq.ResolutionPolicy,
		WinningEvidence:     winningEnv,
		UpdatedLosers:       updatedLosers,
		StagedProposal:      stagedProposal,
		RemainingAssessment: remainingAssessment,
	}, nil
}

// ResolveEvidenceConflict atomically resolves an active evidence conflict
// inside a single write transaction using A1 authority precedence or explicit
// C1/C6 human approval, enforcing expectedRevisions across every participating
// active EvidenceRef, transitioning losers immutably to superseded or rejected,
// and optionally staging a C6 ChangeProposal without mutating canonical
// household records.
func (h *Household) ResolveEvidenceConflict(ctx context.Context, req ResolveEvidenceConflictRequest) (ResolveEvidenceConflictResult, error) {
	var zero ResolveEvidenceConflictResult
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (ResolveEvidenceConflictResult, error) {
		return resolveEvidenceConflictTx(tx, time.Now().UTC(), canonReq)
	})
}
