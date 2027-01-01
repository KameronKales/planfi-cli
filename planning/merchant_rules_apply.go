package planning

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	merchantRuleScopeUncategorized  = "uncategorized"
	merchantRuleScopeRuleAttributed = "rule_attributed"
	merchantRuleScopeAll            = "all"

	merchantRuleConflictReason = "multiple merchant rules match; edit the rules, narrow ruleIds, or use attribute-bank-posting for this FITID"
)

// MerchantRuleApplyRequest selects existing purchase postings and saved merchant
// rules for dry-run preview or atomic bulk categorization.
type MerchantRuleApplyRequest struct {
	// Destination limits evaluation to one bank or card account destination.
	// Omit to evaluate across all household destinations.
	Destination string `json:"destination,omitempty"`
	// FromDate limits evaluation to postings on or after YYYY-MM-DD (inclusive).
	FromDate string `json:"fromDate,omitempty"`
	// ThroughDate limits evaluation to postings on or before YYYY-MM-DD (inclusive).
	ThroughDate string `json:"throughDate,omitempty"`
	// RuleIDs restricts matching to the specified enabled saved rule IDs.
	// Omit (or pass empty/null) to evaluate all enabled saved merchant rules.
	RuleIDs []string `json:"ruleIds,omitempty"`
	// Scope selects which eligible purchase postings are evaluated:
	// "" or "uncategorized" (default): only uncategorized eligible purchases (len(Allocations) == 0).
	// "rule_attributed": uncategorized eligible purchases plus purchases previously attributed by a merchant rule (MerchantRuleID != ""). Manually attributed purchases remain protected.
	// "all": all eligible purchases, including manually attributed ones (explicit opt-in overwrite).
	Scope string `json:"scope,omitempty"`
	// RuleSetRevision pins the rule snapshot returned by preview-merchant-rules.
	// Omit to evaluate against the current saved rules at execution time.
	RuleSetRevision Revision `json:"ruleSetRevision,omitempty"`
	// SnapshotRevision pins the in-scope posting snapshot returned by
	// preview-merchant-rules. If supplied and any in-scope posting was added,
	// removed, or modified since preview, returns ErrRevisionConflict.
	SnapshotRevision Revision `json:"snapshotRevision,omitempty"`
	// StandingAuth optionally binds this merchant-rule apply to a host-scoped StandingAuthorization grant.
	StandingAuth *StandingAuthContext `json:"standingAuth,omitempty"`
}

func (q *MerchantRuleApplyRequest) UnmarshalJSON(raw []byte) error {
	type wire MerchantRuleApplyRequest
	return contractjson.Object(raw, (*wire)(q))
}

// MerchantRuleApplyRow describes one posting matched, applied, unchanged, or in
// conflict during a retroactive merchant-rule preview or bulk apply.
type MerchantRuleApplyRow struct {
	Destination          string              `json:"destination"`
	FITID                string              `json:"fitId"`
	CurrentFITID         string              `json:"currentFitId,omitempty"`
	Date                 string              `json:"date"`
	Payee                string              `json:"payee"`
	Amount               USD                 `json:"amount"`
	PreviousRevision     Revision            `json:"previousRevision"`
	Revision             Revision            `json:"revision"`
	Status               string              `json:"status"`
	Reason               string              `json:"reason,omitempty"`
	PreviousMerchantRule *MerchantRuleMatch  `json:"previousMerchantRule,omitempty"`
	MerchantRule         *MerchantRuleMatch  `json:"merchantRule,omitempty"`
	ConflictingRules     []string            `json:"conflictingRules,omitempty"`
	PreviousAllocations  []PostingAllocation `json:"previousAllocations,omitempty"`
	Allocations          []PostingAllocation `json:"allocations,omitempty"`
}

