package planning

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

const (
	monthlyCloseBlockerMonthStillOpen         = "month_still_open"
	monthlyCloseBlockerBeforeEarliestEligible = "before_earliest_eligible_date"
)

// MonthlyCloseStatus deterministically evaluates whole-household monthly close
// readiness across all 4 states (open, needs_reconciliation, ready, closed),
// the canonical 6-gate checklist (plus optional 7th financial_completeness gate
// when opted in via includeCompleteness, requireFinancialCompleteness, or
// applyClosePolicy with an active ClosePolicy), and closed 6-state SLO status
// inside a single read-only snapshot transaction. When the requested month is
// already closed, it returns the persisted immutable MonthlyClose envelope
// alongside live post-close drift detection across all 21 non-monthlyCloses
// household domains.
func (h *Household) MonthlyCloseStatus(
	ctx context.Context,
	req MonthlyCloseStatusRequest,
) (MonthlyCloseStatusResult, error) {
	if err := ctx.Err(); err != nil {
		return MonthlyCloseStatusResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return MonthlyCloseStatusResult{}, err
	}
	var (
		scoped  bool
		evalNow time.Time
	)
	if h.isStandingAuthScoped() {
		scoped = true
		evalNow, err = h.standingAuthScope.sampleEvalInstant()
		if err != nil {
			return MonthlyCloseStatusResult{}, err
		}
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (MonthlyCloseStatusResult, error) {
		var clockPtr *resolvedStandingAuthClock
		if scoped {
			clock, clockErr := resolveStandingAuthClockTx(tx, evalNow)
			if clockErr != nil {
				return MonthlyCloseStatusResult{}, clockErr
			}
			clockPtr = &clock
		}
		res, _, _, err := monthlyCloseStatusTx(ctx, tx, h.path, canon, clockPtr, false)
		return res, err
	})
}

// CloseMonth atomically re-evaluates MonthlyClose readiness inside a single
// write transaction and persists an immutable revision-1
// VersionedEnvelope[MonthlyClose] to v1/monthlyclose and v1/monthlycloserev.
//
// When standingAuth is supplied on a host-scoped *Household handle, CloseMonth
// enforces monthly_close authorization ($0.00 usage receipt in
// (grantId, monthly_close, periodKey)), expectedSnapshotDigest, host-bound
// evaluation date, ClosePolicy earliestEligibleDay cutoff, and A2 completeness
// rules atomically in one transaction. When idempotent is true on an already
// closed month with zero post-close drift, it returns the active revision with
// zero writes; on a drifted closed month it fails closed with ErrAlreadyExists.
//
// It fails closed with zero mutation when:
//   - standingAuth is supplied without host scope or omitted on a scoped handle,
//   - standing authorization is denied, stale, or awaiting evidence,
//   - the month is already closed (unless idempotent: true with zero drift),
//   - resolved asOf precedes monthEnd or ClosePolicy earliestEligibleDate,
//   - any blocking gate (Gates 1-4, or Gate 7 when required) fails, or
//   - optional actorEntityId / sourceDocId provenance does not reference an
//     active C0 HouseholdEntity / DocumentRef.
func (h *Household) CloseMonth(
	ctx context.Context,
	req CloseMonthRequest,
) (VersionedEnvelope[MonthlyClose], error) {
	if err := ctx.Err(); err != nil {
		return VersionedEnvelope[MonthlyClose]{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return VersionedEnvelope[MonthlyClose]{}, err
	}
	usingStandingAuth, evalNow, err := prepareStandingAuthOp(h, canon.StandingAuth)
	if err != nil {
		return VersionedEnvelope[MonthlyClose]{}, err
	}
	txNow := evalNow
	if !usingStandingAuth {
		txNow = time.Now().UTC()
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[MonthlyClose], error) {
		var clockPtr *resolvedStandingAuthClock
		if usingStandingAuth {
			clock, clockErr := resolveStandingAuthClockTx(tx, evalNow)
			if clockErr != nil {
				return VersionedEnvelope[MonthlyClose]{}, clockErr
			}
			clockPtr = &clock
		}
		return closeMonthTx(ctx, tx, h.path, txNow, canon, h.standingAuthScope, clockPtr)
	})
}

func decodeMonthlyCloseStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[MonthlyClose], error) {
	var zero VersionedEnvelope[MonthlyClose]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored monthly close record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored monthly close record revision")
	}
	env, err := DecodeVersioned[MonthlyClose]([]byte(stored.Envelope), MonthlyCloseSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored monthly close revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, fmt.Errorf("invalid stored monthly close payload: %w", err)
	}
	if stored.Revision == 1 && canon.Restatement != nil {
		return 0, zero, errors.New("stored revision 1 monthly close must not include restatement metadata")
	}
	if stored.Revision >= 2 {
		if canon.Restatement == nil {
			return 0, zero, fmt.Errorf("stored revision %d monthly close requires restatement metadata", stored.Revision)
		}
		if canon.Restatement.PriorRevision != RevisionFromInt64(stored.Revision-1) {
			return 0, zero, fmt.Errorf("stored revision %d monthly close restatement priorRevision %q does not equal %d", stored.Revision, canon.Restatement.PriorRevision, stored.Revision-1)
		}
	}
	env.Payload = canon
	return stored.Revision, env, nil
}

func encodeMonthlyCloseCurrentRecord(env VersionedEnvelope[MonthlyClose], rev int64) ([]byte, json.RawMessage, error) {
	payloadRaw, err := json.Marshal(env.Payload)
	if err != nil {
		return nil, nil, err
	}
	envJSON, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
		SchemaVersion: env.SchemaVersion,
		Revision:      env.Revision.String(),
		Status:        storage.EnvelopeStatus(env.Status),
		EffectiveAt:   env.EffectiveAt,
		RecordedAt:    env.RecordedAt,
		ActorEntityID: env.ActorEntityID,
		SourceDocID:   env.SourceDocID,
		ProposalID:    env.ProposalID,
		Payload:       json.RawMessage(payloadRaw),
	})
	if err != nil {
		return nil, nil, err
	}
	currentBytes, err := json.Marshal(storage.RevisionRecord{
		Revision: rev,
		Envelope: string(envJSON),
	})
	if err != nil {
		return nil, nil, err
	}
	return currentBytes, json.RawMessage(payloadRaw), nil
}

func readActiveMonthlyCloseTx(tx household.Reader, month string) (VersionedEnvelope[MonthlyClose], bool, error) {
	var zero VersionedEnvelope[MonthlyClose]
	raw, err := tx.Get(household.Key{Collection: monthlyCloseCollection, Parts: []string{month}})
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return zero, false, nil
		}
		return zero, false, err
	}
	_, env, err := decodeMonthlyCloseStoredEnvelope(raw)
	if err != nil {
		return zero, false, err
	}
	if env.Status != EnvelopeStatusActive {
		return zero, false, nil
	}
	if env.Payload.Month != month {
		return zero, false, fmt.Errorf("stored monthly close payload month %q does not match key %q", env.Payload.Month, month)
	}
	return env, true, nil
}

func listRecentClosedMonthsTx(tx household.Reader) ([]string, error) {
	rows, err := tx.Scan(monthlyCloseCollection, household.ScanOptions{})
	if err != nil {
		return nil, err
	}
	months := make([]string, 0, len(rows))
	for _, row := range rows {
		if len(row.Parts) != 1 {
			return nil, fmt.Errorf("unexpected monthly close key %v", row.Parts)
		}
		_, env, err := decodeMonthlyCloseStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if env.Payload.Month != row.Parts[0] {
			return nil, fmt.Errorf("stored monthly close payload month %q does not match key %q", env.Payload.Month, row.Parts[0])
		}
		months = append(months, row.Parts[0])
	}
	slices.SortFunc(months, func(a, b string) int {
		return strings.Compare(b, a)
	})
	return months, nil
}

