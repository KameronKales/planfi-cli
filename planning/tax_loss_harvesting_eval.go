package planning

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const tlhEvalSupportedYear = 2026

var tlhEvalExclusions = []string{
	"state_tax",
	"itemized_deductions",
}

var tlhEvalExclusionMessages = map[string]string{
	"state_tax":           "State and local income or capital-gains taxes are excluded from evaluate-tax-loss-harvesting.",
	"itemized_deductions": "Itemized deductions are excluded from evaluate-tax-loss-harvesting; standard deduction for the selected filing status is used.",
}

// TLHWashSaleReplacement describes a replacement purchase within the 61-day
// IRC §1091 wash-sale window for an inline tax-loss harvesting lot.
type TLHWashSaleReplacement struct {
	AccountKind string         `json:"accountKind"`
	Shares      *ShareQuantity `json:"shares,omitempty"`
}

func (w *TLHWashSaleReplacement) UnmarshalJSON(raw []byte) error {
	type wire TLHWashSaleReplacement
	return contractjson.Object(raw, (*wire)(w))
}

// TLHEvaluationLot describes one candidate loss lot for standalone
// evaluate-tax-loss-harvesting calculations.
type TLHEvaluationLot struct {
	ID                  string                  `json:"id"`
	Symbol              string                  `json:"symbol"`
	Term                string                  `json:"term"`
	Shares              *ShareQuantity          `json:"shares,omitempty"`
	CostBasis           USD                     `json:"costBasis"`
	MarketValue         USD                     `json:"marketValue"`
	WashSaleReplacement *TLHWashSaleReplacement `json:"washSaleReplacement,omitempty"`
}

func (l *TLHEvaluationLot) UnmarshalJSON(raw []byte) error {
	type wire TLHEvaluationLot
	return contractjson.Object(raw, (*wire)(l))
}

// EvaluateTaxLossHarvestingRequest evaluates federal after-tax tax-loss
// harvesting benefit under IRC §§ 1222, 1211(b), 1212(b), 1411, and 1091.
// Supply either inline Lots (standalone) or AsOf (household-backed via
// (*Household).EvaluateTaxLossHarvesting).
type EvaluateTaxLossHarvestingRequest struct {
	TaxYear                        int                `json:"taxYear"`
	FilingStatus                   string             `json:"filingStatus"`
	OrdinaryIncome                 USD                `json:"ordinaryIncome"`
	RealizedShortTermGains         USD                `json:"realizedShortTermGains,omitempty"`
	RealizedLongTermGains          USD                `json:"realizedLongTermGains,omitempty"`
	PriorShortTermLossCarryforward USD                `json:"priorShortTermLossCarryforward,omitempty"`
	PriorLongTermLossCarryforward  USD                `json:"priorLongTermLossCarryforward,omitempty"`
	OtherNetInvestmentIncome       USD                `json:"otherNetInvestmentIncome,omitempty"`
	AsOf                           string             `json:"asOf,omitempty"`
	Lots                           []TLHEvaluationLot `json:"lots,omitempty"`
	RequiredTaxTreatments          []string           `json:"requiredTaxTreatments,omitempty"`
}

