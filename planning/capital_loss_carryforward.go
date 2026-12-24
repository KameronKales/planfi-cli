package planning

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const (
	capitalLossCarryforwardBaseYear = 2026
	capitalLossCarryforwardMinYear  = 1900
	capitalLossCarryforwardMaxYear  = 2200
	capitalLossCarryforwardMaxYears = 40
)

var capitalLossCarryforwardExclusions = []string{
	"state_tax",
	"negative_taxable_income_worksheet",
	"death_carryforward_expiration",
}

var capitalLossCarryforwardExclusionMessages = map[string]string{
	"state_tax":                         "State and local capital-loss carryforward rules and state ordinary-income limits are excluded from project-capital-loss-carryforward.",
	"negative_taxable_income_worksheet": "IRC §1212(b)(2) Schedule D Capital Loss Carryover Worksheet adjustments for years with negative taxable income are excluded; each projected year assumes sufficient ordinary income to absorb up to the statutory IRC §1211(b) cap.",
	"death_carryforward_expiration":     "Rev. Rul. 74-175 expiration of unused capital-loss carryforwards upon a taxpayer's death is excluded; carryforwards roll forward indefinitely across the projected horizon.",
}

// CapitalLossCarryforwardYearInput overrides projected capital gains, new
// realized capital losses, or filing status for a single calendar year in a
// multi-year IRC §1212(b) carryforward schedule. Omitted monetary fields
// inherit the top-level annual baseline.
type CapitalLossCarryforwardYearInput struct {
	TaxYear                int    `json:"taxYear"`
	FilingStatus           string `json:"filingStatus,omitempty"`
	RealizedShortTermGains *USD   `json:"realizedShortTermGains,omitempty"`
	RealizedLongTermGains  *USD   `json:"realizedLongTermGains,omitempty"`
	NewShortTermLosses     *USD   `json:"newShortTermLosses,omitempty"`
	NewLongTermLosses      *USD   `json:"newLongTermLosses,omitempty"`
}

func (y *CapitalLossCarryforwardYearInput) UnmarshalJSON(raw []byte) error {
	type wire CapitalLossCarryforwardYearInput
	return contractjson.Object(raw, (*wire)(y))
}

// CapitalLossCarryforwardRequest projects a 1-40 year character-preserving
// IRC §1212(b) short-term and long-term capital-loss carryforward schedule
// against future realized capital gains and annual IRC §1211(b) ordinary-income
// loss caps ($3,000 single/married_joint/head_of_household; $1,500 married_separate).
type CapitalLossCarryforwardRequest struct {
	StartTaxYear                 int                                `json:"startTaxYear"`
	Years                        int                                `json:"years"`
	FilingStatus                 string                             `json:"filingStatus"`
	OpeningShortTermLoss         USD                                `json:"openingShortTermLoss,omitempty"`
	OpeningLongTermLoss          USD                                `json:"openingLongTermLoss,omitempty"`
	AnnualRealizedShortTermGains USD                                `json:"annualRealizedShortTermGains,omitempty"`
	AnnualRealizedLongTermGains  USD                                `json:"annualRealizedLongTermGains,omitempty"`
	AnnualNewShortTermLosses     USD                                `json:"annualNewShortTermLosses,omitempty"`
	AnnualNewLongTermLosses      USD                                `json:"annualNewLongTermLosses,omitempty"`
	YearOverrides                []CapitalLossCarryforwardYearInput `json:"yearOverrides,omitempty"`
	RequiredTaxTreatments        []string                           `json:"requiredTaxTreatments,omitempty"`
}

func (r *CapitalLossCarryforwardRequest) UnmarshalJSON(raw []byte) error {
	type wire CapitalLossCarryforwardRequest
	return contractjson.Object(raw, (*wire)(r))
}

// CapitalLossCarryforwardIssue reports an unsupported tax year or excluded
// tax treatment for project-capital-loss-carryforward.
type CapitalLossCarryforwardIssue struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

