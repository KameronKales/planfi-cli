package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

type PostingAllocation struct {
	Category string `json:"category"`
	Amount   USD    `json:"amount"`
}

func (p *PostingAllocation) UnmarshalJSON(raw []byte) error {
	type wire PostingAllocation
	return contractjson.Object(raw, (*wire)(p))
}

type AttributeBankPostingRequest struct {
	Destination string   `json:"destination"`
	FITID       string   `json:"fitId"`
	Revision    Revision `json:"revision"`
	// An empty array clears the allocation. Credits return to ordinary income.
	Allocations []PostingAllocation `json:"allocations"`
}
type AttributedBankPosting struct {
	NativeTransferID string              `json:"nativeTransferId,omitempty"`
	LoanPayment      *LoanPaymentSplit   `json:"loanPayment,omitempty"`
	MerchantRule     *MerchantRuleMatch  `json:"merchantRule,omitempty"`
	Destination      string              `json:"destination"`
	CurrentFITID     string              `json:"currentFitId,omitempty"`
	FITID            string              `json:"fitId"`
	Revision         Revision            `json:"revision"`
	Date             string              `json:"date"`
	Payee            string              `json:"payee"`
	Kind             string              `json:"kind"`
	Amount           USD                 `json:"amount"`
	Allocations      []PostingAllocation `json:"allocations,omitempty"`
}
type CategorySpendingRequest struct {
	Month string `json:"month"`
}
type CategorySpending struct {
	Category  string `json:"category"`
	Purchases USD    `json:"purchases"`
	Refunds   USD    `json:"refunds"`
	Net       USD    `json:"net"`
}
type CategorySpendingReport struct {
	EscrowDisbursements []EscrowDisbursement    `json:"escrowDisbursements,omitempty"`
	Month               string                  `json:"month"`
	Categories          []CategorySpending      `json:"categories"`
	Postings            []AttributedBankPosting `json:"postings"`
	Purchases           USD                     `json:"purchases"`
	Refunds             USD                     `json:"refunds"`
	Net                 USD                     `json:"net"`
}

func bankAllocations(parts []PostingAllocation, cents int64) ([]budget.PostingAllocation, error) {
	out := make([]budget.PostingAllocation, len(parts))
	for i, p := range parts {
		out[i] = budget.PostingAllocation{Category: p.Category, Cents: p.Amount.Cents()}
	}
	if err := budget.ValidatePostingAllocations(out, cents); err != nil {
		return nil, contractjson.At("allocations", err)
	}
	slices.SortFunc(out, func(a, b budget.PostingAllocation) int { return strings.Compare(a.Category, b.Category) })
	return out, nil
}

func presentAllocations(parts []budget.PostingAllocation) []PostingAllocation {
	var out []PostingAllocation
	for _, p := range parts {
		out = append(out, PostingAllocation{Category: p.Category, Amount: USDFromCents(p.Cents)})
	}
	return out
}

func attributedPosting(plan budget.Plan, p budget.BankPosting) AttributedBankPosting {
	r := AttributedBankPosting{NativeTransferID: p.NativeTransferID, CurrentFITID: p.LastCorrectionID, MerchantRule: postingMerchantRule(p), Destination: p.Destination, FITID: p.FITID, Revision: Revision(p.Revision), Date: p.Date, Payee: p.Name, Amount: USDFromCents(p.Cents), Allocations: presentAllocations(plan.Attribution(p)), Kind: "income"}
	switch {
	case p.LoanPayment != nil:
		r.Kind = "loan-payment"
		r.LoanPayment = presentLoanPayment(p.LoanPayment)
	case p.TransferID != "" || p.NativeTransferID != "":
		r.Kind = "owned-transfer"
	case p.Cents < 0:
		r.Kind = "purchase"
	case len(p.Allocations) > 0:
		r.Kind = "refund"
	}
	return r
}

