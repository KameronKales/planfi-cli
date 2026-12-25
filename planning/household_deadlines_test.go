package planning

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household/memory"
)

const (
	deadlineTestDocSHA1 = "1111111111111111111111111111111111111111111111111111111111111111"
	deadlineTestDocSHA2 = "2222222222222222222222222222222222222222222222222222222222222222"
	deadlineTestDocSHA3 = "3333333333333333333333333333333333333333333333333333333333333333"
)

func deadlineBoolPtr(v bool) *bool        { return &v }
func deadlineIntPtr(v int) *int           { return &v }
func deadlineFloatPtr(v float64) *float64 { return &v }
func deadlineStrPtr(v string) *string     { return &v }

func mustDeadlineShareQty(t *testing.T, s string) ShareQuantity {
	t.Helper()
	q, err := ParseShareQuantity(s)
	if err != nil {
		t.Fatalf("ParseShareQuantity(%q): %v", s, err)
	}
	return q
}

func mustDeadlineUnitPrice(t *testing.T, s string) UnitPrice {
	t.Helper()
	p, err := ParseUnitPrice(s)
	if err != nil {
		t.Fatalf("ParseUnitPrice(%q): %v", s, err)
	}
	return p
}

func seedFullTenCategoryHousehold(t *testing.T, h *Household) {
	t.Helper()
	ctx := context.Background()

	// Entities: persons, trust, scheduled LLC, unscheduled LLC.
	for _, ent := range []HouseholdEntity{
		{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Example"},
		{ID: "sam", Kind: HouseholdEntityPerson, DisplayName: "Sam Example"},
		{ID: "pat", Kind: HouseholdEntityPerson, DisplayName: "Pat Example"},
		{ID: "family-trust-entity", Kind: HouseholdEntityTrust, DisplayName: "Example Family Trust"},
		{ID: "ops-llc", Kind: HouseholdEntityLLC, DisplayName: "Ops Holdings LLC"},
		{ID: "rental-llc", Kind: HouseholdEntityLLC, DisplayName: "Rental Properties LLC"},
	} {
		if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
			EffectiveAt: "2020-01-01",
			Payload:     ent,
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity(%s): %v", ent.ID, err)
		}
	}

	// Lender loan + prior 12-month property-tax escrow disbursement for cabin-1.
	if _, err := h.SaveLenderLoan(ctx, LenderLoan{
		ID:            "cabin-loan",
		Date:          "2024-01-01",
		Principal:     USDFromCents(20000000),
		OpeningEscrow: usdPtr(500000),
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	if _, err := h.RecordEscrowDisbursement(ctx, EscrowDisbursement{
		LoanID:   "cabin-loan",
		ID:       "cabin-tax-2025",
		Date:     "2025-11-10",
		Category: "property-tax",
		Amount:   USDFromCents(180000),
	}); err != nil {
		t.Fatalf("RecordEscrowDisbursement: %v", err)
	}

	// Real estate properties:
	// - home-1: covered by scheduled Budget property-tax entry linked via ObligationMeta
	// - cabin-1: covered by prior 12m escrow disbursement (projected, amount unknown)
	// - rental-1: unscheduled -> emits property_tax_schedule:property:rental-1
	for _, prop := range []RealEstateProperty{
		{
			ID:                        "home-1",
			Name:                      "Primary Home",
			Kind:                      "primary_residence",
			Owner:                     "alex",
			PurchaseDate:              "2020-05-01",
			PurchasePrice:             USDFromCents(45000000),
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2026-06-01",
		},
		{
			ID:                        "cabin-1",
			Name:                      "Mountain Cabin",
			Kind:                      "primary_residence",
			Owner:                     "alex",
			PurchaseDate:              "2024-01-01",
			PurchasePrice:             USDFromCents(30000000),
			PrimaryResidenceStartDate: "2024-01-01",
			PrimaryResidenceEndDate:   "2026-06-01",
			LenderLoanID:              "cabin-loan",
		},
		{
			ID:            "rental-1",
			Name:          "Oak Street Rental",
			Kind:          "rental",
			Owner:         "alex",
			PurchaseDate:  "2023-03-01",
			PurchasePrice: USDFromCents(35000000),
			LandValue:     USDFromCents(7000000),
			InServiceDate: "2023-03-15",
		},
	} {
		if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{Property: prop}); err != nil {
			t.Fatalf("SaveRealEstateProperty(%s): %v", prop.ID, err)
		}
	}

	// Budget bills, saved card, property-tax schedule, and LLC filing schedule.
	if _, err := h.SaveEntry(ctx, Entry{
		ID:        "rent-bill",
		Name:      "Studio Rent",
		Kind:      Expense,
		Category:  "housing",
		Frequency: Monthly,
		StartDate: "2026-06-01",
		EndDate:   "2026-08-31",
		Amount:    USDFromCents(250000),
	}, ""); err != nil {
		t.Fatalf("SaveEntry(rent-bill): %v", err)
	}
	if _, err := h.SaveEntry(ctx, Entry{
		ID:        "home-prop-tax",
		Name:      "Home County Property Tax",
		Kind:      Expense,
		Category:  "property-tax",
		Frequency: Annual,
		StartDate: "2026-10-15",
		Amount:    USDFromCents(320000),
		ObligationMeta: &RecurringObligationMeta{
			LinkedPropertyID: "home-1",
		},
	}, ""); err != nil {
		t.Fatalf("SaveEntry(home-prop-tax): %v", err)
	}
	if _, err := h.SaveEntry(ctx, Entry{
		ID:        "ops-llc-annual-report",
		Name:      "Ops LLC Annual Filing",
		Kind:      Expense,
		Category:  "llc-filing",
		Frequency: Annual,
		StartDate: "2026-09-01",
		Amount:    USDFromCents(30000),
	}, ""); err != nil {
		t.Fatalf("SaveEntry(ops-llc-annual-report): %v", err)
	}
	if _, err := h.SaveCard(ctx, SaveCardRequest{
		ID:         "card-1",
		Name:       "Rewards Visa",
		ClosingDay: 25,
		PaymentDay: 20,
	}); err != nil {
		t.Fatalf("SaveCard: %v", err)
	}
	// Explicit $0.00 statement for 2026-07 (known zero, not projected).
	if _, err := h.SaveCardStatement(ctx, SaveCardStatementRequest{
		CardID:       "card-1",
		PaymentMonth: "2026-07",
		Amount:       USDFromCents(0),
	}); err != nil {
		t.Fatalf("SaveCardStatement: %v", err)
	}

	// Investment accounts for RMD:
	// - ira-alex (owner alex, born 1953-06-10): $265,000 on 2025-12-31, updated to $280,000 on 2026-06-01
	// - k401-sam (owner sam, born 1954-06-10): $150,000 on 2025-12-31 (no 2026 RMD; first RBD 2028-04-01)
	// - ira-pat (owner pat, NO birth date): emits rmd_owner_birth_date:pat
	iraRev, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "ira-alex",
			Name:        "Alex Traditional IRA",
			Owners:      []string{"alex"},
			Institution: "Example Custody",
			Kind:        "traditional-ira",
			AsOf:        "2025-12-31",
			Balance:     KnownBalance(USDFromCents(26500000)),
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(ira-alex 2025): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Revision: iraRev.Revision,
		Account: InvestmentAccount{
			ID:          "ira-alex",
			Name:        "Alex Traditional IRA",
			Owners:      []string{"alex"},
			Institution: "Example Custody",
			Kind:        "traditional-ira",
			AsOf:        "2026-06-01",
			Balance:     KnownBalance(USDFromCents(28000000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(ira-alex 2026): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "k401-sam",
			Name:        "Sam 401k",
			Owners:      []string{"sam"},
			Institution: "Employer Plan",
			Kind:        "401k",
			AsOf:        "2025-12-31",
			Balance:     KnownBalance(USDFromCents(15000000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(k401-sam): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "ira-pat",
			Name:        "Pat Traditional IRA",
			Owners:      []string{"pat"},
			Institution: "Example Custody",
			Kind:        "traditional-ira",
			AsOf:        "2025-12-31",
			Balance:     KnownBalance(USDFromCents(9000000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(ira-pat): %v", err)
	}

	// Equity grants + dated quotes (including a future quote > asOf that must be ignored).
	if _, err := h.SaveQuotes(ctx, []QuoteObservation{
		{
			Symbol: "ACME",
			Price:  mustDeadlineUnitPrice(t, "125.50"),
			AsOf:   time.Date(2026, 6, 10, 20, 0, 0, 0, time.UTC),
			Source: "test",
		},
		{
			Symbol: "PRIV",
			Price:  mustDeadlineUnitPrice(t, "40.00"),
			AsOf:   time.Date(2026, 6, 20, 20, 0, 0, 0, time.UTC), // strictly after asOf=2026-06-15
			Source: "test",
		},
	}); err != nil {
		t.Fatalf("SaveQuotes: %v", err)
	}
	if _, err := h.SaveEquityGrant(ctx, SaveEquityGrantRequest{
		Grant: EquityGrant{
			ID:          "rsu-1",
			Kind:        "rsu",
			Symbol:      "ACME",
			Owner:       "alex",
			GrantDate:   "2025-01-15",
			TotalShares: mustDeadlineShareQty(t, "200"),
			VestingSchedule: []EquityVestTranche{
				{ID: "tr-1", VestDate: "2026-08-15", Shares: mustDeadlineShareQty(t, "100")},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(rsu-1): %v", err)
	}
	if _, err := h.SaveEquityGrant(ctx, SaveEquityGrantRequest{
		Grant: EquityGrant{
			ID:          "rsu-unquoted",
			Kind:        "rsu",
			Symbol:      "PRIV",
			Owner:       "alex",
			GrantDate:   "2025-01-15",
			TotalShares: mustDeadlineShareQty(t, "50"),
			VestingSchedule: []EquityVestTranche{
				{ID: "tr-1", VestDate: "2026-09-15", Shares: mustDeadlineShareQty(t, "50")},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(rsu-unquoted): %v", err)
	}
	strike := mustDeadlineUnitPrice(t, "50.00")
	if _, err := h.SaveEquityGrant(ctx, SaveEquityGrantRequest{
		Grant: EquityGrant{
			ID:             "iso-1",
			Kind:           "iso",
			Symbol:         "ACME",
			Owner:          "alex",
			GrantDate:      "2020-11-30",
			TotalShares:    mustDeadlineShareQty(t, "200"),
			StrikePrice:    &strike,
			ExpirationDate: "2026-11-30",
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(iso-1): %v", err)
	}

	// Insurance policy with direct renewal, projected renewal, and critical term_expiry.
	if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
		EffectiveAt: "2025-01-01",
		Payload: InsurancePolicy{
			ID:                "term-life-1",
			Kind:              InsurancePolicyTermLife,
			Carrier:           "Beacon Life",
			PolicyNumber:      "POL-SECRET-998877",
			EmployerSponsored: false,
			InsuredEntityID:   "alex",
			OwnerEntityID:     "alex",
			CoverageAmount:    USDFromCents(100000000),
			Deductible:        USDFromCents(0),
			AnnualPremium:     USDFromCents(120000),
			RenewalDate:       "2026-07-01",
			TermEndDate:       "2028-07-01",
		},
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}

	// Estate instrument + DocumentRefs (including sensitive local file:// URI) + AdvisorContact.
	if _, err := h.SaveEstateInstrument(ctx, SaveEstateInstrumentRequest{
		EffectiveAt: "2023-06-15",
		Payload: EstateInstrument{
			ID:          "family-trust",
			Kind:        EstateInstrumentRevocableTrust,
			SubjectRefs: []AssetRef{"entity:family-trust-entity"},
			Appointments: []EstateAppointment{
				{Role: EstateRoleGrantor, EntityRef: "entity:alex", Priority: 1},
				{Role: EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEstateInstrument: %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		EffectiveAt: "2023-06-15",
		Payload: DocumentRef{
			ID:            "trust-doc",
			Kind:          DocumentKindTrust,
			Title:         "Family Revocable Trust",
			URI:           "file:///Users/family/secret/trust.pdf",
			SHA256:        deadlineTestDocSHA1,
			EffectiveDate: "2023-06-15",
			ExpiresOn:     "2026-09-01",
			LinkedRefs:    []AssetRef{"entity:family-trust-entity"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(trust-doc): %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		EffectiveAt: "2022-05-01",
		Payload: DocumentRef{
			ID:            "will-doc",
			Kind:          DocumentKindWill,
			Title:         "Alex Last Will",
			URI:           "file:///Users/family/secret/will.pdf",
			SHA256:        deadlineTestDocSHA2,
			EffectiveDate: "2022-05-01",
			VerifiedAt:    "2023-05-01T12:00:00Z",
			LinkedRefs:    []AssetRef{"entity:alex"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(will-doc): %v", err)
	}
	if _, err := h.SaveAdvisorContact(ctx, SaveAdvisorContactRequest{
		EffectiveAt: "2023-06-15",
		Payload: AdvisorContact{
			ID:         "cpa-1",
			Role:       AdvisorRoleCPA,
			Name:       "Confidential CPA Partner",
			Firm:       "Private Tax LLP",
			Email:      "confidential.cpa@example.com",
			Phone:      "+1-555-0199",
			LinkedRefs: []AssetRef{"entity:alex"},
		},
	}); err != nil {
		t.Fatalf("SaveAdvisorContact: %v", err)
	}
}

func TestHouseholdDeadlinesAllTenCategoriesEndToEnd(t *testing.T) {
	ctx := context.Background()

	for _, backend := range openBalanceSheetStores(t) {
		t.Run(backend.name, func(t *testing.T) {
			h := backend.open(t)
			seedFullTenCategoryHousehold(t, h)

			res, err := h.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
				From:    "2026-01-01",
				Through: "2029-12-31",
				AsOf:    "2026-06-15",
				Owners: []RMDOwnerInput{
					{ID: "alex", BirthDate: "1953-06-10"},
					{ID: "sam", BirthDate: "1954-06-10"},
				},
			})
			if err != nil {
				t.Fatalf("HouseholdDeadlines: %v", err)
			}
			if err := res.Validate(); err != nil {
				t.Fatalf("result Validate() failed: %v", err)
			}

			// Strict JSON round-trip check & privacy invariant (zero URI/contact/policyNumber leakage).
			raw, err := json.Marshal(res)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			rawStr := string(raw)
			for _, forbidden := range []string{
				"file://",
				"/Users/family/secret/trust.pdf",
				"/Users/family/secret/will.pdf",
				"secret/trust",
				"Confidential CPA Partner",
				"Private Tax LLP",
				"confidential.cpa@example.com",
				"555-0199",
				"POL-SECRET-998877",
				deadlineTestDocSHA1,
				deadlineTestDocSHA2,
			} {
				if strings.Contains(rawStr, forbidden) {
					t.Fatalf("HouseholdDeadlines JSON leaked forbidden substring %q", forbidden)
				}
			}
			var decoded HouseholdDeadlinesResult
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("strict json.Unmarshal round-trip failed: %v", err)
			}

			// Verify completeness and exact non-fabrication missingInputs.
			wantMissing := []string{
				"llc_filing_schedule:entity:rental-llc",
				"property_tax_schedule:property:rental-1",
				"rmd_owner_birth_date:pat",
			}
			if res.Complete {
				t.Fatalf("Complete = true, want false when missingInputs=%v", res.MissingInputs)
			}
			if !slices.Equal(res.MissingInputs, wantMissing) {
				t.Fatalf("MissingInputs = %v, want %v", res.MissingInputs, wantMissing)
			}

			// All 10 canonical categories must be represented.
			gotCats := make(map[string]int, len(res.CountsByCategory))
			for _, cc := range res.CountsByCategory {
				gotCats[cc.Category] = cc.Count
			}
			for _, cat := range CanonicalDeadlineCategories() {
				if gotCats[cat] == 0 {
					t.Fatalf("expected >= 1 deadline in category %q, got 0 (counts=%v)", cat, res.CountsByCategory)
				}
			}

			byID := make(map[string]HouseholdDeadlineItem, len(res.Deadlines))
			for _, item := range res.Deadlines {
				if _, dup := byID[item.ID]; dup {
					t.Fatalf("duplicate deadline id %q", item.ID)
				}
				byID[item.ID] = item
			}

			// 1. budget_bill: rent-bill present; home-prop-tax & ops-llc-annual-report NOT duplicated here;
			//    card-1 2026-07 is known $0.00 (not projected), 2026-08 is unknown (projected).
			if item, ok := byID["budget-bill:rent-bill:2026-06-01"]; !ok {
				t.Fatal("missing budget-bill:rent-bill:2026-06-01")
			} else if v, known := item.Amount.Value(); !known || v.Cents() != 250000 || item.Status != DeadlineStatusOverdue || item.Severity != DeadlineSeverityCritical {
				t.Fatalf("unexpected rent-bill 2026-06-01: %+v", item)
			}
			for _, item := range res.Deadlines {
				if item.Category == DeadlineCategoryBudgetBill && (item.SourceID == "home-prop-tax" || item.SourceID == "ops-llc-annual-report") {
					t.Fatalf("property_tax or llc_filing entry duplicated in budget_bill: %+v", item)
				}
			}
			if cardJul, ok := byID["card-payment:card-1:2026-07-20"]; !ok {
				t.Fatal("missing card-payment:card-1:2026-07-20")
			} else if v, known := cardJul.Amount.Value(); !known || v.Cents() != 0 || cardJul.Projected {
				t.Fatalf("card-1 2026-07-20 should be known $0.00 non-projected, got %+v", cardJul)
			}
			if cardAug, ok := byID["card-payment:card-1:2026-08-20"]; !ok {
				t.Fatal("missing card-payment:card-1:2026-08-20")
			} else if _, known := cardAug.Amount.Value(); known || !cardAug.Projected {
				t.Fatalf("card-1 2026-08-20 should be unknown projected, got %+v", cardAug)
			}

			// 2. estimated_tax Worked Case 3 boundaries.
			if q2, ok := byID["estimated-tax:2026-q2"]; !ok || q2.DueDate != "2026-06-15" || q2.StatutoryDate != "" || q2.Status != DeadlineStatusDueToday {
				t.Fatalf("unexpected 2026 Q2 estimated tax: %+v", q2)
			}
			if q1_28, ok := byID["estimated-tax:2028-q1"]; !ok || q1_28.DueDate != "2028-04-18" || q1_28.StatutoryDate != "2028-04-15" {
				t.Fatalf("unexpected 2028 Q1 estimated tax: %+v", q1_28)
			}
			if q4_28, ok := byID["estimated-tax:2028-q4"]; !ok || q4_28.DueDate != "2029-01-16" || q4_28.StatutoryDate != "2029-01-15" {
				t.Fatalf("unexpected 2028 Q4 estimated tax: %+v", q4_28)
			}

			// 3. rmd Worked Case 3 boundaries.
			if rmd1, ok := byID["rmd:ira-alex:2026:first_year_rbd"]; !ok {
				t.Fatal("missing rmd:ira-alex:2026:first_year_rbd")
			} else if v, known := rmd1.Amount.Value(); !known || v.Cents() != 1000000 || rmd1.DueDate != "2027-04-01" || rmd1.Severity != DeadlineSeverityCritical {
				t.Fatalf("unexpected first_year_rbd for ira-alex: %+v", rmd1)
			}
			if rmd2, ok := byID["rmd:ira-alex:2027:annual_rmd"]; !ok {
				t.Fatal("missing rmd:ira-alex:2027:annual_rmd")
			} else if _, known := rmd2.Amount.Value(); known || rmd2.DueDate != "2027-12-31" {
				t.Fatalf("ira-alex 2027 annual_rmd should have unknown amount (2026-12-31 > asOf), got %+v", rmd2)
			}
			// Sam (born 1954-06-10): ZERO 2026 RMD; first RBD is 2028-04-01 (for 2027).
			if _, has2026 := byID["rmd:k401-sam:2026:first_year_rbd"]; has2026 {
				t.Fatal("owner born 1954-06-10 must not have a 2026 RMD")
			}
			if samRBD, ok := byID["rmd:k401-sam:2027:first_year_rbd"]; !ok || samRBD.DueDate != "2028-04-01" {
				t.Fatalf("expected k401-sam first RBD 2028-04-01, got %+v", samRBD)
			}
			// Pat (missing birth date): ZERO fabricated RMD items.
			for _, item := range res.Deadlines {
				if item.Category == DeadlineCategoryRMD && item.SourceID == "ira-pat" {
					t.Fatalf("unexpected fabricated RMD for missing-DOB account ira-pat: %+v", item)
				}
			}

			// 4. equity_vesting: quoted RSU ($12,550.00), unquoted RSU (unknown; future quote ignored), critical ISO expiration ($15,100.00).
			if rsu, ok := byID["equity-vesting:rsu-1:tr-1"]; !ok {
				t.Fatal("missing equity-vesting:rsu-1:tr-1")
			} else if v, known := rsu.Amount.Value(); !known || v.Cents() != 1255000 || rsu.DueDate != "2026-08-15" {
				t.Fatalf("unexpected rsu-1 tranche: %+v", rsu)
			}
			if unq, ok := byID["equity-vesting:rsu-unquoted:tr-1"]; !ok {
				t.Fatal("missing equity-vesting:rsu-unquoted:tr-1")
			} else if _, known := unq.Amount.Value(); known {
				t.Fatalf("rsu-unquoted must ignore quote after asOf, got %+v", unq)
			}
			if isoExp, ok := byID["equity-option-expiration:iso-1:2026-11-30"]; !ok {
				t.Fatal("missing equity-option-expiration:iso-1:2026-11-30")
			} else if v, known := isoExp.Amount.Value(); !known || v.Cents() != 1510000 || isoExp.Subtype != DeadlineSubtypeOptionExpiration || isoExp.Severity != DeadlineSeverityCritical {
				t.Fatalf("unexpected ISO expiration: %+v", isoExp)
			}

			// 5. open_enrollment: ACA Dec 15 / Jan 15 + Medicare AEP Dec 7 (alex >= 64).
			if _, ok := byID["open-enrollment:aca-jan1-cutoff:2027"]; !ok {
				t.Fatal("missing ACA 2027 Jan 1 cutoff")
			}
			if _, ok := byID["open-enrollment:aca-final-close:2027"]; !ok {
				t.Fatal("missing ACA 2027 final close")
			}
			if _, ok := byID["open-enrollment:medicare-aep:2026"]; !ok {
				t.Fatal("missing Medicare AEP 2026")
			}

			// 6. insurance_renewal: direct 2026-07-01, projected 2027-07-01, no renewal on/after 2028-07-01, critical term_expiry 2028-07-01.
			if r26, ok := byID["insurance-renewal:term-life-1:2026-07-01"]; !ok || r26.Projected {
				t.Fatalf("expected direct non-projected renewal on 2026-07-01, got %+v", r26)
			} else if v, known := r26.Amount.Value(); !known || v.Cents() != 120000 {
				t.Fatalf("expected $1,200.00 annual premium, got %+v", r26)
			}
			if r27, ok := byID["insurance-renewal:term-life-1:2027-07-01"]; !ok || !r27.Projected {
				t.Fatalf("expected projected annual renewal on 2027-07-01, got %+v", r27)
			}
			if _, bad := byID["insurance-renewal:term-life-1:2028-07-01"]; bad {
				t.Fatal("must not project renewal on or after TermEndDate 2028-07-01")
			}
			if te, ok := byID["insurance-term-expiry:term-life-1:2028-07-01"]; !ok {
				t.Fatal("missing insurance-term-expiry:term-life-1:2028-07-01")
			} else if v, known := te.Amount.Value(); !known || v.Cents() != 100000000 || te.Subtype != DeadlineSubtypeTermExpiry || te.Severity != DeadlineSeverityCritical {
				t.Fatalf("unexpected term_expiry: %+v", te)
			}

			// 7. property_tax: scheduled home-1, escrow-projected cabin-1 (projected=true, unknown amount), zero fabricated rental-1.
			if pt, ok := byID["property-tax:budget:home-prop-tax:2026-10-15"]; !ok {
				t.Fatal("missing scheduled property_tax for home-1")
			} else if v, known := pt.Amount.Value(); !known || v.Cents() != 320000 || pt.Projected {
				t.Fatalf("unexpected scheduled property_tax: %+v", pt)
			}
			if ep, ok := byID["property-tax:escrow:cabin-1:cabin-tax-2025:2026-11-10"]; !ok {
				t.Fatal("missing escrow-projected property_tax for cabin-1")
			} else if _, known := ep.Amount.Value(); known || !ep.Projected {
				t.Fatalf("escrow-projected property_tax must have projected=true and unknown amount, got %+v", ep)
			}
			for _, item := range res.Deadlines {
				if item.Category == DeadlineCategoryPropertyTax && item.SourceID == "rental-1" {
					t.Fatalf("unexpected fabricated property_tax for unscheduled rental-1: %+v", item)
				}
			}

			// 8. llc_filing: scheduled ops-llc present, zero fabricated rental-llc.
			if lf, ok := byID["llc-filing:budget:ops-llc-annual-report:2026-09-01"]; !ok {
				t.Fatal("missing scheduled llc_filing for ops-llc")
			} else if v, known := lf.Amount.Value(); !known || v.Cents() != 30000 {
				t.Fatalf("unexpected llc_filing: %+v", lf)
			}

			// 9. document_expiration: trust-doc expires 2026-09-01 (upcoming).
			if de, ok := byID["document-expiration:trust-doc:2026-09-01"]; !ok {
				t.Fatal("missing document-expiration:trust-doc:2026-09-01")
			} else if de.Status != DeadlineStatusUpcoming || de.Subtype != "trust" {
				t.Fatalf("unexpected document_expiration: %+v", de)
			}

			// 10. estate_review:
			//     - family-trust instrument (effective 2023-06-15 + 3y = 2026-06-15 due_today)
			//     - will-doc (verified 2023-05-01 + 3y = 2026-05-01 overdue -> escalated critical!)
			if instRev, ok := byID["estate-review:instrument:family-trust:2026-06-15"]; !ok {
				t.Fatal("missing estate-review:instrument:family-trust:2026-06-15")
			} else if instRev.Status != DeadlineStatusDueToday || instRev.Severity != DeadlineSeverityInfo {
				t.Fatalf("unexpected family-trust review: %+v", instRev)
			}
			if willRev, ok := byID["estate-review:document:will-doc:2026-05-01"]; !ok {
				t.Fatal("missing estate-review:document:will-doc:2026-05-01")
			} else if willRev.Status != DeadlineStatusOverdue || willRev.Severity != DeadlineSeverityCritical {
				t.Fatalf("expected overdue will-doc review escalated to critical, got %+v", willRev)
			}
			// trust-doc expires 2026-09-01, so 2026-06-15 review is emitted while 2029-06-15 is NOT (post-expiry).
			if _, ok := byID["estate-review:document:trust-doc:2026-06-15"]; !ok {
				t.Fatal("missing estate-review:document:trust-doc:2026-06-15")
			}
			if _, postExpiry := byID["estate-review:document:trust-doc:2029-06-15"]; postExpiry {
				t.Fatal("must not emit estate_review for trust-doc after ExpiresOn 2026-09-01")
			}

			// Verify OverdueCount and CriticalCount are non-zero and accurate.
			if res.OverdueCount == 0 || res.CriticalCount == 0 {
				t.Fatalf("expected non-zero OverdueCount (%d) and CriticalCount (%d)", res.OverdueCount, res.CriticalCount)
			}

			// Verify same-day deterministic tie-breaking on 2026-06-15:
			// warning (estimated-tax:2026-q2) < info (estate-review:document:trust-doc < estate-review:instrument:family-trust).
			var june15IDs []string
			for _, item := range res.Deadlines {
				if item.DueDate == "2026-06-15" {
					june15IDs = append(june15IDs, item.ID)
				}
			}
			wantJune15 := []string{
				"estimated-tax:2026-q2",
				"estate-review:document:trust-doc:2026-06-15",
				"estate-review:instrument:family-trust:2026-06-15",
			}
			if !slices.Equal(june15IDs, wantJune15) {
				t.Fatalf("2026-06-15 same-day ordering = %v, want %v", june15IDs, wantJune15)
			}
		})
	}
}

func TestHouseholdDeadlinesCategoryFilteringAndStrictSubset(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	seedFullTenCategoryHousehold(t, h)

	baseReq := HouseholdDeadlinesRequest{
		From:    "2026-01-01",
		Through: "2027-12-31",
		AsOf:    "2026-06-15",
		Owners: []RMDOwnerInput{
			{ID: "alex", BirthDate: "1953-06-10"},
			{ID: "sam", BirthDate: "1954-06-10"},
		},
	}
	full, err := h.HouseholdDeadlines(ctx, baseReq)
	if err != nil {
		t.Fatalf("unfiltered HouseholdDeadlines: %v", err)
	}

	subsets := [][]string{
		{DeadlineCategoryBudgetBill},
		{DeadlineCategoryPropertyTax},
		{DeadlineCategoryLLCFiling},
		{DeadlineCategoryEstimatedTax, DeadlineCategoryRMD},
		{DeadlineCategoryDocumentExpiration, DeadlineCategoryEstateReview},
	}
	for _, cats := range subsets {
		req := baseReq
		req.Categories = cats
		sub, err := h.HouseholdDeadlines(ctx, req)
		if err != nil {
			t.Fatalf("HouseholdDeadlines(categories=%v): %v", cats, err)
		}
		if err := sub.Validate(); err != nil {
			t.Fatalf("subset Validate(categories=%v): %v", cats, err)
		}

		wantItems := make([]HouseholdDeadlineItem, 0)
		for _, item := range full.Deadlines {
			if slices.Contains(cats, item.Category) {
				wantItems = append(wantItems, item)
			}
		}
		if !slices.Equal(sub.Deadlines, wantItems) {
			t.Fatalf("categories=%v did not match strict subset of unfiltered result:\ngot  %d items\nwant %d items", cats, len(sub.Deadlines), len(wantItems))
		}
	}

	// Filtering to budget_bill alone must NOT emit RMD/property_tax/llc_filing missingInputs.
	reqOnlyBudget := baseReq
	reqOnlyBudget.Categories = []string{DeadlineCategoryBudgetBill}
	onlyBudget, err := h.HouseholdDeadlines(ctx, reqOnlyBudget)
	if err != nil {
		t.Fatalf("budget_bill-only: %v", err)
	}
	if !onlyBudget.Complete || len(onlyBudget.MissingInputs) != 0 {
		t.Fatalf("budget_bill-only should be complete with 0 missingInputs, got complete=%t missing=%v", onlyBudget.Complete, onlyBudget.MissingInputs)
	}
}

func TestHouseholdDeadlinesStatutoryDefaultsToggleAndScenarioIntegration(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	// 1. Empty household with includeStatutoryDefaults=false -> 0 deadlines, complete=true.
	emptyRes, err := h.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
		From:                     "2026-01-01",
		Through:                  "2026-12-31",
		IncludeStatutoryDefaults: deadlineBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("empty HouseholdDeadlines(includeStatutoryDefaults=false): %v", err)
	}
	if !emptyRes.Complete || emptyRes.Count != 0 || len(emptyRes.Deadlines) != 0 || len(emptyRes.MissingInputs) != 0 {
		t.Fatalf("unexpected empty result: %+v", emptyRes)
	}

	// 2. Unknown scenario returns ErrNotFound at /scenario.
	_, err = h.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
		From:     "2026-01-01",
		Through:  "2026-12-31",
		Scenario: "does-not-exist",
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing scenario, got %v", err)
	}
	if ptr, ok := InputPointer(err); !ok || ptr != "/scenario" {
		t.Fatalf("expected pointer /scenario, got (%q, %v)", ptr, ok)
	}

	// 3. Scenario supplying estimatedTax payments + owner birth date for RMD & Medicare AEP.
	plan := loadDeadlineSamplePlan(t)
	plan.EstimatedTax = &EstimatedTax{
		Enabled: deadlineBoolPtr(true),
		EstimatedPayments: []EstimatedTaxEstimatedPayments{
			{Date: "2026-06-15", Amount: USDFromCents(450000)},
			{Date: "2028-04-18", Amount: USDFromCents(500000)},
		},
	}
	empFormer := HouseholdBenefitsAccountsEmploymentKindFormer
	plan.HouseholdBenefits = &HouseholdBenefits{
		FirstCalendarYear:    2026,
		OrdinaryMarginalRate: deadlineFloatPtr(0.24),
		Accounts: []BenefitAccount{
			{
				ID:             "ira-scenario-owner",
				Kind:           HouseholdBenefitsAccountsKindKind401K,
				OwnerID:        "morgan",
				Employer:       deadlineStrPtr("Example Corp"),
				BirthDate:      "1953-03-20",
				OpeningBalance: USDFromCents(26500000),
				AnnualReturn:   0.05,
				Employment:     &empFormer,
			},
		},
	}
	if _, err := h.CreateScenario(ctx, "tax-plan", plan); err != nil {
		t.Fatalf("CreateScenario: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "k401-morgan",
			Name:        "Morgan 401k",
			Owners:      []string{"morgan"},
			Institution: "Plan Admin",
			Kind:        "401k",
			AsOf:        "2025-12-31",
			Balance:     KnownBalance(USDFromCents(30000000)),
			// $35,000 designated Roth excluded under SECURE 2.0 §325 -> $265,000 pretax -> $10,000.00 RMD!
			DesignatedRothBalance: usdPtr(3500000),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(k401-morgan): %v", err)
	}

	// With includeStatutoryDefaults=false + scenario:
	// - estimated_tax IS emitted (scenario has estimatedTax) with $4,500 on 2026 Q2, $5,000 on 2028 Q1, unknown on 2026 Q3
	// - open_enrollment is NOT emitted (includeStatutoryDefaults=false)
	// - rmd IS emitted using scenario birth date (1953-03-20) and exact pretax balance ($265,000 / 26.5 = $10,000.00)!
	scenRes, err := h.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
		From:                     "2026-01-01",
		Through:                  "2028-12-31",
		AsOf:                     "2026-06-01",
		Scenario:                 "tax-plan",
		IncludeStatutoryDefaults: deadlineBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("HouseholdDeadlines(scenario): %v", err)
	}
	if !scenRes.Complete {
		t.Fatalf("expected complete=true with scenario birth date, missing=%v", scenRes.MissingInputs)
	}
	byID := make(map[string]HouseholdDeadlineItem, len(scenRes.Deadlines))
	for _, item := range scenRes.Deadlines {
		byID[item.ID] = item
		if item.Category == DeadlineCategoryOpenEnrollment {
			t.Fatalf("open_enrollment must not be emitted when includeStatutoryDefaults=false: %+v", item)
		}
	}
	if q2, ok := byID["estimated-tax:2026-q2"]; !ok {
		t.Fatal("missing estimated-tax:2026-q2 from scenario")
	} else if v, known := q2.Amount.Value(); !known || v.Cents() != 450000 {
		t.Fatalf("expected $4,500.00 on 2026 Q2, got %+v", q2)
	}
	if q3, ok := byID["estimated-tax:2026-q3"]; !ok {
		t.Fatal("missing estimated-tax:2026-q3")
	} else if _, known := q3.Amount.Value(); known {
		t.Fatalf("expected unknown amount on unsupplied 2026 Q3, got %+v", q3)
	}
	if q1_28, ok := byID["estimated-tax:2028-q1"]; !ok {
		t.Fatal("missing estimated-tax:2028-q1")
	} else if v, known := q1_28.Amount.Value(); !known || v.Cents() != 500000 {
		t.Fatalf("expected $5,000.00 on shifted 2028-04-18 Q1, got %+v", q1_28)
	}
	if rmd, ok := byID["rmd:k401-morgan:2026:first_year_rbd"]; !ok {
		t.Fatal("missing rmd:k401-morgan:2026:first_year_rbd")
	} else if v, known := rmd.Amount.Value(); !known || v.Cents() != 1000000 || rmd.DueDate != "2027-04-01" {
		t.Fatalf("expected exact $10,000.00 pretax RMD after Roth exclusion, got %+v", rmd)
	}

	// 4. Active LLC alone triggers estimated_tax even when includeStatutoryDefaults=false and no scenario is passed.
	hLLC, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore(hLLC): %v", err)
	}
	t.Cleanup(func() { _ = hLLC.Close() })
	if _, err := hLLC.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2025-01-01",
		Payload:     HouseholdEntity{ID: "solo-llc", Kind: HouseholdEntityLLC, DisplayName: "Solo LLC"},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	llcRes, err := hLLC.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
		From:                     "2026-06-01",
		Through:                  "2026-12-31",
		IncludeStatutoryDefaults: deadlineBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("HouseholdDeadlines(active LLC): %v", err)
	}
	hasEstTax := false
	for _, item := range llcRes.Deadlines {
		if item.Category == DeadlineCategoryEstimatedTax {
			hasEstTax = true
			if _, known := item.Amount.Value(); known {
				t.Fatalf("estimated_tax without scenario should have unknown amount, got %+v", item)
			}
		}
		if item.Category == DeadlineCategoryOpenEnrollment {
			t.Fatalf("open_enrollment must not be emitted when includeStatutoryDefaults=false")
		}
	}
	if !hasEstTax {
		t.Fatal("active LLC must emit estimated_tax even with includeStatutoryDefaults=false")
	}
	if !slices.Equal(llcRes.MissingInputs, []string{"llc_filing_schedule:entity:solo-llc"}) {
		t.Fatalf("unexpected MissingInputs for unscheduled solo-llc: %v", llcRes.MissingInputs)
	}
}

func TestHouseholdDeadlinesBiTemporalArchiveLeapYearAndValidation(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	// Invalid request errors propagate with RFC 6901 pointers.
	if _, err := h.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
		From:    "2026-12-31",
		Through: "2026-01-01",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for from > through, got %v", err)
	} else if ptr, ok := InputPointer(err); !ok || ptr != "/through" {
		t.Fatalf("expected /through pointer, got (%q, %v)", ptr, ok)
	}
	if _, err := h.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
		From:    "2024-01-01",
		Through: "2029-01-02", // 1828 days > 1827 max
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for span > 1827 days, got %v", err)
	}

	// Leap-year estate review (2024-02-29 + 1y -> 2025-02-28, + 2y -> 2026-02-28, + 4y -> 2028-02-29)
	// AND tombstoned entity/document/policy excluded as of 2026-06-15.
	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2024-01-01",
		Payload:     HouseholdEntity{ID: "taylor", Kind: HouseholdEntityPerson, DisplayName: "Taylor Example"},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(taylor): %v", err)
	}
	llcEnv, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2024-01-01",
		Payload:     HouseholdEntity{ID: "closed-llc", Kind: HouseholdEntityLLC, DisplayName: "Closed LLC"},
	})
	if err != nil {
		t.Fatalf("SaveHouseholdEntity(closed-llc): %v", err)
	}
	if _, err := h.ArchiveHouseholdEntity(ctx, ArchiveHouseholdEntityRequest{
		ID:               "closed-llc",
		EffectiveAt:      "2026-03-01",
		ExpectedRevision: llcEnv.Revision,
	}); err != nil {
		t.Fatalf("ArchiveHouseholdEntity: %v", err)
	}

	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		EffectiveAt: "2024-02-29",
		Payload: DocumentRef{
			ID:            "leap-will",
			Kind:          DocumentKindWill,
			Title:         "Leap Day Will",
			URI:           "file:///Users/family/secret/leap-will.pdf",
			SHA256:        deadlineTestDocSHA3,
			EffectiveDate: "2024-02-29",
			LinkedRefs:    []AssetRef{"entity:taylor"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(leap-will): %v", err)
	}

	// Future document (effectiveDate 2026-08-01 > asOf 2026-06-15) must not appear as of 2026-06-15.
	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		EffectiveAt: "2026-08-01",
		Payload: DocumentRef{
			ID:            "future-doc",
			Kind:          DocumentKindPOA,
			POAType:       POATypeFinancial,
			Title:         "Future POA",
			URI:           "file:///Users/family/secret/future-poa.pdf",
			SHA256:        deadlineTestDocSHA1,
			EffectiveDate: "2026-08-01",
			ExpiresOn:     "2027-08-01",
			LinkedRefs:    []AssetRef{"entity:taylor"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(future-doc): %v", err)
	}

	// Stale escrow disbursement (> 12 months before asOf=2026-06-15) must NOT cover property tax.
	if _, err := h.SaveLenderLoan(ctx, LenderLoan{
		ID:            "old-loan",
		Date:          "2023-01-01",
		Principal:     USDFromCents(10000000),
		OpeningEscrow: usdPtr(300000),
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	if _, err := h.RecordEscrowDisbursement(ctx, EscrowDisbursement{
		LoanID:   "old-loan",
		ID:       "stale-tax-2024",
		Date:     "2024-11-15", // > 12 months before 2026-06-15
		Category: "property-tax",
		Amount:   USDFromCents(150000),
	}); err != nil {
		t.Fatalf("RecordEscrowDisbursement(stale): %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
		Property: RealEstateProperty{
			ID:                        "stale-escrow-home",
			Name:                      "Stale Escrow Home",
			Kind:                      "primary_residence",
			Owner:                     "taylor",
			PurchaseDate:              "2023-01-01",
			PurchasePrice:             USDFromCents(30000000),
			PrimaryResidenceStartDate: "2023-01-01",
			PrimaryResidenceEndDate:   "2026-06-01",
			LenderLoanID:              "old-loan",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}

	res, err := h.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
		From:                      "2026-01-01",
		Through:                   "2028-12-31",
		AsOf:                      "2026-06-15",
		IncludeStatutoryDefaults:  deadlineBoolPtr(false),
		EstateReviewIntervalYears: deadlineIntPtr(2),
	})
	if err != nil {
		t.Fatalf("HouseholdDeadlines: %v", err)
	}
	if err := res.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	// Tombstoned closed-llc must NOT emit llc_filing_schedule or estimated_tax.
	// Stale escrow home (> 12m disbursement) MUST emit property_tax_schedule:property:stale-escrow-home.
	if !slices.Equal(res.MissingInputs, []string{"property_tax_schedule:property:stale-escrow-home"}) {
		t.Fatalf("MissingInputs = %v, want [property_tax_schedule:property:stale-escrow-home]", res.MissingInputs)
	}

	byID := make(map[string]HouseholdDeadlineItem, len(res.Deadlines))
	for _, item := range res.Deadlines {
		byID[item.ID] = item
		if item.SourceID == "future-doc" {
			t.Fatalf("future-effective document leaked before asOf: %+v", item)
		}
		if item.Category == DeadlineCategoryEstimatedTax {
			t.Fatalf("tombstoned LLC must not trigger estimated_tax: %+v", item)
		}
	}
	if _, ok := byID["estate-review:document:leap-will:2026-02-28"]; !ok {
		t.Fatal("expected leap-day will 2-year review clamped to 2026-02-28")
	}
	if _, ok := byID["estate-review:document:leap-will:2028-02-29"]; !ok {
		t.Fatal("expected leap-day will 4-year review on 2028-02-29")
	}
}

func TestHouseholdDeadlinesCardChargedLLCFilingAndLinkedTaxRouting(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2025-01-01",
		Payload:     HouseholdEntity{ID: "card-llc", Kind: HouseholdEntityLLC, DisplayName: "Card LLC"},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if _, err := h.SaveCard(ctx, SaveCardRequest{
		ID:         "biz-card",
		Name:       "Business Card",
		ClosingDay: 20,
		PaymentDay: 15,
	}); err != nil {
		t.Fatalf("SaveCard: %v", err)
	}
	// Card-charged llc-filing entry is rolled into the card cycle (skipped by calendarFor),
	// so it must NOT silently suppress llc_filing_schedule:entity:card-llc.
	if _, err := h.SaveEntry(ctx, Entry{
		ID:        "card-llc-fee",
		Name:      "Card LLC Fee",
		Kind:      Expense,
		Category:  "llc-filing",
		Frequency: Monthly,
		CardID:    "biz-card",
		StartDate: "2026-06-01",
		Amount:    USDFromCents(10000),
	}, ""); err != nil {
		t.Fatalf("SaveEntry(card-llc-fee): %v", err)
	}

	if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
		Property: RealEstateProperty{
			ID:                        "condo-1",
			Name:                      "City Condo",
			Kind:                      "primary_residence",
			Owner:                     "alex",
			PurchaseDate:              "2024-01-01",
			PurchasePrice:             USDFromCents(30000000),
			PrimaryResidenceStartDate: "2024-01-01",
			PrimaryResidenceEndDate:   "2026-06-01",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	// Entry with generic "tax" category linked to condo-1 via ObligationMeta must route
	// exclusively to property_tax and never leak into budget_bill.
	if _, err := h.SaveEntry(ctx, Entry{
		ID:        "condo-local-tax",
		Name:      "Condo Local Tax",
		Kind:      Expense,
		Category:  "tax",
		Frequency: Annual,
		StartDate: "2026-09-15",
		Amount:    USDFromCents(210000),
		ObligationMeta: &RecurringObligationMeta{
			LinkedPropertyID: "condo-1",
		},
	}, ""); err != nil {
		t.Fatalf("SaveEntry(condo-local-tax): %v", err)
	}

	res, err := h.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
		From:                     "2026-06-01",
		Through:                  "2026-12-31",
		AsOf:                     "2026-06-01",
		IncludeStatutoryDefaults: deadlineBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("HouseholdDeadlines: %v", err)
	}
	if err := res.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !slices.Equal(res.MissingInputs, []string{"llc_filing_schedule:entity:card-llc"}) {
		t.Fatalf("MissingInputs = %v, want [llc_filing_schedule:entity:card-llc]", res.MissingInputs)
	}
	foundPropTax := false
	for _, item := range res.Deadlines {
		if item.SourceID == "condo-local-tax" {
			if item.Category != DeadlineCategoryPropertyTax {
				t.Fatalf("condo-local-tax routed to %q, want %q", item.Category, DeadlineCategoryPropertyTax)
			}
			foundPropTax = true
		}
	}
	if !foundPropTax {
		t.Fatal("expected condo-local-tax deadline in property_tax category")
	}

	budgetOnly, err := h.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
		From:                     "2026-06-01",
		Through:                  "2026-12-31",
		AsOf:                     "2026-06-01",
		Categories:               []string{DeadlineCategoryBudgetBill},
		IncludeStatutoryDefaults: deadlineBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("HouseholdDeadlines(budget_bill): %v", err)
	}
	for _, item := range budgetOnly.Deadlines {
		if item.SourceID == "condo-local-tax" {
			t.Fatalf("property-linked tax entry leaked into budget_bill: %+v", item)
		}
	}
}

func loadDeadlineSamplePlan(t *testing.T) Plan {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "examples", "plan.json"))
	if err != nil {
		t.Fatalf("read examples/plan.json: %v", err)
	}
	var p Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("unmarshal examples/plan.json: %v", err)
	}
	return p
}

func TestHouseholdDeadlinesWorkedCase5EstimatedTaxReconciliation(t *testing.T) {
	ctx := context.Background()

	runStore := func(t *testing.T, h *Household) {
		// 1. Backward compatibility: household WITHOUT TaxYearPosition omits paidAmount,
		// remainingAmount, and paymentStatus on all federal estimated-tax deadlines.
		baseRes, err := h.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
			From:       "2026-01-01",
			Through:    "2027-01-31",
			AsOf:       "2026-06-20",
			Categories: []string{DeadlineCategoryEstimatedTax},
		})
		if err != nil {
			t.Fatalf("HouseholdDeadlines(no taxYearPosition): %v", err)
		}
		if err := baseRes.Validate(); err != nil {
			t.Fatalf("Validate(base): %v", err)
		}
		baseRaw, err := json.Marshal(baseRes)
		if err != nil {
			t.Fatalf("Marshal(base): %v", err)
		}
		for _, field := range []string{`"paidAmount"`, `"remainingAmount"`, `"paymentStatus"`} {
			if strings.Contains(string(baseRaw), field) {
				t.Fatalf("without TaxYearPosition, JSON unexpectedly contained %s: %s", field, baseRaw)
			}
		}

		// 2. Worked Case 5: single, priorYearSafeHarbor ($120,000 AGI, $20,000 totalTax -> $5,000/qtr),
		// zero withholding, Q1 $5,000.00 paid 2026-04-14, Q2 $3,250.00 paid 2026-06-15, asOf 2026-06-20.
		posEnv, err := h.SaveTaxYearPosition(ctx, SaveTaxYearPositionRequest{
			EffectiveAt: "2026-01-15",
			Payload: TaxYearPosition{
				TaxYear:      2026,
				FilingStatus: TaxYearFilingStatusSingle,
				PriorYearSafeHarbor: &PriorYearSafeHarborAnchor{
					ReturnFiled: true,
					AGI:         USDFromCents(120_000_00),
					TotalTax:    USDFromCents(20_000_00),
				},
				EstimatedTaxPayments: []EstimatedTaxPaymentRecord{
					{
						ID:           "fed-q1",
						Jurisdiction: TaxJurisdictionFederal,
						Quarter:      1,
						PaymentDate:  "2026-04-14",
						Amount:       USDFromCents(5_000_00),
					},
					{
						ID:           "fed-q2",
						Jurisdiction: TaxJurisdictionFederal,
						Quarter:      2,
						PaymentDate:  "2026-06-15",
						Amount:       USDFromCents(3_250_00),
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("SaveTaxYearPosition(Worked Case 5): %v", err)
		}

		res, err := h.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
			From:       "2026-01-01",
			Through:    "2027-01-31",
			AsOf:       "2026-06-20",
			Categories: []string{DeadlineCategoryEstimatedTax},
		})
		if err != nil {
			t.Fatalf("HouseholdDeadlines(Worked Case 5): %v", err)
		}
		if err := res.Validate(); err != nil {
			t.Fatalf("Validate(Worked Case 5): %v", err)
		}
		// Strict JSON round-trip validation of reconciled result.
		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("Marshal(Worked Case 5): %v", err)
		}
		var roundTrip HouseholdDeadlinesResult
		if err := json.Unmarshal(raw, &roundTrip); err != nil {
			t.Fatalf("Unmarshal(Worked Case 5): %v", err)
		}

		byID := make(map[string]HouseholdDeadlineItem, len(res.Deadlines))
		for _, item := range res.Deadlines {
			byID[item.ID] = item
		}

		checkQuarter := func(id, wantStatus, wantPayStatus, wantSeverity string, wantTargetCents, wantPaidCents, wantRemCents int64) {
			t.Helper()
			item, ok := byID[id]
			if !ok {
				t.Fatalf("missing deadline %q in %v", id, byID)
			}
			if item.Status != wantStatus {
				t.Errorf("%s status = %q, want %q", id, item.Status, wantStatus)
			}
			if item.PaymentStatus != wantPayStatus {
				t.Errorf("%s paymentStatus = %q, want %q", id, item.PaymentStatus, wantPayStatus)
			}
			if item.Severity != wantSeverity {
				t.Errorf("%s severity = %q, want %q", id, item.Severity, wantSeverity)
			}
			amt, known := item.Amount.Value()
			if !known || amt.Cents() != wantTargetCents {
				t.Errorf("%s amount = (%v, %v), want %d cents", id, amt, known, wantTargetCents)
			}
			if item.PaidAmount == nil || item.PaidAmount.Cents() != wantPaidCents {
				t.Errorf("%s paidAmount = %v, want %d cents", id, item.PaidAmount, wantPaidCents)
			}
			if item.RemainingAmount == nil || item.RemainingAmount.Cents() != wantRemCents {
				t.Errorf("%s remainingAmount = %v, want %d cents", id, item.RemainingAmount, wantRemCents)
			}
		}

		checkQuarter("estimated-tax:2026-q1", DeadlineStatusOverdue, DeadlinePaymentStatusPaid, DeadlineSeverityInfo, 5_000_00, 5_000_00, 0)
		checkQuarter("estimated-tax:2026-q2", DeadlineStatusOverdue, DeadlinePaymentStatusPartial, DeadlineSeverityCritical, 5_000_00, 3_250_00, 1_750_00)
		checkQuarter("estimated-tax:2026-q3", DeadlineStatusUpcoming, DeadlinePaymentStatusUnpaid, DeadlineSeverityWarning, 5_000_00, 0, 5_000_00)
		checkQuarter("estimated-tax:2026-q4", DeadlineStatusUpcoming, DeadlinePaymentStatusUnpaid, DeadlineSeverityWarning, 5_000_00, 0, 5_000_00)

		// 2025 Q4 (due 2026-01-15) has NO active 2025 TaxYearPosition -> payment fields omitted.
		if q4Prev, ok := byID["estimated-tax:2025-q4"]; ok {
			if q4Prev.PaymentStatus != "" || q4Prev.PaidAmount != nil || q4Prev.RemainingAmount != nil {
				t.Fatalf("2025 Q4 without 2025 TaxYearPosition should omit payment fields: %+v", q4Prev)
			}
		}

		// Adjacent asOf cutoff (2026-06-14 excludes Q2 payment dated 2026-06-15).
		resBeforeQ2, err := h.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
			From:       "2026-01-01",
			Through:    "2027-01-31",
			AsOf:       "2026-06-14",
			Categories: []string{DeadlineCategoryEstimatedTax},
		})
		if err != nil {
			t.Fatalf("HouseholdDeadlines(2026-06-14): %v", err)
		}
		for _, item := range resBeforeQ2.Deadlines {
			if item.ID == "estimated-tax:2026-q2" {
				if item.Status != DeadlineStatusUpcoming || item.PaymentStatus != DeadlinePaymentStatusUnpaid ||
					item.Severity != DeadlineSeverityWarning || item.PaidAmount == nil || item.PaidAmount.Cents() != 0 ||
					item.RemainingAmount == nil || item.RemainingAmount.Cents() != 5_000_00 {
					t.Fatalf("2026-06-14 adjacent cutoff Q2 = %+v, want upcoming/unpaid/warning $0 paid/$5,000 remaining", item)
				}
			}
		}

		// 3. Non-divisible quarterly residual ceilDiv + federal withholding subtraction:
		// annualTarget $20,000.01 - withholding $10,000.00 = $10,000.01 -> ceilDiv(1000001, 4) = $2,500.01/qtr.
		posEnv2, err := h.SaveTaxYearPosition(ctx, SaveTaxYearPositionRequest{
			EffectiveAt:      "2026-06-20",
			ExpectedRevision: posEnv.Revision,
			Payload: TaxYearPosition{
				TaxYear:      2026,
				FilingStatus: TaxYearFilingStatusSingle,
				PriorYearSafeHarbor: &PriorYearSafeHarborAnchor{
					ReturnFiled: true,
					AGI:         USDFromCents(120_000_00),
					TotalTax:    USDFromCents(20_000_01),
				},
				WithholdingSnapshots: []TaxWithholdingSnapshot{
					{
						ID:           "w2-fed",
						Source:       TaxWithholdingSourceW2,
						Jurisdiction: TaxJurisdictionFederal,
						AsOf:         "2026-06-15",
						TaxWithheld:  USDFromCents(10_000_00),
					},
				},
				EstimatedTaxPayments: []EstimatedTaxPaymentRecord{
					{
						ID:           "fed-q1",
						Jurisdiction: TaxJurisdictionFederal,
						Quarter:      1,
						PaymentDate:  "2026-04-14",
						Amount:       USDFromCents(2_500_01),
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("SaveTaxYearPosition(ceilDiv): %v", err)
		}
		resCeil, err := h.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
			From:       "2026-01-01",
			Through:    "2027-01-31",
			AsOf:       "2026-06-20",
			Categories: []string{DeadlineCategoryEstimatedTax},
		})
		if err != nil {
			t.Fatalf("HouseholdDeadlines(ceilDiv): %v", err)
		}
		for _, item := range resCeil.Deadlines {
			if item.ID == "estimated-tax:2026-q1" {
				amt, ok := item.Amount.Value()
				if !ok || amt.Cents() != 2_500_01 || item.PaymentStatus != DeadlinePaymentStatusPaid || item.Severity != DeadlineSeverityInfo {
					t.Fatalf("ceilDiv Q1 = %+v, want target=$2,500.01 paid/info", item)
				}
			}
			if item.ID == "estimated-tax:2026-q3" {
				amt, ok := item.Amount.Value()
				if !ok || amt.Cents() != 2_500_01 || item.PaymentStatus != DeadlinePaymentStatusUnpaid || item.RemainingAmount.Cents() != 2_500_01 {
					t.Fatalf("ceilDiv Q3 = %+v, want target=$2,500.01 unpaid/$2,500.01 remaining", item)
				}
			}
		}

		// 4. Unknown-target control: active TaxYearPosition with NO priorYearSafeHarbor,
		// NO estimatedCurrentYearFederalTax, and NO scenario EstimatedTax, with Q1 $5,000.00 paid.
		if _, err := h.SaveTaxYearPosition(ctx, SaveTaxYearPositionRequest{
			EffectiveAt:      "2026-06-20",
			ExpectedRevision: posEnv2.Revision,
			Payload: TaxYearPosition{
				TaxYear: 2026,
				EstimatedTaxPayments: []EstimatedTaxPaymentRecord{
					{
						ID:           "fed-q1-unknown-target",
						Jurisdiction: TaxJurisdictionFederal,
						Quarter:      1,
						PaymentDate:  "2026-04-14",
						Amount:       USDFromCents(5_000_00),
					},
				},
			},
		}); err != nil {
			t.Fatalf("SaveTaxYearPosition(unknown target): %v", err)
		}

		resUnknown, err := h.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
			From:       "2026-01-01",
			Through:    "2027-01-31",
			AsOf:       "2026-06-20",
			Categories: []string{DeadlineCategoryEstimatedTax},
		})
		if err != nil {
			t.Fatalf("HouseholdDeadlines(unknown target): %v", err)
		}
		if err := resUnknown.Validate(); err != nil {
			t.Fatalf("Validate(unknown target): %v", err)
		}
		for _, item := range resUnknown.Deadlines {
			switch item.ID {
			case "estimated-tax:2026-q1":
				if _, known := item.Amount.Value(); known {
					t.Fatalf("unknown target Q1 fabricated known Amount: %+v", item.Amount)
				}
				if item.PaymentStatus != DeadlinePaymentStatusRecordedTargetUnknown {
					t.Fatalf("unknown target Q1 paymentStatus = %q, want recorded_target_unknown", item.PaymentStatus)
				}
				if item.PaidAmount == nil || item.PaidAmount.Cents() != 5_000_00 {
					t.Fatalf("unknown target Q1 paidAmount = %v, want $5,000.00", item.PaidAmount)
				}
				if item.RemainingAmount != nil {
					t.Fatalf("unknown target Q1 fabricated remainingAmount = %v, want nil", item.RemainingAmount)
				}
				if item.Status != DeadlineStatusOverdue || item.Severity != DeadlineSeverityCritical {
					t.Fatalf("unknown target Q1 status/severity = %q/%q, want overdue/critical", item.Status, item.Severity)
				}
			case "estimated-tax:2026-q2", "estimated-tax:2026-q3", "estimated-tax:2026-q4":
				if item.PaymentStatus != "" || item.PaidAmount != nil || item.RemainingAmount != nil {
					t.Fatalf("unknown target unpaid %s should omit payment fields, got %+v", item.ID, item)
				}
			}
		}

		// Negative validation controls on HouseholdDeadlineItem payment fields.
		for _, badJSON := range []string{
			`{"id":"x","category":"estimated_tax","dueDate":"2026-04-15","status":"overdue","severity":"critical","title":"T","amount":{"status":"unknown"},"paymentStatus":"bogus","paidAmount":{"currency":"USD","amount":"1.00"}}`,
			`{"id":"x","category":"estimated_tax","dueDate":"2026-04-15","status":"overdue","severity":"critical","title":"T","amount":{"status":"unknown"},"paymentStatus":"recorded_target_unknown","paidAmount":{"currency":"USD","amount":"1.00"},"remainingAmount":{"currency":"USD","amount":"0.00"}}`,
			`{"id":"x","category":"estimated_tax","dueDate":"2026-04-15","status":"overdue","severity":"critical","title":"T","amount":{"status":"unknown"},"paidAmount":{"currency":"USD","amount":"1.00"}}`,
			`{"id":"x","category":"estimated_tax","dueDate":"2026-04-15","status":"overdue","severity":"info","title":"T","amount":{"status":"known","value":{"currency":"USD","amount":"10.00"}},"paymentStatus":"paid","paidAmount":{"currency":"USD","amount":"10.00"},"remainingAmount":{"currency":"USD","amount":"1.00"}}`,
		} {
			var bad HouseholdDeadlineItem
			if err := json.Unmarshal([]byte(badJSON), &bad); err == nil {
				t.Errorf("expected UnmarshalJSON error for invalid deadline item: %s", badJSON)
			}
		}
	}

	t.Run("memory", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		runStore(t, h)
	})
	t.Run("sqlite", func(t *testing.T) {
		requireSQLite(t)
		h, err := Open(ctx, filepath.Join(t.TempDir(), "deadlines-wc5.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		runStore(t, h)
	})
}