// MerchantRuleApplyResult summarizes a dry-run preview or transactional bulk apply
// of saved merchant rules across existing bank postings.
type MerchantRuleApplyResult struct {
	Scope            string                 `json:"scope"`
	RuleSetRevision  Revision               `json:"ruleSetRevision"`
	SnapshotRevision Revision               `json:"snapshotRevision"`
	EvaluatedCount   int                    `json:"evaluatedCount"`
	MatchedCount     int                    `json:"matchedCount"`
	AppliedCount     int                    `json:"appliedCount"`
	UnchangedCount   int                    `json:"unchangedCount"`
	ConflictCount    int                    `json:"conflictCount"`
	UnmatchedCount   int                    `json:"unmatchedCount"`
	Ready            bool                   `json:"ready"`
	Applied          bool                   `json:"applied"`
	Rows             []MerchantRuleApplyRow `json:"rows"`
}

type merchantRulePendingUpdate struct {
	candidateIdx int
	rowIdx       int
	rule         budget.MerchantRule
	target       []budget.PostingAllocation
}

type merchantRuleEvaluation struct {
	scope      string
	result     MerchantRuleApplyResult
	candidates []budget.BankPosting
	updates    []merchantRulePendingUpdate
}

func eligibleForMerchantRule(p budget.BankPosting) bool {
	return !p.Deleted &&
		p.Cents < 0 &&
		p.LoanPayment == nil &&
		p.CrossAccountLink == nil &&
		p.TransferID == "" &&
		p.NativeTransferID == "" &&
		!p.CardPayment &&
		p.Schedule == ""
}

func inScopeForMerchantRule(p budget.BankPosting, q MerchantRuleApplyRequest, scope string) bool {
	if !eligibleForMerchantRule(p) {
		return false
	}
	if q.Destination != "" && p.Destination != q.Destination {
		return false
	}
	if q.FromDate != "" && p.Date < q.FromDate {
		return false
	}
	if q.ThroughDate != "" && p.Date > q.ThroughDate {
		return false
	}
	switch scope {
	case merchantRuleScopeUncategorized:
		return len(p.Allocations) == 0
	case merchantRuleScopeRuleAttributed:
		return len(p.Allocations) == 0 || p.MerchantRuleID != ""
	case merchantRuleScopeAll:
		return true
	default:
		return false
	}
}

func validateMerchantRuleApplyRequest(q MerchantRuleApplyRequest) (string, error) {
	if strings.TrimSpace(q.Destination) != q.Destination {
		return "", contractjson.At("destination", errors.New("use the exact destination without surrounding whitespace"))
	}
	if q.FromDate != "" && !validBankDate(q.FromDate) {
		return "", contractjson.At("fromDate", errors.New("supply YYYY-MM-DD"))
	}
	if q.ThroughDate != "" && !validBankDate(q.ThroughDate) {
		return "", contractjson.At("throughDate", errors.New("supply YYYY-MM-DD"))
	}
	if q.FromDate != "" && q.ThroughDate != "" && q.ThroughDate < q.FromDate {
		return "", contractjson.At("throughDate", errors.New("throughDate must be on or after fromDate"))
	}
	scope := q.Scope
	if scope == "" {
		scope = merchantRuleScopeUncategorized
	}
	switch scope {
	case merchantRuleScopeUncategorized, merchantRuleScopeRuleAttributed, merchantRuleScopeAll:
	default:
		return "", contractjson.At("scope", errors.New("supply uncategorized, rule_attributed, or all"))
	}
	seen := make(map[string]bool, len(q.RuleIDs))
	for _, id := range q.RuleIDs {
		if !budget.ValidEnvelopeID(id) {
			return "", contractjson.At("ruleIds", fmt.Errorf("invalid merchant rule ID %q", id))
		}
		if seen[id] {
			return "", contractjson.At("ruleIds", fmt.Errorf("duplicate merchant rule ID %q", id))
		}
		seen[id] = true
	}
	return scope, nil
}

