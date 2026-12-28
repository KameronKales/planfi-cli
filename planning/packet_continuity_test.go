package planning_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestContinuityPacketRequestValidationAndJSON(t *testing.T) {
	// Minimal request defaults viewScope to executor.
	var minimal planning.ContinuityPacketRequest
	if err := json.Unmarshal([]byte(`{"asOf":"2026-06-15"}`), &minimal); err != nil {
		t.Fatalf("Unmarshal minimal request: %v", err)
	}
	if minimal.EffectiveViewScope() != planning.ViewScopeExecutor {
		t.Fatalf("EffectiveViewScope() = %q, want executor", minimal.EffectiveViewScope())
	}

	// Full request with explicit scope and realEstateMarketValues.
	var full planning.ContinuityPacketRequest
	raw := `{"asOf":"2026-06-15","viewScope":"full","realEstateMarketValues":{"home":{"currency":"USD","amount":"500000.00"}}}`
	if err := json.Unmarshal([]byte(raw), &full); err != nil {
		t.Fatalf("Unmarshal full request: %v", err)
	}
	if full.EffectiveViewScope() != planning.ViewScopeFull {
		t.Fatalf("EffectiveViewScope() = %q, want full", full.EffectiveViewScope())
	}
	if full.RealEstateMarketValues["home"].Cents() != 50_000_000 {
		t.Fatalf("home market value = %v, want 500000.00", full.RealEstateMarketValues["home"])
	}

	invalidCases := []struct {
		name    string
		payload string
		wantPtr string
	}{
		{"missing asOf", `{}`, "/asOf"},
		{"year before 1900", `{"asOf":"1899-12-31"}`, "/asOf"},
		{"year after 2199", `{"asOf":"2200-01-01"}`, "/asOf"},
		{"invalid calendar date", `{"asOf":"2026-02-29"}`, "/asOf"},
		{"blank viewScope", `{"asOf":"2026-06-15","viewScope":""}`, "/viewScope"},
		{"null viewScope", `{"asOf":"2026-06-15","viewScope":null}`, "/viewScope"},
		{"uppercase viewScope", `{"asOf":"2026-06-15","viewScope":"EXECUTOR"}`, "/viewScope"},
		{"unknown viewScope", `{"asOf":"2026-06-15","viewScope":"owner"}`, "/viewScope"},
		{"negative market value", `{"asOf":"2026-06-15","realEstateMarketValues":{"home":{"currency":"USD","amount":"-1.00"}}}`, "/realEstateMarketValues/home"},
		{"bad property slug", `{"asOf":"2026-06-15","realEstateMarketValues":{"Bad Slug":{"currency":"USD","amount":"100.00"}}}`, "/realEstateMarketValues/Bad Slug"},
		{"duplicate market value key", `{"asOf":"2026-06-15","realEstateMarketValues":{"home":{"currency":"USD","amount":"100.00"},"home":{"currency":"USD","amount":"200.00"}}}`, "/realEstateMarketValues/home"},
		{"null market values", `{"asOf":"2026-06-15","realEstateMarketValues":null}`, "/realEstateMarketValues"},
		{"unknown field", `{"asOf":"2026-06-15","extra":true}`, "/extra"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			var req planning.ContinuityPacketRequest
			err := json.Unmarshal([]byte(tc.payload), &req)
			assertGraphInvalidPointer(t, err, tc.wantPtr)
		})
	}
}

