package planning

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

func assertProposalInvalidAt(t *testing.T, err error, wantPointer string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ErrInvalidInput at %q, got nil", wantPointer)
	}
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	gotPtr, ok := contractjson.Pointer(err)
	if !ok || gotPtr != wantPointer {
		t.Fatalf("pointer = %q (ok=%v), want %q (err=%v)", gotPtr, ok, wantPointer, err)
	}
}

func samplePendingProposal() ChangeProposal {
	return ChangeProposal{
		ID:                  "prop-2026-q3-trust",
		Status:              ChangeProposalStatusPending,
		Title:               "Add family trust and update mandate",
		Summary:             "Extracted from 2026 estate review packet",
		SourceDocumentRefID: "doc-estate-2026",
		ProposedBy:          "ai-extractor:olomon-v1",
		ProposedAt:          "2026-06-15T14:30:00.123456789Z",
		EffectiveAt:         "2026-06-15",
		Operations: []ChangeProposalOperation{
			{
				Op: ChangeProposalOpSaveHouseholdEntity,
				TargetRef: AuditLogTargetRef{
					Domain:   "household-entity",
					KeyParts: []string{"trust-family"},
				},
				Payload: json.RawMessage(`{"id":"trust-family","kind":"trust","displayName":"Family Revocable Trust"}`),
			},
			{
				Op: ChangeProposalOpArchiveInsurancePolicy,
				TargetRef: AuditLogTargetRef{
					Domain:   "insurance-policy",
					KeyParts: []string{"pol-old-auto"},
				},
				ExpectedRevision: RevisionFromInt64(2),
				EffectiveAt:      "2026-06-16",
			},
		},
	}
}

func sampleCommittedProposal() ChangeProposal {
	p := samplePendingProposal()
	p.Status = ChangeProposalStatusCommitted
	p.ApprovedBy = []string{"person-alex", "person-jordan"}
	p.CommittedAt = "2026-06-15T15:00:00Z"
	p.CommittedRevisions = []CommittedProposalRevision{
		{
			Index: 0,
			Op:    ChangeProposalOpSaveHouseholdEntity,
			TargetRef: AuditLogTargetRef{
				Domain:   "household-entity",
				KeyParts: []string{"trust-family"},
			},
			Revision:    RevisionFromInt64(1),
			Status:      EnvelopeStatusActive,
			EffectiveAt: "2026-06-15",
			RecordedAt:  "2026-06-15T15:00:00Z",
		},
		{
			Index: 1,
			Op:    ChangeProposalOpArchiveInsurancePolicy,
			TargetRef: AuditLogTargetRef{
				Domain:   "insurance-policy",
				KeyParts: []string{"pol-old-auto"},
			},
			Revision:    RevisionFromInt64(3),
			Status:      EnvelopeStatusTombstoned,
			EffectiveAt: "2026-06-16",
			RecordedAt:  "2026-06-15T15:00:00Z",
		},
	}
	return p
}

func sampleRejectedProposal() ChangeProposal {
	p := samplePendingProposal()
	p.Status = ChangeProposalStatusRejected
	p.RejectedBy = "person-alex"
	p.RejectedAt = "2026-06-15T16:00:00Z"
	p.RejectionReason = "Waiting for attorney review of trust name"
	return p
}

func TestChangeProposalTypesConstantsAndOpAllowlist(t *testing.T) {
	if ChangeProposalSchemaVersion != 1 {
		t.Fatalf("ChangeProposalSchemaVersion = %d, want 1", ChangeProposalSchemaVersion)
	}
	if ChangeProposalMaxOperations != 50 {
		t.Fatalf("ChangeProposalMaxOperations = %d, want 50", ChangeProposalMaxOperations)
	}
	if changeProposalCollection != "changeproposal" ||
		changeProposalCurrentCollection != "v1/changeproposal" ||
		changeProposalRevisionCollection != "v1/changeproposalrev" {
		t.Fatalf("unexpected collection constants: %q, %q, %q",
			changeProposalCollection, changeProposalCurrentCollection, changeProposalRevisionCollection)
	}

	for _, s := range []ChangeProposalStatus{
		ChangeProposalStatusPending,
		ChangeProposalStatusCommitted,
		ChangeProposalStatusRejected,
	} {
		if !s.IsValid() || s.String() == "" {
			t.Fatalf("expected status %q to be valid", s)
		}
	}
	if ChangeProposalStatus("approved").IsValid() || ChangeProposalStatus("").IsValid() {
		t.Fatalf("expected non-canonical status to be invalid")
	}

	expectedOps := map[string]struct {
		domain    string
		isArchive bool
	}{
		ChangeProposalOpSaveHouseholdEntity:     {"household-entity", false},
		ChangeProposalOpArchiveHouseholdEntity:  {"household-entity", true},
		ChangeProposalOpSaveEstateInstrument:    {"estate-instrument", false},
		ChangeProposalOpArchiveEstateInstrument: {"estate-instrument", true},
		ChangeProposalOpSaveOwnershipEdge:       {"ownership-edge", false},
		ChangeProposalOpArchiveOwnershipEdge:    {"ownership-edge", true},
		ChangeProposalOpSaveDocumentRef:         {"document-ref", false},
		ChangeProposalOpArchiveDocumentRef:      {"document-ref", true},
		ChangeProposalOpSaveAdvisorContact:      {"advisor-contact", false},
		ChangeProposalOpArchiveAdvisorContact:   {"advisor-contact", true},
		ChangeProposalOpSaveOtherAsset:          {"other-asset", false},
		ChangeProposalOpArchiveOtherAsset:       {"other-asset", true},
		ChangeProposalOpSaveInsurancePolicy:     {"insurance-policy", false},
		ChangeProposalOpArchiveInsurancePolicy:  {"insurance-policy", true},
		ChangeProposalOpSaveHouseholdMandate:    {"household-mandate", false},
		ChangeProposalOpArchiveHouseholdMandate: {"household-mandate", true},
		ChangeProposalOpSaveHouseholdGoal:       {"household-goal", false},
		ChangeProposalOpArchiveHouseholdGoal:    {"household-goal", true},
		ChangeProposalOpSaveLifeEvent:           {"household-life-event", false},
		ChangeProposalOpArchiveLifeEvent:        {"household-life-event", true},
		ChangeProposalOpSaveBaselinePlan:        {"baseline-plan", false},
		ChangeProposalOpArchiveBaselinePlan:     {"baseline-plan", true},
	}

	supported := ChangeProposalSupportedOps()
	if len(supported) != 22 {
		t.Fatalf("len(ChangeProposalSupportedOps()) = %d, want 22", len(supported))
	}
	if !slices.IsSorted(supported) {
		t.Fatalf("ChangeProposalSupportedOps() not sorted: %v", supported)
	}
	// Verify defensive copy.
	supported[0] = "mutated"
	if ChangeProposalSupportedOps()[0] == "mutated" {
		t.Fatalf("ChangeProposalSupportedOps() must return a fresh copy")
	}

	for op, want := range expectedOps {
		gotDomain, ok := ChangeProposalOpDomain(op)
		if !ok || gotDomain != want.domain {
			t.Fatalf("ChangeProposalOpDomain(%q) = (%q, %v), want (%q, true)", op, gotDomain, ok, want.domain)
		}
		if !IsSupportedChangeProposalOp(op) {
			t.Fatalf("IsSupportedChangeProposalOp(%q) = false, want true", op)
		}
		if IsChangeProposalArchiveOp(op) != want.isArchive {
			t.Fatalf("IsChangeProposalArchiveOp(%q) = %v, want %v", op, !want.isArchive, want.isArchive)
		}
		if IsChangeProposalSaveOp(op) != !want.isArchive {
			t.Fatalf("IsChangeProposalSaveOp(%q) = %v, want %v", op, want.isArchive, !want.isArchive)
		}
	}

	disallowed := []string{
		"",
		"save-entry",
		"delete-entry",
		"save-lender-loan",
		"archive-lender-loan",
		"save-investment-account",
		"save-decision-record",
		"save-exception-state",
		"stage-change-proposal",
		"commit-change-proposal",
		"save-real-estate-property",
		"save-equity-grant",
		"save-hsa-receipt",
	}
	for _, op := range disallowed {
		if IsSupportedChangeProposalOp(op) || IsChangeProposalSaveOp(op) || IsChangeProposalArchiveOp(op) {
			t.Fatalf("expected %q to be rejected by 16-op allowlist", op)
		}
		if _, ok := ChangeProposalOpDomain(op); ok {
			t.Fatalf("expected ChangeProposalOpDomain(%q) to return false", op)
		}
	}
}

