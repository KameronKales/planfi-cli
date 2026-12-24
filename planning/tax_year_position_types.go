package planning

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// TaxYearPositionSchemaVersion is the current VersionedEnvelope
	// schemaVersion for TaxYearPosition payloads.
	TaxYearPositionSchemaVersion = 1

	taxYearPositionCollection         = "taxyearposition"
	taxYearPositionCurrentCollection  = "v1/taxyearposition"
	taxYearPositionRevisionCollection = "v1/taxyearpositionrev"

	// TaxYearPositionMinTaxYear and TaxYearPositionMaxTaxYear bound valid
	// 4-digit TaxYearPosition tax years.
	TaxYearPositionMinTaxYear = 1900
	TaxYearPositionMaxTaxYear = 2199

	// TaxYearPositionMaxAmountCents is the inclusive upper bound
	// ($1,000,000,000.00) for exact-cent nonnegative USD fields on
	// TaxYearPosition.
	TaxYearPositionMaxAmountCents int64 = 100_000_000_000

	// TaxYearPositionMaxEstimatedPayments caps estimatedTaxPayments entries.
	TaxYearPositionMaxEstimatedPayments = 64
	// TaxYearPositionMaxWithholdingSnapshots caps withholdingSnapshots entries.
	TaxYearPositionMaxWithholdingSnapshots = 64
	// TaxYearPositionMaxDocumentRefIDs caps top-level documentRefIds entries.
	TaxYearPositionMaxDocumentRefIDs = 100
	// TaxYearPositionMaxFITIDRunes caps EstimatedTaxPaymentRecord.BankPostingFITID.
	TaxYearPositionMaxFITIDRunes = 128
	// TaxYearPositionMaxEarnerIDRunes caps TaxWithholdingSnapshot.EarnerID.
	TaxYearPositionMaxEarnerIDRunes = 64
	// TaxYearPositionMaxPaymentNotesBytes caps EstimatedTaxPaymentRecord.Notes.
	TaxYearPositionMaxPaymentNotesBytes = 512
	// TaxYearPositionMaxNotesBytes caps TaxYearPosition.Notes.
	TaxYearPositionMaxNotesBytes = 2048

	// Canonical TaxYearPosition filingStatus values.
	TaxYearFilingStatusSingle          = "single"
	TaxYearFilingStatusMarriedJoint    = "married_joint"
	TaxYearFilingStatusMarriedSeparate = "married_separate"
	TaxYearFilingStatusHeadOfHousehold = "head_of_household"

	// Canonical tax jurisdiction values.
	TaxJurisdictionFederal = "federal"
	TaxJurisdictionState   = "state"

	// Canonical TaxWithholdingSnapshot source values.
	TaxWithholdingSourceW2      = "w2"
	TaxWithholdingSource1099Int = "1099_int"
	TaxWithholdingSource1099Div = "1099_div"
	TaxWithholdingSource1099B   = "1099_b"
	TaxWithholdingSource1099R   = "1099_r"
	TaxWithholdingSource1099NEC = "1099_nec"
	TaxWithholdingSourceK1      = "k1"
	TaxWithholdingSourceOther   = "other"
)

// IsValidTaxYearFilingStatus reports whether status is one of the four
// supported TaxYearPosition filing status values.
func IsValidTaxYearFilingStatus(status string) bool {
	switch status {
	case TaxYearFilingStatusSingle,
		TaxYearFilingStatusMarriedJoint,
		TaxYearFilingStatusMarriedSeparate,
		TaxYearFilingStatusHeadOfHousehold:
		return true
	default:
		return false
	}
}

// IsValidTaxYearJurisdiction reports whether jurisdiction is federal or state.
func IsValidTaxYearJurisdiction(jurisdiction string) bool {
	return jurisdiction == TaxJurisdictionFederal || jurisdiction == TaxJurisdictionState
}

// IsValidTaxYearWithholdingSource reports whether source is a supported
// TaxWithholdingSnapshot source discriminator.
func IsValidTaxYearWithholdingSource(source string) bool {
	switch source {
	case TaxWithholdingSourceW2,
		TaxWithholdingSource1099Int,
		TaxWithholdingSource1099Div,
		TaxWithholdingSource1099B,
		TaxWithholdingSource1099R,
		TaxWithholdingSource1099NEC,
		TaxWithholdingSourceK1,
		TaxWithholdingSourceOther:
		return true
	default:
		return false
	}
}

