package planning

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// VerifyDecisionExecution deterministically verifies active DecisionRecords
// matching req.Statuses (defaulting to ["approved", "executed"]) and optional
// req.DecisionID inside a single read-only h.db.View snapshot as of req.AsOf.
//
// All four verification rule kinds (bank_posting, brokerage_flow,
// brokerage_trade, paycheck_actuals) evaluate exact int64 cents over the closed
// civil date window [windowStart, min(windowEnd, asOf)] with zero float64
// arithmetic and never mutate household storage.
func (h *Household) VerifyDecisionExecution(
	ctx context.Context,
	req VerifyDecisionExecutionRequest,
) (VerifyDecisionExecutionResult, error) {
	canonReq, err := req.Canonical()
	if err != nil {
		return VerifyDecisionExecutionResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VerifyDecisionExecutionResult, error) {
		return verifyDecisionExecutionTx(ctx, tx, canonReq)
	})
}

type verificationCandidate struct {
	recordID    string
	date        string
	cents       int64
	description string
	tieKey      string
}

func (c verificationCandidate) toEvidence() DecisionVerificationEvidence {
	return DecisionVerificationEvidence{
		RecordID:    c.recordID,
		Date:        c.date,
		Amount:      USDFromCents(c.cents),
		Description: c.description,
	}
}

type cachedAccountValuations struct {
	exists     bool
	valuations []InvestmentAccountDetail
}

type decisionVerificationCache struct {
	budgetLoaded      bool
	budgetPlan        budget.Plan
	flowsLoaded       bool
	flows             []InvestmentFlow
	accountValuations map[string]cachedAccountValuations
}

func (c *decisionVerificationCache) loadBudget(ctx context.Context, tx household.Reader) (budget.Plan, error) {
	if c.budgetLoaded {
		return c.budgetPlan, nil
	}
	plan, err := budget.Records(ctx, tx)
	if err != nil {
		return budget.Plan{}, err
	}
	c.budgetPlan = plan
	c.budgetLoaded = true
	return plan, nil
}

func (c *decisionVerificationCache) loadInvestmentFlows(tx household.Reader) ([]InvestmentFlow, error) {
	if c.flowsLoaded {
		return c.flows, nil
	}
	rows, err := storage.Scan(tx, "investflow")
	if err != nil {
		return nil, err
	}
	flows := make([]InvestmentFlow, 0, len(rows))
	for _, row := range rows {
		var rec investmentFlowRecord
		if err := json.Unmarshal(row.Value, &rec); err != nil {
			return nil, fmt.Errorf("decode stored investment flow: %w", err)
		}
		var flow InvestmentFlow
		if err := json.Unmarshal([]byte(rec.Document), &flow); err != nil {
			return nil, fmt.Errorf("decode investment flow payload: %w", err)
		}
		flows = append(flows, flow)
	}
	c.flows = flows
	c.flowsLoaded = true
	return flows, nil
}

func (c *decisionVerificationCache) loadAccountValuations(
	tx household.Reader,
	accountID string,
) ([]InvestmentAccountDetail, bool, error) {
	if c.accountValuations == nil {
		c.accountValuations = make(map[string]cachedAccountValuations)
	}
	if cached, ok := c.accountValuations[accountID]; ok {
		return cached.valuations, cached.exists, nil
	}
	vals, err := readValuations(tx, accountID)
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			c.accountValuations[accountID] = cachedAccountValuations{exists: false}
			return nil, false, nil
		}
		return nil, false, err
	}
	c.accountValuations[accountID] = cachedAccountValuations{
		exists:     true,
		valuations: vals,
	}
	return vals, true, nil
}