func (q *EvaluateTaxLossHarvestingRequest) UnmarshalJSON(raw []byte) error {
	type wire struct {
		TaxYear                        int                `json:"taxYear"`
		FilingStatus                   string             `json:"filingStatus"`
		OrdinaryIncome                 USD                `json:"ordinaryIncome"`
		RealizedShortTermGains         USD                `json:"realizedShortTermGains,omitempty"`
		RealizedLongTermGains          USD                `json:"realizedLongTermGains,omitempty"`
		PriorShortTermLossCarryforward USD                `json:"priorShortTermLossCarryforward,omitempty"`
		PriorLongTermLossCarryforward  USD                `json:"priorLongTermLossCarryforward,omitempty"`
		OtherNetInvestmentIncome       USD                `json:"otherNetInvestmentIncome,omitempty"`
		AsOf                           *string            `json:"asOf,omitempty"`
		Lots                           []TLHEvaluationLot `json:"lots,omitempty"`
		RequiredTaxTreatments          []string           `json:"requiredTaxTreatments,omitempty"`
	}
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	asOf := ""
	if w.AsOf != nil {
		if strings.TrimSpace(*w.AsOf) == "" {
			return contractjson.At("asOf", errors.New("use YYYY-MM-DD format"))
		}
		asOf = *w.AsOf
	}
	*q = EvaluateTaxLossHarvestingRequest{
		TaxYear:                        w.TaxYear,
		FilingStatus:                   w.FilingStatus,
		OrdinaryIncome:                 w.OrdinaryIncome,
		RealizedShortTermGains:         w.RealizedShortTermGains,
		RealizedLongTermGains:          w.RealizedLongTermGains,
		PriorShortTermLossCarryforward: w.PriorShortTermLossCarryforward,
		PriorLongTermLossCarryforward:  w.PriorLongTermLossCarryforward,
		OtherNetInvestmentIncome:       w.OtherNetInvestmentIncome,
		AsOf:                           asOf,
		Lots:                           w.Lots,
		RequiredTaxTreatments:          w.RequiredTaxTreatments,
	}
	return nil
}

// TLHEvaluationIssue reports an unsupported statutory election or excluded tax treatment.
type TLHEvaluationIssue struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

// TLHEvaluatedLot reports per-lot gross loss, IRC §1091 wash-sale treatment,
// disallowed loss, allowed loss, and replacement basis adjustment.
type TLHEvaluatedLot struct {
	ID                string `json:"id"`
	AccountID         string `json:"accountId,omitempty"`
	Symbol            string `json:"symbol"`
	Term              string `json:"term"`
	GrossLoss         USD    `json:"grossLoss"`
	WashSaleTreatment string `json:"washSaleTreatment"`
	DisallowedLoss    USD    `json:"disallowedLoss"`
	AllowedLoss       USD    `json:"allowedLoss"`
	BasisAdjustment   USD    `json:"basisAdjustment"`
}

// TLHNettingPath reports IRC §1222/§1211(b)/§1212(b)/§1411 federal tax outcomes
// for either the baseline (no harvest) or withHarvest path.
type TLHNettingPath struct {
	TaxableShortTermGain    USD `json:"taxableShortTermGain"`
	TaxableLongTermGain     USD `json:"taxableLongTermGain"`
	OrdinaryIncomeDeduction USD `json:"ordinaryIncomeDeduction"`
	ShortTermCarryforward   USD `json:"shortTermCarryforward"`
	LongTermCarryforward    USD `json:"longTermCarryforward"`
	OrdinaryIncomeTax       USD `json:"ordinaryIncomeTax"`
	LongTermCapitalGainsTax USD `json:"longTermCapitalGainsTax"`
	NIITTax                 USD `json:"niitTax"`
	TotalFederalTax         USD `json:"totalFederalTax"`
}

// TLHTaxSavings breaks down federal tax savings achieved by harvesting.
type TLHTaxSavings struct {
	OrdinaryIncomeTaxSaved       USD `json:"ordinaryIncomeTaxSaved"`
	LongTermCapitalGainsTaxSaved USD `json:"longTermCapitalGainsTaxSaved"`
	NIITTaxSaved                 USD `json:"niitTaxSaved"`
	TotalFederalTaxSaved         USD `json:"totalFederalTaxSaved"`
}

// EvaluateTaxLossHarvestingResult returns cent-exact federal TLH netting,
// ordinary deduction cap, carryforward, wash-sale treatment, and NIIT savings.
type EvaluateTaxLossHarvestingResult struct {
	Status                    string               `json:"status"`
	TaxYear                   int                  `json:"taxYear"`
	FilingStatus              string               `json:"filingStatus"`
	RulesVersion              string               `json:"rulesVersion"`
	OrdinaryLossDeductionCap  USD                  `json:"ordinaryLossDeductionCap"`
	Exclusions                []string             `json:"exclusions"`
	Issues                    []TLHEvaluationIssue `json:"issues"`
	GrossHarvestedLoss        USD                  `json:"grossHarvestedLoss"`
	DisallowedWashSaleLoss    USD                  `json:"disallowedWashSaleLoss"`
	AllowedShortTermLoss      USD                  `json:"allowedShortTermLoss"`
	AllowedLongTermLoss       USD                  `json:"allowedLongTermLoss"`
	TotalBasisAdjustment      USD                  `json:"totalBasisAdjustment"`
	Baseline                  *TLHNettingPath      `json:"baseline,omitempty"`
	WithHarvest               *TLHNettingPath      `json:"withHarvest,omitempty"`
	TaxSavings                *TLHTaxSavings       `json:"taxSavings,omitempty"`
	Lots                      []TLHEvaluatedLot    `json:"lots"`
	HouseholdValuationStatus  string               `json:"householdValuationStatus,omitempty"`
	HouseholdPurchaseCoverage string               `json:"householdPurchaseCoverage,omitempty"`
}

