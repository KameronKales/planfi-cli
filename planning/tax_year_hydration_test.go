package planning_test

import (
	"bytes"
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

type countingViewStore struct {
	household.Store
	views atomic.Int64
}

func (s *countingViewStore) View(ctx context.Context, fn func(household.Reader) error) error {
	s.views.Add(1)
	return s.Store.View(ctx, fn)
}

func newCountingHousehold(t *testing.T) (*planning.Household, *countingViewStore) {
	t.Helper()
	cs := &countingViewStore{Store: memory.New()}
	h, err := planning.WithStore(cs)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	return h, cs
}

func workedCase4BasePaycheckRequest() planning.PaycheckPaceRequest {
	// MFJ household with $300,000.00 projected taxable W-2 wages ($150k YTD +
	// 10 * $15k remaining), putting MAGI well above the $250,000.00 MFJ NIIT
	// threshold so the exact NII base ($14,000.00 -> $532.00 NIIT) is binding.
	return planning.PaycheckPaceRequest{
		TaxYear:      2026,
		FilingStatus: "married_joint",
		Earners: []planning.PaycheckEarnerInput{
			{
				ID:                                   "primary",
				Age:                                  42,
				RemainingPayPeriods:                  10,
				GrossPerPaycheck:                     planning.USDFromCents(15_000_00),
				YTDGross:                             planning.USDFromCents(150_000_00),
				YTDFederalWithholding:                planning.USDFromCents(24_000_00),
				CurrentFederalWithholdingPerPaycheck: planning.USDFromCents(2_400_00),
			},
		},
	}
}

func seedWorkedCase4Household(t *testing.T, h *planning.Household) planning.VersionedEnvelope[planning.TaxYearPosition] {
	t.Helper()
	ctx := t.Context()

	// Persisted TaxYearPosition:
	// - PriorYearSafeHarbor: returnFiled=true, agi=$300,000.00, totalTax=$55,000.00 (-> 110% = $60,500.00)
	// - Explicit $0.00/$0.00 carryforwards
	// - Q1 ($4,000 on 2026-04-15) + Q2 ($4,000 on 2026-06-15) = $8,000.00 <= 2026-07-01;
	//   Q3 ($4,000 on 2026-09-15) excluded at asOf=2026-07-01.
	savedPos, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2026-07-01",
		Payload: planning.TaxYearPosition{
			TaxYear:      2026,
			FilingStatus: planning.TaxYearFilingStatusMarriedJoint,
			PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
				ReturnFiled: true,
				AGI:         typUSD(t, "300000.00"),
				TotalTax:    typUSD(t, "55000.00"),
			},
			Carryforwards: &planning.TaxYearCarryforwards{
				ShortTermCapitalLoss: typUSDPtr(t, "0.00"),
				LongTermCapitalLoss:  typUSDPtr(t, "0.00"),
			},
			EstimatedCurrentYearFederalTax: typUSDPtr(t, "65000.00"),
			EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
				{ID: "fed-q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-15", Amount: typUSD(t, "4000.00")},
				{ID: "fed-q2", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 2, PaymentDate: "2026-06-15", Amount: typUSD(t, "4000.00")},
				{ID: "fed-q3", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 3, PaymentDate: "2026-09-15", Amount: typUSD(t, "4000.00")},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveTaxYearPosition(Worked Case 4): %v", err)
	}

	// Taxable brokerage:
	// - LT lot acquired 2024-01-10 (100 sh VOO, basis $20,000.00) sold 2026-06-10 @ $300.00 -> +$10,000.00 LT gain.
	// - Qualified dividend: $2,000.00 (2026-06-20).
	// - Non-qualified ordinary dividend: $500.00 (2026-06-20) -> total ordinary dividends $2,500.00 ($2,000 qual + $500 non-qual).
	// - Sweep interest: $1,500.00 (2026-06-25).
	lotLT := &planning.BrokerageLot{
		ID:       "lot-voo-2024",
		Acquired: "2024-01-10",
		Shares:   100,
	}
	lotLT.SetQuantity(planning.WholeShares(100))

	acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "wc4-brok",
			Name:        "Joint Brokerage",
			Owners:      []string{"Alex", "Jordan"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-01-15",
			Balance:     planning.KnownBalance(typUSD(t, "25000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: typUSD(t, "5000.00")},
				{Name: "VOO", Symbol: "VOO", AssetClass: "us_equity", Value: typUSD(t, "20000.00"), CostBasis: typUSDPtr(t, "20000.00"), Lot: lotLT},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(wc4-brok): %v", err)
	}

	sellLT := planning.BrokerageTrade{
		ID:     "sell-voo-lt",
		Date:   "2026-06-10",
		Side:   "sell",
		Symbol: "VOO",
		LotID:  "lot-voo-2024",
		Price:  typUSD(t, "300.00"),
	}
	sellLT.SetQuantity(planning.WholeShares(100))
	acct, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Trade:    sellLT,
	})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(sell LT): %v", err)
	}

	acct, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Dividend: planning.BrokerageDividend{
			ID:           "div-qual",
			Date:         "2026-06-20",
			Symbol:       "VOO",
			Amount:       typUSD(t, "2000.00"),
			TaxCharacter: "qualified",
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageDividend(qualified): %v", err)
	}

	acct, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Dividend: planning.BrokerageDividend{
			ID:           "div-ord",
			Date:         "2026-06-20",
			Symbol:       "BND",
			Amount:       typUSD(t, "500.00"),
			TaxCharacter: "ordinary",
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageDividend(ordinary): %v", err)
	}

	if _, err := h.PostBrokerageInterest(ctx, planning.PostBrokerageInterestRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Interest: planning.BrokerageInterest{
			ID:     "int-sweep",
			Date:   "2026-06-25",
			Amount: typUSD(t, "1500.00"),
		},
	}); err != nil {
		t.Fatalf("PostBrokerageInterest(sweep): %v", err)
	}

	return savedPos
}