func verifyDecisionExecutionTx(
	ctx context.Context,
	tx household.Reader,
	req VerifyDecisionExecutionRequest,
) (VerifyDecisionExecutionResult, error) {
	if err := ctx.Err(); err != nil {
		return VerifyDecisionExecutionResult{}, err
	}

	state, err := stateSummaryTx(tx)
	if err != nil {
		return VerifyDecisionExecutionResult{}, err
	}

	allDecisions, err := readActiveDecisionRecordsTx(tx)
	if err != nil {
		return VerifyDecisionExecutionResult{}, err
	}

	effectiveStatuses := req.EffectiveStatuses()
	allowedStatuses := make(map[DecisionStatus]struct{}, len(effectiveStatuses))
	for _, st := range effectiveStatuses {
		allowedStatuses[st] = struct{}{}
	}

	selected := make([]DecisionRecord, 0, len(allDecisions))
	for _, env := range allDecisions {
		dec := env.Payload
		if req.DecisionID != "" && dec.ID != req.DecisionID {
			continue
		}
		if _, ok := allowedStatuses[dec.Status]; !ok {
			continue
		}
		selected = append(selected, dec)
	}
	// readActiveDecisionRecordsTx sorts ascending by ID; preserve explicit sort
	// invariant defensively.
	slices.SortFunc(selected, func(a, b DecisionRecord) int {
		return strings.Compare(a.ID, b.ID)
	})

	cache := &decisionVerificationCache{}
	items := make([]DecisionVerificationItem, 0, len(selected))
	var summary DecisionVerificationSummary

	for _, dec := range selected {
		if err := ctx.Err(); err != nil {
			return VerifyDecisionExecutionResult{}, err
		}
		item, err := evaluateDecisionVerification(ctx, tx, cache, req, dec)
		if err != nil {
			return VerifyDecisionExecutionResult{}, err
		}
		items = append(items, item)
		accumulateVerificationSummary(&summary, item.Status)
	}

	return VerifyDecisionExecutionResult{
		AsOf:           req.AsOf,
		SnapshotDigest: state.Digest,
		Items:          items,
		Summary:        summary,
	}, nil
}

func accumulateVerificationSummary(summary *DecisionVerificationSummary, status DecisionVerificationStatus) {
	summary.Total++
	switch status {
	case DecisionVerificationVerified:
		summary.Verified++
	case DecisionVerificationPartial:
		summary.Partial++
	case DecisionVerificationVarianceExceeded:
		summary.VarianceExceeded++
	case DecisionVerificationPending:
		summary.Pending++
	case DecisionVerificationOverdue:
		summary.Overdue++
	case DecisionVerificationInsufficientInput:
		summary.InsufficientInput++
	case DecisionVerificationNotApplicable:
		summary.NotApplicable++
	}
}

