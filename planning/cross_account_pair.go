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
	"time"
	"unicode"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	defaultCrossAccountMaxTransferDayDelta = defaultBankTransferMatchMaxDayDelta
	maxCrossAccountTransferDayDelta        = maxBankTransferMatchDayDelta
	defaultCrossAccountMaxPayrollDays      = 7
	maxCrossAccountPayrollDays             = 30

	maxPayrollSplitLegs        = 4
	maxSplitSubsetsPerPayroll  = 32
	crossAccountLinkIDPrefix   = "xlink-"
	crossAccountMaxReasonBytes = 256

	// Canonical CrossAccountMatchCandidate.Kind values.
	CrossAccountMatchKindBankTransfer                  = "bank_transfer"
	CrossAccountMatchKindCardPayment                   = "card_payment"
	CrossAccountMatchKindInvestmentContribution        = "investment_contribution"
	CrossAccountMatchKindInvestmentWithdrawal          = "investment_withdrawal"
	CrossAccountMatchKindPayrollNetDeposit             = "payroll_net_deposit"
	CrossAccountMatchKindPayrollRetirementContribution = "payroll_retirement_contribution"
	CrossAccountMatchKindPayrollHSAContribution        = "payroll_hsa_contribution"

	// Canonical CrossAccountMatchCandidate.Status values.
	CrossAccountMatchStatusUnambiguous = bankTransferMatchStatusUnambiguous
	CrossAccountMatchStatusAmbiguous   = bankTransferMatchStatusAmbiguous

	crossAccountDiagnosticStatusAwaitingSettlement = "awaiting_settlement"
	crossAccountDiagnosticStatusOverdue            = "unreconciled"
)

// IsValidCrossAccountMatchKind reports whether kind is one of the 7 canonical
// CrossAccountMatchCandidate kinds.
func IsValidCrossAccountMatchKind(kind string) bool {
	switch kind {
	case CrossAccountMatchKindBankTransfer,
		CrossAccountMatchKindCardPayment,
		CrossAccountMatchKindInvestmentContribution,
		CrossAccountMatchKindInvestmentWithdrawal,
		CrossAccountMatchKindPayrollNetDeposit,
		CrossAccountMatchKindPayrollRetirementContribution,
		CrossAccountMatchKindPayrollHSAContribution:
		return true
	default:
		return false
	}
}

// IsValidCrossAccountMatchStatus reports whether status is unambiguous or ambiguous.
func IsValidCrossAccountMatchStatus(status string) bool {
	return status == CrossAccountMatchStatusUnambiguous || status == CrossAccountMatchStatusAmbiguous
}

// CrossAccountMatchCandidate represents one deterministic cross-account transfer
// or payroll reconciliation candidate across bank, card, brokerage, retirement,
// HSA, and A1 payroll records.
type CrossAccountMatchCandidate struct {
	Kind               string                     `json:"kind"`
	Status             string                     `json:"status"`
	SuggestedLinkID    string                     `json:"suggestedLinkId"`
	DayDelta           int                        `json:"dayDelta"`
	Principal          USD                        `json:"principal"`
	Fee                USD                        `json:"fee"`
	CrossPeriod        bool                       `json:"crossPeriod,omitempty"`
	BankLegs           []BankTransferCandidateLeg `json:"bankLegs,omitempty"`
	TargetRef          SourceTargetRef            `json:"targetRef,omitempty"`
	InvestmentFlowID   string                     `json:"investmentFlowId,omitempty"`
	InvestmentFlowDate string                     `json:"investmentFlowDate,omitempty"`
	SourceRecordID     string                     `json:"sourceRecordId,omitempty"`
	PayrollDate        string                     `json:"payrollDate,omitempty"`
	AmbiguityReason    string                     `json:"ambiguityReason,omitempty"`
}

// crossAccountMatchOptions configures deterministic cross-account and payroll
// match evaluation over a civil-date period as of a bi-temporal asOf date.
type crossAccountMatchOptions struct {
	Period                     DateRange
	AsOf                       string
	MaxTransferDayDelta        *int
	MaxPayrollContributionDays *int
	MaxTransferFee             *USD
}

type normalizedCrossAccountOptions struct {
	period                     DateRange
	asOf                       string
	maxTransferDayDelta        int
	maxPayrollContributionDays int
	maxTransferFee             USD
}

func validateCrossAccountMatchOptions(opts crossAccountMatchOptions) (normalizedCrossAccountOptions, error) {
	if err := opts.Period.Validate(); err != nil {
		return normalizedCrossAccountOptions{}, contractjson.At("period", err)
	}
	if err := validateOtherAssetEffectiveAt(opts.AsOf); err != nil {
		return normalizedCrossAccountOptions{}, contractjson.At("asOf", err)
	}
	maxTransferDayDelta := defaultCrossAccountMaxTransferDayDelta
	if opts.MaxTransferDayDelta != nil {
		if *opts.MaxTransferDayDelta < 0 || *opts.MaxTransferDayDelta > maxCrossAccountTransferDayDelta {
			return normalizedCrossAccountOptions{}, contractjson.At("maxTransferDayDelta", fmt.Errorf("maxTransferDayDelta must be between 0 and %d inclusive", maxCrossAccountTransferDayDelta))
		}
		maxTransferDayDelta = *opts.MaxTransferDayDelta
	}
	maxPayrollDays := defaultCrossAccountMaxPayrollDays
	if opts.MaxPayrollContributionDays != nil {
		if *opts.MaxPayrollContributionDays < 0 || *opts.MaxPayrollContributionDays > maxCrossAccountPayrollDays {
			return normalizedCrossAccountOptions{}, contractjson.At("maxPayrollContributionDays", fmt.Errorf("maxPayrollContributionDays must be between 0 and %d inclusive", maxCrossAccountPayrollDays))
		}
		maxPayrollDays = *opts.MaxPayrollContributionDays
	}
	maxTransferFee := USDFromCents(0)
	if opts.MaxTransferFee != nil {
		if opts.MaxTransferFee.Cents() < 0 {
			return normalizedCrossAccountOptions{}, contractjson.At("maxTransferFee", errors.New("maxTransferFee must be nonnegative"))
		}
		maxTransferFee = *opts.MaxTransferFee
	}
	return normalizedCrossAccountOptions{
		period:                     opts.Period,
		asOf:                       opts.AsOf,
		maxTransferDayDelta:        maxTransferDayDelta,
		maxPayrollContributionDays: maxPayrollDays,
		maxTransferFee:             maxTransferFee,
	}, nil
}

// crossAccountTransitDiagnostic classifies a single unmatched transfer or
// payroll leg inside the evaluated period as either still within its settlement
// window (awaiting_settlement) or overdue (unmatched_transfer_leg / payroll_mismatch).
type crossAccountTransitDiagnostic struct {
	Status             string
	Category           string
	Kind               string
	LegDate            string
	SettlementDeadline string
	DaysElapsed        int
	FinancialImpact    USD
	TargetRef          SourceTargetRef
	AffectedTargets    []SourceTargetRef
	BankLeg            *BankTransferCandidateLeg
	InvestmentFlowID   string
	SourceRecordID     string
	Summary            string
}

type crossAccountMatchEvaluation struct {
	Period                     DateRange
	AsOf                       string
	MaxTransferDayDelta        int
	MaxPayrollContributionDays int
	MaxTransferFee             USD
	Candidates                 []CrossAccountMatchCandidate
	UnambiguousCount           int
	AmbiguousCount             int
	Diagnostics                []crossAccountTransitDiagnostic
}

type crossAccountApplyOptions struct {
	ClosedMonths   map[string]bool
	AllowCandidate func(CrossAccountMatchCandidate) bool
}

type crossAccountApplyResult struct {
	BankTransfersPaired     []PairedBankTransfer
	CrossAccountMatches     []CrossAccountMatchCandidate
	CrossAccountLinkedCount int
	BankPostingsLinkedCount int
	AmbiguousMatchCount     int
	SkippedClosedMonths     []string
	AppliedCount            int
	Evaluation              crossAccountMatchEvaluation
}

type crossAccountGraphNode struct {
	kind  string
	id    string
	label string
}

