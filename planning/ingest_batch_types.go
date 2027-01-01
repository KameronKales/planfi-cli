package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// IngestNormalizedBatchMaxItems bounds the total number of items accepted in
	// a single IngestNormalizedBatchRequest.
	IngestNormalizedBatchMaxItems = 2000

	// Canonical IngestItemOutcome status tokens.
	IngestItemStatusApplied                 = "applied"
	IngestItemStatusPendingRecorded         = "pending_recorded"
	IngestItemStatusPromoted                = "promoted"
	IngestItemStatusExpired                 = "expired"
	IngestItemStatusDuplicate               = "duplicate"
	IngestItemStatusCorroborated            = "corroborated"
	IngestItemStatusIgnoredStalePending     = "ignored_stale_pending"
	IngestItemStatusIgnoredStaleObservation = "ignored_stale_observation"
	IngestItemStatusConflict                = "conflict"
	IngestItemStatusInvalid                 = "invalid"

	// Canonical NormalizedBrokerageActivity kinds.
	NormalizedBrokerageKindBuy      = "buy"
	NormalizedBrokerageKindSell     = "sell"
	NormalizedBrokerageKindDividend = "dividend"
	NormalizedBrokerageKindInterest = "interest"
	NormalizedBrokerageKindSplit    = "split"
)

// IngestConflictPolicy selects how IngestNormalizedBatch handles a higher-authority
// source disagreeing with an already-persisted lower-authority observation.
type IngestConflictPolicy string

const (
	IngestConflictPolicyFailClosed              IngestConflictPolicy = "fail_closed"
	IngestConflictPolicyAuthoritativeSupersedes IngestConflictPolicy = "authoritative_supersedes"
)

// IsValid reports whether p is a canonical IngestConflictPolicy value.
func (p IngestConflictPolicy) IsValid() bool {
	return p == IngestConflictPolicyFailClosed || p == IngestConflictPolicyAuthoritativeSupersedes
}

// String returns the canonical wire string for p.
func (p IngestConflictPolicy) String() string { return string(p) }

// IsValidIngestItemStatus reports whether status is a canonical IngestItemOutcome status.
func IsValidIngestItemStatus(status string) bool {
	switch status {
	case IngestItemStatusApplied,
		IngestItemStatusPendingRecorded,
		IngestItemStatusPromoted,
		IngestItemStatusExpired,
		IngestItemStatusDuplicate,
		IngestItemStatusCorroborated,
		IngestItemStatusIgnoredStalePending,
		IngestItemStatusIgnoredStaleObservation,
		IngestItemStatusConflict,
		IngestItemStatusInvalid:
		return true
	default:
		return false
	}
}

// IsValidNormalizedBrokerageActivityKind reports whether kind is buy, sell, dividend, interest, or split.
func IsValidNormalizedBrokerageActivityKind(kind string) bool {
	switch kind {
	case NormalizedBrokerageKindBuy,
		NormalizedBrokerageKindSell,
		NormalizedBrokerageKindDividend,
		NormalizedBrokerageKindInterest,
		NormalizedBrokerageKindSplit:
		return true
	default:
		return false
	}
}

