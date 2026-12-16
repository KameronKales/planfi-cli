package planning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

type EnvelopeFundingRequest struct {
	Date              string              `json:"date"`
	Priorities        []string            `json:"priorities,omitempty"`
	ShortfallPolicy   string              `json:"shortfallPolicy,omitempty"`
	ExpectedRevisions map[string]Revision `json:"expectedRevisions,omitempty"`
}

type ApplyEnvelopeFundingRequest struct {
	Date              string              `json:"date"`
	BatchID           string              `json:"batchId,omitempty"`
	Priorities        []string            `json:"priorities,omitempty"`
	ShortfallPolicy   string              `json:"shortfallPolicy,omitempty"`
	ExpectedRevisions map[string]Revision `json:"expectedRevisions,omitempty"`
}

type EnvelopeFundingItem struct {
	Category       string   `json:"category"`
	TargetRevision Revision `json:"targetRevision"`
	Target         USD      `json:"target"`
	CurrentBalance USD      `json:"currentBalance"`
	FundedForMonth USD      `json:"fundedForMonth"`
	Required       USD      `json:"required"`
	Proposed       USD      `json:"proposed"`
	Shortfall      USD      `json:"shortfall"`
	Status         string   `json:"status"`
}

type EnvelopeFundingResult struct {
	Date               string                `json:"date"`
	Month              string                `json:"month"`
	ShortfallPolicy    string                `json:"shortfallPolicy"`
	AvailableBefore    USD                   `json:"availableBefore"`
	AvailableAfter     USD                   `json:"availableAfter"`
	CardPaymentReserve USD                   `json:"cardPaymentReserve"`
	TargetRevisions    map[string]Revision   `json:"targetRevisions"`
	Items              []EnvelopeFundingItem `json:"items"`
	TotalTarget        USD                   `json:"totalTarget"`
	TotalRequired      USD                   `json:"totalRequired"`
	TotalProposed      USD                   `json:"totalProposed"`
	TotalShortfall     USD                   `json:"totalShortfall"`
}

type ApplyEnvelopeFundingResult struct {
	EnvelopeFundingResult
	BatchID      string         `json:"batchId"`
	TotalApplied USD            `json:"totalApplied"`
	Moves        []CategoryMove `json:"moves"`
	Envelopes    EnvelopeReport `json:"envelopes"`
}

// PreviewEnvelopeFunding computes the exact-cent envelope funding allocations
// for all saved USD spending targets in q.Date's month without modifying the household.
func (h *Household) PreviewEnvelopeFunding(ctx context.Context, q EnvelopeFundingRequest) (EnvelopeFundingResult, error) {
	policy, err := validateEnvelopeFundingInputs(q.Date, q.ShortfallPolicy, q.ExpectedRevisions)
	if err != nil {
		return EnvelopeFundingResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (EnvelopeFundingResult, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return EnvelopeFundingResult{}, err
		}
		res, _, err := computeEnvelopeFunding(ctx, p, q, policy)
		return res, err
	})
}