// ValidateTaxYearPositionSlug checks that id matches ^[a-z0-9][a-z0-9._-]{0,63}$.
func ValidateTaxYearPositionSlug(id string) error {
	if !equitySlugRe.MatchString(id) {
		return contractjson.Invalid(errors.New("id must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	return nil
}

func formatTaxYearKey(year int) string {
	return fmt.Sprintf("%04d", year)
}

func validateTaxYearPositionYear(year int) error {
	if year < TaxYearPositionMinTaxYear || year > TaxYearPositionMaxTaxYear {
		return fmt.Errorf("taxYear must be an integer between %d and %d", TaxYearPositionMinTaxYear, TaxYearPositionMaxTaxYear)
	}
	return nil
}

func validateTaxYearNonNegUSD(field string, v USD) error {
	c := v.Cents()
	if c < 0 || c > TaxYearPositionMaxAmountCents {
		return contractjson.At(field, fmt.Errorf("%s must be between $0.00 and $1,000,000,000.00", field))
	}
	return nil
}

func validateTaxYearOptionalSingleLineSecret(field, value string, maxRunes int) error {
	if value == "" {
		return nil
	}
	if !utf8.ValidString(value) {
		return contractjson.At(field, fmt.Errorf("%s must be valid UTF-8", field))
	}
	if strings.TrimSpace(value) == "" {
		return contractjson.At(field, fmt.Errorf("%s must be nonblank when supplied", field))
	}
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return contractjson.At(field, fmt.Errorf("%s must not contain control characters", field))
	}
	if utf8.RuneCountInString(value) > maxRunes {
		return contractjson.At(field, fmt.Errorf("%s must be at most %d characters", field, maxRunes))
	}
	return ValidateNoSecretMaterial(field, value)
}

func validateTaxYearOptionalNotes(field, value string, maxBytes int) error {
	if value == "" {
		return nil
	}
	if !utf8.ValidString(value) {
		return contractjson.At(field, fmt.Errorf("%s must be valid UTF-8", field))
	}
	if strings.TrimSpace(value) == "" {
		return contractjson.At(field, fmt.Errorf("%s must be nonblank when supplied", field))
	}
	if len(value) > maxBytes {
		return contractjson.At(field, fmt.Errorf("%s must be at most %d UTF-8 bytes", field, maxBytes))
	}
	for _, r := range value {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return contractjson.At(field, fmt.Errorf("%s must not contain control characters other than newline and tab", field))
		}
	}
	return ValidateNoSecretMaterial(field, value)
}

// PriorYearSafeHarborAnchor stores prior-year federal Form 1040 safe-harbor
// anchor inputs for IRC §6654 evaluation.
type PriorYearSafeHarborAnchor struct {
	ReturnFiled         bool   `json:"returnFiled"`
	TotalTax            USD    `json:"totalTax"`
	AGI                 USD    `json:"agi"`
	SourceDocumentRefID string `json:"sourceDocumentRefId,omitempty"`
}

// UnmarshalJSON strictly decodes PriorYearSafeHarborAnchor, rejecting unknown
// fields, duplicate keys, nulls, missing required fields, and explicit blank
// sourceDocumentRefId values with RFC 6901 JSON Pointer errors.
func (a *PriorYearSafeHarborAnchor) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ReturnFiled         bool    `json:"returnFiled"`
		TotalTax            USD     `json:"totalTax"`
		AGI                 USD     `json:"agi"`
		SourceDocumentRefID *string `json:"sourceDocumentRefId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocumentRefId", wire.SourceDocumentRefID)
	if err != nil {
		return err
	}
	*a = PriorYearSafeHarborAnchor{
		ReturnFiled:         wire.ReturnFiled,
		TotalTax:            wire.TotalTax,
		AGI:                 wire.AGI,
		SourceDocumentRefID: sourceDocID,
	}
	return nil
}

// TaxYearCarryforwards stores prior-year carryforward balances entering
// taxYear. All monetary fields are *USD so an attested $0.00 balance stays
// distinct from an omitted/unknown balance.
type TaxYearCarryforwards struct {
	ShortTermCapitalLoss *USD   `json:"shortTermCapitalLoss,omitempty"`
	LongTermCapitalLoss  *USD   `json:"longTermCapitalLoss,omitempty"`
	CharitableDeduction  *USD   `json:"charitableDeduction,omitempty"`
	PassiveActivityLoss  *USD   `json:"passiveActivityLoss,omitempty"`
	SourceDocumentRefID  string `json:"sourceDocumentRefId,omitempty"`
}

// UnmarshalJSON strictly decodes TaxYearCarryforwards, rejecting unknown
// fields, duplicate keys, nulls, and explicit blank sourceDocumentRefId strings.
func (c *TaxYearCarryforwards) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ShortTermCapitalLoss *USD    `json:"shortTermCapitalLoss,omitempty"`
		LongTermCapitalLoss  *USD    `json:"longTermCapitalLoss,omitempty"`
		CharitableDeduction  *USD    `json:"charitableDeduction,omitempty"`
		PassiveActivityLoss  *USD    `json:"passiveActivityLoss,omitempty"`
		SourceDocumentRefID  *string `json:"sourceDocumentRefId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocumentRefId", wire.SourceDocumentRefID)
	if err != nil {
		return err
	}
	*c = TaxYearCarryforwards{
		ShortTermCapitalLoss: wire.ShortTermCapitalLoss,
		LongTermCapitalLoss:  wire.LongTermCapitalLoss,
		CharitableDeduction:  wire.CharitableDeduction,
		PassiveActivityLoss:  wire.PassiveActivityLoss,
		SourceDocumentRefID:  sourceDocID,
	}
	return nil
}

// EstimatedTaxPaymentRecord records one dated federal or state quarterly
// estimated tax payment for a tax year.
type EstimatedTaxPaymentRecord struct {
	ID               string `json:"id"`
	Jurisdiction     string `json:"jurisdiction"`
	StateCode        string `json:"stateCode,omitempty"`
	Quarter          int    `json:"quarter"`
	PaymentDate      string `json:"paymentDate"`
	Amount           USD    `json:"amount"`
	BankPostingFITID string `json:"bankPostingFitid,omitempty"`
	DocumentRefID    string `json:"documentRefId,omitempty"`
	Notes            string `json:"notes,omitempty"`
}

