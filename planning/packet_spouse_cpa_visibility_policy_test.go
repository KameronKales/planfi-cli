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
