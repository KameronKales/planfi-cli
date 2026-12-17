package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	hsaReceiptCollection         = "hsareceipt"
	hsaReceiptCurrentCollection  = "v1/hsareceipt"
	hsaReceiptRevisionCollection = "v1/hsareceipt_rev"
)

// HSAReceipt records a saved qualified medical expense (QME) receipt in a
// household HSA shoebox ledger under IRC §223(d)(2).
type HSAReceipt struct {
	ID               string `json:"id"`
	HSAAccountID     string `json:"hsaAccountId"`
	ServiceDate      string `json:"serviceDate"`
	Provider         string `json:"provider"`
	Description      string `json:"description,omitempty"`
	Amount           USD    `json:"amount"`
	ReimbursedAmount USD    `json:"reimbursedAmount,omitempty"`
	ReimbursedOn     string `json:"reimbursedOn,omitempty"`
	Archived         bool   `json:"archived,omitempty"`
}

func (r *HSAReceipt) UnmarshalJSON(raw []byte) error {
	type wire HSAReceipt
	return contractjson.Object(raw, (*wire)(r))
}

// SaveHSAReceiptRequest creates or updates a household HSA receipt with
// optimistic revision locking. An empty revision creates a new receipt at
// revision "1"; a non-empty revision must match the stored revision.
type SaveHSAReceiptRequest struct {
	Receipt  HSAReceipt `json:"receipt"`
	Revision Revision   `json:"revision,omitempty"`
}

func (q *SaveHSAReceiptRequest) UnmarshalJSON(raw []byte) error {
	type wire SaveHSAReceiptRequest
	return contractjson.Object(raw, (*wire)(q))
}

// HSAReceiptRecord pairs a stored HSA QME receipt with its monotonic revision
// and derived unreimbursed amount (amount minus reimbursedAmount).
type HSAReceiptRecord struct {
	Receipt            HSAReceipt `json:"receipt"`
	Revision           Revision   `json:"revision"`
	UnreimbursedAmount USD        `json:"unreimbursedAmount"`
}

func (r *HSAReceiptRecord) UnmarshalJSON(raw []byte) error {
	type wire HSAReceiptRecord
	return contractjson.Object(raw, (*wire)(r))
}

// HSAReceiptFilter filters saved HSA receipts returned by ListHSAReceipts.
type HSAReceiptFilter struct {
	HSAAccountID     string `json:"hsaAccountId,omitempty"`
	UnreimbursedOnly bool   `json:"unreimbursedOnly,omitempty"`
	IncludeArchived  bool   `json:"includeArchived,omitempty"`
}

func (f *HSAReceiptFilter) UnmarshalJSON(raw []byte) error {
	type wire HSAReceiptFilter
	return contractjson.Object(raw, (*wire)(f))
}

type hsaReceiptStoredRecord struct {
	Revision int64  `json:"revision"`
	Document string `json:"receipt_json"`
}

