package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

func saveIntakeTestDoc(t *testing.T, h *Household, id string, kind DocumentKind, sha256Hex, effectiveAt string) VersionedEnvelope[DocumentRef] {
	t.Helper()
	payload := DocumentRef{
		ID:            id,
		Kind:          kind,
		Title:         "Synthetic " + string(kind) + " document " + id,
		URI:           "file:///Users/alex/Private/Canary-" + id + ".pdf",
		SHA256:        sha256Hex,
		EffectiveDate: effectiveAt,
	}
	if kind == DocumentKind1040 || kind == DocumentKindW2 {
		payload.TaxYear = 2025
	}
	saved, err := h.SaveDocumentRef(context.Background(), SaveDocumentRefRequest{
		Payload:     payload,
		EffectiveAt: effectiveAt,
	})
	if err != nil {
		t.Fatalf("SaveDocumentRef(%s): %v", id, err)
	}
	return saved
}

func TestExtractionIntakeAllEightProfilesAndCompatibility(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, _ := openDataSourceTestHousehold(t, backend)
			fix := seedEvidenceTestHousehold(t, h)
			acctRef, _ := seedConflictAuthoritySources(t, h, fix.accountID)

			// Seed active C2 DocumentRefs covering all 8 profiles (including both
			// paystub/w2 for payroll_record and 1040/w2 for tax_document).
			saveIntakeTestDoc(t, h, "doc-trust", DocumentKindTrust, testEvidenceSHA256A, "2026-06-01")
			saveIntakeTestDoc(t, h, "doc-will", DocumentKindWill, testEvidenceSHA256A, "2026-06-01")
			saveIntakeTestDoc(t, h, "doc-deed", DocumentKindDeed, testEvidenceSHA256A, "2026-06-01")
			saveIntakeTestDoc(t, h, "doc-pol", DocumentKindPolicyDec, testEvidenceSHA256A, "2026-06-01")
			saveIntakeTestDoc(t, h, "doc-stmt-brok", DocumentKindStatement, testEvidenceSHA256A, "2026-06-01")
			saveIntakeTestDoc(t, h, "doc-paystub", DocumentKindPaystub, testEvidenceSHA256A, "2026-06-01")
			saveIntakeTestDoc(t, h, "doc-w2", DocumentKindW2, testEvidenceSHA256A, "2026-06-01")
			saveIntakeTestDoc(t, h, "doc-1040", DocumentKind1040, testEvidenceSHA256A, "2026-06-01")
			saveIntakeTestDoc(t, h, "doc-stmt-loan", DocumentKindStatement, testEvidenceSHA256A, "2026-06-01")

			// Archived DocumentRef and archived DataSource for negative tests.
			archivedDoc := saveIntakeTestDoc(t, h, "doc-archived", DocumentKindTrust, testEvidenceSHA256A, "2026-06-01")
			if _, err := h.ArchiveDocumentRef(ctx, ArchiveDocumentRefRequest{
				ID:               "doc-archived",
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: archivedDoc.Revision,
			}); err != nil {
				t.Fatalf("ArchiveDocumentRef: %v", err)
			}
			archivedDS, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
				Payload: DataSource{
					ID:               "src-archived",
					Name:             "Archived Source",
					Kind:             DataSourceKindStatementFile,
					ValuationPolicy:  ValuationPolicyObserved,
					SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatalf("SaveDataSource(src-archived): %v", err)
			}
			if _, err := h.ArchiveDataSource(ctx, ArchiveDataSourceRequest{
				ID:               "src-archived",
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: archivedDS.Revision,
			}); err != nil {
				t.Fatalf("ArchiveDataSource: %v", err)
			}

			instRef := mustFormatEvidenceTarget(t, EvidenceTargetInstrument, fix.instrumentID)
			propRef := mustFormatEvidenceTarget(t, EvidenceTargetProperty, fix.propertyID)
			policyRef := mustFormatEvidenceTarget(t, EvidenceTargetPolicy, fix.policyID)
			entityRef := mustFormatEvidenceTarget(t, EvidenceTargetEntity, fix.entityID)
			taxRef := EvidenceTargetRef("tax:2025%2F" + fix.entityID)
			loanRef := mustFormatEvidenceTarget(t, EvidenceTargetLoan, fix.loanID)

			validCases := []struct {
				id           string
				docID        string
				profile      ExtractionDocumentProfile
				dataSourceID string
				method       EvidenceExtractionMethod
				fact         ExtractedFieldFact
			}{
				{
					id:      "intake-01-trust",
					docID:   "doc-trust",
					profile: ExtractionProfileTrust,
					method:  EvidenceMethodLLMExtraction,
					fact: ExtractedFieldFact{
						TargetRef:          instRef,
						FieldPath:          "/effectiveDate",
						Value:              dateVal("2024-03-15"),
						EffectiveDate:      "2024-03-15",
						Locator:            EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Article I"},
						ModelConfidenceBps: evidenceIntPtr(10000),
					},
				},
				{
					id:      "intake-02-will",
					docID:   "doc-will",
					profile: ExtractionProfileWill,
					method:  EvidenceMethodOCRExtraction,
					fact: ExtractedFieldFact{
						TargetRef:          instRef,
						FieldPath:          "/executorName",
						Value:              strVal("Alex Rivera"),
						EffectiveDate:      "2024-03-15",
						Locator:            EvidenceLocator{PageStart: evidenceIntPtr(2), Section: "Article IV"},
						ModelConfidenceBps: evidenceIntPtr(9800),
					},
				},
				{
					id:      "intake-03-deed",
					docID:   "doc-deed",
					profile: ExtractionProfilePropertyDeed,
					method:  EvidenceMethodHybridExtraction,
					fact: ExtractedFieldFact{
						TargetRef:          propRef,
						FieldPath:          "/purchasePrice",
						Value:              usdVal(78500000),
						EffectiveDate:      "2022-05-10",
						Locator:            EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Consideration"},
						ModelConfidenceBps: evidenceIntPtr(9950),
					},
				},
				{
					id:      "intake-04-policy",
					docID:   "doc-pol",
					profile: ExtractionProfileInsurancePolicy,
					method:  EvidenceMethodLLMExtraction,
					fact: ExtractedFieldFact{
						TargetRef:          policyRef,
						FieldPath:          "/annualPremium",
						Value:              usdVal(142575),
						EffectiveDate:      "2026-06-30",
						Locator:            EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
						ModelConfidenceBps: evidenceIntPtr(10000),
					},
				},
				{
					id:           "intake-05-brokerage",
					docID:        "doc-stmt-brok",
					profile:      ExtractionProfileBrokerageStatement,
					dataSourceID: "vanguard-stmt",
					method:       EvidenceMethodStructuredParser,
					fact: ExtractedFieldFact{
						TargetRef:          acctRef,
						FieldPath:          "/balance",
						Value:              usdVal(14238743),
						EffectiveDate:      "2026-06-30",
						Locator:            EvidenceLocator{PageStart: evidenceIntPtr(1), LineOrBox: "Total Value"},
						ModelConfidenceBps: evidenceIntPtr(10000),
					},
				},
				{
					id:      "intake-06a-payroll-paystub",
					docID:   "doc-paystub",
					profile: ExtractionProfilePayrollRecord,
					method:  EvidenceMethodStructuredParser,
					fact: ExtractedFieldFact{
						TargetRef:     entityRef,
						FieldPath:     "/grossPay",
						Value:         usdVal(625000),
						EffectiveDate: "2026-06-30",
						Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1), LineOrBox: "Gross Earnings"},
					},
				},
				{
					id:      "intake-06b-payroll-w2",
					docID:   "doc-w2",
					profile: ExtractionProfilePayrollRecord,
					method:  EvidenceMethodOCRExtraction,
					fact: ExtractedFieldFact{
						TargetRef:     entityRef,
						FieldPath:     "/ytdWages",
						Value:         usdVal(15000000),
						EffectiveDate: "2025-12-31",
						Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1), LineOrBox: "Box 1"},
					},
				},
				{
					id:      "intake-07a-tax-1040",
					docID:   "doc-1040",
					profile: ExtractionProfileTaxDocument,
					method:  EvidenceMethodStructuredParser,
					fact: ExtractedFieldFact{
						TargetRef:     taxRef,
						FieldPath:     "/adjustedGrossIncome",
						Value:         usdVal(14850000),
						EffectiveDate: "2025-12-31",
						Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1), LineOrBox: "Line 11"},
					},
				},
				{
					id:      "intake-07b-tax-w2",
					docID:   "doc-w2",
					profile: ExtractionProfileTaxDocument,
					method:  EvidenceMethodManualEntry,
					fact: ExtractedFieldFact{
						TargetRef:     taxRef,
						FieldPath:     "/federalWithholding",
						Value:         usdVal(2415000),
						EffectiveDate: "2025-12-31",
						Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1), LineOrBox: "Box 2"},
					},
				},
				{
					id:      "intake-08-loan",
					docID:   "doc-stmt-loan",
					profile: ExtractionProfileLoanStatement,
					method:  EvidenceMethodOCRExtraction,
					fact: ExtractedFieldFact{
						TargetRef:          loanRef,
						FieldPath:          "/remainingBalance",
						Value:              usdVal(31245018),
						EffectiveDate:      "2026-06-30",
						Locator:            EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Principal Summary"},
						ModelConfidenceBps: evidenceIntPtr(10000),
					},
				},
			}

			for _, tc := range validCases {
				res, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
					ID:               tc.id,
					DocumentRefID:    tc.docID,
					DocumentProfile:  tc.profile,
					DataSourceID:     tc.dataSourceID,
					ExtractionMethod: tc.method,
					ExtractionAgent:  "test-extractor-v1",
					Completeness:     IntakeCompletenessComplete,
					ObservedAt:       "2026-06-30T15:00:00Z",
					Facts:            []ExtractedFieldFact{tc.fact},
				})
				if err != nil {
					t.Fatalf("IntakeDocumentExtraction(%s, profile=%s): %v", tc.id, tc.profile, err)
				}
				if res.Status != ExtractionIntakeStatusCreated {
					t.Fatalf("%s: status = %q, want %q", tc.id, res.Status, ExtractionIntakeStatusCreated)
				}
				if res.DryRun {
					t.Fatalf("%s: expected dryRun=false", tc.id)
				}
				if res.CreatedEvidenceCount != 1 || res.DuplicateFactCount != 0 || len(res.CreatedEvidenceRefs) != 1 {
					t.Fatalf("%s: unexpected counts created=%d dup=%d len=%d", tc.id, res.CreatedEvidenceCount, res.DuplicateFactCount, len(res.CreatedEvidenceRefs))
				}
				ev := res.CreatedEvidenceRefs[0].Payload
				if ev.QualityState != EvidenceQualityUnverifiedExtraction {
					t.Fatalf("%s: qualityState = %q, want unverified_extraction", tc.id, ev.QualityState)
				}
				if ev.VerificationStatus != EvidenceVerificationUnverified {
					t.Fatalf("%s: verificationStatus = %q, want unverified", tc.id, ev.VerificationStatus)
				}
				if ev.DocumentSHA256 != testEvidenceSHA256A || ev.IntakeID != tc.id || ev.EvidenceDigest == "" {
					t.Fatalf("%s: unexpected provenance fields: %+v", tc.id, ev)
				}
				got, err := h.GetExtractionIntake(ctx, GetExtractionIntakeRequest{ID: tc.id})
				if err != nil {
					t.Fatalf("GetExtractionIntake(%s): %v", tc.id, err)
				}
				if got.Payload.ID != tc.id || got.Payload.DocumentProfile != tc.profile || got.Payload.DataSourceID != tc.dataSourceID {
					t.Fatalf("GetExtractionIntake(%s) mismatch: %+v", tc.id, got.Payload)
				}
			}

			// Verify all 8 profile/DocumentKind mismatches fail closed with ErrInvalidInput.
			mismatches := []struct {
				profile ExtractionDocumentProfile
				docID   string
			}{
				{ExtractionProfileTrust, "doc-1040"},
				{ExtractionProfileWill, "doc-trust"},
				{ExtractionProfilePropertyDeed, "doc-pol"},
				{ExtractionProfileInsurancePolicy, "doc-stmt-brok"},
				{ExtractionProfileBrokerageStatement, "doc-w2"},
				{ExtractionProfilePayrollRecord, "doc-1040"},
				{ExtractionProfileTaxDocument, "doc-paystub"},
				{ExtractionProfileLoanStatement, "doc-deed"},
			}
			for i, mm := range mismatches {
				_, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
					ID:               fmt.Sprintf("intake-mismatch-%d", i),
					DocumentRefID:    mm.docID,
					DocumentProfile:  mm.profile,
					ExtractionMethod: EvidenceMethodOCRExtraction,
					ExtractionAgent:  "test-extractor-v1",
					Completeness:     IntakeCompletenessPartial,
					ObservedAt:       "2026-06-30T15:00:00Z",
					Facts: []ExtractedFieldFact{{
						TargetRef:     instRef,
						FieldPath:     "/effectiveDate",
						Value:         dateVal("2024-03-15"),
						EffectiveDate: "2024-03-15",
						Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1)},
					}},
				})
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("mismatch (%s vs %s): err = %v, want ErrInvalidInput", mm.profile, mm.docID, err)
				}
			}

			// Nonexistent or archived DocumentRef / DataSource fail closed with ErrInvalidInput.
			badRefCases := []struct {
				name         string
				docID        string
				dataSourceID string
			}{
				{"missing_doc", "doc-missing", ""},
				{"archived_doc", "doc-archived", ""},
				{"missing_ds", "doc-trust", "src-missing"},
				{"archived_ds", "doc-trust", "src-archived"},
			}
			for _, tc := range badRefCases {
				_, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
					ID:               "intake-bad-" + tc.name,
					DocumentRefID:    tc.docID,
					DocumentProfile:  ExtractionProfileTrust,
					DataSourceID:     tc.dataSourceID,
					ExtractionMethod: EvidenceMethodOCRExtraction,
					ExtractionAgent:  "test-extractor-v1",
					Completeness:     IntakeCompletenessPartial,
					ObservedAt:       "2026-06-30T15:00:00Z",
					Facts: []ExtractedFieldFact{{
						TargetRef:     instRef,
						FieldPath:     "/effectiveDate",
						Value:         dateVal("2024-03-15"),
						EffectiveDate: "2024-03-15",
						Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1)},
					}},
				})
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("%s: err = %v, want ErrInvalidInput", tc.name, err)
				}
			}

			// Full household storage integrity check passes cleanly.
			ver, err := h.Verify(ctx)
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if !ver.Valid || len(ver.Issues) != 0 {
				t.Fatalf("Verify failed: %+v", ver)
			}
		})
	}
}

