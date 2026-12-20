package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	// Canonical NetWorthBridge residual sleeve identifiers.
	NetWorthBridgeResidualSleeveCash        = "cash"
	NetWorthBridgeResidualSleeveInvestments = "investments"
	NetWorthBridgeResidualSleeveDebt        = "debt"
	NetWorthBridgeResidualSleeveAssets      = "assets"
	NetWorthBridgeResidualSleeveFX          = "fx"

	// Canonical NetWorthBridge residual diagnostic reason codes.
	NetWorthBridgeReasonCashDelta                    = "cash_reconciliation_or_unrecorded_cash_delta"
	NetWorthBridgeReasonBudgetReconciliationVariance = "budget_reconciliation_variance"
	NetWorthBridgeReasonCashFXRevaluation            = "cash_fx_revaluation"
	NetWorthBridgeReasonUnfundedMidPeriodInvestment  = "unfunded_mid_period_investment_account"
	NetWorthBridgeReasonDebtOriginationOrChange      = "new_loan_origination_or_unattributed_debt_change"
	NetWorthBridgeReasonAssetAddedOrRemoved          = "asset_added_or_removed_mid_period"
)

var defaultTaxAndFeeCategories = []string{
	"advisory-fees",
	"bank-fees",
	"brokerage-fees",
	"estimated-tax",
	"federal-tax",
	"fees",
	"local-tax",
	"property-tax",
	"state-tax",
	"tax",
	"taxes",
}

// DefaultTaxAndFeeCategories returns a sorted copy of the canonical lowercase
// spending categories classified into TaxesAndFees by NetWorthBridge.
func DefaultTaxAndFeeCategories() []string {
	return slices.Clone(defaultTaxAndFeeCategories)
}

// IsValidNetWorthBridgeResidualSleeve reports whether sleeve is one of the 5
// canonical NetWorthBridge residual sleeve identifiers.
func IsValidNetWorthBridgeResidualSleeve(sleeve string) bool {
	switch sleeve {
	case NetWorthBridgeResidualSleeveCash,
		NetWorthBridgeResidualSleeveInvestments,
		NetWorthBridgeResidualSleeveDebt,
		NetWorthBridgeResidualSleeveAssets,
		NetWorthBridgeResidualSleeveFX:
		return true
	default:
		return false
	}
}

func netWorthBridgeResidualSleeveRank(sleeve string) int {
	switch sleeve {
	case NetWorthBridgeResidualSleeveCash:
		return 0
	case NetWorthBridgeResidualSleeveFX:
		return 1
	case NetWorthBridgeResidualSleeveInvestments:
		return 2
	case NetWorthBridgeResidualSleeveDebt:
		return 3
	case NetWorthBridgeResidualSleeveAssets:
		return 4
	default:
		return 5
	}
}

// NetWorthBridgeRequest configures an exact-cent NetWorthBridge waterfall
// attribution in either date mode (FromDate/ToDate + optional real estate
// market value overrides) or saved-close mode (FromCloseMonth/ToCloseMonth).
// Both modes are strictly mutually exclusive.
type NetWorthBridgeRequest struct {
	FromDate                   string         `json:"fromDate,omitempty"`
	ToDate                     string         `json:"toDate,omitempty"`
	FromCloseMonth             string         `json:"fromCloseMonth,omitempty"`
	ToCloseMonth               string         `json:"toCloseMonth,omitempty"`
	FromRealEstateMarketValues map[string]USD `json:"fromRealEstateMarketValues,omitempty"`
	ToRealEstateMarketValues   map[string]USD `json:"toRealEstateMarketValues,omitempty"`
	ExtraTaxAndFeeCategories   []string       `json:"extraTaxAndFeeCategories,omitempty"`
}

