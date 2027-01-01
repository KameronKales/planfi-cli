package planning

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
)

func newStandingAuthScopeTestHousehold(t *testing.T) (*Household, string) {
	t.Helper()
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2026-01-01",
		Payload: HouseholdEntity{
			ID:          "entity-alex",
			Kind:        "person",
			DisplayName: "Alex Rivera",
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}

	grant, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload: StandingAuthorization{
			ID:               "grant-routine-q2",
			Title:            "Q2 Routine Proposals",
			AuthorizedActors: []string{"agent:bookkeeper"},
			Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
				StandingAuthClassRoutineProposalCommit: {},
				StandingAuthClassMonthlyClose:          {},
			},
			RequiredEvidence:  StandingAuthorizationEvidence{},
			CumulativePeriod:  StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-06-30",
			ProhibitedActions: StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		},
	})
	if err != nil {
		t.Fatalf("SaveStandingAuthorization: %v", err)
	}
	return h, grant.Payload.ID
}

func stageAdvisorContactProposalForTest(t *testing.T, h *Household, proposalID, contactID, effectiveAt string) StageChangeProposalResult {
	t.Helper()
	payload, err := json.Marshal(AdvisorContact{
		ID:         contactID,
		Name:       "Jordan CPA",
		Role:       AdvisorRoleCPA,
		Firm:       "Rivera Tax LLC",
		Email:      "jordan@example.test",
		Phone:      "+1-555-0100",
		LinkedRefs: []AssetRef{},
	})
	if err != nil {
		t.Fatalf("marshal AdvisorContact: %v", err)
	}
	staged, err := h.StageChangeProposal(context.Background(), StageChangeProposalRequest{
		ID:          proposalID,
		Title:       "Update CPA contact",
		ProposedBy:  "agent:bookkeeper",
		EffectiveAt: effectiveAt,
		Operations: []ChangeProposalOperation{
			{
				Op: ChangeProposalOpSaveAdvisorContact,
				TargetRef: AuditLogTargetRef{
					Domain:   "advisor-contact",
					KeyParts: []string{contactID},
				},
				Payload: payload,
			},
		},
	})
	if err != nil {
		t.Fatalf("StageChangeProposal(%s): %v", proposalID, err)
	}
	return staged
}

func stageDocumentRefProposalForTest(t *testing.T, h *Household, proposalID, docID, effectiveAt, verifiedAt string) StageChangeProposalResult {
	t.Helper()
	doc := DocumentRef{
		ID:            docID,
		Title:         "May Checking Statement",
		Kind:          DocumentKindStatement,
		URI:           "file:///vault/may-checking.pdf",
		SHA256:        strings.Repeat("a", 64),
		EffectiveDate: "2026-05-31",
		VerifiedAt:    verifiedAt,
		LinkedRefs:    []AssetRef{AssetRef("entity:entity-alex")},
	}
	payload, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal DocumentRef: %v", err)
	}
	staged, err := h.StageChangeProposal(context.Background(), StageChangeProposalRequest{
		ID:          proposalID,
		Title:       "Mint statement document ref",
		ProposedBy:  "agent:bookkeeper",
		EffectiveAt: effectiveAt,
		Operations: []ChangeProposalOperation{
			{
				Op: ChangeProposalOpSaveDocumentRef,
				TargetRef: AuditLogTargetRef{
					Domain:   "document-ref",
					KeyParts: []string{docID},
				},
				Payload: payload,
			},
		},
	})
	if err != nil {
		t.Fatalf("StageChangeProposal(%s): %v", proposalID, err)
	}
	return staged
}

