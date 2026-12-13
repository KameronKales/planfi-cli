package cli

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/planning"
)

type nonClosingStore struct {
	household.Store
}

func (nonClosingStore) Close() error { return nil }

func renderReviewOpportunityBrief(ctx context.Context, store household.Store, scenario, asOf string) (string, error) {
	h, err := planning.WithStore(nonClosingStore{Store: store})
	if err != nil {
		return "", err
	}
	res, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: asOf, Scenario: scenario})
	if err != nil {
		return "", err
	}
	return formatReviewOpportunityBrief(res), nil
}

func formatReviewOpportunityBrief(res planning.OpportunityBriefResult) string {
	var b bytes.Buffer
	fmt.Fprintf(&b, "Household opportunities (as of %s)\n", res.AsOf)
	if len(res.Opportunities) == 0 {
		fmt.Fprintln(&b, "  No immediate opportunities found across ready checks.")
	} else {
		limit := min(5, len(res.Opportunities))
		for _, item := range res.Opportunities[:limit] {
			fmt.Fprintf(&b, "  • [%s] %s — %s\n", item.PriorityTier, item.Title, item.Summary)
		}
		if len(res.Opportunities) > limit {
			fmt.Fprintf(&b, "  %d more opportunities in planfi --json ops household-opportunity-brief.\n", len(res.Opportunities)-limit)
		}
	}

	var incomplete, insufficient, unsupported, notConnected []string
	for _, sec := range res.Sections {
		codes := make([]string, 0, len(sec.Diagnostics))
		for _, d := range sec.Diagnostics {
			codes = append(codes, d.Code)
		}
		label := sec.Section
		if len(codes) > 0 {
			label = fmt.Sprintf("%s (%s)", sec.Section, strings.Join(codes, ", "))
		}
		switch sec.Status {
		case "incomplete":
			incomplete = append(incomplete, label)
		case "insufficient_input":
			insufficient = append(insufficient, label)
		case "unsupported":
			unsupported = append(unsupported, label)
		case "not_connected":
			notConnected = append(notConnected, sec.Section)
		}
	}
	if len(incomplete) > 0 {
		fmt.Fprintf(&b, "  Incomplete checks: %s.\n", strings.Join(incomplete, "; "))
	}
	if len(insufficient) > 0 {
		fmt.Fprintf(&b, "  Needs input: %s.\n", strings.Join(insufficient, "; "))
	}
	if len(unsupported) > 0 {
		fmt.Fprintf(&b, "  Unsupported checks: %s.\n", strings.Join(unsupported, "; "))
	}
	if len(notConnected) > 0 {
		fmt.Fprintf(&b, "  Not connected: %s.\n", strings.Join(notConnected, ", "))
	}
	return b.String()
}
