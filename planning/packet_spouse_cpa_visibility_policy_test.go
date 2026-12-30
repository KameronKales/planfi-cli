package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
)

func TestSpouseCPAVisibilityPolicyRequestValidation(t *testing.T) {
	spouseCases := []struct {
		name    string
		raw     string
		wantPtr string
	}{
		{
			name:    "simultaneous viewScope and visibilityPolicy",
			raw:     `{"asOf":"2026-06-15","viewScope":"spouse","visibilityPolicy":{"schemaVersion":1,"baseScope":"spouse"}}`,
			wantPtr: "/visibilityPolicy",
		},
		{
			name:    "invalid visibilityPolicy schemaVersion",
			raw:     `{"asOf":"2026-06-15","visibilityPolicy":{"schemaVersion":99,"baseScope":"spouse"}}`,
			wantPtr: "/visibilityPolicy/schemaVersion",
		},
		{
			name:    "unknown visibilityPolicy domain",
			raw:     `{"asOf":"2026-06-15","visibilityPolicy":{"schemaVersion":1,"baseScope":"spouse","denyDomains":["nonexistent-domain"]}}`,
			wantPtr: "/visibilityPolicy/denyDomains/0",
		},
		{
			name:    "asOf outside effectiveRange",
			raw:     `{"asOf":"2026-07-01","visibilityPolicy":{"schemaVersion":1,"baseScope":"spouse","effectiveRange":{"from":"2026-06-01","until":"2026-06-30"}}}`,
			wantPtr: "/asOf",
		},
	}

	for _, tc := range spouseCases {
		t.Run("spouse/"+tc.name, func(t *testing.T) {
			var req SpousePacketRequest
			err := json.Unmarshal([]byte(tc.raw), &req)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.raw)
			}
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if ptr, ok := InputPointer(err); !ok || ptr != tc.wantPtr {
				t.Fatalf("pointer = (%q, %v), want (%q, true); err=%v", ptr, ok, tc.wantPtr, err)
			}
		})
	}

	cpaCases := []struct {
		name    string
		raw     string
		wantPtr string
	}{
		{
			name:    "simultaneous viewScope and visibilityPolicy",
			raw:     `{"asOf":"2026-12-31","taxYear":2026,"viewScope":"cpa","visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa"}}`,
			wantPtr: "/visibilityPolicy",
		},
		{
			name:    "taxYear outside visibilityPolicy taxYears",
			raw:     `{"asOf":"2026-12-31","taxYear":2025,"visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa","taxYears":[2026]}}`,
			wantPtr: "/taxYear",
		},
		{
			name:    "default effective taxYear outside visibilityPolicy taxYears",
			raw:     `{"asOf":"2025-12-31","visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa","taxYears":[2026]}}`,
			wantPtr: "/taxYear",
		},
		{
			name:    "asOf outside effectiveRange",
			raw:     `{"asOf":"2026-12-31","taxYear":2026,"visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa","effectiveRange":{"from":"2026-01-01","until":"2026-06-30"}}}`,
			wantPtr: "/asOf",
		},
		{
			name:    "invalid visibilityPolicy taxYears empty",
			raw:     `{"asOf":"2026-12-31","taxYear":2026,"visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa","taxYears":[]}}`,
			wantPtr: "/visibilityPolicy/taxYears",
		},
	}

	for _, tc := range cpaCases {
		t.Run("cpa/"+tc.name, func(t *testing.T) {
			var req CPAPacketRequest
			err := json.Unmarshal([]byte(tc.raw), &req)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.raw)
			}
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if ptr, ok := InputPointer(err); !ok || ptr != tc.wantPtr {
				t.Fatalf("pointer = (%q, %v), want (%q, true); err=%v", ptr, ok, tc.wantPtr, err)
			}
		})
	}

	// Direct Go API calls must also reject simultaneous viewScope + visibilityPolicy.
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	ctx := context.Background()

	if _, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:             "2026-06-15",
		ViewScope:        ViewScopeSpouse,
		VisibilityPolicy: &VisibilityPolicy{SchemaVersion: 1, BaseScope: ViewScopeSpouse},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("BuildSpousePacket simultaneous viewScope+visibilityPolicy err = %v, want ErrInvalidInput", err)
	} else if ptr, ok := InputPointer(err); !ok || ptr != "/visibilityPolicy" {
		t.Fatalf("BuildSpousePacket pointer = (%q, %v), want /visibilityPolicy", ptr, ok)
	}

	if _, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:             "2026-12-31",
		TaxYear:          2026,
		ViewScope:        ViewScopeCPA,
		VisibilityPolicy: &VisibilityPolicy{SchemaVersion: 1, BaseScope: ViewScopeCPA},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("BuildCPAPacket simultaneous viewScope+visibilityPolicy err = %v, want ErrInvalidInput", err)
	} else if ptr, ok := InputPointer(err); !ok || ptr != "/visibilityPolicy" {
		t.Fatalf("BuildCPAPacket pointer = (%q, %v), want /visibilityPolicy", ptr, ok)
	}
}

func seedCaseF1Household(t *testing.T, trustBalance Balance, includeHidden bool) *Household {
	t.Helper()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	ctx := context.Background()

	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2024-01-01",
		Payload:     HouseholdEntity{ID: "rivera-trust", Kind: HouseholdEntityTrust, DisplayName: "Rivera Family Trust"},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(rivera-trust): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "acct-trust-1",
			Name:        "Rivera Trust Taxable",
			Owners:      []string{"Rivera Family Trust"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     trustBalance,
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-trust-1): %v", err)
	}

	if !includeHidden {
		return h
	}

	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2024-01-01",
		Payload:     HouseholdEntity{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(alex): %v", err)
	}
	// Hidden Traditional IRA: $412,500.63 (41,250,063 cents)
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "acct-ira-alex",
			Name:        "Alex Traditional IRA",
			Owners:      []string{"Alex Rivera"},
			Institution: "Fidelity",
			Kind:        "traditional-ira",
			AsOf:        "2026-06-15",
			Balance:     KnownBalance(USDFromCents(41_250_063)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-ira-alex): %v", err)
	}
	// Hidden mortgage: $300,000.25 (30,000,025 cents), linked from property:home
	if _, err := h.SaveLenderLoan(ctx, LenderLoan{
		ID:        "mortgage-1",
		Date:      "2020-05-01",
		Principal: USDFromCents(30_000_025),
	}); err != nil {
		t.Fatalf("SaveLenderLoan(mortgage-1): %v", err)
	}
	// Hidden primary residence property:home
	if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
		Property: RealEstateProperty{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alex Rivera",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             USDFromCents(45_000_000),
			LenderLoanID:              "mortgage-1",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty(home): %v", err)
	}

	return h
}