func evaluateDecisionVerification(
	ctx context.Context,
	tx household.Reader,
	cache *decisionVerificationCache,
	req VerifyDecisionExecutionRequest,
	dec DecisionRecord,
) (DecisionVerificationItem, error) {
	if dec.VerificationRule == nil {
		return DecisionVerificationItem{
			DecisionID:     dec.ID,
			Title:          dec.Title,
			DecisionStatus: dec.Status,
			Status:         DecisionVerificationNotApplicable,
			Evidence:       []DecisionVerificationEvidence{},
			Message:        "Decision has no verificationRule configured.",
		}, nil
	}

	rule := *dec.VerificationRule
	if rule.MatchMode == "" {
		rule.MatchMode = DecisionVerificationMatchSingle
	}

	expCents := rule.ExpectedAmount.Cents()
	tolCents := rule.Tolerance.Cents()
	lowerBound, err := checkedSub64(expCents, tolCents)
	if err != nil {
		return DecisionVerificationItem{}, err
	}
	upperBound, err := checkedAdd64(expCents, tolCents)
	if err != nil {
		return DecisionVerificationItem{}, err
	}
	negExpected, err := checkedSub64(0, expCents)
	if err != nil {
		return DecisionVerificationItem{}, err
	}

	base := DecisionVerificationItem{
		DecisionID:     dec.ID,
		Title:          dec.Title,
		DecisionStatus: dec.Status,
		RuleKind:       rule.Kind,
		MatchMode:      rule.MatchMode,
		WindowStart:    rule.WindowStart,
		WindowEnd:      rule.WindowEnd,
		ExpectedAmount: KnownBalance(rule.ExpectedAmount),
		Evidence:       []DecisionVerificationEvidence{},
	}

	// Prerequisite account existence check for brokerage_trade runs even before
	// windowStart so a missing investment account is reported honestly as
	// insufficient_input with unknown observedAmount.
	var tradeValuations []InvestmentAccountDetail
	if rule.Kind == DecisionVerificationRuleBrokerageTrade {
		vals, exists, err := cache.loadAccountValuations(tx, rule.AccountID)
		if err != nil {
			return DecisionVerificationItem{}, err
		}
		if !exists {
			base.Status = DecisionVerificationInsufficientInput
			base.ObservedAmount = Balance{}
			base.Variance = Balance{}
			base.DiagnosticCode = DecisionVerificationDiagMissingInvestmentAccount
			base.Message = fmt.Sprintf("Investment account %q does not exist in household inventory.", rule.AccountID)
			return base, nil
		}
		tradeValuations = vals
	}

	if req.AsOf < rule.WindowStart {
		base.Status = DecisionVerificationPending
		base.ObservedAmount = KnownBalance(USDFromCents(0))
		base.Variance = KnownBalance(USDFromCents(negExpected))
		base.Message = fmt.Sprintf("Verification window [%s, %s] has not opened as of %s.", rule.WindowStart, rule.WindowEnd, req.AsOf)
		return base, nil
	}

	effectiveEnd := rule.WindowEnd
	if req.AsOf < effectiveEnd {
		effectiveEnd = req.AsOf
	}

	var candidates []verificationCandidate
	switch rule.Kind {
	case DecisionVerificationRuleBankPosting:
		plan, err := cache.loadBudget(ctx, tx)
		if err != nil {
			return DecisionVerificationItem{}, err
		}
		candidates, err = scanBankPostingCandidates(plan, rule, effectiveEnd)
		if err != nil {
			return DecisionVerificationItem{}, err
		}
	case DecisionVerificationRuleBrokerageFlow:
		flows, err := cache.loadInvestmentFlows(tx)
		if err != nil {
			return DecisionVerificationItem{}, err
		}
		candidates = scanBrokerageFlowCandidates(flows, rule, effectiveEnd)
	case DecisionVerificationRuleBrokerageTrade:
		candidates, err = scanBrokerageTradeCandidates(tradeValuations, rule, effectiveEnd)
		if err != nil {
			return DecisionVerificationItem{}, err
		}
	case DecisionVerificationRulePaycheckActuals:
		candidates = scanPaycheckActualsCandidates(req.PaycheckObservations, rule, effectiveEnd)
		if len(candidates) == 0 {
			base.Status = DecisionVerificationInsufficientInput
			base.ObservedAmount = Balance{}
			base.Variance = Balance{}
			base.DiagnosticCode = DecisionVerificationDiagMissingPaycheckObservation
			base.Message = fmt.Sprintf("No paycheck observation supplied for earner %q metric %q in [%s, %s].", rule.EarnerID, rule.Metric, rule.WindowStart, effectiveEnd)
			return base, nil
		}
	default:
		return DecisionVerificationItem{}, contractjson.Invalid(fmt.Errorf("unsupported verification rule kind %q", rule.Kind))
	}

	switch rule.MatchMode {
	case DecisionVerificationMatchSingle:
		return evaluateSingleMode(base, rule, req.AsOf, expCents, lowerBound, upperBound, negExpected, candidates)
	case DecisionVerificationMatchAggregate:
		return evaluateAggregateMode(base, rule, req.AsOf, expCents, lowerBound, upperBound, negExpected, candidates)
	default:
		return DecisionVerificationItem{}, contractjson.Invalid(fmt.Errorf("unsupported verification matchMode %q", rule.MatchMode))
	}
}