// UnmarshalJSON strictly decodes EstimatedTaxPaymentRecord, rejecting unknown
// fields, duplicate keys, nulls, missing required fields, and explicit blank
// optional strings.
func (p *EstimatedTaxPaymentRecord) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID               string  `json:"id"`
		Jurisdiction     string  `json:"jurisdiction"`
		StateCode        *string `json:"stateCode,omitempty"`
		Quarter          int     `json:"quarter"`
		PaymentDate      string  `json:"paymentDate"`
		Amount           USD     `json:"amount"`
		BankPostingFITID *string `json:"bankPostingFitid,omitempty"`
		DocumentRefID    *string `json:"documentRefId,omitempty"`
		Notes            *string `json:"notes,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	stateCode, err := decodeOtherAssetOptionalString("stateCode", wire.StateCode)
	if err != nil {
		return err
	}
	fitid, err := decodeOtherAssetOptionalString("bankPostingFitid", wire.BankPostingFITID)
	if err != nil {
		return err
	}
	docRefID, err := decodeOtherAssetOptionalString("documentRefId", wire.DocumentRefID)
	if err != nil {
		return err
	}
	notes, err := decodeOtherAssetOptionalString("notes", wire.Notes)
	if err != nil {
		return err
	}
	*p = EstimatedTaxPaymentRecord{
		ID:               wire.ID,
		Jurisdiction:     wire.Jurisdiction,
		StateCode:        stateCode,
		Quarter:          wire.Quarter,
		PaymentDate:      wire.PaymentDate,
		Amount:           wire.Amount,
		BankPostingFITID: fitid,
		DocumentRefID:    docRefID,
		Notes:            notes,
	}
	return nil
}

// TaxWithholdingSnapshot records a dated federal or state tax withholding
// snapshot from W-2, 1099, K-1, or other income sources.
type TaxWithholdingSnapshot struct {
	ID                         string `json:"id"`
	Source                     string `json:"source"`
	Jurisdiction               string `json:"jurisdiction"`
	StateCode                  string `json:"stateCode,omitempty"`
	AsOf                       string `json:"asOf"`
	GrossIncome                *USD   `json:"grossIncome,omitempty"`
	TaxWithheld                USD    `json:"taxWithheld"`
	AdditionalMedicareWithheld *USD   `json:"additionalMedicareWithheld,omitempty"`
	EarnerID                   string `json:"earnerId,omitempty"`
	DocumentRefID              string `json:"documentRefId,omitempty"`
}

// UnmarshalJSON strictly decodes TaxWithholdingSnapshot, rejecting unknown
// fields, duplicate keys, nulls, missing required fields, and explicit blank
// optional strings.
func (s *TaxWithholdingSnapshot) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                         string  `json:"id"`
		Source                     string  `json:"source"`
		Jurisdiction               string  `json:"jurisdiction"`
		StateCode                  *string `json:"stateCode,omitempty"`
		AsOf                       string  `json:"asOf"`
		GrossIncome                *USD    `json:"grossIncome,omitempty"`
		TaxWithheld                USD     `json:"taxWithheld"`
		AdditionalMedicareWithheld *USD    `json:"additionalMedicareWithheld,omitempty"`
		EarnerID                   *string `json:"earnerId,omitempty"`
		DocumentRefID              *string `json:"documentRefId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	stateCode, err := decodeOtherAssetOptionalString("stateCode", wire.StateCode)
	if err != nil {
		return err
	}
	earnerID, err := decodeOtherAssetOptionalString("earnerId", wire.EarnerID)
	if err != nil {
		return err
	}
	docRefID, err := decodeOtherAssetOptionalString("documentRefId", wire.DocumentRefID)
	if err != nil {
		return err
	}
	*s = TaxWithholdingSnapshot{
		ID:                         wire.ID,
		Source:                     wire.Source,
		Jurisdiction:               wire.Jurisdiction,
		StateCode:                  stateCode,
		AsOf:                       wire.AsOf,
		GrossIncome:                wire.GrossIncome,
		TaxWithheld:                wire.TaxWithheld,
		AdditionalMedicareWithheld: wire.AdditionalMedicareWithheld,
		EarnerID:                   earnerID,
		DocumentRefID:              docRefID,
	}
	return nil
}

// TaxYearDeductionsAndCredits holds optional caller-attested deduction and
// credit amounts in exact cents. All fields are *USD so known $0.00 remains
// distinct from omitted/unknown.
type TaxYearDeductionsAndCredits struct {
	AboveTheLineDeductions        *USD `json:"aboveTheLineDeductions,omitempty"`
	StateAndLocalTaxesPaid        *USD `json:"stateAndLocalTaxesPaid,omitempty"`
	NonBrokerageCharitableCash    *USD `json:"nonBrokerageCharitableCash,omitempty"`
	NonBrokerageCharitableNonCash *USD `json:"nonBrokerageCharitableNonCash,omitempty"`
	OtherItemizedDeductions       *USD `json:"otherItemizedDeductions,omitempty"`
	NonrefundableTaxCredits       *USD `json:"nonrefundableTaxCredits,omitempty"`
	RefundableTaxCredits          *USD `json:"refundableTaxCredits,omitempty"`
}

// UnmarshalJSON strictly decodes TaxYearDeductionsAndCredits, rejecting unknown
// fields, duplicate keys, and nulls.
func (d *TaxYearDeductionsAndCredits) UnmarshalJSON(raw []byte) error {
	type wire TaxYearDeductionsAndCredits
	return contractjson.Object(raw, (*wire)(d))
}

