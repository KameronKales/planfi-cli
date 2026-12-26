package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func seedConflictAuthoritySources(t *testing.T, h *Household, acctID string) (EvidenceTargetRef, SourceTargetRef) {
	t.Helper()
	ctx := context.Background()
	srcTarget, err := FormatSourceTargetRef(SourceTargetAccount, acctID)
	if err != nil {
		t.Fatalf("FormatSourceTargetRef: %v", err)
	}
	evTarget, err := FormatEvidenceTargetRef(EvidenceTargetAccount, acctID)
	if err != nil {
		t.Fatalf("FormatEvidenceTargetRef: %v", err)
	}

	// Primary custodian DataSource (rank 10, observed).
	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload: DataSource{
			ID:               "vanguard-stmt",
			Name:             "Vanguard Statements",
			Kind:             DataSourceKindStatementFile,
			ValuationPolicy:  ValuationPolicyObserved,
			SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         srcTarget,
					ExternalAccountID: "ext-vg-1",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
				},
			},
		},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveDataSource(vanguard-stmt): %v", err)
	}

	// Secondary aggregator DataSource (rank 20, observed).
	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload: DataSource{
			ID:               "agg-feed",
			Name:             "Aggregator Feed",
			Kind:             DataSourceKindAggregator,
			ValuationPolicy:  ValuationPolicyObserved,
			SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         srcTarget,
					ExternalAccountID: "ext-agg-1",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 20},
				},
			},
		},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveDataSource(agg-feed): %v", err)
	}

	return evTarget, srcTarget
}

func saveTestEvidence(t *testing.T, h *Household, effectiveAt string, payload EvidenceRef) VersionedEnvelope[EvidenceRef] {
	t.Helper()
	saved, err := h.SaveEvidenceRef(context.Background(), SaveEvidenceRefRequest{
		Payload:     payload,
		EffectiveAt: effectiveAt,
	})
	if err != nil {
		t.Fatalf("SaveEvidenceRef(%s): %v", payload.ID, err)
	}
	return saved
}

func usdVal(cents int64) EvidenceValue {
	u := USDFromCents(cents)
	return EvidenceValue{Kind: EvidenceValueUSD, USD: &u}
}

func bpsVal(bps int) EvidenceValue {
	v := bps
	return EvidenceValue{Kind: EvidenceValueBps, Bps: &v}
}

func strVal(s string) EvidenceValue {
	v := s
	return EvidenceValue{Kind: EvidenceValueString, String: &v}
}

func dateVal(d string) EvidenceValue {
	return EvidenceValue{Kind: EvidenceValueDate, Date: d}
}

func mustFindFieldAssessment(t *testing.T, res AssessEvidenceConflictsResult, target EvidenceTargetRef, fieldPath string) EvidenceFieldAssessment {
	t.Helper()
	for _, f := range res.Fields {
		if f.TargetRef == target && f.FieldPath == fieldPath {
			return f
		}
	}
	t.Fatalf("missing assessment for (%s, %s) in %+v", target, fieldPath, res.Fields)
	return EvidenceFieldAssessment{}
}

func TestAssessEvidenceConflictsAllSevenEffectiveStates(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, st := openDataSourceTestHousehold(t, backend)
			fix := seedEvidenceTestHousehold(t, h)
			acctRef, _ := seedConflictAuthoritySources(t, h, fix.accountID)
			policyRef := mustFormatEvidenceTarget(t, EvidenceTargetPolicy, fix.policyID)
			propRef := mustFormatEvidenceTarget(t, EvidenceTargetProperty, fix.propertyID)
			loanRef := mustFormatEvidenceTarget(t, EvidenceTargetLoan, fix.loanID)
			otherRef := mustFormatEvidenceTarget(t, EvidenceTargetOther, fix.otherAssetID)

			// 1. authoritative_observed
			saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
				ID:                 "ev-auth-obs",
				TargetRef:          acctRef,
				FieldPath:          "/balance",
				Value:              usdVal(14238743),
				DataSourceID:       "vanguard-stmt",
				DataSourceDomain:   DataSourceDomainBalances,
				EffectiveDate:      "2026-06-30",
				ObservedAt:         "2026-06-30T12:00:00Z",
				ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
				QualityState:       EvidenceQualityAuthoritativeObserved,
				VerificationStatus: EvidenceVerificationVerified,
			})

			// 2. manual_attested
			saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
				ID:                 "ev-manual",
				TargetRef:          otherRef,
				FieldPath:          "/valuation",
				Value:              usdVal(5000000),
				EffectiveDate:      "2026-06-30",
				ObservedAt:         "2026-06-30T12:00:00Z",
				ExtractionMethod:   EvidenceMethodManualEntry,
				QualityState:       EvidenceQualityManualAttested,
				VerificationStatus: EvidenceVerificationVerified,
				VerifiedByEntityID: fix.entityID,
				VerifiedAt:         "2026-06-30T12:05:00Z",
			})

			// 3. inferred
			saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
				ID:                 "ev-inferred",
				TargetRef:          loanRef,
				FieldPath:          "/interestRateBps",
				Value:              bpsVal(612),
				EffectiveDate:      "2026-06-30",
				ObservedAt:         "2026-06-30T12:00:00Z",
				ExtractionMethod:   EvidenceMethodDerivedCalculation,
				QualityState:       EvidenceQualityInferred,
				VerificationStatus: EvidenceVerificationUnverified,
			})

			// 4. estimated
			saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
				ID:                 "ev-estimated",
				TargetRef:          propRef,
				FieldPath:          "/currentValue",
				Value:              usdVal(85000000),
				EffectiveDate:      "2026-06-30",
				ObservedAt:         "2026-06-30T12:00:00Z",
				ExtractionMethod:   EvidenceMethodManualEntry,
				QualityState:       EvidenceQualityEstimated,
				VerificationStatus: EvidenceVerificationUnverified,
			})

			// 5. unverified_extraction
			saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
				ID:                 "ev-unverified",
				TargetRef:          policyRef,
				FieldPath:          "/annualPremium",
				Value:              usdVal(142575),
				DocumentRefID:      fix.docID,
				Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
				EffectiveDate:      "2026-06-30",
				ObservedAt:         "2026-06-30T12:00:00Z",
				ExtractionMethod:   EvidenceMethodLLMExtraction,
				QualityState:       EvidenceQualityUnverifiedExtraction,
				VerificationStatus: EvidenceVerificationUnverified,
				ModelConfidenceBps: evidenceIntPtr(10000),
			})

			// 6. conflicting
			saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
				ID:                 "ev-conf-1",
				TargetRef:          policyRef,
				FieldPath:          "/coverageAmount",
				Value:              usdVal(150000000),
				DocumentRefID:      fix.docID,
				Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
				EffectiveDate:      "2026-06-30",
				ObservedAt:         "2026-06-30T12:00:00Z",
				ExtractionMethod:   EvidenceMethodLLMExtraction,
				QualityState:       EvidenceQualityUnverifiedExtraction,
				VerificationStatus: EvidenceVerificationUnverified,
				ModelConfidenceBps: evidenceIntPtr(10000),
			})
			saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
				ID:                 "ev-conf-2",
				TargetRef:          policyRef,
				FieldPath:          "/coverageAmount",
				Value:              usdVal(125000000),
				DocumentRefID:      fix.docID,
				Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
				EffectiveDate:      "2026-06-30",
				ObservedAt:         "2026-06-30T12:01:00Z",
				ExtractionMethod:   EvidenceMethodOCRExtraction,
				QualityState:       EvidenceQualityUnverifiedExtraction,
				VerificationStatus: EvidenceVerificationUnverified,
				ModelConfidenceBps: evidenceIntPtr(5500),
			})

			incFalse := false
			res, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
				AsOf:                 "2026-06-30",
				IncludeSourceRecords: &incFalse,
			})
			if err != nil {
				t.Fatalf("AssessEvidenceConflicts: %v", err)
			}
			if res.AsOf != "2026-06-30" {
				t.Fatalf("AsOf = %q, want 2026-06-30", res.AsOf)
			}
			if res.Summary.TotalFields != 6 || res.Summary.ConflictingFields != 1 || res.Summary.HumanApprovalRequiredCount != 1 {
				t.Fatalf("unexpected summary: %+v", res.Summary)
			}

			wantStates := []struct {
				target EvidenceTargetRef
				path   string
				state  EffectiveEvidenceState
			}{
				{acctRef, "/balance", EffectiveEvidenceAuthoritativeObserved},
				{otherRef, "/valuation", EffectiveEvidenceManualAttested},
				{loanRef, "/interestRateBps", EffectiveEvidenceInferred},
				{propRef, "/currentValue", EffectiveEvidenceEstimated},
				{policyRef, "/annualPremium", EffectiveEvidenceUnverifiedExtraction},
				{policyRef, "/coverageAmount", EffectiveEvidenceConflicting},
			}
			for _, tc := range wantStates {
				got := mustFindFieldAssessment(t, res, tc.target, tc.path)
				if got.EffectiveState != tc.state {
					t.Errorf("(%s, %s) EffectiveState = %q, want %q", tc.target, tc.path, got.EffectiveState, tc.state)
				}
			}

			// 7. missing (explicit targetRef + fieldPath with zero active observations)
			missingRes, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
				AsOf:                 "2026-06-30",
				TargetRefs:           []EvidenceTargetRef{propRef},
				FieldPaths:           []string{"/purchasePrice"},
				IncludeSourceRecords: &incFalse,
			})
			if err != nil {
				t.Fatalf("AssessEvidenceConflicts(missing): %v", err)
			}
			if len(missingRes.Fields) != 1 {
				t.Fatalf("len(missingRes.Fields) = %d, want 1", len(missingRes.Fields))
			}
			mf := missingRes.Fields[0]
			if mf.EffectiveState != EffectiveEvidenceMissing || mf.ConflictStatus != EvidenceConflictStatusNone || mf.ConflictCount != 0 || mf.Observations == nil || len(mf.Observations) != 0 {
				t.Fatalf("unexpected missing assessment: %+v", mf)
			}

			// onlyConflicts=true returns strictly conflicting fields.
			onlyConf, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
				AsOf:                 "2026-06-30",
				IncludeSourceRecords: &incFalse,
				OnlyConflicts:        true,
			})
			if err != nil {
				t.Fatalf("AssessEvidenceConflicts(onlyConflicts): %v", err)
			}
			if len(onlyConf.Fields) != 1 || onlyConf.Fields[0].TargetRef != policyRef || onlyConf.Fields[0].FieldPath != "/coverageAmount" {
				t.Fatalf("unexpected onlyConflicts result: %+v", onlyConf.Fields)
			}

			assertStoreVerifiesClean(t, st)
		})
	}
}

