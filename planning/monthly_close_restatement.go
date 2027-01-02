package planning

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	monthlyCloseRestatementBlockerNoDrift        = "no_drift_since_close"
	monthlyCloseRestatementBlockerDownstreamOpen = "downstream_drift_requires_cascade"
)

// PreviewRestatement deterministically analyzes late-arriving changes to a
// closed month M and all affected subsequent closed months M' > M inside a
// single read-only snapshot transaction (h.db.View).
//
// Within each month, GrossAccountDelta = Σ |post_a - pre_a| in exact integer
// USD cents, failing closed to unknown whenever either the prior or recomputed
// balance sheet is incomplete. Across cascading subsequent months, carried-
// forward shifts are counted once via:
//
//	aggregateMaterialityImpact = max(target.GrossAccountDelta, max_{M'} M'.GrossAccountDelta)
//
// When StandingAuth is supplied, PreviewRestatement also evaluates
// immaterial_restatement authorization (read-only, zero usage written).
func (h *Household) PreviewRestatement(
	ctx context.Context,
	req PreviewRestatementRequest,
) (PreviewRestatementResult, error) {
	if err := ctx.Err(); err != nil {
		return PreviewRestatementResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return PreviewRestatementResult{}, err
	}
	var (
		scoped  bool
		evalNow time.Time
	)
	if h.isStandingAuthScoped() {
		scoped = true
		evalNow, err = h.standingAuthScope.sampleEvalInstant()
		if err != nil {
			return PreviewRestatementResult{}, err
		}
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (PreviewRestatementResult, error) {
		var clockPtr *resolvedStandingAuthClock
		if scoped {
			clock, clockErr := resolveStandingAuthClockTx(tx, evalNow)
			if clockErr != nil {
				return PreviewRestatementResult{}, clockErr
			}
			clockPtr = &clock
		}
		plan, err := buildRestatementPlanTx(ctx, tx, h.path, canon, h.standingAuthScope, clockPtr, false)
		if err != nil {
			return PreviewRestatementResult{}, err
		}
		return plan.preview, nil
	})
}

// RestateMonth atomically persists a linked N+1 MonthlyClose for closed month
// M (and every affected subsequent closed month M' > M when cascadeSubsequent
// is true, the default) inside a single h.db.Update transaction while
// preserving all prior revisions 1..N in v1/monthlycloserev byte-for-byte
// identically (ADR-0007 INV-0007-04, INV-0007-06, INV-0007-08).
//
// Authorization is mutually exclusive:
//   - Unscoped explicit approval: requires non-empty active HouseholdEntity
//     IDs in approvedBy (forbidden on standing-auth scoped handles).
//   - Host-scoped standing authorization: requires standingAuth with
//     expectedSnapshotDigest on a scoped handle, enforces immaterial_restatement
//     limits against aggregateMaterialityImpact and isolated cumulative usage
//     (grantId, immaterial_restatement, periodKey) across grant revisions 1..R,
//     and atomically writes the immutable StandingAuthorizationUsage receipt.
func (h *Household) RestateMonth(
	ctx context.Context,
	req RestateMonthRequest,
) (RestateMonthResult, error) {
	if err := ctx.Err(); err != nil {
		return RestateMonthResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return RestateMonthResult{}, err
	}
	usingStandingAuth, evalNow, err := prepareStandingAuthOp(h, canon.StandingAuth)
	if err != nil {
		return RestateMonthResult{}, err
	}
	txNow := evalNow
	if !usingStandingAuth {
		txNow = time.Now().UTC()
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (RestateMonthResult, error) {
		var clockPtr *resolvedStandingAuthClock
		if usingStandingAuth {
			clock, clockErr := resolveStandingAuthClockTx(tx, evalNow)
			if clockErr != nil {
				return RestateMonthResult{}, clockErr
			}
			clockPtr = &clock
		}
		return restateMonthTx(ctx, tx, h.path, txNow, canon, h.standingAuthScope, clockPtr)
	})
}