// monthlyCloseDomainDigests extracts all 21 canonical financial domain digests
// from stateSummaryTx and hashes them deterministically into one snapshot
// digest. Excluding monthlyCloses ensures closing a month never triggers
// spurious self-drift or cross-month drift on already-closed records; excluding
// A1 operational metadata (dataSources, syncCoverages, sourceRecords), C10
// forward-planning domains (householdGoals, householdLifeEvents, baselinePlans),
// C11 tax-year evidence domains (taxYearPositions, privateBusinessK1s), and C11
// field-level evidence/intake provenance (evidenceRefs, extractionIntakes)
// ensures post-close provenance bookkeeping never flips changedSinceClose on an
// already-closed month (Financial Cases 5 & 6).
func monthlyCloseDomainDigests(state HouseholdState) (string, map[string]string) {
	digests := map[string]string{
		"budget":            state.Budget.Digest,
		"bank":              state.Bank.Digest,
		"envelopes":         state.Envelopes.Digest,
		"loans":             state.Loans.Digest,
		"scenarios":         state.Scenarios.Digest,
		"accounts":          state.Accounts.Digest,
		"quotes":            state.Quotes.Digest,
		"currency":          state.Currency.Digest,
		"reference":         state.Reference.Digest,
		"reviews":           state.Reviews.Digest,
		"householdEntities": state.HouseholdEntities.Digest,
		"estateInstruments": state.EstateInstruments.Digest,
		"ownershipEdges":    state.OwnershipEdges.Digest,
		"documents":         state.Documents.Digest,
		"advisors":          state.Advisors.Digest,
		"otherAssets":       state.OtherAssets.Digest,
		"insurancePolicies": state.InsurancePolicies.Digest,
		"householdMandate":  state.HouseholdMandate.Digest,
		"changeProposals":   state.ChangeProposals.Digest,
		"decisionRecords":   state.DecisionRecords.Digest,
		"exceptionStates":   state.ExceptionStates.Digest,
	}
	overall := sha256.New()
	fmt.Fprintf(overall, "budget=%s\nbank=%s\nenvelopes=%s\nloans=%s\nscenarios=%s\naccounts=%s\nquotes=%s\ncurrency=%s\nreference=%s\nreviews=%s\nhouseholdEntities=%s\nestateInstruments=%s\nownershipEdges=%s\ndocuments=%s\nadvisors=%s\notherAssets=%s\ninsurancePolicies=%s\nhouseholdMandate=%s\nchangeProposals=%s\ndecisionRecords=%s\nexceptionStates=%s\n",
		state.Budget.Digest, state.Bank.Digest, state.Envelopes.Digest, state.Loans.Digest,
		state.Scenarios.Digest, state.Accounts.Digest, state.Quotes.Digest,
		state.Currency.Digest, state.Reference.Digest, state.Reviews.Digest,
		state.HouseholdEntities.Digest, state.EstateInstruments.Digest, state.OwnershipEdges.Digest,
		state.Documents.Digest, state.Advisors.Digest, state.OtherAssets.Digest, state.InsurancePolicies.Digest,
		state.HouseholdMandate.Digest,
		state.ChangeProposals.Digest, state.DecisionRecords.Digest, state.ExceptionStates.Digest)
	return hex.EncodeToString(overall.Sum(nil)), digests
}

func diffMonthlyCloseDomains(
	closedDigest string,
	closedDomains map[string]string,
	liveDigest string,
	liveDomains map[string]string,
) (bool, []string) {
	changed := []string{}
	keys := make(map[string]struct{}, len(closedDomains)+len(liveDomains))
	for k := range closedDomains {
		keys[k] = struct{}{}
	}
	for k := range liveDomains {
		keys[k] = struct{}{}
	}
	for k := range keys {
		if closedDomains[k] != liveDomains[k] {
			changed = append(changed, k)
		}
	}
	slices.Sort(changed)
	return len(changed) > 0 || closedDigest != liveDigest, changed
}