func TestStandingAuthScopeIrreversibleAndLayer2StoreWrapper(t *testing.T) {
	ctx := context.Background()
	h, grantID := newStandingAuthScopeTestHousehold(t)

	// Invalid scope inputs fail closed.
	if _, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "",
		EvalInstant: func() time.Time { return time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC) },
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty ActorID err = %v, want ErrInvalidInput", err)
	}
	if _, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:bookkeeper",
		EvalInstant: nil,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("nil EvalInstant err = %v, want ErrInvalidInput", err)
	}

	// Scope construction MUST NOT sample EvalInstant.
	clockCalls := 0
	scoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID: "agent:bookkeeper",
		EvalInstant: func() time.Time {
			clockCalls++
			return time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		},
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope: %v", err)
	}
	if clockCalls != 0 {
		t.Fatalf("WithStandingAuthorizationScope sampled EvalInstant %d times, want 0", clockCalls)
	}

	// Irreversibility: cannot re-bind to a different actor or same actor / different clock.
	if _, err := scoped.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:other",
		EvalInstant: func() time.Time { return time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC) },
	}); !errors.Is(err, ErrWriteNotPermitted) || !strings.Contains(err.Error(), StandingAuthReasonActorIdentityMismatch) {
		t.Fatalf("re-bind different actor err = %v, want ErrWriteNotPermitted with %s", err, StandingAuthReasonActorIdentityMismatch)
	}
	if _, err := scoped.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:bookkeeper",
		EvalInstant: func() time.Time { return time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC) },
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("re-bind clock err = %v, want ErrWriteNotPermitted", err)
	}

	// Zero EvalInstant fails closed with zero mutations.
	zeroClockScoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:bookkeeper",
		EvalInstant: func() time.Time { return time.Time{} },
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope(zeroClock): %v", err)
	}
	if _, err := zeroClockScoped.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
		GrantID:        grantID,
		ActorID:        "agent:bookkeeper",
		OperationClass: string(StandingAuthClassRoutineProposalCommit),
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("zero EvalInstant EvaluateAuthorization err = %v, want ErrWriteNotPermitted", err)
	}

	// Layer 2 store wrapper blocks direct unguarded writes to prohibited collections
	// and acknowledged/snoozed ExceptionState writes with zero state drift.
	beforeState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("HouseholdState(before): %v", err)
	}

	if _, err := scoped.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-06-05",
		Payload: StandingAuthorization{
			ID:               "grant-escalated",
			Title:            "Self-escalated grant",
			AuthorizedActors: []string{"agent:bookkeeper"},
			Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
				StandingAuthClassMonthlyClose: {},
			},
			CumulativePeriod:  StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-06-01",
			ExpiresAt:         "2026-12-31",
			ProhibitedActions: StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		},
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("scoped SaveStandingAuthorization err = %v, want ErrWriteNotPermitted", err)
	}

	if _, err := scoped.RevokeStandingAuthorization(ctx, RevokeStandingAuthorizationRequest{
		ID:               grantID,
		ExpectedRevision: "1",
		RevokedAt:        "2026-06-05T12:00:00Z",
		RevokedBy:        "entity-alex",
		EffectiveAt:      "2026-06-05",
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("scoped RevokeStandingAuthorization err = %v, want ErrWriteNotPermitted", err)
	}

	if _, err := scoped.SaveClosePolicy(ctx, time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC), SaveClosePolicyRequest{
		EffectiveAt: "2026-06-05",
		Payload: ClosePolicy{
			ReportingTimezone:            "UTC",
			EarliestEligibleDay:          2,
			TargetCloseDay:               5,
			EscalationDay:                10,
			RequireFinancialCompleteness: true,
			AllowAuthorizedExceptions:    true,
			QuoteMaxAgeDays:              7,
		},
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("scoped SaveClosePolicy err = %v, want ErrWriteNotPermitted", err)
	}

	if _, err := scoped.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		EffectiveAt: "2026-06-05",
		Payload: HouseholdMandate{
			CashReserveFloor:            USDFromCents(1000000),
			CashReserveTarget:           USDFromCents(2000000),
			MonthlyInvestTarget:         USDFromCents(500000),
			AllocationTargets:           []MandateAllocationTarget{{AssetClass: "us_equity", TargetBps: 10000, BandBps: 500}},
			MaxSingleStockBps:           2500,
			MinUmbrellaCoverageRatioBps: 10000,
			TaxPriorityOrder:            []string{"401k_match", "hsa"},
			AlertMaterialityUSD:         USDFromCents(50000),
			FamilyPriorities:            []string{"retirement"},
		},
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("scoped SaveHouseholdMandate err = %v, want ErrWriteNotPermitted", err)
	}

	if _, err := scoped.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		EffectiveAt: "2026-06-05",
		Payload: DocumentRef{
			ID:            "doc-minted-direct",
			Title:         "Direct Minted Doc",
			Kind:          DocumentKindStatement,
			URI:           "file:///vault/mint.pdf",
			SHA256:        strings.Repeat("b", 64),
			EffectiveDate: "2026-05-31",
			LinkedRefs:    []AssetRef{},
		},
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("scoped SaveDocumentRef err = %v, want ErrWriteNotPermitted", err)
	}

	if _, err := scoped.SaveExceptionState(ctx, SaveExceptionStateRequest{
		EffectiveAt: "2026-06-05",
		Payload: ExceptionState{
			Fingerprint: "completeness:bank:checking:missing",
			Status:      ExceptionStatusAcknowledged,
			Note:        "agent trying to clear gate",
		},
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("scoped SaveExceptionState(acknowledged) err = %v, want ErrWriteNotPermitted", err)
	}

	if _, err := scoped.SaveExceptionState(ctx, SaveExceptionStateRequest{
		EffectiveAt: "2026-06-05",
		Payload: ExceptionState{
			Fingerprint:  "completeness:bank:checking:missing",
			Status:       ExceptionStatusSnoozed,
			SnoozedUntil: "2026-07-01",
			Note:         "agent trying to snooze gate",
		},
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("scoped SaveExceptionState(snoozed) err = %v, want ErrWriteNotPermitted", err)
	}

	// View reader cannot be unwrapped to a household.Writer.
	if err := scoped.db.View(ctx, func(r household.Reader) error {
		if _, isWriter := r.(household.Writer); isWriter {
			t.Fatalf("scoped View reader unexpectedly implements household.Writer")
		}
		return nil
	}); err != nil {
		t.Fatalf("scoped.db.View: %v", err)
	}

	afterState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("HouseholdState(after): %v", err)
	}
	if afterState.Digest != beforeState.Digest {
		t.Fatalf("household state digest mutated after blocked Layer 2 writes: before=%s after=%s", beforeState.Digest, afterState.Digest)
	}
}