func TestAssessEvidenceConflictsCase2OneCentBoundaryAndCorroboration(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "sqlite")
	fix := seedEvidenceTestHousehold(t, h)
	acctRef, _ := seedConflictAuthoritySources(t, h, fix.accountID)

	// Financial Case 2: 1-cent disagreement ($142,387.43 vs $142,387.42).
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-vanguard",
		TargetRef:          acctRef,
		FieldPath:          "/balance",
		Value:              usdVal(14238743),
		DataSourceID:       "vanguard-stmt",
		DataSourceDomain:   DataSourceDomainBalances,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T12:00:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-agg",
		TargetRef:          acctRef,
		FieldPath:          "/balance",
		Value:              usdVal(14238742),
		DataSourceID:       "agg-feed",
		DataSourceDomain:   DataSourceDomainBalances,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T12:05:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})

	// Financial Case 2(b): Exact-cent corroboration ($142,387.43 == $142,387.43) on another path.
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-corrob-vanguard",
		TargetRef:          acctRef,
		FieldPath:          "/cashBalance",
		Value:              usdVal(14238743),
		DataSourceID:       "vanguard-stmt",
		DataSourceDomain:   DataSourceDomainBalances,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T12:00:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-corrob-agg",
		TargetRef:          acctRef,
		FieldPath:          "/cashBalance",
		Value:              usdVal(14238743),
		DataSourceID:       "agg-feed",
		DataSourceDomain:   DataSourceDomainBalances,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T12:05:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})

	res, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
		AsOf: "2026-06-30",
	})
	if err != nil {
		t.Fatalf("AssessEvidenceConflicts: %v", err)
	}
	if res.Summary.TotalFields != 2 || res.Summary.ConflictingFields != 1 || res.Summary.AuthorityResolvableFields != 1 || res.Summary.CorroboratedFields != 1 {
		t.Fatalf("unexpected summary: %+v", res.Summary)
	}

	bal := mustFindFieldAssessment(t, res, acctRef, "/balance")
	if bal.EffectiveState != EffectiveEvidenceConflicting {
		t.Fatalf("EffectiveState = %q, want conflicting", bal.EffectiveState)
	}
	if bal.ConflictStatus != EvidenceConflictStatusAuthorityResolvable {
		t.Fatalf("ConflictStatus = %q, want authority_resolvable", bal.ConflictStatus)
	}
	if bal.ConflictCode != EvidenceConflictCodeValueDisagreement {
		t.Fatalf("ConflictCode = %q, want value_disagreement", bal.ConflictCode)
	}
	if bal.ConflictCount != 1 {
		t.Fatalf("ConflictCount = %d, want 1", bal.ConflictCount)
	}
	if bal.DisagreementDeltaUSD == nil || bal.DisagreementDeltaUSD.Cents() != 1 || bal.DisagreementDeltaUSD.String() != "0.01" {
		t.Fatalf("DisagreementDeltaUSD = %v, want 0.01 (1 cent)", bal.DisagreementDeltaUSD)
	}
	if bal.RecommendedWinnerEvidenceID != "ev-vanguard" {
		t.Fatalf("RecommendedWinnerEvidenceID = %q, want ev-vanguard", bal.RecommendedWinnerEvidenceID)
	}
	if bal.RequiresHumanApproval {
		t.Fatalf("RequiresHumanApproval = true, want false (reasons=%v)", bal.HumanApprovalReasons)
	}

	corrob := mustFindFieldAssessment(t, res, acctRef, "/cashBalance")
	if corrob.EffectiveState != EffectiveEvidenceAuthoritativeObserved {
		t.Fatalf("corrob EffectiveState = %q, want authoritative_observed", corrob.EffectiveState)
	}
	if corrob.ConflictStatus != EvidenceConflictStatusCorroborated || corrob.ConflictCount != 0 {
		t.Fatalf("unexpected corroboration status/count: %+v", corrob)
	}
	wantCorrobIDs := []string{"ev-corrob-agg", "ev-corrob-vanguard"}
	if !slices.Equal(corrob.CorroboratingEvidenceIDs, wantCorrobIDs) {
		t.Fatalf("CorroboratingEvidenceIDs = %v, want %v", corrob.CorroboratingEvidenceIDs, wantCorrobIDs)
	}

	assertStoreVerifiesClean(t, st)
}

func TestEvidenceModelConfidenceZeroWeightSwapByteIdentical(t *testing.T) {
	ctx := context.Background()

	runScenario := func(confA, confB int) ([]byte, string, string) {
		h, _ := openDataSourceTestHousehold(t, "memory")
		fix := seedEvidenceTestHousehold(t, h)
		policyRef := mustFormatEvidenceTarget(t, EvidenceTargetPolicy, fix.policyID)
		acctRef := mustFormatEvidenceTarget(t, EvidenceTargetAccount, fix.accountID)

		// Financial Case 1: Policy coverageAmount LLM vs OCR competing unverified extractions.
		evLLM := saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
			ID:                 "ev-llm-cov",
			TargetRef:          policyRef,
			FieldPath:          "/coverageAmount",
			Value:              usdVal(150000000),
			DocumentRefID:      fix.docID,
			Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T10:00:00Z",
			ExtractionMethod:   EvidenceMethodLLMExtraction,
			QualityState:       EvidenceQualityUnverifiedExtraction,
			VerificationStatus: EvidenceVerificationUnverified,
			ModelConfidenceBps: evidenceIntPtr(confA),
		})
		evOCR := saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
			ID:                 "ev-ocr-cov",
			TargetRef:          policyRef,
			FieldPath:          "/coverageAmount",
			Value:              usdVal(125000000),
			DocumentRefID:      fix.docID,
			Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T10:05:00Z",
			ExtractionMethod:   EvidenceMethodOCRExtraction,
			QualityState:       EvidenceQualityUnverifiedExtraction,
			VerificationStatus: EvidenceVerificationUnverified,
			ModelConfidenceBps: evidenceIntPtr(confB),
		})

		// Non-legal quantitative target with competing unverified extractions:
		// modelConfidenceBps must STILL have zero effect (no tie-breaking, no human-approval bypass).
		saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
			ID:                 "ev-acct-llm",
			TargetRef:          acctRef,
			FieldPath:          "/balance",
			Value:              usdVal(20000000),
			DocumentRefID:      fix.docID,
			Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(2), Section: "Summary"},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T10:00:00Z",
			ExtractionMethod:   EvidenceMethodLLMExtraction,
			QualityState:       EvidenceQualityUnverifiedExtraction,
			VerificationStatus: EvidenceVerificationUnverified,
			ModelConfidenceBps: evidenceIntPtr(confA),
		})
		saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
			ID:                 "ev-acct-ocr",
			TargetRef:          acctRef,
			FieldPath:          "/balance",
			Value:              usdVal(19999999),
			DocumentRefID:      fix.docID,
			Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(2), Section: "Summary"},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T10:05:00Z",
			ExtractionMethod:   EvidenceMethodOCRExtraction,
			QualityState:       EvidenceQualityUnverifiedExtraction,
			VerificationStatus: EvidenceVerificationUnverified,
			ModelConfidenceBps: evidenceIntPtr(confB),
		})

		res, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
			AsOf: "2026-06-30",
		})
		if err != nil {
			t.Fatalf("AssessEvidenceConflicts(%d,%d): %v", confA, confB, err)
		}

		// Assert Case 1 exact fields.
		cov := mustFindFieldAssessment(t, res, policyRef, "/coverageAmount")
		if cov.EffectiveState != EffectiveEvidenceConflicting {
			t.Fatalf("cov EffectiveState = %q, want conflicting", cov.EffectiveState)
		}
		if cov.DisagreementDeltaUSD == nil || cov.DisagreementDeltaUSD.Cents() != 25000000 || cov.DisagreementDeltaUSD.String() != "250000.00" {
			t.Fatalf("cov DisagreementDeltaUSD = %v, want 250000.00", cov.DisagreementDeltaUSD)
		}
		if cov.RecommendedWinnerEvidenceID != "" {
			t.Fatalf("cov RecommendedWinnerEvidenceID = %q, want empty", cov.RecommendedWinnerEvidenceID)
		}
		if !cov.RequiresHumanApproval || cov.ConflictStatus != EvidenceConflictStatusHumanApprovalRequired {
			t.Fatalf("cov must require human approval: %+v", cov)
		}

		acct := mustFindFieldAssessment(t, res, acctRef, "/balance")
		if acct.DisagreementDeltaUSD == nil || acct.DisagreementDeltaUSD.Cents() != 1 || acct.DisagreementDeltaUSD.String() != "0.01" {
			t.Fatalf("acct DisagreementDeltaUSD = %v, want 0.01", acct.DisagreementDeltaUSD)
		}
		if acct.RecommendedWinnerEvidenceID != "" || !acct.RequiresHumanApproval {
			t.Fatalf("competing unverified quantitative conflict must have empty winner and require human approval: %+v", acct)
		}

		// Strip only the echoed advisory modelConfidenceBps metadata to verify
		// byte-identical assessment verdicts and observation ordering.
		for i := range res.Fields {
			for j := range res.Fields[i].Observations {
				res.Fields[i].Observations[j].ModelConfidenceBps = nil
			}
		}
		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		return raw, evLLM.Payload.EvidenceDigest, evOCR.Payload.EvidenceDigest
	}

	raw1, digestLLM1, digestOCR1 := runScenario(10000, 5500)
	raw2, digestLLM2, digestOCR2 := runScenario(5500, 10000)

	if !bytes.Equal(raw1, raw2) {
		t.Fatalf("swapping modelConfidenceBps 5500<->10000 changed AssessEvidenceConflicts verdict:\nrun1=%s\nrun2=%s", raw1, raw2)
	}
	if digestLLM1 != digestLLM2 || digestOCR1 != digestOCR2 {
		t.Fatalf("swapping modelConfidenceBps changed evidenceDigest: llm %q vs %q, ocr %q vs %q", digestLLM1, digestLLM2, digestOCR1, digestOCR2)
	}
}