func TestDocumentExtractionCase1ModelConfidenceAndStagedProposal(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, _ := openDataSourceTestHousehold(t, backend)
			fix := seedEvidenceTestHousehold(t, h)
			policyRef := mustFormatEvidenceTarget(t, EvidenceTargetPolicy, fix.policyID)

			docPol := saveIntakeTestDoc(t, h, "doc-policy-2026", DocumentKindPolicyDec, testEvidenceSHA256A, "2026-06-01")
			beforePolicy, err := h.GetInsurancePolicy(ctx, fix.policyID)
			if err != nil {
				t.Fatalf("GetInsurancePolicy(before): %v", err)
			}
			beforePolicyBytes, err := json.Marshal(beforePolicy)
			if err != nil {
				t.Fatalf("marshal beforePolicy: %v", err)
			}

			// Prepare staged C6 ChangeProposal updating coverageAmount from $1,000,000.00 -> $1,500,000.00.
			updatedPolicy := beforePolicy.Payload
			updatedPolicy.CoverageAmount = USDFromCents(150000000)
			updatedPolicyRaw, err := json.Marshal(updatedPolicy)
			if err != nil {
				t.Fatalf("marshal updatedPolicy: %v", err)
			}

			// Case 1: LLM extractor submits modelConfidenceBps == 10000 with staged C6 proposal.
			res1, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-policy-llm-1",
				DocumentRefID:    docPol.Payload.ID,
				DocumentProfile:  ExtractionProfileInsurancePolicy,
				ExtractionMethod: EvidenceMethodLLMExtraction,
				ExtractionAgent:  "external-llm-v2",
				Completeness:     IntakeCompletenessComplete,
				ObservedAt:       "2026-06-30T14:00:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:          policyRef,
						FieldPath:          "/coverageAmount",
						Value:              usdVal(150000000),
						EffectiveDate:      "2026-06-30",
						Locator:            EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
						ModelConfidenceBps: evidenceIntPtr(10000),
					},
					{
						TargetRef:          policyRef,
						FieldPath:          "/annualPremium",
						Value:              usdVal(142575),
						EffectiveDate:      "2026-06-30",
						Locator:            EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
						ModelConfidenceBps: evidenceIntPtr(10000),
					},
				},
				ProposedChanges: &ExtractionStagedProposal{
					ID:          "prop-policy-extract-1",
					Title:       "Update term-20y coverage from declarations extraction",
					ProposedBy:  "external-llm-v2",
					EffectiveAt: "2026-06-30",
					Operations: []ChangeProposalOperation{
						{
							Op: ChangeProposalOpSaveInsurancePolicy,
							TargetRef: AuditLogTargetRef{
								Domain:   "insurance-policy",
								KeyParts: []string{fix.policyID},
							},
							ExpectedRevision: beforePolicy.Revision,
							EffectiveAt:      "2026-06-30",
							Payload:          json.RawMessage(updatedPolicyRaw),
						},
					},
				},
			})
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction(Case 1): %v", err)
			}
			if res1.Status != ExtractionIntakeStatusCreated || res1.CreatedEvidenceCount != 2 {
				t.Fatalf("unexpected res1: status=%q created=%d", res1.Status, res1.CreatedEvidenceCount)
			}
			for _, env := range res1.CreatedEvidenceRefs {
				if env.Payload.QualityState != EvidenceQualityUnverifiedExtraction || env.Payload.VerificationStatus != EvidenceVerificationUnverified {
					t.Fatalf("modelConfidenceBps=10000 must still persist unverified_extraction/unverified, got %+v", env.Payload)
				}
				if env.Payload.ModelConfidenceBps == nil || *env.Payload.ModelConfidenceBps != 10000 {
					t.Fatalf("expected advisory modelConfidenceBps=10000 preserved, got %v", env.Payload.ModelConfidenceBps)
				}
			}

			// Canonical insurance policy MUST suffer 0-byte mutation prior to explicit human commit.
			afterPolicy, err := h.GetInsurancePolicy(ctx, fix.policyID)
			if err != nil {
				t.Fatalf("GetInsurancePolicy(after): %v", err)
			}
			afterPolicyBytes, err := json.Marshal(afterPolicy)
			if err != nil {
				t.Fatalf("marshal afterPolicy: %v", err)
			}
			if !bytes.Equal(beforePolicyBytes, afterPolicyBytes) {
				t.Fatalf("canonical policy mutated during IntakeDocumentExtraction:\nbefore=%s\nafter=%s", beforePolicyBytes, afterPolicyBytes)
			}
			if afterPolicy.Payload.CoverageAmount != USDFromCents(100000000) {
				t.Fatalf("canonical coverageAmount = %s, want $1,000,000.00", afterPolicy.Payload.CoverageAmount)
			}

			// Staged C6 ChangeProposal must be pending with exact RFC 6901 DiffPreview.
			if res1.StagedProposal == nil {
				t.Fatalf("expected non-nil StagedProposal")
			}
			if res1.StagedProposal.Proposal.Payload.Status != ChangeProposalStatusPending {
				t.Fatalf("staged proposal status = %q, want pending", res1.StagedProposal.Proposal.Payload.Status)
			}
			if !res1.StagedProposal.DiffPreview.Valid || len(res1.StagedProposal.DiffPreview.Operations) != 1 {
				t.Fatalf("unexpected DiffPreview: %+v", res1.StagedProposal.DiffPreview)
			}
			foundCoverageDiff := false
			for _, fc := range res1.StagedProposal.DiffPreview.Operations[0].FieldChanges {
				if fc.Pointer == "/coverageAmount/amount" &&
					string(fc.Before) == `"1000000.00"` &&
					string(fc.After) == `"1500000.00"` {
					foundCoverageDiff = true
				}
			}
			if !foundCoverageDiff {
				t.Fatalf("expected RFC 6901 /coverageAmount/amount diff ($1,000,000.00 -> $1,500,000.00) in DiffPreview, got %+v", res1.StagedProposal.DiffPreview.Operations[0].FieldChanges)
			}
			if res1.Intake.Payload.StagedProposalID != "prop-policy-extract-1" {
				t.Fatalf("stagedProposalId = %q, want prop-policy-extract-1", res1.Intake.Payload.StagedProposalID)
			}

			// Case 1 adjacent boundary: second OCR extraction submits $1,250,000.00 (modelConfidenceBps: 5500).
			res2, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-policy-ocr-2",
				DocumentRefID:    docPol.Payload.ID,
				DocumentProfile:  ExtractionProfileInsurancePolicy,
				ExtractionMethod: EvidenceMethodOCRExtraction,
				ExtractionAgent:  "local-ocr-v1",
				Completeness:     IntakeCompletenessPartial,
				ObservedAt:       "2026-06-30T14:10:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:          policyRef,
						FieldPath:          "/coverageAmount",
						Value:              usdVal(125000000),
						EffectiveDate:      "2026-06-30",
						Locator:            EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
						ModelConfidenceBps: evidenceIntPtr(5500),
					},
				},
			})
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction(Case 1 second OCR): %v", err)
			}
			if !res2.ConflictDetected || res2.ConflictCount != 1 || len(res2.Conflicts) != 1 {
				t.Fatalf("expected immediate conflict surfacing, got detected=%v count=%d conflicts=%+v", res2.ConflictDetected, res2.ConflictCount, res2.Conflicts)
			}
			cf := res2.Conflicts[0]
			if cf.EffectiveState != EffectiveEvidenceConflicting ||
				cf.DisagreementDeltaUSD == nil || *cf.DisagreementDeltaUSD != USDFromCents(25000000) ||
				cf.RecommendedWinnerEvidenceID != "" || !cf.RequiresHumanApproval {
				t.Fatalf("unexpected Case 1 conflict assessment: %+v", cf)
			}

			// Bonus invariant: staging a proposal creating a brand-new C1-C5 record allows
			// facts targeting that newly proposed record while keeping canonical DB clean.
			newPolPayload := sampleUmbrellaPolicyPayload("umbrella-proposed-new", fix.entityID, 200000000, docPol.Payload.ID)
			newPolRaw, err := json.Marshal(newPolPayload)
			if err != nil {
				t.Fatalf("marshal newPolPayload: %v", err)
			}
			newPolRef := mustFormatEvidenceTarget(t, EvidenceTargetPolicy, "umbrella-proposed-new")
			resNew, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-new-policy-proposed",
				DocumentRefID:    docPol.Payload.ID,
				DocumentProfile:  ExtractionProfileInsurancePolicy,
				ExtractionMethod: EvidenceMethodLLMExtraction,
				ExtractionAgent:  "external-llm-v2",
				Completeness:     IntakeCompletenessPartial,
				ObservedAt:       "2026-06-30T14:20:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:     newPolRef,
						FieldPath:     "/coverageAmount",
						Value:         usdVal(200000000),
						EffectiveDate: "2026-06-30",
						Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Umbrella"},
					},
				},
				ProposedChanges: &ExtractionStagedProposal{
					ID:          "prop-create-umbrella-new",
					Title:       "Stage newly discovered umbrella policy",
					ProposedBy:  "external-llm-v2",
					EffectiveAt: "2026-06-30",
					Operations: []ChangeProposalOperation{
						{
							Op: ChangeProposalOpSaveInsurancePolicy,
							TargetRef: AuditLogTargetRef{
								Domain:   "insurance-policy",
								KeyParts: []string{"umbrella-proposed-new"},
							},
							EffectiveAt: "2026-06-30",
							Payload:     json.RawMessage(newPolRaw),
						},
					},
				},
			})
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction(new proposed target): %v", err)
			}
			if resNew.CreatedEvidenceCount != 1 || resNew.StagedProposal == nil {
				t.Fatalf("expected created evidence and staged proposal, got %+v", resNew)
			}
			if _, err := h.GetInsurancePolicy(ctx, "umbrella-proposed-new"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("proposed new policy must NOT exist canonically prior to commit, err=%v", err)
			}
		})
	}
}

