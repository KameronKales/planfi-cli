package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// ContinuityPacketSchemaVersion is the current schemaVersion for ContinuityPacket.
const ContinuityPacketSchemaVersion = 1

// ContinuityEmployerPortabilityWarning is the canonical continuity binder
// portability warning attached to employer-sponsored insurance policies.
const ContinuityEmployerPortabilityWarning = "Employer-sponsored group policy: coverage typically lapses upon job change or separation; verify portability or conversion deadlines immediately."

// ContinuityPacketRequest configures a read-only single-snapshot Continuity
// ("Hit-by-a-Bus") binder build as of civil date AsOf under an optional
// ViewScope or composable VisibilityPolicy (mutually exclusive; defaulting to
// ViewScopeExecutor when both are omitted).
type ContinuityPacketRequest struct {
	AsOf                   string            `json:"asOf"`
	ViewScope              ViewScope         `json:"viewScope,omitempty"`
	VisibilityPolicy       *VisibilityPolicy `json:"visibilityPolicy,omitempty"`
	RealEstateMarketValues map[string]USD    `json:"realEstateMarketValues,omitempty"`
}

// UnmarshalJSON strictly decodes a ContinuityPacketRequest JSON object,
// rejecting unknown fields, duplicate keys (including inside
// realEstateMarketValues), missing required asOf, explicit null values,
// blank/invalid viewScope values, and simultaneous viewScope + visibilityPolicy
// with RFC 6901 JSON Pointer errors.
func (r *ContinuityPacketRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                   string            `json:"asOf"`
		ViewScope              *ViewScope        `json:"viewScope,omitempty"`
		VisibilityPolicy       *VisibilityPolicy `json:"visibilityPolicy,omitempty"`
		RealEstateMarketValues json.RawMessage   `json:"realEstateMarketValues,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	marketValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	var scope ViewScope
	if wire.ViewScope != nil {
		scope = *wire.ViewScope
	}
	decoded := ContinuityPacketRequest{
		AsOf:                   wire.AsOf,
		ViewScope:              scope,
		VisibilityPolicy:       wire.VisibilityPolicy,
		RealEstateMarketValues: marketValues,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// EffectiveViewScope returns r.ViewScope, defaulting an omitted scope ("") to
// ViewScopeExecutor.
func (r ContinuityPacketRequest) EffectiveViewScope() ViewScope {
	if r.ViewScope == "" {
		return ViewScopeExecutor
	}
	return r.ViewScope
}

// Validate checks all ContinuityPacketRequest invariants without mutating r.
func (r ContinuityPacketRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a defensive copy with cloned maps and
// pointers.
func (r ContinuityPacketRequest) Canonical() (ContinuityPacketRequest, error) {
	if err := validateInsurancePolicyCivilDate("asOf", r.AsOf); err != nil {
		return ContinuityPacketRequest{}, contractjson.At("asOf", err)
	}
	policy, err := ResolveRequestVisibilityPolicy(r.ViewScope, r.VisibilityPolicy, ViewScopeExecutor)
	if err != nil {
		return ContinuityPacketRequest{}, err
	}
	if policy.HasEffectiveRange() && !policy.AllowsCivilDate(r.AsOf) {
		return ContinuityPacketRequest{}, contractjson.At("asOf", fmt.Errorf("asOf %q is outside visibilityPolicy effectiveRange", r.AsOf))
	}
	marketValues, err := validateRiskSlugUSDMap("realEstateMarketValues", r.RealEstateMarketValues)
	if err != nil {
		return ContinuityPacketRequest{}, err
	}
	return ContinuityPacketRequest{
		AsOf:                   r.AsOf,
		ViewScope:              r.ViewScope,
		VisibilityPolicy:       cloneVisibilityPolicyPtr(r.VisibilityPolicy),
		RealEstateMarketValues: marketValues,
	}, nil
}

// ContinuityPacketCompleteness reports whether all visible valued inputs in
// the ContinuityPacket are complete as of AsOf. MissingInputs contains only
// genuine missing inputs for domains visible under the effective ViewScope.
type ContinuityPacketCompleteness struct {
	Complete      bool     `json:"complete"`
	MissingInputs []string `json:"missingInputs"`
}

func (c *ContinuityPacketCompleteness) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Complete      bool            `json:"complete"`
		MissingInputs json.RawMessage `json:"missingInputs"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	missingInputs, err := decodeStrictStringSlice(wire.MissingInputs)
	if err != nil {
		return contractjson.At("missingInputs", err)
	}
	if missingInputs == nil {
		missingInputs = []string{}
	}
	*c = ContinuityPacketCompleteness{
		Complete:      wire.Complete,
		MissingInputs: missingInputs,
	}
	return nil
}

// ContinuityInvestmentAccount summarizes one active investment account in the
// continuity binder directory without trade-level history.
type ContinuityInvestmentAccount struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	Institution string   `json:"institution,omitempty"`
	Owners      []string `json:"owners,omitempty"`
	AsOf        string   `json:"asOf,omitempty"`
	Balance     Balance  `json:"balance"`
}

func (a *ContinuityInvestmentAccount) UnmarshalJSON(raw []byte) error {
	type wire ContinuityInvestmentAccount
	return contractjson.Object(raw, (*wire)(a))
}

// ContinuityDepositAccount identifies a deposit funding account explicitly
// referenced by active mortgage, card, or recurring-bill autopay links,
// without exposing daily bank postings or FITIDs.
type ContinuityDepositAccount struct {
	AccountID    string   `json:"accountId"`
	Status       string   `json:"status"`
	AutopayLinks []string `json:"autopayLinks"`
}

func (a *ContinuityDepositAccount) UnmarshalJSON(raw []byte) error {
	type wire ContinuityDepositAccount
	return contractjson.Object(raw, (*wire)(a))
}

// ContinuityCardAccount summarizes a saved payment card and its autopay
// funding plumbing without exposing daily card swipes or FITIDs.
type ContinuityCardAccount struct {
	ID                       string   `json:"id"`
	Name                     string   `json:"name"`
	ClosingDay               int      `json:"closingDay"`
	PaymentDay               int      `json:"paymentDay"`
	AutopayAccountID         string   `json:"autopayAccountId,omitempty"`
	AutopayAccountStatus     string   `json:"autopayAccountStatus"`
	PrimaryHolderEntityRef   string   `json:"primaryHolderEntityRef,omitempty"`
	PrimaryHolderName        string   `json:"primaryHolderName,omitempty"`
	AuthorizedUserEntityRefs []string `json:"authorizedUserEntityRefs,omitempty"`
	LinkedBillIDs            []string `json:"linkedBillIds,omitempty"`
}

func (c *ContinuityCardAccount) UnmarshalJSON(raw []byte) error {
	type wire ContinuityCardAccount
	return contractjson.Object(raw, (*wire)(c))
}

// ContinuityLenderLoan summarizes an active lender loan or mortgage and its
// autopay status as of AsOf.
type ContinuityLenderLoan struct {
	ID                   string `json:"id"`
	Date                 string `json:"date"`
	PropertyID           string `json:"propertyId,omitempty"`
	RemainingDebtUSD     *USD   `json:"remainingDebtUsd,omitempty"`
	EscrowBalanceUSD     *USD   `json:"escrowBalanceUsd,omitempty"`
	MonthlyPIUSD         *USD   `json:"monthlyPIUsd,omitempty"`
	AutopayAccountID     string `json:"autopayAccountId,omitempty"`
	AutopayAccountStatus string `json:"autopayAccountStatus,omitempty"`
}

func (l *ContinuityLenderLoan) UnmarshalJSON(raw []byte) error {
	type wire ContinuityLenderLoan
	return contractjson.Object(raw, (*wire)(l))
}

// ContinuityOtherAsset summarizes an active C0 OtherAsset with scope-filtered
// secret-free custodyNote and exact known-$0.00 vs unknown valuation.
type ContinuityOtherAsset struct {
	ID             string         `json:"id"`
	Kind           OtherAssetKind `json:"kind"`
	Name           string         `json:"name"`
	Valuation      Balance        `json:"valuation"`
	ValuedAsOf     string         `json:"valuedAsOf,omitempty"`
	CostBasisUSD   *USD           `json:"costBasisUsd,omitempty"`
	CustodyNote    string         `json:"custodyNote,omitempty"`
	DocumentRefIDs []string       `json:"documentRefIds,omitempty"`
}

func (a *ContinuityOtherAsset) UnmarshalJSON(raw []byte) error {
	type wire ContinuityOtherAsset
	return contractjson.Object(raw, (*wire)(a))
}

// ContinuityAccountsDirectory is Section 1 of the ContinuityPacket covering
// accounts, autopay funding deposit accounts, cards, loans, and other assets.
type ContinuityAccountsDirectory struct {
	InvestmentAccounts []ContinuityInvestmentAccount `json:"investmentAccounts"`
	DepositAccounts    []ContinuityDepositAccount    `json:"depositAccounts"`
	Cards              []ContinuityCardAccount       `json:"cards"`
	LenderLoans        []ContinuityLenderLoan        `json:"lenderLoans"`
	OtherAssets        []ContinuityOtherAsset        `json:"otherAssets"`
}

func (d *ContinuityAccountsDirectory) UnmarshalJSON(raw []byte) error {
	type wire ContinuityAccountsDirectory
	return contractjson.Object(raw, (*wire)(d))
}

// ContinuityPropertySection is Section 2 of the ContinuityPacket: a scoped
// per-property utilities, titling, mortgage autopay, payment plumbing, and
// continuity gap dossier reused from propertySummaryTx.
type ContinuityPropertySection struct {
	Property              PropertyIdentitySummary      `json:"property"`
	MarketValue           Balance                      `json:"marketValue"`
	Titling               *PropertyTitlingSummary      `json:"titling,omitempty"`
	Mortgages             []PropertyMortgageSummary    `json:"mortgages"`
	TotalMortgageDebtUSD  *USD                         `json:"totalMortgageDebtUsd,omitempty"`
	TotalEscrowBalanceUSD *USD                         `json:"totalEscrowBalanceUsd,omitempty"`
	RecurringBills        []PropertyBillSummary        `json:"recurringBills"`
	RecurringCostSummary  PropertyRecurringCostSummary `json:"recurringCostSummary"`
	PaymentPlumbing       PropertyPaymentPlumbing      `json:"paymentPlumbing"`
	Gaps                  []PropertyGap                `json:"gaps"`
}

