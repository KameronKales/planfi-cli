package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/statetax"
)

// RothConversionComparisonRequest evaluates same-owner traditional IRA to Roth
// IRA conversion candidates for the decision tax year without mutating stored
// household state.
type RothConversionComparisonRequest struct {
	Scenario                   string              `json:"scenario,omitempty"`
	AccountIDs                 []string            `json:"accountIds,omitempty"`
	ExpectedRevisions          map[string]Revision `json:"expectedRevisions,omitempty"`
	Plan                       Plan                `json:"plan,omitzero"`
	SourceID                   string              `json:"sourceId"`
	DestinationID              string              `json:"destinationId"`
	Month                      int                 `json:"month"`
	Amounts                    []USD               `json:"amounts,omitempty"`
	PreferentialIncome         *USD                `json:"preferentialIncome,omitempty"`
	NetInvestmentIncome        *USD                `json:"netInvestmentIncome,omitempty"`
	StateCode                  *string             `json:"stateCode,omitempty"`
	StateTaxElection           *string             `json:"stateTaxElection,omitempty"`
	StateBaselineTaxableIncome *USD                `json:"stateBaselineTaxableIncome,omitempty"`
	RequiredTaxTreatments      []string            `json:"requiredTaxTreatments,omitempty"`
	hasPlan                    bool
}