func TestStandingAuthClockReplayAndMidnightSingleSample(t *testing.T) {
	ctx := context.Background()
	h, grantID := newStandingAuthScopeTestHousehold(t)

	// 1. StandingAuthContext strictly rejects caller-supplied asOf / asOfInstant.
	for _, raw := range []string{
		`{"grantId":"grant-routine-q2","actorId":"agent:bookkeeper","asOf":"2026-06-01"}`,
		`{"grantId":"grant-routine-q2","actorId":"agent:bookkeeper","asOfInstant":"2026-06-01T00:00:00Z"}`,
	} {
		var sa StandingAuthContext
		if err := json.Unmarshal([]byte(raw), &sa); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("StandingAuthContext Unmarshal(%s) err = %v, want ErrInvalidInput", raw, err)
		}
	}

	// 2. Midnight boundary single-sample test (Case F5):
	// Mock EvalInstant returns 2026-06-30T23:59:59Z on call 1 and 2026-07-01T00:00:01Z
	// on call 2+. Both EvaluateAuthorization and CommitChangeProposal MUST sample
	// EvalInstant() EXACTLY ONCE (calls == 1) so expiry and periodKey agree.
	evalCalls := 0
	midnightEvalScoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID: "agent:bookkeeper",
		EvalInstant: func() time.Time {
			evalCalls++
			if evalCalls == 1 {
				return time.Date(2026, 6, 30, 23, 59, 59, 0, time.UTC)
			}
			return time.Date(2026, 7, 1, 0, 0, 1, 0, time.UTC)
		},
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope(midnightEval): %v", err)
	}
	evalRes, err := midnightEvalScoped.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
		GrantID:        grantID,
		ActorID:        "agent:bookkeeper",
		OperationClass: string(StandingAuthClassRoutineProposalCommit),
		OperationName:  "commit-change-proposal",
		Domains:        []string{"advisor-contact"},
	})
	if err != nil {
		t.Fatalf("EvaluateAuthorization(midnight): %v", err)
	}
	if evalCalls != 1 {
		t.Fatalf("EvaluateAuthorization sampled EvalInstant %d times, want 1", evalCalls)
	}
	if evalRes.Decision != StandingAuthDecisionAuthorized || evalRes.ResolvedAsOf != "2026-06-30" || evalRes.CumulativePeriodKey != "2026-06" {
		t.Fatalf("midnight EvaluateAuthorization = %+v, want authorized at 2026-06-30 / 2026-06", evalRes)
	}

	stagedMidnight := stageAdvisorContactProposalForTest(t, h, "prop-midnight-1", "cpa-midnight", "2026-06-30")
	liveState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("HouseholdState: %v", err)
	}

	commitCalls := 0
	midnightCommitScoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID: "agent:bookkeeper",
		EvalInstant: func() time.Time {
			commitCalls++
			if commitCalls == 1 {
				return time.Date(2026, 6, 30, 23, 59, 59, 0, time.UTC)
			}
			return time.Date(2026, 7, 1, 0, 0, 1, 0, time.UTC)
		},
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope(midnightCommit): %v", err)
	}
	committedMidnight, err := midnightCommitScoped.CommitChangeProposal(ctx, CommitChangeProposalRequest{
		ID:               stagedMidnight.Proposal.Payload.ID,
		ExpectedRevision: stagedMidnight.Proposal.Revision,
		StandingAuth: &StandingAuthContext{
			GrantID:                grantID,
			ActorID:                "agent:bookkeeper",
			ExpectedSnapshotDigest: liveState.Digest,
			IdempotencyKey:         "midnight-commit-1",
		},
	})
	if err != nil {
		t.Fatalf("CommitChangeProposal(midnight): %v", err)
	}
	if commitCalls != 1 {
		t.Fatalf("CommitChangeProposal sampled EvalInstant %d times, want 1", commitCalls)
	}
	if committedMidnight.Proposal.Payload.StandingAuthID != grantID || committedMidnight.Proposal.Payload.StandingAuthRevision != "1" {
		t.Fatalf("unexpected standingAuth provenance: %+v", committedMidnight.Proposal.Payload)
	}

	// Verify recorded usage receipt used 2026-06-30 / 2026-06 with $0.00 impact.
	if err := h.db.View(ctx, func(tx household.Reader) error {
		usages, err := listStandingAuthUsagesTx(tx, grantID, StandingAuthClassRoutineProposalCommit, "2026-06")
		if err != nil {
			return err
		}
		if len(usages) != 1 {
			t.Fatalf("usage count in 2026-06 = %d, want 1", len(usages))
		}
		u := usages[0].Payload
		if u.RecordedAsOf != "2026-06-30" || u.PeriodKey != "2026-06" || u.AbsImpact != USDFromCents(0) {
			t.Fatalf("unexpected midnight usage payload: %+v", u)
		}
		return nil
	}); err != nil {
		t.Fatalf("inspect midnight usage: %v", err)
	}

	// 3. ClosePolicy.ReportingTimezone = America/New_York resolution (UTC-4):
	// 2026-07-01T02:30:00Z -> 2026-06-30 (active); 2026-07-01T04:00:00Z -> 2026-07-01 (expired).
	if _, err := h.SaveClosePolicy(ctx, time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC), SaveClosePolicyRequest{
		EffectiveAt: "2026-06-01",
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
	nyBeforeMidnight, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:bookkeeper",
		EvalInstant: func() time.Time { return time.Date(2026, 7, 1, 2, 30, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope(nyBefore): %v", err)
	}
	nyRes, err := nyBeforeMidnight.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
		GrantID:        grantID,
		ActorID:        "agent:bookkeeper",
		OperationClass: string(StandingAuthClassRoutineProposalCommit),
	})
	if err != nil {
		t.Fatalf("EvaluateAuthorization(NY before midnight): %v", err)
	}
	if nyRes.Decision != StandingAuthDecisionAuthorized || nyRes.ResolvedAsOf != "2026-06-30" || nyRes.ResolvedReportingTimezone != "America/New_York" || nyRes.CumulativePeriodKey != "2026-06" {
		t.Fatalf("NY before midnight result = %+v, want authorized 2026-06-30 America/New_York", nyRes)
	}

	// 4. Scoped evaluate-authorization rejects conflicting caller asOf / asOfInstant (evaluation_date_override_prohibited).
	scopedJune5, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:bookkeeper",
		EvalInstant: func() time.Time { return time.Date(2026, 6, 5, 16, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope(june5): %v", err)
	}
	overrideRes, err := scopedJune5.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
		GrantID:        grantID,
		ActorID:        "agent:bookkeeper",
		OperationClass: string(StandingAuthClassRoutineProposalCommit),
		AsOf:           "2026-05-15",
	})
	if err != nil {
		t.Fatalf("EvaluateAuthorization(date override): %v", err)
	}
	if overrideRes.Decision != StandingAuthDecisionDenied || !slices.Contains(overrideRes.ReasonCodes, StandingAuthReasonEvaluationDateOverrideProhibited) {
		t.Fatalf("date override eval = %+v, want denied with %s", overrideRes, StandingAuthReasonEvaluationDateOverrideProhibited)
	}
	overrideInstantRes, err := scopedJune5.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
		GrantID:        grantID,
		ActorID:        "agent:bookkeeper",
		OperationClass: string(StandingAuthClassRoutineProposalCommit),
		AsOfInstant:    "2026-05-15T16:00:00Z",
	})
	if err != nil {
		t.Fatalf("EvaluateAuthorization(instant override): %v", err)
	}
	if overrideInstantRes.Decision != StandingAuthDecisionDenied || !slices.Contains(overrideInstantRes.ReasonCodes, StandingAuthReasonEvaluationDateOverrideProhibited) {
		t.Fatalf("instant override eval = %+v, want denied with %s", overrideInstantRes, StandingAuthReasonEvaluationDateOverrideProhibited)
	}
	matchingRes, err := scopedJune5.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
		GrantID:        grantID,
		ActorID:        "agent:bookkeeper",
		OperationClass: string(StandingAuthClassRoutineProposalCommit),
		AsOf:           "2026-06-05",
	})
	if err != nil {
		t.Fatalf("EvaluateAuthorization(matching asOf): %v", err)
	}
	if matchingRes.Decision != StandingAuthDecisionAuthorized {
		t.Fatalf("matching asOf eval = %+v, want authorized", matchingRes)
	}

	// 5. Domain asOf > authEvalDate fails closed (evaluation_date_exceeds_host_clock, zero writes).
	stagedFuture := stageAdvisorContactProposalForTest(t, h, "prop-future-date", "cpa-future", "2026-07-01")
	stateBeforeFuture, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("HouseholdState: %v", err)
	}
	_, err = scopedJune5.CommitChangeProposal(ctx, CommitChangeProposalRequest{
		ID:               stagedFuture.Proposal.Payload.ID,
		ExpectedRevision: stagedFuture.Proposal.Revision,
		StandingAuth: &StandingAuthContext{
			GrantID:                grantID,
			ActorID:                "agent:bookkeeper",
			ExpectedSnapshotDigest: stateBeforeFuture.Digest,
		},
	})
	var saErr *StandingAuthorizationError
	if !errors.Is(err, ErrWriteNotPermitted) || !errors.As(err, &saErr) || !slices.Contains(saErr.ReasonCodes, StandingAuthReasonEvaluationDateExceedsHostClock) {
		t.Fatalf("future effectiveAt commit err = %v, want ErrWriteNotPermitted with %s", err, StandingAuthReasonEvaluationDateExceedsHostClock)
	}
	stateAfterFuture, _ := h.StateSummary(ctx)
	if stateAfterFuture.Digest != stateBeforeFuture.Digest {
		t.Fatalf("future effectiveAt commit mutated household state")
	}

	// 6. Expiry bypass defeated: host clock 2026-07-01T12:00:00Z cannot replay
	// historical effectiveAt 2026-06-15 on a grant that expired 2026-06-30.
	stagedReplay := stageAdvisorContactProposalForTest(t, h, "prop-replay-expired", "cpa-replay", "2026-06-15")
	stateBeforeReplay, _ := h.StateSummary(ctx)
	expiredScoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:bookkeeper",
		EvalInstant: func() time.Time { return time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope(expired): %v", err)
	}
	_, err = expiredScoped.CommitChangeProposal(ctx, CommitChangeProposalRequest{
		ID:               stagedReplay.Proposal.Payload.ID,
		ExpectedRevision: stagedReplay.Proposal.Revision,
		StandingAuth: &StandingAuthContext{
			GrantID:                grantID,
			ActorID:                "agent:bookkeeper",
			ExpectedSnapshotDigest: stateBeforeReplay.Digest,
		},
	})
	saErr = nil
	if !errors.Is(err, ErrWriteNotPermitted) || !errors.As(err, &saErr) || !slices.Contains(saErr.ReasonCodes, StandingAuthReasonGrantExpired) {
		t.Fatalf("expired replay commit err = %v, want ErrWriteNotPermitted with %s", err, StandingAuthReasonGrantExpired)
	}
	stateAfterReplay, _ := h.StateSummary(ctx)
	if stateAfterReplay.Digest != stateBeforeReplay.Digest {
		t.Fatalf("expired replay commit mutated household state")
	}

	// 7. Historical effectiveAt <= authEvalDate stays valid while usage bucket stays pinned to host authEvalDate (2026-06).
	stagedHist := stageAdvisorContactProposalForTest(t, h, "prop-hist-ok", "cpa-hist", "2026-05-15")
	stateBeforeHist, _ := h.StateSummary(ctx)
	if _, err := scopedJune5.CommitChangeProposal(ctx, CommitChangeProposalRequest{
		ID:               stagedHist.Proposal.Payload.ID,
		ExpectedRevision: stagedHist.Proposal.Revision,
		StandingAuth: &StandingAuthContext{
			GrantID:                grantID,
			ActorID:                "agent:bookkeeper",
			ExpectedSnapshotDigest: stateBeforeHist.Digest,
			IdempotencyKey:         "hist-commit-1",
		},
	}); err != nil {
		t.Fatalf("historical effectiveAt <= authEvalDate commit failed: %v", err)
	}
	if err := h.db.View(ctx, func(tx household.Reader) error {
		usages, err := listStandingAuthUsagesTx(tx, grantID, StandingAuthClassRoutineProposalCommit, "2026-06")
		if err != nil {
			return err
		}
		foundHist := false
		for _, env := range usages {
			if env.Payload.IdempotencyKey == "hist-commit-1" {
				foundHist = true
				if env.Payload.RecordedAsOf != "2026-06-05" || env.Payload.PeriodKey != "2026-06" {
					t.Fatalf("historical commit usage pinned to wrong date/bucket: %+v", env.Payload)
				}
			}
		}
		if !foundHist {
			t.Fatalf("missing hist-commit-1 usage in 2026-06 bucket")
		}
		return nil
	}); err != nil {
		t.Fatalf("inspect historical usage: %v", err)
	}
}

