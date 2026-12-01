package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

type Scenario struct {
	ID         string
	CashSource string
	Revision   int64
	Input      json.RawMessage
}

// Resolve chooses the default scenario, or the only imported scenario.
func Resolve(tx *sql.Tx, id string) (string, error) {
	if id != "" {
		return id, nil
	}
	var count int
	var first sql.NullString
	var hasDefault int
	if err := tx.QueryRow("SELECT count(*), min(id), count(*) FILTER (WHERE id='default') FROM scenario").Scan(&count, &first, &hasDefault); err != nil {
		return "", err
	}
	switch {
	case count == 0 || hasDefault > 0:
		return "default", nil
	case count == 1:
		return first.String, nil
	default:
		return "", errors.New("multiple scenarios available; use -plan ID (planfi data list shows IDs)")
	}
}

func Read(tx *sql.Tx, id string) (Scenario, error) {
	s := Scenario{ID: id}
	if err := tx.QueryRow("SELECT revision,coalesce(budget_cash_source,'') FROM scenario WHERE id=?", id).Scan(&s.Revision, &s.CashSource); err != nil {
		return s, err
	}
	rows, err := tx.Query(`SELECT field,value FROM scenario_assumption WHERE scenario_id=?
	UNION ALL SELECT kind,assumptions FROM scenario_account WHERE scenario_id=?`, id, id)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	fields := map[string]json.RawMessage{}
	for rows.Next() {
		var key string
		var raw []byte
		if err := rows.Scan(&key, &raw); err != nil {
			return s, err
		}
		fields[key] = raw
	}
	if err = rows.Err(); err != nil {
		return s, err
	}
	s.Input, err = json.Marshal(fields)
	return s, err
}

// Write creates a scenario at revision zero or replaces exactly the version read.
func Write(tx *sql.Tx, s Scenario, name string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(s.Input, &fields); err != nil {
		return err
	}
	if fields == nil {
		return errors.New("expected a plan object")
	}
	if s.Revision == 0 {
		if _, err := tx.Exec("INSERT INTO scenario(id,name) VALUES(?,?)", s.ID, name); err != nil {
			return fmt.Errorf("create scenario %q: %w", s.ID, err)
		}
	} else {
		res, err := tx.Exec("UPDATE scenario SET revision=revision+1,budget_cash_source=nullif(?,'') WHERE id=? AND revision=?", s.CashSource, s.ID, s.Revision)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return errors.New("scenario changed during edit; reopen it and retry")
		}
		for _, q := range []string{"DELETE FROM scenario_account WHERE scenario_id=?", "DELETE FROM scenario_assumption WHERE scenario_id=?"} {
			if _, err := tx.Exec(q, s.ID); err != nil {
				return err
			}
		}
	}
	for field, v := range fields {
		q := "INSERT INTO scenario_assumption(scenario_id,field,value) VALUES(?,?,?)"
		if field == "cash" || field == "stocks" {
			q = "INSERT INTO scenario_account(scenario_id,kind,assumptions) VALUES(?,?,?)"
		}
		if _, err := tx.Exec(q, s.ID, field, string(v)); err != nil {
			return err
		}
	}
	return nil
}