// EvaluateTaxLossHarvesting computes cent-exact standalone federal TLH benefit
// from inline lots without opening a household store.
func EvaluateTaxLossHarvesting(ctx context.Context, req EvaluateTaxLossHarvestingRequest) (EvaluateTaxLossHarvestingResult, error) {
	if err := ctx.Err(); err != nil {
		return EvaluateTaxLossHarvestingResult{}, err
	}
	if req.AsOf != "" {
		return EvaluateTaxLossHarvestingResult{}, contractjson.At("asOf", errors.New("household-backed asOf screening requires a Household; use (*Household).EvaluateTaxLossHarvesting"))
	}
	if err := validateEvaluateTLHRequest(req); err != nil {
		return EvaluateTaxLossHarvestingResult{}, err
	}
	return evaluateTLHCore(ctx, req, nil)
}

// EvaluateTaxLossHarvesting computes cent-exact federal TLH benefit from either
// inline lots or saved household brokerage lots screened at req.AsOf in one
// read-only transaction.
func (h *Household) EvaluateTaxLossHarvesting(ctx context.Context, req EvaluateTaxLossHarvestingRequest) (EvaluateTaxLossHarvestingResult, error) {
	if err := ctx.Err(); err != nil {
		return EvaluateTaxLossHarvestingResult{}, err
	}
	if err := validateEvaluateTLHRequest(req); err != nil {
		return EvaluateTaxLossHarvestingResult{}, err
	}
	if req.AsOf == "" {
		return evaluateTLHCore(ctx, req, nil)
	}
	if len(req.Lots) > 0 {
		return EvaluateTaxLossHarvestingResult{}, contractjson.Invalid(errors.New("supply either asOf or inline lots, not both"))
	}
	lookbackFrom, forwardThrough, err := screenAsOfDates(req.AsOf)
	if err != nil {
		return EvaluateTaxLossHarvestingResult{}, err
	}
	asOfTime, _ := time.Parse(time.DateOnly, req.AsOf)
	if asOfTime.Year() != req.TaxYear {
		return EvaluateTaxLossHarvestingResult{}, contractjson.At("asOf", fmt.Errorf("asOf year %d must match taxYear %d", asOfTime.Year(), req.TaxYear))
	}
	if unsupported, hasUnsupported := tlhUnsupportedResult(req, "", ""); hasUnsupported {
		return unsupported, nil
	}

	screened, err := transaction(ctx, h.db.View, func(tx household.Reader) (ScreenTaxLossHarvestingResult, error) {
		return screenTaxLossHarvestingTx(ctx, tx, req.AsOf, lookbackFrom, forwardThrough)
	})
	if err != nil {
		return EvaluateTaxLossHarvestingResult{}, err
	}
	return evaluateTLHCore(ctx, req, &screened)
}

func computeProportionalDisallowed(grossLossCents int64, lotShares, replShares ShareQuantity) int64 {
	if grossLossCents <= 0 {
		return 0
	}
	lotUnits := lotShares.units()
	replUnits := replShares.units()
	if lotUnits.Sign() <= 0 || replUnits.Sign() <= 0 {
		return 0
	}
	if replUnits.Cmp(lotUnits) >= 0 {
		return grossLossCents
	}
	// roundHalfUp(grossLossCents * replUnits / lotUnits)
	num := new(big.Int).Mul(big.NewInt(grossLossCents), replUnits)
	twoNum := new(big.Int).Mul(num, big.NewInt(2))
	twoNum.Add(twoNum, lotUnits)
	denom := new(big.Int).Mul(big.NewInt(2), lotUnits)
	return new(big.Int).Quo(twoNum, denom).Int64()
}