func computeMonthlyCloseSLOSummary(
	month string,
	resolvedAsOf string,
	closedAsOf string,
	isClosed bool,
	policyEnv VersionedEnvelope[ClosePolicy],
) (MonthlyCloseSLOSummary, error) {
	start, err := parseBillVarianceMonth(month, "month")
	if err != nil {
		return MonthlyCloseSLOSummary{}, err
	}
	next := start.AddDate(0, 1, 0)
	if next.Year() > monthlyCloseMaxCivilYear {
		return MonthlyCloseSLOSummary{}, contractjson.At("month", fmt.Errorf("next month after %s exceeds %d", month, monthlyCloseMaxCivilYear))
	}
	p := policyEnv.Payload
	earliestDate := time.Date(next.Year(), next.Month(), p.EarliestEligibleDay, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	targetDate := time.Date(next.Year(), next.Month(), p.TargetCloseDay, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	escalationDate := time.Date(next.Year(), next.Month(), p.EscalationDay, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)

	out := MonthlyCloseSLOSummary{
		PolicyRevision:       policyEnv.Revision,
		ReportingTimezone:    p.ReportingTimezone,
		EarliestEligibleDate: earliestDate,
		TargetCloseDate:      targetDate,
		EscalationDate:       escalationDate,
	}
	if isClosed {
		out.ClosedAsOf = closedAsOf
		out.EligibleToClose = true
		if closedAsOf <= targetDate {
			out.SLOStatus = MonthlyCloseSLOStatusMet
		} else {
			out.SLOStatus = MonthlyCloseSLOStatusMetLate
		}
		return out, nil
	}
	switch {
	case resolvedAsOf < earliestDate:
		out.SLOStatus = MonthlyCloseSLOStatusNotYetEligible
		out.EligibleToClose = false
	case resolvedAsOf <= targetDate:
		out.SLOStatus = MonthlyCloseSLOStatusOnTrack
		out.EligibleToClose = true
	case resolvedAsOf <= escalationDate:
		out.SLOStatus = MonthlyCloseSLOStatusPastTarget
		out.EligibleToClose = true
	default:
		out.SLOStatus = MonthlyCloseSLOStatusEscalated
		out.EligibleToClose = true
	}
	return out, nil
}

func resolveMonthlyCloseDateTx(
	tx household.Reader,
	asOf string,
	asOfInstant string,
	scopedClock *resolvedStandingAuthClock,
) (resolvedAsOf string, resolvedTZ string, policyEnv *VersionedEnvelope[ClosePolicy], hasPolicy bool, err error) {
	policyEnv, hasPolicy, err = readActiveClosePolicyTx(tx)
	if err != nil {
		return "", "", nil, false, err
	}
	var policyPtr *ClosePolicy
	if hasPolicy {
		p := policyEnv.Payload
		policyPtr = &p
	}
	if scopedClock != nil && asOf == "" && asOfInstant == "" {
		return scopedClock.AuthEvalDate, scopedClock.ReportingTimezone, policyEnv, hasPolicy, nil
	}
	resolved, err := ResolveCloseAsOfDate(asOf, asOfInstant, policyPtr)
	if err != nil {
		return "", "", nil, false, err
	}
	if scopedClock != nil && resolved.AsOf > scopedClock.AuthEvalDate {
		return "", "", nil, false, newStandingAuthDeniedError(StandingAuthReasonEvaluationDateExceedsHostClock)
	}
	return resolved.AsOf, resolved.ReportingTimezone, policyEnv, hasPolicy, nil
}

func applyClosePolicyToStatusRequest(
	req MonthlyCloseStatusRequest,
	policy ClosePolicy,
	usingStandingAuth bool,
) (MonthlyCloseStatusRequest, error) {
	out := req
	if policy.RequireFinancialCompleteness {
		out.IncludeCompleteness = true
		out.RequireFinancialCompleteness = true
	}
	if out.AllowAuthorizedExceptions == nil {
		v := policy.AllowAuthorizedExceptions
		out.AllowAuthorizedExceptions = &v
	} else if usingStandingAuth && !policy.AllowAuthorizedExceptions && *out.AllowAuthorizedExceptions {
		return MonthlyCloseStatusRequest{}, contractjson.At("allowAuthorizedExceptions",
			errors.New("cannot enable allowAuthorizedExceptions when active close policy sets allowAuthorizedExceptions=false"))
	}
	if out.QuoteMaxAgeDays == nil {
		v := policy.QuoteMaxAgeDays
		out.QuoteMaxAgeDays = &v
	} else if usingStandingAuth && *out.QuoteMaxAgeDays > policy.QuoteMaxAgeDays {
		return MonthlyCloseStatusRequest{}, contractjson.At("quoteMaxAgeDays",
			fmt.Errorf("quoteMaxAgeDays (%d) cannot exceed active close policy quoteMaxAgeDays (%d) under standing authorization", *out.QuoteMaxAgeDays, policy.QuoteMaxAgeDays))
	}
	if len(out.CompletenessExcludedDomains) == 0 && len(policy.ExcludedCompletenessDomains) > 0 {
		out.CompletenessExcludedDomains = slices.Clone(policy.ExcludedCompletenessDomains)
	} else if usingStandingAuth && len(out.CompletenessExcludedDomains) > 0 {
		for i, dom := range out.CompletenessExcludedDomains {
			if !slices.Contains(policy.ExcludedCompletenessDomains, dom) {
				return MonthlyCloseStatusRequest{}, contractjson.At("completenessExcludedDomains",
					contractjson.At(fmt.Sprintf("%d", i), fmt.Errorf("domain %q is not excluded by active close policy", dom)))
			}
		}
	}
	if len(out.CompletenessExcludedTargets) == 0 && len(policy.ExcludedCompletenessTargets) > 0 {
		out.CompletenessExcludedTargets = slices.Clone(policy.ExcludedCompletenessTargets)
	} else if usingStandingAuth && len(out.CompletenessExcludedTargets) > 0 {
		for i, target := range out.CompletenessExcludedTargets {
			if !slices.Contains(policy.ExcludedCompletenessTargets, target) {
				return MonthlyCloseStatusRequest{}, contractjson.At("completenessExcludedTargets",
					contractjson.At(fmt.Sprintf("%d", i), fmt.Errorf("target %q is not excluded by active close policy", target)))
			}
		}
	}
	return out, nil
}

func balanceSheetAccountRefsTx(tx household.Reader, bs MonthlyCloseBalanceSheet) []SourceTargetRef {
	seen := make(map[SourceTargetRef]struct{}, len(bs.Accounts))
	var refs []SourceTargetRef
	for _, acct := range bs.Accounts {
		var (
			ref SourceTargetRef
			err error
		)
		switch acct.Source {
		case "bank-register":
			if tx != nil {
				ref, err = resolveBankDestinationTargetRefTx(tx, acct.ID, false)
			} else {
				ref, err = FormatSourceTargetRef(SourceTargetBank, acct.ID)
			}
		case "native-budget", "bank", "native-bank":
			ref, err = FormatSourceTargetRef(SourceTargetBank, acct.ID)
		case "card", "credit-card":
			ref, err = FormatSourceTargetRef(SourceTargetCard, acct.ID)
		case "invest", "brokerage", "investment":
			ref, err = FormatSourceTargetRef(SourceTargetAccount, acct.ID)
		case "lender-loan", "lender-escrow", "loan":
			ref, err = FormatSourceTargetRef(SourceTargetLoan, acct.ID)
		case "real-estate", "property":
			ref, err = FormatSourceTargetRef(SourceTargetProperty, acct.ID)
		case "other-asset", "other":
			ref, err = FormatSourceTargetRef(SourceTargetOther, acct.ID)
		default:
			continue
		}
		if err != nil || ref.IsEmpty() {
			continue
		}
		if _, dup := seen[ref]; !dup {
			seen[ref] = struct{}{}
			refs = append(refs, ref)
		}
	}
	slices.SortFunc(refs, func(a, b SourceTargetRef) int {
		return strings.Compare(string(a), string(b))
	})
	return refs
}

func monthlyCloseStatusTx(
	ctx context.Context,
	tx household.Reader,
	path string,
	canon MonthlyCloseStatusRequest,
	scopedClock *resolvedStandingAuthClock,
	usingStandingAuth bool,
) (MonthlyCloseStatusResult, map[string]string, string, error) {
	var zero MonthlyCloseStatusResult
	if err := ctx.Err(); err != nil {
		return zero, nil, "", err
	}
	if tx == nil {
		return zero, nil, "", contractjson.Invalid(errors.New("household reader is required"))
	}

	monthStart, monthEnd, err := monthlyCloseMonthBounds(canon.Month)
	if err != nil {
		return zero, nil, "", err
	}

	resolvedAsOf, resolvedTZ, policyEnv, hasPolicy, err := resolveMonthlyCloseDateTx(tx, canon.AsOf, canon.AsOfInstant, scopedClock)
	if err != nil {
		return zero, nil, "", err
	}
	canon.AsOf = resolvedAsOf
	canon.AsOfInstant = ""

	if canon.ApplyClosePolicy && hasPolicy {
		canon, err = applyClosePolicyToStatusRequest(canon, policyEnv.Payload, usingStandingAuth)
		if err != nil {
			return zero, nil, "", err
		}
	}

	state, err := stateSummaryTx(tx)
	if err != nil {
		return zero, nil, "", err
	}
	currentSnapshotDigest, liveDomainDigests := monthlyCloseDomainDigests(state)

	recentClosedMonths, err := listRecentClosedMonthsTx(tx)
	if err != nil {
		return zero, nil, "", err
	}

	// State 1 (highest precedence): already closed.
	closedEnv, isClosed, err := readActiveMonthlyCloseTx(tx, canon.Month)
	if err != nil {
		return zero, nil, "", err
	}
	if isClosed {
		changed, changedDomains := diffMonthlyCloseDomains(
			closedEnv.Payload.SnapshotDigest,
			closedEnv.Payload.DomainDigests,
			currentSnapshotDigest,
			liveDomainDigests,
		)
		var (
			closeSLO  *MonthlyCloseSLOSummary
			sloStatus string
		)
		if hasPolicy {
			slo, sloErr := computeMonthlyCloseSLOSummary(canon.Month, resolvedAsOf, closedEnv.Payload.ClosedAsOf, true, *policyEnv)
			if sloErr != nil {
				return zero, nil, "", sloErr
			}
			closeSLO = &slo
			sloStatus = slo.SLOStatus
		}
		closedCopy := cloneMonthlyCloseEnvelope(closedEnv)
		return MonthlyCloseStatusResult{
			Month:                     canon.Month,
			MonthStart:                monthStart,
			MonthEnd:                  monthEnd,
			AsOf:                      resolvedAsOf,
			ResolvedAsOf:              resolvedAsOf,
			ResolvedReportingTimezone: resolvedTZ,
			Status:                    MonthlyCloseStatusClosed,
			CanClose:                  false,
			Blockers:                  []string{},
			Gates:                     cloneMonthlyCloseGates(closedEnv.Payload.Gates),
			BalanceSheet:              cloneMonthlyCloseBalanceSheet(closedEnv.Payload.BalanceSheet),
			SweepSummary:              cloneMonthlyCloseSweepSummary(closedEnv.Payload.SweepSummary),
			MandateSummary:            cloneMonthlyCloseMandateSummary(closedEnv.Payload.MandateSummary),
			ReviewSummary:             cloneMonthlyCloseReviewSummary(closedEnv.Payload.ReviewSummary),
			CompletenessSummary:       cloneMonthlyCloseCompletenessSummary(closedEnv.Payload.CompletenessSummary),
			CloseSLO:                  closeSLO,
			SLOStatus:                 sloStatus,
			ClosedRecord:              &closedCopy,
			RecentClosedMonths:        recentClosedMonths,
			CurrentSnapshotDigest:     currentSnapshotDigest,
			ChangedSinceClose:         changed,
			ChangedDomainsSinceClose:  changedDomains,
		}, liveDomainDigests, state.Digest, nil
	}

	var (
		closeSLO  *MonthlyCloseSLOSummary
		sloStatus string
	)
	if hasPolicy {
		slo, sloErr := computeMonthlyCloseSLOSummary(canon.Month, resolvedAsOf, "", false, *policyEnv)
		if sloErr != nil {
			return zero, nil, "", sloErr
		}
		closeSLO = &slo
		sloStatus = slo.SLOStatus
	}

	// Optional scenario resolution (explicit scenario, or sole / "default" active scenario).
	return evaluateLiveMonthlyCloseTx(ctx, tx, path, canon, monthStart, monthEnd, resolvedAsOf, resolvedTZ, closeSLO, sloStatus, recentClosedMonths, currentSnapshotDigest, liveDomainDigests, state.Digest)
}

func evaluateLiveMonthlyCloseTx(
	ctx context.Context,
	tx household.Reader,
	path string,
	canon MonthlyCloseStatusRequest,
	monthStart string,
	monthEnd string,
	resolvedAsOf string,
	resolvedTZ string,
	closeSLO *MonthlyCloseSLOSummary,
	sloStatus string,
	recentClosedMonths []string,
	currentSnapshotDigest string,
	liveDomainDigests map[string]string,
	stateDigest string,
) (MonthlyCloseStatusResult, map[string]string, string, error) {
	var zero MonthlyCloseStatusResult
	scenarioID, scenarioPlan, hasScenario, err := resolveMonthlyCloseScenarioTx(tx, canon.Scenario)
	if err != nil {
		return zero, nil, "", err
	}

	plan, err := budget.Records(ctx, tx)
	if err != nil {
		return zero, nil, "", err
	}
	bm, err := monthlyBudget(ctx, tx, canon.Month)
	if err != nil {
		return zero, nil, "", err
	}

	nonCardDests, cardDests := monthlyCloseBankDestinations(plan, monthEnd)

	// Gate 1: budget_close (blocking).
	gate1 := evaluateMonthlyCloseBudgetGate(canon.Month, bm)

	// Gate 2: bank_reconciliation (blocking).
	gate2, err := evaluateMonthlyCloseBankGate(plan, nonCardDests, monthStart, monthEnd)
	if err != nil {
		return zero, nil, "", err
	}

	// Gate 3: card_statements (blocking).
	gate3, err := evaluateMonthlyCloseCardGate(plan, cardDests, canon.Month, monthStart, monthEnd)
	if err != nil {
		return zero, nil, "", err
	}

	// Gate 4: quote_freshness (blocking).
	gate4, err := evaluateMonthlyCloseQuoteGate(tx, canon, monthEnd, scenarioPlan, hasScenario)
	if err != nil {
		return zero, nil, "", err
	}

	// Gate 5: sweep_review (non-blocking).
	gate5, sweepSummary, err := evaluateMonthlyCloseSweepGate(ctx, tx, plan, canon)
	if err != nil {
		return zero, nil, "", err
	}

	// Gate 6: mandate_compliance (non-blocking).
	gate6, mandateSummary, err := evaluateMonthlyCloseMandateGate(ctx, tx, canon, monthEnd)
	if err != nil {
		return zero, nil, "", err
	}

	gates := []MonthlyCloseGateResult{gate1, gate2, gate3, gate4, gate5, gate6}

	// Optional Gate 7: financial_completeness (opt-in via includeCompleteness,
	// requireFinancialCompleteness, or applyClosePolicy with an active ClosePolicy).
	var completenessSummary *MonthlyCloseCompletenessSummary
	if canon.IncludeCompleteness || canon.RequireFinancialCompleteness {
		gate7, compSummary, err := evaluateMonthlyCloseCompletenessGate(ctx, tx, canon, monthStart, monthEnd)
		if err != nil {
			return zero, nil, "", err
		}
		gates = append(gates, gate7)
		completenessSummary = compSummary
	}

	balanceSheet, err := householdBalanceSheetAsOfTx(ctx, tx, monthEnd, canon.RealEstateMarketValues)
	if err != nil {
		return zero, nil, "", err
	}

	var reviewSummary *MonthlyCloseReviewSummary
	if hasScenario {
		reviewAsOf := monthEnd
		if canon.AsOf < monthEnd {
			reviewAsOf = canon.AsOf
		}
		if rev, revErr := reviewTx(tx, path, scenarioID, reviewAsOf); revErr == nil {
			warnings := slices.Clone(rev.Warnings)
			if warnings == nil {
				warnings = []string{}
			}
			reviewSummary = &MonthlyCloseReviewSummary{
				Scenario:       rev.Scenario,
				AsOf:           rev.AsOf,
				CashSource:     rev.CashSource,
				EngineVersion:  rev.EngineVersion,
				NetWorth:       rev.NetWorth,
				LiquidNetWorth: rev.LiquidNetWorth,
				Cash:           rev.Cash,
				Stocks:         rev.Stocks,
				Warnings:       warnings,
			}
		}
	}

	failedBlocking := make([]string, 0, 5)
	for _, g := range gates {
		if g.Blocking && g.Status == MonthlyCloseGateStatusFail {
			failedBlocking = append(failedBlocking, g.Code)
		}
	}

	beforeEarliest := canon.ApplyClosePolicy && closeSLO != nil && resolvedAsOf < closeSLO.EarliestEligibleDate

	var (
		status   string
		canClose bool
		blockers []string
	)
	switch {
	case canon.AsOf < monthEnd:
		status = MonthlyCloseStatusOpen
		canClose = false
		blockers = make([]string, 0, 1+len(failedBlocking))
		blockers = append(blockers, monthlyCloseBlockerMonthStillOpen)
		blockers = append(blockers, failedBlocking...)
	case beforeEarliest:
		status = MonthlyCloseStatusOpen
		canClose = false
		blockers = make([]string, 0, 1+len(failedBlocking))
		blockers = append(blockers, monthlyCloseBlockerBeforeEarliestEligible)
		blockers = append(blockers, failedBlocking...)
	case len(failedBlocking) > 0:
		status = MonthlyCloseStatusNeedsReconciliation
		canClose = false
		blockers = failedBlocking
	default:
		status = MonthlyCloseStatusReady
		canClose = true
		blockers = []string{}
	}

	return MonthlyCloseStatusResult{
		Month:                     canon.Month,
		MonthStart:                monthStart,
		MonthEnd:                  monthEnd,
		AsOf:                      resolvedAsOf,
		ResolvedAsOf:              resolvedAsOf,
		ResolvedReportingTimezone: resolvedTZ,
		Status:                    status,
		CanClose:                  canClose,
		Blockers:                  blockers,
		Gates:                     gates,
		BalanceSheet:              balanceSheet,
		SweepSummary:              sweepSummary,
		MandateSummary:            mandateSummary,
		ReviewSummary:             reviewSummary,
		CompletenessSummary:       completenessSummary,
		CloseSLO:                  closeSLO,
		SLOStatus:                 sloStatus,
		ClosedRecord:              nil,
		RecentClosedMonths:        recentClosedMonths,
		CurrentSnapshotDigest:     currentSnapshotDigest,
		ChangedSinceClose:         false,
		ChangedDomainsSinceClose:  []string{},
	}, liveDomainDigests, stateDigest, nil
}

func closeMonthTx(
	ctx context.Context,
	tx household.Writer,
	path string,
	now time.Time,
	canon CloseMonthRequest,
	scope *StandingAuthorizationScope,
	clock *resolvedStandingAuthClock,
) (VersionedEnvelope[MonthlyClose], error) {
	var zero VersionedEnvelope[MonthlyClose]
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}

	usingStandingAuth := canon.StandingAuth != nil
	statusRes, liveDomainDigests, preStateDigest, err := monthlyCloseStatusTx(
		ctx,
		tx,
		path,
		canon.StatusRequest(),
		clock,
		usingStandingAuth,
	)
	if err != nil {
		return zero, err
	}

	var (
		evalRes EvaluateAuthorizationResult
		idemKey string
	)
	if usingStandingAuth {
		zeroImpact := KnownBalance(USDFromCents(0))
		idemKey = canon.StandingAuth.IdempotencyKey
		if idemKey == "" {
			idemKey = standingAuthDefaultIdemKey("close-month", preStateDigest, canon.Month, statusRes.AsOf)
		}
		completenessStatus := ""
		if statusRes.CompletenessSummary != nil {
			completenessStatus = statusRes.CompletenessSummary.Status
		}
		accountRefs := balanceSheetAccountRefsTx(tx, statusRes.BalanceSheet)
		evalRes, err = evaluateStandingAuthForOpTx(tx, scope, clock, standingAuthOpEvalParams{
			StandingAuth:              canon.StandingAuth,
			OperationClass:            StandingAuthClassMonthlyClose,
			OperationName:             "close-month",
			DomainAsOf:                statusRes.AsOf,
			Domains:                   []string{"close"},
			Accounts:                  accountRefs,
			Impact:                    &zeroImpact,
			ExpectedSnapshotDigest:    canon.StandingAuth.ExpectedSnapshotDigest,
			SourceDocID:               canon.SourceDocID,
			CompletenessStatus:        completenessStatus,
			IdempotencyKey:            idemKey,
			PreMutationSnapshotDigest: preStateDigest,
		})
		if err != nil {
			return zero, err
		}
	}

	if statusRes.Status == MonthlyCloseStatusClosed {
		if canon.Idempotent && !statusRes.ChangedSinceClose && statusRes.ClosedRecord != nil {
			return cloneMonthlyCloseEnvelope(*statusRes.ClosedRecord), nil
		}
		if canon.Idempotent && statusRes.ChangedSinceClose {
			return zero, errAlreadyExists(fmt.Sprintf("monthly close for %s already exists and has drifted since close (%s); use restate-month", canon.Month, strings.Join(statusRes.ChangedDomainsSinceClose, ", ")))
		}
		return zero, errAlreadyExists(fmt.Sprintf("monthly close for %s already exists", canon.Month))
	}
	latestRev, err := storage.LatestRevision(tx, monthlyCloseRevisionCollection, []string{canon.Month})
	if err != nil {
		return zero, err
	}
	if latestRev > 0 {
		return zero, errAlreadyExists(fmt.Sprintf("monthly close for %s already exists", canon.Month))
	}

	if statusRes.Status == MonthlyCloseStatusOpen {
		if statusRes.AsOf < statusRes.MonthEnd {
			return zero, contractjson.At("asOf", fmt.Errorf("cannot close month %s before month end %s", canon.Month, statusRes.MonthEnd))
		}
		if statusRes.CloseSLO != nil && statusRes.AsOf < statusRes.CloseSLO.EarliestEligibleDate {
			return zero, contractjson.At("asOf", fmt.Errorf("cannot close month %s before close policy earliestEligibleDate %s (resolvedAsOf %s in %s)", canon.Month, statusRes.CloseSLO.EarliestEligibleDate, statusRes.AsOf, statusRes.ResolvedReportingTimezone))
		}
		return zero, contractjson.At("asOf", fmt.Errorf("cannot close month %s: month is still open", canon.Month))
	}
	if statusRes.Status == MonthlyCloseStatusNeedsReconciliation {
		return zero, contractjson.Invalid(fmt.Errorf("cannot close month %s: blocking gates failed (%s)", canon.Month, strings.Join(statusRes.Blockers, ", ")))
	}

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

	payload, err := (MonthlyClose{
		Month:               canon.Month,
		MonthStart:          statusRes.MonthStart,
		MonthEnd:            statusRes.MonthEnd,
		ClosedAsOf:          statusRes.AsOf,
		SnapshotDigest:      statusRes.CurrentSnapshotDigest,
		DomainDigests:       maps.Clone(liveDomainDigests),
		Gates:               cloneMonthlyCloseGates(statusRes.Gates),
		BalanceSheet:        cloneMonthlyCloseBalanceSheet(statusRes.BalanceSheet),
		SweepSummary:        cloneMonthlyCloseSweepSummary(statusRes.SweepSummary),
		MandateSummary:      cloneMonthlyCloseMandateSummary(statusRes.MandateSummary),
		ReviewSummary:       cloneMonthlyCloseReviewSummary(statusRes.ReviewSummary),
		CompletenessSummary: cloneMonthlyCloseCompletenessSummary(statusRes.CompletenessSummary),
		Notes:               canon.Notes,
	}).Canonical()
	if err != nil {
		return zero, err
	}

	now = normalizeTxNow(now)
	const closeRev int64 = 1
	env := VersionedEnvelope[MonthlyClose]{
		SchemaVersion: MonthlyCloseSchemaVersion,
		Revision:      RevisionFromInt64(closeRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   statusRes.MonthEnd,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canon.ActorEntityID,
		SourceDocID:   canon.SourceDocID,
		ProposalID:    canon.ProposalID,
		Payload:       payload,
	}
	currentBytes, payloadRaw, err := encodeMonthlyCloseCurrentRecord(env, closeRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  monthlyCloseCollection,
		RevisionCollection: monthlyCloseRevisionCollection,
		EntityParts:        []string{canon.Month},
		CurrentValue:       currentBytes,
		SchemaVersion:      MonthlyCloseSchemaVersion,
		Revision:           closeRev,
		EffectiveAt:        statusRes.MonthEnd,
		RecordedAt:         now,
		ActorEntityID:      canon.ActorEntityID,
		SourceDocID:        canon.SourceDocID,
		ProposalID:         canon.ProposalID,
		Payload:            payloadRaw,
	}); err != nil {
		return zero, err
	}
	if usingStandingAuth {
		if _, err := recordStandingAuthUsageIdempotentTx(
			tx,
			*clock,
			evalRes,
			scope.ActorID,
			StandingAuthClassMonthlyClose,
			"close-month",
			idemKey,
			USDFromCents(0),
			[]string{"monthly-close:" + canon.Month},
			canon.ActorEntityID,
			canon.SourceDocID,
			canon.ProposalID,
		); err != nil {
			return zero, err
		}
	}
	return env, nil
}

func resolveMonthlyCloseScenarioTx(tx household.Reader, requested string) (string, Plan, bool, error) {
	var scenarioID string
	if requested != "" {
		scenarioID = requested
	} else {
		id, err := resolveReviewScenario(tx, "")
		if err != nil {
			if errors.Is(err, ErrScenarioNotFound) || errors.Is(err, ErrInvalidInput) {
				return "", Plan{}, false, nil
			}
			return "", Plan{}, false, err
		}
		scenarioID = id
	}

	s, err := storage.Read(tx, scenarioID)
	if err != nil {
		if errors.Is(err, household.ErrNotFound) || errors.Is(err, storage.ErrScenarioArchived) {
			return "", Plan{}, false, &locatedError{pointer: "/scenario", cause: err}
		}
		return "", Plan{}, false, err
	}
	plan, err := decodeStoredPlan(s.Input)
	if err != nil {
		return "", Plan{}, false, &locatedError{pointer: "/scenario", cause: err}
	}
	return scenarioID, plan, true, nil
}

func monthlyCloseBankDestinations(p budget.Plan, monthEnd string) (nonCard []string, card []string) {
	destinations := map[string]bool{}
	for _, o := range p.BankLedgerBalances {
		if o.Date <= monthEnd {
			destinations[o.Destination] = true
		}
	}
	for _, c := range p.BankCloses {
		if c.Date <= monthEnd {
			destinations[c.Destination] = true
		}
	}
	for _, row := range p.BankPostings {
		if row.Date > monthEnd || row.Deleted {
			continue
		}
		destinations[row.Destination] = true
	}

	cards := map[string]bool{}
	for _, row := range p.BankPostings {
		if row.CreditCard {
			cards[row.Destination] = true
		}
	}

	for id := range destinations {
		if cards[id] {
			card = append(card, id)
		} else {
			nonCard = append(nonCard, id)
		}
	}
	slices.Sort(nonCard)
	slices.Sort(card)
	return nonCard, card
}

func evaluateMonthlyCloseBudgetGate(month string, bm BudgetMonth) MonthlyCloseGateResult {
	if bm.ClosingSource == "reconciled" {
		closingStr := "known"
		if val, known := bm.Closing.Value(); known {
			closingStr = val.String()
		}
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateBudgetClose,
			Blocking: true,
			Status:   MonthlyCloseGateStatusPass,
			Message:  fmt.Sprintf("Budget month %s is reconciled with closing cash %s", month, closingStr),
		}
	}
	return MonthlyCloseGateResult{
		Code:     MonthlyCloseGateBudgetClose,
		Blocking: true,
		Status:   MonthlyCloseGateStatusFail,
		Message:  fmt.Sprintf("Budget month %s is not reconciled (closingSource: %s)", month, bm.ClosingSource),
		Details:  []string{"closingSource:" + bm.ClosingSource},
	}
}