func TestAssessEvidenceConflictsHumanApprovalGates(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "memory")
	fix := seedEvidenceTestHousehold(t, h)
	acctRef, _ := seedConflictAuthoritySources(t, h, fix.accountID)
	policyRef := mustFormatEvidenceTarget(t, EvidenceTargetPolicy, fix.policyID)
	instRef := mustFormatEvidenceTarget(t, EvidenceTargetInstrument, fix.instrumentID)
	ownRef := mustFormatEvidenceTarget(t, EvidenceTargetOwnership, string(fix.ownershipAssetRef))
	mandateRef := mustFormatEvidenceTarget(t, EvidenceTargetMandate, HouseholdMandateDefaultID)
	taxRef := mustFormatEvidenceTarget(t, EvidenceTargetTax, "2025/"+fix.entityID)
	loanRef := mustFormatEvidenceTarget(t, EvidenceTargetLoan, fix.loanID)

	// Second active DocumentRef for unranked verified-doc conflict testing.
	doc2, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		Payload: DocumentRef{
			ID:            "doc-second",
			Kind:          DocumentKindStatement,
			Title:         "Second Statement",
			URI:           "file:///Users/alex/Private/SecondStatement-Canary.pdf",
			SHA256:        strings.Repeat("c", 64),
			EffectiveDate: "2026-06-01",
		},
		EffectiveAt: "2026-06-01",
	})
	if err != nil {
		t.Fatalf("SaveDocumentRef(doc-second): %v", err)
	}

	// 1. Financial Case 2(c): policy beneficiary shareBps conflict (5000 vs 10000 bps).
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-ben-1",
		TargetRef:          policyRef,
		FieldPath:          "/primaryBeneficiaries/0/shareBps",
		Value:              bpsVal(5000),
		DocumentRefID:      fix.docID,
		Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(2)},
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T10:00:00Z",
		ExtractionMethod:   EvidenceMethodManualEntry,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
		VerifiedByEntityID: fix.entityID,
		VerifiedAt:         "2026-06-30T10:01:00Z",
	})
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-ben-2",
		TargetRef:          policyRef,
		FieldPath:          "/primaryBeneficiaries/0/shareBps",
		Value:              bpsVal(10000),
		DocumentRefID:      doc2.Payload.ID,
		Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(2)},
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T10:02:00Z",
		ExtractionMethod:   EvidenceMethodManualEntry,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
		VerifiedByEntityID: fix.entityID,
		VerifiedAt:         "2026-06-30T10:03:00Z",
	})

	// 2. Sensitive fieldPath on non-legal target (account /primaryBeneficiaries/0/shareBps)
	// EVEN WITH strict A1 DataSource rank 10 vs rank 20 -> MUST require human approval!
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-acct-ben-10",
		TargetRef:          acctRef,
		FieldPath:          "/primaryBeneficiaries/0/shareBps",
		Value:              bpsVal(5000),
		DataSourceID:       "vanguard-stmt",
		DataSourceDomain:   DataSourceDomainBalances,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T10:00:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-acct-ben-20",
		TargetRef:          acctRef,
		FieldPath:          "/primaryBeneficiaries/0/shareBps",
		Value:              bpsVal(10000),
		DataSourceID:       "agg-feed",
		DataSourceDomain:   DataSourceDomainBalances,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T10:00:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})

	// 3. Remaining legal/governance/tax target kinds: instrument, ownership, mandate, tax.
	for _, tc := range []struct {
		prefix string
		target EvidenceTargetRef
		path   string
		v1, v2 EvidenceValue
	}{
		{"inst", instRef, "/effectiveDate", dateVal("2024-03-15"), dateVal("2024-03-16")},
		{"own", ownRef, "/currentTitling", strVal("individual"), strVal("revocable_trust")},
		{"mand", mandateRef, "/alertMaterialityUsd", usdVal(3000000), usdVal(3500000)},
		{"tax", taxRef, "/filingStatus", strVal("single"), strVal("married_filing_jointly")},
	} {
		saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
			ID:                 "ev-" + tc.prefix + "-1",
			TargetRef:          tc.target,
			FieldPath:          tc.path,
			Value:              tc.v1,
			DocumentRefID:      fix.docID,
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T10:00:00Z",
			ExtractionMethod:   EvidenceMethodManualEntry,
			QualityState:       EvidenceQualityAuthoritativeObserved,
			VerificationStatus: EvidenceVerificationVerified,
			VerifiedByEntityID: fix.entityID,
			VerifiedAt:         "2026-06-30T10:01:00Z",
		})
		saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
			ID:                 "ev-" + tc.prefix + "-2",
			TargetRef:          tc.target,
			FieldPath:          tc.path,
			Value:              tc.v2,
			DocumentRefID:      doc2.Payload.ID,
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T10:02:00Z",
			ExtractionMethod:   EvidenceMethodManualEntry,
			QualityState:       EvidenceQualityAuthoritativeObserved,
			VerificationStatus: EvidenceVerificationVerified,
			VerifiedByEntityID: fix.entityID,
			VerifiedAt:         "2026-06-30T10:03:00Z",
		})
	}

	// 4. Unranked authoritative_observed tie on quantitative non-legal target (two verified DocumentRefs).
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-unranked-doc-1",
		TargetRef:          acctRef,
		FieldPath:          "/dividendsYtd",
		Value:              usdVal(120000),
		DocumentRefID:      fix.docID,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T10:00:00Z",
		ExtractionMethod:   EvidenceMethodManualEntry,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
		VerifiedByEntityID: fix.entityID,
		VerifiedAt:         "2026-06-30T10:01:00Z",
	})
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-unranked-doc-2",
		TargetRef:          acctRef,
		FieldPath:          "/dividendsYtd",
		Value:              usdVal(125000),
		DocumentRefID:      doc2.Payload.ID,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T10:02:00Z",
		ExtractionMethod:   EvidenceMethodManualEntry,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
		VerifiedByEntityID: fix.entityID,
		VerifiedAt:         "2026-06-30T10:03:00Z",
	})

	// 5. manual_attested vs Tier-1 authoritative_observed on quantitative target -> requiresHumanApproval: true.
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-a1-vs-manual-a1",
		TargetRef:          acctRef,
		FieldPath:          "/costBasis",
		Value:              usdVal(9000000),
		DataSourceID:       "vanguard-stmt",
		DataSourceDomain:   DataSourceDomainBalances,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T10:00:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-a1-vs-manual-human",
		TargetRef:          acctRef,
		FieldPath:          "/costBasis",
		Value:              usdVal(9100000),
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T10:05:00Z",
		ExtractionMethod:   EvidenceMethodManualEntry,
		QualityState:       EvidenceQualityManualAttested,
		VerificationStatus: EvidenceVerificationVerified,
		VerifiedByEntityID: fix.entityID,
		VerifiedAt:         "2026-06-30T10:06:00Z",
	})

	// 6. Financial Case 3: Unverified newer-date OCR challenge against verified baseline.
	saveTestEvidence(t, h, "2026-05-31", EvidenceRef{
		ID:                 "ev-loan-may-bal",
		TargetRef:          loanRef,
		FieldPath:          "/remainingBalance",
		Value:              usdVal(31245018),
		DocumentRefID:      fix.docID,
		EffectiveDate:      "2026-05-31",
		ObservedAt:         "2026-05-31T12:00:00Z",
		ExtractionMethod:   EvidenceMethodManualEntry,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
		VerifiedByEntityID: fix.entityID,
		VerifiedAt:         "2026-05-31T12:05:00Z",
	})
	evLoanJuneOCR := saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-loan-june-ocr-bal",
		TargetRef:          loanRef,
		FieldPath:          "/remainingBalance",
		Value:              usdVal(3124502),
		DocumentRefID:      doc2.Payload.ID,
		Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Balance Summary"},
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T12:00:00Z",
		ExtractionMethod:   EvidenceMethodOCRExtraction,
		QualityState:       EvidenceQualityUnverifiedExtraction,
		VerificationStatus: EvidenceVerificationUnverified,
		ModelConfidenceBps: evidenceIntPtr(9900),
	})

	res, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
		AsOf: "2026-06-30",
	})
	if err != nil {
		t.Fatalf("AssessEvidenceConflicts: %v", err)
	}

	// Verify every single case enforces requiresHumanApproval: true.
	ben := mustFindFieldAssessment(t, res, policyRef, "/primaryBeneficiaries/0/shareBps")
	if !ben.RequiresHumanApproval || ben.DisagreementDeltaBps == nil || *ben.DisagreementDeltaBps != 5000 {
		t.Fatalf("policy beneficiary conflict mismatch: %+v", ben)
	}
	if !slices.Contains(ben.HumanApprovalReasons, humanApprovalReasonLegalGovernanceTaxTarget) ||
		!slices.Contains(ben.HumanApprovalReasons, humanApprovalReasonSensitiveFieldPath) {
		t.Fatalf("expected legal target + sensitive fieldPath reasons, got %v", ben.HumanApprovalReasons)
	}

	acctBen := mustFindFieldAssessment(t, res, acctRef, "/primaryBeneficiaries/0/shareBps")
	if !acctBen.RequiresHumanApproval || acctBen.ConflictStatus != EvidenceConflictStatusHumanApprovalRequired {
		t.Fatalf("sensitive fieldPath on account must require human approval even with A1 ranks: %+v", acctBen)
	}
	if !slices.Contains(acctBen.HumanApprovalReasons, humanApprovalReasonSensitiveFieldPath) {
		t.Fatalf("expected sensitive_field_path reason, got %v", acctBen.HumanApprovalReasons)
	}

	for _, tc := range []struct {
		target EvidenceTargetRef
		path   string
	}{
		{instRef, "/effectiveDate"},
		{ownRef, "/currentTitling"},
		{mandateRef, "/alertMaterialityUsd"},
		{taxRef, "/filingStatus"},
	} {
		f := mustFindFieldAssessment(t, res, tc.target, tc.path)
		if !f.RequiresHumanApproval || !slices.Contains(f.HumanApprovalReasons, humanApprovalReasonLegalGovernanceTaxTarget) {
			t.Fatalf("(%s, %s) must require human approval for legal/governance/tax target: %+v", tc.target, tc.path, f)
		}
	}

	unranked := mustFindFieldAssessment(t, res, acctRef, "/dividendsYtd")
	if !unranked.RequiresHumanApproval || unranked.RecommendedWinnerEvidenceID != "" ||
		!slices.Contains(unranked.HumanApprovalReasons, humanApprovalReasonUnrankedAuthoritative) {
		t.Fatalf("unranked authoritative doc tie mismatch: %+v", unranked)
	}

	manualConf := mustFindFieldAssessment(t, res, acctRef, "/costBasis")
	if !manualConf.RequiresHumanApproval || !slices.Contains(manualConf.HumanApprovalReasons, humanApprovalReasonManualAttestedConflict) {
		t.Fatalf("manual_attested conflict must require human approval: %+v", manualConf)
	}

	loanChal := mustFindFieldAssessment(t, res, loanRef, "/remainingBalance")
	if loanChal.EffectiveState != EffectiveEvidenceConflicting ||
		loanChal.ConflictCode != EvidenceConflictCodeUnverifiedPendingSupersede ||
		loanChal.IncumbentVerifiedEvidenceID != "ev-loan-may-bal" ||
		!loanChal.RequiresHumanApproval ||
		loanChal.DisagreementDeltaUSD == nil || loanChal.DisagreementDeltaUSD.Cents() != 28120516 || loanChal.DisagreementDeltaUSD.String() != "281205.16" {
		t.Fatalf("Case 3 unverified pending supersession mismatch: %+v", loanChal)
	}

	// Case 3 rejection: rejecting the misread OCR observation clears the conflict cleanly.
	if _, err := h.VerifyEvidenceRef(ctx, VerifyEvidenceRefRequest{
		ID:                 evLoanJuneOCR.Payload.ID,
		Action:             VerifyEvidenceActionReject,
		VerifiedByEntityID: fix.entityID,
		VerifiedAt:         "2026-06-30T14:00:00Z",
		EffectiveAt:        "2026-06-30",
		VerificationNote:   "OCR dropped trailing digit",
		ExpectedRevision:   evLoanJuneOCR.Revision,
	}); err != nil {
		t.Fatalf("VerifyEvidenceRef(reject): %v", err)
	}

	afterReject, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
		AsOf:       "2026-06-30",
		TargetRefs: []EvidenceTargetRef{loanRef},
		FieldPaths: []string{"/remainingBalance"},
	})
	if err != nil {
		t.Fatalf("AssessEvidenceConflicts after reject: %v", err)
	}
	loanClean := mustFindFieldAssessment(t, afterReject, loanRef, "/remainingBalance")
	if loanClean.EffectiveState != EffectiveEvidenceAuthoritativeObserved || loanClean.ConflictCount != 0 || loanClean.ConflictStatus != EvidenceConflictStatusNone {
		t.Fatalf("expected clean verified incumbent after rejecting bad OCR, got %+v", loanClean)
	}
	if len(loanClean.Observations) != 1 || loanClean.Observations[0].EvidenceID != "ev-loan-may-bal" {
		t.Fatalf("expected sole incumbent ev-loan-may-bal, got %+v", loanClean.Observations)
	}

	assertStoreVerifiesClean(t, st)
}

