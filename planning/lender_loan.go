package planning

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// LenderLoan opens a lender principal balance before postings on Date.
// Optional OriginalTermMonths and PMI.Months are measured from Date.
type LenderLoan struct {
	OpeningEscrow      *USD              `json:"openingEscrow,omitempty"`
	ID                 string            `json:"id"`
	Date               string            `json:"date"`
	Principal          USD               `json:"principal"`
	DefaultAPR         *float64          `json:"defaultApr,omitempty"` // allow-float64: fixed nominal annual rate fraction in [0,1] on the 0.000001 grid
	DefaultMinPayment  *USD              `json:"defaultMinPayment,omitempty"`
	OriginalTermMonths *int              `json:"originalTermMonths,omitempty"`
	MonthlyPI          *USD              `json:"monthlyPI,omitempty"`
	PMI                *MortgagePMIQuote `json:"pmi,omitempty"`
	PropertyID         string            `json:"propertyId,omitempty"`
	AutopayAccountID   string            `json:"autopayAccountId,omitempty"`
	Archived           bool              `json:"archived,omitempty"`
	Revision           Revision          `json:"revision,omitempty"`
}

func (l *LenderLoan) UnmarshalJSON(raw []byte) error {
	var w struct {
		OpeningEscrow      *USD               `json:"openingEscrow,omitempty"`
		ID                 string             `json:"id"`
		Date               string             `json:"date"`
		Principal          USD                `json:"principal"`
		DefaultAPR         *wireDebtPayoffAPR `json:"defaultApr,omitempty"`
		DefaultMinPayment  *USD               `json:"defaultMinPayment,omitempty"`
		OriginalTermMonths *int               `json:"originalTermMonths,omitempty"`
		MonthlyPI          *USD               `json:"monthlyPI,omitempty"`
		PMI                *MortgagePMIQuote  `json:"pmi,omitempty"`
		PropertyID         string             `json:"propertyId,omitempty"`
		AutopayAccountID   string             `json:"autopayAccountId,omitempty"`
		Archived           bool               `json:"archived,omitempty"`
		Revision           Revision           `json:"revision,omitempty"`
	}
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	out := LenderLoan{
		OpeningEscrow:      w.OpeningEscrow,
		ID:                 w.ID,
		Date:               w.Date,
		Principal:          w.Principal,
		DefaultMinPayment:  w.DefaultMinPayment,
		OriginalTermMonths: w.OriginalTermMonths,
		MonthlyPI:          w.MonthlyPI,
		PMI:                w.PMI,
		PropertyID:         w.PropertyID,
		AutopayAccountID:   w.AutopayAccountID,
		Archived:           w.Archived,
		Revision:           w.Revision,
	}
	if w.DefaultAPR != nil {
		apr := float64(*w.DefaultAPR)
		out.DefaultAPR = &apr
	}
	*l = out
	return nil
}

type LoanPaymentSplit struct {
	Escrow    *USD   `json:"escrow,omitempty"`
	LoanID    string `json:"loanId"`
	Principal USD    `json:"principal"`
	Interest  USD    `json:"interest"`
}
type RecordLoanPaymentRequest struct {
	Escrow      *USD     `json:"escrow,omitempty"`
	LoanID      string   `json:"loanId"`
	Principal   USD      `json:"principal"`
	Interest    USD      `json:"interest"`
	Destination string   `json:"destination"`
	FITID       string   `json:"fitId"`
	Revision    Revision `json:"revision"`
}
type LoanRegisterRequest struct {
	LoanID string `json:"loanId"`
	Date   string `json:"date"`
}

// ListLenderLoansRequest filters saved lender loans. Archived loans are hidden
// by default unless IncludeArchived is true.
type ListLenderLoansRequest struct {
	IncludeArchived bool `json:"includeArchived,omitempty"`
}

func (q *ListLenderLoansRequest) UnmarshalJSON(raw []byte) error {
	type wire ListLenderLoansRequest
	return contractjson.Object(raw, (*wire)(q))
}

