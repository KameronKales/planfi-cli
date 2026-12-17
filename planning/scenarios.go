package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// ScenarioInfo describes one saved scenario. Revision is scoped to this scenario.
type ScenarioInfo struct {
	Scenario         string   `json:"scenario"`
	Name             string   `json:"name"`
	Revision         Revision `json:"revision"`
	Archived         bool     `json:"archived"`
	BudgetCashSource string   `json:"budgetCashSource,omitempty"`
}

type ScenarioRecord struct {
	ScenarioInfo
	Plan Plan `json:"plan"`
}

func scenarioInfo(id string, h storage.ScenarioHeader) ScenarioInfo {
	info := ScenarioInfo{Scenario: id, Name: h.Name, Revision: RevisionFromInt64(h.Revision), Archived: h.ArchivedAt != nil}
	if h.CashSource != nil {
		info.BudgetCashSource = *h.CashSource
	}
	return info
}

func validScenarioID(id string) error {
	if strings.TrimSpace(id) == "" || strings.ContainsRune(id, 0) {
		return contractjson.Invalid(errors.New("supply a nonempty scenario ID without NUL"))
	}
	return nil
}

func decodeStoredPlan(input json.RawMessage) (Plan, error) {
	wire, err := planwire.FromEngine(input)
	if err != nil {
		return Plan{}, err
	}
	var plan Plan
	err = json.Unmarshal(wire, &plan)
	return plan, err
}

// ListScenarios lists saved scenarios in ID order. Set includeArchived to include read-only scenarios.
func (h *Household) ListScenarios(ctx context.Context, includeArchived bool) ([]ScenarioInfo, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]ScenarioInfo, error) {
		headers, err := storage.ScenarioHeaders(tx, includeArchived)
		if err != nil {
			return nil, err
		}
		out := make([]ScenarioInfo, 0, len(headers))
		for _, header := range headers {
			out = append(out, scenarioInfo(header.ID, header.ScenarioHeader))
		}
		return out, nil
	})
}