func TestAssessEvidenceConflictsSourceRecordProjection(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "sqlite")
	fix := seedEvidenceTestHousehold(t, h)
	acctRef, srcAcctRef := seedConflictAuthoritySources(t, h, fix.accountID)

	// Ingest an authoritative A1 valuation from vanguard-stmt (rank 10, $142,387.43).
	bal10 := USDFromCents(14238743)
	ingestRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:   "vanguard-stmt",
		ImportedAt: "2026-06-30T12:00:00Z",
		AccountValuations: []NormalizedAccountValuation{
			{
				ExternalRecordID: "vg-val-2026-06-30",
				TargetRef:        srcAcctRef,
				EffectiveDate:    "2026-06-30",
				ObservedAt:       "2026-06-30T11:55:00Z",
				Balance:          bal10,
			},
		},
	})
	if err != nil {
		t.Fatalf("IngestNormalizedBatch: %v", err)
	}
	if len(ingestRes.Items) != 1 || ingestRes.Items[0].SourceRecordID == "" {
		t.Fatalf("unexpected ingest items: %+v", ingestRes.Items)
	}
	srID := ingestRes.Items[0].SourceRecordID

	// Persist a competing rank-20 EvidenceRef ($142,387.42) — NO EvidenceRef written for vanguard-stmt.
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-agg-only",
		TargetRef:          acctRef,
		FieldPath:          "/balance",
		Value:              usdVal(14238742),
		DataSourceID:       "agg-feed",
		DataSourceDomain:   DataSourceDomainBalances,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T12:05:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})

	// Default includeSourceRecords=true projects A1 SourceRecord.FieldProvenance read-only.
	withSrc, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
		AsOf:       "2026-06-30",
		TargetRefs: []EvidenceTargetRef{acctRef},
		FieldPaths: []string{"/balance"},
	})
	if err != nil {
		t.Fatalf("AssessEvidenceConflicts(withSourceRecords): %v", err)
	}
	bal := mustFindFieldAssessment(t, withSrc, acctRef, "/balance")
	if bal.EffectiveState != EffectiveEvidenceConflicting ||
		bal.ConflictStatus != EvidenceConflictStatusAuthorityResolvable ||
		bal.DisagreementDeltaUSD == nil || bal.DisagreementDeltaUSD.Cents() != 1 || bal.DisagreementDeltaUSD.String() != "0.01" ||
		bal.RecommendedWinnerEvidenceID != "source:"+srID+"/balance" {
		t.Fatalf("expected read-only A1 SourceRecord projection to surface rank-10 $0.01 conflict, got %+v", bal)
	}
	// Verify zero duplicate EvidenceRef rows were written.
	allEvs, err := h.ListEvidenceRefs(ctx, ListEvidenceRefsRequest{})
	if err != nil {
		t.Fatalf("ListEvidenceRefs: %v", err)
	}
	if len(allEvs) != 1 {
		t.Fatalf("read-only assessment must not write EvidenceRef rows; got %d", len(allEvs))
	}

	// includeSourceRecords=false ignores A1 SourceRecord projection.
	incFalse := false
	withoutSrc, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
		AsOf:                 "2026-06-30",
		TargetRefs:           []EvidenceTargetRef{acctRef},
		FieldPaths:           []string{"/balance"},
		IncludeSourceRecords: &incFalse,
	})
	if err != nil {
		t.Fatalf("AssessEvidenceConflicts(withoutSourceRecords): %v", err)
	}
	balNoSrc := mustFindFieldAssessment(t, withoutSrc, acctRef, "/balance")
	if balNoSrc.EffectiveState != EffectiveEvidenceAuthoritativeObserved || balNoSrc.ConflictCount != 0 {
		t.Fatalf("expected single persisted EvidenceRef without A1 projection, got %+v", balNoSrc)
	}

	// When a persisted EvidenceRef references the same SourceRecordID, no duplicate projection is emitted.
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-vanguard-linked",
		TargetRef:          acctRef,
		FieldPath:          "/balance",
		Value:              usdVal(14238743),
		DataSourceID:       "vanguard-stmt",
		DataSourceDomain:   DataSourceDomainBalances,
		SourceRecordID:     srID,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T11:55:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})
	deduped, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
		AsOf:       "2026-06-30",
		TargetRefs: []EvidenceTargetRef{acctRef},
		FieldPaths: []string{"/balance"},
	})
	if err != nil {
		t.Fatalf("AssessEvidenceConflicts(deduped): %v", err)
	}
	balDedup := mustFindFieldAssessment(t, deduped, acctRef, "/balance")
	if len(balDedup.Observations) != 2 {
		t.Fatalf("expected 2 deduplicated observations (no duplicate A1 projection), got %d: %+v", len(balDedup.Observations), balDedup.Observations)
	}
	if balDedup.RecommendedWinnerEvidenceID != "ev-vanguard-linked" {
		t.Fatalf("RecommendedWinnerEvidenceID = %q, want ev-vanguard-linked", balDedup.RecommendedWinnerEvidenceID)
	}

	// Verify that superseding an EvidenceRef linked to a SourceRecordID does NOT
	// resurrect the adjudicated SourceRecord as a read-only A1 projection.
	evVanguardLinked, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: "ev-vanguard-linked"})
	if err != nil {
		t.Fatalf("GetEvidenceRef(ev-vanguard-linked): %v", err)
	}
	evAggOnly, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: "ev-agg-only"})
	if err != nil {
		t.Fatalf("GetEvidenceRef(ev-agg-only): %v", err)
	}
	resolvedOverride, err := h.ResolveEvidenceConflict(ctx, ResolveEvidenceConflictRequest{
		TargetRef:          acctRef,
		FieldPath:          "/balance",
		EffectiveDate:      "2026-06-30",
		WinningEvidenceID:  "ev-agg-only",
		ResolutionPolicy:   EvidenceResolutionPolicyHumanApproval,
		ResolvedByEntityID: fix.entityID,
		ResolvedAt:         "2026-07-02T12:00:00Z",
		Reason:             "Human override choosing agg-feed over custodian record",
		ExpectedRevisions: map[string]Revision{
			"ev-vanguard-linked": evVanguardLinked.Revision,
			"ev-agg-only":        evAggOnly.Revision,
		},
	})
	if err != nil {
		t.Fatalf("ResolveEvidenceConflict(human override): %v", err)
	}
	if resolvedOverride.RemainingAssessment == nil ||
		resolvedOverride.RemainingAssessment.EffectiveState != EffectiveEvidenceAuthoritativeObserved ||
		resolvedOverride.RemainingAssessment.ConflictCount != 0 ||
		len(resolvedOverride.RemainingAssessment.Observations) != 1 ||
		resolvedOverride.RemainingAssessment.Observations[0].EvidenceID != "ev-agg-only" {
		t.Fatalf("superseded SourceRecord-backed EvidenceRef resurrected as conflict: %+v", resolvedOverride.RemainingAssessment)
	}

	assertStoreVerifiesClean(t, st)
}

