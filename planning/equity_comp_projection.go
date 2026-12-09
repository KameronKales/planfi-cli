package planning

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const (
	equityCompSupportedTaxYear = 2026

	// Treas. Reg. §31.3402(g)-1 / IRS Pub. 15 statutory supplemental withholding.
	rsuSupplementalThresholdCents int64 = 100_000_000 // $1,000,000.00
	rsuSupplementalLowerRateBps         = 2200        // 22%
	rsuSupplementalUpperRateBps         = 3700        // 37%

	// 2026 OBBBA AMT parameters (Pub. L. 119-21 §70107, IRS Rev. Proc. 2025-32 §2.11, IRC §55(b)(1)).
	amtPhaseoutSingleCents int64 = 50_000_000  // $500,000.00 (single & head_of_household)
	amtPhaseoutMFJCents    int64 = 100_000_000 // $1,000,000.00 (married_joint)
	amtPhaseoutRateBps           = 5000        // 50%
	amt28BreakpointCents   int64 = 24_450_000  // $244,500.00 (single, married_joint, head_of_household)
	amtLowerRateBps              = 2600        // 26%
	amtUpperRateBps              = 2800        // 28%
)

var equityCompExclusions = []string{
	"amt_credit_carryforward",
	"capital_loss_deduction_limit",
	"fica_payroll_tax",
	"iso_disqualifying_disposition",
	"itemized_deductions",
	"qsbs_section_1202",
	"section_83b_election",
	"state_tax",
}

var equityCompExclusionMessages = map[string]string{
	"amt_credit_carryforward":       "Form 8801 AMT minimum-tax-credit carryforward is excluded from project-equity-comp.",
	"capital_loss_deduction_limit":  "IRC §1211(b) capital-loss ordinary-income deduction limits and carryforwards are excluded from project-equity-comp.",
	"fica_payroll_tax":              "FICA payroll taxes (OASDI and Additional Medicare) are excluded from project-equity-comp because YTD FICA wages are not modeled.",
	"iso_disqualifying_disposition": "ISO disqualifying dispositions (IRC §422(c)(2)) are excluded from project-equity-comp.",
	"itemized_deductions":           "Itemized deductions and SALT addback are excluded from project-equity-comp; the 2026 standard deduction is used.",
	"qsbs_section_1202":             "IRC §1202 Qualified Small Business Stock exclusions are excluded from project-equity-comp.",
	"section_83b_election":          "IRC §83(b) elections are excluded from project-equity-comp.",
	"state_tax":                     "State and local income or capital-gains taxes are excluded from project-equity-comp.",
}

// EquityCompTaxContext supplies 2026 federal tax context for an equity
// compensation projection before the modeled vesting, exercise, or sale event.
type EquityCompTaxContext struct {
	TaxYear                       int    `json:"taxYear"`
	FilingStatus                  string `json:"filingStatus"`
	BaselineOrdinaryTaxableIncome USD    `json:"baselineOrdinaryTaxableIncome"`
	BaselineMAGI                  *USD   `json:"baselineMagi,omitempty"`
	PriorSupplementalWages        *USD   `json:"priorSupplementalWages,omitempty"`
	WithholdingRateBps            *int   `json:"withholdingRateBps,omitempty"`
}

func (c *EquityCompTaxContext) UnmarshalJSON(raw []byte) error {
	type wire EquityCompTaxContext
	return contractjson.Object(raw, (*wire)(c))
}

// EquityCompEvent specifies the RSU vest, ISO exercise/hold, ISO qualifying
// sale, or ESPP §423 sale event to project.
type EquityCompEvent struct {
	Kind         string         `json:"kind"`
	TrancheIDs   []string       `json:"trancheIds,omitempty"`
	Shares       *ShareQuantity `json:"shares,omitempty"`
	VestFMV      *UnitPrice     `json:"vestFmv,omitempty"`
	ExerciseDate string         `json:"exerciseDate,omitempty"`
	ExerciseFMV  *UnitPrice     `json:"exerciseFmv,omitempty"`
	SaleDate     string         `json:"saleDate,omitempty"`
	SaleFMV      *UnitPrice     `json:"saleFmv,omitempty"`
}