func TestContinuityPacketEmptyHousehold(t *testing.T) {
	ctx := context.Background()
	h := graphNewHousehold(t)

	for _, scope := range planning.AllViewScopes() {
		t.Run(string(scope), func(t *testing.T) {
			pkt, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
				AsOf:      "2026-06-15",
				ViewScope: scope,
			})
			if err != nil {
				t.Fatalf("BuildContinuityPacket(%q): %v", scope, err)
			}
			if err := pkt.Validate(); err != nil {
				t.Fatalf("Validate(%q): %v", scope, err)
			}
			if pkt.SchemaVersion != planning.ContinuityPacketSchemaVersion {
				t.Fatalf("SchemaVersion = %d, want 1", pkt.SchemaVersion)
			}
			if pkt.ScopeMeta.ViewScope != scope {
				t.Fatalf("ScopeMeta.ViewScope = %q, want %q", pkt.ScopeMeta.ViewScope, scope)
			}
			if !pkt.Completeness.Complete || len(pkt.Completeness.MissingInputs) != 0 {
				t.Fatalf("Completeness = %+v, want complete with empty missingInputs", pkt.Completeness)
			}

			raw, err := json.Marshal(pkt)
			if err != nil {
				t.Fatalf("Marshal(%q): %v", scope, err)
			}
			for _, token := range []string{
				`"missingInputs":[]`,
				`"investmentAccounts":[]`,
				`"depositAccounts":[]`,
				`"cards":[]`,
				`"lenderLoans":[]`,
				`"otherAssets":[]`,
				`"properties":[]`,
				`"insurancePolicies":[]`,
				`"fiduciaries":[]`,
				`"documents":[]`,
				`"advisorContacts":[]`,
				`"healthFlags":[]`,
			} {
				if !strings.Contains(string(raw), token) {
					t.Fatalf("scope %q JSON missing empty array token %s: %s", scope, token, raw)
				}
			}
			var decoded planning.ContinuityPacket
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("Unmarshal(%q): %v", scope, err)
			}
			if !reflect.DeepEqual(decoded, pkt) {
				t.Fatalf("JSON round-trip mismatch for %q", scope)
			}
		})
	}
}

