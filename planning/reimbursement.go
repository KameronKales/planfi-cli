package planning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// ClaimPosting identifies an imported checking transaction by its original bank reference.
type ClaimPosting struct {
	Destination string `json:"destination"`
	FITID       string `json:"fitId"`
}
type ReimbursementPayment struct {
	Posting ClaimPosting `json:"posting"`
	Amount  USD          `json:"amount"`
}
type ReimbursementWriteOff struct {
	ID     string `json:"id"`
	Date   string `json:"date"`
	Amount USD    `json:"amount"`
}
type ReimbursementClaim struct {
	ID            string                  `json:"id"`
	Payer         string                  `json:"payer,omitempty"`
	Expense       ClaimPosting            `json:"expense,omitempty"`
	ClaimedAmount USD                     `json:"claimedAmount,omitempty"`
	Repayments    []ReimbursementPayment  `json:"repayments,omitempty"`
	WriteOffs     []ReimbursementWriteOff `json:"writeOffs,omitempty"`
}
type SaveReimbursementClaimRequest struct {
	Claim    ReimbursementClaim `json:"claim"`
	Revision Revision           `json:"revision,omitempty"`
	// Void retires an erroneous claim, including one whose original bank row was deleted.
	Void bool `json:"void,omitempty"`
}
type SavedReimbursementClaim struct {
	Claim    ReimbursementClaim `json:"claim"`
	Revision Revision           `json:"revision"`
	Void     bool               `json:"void,omitempty"`
	// PostingVersions binds the claim to the reviewed bank observations.
	PostingVersions []string `json:"postingVersions,omitempty"`
}
type ReimbursementClaimsRequest struct {
	Date     string   `json:"date"`
	ClaimIDs []string `json:"claimIds,omitempty"`
	Payer    string   `json:"payer,omitempty"`
}
type ReimbursementClaimsSelection struct {
	Date     string   `json:"date"`
	ClaimIDs []string `json:"claimIds"`
}
type ReimbursementClaimBalance struct {
	SavedReimbursementClaim
	Status        string `json:"status"`
	ReviewReason  string `json:"reviewReason,omitempty"`
	ExpenseDate   string `json:"expenseDate,omitempty"`
	Outlay        USD    `json:"outlay"`
	Repaid        USD    `json:"repaid"`
	WrittenOff    USD    `json:"writtenOff"`
	Outstanding   USD    `json:"outstanding"`
	HouseholdCost USD    `json:"householdCost"`
}
type ReimbursementClaimsReport struct {
	Date   string                      `json:"date"`
	Claims []ReimbursementClaimBalance `json:"claims"`
	// ReviewedOutstanding excludes claims marked needs-review.
	ReviewedOutstanding USD `json:"reviewedOutstanding"`
}

func (q *ClaimPosting) UnmarshalJSON(data []byte) error {
	type wire ClaimPosting
	return contractjson.Object(data, (*wire)(q))
}

func (q *ReimbursementPayment) UnmarshalJSON(data []byte) error {
	type wire ReimbursementPayment
	return contractjson.Object(data, (*wire)(q))
}

func (q *ReimbursementWriteOff) UnmarshalJSON(data []byte) error {
	type wire ReimbursementWriteOff
	return contractjson.Object(data, (*wire)(q))
}

func (q *ReimbursementClaim) UnmarshalJSON(data []byte) error {
	type wire ReimbursementClaim
	return contractjson.Object(data, (*wire)(q))
}

func (q *ReimbursementClaimsSelection) UnmarshalJSON(data []byte) error {
	type wire ReimbursementClaimsSelection
	return contractjson.Object(data, (*wire)(q))
}

func claimInvalid(message string) error { return contractjson.Invalid(errors.New(message)) }

type claimIndex struct {
	claims   map[string]SavedReimbursementClaim
	postings map[ClaimPosting][]budget.BankPosting
}

func indexClaims(p budget.Plan) (claimIndex, error) {
	idx := claimIndex{make(map[string]SavedReimbursementClaim), make(map[ClaimPosting][]budget.BankPosting)}
	for id, record := range p.ReimbursementClaims {
		var claim SavedReimbursementClaim
		if err := json.Unmarshal(record.Document, &claim); err != nil {
			return idx, err
		}
		idx.claims[id] = claim
	}
	for _, posting := range p.BankPostings {
		key := ClaimPosting{posting.Destination, posting.FITID}
		idx.postings[key] = append(idx.postings[key], posting)
	}
	return idx, nil
}
func (idx claimIndex) resolve(key ClaimPosting, credit bool) (budget.BankPosting, error) {
	rows := idx.postings[key]
	if key.Destination == "" || key.FITID == "" || len(rows) != 1 {
		return budget.BankPosting{}, claimInvalid(fmt.Sprintf("identify one checking posting by its destination and original fitId (%s, %s)", key.Destination, key.FITID))
	}
	b := rows[0]
	if b.Deleted || b.CreditCard || b.CardPayment || b.TransferID != "" || b.NativeTransferID != "" || b.LoanPayment != nil || b.Cents == 0 || b.Cents == math.MinInt64 || (b.Cents > 0) != credit {
		return b, claimInvalid(fmt.Sprintf("review %s/%s: use an active ordinary checking purchase for the expense and positive bank credits for repayments", key.Destination, key.FITID))
	}
	return b, nil
}

