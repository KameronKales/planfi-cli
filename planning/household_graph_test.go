package planning_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

const (
	graphTestSHA1 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	graphTestSHA2 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	graphTestSHA3 = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	graphTestSHA4 = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	graphTestSHA5 = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
)

func graphBoolPtr(v bool) *bool { return &v }

func graphUSDPtr(cents int64) *planning.USD {
	u := planning.USDFromCents(cents)
	return &u
}

func graphNewHousehold(t *testing.T) *planning.Household {
	t.Helper()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	return h
}

func assertGraphInvalidPointer(t *testing.T, err error, wantPtr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ErrInvalidInput at %q, got nil", wantPtr)
	}
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	gotPtr, ok := planning.InputPointer(err)
	if !ok || gotPtr != wantPtr {
		t.Fatalf("InputPointer(err) = (%q, %v), want (%q, true); err=%v", gotPtr, ok, wantPtr, err)
	}
}

func TestHouseholdGraphRequestValidationAndJSON(t *testing.T) {
	// Valid minimal request defaults viewScope to full and includeHealthFlags to true.
	var minimal planning.HouseholdGraphRequest
	if err := json.Unmarshal([]byte(`{"asOf":"2026-06-15"}`), &minimal); err != nil {
		t.Fatalf("Unmarshal minimal request: %v", err)
	}
	if minimal.EffectiveViewScope() != planning.ViewScopeFull {
		t.Fatalf("EffectiveViewScope() = %q, want full", minimal.EffectiveViewScope())
	}
	if !minimal.EffectiveIncludeHealthFlags() {
		t.Fatalf("EffectiveIncludeHealthFlags() = false, want true")
	}

	// Valid full request with all optional fields.
	var full planning.HouseholdGraphRequest
	raw := `{"asOf":"2026-06-15","viewScope":"cpa","realEstateMarketValues":{"home":{"currency":"USD","amount":"450000.00"}},"includeHealthFlags":false}`
	if err := json.Unmarshal([]byte(raw), &full); err != nil {
		t.Fatalf("Unmarshal full request: %v", err)
	}
	if full.EffectiveViewScope() != planning.ViewScopeCPA {
		t.Fatalf("EffectiveViewScope() = %q, want cpa", full.EffectiveViewScope())
	}
	if full.EffectiveIncludeHealthFlags() {
		t.Fatalf("EffectiveIncludeHealthFlags() = true, want false")
	}
	if full.RealEstateMarketValues["home"].Cents() != 45_000_000 {
		t.Fatalf("home market value = %v, want 450000.00", full.RealEstateMarketValues["home"])
	}

	// Invalid request inputs must fail with ErrInvalidInput and exact RFC 6901 pointer.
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
		{"uppercase viewScope", `{"asOf":"2026-06-15","viewScope":"CPA"}`, "/viewScope"},
		{"unknown viewScope", `{"asOf":"2026-06-15","viewScope":"admin"}`, "/viewScope"},
		{"negative market value", `{"asOf":"2026-06-15","realEstateMarketValues":{"home":{"currency":"USD","amount":"-1.00"}}}`, "/realEstateMarketValues/home"},
		{"bad property slug", `{"asOf":"2026-06-15","realEstateMarketValues":{"Bad Slug":{"currency":"USD","amount":"100.00"}}}`, "/realEstateMarketValues/Bad Slug"},
		{"duplicate market value key", `{"asOf":"2026-06-15","realEstateMarketValues":{"home":{"currency":"USD","amount":"100.00"},"home":{"currency":"USD","amount":"200.00"}}}`, "/realEstateMarketValues/home"},
		{"null market values", `{"asOf":"2026-06-15","realEstateMarketValues":null}`, "/realEstateMarketValues"},
		{"null includeHealthFlags", `{"asOf":"2026-06-15","includeHealthFlags":null}`, "/includeHealthFlags"},
		{"unknown field", `{"asOf":"2026-06-15","extra":true}`, "/extra"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			var req planning.HouseholdGraphRequest
			err := json.Unmarshal([]byte(tc.payload), &req)
			assertGraphInvalidPointer(t, err, tc.wantPtr)
		})
	}

	// FormatGraphNodeID encodes special characters losslessly like AssetRef.
	gotID, err := planning.FormatGraphNodeID(planning.GraphNodeEstateInstrument, "trust:family 1/a")
	if err != nil {
		t.Fatalf("FormatGraphNodeID: %v", err)
	}
	if gotID != "instrument:trust%3Afamily%201%2Fa" {
		t.Fatalf("FormatGraphNodeID = %q, want instrument:trust%%3Afamily%%201%%2Fa", gotID)
	}
	if _, err := planning.FormatGraphNodeID("bogus", "x"); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid kind, got %v", err)
	}
	if _, err := planning.FormatGraphNodeID(planning.GraphNodeLoan, ""); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty ID, got %v", err)
	}
}

func TestHouseholdGraphEmptyHousehold(t *testing.T) {
	ctx := context.Background()
	h := graphNewHousehold(t)

	for _, scope := range planning.AllViewScopes() {
		t.Run(string(scope), func(t *testing.T) {
			res, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
				AsOf:      "2026-06-15",
				ViewScope: scope,
			})
			if err != nil {
				t.Fatalf("HouseholdGraph(%q): %v", scope, err)
			}
			if err := res.Validate(); err != nil {
				t.Fatalf("Validate(%q): %v", scope, err)
			}
			if res.SchemaVersion != planning.HouseholdGraphSchemaVersion {
				t.Fatalf("SchemaVersion = %d, want 1", res.SchemaVersion)
			}
			if res.AsOf != "2026-06-15" {
				t.Fatalf("AsOf = %q, want 2026-06-15", res.AsOf)
			}
			if !res.Completeness.Complete || len(res.Completeness.MissingInputs) != 0 {
				t.Fatalf("Completeness = %+v, want Complete=true MissingInputs=[]", res.Completeness)
			}
			if res.Nodes == nil || res.Edges == nil || res.HealthFlags == nil {
				t.Fatalf("slices must be non-nil")
			}
			if res.Summary.NodeCount != 0 || res.Summary.EdgeCount != 0 || res.Summary.HealthFlagCount != 0 {
				t.Fatalf("Summary = %+v, want all zero", res.Summary)
			}

			raw, err := json.Marshal(res)
			if err != nil {
				t.Fatalf("Marshal(%q): %v", scope, err)
			}
			for _, token := range []string{`"nodes":[]`, `"edges":[]`, `"healthFlags":[]`, `"missingInputs":[]`} {
				if !strings.Contains(string(raw), token) {
					t.Fatalf("scope %q JSON missing %s: %s", scope, token, raw)
				}
			}
			var decoded planning.HouseholdGraphResult
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("Unmarshal(%q): %v", scope, err)
			}
			if !reflect.DeepEqual(decoded, res) {
				t.Fatalf("JSON round-trip mismatch for %q", scope)
			}
		})
	}
}