func TestChangeProposalTypesStrictJSONDecoding(t *testing.T) {
	t.Run("round-trip all proposal states and request/result contracts", func(t *testing.T) {
		for _, prop := range []ChangeProposal{
			samplePendingProposal(),
			sampleCommittedProposal(),
			sampleRejectedProposal(),
		} {
			canon, err := prop.Canonical()
			if err != nil {
				t.Fatalf("Canonical(%s): %v", prop.Status, err)
			}
			raw, err := json.Marshal(canon)
			if err != nil {
				t.Fatalf("Marshal(%s): %v", prop.Status, err)
			}
			var decoded ChangeProposal
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("Unmarshal(%s): %v", prop.Status, err)
			}
			if err := decoded.Validate(); err != nil {
				t.Fatalf("Validate(%s): %v", prop.Status, err)
			}
			reRaw, err := json.Marshal(decoded)
			if err != nil {
				t.Fatalf("re-Marshal(%s): %v", prop.Status, err)
			}
			if !bytes.Equal(raw, reRaw) {
				t.Fatalf("round-trip JSON mismatch for %s:\n got: %s\nwant: %s", prop.Status, reRaw, raw)
			}
		}

		stageReq := StageChangeProposalRequest{
			ID:                  "prop-stage-1",
			Title:               "  Update mandate thresholds  ",
			Summary:             "  Annual policy refresh  ",
			SourceDocumentRefID: "doc-mandate-2026",
			ProposedBy:          "  planfi-mcp  ",
			EffectiveAt:         "2026-07-01",
			Operations: []ChangeProposalOperation{
				{
					Op: ChangeProposalOpSaveHouseholdMandate,
					TargetRef: AuditLogTargetRef{
						Domain:   "household-mandate",
						KeyParts: []string{HouseholdMandateDefaultID},
					},
					Payload: json.RawMessage(`{"alertMaterialityUsd":"500.00"}`),
				},
			},
			ActorEntityID: "person-alex",
		}
		canonStage, err := stageReq.Canonical()
		if err != nil {
			t.Fatalf("stageReq.Canonical(): %v", err)
		}
		if canonStage.Title != "Update mandate thresholds" || canonStage.Summary != "Annual policy refresh" || canonStage.ProposedBy != "planfi-mcp" {
			t.Fatalf("expected trimmed text fields, got %+v", canonStage)
		}
		stageRaw, err := json.Marshal(canonStage)
		if err != nil {
			t.Fatalf("Marshal(stageReq): %v", err)
		}
		var decodedStage StageChangeProposalRequest
		if err := json.Unmarshal(stageRaw, &decodedStage); err != nil {
			t.Fatalf("Unmarshal(stageReq): %v", err)
		}
		if err := decodedStage.Validate(); err != nil {
			t.Fatalf("decodedStage.Validate(): %v", err)
		}

		// StageChangeProposalResult round-trip.
		pendingProp := samplePendingProposal()
		stageRes := StageChangeProposalResult{
			Proposal: VersionedEnvelope[ChangeProposal]{
				SchemaVersion: ChangeProposalSchemaVersion,
				Revision:      RevisionFromInt64(1),
				Status:        EnvelopeStatusActive,
				EffectiveAt:   pendingProp.EffectiveAt,
				RecordedAt:    pendingProp.ProposedAt,
				ActorEntityID: "person-alex",
				SourceDocID:   pendingProp.SourceDocumentRefID,
				ProposalID:    pendingProp.ID,
				Payload:       pendingProp,
			},
			DiffPreview: ChangeProposalDiffPreview{
				ProposalID:     pendingProp.ID,
				Valid:          true,
				OperationCount: 2,
				Operations: []ChangeProposalOperationDiff{
					{
						Index:       0,
						Op:          ChangeProposalOpSaveHouseholdEntity,
						TargetRef:   pendingProp.Operations[0].TargetRef,
						Action:      ChangeProposalActionCreate,
						EffectiveAt: "2026-06-15",
						FieldChanges: []ChangeProposalFieldChange{
							{Pointer: "/displayName", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`"Family Revocable Trust"`)},
							{Pointer: "/id", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`"trust-family"`)},
							{Pointer: "/kind", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`"trust"`)},
						},
					},
					{
						Index:            1,
						Op:               ChangeProposalOpArchiveInsurancePolicy,
						TargetRef:        pendingProp.Operations[1].TargetRef,
						Action:           ChangeProposalActionArchive,
						CurrentRevision:  RevisionFromInt64(2),
						ExpectedRevision: RevisionFromInt64(2),
						EffectiveAt:      "2026-06-16",
						FieldChanges: []ChangeProposalFieldChange{
							{Pointer: "/id", Kind: ChangeProposalFieldRemove, Before: json.RawMessage(`"pol-old-auto"`)},
						},
					},
				},
				ValidationErrors: []ChangeProposalValidationError{},
			},
		}
		stageResRaw, err := json.Marshal(stageRes)
		if err != nil {
			t.Fatalf("Marshal(stageRes): %v", err)
		}
		var decodedStageRes StageChangeProposalResult
		if err := json.Unmarshal(stageResRaw, &decodedStageRes); err != nil {
			t.Fatalf("Unmarshal(stageRes): %v", err)
		}
		if err := decodedStageRes.Validate(); err != nil {
			t.Fatalf("decodedStageRes.Validate(): %v", err)
		}

		// CommitChangeProposalRequest + CommitChangeProposalResult round-trip.
		commitReq := CommitChangeProposalRequest{
			ID:               "prop-2026-q3-trust",
			ExpectedRevision: RevisionFromInt64(1),
			ApprovedBy:       []string{"person-jordan", "person-alex"},
			ActorEntityID:    "person-alex",
			EffectiveAt:      "2026-06-15",
		}
		canonCommitReq, err := commitReq.Canonical()
		if err != nil {
			t.Fatalf("commitReq.Canonical(): %v", err)
		}
		if !slices.Equal(canonCommitReq.ApprovedBy, []string{"person-alex", "person-jordan"}) {
			t.Fatalf("expected ApprovedBy sorted ascending, got %v", canonCommitReq.ApprovedBy)
		}
		commitReqRaw, err := json.Marshal(canonCommitReq)
		if err != nil {
			t.Fatalf("Marshal(commitReq): %v", err)
		}
		var decodedCommitReq CommitChangeProposalRequest
		if err := json.Unmarshal(commitReqRaw, &decodedCommitReq); err != nil {
			t.Fatalf("Unmarshal(commitReq): %v", err)
		}
		if err := decodedCommitReq.Validate(); err != nil {
			t.Fatalf("decodedCommitReq.Validate(): %v", err)
		}

		committedProp := sampleCommittedProposal()
		commitRes := CommitChangeProposalResult{
			Proposal: VersionedEnvelope[ChangeProposal]{
				SchemaVersion: ChangeProposalSchemaVersion,
				Revision:      RevisionFromInt64(2),
				Status:        EnvelopeStatusActive,
				EffectiveAt:   committedProp.EffectiveAt,
				RecordedAt:    committedProp.CommittedAt,
				ActorEntityID: "person-alex",
				SourceDocID:   committedProp.SourceDocumentRefID,
				ProposalID:    committedProp.ID,
				Payload:       committedProp,
			},
			CommittedRevisions: committedProp.CommittedRevisions,
		}
		commitResRaw, err := json.Marshal(commitRes)
		if err != nil {
			t.Fatalf("Marshal(commitRes): %v", err)
		}
		var decodedCommitRes CommitChangeProposalResult
		if err := json.Unmarshal(commitResRaw, &decodedCommitRes); err != nil {
			t.Fatalf("Unmarshal(commitRes): %v", err)
		}
		if err := decodedCommitRes.Validate(); err != nil {
			t.Fatalf("decodedCommitRes.Validate(): %v", err)
		}

		// PreviewChangeProposalRequest, GetChangeProposalRequest, ListChangeProposalsRequest, RejectChangeProposalRequest round-trips.
		previewByID := PreviewChangeProposalRequest{ProposalID: "prop-1"}
		previewByDraft := PreviewChangeProposalRequest{Draft: &canonStage}
		for _, req := range []PreviewChangeProposalRequest{previewByID, previewByDraft} {
			raw, err := json.Marshal(req)
			if err != nil {
				t.Fatalf("Marshal(preview): %v", err)
			}
			var dec PreviewChangeProposalRequest
			if err := json.Unmarshal(raw, &dec); err != nil {
				t.Fatalf("Unmarshal(preview): %v", err)
			}
			if err := dec.Validate(); err != nil {
				t.Fatalf("Validate(preview): %v", err)
			}
		}

		getReq := GetChangeProposalRequest{ID: "prop-1", AsOf: "2026-06-15"}
		if raw, err := json.Marshal(getReq); err != nil {
			t.Fatalf("Marshal(getReq): %v", err)
		} else {
			var dec GetChangeProposalRequest
			if err := json.Unmarshal(raw, &dec); err != nil || dec.Validate() != nil {
				t.Fatalf("round-trip getReq failed: %v / %v", err, dec.Validate())
			}
		}

		listReq := ListChangeProposalsRequest{
			Status:              ChangeProposalStatusPending,
			SourceDocumentRefID: "doc-estate-2026",
			AsOf:                "2026-06-15",
		}
		if raw, err := json.Marshal(listReq); err != nil {
			t.Fatalf("Marshal(listReq): %v", err)
		} else {
			var dec ListChangeProposalsRequest
			if err := json.Unmarshal(raw, &dec); err != nil || dec.Validate() != nil {
				t.Fatalf("round-trip listReq failed: %v / %v", err, dec.Validate())
			}
		}

		rejectReq := RejectChangeProposalRequest{
			ID:               "prop-1",
			ExpectedRevision: RevisionFromInt64(1),
			RejectedBy:       "person-alex",
			RejectionReason:  "Superseded by updated packet",
			EffectiveAt:      "2026-06-16",
			ActorEntityID:    "person-alex",
		}
		if raw, err := json.Marshal(rejectReq); err != nil {
			t.Fatalf("Marshal(rejectReq): %v", err)
		} else {
			var dec RejectChangeProposalRequest
			if err := json.Unmarshal(raw, &dec); err != nil || dec.Validate() != nil {
				t.Fatalf("round-trip rejectReq failed: %v / %v", err, dec.Validate())
			}
		}
	})

	t.Run("reject unknown fields, duplicate keys, nulls, and blank optionals", func(t *testing.T) {
		cases := []struct {
			name    string
			decode  func() error
			wantPtr string
		}{
			{
				name: "proposal unknown field",
				decode: func() error {
					var p ChangeProposal
					return json.Unmarshal([]byte(`{"id":"p1","status":"pending","title":"T","proposedBy":"ai","proposedAt":"2026-06-15T00:00:00Z","effectiveAt":"2026-06-15","operations":[],"extra":true}`), &p)
				},
				wantPtr: "/extra",
			},
			{
				name: "proposal duplicate key",
				decode: func() error {
					var p ChangeProposal
					return json.Unmarshal([]byte(`{"id":"p1","id":"p2","status":"pending","title":"T","proposedBy":"ai","proposedAt":"2026-06-15T00:00:00Z","effectiveAt":"2026-06-15","operations":[]}`), &p)
				},
				wantPtr: "/id",
			},
			{
				name: "proposal null summary",
				decode: func() error {
					var p ChangeProposal
					return json.Unmarshal([]byte(`{"id":"p1","status":"pending","title":"T","summary":null,"proposedBy":"ai","proposedAt":"2026-06-15T00:00:00Z","effectiveAt":"2026-06-15","operations":[]}`), &p)
				},
				wantPtr: "/summary",
			},
			{
				name: "proposal blank optional summary",
				decode: func() error {
					var p ChangeProposal
					return json.Unmarshal([]byte(`{"id":"p1","status":"pending","title":"T","summary":"   ","proposedBy":"ai","proposedAt":"2026-06-15T00:00:00Z","effectiveAt":"2026-06-15","operations":[]}`), &p)
				},
				wantPtr: "/summary",
			},
			{
				name: "proposal explicit empty approvedBy",
				decode: func() error {
					var p ChangeProposal
					return json.Unmarshal([]byte(`{"id":"p1","status":"pending","title":"T","proposedBy":"ai","proposedAt":"2026-06-15T00:00:00Z","effectiveAt":"2026-06-15","operations":[],"approvedBy":[]}`), &p)
				},
				wantPtr: "/approvedBy",
			},
			{
				name: "proposal explicit empty committedRevisions",
				decode: func() error {
					var p ChangeProposal
					return json.Unmarshal([]byte(`{"id":"p1","status":"pending","title":"T","proposedBy":"ai","proposedAt":"2026-06-15T00:00:00Z","effectiveAt":"2026-06-15","operations":[],"committedRevisions":[]}`), &p)
				},
				wantPtr: "/committedRevisions",
			},
			{
				name: "operation null element in operations",
				decode: func() error {
					var p ChangeProposal
					return json.Unmarshal([]byte(`{"id":"p1","status":"pending","title":"T","proposedBy":"ai","proposedAt":"2026-06-15T00:00:00Z","effectiveAt":"2026-06-15","operations":[null]}`), &p)
				},
				wantPtr: "/operations/0",
			},
			{
				name: "operation explicit null payload",
				decode: func() error {
					var op ChangeProposalOperation
					return json.Unmarshal([]byte(`{"op":"archive-document-ref","targetRef":{"domain":"document-ref","keyParts":["d1"]},"expectedRevision":"1","payload":null}`), &op)
				},
				wantPtr: "/payload",
			},
			{
				name: "operation blank expectedRevision",
				decode: func() error {
					var op ChangeProposalOperation
					return json.Unmarshal([]byte(`{"op":"save-document-ref","targetRef":{"domain":"document-ref","keyParts":["d1"]},"expectedRevision":" ","payload":{}}`), &op)
				},
				wantPtr: "/expectedRevision",
			},
			{
				name: "list request blank status",
				decode: func() error {
					var r ListChangeProposalsRequest
					return json.Unmarshal([]byte(`{"status":" "}`), &r)
				},
				wantPtr: "/status",
			},
			{
				name: "commit request null approvedBy element",
				decode: func() error {
					var r CommitChangeProposalRequest
					return json.Unmarshal([]byte(`{"id":"p1","expectedRevision":"1","approvedBy":[null]}`), &r)
				},
				wantPtr: "/approvedBy/0",
			},
			{
				name: "reject request blank rejectionReason",
				decode: func() error {
					var r RejectChangeProposalRequest
					return json.Unmarshal([]byte(`{"id":"p1","expectedRevision":"1","rejectedBy":"person-alex","rejectionReason":"  "}`), &r)
				},
				wantPtr: "/rejectionReason",
			},
			{
				name: "preview request unknown field",
				decode: func() error {
					var r PreviewChangeProposalRequest
					return json.Unmarshal([]byte(`{"proposalId":"p1","unknown":1}`), &r)
				},
				wantPtr: "/unknown",
			},
			{
				name: "stage result unknown field inside proposal envelope",
				decode: func() error {
					var r StageChangeProposalResult
					return json.Unmarshal([]byte(`{"proposal":{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-15","recordedAt":"2026-06-15T00:00:00Z","bogus":1,"payload":{"id":"p1","status":"pending","title":"T","proposedBy":"ai","proposedAt":"2026-06-15T00:00:00Z","effectiveAt":"2026-06-15","operations":[]}},"diffPreview":{"valid":true,"operationCount":1,"operations":[],"validationErrors":[]}}`), &r)
				},
				wantPtr: "/proposal/bogus",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assertProposalInvalidAt(t, tc.decode(), tc.wantPtr)
			})
		}
	})
}

