package planning

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// RetirementSpendingBaselineRequest chooses inclusive calendar months and exact bank and category IDs.
type RetirementSpendingBaselineRequest struct {
	FirstMonth   string   `json:"firstMonth"`
	LastMonth    string   `json:"lastMonth"`
	Destinations []string `json:"destinations"`
	Categories   []string `json:"categories"`
}

func (q *RetirementSpendingBaselineRequest) UnmarshalJSON(raw []byte) error {
	type fields RetirementSpendingBaselineRequest
	return contractjson.Object(raw, (*fields)(q))
}

type SpendingStatementCoverage struct {
	Destination string `json:"destination"`
	Status      string `json:"status"`
	From        string `json:"from,omitempty"`
	Through     string `json:"through,omitempty"`
}

type RetirementSpendingMonth struct {
	Month    string                      `json:"month"`
	Status   string                      `json:"status"`
	Coverage []SpendingStatementCoverage `json:"coverage"`
	Net      USD                         `json:"net"`
}

// RetirementSpendingBaselineResult gives the observed net even for an incomplete selection.
// DesiredAnnualSpend is set only for complete, nonnegative spending.
type RetirementSpendingBaselineResult struct {
	Status             string                    `json:"status"`
	Categories         []string                  `json:"categories"`
	Months             []RetirementSpendingMonth `json:"months"`
	ObservedNet        USD                       `json:"observedNet"`
	DesiredAnnualSpend *USD                      `json:"desiredAnnualSpend,omitempty"`
}

type spendingSource struct {
	from, through string
	pendingMonths map[string]bool
}

// A dated receipt certifies its statement period. A later backdated import, outstanding
// row or unconfirmed bank correction can independently leave posted spending unverified.
func observedSpendingSource(plan budget.Plan, destination string) (spendingSource, error) {
	source := spendingSource{pendingMonths: map[string]bool{}}
	history, err := bankCloseHistory(plan, destination)
	if err != nil || len(history) == 0 {
		return source, err
	}
	if history[0].Opening == nil {
		return source, errors.New("statement history is missing its opening date")
	}
	source.from = history[0].Opening.Date
	source.through = history[len(history)-1].Date
	tips := map[string]string{}
	for _, receipt := range history {
		for _, item := range receipt.Selected {
			id := item.OriginalFITID
			if id == "" {
				id = item.FITID
			}
			tips[id] = item.FITID
		}
	}
	pending := map[string]bool{}
	for _, post := range plan.BankPostings {
		if post.Destination != destination {
			continue
		}
		current := post.LastCorrectionID
		if current == "" {
			current = post.FITID
		}
		if tips[post.FITID] != current && (!post.Deleted || tips[post.FITID] != "") {
			pending[post.FITID] = true
			source.pendingMonths[post.Date[:7]] = true
		}
	}
	for _, correction := range plan.BankCorrections {
		if correction.Destination == destination && pending[correction.Original] {
			source.pendingMonths[correction.BeforeDate[:7]] = true
		}
	}
	return source, nil
}

func (s spendingSource) coverage(destination string, first time.Time) SpendingStatementCoverage {
	r := SpendingStatementCoverage{Destination: destination, From: s.from, Through: s.through, Status: "complete"}
	switch {
	case s.from == "":
		r.Status = "missing-statement"
	case s.from > first.Format(time.DateOnly) || s.through < first.AddDate(0, 1, -1).Format(time.DateOnly):
		r.Status = "uncovered-period"
	case s.pendingMonths[first.Format("2006-01")]:
		r.Status = "unreconciled-posting"
	}
	return r
}

func spendingIDs(ids []string, field string) (map[string]bool, error) {
	if len(ids) == 0 {
		return nil, contractjson.At(field, errors.New("select at least one ID"))
	}
	selected := map[string]bool{}
	for _, id := range ids {
		if id == "" || strings.TrimSpace(id) != id || selected[id] || field == "categories" && !budget.ValidEnvelopeID(id) {
			return nil, contractjson.At(field, fmt.Errorf("invalid or duplicate ID %q", id))
		}
		selected[id] = true
	}
	return selected, nil
}