// UnmarshalJSON validates the request envelope and plan structure while
// allowing optional financial-election omissions to be reported as
// insufficient_input by CompareRothConversions.
func (r *RothConversionComparisonRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Scenario                   *string             `json:"scenario,omitempty"`
		AccountIDs                 []string            `json:"accountIds,omitempty"`
		ExpectedRevisions          map[string]Revision `json:"expectedRevisions,omitempty"`
		Plan                       *json.RawMessage    `json:"plan,omitempty"`
		SourceID                   string              `json:"sourceId"`
		DestinationID              string              `json:"destinationId"`
		Month                      int                 `json:"month"`
		Amounts                    []USD               `json:"amounts,omitempty"`
		PreferentialIncome         *USD                `json:"preferentialIncome,omitempty"`
		NetInvestmentIncome        *USD                `json:"netInvestmentIncome,omitempty"`
		StateCode                  *string             `json:"stateCode,omitempty"`
		StateTaxElection           *string             `json:"stateTaxElection,omitempty"`
		StateBaselineTaxableIncome *USD                `json:"stateBaselineTaxableIncome,omitempty"`
		RequiredTaxTreatments      []string            `json:"requiredTaxTreatments,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	hasScenario := wire.Scenario != nil
	hasPlan := wire.Plan != nil && len(bytes.TrimSpace(*wire.Plan)) > 0
	if hasScenario && strings.TrimSpace(*wire.Scenario) == "" {
		return contractjson.At("scenario", errors.New("scenario must be nonblank"))
	}
	if hasScenario && hasPlan {
		return contractjson.At("scenario", errors.New("supply either scenario or plan, not both"))
	}
	if !hasScenario && wire.AccountIDs != nil {
		return contractjson.At("accountIds", errors.New("accountIds requires a saved scenario"))
	}
	if !hasScenario && wire.ExpectedRevisions != nil {
		return contractjson.At("expectedRevisions", errors.New("expectedRevisions requires a saved scenario"))
	}
	if !hasScenario && !hasPlan {
		return contractjson.At("plan", errors.New("supply either plan or scenario"))
	}
	if err := validateRothInventorySelection(wire.AccountIDs, wire.ExpectedRevisions); err != nil {
		return err
	}
	var decoded Plan
	if hasPlan {
		if _, err := planwire.ToEngineStructure(*wire.Plan); err != nil {
			return contractjson.At("plan", err)
		}
		type rawPlan Plan
		var p rawPlan
		if err := json.Unmarshal(*wire.Plan, &p); err != nil {
			return contractjson.At("plan", contractjson.Invalid(err))
		}
		decoded = Plan(p)
	}
	scenario := ""
	if wire.Scenario != nil {
		scenario = *wire.Scenario
	}
	*r = RothConversionComparisonRequest{
		Scenario:                   scenario,
		AccountIDs:                 wire.AccountIDs,
		ExpectedRevisions:          wire.ExpectedRevisions,
		Plan:                       decoded,
		SourceID:                   wire.SourceID,
		DestinationID:              wire.DestinationID,
		Month:                      wire.Month,
		Amounts:                    wire.Amounts,
		PreferentialIncome:         wire.PreferentialIncome,
		NetInvestmentIncome:        wire.NetInvestmentIncome,
		StateCode:                  wire.StateCode,
		StateTaxElection:           wire.StateTaxElection,
		StateBaselineTaxableIncome: wire.StateBaselineTaxableIncome,
		RequiredTaxTreatments:      wire.RequiredTaxTreatments,
		hasPlan:                    hasPlan,
	}
	return nil
}

func validateRothStateInputs(req RothConversionComparisonRequest) error {
	if req.StateCode == nil {
		if req.StateTaxElection != nil {
			return contractjson.At("stateTaxElection", errors.New("stateTaxElection requires stateCode"))
		}
		if req.StateBaselineTaxableIncome != nil {
			return contractjson.At("stateBaselineTaxableIncome", errors.New("stateBaselineTaxableIncome requires stateCode"))
		}
		return nil
	}
	code := *req.StateCode
	if !statetax.ValidStateCodeFormat(code) {
		return contractjson.At("stateCode", statetax.ErrMalformedStateCode)
	}
	if req.StateTaxElection != nil {
		election := *req.StateTaxElection
		if !statetax.IsKnownElection(election) {
			return contractjson.At("stateTaxElection", fmt.Errorf("unknown stateTaxElection %q", election))
		}
		if !statetax.ElectionMatchesState(code, election) {
			return contractjson.At("stateTaxElection", fmt.Errorf("stateTaxElection %q does not match stateCode %q", election, code))
		}
	}
	if req.StateBaselineTaxableIncome != nil {
		if req.StateBaselineTaxableIncome.Cents() < 0 {
			return contractjson.At("stateBaselineTaxableIncome", errors.New("stateBaselineTaxableIncome must be nonnegative"))
		}
		if code == "FL" {
			return contractjson.At("stateBaselineTaxableIncome", errors.New("stateBaselineTaxableIncome is not accepted for FL"))
		}
	}
	return nil
}

func validateRothInventorySelection(accountIDs []string, expectedRevisions map[string]Revision) error {
	if accountIDs != nil {
		if len(accountIDs) == 0 {
			return contractjson.At("accountIds", errors.New("accountIds must contain at least one account ID"))
		}
		for i, id := range accountIDs {
			if strings.TrimSpace(id) == "" {
				return contractjson.At("accountIds", contractjson.At(strconv.Itoa(i), errors.New("account ID must be nonblank")))
			}
		}
	}
	if expectedRevisions != nil && len(accountIDs) == 0 {
		return contractjson.At("expectedRevisions", errors.New("expectedRevisions requires accountIds"))
	}
	return validateExpectedRevisions("expectedRevisions", expectedRevisions)
}

// RothConversionComparisonResult reports exact threshold ceilings and
// forecast-replayed conversion candidates for a single tax year.
type RothConversionComparisonResult struct {
	Status            string                    `json:"status"`
	IncomeYear        int                       `json:"incomeYear"`
	Months            int                       `json:"months"`
	RulesVersion      string                    `json:"rulesVersion"`
	StateCode         string                    `json:"stateCode,omitempty"`
	StateRulesVersion string                    `json:"stateRulesVersion,omitempty"`
	Issues            []RothConversionIssue     `json:"issues"`
	Exclusions        []string                  `json:"exclusions"`
	Thresholds        []RothConversionThreshold `json:"thresholds"`
	Candidates        []RothConversionCandidate `json:"candidates"`
}

// RothConversionIssue identifies a missing financial election or unsupported
// treatment blocking a complete comparison.
type RothConversionIssue struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

// RothConversionThreshold reports one federal bracket, Marketplace cliff, or
// Medicare IRMAA surcharge ceiling and the maximum executable gross conversion.
type RothConversionThreshold struct {
	Kind           string `json:"kind"`
	Status         string `json:"status"`
	BaselineIncome *USD   `json:"baselineIncome,omitempty"`
	IncomeCeiling  *USD   `json:"incomeCeiling,omitempty"`
	MaxConversion  *USD   `json:"maxConversion,omitempty"`
	PremiumYear    int    `json:"premiumYear,omitempty"`
	TableEdition   string `json:"tableEdition,omitempty"`
}

// RothConversionCandidate reports one deduplicated gross conversion amount and
// its forecast-replayed tax, premium and cash outcomes.
type RothConversionCandidate struct {
	Amount                USD      `json:"amount"`
	Reasons               []string `json:"reasons"`
	Status                string   `json:"status"`
	OrdinaryTaxableIncome *USD     `json:"ordinaryTaxableIncome,omitempty"`
	FederalIncomeTax      *USD     `json:"federalIncomeTax,omitempty"`
	DeltaFederalIncomeTax *USD     `json:"deltaFederalIncomeTax,omitempty"`
	PreferentialTax       *USD     `json:"preferentialTax,omitempty"`
	DeltaPreferentialTax  *USD     `json:"deltaPreferentialTax,omitempty"`
	NIITMAGI              *USD     `json:"niitMagi,omitempty"`
	NIITTax               *USD     `json:"niitTax,omitempty"`
	DeltaNIITTax          *USD     `json:"deltaNiitTax,omitempty"`
	StateIncomeTax        *USD     `json:"stateIncomeTax,omitempty"`
	DeltaStateIncomeTax   *USD     `json:"deltaStateIncomeTax,omitempty"`
	CashAtMonth12         *USD     `json:"cashAtMonth12,omitempty"`
	CashAtHorizon         *USD     `json:"cashAtHorizon,omitempty"`
	MarketplaceMAGI       *USD     `json:"marketplaceMagi,omitempty"`
	MarketplaceCredit     *USD     `json:"marketplaceCredit,omitempty"`
	MarketplaceNetPremium *USD     `json:"marketplaceNetPremium,omitempty"`
	IRMAAMAGI             *USD     `json:"irmaaMagi,omitempty"`
	IRMAASurcharge        *USD     `json:"irmaaSurcharge,omitempty"`
}

var rothExclusions = []string{
	"state_tax",
	"preferential_gains",
	"niit",
	"itemized_deductions",
	"irmaa_appeal",
}

var rothExclusionMessages = map[string]string{
	"state_tax":           "State and local income taxes are excluded from compare-roth-conversions.",
	"preferential_gains":  "Preferential capital gains and qualified dividend stacking are excluded from compare-roth-conversions.",
	"niit":                "Net Investment Income Tax (3.8% NIIT) is excluded from compare-roth-conversions.",
	"itemized_deductions": "Itemized deductions are excluded; only the federal standard and senior deductions are modeled.",
	"irmaa_appeal":        "Medicare IRMAA life-changing-event appeals (Form SSA-44) are excluded from compare-roth-conversions.",
}

var rothReasonOrder = []string{
	"baseline",
	"ordinary_bracket",
	"marketplace_400_fpl",
	"medicare_irmaa",
	"all_caps",
	"caller",
}

func (p Plan) engineDocumentStructure() (json.RawMessage, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, contractjson.Invalid(err)
	}
	return planwire.ToEngineStructure(raw)
}

func rothHasModeledSocialSecurity(plan Plan) bool {
	if len(plan.SocialSecurity) > 0 {
		return true
	}
	for _, e := range plan.LifeEvents {
		if e.Type != LifeEventsTypeKindEarnerDeath || e.Parameters == nil {
			continue
		}
		if e.Parameters.SSSurvivorAnnualBenefit != nil && e.Parameters.SSSurvivorAnnualBenefit.Cents() > 0 {
			return true
		}
		if e.Parameters.SSSurvivorElection != nil && e.Parameters.SSSurvivorElection.MonthlyEntitlement.Cents() > 0 {
			return true
		}
	}
	return false
}

// CompareRothConversions resolves an optional saved household scenario (including
// effective linked Budget cash and optional dated investment account overlays)
// in one read-only snapshot and evaluates single-year Roth conversion candidates
// without mutating stored household state.
func (h *Household) CompareRothConversions(ctx context.Context, req RothConversionComparisonRequest) (RothConversionComparisonResult, error) {
	var empty RothConversionComparisonResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if req.Scenario == "" {
		if req.AccountIDs != nil {
			return empty, contractjson.At("accountIds", errors.New("accountIds requires a saved scenario"))
		}
		if req.ExpectedRevisions != nil {
			return empty, contractjson.At("expectedRevisions", errors.New("expectedRevisions requires a saved scenario"))
		}
		return CompareRothConversions(ctx, req)
	}
	if req.hasPlan || !reflect.ValueOf(req.Plan).IsZero() {
		return empty, contractjson.At("scenario", errors.New("supply either scenario or plan, not both"))
	}
	if err := validScenarioID(req.Scenario); err != nil {
		return empty, contractjson.At("scenario", err)
	}
	if err := validateRothInventorySelection(req.AccountIDs, req.ExpectedRevisions); err != nil {
		return empty, err
	}
	if err := validateRothStateInputs(req); err != nil {
		return empty, err
	}
	plan, err := transaction(ctx, h.db.View, func(tx household.Reader) (Plan, error) {
		s, err := invest.EffectiveScenario(tx, req.Scenario, time.Now().UTC())
		if err != nil {
			return Plan{}, err
		}
		plan, err := decodeStoredPlan(s.Input)
		if err != nil {
			return Plan{}, err
		}
		if len(req.AccountIDs) > 0 || len(req.ExpectedRevisions) > 0 {
			if _, err := applyInventorySelection(ctx, tx, &plan, InventoryForecastRequest{
				Scenario:          req.Scenario,
				AccountIDs:        req.AccountIDs,
				ExpectedRevisions: req.ExpectedRevisions,
			}); err != nil {
				return Plan{}, err
			}
		}
		return plan, nil
	})
	if err != nil {
		return empty, err
	}
	req.Scenario = ""
	req.AccountIDs = nil
	req.ExpectedRevisions = nil
	req.Plan = plan
	req.hasPlan = true
	return CompareRothConversions(ctx, req)
}

// CompareRothConversions computes exact single-year Roth conversion headroom
// to the next federal ordinary bracket, ACA Marketplace 400% FPL cliff, and
// Medicare IRMAA tier, then replays each candidate through the forecast engine.
func CompareRothConversions(ctx context.Context, req RothConversionComparisonRequest) (RothConversionComparisonResult, error) {
	var empty RothConversionComparisonResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if req.Scenario != "" {
		return empty, contractjson.At("scenario", errors.New("saved scenario requires a Household; use Household.CompareRothConversions"))
	}
	if req.AccountIDs != nil {
		return empty, contractjson.At("accountIds", errors.New("accountIds requires a saved scenario"))
	}
	if req.ExpectedRevisions != nil {
		return empty, contractjson.At("expectedRevisions", errors.New("expectedRevisions requires a saved scenario"))
	}
	if strings.TrimSpace(req.SourceID) == "" {
		return empty, contractjson.At("sourceId", errors.New("supply a nonblank traditional IRA sourceId"))
	}
	if strings.TrimSpace(req.DestinationID) == "" {
		return empty, contractjson.At("destinationId", errors.New("supply a nonblank Roth IRA destinationId"))
	}
	if req.Month < 1 || req.Month > 12 {
		return empty, contractjson.At("month", errors.New("month must be between 1 and 12"))
	}
	if len(req.Amounts) > 16 {
		return empty, contractjson.At("amounts", errors.New("supply at most 16 conversion amounts"))
	}
	for i, amt := range req.Amounts {
		if amt.Cents() < 0 {
			return empty, contractjson.At("amounts", contractjson.At(strconv.Itoa(i), errors.New("conversion amount must be nonnegative")))
		}
	}
	if req.PreferentialIncome != nil && req.PreferentialIncome.Cents() < 0 {
		return empty, contractjson.At("preferentialIncome", errors.New("preferentialIncome must be nonnegative"))
	}
	if req.NetInvestmentIncome != nil && req.NetInvestmentIncome.Cents() < 0 {
		return empty, contractjson.At("netInvestmentIncome", errors.New("netInvestmentIncome must be nonnegative"))
	}
	if err := validateRothStateInputs(req); err != nil {
		return empty, err
	}
	for i, treatment := range req.RequiredTaxTreatments {
		if _, ok := rothExclusionMessages[treatment]; !ok {
			return empty, contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("unknown required tax treatment %q", treatment)))
		}
	}
	if _, err := req.Plan.engineDocumentStructure(); err != nil {
		return empty, contractjson.At("plan", err)
	}
	rmd := req.Plan.HouseholdRMD
	if rmd == nil {
		return empty, contractjson.At("plan", contractjson.At("householdRmd", errors.New("supply householdRmd with traditional and Roth IRA accounts")))
	}
	sourceIdx := -1
	for i, acc := range rmd.Accounts {
		if acc.ID != nil && *acc.ID == req.SourceID {
			sourceIdx = i
			break
		}
	}
	if sourceIdx < 0 {
		return empty, contractjson.At("sourceId", fmt.Errorf("traditional IRA %q not found in householdRmd.accounts", req.SourceID))
	}
	destIdx := -1
	for i, acc := range rmd.RothAccounts {
		if acc.ID == req.DestinationID {
			destIdx = i
			break
		}
	}
	if destIdx < 0 {
		return empty, contractjson.At("destinationId", fmt.Errorf("Roth IRA %q not found in householdRmd.rothAccounts", req.DestinationID))
	}
	sourceOwner := ""
	if rmd.Accounts[sourceIdx].OwnerID != nil {
		sourceOwner = strings.TrimSpace(*rmd.Accounts[sourceIdx].OwnerID)
	}
	if sourceOwner == "" {
		return empty, contractjson.At("sourceId", errors.New("selected traditional IRA must have a nonblank ownerId"))
	}
	destOwner := strings.TrimSpace(rmd.RothAccounts[destIdx].OwnerID)
	if destOwner == "" || destOwner != sourceOwner {
		return empty, contractjson.At("destinationId", errors.New("sourceId and destinationId must belong to the same owner"))
	}

	incomeYear := int(rmd.FirstCalendarYear)
	for i, conv := range rmd.Conversions {
		if int(conv.Year) == incomeYear {
			return empty, contractjson.At("plan", contractjson.At("householdRmd", contractjson.At("conversions", contractjson.At(strconv.Itoa(i),
				fmt.Errorf("baseline plan already schedules a %d Roth conversion; remove it before comparing candidates", incomeYear)))))
		}
	}

	months := 12
	if rmd.MedicareSurcharges != nil {
		months = 36
	}
	rulesVersion := specialist.TaxRulesInfo().RulesVersion

	var unsupportedIssues []RothConversionIssue
	var insufficientIssues []RothConversionIssue

	// Decision year and filing status scope.
	incomeYearSupported := incomeYear == 2026
	if !incomeYearSupported {
		unsupportedIssues = append(unsupportedIssues, RothConversionIssue{
			Code:    "unsupported_tax_year",
			Pointer: "/plan/householdRmd/firstCalendarYear",
			Message: fmt.Sprintf("Tax year %d is not supported; compare-roth-conversions currently supports tax year 2026.", incomeYear),
		})
	}

	// Resolve effective decision-year elections (top-level + annual override).
	effectiveStatus := rmd.FilingStatus
	statusPointer := "/plan/householdRmd/filingStatus"
	effectiveFunding := rmd.IncomeTaxFunding
	fundingOverrideIdx := -1
	effectiveSenior := rmd.SeniorDeductions
	for i := range rmd.AnnualTaxAssumptions {
		row := &rmd.AnnualTaxAssumptions[i]
		if int(row.Year) != incomeYear {
			continue
		}
		if row.FilingStatus != nil {
			effectiveStatus = *row.FilingStatus
			statusPointer = fmt.Sprintf("/plan/householdRmd/annualTaxAssumptions/%d/filingStatus", i)
		}
		if row.IncomeTaxFunding != nil {
			effectiveFunding = row.IncomeTaxFunding
			fundingOverrideIdx = i
		}
		if row.SeniorDeductions != nil {
			effectiveSenior = row.SeniorDeductions
		}
	}
	filingStatusSupported := effectiveStatus == FilingStatusSingle || effectiveStatus == FilingStatusMarriedJoint
	if !filingStatusSupported {
		unsupportedIssues = append(unsupportedIssues, RothConversionIssue{
			Code:    "unsupported_filing_status",
			Pointer: statusPointer,
			Message: "compare-roth-conversions currently supports single and married_joint filing statuses only.",
		})
	}

	// Modeled plan elections requiring excluded tax treatments (checked before
	// state opt-in resolution so legacy plan-level state conflicts fail closed).
	planUnsupported := checkUnsupportedRothElections(req.Plan, incomeYear)
	hasPlanStateConflict := false
	for _, iss := range planUnsupported {
		if iss.Code == "state_tax" {
			hasPlanStateConflict = true
			break
		}
	}

	// Resolve opt-in state income tax schedule and completeness.
	var (
		stateSchedule      *statetax.Schedule
		stateBaselineCents int64
		stateTaxActive     bool
	)
	if req.StateCode != nil {
		code := *req.StateCode
		if !statetax.SupportedState(code) {
			unsupportedIssues = append(unsupportedIssues, RothConversionIssue{
				Code:    "state_tax",
				Pointer: "/stateCode",
				Message: fmt.Sprintf("State income tax is not supported for %s in compare-roth-conversions.", code),
			})
		} else if req.StateTaxElection != nil && *req.StateTaxElection == statetax.ElectionOther {
			unsupportedIssues = append(unsupportedIssues, RothConversionIssue{
				Code:    "state_tax",
				Pointer: "/stateTaxElection",
				Message: "State tax election \"other\" is outside supported full-year state tax scope.",
			})
		} else {
			if req.StateTaxElection == nil {
				insufficientIssues = append(insufficientIssues, RothConversionIssue{
					Code:    "missing_state_tax_election",
					Pointer: "/stateTaxElection",
					Message: fmt.Sprintf("Supply stateTaxElection to model %s state income tax.", code),
				})
			}
			if code == "MA" && req.StateBaselineTaxableIncome == nil {
				insufficientIssues = append(insufficientIssues, RothConversionIssue{
					Code:    "missing_state_taxable_income",
					Pointer: "/stateBaselineTaxableIncome",
					Message: "Supply explicit stateBaselineTaxableIncome (including 0.00) to model MA state income tax.",
				})
			}
			if incomeYearSupported && filingStatusSupported && !hasPlanStateConflict &&
				req.StateTaxElection != nil && (code != "MA" || req.StateBaselineTaxableIncome != nil) {
				sched, err := statetax.Lookup(incomeYear, code, string(effectiveStatus))
				if err == nil {
					stateSchedule = &sched
					if req.StateBaselineTaxableIncome != nil {
						stateBaselineCents = req.StateBaselineTaxableIncome.Cents()
					}
					stateTaxActive = true
				}
			}
		}
	}

	// Caller-flagged required tax treatments.
	for i, treatment := range req.RequiredTaxTreatments {
		if treatment == "preferential_gains" && req.PreferentialIncome != nil {
			continue
		}
		if treatment == "niit" && req.NetInvestmentIncome != nil {
			continue
		}
		if treatment == "state_tax" && stateTaxActive {
			continue
		}
		unsupportedIssues = append(unsupportedIssues, RothConversionIssue{
			Code:    treatment,
			Pointer: fmt.Sprintf("/requiredTaxTreatments/%d", i),
			Message: rothExclusionMessages[treatment],
		})
	}

	unsupportedIssues = append(unsupportedIssues, planUnsupported...)

	exclusions := make([]string, 0, len(rothExclusions))
	for _, ex := range rothExclusions {
		if ex == "state_tax" && stateTaxActive {
			continue
		}
		if ex == "preferential_gains" && req.PreferentialIncome != nil {
			continue
		}
		if ex == "niit" && req.NetInvestmentIncome != nil {
			continue
		}
		exclusions = append(exclusions, ex)
	}
	baseResult := RothConversionComparisonResult{
		IncomeYear:   incomeYear,
		Months:       months,
		RulesVersion: rulesVersion,
		Issues:       []RothConversionIssue{},
		Exclusions:   exclusions,
		Thresholds:   []RothConversionThreshold{},
		Candidates:   []RothConversionCandidate{},
	}

	// Required financial elections (checked before full forecast validation).
	ownerOrder := make([]string, 0, len(rmd.Accounts))
	firstOwnerIdx := map[string]int{}
	ownerBasis := map[string]*USD{}
	for i, acc := range rmd.Accounts {
		owner := ""
		if acc.OwnerID != nil {
			owner = strings.TrimSpace(*acc.OwnerID)
		}
		if owner == "" {
			insufficientIssues = append(insufficientIssues, RothConversionIssue{
				Code:    "missing_opening_nondeductible_basis",
				Pointer: fmt.Sprintf("/plan/householdRmd/accounts/%d/ownerId", i),
				Message: "Identify every traditional IRA owner and supply each owner's openingNondeductibleBasis (including 0.00).",
			})
			continue
		}
		if _, seen := firstOwnerIdx[owner]; !seen {
			firstOwnerIdx[owner] = i
			ownerOrder = append(ownerOrder, owner)
		}
		if acc.OpeningNondeductibleBasis != nil {
			ownerBasis[owner] = acc.OpeningNondeductibleBasis
		}
	}
	for _, owner := range ownerOrder {
		if ownerBasis[owner] == nil {
			insufficientIssues = append(insufficientIssues, RothConversionIssue{
				Code:    "missing_opening_nondeductible_basis",
				Pointer: fmt.Sprintf("/plan/householdRmd/accounts/%d/openingNondeductibleBasis", firstOwnerIdx[owner]),
				Message: fmt.Sprintf("Supply explicit openingNondeductibleBasis (including 0.00) once for traditional IRA owner %q.", owner),
			})
		}
	}
	if effectiveFunding == nil {
		insufficientIssues = append(insufficientIssues, RothConversionIssue{
			Code:    "missing_income_tax_funding",
			Pointer: "/plan/householdRmd/incomeTaxFunding",
			Message: "Supply householdRmd.incomeTaxFunding (or a decision-year annualTaxAssumptions override) to model federal tax and cash settlement.",
		})
	}
	if effectiveSenior == nil {
		insufficientIssues = append(insufficientIssues, RothConversionIssue{
			Code:    "missing_senior_deductions",
			Pointer: "/plan/householdRmd/seniorDeductions",
			Message: "Supply householdRmd.seniorDeductions (or a decision-year annualTaxAssumptions override) with taxpayer birth dates.",
		})
	}
	if rothHasModeledSocialSecurity(req.Plan) && (effectiveFunding == nil || effectiveFunding.SocialSecurityTax == nil) {
		ptr := "/plan/householdRmd/incomeTaxFunding/socialSecurityTax"
		if fundingOverrideIdx >= 0 {
			ptr = fmt.Sprintf("/plan/householdRmd/annualTaxAssumptions/%d/incomeTaxFunding/socialSecurityTax", fundingOverrideIdx)
		}
		insufficientIssues = append(insufficientIssues, RothConversionIssue{
			Code:    "missing_social_security_tax",
			Pointer: ptr,
			Message: "Elect incomeTaxFunding.socialSecurityTax when Social Security benefits are present in the plan.",
		})
	}
	if mc := rmd.MedicareSurcharges; mc != nil {
		histYears := map[int]bool{}
		for _, h := range mc.HistoricalIncome {
			histYears[int(h.IncomeYear)] = true
		}
		needsFutureTable := false
		missingHist := map[int]bool{}
		for _, person := range mc.People {
			for _, win := range []*MedicareCoverageMonths{person.PartB, person.PartD} {
				if win == nil {
					continue
				}
				start, e1 := time.Parse("2006-01", win.StartMonth)
				end, e2 := time.Parse("2006-01", win.EndMonth)
				if e1 != nil || e2 != nil {
					continue
				}
				for y := start.Year(); y <= end.Year(); y++ {
					if y > 2027 && (mc.FutureTable == nil || *mc.FutureTable != HouseholdRMDMedicareSurchargesFutureTableKindFreeze2027) {
						needsFutureTable = true
					}
					if y-2 < incomeYear && !histYears[y-2] {
						missingHist[y-2] = true
					}
				}
			}
		}
		if needsFutureTable {
			insufficientIssues = append(insufficientIssues, RothConversionIssue{
				Code:    "missing_medicare_future_table",
				Pointer: "/plan/householdRmd/medicareSurcharges/futureTable",
				Message: "Elect futureTable freeze_2027 to price Medicare IRMAA coverage after 2027.",
			})
		}
		if len(missingHist) > 0 {
			years := make([]int, 0, len(missingHist))
			for y := range missingHist {
				years = append(years, y)
			}
			sort.Ints(years)
			for _, y := range years {
				insufficientIssues = append(insufficientIssues, RothConversionIssue{
					Code:    "missing_medicare_historical_income",
					Pointer: "/plan/householdRmd/medicareSurcharges/historicalIncome",
					Message: fmt.Sprintf("Supply historicalIncome MAGI and filing status for %d to price %d Medicare coverage.", y, y+2),
				})
			}
		}
	}

	// Nonzero owner basis with growth or scheduled contributions in decision year.
	for i, acc := range rmd.Accounts {
		if acc.OwnerID == nil {
			continue
		}
		b := ownerBasis[strings.TrimSpace(*acc.OwnerID)]
		if b == nil || b.Cents() <= 0 {
			continue
		}
		if acc.AnnualReturn != 0 {
			unsupportedIssues = append(unsupportedIssues, RothConversionIssue{
				Code:    "unsupported_basis_with_growth",
				Pointer: fmt.Sprintf("/plan/householdRmd/accounts/%d/annualReturn", i),
				Message: "Nonzero owner IRA basis with nonzero annualReturn in the decision year is not supported.",
			})
		}
		for j, sched := range acc.Contributions {
			if int(sched.StartYear) <= incomeYear && int(sched.EndYear) >= incomeYear && (sched.AnnualEmployee.Cents() > 0 || sched.AnnualEmployer.Cents() > 0) {
				unsupportedIssues = append(unsupportedIssues, RothConversionIssue{
					Code:    "unsupported_basis_with_contributions",
					Pointer: fmt.Sprintf("/plan/householdRmd/accounts/%d/contributions/%d", i, j),
					Message: "Nonzero owner IRA basis with scheduled IRA contributions in the decision year is not supported.",
				})
			}
		}
		if acc.SourceEarnerID != nil && strings.TrimSpace(*acc.SourceEarnerID) != "" {
			unsupportedIssues = append(unsupportedIssues, RothConversionIssue{
				Code:    "unsupported_basis_with_contributions",
				Pointer: fmt.Sprintf("/plan/householdRmd/accounts/%d/sourceEarnerId", i),
				Message: "Nonzero owner IRA basis with linked workplace IRA contributions in the decision year is not supported.",
			})
		}
	}

	if len(unsupportedIssues) > 0 {
		baseResult.Status = "unsupported"
		baseResult.Issues = unsupportedIssues
		return baseResult, nil
	}
	if len(insufficientIssues) > 0 {
		baseResult.Status = "insufficient_input"
		baseResult.Issues = insufficientIssues
		return baseResult, nil
	}

	// Full forecast validation and baseline projection.
	rawBaseline, err := req.Plan.engineDocument()
	if err != nil {
		return empty, contractjson.At("plan", err)
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	history, err := invest.BundledHistory()
	if err != nil {
		return empty, err
	}
	capture := &specialist.RothConversionCapture{
		SourceID:         req.SourceID,
		Month:            req.Month,
		CashAnnualReturn: req.Plan.Cash.AnnualAppreciationRate,
	}
	if req.PreferentialIncome != nil {
		capture.HasPreferentialIncome = true
		capture.PreferentialIncomeCents = req.PreferentialIncome.Cents()
	}
	if req.NetInvestmentIncome != nil {
		capture.HasNetInvestmentIncome = true
		capture.NetInvestmentIncomeCents = req.NetInvestmentIncome.Cents()
	}
	if stateTaxActive {
		capture.StateSchedule = stateSchedule
		capture.StateBaselineTaxableCents = stateBaselineCents
	}
	report, err := engine.ProjectContextWithRothCapture(ctx, planwire.Projection{Numeric: rawBaseline, Reported: rawBaseline}, months, history, capture)
	if err != nil {
		return empty, err
	}
	baselineRows, err := decodeMonthlyReport(ctx, report, months, nil)
	if err != nil {
		return empty, err
	}
	eval, err := capture.Evaluator()
	if err != nil {
		return empty, err
	}

	rmdBlocked := eval.RMDBlocked()
	maxSourceCents := eval.MaxSourceCents()
	if stateTaxActive {
		if _, err := statetax.CheckedAddCents(stateBaselineCents, maxSourceCents); err != nil {
			return empty, contractjson.At("stateBaselineTaxableIncome", err)
		}
		for _, amt := range req.Amounts {
			if _, err := statetax.CheckedAddCents(stateBaselineCents, amt.Cents()); err != nil {
				return empty, contractjson.At("stateBaselineTaxableIncome", err)
			}
		}
	}

	replayCandidate := func(cents int64) ([]MonthBalance, bool, error) {
		if cents == 0 {
			return baselineRows, true, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		planCopy := clonePlanWithConversion(req.Plan, HouseholdRothConversion{
			SourceID:         req.SourceID,
			DestinationID:    req.DestinationID,
			Year:             Integer(incomeYear),
			Month:            Integer(req.Month),
			Amount:           USDFromCents(cents),
			TaxPaymentSource: HouseholdRMDConversionsTaxPaymentSourceKindCash,
		})
		rawCopy, err := planCopy.engineDocument()
		if err != nil {
			return nil, false, err
		}
		var rows []MonthBalance
		if stateTaxActive {
			if deltaState := eval.Probe(cents).DeltaStateTaxCents; deltaState > 0 {
				rep, repErr := engine.ProjectContextWithRothCapture(ctx, planwire.Projection{Numeric: rawCopy, Reported: rawCopy}, months, history, &specialist.RothConversionCapture{
					Month:                   req.Month,
					ExtraConversionTaxCents: deltaState,
				})
				if repErr != nil {
					err = repErr
				} else {
					rows, err = decodeMonthlyReport(ctx, rep, months, nil)
				}
			} else {
				rows, err = project(ctx, rawCopy, months, history)
			}
		} else {
			rows, err = project(ctx, rawCopy, months, history)
		}
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, false, err
			}
			if strings.Contains(err.Error(), "householdRmd.conversions: insufficient cash") ||
				strings.Contains(err.Error(), "householdBenefits: insufficient cash") {
				return nil, false, nil
			}
			return nil, false, err
		}
		return rows, true, nil
	}

	// Determine the largest cash-executable gross conversion in [0, maxSourceCents].
	maxExecutableCents := int64(0)
	if !rmdBlocked && maxSourceCents > 0 {
		if eval.Probe(maxSourceCents).CashSufficient {
			maxExecutableCents = maxSourceCents
		} else {
			lo, hi := int64(0), maxSourceCents
			for lo+1 < hi {
				if err := ctx.Err(); err != nil {
					return empty, err
				}
				mid := lo + (hi-lo)/2
				if eval.Probe(mid).CashSufficient {
					lo = mid
				} else {
					hi = mid
				}
			}
			maxExecutableCents = lo
		}
		// Verify the exact cash boundary against the ordinary forecast replay
		// when same-month nonzero-basis RMDs or householdBenefits transfers
		// could shift available cash across the projection horizon.
		if eval.NeedsCashReplayVerification() && maxExecutableCents > 0 {
			_, ok, err := replayCandidate(maxExecutableCents)
			if err != nil {
				return empty, err
			}
			if !ok {
				lo, hi := int64(0), maxExecutableCents
				for lo+1 < hi {
					if err := ctx.Err(); err != nil {
						return empty, err
					}
					mid := lo + (hi-lo)/2
					_, midOK, err := replayCandidate(mid)
					if err != nil {
						return empty, err
					}
					if midOK {
						lo = mid
					} else {
						hi = mid
					}
				}
				maxExecutableCents = lo
			} else if maxExecutableCents < maxSourceCents {
				pNext := eval.Probe(maxExecutableCents + 1)
				if pNext.CashSufficient || (pNext.DeltaPreferentialTaxCents+pNext.DeltaNIITTaxCents == 0) {
					_, nextOK, err := replayCandidate(maxExecutableCents + 1)
					if err != nil {
						return empty, err
					}
					if nextOK {
						lo, hi := maxExecutableCents+1, maxSourceCents
						for lo < hi {
							if err := ctx.Err(); err != nil {
								return empty, err
							}
							mid := lo + (hi-lo+1)/2
							pMid := eval.Probe(mid)
							if pMid.DeltaPreferentialTaxCents+pMid.DeltaNIITTaxCents > 0 && !pMid.CashSufficient {
								hi = mid - 1
								continue
							}
							_, midOK, err := replayCandidate(mid)
							if err != nil {
								return empty, err
							}
							if midOK {
								lo = mid
							} else {
								hi = mid - 1
							}
						}
						maxExecutableCents = lo
					}
				}
			}
		}
	}

	classifyMax := func(c int64) string {
		if rmdBlocked {
			return "rmd_blocked"
		}
		if c == maxSourceCents {
			return "source_limited"
		}
		if c == maxExecutableCents {
			return "cash_limited"
		}
		return "at_threshold"
	}

	searchCeiling := func(within func(specialist.RothProbe) bool) (int64, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if maxExecutableCents == 0 || within(eval.Probe(maxExecutableCents)) {
			return maxExecutableCents, nil
		}
		lo, hi := int64(0), maxExecutableCents
		for lo+1 < hi {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			mid := lo + (hi-lo)/2
			if within(eval.Probe(mid)) {
				lo = mid
			} else {
				hi = mid
			}
		}
		return lo, nil
	}

	p0 := eval.Probe(0)
	thresholds := make([]RothConversionThreshold, 0, 3)

	// 1. Federal ordinary bracket threshold.
	baseTaxableUSD, err := projectedUSD(p0.OrdinaryTaxableBase)
	if err != nil {
		return empty, err
	}
	if ceiling, hasNext := eval.OrdinaryBracketCeiling(p0.OrdinaryTaxableBase); !hasNext {
		thresholds = append(thresholds, RothConversionThreshold{
			Kind:           "ordinary_bracket",
			Status:         "no_next_threshold",
			BaselineIncome: &baseTaxableUSD,
		})
	} else {
		ceilingUSD, err := projectedUSD(ceiling)
		if err != nil {
			return empty, err
		}
		cStar, err := searchCeiling(func(p specialist.RothProbe) bool { return p.OrdinaryTaxableBase <= ceiling })
		if err != nil {
			return empty, err
		}
		maxUSD := USDFromCents(cStar)
		thresholds = append(thresholds, RothConversionThreshold{
			Kind:           "ordinary_bracket",
			Status:         classifyMax(cStar),
			BaselineIncome: &baseTaxableUSD,
			IncomeCeiling:  &ceilingUSD,
			MaxConversion:  &maxUSD,
		})
	}

	// 2. ACA Marketplace 400% FPL cliff threshold.
	acaApplicable, acaCeiling := eval.MarketplaceThreshold()
	if !acaApplicable {
		thresholds = append(thresholds, RothConversionThreshold{
			Kind:   "marketplace_400_fpl",
			Status: "not_applicable",
		})
	} else {
		baseMagiUSD, err := projectedUSD(p0.MarketplaceMAGI)
		if err != nil {
			return empty, err
		}
		ceilingUSD, err := projectedUSD(acaCeiling)
		if err != nil {
			return empty, err
		}
		if p0.MarketplaceMAGI > acaCeiling {
			thresholds = append(thresholds, RothConversionThreshold{
				Kind:           "marketplace_400_fpl",
				Status:         "already_above",
				BaselineIncome: &baseMagiUSD,
				IncomeCeiling:  &ceilingUSD,
			})
		} else {
			cStar, err := searchCeiling(func(p specialist.RothProbe) bool { return p.MarketplaceMAGI <= acaCeiling })
			if err != nil {
				return empty, err
			}
			maxUSD := USDFromCents(cStar)
			thresholds = append(thresholds, RothConversionThreshold{
				Kind:           "marketplace_400_fpl",
				Status:         classifyMax(cStar),
				BaselineIncome: &baseMagiUSD,
				IncomeCeiling:  &ceilingUSD,
				MaxConversion:  &maxUSD,
			})
		}
	}

	// 3. Medicare IRMAA two-year lookback threshold.
	irmaaApplicable, premYear, tableEdition, irmaaCeiling, irmaaHasNext := eval.MedicareIRMAAThreshold(p0.IRMAAMAGI)
	if !irmaaApplicable {
		thresholds = append(thresholds, RothConversionThreshold{
			Kind:   "medicare_irmaa",
			Status: "not_applicable",
		})
	} else {
		baseMagiUSD, err := projectedUSD(p0.IRMAAMAGI)
		if err != nil {
			return empty, err
		}
		if !irmaaHasNext {
			thresholds = append(thresholds, RothConversionThreshold{
				Kind:           "medicare_irmaa",
				Status:         "no_next_threshold",
				BaselineIncome: &baseMagiUSD,
				PremiumYear:    premYear,
				TableEdition:   tableEdition,
			})
		} else {
			ceilingUSD, err := projectedUSD(irmaaCeiling)
			if err != nil {
				return empty, err
			}
			cStar, err := searchCeiling(func(p specialist.RothProbe) bool { return p.IRMAAMAGI <= irmaaCeiling })
			if err != nil {
				return empty, err
			}
			maxUSD := USDFromCents(cStar)
			thresholds = append(thresholds, RothConversionThreshold{
				Kind:           "medicare_irmaa",
				Status:         classifyMax(cStar),
				BaselineIncome: &baseMagiUSD,
				IncomeCeiling:  &ceilingUSD,
				MaxConversion:  &maxUSD,
				PremiumYear:    premYear,
				TableEdition:   tableEdition,
			})
		}
	}

	// Assemble deduplicated, ascending candidate amounts with ordered reasons.
	reasonMap := map[int64]map[string]bool{}
	addReason := func(cents int64, reason string) {
		set, ok := reasonMap[cents]
		if !ok {
			set = map[string]bool{}
			reasonMap[cents] = set
		}
		set[reason] = true
	}
	addReason(0, "baseline")
	var definedMaxima []int64
	for _, th := range thresholds {
		if th.MaxConversion != nil {
			c := th.MaxConversion.Cents()
			addReason(c, th.Kind)
			definedMaxima = append(definedMaxima, c)
		}
	}
	if len(definedMaxima) > 0 && thresholds[1].Status != "already_above" {
		addReason(slices.Min(definedMaxima), "all_caps")
	}
	for _, amt := range req.Amounts {
		addReason(amt.Cents(), "caller")
	}

	distinctAmounts := make([]int64, 0, len(reasonMap))
	for cents := range reasonMap {
		distinctAmounts = append(distinctAmounts, cents)
	}
	slices.Sort(distinctAmounts)

	candidates := make([]RothConversionCandidate, 0, len(distinctAmounts))
	var baselineFedTaxCents int64

	for _, cents := range distinctAmounts {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		set := reasonMap[cents]
		reasons := make([]string, 0, len(set))
		for _, r := range rothReasonOrder {
			if set[r] {
				reasons = append(reasons, r)
			}
		}

		// Classify unexecutable caller amounts with precedence RMD -> source -> cash.
		if cents > 0 {
			if rmdBlocked {
				candidates = append(candidates, RothConversionCandidate{
					Amount:  USDFromCents(cents),
					Reasons: reasons,
					Status:  "rmd_blocked",
				})
				continue
			}
			if cents > maxSourceCents {
				candidates = append(candidates, RothConversionCandidate{
					Amount:  USDFromCents(cents),
					Reasons: reasons,
					Status:  "source_limited",
				})
				continue
			}
			if cents > maxExecutableCents {
				candidates = append(candidates, RothConversionCandidate{
					Amount:  USDFromCents(cents),
					Reasons: reasons,
					Status:  "cash_limited",
				})
				continue
			}
		}

		rows, executable, err := replayCandidate(cents)
		if err != nil {
			return empty, err
		}
		if !executable {
			candidates = append(candidates, RothConversionCandidate{
				Amount:  USDFromCents(cents),
				Reasons: reasons,
				Status:  "cash_limited",
			})
			continue
		}

		probe := eval.Probe(cents)
		taxableUSD, err := projectedUSD(probe.OrdinaryTaxableBase)
		if err != nil {
			return empty, err
		}
		var fedTaxCents int64
		for m := 1; m <= 12; m++ {
			if rows[m].RMD != nil && rows[m].RMD.IncomeTax != nil {
				fedTaxCents += rows[m].RMD.IncomeTax.TotalLiability.Cents()
			}
		}
		if req.PreferentialIncome != nil {
			fedTaxCents += probe.PreferentialTaxCents
		}
		if req.NetInvestmentIncome != nil {
			fedTaxCents += probe.NIITTaxCents
		}
		if cents == 0 {
			baselineFedTaxCents = fedTaxCents
		}
		fedTaxUSD := USDFromCents(fedTaxCents)
		deltaTaxUSD := USDFromCents(fedTaxCents - baselineFedTaxCents)
		cash12 := rows[12].Cash
		cashHorizon := rows[months].Cash
		if extraTaxCents := probe.DeltaPreferentialTaxCents + probe.DeltaNIITTaxCents; extraTaxCents > 0 {
			cash12 = adjustCashForConversionTax(cash12, extraTaxCents, req.Plan.Cash.AnnualAppreciationRate, 12-req.Month)
			cashHorizon = adjustCashForConversionTax(cashHorizon, extraTaxCents, req.Plan.Cash.AnnualAppreciationRate, months-req.Month)
		}

		cand := RothConversionCandidate{
			Amount:                USDFromCents(cents),
			Reasons:               reasons,
			Status:                "evaluated",
			OrdinaryTaxableIncome: &taxableUSD,
			FederalIncomeTax:      &fedTaxUSD,
			DeltaFederalIncomeTax: &deltaTaxUSD,
			CashAtMonth12:         &cash12,
			CashAtHorizon:         &cashHorizon,
		}
		if req.PreferentialIncome != nil {
			prefTaxUSD := USDFromCents(probe.PreferentialTaxCents)
			deltaPrefTaxUSD := USDFromCents(probe.DeltaPreferentialTaxCents)
			cand.PreferentialTax = &prefTaxUSD
			cand.DeltaPreferentialTax = &deltaPrefTaxUSD
		}
		if req.NetInvestmentIncome != nil {
			niitMagiUSD := USDFromCents(probe.NIITMAGICents)
			niitTaxUSD := USDFromCents(probe.NIITTaxCents)
			deltaNiitTaxUSD := USDFromCents(probe.DeltaNIITTaxCents)
			cand.NIITMAGI = &niitMagiUSD
			cand.NIITTax = &niitTaxUSD
			cand.DeltaNIITTax = &deltaNiitTaxUSD
		}
		if stateTaxActive {
			stateTaxUSD := USDFromCents(probe.StateTaxCents)
			deltaStateTaxUSD := USDFromCents(probe.DeltaStateTaxCents)
			cand.StateIncomeTax = &stateTaxUSD
			cand.DeltaStateIncomeTax = &deltaStateTaxUSD
		}
		if acaApplicable && rows[12].MarketplacePremiums != nil && rows[12].MarketplacePremiums.Annual != nil {
			ann := rows[12].MarketplacePremiums.Annual
			magi := ann.MAGI
			credit := ann.FederalCredit
			netPrem := ann.NetPremium
			cand.MarketplaceMAGI = &magi
			cand.MarketplaceCredit = &credit
			cand.MarketplaceNetPremium = &netPrem
		}
		if irmaaApplicable {
			var surchargeCents int64
			var irmaaMagi USD
			haveMagi := false
			for m := 25; m <= 36 && m < len(rows); m++ {
				mp := rows[m].MedicarePremiums
				if mp == nil {
					continue
				}
				surchargeCents += mp.Due.Cents()
				if !haveMagi && len(mp.Beneficiaries) > 0 {
					irmaaMagi = mp.Beneficiaries[0].MAGI
					haveMagi = true
				}
			}
			if !haveMagi {
				irmaaMagi, err = projectedUSD(probe.IRMAAMAGI)
				if err != nil {
					return empty, err
				}
			}
			surchargeUSD := USDFromCents(surchargeCents)
			cand.IRMAAMAGI = &irmaaMagi
			cand.IRMAASurcharge = &surchargeUSD
		}
		candidates = append(candidates, cand)
	}

	if err := ctx.Err(); err != nil {
		return empty, err
	}
	baseResult.Status = "complete"
	if stateTaxActive {
		baseResult.StateCode = stateSchedule.StateCode
		baseResult.StateRulesVersion = stateSchedule.RulesVersion
	}
	baseResult.Thresholds = thresholds
	baseResult.Candidates = candidates
	return baseResult, nil
}

func checkUnsupportedRothElections(plan Plan, incomeYear int) []RothConversionIssue {
	var issues []RothConversionIssue
	rmd := plan.HouseholdRMD

	if len(rmd.WithdrawalOrder) > 0 {
		issues = append(issues, RothConversionIssue{
			Code:    "unsupported_withdrawal_order",
			Pointer: "/plan/householdRmd/withdrawalOrder",
			Message: "Conversion-dependent retirement spending draws (withdrawalOrder) are not supported by compare-roth-conversions.",
		})
	}
	if rmd.Withdrawals != nil && int(rmd.Withdrawals.StartYear) <= incomeYear && int(rmd.Withdrawals.EndYear) >= incomeYear {
		issues = append(issues, RothConversionIssue{
			Code:    "unsupported_voluntary_withdrawals",
			Pointer: "/plan/householdRmd/withdrawals",
			Message: "Overlapping voluntary traditional IRA withdrawal schedules in the decision year are not supported by compare-roth-conversions.",
		})
	}
	if plan.HouseholdBenefits != nil && plan.HouseholdBenefits.StateTax != nil {
		issues = append(issues, RothConversionIssue{
			Code:    "state_tax",
			Pointer: "/plan/householdBenefits/stateTax",
			Message: rothExclusionMessages["state_tax"],
		})
	}
	if plan.MultiStatePartYearTax != nil {
		issues = append(issues, RothConversionIssue{
			Code:    "state_tax",
			Pointer: "/plan/multiStatePartYearTax",
			Message: rothExclusionMessages["state_tax"],
		})
	}
	if plan.Relocation != nil {
		issues = append(issues, RothConversionIssue{
			Code:    "state_tax",
			Pointer: "/plan/relocation",
			Message: rothExclusionMessages["state_tax"],
		})
	}
	if ts := plan.TaxSettings; ts != nil {
		if ts.StateCode != nil && strings.TrimSpace(*ts.StateCode) != "" {
			issues = append(issues, RothConversionIssue{
				Code:    "state_tax",
				Pointer: "/plan/taxSettings/stateCode",
				Message: rothExclusionMessages["state_tax"],
			})
		}
		if ts.StateFlatRate != nil && *ts.StateFlatRate > 0 {
			issues = append(issues, RothConversionIssue{
				Code:    "state_tax",
				Pointer: "/plan/taxSettings/stateFlatRate",
				Message: rothExclusionMessages["state_tax"],
			})
		}
		if ts.StateUseBrackets != nil && *ts.StateUseBrackets {
			issues = append(issues, RothConversionIssue{
				Code:    "state_tax",
				Pointer: "/plan/taxSettings/stateUseBrackets",
				Message: rothExclusionMessages["state_tax"],
			})
		}
		if ts.EnableNIIT != nil && *ts.EnableNIIT {
			issues = append(issues, RothConversionIssue{
				Code:    "niit",
				Pointer: "/plan/taxSettings/enableNIIT",
				Message: rothExclusionMessages["niit"],
			})
		}
		if ts.NetInvestmentIncome != nil && ts.NetInvestmentIncome.Cents() > 0 {
			issues = append(issues, RothConversionIssue{
				Code:    "niit",
				Pointer: "/plan/taxSettings/netInvestmentIncome",
				Message: rothExclusionMessages["niit"],
			})
		}
		if ts.AMTItemized != nil && *ts.AMTItemized {
			issues = append(issues, RothConversionIssue{
				Code:    "itemized_deductions",
				Pointer: "/plan/taxSettings/amtItemized",
				Message: rothExclusionMessages["itemized_deductions"],
			})
		}
		if ts.AMTSaltAddback != nil && ts.AMTSaltAddback.Cents() > 0 {
			issues = append(issues, RothConversionIssue{
				Code:    "itemized_deductions",
				Pointer: "/plan/taxSettings/amtSaltAddback",
				Message: rothExclusionMessages["itemized_deductions"],
			})
		}
	}
	if cf := plan.HouseholdCashFlow; cf != nil {
		if cf.StateCode != nil && strings.TrimSpace(*cf.StateCode) != "" {
			issues = append(issues, RothConversionIssue{
				Code:    "state_tax",
				Pointer: "/plan/householdCashFlow/stateCode",
				Message: rothExclusionMessages["state_tax"],
			})
		}
		if cf.StateFlatRateOverride != nil && *cf.StateFlatRateOverride > 0 {
			issues = append(issues, RothConversionIssue{
				Code:    "state_tax",
				Pointer: "/plan/householdCashFlow/stateFlatRateOverride",
				Message: rothExclusionMessages["state_tax"],
			})
		}
	}
	if plan.GainHarvesting != nil && (plan.GainHarvesting.Enabled == nil || *plan.GainHarvesting.Enabled) {
		issues = append(issues, RothConversionIssue{
			Code:    "preferential_gains",
			Pointer: "/plan/gainHarvesting",
			Message: rothExclusionMessages["preferential_gains"],
		})
	}
	if plan.TaxLots != nil && (plan.TaxLots.Enabled == nil || *plan.TaxLots.Enabled) {
		issues = append(issues, RothConversionIssue{
			Code:    "preferential_gains",
			Pointer: "/plan/taxLots",
			Message: rothExclusionMessages["preferential_gains"],
		})
	}
	if plan.TaxLossHarvesting != nil && (plan.TaxLossHarvesting.Enabled == nil || *plan.TaxLossHarvesting.Enabled) {
		issues = append(issues, RothConversionIssue{
			Code:    "preferential_gains",
			Pointer: "/plan/taxLossHarvesting",
			Message: rothExclusionMessages["preferential_gains"],
		})
	}
	if to := plan.TaxOptimization; to != nil {
		if (to.RealizedCapitalGains != nil && to.RealizedCapitalGains.Cents() > 0) || (to.CapitalGainsTaxRate != nil && *to.CapitalGainsTaxRate > 0) {
			issues = append(issues, RothConversionIssue{
				Code:    "preferential_gains",
				Pointer: "/plan/taxOptimization",
				Message: rothExclusionMessages["preferential_gains"],
			})
		}
		if to.OtherItemizedDeductions != nil && to.OtherItemizedDeductions.Cents() > 0 {
			issues = append(issues, RothConversionIssue{
				Code:    "itemized_deductions",
				Pointer: "/plan/taxOptimization/otherItemizedDeductions",
				Message: rothExclusionMessages["itemized_deductions"],
			})
		}
	}
	if plan.CharitableGiving != nil && plan.CharitableGiving.OtherItemizedDeductions != nil && plan.CharitableGiving.OtherItemizedDeductions.Cents() > 0 {
		issues = append(issues, RothConversionIssue{
			Code:    "itemized_deductions",
			Pointer: "/plan/charitableGiving/otherItemizedDeductions",
			Message: rothExclusionMessages["itemized_deductions"],
		})
	}
	if plan.InheritedIRA != nil && ((plan.InheritedIRA.EnableNIIT != nil && *plan.InheritedIRA.EnableNIIT) || (plan.InheritedIRA.NetInvestmentIncome != nil && plan.InheritedIRA.NetInvestmentIncome.Cents() > 0)) {
		issues = append(issues, RothConversionIssue{
			Code:    "niit",
			Pointer: "/plan/inheritedIra",
			Message: rothExclusionMessages["niit"],
		})
	}
	return issues
}

func adjustCashForConversionTax(cash USD, extraTaxCents int64, annualRate float64, elapsedMonths int) USD {
	impact := extraTaxCents
	if annualRate != 0 && elapsedMonths > 0 {
		impact = int64(math.Round(float64(extraTaxCents) * math.Pow(1+annualRate, float64(elapsedMonths)/12)))
	}
	return USDFromCents(max(int64(0), cash.Cents()-impact))
}

func clonePlanWithConversion(plan Plan, conversion HouseholdRothConversion) Plan {
	copied := plan
	rmd := *plan.HouseholdRMD
	convs := make([]HouseholdRothConversion, len(rmd.Conversions)+1)
	copy(convs, rmd.Conversions)
	convs[len(rmd.Conversions)] = conversion
	rmd.Conversions = convs
	copied.HouseholdRMD = &rmd
	return copied
}