func TestDocumentExtractionCase3IncorrectOCRIsolationAndRejection(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, _ := openDataSourceTestHousehold(t, backend)
			fix := seedEvidenceTestHousehold(t, h)
			loanRef := mustFormatEvidenceTarget(t, EvidenceTargetLoan, fix.loanID)

			docLoanMay := saveIntakeTestDoc(t, h, "doc-loan-may", DocumentKindStatement, testEvidenceSHA256A, "2026-05-31")
			docLoanJune := saveIntakeTestDoc(t, h, "doc-loan-june", DocumentKindStatement, testEvidenceSHA256B, "2026-06-30")

			// Seed verified May baseline evidence ($312,450.18 / 612 bps).
			saveTestEvidence(t, h, "2026-05-31", EvidenceRef{
				ID:                 "ev-loan-may-bal",
				TargetRef:          loanRef,
				FieldPath:          "/remainingBalance",
				Value:              usdVal(31245018),
				DocumentRefID:      docLoanMay.Payload.ID,
				Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Balance"},
				EffectiveDate:      "2026-05-31",
				ObservedAt:         "2026-05-31T12:00:00Z",
				ExtractionMethod:   EvidenceMethodManualEntry,
				QualityState:       EvidenceQualityAuthoritativeObserved,
				VerificationStatus: EvidenceVerificationVerified,
				VerifiedByEntityID: fix.entityID,
				VerifiedAt:         "2026-05-31T12:05:00Z",
			})
			saveTestEvidence(t, h, "2026-05-31", EvidenceRef{
				ID:                 "ev-loan-may-rate",
				TargetRef:          loanRef,
				FieldPath:          "/interestRateBps",
				Value:              bpsVal(612),
				DocumentRefID:      docLoanMay.Payload.ID,
				Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Rate"},
				EffectiveDate:      "2026-05-31",
				ObservedAt:         "2026-05-31T12:00:00Z",
				ExtractionMethod:   EvidenceMethodManualEntry,
				QualityState:       EvidenceQualityAuthoritativeObserved,
				VerificationStatus: EvidenceVerificationVerified,
				VerifiedByEntityID: fix.entityID,
				VerifiedAt:         "2026-05-31T12:05:00Z",
			})

			loansBefore, err := h.ListLenderLoans(ctx, ListLenderLoansRequest{})
			if err != nil {
				t.Fatalf("ListLenderLoans(before): %v", err)
			}
			loansBeforeRaw, err := json.Marshal(loansBefore)
			if err != nil {
				t.Fatalf("marshal loansBefore: %v", err)
			}

			// Case 3: OCR intake misreads June statement as $31,245.02 and 6125 bps (61.25%).
			res, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-loan-june-bad-ocr",
				DocumentRefID:    docLoanJune.Payload.ID,
				DocumentProfile:  ExtractionProfileLoanStatement,
				ExtractionMethod: EvidenceMethodOCRExtraction,
				ExtractionAgent:  "faulty-ocr-v1",
				Completeness:     IntakeCompletenessComplete,
				ObservedAt:       "2026-06-30T15:00:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:          loanRef,
						FieldPath:          "/remainingBalance",
						Value:              usdVal(3124502),
						EffectiveDate:      "2026-06-30",
						Locator:            EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Balance"},
						ModelConfidenceBps: evidenceIntPtr(9900),
					},
					{
						TargetRef:          loanRef,
						FieldPath:          "/interestRateBps",
						Value:              bpsVal(6125),
						EffectiveDate:      "2026-06-30",
						Locator:            EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Rate"},
						ModelConfidenceBps: evidenceIntPtr(9900),
					},
				},
			})
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction(Case 3): %v", err)
			}
			if !res.ConflictDetected || res.ConflictCount != 2 || len(res.Conflicts) != 2 {
				t.Fatalf("expected 2 conflicts surfaced immediately, got detected=%v count=%d len=%d", res.ConflictDetected, res.ConflictCount, len(res.Conflicts))
			}
			if res.Intake.Payload.ConflictCount != 2 {
				t.Fatalf("persisted intake conflictCount = %d, want 2", res.Intake.Payload.ConflictCount)
			}

			// Canonical loan records MUST remain byte-identical.
			loansAfter, err := h.ListLenderLoans(ctx, ListLenderLoansRequest{})
			if err != nil {
				t.Fatalf("ListLenderLoans(after): %v", err)
			}
			loansAfterRaw, err := json.Marshal(loansAfter)
			if err != nil {
				t.Fatalf("marshal loansAfter: %v", err)
			}
			if !bytes.Equal(loansBeforeRaw, loansAfterRaw) {
				t.Fatalf("canonical lender loan mutated during incorrect OCR intake")
			}

			// Verify both conflicts preserve incumbent verified baseline and exact deltas.
			for _, cf := range res.Conflicts {
				if cf.ConflictCode != EvidenceConflictCodeUnverifiedPendingSupersede || !cf.RequiresHumanApproval {
					t.Fatalf("unexpected Case 3 conflict: %+v", cf)
				}
				switch cf.FieldPath {
				case "/remainingBalance":
					if cf.IncumbentVerifiedEvidenceID != "ev-loan-may-bal" {
						t.Fatalf("incumbent = %q, want ev-loan-may-bal", cf.IncumbentVerifiedEvidenceID)
					}
					if cf.DisagreementDeltaUSD == nil || *cf.DisagreementDeltaUSD != USDFromCents(28120516) {
						t.Fatalf("deltaUSD = %v, want $281,205.16", cf.DisagreementDeltaUSD)
					}
				case "/interestRateBps":
					if cf.IncumbentVerifiedEvidenceID != "ev-loan-may-rate" {
						t.Fatalf("incumbent = %q, want ev-loan-may-rate", cf.IncumbentVerifiedEvidenceID)
					}
					if cf.DisagreementDeltaBps == nil || *cf.DisagreementDeltaBps != 5513 {
						t.Fatalf("deltaBps = %v, want 5513", cf.DisagreementDeltaBps)
					}
				default:
					t.Fatalf("unexpected conflict fieldPath %q", cf.FieldPath)
				}
			}

			// Human rejects both OCR rows via VerifyEvidenceRef -> conflict clears cleanly.
			for _, env := range res.CreatedEvidenceRefs {
				rej, err := h.VerifyEvidenceRef(ctx, VerifyEvidenceRefRequest{
					ID:                 env.Payload.ID,
					Action:             VerifyEvidenceActionReject,
					VerifiedByEntityID: fix.entityID,
					VerifiedAt:         "2026-06-30T16:00:00Z",
					EffectiveAt:        "2026-06-30",
					VerificationNote:   "OCR dropped decimal/digit",
					ExpectedRevision:   env.Revision,
				})
				if err != nil {
					t.Fatalf("VerifyEvidenceRef(reject %s): %v", env.Payload.ID, err)
				}
				if rej.Payload.VerificationStatus != EvidenceVerificationRejected {
					t.Fatalf("expected rejected status, got %q", rej.Payload.VerificationStatus)
				}
			}
			postAssess, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
				AsOf:       "2026-06-30",
				TargetRefs: []EvidenceTargetRef{loanRef},
			})
			if err != nil {
				t.Fatalf("AssessEvidenceConflicts(post-reject): %v", err)
			}
			if postAssess.Summary.ConflictingFields != 0 {
				t.Fatalf("expected 0 conflicts after rejection, got %+v", postAssess)
			}
		})
	}
}