type LoanRegisterReport struct {
	Escrow             *LoanEscrowReport       `json:"escrow,omitempty"`
	Loan               LenderLoan              `json:"loan"`
	Date               string                  `json:"date"`
	Payments           []AttributedBankPosting `json:"payments"`
	CashOutlay         USD                     `json:"cashOutlay"`
	PrincipalReduction USD                     `json:"principalReduction"`
	InterestExpense    USD                     `json:"interestExpense"`
	RemainingDebt      USD                     `json:"remainingDebt"`
	HouseholdCash      Balance                 `json:"householdCash"`
	// NetAssets covers household Budget cash and this loan’s restricted escrow, less its principal.
	NetAssets Balance `json:"netAssets"`
}

func (s LoanPaymentSplit) payment(cents int64) (*budget.LoanPayment, error) {
	principal, interest := s.Principal.Cents(), s.Interest.Cents()
	if cents >= 0 || principal < 0 || interest < 0 || principal > -cents || interest > -cents-principal || escrowCents(s.Escrow) != -cents-principal-interest {
		return nil, contractjson.Invalid(errors.New("principal, interest and any escrow must be nonnegative and add up to the full bank debit"))
	}
	return &budget.LoanPayment{LoanID: s.LoanID, Principal: principal, Interest: interest, Escrow: escrowCents(s.Escrow)}, nil
}
func presentLoanPayment(p *budget.LoanPayment) *LoanPaymentSplit {
	if p == nil {
		return nil
	}
	return &LoanPaymentSplit{LoanID: p.LoanID, Principal: USDFromCents(p.Principal), Interest: USDFromCents(p.Interest), Escrow: presentEscrow(p.Escrow)}
}
func presentLenderLoan(l budget.LenderLoan) LenderLoan {
	out := LenderLoan{
		ID:               l.ID,
		Date:             l.Date,
		Principal:        USDFromCents(l.Principal),
		PropertyID:       l.PropertyID,
		AutopayAccountID: l.AutopayAccountID,
		Archived:         l.Archived,
		Revision:         Revision(l.Revision),
	}
	if l.EscrowOpened {
		opening := USDFromCents(l.OpeningEscrow)
		out.OpeningEscrow = &opening
	}
	if l.DefaultAPRMillionths != nil {
		apr := float64(*l.DefaultAPRMillionths) / aprMillionthsScale
		out.DefaultAPR = &apr
	}
	if l.DefaultMinPayment != nil {
		minPay := USDFromCents(*l.DefaultMinPayment)
		out.DefaultMinPayment = &minPay
	}
	if l.OriginalTermMonths != nil {
		term := *l.OriginalTermMonths
		out.OriginalTermMonths = &term
	}
	if l.MonthlyPI != nil {
		pi := USDFromCents(*l.MonthlyPI)
		out.MonthlyPI = &pi
	}
	if l.PMI != nil {
		out.PMI = &MortgagePMIQuote{
			Monthly: USDFromCents(l.PMI.Monthly),
			Months:  l.PMI.Months,
		}
	}
	return out
}