// seedFullWorkedCase3Household populates a comprehensive synthetic household
// covering all 11 GraphNodeKinds, all 10 GraphEdgeKinds, all 4 HealthFlag
// categories, and all Worked Case 3 privacy canary sentinels.
func seedFullWorkedCase3Household(t *testing.T, reverseOrder bool) *planning.Household {
	t.Helper()
	ctx := context.Background()
	h := graphNewHousehold(t)

	// 1. Entities.
	entities := []planning.HouseholdEntity{
		{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Example"},
		{ID: "bob", Kind: planning.HouseholdEntityPerson, DisplayName: "Bob Example"},
		{ID: "child", Kind: planning.HouseholdEntityPerson, DisplayName: "Charlie Example"},
		{ID: "child-2", Kind: planning.HouseholdEntityPerson, DisplayName: "Dana Example"},
		{ID: "family-trust", Kind: planning.HouseholdEntityTrust, DisplayName: "Example Family Revocable Trust"},
	}
	if reverseOrder {
		slices.Reverse(entities)
	}
	for _, ent := range entities {
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			Payload:     ent,
			EffectiveAt: "2025-01-01",
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity(%s): %v", ent.ID, err)
		}
	}

	// 2. Estate instruments (trust, will, fin_poa, med_poa canary).
	instruments := []planning.EstateInstrument{
		{
			ID:          "rev-trust",
			Kind:        planning.EstateInstrumentRevocableTrust,
			SubjectRefs: []planning.AssetRef{"entity:family-trust"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleGrantor, EntityRef: "entity:alice", Priority: 1},
				{Role: planning.EstateRoleTrustee, EntityRef: "entity:alice", Priority: 1},
				{Role: planning.EstateRoleSuccessorTrustee, EntityRef: "entity:bob", Priority: 2},
			},
		},
		{
			ID:          "family-will",
			Kind:        planning.EstateInstrumentWill,
			SubjectRefs: []planning.AssetRef{"entity:alice"},
			Appointments: func() []planning.EstateAppointment {
				appts := []planning.EstateAppointment{
					{Role: planning.EstateRoleExecutor, EntityRef: "entity:bob", Priority: 1},
					{Role: planning.EstateRoleGuardian, EntityRef: "entity:bob", Priority: 1, WardRef: "entity:child"},
					{Role: planning.EstateRoleGuardian, EntityRef: "entity:bob", Priority: 1, WardRef: "entity:child-2"},
				}
				if reverseOrder {
					slices.Reverse(appts)
				}
				return appts
			}(),
		},
		{
			ID:          "fin-poa",
			Kind:        planning.EstateInstrumentFinPOA,
			SubjectRefs: []planning.AssetRef{"entity:alice"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleAgent, EntityRef: "entity:bob", Priority: 1},
			},
		},
		{
			ID:          "med-poa-canary",
			Kind:        planning.EstateInstrumentMedPOA,
			SubjectRefs: []planning.AssetRef{"entity:alice"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleAgent, EntityRef: "entity:bob", Priority: 1},
			},
		},
	}
	if reverseOrder {
		slices.Reverse(instruments)
	}
	for _, inst := range instruments {
		if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
			Payload:     inst,
			EffectiveAt: "2025-01-15",
		}); err != nil {
			t.Fatalf("SaveEstateInstrument(%s): %v", inst.ID, err)
		}
	}

	// 3. Investment accounts (taxable with pending trust retitling + 401k missing contingent beneficiary).
	accounts := []planning.InvestmentAccount{
		{
			ID:          "acct-taxable",
			Name:        "Joint Taxable Brokerage",
			Owners:      []string{"Alice", "Bob"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(25_000_000)),
			Holdings: []planning.InvestmentHolding{
				{Name: "Total Stock Market", Symbol: "VTI", Value: planning.USDFromCents(25_000_000)},
			},
		},
		{
			ID:          "acct-401k",
			Name:        "Alice 401(k)",
			Owners:      []string{"Alice"},
			Institution: "Fidelity",
			Kind:        "401k",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(15_000_000)),
		},
	}
	if reverseOrder {
		slices.Reverse(accounts)
	}
	for _, acct := range accounts {
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct}); err != nil {
			t.Fatalf("SaveInvestmentAccount(%s): %v", acct.ID, err)
		}
	}

	// 4. Real estate properties (home funded into trust; cabin unvalued and missing deed).
	props := []planning.RealEstateProperty{
		{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Family Trust",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             planning.USDFromCents(40_000_000),
			ClosingCosts:              planning.USDFromCents(1_000_000),
			CapitalImprovements:       planning.USDFromCents(2_000_000),
		},
		{
			ID:            "cabin",
			Name:          "Lake Cabin",
			Kind:          "rental",
			Owner:         "Alice",
			PurchaseDate:  "2022-07-01",
			InServiceDate: "2022-07-01",
			PurchasePrice: planning.USDFromCents(20_000_000),
		},
	}
	if reverseOrder {
		slices.Reverse(props)
	}
	for _, prop := range props {
		if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop}); err != nil {
			t.Fatalf("SaveRealEstateProperty(%s): %v", prop.ID, err)
		}
	}

	// 5. Lender loans (mort-home with autopay; mort-cabin without autopay -> missing_mortgage_autopay).
	loans := []planning.LenderLoan{
		{
			ID:               "mort-home",
			Date:             "2020-05-01",
			Principal:        planning.USDFromCents(25_000_000),
			MonthlyPI:        graphUSDPtr(150_000),
			PropertyID:       "home",
			AutopayAccountID: "acct-checking",
		},
		{
			ID:         "mort-cabin",
			Date:       "2022-07-01",
			Principal:  planning.USDFromCents(10_000_000),
			PropertyID: "cabin",
		},
	}
	if reverseOrder {
		slices.Reverse(loans)
	}
	for _, loan := range loans {
		if _, err := h.SaveLenderLoan(ctx, loan); err != nil {
			t.Fatalf("SaveLenderLoan(%s): %v", loan.ID, err)
		}
	}

	// 6. Card without autopay + recurring obligations (with Worked Case 3 utility bill canaries).
	if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
		ID:         "card-1",
		Name:       "Household Rewards Card",
		ClosingDay: 15,
		PaymentDay: 10,
	}); err != nil {
		t.Fatalf("SaveCard: %v", err)
	}

	entries := []planning.Entry{
		{
			ID:        "util-elec",
			Name:      "Home Electric Utility",
			Kind:      planning.Expense,
			Frequency: planning.Monthly,
			StartDate: "2024-01-01",
			Category:  "utilities",
			Amount:    planning.USDFromCents(18_500),
			ObligationMeta: &planning.RecurringObligationMeta{
				LinkedPropertyID:   "home",
				Provider:           "Metro Electric",
				AccountNumberLast4: "7391",
				Autopay:            graphBoolPtr(true),
				PaymentMethodRef:   "account:acct-checking",
				PortalURL:          "https://CANARY-UTIL.example/pay",
				Notes:              "CANARY_BILL_NOTE",
			},
		},
		{
			ID:        "util-water",
			Name:      "Home Water Utility",
			Kind:      planning.Expense,
			Frequency: planning.Monthly,
			StartDate: "2024-01-01",
			Category:  "utilities",
			Amount:    planning.USDFromCents(7_500),
			ObligationMeta: &planning.RecurringObligationMeta{
				LinkedPropertyID: "home",
				Provider:         "City Water",
			},
		},
		{
			ID:        "util-trash",
			Name:      "Home Trash Pickup",
			Kind:      planning.Expense,
			Frequency: planning.Monthly,
			StartDate: "2024-01-01",
			Category:  "utilities",
			Amount:    planning.USDFromCents(4_500),
			ObligationMeta: &planning.RecurringObligationMeta{
				LinkedPropertyID: "home",
				Provider:         "Metro Sanitation",
				Autopay:          graphBoolPtr(true),
				PaymentMethodRef: "card:card-1",
			},
		},
	}
	if reverseOrder {
		slices.Reverse(entries)
	}
	for _, entry := range entries {
		if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
			t.Fatalf("SaveEntry(%s): %v", entry.ID, err)
		}
	}

	// 7. Bank/card posting canary (must NEVER appear in any restricted scope).
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "canary-fitid-999",
		Destination: "canary-acct-8842",
		Date:        "2026-06-10",
		Payee:       "CANARY_CARD_SWIPE_PHARMACY",
		Amount:      planning.USDFromCents(-4250),
	}); err != nil {
		t.Fatalf("SaveManualPosting: %v", err)
	}

	// 8. Equity grant.
	shares100, err := planning.ParseShareQuantity("100")
	if err != nil {
		t.Fatalf("ParseShareQuantity: %v", err)
	}
	if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID:          "grant-rsu",
			Kind:        "rsu",
			Symbol:      "ACME",
			Owner:       "Alice",
			Employer:    "Acme Corp",
			GrantDate:   "2024-03-01",
			TotalShares: shares100,
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "t1", VestDate: "2026-03-01", Shares: shares100},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant: %v", err)
	}

	// 9. Other assets (known $0.00 vehicle with custodyNote canary, private_business, unvalued collectible).
	otherAssets := []planning.OtherAsset{
		{
			ID:           "car",
			Kind:         planning.OtherAssetVehicle,
			Name:         "Family Sedan",
			ValuationUSD: graphUSDPtr(0),
			ValuedAsOf:   "2026-06-15",
			CostBasisUSD: graphUSDPtr(2_000_000),
			CustodyNote:  "CANARY_CUSTODY_SAFE_LOCATION",
		},
		{
			ID:           "biz",
			Kind:         planning.OtherAssetPrivateBusiness,
			Name:         "Example Consulting LLC",
			ValuationUSD: graphUSDPtr(5_000_000),
			ValuedAsOf:   "2026-06-15",
			CostBasisUSD: graphUSDPtr(1_000_000),
			CustodyNote:  "CANARY_CUSTODY_BIZ",
		},
		{
			ID:   "art",
			Kind: planning.OtherAssetCollectible,
			Name: "Family Painting",
		},
	}
	if reverseOrder {
		slices.Reverse(otherAssets)
	}
	for _, oa := range otherAssets {
		if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
			Payload:     oa,
			EffectiveAt: "2025-01-01",
		}); err != nil {
			t.Fatalf("SaveOtherAsset(%s): %v", oa.ID, err)
		}
	}

	// 10. Insurance policies (employer term life expiring soon + missing beneficiaries;
	// home policy linked to property:home; expired term life).
	policies := []planning.InsurancePolicy{
		{
			ID:                "pol-life-emp",
			Kind:              planning.InsurancePolicyTermLife,
			Carrier:           "Acme Group Life",
			PolicyNumber:      "CANARY_POL_44210",
			EmployerSponsored: true,
			InsuredEntityID:   "alice",
			OwnerEntityID:     "alice",
			CoverageAmount:    planning.USDFromCents(50_000_000),
			Deductible:        planning.USDFromCents(0),
			AnnualPremium:     planning.USDFromCents(40_000),
			RenewalDate:       "2027-01-01",
			TermEndDate:       "2027-06-01",
		},
		{
			ID:                "pol-home",
			Kind:              planning.InsurancePolicyHome,
			Carrier:           "SafeHome Mutual",
			PolicyNumber:      "POL-HOME-99",
			EmployerSponsored: false,
			InsuredEntityID:   "family-trust",
			OwnerEntityID:     "family-trust",
			LinkedAssetRef:    "property:home",
			CoverageAmount:    planning.USDFromCents(60_000_000),
			Deductible:        planning.USDFromCents(250_000),
			AnnualPremium:     planning.USDFromCents(220_000),
			RenewalDate:       "2026-12-01",
			Beneficiaries: &planning.PolicyBeneficiaries{
				Primary: []planning.PolicyBeneficiaryShare{
					{EntityID: "bob", Bps: 10000},
				},
			},
		},
		{
			ID:                "pol-expired",
			Kind:              planning.InsurancePolicyTermLife,
			Carrier:           "Old Term Co",
			PolicyNumber:      "POL-OLD-01",
			EmployerSponsored: false,
			InsuredEntityID:   "bob",
			OwnerEntityID:     "bob",
			CoverageAmount:    planning.USDFromCents(25_000_000),
			Deductible:        planning.USDFromCents(0),
			AnnualPremium:     planning.USDFromCents(30_000),
			RenewalDate:       "2025-12-01",
			TermEndDate:       "2026-01-01",
		},
	}
	if reverseOrder {
		slices.Reverse(policies)
	}
	for _, pol := range policies {
		if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
			Payload:     pol,
			EffectiveAt: "2025-01-01",
		}); err != nil {
			t.Fatalf("SaveInsurancePolicy(%s): %v", pol.ID, err)
		}
	}

	// 11. Ownership edges (home funded into trust; taxable pending retitling; 401k missing contingent).
	edges := []planning.OwnershipEdge{
		{
			AssetRef:       "property:home",
			CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:family-trust"}},
			TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:family-trust"}},
			FundingStatus:  planning.OwnershipFundingFunded,
			Owners:         []planning.OwnershipShare{{EntityRef: "entity:family-trust", Bps: 10000}},
			Beneficiaries:  planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
			VerifiedAsOf:   "2026-01-15",
		},
		{
			AssetRef:       "account:acct-taxable",
			CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alice", "entity:bob"}},
			TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:family-trust"}},
			FundingStatus:  planning.OwnershipFundingPending,
			Owners: []planning.OwnershipShare{
				{EntityRef: "entity:alice", Bps: 5000},
				{EntityRef: "entity:bob", Bps: 5000},
			},
			Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
			TransferEvidence: planning.TransferEvidenceSurvivorship,
			VerifiedAsOf:     "2026-01-15",
		},
		{
			AssetRef:       "account:acct-401k",
			CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alice"}},
			TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alice"}},
			FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
			Owners:         []planning.OwnershipShare{{EntityRef: "entity:alice", Bps: 10000}},
			Beneficiaries: planning.BeneficiaryDesignations{
				Applicability: planning.BeneficiaryApplicabilityDesignated,
				Primary:       []planning.OwnershipShare{{EntityRef: "entity:bob", Bps: 10000}},
			},
			VerifiedAsOf: "2026-01-15",
		},
	}
	if reverseOrder {
		slices.Reverse(edges)
	}
	for _, edge := range edges {
		if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
			Payload:     edge,
			EffectiveAt: "2025-02-01",
		}); err != nil {
			t.Fatalf("SaveOwnershipEdge(%s): %v", edge.AssetRef, err)
		}
	}

	// 12. Documents (med POA canary with local URI canary, deed, expired 1040, policy_dec, will).
	docs := []planning.DocumentRef{
		{
			ID:            "doc-med-poa",
			Kind:          planning.DocumentKindPOA,
			POAType:       planning.POATypeMedical,
			Title:         "CANARY_MED_POA_DIRECTIVE",
			URI:           "file:///Users/alice/vault/CANARY_LOCAL_URI.pdf",
			SHA256:        graphTestSHA1,
			EffectiveDate: "2025-01-15",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		{
			ID:            "doc-deed",
			Kind:          planning.DocumentKindDeed,
			Title:         "Primary Residence Trust Deed",
			URI:           "file:///Users/alice/vault/deed.pdf",
			SHA256:        graphTestSHA2,
			EffectiveDate: "2025-01-20",
			VerifiedAt:    "2026-01-10T12:00:00Z",
			LinkedRefs:    []planning.AssetRef{"property:home"},
		},
		{
			ID:            "doc-1040",
			Kind:          planning.DocumentKind1040,
			TaxYear:       2025,
			Title:         "2025 Federal Return",
			URI:           "file:///Users/alice/vault/1040.pdf",
			SHA256:        graphTestSHA3,
			EffectiveDate: "2025-04-15",
			ExpiresOn:     "2026-05-01",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		{
			ID:            "doc-pol-dec",
			Kind:          planning.DocumentKindPolicyDec,
			Title:         "Homeowners Policy Declarations",
			URI:           "file:///Users/alice/vault/pol-home.pdf",
			SHA256:        graphTestSHA4,
			EffectiveDate: "2025-12-01",
			VerifiedAt:    "2026-01-15T12:00:00Z",
			LinkedRefs:    []planning.AssetRef{"policy:pol-home"},
		},
		{
			ID:            "doc-will",
			Kind:          planning.DocumentKindWill,
			Title:         "Alice Last Will",
			URI:           "file:///Users/alice/vault/will.pdf",
			SHA256:        graphTestSHA5,
			EffectiveDate: "2025-01-15",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
	}
	if reverseOrder {
		slices.Reverse(docs)
	}
	for _, doc := range docs {
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			Payload:     doc,
			EffectiveAt: doc.EffectiveDate,
		}); err != nil {
			t.Fatalf("SaveDocumentRef(%s): %v", doc.ID, err)
		}
	}

	// 13. Advisor contacts (cpa, estate_attorney, insurance — each with private note canaries).
	contacts := []planning.AdvisorContact{
		{
			ID:         "adv-cpa",
			Role:       planning.AdvisorRoleCPA,
			Name:       "Pat Tax",
			Firm:       "Tax Partners LLP",
			Email:      "pat@tax.example",
			Notes:      "CANARY_ADVISOR_PRIVATE_NOTE",
			LinkedRefs: []planning.AssetRef{"entity:alice"},
		},
		{
			ID:         "adv-attorney",
			Role:       planning.AdvisorRoleEstateAttorney,
			Name:       "Jordan Counsel",
			Firm:       "Estate Law PC",
			Email:      "jordan@estate.example",
			Notes:      "CANARY_ATTORNEY_PRIVATE_NOTE",
			LinkedRefs: []planning.AssetRef{"entity:family-trust"},
		},
		{
			ID:         "adv-ins",
			Role:       planning.AdvisorRoleInsurance,
			Name:       "Morgan Broker",
			Firm:       "Shield Insurance",
			Email:      "morgan@ins.example",
			Notes:      "CANARY_INS_PRIVATE_NOTE",
			LinkedRefs: []planning.AssetRef{"policy:pol-home"},
		},
	}
	if reverseOrder {
		slices.Reverse(contacts)
	}
	for _, contact := range contacts {
		if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
			Payload:     contact,
			EffectiveAt: "2025-01-01",
		}); err != nil {
			t.Fatalf("SaveAdvisorContact(%s): %v", contact.ID, err)
		}
	}

	return h
}