// TestTaxYearHydrationCheckPaycheckPaceWorkedCase4 verifies Worked Case 4 from
// #942 / #990:
//   - Exact-cent hydration: PriorYear.TotalTax=$55,000.00 (priorYearTarget=$60,500.00),
//     EstimatedTaxPaymentsMade=$8,000.00 (Q3 $4,000.00 excluded),
//     LongTermCapitalGains=$12,000.00, OtherOrdinaryIncome=$2,000.00,
//     OtherNetInvestmentIncome=$2,000.00, and total NIIT base=$14,000.00
//     ($532.00 NIIT at 3.8%, zero double-counting).
//   - Explicit caller override (estimatedTaxPaymentsMade=$9,500.00) wins.
//   - useTaxYearPosition=false is 100% byte-identical to stateless planning.CheckPaycheckPace.
//   - Stateless rejection and invalid asOf/useTaxYearPosition combinations fail with exact pointers.
func TestTaxYearHydrationCheckPaycheckPaceWorkedCase4(t *testing.T) {
	ctx := t.Context()
	h, cs := newCountingHousehold(t)
	savedPos := seedWorkedCase4Household(t, h)

	baseReq := workedCase4BasePaycheckRequest()

	// 1. Default useTaxYearPosition=false is 100% byte-identical to stateless CheckPaycheckPace.
	statelessRes, err := planning.CheckPaycheckPace(ctx, baseReq)
	if err != nil {
		t.Fatalf("stateless CheckPaycheckPace: %v", err)
	}
	defaultRes, err := h.CheckPaycheckPace(ctx, baseReq)
	if err != nil {
		t.Fatalf("h.CheckPaycheckPace(default): %v", err)
	}
	if defaultRes.TaxYearPositionApplied != nil {
		t.Fatalf("expected nil TaxYearPositionApplied when useTaxYearPosition=false, got %+v", defaultRes.TaxYearPositionApplied)
	}
	if !bytes.Equal(mustMarshalJSON(t, statelessRes), mustMarshalJSON(t, defaultRes)) {
		t.Fatalf("default useTaxYearPosition=false diverged from stateless:\nstateless: %s\ndefault  : %s",
			mustMarshalJSON(t, statelessRes), mustMarshalJSON(t, defaultRes))
	}

	// 2. Opt-in useTaxYearPosition=true at asOf=2026-07-01 (single h.db.View snapshot).
	hydratedReq := baseReq
	hydratedReq.UseTaxYearPosition = true
	hydratedReq.AsOf = "2026-07-01"

	cs.views.Store(0)
	hydratedRes, err := h.CheckPaycheckPace(ctx, hydratedReq)
	if err != nil {
		t.Fatalf("h.CheckPaycheckPace(useTaxYearPosition=true): %v", err)
	}
	if gotViews := cs.views.Load(); gotViews != 1 {
		t.Fatalf("expected exactly 1 h.db.View snapshot for CheckPaycheckPace hydration, got %d", gotViews)
	}

	// Independently build manual stateless request with exact Worked Case 4 hydrated figures.
	manualReq := baseReq
	manualReq.PriorYear = &planning.PaycheckPriorYearInput{
		ReturnFiled: true,
		AGI:         typUSD(t, "300000.00"),
		TotalTax:    typUSD(t, "55000.00"),
	}
	manualReq.EstimatedTaxPaymentsMade = typUSD(t, "8000.00")
	manualReq.LongTermCapitalGains = typUSD(t, "12000.00")
	manualReq.OtherOrdinaryIncome = typUSD(t, "2000.00")
	manualReq.OtherNetInvestmentIncome = typUSD(t, "2000.00")

	manualRes, err := planning.CheckPaycheckPace(ctx, manualReq)
	if err != nil {
		t.Fatalf("stateless manual CheckPaycheckPace: %v", err)
	}

	// Verify exact-cent Worked Case 4 milestones:
	// - PriorYearTarget = 110% * $55,000.00 = $60,500.00
	// - EstimatedTaxPaymentsMade = $8,000.00 (Q3 $4,000.00 excluded)
	// - ProjectedAGI = $300,000.00 W-2 + $2,000.00 OtherOrd + $12,000.00 LTCG = $314,000.00
	// - LTCGTaxableIncome = $12,000.00
	// - NIIT = 3.8% * ($12,000.00 + $2,000.00) = 3.8% * $14,000.00 = $532.00 (zero double-counting!)
	if hydratedRes.SafeHarbor == nil || hydratedRes.SafeHarbor.PriorYearTarget == nil ||
		*hydratedRes.SafeHarbor.PriorYearTarget != typUSD(t, "60500.00") {
		t.Fatalf("expected priorYearTarget=$60,500.00, got %+v", hydratedRes.SafeHarbor)
	}
	if hydratedRes.FederalTax == nil {
		t.Fatalf("expected non-nil FederalTax")
	}
	if hydratedRes.FederalTax.EstimatedTaxPaymentsMade != typUSD(t, "8000.00") {
		t.Fatalf("estimatedTaxPaymentsMade = %s, want $8,000.00", hydratedRes.FederalTax.EstimatedTaxPaymentsMade)
	}
	if hydratedRes.FederalTax.ProjectedAGI != typUSD(t, "314000.00") {
		t.Fatalf("projectedAgi = %s, want $314,000.00", hydratedRes.FederalTax.ProjectedAGI)
	}
	if hydratedRes.FederalTax.LTCGTaxableIncome != typUSD(t, "12000.00") {
		t.Fatalf("ltcgTaxableIncome = %s, want $12,000.00", hydratedRes.FederalTax.LTCGTaxableIncome)
	}
	if hydratedRes.FederalTax.NIITTax != typUSD(t, "532.00") {
		t.Fatalf("niitTax = %s, want $532.00 (3.8%% of $14,000.00 NII, zero double-counting)", hydratedRes.FederalTax.NIITTax)
	}

	// Verify TaxYearPositionApplied provenance.
	wantFields := []string{
		"estimatedTaxPaymentsMade",
		"longTermCapitalGains",
		"otherNetInvestmentIncome",
		"otherOrdinaryIncome",
		"priorYear",
	}
	if hydratedRes.TaxYearPositionApplied == nil ||
		hydratedRes.TaxYearPositionApplied.TaxYear != 2026 ||
		hydratedRes.TaxYearPositionApplied.AsOf != "2026-07-01" ||
		hydratedRes.TaxYearPositionApplied.Revision != savedPos.Revision ||
		hydratedRes.TaxYearPositionApplied.Completeness != planning.TaxYearCompletenessComplete ||
		!slices.Equal(hydratedRes.TaxYearPositionApplied.HydratedFields, wantFields) {
		t.Fatalf("unexpected TaxYearPositionApplied: %+v", hydratedRes.TaxYearPositionApplied)
	}

	// Stripping TaxYearPositionApplied must match manual stateless CheckPaycheckPace byte-for-byte.
	hydratedWithoutMeta := hydratedRes
	hydratedWithoutMeta.TaxYearPositionApplied = nil
	if !bytes.Equal(mustMarshalJSON(t, manualRes), mustMarshalJSON(t, hydratedWithoutMeta)) {
		t.Fatalf("hydrated Worked Case 4 diverged from manual stateless inputs:\nmanual  : %s\nhydrated: %s",
			mustMarshalJSON(t, manualRes), mustMarshalJSON(t, hydratedWithoutMeta))
	}

	// 3. Explicit caller override: estimatedTaxPaymentsMade=$9,500.00 beats hydrated $8,000.00.
	overrideReq := hydratedReq
	overrideReq.EstimatedTaxPaymentsMade = typUSD(t, "9500.00")
	overrideRes, err := h.CheckPaycheckPace(ctx, overrideReq)
	if err != nil {
		t.Fatalf("h.CheckPaycheckPace(override): %v", err)
	}
	if overrideRes.FederalTax.EstimatedTaxPaymentsMade != typUSD(t, "9500.00") {
		t.Fatalf("override estimatedTaxPaymentsMade = %s, want $9,500.00", overrideRes.FederalTax.EstimatedTaxPaymentsMade)
	}
	if overrideRes.FederalTax.NIITTax != typUSD(t, "532.00") {
		t.Fatalf("override niitTax = %s, want $532.00", overrideRes.FederalTax.NIITTax)
	}
	wantOverrideFields := []string{
		"longTermCapitalGains",
		"otherNetInvestmentIncome",
		"otherOrdinaryIncome",
		"priorYear",
	}
	if overrideRes.TaxYearPositionApplied == nil ||
		!slices.Equal(overrideRes.TaxYearPositionApplied.HydratedFields, wantOverrideFields) {
		t.Fatalf("expected estimatedTaxPaymentsMade excluded from hydratedFields on override, got %+v", overrideRes.TaxYearPositionApplied)
	}

	// 4. Negative controls: stateless rejection and asOf coupling.
	if _, err := planning.CheckPaycheckPace(ctx, hydratedReq); err == nil {
		t.Fatal("expected stateless CheckPaycheckPace to reject useTaxYearPosition=true")
	} else if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/useTaxYearPosition" {
		t.Fatalf("expected /useTaxYearPosition pointer error, got %v (ptr=%q ok=%v)", err, ptr, ok)
	}

	missingAsOf := baseReq
	missingAsOf.UseTaxYearPosition = true
	if _, err := h.CheckPaycheckPace(ctx, missingAsOf); err == nil {
		t.Fatal("expected missing asOf error when useTaxYearPosition=true")
	} else if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/asOf" {
		t.Fatalf("expected /asOf pointer error, got %v (ptr=%q ok=%v)", err, ptr, ok)
	}

	strayAsOf := baseReq
	strayAsOf.AsOf = "2026-07-01"
	if _, err := h.CheckPaycheckPace(ctx, strayAsOf); err == nil {
		t.Fatal("expected stray asOf error when useTaxYearPosition=false")
	} else if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/asOf" {
		t.Fatalf("expected /asOf pointer error, got %v (ptr=%q ok=%v)", err, ptr, ok)
	}
}