func normalizeAndValidateHSAReceipt(r HSAReceipt) (HSAReceipt, USD, error) {
	if !equitySlugRe.MatchString(r.ID) {
		return HSAReceipt{}, USD{}, contractjson.At("id", errors.New("id must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	if !inventoryLabel(r.HSAAccountID) {
		return HSAReceipt{}, USD{}, contractjson.At("hsaAccountId", errors.New("supply a nonempty HSA account ID without surrounding whitespace or control characters"))
	}
	if _, err := parseStrictISODate(r.ServiceDate); err != nil {
		return HSAReceipt{}, USD{}, contractjson.At("serviceDate", err)
	}
	provider, err := normalizeEquityText(r.Provider, true, 120)
	if err != nil {
		return HSAReceipt{}, USD{}, contractjson.At("provider", err)
	}
	description, err := normalizeEquityText(r.Description, false, 240)
	if err != nil {
		return HSAReceipt{}, USD{}, contractjson.At("description", err)
	}
	if r.Amount.Cents() <= 0 {
		return HSAReceipt{}, USD{}, contractjson.At("amount", errors.New("amount must be greater than zero"))
	}
	if r.ReimbursedAmount.Cents() < 0 {
		return HSAReceipt{}, USD{}, contractjson.At("reimbursedAmount", errors.New("reimbursedAmount must be nonnegative"))
	}
	if r.ReimbursedAmount.Cents() > r.Amount.Cents() {
		return HSAReceipt{}, USD{}, contractjson.At("reimbursedAmount", errors.New("reimbursedAmount cannot exceed amount"))
	}
	if r.ReimbursedOn != "" {
		if _, err := parseStrictISODate(r.ReimbursedOn); err != nil {
			return HSAReceipt{}, USD{}, contractjson.At("reimbursedOn", err)
		}
		if r.ReimbursedAmount.Cents() == 0 {
			return HSAReceipt{}, USD{}, contractjson.At("reimbursedOn", errors.New("reimbursedOn requires a positive reimbursedAmount"))
		}
		if r.ReimbursedOn < r.ServiceDate {
			return HSAReceipt{}, USD{}, contractjson.At("reimbursedOn", errors.New("reimbursedOn cannot precede serviceDate"))
		}
	}
	normalized := HSAReceipt{
		ID:               r.ID,
		HSAAccountID:     r.HSAAccountID,
		ServiceDate:      r.ServiceDate,
		Provider:         provider,
		Description:      description,
		Amount:           r.Amount,
		ReimbursedAmount: r.ReimbursedAmount,
		ReimbursedOn:     r.ReimbursedOn,
		Archived:         r.Archived,
	}
	unreimbursed := USDFromCents(normalized.Amount.Cents() - normalized.ReimbursedAmount.Cents())
	return normalized, unreimbursed, nil
}

func (r hsaReceiptStoredRecord) decode(id string) (HSAReceiptRecord, error) {
	if r.Revision <= 0 {
		return HSAReceiptRecord{}, errors.New("invalid stored HSA receipt revision")
	}
	var receipt HSAReceipt
	if err := json.Unmarshal([]byte(r.Document), &receipt); err != nil {
		return HSAReceiptRecord{}, err
	}
	if receipt.ID != id {
		return HSAReceiptRecord{}, errors.New("invalid stored HSA receipt identity")
	}
	normalized, unreimbursed, err := normalizeAndValidateHSAReceipt(receipt)
	if err != nil {
		return HSAReceiptRecord{}, err
	}
	return HSAReceiptRecord{
		Receipt:            normalized,
		Revision:           RevisionFromInt64(r.Revision),
		UnreimbursedAmount: unreimbursed,
	}, nil
}

func (f HSAReceiptFilter) matches(rec HSAReceiptRecord) bool {
	if rec.Receipt.Archived && !f.IncludeArchived {
		return false
	}
	if f.HSAAccountID != "" && rec.Receipt.HSAAccountID != f.HSAAccountID {
		return false
	}
	if f.UnreimbursedOnly && rec.UnreimbursedAmount.Cents() == 0 {
		return false
	}
	return true
}

// SaveHSAReceipt creates or updates a household HSA qualified medical expense
// receipt using optimistic revision locking. The referenced HSA account must
// exist, be active with kind "hsa", declare an openedOn establishment date, and
// satisfy serviceDate >= account.openedOn under IRC §223(d)(2). Archived
// receipts cannot be edited via SaveHSAReceipt.
func (h *Household) SaveHSAReceipt(ctx context.Context, req SaveHSAReceiptRequest) (HSAReceiptRecord, error) {
	if err := validateCreateOrEditCounterRevision("revision", req.Revision); err != nil {
		return HSAReceiptRecord{}, err
	}
	if req.Receipt.Archived {
		return HSAReceiptRecord{}, contractjson.At("receipt", contractjson.At("archived", errors.New("archived is read-only on save; use archive-hsa-receipt")))
	}
	receipt, unreimbursed, err := normalizeAndValidateHSAReceipt(req.Receipt)
	if err != nil {
		return HSAReceiptRecord{}, contractjson.At("receipt", err)
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return HSAReceiptRecord{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (HSAReceiptRecord, error) {
		key := storage.K(hsaReceiptCollection, receipt.ID)
		old, err := storage.Get[hsaReceiptStoredRecord](tx, key)
		if err != nil && !errors.Is(err, household.ErrNotFound) {
			return HSAReceiptRecord{}, err
		}
		nextRev, err := checkCreateOrEditCounterRevision("revision", req.Revision, old.Revision)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				if old.Revision == 0 {
					return HSAReceiptRecord{}, fmt.Errorf("%w: HSA receipt %q does not exist", ErrRevisionConflict, receipt.ID)
				}
				return HSAReceiptRecord{}, fmt.Errorf("%w: HSA receipt %q is at revision %s", ErrRevisionConflict, receipt.ID, RevisionFromInt64(old.Revision))
			}
			return HSAReceiptRecord{}, err
		}
		var priorReimbursedOn string
		if old.Revision > 0 {
			prior, err := old.decode(receipt.ID)
			if err != nil {
				return HSAReceiptRecord{}, err
			}
			if prior.Receipt.Archived {
				return HSAReceiptRecord{}, contractjson.At("receipt", contractjson.At("id", fmt.Errorf("cannot edit archived HSA receipt %q", receipt.ID)))
			}
			priorReimbursedOn = prior.Receipt.ReimbursedOn
		}
		detail, err := readInvestmentAccount(tx, receipt.HSAAccountID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return HSAReceiptRecord{}, &locatedError{
					pointer: "/receipt/hsaAccountId",
					cause:   fmt.Errorf("hsa account %q: %w", receipt.HSAAccountID, household.ErrNotFound),
				}
			}
			return HSAReceiptRecord{}, err
		}
		if detail.Account.Archived {
			return HSAReceiptRecord{}, contractjson.At("receipt", contractjson.At("hsaAccountId", fmt.Errorf("HSA account %q is archived", receipt.HSAAccountID)))
		}
		if detail.Account.Kind != "hsa" {
			return HSAReceiptRecord{}, contractjson.At("receipt", contractjson.At("hsaAccountId", fmt.Errorf("investment account %q has kind %q; supply an account with kind \"hsa\"", receipt.HSAAccountID, detail.Account.Kind)))
		}
		if detail.Account.OpenedOn == "" {
			return HSAReceiptRecord{}, contractjson.At("receipt", contractjson.At("hsaAccountId", fmt.Errorf("HSA account %q is missing openedOn establishment date required by IRC §223(d)(2)", receipt.HSAAccountID)))
		}
		if receipt.ServiceDate < detail.Account.OpenedOn {
			return HSAReceiptRecord{}, contractjson.At("receipt", contractjson.At("serviceDate", fmt.Errorf("serviceDate %s precedes HSA account %q establishment date %s (IRC §223(d)(2))", receipt.ServiceDate, receipt.HSAAccountID, detail.Account.OpenedOn)))
		}

		stored := hsaReceiptStoredRecord{Revision: nextRev, Document: string(raw)}
		currentBytes, err := json.Marshal(stored)
		if err != nil {
			return HSAReceiptRecord{}, err
		}
		now := time.Now().UTC()
		effectiveAt := receipt.ServiceDate
		var seedPrior func(tx household.Writer) error
		if old.Revision > 0 {
			if receipt.ReimbursedOn != "" && receipt.ReimbursedOn != priorReimbursedOn {
				effectiveAt = receipt.ReimbursedOn
			} else {
				effectiveAt = now.Format("2006-01-02")
			}
			prevRev, prevDoc := old.Revision, old.Document
			seedPrior = func(tx household.Writer) error {
				return storage.SeedPriorDocument(tx, "hsareceipt_rev", receipt.ID, prevRev, prevDoc, "serviceDate")
			}
		}
		if err := storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  hsaReceiptCurrentCollection,
			RevisionCollection: hsaReceiptRevisionCollection,
			EntityParts:        []string{receipt.ID},
			CurrentValue:       currentBytes,
			SchemaVersion:      1,
			Revision:           nextRev,
			EffectiveAt:        effectiveAt,
			RecordedAt:         now,
			Payload:            raw,
			SeedPrior:          seedPrior,
		}); err != nil {
			return HSAReceiptRecord{}, err
		}
		return HSAReceiptRecord{
			Receipt:            receipt,
			Revision:           RevisionFromInt64(nextRev),
			UnreimbursedAmount: unreimbursed,
		}, nil
	})
}

