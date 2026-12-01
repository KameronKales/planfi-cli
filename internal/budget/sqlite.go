package budget

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

type store struct{ tx *sql.Tx }

type result struct {
	Values   [][]json.RawMessage
	Affected int64
}

var errDatabase = errors.New("invalid budget database contents")

// Each CLI invocation owns one transaction, including validation reads, edits
// and history triggers. SQLite serializes concurrent edits across processes.
func (s store) batch(ctx context.Context, queryRows bool, statements [][]any) ([]result, error) {
	results := make([]result, len(statements))
	for i, statement := range statements {
		query, args := statement[0].(string), statement[1:]
		if queryRows {
			rows, err := s.tx.QueryContext(ctx, query, args...)
			if err != nil {
				return nil, err
			}
			results[i].Values, err = readRows(rows)
			if err != nil {
				return nil, err
			}
		} else {
			res, err := s.tx.ExecContext(ctx, query, args...)
			if err != nil {
				return nil, err
			}
			results[i].Affected, err = res.RowsAffected()
			if err != nil {
				return nil, err
			}
		}
	}
	return results, nil
}

func readRows(rows *sql.Rows) ([][]json.RawMessage, error) {
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	values := make([]any, len(columns))
	refs := make([]any, len(columns))
	for i := range refs {
		refs[i] = &values[i]
	}
	var result [][]json.RawMessage
	for rows.Next() {
		if err := rows.Scan(refs...); err != nil {
			return nil, err
		}
		row := make([]json.RawMessage, len(columns))
		for i, v := range values {
			row[i], err = json.Marshal(v)
			if err != nil {
				return nil, err
			}
		}
		result = append(result, row)
	}
	return result, rows.Err()
}