type crossAccountCandidateEntry struct {
	candidate      CrossAccountMatchCandidate
	nodes          []crossAccountGraphNode
	forceAmbiguous string
	legDates       []string
}

type payrollContributionObligation struct {
	kind        string
	bucket      string
	label       string
	amountCents int64
	sourceID    string
	payrollDate string
	targetRef   SourceTargetRef
}

type canonicalPayrollEntry struct {
	record      SourceRecord
	netPayCents int64
	memberIDs   map[string]bool
}

var crossAccountCorroborationStopWords = map[string]bool{
	"a":          true,
	"an":         true,
	"the":        true,
	"and":        true,
	"or":         true,
	"of":         true,
	"to":         true,
	"from":       true,
	"for":        true,
	"in":         true,
	"on":         true,
	"at":         true,
	"by":         true,
	"my":         true,
	"our":        true,
	"account":    true,
	"acct":       true,
	"bank":       true,
	"checking":   true,
	"savings":    true,
	"wire":       true,
	"transfer":   true,
	"xfer":       true,
	"ach":        true,
	"eft":        true,
	"payment":    true,
	"pmt":        true,
	"deposit":    true,
	"withdrawal": true,
	"debit":      true,
	"credit":     true,
	"fee":        true,
	"funds":      true,
	"cash":       true,
	"llc":        true,
	"inc":        true,
	"corp":       true,
	"co":         true,
	"na":         true,
	"fsb":        true,
}

func tokenizeCorroborationText(texts ...string) map[string]bool {
	tokens := make(map[string]bool)
	for _, text := range texts {
		if text == "" {
			continue
		}
		parts := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
		for _, tok := range parts {
			if len(tok) < 2 {
				continue
			}
			if crossAccountCorroborationStopWords[tok] {
				continue
			}
			if isAllASCIIUnsignedDigits(tok) && len(tok) <= 2 {
				continue
			}
			tokens[tok] = true
		}
	}
	return tokens
}

func isAllASCIIUnsignedDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// corroboratesInvestmentAccount returns true iff normalized bank payee or
// counterparty shares a case-insensitive non-generic token with the target
// InvestmentAccount's Institution, Name, or ID.
func corroboratesInvestmentAccount(p budget.BankPosting, acct InvestmentAccount) bool {
	bankTokens := tokenizeCorroborationText(p.Name, p.Counterparty)
	if len(bankTokens) == 0 {
		return false
	}
	acctTokens := tokenizeCorroborationText(acct.Institution, acct.Name, acct.ID)
	if len(acctTokens) == 0 {
		return false
	}
	for tok := range bankTokens {
		if acctTokens[tok] {
			return true
		}
	}
	return false
}

func addCalendarDaysISO(date string, days int) (string, error) {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return "", err
	}
	return t.AddDate(0, 0, days).Format(time.DateOnly), nil
}

func calendarDaysElapsedISO(fromDate, toDate string) (int, bool) {
	a, err := time.Parse(time.DateOnly, fromDate)
	if err != nil {
		return 0, false
	}
	b, err := time.Parse(time.DateOnly, toDate)
	if err != nil {
		return 0, false
	}
	return int(b.Sub(a) / (24 * time.Hour)), true
}

func dateInRange(date string, r DateRange) bool {
	return date >= r.From && date <= r.Through
}

func minISOString(a, b string) string {
	if a <= b {
		return a
	}
	return b
}

