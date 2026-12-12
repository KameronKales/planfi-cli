package planning

import (
	"context"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// HouseholdIntegrityIssue identifies one invalid JSON payload, malformed key,
// or dangling cross-collection reference found during household verification.
type HouseholdIntegrityIssue struct {
	Code       string   `json:"code"`
	Collection string   `json:"collection"`
	Key        []string `json:"key"`
	Field      string   `json:"field,omitempty"`
	Target     string   `json:"target,omitempty"`
	TargetKey  string   `json:"targetKey,omitempty"`
	Message    string   `json:"message"`
}

// HouseholdVerification summarizes a read-only referential and JSON payload
// integrity check across all logical collections in one household snapshot.
type HouseholdVerification struct {
	Valid         bool                      `json:"valid"`
	SchemaVersion int                       `json:"schemaVersion"`
	Records       map[string]int64          `json:"records"`
	Issues        []HouseholdIntegrityIssue `json:"issues"`
}

// Verify checks JSON payload validity and cross-collection referential
// integrity across all logical collections inside a single read-only snapshot
// without mutating household state.
func (h *Household) Verify(ctx context.Context) (HouseholdVerification, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) (HouseholdVerification, error) {
		records, rawIssues, err := storage.VerifyReader(tx, storage.CurrentModel)
		if err != nil {
			return HouseholdVerification{}, err
		}
		issues := make([]HouseholdIntegrityIssue, len(rawIssues))
		for i, issue := range rawIssues {
			key := make([]string, len(issue.Key))
			copy(key, issue.Key)
			issues[i] = HouseholdIntegrityIssue{
				Code:       issue.Code,
				Collection: issue.Collection,
				Key:        key,
				Field:      issue.Field,
				Target:     issue.Target,
				TargetKey:  issue.TargetKey,
				Message:    issue.Message,
			}
		}
		return HouseholdVerification{
			Valid:         len(issues) == 0,
			SchemaVersion: storage.CurrentModel,
			Records:       records,
			Issues:        issues,
		}, nil
	})
}
