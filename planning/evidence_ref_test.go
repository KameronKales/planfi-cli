package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

type evidenceTestFixture struct {
	dataSourceTestFixture
	policyID             string
	archivedPolicyID     string
	instrumentID         string
	archivedInstrumentID string
	ownershipAssetRef    AssetRef
	archivedOwnAssetRef  AssetRef
	scenarioID           string
	archivedScenarioID   string
	canaryURI            string
	docSHA256            string
}

func loadSampleTestPlan(t *testing.T) Plan {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "examples", "plan.json"))
	if err != nil {
		t.Fatalf("read examples/plan.json: %v", err)
	}
	var p Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("unmarshal examples/plan.json: %v", err)
	}
	return p
}

func seedEvidenceTestHousehold(t *testing.T, h *Household) evidenceTestFixture {
	t.Helper()
	ctx := context.Background()

	base := seedDataSourceTestHousehold(t, h)
	fix := evidenceTestFixture{
		dataSourceTestFixture: base,
		policyID:              "term-20y",
		archivedPolicyID:      "old-term",
		instrumentID:          "trust-family",
		archivedInstrumentID:  "old-will",
		ownershipAssetRef:     AssetRef("account:" + base.accountID),
		archivedOwnAssetRef:   AssetRef("other:" + base.otherAssetID),
		scenarioID:            "base-retire",
		archivedScenarioID:    "old-retire",
		canaryURI:             "file:///Users/alex/Private/SecretDeed-Canary-999.pdf",
		docSHA256:             strings.Repeat("a", 64),
	}

	// Replace active doc with canary URI while keeping SHA-256 = aaa...
	curDoc, err := h.GetDocumentRef(ctx, GetDocumentRefRequest{ID: fix.docID})
	if err != nil {
		t.Fatalf("GetDocumentRef(%s): %v", fix.docID, err)
	}
	docPayload := curDoc.Payload
	docPayload.URI = fix.canaryURI
	docPayload.SHA256 = fix.docSHA256
	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		Payload:          docPayload,
		EffectiveAt:      "2026-06-01",
		ExpectedRevision: curDoc.Revision,
	}); err != nil {
		t.Fatalf("SaveDocumentRef(canary URI): %v", err)
	}

	// Insurance policies: active + archived.
	for _, id := range []string{fix.policyID, fix.archivedPolicyID} {
		saved, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
			Payload:     sampleUmbrellaPolicyPayload(id, fix.entityID, 100000000, fix.docID),
			EffectiveAt: "2026-06-01",
		})
		if err != nil {
			t.Fatalf("SaveInsurancePolicy(%s): %v", id, err)
		}
		if id == fix.archivedPolicyID {
			if _, err := h.ArchiveInsurancePolicy(ctx, ArchiveInsurancePolicyRequest{
				ID:               id,
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: saved.Revision,
			}); err != nil {
				t.Fatalf("ArchiveInsurancePolicy(%s): %v", id, err)
			}
		}
	}

	// Estate instruments: active + archived.
	for _, id := range []string{fix.instrumentID, fix.archivedInstrumentID} {
		saved, err := h.SaveEstateInstrument(ctx, SaveEstateInstrumentRequest{
			Payload: EstateInstrument{
				ID:          id,
				Kind:        EstateInstrumentWill,
				SubjectRefs: []AssetRef{AssetRef("entity:" + fix.entityID)},
				Appointments: []EstateAppointment{
					{Role: EstateRoleExecutor, EntityRef: AssetRef("entity:" + fix.entityID), Priority: 1},
				},
			},
			EffectiveAt: "2026-06-01",
		})
		if err != nil {
			t.Fatalf("SaveEstateInstrument(%s): %v", id, err)
		}
		if id == fix.archivedInstrumentID {
			if _, err := h.ArchiveEstateInstrument(ctx, ArchiveEstateInstrumentRequest{
				ID:               id,
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: saved.Revision,
			}); err != nil {
				t.Fatalf("ArchiveEstateInstrument(%s): %v", id, err)
			}
		}
	}

	// Ownership edges: active + archived.
	indivTitle := OwnershipTitle{Kind: OwnershipTitleIndividual, HolderRefs: []AssetRef{AssetRef("entity:" + fix.entityID)}}
	for _, ref := range []AssetRef{fix.ownershipAssetRef, fix.archivedOwnAssetRef} {
		saved, err := h.SaveOwnershipEdge(ctx, SaveOwnershipEdgeRequest{
			Payload: OwnershipEdge{
				AssetRef:       ref,
				CurrentTitling: indivTitle,
				TargetTitling:  indivTitle,
				FundingStatus:  OwnershipFundingIntentionallyOutside,
				Owners:         []OwnershipShare{{EntityRef: AssetRef("entity:" + fix.entityID), Bps: 10000}},
			},
			EffectiveAt: "2026-06-01",
		})
		if err != nil {
			t.Fatalf("SaveOwnershipEdge(%s): %v", ref, err)
		}
		if ref == fix.archivedOwnAssetRef {
			if _, err := h.ArchiveOwnershipEdge(ctx, ArchiveOwnershipEdgeRequest{
				AssetRef:         ref,
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: saved.Revision,
			}); err != nil {
				t.Fatalf("ArchiveOwnershipEdge(%s): %v", ref, err)
			}
		}
	}

	// Household mandate (singleton "default").
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:     sampleMandatePayload(3000000, 50000),
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}

	// Scenarios: active + archived.
	samplePlan := loadSampleTestPlan(t)
	if _, err := h.CreateScenario(ctx, fix.scenarioID, samplePlan); err != nil {
		t.Fatalf("CreateScenario(%s): %v", fix.scenarioID, err)
	}
	archInfo, err := h.CreateScenario(ctx, fix.archivedScenarioID, samplePlan)
	if err != nil {
		t.Fatalf("CreateScenario(%s): %v", fix.archivedScenarioID, err)
	}
	if _, err := h.ArchiveScenario(ctx, fix.archivedScenarioID, archInfo.Revision); err != nil {
		t.Fatalf("ArchiveScenario(%s): %v", fix.archivedScenarioID, err)
	}

	return fix
}

func mustFormatEvidenceTarget(t *testing.T, kind EvidenceTargetKind, rawID string) EvidenceTargetRef {
	t.Helper()
	ref, err := FormatEvidenceTargetRef(kind, rawID)
	if err != nil {
		t.Fatalf("FormatEvidenceTargetRef(%s, %q): %v", kind, rawID, err)
	}
	return ref
}