func scanBankPostingCandidates(
	plan budget.Plan,
	rule DecisionVerificationRule,
	effectiveEnd string,
) ([]verificationCandidate, error) {
	needle := strings.ToLower(rule.PayeeContains)
	out := make([]verificationCandidate, 0)

	for _, p := range plan.BankPostings {
		if p.Deleted {
			continue
		}
		if p.Date < rule.WindowStart || p.Date > effectiveEnd {
			continue
		}
		if rule.Destination != "" && p.Destination != rule.Destination {
			continue
		}
		switch rule.Direction {
		case DecisionVerificationDirectionOutflow:
			if p.Cents >= 0 {
				continue
			}
		case DecisionVerificationDirectionInflow:
			if p.Cents <= 0 {
				continue
			}
		case DecisionVerificationDirectionAny:
			if p.Cents == 0 {
				continue
			}
		default:
			return nil, contractjson.Invalid(fmt.Errorf("unsupported bank_posting direction %q", rule.Direction))
		}
		if needle != "" {
			if !strings.Contains(strings.ToLower(p.Name), needle) &&
				!strings.Contains(strings.ToLower(p.Counterparty), needle) {
				continue
			}
		}

		var amountCents int64
		if rule.Category != "" {
			allocs := plan.Attribution(p)
			var catSum int64
			matchedCat := false
			for _, alloc := range allocs {
				if alloc.Category != rule.Category {
					continue
				}
				next, err := checkedAdd64(catSum, alloc.Cents)
				if err != nil {
					return nil, err
				}
				catSum = next
				matchedCat = true
			}
			if !matchedCat || catSum <= 0 {
				continue
			}
			amountCents = catSum
		} else {
			absCents, err := absInt64Checked(p.Cents)
			if err != nil {
				return nil, err
			}
			amountCents = absCents
		}

		rawID := p.FITID
		if strings.TrimSpace(rawID) == "" {
			rawID = p.Key
		}
		descSource := p.Name
		if strings.TrimSpace(descSource) == "" {
			descSource = p.Counterparty
		}
		out = append(out, verificationCandidate{
			recordID:    sanitizeEvidenceRecordID(rawID, "bank"),
			date:        p.Date,
			cents:       amountCents,
			description: sanitizeEvidenceDescription(descSource),
			tieKey:      p.Destination + "\x00" + p.Key,
		})
	}
	return out, nil
}

func scanBrokerageFlowCandidates(
	flows []InvestmentFlow,
	rule DecisionVerificationRule,
	effectiveEnd string,
) []verificationCandidate {
	out := make([]verificationCandidate, 0)
	for _, f := range flows {
		if f.Date < rule.WindowStart || f.Date > effectiveEnd {
			continue
		}
		if f.Amount.Cents() <= 0 {
			continue
		}
		if rule.FromAccount != "" && f.FromAccount != rule.FromAccount {
			continue
		}
		if rule.ToAccount != "" && f.ToAccount != rule.ToAccount {
			continue
		}

		var desc string
		switch {
		case f.FromAccount != "" && f.ToAccount != "":
			desc = fmt.Sprintf("Investment flow %s -> %s", f.FromAccount, f.ToAccount)
		case f.ToAccount != "":
			desc = fmt.Sprintf("Investment deposit -> %s", f.ToAccount)
		case f.FromAccount != "":
			desc = fmt.Sprintf("Investment withdrawal <- %s", f.FromAccount)
		}
		if f.Kind == "in-kind" && desc != "" {
			desc += " (in-kind)"
		}

		out = append(out, verificationCandidate{
			recordID:    sanitizeEvidenceRecordID(f.ID, "investflow"),
			date:        f.Date,
			cents:       f.Amount.Cents(),
			description: sanitizeEvidenceDescription(desc),
			tieKey:      f.ID,
		})
	}
	return out
}