func (e *EquityCompEvent) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Kind         string         `json:"kind"`
		TrancheIDs   []string       `json:"trancheIds,omitempty"`
		Shares       *ShareQuantity `json:"shares,omitempty"`
		VestFMV      *UnitPrice     `json:"vestFmv,omitempty"`
		ExerciseDate *string        `json:"exerciseDate,omitempty"`
		ExerciseFMV  *UnitPrice     `json:"exerciseFmv,omitempty"`
		SaleDate     *string        `json:"saleDate,omitempty"`
		SaleFMV      *UnitPrice     `json:"saleFmv,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	exerciseDate := ""
	if wire.ExerciseDate != nil {
		if strings.TrimSpace(*wire.ExerciseDate) == "" {
			return contractjson.At("exerciseDate", errors.New("exerciseDate must be a valid YYYY-MM-DD date"))
		}
		exerciseDate = *wire.ExerciseDate
	}
	saleDate := ""
	if wire.SaleDate != nil {
		if strings.TrimSpace(*wire.SaleDate) == "" {
			return contractjson.At("saleDate", errors.New("saleDate must be a valid YYYY-MM-DD date"))
		}
		saleDate = *wire.SaleDate
	}
	*e = EquityCompEvent{
		Kind:         wire.Kind,
		TrancheIDs:   wire.TrancheIDs,
		Shares:       wire.Shares,
		VestFMV:      wire.VestFMV,
		ExerciseDate: exerciseDate,
		ExerciseFMV:  wire.ExerciseFMV,
		SaleDate:     saleDate,
		SaleFMV:      wire.SaleFMV,
	}
	return nil
}

// EquityCompProjectionRequest projects federal tax and cash-flow impacts for a
// saved household grant (GrantID) or an inline grant (Grant).
type EquityCompProjectionRequest struct {
	GrantID               string               `json:"grantId,omitempty"`
	Grant                 *EquityGrant         `json:"grant,omitempty"`
	TaxContext            EquityCompTaxContext `json:"taxContext"`
	Event                 EquityCompEvent      `json:"event"`
	RequiredTaxTreatments []string             `json:"requiredTaxTreatments,omitempty"`
}

func (q *EquityCompProjectionRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		GrantID               *string              `json:"grantId,omitempty"`
		Grant                 *EquityGrant         `json:"grant,omitempty"`
		TaxContext            EquityCompTaxContext `json:"taxContext"`
		Event                 EquityCompEvent      `json:"event"`
		RequiredTaxTreatments []string             `json:"requiredTaxTreatments,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	grantID := ""
	if wire.GrantID != nil {
		if strings.TrimSpace(*wire.GrantID) == "" {
			return contractjson.At("grantId", errors.New("grantId must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
		}
		grantID = *wire.GrantID
	}
	*q = EquityCompProjectionRequest{
		GrantID:               grantID,
		Grant:                 wire.Grant,
		TaxContext:            wire.TaxContext,
		Event:                 wire.Event,
		RequiredTaxTreatments: wire.RequiredTaxTreatments,
	}
	return nil
}

// EquityCompIssue reports a fail-closed unsupported statutory boundary or
// missing required input preventing projection completion.
type EquityCompIssue struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

func (i *EquityCompIssue) UnmarshalJSON(raw []byte) error {
	type wire EquityCompIssue
	return contractjson.Object(raw, (*wire)(i))
}

// EquityCompProjectionResult reports the read-only federal tax and cash-flow
// projection for an RSU vest, ISO exercise/hold, ISO qualifying sale, or ESPP
// sale. Numeric projection payloads are emitted only when Status == "complete".
type EquityCompProjectionResult struct {
	Status          string                   `json:"status"`
	RulesVersion    string                   `json:"rulesVersion"`
	TaxYear         int                      `json:"taxYear"`
	FilingStatus    string                   `json:"filingStatus"`
	GrantID         string                   `json:"grantId"`
	GrantRevision   *int64                   `json:"grantRevision,omitempty"`
	GrantKind       string                   `json:"grantKind"`
	EventKind       string                   `json:"eventKind"`
	Issues          []EquityCompIssue        `json:"issues"`
	Exclusions      []string                 `json:"exclusions"`
	RSUVest         *RSUVestProjection       `json:"rsuVest,omitempty"`
	ISOExerciseHold *ISOExerciseHoldResult   `json:"isoExerciseHold,omitempty"`
	ISOQualSale     *ISOQualifyingSaleResult `json:"isoQualifyingSale,omitempty"`
	ESPPSale        *ESPPSaleProjection      `json:"esppSale,omitempty"`
}

// RSUVestTrancheResult reports one vesting tranche included in an RSU vest projection.
type RSUVestTrancheResult struct {
	TrancheID  string        `json:"trancheId,omitempty"`
	VestDate   string        `json:"vestDate,omitempty"`
	Shares     ShareQuantity `json:"shares"`
	GrossValue USD           `json:"grossValue"`
}

// RSUVestProjection reports federal ordinary tax, supplemental withholding,
// withholding gap, and net after-tax value for an RSU vest event.
type RSUVestProjection struct {
	Shares                ShareQuantity          `json:"shares"`
	VestFMV               UnitPrice              `json:"vestFmv"`
	Tranches              []RSUVestTrancheResult `json:"tranches"`
	GrossVestValue        USD                    `json:"grossVestValue"`
	OrdinaryIncome        USD                    `json:"ordinaryIncome"`
	FederalOrdinaryTax    USD                    `json:"federalOrdinaryTax"`
	WithholdingMethod     string                 `json:"withholdingMethod"`
	FederalWithheld       USD                    `json:"federalWithheld"`
	WithholdingGap        USD                    `json:"withholdingGap"`
	NetValueAfterWithheld USD                    `json:"netValueAfterWithheld"`
	NetAfterTaxValue      USD                    `json:"netAfterTaxValue"`
}

// ISOExerciseHoldResult reports 2026 OBBBA AMT exposure and total cash outlay
// for exercising and holding Incentive Stock Options.
type ISOExerciseHoldResult struct {
	ExerciseDate             string        `json:"exerciseDate"`
	Shares                   ShareQuantity `json:"shares"`
	StrikePrice              UnitPrice     `json:"strikePrice"`
	ExerciseFMV              UnitPrice     `json:"exerciseFmv"`
	ExerciseCost             USD           `json:"exerciseCost"`
	ExerciseValue            USD           `json:"exerciseValue"`
	AMTPreferenceSpread      USD           `json:"amtPreferenceSpread"`
	StandardDeductionAddback USD           `json:"standardDeductionAddback"`
	AMTI                     USD           `json:"amti"`
	AMTExemption             USD           `json:"amtExemption"`
	AMTTaxableExcess         USD           `json:"amtTaxableExcess"`
	TentativeMinimumTax      USD           `json:"tentativeMinimumTax"`
	RegularTax               USD           `json:"regularTax"`
	BaselineAMT              USD           `json:"baselineAmt"`
	AMTOwed                  USD           `json:"amtOwed"`
	IncrementalAMT           USD           `json:"incrementalAmt"`
	TotalCashOutlay          USD           `json:"totalCashOutlay"`
}

// ISOQualifyingSaleResult reports federal LTCG, IRC §1411 NIIT, and net
// proceeds for a qualifying ISO disposition under IRC §422(a)(1).
type ISOQualifyingSaleResult struct {
	ExerciseDate           string        `json:"exerciseDate"`
	SaleDate               string        `json:"saleDate"`
	Shares                 ShareQuantity `json:"shares"`
	StrikePrice            UnitPrice     `json:"strikePrice"`
	SaleFMV                UnitPrice     `json:"saleFmv"`
	GrossProceeds          USD           `json:"grossProceeds"`
	RegularCostBasis       USD           `json:"regularCostBasis"`
	LongTermCapitalGain    USD           `json:"longTermCapitalGain"`
	FederalCapitalGainsTax USD           `json:"federalCapitalGainsTax"`
	NIITTax                USD           `json:"niitTax"`
	TotalFederalTax        USD           `json:"totalFederalTax"`
	NetSaleProceeds        USD           `json:"netSaleProceeds"`
}

// ESPPSaleProjection reports federal ordinary income, capital gain/loss, NIIT,
// and net proceeds for a qualifying or disqualifying IRC §423 ESPP sale.
type ESPPSaleProjection struct {
	OfferingDate              string        `json:"offeringDate"`
	PurchaseDate              string        `json:"purchaseDate"`
	SaleDate                  string        `json:"saleDate"`
	Shares                    ShareQuantity `json:"shares"`
	Disposition               string        `json:"disposition"`
	CapitalGainTerm           string        `json:"capitalGainTerm"`
	GrossProceeds             USD           `json:"grossProceeds"`
	TotalPurchaseCost         USD           `json:"totalPurchaseCost"`
	StatutoryOfferingDiscount USD           `json:"statutoryOfferingDiscount"`
	OrdinaryIncome            USD           `json:"ordinaryIncome"`
	AdjustedCostBasis         USD           `json:"adjustedCostBasis"`
	CapitalGain               USD           `json:"capitalGain"`
	FederalOrdinaryTax        USD           `json:"federalOrdinaryTax"`
	FederalCapitalGainsTax    USD           `json:"federalCapitalGainsTax"`
	NIITTax                   USD           `json:"niitTax"`
	TotalFederalTax           USD           `json:"totalFederalTax"`
	NetSaleProceeds           USD           `json:"netSaleProceeds"`
}

// ProjectEquityComp computes a standalone read-only 2026 federal equity
// compensation tax and cash-flow projection from an inline grant without
// opening a household store.
func ProjectEquityComp(ctx context.Context, req EquityCompProjectionRequest) (EquityCompProjectionResult, error) {
	if err := ctx.Err(); err != nil {
		return EquityCompProjectionResult{}, err
	}
	if req.GrantID != "" && req.Grant != nil {
		return EquityCompProjectionResult{}, contractjson.At("grantId", errors.New("supply either grantId or grant, not both"))
	}
	if req.GrantID != "" {
		return EquityCompProjectionResult{}, contractjson.At("grantId", errors.New("grantId lookup requires a Household; use (*Household).ProjectEquityComp"))
	}
	if req.Grant == nil {
		return EquityCompProjectionResult{}, contractjson.At("grant", errors.New("supply either grant or grantId"))
	}
	grant, err := normalizeAndValidateEquityGrant(*req.Grant)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("grant", err)
	}
	return projectEquityCompCore(req, grant, nil)
}