func (p *ContinuityPropertySection) UnmarshalJSON(raw []byte) error {
	type wire ContinuityPropertySection
	return contractjson.Object(raw, (*wire)(p))
}

// ContinuityBeneficiaryShare pairs an exact basis-point beneficiary share with
// its resolved entity display name when available.
type ContinuityBeneficiaryShare struct {
	EntityID    string `json:"entityId"`
	DisplayName string `json:"displayName,omitempty"`
	Bps         int    `json:"bps"`
}

func (s *ContinuityBeneficiaryShare) UnmarshalJSON(raw []byte) error {
	type wire ContinuityBeneficiaryShare
	return contractjson.Object(raw, (*wire)(s))
}

// ContinuityPolicyBeneficiaries holds primary and contingent policy beneficiary
// tiers with resolved display names.
type ContinuityPolicyBeneficiaries struct {
	Primary    []ContinuityBeneficiaryShare `json:"primary,omitempty"`
	Contingent []ContinuityBeneficiaryShare `json:"contingent,omitempty"`
}

func (b *ContinuityPolicyBeneficiaries) UnmarshalJSON(raw []byte) error {
	type wire ContinuityPolicyBeneficiaries
	return contractjson.Object(raw, (*wire)(b))
}

// ContinuityInsurancePolicy is one policy row in Section 3 (Insurance Policies
// Directory), including policyNumber under executor/spouse/full, employer
// portability warnings, and resolved beneficiaries.
type ContinuityInsurancePolicy struct {
	ID                 string                         `json:"id"`
	Kind               InsurancePolicyKind            `json:"kind"`
	Carrier            string                         `json:"carrier"`
	PolicyNumber       string                         `json:"policyNumber,omitempty"`
	EmployerSponsored  bool                           `json:"employerSponsored"`
	PortabilityWarning string                         `json:"portabilityWarning,omitempty"`
	Status             string                         `json:"status"`
	InsuredEntityID    string                         `json:"insuredEntityId"`
	InsuredEntityName  string                         `json:"insuredEntityName,omitempty"`
	OwnerEntityID      string                         `json:"ownerEntityId"`
	OwnerEntityName    string                         `json:"ownerEntityName,omitempty"`
	LinkedAssetRef     string                         `json:"linkedAssetRef,omitempty"`
	LinkedExpenseID    string                         `json:"linkedExpenseId,omitempty"`
	CoverageAmountUSD  USD                            `json:"coverageAmountUsd"`
	DeductibleUSD      USD                            `json:"deductibleUsd"`
	AnnualPremiumUSD   USD                            `json:"annualPremiumUsd"`
	RenewalDate        string                         `json:"renewalDate"`
	TermEndDate        string                         `json:"termEndDate,omitempty"`
	Beneficiaries      *ContinuityPolicyBeneficiaries `json:"beneficiaries,omitempty"`
	DocumentRefIDs     []string                       `json:"documentRefIds,omitempty"`
}

func (p *ContinuityInsurancePolicy) UnmarshalJSON(raw []byte) error {
	type wire ContinuityInsurancePolicy
	return contractjson.Object(raw, (*wire)(p))
}

// ContinuityFiduciarySubject identifies a person or trust entity governed by
// an EstateInstrument.
type ContinuityFiduciarySubject struct {
	EntityRef   AssetRef `json:"entityRef"`
	DisplayName string   `json:"displayName,omitempty"`
}

func (s *ContinuityFiduciarySubject) UnmarshalJSON(raw []byte) error {
	type wire ContinuityFiduciarySubject
	return contractjson.Object(raw, (*wire)(s))
}

// ContinuityFiduciaryAppointment records one fiduciary appointment ordered by
// ascending priority within an EstateInstrument.
type ContinuityFiduciaryAppointment struct {
	Role            EstateAppointmentRole `json:"role"`
	Priority        int                   `json:"priority"`
	EntityRef       AssetRef              `json:"entityRef"`
	DisplayName     string                `json:"displayName,omitempty"`
	WardRef         AssetRef              `json:"wardRef,omitempty"`
	WardDisplayName string                `json:"wardDisplayName,omitempty"`
}

func (a *ContinuityFiduciaryAppointment) UnmarshalJSON(raw []byte) error {
	type wire ContinuityFiduciaryAppointment
	return contractjson.Object(raw, (*wire)(a))
}

// ContinuityFiduciaryInstrument is one instrument in Section 4 (Fiduciaries
// Schedule), covering trusts, wills, fin_poa, and med_poa with priority-ordered
// appointments.
type ContinuityFiduciaryInstrument struct {
	ID           string                           `json:"id"`
	Kind         EstateInstrumentKind             `json:"kind"`
	Label        string                           `json:"label"`
	Subjects     []ContinuityFiduciarySubject     `json:"subjects"`
	Appointments []ContinuityFiduciaryAppointment `json:"appointments"`
}

func (f *ContinuityFiduciaryInstrument) UnmarshalJSON(raw []byte) error {
	type wire ContinuityFiduciaryInstrument
	return contractjson.Object(raw, (*wire)(f))
}

// ContinuityDocumentEntry is one redacted document row in Section 5 (Document
// Vault Index) constructed via RedactDocumentRef with freshness status
// (current|unverified|expired). URI is omitted under every restricted scope.
type ContinuityDocumentEntry struct {
	ID            string       `json:"id"`
	Kind          DocumentKind `json:"kind"`
	Title         string       `json:"title"`
	URI           string       `json:"uri,omitempty"`
	SHA256        string       `json:"sha256"`
	EffectiveDate string       `json:"effectiveDate"`
	ExpiresOn     string       `json:"expiresOn,omitempty"`
	VerifiedAt    string       `json:"verifiedAt,omitempty"`
	TaxYear       int          `json:"taxYear,omitempty"`
	POAType       POAType      `json:"poaType,omitempty"`
	LinkedRefs    []AssetRef   `json:"linkedRefs"`
	Status        string       `json:"status"`
}

func (d *ContinuityDocumentEntry) UnmarshalJSON(raw []byte) error {
	type wire ContinuityDocumentEntry
	return contractjson.Object(raw, (*wire)(d))
}

// ContinuityPacket is the complete, deterministic, read-only "Hit-by-a-Bus"
// continuity binder assembled inside one household snapshot under the
// effective ViewScope (defaulting to ViewScopeExecutor).
type ContinuityPacket struct {
	SchemaVersion     int                             `json:"schemaVersion"`
	AsOf              string                          `json:"asOf"`
	ScopeMeta         ScopeProjectionMeta             `json:"scopeMeta"`
	Completeness      ContinuityPacketCompleteness    `json:"completeness"`
	AccountsDirectory ContinuityAccountsDirectory     `json:"accountsDirectory"`
	Properties        []ContinuityPropertySection     `json:"properties"`
	InsurancePolicies []ContinuityInsurancePolicy     `json:"insurancePolicies"`
	Fiduciaries       []ContinuityFiduciaryInstrument `json:"fiduciaries"`
	Documents         []ContinuityDocumentEntry       `json:"documents"`
	AdvisorContacts   []ProjectedAdvisorContact       `json:"advisorContacts"`
	HealthFlags       []GraphHealthFlag               `json:"healthFlags"`
}

func (p *ContinuityPacket) UnmarshalJSON(raw []byte) error {
	type wire ContinuityPacket
	return contractjson.Object(raw, (*wire)(p))
}