func TestSpouseCPAVisibilityPolicyCaseF1ExactCentAntiInference(t *testing.T) {
	ctx := context.Background()
	h := seedCaseF1Household(t, KnownBalance(USDFromCents(25_000_037)), true)
	marketVals := map[string]USD{"home": USDFromCents(60_000_000)}

	// 1. Baseline full view: exact independent derivation.
	// KnownAssets = $250,000.37 + $412,500.63 + $600,000.00 = $1,262,501.00 (126,250,100 cents)
	// KnownLiabilities = $300,000.25 (30,000,025 cents)
	// KnownNetWorth = NetWorth = $962,500.75 (96,250,075 cents)
	fullPkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              ViewScopeFull,
		RealEstateMarketValues: marketVals,
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(full): %v", err)
	}
	if !fullPkt.BalanceSheet.Complete {
		t.Fatalf("full BalanceSheet expected complete=true, missing=%v", fullPkt.BalanceSheet.MissingValuationRefs)
	}
	if ka, ok := fullPkt.BalanceSheet.KnownAssets.Value(); !ok || ka.Cents() != 126_250_100 {
		t.Fatalf("full KnownAssets = (%s, %t), want $1,262,501.00", ka, ok)
	}
	if kl, ok := fullPkt.BalanceSheet.KnownLiabilities.Value(); !ok || kl.Cents() != 30_000_025 {
		t.Fatalf("full KnownLiabilities = (%s, %t), want $300,000.25", kl, ok)
	}
	if knw, ok := fullPkt.BalanceSheet.KnownNetWorth.Value(); !ok || knw.Cents() != 96_250_075 {
		t.Fatalf("full KnownNetWorth = (%s, %t), want $962,500.75", knw, ok)
	}
	if nw, ok := fullPkt.BalanceSheet.NetWorth.Value(); !ok || nw.Cents() != 96_250_075 {
		t.Fatalf("full NetWorth = (%s, %t), want $962,500.75", nw, ok)
	}

	// 2. Custom policy P_trust (Case F-1).
	pTrust := &VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      ViewScopeSpouse,
		AllowAssetRefs: []AssetRef{"entity:rivera-trust", "account:acct-trust-1"},
	}
	trustPkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		VisibilityPolicy:       pTrust,
		RealEstateMarketValues: marketVals,
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(P_trust): %v", err)
	}
	if err := trustPkt.ScopeMeta.Validate(); err != nil {
		t.Fatalf("ScopeMeta.Validate: %v", err)
	}
	if trustPkt.ScopeMeta.ViewScope != ViewScopeCustom {
		t.Fatalf("ScopeMeta.ViewScope = %q, want %q", trustPkt.ScopeMeta.ViewScope, ViewScopeCustom)
	}
	if !slices.Contains(trustPkt.ScopeMeta.PolicyOmittedDomains, "asset-ref-subset") {
		t.Fatalf("PolicyOmittedDomains = %v, want asset-ref-subset", trustPkt.ScopeMeta.PolicyOmittedDomains)
	}
	raw := assertSpousePacketRoundTrip(t, "case-f1-P_trust", trustPkt)
	payload := string(raw)

	// Visible item is strictly account:acct-trust-1 at exact $250,000.37.
	if len(trustPkt.BalanceSheet.Items) != 1 {
		t.Fatalf("visible items len = %d, want 1 (%+v)", len(trustPkt.BalanceSheet.Items), trustPkt.BalanceSheet.Items)
	}
	item := trustPkt.BalanceSheet.Items[0]
	if item.ID != "acct-trust-1" || item.Source != "invest" {
		t.Fatalf("visible item = %+v, want invest/acct-trust-1", item)
	}
	if v, ok := item.Value.Value(); !ok || v.Cents() != 25_000_037 {
		t.Fatalf("acct-trust-1 value = (%s, %t), want $250,000.37", v, ok)
	}

	// Hidden assets, amounts, and household net worth must NEVER appear.
	for _, forbidden := range []string{
		"acct-ira-alex",
		"Alex Traditional IRA",
		"412500.63",
		"mortgage-1",
		"300000.25",
		"Primary Residence",
		"600000.00",
		"962500.75",
		"1262501.00",
	} {
		if strings.Contains(payload, forbidden) {
			t.Fatalf("Case F-1 leaked forbidden value %q in payload", forbidden)
		}
	}

	// Top-level aggregates MUST be Unknown (never $962,500.75 and never $0.00).
	if trustPkt.BalanceSheet.Complete || trustPkt.Completeness.Complete {
		t.Fatalf("P_trust BalanceSheet/Completeness must be incomplete")
	}
	if _, ok := trustPkt.BalanceSheet.KnownAssets.Value(); ok {
		t.Fatalf("P_trust KnownAssets must be Unknown, got %v", trustPkt.BalanceSheet.KnownAssets)
	}
	if _, ok := trustPkt.BalanceSheet.KnownLiabilities.Value(); ok {
		t.Fatalf("P_trust KnownLiabilities must be Unknown, got %v", trustPkt.BalanceSheet.KnownLiabilities)
	}
	if _, ok := trustPkt.BalanceSheet.KnownNetWorth.Value(); ok {
		t.Fatalf("P_trust KnownNetWorth must be Unknown, got %v", trustPkt.BalanceSheet.KnownNetWorth)
	}
	if _, ok := trustPkt.BalanceSheet.NetWorth.Value(); ok {
		t.Fatalf("P_trust NetWorth must be Unknown, got %v", trustPkt.BalanceSheet.NetWorth)
	}

	// Investments sleeve: PolicyOmitted=true, visible-only subtotal $250,000.37, Total=Unknown.
	inv := trustPkt.BalanceSheet.Investments
	if !inv.PolicyOmitted || inv.Complete || inv.AccountCount != 1 || inv.MissingCount != 0 {
		t.Fatalf("P_trust Investments sleeve = %+v, want PolicyOmitted=true, Complete=false, AccountCount=1, MissingCount=0", inv)
	}
	if kv, ok := inv.KnownTotal.Value(); !ok || kv.Cents() != 25_000_037 {
		t.Fatalf("P_trust Investments.KnownTotal = (%s, %t), want $250,000.37", kv, ok)
	}
	if _, ok := inv.Total.Value(); ok {
		t.Fatalf("P_trust Investments.Total must be Unknown, got %v", inv.Total)
	}

	// Cash, Debt, RealEstate, OtherAssets sleeves: PolicyOmitted=true with Unknown KnownTotal & Total.
	for name, sl := range map[string]SpouseBalanceSheetSleeve{
		"Cash":        trustPkt.BalanceSheet.Cash,
		"Debt":        trustPkt.BalanceSheet.Debt,
		"RealEstate":  trustPkt.BalanceSheet.RealEstate,
		"OtherAssets": trustPkt.BalanceSheet.OtherAssets,
	} {
		if !sl.PolicyOmitted || sl.Complete || sl.AccountCount != 0 {
			t.Fatalf("P_trust %s sleeve = %+v, want PolicyOmitted=true, Complete=false, AccountCount=0", name, sl)
		}
		if _, ok := sl.KnownTotal.Value(); ok {
			t.Fatalf("P_trust %s KnownTotal must be Unknown, got %v", name, sl.KnownTotal)
		}
		if _, ok := sl.Total.Value(); ok {
			t.Fatalf("P_trust %s Total must be Unknown, got %v", name, sl.Total)
		}
	}

	// Bridge and Mandate must be policy-omitted so hidden balances cannot leak.
	if trustPkt.NetWorthBridge.Available || !trustPkt.NetWorthBridge.PolicyOmitted || trustPkt.NetWorthBridge.Result != nil {
		t.Fatalf("P_trust NetWorthBridge must be policy-omitted, got %+v", trustPkt.NetWorthBridge)
	}
	if !trustPkt.Mandate.PolicyOmitted || trustPkt.Mandate.Status != SpouseMandateStatusPolicyOmitted {
		t.Fatalf("P_trust Mandate must be policy-omitted, got %+v", trustPkt.Mandate)
	}

	// 3. Adjacent boundary: observed $0.00 emits status: known, value: "0.00" (never unknown).
	hZero := seedCaseF1Household(t, KnownBalance(USDFromCents(0)), true)
	zeroPkt, err := hZero.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:             "2026-06-15",
		VisibilityPolicy: pTrust,
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(P_trust observed $0.00): %v", err)
	}
	assertSpousePacketRoundTrip(t, "case-f1-observed-zero", zeroPkt)
	if len(zeroPkt.BalanceSheet.Items) != 1 {
		t.Fatalf("observed zero visible items = %d, want 1", len(zeroPkt.BalanceSheet.Items))
	}
	valJSON, err := json.Marshal(zeroPkt.BalanceSheet.Items[0].Value)
	if err != nil {
		t.Fatalf("json.Marshal(Value): %v", err)
	}
	if string(valJSON) != `{"status":"known","value":{"currency":"USD","amount":"0.00"}}` {
		t.Fatalf("observed $0.00 item JSON = %s, want {\"status\":\"known\",\"value\":{\"currency\":\"USD\",\"amount\":\"0.00\"}}", string(valJSON))
	}
	if kv, ok := zeroPkt.BalanceSheet.Investments.KnownTotal.Value(); !ok || kv.Cents() != 0 {
		t.Fatalf("observed $0.00 Investments.KnownTotal = (%s, %t), want ($0.00, true)", kv, ok)
	}
	if _, ok := zeroPkt.BalanceSheet.NetWorth.Value(); ok {
		t.Fatalf("observed $0.00 top-level NetWorth must remain Unknown")
	}
	// Omitted property:home without market value MUST NOT appear in MissingInputs.
	if len(zeroPkt.Completeness.MissingInputs) != 0 {
		t.Fatalf("P_trust without marketValues leaked MissingInputs = %v, want []", zeroPkt.Completeness.MissingInputs)
	}

	// 4. Adjacent boundary: missing valuation on visible acct-trust-1 emits unknown
	// and appears in MissingInputs; omitted property:home NEVER appears in MissingInputs.
	hMissing := seedCaseF1Household(t, Balance{}, true)
	// Confirm full view DOES report property:home in MissingInputs when market value is omitted.
	fullMissingPkt, err := hMissing.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:      "2026-06-15",
		ViewScope: ViewScopeFull,
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(full missing): %v", err)
	}
	if !slices.Contains(fullMissingPkt.Completeness.MissingInputs, "property:home") {
		t.Fatalf("full view expected property:home in MissingInputs, got %v", fullMissingPkt.Completeness.MissingInputs)
	}

	trustMissingPkt, err := hMissing.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:             "2026-06-15",
		VisibilityPolicy: pTrust,
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(P_trust missing): %v", err)
	}
	assertSpousePacketRoundTrip(t, "case-f1-missing-valuation", trustMissingPkt)
	if len(trustMissingPkt.BalanceSheet.Items) != 1 {
		t.Fatalf("missing valuation items = %d, want 1", len(trustMissingPkt.BalanceSheet.Items))
	}
	missValJSON, _ := json.Marshal(trustMissingPkt.BalanceSheet.Items[0].Value)
	if string(missValJSON) != `{"status":"unknown"}` {
		t.Fatalf("missing valuation item JSON = %s, want {\"status\":\"unknown\"}", string(missValJSON))
	}
	if _, ok := trustMissingPkt.BalanceSheet.Investments.KnownTotal.Value(); ok {
		t.Fatalf("Investments.KnownTotal must be Unknown when only visible item is unvalued")
	}
	if !slices.Contains(trustMissingPkt.Completeness.MissingInputs, "invest:acct-trust-1") {
		t.Fatalf("P_trust MissingInputs = %v, want invest:acct-trust-1", trustMissingPkt.Completeness.MissingInputs)
	}
	if slices.Contains(trustMissingPkt.Completeness.MissingInputs, "property:home") {
		t.Fatalf("P_trust leaked omitted property:home in MissingInputs: %v", trustMissingPkt.Completeness.MissingInputs)
	}
}