// ProjectEquityComp computes a read-only 2026 federal equity compensation tax
// and cash-flow projection from either an inline grant or a saved household
// equity grant loaded in a single read-only transaction.
func (h *Household) ProjectEquityComp(ctx context.Context, req EquityCompProjectionRequest) (EquityCompProjectionResult, error) {
	if err := ctx.Err(); err != nil {
		return EquityCompProjectionResult{}, err
	}
	if req.GrantID != "" && req.Grant != nil {
		return EquityCompProjectionResult{}, contractjson.At("grantId", errors.New("supply either grantId or grant, not both"))
	}
	if req.GrantID == "" && req.Grant == nil {
		return EquityCompProjectionResult{}, contractjson.At("grant", errors.New("supply either grant or grantId"))
	}
	if req.Grant != nil {
		grant, err := normalizeAndValidateEquityGrant(*req.Grant)
		if err != nil {
			return EquityCompProjectionResult{}, contractjson.At("grant", err)
		}
		return projectEquityCompCore(req, grant, nil)
	}
	if !equitySlugRe.MatchString(req.GrantID) {
		return EquityCompProjectionResult{}, contractjson.At("grantId", errors.New("grantId must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	if h == nil || h.db == nil {
		return EquityCompProjectionResult{}, contractjson.At("grantId", errors.New("household store is required to resolve grantId"))
	}
	rec, err := transaction(ctx, h.db.View, func(tx household.Reader) (EquityGrantRecord, error) {
		return readEquityGrant(tx, req.GrantID)
	})
	if err != nil {
		return EquityCompProjectionResult{}, err
	}
	rev := rec.Revision
	return projectEquityCompCore(req, rec.Grant, &rev)
}

func projectEquityCompCore(req EquityCompProjectionRequest, grant EquityGrant, grantRevision *int64) (EquityCompProjectionResult, error) {
	if err := validateEquityCompTaxContext(req.TaxContext); err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", err)
	}
	if err := validateEquityCompRequiredTreatments(req.RequiredTaxTreatments); err != nil {
		return EquityCompProjectionResult{}, err
	}
	if err := validateEquityCompEvent(req.Event, grant, req.TaxContext.TaxYear); err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", err)
	}

	rulesVersion := specialist.TaxRulesInfo().RulesVersion
	baseResult := EquityCompProjectionResult{
		RulesVersion:  rulesVersion,
		TaxYear:       req.TaxContext.TaxYear,
		FilingStatus:  req.TaxContext.FilingStatus,
		GrantID:       grant.ID,
		GrantRevision: grantRevision,
		GrantKind:     grant.Kind,
		EventKind:     req.Event.Kind,
		Issues:        []EquityCompIssue{},
		Exclusions:    slices.Clone(equityCompExclusions),
	}

	var unsupported []EquityCompIssue
	if req.TaxContext.TaxYear != equityCompSupportedTaxYear {
		unsupported = append(unsupported, EquityCompIssue{
			Code:    "unsupported_tax_year",
			Pointer: "/taxContext/taxYear",
			Message: fmt.Sprintf("tax year %d is not supported; project-equity-comp supports %d federal rules (%s)", req.TaxContext.TaxYear, equityCompSupportedTaxYear, rulesVersion),
		})
	}
	if req.TaxContext.FilingStatus == "married_separate" {
		unsupported = append(unsupported, EquityCompIssue{
			Code:    "unsupported_filing_status",
			Pointer: "/taxContext/filingStatus",
			Message: "filingStatus married_separate is not supported in project-equity-comp; supply single, married_joint, or head_of_household",
		})
	}
	for i, code := range req.RequiredTaxTreatments {
		unsupported = append(unsupported, EquityCompIssue{
			Code:    "unsupported_tax_treatment",
			Pointer: fmt.Sprintf("/requiredTaxTreatments/%d", i),
			Message: equityCompExclusionMessages[code],
		})
	}
	if len(unsupported) > 0 {
		baseResult.Status = "unsupported"
		baseResult.Issues = unsupported
		return baseResult, nil
	}

	params, err := specialist.LoadFederalTLHTaxParams2026(req.TaxContext.FilingStatus)
	if err != nil {
		return EquityCompProjectionResult{}, err
	}

	switch req.Event.Kind {
	case "rsu_vest":
		return projectRSUVest(req, grant, baseResult, params)
	case "iso_exercise_hold":
		return projectISOExerciseHold(req, grant, baseResult, params)
	case "iso_qualifying_sale":
		return projectISOQualifyingSale(req, grant, baseResult, params)
	case "espp_sale":
		return projectESPPSale(req, grant, baseResult, params)
	default:
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("kind", errors.New("kind must be rsu_vest, iso_exercise_hold, iso_qualifying_sale, or espp_sale")))
	}
}

func validateEquityCompTaxContext(tc EquityCompTaxContext) error {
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
	if tc.PriorSupplementalWages != nil && tc.PriorSupplementalWages.Cents() < 0 {
		return contractjson.At("priorSupplementalWages", errors.New("priorSupplementalWages must be nonnegative"))
	}
	if tc.WithholdingRateBps != nil && (*tc.WithholdingRateBps < 0 || *tc.WithholdingRateBps > 10000) {
		return contractjson.At("withholdingRateBps", errors.New("withholdingRateBps must be between 0 and 10000"))
	}
	return nil
}

func validateEquityCompRequiredTreatments(treatments []string) error {
	seen := make(map[string]bool, len(treatments))
	for i, code := range treatments {
		if _, ok := equityCompExclusionMessages[code]; !ok {
			return atItem("requiredTaxTreatments", i, fmt.Errorf("unknown required tax treatment %q", code))
		}
		if seen[code] {
			return atItem("requiredTaxTreatments", i, fmt.Errorf("duplicate required tax treatment %q", code))
		}
		seen[code] = true
	}
	return nil
}