// ListHSAReceipts lists saved household HSA receipts sorted by ascending ID.
// Archived receipts are hidden unless IncludeArchived is true.
func (h *Household) ListHSAReceipts(ctx context.Context, filter HSAReceiptFilter) ([]HSAReceiptRecord, error) {
	if filter.HSAAccountID != "" && !inventoryLabel(filter.HSAAccountID) {
		return nil, contractjson.At("hsaAccountId", errors.New("supply a nonempty HSA account ID without surrounding whitespace or control characters"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]HSAReceiptRecord, error) {
		rows, err := storage.Scan(tx, hsaReceiptCollection)
		if err != nil {
			return nil, err
		}
		out := []HSAReceiptRecord{}
		for _, row := range rows {
			var stored hsaReceiptStoredRecord
			if err := json.Unmarshal(row.Value, &stored); err != nil {
				return nil, err
			}
			rec, err := stored.decode(row.Parts[0])
			if err != nil {
				return nil, err
			}
			if filter.matches(rec) {
				out = append(out, rec)
			}
		}
		slices.SortFunc(out, func(a, b HSAReceiptRecord) int {
			return strings.Compare(a.Receipt.ID, b.Receipt.ID)
		})
		return out, nil
	})
}

// ArchiveHSAReceipt marks an active HSA receipt archived at its observed revision.
func (h *Household) ArchiveHSAReceipt(ctx context.Context, id string, revision Revision) (HSAReceiptRecord, error) {
	if !equitySlugRe.MatchString(id) {
		return HSAReceiptRecord{}, contractjson.At("id", errors.New("id must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	if err := validateRequiredCounterRevision("revision", revision); err != nil {
		return HSAReceiptRecord{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (HSAReceiptRecord, error) {
		key := storage.K(hsaReceiptCollection, id)
		old, err := storage.Get[hsaReceiptStoredRecord](tx, key)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return HSAReceiptRecord{}, fmt.Errorf("HSA receipt %q: %w", id, household.ErrNotFound)
			}
			return HSAReceiptRecord{}, err
		}
		nextRev, err := checkRequiredCounterRevision("revision", revision, old.Revision)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return HSAReceiptRecord{}, fmt.Errorf("%w: HSA receipt %q is at revision %s", ErrRevisionConflict, id, RevisionFromInt64(old.Revision))
			}
			return HSAReceiptRecord{}, err
		}
		prior, err := old.decode(id)
		if err != nil {
			return HSAReceiptRecord{}, err
		}
		if prior.Receipt.Archived {
			return HSAReceiptRecord{}, contractjson.At("id", fmt.Errorf("HSA receipt %q is already archived", id))
		}
		prior.Receipt.Archived = true
		raw, err := json.Marshal(prior.Receipt)
		if err != nil {
			return HSAReceiptRecord{}, err
		}
		stored := hsaReceiptStoredRecord{Revision: nextRev, Document: string(raw)}
		currentBytes, err := json.Marshal(stored)
		if err != nil {
			return HSAReceiptRecord{}, err
		}
		now := time.Now().UTC()
		prevRev, prevDoc := old.Revision, old.Document
		if err := storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  hsaReceiptCurrentCollection,
			RevisionCollection: hsaReceiptRevisionCollection,
			EntityParts:        []string{id},
			CurrentValue:       currentBytes,
			SchemaVersion:      1,
			Revision:           nextRev,
			EffectiveAt:        now.Format("2006-01-02"),
			RecordedAt:         now,
			Payload:            raw,
			SeedPrior: func(tx household.Writer) error {
				return storage.SeedPriorDocument(tx, "hsareceipt_rev", id, prevRev, prevDoc, "serviceDate")
			},
		}); err != nil {
			return HSAReceiptRecord{}, err
		}
		return HSAReceiptRecord{
			Receipt:            prior.Receipt,
			Revision:           RevisionFromInt64(nextRev),
			UnreimbursedAmount: prior.UnreimbursedAmount,
		}, nil
	})
}