// TaxYearPosition is the v1 C0 domain payload capturing a household's
// persistent tax-year safe-harbor anchor, carryforwards, dated estimated tax
// payments, withholding snapshots, deductions/credits, projected federal tax
// estimate, and linked DocumentRef IDs for one 4-digit tax year.
type TaxYearPosition struct {
	TaxYear                        int                          `json:"taxYear"`
	FilingStatus                   string                       `json:"filingStatus,omitempty"`
	PriorYearSafeHarbor            *PriorYearSafeHarborAnchor   `json:"priorYearSafeHarbor,omitempty"`
	Carryforwards                  *TaxYearCarryforwards        `json:"carryforwards,omitempty"`
	EstimatedTaxPayments           []EstimatedTaxPaymentRecord  `json:"estimatedTaxPayments,omitempty"`
	WithholdingSnapshots           []TaxWithholdingSnapshot     `json:"withholdingSnapshots,omitempty"`
	DeductionsAndCredits           *TaxYearDeductionsAndCredits `json:"deductionsAndCredits,omitempty"`
	EstimatedCurrentYearFederalTax *USD                         `json:"estimatedCurrentYearFederalTax,omitempty"`
	DocumentRefIDs                 []string                     `json:"documentRefIds,omitempty"`
	Notes                          string                       `json:"notes,omitempty"`
}