func assertStoreVerifiesClean(t *testing.T, st household.Store) {
	t.Helper()
	ctx := context.Background()
	err := st.View(ctx, func(r household.Reader) error {
		_, issues, vErr := storage.VerifyReader(r, storage.CurrentModel)
		if vErr != nil {
			return vErr
		}
		if len(issues) > 0 {
			return fmt.Errorf("unexpected storage integrity issues: %+v", issues)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("VerifyReader: %v", err)
	}
}

func TestEvidenceRefAll15TargetKinds(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, st := openDataSourceTestHousehold(t, backend)
			fix := seedEvidenceTestHousehold(t, h)

			validTargets := []struct {
				id     string
				target EvidenceTargetRef
				path   string
			}{
				{"ev-01-bank", mustFormatEvidenceTarget(t, EvidenceTargetBank, fix.depositBankDest), "/balance"},
				{"ev-02-card", mustFormatEvidenceTarget(t, EvidenceTargetCard, fix.cardID), "/statementBalance"},
				{"ev-03-account", mustFormatEvidenceTarget(t, EvidenceTargetAccount, fix.accountID), "/balance"},
				{"ev-04-loan", mustFormatEvidenceTarget(t, EvidenceTargetLoan, fix.loanID), "/remainingBalance"},
				{"ev-05-property", mustFormatEvidenceTarget(t, EvidenceTargetProperty, fix.propertyID), "/purchasePrice"},
				{"ev-06-other", mustFormatEvidenceTarget(t, EvidenceTargetOther, fix.otherAssetID), "/valuation"},
				{"ev-07-grant", mustFormatEvidenceTarget(t, EvidenceTargetGrant, fix.grantID), "/vestedShares"},
				{"ev-08-entity", mustFormatEvidenceTarget(t, EvidenceTargetEntity, fix.entityID), "/displayName"},
				{"ev-09-policy", mustFormatEvidenceTarget(t, EvidenceTargetPolicy, fix.policyID), "/coverageAmount"},
				{"ev-10-instrument", mustFormatEvidenceTarget(t, EvidenceTargetInstrument, fix.instrumentID), "/effectiveDate"},
				{"ev-11-ownership", mustFormatEvidenceTarget(t, EvidenceTargetOwnership, string(fix.ownershipAssetRef)), "/owners/0/shareBps"},
				{"ev-12-mandate", mustFormatEvidenceTarget(t, EvidenceTargetMandate, HouseholdMandateDefaultID), "/alertMaterialityUsd"},
				{"ev-13-doc", mustFormatEvidenceTarget(t, EvidenceTargetDoc, fix.docID), "/effectiveDate"},
				{"ev-14-tax-year", mustFormatEvidenceTarget(t, EvidenceTargetTax, "2025"), "/adjustedGrossIncome"},
				{"ev-15-tax-entity", mustFormatEvidenceTarget(t, EvidenceTargetTax, "2025/"+fix.entityID), "/wages"},
				{"ev-16-scenario", mustFormatEvidenceTarget(t, EvidenceTargetScenario, fix.scenarioID), "/horizonMonths"},
			}

			amt := USDFromCents(1250000)
			for i, tc := range validTargets {
				saved, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
					Payload: EvidenceRef{
						ID:                 tc.id,
						TargetRef:          tc.target,
						FieldPath:          tc.path,
						Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
						EffectiveDate:      "2026-06-30",
						ObservedAt:         "2026-06-30T14:00:00Z",
						ExtractionMethod:   EvidenceMethodManualEntry,
						QualityState:       EvidenceQualityManualAttested,
						VerificationStatus: EvidenceVerificationVerified,
						VerifiedAt:         "2026-06-30T14:05:00Z",
						VerifiedByEntityID: fix.entityID,
					},
					EffectiveAt: "2026-06-30",
				})
				if err != nil {
					t.Fatalf("case %d SaveEvidenceRef(%s -> %s): %v", i, tc.id, tc.target, err)
				}
				if saved.Revision != RevisionFromInt64(1) {
					t.Fatalf("saved(%s) revision = %q, want 1", tc.id, saved.Revision)
				}
				if saved.Payload.CanonicalValue != "usd:1250000" {
					t.Fatalf("saved(%s) canonicalValue = %q, want usd:1250000", tc.id, saved.Payload.CanonicalValue)
				}
				if saved.Payload.EvidenceDigest == "" {
					t.Fatalf("saved(%s) missing evidenceDigest", tc.id)
				}

				got, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: tc.id})
				if err != nil {
					t.Fatalf("GetEvidenceRef(%s): %v", tc.id, err)
				}
				if got.Payload.EvidenceDigest != saved.Payload.EvidenceDigest {
					t.Fatalf("GetEvidenceRef(%s) digest mismatch", tc.id)
				}
			}

			listed, err := h.ListEvidenceRefs(ctx, ListEvidenceRefsRequest{})
			if err != nil {
				t.Fatalf("ListEvidenceRefs: %v", err)
			}
			if len(listed) != len(validTargets) {
				t.Fatalf("ListEvidenceRefs count = %d, want %d", len(listed), len(validTargets))
			}
			for i := 1; i < len(listed); i++ {
				if listed[i-1].Payload.ID >= listed[i].Payload.ID {
					t.Fatalf("ListEvidenceRefs not sorted ascending: %q >= %q", listed[i-1].Payload.ID, listed[i].Payload.ID)
				}
			}

			// Invalid, nonexistent, and archived targets across all 15 kinds must fail closed.
			invalidTargets := []struct {
				name   string
				target EvidenceTargetRef
			}{
				{"bank_invalid_slug", mustFormatEvidenceTarget(t, EvidenceTargetBank, "Invalid Bank!")},
				{"card_missing", mustFormatEvidenceTarget(t, EvidenceTargetCard, "no-such-card")},
				{"account_missing", mustFormatEvidenceTarget(t, EvidenceTargetAccount, "no-such-acct")},
				{"account_archived", mustFormatEvidenceTarget(t, EvidenceTargetAccount, fix.archivedAccountID)},
				{"loan_missing", mustFormatEvidenceTarget(t, EvidenceTargetLoan, "no-such-loan")},
				{"loan_archived", mustFormatEvidenceTarget(t, EvidenceTargetLoan, fix.archivedLoanID)},
				{"property_missing", mustFormatEvidenceTarget(t, EvidenceTargetProperty, "no-such-prop")},
				{"property_archived", mustFormatEvidenceTarget(t, EvidenceTargetProperty, fix.archivedPropID)},
				{"other_missing", mustFormatEvidenceTarget(t, EvidenceTargetOther, "no-such-other")},
				{"other_archived", mustFormatEvidenceTarget(t, EvidenceTargetOther, fix.archivedOtherID)},
				{"grant_missing", mustFormatEvidenceTarget(t, EvidenceTargetGrant, "no-such-grant")},
				{"grant_archived", mustFormatEvidenceTarget(t, EvidenceTargetGrant, fix.archivedGrantID)},
				{"entity_missing", mustFormatEvidenceTarget(t, EvidenceTargetEntity, "no-such-entity")},
				{"entity_archived", mustFormatEvidenceTarget(t, EvidenceTargetEntity, fix.archivedEntityID)},
				{"policy_missing", mustFormatEvidenceTarget(t, EvidenceTargetPolicy, "no-such-policy")},
				{"policy_archived", mustFormatEvidenceTarget(t, EvidenceTargetPolicy, fix.archivedPolicyID)},
				{"instrument_missing", mustFormatEvidenceTarget(t, EvidenceTargetInstrument, "no-such-inst")},
				{"instrument_archived", mustFormatEvidenceTarget(t, EvidenceTargetInstrument, fix.archivedInstrumentID)},
				{"ownership_not_asset_ref", mustFormatEvidenceTarget(t, EvidenceTargetOwnership, "doc:"+fix.docID)},
				{"ownership_missing", mustFormatEvidenceTarget(t, EvidenceTargetOwnership, "property:"+fix.propertyID)},
				{"ownership_archived", mustFormatEvidenceTarget(t, EvidenceTargetOwnership, string(fix.archivedOwnAssetRef))},
				{"mandate_wrong_id", mustFormatEvidenceTarget(t, EvidenceTargetMandate, "custom-mandate")},
				{"doc_missing", mustFormatEvidenceTarget(t, EvidenceTargetDoc, "no-such-doc")},
				{"doc_archived", mustFormatEvidenceTarget(t, EvidenceTargetDoc, fix.archivedDocID)},
				{"tax_missing_entity", mustFormatEvidenceTarget(t, EvidenceTargetTax, "2025/no-such-entity")},
				{"tax_archived_entity", mustFormatEvidenceTarget(t, EvidenceTargetTax, "2025/"+fix.archivedEntityID)},
				{"scenario_missing", mustFormatEvidenceTarget(t, EvidenceTargetScenario, "no-such-scenario")},
				{"scenario_archived", mustFormatEvidenceTarget(t, EvidenceTargetScenario, fix.archivedScenarioID)},
			}
			for _, tc := range invalidTargets {
				_, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
					Payload: EvidenceRef{
						ID:                 "ev-bad-" + strings.ReplaceAll(tc.name, "_", "-"),
						TargetRef:          tc.target,
						FieldPath:          "/value",
						Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
						EffectiveDate:      "2026-06-30",
						ObservedAt:         "2026-06-30T14:00:00Z",
						ExtractionMethod:   EvidenceMethodDerivedCalculation,
						QualityState:       EvidenceQualityInferred,
						VerificationStatus: EvidenceVerificationUnverified,
					},
					EffectiveAt: "2026-06-30",
				})
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("invalid target %s (%s): err = %v, want ErrInvalidInput", tc.name, tc.target, err)
				}
			}

			// Archiving the mandate causes mandate:default to fail closed as well.
			curMandate, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{})
			if err != nil {
				t.Fatalf("GetHouseholdMandate: %v", err)
			}
			if _, err := h.ArchiveHouseholdMandate(ctx, ArchiveHouseholdMandateRequest{
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: curMandate.Revision,
			}); err != nil {
				t.Fatalf("ArchiveHouseholdMandate: %v", err)
			}
			if _, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
				Payload: EvidenceRef{
					ID:                 "ev-bad-mandate-archived",
					TargetRef:          mustFormatEvidenceTarget(t, EvidenceTargetMandate, HouseholdMandateDefaultID),
					FieldPath:          "/alertMaterialityUsd",
					Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
					EffectiveDate:      "2026-07-01",
					ObservedAt:         "2026-07-01T14:00:00Z",
					ExtractionMethod:   EvidenceMethodDerivedCalculation,
					QualityState:       EvidenceQualityInferred,
					VerificationStatus: EvidenceVerificationUnverified,
				},
				EffectiveAt: "2026-07-01",
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("archived mandate err = %v, want ErrInvalidInput", err)
			}

			assertStoreVerifiesClean(t, st)
		})
	}
}

