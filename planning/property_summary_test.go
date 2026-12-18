package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func openPropertySummaryStores() []struct {
	name string
	open func(t *testing.T) (*planning.Household, household.Store)
} {
	return []struct {
		name string
		open func(t *testing.T) (*planning.Household, household.Store)
	}{
		{"memory", func(t *testing.T) (*planning.Household, household.Store) {
			st := memory.New()
			h, err := planning.WithStore(st)
			if err != nil {
				t.Fatal(err)
			}
			return h, st
		}},
		{"sqlite", func(t *testing.T) (*planning.Household, household.Store) {
			requireSQLite(t)
			h, err := planning.Open(t.Context(), filepath.Join(t.TempDir(), "property-summary.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = h.Close() })
			return h, nil
		}},
	}
}

func boolPtr(v bool) *bool { return &v }

func sha256Hex(ch byte) string {
	return strings.Repeat(string(ch), 64)
}

type countingStore struct {
	household.Store
	views   atomic.Int64
	updates atomic.Int64
}

func (c *countingStore) View(ctx context.Context, fn func(household.Reader) error) error {
	c.views.Add(1)
	return c.Store.View(ctx, fn)
}

func (c *countingStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	c.updates.Add(1)
	return c.Store.Update(ctx, fn)
}

func seedEntity(t *testing.T, h *planning.Household, id string, kind planning.HouseholdEntityKind, displayName, effectiveAt string) {
	t.Helper()
	_, err := h.SaveHouseholdEntity(t.Context(), planning.SaveHouseholdEntityRequest{
		Payload: planning.HouseholdEntity{
			ID:          id,
			Kind:        kind,
			DisplayName: displayName,
		},
		EffectiveAt: effectiveAt,
	})
	if err != nil {
		t.Fatalf("SaveHouseholdEntity(%s): %v", id, err)
	}
}

func TestPropertySummaryCaseF4(t *testing.T) {
	for _, backend := range openPropertySummaryStores() {
		t.Run(backend.name, func(t *testing.T) {
			ctx := t.Context()
			h, _ := backend.open(t)

			// Seed entities for C1 titling and credit card holder metadata.
			seedEntity(t, h, "alex", planning.HouseholdEntityPerson, "Alex Rivera", "2024-01-01")
			seedEntity(t, h, "jordan", planning.HouseholdEntityPerson, "Jordan Rivera", "2024-01-01")
			seedEntity(t, h, "family-trust", planning.HouseholdEntityTrust, "Rivera Family Trust", "2024-01-01")

			// Create mtg-1 first (before linking to main-home).
			_, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:               "mtg-1",
				Date:             "2024-06-01",
				Principal:        usd(t, "400000.00"),
				OpeningEscrow:    usdPtr(t, "2400.00"),
				MonthlyPI:        usdPtr(t, "2398.20"),
				PMI:              &planning.MortgagePMIQuote{Monthly: usd(t, "125.00"), Months: 24},
				AutopayAccountID: "joint-checking",
			})
			if err != nil {
				t.Fatalf("SaveLenderLoan(mtg-1): %v", err)
			}

			// Create main-home with §121 positive costBasisAdjustmentUsd and lenderLoanId: "mtg-1".
			propRec, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID:                        "main-home",
					Name:                      "Main Residence",
					Kind:                      "primary_residence",
					Owner:                     "joint",
					PurchaseDate:              "2024-06-01",
					PurchasePrice:             usd(t, "500000.00"),
					ClosingCosts:              usd(t, "12500.00"),
					CapitalImprovements:       usd(t, "15000.00"),
					CostBasisAdjustmentUSD:    usdPtr(t, "3250.50"),
					PrimaryResidenceStartDate: "2024-06-01",
					PrimaryResidenceEndDate:   "2034-06-01",
					LenderLoanID:              "mtg-1",
				},
			})
			if err != nil {
				t.Fatalf("SaveRealEstateProperty(main-home): %v", err)
			}

			// Also set mtg-1.propertyId = "main-home" so BOTH directions point to each other.
			loans, err := h.ListLenderLoans(ctx, planning.ListLenderLoansRequest{})
			if err != nil || len(loans) != 1 {
				t.Fatalf("ListLenderLoans: %v len=%d", err, len(loans))
			}
			mtg := loans[0]
			mtg.PropertyID = "main-home"
			if _, err := h.SaveLenderLoan(ctx, mtg); err != nil {
				t.Fatalf("SaveLenderLoan bidirectional link: %v", err)
			}

			// Record 2026-05-01 mortgage payment from joint-checking ($500 P / $1,898.20 I / $600 E = -$2,998.20).
			post, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          "mtg-pay-2026-05",
				Destination: "joint-checking",
				Date:        "2026-05-01",
				Payee:       "Mortgage Servicer",
				Amount:      usd(t, "-2998.20"),
			})
			if err != nil {
				t.Fatalf("SaveManualPosting: %v", err)
			}
			if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				LoanID:      "mtg-1",
				Principal:   usd(t, "500.00"),
				Interest:    usd(t, "1898.20"),
				Escrow:      usdPtr(t, "600.00"),
				Destination: post.Destination,
				FITID:       post.FITID,
				Revision:    post.Revision,
			}); err != nil {
				t.Fatalf("RecordLoanPayment: %v", err)
			}

			// Save card "everyday" with autopayAccountId -> "joint-checking" and entity holders.
			if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
				ID:                       "everyday",
				Name:                     "Everyday Visa",
				ClosingDay:               20,
				PaymentDay:               15,
				AutopayAccountID:         "joint-checking",
				PrimaryHolderEntityRef:   "entity:alex",
				AuthorizedUserEntityRefs: []string{"entity:jordan"},
			}); err != nil {
				t.Fatalf("SaveCard(everyday): %v", err)
			}

			// Save F-4 recurring bills: electric ($149.99/mo via card:everyday), water ($100.01/qtr),
			// lawn ($45.00/wk), hoa ($600.00/yr), ended-gas (ended 2025-12-31), upcoming-snow (starts 2026-11-01).
			bills := []planning.Entry{
				{
					ID:        "electric",
					Name:      "City Electric",
					Kind:      planning.Expense,
					Category:  "utilities",
					Amount:    usd(t, "149.99"),
					Frequency: planning.Monthly,
					StartDate: "2024-06-01",
					CardID:    "everyday",
					ObligationMeta: &planning.RecurringObligationMeta{
						LinkedPropertyID:   "main-home",
						Provider:           "Metro Power",
						AccountNumberLast4: "4821",
						Autopay:            boolPtr(true),
						PaymentMethodRef:   "card:everyday",
						PortalURL:          "https://billing.example.com/power",
						Notes:              "Auto-billed to everyday card",
					},
				},
				{
					ID:        "water",
					Name:      "Municipal Water",
					Kind:      planning.Expense,
					Category:  "utilities",
					Amount:    usd(t, "100.01"),
					Frequency: planning.Quarterly,
					StartDate: "2024-06-01",
					ObligationMeta: &planning.RecurringObligationMeta{
						LinkedPropertyID: "main-home",
						Provider:         "City Water",
						Autopay:          boolPtr(true),
						PaymentMethodRef: "account:joint-checking",
					},
				},
				{
					ID:        "lawn",
					Name:      "Lawn Service",
					Kind:      planning.Expense,
					Category:  "maintenance",
					Amount:    usd(t, "45.00"),
					Frequency: planning.Weekly,
					StartDate: "2024-06-01",
					ObligationMeta: &planning.RecurringObligationMeta{
						LinkedPropertyID: "main-home",
						Provider:         "Green Lawn Co",
						Autopay:          boolPtr(true),
						PaymentMethodRef: "account:joint-checking",
					},
				},
				{
					ID:        "hoa",
					Name:      "Neighborhood HOA",
					Kind:      planning.Expense,
					Category:  "hoa",
					Amount:    usd(t, "600.00"),
					Frequency: planning.Annual,
					StartDate: "2024-06-01",
					ObligationMeta: &planning.RecurringObligationMeta{
						LinkedPropertyID: "main-home",
						Provider:         "Oakridge HOA",
						Autopay:          boolPtr(true),
						PaymentMethodRef: "account:declared-savings",
					},
				},
				{
					ID:        "ended-gas",
					Name:      "Old Gas Plan",
					Kind:      planning.Expense,
					Category:  "utilities",
					Amount:    usd(t, "80.00"),
					Frequency: planning.Monthly,
					StartDate: "2024-06-01",
					EndDate:   "2025-12-31",
					ObligationMeta: &planning.RecurringObligationMeta{
						LinkedPropertyID: "main-home",
						Provider:         "Legacy Gas",
					},
				},
				{
					ID:        "upcoming-snow",
					Name:      "Winter Snow Removal",
					Kind:      planning.Expense,
					Category:  "maintenance",
					Amount:    usd(t, "240.00"),
					Frequency: planning.Annual,
					StartDate: "2026-11-01",
					ObligationMeta: &planning.RecurringObligationMeta{
						LinkedPropertyID: "main-home",
						Provider:         "North Snow LLC",
					},
				},
			}
			for _, b := range bills {
				if _, err := h.SaveEntry(ctx, b, ""); err != nil {
					t.Fatalf("SaveEntry(%s): %v", b.ID, err)
				}
			}

			// Save C2 documents linked to property:main-home with distinctive local URIs that must NEVER leak.
			deedURI := "file:///vault/secret-local-folder/main-home-deed-2024.pdf"
			capImpURI := "file:///vault/secret-local-folder/roof-replacement-2025.pdf"
			policyURI := "file:///vault/secret-local-folder/homeowners-policy-2026.pdf"
			for _, doc := range []planning.DocumentRef{
				{
					ID:            "deed-main",
					Kind:          planning.DocumentKindDeed,
					Title:         "Recorded Grant Deed",
					URI:           deedURI,
					SHA256:        sha256Hex('a'),
					EffectiveDate: "2024-06-01",
					VerifiedAt:    "2024-06-05T12:00:00Z",
					LinkedRefs:    []planning.AssetRef{"property:main-home"},
				},
				{
					ID:            "imp-roof",
					Kind:          planning.DocumentKindCapitalImprovement,
					Title:         "2025 Standing Seam Roof Receipt",
					URI:           capImpURI,
					SHA256:        sha256Hex('b'),
					EffectiveDate: "2025-07-15",
					VerifiedAt:    "2025-07-20T18:30:00Z",
					LinkedRefs:    []planning.AssetRef{"property:main-home"},
				},
				{
					ID:            "pol-home",
					Kind:          planning.DocumentKindPolicyDec,
					Title:         "Homeowners Policy Declarations",
					URI:           policyURI,
					SHA256:        sha256Hex('c'),
					EffectiveDate: "2026-01-01",
					ExpiresOn:     "2027-01-01",
					VerifiedAt:    "2026-01-02T09:00:00Z",
					LinkedRefs:    []planning.AssetRef{"property:main-home"},
				},
			} {
				if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
					Payload:     doc,
					EffectiveAt: doc.EffectiveDate,
				}); err != nil {
					t.Fatalf("SaveDocumentRef(%s): %v", doc.ID, err)
				}
			}

			// Save C1 OwnershipEdge for property:main-home titled in family-trust.
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef: "property:main-home",
					CurrentTitling: planning.OwnershipTitle{
						Kind:       planning.OwnershipTitleTrust,
						HolderRefs: []planning.AssetRef{"entity:family-trust"},
					},
					TargetTitling: planning.OwnershipTitle{
						Kind:       planning.OwnershipTitleTrust,
						HolderRefs: []planning.AssetRef{"entity:family-trust"},
					},
					FundingStatus: planning.OwnershipFundingFunded,
					Owners: []planning.OwnershipShare{
						{EntityRef: "entity:family-trust", Bps: 10000},
					},
					Beneficiaries: planning.BeneficiaryDesignations{
						Applicability: planning.BeneficiaryApplicabilityNotApplicable,
					},
					VerifiedAsOf: "2026-01-15",
				},
				EffectiveAt: "2024-06-01",
			}); err != nil {
				t.Fatalf("SaveOwnershipEdge: %v", err)
			}

			// 1. Evaluate on 2026-05-15 (23 elapsed months from 2024-06-01 -> PMI still $125.00).
			resMay, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{
				AsOf:       "2026-05-15",
				PropertyID: "main-home",
			})
			if err != nil {
				t.Fatalf("PropertySummary(2026-05-15): %v", err)
			}
			if resMay.AsOf != "2026-05-15" || len(resMay.Properties) != 1 {
				t.Fatalf("unexpected header: asOf=%q len=%d", resMay.AsOf, len(resMay.Properties))
			}
			itemMay := resMay.Properties[0]

			// Property identity.
			if itemMay.Property.ID != "main-home" || itemMay.Property.Revision != propRec.Revision || itemMay.Property.Archived {
				t.Fatalf("unexpected property identity: %+v", itemMay.Property)
			}

			// Cost basis: 500000 + 12500 + 15000 + 3250.50 = 530750.50.
			if itemMay.CostBasis.AdjustedBasisUSD != usd(t, "530750.50") {
				t.Fatalf("adjustedBasisUsd = %s, want 530750.50", itemMay.CostBasis.AdjustedBasisUSD)
			}
			if itemMay.CostBasis.CostBasisAdjustmentUSD == nil || *itemMay.CostBasis.CostBasisAdjustmentUSD != usd(t, "3250.50") {
				t.Fatalf("costBasisAdjustmentUsd = %v, want 3250.50", itemMay.CostBasis.CostBasisAdjustmentUSD)
			}
			if itemMay.CostBasis.BasisAuditStatus != planning.PropertyBasisAuditDocumented {
				t.Fatalf("basisAuditStatus = %q, want documented", itemMay.CostBasis.BasisAuditStatus)
			}
			if len(itemMay.CostBasis.CapitalImprovementDocs) != 1 || itemMay.CostBasis.CapitalImprovementDocs[0].ID != "imp-roof" || itemMay.CostBasis.CapitalImprovementDocs[0].Status != "current" {
				t.Fatalf("unexpected capitalImprovementDocs: %+v", itemMay.CostBasis.CapitalImprovementDocs)
			}
			if len(itemMay.DeedDocs) != 1 || itemMay.DeedDocs[0].ID != "deed-main" || itemMay.DeedDocs[0].Status != "current" {
				t.Fatalf("unexpected deedDocs: %+v", itemMay.DeedDocs)
			}
			if len(itemMay.OtherLinkedDocs) != 1 || itemMay.OtherLinkedDocs[0].ID != "pol-home" || itemMay.OtherLinkedDocs[0].Status != "current" {
				t.Fatalf("unexpected otherLinkedDocs: %+v", itemMay.OtherLinkedDocs)
			}

			// Titling & resolved entities.
			if itemMay.Titling == nil || itemMay.Titling.FundingStatus != planning.OwnershipFundingFunded {
				t.Fatalf("unexpected titling: %+v", itemMay.Titling)
			}
			if len(itemMay.Titling.Entities) != 1 || itemMay.Titling.Entities[0].ID != "family-trust" || itemMay.Titling.Entities[0].DisplayName != "Rivera Family Trust" {
				t.Fatalf("unexpected titling entities: %+v", itemMay.Titling.Entities)
			}

			// Mortgage deduplication + balances + 23-month PMI = $125.00.
			if len(itemMay.Mortgages) != 1 {
				t.Fatalf("expected 1 deduplicated mortgage, got %d: %+v", len(itemMay.Mortgages), itemMay.Mortgages)
			}
			mMay := itemMay.Mortgages[0]
			if mMay.LoanID != "mtg-1" || mMay.Status != "open" || mMay.AutopayAccountStatus != "known" {
				t.Fatalf("unexpected mortgage header: %+v", mMay)
			}
			if mMay.RemainingDebtUSD == nil || *mMay.RemainingDebtUSD != usd(t, "399500.00") {
				t.Fatalf("remainingDebtUsd = %v, want 399500.00", mMay.RemainingDebtUSD)
			}
			if mMay.EscrowBalanceUSD == nil || *mMay.EscrowBalanceUSD != usd(t, "3000.00") {
				t.Fatalf("escrowBalanceUsd = %v, want 3000.00", mMay.EscrowBalanceUSD)
			}
			if mMay.MonthlyPIUSD == nil || *mMay.MonthlyPIUSD != usd(t, "2398.20") {
				t.Fatalf("monthlyPIUsd = %v, want 2398.20", mMay.MonthlyPIUSD)
			}
			if mMay.ActiveMonthlyPMIUSD == nil || *mMay.ActiveMonthlyPMIUSD != usd(t, "125.00") {
				t.Fatalf("activeMonthlyPMIUsd at 23m = %v, want 125.00", mMay.ActiveMonthlyPMIUSD)
			}
			if itemMay.TotalMortgageDebtUSD != usd(t, "399500.00") {
				t.Fatalf("totalMortgageDebtUsd = %s, want 399500.00", itemMay.TotalMortgageDebtUSD)
			}
			if itemMay.TotalEscrowBalanceUSD == nil || *itemMay.TotalEscrowBalanceUSD != usd(t, "3000.00") {
				t.Fatalf("totalEscrowBalanceUsd = %v, want 3000.00", itemMay.TotalEscrowBalanceUSD)
			}

			// Recurring bills & sum-then-divide run-rates:
			// active: electric ($1,799.88) + water ($400.04) + lawn ($2,340.00) + hoa ($600.00) = $5,139.92.
			// monthly equivalent: roundHalfAwayFromZero(513992, 12) = $428.33.
			if itemMay.RecurringCostSummary.ActiveBillCount != 4 {
				t.Fatalf("activeBillCount = %d, want 4", itemMay.RecurringCostSummary.ActiveBillCount)
			}
			if itemMay.RecurringCostSummary.AnnualizedRecurringBillsUSD != usd(t, "5139.92") {
				t.Fatalf("annualizedRecurringBillsUsd = %s, want 5139.92", itemMay.RecurringCostSummary.AnnualizedRecurringBillsUSD)
			}
			if itemMay.RecurringCostSummary.MonthlyEquivalentRecurringBillsUSD != usd(t, "428.33") {
				t.Fatalf("monthlyEquivalentRecurringBillsUsd = %s, want 428.33", itemMay.RecurringCostSummary.MonthlyEquivalentRecurringBillsUSD)
			}
			// Check category breakdown: hoa ($600.00 / $50.00), maintenance ($2,340.00 / $195.00), utilities ($2,199.92 / $183.33).
			if len(itemMay.RecurringCostSummary.CategoryBreakdown) != 3 {
				t.Fatalf("categoryBreakdown len = %d, want 3: %+v", len(itemMay.RecurringCostSummary.CategoryBreakdown), itemMay.RecurringCostSummary.CategoryBreakdown)
			}
			gotCats := itemMay.RecurringCostSummary.CategoryBreakdown
			if gotCats[0].Category != "hoa" || gotCats[0].AnnualizedUSD != usd(t, "600.00") || gotCats[0].MonthlyEquivalentUSD != usd(t, "50.00") ||
				gotCats[1].Category != "maintenance" || gotCats[1].AnnualizedUSD != usd(t, "2340.00") || gotCats[1].MonthlyEquivalentUSD != usd(t, "195.00") ||
				gotCats[2].Category != "utilities" || gotCats[2].BillCount != 2 || gotCats[2].AnnualizedUSD != usd(t, "2199.92") || gotCats[2].MonthlyEquivalentUSD != usd(t, "183.33") {
				t.Fatalf("unexpected categoryBreakdown: %+v", gotCats)
			}

			// Verify ended-gas and upcoming-snow statuses and electric transitive card -> account plumbing.
			billByID := make(map[string]planning.PropertyBillSummary, len(itemMay.RecurringBills))
			for _, b := range itemMay.RecurringBills {
				billByID[b.ID] = b
			}
			if billByID["ended-gas"].Status != "ended" || billByID["upcoming-snow"].Status != "upcoming" {
				t.Fatalf("unexpected bill statuses: ended-gas=%q upcoming-snow=%q", billByID["ended-gas"].Status, billByID["upcoming-snow"].Status)
			}
			elec := billByID["electric"]
			if elec.ResolvedCard == nil || elec.ResolvedCard.CardID != "everyday" ||
				elec.ResolvedCard.PrimaryHolderEntityRef != "entity:alex" ||
				!slices.Equal(elec.ResolvedCard.AuthorizedUserEntityRefs, []string{"entity:jordan"}) {
				t.Fatalf("unexpected electric resolvedCard: %+v", elec.ResolvedCard)
			}
			if elec.ResolvedPaymentAccount == nil || elec.ResolvedPaymentAccount.AccountID != "joint-checking" ||
				elec.ResolvedPaymentAccount.Status != "known" || elec.ResolvedPaymentAccount.ViaCardID != "everyday" {
				t.Fatalf("unexpected electric resolvedPaymentAccount: %+v", elec.ResolvedPaymentAccount)
			}

			// Deduplicated payment plumbing across active mortgages + active bills.
			if len(itemMay.PaymentPlumbing.Cards) != 1 || itemMay.PaymentPlumbing.Cards[0].CardID != "everyday" {
				t.Fatalf("unexpected paymentPlumbing.cards: %+v", itemMay.PaymentPlumbing.Cards)
			}
			if len(itemMay.PaymentPlumbing.Accounts) != 2 ||
				itemMay.PaymentPlumbing.Accounts[0].AccountID != "declared-savings" || itemMay.PaymentPlumbing.Accounts[0].Status != "declared_only" ||
				itemMay.PaymentPlumbing.Accounts[1].AccountID != "joint-checking" || itemMay.PaymentPlumbing.Accounts[1].Status != "known" {
				t.Fatalf("unexpected paymentPlumbing.accounts: %+v", itemMay.PaymentPlumbing.Accounts)
			}

			// Fully complete!
			if !itemMay.Completeness.Complete || len(itemMay.Completeness.Gaps) != 0 {
				t.Fatalf("expected complete=true with 0 gaps, got complete=%v gaps=%+v", itemMay.Completeness.Complete, itemMay.Completeness.Gaps)
			}

			// Zero URI leakage in marshaled JSON!
			rawJSON, err := json.Marshal(resMay)
			if err != nil {
				t.Fatalf("marshal PropertySummaryResult: %v", err)
			}
			jsonStr := string(rawJSON)
			for _, forbidden := range []string{"file:///", "secret-local-folder", "main-home-deed-2024.pdf", "roof-replacement-2025.pdf", "homeowners-policy-2026.pdf"} {
				if strings.Contains(jsonStr, forbidden) {
					t.Fatalf("raw DocumentRef URI leaked (%q) in PropertySummary JSON: %s", forbidden, jsonStr)
				}
			}

			// 2. Evaluate on 2026-06-15 (24 elapsed months from 2024-06-01 -> PMI drops to exact $0.00!).
			resJune, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{
				AsOf:       "2026-06-15",
				PropertyID: "main-home",
			})
			if err != nil {
				t.Fatalf("PropertySummary(2026-06-15): %v", err)
			}
			mJune := resJune.Properties[0].Mortgages[0]
			if mJune.ActiveMonthlyPMIUSD == nil || *mJune.ActiveMonthlyPMIUSD != usd(t, "0.00") {
				t.Fatalf("activeMonthlyPMIUsd at 24m = %v, want explicit $0.00", mJune.ActiveMonthlyPMIUSD)
			}
			juneJSON, err := json.Marshal(mJune)
			if err != nil {
				t.Fatalf("marshal mortgage: %v", err)
			}
			if !strings.Contains(string(juneJSON), `"activeMonthlyPMIUsd":{"currency":"USD","amount":"0.00"}`) {
				t.Fatalf("expected explicit $0.00 activeMonthlyPMIUsd in JSON, got %s", string(juneJSON))
			}

			// 3. Negative §1016 adjustment (-$2,000.00 -> $525,500.00) and explicit $0.00 preservation.
			propNeg := propRec.Property
			propNeg.CostBasisAdjustmentUSD = usdPtr(t, "-2000.00")
			propRec2, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: propNeg,
				Revision: propRec.Revision,
			})
			if err != nil {
				t.Fatalf("SaveRealEstateProperty negative adjustment: %v", err)
			}
			resNeg, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{
				AsOf:       "2026-06-15",
				PropertyID: "main-home",
			})
			if err != nil {
				t.Fatalf("PropertySummary negative adjustment: %v", err)
			}
			if resNeg.Properties[0].CostBasis.AdjustedBasisUSD != usd(t, "525500.00") {
				t.Fatalf("negative adjustedBasisUsd = %s, want 525500.00", resNeg.Properties[0].CostBasis.AdjustedBasisUSD)
			}
			// Excessive negative adjustment (-$600,000.00) must fail closed.
			propTooNeg := propRec2.Property
			propTooNeg.CostBasisAdjustmentUSD = usdPtr(t, "-600000.00")
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: propTooNeg,
				Revision: propRec2.Revision,
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for -$600,000.00 adjustment, got %v", err)
			}
			// Explicit $0.00 adjustment is preserved as non-nil $0.00.
			propZero := propRec2.Property
			propZero.CostBasisAdjustmentUSD = usdPtr(t, "0.00")
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: propZero,
				Revision: propRec2.Revision,
			}); err != nil {
				t.Fatalf("SaveRealEstateProperty explicit zero adjustment: %v", err)
			}
			resZero, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{
				AsOf:       "2026-06-15",
				PropertyID: "main-home",
			})
			if err != nil {
				t.Fatalf("PropertySummary explicit zero adjustment: %v", err)
			}
			if resZero.Properties[0].CostBasis.CostBasisAdjustmentUSD == nil || *resZero.Properties[0].CostBasis.CostBasisAdjustmentUSD != usd(t, "0.00") {
				t.Fatalf("expected explicit $0.00 costBasisAdjustmentUsd preserved, got %v", resZero.Properties[0].CostBasis.CostBasisAdjustmentUSD)
			}
			if resZero.Properties[0].CostBasis.AdjustedBasisUSD != usd(t, "527500.00") {
				t.Fatalf("adjustedBasisUsd with $0.00 adj = %s, want 527500.00", resZero.Properties[0].CostBasis.AdjustedBasisUSD)
			}
		})
	}
}