func seedCaseF2Household(t *testing.T, extraHSAReceipts int, includeHidden bool) *Household {
	t.Helper()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	ctx := context.Background()

	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2024-01-01",
		Payload:     HouseholdEntity{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(alex): %v", err)
	}

	// Account A (visible under P_cpa26):
	// - 2025 LT realized gain: +$9,999.99 (proceeds $19,999.99 - basis $10,000.00)
	// - 2026 ST realized gain: +$1,234.56 (proceeds $11,234.56 - basis $10,000.00)
	// - 2026 LT realized gain: +$5,678.90 (proceeds $25,678.90 - basis $20,000.00)
	lot2025LT := &BrokerageLot{ID: "lot-a-2025-lt", Acquired: "2023-01-10", AcquisitionType: BrokeragePurchase, Shares: 100}
	lot2025LT.SetQuantity(WholeShares(100))
	lot2026LT := &BrokerageLot{ID: "lot-a-2026-lt", Acquired: "2024-01-10", AcquisitionType: BrokeragePurchase, Shares: 100}
	lot2026LT.SetQuantity(WholeShares(100))

	acctA, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "acct-taxable-a",
			Name:        "Alex Taxable A",
			Owners:      []string{"Alex Rivera"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2025-01-01",
			Balance:     KnownBalance(USDFromCents(4_500_000)),
			Holdings: []InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: USDFromCents(1_500_000)},
				{Name: "AAA", Symbol: "AAA", AssetClass: "us_equity", Value: USDFromCents(1_000_000), CostBasis: usdPtr(1_000_000), Lot: lot2025LT},
				{Name: "BBB", Symbol: "BBB", AssetClass: "us_equity", Value: USDFromCents(2_000_000), CostBasis: usdPtr(2_000_000), Lot: lot2026LT},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-taxable-a): %v", err)
	}

	// 2025 LT sell: 100 @ $200.00 - $0.01 comm = $19,999.99 proceeds, $10,000.00 basis -> +$9,999.99
	sell2025LT := BrokerageTrade{
		ID:         "sell-a-2025-lt",
		Date:       "2025-07-01",
		Side:       "sell",
		Symbol:     "AAA",
		LotID:      "lot-a-2025-lt",
		Price:      USDFromCents(20_000),
		Commission: USDFromCents(1),
	}
	sell2025LT.SetQuantity(WholeShares(100))
	acctA, err = h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{Account: acctA.Account.ID, Revision: acctA.Revision, Trade: sell2025LT})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(sell-a-2025-lt): %v", err)
	}

	// 2026-02-01 buy CCC: 100 @ $100.00 = $10,000.00 basis -> creates lot-a-2026-st
	buy2026ST := BrokerageTrade{
		ID:     "lot-a-2026-st",
		Date:   "2026-02-01",
		Side:   "buy",
		Symbol: "CCC",
		Price:  USDFromCents(10_000),
	}
	buy2026ST.SetQuantity(WholeShares(100))
	acctA, err = h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{Account: acctA.Account.ID, Revision: acctA.Revision, Trade: buy2026ST})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(lot-a-2026-st): %v", err)
	}

	// 2026 ST sell: 100 @ $112.35 - $0.44 comm = $11,234.56 proceeds, $10,000.00 basis -> +$1,234.56
	sell2026ST := BrokerageTrade{
		ID:         "sell-a-2026-st",
		Date:       "2026-06-15",
		Side:       "sell",
		Symbol:     "CCC",
		LotID:      "lot-a-2026-st",
		Price:      USDFromCents(11_235),
		Commission: USDFromCents(44),
	}
	sell2026ST.SetQuantity(WholeShares(100))
	acctA, err = h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{Account: acctA.Account.ID, Revision: acctA.Revision, Trade: sell2026ST})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(sell-a-2026-st): %v", err)
	}

	// 2026 LT sell: 100 @ $256.79 - $0.10 comm = $25,678.90 proceeds, $20,000.00 basis -> +$5,678.90
	sell2026LT := BrokerageTrade{
		ID:         "sell-a-2026-lt",
		Date:       "2026-09-15",
		Side:       "sell",
		Symbol:     "BBB",
		LotID:      "lot-a-2026-lt",
		Price:      USDFromCents(25_679),
		Commission: USDFromCents(10),
	}
	sell2026LT.SetQuantity(WholeShares(100))
	if _, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{Account: acctA.Account.ID, Revision: acctA.Revision, Trade: sell2026LT}); err != nil {
		t.Fatalf("PostBrokerageTrade(sell-a-2026-lt): %v", err)
	}

	// Documents linked to acct-taxable-a: 2026 (visible) and 2025 (excluded by taxYear).
	sha := strings.Repeat("a", 64)
	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		EffectiveAt: "2026-12-31",
		Payload: DocumentRef{
			ID:            "doc-1099-2026",
			Kind:          DocumentKind1099,
			Title:         "2026 Brokerage 1099-B",
			URI:           "file:///vault/CANARY_1099_2026_URI.pdf",
			SHA256:        sha,
			EffectiveDate: "2026-12-31",
			TaxYear:       2026,
			LinkedRefs:    []AssetRef{"account:acct-taxable-a"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(doc-1099-2026): %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		EffectiveAt: "2025-12-31",
		Payload: DocumentRef{
			ID:            "doc-1099-2025",
			Kind:          DocumentKind1099,
			Title:         "2025 Brokerage 1099-B",
			URI:           "file:///vault/CANARY_1099_2025_URI.pdf",
			SHA256:        sha,
			EffectiveDate: "2025-12-31",
			TaxYear:       2025,
			LinkedRefs:    []AssetRef{"account:acct-taxable-a"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(doc-1099-2025): %v", err)
	}

	if !includeHidden {
		return h
	}

	// Hidden account:acct-taxable-b: 2026 LT realized gain +$3,333.33 (333,333 cents)
	lotB := &BrokerageLot{ID: "lot-b-2026-lt", Acquired: "2024-02-01", AcquisitionType: BrokeragePurchase, Shares: 100}
	lotB.SetQuantity(WholeShares(100))
	acctB, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "acct-taxable-b",
			Name:        "Hidden Taxable B",
			Owners:      []string{"Alex Rivera"},
			Institution: "Schwab",
			Kind:        "brokerage",
			AsOf:        "2026-01-01",
			Balance:     KnownBalance(USDFromCents(1_000_000)),
			Holdings: []InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: USDFromCents(0)},
				{Name: "ZZZ", Symbol: "ZZZ", AssetClass: "us_equity", Value: USDFromCents(1_000_000), CostBasis: usdPtr(1_000_000), Lot: lotB},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-taxable-b): %v", err)
	}
	sellB := BrokerageTrade{
		ID:         "sell-b-2026-lt",
		Date:       "2026-08-15",
		Side:       "sell",
		Symbol:     "ZZZ",
		LotID:      "lot-b-2026-lt",
		Price:      USDFromCents(13_334),
		Commission: USDFromCents(67),
	}
	sellB.SetQuantity(WholeShares(100))
	if _, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{Account: acctB.Account.ID, Revision: acctB.Revision, Trade: sellB}); err != nil {
		t.Fatalf("PostBrokerageTrade(sell-b-2026-lt): %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		EffectiveAt: "2026-12-31",
		Payload: DocumentRef{
			ID:            "doc-1099-b-2026",
			Kind:          DocumentKind1099,
			Title:         "CANARY_HIDDEN_B_1099",
			URI:           "file:///vault/CANARY_B.pdf",
			SHA256:        sha,
			EffectiveDate: "2026-12-31",
			TaxYear:       2026,
			LinkedRefs:    []AssetRef{"account:acct-taxable-b"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(doc-1099-b-2026): %v", err)
	}

	// HSA account & receipts (excluded by denyDomains: ["hsa-receipt"]).
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "acct-hsa",
			Name:        "Family HSA",
			Owners:      []string{"Alex Rivera"},
			Institution: "Fidelity",
			Kind:        "hsa",
			OpenedOn:    "2024-01-01",
			AsOf:        "2026-01-01",
			Balance:     KnownBalance(USDFromCents(1_500_000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-hsa): %v", err)
	}
	if _, err := h.SaveHSAReceipt(ctx, SaveHSAReceiptRequest{
		Receipt: HSAReceipt{
			ID:           "hsa-2026-1",
			HSAAccountID: "acct-hsa",
			ServiceDate:  "2026-03-10",
			Provider:     "CANARY_HSA_CLINIC",
			Amount:       USDFromCents(41_275),
		},
	}); err != nil {
		t.Fatalf("SaveHSAReceipt(hsa-2026-1): %v", err)
	}
	if _, err := h.SaveHSAReceipt(ctx, SaveHSAReceiptRequest{
		Receipt: HSAReceipt{
			ID:           "hsa-2025-1",
			HSAAccountID: "acct-hsa",
			ServiceDate:  "2025-11-01",
			Provider:     "CANARY_HSA_CLINIC_2025",
			Amount:       USDFromCents(20_000),
		},
	}); err != nil {
		t.Fatalf("SaveHSAReceipt(hsa-2025-1): %v", err)
	}
	for i := 0; i < extraHSAReceipts; i++ {
		if _, err := h.SaveHSAReceipt(ctx, SaveHSAReceiptRequest{
			Receipt: HSAReceipt{
				ID:           fmt.Sprintf("hsa-extra-%02d", i),
				HSAAccountID: "acct-hsa",
				ServiceDate:  "2026-04-01",
				Provider:     fmt.Sprintf("CANARY_EXTRA_HSA_%02d", i),
				Amount:       USDFromCents(10_000 + int64(i)),
			},
		}); err != nil {
			t.Fatalf("SaveHSAReceipt(extra %d): %v", i, err)
		}
	}

	return h
}

func TestSpouseCPAVisibilityPolicyCaseF2ExactCentRollupsAndTaxYearBoundary(t *testing.T) {
	ctx := context.Background()
	h := seedCaseF2Household(t, 0, true)

	// 1. Baseline CPA preset includes both accounts (+$9,012.23 LT) and HSA receipts.
	cpaBase, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:      "2026-12-31",
		TaxYear:   2026,
		ViewScope: ViewScopeCPA,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(cpa): %v", err)
	}
	if cpaBase.RealizedLots.ShortTermNetGain.Cents() != 123_456 {
		t.Fatalf("cpa baseline ST = %s, want +$1,234.56", cpaBase.RealizedLots.ShortTermNetGain)
	}
	if cpaBase.RealizedLots.LongTermNetGain.Cents() != 901_223 {
		t.Fatalf("cpa baseline LT = %s, want +$9,012.23", cpaBase.RealizedLots.LongTermNetGain)
	}
	if len(cpaBase.HSAShoebox.Receipts) != 2 {
		t.Fatalf("cpa baseline HSA receipts = %d, want 2", len(cpaBase.HSAShoebox.Receipts))
	}

	// 2. Custom policy P_cpa26 (Case F-2).
	pCPA26 := &VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      ViewScopeCPA,
		AllowAssetRefs: []AssetRef{"entity:alex", "account:acct-taxable-a"},
		TaxYears:       []int{2026},
		DenyDomains:    []string{"hsa-receipt"},
	}
	pkt, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:             "2026-12-31",
		TaxYear:          2026,
		VisibilityPolicy: pCPA26,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(P_cpa26): %v", err)
	}
	if err := pkt.ScopeMeta.Validate(); err != nil {
		t.Fatalf("ScopeMeta.Validate: %v", err)
	}
	if pkt.ScopeMeta.ViewScope != ViewScopeCustom {
		t.Fatalf("ScopeMeta.ViewScope = %q, want %q", pkt.ScopeMeta.ViewScope, ViewScopeCustom)
	}
	for _, wantTok := range []string{"hsa-receipt", "asset-ref-subset", "tax-year-window"} {
		if !slices.Contains(pkt.ScopeMeta.PolicyOmittedDomains, wantTok) {
			t.Fatalf("PolicyOmittedDomains = %v, missing %q", pkt.ScopeMeta.PolicyOmittedDomains, wantTok)
		}
	}

	// Exact-cent realized gains strictly over acct-taxable-a in 2026.
	if pkt.RealizedLots.ShortTermNetGain.Cents() != 123_456 {
		t.Fatalf("P_cpa26 ShortTermNetGain = %s, want +$1,234.56", pkt.RealizedLots.ShortTermNetGain)
	}
	if pkt.RealizedLots.LongTermNetGain.Cents() != 567_890 {
		t.Fatalf("P_cpa26 LongTermNetGain = %s, want +$5,678.90 (excluding acct-taxable-b +$3,333.33 and 2025 +$9,999.99)", pkt.RealizedLots.LongTermNetGain)
	}
	if pkt.RealizedLots.TotalNetRealizedGain.Cents() != 691_346 {
		t.Fatalf("P_cpa26 TotalNetRealizedGain = %s, want +$6,913.46", pkt.RealizedLots.TotalNetRealizedGain)
	}
	if len(pkt.RealizedLots.Lots) != 2 {
		t.Fatalf("P_cpa26 Lots len = %d, want 2", len(pkt.RealizedLots.Lots))
	}

	// HSA section omitted.
	if len(pkt.HSAShoebox.Receipts) != 0 || pkt.HSAShoebox.TaxYearIncurred.Cents() != 0 || pkt.HSAShoebox.CumulativeUnreimbursedAsOf.Cents() != 0 {
		t.Fatalf("P_cpa26 HSAShoebox must be empty/zero, got %+v", pkt.HSAShoebox)
	}

	// Documents: strictly doc-1099-2026 with URI stripped; doc-1099-2025 and doc-1099-b-2026 omitted.
	if len(pkt.Documents) != 1 || pkt.Documents[0].ID != "doc-1099-2026" || pkt.Documents[0].URI != "" {
		t.Fatalf("P_cpa26 Documents = %+v, want [doc-1099-2026 without URI]", pkt.Documents)
	}

	raw, err := json.Marshal(pkt)
	if err != nil {
		t.Fatalf("json.Marshal(P_cpa26): %v", err)
	}
	var roundTrip CPAPacket
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatalf("json.Unmarshal(P_cpa26): %v", err)
	}
	payload := string(raw)
	for _, forbidden := range []string{
		"acct-taxable-b",
		"3333.33",
		"9012.23",
		"9999.99",
		"doc-1099-2025",
		"CANARY_HIDDEN_B_1099",
		"CANARY_1099_2026_URI",
		"CANARY_HSA_CLINIC",
		"hsa-2026-1",
	} {
		if strings.Contains(payload, forbidden) {
			t.Fatalf("Case F-2 leaked forbidden token %q", forbidden)
		}
	}

	// 3. Adjacent boundary: requesting taxYear: 2025 under P_cpa26 fails closed at /taxYear.
	_, err = h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:             "2026-12-31",
		TaxYear:          2025,
		VisibilityPolicy: pCPA26,
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("out-of-window taxYear 2025 err = %v, want ErrInvalidInput", err)
	}
	if ptr, ok := InputPointer(err); !ok || ptr != "/taxYear" {
		t.Fatalf("out-of-window taxYear 2025 pointer = (%q, %v), want /taxYear", ptr, ok)
	}

	// 4. Adjacent boundary: taxYears: [2026] with hsa-receipt allowed filters HSA
	// receipts strictly by serviceDate civil year (retains 2026, omits 2025).
	pCPA26WithHSA := &VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      ViewScopeCPA,
		AllowAssetRefs: []AssetRef{"entity:alex", "account:acct-taxable-a", "account:acct-hsa"},
		TaxYears:       []int{2026},
	}
	pktHSA, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:             "2026-12-31",
		TaxYear:          2026,
		VisibilityPolicy: pCPA26WithHSA,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(P_cpa26WithHSA): %v", err)
	}
	if len(pktHSA.HSAShoebox.Receipts) != 1 || pktHSA.HSAShoebox.Receipts[0].ID != "hsa-2026-1" {
		t.Fatalf("P_cpa26WithHSA HSAShoebox.Receipts = %+v, want only [hsa-2026-1]", pktHSA.HSAShoebox.Receipts)
	}
	if pktHSA.HSAShoebox.TaxYearIncurred.Cents() != 41_275 || pktHSA.HSAShoebox.CumulativeUnreimbursedAsOf.Cents() != 41_275 {
		t.Fatalf("P_cpa26WithHSA HSA totals = (incurred=%s, unreimb=%s), want ($412.75, $412.75)",
			pktHSA.HSAShoebox.TaxYearIncurred, pktHSA.HSAShoebox.CumulativeUnreimbursedAsOf)
	}
}