func TestEvidenceRefPendingProposalCreateTargetAndStageTx(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "sqlite")
	fix := seedEvidenceTestHousehold(t, h)

	// Archive the existing mandate so the pending proposal can create it cleanly.
	curMandate, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{})
	if err != nil {
		t.Fatalf("GetHouseholdMandate: %v", err)
	}
	if _, err := h.ArchiveHouseholdMandate(ctx, ArchiveHouseholdMandateRequest{
		EffectiveAt:      "2026-06-05",
		ExpectedRevision: curMandate.Revision,
	}); err != nil {
		t.Fatalf("ArchiveHouseholdMandate: %v", err)
	}

	newEntity := HouseholdEntity{ID: "jordan", DisplayName: "Jordan Rivera", Kind: HouseholdEntityPerson}
	newPolicy := sampleUmbrellaPolicyPayload("umb-pending-1", "jordan", 200000000, fix.docID)
	newInst := EstateInstrument{
		ID:          "will-jordan",
		Kind:        EstateInstrumentWill,
		SubjectRefs: []AssetRef{AssetRef("entity:jordan")},
		Appointments: []EstateAppointment{
			{Role: EstateRoleExecutor, EntityRef: AssetRef("entity:" + fix.entityID), Priority: 1},
		},
	}
	newOther := OtherAsset{
		ID:             "art-pending-1",
		Kind:           OtherAssetCollectible,
		Name:           "Fine Print",
		ValuationUSD:   usdPtr(4500000),
		ValuedAsOf:     "2026-06-15",
		DocumentRefIDs: []string{fix.docID},
	}
	jordanTitle := OwnershipTitle{Kind: OwnershipTitleIndividual, HolderRefs: []AssetRef{AssetRef("entity:jordan")}}
	newEdge := OwnershipEdge{
		AssetRef:       AssetRef("other:art-pending-1"),
		CurrentTitling: jordanTitle,
		TargetTitling:  jordanTitle,
		FundingStatus:  OwnershipFundingIntentionallyOutside,
		Owners:         []OwnershipShare{{EntityRef: AssetRef("entity:jordan"), Bps: 10000}},
	}
	newDoc := DocumentRef{
		ID:            "doc-pending-1",
		Title:         "Pending Policy Dec",
		Kind:          DocumentKindPolicyDec,
		URI:           "file:///docs/pending-dec.pdf",
		SHA256:        strings.Repeat("c", 64),
		EffectiveDate: "2026-06-15",
		LinkedRefs:    []AssetRef{AssetRef("entity:jordan")},
	}
	newMandate := sampleMandatePayload(4000000, 60000)

	stageReq := StageChangeProposalRequest{
		ID:                  "prop-c11-create-1",
		Title:               "Stage New Policy & Entity from Extraction",
		Summary:             "Create pending entity, policy, instrument, other asset, ownership edge, doc, and mandate.",
		SourceDocumentRefID: fix.docID,
		ProposedBy:          "doc-intake-agent",
		EffectiveAt:         "2026-06-15",
		Operations: []ChangeProposalOperation{
			{Op: ChangeProposalOpSaveHouseholdEntity, TargetRef: AuditLogTargetRef{Domain: "household-entity", KeyParts: []string{"jordan"}}, Payload: mustRawProposalJSON(t, newEntity)},
			{Op: ChangeProposalOpSaveInsurancePolicy, TargetRef: AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{"umb-pending-1"}}, Payload: mustRawProposalJSON(t, newPolicy)},
			{Op: ChangeProposalOpSaveEstateInstrument, TargetRef: AuditLogTargetRef{Domain: "estate-instrument", KeyParts: []string{"will-jordan"}}, Payload: mustRawProposalJSON(t, newInst)},
			{Op: ChangeProposalOpSaveOtherAsset, TargetRef: AuditLogTargetRef{Domain: "other-asset", KeyParts: []string{"art-pending-1"}}, Payload: mustRawProposalJSON(t, newOther)},
			{Op: ChangeProposalOpSaveOwnershipEdge, TargetRef: AuditLogTargetRef{Domain: "ownership-edge", KeyParts: []string{"other:art-pending-1"}}, Payload: mustRawProposalJSON(t, newEdge)},
			{Op: ChangeProposalOpSaveDocumentRef, TargetRef: AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-pending-1"}}, Payload: mustRawProposalJSON(t, newDoc)},
			{Op: ChangeProposalOpSaveHouseholdMandate, TargetRef: AuditLogTargetRef{Domain: "household-mandate", KeyParts: []string{HouseholdMandateDefaultID}}, Payload: mustRawProposalJSON(t, newMandate)},
		},
	}

	amt := USDFromCents(200000000)
	// First verify atomic rollback when stageChangeProposalTx succeeds and a subsequent saveEvidenceRefTx fails.
	stagedBeforeRollback := false
	if err := h.db.Update(ctx, func(tx household.Writer) error {
		now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		if _, err := stageChangeProposalTx(tx, now, stageReq); err != nil {
			return fmt.Errorf("unexpected stageChangeProposalTx error: %w", err)
		}
		stagedBeforeRollback = true
		_, err := saveEvidenceRefTx(ctx, tx, now, SaveEvidenceRefRequest{
			Payload: EvidenceRef{
				ID:                 "ev-rollback-1",
				TargetRef:          EvidenceTargetRef("policy:not-in-proposal"),
				FieldPath:          "/coverageAmount",
				Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
				DocumentRefID:      fix.docID,
				Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
				EffectiveDate:      "2026-06-15",
				ObservedAt:         "2026-06-15T12:00:00Z",
				ExtractionMethod:   EvidenceMethodOCRExtraction,
				QualityState:       EvidenceQualityUnverifiedExtraction,
				VerificationStatus: EvidenceVerificationUnverified,
			},
			EffectiveAt: "2026-06-15",
			ProposalID:  "prop-c11-create-1",
		})
		return err
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("atomic rollback tx err = %v, want ErrInvalidInput", err)
	}
	if !stagedBeforeRollback {
		t.Fatalf("stageChangeProposalTx did not succeed prior to forced rollback")
	}
	if _, err := h.GetChangeProposal(ctx, GetChangeProposalRequest{ID: "prop-c11-create-1"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rolled-back proposal should not exist, got err = %v", err)
	}

	// Now atomically stage the proposal AND save EvidenceRefs targeting all pending creates in one h.db.Update.
	pendingTargets := []struct {
		id     string
		target EvidenceTargetRef
	}{
		{"ev-pend-entity", EvidenceTargetRef("entity:jordan")},
		{"ev-pend-policy", EvidenceTargetRef("policy:umb-pending-1")},
		{"ev-pend-inst", EvidenceTargetRef("instrument:will-jordan")},
		{"ev-pend-other", EvidenceTargetRef("other:art-pending-1")},
		{"ev-pend-own", mustFormatEvidenceTarget(t, EvidenceTargetOwnership, "other:art-pending-1")},
		{"ev-pend-doc", EvidenceTargetRef("doc:doc-pending-1")},
		{"ev-pend-mandate", EvidenceTargetRef("mandate:default")},
		{"ev-pend-tax-ent", mustFormatEvidenceTarget(t, EvidenceTargetTax, "2026/jordan")},
	}

	if err := h.db.Update(ctx, func(tx household.Writer) error {
		now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		staged, err := stageChangeProposalTx(tx, now, stageReq)
		if err != nil {
			return err
		}
		if staged.Proposal.Payload.Status != ChangeProposalStatusPending {
			return fmt.Errorf("staged proposal status = %q, want pending", staged.Proposal.Payload.Status)
		}
		for _, pt := range pendingTargets {
			if _, err := saveEvidenceRefTx(ctx, tx, now, SaveEvidenceRefRequest{
				Payload: EvidenceRef{
					ID:                 pt.id,
					TargetRef:          pt.target,
					FieldPath:          "/coverageAmount",
					Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
					DocumentRefID:      fix.docID,
					Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
					EffectiveDate:      "2026-06-15",
					ObservedAt:         "2026-06-15T12:00:00Z",
					ExtractionMethod:   EvidenceMethodLLMExtraction,
					QualityState:       EvidenceQualityUnverifiedExtraction,
					VerificationStatus: EvidenceVerificationUnverified,
				},
				EffectiveAt: "2026-06-15",
				ProposalID:  "prop-c11-create-1",
			}); err != nil {
				return fmt.Errorf("saveEvidenceRefTx(%s -> %s): %w", pt.id, pt.target, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("atomic stage+evidence tx failed: %v", err)
	}

	// Without proposalId, targeting the still-uncommitted policy must fail closed.
	if _, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload: EvidenceRef{
			ID:                 "ev-pend-no-prop",
			TargetRef:          EvidenceTargetRef("policy:umb-pending-1"),
			FieldPath:          "/coverageAmount",
			Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
			DocumentRefID:      fix.docID,
			Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
			EffectiveDate:      "2026-06-15",
			ObservedAt:         "2026-06-15T12:00:00Z",
			ExtractionMethod:   EvidenceMethodLLMExtraction,
			QualityState:       EvidenceQualityUnverifiedExtraction,
			VerificationStatus: EvidenceVerificationUnverified,
		},
		EffectiveAt: "2026-06-15",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("pending target without proposalId err = %v, want ErrInvalidInput", err)
	}

	// Rejecting the proposal invalidates it as a pending create target.
	if _, err := h.RejectChangeProposal(ctx, RejectChangeProposalRequest{
		ID:               "prop-c11-create-1",
		ExpectedRevision: RevisionFromInt64(1),
		RejectedBy:       fix.entityID,
		RejectionReason:  "superseded",
	}); err != nil {
		t.Fatalf("RejectChangeProposal: %v", err)
	}
	if _, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload: EvidenceRef{
			ID:                 "ev-pend-after-reject",
			TargetRef:          EvidenceTargetRef("policy:umb-pending-1"),
			FieldPath:          "/coverageAmount",
			Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
			DocumentRefID:      fix.docID,
			Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
			EffectiveDate:      "2026-06-15",
			ObservedAt:         "2026-06-15T12:00:00Z",
			ExtractionMethod:   EvidenceMethodLLMExtraction,
			QualityState:       EvidenceQualityUnverifiedExtraction,
			VerificationStatus: EvidenceVerificationUnverified,
		},
		EffectiveAt: "2026-06-15",
		ProposalID:  "prop-c11-create-1",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("rejected proposal target err = %v, want ErrInvalidInput", err)
	}

	assertStoreVerifiesClean(t, st)
}

func TestEvidenceRefDocumentSnapshotAndURINonLeakage(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "sqlite")
	fix := seedEvidenceTestHousehold(t, h)

	amt := USDFromCents(150000000)
	// Omit documentSha256 and evidenceDigest: engine snapshots active DocumentRef.SHA256 and computes digest.
	saved, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload: EvidenceRef{
			ID:                 "ev-doc-snap-1",
			TargetRef:          EvidenceTargetRef("policy:" + fix.policyID),
			FieldPath:          "/coverageAmount",
			Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
			DocumentRefID:      fix.docID,
			Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T14:00:00Z",
			ExtractionMethod:   EvidenceMethodOCRExtraction,
			QualityState:       EvidenceQualityUnverifiedExtraction,
			VerificationStatus: EvidenceVerificationUnverified,
		},
		EffectiveAt: "2026-06-30",
	})
	if err != nil {
		t.Fatalf("SaveEvidenceRef(doc snapshot): %v", err)
	}
	if saved.Payload.DocumentSHA256 != fix.docSHA256 {
		t.Fatalf("snapshotted DocumentSHA256 = %q, want %q", saved.Payload.DocumentSHA256, fix.docSHA256)
	}
	wantDigest, err := ComputeEvidenceDigest(saved.Payload)
	if err != nil || saved.Payload.EvidenceDigest != wantDigest {
		t.Fatalf("EvidenceDigest = %q, want %q (err=%v)", saved.Payload.EvidenceDigest, wantDigest, err)
	}

	// Mismatched caller documentSha256 must fail closed without leaking DocumentRef.URI.
	_, err = h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload: EvidenceRef{
			ID:                 "ev-doc-bad-sha",
			TargetRef:          EvidenceTargetRef("policy:" + fix.policyID),
			FieldPath:          "/coverageAmount",
			Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
			DocumentRefID:      fix.docID,
			DocumentSHA256:     strings.Repeat("b", 64),
			Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T14:00:00Z",
			ExtractionMethod:   EvidenceMethodOCRExtraction,
			QualityState:       EvidenceQualityUnverifiedExtraction,
			VerificationStatus: EvidenceVerificationUnverified,
		},
		EffectiveAt: "2026-06-30",
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("mismatched documentSha256 err = %v, want ErrInvalidInput", err)
	}
	if strings.Contains(err.Error(), fix.canaryURI) || strings.Contains(err.Error(), "SecretDeed") {
		t.Fatalf("error leaked DocumentRef.URI: %v", err)
	}

	// Archived or missing DocumentRefID must fail closed.
	for _, badDocID := range []string{fix.archivedDocID, "doc-nonexistent"} {
		if _, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
			Payload: EvidenceRef{
				ID:                 "ev-bad-doc-" + badDocID,
				TargetRef:          EvidenceTargetRef("policy:" + fix.policyID),
				FieldPath:          "/coverageAmount",
				Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
				DocumentRefID:      badDocID,
				Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
				EffectiveDate:      "2026-06-30",
				ObservedAt:         "2026-06-30T14:00:00Z",
				ExtractionMethod:   EvidenceMethodOCRExtraction,
				QualityState:       EvidenceQualityUnverifiedExtraction,
				VerificationStatus: EvidenceVerificationUnverified,
			},
			EffectiveAt: "2026-06-30",
		}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("bad documentRefId %q err = %v, want ErrInvalidInput", badDocID, err)
		}
	}

	// Serialize saved EvidenceRef, ListEvidenceRefs, and AuditLog: canary URI must never appear.
	listed, err := h.ListEvidenceRefs(ctx, ListEvidenceRefsRequest{DocumentRefID: fix.docID})
	if err != nil {
		t.Fatalf("ListEvidenceRefs: %v", err)
	}
	auditRes, err := h.AuditLog(ctx, AuditLogRequest{
		TargetRef: &AuditLogTargetRef{Domain: "evidence-ref", KeyParts: []string{saved.Payload.ID}},
	})
	if err != nil {
		t.Fatalf("AuditLog(evidence-ref): %v", err)
	}
	for label, v := range map[string]any{
		"saved":    saved,
		"listed":   listed,
		"auditLog": auditRes,
	} {
		raw, mErr := json.Marshal(v)
		if mErr != nil {
			t.Fatalf("marshal %s: %v", label, mErr)
		}
		if strings.Contains(string(raw), fix.canaryURI) || strings.Contains(string(raw), "SecretDeed") {
			t.Fatalf("%s leaked DocumentRef.URI: %s", label, raw)
		}
	}

	assertStoreVerifiesClean(t, st)
}

