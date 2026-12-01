package budget

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

const planRows = "SELECT id,revision,payload FROM plan ORDER BY id"

func (s store) load(ctx context.Context) (Plan, error) {
	rows, err := s.batch(ctx, true, [][]any{{planRows}, {"SELECT coalesce(max(seq),0) FROM plan_history"}})
	if err != nil {
		return Plan{}, err
	}
	p, err := decodePlan(rows[0].Values)
	if err != nil {
		return Plan{}, err
	}
	if len(rows[1].Values) != 1 || len(rows[1].Values[0]) != 1 {
		return Plan{}, errDatabase
	}
	err = json.Unmarshal(rows[1].Values[0][0], &p.cursor)
	return p, err
}
func decodePlan(rows [][]json.RawMessage) (Plan, error) {
	p := Plan{Closes: []MonthClose{}, Allowances: []CardAllowance{}, Entries: []SavedEntry{}, Cards: []SavedCard{}}
	var revisions []string
	for _, row := range rows {
		var id, rev, payload string
		if len(row) != 3 || json.Unmarshal(row[0], &id) != nil || json.Unmarshal(row[1], &rev) != nil || json.Unmarshal(row[2], &payload) != nil {
			return p, errors.New("invalid stored record")
		}
		revisions = append(revisions, rev)
		if strings.HasPrefix(id, "@transfer/") {
			var t Transfer
			if err := json.Unmarshal([]byte(payload), &t); err != nil {
				return p, err
			}
			p.Transfers = append(p.Transfers, t)
		} else if strings.HasPrefix(id, "@close/") {
			var c MonthClose
			if err := json.Unmarshal([]byte(payload), &c); err != nil {
				return p, err
			}
			c.Revision = rev
			p.Closes = append(p.Closes, c)
		} else if strings.HasPrefix(id, "@allowance/") {
			var a CardAllowance
			if err := json.Unmarshal([]byte(payload), &a); err != nil {
				return p, err
			}
			a.Revision = rev
			p.Allowances = append(p.Allowances, a)
		} else if id == "@cash" {
			b := SavedBalance{Revision: rev}
			if err := json.Unmarshal([]byte(payload), &b.Balance); err != nil {
				return p, err
			}
			p.Balance = &b
		} else if strings.HasPrefix(id, "@card/") {
			c := SavedCard{Revision: rev}
			if err := json.Unmarshal([]byte(payload), &c.Card); err != nil {
				return p, err
			}
			p.Cards = append(p.Cards, c)
		} else {
			var e SavedEntry
			if err := json.Unmarshal([]byte(payload), &e); err != nil {
				return p, err
			}
			e.Revision = rev
			p.Entries = append(p.Entries, e)
		}
	}
	p.snapshot = strings.Join(revisions, ",")
	return p, nil
}

// ErrRevisionConflict identifies a stale write or duplicate creation.
var ErrRevisionConflict = errors.New("record changed or already exists; list the plan and use its current revision")

func (s store) save(ctx context.Context, id, previous string, value any) (string, error) {
	return s.saveSnapshot(ctx, id, previous, value, nil)
}
func (s store) saveSnapshot(ctx context.Context, id, previous string, value any, snapshot *string) (string, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	var b [16]byte
	rand.Read(b[:])
	rev := hex.EncodeToString(b[:])
	var query string
	var args []any
	if previous == "" {
		query = "INSERT INTO plan(id,revision,payload) SELECT ?,?,? WHERE (?='@cash' OR ? LIKE '@transfer/%' OR (SELECT count(*) FROM plan WHERE id!='@cash' AND id NOT LIKE '@transfer/%')<1000)"
		args = []any{id, rev, string(payload), id, id}
	} else {
		query = "UPDATE plan SET revision=?,payload=? WHERE id=? AND revision=?"
		args = []any{rev, string(payload), id, previous}
	}
	if snapshot != nil {
		query += " AND (SELECT COALESCE(group_concat(revision,','),'') FROM (SELECT revision FROM plan ORDER BY id))=?"
		args = append(args, *snapshot)
	}
	if previous == "" {
		query += " ON CONFLICT(id) DO NOTHING"
	}
	r, err := s.edit(ctx, query, args...)
	if err != nil {
		return "", err
	}
	if r.Affected != 1 {
		return "", ErrRevisionConflict
	}
	return rev, nil
}