func validateEquityCompEvent(ev EquityCompEvent, grant EquityGrant, taxYear int) error {
	switch ev.Kind {
	case "rsu_vest":
		if grant.Kind != "rsu" {
			return contractjson.At("kind", fmt.Errorf("event kind %q requires an rsu grant, got %q", ev.Kind, grant.Kind))
		}
		if ev.ExerciseDate != "" {
			return contractjson.At("exerciseDate", errors.New("exerciseDate is not allowed for rsu_vest events"))
		}
		if ev.ExerciseFMV != nil {
			return contractjson.At("exerciseFmv", errors.New("exerciseFmv is not allowed for rsu_vest events"))
		}
		if ev.SaleDate != "" {
			return contractjson.At("saleDate", errors.New("saleDate is not allowed for rsu_vest events"))
		}
		if ev.SaleFMV != nil {
			return contractjson.At("saleFmv", errors.New("saleFmv is not allowed for rsu_vest events"))
		}
		if ev.VestFMV == nil {
			return contractjson.At("vestFmv", errors.New("vestFmv is required for rsu_vest events"))
		}
		if err := validatePositiveUnitPrice(*ev.VestFMV, "vestFmv"); err != nil {
			return err
		}
		if ev.TrancheIDs != nil && ev.Shares != nil {
			return contractjson.At("shares", errors.New("trancheIds and shares are mutually exclusive for rsu_vest events"))
		}
		if ev.TrancheIDs != nil {
			if len(ev.TrancheIDs) == 0 {
				return contractjson.At("trancheIds", errors.New("trancheIds must be non-empty when supplied"))
			}
			byID := make(map[string]EquityVestTranche, len(grant.VestingSchedule))
			for _, tr := range grant.VestingSchedule {
				byID[tr.ID] = tr
			}
			seen := make(map[string]bool, len(ev.TrancheIDs))
			for i, tid := range ev.TrancheIDs {
				if seen[tid] {
					return atItem("trancheIds", i, fmt.Errorf("duplicate trancheId %q", tid))
				}
				seen[tid] = true
				tr, ok := byID[tid]
				if !ok {
					return atItem("trancheIds", i, fmt.Errorf("unknown trancheId %q on grant %q", tid, grant.ID))
				}
				trDate, err := parseStrictISODate(tr.VestDate)
				if err != nil {
					return atItem("trancheIds", i, err)
				}
				if trDate.Year() != taxYear {
					return atItem("trancheIds", i, fmt.Errorf("tranche %q vestDate %s is outside taxYear %d", tid, tr.VestDate, taxYear))
				}
			}
		}
		if ev.Shares != nil {
			if err := validateEventShares(*ev.Shares, grant.TotalShares); err != nil {
				return err
			}
		}
		return nil

	case "iso_exercise_hold":
		if grant.Kind != "iso" {
			return contractjson.At("kind", fmt.Errorf("event kind %q requires an iso grant, got %q", ev.Kind, grant.Kind))
		}
		if ev.TrancheIDs != nil {
			return contractjson.At("trancheIds", errors.New("trancheIds is only allowed for rsu_vest events"))
		}
		if ev.VestFMV != nil {
			return contractjson.At("vestFmv", errors.New("vestFmv is only allowed for rsu_vest events"))
		}
		if ev.SaleDate != "" {
			return contractjson.At("saleDate", errors.New("saleDate is not allowed for iso_exercise_hold events"))
		}
		if ev.SaleFMV != nil {
			return contractjson.At("saleFmv", errors.New("saleFmv is not allowed for iso_exercise_hold events"))
		}
		if ev.Shares == nil {
			return contractjson.At("shares", errors.New("shares is required for iso_exercise_hold events"))
		}
		if err := validateEventShares(*ev.Shares, grant.TotalShares); err != nil {
			return err
		}
		if ev.ExerciseDate == "" {
			return contractjson.At("exerciseDate", errors.New("exerciseDate is required for iso_exercise_hold events"))
		}
		exDate, err := parseStrictISODate(ev.ExerciseDate)
		if err != nil {
			return contractjson.At("exerciseDate", err)
		}
		if ev.ExerciseDate < grant.GrantDate {
			return contractjson.At("exerciseDate", errors.New("exerciseDate cannot precede grantDate"))
		}
		if grant.ExpirationDate != "" && ev.ExerciseDate > grant.ExpirationDate {
			return contractjson.At("exerciseDate", errors.New("exerciseDate cannot exceed grant expirationDate"))
		}
		if exDate.Year() != taxYear {
			return contractjson.At("exerciseDate", fmt.Errorf("exerciseDate %s is outside taxYear %d", ev.ExerciseDate, taxYear))
		}
		if ev.ExerciseFMV == nil {
			return contractjson.At("exerciseFmv", errors.New("exerciseFmv is required for iso_exercise_hold events"))
		}
		return validatePositiveUnitPrice(*ev.ExerciseFMV, "exerciseFmv")

	case "iso_qualifying_sale":
		if grant.Kind != "iso" {
			return contractjson.At("kind", fmt.Errorf("event kind %q requires an iso grant, got %q", ev.Kind, grant.Kind))
		}
		if ev.TrancheIDs != nil {
			return contractjson.At("trancheIds", errors.New("trancheIds is only allowed for rsu_vest events"))
		}
		if ev.VestFMV != nil {
			return contractjson.At("vestFmv", errors.New("vestFmv is only allowed for rsu_vest events"))
		}
		if ev.Shares == nil {
			return contractjson.At("shares", errors.New("shares is required for iso_qualifying_sale events"))
		}
		if err := validateEventShares(*ev.Shares, grant.TotalShares); err != nil {
			return err
		}
		if ev.ExerciseDate == "" {
			return contractjson.At("exerciseDate", errors.New("exerciseDate is required for iso_qualifying_sale events"))
		}
		if _, err := parseStrictISODate(ev.ExerciseDate); err != nil {
			return contractjson.At("exerciseDate", err)
		}
		if ev.ExerciseDate < grant.GrantDate {
			return contractjson.At("exerciseDate", errors.New("exerciseDate cannot precede grantDate"))
		}
		if grant.ExpirationDate != "" && ev.ExerciseDate > grant.ExpirationDate {
			return contractjson.At("exerciseDate", errors.New("exerciseDate cannot exceed grant expirationDate"))
		}
		if ev.ExerciseFMV != nil {
			if err := validatePositiveUnitPrice(*ev.ExerciseFMV, "exerciseFmv"); err != nil {
				return err
			}
		}
		if ev.SaleDate == "" {
			return contractjson.At("saleDate", errors.New("saleDate is required for iso_qualifying_sale events"))
		}
		saleDate, err := parseStrictISODate(ev.SaleDate)
		if err != nil {
			return contractjson.At("saleDate", err)
		}
		if ev.SaleDate < ev.ExerciseDate {
			return contractjson.At("saleDate", errors.New("saleDate cannot precede exerciseDate"))
		}
		if saleDate.Year() != taxYear {
			return contractjson.At("saleDate", fmt.Errorf("saleDate %s is outside taxYear %d", ev.SaleDate, taxYear))
		}
		if ev.SaleFMV == nil {
			return contractjson.At("saleFmv", errors.New("saleFmv is required for iso_qualifying_sale events"))
		}
		return validatePositiveUnitPrice(*ev.SaleFMV, "saleFmv")

	case "espp_sale":
		if grant.Kind != "espp" {
			return contractjson.At("kind", fmt.Errorf("event kind %q requires an espp grant, got %q", ev.Kind, grant.Kind))
		}
		if ev.TrancheIDs != nil {
			return contractjson.At("trancheIds", errors.New("trancheIds is only allowed for rsu_vest events"))
		}
		if ev.VestFMV != nil {
			return contractjson.At("vestFmv", errors.New("vestFmv is only allowed for rsu_vest events"))
		}
		if ev.ExerciseDate != "" {
			return contractjson.At("exerciseDate", errors.New("exerciseDate is only allowed for iso events"))
		}
		if ev.ExerciseFMV != nil {
			return contractjson.At("exerciseFmv", errors.New("exerciseFmv is only allowed for iso events"))
		}
		if ev.Shares != nil {
			if err := validateEventShares(*ev.Shares, grant.TotalShares); err != nil {
				return err
			}
		}
		if ev.SaleDate == "" {
			return contractjson.At("saleDate", errors.New("saleDate is required for espp_sale events"))
		}
		saleDate, err := parseStrictISODate(ev.SaleDate)
		if err != nil {
			return contractjson.At("saleDate", err)
		}
		if ev.SaleDate < grant.PurchaseDate {
			return contractjson.At("saleDate", errors.New("saleDate cannot precede grant purchaseDate"))
		}
		if saleDate.Year() != taxYear {
			return contractjson.At("saleDate", fmt.Errorf("saleDate %s is outside taxYear %d", ev.SaleDate, taxYear))
		}
		if ev.SaleFMV == nil {
			return contractjson.At("saleFmv", errors.New("saleFmv is required for espp_sale events"))
		}
		return validatePositiveUnitPrice(*ev.SaleFMV, "saleFmv")

	default:
		return contractjson.At("kind", errors.New("kind must be rsu_vest, iso_exercise_hold, iso_qualifying_sale, or espp_sale"))
	}
}