func TestChangeProposalValidationOperationsAndAllowlist(t *testing.T) {
	t.Run("all 22 authoritative C1-C5 and C10 verbs validate cleanly", func(t *testing.T) {
		validOps := []ChangeProposalOperation{
			{Op: ChangeProposalOpSaveHouseholdEntity, TargetRef: AuditLogTargetRef{Domain: "household-entity", KeyParts: []string{"person-alex"}}, Payload: json.RawMessage(`{"id":"person-alex"}`)},
			{Op: ChangeProposalOpArchiveHouseholdEntity, TargetRef: AuditLogTargetRef{Domain: "household-entity", KeyParts: []string{"person-alex"}}, ExpectedRevision: RevisionFromInt64(1)},
			{Op: ChangeProposalOpSaveEstateInstrument, TargetRef: AuditLogTargetRef{Domain: "estate-instrument", KeyParts: []string{"will-2026"}}, Payload: json.RawMessage(`{"id":"will-2026"}`)},
			{Op: ChangeProposalOpArchiveEstateInstrument, TargetRef: AuditLogTargetRef{Domain: "estate-instrument", KeyParts: []string{"will-2026"}}, ExpectedRevision: RevisionFromInt64(1)},
			{Op: ChangeProposalOpSaveOwnershipEdge, TargetRef: AuditLogTargetRef{Domain: "ownership-edge", KeyParts: []string{"account:taxable-1"}}, Payload: json.RawMessage(`{"assetRef":"account:taxable-1"}`)},
			{Op: ChangeProposalOpArchiveOwnershipEdge, TargetRef: AuditLogTargetRef{Domain: "ownership-edge", KeyParts: []string{"account:taxable-1"}}, ExpectedRevision: RevisionFromInt64(2)},
			{Op: ChangeProposalOpSaveDocumentRef, TargetRef: AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-deed-1"}}, Payload: json.RawMessage(`{"id":"doc-deed-1"}`)},
			{Op: ChangeProposalOpArchiveDocumentRef, TargetRef: AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-deed-1"}}, ExpectedRevision: RevisionFromInt64(1)},
			{Op: ChangeProposalOpSaveAdvisorContact, TargetRef: AuditLogTargetRef{Domain: "advisor-contact", KeyParts: []string{"adv-cpa"}}, Payload: json.RawMessage(`{"id":"adv-cpa"}`)},
			{Op: ChangeProposalOpArchiveAdvisorContact, TargetRef: AuditLogTargetRef{Domain: "advisor-contact", KeyParts: []string{"adv-cpa"}}, ExpectedRevision: RevisionFromInt64(3)},
			{Op: ChangeProposalOpSaveOtherAsset, TargetRef: AuditLogTargetRef{Domain: "other-asset", KeyParts: []string{"asset-llc"}}, Payload: json.RawMessage(`{"id":"asset-llc"}`)},
			{Op: ChangeProposalOpArchiveOtherAsset, TargetRef: AuditLogTargetRef{Domain: "other-asset", KeyParts: []string{"asset-llc"}}, ExpectedRevision: RevisionFromInt64(1)},
			{Op: ChangeProposalOpSaveInsurancePolicy, TargetRef: AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{"pol-umbrella"}}, Payload: json.RawMessage(`{"id":"pol-umbrella"}`)},
			{Op: ChangeProposalOpArchiveInsurancePolicy, TargetRef: AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{"pol-umbrella"}}, ExpectedRevision: RevisionFromInt64(2)},
			{Op: ChangeProposalOpSaveHouseholdMandate, TargetRef: AuditLogTargetRef{Domain: "household-mandate", KeyParts: []string{HouseholdMandateDefaultID}}, Payload: json.RawMessage(`{"alertMaterialityUsd":"500.00"}`)},
			{Op: ChangeProposalOpArchiveHouseholdMandate, TargetRef: AuditLogTargetRef{Domain: "household-mandate", KeyParts: []string{HouseholdMandateDefaultID}}, ExpectedRevision: RevisionFromInt64(1)},
			{Op: ChangeProposalOpSaveHouseholdGoal, TargetRef: AuditLogTargetRef{Domain: "household-goal", KeyParts: []string{"goal-retirement"}}, Payload: json.RawMessage(`{"id":"goal-retirement"}`)},
			{Op: ChangeProposalOpArchiveHouseholdGoal, TargetRef: AuditLogTargetRef{Domain: "household-goal", KeyParts: []string{"goal-retirement"}}, ExpectedRevision: RevisionFromInt64(1)},
			{Op: ChangeProposalOpSaveLifeEvent, TargetRef: AuditLogTargetRef{Domain: "household-life-event", KeyParts: []string{"ev-parental-leave"}}, Payload: json.RawMessage(`{"id":"ev-parental-leave"}`)},
			{Op: ChangeProposalOpArchiveLifeEvent, TargetRef: AuditLogTargetRef{Domain: "household-life-event", KeyParts: []string{"ev-parental-leave"}}, ExpectedRevision: RevisionFromInt64(2)},
			{Op: ChangeProposalOpSaveBaselinePlan, TargetRef: AuditLogTargetRef{Domain: "baseline-plan", KeyParts: []string{BaselinePlanDefaultID}}, Payload: json.RawMessage(`{"id":"default"}`)},
			{Op: ChangeProposalOpArchiveBaselinePlan, TargetRef: AuditLogTargetRef{Domain: "baseline-plan", KeyParts: []string{BaselinePlanDefaultID}}, ExpectedRevision: RevisionFromInt64(1)},
		}
		if len(validOps) != 22 {
			t.Fatalf("expected 22 test ops, got %d", len(validOps))
		}
		p := samplePendingProposal()
		p.Operations = validOps
		if _, err := p.Canonical(); err != nil {
			t.Fatalf("expected all 22 ops to validate cleanly, got %v", err)
		}
	})

	t.Run("unsupported verbs fail closed at /operations/i/op", func(t *testing.T) {
		for _, badOp := range []string{"save-entry", "save-lender-loan", "save-decision-record", "delete-entry", ""} {
			p := samplePendingProposal()
			p.Operations[1] = ChangeProposalOperation{
				Op:        badOp,
				TargetRef: AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-1"}},
				Payload:   json.RawMessage(`{"id":"doc-1"}`),
			}
			assertProposalInvalidAt(t, p.Validate(), "/operations/1/op")
		}
	})

	t.Run("operations bounds 1..50", func(t *testing.T) {
		p := samplePendingProposal()
		p.Operations = nil
		assertProposalInvalidAt(t, p.Validate(), "/operations")

		p.Operations = []ChangeProposalOperation{}
		assertProposalInvalidAt(t, p.Validate(), "/operations")

		baseOp := ChangeProposalOperation{
			Op:        ChangeProposalOpSaveDocumentRef,
			TargetRef: AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-1"}},
			Payload:   json.RawMessage(`{"id":"doc-1"}`),
		}
		ops50 := make([]ChangeProposalOperation, ChangeProposalMaxOperations)
		for i := range ops50 {
			ops50[i] = baseOp
		}
		p.Operations = ops50
		if err := p.Validate(); err != nil {
			t.Fatalf("expected 50 operations to be valid, got %v", err)
		}

		p.Operations = append(ops50, baseOp)
		assertProposalInvalidAt(t, p.Validate(), "/operations")
	})

	t.Run("archive payload rejection, expectedRevision requirement, and targetRef matching", func(t *testing.T) {
		// Archive with payload rejected.
		p := samplePendingProposal()
		p.Operations[1].Payload = json.RawMessage(`{"id":"pol-old-auto"}`)
		assertProposalInvalidAt(t, p.Validate(), "/operations/1/payload")

		// Archive with JSON null payload in Go struct rejected.
		p = samplePendingProposal()
		p.Operations[1].Payload = json.RawMessage(`null`)
		assertProposalInvalidAt(t, p.Validate(), "/operations/1/payload")

		// Archive without expectedRevision rejected.
		p = samplePendingProposal()
		p.Operations[1].ExpectedRevision = ""
		assertProposalInvalidAt(t, p.Validate(), "/operations/1/expectedRevision")

		// Archive with non-canonical expectedRevision rejected.
		p = samplePendingProposal()
		p.Operations[1].ExpectedRevision = "01"
		assertProposalInvalidAt(t, p.Validate(), "/operations/1/expectedRevision")

		// Save without payload rejected.
		p = samplePendingProposal()
		p.Operations[0].Payload = nil
		assertProposalInvalidAt(t, p.Validate(), "/operations/0/payload")

		// Save with non-object, duplicate-key, or trailing-token payload rejected.
		badPayloads := []struct {
			raw     string
			wantPtr string
		}{
			{`[]`, "/operations/0/payload"},
			{`"hello"`, "/operations/0/payload"},
			{`123`, "/operations/0/payload"},
			{`null`, "/operations/0/payload"},
			{`{"a":1,"a":2}`, "/operations/0/payload/a"},
			{`{"a":1}{"b":2}`, "/operations/0/payload"},
		}
		for _, tc := range badPayloads {
			p = samplePendingProposal()
			p.Operations[0].Payload = json.RawMessage(tc.raw)
			assertProposalInvalidAt(t, p.Validate(), tc.wantPtr)
		}

		// TargetRef domain mismatch rejected.
		p = samplePendingProposal()
		p.Operations[0].TargetRef.Domain = "document-ref"
		assertProposalInvalidAt(t, p.Validate(), "/operations/0/targetRef/domain")

		// TargetRef wrong keyParts arity rejected.
		p = samplePendingProposal()
		p.Operations[0].TargetRef.KeyParts = []string{"trust-family", "extra"}
		assertProposalInvalidAt(t, p.Validate(), "/operations/0/targetRef/keyParts")

		// Household mandate non-default keyPart rejected.
		p = samplePendingProposal()
		p.Operations[0] = ChangeProposalOperation{
			Op:        ChangeProposalOpSaveHouseholdMandate,
			TargetRef: AuditLogTargetRef{Domain: "household-mandate", KeyParts: []string{"custom"}},
			Payload:   json.RawMessage(`{}`),
		}
		assertProposalInvalidAt(t, p.Validate(), "/operations/0/targetRef/keyParts/0")

		// Ownership edge invalid AssetRef rejected.
		p = samplePendingProposal()
		p.Operations[0] = ChangeProposalOperation{
			Op:        ChangeProposalOpSaveOwnershipEdge,
			TargetRef: AuditLogTargetRef{Domain: "ownership-edge", KeyParts: []string{"not-an-asset-ref"}},
			Payload:   json.RawMessage(`{}`),
		}
		assertProposalInvalidAt(t, p.Validate(), "/operations/0/targetRef/keyParts/0")

		// C10 targetRef ID syntax and domain matching rejected.
		c10BadIDs := []struct {
			op     string
			domain string
			badID  string
		}{
			{ChangeProposalOpSaveHouseholdGoal, "household-goal", "-bad-goal"},
			{ChangeProposalOpSaveHouseholdGoal, "household-goal", "goal with space"},
			{ChangeProposalOpSaveLifeEvent, "household-life-event", "ev/slash"},
			{ChangeProposalOpSaveBaselinePlan, "baseline-plan", strings.Repeat("a", 65)},
		}
		for _, tc := range c10BadIDs {
			p = samplePendingProposal()
			p.Operations[0] = ChangeProposalOperation{
				Op:        tc.op,
				TargetRef: AuditLogTargetRef{Domain: tc.domain, KeyParts: []string{tc.badID}},
				Payload:   json.RawMessage(`{}`),
			}
			assertProposalInvalidAt(t, p.Validate(), "/operations/0/targetRef/keyParts/0")
		}
		for _, tc := range []struct {
			op       string
			wrongDom string
		}{
			{ChangeProposalOpSaveHouseholdGoal, "baseline-plan"},
			{ChangeProposalOpArchiveLifeEvent, "household-goal"},
			{ChangeProposalOpArchiveBaselinePlan, "household-life-event"},
		} {
			p = samplePendingProposal()
			op := ChangeProposalOperation{
				Op:        tc.op,
				TargetRef: AuditLogTargetRef{Domain: tc.wrongDom, KeyParts: []string{"id-1"}},
			}
			if IsChangeProposalArchiveOp(tc.op) {
				op.ExpectedRevision = RevisionFromInt64(1)
			} else {
				op.Payload = json.RawMessage(`{"id":"id-1"}`)
			}
			p.Operations[0] = op
			assertProposalInvalidAt(t, p.Validate(), "/operations/0/targetRef/domain")
		}

		// C10 archive operations require expectedRevision and forbid payload.
		for _, tc := range []struct {
			op     string
			domain string
		}{
			{ChangeProposalOpArchiveHouseholdGoal, "household-goal"},
			{ChangeProposalOpArchiveLifeEvent, "household-life-event"},
			{ChangeProposalOpArchiveBaselinePlan, "baseline-plan"},
		} {
			p = samplePendingProposal()
			p.Operations[0] = ChangeProposalOperation{
				Op:        tc.op,
				TargetRef: AuditLogTargetRef{Domain: tc.domain, KeyParts: []string{"rec-1"}},
			}
			assertProposalInvalidAt(t, p.Validate(), "/operations/0/expectedRevision")

			p = samplePendingProposal()
			p.Operations[0] = ChangeProposalOperation{
				Op:               tc.op,
				TargetRef:        AuditLogTargetRef{Domain: tc.domain, KeyParts: []string{"rec-1"}},
				ExpectedRevision: RevisionFromInt64(1),
				Payload:          json.RawMessage(`{"id":"rec-1"}`),
			}
			assertProposalInvalidAt(t, p.Validate(), "/operations/0/payload")
		}

		// Invalid civil date on operation rejected.
		p = samplePendingProposal()
		p.Operations[0].EffectiveAt = "2026-02-30"
		assertProposalInvalidAt(t, p.Validate(), "/operations/0/effectiveAt")
	})
}