func computeTLHPath(
	ordinaryIncomeCents, realizedSTCents, realizedLTCents int64,
	priorSTCF, priorLTCF, harvestedSTCents, harvestedLTCents int64,
	otherNIICents int64,
	rules specialist.TaxRulesYear,
) (TLHNettingPath, error) {
	// Step 1 & 2: Net ST and Net LT independently.
	netST, err := checkedSub64(realizedSTCents, priorSTCF)
	if err != nil {
		return TLHNettingPath{}, err
	}
	netST, err = checkedSub64(netST, harvestedSTCents)
	if err != nil {
		return TLHNettingPath{}, err
	}
	netLT, err := checkedSub64(realizedLTCents, priorLTCF)
	if err != nil {
		return TLHNettingPath{}, err
	}
	netLT, err = checkedSub64(netLT, harvestedLTCents)
	if err != nil {
		return TLHNettingPath{}, err
	}

	// Step 3: IRC §1222 cross-netting of opposite signs.
	if netST < 0 && netLT > 0 {
		negST, err := checkedSub64(0, netST)
		if err != nil {
			return TLHNettingPath{}, err
		}
		offset := min(negST, netLT)
		netST += offset
		netLT -= offset
	} else if netLT < 0 && netST > 0 {
		negLT, err := checkedSub64(0, netLT)
		if err != nil {
			return TLHNettingPath{}, err
		}
		offset := min(negLT, netST)
		netLT += offset
		netST -= offset
	}

	// Step 4: IRC §1211(b) ordinary deduction cap ($3,000 single/MFJ/HOH, $1,500 MFS)
	// and IRC §1212(b) ST-before-LT carryforward consumption.
	var (
		taxableST, taxableLT int64
		ordDed               int64
		cfST, cfLT           int64
	)
	if netST <= 0 && netLT <= 0 {
		lossST, err := checkedSub64(0, netST)
		if err != nil {
			return TLHNettingPath{}, err
		}
		lossLT, err := checkedSub64(0, netLT)
		if err != nil {
			return TLHNettingPath{}, err
		}
		totalNetLoss, err := checkedAdd64(lossST, lossLT)
		if err != nil {
			return TLHNettingPath{}, err
		}
		ordDed = min(rules.CapitalLossCapCents, totalNetLoss)
		stUsed := min(lossST, ordDed)
		ltUsed := min(lossLT, ordDed-stUsed)
		cfST = lossST - stUsed
		cfLT = lossLT - ltUsed
	} else {
		if netST > 0 {
			taxableST = netST
		}
		if netLT > 0 {
			taxableLT = netLT
		}
	}

	ordPlusST, err := checkedAdd64(ordinaryIncomeCents, taxableST)
	if err != nil {
		return TLHNettingPath{}, err
	}
	ordAfterLoss := max(int64(0), ordPlusST-ordDed)
	agi, err := checkedAdd64(ordAfterLoss, taxableLT)
	if err != nil {
		return TLHNettingPath{}, err
	}
	// Under Form 1040 QDCGTW / Schedule D Tax Worksheet, any standard deduction
	// exceeding ordinary+ST income reduces taxable LTCG before applying stacked
	// 0%/15%/20% LTCG brackets.
	taxableOrd, taxableLTForBrackets, err := rules.DeductionSplitCents(ordAfterLoss, taxableLT, rules.StandardDeductionCents)
	if err != nil {
		return TLHNettingPath{}, contractjson.Invalid(err)
	}
	ordTax, err := rules.OrdinaryTaxCents(taxableOrd)
	if err != nil {
		return TLHNettingPath{}, contractjson.Invalid(err)
	}
	ltcgTax, err := rules.LTCGTaxCents(taxableOrd, taxableLTForBrackets)
	if err != nil {
		return TLHNettingPath{}, contractjson.Invalid(err)
	}
	// Under Treas. Reg. §1.1411-4(f)(4)(ii) (Form 8960), capital losses allowed
	// against ordinary income under IRC §1211(b) reduce Net Investment Income.
	niiPlusST, err := checkedAdd64(otherNIICents, taxableST)
	if err != nil {
		return TLHNettingPath{}, err
	}
	niiGross, err := checkedAdd64(niiPlusST, taxableLT)
	if err != nil {
		return TLHNettingPath{}, err
	}
	nii := max(int64(0), niiGross-ordDed)
	niitTax, err := rules.NIITTaxCents(agi, nii)
	if err != nil {
		return TLHNettingPath{}, contractjson.Invalid(err)
	}
	ordPlusLTCG, err := checkedAdd64(ordTax, ltcgTax)
	if err != nil {
		return TLHNettingPath{}, err
	}
	totalTax, err := checkedAdd64(ordPlusLTCG, niitTax)
	if err != nil {
		return TLHNettingPath{}, err
	}

	return TLHNettingPath{
		TaxableShortTermGain:    USDFromCents(taxableST),
		TaxableLongTermGain:     USDFromCents(taxableLT),
		OrdinaryIncomeDeduction: USDFromCents(ordDed),
		ShortTermCarryforward:   USDFromCents(cfST),
		LongTermCarryforward:    USDFromCents(cfLT),
		OrdinaryIncomeTax:       USDFromCents(ordTax),
		LongTermCapitalGainsTax: USDFromCents(ltcgTax),
		NIITTax:                 USDFromCents(niitTax),
		TotalFederalTax:         USDFromCents(totalTax),
	}, nil
}

