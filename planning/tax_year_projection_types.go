package planning

import (
	"encoding/json"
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
	// Canonical TaxYearPositionProjection completeness values.
	TaxYearCompletenessComplete   = "complete"
	TaxYearCompletenessIncomplete = "incomplete"

	// TaxYearWashSaleBeforeAdjustments explicitly marks brokerage realized
	// capital-gain totals as pre-wash-sale until external wash-sale ledger
	// reconstruction is implemented.
	TaxYearWashSaleBeforeAdjustments = "before_wash_sale_adjustments"

	// TaxYearK1StatusMissing marks an active OtherAssetPrivateBusiness without
	// an active PrivateBusinessK1 for the projected tax year.
	TaxYearK1StatusMissing = "missing"

	// Canonical IRC §6654 safe-harbor evaluation statuses on
	// TaxYearSafeHarborSummary.
	TaxYearSafeHarborStatusComplete          = "complete"
	TaxYearSafeHarborStatusPriorYearOnly     = "prior_year_only"
	TaxYearSafeHarborStatusCurrentYearOnly   = "current_year_only"
	TaxYearSafeHarborStatusInsufficientInput = "insufficient_input"

	// Canonical TaxYearDiagnostic severities.
	TaxYearDiagnosticSeverityInfo    = "info"
	TaxYearDiagnosticSeverityWarning = "warning"

	// Canonical TaxYearDiagnostic codes.
	TaxYearDiagPositionNotFound               = "tax_year_position_not_found"
	TaxYearDiagMissingFilingStatus            = "missing_filing_status"
	TaxYearDiagMissingPriorYearSafeHarbor     = "missing_prior_year_safe_harbor"
	TaxYearDiagPriorYearReturnNotFiled        = "prior_year_return_not_filed"
	TaxYearDiagMissingEstimatedCurrentYearTax = "missing_estimated_current_year_federal_tax"
	TaxYearDiagMissingCapitalLossCarryforward = "missing_capital_loss_carryforward"
	TaxYearDiagK1Missing                      = "k1_missing"
	TaxYearDiagK1Estimated                    = "k1_estimated"
	TaxYearDiagK1CapitalContinuityMismatch    = "k1_capital_account_continuity_mismatch"
	TaxYearDiagBrokerageUnknownTermLots       = "brokerage_unknown_term_lots"
	TaxYearDiagBrokerageUnknownDividends      = "brokerage_unknown_dividends"

	// Canonical TaxYearPositionProjection.UnsupportedBoundaries tokens.
	TaxYearUnsupportedStateTaxLiability     = "state_tax_liability_unsupported"
	TaxYearUnsupportedWashSales             = "external_wash_sales_unsupported"
	TaxYearUnsupportedPassiveActivityLimits = "irc_469_passive_activity_unsupported"
	TaxYearUnsupportedSection199AQBI        = "irc_199a_qbi_unsupported"
	TaxYearUnsupportedSection1231And179     = "irc_1231_section_179_unsupported"
)

// ProjectTaxYearPositionRequest requests a read-only single-snapshot
// tax-year financial position projection for TaxYear as of AsOf.
// AsOf may fall in TaxYear or a subsequent calendar year (for example,
// YYYY+1-01-15 for Q4 estimated payments or YYYY+1-03-15 for K-1/CPA filing).
type ProjectTaxYearPositionRequest struct {
	TaxYear int    `json:"taxYear"`
	AsOf    string `json:"asOf"`
}

// UnmarshalJSON strictly decodes ProjectTaxYearPositionRequest, rejecting
// unknown fields, duplicate keys, missing required fields, and nulls with
// RFC 6901 JSON Pointer errors.
func (r *ProjectTaxYearPositionRequest) UnmarshalJSON(raw []byte) error {
	type wire ProjectTaxYearPositionRequest
	return contractjson.Object(raw, (*wire)(r))
}