func TestEvidenceRefDataSourceAuthorityHydrationAndPolicy(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "sqlite")
	fix := seedEvidenceTestHousehold(t, h)

	acctTarget := SourceTargetRef("account:" + fix.accountID)
	pricesRank := 5
	// Observed DataSource with rank 10 on account balances and rank 5 on global prices.
	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload: DataSource{
			ID:               "vanguard-stmt",
			Name:             "Vanguard Statements",
			Kind:             DataSourceKindStatementFile,
			ValuationPolicy:  ValuationPolicyObserved,
			SupportedDomains: []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainPrices},
			DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
				DataSourceDomainPrices: {GlobalAuthorityRank: &pricesRank},
			},
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         acctTarget,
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

	// Estimated DataSource with rank 30 on account balances (cannot back authoritative_observed alone).
	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload: DataSource{
			ID:               "est-feed",
			Name:             "Estimated Aggregator",
			Kind:             DataSourceKindManual,
			ValuationPolicy:  ValuationPolicyEstimated,
			SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         acctTarget,
					ExternalAccountID: "ext-est-1",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 30},
				},
			},
		},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveDataSource(est-feed): %v", err)
	}

	// Archived DataSource.
	archDS, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload: DataSource{
			ID:               "old-feed",
			Name:             "Old Feed",
			Kind:             DataSourceKindAggregator,
			ValuationPolicy:  ValuationPolicyObserved,
			SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
		},
		EffectiveAt: "2026-06-01",
	})
	if err != nil {
		t.Fatalf("SaveDataSource(old-feed): %v", err)
	}
	if _, err := h.ArchiveDataSource(ctx, ArchiveDataSourceRequest{
		ID:               "old-feed",
		EffectiveAt:      "2026-06-02",
		ExpectedRevision: archDS.Revision,
	}); err != nil {
		t.Fatalf("ArchiveDataSource(old-feed): %v", err)
	}

	// Seed a real A1 SourceRecord via IngestNormalizedBatch to verify SourceRecordID checks.
	balAmt := USDFromCents(14238743)
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:   "vanguard-stmt",
		ImportedAt: "2026-06-30T20:00:00Z",
		AccountValuations: []NormalizedAccountValuation{
			{
				ExternalRecordID: "bal-2026-06-30",
				TargetRef:        acctTarget,
				EffectiveDate:    "2026-06-30",
				Balance:          balAmt,
				ObservedAt:       "2026-06-30T20:00:00Z",
			},
		},
	}); err != nil {
		t.Fatalf("IngestNormalizedBatch: %v", err)
	}
	srID, err := FormatSourceRecordID("vanguard-stmt", DataSourceDomainBalances, "bal-2026-06-30")
	if err != nil {
		t.Fatalf("FormatSourceRecordID: %v", err)
	}

	// 1. Omitted authorityRank is hydrated from resolveBindingAuthorityTx (rank 10).
	evHydrated, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload: EvidenceRef{
			ID:                 "ev-a1-hydrated",
			TargetRef:          EvidenceTargetRef("account:" + fix.accountID),
			FieldPath:          "/balance",
			Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &balAmt},
			DataSourceID:       "vanguard-stmt",
			DataSourceDomain:   DataSourceDomainBalances,
			SourceRecordID:     srID,
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T20:00:00Z",
			ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
			QualityState:       EvidenceQualityAuthoritativeObserved,
			VerificationStatus: EvidenceVerificationVerified,
		},
		EffectiveAt: "2026-06-30",
	})
	if err != nil {
		t.Fatalf("SaveEvidenceRef(a1 hydrated): %v", err)
	}
	if evHydrated.Payload.AuthorityRank == nil || *evHydrated.Payload.AuthorityRank != 10 {
		t.Fatalf("hydrated authorityRank = %v, want 10", evHydrated.Payload.AuthorityRank)
	}

	// 2. Global prices domain hydrates globalAuthorityRank (rank 5) and rejects contradiction.
	evPrice, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload: EvidenceRef{
			ID:                 "ev-a1-price",
			TargetRef:          EvidenceTargetRef("account:" + fix.accountID),
			FieldPath:          "/nav",
			Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &balAmt},
			DataSourceID:       "vanguard-stmt",
			DataSourceDomain:   DataSourceDomainPrices,
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T20:00:00Z",
			ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
			QualityState:       EvidenceQualityAuthoritativeObserved,
			VerificationStatus: EvidenceVerificationVerified,
		},
		EffectiveAt: "2026-06-30",
	})
	if err != nil {
		t.Fatalf("SaveEvidenceRef(a1 prices): %v", err)
	}
	if evPrice.Payload.AuthorityRank == nil || *evPrice.Payload.AuthorityRank != 5 {
		t.Fatalf("hydrated global prices authorityRank = %v, want 5", evPrice.Payload.AuthorityRank)
	}

	// 3. Contradictory caller authorityRank fails closed.
	if _, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload: EvidenceRef{
			ID:                 "ev-a1-bad-rank",
			TargetRef:          EvidenceTargetRef("account:" + fix.accountID),
			FieldPath:          "/balance",
			Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &balAmt},
			DataSourceID:       "vanguard-stmt",
			DataSourceDomain:   DataSourceDomainBalances,
			AuthorityRank:      evidenceIntPtr(20),
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T20:00:00Z",
			ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
			QualityState:       EvidenceQualityAuthoritativeObserved,
			VerificationStatus: EvidenceVerificationVerified,
		},
		EffectiveAt: "2026-06-30",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("contradictory authorityRank err = %v, want ErrInvalidInput", err)
	}

	// 4. DataSource with ValuationPolicy=estimated cannot satisfy authoritative_observed without verified DocumentRef.
	if _, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload: EvidenceRef{
			ID:                 "ev-a1-est-auth",
			TargetRef:          EvidenceTargetRef("account:" + fix.accountID),
			FieldPath:          "/balance",
			Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &balAmt},
			DataSourceID:       "est-feed",
			DataSourceDomain:   DataSourceDomainBalances,
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T20:00:00Z",
			ExtractionMethod:   EvidenceMethodStructuredParser,
			QualityState:       EvidenceQualityAuthoritativeObserved,
			VerificationStatus: EvidenceVerificationVerified,
		},
		EffectiveAt: "2026-06-30",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("estimated DataSource authoritative_observed err = %v, want ErrInvalidInput", err)
	}

	// 5. Undeclared domain, unbound target, archived DataSource, and unknown/mismatched SourceRecordID fail closed.
	negativeCases := []struct {
		name    string
		payload EvidenceRef
	}{
		{
			name: "undeclared_domain",
			payload: EvidenceRef{
				ID: "ev-a1-neg-1", TargetRef: EvidenceTargetRef("account:" + fix.accountID), FieldPath: "/balance",
				Value: EvidenceValue{Kind: EvidenceValueUSD, USD: &balAmt}, DataSourceID: "vanguard-stmt",
				DataSourceDomain: DataSourceDomainHoldings, EffectiveDate: "2026-06-30", ObservedAt: "2026-06-30T20:00:00Z",
				ExtractionMethod: EvidenceMethodAuthoritativeFeed, QualityState: EvidenceQualityAuthoritativeObserved,
				VerificationStatus: EvidenceVerificationVerified,
			},
		},
		{
			name: "unbound_target",
			payload: EvidenceRef{
				ID: "ev-a1-neg-2", TargetRef: EvidenceTargetRef("property:" + fix.propertyID), FieldPath: "/balance",
				Value: EvidenceValue{Kind: EvidenceValueUSD, USD: &balAmt}, DataSourceID: "vanguard-stmt",
				DataSourceDomain: DataSourceDomainBalances, EffectiveDate: "2026-06-30", ObservedAt: "2026-06-30T20:00:00Z",
				ExtractionMethod: EvidenceMethodAuthoritativeFeed, QualityState: EvidenceQualityAuthoritativeObserved,
				VerificationStatus: EvidenceVerificationVerified,
			},
		},
		{
			name: "archived_datasource",
			payload: EvidenceRef{
				ID: "ev-a1-neg-3", TargetRef: EvidenceTargetRef("account:" + fix.accountID), FieldPath: "/balance",
				Value: EvidenceValue{Kind: EvidenceValueUSD, USD: &balAmt}, DataSourceID: "old-feed",
				DataSourceDomain: DataSourceDomainBalances, EffectiveDate: "2026-06-30", ObservedAt: "2026-06-30T20:00:00Z",
				ExtractionMethod: EvidenceMethodAuthoritativeFeed, QualityState: EvidenceQualityAuthoritativeObserved,
				VerificationStatus: EvidenceVerificationVerified,
			},
		},
		{
			name: "missing_source_record",
			payload: EvidenceRef{
				ID: "ev-a1-neg-4", TargetRef: EvidenceTargetRef("account:" + fix.accountID), FieldPath: "/balance",
				Value: EvidenceValue{Kind: EvidenceValueUSD, USD: &balAmt}, DataSourceID: "vanguard-stmt",
				DataSourceDomain: DataSourceDomainBalances, SourceRecordID: "vanguard-stmt|balances|missing",
				EffectiveDate: "2026-06-30", ObservedAt: "2026-06-30T20:00:00Z",
				ExtractionMethod: EvidenceMethodAuthoritativeFeed, QualityState: EvidenceQualityAuthoritativeObserved,
				VerificationStatus: EvidenceVerificationVerified,
			},
		},
		{
			name: "mismatched_source_record_owner",
			payload: EvidenceRef{
				ID: "ev-a1-neg-5", TargetRef: EvidenceTargetRef("account:" + fix.accountID), FieldPath: "/balance",
				Value: EvidenceValue{Kind: EvidenceValueUSD, USD: &balAmt}, DataSourceID: "est-feed",
				DataSourceDomain: DataSourceDomainBalances, SourceRecordID: srID,
				EffectiveDate: "2026-06-30", ObservedAt: "2026-06-30T20:00:00Z",
				ExtractionMethod: EvidenceMethodStructuredParser, QualityState: EvidenceQualityEstimated,
				VerificationStatus: EvidenceVerificationUnverified,
			},
		},
	}
	for _, tc := range negativeCases {
		if _, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{Payload: tc.payload, EffectiveAt: "2026-06-30"}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s: err = %v, want ErrInvalidInput", tc.name, err)
		}
	}

	assertStoreVerifiesClean(t, st)
}