type restatementMonthPlan struct {
	priorRev   int64
	priorEnv   VersionedEnvelope[MonthlyClose]
	recomputed MonthlyCloseStatusResult
	impact     MonthlyCloseRestatementMonthImpact
}

type restatementPlan struct {
	preview           PreviewRestatementResult
	target            restatementMonthPlan
	subsequent        []restatementMonthPlan
	liveDomainDigests map[string]string
	preStateDigest    string
	affectedAccounts  []SourceTargetRef
	completenessStat  string
}

func buildRestatementPlanTx(
	ctx context.Context,
	tx household.Reader,
	path string,
	canon PreviewRestatementRequest,
	scope *StandingAuthorizationScope,
	clock *resolvedStandingAuthClock,
	usingStandingAuth bool,
) (restatementPlan, error) {
	var zero restatementPlan
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household reader is required"))
	}

	resolvedAsOf, resolvedTZ, policyEnv, hasPolicy, err := resolveMonthlyCloseDateTx(tx, canon.AsOf, canon.AsOfInstant, clock)
	if err != nil {
		return zero, err
	}

	state, err := stateSummaryTx(tx)
	if err != nil {
		return zero, err
	}
	currentSnapshotDigest, liveDomainDigests := monthlyCloseDomainDigests(state)

	recentClosedMonths, err := listRecentClosedMonthsTx(tx)
	if err != nil {
		return zero, err
	}

	targetEnv, isClosed, err := readActiveMonthlyCloseTx(tx, canon.Month)
	if err != nil {
		return zero, err
	}
	if !isClosed {
		return zero, errNotFound(fmt.Sprintf("monthly close for %s not found", canon.Month))
	}
	targetPriorRev, err := storage.ParseCanonicalRevision(targetEnv.Revision.String())
	if err != nil {
		return zero, err
	}

	evaluateOne := func(month string, priorEnv VersionedEnvelope[MonthlyClose], priorRev int64) (restatementMonthPlan, error) {
		mStart, mEnd, err := monthlyCloseMonthBounds(month)
		if err != nil {
			return restatementMonthPlan{}, err
		}
		statusReq := canon.StatusRequestForMonth(month)
		statusReq.AsOf = resolvedAsOf
		statusReq.AsOfInstant = ""
		if statusReq.ApplyClosePolicy && hasPolicy {
			statusReq, err = applyClosePolicyToStatusRequest(statusReq, policyEnv.Payload, usingStandingAuth)
			if err != nil {
				return restatementMonthPlan{}, err
			}
		}
		var (
			closeSLO  *MonthlyCloseSLOSummary
			sloStatus string
		)
		if hasPolicy {
			slo, sloErr := computeMonthlyCloseSLOSummary(month, resolvedAsOf, priorEnv.Payload.ClosedAsOf, true, *policyEnv)
			if sloErr != nil {
				return restatementMonthPlan{}, sloErr
			}
			closeSLO = &slo
			sloStatus = slo.SLOStatus
		}
		recomputed, _, _, err := evaluateLiveMonthlyCloseTx(
			ctx, tx, path, statusReq,
			mStart, mEnd, resolvedAsOf, resolvedTZ,
			closeSLO, sloStatus, recentClosedMonths,
			currentSnapshotDigest, liveDomainDigests, state.Digest,
		)
		if err != nil {
			return restatementMonthPlan{}, err
		}

		changedSinceClose, changedDomains := diffMonthlyCloseDomains(
			priorEnv.Payload.SnapshotDigest,
			priorEnv.Payload.DomainDigests,
			currentSnapshotDigest,
			liveDomainDigests,
		)

		priorBS := priorEnv.Payload.BalanceSheet
		recompBS := recomputed.BalanceSheet
		var (
			grossDelta    Balance
			netWorthDelta Balance
		)
		if priorBS.Complete && recompBS.Complete {
			grossDelta = computeGrossBalanceSheetDelta(priorBS, recompBS)
			if preNW, ok1 := priorBS.NetWorth.Value(); ok1 {
				if postNW, ok2 := recompBS.NetWorth.Value(); ok2 {
					diff := new(big.Int).Sub(big.NewInt(postNW.Cents()), big.NewInt(preNW.Cents()))
					if diff.IsInt64() {
						netWorthDelta = KnownBalance(USDFromCents(diff.Int64()))
					}
				}
			}
		}
		accountDeltas := computeRestatementAccountDeltas(priorBS, recompBS)

		// Blocking gate failures on recomputed month block restatement.
		// Note: historical closed months are always >= monthEnd when closed,
		// but we also check resolvedAsOf < monthEnd defensively.
		monthBlockers := []string{}
		if resolvedAsOf < mEnd {
			monthBlockers = append(monthBlockers, monthlyCloseBlockerMonthStillOpen)
		}
		for _, g := range recomputed.Gates {
			if g.Blocking && g.Status == MonthlyCloseGateStatusFail {
				monthBlockers = append(monthBlockers, g.Code)
			}
		}
		canRestateMonth := len(monthBlockers) == 0

		impact := MonthlyCloseRestatementMonthImpact{
			Month:                    month,
			PriorRevision:            priorEnv.Revision,
			NextRevision:             RevisionFromInt64(priorRev + 1),
			PriorSnapshotDigest:      priorEnv.Payload.SnapshotDigest,
			ChangedSinceClose:        changedSinceClose,
			ChangedDomainsSinceClose: changedDomains,
			PriorNetWorth:            priorBS.NetWorth,
			RecomputedNetWorth:       recompBS.NetWorth,
			NetWorthDelta:            netWorthDelta,
			GrossAccountDelta:        grossDelta,
			AccountDeltas:            accountDeltas,
			CanRestate:               canRestateMonth,
			Blockers:                 monthBlockers,
			Gates:                    cloneMonthlyCloseGates(recomputed.Gates),
			PriorBalanceSheet:        cloneMonthlyCloseBalanceSheet(priorBS),
			RecomputedBalanceSheet:   cloneMonthlyCloseBalanceSheet(recompBS),
		}
		return restatementMonthPlan{
			priorRev:   priorRev,
			priorEnv:   priorEnv,
			recomputed: recomputed,
			impact:     impact,
		}, nil
	}

	targetPlan, err := evaluateOne(canon.Month, targetEnv, targetPriorRev)
	if err != nil {
		return zero, err
	}

	// Discover all closed months M' > M in chronological ascending order.
	subsequentMonths := make([]string, 0, len(recentClosedMonths))
	for _, m := range recentClosedMonths {
		if m > canon.Month {
			subsequentMonths = append(subsequentMonths, m)
		}
	}
	slices.Sort(subsequentMonths)

	affectedPlans := make([]restatementMonthPlan, 0, len(subsequentMonths))
	for _, m := range subsequentMonths {
		subEnv, ok, err := readActiveMonthlyCloseTx(tx, m)
		if err != nil {
			return zero, err
		}
		if !ok {
			continue
		}
		subRev, err := storage.ParseCanonicalRevision(subEnv.Revision.String())
		if err != nil {
			return zero, err
		}
		subPlan, err := evaluateOne(m, subEnv, subRev)
		if err != nil {
			return zero, err
		}
		if isDownstreamClosedMonthAffected(subPlan.priorEnv.Payload, subPlan.recomputed, subPlan.impact.GrossAccountDelta) {
			affectedPlans = append(affectedPlans, subPlan)
		}
	}

	// Single-counted carry-forward aggregate materiality:
	//   aggregateMaterialityImpact = max(target.GrossAccountDelta, max_{M'} M'.GrossAccountDelta)
	aggImpact := targetPlan.impact.GrossAccountDelta
	for _, sub := range affectedPlans {
		aggImpact = maxStandingAuthImpact(aggImpact, sub.impact.GrossAccountDelta)
	}

	needsRestatement := targetPlan.impact.ChangedSinceClose || len(targetPlan.impact.AccountDeltas) > 0 || len(affectedPlans) > 0
	if _, known := targetPlan.impact.GrossAccountDelta.Value(); !known {
		needsRestatement = true
	}

	cascade := canon.EffectiveCascadeSubsequent()
	topBlockers := []string{}
	if !needsRestatement {
		topBlockers = append(topBlockers, monthlyCloseRestatementBlockerNoDrift)
	}
	if !targetPlan.impact.CanRestate {
		for _, b := range targetPlan.impact.Blockers {
			topBlockers = append(topBlockers, canon.Month+":"+b)
		}
	}
	if len(affectedPlans) > 0 && !cascade {
		topBlockers = append(topBlockers, monthlyCloseRestatementBlockerDownstreamOpen)
	}
	for _, sub := range affectedPlans {
		if !sub.impact.CanRestate {
			for _, b := range sub.impact.Blockers {
				topBlockers = append(topBlockers, sub.impact.Month+":"+b)
			}
		}
	}

	affectedImpacts := make([]MonthlyCloseRestatementMonthImpact, 0, len(affectedPlans))
	for _, sub := range affectedPlans {
		affectedImpacts = append(affectedImpacts, sub.impact)
	}

	// Collect impacted account refs and worst completeness status across target + affected subsequent.
	var accountRefs []SourceTargetRef
	accountRefs = append(accountRefs, balanceSheetChangedAccountRefsTx(tx, targetPlan.priorEnv.Payload.BalanceSheet, targetPlan.recomputed.BalanceSheet)...)
	for _, sub := range affectedPlans {
		accountRefs = append(accountRefs, balanceSheetChangedAccountRefsTx(tx, sub.priorEnv.Payload.BalanceSheet, sub.recomputed.BalanceSheet)...)
	}
	if len(accountRefs) == 0 {
		accountRefs = append(accountRefs, balanceSheetAccountRefsTx(tx, targetPlan.recomputed.BalanceSheet)...)
	}
	accountRefs = uniqueSortedSourceTargetRefs(accountRefs)

	completenessStat := ""
	if targetPlan.recomputed.CompletenessSummary != nil {
		completenessStat = targetPlan.recomputed.CompletenessSummary.Status
	}
	for _, sub := range affectedPlans {
		if sub.recomputed.CompletenessSummary != nil {
			if completenessStat == "" || (IsCompletenessStatusCloseReady(completenessStat) && !IsCompletenessStatusCloseReady(sub.recomputed.CompletenessSummary.Status)) {
				completenessStat = sub.recomputed.CompletenessSummary.Status
			}
		}
	}

	var authPreview *EvaluateAuthorizationResult
	if !usingStandingAuth && canon.StandingAuth != nil {
		evalReq := EvaluateAuthorizationRequest{
			GrantID:                canon.StandingAuth.GrantID,
			ActorID:                canon.StandingAuth.ActorID,
			OperationClass:         string(StandingAuthClassImmaterialRestatement),
			OperationName:          "restate-month",
			Domains:                []string{"close"},
			Accounts:               accountRefs,
			Impact:                 &aggImpact,
			ExpectedSnapshotDigest: canon.StandingAuth.ExpectedSnapshotDigest,
			SourceDocID:            canon.SourceDocID,
			EvidenceRefIDs:         canon.EvidenceRefIDs,
			CompletenessStatus:     completenessStat,
			SourceAuthorityRank:    canon.SourceAuthorityRank,
			IdempotencyKey:         canon.StandingAuth.IdempotencyKey,
		}
		var evalOpts evaluateAuthorizationOptions
		evalOpts.DomainAsOf = resolvedAsOf
		evalOpts.PreMutationSnapshotDigest = state.Digest
		if scope != nil && clock != nil {
			evalOpts.HostScoped = true
			evalOpts.HostActorID = scope.ActorID
			evalOpts.HostEvalDate = clock.AuthEvalDate
			evalOpts.HostReportingTimezone = clock.ReportingTimezone
		}
		evalRes, err := evaluateAuthorizationTx(tx, evalReq, evalOpts)
		if err != nil {
			return zero, err
		}
		authPreview = &evalRes
	}

	preview := PreviewRestatementResult{
		Month:                      canon.Month,
		ResolvedAsOf:               resolvedAsOf,
		ResolvedReportingTimezone:  resolvedTZ,
		CurrentSnapshotDigest:      currentSnapshotDigest,
		HouseholdStateDigest:       state.Digest,
		NeedsRestatement:           needsRestatement,
		CanRestate:                 len(topBlockers) == 0,
		CascadeSubsequent:          cascade,
		Blockers:                   topBlockers,
		Target:                     targetPlan.impact,
		AffectedSubsequent:         affectedImpacts,
		AggregateMaterialityImpact: aggImpact,
		Authorization:              authPreview,
	}

	return restatementPlan{
		preview:           preview,
		target:            targetPlan,
		subsequent:        affectedPlans,
		liveDomainDigests: liveDomainDigests,
		preStateDigest:    state.Digest,
		affectedAccounts:  accountRefs,
		completenessStat:  completenessStat,
	}, nil
}

