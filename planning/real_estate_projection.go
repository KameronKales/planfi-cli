package planning

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const (
	realEstateSupportedTaxYear = 2026

	// IRS Pub. 527 residential rental property MACRS recovery period: 27.5 years = 330 months.
	residentialMACRSRecoveryMonths int64 = 330

	// IRC §121(b)(1)-(2) principal residence gain exclusion caps.
	section121CapSingleCents int64 = 25_000_000 // $250,000.00 (single & head_of_household)
	section121CapMFJCents    int64 = 50_000_000 // $500,000.00 (married_joint)

	// IRC §1(h)(1)(E) maximum federal rate on unrecaptured §1250 gain (25%).
	unrecaptured1250MaxRateBps int64 = 2500
)

var realEstateExclusions = []string{
	"capital_loss_deduction_limit",
	"commercial_39yr_macrs",
	"cost_segregation",
	"itemized_deductions",
	"passive_loss_469",
	"section_1031_exchange",
	"section_121_nonqualified_use",
	"section_121_partial_exclusion",
	"state_tax",
}

var realEstateExclusionMessages = map[string]string{
	"capital_loss_deduction_limit":  "IRC §1211(b) capital-loss ordinary-income deduction limits and carryforwards are excluded from project-real-estate.",
	"commercial_39yr_macrs":         "Commercial 39-year nonresidential MACRS depreciation is excluded from project-real-estate; only 27.5-year residential rental MACRS is modeled.",
	"cost_segregation":              "Cost segregation component depreciation (5/7/15-year bonus or accelerated schedules) is excluded from project-real-estate.",
	"itemized_deductions":           "Itemized deductions and SALT limitations are excluded from project-real-estate.",
	"passive_loss_469":              "IRC §469 suspended passive-activity loss carryforwards and release on disposition are excluded from project-real-estate.",
	"section_1031_exchange":         "IRC §1031 like-kind exchange gain deferral and basis rollover are excluded from project-real-estate.",
	"section_121_nonqualified_use":  "IRC §121(b)(5) post-2008 nonqualified-use gain proration (rental or non-residence use prior to primary-residence occupancy) is excluded from project-real-estate.",
	"section_121_partial_exclusion": "IRC §121(c) reduced maximum exclusions (job change, health, or unforeseen circumstances) are excluded from project-real-estate.",
	"state_tax":                     "State and local income, capital-gains, or real estate transfer taxes are excluded from project-real-estate.",
}

// RealEstateTaxContext supplies 2026 federal tax context for a real estate
// sale projection before the modeled disposition.
type RealEstateTaxContext struct {
	TaxYear                       int    `json:"taxYear"`
	FilingStatus                  string `json:"filingStatus"`
	BaselineOrdinaryTaxableIncome USD    `json:"baselineOrdinaryTaxableIncome"`
	BaselineMAGI                  *USD   `json:"baselineMagi,omitempty"`
}

func (c *RealEstateTaxContext) UnmarshalJSON(raw []byte) error {
	type wire RealEstateTaxContext
	return contractjson.Object(raw, (*wire)(c))
}

// RealEstateSaleEvent specifies the disposition date, gross sale price, and
// selling expenses for a real estate sale projection.
type RealEstateSaleEvent struct {
	SaleDate          string `json:"saleDate"`
	GrossSaleProceeds USD    `json:"grossSaleProceeds"`
	SellingCosts      USD    `json:"sellingCosts,omitempty"`
}

