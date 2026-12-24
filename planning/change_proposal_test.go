package planning

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/household/postgres"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func disposableChangeProposalPostgres(t *testing.T) string {
	t.Helper()
	target := os.Getenv("PLANFI_TEST_POSTGRES")
	if target == "" {
		t.Skip("set PLANFI_TEST_POSTGRES to run against a disposable PostgreSQL server")
	}
	u, err := url.Parse(target)
	if err != nil {
		t.Fatalf("invalid PLANFI_TEST_POSTGRES URL: %v", err)
	}
	admin, err := sql.Open("postgres", target)
	if err != nil {
		t.Fatalf("sql.Open(postgres): %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	var suffix [10]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	name := "planfi_cp_" + hex.EncodeToString(suffix[:])
	if _, err := admin.ExecContext(t.Context(), "CREATE DATABASE "+name); err != nil {
		t.Fatalf("CREATE DATABASE %s: %v", name, err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP DATABASE " + name); err != nil {
			t.Errorf("DROP DATABASE %s: %v", name, err)
		}
	})
	u.Path = "/" + name
	return u.String()
}

func openChangeProposalTestHousehold(t *testing.T, backend string) *Household {
	t.Helper()
	ctx := t.Context()
	switch backend {
	case "memory":
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore(memory): %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	case "sqlite":
		requireSQLite(t)
		path := filepath.Join(t.TempDir(), "change-proposal.sqlite")
		h, err := Open(ctx, path)
		if err != nil {
			t.Fatalf("Open(sqlite): %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	case "postgres":
		db, err := postgres.Open(ctx, disposableChangeProposalPostgres(t))
		if err != nil {
			t.Fatalf("postgres.Open: %v", err)
		}
		h, err := WithStore(db)
		if err != nil {
			_ = db.Close()
			t.Fatalf("WithStore(postgres): %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	default:
		t.Fatalf("unknown backend %q", backend)
		return nil
	}
}

func mustRawProposalJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal(%T): %v", v, err)
	}
	return json.RawMessage(raw)
}

func sampleMandatePayload(cashFloorCents, materialityCents int64) HouseholdMandate {
	return HouseholdMandate{
		CashReserveFloor:    USDFromCents(cashFloorCents),
		CashReserveTarget:   USDFromCents(cashFloorCents + 1500000),
		MonthlyInvestTarget: USDFromCents(250000),
		AllocationTargets: []MandateAllocationTarget{
			{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
			{AssetClass: "intl_equity", TargetBps: 2000, BandBps: 300},
			{AssetClass: "bonds", TargetBps: 1000, BandBps: 200},
		},
		MaxSingleStockBps:           1000,
		MinUmbrellaCoverageRatioBps: 10000,
		TaxPriorityOrder:            []string{TaxPriority401kMatch, TaxPriorityHSA, TaxPriorityRothIRA, TaxPriorityTaxableBrokerage},
		AlertMaterialityUSD:         USDFromCents(materialityCents),
		FamilyPriorities:            []string{},
	}
}

func sampleUmbrellaPolicyPayload(id, entityID string, limitCents int64, docIDs ...string) InsurancePolicy {
	return InsurancePolicy{
		ID:                id,
		Kind:              InsurancePolicyUmbrella,
		Carrier:           "Pacific Mutual",
		PolicyNumber:      "UMB-99201",
		EmployerSponsored: false,
		InsuredEntityID:   entityID,
		OwnerEntityID:     entityID,
		CoverageAmount:    USDFromCents(limitCents),
		Deductible:        USDFromCents(0),
		AnnualPremium:     USDFromCents(48000),
		RenewalDate:       "2027-06-01",
		DocumentRefIDs:    docIDs,
	}
}

func sampleDocRefPayload(id string, linkedRefs ...AssetRef) DocumentRef {
	if linkedRefs == nil {
		linkedRefs = []AssetRef{}
	}
	return DocumentRef{
		ID:            id,
		Kind:          DocumentKindStatement,
		Title:         "Document " + id,
		URI:           "file:///vault/" + id + ".pdf",
		SHA256:        strings.Repeat("a", 64),
		EffectiveDate: "2026-06-01",
		VerifiedAt:    "2026-06-01T00:00:00Z",
		LinkedRefs:    linkedRefs,
	}
}

func countChangeProposalRows(t *testing.T, h *Household) (currentCount int, revisionCount int) {
	t.Helper()
	err := h.db.View(t.Context(), func(tx household.Reader) error {
		cur, err := storage.Scan(tx, changeProposalCollection)
		if err != nil {
			return err
		}
		revs, err := storage.Scan(tx, "changeproposalrev")
		if err != nil {
			return err
		}
		currentCount = len(cur)
		revisionCount = len(revs)
		return nil
	})
	if err != nil {
		t.Fatalf("countChangeProposalRows: %v", err)
	}
	return currentCount, revisionCount
}

func TestChangeProposalWorkedCaseF1AndAuditLogProvenance(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openChangeProposalTestHousehold(t, backend)

			// Seed Worked Case F-1 baseline: active entity "alex", active doc "doc-2026-review",
			// active mandate rev 1 ($25,000 floor, $500 materiality), plus a budget baseline
			// to confirm 0-cent replay delta on existing budget calculations.
			if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(1000000), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			budgetBefore, err := h.MonthlyBudget(ctx, "2026-06")
			if err != nil {
				t.Fatalf("MonthlyBudget(before): %v", err)
			}

			if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
				Payload:     HouseholdEntity{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity(alex): %v", err)
			}
			if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
				Payload:     sampleDocRefPayload("doc-2026-review"),
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveDocumentRef(doc-2026-review): %v", err)
			}
			if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
				Payload:     sampleMandatePayload(2500000, 50000),
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdMandate(rev1): %v", err)
			}

			stageReq := StageChangeProposalRequest{
				ID:                  "prop-2026-01",
				Title:               "2026 Annual Review Packet Updates",
				Summary:             "Raise reserve floor to $30,000, lower alert materiality to $400, and add $2M umbrella policy.",
				SourceDocumentRefID: "doc-2026-review",
				ProposedBy:          "ai-review-extractor",
				EffectiveAt:         "2026-06-15",
				Operations: []ChangeProposalOperation{
					{
						Op:               ChangeProposalOpSaveHouseholdMandate,
						TargetRef:        AuditLogTargetRef{Domain: "household-mandate", KeyParts: []string{HouseholdMandateDefaultID}},
						ExpectedRevision: RevisionFromInt64(1),
						Payload:          mustRawProposalJSON(t, sampleMandatePayload(3000000, 40000)),
					},
					{
						Op:        ChangeProposalOpSaveInsurancePolicy,
						TargetRef: AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{"umb-1"}},
						Payload:   mustRawProposalJSON(t, sampleUmbrellaPolicyPayload("umb-1", "alex", 200000000, "doc-2026-review")),
					},
				},
			}

			// Read-only inline draft preview before staging must leave zero proposal rows.
			draftPreview, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{Draft: &stageReq})
			if err != nil {
				t.Fatalf("PreviewChangeProposal(draft): %v", err)
			}
			if cur, revs := countChangeProposalRows(t, h); cur != 0 || revs != 0 {
				t.Fatalf("PreviewChangeProposal(draft) wrote rows: cur=%d revs=%d", cur, revs)
			}

			// Stage proposal.
			stageRes, err := h.StageChangeProposal(ctx, stageReq)
			if err != nil {
				t.Fatalf("StageChangeProposal: %v", err)
			}
			if err := stageRes.Validate(); err != nil {
				t.Fatalf("stageRes.Validate(): %v", err)
			}
			if stageRes.Proposal.Revision != RevisionFromInt64(1) || stageRes.Proposal.Payload.Status != ChangeProposalStatusPending {
				t.Fatalf("staged proposal = rev %q status %q, want rev 1 pending", stageRes.Proposal.Revision, stageRes.Proposal.Payload.Status)
			}
			if stageRes.Proposal.ProposalID != "" {
				t.Fatalf("staged proposal own envelope ProposalID = %q, want empty", stageRes.Proposal.ProposalID)
			}
			if !stageRes.DiffPreview.Valid || stageRes.DiffPreview.OperationCount != 2 || len(stageRes.DiffPreview.ValidationErrors) != 0 {
				t.Fatalf("unexpected diffPreview: %+v", stageRes.DiffPreview)
			}

			// Verify exact RFC 6901 fieldChanges for op 0 (mandate update) and op 1 (policy create).
			op0Diff := stageRes.DiffPreview.Operations[0]
			if op0Diff.Action != ChangeProposalActionUpdate || op0Diff.CurrentRevision != RevisionFromInt64(1) {
				t.Fatalf("op0Diff = %+v, want update from rev 1", op0Diff)
			}
			wantOp0Changes := map[string][2]string{
				"/alertMaterialityUsd/amount": {`"500.00"`, `"400.00"`},
				"/cashReserveFloor/amount":    {`"25000.00"`, `"30000.00"`},
				"/cashReserveTarget/amount":   {`"40000.00"`, `"45000.00"`},
			}
			if len(op0Diff.FieldChanges) != len(wantOp0Changes) {
				t.Fatalf("op0 FieldChanges len = %d (%+v), want %d", len(op0Diff.FieldChanges), op0Diff.FieldChanges, len(wantOp0Changes))
			}
			for _, fc := range op0Diff.FieldChanges {
				pair, ok := wantOp0Changes[fc.Pointer]
				if !ok || fc.Kind != ChangeProposalFieldReplace || string(fc.Before) != pair[0] || string(fc.After) != pair[1] {
					t.Fatalf("unexpected op0 fieldChange %+v", fc)
				}
			}

			op1Diff := stageRes.DiffPreview.Operations[1]
			if op1Diff.Action != ChangeProposalActionCreate || op1Diff.CurrentRevision != "" {
				t.Fatalf("op1Diff = %+v, want create with empty currentRevision", op1Diff)
			}
			foundCoverageAdd := false
			for _, fc := range op1Diff.FieldChanges {
				if fc.Kind != ChangeProposalFieldAdd {
					t.Fatalf("expected all op1 fieldChanges to be add, got %+v", fc)
				}
				if fc.Pointer == "/coverageAmount/amount" && string(fc.After) == `"2000000.00"` {
					foundCoverageAdd = true
				}
			}
			if !foundCoverageAdd {
				t.Fatalf("missing /coverageAmount/amount add diff in op1: %+v", op1Diff.FieldChanges)
			}

			// Persisted proposal preview must be byte-identical to both draft preview and stageRes.DiffPreview.
			persistedPreview, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{ProposalID: "prop-2026-01"})
			if err != nil {
				t.Fatalf("PreviewChangeProposal(proposalId): %v", err)
			}
			stagePreviewBytes := mustRawProposalJSON(t, stageRes.DiffPreview)
			draftPreviewBytes := mustRawProposalJSON(t, draftPreview)
			persistedPreviewBytes := mustRawProposalJSON(t, persistedPreview)
			if string(stagePreviewBytes) != string(draftPreviewBytes) || string(stagePreviewBytes) != string(persistedPreviewBytes) {
				t.Fatalf("diffPreview non-deterministic:\nstage=%s\ndraft=%s\npersisted=%s", stagePreviewBytes, draftPreviewBytes, persistedPreviewBytes)
			}

			// Canonical tables must still be completely untouched while proposal is pending.
			mandatePending, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{})
			if err != nil {
				t.Fatalf("GetHouseholdMandate(pending): %v", err)
			}
			if mandatePending.Revision != RevisionFromInt64(1) || mandatePending.Payload.CashReserveFloor != USDFromCents(2500000) {
				t.Fatalf("mandate mutated during stage: %+v", mandatePending)
			}
			if _, err := h.GetInsurancePolicy(ctx, "umb-1"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetInsurancePolicy(umb-1 while pending) err = %v, want ErrNotFound", err)
			}

			// Commit atomically.
			commitRes, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-2026-01",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"alex"},
			})
			if err != nil {
				t.Fatalf("CommitChangeProposal: %v", err)
			}
			if err := commitRes.Validate(); err != nil {
				t.Fatalf("commitRes.Validate(): %v", err)
			}
			if commitRes.Proposal.Revision != RevisionFromInt64(2) || commitRes.Proposal.Payload.Status != ChangeProposalStatusCommitted {
				t.Fatalf("committed proposal = rev %q status %q, want rev 2 committed", commitRes.Proposal.Revision, commitRes.Proposal.Payload.Status)
			}
			if commitRes.Proposal.ActorEntityID != "alex" || commitRes.Proposal.SourceDocID != "doc-2026-review" || commitRes.Proposal.ProposalID != "" {
				t.Fatalf("unexpected proposal envelope provenance: actor=%q doc=%q prop=%q", commitRes.Proposal.ActorEntityID, commitRes.Proposal.SourceDocID, commitRes.Proposal.ProposalID)
			}
			if len(commitRes.CommittedRevisions) != 2 ||
				commitRes.CommittedRevisions[0].Revision != RevisionFromInt64(2) ||
				commitRes.CommittedRevisions[1].Revision != RevisionFromInt64(1) {
				t.Fatalf("unexpected committedRevisions: %+v", commitRes.CommittedRevisions)
			}

			// Verify live canonical records and provenance stamps.
			mandateAfter, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{})
			if err != nil {
				t.Fatalf("GetHouseholdMandate(after): %v", err)
			}
			if mandateAfter.Revision != RevisionFromInt64(2) ||
				mandateAfter.Payload.CashReserveFloor != USDFromCents(3000000) ||
				mandateAfter.Payload.AlertMaterialityUSD != USDFromCents(40000) ||
				mandateAfter.ProposalID != "prop-2026-01" ||
				mandateAfter.SourceDocID != "doc-2026-review" ||
				mandateAfter.ActorEntityID != "alex" {
				t.Fatalf("unexpected mandateAfter: %+v", mandateAfter)
			}

			polAfter, err := h.GetInsurancePolicy(ctx, "umb-1")
			if err != nil {
				t.Fatalf("GetInsurancePolicy(after): %v", err)
			}
			if polAfter.Revision != RevisionFromInt64(1) ||
				polAfter.Payload.CoverageAmount != USDFromCents(200000000) ||
				polAfter.ProposalID != "prop-2026-01" ||
				polAfter.SourceDocID != "doc-2026-review" ||
				polAfter.ActorEntityID != "alex" {
				t.Fatalf("unexpected polAfter: %+v", polAfter)
			}

			// Verify AuditLog contains exactly 2 canonical revisions stamped with proposalId="prop-2026-01"
			// and mandate rev 1 remains immutable with empty proposalId.
			auditRes, err := h.AuditLog(ctx, AuditLogRequest{Limit: MaxAuditLogLimit})
			if err != nil {
				t.Fatalf("AuditLog: %v", err)
			}
			var proposalAudit []AuditLogEntry
			foundImmutableMandateRev1 := false
			for _, entry := range auditRes.Entries {
				if entry.TargetRef.Domain == "household-mandate" && entry.Revision == RevisionFromInt64(1) && entry.ProposalID == "" {
					foundImmutableMandateRev1 = true
				}
				if entry.ProposalID == "prop-2026-01" {
					proposalAudit = append(proposalAudit, entry)
				}
			}
			if !foundImmutableMandateRev1 {
				t.Fatalf("mandate rev 1 missing or mutated in audit-log: %+v", auditRes.Entries)
			}
			if len(proposalAudit) != 2 {
				t.Fatalf("audit-log entries with proposalId=prop-2026-01: got %d (%+v), want 2", len(proposalAudit), proposalAudit)
			}
			for _, entry := range proposalAudit {
				if entry.SourceDocID != "doc-2026-review" || entry.ActorEntityID != "alex" {
					t.Fatalf("audit-log provenance mismatch: %+v", entry)
				}
			}

			// Verify 0-cent delta on MonthlyBudget.
			budgetAfter, err := h.MonthlyBudget(ctx, "2026-06")
			if err != nil {
				t.Fatalf("MonthlyBudget(after): %v", err)
			}
			if !reflect.DeepEqual(budgetBefore, budgetAfter) {
				t.Fatalf("budget changed after proposal commit: before=%+v after=%+v", budgetBefore, budgetAfter)
			}

			// Verify storage integrity passes cleanly.
			verifyRes, err := h.Verify(ctx)
			if err != nil || !verifyRes.Valid {
				t.Fatalf("Verify() = (%+v, %v), want Valid", verifyRes, err)
			}

			// Re-committing or rejecting an already-committed proposal fails with ErrRevisionConflict.
			if _, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-2026-01",
				ExpectedRevision: RevisionFromInt64(2),
				ApprovedBy:       []string{"alex"},
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("re-commit err = %v, want ErrRevisionConflict", err)
			}
			if _, err := h.RejectChangeProposal(ctx, RejectChangeProposalRequest{
				ID:               "prop-2026-01",
				ExpectedRevision: RevisionFromInt64(2),
				RejectedBy:       "alex",
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("reject-after-commit err = %v, want ErrRevisionConflict", err)
			}

			// Previewing an already-committed proposal reports Valid==false with /status revision_conflict.
			postCommitPreview, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{ProposalID: "prop-2026-01"})
			if err != nil {
				t.Fatalf("PreviewChangeProposal(committed): %v", err)
			}
			if postCommitPreview.Valid || len(postCommitPreview.ValidationErrors) == 0 ||
				postCommitPreview.ValidationErrors[0].Pointer != "/status" ||
				postCommitPreview.ValidationErrors[0].Code != "revision_conflict" {
				t.Fatalf("unexpected postCommitPreview: %+v", postCommitPreview)
			}
		})
	}
}