func TestProposalStandingAuthCommitAndFences(t *testing.T) {
	ctx := context.Background()
	h, grantID := newStandingAuthScopeTestHousehold(t)

	scoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:bookkeeper",
		EvalInstant: func() time.Time { return time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope: %v", err)
	}

	// 1. Request validation: mutually exclusive approvedBy vs standingAuth, and required expectedSnapshotDigest.
	if _, err := (CommitChangeProposalRequest{
		ID:               "prop-val",
		ExpectedRevision: "1",
		ApprovedBy:       []string{"entity-alex"},
		StandingAuth: &StandingAuthContext{
			GrantID:                grantID,
			ActorID:                "agent:bookkeeper",
			ExpectedSnapshotDigest: strings.Repeat("a", 64),
		},
	}).Canonical(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("approvedBy + standingAuth err = %v, want ErrInvalidInput", err)
	}
	if _, err := (CommitChangeProposalRequest{
		ID:               "prop-val",
		ExpectedRevision: "1",
		StandingAuth: &StandingAuthContext{
			GrantID: grantID,
			ActorID: "agent:bookkeeper",
		},
	}).Canonical(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("standingAuth without expectedSnapshotDigest err = %v, want ErrInvalidInput", err)
	}

	// 2. Unscoped mutating commit carrying standingAuth fails closed with standing_auth_scope_required (zero writes).
	stagedAdvisor := stageAdvisorContactProposalForTest(t, h, "prop-adv-1", "cpa-1", "2026-06-05")
	snapBefore, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("HouseholdState: %v", err)
	}
	_, err = h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
		ID:               stagedAdvisor.Proposal.Payload.ID,
		ExpectedRevision: stagedAdvisor.Proposal.Revision,
		StandingAuth: &StandingAuthContext{
			GrantID:                grantID,
			ActorID:                "agent:bookkeeper",
			ExpectedSnapshotDigest: snapBefore.Digest,
		},
	})
	var saErr *StandingAuthorizationError
	if !errors.Is(err, ErrWriteNotPermitted) || !errors.As(err, &saErr) || !slices.Contains(saErr.ReasonCodes, StandingAuthReasonScopeRequired) {
		t.Fatalf("unscoped standingAuth commit err = %v, want ErrWriteNotPermitted with %s", err, StandingAuthReasonScopeRequired)
	}
	if st, _ := h.StateSummary(ctx); st.Digest != snapBefore.Digest {
		t.Fatalf("unscoped standingAuth commit mutated household state")
	}

	// 3. Scoped handle attempting to bypass standingAuth via approvedBy fails closed (zero writes).
	_, err = scoped.CommitChangeProposal(ctx, CommitChangeProposalRequest{
		ID:               stagedAdvisor.Proposal.Payload.ID,
		ExpectedRevision: stagedAdvisor.Proposal.Revision,
		ApprovedBy:       []string{"entity-alex"},
	})
	if !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("scoped approvedBy bypass err = %v, want ErrWriteNotPermitted", err)
	}
	if st, _ := h.StateSummary(ctx); st.Digest != snapBefore.Digest {
		t.Fatalf("scoped approvedBy bypass mutated household state")
	}

	// 4. Actor mismatch fails closed with actor_identity_mismatch (zero writes).
	_, err = scoped.CommitChangeProposal(ctx, CommitChangeProposalRequest{
		ID:               stagedAdvisor.Proposal.Payload.ID,
		ExpectedRevision: stagedAdvisor.Proposal.Revision,
		StandingAuth: &StandingAuthContext{
			GrantID:                grantID,
			ActorID:                "agent:spoofed",
			ExpectedSnapshotDigest: snapBefore.Digest,
		},
	})
	saErr = nil
	if !errors.Is(err, ErrWriteNotPermitted) || !errors.As(err, &saErr) || !slices.Contains(saErr.ReasonCodes, StandingAuthReasonActorIdentityMismatch) {
		t.Fatalf("actor mismatch commit err = %v, want ErrWriteNotPermitted with %s", err, StandingAuthReasonActorIdentityMismatch)
	}

	// 5. Stale expectedSnapshotDigest fails closed with ErrRevisionConflict (zero writes).
	_, err = scoped.CommitChangeProposal(ctx, CommitChangeProposalRequest{
		ID:               stagedAdvisor.Proposal.Payload.ID,
		ExpectedRevision: stagedAdvisor.Proposal.Revision,
		StandingAuth: &StandingAuthContext{
			GrantID:                grantID,
			ActorID:                "agent:bookkeeper",
			ExpectedSnapshotDigest: strings.Repeat("0", 64),
		},
	})
	saErr = nil
	if !errors.Is(err, ErrRevisionConflict) || !errors.As(err, &saErr) || !slices.Contains(saErr.ReasonCodes, StandingAuthReasonSnapshotDigestMismatch) {
		t.Fatalf("stale snapshot commit err = %v, want ErrRevisionConflict with %s", err, StandingAuthReasonSnapshotDigestMismatch)
	}
	if st, _ := h.StateSummary(ctx); st.Digest != snapBefore.Digest {
		t.Fatalf("stale snapshot commit mutated household state")
	}

	// 6. Advisor-contact proposal commits cleanly under standingAuth with $0.00 usage
	// and passes VerifyHousehold integrity checks.
	committed, err := scoped.CommitChangeProposal(ctx, CommitChangeProposalRequest{
		ID:               stagedAdvisor.Proposal.Payload.ID,
		ExpectedRevision: stagedAdvisor.Proposal.Revision,
		StandingAuth: &StandingAuthContext{
			GrantID:                grantID,
			ActorID:                "agent:bookkeeper",
			ExpectedSnapshotDigest: snapBefore.Digest,
			IdempotencyKey:         "commit-adv-1",
		},
	})
	if err != nil {
		t.Fatalf("CommitChangeProposal(advisor-contact, standingAuth): %v", err)
	}
	if committed.Proposal.Payload.Status != ChangeProposalStatusCommitted ||
		committed.Proposal.Payload.StandingAuthID != grantID ||
		committed.Proposal.Payload.StandingAuthRevision != "1" ||
		len(committed.Proposal.Payload.ApprovedBy) != 0 {
		t.Fatalf("unexpected committed proposal payload: %+v", committed.Proposal.Payload)
	}
	if len(committed.CommittedRevisions) != 1 || committed.CommittedRevisions[0].TargetRef.Domain != "advisor-contact" {
		t.Fatalf("unexpected committed revisions: %+v", committed.CommittedRevisions)
	}
	gotAdvisor, err := h.GetAdvisorContact(ctx, GetAdvisorContactRequest{ID: "cpa-1"})
	if err != nil || gotAdvisor.ProposalID != "prop-adv-1" {
		t.Fatalf("GetAdvisorContact(cpa-1) = (%+v, %v), want proposalId=prop-adv-1", gotAdvisor, err)
	}
	verification, err := h.Verify(ctx)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !verification.Valid || len(verification.Issues) != 0 {
		t.Fatalf("Verify failed after standingAuth commit: %+v", verification.Issues)
	}

	// 7. document-ref proposals (both WITH verifiedAt and WITHOUT verifiedAt)
	// are denied with prohibited_evidence_minting and zero writes.
	for _, tc := range []struct {
		propID     string
		docID      string
		verifiedAt string
	}{
		{"prop-doc-verified", "doc-ver-1", "2026-06-05T12:00:00Z"},
		{"prop-doc-unverified", "doc-unver-1", ""},
	} {
		stagedDoc := stageDocumentRefProposalForTest(t, h, tc.propID, tc.docID, "2026-06-05", tc.verifiedAt)
		snapDoc, _ := h.StateSummary(ctx)
		_, err := scoped.CommitChangeProposal(ctx, CommitChangeProposalRequest{
			ID:               stagedDoc.Proposal.Payload.ID,
			ExpectedRevision: stagedDoc.Proposal.Revision,
			StandingAuth: &StandingAuthContext{
				GrantID:                grantID,
				ActorID:                "agent:bookkeeper",
				ExpectedSnapshotDigest: snapDoc.Digest,
			},
		})
		saErr = nil
		if !errors.Is(err, ErrWriteNotPermitted) || !errors.As(err, &saErr) || !slices.Contains(saErr.ReasonCodes, StandingAuthReasonProhibitedEvidenceMinting) {
			t.Fatalf("document-ref(%s) err = %v, want ErrWriteNotPermitted with %s", tc.propID, err, StandingAuthReasonProhibitedEvidenceMinting)
		}
		if st, _ := h.StateSummary(ctx); st.Digest != snapDoc.Digest {
			t.Fatalf("document-ref(%s) denied commit mutated household state", tc.propID)
		}
	}

	// 8. Financial-intent domains (household-mandate, ownership-edge, estate-instrument)
	// and other-asset fail closed with zero writes.
	mandatePayload, _ := json.Marshal(HouseholdMandate{
		CashReserveFloor:            USDFromCents(500000),
		CashReserveTarget:           USDFromCents(1000000),
		MonthlyInvestTarget:         USDFromCents(200000),
		AllocationTargets:           []MandateAllocationTarget{{AssetClass: "us_equity", TargetBps: 10000, BandBps: 500}},
		MaxSingleStockBps:           3000,
		MinUmbrellaCoverageRatioBps: 10000,
		TaxPriorityOrder:            []string{"401k_match", "hsa"},
		AlertMaterialityUSD:         USDFromCents(25000),
		FamilyPriorities:            []string{"retirement"},
	})
	estatePayload, _ := json.Marshal(EstateInstrument{
		ID:          "will-1",
		Kind:        EstateInstrumentWill,
		SubjectRefs: []AssetRef{AssetRef("entity:entity-alex")},
		Appointments: []EstateAppointment{
			{Role: EstateRoleExecutor, EntityRef: AssetRef("entity:entity-alex"), Priority: 1},
		},
	})
	artVal := USDFromCents(2500000)
	if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
		EffectiveAt: "2026-06-01",
		Payload: OtherAsset{
			ID:           "art-seed",
			Name:         "Seeded Collectible",
			Kind:         OtherAssetCollectible,
			ValuationUSD: &artVal,
			ValuedAsOf:   "2026-06-01",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset(art-seed): %v", err)
	}
	ownershipPayload, _ := json.Marshal(OwnershipEdge{
		AssetRef:       AssetRef("other:art-seed"),
		CurrentTitling: OwnershipTitle{Kind: OwnershipTitleIndividual, HolderRefs: []AssetRef{AssetRef("entity:entity-alex")}},
		TargetTitling:  OwnershipTitle{Kind: OwnershipTitleIndividual, HolderRefs: []AssetRef{AssetRef("entity:entity-alex")}},
		FundingStatus:  OwnershipFundingIntentionallyOutside,
		Owners:         []OwnershipShare{{EntityRef: AssetRef("entity:entity-alex"), Bps: 10000}},
	})
	otherAssetPayload, _ := json.Marshal(OtherAsset{
		ID:           "art-1",
		Name:         "Fine Art",
		Kind:         OtherAssetCollectible,
		ValuationUSD: &artVal,
		ValuedAsOf:   "2026-06-01",
	})

	deniedDomainCases := []struct {
		propID     string
		op         string
		domain     string
		keyPart    string
		payload    json.RawMessage
		wantReason string
	}{
		{"prop-mandate", ChangeProposalOpSaveHouseholdMandate, "household-mandate", HouseholdMandateDefaultID, mandatePayload, StandingAuthReasonProhibitedFinancialIntent},
		{"prop-estate", ChangeProposalOpSaveEstateInstrument, "estate-instrument", "will-1", estatePayload, StandingAuthReasonProhibitedFinancialIntent},
		{"prop-ownership", ChangeProposalOpSaveOwnershipEdge, "ownership-edge", "other:art-seed", ownershipPayload, StandingAuthReasonProhibitedFinancialIntent},
		{"prop-other-asset", ChangeProposalOpSaveOtherAsset, "other-asset", "art-1", otherAssetPayload, StandingAuthReasonUnpermittedUnderStandingAuth},
	}
	for _, tc := range deniedDomainCases {
		staged, err := h.StageChangeProposal(ctx, StageChangeProposalRequest{
			ID:          tc.propID,
			Title:       "Denied domain " + tc.domain,
			ProposedBy:  "agent:bookkeeper",
			EffectiveAt: "2026-06-05",
			Operations: []ChangeProposalOperation{
				{
					Op: tc.op,
					TargetRef: AuditLogTargetRef{
						Domain:   tc.domain,
						KeyParts: []string{tc.keyPart},
					},
					Payload: tc.payload,
				},
			},
		})
		if err != nil {
			t.Fatalf("StageChangeProposal(%s): %v", tc.propID, err)
		}
		snapBeforeDom, _ := h.StateSummary(ctx)
		_, err = scoped.CommitChangeProposal(ctx, CommitChangeProposalRequest{
			ID:               staged.Proposal.Payload.ID,
			ExpectedRevision: staged.Proposal.Revision,
			StandingAuth: &StandingAuthContext{
				GrantID:                grantID,
				ActorID:                "agent:bookkeeper",
				ExpectedSnapshotDigest: snapBeforeDom.Digest,
			},
		})
		saErr = nil
		if !errors.Is(err, ErrWriteNotPermitted) || !errors.As(err, &saErr) || !slices.Contains(saErr.ReasonCodes, tc.wantReason) {
			t.Fatalf("denied domain %s err = %v, want ErrWriteNotPermitted with %s", tc.domain, err, tc.wantReason)
		}
		if st, _ := h.StateSummary(ctx); st.Digest != snapBeforeDom.Digest {
			t.Fatalf("denied domain %s mutated household state", tc.domain)
		}
	}

	// 9. Mixed proposal (advisor-contact + document-ref) rolls back 100% atomically.
	advMixedPayload, _ := json.Marshal(AdvisorContact{
		ID:         "cpa-mixed",
		Name:       "Mixed Advisor",
		Role:       AdvisorRoleCPA,
		LinkedRefs: []AssetRef{},
	})
	docMixedPayload, _ := json.Marshal(DocumentRef{
		ID:            "doc-mixed",
		Title:         "Mixed Doc",
		Kind:          DocumentKindStatement,
		URI:           "file:///vault/mixed.pdf",
		SHA256:        strings.Repeat("c", 64),
		EffectiveDate: "2026-05-31",
		LinkedRefs:    []AssetRef{},
	})
	stagedMixed, err := h.StageChangeProposal(ctx, StageChangeProposalRequest{
		ID:          "prop-mixed",
		Title:       "Mixed advisor + doc",
		ProposedBy:  "agent:bookkeeper",
		EffectiveAt: "2026-06-05",
		Operations: []ChangeProposalOperation{
			{
				Op:        ChangeProposalOpSaveAdvisorContact,
				TargetRef: AuditLogTargetRef{Domain: "advisor-contact", KeyParts: []string{"cpa-mixed"}},
				Payload:   advMixedPayload,
			},
			{
				Op:        ChangeProposalOpSaveDocumentRef,
				TargetRef: AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-mixed"}},
				Payload:   docMixedPayload,
			},
		},
	})
	if err != nil {
		t.Fatalf("StageChangeProposal(mixed): %v", err)
	}
	snapBeforeMixed, _ := h.StateSummary(ctx)
	_, err = scoped.CommitChangeProposal(ctx, CommitChangeProposalRequest{
		ID:               stagedMixed.Proposal.Payload.ID,
		ExpectedRevision: stagedMixed.Proposal.Revision,
		StandingAuth: &StandingAuthContext{
			GrantID:                grantID,
			ActorID:                "agent:bookkeeper",
			ExpectedSnapshotDigest: snapBeforeMixed.Digest,
		},
	})
	saErr = nil
	if !errors.Is(err, ErrWriteNotPermitted) || !errors.As(err, &saErr) || !slices.Contains(saErr.ReasonCodes, StandingAuthReasonProhibitedEvidenceMinting) {
		t.Fatalf("mixed commit err = %v, want prohibited_evidence_minting", err)
	}
	if _, err := h.GetAdvisorContact(ctx, GetAdvisorContactRequest{ID: "cpa-mixed"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mixed denied commit leaked cpa-mixed: err=%v", err)
	}

	// 10. Manual unscoped approvedBy behavior is preserved 100% (including on document-ref)
	// and optional expectedSnapshotDigest on manual approvedBy rejects stale digests.
	manualDoc := stageDocumentRefProposalForTest(t, h, "prop-manual-doc", "doc-manual-1", "2026-06-05", "2026-06-05T12:00:00Z")
	if _, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
		ID:                     manualDoc.Proposal.Payload.ID,
		ExpectedRevision:       manualDoc.Proposal.Revision,
		ApprovedBy:             []string{"entity-alex"},
		ExpectedSnapshotDigest: strings.Repeat("f", 64),
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("manual stale expectedSnapshotDigest err = %v, want ErrRevisionConflict", err)
	}
	manualCommitted, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
		ID:               manualDoc.Proposal.Payload.ID,
		ExpectedRevision: manualDoc.Proposal.Revision,
		ApprovedBy:       []string{"entity-alex"},
	})
	if err != nil {
		t.Fatalf("manual CommitChangeProposal(document-ref): %v", err)
	}
	if !slices.Equal(manualCommitted.Proposal.Payload.ApprovedBy, []string{"entity-alex"}) ||
		manualCommitted.Proposal.Payload.StandingAuthID != "" ||
		manualCommitted.Proposal.Payload.StandingAuthRevision != "" {
		t.Fatalf("manual commit altered provenance: %+v", manualCommitted.Proposal.Payload)
	}

	// 11. Revoked grant immediately denies standingAuth commits with grant_revoked (zero writes).
	if _, err := h.RevokeStandingAuthorization(ctx, RevokeStandingAuthorizationRequest{
		ID:               grantID,
		ExpectedRevision: "1",
		RevokedAt:        "2026-06-05T10:00:00Z",
		RevokedBy:        "entity-alex",
		RevocationReason: "end of test",
		EffectiveAt:      "2026-06-05",
	}); err != nil {
		t.Fatalf("RevokeStandingAuthorization: %v", err)
	}
	stagedAfterRevoke := stageAdvisorContactProposalForTest(t, h, "prop-after-revoke", "cpa-revoked", "2026-06-05")
	snapAfterRevoke, _ := h.StateSummary(ctx)
	_, err = scoped.CommitChangeProposal(ctx, CommitChangeProposalRequest{
		ID:               stagedAfterRevoke.Proposal.Payload.ID,
		ExpectedRevision: stagedAfterRevoke.Proposal.Revision,
		StandingAuth: &StandingAuthContext{
			GrantID:                grantID,
			ActorID:                "agent:bookkeeper",
			ExpectedSnapshotDigest: snapAfterRevoke.Digest,
		},
	})
	saErr = nil
	if !errors.Is(err, ErrWriteNotPermitted) || !errors.As(err, &saErr) || !slices.Contains(saErr.ReasonCodes, StandingAuthReasonGrantRevoked) {
		t.Fatalf("revoked grant commit err = %v, want ErrWriteNotPermitted with %s", err, StandingAuthReasonGrantRevoked)
	}
	if st, _ := h.StateSummary(ctx); st.Digest != snapAfterRevoke.Digest {
		t.Fatalf("revoked grant commit mutated household state")
	}
}