func TestChangeProposalValidationTerminalMetadataAndTimestamps(t *testing.T) {
	t.Run("ID bounds and syntax", func(t *testing.T) {
		if err := ValidateChangeProposalID("a"); err != nil {
			t.Fatalf("1-byte ID should be valid: %v", err)
		}
		if err := ValidateChangeProposalID(strings.Repeat("a", 64)); err != nil {
			t.Fatalf("64-byte ID should be valid: %v", err)
		}
		for _, badID := range []string{"", strings.Repeat("a", 65), "-leading-dash", "has space", "bad/slash"} {
			p := samplePendingProposal()
			p.ID = badID
			assertProposalInvalidAt(t, p.Validate(), "/id")
		}
	})

	t.Run("pending forbids all terminal metadata", func(t *testing.T) {
		p := samplePendingProposal()
		p.ApprovedBy = []string{"person-alex"}
		assertProposalInvalidAt(t, p.Validate(), "/approvedBy")

		p = samplePendingProposal()
		p.CommittedAt = "2026-06-15T15:00:00Z"
		assertProposalInvalidAt(t, p.Validate(), "/committedAt")

		p = samplePendingProposal()
		p.CommittedRevisions = sampleCommittedProposal().CommittedRevisions
		assertProposalInvalidAt(t, p.Validate(), "/committedRevisions")

		p = samplePendingProposal()
		p.RejectedBy = "person-alex"
		assertProposalInvalidAt(t, p.Validate(), "/rejectedBy")

		p = samplePendingProposal()
		p.RejectedAt = "2026-06-15T15:00:00Z"
		assertProposalInvalidAt(t, p.Validate(), "/rejectedAt")

		p = samplePendingProposal()
		p.RejectionReason = "No"
		assertProposalInvalidAt(t, p.Validate(), "/rejectionReason")
	})

	t.Run("committed requires approvedBy, committedAt, committedRevisions and forbids rejected metadata", func(t *testing.T) {
		p := sampleCommittedProposal()
		p.ApprovedBy = nil
		assertProposalInvalidAt(t, p.Validate(), "/approvedBy")

		p = sampleCommittedProposal()
		p.ApprovedBy = []string{"person-alex", "person-alex"}
		assertProposalInvalidAt(t, p.Validate(), "/approvedBy/1")

		p = sampleCommittedProposal()
		p.ApprovedBy = make([]string, 11)
		for i := range p.ApprovedBy {
			p.ApprovedBy[i] = fmt.Sprintf("person-%02d", i)
		}
		assertProposalInvalidAt(t, p.Validate(), "/approvedBy")

		p = sampleCommittedProposal()
		p.CommittedAt = ""
		assertProposalInvalidAt(t, p.Validate(), "/committedAt")

		p = sampleCommittedProposal()
		p.CommittedAt = "2026-06-15T10:00:00Z" // precedes proposedAt
		assertProposalInvalidAt(t, p.Validate(), "/committedAt")

		p = sampleCommittedProposal()
		p.CommittedAt = "2026-06-15T15:00:00-05:00" // non-UTC
		assertProposalInvalidAt(t, p.Validate(), "/committedAt")

		p = sampleCommittedProposal()
		p.CommittedRevisions = p.CommittedRevisions[:1]
		assertProposalInvalidAt(t, p.Validate(), "/committedRevisions")

		p = sampleCommittedProposal()
		p.CommittedRevisions[1].Status = EnvelopeStatusActive // archive op must be tombstoned
		assertProposalInvalidAt(t, p.Validate(), "/committedRevisions/1/status")

		p = sampleCommittedProposal()
		p.CommittedRevisions[0].TargetRef.KeyParts = []string{"other-trust"}
		assertProposalInvalidAt(t, p.Validate(), "/committedRevisions/0/targetRef")

		p = sampleCommittedProposal()
		p.RejectedBy = "person-alex"
		assertProposalInvalidAt(t, p.Validate(), "/rejectedBy")

		p = sampleCommittedProposal()
		p.RejectedAt = "2026-06-15T16:00:00Z"
		assertProposalInvalidAt(t, p.Validate(), "/rejectedAt")

		p = sampleCommittedProposal()
		p.RejectionReason = "Conflict"
		assertProposalInvalidAt(t, p.Validate(), "/rejectionReason")
	})

	t.Run("rejected requires rejectedBy, rejectedAt and forbids committed metadata", func(t *testing.T) {
		p := sampleRejectedProposal()
		p.RejectedBy = ""
		assertProposalInvalidAt(t, p.Validate(), "/rejectedBy")

		p = sampleRejectedProposal()
		p.RejectedAt = ""
		assertProposalInvalidAt(t, p.Validate(), "/rejectedAt")

		p = sampleRejectedProposal()
		p.RejectedAt = "2026-06-15T10:00:00Z" // precedes proposedAt
		assertProposalInvalidAt(t, p.Validate(), "/rejectedAt")

		p = sampleRejectedProposal()
		p.ApprovedBy = []string{"person-alex"}
		assertProposalInvalidAt(t, p.Validate(), "/approvedBy")

		p = sampleRejectedProposal()
		p.CommittedAt = "2026-06-15T15:00:00Z"
		assertProposalInvalidAt(t, p.Validate(), "/committedAt")

		p = sampleRejectedProposal()
		p.CommittedRevisions = sampleCommittedProposal().CommittedRevisions
		assertProposalInvalidAt(t, p.Validate(), "/committedRevisions")
	})

	t.Run("preview, diff preview, and envelope version invariants", func(t *testing.T) {
		// PreviewChangeProposalRequest XOR.
		if err := (PreviewChangeProposalRequest{}).Validate(); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for empty preview request, got %v", err)
		}
		draft := StageChangeProposalRequest{
			ID:          "prop-1",
			Title:       "Title",
			ProposedBy:  "ai",
			EffectiveAt: "2026-06-15",
			Operations:  samplePendingProposal().Operations[:1],
		}
		both := PreviewChangeProposalRequest{ProposalID: "prop-1", Draft: &draft}
		assertProposalInvalidAt(t, both.Validate(), "/draft")

		// ChangeProposalDiffPreview valid/error consistency.
		opIdx := 0
		badPreview := ChangeProposalDiffPreview{
			Valid:          true,
			OperationCount: 1,
			Operations:     []ChangeProposalOperationDiff{},
			ValidationErrors: []ChangeProposalValidationError{
				{OperationIndex: &opIdx, Pointer: "/operations/0/payload", Code: "invalid_input", Message: "bad bps"},
			},
		}
		assertProposalInvalidAt(t, badPreview.Validate(), "/valid")

		badPreview2 := ChangeProposalDiffPreview{
			Valid:            false,
			OperationCount:   1,
			Operations:       []ChangeProposalOperationDiff{},
			ValidationErrors: []ChangeProposalValidationError{},
		}
		assertProposalInvalidAt(t, badPreview2.Validate(), "/validationErrors")

		// Unsorted fieldChanges rejected.
		unsortedOpDiff := ChangeProposalOperationDiff{
			Index:       0,
			Op:          ChangeProposalOpSaveDocumentRef,
			TargetRef:   AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-1"}},
			Action:      ChangeProposalActionCreate,
			EffectiveAt: "2026-06-15",
			FieldChanges: []ChangeProposalFieldChange{
				{Pointer: "/z", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`1`)},
				{Pointer: "/a", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`2`)},
			},
		}
		assertProposalInvalidAt(t, unsortedOpDiff.Validate(), "/fieldChanges/1/pointer")

		// Future schemaVersion fails closed with ErrUnsupportedSchemaVersion.
		stageRes := StageChangeProposalResult{
			Proposal: VersionedEnvelope[ChangeProposal]{
				SchemaVersion: 2,
				Revision:      RevisionFromInt64(1),
				Status:        EnvelopeStatusActive,
				EffectiveAt:   "2026-06-15",
				RecordedAt:    "2026-06-15T14:30:00Z",
				Payload:       samplePendingProposal(),
			},
			DiffPreview: ChangeProposalDiffPreview{
				Valid:          true,
				OperationCount: 2,
				Operations:     []ChangeProposalOperationDiff{},
			},
		}
		err := stageRes.Validate()
		if !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("expected ErrUnsupportedSchemaVersion, got %v", err)
		}
		assertProposalInvalidAt(t, err, "/proposal/schemaVersion")
	})
}