func TestEvidenceRefAutomatedExtractionAndModelConfidenceIsolation(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "memory")
	fix := seedEvidenceTestHousehold(t, h)

	amt := USDFromCents(150000000)
	for _, method := range []EvidenceExtractionMethod{
		EvidenceMethodOCRExtraction,
		EvidenceMethodLLMExtraction,
		EvidenceMethodHybridExtraction,
	} {
		// 1. Direct creation as authoritative_observed or verified MUST fail even at modelConfidenceBps == 10000
		//    and even if verifiedByEntityId/verifiedAt are supplied on SaveEvidenceRef create.
		blocked := []struct {
			name string
			ev   EvidenceRef
		}{
			{
				name: "direct_authoritative_unverified_actor",
				ev: EvidenceRef{
					ID: "ev-auto-1-" + string(method), TargetRef: EvidenceTargetRef("policy:" + fix.policyID),
					FieldPath: "/coverageAmount", Value: EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
					DocumentRefID: fix.docID, Locator: &EvidenceLocator{PageStart: evidenceIntPtr(1)},
					EffectiveDate: "2026-06-30", ObservedAt: "2026-06-30T14:00:00Z",
					ExtractionMethod: method, QualityState: EvidenceQualityAuthoritativeObserved,
					VerificationStatus: EvidenceVerificationVerified, ModelConfidenceBps: evidenceIntPtr(10000),
				},
			},
			{
				name: "direct_authoritative_with_entity_on_create",
				ev: EvidenceRef{
					ID: "ev-auto-2-" + string(method), TargetRef: EvidenceTargetRef("policy:" + fix.policyID),
					FieldPath: "/coverageAmount", Value: EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
					DocumentRefID: fix.docID, Locator: &EvidenceLocator{PageStart: evidenceIntPtr(1)},
					EffectiveDate: "2026-06-30", ObservedAt: "2026-06-30T14:00:00Z",
					ExtractionMethod: method, QualityState: EvidenceQualityAuthoritativeObserved,
					VerificationStatus: EvidenceVerificationVerified, ModelConfidenceBps: evidenceIntPtr(10000),
					VerifiedAt: "2026-06-30T14:01:00Z", VerifiedByEntityID: fix.entityID,
				},
			},
			{
				name: "direct_verified_manual_attested_on_create",
				ev: EvidenceRef{
					ID: "ev-auto-3-" + string(method), TargetRef: EvidenceTargetRef("policy:" + fix.policyID),
					FieldPath: "/coverageAmount", Value: EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
					DocumentRefID: fix.docID, Locator: &EvidenceLocator{PageStart: evidenceIntPtr(1)},
					EffectiveDate: "2026-06-30", ObservedAt: "2026-06-30T14:00:00Z",
					ExtractionMethod: method, QualityState: EvidenceQualityManualAttested,
					VerificationStatus: EvidenceVerificationVerified, ModelConfidenceBps: evidenceIntPtr(10000),
					VerifiedAt: "2026-06-30T14:01:00Z", VerifiedByEntityID: fix.entityID,
				},
			},
			{
				name: "unverified_extraction_created_rejected",
				ev: EvidenceRef{
					ID: "ev-auto-4-" + string(method), TargetRef: EvidenceTargetRef("policy:" + fix.policyID),
					FieldPath: "/coverageAmount", Value: EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
					DocumentRefID: fix.docID, Locator: &EvidenceLocator{PageStart: evidenceIntPtr(1)},
					EffectiveDate: "2026-06-30", ObservedAt: "2026-06-30T14:00:00Z",
					ExtractionMethod: method, QualityState: EvidenceQualityUnverifiedExtraction,
					VerificationStatus: EvidenceVerificationRejected, ModelConfidenceBps: evidenceIntPtr(10000),
					VerifiedAt: "2026-06-30T14:01:00Z", VerifiedByEntityID: fix.entityID,
				},
			},
		}
		for _, tc := range blocked {
			if _, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{Payload: tc.ev, EffectiveAt: "2026-06-30"}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("%s/%s err = %v, want ErrInvalidInput", method, tc.name, err)
			}
		}

		// 2. Creating as unverified_extraction + unverified with modelConfidenceBps == 10000 succeeds and stays unverified.
		saved, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
			Payload: EvidenceRef{
				ID:                 "ev-auto-ok-" + string(method),
				TargetRef:          EvidenceTargetRef("policy:" + fix.policyID),
				FieldPath:          "/coverageAmount",
				Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
				DocumentRefID:      fix.docID,
				Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
				EffectiveDate:      "2026-06-30",
				ObservedAt:         "2026-06-30T14:00:00Z",
				ExtractionMethod:   method,
				QualityState:       EvidenceQualityUnverifiedExtraction,
				VerificationStatus: EvidenceVerificationUnverified,
				ModelConfidenceBps: evidenceIntPtr(10000),
			},
			EffectiveAt: "2026-06-30",
		})
		if err != nil {
			t.Fatalf("%s valid unverified create: %v", method, err)
		}
		if saved.Payload.QualityState != EvidenceQualityUnverifiedExtraction || saved.Payload.VerificationStatus != EvidenceVerificationUnverified {
			t.Fatalf("%s unexpected state: %s / %s", method, saved.Payload.QualityState, saved.Payload.VerificationStatus)
		}
	}

	assertStoreVerifiesClean(t, st)
}