func scanBrokerageTradeCandidates(
	valuations []InvestmentAccountDetail,
	rule DecisionVerificationRule,
	effectiveEnd string,
) ([]verificationCandidate, error) {
	out := make([]verificationCandidate, 0)
	for _, detail := range valuations {
		if detail.Execution == nil {
			continue
		}
		exec := detail.Execution
		trade := exec.Trade
		if trade.Date < rule.WindowStart || trade.Date > effectiveEnd {
			continue
		}
		if !strings.EqualFold(trade.Side, rule.Side) {
			continue
		}
		if strings.ToUpper(strings.TrimSpace(trade.Symbol)) != rule.Symbol {
			continue
		}
		cents, err := absInt64Checked(exec.CashChange.Cents())
		if err != nil {
			return nil, err
		}
		if cents <= 0 {
			continue
		}
		desc := fmt.Sprintf("%s %s in %s", strings.ToUpper(rule.Side), rule.Symbol, rule.AccountID)
		out = append(out, verificationCandidate{
			recordID:    sanitizeEvidenceRecordID(trade.ID, "trade"),
			date:        trade.Date,
			cents:       cents,
			description: sanitizeEvidenceDescription(desc),
			tieKey:      detail.Revision.String() + "\x00" + trade.ID,
		})
	}
	return out, nil
}

func scanPaycheckActualsCandidates(
	observations []PaycheckVerificationObservation,
	rule DecisionVerificationRule,
	effectiveEnd string,
) []verificationCandidate {
	matched := make([]PaycheckVerificationObservation, 0)
	for _, obs := range observations {
		if obs.EarnerID != rule.EarnerID || obs.Metric != rule.Metric {
			continue
		}
		if obs.ObservedDate < rule.WindowStart || obs.ObservedDate > effectiveEnd {
			continue
		}
		matched = append(matched, obs)
	}
	if len(matched) == 0 {
		return nil
	}

	// Sort deterministically by date then exact cents so duplicate-date
	// ordinals and record IDs are independent of caller input ordering.
	slices.SortFunc(matched, func(a, b PaycheckVerificationObservation) int {
		if c := strings.Compare(a.ObservedDate, b.ObservedDate); c != 0 {
			return c
		}
		return cmp.Compare(a.Amount.Cents(), b.Amount.Cents())
	})

	dateCounts := make(map[string]int, len(matched))
	for _, obs := range matched {
		dateCounts[obs.ObservedDate]++
	}

	dateSeen := make(map[string]int, len(matched))
	out := make([]verificationCandidate, 0, len(matched))
	for _, obs := range matched {
		dateSeen[obs.ObservedDate]++
		rawID := fmt.Sprintf("paycheck:%s:%s:%s", obs.EarnerID, obs.Metric, obs.ObservedDate)
		if dateCounts[obs.ObservedDate] > 1 {
			rawID = fmt.Sprintf("%s:%d", rawID, dateSeen[obs.ObservedDate])
		}
		desc := fmt.Sprintf("%s %s", obs.EarnerID, obs.Metric)
		out = append(out, verificationCandidate{
			recordID:    sanitizeEvidenceRecordID(rawID, "paycheck"),
			date:        obs.ObservedDate,
			cents:       obs.Amount.Cents(),
			description: sanitizeEvidenceDescription(desc),
			tieKey:      rawID,
		})
	}
	return out
}