func validateEvaluateTLHRequest(req EvaluateTaxLossHarvestingRequest) error {
	if req.TaxYear < 1900 || req.TaxYear > 2200 {
		return contractjson.At("taxYear", errors.New("taxYear must be an integer from 1900 to 2200"))
	}
	switch req.FilingStatus {
	case "single", "married_joint", "head_of_household", "married_separate":
	default:
		return contractjson.At("filingStatus", errors.New("filingStatus must be single, married_joint, head_of_household, or married_separate"))
	}
	if req.OrdinaryIncome.Cents() < 0 {
		return contractjson.At("ordinaryIncome", errors.New("ordinaryIncome must be nonnegative"))
	}
	if req.RealizedShortTermGains.Cents() < 0 {
		return contractjson.At("realizedShortTermGains", errors.New("realizedShortTermGains must be nonnegative"))
	}
	if req.RealizedLongTermGains.Cents() < 0 {
		return contractjson.At("realizedLongTermGains", errors.New("realizedLongTermGains must be nonnegative"))
	}
	if req.PriorShortTermLossCarryforward.Cents() < 0 {
		return contractjson.At("priorShortTermLossCarryforward", errors.New("priorShortTermLossCarryforward must be nonnegative"))
	}
	if req.PriorLongTermLossCarryforward.Cents() < 0 {
		return contractjson.At("priorLongTermLossCarryforward", errors.New("priorLongTermLossCarryforward must be nonnegative"))
	}
	if req.OtherNetInvestmentIncome.Cents() < 0 {
		return contractjson.At("otherNetInvestmentIncome", errors.New("otherNetInvestmentIncome must be nonnegative"))
	}
	seenReq := map[string]bool{}
	for i, code := range req.RequiredTaxTreatments {
		if _, ok := tlhEvalExclusionMessages[code]; !ok {
			return contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("unknown required tax treatment %q", code)))
		}
		if seenReq[code] {
			return contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate required tax treatment %q", code)))
		}
		seenReq[code] = true
	}

	// Validate inline lots if provided.
	for i, lot := range req.Lots {
		if strings.TrimSpace(lot.ID) == "" {
			return contractjson.At("lots", contractjson.At(strconv.Itoa(i), contractjson.At("id", errors.New("lot id must be nonblank"))))
		}
		if strings.TrimSpace(lot.Symbol) == "" {
			return contractjson.At("lots", contractjson.At(strconv.Itoa(i), contractjson.At("symbol", errors.New("lot symbol must be nonblank"))))
		}
		if lot.Term != "short" && lot.Term != "long" {
			return contractjson.At("lots", contractjson.At(strconv.Itoa(i), contractjson.At("term", errors.New("lot term must be short or long"))))
		}
		if lot.CostBasis.Cents() < 0 {
			return contractjson.At("lots", contractjson.At(strconv.Itoa(i), contractjson.At("costBasis", errors.New("costBasis must be nonnegative"))))
		}
		if lot.MarketValue.Cents() < 0 {
			return contractjson.At("lots", contractjson.At(strconv.Itoa(i), contractjson.At("marketValue", errors.New("marketValue must be nonnegative"))))
		}
		if lot.Shares != nil && lot.Shares.units().Sign() <= 0 {
			return contractjson.At("lots", contractjson.At(strconv.Itoa(i), contractjson.At("shares", errors.New("shares must be positive"))))
		}
		if lot.WashSaleReplacement != nil {
			ak := lot.WashSaleReplacement.AccountKind
			if ak != "taxable" && ak != "ira" {
				return contractjson.At("lots", contractjson.At(strconv.Itoa(i), contractjson.At("washSaleReplacement", contractjson.At("accountKind", errors.New("accountKind must be taxable or ira")))))
			}
			if lot.WashSaleReplacement.Shares != nil {
				if lot.WashSaleReplacement.Shares.units().Sign() <= 0 {
					return contractjson.At("lots", contractjson.At(strconv.Itoa(i), contractjson.At("washSaleReplacement", contractjson.At("shares", errors.New("replacement shares must be positive")))))
				}
				if lot.Shares == nil {
					return contractjson.At("lots", contractjson.At(strconv.Itoa(i), contractjson.At("shares", errors.New("supply lot shares when washSaleReplacement.shares is specified"))))
				}
			}
		}
	}
	return nil
}