func TestEvidenceDriftDocumentSHA256UpdateAndArchive(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "sqlite")
	fix := seedEvidenceTestHousehold(t, h)
	instRef := mustFormatEvidenceTarget(t, EvidenceTargetInstrument, fix.instrumentID)

	// Financial Case 4: Trust DocumentRef initially at sha256=aaa...
	docTrust, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		Payload: DocumentRef{
			ID:            "doc-trust-1",
			Kind:          DocumentKindTrust,
			Title:         "Rivera Family Trust",
			URI:           "file:///Users/alex/Private/RiveraTrust-Canary.pdf",
			SHA256:        testEvidenceSHA256A,
			EffectiveDate: "2024-03-15",
		},
		EffectiveAt: "2026-06-01",
	})
	if err != nil {
		t.Fatalf("SaveDocumentRef(doc-trust-1): %v", err)
	}
	evTrust := saveTestEvidence(t, h, "2026-06-01", EvidenceRef{
		ID:                 "ev-trust-date",
		TargetRef:          instRef,
		FieldPath:          "/effectiveDate",
		Value:              dateVal("2024-03-15"),
		DocumentRefID:      docTrust.Payload.ID,
		Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Article I"},
		EffectiveDate:      "2024-03-15",
		ObservedAt:         "2026-06-01T12:00:00Z",
		ExtractionMethod:   EvidenceMethodOCRExtraction,
		QualityState:       EvidenceQualityUnverifiedExtraction,
		VerificationStatus: EvidenceVerificationUnverified,
	})

	// Before SHA-256 update: zero drift.
	pre, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
		AsOf:       "2026-06-15",
		TargetRefs: []EvidenceTargetRef{instRef},
		FieldPaths: []string{"/effectiveDate"},
	})
	if err != nil {
		t.Fatalf("AssessEvidenceConflicts(pre-drift): %v", err)
	}
	if pre.Fields[0].DocumentDigestDrift || len(pre.Fields[0].DriftEvidenceIDs) != 0 {
		t.Fatalf("expected no drift before doc update: %+v", pre.Fields[0])
	}

	// Update doc-trust-1 SHA-256 from aaa... to bbb... effective 2026-07-01.
	updatedPayload := docTrust.Payload
	updatedPayload.SHA256 = testEvidenceSHA256B
	docTrustV2, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		Payload:          updatedPayload,
		EffectiveAt:      "2026-07-01",
		ExpectedRevision: docTrust.Revision,
	})
	if err != nil {
		t.Fatalf("SaveDocumentRef(sha256 bbb): %v", err)
	}

	// Post-update at 2026-07-01: deterministic documentDigestDrift=true without filesystem access.
	postUpdate, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
		AsOf:       "2026-07-01",
		TargetRefs: []EvidenceTargetRef{instRef},
		FieldPaths: []string{"/effectiveDate"},
	})
	if err != nil {
		t.Fatalf("AssessEvidenceConflicts(post-update): %v", err)
	}
	fPost := postUpdate.Fields[0]
	if !fPost.DocumentDigestDrift || !slices.Equal(fPost.DriftEvidenceIDs, []string{evTrust.Payload.ID}) || fPost.ConflictCode != EvidenceConflictCodeDocumentDigestDrift {
		t.Fatalf("expected documentDigestDrift after SHA-256 update, got %+v", fPost)
	}
	if postUpdate.Summary.DocumentDigestDriftFields != 1 {
		t.Fatalf("Summary.DocumentDigestDriftFields = %d, want 1", postUpdate.Summary.DocumentDigestDriftFields)
	}

	// Historical replay at 2026-06-15 (before doc update): still zero drift!
	histReplay, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
		AsOf:       "2026-06-15",
		TargetRefs: []EvidenceTargetRef{instRef},
		FieldPaths: []string{"/effectiveDate"},
	})
	if err != nil {
		t.Fatalf("AssessEvidenceConflicts(historical replay): %v", err)
	}
	if histReplay.Fields[0].DocumentDigestDrift {
		t.Fatalf("historical replay before doc update must have zero drift: %+v", histReplay.Fields[0])
	}

	// Restore SHA-256 to aaa... on 2026-07-05, then archive doc-trust-1 on 2026-07-10.
	restoredPayload := docTrustV2.Payload
	restoredPayload.SHA256 = testEvidenceSHA256A
	docTrustV3, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		Payload:          restoredPayload,
		EffectiveAt:      "2026-07-05",
		ExpectedRevision: docTrustV2.Revision,
	})
	if err != nil {
		t.Fatalf("SaveDocumentRef(restore aaa): %v", err)
	}
	if _, err := h.ArchiveDocumentRef(ctx, ArchiveDocumentRefRequest{
		ID:               docTrustV3.Payload.ID,
		EffectiveAt:      "2026-07-10",
		ExpectedRevision: docTrustV3.Revision,
	}); err != nil {
		t.Fatalf("ArchiveDocumentRef: %v", err)
	}

	// At 2026-07-10 (archived DocumentRef): documentDigestDrift=true.
	postArchive, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
		AsOf:       "2026-07-10",
		TargetRefs: []EvidenceTargetRef{instRef},
		FieldPaths: []string{"/effectiveDate"},
	})
	if err != nil {
		t.Fatalf("AssessEvidenceConflicts(post-archive): %v", err)
	}
	if !postArchive.Fields[0].DocumentDigestDrift || !slices.Equal(postArchive.Fields[0].DriftEvidenceIDs, []string{evTrust.Payload.ID}) {
		t.Fatalf("expected documentDigestDrift after archiving DocumentRef, got %+v", postArchive.Fields[0])
	}

	// Verify local URI canary NEVER leaked anywhere.
	raw, err := json.Marshal(postArchive)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(raw), "RiveraTrust-Canary") || strings.Contains(string(raw), "file:///") {
		t.Fatalf("DocumentRef URI leaked in assessment output: %s", raw)
	}

	assertStoreVerifiesClean(t, st)
}