// sumUnreimbursedHSAReceipts sums the unreimbursed amounts of all unarchived
// HSA receipts linked to acct, verifying IRC §223(d)(2) establishment-date
// eligibility for every active receipt.
func sumUnreimbursedHSAReceipts(tx household.Reader, acct InvestmentAccount) (USD, error) {
	rows, err := storage.Scan(tx, hsaReceiptCollection)
	if err != nil {
		return USD{}, err
	}
	var totalCents int64
	for _, row := range rows {
		var stored hsaReceiptStoredRecord
		if err := json.Unmarshal(row.Value, &stored); err != nil {
			return USD{}, err
		}
		rec, err := stored.decode(row.Parts[0])
		if err != nil {
			return USD{}, err
		}
		if rec.Receipt.Archived || rec.Receipt.HSAAccountID != acct.ID {
			continue
		}
		if acct.OpenedOn == "" || rec.Receipt.ServiceDate < acct.OpenedOn {
			return USD{}, contractjson.At("hsaAccountId", fmt.Errorf("active HSA receipt %q serviceDate %s violates HSA account %q establishment date %q (IRC §223(d)(2))", rec.Receipt.ID, rec.Receipt.ServiceDate, acct.ID, acct.OpenedOn))
		}
		totalCents, err = checkedAdd64(totalCents, rec.UnreimbursedAmount.Cents())
		if err != nil {
			return USD{}, contractjson.At("hsaAccountId", errors.New("sum of unreimbursed HSA receipts overflows signed 64-bit cents"))
		}
	}
	return USDFromCents(totalCents), nil
}