func validatePositiveUnitPrice(p UnitPrice, field string) error {
	r, err := unitPriceRat(p)
	if err != nil || r.Sign() <= 0 {
		return contractjson.At(field, fmt.Errorf("%s must be greater than zero", field))
	}
	return nil
}

func validateEventShares(shares, totalShares ShareQuantity) error {
	if !shares.isValidPositive() {
		return contractjson.At("shares", errors.New("shares must be greater than zero"))
	}
	if shares.cmp(totalShares) > 0 {
		return contractjson.At("shares", errors.New("shares cannot exceed grant totalShares"))
	}
	return nil
}

func projectRSUVest(
	req EquityCompProjectionRequest,
	grant EquityGrant,
	baseResult EquityCompProjectionResult,
	params specialist.FederalTLHTaxParams2026,
) (EquityCompProjectionResult, error) {
	ev := req.Event
	vestFMV := *ev.VestFMV

	var (
		tranches    []RSUVestTrancheResult
		totalShares ShareQuantity
		grossCents  int64
	)

	if ev.Shares != nil {
		gross, err := shareValueAtUnitPrice(*ev.Shares, vestFMV)
		if err != nil {
			return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("vestFmv", err))
		}
		totalShares = *ev.Shares
		grossCents = gross.Cents()
		tranches = []RSUVestTrancheResult{
			{
				Shares:     totalShares,
				GrossValue: gross,
			},
		}
	} else {
		var selected []EquityVestTranche
		if ev.TrancheIDs != nil {
			byID := make(map[string]EquityVestTranche, len(grant.VestingSchedule))
			for _, tr := range grant.VestingSchedule {
				byID[tr.ID] = tr
			}
			selected = make([]EquityVestTranche, 0, len(ev.TrancheIDs))
			for _, tid := range ev.TrancheIDs {
				selected = append(selected, byID[tid])
			}
		} else {
			yearPrefix := strconv.Itoa(req.TaxContext.TaxYear) + "-"
			for _, tr := range grant.VestingSchedule {
				if strings.HasPrefix(tr.VestDate, yearPrefix) {
					selected = append(selected, tr)
				}
			}
			if len(selected) == 0 {
				baseResult.Status = "insufficient_input"
				baseResult.Issues = []EquityCompIssue{
					{
						Code:    "no_vesting_tranches_in_tax_year",
						Pointer: "/event",
						Message: fmt.Sprintf("grant %q has no scheduled vesting tranches in tax year %d; supply event.shares or tranches vesting in %d", grant.ID, req.TaxContext.TaxYear, req.TaxContext.TaxYear),
					},
				}
				return baseResult, nil
			}
		}
		slices.SortFunc(selected, func(a, b EquityVestTranche) int {
			if c := strings.Compare(a.VestDate, b.VestDate); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})
		tranches = make([]RSUVestTrancheResult, 0, len(selected))
		for _, tr := range selected {
			trGross, err := shareValueAtUnitPrice(tr.Shares, vestFMV)
			if err != nil {
				return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("vestFmv", err))
			}
			totalShares, err = addShareQuantities(totalShares, tr.Shares)
			if err != nil {
				return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("trancheIds", err))
			}
			grossCents, err = checkedAdd64(grossCents, trGross.Cents())
			if err != nil {
				return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("vestFmv", err))
			}
			tranches = append(tranches, RSUVestTrancheResult{
				TrancheID:  tr.ID,
				VestDate:   tr.VestDate,
				Shares:     tr.Shares,
				GrossValue: trGross,
			})
		}
	}

	baseOrd := req.TaxContext.BaselineOrdinaryTaxableIncome.Cents()
	ordTotal, err := checkedAdd64(baseOrd, grossCents)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}
	taxBefore, err := computeProgressiveOrdinaryTaxChecked(baseOrd, params.OrdinaryBrackets)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}
	taxAfter, err := computeProgressiveOrdinaryTaxChecked(ordTotal, params.OrdinaryBrackets)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}
	fedOrdTax, err := checkedSub64(taxAfter, taxBefore)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}

	var (
		withholdingMethod string
		withheldCents     int64
	)
	if req.TaxContext.WithholdingRateBps != nil {
		withholdingMethod = "caller_override"
		withheldCents, err = scaleByBps(grossCents, *req.TaxContext.WithholdingRateBps)
		if err != nil {
			return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("withholdingRateBps", err))
		}
	} else {
		withholdingMethod = "statutory_supplemental"
		var priorSupp int64
		if req.TaxContext.PriorSupplementalWages != nil {
			priorSupp = req.TaxContext.PriorSupplementalWages.Cents()
		}
		withheldCents, err = computeStatutorySupplementalWithholding(priorSupp, grossCents)
		if err != nil {
			return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("priorSupplementalWages", err))
		}
	}

	gapCents, err := checkedSub64(fedOrdTax, withheldCents)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("vestFmv", err))
	}
	netAfterWithheld, err := checkedSub64(grossCents, withheldCents)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("vestFmv", err))
	}
	netAfterTax, err := checkedSub64(grossCents, fedOrdTax)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("vestFmv", err))
	}

	baseResult.Status = "complete"
	baseResult.RSUVest = &RSUVestProjection{
		Shares:                totalShares,
		VestFMV:               vestFMV,
		Tranches:              tranches,
		GrossVestValue:        USDFromCents(grossCents),
		OrdinaryIncome:        USDFromCents(grossCents),
		FederalOrdinaryTax:    USDFromCents(fedOrdTax),
		WithholdingMethod:     withholdingMethod,
		FederalWithheld:       USDFromCents(withheldCents),
		WithholdingGap:        USDFromCents(gapCents),
		NetValueAfterWithheld: USDFromCents(netAfterWithheld),
		NetAfterTaxValue:      USDFromCents(netAfterTax),
	}
	return baseResult, nil
}