func TestChangeProposalValidationSecretMaterialRejection(t *testing.T) {
	secrets := []struct {
		name  string
		value string
		token string
	}{
		{
			name:  "PEM private key",
			value: "-----BEGIN PRIVATE KEY----- MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSj",
			token: "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSj",
		},
		{
			name:  "BIP-39 12-word seed phrase",
			value: "abandon ability able about above absent absorb abstract absurd abuse access accident",
			token: "abandon ability able",
		},
		{
			name:  "HD xprv key",
			value: "backup xprv9s21ZrQH143K3QTDL4LXw2F7HEK3wJUD2nW2nRk4stbPy6cq3jPPqjiChkVvvNKmPGJxWUtg6LnF5kejMRNNU3TGtRBeJgk33yuGBxrMPHi",
			token: "xprv9s21ZrQH143K3QTDL4LXw2F7HEK3wJUD2nW2nRk4stbPy6cq3jPPqjiChkVvvNKmPGJxWUtg6LnF5kejMRNNU3TGtRBeJgk33yuGBxrMPHi",
		},
		{
			name:  "256-bit hex private key",
			value: "key 0x4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318",
			token: "4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318",
		},
		{
			name:  "explicit seed phrase label",
			value: "seed phrase: stored in safe deposit box",
			token: "stored in safe deposit box",
		},
	}

	for _, sec := range secrets {
		t.Run("title_"+sec.name, func(t *testing.T) {
			p := samplePendingProposal()
			p.Title = sec.value
			err := p.Validate()
			assertProposalInvalidAt(t, err, "/title")
			if strings.Contains(err.Error(), sec.token) {
				t.Fatalf("error message echoed rejected secret token: %v", err)
			}
		})
		t.Run("summary_"+sec.name, func(t *testing.T) {
			p := samplePendingProposal()
			p.Summary = sec.value
			err := p.Validate()
			assertProposalInvalidAt(t, err, "/summary")
			if strings.Contains(err.Error(), sec.token) {
				t.Fatalf("error message echoed rejected secret token: %v", err)
			}
		})
		t.Run("proposedBy_"+sec.name, func(t *testing.T) {
			p := samplePendingProposal()
			p.ProposedBy = sec.value
			err := p.Validate()
			assertProposalInvalidAt(t, err, "/proposedBy")
			if strings.Contains(err.Error(), sec.token) {
				t.Fatalf("error message echoed rejected secret token: %v", err)
			}
		})
		t.Run("rejectionReason_"+sec.name, func(t *testing.T) {
			p := sampleRejectedProposal()
			p.RejectionReason = sec.value
			err := p.Validate()
			assertProposalInvalidAt(t, err, "/rejectionReason")
			if strings.Contains(err.Error(), sec.token) {
				t.Fatalf("error message echoed rejected secret token: %v", err)
			}
		})
		t.Run("rejectRequest_rejectionReason_"+sec.name, func(t *testing.T) {
			req := RejectChangeProposalRequest{
				ID:               "prop-1",
				ExpectedRevision: RevisionFromInt64(1),
				RejectedBy:       "person-alex",
				RejectionReason:  sec.value,
			}
			err := req.Validate()
			assertProposalInvalidAt(t, err, "/rejectionReason")
			if strings.Contains(err.Error(), sec.token) {
				t.Fatalf("error message echoed rejected secret token: %v", err)
			}
		})
	}
}

