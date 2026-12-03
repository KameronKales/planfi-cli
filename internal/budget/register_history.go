package budget

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// AuditPosition identifies a committed Budget audit watermark. Checkpoint
// detects incompatible histories after restore; callers also scope it to an account.
type AuditPosition struct {
	Sequence   int64
	Checkpoint string
}

func auditPosition(tx storage.Reader, sequence int64) (AuditPosition, error) {
	position := AuditPosition{Sequence: sequence}
	if sequence == 0 {
		return position, nil
	}
	raw, err := tx.Get(storage.K("history", fmt.Sprintf("%020d", sequence)))
	if err != nil {
		return position, err
	}
	sum := sha256.Sum256(raw)
	position.Checkpoint = hex.EncodeToString(sum[:])
	return position, nil
}

// RegisterStates reconstructs the previous projection in the same committed
// snapshot as the current one. Older audit rows omit revisions. A touched old
// row is given an empty revision, forcing an upsert with its current write token.
func RegisterStates(tx storage.Reader, after *AuditPosition) (current Plan, old *Plan, end AuditPosition, err error) {
	s := store{tx}
	latest, _, err := s.latest()
	if err != nil {
		return current, nil, end, err
	}
	end, err = auditPosition(tx, latest)
	if err != nil {
		return current, nil, end, err
	}
	if after != nil {
		if after.Sequence < 0 || after.Sequence > latest {
			return current, nil, end, contractjson.At("cursor", errors.New("cursor is outside this household history; request a fresh snapshot"))
		}
		check, err := auditPosition(tx, after.Sequence)
		if err != nil {
			return current, nil, end, err
		}
		if check != *after {
			return current, nil, end, contractjson.At("cursor", errors.New("cursor refers to a different household history; request a fresh snapshot"))
		}
		if *after == end {
			return current, &current, end, nil
		}
	}
	rows, err := s.rows()
	if err != nil {
		return current, nil, end, err
	}
	current, err = decodePlan(rows)
	if err != nil || after == nil {
		return current, nil, end, err
	}
	events, err := tx.Scan("v1/history", storage.ScanOptions{After: []string{fmt.Sprintf("%020d", after.Sequence)}})
	if err != nil {
		return current, nil, end, err
	}
	records := make(map[string]record, len(rows))
	for _, row := range rows {
		records[row.id] = row.record
	}
	for j := len(events) - 1; j >= 0; j-- {
		var event audit
		if err := json.Unmarshal(events[j].Value, &event); err != nil {
			return current, nil, end, err
		}
		if event.Old == nil {
			delete(records, event.ID)
		} else {
			records[event.ID] = record{Payload: *event.Old}
		}
	}
	prior := make([]planRow, 0, len(records))
	for id, r := range records {
		prior = append(prior, planRow{id, r})
	}
	before, err := decodePlan(prior)
	return current, &before, end, err
}