func equalInt64Ptr(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func equalIntPtr(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func equalLoanPMI(a, b *budget.LoanPMI) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func sameBudgetLenderLoan(a, b budget.LenderLoan) bool {
	return a.Date == b.Date &&
		a.Principal == b.Principal &&
		a.OpeningEscrow == b.OpeningEscrow &&
		a.EscrowOpened == b.EscrowOpened &&
		equalInt64Ptr(a.DefaultAPRMillionths, b.DefaultAPRMillionths) &&
		equalInt64Ptr(a.DefaultMinPayment, b.DefaultMinPayment) &&
		equalIntPtr(a.OriginalTermMonths, b.OriginalTermMonths) &&
		equalInt64Ptr(a.MonthlyPI, b.MonthlyPI) &&
		equalLoanPMI(a.PMI, b.PMI) &&
		a.PropertyID == b.PropertyID &&
		a.AutopayAccountID == b.AutopayAccountID
}

func validateLenderLoanPropertyLink(tx household.Reader, loanID, propertyID string) error {
	if propertyID == "" {
		return nil
	}
	prop, err := readRealEstateProperty(tx, propertyID)
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return contractjson.At("propertyId", fmt.Errorf("real estate property %q does not exist", propertyID))
		}
		return err
	}
	if prop.Property.Archived {
		return contractjson.At("propertyId", fmt.Errorf("real estate property %q is archived and cannot be linked", propertyID))
	}
	rows, err := storage.Scan(tx, realEstateCollection)
	if err != nil {
		return err
	}
	conflictID := ""
	for _, row := range rows {
		var stored realEstateStoredRecord
		if err := json.Unmarshal(row.Value, &stored); err != nil {
			return err
		}
		rec, err := stored.decode(row.Parts[0])
		if err != nil {
			return err
		}
		if !rec.Property.Archived && rec.Property.LenderLoanID == loanID && rec.Property.ID != propertyID {
			if conflictID == "" || rec.Property.ID < conflictID {
				conflictID = rec.Property.ID
			}
		}
	}
	if conflictID != "" {
		return contractjson.At("propertyId", fmt.Errorf("lender loan %q is already linked from active real estate property %q", loanID, conflictID))
	}
	return nil
}

func findLenderLoan(p budget.Plan, id string) (budget.LenderLoan, error) {
	for _, l := range p.LenderLoans {
		if l.ID == id {
			return l, nil
		}
	}
	return budget.LenderLoan{}, fmt.Errorf("lender loan %q: %w", id, household.ErrNotFound)
}
func validateLoanRegister(p budget.Plan, l budget.LenderLoan) error {
	remaining := l.Principal
	for _, b := range p.BankPostings {
		if b.Deleted || b.LoanPayment == nil || b.LoanPayment.LoanID != l.ID {
			continue
		}
		if b.Date < l.Date || b.LoanPayment.Principal > remaining {
			return contractjson.Invalid(fmt.Errorf("loan %q payments must be on or after opening and cannot exceed opening principal", l.ID))
		}
		remaining -= b.LoanPayment.Principal
	}
	return validateEscrow(p, l)
}