// Validate checks TaxYear ([1900, 2199]) and AsOf (strict YYYY-MM-DD civil
// date >= TaxYear-01-01).
func (r ProjectTaxYearPositionRequest) Validate() error {
	if err := validateTaxYearPositionYear(r.TaxYear); err != nil {
		return contractjson.At("taxYear", err)
	}
	if err := validateOtherAssetEffectiveAt(r.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	yearStart := fmt.Sprintf("%04d-01-01", r.TaxYear)
	if r.AsOf < yearStart {
		return contractjson.At("asOf", fmt.Errorf("asOf %q must be on or after %s", r.AsOf, yearStart))
	}
	return nil
}

// TaxYearPositionHydrationInfo (TaxYearPositionHydrationInfo/v1) records
// provenance when a downstream planning operation hydrates omitted or zero
// caller fields from a single-snapshot TaxYearPositionProjection.
type TaxYearPositionHydrationInfo struct {
	TaxYear        int      `json:"taxYear"`
	AsOf           string   `json:"asOf"`
	Revision       Revision `json:"revision,omitempty"`
	Completeness   string   `json:"completeness"`
	HydratedFields []string `json:"hydratedFields"`
}

// UnmarshalJSON strictly decodes TaxYearPositionHydrationInfo, rejecting
// unknown fields, duplicate keys, missing required fields, nulls, and explicit
// blank optional revision strings.
func (h *TaxYearPositionHydrationInfo) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TaxYear        int             `json:"taxYear"`
		AsOf           string          `json:"asOf"`
		Revision       *Revision       `json:"revision,omitempty"`
		Completeness   string          `json:"completeness"`
		HydratedFields json.RawMessage `json:"hydratedFields"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	rev, err := decodeOtherAssetOptionalRevision("revision", wire.Revision)
	if err != nil {
		return err
	}
	fields, err := decodeStrictStringSlice(wire.HydratedFields)
	if err != nil {
		return contractjson.At("hydratedFields", err)
	}
	*h = TaxYearPositionHydrationInfo{
		TaxYear:        wire.TaxYear,
		AsOf:           wire.AsOf,
		Revision:       rev,
		Completeness:   wire.Completeness,
		HydratedFields: fields,
	}
	return nil
}

// Validate checks all TaxYearPositionHydrationInfo invariants without mutating h.
func (h TaxYearPositionHydrationInfo) Validate() error {
	_, err := h.Canonical()
	return err
}

// Canonical validates h and returns a cloned copy with HydratedFields sorted
// in ascending byte order.
func (h TaxYearPositionHydrationInfo) Canonical() (TaxYearPositionHydrationInfo, error) {
	if err := (ProjectTaxYearPositionRequest{TaxYear: h.TaxYear, AsOf: h.AsOf}).Validate(); err != nil {
		return TaxYearPositionHydrationInfo{}, err
	}
	if !h.Revision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(h.Revision.String()); err != nil {
			return TaxYearPositionHydrationInfo{}, contractjson.At("revision", err)
		}
	}
	if h.Completeness != TaxYearCompletenessComplete && h.Completeness != TaxYearCompletenessIncomplete {
		return TaxYearPositionHydrationInfo{}, contractjson.At("completeness", errors.New("completeness must be complete or incomplete"))
	}
	if len(h.HydratedFields) == 0 {
		return TaxYearPositionHydrationInfo{}, contractjson.At("hydratedFields", errors.New("hydratedFields must contain at least one field name"))
	}
	seen := make(map[string]struct{}, len(h.HydratedFields))
	out := make([]string, 0, len(h.HydratedFields))
	for i, field := range h.HydratedFields {
		idx := strconv.Itoa(i)
		if field == "" || !utf8.ValidString(field) || strings.TrimSpace(field) != field || strings.IndexFunc(field, unicode.IsControl) >= 0 {
			return TaxYearPositionHydrationInfo{}, contractjson.At("hydratedFields", contractjson.At(idx, errors.New("hydratedFields entry must be a nonempty field name without surrounding whitespace or control characters")))
		}
		if _, dup := seen[field]; dup {
			return TaxYearPositionHydrationInfo{}, contractjson.At("hydratedFields", contractjson.At(idx, fmt.Errorf("duplicate hydratedFields entry %q", field)))
		}
		seen[field] = struct{}{}
		out = append(out, field)
	}
	slices.Sort(out)
	return TaxYearPositionHydrationInfo{
		TaxYear:        h.TaxYear,
		AsOf:           h.AsOf,
		Revision:       h.Revision,
		Completeness:   h.Completeness,
		HydratedFields: slices.Clip(out),
	}, nil
}

// TaxYearBrokerageSummary aggregates realized brokerage sales, dividends, and
// interest inside the calendar-year activity window [YYYY-01-01, ActivityThrough].
//
// Brokerage dividend buckets follow BrokerageDividend.TaxCharacter and
// CPAPacket conventions: QualifiedDividends sums "qualified" distributions,
// OrdinaryDividends sums "ordinary" (non-qualified) distributions, and
// UnknownDividends sums "unknown" unclassified distributions.
type TaxYearBrokerageSummary struct {
	ShortTermNetGain     USD    `json:"shortTermNetGain"`
	LongTermNetGain      USD    `json:"longTermNetGain"`
	UnknownTermNetGain   *USD   `json:"unknownTermNetGain,omitempty"`
	TotalNetProceeds     USD    `json:"totalNetProceeds"`
	TotalAllocatedBasis  USD    `json:"totalAllocatedBasis"`
	TotalNetRealizedGain USD    `json:"totalNetRealizedGain"`
	LotSaleCount         int    `json:"lotSaleCount"`
	QualifiedDividends   USD    `json:"qualifiedDividends"`
	OrdinaryDividends    USD    `json:"ordinaryDividends"`
	UnknownDividends     USD    `json:"unknownDividends"`
	BrokerageInterest    USD    `json:"brokerageInterest"`
	WashSaleStatus       string `json:"washSaleStatus"`
}

func (s *TaxYearBrokerageSummary) UnmarshalJSON(raw []byte) error {
	type wire TaxYearBrokerageSummary
	return contractjson.Object(raw, (*wire)(s))
}

// TaxYearPrivateBusinessEntry projects one private-business OtherAsset and its
// active tax-year Schedule K-1 (if present), plus prior-year final/amended K-1
// capital-account continuity comparison.
type TaxYearPrivateBusinessEntry struct {
	AssetID                string                         `json:"assetId"`
	AssetRef               AssetRef                       `json:"assetRef"`
	AssetName              string                         `json:"assetName"`
	K1ID                   string                         `json:"k1Id,omitempty"`
	EntityForm             string                         `json:"entityForm,omitempty"`
	Status                 string                         `json:"status"`
	ActivityType           string                         `json:"activityType,omitempty"`
	Items                  *PrivateBusinessK1Items        `json:"items,omitempty"`
	CapitalAccount         *PrivateBusinessCapitalAccount `json:"capitalAccount,omitempty"`
	PriorYearEndingCapital *USD                           `json:"priorYearEndingCapital,omitempty"`
	CapitalContinuityDelta *USD                           `json:"capitalContinuityDelta,omitempty"`
}

func (e *TaxYearPrivateBusinessEntry) UnmarshalJSON(raw []byte) error {
	type wire TaxYearPrivateBusinessEntry
	return contractjson.Object(raw, (*wire)(e))
}

// TaxYearPrivateBusinessTotals aggregates exact-cent Schedule K-1 line items
// across all active tax-year PrivateBusinessK1 records. OrdinaryDividends
// follows IRS Schedule K-1 Box 6a (total ordinary dividends, >= QualifiedDividends).
type TaxYearPrivateBusinessTotals struct {
	AssetCount                       int `json:"assetCount"`
	K1Count                          int `json:"k1Count"`
	MissingK1Count                   int `json:"missingK1Count"`
	EstimatedK1Count                 int `json:"estimatedK1Count"`
	OrdinaryBusinessIncome           USD `json:"ordinaryBusinessIncome"`
	NonPassiveOrdinaryBusinessIncome USD `json:"nonPassiveOrdinaryBusinessIncome"`
	NetRentalRealEstateIncome        USD `json:"netRentalRealEstateIncome"`
	OtherNetRentalIncome             USD `json:"otherNetRentalIncome"`
	GuaranteedPayments               USD `json:"guaranteedPayments"`
	InterestIncome                   USD `json:"interestIncome"`
	OrdinaryDividends                USD `json:"ordinaryDividends"`
	QualifiedDividends               USD `json:"qualifiedDividends"`
	NetShortTermCapitalGain          USD `json:"netShortTermCapitalGain"`
	NetLongTermCapitalGain           USD `json:"netLongTermCapitalGain"`
	Section1231Gain                  USD `json:"section1231Gain"`
	Section179Deduction              USD `json:"section179Deduction"`
	QBISection199AIncome             USD `json:"qbiSection199AIncome"`
	Distributions                    USD `json:"distributions"`
	FederalTaxWithheld               USD `json:"federalTaxWithheld"`
	StateTaxWithheld                 USD `json:"stateTaxWithheld"`
}

func (t *TaxYearPrivateBusinessTotals) UnmarshalJSON(raw []byte) error {
	type wire TaxYearPrivateBusinessTotals
	return contractjson.Object(raw, (*wire)(t))
}

// TaxYearPrivateBusinessesSummary holds the sorted per-asset private-business
// K-1 statuses and exact-cent aggregate totals.
type TaxYearPrivateBusinessesSummary struct {
	Assets []TaxYearPrivateBusinessEntry `json:"assets"`
	Totals TaxYearPrivateBusinessTotals  `json:"totals"`
}

func (s *TaxYearPrivateBusinessesSummary) UnmarshalJSON(raw []byte) error {
	type wire TaxYearPrivateBusinessesSummary
	return contractjson.Object(raw, (*wire)(s))
}

// TaxYearCapitalGainsSummary combines brokerage and Schedule K-1 short-term and
// long-term capital gains/losses and applies IRC §1212(b) carryforwards and
// IRC §1222 within-term and cross-term netting when both prior carryforwards
// are known. When either carryforward is unknown, NetShortTermAfterCarryforward
// and NetLongTermAfterCarryforward remain nil.
type TaxYearCapitalGainsSummary struct {
	BrokerageShortTermNetGain      USD     `json:"brokerageShortTermNetGain"`
	K1ShortTermNetGain             USD     `json:"k1ShortTermNetGain"`
	CombinedShortTermNetGain       USD     `json:"combinedShortTermNetGain"`
	BrokerageLongTermNetGain       USD     `json:"brokerageLongTermNetGain"`
	K1LongTermNetGain              USD     `json:"k1LongTermNetGain"`
	CombinedLongTermNetGain        USD     `json:"combinedLongTermNetGain"`
	PriorShortTermLossCarryforward Balance `json:"priorShortTermLossCarryforward"`
	PriorLongTermLossCarryforward  Balance `json:"priorLongTermLossCarryforward"`
	NetShortTermAfterCarryforward  *USD    `json:"netShortTermAfterCarryforward,omitempty"`
	NetLongTermAfterCarryforward   *USD    `json:"netLongTermAfterCarryforward,omitempty"`
}

func (c *TaxYearCapitalGainsSummary) UnmarshalJSON(raw []byte) error {
	type wire TaxYearCapitalGainsSummary
	return contractjson.Object(raw, (*wire)(c))
}

// TaxYearQuarterEstimatedPayments summarizes federal estimated tax payments for
// one canonical IRC §6654(c)(2) installment quarter (Q1–Q4), with IRC §7503
// weekend/DC-holiday adjusted DueDate and optional StatutoryDate when shifted.
type TaxYearQuarterEstimatedPayments struct {
	Quarter       int                         `json:"quarter"`
	DueDate       string                      `json:"dueDate"`
	StatutoryDate string                      `json:"statutoryDate,omitempty"`
	AmountPaid    USD                         `json:"amountPaid"`
	PaymentCount  int                         `json:"paymentCount"`
	Payments      []EstimatedTaxPaymentRecord `json:"payments"`
}

func (q *TaxYearQuarterEstimatedPayments) UnmarshalJSON(raw []byte) error {
	type wire TaxYearQuarterEstimatedPayments
	return contractjson.Object(raw, (*wire)(q))
}

// TaxYearStatePaymentSummary aggregates state withholding (from
// TaxWithholdingSnapshots and Schedule K-1 stateTaxWithheld) and state
// estimated tax payments as evidence for one 2-letter US state/DC code.
type TaxYearStatePaymentSummary struct {
	StateCode         string `json:"stateCode"`
	Withholding       USD    `json:"withholding"`
	EstimatedPayments USD    `json:"estimatedPayments"`
	Total             USD    `json:"total"`
	PaymentCount      int    `json:"paymentCount"`
}

func (s *TaxYearStatePaymentSummary) UnmarshalJSON(raw []byte) error {
	type wire TaxYearStatePaymentSummary
	return contractjson.Object(raw, (*wire)(s))
}

// TaxYearPaymentsSummary aggregates federal Section 31 withholding (including
// federal W-2 Additional Medicare withholding and K-1 federal withholding),
// federal quarterly estimated tax payments (Q1–Q4, paymentDate <= asOf), and
// state payment evidence grouped by 2-letter stateCode.
type TaxYearPaymentsSummary struct {
	FederalWithholdingTotal    USD                                   `json:"federalWithholdingTotal"`
	FederalWithholdingBySource map[string]USD                        `json:"federalWithholdingBySource"`
	FederalEstimatedTotal      USD                                   `json:"federalEstimatedTotal"`
	FederalEstimatedByQuarter  []TaxYearQuarterEstimatedPayments     `json:"federalEstimatedByQuarter"`
	TotalFederalPayments       USD                                   `json:"totalFederalPayments"`
	StatePaymentsByState       map[string]TaxYearStatePaymentSummary `json:"statePaymentsByState"`
}

func (p *TaxYearPaymentsSummary) UnmarshalJSON(raw []byte) error {
	type wire TaxYearPaymentsSummary
	return contractjson.Object(raw, (*wire)(p))
}

// TaxYearSafeHarborSummary reports exact-cent IRC §6654 federal safe-harbor
// targets and status across all four evaluation modes (complete,
// prior_year_only, current_year_only, insufficient_input).
type TaxYearSafeHarborSummary struct {
	Status                         string                     `json:"status"`
	FilingStatus                   string                     `json:"filingStatus,omitempty"`
	EstimatedCurrentYearFederalTax *USD                       `json:"estimatedCurrentYearFederalTax,omitempty"`
	PriorYearSafeHarbor            *PriorYearSafeHarborAnchor `json:"priorYearSafeHarbor,omitempty"`
	CurrentYear90Target            *USD                       `json:"currentYear90Target,omitempty"`
	PriorYearTarget                *USD                       `json:"priorYearTarget,omitempty"`
	PriorYearHighIncomeThreshold   *USD                       `json:"priorYearHighIncomeThreshold,omitempty"`
	PriorYearPctBps                *int                       `json:"priorYearPctBps,omitempty"`
	RequiredAnnualPayment          *USD                       `json:"requiredAnnualPayment,omitempty"`
	BindingMethod                  string                     `json:"bindingMethod,omitempty"`
	SafeHarborMet                  *bool                      `json:"safeHarborMet,omitempty"`
	TaxMinusWithholding            *USD                       `json:"taxMinusWithholding,omitempty"`
	SafeHarborShortfall            *USD                       `json:"safeHarborShortfall,omitempty"`
	SafeHarborSurplus              *USD                       `json:"safeHarborSurplus,omitempty"`
}

func (s *TaxYearSafeHarborSummary) UnmarshalJSON(raw []byte) error {
	type wire TaxYearSafeHarborSummary
	return contractjson.Object(raw, (*wire)(s))
}

// TaxYearHSAEvidence summarizes HSA qualified medical expense receipts from
// the shoebox ledger as of ActivityThrough.
type TaxYearHSAEvidence struct {
	TaxYearIncurred            USD `json:"taxYearIncurred"`
	TaxYearReimbursed          USD `json:"taxYearReimbursed"`
	CumulativeUnreimbursedAsOf USD `json:"cumulativeUnreimbursedAsOf"`
	ReceiptCount               int `json:"receiptCount"`
}

func (h *TaxYearHSAEvidence) UnmarshalJSON(raw []byte) error {
	type wire TaxYearHSAEvidence
	return contractjson.Object(raw, (*wire)(h))
}

// TaxYearEquityCompEvidence summarizes employer equity vesting tranches and
// ESPP purchases occurring inside [YYYY-01-01, ActivityThrough].
type TaxYearEquityCompEvidence struct {
	VestingEventCount int      `json:"vestingEventCount"`
	ESPPPurchaseCount int      `json:"esppPurchaseCount"`
	GrantIDs          []string `json:"grantIds"`
}

func (e *TaxYearEquityCompEvidence) UnmarshalJSON(raw []byte) error {
	type wire TaxYearEquityCompEvidence
	return contractjson.Object(raw, (*wire)(e))
}

// TaxYearRealEstateEvidence summarizes active properties owned as of
// ActivityThrough and their YTD property-tax escrow disbursements from
// propertySummaryTx.
type TaxYearRealEstateEvidence struct {
	PropertyCount                 int `json:"propertyCount"`
	YTDPropertyTaxEscrowDisbursed USD `json:"ytdPropertyTaxEscrowDisbursed"`
}

func (r *TaxYearRealEstateEvidence) UnmarshalJSON(raw []byte) error {
	type wire TaxYearRealEstateEvidence
	return contractjson.Object(raw, (*wire)(r))
}

// TaxYearAccountFlowsEvidence summarizes tax-advantaged account flows (Roth
// conversions, 529 deposits) and verified paycheck_actuals DecisionRecords
// inside [YYYY-01-01, ActivityThrough].
type TaxYearAccountFlowsEvidence struct {
	RothConversionTotal          USD `json:"rothConversionTotal"`
	Plan529DepositTotal          USD `json:"plan529DepositTotal"`
	VerifiedPaycheckActualsCount int `json:"verifiedPaycheckActualsCount"`
}

func (a *TaxYearAccountFlowsEvidence) UnmarshalJSON(raw []byte) error {
	type wire TaxYearAccountFlowsEvidence
	return contractjson.Object(raw, (*wire)(a))
}

// TaxYearCrossDomainEvidence aggregates read-only cross-domain tax-year
// evidence from HSA, equity compensation, real estate escrow, and account flows.
type TaxYearCrossDomainEvidence struct {
	HSA          TaxYearHSAEvidence          `json:"hsa"`
	EquityComp   TaxYearEquityCompEvidence   `json:"equityComp"`
	RealEstate   TaxYearRealEstateEvidence   `json:"realEstate"`
	AccountFlows TaxYearAccountFlowsEvidence `json:"accountFlows"`
}

func (e *TaxYearCrossDomainEvidence) UnmarshalJSON(raw []byte) error {
	type wire TaxYearCrossDomainEvidence
	return contractjson.Object(raw, (*wire)(e))
}

// TaxYearDocumentSummary is a strictly URI-free summary of an active tax-year
// DocumentRef (safe for CPA packets and read-only MCP responses).
type TaxYearDocumentSummary struct {
	ID            string       `json:"id"`
	Kind          DocumentKind `json:"kind"`
	Title         string       `json:"title"`
	EffectiveDate string       `json:"effectiveDate"`
	SHA256        string       `json:"sha256,omitempty"`
	TaxYear       int          `json:"taxYear,omitempty"`
	LinkedRefs    []AssetRef   `json:"linkedRefs"`
}

func (d *TaxYearDocumentSummary) UnmarshalJSON(raw []byte) error {
	type wire TaxYearDocumentSummary
	return contractjson.Object(raw, (*wire)(d))
}

// TaxYearDiagnostic records a deterministic completeness, continuity, or
// boundary diagnostic on a TaxYearPositionProjection.
type TaxYearDiagnostic struct {
	Code       string `json:"code"`
	Severity   string `json:"severity"`
	SubjectRef string `json:"subjectRef,omitempty"`
	Message    string `json:"message"`
}

func (d *TaxYearDiagnostic) UnmarshalJSON(raw []byte) error {
	type wire TaxYearDiagnostic
	return contractjson.Object(raw, (*wire)(d))
}

// TaxYearPositionProjection (TaxYearPositionProjection/v1) is the read-only,
// single-snapshot, exact-cent, URI-free projection of a household's tax-year
// financial position as of AsOf.
type TaxYearPositionProjection struct {
	TaxYear               int                             `json:"taxYear"`
	AsOf                  string                          `json:"asOf"`
	ActivityThrough       string                          `json:"activityThrough"`
	RulesVersion          string                          `json:"rulesVersion"`
	Completeness          string                          `json:"completeness"`
	PositionFound         bool                            `json:"positionFound"`
	PositionRevision      Revision                        `json:"positionRevision,omitempty"`
	FilingStatus          string                          `json:"filingStatus,omitempty"`
	Brokerage             TaxYearBrokerageSummary         `json:"brokerage"`
	PrivateBusinesses     TaxYearPrivateBusinessesSummary `json:"privateBusinesses"`
	CapitalGains          TaxYearCapitalGainsSummary      `json:"capitalGains"`
	Payments              TaxYearPaymentsSummary          `json:"payments"`
	SafeHarbor            TaxYearSafeHarborSummary        `json:"safeHarbor"`
	DeductionsAndCredits  *TaxYearDeductionsAndCredits    `json:"deductionsAndCredits,omitempty"`
	Evidence              TaxYearCrossDomainEvidence      `json:"evidence"`
	Documents             []TaxYearDocumentSummary        `json:"documents"`
	Diagnostics           []TaxYearDiagnostic             `json:"diagnostics"`
	MissingInputs         []string                        `json:"missingInputs"`
	UnsupportedBoundaries []string                        `json:"unsupportedBoundaries"`
}

func (p *TaxYearPositionProjection) UnmarshalJSON(raw []byte) error {
	type wire TaxYearPositionProjection
	return contractjson.Object(raw, (*wire)(p))
}