func tlhUnsupportedResult(req EvaluateTaxLossHarvestingRequest, valuationStatus, purchaseCoverage string) (EvaluateTaxLossHarvestingResult, bool) {
	var unsupported []TLHEvaluationIssue
	if req.TaxYear != tlhEvalSupportedYear {
		unsupported = append(unsupported, TLHEvaluationIssue{
			Code:    "unsupported_tax_year",
			Pointer: "/taxYear",
			Message: fmt.Sprintf("taxYear %d is outside the reviewed %d federal tax rule edition", req.TaxYear, tlhEvalSupportedYear),
		})
	}
	for i, code := range req.RequiredTaxTreatments {
		unsupported = append(unsupported, TLHEvaluationIssue{
			Code:    code,
			Pointer: fmt.Sprintf("/requiredTaxTreatments/%d", i),
			Message: tlhEvalExclusionMessages[code],
		})
	}
	if len(unsupported) == 0 {
		return EvaluateTaxLossHarvestingResult{}, false
	}
	rulesInfo := specialist.TaxRulesInfo()
	return EvaluateTaxLossHarvestingResult{
		Status:                    "unsupported",
		TaxYear:                   req.TaxYear,
		FilingStatus:              req.FilingStatus,
		RulesVersion:              rulesInfo.RulesVersion,
		Exclusions:                append([]string(nil), tlhEvalExclusions...),
		Issues:                    unsupported,
		Lots:                      []TLHEvaluatedLot{},
		HouseholdValuationStatus:  valuationStatus,
		HouseholdPurchaseCoverage: purchaseCoverage,
	}, true
}

func formatTLHScreenDiagnosticMessage(d TaxLossHarvestingDiagnostic) string {
	var parts []string
	if d.Scope != "" {
		parts = append(parts, d.Scope)
	}
	if d.Code != "" {
		parts = append(parts, d.Code)
	}
	if d.AccountID != "" {
		parts = append(parts, "account="+d.AccountID)
	}
	if d.LotID != "" {
		parts = append(parts, "lot="+d.LotID)
	}
	if d.Symbol != "" {
		parts = append(parts, "symbol="+d.Symbol)
	}
	if len(parts) == 0 {
		return "household tax-loss harvesting screening is incomplete"
	}
	return "household screening diagnostic: " + strings.Join(parts, " ")
}

