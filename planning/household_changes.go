package planning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// HouseholdChangesRequest polls for incremental multi-domain changes relative to a
// previously observed HouseholdState. Omit Since on initial sync to request a full resync.
type HouseholdChangesRequest struct {
	Since *HouseholdState `json:"since,omitempty"`
}

// HouseholdChangesResult reports the current snapshot-consistent HouseholdState
// together with exact changed/removed entity identifiers and changed domains since
// the caller's prior HouseholdState.
type HouseholdChangesResult struct {
	State              HouseholdState `json:"state"`
	FullResyncRequired bool           `json:"fullResyncRequired"`
	ChangedDomains     []string       `json:"changedDomains"`
	ChangedScenarioIDs []string       `json:"changedScenarioIds"`
	RemovedScenarioIDs []string       `json:"removedScenarioIds"`
	ChangedAccountIDs  []string       `json:"changedAccountIds"`
	RemovedAccountIDs  []string       `json:"removedAccountIds"`
	ChangedBudgetKeys  []string       `json:"changedBudgetKeys"`
	RemovedBudgetKeys  []string       `json:"removedBudgetKeys"`
}

type budgetHistoryEvent struct {
	ID  string  `json:"id"`
	Old *string `json:"old_payload"`
	New *string `json:"new_payload"`
}

func emptyHouseholdChanges(now HouseholdState, fullResync bool) HouseholdChangesResult {
	return HouseholdChangesResult{
		State:              now,
		FullResyncRequired: fullResync,
		ChangedDomains:     []string{},
		ChangedScenarioIDs: []string{},
		RemovedScenarioIDs: []string{},
		ChangedAccountIDs:  []string{},
		RemovedAccountIDs:  []string{},
		ChangedBudgetKeys:  []string{},
		RemovedBudgetKeys:  []string{},
	}
}

// StateChanges returns the current HouseholdState and exact changed/removed scenario IDs,
// account IDs, budget keys, and changed domains relative to req.Since in one read snapshot.
// When req.Since is nil or cannot be incrementally reconciled against the current household
// history, FullResyncRequired is true with empty delta lists.
func (h *Household) StateChanges(ctx context.Context, req HouseholdChangesRequest) (HouseholdChangesResult, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) (HouseholdChangesResult, error) {
		return stateChangesTx(tx, req.Since)
	})
}

func stateChangesTx(tx household.Reader, since *HouseholdState) (HouseholdChangesResult, error) {
	now, err := stateSummaryTx(tx)
	if err != nil {
		return HouseholdChangesResult{}, err
	}
	if since == nil || since.Digest == "" || since.BudgetCursor < 0 || since.BudgetCursor > now.BudgetCursor {
		return emptyHouseholdChanges(now, true), nil
	}
	if !sinceDigestMatchesOwnDomains(*since) {
		return emptyHouseholdChanges(now, true), nil
	}

	changedDomains := diffHouseholdDomains(*since, now)
	digestMatches := digestMatchesHouseholdState(*since, now)
	if !digestMatches && len(changedDomains) == 0 {
		return emptyHouseholdChanges(now, true), nil
	}

	changedScenarios, removedScenarios := diffRevisionMap(since.ScenarioRevisions, now.ScenarioRevisions)
	changedAccounts, removedAccounts := diffRevisionMap(since.AccountRevisions, now.AccountRevisions)

	if digestMatches && len(changedDomains) == 0 {
		if len(changedScenarios) > 0 || len(removedScenarios) > 0 || len(changedAccounts) > 0 || len(removedAccounts) > 0 {
			return emptyHouseholdChanges(now, true), nil
		}
		return emptyHouseholdChanges(now, false), nil
	}

	budgetChanged := budgetDomainChanged(*since, now)
	changedBudgetKeys := []string{}
	removedBudgetKeys := []string{}

	if since.BudgetCursor == 0 && totalBudgetCount(*since) > 0 && budgetChanged {
		return emptyHouseholdChanges(now, true), nil
	}
	if since.BudgetCursor == now.BudgetCursor && budgetChanged {
		return emptyHouseholdChanges(now, true), nil
	}
	if since.BudgetCursor > 0 {
		if _, err := tx.Get(storage.K("history", fmt.Sprintf("%020d", since.BudgetCursor))); errors.Is(err, storage.ErrNotFound) {
			return emptyHouseholdChanges(now, true), nil
		} else if err != nil {
			return HouseholdChangesResult{}, err
		}
	}
	if now.BudgetCursor > since.BudgetCursor {
		changedKeys, removedKeys, netDelta, err := budgetKeyDeltas(tx, since.BudgetCursor)
		if err != nil {
			return HouseholdChangesResult{}, err
		}
		if totalBudgetCount(*since)+netDelta != totalBudgetCount(now) {
			return emptyHouseholdChanges(now, true), nil
		}
		changedBudgetKeys = changedKeys
		removedBudgetKeys = removedKeys
	}

	res := emptyHouseholdChanges(now, false)
	res.ChangedDomains = changedDomains
	res.ChangedScenarioIDs = changedScenarios
	res.RemovedScenarioIDs = removedScenarios
	res.ChangedAccountIDs = changedAccounts
	res.RemovedAccountIDs = removedAccounts
	res.ChangedBudgetKeys = changedBudgetKeys
	res.RemovedBudgetKeys = removedBudgetKeys
	return res, nil
}

