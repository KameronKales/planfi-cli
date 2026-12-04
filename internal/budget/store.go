package budget

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

type store struct{ tx storage.Reader }
type record struct {
	Revision string `json:"revision"`
	Payload  string `json:"payload"`
}

// ReimbursementRecord preserves the version used for optimistic writes.
type ReimbursementRecord struct {
	Revision string
	Document json.RawMessage
}

func SaveReimbursementRecord(ctx context.Context, tx storage.Writer, id, previous string, document json.RawMessage) error {
	_, err := (store{tx}).save(ctx, "@reimbursement/"+id, previous, document)
	return err
}

type planRow struct {
	id string
	record
}

type audit struct {
	At    int64   `json:"at_ms"`
	Actor string  `json:"actor"`
	ID    string  `json:"id"`
	Old   *string `json:"old_payload"`
	New   *string `json:"new_payload"`
}
type inception struct {
	Since int64 `json:"since_ms"`
}

func (s store) latest() (int64, int64, error) {
	rows, err := s.tx.Scan("v1/history", storage.ScanOptions{Reverse: true, Limit: 1})
	if err != nil || len(rows) == 0 {
		return 0, 0, err
	}
	seq, err := strconv.ParseInt(rows[0].Parts[0], 10, 64)
	if err != nil {
		return 0, 0, err
	}
	var event audit
	err = json.Unmarshal(rows[0].Value, &event)
	return seq, event.At, err
}
func (s store) rows() ([]planRow, error) {
	rows, err := storage.Scan(s.tx, "budget")
	if err != nil {
		return nil, err
	}
	input := make([]planRow, 0, len(rows))
	for _, r := range rows {
		var entry record
		if err := json.Unmarshal(r.Value, &entry); err != nil {
			return nil, err
		}
		input = append(input, planRow{r.Parts[0], entry})
	}
	return input, nil
}
func (s store) load(ctx context.Context) (Plan, error) {
	input, err := s.rows()
	if err != nil {
		return Plan{}, err
	}
	p, err := decodePlan(input)
	if err != nil {
		return p, err
	}
	p.cursor, _, err = s.latest()
	return p, err
}
func decodePlan(rows []planRow) (Plan, error) {
	p := Plan{Closes: []MonthClose{}, Allowances: []CardAllowance{}, Entries: []SavedEntry{}, Cards: []SavedCard{}}
	for _, row := range rows {
		id, rev, payload := row.id, row.Revision, row.Payload
		if claimID, ok := strings.CutPrefix(id, "@reimbursement/"); ok {
			if p.ReimbursementClaims == nil {
				p.ReimbursementClaims = make(map[string]ReimbursementRecord)
			}
			p.ReimbursementClaims[claimID] = ReimbursementRecord{Revision: rev, Document: json.RawMessage(payload)}
		} else if token, ok := strings.CutPrefix(id, "@bank-csv-reference/"); ok {
			var fitID string
			if err := json.Unmarshal([]byte(payload), &fitID); err != nil {
				return p, err
			}
			if p.CSVReferences == nil {
				p.CSVReferences = map[string]string{}
			}
			p.CSVReferences[token] = fitID
		} else if strings.HasPrefix(id, "@bank-correction/") {
			var b BankCorrection
			if err := json.Unmarshal([]byte(payload), &b); err != nil {
				return p, err
			}
			p.BankCorrections = append(p.BankCorrections, b)
		} else if strings.HasPrefix(id, "@bank-balance/") {
			var b BankLedgerBalance
			if err := json.Unmarshal([]byte(payload), &b); err != nil {
				return p, err
			}
			p.BankLedgerBalances = append(p.BankLedgerBalances, b)
		} else if strings.HasPrefix(id, "@bank-close/") {
			var b BankClose
			if err := json.Unmarshal([]byte(payload), &b); err != nil {
				return p, err
			}
			p.BankCloses = append(p.BankCloses, b)
		} else if strings.HasPrefix(id, "@bank/") {
			var posting BankPosting
			if err := json.Unmarshal([]byte(payload), &posting); err != nil {
				return p, err
			}
			posting.Revision = rev
			p.BankPostings = append(p.BankPostings, posting)
		} else if strings.HasPrefix(id, "@escrow/") {
			var d EscrowDisbursement
			if err := json.Unmarshal([]byte(payload), &d); err != nil {
				return p, err
			}
			d.Revision = rev
			p.EscrowDisbursements = append(p.EscrowDisbursements, d)
		} else if strings.HasPrefix(id, "@lender-loan/") {
			var loan LenderLoan
			if err := json.Unmarshal([]byte(payload), &loan); err != nil {
				return p, err
			}
			loan.Revision = rev
			p.LenderLoans = append(p.LenderLoans, loan)
		} else if strings.HasPrefix(id, "@spending-target/") {
			var target SpendingTarget
			if err := json.Unmarshal([]byte(payload), &target); err != nil {
				return p, err
			}
			target.Revision = rev
			p.SpendingTargets = append(p.SpendingTargets, target)
		} else if strings.HasPrefix(id, "@merchant-rule/") {
			var r MerchantRule
			if err := json.Unmarshal([]byte(payload), &r); err != nil {
				return p, err
			}
			r.Revision = rev
			p.MerchantRules = append(p.MerchantRules, r)
		} else if strings.HasPrefix(id, "@envelope/") {
			var m EnvelopeMove
			if err := json.Unmarshal([]byte(payload), &m); err != nil {
				return p, err
			}
			p.EnvelopeMoves = append(p.EnvelopeMoves, m)
		} else if strings.HasPrefix(id, "@transfer/") {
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
	return p, nil
}

// ErrRevisionConflict identifies a stale write or duplicate creation.
var ErrRevisionConflict = storage.ErrRevisionConflict

func (s store) save(ctx context.Context, id, previous string, value any) (string, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	var b [16]byte
	rand.Read(b[:])
	rev := hex.EncodeToString(b[:])
	item := record{rev, string(payload)}
	if err := s.change(id, previous, &item); err != nil {
		return "", err
	}
	return rev, nil
}

// Update serializes the complete validation and edit, including the audit row.
func (s store) change(id, previous string, next *record) error {
	w, ok := s.tx.(storage.Writer)
	if !ok {
		return errors.New("read-only household")
	}
	key := storage.K("budget", id)
	old, err := storage.Get[record](w, key)
	var before, after *string
	switch {
	case errors.Is(err, storage.ErrNotFound):
		if next == nil {
			return storage.ErrNotFound
		}
		if previous != "" {
			return ErrRevisionConflict
		}
	case err != nil:
		return err
	default:
		if previous == "" || old.Revision != previous {
			return ErrRevisionConflict
		}
		before = &old.Payload
	}
	if before == nil && id != "@cash" && !strings.HasPrefix(id, "@transfer/") {
		rows, err := storage.Scan(w, "budget")
		if err != nil {
			return err
		}
		count := 0
		for _, row := range rows {
			if row.Parts[0] != "@cash" && !strings.HasPrefix(row.Parts[0], "@transfer/") {
				count++
			}
		}
		if count >= 1000 {
			return contractjson.Invalid(errors.New("household supports at most 1000 Budget records"))
		}
	}
	since, err := storage.Get[inception](w, storage.K("start", "1"))
	if errors.Is(err, storage.ErrNotFound) {
		since.Since = time.Now().UnixMilli()
		err = storage.Put(w, storage.K("start", "1"), since)
	}
	if err != nil {
		return err
	}
	seq, last, err := s.latest()
	if err != nil {
		return err
	}
	if next == nil {
		err = w.Delete(key)
	} else {
		after = &next.Payload
		err = storage.Put(w, key, *next)
	}
	if err != nil {
		return err
	}
	return storage.Put(w, storage.K("history", fmt.Sprintf("%020d", seq+1)), audit{max(time.Now().UnixMilli(), since.Since, last), "local", id, before, after})
}