// NormalizedBankTransaction represents one normalized bank/card register
// transaction (pending, posted, or expired) targeting bank:<destination>.
type NormalizedBankTransaction struct {
	ExternalRecordID          string                     `json:"externalRecordId"`
	TargetRef                 SourceTargetRef            `json:"targetRef"`
	Status                    SourceRecordLifecycleState `json:"status"`
	ReplacesPendingExternalID string                     `json:"replacesPendingExternalId,omitempty"`
	EffectiveDate             string                     `json:"effectiveDate"`
	AuthorizedDate            string                     `json:"authorizedDate,omitempty"`
	Amount                    USD                        `json:"amount"`
	Payee                     string                     `json:"payee"`
	BankKind                  string                     `json:"bankKind,omitempty"`
	Memo                      string                     `json:"memo,omitempty"`
	ObservedAt                string                     `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedBankTransaction.
func (t *NormalizedBankTransaction) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ExternalRecordID          string                     `json:"externalRecordId"`
		TargetRef                 SourceTargetRef            `json:"targetRef"`
		Status                    SourceRecordLifecycleState `json:"status"`
		ReplacesPendingExternalID *string                    `json:"replacesPendingExternalId,omitempty"`
		EffectiveDate             string                     `json:"effectiveDate"`
		AuthorizedDate            *string                    `json:"authorizedDate,omitempty"`
		Amount                    USD                        `json:"amount"`
		Payee                     string                     `json:"payee"`
		BankKind                  *string                    `json:"bankKind,omitempty"`
		Memo                      string                     `json:"memo,omitempty"`
		ObservedAt                string                     `json:"observedAt"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	replacesID, err := decodeOtherAssetOptionalString("replacesPendingExternalId", wire.ReplacesPendingExternalID)
	if err != nil {
		return err
	}
	authDate, err := decodeOtherAssetOptionalString("authorizedDate", wire.AuthorizedDate)
	if err != nil {
		return err
	}
	bankKind, err := decodeOtherAssetOptionalString("bankKind", wire.BankKind)
	if err != nil {
		return err
	}
	decoded := NormalizedBankTransaction{
		ExternalRecordID:          wire.ExternalRecordID,
		TargetRef:                 wire.TargetRef,
		Status:                    wire.Status,
		ReplacesPendingExternalID: replacesID,
		EffectiveDate:             wire.EffectiveDate,
		AuthorizedDate:            authDate,
		Amount:                    wire.Amount,
		Payee:                     wire.Payee,
		BankKind:                  bankKind,
		Memo:                      wire.Memo,
		ObservedAt:                wire.ObservedAt,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*t = decoded
	return nil
}

// Validate checks NormalizedBankTransaction invariants and credential hygiene.
func (t NormalizedBankTransaction) Validate() error {
	if err := validateExternalRecordID(t.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", t.ExternalRecordID); err != nil {
		return err
	}
	_, kind, id, err := parseSourceTargetRefParts(string(t.TargetRef))
	if err != nil {
		return contractjson.At("targetRef", err)
	}
	if kind != SourceTargetBank || !budget.ValidEnvelopeID(id) {
		return contractjson.At("targetRef", errors.New("targetRef must be a valid bank:<destination> reference"))
	}
	switch t.Status {
	case SourceRecordStatePending, SourceRecordStatePosted, SourceRecordStateExpired:
	default:
		return contractjson.At("status", errors.New("status must be pending, posted, or expired"))
	}
	if t.ReplacesPendingExternalID != "" {
		if t.Status != SourceRecordStatePosted {
			return contractjson.At("replacesPendingExternalId", errors.New("replacesPendingExternalId is only permitted when status is posted"))
		}
		if err := validateExternalRecordID(t.ReplacesPendingExternalID, SourceRecordMaxExternalIDBytes); err != nil {
			return contractjson.At("replacesPendingExternalId", err)
		}
		if err := ValidateNoCredentialMaterial("replacesPendingExternalId", t.ReplacesPendingExternalID); err != nil {
			return err
		}
	}
	if err := validateOtherAssetEffectiveAt(t.EffectiveDate); err != nil {
		return contractjson.At("effectiveDate", err)
	}
	if t.AuthorizedDate != "" {
		if err := validateOtherAssetEffectiveAt(t.AuthorizedDate); err != nil {
			return contractjson.At("authorizedDate", err)
		}
	}
	if t.Amount.Cents() == 0 {
		return contractjson.At("amount", errors.New("amount must be non-zero"))
	}
	if _, err := normalizeBoundedSingleLine("payee", t.Payee, 200); err != nil {
		return err
	}
	if err := ValidateNoCredentialMaterial("payee", t.Payee); err != nil {
		return err
	}
	if t.BankKind != "" {
		if err := validateBoundedSingleLine("bankKind", t.BankKind, 64); err != nil {
			return err
		}
		if err := ValidateNoCredentialMaterial("bankKind", t.BankKind); err != nil {
			return err
		}
	}
	if err := validateBoundedMultilineNote("memo", t.Memo, DataSourceMaxNotesBytes); err != nil {
		return err
	}
	if _, err := storage.ValidateRecordedAt(t.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// NormalizedBankBalance represents one dated bank/card register balance
// observation targeting bank:<destination>.
type NormalizedBankBalance struct {
	ExternalRecordID string          `json:"externalRecordId"`
	TargetRef        SourceTargetRef `json:"targetRef"`
	EffectiveDate    string          `json:"effectiveDate"`
	Balance          USD             `json:"balance"`
	ObservedAt       string          `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedBankBalance.
func (b *NormalizedBankBalance) UnmarshalJSON(raw []byte) error {
	type wire NormalizedBankBalance
	if err := contractjson.Object(raw, (*wire)(b)); err != nil {
		return err
	}
	return b.Validate()
}

// Validate checks NormalizedBankBalance invariants and credential hygiene.
func (b NormalizedBankBalance) Validate() error {
	if err := validateExternalRecordID(b.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", b.ExternalRecordID); err != nil {
		return err
	}
	_, kind, id, err := parseSourceTargetRefParts(string(b.TargetRef))
	if err != nil {
		return contractjson.At("targetRef", err)
	}
	if kind != SourceTargetBank || !budget.ValidEnvelopeID(id) {
		return contractjson.At("targetRef", errors.New("targetRef must be a valid bank:<destination> reference"))
	}
	if err := validateOtherAssetEffectiveAt(b.EffectiveDate); err != nil {
		return contractjson.At("effectiveDate", err)
	}
	if _, err := storage.ValidateRecordedAt(b.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// NormalizedCardStatement represents one normalized credit card statement
// targeting card:<cardId>.
type NormalizedCardStatement struct {
	ExternalRecordID   string          `json:"externalRecordId"`
	TargetRef          SourceTargetRef `json:"targetRef"`
	StatementCloseDate string          `json:"statementCloseDate"`
	PaymentDate        string          `json:"paymentDate"`
	StatementBalance   USD             `json:"statementBalance"`
	ObservedAt         string          `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedCardStatement.
func (s *NormalizedCardStatement) UnmarshalJSON(raw []byte) error {
	type wire NormalizedCardStatement
	if err := contractjson.Object(raw, (*wire)(s)); err != nil {
		return err
	}
	return s.Validate()
}

// Validate checks NormalizedCardStatement invariants (preserving explicit $0.00).
func (s NormalizedCardStatement) Validate() error {
	if err := validateExternalRecordID(s.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", s.ExternalRecordID); err != nil {
		return err
	}
	_, kind, _, err := parseSourceTargetRefParts(string(s.TargetRef))
	if err != nil {
		return contractjson.At("targetRef", err)
	}
	if kind != SourceTargetCard {
		return contractjson.At("targetRef", errors.New("targetRef must be a card:<cardId> reference"))
	}
	if err := validateOtherAssetEffectiveAt(s.StatementCloseDate); err != nil {
		return contractjson.At("statementCloseDate", err)
	}
	if err := validateOtherAssetEffectiveAt(s.PaymentDate); err != nil {
		return contractjson.At("paymentDate", err)
	}
	if s.PaymentDate < s.StatementCloseDate {
		return contractjson.At("paymentDate", errors.New("paymentDate cannot precede statementCloseDate"))
	}
	if s.StatementBalance.Cents() < 0 {
		return contractjson.At("statementBalance", errors.New("statementBalance must be nonnegative"))
	}
	if _, err := storage.ValidateRecordedAt(s.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// NormalizedBrokerageActivity represents one normalized brokerage trade,
// dividend, interest, or split activity targeting account:<accountId>.
type NormalizedBrokerageActivity struct {
	ExternalRecordID          string                     `json:"externalRecordId"`
	TargetRef                 SourceTargetRef            `json:"targetRef"`
	Status                    SourceRecordLifecycleState `json:"status"`
	ReplacesPendingExternalID string                     `json:"replacesPendingExternalId,omitempty"`
	Kind                      string                     `json:"kind"`
	EffectiveDate             string                     `json:"effectiveDate"`
	Symbol                    string                     `json:"symbol,omitempty"`
	Shares                    *ShareQuantity             `json:"shares,omitempty"`
	Price                     *USD                       `json:"price,omitempty"`
	Commission                *USD                       `json:"commission,omitempty"`
	Amount                    *USD                       `json:"amount,omitempty"`
	TaxCharacter              string                     `json:"taxCharacter,omitempty"`
	LotID                     string                     `json:"lotId,omitempty"`
	LotSelections             []BrokerageLotSelection    `json:"lotSelections,omitempty"`
	NewShares                 int64                      `json:"newShares,omitempty"`
	OldShares                 int64                      `json:"oldShares,omitempty"`
	ObservedAt                string                     `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedBrokerageActivity.
func (a *NormalizedBrokerageActivity) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ExternalRecordID          string                     `json:"externalRecordId"`
		TargetRef                 SourceTargetRef            `json:"targetRef"`
		Status                    SourceRecordLifecycleState `json:"status"`
		ReplacesPendingExternalID *string                    `json:"replacesPendingExternalId,omitempty"`
		Kind                      string                     `json:"kind"`
		EffectiveDate             string                     `json:"effectiveDate"`
		Symbol                    *string                    `json:"symbol,omitempty"`
		Shares                    *ShareQuantity             `json:"shares,omitempty"`
		Price                     *USD                       `json:"price,omitempty"`
		Commission                *USD                       `json:"commission,omitempty"`
		Amount                    *USD                       `json:"amount,omitempty"`
		TaxCharacter              *string                    `json:"taxCharacter,omitempty"`
		LotID                     *string                    `json:"lotId,omitempty"`
		LotSelections             json.RawMessage            `json:"lotSelections,omitempty"`
		NewShares                 int64                      `json:"newShares,omitempty"`
		OldShares                 int64                      `json:"oldShares,omitempty"`
		ObservedAt                string                     `json:"observedAt"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	replacesID, err := decodeOtherAssetOptionalString("replacesPendingExternalId", wire.ReplacesPendingExternalID)
	if err != nil {
		return err
	}
	symbol, err := decodeOtherAssetOptionalString("symbol", wire.Symbol)
	if err != nil {
		return err
	}
	taxChar, err := decodeOtherAssetOptionalString("taxCharacter", wire.TaxCharacter)
	if err != nil {
		return err
	}
	lotID, err := decodeOtherAssetOptionalString("lotId", wire.LotID)
	if err != nil {
		return err
	}
	lotSelections, err := decodeStrictSlice[BrokerageLotSelection](wire.LotSelections)
	if err != nil {
		return contractjson.At("lotSelections", err)
	}
	decoded := NormalizedBrokerageActivity{
		ExternalRecordID:          wire.ExternalRecordID,
		TargetRef:                 wire.TargetRef,
		Status:                    wire.Status,
		ReplacesPendingExternalID: replacesID,
		Kind:                      wire.Kind,
		EffectiveDate:             wire.EffectiveDate,
		Symbol:                    symbol,
		Shares:                    wire.Shares,
		Price:                     wire.Price,
		Commission:                wire.Commission,
		Amount:                    wire.Amount,
		TaxCharacter:              taxChar,
		LotID:                     lotID,
		LotSelections:             lotSelections,
		NewShares:                 wire.NewShares,
		OldShares:                 wire.OldShares,
		ObservedAt:                wire.ObservedAt,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*a = decoded
	return nil
}

// Validate checks NormalizedBrokerageActivity structural invariants.
func (a NormalizedBrokerageActivity) Validate() error {
	if err := validateExternalRecordID(a.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", a.ExternalRecordID); err != nil {
		return err
	}
	_, kind, _, err := parseSourceTargetRefParts(string(a.TargetRef))
	if err != nil {
		return contractjson.At("targetRef", err)
	}
	if kind != SourceTargetAccount {
		return contractjson.At("targetRef", errors.New("targetRef must be an account:<accountId> reference"))
	}
	switch a.Status {
	case SourceRecordStatePending, SourceRecordStatePosted, SourceRecordStateExpired:
	default:
		return contractjson.At("status", errors.New("status must be pending, posted, or expired"))
	}
	if a.ReplacesPendingExternalID != "" {
		if a.Status != SourceRecordStatePosted {
			return contractjson.At("replacesPendingExternalId", errors.New("replacesPendingExternalId is only permitted when status is posted"))
		}
		if err := validateExternalRecordID(a.ReplacesPendingExternalID, SourceRecordMaxExternalIDBytes); err != nil {
			return contractjson.At("replacesPendingExternalId", err)
		}
		if err := ValidateNoCredentialMaterial("replacesPendingExternalId", a.ReplacesPendingExternalID); err != nil {
			return err
		}
	}
	if !IsValidNormalizedBrokerageActivityKind(a.Kind) {
		return contractjson.At("kind", errors.New("kind must be buy, sell, dividend, interest, or split"))
	}
	if err := validateOtherAssetEffectiveAt(a.EffectiveDate); err != nil {
		return contractjson.At("effectiveDate", err)
	}
	if a.Symbol != "" {
		if err := ValidateNoCredentialMaterial("symbol", a.Symbol); err != nil {
			return err
		}
	}
	if a.LotID != "" {
		if err := ValidateNoCredentialMaterial("lotId", a.LotID); err != nil {
			return err
		}
	}
	if _, err := storage.ValidateRecordedAt(a.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// NormalizedAccountValuation represents one dated account or other-asset
// balance/holdings observation targeting account:<id> or other:<id>.
type NormalizedAccountValuation struct {
	ExternalRecordID string              `json:"externalRecordId"`
	TargetRef        SourceTargetRef     `json:"targetRef"`
	EffectiveDate    string              `json:"effectiveDate"`
	Balance          USD                 `json:"balance"`
	Holdings         []InvestmentHolding `json:"holdings,omitempty"`
	ObservedAt       string              `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedAccountValuation.
func (v *NormalizedAccountValuation) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ExternalRecordID string          `json:"externalRecordId"`
		TargetRef        SourceTargetRef `json:"targetRef"`
		EffectiveDate    string          `json:"effectiveDate"`
		Balance          USD             `json:"balance"`
		Holdings         json.RawMessage `json:"holdings,omitempty"`
		ObservedAt       string          `json:"observedAt"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	holdings, err := decodeStrictSlice[InvestmentHolding](wire.Holdings)
	if err != nil {
		return contractjson.At("holdings", err)
	}
	decoded := NormalizedAccountValuation{
		ExternalRecordID: wire.ExternalRecordID,
		TargetRef:        wire.TargetRef,
		EffectiveDate:    wire.EffectiveDate,
		Balance:          wire.Balance,
		Holdings:         holdings,
		ObservedAt:       wire.ObservedAt,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*v = decoded
	return nil
}

// Validate checks NormalizedAccountValuation invariants (preserving explicit $0.00).
func (v NormalizedAccountValuation) Validate() error {
	if err := validateExternalRecordID(v.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", v.ExternalRecordID); err != nil {
		return err
	}
	_, kind, _, err := parseSourceTargetRefParts(string(v.TargetRef))
	if err != nil {
		return contractjson.At("targetRef", err)
	}
	if kind != SourceTargetAccount && kind != SourceTargetOther {
		return contractjson.At("targetRef", errors.New("targetRef must be an account:<id> or other:<id> reference"))
	}
	if err := validateOtherAssetEffectiveAt(v.EffectiveDate); err != nil {
		return contractjson.At("effectiveDate", err)
	}
	if v.Balance.Cents() < 0 {
		return contractjson.At("balance", errors.New("balance must be nonnegative"))
	}
	if _, err := storage.ValidateRecordedAt(v.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// NormalizedQuote represents one dated market price observation in the global
// prices domain.
type NormalizedQuote struct {
	ExternalRecordID string    `json:"externalRecordId"`
	Symbol           string    `json:"symbol"`
	Price            UnitPrice `json:"price"`
	AsOf             string    `json:"asOf"`
	ObservedAt       string    `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedQuote.
func (q *NormalizedQuote) UnmarshalJSON(raw []byte) error {
	type wire NormalizedQuote
	if err := contractjson.Object(raw, (*wire)(q)); err != nil {
		return err
	}
	return q.Validate()
}

// Validate checks NormalizedQuote invariants.
func (q NormalizedQuote) Validate() error {
	if err := validateExternalRecordID(q.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", q.ExternalRecordID); err != nil {
		return err
	}
	if strings.TrimSpace(q.Symbol) == "" {
		return contractjson.At("symbol", errors.New("symbol must be nonblank"))
	}
	if err := ValidateNoCredentialMaterial("symbol", q.Symbol); err != nil {
		return err
	}
	if _, err := storage.ValidateRecordedAt(q.AsOf); err != nil {
		return contractjson.At("asOf", contractjson.Invalid(err))
	}
	if _, err := storage.ValidateRecordedAt(q.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// NormalizedLiabilityBalance represents one dated liability balance observation
// targeting loan:<loanId>.
type NormalizedLiabilityBalance struct {
	ExternalRecordID string          `json:"externalRecordId"`
	TargetRef        SourceTargetRef `json:"targetRef"`
	EffectiveDate    string          `json:"effectiveDate"`
	RemainingBalance USD             `json:"remainingBalance"`
	EscrowBalance    *USD            `json:"escrowBalance,omitempty"`
	ObservedAt       string          `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedLiabilityBalance.
func (l *NormalizedLiabilityBalance) UnmarshalJSON(raw []byte) error {
	type wire NormalizedLiabilityBalance
	if err := contractjson.Object(raw, (*wire)(l)); err != nil {
		return err
	}
	return l.Validate()
}

// Validate checks NormalizedLiabilityBalance invariants.
func (l NormalizedLiabilityBalance) Validate() error {
	if err := validateExternalRecordID(l.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", l.ExternalRecordID); err != nil {
		return err
	}
	_, kind, _, err := parseSourceTargetRefParts(string(l.TargetRef))
	if err != nil {
		return contractjson.At("targetRef", err)
	}
	if kind != SourceTargetLoan {
		return contractjson.At("targetRef", errors.New("targetRef must be a loan:<loanId> reference"))
	}
	if err := validateOtherAssetEffectiveAt(l.EffectiveDate); err != nil {
		return contractjson.At("effectiveDate", err)
	}
	if l.RemainingBalance.Cents() < 0 {
		return contractjson.At("remainingBalance", errors.New("remainingBalance must be nonnegative"))
	}
	if _, err := storage.ValidateRecordedAt(l.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// NormalizedPayrollObservation represents one dated payroll observation
// targeting entity:<entityId> with exact-cent deduction fields.
type NormalizedPayrollObservation struct {
	ExternalRecordID   string          `json:"externalRecordId"`
	TargetRef          SourceTargetRef `json:"targetRef"`
	EffectiveDate      string          `json:"effectiveDate"`
	Employer           string          `json:"employer"`
	GrossPay           USD             `json:"grossPay"`
	NetPay             USD             `json:"netPay"`
	FederalTaxWithheld *USD            `json:"federalTaxWithheld,omitempty"`
	StateTaxWithheld   *USD            `json:"stateTaxWithheld,omitempty"`
	SocialSecurityTax  *USD            `json:"socialSecurityTax,omitempty"`
	MedicareTax        *USD            `json:"medicareTax,omitempty"`
	PreTaxRetirement   *USD            `json:"preTaxRetirement,omitempty"`
	RothRetirement     *USD            `json:"rothRetirement,omitempty"`
	HSAContribution    *USD            `json:"hsaContribution,omitempty"`
	HealthInsurance    *USD            `json:"healthInsurance,omitempty"`
	OtherDeductions    *USD            `json:"otherDeductions,omitempty"`
	ObservedAt         string          `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedPayrollObservation.
func (p *NormalizedPayrollObservation) UnmarshalJSON(raw []byte) error {
	type wire NormalizedPayrollObservation
	if err := contractjson.Object(raw, (*wire)(p)); err != nil {
		return err
	}
	return p.Validate()
}

// Validate checks NormalizedPayrollObservation structural invariants and hygiene.
func (p NormalizedPayrollObservation) Validate() error {
	if err := validateExternalRecordID(p.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", p.ExternalRecordID); err != nil {
		return err
	}
	_, kind, _, err := parseSourceTargetRefParts(string(p.TargetRef))
	if err != nil {
		return contractjson.At("targetRef", err)
	}
	if kind != SourceTargetEntity {
		return contractjson.At("targetRef", errors.New("targetRef must be an entity:<entityId> reference"))
	}
	if err := validateOtherAssetEffectiveAt(p.EffectiveDate); err != nil {
		return contractjson.At("effectiveDate", err)
	}
	if _, err := normalizeBoundedSingleLine("employer", p.Employer, 160); err != nil {
		return err
	}
	if err := ValidateNoCredentialMaterial("employer", p.Employer); err != nil {
		return err
	}
	if p.GrossPay.Cents() < 0 {
		return contractjson.At("grossPay", errors.New("grossPay must be nonnegative"))
	}
	if p.NetPay.Cents() < 0 {
		return contractjson.At("netPay", errors.New("netPay must be nonnegative"))
	}
	for _, d := range []struct {
		field string
		val   *USD
	}{
		{"federalTaxWithheld", p.FederalTaxWithheld},
		{"stateTaxWithheld", p.StateTaxWithheld},
		{"socialSecurityTax", p.SocialSecurityTax},
		{"medicareTax", p.MedicareTax},
		{"preTaxRetirement", p.PreTaxRetirement},
		{"rothRetirement", p.RothRetirement},
		{"hsaContribution", p.HSAContribution},
		{"healthInsurance", p.HealthInsurance},
		{"otherDeductions", p.OtherDeductions},
	} {
		if d.val != nil && d.val.Cents() < 0 {
			return contractjson.At(d.field, fmt.Errorf("%s must be nonnegative", d.field))
		}
	}
	if _, err := storage.ValidateRecordedAt(p.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// IngestNormalizedBatchRequest is the provider-independent normalized batch
// intake request supporting dryRun validation and atomic commit.
type IngestNormalizedBatchRequest struct {
	SourceID            string                         `json:"sourceId"`
	DryRun              bool                           `json:"dryRun,omitempty"`
	ConflictPolicy      IngestConflictPolicy           `json:"conflictPolicy,omitempty"`
	ImportedAt          string                         `json:"importedAt,omitempty"`
	EffectiveAt         string                         `json:"effectiveAt,omitempty"`
	ActorEntityID       string                         `json:"actorEntityId,omitempty"`
	SourceDocID         string                         `json:"sourceDocId,omitempty"`
	ProposalID          string                         `json:"proposalId,omitempty"`
	BankTransactions    []NormalizedBankTransaction    `json:"bankTransactions,omitempty"`
	BankBalances        []NormalizedBankBalance        `json:"bankBalances,omitempty"`
	CardStatements      []NormalizedCardStatement      `json:"cardStatements,omitempty"`
	BrokerageActivities []NormalizedBrokerageActivity  `json:"brokerageActivities,omitempty"`
	AccountValuations   []NormalizedAccountValuation   `json:"accountValuations,omitempty"`
	Quotes              []NormalizedQuote              `json:"quotes,omitempty"`
	LiabilityBalances   []NormalizedLiabilityBalance   `json:"liabilityBalances,omitempty"`
	PayrollObservations []NormalizedPayrollObservation `json:"payrollObservations,omitempty"`
	CoverageUpdate      *RecordSyncCoverageRequest     `json:"coverageUpdate,omitempty"`
	StandingAuth        *StandingAuthContext           `json:"standingAuth,omitempty"`
}

// ItemCount returns the total number of normalized items across all 8 item slices.
func (r IngestNormalizedBatchRequest) ItemCount() int {
	return len(r.BankTransactions) +
		len(r.BankBalances) +
		len(r.CardStatements) +
		len(r.BrokerageActivities) +
		len(r.AccountValuations) +
		len(r.Quotes) +
		len(r.LiabilityBalances) +
		len(r.PayrollObservations)
}

// UnmarshalJSON strictly decodes IngestNormalizedBatchRequest.
func (r *IngestNormalizedBatchRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		SourceID            string                     `json:"sourceId"`
		DryRun              bool                       `json:"dryRun,omitempty"`
		ConflictPolicy      *IngestConflictPolicy      `json:"conflictPolicy,omitempty"`
		ImportedAt          *string                    `json:"importedAt,omitempty"`
		EffectiveAt         *string                    `json:"effectiveAt,omitempty"`
		ActorEntityID       *string                    `json:"actorEntityId,omitempty"`
		SourceDocID         *string                    `json:"sourceDocId,omitempty"`
		ProposalID          *string                    `json:"proposalId,omitempty"`
		BankTransactions    json.RawMessage            `json:"bankTransactions,omitempty"`
		BankBalances        json.RawMessage            `json:"bankBalances,omitempty"`
		CardStatements      json.RawMessage            `json:"cardStatements,omitempty"`
		BrokerageActivities json.RawMessage            `json:"brokerageActivities,omitempty"`
		AccountValuations   json.RawMessage            `json:"accountValuations,omitempty"`
		Quotes              json.RawMessage            `json:"quotes,omitempty"`
		LiabilityBalances   json.RawMessage            `json:"liabilityBalances,omitempty"`
		PayrollObservations json.RawMessage            `json:"payrollObservations,omitempty"`
		CoverageUpdate      *RecordSyncCoverageRequest `json:"coverageUpdate,omitempty"`
		StandingAuth        json.RawMessage            `json:"standingAuth,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var conflictPolicy IngestConflictPolicy
	if wire.ConflictPolicy != nil {
		if strings.TrimSpace(string(*wire.ConflictPolicy)) == "" {
			return contractjson.At("conflictPolicy", errors.New("conflictPolicy must be fail_closed or authoritative_supersedes"))
		}
		conflictPolicy = *wire.ConflictPolicy
	}
	importedAt, err := decodeOtherAssetOptionalString("importedAt", wire.ImportedAt)
	if err != nil {
		return err
	}
	effectiveAt, err := decodeOtherAssetOptionalString("effectiveAt", wire.EffectiveAt)
	if err != nil {
		return err
	}
	actorID, err := decodeOtherAssetOptionalString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOtherAssetOptionalString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	bankTx, err := decodeStrictSlice[NormalizedBankTransaction](wire.BankTransactions)
	if err != nil {
		return contractjson.At("bankTransactions", err)
	}
	bankBal, err := decodeStrictSlice[NormalizedBankBalance](wire.BankBalances)
	if err != nil {
		return contractjson.At("bankBalances", err)
	}
	cardStmts, err := decodeStrictSlice[NormalizedCardStatement](wire.CardStatements)
	if err != nil {
		return contractjson.At("cardStatements", err)
	}
	brokActs, err := decodeStrictSlice[NormalizedBrokerageActivity](wire.BrokerageActivities)
	if err != nil {
		return contractjson.At("brokerageActivities", err)
	}
	acctVals, err := decodeStrictSlice[NormalizedAccountValuation](wire.AccountValuations)
	if err != nil {
		return contractjson.At("accountValuations", err)
	}
	quotesList, err := decodeStrictSlice[NormalizedQuote](wire.Quotes)
	if err != nil {
		return contractjson.At("quotes", err)
	}
	liabBals, err := decodeStrictSlice[NormalizedLiabilityBalance](wire.LiabilityBalances)
	if err != nil {
		return contractjson.At("liabilityBalances", err)
	}
	payrolls, err := decodeStrictSlice[NormalizedPayrollObservation](wire.PayrollObservations)
	if err != nil {
		return contractjson.At("payrollObservations", err)
	}
	standingAuth, err := decodeOptionalStandingAuthContext("standingAuth", wire.StandingAuth)
	if err != nil {
		return err
	}
	decoded := IngestNormalizedBatchRequest{
		SourceID:            wire.SourceID,
		DryRun:              wire.DryRun,
		ConflictPolicy:      conflictPolicy,
		ImportedAt:          importedAt,
		EffectiveAt:         effectiveAt,
		ActorEntityID:       actorID,
		SourceDocID:         sourceDocID,
		ProposalID:          proposalID,
		BankTransactions:    bankTx,
		BankBalances:        bankBal,
		CardStatements:      cardStmts,
		BrokerageActivities: brokActs,
		AccountValuations:   acctVals,
		Quotes:              quotesList,
		LiabilityBalances:   liabBals,
		PayrollObservations: payrolls,
		CoverageUpdate:      wire.CoverageUpdate,
		StandingAuth:        standingAuth,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks IngestNormalizedBatchRequest invariants, batch size cap, and
// credential hygiene.
func (r IngestNormalizedBatchRequest) Validate() error {
	if err := ValidateDataSourceID(r.SourceID); err != nil {
		return contractjson.At("sourceId", err)
	}
	if r.ConflictPolicy != "" && !r.ConflictPolicy.IsValid() {
		return contractjson.At("conflictPolicy", errors.New("conflictPolicy must be fail_closed or authoritative_supersedes"))
	}
	if r.ImportedAt != "" {
		if _, err := storage.ValidateRecordedAt(r.ImportedAt); err != nil {
			return contractjson.At("importedAt", contractjson.Invalid(err))
		}
	}
	if r.EffectiveAt != "" {
		if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
			return contractjson.At("effectiveAt", err)
		}
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return err
	}
	total := r.ItemCount()
	if total == 0 && r.CoverageUpdate == nil {
		return contractjson.Invalid(errors.New("batch must contain at least one normalized item or coverageUpdate"))
	}
	if total > IngestNormalizedBatchMaxItems {
		return contractjson.Invalid(fmt.Errorf("batch item count %d exceeds maximum of %d items", total, IngestNormalizedBatchMaxItems))
	}
	for i, item := range r.BankTransactions {
		if err := item.Validate(); err != nil {
			return contractjson.At("bankTransactions", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, item := range r.BankBalances {
		if err := item.Validate(); err != nil {
			return contractjson.At("bankBalances", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, item := range r.CardStatements {
		if err := item.Validate(); err != nil {
			return contractjson.At("cardStatements", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, item := range r.BrokerageActivities {
		if err := item.Validate(); err != nil {
			return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, item := range r.AccountValuations {
		if err := item.Validate(); err != nil {
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, item := range r.Quotes {
		if err := item.Validate(); err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, item := range r.LiabilityBalances {
		if err := item.Validate(); err != nil {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, item := range r.PayrollObservations {
		if err := item.Validate(); err != nil {
			return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
		}
	}
	if r.CoverageUpdate != nil {
		if err := r.CoverageUpdate.Validate(); err != nil {
			return contractjson.At("coverageUpdate", err)
		}
		if r.CoverageUpdate.SourceID != r.SourceID {
			return contractjson.At("coverageUpdate", contractjson.At("sourceId", fmt.Errorf("coverageUpdate.sourceId %q must match batch sourceId %q", r.CoverageUpdate.SourceID, r.SourceID)))
		}
	}
	if r.StandingAuth != nil {
		if err := r.StandingAuth.Validate(); err != nil {
			return contractjson.At("standingAuth", err)
		}
	}
	return nil
}

// IngestItemOutcome reports the deterministic per-item outcome of an
// IngestNormalizedBatch evaluation or commit.
type IngestItemOutcome struct {
	ItemType           string                          `json:"itemType"`
	Domain             DataSourceDomain                `json:"domain"`
	TargetRef          SourceTargetRef                 `json:"targetRef,omitempty"`
	ExternalRecordID   string                          `json:"externalRecordId"`
	Status             string                          `json:"status"`
	LifecycleState     SourceRecordLifecycleState      `json:"lifecycleState,omitempty"`
	CanonicalRecordRef string                          `json:"canonicalRecordRef,omitempty"`
	SourceRecordID     string                          `json:"sourceRecordId,omitempty"`
	Conflict           *IngestItemConflict             `json:"conflict,omitempty"`
	FieldProvenance    map[string]FieldProvenanceEntry `json:"fieldProvenance,omitempty"`
}

// IngestNormalizedBatchResult is the deterministic outcome returned by
// IngestNormalizedBatch in both dryRun and commit modes.
type IngestNormalizedBatchResult struct {
	SourceID          string                           `json:"sourceId"`
	DryRun            bool                             `json:"dryRun"`
	Ready             bool                             `json:"ready"`
	Applied           bool                             `json:"applied"`
	TotalItems        int                              `json:"totalItems"`
	AppliedCount      int                              `json:"appliedCount"`
	PendingCount      int                              `json:"pendingCount"`
	PromotedCount     int                              `json:"promotedCount"`
	ExpiredCount      int                              `json:"expiredCount"`
	DuplicateCount    int                              `json:"duplicateCount"`
	CorroboratedCount int                              `json:"corroboratedCount"`
	IgnoredStaleCount int                              `json:"ignoredStaleCount"`
	ConflictCount     int                              `json:"conflictCount"`
	Items             []IngestItemOutcome              `json:"items"`
	Conflicts         []IngestItemConflict             `json:"conflicts,omitempty"`
	Coverage          *VersionedEnvelope[SyncCoverage] `json:"coverage,omitempty"`
}
