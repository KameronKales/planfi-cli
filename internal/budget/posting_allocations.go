package budget

import (
	"context"
	"errors"
	"fmt"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// PostingAllocation is metadata for one immutable observed bank amount.
// Values are positive integer cents for both spending and refunds.
type PostingAllocation struct {
	Category string `json:"category"`
	Cents    int64  `json:"cents"`
}

func ValidatePostingAllocations(parts []PostingAllocation, cents int64) error {
	if len(parts) == 0 {
		return errors.New("provide at least one allocation, or omit allocations from the statement")
	}
	remaining := cents
	if remaining < 0 {
		remaining = -remaining
	}
	seen := map[string]bool{}
	for _, part := range parts {
		if !slug.MatchString(part.Category) || seen[part.Category] {
			return fmt.Errorf("provide a distinct lowercase category ID for each allocation: %q", part.Category)
		}
		if part.Cents <= 0 || part.Cents > remaining {
			return errors.New("positive category allocations must add up to the absolute posted amount, to the cent")
		}
		seen[part.Category] = true
		remaining -= part.Cents
	}
	if remaining != 0 {
		return errors.New("positive category allocations must add up to the absolute posted amount, to the cent")
	}
	return nil
}

func SavePostingAllocations(ctx context.Context, tx storage.Writer, p BankPosting, previous string) (string, error) {
	if err := p.ValidateCrossAccountLink(); err != nil {
		return "", err
	}
	return (store{tx}).save(ctx, "@bank/"+p.Key, previous, p)
}

// Attribution inherits a matched bill's category while an explicit allocation
// takes precedence. The gross bank posting stays a single cash observation.
func (p Plan) Attribution(b BankPosting) []PostingAllocation {
	if len(b.Allocations) > 0 {
		return b.Allocations
	}
	if b.Schedule != "" && b.Cents < 0 {
		for _, e := range p.Entries {
			if e.ID == b.Schedule && e.Category != "" {
				return []PostingAllocation{{Category: e.Category, Cents: -b.Cents}}
			}
		}
	}
	return nil
}