func TestVerifyEvidenceRefCase3AndGuards(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, st := openDataSourceTestHousehold(t, backend)
			fix := seedEvidenceTestHousehold(t, h)

			// Financial Case 3 setup: active loan:mortgage-1 backed by verified May baseline.
			mayBal := USDFromCents(31245018)
			baseline, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
				Payload: EvidenceRef{
					ID:                 "ev-loan-may",
					TargetRef:          EvidenceTargetRef("loan:" + fix.loanID),
					FieldPath:          "/remainingBalance",
					Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &mayBal},
					DocumentRefID:      fix.docID,
					Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Principal Summary"},
					EffectiveDate:      "2026-05-31",
					ObservedAt:         "2026-05-31T20:00:00Z",
					ExtractionMethod:   EvidenceMethodManualEntry,
					QualityState:       EvidenceQualityAuthoritativeObserved,
					VerificationStatus: EvidenceVerificationVerified,
					VerifiedAt:         "2026-05-31T20:05:00Z",
					VerifiedByEntityID: fix.entityID,
				},
				EffectiveAt: "2026-05-31",
			})
			if err != nil {
				t.Fatalf("SaveEvidenceRef(ev-loan-may): %v", err)
			}

			// OCR misreads $312,450.18 as $31,245.02 with 100.00% confidence (10000 bps).
			badOCRBal := USDFromCents(3124502)
			ocrEv, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
				Payload: EvidenceRef{
					ID:                 "ev-loan-ocr-bal",
					TargetRef:          EvidenceTargetRef("loan:" + fix.loanID),
					FieldPath:          "/remainingBalance",
					Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &badOCRBal},
					DocumentRefID:      fix.docID,
					Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), LineOrBox: "Principal Balance"},
					EffectiveDate:      "2026-06-30",
					ObservedAt:         "2026-06-30T15:00:00Z",
					ExtractionMethod:   EvidenceMethodOCRExtraction,
					QualityState:       EvidenceQualityUnverifiedExtraction,
					VerificationStatus: EvidenceVerificationUnverified,
					ModelConfidenceBps: evidenceIntPtr(10000),
					ExtractionAgent:    "ocr-v2",
				},
				EffectiveAt: "2026-06-30",
			})
			if err != nil {
				t.Fatalf("SaveEvidenceRef(ev-loan-ocr-bal): %v", err)
			}

			// Guard 1: nonexistent or archived verifiedByEntityId fails closed with zero mutation.
			for _, badEnt := range []string{"no-such-entity", fix.archivedEntityID} {
				if _, err := h.VerifyEvidenceRef(ctx, VerifyEvidenceRefRequest{
					ID:                 ocrEv.Payload.ID,
					Action:             VerifyEvidenceActionReject,
					VerifiedByEntityID: badEnt,
					VerifiedAt:         "2026-07-02T10:00:00Z",
					ExpectedRevision:   ocrEv.Revision,
				}); !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("VerifyEvidenceRef(bad entity %q) err = %v, want ErrInvalidInput", badEnt, err)
				}
			}

			// Guard 2: reject OCR extraction via active C1 entity (Case 3).
			rejected, err := h.VerifyEvidenceRef(ctx, VerifyEvidenceRefRequest{
				ID:                 ocrEv.Payload.ID,
				Action:             VerifyEvidenceActionReject,
				VerifiedByEntityID: fix.entityID,
				VerifiedAt:         "2026-07-02T10:00:00Z",
				EffectiveAt:        "2026-07-02",
				VerificationNote:   "OCR misplaced decimal point ($31,245.02 vs $312,450.18)",
				ExpectedRevision:   ocrEv.Revision,
			})
			if err != nil {
				t.Fatalf("VerifyEvidenceRef(reject): %v", err)
			}
			if rejected.Revision != RevisionFromInt64(2) {
				t.Fatalf("rejected revision = %q, want 2", rejected.Revision)
			}
			if rejected.Payload.VerificationStatus != EvidenceVerificationRejected {
				t.Fatalf("verificationStatus = %q, want rejected", rejected.Payload.VerificationStatus)
			}
			if rejected.Payload.QualityState != EvidenceQualityUnverifiedExtraction {
				t.Fatalf("qualityState = %q, want unverified_extraction", rejected.Payload.QualityState)
			}
			if rejected.Payload.EvidenceDigest != ocrEv.Payload.EvidenceDigest {
				t.Fatalf("reject mutated evidenceDigest: %q != %q", rejected.Payload.EvidenceDigest, ocrEv.Payload.EvidenceDigest)
			}
			if rejected.ActorEntityID != fix.entityID {
				t.Fatalf("actorEntityId = %q, want %q", rejected.ActorEntityID, fix.entityID)
			}

			// Guard 3: stale expectedRevision fails closed with ErrRevisionConflict (zero write).
			if _, err := h.VerifyEvidenceRef(ctx, VerifyEvidenceRefRequest{
				ID:                 ocrEv.Payload.ID,
				Action:             VerifyEvidenceActionVerify,
				VerifiedByEntityID: fix.entityID,
				VerifiedAt:         "2026-07-03T10:00:00Z",
				ExpectedRevision:   RevisionFromInt64(1),
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("stale expectedRevision err = %v, want ErrRevisionConflict", err)
			}

			// Baseline ev-loan-may remains clean active truth.
			gotBase, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: baseline.Payload.ID})
			if err != nil || gotBase.Revision != RevisionFromInt64(1) || gotBase.Payload.VerificationStatus != EvidenceVerificationVerified {
				t.Fatalf("baseline disturbed: %+v err=%v", gotBase, err)
			}

			// Verify audit-log recorded both rev 1 (unverified) and rev 2 (rejected) for ev-loan-ocr-bal.
			auditRes, err := h.AuditLog(ctx, AuditLogRequest{
				TargetRef: &AuditLogTargetRef{Domain: "evidence-ref", KeyParts: []string{ocrEv.Payload.ID}},
			})
			if err != nil {
				t.Fatalf("AuditLog: %v", err)
			}
			if len(auditRes.Entries) != 2 {
				t.Fatalf("audit entries for %s = %d, want 2", ocrEv.Payload.ID, len(auditRes.Entries))
			}

			// Verify promotion workflow on an automated extraction -> authoritative_observed,
			// preserving snapshotted DocumentSHA256 even after DocumentRef.SHA256 later changes.
			rateBps := 612
			evRate, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
				Payload: EvidenceRef{
					ID:                 "ev-loan-ocr-rate",
					TargetRef:          EvidenceTargetRef("loan:" + fix.loanID),
					FieldPath:          "/interestRateBps",
					Value:              EvidenceValue{Kind: EvidenceValueBps, Bps: &rateBps},
					DocumentRefID:      fix.docID,
					Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), LineOrBox: "Interest Rate"},
					EffectiveDate:      "2026-06-30",
					ObservedAt:         "2026-06-30T15:00:00Z",
					ExtractionMethod:   EvidenceMethodLLMExtraction,
					QualityState:       EvidenceQualityUnverifiedExtraction,
					VerificationStatus: EvidenceVerificationUnverified,
				},
				EffectiveAt: "2026-06-30",
			})
			if err != nil {
				t.Fatalf("SaveEvidenceRef(ev-loan-ocr-rate): %v", err)
			}

			// Mutate DocumentRef.SHA256 after evidence creation.
			curDoc, err := h.GetDocumentRef(ctx, GetDocumentRefRequest{ID: fix.docID})
			if err != nil {
				t.Fatalf("GetDocumentRef: %v", err)
			}
			updatedDoc := curDoc.Payload
			updatedDoc.SHA256 = strings.Repeat("d", 64)
			if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
				Payload:          updatedDoc,
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: curDoc.Revision,
			}); err != nil {
				t.Fatalf("SaveDocumentRef(update sha): %v", err)
			}

			verifiedRate, err := h.VerifyEvidenceRef(ctx, VerifyEvidenceRefRequest{
				ID:                  evRate.Payload.ID,
				Action:              VerifyEvidenceActionVerify,
				VerifiedByEntityID:  fix.entityID,
				VerifiedAt:          "2026-07-02T11:00:00Z",
				EffectiveAt:         "2026-07-02",
				PromoteQualityState: EvidenceQualityAuthoritativeObserved,
				VerificationNote:    "Confirmed 6.12% on page 1",
				ExpectedRevision:    evRate.Revision,
			})
			if err != nil {
				t.Fatalf("VerifyEvidenceRef(verify+promote): %v", err)
			}
			if verifiedRate.Payload.QualityState != EvidenceQualityAuthoritativeObserved || verifiedRate.Payload.VerificationStatus != EvidenceVerificationVerified {
				t.Fatalf("verifiedRate state = %s/%s, want authoritative_observed/verified", verifiedRate.Payload.QualityState, verifiedRate.Payload.VerificationStatus)
			}
			if verifiedRate.Payload.DocumentSHA256 != fix.docSHA256 {
				t.Fatalf("VerifyEvidenceRef overwrote snapshotted DocumentSHA256: got %q, want %q", verifiedRate.Payload.DocumentSHA256, fix.docSHA256)
			}
			if verifiedRate.Payload.EvidenceDigest != evRate.Payload.EvidenceDigest {
				t.Fatalf("VerifyEvidenceRef mutated EvidenceDigest")
			}

			// Manual-only evidence cannot be promoted to authoritative_observed without DocumentRef or observed DataSource.
			manualOnly, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
				Payload: EvidenceRef{
					ID:                 "ev-manual-inferred",
					TargetRef:          EvidenceTargetRef("loan:" + fix.loanID),
					FieldPath:          "/escrowBalance",
					Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &mayBal},
					EffectiveDate:      "2026-06-30",
					ObservedAt:         "2026-06-30T15:00:00Z",
					ExtractionMethod:   EvidenceMethodDerivedCalculation,
					QualityState:       EvidenceQualityInferred,
					VerificationStatus: EvidenceVerificationUnverified,
				},
				EffectiveAt: "2026-06-30",
			})
			if err != nil {
				t.Fatalf("SaveEvidenceRef(ev-manual-inferred): %v", err)
			}
			if _, err := h.VerifyEvidenceRef(ctx, VerifyEvidenceRefRequest{
				ID:                  manualOnly.Payload.ID,
				Action:              VerifyEvidenceActionVerify,
				VerifiedByEntityID:  fix.entityID,
				VerifiedAt:          "2026-07-02T12:00:00Z",
				PromoteQualityState: EvidenceQualityAuthoritativeObserved,
				ExpectedRevision:    manualOnly.Revision,
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("promote manual-only to authoritative_observed err = %v, want ErrInvalidInput", err)
			}
			// Promoting manual-only to manual_attested succeeds.
			promotedManual, err := h.VerifyEvidenceRef(ctx, VerifyEvidenceRefRequest{
				ID:                  manualOnly.Payload.ID,
				Action:              VerifyEvidenceActionVerify,
				VerifiedByEntityID:  fix.entityID,
				VerifiedAt:          "2026-07-02T12:05:00Z",
				PromoteQualityState: EvidenceQualityManualAttested,
				ExpectedRevision:    manualOnly.Revision,
			})
			if err != nil {
				t.Fatalf("VerifyEvidenceRef(manual_attested): %v", err)
			}
			if promotedManual.Payload.QualityState != EvidenceQualityManualAttested || promotedManual.Payload.VerificationStatus != EvidenceVerificationVerified {
				t.Fatalf("promotedManual state = %s/%s, want manual_attested/verified", promotedManual.Payload.QualityState, promotedManual.Payload.VerificationStatus)
			}

			assertStoreVerifiesClean(t, st)
		})
	}
}