func selectMerchantRules(saved []budget.MerchantRule, ruleIDs []string) ([]budget.MerchantRule, error) {
	if len(ruleIDs) == 0 {
		out := make([]budget.MerchantRule, 0, len(saved))
		for _, r := range saved {
			if !r.Disabled {
				out = append(out, r)
			}
		}
		slices.SortFunc(out, func(a, b budget.MerchantRule) int {
			return strings.Compare(a.ID, b.ID)
		})
		return out, nil
	}
	byID := make(map[string]budget.MerchantRule, len(saved))
	for _, r := range saved {
		byID[r.ID] = r
	}
	out := make([]budget.MerchantRule, 0, len(ruleIDs))
	for _, id := range ruleIDs {
		r, ok := byID[id]
		if !ok {
			return nil, contractjson.At("ruleIds", fmt.Errorf("unknown merchant rule ID %q", id))
		}
		if r.Disabled {
			return nil, contractjson.At("ruleIds", fmt.Errorf("merchant rule %q is disabled", id))
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b budget.MerchantRule) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func merchantRuleSnapshotRevision(candidates []budget.BankPosting) Revision {
	hash := sha256.New()
	for _, p := range candidates {
		fmt.Fprintf(hash, "%s\x00%s\x00%s\x00%s\n", p.Key, p.Revision, p.MerchantRuleID, p.MerchantRuleRevision)
	}
	return Revision(fmt.Sprintf("%x", hash.Sum(nil)))
}

func evaluateMerchantRules(plan budget.Plan, q MerchantRuleApplyRequest) (merchantRuleEvaluation, error) {
	scope, err := validateMerchantRuleApplyRequest(q)
	if err != nil {
		return merchantRuleEvaluation{}, err
	}
	ruleSetRev := merchantRuleSetRevision(plan.MerchantRules)
	if q.RuleSetRevision != "" && q.RuleSetRevision != ruleSetRev {
		return merchantRuleEvaluation{}, ErrRevisionConflict
	}
	rules, err := selectMerchantRules(plan.MerchantRules, q.RuleIDs)
	if err != nil {
		return merchantRuleEvaluation{}, err
	}

	var candidates []budget.BankPosting
	for _, p := range plan.BankPostings {
		if inScopeForMerchantRule(p, q, scope) {
			candidates = append(candidates, p)
		}
	}
	slices.SortFunc(candidates, func(a, b budget.BankPosting) int {
		if c := strings.Compare(a.Date, b.Date); c != 0 {
			return c
		}
		if c := strings.Compare(a.Destination, b.Destination); c != 0 {
			return c
		}
		if c := strings.Compare(a.FITID, b.FITID); c != 0 {
			return c
		}
		return strings.Compare(a.Key, b.Key)
	})

	snapshotRev := merchantRuleSnapshotRevision(candidates)
	if q.SnapshotRevision != "" && q.SnapshotRevision != snapshotRev {
		return merchantRuleEvaluation{}, ErrRevisionConflict
	}

	res := MerchantRuleApplyResult{
		Scope:            scope,
		RuleSetRevision:  ruleSetRev,
		SnapshotRevision: snapshotRev,
		EvaluatedCount:   len(candidates),
		Ready:            true,
		Rows:             []MerchantRuleApplyRow{},
	}
	var updates []merchantRulePendingUpdate

	for idx, p := range candidates {
		matches := matchingMerchantRules(rules, p.Destination, p.Name)
		if len(matches) == 0 {
			res.UnmatchedCount++
			continue
		}
		prevRev := Revision(p.Revision)
		prevRule := postingMerchantRule(p)
		prevAllocs := presentAllocations(p.Allocations)
		row := MerchantRuleApplyRow{
			Destination:          p.Destination,
			FITID:                p.FITID,
			CurrentFITID:         p.LastCorrectionID,
			Date:                 p.Date,
			Payee:                p.Name,
			Amount:               USDFromCents(p.Cents),
			PreviousRevision:     prevRev,
			Revision:             prevRev,
			PreviousMerchantRule: prevRule,
			PreviousAllocations:  prevAllocs,
		}
		if len(matches) == 1 {
			r := matches[0]
			target := []budget.PostingAllocation{{Category: r.Category, Cents: -p.Cents}}
			if slices.Equal(p.Allocations, target) && p.MerchantRuleID == r.ID && p.MerchantRuleRevision == r.Revision {
				row.Status = "unchanged"
				row.MerchantRule = prevRule
				row.Allocations = prevAllocs
				res.UnchangedCount++
				res.Rows = append(res.Rows, row)
				continue
			}
			row.Status = "matched"
			row.MerchantRule = &MerchantRuleMatch{ID: r.ID, Revision: Revision(r.Revision)}
			row.Allocations = presentAllocations(target)
			res.MatchedCount++
			rowIdx := len(res.Rows)
			res.Rows = append(res.Rows, row)
			updates = append(updates, merchantRulePendingUpdate{
				candidateIdx: idx,
				rowIdx:       rowIdx,
				rule:         r,
				target:       target,
			})
			continue
		}
		row.Status = "conflict"
		row.Reason = merchantRuleConflictReason
		row.Allocations = prevAllocs
		row.ConflictingRules = make([]string, len(matches))
		for i, r := range matches {
			row.ConflictingRules[i] = r.ID
		}
		res.Ready = false
		res.ConflictCount++
		res.Rows = append(res.Rows, row)
	}

	return merchantRuleEvaluation{
		scope:      scope,
		result:     res,
		candidates: candidates,
		updates:    updates,
	}, nil
}

// PreviewMerchantRules evaluates saved merchant rules against existing eligible
// purchase postings inside a read-only transaction without modifying the household.
func (h *Household) PreviewMerchantRules(ctx context.Context, q MerchantRuleApplyRequest) (MerchantRuleApplyResult, error) {
	if q.StandingAuth != nil {
		if err := q.StandingAuth.Validate(); err != nil {
			return MerchantRuleApplyResult{}, err
		}
	}
	if _, err := validateMerchantRuleApplyRequest(q); err != nil {
		return MerchantRuleApplyResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (MerchantRuleApplyResult, error) {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return MerchantRuleApplyResult{}, err
		}
		eval, err := evaluateMerchantRules(plan, q)
		if err != nil {
			return MerchantRuleApplyResult{}, err
		}
		return eval.result, nil
	})
}

// ApplyMerchantRules atomically applies saved merchant rules to existing eligible
// purchase postings inside a single write transaction. Returns ErrInvalidInput
// with zero writes if any evaluated posting matches multiple rules, or
// ErrRevisionConflict if ruleSetRevision or snapshotRevision is stale.
func (h *Household) ApplyMerchantRules(ctx context.Context, q MerchantRuleApplyRequest) (MerchantRuleApplyResult, error) {
	usingStandingAuth, evalNow, err := prepareStandingAuthOp(h, q.StandingAuth)
	if err != nil {
		return MerchantRuleApplyResult{}, err
	}
	scope, err := validateMerchantRuleApplyRequest(q)
	if err != nil {
		return MerchantRuleApplyResult{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (MerchantRuleApplyResult, error) {
		var (
			clock     resolvedStandingAuthClock
			preDigest string
			evalRes   EvaluateAuthorizationResult
			idemKey   string
			acctRefs  []SourceTargetRef
		)
		if usingStandingAuth {
			clock, err = resolveStandingAuthClockTx(tx, evalNow)
			if err != nil {
				return MerchantRuleApplyResult{}, err
			}
			preState, stateErr := stateSummaryTx(tx)
			if stateErr != nil {
				return MerchantRuleApplyResult{}, stateErr
			}
			preDigest = preState.Digest
			// Level 1 evidence-minting sub-guard: reject non-empty ruleIds
			// (cherry-picking around Gate 7 conflicts) or scope == "all"
			// (overwriting human manual attributions) with zero writes.
			if len(q.RuleIDs) > 0 || scope == merchantRuleScopeAll {
				_, saErr := evaluateStandingAuthForOpTx(tx, h.standingAuthScope, &clock, standingAuthOpEvalParams{
					StandingAuth:              q.StandingAuth,
					OperationClass:            StandingAuthClassMerchantRuleApplication,
					OperationName:             "apply-merchant-rules",
					ProhibitedSubGuardCode:    StandingAuthReasonProhibitedEvidenceMinting,
					PreMutationSnapshotDigest: preDigest,
				})
				if saErr != nil {
					return MerchantRuleApplyResult{}, saErr
				}
				return MerchantRuleApplyResult{}, newStandingAuthDeniedError(StandingAuthReasonProhibitedEvidenceMinting)
			}
		}

		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return MerchantRuleApplyResult{}, err
		}
		eval, err := evaluateMerchantRules(plan, q)
		if err != nil {
			return MerchantRuleApplyResult{}, err
		}

		if usingStandingAuth {
			domainAsOf := q.ThroughDate
			cardDest := make(map[string]bool)
			for _, p := range plan.BankPostings {
				if p.CreditCard {
					cardDest[p.Destination] = true
				}
			}
			dests := make([]string, 0)
			if q.Destination != "" {
				dests = append(dests, q.Destination)
			} else {
				for _, u := range eval.updates {
					p := eval.candidates[u.candidateIdx]
					dests = append(dests, p.Destination)
					domainAsOf = maxISOString(domainAsOf, p.Date)
				}
				if len(dests) == 0 {
					for _, p := range eval.candidates {
						dests = append(dests, p.Destination)
					}
				}
			}
			for _, u := range eval.updates {
				domainAsOf = maxISOString(domainAsOf, eval.candidates[u.candidateIdx].Date)
			}
			for _, d := range sortUniqueStrings(dests) {
				if ref, rErr := resolveBankDestinationTargetRefTx(tx, d, cardDest[d]); rErr == nil && !ref.IsEmpty() {
					acctRefs = append(acctRefs, ref)
				}
			}
			acctRefs = uniqueSortedSourceTargetRefs(acctRefs)
			idemKey = q.StandingAuth.IdempotencyKey
			if idemKey == "" {
				idemKey = standingAuthDefaultIdemKey("apply-merchant-rules", preDigest, q.Destination, q.FromDate, q.ThroughDate, scope)
			}
			zeroImpact := KnownBalance(USDFromCents(0))
			evalRes, err = evaluateStandingAuthForOpTx(tx, h.standingAuthScope, &clock, standingAuthOpEvalParams{
				StandingAuth:              q.StandingAuth,
				OperationClass:            StandingAuthClassMerchantRuleApplication,
				OperationName:             "apply-merchant-rules",
				DomainAsOf:                domainAsOf,
				Domains:                   []string{"bank"},
				Accounts:                  acctRefs,
				Impact:                    &zeroImpact,
				IdempotencyKey:            idemKey,
				PreMutationSnapshotDigest: preDigest,
			})
			if err != nil {
				return MerchantRuleApplyResult{}, err
			}
		}

		if eval.result.ConflictCount > 0 {
			return MerchantRuleApplyResult{}, contractjson.Invalid(errors.New("merchant rule application has unresolved conflicts; preview and resolve conflicting rules before applying"))
		}
		for _, u := range eval.updates {
			p := eval.candidates[u.candidateIdx]
			p.Allocations = u.target
			p.MerchantRuleID = u.rule.ID
			p.MerchantRuleRevision = u.rule.Revision
			newRev, err := budget.SavePostingAllocations(ctx, tx, p, p.Revision)
			if err != nil {
				return MerchantRuleApplyResult{}, err
			}
			p.Revision = newRev
			eval.candidates[u.candidateIdx] = p
			eval.result.Rows[u.rowIdx].Status = "applied"
			eval.result.Rows[u.rowIdx].Revision = Revision(newRev)
			eval.result.Rows[u.rowIdx].MerchantRule = postingMerchantRule(p)
			eval.result.Rows[u.rowIdx].Allocations = presentAllocations(p.Allocations)
			eval.result.AppliedCount++
		}
		eval.result.Applied = true
		postCandidates := make([]budget.BankPosting, 0, len(eval.candidates))
		for _, p := range eval.candidates {
			if inScopeForMerchantRule(p, q, eval.scope) {
				postCandidates = append(postCandidates, p)
			}
		}
		eval.result.SnapshotRevision = merchantRuleSnapshotRevision(postCandidates)

		if usingStandingAuth {
			if _, useErr := recordStandingAuthUsageIdempotentTx(
				tx,
				clock,
				evalRes,
				h.standingAuthScope.ActorID,
				StandingAuthClassMerchantRuleApplication,
				"apply-merchant-rules",
				idemKey,
				USDFromCents(0),
				sourceTargetRefsToStrings(acctRefs),
				"",
				"",
				"",
			); useErr != nil {
				return MerchantRuleApplyResult{}, useErr
			}
		}
		return eval.result, nil
	})
}