func (h *Household) SaveLenderLoan(ctx context.Context, q LenderLoan) (LenderLoan, error) {
	if !budget.ValidEnvelopeID(q.ID) || !validBankDate(q.Date) || q.Principal.Cents() <= 0 || escrowCents(q.OpeningEscrow) < 0 {
		return LenderLoan{}, contractjson.Invalid(errors.New("supply a lowercase loan ID, opening date, positive principal and nonnegative opening escrow"))
	}
	var defaultAPRMillionths *int64
	if q.DefaultAPR != nil {
		rate, err := aprToMillionths(*q.DefaultAPR)
		if err != nil {
			return LenderLoan{}, contractjson.At("defaultApr", err)
		}
		defaultAPRMillionths = &rate
	}
	var defaultMinPayment *int64
	if q.DefaultMinPayment != nil {
		if q.DefaultMinPayment.Cents() < 0 {
			return LenderLoan{}, contractjson.At("defaultMinPayment", errors.New("defaultMinPayment must be nonnegative"))
		}
		cents := q.DefaultMinPayment.Cents()
		defaultMinPayment = &cents
	}
	var originalTermMonths *int
	if q.OriginalTermMonths != nil {
		if *q.OriginalTermMonths < 1 || *q.OriginalTermMonths > 600 {
			return LenderLoan{}, contractjson.At("originalTermMonths", errors.New("originalTermMonths must be an integer from 1 to 600"))
		}
		term := *q.OriginalTermMonths
		originalTermMonths = &term
	}
	var monthlyPI *int64
	if q.MonthlyPI != nil {
		if q.MonthlyPI.Cents() <= 0 {
			return LenderLoan{}, contractjson.At("monthlyPI", errors.New("monthlyPI must be positive"))
		}
		cents := q.MonthlyPI.Cents()
		monthlyPI = &cents
	}
	var pmi *budget.LoanPMI
	if q.PMI != nil {
		maxPMIMonths := 600
		if originalTermMonths != nil {
			maxPMIMonths = *originalTermMonths
		}
		if err := validatePMIQuote("pmi", q.PMI, maxPMIMonths, false); err != nil {
			return LenderLoan{}, err
		}
		pmi = &budget.LoanPMI{Monthly: q.PMI.Monthly.Cents(), Months: q.PMI.Months}
	}
	if q.PropertyID != "" && !equitySlugRe.MatchString(q.PropertyID) {
		return LenderLoan{}, contractjson.At("propertyId", errors.New("propertyId must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	if q.AutopayAccountID != "" && !equitySlugRe.MatchString(q.AutopayAccountID) {
		return LenderLoan{}, contractjson.At("autopayAccountId", errors.New("autopayAccountId must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (LenderLoan, error) {
		if err := checkNativeDestination(tx, q.ID); err != nil {
			return LenderLoan{}, err
		}
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return LenderLoan{}, err
		}
		l := budget.LenderLoan{
			ID:                   q.ID,
			Date:                 q.Date,
			Principal:            q.Principal.Cents(),
			Revision:             q.Revision.String(),
			EscrowOpened:         q.OpeningEscrow != nil,
			OpeningEscrow:        escrowCents(q.OpeningEscrow),
			DefaultAPRMillionths: defaultAPRMillionths,
			DefaultMinPayment:    defaultMinPayment,
			OriginalTermMonths:   originalTermMonths,
			MonthlyPI:            monthlyPI,
			PMI:                  pmi,
			PropertyID:           q.PropertyID,
			AutopayAccountID:     q.AutopayAccountID,
		}
		old, oldErr := findLenderLoan(p, l.ID)
		if oldErr == nil && old.Archived {
			if q.Revision != "" && q.Revision != Revision(old.Revision) {
				return LenderLoan{}, ErrRevisionConflict
			}
			return LenderLoan{}, contractjson.At("id", fmt.Errorf("lender loan %q is archived and cannot be modified", l.ID))
		}
		if err := validateLenderLoanPropertyLink(tx, l.ID, l.PropertyID); err != nil {
			return LenderLoan{}, err
		}
		if oldErr == nil && sameBudgetLenderLoan(old, l) {
			return presentLenderLoan(old), nil
		}
		if err := validateLoanRegister(p, l); err != nil {
			return LenderLoan{}, err
		}
		l.Revision, err = budget.SaveLenderLoan(ctx, tx, l)
		if err != nil {
			return LenderLoan{}, err
		}
		return presentLenderLoan(l), nil
	})
}

// RecordLoanPayment attaches the reviewed split to the existing bank row. On
// retry the identical attribution is returned even if the first response was lost.
func (h *Household) RecordLoanPayment(ctx context.Context, q RecordLoanPaymentRequest) (AttributedBankPosting, error) {
	var empty AttributedBankPosting
	if q.Revision == "" {
		return empty, contractjson.At("revision", errors.New("supply the reviewed bank posting revision"))
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (AttributedBankPosting, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		l, err := findLenderLoan(p, q.LoanID)
		if err != nil {
			return empty, err
		}
		if l.Archived {
			return empty, contractjson.At("loanId", fmt.Errorf("lender loan %q is archived and cannot accept new payments", l.ID))
		}
		for i, b := range p.BankPostings {
			id := b.FITID
			if b.LastCorrectionID != "" {
				id = b.LastCorrectionID
			}
			if b.Deleted || b.Destination != q.Destination || id != q.FITID {
				continue
			}
			if b.TransferID != "" || b.NativeTransferID != "" || b.CreditCard {
				return empty, contractjson.Invalid(errors.New("choose a deposit-account loan debit"))
			}
			split, err := (LoanPaymentSplit{LoanID: q.LoanID, Principal: q.Principal, Interest: q.Interest, Escrow: q.Escrow}).payment(b.Cents)
			if err != nil {
				return empty, err
			}
			if b.LoanPayment != nil && *b.LoanPayment == *split {
				return attributedPosting(p, b), nil
			}
			if Revision(b.Revision) != q.Revision {
				return empty, ErrRevisionConflict
			}
			previous := b.LoanPayment
			b.LoanPayment = split
			p.BankPostings[i] = b
			if previous != nil && previous.LoanID != l.ID {
				prior, e := findLenderLoan(p, previous.LoanID)
				if e != nil {
					return empty, e
				}
				if prior.Archived {
					return empty, contractjson.Invalid(fmt.Errorf("lender loan %q is archived and its payments cannot be reassigned", prior.ID))
				}
				if e = validateEscrow(p, prior); e != nil {
					return empty, e
				}
			}
			if err := validateLoanRegister(p, l); err != nil {
				return empty, err
			}
			b.Revision, err = budget.SavePostingAllocations(ctx, tx, b, q.Revision.String())
			if err != nil {
				return empty, err
			}
			return attributedPosting(p, b), nil
		}
		return empty, fmt.Errorf("active bank posting %q in %q: %w", q.FITID, q.Destination, household.ErrNotFound)
	})
}

// ListLenderLoans returns saved lender loans sorted by ascending ID. Archived
// loans are omitted unless q.IncludeArchived is true.
func (h *Household) ListLenderLoans(ctx context.Context, q ListLenderLoansRequest) ([]LenderLoan, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]LenderLoan, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return nil, err
		}
		loans := []LenderLoan{}
		for _, l := range p.LenderLoans {
			if l.Archived && !q.IncludeArchived {
				continue
			}
			loans = append(loans, presentLenderLoan(l))
		}
		sort.Slice(loans, func(i, j int) bool { return loans[i].ID < loans[j].ID })
		return loans, nil
	})
}