func TestPropertySummarySumThenDivideTrap(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "duplex",
			Name:                      "Duplex",
			Kind:                      "primary_residence",
			Owner:                     "self",
			PurchaseDate:              "2025-01-01",
			PurchasePrice:             usd(t, "300000.00"),
			PrimaryResidenceStartDate: "2025-01-01",
			PrimaryResidenceEndDate:   "2035-01-01",
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Two quarterly $100.01 bills: each annualized = $400.04 (per-bill monthly = $33.34 -> 2 * $33.34 = $66.68 WRONG).
	// Sum-then-divide: $800.08 / 12 = 80008 / 12 = 6667 rem 4 -> $66.67 EXACT.
	for _, id := range []string{"water-unit-a", "water-unit-b"} {
		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID:        id,
			Name:      "Quarterly Water " + id,
			Kind:      planning.Expense,
			Category:  "utilities",
			Amount:    usd(t, "100.01"),
			Frequency: planning.Quarterly,
			StartDate: "2025-01-01",
			ObligationMeta: &planning.RecurringObligationMeta{
				LinkedPropertyID: "duplex",
				Autopay:          boolPtr(true),
				PaymentMethodRef: "account:checking",
			},
		}, ""); err != nil {
			t.Fatal(err)
		}
	}

	res, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{
		AsOf:       "2026-06-15",
		PropertyID: "duplex",
	})
	if err != nil {
		t.Fatal(err)
	}
	sum := res.Properties[0].RecurringCostSummary
	if sum.AnnualizedRecurringBillsUSD != usd(t, "800.08") {
		t.Fatalf("annualized = %s, want 800.08", sum.AnnualizedRecurringBillsUSD)
	}
	if sum.MonthlyEquivalentRecurringBillsUSD != usd(t, "66.67") {
		t.Fatalf("monthlyEquivalent = %s, want 66.67 (not 66.68)", sum.MonthlyEquivalentRecurringBillsUSD)
	}
	if len(sum.CategoryBreakdown) != 1 || sum.CategoryBreakdown[0].MonthlyEquivalentUSD != usd(t, "66.67") {
		t.Fatalf("categoryBreakdown monthlyEquivalent = %+v, want 66.67", sum.CategoryBreakdown)
	}
}