// UnmarshalJSON strictly decodes a NetWorthBridgeRequest JSON object, rejecting
// unknown fields, duplicate keys, nulls, mixed date/close modes, invalid dates
// or ranges, real-estate overrides in saved-close mode, and invalid categories.
func (r *NetWorthBridgeRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		FromDate                   *string         `json:"fromDate,omitempty"`
		ToDate                     *string         `json:"toDate,omitempty"`
		FromCloseMonth             *string         `json:"fromCloseMonth,omitempty"`
		ToCloseMonth               *string         `json:"toCloseMonth,omitempty"`
		FromRealEstateMarketValues json.RawMessage `json:"fromRealEstateMarketValues,omitempty"`
		ToRealEstateMarketValues   json.RawMessage `json:"toRealEstateMarketValues,omitempty"`
		ExtraTaxAndFeeCategories   json.RawMessage `json:"extraTaxAndFeeCategories,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}

	fromDate, err := decodeOtherAssetOptionalString("fromDate", wire.FromDate)
	if err != nil {
		return err
	}
	toDate, err := decodeOtherAssetOptionalString("toDate", wire.ToDate)
	if err != nil {
		return err
	}
	fromCloseMonth, err := decodeOtherAssetOptionalString("fromCloseMonth", wire.FromCloseMonth)
	if err != nil {
		return err
	}
	toCloseMonth, err := decodeOtherAssetOptionalString("toCloseMonth", wire.ToCloseMonth)
	if err != nil {
		return err
	}
	fromRE, err := decodeStrictMap[USD](wire.FromRealEstateMarketValues)
	if err != nil {
		return contractjson.At("fromRealEstateMarketValues", err)
	}
	toRE, err := decodeStrictMap[USD](wire.ToRealEstateMarketValues)
	if err != nil {
		return contractjson.At("toRealEstateMarketValues", err)
	}
	extraCats, err := decodeStrictStringSlice(wire.ExtraTaxAndFeeCategories)
	if err != nil {
		return contractjson.At("extraTaxAndFeeCategories", err)
	}

	decoded := NetWorthBridgeRequest{
		FromDate:                   fromDate,
		ToDate:                     toDate,
		FromCloseMonth:             fromCloseMonth,
		ToCloseMonth:               toCloseMonth,
		FromRealEstateMarketValues: fromRE,
		ToRealEstateMarketValues:   toRE,
		ExtraTaxAndFeeCategories:   extraCats,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks all NetWorthBridgeRequest invariants without mutating r.
func (r NetWorthBridgeRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a cloned copy with normalized maps and
// deduplicated, sorted lowercase extra tax/fee categories.
func (r NetWorthBridgeRequest) Canonical() (NetWorthBridgeRequest, error) {
	hasDate := r.FromDate != "" || r.ToDate != ""
	hasClose := r.FromCloseMonth != "" || r.ToCloseMonth != ""

	if !hasDate && !hasClose {
		return NetWorthBridgeRequest{}, contractjson.Invalid(errors.New("supply either fromDate/toDate or fromCloseMonth/toCloseMonth"))
	}
	if hasDate && hasClose {
		return NetWorthBridgeRequest{}, contractjson.Invalid(errors.New("cannot mix date mode (fromDate/toDate) with saved-close mode (fromCloseMonth/toCloseMonth)"))
	}

	var fromRE, toRE map[string]USD
	var err error
	if hasDate {
		if r.FromDate == "" {
			return NetWorthBridgeRequest{}, contractjson.At("fromDate", errors.New("fromDate is required in date mode"))
		}
		if r.ToDate == "" {
			return NetWorthBridgeRequest{}, contractjson.At("toDate", errors.New("toDate is required in date mode"))
		}
		if err := validateInsurancePolicyCivilDate("fromDate", r.FromDate); err != nil {
			return NetWorthBridgeRequest{}, contractjson.At("fromDate", err)
		}
		if err := validateInsurancePolicyCivilDate("toDate", r.ToDate); err != nil {
			return NetWorthBridgeRequest{}, contractjson.At("toDate", err)
		}
		if r.FromDate >= r.ToDate {
			return NetWorthBridgeRequest{}, contractjson.At("toDate", fmt.Errorf("toDate %s must be strictly after fromDate %s", r.ToDate, r.FromDate))
		}
		fromRE, err = validateRiskSlugUSDMap("fromRealEstateMarketValues", r.FromRealEstateMarketValues)
		if err != nil {
			return NetWorthBridgeRequest{}, err
		}
		toRE, err = validateRiskSlugUSDMap("toRealEstateMarketValues", r.ToRealEstateMarketValues)
		if err != nil {
			return NetWorthBridgeRequest{}, err
		}
	} else {
		if r.FromCloseMonth == "" {
			return NetWorthBridgeRequest{}, contractjson.At("fromCloseMonth", errors.New("fromCloseMonth is required in saved-close mode"))
		}
		if r.ToCloseMonth == "" {
			return NetWorthBridgeRequest{}, contractjson.At("toCloseMonth", errors.New("toCloseMonth is required in saved-close mode"))
		}
		if _, err := parseBillVarianceMonth(r.FromCloseMonth, "fromCloseMonth"); err != nil {
			return NetWorthBridgeRequest{}, err
		}
		if _, err := parseBillVarianceMonth(r.ToCloseMonth, "toCloseMonth"); err != nil {
			return NetWorthBridgeRequest{}, err
		}
		if r.FromCloseMonth >= r.ToCloseMonth {
			return NetWorthBridgeRequest{}, contractjson.At("toCloseMonth", fmt.Errorf("toCloseMonth %s must be strictly after fromCloseMonth %s", r.ToCloseMonth, r.FromCloseMonth))
		}
		if r.FromRealEstateMarketValues != nil {
			return NetWorthBridgeRequest{}, contractjson.At("fromRealEstateMarketValues", errors.New("real estate market value overrides cannot be supplied in saved-close mode"))
		}
		if r.ToRealEstateMarketValues != nil {
			return NetWorthBridgeRequest{}, contractjson.At("toRealEstateMarketValues", errors.New("real estate market value overrides cannot be supplied in saved-close mode"))
		}
	}

	var extraCats []string
	if len(r.ExtraTaxAndFeeCategories) > 0 {
		seen := make(map[string]bool, len(r.ExtraTaxAndFeeCategories))
		extraCats = make([]string, 0, len(r.ExtraTaxAndFeeCategories))
		for i, rawCat := range r.ExtraTaxAndFeeCategories {
			norm := strings.ToLower(strings.TrimSpace(rawCat))
			if norm == "" || !budget.ValidEnvelopeID(norm) {
				return NetWorthBridgeRequest{}, contractjson.At("extraTaxAndFeeCategories", contractjson.At(strconv.Itoa(i), fmt.Errorf("supply a lowercase spending category slug: %q", rawCat)))
			}
			if seen[norm] {
				continue
			}
			seen[norm] = true
			extraCats = append(extraCats, norm)
		}
		slices.Sort(extraCats)
	}

	return NetWorthBridgeRequest{
		FromDate:                   r.FromDate,
		ToDate:                     r.ToDate,
		FromCloseMonth:             r.FromCloseMonth,
		ToCloseMonth:               r.ToCloseMonth,
		FromRealEstateMarketValues: fromRE,
		ToRealEstateMarketValues:   toRE,
		ExtraTaxAndFeeCategories:   extraCats,
	}, nil
}

// NetWorthBridgeSleeveDelta reports exact-cent known opening, closing, and
// closing-minus-opening delta for one balance sheet sleeve.
// For Debt, Opening and Closing are positive liability magnitudes (so a
// negative Delta indicates debt paydown and a positive net worth contribution).
type NetWorthBridgeSleeveDelta struct {
	Opening  USD  `json:"opening"`
	Closing  USD  `json:"closing"`
	Delta    USD  `json:"delta"`
	Complete bool `json:"complete"`
}

// UnmarshalJSON strictly decodes a NetWorthBridgeSleeveDelta JSON object.
func (s *NetWorthBridgeSleeveDelta) UnmarshalJSON(raw []byte) error {
	type wire NetWorthBridgeSleeveDelta
	if err := contractjson.Object(raw, (*wire)(s)); err != nil {
		return err
	}
	return s.Validate()
}

// Validate checks that Delta equals Closing minus Opening to the exact cent.
func (s NetWorthBridgeSleeveDelta) Validate() error {
	want := new(big.Int).Sub(big.NewInt(s.Closing.Cents()), big.NewInt(s.Opening.Cents()))
	if !want.IsInt64() || want.Int64() != s.Delta.Cents() {
		return contractjson.At("delta", errors.New("delta must equal closing minus opening"))
	}
	return nil
}

// NetWorthBridgeSleeves groups opening/closing/delta totals across all five
// canonical balance sheet sleeves.
type NetWorthBridgeSleeves struct {
	Cash        NetWorthBridgeSleeveDelta `json:"cash"`
	Investments NetWorthBridgeSleeveDelta `json:"investments"`
	Debt        NetWorthBridgeSleeveDelta `json:"debt"`
	RealEstate  NetWorthBridgeSleeveDelta `json:"realEstate"`
	OtherAssets NetWorthBridgeSleeveDelta `json:"otherAssets"`
}

// UnmarshalJSON strictly decodes a NetWorthBridgeSleeves JSON object.
func (s *NetWorthBridgeSleeves) UnmarshalJSON(raw []byte) error {
	type wire NetWorthBridgeSleeves
	if err := contractjson.Object(raw, (*wire)(s)); err != nil {
		return err
	}
	return s.Validate()
}

// Validate checks all five sleeve deltas.
func (s NetWorthBridgeSleeves) Validate() error {
	for _, check := range []struct {
		field string
		delta NetWorthBridgeSleeveDelta
	}{
		{"cash", s.Cash},
		{"investments", s.Investments},
		{"debt", s.Debt},
		{"realEstate", s.RealEstate},
		{"otherAssets", s.OtherAssets},
	} {
		if err := check.delta.Validate(); err != nil {
			return contractjson.At(check.field, err)
		}
	}
	return nil
}

// MarketReturnBreakdown decomposes MarketReturn into recorded brokerage
// dividends, recorded brokerage interest, and price/other return.
type MarketReturnBreakdown struct {
	RecordedDividends   USD `json:"recordedDividends"`
	RecordedInterest    USD `json:"recordedInterest"`
	PriceAndOtherReturn USD `json:"priceAndOtherReturn"`
}

// UnmarshalJSON strictly decodes a MarketReturnBreakdown JSON object.
func (m *MarketReturnBreakdown) UnmarshalJSON(raw []byte) error {
	type wire MarketReturnBreakdown
	return contractjson.Object(raw, (*wire)(m))
}

// TaxesAndFeesBreakdown decomposes TaxesAndFees into cash taxes, cash fees,
// escrow tax disbursements, and brokerage trade/DRIP commissions.
type TaxesAndFeesBreakdown struct {
	CashTaxes            USD `json:"cashTaxes"`
	CashFees             USD `json:"cashFees"`
	EscrowTaxes          USD `json:"escrowTaxes"`
	BrokerageCommissions USD `json:"brokerageCommissions"`
}

// UnmarshalJSON strictly decodes a TaxesAndFeesBreakdown JSON object.
func (t *TaxesAndFeesBreakdown) UnmarshalJSON(raw []byte) error {
	type wire TaxesAndFeesBreakdown
	return contractjson.Object(raw, (*wire)(t))
}

// NetWorthBridgeResidualItem attributes a non-zero component of
// UnexplainedResidual to a specific balance-sheet or FX sleeve.
type NetWorthBridgeResidualItem struct {
	Sleeve string `json:"sleeve"`
	Amount USD    `json:"amount"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// UnmarshalJSON strictly decodes a NetWorthBridgeResidualItem JSON object.
func (i *NetWorthBridgeResidualItem) UnmarshalJSON(raw []byte) error {
	type wire NetWorthBridgeResidualItem
	if err := contractjson.Object(raw, (*wire)(i)); err != nil {
		return err
	}
	return i.Validate()
}

// Validate checks canonical sleeve and nonblank reason invariants.
func (i NetWorthBridgeResidualItem) Validate() error {
	if !IsValidNetWorthBridgeResidualSleeve(i.Sleeve) {
		return contractjson.At("sleeve", errors.New("sleeve must be cash, investments, debt, assets, or fx"))
	}
	if strings.TrimSpace(i.Reason) == "" {
		return contractjson.At("reason", errors.New("reason must be nonblank"))
	}
	return nil
}

// NetWorthBridgeResult reports the exact-cent 7-term waterfall attribution
// between two dates or two persisted MonthlyClose records:
//
//	knownOpeningNetWorth + netCashSavings + marketReturn + debtPrincipalPaydown
//	  + assetValuationDelta - taxesAndFees + unexplainedResidual == knownClosingNetWorth
type NetWorthBridgeResult struct {
	FromDate              string                       `json:"fromDate"`
	ToDate                string                       `json:"toDate"`
	FromCloseMonth        string                       `json:"fromCloseMonth,omitempty"`
	ToCloseMonth          string                       `json:"toCloseMonth,omitempty"`
	Currency              string                       `json:"currency"`
	Complete              bool                         `json:"complete"`
	ReconciledToCent      bool                         `json:"reconciledToCent"`
	OpeningNetWorth       Balance                      `json:"openingNetWorth"`
	ClosingNetWorth       Balance                      `json:"closingNetWorth"`
	NetWorthChange        Balance                      `json:"netWorthChange"`
	KnownOpeningNetWorth  USD                          `json:"knownOpeningNetWorth"`
	KnownClosingNetWorth  USD                          `json:"knownClosingNetWorth"`
	KnownNetWorthChange   USD                          `json:"knownNetWorthChange"`
	NetCashSavings        USD                          `json:"netCashSavings"`
	MarketReturn          USD                          `json:"marketReturn"`
	DebtPrincipalPaydown  USD                          `json:"debtPrincipalPaydown"`
	AssetValuationDelta   USD                          `json:"assetValuationDelta"`
	TaxesAndFees          USD                          `json:"taxesAndFees"`
	UnexplainedResidual   USD                          `json:"unexplainedResidual"`
	Sleeves               NetWorthBridgeSleeves        `json:"sleeves"`
	MarketReturnBreakdown MarketReturnBreakdown        `json:"marketReturnBreakdown"`
	TaxesAndFeesBreakdown TaxesAndFeesBreakdown        `json:"taxesAndFeesBreakdown"`
	ResidualBreakdown     []NetWorthBridgeResidualItem `json:"residualBreakdown"`
	MissingInputs         []string                     `json:"missingInputs"`
}

// UnmarshalJSON strictly decodes a NetWorthBridgeResult JSON object and
// verifies its exact-cent accounting invariants.
func (r *NetWorthBridgeResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		FromDate              string                `json:"fromDate"`
		ToDate                string                `json:"toDate"`
		FromCloseMonth        string                `json:"fromCloseMonth,omitempty"`
		ToCloseMonth          string                `json:"toCloseMonth,omitempty"`
		Currency              string                `json:"currency"`
		Complete              bool                  `json:"complete"`
		ReconciledToCent      bool                  `json:"reconciledToCent"`
		OpeningNetWorth       Balance               `json:"openingNetWorth"`
		ClosingNetWorth       Balance               `json:"closingNetWorth"`
		NetWorthChange        Balance               `json:"netWorthChange"`
		KnownOpeningNetWorth  USD                   `json:"knownOpeningNetWorth"`
		KnownClosingNetWorth  USD                   `json:"knownClosingNetWorth"`
		KnownNetWorthChange   USD                   `json:"knownNetWorthChange"`
		NetCashSavings        USD                   `json:"netCashSavings"`
		MarketReturn          USD                   `json:"marketReturn"`
		DebtPrincipalPaydown  USD                   `json:"debtPrincipalPaydown"`
		AssetValuationDelta   USD                   `json:"assetValuationDelta"`
		TaxesAndFees          USD                   `json:"taxesAndFees"`
		UnexplainedResidual   USD                   `json:"unexplainedResidual"`
		Sleeves               NetWorthBridgeSleeves `json:"sleeves"`
		MarketReturnBreakdown MarketReturnBreakdown `json:"marketReturnBreakdown"`
		TaxesAndFeesBreakdown TaxesAndFeesBreakdown `json:"taxesAndFeesBreakdown"`
		ResidualBreakdown     json.RawMessage       `json:"residualBreakdown"`
		MissingInputs         json.RawMessage       `json:"missingInputs"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	residuals, err := decodeStrictSlice[NetWorthBridgeResidualItem](wire.ResidualBreakdown)
	if err != nil {
		return contractjson.At("residualBreakdown", err)
	}
	missingInputs, err := decodeStrictStringSlice(wire.MissingInputs)
	if err != nil {
		return contractjson.At("missingInputs", err)
	}
	decoded := NetWorthBridgeResult{
		FromDate:              wire.FromDate,
		ToDate:                wire.ToDate,
		FromCloseMonth:        wire.FromCloseMonth,
		ToCloseMonth:          wire.ToCloseMonth,
		Currency:              wire.Currency,
		Complete:              wire.Complete,
		ReconciledToCent:      wire.ReconciledToCent,
		OpeningNetWorth:       wire.OpeningNetWorth,
		ClosingNetWorth:       wire.ClosingNetWorth,
		NetWorthChange:        wire.NetWorthChange,
		KnownOpeningNetWorth:  wire.KnownOpeningNetWorth,
		KnownClosingNetWorth:  wire.KnownClosingNetWorth,
		KnownNetWorthChange:   wire.KnownNetWorthChange,
		NetCashSavings:        wire.NetCashSavings,
		MarketReturn:          wire.MarketReturn,
		DebtPrincipalPaydown:  wire.DebtPrincipalPaydown,
		AssetValuationDelta:   wire.AssetValuationDelta,
		TaxesAndFees:          wire.TaxesAndFees,
		UnexplainedResidual:   wire.UnexplainedResidual,
		Sleeves:               wire.Sleeves,
		MarketReturnBreakdown: wire.MarketReturnBreakdown,
		TaxesAndFeesBreakdown: wire.TaxesAndFeesBreakdown,
		ResidualBreakdown:     residuals,
		MissingInputs:         missingInputs,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks structural and exact-cent accounting invariants on r.
func (r NetWorthBridgeResult) Validate() error {
	if err := validateInsurancePolicyCivilDate("fromDate", r.FromDate); err != nil {
		return contractjson.At("fromDate", err)
	}
	if err := validateInsurancePolicyCivilDate("toDate", r.ToDate); err != nil {
		return contractjson.At("toDate", err)
	}
	if r.FromDate >= r.ToDate {
		return contractjson.At("toDate", fmt.Errorf("toDate %s must be strictly after fromDate %s", r.ToDate, r.FromDate))
	}
	if (r.FromCloseMonth == "") != (r.ToCloseMonth == "") {
		return contractjson.Invalid(errors.New("fromCloseMonth and toCloseMonth must both be set or both omitted"))
	}
	if r.FromCloseMonth != "" {
		_, fromEnd, err := monthlyCloseMonthBounds(r.FromCloseMonth)
		if err != nil {
			return contractjson.At("fromCloseMonth", err)
		}
		_, toEnd, err := monthlyCloseMonthBounds(r.ToCloseMonth)
		if err != nil {
			return contractjson.At("toCloseMonth", err)
		}
		if r.FromCloseMonth >= r.ToCloseMonth {
			return contractjson.At("toCloseMonth", fmt.Errorf("toCloseMonth %s must be strictly after fromCloseMonth %s", r.ToCloseMonth, r.FromCloseMonth))
		}
		if r.FromDate != fromEnd {
			return contractjson.At("fromDate", fmt.Errorf("fromDate must match monthEnd %s for fromCloseMonth %s", fromEnd, r.FromCloseMonth))
		}
		if r.ToDate != toEnd {
			return contractjson.At("toDate", fmt.Errorf("toDate must match monthEnd %s for toCloseMonth %s", toEnd, r.ToCloseMonth))
		}
	}
	if r.Currency != "USD" {
		return contractjson.At("currency", errors.New("currency must be USD"))
	}
	if err := r.Sleeves.Validate(); err != nil {
		return contractjson.At("sleeves", err)
	}

	wantChange := new(big.Int).Sub(big.NewInt(r.KnownClosingNetWorth.Cents()), big.NewInt(r.KnownOpeningNetWorth.Cents()))
	if !wantChange.IsInt64() || wantChange.Int64() != r.KnownNetWorthChange.Cents() {
		return contractjson.At("knownNetWorthChange", errors.New("knownNetWorthChange must equal knownClosingNetWorth minus knownOpeningNetWorth"))
	}

	lhs := big.NewInt(r.KnownOpeningNetWorth.Cents())
	lhs.Add(lhs, big.NewInt(r.NetCashSavings.Cents()))
	lhs.Add(lhs, big.NewInt(r.MarketReturn.Cents()))
	lhs.Add(lhs, big.NewInt(r.DebtPrincipalPaydown.Cents()))
	lhs.Add(lhs, big.NewInt(r.AssetValuationDelta.Cents()))
	lhs.Sub(lhs, big.NewInt(r.TaxesAndFees.Cents()))
	lhs.Add(lhs, big.NewInt(r.UnexplainedResidual.Cents()))
	wantReconciled := lhs.Cmp(big.NewInt(r.KnownClosingNetWorth.Cents())) == 0
	if r.ReconciledToCent != wantReconciled || !r.ReconciledToCent {
		return contractjson.At("reconciledToCent", errors.New("waterfall terms must reconcile exactly to knownClosingNetWorth"))
	}

	mrSum := new(big.Int).Add(big.NewInt(r.MarketReturnBreakdown.RecordedDividends.Cents()), big.NewInt(r.MarketReturnBreakdown.RecordedInterest.Cents()))
	mrSum.Add(mrSum, big.NewInt(r.MarketReturnBreakdown.PriceAndOtherReturn.Cents()))
	if !mrSum.IsInt64() || mrSum.Int64() != r.MarketReturn.Cents() {
		return contractjson.At("marketReturnBreakdown", errors.New("marketReturnBreakdown components must sum to marketReturn"))
	}

	tfSum := new(big.Int).Add(big.NewInt(r.TaxesAndFeesBreakdown.CashTaxes.Cents()), big.NewInt(r.TaxesAndFeesBreakdown.CashFees.Cents()))
	tfSum.Add(tfSum, big.NewInt(r.TaxesAndFeesBreakdown.EscrowTaxes.Cents()))
	tfSum.Add(tfSum, big.NewInt(r.TaxesAndFeesBreakdown.BrokerageCommissions.Cents()))
	if !tfSum.IsInt64() || tfSum.Int64() != r.TaxesAndFees.Cents() {
		return contractjson.At("taxesAndFeesBreakdown", errors.New("taxesAndFeesBreakdown components must sum to taxesAndFees"))
	}

	if r.ResidualBreakdown == nil {
		return contractjson.At("residualBreakdown", errors.New("residualBreakdown must be non-nil"))
	}
	resSum := new(big.Int)
	for i, item := range r.ResidualBreakdown {
		if err := item.Validate(); err != nil {
			return contractjson.At("residualBreakdown", contractjson.At(strconv.Itoa(i), err))
		}
		resSum.Add(resSum, big.NewInt(item.Amount.Cents()))
	}
	if !resSum.IsInt64() || resSum.Int64() != r.UnexplainedResidual.Cents() {
		return contractjson.At("residualBreakdown", errors.New("residualBreakdown amounts must sum to unexplainedResidual"))
	}

	if r.MissingInputs == nil {
		return contractjson.At("missingInputs", errors.New("missingInputs must be non-nil"))
	}

	openVal, openKnown := r.OpeningNetWorth.Value()
	closeVal, closeKnown := r.ClosingNetWorth.Value()
	chgVal, chgKnown := r.NetWorthChange.Value()

	if openKnown && openVal.Cents() != r.KnownOpeningNetWorth.Cents() {
		return contractjson.At("openingNetWorth", errors.New("known openingNetWorth must equal knownOpeningNetWorth"))
	}
	if closeKnown && closeVal.Cents() != r.KnownClosingNetWorth.Cents() {
		return contractjson.At("closingNetWorth", errors.New("known closingNetWorth must equal knownClosingNetWorth"))
	}
	if openKnown && closeKnown {
		if !chgKnown || chgVal.Cents() != r.KnownNetWorthChange.Cents() {
			return contractjson.At("netWorthChange", errors.New("netWorthChange must be known and equal knownNetWorthChange when both endpoints are known"))
		}
	} else if chgKnown {
		return contractjson.At("netWorthChange", errors.New("netWorthChange must be unknown when either endpoint is unknown"))
	}

	wantComplete := openKnown && closeKnown && len(r.MissingInputs) == 0
	if r.Complete != wantComplete {
		return contractjson.At("complete", fmt.Errorf("complete must be %t for endpoints known=(%t,%t) and %d missingInputs", wantComplete, openKnown, closeKnown, len(r.MissingInputs)))
	}
	return nil
}