func TestSpouseCPAVisibilityPolicyABCanaryZeroExistenceOracle(t *testing.T) {
	ctx := context.Background()

	// 1. SpousePacket A/B canary DB test under P_trust.
	pTrust := &VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      ViewScopeSpouse,
		AllowAssetRefs: []AssetRef{"entity:rivera-trust", "account:acct-trust-1"},
	}
	hSpouseA := seedCaseF1Household(t, KnownBalance(USDFromCents(25_000_037)), false)
	hSpouseB := seedCaseF1Household(t, KnownBalance(USDFromCents(25_000_037)), true)
	// Add extra excluded domains to DB B: cash, bank posting, mandate, hidden decision.
	if _, err := hSpouseB.SetOpeningCash(ctx, "2026-05-01", USDFromCents(8_000_000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := hSpouseB.SaveManualPosting(ctx, ManualPostingRequest{
		ID:          "canary-fitid-trust",
		Destination: "canary-checking",
		Date:        "2026-06-10",
		Payee:       "CANARY_PAYEE",
		Amount:      USDFromCents(-12_345),
	}); err != nil {
		t.Fatalf("SaveManualPosting: %v", err)
	}

	spA, err := hSpouseA.BuildSpousePacket(ctx, SpousePacketRequest{AsOf: "2026-06-15", VisibilityPolicy: pTrust})
	if err != nil {
		t.Fatalf("BuildSpousePacket(A): %v", err)
	}
	spB, err := hSpouseB.BuildSpousePacket(ctx, SpousePacketRequest{AsOf: "2026-06-15", VisibilityPolicy: pTrust})
	if err != nil {
		t.Fatalf("BuildSpousePacket(B): %v", err)
	}
	rawSpA := assertSpousePacketRoundTrip(t, "spouse-canary-A", spA)
	rawSpB := assertSpousePacketRoundTrip(t, "spouse-canary-B", spB)
	if string(rawSpA) != string(rawSpB) {
		t.Fatalf("SpousePacket zero-existence-oracle violated between A and B:\nA=%s\nB=%s", string(rawSpA), string(rawSpB))
	}

	// 2. CPAPacket A/B canary DB test under P_cpa26 (0 vs 50+ HSA receipts + hidden account B).
	pCPA26 := &VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      ViewScopeCPA,
		AllowAssetRefs: []AssetRef{"entity:alex", "account:acct-taxable-a"},
		TaxYears:       []int{2026},
		DenyDomains:    []string{"hsa-receipt"},
	}
	hCPAA := seedCaseF2Household(t, 0, false)
	hCPAB := seedCaseF2Household(t, 50, true)

	cpaA, err := hCPAA.BuildCPAPacket(ctx, CPAPacketRequest{AsOf: "2026-12-31", TaxYear: 2026, VisibilityPolicy: pCPA26})
	if err != nil {
		t.Fatalf("BuildCPAPacket(A): %v", err)
	}
	cpaB, err := hCPAB.BuildCPAPacket(ctx, CPAPacketRequest{AsOf: "2026-12-31", TaxYear: 2026, VisibilityPolicy: pCPA26})
	if err != nil {
		t.Fatalf("BuildCPAPacket(B): %v", err)
	}
	rawCPAA, _ := json.Marshal(cpaA)
	rawCPAB, _ := json.Marshal(cpaB)
	if string(rawCPAA) != string(rawCPAB) {
		t.Fatalf("CPAPacket zero-existence-oracle violated between A (0 HSA/hidden) and B (52 HSA + hidden acct-b):\nA=%s\nB=%s", string(rawCPAA), string(rawCPAB))
	}
	if cpaA.PacketDigest != cpaB.PacketDigest {
		t.Fatalf("CPAPacket PacketDigest drifted between A and B: %q vs %q", cpaA.PacketDigest, cpaB.PacketDigest)
	}

	// 3. denyAssetRefs must NEVER echo raw denied IDs into PolicyOmittedDomains.
	pDeny := &VisibilityPolicy{
		SchemaVersion: 1,
		BaseScope:     ViewScopeCPA,
		DenyAssetRefs: []AssetRef{"account:acct-taxable-b"},
	}
	cpaDeny, err := hCPAB.BuildCPAPacket(ctx, CPAPacketRequest{AsOf: "2026-12-31", TaxYear: 2026, VisibilityPolicy: pDeny})
	if err != nil {
		t.Fatalf("BuildCPAPacket(denyAssetRefs): %v", err)
	}
	for _, tok := range cpaDeny.ScopeMeta.PolicyOmittedDomains {
		if strings.Contains(tok, "acct-taxable-b") {
			t.Fatalf("PolicyOmittedDomains echoed raw denyAssetRefs ID in %q", tok)
		}
	}
	if cpaDeny.RealizedLots.LongTermNetGain.Cents() != 567_890 {
		t.Fatalf("denyAssetRefs LongTermNetGain = %s, want +$5,678.90", cpaDeny.RealizedLots.LongTermNetGain)
	}
}

func TestSpouseCPAVisibilityPolicySixPresetBitForBitParity(t *testing.T) {
	ctx := context.Background()
	marketVals := map[string]USD{"home": USDFromCents(45_000_000)}

	// SpousePacket 6-preset bit-for-bit parity.
	hSpouse := seedFullSixScopeMatrixHousehold(t, 20_000_000, nil, true)
	for _, scope := range AllViewScopes() {
		t.Run("spouse/"+string(scope), func(t *testing.T) {
			byScope, err := hSpouse.BuildSpousePacket(ctx, SpousePacketRequest{
				AsOf:                   "2026-06-15",
				ViewScope:              scope,
				RealEstateMarketValues: marketVals,
			})
			if err != nil {
				t.Fatalf("BuildSpousePacket(viewScope=%s): %v", scope, err)
			}
			byPolicy, err := hSpouse.BuildSpousePacket(ctx, SpousePacketRequest{
				AsOf:                   "2026-06-15",
				VisibilityPolicy:       &VisibilityPolicy{SchemaVersion: 1, BaseScope: scope},
				RealEstateMarketValues: marketVals,
			})
			if err != nil {
				t.Fatalf("BuildSpousePacket(visibilityPolicy baseScope=%s): %v", scope, err)
			}
			rawScope := assertSpousePacketRoundTrip(t, "spouse-scope-"+string(scope), byScope)
			rawPolicy := assertSpousePacketRoundTrip(t, "spouse-policy-"+string(scope), byPolicy)
			if string(rawScope) != string(rawPolicy) {
				t.Fatalf("SpousePacket preset %s drifted between viewScope and visibilityPolicy:\nscope =%s\npolicy=%s", scope, string(rawScope), string(rawPolicy))
			}
			if byPolicy.ScopeMeta.ViewScope != scope || byPolicy.ScopeMeta.PolicyDigest != "" {
				t.Fatalf("SpousePacket preset %s ScopeMeta = %+v, want viewScope=%s with empty PolicyDigest", scope, byPolicy.ScopeMeta, scope)
			}
		})
	}

	// CPAPacket 6-preset bit-for-bit parity.
	hCPA := seedCaseF2Household(t, 0, true)
	for _, scope := range AllViewScopes() {
		t.Run("cpa/"+string(scope), func(t *testing.T) {
			byScope, err := hCPA.BuildCPAPacket(ctx, CPAPacketRequest{
				AsOf:      "2026-12-31",
				TaxYear:   2026,
				ViewScope: scope,
			})
			if err != nil {
				t.Fatalf("BuildCPAPacket(viewScope=%s): %v", scope, err)
			}
			byPolicy, err := hCPA.BuildCPAPacket(ctx, CPAPacketRequest{
				AsOf:             "2026-12-31",
				TaxYear:          2026,
				VisibilityPolicy: &VisibilityPolicy{SchemaVersion: 1, BaseScope: scope},
			})
			if err != nil {
				t.Fatalf("BuildCPAPacket(visibilityPolicy baseScope=%s): %v", scope, err)
			}
			rawScope, _ := json.Marshal(byScope)
			rawPolicy, _ := json.Marshal(byPolicy)
			if string(rawScope) != string(rawPolicy) {
				t.Fatalf("CPAPacket preset %s drifted between viewScope and visibilityPolicy:\nscope =%s\npolicy=%s", scope, string(rawScope), string(rawPolicy))
			}
			if byScope.PacketDigest != byPolicy.PacketDigest {
				t.Fatalf("CPAPacket preset %s PacketDigest drifted: %q vs %q", scope, byScope.PacketDigest, byPolicy.PacketDigest)
			}
			if byPolicy.ScopeMeta.ViewScope != scope || byPolicy.ScopeMeta.PolicyDigest != "" {
				t.Fatalf("CPAPacket preset %s ScopeMeta = %+v, want viewScope=%s with empty PolicyDigest", scope, byPolicy.ScopeMeta, scope)
			}
		})
	}
}