// CapitalLossCarryforwardYearRow reports exact-cent IRC §§ 1222, 1211(b), and
// 1212(b) opening balances, current-year gains and new losses, same- and
// cross-character gain offsets, ST-first ordinary-income offset, ending
// carryforwards, and the per-year reconciliation delta (always $0.00).
type CapitalLossCarryforwardYearRow struct {
	YearIndex                  int    `json:"yearIndex"`
	TaxYear                    int    `json:"taxYear"`
	FilingStatus               string `json:"filingStatus"`
	OrdinaryLossDeductionCap   USD    `json:"ordinaryLossDeductionCap"`
	CapRuleBasis               string `json:"capRuleBasis"`
	OpeningShortTermLoss       USD    `json:"openingShortTermLoss"`
	OpeningLongTermLoss        USD    `json:"openingLongTermLoss"`
	OpeningTotalLoss           USD    `json:"openingTotalLoss"`
	RealizedShortTermGains     USD    `json:"realizedShortTermGains"`
	RealizedLongTermGains      USD    `json:"realizedLongTermGains"`
	NewShortTermLosses         USD    `json:"newShortTermLosses"`
	NewLongTermLosses          USD    `json:"newLongTermLosses"`
	NewTotalLosses             USD    `json:"newTotalLosses"`
	ShortTermLossAppliedToGain USD    `json:"shortTermLossAppliedToGain"`
	LongTermLossAppliedToGain  USD    `json:"longTermLossAppliedToGain"`
	ShortTermGainsOffset       USD    `json:"shortTermGainsOffset"`
	LongTermGainsOffset        USD    `json:"longTermGainsOffset"`
	GainsOffset                USD    `json:"gainsOffset"`
	TaxableShortTermGain       USD    `json:"taxableShortTermGain"`
	TaxableLongTermGain        USD    `json:"taxableLongTermGain"`
	ShortTermOrdinaryOffset    USD    `json:"shortTermOrdinaryOffset"`
	LongTermOrdinaryOffset     USD    `json:"longTermOrdinaryOffset"`
	OrdinaryOffset             USD    `json:"ordinaryOffset"`
	EndingShortTermLoss        USD    `json:"endingShortTermLoss"`
	EndingLongTermLoss         USD    `json:"endingLongTermLoss"`
	EndingTotalLoss            USD    `json:"endingTotalLoss"`
	ReconciliationDelta        USD    `json:"reconciliationDelta"`
}

// CapitalLossCarryforwardTotals aggregates multi-year carryforward flows and
// reconciles initialTotalLoss + totalNewLosses == totalGainsOffset + totalOrdinaryOffset + finalTotalLoss.
type CapitalLossCarryforwardTotals struct {
	InitialShortTermLoss         USD  `json:"initialShortTermLoss"`
	InitialLongTermLoss          USD  `json:"initialLongTermLoss"`
	InitialTotalLoss             USD  `json:"initialTotalLoss"`
	TotalNewShortTermLosses      USD  `json:"totalNewShortTermLosses"`
	TotalNewLongTermLosses       USD  `json:"totalNewLongTermLosses"`
	TotalNewLosses               USD  `json:"totalNewLosses"`
	TotalShortTermGainsOffset    USD  `json:"totalShortTermGainsOffset"`
	TotalLongTermGainsOffset     USD  `json:"totalLongTermGainsOffset"`
	TotalGainsOffset             USD  `json:"totalGainsOffset"`
	TotalShortTermOrdinaryOffset USD  `json:"totalShortTermOrdinaryOffset"`
	TotalLongTermOrdinaryOffset  USD  `json:"totalLongTermOrdinaryOffset"`
	TotalOrdinaryOffset          USD  `json:"totalOrdinaryOffset"`
	FinalShortTermLoss           USD  `json:"finalShortTermLoss"`
	FinalLongTermLoss            USD  `json:"finalLongTermLoss"`
	FinalTotalLoss               USD  `json:"finalTotalLoss"`
	ReconciliationDelta          USD  `json:"reconciliationDelta"`
	Exhausted                    bool `json:"exhausted"`
	ExhaustedTaxYear             int  `json:"exhaustedTaxYear,omitempty"`
}