func (h *Household) LoanRegister(ctx context.Context, q LoanRegisterRequest) (LoanRegisterReport, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) (LoanRegisterReport, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return LoanRegisterReport{}, err
		}
		return lenderReport(ctx, p, q)
	})
}
func lenderPrincipalAsOf(p budget.Plan, l budget.LenderLoan, date string) (USD, USD, error) {
	var principalReduction USD
	var err error
	for _, b := range p.BankPostings {
		if b.Deleted || b.Date > date || b.LoanPayment == nil || b.LoanPayment.LoanID != l.ID {
			continue
		}
		principalReduction, err = addMoney(principalReduction, USDFromCents(b.LoanPayment.Principal))
		if err != nil {
			return USD{}, USD{}, err
		}
	}
	remainingDebt, err := moneyDifference(USDFromCents(l.Principal), principalReduction)
	if err != nil {
		return USD{}, USD{}, err
	}
	return principalReduction, remainingDebt, nil
}

func lenderReport(ctx context.Context, p budget.Plan, q LoanRegisterRequest) (LoanRegisterReport, error) {
	r := LoanRegisterReport{Date: q.Date, Payments: []AttributedBankPosting{}}
	l, err := findLenderLoan(p, q.LoanID)
	if err != nil {
		return r, err
	}
	if !validBankDate(q.Date) || q.Date < l.Date {
		return r, contractjson.At("date", errors.New("supply a date on or after the opening principal"))
	}
	r.Loan = presentLenderLoan(l)
	for _, b := range p.BankPostings {
		if b.Deleted || b.Date > q.Date || b.LoanPayment == nil || b.LoanPayment.LoanID != l.ID {
			continue
		}
		post := attributedPosting(p, b)
		r.Payments = append(r.Payments, post)
		r.InterestExpense, err = addMoney(r.InterestExpense, post.LoanPayment.Interest)
		if err != nil {
			return r, err
		}
	}
	r.PrincipalReduction, r.RemainingDebt, err = lenderPrincipalAsOf(p, l, q.Date)
	if err != nil {
		return r, err
	}
	sort.Slice(r.Payments, func(i, j int) bool {
		a, b := r.Payments[i], r.Payments[j]
		if a.Date != b.Date {
			return a.Date < b.Date
		}
		if a.Destination != b.Destination {
			return a.Destination < b.Destination
		}
		return a.FITID < b.FITID
	})
	r.CashOutlay, err = addMoney(r.PrincipalReduction, r.InterestExpense)
	if err != nil {
		return r, err
	}
	r.Escrow, err = escrowReport(p, l, q.Date)
	if err != nil {
		return r, err
	}
	if r.Escrow != nil {
		r.CashOutlay, err = addMoney(r.CashOutlay, r.Escrow.Contributed)
		if err != nil {
			return r, err
		}
	}
	month := q.Date[:7]
	calendar, err := calendarFor(ctx, p, month, month, USD{})
	if err != nil {
		return r, err
	}
	for _, d := range calendar.Days {
		if d.Date == q.Date {
			r.HouseholdCash = d.Closing
			break
		}
	}
	if cash, ok := r.HouseholdCash.Value(); ok {
		net, err := moneyDifference(cash, r.RemainingDebt)
		if err != nil {
			return r, err
		}
		if r.Escrow != nil {
			net, err = addMoney(net, r.Escrow.Balance)
			if err != nil {
				return r, err
			}
		}
		r.NetAssets = KnownBalance(net)
	}
	return r, nil
}