func TestChangeProposalAll16OperationsCreateUpdateNoopArchive(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openChangeProposalTestHousehold(t, backend)

			// Batch 1: all 8 save-* ops (creating records across all 8 C1-C5 C0 domains + bootstrapping entity & source doc).
			entityAlex := HouseholdEntity{ID: "person-alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"}
			entityTrust := HouseholdEntity{ID: "trust-family", Kind: HouseholdEntityTrust, DisplayName: "Rivera Family Trust"}
			instWill := EstateInstrument{
				ID:          "will-alex",
				Kind:        EstateInstrumentWill,
				SubjectRefs: []AssetRef{"entity:person-alex"},
				Appointments: []EstateAppointment{
					{Role: EstateRoleExecutor, EntityRef: "entity:person-alex", Priority: 1},
				},
			}
			docDeed := sampleDocRefPayload("doc-trust-deed")
			advisorCPA := AdvisorContact{
				ID:         "adv-cpa",
				Role:       AdvisorRoleCPA,
				Name:       "Taylor Kim",
				Firm:       "Northstar Tax",
				LinkedRefs: []AssetRef{"doc:doc-trust-deed"},
			}
			otherArt := OtherAsset{
				ID:             "art-1",
				Kind:           OtherAssetCollectible,
				Name:           "Sculpture Collection",
				ValuationUSD:   usdPtr(4500000),
				ValuedAsOf:     "2026-06-01",
				DocumentRefIDs: []string{"doc-trust-deed"},
			}
			trustTitle := OwnershipTitle{Kind: OwnershipTitleTrust, HolderRefs: []AssetRef{"entity:trust-family"}}
			edgeArt := OwnershipEdge{
				AssetRef:       "other:art-1",
				CurrentTitling: trustTitle,
				TargetTitling:  trustTitle,
				FundingStatus:  OwnershipFundingFunded,
				Owners:         []OwnershipShare{{EntityRef: "entity:trust-family", Bps: 10000}},
			}
			policyUmb := sampleUmbrellaPolicyPayload("pol-umb-1", "person-alex", 200000000, "doc-trust-deed")
			mandate := sampleMandatePayload(2500000, 50000)

			createStage, err := h.StageChangeProposal(ctx, StageChangeProposalRequest{
				ID:                  "prop-all-create",
				Title:               "Create all 8 C1-C5 domains",
				SourceDocumentRefID: "doc-trust-deed",
				ProposedBy:          "intake-bot",
				EffectiveAt:         "2026-06-01",
				Operations: []ChangeProposalOperation{
					{Op: ChangeProposalOpSaveHouseholdEntity, TargetRef: AuditLogTargetRef{Domain: "household-entity", KeyParts: []string{"person-alex"}}, Payload: mustRawProposalJSON(t, entityAlex)},
					{Op: ChangeProposalOpSaveHouseholdEntity, TargetRef: AuditLogTargetRef{Domain: "household-entity", KeyParts: []string{"trust-family"}}, Payload: mustRawProposalJSON(t, entityTrust)},
					{Op: ChangeProposalOpSaveEstateInstrument, TargetRef: AuditLogTargetRef{Domain: "estate-instrument", KeyParts: []string{"will-alex"}}, Payload: mustRawProposalJSON(t, instWill)},
					{Op: ChangeProposalOpSaveDocumentRef, TargetRef: AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-trust-deed"}}, Payload: mustRawProposalJSON(t, docDeed)},
					{Op: ChangeProposalOpSaveAdvisorContact, TargetRef: AuditLogTargetRef{Domain: "advisor-contact", KeyParts: []string{"adv-cpa"}}, Payload: mustRawProposalJSON(t, advisorCPA)},
					{Op: ChangeProposalOpSaveOtherAsset, TargetRef: AuditLogTargetRef{Domain: "other-asset", KeyParts: []string{"art-1"}}, Payload: mustRawProposalJSON(t, otherArt)},
					{Op: ChangeProposalOpSaveOwnershipEdge, TargetRef: AuditLogTargetRef{Domain: "ownership-edge", KeyParts: []string{"other:art-1"}}, Payload: mustRawProposalJSON(t, edgeArt)},
					{Op: ChangeProposalOpSaveInsurancePolicy, TargetRef: AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{"pol-umb-1"}}, Payload: mustRawProposalJSON(t, policyUmb)},
					{Op: ChangeProposalOpSaveHouseholdMandate, TargetRef: AuditLogTargetRef{Domain: "household-mandate", KeyParts: []string{HouseholdMandateDefaultID}}, EffectiveAt: "2026-06-02", Payload: mustRawProposalJSON(t, mandate)},
				},
			})
			if err != nil {
				t.Fatalf("StageChangeProposal(create all 8): %v", err)
			}
			for i, d := range createStage.DiffPreview.Operations {
				if d.Action != ChangeProposalActionCreate {
					t.Fatalf("op %d action = %q, want create", i, d.Action)
				}
			}
			if createStage.DiffPreview.Operations[8].EffectiveAt != "2026-06-02" {
				t.Fatalf("op 8 effectiveAt = %q, want 2026-06-02 override", createStage.DiffPreview.Operations[8].EffectiveAt)
			}

			createCommit, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-all-create",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"person-alex"},
				ActorEntityID:    "advisor-override",
			})
			if err != nil {
				t.Fatalf("CommitChangeProposal(create all 8): %v", err)
			}
			if len(createCommit.CommittedRevisions) != 9 || createCommit.CommittedRevisions[8].EffectiveAt != "2026-06-02" {
				t.Fatalf("unexpected createCommit revisions: %+v", createCommit.CommittedRevisions)
			}
			// Verify explicit ActorEntityID override propagated to canonical records.
			gotMandate, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{})
			if err != nil || gotMandate.ActorEntityID != "advisor-override" || gotMandate.ProposalID != "prop-all-create" || gotMandate.SourceDocID != "doc-trust-deed" {
				t.Fatalf("unexpected mandate provenance: %+v err=%v", gotMandate, err)
			}

			// Batch 2: update + noop verification (identical mandate payload yields Action==noop).
			entityTrustUpdated := entityTrust
			entityTrustUpdated.DisplayName = "Rivera Revocable Family Trust"
			updateStage, err := h.StageChangeProposal(ctx, StageChangeProposalRequest{
				ID:          "prop-update-and-noop",
				Title:       "Update trust name and noop mandate",
				ProposedBy:  "intake-bot",
				EffectiveAt: "2026-06-10",
				Operations: []ChangeProposalOperation{
					{
						Op:               ChangeProposalOpSaveHouseholdEntity,
						TargetRef:        AuditLogTargetRef{Domain: "household-entity", KeyParts: []string{"trust-family"}},
						ExpectedRevision: RevisionFromInt64(1),
						Payload:          mustRawProposalJSON(t, entityTrustUpdated),
					},
					{
						Op:               ChangeProposalOpSaveHouseholdMandate,
						TargetRef:        AuditLogTargetRef{Domain: "household-mandate", KeyParts: []string{HouseholdMandateDefaultID}},
						ExpectedRevision: RevisionFromInt64(1),
						Payload:          mustRawProposalJSON(t, mandate),
					},
				},
			})
			if err != nil {
				t.Fatalf("StageChangeProposal(update+noop): %v", err)
			}
			if updateStage.DiffPreview.Operations[0].Action != ChangeProposalActionUpdate {
				t.Fatalf("op 0 action = %q, want update", updateStage.DiffPreview.Operations[0].Action)
			}
			if updateStage.DiffPreview.Operations[1].Action != ChangeProposalActionNoop || len(updateStage.DiffPreview.Operations[1].FieldChanges) != 0 {
				t.Fatalf("op 1 = %+v, want noop with 0 fieldChanges", updateStage.DiffPreview.Operations[1])
			}
			if _, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-update-and-noop",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"person-alex"},
			}); err != nil {
				t.Fatalf("CommitChangeProposal(update+noop): %v", err)
			}

			// Batch 3: all 8 archive-* ops across all 8 C1-C5 C0 domains.
			archiveStage, err := h.StageChangeProposal(ctx, StageChangeProposalRequest{
				ID:          "prop-all-archive",
				Title:       "Archive all 8 domains cleanly",
				ProposedBy:  "cleanup-bot",
				EffectiveAt: "2026-06-20",
				Operations: []ChangeProposalOperation{
					{Op: ChangeProposalOpArchiveHouseholdMandate, TargetRef: AuditLogTargetRef{Domain: "household-mandate", KeyParts: []string{HouseholdMandateDefaultID}}, ExpectedRevision: RevisionFromInt64(2)},
					{Op: ChangeProposalOpArchiveInsurancePolicy, TargetRef: AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{"pol-umb-1"}}, ExpectedRevision: RevisionFromInt64(1)},
					{Op: ChangeProposalOpArchiveOwnershipEdge, TargetRef: AuditLogTargetRef{Domain: "ownership-edge", KeyParts: []string{"other:art-1"}}, ExpectedRevision: RevisionFromInt64(1)},
					{Op: ChangeProposalOpArchiveOtherAsset, TargetRef: AuditLogTargetRef{Domain: "other-asset", KeyParts: []string{"art-1"}}, ExpectedRevision: RevisionFromInt64(1)},
					{Op: ChangeProposalOpArchiveAdvisorContact, TargetRef: AuditLogTargetRef{Domain: "advisor-contact", KeyParts: []string{"adv-cpa"}}, ExpectedRevision: RevisionFromInt64(1)},
					{Op: ChangeProposalOpArchiveDocumentRef, TargetRef: AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-trust-deed"}}, ExpectedRevision: RevisionFromInt64(1)},
					{Op: ChangeProposalOpArchiveEstateInstrument, TargetRef: AuditLogTargetRef{Domain: "estate-instrument", KeyParts: []string{"will-alex"}}, ExpectedRevision: RevisionFromInt64(1)},
					{Op: ChangeProposalOpArchiveHouseholdEntity, TargetRef: AuditLogTargetRef{Domain: "household-entity", KeyParts: []string{"trust-family"}}, ExpectedRevision: RevisionFromInt64(2)},
				},
			})
			if err != nil {
				t.Fatalf("StageChangeProposal(archive all 8): %v", err)
			}
			for i, d := range archiveStage.DiffPreview.Operations {
				if d.Action != ChangeProposalActionArchive || len(d.FieldChanges) == 0 {
					t.Fatalf("archive op %d = %+v, want action=archive with remove fieldChanges", i, d)
				}
				for _, fc := range d.FieldChanges {
					if fc.Kind != ChangeProposalFieldRemove {
						t.Fatalf("archive op %d expected remove fieldChange, got %+v", i, fc)
					}
				}
			}

			archiveCommit, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-all-archive",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"person-alex"},
			})
			if err != nil {
				t.Fatalf("CommitChangeProposal(archive all 8): %v", err)
			}
			for i, rev := range archiveCommit.CommittedRevisions {
				if rev.Status != EnvelopeStatusTombstoned {
					t.Fatalf("archive committed rev %d status = %q, want tombstoned", i, rev.Status)
				}
			}

			// Verify archived targets are gone from live reads.
			if _, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("archived mandate err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetInsurancePolicy(ctx, "pol-umb-1"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("archived policy err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetOwnershipEdge(ctx, "other:art-1"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("archived ownership-edge err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetOtherAsset(ctx, "art-1"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("archived other-asset err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetAdvisorContact(ctx, GetAdvisorContactRequest{ID: "adv-cpa"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("archived advisor err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetDocumentRef(ctx, GetDocumentRefRequest{ID: "doc-trust-deed"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("archived doc err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetEstateInstrument(ctx, "will-alex"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("archived instrument err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetHouseholdEntity(ctx, "trust-family"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("archived entity err = %v, want ErrNotFound", err)
			}

			if verifyRes, err := h.Verify(ctx); err != nil || !verifyRes.Valid {
				t.Fatalf("Verify() = (%+v, %v), want Valid", verifyRes, err)
			}
		})
	}
}

func TestChangeProposalAtomicityRollbackAndStageRefusal(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openChangeProposalTestHousehold(t, backend)

			if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
				Payload:     HouseholdEntity{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex"},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity: %v", err)
			}
			if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
				Payload:     sampleDocRefPayload("doc-valid"),
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveDocumentRef: %v", err)
			}
			if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
				Payload:     sampleMandatePayload(2500000, 50000),
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdMandate: %v", err)
			}
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload:     sampleUmbrellaPolicyPayload("umb-1", "alex", 100000000),
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy: %v", err)
			}

			// 1. Invalid draft (bad beneficiary bps sum 9999 on op 1 after valid op 0):
			//    Preview returns Valid=false with exact op 1 ValidationError; Stage refuses with zero DB writes.
			badLife := InsurancePolicy{
				ID:                "life-bad",
				Kind:              InsurancePolicyTermLife,
				Carrier:           "Acme Life",
				PolicyNumber:      "TERM-1",
				EmployerSponsored: false,
				InsuredEntityID:   "alex",
				OwnerEntityID:     "alex",
				CoverageAmount:    USDFromCents(100000000),
				Deductible:        USDFromCents(0),
				AnnualPremium:     USDFromCents(60000),
				RenewalDate:       "2027-06-01",
				TermEndDate:       "2046-06-01",
				Beneficiaries: &PolicyBeneficiaries{
					Primary: []PolicyBeneficiaryShare{
						{EntityID: "alex", Bps: 9999},
					},
				},
			}
			badBpsDraft := StageChangeProposalRequest{
				ID:          "prop-bad-bps",
				Title:       "Invalid beneficiary bps",
				ProposedBy:  "ai",
				EffectiveAt: "2026-06-15",
				Operations: []ChangeProposalOperation{
					{
						Op:               ChangeProposalOpSaveHouseholdMandate,
						TargetRef:        AuditLogTargetRef{Domain: "household-mandate", KeyParts: []string{HouseholdMandateDefaultID}},
						ExpectedRevision: RevisionFromInt64(1),
						Payload:          mustRawProposalJSON(t, sampleMandatePayload(3000000, 40000)),
					},
					{
						Op:        ChangeProposalOpSaveInsurancePolicy,
						TargetRef: AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{"life-bad"}},
						Payload:   mustRawProposalJSON(t, badLife),
					},
				},
			}
			badPreview, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{Draft: &badBpsDraft})
			if err != nil {
				t.Fatalf("PreviewChangeProposal(bad bps): %v", err)
			}
			if badPreview.Valid || len(badPreview.Operations) != 1 || len(badPreview.ValidationErrors) != 1 {
				t.Fatalf("unexpected badPreview: %+v", badPreview)
			}
			ve := badPreview.ValidationErrors[0]
			if ve.OperationIndex == nil || *ve.OperationIndex != 1 || ve.Code != "invalid_input" || !strings.HasPrefix(ve.Pointer, "/operations/1/payload/beneficiaries") {
				t.Fatalf("unexpected validation error: %+v", ve)
			}
			stageErr := func() error {
				_, err := h.StageChangeProposal(ctx, badBpsDraft)
				return err
			}()
			if !errors.Is(stageErr, ErrInvalidInput) {
				t.Fatalf("StageChangeProposal(bad bps) err = %v, want ErrInvalidInput", stageErr)
			}
			if ptr, _ := contractjson.Pointer(stageErr); !strings.HasPrefix(ptr, "/operations/1/payload/beneficiaries") {
				t.Fatalf("StageChangeProposal(bad bps) pointer = %q, want /operations/1/payload/beneficiaries...", ptr)
			}
			if cur, revs := countChangeProposalRows(t, h); cur != 0 || revs != 0 {
				t.Fatalf("invalid stage left proposal rows: cur=%d revs=%d", cur, revs)
			}

			// 2. Payload ID mismatch with targetRef.keyParts[0] rejected with zero DB writes.
			mismatchDraft := StageChangeProposalRequest{
				ID:          "prop-mismatch",
				Title:       "Target ref mismatch",
				ProposedBy:  "ai",
				EffectiveAt: "2026-06-15",
				Operations: []ChangeProposalOperation{
					{
						Op:        ChangeProposalOpSaveHouseholdEntity,
						TargetRef: AuditLogTargetRef{Domain: "household-entity", KeyParts: []string{"entity-a"}},
						Payload:   mustRawProposalJSON(t, HouseholdEntity{ID: "entity-b", Kind: HouseholdEntityPerson, DisplayName: "Bob"}),
					},
				},
			}
			if _, err := h.StageChangeProposal(ctx, mismatchDraft); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("StageChangeProposal(id mismatch) err = %v, want ErrInvalidInput", err)
			} else if ptr, _ := contractjson.Pointer(err); ptr != "/operations/0/payload/id" {
				t.Fatalf("StageChangeProposal(id mismatch) pointer = %q, want /operations/0/payload/id", ptr)
			}

			// 2b. OwnershipEdge assetRef mismatch with targetRef.keyParts[0] rejected with zero DB writes.
			edgeMismatchDraft := StageChangeProposalRequest{
				ID:          "prop-edge-mismatch",
				Title:       "Ownership edge assetRef mismatch",
				ProposedBy:  "ai",
				EffectiveAt: "2026-06-15",
				Operations: []ChangeProposalOperation{
					{
						Op:        ChangeProposalOpSaveOwnershipEdge,
						TargetRef: AuditLogTargetRef{Domain: "ownership-edge", KeyParts: []string{"other:item-a"}},
						Payload: mustRawProposalJSON(t, OwnershipEdge{
							AssetRef:       "other:item-b",
							CurrentTitling: OwnershipTitle{Kind: OwnershipTitleIndividual, HolderRefs: []AssetRef{"entity:alex"}},
							TargetTitling:  OwnershipTitle{Kind: OwnershipTitleIndividual, HolderRefs: []AssetRef{"entity:alex"}},
							FundingStatus:  OwnershipFundingFunded,
							Owners:         []OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
						}),
					},
				},
			}
			if _, err := h.StageChangeProposal(ctx, edgeMismatchDraft); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("StageChangeProposal(edge mismatch) err = %v, want ErrInvalidInput", err)
			} else if ptr, _ := contractjson.Pointer(err); ptr != "/operations/0/payload/assetRef" {
				t.Fatalf("StageChangeProposal(edge mismatch) pointer = %q, want /operations/0/payload/assetRef", ptr)
			}

			// 3. Missing sourceDocumentRefId rejected on Stage (zero DB writes) and flagged in Preview.
			missingDocDraft := StageChangeProposalRequest{
				ID:                  "prop-missing-doc",
				Title:               "Missing source doc",
				SourceDocumentRefID: "doc-does-not-exist",
				ProposedBy:          "ai",
				EffectiveAt:         "2026-06-15",
				Operations: []ChangeProposalOperation{
					{
						Op:               ChangeProposalOpSaveHouseholdMandate,
						TargetRef:        AuditLogTargetRef{Domain: "household-mandate", KeyParts: []string{HouseholdMandateDefaultID}},
						ExpectedRevision: RevisionFromInt64(1),
						Payload:          mustRawProposalJSON(t, sampleMandatePayload(3000000, 40000)),
					},
				},
			}
			missingDocPrev, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{Draft: &missingDocDraft})
			if err != nil {
				t.Fatalf("PreviewChangeProposal(missing doc): %v", err)
			}
			if missingDocPrev.Valid || len(missingDocPrev.ValidationErrors) != 1 || missingDocPrev.ValidationErrors[0].Pointer != "/sourceDocumentRefId" {
				t.Fatalf("unexpected missingDocPrev: %+v", missingDocPrev)
			}
			if _, err := h.StageChangeProposal(ctx, missingDocDraft); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("StageChangeProposal(missing doc) err = %v, want ErrInvalidInput", err)
			} else if ptr, _ := contractjson.Pointer(err); ptr != "/sourceDocumentRefId" {
				t.Fatalf("StageChangeProposal(missing doc) pointer = %q, want /sourceDocumentRefId", ptr)
			}

			// 4. Secret material inside operation payload rejected with zero DB writes,
			//    and PreviewChangeProposal reports Valid=false without leaking secret tokens.
			secretDraft := StageChangeProposalRequest{
				ID:          "prop-secret",
				Title:       "Secret payload check",
				ProposedBy:  "ai",
				EffectiveAt: "2026-06-15",
				Operations: []ChangeProposalOperation{
					{
						Op:        ChangeProposalOpSaveOtherAsset,
						TargetRef: AuditLogTargetRef{Domain: "other-asset", KeyParts: []string{"wallet-1"}},
						Payload: mustRawProposalJSON(t, OtherAsset{
							ID:          "wallet-1",
							Kind:        OtherAssetCryptoCustody,
							Name:        "Hardware Wallet",
							CustodyNote: "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about",
						}),
					},
				},
			}
			secretPrev, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{Draft: &secretDraft})
			if err != nil {
				t.Fatalf("PreviewChangeProposal(secret) err = %v, want nil", err)
			}
			if secretPrev.Valid || len(secretPrev.ValidationErrors) != 1 || secretPrev.ValidationErrors[0].Code != "invalid_input" {
				t.Fatalf("unexpected secretPrev: %+v", secretPrev)
			}
			if strings.Contains(secretPrev.ValidationErrors[0].Message, "abandon") {
				t.Fatalf("secret preview leaked mnemonic: %q", secretPrev.ValidationErrors[0].Message)
			}
			if _, err := h.StageChangeProposal(ctx, secretDraft); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("StageChangeProposal(secret) err = %v, want ErrInvalidInput", err)
			}

			// 4b. Unknown JSON key containing secret-like token in payload must still preview
			//     cleanly with a redacted message instead of failing preview canonicalization.
			secretKey := "xprv9s21ZrQH143K3QTDL4LXw2F7HEK3wJUD2nW2nRk4stbPy6cq3jPPqjiChkVvvNKmPGJxWUtg6LnF5kejMRNNU3TGtRBeJgk33yuGBxrMPHi"
			secretUnknownFieldDraft := StageChangeProposalRequest{
				ID:          "prop-secret-key",
				Title:       "Secret unknown field check",
				ProposedBy:  "ai",
				EffectiveAt: "2026-06-15",
				Operations: []ChangeProposalOperation{
					{
						Op:        ChangeProposalOpSaveOtherAsset,
						TargetRef: AuditLogTargetRef{Domain: "other-asset", KeyParts: []string{"wallet-2"}},
						Payload:   json.RawMessage(`{"id":"wallet-2","kind":"crypto_custody","name":"Wallet","` + secretKey + `":"oops"}`),
					},
				},
			}
			secretKeyPrev, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{Draft: &secretUnknownFieldDraft})
			if err != nil {
				t.Fatalf("PreviewChangeProposal(secret unknown key) err = %v, want nil", err)
			}
			if secretKeyPrev.Valid || len(secretKeyPrev.ValidationErrors) != 1 || strings.Contains(secretKeyPrev.ValidationErrors[0].Message, "xprv") {
				t.Fatalf("unexpected secretKeyPrev: %+v", secretKeyPrev)
			}
			if cur, revs := countChangeProposalRows(t, h); cur != 0 || revs != 0 {
				t.Fatalf("failed stages wrote proposal rows: cur=%d revs=%d", cur, revs)
			}

			// 5. Mid-batch commit atomicity & 100% rollback on stale op 1 revision!
			validTwoOp := StageChangeProposalRequest{
				ID:                  "prop-rollback-rev",
				Title:               "Update mandate + policy atomically",
				SourceDocumentRefID: "doc-valid",
				ProposedBy:          "ai",
				EffectiveAt:         "2026-06-15",
				Operations: []ChangeProposalOperation{
					{
						Op:               ChangeProposalOpSaveHouseholdMandate,
						TargetRef:        AuditLogTargetRef{Domain: "household-mandate", KeyParts: []string{HouseholdMandateDefaultID}},
						ExpectedRevision: RevisionFromInt64(1),
						Payload:          mustRawProposalJSON(t, sampleMandatePayload(3200000, 40000)),
					},
					{
						Op:               ChangeProposalOpSaveInsurancePolicy,
						TargetRef:        AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{"umb-1"}},
						ExpectedRevision: RevisionFromInt64(1),
						Payload:          mustRawProposalJSON(t, sampleUmbrellaPolicyPayload("umb-1", "alex", 300000000)),
					},
				},
			}
			if _, err := h.StageChangeProposal(ctx, validTwoOp); err != nil {
				t.Fatalf("StageChangeProposal(prop-rollback-rev): %v", err)
			}
			// Duplicate stage with same ID fails with ErrAlreadyExists.
			if _, err := h.StageChangeProposal(ctx, validTwoOp); !errors.Is(err, ErrAlreadyExists) {
				t.Fatalf("duplicate StageChangeProposal err = %v, want ErrAlreadyExists", err)
			}

			// Advance umb-1 out of band to revision 2 so op 1 becomes stale at commit time.
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload:          sampleUmbrellaPolicyPayload("umb-1", "alex", 150000000),
				EffectiveAt:      "2026-06-14",
				ExpectedRevision: RevisionFromInt64(1),
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(out-of-band rev 2): %v", err)
			}

			// Preview must detect op 1 revision_conflict while showing op 0 diff.
			stalePreview, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{ProposalID: "prop-rollback-rev"})
			if err != nil {
				t.Fatalf("PreviewChangeProposal(stale): %v", err)
			}
			if stalePreview.Valid || len(stalePreview.Operations) != 1 || len(stalePreview.ValidationErrors) != 1 ||
				stalePreview.ValidationErrors[0].Code != "revision_conflict" ||
				stalePreview.ValidationErrors[0].Pointer != "/operations/1/expectedRevision" {
				t.Fatalf("unexpected stalePreview: %+v", stalePreview)
			}

			// Commit must fail with ErrRevisionConflict and roll back op 0 completely!
			if _, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-rollback-rev",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"alex"},
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("CommitChangeProposal(stale op 1) err = %v, want ErrRevisionConflict", err)
			}

			// Verify 100% rollback: mandate still rev 1 ($25,000), umb-1 still rev 2 ($1.5M), proposal still pending rev 1.
			mandateCheck, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{})
			if err != nil || mandateCheck.Revision != RevisionFromInt64(1) || mandateCheck.Payload.CashReserveFloor != USDFromCents(2500000) {
				t.Fatalf("op 0 was NOT rolled back on op 1 failure: %+v err=%v", mandateCheck, err)
			}
			polCheck, err := h.GetInsurancePolicy(ctx, "umb-1")
			if err != nil || polCheck.Revision != RevisionFromInt64(2) || polCheck.Payload.CoverageAmount != USDFromCents(150000000) {
				t.Fatalf("umb-1 unexpected state after rollback: %+v err=%v", polCheck, err)
			}
			propCheck, err := h.GetChangeProposal(ctx, GetChangeProposalRequest{ID: "prop-rollback-rev"})
			if err != nil || propCheck.Revision != RevisionFromInt64(1) || propCheck.Payload.Status != ChangeProposalStatusPending {
				t.Fatalf("proposal mutated after rollback: %+v err=%v", propCheck, err)
			}

			// 6. Mid-batch commit rollback when approvedBy references nonexistent entity!
			validSingleOp := StageChangeProposalRequest{
				ID:                  "prop-rollback-approver",
				Title:               "Update mandate only",
				SourceDocumentRefID: "doc-valid",
				ProposedBy:          "ai",
				EffectiveAt:         "2026-06-15",
				Operations: []ChangeProposalOperation{
					{
						Op:               ChangeProposalOpSaveHouseholdMandate,
						TargetRef:        AuditLogTargetRef{Domain: "household-mandate", KeyParts: []string{HouseholdMandateDefaultID}},
						ExpectedRevision: RevisionFromInt64(1),
						Payload:          mustRawProposalJSON(t, sampleMandatePayload(3300000, 40000)),
					},
				},
			}
			if _, err := h.StageChangeProposal(ctx, validSingleOp); err != nil {
				t.Fatalf("StageChangeProposal(prop-rollback-approver): %v", err)
			}
			if _, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-rollback-approver",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"ghost-entity"},
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("CommitChangeProposal(ghost approver) err = %v, want ErrInvalidInput", err)
			} else if ptr, _ := contractjson.Pointer(err); ptr != "/approvedBy/0" {
				t.Fatalf("CommitChangeProposal(ghost approver) pointer = %q, want /approvedBy/0", ptr)
			}
			mandateCheck2, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{})
			if err != nil || mandateCheck2.Revision != RevisionFromInt64(1) || mandateCheck2.Payload.CashReserveFloor != USDFromCents(2500000) {
				t.Fatalf("op 0 was NOT rolled back on approvedBy failure: %+v err=%v", mandateCheck2, err)
			}

			// 7. Mid-batch commit rollback when sourceDocumentRefId was archived between stage and commit!
			if _, err := h.ArchiveDocumentRef(ctx, ArchiveDocumentRefRequest{
				ID:               "doc-valid",
				EffectiveAt:      "2026-06-16",
				ExpectedRevision: RevisionFromInt64(1),
			}); err != nil {
				t.Fatalf("ArchiveDocumentRef(doc-valid): %v", err)
			}
			if _, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-rollback-approver",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"alex"},
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("CommitChangeProposal(archived sourceDoc) err = %v, want ErrInvalidInput", err)
			} else if ptr, _ := contractjson.Pointer(err); ptr != "/sourceDocumentRefId" {
				t.Fatalf("CommitChangeProposal(archived sourceDoc) pointer = %q, want /sourceDocumentRefId", ptr)
			}
			mandateCheck3, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{})
			if err != nil || mandateCheck3.Revision != RevisionFromInt64(1) {
				t.Fatalf("op 0 was NOT rolled back on archived sourceDoc failure: %+v err=%v", mandateCheck3, err)
			}

			if verifyRes, err := h.Verify(ctx); err != nil || !verifyRes.Valid {
				t.Fatalf("Verify() = (%+v, %v), want Valid", verifyRes, err)
			}
		})
	}
}