func restateMonthTx(
	ctx context.Context,
	tx household.Writer,
	path string,
	now time.Time,
	canon RestateMonthRequest,
	scope *StandingAuthorizationScope,
	clock *resolvedStandingAuthClock,
) (RestateMonthResult, error) {
	var zero RestateMonthResult
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}

	usingStandingAuth := canon.StandingAuth != nil
	plan, err := buildRestatementPlanTx(ctx, tx, path, canon.PreviewRequest(), scope, clock, usingStandingAuth)
	if err != nil {
		return zero, err
	}

	// Enforce optimistic expectedRevision == N on the target month.
	if canon.ExpectedRevision != plan.target.priorEnv.Revision {
		return zero, errRevisionConflict(fmt.Sprintf("monthly close %s is at revision %s, expected %s", canon.Month, plan.target.priorEnv.Revision, canon.ExpectedRevision))
	}

	// Enforce drift exists.
	if !plan.preview.NeedsRestatement {
		return zero, contractjson.Invalid(fmt.Errorf("monthly close for %s has not drifted since revision %s", canon.Month, plan.target.priorEnv.Revision))
	}

	// Enforce cascadeSubsequent: false fails closed when downstream drift exists.
	if !canon.EffectiveCascadeSubsequent() && len(plan.subsequent) > 0 {
		months := make([]string, len(plan.subsequent))
		for i, sub := range plan.subsequent {
			months[i] = sub.impact.Month
		}
		return zero, contractjson.At("cascadeSubsequent", fmt.Errorf("cannot restate %s with cascadeSubsequent=false while subsequent closed month(s) have drifted (%s)", canon.Month, strings.Join(months, ", ")))
	}

	// Enforce passing blocking gates on target M and every affected subsequent M'.
	if !plan.target.impact.CanRestate {
		return zero, contractjson.Invalid(fmt.Errorf("cannot restate %s: blocking gates failed (%s)", canon.Month, strings.Join(plan.target.impact.Blockers, ", ")))
	}
	for _, sub := range plan.subsequent {
		if !sub.impact.CanRestate {
			return zero, contractjson.Invalid(fmt.Errorf("cannot restate cascaded month %s: blocking gates failed (%s)", sub.impact.Month, strings.Join(sub.impact.Blockers, ", ")))
		}
	}

	// Validate optional C0 provenance refs.
	if canon.ActorEntityID != "" {
		if _, _, err := readActiveHouseholdEntity(tx, canon.ActorEntityID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return zero, contractjson.At("actorEntityId", fmt.Errorf("actorEntityId %q does not reference an active household entity", canon.ActorEntityID))
			}
			return zero, err
		}
	}
	if canon.SourceDocID != "" {
		if _, _, err := readActiveDocumentRef(tx, canon.SourceDocID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return zero, contractjson.At("sourceDocId", fmt.Errorf("sourceDocId %q does not reference an active document ref", canon.SourceDocID))
			}
			return zero, err
		}
	}

	// Enforce authorization: explicit approvedBy vs host-scoped standingAuth.
	var (
		evalRes  EvaluateAuthorizationResult
		usageEnv *VersionedEnvelope[StandingAuthorizationUsage]
		idemKey  string
	)
	if usingStandingAuth {
		idemKey = canon.StandingAuth.IdempotencyKey
		if idemKey == "" {
			idemKey = standingAuthDefaultIdemKey("restate-month", plan.preStateDigest, canon.Month, canon.ExpectedRevision.String())
		}
		aggImpact := plan.preview.AggregateMaterialityImpact
		evalRes, err = evaluateStandingAuthForOpTx(tx, scope, clock, standingAuthOpEvalParams{
			StandingAuth:              canon.StandingAuth,
			OperationClass:            StandingAuthClassImmaterialRestatement,
			OperationName:             "restate-month",
			DomainAsOf:                plan.preview.ResolvedAsOf,
			Domains:                   []string{"close"},
			Accounts:                  plan.affectedAccounts,
			Impact:                    &aggImpact,
			ExpectedSnapshotDigest:    canon.StandingAuth.ExpectedSnapshotDigest,
			SourceDocID:               canon.SourceDocID,
			EvidenceRefIDs:            canon.EvidenceRefIDs,
			CompletenessStatus:        plan.completenessStat,
			SourceAuthorityRank:       canon.SourceAuthorityRank,
			IdempotencyKey:            idemKey,
			PreMutationSnapshotDigest: plan.preStateDigest,
		})
		if err != nil {
			return zero, err
		}
		aggUSD, aggKnown := aggImpact.Value()
		if !aggKnown {
			return zero, newStandingAuthErrorFromEval(EvaluateAuthorizationResult{
				Decision:    StandingAuthDecisionRequiresExplicitApproval,
				ReasonCodes: []string{StandingAuthReasonMaterialityImpactUnknown},
			})
		}
		targetRefs := make([]string, 0, 1+len(plan.subsequent))
		targetRefs = append(targetRefs, "monthly-close:"+canon.Month)
		for _, sub := range plan.subsequent {
			targetRefs = append(targetRefs, "monthly-close:"+sub.impact.Month)
		}
		recordedUsage, err := recordStandingAuthUsageForEvalTx(
			tx,
			*clock,
			evalRes,
			scope.ActorID,
			StandingAuthClassImmaterialRestatement,
			"restate-month",
			idemKey,
			aggUSD,
			targetRefs,
			canon.ActorEntityID,
			canon.SourceDocID,
			canon.ProposalID,
		)
		if err != nil {
			return zero, err
		}
		usageEnv = &recordedUsage
	} else {
		for i, approverID := range canon.ApprovedBy {
			if _, _, err := readActiveHouseholdEntity(tx, approverID); err != nil {
				if errors.Is(err, ErrNotFound) {
					return zero, contractjson.At("approvedBy", contractjson.At(fmt.Sprintf("%d", i), fmt.Errorf("approver %q does not reference an active household entity", approverID)))
				}
				return zero, err
			}
		}
	}

	now = normalizeTxNow(now)
	writeRestatedMonth := func(mp restatementMonthPlan, cascaded bool) (VersionedEnvelope[MonthlyClose], error) {
		nextRev := mp.priorRev + 1
		meta := &MonthlyCloseRestatementMeta{
			PriorRevision:              mp.priorEnv.Revision,
			PriorSnapshotDigest:        mp.priorEnv.Payload.SnapshotDigest,
			TriggerMonth:               canon.Month,
			Cascaded:                   cascaded,
			Reason:                     canon.Reason,
			GrossAccountDelta:          mp.impact.GrossAccountDelta,
			NetWorthDelta:              mp.impact.NetWorthDelta,
			AggregateMaterialityImpact: plan.preview.AggregateMaterialityImpact,
			SupportingEvidenceRefs:     slices.Clone(canon.SupportingEvidenceRefs),
		}
		if usingStandingAuth {
			meta.AuthorizationMode = MonthlyCloseRestatementAuthStandingAuth
			meta.StandingAuthGrantID = evalRes.GrantID
			meta.StandingAuthActorID = scope.ActorID
			meta.StandingAuthUsageID = usageEnv.Payload.ID
		} else {
			meta.AuthorizationMode = MonthlyCloseRestatementAuthExplicitApproval
			meta.ApprovedBy = slices.Clone(canon.ApprovedBy)
		}

		payload, err := (MonthlyClose{
			Month:               mp.impact.Month,
			MonthStart:          mp.recomputed.MonthStart,
			MonthEnd:            mp.recomputed.MonthEnd,
			ClosedAsOf:          plan.preview.ResolvedAsOf,
			SnapshotDigest:      plan.preview.CurrentSnapshotDigest,
			DomainDigests:       maps.Clone(plan.liveDomainDigests),
			Gates:               cloneMonthlyCloseGates(mp.recomputed.Gates),
			BalanceSheet:        cloneMonthlyCloseBalanceSheet(mp.recomputed.BalanceSheet),
			SweepSummary:        cloneMonthlyCloseSweepSummary(mp.recomputed.SweepSummary),
			MandateSummary:      cloneMonthlyCloseMandateSummary(mp.recomputed.MandateSummary),
			ReviewSummary:       cloneMonthlyCloseReviewSummary(mp.recomputed.ReviewSummary),
			CompletenessSummary: cloneMonthlyCloseCompletenessSummary(mp.recomputed.CompletenessSummary),
			Restatement:         meta,
			Notes:               canon.Notes,
		}).Canonical()
		if err != nil {
			return VersionedEnvelope[MonthlyClose]{}, err
		}

		env := VersionedEnvelope[MonthlyClose]{
			SchemaVersion: MonthlyCloseSchemaVersion,
			Revision:      RevisionFromInt64(nextRev),
			Status:        EnvelopeStatusActive,
			EffectiveAt:   mp.recomputed.MonthEnd,
			RecordedAt:    now.Format(time.RFC3339Nano),
			ActorEntityID: canon.ActorEntityID,
			SourceDocID:   canon.SourceDocID,
			ProposalID:    canon.ProposalID,
			Payload:       payload,
		}
		currentBytes, payloadRaw, err := encodeMonthlyCloseCurrentRecord(env, nextRev)
		if err != nil {
			return VersionedEnvelope[MonthlyClose]{}, err
		}
		if err := storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  monthlyCloseCollection,
			RevisionCollection: monthlyCloseRevisionCollection,
			EntityParts:        []string{mp.impact.Month},
			CurrentValue:       currentBytes,
			SchemaVersion:      MonthlyCloseSchemaVersion,
			Revision:           nextRev,
			EffectiveAt:        mp.recomputed.MonthEnd,
			RecordedAt:         now,
			ActorEntityID:      canon.ActorEntityID,
			SourceDocID:        canon.SourceDocID,
			ProposalID:         canon.ProposalID,
			Payload:            payloadRaw,
		}); err != nil {
			return VersionedEnvelope[MonthlyClose]{}, err
		}
		return env, nil
	}

	targetEnv, err := writeRestatedMonth(plan.target, false)
	if err != nil {
		return zero, err
	}
	cascadedEnvs := make([]VersionedEnvelope[MonthlyClose], 0, len(plan.subsequent))
	for _, sub := range plan.subsequent {
		subEnv, err := writeRestatedMonth(sub, true)
		if err != nil {
			return zero, err
		}
		cascadedEnvs = append(cascadedEnvs, subEnv)
	}

	return RestateMonthResult{
		Month:                      canon.Month,
		ResolvedAsOf:               plan.preview.ResolvedAsOf,
		ResolvedReportingTimezone:  plan.preview.ResolvedReportingTimezone,
		CascadeSubsequent:          canon.EffectiveCascadeSubsequent(),
		AggregateMaterialityImpact: plan.preview.AggregateMaterialityImpact,
		Target:                     targetEnv,
		Cascaded:                   cascadedEnvs,
		StandingAuthUsage:          usageEnv,
	}, nil
}