func TestPropertySummaryCaseF5(t *testing.T) {
	for _, backend := range openPropertySummaryStores() {
		t.Run(backend.name, func(t *testing.T) {
			ctx := t.Context()
			h, _ := backend.open(t)

			// 1. Empty household returns [] cleanly.
			emptyRes, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{AsOf: "2026-06-15"})
			if err != nil {
				t.Fatalf("empty household PropertySummary: %v", err)
			}
			if emptyRes.Properties == nil || len(emptyRes.Properties) != 0 {
				t.Fatalf("expected non-nil empty properties slice, got %#v", emptyRes.Properties)
			}
			rawEmpty, err := json.Marshal(emptyRes)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(rawEmpty), `"properties":[]`) {
				t.Fatalf("expected JSON properties:[], got %s", string(rawEmpty))
			}

			// 2. Seed entities, fully documented main-home, and incomplete cabin.
			seedEntity(t, h, "alex", planning.HouseholdEntityPerson, "Alex Rivera", "2024-01-01")

			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID:                        "main-home",
					Name:                      "Main Home",
					Kind:                      "primary_residence",
					Owner:                     "alex",
					PurchaseDate:              "2024-01-01",
					PurchasePrice:             usd(t, "450000.00"),
					PrimaryResidenceStartDate: "2024-01-01",
					PrimaryResidenceEndDate:   "2034-01-01",
				},
			}); err != nil {
				t.Fatal(err)
			}
			cabinRec, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID:            "cabin",
					Name:          "Lake Cabin",
					Kind:          "rental",
					Owner:         "alex",
					PurchaseDate:  "2025-03-01",
					PurchasePrice: usd(t, "250000.00"),
					LandValue:     usd(t, "50000.00"),
					InServiceDate: "2025-04-01",
				},
			})
			if err != nil {
				t.Fatal(err)
			}

			// Document main-home completely: deed + ownership edge + autopay card + bill.
			if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload: planning.DocumentRef{
					ID:            "deed-main",
					Kind:          planning.DocumentKindDeed,
					Title:         "Main Home Deed",
					URI:           "file:///docs/main-deed.pdf",
					SHA256:        sha256Hex('1'),
					EffectiveDate: "2024-01-01",
					VerifiedAt:    "2024-01-10T00:00:00Z",
					LinkedRefs:    []planning.AssetRef{"property:main-home"},
				},
				EffectiveAt: "2024-01-01",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef: "property:main-home",
					CurrentTitling: planning.OwnershipTitle{
						Kind:       planning.OwnershipTitleIndividual,
						HolderRefs: []planning.AssetRef{"entity:alex"},
					},
					TargetTitling: planning.OwnershipTitle{
						Kind:       planning.OwnershipTitleIndividual,
						HolderRefs: []planning.AssetRef{"entity:alex"},
					},
					FundingStatus: planning.OwnershipFundingIntentionallyOutside,
					Owners:        []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
					Beneficiaries: planning.BeneficiaryDesignations{
						Applicability: planning.BeneficiaryApplicabilityNotApplicable,
					},
					VerifiedAsOf: "2026-01-01",
				},
				EffectiveAt: "2024-01-01",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
				ID:               "main-card",
				Name:             "Main Card",
				ClosingDay:       15,
				PaymentDay:       10,
				AutopayAccountID: "checking",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID:        "main-elec",
				Name:      "Main Electric",
				Kind:      planning.Expense,
				Category:  "utilities",
				Amount:    usd(t, "120.00"),
				Frequency: planning.Monthly,
				StartDate: "2024-01-01",
				CardID:    "main-card",
				ObligationMeta: &planning.RecurringObligationMeta{
					LinkedPropertyID: "main-home",
					Autopay:          boolPtr(true),
					PaymentMethodRef: "card:main-card",
				},
			}, ""); err != nil {
				t.Fatal(err)
			}

			// Cabin: no deed, no OwnershipEdge, card without autopayAccountId, and bill with autopay: nil.
			if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
				ID:         "cabin-card",
				Name:       "Cabin Card",
				ClosingDay: 18,
				PaymentDay: 12,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID:        "cabin-elec",
				Name:      "Cabin Electric",
				Kind:      planning.Expense,
				Category:  "utilities",
				Amount:    usd(t, "90.00"),
				Frequency: planning.Monthly,
				StartDate: "2025-04-01",
				CardID:    "cabin-card",
				ObligationMeta: &planning.RecurringObligationMeta{
					LinkedPropertyID: "cabin",
					Autopay:          boolPtr(true),
					PaymentMethodRef: "card:cabin-card",
				},
			}, ""); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID:        "cabin-water",
				Name:      "Cabin Water",
				Kind:      planning.Expense,
				Category:  "utilities",
				Amount:    usd(t, "60.00"),
				Frequency: planning.Quarterly,
				StartDate: "2025-04-01",
				ObligationMeta: &planning.RecurringObligationMeta{
					LinkedPropertyID: "cabin",
					Provider:         "Lake Water",
				},
			}, ""); err != nil {
				t.Fatal(err)
			}

			// List mode returns [cabin, main-home] in ascending ID order.
			listRes, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{AsOf: "2026-06-15"})
			if err != nil {
				t.Fatalf("PropertySummary list mode: %v", err)
			}
			if len(listRes.Properties) != 2 || listRes.Properties[0].Property.ID != "cabin" || listRes.Properties[1].Property.ID != "main-home" {
				t.Fatalf("expected [cabin, main-home], got %+v", []string{
					listRes.Properties[0].Property.ID, listRes.Properties[1].Property.ID,
				})
			}

			cabin := listRes.Properties[0]
			mainHome := listRes.Properties[1]

			// Main home is isolated and complete.
			if !mainHome.Completeness.Complete || len(mainHome.Completeness.Gaps) != 0 {
				t.Fatalf("main-home should be complete with 0 gaps, got %+v", mainHome.Completeness)
			}
			if len(mainHome.RecurringBills) != 1 || mainHome.RecurringBills[0].ID != "main-elec" {
				t.Fatalf("main-home bill isolation broken: %+v", mainHome.RecurringBills)
			}
			// Main home plumbing resolves card:main-card -> account:checking transitively with viaCardId.
			if len(mainHome.PaymentPlumbing.Accounts) != 1 ||
				mainHome.PaymentPlumbing.Accounts[0].AccountID != "checking" ||
				mainHome.PaymentPlumbing.Accounts[0].ViaCardID != "main-card" ||
				mainHome.PaymentPlumbing.Accounts[0].Status != "declared_only" {
				t.Fatalf("unexpected main-home transitive plumbing: %+v", mainHome.PaymentPlumbing)
			}

			// Cabin has exact sorted gaps: missing_card_autopay, missing_deed, missing_ownership_edge, unconfigured_bill_autopay.
			if cabin.Completeness.Complete {
				t.Fatalf("cabin should not be complete")
			}
			wantGaps := []struct {
				code    planning.PropertyGapCode
				subject string
			}{
				{planning.PropertyGapMissingCardAutopay, "card:cabin-card"},
				{planning.PropertyGapMissingDeed, "property:cabin"},
				{planning.PropertyGapMissingOwnershipEdge, "property:cabin"},
				{planning.PropertyGapUnconfiguredBillAutopay, "bill:cabin-water"},
			}
			if len(cabin.Completeness.Gaps) != len(wantGaps) {
				t.Fatalf("cabin gaps count = %d, want %d: %+v", len(cabin.Completeness.Gaps), len(wantGaps), cabin.Completeness.Gaps)
			}
			for i, w := range wantGaps {
				got := cabin.Completeness.Gaps[i]
				if got.Code != w.code || got.SubjectRef != w.subject {
					t.Fatalf("cabin gap[%d] = {%s, %s}, want {%s, %s}", i, got.Code, got.SubjectRef, w.code, w.subject)
				}
			}

			// Archive cabin and check list vs includeArchived vs explicit propertyId vs not_found.
			if _, err := h.ArchiveRealEstateProperty(ctx, "cabin", cabinRec.Revision); err != nil {
				t.Fatalf("ArchiveRealEstateProperty(cabin): %v", err)
			}
			activeOnly, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{AsOf: "2026-06-15"})
			if err != nil {
				t.Fatal(err)
			}
			if len(activeOnly.Properties) != 1 || activeOnly.Properties[0].Property.ID != "main-home" {
				t.Fatalf("active-only list expected [main-home], got %d items", len(activeOnly.Properties))
			}
			withArch, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{AsOf: "2026-06-15", IncludeArchived: true})
			if err != nil {
				t.Fatal(err)
			}
			if len(withArch.Properties) != 2 || !withArch.Properties[0].Property.Archived {
				t.Fatalf("includeArchived list expected [cabin(archived), main-home], got %+v", withArch.Properties)
			}
			explicitArch, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{AsOf: "2026-06-15", PropertyID: "cabin"})
			if err != nil {
				t.Fatalf("explicit archived lookup failed: %v", err)
			}
			if len(explicitArch.Properties) != 1 || explicitArch.Properties[0].Property.ID != "cabin" || !explicitArch.Properties[0].Property.Archived {
				t.Fatalf("explicit archived lookup mismatch: %+v", explicitArch.Properties)
			}
			if _, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{AsOf: "2026-06-15", PropertyID: "does-not-exist"}); !errors.Is(err, planning.ErrNotFound) || !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound for missing propertyId, got %v", err)
			}
		})
	}
}