// validateHSAAccountUpdateReceipts prevents an HSA account update from
// invalidating active saved QME receipts under IRC §223(d)(2).
func validateHSAAccountUpdateReceipts(tx household.Reader, next InvestmentAccount) error {
	rows, err := storage.Scan(tx, hsaReceiptCollection)
	if err != nil {
		return err
	}
	for _, row := range rows {
		var stored hsaReceiptStoredRecord
		if err := json.Unmarshal(row.Value, &stored); err != nil {
			return err
		}
		rec, err := stored.decode(row.Parts[0])
		if err != nil {
			return err
		}
		if rec.Receipt.Archived || rec.Receipt.HSAAccountID != next.ID {
			continue
		}
		if next.Kind != "hsa" {
			return contractjson.At("account", contractjson.At("kind", fmt.Errorf("cannot change kind of HSA account %q while active HSA receipt %q exists", next.ID, rec.Receipt.ID)))
		}
		if next.OpenedOn == "" {
			return contractjson.At("account", contractjson.At("openedOn", fmt.Errorf("cannot clear openedOn on HSA account %q while active HSA receipt %q exists (IRC §223(d)(2))", next.ID, rec.Receipt.ID)))
		}
		if rec.Receipt.ServiceDate < next.OpenedOn {
			return contractjson.At("account", contractjson.At("openedOn", fmt.Errorf("openedOn %s cannot be later than active HSA receipt %q serviceDate %s (IRC §223(d)(2))", next.OpenedOn, rec.Receipt.ID, rec.Receipt.ServiceDate)))
		}
	}
	return nil
}