func computeRestatementAccountDeltas(preBS, postBS MonthlyCloseBalanceSheet) []MonthlyCloseRestatementAccountDelta {
	preByKey := make(map[balanceSheetAccountKey]MonthlyCloseBalanceSheetAccount, len(preBS.Accounts))
	for _, acct := range preBS.Accounts {
		preByKey[balanceSheetAccountKey{Sleeve: acct.Sleeve, Source: acct.Source, ID: acct.ID}] = acct
	}
	postByKey := make(map[balanceSheetAccountKey]MonthlyCloseBalanceSheetAccount, len(postBS.Accounts))
	for _, acct := range postBS.Accounts {
		postByKey[balanceSheetAccountKey{Sleeve: acct.Sleeve, Source: acct.Source, ID: acct.ID}] = acct
	}

	keys := make([]balanceSheetAccountKey, 0, len(preByKey)+len(postByKey))
	for k := range preByKey {
		keys = append(keys, k)
	}
	for k := range postByKey {
		if _, exists := preByKey[k]; !exists {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b balanceSheetAccountKey) int {
		if c := strings.Compare(a.Sleeve, b.Sleeve); c != 0 {
			return c
		}
		if c := strings.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})

	deltas := []MonthlyCloseRestatementAccountDelta{}
	for _, k := range keys {
		preAcct, inPre := preByKey[k]
		postAcct, inPost := postByKey[k]
		if inPre && inPost && balanceSheetAccountEqual(preAcct, postAcct) {
			continue
		}
		var preBal, postBal, deltaBal Balance
		switch {
		case inPre && inPost:
			preBal = preAcct.Value
			postBal = postAcct.Value
			if preV, ok1 := preBal.Value(); ok1 {
				if postV, ok2 := postBal.Value(); ok2 {
					diff := new(big.Int).Sub(big.NewInt(postV.Cents()), big.NewInt(preV.Cents()))
					if diff.IsInt64() {
						deltaBal = KnownBalance(USDFromCents(diff.Int64()))
					}
				}
			}
		case inPost:
			preBal = KnownBalance(USDFromCents(0))
			postBal = postAcct.Value
			deltaBal = postAcct.Value
		case inPre:
			preBal = preAcct.Value
			postBal = KnownBalance(USDFromCents(0))
			if preV, ok1 := preBal.Value(); ok1 {
				neg := new(big.Int).Neg(big.NewInt(preV.Cents()))
				if neg.IsInt64() {
					deltaBal = KnownBalance(USDFromCents(neg.Int64()))
				}
			}
		}
		deltas = append(deltas, MonthlyCloseRestatementAccountDelta{
			Sleeve:          k.Sleeve,
			Source:          k.Source,
			ID:              k.ID,
			PriorValue:      preBal,
			RecomputedValue: postBal,
			Delta:           deltaBal,
		})
	}
	return deltas
}

func isDownstreamClosedMonthAffected(
	prior MonthlyClose,
	recomputed MonthlyCloseStatusResult,
	grossDelta Balance,
) bool {
	if !prior.BalanceSheet.Complete || !recomputed.BalanceSheet.Complete {
		return true
	}
	v, known := grossDelta.Value()
	if !known || v.Cents() != 0 {
		return true
	}
	if len(computeRestatementAccountDeltas(prior.BalanceSheet, recomputed.BalanceSheet)) > 0 {
		return true
	}
	if len(prior.Gates) != len(recomputed.Gates) {
		return true
	}
	for i := range prior.Gates {
		if prior.Gates[i].Code != recomputed.Gates[i].Code ||
			prior.Gates[i].Status != recomputed.Gates[i].Status ||
			prior.Gates[i].Blocking != recomputed.Gates[i].Blocking {
			return true
		}
	}
	return false
}