// ApplyEnvelopeFunding atomically funds underfunded category envelopes from
// unassigned cash according to saved USD spending targets for q.Date's month.
func (h *Household) ApplyEnvelopeFunding(ctx context.Context, q ApplyEnvelopeFundingRequest) (ApplyEnvelopeFundingResult, error) {
	var empty ApplyEnvelopeFundingResult
	policy, err := validateEnvelopeFundingInputs(q.Date, q.ShortfallPolicy, q.ExpectedRevisions)
	if err != nil {
		return empty, err
	}
	batchID := q.BatchID
	if batchID == "" {
		batchID = "fund-" + q.Date
	}
	if !budget.ValidEnvelopeID(batchID) {
		return empty, contractjson.At("batchId", errors.New("supply a lowercase envelope ID"))
	}
	req := EnvelopeFundingRequest{
		Date:              q.Date,
		Priorities:        q.Priorities,
		ShortfallPolicy:   q.ShortfallPolicy,
		ExpectedRevisions: q.ExpectedRevisions,
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (ApplyEnvelopeFundingResult, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		preview, report, err := computeEnvelopeFunding(ctx, p, req, policy)
		if err != nil {
			return empty, err
		}
		if policy == "fail" && preview.TotalShortfall.Cents() > 0 {
			return empty, contractjson.At("shortfallPolicy", fmt.Errorf("insufficient assignable cash to fund all targets (shortfall %s)", preview.TotalShortfall.String()))
		}

		existingByID := make(map[string]budget.EnvelopeMove, len(p.EnvelopeMoves))
		for _, m := range p.EnvelopeMoves {
			existingByID[m.ID] = m
		}

		planned := make([]budget.EnvelopeMove, 0, len(preview.Items))
		for _, item := range preview.Items {
			if item.Proposed.Cents() <= 0 {
				continue
			}
			move := budget.EnvelopeMove{
				ID:    envelopeFundingMoveID(batchID, item.Category),
				Date:  q.Date,
				From:  "",
				To:    item.Category,
				Cents: item.Proposed.Cents(),
			}
			if existing, ok := existingByID[move.ID]; ok {
				if existing != move {
					return empty, fmt.Errorf("a different move already uses %q: %w", move.ID, ErrRevisionConflict)
				}
				continue
			}
			planned = append(planned, move)
		}

		moves := make([]CategoryMove, 0, len(planned))
		var totalApplied USD
		for _, move := range planned {
			if err := budget.SaveEnvelopeMove(ctx, tx, move); err != nil {
				return empty, err
			}
			p.EnvelopeMoves = append(p.EnvelopeMoves, move)
			amt := USDFromCents(move.Cents)
			totalApplied, err = addMoney(totalApplied, amt)
			if err != nil {
				return empty, err
			}
			moves = append(moves, CategoryMove{
				ID:     move.ID,
				Date:   move.Date,
				From:   move.From,
				To:     move.To,
				Amount: amt,
			})
		}

		finalReport := report
		if len(planned) > 0 {
			finalReport, err = envelopeReport(ctx, p, q.Date)
			if err != nil {
				return empty, err
			}
		}

		return ApplyEnvelopeFundingResult{
			EnvelopeFundingResult: preview,
			BatchID:               batchID,
			TotalApplied:          totalApplied,
			Moves:                 moves,
			Envelopes:             finalReport,
		}, nil
	})
}

func validateEnvelopeFundingInputs(date, policy string, expectedRevisions map[string]Revision) (string, error) {
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return "", contractjson.At("date", errors.New("supply YYYY-MM-DD"))
	}
	switch policy {
	case "", "priority":
		policy = "priority"
	case "fail":
	default:
		return "", contractjson.At("shortfallPolicy", errors.New("shortfallPolicy must be \"priority\" or \"fail\""))
	}
	if len(expectedRevisions) > 0 {
		keys := make([]string, 0, len(expectedRevisions))
		for cat := range expectedRevisions {
			keys = append(keys, cat)
		}
		slices.Sort(keys)
		for _, cat := range keys {
			if !budget.ValidEnvelopeID(cat) {
				return "", contractjson.At("expectedRevisions", contractjson.At(cat, errors.New("supply a lowercase category ID")))
			}
			if strings.TrimSpace(expectedRevisions[cat].String()) == "" {
				return "", contractjson.At("expectedRevisions", contractjson.At(cat, errors.New("supply a non-empty expected target revision")))
			}
		}
	}
	return policy, nil
}