func checkBankDestinationReconciled(plan budget.Plan, dest, monthStart, monthEnd string) (bool, string, error) {
	history, err := bankCloseHistory(plan, dest)
	if err != nil {
		return false, "", err
	}
	if len(history) == 0 {
		return false, fmt.Sprintf("%s: no completed bank reconciliation through %s", dest, monthEnd), nil
	}

	firstStart := ""
	if history[0].Opening != nil {
		firstStart = history[0].Opening.Date
	}

	recognized := map[string]USD{}
	tips := map[string]string{}
	var (
		coverReceipt    *BankReconciliation
		coverCurrent    BankReconciliation
		coverRecognized map[string]USD
		coverIsExact    bool
	)

	for _, old := range history {
		for _, item := range old.Selected {
			root := item.OriginalFITID
			if root == "" {
				root = item.FITID
			}
			recognized[root], err = addMoney(recognized[root], item.Amount)
			if err != nil {
				return false, "", err
			}
			tips[root] = item.FITID
		}
		if old.Status != "reconciled" {
			continue
		}
		if old.Date >= monthEnd && !coverIsExact {
			cur, err := currentBankClose(old, plan, recognized, tips, firstStart)
			if err != nil {
				return false, "", err
			}
			rCopy := old
			coverReceipt = &rCopy
			coverCurrent = cur
			coverRecognized = maps.Clone(recognized)
			coverIsExact = true
		} else if !coverIsExact && old.Date >= monthStart && old.Date < monthEnd {
			cur, err := currentBankClose(old, plan, recognized, tips, firstStart)
			if err != nil {
				return false, "", err
			}
			rCopy := old
			coverReceipt = &rCopy
			coverCurrent = cur
			coverRecognized = maps.Clone(recognized)
		}
	}

	if coverReceipt == nil {
		latest := history[len(history)-1].Date
		return false, fmt.Sprintf("%s: latest bank reconciliation %s precedes %s", dest, latest, monthStart), nil
	}

	if !coverIsExact {
		for _, row := range plan.BankPostings {
			if row.Deleted || row.Destination != dest {
				continue
			}
			if row.Date > coverReceipt.Date && row.Date <= monthEnd {
				return false, fmt.Sprintf("%s: unreconciled postings exist between %s and %s", dest, coverReceipt.Date, monthEnd), nil
			}
		}
	}

	if coverCurrent.CurrentDifference != nil && coverCurrent.CurrentDifference.Cents() != 0 {
		return false, fmt.Sprintf("%s: post-close correction drift %s on reconciliation %s", dest, coverCurrent.CurrentDifference.String(), coverReceipt.Date), nil
	}
	var manualDrift USD
	for _, row := range plan.BankPostings {
		prior, selected := coverRecognized[row.FITID]
		if row.Destination != dest || !selected || row.LastCorrectionID != "" {
			continue
		}
		delta, err := moneyDifference(effectiveBankAmount(row, firstStart, coverReceipt.Date), prior)
		if err != nil {
			return false, "", err
		}
		manualDrift, err = addMoney(manualDrift, delta)
		if err != nil {
			return false, "", err
		}
	}
	if manualDrift.Cents() != 0 {
		return false, fmt.Sprintf("%s: post-close register drift %s on reconciliation %s", dest, USDFromCents(-manualDrift.Cents()).String(), coverReceipt.Date), nil
	}
	return true, "", nil
}

