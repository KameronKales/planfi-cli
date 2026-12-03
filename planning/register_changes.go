package planning

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// BankRegisterCursor is scoped to one household and one destination.
// Persist the returned cursor after atomically applying its changes.
type BankRegisterCursor struct {
	Destination string `json:"destination"`
	Sequence    int64  `json:"sequence"`
	Checkpoint  string `json:"checkpoint"`
}

type BankRegisterChangesRequest struct {
	Destination string              `json:"destination"`
	Cursor      *BankRegisterCursor `json:"cursor,omitempty"`
}

type BankRegisterRow struct {
	Posting AttributedBankPosting `json:"posting"`
	// StatementDates identifies completed receipts that selected this original
	// posting or a subsequent correction. A later correction can change its value.
	StatementDates []string `json:"statementDates"`
}

type BankRegisterChangesResult struct {
	Cursor  BankRegisterCursor `json:"cursor"`
	Upserts []BankRegisterRow  `json:"upserts"`
	Removed []string           `json:"removed"`
}

func registerRows(plan budget.Plan, destination string) (map[string]BankRegisterRow, error) {
	rows := map[string]BankRegisterRow{}
	for _, p := range plan.BankPostings {
		if p.Destination == destination && !p.Deleted {
			rows[p.FITID] = BankRegisterRow{Posting: attributedPosting(plan, p), StatementDates: []string{}}
		}
	}
	closes, err := bankCloseHistory(plan, destination)
	if err != nil {
		return nil, err
	}
	for _, close := range closes {
		for _, item := range close.Selected {
			id := item.OriginalFITID
			if id == "" {
				id = item.FITID
			}
			if row, ok := rows[id]; ok {
				row.StatementDates = append(row.StatementDates, close.Date)
				rows[id] = row
			}
		}
	}
	return rows, nil
}

// BankRegisterChanges returns a full initial register or only current upserts and
// stable original FITIDs removed since a cursor. Event order is coalesced.
func (h *Household) BankRegisterChanges(ctx context.Context, q BankRegisterChangesRequest) (BankRegisterChangesResult, error) {
	if q.Destination == "" || strings.TrimSpace(q.Destination) != q.Destination {
		return BankRegisterChangesResult{}, contractjson.At("destination", errors.New("supply a bank posting destination"))
	}
	var after *budget.AuditPosition
	if c := q.Cursor; c != nil {
		if c.Destination != q.Destination {
			return BankRegisterChangesResult{}, contractjson.At("cursor", errors.New("cursor belongs to a different destination"))
		}
		after = &budget.AuditPosition{Sequence: c.Sequence, Checkpoint: c.Checkpoint}
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (BankRegisterChangesResult, error) {
		out := BankRegisterChangesResult{Upserts: []BankRegisterRow{}, Removed: []string{}}
		now, prior, end, err := budget.RegisterStates(tx, after)
		if err != nil {
			return out, err
		}
		out.Cursor = BankRegisterCursor{Destination: q.Destination, Sequence: end.Sequence, Checkpoint: end.Checkpoint}
		if after != nil && *after == end {
			return out, nil
		}
		current, err := registerRows(now, q.Destination)
		if err != nil {
			return out, err
		}
		previous := map[string]BankRegisterRow{}
		if prior != nil {
			previous, err = registerRows(*prior, q.Destination)
			if err != nil {
				return out, err
			}
		}
		for _, id := range slices.Sorted(maps.Keys(current)) {
			if old, ok := previous[id]; !ok || !reflect.DeepEqual(current[id], old) {
				out.Upserts = append(out.Upserts, current[id])
			}
			delete(previous, id)
		}
		out.Removed = append(out.Removed, slices.Sorted(maps.Keys(previous))...)
		return out, nil
	})
}