func TestSpouseCPAVisibilityPolicyFinding1CPATaxYearPositionRedaction(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}

	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2024-01-01",
		Payload:     HouseholdEntity{ID: "alice", Kind: HouseholdEntityPerson, DisplayName: "Alice Rivera"},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	val := USDFromCents(25_000_000)
	if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
		EffectiveAt: "2025-01-01",
		Payload: OtherAsset{
			ID:           "cedar-lp",
			Name:         "Cedar Partners LP",
			Kind:         OtherAssetPrivateBusiness,
			ValuationUSD: &val,
			ValuedAsOf:   "2026-01-01",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}
	sha := strings.Repeat("d", 64)
	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		EffectiveAt: "2026-04-15",
		Payload: DocumentRef{
			ID:            "doc-k1-2026",
			Kind:          DocumentKindK1,
			Title:         "2026 Cedar LP K-1",
			URI:           "file:///vault/cedar-k1-2026.pdf",
			SHA256:        sha,
			EffectiveDate: "2026-04-15",
			TaxYear:       2026,
			LinkedRefs:    []AssetRef{"other:cedar-lp"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef: %v", err)
	}
	if _, err := h.SavePrivateBusinessK1(ctx, SavePrivateBusinessK1Request{
		EffectiveAt: "2026-04-15",
		Payload: PrivateBusinessK1{
			ID:           "k1-cedar-2026",
			AssetID:      "cedar-lp",
			TaxYear:      2026,
			EntityForm:   PrivateBusinessK1EntityFormPartnership1065,
			Status:       PrivateBusinessK1StatusFinal,
			ActivityType: PrivateBusinessK1ActivityNonPassive,
			Items: PrivateBusinessK1Items{
				OrdinaryBusinessIncome: USDFromCents(4_825_050),
				Distributions:          USDFromCents(1_500_000),
			},
			DocumentRefIDs: []string{"doc-k1-2026"},
		},
	}); err != nil {
		t.Fatalf("SavePrivateBusinessK1: %v", err)
	}
	zero := USDFromCents(0)
	if _, err := h.SaveTaxYearPosition(ctx, SaveTaxYearPositionRequest{
		EffectiveAt: "2026-01-15",
		Payload: TaxYearPosition{
			TaxYear:      2026,
			FilingStatus: TaxYearFilingStatusSingle,
			Carryforwards: &TaxYearCarryforwards{
				ShortTermCapitalLoss: &zero,
				LongTermCapitalLoss:  &zero,
			},
			EstimatedTaxPayments: []EstimatedTaxPaymentRecord{
				{
					ID:           "fed-q1",
					Jurisdiction: TaxJurisdictionFederal,
					Quarter:      1,
					PaymentDate:  "2026-04-14",
					Amount:       USDFromCents(500_000),
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveTaxYearPosition: %v", err)
	}

	// Baseline CPA preset embeds TaxYearPosition with Cedar LP and April K-1.
	basePkt, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:      "2026-06-20",
		TaxYear:   2026,
		ViewScope: ViewScopeCPA,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(cpa): %v", err)
	}
	if basePkt.TaxYearPosition == nil || len(basePkt.TaxYearPosition.PrivateBusinesses.Assets) != 1 {
		t.Fatalf("expected baseline CPA TaxYearPosition with Cedar LP, got %+v", basePkt.TaxYearPosition)
	}

	// Deny private_business kind + June 1 effectiveRange start: Cedar LP and April K-1
	// must be absent from both main sections and embedded TaxYearPosition.
	restrictedPkt, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:    "2026-06-20",
		TaxYear: 2026,
		VisibilityPolicy: &VisibilityPolicy{
			SchemaVersion:       1,
			BaseScope:           ViewScopeCPA,
			DenyOtherAssetKinds: []OtherAssetKind{OtherAssetPrivateBusiness},
			EffectiveRange:      &VisibilityEffectiveRange{From: "2026-06-01"},
		},
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(restricted): %v", err)
	}
	if restrictedPkt.TaxYearPosition != nil {
		t.Fatalf("expected omitted TaxYearPosition under denied private_business + effectiveRange, got %+v", restrictedPkt.TaxYearPosition)
	}
	if len(restrictedPkt.Documents) != 0 {
		t.Fatalf("expected April K-1 excluded from Documents under June 1 start, got %+v", restrictedPkt.Documents)
	}
	raw, err := json.Marshal(restrictedPkt)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var rt CPAPacket
	if err := json.Unmarshal(raw, &rt); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	for _, forbidden := range []string{"cedar-lp", "Cedar Partners LP", "k1-cedar-2026", "doc-k1-2026", "48250.50", "15000.00", "5000.00"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("restricted CPA packet leaked %q: %s", forbidden, string(raw))
		}
	}

	// Denying only OtherAssetPrivateBusiness also omits embedded TaxYearPosition.
	denyBizPkt, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:    "2026-06-20",
		TaxYear: 2026,
		VisibilityPolicy: &VisibilityPolicy{
			SchemaVersion:       1,
			BaseScope:           ViewScopeCPA,
			DenyOtherAssetKinds: []OtherAssetKind{OtherAssetPrivateBusiness},
		},
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(deny private_business): %v", err)
	}
	if denyBizPkt.TaxYearPosition != nil {
		t.Fatalf("expected nil TaxYearPosition when private_business is denied, got %+v", denyBizPkt.TaxYearPosition)
	}

	// Denying GraphNodeDocument filters TaxYearPosition.Documents while keeping
	// TaxYearPosition embedded when all non-document inputs remain permitted.
	denyDocNodePkt, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:    "2026-06-20",
		TaxYear: 2026,
		VisibilityPolicy: &VisibilityPolicy{
			SchemaVersion:      1,
			BaseScope:          ViewScopeCPA,
			DenyGraphNodeKinds: []GraphNodeKind{GraphNodeDocument},
		},
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(deny GraphNodeDocument): %v", err)
	}
	if denyDocNodePkt.TaxYearPosition == nil {
		t.Fatalf("expected TaxYearPosition when only GraphNodeDocument is denied")
	}
	if len(denyDocNodePkt.TaxYearPosition.Documents) != 0 || len(denyDocNodePkt.Documents) != 0 {
		t.Fatalf("GraphNodeDocument denial leaked documents: main=%+v embedded=%+v", denyDocNodePkt.Documents, denyDocNodePkt.TaxYearPosition.Documents)
	}

	// Direct defense-in-depth verification on redactTaxYearDocumentSummariesWithPolicy:
	// effectiveRange and GraphNodeDocument checks exclude April K-1 summaries.
	pJune, err := CompileVisibilityPolicy(VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      ViewScopeCPA,
		EffectiveRange: &VisibilityEffectiveRange{From: "2026-06-01"},
	})
	if err != nil {
		t.Fatalf("CompileVisibilityPolicy: %v", err)
	}
	if got := redactTaxYearDocumentSummariesWithPolicy(basePkt.TaxYearPosition.Documents, pJune, map[AssetRef]struct{}{"other:cedar-lp": {}}); len(got) != 0 {
		t.Fatalf("redactTaxYearDocumentSummariesWithPolicy(effectiveRange June 1) = %+v, want []", got)
	}
}