func evaluateMonthlyCloseBankGate(
	plan budget.Plan,
	nonCardDests []string,
	monthStart string,
	monthEnd string,
) (MonthlyCloseGateResult, error) {
	if len(nonCardDests) == 0 {
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateBankReconciliation,
			Blocking: true,
			Status:   MonthlyCloseGateStatusNotApplicable,
			Message:  fmt.Sprintf("no active non-card bank destinations on or before %s", monthEnd),
		}, nil
	}
	failures := []string{}
	for _, dest := range nonCardDests {
		ok, reason, err := checkBankDestinationReconciled(plan, dest, monthStart, monthEnd)
		if err != nil {
			return MonthlyCloseGateResult{}, err
		}
		if !ok {
			failures = append(failures, reason)
		}
	}
	if len(failures) > 0 {
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateBankReconciliation,
			Blocking: true,
			Status:   MonthlyCloseGateStatusFail,
			Message:  fmt.Sprintf("%d of %d non-card bank destination(s) failed reconciliation through %s", len(failures), len(nonCardDests), monthEnd),
			Details:  failures,
		}, nil
	}
	return MonthlyCloseGateResult{
		Code:     MonthlyCloseGateBankReconciliation,
		Blocking: true,
		Status:   MonthlyCloseGateStatusPass,
		Message:  fmt.Sprintf("all %d non-card bank destination(s) reconciled through %s with zero drift", len(nonCardDests), monthEnd),
	}, nil
}