func assertGraphContainsZeroSubstrings(t *testing.T, scope planning.ViewScope, raw string, forbidden []string) {
	t.Helper()
	for _, s := range forbidden {
		if strings.Contains(raw, s) {
			t.Errorf("scope %q leaked forbidden canary %q", scope, s)
		}
	}
}

func assertGraphContainsSubstrings(t *testing.T, scope planning.ViewScope, raw string, required []string) {
	t.Helper()
	for _, s := range required {
		if !strings.Contains(raw, s) {
			t.Errorf("scope %q missing expected token %q", scope, s)
		}
	}
}

func TestHouseholdGraphAllSixScopesAndWorkedCase3ZeroLeakage(t *testing.T) {
	ctx := context.Background()
	h := seedFullWorkedCase3Household(t, false)

	state, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}

	marketValues := map[string]planning.USD{
		"home": planning.USDFromCents(50_000_000),
	}

	// Verify all 6 scopes satisfy referential integrity, policy allowlists,
	// JSON round-trip, and Worked Case 3 canary boundaries.
	for _, scope := range planning.AllViewScopes() {
		t.Run(string(scope), func(t *testing.T) {
			res, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
				AsOf:                   "2026-06-15",
				ViewScope:              scope,
				RealEstateMarketValues: marketValues,
			})
			if err != nil {
				t.Fatalf("HouseholdGraph(%q): %v", scope, err)
			}
			if err := res.Validate(); err != nil {
				t.Fatalf("Validate(%q): %v", scope, err)
			}
			if res.ScopeMeta.ViewScope != scope {
				t.Fatalf("ScopeMeta.ViewScope = %q, want %q", res.ScopeMeta.ViewScope, scope)
			}
			if res.GraphDigest == state.Digest {
				t.Fatalf("GraphDigest must not equal raw unscoped HouseholdState.Digest")
			}

			// Verify every node, edge, and health flag respects the scope policy.
			nodeMap := make(map[string]planning.GraphNode, len(res.Nodes))
			for _, n := range res.Nodes {
				if !planning.ScopeAllowsGraphNodeKind(scope, string(n.Kind)) {
					t.Errorf("scope %q emitted disallowed node kind %q (%s)", scope, n.Kind, n.ID)
				}
				nodeMap[n.ID] = n
			}
			for _, e := range res.Edges {
				if !planning.ScopeAllowsGraphEdgeKind(scope, string(e.Kind)) {
					t.Errorf("scope %q emitted disallowed edge kind %q", scope, e.Kind)
				}
				if _, ok := nodeMap[e.FromNodeID]; !ok {
					t.Errorf("scope %q edge %q has dangling fromNodeId %q", scope, e.Kind, e.FromNodeID)
				}
				if _, ok := nodeMap[e.ToNodeID]; !ok {
					t.Errorf("scope %q edge %q has dangling toNodeId %q", scope, e.Kind, e.ToNodeID)
				}
			}
			for _, f := range res.HealthFlags {
				if !planning.ScopeAllowsHealthFlagCategory(scope, string(f.Category)) {
					t.Errorf("scope %q emitted disallowed health flag category %q (%s)", scope, f.Category, f.Code)
				}
				if f.NodeID != "" {
					if _, ok := nodeMap[f.NodeID]; !ok {
						t.Errorf("scope %q health flag %q has dangling nodeId %q", scope, f.Code, f.NodeID)
					}
				}
			}

			rawBytes, err := json.Marshal(res)
			if err != nil {
				t.Fatalf("Marshal(%q): %v", scope, err)
			}
			raw := string(rawBytes)

			var roundTrip planning.HouseholdGraphResult
			if err := json.Unmarshal(rawBytes, &roundTrip); err != nil {
				t.Fatalf("Unmarshal(%q): %v", scope, err)
			}
			if !reflect.DeepEqual(roundTrip, res) {
				t.Fatalf("round-trip mismatch for %q", scope)
			}

			switch scope {
			case planning.ViewScopeFull:
				// Full scope emits all 11 node kinds, all 10 edge kinds, and all 4 health flag categories.
				for _, nk := range []planning.GraphNodeKind{
					planning.GraphNodeEntity, planning.GraphNodeEstateInstrument, planning.GraphNodeAccount,
					planning.GraphNodeProperty, planning.GraphNodeLoan, planning.GraphNodePolicy,
					planning.GraphNodeGrant, planning.GraphNodeOtherAsset, planning.GraphNodeDocument,
					planning.GraphNodeContact, planning.GraphNodeObligation,
				} {
					if res.Summary.NodeCountsByKind[nk] == 0 {
						t.Errorf("full scope missing node kind %q", nk)
					}
				}
				for _, ek := range []planning.GraphEdgeKind{
					planning.GraphEdgeOwnership, planning.GraphEdgeTrustFunding,
					planning.GraphEdgeFiduciaryAppointment, planning.GraphEdgeBeneficiary,
					planning.GraphEdgeInsuredBy, planning.GraphEdgeInsuresAsset,
					planning.GraphEdgeSecuredBy, planning.GraphEdgePaymentAutopay,
					planning.GraphEdgeDocumentProvenance, planning.GraphEdgeAdvisorLink,
				} {
					if res.Summary.EdgeCountsByKind[ek] == 0 {
						t.Errorf("full scope missing edge kind %q", ek)
					}
				}
				assertGraphContainsSubstrings(t, scope, raw, []string{
					"CANARY_MED_POA_DIRECTIVE",
					"CANARY_LOCAL_URI",
					"CANARY_POL_44210",
					"CANARY_CUSTODY_SAFE_LOCATION",
					"CANARY_ADVISOR_PRIVATE_NOTE",
					"CANARY_BILL_NOTE",
					"7391",
					"https://CANARY-UTIL.example/pay",
					"pending_trust_retitling",
					"missing_contingent_beneficiary",
					"document_expired",
					"missing_property_deed",
					"policy_expired",
					"policy_term_expiring",
					"employer_only_life_coverage",
					"missing_policy_beneficiary",
					"missing_mortgage_autopay",
					"unconfigured_bill_autopay",
					"missing_card_autopay",
				})

			case planning.ViewScopeSpouse:
				assertGraphContainsZeroSubstrings(t, scope, raw, []string{
					"CANARY_LOCAL_URI",
					"file:///Users/alice",
					"CANARY_CARD_SWIPE",
					"canary-fitid",
					"canary-acct-8842",
				})
				assertGraphContainsSubstrings(t, scope, raw, []string{
					"CANARY_POL_44210",
					"CANARY_CUSTODY_SAFE_LOCATION",
					"CANARY_ADVISOR_PRIVATE_NOTE",
				})

			case planning.ViewScopeCPA:
				assertGraphContainsZeroSubstrings(t, scope, raw, []string{
					"CANARY_MED_POA",
					"med-poa-canary",
					"family-will",
					"fin-poa",
					"CANARY_LOCAL_URI",
					"file:///Users/alice",
					"CANARY_CARD_SWIPE",
					"canary-fitid",
					"canary-acct-8842",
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
				assertGraphContainsSubstrings(t, scope, raw, []string{
					"instrument:rev-trust",
					"account:acct-taxable",
					"property:home",
					"loan:mort-home",
					"grant:grant-rsu",
					"other:car",
					"other:biz",
					"doc:doc-1040",
					"doc:doc-deed",
					"contact:adv-cpa",
					"adjustedBasisUsd",
					"costBasisUsd",
					"document_expired",
					"missing_property_deed",
				})

			case planning.ViewScopeInsuranceBroker:
				assertGraphContainsZeroSubstrings(t, scope, raw, []string{
					"CANARY_POL_44210",
					"POL-HOME-99",
					"7391",
					"canary-acct-8842",
					"canary-fitid-999",
					"CANARY-UTIL",
					"CANARY_BILL_NOTE",
					"CANARY_LOCAL_URI",
					"file:///Users/alice",
					"CANARY_MED_POA",
					"CANARY_CARD_SWIPE",
					"CANARY_ADVISOR_PRIVATE_NOTE",
					"CANARY_INS_PRIVATE_NOTE",
					"CANARY_CUSTODY",
					"account:acct-taxable",
					"loan:mort-home",
					"grant:grant-rsu",
					"other:biz",
					"instrument:rev-trust",
					"doc:doc-1040",
					"doc:doc-deed",
					"missing_property_deed",
					"costBasisUsd",
					"purchasePriceUsd",
				})
				assertGraphContainsSubstrings(t, scope, raw, []string{
					"policy:pol-life-emp",
					"policy:pol-home",
					"property:home",
					"other:car",
					"other:art",
					"doc:doc-pol-dec",
					"contact:adv-ins",
					"policy_expired",
					"policy_term_expiring",
					"missing_policy_beneficiary",
					"employer_only_life_coverage",
				})

			case planning.ViewScopeEstateAttorney:
				assertGraphContainsZeroSubstrings(t, scope, raw, []string{
					"CANARY_CARD_SWIPE",
					"canary-fitid",
					"canary-acct-8842",
					"7391",
					"CANARY-UTIL",
					"CANARY_BILL_NOTE",
					"CANARY_POL_44210",
					"POL-HOME-99",
					"CANARY_LOCAL_URI",
					"file:///Users/alice",
					"CANARY_ADVISOR_PRIVATE_NOTE",
					"CANARY_ATTORNEY_PRIVATE_NOTE",
					"CANARY_CUSTODY",
					"doc:doc-1040",
					"purchasePriceUsd",
					"costBasisUsd",
					"principalUsd",
					"monthlyPIUsd",
				})
				if loanNode, ok := nodeMap["loan:mort-home"]; !ok || loanNode.Valuation != nil {
					t.Fatalf("estate_attorney loan:mort-home should omit remaining debt valuation, got %+v", loanNode)
				}
				assertGraphContainsSubstrings(t, scope, raw, []string{
					"instrument:med-poa-canary",
					"doc:doc-med-poa",
					"CANARY_MED_POA_DIRECTIVE",
					"contact:adv-attorney",
					"pending_trust_retitling",
					"missing_contingent_beneficiary",
				})

			case planning.ViewScopeExecutor:
				assertGraphContainsZeroSubstrings(t, scope, raw, []string{
					"CANARY_CARD_SWIPE",
					"canary-fitid",
					"canary-acct-8842",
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
					"missing_mortgage_autopay",
					"unconfigured_bill_autopay",
					"missing_card_autopay",
				})
			}
		})
	}

	// includeHealthFlags: false omits all health flags while keeping non-nil [].
	noFlags, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              planning.ViewScopeFull,
		RealEstateMarketValues: marketValues,
		IncludeHealthFlags:     graphBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("HouseholdGraph(includeHealthFlags=false): %v", err)
	}
	if noFlags.HealthFlags == nil || len(noFlags.HealthFlags) != 0 || noFlags.Summary.HealthFlagCount != 0 {
		t.Fatalf("expected empty non-nil HealthFlags when includeHealthFlags=false, got %+v", noFlags.HealthFlags)
	}
}