// CapitalLossCarryforwardResult returns the multi-year IRC §1212(b) ST/LT
// capital-loss carryforward schedule and conservation totals.
type CapitalLossCarryforwardResult struct {
	Status                   string                           `json:"status"`
	StartTaxYear             int                              `json:"startTaxYear"`
	Years                    int                              `json:"years"`
	FilingStatus             string                           `json:"filingStatus"`
	RulesVersion             string                           `json:"rulesVersion"`
	OrdinaryLossDeductionCap USD                              `json:"ordinaryLossDeductionCap"`
	CapRuleBasis             string                           `json:"capRuleBasis"`
	Exclusions               []string                         `json:"exclusions"`
	Issues                   []CapitalLossCarryforwardIssue   `json:"issues"`
	Rows                     []CapitalLossCarryforwardYearRow `json:"rows"`
	Totals                   *CapitalLossCarryforwardTotals   `json:"totals,omitempty"`
}

// ProjectCapitalLossCarryforward computes a cent-exact 1-40 year IRC §1212(b)
// ST/LT capital-loss carryforward schedule without opening a household store.
func ProjectCapitalLossCarryforward(ctx context.Context, req CapitalLossCarryforwardRequest) (CapitalLossCarryforwardResult, error) {
	if err := ctx.Err(); err != nil {
		return CapitalLossCarryforwardResult{}, err
	}
	overrides, err := validateCapitalLossCarryforwardRequest(req)
	if err != nil {
		return CapitalLossCarryforwardResult{}, err
	}

	rulesInfo := specialist.TaxRulesInfo()
	exclusions := append([]string(nil), capitalLossCarryforwardExclusions...)

	var unsupported []CapitalLossCarryforwardIssue
	if req.StartTaxYear < capitalLossCarryforwardBaseYear {
		unsupported = append(unsupported, CapitalLossCarryforwardIssue{
			Code:    "unsupported_tax_year",
			Pointer: "/startTaxYear",
			Message: fmt.Sprintf("startTaxYear %d is before the reviewed %d federal tax rule edition", req.StartTaxYear, capitalLossCarryforwardBaseYear),
		})
	}
	for i, code := range req.RequiredTaxTreatments {
		unsupported = append(unsupported, CapitalLossCarryforwardIssue{
			Code:    code,
			Pointer: fmt.Sprintf("/requiredTaxTreatments/%d", i),
			Message: capitalLossCarryforwardExclusionMessages[code],
		})
	}
	if len(unsupported) > 0 {
		return CapitalLossCarryforwardResult{
			Status:       "unsupported",
			StartTaxYear: req.StartTaxYear,
			Years:        req.Years,
			FilingStatus: req.FilingStatus,
			RulesVersion: rulesInfo.RulesVersion,
			CapRuleBasis: specialist.TaxRuleBasisStatutoryUnindexed,
			Exclusions:   exclusions,
			Issues:       unsupported,
			Rows:         []CapitalLossCarryforwardYearRow{},
		}, nil
	}

	topRules, err := specialist.ResolveTaxRulesYear(req.StartTaxYear, req.FilingStatus, 0)
	if err != nil {
		return CapitalLossCarryforwardResult{}, err
	}

	initST := req.OpeningShortTermLoss.Cents()
	initLT := req.OpeningLongTermLoss.Cents()
	initTotal, err := checkedAdd64(initST, initLT)
	if err != nil {
		return CapitalLossCarryforwardResult{}, err
	}

	openST := initST
	openLT := initLT

	var (
		totNewST, totNewLT           int64
		totSTGainsOff, totLTGainsOff int64
		totSTOrdOff, totLTOrdOff     int64
		exhaustedTaxYear             int
		rows                         = make([]CapitalLossCarryforwardYearRow, 0, req.Years)
	)

	for i := 0; i < req.Years; i++ {
		if err := ctx.Err(); err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		taxYear := req.StartTaxYear + i
		status := req.FilingStatus
		stGain := req.AnnualRealizedShortTermGains.Cents()
		ltGain := req.AnnualRealizedLongTermGains.Cents()
		newST := req.AnnualNewShortTermLosses.Cents()
		newLT := req.AnnualNewLongTermLosses.Cents()

		if ov, ok := overrides[taxYear]; ok {
			if ov.FilingStatus != "" {
				status = ov.FilingStatus
			}
			if ov.RealizedShortTermGains != nil {
				stGain = ov.RealizedShortTermGains.Cents()
			}
			if ov.RealizedLongTermGains != nil {
				ltGain = ov.RealizedLongTermGains.Cents()
			}
			if ov.NewShortTermLosses != nil {
				newST = ov.NewShortTermLosses.Cents()
			}
			if ov.NewLongTermLosses != nil {
				newLT = ov.NewLongTermLosses.Cents()
			}
		}

		yearRules, err := specialist.ResolveTaxRulesYear(taxYear, status, 0)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		capCents := yearRules.CapitalLossCapCents

		openTotal, err := checkedAdd64(openST, openLT)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		newTotal, err := checkedAdd64(newST, newLT)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		availST, err := checkedAdd64(openST, newST)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		availLT, err := checkedAdd64(openLT, newLT)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}

		// Step 1: IRC §1222 same-character netting.
		stToST := min(availST, stGain)
		remSTLoss := availST - stToST
		remSTGain := stGain - stToST

		ltToLT := min(availLT, ltGain)
		remLTLoss := availLT - ltToLT
		remLTGain := ltGain - ltToLT

		// Step 2: IRC §1222 opposite-character cross-netting.
		var stToLT, ltToST int64
		if remSTLoss > 0 && remLTGain > 0 {
			stToLT = min(remSTLoss, remLTGain)
			remSTLoss -= stToLT
			remLTGain -= stToLT
		} else if remLTLoss > 0 && remSTGain > 0 {
			ltToST = min(remLTLoss, remSTGain)
			remLTLoss -= ltToST
			remSTGain -= ltToST
		}

		stLossToGain, err := checkedAdd64(stToST, stToLT)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		ltLossToGain, err := checkedAdd64(ltToLT, ltToST)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		stGainsOff, err := checkedAdd64(stToST, ltToST)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		ltGainsOff, err := checkedAdd64(ltToLT, stToLT)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		gainsOff, err := checkedAdd64(stGainsOff, ltGainsOff)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}

		// Step 3: IRC §1211(b) ordinary-income loss cap and IRC §1212(b)
		// ST-before-LT carryforward consumption.
		totalNetLoss, err := checkedAdd64(remSTLoss, remLTLoss)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		ordOff := min(capCents, totalNetLoss)
		stOrdOff := min(remSTLoss, ordOff)
		ltOrdOff := min(remLTLoss, ordOff-stOrdOff)

		endST := remSTLoss - stOrdOff
		endLT := remLTLoss - ltOrdOff
		endTotal, err := checkedAdd64(endST, endLT)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}

		// Step 4: Exact conservation check: opening + newLosses == gainsOffset + ordinaryOffset + ending.
		lhs, err := checkedAdd64(openTotal, newTotal)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		rhsUsed, err := checkedAdd64(gainsOff, ordOff)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		rhs, err := checkedAdd64(rhsUsed, endTotal)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		rowDelta, err := checkedSub64(lhs, rhs)
		if err != nil {
			return CapitalLossCarryforwardResult{}, err
		}

		rows = append(rows, CapitalLossCarryforwardYearRow{
			YearIndex:                  i + 1,
			TaxYear:                    taxYear,
			FilingStatus:               status,
			OrdinaryLossDeductionCap:   USDFromCents(capCents),
			CapRuleBasis:               specialist.TaxRuleBasisStatutoryUnindexed,
			OpeningShortTermLoss:       USDFromCents(openST),
			OpeningLongTermLoss:        USDFromCents(openLT),
			OpeningTotalLoss:           USDFromCents(openTotal),
			RealizedShortTermGains:     USDFromCents(stGain),
			RealizedLongTermGains:      USDFromCents(ltGain),
			NewShortTermLosses:         USDFromCents(newST),
			NewLongTermLosses:          USDFromCents(newLT),
			NewTotalLosses:             USDFromCents(newTotal),
			ShortTermLossAppliedToGain: USDFromCents(stLossToGain),
			LongTermLossAppliedToGain:  USDFromCents(ltLossToGain),
			ShortTermGainsOffset:       USDFromCents(stGainsOff),
			LongTermGainsOffset:        USDFromCents(ltGainsOff),
			GainsOffset:                USDFromCents(gainsOff),
			TaxableShortTermGain:       USDFromCents(remSTGain),
			TaxableLongTermGain:        USDFromCents(remLTGain),
			ShortTermOrdinaryOffset:    USDFromCents(stOrdOff),
			LongTermOrdinaryOffset:     USDFromCents(ltOrdOff),
			OrdinaryOffset:             USDFromCents(ordOff),
			EndingShortTermLoss:        USDFromCents(endST),
			EndingLongTermLoss:         USDFromCents(endLT),
			EndingTotalLoss:            USDFromCents(endTotal),
			ReconciliationDelta:        USDFromCents(rowDelta),
		})

		if totNewST, err = checkedAdd64(totNewST, newST); err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		if totNewLT, err = checkedAdd64(totNewLT, newLT); err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		if totSTGainsOff, err = checkedAdd64(totSTGainsOff, stGainsOff); err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		if totLTGainsOff, err = checkedAdd64(totLTGainsOff, ltGainsOff); err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		if totSTOrdOff, err = checkedAdd64(totSTOrdOff, stOrdOff); err != nil {
			return CapitalLossCarryforwardResult{}, err
		}
		if totLTOrdOff, err = checkedAdd64(totLTOrdOff, ltOrdOff); err != nil {
			return CapitalLossCarryforwardResult{}, err
		}

		if endTotal > 0 {
			exhaustedTaxYear = 0
		} else if lhs > 0 {
			exhaustedTaxYear = taxYear
		}

		openST = endST
		openLT = endLT
	}

	totNew, err := checkedAdd64(totNewST, totNewLT)
	if err != nil {
		return CapitalLossCarryforwardResult{}, err
	}
	totGainsOff, err := checkedAdd64(totSTGainsOff, totLTGainsOff)
	if err != nil {
		return CapitalLossCarryforwardResult{}, err
	}
	totOrdOff, err := checkedAdd64(totSTOrdOff, totLTOrdOff)
	if err != nil {
		return CapitalLossCarryforwardResult{}, err
	}
	finalTotal, err := checkedAdd64(openST, openLT)
	if err != nil {
		return CapitalLossCarryforwardResult{}, err
	}
	totLHS, err := checkedAdd64(initTotal, totNew)
	if err != nil {
		return CapitalLossCarryforwardResult{}, err
	}
	totRHSUsed, err := checkedAdd64(totGainsOff, totOrdOff)
	if err != nil {
		return CapitalLossCarryforwardResult{}, err
	}
	totRHS, err := checkedAdd64(totRHSUsed, finalTotal)
	if err != nil {
		return CapitalLossCarryforwardResult{}, err
	}
	totDelta, err := checkedSub64(totLHS, totRHS)
	if err != nil {
		return CapitalLossCarryforwardResult{}, err
	}

	totals := CapitalLossCarryforwardTotals{
		InitialShortTermLoss:         USDFromCents(initST),
		InitialLongTermLoss:          USDFromCents(initLT),
		InitialTotalLoss:             USDFromCents(initTotal),
		TotalNewShortTermLosses:      USDFromCents(totNewST),
		TotalNewLongTermLosses:       USDFromCents(totNewLT),
		TotalNewLosses:               USDFromCents(totNew),
		TotalShortTermGainsOffset:    USDFromCents(totSTGainsOff),
		TotalLongTermGainsOffset:     USDFromCents(totLTGainsOff),
		TotalGainsOffset:             USDFromCents(totGainsOff),
		TotalShortTermOrdinaryOffset: USDFromCents(totSTOrdOff),
		TotalLongTermOrdinaryOffset:  USDFromCents(totLTOrdOff),
		TotalOrdinaryOffset:          USDFromCents(totOrdOff),
		FinalShortTermLoss:           USDFromCents(openST),
		FinalLongTermLoss:            USDFromCents(openLT),
		FinalTotalLoss:               USDFromCents(finalTotal),
		ReconciliationDelta:          USDFromCents(totDelta),
		Exhausted:                    finalTotal == 0,
	}
	if totals.Exhausted && exhaustedTaxYear > 0 {
		totals.ExhaustedTaxYear = exhaustedTaxYear
	}

	return CapitalLossCarryforwardResult{
		Status:                   "complete",
		StartTaxYear:             req.StartTaxYear,
		Years:                    req.Years,
		FilingStatus:             req.FilingStatus,
		RulesVersion:             rulesInfo.RulesVersion,
		OrdinaryLossDeductionCap: USDFromCents(topRules.CapitalLossCapCents),
		CapRuleBasis:             specialist.TaxRuleBasisStatutoryUnindexed,
		Exclusions:               exclusions,
		Issues:                   []CapitalLossCarryforwardIssue{},
		Rows:                     rows,
		Totals:                   &totals,
	}, nil
}

