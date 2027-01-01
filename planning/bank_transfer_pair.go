package planning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	defaultBankTransferMatchMaxDayDelta = 5
	maxBankTransferMatchDayDelta        = 30

	bankTransferMatchKindUnmatchedPair     = "unmatched-pair"
	bankTransferMatchKindPendingCompletion = "pending-completion"

	bankTransferMatchStatusUnambiguous = "unambiguous"
	bankTransferMatchStatusAmbiguous   = "ambiguous"
)

// BankTransferMatchPreviewRequest filters candidate opposite-sign bank transfer
// and credit-card payment pairs across already-imported USD bank postings.
type BankTransferMatchPreviewRequest struct {
	// MaxDayDelta is the maximum absolute posting-date difference in days
	// between debit and credit legs. Defaults to 5 when nil; valid range 0..30.
	MaxDayDelta *int `json:"maxDayDelta,omitempty"`
	// Destinations optionally restricts candidates to pairs where at least one
	// leg belongs to one of these destinations.
	Destinations []string `json:"destinations,omitempty"`
	// StartDate and EndDate optionally bound both legs' posting dates (inclusive, YYYY-MM-DD).
	StartDate string `json:"startDate,omitempty"`
	EndDate   string `json:"endDate,omitempty"`
}

func (q *BankTransferMatchPreviewRequest) UnmarshalJSON(raw []byte) error {
	type wire BankTransferMatchPreviewRequest
	return contractjson.Object(raw, (*wire)(q))
}

// BankTransferCandidateLeg identifies one stored bank posting participating in a
// candidate transfer pair.
type BankTransferCandidateLeg struct {
	Destination    string   `json:"destination"`
	FITID          string   `json:"fitId"`
	Revision       Revision `json:"revision"`
	Date           string   `json:"date"`
	Payee          string   `json:"payee"`
	Amount         USD      `json:"amount"`
	CreditCard     bool     `json:"creditCard"`
	TransferID     string   `json:"transferId,omitempty"`
	MerchantRuleID string   `json:"merchantRuleId,omitempty"`
}

// BankTransferMatchCandidate is one deterministic debit/credit pair candidate
// returned by preview-bank-transfer-matches.
type BankTransferMatchCandidate struct {
	// MatchKind is "unmatched-pair" (both legs unclassified) or
	// "pending-completion" (one pending single-leg transfer + one unclassified leg).
	MatchKind string `json:"matchKind"`
	// Status is "unambiguous" (both legs appear in exactly one candidate) or
	// "ambiguous" (either leg appears in multiple candidates).
	Status              string                   `json:"status"`
	CardPayment         bool                     `json:"cardPayment"`
	DayDelta            int                      `json:"dayDelta"`
	Amount              USD                      `json:"amount"`
	SuggestedTransferID string                   `json:"suggestedTransferId"`
	Debit               BankTransferCandidateLeg `json:"debit"`
	Credit              BankTransferCandidateLeg `json:"credit"`
}

// BankTransferMatchPreviewResult summarizes candidate post-import transfer pairs.
type BankTransferMatchPreviewResult struct {
	MaxDayDelta      int                          `json:"maxDayDelta"`
	UnambiguousCount int                          `json:"unambiguousCount"`
	AmbiguousCount   int                          `json:"ambiguousCount"`
	Candidates       []BankTransferMatchCandidate `json:"candidates"`
}

// BankTransferPairLegRef identifies one stored bank posting and its expected revision
// for atomic post-import transfer pairing.
type BankTransferPairLegRef struct {
	Destination string   `json:"destination"`
	FITID       string   `json:"fitId"`
	Revision    Revision `json:"revision"`
}

func (r *BankTransferPairLegRef) UnmarshalJSON(raw []byte) error {
	type wire BankTransferPairLegRef
	return contractjson.Object(raw, (*wire)(r))
}

// BankTransferPairInstruction links one debit leg and one credit leg into a
// paired owned bank transfer or credit-card payment.
type BankTransferPairInstruction struct {
	TransferID  string                 `json:"transferId"`
	CardPayment bool                   `json:"cardPayment,omitempty"`
	Debit       BankTransferPairLegRef `json:"debit"`
	Credit      BankTransferPairLegRef `json:"credit"`
}

func (inst *BankTransferPairInstruction) UnmarshalJSON(raw []byte) error {
	type wire BankTransferPairInstruction
	return contractjson.Object(raw, (*wire)(inst))
}