func TestExtractionIntakeCase4PartialDuplicateCrossIntakeAndBiTemporal(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, _ := openDataSourceTestHousehold(t, backend)
			fix := seedEvidenceTestHousehold(t, h)
			instRef := mustFormatEvidenceTarget(t, EvidenceTargetInstrument, fix.instrumentID)

			docTrust := saveIntakeTestDoc(t, h, "doc-trust-1", DocumentKindTrust, testEvidenceSHA256A, "2026-06-01")
			factEffectiveDate := ExtractedFieldFact{
				TargetRef:          instRef,
				FieldPath:          "/effectiveDate",
				Value:              dateVal("2024-03-15"),
				EffectiveDate:      "2024-03-15",
				Locator:            EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Preamble"},
				ModelConfidenceBps: evidenceIntPtr(9500),
			}
			factTrustee := ExtractedFieldFact{
				TargetRef:          instRef,
				FieldPath:          "/trusteeEntityIds/0",
				Value:              strVal(fix.entityID),
				EffectiveDate:      "2024-03-15",
				Locator:            EvidenceLocator{PageStart: evidenceIntPtr(3), Section: "Article II"},
				ModelConfidenceBps: evidenceIntPtr(9200),
			}

			// 1. Initial partial extraction rev 1.
			req1 := IntakeDocumentExtractionRequest{
				ID:                "intake-trust-1",
				EffectiveAt:       "2026-06-30",
				DocumentRefID:     docTrust.Payload.ID,
				DocumentProfile:   ExtractionProfileTrust,
				ExtractionMethod:  EvidenceMethodLLMExtraction,
				ExtractionAgent:   "trust-extractor-v1",
				Completeness:      IntakeCompletenessPartial,
				ObservedAt:        "2026-06-30T15:00:00Z",
				Facts:             []ExtractedFieldFact{factEffectiveDate},
				UnextractedFields: []string{"/trusteeEntityIds/0"},
			}
			res1, err := h.IntakeDocumentExtraction(ctx, req1)
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction(partial rev 1): %v", err)
			}
			if res1.Status != ExtractionIntakeStatusCreated || res1.Intake.Revision != RevisionFromInt64(1) ||
				res1.CreatedEvidenceCount != 1 || res1.DuplicateFactCount != 0 {
				t.Fatalf("unexpected rev 1 result: %+v", res1)
			}
			ev1ID := res1.CreatedEvidenceRefs[0].Payload.ID

			stateAfterRev1, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("State(after rev 1): %v", err)
			}

			// 2. Exact duplicate replay (same id + identical contentDigest, omitted expectedRevision,
			// even with changed advisory modelConfidenceBps -> zero writes, status=duplicate).
			replayReq := req1
			replayReq.Facts = []ExtractedFieldFact{factEffectiveDate}
			replayReq.Facts[0].ModelConfidenceBps = evidenceIntPtr(4200)
			resDup, err := h.IntakeDocumentExtraction(ctx, replayReq)
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction(exact replay): %v", err)
			}
			if resDup.Status != ExtractionIntakeStatusDuplicate ||
				resDup.CreatedEvidenceCount != 0 ||
				resDup.DuplicateFactCount != 1 ||
				len(resDup.CreatedEvidenceRefs) != 0 ||
				resDup.StagedProposal != nil ||
				resDup.Intake.Revision != RevisionFromInt64(1) {
				t.Fatalf("unexpected exact replay result: %+v", resDup)
			}
			stateAfterReplay, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("State(after replay): %v", err)
			}
			if stateAfterReplay.Digest != stateAfterRev1.Digest {
				t.Fatalf("exact duplicate replay mutated household state: %s != %s", stateAfterReplay.Digest, stateAfterRev1.Digest)
			}

			// 2b. Exact duplicate replay WITH ProposedChanges also returns duplicate with zero duplicate proposals.
			beforePol, err := h.GetInsurancePolicy(ctx, fix.policyID)
			if err != nil {
				t.Fatalf("GetInsurancePolicy: %v", err)
			}
			docPol := saveIntakeTestDoc(t, h, "doc-pol-dup", DocumentKindPolicyDec, testEvidenceSHA256A, "2026-06-01")
			polUpdate := beforePol.Payload
			polUpdate.CoverageAmount = USDFromCents(110000000)
			polUpdateRaw, _ := json.Marshal(polUpdate)
			reqWithProp := IntakeDocumentExtractionRequest{
				ID:               "intake-with-prop-dup",
				DocumentRefID:    docPol.Payload.ID,
				DocumentProfile:  ExtractionProfileInsurancePolicy,
				ExtractionMethod: EvidenceMethodOCRExtraction,
				ExtractionAgent:  "ocr-v1",
				Completeness:     IntakeCompletenessComplete,
				ObservedAt:       "2026-06-30T15:00:00Z",
				Facts: []ExtractedFieldFact{{
					TargetRef:     mustFormatEvidenceTarget(t, EvidenceTargetPolicy, fix.policyID),
					FieldPath:     "/coverageAmount",
					Value:         usdVal(110000000),
					EffectiveDate: "2026-06-30",
					Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1)},
				}},
				ProposedChanges: &ExtractionStagedProposal{
					ID:          "prop-dup-replay-1",
					Title:       "Coverage update",
					ProposedBy:  "ocr-v1",
					EffectiveAt: "2026-06-30",
					Operations: []ChangeProposalOperation{{
						Op:               ChangeProposalOpSaveInsurancePolicy,
						TargetRef:        AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{fix.policyID}},
						ExpectedRevision: beforePol.Revision,
						EffectiveAt:      "2026-06-30",
						Payload:          json.RawMessage(polUpdateRaw),
					}},
				},
			}
			if _, err := h.IntakeDocumentExtraction(ctx, reqWithProp); err != nil {
				t.Fatalf("IntakeDocumentExtraction(reqWithProp first): %v", err)
			}
			stateWithProp, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("State(withProp): %v", err)
			}
			resWithPropDup, err := h.IntakeDocumentExtraction(ctx, reqWithProp)
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction(reqWithProp replay): %v", err)
			}
			if resWithPropDup.Status != ExtractionIntakeStatusDuplicate || resWithPropDup.StagedProposal != nil || resWithPropDup.CreatedEvidenceCount != 0 {
				t.Fatalf("unexpected replay with proposal: %+v", resWithPropDup)
			}
			stateWithPropAfter, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("State(withProp after): %v", err)
			}
			if stateWithPropAfter.Digest != stateWithProp.Digest {
				t.Fatalf("exact replay with proposal mutated state")
			}

			// 3. Modified payload with omitted expectedRevision MUST fail closed with ErrAlreadyExists.
			modReq := req1
			modReq.Facts = []ExtractedFieldFact{factEffectiveDate, factTrustee}
			if _, err := h.IntakeDocumentExtraction(ctx, modReq); !errors.Is(err, ErrAlreadyExists) {
				t.Fatalf("modified intake without expectedRevision: err = %v, want ErrAlreadyExists", err)
			}

			// 4. Cross-intake duplicate fact under distinct intake ID reuses existing EvidenceRef ID.
			resCross, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-trust-2",
				EffectiveAt:      "2026-06-30",
				DocumentRefID:    docTrust.Payload.ID,
				DocumentProfile:  ExtractionProfileTrust,
				ExtractionMethod: EvidenceMethodOCRExtraction,
				ExtractionAgent:  "second-ocr-v1",
				Completeness:     IntakeCompletenessPartial,
				ObservedAt:       "2026-06-30T15:30:00Z",
				Facts:            []ExtractedFieldFact{factEffectiveDate},
			})
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction(cross-intake dup): %v", err)
			}
			if resCross.Status != ExtractionIntakeStatusCreated ||
				resCross.CreatedEvidenceCount != 0 ||
				resCross.DuplicateFactCount != 1 ||
				!slices.Equal(resCross.ReusedEvidenceIDs, []string{ev1ID}) ||
				!slices.Equal(resCross.Intake.Payload.ExtractedEvidenceIDs, []string{ev1ID}) {
				t.Fatalf("unexpected cross-intake dedup result: %+v", resCross)
			}

			// 5. Incremental partial-extraction update with valid expectedRevision advances rev 1 -> 2.
			res2, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-trust-1",
				EffectiveAt:      "2026-07-05",
				ExpectedRevision: res1.Intake.Revision,
				DocumentRefID:    docTrust.Payload.ID,
				DocumentProfile:  ExtractionProfileTrust,
				ExtractionMethod: EvidenceMethodLLMExtraction,
				ExtractionAgent:  "trust-extractor-v1",
				Completeness:     IntakeCompletenessComplete,
				ObservedAt:       "2026-07-05T10:00:00Z",
				Facts:            []ExtractedFieldFact{factEffectiveDate, factTrustee},
			})
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction(incremental update): %v", err)
			}
			if res2.Status != ExtractionIntakeStatusUpdated ||
				res2.Intake.Revision != RevisionFromInt64(2) ||
				res2.CreatedEvidenceCount != 1 ||
				res2.DuplicateFactCount != 1 ||
				!slices.Equal(res2.ReusedEvidenceIDs, []string{ev1ID}) ||
				len(res2.Intake.Payload.ExtractedEvidenceIDs) != 2 ||
				res2.Intake.Payload.Completeness != IntakeCompletenessComplete ||
				res2.Intake.Payload.ContentDigest == res1.Intake.Payload.ContentDigest {
				t.Fatalf("unexpected incremental update result: %+v", res2)
			}

			// Stale expectedRevision fails closed with ErrRevisionConflict.
			if _, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-trust-1",
				EffectiveAt:      "2026-07-06",
				ExpectedRevision: res1.Intake.Revision,
				DocumentRefID:    docTrust.Payload.ID,
				DocumentProfile:  ExtractionProfileTrust,
				ExtractionMethod: EvidenceMethodLLMExtraction,
				ExtractionAgent:  "trust-extractor-v1",
				Completeness:     IntakeCompletenessComplete,
				ObservedAt:       "2026-07-06T10:00:00Z",
				Facts:            []ExtractedFieldFact{factTrustee},
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("stale expectedRevision: err = %v, want ErrRevisionConflict", err)
			}

			// Incremental update cannot switch documentRefId or documentProfile.
			docTrustOther := saveIntakeTestDoc(t, h, "doc-trust-other", DocumentKindTrust, testEvidenceSHA256B, "2026-06-01")
			if _, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-trust-1",
				EffectiveAt:      "2026-07-06",
				ExpectedRevision: res2.Intake.Revision,
				DocumentRefID:    docTrustOther.Payload.ID,
				DocumentProfile:  ExtractionProfileTrust,
				ExtractionMethod: EvidenceMethodLLMExtraction,
				ExtractionAgent:  "trust-extractor-v1",
				Completeness:     IntakeCompletenessComplete,
				ObservedAt:       "2026-07-06T10:00:00Z",
				Facts:            []ExtractedFieldFact{factTrustee},
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("documentRefId change on update: err = %v, want ErrInvalidInput", err)
			}

			// 6. Bi-temporal GetExtractionIntake & ListExtractionIntakes (sorted ascending by ID).
			if _, err := h.GetExtractionIntake(ctx, GetExtractionIntakeRequest{ID: "intake-trust-1", AsOf: "2026-06-29"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("asOf 2026-06-29: err = %v, want ErrNotFound", err)
			}
			asOfJune, err := h.GetExtractionIntake(ctx, GetExtractionIntakeRequest{ID: "intake-trust-1", AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("GetExtractionIntake(asOf 2026-06-30): %v", err)
			}
			if asOfJune.Revision != RevisionFromInt64(1) || asOfJune.Payload.Completeness != IntakeCompletenessPartial || len(asOfJune.Payload.ExtractedEvidenceIDs) != 1 {
				t.Fatalf("unexpected asOf 2026-06-30 snapshot: %+v", asOfJune)
			}
			asOfJuly, err := h.GetExtractionIntake(ctx, GetExtractionIntakeRequest{ID: "intake-trust-1", AsOf: "2026-07-05"})
			if err != nil {
				t.Fatalf("GetExtractionIntake(asOf 2026-07-05): %v", err)
			}
			if asOfJuly.Revision != RevisionFromInt64(2) || asOfJuly.Payload.Completeness != IntakeCompletenessComplete || len(asOfJuly.Payload.ExtractedEvidenceIDs) != 2 {
				t.Fatalf("unexpected asOf 2026-07-05 snapshot: %+v", asOfJuly)
			}

			listAll, err := h.ListExtractionIntakes(ctx, ListExtractionIntakesRequest{})
			if err != nil {
				t.Fatalf("ListExtractionIntakes(all): %v", err)
			}
			wantOrder := []string{"intake-trust-1", "intake-trust-2", "intake-with-prop-dup"}
			gotOrder := make([]string, 0, len(listAll))
			for _, env := range listAll {
				gotOrder = append(gotOrder, env.Payload.ID)
			}
			if !slices.Equal(gotOrder, wantOrder) {
				t.Fatalf("ListExtractionIntakes order = %v, want %v", gotOrder, wantOrder)
			}

			listPartialJune, err := h.ListExtractionIntakes(ctx, ListExtractionIntakesRequest{
				DocumentRefID:   "doc-trust-1",
				DocumentProfile: ExtractionProfileTrust,
				Completeness:    IntakeCompletenessPartial,
				AsOf:            "2026-06-30",
			})
			if err != nil {
				t.Fatalf("ListExtractionIntakes(partial June): %v", err)
			}
			if len(listPartialJune) != 2 {
				t.Fatalf("expected 2 partial trust intakes asOf 2026-06-30, got %d", len(listPartialJune))
			}

			listEmpty, err := h.ListExtractionIntakes(ctx, ListExtractionIntakesRequest{
				DocumentProfile: ExtractionProfileWill,
			})
			if err != nil {
				t.Fatalf("ListExtractionIntakes(empty): %v", err)
			}
			if listEmpty == nil || len(listEmpty) != 0 {
				t.Fatalf("expected non-nil empty slice, got %#v", listEmpty)
			}

			// 7. Updating DocumentRef.SHA256 to bbb... flags documentDigestDrift and
			// invalidates omitted-expectedRevision replay against the old digest.
			updatedDocPayload := docTrust.Payload
			updatedDocPayload.SHA256 = testEvidenceSHA256B
			if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
				Payload:          updatedDocPayload,
				EffectiveAt:      "2026-07-10",
				ExpectedRevision: docTrust.Revision,
			}); err != nil {
				t.Fatalf("SaveDocumentRef(sha256 bbb): %v", err)
			}
			driftAssess, err := h.AssessEvidenceConflicts(ctx, AssessEvidenceConflictsRequest{
				AsOf:       "2026-07-10",
				TargetRefs: []EvidenceTargetRef{instRef},
				FieldPaths: []string{"/effectiveDate"},
			})
			if err != nil {
				t.Fatalf("AssessEvidenceConflicts(drift): %v", err)
			}
			if len(driftAssess.Fields) != 1 || !driftAssess.Fields[0].DocumentDigestDrift {
				t.Fatalf("expected documentDigestDrift=true after sha256 update, got %+v", driftAssess)
			}
		})
	}
}