func evaluateSingleMode(
	base DecisionVerificationItem,
	rule DecisionVerificationRule,
	asOf string,
	expCents, lowerBound, upperBound, negExpected int64,
	candidates []verificationCandidate,
) (DecisionVerificationItem, error) {
	var (
		verifiedCands []verificationCandidate
		exceedCands   []verificationCandidate
		partialCands  []verificationCandidate
		zeroCands     []verificationCandidate
	)

	for _, c := range candidates {
		switch {
		case (c.cents >= lowerBound && c.cents <= upperBound) || (rule.AllowExceed && c.cents >= lowerBound):
			verifiedCands = append(verifiedCands, c)
		case !rule.AllowExceed && c.cents > upperBound:
			exceedCands = append(exceedCands, c)
		case c.cents > 0 && c.cents < lowerBound:
			partialCands = append(partialCands, c)
		default:
			zeroCands = append(zeroCands, c)
		}
	}

	if len(verifiedCands) > 0 {
		winner := pickSingleVerifiedWinner(verifiedCands, expCents)
		varianceCents, err := checkedSub64(winner.cents, expCents)
		if err != nil {
			return DecisionVerificationItem{}, err
		}
		base.Status = DecisionVerificationVerified
		base.ObservedAmount = KnownBalance(USDFromCents(winner.cents))
		base.Variance = KnownBalance(USDFromCents(varianceCents))
		base.Evidence = []DecisionVerificationEvidence{winner.toEvidence()}
		base.Message = fmt.Sprintf(
			"Matched single %s record (%s) on %s against expected %s (variance %s).",
			rule.Kind, USDFromCents(winner.cents), winner.date,
			rule.ExpectedAmount, USDFromCents(varianceCents),
		)
		return base, nil
	}

	if len(exceedCands) > 0 && len(partialCands) == 0 {
		winner := pickClosestCandidate(exceedCands, expCents)
		varianceCents, err := checkedSub64(winner.cents, expCents)
		if err != nil {
			return DecisionVerificationItem{}, err
		}
		base.Status = DecisionVerificationVarianceExceeded
		base.ObservedAmount = KnownBalance(USDFromCents(winner.cents))
		base.Variance = KnownBalance(USDFromCents(varianceCents))
		base.Evidence = []DecisionVerificationEvidence{winner.toEvidence()}
		base.Message = fmt.Sprintf(
			"Single %s record (%s) on %s exceeded upper tolerance bound %s (variance %s).",
			rule.Kind, USDFromCents(winner.cents), winner.date,
			USDFromCents(upperBound), USDFromCents(varianceCents),
		)
		return base, nil
	}

	if len(partialCands) > 0 {
		winner := pickClosestCandidate(partialCands, expCents)
		varianceCents, err := checkedSub64(winner.cents, expCents)
		if err != nil {
			return DecisionVerificationItem{}, err
		}
		shortfallCents, err := checkedSub64(expCents, winner.cents)
		if err != nil {
			return DecisionVerificationItem{}, err
		}
		base.ObservedAmount = KnownBalance(USDFromCents(winner.cents))
		base.Variance = KnownBalance(USDFromCents(varianceCents))
		base.Evidence = []DecisionVerificationEvidence{winner.toEvidence()}
		if asOf <= rule.WindowEnd {
			base.Status = DecisionVerificationPartial
			base.Message = fmt.Sprintf(
				"Partial %s execution observed %s against expected %s (shortfall %s) before window close %s.",
				rule.Kind, USDFromCents(winner.cents), rule.ExpectedAmount,
				USDFromCents(shortfallCents), rule.WindowEnd,
			)
		} else {
			base.Status = DecisionVerificationOverdue
			base.Message = fmt.Sprintf(
				"Verification window closed on %s with partial %s execution: observed %s against expected %s (shortfall %s).",
				rule.WindowEnd, rule.Kind, USDFromCents(winner.cents),
				rule.ExpectedAmount, USDFromCents(shortfallCents),
			)
		}
		return base, nil
	}

	base.ObservedAmount = KnownBalance(USDFromCents(0))
	base.Variance = KnownBalance(USDFromCents(negExpected))
	if len(zeroCands) > 0 {
		winner := pickSingleVerifiedWinner(zeroCands, expCents)
		base.Evidence = []DecisionVerificationEvidence{winner.toEvidence()}
	}
	if asOf <= rule.WindowEnd {
		base.Status = DecisionVerificationPending
		base.Message = fmt.Sprintf(
			"No qualifying %s execution observed yet in [%s, %s] (expected %s).",
			rule.Kind, rule.WindowStart, rule.WindowEnd, rule.ExpectedAmount,
		)
	} else {
		base.Status = DecisionVerificationOverdue
		base.Message = fmt.Sprintf(
			"Verification window [%s, %s] closed with no qualifying %s execution (shortfall %s).",
			rule.WindowStart, rule.WindowEnd, rule.Kind, rule.ExpectedAmount,
		)
	}
	return base, nil
}