func projectISOExerciseHold(
	req EquityCompProjectionRequest,
	grant EquityGrant,
	baseResult EquityCompProjectionResult,
	params specialist.FederalTLHTaxParams2026,
) (EquityCompProjectionResult, error) {
	ev := req.Event
	shares := *ev.Shares
	strike := *grant.StrikePrice
	exFMV := *ev.ExerciseFMV

	exerciseCost, err := shareValueAtUnitPrice(shares, strike)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("shares", err))
	}
	exerciseValue, err := shareValueAtUnitPrice(shares, exFMV)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("exerciseFmv", err))
	}
	rawSpread, err := checkedSub64(exerciseValue.Cents(), exerciseCost.Cents())
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("exerciseFmv", err))
	}
	spreadCents := max(int64(0), rawSpread)

	baseAMTExemption, phaseoutStart, err := load2026AMTParams(req.TaxContext.FilingStatus)
	if err != nil {
		return EquityCompProjectionResult{}, err
	}

	baseOrd := req.TaxContext.BaselineOrdinaryTaxableIncome.Cents()
	stdDed := params.StandardDeductionCents

	regularTax, err := computeProgressiveOrdinaryTaxChecked(baseOrd, params.OrdinaryBrackets)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}

	baseAMTI, err := checkedAdd64(baseOrd, stdDed)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}
	_, _, baseTMT, err := compute2026TMT(baseAMTI, baseAMTExemption, phaseoutStart)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}
	baseDiff, err := checkedSub64(baseTMT, regularTax)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}
	baselineAMT := max(int64(0), baseDiff)

	amti, err := checkedAdd64(baseAMTI, spreadCents)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}
	amtExemption, amtTaxableExcess, tmt, err := compute2026TMT(amti, baseAMTExemption, phaseoutStart)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}
	amtDiff, err := checkedSub64(tmt, regularTax)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}
	amtOwed := max(int64(0), amtDiff)
	incrementalAMT, err := checkedSub64(amtOwed, baselineAMT)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}
	totalCashOutlay, err := checkedAdd64(exerciseCost.Cents(), incrementalAMT)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("shares", err))
	}

	baseResult.Status = "complete"
	baseResult.ISOExerciseHold = &ISOExerciseHoldResult{
		ExerciseDate:             ev.ExerciseDate,
		Shares:                   shares,
		StrikePrice:              strike,
		ExerciseFMV:              exFMV,
		ExerciseCost:             exerciseCost,
		ExerciseValue:            exerciseValue,
		AMTPreferenceSpread:      USDFromCents(spreadCents),
		StandardDeductionAddback: USDFromCents(stdDed),
		AMTI:                     USDFromCents(amti),
		AMTExemption:             USDFromCents(amtExemption),
		AMTTaxableExcess:         USDFromCents(amtTaxableExcess),
		TentativeMinimumTax:      USDFromCents(tmt),
		RegularTax:               USDFromCents(regularTax),
		BaselineAMT:              USDFromCents(baselineAMT),
		AMTOwed:                  USDFromCents(amtOwed),
		IncrementalAMT:           USDFromCents(incrementalAMT),
		TotalCashOutlay:          USDFromCents(totalCashOutlay),
	}
	return baseResult, nil
}

func projectISOQualifyingSale(
	req EquityCompProjectionRequest,
	grant EquityGrant,
	baseResult EquityCompProjectionResult,
	params specialist.FederalTLHTaxParams2026,
) (EquityCompProjectionResult, error) {
	ev := req.Event
	grantAnniv2, err := calendarAnniversary(grant.GrantDate, 2)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("grant", contractjson.At("grantDate", err))
	}
	exAnniv1, err := calendarAnniversary(ev.ExerciseDate, 1)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("exerciseDate", err))
	}
	if !(ev.SaleDate > grantAnniv2 && ev.SaleDate > exAnniv1) {
		baseResult.Status = "unsupported"
		baseResult.Issues = []EquityCompIssue{
			{
				Code:    "iso_disqualifying_disposition",
				Pointer: "/event/saleDate",
				Message: fmt.Sprintf("ISO sale on %s is a disqualifying disposition under IRC §422(a)(1) (requires saleDate strictly after %s and %s); disqualifying ISO dispositions are excluded", ev.SaleDate, grantAnniv2, exAnniv1),
			},
		}
		return baseResult, nil
	}

	shares := *ev.Shares
	strike := *grant.StrikePrice
	saleFMV := *ev.SaleFMV

	grossProceeds, err := shareValueAtUnitPrice(shares, saleFMV)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("saleFmv", err))
	}
	regularCostBasis, err := shareValueAtUnitPrice(shares, strike)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("shares", err))
	}
	ltcgCents, err := checkedSub64(grossProceeds.Cents(), regularCostBasis.Cents())
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("saleFmv", err))
	}

	var capGainsTax, niitTax int64
	if ltcgCents > 0 {
		if req.TaxContext.BaselineMAGI == nil {
			baseResult.Status = "insufficient_input"
			baseResult.Issues = []EquityCompIssue{
				{
					Code:    "missing_baseline_magi",
					Pointer: "/taxContext/baselineMagi",
					Message: "taxContext.baselineMagi is required to compute IRC §1411 NIIT when capitalGain is positive",
				},
			}
			return baseResult, nil
		}
		baseOrd := req.TaxContext.BaselineOrdinaryTaxableIncome.Cents()
		capGainsTax, err = computeStackedLTCGTaxChecked(baseOrd, ltcgCents, params.LTCG0TopCents, params.LTCG15TopCents)
		if err != nil {
			return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
		}
		magiTotal, err := checkedAdd64(req.TaxContext.BaselineMAGI.Cents(), ltcgCents)
		if err != nil {
			return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineMagi", err))
		}
		niitTax, err = computeNIITChecked(magiTotal, ltcgCents, params.NIITThresholdCents, params.NIITRateBps)
		if err != nil {
			return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineMagi", err))
		}
	}

	totalFedTax, err := checkedAdd64(capGainsTax, niitTax)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("saleFmv", err))
	}
	netProceeds, err := checkedSub64(grossProceeds.Cents(), totalFedTax)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("saleFmv", err))
	}

	baseResult.Status = "complete"
	baseResult.ISOQualSale = &ISOQualifyingSaleResult{
		ExerciseDate:           ev.ExerciseDate,
		SaleDate:               ev.SaleDate,
		Shares:                 shares,
		StrikePrice:            strike,
		SaleFMV:                saleFMV,
		GrossProceeds:          grossProceeds,
		RegularCostBasis:       regularCostBasis,
		LongTermCapitalGain:    USDFromCents(ltcgCents),
		FederalCapitalGainsTax: USDFromCents(capGainsTax),
		NIITTax:                USDFromCents(niitTax),
		TotalFederalTax:        USDFromCents(totalFedTax),
		NetSaleProceeds:        USDFromCents(netProceeds),
	}
	return baseResult, nil
}

