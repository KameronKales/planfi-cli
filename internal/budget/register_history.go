package budget

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// AuditPosition identifies a committed Budget audit watermark. Checkpoint
// detects incompatible histories after restore; callers also scope it to an account.
type AuditPosition struct {
	Sequence   int64
	Checkpoint string
}

// Digest the complete ordered prefix. In a restored or forked store, two
// histories can have the same last event after entirely different postings.
// Length framing distinguishes arbitrary JSON payloads and the per-event key.
func registerHistory(tx storage.Reader, after *AuditPosition) (end AuditPosition, originals map[string]*string, err error) {
	originals = map[string]*string{}
	options := storage.ScanOptions{Limit: 256}
	digest := sha256.New()
	matched := after == nil || *after == (AuditPosition{})
	for {
		batch, err := tx.Scan("v1/history", options)
		if err != nil {
			return end, nil, err
		}
		for _, row := range batch {
			sequence, err := strconv.ParseInt(row.Parts[0], 10, 64)
			if err != nil {
				return end, nil, err
			}
			end.Sequence = sequence
			digest.Write(binary.BigEndian.AppendUint64(nil, uint64(sequence)))
			digest.Write(binary.BigEndian.AppendUint64(nil, uint64(len(row.Value))))
			digest.Write(row.Value)
			if after != nil && after.Sequence == sequence {
				matched = hex.EncodeToString(digest.Sum(nil)) == after.Checkpoint
			}
			// The first change to each record contains its payload at the
			// cursor. Later events for that record are already coalesced.
			if after != nil && sequence > after.Sequence {
				var event audit
				if err := json.Unmarshal(row.Value, &event); err != nil {
					return end, nil, err
				}
				if _, seen := originals[event.ID]; !seen {
					originals[event.ID] = event.Old
				}
			}

		}
		if len(batch) < options.Limit {
			break
		}
		options.After = batch[len(batch)-1].Parts
	}
	if !matched {
		return end, nil, contractjson.At("cursor", errors.New("cursor is outside this household history; request a fresh snapshot"))
	}
	if end.Sequence != 0 {
		end.Checkpoint = hex.EncodeToString(digest.Sum(nil))
	}
	return end, originals, nil
}

// RegisterStates reconstructs the previous projection in the same committed
// snapshot as the current one. Older audit rows omit revisions. A touched old
// row is given an empty revision, forcing an upsert with its current write token.
func RegisterStates(tx storage.Reader, after *AuditPosition) (current Plan, old *Plan, end AuditPosition, err error) {
	s := store{tx}
	end, originals, err := registerHistory(tx, after)
	if err != nil {
		return current, nil, end, err
	}
	if after != nil && *after == end {
		return current, &current, end, nil
	}
	rows, err := s.rows()
	if err != nil {
		return current, nil, end, err
	}
	current, err = decodePlan(rows)
	if err != nil || after == nil {
		return current, nil, end, err
	}
	records := make(map[string]record, len(rows))
	for _, row := range rows {
		records[row.id] = row.record
	}
	for id, original := range originals {
		if original == nil {
			delete(records, id)
		} else {
			records[id] = record{Payload: *original}
		}
	}
	prior := make([]planRow, 0, len(records))
	for id, r := range records {
		prior = append(prior, planRow{id, r})
	}
	before, err := decodePlan(prior)
	return current, &before, end, err
}