// selectedSpendingTotals follows the category report's attribution rules but
// restricts its observed postings to the household's explicitly selected accounts.
func selectedSpendingTotals(plan budget.Plan, q RetirementSpendingBaselineRequest, sources, categories map[string]bool) (map[string]USD, error) {
	seenDest := map[string]bool{}
	known := map[string]bool{}
	for _, e := range plan.Entries {
		known[e.Category] = true
	}
	for _, m := range plan.EnvelopeMoves {
		known[m.From] = true
		known[m.To] = true
	}
	totals := map[string]USD{}
	for _, p := range plan.BankPostings {
		if !sources[p.Destination] {
			continue
		}
		seenDest[p.Destination] = true
		if p.Deleted {
			continue
		}
		post := attributedPosting(plan, p)
		month := p.Date[:7]
		for _, part := range spendingParts(post) {
			known[part.Category] = true
			if !categories[part.Category] || month < q.FirstMonth || month > q.LastMonth {
				continue
			}
			amount := part.Amount
			if post.Kind == "refund" {
				amount = USDFromCents(-amount.Cents())
			}
			var err error
			totals[month], err = addMoney(totals[month], amount)
			if err != nil {
				return nil, err
			}
		}
	}
	for _, id := range q.Destinations {
		if !seenDest[id] {
			return nil, contractjson.At("destinations", fmt.Errorf("unknown bank destination %q", id))
		}
	}
	for _, id := range q.Categories {
		if !known[id] {
			return nil, contractjson.At("categories", fmt.Errorf("unknown spending category %q in the selected accounts or Budget", id))
		}
	}
	return totals, nil
}

type spendingBaselineSelection struct {
	query               RetirementSpendingBaselineRequest
	first, last         time.Time
	sources, categories map[string]bool
}

func selectSpendingBaseline(q RetirementSpendingBaselineRequest) (spendingBaselineSelection, error) {
	var empty spendingBaselineSelection
	first, err := time.Parse("2006-01", q.FirstMonth)
	if err != nil || !validBankDate(q.FirstMonth+"-01") {
		return empty, contractjson.At("firstMonth", errors.New("supply YYYY-MM in the statement date range"))
	}
	last, err := time.Parse("2006-01", q.LastMonth)
	if err != nil || !validBankDate(q.LastMonth+"-01") || last.Before(first) {
		return empty, contractjson.At("lastMonth", errors.New("supply YYYY-MM on or after firstMonth"))
	}
	sources, err := spendingIDs(q.Destinations, "destinations")
	if err != nil {
		return empty, err
	}
	categories, err := spendingIDs(q.Categories, "categories")
	if err != nil {
		return empty, err
	}
	return spendingBaselineSelection{q, first, last, sources, categories}, nil
}

// RetirementSpendingBaseline reads one household snapshot and estimates the annual spending
// represented by its explicitly selected bank categories. It never edits a retirement plan.
func (h *Household) RetirementSpendingBaseline(ctx context.Context, q RetirementSpendingBaselineRequest) (RetirementSpendingBaselineResult, error) {
	selection, err := selectSpendingBaseline(q)
	if err != nil {
		return RetirementSpendingBaselineResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (RetirementSpendingBaselineResult, error) {
		return selection.read(ctx, tx)
	})
}

func (sel spendingBaselineSelection) read(ctx context.Context, tx household.Reader) (RetirementSpendingBaselineResult, error) {
	var empty RetirementSpendingBaselineResult
	q := sel.query
	plan, err := budget.Records(ctx, tx)
	if err != nil {
		return empty, err
	}
	totals, err := selectedSpendingTotals(plan, q, sel.sources, sel.categories)
	if err != nil {
		return empty, err
	}
	coverage := map[string]spendingSource{}
	destinations := slices.Sorted(slices.Values(q.Destinations))
	for _, d := range destinations {
		coverage[d], err = observedSpendingSource(plan, d)
		if err != nil {
			return empty, err
		}
	}
	result := RetirementSpendingBaselineResult{Status: "complete", Categories: slices.Sorted(slices.Values(q.Categories))}
	for date := sel.first; !date.After(sel.last); date = date.AddDate(0, 1, 0) {
		month := date.Format("2006-01")
		row := RetirementSpendingMonth{Month: month, Status: "complete", Net: totals[month]}
		for _, d := range destinations {
			c := coverage[d].coverage(d, date)
			row.Coverage = append(row.Coverage, c)
			if c.Status != "complete" {
				row.Status = "incomplete"
				result.Status = "incomplete"
			}
		}
		result.Months = append(result.Months, row)
		result.ObservedNet, err = addMoney(result.ObservedNet, row.Net)
		if err != nil {
			return empty, err
		}
	}
	if result.Status == "incomplete" {
		return result, nil
	}
	if result.ObservedNet.Cents() < 0 {
		result.Status = "net-refunds"
		return result, nil
	}
	// Half up, once, after multiplying by twelve. The intermediate can exceed int64.
	months := int64(len(result.Months))
	cents := new(big.Int).Mul(big.NewInt(result.ObservedNet.Cents()), big.NewInt(12))
	cents.Add(cents, big.NewInt(months/2)).Quo(cents, big.NewInt(months))
	if !cents.IsInt64() {
		return empty, errors.New("annual spending exceeds signed 64-bit cents")
	}
	result.DesiredAnnualSpend = new(USDFromCents(cents.Int64()))
	return result, nil
}