// UnmarshalJSON strictly decodes TaxYearPosition, rejecting unknown fields,
// duplicate keys, nulls (including null documentRefIds entries), and explicit
// blank optional strings with RFC 6901 JSON Pointer errors.
func (p *TaxYearPosition) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TaxYear                        int                          `json:"taxYear"`
		FilingStatus                   *string                      `json:"filingStatus,omitempty"`
		PriorYearSafeHarbor            *PriorYearSafeHarborAnchor   `json:"priorYearSafeHarbor,omitempty"`
		Carryforwards                  *TaxYearCarryforwards        `json:"carryforwards,omitempty"`
		EstimatedTaxPayments           []EstimatedTaxPaymentRecord  `json:"estimatedTaxPayments,omitempty"`
		WithholdingSnapshots           []TaxWithholdingSnapshot     `json:"withholdingSnapshots,omitempty"`
		DeductionsAndCredits           *TaxYearDeductionsAndCredits `json:"deductionsAndCredits,omitempty"`
		EstimatedCurrentYearFederalTax *USD                         `json:"estimatedCurrentYearFederalTax,omitempty"`
		DocumentRefIDs                 []*string                    `json:"documentRefIds,omitempty"`
		Notes                          *string                      `json:"notes,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	filingStatus, err := decodeOtherAssetOptionalString("filingStatus", wire.FilingStatus)
	if err != nil {
		return err
	}
	var docRefIDs []string
	if len(wire.DocumentRefIDs) > 0 {
		docRefIDs = make([]string, len(wire.DocumentRefIDs))
		for i, ptr := range wire.DocumentRefIDs {
			if ptr == nil {
				return contractjson.At("documentRefIds", contractjson.At(strconv.Itoa(i), errors.New("documentRefId cannot be null")))
			}
			docRefIDs[i] = *ptr
		}
	}
	notes, err := decodeOtherAssetOptionalString("notes", wire.Notes)
	if err != nil {
		return err
	}
	*p = TaxYearPosition{
		TaxYear:                        wire.TaxYear,
		FilingStatus:                   filingStatus,
		PriorYearSafeHarbor:            wire.PriorYearSafeHarbor,
		Carryforwards:                  wire.Carryforwards,
		EstimatedTaxPayments:           wire.EstimatedTaxPayments,
		WithholdingSnapshots:           wire.WithholdingSnapshots,
		DeductionsAndCredits:           wire.DeductionsAndCredits,
		EstimatedCurrentYearFederalTax: wire.EstimatedCurrentYearFederalTax,
		DocumentRefIDs:                 docRefIDs,
		Notes:                          notes,
	}
	return nil
}

// Validate checks all TaxYearPosition/v1 pure-domain invariants without
// mutating p.
func (p TaxYearPosition) Validate() error {
	_, err := p.Canonical()
	return err
}

// Canonical validates p and returns a deep-cloned copy with
// EstimatedTaxPayments, WithholdingSnapshots, and DocumentRefIDs sorted in
// canonical order.
func (p TaxYearPosition) Canonical() (TaxYearPosition, error) {
	if err := validateTaxYearPositionYear(p.TaxYear); err != nil {
		return TaxYearPosition{}, contractjson.At("taxYear", err)
	}
	if p.FilingStatus != "" && !IsValidTaxYearFilingStatus(p.FilingStatus) {
		return TaxYearPosition{}, contractjson.At("filingStatus", errors.New("filingStatus must be single, married_joint, married_separate, or head_of_household"))
	}

	priorSH, err := canonicalizePriorYearSafeHarbor(p.PriorYearSafeHarbor)
	if err != nil {
		return TaxYearPosition{}, contractjson.At("priorYearSafeHarbor", err)
	}

	carryforwards, err := canonicalizeTaxYearCarryforwards(p.Carryforwards)
	if err != nil {
		return TaxYearPosition{}, contractjson.At("carryforwards", err)
	}

	payments, err := canonicalizeEstimatedTaxPayments(p.TaxYear, p.EstimatedTaxPayments)
	if err != nil {
		return TaxYearPosition{}, err
	}

	snapshots, err := canonicalizeTaxWithholdingSnapshots(p.TaxYear, p.WithholdingSnapshots)
	if err != nil {
		return TaxYearPosition{}, err
	}

	deductions, err := canonicalizeTaxYearDeductionsAndCredits(p.DeductionsAndCredits)
	if err != nil {
		return TaxYearPosition{}, contractjson.At("deductionsAndCredits", err)
	}

	var estFedTax *USD
	if p.EstimatedCurrentYearFederalTax != nil {
		if err := validateTaxYearNonNegUSD("estimatedCurrentYearFederalTax", *p.EstimatedCurrentYearFederalTax); err != nil {
			return TaxYearPosition{}, err
		}
		estFedTax = cloneOtherAssetUSD(p.EstimatedCurrentYearFederalTax)
	}

	docRefIDs, err := canonicalizeTaxYearDocumentRefIDs(p.DocumentRefIDs)
	if err != nil {
		return TaxYearPosition{}, err
	}

	if err := validateTaxYearOptionalNotes("notes", p.Notes, TaxYearPositionMaxNotesBytes); err != nil {
		return TaxYearPosition{}, err
	}

	return TaxYearPosition{
		TaxYear:                        p.TaxYear,
		FilingStatus:                   p.FilingStatus,
		PriorYearSafeHarbor:            priorSH,
		Carryforwards:                  carryforwards,
		EstimatedTaxPayments:           payments,
		WithholdingSnapshots:           snapshots,
		DeductionsAndCredits:           deductions,
		EstimatedCurrentYearFederalTax: estFedTax,
		DocumentRefIDs:                 docRefIDs,
		Notes:                          p.Notes,
	}, nil
}

func canonicalizePriorYearSafeHarbor(in *PriorYearSafeHarborAnchor) (*PriorYearSafeHarborAnchor, error) {
	if in == nil {
		return nil, nil
	}
	if err := validateTaxYearNonNegUSD("totalTax", in.TotalTax); err != nil {
		return nil, err
	}
	if !in.ReturnFiled && in.TotalTax.Cents() != 0 {
		return nil, contractjson.At("totalTax", errors.New("totalTax must be $0.00 when returnFiled is false"))
	}
	if err := validateTaxYearNonNegUSD("agi", in.AGI); err != nil {
		return nil, err
	}
	if !in.ReturnFiled && in.AGI.Cents() != 0 {
		return nil, contractjson.At("agi", errors.New("agi must be $0.00 when returnFiled is false"))
	}
	if in.SourceDocumentRefID != "" {
		if err := validateOtherAssetDocumentRefID(in.SourceDocumentRefID); err != nil {
			return nil, contractjson.At("sourceDocumentRefId", err)
		}
	}
	cp := *in
	return &cp, nil
}

func canonicalizeTaxYearCarryforwards(in *TaxYearCarryforwards) (*TaxYearCarryforwards, error) {
	if in == nil {
		return nil, nil
	}
	for _, item := range []struct {
		field string
		val   *USD
	}{
		{"shortTermCapitalLoss", in.ShortTermCapitalLoss},
		{"longTermCapitalLoss", in.LongTermCapitalLoss},
		{"charitableDeduction", in.CharitableDeduction},
		{"passiveActivityLoss", in.PassiveActivityLoss},
	} {
		if item.val != nil {
			if err := validateTaxYearNonNegUSD(item.field, *item.val); err != nil {
				return nil, err
			}
		}
	}
	if in.SourceDocumentRefID != "" {
		if err := validateOtherAssetDocumentRefID(in.SourceDocumentRefID); err != nil {
			return nil, contractjson.At("sourceDocumentRefId", err)
		}
	}
	return &TaxYearCarryforwards{
		ShortTermCapitalLoss: cloneOtherAssetUSD(in.ShortTermCapitalLoss),
		LongTermCapitalLoss:  cloneOtherAssetUSD(in.LongTermCapitalLoss),
		CharitableDeduction:  cloneOtherAssetUSD(in.CharitableDeduction),
		PassiveActivityLoss:  cloneOtherAssetUSD(in.PassiveActivityLoss),
		SourceDocumentRefID:  in.SourceDocumentRefID,
	}, nil
}

func canonicalizeEstimatedTaxPayments(taxYear int, in []EstimatedTaxPaymentRecord) ([]EstimatedTaxPaymentRecord, error) {
	if len(in) > TaxYearPositionMaxEstimatedPayments {
		return nil, contractjson.At("estimatedTaxPayments", fmt.Errorf("estimatedTaxPayments exceeds maximum of %d entries", TaxYearPositionMaxEstimatedPayments))
	}
	if len(in) == 0 {
		return nil, nil
	}
	minDate := fmt.Sprintf("%04d-01-01", taxYear)
	maxDate := fmt.Sprintf("%04d-04-30", taxYear+1)
	seen := make(map[string]struct{}, len(in))
	out := make([]EstimatedTaxPaymentRecord, 0, len(in))
	for i, rec := range in {
		idx := strconv.Itoa(i)
		if err := ValidateTaxYearPositionSlug(rec.ID); err != nil {
			return nil, contractjson.At("estimatedTaxPayments", contractjson.At(idx, contractjson.At("id", err)))
		}
		if _, dup := seen[rec.ID]; dup {
			return nil, contractjson.At("estimatedTaxPayments", contractjson.At(idx, contractjson.At("id", fmt.Errorf("duplicate estimated tax payment id %q", rec.ID))))
		}
		seen[rec.ID] = struct{}{}

		if !IsValidTaxYearJurisdiction(rec.Jurisdiction) {
			return nil, contractjson.At("estimatedTaxPayments", contractjson.At(idx, contractjson.At("jurisdiction", errors.New("jurisdiction must be federal or state"))))
		}
		if err := validateJurisdictionStateCode(rec.Jurisdiction, rec.StateCode); err != nil {
			return nil, contractjson.At("estimatedTaxPayments", contractjson.At(idx, err))
		}
		if rec.Quarter < 1 || rec.Quarter > 4 {
			return nil, contractjson.At("estimatedTaxPayments", contractjson.At(idx, contractjson.At("quarter", errors.New("quarter must be 1, 2, 3, or 4"))))
		}
		if err := validateOtherAssetEffectiveAt(rec.PaymentDate); err != nil {
			return nil, contractjson.At("estimatedTaxPayments", contractjson.At(idx, contractjson.At("paymentDate", err)))
		}
		if rec.PaymentDate < minDate || rec.PaymentDate > maxDate {
			return nil, contractjson.At("estimatedTaxPayments", contractjson.At(idx, contractjson.At("paymentDate", fmt.Errorf("paymentDate %q must be within [%s, %s]", rec.PaymentDate, minDate, maxDate))))
		}
		if rec.Amount.Cents() <= 0 || rec.Amount.Cents() > TaxYearPositionMaxAmountCents {
			return nil, contractjson.At("estimatedTaxPayments", contractjson.At(idx, contractjson.At("amount", errors.New("amount must be greater than $0.00 and at most $1,000,000,000.00"))))
		}
		if err := validateTaxYearOptionalSingleLineSecret("bankPostingFitid", rec.BankPostingFITID, TaxYearPositionMaxFITIDRunes); err != nil {
			return nil, contractjson.At("estimatedTaxPayments", contractjson.At(idx, err))
		}
		if rec.DocumentRefID != "" {
			if err := validateOtherAssetDocumentRefID(rec.DocumentRefID); err != nil {
				return nil, contractjson.At("estimatedTaxPayments", contractjson.At(idx, contractjson.At("documentRefId", err)))
			}
		}
		if err := validateTaxYearOptionalNotes("notes", rec.Notes, TaxYearPositionMaxPaymentNotesBytes); err != nil {
			return nil, contractjson.At("estimatedTaxPayments", contractjson.At(idx, err))
		}
		out = append(out, rec)
	}
	slices.SortFunc(out, func(a, b EstimatedTaxPaymentRecord) int {
		if c := strings.Compare(a.Jurisdiction, b.Jurisdiction); c != 0 {
			return c
		}
		if c := strings.Compare(a.StateCode, b.StateCode); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Quarter, b.Quarter); c != 0 {
			return c
		}
		if c := strings.Compare(a.PaymentDate, b.PaymentDate); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return slices.Clip(out), nil
}

func canonicalizeTaxWithholdingSnapshots(taxYear int, in []TaxWithholdingSnapshot) ([]TaxWithholdingSnapshot, error) {
	if len(in) > TaxYearPositionMaxWithholdingSnapshots {
		return nil, contractjson.At("withholdingSnapshots", fmt.Errorf("withholdingSnapshots exceeds maximum of %d entries", TaxYearPositionMaxWithholdingSnapshots))
	}
	if len(in) == 0 {
		return nil, nil
	}
	minDate := fmt.Sprintf("%04d-01-01", taxYear)
	maxDate := fmt.Sprintf("%04d-12-31", taxYear+1)
	seen := make(map[string]struct{}, len(in))
	out := make([]TaxWithholdingSnapshot, 0, len(in))
	for i, snap := range in {
		idx := strconv.Itoa(i)
		if err := ValidateTaxYearPositionSlug(snap.ID); err != nil {
			return nil, contractjson.At("withholdingSnapshots", contractjson.At(idx, contractjson.At("id", err)))
		}
		if _, dup := seen[snap.ID]; dup {
			return nil, contractjson.At("withholdingSnapshots", contractjson.At(idx, contractjson.At("id", fmt.Errorf("duplicate withholding snapshot id %q", snap.ID))))
		}
		seen[snap.ID] = struct{}{}

		if !IsValidTaxYearWithholdingSource(snap.Source) {
			return nil, contractjson.At("withholdingSnapshots", contractjson.At(idx, contractjson.At("source", errors.New("source must be w2, 1099_int, 1099_div, 1099_b, 1099_r, 1099_nec, k1, or other"))))
		}
		if !IsValidTaxYearJurisdiction(snap.Jurisdiction) {
			return nil, contractjson.At("withholdingSnapshots", contractjson.At(idx, contractjson.At("jurisdiction", errors.New("jurisdiction must be federal or state"))))
		}
		if err := validateJurisdictionStateCode(snap.Jurisdiction, snap.StateCode); err != nil {
			return nil, contractjson.At("withholdingSnapshots", contractjson.At(idx, err))
		}
		if err := validateOtherAssetEffectiveAt(snap.AsOf); err != nil {
			return nil, contractjson.At("withholdingSnapshots", contractjson.At(idx, contractjson.At("asOf", err)))
		}
		if snap.AsOf < minDate || snap.AsOf > maxDate {
			return nil, contractjson.At("withholdingSnapshots", contractjson.At(idx, contractjson.At("asOf", fmt.Errorf("asOf %q must be within [%s, %s]", snap.AsOf, minDate, maxDate))))
		}
		if snap.GrossIncome != nil {
			if err := validateTaxYearNonNegUSD("grossIncome", *snap.GrossIncome); err != nil {
				return nil, contractjson.At("withholdingSnapshots", contractjson.At(idx, err))
			}
		}
		if err := validateTaxYearNonNegUSD("taxWithheld", snap.TaxWithheld); err != nil {
			return nil, contractjson.At("withholdingSnapshots", contractjson.At(idx, err))
		}
		if snap.AdditionalMedicareWithheld != nil {
			if snap.Jurisdiction != TaxJurisdictionFederal || snap.Source != TaxWithholdingSourceW2 {
				return nil, contractjson.At("withholdingSnapshots", contractjson.At(idx, contractjson.At("additionalMedicareWithheld", errors.New("additionalMedicareWithheld is only allowed for federal w2 withholding snapshots"))))
			}
			if err := validateTaxYearNonNegUSD("additionalMedicareWithheld", *snap.AdditionalMedicareWithheld); err != nil {
				return nil, contractjson.At("withholdingSnapshots", contractjson.At(idx, err))
			}
		}
		if err := validateTaxYearOptionalSingleLineSecret("earnerId", snap.EarnerID, TaxYearPositionMaxEarnerIDRunes); err != nil {
			return nil, contractjson.At("withholdingSnapshots", contractjson.At(idx, err))
		}
		if snap.DocumentRefID != "" {
			if err := validateOtherAssetDocumentRefID(snap.DocumentRefID); err != nil {
				return nil, contractjson.At("withholdingSnapshots", contractjson.At(idx, contractjson.At("documentRefId", err)))
			}
		}
		out = append(out, TaxWithholdingSnapshot{
			ID:                         snap.ID,
			Source:                     snap.Source,
			Jurisdiction:               snap.Jurisdiction,
			StateCode:                  snap.StateCode,
			AsOf:                       snap.AsOf,
			GrossIncome:                cloneOtherAssetUSD(snap.GrossIncome),
			TaxWithheld:                snap.TaxWithheld,
			AdditionalMedicareWithheld: cloneOtherAssetUSD(snap.AdditionalMedicareWithheld),
			EarnerID:                   snap.EarnerID,
			DocumentRefID:              snap.DocumentRefID,
		})
	}
	slices.SortFunc(out, func(a, b TaxWithholdingSnapshot) int {
		if c := strings.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		if c := strings.Compare(a.Jurisdiction, b.Jurisdiction); c != 0 {
			return c
		}
		if c := strings.Compare(a.StateCode, b.StateCode); c != 0 {
			return c
		}
		if c := strings.Compare(a.AsOf, b.AsOf); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return slices.Clip(out), nil
}

func validateJurisdictionStateCode(jurisdiction, stateCode string) error {
	switch jurisdiction {
	case TaxJurisdictionState:
		if stateCode == "" {
			return contractjson.At("stateCode", errors.New("stateCode is required when jurisdiction is state"))
		}
		if _, ok := validPrivateBusinessK1USStateCodes[stateCode]; !ok {
			return contractjson.At("stateCode", errors.New("stateCode must be a valid 2-letter uppercase US state or DC code"))
		}
	case TaxJurisdictionFederal:
		if stateCode != "" {
			return contractjson.At("stateCode", errors.New("stateCode is not allowed when jurisdiction is federal"))
		}
	}
	return nil
}

func canonicalizeTaxYearDeductionsAndCredits(in *TaxYearDeductionsAndCredits) (*TaxYearDeductionsAndCredits, error) {
	if in == nil {
		return nil, nil
	}
	for _, item := range []struct {
		field string
		val   *USD
	}{
		{"aboveTheLineDeductions", in.AboveTheLineDeductions},
		{"stateAndLocalTaxesPaid", in.StateAndLocalTaxesPaid},
		{"nonBrokerageCharitableCash", in.NonBrokerageCharitableCash},
		{"nonBrokerageCharitableNonCash", in.NonBrokerageCharitableNonCash},
		{"otherItemizedDeductions", in.OtherItemizedDeductions},
		{"nonrefundableTaxCredits", in.NonrefundableTaxCredits},
		{"refundableTaxCredits", in.RefundableTaxCredits},
	} {
		if item.val != nil {
			if err := validateTaxYearNonNegUSD(item.field, *item.val); err != nil {
				return nil, err
			}
		}
	}
	return &TaxYearDeductionsAndCredits{
		AboveTheLineDeductions:        cloneOtherAssetUSD(in.AboveTheLineDeductions),
		StateAndLocalTaxesPaid:        cloneOtherAssetUSD(in.StateAndLocalTaxesPaid),
		NonBrokerageCharitableCash:    cloneOtherAssetUSD(in.NonBrokerageCharitableCash),
		NonBrokerageCharitableNonCash: cloneOtherAssetUSD(in.NonBrokerageCharitableNonCash),
		OtherItemizedDeductions:       cloneOtherAssetUSD(in.OtherItemizedDeductions),
		NonrefundableTaxCredits:       cloneOtherAssetUSD(in.NonrefundableTaxCredits),
		RefundableTaxCredits:          cloneOtherAssetUSD(in.RefundableTaxCredits),
	}, nil
}

func canonicalizeTaxYearDocumentRefIDs(ids []string) ([]string, error) {
	if len(ids) > TaxYearPositionMaxDocumentRefIDs {
		return nil, contractjson.At("documentRefIds", fmt.Errorf("documentRefIds exceeds maximum of %d entries", TaxYearPositionMaxDocumentRefIDs))
	}
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for i, id := range ids {
		if err := validateOtherAssetDocumentRefID(id); err != nil {
			return nil, contractjson.At("documentRefIds", contractjson.At(strconv.Itoa(i), err))
		}
		if _, dup := seen[id]; dup {
			return nil, contractjson.At("documentRefIds", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate documentRefId %q", id)))
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}

// SaveTaxYearPositionRequest creates (expectedRevision omitted) or replaces
// (expectedRevision set to the observed C0 revision) a versioned
// TaxYearPosition record.
type SaveTaxYearPositionRequest struct {
	Payload          TaxYearPosition `json:"payload"`
	EffectiveAt      string          `json:"effectiveAt"`
	ExpectedRevision Revision        `json:"expectedRevision,omitempty"`
	ActorEntityID    string          `json:"actorEntityId,omitempty"`
	SourceDocID      string          `json:"sourceDocId,omitempty"`
	ProposalID       string          `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes SaveTaxYearPositionRequest.