func TestSpouseCPAVisibilityPolicyFinding2CPARealEstateEscrowAndReceipts(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}

	if _, err := h.SaveLenderLoan(ctx, LenderLoan{
		ID:            "mort-home",
		Date:          "2020-05-01",
		Principal:     USDFromCents(40_000_000),
		OpeningEscrow: usdPtr(500_000),
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
		Property: RealEstateProperty{
			ID:                        "main-home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             USDFromCents(50_000_000),
			CapitalImprovements:       USDFromCents(4_000_000),
			LenderLoanID:              "mort-home",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	if _, err := h.RecordEscrowDisbursement(ctx, EscrowDisbursement{
		LoanID:   "mort-home",
		ID:       "esc-tax-apr",
		Date:     "2026-04-15",
		Category: "property-tax",
		Amount:   USDFromCents(325_050),
	}); err != nil {
		t.Fatalf("RecordEscrowDisbursement(apr): %v", err)
	}
	if _, err := h.RecordEscrowDisbursement(ctx, EscrowDisbursement{
		LoanID:   "mort-home",
		ID:       "esc-tax-jun",
		Date:     "2026-06-10",
		Category: "property-tax",
		Amount:   USDFromCents(111_125),
	}); err != nil {
		t.Fatalf("RecordEscrowDisbursement(jun): %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		EffectiveAt: "2025-07-10",
		Payload: DocumentRef{
			ID:            "doc-roof-2025",
			Kind:          DocumentKindCapitalImprovement,
			Title:         "2025 Roof Replacement Receipt",
			URI:           "file:///vault/roof-2025.pdf",
			SHA256:        strings.Repeat("b", 64),
			EffectiveDate: "2025-07-10",
			VerifiedAt:    "2025-07-15T00:00:00Z",
			LinkedRefs:    []AssetRef{"property:main-home"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(roof): %v", err)
	}

	// Baseline CPA preset includes both escrow payments ($4,361.75) and July 2025 receipt.
	basePkt, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:      "2026-06-15",
		TaxYear:   2026,
		ViewScope: ViewScopeCPA,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(base): %v", err)
	}
	if len(basePkt.RealEstate.Properties) != 1 {
		t.Fatalf("base properties len = %d, want 1", len(basePkt.RealEstate.Properties))
	}
	baseProp := basePkt.RealEstate.Properties[0]
	if baseProp.PropertyTaxEscrowYTD.Cents() != 436_175 || baseProp.PropertyTaxEscrowCount != 2 {
		t.Fatalf("base escrow = (%s, %d), want ($4,361.75, 2)", baseProp.PropertyTaxEscrowYTD, baseProp.PropertyTaxEscrowCount)
	}
	if !slices.Equal(baseProp.CapitalImprovementDocIDs, []string{"doc-roof-2025"}) || baseProp.BasisAuditStatus != PropertyBasisAuditDocumented {
		t.Fatalf("base receipts/status = (%v, %s), want ([doc-roof-2025], documented)", baseProp.CapitalImprovementDocIDs, baseProp.BasisAuditStatus)
	}

	// June 1 policy start excludes April 15 escrow ($3,250.50) and July 2025 roof receipt,
	// retains June 10 escrow ($1,111.25), and updates BasisAuditStatus & MissingInputs.
	junePkt, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:    "2026-06-15",
		TaxYear: 2026,
		VisibilityPolicy: &VisibilityPolicy{
			SchemaVersion:  1,
			BaseScope:      ViewScopeCPA,
			EffectiveRange: &VisibilityEffectiveRange{From: "2026-06-01"},
		},
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(june): %v", err)
	}
	juneProp := junePkt.RealEstate.Properties[0]
	if juneProp.PropertyTaxEscrowYTD.Cents() != 111_125 || juneProp.PropertyTaxEscrowCount != 1 || junePkt.RealEstate.TotalPropertyTaxEscrowYTD.Cents() != 111_125 {
		t.Fatalf("june escrow = (prop=%s/%d, total=%s), want ($1,111.25/1, $1,111.25)", juneProp.PropertyTaxEscrowYTD, juneProp.PropertyTaxEscrowCount, junePkt.RealEstate.TotalPropertyTaxEscrowYTD)
	}
	if len(juneProp.CapitalImprovementDocIDs) != 0 {
		t.Fatalf("june CapitalImprovementDocIDs = %v, want []", juneProp.CapitalImprovementDocIDs)
	}
	if juneProp.BasisAuditStatus != PropertyBasisAuditMissingReceipts {
		t.Fatalf("june BasisAuditStatus = %q, want %q", juneProp.BasisAuditStatus, PropertyBasisAuditMissingReceipts)
	}
	if !slices.Contains(junePkt.MissingInputs, "property:main-home:capital_improvement_receipts") {
		t.Fatalf("june MissingInputs = %v, want property:main-home:capital_improvement_receipts", junePkt.MissingInputs)
	}
	rawJune, _ := json.Marshal(junePkt)
	for _, forbidden := range []string{"3250.50", "doc-roof-2025"} {
		if strings.Contains(string(rawJune), forbidden) {
			t.Fatalf("june CPA packet leaked %q: %s", forbidden, string(rawJune))
		}
	}

	// Denying lender-loan domain zeroes escrow sum & count while keeping permitted receipts.
	noLoanPkt, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:    "2026-06-15",
		TaxYear: 2026,
		VisibilityPolicy: &VisibilityPolicy{
			SchemaVersion: 1,
			BaseScope:     ViewScopeCPA,
			DenyDomains:   []string{"lender-loan"},
		},
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(deny lender-loan): %v", err)
	}
	noLoanProp := noLoanPkt.RealEstate.Properties[0]
	if noLoanProp.PropertyTaxEscrowYTD.Cents() != 0 || noLoanProp.PropertyTaxEscrowCount != 0 || noLoanPkt.RealEstate.TotalPropertyTaxEscrowYTD.Cents() != 0 {
		t.Fatalf("deny lender-loan escrow = (prop=%s/%d, total=%s), want ($0.00/0, $0.00)", noLoanProp.PropertyTaxEscrowYTD, noLoanProp.PropertyTaxEscrowCount, noLoanPkt.RealEstate.TotalPropertyTaxEscrowYTD)
	}
	if !slices.Equal(noLoanProp.CapitalImprovementDocIDs, []string{"doc-roof-2025"}) || noLoanProp.BasisAuditStatus != PropertyBasisAuditDocumented {
		t.Fatalf("deny lender-loan receipts/status = (%v, %s), want ([doc-roof-2025], documented)", noLoanProp.CapitalImprovementDocIDs, noLoanProp.BasisAuditStatus)
	}
}

func TestSpouseCPAVisibilityPolicyFinding3Plan529TransferClassificationInvariant(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}

	for _, acct := range []InvestmentAccount{
		{
			ID:                "acct-529-src",
			Name:              "Child A 529",
			Owners:            []string{"Alice"},
			Beneficiary:       "Child A",
			Institution:       "Vanguard",
			Kind:              "529",
			OpenedOn:          "2018-09-01",
			AsOf:              "2026-01-01",
			Balance:           KnownBalance(USDFromCents(2_000_000)),
			ContributionBasis: usdPtr(1_500_000),
		},
		{
			ID:                "acct-529-dst",
			Name:              "Child B 529",
			Owners:            []string{"Alice"},
			Beneficiary:       "Child B",
			Institution:       "Vanguard",
			Kind:              "529",
			OpenedOn:          "2020-09-01",
			AsOf:              "2026-01-01",
			Balance:           KnownBalance(USDFromCents(3_000_000)),
			ContributionBasis: usdPtr(2_000_000),
		},
	} {
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: acct}); err != nil {
			t.Fatalf("SaveInvestmentAccount(%s): %v", acct.ID, err)
		}
	}

	// External $6,000.00 deposit into acct-529-dst.
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID:        "dep-529-ext",
		Date:      "2026-03-01",
		ToAccount: "acct-529-dst",
		Amount:    USDFromCents(600_000),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow(ext): %v", err)
	}
	// Internal $123.45 transfer between 529 accounts (NOT a new deposit).
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID:          "xfer-529-internal",
		Date:        "2026-04-01",
		FromAccount: "acct-529-src",
		ToAccount:   "acct-529-dst",
		Amount:      USDFromCents(12_345),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow(internal): %v", err)
	}

	// 1. Both 529 accounts visible: Total529Deposits == $6,000.00.
	basePkt, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:      "2026-06-15",
		TaxYear:   2026,
		ViewScope: ViewScopeCPA,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(base): %v", err)
	}
	if basePkt.TaxAdvantagedFlows.Total529Deposits.Cents() != 600_000 || len(basePkt.TaxAdvantagedFlows.Plan529Deposits) != 1 {
		t.Fatalf("base 529 deposits = (%s, %d), want ($6,000.00, 1)", basePkt.TaxAdvantagedFlows.Total529Deposits, len(basePkt.TaxAdvantagedFlows.Plan529Deposits))
	}

	// 2. Source 529 hidden via denyAssetRefs AND via allowAssetRefs: Total529Deposits MUST stay $6,000.00 (never $6,123.45).
	for name, pol := range map[string]*VisibilityPolicy{
		"deny-source": {
			SchemaVersion: 1,
			BaseScope:     ViewScopeCPA,
			DenyAssetRefs: []AssetRef{"account:acct-529-src"},
		},
		"allow-dest-only": {
			SchemaVersion:  1,
			BaseScope:      ViewScopeCPA,
			AllowAssetRefs: []AssetRef{"account:acct-529-dst"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			pkt, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
				AsOf:             "2026-06-15",
				TaxYear:          2026,
				VisibilityPolicy: pol,
			})
			if err != nil {
				t.Fatalf("BuildCPAPacket(%s): %v", name, err)
			}
			if pkt.TaxAdvantagedFlows.Total529Deposits.Cents() != 600_000 || len(pkt.TaxAdvantagedFlows.Plan529Deposits) != 1 {
				t.Fatalf("%s Total529Deposits = (%s, %d), want ($6,000.00, 1)", name, pkt.TaxAdvantagedFlows.Total529Deposits, len(pkt.TaxAdvantagedFlows.Plan529Deposits))
			}
			raw, _ := json.Marshal(pkt)
			for _, forbidden := range []string{"acct-529-src", "xfer-529-internal", "123.45", "6123.45"} {
				if strings.Contains(string(raw), forbidden) {
					t.Fatalf("%s leaked hidden 529 transfer token %q", name, forbidden)
				}
			}
		})
	}
}