// PairBankTransfersRequest submits one or more explicit transfer pairing
// instructions to apply atomically.
type PairBankTransfersRequest struct {
	Pairs        []BankTransferPairInstruction `json:"pairs"`
	StandingAuth *StandingAuthContext          `json:"standingAuth,omitempty"`
}

func (q *PairBankTransfersRequest) UnmarshalJSON(raw []byte) error {
	type wire PairBankTransfersRequest
	return contractjson.Object(raw, (*wire)(q))
}

// PairedBankTransfer reports the outcome and resulting revisions for one paired
// transfer instruction.
type PairedBankTransfer struct {
	TransferID     string       `json:"transferId"`
	CardPayment    bool         `json:"cardPayment"`
	AlreadyPaired  bool         `json:"alreadyPaired,omitempty"`
	DebitRevision  Revision     `json:"debitRevision"`
	CreditRevision Revision     `json:"creditRevision"`
	Transfer       BankTransfer `json:"transfer"`
}

// PairBankTransfersResult summarizes an atomic pair-bank-transfers write.
type PairBankTransfersResult struct {
	PairedCount int                  `json:"pairedCount"`
	Transfers   []PairedBankTransfer `json:"transfers"`
}

type bankPostingKey struct {
	destination string
	fitID       string
}

type bankPostingRef struct {
	destination string
	fitID       string
	revision    Revision
}