func (e *RealEstateSaleEvent) UnmarshalJSON(raw []byte) error {
	var wire struct {
		SaleDate          *string `json:"saleDate"`
		GrossSaleProceeds USD     `json:"grossSaleProceeds"`
		SellingCosts      USD     `json:"sellingCosts,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	saleDate := ""
	if wire.SaleDate != nil {
		if strings.TrimSpace(*wire.SaleDate) == "" {
			return contractjson.At("saleDate", errors.New("saleDate must be a valid YYYY-MM-DD date"))
		}
		saleDate = *wire.SaleDate
	}
	*e = RealEstateSaleEvent{
		SaleDate:          saleDate,
		GrossSaleProceeds: wire.GrossSaleProceeds,
		SellingCosts:      wire.SellingCosts,
	}
	return nil
}

// RealEstateProjectionRequest projects 2026 federal real estate tax and net
// sale proceeds for either a saved household property (PropertyID) or an
// inline property (Property), with optional inline LoanPayoffBalance when no
// linked LenderLoan is attached.
type RealEstateProjectionRequest struct {
	PropertyID            string               `json:"propertyId,omitempty"`
	Property              *RealEstateProperty  `json:"property,omitempty"`
	LoanPayoffBalance     *USD                 `json:"loanPayoffBalance,omitempty"`
	TaxContext            RealEstateTaxContext `json:"taxContext"`
	Sale                  RealEstateSaleEvent  `json:"sale"`
	RequiredTaxTreatments []string             `json:"requiredTaxTreatments,omitempty"`
}

func (q *RealEstateProjectionRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		PropertyID            *string              `json:"propertyId,omitempty"`
		Property              *RealEstateProperty  `json:"property,omitempty"`
		LoanPayoffBalance     *USD                 `json:"loanPayoffBalance,omitempty"`
		TaxContext            RealEstateTaxContext `json:"taxContext"`
		Sale                  RealEstateSaleEvent  `json:"sale"`
		RequiredTaxTreatments []string             `json:"requiredTaxTreatments,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	propertyID := ""
	if wire.PropertyID != nil {
		if strings.TrimSpace(*wire.PropertyID) == "" {
			return contractjson.At("propertyId", errors.New("propertyId must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
		}
		propertyID = *wire.PropertyID
	}
	*q = RealEstateProjectionRequest{
		PropertyID:            propertyID,
		Property:              wire.Property,
		LoanPayoffBalance:     wire.LoanPayoffBalance,
		TaxContext:            wire.TaxContext,
		Sale:                  wire.Sale,
		RequiredTaxTreatments: wire.RequiredTaxTreatments,
	}
	return nil
}

// RealEstateIssue reports a fail-closed unsupported statutory boundary or
// missing required input preventing real estate projection completion.
type RealEstateIssue struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

func (i *RealEstateIssue) UnmarshalJSON(raw []byte) error {
	type wire RealEstateIssue
	return contractjson.Object(raw, (*wire)(i))
}

// RealEstateSaleProjection reports exact integer-cent basis, 27.5-year MACRS
// depreciation, IRC §121 exclusion, unrecaptured §1250 gain/recapture tax,
// capital gains tax, IRC §1411 NIIT, loan payoff, and net sale proceeds.
// Emitted only when RealEstateProjectionResult.Status == "complete".
type RealEstateSaleProjection struct {
	SaleDate                string `json:"saleDate"`
	GrossSaleProceeds       USD    `json:"grossSaleProceeds"`
	SellingCosts            USD    `json:"sellingCosts"`
	TotalBasis              USD    `json:"totalBasis"`
	BuildingClosingCosts    USD    `json:"buildingClosingCosts"`
	DepreciableBasis        USD    `json:"depreciableBasis"`
	DepreciationMonths      int    `json:"depreciationMonths"`
	AccumulatedDepreciation USD    `json:"accumulatedDepreciation"`
	AdjustedBasis           USD    `json:"adjustedBasis"`
	RealizedGain            USD    `json:"realizedGain"`
	Section121Eligible      bool   `json:"section121Eligible"`
	Section121ExclusionCap  USD    `json:"section121ExclusionCap"`
	Section121Exclusion     USD    `json:"section121Exclusion"`
	Unrecaptured1250Gain    USD    `json:"unrecaptured1250Gain"`
	TaxableCapitalGain      USD    `json:"taxableCapitalGain"`
	CapitalGainTerm         string `json:"capitalGainTerm"`
	RecaptureTax            USD    `json:"recaptureTax"`
	FederalCapitalGainsTax  USD    `json:"federalCapitalGainsTax"`
	NIITTax                 USD    `json:"niitTax"`
	TotalFederalTax         USD    `json:"totalFederalTax"`
	LinkedLoanPayoff        USD    `json:"linkedLoanPayoff"`
	NetSaleProceeds         USD    `json:"netSaleProceeds"`
}

// RealEstateProjectionResult reports the read-only 2026 federal real estate
// tax and net-proceeds projection. Numeric projection payloads are emitted
// only when Status == "complete".
type RealEstateProjectionResult struct {
	Status           string                    `json:"status"`
	RulesVersion     string                    `json:"rulesVersion"`
	TaxYear          int                       `json:"taxYear"`
	FilingStatus     string                    `json:"filingStatus"`
	PropertyID       string                    `json:"propertyId"`
	PropertyRevision *int64                    `json:"propertyRevision,omitempty"`
	PropertyKind     string                    `json:"propertyKind"`
	LenderLoanID     string                    `json:"lenderLoanId,omitempty"`
	Issues           []RealEstateIssue         `json:"issues"`
	Exclusions       []string                  `json:"exclusions"`
	Projection       *RealEstateSaleProjection `json:"projection,omitempty"`
}

// ProjectRealEstate computes a standalone read-only 2026 federal real estate
// tax and net-proceeds projection from an inline property without opening a
// household store.
func ProjectRealEstate(ctx context.Context, req RealEstateProjectionRequest) (RealEstateProjectionResult, error) {
	if err := ctx.Err(); err != nil {
		return RealEstateProjectionResult{}, err
	}
	if req.PropertyID != "" && req.Property != nil {
		return RealEstateProjectionResult{}, contractjson.At("propertyId", errors.New("supply either propertyId or property, not both"))
	}
	if req.PropertyID != "" {
		return RealEstateProjectionResult{}, contractjson.At("propertyId", errors.New("propertyId lookup requires a Household; use (*Household).ProjectRealEstate"))
	}
	if req.Property == nil {
		return RealEstateProjectionResult{}, contractjson.At("property", errors.New("supply either property or propertyId"))
	}
	prop, err := normalizeAndValidateRealEstateProperty(*req.Property)
	if err != nil {
		return RealEstateProjectionResult{}, contractjson.At("property", err)
	}
	if req.LoanPayoffBalance != nil && req.LoanPayoffBalance.Cents() < 0 {
		return RealEstateProjectionResult{}, contractjson.At("loanPayoffBalance", errors.New("loanPayoffBalance must be nonnegative"))
	}
	if prop.LenderLoanID != "" {
		if req.LoanPayoffBalance != nil {
			return RealEstateProjectionResult{}, contractjson.At("loanPayoffBalance", errors.New("cannot supply loanPayoffBalance when property.lenderLoanId is set"))
		}
		return RealEstateProjectionResult{}, contractjson.At("property", contractjson.At("lenderLoanId", errors.New("lenderLoanId lookup requires a Household; use (*Household).ProjectRealEstate or omit lenderLoanId and supply loanPayoffBalance")))
	}
	var payoff USD
	if req.LoanPayoffBalance != nil {
		payoff = *req.LoanPayoffBalance
	}
	return projectRealEstateCore(req, prop, nil, "", payoff)
}

// ProjectRealEstate computes a read-only 2026 federal real estate tax and
// net-proceeds projection from either a saved household property (resolving
// any linked LenderLoan payoff as of saleDate in a single read-only View
// transaction) or an inline property.
func (h *Household) ProjectRealEstate(ctx context.Context, req RealEstateProjectionRequest) (RealEstateProjectionResult, error) {
	if err := ctx.Err(); err != nil {
		return RealEstateProjectionResult{}, err
	}
	if req.PropertyID != "" && req.Property != nil {
		return RealEstateProjectionResult{}, contractjson.At("propertyId", errors.New("supply either propertyId or property, not both"))
	}
	if req.PropertyID == "" && req.Property == nil {
		return RealEstateProjectionResult{}, contractjson.At("property", errors.New("supply either property or propertyId"))
	}
	if req.LoanPayoffBalance != nil && req.LoanPayoffBalance.Cents() < 0 {
		return RealEstateProjectionResult{}, contractjson.At("loanPayoffBalance", errors.New("loanPayoffBalance must be nonnegative"))
	}

	if req.Property != nil {
		prop, err := normalizeAndValidateRealEstateProperty(*req.Property)
		if err != nil {
			return RealEstateProjectionResult{}, contractjson.At("property", err)
		}
		if prop.LenderLoanID == "" {
			var payoff USD
			if req.LoanPayoffBalance != nil {
				payoff = *req.LoanPayoffBalance
			}
			return projectRealEstateCore(req, prop, nil, "", payoff)
		}
		if req.LoanPayoffBalance != nil {
			return RealEstateProjectionResult{}, contractjson.At("loanPayoffBalance", errors.New("cannot supply loanPayoffBalance when property.lenderLoanId is set"))
		}
		if err := validateRealEstatePreStoreInputs(req, prop); err != nil {
			return RealEstateProjectionResult{}, err
		}
		if h == nil || h.db == nil {
			return RealEstateProjectionResult{}, contractjson.At("property", contractjson.At("lenderLoanId", errors.New("household store is required to resolve lenderLoanId")))
		}
		payoff, err := transaction(ctx, h.db.View, func(tx household.Reader) (USD, error) {
			return resolveLinkedLoanPayoffInTx(ctx, tx, prop.LenderLoanID, req.Sale.SaleDate, true)
		})
		if err != nil {
			return RealEstateProjectionResult{}, err
		}
		return projectRealEstateCore(req, prop, nil, prop.LenderLoanID, payoff)
	}

	if !equitySlugRe.MatchString(req.PropertyID) {
		return RealEstateProjectionResult{}, contractjson.At("propertyId", errors.New("propertyId must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	if h == nil || h.db == nil {
		return RealEstateProjectionResult{}, contractjson.At("propertyId", errors.New("household store is required to resolve propertyId"))
	}
	if err := validateRealEstateRequestBasics(req); err != nil {
		return RealEstateProjectionResult{}, err
	}

	type loadedState struct {
		rec          RealEstatePropertyRecord
		lenderLoanID string
		loanPayoff   USD
	}
	loaded, err := transaction(ctx, h.db.View, func(tx household.Reader) (loadedState, error) {
		rec, err := readRealEstateProperty(tx, req.PropertyID)
		if err != nil {
			return loadedState{}, err
		}
		if err := validateRealEstateSaleAgainstProperty(req.Sale, rec.Property, req.TaxContext.TaxYear); err != nil {
			return loadedState{}, contractjson.At("sale", err)
		}
		if rec.Property.LenderLoanID != "" {
			if req.LoanPayoffBalance != nil {
				return loadedState{}, contractjson.At("loanPayoffBalance", errors.New("cannot supply loanPayoffBalance when the saved property links lenderLoanId"))
			}
			payoff, err := resolveLinkedLoanPayoffInTx(ctx, tx, rec.Property.LenderLoanID, req.Sale.SaleDate, false)
			if err != nil {
				return loadedState{}, err
			}
			return loadedState{rec: rec, lenderLoanID: rec.Property.LenderLoanID, loanPayoff: payoff}, nil
		}
		var payoff USD
		if req.LoanPayoffBalance != nil {
			payoff = *req.LoanPayoffBalance
		}
		return loadedState{rec: rec, loanPayoff: payoff}, nil
	})
	if err != nil {
		return RealEstateProjectionResult{}, err
	}
	rev := loaded.rec.Revision
	return projectRealEstateCore(req, loaded.rec.Property, &rev, loaded.lenderLoanID, loaded.loanPayoff)
}

func resolveLinkedLoanPayoffInTx(ctx context.Context, tx household.Reader, loanID, saleDate string, inlineProperty bool) (USD, error) {
	plan, err := budget.Records(ctx, tx)
	if err != nil {
		return USD{}, err
	}
	loan, err := findLenderLoan(plan, loanID)
	if err != nil {
		return USD{}, err
	}
	if loan.Archived {
		msg := fmt.Errorf("linked lender loan %q is archived and cannot be used for projection", loan.ID)
		if inlineProperty {
			return USD{}, contractjson.At("property", contractjson.At("lenderLoanId", msg))
		}
		return USD{}, contractjson.At("propertyId", msg)
	}
	if saleDate < loan.Date {
		return USD{}, contractjson.At("sale", contractjson.At("saleDate", fmt.Errorf("saleDate %s precedes linked lender loan %q opening date %s", saleDate, loan.ID, loan.Date)))
	}
	_, remaining, err := lenderPrincipalAsOf(plan, loan, saleDate)
	if err != nil {
		return USD{}, err
	}
	return remaining, nil
}

func validateRealEstateRequestBasics(req RealEstateProjectionRequest) error {
	if err := validateRealEstateTaxContext(req.TaxContext); err != nil {
		return contractjson.At("taxContext", err)
	}
	if err := validateRealEstateRequiredTreatments(req.RequiredTaxTreatments); err != nil {
		return err
	}
	if err := validateRealEstateSaleEventBasics(req.Sale, req.TaxContext.TaxYear); err != nil {
		return contractjson.At("sale", err)
	}
	return nil
}

func validateRealEstatePreStoreInputs(req RealEstateProjectionRequest, prop RealEstateProperty) error {
	if err := validateRealEstateRequestBasics(req); err != nil {
		return err
	}
	if err := validateRealEstateSaleAgainstProperty(req.Sale, prop, req.TaxContext.TaxYear); err != nil {
		return contractjson.At("sale", err)
	}
	return nil
}

func validateRealEstateTaxContext(tc RealEstateTaxContext) error {
	if tc.TaxYear < 1900 || tc.TaxYear > 2200 {
		return contractjson.At("taxYear", errors.New("taxYear must be an integer from 1900 to 2200"))
	}
	switch tc.FilingStatus {
	case "single", "married_joint", "head_of_household", "married_separate":
	default:
		return contractjson.At("filingStatus", errors.New("filingStatus must be single, married_joint, head_of_household, or married_separate"))
	}
	if tc.BaselineOrdinaryTaxableIncome.Cents() < 0 {
		return contractjson.At("baselineOrdinaryTaxableIncome", errors.New("baselineOrdinaryTaxableIncome must be nonnegative"))
	}
	if tc.BaselineMAGI != nil && tc.BaselineMAGI.Cents() < 0 {
		return contractjson.At("baselineMagi", errors.New("baselineMagi must be nonnegative"))
	}
	return nil
}

func validateRealEstateRequiredTreatments(treatments []string) error {
	seen := make(map[string]bool, len(treatments))
	for i, code := range treatments {
		if _, ok := realEstateExclusionMessages[code]; !ok {
			return atItem("requiredTaxTreatments", i, fmt.Errorf("unknown required tax treatment %q", code))
		}
		if seen[code] {
			return atItem("requiredTaxTreatments", i, fmt.Errorf("duplicate required tax treatment %q", code))
		}
		seen[code] = true
	}
	return nil
}

func validateRealEstateSaleEventBasics(ev RealEstateSaleEvent, taxYear int) error {
	if ev.SaleDate == "" {
		return contractjson.At("saleDate", errors.New("saleDate is required"))
	}
	saleDate, err := parseStrictISODate(ev.SaleDate)
	if err != nil {
		return contractjson.At("saleDate", err)
	}
	if saleDate.Year() != taxYear {
		return contractjson.At("saleDate", fmt.Errorf("saleDate %s is outside taxYear %d", ev.SaleDate, taxYear))
	}
	if ev.GrossSaleProceeds.Cents() <= 0 {
		return contractjson.At("grossSaleProceeds", errors.New("grossSaleProceeds must be greater than zero"))
	}
	if ev.SellingCosts.Cents() < 0 {
		return contractjson.At("sellingCosts", errors.New("sellingCosts must be nonnegative"))
	}
	if _, err := checkedSub64(ev.GrossSaleProceeds.Cents(), ev.SellingCosts.Cents()); err != nil {
		return contractjson.At("sellingCosts", errors.New("grossSaleProceeds minus sellingCosts overflows signed 64-bit cents"))
	}
	return nil
}

func validateRealEstateSaleAgainstProperty(ev RealEstateSaleEvent, prop RealEstateProperty, taxYear int) error {
	if err := validateRealEstateSaleEventBasics(ev, taxYear); err != nil {
		return err
	}
	if ev.SaleDate < prop.PurchaseDate {
		return contractjson.At("saleDate", fmt.Errorf("saleDate %s cannot precede property purchaseDate %s", ev.SaleDate, prop.PurchaseDate))
	}
	if prop.InServiceDate != "" && ev.SaleDate < prop.InServiceDate {
		return contractjson.At("saleDate", fmt.Errorf("saleDate %s cannot precede property inServiceDate %s", ev.SaleDate, prop.InServiceDate))
	}
	if prop.PrimaryResidenceStartDate != "" && ev.SaleDate < prop.PrimaryResidenceStartDate {
		return contractjson.At("saleDate", fmt.Errorf("saleDate %s cannot precede property primaryResidenceStartDate %s", ev.SaleDate, prop.PrimaryResidenceStartDate))
	}
	return nil
}

func projectRealEstateCore(
	req RealEstateProjectionRequest,
	prop RealEstateProperty,
	propertyRevision *int64,
	lenderLoanID string,
	loanPayoff USD,
) (RealEstateProjectionResult, error) {
	if err := validateRealEstatePreStoreInputs(req, prop); err != nil {
		return RealEstateProjectionResult{}, err
	}

	rulesVersion := specialist.TaxRulesInfo().RulesVersion
	baseResult := RealEstateProjectionResult{
		RulesVersion:     rulesVersion,
		TaxYear:          req.TaxContext.TaxYear,
		FilingStatus:     req.TaxContext.FilingStatus,
		PropertyID:       prop.ID,
		PropertyRevision: propertyRevision,
		PropertyKind:     prop.Kind,
		LenderLoanID:     lenderLoanID,
		Issues:           []RealEstateIssue{},
		Exclusions:       slices.Clone(realEstateExclusions),
	}

	var unsupported []RealEstateIssue
	if req.TaxContext.TaxYear != realEstateSupportedTaxYear {
		unsupported = append(unsupported, RealEstateIssue{
			Code:    "unsupported_tax_year",
			Pointer: "/taxContext/taxYear",
			Message: fmt.Sprintf("tax year %d is not supported; project-real-estate supports %d federal rules (%s)", req.TaxContext.TaxYear, realEstateSupportedTaxYear, rulesVersion),
		})
	}
	if req.TaxContext.FilingStatus == "married_separate" {
		unsupported = append(unsupported, RealEstateIssue{
			Code:    "unsupported_filing_status",
			Pointer: "/taxContext/filingStatus",
			Message: "filingStatus married_separate is not supported in project-real-estate; supply single, married_joint, or head_of_household",
		})
	}
	for i, code := range req.RequiredTaxTreatments {
		unsupported = append(unsupported, RealEstateIssue{
			Code:    "unsupported_tax_treatment",
			Pointer: fmt.Sprintf("/requiredTaxTreatments/%d", i),
			Message: realEstateExclusionMessages[code],
		})
	}
	// IRC §121(b)(5): rental/nonqualified use prior to the end of primary-residence
	// occupancy requires nonqualified-use gain proration, which is excluded.
	// Rental use strictly on or after primaryResidenceEndDate qualifies for the
	// IRC §121(b)(5)(C)(ii)(I) post-residence exception (depreciation remains
	// non-excludable under IRC §121(d)(6)).
	if prop.Kind == "converted_residence" {
		effectivePrimaryEnd := min(prop.PrimaryResidenceEndDate, req.Sale.SaleDate)
		if prop.InServiceDate < effectivePrimaryEnd {
			ptr := "/property/inServiceDate"
			if req.PropertyID != "" {
				ptr = "/propertyId"
			}
			unsupported = append(unsupported, RealEstateIssue{
				Code:    "section_121_nonqualified_use",
				Pointer: ptr,
				Message: fmt.Sprintf("converted_residence inServiceDate %s precedes primaryResidenceEndDate %s; post-2008 IRC §121(b)(5) nonqualified-use proration is unsupported", prop.InServiceDate, effectivePrimaryEnd),
			})
		}
	}
	if len(unsupported) > 0 {
		baseResult.Status = "unsupported"
		baseResult.Issues = unsupported
		return baseResult, nil
	}

	params, err := specialist.LoadFederalTLHTaxParams2026(req.TaxContext.FilingStatus)
	if err != nil {
		return RealEstateProjectionResult{}, err
	}

	// 1. Total basis = purchasePrice + closingCosts + capitalImprovements.
	purchaseAndClosing, err := checkedAdd64(prop.PurchasePrice.Cents(), prop.ClosingCosts.Cents())
	if err != nil {
		return RealEstateProjectionResult{}, contractjson.At("property", contractjson.At("closingCosts", err))
	}
	totalBasisCents, err := checkedAdd64(purchaseAndClosing, prop.CapitalImprovements.Cents())
	if err != nil {
		return RealEstateProjectionResult{}, contractjson.At("property", contractjson.At("capitalImprovements", err))
	}

	// 2. Depreciable basis & IRS Pub. 527 27.5-year residential MACRS mid-month depreciation.
	var (
		buildingClosingCents int64
		depreciableBasis     int64
		depreciationMonths   int
		accumulatedDepr      int64
	)
	if prop.Kind == "rental" || prop.Kind == "converted_residence" {
		buildingPrice, err := checkedSub64(prop.PurchasePrice.Cents(), prop.LandValue.Cents())
		if err != nil {
			return RealEstateProjectionResult{}, contractjson.At("property", contractjson.At("landValue", err))
		}
		if prop.ClosingCosts.Cents() > 0 {
			num := new(big.Int).Mul(big.NewInt(prop.ClosingCosts.Cents()), big.NewInt(buildingPrice))
			den := big.NewInt(prop.PurchasePrice.Cents())
			buildingClosingCents, err = roundHalfAwayFromZero(num, den)
			if err != nil {
				return RealEstateProjectionResult{}, contractjson.At("property", contractjson.At("closingCosts", err))
			}
		}
		bldgPlusClosing, err := checkedAdd64(buildingPrice, buildingClosingCents)
		if err != nil {
			return RealEstateProjectionResult{}, contractjson.At("property", contractjson.At("closingCosts", err))
		}
		depreciableBasis, err = checkedAdd64(bldgPlusClosing, prop.CapitalImprovements.Cents())
		if err != nil {
			return RealEstateProjectionResult{}, contractjson.At("property", contractjson.At("capitalImprovements", err))
		}

		depreciationMonths, err = residentialMACRSMidMonthMonths(prop.InServiceDate, req.Sale.SaleDate)
		if err != nil {
			return RealEstateProjectionResult{}, contractjson.At("sale", contractjson.At("saleDate", err))
		}
		if depreciationMonths > 0 {
			if int64(depreciationMonths) >= residentialMACRSRecoveryMonths {
				accumulatedDepr = depreciableBasis
			} else {
				num := new(big.Int).Mul(big.NewInt(depreciableBasis), big.NewInt(int64(depreciationMonths)))
				den := big.NewInt(residentialMACRSRecoveryMonths)
				depr, err := roundHalfAwayFromZero(num, den)
				if err != nil {
					return RealEstateProjectionResult{}, contractjson.At("property", contractjson.At("purchasePrice", err))
				}
				accumulatedDepr = min(depreciableBasis, depr)
			}
		}
	}

	adjustedBasisCents, err := checkedSub64(totalBasisCents, accumulatedDepr)
	if err != nil {
		return RealEstateProjectionResult{}, contractjson.At("property", contractjson.At("purchasePrice", err))
	}

	// 3. Amount realized & realized gain/loss.
	amountRealizedCents, err := checkedSub64(req.Sale.GrossSaleProceeds.Cents(), req.Sale.SellingCosts.Cents())
	if err != nil {
		return RealEstateProjectionResult{}, contractjson.At("sale", contractjson.At("sellingCosts", err))
	}
	realizedGainCents, err := checkedSub64(amountRealizedCents, adjustedBasisCents)
	if err != nil {
		return RealEstateProjectionResult{}, contractjson.At("sale", contractjson.At("grossSaleProceeds", err))
	}

	// 4. Holding period (long_term iff strictly > 1 calendar year per Rev. Rul. 66-5).
	purchaseAnniv1, err := calendarAnniversary(prop.PurchaseDate, 1)
	if err != nil {
		return RealEstateProjectionResult{}, contractjson.At("property", contractjson.At("purchaseDate", err))
	}
	capitalGainTerm := "short_term"
	if req.Sale.SaleDate > purchaseAnniv1 {
		capitalGainTerm = "long_term"
	}

	// 5. IRC §121 2-of-5-year eligibility & cap.
	sec121Eligible, err := isSection121Eligible(prop, req.Sale.SaleDate)
	if err != nil {
		return RealEstateProjectionResult{}, contractjson.At("sale", contractjson.At("saleDate", err))
	}
	var sec121CapCents int64
	if sec121Eligible {
		switch req.TaxContext.FilingStatus {
		case "married_joint":
			sec121CapCents = section121CapMFJCents
		case "single", "head_of_household":
			sec121CapCents = section121CapSingleCents
		}
	}

	// 6. Unrecaptured §1250 gain, §121 exclusion (§121(d)(6) carveout), taxable capital gain.
	var (
		unrecaptured1250Cents   int64
		sec121ExclusionCents    int64
		taxableCapitalGainCents int64
	)
	if realizedGainCents > 0 {
		unrecaptured1250Cents = min(realizedGainCents, accumulatedDepr)
		remainingAppreciation, err := checkedSub64(realizedGainCents, unrecaptured1250Cents)
		if err != nil {
			return RealEstateProjectionResult{}, contractjson.At("sale", contractjson.At("grossSaleProceeds", err))
		}
		sec121ExclusionCents = min(remainingAppreciation, sec121CapCents)
		taxableCapitalGainCents, err = checkedSub64(remainingAppreciation, sec121ExclusionCents)
		if err != nil {
			return RealEstateProjectionResult{}, contractjson.At("sale", contractjson.At("grossSaleProceeds", err))
		}
	}

	totalTaxableGainCents, err := checkedAdd64(unrecaptured1250Cents, taxableCapitalGainCents)
	if err != nil {
		return RealEstateProjectionResult{}, contractjson.At("sale", contractjson.At("grossSaleProceeds", err))
	}

	// 7. Fail-closed NIIT baselineMagi requirement when taxable gain > 0.
	if totalTaxableGainCents > 0 && req.TaxContext.BaselineMAGI == nil {
		baseResult.Status = "insufficient_input"
		baseResult.Issues = []RealEstateIssue{
			{
				Code:    "missing_baseline_magi",
				Pointer: "/taxContext/baselineMagi",
				Message: "taxContext.baselineMagi is required to compute IRC §1411 NIIT when total taxable gain is positive",
			},
		}
		return baseResult, nil
	}

	// 8. Recapture tax (25% cap), capital gains tax (stacked above baseOrd + u1250), and NIIT (3.8%).
	var (
		recaptureTaxCents    int64
		fedCapitalGainsCents int64
		niitTaxCents         int64
	)
	if totalTaxableGainCents > 0 {
		baseOrd := req.TaxContext.BaselineOrdinaryTaxableIncome.Cents()
		if unrecaptured1250Cents > 0 {
			recaptureTaxCents, err = computeUnrecaptured1250TaxChecked(baseOrd, unrecaptured1250Cents, params.OrdinaryBrackets)
			if err != nil {
				return RealEstateProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
			}
		}
		ordPlus1250, err := checkedAdd64(baseOrd, unrecaptured1250Cents)
		if err != nil {
			return RealEstateProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
		}
		if taxableCapitalGainCents > 0 {
			if capitalGainTerm == "long_term" {
				fedCapitalGainsCents, err = computeStackedLTCGTaxChecked(ordPlus1250, taxableCapitalGainCents, params.LTCG0TopCents, params.LTCG15TopCents)
				if err != nil {
					return RealEstateProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
				}
			} else {
				ordPlusAll, err := checkedAdd64(ordPlus1250, taxableCapitalGainCents)
				if err != nil {
					return RealEstateProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
				}
				taxBefore, err := computeProgressiveOrdinaryTaxChecked(ordPlus1250, params.OrdinaryBrackets)
				if err != nil {
					return RealEstateProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
				}
				taxAfter, err := computeProgressiveOrdinaryTaxChecked(ordPlusAll, params.OrdinaryBrackets)
				if err != nil {
					return RealEstateProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
				}
				fedCapitalGainsCents, err = checkedSub64(taxAfter, taxBefore)
				if err != nil {
					return RealEstateProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
				}
			}
		}
		magiTotal, err := checkedAdd64(req.TaxContext.BaselineMAGI.Cents(), totalTaxableGainCents)
		if err != nil {
			return RealEstateProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineMagi", err))
		}
		niitTaxCents, err = computeNIITChecked(magiTotal, totalTaxableGainCents, params.NIITThresholdCents, params.NIITRateBps)
		if err != nil {
			return RealEstateProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineMagi", err))
		}
	}

	taxSub, err := checkedAdd64(recaptureTaxCents, fedCapitalGainsCents)
	if err != nil {
		return RealEstateProjectionResult{}, contractjson.At("sale", contractjson.At("grossSaleProceeds", err))
	}
	totalFedTaxCents, err := checkedAdd64(taxSub, niitTaxCents)
	if err != nil {
		return RealEstateProjectionResult{}, contractjson.At("sale", contractjson.At("grossSaleProceeds", err))
	}

	afterLoan, err := checkedSub64(amountRealizedCents, loanPayoff.Cents())
	if err != nil {
		if req.LoanPayoffBalance != nil {
			return RealEstateProjectionResult{}, contractjson.At("loanPayoffBalance", err)
		}
		return RealEstateProjectionResult{}, contractjson.At("sale", contractjson.At("grossSaleProceeds", err))
	}
	netProceedsCents, err := checkedSub64(afterLoan, totalFedTaxCents)
	if err != nil {
		return RealEstateProjectionResult{}, contractjson.At("sale", contractjson.At("grossSaleProceeds", err))
	}

	baseResult.Status = "complete"
	baseResult.Projection = &RealEstateSaleProjection{
		SaleDate:                req.Sale.SaleDate,
		GrossSaleProceeds:       req.Sale.GrossSaleProceeds,
		SellingCosts:            req.Sale.SellingCosts,
		TotalBasis:              USDFromCents(totalBasisCents),
		BuildingClosingCosts:    USDFromCents(buildingClosingCents),
		DepreciableBasis:        USDFromCents(depreciableBasis),
		DepreciationMonths:      depreciationMonths,
		AccumulatedDepreciation: USDFromCents(accumulatedDepr),
		AdjustedBasis:           USDFromCents(adjustedBasisCents),
		RealizedGain:            USDFromCents(realizedGainCents),
		Section121Eligible:      sec121Eligible,
		Section121ExclusionCap:  USDFromCents(sec121CapCents),
		Section121Exclusion:     USDFromCents(sec121ExclusionCents),
		Unrecaptured1250Gain:    USDFromCents(unrecaptured1250Cents),
		TaxableCapitalGain:      USDFromCents(taxableCapitalGainCents),
		CapitalGainTerm:         capitalGainTerm,
		RecaptureTax:            USDFromCents(recaptureTaxCents),
		FederalCapitalGainsTax:  USDFromCents(fedCapitalGainsCents),
		NIITTax:                 USDFromCents(niitTaxCents),
		TotalFederalTax:         USDFromCents(totalFedTaxCents),
		LinkedLoanPayoff:        loanPayoff,
		NetSaleProceeds:         USDFromCents(netProceedsCents),
	}
	return baseResult, nil
}

// residentialMACRSMidMonthMonths computes total mid-month convention months in
// service under IRS Pub. 527: 0.5 month in placed-in-service month + full
// intervening months + 0.5 month in disposition month, or 0 when placed in
// service and disposed in the same calendar year.
func residentialMACRSMidMonthMonths(inServiceDate, saleDate string) (int, error) {
	inTime, err := parseStrictISODate(inServiceDate)
	if err != nil {
		return 0, err
	}
	saleTime, err := parseStrictISODate(saleDate)
	if err != nil {
		return 0, err
	}
	if saleTime.Year() == inTime.Year() {
		return 0, nil
	}
	return (saleTime.Year()-inTime.Year())*12 + (int(saleTime.Month()) - int(inTime.Month())), nil
}

// isSection121Eligible evaluates the IRC §121(a) ownership (>= 2 years) and
// primary-residence use (>= 2 years within the 5-year window ending on
// saleDate) tests using exact calendar-date comparisons matching Rev. Rul. 66-5.
func isSection121Eligible(prop RealEstateProperty, saleDate string) (bool, error) {
	if prop.Kind != "primary_residence" && prop.Kind != "converted_residence" {
		return false, nil
	}
	ownershipAnniv2, err := calendarAnniversary(prop.PurchaseDate, 2)
	if err != nil {
		return false, err
	}
	if saleDate < ownershipAnniv2 {
		return false, nil
	}
	windowStart, err := calendarAnniversary(saleDate, -5)
	if err != nil {
		return false, err
	}
	useStart := max(prop.PrimaryResidenceStartDate, windowStart)
	useEnd := min(prop.PrimaryResidenceEndDate, saleDate)
	if useEnd < useStart {
		return false, nil
	}
	useAnniv2, err := calendarAnniversary(useStart, 2)
	if err != nil {
		return false, err
	}
	return useEnd >= useAnniv2, nil
}

// computeUnrecaptured1250TaxChecked computes federal tax on unrecaptured
// IRC §1250 gain stacked above taxableOrdinaryCents using ordinary marginal
// brackets capped at 25% (IRC §1(h)(1)(E)) with single half-away-from-zero
// rounding in exact big.Int arithmetic.
func computeUnrecaptured1250TaxChecked(
	taxableOrdinaryCents, unrecaptured1250Cents int64,
	brackets []specialist.FederalBracket2026,
) (int64, error) {
	if unrecaptured1250Cents <= 0 {
		return 0, nil
	}
	start := max(int64(0), taxableOrdinaryCents)
	end, err := checkedAdd64(start, unrecaptured1250Cents)
	if err != nil {
		return 0, err
	}
	var prevCap int64
	totalTenThousandths := new(big.Int)
	for _, b := range brackets {
		rateBps := min(b.RateBps, unrecaptured1250MaxRateBps)
		if b.UpToCents == 0 {
			lo := max(start, prevCap)
			if end > lo {
				totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(end-lo), big.NewInt(rateBps)))
			}
			break
		}
		if end <= prevCap {
			break
		}
		lo := max(start, prevCap)
		hi := min(end, b.UpToCents)
		if hi > lo {
			totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(hi-lo), big.NewInt(rateBps)))
		}
		prevCap = b.UpToCents
	}
	return roundHalfAwayFromZero(totalTenThousandths, big.NewInt(10000))
}