func TestChangeProposalIntraBatchBootstrapping(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openChangeProposalTestHousehold(t, backend)

			// Completely empty household: op 0 creates entity "person-alex",
			// op 1 creates sourceDocumentRefId "doc-boot", op 2 creates insurance policy
			// referencing both, and CommitChangeProposal approves with "person-alex"!
			stageRes, err := h.StageChangeProposal(ctx, StageChangeProposalRequest{
				ID:                  "prop-bootstrap",
				Title:               "Bootstrap household from intake packet",
				SourceDocumentRefID: "doc-boot",
				ProposedBy:          "onboarding-agent",
				EffectiveAt:         "2026-06-01",
				Operations: []ChangeProposalOperation{
					{
						Op:        ChangeProposalOpSaveHouseholdEntity,
						TargetRef: AuditLogTargetRef{Domain: "household-entity", KeyParts: []string{"person-alex"}},
						Payload:   mustRawProposalJSON(t, HouseholdEntity{ID: "person-alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"}),
					},
					{
						Op:        ChangeProposalOpSaveDocumentRef,
						TargetRef: AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-boot"}},
						Payload:   mustRawProposalJSON(t, sampleDocRefPayload("doc-boot")),
					},
					{
						Op:        ChangeProposalOpSaveInsurancePolicy,
						TargetRef: AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{"umb-boot"}},
						Payload:   mustRawProposalJSON(t, sampleUmbrellaPolicyPayload("umb-boot", "person-alex", 200000000, "doc-boot")),
					},
				},
			})
			if err != nil {
				t.Fatalf("StageChangeProposal(bootstrap): %v", err)
			}
			if !stageRes.DiffPreview.Valid || len(stageRes.DiffPreview.Operations) != 3 {
				t.Fatalf("unexpected bootstrap diffPreview: %+v", stageRes.DiffPreview)
			}

			commitRes, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-bootstrap",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"person-alex"},
			})
			if err != nil {
				t.Fatalf("CommitChangeProposal(bootstrap): %v", err)
			}
			if len(commitRes.CommittedRevisions) != 3 {
				t.Fatalf("expected 3 committed revisions, got %d", len(commitRes.CommittedRevisions))
			}

			pol, err := h.GetInsurancePolicy(ctx, "umb-boot")
			if err != nil || pol.ProposalID != "prop-bootstrap" || pol.SourceDocID != "doc-boot" || pol.ActorEntityID != "person-alex" {
				t.Fatalf("unexpected bootstrapped policy: %+v err=%v", pol, err)
			}
			if verifyRes, err := h.Verify(ctx); err != nil || !verifyRes.Valid {
				t.Fatalf("Verify() = (%+v, %v), want Valid", verifyRes, err)
			}
		})
	}
}

