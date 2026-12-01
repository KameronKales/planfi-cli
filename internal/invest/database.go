package invest

import (
	"context"
	"database/sql"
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
	dbPath string
	mode   cli.Mode
}

func (a app) transaction(fn func(*sql.Tx) error) error {
	ctx := context.Background()
	db, err := storage.Open(ctx, a.dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (a app) load(id string, resolveCash bool) (storage.Scenario, error) {
	var s storage.Scenario
	err := a.transaction(func(tx *sql.Tx) error {
		var err error
		s, err = resolvedScenario(tx, id, resolveCash)
		return err
	})
	return s, err
}

func resolvedScenario(tx *sql.Tx, id string, resolveCash bool) (storage.Scenario, error) {
	resolved, err := storage.Resolve(tx, id)
	if err != nil {
		return storage.Scenario{}, err
	}
	s, err := storage.Read(tx, resolved)
	if errors.Is(err, sql.ErrNoRows) {
		return s, &missingScenario{id: resolved}
	}
	if err != nil || !resolveCash {
		return s, err
	}
	if s.CashSource == "" {
		return s, checkBudgetSnapshot(tx, s)
	}
	obs, err := budget.CashAt(tx, s.CashSource, time.Now())
	if err != nil {
		return s, fmt.Errorf("linked Budget cash (%s): %w", s.CashSource, err)
	}
	err = applyCash(tx, &s, s.CashSource, obs)
	return s, err
}

func (a app) save(s storage.Scenario) error {
	return a.transaction(func(tx *sql.Tx) error { return storage.Write(tx, s, s.ID) })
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

func (a app) checkLegacyPrices(tx *sql.Tx) error {
	if a.dbPath != "" || os.Getenv("PLANFI_DB") != "" {
		return nil
	}
	var imported bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM import_receipt WHERE kind='prices')").Scan(&imported); err != nil {
		return err
	}
	if imported {
		return nil
	}
	return a.checkLegacy("prices.json")
}

type missingScenario struct{ id string }

func (e *missingScenario) Unwrap() error { return sql.ErrNoRows }

func (e *missingScenario) Error() string {
	return fmt.Sprintf("scenario %q was not found; use planfi data list to see saved IDs or planfi invest start to create a plan", e.id)
}

func (a app) plans() ([]model, error) {
	plans := []model{}
	err := a.transaction(func(tx *sql.Tx) error {
		rows, err := tx.Query("SELECT id,name FROM scenario ORDER BY id")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m model
			if err := rows.Scan(&m.ID, &m.Name); err != nil {
				return err
			}
			plans = append(plans, m)
		}
		return rows.Err()
	})
	return plans, err
}