func TestContinuityPacketAllSevenSectionsAndSingleReadOnlySnapshot(t *testing.T) {
	ctx := context.Background()
	h := seedFullWorkedCase3Household(t, false)

	// Add a known-$0.00 OtherAsset to verify literal $0.00 vs Unavailable handling.
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:           "zero-note",
			Kind:         planning.OtherAssetNote,
			Name:         "Settled Family Note",
			ValuationUSD: graphUSDPtr(0),
			ValuedAsOf:   "2026-06-01",
			CustodyNote:  "Paid in full; release letter in fireproof box",
		},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset(zero-note): %v", err)
	}

	marketValues := map[string]planning.USD{
		"home": planning.USDFromCents(50_000_000),
	}

	// Omit ViewScope to verify default executor scope.
	pkt, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
		AsOf:                   "2026-06-15",
		RealEstateMarketValues: marketValues,
	})
	if err != nil {
		t.Fatalf("BuildContinuityPacket: %v", err)
	}
	if err := pkt.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if pkt.ScopeMeta.ViewScope != planning.ViewScopeExecutor {
		t.Fatalf("default ViewScope = %q, want executor", pkt.ScopeMeta.ViewScope)
	}

	// Section (a): Accounts & Liabilities Directory.
	if len(pkt.AccountsDirectory.InvestmentAccounts) != 2 {
		t.Fatalf("InvestmentAccounts count = %d, want 2", len(pkt.AccountsDirectory.InvestmentAccounts))
	}
	if len(pkt.AccountsDirectory.DepositAccounts) != 1 || pkt.AccountsDirectory.DepositAccounts[0].AccountID != "acct-checking" {
		t.Fatalf("DepositAccounts = %+v, want [acct-checking]", pkt.AccountsDirectory.DepositAccounts)
	}
	wantLinks := []string{"bill:util-elec", "loan:mort-home"}
	if !reflect.DeepEqual(pkt.AccountsDirectory.DepositAccounts[0].AutopayLinks, wantLinks) {
		t.Fatalf("DepositAccounts[0].AutopayLinks = %v, want %v", pkt.AccountsDirectory.DepositAccounts[0].AutopayLinks, wantLinks)
	}
	if len(pkt.AccountsDirectory.Cards) != 1 || pkt.AccountsDirectory.Cards[0].ID != "card-1" {
		t.Fatalf("Cards = %+v, want [card-1]", pkt.AccountsDirectory.Cards)
	}
	if pkt.AccountsDirectory.Cards[0].AutopayAccountStatus != "unconfigured" {
		t.Fatalf("card-1 AutopayAccountStatus = %q, want unconfigured", pkt.AccountsDirectory.Cards[0].AutopayAccountStatus)
	}
	if !reflect.DeepEqual(pkt.AccountsDirectory.Cards[0].LinkedBillIDs, []string{"util-trash"}) {
		t.Fatalf("card-1 LinkedBillIDs = %v, want [util-trash]", pkt.AccountsDirectory.Cards[0].LinkedBillIDs)
	}
	if len(pkt.AccountsDirectory.LenderLoans) != 2 {
		t.Fatalf("LenderLoans count = %d, want 2", len(pkt.AccountsDirectory.LenderLoans))
	}
	var sawZeroNote, sawCustodyCanary bool
	for _, asset := range pkt.AccountsDirectory.OtherAssets {
		if asset.ID == "zero-note" {
			sawZeroNote = true
			v, known := asset.Valuation.Value()
			if !known || v.Cents() != 0 {
				t.Fatalf("zero-note Valuation = (%v, %v), want ($0.00, true)", v, known)
			}
		}
		if strings.Contains(asset.CustodyNote, "CANARY_CUSTODY_SAFE_LOCATION") {
			sawCustodyCanary = true
		}
	}
	if !sawZeroNote || !sawCustodyCanary {
		t.Fatalf("OtherAssets missing expected records: sawZeroNote=%v sawCustodyCanary=%v", sawZeroNote, sawCustodyCanary)
	}

	// Section (b): Per-Property Utilities & Autopay Matrix via propertySummaryTx.
	if len(pkt.Properties) != 2 {
		t.Fatalf("Properties count = %d, want 2", len(pkt.Properties))
	}
	var homeProp, cabinProp *planning.ContinuityPropertySection
	for i := range pkt.Properties {
		switch pkt.Properties[i].Property.ID {
		case "home":
			homeProp = &pkt.Properties[i]
		case "cabin":
			cabinProp = &pkt.Properties[i]
		}
	}
	if homeProp == nil || cabinProp == nil {
		t.Fatalf("expected home and cabin properties, got %+v", pkt.Properties)
	}
	if mv, ok := homeProp.MarketValue.Value(); !ok || mv.Cents() != 50_000_000 {
		t.Fatalf("home MarketValue = (%v, %v), want ($500000.00, true)", mv, ok)
	}
	if _, ok := cabinProp.MarketValue.Value(); ok {
		t.Fatalf("cabin MarketValue must remain unknown (never substitute purchase price)")
	}
	if homeProp.Titling == nil || homeProp.Titling.FundingStatus != planning.OwnershipFundingFunded {
		t.Fatalf("home Titling = %+v, want funded", homeProp.Titling)
	}
	var sawElecBill bool
	for _, bill := range homeProp.RecurringBills {
		if bill.Notes != "" {
			t.Fatalf("executor scope must strip bill notes on %q, got %q", bill.ID, bill.Notes)
		}
		if bill.ID == "util-elec" {
			sawElecBill = true
			if bill.Provider != "Metro Electric" || bill.AccountNumberLast4 != "7391" ||
				bill.PortalURL != "https://CANARY-UTIL.example/pay" ||
				bill.PaymentMethodRef != "account:acct-checking" ||
				bill.Autopay == nil || !*bill.Autopay {
				t.Fatalf("util-elec fields mismatch: %+v", bill)
			}
		}
	}
	if !sawElecBill {
		t.Fatalf("home recurring bills missing util-elec")
	}

	// Section (c): Insurance Policies Directory with policyNumber, portability warning, status, & beneficiaries.
	if len(pkt.InsurancePolicies) != 3 {
		t.Fatalf("InsurancePolicies count = %d, want 3", len(pkt.InsurancePolicies))
	}
	var sawEmployerLife, sawHomePolicy, sawExpiredPolicy bool
	for _, pol := range pkt.InsurancePolicies {
		switch pol.ID {
		case "pol-life-emp":
			sawEmployerLife = true
			if !pol.EmployerSponsored {
				t.Fatalf("pol-life-emp EmployerSponsored = false, want true")
			}
			if pol.PortabilityWarning != planning.ContinuityEmployerPortabilityWarning {
				t.Fatalf("pol-life-emp PortabilityWarning = %q, want canonical warning", pol.PortabilityWarning)
			}
			if pol.PolicyNumber != "CANARY_POL_44210" {
				t.Fatalf("pol-life-emp PolicyNumber = %q, want CANARY_POL_44210", pol.PolicyNumber)
			}
			if pol.Status != "active" {
				t.Fatalf("pol-life-emp Status = %q, want active", pol.Status)
			}
		case "pol-home":
			sawHomePolicy = true
			if pol.EmployerSponsored || pol.PortabilityWarning != "" {
				t.Fatalf("pol-home should not carry employer portability warning")
			}
			if pol.Beneficiaries == nil || len(pol.Beneficiaries.Primary) != 1 ||
				pol.Beneficiaries.Primary[0].EntityID != "bob" ||
				pol.Beneficiaries.Primary[0].DisplayName != "Bob Example" ||
				pol.Beneficiaries.Primary[0].Bps != 10000 {
				t.Fatalf("pol-home unexpected beneficiaries: %+v", pol.Beneficiaries)
			}
		case "pol-expired":
			sawExpiredPolicy = true
			if pol.Status != "expired" {
				t.Fatalf("pol-expired Status = %q, want expired", pol.Status)
			}
		}
	}
	if !sawEmployerLife || !sawHomePolicy || !sawExpiredPolicy {
		t.Fatalf("InsurancePolicies missing expected policies: emp=%v home=%v expired=%v", sawEmployerLife, sawHomePolicy, sawExpiredPolicy)
	}

	// Section (d): Fiduciaries Schedule (all 4 instruments, appointments ordered by priority).
	if len(pkt.Fiduciaries) != 4 {
		t.Fatalf("Fiduciaries count = %d, want 4 (trust, will, fin_poa, med_poa)", len(pkt.Fiduciaries))
	}
	for _, inst := range pkt.Fiduciaries {
		for i := 1; i < len(inst.Appointments); i++ {
			if inst.Appointments[i].Priority < inst.Appointments[i-1].Priority {
				t.Fatalf("instrument %q appointments not ordered by ascending priority: %+v", inst.ID, inst.Appointments)
			}
		}
	}

	// Section (e): Document Vault Index (status current|unverified|expired, sha256, URI stripped).
	if len(pkt.Documents) != 5 {
		t.Fatalf("Documents count = %d, want 5", len(pkt.Documents))
	}
	docStatus := make(map[string]string, len(pkt.Documents))
	for _, d := range pkt.Documents {
		if d.URI != "" {
			t.Fatalf("executor scope must strip DocumentRef.URI on %q, got %q", d.ID, d.URI)
		}
		if d.SHA256 == "" {
			t.Fatalf("document %q missing SHA256", d.ID)
		}
		docStatus[d.ID] = d.Status
	}
	if docStatus["doc-deed"] != "current" || docStatus["doc-1040"] != "expired" || docStatus["doc-med-poa"] != "unverified" {
		t.Fatalf("unexpected document statuses: %+v", docStatus)
	}

	// Section (f): Trusted Advisor Contacts (email/firm retained, notes stripped under executor).
	if len(pkt.AdvisorContacts) != 3 {
		t.Fatalf("AdvisorContacts count = %d, want 3", len(pkt.AdvisorContacts))
	}
	for _, c := range pkt.AdvisorContacts {
		if c.Notes != "" {
			t.Fatalf("executor scope must strip AdvisorContact.Notes on %q, got %q", c.ID, c.Notes)
		}
	}

	// Section (g): Scoped HouseholdGraph health flags match HouseholdGraph exactly.
	graphRes, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              planning.ViewScopeExecutor,
		RealEstateMarketValues: marketValues,
	})
	if err != nil {
		t.Fatalf("HouseholdGraph: %v", err)
	}
	if !reflect.DeepEqual(pkt.HealthFlags, graphRes.HealthFlags) {
		t.Fatalf("ContinuityPacket.HealthFlags differs from HouseholdGraph.HealthFlags")
	}
	if len(pkt.HealthFlags) == 0 {
		t.Fatalf("expected non-empty HealthFlags for seeded household")
	}

	// Verify BuildContinuityPacket executes inside exactly one read-only h.db.View snapshot.
	t.Run("single_read_only_snapshot", func(t *testing.T) {
		counted := &countingStore{Store: memory.New()}
		ch, err := planning.WithStore(counted)
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		seedEntity(t, ch, "alice", planning.HouseholdEntityPerson, "Alice Example", "2025-01-01")
		if _, err := ch.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
			Property: planning.RealEstateProperty{
				ID:                        "home",
				Name:                      "Primary Residence",
				Kind:                      "primary_residence",
				Owner:                     "Alice",
				PurchaseDate:              "2020-01-01",
				PrimaryResidenceStartDate: "2020-01-01",
				PrimaryResidenceEndDate:   "2030-01-01",
				PurchasePrice:             planning.USDFromCents(40_000_000),
			},
		}); err != nil {
			t.Fatalf("SaveRealEstateProperty: %v", err)
		}
		if _, err := ch.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
			Payload: planning.AdvisorContact{
				ID:         "adv-1",
				Role:       planning.AdvisorRoleCPA,
				Name:       "Pat Tax",
				Firm:       "Tax LLP",
				Email:      "pat@tax.example",
				Notes:      "private",
				LinkedRefs: []planning.AssetRef{"entity:alice"},
			},
			EffectiveAt: "2025-01-01",
		}); err != nil {
			t.Fatalf("SaveAdvisorContact: %v", err)
		}

		counted.views.Store(0)
		counted.updates.Store(0)

		cpkt, err := ch.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
			AsOf: "2026-06-15",
		})
		if err != nil {
			t.Fatalf("BuildContinuityPacket: %v", err)
		}
		if err := cpkt.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if got := counted.views.Load(); got != 1 {
			t.Fatalf("BuildContinuityPacket opened %d View transactions, want exactly 1", got)
		}
		if got := counted.updates.Load(); got != 0 {
			t.Fatalf("BuildContinuityPacket performed %d Update transactions, want 0", got)
		}
	})
}