func TestExtractionIntakePreviewNormalizedBatchReadOnly(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, _ := openDataSourceTestHousehold(t, backend)
			fix := seedEvidenceTestHousehold(t, h)
			acctRef, srcTarget := seedConflictAuthoritySources(t, h, fix.accountID)
			docStmt := saveIntakeTestDoc(t, h, "doc-vg-june", DocumentKindStatement, testEvidenceSHA256A, "2026-06-01")

			acctBefore, err := h.InvestmentAccount(ctx, fix.accountID)
			if err != nil {
				t.Fatalf("InvestmentAccount(before): %v", err)
			}
			acctBeforeRaw, _ := json.Marshal(acctBefore)

			// Intentionally set PreviewNormalizedBatch.DryRun = false to prove
			// IntakeDocumentExtraction enforces DryRun: true (applied: false).
			res, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-vg-preview-1",
				DocumentRefID:    docStmt.Payload.ID,
				DocumentProfile:  ExtractionProfileBrokerageStatement,
				DataSourceID:     "vanguard-stmt",
				ExtractionMethod: EvidenceMethodStructuredParser,
				ExtractionAgent:  "stmt-parser-v1",
				Completeness:     IntakeCompletenessComplete,
				ObservedAt:       "2026-06-30T15:00:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:     acctRef,
						FieldPath:     "/balance",
						Value:         usdVal(19876543),
						EffectiveDate: "2026-06-30",
						Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Account Summary"},
					},
				},
				PreviewNormalizedBatch: &IngestNormalizedBatchRequest{
					SourceID:   "vanguard-stmt",
					ImportedAt: "2026-06-30T15:00:00Z",
					DryRun:     false, // MUST be forced to true
					AccountValuations: []NormalizedAccountValuation{
						{
							ExternalRecordID: "ext-vg-bal-2026-06-30",
							TargetRef:        srcTarget,
							EffectiveDate:    "2026-06-30",
							Balance:          USDFromCents(19876543),
							ObservedAt:       "2026-06-30T15:00:00Z",
						},
					},
				},
			})
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction(previewNormalizedBatch): %v", err)
			}
			if res.NormalizedPreview == nil {
				t.Fatalf("expected non-nil NormalizedPreview")
			}
			if !res.NormalizedPreview.DryRun || res.NormalizedPreview.Applied || res.NormalizedPreview.AppliedCount != 0 {
				t.Fatalf("previewNormalizedBatch MUST execute strictly read-only: %+v", res.NormalizedPreview)
			}
			if !res.NormalizedPreview.Ready || len(res.NormalizedPreview.Items) != 1 {
				t.Fatalf("unexpected NormalizedPreview readiness/items: %+v", res.NormalizedPreview)
			}

			// Canonical investment account MUST be completely untouched.
			acctAfter, err := h.InvestmentAccount(ctx, fix.accountID)
			if err != nil {
				t.Fatalf("InvestmentAccount(after): %v", err)
			}
			acctAfterRaw, _ := json.Marshal(acctAfter)
			if !bytes.Equal(acctBeforeRaw, acctAfterRaw) {
				t.Fatalf("previewNormalizedBatch mutated canonical investment account")
			}

			// Zero SourceRecords written by previewNormalizedBatch.
			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("State: %v", err)
			}
			if state.SourceRecords.Count != 0 {
				t.Fatalf("previewNormalizedBatch wrote %d SourceRecords, want 0", state.SourceRecords.Count)
			}

			// Invalid previewNormalizedBatch.SourceID fails closed and rolls back atomically.
			stateBeforeBadPreview, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(before bad preview): %v", err)
			}
			_, err = h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-vg-preview-bad-source",
				DocumentRefID:    docStmt.Payload.ID,
				DocumentProfile:  ExtractionProfileBrokerageStatement,
				ExtractionMethod: EvidenceMethodStructuredParser,
				ExtractionAgent:  "stmt-parser-v1",
				Completeness:     IntakeCompletenessPartial,
				ObservedAt:       "2026-06-30T15:05:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:     acctRef,
						FieldPath:     "/cashBalance",
						Value:         usdVal(500000),
						EffectiveDate: "2026-06-30",
						Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1)},
					},
				},
				PreviewNormalizedBatch: &IngestNormalizedBatchRequest{
					SourceID:   "nonexistent-source",
					ImportedAt: "2026-06-30T15:05:00Z",
					AccountValuations: []NormalizedAccountValuation{
						{
							ExternalRecordID: "ext-vg-bad-src",
							TargetRef:        srcTarget,
							EffectiveDate:    "2026-06-30",
							Balance:          USDFromCents(19876543),
							ObservedAt:       "2026-06-30T15:05:00Z",
						},
					},
				},
			})
			if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("bad preview source: err=%v, want ErrNotFound/ErrInvalidInput", err)
			}
			stateAfterBadPreview, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(after bad preview): %v", err)
			}
			if stateAfterBadPreview.Digest != stateBeforeBadPreview.Digest {
				t.Fatalf("failed previewNormalizedBatch was NOT rolled back atomically")
			}
		})
	}
}