func TestHouseholdGraphZeroExistenceOracle(t *testing.T) {
	ctx := context.Background()
	h := seedFullWorkedCase3Household(t, false)
	marketValues := map[string]planning.USD{"home": planning.USDFromCents(50_000_000)}

	// Capture baseline restricted CPA and insurance_broker graphs.
	cpaBefore, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              planning.ViewScopeCPA,
		RealEstateMarketValues: marketValues,
	})
	if err != nil {
		t.Fatalf("CPA before: %v", err)
	}
	cpaBeforeJSON, err := json.Marshal(cpaBefore)
	if err != nil {
		t.Fatalf("Marshal CPA before: %v", err)
	}

	brokerBefore, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              planning.ViewScopeInsuranceBroker,
		RealEstateMarketValues: marketValues,
	})
	if err != nil {
		t.Fatalf("Broker before: %v", err)
	}
	brokerBeforeJSON, err := json.Marshal(brokerBefore)
	if err != nil {
		t.Fatalf("Marshal Broker before: %v", err)
	}

	// Add excluded records: 2 extra med_poa instruments + 2 extra medical POA docs
	// (including an expired one!), an extra utility bill, an extra card swipe,
	// and an extra estate_attorney advisor contact.
	for _, id := range []string{"med-poa-extra-1", "med-poa-extra-2"} {
		if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
			Payload: planning.EstateInstrument{
				ID:          id,
				Kind:        planning.EstateInstrumentMedPOA,
				SubjectRefs: []planning.AssetRef{"entity:bob"},
				Appointments: []planning.EstateAppointment{
					{Role: planning.EstateRoleAgent, EntityRef: "entity:alice", Priority: 1},
				},
			},
			EffectiveAt: "2025-06-01",
		}); err != nil {
			t.Fatalf("SaveEstateInstrument(%s): %v", id, err)
		}
	}
	for i, id := range []string{"doc-med-poa-extra-1", "doc-med-poa-extra-2"} {
		expiresOn := ""
		if i == 1 {
			expiresOn = "2026-01-01" // expired medical POA must still be invisible to CPA and broker!
		}
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			Payload: planning.DocumentRef{
				ID:            id,
				Kind:          planning.DocumentKindPOA,
				POAType:       planning.POATypeMedical,
				Title:         "CANARY_EXTRA_MED_POA_" + id,
				URI:           "file:///Users/bob/vault/" + id + ".pdf",
				SHA256:        graphTestSHA1,
				EffectiveDate: "2025-06-01",
				ExpiresOn:     expiresOn,
				LinkedRefs:    []planning.AssetRef{"entity:bob"},
			},
			EffectiveAt: "2025-06-01",
		}); err != nil {
			t.Fatalf("SaveDocumentRef(%s): %v", id, err)
		}
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "util-gas-extra",
		Name:      "Home Gas",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2025-01-01",
		Category:  "utilities",
		Amount:    planning.USDFromCents(6_000),
		ObligationMeta: &planning.RecurringObligationMeta{
			LinkedPropertyID:   "home",
			Provider:           "Gas Co",
			AccountNumberLast4: "9911",
			PortalURL:          "https://gas-canary.example/pay",
		},
	}, ""); err != nil {
		t.Fatalf("SaveEntry extra: %v", err)
	}
	if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
		Payload: planning.AdvisorContact{
			ID:         "adv-attorney-2",
			Role:       planning.AdvisorRoleEstateAttorney,
			Name:       "Second Attorney",
			Notes:      "CANARY_EXTRA_ATTORNEY_NOTE",
			LinkedRefs: []planning.AssetRef{"entity:alice"},
		},
		EffectiveAt: "2025-06-01",
	}); err != nil {
		t.Fatalf("SaveAdvisorContact extra: %v", err)
	}

	// CPA output and GraphDigest must be byte-for-byte identical after adding
	// excluded med_poa, utility, and estate_attorney records (plus add an extra
	// insurance policy and verify CPA remains byte-identical!).
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		Payload: planning.InsurancePolicy{
			ID:                "pol-auto-extra",
			Kind:              planning.InsurancePolicyAuto,
			Carrier:           "Auto Guard",
			PolicyNumber:      "CANARY_AUTO_999",
			EmployerSponsored: false,
			InsuredEntityID:   "alice",
			OwnerEntityID:     "alice",
			LinkedAssetRef:    "other:car",
			CoverageAmount:    planning.USDFromCents(30_000_000),
			Deductible:        planning.USDFromCents(100_000),
			AnnualPremium:     planning.USDFromCents(150_000),
			RenewalDate:       "2026-11-01",
		},
		EffectiveAt: "2025-06-01",
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy extra: %v", err)
	}

	cpaAfter, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              planning.ViewScopeCPA,
		RealEstateMarketValues: marketValues,
	})
	if err != nil {
		t.Fatalf("CPA after: %v", err)
	}
	cpaAfterJSON, err := json.Marshal(cpaAfter)
	if err != nil {
		t.Fatalf("Marshal CPA after: %v", err)
	}
	if cpaBefore.GraphDigest != cpaAfter.GraphDigest {
		t.Fatalf("CPA GraphDigest changed after adding excluded records: before=%s after=%s", cpaBefore.GraphDigest, cpaAfter.GraphDigest)
	}
	if !bytes.Equal(cpaBeforeJSON, cpaAfterJSON) {
		t.Fatalf("CPA JSON changed after adding excluded records:\nbefore=%s\nafter=%s", cpaBeforeJSON, cpaAfterJSON)
	}

	// Verify insurance_broker zero-existence-oracle on a fresh household when
	// excluded med_poa, deed, ownership_edge, and cpa contact records are added.
	hBroker := seedFullWorkedCase3Household(t, false)
	broker1, err := hBroker.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              planning.ViewScopeInsuranceBroker,
		RealEstateMarketValues: marketValues,
	})
	if err != nil {
		t.Fatalf("Broker1: %v", err)
	}
	broker1JSON, _ := json.Marshal(broker1)
	if !bytes.Equal(brokerBeforeJSON, broker1JSON) {
		t.Fatalf("baseline broker JSON not deterministic across fresh households")
	}

	if _, err := hBroker.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
		Payload: planning.EstateInstrument{
			ID:          "med-poa-broker-hidden",
			Kind:        planning.EstateInstrumentMedPOA,
			SubjectRefs: []planning.AssetRef{"entity:bob"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleAgent, EntityRef: "entity:alice", Priority: 1},
			},
		},
		EffectiveAt: "2025-06-01",
	}); err != nil {
		t.Fatalf("SaveEstateInstrument broker-hidden: %v", err)
	}
	if _, err := hBroker.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "doc-deed-cabin",
			Kind:          planning.DocumentKindDeed,
			Title:         "Cabin Deed",
			URI:           "file:///Users/alice/vault/cabin-deed.pdf",
			SHA256:        graphTestSHA2,
			EffectiveDate: "2025-06-01",
			VerifiedAt:    "2026-01-10T12:00:00Z",
			LinkedRefs:    []planning.AssetRef{"property:cabin"},
		},
		EffectiveAt: "2025-06-01",
	}); err != nil {
		t.Fatalf("SaveDocumentRef cabin deed: %v", err)
	}
	if _, err := hBroker.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
		Payload: planning.OwnershipEdge{
			AssetRef:       "property:cabin",
			CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alice"}},
			TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alice"}},
			FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
			Owners:         []planning.OwnershipShare{{EntityRef: "entity:alice", Bps: 10000}},
			Beneficiaries:  planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
			VerifiedAsOf:   "2026-01-15",
		},
		EffectiveAt: "2025-06-01",
	}); err != nil {
		t.Fatalf("SaveOwnershipEdge cabin: %v", err)
	}
	if _, err := hBroker.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
		Payload: planning.AdvisorContact{
			ID:         "adv-cpa-2",
			Role:       planning.AdvisorRoleCPA,
			Name:       "Hidden CPA",
			LinkedRefs: []planning.AssetRef{"entity:bob"},
		},
		EffectiveAt: "2025-06-01",
	}); err != nil {
		t.Fatalf("SaveAdvisorContact hidden cpa: %v", err)
	}

	broker2, err := hBroker.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              planning.ViewScopeInsuranceBroker,
		RealEstateMarketValues: marketValues,
	})
	if err != nil {
		t.Fatalf("Broker2: %v", err)
	}
	broker2JSON, _ := json.Marshal(broker2)
	if broker1.GraphDigest != broker2.GraphDigest || !bytes.Equal(broker1JSON, broker2JSON) {
		t.Fatalf("insurance_broker output changed after adding excluded med_poa/deed/ownership_edge/cpa records:\nbefore=%s\nafter=%s", broker1JSON, broker2JSON)
	}
}

