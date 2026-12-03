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
type MerchantRule budget.MerchantRule

// MerchantRuleMatch identifies the exact rule revision used to allocate a debit.
type MerchantRuleMatch struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
}

// SaveMerchantRule creates or replaces a rule without changing existing bank postings.
func (h *Household) SaveMerchantRule(ctx context.Context, r MerchantRule) (MerchantRule, error) {
	return transaction(ctx, h.db.Update, func(tx household.Writer) (MerchantRule, error) {
		saved, err := budget.SaveMerchantRule(ctx, tx, budget.MerchantRule(r))
		return MerchantRule(saved), err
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
			out[i] = MerchantRule(r)
		}
		return out, nil
	})
}

func merchantRuleSetRevision(rules []budget.MerchantRule) string {
	hash := sha256.New()
	for _, r := range rules {
		fmt.Fprintf(hash, "%s/%s\n", r.ID, r.Revision)
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func postingMerchantRule(p budget.BankPosting) *MerchantRuleMatch {
	if p.MerchantRuleID == "" {
		return nil
	}
	return &MerchantRuleMatch{ID: p.MerchantRuleID, Revision: p.MerchantRuleRevision}
}

func applyMerchantRules(rules []budget.MerchantRule, p *budget.BankPosting, row *BankStatementRow) {
	var matches []budget.MerchantRule
	for _, r := range rules {
		if r.Matches(p.Destination, p.Name) {
			matches = append(matches, r)
		}
	}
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