func TestEvidenceRefBiTemporalConcurrencySecretsAndFilters(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "sqlite")
	fix := seedEvidenceTestHousehold(t, h)

	amt := USDFromCents(50000000)
	// Rev 1 effective 2026-06-01 (unverified, with unsorted RelatedRevisions).
	rev1, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload: EvidenceRef{
			ID:                 "ev-bitemp-1",
			TargetRef:          EvidenceTargetRef("policy:" + fix.policyID),
			FieldPath:          "/coverageAmount",
			Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
			DocumentRefID:      fix.docID,
			Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Summary"},
			EffectiveDate:      "2026-06-01",
			ObservedAt:         "2026-06-01T10:00:00Z",
			ExtractionMethod:   EvidenceMethodOCRExtraction,
			QualityState:       EvidenceQualityUnverifiedExtraction,
			VerificationStatus: EvidenceVerificationUnverified,
			IntakeID:           "intake-2026-01",
			RelatedRevisions: []EvidenceRelatedRevision{
				{TargetRef: AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{fix.policyID}}, Revision: RevisionFromInt64(1)},
				{TargetRef: AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{fix.docID}}, Revision: RevisionFromInt64(1)},
			},
		},
		EffectiveAt: "2026-06-01",
	})
	if err != nil {
		t.Fatalf("SaveEvidenceRef(rev1): %v", err)
	}
	if len(rev1.Payload.RelatedRevisions) != 2 || rev1.Payload.RelatedRevisions[0].TargetRef.Domain != "document-ref" {
		t.Fatalf("RelatedRevisions not canonically sorted: %+v", rev1.Payload.RelatedRevisions)
	}

	// Duplicate create fails with ErrAlreadyExists.
	if _, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload:     rev1.Payload,
		EffectiveAt: "2026-06-01",
	}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
	}

	// Guarded no-op update returns rev 1 unchanged.
	noop, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload:          rev1.Payload,
		EffectiveAt:      "2026-06-01",
		ExpectedRevision: rev1.Revision,
	})
	if err != nil {
		t.Fatalf("guarded no-op update: %v", err)
	}
	if noop.Revision != RevisionFromInt64(1) {
		t.Fatalf("guarded no-op bumped revision to %q", noop.Revision)
	}

	// Stale revision update fails with ErrRevisionConflict.
	if _, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload:          rev1.Payload,
		EffectiveAt:      "2026-06-02",
		ExpectedRevision: RevisionFromInt64(9),
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale update err = %v, want ErrRevisionConflict", err)
	}

	// Rev 2 effective 2026-07-01 via VerifyEvidenceRef (auto-promotes unverified_extraction -> authoritative_observed).
	rev2, err := h.VerifyEvidenceRef(ctx, VerifyEvidenceRefRequest{
		ID:                 rev1.Payload.ID,
		Action:             VerifyEvidenceActionVerify,
		VerifiedByEntityID: fix.entityID,
		VerifiedAt:         "2026-07-01T10:00:00Z",
		EffectiveAt:        "2026-07-01",
		ExpectedRevision:   rev1.Revision,
	})
	if err != nil {
		t.Fatalf("VerifyEvidenceRef(rev2): %v", err)
	}
	if rev2.Revision != RevisionFromInt64(2) || rev2.Payload.QualityState != EvidenceQualityAuthoritativeObserved {
		t.Fatalf("rev2 = (%s, %s), want (2, authoritative_observed)", rev2.Revision, rev2.Payload.QualityState)
	}

	// Archive with stale revision fails with ErrRevisionConflict.
	if _, err := h.ArchiveEvidenceRef(ctx, ArchiveEvidenceRefRequest{
		ID:               rev1.Payload.ID,
		EffectiveAt:      "2026-08-01",
		ExpectedRevision: RevisionFromInt64(1),
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale archive err = %v, want ErrRevisionConflict", err)
	}

	// Rev 3 effective 2026-08-01: tombstone archive.
	rev3, err := h.ArchiveEvidenceRef(ctx, ArchiveEvidenceRefRequest{
		ID:               rev1.Payload.ID,
		EffectiveAt:      "2026-08-01",
		ExpectedRevision: rev2.Revision,
	})
	if err != nil {
		t.Fatalf("ArchiveEvidenceRef(rev3): %v", err)
	}
	if rev3.Revision != RevisionFromInt64(3) || rev3.Status != EnvelopeStatusTombstoned {
		t.Fatalf("rev3 = (%s, %s), want (3, tombstoned)", rev3.Revision, rev3.Status)
	}

	// Current reads fail with ErrNotFound; re-creating reserved ID fails with ErrAlreadyExists.
	if _, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: rev1.Payload.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetEvidenceRef(archived) err = %v, want ErrNotFound", err)
	}
	if _, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload:     rev1.Payload,
		EffectiveAt: "2026-08-02",
	}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("re-create archived ID err = %v, want ErrAlreadyExists", err)
	}

	// Bi-temporal replay via GetEvidenceRef(asOf) and ListEvidenceRefs(asOf).
	if _, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: rev1.Payload.ID, AsOf: "2026-05-31"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetEvidenceRef(asOf 2026-05-31) err = %v, want ErrNotFound", err)
	}
	asOfJune, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: rev1.Payload.ID, AsOf: "2026-06-15"})
	if err != nil || asOfJune.Revision != RevisionFromInt64(1) || asOfJune.Payload.VerificationStatus != EvidenceVerificationUnverified {
		t.Fatalf("GetEvidenceRef(asOf 2026-06-15) = (%+v, %v), want rev 1 unverified", asOfJune, err)
	}
	asOfJuly, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: rev1.Payload.ID, AsOf: "2026-07-15"})
	if err != nil || asOfJuly.Revision != RevisionFromInt64(2) || asOfJuly.Payload.VerificationStatus != EvidenceVerificationVerified {
		t.Fatalf("GetEvidenceRef(asOf 2026-07-15) = (%+v, %v), want rev 2 verified", asOfJuly, err)
	}
	if _, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: rev1.Payload.ID, AsOf: "2026-08-15"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetEvidenceRef(asOf 2026-08-15) err = %v, want ErrNotFound", err)
	}

	// Conjunctive filters on ListEvidenceRefs(asOf: 2026-07-15).
	matched, err := h.ListEvidenceRefs(ctx, ListEvidenceRefsRequest{
		TargetRef:          EvidenceTargetRef("policy:" + fix.policyID),
		FieldPath:          "/coverageAmount",
		DocumentRefID:      fix.docID,
		IntakeID:           "intake-2026-01",
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
		AsOf:               "2026-07-15",
	})
	if err != nil || len(matched) != 1 || matched[0].Payload.ID != rev1.Payload.ID {
		t.Fatalf("ListEvidenceRefs(filtered asOf 2026-07-15) = (%+v, %v), want 1 match", matched, err)
	}
	emptyList, err := h.ListEvidenceRefs(ctx, ListEvidenceRefsRequest{
		VerificationStatus: EvidenceVerificationRejected,
		AsOf:               "2026-07-15",
	})
	if err != nil || emptyList == nil || len(emptyList) != 0 {
		t.Fatalf("ListEvidenceRefs(zero match) = (%#v, %v), want non-nil empty slice", emptyList, err)
	}

	// Secret/credential rejection with zero echo across SaveEvidenceRef and VerifyEvidenceRef.
	secretToken := "sk_live_SuperSecretEvidence9999"
	_, err = h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload: EvidenceRef{
			ID:                 "ev-secret-1",
			TargetRef:          EvidenceTargetRef("policy:" + fix.policyID),
			FieldPath:          "/coverageAmount",
			Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T10:00:00Z",
			ExtractionMethod:   EvidenceMethodDerivedCalculation,
			QualityState:       EvidenceQualityInferred,
			VerificationStatus: EvidenceVerificationUnverified,
			Notes:              "leaked token " + secretToken,
		},
		EffectiveAt: "2026-06-30",
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("secret note err = %v, want ErrInvalidInput", err)
	}
	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("secret rejection echoed token: %v", err)
	}

	evActive, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload: EvidenceRef{
			ID:                 "ev-verify-secret-target",
			TargetRef:          EvidenceTargetRef("policy:" + fix.policyID),
			FieldPath:          "/coverageAmount",
			Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
			DocumentRefID:      fix.docID,
			Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T10:00:00Z",
			ExtractionMethod:   EvidenceMethodOCRExtraction,
			QualityState:       EvidenceQualityUnverifiedExtraction,
			VerificationStatus: EvidenceVerificationUnverified,
		},
		EffectiveAt: "2026-06-30",
	})
	if err != nil {
		t.Fatalf("SaveEvidenceRef(ev-verify-secret-target): %v", err)
	}
	_, err = h.VerifyEvidenceRef(ctx, VerifyEvidenceRefRequest{
		ID:                 evActive.Payload.ID,
		Action:             VerifyEvidenceActionVerify,
		VerifiedByEntityID: fix.entityID,
		VerifiedAt:         "2026-07-01T10:00:00Z",
		VerificationNote:   "Bearer " + secretToken,
		ExpectedRevision:   evActive.Revision,
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("VerifyEvidenceRef secret note err = %v, want ErrInvalidInput", err)
	}
	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("VerifyEvidenceRef secret rejection echoed token: %v", err)
	}

	// SupersededByEvidenceID validation: missing/archived target fails closed,
	// active target succeeds, and VerifyEvidenceRef rejects superseded records with ErrRevisionConflict.
	evWinner, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload: EvidenceRef{
			ID:                 "ev-winner-1",
			TargetRef:          EvidenceTargetRef("policy:" + fix.policyID),
			FieldPath:          "/coverageAmount",
			Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
			DocumentRefID:      fix.docID,
			Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(2)},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T10:05:00Z",
			ExtractionMethod:   EvidenceMethodManualEntry,
			QualityState:       EvidenceQualityAuthoritativeObserved,
			VerificationStatus: EvidenceVerificationVerified,
			VerifiedAt:         "2026-06-30T10:06:00Z",
			VerifiedByEntityID: fix.entityID,
		},
		EffectiveAt: "2026-06-30",
	})
	if err != nil {
		t.Fatalf("SaveEvidenceRef(ev-winner-1): %v", err)
	}
	for _, badSuperID := range []string{"ev-missing", rev1.Payload.ID} {
		badSuperPayload := evActive.Payload
		badSuperPayload.VerificationStatus = EvidenceVerificationSuperseded
		badSuperPayload.SupersededByEvidenceID = badSuperID
		if _, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
			Payload:          badSuperPayload,
			EffectiveAt:      "2026-07-02",
			ExpectedRevision: evActive.Revision,
		}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("supersededByEvidenceId %q err = %v, want ErrInvalidInput", badSuperID, err)
		}
	}
	supPayload := evActive.Payload
	supPayload.VerificationStatus = EvidenceVerificationSuperseded
	supPayload.SupersededByEvidenceID = evWinner.Payload.ID
	supSaved, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload:          supPayload,
		EffectiveAt:      "2026-07-02",
		ExpectedRevision: evActive.Revision,
	})
	if err != nil {
		t.Fatalf("SaveEvidenceRef(superseded): %v", err)
	}
	if _, err := h.VerifyEvidenceRef(ctx, VerifyEvidenceRefRequest{
		ID:                 supSaved.Payload.ID,
		Action:             VerifyEvidenceActionVerify,
		VerifiedByEntityID: fix.entityID,
		VerifiedAt:         "2026-07-03T10:00:00Z",
		ExpectedRevision:   supSaved.Revision,
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("VerifyEvidenceRef(superseded) err = %v, want ErrRevisionConflict", err)
	}

	// Verify HouseholdState reflects active EvidenceRef count cleanly.
	state, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	if state.EvidenceRefs.Count != 2 {
		t.Fatalf("HouseholdState.EvidenceRefs.Count = %d, want 2", state.EvidenceRefs.Count)
	}

	assertStoreVerifiesClean(t, st)
}