func TestExtractionIntakeDryRunZeroWritesAndAtomicRollback(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, _ := openDataSourceTestHousehold(t, backend)
			fix := seedEvidenceTestHousehold(t, h)
			policyRef := mustFormatEvidenceTarget(t, EvidenceTargetPolicy, fix.policyID)
			acctRef, srcTarget := seedConflictAuthoritySources(t, h, fix.accountID)

			docPol := saveIntakeTestDoc(t, h, "doc-pol-dry", DocumentKindPolicyDec, testEvidenceSHA256A, "2026-06-01")
			beforePolicy, err := h.GetInsurancePolicy(ctx, fix.policyID)
			if err != nil {
				t.Fatalf("GetInsurancePolicy: %v", err)
			}

			// Seed an existing verified observation so dryRun also proves immediate conflict preview.
			saveTestEvidence(t, h, "2026-06-30", EvidenceRef{
				ID:                 "ev-pol-verified-baseline",
				TargetRef:          policyRef,
				FieldPath:          "/coverageAmount",
				Value:              usdVal(100000000),
				DocumentRefID:      docPol.Payload.ID,
				Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
				EffectiveDate:      "2026-06-30",
				ObservedAt:         "2026-06-30T10:00:00Z",
				ExtractionMethod:   EvidenceMethodManualEntry,
				QualityState:       EvidenceQualityAuthoritativeObserved,
				VerificationStatus: EvidenceVerificationVerified,
				VerifiedByEntityID: fix.entityID,
				VerifiedAt:         "2026-06-30T10:05:00Z",
			})

			stateBefore, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("State(before dryRun): %v", err)
			}

			updatedPol := beforePolicy.Payload
			updatedPol.CoverageAmount = USDFromCents(175000000)
			updatedPolRaw, _ := json.Marshal(updatedPol)

			// 1. dryRun: true runs inside h.db.View with ZERO writes while returning
			// preview status, DiffPreview, NormalizedPreview, and Conflicts.
			dryRes, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-dryrun-1",
				DocumentRefID:    docPol.Payload.ID,
				DocumentProfile:  ExtractionProfileInsurancePolicy,
				ExtractionMethod: EvidenceMethodLLMExtraction,
				ExtractionAgent:  "dry-llm-v1",
				Completeness:     IntakeCompletenessComplete,
				ObservedAt:       "2026-06-30T15:00:00Z",
				DryRun:           true,
				Facts: []ExtractedFieldFact{
					{
						TargetRef:          policyRef,
						FieldPath:          "/coverageAmount",
						Value:              usdVal(175000000),
						EffectiveDate:      "2026-06-30",
						Locator:            EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
						ModelConfidenceBps: evidenceIntPtr(10000),
					},
					{
						TargetRef:     acctRef,
						FieldPath:     "/balance",
						Value:         usdVal(15000000),
						EffectiveDate: "2026-06-30",
						Locator:       EvidenceLocator{PageStart: evidenceIntPtr(2)},
					},
				},
				ProposedChanges: &ExtractionStagedProposal{
					ID:          "prop-dryrun-1",
					Title:       "Dry-run coverage update",
					ProposedBy:  "dry-llm-v1",
					EffectiveAt: "2026-06-30",
					Operations: []ChangeProposalOperation{{
						Op:               ChangeProposalOpSaveInsurancePolicy,
						TargetRef:        AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{fix.policyID}},
						ExpectedRevision: beforePolicy.Revision,
						EffectiveAt:      "2026-06-30",
						Payload:          json.RawMessage(updatedPolRaw),
					}},
				},
				PreviewNormalizedBatch: &IngestNormalizedBatchRequest{
					SourceID:   "vanguard-stmt",
					ImportedAt: "2026-06-30T15:00:00Z",
					AccountValuations: []NormalizedAccountValuation{{
						ExternalRecordID: "ext-dry-1",
						TargetRef:        srcTarget,
						EffectiveDate:    "2026-06-30",
						Balance:          USDFromCents(15000000),
						ObservedAt:       "2026-06-30T15:00:00Z",
					}},
				},
			})
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction(dryRun): %v", err)
			}
			if dryRes.Status != ExtractionIntakeStatusPreview || !dryRes.DryRun || dryRes.CreatedEvidenceCount != 2 {
				t.Fatalf("unexpected dryRun result: %+v", dryRes)
			}
			if !dryRes.ConflictDetected || dryRes.ConflictCount != 1 {
				t.Fatalf("dryRun expected 1 immediate conflict, got %+v", dryRes.Conflicts)
			}
			if dryRes.StagedProposal == nil || !dryRes.StagedProposal.DiffPreview.Valid {
				t.Fatalf("dryRun expected valid StagedProposal preview, got %+v", dryRes.StagedProposal)
			}
			if dryRes.NormalizedPreview == nil || dryRes.NormalizedPreview.Applied {
				t.Fatalf("dryRun expected read-only NormalizedPreview, got %+v", dryRes.NormalizedPreview)
			}

			// Verify ZERO writes to storage after dryRun.
			stateAfterDry, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("State(after dryRun): %v", err)
			}
			if stateAfterDry.Digest != stateBefore.Digest {
				t.Fatalf("dryRun: true mutated household storage: %s != %s", stateAfterDry.Digest, stateBefore.Digest)
			}
			if _, err := h.GetExtractionIntake(ctx, GetExtractionIntakeRequest{ID: "intake-dryrun-1"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("dryRun persisted intake: err=%v", err)
			}
			if _, err := h.GetChangeProposal(ctx, GetChangeProposalRequest{ID: "prop-dryrun-1"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("dryRun persisted proposal: err=%v", err)
			}

			// Privacy check: canary DocumentRef.URI must NEVER appear in serialized output.
			dryJSON, err := json.Marshal(dryRes)
			if err != nil {
				t.Fatalf("marshal dryRes: %v", err)
			}
			if strings.Contains(string(dryJSON), "Canary-") || strings.Contains(string(dryJSON), "file:///") {
				t.Fatalf("local DocumentRef URI leaked in IntakeDocumentExtractionResult: %s", dryJSON)
			}

			// 2. Atomic rollback on mid-transaction fact failure (valid C6 proposal + valid fact 0 + invalid fact 1).
			_, err = h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-rollback-fact",
				DocumentRefID:    docPol.Payload.ID,
				DocumentProfile:  ExtractionProfileInsurancePolicy,
				ExtractionMethod: EvidenceMethodLLMExtraction,
				ExtractionAgent:  "rollback-llm-v1",
				Completeness:     IntakeCompletenessComplete,
				ObservedAt:       "2026-06-30T15:00:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:     policyRef,
						FieldPath:     "/annualPremium",
						Value:         usdVal(142575),
						EffectiveDate: "2026-06-30",
						Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1)},
					},
					{
						TargetRef:     EvidenceTargetRef("loan:nonexistent-loan-id"),
						FieldPath:     "/remainingBalance",
						Value:         usdVal(5000000),
						EffectiveDate: "2026-06-30",
						Locator:       EvidenceLocator{PageStart: evidenceIntPtr(2)},
					},
				},
				ProposedChanges: &ExtractionStagedProposal{
					ID:          "prop-must-rollback",
					Title:       "Must roll back on fact 1 failure",
					ProposedBy:  "rollback-llm-v1",
					EffectiveAt: "2026-06-30",
					Operations: []ChangeProposalOperation{{
						Op:               ChangeProposalOpSaveInsurancePolicy,
						TargetRef:        AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{fix.policyID}},
						ExpectedRevision: beforePolicy.Revision,
						EffectiveAt:      "2026-06-30",
						Payload:          json.RawMessage(updatedPolRaw),
					}},
				},
			})
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("rollback fact failure: err=%v, want ErrInvalidInput", err)
			}
			stateAfterRollback, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("State(after rollback): %v", err)
			}
			if stateAfterRollback.Digest != stateBefore.Digest {
				t.Fatalf("mid-transaction failure was NOT rolled back atomically")
			}

			// 3. Atomic rollback on invalid C6 ChangeProposal (stale expectedRevision).
			_, err = h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-rollback-c6",
				DocumentRefID:    docPol.Payload.ID,
				DocumentProfile:  ExtractionProfileInsurancePolicy,
				ExtractionMethod: EvidenceMethodLLMExtraction,
				ExtractionAgent:  "rollback-llm-v1",
				Completeness:     IntakeCompletenessComplete,
				ObservedAt:       "2026-06-30T15:00:00Z",
				Facts: []ExtractedFieldFact{{
					TargetRef:     policyRef,
					FieldPath:     "/annualPremium",
					Value:         usdVal(142575),
					EffectiveDate: "2026-06-30",
					Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1)},
				}},
				ProposedChanges: &ExtractionStagedProposal{
					ID:          "prop-bad-rev",
					Title:       "Stale revision must fail",
					ProposedBy:  "rollback-llm-v1",
					EffectiveAt: "2026-06-30",
					Operations: []ChangeProposalOperation{{
						Op:               ChangeProposalOpSaveInsurancePolicy,
						TargetRef:        AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{fix.policyID}},
						ExpectedRevision: RevisionFromInt64(999),
						EffectiveAt:      "2026-06-30",
						Payload:          json.RawMessage(updatedPolRaw),
					}},
				},
			})
			if !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("stale C6 proposal: err=%v, want ErrRevisionConflict", err)
			}
			stateAfterC6Fail, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("State(after C6 fail): %v", err)
			}
			if stateAfterC6Fail.Digest != stateBefore.Digest {
				t.Fatalf("failed C6 proposal was NOT rolled back atomically")
			}

			// 4. Secret/credential hygiene fails closed with sanitized error (zero secret echo).
			secretPayload := "Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTYifQ.secretSigTokenXYZ"
			secretCases := []struct {
				name   string
				mutate func(r *IntakeDocumentExtractionRequest)
			}{
				{"notes", func(r *IntakeDocumentExtractionRequest) { r.Notes = "token " + secretPayload }},
				{"extractionAgent", func(r *IntakeDocumentExtractionRequest) { r.ExtractionAgent = secretPayload }},
				{"fact_notes", func(r *IntakeDocumentExtractionRequest) { r.Facts[0].Notes = secretPayload }},
				{"fact_locator_section", func(r *IntakeDocumentExtractionRequest) { r.Facts[0].Locator.Section = secretPayload }},
				{"fact_string_value", func(r *IntakeDocumentExtractionRequest) {
					r.Facts[0].Value = strVal("https://user:supersecret@ocr.example/doc")
				}},
			}
			for _, sc := range secretCases {
				req := IntakeDocumentExtractionRequest{
					ID:               "intake-secret-" + sc.name,
					DocumentRefID:    docPol.Payload.ID,
					DocumentProfile:  ExtractionProfileInsurancePolicy,
					ExtractionMethod: EvidenceMethodLLMExtraction,
					ExtractionAgent:  "safe-agent",
					Completeness:     IntakeCompletenessPartial,
					ObservedAt:       "2026-06-30T15:00:00Z",
					Facts: []ExtractedFieldFact{{
						TargetRef:     policyRef,
						FieldPath:     "/annualPremium",
						Value:         usdVal(142575),
						EffectiveDate: "2026-06-30",
						Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
					}},
				}
				sc.mutate(&req)
				_, err := h.IntakeDocumentExtraction(ctx, req)
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("secret case %s: err=%v, want ErrInvalidInput", sc.name, err)
				}
				if strings.Contains(err.Error(), "secretSigTokenXYZ") || strings.Contains(err.Error(), "supersecret") {
					t.Fatalf("secret case %s echoed secret in error: %v", sc.name, err)
				}
			}

			// 5. Zero raw binary/base64 fields accepted by strict JSON decoder.
			var decoded IntakeDocumentExtractionRequest
			rawWithBinary := `{"id":"intake-bin","documentRefId":"doc-pol-dry","documentProfile":"insurance_policy","extractionMethod":"ocr_extraction","extractionAgent":"ocr-v1","completeness":"partial","observedAt":"2026-06-30T15:00:00Z","facts":[{"targetRef":"policy:term-20y","fieldPath":"/annualPremium","value":{"kind":"usd","usd":"1425.75"},"effectiveDate":"2026-06-30","locator":{"pageStart":1}}],"pdfBase64":"JVBERi0xLjQK"}`
			if err := json.Unmarshal([]byte(rawWithBinary), &decoded); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("raw binary/base64 field must be rejected with ErrInvalidInput, got %v", err)
			}
		})
	}
}