func evaluateMonthlyCloseCardGate(
	plan budget.Plan,
	cardDests []string,
	month string,
	monthStart string,
	monthEnd string,
) (MonthlyCloseGateResult, error) {
	if len(plan.Cards) == 0 && len(cardDests) == 0 {
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateCardStatements,
			Blocking: true,
			Status:   MonthlyCloseGateStatusNotApplicable,
			Message:  fmt.Sprintf("no saved cards or credit-card bank registers on or before %s", monthEnd),
		}, nil
	}

	failures := []string{}
	checkedCycles := 0
	if len(plan.Cards) > 0 {
		startTime, err := parseBillVarianceMonth(month, "month")
		if err != nil {
			return MonthlyCloseGateResult{}, err
		}
		paymentMonths := []time.Time{startTime}
		if nextMonth := startTime.AddDate(0, 1, 0); nextMonth.Year() <= monthlyCloseMaxCivilYear {
			paymentMonths = append(paymentMonths, nextMonth)
		}
		type cycleKey struct {
			cardID string
			close  string
			due    string
		}
		seen := map[cycleKey]bool{}
		cycles := []budget.CardPayment{}
		for _, pm := range paymentMonths {
			for _, pay := range plan.CardPayments(pm) {
				if pay.Close < monthStart || pay.Close > monthEnd {
					continue
				}
				k := cycleKey{cardID: pay.CardID, close: pay.Close, due: pay.Due}
				if seen[k] {
					continue
				}
				seen[k] = true
				cycles = append(cycles, pay)
			}
		}
		slices.SortFunc(cycles, func(a, b budget.CardPayment) int {
			return cmp.Or(
				cmp.Compare(a.Close, b.Close),
				cmp.Compare(a.CardID, b.CardID),
				cmp.Compare(a.Due, b.Due),
			)
		})
		for _, pay := range cycles {
			checkedCycles++
			if !pay.Entered {
				failures = append(failures, fmt.Sprintf("card:%s statement closing %s (payment %s) not entered", pay.CardID, pay.Close, pay.Due))
			}
		}
	}

	for _, dest := range cardDests {
		ok, reason, err := checkBankDestinationReconciled(plan, dest, monthStart, monthEnd)
		if err != nil {
			return MonthlyCloseGateResult{}, err
		}
		if !ok {
			failures = append(failures, "card-register:"+reason)
		}
	}

	if len(failures) > 0 {
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateCardStatements,
			Blocking: true,
			Status:   MonthlyCloseGateStatusFail,
			Message:  fmt.Sprintf("card statement or card-register reconciliation failed (%d issue(s)) for %s", len(failures), month),
			Details:  failures,
		}, nil
	}
	return MonthlyCloseGateResult{
		Code:     MonthlyCloseGateCardStatements,
		Blocking: true,
		Status:   MonthlyCloseGateStatusPass,
		Message:  fmt.Sprintf("all %d card statement cycle(s) and %d card register(s) reconciled for %s", checkedCycles, len(cardDests), month),
	}, nil
}

func collectMonthlyCloseSymbolsTx(
	tx household.Reader,
	monthEnd string,
	scenarioPlan Plan,
	hasScenario bool,
) ([]string, error) {
	seen := map[string]struct{}{}
	addSym := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		if norm, err := quotes.NormalizeSymbol(trimmed); err == nil {
			seen[norm] = struct{}{}
			return
		}
		seen[strings.ToUpper(trimmed)] = struct{}{}
	}

	if err := scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
		history, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}
		d, ok := valuationAsOf(history, monthEnd)
		if !ok || d.Account.Archived {
			return nil
		}
		for _, h := range d.Account.Holdings {
			if h.AssetClass == RebalancingHoldingsAssetClassKindCash || h.Value.Cents() <= 0 {
				continue
			}
			addSym(h.Symbol)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	if hasScenario {
		for _, h := range scenarioPlan.Stocks.IndividualHoldings {
			if h.Shares <= 0 {
				continue
			}
			addSym(h.Ticker)
		}
	}

	symbols := make([]string, 0, len(seen))
	for sym := range seen {
		symbols = append(symbols, sym)
	}
	slices.Sort(symbols)
	return symbols, nil
}

func monthlyCloseDaysBetween(quoteDate, monthEnd string) (int, error) {
	if quoteDate >= monthEnd {
		return 0, nil
	}
	qTime, err := time.Parse(time.DateOnly, quoteDate)
	if err != nil {
		return 0, err
	}
	eTime, err := time.Parse(time.DateOnly, monthEnd)
	if err != nil {
		return 0, err
	}
	return int(eTime.Sub(qTime) / (24 * time.Hour)), nil
}