func TestChangeProposalRejectBiTemporalAsOfFiltersAndSchemaVersionFailClosed(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openChangeProposalTestHousehold(t, backend)

			// Empty store reads.
			if _, err := h.GetChangeProposal(ctx, GetChangeProposalRequest{ID: "prop-missing"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetChangeProposal(empty) err = %v, want ErrNotFound", err)
			}
			if _, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{ProposalID: "prop-missing"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("PreviewChangeProposal(missing) err = %v, want ErrNotFound", err)
			}
			emptyList, err := h.ListChangeProposals(ctx, ListChangeProposalsRequest{})
			if err != nil || emptyList == nil || len(emptyList) != 0 {
				t.Fatalf("ListChangeProposals(empty) = (%#v, %v), want non-nil empty slice", emptyList, err)
			}

			// Seed entities and docs.
			if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
				Payload:     HouseholdEntity{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex"},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity: %v", err)
			}
			for _, docID := range []string{"doc-1", "doc-2"} {
				if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
					Payload:     sampleDocRefPayload(docID),
					EffectiveAt: "2026-01-01",
				}); err != nil {
					t.Fatalf("SaveDocumentRef(%s): %v", docID, err)
				}
			}

			// Stage 3 proposals (staged out of alphabetical order to verify ascending sort).
			stageHelper := func(id, effectiveAt, docID, entityID string) {
				t.Helper()
				if _, err := h.StageChangeProposal(ctx, StageChangeProposalRequest{
					ID:                  id,
					Title:               "Proposal " + id,
					SourceDocumentRefID: docID,
					ProposedBy:          "planner",
					EffectiveAt:         effectiveAt,
					Operations: []ChangeProposalOperation{
						{
							Op:        ChangeProposalOpSaveHouseholdEntity,
							TargetRef: AuditLogTargetRef{Domain: "household-entity", KeyParts: []string{entityID}},
							Payload:   mustRawProposalJSON(t, HouseholdEntity{ID: entityID, Kind: HouseholdEntityTrust, DisplayName: "Trust " + entityID}),
						},
					},
				}); err != nil {
					t.Fatalf("StageChangeProposal(%s): %v", id, err)
				}
			}
			stageHelper("prop-c", "2026-06-05", "doc-2", "trust-c")
			stageHelper("prop-a", "2026-06-01", "doc-1", "trust-a")
			stageHelper("prop-b", "2026-06-01", "doc-1", "trust-b")

			// Reject prop-b on 2026-06-10 (touching zero canonical tables).
			// Stale expectedRevision rejected first.
			if _, err := h.RejectChangeProposal(ctx, RejectChangeProposalRequest{
				ID:               "prop-b",
				ExpectedRevision: RevisionFromInt64(99),
				RejectedBy:       "alex",
				EffectiveAt:      "2026-06-10",
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("RejectChangeProposal(stale rev) err = %v, want ErrRevisionConflict", err)
			}
			rejEnv, err := h.RejectChangeProposal(ctx, RejectChangeProposalRequest{
				ID:               "prop-b",
				ExpectedRevision: RevisionFromInt64(1),
				RejectedBy:       "alex",
				RejectionReason:  "Waiting for Q3 statement",
				EffectiveAt:      "2026-06-10",
				ActorEntityID:    "alex",
			})
			if err != nil {
				t.Fatalf("RejectChangeProposal(prop-b): %v", err)
			}
			if rejEnv.Revision != RevisionFromInt64(2) ||
				rejEnv.Payload.Status != ChangeProposalStatusRejected ||
				rejEnv.Payload.RejectionReason != "Waiting for Q3 statement" ||
				rejEnv.EffectiveAt != "2026-06-10" {
				t.Fatalf("unexpected rejected envelope: %+v", rejEnv)
			}
			// Canonical table untouched: trust-b must not exist.
			if _, err := h.GetHouseholdEntity(ctx, "trust-b"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("rejected proposal mutated canonical entity trust-b: err=%v", err)
			}
			// Double reject or commit-after-reject fails with ErrRevisionConflict.
			if _, err := h.RejectChangeProposal(ctx, RejectChangeProposalRequest{
				ID:               "prop-b",
				ExpectedRevision: RevisionFromInt64(2),
				RejectedBy:       "alex",
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("double reject err = %v, want ErrRevisionConflict", err)
			}
			if _, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-b",
				ExpectedRevision: RevisionFromInt64(2),
				ApprovedBy:       []string{"alex"},
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("commit-after-reject err = %v, want ErrRevisionConflict", err)
			}

			// Commit prop-a on 2026-06-15.
			if _, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-a",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"alex"},
				EffectiveAt:      "2026-06-15",
			}); err != nil {
				t.Fatalf("CommitChangeProposal(prop-a): %v", err)
			}

			// Bi-temporal GetChangeProposal AsOf checks.
			if _, err := h.GetChangeProposal(ctx, GetChangeProposalRequest{ID: "prop-a", AsOf: "2026-05-31"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetChangeProposal(prop-a before creation) err = %v, want ErrNotFound", err)
			}
			propAJune5, err := h.GetChangeProposal(ctx, GetChangeProposalRequest{ID: "prop-a", AsOf: "2026-06-05"})
			if err != nil || propAJune5.Revision != RevisionFromInt64(1) || propAJune5.Payload.Status != ChangeProposalStatusPending {
				t.Fatalf("GetChangeProposal(prop-a 2026-06-05) = (%+v, %v), want rev 1 pending", propAJune5, err)
			}
			propAJune15, err := h.GetChangeProposal(ctx, GetChangeProposalRequest{ID: "prop-a", AsOf: "2026-06-15"})
			if err != nil || propAJune15.Revision != RevisionFromInt64(2) || propAJune15.Payload.Status != ChangeProposalStatusCommitted {
				t.Fatalf("GetChangeProposal(prop-a 2026-06-15) = (%+v, %v), want rev 2 committed", propAJune15, err)
			}
			propBJune5, err := h.GetChangeProposal(ctx, GetChangeProposalRequest{ID: "prop-b", AsOf: "2026-06-05"})
			if err != nil || propBJune5.Payload.Status != ChangeProposalStatusPending {
				t.Fatalf("GetChangeProposal(prop-b 2026-06-05) = (%+v, %v), want pending", propBJune5, err)
			}
			propBJune10, err := h.GetChangeProposal(ctx, GetChangeProposalRequest{ID: "prop-b", AsOf: "2026-06-10"})
			if err != nil || propBJune10.Payload.Status != ChangeProposalStatusRejected {
				t.Fatalf("GetChangeProposal(prop-b 2026-06-10) = (%+v, %v), want rejected", propBJune10, err)
			}

			// ListChangeProposals live sorting & filters.
			idsOf := func(envs []VersionedEnvelope[ChangeProposal]) []string {
				out := make([]string, len(envs))
				for i, e := range envs {
					out[i] = e.Payload.ID
				}
				return out
			}
			allLive, err := h.ListChangeProposals(ctx, ListChangeProposalsRequest{})
			if err != nil || !reflect.DeepEqual(idsOf(allLive), []string{"prop-a", "prop-b", "prop-c"}) {
				t.Fatalf("ListChangeProposals(all) = (%v, %v)", idsOf(allLive), err)
			}
			onlyPending, err := h.ListChangeProposals(ctx, ListChangeProposalsRequest{Status: ChangeProposalStatusPending})
			if err != nil || !reflect.DeepEqual(idsOf(onlyPending), []string{"prop-c"}) {
				t.Fatalf("ListChangeProposals(pending) = (%v, %v)", idsOf(onlyPending), err)
			}
			onlyDoc1, err := h.ListChangeProposals(ctx, ListChangeProposalsRequest{SourceDocumentRefID: "doc-1"})
			if err != nil || !reflect.DeepEqual(idsOf(onlyDoc1), []string{"prop-a", "prop-b"}) {
				t.Fatalf("ListChangeProposals(doc-1) = (%v, %v)", idsOf(onlyDoc1), err)
			}
			doc1Rejected, err := h.ListChangeProposals(ctx, ListChangeProposalsRequest{
				Status:              ChangeProposalStatusRejected,
				SourceDocumentRefID: "doc-1",
			})
			if err != nil || !reflect.DeepEqual(idsOf(doc1Rejected), []string{"prop-b"}) {
				t.Fatalf("ListChangeProposals(doc-1+rejected) = (%v, %v)", idsOf(doc1Rejected), err)
			}

			// Bi-temporal ListChangeProposals AsOf + filter checks.
			asOfJune4, err := h.ListChangeProposals(ctx, ListChangeProposalsRequest{AsOf: "2026-06-04"})
			if err != nil || !reflect.DeepEqual(idsOf(asOfJune4), []string{"prop-a", "prop-b"}) {
				t.Fatalf("ListChangeProposals(asOf 2026-06-04) = (%v, %v)", idsOf(asOfJune4), err)
			}
			asOfJune12Pending, err := h.ListChangeProposals(ctx, ListChangeProposalsRequest{
				AsOf:   "2026-06-12",
				Status: ChangeProposalStatusPending,
			})
			if err != nil || !reflect.DeepEqual(idsOf(asOfJune12Pending), []string{"prop-a", "prop-c"}) {
				t.Fatalf("ListChangeProposals(asOf 2026-06-12 pending) = (%v, %v)", idsOf(asOfJune12Pending), err)
			}

			// Fail-closed schemaVersion > 1 check.
			futureNow := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
			if err := h.db.Update(ctx, func(tx household.Writer) error {
				rawPayload := mustRawProposalJSON(t, ChangeProposal{
					ID:          "prop-future",
					Status:      ChangeProposalStatusPending,
					Title:       "Future schema",
					ProposedBy:  "future",
					ProposedAt:  futureNow.Format(time.RFC3339Nano),
					EffectiveAt: "2026-06-20",
					Operations: []ChangeProposalOperation{
						{
							Op:        ChangeProposalOpSaveHouseholdEntity,
							TargetRef: AuditLogTargetRef{Domain: "household-entity", KeyParts: []string{"future-e"}},
							Payload:   mustRawProposalJSON(t, HouseholdEntity{ID: "future-e", Kind: HouseholdEntityPerson, DisplayName: "Future"}),
						},
					},
				})
				envJSON, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
					SchemaVersion: ChangeProposalSchemaVersion + 1,
					Revision:      "1",
					Status:        storage.EnvelopeStatusActive,
					EffectiveAt:   "2026-06-20",
					RecordedAt:    futureNow.Format(time.RFC3339Nano),
					Payload:       rawPayload,
				})
				if err != nil {
					return err
				}
				curBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: string(envJSON)})
				if err != nil {
					return err
				}
				return storage.WriteDual(tx, storage.DualWriteRequest{
					CurrentCollection:  changeProposalCurrentCollection,
					RevisionCollection: changeProposalRevisionCollection,
					EntityParts:        []string{"prop-future"},
					CurrentValue:       curBytes,
					SchemaVersion:      ChangeProposalSchemaVersion + 1,
					Revision:           1,
					EffectiveAt:        "2026-06-20",
					RecordedAt:         futureNow,
					Payload:            rawPayload,
				})
			}); err != nil {
				t.Fatalf("seed future schemaVersion proposal: %v", err)
			}
			if _, err := h.GetChangeProposal(ctx, GetChangeProposalRequest{ID: "prop-future"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("GetChangeProposal(future schema) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.GetChangeProposal(ctx, GetChangeProposalRequest{ID: "prop-future", AsOf: "2026-06-20"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("GetChangeProposal(future schema asOf) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.ListChangeProposals(ctx, ListChangeProposalsRequest{}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("ListChangeProposals(future schema) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{ProposalID: "prop-future"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("PreviewChangeProposal(future schema) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-future",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"alex"},
			}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("CommitChangeProposal(future schema) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.RejectChangeProposal(ctx, RejectChangeProposalRequest{
				ID:               "prop-future",
				ExpectedRevision: RevisionFromInt64(1),
				RejectedBy:       "alex",
			}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("RejectChangeProposal(future schema) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
		})
	}
}

func TestChangeProposalC10OperationsLifecycleRollbackAndCycleRejection(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openChangeProposalTestHousehold(t, backend)

			// Seed prerequisite entity and source document for provenance & commit approval.
			if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
				Payload:     HouseholdEntity{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity(alex): %v", err)
			}
			if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
				Payload:     sampleDocRefPayload("doc-c10-plan"),
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveDocumentRef(doc-c10-plan): %v", err)
			}

			goalRetire := sampleCRUDHouseholdGoal("goal-retire")
			goalEdu := sampleCRUDHouseholdGoal("goal-edu")
			goalEdu.Name = "College 529 Fund"
			goalEdu.Category = GoalCategoryEducation
			goalEdu.PriorityRank = 2
			goalEdu.TargetAmount = KnownBalance(USDFromCents(200000_00))
			goalEdu.TargetDate = "2034-08-15"
			goalEdu.DependsOnGoalIDs = []string{"goal-retire"}
			goalEdu.Flexibility.MinAcceptableAmount = nil

			lifeEvent := sampleWorkedCase2ParentalLeave()
			baselinePlan := sampleBaselinePlanPayload(BaselinePlanDefaultID)

			// 1. Stage + inline/persisted preview for all 3 C10 save-* verbs (4 operations).
			createReq := StageChangeProposalRequest{
				ID:                  "prop-c10-create",
				Title:               "Stage C10 goals, life event, and baseline plan",
				Summary:             "Create retirement and education goals, parental leave event, and baseline financial plan.",
				SourceDocumentRefID: "doc-c10-plan",
				ProposedBy:          "cfo-agent",
				EffectiveAt:         "2026-06-15",
				Operations: []ChangeProposalOperation{
					{
						Op:        ChangeProposalOpSaveHouseholdGoal,
						TargetRef: AuditLogTargetRef{Domain: "household-goal", KeyParts: []string{"goal-retire"}},
						Payload:   mustRawProposalJSON(t, goalRetire),
					},
					{
						Op:        ChangeProposalOpSaveHouseholdGoal,
						TargetRef: AuditLogTargetRef{Domain: "household-goal", KeyParts: []string{"goal-edu"}},
						Payload:   mustRawProposalJSON(t, goalEdu),
					},
					{
						Op:        ChangeProposalOpSaveLifeEvent,
						TargetRef: AuditLogTargetRef{Domain: "household-life-event", KeyParts: []string{"ev-parental-leave"}},
						Payload:   mustRawProposalJSON(t, lifeEvent),
					},
					{
						Op:          ChangeProposalOpSaveBaselinePlan,
						TargetRef:   AuditLogTargetRef{Domain: "baseline-plan", KeyParts: []string{BaselinePlanDefaultID}},
						EffectiveAt: "2026-06-16",
						Payload:     mustRawProposalJSON(t, baselinePlan),
					},
				},
			}

			draftPreview, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{Draft: &createReq})
			if err != nil {
				t.Fatalf("PreviewChangeProposal(c10 draft): %v", err)
			}
			if !draftPreview.Valid || draftPreview.OperationCount != 4 || len(draftPreview.Operations) != 4 {
				t.Fatalf("unexpected draftPreview: %+v", draftPreview)
			}
			if cur, revs := countChangeProposalRows(t, h); cur != 0 || revs != 0 {
				t.Fatalf("PreviewChangeProposal(c10 draft) wrote rows: cur=%d revs=%d", cur, revs)
			}

			stageRes, err := h.StageChangeProposal(ctx, createReq)
			if err != nil {
				t.Fatalf("StageChangeProposal(c10 create): %v", err)
			}
			for i, opDiff := range stageRes.DiffPreview.Operations {
				if opDiff.Action != ChangeProposalActionCreate || len(opDiff.FieldChanges) == 0 {
					t.Fatalf("c10 create op %d diff = %+v, want create with non-empty fieldChanges", i, opDiff)
				}
			}
			if stageRes.DiffPreview.Operations[3].EffectiveAt != "2026-06-16" {
				t.Fatalf("baseline plan op effectiveAt = %q, want 2026-06-16", stageRes.DiffPreview.Operations[3].EffectiveAt)
			}

			persistedPreview, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{ProposalID: "prop-c10-create"})
			if err != nil {
				t.Fatalf("PreviewChangeProposal(prop-c10-create): %v", err)
			}
			if string(mustRawProposalJSON(t, draftPreview)) != string(mustRawProposalJSON(t, persistedPreview)) ||
				string(mustRawProposalJSON(t, stageRes.DiffPreview)) != string(mustRawProposalJSON(t, persistedPreview)) {
				t.Fatalf("C10 diffPreview non-deterministic across draft/stage/persisted")
			}

			// Canonical C10 tables must remain untouched while proposal is pending.
			if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-retire"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("pending proposal leaked goal-retire: err=%v", err)
			}
			if _, err := h.GetLifeEvent(ctx, GetLifeEventRequest{ID: "ev-parental-leave"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("pending proposal leaked ev-parental-leave: err=%v", err)
			}
			if _, err := h.GetBaselinePlan(ctx, GetBaselinePlanRequest{PlanID: BaselinePlanDefaultID}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("pending proposal leaked default baseline plan: err=%v", err)
			}

			// 2. Atomic Commit + DecisionRecord provenance + AuditLog + Verify.
			commitRes, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-c10-create",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"alex"},
				ActorEntityID:    "alex",
			})
			if err != nil {
				t.Fatalf("CommitChangeProposal(prop-c10-create): %v", err)
			}
			if len(commitRes.CommittedRevisions) != 4 || commitRes.Proposal.Payload.Status != ChangeProposalStatusCommitted {
				t.Fatalf("unexpected c10 commitRes: %+v", commitRes)
			}

			// Record a linked DecisionRecord referencing the committed proposalId.
			if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				EffectiveAt:   "2026-06-15",
				ActorEntityID: "alex",
				SourceDocID:   "doc-c10-plan",
				ProposalID:    "prop-c10-create",
				Payload: DecisionRecord{
					ID:             "dec-c10-baseline-approve",
					Title:          "Approve 2026 goals, parental leave shock, and baseline plan",
					Status:         DecisionStatusApproved,
					Category:       DecisionCategoryRetirement,
					SnapshotDigest: strings.Repeat("c", 64),
					Summary:        "Adopt canonical retirement/education goals and baseline plan via ChangeProposal.",
					Rationale:      "Maintains exact-cent tracking across goals and forward assumptions.",
					Alternatives:   []DecisionAlternative{},
					ApprovedBy:     []string{"alex"},
					DecidedAt:      "2026-06-15",
				},
			}); err != nil {
				t.Fatalf("SaveDecisionRecord(linked to prop-c10-create): %v", err)
			}

			// Verify canonical C10 records and stamped provenance.
			gotGoal, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-retire"})
			if err != nil || gotGoal.Revision != RevisionFromInt64(1) || gotGoal.ProposalID != "prop-c10-create" || gotGoal.SourceDocID != "doc-c10-plan" || gotGoal.ActorEntityID != "alex" {
				t.Fatalf("unexpected committed goal-retire: %+v err=%v", gotGoal, err)
			}
			gotEvent, err := h.GetLifeEvent(ctx, GetLifeEventRequest{ID: "ev-parental-leave"})
			if err != nil || gotEvent.Revision != RevisionFromInt64(1) || gotEvent.ProposalID != "prop-c10-create" || gotEvent.SourceDocID != "doc-c10-plan" || gotEvent.ActorEntityID != "alex" {
				t.Fatalf("unexpected committed ev-parental-leave: %+v err=%v", gotEvent, err)
			}
			gotPlan, err := h.GetBaselinePlan(ctx, GetBaselinePlanRequest{PlanID: BaselinePlanDefaultID})
			if err != nil || gotPlan.Revision != RevisionFromInt64(1) || gotPlan.EffectiveAt != "2026-06-16" || gotPlan.ProposalID != "prop-c10-create" || gotPlan.SourceDocID != "doc-c10-plan" || gotPlan.ActorEntityID != "alex" {
				t.Fatalf("unexpected committed default baseline plan: %+v err=%v", gotPlan, err)
			}

			auditRes, err := h.AuditLog(ctx, AuditLogRequest{ProposalID: "prop-c10-create", Limit: MaxAuditLogLimit})
			if err != nil {
				t.Fatalf("AuditLog(proposalId=prop-c10-create): %v", err)
			}
			if len(auditRes.Entries) != 5 {
				t.Fatalf("audit-log entries for prop-c10-create = %d (%+v), want 5 (4 C10 + 1 decision-record)", len(auditRes.Entries), auditRes.Entries)
			}
			if verifyRes, err := h.Verify(ctx); err != nil || !verifyRes.Valid {
				t.Fatalf("Verify() after C10 commit = (%+v, %v), want Valid", verifyRes, err)
			}

			// 3. Update + Noop across C10 save-* verbs, verifying exact RFC 6901 fieldChanges.
			goalRetireUpdated := goalRetire
			goalRetireUpdated.TargetAmount = KnownBalance(USDFromCents(650000_00))
			lifeEventUpdated := lifeEvent
			lifeEventUpdated.Impacts.MonthlyExpenseDelta = knownBalPtr(750_00)
			baselineUpdated := baselinePlan
			baselineUpdated.Assumptions.HorizonMonths = 180

			updateStage, err := h.StageChangeProposal(ctx, StageChangeProposalRequest{
				ID:          "prop-c10-update-noop",
				Title:       "Update C10 records and verify noop",
				ProposedBy:  "cfo-agent",
				EffectiveAt: "2026-06-20",
				Operations: []ChangeProposalOperation{
					{
						Op:               ChangeProposalOpSaveHouseholdGoal,
						TargetRef:        AuditLogTargetRef{Domain: "household-goal", KeyParts: []string{"goal-retire"}},
						ExpectedRevision: RevisionFromInt64(1),
						Payload:          mustRawProposalJSON(t, goalRetireUpdated),
					},
					{
						Op:               ChangeProposalOpSaveHouseholdGoal,
						TargetRef:        AuditLogTargetRef{Domain: "household-goal", KeyParts: []string{"goal-edu"}},
						ExpectedRevision: RevisionFromInt64(1),
						Payload:          mustRawProposalJSON(t, goalEdu),
					},
					{
						Op:               ChangeProposalOpSaveLifeEvent,
						TargetRef:        AuditLogTargetRef{Domain: "household-life-event", KeyParts: []string{"ev-parental-leave"}},
						ExpectedRevision: RevisionFromInt64(1),
						Payload:          mustRawProposalJSON(t, lifeEventUpdated),
					},
					{
						Op:               ChangeProposalOpSaveBaselinePlan,
						TargetRef:        AuditLogTargetRef{Domain: "baseline-plan", KeyParts: []string{BaselinePlanDefaultID}},
						ExpectedRevision: RevisionFromInt64(1),
						Payload:          mustRawProposalJSON(t, baselineUpdated),
					},
				},
			})
			if err != nil {
				t.Fatalf("StageChangeProposal(c10 update+noop): %v", err)
			}
			if updateStage.DiffPreview.Operations[0].Action != ChangeProposalActionUpdate {
				t.Fatalf("goal-retire op action = %q, want update", updateStage.DiffPreview.Operations[0].Action)
			}
			if len(updateStage.DiffPreview.Operations[0].FieldChanges) != 1 ||
				updateStage.DiffPreview.Operations[0].FieldChanges[0].Pointer != "/targetAmount/value/amount" ||
				string(updateStage.DiffPreview.Operations[0].FieldChanges[0].Before) != `"600000.00"` ||
				string(updateStage.DiffPreview.Operations[0].FieldChanges[0].After) != `"650000.00"` {
				t.Fatalf("unexpected goal-retire fieldChanges: %+v", updateStage.DiffPreview.Operations[0].FieldChanges)
			}
			if updateStage.DiffPreview.Operations[1].Action != ChangeProposalActionNoop || len(updateStage.DiffPreview.Operations[1].FieldChanges) != 0 {
				t.Fatalf("goal-edu op = %+v, want noop with 0 fieldChanges", updateStage.DiffPreview.Operations[1])
			}
			if updateStage.DiffPreview.Operations[2].Action != ChangeProposalActionUpdate ||
				len(updateStage.DiffPreview.Operations[2].FieldChanges) != 1 ||
				updateStage.DiffPreview.Operations[2].FieldChanges[0].Pointer != "/impacts/monthlyExpenseDelta/value/amount" {
				t.Fatalf("unexpected life-event fieldChanges: %+v", updateStage.DiffPreview.Operations[2].FieldChanges)
			}
			if updateStage.DiffPreview.Operations[3].Action != ChangeProposalActionUpdate ||
				len(updateStage.DiffPreview.Operations[3].FieldChanges) != 1 ||
				updateStage.DiffPreview.Operations[3].FieldChanges[0].Pointer != "/assumptions/horizonMonths" ||
				string(updateStage.DiffPreview.Operations[3].FieldChanges[0].Before) != `120` ||
				string(updateStage.DiffPreview.Operations[3].FieldChanges[0].After) != `180` {
				t.Fatalf("unexpected baseline-plan fieldChanges: %+v", updateStage.DiffPreview.Operations[3].FieldChanges)
			}
			if _, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-c10-update-noop",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"alex"},
			}); err != nil {
				t.Fatalf("CommitChangeProposal(prop-c10-update-noop): %v", err)
			}

			// 4. Strict payload validation on stage (unknown field, payload.id mismatch, secret, intra-batch cycle).
			malformedCases := []struct {
				name    string
				op      ChangeProposalOperation
				wantPtr string
			}{
				{
					name: "goal unknown field",
					op: ChangeProposalOperation{
						Op:        ChangeProposalOpSaveHouseholdGoal,
						TargetRef: AuditLogTargetRef{Domain: "household-goal", KeyParts: []string{"goal-bad"}},
						Payload:   json.RawMessage(`{"id":"goal-bad","bogus":1}`),
					},
					wantPtr: "/operations/0/payload/bogus",
				},
				{
					name: "goal id mismatch",
					op: ChangeProposalOperation{
						Op:        ChangeProposalOpSaveHouseholdGoal,
						TargetRef: AuditLogTargetRef{Domain: "household-goal", KeyParts: []string{"goal-a"}},
						Payload:   mustRawProposalJSON(t, sampleCRUDHouseholdGoal("goal-b")),
					},
					wantPtr: "/operations/0/payload/id",
				},
				{
					name: "life event id mismatch",
					op: ChangeProposalOperation{
						Op:        ChangeProposalOpSaveLifeEvent,
						TargetRef: AuditLogTargetRef{Domain: "household-life-event", KeyParts: []string{"ev-other"}},
						Payload:   mustRawProposalJSON(t, lifeEvent),
					},
					wantPtr: "/operations/0/payload/id",
				},
				{
					name: "baseline plan id mismatch",
					op: ChangeProposalOperation{
						Op:        ChangeProposalOpSaveBaselinePlan,
						TargetRef: AuditLogTargetRef{Domain: "baseline-plan", KeyParts: []string{"plan-other"}},
						Payload:   mustRawProposalJSON(t, baselinePlan),
					},
					wantPtr: "/operations/0/payload/id",
				},
				{
					name: "baseline plan secret material",
					op: ChangeProposalOperation{
						Op:        ChangeProposalOpSaveBaselinePlan,
						TargetRef: AuditLogTargetRef{Domain: "baseline-plan", KeyParts: []string{"plan-secret"}},
						Payload: func() json.RawMessage {
							p := sampleBaselinePlanPayload("plan-secret")
							p.Notes = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
							return mustRawProposalJSON(t, p)
						}(),
					},
					wantPtr: "/operations/0/payload/notes",
				},
			}
			for i, tc := range malformedCases {
				draft := StageChangeProposalRequest{
					ID:          "prop-c10-bad-" + string(rune('a'+i)),
					Title:       tc.name,
					ProposedBy:  "cfo-agent",
					EffectiveAt: "2026-06-21",
					Operations:  []ChangeProposalOperation{tc.op},
				}
				prev, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{Draft: &draft})
				if err != nil {
					t.Fatalf("%s preview err = %v", tc.name, err)
				}
				if prev.Valid || len(prev.ValidationErrors) != 1 || prev.ValidationErrors[0].Pointer != tc.wantPtr {
					t.Fatalf("%s preview = %+v, want invalid at %s", tc.name, prev, tc.wantPtr)
				}
				if _, err := h.StageChangeProposal(ctx, draft); !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("%s stage err = %v, want ErrInvalidInput", tc.name, err)
				} else if ptr, _ := contractjson.Pointer(err); ptr != tc.wantPtr {
					t.Fatalf("%s stage pointer = %q, want %q", tc.name, ptr, tc.wantPtr)
				}
			}

			// Intra-batch goal dependency cycle rejected at preview and stage with zero writes.
			cycA := sampleCRUDHouseholdGoal("goal-cyc-a")
			cycA.DependsOnGoalIDs = []string{"goal-cyc-b"}
			cycB := sampleCRUDHouseholdGoal("goal-cyc-b")
			cycB.DependsOnGoalIDs = []string{"goal-cyc-a"}
			cycDraft := StageChangeProposalRequest{
				ID:          "prop-c10-intra-cycle",
				Title:       "Intra-batch goal cycle",
				ProposedBy:  "cfo-agent",
				EffectiveAt: "2026-06-21",
				Operations: []ChangeProposalOperation{
					{Op: ChangeProposalOpSaveHouseholdGoal, TargetRef: AuditLogTargetRef{Domain: "household-goal", KeyParts: []string{"goal-cyc-a"}}, Payload: mustRawProposalJSON(t, cycA)},
					{Op: ChangeProposalOpSaveHouseholdGoal, TargetRef: AuditLogTargetRef{Domain: "household-goal", KeyParts: []string{"goal-cyc-b"}}, Payload: mustRawProposalJSON(t, cycB)},
				},
			}
			cycPreview, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{Draft: &cycDraft})
			if err != nil {
				t.Fatalf("PreviewChangeProposal(intra cycle): %v", err)
			}
			if cycPreview.Valid || len(cycPreview.ValidationErrors) != 1 || cycPreview.ValidationErrors[0].Pointer != "/operations/1/payload/dependsOnGoalIds" {
				t.Fatalf("unexpected intra-cycle preview: %+v", cycPreview)
			}
			if _, err := h.StageChangeProposal(ctx, cycDraft); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("StageChangeProposal(intra cycle) err = %v, want ErrInvalidInput", err)
			}
			if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-cyc-a"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("failed intra-cycle stage leaked goal-cyc-a: err=%v", err)
			}

			// 5. Commit atomicity rollback on stale expectedRevision across C10 ops.
			baselineStaleAttempt := baselineUpdated
			baselineStaleAttempt.Assumptions.HorizonMonths = 240
			lifeStaleAttempt := lifeEventUpdated
			lifeStaleAttempt.Notes = "Stale commit attempt"
			if _, err := h.StageChangeProposal(ctx, StageChangeProposalRequest{
				ID:          "prop-c10-rollback-rev",
				Title:       "Rollback C10 batch on stale life-event revision",
				ProposedBy:  "cfo-agent",
				EffectiveAt: "2026-06-22",
				Operations: []ChangeProposalOperation{
					{
						Op:               ChangeProposalOpSaveBaselinePlan,
						TargetRef:        AuditLogTargetRef{Domain: "baseline-plan", KeyParts: []string{BaselinePlanDefaultID}},
						ExpectedRevision: RevisionFromInt64(2),
						Payload:          mustRawProposalJSON(t, baselineStaleAttempt),
					},
					{
						Op:               ChangeProposalOpSaveLifeEvent,
						TargetRef:        AuditLogTargetRef{Domain: "household-life-event", KeyParts: []string{"ev-parental-leave"}},
						ExpectedRevision: RevisionFromInt64(2),
						Payload:          mustRawProposalJSON(t, lifeStaleAttempt),
					},
				},
			}); err != nil {
				t.Fatalf("StageChangeProposal(prop-c10-rollback-rev): %v", err)
			}

			// Mutate ev-parental-leave out of band to revision 3.
			lifeOOB := lifeEventUpdated
			lifeOOB.Notes = "Out-of-band edit"
			if _, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{
				Payload:          lifeOOB,
				EffectiveAt:      "2026-06-22",
				ExpectedRevision: RevisionFromInt64(2),
			}); err != nil {
				t.Fatalf("SaveLifeEvent(out-of-band rev 3): %v", err)
			}

			if _, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-c10-rollback-rev",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"alex"},
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("CommitChangeProposal(stale C10 op 1) err = %v, want ErrRevisionConflict", err)
			}
			// Op 0 (baseline plan) MUST be rolled back to rev 2 (horizon 180).
			planAfterRevRollback, err := h.GetBaselinePlan(ctx, GetBaselinePlanRequest{PlanID: BaselinePlanDefaultID})
			if err != nil || planAfterRevRollback.Revision != RevisionFromInt64(2) || planAfterRevRollback.Payload.Assumptions.HorizonMonths != 180 {
				t.Fatalf("baseline plan not rolled back on stale rev: %+v err=%v", planAfterRevRollback, err)
			}

			// 6. Commit atomicity rollback on out-of-band goal dependency cycle introduced between stage and commit!
			// Currently goal-edu depends on goal-retire (rev 2); goal-retire has no dependencies.
			// Stage a valid proposal: op 0 updates baseline plan, op 1 makes goal-retire depend on goal-new (acyclic at stage time).
			// Wait: even simpler, seed goal-alpha and goal-beta cleanly, stage op 0 (baseline plan update) + op 1 (goal-alpha depends on goal-beta),
			// then out-of-band make goal-beta depend on goal-alpha -> commit MUST fail with ErrInvalidInput and roll back op 0!
			goalAlpha := sampleCRUDHouseholdGoal("goal-alpha")
			goalBeta := sampleCRUDHouseholdGoal("goal-beta")
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{Payload: goalAlpha, EffectiveAt: "2026-06-20"}); err != nil {
				t.Fatalf("SaveHouseholdGoal(goal-alpha): %v", err)
			}
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{Payload: goalBeta, EffectiveAt: "2026-06-20"}); err != nil {
				t.Fatalf("SaveHouseholdGoal(goal-beta): %v", err)
			}
			goalAlphaDepsBeta := goalAlpha
			goalAlphaDepsBeta.DependsOnGoalIDs = []string{"goal-beta"}
			if _, err := h.StageChangeProposal(ctx, StageChangeProposalRequest{
				ID:          "prop-c10-rollback-cycle",
				Title:       "Rollback C10 batch on commit-time cycle violation",
				ProposedBy:  "cfo-agent",
				EffectiveAt: "2026-06-23",
				Operations: []ChangeProposalOperation{
					{
						Op:               ChangeProposalOpSaveBaselinePlan,
						TargetRef:        AuditLogTargetRef{Domain: "baseline-plan", KeyParts: []string{BaselinePlanDefaultID}},
						ExpectedRevision: RevisionFromInt64(2),
						Payload:          mustRawProposalJSON(t, baselineStaleAttempt),
					},
					{
						Op:               ChangeProposalOpSaveHouseholdGoal,
						TargetRef:        AuditLogTargetRef{Domain: "household-goal", KeyParts: []string{"goal-alpha"}},
						ExpectedRevision: RevisionFromInt64(1),
						Payload:          mustRawProposalJSON(t, goalAlphaDepsBeta),
					},
				},
			}); err != nil {
				t.Fatalf("StageChangeProposal(prop-c10-rollback-cycle): %v", err)
			}
			// Introduce out-of-band reverse edge goal-beta -> goal-alpha.
			goalBetaDepsAlpha := goalBeta
			goalBetaDepsAlpha.DependsOnGoalIDs = []string{"goal-alpha"}
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          goalBetaDepsAlpha,
				EffectiveAt:      "2026-06-23",
				ExpectedRevision: RevisionFromInt64(1),
			}); err != nil {
				t.Fatalf("SaveHouseholdGoal(goal-beta reverse edge): %v", err)
			}

			cycleCommitPreview, err := h.PreviewChangeProposal(ctx, PreviewChangeProposalRequest{ProposalID: "prop-c10-rollback-cycle"})
			if err != nil {
				t.Fatalf("PreviewChangeProposal(commit-time cycle): %v", err)
			}
			if cycleCommitPreview.Valid || len(cycleCommitPreview.ValidationErrors) != 1 || cycleCommitPreview.ValidationErrors[0].Pointer != "/operations/1/payload/dependsOnGoalIds" {
				t.Fatalf("unexpected cycleCommitPreview: %+v", cycleCommitPreview)
			}
			if _, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-c10-rollback-cycle",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"alex"},
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("CommitChangeProposal(commit-time cycle) err = %v, want ErrInvalidInput", err)
			}
			// Op 0 (baseline plan) MUST be rolled back to rev 2 (horizon 180) and proposal still pending rev 1.
			planAfterCycleRollback, err := h.GetBaselinePlan(ctx, GetBaselinePlanRequest{PlanID: BaselinePlanDefaultID})
			if err != nil || planAfterCycleRollback.Revision != RevisionFromInt64(2) || planAfterCycleRollback.Payload.Assumptions.HorizonMonths != 180 {
				t.Fatalf("baseline plan not rolled back on cycle violation: %+v err=%v", planAfterCycleRollback, err)
			}
			propCycleCheck, err := h.GetChangeProposal(ctx, GetChangeProposalRequest{ID: "prop-c10-rollback-cycle"})
			if err != nil || propCycleCheck.Revision != RevisionFromInt64(1) || propCycleCheck.Payload.Status != ChangeProposalStatusPending {
				t.Fatalf("cycle proposal mutated after rollback: %+v err=%v", propCycleCheck, err)
			}

			// 7. Reject a staged C10 proposal without mutating any canonical C10 tables.
			rejEnv, err := h.RejectChangeProposal(ctx, RejectChangeProposalRequest{
				ID:               "prop-c10-rollback-cycle",
				ExpectedRevision: RevisionFromInt64(1),
				RejectedBy:       "alex",
				RejectionReason:  "Goal dependency cycle resolved manually",
				EffectiveAt:      "2026-06-24",
			})
			if err != nil || rejEnv.Payload.Status != ChangeProposalStatusRejected || rejEnv.Revision != RevisionFromInt64(2) {
				t.Fatalf("RejectChangeProposal(c10) = (%+v, %v)", rejEnv, err)
			}
			if planCheck, err := h.GetBaselinePlan(ctx, GetBaselinePlanRequest{PlanID: BaselinePlanDefaultID}); err != nil || planCheck.Revision != RevisionFromInt64(2) {
				t.Fatalf("reject mutated baseline plan: %+v err=%v", planCheck, err)
			}

			// 8. Archive all 3 C10 domains via ChangeProposal (archive-household-goal, archive-life-event, archive-baseline-plan).
			archiveStage, err := h.StageChangeProposal(ctx, StageChangeProposalRequest{
				ID:          "prop-c10-archive",
				Title:       "Archive C10 goal, life event, and baseline plan",
				ProposedBy:  "cfo-agent",
				EffectiveAt: "2026-06-25",
				Operations: []ChangeProposalOperation{
					{Op: ChangeProposalOpArchiveHouseholdGoal, TargetRef: AuditLogTargetRef{Domain: "household-goal", KeyParts: []string{"goal-retire"}}, ExpectedRevision: RevisionFromInt64(2)},
					{Op: ChangeProposalOpArchiveLifeEvent, TargetRef: AuditLogTargetRef{Domain: "household-life-event", KeyParts: []string{"ev-parental-leave"}}, ExpectedRevision: RevisionFromInt64(3)},
					{Op: ChangeProposalOpArchiveBaselinePlan, TargetRef: AuditLogTargetRef{Domain: "baseline-plan", KeyParts: []string{BaselinePlanDefaultID}}, ExpectedRevision: RevisionFromInt64(2)},
				},
			})
			if err != nil {
				t.Fatalf("StageChangeProposal(c10 archive): %v", err)
			}
			for i, d := range archiveStage.DiffPreview.Operations {
				if d.Action != ChangeProposalActionArchive || len(d.FieldChanges) == 0 {
					t.Fatalf("c10 archive op %d = %+v, want action=archive with remove fieldChanges", i, d)
				}
				for _, fc := range d.FieldChanges {
					if fc.Kind != ChangeProposalFieldRemove {
						t.Fatalf("c10 archive op %d expected remove fieldChange, got %+v", i, fc)
					}
				}
			}

			archiveCommit, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
				ID:               "prop-c10-archive",
				ExpectedRevision: RevisionFromInt64(1),
				ApprovedBy:       []string{"alex"},
			})
			if err != nil {
				t.Fatalf("CommitChangeProposal(c10 archive): %v", err)
			}
			for i, rev := range archiveCommit.CommittedRevisions {
				if rev.Status != EnvelopeStatusTombstoned {
					t.Fatalf("c10 archive committed rev %d status = %q, want tombstoned", i, rev.Status)
				}
			}
			if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-retire"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("archived goal-retire err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetLifeEvent(ctx, GetLifeEventRequest{ID: "ev-parental-leave"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("archived ev-parental-leave err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetBaselinePlan(ctx, GetBaselinePlanRequest{PlanID: BaselinePlanDefaultID}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("archived default baseline plan err = %v, want ErrNotFound", err)
			}

			if verifyRes, err := h.Verify(ctx); err != nil || !verifyRes.Valid {
				t.Fatalf("Verify() after C10 archive = (%+v, %v), want Valid", verifyRes, err)
			}
		})
	}
}