func projectESPPSale(
	req EquityCompProjectionRequest,
	grant EquityGrant,
	baseResult EquityCompProjectionResult,
	params specialist.FederalTLHTaxParams2026,
) (EquityCompProjectionResult, error) {
	ev := req.Event
	shares := grant.TotalShares
	if ev.Shares != nil {
		shares = *ev.Shares
	}
	saleFMV := *ev.SaleFMV

	grossProceeds, err := shareValueAtUnitPrice(shares, saleFMV)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("saleFmv", err))
	}
	totalPurchaseCost, err := shareValueAtUnitPrice(shares, *grant.PurchasePrice)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("shares", err))
	}
	offeringValue, err := shareValueAtUnitPrice(shares, *grant.OfferingFMV)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("shares", err))
	}
	purchaseValue, err := shareValueAtUnitPrice(shares, *grant.PurchaseFMV)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("shares", err))
	}
	statutoryDiscount, err := scaleByBps(offeringValue.Cents(), *grant.DiscountBps)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("shares", err))
	}

	grantAnniv2, err := calendarAnniversary(grant.GrantDate, 2)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("grant", contractjson.At("grantDate", err))
	}
	purchaseAnniv1, err := calendarAnniversary(grant.PurchaseDate, 1)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("grant", contractjson.At("purchaseDate", err))
	}

	isQualifying := ev.SaleDate > grantAnniv2 && ev.SaleDate > purchaseAnniv1

	var (
		disposition     string
		capitalGainTerm string
		ordIncomeCents  int64
	)
	if isQualifying {
		disposition = "qualifying"
		capitalGainTerm = "long_term"
		actualGain, err := checkedSub64(grossProceeds.Cents(), totalPurchaseCost.Cents())
		if err != nil {
			return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("saleFmv", err))
		}
		if actualGain > 0 {
			ordIncomeCents = min(actualGain, statutoryDiscount)
		}
	} else {
		disposition = "disqualifying"
		if ev.SaleDate > purchaseAnniv1 {
			capitalGainTerm = "long_term"
		} else {
			capitalGainTerm = "short_term"
		}
		// Treas. Reg. §1.421-2(b)(1): full purchase-date spread is ordinary income even at a loss.
		purchaseSpread, err := checkedSub64(purchaseValue.Cents(), totalPurchaseCost.Cents())
		if err != nil {
			return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("shares", err))
		}
		ordIncomeCents = max(int64(0), purchaseSpread)
	}

	adjustedBasis, err := checkedAdd64(totalPurchaseCost.Cents(), ordIncomeCents)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("shares", err))
	}
	capGainCents, err := checkedSub64(grossProceeds.Cents(), adjustedBasis)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("saleFmv", err))
	}

	if capGainCents > 0 && req.TaxContext.BaselineMAGI == nil {
		baseResult.Status = "insufficient_input"
		baseResult.Issues = []EquityCompIssue{
			{
				Code:    "missing_baseline_magi",
				Pointer: "/taxContext/baselineMagi",
				Message: "taxContext.baselineMagi is required to compute IRC §1411 NIIT when capitalGain is positive",
			},
		}
		return baseResult, nil
	}

	baseOrd := req.TaxContext.BaselineOrdinaryTaxableIncome.Cents()
	ordTotal, err := checkedAdd64(baseOrd, ordIncomeCents)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}
	taxBase, err := computeProgressiveOrdinaryTaxChecked(baseOrd, params.OrdinaryBrackets)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}
	taxAfterOrd, err := computeProgressiveOrdinaryTaxChecked(ordTotal, params.OrdinaryBrackets)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}
	fedOrdTax, err := checkedSub64(taxAfterOrd, taxBase)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
	}

	var fedCapGainsTax, niitTax int64
	if capGainCents > 0 {
		if capitalGainTerm == "long_term" {
			fedCapGainsTax, err = computeStackedLTCGTaxChecked(ordTotal, capGainCents, params.LTCG0TopCents, params.LTCG15TopCents)
			if err != nil {
				return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
			}
		} else {
			// Stack STCG on ordinary income via tax(base + ordInc + stcg) - tax(base + ordInc)
			// to eliminate double-rounding drift.
			ordPlusSTCG, err := checkedAdd64(ordTotal, capGainCents)
			if err != nil {
				return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
			}
			taxAfterSTCG, err := computeProgressiveOrdinaryTaxChecked(ordPlusSTCG, params.OrdinaryBrackets)
			if err != nil {
				return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
			}
			fedCapGainsTax, err = checkedSub64(taxAfterSTCG, taxAfterOrd)
			if err != nil {
				return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineOrdinaryTaxableIncome", err))
			}
		}
		magiAfterOrd, err := checkedAdd64(req.TaxContext.BaselineMAGI.Cents(), ordIncomeCents)
		if err != nil {
			return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineMagi", err))
		}
		magiTotal, err := checkedAdd64(magiAfterOrd, capGainCents)
		if err != nil {
			return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineMagi", err))
		}
		niitTax, err = computeNIITChecked(magiTotal, capGainCents, params.NIITThresholdCents, params.NIITRateBps)
		if err != nil {
			return EquityCompProjectionResult{}, contractjson.At("taxContext", contractjson.At("baselineMagi", err))
		}
	}

	taxSub, err := checkedAdd64(fedOrdTax, fedCapGainsTax)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("saleFmv", err))
	}
	totalFedTax, err := checkedAdd64(taxSub, niitTax)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("saleFmv", err))
	}
	netProceeds, err := checkedSub64(grossProceeds.Cents(), totalFedTax)
	if err != nil {
		return EquityCompProjectionResult{}, contractjson.At("event", contractjson.At("saleFmv", err))
	}

	baseResult.Status = "complete"
	baseResult.ESPPSale = &ESPPSaleProjection{
		OfferingDate:              grant.GrantDate,
		PurchaseDate:              grant.PurchaseDate,
		SaleDate:                  ev.SaleDate,
		Shares:                    shares,
		Disposition:               disposition,
		CapitalGainTerm:           capitalGainTerm,
		GrossProceeds:             grossProceeds,
		TotalPurchaseCost:         totalPurchaseCost,
		StatutoryOfferingDiscount: USDFromCents(statutoryDiscount),
		OrdinaryIncome:            USDFromCents(ordIncomeCents),
		AdjustedCostBasis:         USDFromCents(adjustedBasis),
		CapitalGain:               USDFromCents(capGainCents),
		FederalOrdinaryTax:        USDFromCents(fedOrdTax),
		FederalCapitalGainsTax:    USDFromCents(fedCapGainsTax),
		NIITTax:                   USDFromCents(niitTax),
		TotalFederalTax:           USDFromCents(totalFedTax),
		NetSaleProceeds:           USDFromCents(netProceeds),
	}
	return baseResult, nil
}