func computeEnvelopeFunding(ctx context.Context, p budget.Plan, q EnvelopeFundingRequest, policy string) (EnvelopeFundingResult, EnvelopeReport, error) {
	var empty EnvelopeFundingResult
	var emptyReport EnvelopeReport
	if p.Balance == nil || q.Date < p.Balance.Date {
		return empty, emptyReport, contractjson.At("date", errors.New("record opening cash on or before this date"))
	}
	month := q.Date[:7]
	window, err := calendarFor(ctx, p, p.Balance.Date[:7], month, USD{})
	if err != nil {
		return empty, emptyReport, err
	}
	report, err := envelopeReportFromCalendar(p, q.Date, window)
	if err != nil {
		return empty, emptyReport, err
	}

	targetsByCat := make(map[string]budget.SpendingTarget)
	for _, target := range p.SpendingTargets {
		if target.Month == month {
			targetsByCat[target.Category] = target
		}
	}

	if len(q.ExpectedRevisions) > 0 {
		keys := make([]string, 0, len(q.ExpectedRevisions))
		for cat := range q.ExpectedRevisions {
			keys = append(keys, cat)
		}
		slices.Sort(keys)
		for _, cat := range keys {
			target, ok := targetsByCat[cat]
			if !ok || Revision(target.Revision) != q.ExpectedRevisions[cat] {
				return empty, emptyReport, &locatedError{
					pointer: "/expectedRevisions/" + contractjson.Escape(cat),
					cause:   fmt.Errorf("%w: spending target for %q in %s changed or was removed", ErrRevisionConflict, cat, month),
				}
			}
		}
	}

	orderedCats := make([]string, 0, len(targetsByCat))
	seen := make(map[string]bool, len(targetsByCat))
	for i, cat := range q.Priorities {
		if !budget.ValidEnvelopeID(cat) {
			return empty, emptyReport, atItem("priorities", i, errors.New("supply a lowercase category ID"))
		}
		if seen[cat] {
			return empty, emptyReport, atItem("priorities", i, errors.New("duplicate category in priorities"))
		}
		if _, ok := targetsByCat[cat]; !ok {
			return empty, emptyReport, atItem("priorities", i, fmt.Errorf("category %q has no saved USD spending target for %s", cat, month))
		}
		seen[cat] = true
		orderedCats = append(orderedCats, cat)
	}
	remainingCats := make([]string, 0, len(targetsByCat)-len(orderedCats))
	for cat := range targetsByCat {
		if !seen[cat] {
			remainingCats = append(remainingCats, cat)
		}
	}
	slices.SortFunc(remainingCats, strings.Compare)
	orderedCats = append(orderedCats, remainingCats...)

	outflows, err := monthCategoryNetOutflows(p, q.Date, window)
	if err != nil {
		return empty, emptyReport, err
	}

	future, _, err := laterAssignmentLimit(ctx, p, q.Date, "", math.MaxInt64)
	if err != nil {
		return empty, emptyReport, err
	}

	targetRevisions := make(map[string]Revision, len(targetsByCat))
	for _, cat := range orderedCats {
		targetRevisions[cat] = Revision(targetsByCat[cat].Revision)
	}

	simReport := report
	res := EnvelopeFundingResult{
		Date:               q.Date,
		Month:              month,
		ShortfallPolicy:    policy,
		AvailableBefore:    report.AvailableToAssign,
		CardPaymentReserve: report.CardPaymentReserve,
		TargetRevisions:    targetRevisions,
		Items:              make([]EnvelopeFundingItem, 0, len(orderedCats)),
	}

	for _, cat := range orderedCats {
		if err := ctx.Err(); err != nil {
			return empty, emptyReport, err
		}
		targetRec := targetsByCat[cat]
		targetAmt := USDFromCents(targetRec.Cents)
		currentBal := report.categoryBalance(cat)
		fundedForMonth, err := addMoney(currentBal, outflows[cat])
		if err != nil {
			return empty, emptyReport, err
		}
		reqDiff, err := moneyDifference(targetAmt, fundedForMonth)
		if err != nil {
			return empty, emptyReport, err
		}
		requiredCents := max(int64(0), reqDiff.Cents())
		requiredAmt := USDFromCents(requiredCents)

		capacity := min(future, simReport.assignmentCapacity("", cat))
		proposedCents := min(requiredCents, max(int64(0), capacity))
		proposedAmt := USDFromCents(proposedCents)
		shortfallAmt := USDFromCents(requiredCents - proposedCents)

		status := "already_funded"
		switch {
		case requiredCents == 0:
			status = "already_funded"
		case proposedCents == requiredCents:
			status = "funded"
		case proposedCents > 0:
			status = "partial"
		default:
			status = "unfunded"
		}

		res.Items = append(res.Items, EnvelopeFundingItem{
			Category:       cat,
			TargetRevision: Revision(targetRec.Revision),
			Target:         targetAmt,
			CurrentBalance: currentBal,
			FundedForMonth: fundedForMonth,
			Required:       requiredAmt,
			Proposed:       proposedAmt,
			Shortfall:      shortfallAmt,
			Status:         status,
		})

		res.TotalTarget, err = addMoney(res.TotalTarget, targetAmt)
		if err != nil {
			return empty, emptyReport, err
		}
		res.TotalRequired, err = addMoney(res.TotalRequired, requiredAmt)
		if err != nil {
			return empty, emptyReport, err
		}
		res.TotalProposed, err = addMoney(res.TotalProposed, proposedAmt)
		if err != nil {
			return empty, emptyReport, err
		}
		res.TotalShortfall, err = addMoney(res.TotalShortfall, shortfallAmt)
		if err != nil {
			return empty, emptyReport, err
		}

		future -= proposedCents
		simReport.Unassigned = USDFromCents(simReport.Unassigned.Cents() - proposedCents)
		// Covering a deficit reclassifies past spending. Only money above
		// zero creates a new positive reserve that uses available cash.
		newReserve := proposedCents
		if balance := currentBal.Cents(); balance < 0 {
			newReserve = max(int64(0), balance+proposedCents)
		}
		simReport.AvailableToAssign = USDFromCents(simReport.AvailableToAssign.Cents() - newReserve)
	}

	res.AvailableAfter = simReport.AvailableToAssign
	return res, report, nil
}