func TestExtractionIntakeIntraBatchDedupAndChunkedConflictAssessment(t *testing.T) {
	ctx := context.Background()
	h, _ := openDataSourceTestHousehold(t, "memory")
	fix := seedEvidenceTestHousehold(t, h)
	docPol := saveIntakeTestDoc(t, h, "doc-pol-bulk", DocumentKindPolicyDec, testEvidenceSHA256A, "2026-06-01")
	policyRef := mustFormatEvidenceTarget(t, EvidenceTargetPolicy, fix.policyID)

	// 1. Intra-batch duplicate facts within one submission deduplicate cleanly.
	fact := ExtractedFieldFact{
		TargetRef:     policyRef,
		FieldPath:     "/annualPremium",
		Value:         usdVal(142575),
		EffectiveDate: "2026-06-30",
		Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
	}
	resDup, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
		ID:               "intake-intra-dup",
		DocumentRefID:    docPol.Payload.ID,
		DocumentProfile:  ExtractionProfileInsurancePolicy,
		ExtractionMethod: EvidenceMethodOCRExtraction,
		ExtractionAgent:  "ocr-v1",
		Completeness:     IntakeCompletenessPartial,
		ObservedAt:       "2026-06-30T15:00:00Z",
		Facts:            []ExtractedFieldFact{fact, fact},
	})
	if err != nil {
		t.Fatalf("IntakeDocumentExtraction(intra-batch dup): %v", err)
	}
	if resDup.CreatedEvidenceCount != 1 || resDup.DuplicateFactCount != 1 || len(resDup.Intake.Payload.ExtractedEvidenceIDs) != 1 {
		t.Fatalf("unexpected intra-batch dedup result: %+v", resDup)
	}

	// 2. Submitting > 100 distinct fieldPaths (exceeding EvidenceConflictMaxFieldPaths=100)
	// chunks assessEvidenceConflictsTx cleanly without failing on filter cap.
	bulkFacts := make([]ExtractedFieldFact, 0, 115)
	for i := 0; i < 115; i++ {
		bulkFacts = append(bulkFacts, ExtractedFieldFact{
			TargetRef:     policyRef,
			FieldPath:     fmt.Sprintf("/riders/%d/limit", i),
			Value:         usdVal(int64(100000 + i*100)),
			EffectiveDate: "2026-06-30",
			Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1), LineOrBox: fmt.Sprintf("R-%d", i)},
		})
	}
	resBulk, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
		ID:               "intake-bulk-115",
		DocumentRefID:    docPol.Payload.ID,
		DocumentProfile:  ExtractionProfileInsurancePolicy,
		ExtractionMethod: EvidenceMethodStructuredParser,
		ExtractionAgent:  "bulk-parser-v1",
		Completeness:     IntakeCompletenessComplete,
		ObservedAt:       "2026-06-30T15:00:00Z",
		Facts:            bulkFacts,
	})
	if err != nil {
		t.Fatalf("IntakeDocumentExtraction(115 fields): %v", err)
	}
	if resBulk.CreatedEvidenceCount != 115 || resBulk.ConflictCount != 0 {
		t.Fatalf("unexpected bulk result: created=%d conflicts=%d", resBulk.CreatedEvidenceCount, resBulk.ConflictCount)
	}
}