// TestTaxYearHydrationCheckPaycheckPaceDeductionsK1WarningsAndMandate verifies:
//   - Attested DeductionsAndCredits hydration WITHOUT double-counting real-estate
//     property-tax escrow disbursements into SALT.
//   - Non-passive K-1 ordinary+guaranteed income flows into OtherOrdinaryIncome
//     (not OtherNetInvestmentIncome) while passive/§1231/§179/§199A K-1 items
//     emit PaycheckWarningTaxYearK1ComplexItemsExcluded.
//   - Net capital loss < 0 emits PaycheckWarningTaxYearNetCapitalLossPresent
//     without silently approximating capital loss / Form 8960 NII reductions.
//   - Single-snapshot co-hydration with HouseholdMandate.
//   - Fail-closed unsupported requests omit TaxYearPositionApplied.
func TestTaxYearHydrationCheckPaycheckPaceDeductionsK1WarningsAndMandate(t *testing.T) {
	ctx := t.Context()
	h, cs := newCountingHousehold(t)

	// Save active HouseholdMandate to confirm single-snapshot co-hydration.
	if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-01-01",
		Payload:     paycheckMandatePayload(500_00, []string{planning.TaxPriorityHSA, planning.TaxPriority401kMatch}),
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}

	// Save real-estate property + lender loan + $6,000.00 property-tax escrow
	// disbursement to verify escrow is NEVER double-counted into SALT.
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home-main",
			Name:                      "Main Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alex",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             typUSD(t, "600000.00"),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:            "home-mortgage",
		PropertyID:    "home-main",
		Date:          "2020-05-01",
		Principal:     typUSD(t, "400000.00"),
		OpeningEscrow: typUSDPtr(t, "8000.00"),
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	if _, err := h.RecordEscrowDisbursement(ctx, planning.EscrowDisbursement{
		ID:       "esc-ptax-2026",
		LoanID:   "home-mortgage",
		Date:     "2026-04-10",
		Category: "property-tax",
		Amount:   typUSD(t, "6000.00"),
	}); err != nil {
		t.Fatalf("RecordEscrowDisbursement: %v", err)
	}

	// Save TaxYearPosition with attested DeductionsAndCredits (SALT = $15,000.00,
	// other itemized = $30,000.00, above-the-line = $3,000.00, credits = $2,000/$500).
	posEnv, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2026-07-01",
		Payload: planning.TaxYearPosition{
			TaxYear:      2026,
			FilingStatus: planning.TaxYearFilingStatusMarriedJoint,
			Carryforwards: &planning.TaxYearCarryforwards{
				ShortTermCapitalLoss: typUSDPtr(t, "0.00"),
				LongTermCapitalLoss:  typUSDPtr(t, "0.00"),
			},
			DeductionsAndCredits: &planning.TaxYearDeductionsAndCredits{
				AboveTheLineDeductions:  typUSDPtr(t, "3000.00"),
				StateAndLocalTaxesPaid:  typUSDPtr(t, "15000.00"),
				OtherItemizedDeductions: typUSDPtr(t, "30000.00"),
				NonrefundableTaxCredits: typUSDPtr(t, "2000.00"),
				RefundableTaxCredits:    typUSDPtr(t, "500.00"),
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveTaxYearPosition: %v", err)
	}

	// Save private business K-1: non-passive ($20,000 ordinary + $5,000 guaranteed,
	// $1,200 ordinary divs of which $900 qualified -> $300 non-qual, $400 interest)
	// plus §199A QBI ($20,000) to trigger tax_year_k1_complex_items_excluded.
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2026-01-01",
		Payload:     planning.OtherAsset{ID: "pine-lp", Kind: planning.OtherAssetPrivateBusiness, Name: "Pine LP"},
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}
	k1Env, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt: "2026-06-30",
		Payload: planning.PrivateBusinessK1{
			ID:           "k1-pine-2026",
			AssetID:      "pine-lp",
			TaxYear:      2026,
			EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
			Status:       planning.PrivateBusinessK1StatusFinal,
			ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			Items: planning.PrivateBusinessK1Items{
				OrdinaryBusinessIncome: typUSD(t, "20000.00"),
				GuaranteedPayments:     typUSD(t, "5000.00"),
				InterestIncome:         typUSD(t, "400.00"),
				OrdinaryDividends:      typUSD(t, "1200.00"),
				QualifiedDividends:     typUSD(t, "900.00"),
				QBISection199AIncome:   typUSDPtr(t, "20000.00"),
			},
		},
	})
	if err != nil {
		t.Fatalf("SavePrivateBusinessK1: %v", err)
	}

	req := workedCase4BasePaycheckRequest()
	req.UseTaxYearPosition = true
	req.AsOf = "2026-07-01"

	cs.views.Store(0)
	res, err := h.CheckPaycheckPace(ctx, req)
	if err != nil {
		t.Fatalf("h.CheckPaycheckPace(deductions+K1+mandate): %v", err)
	}
	if gotViews := cs.views.Load(); gotViews != 1 {
		t.Fatalf("expected single h.db.View snapshot for mandate + tax-year co-hydration, got %d", gotViews)
	}
	if res.MandateApplied == nil || res.TaxYearPositionApplied == nil {
		t.Fatalf("expected both MandateApplied and TaxYearPositionApplied, got mandate=%+v taxYear=%+v",
			res.MandateApplied, res.TaxYearPositionApplied)
	}

	// Verify exact parity with manual stateless request where SALT=$15,000.00
	// (NOT $21,000.00 with escrow!), OtherOrdinaryIncome=$25,700.00
	// ($20k ord + $5k guaranteed + $400 int + $300 non-qual div),
	// LongTermCapitalGains=$900.00 (qualified div), OtherNetInvestmentIncome=$700.00
	// ($400 int + $300 non-qual div; total NII = $1,600.00 -> $60.80 NIIT!).
	manual := workedCase4BasePaycheckRequest()
	mat := typUSD(t, "500.00")
	manual.AlertMaterialityUSD = &mat
	manual.TaxPriorityOrder = []string{planning.TaxPriorityHSA, planning.TaxPriority401kMatch}
	manual.AboveTheLineDeductions = typUSD(t, "3000.00")
	manual.StateAndLocalTaxesPaid = typUSD(t, "15000.00")
	manual.OtherItemizedDeductions = typUSD(t, "30000.00")
	manual.NonrefundableTaxCredits = typUSD(t, "2000.00")
	manual.RefundableTaxCredits = typUSD(t, "500.00")
	manual.LongTermCapitalGains = typUSD(t, "900.00")
	manual.OtherOrdinaryIncome = typUSD(t, "25700.00")
	manual.OtherNetInvestmentIncome = typUSD(t, "700.00")

	manualRes, err := planning.CheckPaycheckPace(ctx, manual)
	if err != nil {
		t.Fatalf("manual CheckPaycheckPace: %v", err)
	}
	if res.FederalTax.TotalDeductionApplied != manualRes.FederalTax.TotalDeductionApplied {
		t.Fatalf("totalDeductionApplied = %s, want %s (escrow must not double-count into SALT)",
			res.FederalTax.TotalDeductionApplied, manualRes.FederalTax.TotalDeductionApplied)
	}
	if res.FederalTax.NIITTax != typUSD(t, "60.80") {
		t.Fatalf("niitTax = %s, want $60.80 (3.8%% of $1,600.00 NII; non-passive K-1 ordinary excluded from NII)",
			res.FederalTax.NIITTax)
	}
	if res.FederalTax.ProjectedTotalFederalTax != manualRes.FederalTax.ProjectedTotalFederalTax {
		t.Fatalf("projectedTotalFederalTax = %s, want %s",
			res.FederalTax.ProjectedTotalFederalTax, manualRes.FederalTax.ProjectedTotalFederalTax)
	}

	foundComplexWarn := false
	for _, w := range res.Warnings {
		if w.Code == planning.PaycheckWarningTaxYearK1ComplexItemsExcluded {
			foundComplexWarn = true
		}
	}
	if !foundComplexWarn {
		t.Fatalf("expected %s warning, got %+v", planning.PaycheckWarningTaxYearK1ComplexItemsExcluded, res.Warnings)
	}

	// Now introduce a net capital loss (-$8,000.00 ST on K-1) -> emits
	// tax_year_net_capital_loss_present and does NOT hydrate capital gains/NII.
	k1Loss := k1Env.Payload
	k1Loss.Items.NetShortTermCapitalGain = typUSD(t, "-8000.00")
	if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt:      "2026-06-30",
		ExpectedRevision: k1Env.Revision,
		Payload:          k1Loss,
	}); err != nil {
		t.Fatalf("SavePrivateBusinessK1(loss): %v", err)
	}
	lossRes, err := h.CheckPaycheckPace(ctx, req)
	if err != nil {
		t.Fatalf("h.CheckPaycheckPace(net capital loss): %v", err)
	}
	foundCapLossWarn := false
	for _, w := range lossRes.Warnings {
		if w.Code == planning.PaycheckWarningTaxYearNetCapitalLossPresent {
			foundCapLossWarn = true
		}
	}
	if !foundCapLossWarn {
		t.Fatalf("expected %s warning, got %+v", planning.PaycheckWarningTaxYearNetCapitalLossPresent, lossRes.Warnings)
	}
	if lossRes.FederalTax.NIITTax != typUSD(t, "0.00") || lossRes.FederalTax.LTCGTaxableIncome != typUSD(t, "0.00") {
		t.Fatalf("expected investment income/capital gains unhydrated under net capital loss, got %+v", lossRes.FederalTax)
	}
	if slices.Contains(lossRes.TaxYearPositionApplied.HydratedFields, "otherNetInvestmentIncome") ||
		slices.Contains(lossRes.TaxYearPositionApplied.HydratedFields, "longTermCapitalGains") {
		t.Fatalf("expected investment fields excluded from hydratedFields on net capital loss, got %v",
			lossRes.TaxYearPositionApplied.HydratedFields)
	}
	_ = posEnv

	// Unsupported requiredTaxTreatments fails closed and omits TaxYearPositionApplied.
	unsupReq := req
	unsupReq.RequiredTaxTreatments = []string{planning.PaycheckTreatmentStateTax}
	unsupRes, err := h.CheckPaycheckPace(ctx, unsupReq)
	if err != nil {
		t.Fatalf("h.CheckPaycheckPace(unsupported): %v", err)
	}
	if unsupRes.Status != planning.PaycheckPaceStatusUnsupported || unsupRes.TaxYearPositionApplied != nil {
		t.Fatalf("expected unsupported status with nil TaxYearPositionApplied, got status=%q applied=%+v",
			unsupRes.Status, unsupRes.TaxYearPositionApplied)
	}
}

