package planning

import (
	"context"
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

	changedDomains := diffHouseholdDomains(*since, now)
	digestMatches := since.Digest == now.Digest
	a1Empty := since.DataSources == (DomainState{}) && now.DataSources == emptyDomainState &&
		since.SyncCoverages == (DomainState{}) && now.SyncCoverages == emptyDomainState &&
		since.SourceRecords == (DomainState{}) && now.SourceRecords == emptyDomainState
	if !digestMatches && a1Empty {
		if since.Digest == preA1OverallDigest(now) {
			digestMatches = true
		} else {
			c7Empty := since.MonthlyCloses == (DomainState{}) && now.MonthlyCloses == emptyDomainState
			if c7Empty {
				if since.Digest == preC7OverallDigest(now) {
					digestMatches = true
				} else {
					c6Empty := since.ChangeProposals == (DomainState{}) && now.ChangeProposals == emptyDomainState &&
						since.DecisionRecords == (DomainState{}) && now.DecisionRecords == emptyDomainState &&
						since.ExceptionStates == (DomainState{}) && now.ExceptionStates == emptyDomainState
					if c6Empty {
						if since.Digest == preC6OverallDigest(now) {
							digestMatches = true
						} else if since.HouseholdMandate == (DomainState{}) && now.HouseholdMandate == emptyDomainState && since.Digest == preC5OverallDigest(now) {
							digestMatches = true
						}
					}
				}
			}
		}
	}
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

func diffHouseholdDomains(since, now HouseholdState) []string {
	changed := []string{}
	if since.Accounts != now.Accounts {
		changed = append(changed, "accounts")
	}
	if since.Advisors != now.Advisors {
		changed = append(changed, "advisors")
	}
	if since.Bank != now.Bank {
		changed = append(changed, "bank")
	}
	if since.Budget != now.Budget {
		changed = append(changed, "budget")
	}
	if optionalDomainChanged(since.ChangeProposals, now.ChangeProposals) {
		changed = append(changed, "changeProposals")
	}
	if since.Currency != now.Currency {
		changed = append(changed, "currency")
	}
	if optionalDomainChanged(since.DataSources, now.DataSources) {
		changed = append(changed, "dataSources")
	}
	if optionalDomainChanged(since.DecisionRecords, now.DecisionRecords) {
		changed = append(changed, "decisionRecords")
	}
	if since.Documents != now.Documents {
		changed = append(changed, "documents")
	}
	if since.Envelopes != now.Envelopes {
		changed = append(changed, "envelopes")
	}
	if since.EstateInstruments != now.EstateInstruments {
		changed = append(changed, "estateInstruments")
	}
	if optionalDomainChanged(since.ExceptionStates, now.ExceptionStates) {
		changed = append(changed, "exceptionStates")
	}
	if since.HouseholdEntities != now.HouseholdEntities {
		changed = append(changed, "householdEntities")
	}
	if optionalDomainChanged(since.HouseholdMandate, now.HouseholdMandate) {
		changed = append(changed, "householdMandate")
	}
	if since.InsurancePolicies != now.InsurancePolicies {
		changed = append(changed, "insurancePolicies")
	}
	if since.Loans != now.Loans {
		changed = append(changed, "loans")
	}
	if optionalDomainChanged(since.MonthlyCloses, now.MonthlyCloses) {
		changed = append(changed, "monthlyCloses")
	}
	if since.OtherAssets != now.OtherAssets {
		changed = append(changed, "otherAssets")
	}
	if since.OwnershipEdges != now.OwnershipEdges {
		changed = append(changed, "ownershipEdges")
	}
	if since.Quotes != now.Quotes {
		changed = append(changed, "quotes")
	}
	if since.Reference != now.Reference {
		changed = append(changed, "reference")
	}
	if since.Reviews != now.Reviews {
		changed = append(changed, "reviews")
	}
	if since.Scenarios != now.Scenarios {
		changed = append(changed, "scenarios")
	}
	if optionalDomainChanged(since.SourceRecords, now.SourceRecords) {
		changed = append(changed, "sourceRecords")
	}
	if optionalDomainChanged(since.SyncCoverages, now.SyncCoverages) {
		changed = append(changed, "syncCoverages")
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