// sinceDigestMatchesOwnDomains validates that since.Digest matches the canonical
// SHA-256 of since's own per-domain digests across householdStateDomains. All
// non-optional base domains must be present with non-empty digests and
// non-negative counts; optional post-base domains omitted in legacy or
// out-of-order capability tokens (DomainState{}) are excluded from since's
// canonical domain set.
func sinceDigestMatchesOwnDomains(since HouseholdState) bool {
	if since.Digest == "" {
		return false
	}
	expected := sha256.New()
	for _, d := range householdStateDomains {
		dom := d.get(since)
		if dom == (DomainState{}) {
			if d.optional {
				continue
			}
			return false
		}
		if dom.Digest == "" || dom.Count < 0 {
			return false
		}
		fmt.Fprintf(expected, "%s=%s\n", d.name, dom.Digest)
	}
	return since.Digest == hex.EncodeToString(expected.Sum(nil))
}

func digestMatchesHouseholdState(since, now HouseholdState) bool {
	if since.Digest == now.Digest {
		return true
	}
	projected := sha256.New()
	for _, d := range householdStateDomains {
		if d.optional && d.get(since) == (DomainState{}) && d.get(now) == emptyDomainState {
			continue
		}
		fmt.Fprintf(projected, "%s=%s\n", d.name, d.get(now).Digest)
	}
	return since.Digest == hex.EncodeToString(projected.Sum(nil))
}

func diffHouseholdDomains(since, now HouseholdState) []string {
	changed := []string{}
	for _, d := range householdStateDomains {
		prev := d.get(since)
		curr := d.get(now)
		if d.optional {
			if optionalDomainChanged(prev, curr) {
				changed = append(changed, d.name)
			}
		} else if prev != curr {
			changed = append(changed, d.name)
		}
	}
	slices.Sort(changed)
	return changed
}

func optionalDomainChanged(since, now DomainState) bool {
	if since == (DomainState{}) && now == emptyDomainState {
		return false
	}
	return since != now
}

func budgetDomainChanged(since, now HouseholdState) bool {
	return since.Budget != now.Budget ||
		since.Bank != now.Bank ||
		since.Envelopes != now.Envelopes ||
		since.Loans != now.Loans
}

func totalBudgetCount(s HouseholdState) int {
	return s.Budget.Count + s.Bank.Count + s.Envelopes.Count + s.Loans.Count
}

func diffRevisionMap[T comparable](before, after map[string]T) (changed []string, removed []string) {
	changed = []string{}
	removed = []string{}
	for id, rev := range after {
		if oldRev, ok := before[id]; !ok || oldRev != rev {
			changed = append(changed, id)
		}
	}
	for id := range before {
		if _, ok := after[id]; !ok {
			removed = append(removed, id)
		}
	}
	slices.Sort(changed)
	slices.Sort(removed)
	return changed, removed
}

func budgetKeyDeltas(tx household.Reader, afterCursor int64) (changed []string, removed []string, netDelta int, err error) {
	firstOld := map[string]*string{}
	options := household.ScanOptions{Limit: 256}
	if afterCursor > 0 {
		options.After = []string{fmt.Sprintf("%020d", afterCursor)}
	}
	for {
		batch, err := tx.Scan("v1/history", options)
		if err != nil {
			return nil, nil, 0, err
		}
		for _, row := range batch {
			var event budgetHistoryEvent
			if err := json.Unmarshal(row.Value, &event); err != nil {
				return nil, nil, 0, err
			}
			if event.ID == "" {
				continue
			}
			if _, seen := firstOld[event.ID]; !seen {
				firstOld[event.ID] = event.Old
			}
		}
		if len(batch) < options.Limit {
			break
		}
		options.After = batch[len(batch)-1].Parts
	}

	changed = []string{}
	removed = []string{}
	for _, id := range slices.Sorted(maps.Keys(firstOld)) {
		exists, err := storage.Exists(tx, storage.K("budget", id))
		if err != nil {
			return nil, nil, 0, err
		}
		if exists {
			changed = append(changed, id)
			if firstOld[id] == nil {
				netDelta++
			}
		} else if firstOld[id] != nil {
			removed = append(removed, id)
			netDelta--
		}
	}
	return changed, removed, netDelta, nil
}