func TestContinuityPacketWorkedCase3AllSixScopesAndZeroExistenceOracle(t *testing.T) {
	ctx := context.Background()
	h := seedFullWorkedCase3Household(t, false)
	hRev := seedFullWorkedCase3Household(t, true)
	marketValues := map[string]planning.USD{
		"home": planning.USDFromCents(50_000_000),
	}

	for _, scope := range planning.AllViewScopes() {
		t.Run(string(scope), func(t *testing.T) {
			pkt, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
				AsOf:                   "2026-06-15",
				ViewScope:              scope,
				RealEstateMarketValues: marketValues,
			})
			if err != nil {
				t.Fatalf("BuildContinuityPacket(%q): %v", scope, err)
			}
			if err := pkt.Validate(); err != nil {
				t.Fatalf("Validate(%q): %v", scope, err)
			}
			rawBytes, err := json.Marshal(pkt)
			if err != nil {
				t.Fatalf("Marshal(%q): %v", scope, err)
			}
			raw := string(rawBytes)

			var decoded planning.ContinuityPacket
			if err := json.Unmarshal(rawBytes, &decoded); err != nil {
				t.Fatalf("Unmarshal(%q): %v", scope, err)
			}
			if !reflect.DeepEqual(decoded, pkt) {
				t.Fatalf("JSON round-trip mismatch for scope %q", scope)
			}

			// Daily card swipes & FITIDs must never appear in any continuity packet.
			assertGraphContainsZeroSubstrings(t, scope, raw, []string{
				"CANARY_CARD_SWIPE",
				"canary-fitid",
				"canary-acct-8842",
			})

			switch scope {
			case planning.ViewScopeExecutor:
				assertGraphContainsZeroSubstrings(t, scope, raw, []string{
					"CANARY_LOCAL_URI",
					"file:///Users/alice",
					"CANARY_ADVISOR_PRIVATE_NOTE",
					"CANARY_ATTORNEY_PRIVATE_NOTE",
					"CANARY_INS_PRIVATE_NOTE",
					"CANARY_BILL_NOTE",
				})
				assertGraphContainsSubstrings(t, scope, raw, []string{
					"CANARY_POL_44210",
					"CANARY_CUSTODY_SAFE_LOCATION",
					"7391",
					"https://CANARY-UTIL.example/pay",
					"CANARY_MED_POA_DIRECTIVE",
					planning.ContinuityEmployerPortabilityWarning,
				})

			case planning.ViewScopeFull:
				assertGraphContainsSubstrings(t, scope, raw, []string{
					"CANARY_LOCAL_URI",
					"CANARY_POL_44210",
					"CANARY_CUSTODY_SAFE_LOCATION",
					"CANARY_ADVISOR_PRIVATE_NOTE",
					"CANARY_BILL_NOTE",
					"7391",
					"https://CANARY-UTIL.example/pay",
				})

			case planning.ViewScopeSpouse:
				assertGraphContainsZeroSubstrings(t, scope, raw, []string{
					"CANARY_LOCAL_URI",
					"file:///Users/alice",
				})
				assertGraphContainsSubstrings(t, scope, raw, []string{
					"CANARY_POL_44210",
					"CANARY_CUSTODY_SAFE_LOCATION",
					"CANARY_ADVISOR_PRIVATE_NOTE",
					"CANARY_BILL_NOTE",
				})

			case planning.ViewScopeCPA:
				assertGraphContainsZeroSubstrings(t, scope, raw, []string{
					"CANARY_MED_POA",
					"med-poa-canary",
					"family-will",
					"fin-poa",
					"CANARY_LOCAL_URI",
					"7391",
					"CANARY-UTIL",
					"CANARY_BILL_NOTE",
					"CANARY_POL_44210",
					"pol-home",
					"CANARY_ADVISOR_PRIVATE_NOTE",
					"CANARY_ATTORNEY_PRIVATE_NOTE",
					"CANARY_INS_PRIVATE_NOTE",
					"CANARY_CUSTODY",
				})

			case planning.ViewScopeEstateAttorney:
				assertGraphContainsZeroSubstrings(t, scope, raw, []string{
					"7391",
					"CANARY-UTIL",
					"CANARY_BILL_NOTE",
					"CANARY_POL_44210",
					"POL-HOME-99",
					"CANARY_LOCAL_URI",
					"CANARY_ADVISOR_PRIVATE_NOTE",
					"CANARY_ATTORNEY_PRIVATE_NOTE",
					"CANARY_INS_PRIVATE_NOTE",
					"CANARY_CUSTODY",
					"doc-1040",
				})
				assertGraphContainsSubstrings(t, scope, raw, []string{
					"med-poa-canary",
					"CANARY_MED_POA_DIRECTIVE",
				})

			case planning.ViewScopeInsuranceBroker:
				assertGraphContainsZeroSubstrings(t, scope, raw, []string{
					"CANARY_POL_44210",
					"POL-HOME-99",
					"7391",
					"CANARY-UTIL",
					"CANARY_BILL_NOTE",
					"CANARY_LOCAL_URI",
					"CANARY_MED_POA",
					"CANARY_ADVISOR_PRIVATE_NOTE",
					"CANARY_INS_PRIVATE_NOTE",
					"CANARY_CUSTODY",
					"acct-taxable",
					"mort-home",
					"rev-trust",
					"doc-1040",
				})
			}
		})
	}

	// Insertion-order invariance under executor scope.
	pktA, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
		AsOf:                   "2026-06-15",
		RealEstateMarketValues: marketValues,
	})
	if err != nil {
		t.Fatalf("BuildContinuityPacket(forward): %v", err)
	}
	pktB, err := hRev.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
		AsOf:                   "2026-06-15",
		RealEstateMarketValues: marketValues,
	})
	if err != nil {
		t.Fatalf("BuildContinuityPacket(reverse): %v", err)
	}
	rawA, _ := json.Marshal(pktA)
	rawB, _ := json.Marshal(pktB)
	if !bytes.Equal(rawA, rawB) {
		t.Fatalf("ContinuityPacket is not insertion-order invariant")
	}

	// Zero-existence-oracle (executor): adding daily card swipes produces byte-identical output.
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "extra-fitid-2",
		Destination: "extra-card-9911",
		Date:        "2026-06-12",
		Payee:       "EXTRA_DAILY_COFFEE_SWIPE",
		Amount:      planning.USDFromCents(-650),
	}); err != nil {
		t.Fatalf("SaveManualPosting: %v", err)
	}
	pktAfterSwipe, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
		AsOf:                   "2026-06-15",
		RealEstateMarketValues: marketValues,
	})
	if err != nil {
		t.Fatalf("BuildContinuityPacket(after swipe): %v", err)
	}
	rawAfterSwipe, _ := json.Marshal(pktAfterSwipe)
	if !bytes.Equal(rawA, rawAfterSwipe) {
		t.Fatalf("adding daily bank/card swipe altered executor ContinuityPacket JSON (existence oracle)")
	}

	// Zero-existence-oracle (cpa): adding extra med_poa instrument + doc produces byte-identical output.
	cpaBefore, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              planning.ViewScopeCPA,
		RealEstateMarketValues: marketValues,
	})
	if err != nil {
		t.Fatalf("BuildContinuityPacket(cpa before): %v", err)
	}
	cpaBeforeBytes, _ := json.Marshal(cpaBefore)

	if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
		Payload: planning.EstateInstrument{
			ID:          "med-poa-extra",
			Kind:        planning.EstateInstrumentMedPOA,
			SubjectRefs: []planning.AssetRef{"entity:bob"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleAgent, EntityRef: "entity:alice", Priority: 1},
			},
		},
		EffectiveAt: "2025-02-01",
	}); err != nil {
		t.Fatalf("SaveEstateInstrument(med-poa-extra): %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "doc-med-poa-extra",
			Kind:          planning.DocumentKindPOA,
			POAType:       planning.POATypeMedical,
			Title:         "EXTRA_CANARY_MED_POA",
			URI:           "file:///Users/bob/vault/extra-med-poa.pdf",
			SHA256:        graphTestSHA2,
			EffectiveDate: "2025-02-01",
			LinkedRefs:    []planning.AssetRef{"entity:bob"},
		},
		EffectiveAt: "2025-02-01",
	}); err != nil {
		t.Fatalf("SaveDocumentRef(doc-med-poa-extra): %v", err)
	}

	cpaAfter, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              planning.ViewScopeCPA,
		RealEstateMarketValues: marketValues,
	})
	if err != nil {
		t.Fatalf("BuildContinuityPacket(cpa after): %v", err)
	}
	cpaAfterBytes, _ := json.Marshal(cpaAfter)
	if !bytes.Equal(cpaBeforeBytes, cpaAfterBytes) {
		t.Fatalf("adding hidden med_poa records altered cpa ContinuityPacket JSON (existence oracle)")
	}

	// Zero-existence-oracle (cpa): adding a non-owner beneficiary to a property's
	// ownership edge must not leak that beneficiary into Titling.Entities or alter
	// CPA ContinuityPacket JSON.
	existingHomeEdge, err := h.GetOwnershipEdge(ctx, "property:home")
	if err != nil {
		t.Fatalf("GetOwnershipEdge(property:home): %v", err)
	}
	updatedHomeEdge := existingHomeEdge.Payload
	updatedHomeEdge.Beneficiaries = planning.BeneficiaryDesignations{
		Applicability: planning.BeneficiaryApplicabilityDesignated,
		Primary: []planning.OwnershipShare{
			{EntityRef: "entity:child", Bps: 10000},
		},
	}
	if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
		Payload:          updatedHomeEdge,
		EffectiveAt:      "2026-02-01",
		ExpectedRevision: existingHomeEdge.Revision,
	}); err != nil {
		t.Fatalf("SaveOwnershipEdge(home beneficiary): %v", err)
	}
	cpaAfterBen, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              planning.ViewScopeCPA,
		RealEstateMarketValues: marketValues,
	})
	if err != nil {
		t.Fatalf("BuildContinuityPacket(cpa after beneficiary): %v", err)
	}
	cpaAfterBenBytes, _ := json.Marshal(cpaAfterBen)
	if !bytes.Equal(cpaBeforeBytes, cpaAfterBenBytes) {
		t.Fatalf("adding property beneficiary altered cpa ContinuityPacket JSON (existence oracle):\nbefore: %s\nafter:  %s", cpaBeforeBytes, cpaAfterBenBytes)
	}
}