// GetScenario returns stored editable assumptions, including the independent cash value when Budget is linked.
// Archived scenarios remain readable by ID.
func (h *Household) GetScenario(ctx context.Context, id string) (ScenarioRecord, error) {
	if err := validScenarioID(id); err != nil {
		return ScenarioRecord{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (ScenarioRecord, error) {
		header, err := storage.Get[storage.ScenarioHeader](tx, storage.K("scenario", id))
		if err != nil {
			return ScenarioRecord{}, err
		}
		s, err := storage.ReadWithHeader(tx, id, header)
		if err != nil {
			return ScenarioRecord{}, err
		}
		plan, err := decodeStoredPlan(s.Input)
		return ScenarioRecord{ScenarioInfo: scenarioInfo(id, header), Plan: plan}, err
	})
}

// ExtractScenario returns a portable active plan with any linked Budget cash resolved and frozen.
func (h *Household) ExtractScenario(ctx context.Context, id string) (Plan, error) {
	if err := validScenarioID(id); err != nil {
		return Plan{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (Plan, error) {
		s, err := invest.EffectiveScenario(tx, id, time.Now().UTC())
		if err != nil {
			return Plan{}, err
		}
		return decodeStoredPlan(s.Input)
	})
}

func scenarioAtRevision(tx household.Reader, id string, revision Revision) (storage.ScenarioHeader, error) {
	if err := validScenarioID(id); err != nil {
		return storage.ScenarioHeader{}, err
	}
	if err := validateRequiredCounterRevision("revision", revision); err != nil {
		return storage.ScenarioHeader{}, err
	}
	header, err := storage.Get[storage.ScenarioHeader](tx, storage.K("scenario", id))
	if err != nil {
		return header, err
	}
	if revision != RevisionFromInt64(header.Revision) {
		return header, fmt.Errorf("%w: scenario %q is now revision %s", ErrRevisionConflict, id, RevisionFromInt64(header.Revision))
	}
	if header.ArchivedAt != nil {
		return header, fmt.Errorf("%w: scenario %q is archived", ErrScenarioNotFound, id)
	}
	return header, nil
}

// ForkScenario freezes the source's effective cash and creates an independent scenario at revision "1".
// Editing the source or its Budget balance cannot rewrite the fork.
func (h *Household) ForkScenario(ctx context.Context, source, target string, revision Revision) (ScenarioInfo, error) {
	if err := validScenarioID(target); err != nil {
		return ScenarioInfo{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (ScenarioInfo, error) {
		if _, err := scenarioAtRevision(tx, source, revision); err != nil {
			return ScenarioInfo{}, err
		}
		if err := invest.ForkScenario(tx, source, target, time.Now().UTC()); err != nil {
			return ScenarioInfo{}, err
		}
		return ScenarioInfo{Scenario: target, Name: target, Revision: RevisionFromInt64(1)}, nil
	})
}

// EditScenario changes a canonical field at a dotted path, including array positions such as earners.0.retirementAge.
// Pass the appropriate Go value (USD for money) or json.RawMessage containing its canonical form.
func (h *Household) EditScenario(ctx context.Context, id string, revision Revision, path string, value any) (ScenarioInfo, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return ScenarioInfo{}, contractjson.Invalid(err)
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (ScenarioInfo, error) {
		header, err := scenarioAtRevision(tx, id, revision)
		if err != nil {
			return ScenarioInfo{}, err
		}
		s, err := storage.ReadWithHeader(tx, id, header)
		if err != nil {
			return ScenarioInfo{}, err
		}
		wire, err := planwire.FromEngine(s.Input)
		if err != nil {
			return ScenarioInfo{}, err
		}
		s.Input, err = invest.EditPlanField(wire, path, raw)
		if err != nil {
			return ScenarioInfo{}, err
		}
		if err := storage.Write(tx, s, ""); err != nil {
			return ScenarioInfo{}, err
		}
		header.Revision++
		return scenarioInfo(id, header), nil
	})
}

// ArchiveScenario hides the scenario from active selection, preserving its inputs and history.
func (h *Household) ArchiveScenario(ctx context.Context, id string, revision Revision) (ScenarioInfo, error) {
	return transaction(ctx, h.db.Update, func(tx household.Writer) (ScenarioInfo, error) {
		header, err := scenarioAtRevision(tx, id, revision)
		if err != nil {
			return ScenarioInfo{}, err
		}
		prior := header
		inputJSON, err := storage.ScenarioInputJSON(tx, id)
		if err != nil {
			return ScenarioInfo{}, err
		}
		nowTime := time.Now().UTC()
		archivedAt := nowTime.Format(time.RFC3339Nano)
		header.ArchivedAt = &archivedAt
		header.Revision++
		payloadBytes, err := json.Marshal(storage.ScenarioRevisionPayload{
			Name:       header.Name,
			CashSource: header.CashSource,
			ArchivedAt: header.ArchivedAt,
			Input:      inputJSON,
		})
		if err != nil {
			return ScenarioInfo{}, err
		}
		currentBytes, err := json.Marshal(header)
		if err != nil {
			return ScenarioInfo{}, err
		}
		if err := storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  "v1/scenario",
			RevisionCollection: "v1/scenario_rev",
			EntityParts:        []string{id},
			CurrentValue:       currentBytes,
			SchemaVersion:      1,
			Revision:           header.Revision,
			EffectiveAt:        archivedAt[:10],
			RecordedAt:         nowTime,
			Payload:            payloadBytes,
			SeedPrior: func(tx household.Writer) error {
				return storage.SeedPriorScenario(tx, id, prior)
			},
		}); err != nil {
			return ScenarioInfo{}, err
		}
		return scenarioInfo(id, header), nil
	})
}

// CompareScenarios projects two active scenarios from a single snapshot of household and market data.
func (h *Household) CompareScenarios(ctx context.Context, baseline, alternative string, months int) (ForecastComparison, error) {
	if err := validScenarioID(baseline); err != nil {
		return ForecastComparison{}, err
	}
	if err := validScenarioID(alternative); err != nil {
		return ForecastComparison{}, err
	}
	if err := validateMonths(months); err != nil {
		return ForecastComparison{}, err
	}
	asOf := time.Now().UTC()
	snapshots, err := transaction(ctx, h.db.View, func(tx household.Reader) ([2]invest.ForecastInputs, error) {
		var inputs [2]invest.ForecastInputs
		for i, id := range []string{baseline, alternative} {
			s, err := invest.ScenarioInputs(tx, h.path, id, asOf, nil)
			if err != nil {
				return inputs, err
			}
			s.History.AsOf = asOf
			inputs[i] = s
		}
		return inputs, nil
	})
	if err != nil {
		return ForecastComparison{}, err
	}
	var rows [2][]MonthBalance
	for i, s := range snapshots {
		rows[i], err = project(ctx, s.Scenario.Input, months, s.History)
		if err != nil {
			return ForecastComparison{}, err
		}
	}
	return CompareForecasts(rows[0], rows[1])
}
