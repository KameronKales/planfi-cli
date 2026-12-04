package planning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// DomainState summarizes one logical household domain's record count and content digest.
type DomainState struct {
	Count  int    `json:"count"`
	Digest string `json:"digest"`
}

// HouseholdState is a snapshot-consistent summary of revision and content markers across
// all household domains, suitable for incremental UI cache invalidation.
type HouseholdState struct {
	Digest            string           `json:"digest"`
	Budget            DomainState      `json:"budget"`
	Scenarios         DomainState      `json:"scenarios"`
	ScenarioRevisions map[string]int64 `json:"scenarioRevisions"`
	Accounts          DomainState      `json:"accounts"`
	AccountRevisions  map[string]int64 `json:"accountRevisions"`
	Quotes            DomainState      `json:"quotes"`
	Currency          DomainState      `json:"currency"`
	Reference         DomainState      `json:"reference"`
}

func hashDomain(tx household.Reader, collections ...string) (DomainState, error) {
	sum := sha256.New()
	count := 0
	for _, collection := range collections {
		rows, err := storage.Scan(tx, collection)
		if err != nil {
			return DomainState{}, err
		}
		for _, row := range rows {
			count++
			fmt.Fprintf(sum, "%s\x00%d\x00", collection, len(row.Parts))
			for _, part := range row.Parts {
				fmt.Fprintf(sum, "%d:%s\x00", len(part), part)
			}
			fmt.Fprintf(sum, "%d:", len(row.Value))
			sum.Write(row.Value)
			sum.Write([]byte{'\n'})
		}
	}
	return DomainState{Count: count, Digest: hex.EncodeToString(sum.Sum(nil))}, nil
}

// StateSummary reads deterministic revision and content markers across all household
// domains inside a single consistent snapshot transaction.
func (h *Household) StateSummary(ctx context.Context) (HouseholdState, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) (HouseholdState, error) {
		var err error
		state := HouseholdState{
			ScenarioRevisions: map[string]int64{},
			AccountRevisions:  map[string]int64{},
		}
		if state.Budget, err = hashDomain(tx, "budget"); err != nil {
			return HouseholdState{}, err
		}
		if state.Scenarios, err = hashDomain(tx, "scenario", "assumption", "account"); err != nil {
			return HouseholdState{}, err
		}
		headers, err := storage.ScenarioHeaders(tx, true)
		if err != nil {
			return HouseholdState{}, err
		}
		for _, header := range headers {
			state.ScenarioRevisions[header.ID] = header.Revision
		}
		if state.Accounts, err = hashDomain(tx, "inventory", "investflow"); err != nil {
			return HouseholdState{}, err
		}
		invRows, err := storage.Scan(tx, "inventory")
		if err != nil {
			return HouseholdState{}, err
		}
		for _, row := range invRows {
			var rec inventoryRecord
			if err := json.Unmarshal(row.Value, &rec); err != nil {
				return HouseholdState{}, err
			}
			if len(row.Parts) > 0 {
				state.AccountRevisions[row.Parts[0]] = rec.Revision
			}
		}
		if state.Quotes, err = hashDomain(tx, "quote"); err != nil {
			return HouseholdState{}, err
		}
		if state.Currency, err = hashDomain(tx, "currency"); err != nil {
			return HouseholdState{}, err
		}
		if state.Reference, err = hashDomain(tx, "reference"); err != nil {
			return HouseholdState{}, err
		}
		overall := sha256.New()
		fmt.Fprintf(overall, "budget=%s\nscenarios=%s\naccounts=%s\nquotes=%s\ncurrency=%s\nreference=%s\n",
			state.Budget.Digest, state.Scenarios.Digest, state.Accounts.Digest,
			state.Quotes.Digest, state.Currency.Digest, state.Reference.Digest)
		state.Digest = hex.EncodeToString(overall.Sum(nil))
		return state, nil
	})
}