func TestPropertySummaryAllTwelveGapsAndEscrowYTD(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}

	seedEntity(t, h, "alex", planning.HouseholdEntityPerson, "Alex Rivera", "2024-01-01")
	seedEntity(t, h, "rev-trust", planning.HouseholdEntityTrust, "Rivera Revocable Trust", "2024-01-01")

	// House A: exercises unverified_deed, pending_trust_retitling, unverified_title,
	// missing_improvement_receipts, missing_mortgage_autopay, archived_linked_loan,
	// loan_not_open_as_of, unconfigured_bill_autopay, missing_card_autopay, plus YTD escrow disbursements.
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "house-a",
			Name:                      "House A",
			Kind:                      "primary_residence",
			Owner:                     "alex",
			PurchaseDate:              "2024-01-01",
			PurchasePrice:             usd(t, "400000.00"),
			CapitalImprovements:       usd(t, "10000.00"),
			PrimaryResidenceStartDate: "2024-01-01",
			PrimaryResidenceEndDate:   "2034-01-01",
		},
	}); err != nil {
		t.Fatal(err)
	}
	// House B: exercises missing_deed, missing_ownership_edge, unverified_improvement_receipts,
	// manual-pay (autopay: false -> no gap), and autopay: true with no paymentMethodRef (-> unconfigured_bill_autopay).
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "house-b",
			Name:                      "House B",
			Kind:                      "primary_residence",
			Owner:                     "alex",
			PurchaseDate:              "2024-01-01",
			PurchasePrice:             usd(t, "300000.00"),
			CapitalImprovements:       usd(t, "5000.00"),
			PrimaryResidenceStartDate: "2024-01-01",
			PrimaryResidenceEndDate:   "2034-01-01",
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Unverified deed on house-a.
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "deed-a",
			Kind:          planning.DocumentKindDeed,
			Title:         "House A Deed",
			URI:           "file:///docs/deed-a.pdf",
			SHA256:        sha256Hex('2'),
			EffectiveDate: "2024-01-01",
			LinkedRefs:    []planning.AssetRef{"property:house-a"},
		},
		EffectiveAt: "2024-01-01",
	}); err != nil {
		t.Fatal(err)
	}
	// Unverified capital_improvement on house-b.
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "imp-b",
			Kind:          planning.DocumentKindCapitalImprovement,
			Title:         "House B HVAC Receipt",
			URI:           "file:///docs/imp-b.pdf",
			SHA256:        sha256Hex('3'),
			EffectiveDate: "2025-02-01",
			LinkedRefs:    []planning.AssetRef{"property:house-b"},
		},
		EffectiveAt: "2025-02-01",
	}); err != nil {
		t.Fatal(err)
	}

	// OwnershipEdge on house-a: pending trust retitling + unverified title (VerifiedAsOf empty).
	if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
		Payload: planning.OwnershipEdge{
			AssetRef: "property:house-a",
			CurrentTitling: planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleIndividual,
				HolderRefs: []planning.AssetRef{"entity:alex"},
			},
			TargetTitling: planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleTrust,
				HolderRefs: []planning.AssetRef{"entity:rev-trust"},
			},
			FundingStatus: planning.OwnershipFundingPending,
			Owners:        []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
			Beneficiaries: planning.BeneficiaryDesignations{
				Applicability: planning.BeneficiaryApplicabilityNotApplicable,
			},
		},
		EffectiveAt: "2024-01-01",
	}); err != nil {
		t.Fatal(err)
	}

	// Three loans on house-a:
	// 1) loan-open (no autopayAccountId -> missing_mortgage_autopay, with YTD escrow disbursements)
	// 2) loan-future (date 2026-08-01 > asOf 2026-06-15 -> loan_not_open_as_of)
	// 3) loan-old (archived -> archived_linked_loan)
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:            "loan-open",
		Date:          "2024-01-01",
		Principal:     usd(t, "250000.00"),
		OpeningEscrow: usdPtr(t, "10000.00"),
		PropertyID:    "house-a",
	}); err != nil {
		t.Fatal(err)
	}
	// Escrow disbursements across 2025, 2026 YTD, and 2026 post-asOf.
	for _, d := range []planning.EscrowDisbursement{
		{LoanID: "loan-open", ID: "tax-2025", Date: "2025-11-15", Category: "property-tax", Amount: usd(t, "2000.00")},
		{LoanID: "loan-open", ID: "tax-2026-h1", Date: "2026-03-01", Category: "property-tax", Amount: usd(t, "1500.00")},
		{LoanID: "loan-open", ID: "tax-2026-q2", Date: "2026-06-01", Category: "property-tax", Amount: usd(t, "1500.00")},
		{LoanID: "loan-open", ID: "ins-2026", Date: "2026-04-10", Category: "home-insurance", Amount: usd(t, "1200.00")},
		{LoanID: "loan-open", ID: "tax-2026-future", Date: "2026-10-01", Category: "property-tax", Amount: usd(t, "1500.00")},
	} {
		if _, err := h.RecordEscrowDisbursement(ctx, d); err != nil {
			t.Fatalf("RecordEscrowDisbursement(%s): %v", d.ID, err)
		}
	}

	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:            "loan-future",
		Date:          "2026-08-01",
		Principal:     usd(t, "50000.00"),
		OpeningEscrow: usdPtr(t, "500.00"),
		PMI:           &planning.MortgagePMIQuote{Monthly: usd(t, "50.00"), Months: 12},
		PropertyID:    "house-a",
	}); err != nil {
		t.Fatal(err)
	}

	oldLoan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:         "loan-old",
		Date:       "2024-01-01",
		Principal:  usd(t, "100000.00"),
		PropertyID: "house-a",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ArchiveLenderLoan(ctx, oldLoan.ID, oldLoan.Revision); err != nil {
		t.Fatal(err)
	}

	// Card without autopay shared by two active bills on house-a (must emit missing_card_autopay ONCE).
	if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
		ID:         "no-auto-card",
		Name:       "No Autopay Card",
		ClosingDay: 10,
		PaymentDay: 5,
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a-bill-1", "a-bill-2"} {
		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID:        id,
			Name:      "Bill " + id,
			Kind:      planning.Expense,
			Category:  "utilities",
			Amount:    usd(t, "50.00"),
			Frequency: planning.Monthly,
			StartDate: "2024-01-01",
			CardID:    "no-auto-card",
			ObligationMeta: &planning.RecurringObligationMeta{
				LinkedPropertyID: "house-a",
				Autopay:          boolPtr(true),
				PaymentMethodRef: "card:no-auto-card",
			},
		}, ""); err != nil {
			t.Fatal(err)
		}
	}

	// Bills on house-b: manual pay (autopay: false -> NO gap) and autopay: true without paymentMethodRef (-> gap).
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "b-manual",
		Name:      "Manual HOA",
		Kind:      planning.Expense,
		Category:  "hoa",
		Amount:    usd(t, "100.00"),
		Frequency: planning.Annual,
		StartDate: "2024-01-01",
		ObligationMeta: &planning.RecurringObligationMeta{
			LinkedPropertyID: "house-b",
			Autopay:          boolPtr(false),
		},
	}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "b-autopay-no-method",
		Name:      "Autopay Missing Ref",
		Kind:      planning.Expense,
		Category:  "utilities",
		Amount:    usd(t, "75.00"),
		Frequency: planning.Monthly,
		StartDate: "2024-01-01",
		ObligationMeta: &planning.RecurringObligationMeta{
			LinkedPropertyID: "house-b",
			Autopay:          boolPtr(true),
		},
	}, ""); err != nil {
		t.Fatal(err)
	}

	res, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("PropertySummary: %v", err)
	}
	if len(res.Properties) != 2 {
		t.Fatalf("expected 2 properties, got %d", len(res.Properties))
	}
	houseA := res.Properties[0]
	houseB := res.Properties[1]

	// Check house-a mortgages and YTD escrow disbursements.
	if len(houseA.Mortgages) != 3 {
		t.Fatalf("expected 3 mortgages on house-a, got %d", len(houseA.Mortgages))
	}
	// Sorted by loanId: loan-future, loan-old, loan-open.
	mFuture, mOld, mOpen := houseA.Mortgages[0], houseA.Mortgages[1], houseA.Mortgages[2]
	if mFuture.LoanID != "loan-future" || mFuture.Status != "not_open_as_of" || mFuture.RemainingDebtUSD != nil || mFuture.EscrowBalanceUSD != nil || mFuture.ActiveMonthlyPMIUSD != nil {
		t.Fatalf("unexpected loan-future: %+v", mFuture)
	}
	if mOld.LoanID != "loan-old" || mOld.Status != "archived" || !mOld.Archived {
		t.Fatalf("unexpected loan-old: %+v", mOld)
	}
	if mOpen.LoanID != "loan-open" || mOpen.Status != "open" || mOpen.AutopayAccountStatus != "unconfigured" {
		t.Fatalf("unexpected loan-open: %+v", mOpen)
	}
	// Escrow balance as of 2026-06-15: 10000 - 2000 (2025) - 1500 - 1500 - 1200 = $3,800.00 (future 2026-10-01 excluded).
	if mOpen.EscrowBalanceUSD == nil || *mOpen.EscrowBalanceUSD != usd(t, "3800.00") {
		t.Fatalf("loan-open escrowBalanceUsd = %v, want 3800.00", mOpen.EscrowBalanceUSD)
	}
	// YTD disbursements (2026 <= 2026-06-15): home-insurance (1, $1,200.00), property-tax (2, $3,000.00).
	if len(mOpen.EscrowDisbursementsYTD) != 2 ||
		mOpen.EscrowDisbursementsYTD[0].Category != "home-insurance" || mOpen.EscrowDisbursementsYTD[0].Count != 1 || mOpen.EscrowDisbursementsYTD[0].TotalUSD != usd(t, "1200.00") ||
		mOpen.EscrowDisbursementsYTD[1].Category != "property-tax" || mOpen.EscrowDisbursementsYTD[1].Count != 2 || mOpen.EscrowDisbursementsYTD[1].TotalUSD != usd(t, "3000.00") {
		t.Fatalf("unexpected escrowDisbursementsYtd: %+v", mOpen.EscrowDisbursementsYTD)
	}
	// Total debt & escrow exclude archived loan-old and future loan-future!
	if houseA.TotalMortgageDebtUSD != usd(t, "250000.00") {
		t.Fatalf("house-a totalMortgageDebtUsd = %s, want 250000.00", houseA.TotalMortgageDebtUSD)
	}
	if houseA.TotalEscrowBalanceUSD == nil || *houseA.TotalEscrowBalanceUSD != usd(t, "3800.00") {
		t.Fatalf("house-a totalEscrowBalanceUsd = %v, want 3800.00", houseA.TotalEscrowBalanceUSD)
	}

	// Basis audit statuses: house-a -> missing_receipts, house-b -> unverified_receipts.
	if houseA.CostBasis.BasisAuditStatus != planning.PropertyBasisAuditMissingReceipts {
		t.Fatalf("house-a basisAuditStatus = %q, want missing_receipts", houseA.CostBasis.BasisAuditStatus)
	}
	if houseB.CostBasis.BasisAuditStatus != planning.PropertyBasisAuditUnverifiedReceipts {
		t.Fatalf("house-b basisAuditStatus = %q, want unverified_receipts", houseB.CostBasis.BasisAuditStatus)
	}

	// Verify exact gap sets and that ALL 12 documented gap codes were exercised across house-a + house-b!
	seenCodes := make(map[planning.PropertyGapCode]int)
	for _, prop := range res.Properties {
		for i := 1; i < len(prop.Completeness.Gaps); i++ {
			a, b := prop.Completeness.Gaps[i-1], prop.Completeness.Gaps[i]
			if string(a.Code) > string(b.Code) || (a.Code == b.Code && a.SubjectRef > b.SubjectRef) {
				t.Fatalf("gaps not sorted by (code, subjectRef) on %s: %+v", prop.Property.ID, prop.Completeness.Gaps)
			}
		}
		for _, g := range prop.Completeness.Gaps {
			seenCodes[g.Code]++
		}
	}
	allTwelve := []planning.PropertyGapCode{
		planning.PropertyGapMissingDeed,
		planning.PropertyGapUnverifiedDeed,
		planning.PropertyGapMissingOwnershipEdge,
		planning.PropertyGapPendingTrustRetitling,
		planning.PropertyGapUnverifiedTitle,
		planning.PropertyGapMissingImprovementReceipts,
		planning.PropertyGapUnverifiedImprovementReceipts,
		planning.PropertyGapMissingMortgageAutopay,
		planning.PropertyGapUnconfiguredBillAutopay,
		planning.PropertyGapMissingCardAutopay,
		planning.PropertyGapArchivedLinkedLoan,
		planning.PropertyGapLoanNotOpenAsOf,
	}
	for _, code := range allTwelve {
		if seenCodes[code] != 1 {
			t.Fatalf("gap code %q count = %d, want 1 (all seen: %+v)", code, seenCodes[code], seenCodes)
		}
	}
	// Verify manual-pay bill b-manual did NOT emit unconfigured_bill_autopay.
	for _, g := range houseB.Completeness.Gaps {
		if g.SubjectRef == "bill:b-manual" {
			t.Fatalf("explicit manual-pay bill b-manual should not emit gap: %+v", g)
		}
	}
}