func TestSpouseCPAVisibilityPolicyFinding6CPAAccountTaxBasisDenial(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}

	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:                "acct-529",
			Name:              "College 529",
			Owners:            []string{"Alice"},
			Beneficiary:       "Child A",
			Institution:       "Vanguard",
			Kind:              "529",
			OpenedOn:          "2018-09-01",
			AsOf:              "2026-06-15",
			Balance:           KnownBalance(USDFromCents(4_200_000)),
			ContributionBasis: usdPtr(3_000_000),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(529): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:                    "acct-401k",
			Name:                  "Employer 401k",
			Owners:                []string{"Alice"},
			Institution:           "Fidelity",
			Employer:              "Acme Corp",
			Kind:                  "401k",
			AsOf:                  "2026-06-15",
			Balance:               KnownBalance(USDFromCents(18_000_000)),
			DesignatedRothBalance: usdPtr(4_500_000),
			DesignatedRothBasis:   usdPtr(3_200_000),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(401k): %v", err)
	}

	// Baseline CPA preset emits both balances and tax basis figures.
	basePkt, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:      "2026-06-15",
		TaxYear:   2026,
		ViewScope: ViewScopeCPA,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(cpa): %v", err)
	}
	if len(basePkt.TaxAdvantagedFlows.Plan529Accounts) != 1 || basePkt.TaxAdvantagedFlows.Plan529Accounts[0].ContributionBasis == nil || basePkt.TaxAdvantagedFlows.Plan529Accounts[0].ContributionBasis.Cents() != 3_000_000 {
		t.Fatalf("base 529 ContributionBasis = %+v, want $30,000.00", basePkt.TaxAdvantagedFlows.Plan529Accounts)
	}
	if len(basePkt.TaxAdvantagedFlows.Plan401kRothAccounts) != 1 || basePkt.TaxAdvantagedFlows.Plan401kRothAccounts[0].DesignatedRothBasis == nil || basePkt.TaxAdvantagedFlows.Plan401kRothAccounts[0].DesignatedRothBasis.Cents() != 3_200_000 {
		t.Fatalf("base 401k DesignatedRothBasis = %+v, want $32,000.00", basePkt.TaxAdvantagedFlows.Plan401kRothAccounts)
	}

	// Denying VisibilityFieldAccountTaxBasis preserves visible balances while omitting
	// ContributionBasis ($30,000.00) and DesignatedRothBasis ($32,000.00).
	noBasisPkt, err := h.BuildCPAPacket(ctx, CPAPacketRequest{
		AsOf:    "2026-06-15",
		TaxYear: 2026,
		VisibilityPolicy: &VisibilityPolicy{
			SchemaVersion:   1,
			BaseScope:       ViewScopeCPA,
			DenyFieldGroups: []VisibilityFieldGroup{VisibilityFieldAccountTaxBasis},
		},
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(deny account_tax_basis): %v", err)
	}
	if len(noBasisPkt.TaxAdvantagedFlows.Plan529Accounts) != 1 {
		t.Fatalf("529 accounts len = %d, want 1", len(noBasisPkt.TaxAdvantagedFlows.Plan529Accounts))
	}
	acct529 := noBasisPkt.TaxAdvantagedFlows.Plan529Accounts[0]
	if bal, ok := acct529.Balance.Value(); !ok || bal.Cents() != 4_200_000 {
		t.Fatalf("529 Balance = (%s, %t), want ($42,000.00, true)", bal, ok)
	}
	if acct529.ContributionBasis != nil {
		t.Fatalf("529 ContributionBasis leaked %s when account_tax_basis denied", acct529.ContributionBasis)
	}
	if len(noBasisPkt.TaxAdvantagedFlows.Plan401kRothAccounts) != 1 {
		t.Fatalf("401k accounts len = %d, want 1", len(noBasisPkt.TaxAdvantagedFlows.Plan401kRothAccounts))
	}
	acct401k := noBasisPkt.TaxAdvantagedFlows.Plan401kRothAccounts[0]
	if bal, ok := acct401k.Balance.Value(); !ok || bal.Cents() != 18_000_000 {
		t.Fatalf("401k Balance = (%s, %t), want ($180,000.00, true)", bal, ok)
	}
	if acct401k.DesignatedRothBalance == nil || acct401k.DesignatedRothBalance.Cents() != 4_500_000 {
		t.Fatalf("401k DesignatedRothBalance = %v, want $45,000.00", acct401k.DesignatedRothBalance)
	}
	if acct401k.DesignatedRothBasis != nil {
		t.Fatalf("401k DesignatedRothBasis leaked %s when account_tax_basis denied", acct401k.DesignatedRothBasis)
	}
	raw, _ := json.Marshal(noBasisPkt)
	for _, forbidden := range []string{"30000.00", "32000.00"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("deny account_tax_basis leaked %q: %s", forbidden, string(raw))
		}
	}
}

func TestSpouseCPAVisibilityPolicyFinding4And7SpouseDeadlinesSourcesAndMissingInputs(t *testing.T) {
	ctx := context.Background()

	t.Run("mortgage_escrow deny-only and allowlist", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		if _, err := h.SaveLenderLoan(ctx, LenderLoan{
			ID:            "mort-main",
			Date:          "2020-05-01",
			Principal:     USDFromCents(40_000_000),
			OpeningEscrow: usdPtr(500_000),
		}); err != nil {
			t.Fatalf("SaveLenderLoan: %v", err)
		}
		if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
			Property: RealEstateProperty{
				ID:                        "main-home",
				Name:                      "Main Home",
				Kind:                      "primary_residence",
				Owner:                     "Alice",
				PurchaseDate:              "2020-05-01",
				PrimaryResidenceStartDate: "2020-05-01",
				PrimaryResidenceEndDate:   "2030-05-01",
				PurchasePrice:             USDFromCents(50_000_000),
				LenderLoanID:              "mort-main",
			},
		}); err != nil {
			t.Fatalf("SaveRealEstateProperty: %v", err)
		}
		if _, err := h.RecordEscrowDisbursement(ctx, EscrowDisbursement{
			LoanID:   "mort-main",
			ID:       "esc-2026-apr",
			Date:     "2026-04-15",
			Category: "property-tax",
			Amount:   USDFromCents(325_050),
		}); err != nil {
			t.Fatalf("RecordEscrowDisbursement: %v", err)
		}

		// Baseline spouse packet on 2027-04-01 includes the 2027-04-15 mortgage_escrow item.
		basePkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
			AsOf:      "2027-04-01",
			ViewScope: ViewScopeSpouse,
		})
		if err != nil {
			t.Fatalf("BuildSpousePacket(base): %v", err)
		}
		hasEscrowItem := func(p SpousePacket) bool {
			for _, item := range p.Deadlines.Highlights {
				if item.Source == "mortgage_escrow" && item.SourceID == "main-home" {
					return true
				}
			}
			return false
		}
		if !hasEscrowItem(basePkt) {
			t.Fatalf("baseline spouse packet missing mortgage_escrow highlight for main-home: %+v", basePkt.Deadlines.Highlights)
		}

		// Deny-only policy denying property:main-home MUST exclude mortgage_escrow highlight and count.
		denyPkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
			AsOf: "2027-04-01",
			VisibilityPolicy: &VisibilityPolicy{
				SchemaVersion: 1,
				BaseScope:     ViewScopeSpouse,
				DenyAssetRefs: []AssetRef{"property:main-home"},
			},
		})
		if err != nil {
			t.Fatalf("BuildSpousePacket(deny main-home): %v", err)
		}
		assertSpousePacketRoundTrip(t, "deadlines-deny-main-home", denyPkt)
		if hasEscrowItem(denyPkt) {
			t.Fatalf("deny policy leaked mortgage_escrow highlight for denied property:main-home: %+v", denyPkt.Deadlines.Highlights)
		}
		for _, c := range denyPkt.Deadlines.CountsByCategory {
			if c.Category == DeadlineCategoryPropertyTax {
				t.Fatalf("deny policy still counted property_tax deadline for denied property:main-home: %+v", denyPkt.Deadlines.CountsByCategory)
			}
		}
		if denyPkt.Deadlines.Count != basePkt.Deadlines.Count-1 {
			t.Fatalf("deny policy Deadlines.Count = %d, want %d (%+v)", denyPkt.Deadlines.Count, basePkt.Deadlines.Count-1, denyPkt.Deadlines.Highlights)
		}

		// Allowlist policy explicitly allowing property:main-home MUST retain mortgage_escrow highlight and count.
		allowPkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
			AsOf: "2027-04-01",
			VisibilityPolicy: &VisibilityPolicy{
				SchemaVersion:  1,
				BaseScope:      ViewScopeSpouse,
				AllowAssetRefs: []AssetRef{"property:main-home"},
			},
		})
		if err != nil {
			t.Fatalf("BuildSpousePacket(allow main-home): %v", err)
		}
		assertSpousePacketRoundTrip(t, "deadlines-allow-main-home", allowPkt)
		if !hasEscrowItem(allowPkt) || allowPkt.Deadlines.Count != 1 {
			t.Fatalf("allowlist policy dropped mortgage_escrow highlight for visible property:main-home: count=%d highlights=%+v", allowPkt.Deadlines.Count, allowPkt.Deadlines.Highlights)
		}
	})

	t.Run("investment RMD deny-only and allowlist", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		plan := loadDeadlineSamplePlan(t)
		empFormer := HouseholdBenefitsAccountsEmploymentKindFormer
		plan.HouseholdBenefits = &HouseholdBenefits{
			FirstCalendarYear:    2026,
			OrdinaryMarginalRate: deadlineFloatPtr(0.24),
			Accounts: []BenefitAccount{
				{
					ID:             "ira-benefit-morgan",
					Kind:           HouseholdBenefitsAccountsKindKind401K,
					OwnerID:        "morgan",
					Employer:       deadlineStrPtr("Example Corp"),
					BirthDate:      "1952-03-20",
					OpeningBalance: USDFromCents(20_000_000),
					AnnualReturn:   0.05,
					Employment:     &empFormer,
				},
			},
		}
		if _, err := h.CreateScenario(ctx, "rmd-plan", plan); err != nil {
			t.Fatalf("CreateScenario: %v", err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "acct-ira-morgan",
				Name:        "Morgan Traditional IRA",
				Owners:      []string{"morgan"},
				Institution: "Fidelity",
				Kind:        "traditional-ira",
				AsOf:        "2025-12-31",
				Balance:     KnownBalance(USDFromCents(20_000_000)),
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}

		hasRMDItem := func(p SpousePacket) bool {
			for _, item := range p.Deadlines.Highlights {
				if item.Source == "investment" && item.SourceID == "acct-ira-morgan" {
					return true
				}
			}
			return false
		}

		// Deny-only policy denying account:acct-ira-morgan excludes the investment RMD highlight.
		denyPkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
			AsOf:     "2026-12-10",
			Scenario: "rmd-plan",
			VisibilityPolicy: &VisibilityPolicy{
				SchemaVersion: 1,
				BaseScope:     ViewScopeSpouse,
				DenyAssetRefs: []AssetRef{"account:acct-ira-morgan"},
			},
		})
		if err != nil {
			t.Fatalf("BuildSpousePacket(deny rmd): %v", err)
		}
		assertSpousePacketRoundTrip(t, "deadlines-deny-rmd", denyPkt)
		if hasRMDItem(denyPkt) {
			t.Fatalf("deny policy leaked investment RMD highlight for denied account:acct-ira-morgan: %+v", denyPkt.Deadlines.Highlights)
		}

		// Allowlist policy allowing account:acct-ira-morgan retains the investment RMD highlight.
		allowPkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
			AsOf:     "2026-12-10",
			Scenario: "rmd-plan",
			VisibilityPolicy: &VisibilityPolicy{
				SchemaVersion:  1,
				BaseScope:      ViewScopeSpouse,
				AllowAssetRefs: []AssetRef{"account:acct-ira-morgan"},
			},
		})
		if err != nil {
			t.Fatalf("BuildSpousePacket(allow rmd): %v", err)
		}
		assertSpousePacketRoundTrip(t, "deadlines-allow-rmd", allowPkt)
		if !hasRMDItem(allowPkt) || allowPkt.Deadlines.Count != 1 {
			t.Fatalf("allowlist policy dropped investment RMD highlight for visible account:acct-ira-morgan: count=%d highlights=%+v", allowPkt.Deadlines.Count, allowPkt.Deadlines.Highlights)
		}
	})

	t.Run("missing tax schedule and RMD birth date filtered individually", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		for _, prop := range []RealEstateProperty{
			{
				ID:                        "home",
				Name:                      "Primary Home",
				Kind:                      "primary_residence",
				Owner:                     "Alice",
				PurchaseDate:              "2020-05-01",
				PrimaryResidenceStartDate: "2020-05-01",
				PrimaryResidenceEndDate:   "2030-05-01",
				PurchasePrice:             USDFromCents(45_000_000),
			},
			{
				ID:            "cabin",
				Name:          "Hidden Cabin",
				Kind:          "rental",
				Owner:         "Alice",
				PurchaseDate:  "2021-06-01",
				InServiceDate: "2021-06-01",
				PurchasePrice: USDFromCents(20_000_000),
			},
		} {
			if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{Property: prop}); err != nil {
				t.Fatalf("SaveRealEstateProperty(%s): %v", prop.ID, err)
			}
		}
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "acct-ira-nodob",
				Name:        "Unlinked IRA",
				Owners:      []string{"pat"},
				Institution: "Vanguard",
				Kind:        "traditional-ira",
				AsOf:        "2026-06-01",
				Balance:     KnownBalance(USDFromCents(10_000_000)),
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount(acct-ira-nodob): %v", err)
		}

		// Property-only allowlist for property:home MUST keep property_tax_schedule:property:home
		// with Deadlines.Complete == false, while excluding hidden cabin and hidden IRA gaps.
		homeOnlyPkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
			AsOf: "2026-06-15",
			VisibilityPolicy: &VisibilityPolicy{
				SchemaVersion:  1,
				BaseScope:      ViewScopeSpouse,
				AllowAssetRefs: []AssetRef{"property:home"},
			},
		})
		if err != nil {
			t.Fatalf("BuildSpousePacket(home only): %v", err)
		}
		assertSpousePacketRoundTrip(t, "deadlines-missing-home-only", homeOnlyPkt)
		if homeOnlyPkt.Deadlines.Complete {
			t.Fatalf("expected Deadlines.Complete=false when visible property:home lacks tax schedule")
		}
		if !slices.Equal(homeOnlyPkt.Deadlines.MissingInputs, []string{"property_tax_schedule:property:home"}) {
			t.Fatalf("home-only Deadlines.MissingInputs = %v, want [property_tax_schedule:property:home]", homeOnlyPkt.Deadlines.MissingInputs)
		}

		// Account-only allowlist for acct-ira-nodob MUST keep rmd_owner_birth_date:pat
		// with Deadlines.Complete == false, while excluding hidden properties.
		iraOnlyPkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
			AsOf: "2026-06-15",
			VisibilityPolicy: &VisibilityPolicy{
				SchemaVersion:  1,
				BaseScope:      ViewScopeSpouse,
				AllowAssetRefs: []AssetRef{"account:acct-ira-nodob"},
			},
		})
		if err != nil {
			t.Fatalf("BuildSpousePacket(ira only): %v", err)
		}
		assertSpousePacketRoundTrip(t, "deadlines-missing-ira-only", iraOnlyPkt)
		if iraOnlyPkt.Deadlines.Complete {
			t.Fatalf("expected Deadlines.Complete=false when visible acct-ira-nodob lacks owner birth date")
		}
		if !slices.Equal(iraOnlyPkt.Deadlines.MissingInputs, []string{"rmd_owner_birth_date:pat"}) {
			t.Fatalf("ira-only Deadlines.MissingInputs = %v, want [rmd_owner_birth_date:pat]", iraOnlyPkt.Deadlines.MissingInputs)
		}

		// Denying both properties and the IRA clears all gaps and yields Deadlines.Complete == true.
		allDeniedPkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
			AsOf: "2026-06-15",
			VisibilityPolicy: &VisibilityPolicy{
				SchemaVersion: 1,
				BaseScope:     ViewScopeSpouse,
				DenyAssetRefs: []AssetRef{"property:home", "property:cabin", "account:acct-ira-nodob"},
			},
		})
		if err != nil {
			t.Fatalf("BuildSpousePacket(all denied): %v", err)
		}
		assertSpousePacketRoundTrip(t, "deadlines-missing-all-denied", allDeniedPkt)
		if !allDeniedPkt.Deadlines.Complete || len(allDeniedPkt.Deadlines.MissingInputs) != 0 {
			t.Fatalf("all-denied Deadlines = (complete=%t, missing=%v), want (true, [])", allDeniedPkt.Deadlines.Complete, allDeniedPkt.Deadlines.MissingInputs)
		}
	})
}

