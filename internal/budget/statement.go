package budget

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	CrossAccountLinkInvestmentContribution = "investment_contribution"
	CrossAccountLinkInvestmentWithdrawal   = "investment_withdrawal"
	CrossAccountLinkPayrollNetDeposit      = "payroll_net_deposit"
)

// CrossAccountLink links a deposit bank posting to an external investment flow
// or payroll net deposit with exact-cent principal and fee conservation.
type CrossAccountLink struct {
	Kind             string `json:"kind"`
	LinkID           string `json:"linkId"`
	TargetRef        string `json:"targetRef"`
	InvestmentFlowID string `json:"investmentFlowId,omitempty"`
	SourceRecordID   string `json:"sourceRecordId,omitempty"`
	PrincipalCents   int64  `json:"principalCents"`
	FeeCents         int64  `json:"feeCents,omitempty"`
}

func validateCrossAccountLabel(field, value string) error {
	if value == "" {
		return contractjson.At(field, fmt.Errorf("%s must be nonempty", field))
	}
	if !utf8.ValidString(value) {
		return contractjson.At(field, fmt.Errorf("%s must be valid UTF-8", field))
	}
	if strings.TrimSpace(value) != value {
		return contractjson.At(field, fmt.Errorf("%s must not have surrounding whitespace", field))
	}
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return contractjson.At(field, fmt.Errorf("%s must not contain control characters", field))
	}
	return nil
}

func isCrossAccountRefUnreserved(b byte) bool {
	return ('A' <= b && b <= 'Z') ||
		('a' <= b && b <= 'z') ||
		('0' <= b && b <= '9') ||
		b == '-' || b == '.' || b == '_' || b == '~'
}

