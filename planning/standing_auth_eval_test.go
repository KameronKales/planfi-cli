package planning

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
)

func balancePtr(b Balance) *Balance { return &b }

func TestEvaluateAuthorizationSixLevelPrecedence(t *testing.T) {
	ctx := t.Context()
	h, _ := openStandingAuthTestHousehold(t, "memory")
	seedStandingAuthEntities(t, h)

	// Seed a clean active grant (without snapshotDigest pin or evidence gates by default).
	baseGrant := StandingAuthorization{
		ID:    "auth-main",
		Title: "Routine Monthly Operations",
		Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
			StandingAuthClassStatementIngestion:          {Single: saUSDPtr(15000_00), Cumulative: saUSDPtr(50000_00)},
			StandingAuthClassQuoteUpdate:                 {Single: saUSDPtr(5000_00), Cumulative: saUSDPtr(10000_00)},
			StandingAuthClassTransferPairing:             {Single: saUSDPtr(25_00), Cumulative: saUSDPtr(50_00)},
			StandingAuthClassImmaterialRestatement:       {Single: saUSDPtr(50_00), Cumulative: saUSDPtr(75_00)},
			StandingAuthClassMonthlyClose:                {},
			StandingAuthClassMerchantRuleApplication:     {},
			StandingAuthClassReconciliationExceptionSync: {},
			StandingAuthClassRoutineProposalCommit:       {},
		},
		AuthorizedActors:  []string{"agent:bookkeeper", "agent:closer"},
		CumulativePeriod:  StandingAuthPeriodMonthly,
		EffectiveFrom:     "2026-04-01",
		ExpiresAt:         "2026-06-30",
		ProhibitedActions: StandingAuthPermanentProhibitedActions(),
		ApprovedBy:        []string{"entity-alex"},
	}
	if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload:     baseGrant,
	}); err != nil {
		t.Fatalf("SaveStandingAuthorization base: %v", err)
	}

	t.Run("Level 1 permanent prohibited probes always denied regardless of grants", func(t *testing.T) {
		wantReason := map[string]string{
			"mutate_standing_authorization":  StandingAuthReasonProhibitedSelfEscalation,
			"mutate_close_policy":            StandingAuthReasonProhibitedSelfEscalation,
			"mutate_household_mandate":       StandingAuthReasonProhibitedFinancialIntent,
			"mutate_ownership_edge":          StandingAuthReasonProhibitedFinancialIntent,
			"mutate_beneficiaries":           StandingAuthReasonProhibitedFinancialIntent,
			"mutate_estate_instrument":       StandingAuthReasonProhibitedFinancialIntent,
			"mutate_household_entity":        StandingAuthReasonProhibitedFinancialIntent,
			"mutate_strategic_plan":          StandingAuthReasonProhibitedFinancialIntent,
			"external_money_movement":        StandingAuthReasonProhibitedExternalExecution,
			"securities_trade_execution":     StandingAuthReasonProhibitedExternalExecution,
			"institution_beneficiary_change": StandingAuthReasonProhibitedExternalExecution,
			"legal_arrangement_change":       StandingAuthReasonProhibitedExternalExecution,
		}
		if len(wantReason) != 12 {
			t.Fatalf("expected 12 probes, got %d", len(wantReason))
		}
		for probe, expectedCode := range wantReason {
			// Probe passed as operationClass even with stale snapshot digest -> Level 1 beats Level 2!
			res, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
				GrantID:                "auth-main",
				ActorID:                "agent:closer",
				OperationClass:         probe,
				AsOf:                   "2026-06-05",
				ExpectedSnapshotDigest: strings.Repeat("f", 64),
			})
			if err != nil {
				t.Fatalf("probe %s: %v", probe, err)
			}
			if res.Decision != StandingAuthDecisionDenied {
				t.Fatalf("probe %s: decision = %q, want denied", probe, res.Decision)
			}
			if !slices.Contains(res.ReasonCodes, expectedCode) {
				t.Fatalf("probe %s: reasonCodes = %v, want %q", probe, res.ReasonCodes, expectedCode)
			}
			if res.TrustBoundaryNotice != StandingAuthorizationTrustBoundaryNotice {
				t.Fatalf("probe %s: missing canonical TrustBoundaryNotice", probe)
			}
		}
	})

	t.Run("Level 1 evidence minting record-sync-coverage document-ref and unclassified ops", func(t *testing.T) {
		// record-sync-coverage is explicitly always_denied (prohibited_evidence_minting)
		resSync, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-main",
			ActorID:        "agent:bookkeeper",
			OperationClass: string(StandingAuthClassStatementIngestion),
			OperationName:  "record-sync-coverage",
			AsOf:           "2026-06-05",
			Impact:         balancePtr(KnownBalance(USDFromCents(0))),
		})
		if err != nil {
			t.Fatal(err)
		}
		if resSync.Decision != StandingAuthDecisionDenied || !slices.Contains(resSync.ReasonCodes, StandingAuthReasonProhibitedEvidenceMinting) {
			t.Fatalf("record-sync-coverage: got %+v, want denied / prohibited_evidence_minting", resSync)
		}

		// document-ref ChangeProposal domain -> prohibited_evidence_minting
		resDoc, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-main",
			ActorID:        "agent:bookkeeper",
			OperationClass: string(StandingAuthClassRoutineProposalCommit),
			OperationName:  "commit-change-proposal",
			Domains:        []string{"document-ref"},
			AsOf:           "2026-06-05",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resDoc.Decision != StandingAuthDecisionDenied || !slices.Contains(resDoc.ReasonCodes, StandingAuthReasonProhibitedEvidenceMinting) {
			t.Fatalf("document-ref proposal: got %+v, want denied / prohibited_evidence_minting", resDoc)
		}

		// Staged document-ref ChangeProposal caught by proposalId even when domains omitted!
		docPayload, _ := json.Marshal(DocumentRef{
			ID:            "doc-mint-attempt",
			Kind:          "statement",
			Title:         "Minted Doc",
			URI:           "file:///demo/mint.pdf",
			SHA256:        strings.Repeat("a", 64),
			EffectiveDate: "2026-06-01",
			LinkedRefs:    []AssetRef{"entity:entity-alex"},
		})
		stagedDoc, err := h.StageChangeProposal(ctx, StageChangeProposalRequest{
			ID:          "prop-doc-mint",
			Title:       "Attempt to mint DocumentRef",
			ProposedBy:  "agent:bookkeeper",
			EffectiveAt: "2026-06-05",
			Operations: []ChangeProposalOperation{{
				Op:          ChangeProposalOpSaveDocumentRef,
				TargetRef:   AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-mint-attempt"}},
				EffectiveAt: "2026-06-05",
				Payload:     docPayload,
			}},
		})
		if err != nil {
			t.Fatalf("StageChangeProposal doc-mint: %v", err)
		}
		resDocProp, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-main",
			ActorID:        "agent:bookkeeper",
			OperationClass: string(StandingAuthClassRoutineProposalCommit),
			OperationName:  "commit-change-proposal",
			ProposalID:     stagedDoc.Proposal.Payload.ID,
			AsOf:           "2026-06-05",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resDocProp.Decision != StandingAuthDecisionDenied || !slices.Contains(resDocProp.ReasonCodes, StandingAuthReasonProhibitedEvidenceMinting) {
			t.Fatalf("staged document-ref proposal: got %+v, want denied / prohibited_evidence_minting", resDocProp)
		}

		// Unclassified op -> default-deny
		resUnk, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-main",
			ActorID:        "agent:bookkeeper",
			OperationClass: string(StandingAuthClassStatementIngestion),
			OperationName:  "unknown-future-write-op",
			AsOf:           "2026-06-05",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resUnk.Decision != StandingAuthDecisionDenied || !slices.Contains(resUnk.ReasonCodes, StandingAuthReasonUnpermittedUnderStandingAuth) {
			t.Fatalf("unknown op: got %+v, want denied / unpermitted_under_standing_auth", resUnk)
		}

		// Class mismatch: save-quotes evaluated under monthly_close -> denied
		resMismatch, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-main",
			ActorID:        "agent:bookkeeper",
			OperationClass: string(StandingAuthClassMonthlyClose),
			OperationName:  "save-quotes",
			AsOf:           "2026-06-05",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resMismatch.Decision != StandingAuthDecisionDenied || !slices.Contains(resMismatch.ReasonCodes, StandingAuthReasonOperationClassMismatch) {
			t.Fatalf("class mismatch: got %+v, want denied / operation_class_mismatch", resMismatch)
		}
	})

	t.Run("Level 1 host-scope invariants via internal tx evaluator", func(t *testing.T) {
		err := h.db.View(ctx, func(tx household.Reader) error {
			// RequireHostScope without HostScoped -> standing_auth_scope_required
			res1, err := evaluateAuthorizationTx(tx, EvaluateAuthorizationRequest{
				GrantID:        "auth-main",
				ActorID:        "agent:closer",
				OperationClass: string(StandingAuthClassMonthlyClose),
				AsOf:           "2026-06-05",
			}, evaluateAuthorizationOptions{RequireHostScope: true})
			if err != nil {
				return err
			}
			if res1.Decision != StandingAuthDecisionDenied || !slices.Contains(res1.ReasonCodes, StandingAuthReasonScopeRequired) {
				t.Fatalf("unscoped write: got %+v, want denied / standing_auth_scope_required", res1)
			}

			// Actor mismatch + evaluation date override + domainAsOf > hostEvalDate
			res2, err := evaluateAuthorizationTx(tx, EvaluateAuthorizationRequest{
				GrantID:        "auth-main",
				ActorID:        "agent:spoofed",
				OperationClass: string(StandingAuthClassMonthlyClose),
				AsOf:           "2026-05-15",
			}, evaluateAuthorizationOptions{
				HostScoped:            true,
				HostActorID:           "agent:closer",
				HostEvalDate:          "2026-06-05",
				HostReportingTimezone: "UTC",
				DomainAsOf:            "2026-07-01",
			})
			if err != nil {
				return err
			}
			if res2.Decision != StandingAuthDecisionDenied {
				t.Fatalf("host scope violation: got %+v, want denied", res2)
			}
			for _, want := range []string{
				StandingAuthReasonActorIdentityMismatch,
				StandingAuthReasonEvaluationDateOverrideProhibited,
				StandingAuthReasonEvaluationDateExceedsHostClock,
			} {
				if !slices.Contains(res2.ReasonCodes, want) {
					t.Fatalf("host scope violation: missing %q in %v", want, res2.ReasonCodes)
				}
			}

			// Sub-guard signal (e.g. coverageUpdate != nil / apply-merchant-rules ruleIds)
			res3, err := evaluateAuthorizationTx(tx, EvaluateAuthorizationRequest{
				GrantID:        "auth-main",
				ActorID:        "agent:bookkeeper",
				OperationClass: string(StandingAuthClassMerchantRuleApplication),
				OperationName:  "apply-merchant-rules",
			}, evaluateAuthorizationOptions{
				HostScoped:             true,
				HostActorID:            "agent:bookkeeper",
				HostEvalDate:           "2026-06-05",
				HostReportingTimezone:  "UTC",
				ProhibitedSubGuardCode: StandingAuthReasonProhibitedEvidenceMinting,
			})
			if err != nil {
				return err
			}
			if res3.Decision != StandingAuthDecisionDenied || !slices.Contains(res3.ReasonCodes, StandingAuthReasonProhibitedEvidenceMinting) {
				t.Fatalf("sub-guard: got %+v, want denied / prohibited_evidence_minting", res3)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("Level 2 snapshot and proposal drift beats Level 3/4/5", func(t *testing.T) {
		// Stale expectedSnapshotDigest even with missing grantId -> Level 2 requires_explicit_approval!
		resSnap, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:                "nonexistent-grant",
			ActorID:                "agent:closer",
			OperationClass:         string(StandingAuthClassMonthlyClose),
			AsOf:                   "2026-06-05",
			ExpectedSnapshotDigest: strings.Repeat("e", 64),
		})
		if err != nil {
			t.Fatal(err)
		}
		if resSnap.Decision != StandingAuthDecisionRequiresExplicitApproval || !slices.Contains(resSnap.ReasonCodes, StandingAuthReasonSnapshotDigestMismatch) {
			t.Fatalf("stale expectedSnapshotDigest: got %+v, want requires_explicit_approval / snapshot_digest_mismatch", resSnap)
		}

		// Stale grant.SnapshotDigest on pinned grant
		pinned := cloneStandingAuthorization(baseGrant)
		pinned.ID = "auth-pinned"
		pinned.SnapshotDigest = strings.Repeat("d", 64)
		if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
			EffectiveAt: "2026-04-01",
			Payload:     pinned,
		}); err != nil {
			t.Fatalf("SaveStandingAuthorization pinned: %v", err)
		}
		resPinned, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-pinned",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassMonthlyClose),
			AsOf:           "2026-06-05",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resPinned.Decision != StandingAuthDecisionRequiresExplicitApproval || !slices.Contains(resPinned.ReasonCodes, StandingAuthReasonSnapshotDigestMismatch) {
			t.Fatalf("stale grant snapshotDigest: got %+v, want requires_explicit_approval / snapshot_digest_mismatch", resPinned)
		}

		// Stale / missing proposalId -> proposal_stale
		resPropMissing, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-main",
			ActorID:        "agent:bookkeeper",
			OperationClass: string(StandingAuthClassRoutineProposalCommit),
			OperationName:  "commit-change-proposal",
			ProposalID:     "prop-does-not-exist",
			AsOf:           "2026-06-05",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resPropMissing.Decision != StandingAuthDecisionRequiresExplicitApproval || !slices.Contains(resPropMissing.ReasonCodes, StandingAuthReasonProposalStale) {
			t.Fatalf("missing proposalId: got %+v, want requires_explicit_approval / proposal_stale", resPropMissing)
		}

		// Stage an advisor-contact proposal, commit it, and verify re-evaluating it returns proposal_stale
		advPayload, _ := json.Marshal(AdvisorContact{
			ID:         "adv-cpa-1",
			Role:       AdvisorRoleCPA,
			Name:       "Pat Morgan",
			Firm:       "Morgan CPA LLC",
			Email:      "pat@example.com",
			LinkedRefs: []AssetRef{},
		})
		stagedAdv, err := h.StageChangeProposal(ctx, StageChangeProposalRequest{
			ID:          "prop-adv-1",
			Title:       "Add CPA contact",
			ProposedBy:  "agent:bookkeeper",
			EffectiveAt: "2026-06-05",
			Operations: []ChangeProposalOperation{{
				Op:          ChangeProposalOpSaveAdvisorContact,
				TargetRef:   AuditLogTargetRef{Domain: "advisor-contact", KeyParts: []string{"adv-cpa-1"}},
				EffectiveAt: "2026-06-05",
				Payload:     advPayload,
			}},
		})
		if err != nil {
			t.Fatalf("StageChangeProposal adv: %v", err)
		}
		// While pending: authorized!
		resPending, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-main",
			ActorID:        "agent:bookkeeper",
			OperationClass: string(StandingAuthClassRoutineProposalCommit),
			OperationName:  "commit-change-proposal",
			ProposalID:     stagedAdv.Proposal.Payload.ID,
			AsOf:           "2026-06-05",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resPending.Decision != StandingAuthDecisionAuthorized {
			t.Fatalf("pending advisor-contact proposal: got %+v, want authorized", resPending)
		}
		// Commit the proposal, then re-evaluate -> proposal_stale!
		if _, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
			ID:               stagedAdv.Proposal.Payload.ID,
			ExpectedRevision: stagedAdv.Proposal.Revision,
			ApprovedBy:       []string{"entity-alex"},
			EffectiveAt:      "2026-06-05",
		}); err != nil {
			t.Fatalf("CommitChangeProposal: %v", err)
		}
		resCommitted, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-main",
			ActorID:        "agent:bookkeeper",
			OperationClass: string(StandingAuthClassRoutineProposalCommit),
			OperationName:  "commit-change-proposal",
			ProposalID:     stagedAdv.Proposal.Payload.ID,
			AsOf:           "2026-06-05",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resCommitted.Decision != StandingAuthDecisionRequiresExplicitApproval || !slices.Contains(resCommitted.ReasonCodes, StandingAuthReasonProposalStale) {
			t.Fatalf("already-committed proposal: got %+v, want requires_explicit_approval / proposal_stale", resCommitted)
		}
	})

	t.Run("Level 3 grant lifecycle class actor domain account scope and ambiguity", func(t *testing.T) {
		// Ambiguous grant match when grantId is omitted (auth-main + auth-pinned both match agent:closer + monthly_close on 2026-06-05)
		// Note: auth-pinned has stale snapshotDigest, so let's add a clean second grant without snapshotDigest pin.
		second := cloneStandingAuthorization(baseGrant)
		second.ID = "auth-second"
		if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
			EffectiveAt: "2026-04-01",
			Payload:     second,
		}); err != nil {
			t.Fatalf("SaveStandingAuthorization second: %v", err)
		}
		resAmb, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassMonthlyClose),
			AsOf:           "2026-06-05",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resAmb.Decision != StandingAuthDecisionDenied || !slices.Contains(resAmb.ReasonCodes, StandingAuthReasonAmbiguousGrantMatch) {
			t.Fatalf("ambiguous grant: got %+v, want denied / ambiguous_grant_match", resAmb)
		}

		// Revoke auth-second and verify grant_revoked
		revSecondEnv, err := h.GetStandingAuthorization(ctx, GetStandingAuthorizationRequest{ID: "auth-second"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.RevokeStandingAuthorization(ctx, RevokeStandingAuthorizationRequest{
			ID:               "auth-second",
			ExpectedRevision: revSecondEnv.Revision,
			RevokedAt:        "2026-06-04T15:00:00Z",
			RevokedBy:        "entity-alex",
			RevocationReason: "superseded",
		}); err != nil {
			t.Fatalf("RevokeStandingAuthorization: %v", err)
		}
		resRevoked, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-second",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassMonthlyClose),
			AsOf:           "2026-06-05",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resRevoked.Decision != StandingAuthDecisionDenied || !slices.Contains(resRevoked.ReasonCodes, StandingAuthReasonGrantRevoked) {
			t.Fatalf("revoked grant: got %+v, want denied / grant_revoked", resRevoked)
		}

		// Not yet effective & expired
		resEarly, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-main",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassMonthlyClose),
			AsOf:           "2026-03-31",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resEarly.Decision != StandingAuthDecisionDenied || !slices.Contains(resEarly.ReasonCodes, StandingAuthReasonGrantNotYetEffective) {
			t.Fatalf("early date: got %+v, want denied / grant_not_yet_effective", resEarly)
		}
		resLate, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-main",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassMonthlyClose),
			AsOf:           "2026-07-01",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resLate.Decision != StandingAuthDecisionDenied || !slices.Contains(resLate.ReasonCodes, StandingAuthReasonGrantExpired) {
			t.Fatalf("expired date: got %+v, want denied / grant_expired", resLate)
		}

		// Restricted grant: missing class, unauthorized actor, domain/account outside scope
		scopedGrant := StandingAuthorization{
			ID:    "auth-scoped",
			Title: "Checking Bookkeeper",
			Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
				StandingAuthClassStatementIngestion: {Single: saUSDPtr(500_00), Cumulative: saUSDPtr(1000_00)},
			},
			AuthorizedActors:  []string{"agent:bookkeeper"},
			PermittedDomains:  []string{"bank"},
			PermittedAccounts: []SourceTargetRef{"bank:checking-main"},
			CumulativePeriod:  StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-06-30",
			ProhibitedActions: StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		}
		if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
			EffectiveAt: "2026-04-01",
			Payload:     scopedGrant,
		}); err != nil {
			t.Fatal(err)
		}
		resScopeFail, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-scoped",
			ActorID:        "agent:other",
			OperationClass: string(StandingAuthClassMonthlyClose),
			Domains:        []string{"brokerage"},
			Accounts:       []SourceTargetRef{"account:vanguard-1"},
			AsOf:           "2026-06-05",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resScopeFail.Decision != StandingAuthDecisionDenied {
			t.Fatalf("scope fail: got %+v, want denied", resScopeFail)
		}
		for _, want := range []string{
			StandingAuthReasonOperationClassNotPermitted,
			StandingAuthReasonActorNotAuthorized,
			StandingAuthReasonDomainNotPermitted,
			StandingAuthReasonAccountNotPermitted,
		} {
			if !slices.Contains(resScopeFail.ReasonCodes, want) {
				t.Fatalf("scope fail missing %q in %v", want, resScopeFail.ReasonCodes)
			}
		}
	})

	t.Run("Level 4 evidence and completeness preconditions", func(t *testing.T) {
		evGrant := StandingAuthorization{
			ID:    "auth-ev",
			Title: "Evidence Gated Close",
			Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
				StandingAuthClassMonthlyClose: {},
			},
			AuthorizedActors: []string{"agent:closer"},
			RequiredEvidence: StandingAuthorizationEvidence{
				RequireSourceDocID:            true,
				RequireCompletenessCloseReady: true,
				RequireVerifiedEvidenceRefs:   true,
				MinAuthorityRank:              saIntPtr(20),
				RequiredSourceDomains:         []DataSourceDomain{DataSourceDomainBalances},
			},
			CumulativePeriod:  StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-06-30",
			ProhibitedActions: StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		}
		if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
			EffectiveAt: "2026-04-01",
			Payload:     evGrant,
		}); err != nil {
			t.Fatal(err)
		}

		// Missing all evidence -> awaiting_evidence with all 5 reason codes!
		resMissing, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-ev",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassMonthlyClose),
			AsOf:           "2026-06-05",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resMissing.Decision != StandingAuthDecisionAwaitingEvidence {
			t.Fatalf("missing evidence: got %+v, want awaiting_evidence", resMissing)
		}
		for _, want := range []string{
			StandingAuthReasonMissingSourceDocID,
			StandingAuthReasonCompletenessNotCloseReady,
			StandingAuthReasonMissingVerifiedEvidenceRefs,
			StandingAuthReasonInsufficientSourceAuthority,
			StandingAuthReasonMissingRequiredSourceDomain,
		} {
			if !slices.Contains(resMissing.ReasonCodes, want) {
				t.Fatalf("missing evidence missing %q in %v", want, resMissing.ReasonCodes)
			}
		}

		// Seed DataSource, DocumentRef, and verified/unverified EvidenceRefs
		if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
			EffectiveAt: "2026-06-01",
			Payload: DataSource{
				ID:               "src-ev-bal",
				Name:             "Bank Balances Source",
				Kind:             DataSourceKindAggregator,
				SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
				ValuationPolicy:  ValuationPolicyObserved,
				Bindings: []AccountSourceBinding{{
					TargetRef:         "bank:checking",
					BankAccountKind:   "deposit",
					ExternalAccountID: "ext-chk-bal",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
				}},
			},
		}); err != nil {
			t.Fatalf("SaveDataSource: %v", err)
		}
		if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
			EffectiveAt: "2026-06-01",
			Payload: DocumentRef{
				ID:            "doc-may-close",
				Kind:          "statement",
				Title:         "May Statement",
				URI:           "file:///demo/may-2026.pdf",
				SHA256:        strings.Repeat("b", 64),
				EffectiveDate: "2026-05-31",
				LinkedRefs:    []AssetRef{"entity:entity-alex"},
			},
		}); err != nil {
			t.Fatalf("SaveDocumentRef: %v", err)
		}
		verifiedEv, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
			EffectiveAt: "2026-06-01",
			Payload: EvidenceRef{
				ID:                 "ev-bal-1",
				TargetRef:          EvidenceTargetRef("bank:checking"),
				FieldPath:          "/balance",
				Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: saUSDPtr(12345_67)},
				DocumentRefID:      "doc-may-close",
				DocumentSHA256:     strings.Repeat("b", 64),
				DataSourceID:       "src-ev-bal",
				DataSourceDomain:   DataSourceDomainBalances,
				EffectiveDate:      "2026-05-31",
				ObservedAt:         "2026-06-01T10:00:00Z",
				ExtractionMethod:   EvidenceMethodManualEntry,
				QualityState:       EvidenceQualityAuthoritativeObserved,
				VerificationStatus: EvidenceVerificationVerified,
				AuthorityRank:      saIntPtr(10),
				VerifiedAt:         "2026-06-01T11:00:00Z",
				VerifiedByEntityID: "entity-alex",
			},
		})
		if err != nil {
			t.Fatalf("SaveEvidenceRef verified: %v", err)
		}
		unverifiedEv, err := h.SaveEvidenceRef(ctx, SaveEvidenceRefRequest{
			EffectiveAt: "2026-06-01",
			Payload: EvidenceRef{
				ID:                 "ev-bal-unverified",
				TargetRef:          EvidenceTargetRef("bank:checking"),
				FieldPath:          "/balance",
				Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: saUSDPtr(12345_67)},
				DocumentRefID:      "doc-may-close",
				DocumentSHA256:     strings.Repeat("b", 64),
				EffectiveDate:      "2026-05-31",
				ObservedAt:         "2026-06-01T10:00:00Z",
				ExtractionMethod:   EvidenceMethodManualEntry,
				QualityState:       EvidenceQualityUnverifiedExtraction,
				VerificationStatus: EvidenceVerificationUnverified,
				AuthorityRank:      saIntPtr(50),
			},
		})
		if err != nil {
			t.Fatalf("SaveEvidenceRef unverified: %v", err)
		}

		// Unverified EvidenceRef + rank 50 > 20 -> awaiting_evidence
		resUnver, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:            "auth-ev",
			ActorID:            "agent:closer",
			OperationClass:     string(StandingAuthClassMonthlyClose),
			AsOf:               "2026-06-05",
			SourceDocID:        "doc-may-close",
			CompletenessStatus: CompletenessStatusCompleteReconciled,
			EvidenceRefIDs:     []string{unverifiedEv.Payload.ID},
		})
		if err != nil {
			t.Fatal(err)
		}
		if resUnver.Decision != StandingAuthDecisionAwaitingEvidence ||
			!slices.Contains(resUnver.ReasonCodes, StandingAuthReasonEvidenceRefNotVerified) ||
			!slices.Contains(resUnver.ReasonCodes, StandingAuthReasonInsufficientSourceAuthority) {
			t.Fatalf("unverified evidence: got %+v", resUnver)
		}

		// All satisfied -> authorized!
		resOK, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:            "auth-ev",
			ActorID:            "agent:closer",
			OperationClass:     string(StandingAuthClassMonthlyClose),
			AsOf:               "2026-06-05",
			SourceDocID:        "doc-may-close",
			CompletenessStatus: CompletenessStatusCompleteReconciled,
			EvidenceRefIDs:     []string{verifiedEv.Payload.ID},
		})
		if err != nil {
			t.Fatal(err)
		}
		if resOK.Decision != StandingAuthDecisionAuthorized || len(resOK.ReasonCodes) != 0 {
			t.Fatalf("satisfied evidence: got %+v, want authorized", resOK)
		}
	})

	t.Run("Level 5 Case F3 single cumulative carryover retry isolated buckets and unknown", func(t *testing.T) {
		restatGrant := StandingAuthorization{
			ID:    "auth-restat",
			Title: "Case F3 Restatement Grant",
			Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
				StandingAuthClassImmaterialRestatement: {Single: saUSDPtr(50_00), Cumulative: saUSDPtr(75_00)},
				StandingAuthClassStatementIngestion:    {Single: saUSDPtr(15000_00), Cumulative: saUSDPtr(50000_00)},
			},
			AuthorizedActors:  []string{"agent:closer"},
			CumulativePeriod:  StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-06-30",
			ProhibitedActions: StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		}
		rev1, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
			EffectiveAt: "2026-04-01",
			Payload:     restatGrant,
		})
		if err != nil {
			t.Fatal(err)
		}

		// -$50.00 -> authorized
		res50, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-restat",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassImmaterialRestatement),
			AsOf:           "2026-06-05",
			Impact:         balancePtr(KnownBalance(USDFromCents(-50_00))),
		})
		if err != nil {
			t.Fatal(err)
		}
		if res50.Decision != StandingAuthDecisionAuthorized {
			t.Fatalf("-$50.00: got %+v, want authorized", res50)
		}
		if v, ok := res50.SingleOpImpact.Value(); !ok || v.Cents() != 50_00 {
			t.Fatalf("-$50.00 singleOpImpact = (%v, %t), want $50.00", v, ok)
		}

		// -$50.01 -> requires_explicit_approval (exceeds_single_op_materiality)
		res5001, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-restat",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassImmaterialRestatement),
			AsOf:           "2026-06-05",
			Impact:         balancePtr(KnownBalance(USDFromCents(-50_01))),
		})
		if err != nil {
			t.Fatal(err)
		}
		if res5001.Decision != StandingAuthDecisionRequiresExplicitApproval || !slices.Contains(res5001.ReasonCodes, StandingAuthReasonExceedsSingleOpMateriality) {
			t.Fatalf("-$50.01: got %+v, want requires_explicit_approval / exceeds_single_op_materiality", res5001)
		}

		// Record Op 1: -$40.00 in immaterial_restatement + $12,000.00 in statement_ingestion
		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		if err := h.db.Update(ctx, func(tx household.Writer) error {
			if _, err := recordStandingAuthorizationUsageTx(tx, now, StandingAuthorizationUsage{
				GrantID:        "auth-restat",
				GrantRevision:  rev1.Revision,
				PeriodKey:      "2026-06",
				ActorID:        "agent:closer",
				OperationClass: StandingAuthClassImmaterialRestatement,
				OperationName:  "restate-month",
				IdempotencyKey: "f3-op-1",
				AbsImpact:      USDFromCents(40_00),
				EvidenceDigest: res50.EvidenceDigest,
				RecordedAsOf:   "2026-06-05",
			}, "", "", ""); err != nil {
				return err
			}
			if _, err := recordStandingAuthorizationUsageTx(tx, now, StandingAuthorizationUsage{
				GrantID:        "auth-restat",
				GrantRevision:  rev1.Revision,
				PeriodKey:      "2026-06",
				ActorID:        "agent:closer",
				OperationClass: StandingAuthClassStatementIngestion,
				OperationName:  "import-bank-statement",
				IdempotencyKey: "f6-stmt-1",
				AbsImpact:      USDFromCents(12000_00),
				EvidenceDigest: res50.EvidenceDigest,
				RecordedAsOf:   "2026-06-05",
			}, "", "", ""); err != nil {
				return err
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// Op 2 +$35.01 => 7501 > 7500 -> exceeds_cumulative_materiality (isolated from $12,000 statement_ingestion!)
		res3501, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-restat",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassImmaterialRestatement),
			AsOf:           "2026-06-05",
			Impact:         balancePtr(KnownBalance(USDFromCents(35_01))),
		})
		if err != nil {
			t.Fatal(err)
		}
		if res3501.Decision != StandingAuthDecisionRequiresExplicitApproval || !slices.Contains(res3501.ReasonCodes, StandingAuthReasonExceedsCumulativeMateriality) {
			t.Fatalf("+$35.01: got %+v, want exceeds_cumulative_materiality", res3501)
		}
		if res3501.PriorCumulativeUsed.Cents() != 40_00 {
			t.Fatalf("priorCumulativeUsed = %d, want 4000", res3501.PriorCumulativeUsed.Cents())
		}
		if pv, ok := res3501.ProjectedCumulativeUsed.Value(); !ok || pv.Cents() != 75_01 {
			t.Fatalf("projectedCumulativeUsed = (%v, %t), want $75.01", pv, ok)
		}

		// Op 2 +$35.00 => 7500 <= 7500 -> authorized
		res3500, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-restat",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassImmaterialRestatement),
			AsOf:           "2026-06-05",
			Impact:         balancePtr(KnownBalance(USDFromCents(35_00))),
		})
		if err != nil {
			t.Fatal(err)
		}
		if res3500.Decision != StandingAuthDecisionAuthorized {
			t.Fatalf("+$35.00: got %+v, want authorized", res3500)
		}

		// Retry of Op 1 with idempotencyKey "f3-op-1" excludes double-counting
		resRetry, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-restat",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassImmaterialRestatement),
			AsOf:           "2026-06-05",
			Impact:         balancePtr(KnownBalance(USDFromCents(-40_00))),
			IdempotencyKey: "f3-op-1",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resRetry.Decision != StandingAuthDecisionAuthorized || resRetry.PriorCumulativeUsed.Cents() != 0 {
			t.Fatalf("retry op-1: got %+v, want authorized with prior 0", resRetry)
		}

		// Narrow Rev 2 cumulative to $45.00 -> $40.00 carries over across revisions 1..2!
		narrowed := cloneStandingAuthorization(rev1.Payload)
		narrowed.Limits[StandingAuthClassImmaterialRestatement] = StandingAuthorizationClassLimit{
			Single:     saUSDPtr(45_00),
			Cumulative: saUSDPtr(45_00),
		}
		if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
			EffectiveAt:      "2026-06-05",
			ExpectedRevision: rev1.Revision,
			Payload:          narrowed,
		}); err != nil {
			t.Fatal(err)
		}
		resCarryFail, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-restat",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassImmaterialRestatement),
			AsOf:           "2026-06-05",
			Impact:         balancePtr(KnownBalance(USDFromCents(5_01))),
		})
		if err != nil {
			t.Fatal(err)
		}
		if resCarryFail.Decision != StandingAuthDecisionRequiresExplicitApproval || !slices.Contains(resCarryFail.ReasonCodes, StandingAuthReasonExceedsCumulativeMateriality) {
			t.Fatalf("carryover $5.01: got %+v, want exceeds_cumulative_materiality", resCarryFail)
		}
		resCarryOK, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-restat",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassImmaterialRestatement),
			AsOf:           "2026-06-05",
			Impact:         balancePtr(KnownBalance(USDFromCents(5_00))),
		})
		if err != nil {
			t.Fatal(err)
		}
		if resCarryOK.Decision != StandingAuthDecisionAuthorized || resCarryOK.PolicyVersion != Revision("2") {
			t.Fatalf("carryover $5.00: got %+v, want authorized at rev 2", resCarryOK)
		}

		// Unknown impact on monetary class (omitted and explicit unknown) -> materiality_impact_unknown
		for _, tc := range []struct {
			name   string
			impact *Balance
		}{
			{"omitted on monetary", nil},
			{"explicit unknown on monetary", balancePtr(Balance{})},
		} {
			resUnk, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
				GrantID:        "auth-restat",
				ActorID:        "agent:closer",
				OperationClass: string(StandingAuthClassImmaterialRestatement),
				AsOf:           "2026-06-05",
				Impact:         tc.impact,
			})
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if resUnk.Decision != StandingAuthDecisionRequiresExplicitApproval || !slices.Contains(resUnk.ReasonCodes, StandingAuthReasonMaterialityImpactUnknown) {
				t.Fatalf("%s: got %+v, want materiality_impact_unknown", tc.name, resUnk)
			}
		}

		// Explicit unknown on ungated class fails closed; omitted defaults to $0.00 -> authorized
		resUngatedUnk, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-main",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassMonthlyClose),
			AsOf:           "2026-06-05",
			Impact:         balancePtr(Balance{}),
		})
		if err != nil {
			t.Fatal(err)
		}
		if resUngatedUnk.Decision != StandingAuthDecisionRequiresExplicitApproval || !slices.Contains(resUngatedUnk.ReasonCodes, StandingAuthReasonMaterialityImpactUnknown) {
			t.Fatalf("explicit unknown on ungated: got %+v, want materiality_impact_unknown", resUngatedUnk)
		}
	})

	t.Run("Level 6 ClosePolicy America/New_York asOfInstant resolution", func(t *testing.T) {
		if _, err := h.SaveClosePolicy(ctx, time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC), SaveClosePolicyRequest{
			EffectiveAt: "2026-04-01",
			Payload: ClosePolicy{
				ReportingTimezone:            "America/New_York",
				EarliestEligibleDay:          2,
				TargetCloseDay:               5,
				EscalationDay:                10,
				RequireFinancialCompleteness: true,
				AllowAuthorizedExceptions:    true,
				QuoteMaxAgeDays:              7,
			},
		}); err != nil {
			t.Fatalf("SaveClosePolicy: %v", err)
		}

		// 2026-06-02T01:30:00Z -> 2026-06-01 in America/New_York
		res1, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-main",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassMonthlyClose),
			AsOfInstant:    "2026-06-02T01:30:00Z",
		})
		if err != nil {
			t.Fatal(err)
		}
		if res1.Decision != StandingAuthDecisionAuthorized || res1.ResolvedAsOf != "2026-06-01" || res1.ResolvedReportingTimezone != "America/New_York" {
			t.Fatalf("NY boundary 01:30Z: got %+v", res1)
		}
		// 2026-06-02T04:00:00Z -> 2026-06-02 in America/New_York
		res2, err := h.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-main",
			ActorID:        "agent:closer",
			OperationClass: string(StandingAuthClassMonthlyClose),
			AsOfInstant:    "2026-06-02T04:00:00Z",
		})
		if err != nil {
			t.Fatal(err)
		}
		if res2.Decision != StandingAuthDecisionAuthorized || res2.ResolvedAsOf != "2026-06-02" || res2.ResolvedReportingTimezone != "America/New_York" {
			t.Fatalf("NY boundary 04:00Z: got %+v", res2)
		}
		if res2.TrustBoundaryNotice != StandingAuthorizationTrustBoundaryNotice {
			t.Fatalf("missing canonical trust boundary notice")
		}
	})
}