func (r *SaveTaxYearPositionRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          TaxYearPosition `json:"payload"`
		EffectiveAt      string          `json:"effectiveAt"`
		ExpectedRevision *Revision       `json:"expectedRevision,omitempty"`
		ActorEntityID    *string         `json:"actorEntityId,omitempty"`
		SourceDocID      *string         `json:"sourceDocId,omitempty"`
		ProposalID       *string         `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	expectedRev, err := decodeOtherAssetOptionalRevision("expectedRevision", wire.ExpectedRevision)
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
	*r = SaveTaxYearPositionRequest{
		Payload:          wire.Payload,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: expectedRev,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks SaveTaxYearPositionRequest fields without mutating r.
func (r SaveTaxYearPositionRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveTaxYearPositionRequest) Canonical() (SaveTaxYearPositionRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveTaxYearPositionRequest{}, contractjson.At("payload", err)
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return SaveTaxYearPositionRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveTaxYearPositionRequest{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return SaveTaxYearPositionRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return SaveTaxYearPositionRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
		return SaveTaxYearPositionRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// GetTaxYearPositionRequest retrieves one active TaxYearPosition envelope by
// 4-digit tax year.
type GetTaxYearPositionRequest struct {
	TaxYear int `json:"taxYear"`
}

// UnmarshalJSON strictly decodes GetTaxYearPositionRequest.
func (r *GetTaxYearPositionRequest) UnmarshalJSON(raw []byte) error {
	type wire GetTaxYearPositionRequest
	return contractjson.Object(raw, (*wire)(r))
}

// Validate checks TaxYear on GetTaxYearPositionRequest.
func (r GetTaxYearPositionRequest) Validate() error {
	if err := validateTaxYearPositionYear(r.TaxYear); err != nil {
		return contractjson.At("taxYear", err)
	}
	return nil
}

// ListTaxYearPositionsRequest lists active TaxYearPosition envelopes ordered
// ascending by taxYear, optionally bounded inclusively by FromTaxYear and/or
// ThroughTaxYear.
type ListTaxYearPositionsRequest struct {
	FromTaxYear    int `json:"fromTaxYear,omitempty"`
	ThroughTaxYear int `json:"throughTaxYear,omitempty"`
}

// UnmarshalJSON strictly decodes ListTaxYearPositionsRequest, rejecting
// unknown fields, duplicate keys, nulls, and explicit zero or out-of-range
// tax-year bounds.
func (r *ListTaxYearPositionsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		FromTaxYear    *int `json:"fromTaxYear,omitempty"`
		ThroughTaxYear *int `json:"throughTaxYear,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	fromYear := 0
	if wire.FromTaxYear != nil {
		if err := validateTaxYearPositionYear(*wire.FromTaxYear); err != nil {
			return contractjson.At("fromTaxYear", err)
		}
		fromYear = *wire.FromTaxYear
	}
	throughYear := 0
	if wire.ThroughTaxYear != nil {
		if err := validateTaxYearPositionYear(*wire.ThroughTaxYear); err != nil {
			return contractjson.At("throughTaxYear", err)
		}
		throughYear = *wire.ThroughTaxYear
	}
	*r = ListTaxYearPositionsRequest{
		FromTaxYear:    fromYear,
		ThroughTaxYear: throughYear,
	}
	return nil
}