func TestHouseholdGraphInsertionOrderInvariance(t *testing.T) {
	ctx := context.Background()
	hForward := seedFullWorkedCase3Household(t, false)
	hReverse := seedFullWorkedCase3Household(t, true)
	marketValues := map[string]planning.USD{"home": planning.USDFromCents(50_000_000)}

	for _, scope := range planning.AllViewScopes() {
		t.Run(string(scope), func(t *testing.T) {
			req := planning.HouseholdGraphRequest{
				AsOf:                   "2026-06-15",
				ViewScope:              scope,
				RealEstateMarketValues: marketValues,
			}
			resF, err := hForward.HouseholdGraph(ctx, req)
			if err != nil {
				t.Fatalf("forward(%q): %v", scope, err)
			}
			resR, err := hReverse.HouseholdGraph(ctx, req)
			if err != nil {
				t.Fatalf("reverse(%q): %v", scope, err)
			}
			if resF.GraphDigest != resR.GraphDigest {
				t.Fatalf("scope %q GraphDigest differs across insertion orders: %s != %s", scope, resF.GraphDigest, resR.GraphDigest)
			}
			rawF, _ := json.Marshal(resF)
			rawR, _ := json.Marshal(resR)
			if !bytes.Equal(rawF, rawR) {
				t.Fatalf("scope %q JSON differs across reversed insertion order:\nforward=%s\nreverse=%s", scope, rawF, rawR)
			}
		})
	}
}