func TestSpouseCPAVisibilityPolicyFinding5OmittedBridgeWithTwoSavedCloses(t *testing.T) {
	ctx := context.Background()
	h := seedCaseF1Household(t, KnownBalance(USDFromCents(25_000_037)), true)
	marketVals := map[string]USD{"home": USDFromCents(60_000_000)}

	// Persist two MonthlyClose snapshots (2026-04 and 2026-05) so
	// resolveSpouseBridgeRequestTx would select month-selector mode when permitted.
	bsApr := MonthlyCloseBalanceSheet{
		AsOf:             "2026-04-30",
		Currency:         "USD",
		Complete:         true,
		KnownAssets:      USDFromCents(126_250_100),
		KnownLiabilities: USDFromCents(30_000_025),
		KnownNetWorth:    USDFromCents(96_250_075),
		NetWorth:         KnownBalance(USDFromCents(96_250_075)),
		Cash:             MonthlyCloseBalanceSheetSleeve{KnownTotal: USDFromCents(0), Total: KnownBalance(USDFromCents(0)), AccountCount: 0, Complete: true},
		Investments:      MonthlyCloseBalanceSheetSleeve{KnownTotal: USDFromCents(66_250_100), Total: KnownBalance(USDFromCents(66_250_100)), AccountCount: 2, Complete: true},
		Debt:             MonthlyCloseBalanceSheetSleeve{KnownTotal: USDFromCents(30_000_025), Total: KnownBalance(USDFromCents(30_000_025)), AccountCount: 1, Complete: true},
		RealEstate:       MonthlyCloseBalanceSheetSleeve{KnownTotal: USDFromCents(60_000_000), Total: KnownBalance(USDFromCents(60_000_000)), AccountCount: 1, Complete: true},
		OtherAssets:      MonthlyCloseBalanceSheetSleeve{KnownTotal: USDFromCents(0), Total: KnownBalance(USDFromCents(0)), AccountCount: 0, Complete: true},
		Accounts: []MonthlyCloseBalanceSheetAccount{
			{Sleeve: BalanceSheetSleeveInvestments, Source: "investment-account", ID: "acct-trust-1", Date: "2026-04-30", Value: KnownBalance(USDFromCents(25_000_037))},
		},
		MissingValuationRefs: []string{},
	}
	bsMay := bsApr
	bsMay.AsOf = "2026-05-31"
	bsMay.Accounts = []MonthlyCloseBalanceSheetAccount{
		{Sleeve: BalanceSheetSleeveInvestments, Source: "investment-account", ID: "acct-trust-1", Date: "2026-05-31", Value: KnownBalance(USDFromCents(25_000_037))},
	}
	seedPersistedMonthlyClose(t, h, "2026-04", bsApr, MonthlyCloseSchemaVersion)
	seedPersistedMonthlyClose(t, h, "2026-05", bsMay, MonthlyCloseSchemaVersion)

	// Unrestricted spouse preset uses the two saved closes cleanly.
	basePkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              ViewScopeSpouse,
		RealEstateMarketValues: marketVals,
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(spouse with two closes): %v", err)
	}
	if !basePkt.NetWorthBridge.Available || basePkt.NetWorthBridge.Result == nil ||
		basePkt.NetWorthBridge.Result.FromCloseMonth != "2026-04" || basePkt.NetWorthBridge.Result.ToCloseMonth != "2026-05" {
		t.Fatalf("expected spouse baseline to use 2026-04 -> 2026-05 closes, got %+v", basePkt.NetWorthBridge)
	}

	// Restricted asset-subset policy omits NetWorthBridge while resolving valid
	// non-empty FromDate < ToDate so SpouseNetWorthBridge.Validate and JSON round-trip succeed.
	pkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf: "2026-06-15",
		VisibilityPolicy: &VisibilityPolicy{
			SchemaVersion:  1,
			BaseScope:      ViewScopeSpouse,
			AllowAssetRefs: []AssetRef{"entity:rivera-trust", "account:acct-trust-1"},
		},
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(P_trust with two closes): %v", err)
	}
	if pkt.NetWorthBridge.Available || !pkt.NetWorthBridge.PolicyOmitted || pkt.NetWorthBridge.Result != nil {
		t.Fatalf("expected omitted bridge, got %+v", pkt.NetWorthBridge)
	}
	if pkt.NetWorthBridge.FromDate == "" || pkt.NetWorthBridge.ToDate == "" || pkt.NetWorthBridge.FromDate >= pkt.NetWorthBridge.ToDate {
		t.Fatalf("omitted bridge has invalid dates: from=%q to=%q", pkt.NetWorthBridge.FromDate, pkt.NetWorthBridge.ToDate)
	}
	if err := pkt.NetWorthBridge.Validate(); err != nil {
		t.Fatalf("omitted bridge failed Validate(): %v", err)
	}
	assertSpousePacketRoundTrip(t, "omitted-bridge-two-closes", pkt)

	// EffectiveRange excluding prior closes also yields a valid omitted bridge envelope.
	rangePkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		RealEstateMarketValues: marketVals,
		VisibilityPolicy: &VisibilityPolicy{
			SchemaVersion:  1,
			BaseScope:      ViewScopeSpouse,
			EffectiveRange: &VisibilityEffectiveRange{From: "2026-06-01"},
		},
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(effectiveRange with two closes): %v", err)
	}
	if rangePkt.NetWorthBridge.Available || !rangePkt.NetWorthBridge.PolicyOmitted || rangePkt.NetWorthBridge.Result != nil {
		t.Fatalf("expected omitted bridge under effectiveRange, got %+v", rangePkt.NetWorthBridge)
	}
	if err := rangePkt.NetWorthBridge.Validate(); err != nil {
		t.Fatalf("effectiveRange omitted bridge failed Validate(): %v", err)
	}
	assertSpousePacketRoundTrip(t, "omitted-bridge-effective-range", rangePkt)
}