func TestResolveEvidenceConflictAuthorityPrecedenceCase2(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "sqlite")
	fix := seedEvidenceTestHousehold(t, h)
	acctRef, _ := seedConflictAuthoritySources(t, h, fix.accountID)

	evVanguard := saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-vanguard",
		TargetRef:          acctRef,
		FieldPath:          "/balance",
		Value:              usdVal(14238743),
		DataSourceID:       "vanguard-stmt",
		DataSourceDomain:   DataSourceDomainBalances,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T12:00:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})
	evAgg := saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-agg",
		TargetRef:          acctRef,
		FieldPath:          "/balance",
		Value:              usdVal(14238742),
		DataSourceID:       "agg-feed",
		DataSourceDomain:   DataSourceDomainBalances,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T12:05:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})

	// Case 2(a): Picking lower-authority ev-agg under authority_precedence MUST fail closed (ErrInvalidInput).
	if _, err := h.ResolveEvidenceConflict(ctx, ResolveEvidenceConflictRequest{
		TargetRef:         acctRef,
		FieldPath:         "/balance",
		EffectiveDate:     "2026-06-30",
		WinningEvidenceID: "ev-agg",
		ResolutionPolicy:  EvidenceResolutionPolicyAuthorityPrecedence,
		ResolvedAt:        "2026-07-05T15:00:00Z",
		Reason:            "attempted lower-authority pick",
		ExpectedRevisions: map[string]Revision{
			"ev-vanguard": evVanguard.Revision,
			"ev-agg":      evAgg.Revision,
		},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("lower-authority authority_precedence pick: got %v, want ErrInvalidInput", err)
	}

	// Verify zero writes occurred on rejected resolution.
	checkAgg, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: "ev-agg"})
	if err != nil {
		t.Fatalf("GetEvidenceRef(ev-agg): %v", err)
	}
	if checkAgg.Revision != evAgg.Revision || checkAgg.Payload.VerificationStatus != EvidenceVerificationVerified {
		t.Fatalf("failed resolution mutated ev-agg: %+v", checkAgg)
	}

	// Valid Case 2 resolution: ev-vanguard (rank 10) supersedes ev-agg (rank 20).
	res, err := h.ResolveEvidenceConflict(ctx, ResolveEvidenceConflictRequest{
		TargetRef:         acctRef,
		FieldPath:         "/balance",
		EffectiveDate:     "2026-06-30",
		WinningEvidenceID: "ev-vanguard",
		ResolutionPolicy:  EvidenceResolutionPolicyAuthorityPrecedence,
		ResolvedAt:        "2026-07-05T15:00:00Z",
		Reason:            "Vanguard custodian statement rank 10 supersedes aggregator rank 20",
		ExpectedRevisions: map[string]Revision{
			"ev-vanguard": evVanguard.Revision,
			"ev-agg":      evAgg.Revision,
		},
	})
	if err != nil {
		t.Fatalf("ResolveEvidenceConflict(authority_precedence): %v", err)
	}
	if res.WinningEvidence == nil || res.WinningEvidence.Payload.ID != "ev-vanguard" {
		t.Fatalf("unexpected WinningEvidence: %+v", res.WinningEvidence)
	}
	if res.WinningEvidence.Payload.EvidenceDigest != evVanguard.Payload.EvidenceDigest {
		t.Fatalf("winner evidenceDigest changed")
	}
	if len(res.UpdatedLosers) != 1 {
		t.Fatalf("len(UpdatedLosers) = %d, want 1", len(res.UpdatedLosers))
	}
	loser := res.UpdatedLosers[0]
	if loser.Payload.ID != "ev-agg" ||
		loser.Revision != Revision("2") ||
		loser.Payload.VerificationStatus != EvidenceVerificationSuperseded ||
		loser.Payload.SupersededByEvidenceID != "ev-vanguard" ||
		loser.Payload.EvidenceDigest != evAgg.Payload.EvidenceDigest {
		t.Fatalf("unexpected superseded loser: %+v", loser)
	}
	if res.RemainingAssessment == nil ||
		res.RemainingAssessment.EffectiveState != EffectiveEvidenceAuthoritativeObserved ||
		res.RemainingAssessment.ConflictCount != 0 ||
		res.RemainingAssessment.ConflictStatus != EvidenceConflictStatusNone {
		t.Fatalf("unexpected RemainingAssessment: %+v", res.RemainingAssessment)
	}

	assertStoreVerifiesClean(t, st)
}