func TestHouseholdGraphAsOfCutoffs(t *testing.T) {
	ctx := context.Background()
	h := graphNewHousehold(t)

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice"},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity alice: %v", err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "bob", Kind: planning.HouseholdEntityPerson, DisplayName: "Bob"},
		EffectiveAt: "2026-07-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity bob: %v", err)
	}
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:           "car",
			Kind:         planning.OtherAssetVehicle,
			Name:         "Sedan",
			ValuationUSD: graphUSDPtr(1_500_000),
			ValuedAsOf:   "2026-07-01",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset car: %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "doc-future",
			Kind:          planning.DocumentKindWill,
			Title:         "Future Will",
			URI:           "file:///vault/future-will.pdf",
			SHA256:        graphTestSHA1,
			EffectiveDate: "2026-07-01",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		EffectiveAt: "2026-07-01",
	}); err != nil {
		t.Fatalf("SaveDocumentRef future: %v", err)
	}

	// As of 2026-06-15: entity:bob and doc:doc-future must be absent;
	// other:car exists but its 2026-07-01 valuation is in the future -> Known=false.
	early, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("HouseholdGraph early: %v", err)
	}
	earlyNodes := make(map[string]planning.GraphNode, len(early.Nodes))
	for _, n := range early.Nodes {
		earlyNodes[n.ID] = n
	}
	if _, ok := earlyNodes["entity:alice"]; !ok {
		t.Fatalf("expected entity:alice at 2026-06-15")
	}
	if _, ok := earlyNodes["entity:bob"]; ok {
		t.Fatalf("entity:bob should not exist before 2026-07-01")
	}
	if _, ok := earlyNodes["doc:doc-future"]; ok {
		t.Fatalf("doc:doc-future should not exist before 2026-07-01")
	}
	carEarly, ok := earlyNodes["other:car"]
	if !ok || carEarly.Valuation == nil {
		t.Fatalf("expected other:car node with valuation at 2026-06-15")
	}
	if _, known := carEarly.Valuation.Value(); known {
		t.Fatalf("other:car valuation dated 2026-07-01 should be unknown at 2026-06-15")
	}
	if early.Completeness.Complete || !slices.Contains(early.Completeness.MissingInputs, "other:car") {
		t.Fatalf("expected other:car in early MissingInputs, got %+v", early.Completeness)
	}

	// As of 2026-07-15: entity:bob, doc:doc-future, and other:car valuation are all visible.
	later, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{AsOf: "2026-07-15"})
	if err != nil {
		t.Fatalf("HouseholdGraph later: %v", err)
	}
	laterNodes := make(map[string]planning.GraphNode, len(later.Nodes))
	for _, n := range later.Nodes {
		laterNodes[n.ID] = n
	}
	if _, ok := laterNodes["entity:bob"]; !ok {
		t.Fatalf("expected entity:bob at 2026-07-15")
	}
	if _, ok := laterNodes["doc:doc-future"]; !ok {
		t.Fatalf("expected doc:doc-future at 2026-07-15")
	}
	carLater := laterNodes["other:car"]
	val, known := carLater.Valuation.Value()
	if !known || val.Cents() != 1_500_000 {
		t.Fatalf("other:car at 2026-07-15 = (%v, %v), want ($15000.00, true)", val, known)
	}
	if !later.Completeness.Complete || len(later.Completeness.MissingInputs) != 0 {
		t.Fatalf("expected Complete=true at 2026-07-15, got %+v", later.Completeness)
	}
}