func TestPropertySummarySingleReadOnlySnapshotAndValidation(t *testing.T) {
	ctx := t.Context()
	base := memory.New()
	counted := &countingStore{Store: base}

	hWrite, err := planning.WithStore(counted)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hWrite.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home-1",
			Name:                      "Home 1",
			Kind:                      "primary_residence",
			Owner:                     "self",
			PurchaseDate:              "2025-01-01",
			PurchasePrice:             usd(t, "350000.00"),
			PrimaryResidenceStartDate: "2025-01-01",
			PrimaryResidenceEndDate:   "2035-01-01",
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Reset counters and execute PropertySummary on a read-only wrapped store.
	counted.views.Store(0)
	counted.updates.Store(0)

	hRO, err := planning.WithReadOnlyStore(counted)
	if err != nil {
		t.Fatal(err)
	}
	res, err := hRO.PropertySummary(ctx, planning.PropertySummaryRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("read-only PropertySummary failed: %v", err)
	}
	if gotViews, gotUpdates := counted.views.Load(), counted.updates.Load(); gotViews != 1 || gotUpdates != 0 {
		t.Fatalf("PropertySummary snapshot count = (views=%d, updates=%d), want (1, 0)", gotViews, gotUpdates)
	}

	// Strict JSON round-trip on PropertySummaryResult.
	encoded, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var decoded planning.PropertySummaryResult
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if decoded.AsOf != "2026-06-15" || len(decoded.Properties) != 1 || decoded.Properties[0].Property.ID != "home-1" {
		t.Fatalf("round-trip result mismatch: %+v", decoded)
	}

	// Strict request validation & JSON decoding errors.
	badJSON := []string{
		`{"asOf":"2026-06-15","unknownField":true}`,
		`{"asOf":"2026-06-15","propertyId":""}`,
		`{"asOf":"2026-06-15","propertyId":"   "}`,
		`{"asOf":"2026-06-15","propertyId":null}`,
	}
	for _, raw := range badJSON {
		var req planning.PropertySummaryRequest
		if err := json.Unmarshal([]byte(raw), &req); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput unmarshaling %s, got %v", raw, err)
		}
	}
	badReqs := []planning.PropertySummaryRequest{
		{AsOf: ""},
		{AsOf: "2026-02-30"},
		{AsOf: "1899-12-31"},
		{AsOf: "2200-01-01"},
		{AsOf: "2026-06-15", PropertyID: "INVALID_ID"},
	}
	for _, req := range badReqs {
		if _, err := hRO.PropertySummary(ctx, req); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for %+v, got %v", req, err)
		}
	}
}