func evaluateTLHCore(
	ctx context.Context,
	req EvaluateTaxLossHarvestingRequest,
	screened *ScreenTaxLossHarvestingResult,
) (EvaluateTaxLossHarvestingResult, error) {
	if err := ctx.Err(); err != nil {
		return EvaluateTaxLossHarvestingResult{}, err
	}

	valuationStatus := ""
	purchaseCoverage := ""
	var householdCandidates []TaxLossHarvestingCandidate
	if screened != nil {
		valuationStatus = screened.ValuationStatus
		purchaseCoverage = screened.PurchaseCoverage
		householdCandidates = screened.Candidates
	}

	if unsupported, hasUnsupported := tlhUnsupportedResult(req, valuationStatus, purchaseCoverage); hasUnsupported {
		return unsupported, nil
	}

	rulesInfo := specialist.TaxRulesInfo()
	base := EvaluateTaxLossHarvestingResult{
		TaxYear:                   req.TaxYear,
		FilingStatus:              req.FilingStatus,
		RulesVersion:              rulesInfo.RulesVersion,
		Exclusions:                append([]string(nil), tlhEvalExclusions...),
		Issues:                    []TLHEvaluationIssue{},
		Lots:                      []TLHEvaluatedLot{},
		HouseholdValuationStatus:  valuationStatus,
		HouseholdPurchaseCoverage: purchaseCoverage,
	}

	rules, err := specialist.ResolveTaxRulesYear(tlhEvalSupportedYear, req.FilingStatus, 0)
	if err != nil {
		return EvaluateTaxLossHarvestingResult{}, err
	}
	base.OrdinaryLossDeductionCap = USDFromCents(rules.CapitalLossCapCents)

	if req.AsOf != "" && valuationStatus != "complete" {
		issues := make([]TLHEvaluationIssue, 0, len(screened.Issues))
		for _, d := range screened.Issues {
			issues = append(issues, TLHEvaluationIssue{
				Code:    d.Code,
				Pointer: "/asOf",
				Message: formatTLHScreenDiagnosticMessage(d),
			})
		}
		if len(issues) == 0 {
			issues = append(issues, TLHEvaluationIssue{
				Code:    "incomplete_valuation",
				Pointer: "/asOf",
				Message: fmt.Sprintf("household valuation status is %q; complete valuation is required to evaluate tax-loss harvesting", valuationStatus),
			})
		}
		base.Status = "incomplete"
		base.Issues = issues
		return base, nil
	}

	var (
		grossTotal, disallowedTotal, allowedST, allowedLT, basisAdjTotal int64
		evaluatedLots                                                    []TLHEvaluatedLot
	)

	if req.AsOf != "" {
		evaluatedLots = make([]TLHEvaluatedLot, 0, len(householdCandidates))
		for _, cand := range householdCandidates {
			gross := -cand.UnrealizedGainLoss.Cents()
			if gross <= 0 {
				continue
			}
			treatment := "none"
			disallowed := int64(0)
			basisAdj := int64(0)
			for _, c := range cand.Conflicts {
				if c.PotentialTreatment == "ira_permanent_disallowance" {
					treatment = "ira_permanent_disallowance"
					break
				}
				if c.PotentialTreatment == "review_required" {
					treatment = "review_required"
				} else if c.PotentialTreatment == "taxable_deferral" && treatment == "none" {
					treatment = "taxable_deferral"
				}
			}
			switch treatment {
			case "ira_permanent_disallowance", "review_required":
				disallowed = gross
				basisAdj = 0
			case "taxable_deferral":
				disallowed = gross
				basisAdj = gross
			}
			allowed := gross - disallowed
			grossTotal += gross
			disallowedTotal += disallowed
			basisAdjTotal += basisAdj
			if cand.Term == "short" {
				allowedST += allowed
			} else {
				allowedLT += allowed
			}
			evaluatedLots = append(evaluatedLots, TLHEvaluatedLot{
				ID:                cand.LotID,
				AccountID:         cand.AccountID,
				Symbol:            cand.Symbol,
				Term:              cand.Term,
				GrossLoss:         USDFromCents(gross),
				WashSaleTreatment: treatment,
				DisallowedLoss:    USDFromCents(disallowed),
				AllowedLoss:       USDFromCents(allowed),
				BasisAdjustment:   USDFromCents(basisAdj),
			})
		}
	} else {
		evaluatedLots = make([]TLHEvaluatedLot, 0, len(req.Lots))
		for _, lot := range req.Lots {
			gross := max(int64(0), lot.CostBasis.Cents()-lot.MarketValue.Cents())
			treatment := "none"
			disallowed := int64(0)
			basisAdj := int64(0)
			if gross > 0 && lot.WashSaleReplacement != nil {
				if lot.WashSaleReplacement.Shares != nil && lot.Shares != nil {
					disallowed = computeProportionalDisallowed(gross, *lot.Shares, *lot.WashSaleReplacement.Shares)
				} else {
					disallowed = gross
				}
				if lot.WashSaleReplacement.AccountKind == "ira" {
					treatment = "ira_permanent_disallowance"
					basisAdj = 0
				} else {
					treatment = "taxable_deferral"
					basisAdj = disallowed
				}
			}
			allowed := gross - disallowed
			grossTotal += gross
			disallowedTotal += disallowed
			basisAdjTotal += basisAdj
			if lot.Term == "short" {
				allowedST += allowed
			} else {
				allowedLT += allowed
			}
			evaluatedLots = append(evaluatedLots, TLHEvaluatedLot{
				ID:                lot.ID,
				Symbol:            lot.Symbol,
				Term:              lot.Term,
				GrossLoss:         USDFromCents(gross),
				WashSaleTreatment: treatment,
				DisallowedLoss:    USDFromCents(disallowed),
				AllowedLoss:       USDFromCents(allowed),
				BasisAdjustment:   USDFromCents(basisAdj),
			})
		}
	}

	baseline, err := computeTLHPath(
		req.OrdinaryIncome.Cents(),
		req.RealizedShortTermGains.Cents(),
		req.RealizedLongTermGains.Cents(),
		req.PriorShortTermLossCarryforward.Cents(),
		req.PriorLongTermLossCarryforward.Cents(),
		0, 0,
		req.OtherNetInvestmentIncome.Cents(),
		rules,
	)
	if err != nil {
		return EvaluateTaxLossHarvestingResult{}, err
	}
	withHarvest, err := computeTLHPath(
		req.OrdinaryIncome.Cents(),
		req.RealizedShortTermGains.Cents(),
		req.RealizedLongTermGains.Cents(),
		req.PriorShortTermLossCarryforward.Cents(),
		req.PriorLongTermLossCarryforward.Cents(),
		allowedST, allowedLT,
		req.OtherNetInvestmentIncome.Cents(),
		rules,
	)
	if err != nil {
		return EvaluateTaxLossHarvestingResult{}, err
	}
	savings := TLHTaxSavings{
		OrdinaryIncomeTaxSaved:       USDFromCents(baseline.OrdinaryIncomeTax.Cents() - withHarvest.OrdinaryIncomeTax.Cents()),
		LongTermCapitalGainsTaxSaved: USDFromCents(baseline.LongTermCapitalGainsTax.Cents() - withHarvest.LongTermCapitalGainsTax.Cents()),
		NIITTaxSaved:                 USDFromCents(baseline.NIITTax.Cents() - withHarvest.NIITTax.Cents()),
		TotalFederalTaxSaved:         USDFromCents(baseline.TotalFederalTax.Cents() - withHarvest.TotalFederalTax.Cents()),
	}

	base.Status = "complete"
	base.GrossHarvestedLoss = USDFromCents(grossTotal)
	base.DisallowedWashSaleLoss = USDFromCents(disallowedTotal)
	base.AllowedShortTermLoss = USDFromCents(allowedST)
	base.AllowedLongTermLoss = USDFromCents(allowedLT)
	base.TotalBasisAdjustment = USDFromCents(basisAdjTotal)
	base.Baseline = &baseline
	base.WithHarvest = &withHarvest
	base.TaxSavings = &savings
	base.Lots = evaluatedLots
	return base, nil
}