func TestHouseholdGraphKnownZeroVsUnvaluedRealEstateAndOtherAssets(t *testing.T) {
	ctx := context.Background()
	h := graphNewHousehold(t)

	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             planning.USDFromCents(40_000_000),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:           "vehicle",
			Kind:         planning.OtherAssetVehicle,
			Name:         "Paid-Off Vehicle",
			ValuationUSD: graphUSDPtr(0),
			ValuedAsOf:   "2026-06-15",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset vehicle: %v", err)
	}
	// Hidden non-insurable unvalued asset (must NOT pollute insurance_broker MissingInputs).
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:   "private-co",
			Kind: planning.OtherAssetPrivateBusiness,
			Name: "Unvalued Private Co",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset private-co: %v", err)
	}

	// Case A: omit realEstateMarketValues -> home is Known=false (never $400,000 purchasePrice),
	// vehicle is Known=true Value=$0.00.
	unvaluedRes, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:      "2026-06-15",
		ViewScope: planning.ViewScopeSpouse,
	})
	if err != nil {
		t.Fatalf("HouseholdGraph unvalued: %v", err)
	}
	nodes := make(map[string]planning.GraphNode, len(unvaluedRes.Nodes))
	for _, n := range unvaluedRes.Nodes {
		nodes[n.ID] = n
	}
	homeNode := nodes["property:home"]
	if homeNode.Valuation == nil {
		t.Fatalf("property:home Valuation is nil, want non-nil unknown Balance")
	}
	if val, known := homeNode.Valuation.Value(); known {
		t.Fatalf("unvalued property:home unexpectedly Known=true with %v (must never substitute purchasePrice)", val)
	}
	vehNode := nodes["other:vehicle"]
	if vehNode.Valuation == nil {
		t.Fatalf("other:vehicle Valuation is nil")
	}
	if val, known := vehNode.Valuation.Value(); !known || val.Cents() != 0 {
		t.Fatalf("other:vehicle Valuation = (%v, %v), want ($0.00, true)", val, known)
	}
	if unvaluedRes.Completeness.Complete {
		t.Fatalf("expected Complete=false when property:home and other:private-co are unvalued")
	}
	wantMissing := []string{"other:private-co", "property:home"}
	if !reflect.DeepEqual(unvaluedRes.Completeness.MissingInputs, wantMissing) {
		t.Fatalf("MissingInputs = %v, want %v", unvaluedRes.Completeness.MissingInputs, wantMissing)
	}

	// Case B: supply realEstateMarketValues for home under insurance_broker ->
	// other:private-co is excluded by insurance_broker policy, so Completeness.Complete == true!
	brokerValued, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:      "2026-06-15",
		ViewScope: planning.ViewScopeInsuranceBroker,
		RealEstateMarketValues: map[string]planning.USD{
			"home": planning.USDFromCents(45_000_000),
		},
	})
	if err != nil {
		t.Fatalf("HouseholdGraph brokerValued: %v", err)
	}
	if !brokerValued.Completeness.Complete || len(brokerValued.Completeness.MissingInputs) != 0 {
		t.Fatalf("insurance_broker Completeness = %+v, want Complete=true (hidden private-co must not leak into MissingInputs)", brokerValued.Completeness)
	}
	brokerNodes := make(map[string]planning.GraphNode, len(brokerValued.Nodes))
	for _, n := range brokerValued.Nodes {
		brokerNodes[n.ID] = n
	}
	if val, known := brokerNodes["property:home"].Valuation.Value(); !known || val.Cents() != 45_000_000 {
		t.Fatalf("property:home Valuation = (%v, %v), want ($450000.00, true)", val, known)
	}
	if val, known := brokerNodes["other:vehicle"].Valuation.Value(); !known || val.Cents() != 0 {
		t.Fatalf("other:vehicle Valuation = (%v, %v), want ($0.00, true)", val, known)
	}

	// Case C: explicit $0.00 realEstateMarketValues renders Known=true Value=$0.00.
	zeroHome, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:      "2026-06-15",
		ViewScope: planning.ViewScopeInsuranceBroker,
		RealEstateMarketValues: map[string]planning.USD{
			"home": planning.USDFromCents(0),
		},
	})
	if err != nil {
		t.Fatalf("HouseholdGraph zeroHome: %v", err)
	}
	for _, n := range zeroHome.Nodes {
		if n.ID == "property:home" {
			val, known := n.Valuation.Value()
			if !known || val.Cents() != 0 {
				t.Fatalf("explicit $0.00 home Valuation = (%v, %v), want ($0.00, true)", val, known)
			}
		}
	}

	// Case D: unknown property in realEstateMarketValues fails with ErrInvalidInput:
	// ViewScopeFull preserves /realEstateMarketValues/<id>, while restricted scopes
	// truncate dynamic map keys to /realEstateMarketValues without echoing the ID.
	_, err = h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:      "2026-06-15",
		ViewScope: planning.ViewScopeFull,
		RealEstateMarketValues: map[string]planning.USD{
			"nonexistent": planning.USDFromCents(100_000),
		},
	})
	assertGraphInvalidPointer(t, err, "/realEstateMarketValues/nonexistent")

	_, err = h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:      "2026-06-15",
		ViewScope: planning.ViewScopeCPA,
		RealEstateMarketValues: map[string]planning.USD{
			"nonexistent": planning.USDFromCents(100_000),
		},
	})
	assertGraphInvalidPointer(t, err, "/realEstateMarketValues")
	if strings.Contains(err.Error(), "nonexistent") {
		t.Fatalf("restricted HouseholdGraph error leaked property ID: %q", err.Error())
	}
}