func evaluateMonthlyCloseQuoteGate(
	tx household.Reader,
	canon MonthlyCloseStatusRequest,
	monthEnd string,
	scenarioPlan Plan,
	hasScenario bool,
) (MonthlyCloseGateResult, error) {
	requiredSymbols, err := collectMonthlyCloseSymbolsTx(tx, monthEnd, scenarioPlan, hasScenario)
	if err != nil {
		return MonthlyCloseGateResult{}, err
	}
	if len(requiredSymbols) == 0 {
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateQuoteFreshness,
			Blocking: true,
			Status:   MonthlyCloseGateStatusNotApplicable,
			Message:  fmt.Sprintf("no non-cash security symbols held on or before %s", monthEnd),
		}, nil
	}

	datedQuotes, err := quotesAsOfTx(tx, storage.AsOfQuery{EffectiveDate: canon.AsOf}, nil, nil)
	if err != nil {
		return MonthlyCloseGateResult{}, err
	}
	quoteBySymbol := make(map[string]QuoteObservation, len(datedQuotes))
	for _, obs := range datedQuotes {
		quoteBySymbol[obs.Symbol] = obs
	}

	maxAge := canon.EffectiveQuoteMaxAgeDays()
	failures := []string{}
	for _, sym := range requiredSymbols {
		obs, ok := quoteBySymbol[sym]
		if !ok {
			failures = append(failures, fmt.Sprintf("%s: missing dated quote on or before %s", sym, canon.AsOf))
			continue
		}
		quoteDate := obs.AsOf.UTC().Format(time.DateOnly)
		ageDays, err := monthlyCloseDaysBetween(quoteDate, monthEnd)
		if err != nil {
			return MonthlyCloseGateResult{}, err
		}
		if ageDays > maxAge {
			failures = append(failures, fmt.Sprintf("%s: stale quote dated %s (%dd before %s exceeds max %dd)", sym, quoteDate, ageDays, monthEnd, maxAge))
		}
	}

	if len(failures) > 0 {
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateQuoteFreshness,
			Blocking: true,
			Status:   MonthlyCloseGateStatusFail,
			Message:  fmt.Sprintf("%d of %d required security symbol(s) have missing or stale quotes (max age %dd as of %s)", len(failures), len(requiredSymbols), maxAge, canon.AsOf),
			Details:  failures,
		}, nil
	}
	return MonthlyCloseGateResult{
		Code:     MonthlyCloseGateQuoteFreshness,
		Blocking: true,
		Status:   MonthlyCloseGateStatusPass,
		Message:  fmt.Sprintf("all %d required security symbol(s) have fresh quotes within %dd of %s (as of %s)", len(requiredSymbols), maxAge, monthEnd, canon.AsOf),
	}, nil
}

func evaluateMonthlyCloseSweepGate(
	ctx context.Context,
	tx household.Reader,
	plan budget.Plan,
	canon MonthlyCloseStatusRequest,
) (MonthlyCloseGateResult, *MonthlyCloseSweepSummary, error) {
	mandateEnv, hasMandate, err := readActiveMandateTx(tx)
	if err != nil {
		return MonthlyCloseGateResult{}, nil, err
	}
	if canon.SweepReserveFloor == nil && !hasMandate {
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateSweepReview,
			Blocking: false,
			Status:   MonthlyCloseGateStatusNotApplicable,
			Message:  "no sweepReserveFloor or active HouseholdMandate configured",
		}, nil, nil
	}

	throughDate, err := canon.EffectiveSweepThroughDate()
	if err != nil {
		return MonthlyCloseGateResult{}, nil, err
	}
	if canon.SweepThroughDate == "" {
		latestClosed := ""
		for _, c := range plan.Closes {
			if c.Month > latestClosed {
				latestClosed = c.Month
			}
		}
		if latestClosed != "" && latestClosed > canon.Month {
			nextStart, nextErr := nextOpenMonthStart(latestClosed)
			if nextErr != nil {
				return MonthlyCloseGateResult{}, nil, contractjson.At("month", nextErr)
			}
			if throughDate < nextStart {
				_, nextEnd, boundErr := monthlyCloseMonthBounds(nextStart[:7])
				if boundErr != nil {
					return MonthlyCloseGateResult{}, nil, boundErr
				}
				throughDate = nextEnd
			}
		}
	}

	shareBps := canon.EffectiveSweepShareBps()
	sweepReq := MonthEndSweepReviewRequest{
		Month:         canon.Month,
		ThroughDate:   throughDate,
		AccountID:     canon.SweepAccountID,
		ReserveFloor:  canon.SweepReserveFloor,
		ShareBps:      &shareBps,
		FundingSource: canon.SweepFundingSource,
	}
	sweep, err := monthEndSweepReviewTx(ctx, tx, sweepReq)
	if err != nil {
		return MonthlyCloseGateResult{}, nil, remapMonthlyCloseSweepError(err, canon.SweepAccountID)
	}

	reserveFloor := USD{}
	if sweep.Breakdown != nil {
		reserveFloor = sweep.Breakdown.ReserveFloor
	} else if canon.SweepReserveFloor != nil {
		reserveFloor = *canon.SweepReserveFloor
	} else if mandateEnv != nil {
		reserveFloor = mandateEnv.Payload.CashReserveFloor
	}

	summary := &MonthlyCloseSweepSummary{
		Readiness:            sweep.Readiness,
		QuoteDate:            sweep.QuoteDate,
		ThroughDate:          sweep.ThroughDate,
		DestinationAccountID: sweep.Destination.AccountID,
		ReserveFloor:         reserveFloor,
		ShareBps:             shareBps,
		MissingInputs:        slices.Clone(sweep.MissingInputs),
	}
	if summary.MissingInputs == nil {
		summary.MissingInputs = []string{}
	}
	if sweep.Breakdown != nil {
		summary.ShareBps = sweep.Breakdown.ShareBps
		summary.Surplus = KnownBalance(sweep.Breakdown.Surplus)
		summary.ProposedTransfer = KnownBalance(sweep.Breakdown.ProposedTransfer)
		summary.LimitingConstraint = sweep.Breakdown.LimitingConstraint
	}

	if sweep.Readiness == "ready" {
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateSweepReview,
			Blocking: false,
			Status:   MonthlyCloseGateStatusPass,
			Message:  fmt.Sprintf("month-end sweep review is ready (proposed transfer %s through %s)", sweep.Breakdown.ProposedTransfer.String(), sweep.ThroughDate),
		}, summary, nil
	}

	details := slices.Clone(summary.MissingInputs)
	if len(details) == 0 {
		details = nil
	}
	return MonthlyCloseGateResult{
		Code:     MonthlyCloseGateSweepReview,
		Blocking: false,
		Status:   MonthlyCloseGateStatusWarn,
		Message:  fmt.Sprintf("month-end sweep review is %s through %s", sweep.Readiness, sweep.ThroughDate),
		Details:  details,
	}, summary, nil
}

func remapMonthlyCloseSweepError(err error, accountID string) error {
	if err == nil {
		return nil
	}
	if ptr, ok := InputPointer(err); ok {
		for _, pair := range []struct{ from, to string }{
			{"/accountId", "/sweepAccountId"},
			{"/throughDate", "/sweepThroughDate"},
			{"/reserveFloor", "/sweepReserveFloor"},
			{"/shareBps", "/sweepShareBps"},
			{"/fundingSource", "/sweepFundingSource"},
		} {
			if ptr == pair.from {
				return &locatedError{pointer: pair.to, cause: err}
			}
			if strings.HasPrefix(ptr, pair.from+"/") {
				return &locatedError{pointer: pair.to + ptr[len(pair.from):], cause: err}
			}
		}
		return err
	}
	if accountID != "" && errors.Is(err, household.ErrNotFound) {
		return &locatedError{pointer: "/sweepAccountId", cause: err}
	}
	return err
}

func evaluateMonthlyCloseMandateGate(
	ctx context.Context,
	tx household.Reader,
	canon MonthlyCloseStatusRequest,
	monthEnd string,
) (MonthlyCloseGateResult, *MonthlyCloseMandateSummary, error) {
	_, hasMandate, err := readMandateAsOfTx(tx, monthEnd)
	if err != nil {
		return MonthlyCloseGateResult{}, nil, err
	}
	if !hasMandate {
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateMandateCompliance,
			Blocking: false,
			Status:   MonthlyCloseGateStatusNotApplicable,
			Message:  fmt.Sprintf("no active HouseholdMandate effective on or before %s", monthEnd),
		}, nil, nil
	}

	evalRes, err := evaluateMandateTx(ctx, tx, EvaluateMandateRequest{
		AsOf:                      monthEnd,
		Month:                     canon.Month,
		SymbolPrices:              canon.SymbolPrices,
		EmployerSymbols:           canon.EmployerSymbols,
		ExcludeDiversifiedSymbols: canon.ExcludeDiversifiedSymbols,
	})
	if err != nil {
		return MonthlyCloseGateResult{}, nil, err
	}

	summary := &MonthlyCloseMandateSummary{
		AsOf:            evalRes.AsOf,
		MandateRevision: evalRes.MandateRevision,
		OverallStatus:   evalRes.OverallStatus,
		Complete:        evalRes.Complete,
		Summary:         evalRes.Summary,
	}

	if evalRes.OverallStatus == MandateStatusPass || evalRes.OverallStatus == MandateStatusNotApplicable {
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateMandateCompliance,
			Blocking: false,
			Status:   MonthlyCloseGateStatusPass,
			Message:  fmt.Sprintf("HouseholdMandate compliance is %s as of %s", evalRes.OverallStatus, monthEnd),
		}, summary, nil
	}

	details := []string{}
	for _, r := range evalRes.Rules {
		if r.Status == MandateStatusWarn || r.Status == MandateStatusBreach || r.Status == MandateStatusIncomplete {
			details = append(details, fmt.Sprintf("%s:%s", r.RuleID, r.Status))
		}
	}
	if len(details) == 0 {
		details = nil
	}
	return MonthlyCloseGateResult{
		Code:     MonthlyCloseGateMandateCompliance,
		Blocking: false,
		Status:   MonthlyCloseGateStatusWarn,
		Message:  fmt.Sprintf("HouseholdMandate compliance is %s as of %s", evalRes.OverallStatus, monthEnd),
		Details:  details,
	}, summary, nil
}