// Validate checks optional FromTaxYear and ThroughTaxYear bounds on
// ListTaxYearPositionsRequest.
func (r ListTaxYearPositionsRequest) Validate() error {
	if r.FromTaxYear != 0 {
		if err := validateTaxYearPositionYear(r.FromTaxYear); err != nil {
			return contractjson.At("fromTaxYear", err)
		}
	}
	if r.ThroughTaxYear != 0 {
		if err := validateTaxYearPositionYear(r.ThroughTaxYear); err != nil {
			return contractjson.At("throughTaxYear", err)
		}
	}
	if r.FromTaxYear != 0 && r.ThroughTaxYear != 0 && r.FromTaxYear > r.ThroughTaxYear {
		return contractjson.At("throughTaxYear", errors.New("throughTaxYear must be on or after fromTaxYear"))
	}
	return nil
}

// ArchiveTaxYearPositionRequest tombstones an active TaxYearPosition using C0
// optimistic concurrency and optional provenance metadata.
type ArchiveTaxYearPositionRequest struct {
	TaxYear          int      `json:"taxYear"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes ArchiveTaxYearPositionRequest.
func (r *ArchiveTaxYearPositionRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TaxYear          int      `json:"taxYear"`
		EffectiveAt      string   `json:"effectiveAt"`
		ExpectedRevision Revision `json:"expectedRevision"`
		ActorEntityID    *string  `json:"actorEntityId,omitempty"`
		SourceDocID      *string  `json:"sourceDocId,omitempty"`
		ProposalID       *string  `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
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
	*r = ArchiveTaxYearPositionRequest{
		TaxYear:          wire.TaxYear,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: wire.ExpectedRevision,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks ArchiveTaxYearPositionRequest fields without mutating r.
func (r ArchiveTaxYearPositionRequest) Validate() error {
	if err := validateTaxYearPositionYear(r.TaxYear); err != nil {
		return contractjson.At("taxYear", err)
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return contractjson.At("expectedRevision", err)
	}
	if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
		return err
	}
	return nil
}