func TestChangeProposalDiffCanonicalGoldenAndDeterminism(t *testing.T) {
	t.Run("both empty returns empty non-nil slice", func(t *testing.T) {
		changes, err := computeCanonicalFieldChanges(nil, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if changes == nil || len(changes) != 0 {
			t.Fatalf("got %#v, want empty non-nil slice", changes)
		}
	})

	t.Run("create golden case", func(t *testing.T) {
		after := json.RawMessage(`{
			"id": "pol-umbrella",
			"coverageAmount": "2000000.00",
			"active": true,
			"beneficiaries": {
				"primary": [
					{"entityId": "person-alex", "bps": 6000},
					{"entityId": "person-jordan", "bps": 4000}
				]
			},
			"linkedRefs": []
		}`)
		changes, err := computeCanonicalFieldChanges(nil, after)
		if err != nil {
			t.Fatalf("computeCanonicalFieldChanges(create): %v", err)
		}
		want := []ChangeProposalFieldChange{
			{Pointer: "/active", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`true`)},
			{Pointer: "/beneficiaries/primary/0/bps", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`6000`)},
			{Pointer: "/beneficiaries/primary/0/entityId", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`"person-alex"`)},
			{Pointer: "/beneficiaries/primary/1/bps", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`4000`)},
			{Pointer: "/beneficiaries/primary/1/entityId", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`"person-jordan"`)},
			{Pointer: "/coverageAmount", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`"2000000.00"`)},
			{Pointer: "/id", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`"pol-umbrella"`)},
			{Pointer: "/linkedRefs", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`[]`)},
		}
		assertFieldChangesEqual(t, changes, want)
	})

	t.Run("archive golden case", func(t *testing.T) {
		before := json.RawMessage(`{"id":"doc-1","title":"Old Deed","tags":["estate","real-estate"]}`)
		changes, err := computeCanonicalFieldChanges(before, nil)
		if err != nil {
			t.Fatalf("computeCanonicalFieldChanges(archive): %v", err)
		}
		want := []ChangeProposalFieldChange{
			{Pointer: "/id", Kind: ChangeProposalFieldRemove, Before: json.RawMessage(`"doc-1"`)},
			{Pointer: "/tags/0", Kind: ChangeProposalFieldRemove, Before: json.RawMessage(`"estate"`)},
			{Pointer: "/tags/1", Kind: ChangeProposalFieldRemove, Before: json.RawMessage(`"real-estate"`)},
			{Pointer: "/title", Kind: ChangeProposalFieldRemove, Before: json.RawMessage(`"Old Deed"`)},
		}
		assertFieldChangesEqual(t, changes, want)
	})

	t.Run("update with nested objects, arrays, additions, removals, and type changes", func(t *testing.T) {
		before := json.RawMessage(`{
			"id": "mandate-default",
			"alertMaterialityUsd": "500.00",
			"minCashReserveMonths": 6,
			"notes": "legacy note",
			"owners": [
				{"entityId": "person-alex", "bps": 5000},
				{"entityId": "person-jordan", "bps": 5000}
			],
			"tags": ["a", "b", "c"],
			"nested": {"keep": 1, "drop": true},
			"shape": "scalar"
		}`)
		after := json.RawMessage(`{
			"id": "mandate-default",
			"alertMaterialityUsd": "750.00",
			"minCashReserveMonths": 9,
			"owners": [
				{"entityId": "person-alex", "bps": 6000},
				{"entityId": "person-jordan", "bps": 3000},
				{"entityId": "trust-family", "bps": 1000}
			],
			"tags": ["a", "b"],
			"nested": {"keep": 1, "added": "yes"},
			"shape": {"nested": 42},
			"newFlag": false
		}`)
		changes, err := computeCanonicalFieldChanges(before, after)
		if err != nil {
			t.Fatalf("computeCanonicalFieldChanges(update): %v", err)
		}
		want := []ChangeProposalFieldChange{
			{Pointer: "/alertMaterialityUsd", Kind: ChangeProposalFieldReplace, Before: json.RawMessage(`"500.00"`), After: json.RawMessage(`"750.00"`)},
			{Pointer: "/minCashReserveMonths", Kind: ChangeProposalFieldReplace, Before: json.RawMessage(`6`), After: json.RawMessage(`9`)},
			{Pointer: "/nested/added", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`"yes"`)},
			{Pointer: "/nested/drop", Kind: ChangeProposalFieldRemove, Before: json.RawMessage(`true`)},
			{Pointer: "/newFlag", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`false`)},
			{Pointer: "/notes", Kind: ChangeProposalFieldRemove, Before: json.RawMessage(`"legacy note"`)},
			{Pointer: "/owners/0/bps", Kind: ChangeProposalFieldReplace, Before: json.RawMessage(`5000`), After: json.RawMessage(`6000`)},
			{Pointer: "/owners/1/bps", Kind: ChangeProposalFieldReplace, Before: json.RawMessage(`5000`), After: json.RawMessage(`3000`)},
			{Pointer: "/owners/2/bps", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`1000`)},
			{Pointer: "/owners/2/entityId", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`"trust-family"`)},
			{Pointer: "/shape", Kind: ChangeProposalFieldReplace, Before: json.RawMessage(`"scalar"`), After: json.RawMessage(`{"nested":42}`)},
			{Pointer: "/tags/2", Kind: ChangeProposalFieldRemove, Before: json.RawMessage(`"c"`)},
		}
		assertFieldChangesEqual(t, changes, want)
	})

	t.Run("RFC 6901 escaping, multi-digit array sorting, key-order invariance, and exact large integers", func(t *testing.T) {
		// Key-order and formatting invariance.
		before := json.RawMessage("{\n  \"z\": 9007199254740993,\n  \"a/b\": \"same\",\n  \"a~b\": [1, 2]\n}")
		after := json.RawMessage(`{"a~b":[1,2],"a/b":"same","z":9007199254740993}`)
		changes, err := computeCanonicalFieldChanges(before, after)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(changes) != 0 {
			t.Fatalf("expected 0 changes for key-reordered identical JSON, got %+v", changes)
		}

		// RFC 6901 escape sort order (~0 before ~1) and >2^53 integer preservation.
		escAfter := json.RawMessage(`{"a/b":9007199254740993,"a~b":9007199254740995}`)
		escChanges, err := computeCanonicalFieldChanges(nil, escAfter)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantEsc := []ChangeProposalFieldChange{
			{Pointer: "/a~0b", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`9007199254740995`)},
			{Pointer: "/a~1b", Kind: ChangeProposalFieldAdd, After: json.RawMessage(`9007199254740993`)},
		}
		assertFieldChangesEqual(t, escChanges, wantEsc)

		// 12-element array sorted ascending by RFC 6901 pointer string.
		items := make([]string, 12)
		for i := range items {
			items[i] = strconv.Itoa(i)
		}
		arrJSON := json.RawMessage(`{"items":[` + strings.Join(items, ",") + `]}`)
		arrChanges, err := computeCanonicalFieldChanges(nil, arrJSON)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(arrChanges) != 12 {
			t.Fatalf("expected 12 changes, got %d", len(arrChanges))
		}
		for i := 1; i < len(arrChanges); i++ {
			if arrChanges[i].Pointer <= arrChanges[i-1].Pointer {
				t.Fatalf("pointers not strictly sorted ascending: %q after %q", arrChanges[i].Pointer, arrChanges[i-1].Pointer)
			}
		}

		// Byte-identical across 100 repeated runs.
		baseline, err := json.Marshal(arrChanges)
		if err != nil {
			t.Fatalf("Marshal(baseline): %v", err)
		}
		for run := 0; run < 100; run++ {
			got, err := computeCanonicalFieldChanges(nil, arrJSON)
			if err != nil {
				t.Fatalf("run %d error: %v", run, err)
			}
			encoded, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("run %d marshal error: %v", run, err)
			}
			if !bytes.Equal(baseline, encoded) {
				t.Fatalf("run %d non-deterministic diff:\n got: %s\nwant: %s", run, encoded, baseline)
			}
		}
	})

	t.Run("rejects malformed or non-object JSON inputs", func(t *testing.T) {
		badInputs := []json.RawMessage{
			json.RawMessage(`[]`),
			json.RawMessage(`"scalar"`),
			json.RawMessage(`123`),
			json.RawMessage(`null`),
			json.RawMessage(`{"a":1,"a":2}`),
			json.RawMessage(`{"a":1}{"b":2}`),
			json.RawMessage(`{invalid`),
		}
		for _, bad := range badInputs {
			if _, err := computeCanonicalFieldChanges(bad, nil); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for bad before %q, got %v", bad, err)
			}
			if _, err := computeCanonicalFieldChanges(nil, bad); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for bad after %q, got %v", bad, err)
			}
		}
	})
}

func assertFieldChangesEqual(t *testing.T, got, want []ChangeProposalFieldChange) {
	t.Helper()
	for i, fc := range got {
		if err := fc.Validate(); err != nil {
			t.Fatalf("got[%d] failed Validate(): %v (%+v)", i, err, fc)
		}
		if i > 0 && fc.Pointer <= got[i-1].Pointer {
			t.Fatalf("got not strictly sorted ascending at %d: %q <= %q", i, fc.Pointer, got[i-1].Pointer)
		}
	}
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("Marshal(got): %v", err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal(want): %v", err)
	}
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("fieldChanges mismatch:\n got: %s\nwant: %s", gotJSON, wantJSON)
	}
}