func TestResolveEvidenceConflictHumanApprovalPromotionRejectAllAndStageProposal(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "sqlite")
	fix := seedEvidenceTestHousehold(t, h)
	policyRef := mustFormatEvidenceTarget(t, EvidenceTargetPolicy, fix.policyID)

	curPolicy, err := h.GetInsurancePolicy(ctx, fix.policyID)
	if err != nil {
		t.Fatalf("GetInsurancePolicy: %v", err)
	}
	if curPolicy.Payload.CoverageAmount.Cents() != 100000000 {
		t.Fatalf("initial policy coverage = %s, want $1,000,000.00", curPolicy.Payload.CoverageAmount)
	}

	evLLM := saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-pol-llm",
		TargetRef:          policyRef,
		FieldPath:          "/coverageAmount",
		Value:              usdVal(150000000),
		DocumentRefID:      fix.docID,
		Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T10:00:00Z",
		ExtractionMethod:   EvidenceMethodLLMExtraction,
		QualityState:       EvidenceQualityUnverifiedExtraction,
		VerificationStatus: EvidenceVerificationUnverified,
		ModelConfidenceBps: evidenceIntPtr(10000),
	})
	evOCR := saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-pol-ocr",
		TargetRef:          policyRef,
		FieldPath:          "/coverageAmount",
		Value:              usdVal(125000000),
		DocumentRefID:      fix.docID,
		Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T10:05:00Z",
		ExtractionMethod:   EvidenceMethodOCRExtraction,
		QualityState:       EvidenceQualityUnverifiedExtraction,
		VerificationStatus: EvidenceVerificationUnverified,
		ModelConfidenceBps: evidenceIntPtr(5500),
	})

	// 1. authority_precedence MUST fail closed on requiresHumanApproval conflict.
	if _, err := h.ResolveEvidenceConflict(ctx, ResolveEvidenceConflictRequest{
		TargetRef:         policyRef,
		FieldPath:         "/coverageAmount",
		EffectiveDate:     "2026-06-30",
		WinningEvidenceID: "ev-pol-llm",
		ResolutionPolicy:  EvidenceResolutionPolicyAuthorityPrecedence,
		ResolvedAt:        "2026-07-02T10:00:00Z",
		Reason:            "cannot auto-resolve policy conflict",
		ExpectedRevisions: map[string]Revision{
			"ev-pol-llm": evLLM.Revision,
			"ev-pol-ocr": evOCR.Revision,
		},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("authority_precedence on requiresHumanApproval conflict: got %v, want ErrInvalidInput", err)
	}

	// 2. Archived or nonexistent resolvedByEntityId MUST fail closed.
	for _, badEntity := range []string{"does-not-exist", fix.archivedEntityID} {
		if _, err := h.ResolveEvidenceConflict(ctx, ResolveEvidenceConflictRequest{
			TargetRef:          policyRef,
			FieldPath:          "/coverageAmount",
			EffectiveDate:      "2026-06-30",
			WinningEvidenceID:  "ev-pol-llm",
			ResolutionPolicy:   EvidenceResolutionPolicyHumanApproval,
			ResolvedByEntityID: badEntity,
			ResolvedAt:         "2026-07-02T10:00:00Z",
			Reason:             "bad entity check",
			ExpectedRevisions: map[string]Revision{
				"ev-pol-llm": evLLM.Revision,
				"ev-pol-ocr": evOCR.Revision,
			},
		}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("bad resolvedByEntityId %q: got %v, want ErrInvalidInput", badEntity, err)
		}
	}

	// 3. Invalid stageProposal (stale policy revision) MUST roll back atomically with zero evidence writes.
	updatedPolPayload := curPolicy.Payload
	updatedPolPayload.CoverageAmount = USDFromCents(150000000)
	rawPolPayload, err := json.Marshal(updatedPolPayload)
	if err != nil {
		t.Fatalf("marshal policy payload: %v", err)
	}
	if _, err := h.ResolveEvidenceConflict(ctx, ResolveEvidenceConflictRequest{
		TargetRef:           policyRef,
		FieldPath:           "/coverageAmount",
		EffectiveDate:       "2026-06-30",
		WinningEvidenceID:   "ev-pol-llm",
		ResolutionPolicy:    EvidenceResolutionPolicyHumanApproval,
		ResolvedByEntityID:  fix.entityID,
		ResolvedAt:          "2026-07-02T10:00:00Z",
		PromoteQualityState: EvidenceQualityAuthoritativeObserved,
		Reason:              "bad proposal rollback test",
		ExpectedRevisions: map[string]Revision{
			"ev-pol-llm": evLLM.Revision,
			"ev-pol-ocr": evOCR.Revision,
		},
		StageProposal: &StageChangeProposalRequest{
			ID:                  "prop-bad-rev",
			Title:               "Update term policy coverage",
			Summary:             "Bad expectedRevision test",
			SourceDocumentRefID: fix.docID,
			ProposedBy:          fix.entityID,
			EffectiveAt:         "2026-07-02",
			Operations: []ChangeProposalOperation{
				{
					Op:               ChangeProposalOpSaveInsurancePolicy,
					TargetRef:        AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{fix.policyID}},
					ExpectedRevision: Revision("99"),
					Payload:          rawPolPayload,
				},
			},
		},
	}); err == nil {
		t.Fatalf("expected invalid stageProposal to fail and roll back")
	}
	checkLLM, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: "ev-pol-llm"})
	if err != nil {
		t.Fatalf("GetEvidenceRef(ev-pol-llm): %v", err)
	}
	if checkLLM.Revision != Revision("1") || checkLLM.Payload.VerificationStatus != EvidenceVerificationUnverified {
		t.Fatalf("invalid stageProposal failed to roll back evidence mutation: %+v", checkLLM)
	}

	// 4. Valid human_approval resolution + promoteQualityState + atomic C6 ChangeProposal staging.
	resolved, err := h.ResolveEvidenceConflict(ctx, ResolveEvidenceConflictRequest{
		TargetRef:           policyRef,
		FieldPath:           "/coverageAmount",
		EffectiveDate:       "2026-06-30",
		WinningEvidenceID:   "ev-pol-llm",
		ResolutionPolicy:    EvidenceResolutionPolicyHumanApproval,
		ResolvedByEntityID:  fix.entityID,
		ResolvedAt:          "2026-07-02T10:00:00Z",
		PromoteQualityState: EvidenceQualityAuthoritativeObserved,
		LoserAction:         EvidenceLoserActionRejected,
		Reason:              "Verified against original declarations page",
		ExpectedRevisions: map[string]Revision{
			"ev-pol-llm": evLLM.Revision,
			"ev-pol-ocr": evOCR.Revision,
		},
		StageProposal: &StageChangeProposalRequest{
			ID:                  "prop-policy-cov-1500k",
			Title:               "Update term-20y coverage to $1,500,000.00",
			Summary:             "Staged from human-verified declarations evidence",
			SourceDocumentRefID: fix.docID,
			ProposedBy:          fix.entityID,
			EffectiveAt:         "2026-07-02",
			Operations: []ChangeProposalOperation{
				{
					Op:               ChangeProposalOpSaveInsurancePolicy,
					TargetRef:        AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{fix.policyID}},
					ExpectedRevision: curPolicy.Revision,
					Payload:          rawPolPayload,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("ResolveEvidenceConflict(human_approval + stageProposal): %v", err)
	}
	if resolved.WinningEvidence == nil ||
		resolved.WinningEvidence.Revision != Revision("2") ||
		resolved.WinningEvidence.Payload.QualityState != EvidenceQualityAuthoritativeObserved ||
		resolved.WinningEvidence.Payload.VerificationStatus != EvidenceVerificationVerified ||
		resolved.WinningEvidence.Payload.VerifiedByEntityID != fix.entityID ||
		resolved.WinningEvidence.Payload.EvidenceDigest != evLLM.Payload.EvidenceDigest {
		t.Fatalf("unexpected promoted winner: %+v", resolved.WinningEvidence)
	}
	if len(resolved.UpdatedLosers) != 1 ||
		resolved.UpdatedLosers[0].Payload.VerificationStatus != EvidenceVerificationRejected ||
		resolved.UpdatedLosers[0].Payload.VerifiedByEntityID != fix.entityID ||
		resolved.UpdatedLosers[0].Payload.EvidenceDigest != evOCR.Payload.EvidenceDigest {
		t.Fatalf("unexpected rejected loser: %+v", resolved.UpdatedLosers)
	}
	if resolved.StagedProposal == nil ||
		resolved.StagedProposal.Proposal.Payload.Status != ChangeProposalStatusPending ||
		!resolved.StagedProposal.DiffPreview.Valid {
		t.Fatalf("unexpected staged proposal: %+v", resolved.StagedProposal)
	}
	if resolved.RemainingAssessment == nil ||
		resolved.RemainingAssessment.EffectiveState != EffectiveEvidenceAuthoritativeObserved ||
		resolved.RemainingAssessment.ConflictCount != 0 {
		t.Fatalf("unexpected remaining assessment: %+v", resolved.RemainingAssessment)
	}

	// CRITICAL INVARIANT: Canonical policy:term-20y MUST remain untouched at $1,000,000.00!
	afterPolicy, err := h.GetInsurancePolicy(ctx, fix.policyID)
	if err != nil {
		t.Fatalf("GetInsurancePolicy(after): %v", err)
	}
	if afterPolicy.Payload.CoverageAmount.Cents() != 100000000 || afterPolicy.Revision != curPolicy.Revision {
		t.Fatalf("ResolveEvidenceConflict mutated canonical policy directly: %+v", afterPolicy)
	}

	// 5. RejectAll under human_approval rejects all participating records and leaves state "missing".
	propRef := mustFormatEvidenceTarget(t, EvidenceTargetProperty, fix.propertyID)
	evBad1 := saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-bad-1",
		TargetRef:          propRef,
		FieldPath:          "/purchasePrice",
		Value:              usdVal(50000000),
		DocumentRefID:      fix.docID,
		Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T10:00:00Z",
		ExtractionMethod:   EvidenceMethodOCRExtraction,
		QualityState:       EvidenceQualityUnverifiedExtraction,
		VerificationStatus: EvidenceVerificationUnverified,
	})
	evBad2 := saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-bad-2",
		TargetRef:          propRef,
		FieldPath:          "/purchasePrice",
		Value:              usdVal(55000000),
		DocumentRefID:      fix.docID,
		Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T10:05:00Z",
		ExtractionMethod:   EvidenceMethodLLMExtraction,
		QualityState:       EvidenceQualityUnverifiedExtraction,
		VerificationStatus: EvidenceVerificationUnverified,
	})

	rejAll, err := h.ResolveEvidenceConflict(ctx, ResolveEvidenceConflictRequest{
		TargetRef:          propRef,
		FieldPath:          "/purchasePrice",
		EffectiveDate:      "2026-06-30",
		RejectAll:          true,
		ResolutionPolicy:   EvidenceResolutionPolicyHumanApproval,
		ResolvedByEntityID: fix.entityID,
		ResolvedAt:         "2026-07-02T11:00:00Z",
		Reason:             "Both extractions read wrong line item",
		ExpectedRevisions: map[string]Revision{
			"ev-bad-1": evBad1.Revision,
			"ev-bad-2": evBad2.Revision,
		},
	})
	if err != nil {
		t.Fatalf("ResolveEvidenceConflict(rejectAll): %v", err)
	}
	if rejAll.WinningEvidence != nil || len(rejAll.UpdatedLosers) != 2 {
		t.Fatalf("unexpected rejectAll result: %+v", rejAll)
	}
	for _, l := range rejAll.UpdatedLosers {
		if l.Payload.VerificationStatus != EvidenceVerificationRejected {
			t.Fatalf("loser %s status = %q, want rejected", l.Payload.ID, l.Payload.VerificationStatus)
		}
	}
	if rejAll.RemainingAssessment == nil || rejAll.RemainingAssessment.EffectiveState != EffectiveEvidenceMissing {
		t.Fatalf("expected RemainingAssessment effectiveState=missing after rejectAll, got %+v", rejAll.RemainingAssessment)
	}

	assertStoreVerifiesClean(t, st)
}

func TestResolveEvidenceConflictExpectedRevisionsAndConcurrency(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "memory")
	fix := seedEvidenceTestHousehold(t, h)
	acctRef, _ := seedConflictAuthoritySources(t, h, fix.accountID)

	ev1 := saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-race-10",
		TargetRef:          acctRef,
		FieldPath:          "/balance",
		Value:              usdVal(14238743),
		DataSourceID:       "vanguard-stmt",
		DataSourceDomain:   DataSourceDomainBalances,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T12:00:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})
	ev2 := saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-race-20",
		TargetRef:          acctRef,
		FieldPath:          "/balance",
		Value:              usdVal(14238742),
		DataSourceID:       "agg-feed",
		DataSourceDomain:   DataSourceDomainBalances,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T12:05:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})

	// Missing participating EvidenceRef in expectedRevisions -> ErrRevisionConflict.
	if _, err := h.ResolveEvidenceConflict(ctx, ResolveEvidenceConflictRequest{
		TargetRef:         acctRef,
		FieldPath:         "/balance",
		EffectiveDate:     "2026-06-30",
		WinningEvidenceID: "ev-race-10",
		ResolutionPolicy:  EvidenceResolutionPolicyAuthorityPrecedence,
		ResolvedAt:        "2026-07-05T15:00:00Z",
		Reason:            "missing participant revision",
		ExpectedRevisions: map[string]Revision{
			"ev-race-10": ev1.Revision,
		},
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("missing expectedRevision: got %v, want ErrRevisionConflict", err)
	}

	// Stale revision in expectedRevisions -> ErrRevisionConflict.
	if _, err := h.ResolveEvidenceConflict(ctx, ResolveEvidenceConflictRequest{
		TargetRef:         acctRef,
		FieldPath:         "/balance",
		EffectiveDate:     "2026-06-30",
		WinningEvidenceID: "ev-race-10",
		ResolutionPolicy:  EvidenceResolutionPolicyAuthorityPrecedence,
		ResolvedAt:        "2026-07-05T15:00:00Z",
		Reason:            "stale participant revision",
		ExpectedRevisions: map[string]Revision{
			"ev-race-10": ev1.Revision,
			"ev-race-20": Revision("9"),
		},
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale expectedRevision: got %v, want ErrRevisionConflict", err)
	}

	// Concurrent writers + concurrent readers: exactly 1 writer wins, others fail closed cleanly.
	const writers = 6
	const readers = 4
	var wg sync.WaitGroup
	var wins atomic.Int32
	var failures atomic.Int32
	errCh := make(chan error, writers+readers)

	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, err := h.ResolveEvidenceConflict(ctx, ResolveEvidenceConflictRequest{
				TargetRef:         acctRef,
				FieldPath:         "/balance",
				EffectiveDate:     "2026-06-30",
				WinningEvidenceID: "ev-race-10",
				ResolutionPolicy:  EvidenceResolutionPolicyAuthorityPrecedence,
				ResolvedAt:        "2026-07-05T15:00:00Z",
				Reason:            fmt.Sprintf("concurrent resolve %d", idx),
				ExpectedRevisions: map[string]Revision{
					"ev-race-10": ev1.Revision,
					"ev-race-20": ev2.Revision,
				},
			})
			if err == nil {
				wins.Add(1)
				return
			}
			// After the winner commits, late entrants observe either ErrRevisionConflict or ErrInvalidInput ("no active conflict").
			if errors.Is(err, ErrRevisionConflict) || errors.Is(err, ErrInvalidInput) {
				failures.Add(1)
				return
			}
			errCh <- fmt.Errorf("writer %d unexpected err: %w", idx, err)
		}(i)
	}
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
				AsOf:       "2026-07-05",
				TargetRefs: []EvidenceTargetRef{acctRef},
				FieldPaths: []string{"/balance"},
			})
			if err != nil {
				errCh <- fmt.Errorf("reader %d err: %w", idx, err)
				return
			}
			if len(res.Fields) != 1 {
				errCh <- fmt.Errorf("reader %d got %d fields", idx, len(res.Fields))
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	if wins.Load() != 1 || failures.Load() != writers-1 {
		t.Fatalf("concurrent resolve wins=%d failures=%d, want 1 and %d", wins.Load(), failures.Load(), writers-1)
	}

	assertStoreVerifiesClean(t, st)
}