func evaluateMonthlyCloseCompletenessGate(
	ctx context.Context,
	tx household.Reader,
	canon MonthlyCloseStatusRequest,
	monthStart string,
	monthEnd string,
) (MonthlyCloseGateResult, *MonthlyCloseCompletenessSummary, error) {
	compReq := FinancialCompletenessRequest{
		Period: DateRange{
			From:    monthStart,
			Through: monthEnd,
		},
		AsOf:            canon.AsOf,
		ExcludedDomains: canon.CompletenessExcludedDomains,
		ExcludedTargets: canon.CompletenessExcludedTargets,
		QuoteMaxAgeDays: canon.QuoteMaxAgeDays,
	}
	report, err := assessFinancialCompletenessTx(ctx, tx, compReq)
	if err != nil {
		return MonthlyCloseGateResult{}, nil, err
	}

	missingRefs := slices.Clone(report.MissingCoverageRefs)
	if missingRefs == nil {
		missingRefs = []SourceTargetRef{}
	}
	summary := &MonthlyCloseCompletenessSummary{
		Period:              report.Period,
		AsOf:                report.AsOf,
		Status:              report.Status,
		CloseReady:          report.CloseReady,
		StrictReconciled:    report.StrictReconciled,
		OpenBlockingCount:   report.OpenBlockingCount,
		AuthorizedCount:     report.AuthorizedCount,
		PendingSettlements:  report.PendingSettlements,
		MissingCoverageRefs: missingRefs,
	}

	blocking := canon.RequireFinancialCompleteness
	switch report.Status {
	case CompletenessStatusCompleteReconciled:
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateFinancialCompleteness,
			Blocking: blocking,
			Status:   MonthlyCloseGateStatusPass,
			Message:  fmt.Sprintf("whole-household financial completeness is %s for %s..%s as of %s", report.Status, monthStart, monthEnd, canon.AsOf),
		}, summary, nil

	case CompletenessStatusCompleteWithAuthorizedExceptions:
		authorizedDetails := make([]string, 0, report.AuthorizedCount)
		for _, f := range report.Findings {
			if f.Authorized {
				authorizedDetails = append(authorizedDetails, f.Fingerprint)
			}
		}
		if len(authorizedDetails) == 0 {
			authorizedDetails = nil
		}
		if canon.EffectiveAllowAuthorizedExceptions() {
			return MonthlyCloseGateResult{
				Code:     MonthlyCloseGateFinancialCompleteness,
				Blocking: blocking,
				Status:   MonthlyCloseGateStatusPass,
				Message:  fmt.Sprintf("whole-household financial completeness passed with %d authorized exception(s) for %s..%s as of %s", report.AuthorizedCount, monthStart, monthEnd, canon.AsOf),
				Details:  authorizedDetails,
			}, summary, nil
		}
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateFinancialCompleteness,
			Blocking: blocking,
			Status:   MonthlyCloseGateStatusFail,
			Message:  fmt.Sprintf("whole-household financial completeness has %d authorized exception(s) disallowed by allowAuthorizedExceptions=false for %s..%s as of %s", report.AuthorizedCount, monthStart, monthEnd, canon.AsOf),
			Details:  authorizedDetails,
		}, summary, nil

	case CompletenessStatusPolicyExcluded:
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateFinancialCompleteness,
			Blocking: blocking,
			Status:   MonthlyCloseGateStatusNotApplicable,
			Message:  fmt.Sprintf("all household completeness targets are policy_excluded or empty for %s..%s as of %s", monthStart, monthEnd, canon.AsOf),
		}, summary, nil

	default:
		gateStatus := MonthlyCloseGateStatusWarn
		if blocking {
			gateStatus = MonthlyCloseGateStatusFail
		}
		details := make([]string, 0, report.OpenBlockingCount)
		for _, f := range report.Findings {
			if !f.Authorized && (f.CloseBlocking || targetStateForFindingCategory(f.Category) == CompletenessStatusUnsupported) {
				details = append(details, f.Fingerprint)
			}
		}
		if len(details) == 0 {
			for _, item := range report.Items {
				if item.CloseReady {
					continue
				}
				if item.TargetRef.IsEmpty() {
					details = append(details, fmt.Sprintf("%s:%s", item.Domain, item.Status))
				} else {
					details = append(details, fmt.Sprintf("%s:%s:%s", item.Domain, item.TargetRef, item.Status))
				}
			}
		}
		if len(details) == 0 {
			details = nil
		}
		return MonthlyCloseGateResult{
			Code:     MonthlyCloseGateFinancialCompleteness,
			Blocking: blocking,
			Status:   gateStatus,
			Message:  fmt.Sprintf("whole-household financial completeness is %s for %s..%s as of %s (openBlocking=%d, pendingSettlements=%d, missingCoverage=%d)", report.Status, monthStart, monthEnd, canon.AsOf, report.OpenBlockingCount, report.PendingSettlements, len(report.MissingCoverageRefs)),
			Details:  details,
		}, summary, nil
	}
}

func cloneMonthlyCloseGates(gates []MonthlyCloseGateResult) []MonthlyCloseGateResult {
	out := make([]MonthlyCloseGateResult, len(gates))
	for i, g := range gates {
		g.Details = slices.Clone(g.Details)
		out[i] = g
	}
	return out
}

func cloneMonthlyCloseBalanceSheet(bs MonthlyCloseBalanceSheet) MonthlyCloseBalanceSheet {
	out := bs
	out.Accounts = make([]MonthlyCloseBalanceSheetAccount, len(bs.Accounts))
	for i, acct := range bs.Accounts {
		if acct.Native != nil {
			cp := *acct.Native
			acct.Native = &cp
		}
		out.Accounts[i] = acct
	}
	out.MissingValuationRefs = slices.Clone(bs.MissingValuationRefs)
	if out.MissingValuationRefs == nil {
		out.MissingValuationRefs = []string{}
	}
	return out
}

func cloneMonthlyCloseSweepSummary(s *MonthlyCloseSweepSummary) *MonthlyCloseSweepSummary {
	if s == nil {
		return nil
	}
	cp := *s
	cp.MissingInputs = slices.Clone(s.MissingInputs)
	if cp.MissingInputs == nil {
		cp.MissingInputs = []string{}
	}
	return &cp
}

func cloneMonthlyCloseMandateSummary(s *MonthlyCloseMandateSummary) *MonthlyCloseMandateSummary {
	if s == nil {
		return nil
	}
	cp := *s
	return &cp
}

func cloneMonthlyCloseReviewSummary(s *MonthlyCloseReviewSummary) *MonthlyCloseReviewSummary {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Warnings = slices.Clone(s.Warnings)
	if cp.Warnings == nil {
		cp.Warnings = []string{}
	}
	return &cp
}

func cloneMonthlyCloseEnvelope(env VersionedEnvelope[MonthlyClose]) VersionedEnvelope[MonthlyClose] {
	out := env
	out.Payload.DomainDigests = maps.Clone(env.Payload.DomainDigests)
	out.Payload.Gates = cloneMonthlyCloseGates(env.Payload.Gates)
	out.Payload.BalanceSheet = cloneMonthlyCloseBalanceSheet(env.Payload.BalanceSheet)
	out.Payload.SweepSummary = cloneMonthlyCloseSweepSummary(env.Payload.SweepSummary)
	out.Payload.MandateSummary = cloneMonthlyCloseMandateSummary(env.Payload.MandateSummary)
	out.Payload.ReviewSummary = cloneMonthlyCloseReviewSummary(env.Payload.ReviewSummary)
	out.Payload.CompletenessSummary = cloneMonthlyCloseCompletenessSummary(env.Payload.CompletenessSummary)
	out.Payload.Restatement = cloneMonthlyCloseRestatementMeta(env.Payload.Restatement)
	return out
}