func TestEvidenceRefConcurrentOptimisticLocking(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "memory")
	fix := seedEvidenceTestHousehold(t, h)

	amt := USDFromCents(1000000)
	base, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
		Payload: EvidenceRef{
			ID:                 "ev-race-1",
			TargetRef:          EvidenceTargetRef("policy:" + fix.policyID),
			FieldPath:          "/coverageAmount",
			Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
			DocumentRefID:      fix.docID,
			Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T10:00:00Z",
			ExtractionMethod:   EvidenceMethodOCRExtraction,
			QualityState:       EvidenceQualityUnverifiedExtraction,
			VerificationStatus: EvidenceVerificationUnverified,
		},
		EffectiveAt: "2026-06-30",
	})
	if err != nil {
		t.Fatalf("SaveEvidenceRef(base): %v", err)
	}

	const workers = 8
	var (
		wg        sync.WaitGroup
		wins      atomic.Int32
		conflicts atomic.Int32
		otherErrs atomic.Int32
	)
	for i := 0; i < workers; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, vErr := h.VerifyEvidenceRef(ctx, VerifyEvidenceRefRequest{
				ID:                 base.Payload.ID,
				Action:             VerifyEvidenceActionVerify,
				VerifiedByEntityID: fix.entityID,
				VerifiedAt:         "2026-07-01T10:00:00Z",
				EffectiveAt:        "2026-07-01",
				VerificationNote:   fmt.Sprintf("worker-%d", i),
				ExpectedRevision:   base.Revision,
			})
			switch {
			case vErr == nil:
				wins.Add(1)
			case errors.Is(vErr, ErrRevisionConflict):
				conflicts.Add(1)
			default:
				otherErrs.Add(1)
			}
		}()
	}
	// Concurrent readers while VerifyEvidenceRef writers race.
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, gErr := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: base.Payload.ID}); gErr != nil {
				otherErrs.Add(1)
			}
			if _, lErr := h.ListEvidenceRefs(ctx, ListEvidenceRefsRequest{TargetRef: EvidenceTargetRef("policy:" + fix.policyID)}); lErr != nil {
				otherErrs.Add(1)
			}
		}()
	}
	wg.Wait()

	if wins.Load() != 1 || conflicts.Load() != workers-1 || otherErrs.Load() != 0 {
		t.Fatalf("race results: wins=%d conflicts=%d otherErrs=%d, want 1/%d/0", wins.Load(), conflicts.Load(), otherErrs.Load(), workers-1)
	}
	finalEnv, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: base.Payload.ID})
	if err != nil || finalEnv.Revision != RevisionFromInt64(2) || finalEnv.Payload.VerificationStatus != EvidenceVerificationVerified {
		t.Fatalf("final state = (%+v, %v), want rev 2 verified", finalEnv, err)
	}

	assertStoreVerifiesClean(t, st)
}

func TestEvidenceRefUnsupportedSchemaVersionFailsClosed(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "memory")

	futureEnv, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
		SchemaVersion: EvidenceRefSchemaVersion + 1,
		Revision:      "1",
		Status:        storage.EnvelopeStatusActive,
		EffectiveAt:   "2026-06-30",
		RecordedAt:    "2026-06-30T10:00:00Z",
		Payload:       json.RawMessage(`{"id":"ev-future"}`),
	})
	if err != nil {
		t.Fatalf("EncodeEnvelope: %v", err)
	}
	curBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: string(futureEnv)})
	if err != nil {
		t.Fatalf("marshal RevisionRecord: %v", err)
	}
	if err := st.Update(ctx, func(w household.Writer) error {
		return storage.WriteDual(w, storage.DualWriteRequest{
			CurrentCollection:  evidenceRefCollection,
			RevisionCollection: evidenceRefRevisionCollection,
			EntityParts:        []string{"ev-future"},
			CurrentValue:       curBytes,
			SchemaVersion:      EvidenceRefSchemaVersion + 1,
			Revision:           1,
			EffectiveAt:        "2026-06-30",
			RecordedAt:         time.Date(2026, 6, 30, 10, 0, 0, 0, time.UTC),
			Payload:            json.RawMessage(`{"id":"ev-future"}`),
		})
	}); err != nil {
		t.Fatalf("seed future schemaVersion: %v", err)
	}

	if _, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: "ev-future"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("GetEvidenceRef(current) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: "ev-future", AsOf: "2026-07-01"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("GetEvidenceRef(asOf) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.ListEvidenceRefs(ctx, ListEvidenceRefsRequest{}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("ListEvidenceRefs(current) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.ListEvidenceRefs(ctx, ListEvidenceRefsRequest{AsOf: "2026-07-01"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("ListEvidenceRefs(asOf) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
}