// AttributeBankPosting replaces only the category metadata of an observed row.
// Its signed bank amount, account, date and cash posting remain unchanged.
func (h *Household) AttributeBankPosting(ctx context.Context, q AttributeBankPostingRequest) (AttributedBankPosting, error) {
	return transaction(ctx, h.db.Update, func(tx household.Writer) (AttributedBankPosting, error) {
		var empty AttributedBankPosting
		if q.Destination == "" {
			return empty, contractjson.At("destination", errors.New("supply a bank destination"))
		}
		if q.FITID == "" {
			return empty, contractjson.At("fitId", errors.New("supply a bank posting FITID"))
		}
		if q.Revision == "" {
			return empty, contractjson.At("revision", errors.New("supply the saved posting revision"))
		}
		if q.Allocations == nil {
			return empty, contractjson.At("allocations", errors.New("supply an allocations array"))
		}
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		for _, p := range plan.BankPostings {
			if p.Deleted || p.Destination != q.Destination || (p.FITID != q.FITID && p.LastCorrectionID != q.FITID) {
				continue
			}
			if Revision(p.Revision) != q.Revision {
				return empty, ErrRevisionConflict
			}
			if p.LoanPayment != nil {
				return empty, contractjson.Invalid(errors.New("review the lender split using record-loan-payment"))
			}
			if p.TransferID != "" || p.NativeTransferID != "" || p.Cents > 0 && p.Schedule != "" && len(q.Allocations) > 0 {
				return empty, contractjson.Invalid(errors.New("a confirmed transfer or matched income posting cannot be attributed as spending"))
			}
			if p.CreditCard && p.Cents > 0 && len(q.Allocations) == 0 {
				return empty, contractjson.At("allocations", errors.New("a credit-card refund must retain category allocations"))
			}
			var parts []budget.PostingAllocation
			if len(q.Allocations) > 0 {
				parts, err = bankAllocations(q.Allocations, p.Cents)
				if err != nil {
					return empty, err
				}
			}
			if !slices.Equal(parts, p.Allocations) || p.MerchantRuleID != "" {
				p.MerchantRuleID, p.MerchantRuleRevision = "", ""
				p.Allocations = parts
				p.Revision, err = budget.SavePostingAllocations(ctx, tx, p, q.Revision.String())
				if err != nil {
					return empty, err
				}
			}
			return attributedPosting(plan, p), nil
		}
		return empty, fmt.Errorf("bank posting %q in %q: %w", q.FITID, q.Destination, household.ErrNotFound)
	})
}

// spendingParts returns expense attribution shared by category reports and historical estimates.
func spendingParts(post AttributedBankPosting) []PostingAllocation {
	switch post.Kind {
	case "loan-payment":
		if interest := post.LoanPayment.Interest; interest.Cents() > 0 {
			return []PostingAllocation{{Category: "interest", Amount: interest}}
		}
	case "purchase":
		if len(post.Allocations) == 0 {
			return []PostingAllocation{{Amount: USDFromCents(-post.Amount.Cents())}}
		}
		return post.Allocations
	case "refund":
		return post.Allocations
	}
	return nil
}

// CategorySpending reports posted bank activity only. A category's net is
// purchases less refunds. An empty category identifies uncategorized debits.
func (h *Household) CategorySpending(ctx context.Context, q CategorySpendingRequest) (CategorySpendingReport, error) {
	if _, err := time.Parse("2006-01", q.Month); err != nil {
		return CategorySpendingReport{}, contractjson.At("month", errors.New("supply YYYY-MM"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (CategorySpendingReport, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return CategorySpendingReport{}, err
		}
		return postedCategorySpending(p, q.Month)
	})
}

// postedCategorySpending uses the caller's transaction snapshot.
func postedCategorySpending(p budget.Plan, month string) (CategorySpendingReport, error) {
	var err error
	out := CategorySpendingReport{Month: month, Categories: []CategorySpending{}, Postings: []AttributedBankPosting{}}
	totals := map[string]CategorySpending{}
	for _, b := range p.BankPostings {
		if b.Deleted || !strings.HasPrefix(b.Date, month+"-") {
			continue
		}
		post := attributedPosting(p, b)
		out.Postings = append(out.Postings, post)
		for _, line := range spendingParts(post) {
			t := totals[line.Category]
			t.Category = line.Category
			if post.Kind == "purchase" || post.Kind == "loan-payment" {
				t.Purchases, err = addMoney(t.Purchases, line.Amount)
			} else {
				t.Refunds, err = addMoney(t.Refunds, line.Amount)
			}
			if err != nil {
				return out, err
			}
			t.Net = USDFromCents(t.Purchases.Cents() - t.Refunds.Cents())
			totals[line.Category] = t
		}
	}
	for _, d := range p.EscrowDisbursements {
		if !strings.HasPrefix(d.Date, month+"-") {
			continue
		}
		out.EscrowDisbursements = append(out.EscrowDisbursements, presentDisbursement(d))
		t := totals[d.Category]
		t.Category = d.Category
		t.Purchases, err = addMoney(t.Purchases, USDFromCents(d.Cents))
		if err != nil {
			return out, err
		}
		t.Net = USDFromCents(t.Purchases.Cents() - t.Refunds.Cents())
		totals[d.Category] = t
	}
	for _, t := range totals {
		out.Purchases, err = addMoney(out.Purchases, t.Purchases)
		if err != nil {
			return out, err
		}
		out.Refunds, err = addMoney(out.Refunds, t.Refunds)
		if err != nil {
			return out, err
		}
		out.Categories = append(out.Categories, t)
	}
	sort.Slice(out.Categories, func(i, j int) bool { return out.Categories[i].Category < out.Categories[j].Category })
	sort.Slice(out.Postings, func(i, j int) bool {
		a, b := out.Postings[i], out.Postings[j]
		if a.Date != b.Date {
			return a.Date < b.Date
		}
		if a.Destination != b.Destination {
			return a.Destination < b.Destination
		}
		return a.FITID < b.FITID
	})
	out.Net = USDFromCents(out.Purchases.Cents() - out.Refunds.Cents())
	return out, nil
}