func TestExtractionIntakeConcurrentReadsAndWrites(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, _ := openDataSourceTestHousehold(t, backend)
			fix := seedEvidenceTestHousehold(t, h)
			policyRef := mustFormatEvidenceTarget(t, EvidenceTargetPolicy, fix.policyID)
			docPol := saveIntakeTestDoc(t, h, "doc-pol-race", DocumentKindPolicyDec, testEvidenceSHA256A, "2026-06-01")

			const workers = 6
			var wg sync.WaitGroup
			errCh := make(chan error, workers*3)

			for i := 0; i < workers; i++ {
				i := i
				wg.Add(1)
				go func() {
					defer wg.Done()
					intakeID := fmt.Sprintf("intake-race-%02d", i)
					req := IntakeDocumentExtractionRequest{
						ID:               intakeID,
						DocumentRefID:    docPol.Payload.ID,
						DocumentProfile:  ExtractionProfileInsurancePolicy,
						ExtractionMethod: EvidenceMethodOCRExtraction,
						ExtractionAgent:  "race-ocr-v1",
						Completeness:     IntakeCompletenessComplete,
						ObservedAt:       "2026-06-30T15:00:00Z",
						Facts: []ExtractedFieldFact{{
							TargetRef:     policyRef,
							FieldPath:     fmt.Sprintf("/clause/%02d", i),
							Value:         usdVal(int64(100000 + i*100)),
							EffectiveDate: "2026-06-30",
							Locator:       EvidenceLocator{PageStart: evidenceIntPtr(i + 1)},
						}},
					}
					if _, err := h.IntakeDocumentExtraction(ctx, req); err != nil {
						errCh <- fmt.Errorf("create %s: %w", intakeID, err)
						return
					}
					// Replay exact duplicate concurrently.
					dup, err := h.IntakeDocumentExtraction(ctx, req)
					if err != nil {
						errCh <- fmt.Errorf("replay %s: %w", intakeID, err)
						return
					}
					if dup.Status != ExtractionIntakeStatusDuplicate {
						errCh <- fmt.Errorf("replay %s status=%q, want duplicate", intakeID, dup.Status)
						return
					}
					if _, err := h.GetExtractionIntake(ctx, GetExtractionIntakeRequest{ID: intakeID}); err != nil {
						errCh <- fmt.Errorf("get %s: %w", intakeID, err)
						return
					}
				}()

				wg.Add(1)
				go func() {
					defer wg.Done()
					if _, err := h.ListExtractionIntakes(ctx, ListExtractionIntakesRequest{}); err != nil {
						errCh <- fmt.Errorf("list: %w", err)
					}
					// Concurrent dry-run preview reader.
					if _, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
						ID:               fmt.Sprintf("intake-dry-race-%02d", i),
						DocumentRefID:    docPol.Payload.ID,
						DocumentProfile:  ExtractionProfileInsurancePolicy,
						ExtractionMethod: EvidenceMethodOCRExtraction,
						ExtractionAgent:  "race-dry-v1",
						Completeness:     IntakeCompletenessPartial,
						ObservedAt:       "2026-06-30T15:00:00Z",
						DryRun:           true,
						Facts: []ExtractedFieldFact{{
							TargetRef:     policyRef,
							FieldPath:     fmt.Sprintf("/dryClause/%02d", i),
							Value:         usdVal(50000),
							EffectiveDate: "2026-06-30",
							Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1)},
						}},
					}); err != nil {
						errCh <- fmt.Errorf("dryRun %d: %w", i, err)
					}
				}()
			}

			wg.Wait()
			close(errCh)
			for err := range errCh {
				t.Fatal(err)
			}

			listed, err := h.ListExtractionIntakes(ctx, ListExtractionIntakesRequest{})
			if err != nil {
				t.Fatalf("ListExtractionIntakes(final): %v", err)
			}
			if len(listed) != workers {
				t.Fatalf("expected %d persisted intakes, got %d", workers, len(listed))
			}
			ver, err := h.Verify(ctx)
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if !ver.Valid || len(ver.Issues) != 0 {
				t.Fatalf("Verify failed after concurrent writes: %+v", ver)
			}
		})
	}
}