func seedWorkedCase3TLHHousehold(t *testing.T, h *planning.Household) (
	planning.VersionedEnvelope[planning.TaxYearPosition],
	planning.VersionedEnvelope[planning.PrivateBusinessK1],
) {
	t.Helper()
	ctx := t.Context()

	// Brokerage account 1 (acct-brok):
	// - Buy 100 sh VTI on 2026-02-01 @ $100.00 ($10,000), sell 2026-08-01 @ $180.00 -> +$8,000.00 ST gain.
	// - Also holds open long-term candidate loss lot: 100 sh VXUS acquired 2024-05-01, basis $15,000.00,
	//   valued at $10,000.00 on 2026-11-15 -> $5,000.00 gross unrealized LT loss.
	lotVXUS := &planning.BrokerageLot{
		ID:       "lot-vxus-loss",
		Acquired: "2024-05-01",
		Shares:   100,
	}
	lotVXUS.SetQuantity(planning.WholeShares(100))

	acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-brok",
			Name:        "Joint Brokerage",
			Owners:      []string{"Alice"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-01-15",
			Balance:     planning.KnownBalance(typUSD(t, "30000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: typUSD(t, "15000.00")},
				{Name: "VXUS", Symbol: "VXUS", AssetClass: "us_equity", Value: typUSD(t, "15000.00"), CostBasis: typUSDPtr(t, "15000.00"), Lot: lotVXUS},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-brok): %v", err)
	}
	buyST := planning.BrokerageTrade{ID: "lot-st-vti", Date: "2026-02-01", Side: "buy", Symbol: "VTI", Price: typUSD(t, "100.00")}
	buyST.SetQuantity(planning.WholeShares(100))
	acct, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{Account: acct.Account.ID, Revision: acct.Revision, Trade: buyST})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(buy ST): %v", err)
	}
	sellST := planning.BrokerageTrade{ID: "sell-st-vti", Date: "2026-08-01", Side: "sell", Symbol: "VTI", LotID: "lot-st-vti", Price: typUSD(t, "180.00")}
	sellST.SetQuantity(planning.WholeShares(100))
	acct, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{Account: acct.Account.ID, Revision: acct.Revision, Trade: sellST})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(sell ST): %v", err)
	}
	// Refresh statement asOf=2026-11-15 for complete TLH screening valuation.
	// Cash after buy ($10k) and sell ($18k) = $23,000.00; VXUS @ $100 = $10,000.00; total = $33,000.00.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Revision: acct.Revision,
		Account: planning.InvestmentAccount{
			ID:          "acct-brok",
			Name:        "Joint Brokerage",
			Owners:      []string{"Alice"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-11-15",
			Balance:     planning.KnownBalance(typUSD(t, "33000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: typUSD(t, "23000.00")},
				{Name: "VXUS", Symbol: "VXUS", AssetClass: "us_equity", Value: typUSD(t, "10000.00"), CostBasis: typUSDPtr(t, "15000.00"), Lot: lotVXUS},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-brok 2026-11-15): %v", err)
	}

	// Brokerage account 2 (acct-inh):
	// - Inherited lot acquired 2026-09-01 (< 1yr, IRC §1223(9) -> LT!):
	//   100 sh VOO basis $20,000.00 sold 2026-10-15 @ $320.00 -> +$12,000.00 LT gain.
	lotInh := &planning.BrokerageLot{
		ID:              "lot-inh-voo",
		Acquired:        "2026-09-01",
		AcquisitionType: planning.BrokerageInherited,
		Shares:          100,
	}
	lotInh.SetQuantity(planning.WholeShares(100))

	inhAcct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-inh",
			Name:        "Inherited Brokerage",
			Owners:      []string{"Alice"},
			Institution: "Fidelity",
			Kind:        "brokerage",
			AsOf:        "2026-09-01",
			Balance:     planning.KnownBalance(typUSD(t, "20000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: typUSD(t, "0.00")},
				{Name: "VOO", Symbol: "VOO", AssetClass: "us_equity", Value: typUSD(t, "20000.00"), CostBasis: typUSDPtr(t, "20000.00"), Lot: lotInh},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-inh): %v", err)
	}
	sellInh := planning.BrokerageTrade{ID: "sell-inh-voo", Date: "2026-10-15", Side: "sell", Symbol: "VOO", LotID: "lot-inh-voo", Price: typUSD(t, "320.00")}
	sellInh.SetQuantity(planning.WholeShares(100))
	inhAcct, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{Account: inhAcct.Account.ID, Revision: inhAcct.Revision, Trade: sellInh})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(sell inherited LT): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Revision: inhAcct.Revision,
		Account: planning.InvestmentAccount{
			ID:          "acct-inh",
			Name:        "Inherited Brokerage",
			Owners:      []string{"Alice"},
			Institution: "Fidelity",
			Kind:        "brokerage",
			AsOf:        "2026-11-15",
			Balance:     planning.KnownBalance(typUSD(t, "32000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: typUSD(t, "32000.00")},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-inh 2026-11-15): %v", err)
	}

	// Same-day quote on 2026-11-15 for open VXUS lot ($100.00/sh -> $5,000.00 unrealized loss).
	vxusPrice, err := planning.ParseUnitPrice("100.00")
	if err != nil {
		t.Fatalf("ParseUnitPrice: %v", err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{
			Symbol: "VXUS",
			Price:  vxusPrice,
			AsOf:   time.Date(2026, 11, 15, 21, 0, 0, 0, time.UTC),
			Source: "synthetic",
		},
	}); err != nil {
		t.Fatalf("SaveQuotes(VXUS): %v", err)
	}

	// Private business asset + final K-1: -$2,000.00 ST, +$5,000.00 LT.
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2026-01-01",
		Payload:     planning.OtherAsset{ID: "oak-fund-lp", Kind: planning.OtherAssetPrivateBusiness, Name: "Oak Fund LP"},
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}
	k1Env, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt: "2026-11-10",
		Payload: planning.PrivateBusinessK1{
			ID:           "k1-oak-2026",
			AssetID:      "oak-fund-lp",
			TaxYear:      2026,
			EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
			Status:       planning.PrivateBusinessK1StatusFinal,
			ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			Items: planning.PrivateBusinessK1Items{
				NetShortTermCapitalGain: typUSD(t, "-2000.00"),
				NetLongTermCapitalGain:  typUSD(t, "5000.00"),
			},
		},
	})
	if err != nil {
		t.Fatalf("SavePrivateBusinessK1: %v", err)
	}

	// Persisted TaxYearPosition with ST $3,500.00 and LT $1,000.00 carryforwards.
	posEnv, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2026-11-15",
		Payload: planning.TaxYearPosition{
			TaxYear:      2026,
			FilingStatus: planning.TaxYearFilingStatusMarriedJoint,
			PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
				ReturnFiled: true,
				AGI:         typUSD(t, "200000.00"),
				TotalTax:    typUSD(t, "32000.00"),
			},
			EstimatedCurrentYearFederalTax: typUSDPtr(t, "36000.00"),
			Carryforwards: &planning.TaxYearCarryforwards{
				ShortTermCapitalLoss: typUSDPtr(t, "3500.00"),
				LongTermCapitalLoss:  typUSDPtr(t, "1000.00"),
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveTaxYearPosition: %v", err)
	}
	return posEnv, k1Env
}

