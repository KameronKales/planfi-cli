package planning

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// CPAPacketSchemaVersion is the current schemaVersion for CPAPacket.
const CPAPacketSchemaVersion = 1

// CPARealizedLotsAnnotation is the mandatory disclosure accompanying every
// realized brokerage lot table and subtotal in CPAPacket.
const CPARealizedLotsAnnotation = "before wash-sale adjustments"

// CPATaxAdvantagedVerificationNotice discloses that tax-advantaged flows and
// decision receipts are household-recorded facts requiring tax-form verification
// and that untagged QCDs are never fabricated.
const CPATaxAdvantagedVerificationNotice = "Household-recorded tax-advantaged flows and decision receipts only; verify against custodian Forms 1099-R, Form 5498, and charitable acknowledgment letters. Untagged QCDs are not fabricated."

// CPANonFabricationNotice discloses that CPAPacket aggregates persisted
// organizer schedules and never fabricates taxable income.
const CPANonFabricationNotice = "Persisted PlanFi organizer records only; taxable income is never fabricated as $0.00 when W-2, Form 1099, Form 1040, or trade records are absent."

// CPAPacketRequest configures a read-only, single-snapshot CPA tax-year
// organizer projection over the closed civil-date window
// [YYYY-01-01, min(AsOf, YYYY-12-31)] under an optional ViewScope or composable
// VisibilityPolicy (mutually exclusive; defaulting to ViewScopeCPA when both
// are omitted).
type CPAPacketRequest struct {
	AsOf             string            `json:"asOf"`
	TaxYear          int               `json:"taxYear,omitempty"`
	ViewScope        ViewScope         `json:"viewScope,omitempty"`
	VisibilityPolicy *VisibilityPolicy `json:"visibilityPolicy,omitempty"`
}