func validCarryforwardFilingStatus(status string) bool {
	switch status {
	case "single", "married_joint", "head_of_household", "married_separate":
		return true
	default:
		return false
	}
}

func validateCapitalLossCarryforwardRequest(req CapitalLossCarryforwardRequest) (map[int]CapitalLossCarryforwardYearInput, error) {
	if req.StartTaxYear < capitalLossCarryforwardMinYear || req.StartTaxYear > capitalLossCarryforwardMaxYear {
		return nil, contractjson.At("startTaxYear", fmt.Errorf("startTaxYear must be an integer from %d to %d", capitalLossCarryforwardMinYear, capitalLossCarryforwardMaxYear))
	}
	if req.Years < 1 || req.Years > capitalLossCarryforwardMaxYears {
		return nil, contractjson.At("years", fmt.Errorf("years must be an integer from 1 to %d", capitalLossCarryforwardMaxYears))
	}
	if !validCarryforwardFilingStatus(req.FilingStatus) {
		return nil, contractjson.At("filingStatus", errors.New("filingStatus must be single, married_joint, head_of_household, or married_separate"))
	}
	for _, field := range []struct {
		name string
		val  USD
	}{
		{"openingShortTermLoss", req.OpeningShortTermLoss},
		{"openingLongTermLoss", req.OpeningLongTermLoss},
		{"annualRealizedShortTermGains", req.AnnualRealizedShortTermGains},
		{"annualRealizedLongTermGains", req.AnnualRealizedLongTermGains},
		{"annualNewShortTermLosses", req.AnnualNewShortTermLosses},
		{"annualNewLongTermLosses", req.AnnualNewLongTermLosses},
	} {
		if field.val.Cents() < 0 {
			return nil, contractjson.At(field.name, fmt.Errorf("%s must be nonnegative", field.name))
		}
	}

	seenReq := make(map[string]bool, len(req.RequiredTaxTreatments))
	for i, code := range req.RequiredTaxTreatments {
		if _, ok := capitalLossCarryforwardExclusionMessages[code]; !ok {
			return nil, contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("unknown required tax treatment %q", code)))
		}
		if seenReq[code] {
			return nil, contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate required tax treatment %q", code)))
		}
		seenReq[code] = true
	}

	endYear := req.StartTaxYear + req.Years - 1
	overrides := make(map[int]CapitalLossCarryforwardYearInput, len(req.YearOverrides))
	for i, ov := range req.YearOverrides {
		idx := strconv.Itoa(i)
		if ov.TaxYear < req.StartTaxYear || ov.TaxYear > endYear {
			return nil, contractjson.At("yearOverrides", contractjson.At(idx, contractjson.At("taxYear", fmt.Errorf("taxYear %d must be within projected horizon %d..%d", ov.TaxYear, req.StartTaxYear, endYear))))
		}
		if _, dup := overrides[ov.TaxYear]; dup {
			return nil, contractjson.At("yearOverrides", contractjson.At(idx, contractjson.At("taxYear", fmt.Errorf("duplicate override for taxYear %d", ov.TaxYear))))
		}
		if ov.FilingStatus != "" && !validCarryforwardFilingStatus(ov.FilingStatus) {
			return nil, contractjson.At("yearOverrides", contractjson.At(idx, contractjson.At("filingStatus", errors.New("filingStatus must be single, married_joint, head_of_household, or married_separate"))))
		}
		for _, field := range []struct {
			name string
			val  *USD
		}{
			{"realizedShortTermGains", ov.RealizedShortTermGains},
			{"realizedLongTermGains", ov.RealizedLongTermGains},
			{"newShortTermLosses", ov.NewShortTermLosses},
			{"newLongTermLosses", ov.NewLongTermLosses},
		} {
			if field.val != nil && field.val.Cents() < 0 {
				return nil, contractjson.At("yearOverrides", contractjson.At(idx, contractjson.At(field.name, fmt.Errorf("%s must be nonnegative", field.name))))
			}
		}
		overrides[ov.TaxYear] = ov
	}
	return overrides, nil
}