func TestResolveEvidenceConflictCase6BiTemporalReplayAndMonthlyCloseIsolation(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "sqlite")
	seedWorkedCase1Household(t, h)
	acctRef, _ := seedConflictAuthoritySources(t, h, "brok-1")

	// Satisfy all blocking gates for 2026-06 and close month 2026-06 via C7 MonthlyClose.
	saveTestQuote(t, h, "VTI", "250.00", "2026-06-30T20:00:00Z")
	checkingClose := USDFromCents(970000)
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking-1",
		Date:        "2026-06-30",
		Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
		BankClose:   &checkingClose,
	}); err != nil {
		t.Fatalf("FinishBankReconciliation: %v", err)
	}
	if _, err := h.SaveCardStatement(ctx, SaveCardStatementRequest{
		CardID:       "card-1",
		PaymentMonth: "2026-07",
		Amount:       USDFromCents(0),
	}); err != nil {
		t.Fatalf("SaveCardStatement: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(970000), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-06): %v", err)
	}
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{
		Month:         "2026-06",
		AsOf:          "2026-07-02",
		ActorEntityID: "person-alex",
		SourceDocID:   "doc-june-close-2026",
	}); err != nil {
		t.Fatalf("CloseMonth(2026-06): %v", err)
	}

	// Record conflict on 2026-06-30.
	evVanguard := saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-c6-vanguard",
		TargetRef:          acctRef,
		FieldPath:          "/balance",
		Value:              usdVal(14238743),
		DataSourceID:       "vanguard-stmt",
		DataSourceDomain:   DataSourceDomainBalances,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T12:00:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})
	evAgg := saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-c6-agg",
		TargetRef:          acctRef,
		FieldPath:          "/balance",
		Value:              usdVal(14238742),
		DataSourceID:       "agg-feed",
		DataSourceDomain:   DataSourceDomainBalances,
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T12:05:00Z",
		ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
	})

	// Resolve conflict on 2026-07-05.
	resolved, err := h.ResolveEvidenceConflict(ctx, ResolveEvidenceConflictRequest{
		TargetRef:         acctRef,
		FieldPath:         "/balance",
		EffectiveDate:     "2026-06-30",
		WinningEvidenceID: "ev-c6-vanguard",
		ResolutionPolicy:  EvidenceResolutionPolicyAuthorityPrecedence,
		ResolvedAt:        "2026-07-05T15:00:00Z",
		Reason:            "Custodian statement rank 10 wins",
		ExpectedRevisions: map[string]Revision{
			"ev-c6-vanguard": evVanguard.Revision,
			"ev-c6-agg":      evAgg.Revision,
		},
	})
	if err != nil {
		t.Fatalf("ResolveEvidenceConflict: %v", err)
	}

	// Bi-temporal replay at 2026-06-30: pre-resolution conflict is faithfully replayed!
	replayPre, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
		AsOf:       "2026-06-30",
		TargetRefs: []EvidenceTargetRef{acctRef},
		FieldPaths: []string{"/balance"},
	})
	if err != nil {
		t.Fatalf("AssessEvidenceConflicts(2026-06-30): %v", err)
	}
	preField := mustFindFieldAssessment(t, replayPre, acctRef, "/balance")
	if preField.EffectiveState != EffectiveEvidenceConflicting ||
		preField.DisagreementDeltaUSD == nil || preField.DisagreementDeltaUSD.Cents() != 1 || preField.DisagreementDeltaUSD.String() != "0.01" ||
		preField.RecommendedWinnerEvidenceID != "ev-c6-vanguard" {
		t.Fatalf("bi-temporal pre-resolution replay mismatch: %+v", preField)
	}

	// Bi-temporal replay at 2026-07-15: post-resolution clean winner with identical evidenceDigest!
	replayPost, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
		AsOf:       "2026-07-15",
		TargetRefs: []EvidenceTargetRef{acctRef},
		FieldPaths: []string{"/balance"},
	})
	if err != nil {
		t.Fatalf("AssessEvidenceConflicts(2026-07-15): %v", err)
	}
	postField := mustFindFieldAssessment(t, replayPost, acctRef, "/balance")
	if postField.EffectiveState != EffectiveEvidenceAuthoritativeObserved ||
		postField.ConflictCount != 0 ||
		len(postField.Observations) != 1 ||
		postField.Observations[0].EvidenceID != "ev-c6-vanguard" {
		t.Fatalf("bi-temporal post-resolution replay mismatch: %+v", postField)
	}

	// Confirm identical evidenceDigest across pre- and post-resolution revisions.
	preWinner, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: "ev-c6-vanguard", AsOf: "2026-06-30"})
	if err != nil {
		t.Fatalf("GetEvidenceRef(winner pre): %v", err)
	}
	postWinner, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: "ev-c6-vanguard", AsOf: "2026-07-15"})
	if err != nil {
		t.Fatalf("GetEvidenceRef(winner post): %v", err)
	}
	if preWinner.Payload.EvidenceDigest != postWinner.Payload.EvidenceDigest ||
		resolved.UpdatedLosers[0].Payload.EvidenceDigest != evAgg.Payload.EvidenceDigest {
		t.Fatalf("evidenceDigest drifted across resolution replay")
	}

	// Confirm C7 MonthlyClose for 2026-06 has zero drift (changedSinceClose == false).
	closeStatus, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{Month: "2026-06", AsOf: "2026-07-16"})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus: %v", err)
	}
	if closeStatus.ChangedSinceClose {
		t.Fatalf("C11 conflict resolution triggered spurious MonthlyClose drift: %+v", closeStatus)
	}

	assertStoreVerifiesClean(t, st)
}

func TestAssessEvidenceConflictsZeroNetworkImportsAndZeroURILeak(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "evidence_conflicts.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("ParseFile(evidence_conflicts.go): %v", err)
	}
	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if path == "net/http" || strings.HasPrefix(path, "net/") {
			t.Fatalf("C11 production file evidence_conflicts.go must not import %q", path)
		}
	}

	// Also verify canary URI from seedEvidenceTestHousehold never leaks on conflicts or errors.
	ctx := context.Background()
	h, _ := openDataSourceTestHousehold(t, "memory")
	fix := seedEvidenceTestHousehold(t, h)
	policyRef := mustFormatEvidenceTarget(t, EvidenceTargetPolicy, fix.policyID)
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-uri-1",
		TargetRef:          policyRef,
		FieldPath:          "/coverageAmount",
		Value:              usdVal(100000000),
		DocumentRefID:      fix.docID,
		Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T10:00:00Z",
		ExtractionMethod:   EvidenceMethodOCRExtraction,
		QualityState:       EvidenceQualityUnverifiedExtraction,
		VerificationStatus: EvidenceVerificationUnverified,
	})
	saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
		ID:                 "ev-uri-2",
		TargetRef:          policyRef,
		FieldPath:          "/coverageAmount",
		Value:              usdVal(110000000),
		DocumentRefID:      fix.docID,
		Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T10:05:00Z",
		ExtractionMethod:   EvidenceMethodLLMExtraction,
		QualityState:       EvidenceQualityUnverifiedExtraction,
		VerificationStatus: EvidenceVerificationUnverified,
	})

	res, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{AsOf: "2026-06-30"})
	if err != nil {
		t.Fatalf("AssessEvidenceConflicts: %v", err)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(raw), fix.canaryURI) || strings.Contains(string(raw), "SecretDeed-Canary") {
		t.Fatalf("DocumentRef URI leaked in AssessEvidenceConflictsResult: %s", raw)
	}
}
