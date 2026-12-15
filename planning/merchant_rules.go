package planning

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
)

// MerchantRule is a user-authored rule for new purchase imports. Omit Revision to create;
// supply the current Revision to edit or disable it.
type MerchantRule struct {
	ID            string   `json:"id"`
	PayeeContains string   `json:"payeeContains"`
	Category      string   `json:"category"`
	Destination   string   `json:"destination,omitempty"`
	Disabled      bool     `json:"disabled,omitempty"`
	Revision      Revision `json:"revision,omitempty"`
}

func toBudgetMerchantRule(r MerchantRule) budget.MerchantRule {
	return budget.MerchantRule{
		ID:            r.ID,
		PayeeContains: r.PayeeContains,
		Category:      r.Category,
		Destination:   r.Destination,
		Disabled:      r.Disabled,
		Revision:      r.Revision.String(),
	}
}

func fromBudgetMerchantRule(r budget.MerchantRule) MerchantRule {
	return MerchantRule{
		ID:            r.ID,
		PayeeContains: r.PayeeContains,
		Category:      r.Category,
		Destination:   r.Destination,
		Disabled:      r.Disabled,
		Revision:      Revision(r.Revision),
	}
}

// MerchantRuleMatch identifies the exact rule revision used to allocate a debit.
type MerchantRuleMatch struct {
	ID       string   `json:"id"`
	Revision Revision `json:"revision"`
}

// SaveMerchantRule creates or replaces a rule without changing existing bank postings.
func (h *Household) SaveMerchantRule(ctx context.Context, r MerchantRule) (MerchantRule, error) {
	return transaction(ctx, h.db.Update, func(tx household.Writer) (MerchantRule, error) {
		saved, err := budget.SaveMerchantRule(ctx, tx, toBudgetMerchantRule(r))
		return fromBudgetMerchantRule(saved), err
	})
}

// MerchantRules returns the household's rules in ID order, including disabled rules.
func (h *Household) MerchantRules(ctx context.Context) ([]MerchantRule, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]MerchantRule, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return nil, err
		}
		out := make([]MerchantRule, len(p.MerchantRules))
		for i, r := range p.MerchantRules {
			out[i] = fromBudgetMerchantRule(r)
		}
		return out, nil
	})
}

func merchantRuleSetRevision(rules []budget.MerchantRule) Revision {
	hash := sha256.New()
	for _, r := range rules {
		fmt.Fprintf(hash, "%s/%s\n", r.ID, r.Revision)
	}
	return Revision(fmt.Sprintf("%x", hash.Sum(nil)))
}

func postingMerchantRule(p budget.BankPosting) *MerchantRuleMatch {
	if p.MerchantRuleID == "" {
		return nil
	}
	return &MerchantRuleMatch{ID: p.MerchantRuleID, Revision: Revision(p.MerchantRuleRevision)}
}

func matchingMerchantRules(rules []budget.MerchantRule, destination, payee string) []budget.MerchantRule {
	var matches []budget.MerchantRule
	for _, r := range rules {
		if r.Matches(destination, payee) {
			matches = append(matches, r)
		}
	}
	return matches
}

func applyMerchantRules(rules []budget.MerchantRule, p *budget.BankPosting, row *BankStatementRow) {
	matches := matchingMerchantRules(rules, p.Destination, p.Name)
	switch len(matches) {
	case 0:
		return
	case 1:
		r := matches[0]
		p.Allocations = []budget.PostingAllocation{{Category: r.Category, Cents: -p.Cents}}
		p.MerchantRuleID, p.MerchantRuleRevision = r.ID, r.Revision
		row.MerchantRule = postingMerchantRule(*p)
		row.Allocations = presentAllocations(p.Allocations)
	default:
		row.Status = "conflict"
		row.Reason = "multiple merchant rules match; supply allocations for this FITID or edit the rules"
		for _, r := range matches {
			row.ConflictingRules = append(row.ConflictingRules, r.ID)
		}
	}
}