// evaluate validates all links, including future settlements, then measures only events at the close.
func (idx claimIndex) evaluate(s SavedReimbursementClaim, asOf string) (ReimbursementClaimBalance, []string, error) {
	r := ReimbursementClaimBalance{SavedReimbursementClaim: s}
	c := s.Claim
	expense, err := idx.resolve(c.Expense, false)
	if err != nil {
		return r, nil, err
	}
	r.ExpenseDate = expense.Date
	if c.ClaimedAmount.cents <= 0 || c.ClaimedAmount.cents > -expense.Cents {
		return r, nil, claimInvalid("claimedAmount must be positive and cannot exceed the observed purchase")
	}
	available := c.ClaimedAmount.cents
	versions := []string{expense.Revision}
	r.Outlay = USDFromCents(-expense.Cents)
	seen := map[ClaimPosting]bool{}
	for _, pay := range c.Repayments {
		credit, err := idx.resolve(pay.Posting, true)
		if err != nil {
			return r, nil, err
		}
		if seen[pay.Posting] || credit.Date < expense.Date || pay.Amount.cents <= 0 || pay.Amount.cents > available || pay.Amount.cents > credit.Cents {
			return r, nil, claimInvalid("use each repayment posting once, on or after the purchase, within its credit and the unpaid claim")
		}
		seen[pay.Posting] = true
		available -= pay.Amount.cents
		versions = append(versions, credit.Revision)
		if credit.Date <= asOf {
			r.Repaid.cents += pay.Amount.cents
		}
	}
	ids := map[string]bool{}
	for _, w := range c.WriteOffs {
		if validScenarioID(w.ID) != nil || ids[w.ID] || !validBankDate(w.Date) || w.Date < expense.Date || w.Amount.cents <= 0 || w.Amount.cents > available {
			return r, nil, claimInvalid("give each write-off a unique ID, a date on or after the purchase and a positive amount within the unpaid claim")
		}
		ids[w.ID] = true
		available -= w.Amount.cents
		if w.Date <= asOf {
			r.WrittenOff.cents += w.Amount.cents
		}
	}
	r.HouseholdCost = USDFromCents(r.Outlay.cents - c.ClaimedAmount.cents + r.WrittenOff.cents)
	r.Outstanding = USDFromCents(c.ClaimedAmount.cents - r.Repaid.cents - r.WrittenOff.cents)
	switch {
	case r.Outstanding.cents == 0 && r.WrittenOff.cents > 0:
		r.Status = "closed-with-write-off"
	case r.Outstanding.cents == 0:
		r.Status = "repaid"
	case r.Outstanding.cents < c.ClaimedAmount.cents:
		r.Status = "partial"
	default:
		r.Status = "open"
	}
	return r, versions, nil
}

func (idx claimIndex) checkExclusive(c ReimbursementClaim) error {
	// Check only credits used by this edit. An unrelated stale claim can be reviewed independently.
	remaining := make(map[ClaimPosting]int64, len(c.Repayments))
	for _, pay := range c.Repayments {
		remaining[pay.Posting] = idx.postings[pay.Posting][0].Cents - pay.Amount.cents
	}
	for id, other := range idx.claims {
		if id == c.ID || other.Void {
			continue
		}
		if other.Claim.Expense == c.Expense {
			return claimInvalid(fmt.Sprintf("purchase already belongs to claim %q", id))
		}
		for _, pay := range other.Claim.Repayments {
			if left, shared := remaining[pay.Posting]; shared {
				if pay.Amount.cents > left {
					return claimInvalid("credited repayments across claims exceed the posted bank credit")
				}
				remaining[pay.Posting] = left - pay.Amount.cents
			}
		}
	}
	return nil
}