func applyLoanLiabilities(ctx context.Context, tx household.Reader, plan *Plan, selections []LoanRegisterRequest, sources []InventoryForecastSource) ([]InventoryForecastSource, error) {
	p, err := budget.Records(ctx, tx)
	if err != nil {
		return nil, err
	}
	for i, q := range selections {
		r, err := lenderReport(ctx, p, q)
		if err != nil {
			return nil, atItem("loanLiabilities", i, err)
		}
		if plan.BudgetExpenseSchedule != nil {
			for _, b := range p.BankPostings {
				if b.Deleted || b.Date > q.Date || b.LoanPayment == nil || b.LoanPayment.LoanID != q.LoanID || b.Schedule == "" {
					continue
				}
				for _, bill := range plan.BudgetExpenseSchedule.Bills {
					if bill.EntryID == b.Schedule {
						return nil, atItem("loanLiabilities", i, fmt.Errorf("loan installment %q is already included in the modeled debt; remove its separate Budget expense election", b.Schedule))
					}
				}
			}
		}
		target := ""
		for j, d := range plan.Debts {
			if d.Name == q.LoanID {
				if target != "" {
					return nil, atItem("loanLiabilities", i, errors.New("multiple modeled debts share the loan ID"))
				}
				target = fmt.Sprintf("/debts/%d/balance", j)
				plan.Debts[j].Balance = r.RemainingDebt
				// The linked register replaces both opening balances, including zero escrow.
				plan.Debts[j].RestrictedEscrow = nil
				if r.Escrow != nil {
					balance := r.Escrow.Balance
					plan.Debts[j].RestrictedEscrow = &balance
				}
			}
		}
		if target == "" {
			return nil, atItem("loanLiabilities", i, errors.New("create one modeled debt named with the loan ID and supply its rate and payment"))
		}
		for _, s := range sources {
			if s.Target == target || s.AsOf != q.Date {
				return nil, atItem("loanLiabilities", i, errors.New("select each modeled debt once and all source balances at the same close"))
			}
		}
		raw, err := json.Marshal(r)
		if err != nil {
			return nil, err
		}
		source := InventoryForecastSource{Kind: "lender-loan", ReconciliationRevision: Revision(fmt.Sprintf("sha256:%x", sha256.Sum256(raw))), AccountID: q.LoanID, AsOf: q.Date, Amount: r.RemainingDebt, Target: target}
		sources = append(sources, source)
		if r.Escrow != nil {
			source.Target = strings.TrimSuffix(target, "balance") + "restrictedEscrow"
			source.Amount = r.Escrow.Balance
			sources = append(sources, source)
		}
	}
	return sources, nil
}

func (s *LoanPaymentSplit) UnmarshalJSON(raw []byte) error {
	type wire LoanPaymentSplit
	return contractjson.Object(raw, (*wire)(s))
}
func (q *LoanRegisterRequest) UnmarshalJSON(raw []byte) error {
	type wire LoanRegisterRequest
	return contractjson.Object(raw, (*wire)(q))
}