func fromCrossAccountUpperHex(b byte) (byte, bool) {
	switch {
	case '0' <= b && b <= '9':
		return b - '0', true
	case 'A' <= b && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func validateCrossAccountTargetRef(raw, wantKind string) error {
	if !utf8.ValidString(raw) {
		return contractjson.At("targetRef", errors.New("targetRef must be valid UTF-8"))
	}
	prefix, encoded, ok := strings.Cut(raw, ":")
	if !ok {
		return contractjson.At("targetRef", fmt.Errorf("targetRef must have format %s:<encoded-id>", wantKind))
	}
	if prefix != wantKind {
		return contractjson.At("targetRef", fmt.Errorf("targetRef prefix %q must be %q", prefix, wantKind))
	}
	if encoded == "" {
		return contractjson.At("targetRef", errors.New("targetRef ID must be nonempty"))
	}
	decoded := make([]byte, 0, len(encoded))
	for i := 0; i < len(encoded); i++ {
		c := encoded[i]
		switch {
		case c == ':':
			return contractjson.At("targetRef", errors.New("targetRef must not contain extra raw colons; encode ':' as %3A"))
		case isCrossAccountRefUnreserved(c):
			decoded = append(decoded, c)
		case c == '%':
			if i+2 >= len(encoded) {
				return contractjson.At("targetRef", errors.New("targetRef has truncated percent-encoding"))
			}
			hi, okHi := fromCrossAccountUpperHex(encoded[i+1])
			lo, okLo := fromCrossAccountUpperHex(encoded[i+2])
			if !okHi || !okLo {
				return contractjson.At("targetRef", errors.New("targetRef percent-encoding must use uppercase hexadecimal %HH"))
			}
			val := (hi << 4) | lo
			if isCrossAccountRefUnreserved(val) {
				return contractjson.At("targetRef", fmt.Errorf("targetRef must not percent-encode unreserved byte %%%c%c", encoded[i+1], encoded[i+2]))
			}
			decoded = append(decoded, val)
			i += 2
		default:
			return contractjson.At("targetRef", fmt.Errorf("targetRef contains unencoded non-unreserved byte 0x%02X", c))
		}
	}
	if !utf8.Valid(decoded) {
		return contractjson.At("targetRef", errors.New("targetRef decoded ID must be valid UTF-8"))
	}
	id := string(decoded)
	if strings.TrimSpace(id) != id {
		return contractjson.At("targetRef", errors.New("targetRef ID must not have surrounding whitespace"))
	}
	if strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return contractjson.At("targetRef", errors.New("targetRef ID must not contain control characters"))
	}
	return nil
}

// Validate enforces exact-cent conservation and target/ID invariants for l
// against its owning bank posting amount in signed USD cents.
func (l CrossAccountLink) Validate(postingCents int64) error {
	if err := validateCrossAccountLabel("linkId", l.LinkID); err != nil {
		return contractjson.At("crossAccountLink", err)
	}
	if l.PrincipalCents <= 0 {
		return contractjson.At("crossAccountLink", contractjson.At("principalCents", errors.New("principalCents must be positive")))
	}
	if l.FeeCents < 0 {
		return contractjson.At("crossAccountLink", contractjson.At("feeCents", errors.New("feeCents must be nonnegative")))
	}
	switch l.Kind {
	case CrossAccountLinkInvestmentContribution:
		if err := validateCrossAccountTargetRef(l.TargetRef, "account"); err != nil {
			return contractjson.At("crossAccountLink", err)
		}
		if err := validateCrossAccountLabel("investmentFlowId", l.InvestmentFlowID); err != nil {
			return contractjson.At("crossAccountLink", err)
		}
		if l.SourceRecordID != "" {
			return contractjson.At("crossAccountLink", contractjson.At("sourceRecordId", errors.New("sourceRecordId must be empty for investment_contribution")))
		}
		if postingCents >= 0 || postingCents == math.MinInt64 {
			return contractjson.At("crossAccountLink", errors.New("investment_contribution requires a negative bank posting amount"))
		}
		if l.FeeCents > math.MaxInt64-l.PrincipalCents || -postingCents != l.PrincipalCents+l.FeeCents {
			return contractjson.At("crossAccountLink", errors.New("investment_contribution must satisfy -posting.Cents == principalCents + feeCents"))
		}
	case CrossAccountLinkInvestmentWithdrawal:
		if err := validateCrossAccountTargetRef(l.TargetRef, "account"); err != nil {
			return contractjson.At("crossAccountLink", err)
		}
		if err := validateCrossAccountLabel("investmentFlowId", l.InvestmentFlowID); err != nil {
			return contractjson.At("crossAccountLink", err)
		}
		if l.SourceRecordID != "" {
			return contractjson.At("crossAccountLink", contractjson.At("sourceRecordId", errors.New("sourceRecordId must be empty for investment_withdrawal")))
		}
		if postingCents <= 0 {
			return contractjson.At("crossAccountLink", errors.New("investment_withdrawal requires a positive bank posting amount"))
		}
		if l.FeeCents > math.MaxInt64-postingCents || postingCents+l.FeeCents != l.PrincipalCents {
			return contractjson.At("crossAccountLink", errors.New("investment_withdrawal must satisfy posting.Cents + feeCents == principalCents"))
		}
	case CrossAccountLinkPayrollNetDeposit:
		if err := validateCrossAccountTargetRef(l.TargetRef, "entity"); err != nil {
			return contractjson.At("crossAccountLink", err)
		}
		if err := validateCrossAccountLabel("sourceRecordId", l.SourceRecordID); err != nil {
			return contractjson.At("crossAccountLink", err)
		}
		if l.InvestmentFlowID != "" {
			return contractjson.At("crossAccountLink", contractjson.At("investmentFlowId", errors.New("investmentFlowId must be empty for payroll_net_deposit")))
		}
		if postingCents <= 0 {
			return contractjson.At("crossAccountLink", errors.New("payroll_net_deposit requires a positive bank posting amount"))
		}
		if l.FeeCents != 0 {
			return contractjson.At("crossAccountLink", contractjson.At("feeCents", errors.New("payroll_net_deposit requires feeCents == 0")))
		}
		if postingCents != l.PrincipalCents {
			return contractjson.At("crossAccountLink", errors.New("payroll_net_deposit must satisfy posting.Cents == principalCents"))
		}
	default:
		return contractjson.At("crossAccountLink", contractjson.At("kind", fmt.Errorf("unsupported cross-account link kind %q", l.Kind)))
	}
	return nil
}

// BankPosting preserves a bank observation separately from editable schedules.
type BankPosting struct {
	NativeTransferID                  string            `json:",omitempty"`
	LocallyNamed                      bool              `json:",omitempty"`
	FromCSV                           bool              `json:",omitempty"`
	LoanPayment                       *LoanPayment      `json:",omitempty"`
	CrossAccountLink                  *CrossAccountLink `json:",omitempty"`
	MerchantRuleID                    string            `json:",omitempty"`
	MerchantRuleRevision              string            `json:",omitempty"`
	CreditCard                        bool              `json:",omitempty"`
	CardPayment                       bool              `json:",omitempty"`
	LastCorrectionID                  string            `json:",omitempty"`
	Deleted                           bool              `json:",omitempty"`
	ScheduleDate                      string            `json:",omitempty"`
	Correction                        *BankCorrection   `json:"-"`
	Bank, Account, Destination, FITID string
	Date, Name, Schedule, Key         string
	Allocations                       []PostingAllocation `json:",omitempty"`
	Cents                             int64
	Revision                          string `json:"-"`
	TransferID                        string `json:",omitempty"`
	Counterparty                      string `json:",omitempty"`
	BankKind                          string `json:",omitempty"`
	CloseDate                         string `json:",omitempty"`
	CloseCents                        int64  `json:",omitempty"`
	SourceID                          string `json:",omitempty"`
	ExternalRecordID                  string `json:",omitempty"`
	ObservedAt                        string `json:",omitempty"`
	ImportedAt                        string `json:",omitempty"`
	SourceDocID                       string `json:",omitempty"`
}

// ValidateCrossAccountLink checks mutual exclusivity with other posting
// classifications and exact-cent conservation whenever CrossAccountLink is set.
func (p BankPosting) ValidateCrossAccountLink() error {
	if p.CrossAccountLink == nil {
		return nil
	}
	if p.CreditCard {
		return contractjson.At("crossAccountLink", errors.New("credit-card postings cannot carry a crossAccountLink"))
	}
	if p.TransferID != "" {
		return contractjson.At("crossAccountLink", errors.New("crossAccountLink is mutually exclusive with TransferID"))
	}
	if p.NativeTransferID != "" {
		return contractjson.At("crossAccountLink", errors.New("crossAccountLink is mutually exclusive with NativeTransferID"))
	}
	if p.CardPayment {
		return contractjson.At("crossAccountLink", errors.New("crossAccountLink is mutually exclusive with CardPayment"))
	}
	if p.LoanPayment != nil {
		return contractjson.At("crossAccountLink", errors.New("crossAccountLink is mutually exclusive with LoanPayment"))
	}
	if p.Schedule != "" {
		return contractjson.At("crossAccountLink", errors.New("crossAccountLink is mutually exclusive with Schedule"))
	}
	return p.CrossAccountLink.Validate(p.Cents)
}

func SaveBankPosting(ctx context.Context, tx storage.Writer, p BankPosting) error {
	if err := p.ValidateCrossAccountLink(); err != nil {
		return err
	}
	_, err := (store{tx}).save(ctx, "@bank/"+p.Key, p.Revision, p)
	return err
}

// MatchedDate preserves the schedule occurrence that was cleared, including
// when a correction changes the effective date of the bank posting.
func (p BankPosting) MatchedDate() string {
	if p.ScheduleDate != "" {
		return p.ScheduleDate
	}
	return p.Date
}

// SaveCSVReference records an explicitly reviewed source row alongside its posting.
// Its source-bound key remains valid after account reclassification or corrections.
func SaveCSVReference(ctx context.Context, tx storage.Writer, token, fitID string) error {
	_, err := (store{tx}).save(ctx, "@bank-csv-reference/"+token, "", fitID)
	return err
}