func (h *Household) SaveReimbursementClaim(ctx context.Context, q SaveReimbursementClaimRequest) (SavedReimbursementClaim, error) {
	return transaction(ctx, h.db.Update, func(tx household.Writer) (SavedReimbursementClaim, error) {
		var empty SavedReimbursementClaim
		if err := validateCreateOrEditCounterRevision("revision", q.Revision); err != nil {
			return empty, err
		}
		if err := validScenarioID(q.Claim.ID); err != nil {
			return empty, contractjson.At("claim.id", err)
		}
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		idx, err := indexClaims(p)
		if err != nil {
			return empty, err
		}
		old, exists := idx.claims[q.Claim.ID]
		next := SavedReimbursementClaim{Claim: q.Claim, Revision: old.Revision, Void: q.Void}
		if q.Void {
			if !exists {
				return empty, claimInvalid("void requires an existing claim")
			}
			next.Claim = old.Claim
		} else {
			if strings.TrimSpace(q.Claim.Payer) == "" {
				return empty, claimInvalid("supply the payer's name")
			}
			_, versions, err := idx.evaluate(next, "9999-12-31")
			if err != nil {
				return empty, err
			}
			if err := idx.checkExclusive(q.Claim); err != nil {
				return empty, err
			}
			next.PostingVersions = versions
		}
		current, err := json.Marshal(next)
		if err != nil {
			return empty, err
		}
		record := p.ReimbursementClaims[q.Claim.ID]
		if exists {
			oldEncoded, err := json.Marshal(old)
			if err != nil {
				return empty, err
			}
			if bytes.Equal(current, oldEncoded) {
				return old, nil
			}
		}
		var currentCounter int64
		if exists {
			currentCounter = parseCanonicalCounterRevision(old.Revision)
			if currentCounter <= 0 {
				return empty, errors.New("invalid stored revision counter")
			}
		}
		nextCounter, err := checkCreateOrEditCounterRevision("revision", q.Revision, currentCounter)
		if err != nil {
			return empty, err
		}
		next.Revision = RevisionFromInt64(nextCounter)
		document, err := json.Marshal(next)
		if err != nil {
			return empty, err
		}
		err = budget.SaveReimbursementRecord(ctx, tx, q.Claim.ID, record.Revision, document)
		return next, err
	})
}

func (idx claimIndex) report(q ReimbursementClaimsRequest) (ReimbursementClaimsReport, error) {
	r := ReimbursementClaimsReport{Date: q.Date, Claims: []ReimbursementClaimBalance{}}
	if !validBankDate(q.Date) {
		return r, claimInvalid("supply the as-of date as YYYY-MM-DD")
	}
	ids := slices.Clone(q.ClaimIDs)
	if ids == nil {
		ids = slices.Sorted(maps.Keys(idx.claims))
	} else {
		slices.Sort(ids)
	}
	for i, id := range ids {
		s, ok := idx.claims[id]
		if !ok || i > 0 && id == ids[i-1] {
			return r, claimInvalid("select unique existing claimIds")
		}
		if s.Void || q.Payer != "" && q.Payer != s.Claim.Payer {
			continue
		}
		b, versions, err := idx.evaluate(s, q.Date)
		if b.ExpenseDate > q.Date {
			continue
		}
		if err != nil || !slices.Equal(versions, s.PostingVersions) {
			b = ReimbursementClaimBalance{SavedReimbursementClaim: s, Status: "needs-review", ReviewReason: "bank evidence changed; inspect the posting and resave at the current claim revision or void the claim"}
			if err != nil {
				b.ReviewReason += ": " + err.Error()
			}
		} else {
			r.ReviewedOutstanding, err = addMoney(r.ReviewedOutstanding, b.Outstanding)
			if err != nil {
				return r, err
			}
		}
		r.Claims = append(r.Claims, b)
	}
	return r, nil
}

func (h *Household) ReimbursementClaims(ctx context.Context, q ReimbursementClaimsRequest) (ReimbursementClaimsReport, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) (ReimbursementClaimsReport, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return ReimbursementClaimsReport{}, err
		}
		idx, err := indexClaims(p)
		if err != nil {
			return ReimbursementClaimsReport{}, err
		}
		return idx.report(q)
	})
}

func applyClaimReceivables(ctx context.Context, tx household.Reader, p *Plan, selection ReimbursementClaimsSelection, sources []InventoryForecastSource) ([]InventoryForecastSource, error) {
	if len(selection.ClaimIDs) == 0 {
		return nil, claimInvalid("select one or more claimIds")
	}
	if len(sources) > 0 && sources[0].AsOf != selection.Date {
		return nil, claimInvalid("select claim and statement balances at the same close")
	}
	b, err := budget.Records(ctx, tx)
	if err != nil {
		return nil, err
	}
	idx, err := indexClaims(b)
	if err != nil {
		return nil, err
	}
	r, err := idx.report(ReimbursementClaimsRequest{Date: selection.Date, ClaimIDs: selection.ClaimIDs})
	if err != nil {
		return nil, err
	}
	if len(r.Claims) != len(selection.ClaimIDs) {
		return nil, claimInvalid("select active claims whose expense is dated on or before the selected close")
	}
	for _, c := range r.Claims {
		if c.Status == "needs-review" {
			return nil, claimInvalid(c.ReviewReason)
		}
		raw, err := json.Marshal(c)
		if err != nil {
			return nil, err
		}
		revCounter := parseCanonicalCounterRevision(c.Revision)
		if revCounter <= 0 {
			return nil, errors.New("invalid stored reimbursement claim revision")
		}
		sources = append(sources, InventoryForecastSource{Kind: "reimbursement-claim", AccountID: c.Claim.ID, AsOf: selection.Date, Revision: revCounter, Amount: c.Outstanding, Target: "/reimbursementReceivable", ReconciliationRevision: Revision(fmt.Sprintf("sha256:%x", sha256.Sum256(raw)))})
	}
	p.ReimbursementReceivable = &r.ReviewedOutstanding
	return sources, nil
}