func scanAllInvestmentFlowsTx(tx household.Reader) ([]InvestmentFlow, error) {
	rows, err := storage.Scan(tx, "investflow")
	if err != nil {
		return nil, err
	}
	flows := make([]InvestmentFlow, 0, len(rows))
	for _, row := range rows {
		var rec investmentFlowRecord
		var f InvestmentFlow
		if err := json.Unmarshal(row.Value, &rec); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(rec.Document), &f); err != nil {
			return nil, err
		}
		flows = append(flows, f)
	}
	slices.SortFunc(flows, func(a, b InvestmentFlow) int {
		if c := strings.Compare(a.Date, b.Date); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return flows, nil
}

func bankPostingEligibleForCrossAccountLink(p budget.BankPosting, refCounts map[bankPostingRef]int) bool {
	if bankPostingExcludedFromTransferPairing(p) != "" {
		return false
	}
	if p.CreditCard || p.CardPayment || p.TransferID != "" {
		return false
	}
	if !validBankTransferLabel(p.Destination) || p.FITID == "" || p.Revision == "" {
		return false
	}
	if refCounts[bankPostingRef{p.Destination, p.FITID, Revision(p.Revision)}] != 1 {
		return false
	}
	return true
}

func payrollContributionAccountKindMatches(bucket, accountKind string) bool {
	switch bucket {
	case "pre_tax_retirement":
		switch accountKind {
		case "401k", "403b", "457b", "traditional-ira":
			return true
		}
	case "roth_retirement":
		switch accountKind {
		case "401k", "403b", "457b", "roth-ira":
			return true
		}
	case "hsa_contribution":
		return accountKind == "hsa"
	}
	return false
}

func suggestedCrossAccountLinkID(
	kind string,
	targetRef SourceTargetRef,
	investmentFlowID string,
	sourceRecordID string,
	legs []BankTransferCandidateLeg,
	principalCents int64,
	feeCents int64,
	used map[string]bool,
) string {
	var b strings.Builder
	b.WriteString(kind)
	b.WriteByte(0)
	b.WriteString(string(targetRef))
	b.WriteByte(0)
	b.WriteString(investmentFlowID)
	b.WriteByte(0)
	b.WriteString(sourceRecordID)
	b.WriteByte(0)
	fmt.Fprintf(&b, "%d\x00%d", principalCents, feeCents)
	for _, leg := range legs {
		b.WriteByte(0)
		b.WriteString(leg.Destination)
		b.WriteByte(0)
		b.WriteString(leg.FITID)
	}
	sum := sha256.Sum256([]byte(b.String()))
	base := crossAccountLinkIDPrefix + hex.EncodeToString(sum[:4])
	if !used[base] {
		return base
	}
	for suffix := 2; ; suffix++ {
		cand := fmt.Sprintf("%s-%d", base, suffix)
		if !used[cand] {
			return cand
		}
	}
}

func sortCandidateBankLegs(legs []BankTransferCandidateLeg) {
	slices.SortFunc(legs, func(a, b BankTransferCandidateLeg) int {
		if c := strings.Compare(a.Date, b.Date); c != 0 {
			return c
		}
		if c := strings.Compare(a.Destination, b.Destination); c != 0 {
			return c
		}
		if c := strings.Compare(a.FITID, b.FITID); c != 0 {
			return c
		}
		return strings.Compare(string(a.Revision), string(b.Revision))
	})
}

func collectCanonicalPayrollEntries(records []VersionedEnvelope[SourceRecord], asOf string) []canonicalPayrollEntry {
	type group struct {
		members []SourceRecord
	}
	groups := make(map[string]*group)
	keys := make([]string, 0)
	for _, env := range records {
		rec := env.Payload
		if rec.Domain != DataSourceDomainPayroll || rec.LifecycleState != SourceRecordStatePosted {
			continue
		}
		if rec.EffectiveDate > asOf {
			continue
		}
		key := rec.CanonicalRecordRef
		if key == "" {
			key = rec.ID
		}
		g, ok := groups[key]
		if !ok {
			g = &group{}
			groups[key] = g
			keys = append(keys, key)
		}
		g.members = append(g.members, rec)
	}
	slices.Sort(keys)

	out := make([]canonicalPayrollEntry, 0, len(keys))
	for _, key := range keys {
		members := groups[key].members
		slices.SortFunc(members, func(a, b SourceRecord) int {
			if c := cmp.Compare(a.AuthorityRank, b.AuthorityRank); c != 0 {
				return c
			}
			aHas := a.PayrollBreakdown != nil
			bHas := b.PayrollBreakdown != nil
			if aHas != bHas {
				if aHas {
					return -1
				}
				return 1
			}
			if c := strings.Compare(a.SourceID, b.SourceID); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})
		rep := members[0]
		var netPay int64
		if rep.PayrollBreakdown != nil {
			netPay = rep.PayrollBreakdown.NetPay.Cents()
		} else if rep.Amount != nil {
			netPay = rep.Amount.Cents()
		}
		memberIDs := make(map[string]bool, len(members))
		for _, m := range members {
			memberIDs[m.ID] = true
		}
		out = append(out, canonicalPayrollEntry{
			record:      rep,
			netPayCents: netPay,
			memberIDs:   memberIDs,
		})
	}
	slices.SortFunc(out, func(a, b canonicalPayrollEntry) int {
		if c := strings.Compare(a.record.EffectiveDate, b.record.EffectiveDate); c != 0 {
			return c
		}
		if c := strings.Compare(string(a.record.TargetRef), string(b.record.TargetRef)); c != 0 {
			return c
		}
		return strings.Compare(a.record.ID, b.record.ID)
	})
	return out
}

func findPayrollSplitSubsets(credits []budget.BankPosting, targetCents int64, maxLegs, maxSubsets int) ([][]budget.BankPosting, bool) {
	if len(credits) < 2 || targetCents <= 0 {
		return nil, false
	}
	ordered := slices.Clone(credits)
	slices.SortFunc(ordered, func(a, b budget.BankPosting) int {
		if c := cmp.Compare(b.Cents, a.Cents); c != 0 {
			return c
		}
		if c := strings.Compare(a.Date, b.Date); c != 0 {
			return c
		}
		if c := strings.Compare(a.Destination, b.Destination); c != 0 {
			return c
		}
		if c := strings.Compare(a.FITID, b.FITID); c != 0 {
			return c
		}
		return strings.Compare(a.Revision, b.Revision)
	})

	n := len(ordered)
	suffixSum := make([]int64, n+1)
	for i := n - 1; i >= 0; i-- {
		if ordered[i].Cents > math.MaxInt64-suffixSum[i+1] {
			suffixSum[i] = math.MaxInt64
		} else {
			suffixSum[i] = suffixSum[i+1] + ordered[i].Cents
		}
	}

	const maxDFSSteps = 100_000
	var results [][]budget.BankPosting
	capped := false
	steps := 0
	chosen := make([]budget.BankPosting, 0, maxLegs)

	var dfs func(idx int, curSum int64)
	dfs = func(idx int, curSum int64) {
		if capped {
			return
		}
		steps++
		if steps > maxDFSSteps {
			capped = true
			return
		}
		rem := targetCents - curSum
		if rem == 0 {
			if len(chosen) >= 2 {
				if len(results) >= maxSubsets {
					capped = true
					return
				}
				results = append(results, slices.Clone(chosen))
			}
			return
		}
		if len(chosen) >= maxLegs || idx >= n || suffixSum[idx] < rem {
			return
		}
		for i := idx; i < n; i++ {
			if capped {
				return
			}
			if suffixSum[i] < rem {
				break
			}
			c := ordered[i]
			if c.Cents <= 0 || c.Cents > rem {
				continue
			}
			chosen = append(chosen, c)
			dfs(i+1, curSum+c.Cents)
			chosen = chosen[:len(chosen)-1]
		}
	}

	dfs(0, 0)
	return results, capped
}

func formatBankLegNode(leg BankTransferCandidateLeg) crossAccountGraphNode {
	return crossAccountGraphNode{
		kind:  "bank",
		id:    leg.Destination + "\x00" + leg.FITID + "\x00" + string(leg.Revision),
		label: fmt.Sprintf("bank posting %s/%s", leg.Destination, leg.FITID),
	}
}

func formatFlowNode(flowID string) crossAccountGraphNode {
	return crossAccountGraphNode{
		kind:  "flow",
		id:    flowID,
		label: fmt.Sprintf("investment flow %s", flowID),
	}
}

func formatPayrollNetNode(sourceRecordID string) crossAccountGraphNode {
	return crossAccountGraphNode{
		kind:  "payroll_net",
		id:    sourceRecordID,
		label: fmt.Sprintf("payroll net deposit %s", sourceRecordID),
	}
}

func formatPayrollContribNode(sourceRecordID, bucket, label string) crossAccountGraphNode {
	return crossAccountGraphNode{
		kind:  "payroll_" + bucket,
		id:    sourceRecordID,
		label: fmt.Sprintf("payroll %s %s", label, sourceRecordID),
	}
}

func evaluateCrossAccountMatchesTx(
	ctx context.Context,
	tx household.Reader,
	opts crossAccountMatchOptions,
) (crossAccountMatchEvaluation, error) {
	if err := ctx.Err(); err != nil {
		return crossAccountMatchEvaluation{}, err
	}
	if tx == nil {
		return crossAccountMatchEvaluation{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	norm, err := validateCrossAccountMatchOptions(opts)
	if err != nil {
		return crossAccountMatchEvaluation{}, err
	}

	fullPlan, err := budget.Records(ctx, tx)
	if err != nil {
		return crossAccountMatchEvaluation{}, err
	}
	accountsByID := make(map[string]InvestmentAccount)
	accountList := make([]InvestmentAccount, 0)
	if err := scanInvestmentAccounts(tx, func(detail InvestmentAccountDetail) error {
		accountsByID[detail.Account.ID] = detail.Account
		accountList = append(accountList, detail.Account)
		return nil
	}); err != nil {
		return crossAccountMatchEvaluation{}, err
	}
	slices.SortFunc(accountList, func(a, b InvestmentAccount) int {
		return strings.Compare(a.ID, b.ID)
	})

	allFlows, err := scanAllInvestmentFlowsTx(tx)
	if err != nil {
		return crossAccountMatchEvaluation{}, err
	}
	allSourceRecords, err := listActiveSourceRecordsTx(tx)
	if err != nil {
		return crossAccountMatchEvaluation{}, err
	}

	return evaluateCrossAccountMatchesFromState(norm, fullPlan, accountsByID, accountList, allFlows, allSourceRecords)
}

func evaluateCrossAccountMatchesFromState(
	norm normalizedCrossAccountOptions,
	fullPlan budget.Plan,
	accountsByID map[string]InvestmentAccount,
	accountList []InvestmentAccount,
	allFlows []InvestmentFlow,
	allSourceRecords []VersionedEnvelope[SourceRecord],
) (crossAccountMatchEvaluation, error) {
	// Bi-temporal asOf snapshot: ignore any bank postings dated after asOf.
	asOfPlan := fullPlan
	asOfPlan.BankPostings = make([]budget.BankPosting, 0, len(fullPlan.BankPostings))
	for _, p := range fullPlan.BankPostings {
		if p.Date <= norm.asOf {
			asOfPlan.BankPostings = append(asOfPlan.BankPostings, p)
		}
	}
	slices.SortFunc(asOfPlan.BankPostings, func(a, b budget.BankPosting) int {
		if c := strings.Compare(a.Date, b.Date); c != 0 {
			return c
		}
		if c := strings.Compare(a.Destination, b.Destination); c != 0 {
			return c
		}
		if c := strings.Compare(a.FITID, b.FITID); c != 0 {
			return c
		}
		return strings.Compare(a.Revision, b.Revision)
	})

	transferWindowStart, err := addCalendarDaysISO(norm.period.From, -norm.maxTransferDayDelta)
	if err != nil {
		return crossAccountMatchEvaluation{}, err
	}
	transferWindowMaxEnd, err := addCalendarDaysISO(norm.period.Through, norm.maxTransferDayDelta)
	if err != nil {
		return crossAccountMatchEvaluation{}, err
	}
	transferWindowEnd := minISOString(transferWindowMaxEnd, norm.asOf)

	payrollWindowStart, err := addCalendarDaysISO(norm.period.From, -norm.maxPayrollContributionDays)
	if err != nil {
		return crossAccountMatchEvaluation{}, err
	}
	payrollWindowMaxEnd, err := addCalendarDaysISO(norm.period.Through, norm.maxPayrollContributionDays)
	if err != nil {
		return crossAccountMatchEvaluation{}, err
	}
	payrollWindowEnd := minISOString(payrollWindowMaxEnd, norm.asOf)

	// Index active bank postings, existing links, and existing pending transfers.
	refCounts := make(map[bankPostingRef]int, len(asOfPlan.BankPostings))
	transfersByID := make(map[string][]budget.BankPosting)
	usedLinkIDs := make(map[string]bool)
	alreadyLinkedFlowIDs := make(map[string]bool)
	linkedPayrollCents := make(map[string]int64)
	for _, p := range asOfPlan.BankPostings {
		if p.CrossAccountLink != nil && p.CrossAccountLink.LinkID != "" {
			usedLinkIDs[p.CrossAccountLink.LinkID] = true
		}
		if p.Deleted {
			continue
		}
		refCounts[bankPostingRef{p.Destination, p.FITID, Revision(p.Revision)}]++
		if p.TransferID != "" {
			transfersByID[p.TransferID] = append(transfersByID[p.TransferID], p)
		}
		if p.CrossAccountLink != nil {
			switch p.CrossAccountLink.Kind {
			case budget.CrossAccountLinkInvestmentContribution, budget.CrossAccountLinkInvestmentWithdrawal:
				if p.CrossAccountLink.InvestmentFlowID != "" {
					alreadyLinkedFlowIDs[p.CrossAccountLink.InvestmentFlowID] = true
				}
			case budget.CrossAccountLinkPayrollNetDeposit:
				if p.CrossAccountLink.SourceRecordID != "" {
					linkedPayrollCents[p.CrossAccountLink.SourceRecordID] += p.CrossAccountLink.PrincipalCents
				}
			}
		}
	}

	// Eligible deposit bank postings in the transfer window.
	var eligibleBankDebits []budget.BankPosting
	var eligibleBankCredits []budget.BankPosting
	for _, p := range asOfPlan.BankPostings {
		if !bankPostingEligibleForCrossAccountLink(p, refCounts) {
			continue
		}
		if p.Date < transferWindowStart || p.Date > transferWindowEnd {
			continue
		}
		if p.Cents < 0 {
			eligibleBankDebits = append(eligibleBankDebits, p)
		} else if p.Cents > 0 {
			eligibleBankCredits = append(eligibleBankCredits, p)
		}
	}

	// External cash InvestmentFlows as of norm.asOf that are not already bank-linked.
	var activeExternalFlows []InvestmentFlow
	for _, f := range allFlows {
		if f.Date > norm.asOf {
			continue
		}
		if f.Kind != "" || f.Amount.Cents() <= 0 {
			continue
		}
		// Only external single-endpoint flows participate in cross-account/payroll matching.
		if (f.ToAccount == "") == (f.FromAccount == "") {
			continue
		}
		if alreadyLinkedFlowIDs[f.ID] {
			continue
		}
		activeExternalFlows = append(activeExternalFlows, f)
	}

	canonicalPayrolls := collectCanonicalPayrollEntries(allSourceRecords, norm.asOf)

	entries := make([]crossAccountCandidateEntry, 0)

	// (a) Intra-bank transfers and credit-card payments via bank_transfer_pair.go.
	if transferWindowStart <= transferWindowEnd {
		intra := previewBankTransferMatchesFromPlan(asOfPlan, norm.maxTransferDayDelta, nil, transferWindowStart, transferWindowEnd)
		for _, bc := range intra.Candidates {
			kind := CrossAccountMatchKindBankTransfer
			if bc.CardPayment {
				kind = CrossAccountMatchKindCardPayment
			}
			legs := []BankTransferCandidateLeg{bc.Debit, bc.Credit}
			cand := CrossAccountMatchCandidate{
				Kind:            kind,
				SuggestedLinkID: bc.SuggestedTransferID,
				DayDelta:        bc.DayDelta,
				Principal:       bc.Amount,
				Fee:             USDFromCents(0),
				BankLegs:        legs,
			}
			entries = append(entries, crossAccountCandidateEntry{
				candidate: cand,
				nodes: []crossAccountGraphNode{
					formatBankLegNode(bc.Debit),
					formatBankLegNode(bc.Credit),
				},
				legDates: []string{bc.Debit.Date, bc.Credit.Date},
			})
		}
	}

	// (b) Bank <-> brokerage/retirement/HSA InvestmentFlow contributions & withdrawals.
	if transferWindowStart <= transferWindowEnd {
		for _, f := range activeExternalFlows {
			if f.Date < transferWindowStart || f.Date > transferWindowEnd {
				continue
			}
			isContribution := f.ToAccount != ""
			accountID := f.ToAccount
			if !isContribution {
				accountID = f.FromAccount
			}
			acct, ok := accountsByID[accountID]
			if !ok {
				continue
			}
			targetRef, err := FormatSourceTargetRef(SourceTargetAccount, accountID)
			if err != nil {
				continue
			}
			principalCents := f.Amount.Cents()

			if isContribution {
				for _, p := range eligibleBankDebits {
					if p.Cents == math.MinInt64 {
						continue
					}
					dayDelta, ok := bankDateDayDelta(p.Date, f.Date)
					if !ok || dayDelta > norm.maxTransferDayDelta {
						continue
					}
					outflowCents := -p.Cents
					feeCents := outflowCents - principalCents
					if feeCents < 0 || feeCents > norm.maxTransferFee.Cents() {
						continue
					}
					if feeCents > 0 && !corroboratesInvestmentAccount(p, acct) {
						continue
					}
					leg := candidateLegFromPosting(p)
					legs := []BankTransferCandidateLeg{leg}
					linkID := suggestedCrossAccountLinkID(
						CrossAccountMatchKindInvestmentContribution,
						targetRef,
						f.ID,
						"",
						legs,
						principalCents,
						feeCents,
						usedLinkIDs,
					)
					entries = append(entries, crossAccountCandidateEntry{
						candidate: CrossAccountMatchCandidate{
							Kind:               CrossAccountMatchKindInvestmentContribution,
							SuggestedLinkID:    linkID,
							DayDelta:           dayDelta,
							Principal:          USDFromCents(principalCents),
							Fee:                USDFromCents(feeCents),
							BankLegs:           legs,
							TargetRef:          targetRef,
							InvestmentFlowID:   f.ID,
							InvestmentFlowDate: f.Date,
						},
						nodes: []crossAccountGraphNode{
							formatBankLegNode(leg),
							formatFlowNode(f.ID),
						},
						legDates: []string{p.Date, f.Date},
					})
				}
			} else {
				for _, p := range eligibleBankCredits {
					dayDelta, ok := bankDateDayDelta(p.Date, f.Date)
					if !ok || dayDelta > norm.maxTransferDayDelta {
						continue
					}
					inflowCents := p.Cents
					feeCents := principalCents - inflowCents
					if feeCents < 0 || feeCents > norm.maxTransferFee.Cents() {
						continue
					}
					if feeCents > 0 && !corroboratesInvestmentAccount(p, acct) {
						continue
					}
					leg := candidateLegFromPosting(p)
					legs := []BankTransferCandidateLeg{leg}
					linkID := suggestedCrossAccountLinkID(
						CrossAccountMatchKindInvestmentWithdrawal,
						targetRef,
						f.ID,
						"",
						legs,
						principalCents,
						feeCents,
						usedLinkIDs,
					)
					entries = append(entries, crossAccountCandidateEntry{
						candidate: CrossAccountMatchCandidate{
							Kind:               CrossAccountMatchKindInvestmentWithdrawal,
							SuggestedLinkID:    linkID,
							DayDelta:           dayDelta,
							Principal:          USDFromCents(principalCents),
							Fee:                USDFromCents(feeCents),
							BankLegs:           legs,
							TargetRef:          targetRef,
							InvestmentFlowID:   f.ID,
							InvestmentFlowDate: f.Date,
						},
						nodes: []crossAccountGraphNode{
							formatBankLegNode(leg),
							formatFlowNode(f.ID),
						},
						legDates: []string{p.Date, f.Date},
					})
				}
			}
		}
	}

	// (c1) Posted A1 payroll SourceRecords matching netPay against single bank
	// deposit or unique split deposits within maxTransferDayDelta.
	payrollAlreadyLinkedCents := make(map[string]int64, len(canonicalPayrolls))
	for _, pe := range canonicalPayrolls {
		var linked int64
		for id := range pe.memberIDs {
			linked += linkedPayrollCents[id]
		}
		payrollAlreadyLinkedCents[pe.record.ID] = linked

		if transferWindowStart > transferWindowEnd {
			continue
		}
		if pe.record.EffectiveDate < transferWindowStart || pe.record.EffectiveDate > transferWindowEnd {
			continue
		}
		if pe.netPayCents <= 0 || linked > 0 {
			continue
		}
		if pe.record.TargetRef.Kind() != SourceTargetEntity {
			continue
		}

		var exactSingle []budget.BankPosting
		var splitPool []budget.BankPosting
		for _, p := range eligibleBankCredits {
			if p.Cents > pe.netPayCents {
				continue
			}
			dayDelta, ok := bankDateDayDelta(p.Date, pe.record.EffectiveDate)
			if !ok || dayDelta > norm.maxTransferDayDelta {
				continue
			}
			if p.Cents == pe.netPayCents {
				exactSingle = append(exactSingle, p)
			} else {
				splitPool = append(splitPool, p)
			}
		}

		payrollNode := formatPayrollNetNode(pe.record.ID)
		for _, p := range exactSingle {
			dayDelta, _ := bankDateDayDelta(p.Date, pe.record.EffectiveDate)
			leg := candidateLegFromPosting(p)
			legs := []BankTransferCandidateLeg{leg}
			linkID := suggestedCrossAccountLinkID(
				CrossAccountMatchKindPayrollNetDeposit,
				pe.record.TargetRef,
				"",
				pe.record.ID,
				legs,
				pe.netPayCents,
				0,
				usedLinkIDs,
			)
			entries = append(entries, crossAccountCandidateEntry{
				candidate: CrossAccountMatchCandidate{
					Kind:            CrossAccountMatchKindPayrollNetDeposit,
					SuggestedLinkID: linkID,
					DayDelta:        dayDelta,
					Principal:       USDFromCents(pe.netPayCents),
					Fee:             USDFromCents(0),
					BankLegs:        legs,
					TargetRef:       pe.record.TargetRef,
					SourceRecordID:  pe.record.ID,
					PayrollDate:     pe.record.EffectiveDate,
				},
				nodes: []crossAccountGraphNode{
					payrollNode,
					formatBankLegNode(leg),
				},
				legDates: []string{pe.record.EffectiveDate, p.Date},
			})
		}

		splitSubsets, capped := findPayrollSplitSubsets(splitPool, pe.netPayCents, maxPayrollSplitLegs, maxSplitSubsetsPerPayroll)
		for _, subset := range splitSubsets {
			legs := make([]BankTransferCandidateLeg, 0, len(subset))
			nodes := make([]crossAccountGraphNode, 0, len(subset)+1)
			nodes = append(nodes, payrollNode)
			legDates := make([]string, 0, len(subset)+1)
			legDates = append(legDates, pe.record.EffectiveDate)
			maxDelta := 0
			for _, p := range subset {
				d, _ := bankDateDayDelta(p.Date, pe.record.EffectiveDate)
				if d > maxDelta {
					maxDelta = d
				}
				leg := candidateLegFromPosting(p)
				legs = append(legs, leg)
				nodes = append(nodes, formatBankLegNode(leg))
				legDates = append(legDates, p.Date)
			}
			sortCandidateBankLegs(legs)
			linkID := suggestedCrossAccountLinkID(
				CrossAccountMatchKindPayrollNetDeposit,
				pe.record.TargetRef,
				"",
				pe.record.ID,
				legs,
				pe.netPayCents,
				0,
				usedLinkIDs,
			)
			forceReason := ""
			if capped {
				forceReason = fmt.Sprintf("multiple split deposit combinations match payroll record %s", pe.record.ID)
			}
			entries = append(entries, crossAccountCandidateEntry{
				candidate: CrossAccountMatchCandidate{
					Kind:            CrossAccountMatchKindPayrollNetDeposit,
					SuggestedLinkID: linkID,
					DayDelta:        maxDelta,
					Principal:       USDFromCents(pe.netPayCents),
					Fee:             USDFromCents(0),
					BankLegs:        legs,
					TargetRef:       pe.record.TargetRef,
					SourceRecordID:  pe.record.ID,
					PayrollDate:     pe.record.EffectiveDate,
				},
				nodes:          nodes,
				forceAmbiguous: forceReason,
				legDates:       legDates,
			})
		}
	}

	// (c2) Direct-from-payroll 401(k)/retirement and HSA contributions from
	// PayrollBreakdown matched against direct external deposit InvestmentFlows
	// within maxPayrollContributionDays.
	allPayrollObligations := make([]payrollContributionObligation, 0)
	for _, pe := range canonicalPayrolls {
		pb := pe.record.PayrollBreakdown
		if pb == nil {
			continue
		}
		if pb.PreTaxRetirement != nil && pb.PreTaxRetirement.Cents() > 0 {
			allPayrollObligations = append(allPayrollObligations, payrollContributionObligation{
				kind:        CrossAccountMatchKindPayrollRetirementContribution,
				bucket:      "pre_tax_retirement",
				label:       "pre-tax retirement contribution",
				amountCents: pb.PreTaxRetirement.Cents(),
				sourceID:    pe.record.ID,
				payrollDate: pe.record.EffectiveDate,
				targetRef:   pe.record.TargetRef,
			})
		}
		if pb.RothRetirement != nil && pb.RothRetirement.Cents() > 0 {
			allPayrollObligations = append(allPayrollObligations, payrollContributionObligation{
				kind:        CrossAccountMatchKindPayrollRetirementContribution,
				bucket:      "roth_retirement",
				label:       "Roth retirement contribution",
				amountCents: pb.RothRetirement.Cents(),
				sourceID:    pe.record.ID,
				payrollDate: pe.record.EffectiveDate,
				targetRef:   pe.record.TargetRef,
			})
		}
		if pb.HSAContribution != nil && pb.HSAContribution.Cents() > 0 {
			allPayrollObligations = append(allPayrollObligations, payrollContributionObligation{
				kind:        CrossAccountMatchKindPayrollHSAContribution,
				bucket:      "hsa_contribution",
				label:       "HSA contribution",
				amountCents: pb.HSAContribution.Cents(),
				sourceID:    pe.record.ID,
				payrollDate: pe.record.EffectiveDate,
				targetRef:   pe.record.TargetRef,
			})
		}
	}

	if payrollWindowStart <= payrollWindowEnd {
		for _, ob := range allPayrollObligations {
			if ob.payrollDate < payrollWindowStart || ob.payrollDate > payrollWindowEnd {
				continue
			}
			obNode := formatPayrollContribNode(ob.sourceID, ob.bucket, ob.label)
			for _, f := range activeExternalFlows {
				if f.ToAccount == "" || f.FromAccount != "" {
					continue
				}
				if f.Date < payrollWindowStart || f.Date > payrollWindowEnd {
					continue
				}
				if f.Amount.Cents() != ob.amountCents {
					continue
				}
				acct, ok := accountsByID[f.ToAccount]
				if !ok || !payrollContributionAccountKindMatches(ob.bucket, acct.Kind) {
					continue
				}
				dayDelta, ok := bankDateDayDelta(ob.payrollDate, f.Date)
				if !ok || dayDelta > norm.maxPayrollContributionDays {
					continue
				}
				targetRef, err := FormatSourceTargetRef(SourceTargetAccount, f.ToAccount)
				if err != nil {
					continue
				}
				linkID := suggestedCrossAccountLinkID(
					ob.kind,
					targetRef,
					f.ID,
					ob.sourceID,
					nil,
					ob.amountCents,
					0,
					usedLinkIDs,
				)
				entries = append(entries, crossAccountCandidateEntry{
					candidate: CrossAccountMatchCandidate{
						Kind:               ob.kind,
						SuggestedLinkID:    linkID,
						DayDelta:           dayDelta,
						Principal:          USDFromCents(ob.amountCents),
						Fee:                USDFromCents(0),
						TargetRef:          targetRef,
						InvestmentFlowID:   f.ID,
						InvestmentFlowDate: f.Date,
						SourceRecordID:     ob.sourceID,
						PayrollDate:        ob.payrollDate,
					},
					nodes: []crossAccountGraphNode{
						obNode,
						formatFlowNode(f.ID),
					},
					legDates: []string{ob.payrollDate, f.Date},
				})
			}
		}
	}

	// Enforce unified multipartite ambiguity graph across the full extended window.
	nodeDegrees := make(map[string]int, len(entries)*2)
	for _, entry := range entries {
		for _, n := range entry.nodes {
			nodeDegrees[n.kind+"\x00"+n.id]++
		}
	}

	// Track which legs participate in any candidate (unambiguous or ambiguous)
	// so unmatched-leg diagnostics only flag genuinely unmatched legs.
	matchedNodes := make(map[string]bool, len(nodeDegrees))
	for k := range nodeDegrees {
		matchedNodes[k] = true
	}

	// Emit candidates where >= 1 leg falls inside [period.From, period.Through].
	res := crossAccountMatchEvaluation{
		Period:                     norm.period,
		AsOf:                       norm.asOf,
		MaxTransferDayDelta:        norm.maxTransferDayDelta,
		MaxPayrollContributionDays: norm.maxPayrollContributionDays,
		MaxTransferFee:             norm.maxTransferFee,
		Candidates:                 make([]CrossAccountMatchCandidate, 0),
		Diagnostics:                make([]crossAccountTransitDiagnostic, 0),
	}

	for _, entry := range entries {
		inPeriod := false
		outPeriod := false
		for _, d := range entry.legDates {
			if dateInRange(d, norm.period) {
				inPeriod = true
			} else {
				outPeriod = true
			}
		}
		if !inPeriod {
			continue
		}

		cand := entry.candidate
		cand.CrossPeriod = inPeriod && outPeriod

		var sharedLabels []string
		for _, n := range entry.nodes {
			if nodeDegrees[n.kind+"\x00"+n.id] > 1 {
				sharedLabels = append(sharedLabels, n.label)
			}
		}
		if entry.forceAmbiguous != "" {
			sharedLabels = append(sharedLabels, entry.forceAmbiguous)
		}
		if len(sharedLabels) == 0 {
			cand.Status = CrossAccountMatchStatusUnambiguous
			res.UnambiguousCount++
		} else {
			slices.Sort(sharedLabels)
			sharedLabels = slices.Compact(sharedLabels)
			reason := "competing candidates share " + strings.Join(sharedLabels, "; ")
			if len(reason) > crossAccountMaxReasonBytes {
				reason = reason[:crossAccountMaxReasonBytes]
			}
			cand.Status = CrossAccountMatchStatusAmbiguous
			cand.AmbiguityReason = reason
			res.AmbiguousCount++
		}
		res.Candidates = append(res.Candidates, cand)
	}

	sortCrossAccountCandidates(res.Candidates)

	// Emit deterministic transit-window diagnostics for unmatched legs inside
	// [period.From, period.Through] (dated <= asOf).
	diags, err := buildCrossAccountTransitDiagnostics(
		norm,
		asOfPlan,
		transfersByID,
		refCounts,
		accountList,
		accountsByID,
		activeExternalFlows,
		canonicalPayrolls,
		payrollAlreadyLinkedCents,
		allPayrollObligations,
		matchedNodes,
	)
	if err != nil {
		return crossAccountMatchEvaluation{}, err
	}
	res.Diagnostics = diags

	return res, nil
}

func buildCrossAccountTransitDiagnostics(
	norm normalizedCrossAccountOptions,
	asOfPlan budget.Plan,
	transfersByID map[string][]budget.BankPosting,
	refCounts map[bankPostingRef]int,
	accountList []InvestmentAccount,
	accountsByID map[string]InvestmentAccount,
	activeExternalFlows []InvestmentFlow,
	canonicalPayrolls []canonicalPayrollEntry,
	payrollAlreadyLinkedCents map[string]int64,
	allPayrollObligations []payrollContributionObligation,
	matchedNodes map[string]bool,
) ([]crossAccountTransitDiagnostic, error) {
	diags := make([]crossAccountTransitDiagnostic, 0)

	classifyWindow := func(legDate string, maxDays int, overdueCategory string) (string, string, string, int, error) {
		deadline, err := addCalendarDaysISO(legDate, maxDays)
		if err != nil {
			return "", "", "", 0, err
		}
		elapsed, ok := calendarDaysElapsedISO(legDate, norm.asOf)
		if !ok || elapsed < 0 {
			elapsed = 0
		}
		if norm.asOf <= deadline {
			return crossAccountDiagnosticStatusAwaitingSettlement, FinancialExceptionCategoryAwaitingSettlement, deadline, elapsed, nil
		}
		return crossAccountDiagnosticStatusOverdue, overdueCategory, deadline, elapsed, nil
	}

	// 1. Single unmatched bank transfer legs inside [period.From, period.Through]:
	//    - explicit pending single-leg intra-bank/card transfers (TransferID != "" with 1 leg)
	//    - unclassified deposit bank postings marked XFER or corroborating a known InvestmentAccount
	for _, p := range asOfPlan.BankPostings {
		if p.Deleted || p.Cents == 0 || !dateInRange(p.Date, norm.period) || p.Date > norm.asOf {
			continue
		}
		if !validBankTransferLabel(p.Destination) || p.FITID == "" || p.Revision == "" {
			continue
		}
		if refCounts[bankPostingRef{p.Destination, p.FITID, Revision(p.Revision)}] != 1 {
			continue
		}
		leg := candidateLegFromPosting(p)
		bankNode := formatBankLegNode(leg)
		if matchedNodes[bankNode.kind+"\x00"+bankNode.id] {
			continue
		}

		absCents := p.Cents
		if absCents < 0 {
			if absCents == math.MinInt64 {
				continue
			}
			absCents = -absCents
		}

		// Case 1a: explicit pending single-leg transfer.
		if p.TransferID != "" {
			if len(transfersByID[p.TransferID]) != 1 {
				continue
			}
			kind := CrossAccountMatchKindBankTransfer
			if p.CardPayment || p.CreditCard {
				kind = CrossAccountMatchKindCardPayment
			}
			targetKind := SourceTargetBank
			if p.CreditCard {
				targetKind = SourceTargetCard
			}
			primaryRef, err := FormatSourceTargetRef(targetKind, p.Destination)
			if err != nil {
				continue
			}
			affected := []SourceTargetRef{primaryRef}
			if p.Counterparty != "" {
				cpKind := SourceTargetBank
				if p.CardPayment && !p.CreditCard {
					cpKind = SourceTargetCard
				}
				if cpRef, err := FormatSourceTargetRef(cpKind, p.Counterparty); err == nil && cpRef != primaryRef {
					affected = append(affected, cpRef)
				}
			}
			slices.Sort(affected)
			status, cat, deadline, elapsed, err := classifyWindow(p.Date, norm.maxTransferDayDelta, FinancialExceptionCategoryUnmatchedTransferLeg)
			if err != nil {
				return nil, err
			}
			legCopy := leg
			summary := fmt.Sprintf("Unmatched %s leg on %s (%s, %s); settlement deadline %s", kind, p.Destination, p.Date, USDFromCents(absCents), deadline)
			diags = append(diags, crossAccountTransitDiagnostic{
				Status:             status,
				Category:           cat,
				Kind:               kind,
				LegDate:            p.Date,
				SettlementDeadline: deadline,
				DaysElapsed:        elapsed,
				FinancialImpact:    USDFromCents(absCents),
				TargetRef:          primaryRef,
				AffectedTargets:    affected,
				BankLeg:            &legCopy,
				Summary:            summary,
			})
			continue
		}

		// Case 1b: unclassified deposit bank leg that is XFER or corroborates an InvestmentAccount.
		if !bankPostingEligibleForCrossAccountLink(p, refCounts) || len(p.Allocations) > 0 {
			continue
		}
		isXFER := strings.EqualFold(p.BankKind, "XFER")
		var corroboratedAccounts []InvestmentAccount
		for _, acct := range accountList {
			if corroboratesInvestmentAccount(p, acct) {
				corroboratedAccounts = append(corroboratedAccounts, acct)
			}
		}
		if !isXFER && len(corroboratedAccounts) == 0 {
			continue
		}

		primaryRef, err := FormatSourceTargetRef(SourceTargetBank, p.Destination)
		if err != nil {
			continue
		}
		affected := []SourceTargetRef{primaryRef}
		kind := CrossAccountMatchKindBankTransfer
		if len(corroboratedAccounts) > 0 {
			if p.Cents < 0 {
				kind = CrossAccountMatchKindInvestmentContribution
			} else {
				kind = CrossAccountMatchKindInvestmentWithdrawal
			}
			if len(corroboratedAccounts) == 1 {
				if acctRef, err := FormatSourceTargetRef(SourceTargetAccount, corroboratedAccounts[0].ID); err == nil {
					affected = append(affected, acctRef)
				}
			}
		}
		slices.Sort(affected)
		status, cat, deadline, elapsed, err := classifyWindow(p.Date, norm.maxTransferDayDelta, FinancialExceptionCategoryUnmatchedTransferLeg)
		if err != nil {
			return nil, err
		}
		legCopy := leg
		summary := fmt.Sprintf("Unmatched %s bank leg on %s (%s, %s); settlement deadline %s", kind, p.Destination, p.Date, USDFromCents(absCents), deadline)
		diags = append(diags, crossAccountTransitDiagnostic{
			Status:             status,
			Category:           cat,
			Kind:               kind,
			LegDate:            p.Date,
			SettlementDeadline: deadline,
			DaysElapsed:        elapsed,
			FinancialImpact:    USDFromCents(absCents),
			TargetRef:          primaryRef,
			AffectedTargets:    affected,
			BankLeg:            &legCopy,
			Summary:            summary,
		})
	}

	// 2. Unmatched external cash InvestmentFlows inside [period.From, period.Through].
	for _, f := range activeExternalFlows {
		if !dateInRange(f.Date, norm.period) || f.Date > norm.asOf {
			continue
		}
		flowNode := formatFlowNode(f.ID)
		if matchedNodes[flowNode.kind+"\x00"+flowNode.id] {
			continue
		}
		isContribution := f.ToAccount != ""
		accountID := f.ToAccount
		kind := CrossAccountMatchKindInvestmentContribution
		if !isContribution {
			accountID = f.FromAccount
			kind = CrossAccountMatchKindInvestmentWithdrawal
		}
		if _, ok := accountsByID[accountID]; !ok {
			continue
		}
		targetRef, err := FormatSourceTargetRef(SourceTargetAccount, accountID)
		if err != nil {
			continue
		}
		status, cat, deadline, elapsed, err := classifyWindow(f.Date, norm.maxTransferDayDelta, FinancialExceptionCategoryUnmatchedTransferLeg)
		if err != nil {
			return nil, err
		}
		summary := fmt.Sprintf("Unmatched %s flow %s on %s (%s, %s); settlement deadline %s", kind, f.ID, targetRef, f.Date, f.Amount, deadline)
		diags = append(diags, crossAccountTransitDiagnostic{
			Status:             status,
			Category:           cat,
			Kind:               kind,
			LegDate:            f.Date,
			SettlementDeadline: deadline,
			DaysElapsed:        elapsed,
			FinancialImpact:    f.Amount,
			TargetRef:          targetRef,
			AffectedTargets:    []SourceTargetRef{targetRef},
			InvestmentFlowID:   f.ID,
			Summary:            summary,
		})
	}

	// 3. Unmatched posted A1 payroll net deposits inside [period.From, period.Through].
	for _, pe := range canonicalPayrolls {
		if !dateInRange(pe.record.EffectiveDate, norm.period) || pe.record.EffectiveDate > norm.asOf {
			continue
		}
		if pe.netPayCents <= 0 || pe.record.TargetRef.Kind() != SourceTargetEntity {
			continue
		}
		linked := payrollAlreadyLinkedCents[pe.record.ID]
		if linked >= pe.netPayCents {
			continue
		}
		payrollNode := formatPayrollNetNode(pe.record.ID)
		if matchedNodes[payrollNode.kind+"\x00"+payrollNode.id] {
			continue
		}
		remaining := pe.netPayCents - linked
		status, cat, deadline, elapsed, err := classifyWindow(pe.record.EffectiveDate, norm.maxTransferDayDelta, FinancialExceptionCategoryPayrollMismatch)
		if err != nil {
			return nil, err
		}
		summary := fmt.Sprintf("Unmatched payroll net deposit %s on %s (%s, %s); settlement deadline %s", pe.record.ID, pe.record.TargetRef, pe.record.EffectiveDate, USDFromCents(remaining), deadline)
		diags = append(diags, crossAccountTransitDiagnostic{
			Status:             status,
			Category:           cat,
			Kind:               CrossAccountMatchKindPayrollNetDeposit,
			LegDate:            pe.record.EffectiveDate,
			SettlementDeadline: deadline,
			DaysElapsed:        elapsed,
			FinancialImpact:    USDFromCents(remaining),
			TargetRef:          pe.record.TargetRef,
			AffectedTargets:    []SourceTargetRef{pe.record.TargetRef},
			SourceRecordID:     pe.record.ID,
			Summary:            summary,
		})
	}

	// 4. Unmatched direct-from-payroll retirement/HSA contribution obligations inside [period.From, period.Through].
	for _, ob := range allPayrollObligations {
		if !dateInRange(ob.payrollDate, norm.period) || ob.payrollDate > norm.asOf {
			continue
		}
		if ob.targetRef.IsEmpty() {
			continue
		}
		obNode := formatPayrollContribNode(ob.sourceID, ob.bucket, ob.label)
		if matchedNodes[obNode.kind+"\x00"+obNode.id] {
			continue
		}
		status, cat, deadline, elapsed, err := classifyWindow(ob.payrollDate, norm.maxPayrollContributionDays, FinancialExceptionCategoryPayrollMismatch)
		if err != nil {
			return nil, err
		}
		summary := fmt.Sprintf("Unmatched payroll %s from %s on %s (%s, %s); settlement deadline %s", ob.label, ob.sourceID, ob.targetRef, ob.payrollDate, USDFromCents(ob.amountCents), deadline)
		diags = append(diags, crossAccountTransitDiagnostic{
			Status:             status,
			Category:           cat,
			Kind:               ob.kind,
			LegDate:            ob.payrollDate,
			SettlementDeadline: deadline,
			DaysElapsed:        elapsed,
			FinancialImpact:    USDFromCents(ob.amountCents),
			TargetRef:          ob.targetRef,
			AffectedTargets:    []SourceTargetRef{ob.targetRef},
			SourceRecordID:     ob.sourceID,
			Summary:            summary,
		})
	}

	sortCrossAccountDiagnostics(diags)
	return diags, nil
}

func earliestCandidateDate(c CrossAccountMatchCandidate) string {
	earliest := ""
	consider := func(d string) {
		if d != "" && (earliest == "" || d < earliest) {
			earliest = d
		}
	}
	for _, leg := range c.BankLegs {
		consider(leg.Date)
	}
	consider(c.InvestmentFlowDate)
	consider(c.PayrollDate)
	return earliest
}

func sortCrossAccountCandidates(candidates []CrossAccountMatchCandidate) {
	slices.SortFunc(candidates, func(a, b CrossAccountMatchCandidate) int {
		if c := strings.Compare(earliestCandidateDate(a), earliestCandidateDate(b)); c != 0 {
			return c
		}
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		if c := strings.Compare(string(a.TargetRef), string(b.TargetRef)); c != 0 {
			return c
		}
		if c := strings.Compare(a.SuggestedLinkID, b.SuggestedLinkID); c != 0 {
			return c
		}
		if c := strings.Compare(a.InvestmentFlowID, b.InvestmentFlowID); c != 0 {
			return c
		}
		if c := strings.Compare(a.SourceRecordID, b.SourceRecordID); c != 0 {
			return c
		}
		if len(a.BankLegs) != len(b.BankLegs) {
			return cmp.Compare(len(a.BankLegs), len(b.BankLegs))
		}
		for i := range a.BankLegs {
			if c := strings.Compare(a.BankLegs[i].Destination, b.BankLegs[i].Destination); c != 0 {
				return c
			}
			if c := strings.Compare(a.BankLegs[i].FITID, b.BankLegs[i].FITID); c != 0 {
				return c
			}
			if c := strings.Compare(string(a.BankLegs[i].Revision), string(b.BankLegs[i].Revision)); c != 0 {
				return c
			}
		}
		return 0
	})
}

func sortCrossAccountDiagnostics(diags []crossAccountTransitDiagnostic) {
	slices.SortFunc(diags, func(a, b crossAccountTransitDiagnostic) int {
		if c := strings.Compare(a.LegDate, b.LegDate); c != 0 {
			return c
		}
		if c := strings.Compare(string(a.TargetRef), string(b.TargetRef)); c != 0 {
			return c
		}
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		if c := strings.Compare(a.Category, b.Category); c != 0 {
			return c
		}
		if c := strings.Compare(a.InvestmentFlowID, b.InvestmentFlowID); c != 0 {
			return c
		}
		if c := strings.Compare(a.SourceRecordID, b.SourceRecordID); c != 0 {
			return c
		}
		var aFit, bFit string
		if a.BankLeg != nil {
			aFit = a.BankLeg.Destination + "\x00" + a.BankLeg.FITID
		}
		if b.BankLeg != nil {
			bFit = b.BankLeg.Destination + "\x00" + b.BankLeg.FITID
		}
		if c := strings.Compare(aFit, bFit); c != 0 {
			return c
		}
		return cmp.Compare(a.FinancialImpact.Cents(), b.FinancialImpact.Cents())
	})
}

// applyCrossAccountMatchesTx evaluates cross-account and payroll matches inside
// the active write transaction and atomically persists all unambiguous bank
// transfer pairs and CrossAccountLinks, skipping ambiguous candidates and any
// bank legs belonging to closedMonths.
func applyCrossAccountMatchesTx(
	ctx context.Context,
	tx household.Writer,
	opts crossAccountMatchOptions,
	applyOpts crossAccountApplyOptions,
) (crossAccountApplyResult, error) {
	if err := ctx.Err(); err != nil {
		return crossAccountApplyResult{}, err
	}
	if tx == nil {
		return crossAccountApplyResult{}, contractjson.Invalid(errors.New("household writer is required"))
	}

	eval, err := evaluateCrossAccountMatchesTx(ctx, tx, opts)
	if err != nil {
		return crossAccountApplyResult{}, err
	}

	res := crossAccountApplyResult{
		BankTransfersPaired: make([]PairedBankTransfer, 0),
		CrossAccountMatches: make([]CrossAccountMatchCandidate, 0, len(eval.Candidates)),
		Evaluation:          eval,
	}

	skippedClosedSet := make(map[string]bool)
	bankPairInstructions := make([]BankTransferPairInstruction, 0)
	crossLinkCandidates := make([]CrossAccountMatchCandidate, 0)

	for _, cand := range eval.Candidates {
		if applyOpts.AllowCandidate != nil && !applyOpts.AllowCandidate(cand) {
			continue
		}
		res.CrossAccountMatches = append(res.CrossAccountMatches, cand)
		if cand.Status == CrossAccountMatchStatusAmbiguous {
			res.AmbiguousMatchCount++
			continue
		}
		if cand.Status != CrossAccountMatchStatusUnambiguous {
			continue
		}
		// Direct payroll retirement/HSA flows have no bank legs to mutate.
		if cand.Kind == CrossAccountMatchKindPayrollRetirementContribution || cand.Kind == CrossAccountMatchKindPayrollHSAContribution {
			continue
		}

		blockedByClosedMonth := false
		for _, leg := range cand.BankLegs {
			if len(leg.Date) >= 7 && applyOpts.ClosedMonths[leg.Date[:7]] {
				skippedClosedSet[leg.Date[:7]] = true
				blockedByClosedMonth = true
			}
		}
		if blockedByClosedMonth {
			continue
		}

		switch cand.Kind {
		case CrossAccountMatchKindBankTransfer, CrossAccountMatchKindCardPayment:
			if len(cand.BankLegs) != 2 {
				return crossAccountApplyResult{}, fmt.Errorf("internal error: intra-bank candidate %s has %d legs", cand.SuggestedLinkID, len(cand.BankLegs))
			}
			bankPairInstructions = append(bankPairInstructions, BankTransferPairInstruction{
				TransferID:  cand.SuggestedLinkID,
				CardPayment: cand.Kind == CrossAccountMatchKindCardPayment,
				Debit: BankTransferPairLegRef{
					Destination: cand.BankLegs[0].Destination,
					FITID:       cand.BankLegs[0].FITID,
					Revision:    cand.BankLegs[0].Revision,
				},
				Credit: BankTransferPairLegRef{
					Destination: cand.BankLegs[1].Destination,
					FITID:       cand.BankLegs[1].FITID,
					Revision:    cand.BankLegs[1].Revision,
				},
			})
		case CrossAccountMatchKindInvestmentContribution, CrossAccountMatchKindInvestmentWithdrawal, CrossAccountMatchKindPayrollNetDeposit:
			crossLinkCandidates = append(crossLinkCandidates, cand)
		}
	}

	if len(skippedClosedSet) > 0 {
		res.SkippedClosedMonths = make([]string, 0, len(skippedClosedSet))
		for m := range skippedClosedSet {
			res.SkippedClosedMonths = append(res.SkippedClosedMonths, m)
		}
		slices.Sort(res.SkippedClosedMonths)
	}

	if len(bankPairInstructions) > 0 {
		paired, err := pairBankTransfersTx(ctx, tx, PairBankTransfersRequest{Pairs: bankPairInstructions})
		if err != nil {
			return crossAccountApplyResult{}, err
		}
		res.BankTransfersPaired = append(res.BankTransfersPaired, paired.Transfers...)
		res.AppliedCount += paired.PairedCount
	}

	if len(crossLinkCandidates) > 0 {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return crossAccountApplyResult{}, err
		}
		postingsByRef := make(map[bankPostingRef]budget.BankPosting, len(plan.BankPostings))
		for _, p := range plan.BankPostings {
			if p.Deleted {
				continue
			}
			postingsByRef[bankPostingRef{p.Destination, p.FITID, Revision(p.Revision)}] = p
		}

		for _, cand := range crossLinkCandidates {
			var linkKind string
			switch cand.Kind {
			case CrossAccountMatchKindInvestmentContribution:
				linkKind = budget.CrossAccountLinkInvestmentContribution
			case CrossAccountMatchKindInvestmentWithdrawal:
				linkKind = budget.CrossAccountLinkInvestmentWithdrawal
			case CrossAccountMatchKindPayrollNetDeposit:
				linkKind = budget.CrossAccountLinkPayrollNetDeposit
			default:
				continue
			}

			for _, leg := range cand.BankLegs {
				ref := bankPostingRef{leg.Destination, leg.FITID, leg.Revision}
				posting, ok := postingsByRef[ref]
				if !ok {
					return crossAccountApplyResult{}, fmt.Errorf("%w: bank posting (%s, %s) at revision %s is no longer active", ErrRevisionConflict, leg.Destination, leg.FITID, leg.Revision)
				}
				principalCents := cand.Principal.Cents()
				feeCents := cand.Fee.Cents()
				if linkKind == budget.CrossAccountLinkPayrollNetDeposit {
					// Each leg of a single or split payroll net deposit carries its own exact posted cents.
					principalCents = posting.Cents
					feeCents = 0
				}
				posting.CrossAccountLink = &budget.CrossAccountLink{
					Kind:             linkKind,
					LinkID:           cand.SuggestedLinkID,
					TargetRef:        string(cand.TargetRef),
					InvestmentFlowID: cand.InvestmentFlowID,
					SourceRecordID:   cand.SourceRecordID,
					PrincipalCents:   principalCents,
					FeeCents:         feeCents,
				}
				posting.Allocations = nil
				posting.MerchantRuleID = ""
				posting.MerchantRuleRevision = ""

				if err := budget.SaveBankPosting(ctx, tx, posting); err != nil {
					return crossAccountApplyResult{}, err
				}
				res.BankPostingsLinkedCount++
			}
			res.CrossAccountLinkedCount++
			res.AppliedCount++
		}
	}

	return res, nil
}