// Validate checks structural, scope-redaction, and non-nil slice invariants on p.
func (p ContinuityPacket) Validate() error {
	if p.SchemaVersion != ContinuityPacketSchemaVersion {
		return contractjson.At("schemaVersion", fmt.Errorf("schemaVersion must be %d", ContinuityPacketSchemaVersion))
	}
	if err := validateInsurancePolicyCivilDate("asOf", p.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	if err := p.ScopeMeta.Validate(); err != nil {
		return contractjson.At("scopeMeta", err)
	}
	scope := p.ScopeMeta.ViewScope
	if p.Completeness.MissingInputs == nil {
		return contractjson.At("completeness", contractjson.At("missingInputs", errors.New("missingInputs must be a non-nil array")))
	}
	if p.AccountsDirectory.InvestmentAccounts == nil {
		return contractjson.At("accountsDirectory", contractjson.At("investmentAccounts", errors.New("investmentAccounts must be a non-nil array")))
	}
	if p.AccountsDirectory.DepositAccounts == nil {
		return contractjson.At("accountsDirectory", contractjson.At("depositAccounts", errors.New("depositAccounts must be a non-nil array")))
	}
	if p.AccountsDirectory.Cards == nil {
		return contractjson.At("accountsDirectory", contractjson.At("cards", errors.New("cards must be a non-nil array")))
	}
	if p.AccountsDirectory.LenderLoans == nil {
		return contractjson.At("accountsDirectory", contractjson.At("lenderLoans", errors.New("lenderLoans must be a non-nil array")))
	}
	if p.AccountsDirectory.OtherAssets == nil {
		return contractjson.At("accountsDirectory", contractjson.At("otherAssets", errors.New("otherAssets must be a non-nil array")))
	}
	if p.Properties == nil {
		return contractjson.At("properties", errors.New("properties must be a non-nil array"))
	}
	if p.InsurancePolicies == nil {
		return contractjson.At("insurancePolicies", errors.New("insurancePolicies must be a non-nil array"))
	}
	if p.Fiduciaries == nil {
		return contractjson.At("fiduciaries", errors.New("fiduciaries must be a non-nil array"))
	}
	if p.Documents == nil {
		return contractjson.At("documents", errors.New("documents must be a non-nil array"))
	}
	if p.AdvisorContacts == nil {
		return contractjson.At("advisorContacts", errors.New("advisorContacts must be a non-nil array"))
	}
	if p.HealthFlags == nil {
		return contractjson.At("healthFlags", errors.New("healthFlags must be a non-nil array"))
	}

	for i, dep := range p.AccountsDirectory.DepositAccounts {
		if dep.AutopayLinks == nil {
			return contractjson.At("accountsDirectory", contractjson.At("depositAccounts", contractjson.At(strconv.Itoa(i), contractjson.At("autopayLinks", errors.New("autopayLinks must be a non-nil array")))))
		}
	}
	for i, prop := range p.Properties {
		if prop.Mortgages == nil {
			return contractjson.At("properties", contractjson.At(strconv.Itoa(i), contractjson.At("mortgages", errors.New("mortgages must be a non-nil array"))))
		}
		if prop.RecurringBills == nil {
			return contractjson.At("properties", contractjson.At(strconv.Itoa(i), contractjson.At("recurringBills", errors.New("recurringBills must be a non-nil array"))))
		}
		if prop.Gaps == nil {
			return contractjson.At("properties", contractjson.At(strconv.Itoa(i), contractjson.At("gaps", errors.New("gaps must be a non-nil array"))))
		}
	}
	for i, inst := range p.Fiduciaries {
		if inst.Subjects == nil {
			return contractjson.At("fiduciaries", contractjson.At(strconv.Itoa(i), contractjson.At("subjects", errors.New("subjects must be a non-nil array"))))
		}
		if inst.Appointments == nil {
			return contractjson.At("fiduciaries", contractjson.At(strconv.Itoa(i), contractjson.At("appointments", errors.New("appointments must be a non-nil array"))))
		}
	}
	for i, doc := range p.Documents {
		if doc.LinkedRefs == nil {
			return contractjson.At("documents", contractjson.At(strconv.Itoa(i), contractjson.At("linkedRefs", errors.New("linkedRefs must be a non-nil array"))))
		}
	}
	for i, c := range p.AdvisorContacts {
		if c.LinkedRefs == nil {
			return contractjson.At("advisorContacts", contractjson.At(strconv.Itoa(i), contractjson.At("linkedRefs", errors.New("linkedRefs must be a non-nil array"))))
		}
	}

	// Custom VisibilityPolicy/v1 projections carry a 64-hex PolicyDigest verified
	// by ScopeMeta.Validate(); preset redaction checks apply only to presets.
	if scope == ViewScopeCustom {
		return nil
	}
	policy, err := CompileViewScope(scope)
	if err != nil {
		return contractjson.At("scopeMeta", err)
	}

	allowAccounts := policy.AllowsGraphNodeKind(GraphNodeAccount) && policy.AllowsDomain("investment-account")
	allowBillNotes := policy.AllowsFieldGroup(VisibilityFieldObligationNotes)
	allowLoans := policy.AllowsGraphNodeKind(GraphNodeLoan) && policy.AllowsDomain("lender-loan")
	allowLoanBalances := allowLoans && policy.AllowsFieldGroup(VisibilityFieldLoanFinancials)
	allowUtilities := policy.AllowsFieldGroup(VisibilityFieldPropertyUtilities)
	allowTitling := policy.AllowsGraphEdgeKind(GraphEdgeOwnership)
	allowBeneficiaries := policy.AllowsDomain("ownership-edge") && policy.AllowsGraphEdgeKind(GraphEdgeBeneficiary)
	if !allowAccounts && len(p.AccountsDirectory.InvestmentAccounts) > 0 {
		return contractjson.At("accountsDirectory", contractjson.At("investmentAccounts", fmt.Errorf("investmentAccounts are not permitted under scope %q", scope)))
	}
	if !allowLoans && len(p.AccountsDirectory.LenderLoans) > 0 {
		return contractjson.At("accountsDirectory", contractjson.At("lenderLoans", fmt.Errorf("lenderLoans are not permitted under scope %q", scope)))
	}
	if !allowUtilities {
		if len(p.AccountsDirectory.DepositAccounts) > 0 {
			return contractjson.At("accountsDirectory", contractjson.At("depositAccounts", fmt.Errorf("depositAccounts are not permitted under scope %q", scope)))
		}
		if len(p.AccountsDirectory.Cards) > 0 {
			return contractjson.At("accountsDirectory", contractjson.At("cards", fmt.Errorf("cards are not permitted under scope %q", scope)))
		}
	}
	for i, loan := range p.AccountsDirectory.LenderLoans {
		if !allowUtilities && (loan.AutopayAccountID != "" || loan.AutopayAccountStatus != "") {
			return contractjson.At("accountsDirectory", contractjson.At("lenderLoans", contractjson.At(strconv.Itoa(i), fmt.Errorf("loan autopay fields are not permitted under scope %q", scope))))
		}
		if !allowLoanBalances && (loan.RemainingDebtUSD != nil || loan.EscrowBalanceUSD != nil || loan.MonthlyPIUSD != nil) {
			return contractjson.At("accountsDirectory", contractjson.At("lenderLoans", contractjson.At(strconv.Itoa(i), fmt.Errorf("loan balance fields are not permitted under scope %q", scope))))
		}
	}
	for i, asset := range p.AccountsDirectory.OtherAssets {
		if !policy.AllowsOtherAsset(asset.Kind) {
			return contractjson.At("accountsDirectory", contractjson.At("otherAssets", contractjson.At(strconv.Itoa(i), fmt.Errorf("other asset kind %q is not permitted under scope %q", asset.Kind, scope))))
		}
		if !policy.AllowsFieldGroup(VisibilityFieldOtherAssetCostBasis) && asset.CostBasisUSD != nil {
			return contractjson.At("accountsDirectory", contractjson.At("otherAssets", contractjson.At(strconv.Itoa(i), contractjson.At("costBasisUsd", fmt.Errorf("costBasisUsd is not permitted under scope %q", scope)))))
		}
		if !policy.AllowsFieldGroup(VisibilityFieldOtherAssetCustodyNote) && asset.CustodyNote != "" {
			return contractjson.At("accountsDirectory", contractjson.At("otherAssets", contractjson.At(strconv.Itoa(i), contractjson.At("custodyNote", fmt.Errorf("custodyNote is not permitted under scope %q", scope)))))
		}
	}
	for i, prop := range p.Properties {
		if prop.Titling != nil {
			if !allowTitling {
				return contractjson.At("properties", contractjson.At(strconv.Itoa(i), contractjson.At("titling", fmt.Errorf("property titling is not permitted under scope %q", scope))))
			}
			if !allowBeneficiaries &&
				(len(prop.Titling.Beneficiaries.Primary) > 0 || len(prop.Titling.Beneficiaries.Contingent) > 0) {
				return contractjson.At("properties", contractjson.At(strconv.Itoa(i), contractjson.At("titling", contractjson.At("beneficiaries", fmt.Errorf("property beneficiaries are not permitted under scope %q", scope)))))
			}
		}
		if !allowLoans && len(prop.Mortgages) > 0 {
			return contractjson.At("properties", contractjson.At(strconv.Itoa(i), contractjson.At("mortgages", fmt.Errorf("property mortgages are not permitted under scope %q", scope))))
		}
		for j, m := range prop.Mortgages {
			if !allowUtilities && (m.AutopayAccountID != "" || m.AutopayAccountStatus != "") {
				return contractjson.At("properties", contractjson.At(strconv.Itoa(i), contractjson.At("mortgages", contractjson.At(strconv.Itoa(j), fmt.Errorf("mortgage autopay fields are not permitted under scope %q", scope)))))
			}
			if !allowLoanBalances && (m.RemainingDebtUSD != nil || m.EscrowBalanceUSD != nil || m.MonthlyPIUSD != nil || m.ActiveMonthlyPMIUSD != nil || len(m.EscrowDisbursementsYTD) > 0) {
				return contractjson.At("properties", contractjson.At(strconv.Itoa(i), contractjson.At("mortgages", contractjson.At(strconv.Itoa(j), fmt.Errorf("mortgage balance fields are not permitted under scope %q", scope)))))
			}
		}
		if !allowUtilities {
			if len(prop.RecurringBills) > 0 {
				return contractjson.At("properties", contractjson.At(strconv.Itoa(i), contractjson.At("recurringBills", fmt.Errorf("recurringBills are not permitted under scope %q", scope))))
			}
			if len(prop.PaymentPlumbing.Accounts) > 0 || len(prop.PaymentPlumbing.Cards) > 0 {
				return contractjson.At("properties", contractjson.At(strconv.Itoa(i), contractjson.At("paymentPlumbing", fmt.Errorf("paymentPlumbing is not permitted under scope %q", scope))))
			}
		}
		for j, bill := range prop.RecurringBills {
			if !allowBillNotes && bill.Notes != "" {
				return contractjson.At("properties", contractjson.At(strconv.Itoa(i), contractjson.At("recurringBills", contractjson.At(strconv.Itoa(j), contractjson.At("notes", fmt.Errorf("bill notes are not permitted under scope %q", scope))))))
			}
		}
		for j, gap := range prop.Gaps {
			if !policyAllowsPropertyGap(policy, gap.Code) {
				return contractjson.At("properties", contractjson.At(strconv.Itoa(i), contractjson.At("gaps", contractjson.At(strconv.Itoa(j), fmt.Errorf("property gap %q is not permitted under scope %q", gap.Code, scope)))))
			}
		}
	}
	for i, pol := range p.InsurancePolicies {
		if !policy.AllowsGraphNodeKind(GraphNodePolicy) || !policy.AllowsDomain("insurance-policy") {
			return contractjson.At("insurancePolicies", contractjson.At(strconv.Itoa(i), fmt.Errorf("insurance policies are not permitted under scope %q", scope)))
		}
		if !policy.AllowsFieldGroup(VisibilityFieldInsurancePolicyNumber) && pol.PolicyNumber != "" {
			return contractjson.At("insurancePolicies", contractjson.At(strconv.Itoa(i), contractjson.At("policyNumber", fmt.Errorf("policyNumber is not permitted under scope %q", scope))))
		}
	}
	for i, inst := range p.Fiduciaries {
		if !policy.AllowsEstateInstrument(inst.Kind) {
			return contractjson.At("fiduciaries", contractjson.At(strconv.Itoa(i), fmt.Errorf("estate instrument kind %q is not permitted under scope %q", inst.Kind, scope)))
		}
		if !policy.AllowsFieldGroup(VisibilityFieldEstateAppointments) && len(inst.Appointments) > 0 {
			return contractjson.At("fiduciaries", contractjson.At(strconv.Itoa(i), contractjson.At("appointments", fmt.Errorf("appointments are not permitted under scope %q", scope))))
		}
	}
	for i, doc := range p.Documents {
		if !policy.AllowsDocumentRef(doc.Kind, doc.POAType) {
			return contractjson.At("documents", contractjson.At(strconv.Itoa(i), fmt.Errorf("document kind %q is not permitted under scope %q", doc.Kind, scope)))
		}
		if !policy.AllowsFieldGroup(VisibilityFieldDocumentURI) && doc.URI != "" {
			return contractjson.At("documents", contractjson.At(strconv.Itoa(i), contractjson.At("uri", fmt.Errorf("document uri is not permitted under scope %q", scope))))
		}
	}
	for i, c := range p.AdvisorContacts {
		if !policy.AllowsAdvisorContact(c.Role) {
			return contractjson.At("advisorContacts", contractjson.At(strconv.Itoa(i), fmt.Errorf("advisor role %q is not permitted under scope %q", c.Role, scope)))
		}
		if !policy.AllowsFieldGroup(VisibilityFieldAdvisorNotes) && c.Notes != "" {
			return contractjson.At("advisorContacts", contractjson.At(strconv.Itoa(i), contractjson.At("notes", fmt.Errorf("advisor notes are not permitted under scope %q", scope))))
		}
	}
	for i, flag := range p.HealthFlags {
		if !policy.AllowsHealthFlagCategory(flag.Category) {
			return contractjson.At("healthFlags", contractjson.At(strconv.Itoa(i), fmt.Errorf("health flag category %q is not permitted under scope %q", flag.Category, scope)))
		}
	}
	return nil
}

// BuildContinuityPacket builds a deterministic, read-only Continuity
// ("Hit-by-a-Bus") binder inside a single h.db.View snapshot under the
// requested ViewScope or VisibilityPolicy (defaulting to ViewScopeExecutor).
func (h *Household) BuildContinuityPacket(
	ctx context.Context,
	req ContinuityPacketRequest,
) (ContinuityPacket, error) {
	canon, err := req.Canonical()
	if err != nil {
		return ContinuityPacket{}, err
	}
	policy, err := ResolveRequestVisibilityPolicy(canon.ViewScope, canon.VisibilityPolicy, ViewScopeExecutor)
	if err != nil {
		return ContinuityPacket{}, err
	}
	res, err := transaction(ctx, h.db.View, func(tx household.Reader) (ContinuityPacket, error) {
		return buildContinuityPacketTxWithPolicy(ctx, tx, canon, policy)
	})
	if err != nil {
		return ContinuityPacket{}, SanitizeErrorForPolicy(policy, err)
	}
	return res, nil
}

// buildContinuityPacketTx builds a ContinuityPacket inside an existing
// read-only household transaction so unified packet exporters can share one
// consistent store snapshot without opening a second transaction.
func buildContinuityPacketTx(
	ctx context.Context,
	tx household.Reader,
	req ContinuityPacketRequest,
) (ContinuityPacket, error) {
	if err := ctx.Err(); err != nil {
		return ContinuityPacket{}, err
	}
	if tx == nil {
		return ContinuityPacket{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return ContinuityPacket{}, err
	}
	policy, err := ResolveRequestVisibilityPolicy(canon.ViewScope, canon.VisibilityPolicy, ViewScopeExecutor)
	if err != nil {
		return ContinuityPacket{}, err
	}
	return buildContinuityPacketTxWithPolicy(ctx, tx, canon, policy)
}

func buildContinuityPacketTxWithPolicy(
	ctx context.Context,
	tx household.Reader,
	req ContinuityPacketRequest,
	policy *CompiledVisibilityPolicy,
) (ContinuityPacket, error) {
	if err := ctx.Err(); err != nil {
		return ContinuityPacket{}, err
	}
	if tx == nil {
		return ContinuityPacket{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	if policy == nil {
		return ContinuityPacket{}, contractjson.At("visibilityPolicy", errors.New("visibilityPolicy must not be nil"))
	}
	res, err := assembleContinuityPacketTx(ctx, tx, req, policy)
	if err != nil {
		return ContinuityPacket{}, SanitizeErrorForPolicy(policy, err)
	}
	return res, nil
}

func assembleContinuityPacketTx(
	ctx context.Context,
	tx household.Reader,
	req ContinuityPacketRequest,
	policy *CompiledVisibilityPolicy,
) (ContinuityPacket, error) {
	scopeMeta, err := NewScopeProjectionMetaForPolicy(policy)
	if err != nil {
		return ContinuityPacket{}, err
	}
	if policy.HasEffectiveRange() && !policy.AllowsCivilDate(req.AsOf) {
		return ContinuityPacket{}, contractjson.At("asOf", fmt.Errorf("asOf %q is outside visibilityPolicy effectiveRange", req.AsOf))
	}
	endOfAsOfDay, err := endOfCivilUTCDay(req.AsOf)
	if err != nil {
		return ContinuityPacket{}, contractjson.At("asOf", err)
	}

	// Section (g) + canonical visible-node/completeness reference via householdGraphTxWithPolicy.
	graphRes, err := householdGraphTxWithPolicy(ctx, tx, HouseholdGraphRequest{
		AsOf:                   req.AsOf,
		RealEstateMarketValues: req.RealEstateMarketValues,
	}, policy)
	if err != nil {
		return ContinuityPacket{}, err
	}

	visibleNodeIDs := make(map[string]struct{}, len(graphRes.Nodes))
	visibleRefs := make(map[AssetRef]struct{}, len(graphRes.Nodes))
	for _, n := range graphRes.Nodes {
		visibleNodeIDs[n.ID] = struct{}{}
		if ref, parseErr := ParseAssetRef(n.ID); parseErr == nil {
			visibleRefs[ref] = struct{}{}
		}
	}

	// Shared entity lookup for human-readable labels across sections.
	entities := make(map[AssetRef]HouseholdEntity)
	if policy.AllowsGraphNodeKind(GraphNodeEntity) && policy.AllowsDomain("household-entity") {
		allEntities, err := loadHouseholdEntitiesAsOf(ctx, tx, req.AsOf)
		if err != nil {
			return ContinuityPacket{}, err
		}
		for ref, ent := range allEntities {
			if policy.HasAssetRefFilter() && !policy.AllowsAssetRef(ref) {
				continue
			}
			entities[ref] = ent
		}
	}

	// Section (e): Document Vault Index via RedactDocumentRefWithPolicy.
	documents, visibleDocIDs, err := buildContinuityDocumentsTx(ctx, tx, req.AsOf, endOfAsOfDay, policy, visibleRefs)
	if err != nil {
		return ContinuityPacket{}, err
	}

	// Section (f): Trusted Advisor Contacts via RedactAdvisorContactWithPolicy.
	contacts, err := buildContinuityContactsTx(ctx, tx, req.AsOf, policy, visibleRefs)
	if err != nil {
		return ContinuityPacket{}, err
	}

	// Section (d): Fiduciaries Schedule (all policy-permitted EstateInstruments, priority-ordered).
	fiduciaries, err := buildContinuityFiduciariesTx(ctx, tx, req.AsOf, policy, entities, visibleNodeIDs)
	if err != nil {
		return ContinuityPacket{}, err
	}

	// Section (c): Insurance Policies Directory.
	policies, err := buildContinuityPoliciesTx(ctx, tx, req.AsOf, policy, entities, visibleNodeIDs, visibleDocIDs)
	if err != nil {
		return ContinuityPacket{}, err
	}

	// Section (b): Per-Property Utilities & Autopay Matrix via propertySummaryTx.
	properties := []ContinuityPropertySection{}
	propertyLinkedLoanIDs := make(map[string]string)
	if policy.AllowsGraphNodeKind(GraphNodeProperty) && policy.AllowsDomain("real-estate-property") {
		propSummary, err := propertySummaryTx(ctx, tx, PropertySummaryRequest{AsOf: req.AsOf}, endOfAsOfDay)
		if err != nil {
			return ContinuityPacket{}, err
		}
		properties, propertyLinkedLoanIDs = projectContinuityProperties(propSummary.Properties, req, policy, visibleNodeIDs)
	}

	// Section (a): Accounts & Liabilities Directory.
	directory, err := buildContinuityAccountsDirectoryTx(
		ctx, tx, req, policy, entities, propertyLinkedLoanIDs, visibleNodeIDs, visibleDocIDs,
	)
	if err != nil {
		return ContinuityPacket{}, err
	}

	missingInputs := slices.Clone(graphRes.Completeness.MissingInputs)
	if missingInputs == nil {
		missingInputs = []string{}
	}
	healthFlags := slices.Clone(graphRes.HealthFlags)
	if healthFlags == nil {
		healthFlags = []GraphHealthFlag{}
	}

	return ContinuityPacket{
		SchemaVersion: ContinuityPacketSchemaVersion,
		AsOf:          req.AsOf,
		ScopeMeta:     scopeMeta,
		Completeness: ContinuityPacketCompleteness{
			Complete:      graphRes.Completeness.Complete,
			MissingInputs: missingInputs,
		},
		AccountsDirectory: directory,
		Properties:        properties,
		InsurancePolicies: policies,
		Fiduciaries:       fiduciaries,
		Documents:         documents,
		AdvisorContacts:   contacts,
		HealthFlags:       healthFlags,
	}, nil
}

func policyAllowsPaymentAccountID(policy *CompiledVisibilityPolicy, acctID string) bool {
	if acctID == "" || policy == nil {
		return false
	}
	if !policy.AllowsGraphNodeKind(GraphNodeAccount) || !policy.AllowsDomain("investment-account") {
		return false
	}
	if !policy.HasAssetRefFilter() {
		return true
	}
	ref, err := FormatAssetRef(AssetRefAccount, acctID)
	if err != nil {
		return false
	}
	return policy.AllowsAssetRef(ref)
}

func buildContinuityAccountsDirectoryTx(
	ctx context.Context,
	tx household.Reader,
	req ContinuityPacketRequest,
	policy *CompiledVisibilityPolicy,
	entities map[AssetRef]HouseholdEntity,
	propertyLinkedLoanIDs map[string]string,
	visibleNodeIDs map[string]struct{},
	visibleDocIDs map[string]struct{},
) (ContinuityAccountsDirectory, error) {
	dir := ContinuityAccountsDirectory{
		InvestmentAccounts: []ContinuityInvestmentAccount{},
		DepositAccounts:    []ContinuityDepositAccount{},
		Cards:              []ContinuityCardAccount{},
		LenderLoans:        []ContinuityLenderLoan{},
		OtherAssets:        []ContinuityOtherAsset{},
	}

	// 1. Investment accounts.
	if policy.AllowsGraphNodeKind(GraphNodeAccount) && policy.AllowsDomain("investment-account") {
		bs, err := householdBalanceSheetAsOfTx(ctx, tx, req.AsOf, req.RealEstateMarketValues)
		if err != nil {
			return ContinuityAccountsDirectory{}, err
		}
		investBalByID := make(map[string]Balance)
		for _, acct := range bs.Accounts {
			if acct.Source == "invest" {
				investBalByID[acct.ID] = acct.Value
			}
		}
		if err := scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			history, err := readValuations(tx, current.Account.ID)
			if err != nil {
				return err
			}
			d, ok := valuationAsOf(history, req.AsOf)
			if !ok {
				if !current.Account.Archived && current.Account.AsOf == "" {
					d = current
				} else {
					return nil
				}
			}
			if d.Account.Archived {
				return nil
			}
			if policy.HasAssetRefFilter() {
				acctRef, err := FormatAssetRef(AssetRefAccount, d.Account.ID)
				if err != nil || !policy.AllowsAssetRef(acctRef) {
					return nil
				}
			}
			name := d.Account.Name
			if name == "" {
				name = d.Account.ID
			}
			var owners []string
			if len(d.Account.Owners) > 0 {
				owners = slices.Clone(d.Account.Owners)
				slices.Sort(owners)
			}
			dir.InvestmentAccounts = append(dir.InvestmentAccounts, ContinuityInvestmentAccount{
				ID:          d.Account.ID,
				Name:        name,
				Kind:        d.Account.Kind,
				Institution: d.Account.Institution,
				Owners:      owners,
				AsOf:        d.Account.AsOf,
				Balance:     investBalByID[d.Account.ID],
			})
			return nil
		}); err != nil {
			return ContinuityAccountsDirectory{}, err
		}
		slices.SortFunc(dir.InvestmentAccounts, func(a, b ContinuityInvestmentAccount) int {
			return strings.Compare(a.ID, b.ID)
		})
	}

	// 2. Budget plan for loans, cards, and autopay deposit funding accounts.
	needLoans := policy.AllowsGraphNodeKind(GraphNodeLoan) && policy.AllowsDomain("lender-loan")
	allowLoanBalances := needLoans && policy.AllowsFieldGroup(VisibilityFieldLoanFinancials)
	needUtilities := policy.AllowsFieldGroup(VisibilityFieldPropertyUtilities)
	if needLoans || needUtilities {
		budgetPlan, err := budget.Records(ctx, tx)
		if err != nil {
			return ContinuityAccountsDirectory{}, err
		}
		var knownAccounts map[string]bool
		if needUtilities {
			knownAccounts, err = loadKnownPaymentAccounts(ctx, tx, budgetPlan)
			if err != nil {
				return ContinuityAccountsDirectory{}, err
			}
		}
		cardsByID := make(map[string]budget.SavedCard, len(budgetPlan.Cards))
		for _, c := range budgetPlan.Cards {
			cardsByID[c.ID] = c
		}

		depositLinks := make(map[string][]string)
		addDepositLink := func(acctID, linkRef string) {
			if acctID == "" {
				return
			}
			if !policyAllowsPaymentAccountID(policy, acctID) {
				return
			}
			depositLinks[acctID] = append(depositLinks[acctID], linkRef)
		}

		// Active lender loans.
		if needLoans {
			for _, loan := range budgetPlan.LenderLoans {
				if loan.Archived || loan.Date > req.AsOf {
					continue
				}
				loanNodeID, err := FormatGraphNodeID(GraphNodeLoan, loan.ID)
				if err != nil {
					return ContinuityAccountsDirectory{}, err
				}
				if _, visible := visibleNodeIDs[loanNodeID]; !visible {
					continue
				}
				propID := loan.PropertyID
				if propID == "" {
					propID = propertyLinkedLoanIDs[loan.ID]
				}
				if propID != "" {
					if propRef, err := FormatAssetRef(AssetRefProperty, propID); err == nil {
						if _, ok := visibleNodeIDs[propRef.String()]; !ok {
							propID = ""
						}
					}
				}
				row := ContinuityLenderLoan{
					ID:         loan.ID,
					Date:       loan.Date,
					PropertyID: propID,
				}
				if allowLoanBalances {
					rep, err := lenderReport(ctx, budgetPlan, LoanRegisterRequest{LoanID: loan.ID, Date: req.AsOf})
					if err != nil {
						return ContinuityAccountsDirectory{}, err
					}
					rem := rep.RemainingDebt
					row.RemainingDebtUSD = &rem
					if rep.Escrow != nil {
						esc := rep.Escrow.Balance
						row.EscrowBalanceUSD = &esc
					}
					if loan.MonthlyPI != nil {
						pi := USDFromCents(*loan.MonthlyPI)
						row.MonthlyPIUSD = &pi
					}
				}
				if needUtilities {
					if loan.AutopayAccountID == "" {
						row.AutopayAccountStatus = classifyAutopayAccountStatus("", knownAccounts)
					} else if policyAllowsPaymentAccountID(policy, loan.AutopayAccountID) {
						row.AutopayAccountID = loan.AutopayAccountID
						row.AutopayAccountStatus = classifyAutopayAccountStatus(loan.AutopayAccountID, knownAccounts)
						addDepositLink(loan.AutopayAccountID, "loan:"+loan.ID)
					}
				}
				dir.LenderLoans = append(dir.LenderLoans, row)
			}
			slices.SortFunc(dir.LenderLoans, func(a, b ContinuityLenderLoan) int {
				return strings.Compare(a.ID, b.ID)
			})
		}

		// Saved cards and explicitly referenced autopay deposit accounts
		// (never reading unrelated daily bank/card postings or FITIDs).
		if needUtilities {
			cardBills := make(map[string][]string)
			for _, e := range budgetPlan.Entries {
				if e.ObligationMeta == nil {
					continue
				}
				if e.Start > req.AsOf || (e.End != "" && e.End < req.AsOf) {
					continue
				}
				if policy.HasAllowAssetRefs() {
					propRef, propErr := FormatAssetRef(AssetRefProperty, e.ObligationMeta.LinkedPropertyID)
					if propErr != nil {
						continue
					}
					if _, ok := visibleNodeIDs[propRef.String()]; !ok {
						continue
					}
				}
				resolvedAcct, resolvedCard, _ := resolveBillPaymentPlumbing(e, cardsByID, knownAccounts)
				if resolvedCard != nil {
					cardBills[resolvedCard.CardID] = append(cardBills[resolvedCard.CardID], e.ID)
				}
				if resolvedAcct != nil {
					addDepositLink(resolvedAcct.AccountID, "bill:"+e.ID)
				}
			}

			for _, c := range budgetPlan.Cards {
				bills := slices.Clone(cardBills[c.ID])
				slices.Sort(bills)
				bills = slices.Compact(bills)
				holderRef := c.PrimaryHolderEntityRef
				holderName := ""
				holderAllowed := false
				if holderRef != "" {
					if ref, err := ParseAssetRef(holderRef); err == nil {
						if !policy.HasAssetRefFilter() || policy.AllowsAssetRef(ref) {
							holderAllowed = true
							if ent, ok := entities[ref]; ok {
								holderName = ent.DisplayName
							}
						} else {
							holderRef = ""
						}
					}
				}
				var authUsers []string
				if len(c.AuthorizedUserEntityRefs) > 0 {
					for _, rawRef := range c.AuthorizedUserEntityRefs {
						if policy.HasAssetRefFilter() {
							if ref, err := ParseAssetRef(rawRef); err != nil || !policy.AllowsAssetRef(ref) {
								continue
							}
						}
						authUsers = append(authUsers, rawRef)
					}
					slices.Sort(authUsers)
				}
				autopayID := ""
				autopayStatus := ""
				if c.AutopayAccountID == "" {
					autopayStatus = classifyAutopayAccountStatus("", knownAccounts)
				} else if policyAllowsPaymentAccountID(policy, c.AutopayAccountID) {
					autopayID = c.AutopayAccountID
					autopayStatus = classifyAutopayAccountStatus(autopayID, knownAccounts)
				}
				if policy.HasAllowAssetRefs() && len(bills) == 0 && !holderAllowed && len(authUsers) == 0 && autopayID == "" {
					continue
				}
				dir.Cards = append(dir.Cards, ContinuityCardAccount{
					ID:                       c.ID,
					Name:                     c.Name,
					ClosingDay:               c.CloseDay,
					PaymentDay:               c.DueDay,
					AutopayAccountID:         autopayID,
					AutopayAccountStatus:     autopayStatus,
					PrimaryHolderEntityRef:   holderRef,
					PrimaryHolderName:        holderName,
					AuthorizedUserEntityRefs: authUsers,
					LinkedBillIDs:            bills,
				})
				if autopayID != "" {
					addDepositLink(autopayID, "card:"+c.ID)
				}
			}
			slices.SortFunc(dir.Cards, func(a, b ContinuityCardAccount) int {
				return strings.Compare(a.ID, b.ID)
			})

			for acctID, links := range depositLinks {
				slices.Sort(links)
				links = slices.Compact(links)
				dir.DepositAccounts = append(dir.DepositAccounts, ContinuityDepositAccount{
					AccountID:    acctID,
					Status:       classifyAutopayAccountStatus(acctID, knownAccounts),
					AutopayLinks: links,
				})
			}
			slices.SortFunc(dir.DepositAccounts, func(a, b ContinuityDepositAccount) int {
				return strings.Compare(a.AccountID, b.AccountID)
			})
		}
	}

	// 3. OtherAssets (policy-filtered with secret-free custodyNote when allowed).
	if policy.AllowsGraphNodeKind(GraphNodeOtherAsset) && policy.AllowsDomain("other-asset") {
		otherAssets, err := loadOtherAssetsAsOf(ctx, tx, req.AsOf)
		if err != nil {
			return ContinuityAccountsDirectory{}, err
		}
		for _, asset := range otherAssets {
			if !policy.AllowsOtherAsset(asset.Kind) {
				continue
			}
			if policy.HasAssetRefFilter() {
				assetRef, err := asset.Ref()
				if err != nil || !policy.AllowsAssetRef(assetRef) {
					continue
				}
			}
			var val Balance
			valuedAsOf := ""
			if asset.ValuationUSD != nil && asset.ValuedAsOf != "" && asset.ValuedAsOf <= req.AsOf {
				val = KnownBalance(*asset.ValuationUSD)
				valuedAsOf = asset.ValuedAsOf
			}
			var costBasis *USD
			if asset.CostBasisUSD != nil && policy.AllowsFieldGroup(VisibilityFieldOtherAssetCostBasis) {
				cb := *asset.CostBasisUSD
				costBasis = &cb
			}
			custodyNote := ""
			if policy.AllowsFieldGroup(VisibilityFieldOtherAssetCustodyNote) {
				custodyNote = asset.CustodyNote
			}
			docIDs := filterVisibleDocIDs(asset.DocumentRefIDs, visibleDocIDs)
			dir.OtherAssets = append(dir.OtherAssets, ContinuityOtherAsset{
				ID:             asset.ID,
				Kind:           asset.Kind,
				Name:           asset.Name,
				Valuation:      val,
				ValuedAsOf:     valuedAsOf,
				CostBasisUSD:   costBasis,
				CustodyNote:    custodyNote,
				DocumentRefIDs: docIDs,
			})
		}
		slices.SortFunc(dir.OtherAssets, func(a, b ContinuityOtherAsset) int {
			return strings.Compare(a.ID, b.ID)
		})
	}

	return dir, nil
}

func filterAssetRefsByPolicy(refs []AssetRef, policy *CompiledVisibilityPolicy) []AssetRef {
	if !policy.HasAssetRefFilter() {
		return slices.Clone(refs)
	}
	out := make([]AssetRef, 0, len(refs))
	for _, r := range refs {
		if policy.AllowsAssetRef(r) {
			out = append(out, r)
		}
	}
	return out
}

func filterOwnershipSharesByPolicy(shares []OwnershipShare, policy *CompiledVisibilityPolicy) []OwnershipShare {
	if !policy.HasAssetRefFilter() {
		return slices.Clone(shares)
	}
	out := make([]OwnershipShare, 0, len(shares))
	for _, s := range shares {
		if policy.AllowsAssetRef(s.EntityRef) {
			out = append(out, s)
		}
	}
	return out
}

func projectContinuityProperties(
	items []PropertySummaryItem,
	req ContinuityPacketRequest,
	policy *CompiledVisibilityPolicy,
	visibleNodeIDs map[string]struct{},
) ([]ContinuityPropertySection, map[string]string) {
	out := make([]ContinuityPropertySection, 0, len(items))
	linkedLoanIDs := make(map[string]string)

	allowUtilities := policy.AllowsFieldGroup(VisibilityFieldPropertyUtilities)
	allowBillNotes := policy.AllowsFieldGroup(VisibilityFieldObligationNotes)
	allowLoans := policy.AllowsGraphNodeKind(GraphNodeLoan) && policy.AllowsDomain("lender-loan")
	allowLoanBalances := allowLoans && policy.AllowsFieldGroup(VisibilityFieldLoanFinancials)
	allowTitling := policy.AllowsGraphEdgeKind(GraphEdgeOwnership)
	allowBeneficiaries := policy.AllowsDomain("ownership-edge") && policy.AllowsGraphEdgeKind(GraphEdgeBeneficiary)
	allowEntities := policy.AllowsGraphNodeKind(GraphNodeEntity) && policy.AllowsDomain("household-entity")

	for _, item := range items {
		if item.Property.PurchaseDate > req.AsOf {
			continue
		}
		propRef, err := FormatAssetRef(AssetRefProperty, item.Property.ID)
		if err != nil {
			continue
		}
		if _, visible := visibleNodeIDs[propRef.String()]; !visible {
			continue
		}

		for _, m := range item.Mortgages {
			if _, exists := linkedLoanIDs[m.LoanID]; !exists {
				linkedLoanIDs[m.LoanID] = item.Property.ID
			}
		}

		var mv Balance
		if supplied, ok := req.RealEstateMarketValues[item.Property.ID]; ok {
			mv = KnownBalance(supplied)
		}

		var titling *PropertyTitlingSummary
		if item.Titling != nil && allowTitling {
			cp := *item.Titling
			cp.CurrentTitling.HolderRefs = filterAssetRefsByPolicy(item.Titling.CurrentTitling.HolderRefs, policy)
			if cp.CurrentTitling.CustodianRef != "" && policy.HasAssetRefFilter() && !policy.AllowsAssetRef(cp.CurrentTitling.CustodianRef) {
				cp.CurrentTitling.CustodianRef = ""
			}
			cp.TargetTitling.HolderRefs = filterAssetRefsByPolicy(item.Titling.TargetTitling.HolderRefs, policy)
			if cp.TargetTitling.CustodianRef != "" && policy.HasAssetRefFilter() && !policy.AllowsAssetRef(cp.TargetTitling.CustodianRef) {
				cp.TargetTitling.CustodianRef = ""
			}
			cp.Owners = filterOwnershipSharesByPolicy(item.Titling.Owners, policy)
			if !allowBeneficiaries {
				cp.Beneficiaries = BeneficiaryDesignations{}
				allowedEntityRefs := make(map[AssetRef]struct{}, len(cp.Owners)+len(cp.CurrentTitling.HolderRefs)+len(cp.TargetTitling.HolderRefs)+2)
				for _, o := range cp.Owners {
					allowedEntityRefs[o.EntityRef] = struct{}{}
				}
				for _, r := range cp.CurrentTitling.HolderRefs {
					allowedEntityRefs[r] = struct{}{}
				}
				if cp.CurrentTitling.CustodianRef != "" {
					allowedEntityRefs[cp.CurrentTitling.CustodianRef] = struct{}{}
				}
				for _, r := range cp.TargetTitling.HolderRefs {
					allowedEntityRefs[r] = struct{}{}
				}
				if cp.TargetTitling.CustodianRef != "" {
					allowedEntityRefs[cp.TargetTitling.CustodianRef] = struct{}{}
				}
				filteredEntities := make([]HouseholdEntity, 0, len(item.Titling.Entities))
				if allowEntities {
					for _, ent := range item.Titling.Entities {
						if ref, refErr := ent.Ref(); refErr == nil {
							if _, ok := allowedEntityRefs[ref]; ok {
								if !policy.HasAssetRefFilter() || policy.AllowsAssetRef(ref) {
									filteredEntities = append(filteredEntities, ent)
								}
							}
						}
					}
				}
				cp.Entities = filteredEntities
			} else {
				cp.Beneficiaries.Primary = filterOwnershipSharesByPolicy(item.Titling.Beneficiaries.Primary, policy)
				cp.Beneficiaries.Contingent = filterOwnershipSharesByPolicy(item.Titling.Beneficiaries.Contingent, policy)
				if !allowEntities {
					cp.Entities = []HouseholdEntity{}
				} else if policy.HasAssetRefFilter() {
					filteredEntities := make([]HouseholdEntity, 0, len(item.Titling.Entities))
					for _, ent := range item.Titling.Entities {
						if ref, refErr := ent.Ref(); refErr == nil && policy.AllowsAssetRef(ref) {
							filteredEntities = append(filteredEntities, ent)
						}
					}
					cp.Entities = filteredEntities
				} else {
					cp.Entities = slices.Clone(item.Titling.Entities)
				}
			}
			titling = &cp
		}

		mortgages := make([]PropertyMortgageSummary, 0)
		var totalDebt *USD
		var totalEscrow *USD
		if allowLoans {
			for _, m := range item.Mortgages {
				cp := m
				if !allowLoanBalances {
					cp.RemainingDebtUSD = nil
					cp.EscrowBalanceUSD = nil
					cp.MonthlyPIUSD = nil
					cp.ActiveMonthlyPMIUSD = nil
					cp.EscrowDisbursementsYTD = []PropertyEscrowCategoryTotal{}
				} else {
					cp.EscrowDisbursementsYTD = slices.Clone(m.EscrowDisbursementsYTD)
					if cp.EscrowDisbursementsYTD == nil {
						cp.EscrowDisbursementsYTD = []PropertyEscrowCategoryTotal{}
					}
				}
				if !allowUtilities {
					cp.AutopayAccountID = ""
					cp.AutopayAccountStatus = ""
				} else if cp.AutopayAccountID != "" && !policyAllowsPaymentAccountID(policy, cp.AutopayAccountID) {
					cp.AutopayAccountID = ""
					cp.AutopayAccountStatus = ""
				}
				mortgages = append(mortgages, cp)
			}
			if allowLoanBalances {
				td := item.TotalMortgageDebtUSD
				totalDebt = &td
				if item.TotalEscrowBalanceUSD != nil {
					te := *item.TotalEscrowBalanceUSD
					totalEscrow = &te
				}
			}
		}

		bills := make([]PropertyBillSummary, 0)
		costSummary := PropertyRecurringCostSummary{
			CategoryBreakdown: []PropertyBillCategorySummary{},
		}
		plumbing := PropertyPaymentPlumbing{
			Accounts: []PropertyPaymentAccountRef{},
			Cards:    []PropertyPaymentCardRef{},
		}
		if allowUtilities {
			for _, bill := range item.RecurringBills {
				cp := bill
				if !allowBillNotes {
					cp.Notes = ""
				}
				if cp.PaymentMethodRef != "" {
					if acctID, ok := strings.CutPrefix(cp.PaymentMethodRef, "account:"); ok && acctID != "" {
						if !policyAllowsPaymentAccountID(policy, acctID) {
							cp.PaymentMethodRef = ""
						}
					}
				}
				if bill.Autopay != nil {
					v := *bill.Autopay
					cp.Autopay = &v
				}
				if bill.ResolvedPaymentAccount != nil {
					if policyAllowsPaymentAccountID(policy, bill.ResolvedPaymentAccount.AccountID) {
						acc := *bill.ResolvedPaymentAccount
						cp.ResolvedPaymentAccount = &acc
					} else {
						cp.ResolvedPaymentAccount = nil
					}
				}
				if bill.ResolvedCard != nil {
					card := *bill.ResolvedCard
					if card.AutopayAccountID != "" && !policyAllowsPaymentAccountID(policy, card.AutopayAccountID) {
						card.AutopayAccountID = ""
					}
					if policy.HasAssetRefFilter() {
						if card.PrimaryHolderEntityRef != "" {
							if ref, err := ParseAssetRef(card.PrimaryHolderEntityRef); err != nil || !policy.AllowsAssetRef(ref) {
								card.PrimaryHolderEntityRef = ""
							}
						}
						var allowedAuth []string
						for _, rawRef := range bill.ResolvedCard.AuthorizedUserEntityRefs {
							if ref, err := ParseAssetRef(rawRef); err == nil && policy.AllowsAssetRef(ref) {
								allowedAuth = append(allowedAuth, rawRef)
							}
						}
						card.AuthorizedUserEntityRefs = allowedAuth
					} else {
						card.AuthorizedUserEntityRefs = slices.Clone(bill.ResolvedCard.AuthorizedUserEntityRefs)
					}
					cp.ResolvedCard = &card
				}
				bills = append(bills, cp)
			}
			costSummary = item.RecurringCostSummary
			costSummary.CategoryBreakdown = slices.Clone(item.RecurringCostSummary.CategoryBreakdown)
			if costSummary.CategoryBreakdown == nil {
				costSummary.CategoryBreakdown = []PropertyBillCategorySummary{}
			}
			plumbing.Accounts = make([]PropertyPaymentAccountRef, 0, len(item.PaymentPlumbing.Accounts))
			for _, acc := range item.PaymentPlumbing.Accounts {
				if policyAllowsPaymentAccountID(policy, acc.AccountID) {
					plumbing.Accounts = append(plumbing.Accounts, acc)
				}
			}
			plumbing.Cards = make([]PropertyPaymentCardRef, 0, len(item.PaymentPlumbing.Cards))
			for _, c := range item.PaymentPlumbing.Cards {
				cp := c
				if cp.AutopayAccountID != "" && !policyAllowsPaymentAccountID(policy, cp.AutopayAccountID) {
					cp.AutopayAccountID = ""
				}
				if policy.HasAssetRefFilter() {
					if cp.PrimaryHolderEntityRef != "" {
						if ref, err := ParseAssetRef(cp.PrimaryHolderEntityRef); err != nil || !policy.AllowsAssetRef(ref) {
							cp.PrimaryHolderEntityRef = ""
						}
					}
					var allowedAuth []string
					for _, rawRef := range c.AuthorizedUserEntityRefs {
						if ref, err := ParseAssetRef(rawRef); err == nil && policy.AllowsAssetRef(ref) {
							allowedAuth = append(allowedAuth, rawRef)
						}
					}
					cp.AuthorizedUserEntityRefs = allowedAuth
				} else {
					cp.AuthorizedUserEntityRefs = slices.Clone(c.AuthorizedUserEntityRefs)
				}
				plumbing.Cards = append(plumbing.Cards, cp)
			}
		}

		gaps := make([]PropertyGap, 0)
		for _, gap := range item.Completeness.Gaps {
			if !policyAllowsPropertyGap(policy, gap.Code) {
				continue
			}
			if policy.HasAssetRefFilter() && gap.SubjectRef != "" {
				if ref, err := ParseAssetRef(gap.SubjectRef); err == nil && !policy.AllowsAssetRef(ref) {
					continue
				}
			}
			gaps = append(gaps, gap)
		}

		out = append(out, ContinuityPropertySection{
			Property:              item.Property,
			MarketValue:           mv,
			Titling:               titling,
			Mortgages:             mortgages,
			TotalMortgageDebtUSD:  totalDebt,
			TotalEscrowBalanceUSD: totalEscrow,
			RecurringBills:        bills,
			RecurringCostSummary:  costSummary,
			PaymentPlumbing:       plumbing,
			Gaps:                  gaps,
		})
	}

	slices.SortFunc(out, func(a, b ContinuityPropertySection) int {
		return strings.Compare(a.Property.ID, b.Property.ID)
	})
	return out, linkedLoanIDs
}

func policyAllowsPropertyGap(policy *CompiledVisibilityPolicy, code PropertyGapCode) bool {
	if policy == nil {
		return false
	}
	switch code {
	case PropertyGapMissingDeed, PropertyGapUnverifiedDeed:
		return policy.AllowsDomain("document-ref") && policy.AllowsDocumentRef(DocumentKindDeed, "")
	case PropertyGapMissingOwnershipEdge, PropertyGapUnverifiedTitle:
		return policy.AllowsHealthFlagCategory(GraphFlagCategoryOwnership) && policy.AllowsDomain("ownership-edge")
	case PropertyGapPendingTrustRetitling:
		return policy.AllowsDomain("ownership-edge") && policy.AllowsGraphEdgeKind(GraphEdgeTrustFunding)
	case PropertyGapMissingImprovementReceipts, PropertyGapUnverifiedImprovementReceipts:
		return policy.AllowsFieldGroup(VisibilityFieldPropertyCostBasis)
	case PropertyGapMissingMortgageAutopay, PropertyGapUnconfiguredBillAutopay, PropertyGapMissingCardAutopay:
		return policy.AllowsFieldGroup(VisibilityFieldPropertyUtilities)
	case PropertyGapArchivedLinkedLoan, PropertyGapLoanNotOpenAsOf:
		return policy.AllowsGraphNodeKind(GraphNodeLoan) && policy.AllowsDomain("lender-loan")
	default:
		return false
	}
}

func buildContinuityPoliciesTx(
	ctx context.Context,
	tx household.Reader,
	asOf string,
	policy *CompiledVisibilityPolicy,
	entities map[AssetRef]HouseholdEntity,
	visibleNodeIDs map[string]struct{},
	visibleDocIDs map[string]struct{},
) ([]ContinuityInsurancePolicy, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !policy.AllowsGraphNodeKind(GraphNodePolicy) || !policy.AllowsDomain("insurance-policy") {
		return []ContinuityInsurancePolicy{}, nil
	}
	policiesAsOf, _, _, err := loadRiskPoliciesAsOfTx(tx, asOf)
	if err != nil {
		return nil, err
	}

	allowPolicyNum := policy.AllowsFieldGroup(VisibilityFieldInsurancePolicyNumber)
	allowBeneficiaries := policy.AllowsGraphEdgeKind(GraphEdgeBeneficiary)
	allowUtilities := policy.AllowsFieldGroup(VisibilityFieldPropertyUtilities)
	allowEntities := policy.AllowsGraphNodeKind(GraphNodeEntity) && policy.AllowsDomain("household-entity")

	allowEntityID := func(entityID string) bool {
		if entityID == "" || !allowEntities {
			return false
		}
		if !policy.HasAssetRefFilter() {
			return true
		}
		ref, err := FormatAssetRef(AssetRefEntity, entityID)
		return err == nil && policy.AllowsAssetRef(ref)
	}

	resolveEntityName := func(entityID string) string {
		if ref, err := FormatAssetRef(AssetRefEntity, entityID); err == nil {
			if ent, ok := entities[ref]; ok {
				return ent.DisplayName
			}
		}
		return ""
	}

	out := make([]ContinuityInsurancePolicy, 0, len(policiesAsOf))
	for _, pol := range policiesAsOf {
		if policy.HasAssetRefFilter() {
			polRef, err := pol.Ref()
			if err != nil || !policy.AllowsAssetRef(polRef) {
				continue
			}
		}
		status := "active"
		if isInsurancePolicyExpired(pol, asOf) {
			status = "expired"
		}
		insuredID := ""
		insuredName := ""
		if allowEntityID(pol.InsuredEntityID) {
			insuredID = pol.InsuredEntityID
			insuredName = resolveEntityName(pol.InsuredEntityID)
		}
		ownerID := ""
		ownerName := ""
		if allowEntityID(pol.OwnerEntityID) {
			ownerID = pol.OwnerEntityID
			ownerName = resolveEntityName(pol.OwnerEntityID)
		}
		row := ContinuityInsurancePolicy{
			ID:                pol.ID,
			Kind:              pol.Kind,
			Carrier:           pol.Carrier,
			EmployerSponsored: pol.EmployerSponsored,
			Status:            status,
			InsuredEntityID:   insuredID,
			InsuredEntityName: insuredName,
			OwnerEntityID:     ownerID,
			OwnerEntityName:   ownerName,
			CoverageAmountUSD: pol.CoverageAmount,
			DeductibleUSD:     pol.Deductible,
			AnnualPremiumUSD:  pol.AnnualPremium,
			RenewalDate:       pol.RenewalDate,
			TermEndDate:       pol.TermEndDate,
			DocumentRefIDs:    filterVisibleDocIDs(pol.DocumentRefIDs, visibleDocIDs),
		}
		if allowPolicyNum {
			row.PolicyNumber = pol.PolicyNumber
		}
		if pol.EmployerSponsored {
			row.PortabilityWarning = ContinuityEmployerPortabilityWarning
		}
		if pol.LinkedAssetRef != "" {
			if _, ok := visibleNodeIDs[pol.LinkedAssetRef]; ok {
				row.LinkedAssetRef = pol.LinkedAssetRef
			}
		}
		if allowUtilities && pol.LinkedExpenseID != "" {
			row.LinkedExpenseID = pol.LinkedExpenseID
		}
		if allowBeneficiaries && pol.Beneficiaries != nil {
			ben := &ContinuityPolicyBeneficiaries{}
			for _, share := range pol.Beneficiaries.Primary {
				if policy.HasAssetRefFilter() {
					if ref, err := FormatAssetRef(AssetRefEntity, share.EntityID); err != nil || !policy.AllowsAssetRef(ref) {
						continue
					}
				}
				ben.Primary = append(ben.Primary, ContinuityBeneficiaryShare{
					EntityID:    share.EntityID,
					DisplayName: resolveEntityName(share.EntityID),
					Bps:         share.Bps,
				})
			}
			slices.SortFunc(ben.Primary, func(a, b ContinuityBeneficiaryShare) int {
				return strings.Compare(a.EntityID, b.EntityID)
			})
			for _, share := range pol.Beneficiaries.Contingent {
				if policy.HasAssetRefFilter() {
					if ref, err := FormatAssetRef(AssetRefEntity, share.EntityID); err != nil || !policy.AllowsAssetRef(ref) {
						continue
					}
				}
				ben.Contingent = append(ben.Contingent, ContinuityBeneficiaryShare{
					EntityID:    share.EntityID,
					DisplayName: resolveEntityName(share.EntityID),
					Bps:         share.Bps,
				})
			}
			slices.SortFunc(ben.Contingent, func(a, b ContinuityBeneficiaryShare) int {
				return strings.Compare(a.EntityID, b.EntityID)
			})
			row.Beneficiaries = ben
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b ContinuityInsurancePolicy) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func continuityInstrumentKindOrder(kind EstateInstrumentKind) int {
	switch kind {
	case EstateInstrumentRevocableTrust:
		return 0
	case EstateInstrumentIrrevocableTrust:
		return 1
	case EstateInstrumentWill:
		return 2
	case EstateInstrumentFinPOA:
		return 3
	case EstateInstrumentMedPOA:
		return 4
	default:
		return 9
	}
}

func buildContinuityFiduciariesTx(
	ctx context.Context,
	tx household.Reader,
	asOf string,
	policy *CompiledVisibilityPolicy,
	entities map[AssetRef]HouseholdEntity,
	visibleNodeIDs map[string]struct{},
) ([]ContinuityFiduciaryInstrument, error) {
	if !policy.AllowsGraphNodeKind(GraphNodeEstateInstrument) || !policy.AllowsDomain("estate-instrument") {
		return []ContinuityFiduciaryInstrument{}, nil
	}
	instruments, err := loadEstateInstrumentsAsOf(ctx, tx, asOf)
	if err != nil {
		return nil, err
	}
	allowAppointments := policy.AllowsFieldGroup(VisibilityFieldEstateAppointments)

	out := make([]ContinuityFiduciaryInstrument, 0, len(instruments))
	for _, inst := range instruments {
		if !policy.AllowsEstateInstrument(inst.Kind) {
			continue
		}
		instNodeID, err := FormatGraphNodeID(GraphNodeEstateInstrument, inst.ID)
		if err != nil {
			return nil, err
		}
		if _, visible := visibleNodeIDs[instNodeID]; !visible {
			continue
		}
		subjects := make([]ContinuityFiduciarySubject, 0, len(inst.SubjectRefs))
		for _, subRef := range inst.SubjectRefs {
			if policy.HasAssetRefFilter() && !policy.AllowsAssetRef(subRef) {
				continue
			}
			subjects = append(subjects, ContinuityFiduciarySubject{
				EntityRef:   subRef,
				DisplayName: entities[subRef].DisplayName,
			})
		}
		slices.SortFunc(subjects, func(a, b ContinuityFiduciarySubject) int {
			return strings.Compare(string(a.EntityRef), string(b.EntityRef))
		})

		appts := make([]ContinuityFiduciaryAppointment, 0)
		if allowAppointments {
			for _, appt := range inst.Appointments {
				if policy.HasAssetRefFilter() && !policy.AllowsAssetRef(appt.EntityRef) {
					continue
				}
				wardRef := appt.WardRef
				wardName := ""
				if wardRef != "" {
					if policy.HasAssetRefFilter() && !policy.AllowsAssetRef(wardRef) {
						wardRef = ""
					} else {
						wardName = entities[wardRef].DisplayName
					}
				}
				row := ContinuityFiduciaryAppointment{
					Role:            appt.Role,
					Priority:        appt.Priority,
					EntityRef:       appt.EntityRef,
					DisplayName:     entities[appt.EntityRef].DisplayName,
					WardRef:         wardRef,
					WardDisplayName: wardName,
				}
				appts = append(appts, row)
			}
			slices.SortFunc(appts, func(a, b ContinuityFiduciaryAppointment) int {
				return cmp.Or(
					cmp.Compare(a.Priority, b.Priority),
					strings.Compare(string(a.Role), string(b.Role)),
					strings.Compare(string(a.EntityRef), string(b.EntityRef)),
					strings.Compare(string(a.WardRef), string(b.WardRef)),
				)
			})
		}

		out = append(out, ContinuityFiduciaryInstrument{
			ID:           inst.ID,
			Kind:         inst.Kind,
			Label:        formatEstateInstrumentNodeLabel(inst, entities),
			Subjects:     subjects,
			Appointments: appts,
		})
	}
	slices.SortFunc(out, func(a, b ContinuityFiduciaryInstrument) int {
		return cmp.Or(
			cmp.Compare(continuityInstrumentKindOrder(a.Kind), continuityInstrumentKindOrder(b.Kind)),
			strings.Compare(a.ID, b.ID),
		)
	})
	return out, nil
}

func buildContinuityDocumentsTx(
	ctx context.Context,
	tx household.Reader,
	asOf string,
	endOfAsOfDay time.Time,
	policy *CompiledVisibilityPolicy,
	visibleRefs map[AssetRef]struct{},
) ([]ContinuityDocumentEntry, map[string]struct{}, error) {
	if !policy.AllowsGraphNodeKind(GraphNodeDocument) || !policy.AllowsDomain("document-ref") {
		return []ContinuityDocumentEntry{}, map[string]struct{}{}, nil
	}
	eligibleDocs, err := loadEligibleCheckDocuments(ctx, tx, asOf, endOfAsOfDay)
	if err != nil {
		return nil, nil, err
	}
	out := make([]ContinuityDocumentEntry, 0, len(eligibleDocs))
	visibleDocIDs := make(map[string]struct{}, len(eligibleDocs))
	for _, entry := range eligibleDocs {
		proj, ok := RedactDocumentRefWithPolicy(entry.doc, policy, visibleRefs)
		if !ok {
			continue
		}
		if _, dup := visibleDocIDs[proj.ID]; dup {
			continue
		}
		visibleDocIDs[proj.ID] = struct{}{}
		out = append(out, ContinuityDocumentEntry{
			ID:            proj.ID,
			Kind:          proj.Kind,
			Title:         proj.Title,
			URI:           proj.URI,
			SHA256:        proj.SHA256,
			EffectiveDate: proj.EffectiveDate,
			ExpiresOn:     proj.ExpiresOn,
			VerifiedAt:    proj.VerifiedAt,
			TaxYear:       proj.TaxYear,
			POAType:       proj.POAType,
			LinkedRefs:    proj.LinkedRefs,
			Status:        classifyEvaluatedDocStatus(entry),
		})
	}
	slices.SortFunc(out, func(a, b ContinuityDocumentEntry) int {
		return cmp.Or(
			strings.Compare(string(a.Kind), string(b.Kind)),
			strings.Compare(a.ID, b.ID),
		)
	})
	return out, visibleDocIDs, nil
}

func buildContinuityContactsTx(
	ctx context.Context,
	tx household.Reader,
	asOf string,
	policy *CompiledVisibilityPolicy,
	visibleRefs map[AssetRef]struct{},
) ([]ProjectedAdvisorContact, error) {
	if !policy.AllowsGraphNodeKind(GraphNodeContact) || !policy.AllowsDomain("advisor-contact") {
		return []ProjectedAdvisorContact{}, nil
	}
	contacts, err := loadAdvisorContactsAsOf(ctx, tx, asOf)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectedAdvisorContact, 0, len(contacts))
	for _, contact := range contacts {
		proj, ok := RedactAdvisorContactWithPolicy(contact, policy, visibleRefs)
		if !ok {
			continue
		}
		out = append(out, proj)
	}
	slices.SortFunc(out, func(a, b ProjectedAdvisorContact) int {
		return cmp.Or(
			strings.Compare(string(a.Role), string(b.Role)),
			strings.Compare(a.ID, b.ID),
		)
	})
	return out, nil
}

func filterVisibleDocIDs(docIDs []string, visibleDocIDs map[string]struct{}) []string {
	if len(docIDs) == 0 || len(visibleDocIDs) == 0 {
		return nil
	}
	out := make([]string, 0, len(docIDs))
	for _, id := range docIDs {
		if _, ok := visibleDocIDs[id]; ok {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	out = slices.Compact(out)
	return slices.Clip(out)
}