func TestPropertySummaryBiTemporalAndMultiLoanBoundaries(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}

	seedEntity(t, h, "alex", planning.HouseholdEntityPerson, "Alex Rivera", "2024-01-01")

	// Known accounts: native CurrencyAccount "eur-cash" and active InvestmentAccount "cash-mgmt".
	// Archived InvestmentAccount "old-brokerage" must stay declared_only.
	if _, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
		Accounts: []planning.CurrencyAccount{
			{ID: "eur-cash", Date: "2024-01-01", Opening: planning.CurrencyAmount{Currency: "EUR", Amount: "1000.00"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "cash-mgmt",
			Name:        "Cash Management",
			Owners:      []string{"alex"},
			Institution: "Example Brokerage",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(usd(t, "10000.00")),
		},
	}); err != nil {
		t.Fatal(err)
	}
	oldBrk, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "old-brokerage",
			Name:        "Old Brokerage",
			Owners:      []string{"alex"},
			Institution: "Example Brokerage",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(usd(t, "0.00")),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ArchiveInvestmentAccount(ctx, oldBrk.Account.ID, oldBrk.Revision); err != nil {
		t.Fatal(err)
	}

	// Primary mortgage via property.lenderLoanId (openingEscrow = explicit $0.00).
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:               "mtg-primary",
		Date:             "2024-01-01",
		Principal:        usd(t, "300000.00"),
		OpeningEscrow:    usdPtr(t, "0.00"),
		AutopayAccountID: "cash-mgmt",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "townhouse",
			Name:                      "Townhouse",
			Kind:                      "primary_residence",
			Owner:                     "alex",
			PurchaseDate:              "2024-01-01",
			PurchasePrice:             usd(t, "420000.00"),
			PrimaryResidenceStartDate: "2024-01-01",
			PrimaryResidenceEndDate:   "2034-01-01",
			LenderLoanID:              "mtg-primary",
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Second loan linked via loan.propertyId only (no escrow, autopay via archived brokerage -> declared_only).
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:               "heloc-1",
		Date:             "2025-01-01",
		Principal:        usd(t, "45000.00"),
		PropertyID:       "townhouse",
		AutopayAccountID: "old-brokerage",
	}); err != nil {
		t.Fatal(err)
	}

	// Bill paid from native CurrencyAccount "eur-cash" (must resolve as "known").
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "th-hoa",
		Name:      "Townhouse HOA",
		Kind:      planning.Expense,
		Category:  "hoa",
		Amount:    usd(t, "200.00"),
		Frequency: planning.Monthly,
		StartDate: "2024-01-01",
		ObligationMeta: &planning.RecurringObligationMeta{
			LinkedPropertyID: "townhouse",
			Autopay:          boolPtr(true),
			PaymentMethodRef: "account:eur-cash",
		},
	}, ""); err != nil {
		t.Fatal(err)
	}

	// Deed with inclusive expiresOn = "2026-06-15" and verifiedAt = "2026-06-15T23:59:59Z".
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "deed-th",
			Kind:          planning.DocumentKindDeed,
			Title:         "Townhouse Deed",
			URI:           "file:///docs/deed-th.pdf",
			SHA256:        sha256Hex('4'),
			EffectiveDate: "2025-06-01",
			ExpiresOn:     "2026-06-15",
			VerifiedAt:    "2026-06-15T23:59:59Z",
			LinkedRefs:    []planning.AssetRef{"property:townhouse"},
		},
		EffectiveAt: "2025-06-01",
	}); err != nil {
		t.Fatal(err)
	}

	// OwnershipEdge effective 2025-06-01 with verifiedAsOf = "2026-06-15".
	if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
		Payload: planning.OwnershipEdge{
			AssetRef: "property:townhouse",
			CurrentTitling: planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleIndividual,
				HolderRefs: []planning.AssetRef{"entity:alex"},
			},
			TargetTitling: planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleIndividual,
				HolderRefs: []planning.AssetRef{"entity:alex"},
			},
			FundingStatus: planning.OwnershipFundingIntentionallyOutside,
			Owners:        []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
			Beneficiaries: planning.BeneficiaryDesignations{
				Applicability: planning.BeneficiaryApplicabilityNotApplicable,
			},
			VerifiedAsOf: "2026-06-15",
		},
		EffectiveAt: "2025-06-01",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. On 2026-06-15: deed is current (inclusive expiresOn & verifiedAt <= end of day), title verified, both loans open.
	onBoundary, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{AsOf: "2026-06-15", PropertyID: "townhouse"})
	if err != nil {
		t.Fatal(err)
	}
	item := onBoundary.Properties[0]
	if !item.Completeness.Complete {
		t.Fatalf("expected complete on 2026-06-15, got gaps: %+v", item.Completeness.Gaps)
	}
	if len(item.Mortgages) != 2 || item.Mortgages[0].LoanID != "heloc-1" || item.Mortgages[1].LoanID != "mtg-primary" {
		t.Fatalf("expected [heloc-1, mtg-primary], got %+v", item.Mortgages)
	}
	if item.Mortgages[0].AutopayAccountStatus != "declared_only" || item.Mortgages[1].AutopayAccountStatus != "known" {
		t.Fatalf("unexpected autopayAccountStatus: heloc=%q mtg=%q", item.Mortgages[0].AutopayAccountStatus, item.Mortgages[1].AutopayAccountStatus)
	}
	if item.TotalMortgageDebtUSD != usd(t, "345000.00") {
		t.Fatalf("totalMortgageDebtUsd = %s, want 345000.00", item.TotalMortgageDebtUSD)
	}
	if item.TotalEscrowBalanceUSD == nil || *item.TotalEscrowBalanceUSD != usd(t, "0.00") {
		t.Fatalf("expected observable $0.00 totalEscrowBalanceUsd, got %v", item.TotalEscrowBalanceUSD)
	}
	if item.RecurringBills[0].ResolvedPaymentAccount == nil || item.RecurringBills[0].ResolvedPaymentAccount.Status != "known" {
		t.Fatalf("expected eur-cash to resolve as known, got %+v", item.RecurringBills[0].ResolvedPaymentAccount)
	}

	// 2. On 2026-06-14: deed verifiedAt (2026-06-15) and title verifiedAsOf (2026-06-15) are both in the future!
	dayBefore, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{AsOf: "2026-06-14", PropertyID: "townhouse"})
	if err != nil {
		t.Fatal(err)
	}
	gotBefore := dayBefore.Properties[0].Completeness.Gaps
	if len(gotBefore) != 2 || gotBefore[0].Code != planning.PropertyGapUnverifiedDeed || gotBefore[1].Code != planning.PropertyGapUnverifiedTitle {
		t.Fatalf("expected [unverified_deed, unverified_title] on 2026-06-14, got %+v", gotBefore)
	}

	// 3. On 2026-06-16: deed expiresOn (2026-06-15) has passed -> expired -> missing_deed!
	dayAfter, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{AsOf: "2026-06-16", PropertyID: "townhouse"})
	if err != nil {
		t.Fatal(err)
	}
	if len(dayAfter.Properties[0].DeedDocs) != 1 || dayAfter.Properties[0].DeedDocs[0].Status != "expired" {
		t.Fatalf("expected expired deedDoc on 2026-06-16, got %+v", dayAfter.Properties[0].DeedDocs)
	}
	if len(dayAfter.Properties[0].Completeness.Gaps) != 1 || dayAfter.Properties[0].Completeness.Gaps[0].Code != planning.PropertyGapMissingDeed {
		t.Fatalf("expected [missing_deed] on 2026-06-16, got %+v", dayAfter.Properties[0].Completeness.Gaps)
	}

	// 4. On 2025-05-01: before deed effectiveDate and OwnershipEdge effectiveAt (both 2025-06-01).
	beforeEffective, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{AsOf: "2025-05-01", PropertyID: "townhouse"})
	if err != nil {
		t.Fatal(err)
	}
	if beforeEffective.Properties[0].Titling != nil {
		t.Fatalf("expected nil titling before OwnershipEdge effectiveAt, got %+v", beforeEffective.Properties[0].Titling)
	}
	gotEarly := beforeEffective.Properties[0].Completeness.Gaps
	if len(gotEarly) != 2 || gotEarly[0].Code != planning.PropertyGapMissingDeed || gotEarly[1].Code != planning.PropertyGapMissingOwnershipEdge {
		t.Fatalf("expected [missing_deed, missing_ownership_edge] on 2025-05-01, got %+v", gotEarly)
	}
}