// UnmarshalJSON strictly decodes CPAPacketRequest, rejecting unknown fields,
// duplicate keys, explicit null values, invalid dates, out-of-range tax years,
// invalid/blank explicit viewScope values, and simultaneous viewScope +
// visibilityPolicy with RFC 6901 JSON Pointers.
func (r *CPAPacketRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf             string            `json:"asOf"`
		TaxYear          *int              `json:"taxYear,omitempty"`
		ViewScope        *ViewScope        `json:"viewScope,omitempty"`
		VisibilityPolicy *VisibilityPolicy `json:"visibilityPolicy,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	taxYear := 0
	if wire.TaxYear != nil {
		if *wire.TaxYear == 0 {
			return contractjson.At("taxYear", errors.New("taxYear must be a four-digit year from 1900 through 2199"))
		}
		taxYear = *wire.TaxYear
	}
	var scope ViewScope
	if wire.ViewScope != nil {
		scope = *wire.ViewScope
	}
	decoded := CPAPacketRequest{
		AsOf:             wire.AsOf,
		TaxYear:          taxYear,
		ViewScope:        scope,
		VisibilityPolicy: wire.VisibilityPolicy,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// EffectiveViewScope returns r.ViewScope, defaulting an omitted scope ("") to
// ViewScopeCPA.
func (r CPAPacketRequest) EffectiveViewScope() ViewScope {
	if r.ViewScope == "" {
		return ViewScopeCPA
	}
	return r.ViewScope
}

// EffectiveTaxYear returns r.TaxYear when positive, or the civil year of r.AsOf.
func (r CPAPacketRequest) EffectiveTaxYear() (int, error) {
	if err := validatePropertySummaryAsOf(r.AsOf); err != nil {
		return 0, contractjson.At("asOf", err)
	}
	asOfYear, err := strconv.Atoi(r.AsOf[:4])
	if err != nil {
		return 0, contractjson.At("asOf", errors.New("asOf must be a calendar date YYYY-MM-DD from 1900 through 2199"))
	}
	if r.TaxYear == 0 {
		return asOfYear, nil
	}
	if r.TaxYear < 1900 || r.TaxYear > 2199 {
		return 0, contractjson.At("taxYear", errors.New("taxYear must be from 1900 through 2199"))
	}
	if r.TaxYear > asOfYear {
		return 0, contractjson.At("taxYear", fmt.Errorf("taxYear %d cannot be later than asOf year %d", r.TaxYear, asOfYear))
	}
	return r.TaxYear, nil
}

// Validate checks all CPAPacketRequest invariants without mutating r.
func (r CPAPacketRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a normalized defensive copy.
func (r CPAPacketRequest) Canonical() (CPAPacketRequest, error) {
	taxYear, err := r.EffectiveTaxYear()
	if err != nil {
		return CPAPacketRequest{}, err
	}
	policy, err := ResolveRequestVisibilityPolicy(r.ViewScope, r.VisibilityPolicy, ViewScopeCPA)
	if err != nil {
		return CPAPacketRequest{}, err
	}
	if policy.HasTaxYearFilter() && !policy.AllowsTaxYear(taxYear) {
		return CPAPacketRequest{}, contractjson.At("taxYear", fmt.Errorf("taxYear %d is not permitted by visibilityPolicy taxYears", taxYear))
	}
	if policy.HasEffectiveRange() && !policy.AllowsCivilDate(r.AsOf) {
		return CPAPacketRequest{}, contractjson.At("asOf", fmt.Errorf("asOf %q is outside visibilityPolicy effectiveRange", r.AsOf))
	}
	return CPAPacketRequest{
		AsOf:             r.AsOf,
		TaxYear:          r.TaxYear,
		ViewScope:        r.ViewScope,
		VisibilityPolicy: cloneVisibilityPolicyPtr(r.VisibilityPolicy),
	}, nil
}

// CPARealizedLotRow records one realized taxable brokerage sale within the
// tax-year window, preserving exact-cent proceeds/basis/gain and IRC §1223(9)
// inherited long-term holding period.
type CPARealizedLotRow struct {
	AccountID       string                   `json:"accountId"`
	AccountName     string                   `json:"accountName"`
	Institution     string                   `json:"institution"`
	TradeID         string                   `json:"tradeId"`
	TradeDate       string                   `json:"tradeDate"`
	Symbol          string                   `json:"symbol"`
	LotID           string                   `json:"lotId"`
	Shares          ShareQuantity            `json:"shares"`
	Acquired        string                   `json:"acquired,omitempty"`
	AcquisitionType BrokerageAcquisitionType `json:"acquisitionType,omitempty"`
	Term            string                   `json:"term"`
	NetProceeds     USD                      `json:"netProceeds"`
	AllocatedBasis  USD                      `json:"allocatedBasis"`
	RealizedGain    USD                      `json:"realizedGain"`
	Annotation      string                   `json:"annotation"`
}

func (r *CPARealizedLotRow) UnmarshalJSON(raw []byte) error {
	type wire CPARealizedLotRow
	return contractjson.Object(raw, (*wire)(r))
}

// CPARealizedLotsSection summarizes all realized taxable brokerage sells in the
// tax-year window with exact-cent short-term, long-term, and total subtotals.
type CPARealizedLotsSection struct {
	Annotation           string              `json:"annotation"`
	Lots                 []CPARealizedLotRow `json:"lots"`
	ShortTermNetGain     USD                 `json:"shortTermNetGain"`
	LongTermNetGain      USD                 `json:"longTermNetGain"`
	UnknownTermNetGain   *USD                `json:"unknownTermNetGain,omitempty"`
	TotalNetProceeds     USD                 `json:"totalNetProceeds"`
	TotalAllocatedBasis  USD                 `json:"totalAllocatedBasis"`
	TotalNetRealizedGain USD                 `json:"totalNetRealizedGain"`
}

func (s *CPARealizedLotsSection) UnmarshalJSON(raw []byte) error {
	type wire CPARealizedLotsSection
	return contractjson.Object(raw, (*wire)(s))
}

// CPADividendRow records one brokerage cash or reinvested dividend payment in
// the tax-year window.
type CPADividendRow struct {
	AccountID       string `json:"accountId"`
	AccountName     string `json:"accountName"`
	Institution     string `json:"institution"`
	PaymentID       string `json:"paymentId"`
	Date            string `json:"date"`
	Symbol          string `json:"symbol"`
	TaxCharacter    string `json:"taxCharacter"`
	Amount          USD    `json:"amount"`
	ReinvestedBasis *USD   `json:"reinvestedBasis,omitempty"`
}

func (r *CPADividendRow) UnmarshalJSON(raw []byte) error {
	type wire CPADividendRow
	return contractjson.Object(raw, (*wire)(r))
}

// CPAInterestRow records one brokerage cash interest credit in the tax-year window.
type CPAInterestRow struct {
	AccountID   string `json:"accountId"`
	AccountName string `json:"accountName"`
	Institution string `json:"institution"`
	CreditID    string `json:"creditId"`
	Date        string `json:"date"`
	Amount      USD    `json:"amount"`
}

func (r *CPAInterestRow) UnmarshalJSON(raw []byte) error {
	type wire CPAInterestRow
	return contractjson.Object(raw, (*wire)(r))
}

// CPADividendsAndInterestSection aggregates brokerage dividend and interest
// receipts by tax character within the tax-year window.
type CPADividendsAndInterestSection struct {
	Dividends          []CPADividendRow `json:"dividends"`
	QualifiedDividends USD              `json:"qualifiedDividends"`
	OrdinaryDividends  USD              `json:"ordinaryDividends"`
	UnknownDividends   USD              `json:"unknownDividends"`
	TotalDividends     USD              `json:"totalDividends"`
	Interest           []CPAInterestRow `json:"interest"`
	TotalInterest      USD              `json:"totalInterest"`
}

func (s *CPADividendsAndInterestSection) UnmarshalJSON(raw []byte) error {
	type wire CPADividendsAndInterestSection
	return contractjson.Object(raw, (*wire)(s))
}

// CPARothConversionFlow records one household-recorded Roth conversion transfer
// (traditional-ira/401k/403b/457b -> roth-ira) in the tax-year window.
type CPARothConversionFlow struct {
	FlowID           string `json:"flowId"`
	Date             string `json:"date"`
	FromAccountID    string `json:"fromAccountId"`
	FromAccountName  string `json:"fromAccountName"`
	FromAccountKind  string `json:"fromAccountKind"`
	ToAccountID      string `json:"toAccountId"`
	ToAccountName    string `json:"toAccountName"`
	Amount           USD    `json:"amount"`
	VerificationNote string `json:"verificationNote"`
}

func (f *CPARothConversionFlow) UnmarshalJSON(raw []byte) error {
	type wire CPARothConversionFlow
	return contractjson.Object(raw, (*wire)(f))
}

// CPA529AccountSummary reports persisted IRC §529 custodian metadata as of windowEnd.
type CPA529AccountSummary struct {
	AccountID         string   `json:"accountId"`
	AccountName       string   `json:"accountName"`
	Institution       string   `json:"institution"`
	Owners            []string `json:"owners"`
	Beneficiary       string   `json:"beneficiary,omitempty"`
	OpenedOn          string   `json:"openedOn,omitempty"`
	AsOf              string   `json:"asOf,omitempty"`
	Balance           Balance  `json:"balance"`
	ContributionBasis *USD     `json:"contributionBasis,omitempty"`
}

func (a *CPA529AccountSummary) UnmarshalJSON(raw []byte) error {
	type wire CPA529AccountSummary
	return contractjson.Object(raw, (*wire)(a))
}

// CPA529DepositFlow records one household-recorded deposit into a 529 account
// during the tax-year window.
type CPA529DepositFlow struct {
	FlowID           string `json:"flowId"`
	Date             string `json:"date"`
	FromAccountID    string `json:"fromAccountId,omitempty"`
	ToAccountID      string `json:"toAccountId"`
	ToAccountName    string `json:"toAccountName"`
	Amount           USD    `json:"amount"`
	VerificationNote string `json:"verificationNote"`
}

func (f *CPA529DepositFlow) UnmarshalJSON(raw []byte) error {
	type wire CPA529DepositFlow
	return contractjson.Object(raw, (*wire)(f))
}

// CPA401kRothSummary reports persisted 401(k) designated Roth balance and basis
// as of windowEnd.
type CPA401kRothSummary struct {
	AccountID             string   `json:"accountId"`
	AccountName           string   `json:"accountName"`
	Institution           string   `json:"institution"`
	Employer              string   `json:"employer,omitempty"`
	Owners                []string `json:"owners"`
	AsOf                  string   `json:"asOf,omitempty"`
	Balance               Balance  `json:"balance"`
	DesignatedRothBalance *USD     `json:"designatedRothBalance,omitempty"`
	DesignatedRothBasis   *USD     `json:"designatedRothBasis,omitempty"`
}

func (a *CPA401kRothSummary) UnmarshalJSON(raw []byte) error {
	type wire CPA401kRothSummary
	return contractjson.Object(raw, (*wire)(a))
}

// CPADecisionEvidence summarizes a scope-permitted tax or retirement
// DecisionRecord for CPA review without leaking disallowed rationale.
type CPADecisionEvidence struct {
	ID               string           `json:"id"`
	Title            string           `json:"title"`
	Category         DecisionCategory `json:"category"`
	Status           DecisionStatus   `json:"status"`
	EffectiveAt      string           `json:"effectiveAt"`
	ReceiptID        string           `json:"receiptId,omitempty"`
	Summary          string           `json:"summary"`
	Rationale        string           `json:"rationale,omitempty"`
	DecidedAt        string           `json:"decidedAt,omitempty"`
	VerifiedAt       string           `json:"verifiedAt,omitempty"`
	VerificationNote string           `json:"verificationNote"`
}

func (e *CPADecisionEvidence) UnmarshalJSON(raw []byte) error {
	type wire CPADecisionEvidence
	return contractjson.Object(raw, (*wire)(e))
}

// CPATaxAdvantagedFlowsSection groups Roth conversion flows, 529 accounts &
// deposits, 401(k) designated Roth balances/basis, and verified tax/retirement
// decision evidence.
type CPATaxAdvantagedFlowsSection struct {
	VerificationNotice   string                  `json:"verificationNotice"`
	RothConversions      []CPARothConversionFlow `json:"rothConversions"`
	TotalRothConversions USD                     `json:"totalRothConversions"`
	Plan529Accounts      []CPA529AccountSummary  `json:"plan529Accounts"`
	Plan529Deposits      []CPA529DepositFlow     `json:"plan529Deposits"`
	Total529Deposits     USD                     `json:"total529Deposits"`
	Plan401kRothAccounts []CPA401kRothSummary    `json:"plan401kRothAccounts"`
	EvidenceRecords      []CPADecisionEvidence   `json:"evidenceRecords"`
}

func (s *CPATaxAdvantagedFlowsSection) UnmarshalJSON(raw []byte) error {
	type wire CPATaxAdvantagedFlowsSection
	return contractjson.Object(raw, (*wire)(s))
}

// CPAHSAReceiptRow records one active HSA QME shoebox receipt as of windowEnd.
type CPAHSAReceiptRow struct {
	ID                  string `json:"id"`
	HSAAccountID        string `json:"hsaAccountId"`
	ServiceDate         string `json:"serviceDate"`
	Provider            string `json:"provider"`
	Description         string `json:"description,omitempty"`
	Amount              USD    `json:"amount"`
	ReimbursedAmount    USD    `json:"reimbursedAmount"`
	ReimbursedOn        string `json:"reimbursedOn,omitempty"`
	UnreimbursedAmount  USD    `json:"unreimbursedAmount"`
	IncurredInTaxYear   bool   `json:"incurredInTaxYear"`
	ReimbursedInTaxYear bool   `json:"reimbursedInTaxYear"`
}

func (r *CPAHSAReceiptRow) UnmarshalJSON(raw []byte) error {
	type wire CPAHSAReceiptRow
	return contractjson.Object(raw, (*wire)(r))
}

// CPAHSAShoeboxSection summarizes IRC §223(d)(2) HSA qualified medical expense
// reimbursements, current-year incurred expenses, and cumulative unreimbursed
// carryforward as of windowEnd.
type CPAHSAShoeboxSection struct {
	Receipts                   []CPAHSAReceiptRow `json:"receipts"`
	TaxYearReimbursed          USD                `json:"taxYearReimbursed"`
	TaxYearIncurred            USD                `json:"taxYearIncurred"`
	CumulativeUnreimbursedAsOf USD                `json:"cumulativeUnreimbursedAsOf"`
}

func (s *CPAHSAShoeboxSection) UnmarshalJSON(raw []byte) error {
	type wire CPAHSAShoeboxSection
	return contractjson.Object(raw, (*wire)(s))
}

// CPAEquityVestRow records one RSU/ISO vesting tranche occurring in the tax-year window.
type CPAEquityVestRow struct {
	GrantID     string        `json:"grantId"`
	Kind        string        `json:"kind"`
	Symbol      string        `json:"symbol"`
	Owner       string        `json:"owner"`
	Employer    string        `json:"employer,omitempty"`
	GrantDate   string        `json:"grantDate"`
	TrancheID   string        `json:"trancheId"`
	VestDate    string        `json:"vestDate"`
	Shares      ShareQuantity `json:"shares"`
	StrikePrice *UnitPrice    `json:"strikePrice,omitempty"`
}

func (r *CPAEquityVestRow) UnmarshalJSON(raw []byte) error {
	type wire CPAEquityVestRow
	return contractjson.Object(raw, (*wire)(r))
}

// CPAESPPPurchaseRow records one ESPP purchase occurring in the tax-year window.
type CPAESPPPurchaseRow struct {
	GrantID       string        `json:"grantId"`
	Symbol        string        `json:"symbol"`
	Owner         string        `json:"owner"`
	Employer      string        `json:"employer,omitempty"`
	GrantDate     string        `json:"grantDate"`
	PurchaseDate  string        `json:"purchaseDate"`
	Shares        ShareQuantity `json:"shares"`
	OfferingFMV   *UnitPrice    `json:"offeringFmv,omitempty"`
	PurchaseFMV   *UnitPrice    `json:"purchaseFmv,omitempty"`
	PurchasePrice *UnitPrice    `json:"purchasePrice,omitempty"`
	DiscountBps   *int          `json:"discountBps,omitempty"`
	Lookback      *bool         `json:"lookback,omitempty"`
}

func (r *CPAESPPPurchaseRow) UnmarshalJSON(raw []byte) error {
	type wire CPAESPPPurchaseRow
	return contractjson.Object(raw, (*wire)(r))
}

// CPAEquityCompSection lists equity compensation vesting tranches and ESPP
// purchases occurring within the tax-year window.
type CPAEquityCompSection struct {
	VestingTranches []CPAEquityVestRow   `json:"vestingTranches"`
	ESPPPurchases   []CPAESPPPurchaseRow `json:"esppPurchases"`
}

func (s *CPAEquityCompSection) UnmarshalJSON(raw []byte) error {
	type wire CPAEquityCompSection
	return contractjson.Object(raw, (*wire)(s))
}

// CPARealEstatePropertyRow summarizes one property's IRC §121/§1016 cost basis
// and YTD property-tax escrow disbursements via propertySummaryTx without
// leaking utility metadata, portal URLs, or payment-account numbers.
type CPARealEstatePropertyRow struct {
	PropertyID               string                   `json:"propertyId"`
	Name                     string                   `json:"name"`
	Kind                     string                   `json:"kind"`
	Owner                    string                   `json:"owner"`
	PurchaseDate             string                   `json:"purchaseDate"`
	PurchasePriceUSD         USD                      `json:"purchasePriceUsd"`
	ClosingCostsUSD          USD                      `json:"closingCostsUsd"`
	CapitalImprovementsUSD   USD                      `json:"capitalImprovementsUsd"`
	CostBasisAdjustmentUSD   *USD                     `json:"costBasisAdjustmentUsd,omitempty"`
	AdjustedBasisUSD         USD                      `json:"adjustedBasisUsd"`
	BasisAuditStatus         PropertyBasisAuditStatus `json:"basisAuditStatus"`
	CapitalImprovementDocIDs []string                 `json:"capitalImprovementDocIds"`
	PropertyTaxEscrowYTD     USD                      `json:"propertyTaxEscrowYtd"`
	PropertyTaxEscrowCount   int                      `json:"propertyTaxEscrowCount"`
}

func (r *CPARealEstatePropertyRow) UnmarshalJSON(raw []byte) error {
	type wire CPARealEstatePropertyRow
	return contractjson.Object(raw, (*wire)(r))
}

// CPARealEstateSection aggregates real estate cost basis and YTD property-tax
// escrow disbursements for the tax year.
type CPARealEstateSection struct {
	Properties                []CPARealEstatePropertyRow `json:"properties"`
	TotalPropertyTaxEscrowYTD USD                        `json:"totalPropertyTaxEscrowYtd"`
}

func (s *CPARealEstateSection) UnmarshalJSON(raw []byte) error {
	type wire CPARealEstateSection
	return contractjson.Object(raw, (*wire)(s))
}

// CPAPaycheckActualRecord captures one paycheck_actuals DecisionRecord
// overlapping the tax-year window.
type CPAPaycheckActualRecord struct {
	ID             string           `json:"id"`
	Title          string           `json:"title"`
	Category       DecisionCategory `json:"category"`
	Status         DecisionStatus   `json:"status"`
	EffectiveAt    string           `json:"effectiveAt"`
	ReceiptID      string           `json:"receiptId,omitempty"`
	Summary        string           `json:"summary"`
	Rationale      string           `json:"rationale,omitempty"`
	EarnerID       string           `json:"earnerId"`
	Metric         string           `json:"metric"`
	ExpectedAmount USD              `json:"expectedAmount"`
	WindowStart    string           `json:"windowStart"`
	WindowEnd      string           `json:"windowEnd"`
	VerifiedAt     string           `json:"verifiedAt,omitempty"`
}

func (r *CPAPaycheckActualRecord) UnmarshalJSON(raw []byte) error {
	type wire CPAPaycheckActualRecord
	return contractjson.Object(raw, (*wire)(r))
}

// CPAPaycheckAndTaxSection groups paycheck_actuals and tax/retirement decision
// records relevant to the tax-year window.
type CPAPaycheckAndTaxSection struct {
	PaycheckActuals []CPAPaycheckActualRecord `json:"paycheckActuals"`
	TaxDecisions    []CPADecisionEvidence     `json:"taxDecisions"`
}

func (s *CPAPaycheckAndTaxSection) UnmarshalJSON(raw []byte) error {
	type wire CPAPaycheckAndTaxSection
	return contractjson.Object(raw, (*wire)(s))
}

// CPAPacket is the deterministic, read-only, exact-cent CPA tax-year organizer
// projection over [WindowStart, WindowEnd] under ScopeMeta.ViewScope.
type CPAPacket struct {
	SchemaVersion        int                            `json:"schemaVersion"`
	AsOf                 string                         `json:"asOf"`
	TaxYear              int                            `json:"taxYear"`
	WindowStart          string                         `json:"windowStart"`
	WindowEnd            string                         `json:"windowEnd"`
	PacketDigest         string                         `json:"packetDigest"`
	ScopeMeta            ScopeProjectionMeta            `json:"scopeMeta"`
	NonFabricationNotice string                         `json:"nonFabricationNotice"`
	RealizedLots         CPARealizedLotsSection         `json:"realizedLots"`
	DividendsAndInterest CPADividendsAndInterestSection `json:"dividendsAndInterest"`
	TaxAdvantagedFlows   CPATaxAdvantagedFlowsSection   `json:"taxAdvantagedFlows"`
	HSAShoebox           CPAHSAShoeboxSection           `json:"hsaShoebox"`
	EquityComp           CPAEquityCompSection           `json:"equityComp"`
	RealEstate           CPARealEstateSection           `json:"realEstate"`
	PaycheckAndTax       CPAPaycheckAndTaxSection       `json:"paycheckAndTax"`
	TaxYearPosition      *TaxYearPositionProjection     `json:"taxYearPosition,omitempty"`
	Documents            []ProjectedDocumentRef         `json:"documents"`
	Complete             bool                           `json:"complete"`
	MissingInputs        []string                       `json:"missingInputs"`
}

func (p *CPAPacket) UnmarshalJSON(raw []byte) error {
	type wire CPAPacket
	return contractjson.Object(raw, (*wire)(p))
}

// BuildCPAPacket constructs a read-only CPA tax-year organizer in a single
// h.db.View snapshot over [YYYY-01-01, min(AsOf, YYYY-12-31)], defaulting to
// ViewScopeCPA when both ViewScope and VisibilityPolicy are omitted.
func (h *Household) BuildCPAPacket(
	ctx context.Context,
	req CPAPacketRequest,
) (CPAPacket, error) {
	canon, err := req.Canonical()
	if err != nil {
		return CPAPacket{}, err
	}
	policy, err := ResolveRequestVisibilityPolicy(canon.ViewScope, canon.VisibilityPolicy, ViewScopeCPA)
	if err != nil {
		return CPAPacket{}, err
	}
	packet, err := transaction(ctx, h.db.View, func(tx household.Reader) (CPAPacket, error) {
		return buildCPAPacketTxWithPolicy(ctx, tx, canon, policy)
	})
	if err != nil {
		return CPAPacket{}, SanitizeErrorForPolicy(policy, err)
	}
	return packet, nil
}

// buildCPAPacketTx builds a CPAPacket inside an existing read-only household
// transaction so unified packet dispatchers can reuse a single snapshot.
func buildCPAPacketTx(
	ctx context.Context,
	tx household.Reader,
	req CPAPacketRequest,
) (CPAPacket, error) {
	if err := ctx.Err(); err != nil {
		return CPAPacket{}, err
	}
	if tx == nil {
		return CPAPacket{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return CPAPacket{}, err
	}
	policy, err := ResolveRequestVisibilityPolicy(canon.ViewScope, canon.VisibilityPolicy, ViewScopeCPA)
	if err != nil {
		return CPAPacket{}, err
	}
	return buildCPAPacketTxWithPolicy(ctx, tx, canon, policy)
}

func buildCPAPacketTxWithPolicy(
	ctx context.Context,
	tx household.Reader,
	req CPAPacketRequest,
	policy *CompiledVisibilityPolicy,
) (CPAPacket, error) {
	if err := ctx.Err(); err != nil {
		return CPAPacket{}, err
	}
	if tx == nil {
		return CPAPacket{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	if policy == nil {
		return CPAPacket{}, contractjson.At("visibilityPolicy", errors.New("visibilityPolicy must not be nil"))
	}
	packet, err := assembleCPAPacketTx(ctx, tx, req, policy)
	if err != nil {
		return CPAPacket{}, SanitizeErrorForPolicy(policy, err)
	}
	return packet, nil
}

func policyAllowsCPABrokerage(policy *CompiledVisibilityPolicy) bool {
	return policy != nil &&
		policy.AllowsDomain("investment-account") &&
		policy.AllowsGraphNodeKind(GraphNodeAccount) &&
		policy.AllowsDomain("brokerage-trades") &&
		policy.AllowsFieldGroup(VisibilityFieldBrokerageTrades)
}

func policyAllowsCPARealizedLots(policy *CompiledVisibilityPolicy) bool {
	return policyAllowsCPABrokerage(policy) &&
		policy.AllowsDomain("brokerage-lots") &&
		policy.AllowsFieldGroup(VisibilityFieldBrokerageLots)
}

func policyAllowsCPAHSA(policy *CompiledVisibilityPolicy) bool {
	return policy != nil && policy.AllowsAuditDomain("hsa-receipt")
}

func policyAllowsCPAEquityComp(policy *CompiledVisibilityPolicy) bool {
	return policy != nil &&
		policy.AllowsAuditDomain("equity-grant") &&
		policy.AllowsGraphNodeKind(GraphNodeGrant) &&
		policy.AllowsFieldGroup(VisibilityFieldGrantShareDetails)
}

func policyAllowsCPARealEstate(policy *CompiledVisibilityPolicy) bool {
	return policy != nil &&
		policy.AllowsAuditDomain("real-estate-property") &&
		policy.AllowsGraphNodeKind(GraphNodeProperty) &&
		policy.AllowsFieldGroup(VisibilityFieldPropertyCostBasis)
}

func policyAllowsCPAEscrow(policy *CompiledVisibilityPolicy) bool {
	return policy != nil &&
		policy.AllowsDomain("lender-loan") &&
		policy.AllowsGraphNodeKind(GraphNodeLoan) &&
		policy.AllowsFieldGroup(VisibilityFieldLoanFinancials)
}

func policyAllowsCPATaxYearPosition(policy *CompiledVisibilityPolicy) bool {
	if policy == nil || policy.HasAssetRefFilter() || policy.HasEffectiveRange() || policy.HasTaxYearFilter() {
		return false
	}
	return policy.AllowsAuditDomain("tax-year-position") &&
		policy.AllowsAuditDomain("private-business-k1") &&
		policy.AllowsDomain("other-asset") &&
		policy.AllowsGraphNodeKind(GraphNodeOtherAsset) &&
		policy.AllowsOtherAsset(OtherAssetPrivateBusiness) &&
		policyAllowsCPARealizedLots(policy) &&
		policyAllowsCPAHSA(policy) &&
		policyAllowsCPAEquityComp(policy) &&
		policyAllowsCPARealEstate(policy) &&
		policyAllowsCPAEscrow(policy) &&
		policy.AllowsAuditDomain("decision-record") &&
		policy.AllowsDecisionRecord(DecisionCategoryTax) &&
		policy.AllowsDecisionRecord(DecisionCategoryRetirement)
}

func isRothConversionSourceKind(kind string) bool {
	switch kind {
	case "traditional-ira", "401k", "403b", "457b":
		return true
	default:
		return false
	}
}

func dateInClosedWindow(date, start, end string) bool {
	return date != "" && date >= start && date <= end
}

func dateInPolicyWindow(policy *CompiledVisibilityPolicy, date, start, end string) bool {
	if !dateInClosedWindow(date, start, end) {
		return false
	}
	if policy != nil && policy.HasEffectiveRange() && !policy.AllowsCivilDate(date) {
		return false
	}
	return true
}

func isoTimestampDatePrefix(ts string) string {
	if len(ts) >= 10 {
		return ts[:10]
	}
	return ""
}

func assembleCPAPacketTx(
	ctx context.Context,
	tx household.Reader,
	req CPAPacketRequest,
	policy *CompiledVisibilityPolicy,
) (CPAPacket, error) {
	taxYear, err := req.EffectiveTaxYear()
	if err != nil {
		return CPAPacket{}, err
	}
	if policy.HasTaxYearFilter() && !policy.AllowsTaxYear(taxYear) {
		return CPAPacket{}, contractjson.At("taxYear", fmt.Errorf("taxYear %d is not permitted by visibilityPolicy taxYears", taxYear))
	}
	if policy.HasEffectiveRange() && !policy.AllowsCivilDate(req.AsOf) {
		return CPAPacket{}, contractjson.At("asOf", fmt.Errorf("asOf %q is outside visibilityPolicy effectiveRange", req.AsOf))
	}
	scopeMeta, err := NewScopeProjectionMetaForPolicy(policy)
	if err != nil {
		return CPAPacket{}, err
	}

	windowStart := fmt.Sprintf("%04d-01-01", taxYear)
	yearEnd := fmt.Sprintf("%04d-12-31", taxYear)
	windowEnd := req.AsOf
	if windowEnd > yearEnd {
		windowEnd = yearEnd
	}
	endOfWindowDay, err := endOfCivilUTCDay(windowEnd)
	if err != nil {
		return CPAPacket{}, err
	}
	endOfAsOfDay, err := endOfCivilUTCDay(req.AsOf)
	if err != nil {
		return CPAPacket{}, err
	}
	sq := storage.AsOfQuery{EffectiveDate: windowEnd}

	packet := CPAPacket{
		SchemaVersion:        CPAPacketSchemaVersion,
		AsOf:                 req.AsOf,
		TaxYear:              taxYear,
		WindowStart:          windowStart,
		WindowEnd:            windowEnd,
		ScopeMeta:            scopeMeta,
		NonFabricationNotice: CPANonFabricationNotice,
		RealizedLots: CPARealizedLotsSection{
			Annotation: CPARealizedLotsAnnotation,
			Lots:       []CPARealizedLotRow{},
		},
		DividendsAndInterest: CPADividendsAndInterestSection{
			Dividends: []CPADividendRow{},
			Interest:  []CPAInterestRow{},
		},
		TaxAdvantagedFlows: CPATaxAdvantagedFlowsSection{
			VerificationNotice:   CPATaxAdvantagedVerificationNotice,
			RothConversions:      []CPARothConversionFlow{},
			Plan529Accounts:      []CPA529AccountSummary{},
			Plan529Deposits:      []CPA529DepositFlow{},
			Plan401kRothAccounts: []CPA401kRothSummary{},
			EvidenceRecords:      []CPADecisionEvidence{},
		},
		HSAShoebox: CPAHSAShoeboxSection{
			Receipts: []CPAHSAReceiptRow{},
		},
		EquityComp: CPAEquityCompSection{
			VestingTranches: []CPAEquityVestRow{},
			ESPPPurchases:   []CPAESPPPurchaseRow{},
		},
		RealEstate: CPARealEstateSection{
			Properties: []CPARealEstatePropertyRow{},
		},
		PaycheckAndTax: CPAPaycheckAndTaxSection{
			PaycheckActuals: []CPAPaycheckActualRecord{},
			TaxDecisions:    []CPADecisionEvidence{},
		},
		Documents:     []ProjectedDocumentRef{},
		MissingInputs: []string{},
	}

	hasAssetFilter := policy.HasAssetRefFilter()

	// Track AssetRefs visible under policy so RedactDocumentRefWithPolicy strips
	// any LinkedRefs pointing to redacted entities, accounts, policies, or POAs.
	visibleRefs := make(map[AssetRef]struct{})

	// Entities visible under policy.
	if policy.AllowsGraphNodeKind(GraphNodeEntity) && policy.AllowsDomain("household-entity") {
		entities, err := loadHouseholdEntitiesAsOf(ctx, tx, windowEnd)
		if err != nil {
			return CPAPacket{}, err
		}
		for ref := range entities {
			if hasAssetFilter && !policy.AllowsAssetRef(ref) {
				continue
			}
			visibleRefs[ref] = struct{}{}
		}
	}
	// Register policy-permitted OtherAsset refs so linked tax/trust documents retain
	// valid LinkedRefs without ever exposing CustodyNote.
	if policy.AllowsGraphNodeKind(GraphNodeOtherAsset) && policy.AllowsDomain("other-asset") {
		otherAssets, err := loadOtherAssetsAsOf(ctx, tx, windowEnd)
		if err != nil {
			return CPAPacket{}, err
		}
		for _, oa := range otherAssets {
			if !policy.AllowsOtherAsset(oa.Kind) {
				continue
			}
			ref, refErr := FormatAssetRef(AssetRefOther, oa.ID)
			if refErr != nil {
				continue
			}
			if hasAssetFilter && !policy.AllowsAssetRef(ref) {
				continue
			}
			visibleRefs[ref] = struct{}{}
		}
	}

	// (a), (b), (c-accounts): Investment accounts, realized brokerage sells,
	// dividends, interest, 529 metadata, 401(k) designated Roth, and
	// tax-advantaged investment flows.
	allowBrokerage := policyAllowsCPABrokerage(policy)
	allowRealizedLots := policyAllowsCPARealizedLots(policy)
	allowAccountTaxBasis := policy.AllowsFieldGroup(VisibilityFieldAccountTaxBasis)
	accountsByID := make(map[string]InvestmentAccount)
	allAccountKindByID := make(map[string]string)
	if allowBrokerage {
		var (
			shortTermCents     int64
			longTermCents      int64
			unknownTermCents   int64
			hasUnknownTermLots bool
			netProceedsCents   int64
			allocBasisCents    int64
			realizedGainCents  int64

			qualDivCents    int64
			ordDivCents     int64
			unkDivCents     int64
			totalDivCents   int64
			totalIntCents   int64
			rothConvCents   int64
			deposit529Cents int64
			seenTrades      = make(map[string]struct{})
			seenDividends   = make(map[string]struct{})
			seenInterest    = make(map[string]struct{})
		)

		err = scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			history, err := readValuations(tx, current.Account.ID)
			if err != nil {
				return err
			}

			acctAsOf := current.Account
			hasAsOfSnap := false
			if snap, ok := valuationAsOf(history, windowEnd); ok {
				acctAsOf = snap.Account
				hasAsOfSnap = true
			} else if current.Account.AsOf == "" && !current.Account.Archived {
				hasAsOfSnap = true
			}
			// Record every account's true kind before asset-ref filtering so
			// internal 529-to-529 transfers are never misclassified as external
			// deposits when the source account is hidden by policy.
			allAccountKindByID[current.Account.ID] = acctAsOf.Kind

			acctRef, refErr := FormatAssetRef(AssetRefAccount, current.Account.ID)
			if hasAssetFilter && (refErr != nil || !policy.AllowsAssetRef(acctRef)) {
				return nil
			}
			accountsByID[current.Account.ID] = acctAsOf
			if hasAsOfSnap || (current.Account.AsOf != "" && current.Account.AsOf <= req.AsOf) {
				if refErr == nil {
					visibleRefs[acctRef] = struct{}{}
				}
			}

			// Collect brokerage executions, dividends, and interest strictly within
			// [windowStart, windowEnd] (and effectiveRange when active) across all
			// retained revisions of visible accounts.
			for _, d := range history {
				if allowRealizedLots && d.Execution != nil && d.Execution.Trade.Side == "sell" {
					tr := d.Execution.Trade
					if !dateInPolicyWindow(policy, tr.Date, windowStart, windowEnd) {
						continue
					}
					dedupeKey := current.Account.ID + "\x00" + tr.ID
					if _, dup := seenTrades[dedupeKey]; dup {
						continue
					}
					seenTrades[dedupeKey] = struct{}{}

					term := d.Execution.Term
					if term == "" {
						switch {
						case d.Execution.AcquisitionType == BrokerageInherited:
							term = "long"
						case d.Execution.HoldingPeriodStart != "":
							term = specialist.HoldingTerm(d.Execution.HoldingPeriodStart, tr.Date)
						case d.Execution.Acquired != "":
							term = specialist.HoldingTerm(d.Execution.Acquired, tr.Date)
						default:
							term = "unknown"
						}
					}
					acqType := d.Execution.AcquisitionType
					if acqType == "" && d.Execution.Acquired != "" {
						acqType = BrokeragePurchase
					}

					row := CPARealizedLotRow{
						AccountID:       d.Account.ID,
						AccountName:     d.Account.Name,
						Institution:     d.Account.Institution,
						TradeID:         tr.ID,
						TradeDate:       tr.Date,
						Symbol:          tr.Symbol,
						LotID:           tr.LotID,
						Shares:          tr.Quantity(),
						Acquired:        d.Execution.Acquired,
						AcquisitionType: acqType,
						Term:            term,
						NetProceeds:     d.Execution.CashChange,
						AllocatedBasis:  d.Execution.AllocatedBasis,
						RealizedGain:    d.Execution.RealizedGain,
						Annotation:      CPARealizedLotsAnnotation,
					}
					packet.RealizedLots.Lots = append(packet.RealizedLots.Lots, row)

					netProceedsCents, err = checkedAdd64(netProceedsCents, row.NetProceeds.Cents())
					if err != nil {
						return err
					}
					allocBasisCents, err = checkedAdd64(allocBasisCents, row.AllocatedBasis.Cents())
					if err != nil {
						return err
					}
					realizedGainCents, err = checkedAdd64(realizedGainCents, row.RealizedGain.Cents())
					if err != nil {
						return err
					}
					switch term {
					case "short":
						shortTermCents, err = checkedAdd64(shortTermCents, row.RealizedGain.Cents())
					case "long":
						longTermCents, err = checkedAdd64(longTermCents, row.RealizedGain.Cents())
					default:
						hasUnknownTermLots = true
						unknownTermCents, err = checkedAdd64(unknownTermCents, row.RealizedGain.Cents())
					}
					if err != nil {
						return err
					}
				}

				if d.Dividend != nil {
					div := d.Dividend.Dividend
					if !dateInPolicyWindow(policy, div.Date, windowStart, windowEnd) {
						continue
					}
					dedupeKey := current.Account.ID + "\x00" + div.ID
					if _, dup := seenDividends[dedupeKey]; dup {
						continue
					}
					seenDividends[dedupeKey] = struct{}{}

					char := div.TaxCharacter
					if char == "" {
						char = "unknown"
					}
					var reinvested *USD
					if d.Dividend.ReinvestedBasis.Cents() > 0 {
						v := d.Dividend.ReinvestedBasis
						reinvested = &v
					}
					packet.DividendsAndInterest.Dividends = append(packet.DividendsAndInterest.Dividends, CPADividendRow{
						AccountID:       d.Account.ID,
						AccountName:     d.Account.Name,
						Institution:     d.Account.Institution,
						PaymentID:       div.ID,
						Date:            div.Date,
						Symbol:          div.Symbol,
						TaxCharacter:    char,
						Amount:          div.Amount,
						ReinvestedBasis: reinvested,
					})
					totalDivCents, err = checkedAdd64(totalDivCents, div.Amount.Cents())
					if err != nil {
						return err
					}
					switch char {
					case "qualified":
						qualDivCents, err = checkedAdd64(qualDivCents, div.Amount.Cents())
					case "ordinary":
						ordDivCents, err = checkedAdd64(ordDivCents, div.Amount.Cents())
					default:
						unkDivCents, err = checkedAdd64(unkDivCents, div.Amount.Cents())
					}
					if err != nil {
						return err
					}
				}

				if d.Interest != nil {
					intr := d.Interest.Interest
					if !dateInPolicyWindow(policy, intr.Date, windowStart, windowEnd) {
						continue
					}
					dedupeKey := current.Account.ID + "\x00" + intr.ID
					if _, dup := seenInterest[dedupeKey]; dup {
						continue
					}
					seenInterest[dedupeKey] = struct{}{}

					packet.DividendsAndInterest.Interest = append(packet.DividendsAndInterest.Interest, CPAInterestRow{
						AccountID:   d.Account.ID,
						AccountName: d.Account.Name,
						Institution: d.Account.Institution,
						CreditID:    intr.ID,
						Date:        intr.Date,
						Amount:      intr.Amount,
					})
					totalIntCents, err = checkedAdd64(totalIntCents, intr.Amount.Cents())
					if err != nil {
						return err
					}
				}
			}

			// 529 and 401(k) designated Roth account metadata as of windowEnd.
			// Account tax basis fields are gated independently on
			// VisibilityFieldAccountTaxBasis so denying basis preserves visible
			// balances without publishing contribution/Roth basis figures.
			if hasAsOfSnap && !acctAsOf.Archived {
				switch acctAsOf.Kind {
				case "529":
					var basis *USD
					if allowAccountTaxBasis && acctAsOf.ContributionBasis != nil {
						v := *acctAsOf.ContributionBasis
						basis = &v
					}
					packet.TaxAdvantagedFlows.Plan529Accounts = append(packet.TaxAdvantagedFlows.Plan529Accounts, CPA529AccountSummary{
						AccountID:         acctAsOf.ID,
						AccountName:       acctAsOf.Name,
						Institution:       acctAsOf.Institution,
						Owners:            nonNilStrings(acctAsOf.Owners),
						Beneficiary:       acctAsOf.Beneficiary,
						OpenedOn:          acctAsOf.OpenedOn,
						AsOf:              acctAsOf.AsOf,
						Balance:           acctAsOf.Balance,
						ContributionBasis: basis,
					})
				case "401k":
					var rothBal, rothBasis *USD
					if acctAsOf.DesignatedRothBalance != nil {
						v := *acctAsOf.DesignatedRothBalance
						rothBal = &v
					}
					if allowAccountTaxBasis && acctAsOf.DesignatedRothBasis != nil {
						v := *acctAsOf.DesignatedRothBasis
						rothBasis = &v
					}
					if rothBal != nil || rothBasis != nil {
						packet.TaxAdvantagedFlows.Plan401kRothAccounts = append(packet.TaxAdvantagedFlows.Plan401kRothAccounts, CPA401kRothSummary{
							AccountID:             acctAsOf.ID,
							AccountName:           acctAsOf.Name,
							Institution:           acctAsOf.Institution,
							Employer:              acctAsOf.Employer,
							Owners:                nonNilStrings(acctAsOf.Owners),
							AsOf:                  acctAsOf.AsOf,
							Balance:               acctAsOf.Balance,
							DesignatedRothBalance: rothBal,
							DesignatedRothBasis:   rothBasis,
						})
					}
				}
			}
			return nil
		})
		if err != nil {
			return CPAPacket{}, err
		}

		// Sort realized lots, dividends, interest, 529 & 401(k) accounts.
		slices.SortFunc(packet.RealizedLots.Lots, func(a, b CPARealizedLotRow) int {
			return cmp.Or(
				cmp.Compare(a.TradeDate, b.TradeDate),
				cmp.Compare(a.Symbol, b.Symbol),
				cmp.Compare(a.AccountID, b.AccountID),
				cmp.Compare(a.TradeID, b.TradeID),
				cmp.Compare(a.LotID, b.LotID),
			)
		})
		packet.RealizedLots.ShortTermNetGain = USDFromCents(shortTermCents)
		packet.RealizedLots.LongTermNetGain = USDFromCents(longTermCents)
		if hasUnknownTermLots {
			u := USDFromCents(unknownTermCents)
			packet.RealizedLots.UnknownTermNetGain = &u
		}
		packet.RealizedLots.TotalNetProceeds = USDFromCents(netProceedsCents)
		packet.RealizedLots.TotalAllocatedBasis = USDFromCents(allocBasisCents)
		packet.RealizedLots.TotalNetRealizedGain = USDFromCents(realizedGainCents)

		slices.SortFunc(packet.DividendsAndInterest.Dividends, func(a, b CPADividendRow) int {
			return cmp.Or(
				cmp.Compare(a.Date, b.Date),
				cmp.Compare(a.Symbol, b.Symbol),
				cmp.Compare(a.AccountID, b.AccountID),
				cmp.Compare(a.PaymentID, b.PaymentID),
			)
		})
		packet.DividendsAndInterest.QualifiedDividends = USDFromCents(qualDivCents)
		packet.DividendsAndInterest.OrdinaryDividends = USDFromCents(ordDivCents)
		packet.DividendsAndInterest.UnknownDividends = USDFromCents(unkDivCents)
		packet.DividendsAndInterest.TotalDividends = USDFromCents(totalDivCents)

		slices.SortFunc(packet.DividendsAndInterest.Interest, func(a, b CPAInterestRow) int {
			return cmp.Or(
				cmp.Compare(a.Date, b.Date),
				cmp.Compare(a.AccountID, b.AccountID),
				cmp.Compare(a.CreditID, b.CreditID),
			)
		})
		packet.DividendsAndInterest.TotalInterest = USDFromCents(totalIntCents)

		slices.SortFunc(packet.TaxAdvantagedFlows.Plan529Accounts, func(a, b CPA529AccountSummary) int {
			return cmp.Compare(a.AccountID, b.AccountID)
		})
		slices.SortFunc(packet.TaxAdvantagedFlows.Plan401kRothAccounts, func(a, b CPA401kRothSummary) int {
			return cmp.Compare(a.AccountID, b.AccountID)
		})

		// Scan tax-advantaged InvestmentFlows (Roth conversions and 529 deposits).
		flowRows, err := storage.Scan(tx, "investflow")
		if err != nil {
			return CPAPacket{}, err
		}
		for _, row := range flowRows {
			if err := ctx.Err(); err != nil {
				return CPAPacket{}, err
			}
			var stored investmentFlowRecord
			if err := json.Unmarshal(row.Value, &stored); err != nil {
				return CPAPacket{}, err
			}
			var f InvestmentFlow
			if err := json.Unmarshal([]byte(stored.Document), &f); err != nil {
				return CPAPacket{}, err
			}
			if !dateInPolicyWindow(policy, f.Date, windowStart, windowEnd) {
				continue
			}
			fromAcct, hasFrom := accountsByID[f.FromAccount]
			toAcct, hasTo := accountsByID[f.ToAccount]
			if hasFrom && hasTo && isRothConversionSourceKind(fromAcct.Kind) && toAcct.Kind == "roth-ira" {
				packet.TaxAdvantagedFlows.RothConversions = append(packet.TaxAdvantagedFlows.RothConversions, CPARothConversionFlow{
					FlowID:           f.ID,
					Date:             f.Date,
					FromAccountID:    fromAcct.ID,
					FromAccountName:  fromAcct.Name,
					FromAccountKind:  fromAcct.Kind,
					ToAccountID:      toAcct.ID,
					ToAccountName:    toAcct.Name,
					Amount:           f.Amount,
					VerificationNote: "Household-recorded Roth conversion flow; verify against Form 1099-R and Form 5498.",
				})
				rothConvCents, err = checkedAdd64(rothConvCents, f.Amount.Cents())
				if err != nil {
					return CPAPacket{}, err
				}
			}
			actualFromKind, hasActualFrom := allAccountKindByID[f.FromAccount]
			if hasTo && toAcct.Kind == "529" && (!hasActualFrom || actualFromKind != "529") {
				fromID := f.FromAccount
				if hasAssetFilter && !hasFrom {
					fromID = ""
				}
				packet.TaxAdvantagedFlows.Plan529Deposits = append(packet.TaxAdvantagedFlows.Plan529Deposits, CPA529DepositFlow{
					FlowID:           f.ID,
					Date:             f.Date,
					FromAccountID:    fromID,
					ToAccountID:      toAcct.ID,
					ToAccountName:    toAcct.Name,
					Amount:           f.Amount,
					VerificationNote: "Household-recorded 529 deposit; verify against custodian contribution statement.",
				})
				deposit529Cents, err = checkedAdd64(deposit529Cents, f.Amount.Cents())
				if err != nil {
					return CPAPacket{}, err
				}
			}
		}
		slices.SortFunc(packet.TaxAdvantagedFlows.RothConversions, func(a, b CPARothConversionFlow) int {
			return cmp.Or(cmp.Compare(a.Date, b.Date), cmp.Compare(a.FlowID, b.FlowID))
		})
		packet.TaxAdvantagedFlows.TotalRothConversions = USDFromCents(rothConvCents)

		slices.SortFunc(packet.TaxAdvantagedFlows.Plan529Deposits, func(a, b CPA529DepositFlow) int {
			return cmp.Or(cmp.Compare(a.Date, b.Date), cmp.Compare(a.FlowID, b.FlowID))
		})
		packet.TaxAdvantagedFlows.Total529Deposits = USDFromCents(deposit529Cents)
	}

	// (d) HSA QME Shoebox Ledger as of windowEnd (IRC §223(d)(2)).
	if policyAllowsCPAHSA(policy) {
		hsaRecs, err := hsaReceiptsAsOfTx(tx, sq, nil, HSAReceiptFilter{})
		if err != nil {
			return CPAPacket{}, err
		}
		var (
			reimbursedCents   int64
			incurredCents     int64
			unreimbursedCents int64
		)
		for _, rec := range hsaRecs {
			r := rec.Receipt
			if r.Archived || r.ServiceDate > windowEnd {
				continue
			}
			if hasAssetFilter {
				hsaAcctRef, refErr := FormatAssetRef(AssetRefAccount, r.HSAAccountID)
				if refErr != nil || !policy.AllowsAssetRef(hsaAcctRef) {
					continue
				}
			}
			if policy.HasTaxYearFilter() {
				if serviceYear, ok := parseCivilDateYear(r.ServiceDate); !ok || !policy.AllowsTaxYear(serviceYear) {
					continue
				}
			}
			if policy.HasEffectiveRange() && !policy.AllowsCivilDate(r.ServiceDate) {
				continue
			}
			reimbAmt := r.ReimbursedAmount
			reimbOn := r.ReimbursedOn
			if reimbOn != "" && reimbOn > windowEnd {
				reimbAmt = USD{}
				reimbOn = ""
			}
			unreimbAmt := USDFromCents(r.Amount.Cents() - reimbAmt.Cents())
			incurredInYear := dateInPolicyWindow(policy, r.ServiceDate, windowStart, windowEnd)
			reimbInYear := dateInPolicyWindow(policy, reimbOn, windowStart, windowEnd)

			if incurredInYear {
				incurredCents, err = checkedAdd64(incurredCents, r.Amount.Cents())
				if err != nil {
					return CPAPacket{}, err
				}
			}
			if reimbInYear {
				reimbursedCents, err = checkedAdd64(reimbursedCents, reimbAmt.Cents())
				if err != nil {
					return CPAPacket{}, err
				}
			}
			unreimbursedCents, err = checkedAdd64(unreimbursedCents, unreimbAmt.Cents())
			if err != nil {
				return CPAPacket{}, err
			}

			packet.HSAShoebox.Receipts = append(packet.HSAShoebox.Receipts, CPAHSAReceiptRow{
				ID:                  r.ID,
				HSAAccountID:        r.HSAAccountID,
				ServiceDate:         r.ServiceDate,
				Provider:            r.Provider,
				Description:         r.Description,
				Amount:              r.Amount,
				ReimbursedAmount:    reimbAmt,
				ReimbursedOn:        reimbOn,
				UnreimbursedAmount:  unreimbAmt,
				IncurredInTaxYear:   incurredInYear,
				ReimbursedInTaxYear: reimbInYear,
			})
		}
		slices.SortFunc(packet.HSAShoebox.Receipts, func(a, b CPAHSAReceiptRow) int {
			return cmp.Or(cmp.Compare(a.ServiceDate, b.ServiceDate), cmp.Compare(a.ID, b.ID))
		})
		packet.HSAShoebox.TaxYearReimbursed = USDFromCents(reimbursedCents)
		packet.HSAShoebox.TaxYearIncurred = USDFromCents(incurredCents)
		packet.HSAShoebox.CumulativeUnreimbursedAsOf = USDFromCents(unreimbursedCents)
	}

	// (e) Equity compensation vesting tranches & ESPP purchases in [windowStart, windowEnd].
	if policyAllowsCPAEquityComp(policy) {
		grants, err := equityGrantsAsOfTx(tx, sq, nil, EquityGrantFilter{})
		if err != nil {
			return CPAPacket{}, err
		}
		for _, rec := range grants {
			g := rec.Grant
			if g.Archived || g.GrantDate > windowEnd {
				continue
			}
			grantRef, refErr := FormatAssetRef(AssetRefGrant, g.ID)
			if hasAssetFilter && (refErr != nil || !policy.AllowsAssetRef(grantRef)) {
				continue
			}
			if refErr == nil {
				visibleRefs[grantRef] = struct{}{}
			}
			switch g.Kind {
			case "rsu", "iso":
				for _, tr := range g.VestingSchedule {
					if !dateInPolicyWindow(policy, tr.VestDate, windowStart, windowEnd) {
						continue
					}
					packet.EquityComp.VestingTranches = append(packet.EquityComp.VestingTranches, CPAEquityVestRow{
						GrantID:     g.ID,
						Kind:        g.Kind,
						Symbol:      g.Symbol,
						Owner:       g.Owner,
						Employer:    g.Employer,
						GrantDate:   g.GrantDate,
						TrancheID:   tr.ID,
						VestDate:    tr.VestDate,
						Shares:      tr.Shares,
						StrikePrice: cloneUnitPricePtr(g.StrikePrice),
					})
				}
			case "espp":
				if dateInPolicyWindow(policy, g.PurchaseDate, windowStart, windowEnd) {
					packet.EquityComp.ESPPPurchases = append(packet.EquityComp.ESPPPurchases, CPAESPPPurchaseRow{
						GrantID:       g.ID,
						Symbol:        g.Symbol,
						Owner:         g.Owner,
						Employer:      g.Employer,
						GrantDate:     g.GrantDate,
						PurchaseDate:  g.PurchaseDate,
						Shares:        g.TotalShares,
						OfferingFMV:   cloneUnitPricePtr(g.OfferingFMV),
						PurchaseFMV:   cloneUnitPricePtr(g.PurchaseFMV),
						PurchasePrice: cloneUnitPricePtr(g.PurchasePrice),
						DiscountBps:   cloneIntPtr(g.DiscountBps),
						Lookback:      cloneBoolPtr(g.Lookback),
					})
				}
			}
		}
		slices.SortFunc(packet.EquityComp.VestingTranches, func(a, b CPAEquityVestRow) int {
			return cmp.Or(
				cmp.Compare(a.VestDate, b.VestDate),
				cmp.Compare(a.Symbol, b.Symbol),
				cmp.Compare(a.GrantID, b.GrantID),
				cmp.Compare(a.TrancheID, b.TrancheID),
			)
		})
		slices.SortFunc(packet.EquityComp.ESPPPurchases, func(a, b CPAESPPPurchaseRow) int {
			return cmp.Or(
				cmp.Compare(a.PurchaseDate, b.PurchaseDate),
				cmp.Compare(a.Symbol, b.Symbol),
				cmp.Compare(a.GrantID, b.GrantID),
			)
		})
	}

	// (f) Real estate IRC §121/§1016 cost basis & YTD property-tax escrow via
	// propertySummaryTx (strictly allowlisted: zero utility/autopay/portalUrl fields).
	// Escrow totals and capital-improvement receipt audit states are computed
	// strictly from policy-permitted disbursements and documents.
	if policyAllowsCPARealEstate(policy) {
		propSummary, err := propertySummaryTx(ctx, tx, PropertySummaryRequest{AsOf: windowEnd}, endOfWindowDay)
		if err != nil {
			return CPAPacket{}, err
		}
		allowEscrow := policyAllowsCPAEscrow(policy)
		escrowByLoan := make(map[string][]budget.EscrowDisbursement)
		if allowEscrow {
			budgetPlan, err := budget.Records(ctx, tx)
			if err != nil {
				return CPAPacket{}, err
			}
			for _, d := range budgetPlan.EscrowDisbursements {
				if d.Category != "property-tax" {
					continue
				}
				if !dateInPolicyWindow(policy, d.Date, windowStart, windowEnd) {
					continue
				}
				escrowByLoan[d.LoanID] = append(escrowByLoan[d.LoanID], d)
			}
		}

		allowCapImpDocs := policy.AllowsDomain("document-ref") &&
			policy.AllowsGraphNodeKind(GraphNodeDocument) &&
			policy.AllowsDocumentKind(DocumentKindCapitalImprovement)
		var eligibleWindowDocs []evaluatedCheckDocument
		if allowCapImpDocs {
			eligibleWindowDocs, err = loadEligibleCheckDocuments(ctx, tx, windowEnd, endOfWindowDay)
			if err != nil {
				return CPAPacket{}, err
			}
		}

		var totalPropTaxEscrowCents int64
		for _, item := range propSummary.Properties {
			if item.Property.PurchaseDate > windowEnd {
				continue
			}
			propRef, refErr := FormatAssetRef(AssetRefProperty, item.Property.ID)
			if hasAssetFilter && (refErr != nil || !policy.AllowsAssetRef(propRef)) {
				continue
			}
			if refErr == nil {
				visibleRefs[propRef] = struct{}{}
			}
			var (
				propTaxCents int64
				propTaxCount int
			)
			if allowEscrow {
				for _, m := range item.Mortgages {
					if m.Date > windowEnd {
						continue
					}
					for _, d := range escrowByLoan[m.LoanID] {
						propTaxCents, err = checkedAdd64(propTaxCents, d.Cents)
						if err != nil {
							return CPAPacket{}, err
						}
						propTaxCount++
					}
				}
			}
			totalPropTaxEscrowCents, err = checkedAdd64(totalPropTaxEscrowCents, propTaxCents)
			if err != nil {
				return CPAPacket{}, err
			}

			capDocIDs := make([]string, 0)
			var (
				hasCurrentCapDoc    bool
				hasUnverifiedCapDoc bool
			)
			if allowCapImpDocs && refErr == nil {
				for _, entry := range eligibleWindowDocs {
					if entry.doc.Kind != DocumentKindCapitalImprovement || !slices.Contains(entry.doc.LinkedRefs, propRef) {
						continue
					}
					docRef, dErr := entry.doc.Ref()
					if dErr != nil || !policyAllowsDocumentCandidate(policy, entry.doc, docRef) {
						continue
					}
					capDocIDs = append(capDocIDs, entry.doc.ID)
					switch classifyEvaluatedDocStatus(entry) {
					case string(CheckDocumentStatusCurrent):
						hasCurrentCapDoc = true
					case string(CheckDocumentStatusUnverified):
						hasUnverifiedCapDoc = true
					}
				}
			}
			slices.Sort(capDocIDs)

			needsReceipts := item.CostBasis.CapitalImprovementsUSD.Cents() > 0 ||
				(item.CostBasis.CostBasisAdjustmentUSD != nil && item.CostBasis.CostBasisAdjustmentUSD.Cents() != 0)
			var basisAuditStatus PropertyBasisAuditStatus
			switch {
			case needsReceipts && !hasCurrentCapDoc && !hasUnverifiedCapDoc:
				basisAuditStatus = PropertyBasisAuditMissingReceipts
			case hasUnverifiedCapDoc:
				basisAuditStatus = PropertyBasisAuditUnverifiedReceipts
			default:
				basisAuditStatus = PropertyBasisAuditDocumented
			}

			var adjPtr *USD
			if item.CostBasis.CostBasisAdjustmentUSD != nil {
				v := *item.CostBasis.CostBasisAdjustmentUSD
				adjPtr = &v
			}
			packet.RealEstate.Properties = append(packet.RealEstate.Properties, CPARealEstatePropertyRow{
				PropertyID:               item.Property.ID,
				Name:                     item.Property.Name,
				Kind:                     item.Property.Kind,
				Owner:                    item.Property.Owner,
				PurchaseDate:             item.Property.PurchaseDate,
				PurchasePriceUSD:         item.CostBasis.PurchasePriceUSD,
				ClosingCostsUSD:          item.CostBasis.ClosingCostsUSD,
				CapitalImprovementsUSD:   item.CostBasis.CapitalImprovementsUSD,
				CostBasisAdjustmentUSD:   adjPtr,
				AdjustedBasisUSD:         item.CostBasis.AdjustedBasisUSD,
				BasisAuditStatus:         basisAuditStatus,
				CapitalImprovementDocIDs: capDocIDs,
				PropertyTaxEscrowYTD:     USDFromCents(propTaxCents),
				PropertyTaxEscrowCount:   propTaxCount,
			})

			switch basisAuditStatus {
			case PropertyBasisAuditMissingReceipts:
				packet.MissingInputs = append(packet.MissingInputs, fmt.Sprintf("property:%s:capital_improvement_receipts", item.Property.ID))
			case PropertyBasisAuditUnverifiedReceipts:
				packet.MissingInputs = append(packet.MissingInputs, fmt.Sprintf("property:%s:unverified_improvement_receipts", item.Property.ID))
			}
		}
		slices.SortFunc(packet.RealEstate.Properties, func(a, b CPARealEstatePropertyRow) int {
			return cmp.Compare(a.PropertyID, b.PropertyID)
		})
		packet.RealEstate.TotalPropertyTaxEscrowYTD = USDFromCents(totalPropTaxEscrowCents)
	}

	// (c-evidence) & (g-decisions): Policy-permitted tax & retirement
	// DecisionRecords (paycheck_actuals + verified Form 1099-R/5498/charity
	// evidence). Rationale is emitted only when VisibilityFieldDecisionRationale
	// is permitted.
	if policy.AllowsAuditDomain("decision-record") {
		decisions, err := listDecisionRecordsAsOfTx(tx, windowEnd)
		if err != nil {
			return CPAPacket{}, err
		}
		includeRationale := policy.AllowsFieldGroup(VisibilityFieldDecisionRationale)
		for _, env := range decisions {
			rec := env.Payload
			if !policy.AllowsDecisionRecord(rec.Category) {
				continue
			}
			// For CPA organizer, focus on tax and retirement records.
			if rec.Category != DecisionCategoryTax && rec.Category != DecisionCategoryRetirement {
				continue
			}
			if policy.HasEffectiveRange() && !policy.AllowsCivilDate(env.EffectiveAt) {
				continue
			}
			if !decisionRecordAllowedByAssetRefs(env, policy) {
				continue
			}

			rationale := ""
			if includeRationale {
				rationale = rec.Rationale
			}

			if rec.VerificationRule != nil && rec.VerificationRule.Kind == DecisionVerificationRulePaycheckActuals {
				rule := rec.VerificationRule
				overlapsWindow := rule.WindowStart <= windowEnd && rule.WindowEnd >= windowStart
				if !overlapsWindow && !dateInClosedWindow(env.EffectiveAt, windowStart, windowEnd) {
					continue
				}
				packet.PaycheckAndTax.PaycheckActuals = append(packet.PaycheckAndTax.PaycheckActuals, CPAPaycheckActualRecord{
					ID:             rec.ID,
					Title:          rec.Title,
					Category:       rec.Category,
					Status:         rec.Status,
					EffectiveAt:    env.EffectiveAt,
					ReceiptID:      rec.ReceiptID,
					Summary:        rec.Summary,
					Rationale:      rationale,
					EarnerID:       rule.EarnerID,
					Metric:         rule.Metric,
					ExpectedAmount: rule.ExpectedAmount,
					WindowStart:    rule.WindowStart,
					WindowEnd:      rule.WindowEnd,
					VerifiedAt:     rec.VerifiedAt,
				})
				continue
			}

			inYear := dateInClosedWindow(env.EffectiveAt, windowStart, windowEnd) ||
				dateInClosedWindow(isoTimestampDatePrefix(rec.VerifiedAt), windowStart, windowEnd) ||
				dateInClosedWindow(isoTimestampDatePrefix(rec.DecidedAt), windowStart, windowEnd)
			if !inYear {
				continue
			}

			evidence := CPADecisionEvidence{
				ID:               rec.ID,
				Title:            rec.Title,
				Category:         rec.Category,
				Status:           rec.Status,
				EffectiveAt:      env.EffectiveAt,
				ReceiptID:        rec.ReceiptID,
				Summary:          rec.Summary,
				Rationale:        rationale,
				DecidedAt:        rec.DecidedAt,
				VerifiedAt:       rec.VerifiedAt,
				VerificationNote: "Household-recorded tax/retirement decision; verify against Form 1099-R, Form 5498, or charity receipt. Untagged QCDs are not fabricated.",
			}
			packet.PaycheckAndTax.TaxDecisions = append(packet.PaycheckAndTax.TaxDecisions, evidence)
			if (rec.Status == DecisionStatusExecuted || rec.Status == DecisionStatusVerified) && rec.ReceiptID != "" {
				packet.TaxAdvantagedFlows.EvidenceRecords = append(packet.TaxAdvantagedFlows.EvidenceRecords, evidence)
			}
		}

		slices.SortFunc(packet.PaycheckAndTax.PaycheckActuals, func(a, b CPAPaycheckActualRecord) int {
			return cmp.Or(cmp.Compare(a.WindowStart, b.WindowStart), cmp.Compare(a.EffectiveAt, b.EffectiveAt), cmp.Compare(a.ID, b.ID))
		})
		slices.SortFunc(packet.PaycheckAndTax.TaxDecisions, func(a, b CPADecisionEvidence) int {
			return cmp.Or(cmp.Compare(a.EffectiveAt, b.EffectiveAt), cmp.Compare(a.ID, b.ID))
		})
		slices.SortFunc(packet.TaxAdvantagedFlows.EvidenceRecords, func(a, b CPADecisionEvidence) int {
			return cmp.Or(cmp.Compare(a.EffectiveAt, b.EffectiveAt), cmp.Compare(a.ID, b.ID))
		})
	}

	// (g-documents): RedactDocumentRefWithPolicy-filtered DocumentRefs (under
	// ViewScopeCPA: 1040, w2, paystub, capital_improvement, statement, trust,
	// deed, k1, 1099, estimated_tax_receipt; URI emitted only when
	// VisibilityFieldDocumentURI is allowed).
	var (
		hasW2Doc   bool
		has1040Doc bool
	)
	if policy.AllowsGraphNodeKind(GraphNodeDocument) && policy.AllowsDomain("document-ref") {
		eligibleDocs, err := loadEligibleCheckDocuments(ctx, tx, req.AsOf, endOfAsOfDay)
		if err != nil {
			return CPAPacket{}, err
		}
		// Register permitted docs in visibleRefs first so doc->doc links survive.
		candidateDocs := make([]DocumentRef, 0, len(eligibleDocs))
		for _, entry := range eligibleDocs {
			doc := entry.doc
			if !entry.verified {
				doc.VerifiedAt = ""
			}
			docRef, refErr := doc.Ref()
			if refErr != nil {
				continue
			}
			if !policyAllowsDocumentCandidate(policy, doc, docRef) {
				continue
			}
			if !cpaDocumentRelevantForTaxYear(doc, taxYear, windowStart, windowEnd, req.AsOf) {
				continue
			}
			candidateDocs = append(candidateDocs, doc)
			if !policy.HasAllowAssetRefs() || policy.IsAssetRefExplicitlyAllowed(docRef) {
				visibleRefs[docRef] = struct{}{}
			}
		}
		for _, doc := range candidateDocs {
			projected, ok := RedactDocumentRefWithPolicy(doc, policy, visibleRefs)
			if !ok {
				continue
			}
			if projected.Kind == DocumentKindW2 {
				hasW2Doc = true
			}
			if projected.Kind == DocumentKind1040 {
				has1040Doc = true
			}
			packet.Documents = append(packet.Documents, projected)
		}
		slices.SortFunc(packet.Documents, func(a, b ProjectedDocumentRef) int {
			return cmp.Or(
				cmp.Compare(string(a.Kind), string(b.Kind)),
				cmp.Compare(a.EffectiveDate, b.EffectiveDate),
				cmp.Compare(a.ID, b.ID),
			)
		})
	}

	// (g-tax-year-position): Embed URI-free, policy-redacted TaxYearPositionProjection
	// only when the policy permits all domains, kinds, and windows contributing
	// to the unified tax-year projection (omitting it fail-closed when any
	// contributing slice is denied or narrowed by asset refs/effectiveRange/taxYears).
	if policyAllowsCPATaxYearPosition(policy) {
		hasTaxData, err := hasTaxYearBriefDataTx(ctx, tx, taxYear, req.AsOf)
		if err != nil {
			return CPAPacket{}, err
		}
		if hasTaxData {
			proj, err := projectTaxYearPositionTx(ctx, tx, taxYear, req.AsOf)
			if err != nil {
				return CPAPacket{}, err
			}
			for _, pb := range proj.PrivateBusinesses.Assets {
				if policy.AllowsOtherAsset(OtherAssetPrivateBusiness) {
					visibleRefs[pb.AssetRef] = struct{}{}
				}
			}
			proj.Documents = redactTaxYearDocumentSummariesWithPolicy(proj.Documents, policy, visibleRefs)
			packet.TaxYearPosition = &proj
		}
	}

	// (h) Explicit MissingInputs (never fabricating $0.00 taxable income).
	if policy.AllowsDomain("document-ref") && policy.AllowsGraphNodeKind(GraphNodeDocument) && policy.AllowsDocumentKind(DocumentKindW2) && !hasW2Doc {
		packet.MissingInputs = append(packet.MissingInputs, "document:w2")
	}
	if policy.AllowsDomain("document-ref") && policy.AllowsGraphNodeKind(GraphNodeDocument) && policy.AllowsDocumentKind(DocumentKind1040) && !has1040Doc {
		packet.MissingInputs = append(packet.MissingInputs, "document:1040")
	}
	if allowRealizedLots && len(packet.RealizedLots.Lots) == 0 {
		packet.MissingInputs = append(packet.MissingInputs, "brokerage:realized_trades")
	}
	slices.Sort(packet.MissingInputs)
	packet.MissingInputs = slices.Compact(packet.MissingInputs)
	packet.Complete = len(packet.MissingInputs) == 0

	// Compute deterministic SHA-256 digest strictly over post-redaction content
	// (preserving the zero-existence-oracle invariant).
	digest, err := computeCPAPacketDigest(packet)
	if err != nil {
		return CPAPacket{}, err
	}
	packet.PacketDigest = digest
	return packet, nil
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	return slices.Clone(in)
}

func cpaDocumentRelevantForTaxYear(doc DocumentRef, taxYear int, windowStart, windowEnd, asOf string) bool {
	if doc.EffectiveDate > asOf {
		return false
	}
	if doc.TaxYear != 0 {
		return doc.TaxYear == taxYear
	}
	switch doc.Kind {
	case DocumentKindCapitalImprovement, DocumentKindTrust, DocumentKindDeed:
		return doc.EffectiveDate <= windowEnd
	default:
		return dateInClosedWindow(doc.EffectiveDate, windowStart, windowEnd)
	}
}

func computeCPAPacketDigest(packet CPAPacket) (string, error) {
	packet.PacketDigest = ""
	raw, err := json.Marshal(packet)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func redactTaxYearDocumentSummariesWithPolicy(
	docs []TaxYearDocumentSummary,
	policy *CompiledVisibilityPolicy,
	visibleRefs map[AssetRef]struct{},
) []TaxYearDocumentSummary {
	out := make([]TaxYearDocumentSummary, 0, len(docs))
	if policy == nil || !policy.AllowsDomain("document-ref") || !policy.AllowsGraphNodeKind(GraphNodeDocument) {
		return out
	}
	for _, doc := range docs {
		if !policy.AllowsDocumentKind(doc.Kind) {
			continue
		}
		docRef, refErr := FormatAssetRef(AssetRefDoc, doc.ID)
		if refErr == nil && policy.IsDocumentRefExplicitlyDenied(docRef) {
			continue
		}
		if policy.HasTaxYearFilter() {
			if isTaxSpecificDocumentKind(doc.Kind) {
				if doc.TaxYear <= 0 || !policy.AllowsTaxYear(doc.TaxYear) {
					continue
				}
			} else if doc.TaxYear > 0 && !policy.AllowsTaxYear(doc.TaxYear) {
				continue
			}
		}
		if policy.HasEffectiveRange() && !policy.AllowsCivilDate(doc.EffectiveDate) {
			continue
		}
		filteredRefs := filterVisibleAssetRefsForPolicy(doc.LinkedRefs, policy, visibleRefs)
		if policy.HasAllowAssetRefs() {
			explicitlyAllowed := refErr == nil && policy.IsAssetRefExplicitlyAllowed(docRef)
			if !explicitlyAllowed && len(filteredRefs) == 0 {
				continue
			}
		}
		doc.LinkedRefs = filteredRefs
		out = append(out, doc)
	}
	return out
}