// monthCategoryNetOutflows computes the exact-cent net category outflows posted
// in [max(p.Balance.Date, date[:7]+"-01"), date] using the exact same three
// posting sources as envelopeReportFromCalendar and reserveCardPayments:
// bank expenses/refunds, unlinked scheduled expenses, and non-transfer credit-card
// charges/refunds. Positive values mean net expense; negative values mean net refund.
func monthCategoryNetOutflows(p budget.Plan, date string, window CashCalendar) (map[string]USD, error) {
	start := date[:7] + "-01"
	if p.Balance.Date > start {
		start = p.Balance.Date
	}

	bank := make(map[string][]budget.PostingAllocation, len(p.BankPostings))
	for _, b := range p.BankPostings {
		bank["@bank/"+b.Key] = p.Attribution(b)
	}
	schedules := make(map[string]string, len(p.Entries))
	for _, e := range p.Entries {
		schedules[e.ID] = e.Category
	}

	outflows := map[string]USD{}
	addOutflow := func(category string, cents int64) error {
		v, err := addMoney(outflows[category], USDFromCents(cents))
		if err == nil {
			outflows[category] = v
		}
		return err
	}

	for _, day := range window.Days {
		if day.Date < start || day.Date > date {
			continue
		}
		for _, post := range day.Postings {
			if post.Kind != "expense" && post.Kind != "refund" {
				continue
			}
			if lines, isBank := bank[post.ID]; isBank {
				for _, line := range lines {
					c := -line.Cents
					if post.Kind == "expense" {
						c = line.Cents
					}
					if err := addOutflow(line.Category, c); err != nil {
						return nil, err
					}
				}
			} else if cat := schedules[post.ID]; cat != "" {
				if err := addOutflow(cat, post.Amount.Cents()); err != nil {
					return nil, err
				}
			}
		}
	}

	for _, b := range p.BankPostings {
		if b.Deleted || b.Date < start || b.Date > date {
			continue
		}
		if b.CreditCard && b.TransferID == "" {
			for _, line := range p.Attribution(b) {
				c := -line.Cents
				if b.Cents < 0 {
					c = line.Cents
				}
				if err := addOutflow(line.Category, c); err != nil {
					return nil, err
				}
			}
		}
	}

	return outflows, nil
}

func envelopeFundingMoveID(batchID, category string) string {
	direct := batchID + "-" + category
	if len(direct) <= 64 {
		return direct
	}
	sum := sha256.Sum256([]byte(batchID + "/" + category))
	hash := hex.EncodeToString(sum[:])[:8]
	const maxCombined = 64 - 2 - 8 // 54 chars available for batchPrefix + catPrefix
	bMax := min(len(batchID), maxCombined/2)
	cMax := min(len(category), maxCombined-bMax)
	if len(batchID) > bMax && len(category) < maxCombined-bMax {
		bMax = min(len(batchID), maxCombined-cMax)
	}
	bPrefix := strings.TrimRight(batchID[:bMax], "-")
	if bPrefix == "" {
		bPrefix = batchID[:1]
	}
	cPrefix := strings.Trim(category[:cMax], "-")
	if cPrefix == "" {
		cPrefix = category[:1]
	}
	return bPrefix + "-" + cPrefix + "-" + hash
}