// calendarAnniversary implements Rev. Rul. 66-5: adds years to the calendar
// year, clamping Feb 29 to Feb 28 in non-leap target years.
func calendarAnniversary(isoDate string, years int) (string, error) {
	t, err := parseStrictISODate(isoDate)
	if err != nil {
		return "", err
	}
	targetYear := t.Year() + years
	month := t.Month()
	day := t.Day()
	if month == time.February && day == 29 && !isGregorianLeapYear(targetYear) {
		day = 28
	}
	return fmt.Sprintf("%04d-%02d-%02d", targetYear, int(month), day), nil
}

func isGregorianLeapYear(year int) bool {
	return (year%4 == 0 && year%100 != 0) || year%400 == 0
}

func addShareQuantities(a, b ShareQuantity) (ShareQuantity, error) {
	micros := int64(a.micros) + int64(b.micros)
	carry := int64(0)
	if micros >= sharesPerUnit {
		micros -= sharesPerUnit
		carry = 1
	}
	whole, err := checkedAdd64(a.whole, b.whole)
	if err != nil {
		return ShareQuantity{}, err
	}
	whole, err = checkedAdd64(whole, carry)
	if err != nil {
		return ShareQuantity{}, err
	}
	return ShareQuantity{whole: whole, micros: int32(micros)}, nil
}

func load2026AMTParams(filingStatus string) (exemptionCents, phaseoutStartCents int64, err error) {
	var qual string
	switch filingStatus {
	case "single":
		qual = "single"
		phaseoutStartCents = amtPhaseoutSingleCents
	case "head_of_household":
		qual = "hoh"
		phaseoutStartCents = amtPhaseoutSingleCents
	case "married_joint":
		qual = "mfj"
		phaseoutStartCents = amtPhaseoutMFJCents
	default:
		return 0, 0, fmt.Errorf("unsupported filing status %q", filingStatus)
	}
	fig, err := specialist.TaxFigure("amt_exemption", equityCompSupportedTaxYear, qual, nil)
	if err != nil {
		return 0, 0, err
	}
	val, ok := fig["value"].(float64)
	if !ok || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 || val != math.Trunc(val) {
		return 0, 0, fmt.Errorf("invalid amt_exemption figure for %s in %d", qual, equityCompSupportedTaxYear)
	}
	exemptionCents = int64(val) * 100
	return exemptionCents, phaseoutStartCents, nil
}

func compute2026TMT(amtiCents, baseExemptionCents, phaseoutStartCents int64) (exemptionCents, taxableExcessCents, tmtCents int64, err error) {
	exemptionCents = baseExemptionCents
	if amtiCents > phaseoutStartCents {
		excess, err := checkedSub64(amtiCents, phaseoutStartCents)
		if err != nil {
			return 0, 0, 0, err
		}
		reduction, err := scaleByBps(excess, amtPhaseoutRateBps)
		if err != nil {
			return 0, 0, 0, err
		}
		if reduction >= exemptionCents {
			exemptionCents = 0
		} else {
			exemptionCents -= reduction
		}
	}
	if amtiCents > exemptionCents {
		taxableExcessCents, err = checkedSub64(amtiCents, exemptionCents)
		if err != nil {
			return 0, 0, 0, err
		}
	}
	if taxableExcessCents == 0 {
		return exemptionCents, 0, 0, nil
	}
	slice26 := min(taxableExcessCents, amt28BreakpointCents)
	slice28 := max(int64(0), taxableExcessCents-amt28BreakpointCents)
	num := new(big.Int).Mul(big.NewInt(slice26), big.NewInt(amtLowerRateBps))
	if slice28 > 0 {
		num.Add(num, new(big.Int).Mul(big.NewInt(slice28), big.NewInt(amtUpperRateBps)))
	}
	tmtCents, err = roundHalfAwayFromZero(num, big.NewInt(10000))
	if err != nil {
		return 0, 0, 0, err
	}
	return exemptionCents, taxableExcessCents, tmtCents, nil
}

func computeStatutorySupplementalWithholding(priorSuppCents, grossVestCents int64) (int64, error) {
	endSupp, err := checkedAdd64(priorSuppCents, grossVestCents)
	if err != nil {
		return 0, err
	}
	var below22 int64
	if priorSuppCents < rsuSupplementalThresholdCents {
		below22 = min(endSupp, rsuSupplementalThresholdCents) - priorSuppCents
	}
	above37 := grossVestCents - below22
	num := new(big.Int).Mul(big.NewInt(below22), big.NewInt(rsuSupplementalLowerRateBps))
	if above37 > 0 {
		num.Add(num, new(big.Int).Mul(big.NewInt(above37), big.NewInt(rsuSupplementalUpperRateBps)))
	}
	return roundHalfAwayFromZero(num, big.NewInt(10000))
}

func computeProgressiveOrdinaryTaxChecked(taxableOrdinaryCents int64, brackets []specialist.FederalBracket2026) (int64, error) {
	if taxableOrdinaryCents <= 0 {
		return 0, nil
	}
	var prevCap int64
	totalTenThousandths := new(big.Int)
	for _, b := range brackets {
		if b.UpToCents == 0 {
			slice := taxableOrdinaryCents - prevCap
			if slice > 0 {
				totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(slice), big.NewInt(b.RateBps)))
			}
			break
		}
		if taxableOrdinaryCents <= prevCap {
			break
		}
		hi := min(taxableOrdinaryCents, b.UpToCents)
		if slice := hi - prevCap; slice > 0 {
			totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(slice), big.NewInt(b.RateBps)))
		}
		prevCap = b.UpToCents
	}
	return roundHalfAwayFromZero(totalTenThousandths, big.NewInt(10000))
}

func computeStackedLTCGTaxChecked(taxableOrdinaryCents, ltcgCents, top0Cents, top15Cents int64) (int64, error) {
	if ltcgCents <= 0 {
		return 0, nil
	}
	start := max(int64(0), taxableOrdinaryCents)
	end, err := checkedAdd64(start, ltcgCents)
	if err != nil {
		return 0, err
	}
	totalTenThousandths := new(big.Int)
	band15Lo := max(start, top0Cents)
	band15Hi := min(end, top15Cents)
	if band15Hi > band15Lo {
		totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(band15Hi-band15Lo), big.NewInt(1500)))
	}
	band20Lo := max(start, top15Cents)
	if end > band20Lo {
		totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(end-band20Lo), big.NewInt(2000)))
	}
	return roundHalfAwayFromZero(totalTenThousandths, big.NewInt(10000))
}

func computeNIITChecked(magiCents, niiCents, thresholdCents, rateBps int64) (int64, error) {
	if magiCents <= thresholdCents || niiCents <= 0 || rateBps <= 0 {
		return 0, nil
	}
	excess, err := checkedSub64(magiCents, thresholdCents)
	if err != nil {
		return 0, err
	}
	base := min(niiCents, excess)
	if base <= 0 {
		return 0, nil
	}
	num := new(big.Int).Mul(big.NewInt(base), big.NewInt(rateBps))
	return roundHalfAwayFromZero(num, big.NewInt(10000))
}