func validBankTransferLabel(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

func validateBankTransferMatchPreviewRequest(q BankTransferMatchPreviewRequest) (int, map[string]bool, error) {
	maxDayDelta := defaultBankTransferMatchMaxDayDelta
	if q.MaxDayDelta != nil {
		if *q.MaxDayDelta < 0 || *q.MaxDayDelta > maxBankTransferMatchDayDelta {
			return 0, nil, contractjson.At("maxDayDelta", fmt.Errorf("maxDayDelta must be between 0 and %d inclusive", maxBankTransferMatchDayDelta))
		}
		maxDayDelta = *q.MaxDayDelta
	}
	if q.StartDate != "" && !validBankDate(q.StartDate) {
		return 0, nil, contractjson.At("startDate", errors.New("supply YYYY-MM-DD"))
	}
	if q.EndDate != "" && !validBankDate(q.EndDate) {
		return 0, nil, contractjson.At("endDate", errors.New("supply YYYY-MM-DD"))
	}
	if q.StartDate != "" && q.EndDate != "" && q.StartDate > q.EndDate {
		return 0, nil, contractjson.At("endDate", errors.New("endDate must be on or after startDate"))
	}
	var destFilter map[string]bool
	if len(q.Destinations) > 0 {
		destFilter = make(map[string]bool, len(q.Destinations))
		for _, d := range q.Destinations {
			if !validBankTransferLabel(d) {
				return 0, nil, contractjson.At("destinations", errors.New("supply non-empty destinations without surrounding whitespace or control characters"))
			}
			destFilter[d] = true
		}
	}
	return maxDayDelta, destFilter, nil
}

func bankPostingExcludedFromTransferPairing(p budget.BankPosting) string {
	if p.Deleted || p.Cents == 0 {
		return "deleted or zero-amount posting cannot be paired as a transfer"
	}
	if p.LastCorrectionID != "" {
		return "corrected bank postings cannot be paired as transfers"
	}
	if p.LoanPayment != nil {
		return "loan payment postings cannot be paired as transfers"
	}
	if p.CrossAccountLink != nil {
		return "cross-account linked postings cannot be paired as transfers"
	}
	if p.NativeTransferID != "" {
		return "native-currency linked transfers cannot be paired with pair-bank-transfers"
	}
	if p.Schedule != "" {
		return "schedule-matched postings cannot be paired as transfers"
	}
	if len(p.Allocations) > 0 && p.MerchantRuleID == "" {
		return "manually attributed postings cannot be paired as transfers"
	}
	return ""
}

func bankDateDayDelta(a, b string) (int, bool) {
	da, err := time.Parse(time.DateOnly, a)
	if err != nil {
		return 0, false
	}
	db, err := time.Parse(time.DateOnly, b)
	if err != nil {
		return 0, false
	}
	diff := int(db.Sub(da) / (24 * time.Hour))
	if diff < 0 {
		diff = -diff
	}
	return diff, true
}

func candidateLegFromPosting(p budget.BankPosting) BankTransferCandidateLeg {
	return BankTransferCandidateLeg{
		Destination:    p.Destination,
		FITID:          p.FITID,
		Revision:       Revision(p.Revision),
		Date:           p.Date,
		Payee:          p.Name,
		Amount:         USDFromCents(p.Cents),
		CreditCard:     p.CreditCard,
		TransferID:     p.TransferID,
		MerchantRuleID: p.MerchantRuleID,
	}
}

func suggestedUnmatchedTransferID(debit, credit budget.BankPosting, used map[string]bool) string {
	sum := sha256.Sum256([]byte(debit.Destination + "\x00" + debit.FITID + "\x00" + credit.Destination + "\x00" + credit.FITID))
	base := "pair-" + debit.Date + "-" + hex.EncodeToString(sum[:4])
	if !used[base] {
		return base
	}
	for suffix := 2; ; suffix++ {
		candidate := fmt.Sprintf("%s-%d", base, suffix)
		if !used[candidate] {
			return candidate
		}
	}
}

func buildPairedBankTransfer(debit, credit budget.BankPosting) BankTransfer {
	debitLeg := BankTransferLeg{FITID: debit.FITID, Date: debit.Date, Change: USDFromCents(debit.Cents)}
	if debit.CloseDate != "" {
		debitLeg.StatementClose = &DatedCash{Date: debit.CloseDate, Amount: USDFromCents(debit.CloseCents)}
	}
	creditLeg := BankTransferLeg{FITID: credit.FITID, Date: credit.Date, Change: USDFromCents(credit.Cents)}
	if credit.CloseDate != "" {
		creditLeg.StatementClose = &DatedCash{Date: credit.CloseDate, Amount: USDFromCents(credit.CloseCents)}
	}
	return BankTransfer{
		ID:     debit.TransferID,
		Status: "paired",
		From:   debit.Destination,
		To:     credit.Destination,
		Debit:  &debitLeg,
		Credit: &creditLeg,
	}
}

func previewBankTransferMatchesFromPlan(
	plan budget.Plan,
	maxDayDelta int,
	destFilter map[string]bool,
	startDate, endDate string,
) BankTransferMatchPreviewResult {
	usedTransferIDs := make(map[string]bool)
	transfersByID := make(map[string][]budget.BankPosting)
	refCounts := make(map[bankPostingRef]int, len(plan.BankPostings))
	for _, p := range plan.BankPostings {
		if p.TransferID != "" {
			usedTransferIDs[p.TransferID] = true
			if !p.Deleted {
				transfersByID[p.TransferID] = append(transfersByID[p.TransferID], p)
			}
		}
		if !p.Deleted {
			refCounts[bankPostingRef{p.Destination, p.FITID, Revision(p.Revision)}]++
		}
	}

	var debits []budget.BankPosting
	var credits []budget.BankPosting
	for _, p := range plan.BankPostings {
		if bankPostingExcludedFromTransferPairing(p) != "" {
			continue
		}
		if !validBankTransferLabel(p.Destination) || p.FITID == "" || p.Revision == "" {
			continue
		}
		if refCounts[bankPostingRef{p.Destination, p.FITID, Revision(p.Revision)}] != 1 {
			continue
		}
		if p.TransferID != "" {
			if len(transfersByID[p.TransferID]) >= 2 {
				continue
			}
			if !validBankTransferLabel(p.TransferID) || !validBankTransferLabel(p.Counterparty) {
				continue
			}
		}
		if p.Cents < 0 {
			if p.CreditCard {
				continue
			}
			debits = append(debits, p)
		} else if p.Cents > 0 {
			credits = append(credits, p)
		}
	}

	candidates := make([]BankTransferMatchCandidate, 0)
	for _, d := range debits {
		for _, c := range credits {
			if d.Cents != -c.Cents {
				continue
			}
			if strings.EqualFold(d.Destination, c.Destination) {
				continue
			}
			if d.CreditCard && c.CreditCard {
				continue
			}
			dayDelta, ok := bankDateDayDelta(d.Date, c.Date)
			if !ok || dayDelta > maxDayDelta {
				continue
			}
			if len(destFilter) > 0 && !destFilter[d.Destination] && !destFilter[c.Destination] {
				continue
			}
			if startDate != "" && (d.Date < startDate || c.Date < startDate) {
				continue
			}
			if endDate != "" && (d.Date > endDate || c.Date > endDate) {
				continue
			}

			cardPayment := c.CreditCard
			var matchKind, suggestedID string
			switch {
			case d.TransferID == "" && c.TransferID == "":
				matchKind = bankTransferMatchKindUnmatchedPair
				suggestedID = suggestedUnmatchedTransferID(d, c, usedTransferIDs)
			case d.TransferID != "" && c.TransferID == "":
				if d.Counterparty != c.Destination || d.CardPayment != cardPayment {
					continue
				}
				matchKind = bankTransferMatchKindPendingCompletion
				suggestedID = d.TransferID
			case d.TransferID == "" && c.TransferID != "":
				if c.Counterparty != d.Destination || c.CardPayment != cardPayment {
					continue
				}
				matchKind = bankTransferMatchKindPendingCompletion
				suggestedID = c.TransferID
			default:
				continue
			}

			candidates = append(candidates, BankTransferMatchCandidate{
				MatchKind:           matchKind,
				CardPayment:         cardPayment,
				DayDelta:            dayDelta,
				Amount:              USDFromCents(c.Cents),
				SuggestedTransferID: suggestedID,
				Debit:               candidateLegFromPosting(d),
				Credit:              candidateLegFromPosting(c),
			})
		}
	}

	legCounts := make(map[bankPostingRef]int, len(candidates)*2)
	for _, cand := range candidates {
		legCounts[bankPostingRef{cand.Debit.Destination, cand.Debit.FITID, cand.Debit.Revision}]++
		legCounts[bankPostingRef{cand.Credit.Destination, cand.Credit.FITID, cand.Credit.Revision}]++
	}

	res := BankTransferMatchPreviewResult{
		MaxDayDelta: maxDayDelta,
		Candidates:  candidates,
	}
	for i := range res.Candidates {
		dk := bankPostingRef{res.Candidates[i].Debit.Destination, res.Candidates[i].Debit.FITID, res.Candidates[i].Debit.Revision}
		ck := bankPostingRef{res.Candidates[i].Credit.Destination, res.Candidates[i].Credit.FITID, res.Candidates[i].Credit.Revision}
		if legCounts[dk] == 1 && legCounts[ck] == 1 {
			res.Candidates[i].Status = bankTransferMatchStatusUnambiguous
			res.UnambiguousCount++
		} else {
			res.Candidates[i].Status = bankTransferMatchStatusAmbiguous
			res.AmbiguousCount++
		}
	}

	slices.SortFunc(res.Candidates, func(a, b BankTransferMatchCandidate) int {
		if c := strings.Compare(a.Debit.Date, b.Debit.Date); c != 0 {
			return c
		}
		if c := strings.Compare(a.Credit.Date, b.Credit.Date); c != 0 {
			return c
		}
		if a.DayDelta != b.DayDelta {
			if a.DayDelta < b.DayDelta {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.Debit.Destination, b.Debit.Destination); c != 0 {
			return c
		}
		if c := strings.Compare(a.Debit.FITID, b.Debit.FITID); c != 0 {
			return c
		}
		if c := strings.Compare(a.Credit.Destination, b.Credit.Destination); c != 0 {
			return c
		}
		if c := strings.Compare(a.Credit.FITID, b.Credit.FITID); c != 0 {
			return c
		}
		if c := strings.Compare(string(a.Debit.Revision), string(b.Debit.Revision)); c != 0 {
			return c
		}
		return strings.Compare(string(a.Credit.Revision), string(b.Credit.Revision))
	})
	return res
}

// PreviewBankTransferMatches detects candidate opposite-sign bank transfer and
// credit-card payment pairs across already-imported USD bank postings without
// modifying the household.
func (h *Household) PreviewBankTransferMatches(ctx context.Context, q BankTransferMatchPreviewRequest) (BankTransferMatchPreviewResult, error) {
	maxDayDelta, destFilter, err := validateBankTransferMatchPreviewRequest(q)
	if err != nil {
		return BankTransferMatchPreviewResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (BankTransferMatchPreviewResult, error) {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return BankTransferMatchPreviewResult{}, err
		}
		return previewBankTransferMatchesFromPlan(plan, maxDayDelta, destFilter, q.StartDate, q.EndDate), nil
	})
}

func validatePairBankTransfersRequest(q PairBankTransfersRequest) error {
	if len(q.Pairs) == 0 {
		return contractjson.At("pairs", errors.New("supply at least one transfer pair"))
	}
	seenLegs := make(map[bankPostingKey]bool, len(q.Pairs)*2)
	seenTransferIDs := make(map[string]bool, len(q.Pairs))
	for i, inst := range q.Pairs {
		idx := strconv.Itoa(i)
		if !validBankTransferLabel(inst.TransferID) {
			return contractjson.At("pairs", contractjson.At(idx, contractjson.At("transferId", errors.New("supply a non-empty transferId without surrounding whitespace or control characters"))))
		}
		if seenTransferIDs[inst.TransferID] {
			return contractjson.At("pairs", contractjson.At(idx, contractjson.At("transferId", fmt.Errorf("duplicate transferId %q in request", inst.TransferID))))
		}
		seenTransferIDs[inst.TransferID] = true

		if !validBankTransferLabel(inst.Debit.Destination) {
			return contractjson.At("pairs", contractjson.At(idx, contractjson.At("debit", contractjson.At("destination", errors.New("supply a non-empty destination without surrounding whitespace or control characters")))))
		}
		if inst.Debit.FITID == "" {
			return contractjson.At("pairs", contractjson.At(idx, contractjson.At("debit", contractjson.At("fitId", errors.New("supply the debit posting fitId")))))
		}
		if inst.Debit.Revision == "" {
			return contractjson.At("pairs", contractjson.At(idx, contractjson.At("debit", contractjson.At("revision", errors.New("supply the debit posting revision")))))
		}

		if !validBankTransferLabel(inst.Credit.Destination) {
			return contractjson.At("pairs", contractjson.At(idx, contractjson.At("credit", contractjson.At("destination", errors.New("supply a non-empty destination without surrounding whitespace or control characters")))))
		}
		if inst.Credit.FITID == "" {
			return contractjson.At("pairs", contractjson.At(idx, contractjson.At("credit", contractjson.At("fitId", errors.New("supply the credit posting fitId")))))
		}
		if inst.Credit.Revision == "" {
			return contractjson.At("pairs", contractjson.At(idx, contractjson.At("credit", contractjson.At("revision", errors.New("supply the credit posting revision")))))
		}

		if strings.EqualFold(inst.Debit.Destination, inst.Credit.Destination) {
			return contractjson.At("pairs", contractjson.At(idx, errors.New("debit and credit legs must belong to distinct destinations")))
		}

		dk := bankPostingKey{inst.Debit.Destination, inst.Debit.FITID}
		if seenLegs[dk] {
			return contractjson.At("pairs", contractjson.At(idx, contractjson.At("debit", fmt.Errorf("duplicate posting (%s, %s) in request", inst.Debit.Destination, inst.Debit.FITID))))
		}
		seenLegs[dk] = true

		ck := bankPostingKey{inst.Credit.Destination, inst.Credit.FITID}
		if seenLegs[ck] {
			return contractjson.At("pairs", contractjson.At(idx, contractjson.At("credit", fmt.Errorf("duplicate posting (%s, %s) in request", inst.Credit.Destination, inst.Credit.FITID))))
		}
		seenLegs[ck] = true
	}
	return nil
}

func resolveActiveBankPosting(active map[bankPostingKey][]budget.BankPosting, ref BankTransferPairLegRef, role string) (budget.BankPosting, error) {
	rows := active[bankPostingKey{ref.Destination, ref.FITID}]
	if len(rows) == 0 {
		return budget.BankPosting{}, fmt.Errorf("%w: %s posting (%s, %s)", household.ErrNotFound, role, ref.Destination, ref.FITID)
	}
	var matched []budget.BankPosting
	for _, p := range rows {
		if Revision(p.Revision) == ref.Revision {
			matched = append(matched, p)
		}
	}
	if len(matched) == 0 {
		if len(rows) == 1 {
			return budget.BankPosting{}, fmt.Errorf("%w: %s posting (%s, %s) is at revision %s", ErrRevisionConflict, role, ref.Destination, ref.FITID, rows[0].Revision)
		}
		return budget.BankPosting{}, fmt.Errorf("%w: %s posting (%s, %s) revision %s does not match any active posting", ErrRevisionConflict, role, ref.Destination, ref.FITID, ref.Revision)
	}
	if len(matched) > 1 {
		return budget.BankPosting{}, contractjson.Invalid(fmt.Errorf("%s posting (%s, %s) at revision %s is ambiguous across multiple active postings", role, ref.Destination, ref.FITID, ref.Revision))
	}
	return matched[0], nil
}

// PairBankTransfers atomically links one or more pairs of already-imported bank
// postings into owned transfers or credit-card payments. Any validation error or
// revision mismatch aborts the transaction with zero partial writes.
func (h *Household) PairBankTransfers(ctx context.Context, q PairBankTransfersRequest) (PairBankTransfersResult, error) {
	usingStandingAuth, evalNow, err := prepareStandingAuthOp(h, q.StandingAuth)
	if err != nil {
		return PairBankTransfersResult{}, err
	}
	if err := validatePairBankTransfersRequest(q); err != nil {
		return PairBankTransfersResult{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (PairBankTransfersResult, error) {
		var (
			clock            resolvedStandingAuthClock
			preDigest        string
			maxPairedLegDate string
			bsAsOf           string
			preBS            MonthlyCloseBalanceSheet
		)
		if usingStandingAuth {
			clock, err = resolveStandingAuthClockTx(tx, evalNow)
			if err != nil {
				return PairBankTransfersResult{}, err
			}
			preState, stateErr := stateSummaryTx(tx)
			if stateErr != nil {
				return PairBankTransfersResult{}, stateErr
			}
			preDigest = preState.Digest
			plan, planErr := budget.Records(ctx, tx)
			if planErr != nil {
				return PairBankTransfersResult{}, planErr
			}
			active := make(map[bankPostingKey][]budget.BankPosting, len(plan.BankPostings))
			for _, p := range plan.BankPostings {
				if !p.Deleted {
					k := bankPostingKey{p.Destination, p.FITID}
					active[k] = append(active[k], p)
				}
			}
			for _, inst := range q.Pairs {
				if d, dErr := resolveActiveBankPosting(active, inst.Debit, "debit"); dErr == nil {
					maxPairedLegDate = maxISOString(maxPairedLegDate, d.Date)
				}
				if c, cErr := resolveActiveBankPosting(active, inst.Credit, "credit"); cErr == nil {
					maxPairedLegDate = maxISOString(maxPairedLegDate, c.Date)
				}
			}
			bsAsOf = maxISOString(clock.AuthEvalDate, maxPairedLegDate)
			preBS, err = householdBalanceSheetAsOfTx(ctx, tx, bsAsOf, nil)
			if err != nil {
				return PairBankTransfersResult{}, err
			}
		}

		res, err := pairBankTransfersTx(ctx, tx, q)
		if err != nil {
			return PairBankTransfersResult{}, err
		}

		if usingStandingAuth {
			postBS, bsErr := householdBalanceSheetAsOfTx(ctx, tx, bsAsOf, nil)
			if bsErr != nil {
				return PairBankTransfersResult{}, bsErr
			}
			bsDelta := computeGrossBalanceSheetDelta(preBS, postBS)

			var legResidualAcc absCentsAccumulator
			var acctRefs []SourceTargetRef
			var newlyPairedRefs []SourceTargetRef
			targets := make([]string, 0, len(res.Transfers))
			idemParts := make([]string, 0, len(res.Transfers))
			for _, tr := range res.Transfers {
				targets = append(targets, "transfer:"+tr.TransferID)
				idemParts = append(idemParts, tr.TransferID)
				if tr.Transfer.Debit != nil {
					maxPairedLegDate = maxISOString(maxPairedLegDate, tr.Transfer.Debit.Date)
				}
				if tr.Transfer.Credit != nil {
					maxPairedLegDate = maxISOString(maxPairedLegDate, tr.Transfer.Credit.Date)
				}
				if !tr.AlreadyPaired && tr.Transfer.Debit != nil && tr.Transfer.Credit != nil {
					legResidualAcc.addCents(tr.Transfer.Debit.Change.Cents() + tr.Transfer.Credit.Change.Cents())
				}
				if tr.Transfer.From != "" {
					if ref, rErr := resolveBankDestinationTargetRefTx(tx, tr.Transfer.From, false); rErr == nil && !ref.IsEmpty() {
						acctRefs = append(acctRefs, ref)
						if !tr.AlreadyPaired {
							newlyPairedRefs = append(newlyPairedRefs, ref)
						}
					}
				}
				if tr.Transfer.To != "" {
					if ref, rErr := resolveBankDestinationTargetRefTx(tx, tr.Transfer.To, tr.CardPayment); rErr == nil && !ref.IsEmpty() {
						acctRefs = append(acctRefs, ref)
						if !tr.AlreadyPaired {
							newlyPairedRefs = append(newlyPairedRefs, ref)
						}
					}
				}
			}
			acctRefs = uniqueSortedSourceTargetRefs(acctRefs)
			newlyPairedRefs = uniqueSortedSourceTargetRefs(newlyPairedRefs)
			impact := maxStandingAuthImpact(bsDelta, legResidualAcc.balance())
			if len(newlyPairedRefs) > 0 && affectedAccountsHaveUnknownBalance(preBS, postBS, newlyPairedRefs) {
				impact = Balance{}
			}
			idemKey := q.StandingAuth.IdempotencyKey
			if idemKey == "" {
				idemKey = standingAuthDefaultIdemKey("pair-bank-transfers", preDigest, idemParts...)
			}
			evalRes, evalErr := evaluateStandingAuthForOpTx(tx, h.standingAuthScope, &clock, standingAuthOpEvalParams{
				StandingAuth:              q.StandingAuth,
				OperationClass:            StandingAuthClassTransferPairing,
				OperationName:             "pair-bank-transfers",
				DomainAsOf:                maxPairedLegDate,
				Domains:                   []string{"bank"},
				Accounts:                  acctRefs,
				Impact:                    &impact,
				IdempotencyKey:            idemKey,
				PreMutationSnapshotDigest: preDigest,
			})
			if evalErr != nil {
				return PairBankTransfersResult{}, evalErr
			}
			impactVal, _ := evalRes.SingleOpImpact.Value()
			if _, useErr := recordStandingAuthUsageIdempotentTx(
				tx,
				clock,
				evalRes,
				h.standingAuthScope.ActorID,
				StandingAuthClassTransferPairing,
				"pair-bank-transfers",
				idemKey,
				impactVal,
				targets,
				"",
				"",
				"",
			); useErr != nil {
				return PairBankTransfersResult{}, useErr
			}
		}

		return res, nil
	})
}

func pairBankTransfersTx(ctx context.Context, tx household.Writer, q PairBankTransfersRequest) (PairBankTransfersResult, error) {
	if err := validatePairBankTransfersRequest(q); err != nil {
		return PairBankTransfersResult{}, err
	}
	plan, err := budget.Records(ctx, tx)
	if err != nil {
		return PairBankTransfersResult{}, err
	}

	active := make(map[bankPostingKey][]budget.BankPosting, len(plan.BankPostings))
	usedTransferIDs := make(map[string]bool)
	transfersByID := make(map[string][]budget.BankPosting)
	for _, p := range plan.BankPostings {
		if p.TransferID != "" {
			usedTransferIDs[p.TransferID] = true
			if !p.Deleted {
				transfersByID[p.TransferID] = append(transfersByID[p.TransferID], p)
			}
		}
		if !p.Deleted {
			k := bankPostingKey{p.Destination, p.FITID}
			active[k] = append(active[k], p)
		}
	}

	res := PairBankTransfersResult{
		Transfers: make([]PairedBankTransfer, 0, len(q.Pairs)),
	}

	for i, inst := range q.Pairs {
		idx := strconv.Itoa(i)
		debit, err := resolveActiveBankPosting(active, inst.Debit, "debit")
		if err != nil {
			return PairBankTransfersResult{}, err
		}
		credit, err := resolveActiveBankPosting(active, inst.Credit, "credit")
		if err != nil {
			return PairBankTransfersResult{}, err
		}

		if debit.Cents >= 0 || credit.Cents <= 0 || debit.Cents != -credit.Cents {
			return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, errors.New("debit must be negative, credit must be positive, and amounts must be exact opposites")))
		}
		if debit.CreditCard {
			return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, contractjson.At("debit", errors.New("a credit-card posting cannot be the debit leg of a transfer"))))
		}
		if inst.CardPayment != credit.CreditCard {
			return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, contractjson.At("cardPayment", errors.New("cardPayment must be true if and only if the credit leg is a credit-card account"))))
		}

		if reason := bankPostingExcludedFromTransferPairing(debit); reason != "" {
			return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, contractjson.At("debit", errors.New(reason))))
		}
		if reason := bankPostingExcludedFromTransferPairing(credit); reason != "" {
			return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, contractjson.At("credit", errors.New(reason))))
		}

		// Idempotent retry when already paired together identically.
		if debit.TransferID != "" &&
			debit.TransferID == credit.TransferID &&
			debit.TransferID == inst.TransferID &&
			debit.Counterparty == credit.Destination &&
			credit.Counterparty == debit.Destination &&
			debit.CardPayment == inst.CardPayment &&
			credit.CardPayment == inst.CardPayment &&
			len(transfersByID[inst.TransferID]) == 2 {
			res.Transfers = append(res.Transfers, PairedBankTransfer{
				TransferID:     inst.TransferID,
				CardPayment:    inst.CardPayment,
				AlreadyPaired:  true,
				DebitRevision:  Revision(debit.Revision),
				CreditRevision: Revision(credit.Revision),
				Transfer:       buildPairedBankTransfer(debit, credit),
			})
			continue
		}

		switch {
		case debit.TransferID == "" && credit.TransferID == "":
			if usedTransferIDs[inst.TransferID] {
				return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, contractjson.At("transferId", fmt.Errorf("transferId %q is already used by another posting", inst.TransferID))))
			}
			debit.TransferID = inst.TransferID
			debit.Counterparty = credit.Destination
			debit.CardPayment = inst.CardPayment
			debit.Allocations = nil
			debit.MerchantRuleID = ""
			debit.MerchantRuleRevision = ""

			credit.TransferID = inst.TransferID
			credit.Counterparty = debit.Destination
			credit.CardPayment = inst.CardPayment
			credit.Allocations = nil
			credit.MerchantRuleID = ""
			credit.MerchantRuleRevision = ""

			newDebitRev, err := budget.SaveBankPostingRevision(ctx, tx, debit, debit.Revision)
			if err != nil {
				return PairBankTransfersResult{}, err
			}
			newCreditRev, err := budget.SaveBankPostingRevision(ctx, tx, credit, credit.Revision)
			if err != nil {
				return PairBankTransfersResult{}, err
			}
			debit.Revision = newDebitRev
			credit.Revision = newCreditRev
			usedTransferIDs[inst.TransferID] = true
			transfersByID[inst.TransferID] = []budget.BankPosting{debit, credit}
			res.PairedCount++

		case debit.TransferID != "" && credit.TransferID == "":
			if len(transfersByID[debit.TransferID]) != 1 {
				return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, contractjson.At("debit", errors.New("debit posting is already part of a paired transfer"))))
			}
			if inst.TransferID != debit.TransferID {
				return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, contractjson.At("transferId", fmt.Errorf("transferId must match pending leg transferId %q", debit.TransferID))))
			}
			if debit.Counterparty != credit.Destination {
				return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, contractjson.At("credit", fmt.Errorf("pending leg expects counterparty %q, got %q", debit.Counterparty, credit.Destination))))
			}
			if debit.CardPayment != inst.CardPayment {
				return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, contractjson.At("cardPayment", errors.New("cardPayment must match pending leg"))))
			}
			credit.TransferID = inst.TransferID
			credit.Counterparty = debit.Destination
			credit.CardPayment = inst.CardPayment
			credit.Allocations = nil
			credit.MerchantRuleID = ""
			credit.MerchantRuleRevision = ""

			newCreditRev, err := budget.SaveBankPostingRevision(ctx, tx, credit, credit.Revision)
			if err != nil {
				return PairBankTransfersResult{}, err
			}
			credit.Revision = newCreditRev
			transfersByID[inst.TransferID] = append(transfersByID[inst.TransferID], credit)
			res.PairedCount++

		case debit.TransferID == "" && credit.TransferID != "":
			if len(transfersByID[credit.TransferID]) != 1 {
				return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, contractjson.At("credit", errors.New("credit posting is already part of a paired transfer"))))
			}
			if inst.TransferID != credit.TransferID {
				return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, contractjson.At("transferId", fmt.Errorf("transferId must match pending leg transferId %q", credit.TransferID))))
			}
			if credit.Counterparty != debit.Destination {
				return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, contractjson.At("debit", fmt.Errorf("pending leg expects counterparty %q, got %q", credit.Counterparty, debit.Destination))))
			}
			if credit.CardPayment != inst.CardPayment {
				return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, contractjson.At("cardPayment", errors.New("cardPayment must match pending leg"))))
			}
			debit.TransferID = inst.TransferID
			debit.Counterparty = credit.Destination
			debit.CardPayment = inst.CardPayment
			debit.Allocations = nil
			debit.MerchantRuleID = ""
			debit.MerchantRuleRevision = ""

			newDebitRev, err := budget.SaveBankPostingRevision(ctx, tx, debit, debit.Revision)
			if err != nil {
				return PairBankTransfersResult{}, err
			}
			debit.Revision = newDebitRev
			transfersByID[inst.TransferID] = append(transfersByID[inst.TransferID], debit)
			res.PairedCount++

		default:
			return PairBankTransfersResult{}, contractjson.At("pairs", contractjson.At(idx, errors.New("legs have incompatible existing transfer assignments")))
		}

		res.Transfers = append(res.Transfers, PairedBankTransfer{
			TransferID:     inst.TransferID,
			CardPayment:    inst.CardPayment,
			DebitRevision:  Revision(debit.Revision),
			CreditRevision: Revision(credit.Revision),
			Transfer:       buildPairedBankTransfer(debit, credit),
		})
	}

	return res, nil
}