func evaluateAggregateMode(
	base DecisionVerificationItem,
	rule DecisionVerificationRule,
	asOf string,
	expCents, lowerBound, upperBound, negExpected int64,
	candidates []verificationCandidate,
) (DecisionVerificationItem, error) {
	sorted := slices.Clone(candidates)
	slices.SortFunc(sorted, compareCandidateCanonical)

	var sumCents int64
	evidence := make([]DecisionVerificationEvidence, 0, len(sorted))
	for _, c := range sorted {
		next, err := checkedAdd64(sumCents, c.cents)
		if err != nil {
			return DecisionVerificationItem{}, err
		}
		sumCents = next
		evidence = append(evidence, c.toEvidence())
	}

	if sumCents == 0 {
		base.ObservedAmount = KnownBalance(USDFromCents(0))
		base.Variance = KnownBalance(USDFromCents(negExpected))
		base.Evidence = evidence
		if asOf <= rule.WindowEnd {
			base.Status = DecisionVerificationPending
			base.Message = fmt.Sprintf(
				"No qualifying %s execution observed yet in [%s, %s] (expected %s).",
				rule.Kind, rule.WindowStart, rule.WindowEnd, rule.ExpectedAmount,
			)
		} else {
			base.Status = DecisionVerificationOverdue
			base.Message = fmt.Sprintf(
				"Verification window [%s, %s] closed with no qualifying %s execution (shortfall %s).",
				rule.WindowStart, rule.WindowEnd, rule.Kind, rule.ExpectedAmount,
			)
		}
		return base, nil
	}

	varianceCents, err := checkedSub64(sumCents, expCents)
	if err != nil {
		return DecisionVerificationItem{}, err
	}
	base.ObservedAmount = KnownBalance(USDFromCents(sumCents))
	base.Variance = KnownBalance(USDFromCents(varianceCents))
	base.Evidence = evidence

	switch {
	case (sumCents >= lowerBound && sumCents <= upperBound) || (rule.AllowExceed && sumCents >= lowerBound):
		base.Status = DecisionVerificationVerified
		base.Message = fmt.Sprintf(
			"Verified aggregate %s execution across %d record(s) totaling %s against expected %s (variance %s).",
			rule.Kind, len(evidence), USDFromCents(sumCents),
			rule.ExpectedAmount, USDFromCents(varianceCents),
		)
	case !rule.AllowExceed && sumCents > upperBound:
		base.Status = DecisionVerificationVarianceExceeded
		base.Message = fmt.Sprintf(
			"Aggregate %s execution across %d record(s) totaled %s, exceeding upper tolerance bound %s (variance %s).",
			rule.Kind, len(evidence), USDFromCents(sumCents),
			USDFromCents(upperBound), USDFromCents(varianceCents),
		)
	default:
		shortfallCents, err := checkedSub64(expCents, sumCents)
		if err != nil {
			return DecisionVerificationItem{}, err
		}
		if asOf <= rule.WindowEnd {
			base.Status = DecisionVerificationPartial
			base.Message = fmt.Sprintf(
				"Partial aggregate %s execution across %d record(s) totaled %s against expected %s (shortfall %s) before window close %s.",
				rule.Kind, len(evidence), USDFromCents(sumCents),
				rule.ExpectedAmount, USDFromCents(shortfallCents), rule.WindowEnd,
			)
		} else {
			base.Status = DecisionVerificationOverdue
			base.Message = fmt.Sprintf(
				"Verification window closed on %s with partial aggregate %s execution across %d record(s): observed %s against expected %s (shortfall %s).",
				rule.WindowEnd, rule.Kind, len(evidence), USDFromCents(sumCents),
				rule.ExpectedAmount, USDFromCents(shortfallCents),
			)
		}
	}
	return base, nil
}