func TestContinuityPacketErrorsAndCancellation(t *testing.T) {
	ctx := context.Background()
	h := graphNewHousehold(t)

	// Unknown property in realEstateMarketValues must fail with ErrInvalidInput:
	// ViewScopeFull preserves /realEstateMarketValues/ghost, while the default
	// restricted executor scope truncates the dynamic key to /realEstateMarketValues.
	_, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
		AsOf:      "2026-06-15",
		ViewScope: planning.ViewScopeFull,
		RealEstateMarketValues: map[string]planning.USD{
			"ghost": planning.USDFromCents(100_000),
		},
	})
	assertGraphInvalidPointer(t, err, "/realEstateMarketValues/ghost")

	_, err = h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
		AsOf: "2026-06-15",
		RealEstateMarketValues: map[string]planning.USD{
			"ghost": planning.USDFromCents(100_000),
		},
	})
	assertGraphInvalidPointer(t, err, "/realEstateMarketValues")
	if strings.Contains(err.Error(), "ghost") {
		t.Fatalf("restricted ContinuityPacket error leaked property ID: %q", err.Error())
	}

	// Canceled context must preserve context.Canceled.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = h.BuildContinuityPacket(cctx, planning.ContinuityPacketRequest{
		AsOf: "2026-06-15",
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestContinuityPacketAsOfCutoffsAndFailClosedValidate(t *testing.T) {
	ctx := context.Background()
	h := seedFullWorkedCase3Household(t, false)

	// Earlier asOf before 2025-01-15 estate instruments/docs/policies should exclude post-asOf records.
	earlyPkt, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
		AsOf: "2024-12-31",
	})
	if err != nil {
		t.Fatalf("BuildContinuityPacket(2024-12-31): %v", err)
	}
	if err := earlyPkt.Validate(); err != nil {
		t.Fatalf("Validate(2024-12-31): %v", err)
	}
	if len(earlyPkt.Fiduciaries) != 0 {
		t.Fatalf("expected 0 fiduciaries as of 2024-12-31, got %d", len(earlyPkt.Fiduciaries))
	}
	if len(earlyPkt.Documents) != 0 {
		t.Fatalf("expected 0 documents as of 2024-12-31, got %d", len(earlyPkt.Documents))
	}
	if len(earlyPkt.InsurancePolicies) != 0 {
		t.Fatalf("expected 0 policies as of 2024-12-31, got %d", len(earlyPkt.InsurancePolicies))
	}

	// Verify ContinuityPacket.Validate fails closed on forged scope leaks.
	makeEmpty := func(scope planning.ViewScope) planning.ContinuityPacket {
		meta, err := planning.NewScopeProjectionMeta(scope)
		if err != nil {
			t.Fatalf("NewScopeProjectionMeta(%q): %v", scope, err)
		}
		return planning.ContinuityPacket{
			SchemaVersion: planning.ContinuityPacketSchemaVersion,
			AsOf:          "2026-06-15",
			ScopeMeta:     meta,
			Completeness:  planning.ContinuityPacketCompleteness{Complete: true, MissingInputs: []string{}},
			AccountsDirectory: planning.ContinuityAccountsDirectory{
				InvestmentAccounts: []planning.ContinuityInvestmentAccount{},
				DepositAccounts:    []planning.ContinuityDepositAccount{},
				Cards:              []planning.ContinuityCardAccount{},
				LenderLoans:        []planning.ContinuityLenderLoan{},
				OtherAssets:        []planning.ContinuityOtherAsset{},
			},
			Properties:        []planning.ContinuityPropertySection{},
			InsurancePolicies: []planning.ContinuityInsurancePolicy{},
			Fiduciaries:       []planning.ContinuityFiduciaryInstrument{},
			Documents:         []planning.ContinuityDocumentEntry{},
			AdvisorContacts:   []planning.ProjectedAdvisorContact{},
			HealthFlags:       []planning.GraphHealthFlag{},
		}
	}

	t.Run("forged_cost_basis_under_estate_attorney", func(t *testing.T) {
		p := makeEmpty(planning.ViewScopeEstateAttorney)
		p.AccountsDirectory.OtherAssets = []planning.ContinuityOtherAsset{{
			ID:           "car",
			Kind:         planning.OtherAssetVehicle,
			Name:         "Car",
			CostBasisUSD: graphUSDPtr(1_000_000),
		}}
		if err := p.Validate(); err == nil {
			t.Fatalf("expected error for forged costBasisUsd under estate_attorney")
		}
	})

	t.Run("forged_loan_autopay_under_cpa", func(t *testing.T) {
		p := makeEmpty(planning.ViewScopeCPA)
		p.AccountsDirectory.LenderLoans = []planning.ContinuityLenderLoan{{
			ID:               "loan-1",
			Date:             "2020-01-01",
			AutopayAccountID: "acct-checking",
		}}
		if err := p.Validate(); err == nil {
			t.Fatalf("expected error for forged loan autopayAccountId under cpa")
		}
	})

	t.Run("forged_loan_balance_under_estate_attorney", func(t *testing.T) {
		p := makeEmpty(planning.ViewScopeEstateAttorney)
		p.AccountsDirectory.LenderLoans = []planning.ContinuityLenderLoan{{
			ID:               "loan-1",
			Date:             "2020-01-01",
			RemainingDebtUSD: graphUSDPtr(5_000_000),
		}}
		if err := p.Validate(); err == nil {
			t.Fatalf("expected error for forged loan remainingDebtUsd under estate_attorney")
		}
	})

	t.Run("forged_property_gap_under_cpa", func(t *testing.T) {
		p := makeEmpty(planning.ViewScopeCPA)
		p.Properties = []planning.ContinuityPropertySection{{
			Property:       planning.PropertyIdentitySummary{ID: "home", Name: "Home"},
			Mortgages:      []planning.PropertyMortgageSummary{},
			RecurringBills: []planning.PropertyBillSummary{},
			Gaps: []planning.PropertyGap{{
				Code:       planning.PropertyGapPendingTrustRetitling,
				SubjectRef: "property:home",
				Message:    "pending",
			}},
		}}
		if err := p.Validate(); err == nil {
			t.Fatalf("expected error for forged pending_trust_retitling gap under cpa")
		}
	})
}
