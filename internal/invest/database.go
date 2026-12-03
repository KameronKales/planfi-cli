package invest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

type app struct {
	ctx    context.Context
	dbPath string
	mode   cli.Mode
}

func (a app) transaction(fn func(storage.Writer) error) error {
	return storage.Update(a.ctx, a.dbPath, fn)
}

func (a app) view(fn func(storage.Reader) error) error {
	db, err := storage.OpenStore(a.ctx, a.dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	return db.View(a.ctx, fn)
}
func (a app) load(id string, resolveCash bool) (storage.Scenario, error) {
	var s storage.Scenario
	err := a.view(func(tx storage.Reader) error {
		var err error
		s, err = resolvedScenario(tx, id, resolveCash)
		return err
	})
	return s, err
}

func resolvedScenario(tx storage.Reader, id string, resolveCash bool) (storage.Scenario, error) {
	return resolvedScenarioAt(tx, id, resolveCash, time.Now())
}

func resolvedScenarioAt(tx storage.Reader, id string, resolveCash bool, asOf time.Time) (storage.Scenario, error) {
	resolved, err := storage.Resolve(tx, id)
	if err != nil {
		return storage.Scenario{}, err
	}
	s, err := storage.Read(tx, resolved)
	if errors.Is(err, storage.ErrNotFound) && !errors.Is(err, storage.ErrScenarioArchived) {
		return s, &missingScenario{id: resolved}
	}
	if err != nil || !resolveCash {
		return s, err
	}
	if s.CashSource == "" {
		if err := checkBudgetSnapshot(tx, s); err != nil {
			return s, err
		}
		err = resolveBudgetExpenses(tx, &s)
		return s, err
	}
	obs, err := budget.CashAt(tx, s.CashSource, asOf)
	if err != nil {
		return s, fmt.Errorf("linked Budget cash (%s): %w", s.CashSource, err)
	}
	if err = applyCash(tx, &s, s.CashSource, obs); err == nil {
		err = resolveBudgetExpenses(tx, &s)
	}
	return s, err
}

func (a app) save(s storage.Scenario) error {
	return a.transaction(func(tx storage.Writer) error { return storage.Write(tx, s, s.ID) })
}

func legacyFile(name string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "planfi", name), nil
}

func (a app) checkLegacy(name string) error {
	if a.dbPath != "" || os.Getenv("PLANFI_DB") != "" {
		return nil
	}
	path, err := legacyFile(name)
	if err != nil {
		return err
	}
	if _, err = os.Stat(path); err == nil {
		return fmt.Errorf("existing %s found; run planfi data migrate to import your saved data", name)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (a app) checkLegacyPrices(tx storage.Reader) error {
	if a.dbPath != "" || os.Getenv("PLANFI_DB") != "" {
		return nil
	}
	rows, err := tx.Scan("v1/receipt", storage.ScanOptions{Prefix: []string{"prices"}, Limit: 1})
	if err != nil {
		return err
	}
	if len(rows) > 0 {
		return nil
	}
	return a.checkLegacy("prices.json")
}

type missingScenario struct{ id string }

func (e *missingScenario) Unwrap() error { return storage.ErrNotFound }

func (e *missingScenario) Error() string {
	return fmt.Sprintf("scenario %q was not found; use planfi data list to see saved IDs or planfi invest start to create a plan", e.id)
}

func (a app) plans() ([]model, error) {
	plans := []model{}
	err := a.view(func(tx storage.Reader) error {
		rows, err := storage.ScenarioHeaders(tx, false)
		if err != nil {
			return err
		}
		for _, r := range rows {
			plans = append(plans, model{ID: r.ID, Name: r.Name})
		}
		return nil
	})
	return plans, err
}

// EffectiveScenario resolves the cash source without loading unrelated market data.
func EffectiveScenario(tx storage.Reader, id string, asOf time.Time) (storage.Scenario, error) {
	return resolvedScenarioAt(tx, id, true, asOf)
}

// ForkScenario saves current assumptions and effective cash as an independent scenario.
// The caller owns the transaction and any optimistic source revision check.
func ForkScenario(tx storage.Writer, source, target string, asOf time.Time) error {
	original, err := resolvedScenarioAt(tx, source, true, asOf)
	if err != nil {
		return err
	}
	return storage.Write(tx, storage.Scenario{ID: target, Input: original.Input}, target)
}