// pickSingleVerifiedWinner selects the deterministic winner for single-mode
// verified matches: earliest date, tie-break smallest abs(cents - expected),
// then lexicographical recordId, then internal tieKey.
func pickSingleVerifiedWinner(cands []verificationCandidate, expCents int64) verificationCandidate {
	best := cands[0]
	for _, c := range cands[1:] {
		if compareSingleVerified(c, best, expCents) < 0 {
			best = c
		}
	}
	return best
}

func compareSingleVerified(a, b verificationCandidate, expCents int64) int {
	if c := strings.Compare(a.date, b.date); c != 0 {
		return c
	}
	if c := cmp.Compare(absDiff64(a.cents, expCents), absDiff64(b.cents, expCents)); c != 0 {
		return c
	}
	if c := strings.Compare(a.recordID, b.recordID); c != 0 {
		return c
	}
	return strings.Compare(a.tieKey, b.tieKey)
}

// pickClosestCandidate selects the deterministic single-mode representative
// closest to expCents, tie-breaking by earliest date, lexicographical recordId,
// then internal tieKey.
func pickClosestCandidate(cands []verificationCandidate, expCents int64) verificationCandidate {
	best := cands[0]
	for _, c := range cands[1:] {
		if compareClosest(c, best, expCents) < 0 {
			best = c
		}
	}
	return best
}

func compareClosest(a, b verificationCandidate, expCents int64) int {
	if c := cmp.Compare(absDiff64(a.cents, expCents), absDiff64(b.cents, expCents)); c != 0 {
		return c
	}
	if c := strings.Compare(a.date, b.date); c != 0 {
		return c
	}
	if c := strings.Compare(a.recordID, b.recordID); c != 0 {
		return c
	}
	return strings.Compare(a.tieKey, b.tieKey)
}

func compareCandidateCanonical(a, b verificationCandidate) int {
	if c := strings.Compare(a.date, b.date); c != 0 {
		return c
	}
	if c := strings.Compare(a.recordID, b.recordID); c != 0 {
		return c
	}
	if c := cmp.Compare(a.cents, b.cents); c != 0 {
		return c
	}
	return strings.Compare(a.tieKey, b.tieKey)
}

func absInt64Checked(v int64) (int64, error) {
	if v == math.MinInt64 {
		return 0, contractjson.Invalid(errors.New("arithmetic overflow"))
	}
	if v < 0 {
		return -v, nil
	}
	return v, nil
}

func absDiff64(a, b int64) uint64 {
	if a >= b {
		return uint64(a) - uint64(b)
	}
	return uint64(b) - uint64(a)
}

func sanitizeEvidenceRecordID(raw, fallbackPrefix string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" && ValidateDocumentID(trimmed) == nil {
		return trimmed
	}
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '_'
		}
		return r
	}, trimmed)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned != "" && ValidateDocumentID(cleaned) == nil {
		return cleaned
	}
	sum := sha256.Sum256([]byte(fallbackPrefix + "\x00" + raw))
	return fallbackPrefix + ":" + hex.EncodeToString(sum[:16])
}

func sanitizeEvidenceDescription(raw string) string {
	if !utf8.ValidString(raw) {
		return ""
	}
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, raw)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return ""
	}
	if len(cleaned) > DecisionVerificationMaxEvidenceDescriptionBytes {
		cleaned = truncateUTF8Bytes(cleaned, DecisionVerificationMaxEvidenceDescriptionBytes)
		cleaned = strings.TrimSpace(cleaned)
	}
	if cleaned == "" {
		return ""
	}
	if _, err := validateDecisionTextField("description", cleaned, false, DecisionVerificationMaxEvidenceDescriptionBytes); err != nil {
		return ""
	}
	return cleaned
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		end = i
	}
	return s[:end]
}