// TestTaxYearHydrationEvaluateTaxLossHarvestingWorkedCase3 verifies Worked Case 3
// from #942 / #990:
//   - Base case: hydrated realized ST (+$6,000) / LT (+$17,000) and prior ST ($3,500) /
//     LT ($1,000) carryforwards yield Baseline.TaxableShortTermGain=$2,500.00 and
//     Baseline.TaxableLongTermGain=$16,000.00, matching explicit manual inputs to the
//     exact cent in a single h.db.View snapshot.
//   - Adjacent net ST loss control (K-1 ST=-$10,000.00 -> combined ST=-$2,000.00):
//     hydrates realizedShortTermLosses=$2,000.00 + priorShortTermLossCarryforward=$3,500.00
//     yielding Baseline.TaxableShortTermGain=$0.00 and Baseline.TaxableLongTermGain=$10,500.00.
//   - Explicit override precedence, byte-identical useTaxYearPosition=false default,
//     stateless rejection, and negative validation controls.
func TestTaxYearHydrationEvaluateTaxLossHarvestingWorkedCase3(t *testing.T) {
	ctx := t.Context()
	h, cs := newCountingHousehold(t)
	posEnv, k1Env := seedWorkedCase3TLHHousehold(t, h)

	// 1. Base Worked Case 3 with useTaxYearPosition=true (single snapshot).
	cs.views.Store(0)
	hydratedRes, err := h.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:            2026,
		FilingStatus:       "married_joint",
		OrdinaryIncome:     typUSD(t, "260000.00"),
		AsOf:               "2026-11-15",
		UseTaxYearPosition: true,
	})
	if err != nil {
		t.Fatalf("h.EvaluateTaxLossHarvesting(Worked Case 3): %v", err)
	}
	if gotViews := cs.views.Load(); gotViews != 1 {
		t.Fatalf("expected single h.db.View snapshot for TLH screening + hydration, got %d", gotViews)
	}
	if hydratedRes.Status != "complete" || hydratedRes.Baseline == nil || hydratedRes.WithHarvest == nil {
		t.Fatalf("expected complete TLH result, got %+v", hydratedRes)
	}
	if hydratedRes.Baseline.TaxableShortTermGain != typUSD(t, "2500.00") ||
		hydratedRes.Baseline.TaxableLongTermGain != typUSD(t, "16000.00") {
		t.Fatalf("Worked Case 3 baseline = ST:%s LT:%s, want $2,500.00 / $16,000.00",
			hydratedRes.Baseline.TaxableShortTermGain, hydratedRes.Baseline.TaxableLongTermGain)
	}
	// With $5,000.00 harvested LT loss: WithHarvest LT drops $16,000.00 -> $11,000.00, ST stays $2,500.00.
	if hydratedRes.WithHarvest.TaxableShortTermGain != typUSD(t, "2500.00") ||
		hydratedRes.WithHarvest.TaxableLongTermGain != typUSD(t, "11000.00") {
		t.Fatalf("Worked Case 3 withHarvest = ST:%s LT:%s, want $2,500.00 / $11,000.00",
			hydratedRes.WithHarvest.TaxableShortTermGain, hydratedRes.WithHarvest.TaxableLongTermGain)
	}

	wantBaseFields := []string{
		"priorLongTermLossCarryforward",
		"priorShortTermLossCarryforward",
		"realizedLongTermGains",
		"realizedShortTermGains",
	}
	if hydratedRes.TaxYearPositionApplied == nil ||
		hydratedRes.TaxYearPositionApplied.TaxYear != 2026 ||
		hydratedRes.TaxYearPositionApplied.AsOf != "2026-11-15" ||
		hydratedRes.TaxYearPositionApplied.Revision != posEnv.Revision ||
		hydratedRes.TaxYearPositionApplied.Completeness != planning.TaxYearCompletenessComplete ||
		!slices.Equal(hydratedRes.TaxYearPositionApplied.HydratedFields, wantBaseFields) {
		t.Fatalf("unexpected TLH TaxYearPositionApplied: %+v", hydratedRes.TaxYearPositionApplied)
	}

	// Exact-cent parity against explicit manual inputs (useTaxYearPosition=false).
	manualRes, err := h.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:                        2026,
		FilingStatus:                   "married_joint",
		OrdinaryIncome:                 typUSD(t, "260000.00"),
		RealizedShortTermGains:         typUSD(t, "6000.00"),
		RealizedLongTermGains:          typUSD(t, "17000.00"),
		PriorShortTermLossCarryforward: typUSD(t, "3500.00"),
		PriorLongTermLossCarryforward:  typUSD(t, "1000.00"),
		AsOf:                           "2026-11-15",
	})
	if err != nil {
		t.Fatalf("h.EvaluateTaxLossHarvesting(manual): %v", err)
	}
	if manualRes.TaxYearPositionApplied != nil {
		t.Fatalf("expected nil TaxYearPositionApplied when useTaxYearPosition=false, got %+v", manualRes.TaxYearPositionApplied)
	}
	hydratedStripped := hydratedRes
	hydratedStripped.TaxYearPositionApplied = nil
	if !bytes.Equal(mustMarshalJSON(t, manualRes), mustMarshalJSON(t, hydratedStripped)) {
		t.Fatalf("Worked Case 3 hydrated result diverged from manual inputs:\nmanual  : %s\nhydrated: %s",
			mustMarshalJSON(t, manualRes), mustMarshalJSON(t, hydratedStripped))
	}

	// 2. Explicit caller override: realizedLongTermGains=$25,000.00 wins over hydrated $17,000.00.
	overrideRes, err := h.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:               2026,
		FilingStatus:          "married_joint",
		OrdinaryIncome:        typUSD(t, "260000.00"),
		RealizedLongTermGains: typUSD(t, "25000.00"),
		AsOf:                  "2026-11-15",
		UseTaxYearPosition:    true,
	})
	if err != nil {
		t.Fatalf("h.EvaluateTaxLossHarvesting(override): %v", err)
	}
	if overrideRes.Baseline.TaxableLongTermGain != typUSD(t, "24000.00") {
		t.Fatalf("override Baseline.TaxableLongTermGain = %s, want $24,000.00 ($25,000 - $1,000 LT CF)",
			overrideRes.Baseline.TaxableLongTermGain)
	}
	if slices.Contains(overrideRes.TaxYearPositionApplied.HydratedFields, "realizedLongTermGains") {
		t.Fatalf("expected realizedLongTermGains omitted from hydratedFields on override, got %v",
			overrideRes.TaxYearPositionApplied.HydratedFields)
	}

	// 3. Adjacent Net ST Loss Control: K-1 ST = -$10,000.00 -> combined ST = -$2,000.00 ->
	// hydrates realizedShortTermLosses=$2,000.00 + priorShortTermLossCarryforward=$3,500.00 ->
	// Baseline.TaxableShortTermGain=$0.00, Baseline.TaxableLongTermGain=$10,500.00.
	k1Adj := k1Env.Payload
	k1Adj.Items.NetShortTermCapitalGain = typUSD(t, "-10000.00")
	if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt:      "2026-11-10",
		ExpectedRevision: k1Env.Revision,
		Payload:          k1Adj,
	}); err != nil {
		t.Fatalf("SavePrivateBusinessK1(adjacent ST loss): %v", err)
	}

	adjHydratedRes, err := h.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:            2026,
		FilingStatus:       "married_joint",
		OrdinaryIncome:     typUSD(t, "260000.00"),
		AsOf:               "2026-11-15",
		UseTaxYearPosition: true,
	})
	if err != nil {
		t.Fatalf("h.EvaluateTaxLossHarvesting(adjacent ST loss): %v", err)
	}
	if adjHydratedRes.Baseline.TaxableShortTermGain != typUSD(t, "0.00") ||
		adjHydratedRes.Baseline.TaxableLongTermGain != typUSD(t, "10500.00") {
		t.Fatalf("adjacent ST loss baseline = ST:%s LT:%s, want $0.00 / $10,500.00",
			adjHydratedRes.Baseline.TaxableShortTermGain, adjHydratedRes.Baseline.TaxableLongTermGain)
	}
	wantAdjFields := []string{
		"priorLongTermLossCarryforward",
		"priorShortTermLossCarryforward",
		"realizedLongTermGains",
		"realizedShortTermLosses",
	}
	if adjHydratedRes.TaxYearPositionApplied == nil ||
		!slices.Equal(adjHydratedRes.TaxYearPositionApplied.HydratedFields, wantAdjFields) {
		t.Fatalf("adjacent ST loss hydratedFields = %+v, want %v", adjHydratedRes.TaxYearPositionApplied, wantAdjFields)
	}

	adjManualRes, err := h.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:                        2026,
		FilingStatus:                   "married_joint",
		OrdinaryIncome:                 typUSD(t, "260000.00"),
		RealizedShortTermLosses:        typUSD(t, "2000.00"),
		RealizedLongTermGains:          typUSD(t, "17000.00"),
		PriorShortTermLossCarryforward: typUSD(t, "3500.00"),
		PriorLongTermLossCarryforward:  typUSD(t, "1000.00"),
		AsOf:                           "2026-11-15",
	})
	if err != nil {
		t.Fatalf("h.EvaluateTaxLossHarvesting(adjacent manual): %v", err)
	}
	adjStripped := adjHydratedRes
	adjStripped.TaxYearPositionApplied = nil
	if !bytes.Equal(mustMarshalJSON(t, adjManualRes), mustMarshalJSON(t, adjStripped)) {
		t.Fatalf("adjacent ST loss hydrated diverged from manual:\nmanual  : %s\nhydrated: %s",
			mustMarshalJSON(t, adjManualRes), mustMarshalJSON(t, adjStripped))
	}

	// 4. Default useTaxYearPosition=false ignores TaxYearPosition completely (0 gains/losses).
	defaultNoHydrate, err := h.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:        2026,
		FilingStatus:   "married_joint",
		OrdinaryIncome: typUSD(t, "260000.00"),
		AsOf:           "2026-11-15",
	})
	if err != nil {
		t.Fatalf("h.EvaluateTaxLossHarvesting(default no hydrate): %v", err)
	}
	if defaultNoHydrate.TaxYearPositionApplied != nil ||
		defaultNoHydrate.Baseline.TaxableShortTermGain != typUSD(t, "0.00") ||
		defaultNoHydrate.Baseline.TaxableLongTermGain != typUSD(t, "0.00") {
		t.Fatalf("expected unhydrated baseline=$0/$0 and nil TaxYearPositionApplied, got %+v", defaultNoHydrate)
	}

	// 5. Negative controls: stateless rejection, missing asOf, negative losses, unsupported fail-closed.
	if _, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:            2026,
		FilingStatus:       "married_joint",
		OrdinaryIncome:     typUSD(t, "200000.00"),
		AsOf:               "2026-11-15",
		UseTaxYearPosition: true,
	}); err == nil {
		t.Fatal("expected stateless EvaluateTaxLossHarvesting to reject useTaxYearPosition=true")
	} else if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/useTaxYearPosition" {
		t.Fatalf("expected /useTaxYearPosition pointer error, got %v (ptr=%q ok=%v)", err, ptr, ok)
	}

	if _, err := h.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:            2026,
		FilingStatus:       "married_joint",
		OrdinaryIncome:     typUSD(t, "200000.00"),
		UseTaxYearPosition: true,
	}); err == nil {
		t.Fatal("expected missing asOf error when useTaxYearPosition=true")
	} else if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/asOf" {
		t.Fatalf("expected /asOf pointer error, got %v (ptr=%q ok=%v)", err, ptr, ok)
	}

	if _, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:                 2026,
		FilingStatus:            "single",
		OrdinaryIncome:          typUSD(t, "100000.00"),
		RealizedShortTermLosses: typUSD(t, "-1.00"),
	}); err == nil {
		t.Fatal("expected negative realizedShortTermLosses error")
	} else if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/realizedShortTermLosses" {
		t.Fatalf("expected /realizedShortTermLosses pointer error, got %v (ptr=%q ok=%v)", err, ptr, ok)
	}

	if _, err := planning.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:                2026,
		FilingStatus:           "single",
		OrdinaryIncome:         typUSD(t, "100000.00"),
		RealizedLongTermLosses: typUSD(t, "-1.00"),
	}); err == nil {
		t.Fatal("expected negative realizedLongTermLosses error")
	} else if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/realizedLongTermLosses" {
		t.Fatalf("expected /realizedLongTermLosses pointer error, got %v (ptr=%q ok=%v)", err, ptr, ok)
	}

	unsupRes, err := h.EvaluateTaxLossHarvesting(ctx, planning.EvaluateTaxLossHarvestingRequest{
		TaxYear:               2026,
		FilingStatus:          "married_joint",
		OrdinaryIncome:        typUSD(t, "200000.00"),
		AsOf:                  "2026-11-15",
		UseTaxYearPosition:    true,
		RequiredTaxTreatments: []string{"state_tax"},
	})
	if err != nil {
		t.Fatalf("h.EvaluateTaxLossHarvesting(unsupported): %v", err)
	}
	if unsupRes.Status != "unsupported" || unsupRes.TaxYearPositionApplied != nil {
		t.Fatalf("expected unsupported status with nil TaxYearPositionApplied, got status=%q applied=%+v",
			unsupRes.Status, unsupRes.TaxYearPositionApplied)
	}
}