func TestHouseholdGraphSanitizesCorruptStorageErrors(t *testing.T) {
	ctx := context.Background()
	store := memory.New()
	h, err := planning.WithStore(store)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}

	// Inject a corrupt document revision containing a sensitive local URI canary.
	corruptPayload := []byte(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":{"id":"doc-bad","kind":"poa","poaType":"medical","title":"CANARY_CORRUPT_TITLE","uri":"file:///Users/alice/CANARY_SECRET_PATH.pdf","sha256":"bad-sha","effectiveDate":"2026-01-01","linkedRefs":[]}}`)
	if err := store.Update(ctx, func(tx household.Writer) error {
		return tx.Put(household.Key{Collection: "v1/documentrefrev", Parts: []string{"doc-bad", storage.FormatRevisionKey(1)}}, corruptPayload)
	}); err != nil {
		t.Fatalf("inject corrupt revision: %v", err)
	}

	// Full scope returns an error; restricted scopes must fail closed and strip
	// all canary strings from the returned error message.
	if _, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:      "2026-06-15",
		ViewScope: planning.ViewScopeFull,
	}); err == nil {
		t.Fatalf("expected error on corrupt stored document revision under full scope")
	}

	for _, scope := range []planning.ViewScope{
		planning.ViewScopeSpouse,
		planning.ViewScopeCPA,
		planning.ViewScopeEstateAttorney,
		planning.ViewScopeInsuranceBroker,
		planning.ViewScopeExecutor,
	} {
		_, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
			AsOf:      "2026-06-15",
			ViewScope: scope,
		})
		if err == nil {
			t.Fatalf("scope %q unexpectedly succeeded on corrupt document revision", scope)
		}
		for _, canary := range []string{"CANARY_CORRUPT_TITLE", "CANARY_SECRET_PATH", "doc-bad", "file:///"} {
			if strings.Contains(err.Error(), canary) {
				t.Errorf("scope %q error leaked %q: %v", scope, canary, err)
			}
		}
	}
}

type countingReadOnlyStore struct {
	inner       household.Store
	viewCalls   int
	updateCalls int
}

func (s *countingReadOnlyStore) View(ctx context.Context, fn func(household.Reader) error) error {
	s.viewCalls++
	return s.inner.View(ctx, fn)
}

func (s *countingReadOnlyStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	s.updateCalls++
	return planning.ErrWriteNotPermitted
}

func (s *countingReadOnlyStore) Close() error { return nil }

func TestHouseholdGraphSingleReadOnlySnapshot(t *testing.T) {
	ctx := context.Background()
	mem := memory.New()
	rw, err := planning.WithStore(mem)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	if _, err := rw.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice"},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if _, err := rw.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             planning.USDFromCents(40_000_000),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}

	counter := &countingReadOnlyStore{inner: mem}
	ro, err := planning.WithReadOnlyStore(counter)
	if err != nil {
		t.Fatalf("WithReadOnlyStore: %v", err)
	}

	for _, scope := range planning.AllViewScopes() {
		counter.viewCalls = 0
		counter.updateCalls = 0
		res, err := ro.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
			AsOf:                   "2026-06-15",
			ViewScope:              scope,
			RealEstateMarketValues: map[string]planning.USD{"home": planning.USDFromCents(45_000_000)},
		})
		if err != nil {
			t.Fatalf("HouseholdGraph(%q) on read-only store: %v", scope, err)
		}
		if err := res.Validate(); err != nil {
			t.Fatalf("Validate(%q): %v", scope, err)
		}
		if counter.viewCalls != 1 {
			t.Fatalf("scope %q opened %d View transactions, want strictly 1", scope, counter.viewCalls)
		}
		if counter.updateCalls != 0 {
			t.Fatalf("scope %q attempted %d Update transactions, want 0", scope, counter.updateCalls)
		}
	}
}

func TestHouseholdGraphUmbrellaCoverageGapFlag(t *testing.T) {
	ctx := context.Background()
	h := graphNewHousehold(t)

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice"},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-brokerage",
			Name:        "Brokerage",
			Owners:      []string{"Alice"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(150_000_000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}

	for _, scope := range planning.AllViewScopes() {
		res, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
			AsOf:      "2026-06-15",
			ViewScope: scope,
		})
		if err != nil {
			t.Fatalf("HouseholdGraph(%q): %v", scope, err)
		}
		if err := res.Validate(); err != nil {
			t.Fatalf("Validate(%q): %v", scope, err)
		}
		var found *planning.GraphHealthFlag
		for i := range res.HealthFlags {
			if res.HealthFlags[i].Code == "umbrella_coverage_gap" {
				found = &res.HealthFlags[i]
				break
			}
		}
		wantPresent := planning.ScopeAllowsHealthFlagCategory(scope, string(planning.GraphFlagCategoryCoverage))
		if wantPresent && found == nil {
			t.Fatalf("scope %q expected umbrella_coverage_gap flag, got %+v", scope, res.HealthFlags)
		}
		if !wantPresent && found != nil {
			t.Fatalf("scope %q unexpectedly emitted umbrella_coverage_gap flag: %+v", scope, found)
		}
		if scope == planning.ViewScopeInsuranceBroker && found != nil {
			if strings.Contains(found.Message, "1500000") || strings.Contains(found.Message, "2000000") || strings.Contains(found.Message, "$") {
				t.Fatalf("insurance_broker umbrella_coverage_gap message leaked dollar amount: %q", found.Message)
			}
		}
	}
}
