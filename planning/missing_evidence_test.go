package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"sync"
	"testing"
)

func mustDiscoverMissingEvidence(t *testing.T, h *Household, req DiscoverMissingEvidenceRequest) DiscoverMissingEvidenceResult {
	t.Helper()
	res, err := h.DiscoverMissingEvidence(context.Background(), req)
	if err != nil {
		t.Fatalf("DiscoverMissingEvidence(%+v): %v", req, err)
	}
	assertMissingEvidenceResultInvariants(t, res)
	return res
}

func assertMissingEvidenceResultInvariants(t *testing.T, res DiscoverMissingEvidenceResult) {
	t.Helper()
	if res.Items == nil {
		t.Fatalf("DiscoverMissingEvidenceResult.Items must be non-nil (want [] not null)")
	}
	wantComplete := len(res.Items) == 0
	if res.Complete != wantComplete {
		t.Fatalf("Complete = %v, want %v (len(Items) = %d)", res.Complete, wantComplete, len(res.Items))
	}
	if res.Summary.TotalItems != len(res.Items) {
		t.Fatalf("Summary.TotalItems = %d, want %d", res.Summary.TotalItems, len(res.Items))
	}
	sumCounts := res.Summary.MissingCount + res.Summary.UnverifiedCount + res.Summary.ConflictingCount + res.Summary.StaleCount
	if sumCounts != res.Summary.TotalItems {
		t.Fatalf("summary category sum (%d) != TotalItems (%d): %+v", sumCounts, res.Summary.TotalItems, res.Summary)
	}

	// Verify deterministic canonical sort order.
	sorted := slices.Clone(res.Items)
	SortMissingEvidenceItems(sorted)
	gotJSON, err := json.Marshal(res.Items)
	if err != nil {
		t.Fatalf("marshal items: %v", err)
	}
	sortedJSON, err := json.Marshal(sorted)
	if err != nil {
		t.Fatalf("marshal sorted items: %v", err)
	}
	if !bytes.Equal(gotJSON, sortedJSON) {
		t.Fatalf("items are not in canonical sort order:\ngot:  %s\nwant: %s", gotJSON, sortedJSON)
	}

	// Verify every item passes strict Validate() and round-trips strictly through JSON.
	humanCount := 0
	for i, item := range res.Items {
		if err := item.Validate(); err != nil {
			t.Fatalf("item[%d] (%s %s %s) failed Validate(): %v", i, item.TargetRef, item.FieldPath, item.Code, err)
		}
		if !slices.IsSorted(item.AffectedCalculations) {
			t.Fatalf("item[%d] affectedCalculations not sorted: %v", i, item.AffectedCalculations)
		}
		if item.RequiresHumanApproval {
			humanCount++
		}
	}
	if humanCount != res.Summary.HumanApprovalRequiredCount {
		t.Fatalf("HumanApprovalRequiredCount = %d, want %d", res.Summary.HumanApprovalRequiredCount, humanCount)
	}

	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var decoded DiscoverMissingEvidenceResult
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("strict UnmarshalJSON round-trip failed: %v\nraw: %s", err, raw)
	}
	if decoded.Complete != res.Complete || decoded.Summary != res.Summary || len(decoded.Items) != len(res.Items) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", decoded, res)
	}
}

func findMissingItem(res DiscoverMissingEvidenceResult, scope EvidenceScope, target EvidenceTargetRef, fieldPath string, code MissingEvidenceCode) (MissingEvidenceItem, bool) {
	for _, item := range res.Items {
		if item.Scope == scope && item.TargetRef == target && item.FieldPath == fieldPath && item.Code == code {
			return item, true
		}
	}
	return MissingEvidenceItem{}, false
}

func mustFindMissingItem(t *testing.T, res DiscoverMissingEvidenceResult, scope EvidenceScope, target EvidenceTargetRef, fieldPath string, code MissingEvidenceCode) MissingEvidenceItem {
	t.Helper()
	item, ok := findMissingItem(res, scope, target, fieldPath, code)
	if !ok {
		raw, _ := json.MarshalIndent(res.Items, "", "  ")
		t.Fatalf("missing expected item (scope=%s target=%s fieldPath=%s code=%s)\nactual items:\n%s", scope, target, fieldPath, code, raw)
	}
	return item
}

func mustSaveVerifiedEvidence(
	t *testing.T,
	h *Household,
	id string,
	target EvidenceTargetRef,
	fieldPath string,
	val EvidenceValue,
	effectiveDate string,
	verifiedByEntityID string,
	docRefID string,
) VersionedEnvelope[EvidenceRef] {
	t.Helper()
	quality := EvidenceQualityManualAttested
	method := EvidenceMethodManualEntry
	var loc *EvidenceLocator
	if docRefID != "" {
		quality = EvidenceQualityAuthoritativeObserved
		method = EvidenceMethodStructuredParser
		p1 := 1
		loc = &EvidenceLocator{PageStart: &p1, Section: "Verified"}
	}
	return saveTestEvidence(t, h, effectiveDate, EvidenceRef{
		ID:                 id,
		TargetRef:          target,
		FieldPath:          fieldPath,
		Value:              val,
		DocumentRefID:      docRefID,
		Locator:            loc,
		EffectiveDate:      effectiveDate,
		ObservedAt:         effectiveDate + "T12:00:00Z",
		ExtractionMethod:   method,
		QualityState:       quality,
		VerificationStatus: EvidenceVerificationVerified,
		VerifiedAt:         effectiveDate + "T12:05:00Z",
		VerifiedByEntityID: verifiedByEntityID,
	})
}

func TestDiscoverMissingEvidenceAllSixScopes(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, st := openDataSourceTestHousehold(t, backend)

			// 1. Entities: active person + active trust.
			if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
				Payload:     HouseholdEntity{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity(alex): %v", err)
			}
			if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
				Payload:     HouseholdEntity{ID: "family-trust", Kind: HouseholdEntityTrust, DisplayName: "Rivera Trust"},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity(family-trust): %v", err)
			}

			// 2. Estate instruments: active trust + active will (no verified docs/fields yet).
			if _, err := h.SaveEstateInstrument(ctx, SaveEstateInstrumentRequest{
				Payload: EstateInstrument{
					ID:          "inst-trust",
					Kind:        EstateInstrumentRevocableTrust,
					SubjectRefs: []AssetRef{"entity:family-trust"},
					Appointments: []EstateAppointment{
						{Role: EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
					},
				},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveEstateInstrument(inst-trust): %v", err)
			}
			if _, err := h.SaveEstateInstrument(ctx, SaveEstateInstrumentRequest{
				Payload: EstateInstrument{
					ID:          "inst-will",
					Kind:        EstateInstrumentWill,
					SubjectRefs: []AssetRef{"entity:alex"},
					Appointments: []EstateAppointment{
						{Role: EstateRoleExecutor, EntityRef: "entity:alex", Priority: 1},
					},
				},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveEstateInstrument(inst-will): %v", err)
			}

			// 3. Life insurance policy (active, no verified evidence, no OwnershipEdge).
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "life-term",
					Kind:              InsurancePolicyTermLife,
					Carrier:           "Northwind Life",
					PolicyNumber:      "NW-1001",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(100000000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(120000),
					RenewalDate:       "2027-06-01",
					TermEndDate:       "2046-06-01",
				},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(life-term): %v", err)
			}

			// 4. Real estate property + lender loan.
			if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
				Property: RealEstateProperty{
					ID:                        "home-1",
					Name:                      "Primary Home",
					Kind:                      "primary_residence",
					Owner:                     "alex",
					PurchaseDate:              "2020-05-01",
					PrimaryResidenceStartDate: "2020-05-01",
					PrimaryResidenceEndDate:   "2026-06-30",
					PurchasePrice:             USDFromCents(50000000),
				},
			}); err != nil {
				t.Fatalf("SaveRealEstateProperty: %v", err)
			}
			apr := 0.06125
			if _, err := h.SaveLenderLoan(ctx, LenderLoan{
				ID:         "mortgage-1",
				Date:       "2020-05-01",
				Principal:  USDFromCents(35000000),
				DefaultAPR: &apr,
				PropertyID: "home-1",
			}); err != nil {
				t.Fatalf("SaveLenderLoan: %v", err)
			}

			// 5. Retirement account (401k -> needs beneficiaries + /balance) + taxable account with bound A1 balances/tax_lots.
			if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
				Account: InvestmentAccount{
					ID:          "retire-401k",
					Name:        "Work 401k",
					Owners:      []string{"alex"},
					Institution: "Fidelity",
					Kind:        "401k",
					AsOf:        "2026-06-01",
					Balance:     KnownBalance(USDFromCents(25000000)),
				},
			}); err != nil {
				t.Fatalf("SaveInvestmentAccount(retire-401k): %v", err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
				Account: InvestmentAccount{
					ID:          "vanguard-taxable",
					Name:        "Vanguard Brokerage",
					Owners:      []string{"alex"},
					Institution: "Vanguard",
					Kind:        "brokerage",
					AsOf:        "2026-06-01",
					Balance:     KnownBalance(USDFromCents(15000000)),
				},
			}); err != nil {
				t.Fatalf("SaveInvestmentAccount(vanguard-taxable): %v", err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
				Account: InvestmentAccount{
					ID:          "uni-403b",
					Name:        "University 403b",
					Owners:      []string{"alex"},
					Institution: "TIAA",
					Kind:        "403b",
					AsOf:        "2026-06-01",
					Balance:     KnownBalance(USDFromCents(8000000)),
				},
			}); err != nil {
				t.Fatalf("SaveInvestmentAccount(uni-403b): %v", err)
			}

			// 6. Saved cards & bank feeds covering all 5 cash_ingestion gap statuses:
			//    never_synced, stale, incomplete_history, partial_failure, unavailable.
			for _, cardID := range []string{"card-stale", "card-incomplete", "card-partial", "card-unavail"} {
				if _, err := h.SaveCard(ctx, SaveCardRequest{
					ID:         cardID,
					Name:       "Card " + cardID,
					ClosingDay: 15,
					PaymentDay: 25,
				}); err != nil {
					t.Fatalf("SaveCard(%s): %v", cardID, err)
				}
			}

			if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
				Payload: DataSource{
					ID:              "cash-agg",
					Name:            "Cash Aggregator",
					Kind:            DataSourceKindAggregator,
					ValuationPolicy: ValuationPolicyObserved,
					SupportedDomains: []DataSourceDomain{
						DataSourceDomainTransactions,
						DataSourceDomainBalances,
						DataSourceDomainTaxLots,
						DataSourceDomainPayroll,
					},
					Bindings: []AccountSourceBinding{
						{
							TargetRef:         "bank:checking-never",
							ExternalAccountID: "ext-b1",
							BankAccountKind:   "deposit",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
						},
						{
							TargetRef:         "card:card-stale",
							ExternalAccountID: "ext-c1",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
						},
						{
							TargetRef:         "card:card-incomplete",
							ExternalAccountID: "ext-c2",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
						},
						{
							TargetRef:         "card:card-partial",
							ExternalAccountID: "ext-c3",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
						},
						{
							TargetRef:         "card:card-unavail",
							ExternalAccountID: "ext-c4",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
						},
						{
							TargetRef:         "account:vanguard-taxable",
							ExternalAccountID: "ext-vg",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainTaxLots},
							DomainAuthority: map[DataSourceDomain]int{
								DataSourceDomainBalances: 10,
								DataSourceDomainTaxLots:  10,
							},
						},
						{
							TargetRef:         "entity:alex",
							ExternalAccountID: "ext-pay",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainPayroll},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainPayroll: 10},
						},
					},
				},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveDataSource(cash-agg): %v", err)
			}

			// Record coverages producing stale, incomplete_history, partial_failure, unavailable.
			// (bank:checking-never intentionally has no SyncCoverage -> never_synced)
			if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
				SourceID:       "cash-agg",
				Domain:         DataSourceDomainTransactions,
				TargetRef:      "card:card-stale",
				Status:         SyncCoverageStatusComplete,
				CoveredFrom:    "2026-05-01",
				CoveredThrough: "2026-05-15", // > 7 days before 2026-06-30 -> stale
				LastSyncedAt:   "2026-05-15T12:00:00Z",
			}); err != nil {
				t.Fatalf("RecordSyncCoverage(card-stale): %v", err)
			}
			// Two disjoint windows -> internal gap -> incomplete_history
			if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
				SourceID:       "cash-agg",
				Domain:         DataSourceDomainTransactions,
				TargetRef:      "card:card-incomplete",
				Status:         SyncCoverageStatusComplete,
				CoveredFrom:    "2026-05-01",
				CoveredThrough: "2026-05-10",
				LastSyncedAt:   "2026-05-10T12:00:00Z",
			}); err != nil {
				t.Fatalf("RecordSyncCoverage(card-incomplete w1): %v", err)
			}
			if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
				SourceID:       "cash-agg",
				Domain:         DataSourceDomainTransactions,
				TargetRef:      "card:card-incomplete",
				Status:         SyncCoverageStatusComplete,
				CoveredFrom:    "2026-06-01",
				CoveredThrough: "2026-06-29",
				LastSyncedAt:   "2026-06-29T12:00:00Z",
			}); err != nil {
				t.Fatalf("RecordSyncCoverage(card-incomplete w2): %v", err)
			}
			if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
				SourceID:            "cash-agg",
				Domain:              DataSourceDomainTransactions,
				TargetRef:           "card:card-partial",
				Status:              SyncCoverageStatusPartialFailure,
				FailedWindowFrom:    "2026-06-20",
				FailedWindowThrough: "2026-06-28",
				LastSyncedAt:        "2026-06-29T12:00:00Z",
				ErrorCode:           "timeout",
				ErrorMessage:        "upstream page timed out",
			}); err != nil {
				t.Fatalf("RecordSyncCoverage(card-partial): %v", err)
			}
			if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
				SourceID:     "cash-agg",
				Domain:       DataSourceDomainTransactions,
				TargetRef:    "card:card-unavail",
				Status:       SyncCoverageStatusUnavailable,
				LastSyncedAt: "2026-06-29T12:00:00Z",
				ErrorCode:    "mfa_required",
				ErrorMessage: "institution unavailable",
			}); err != nil {
				t.Fatalf("RecordSyncCoverage(card-unavail): %v", err)
			}
			// Stale balances & tax_lots on vanguard-taxable.
			if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
				SourceID:       "cash-agg",
				Domain:         DataSourceDomainBalances,
				TargetRef:      "account:vanguard-taxable",
				Status:         SyncCoverageStatusComplete,
				CoveredFrom:    "2026-05-01",
				CoveredThrough: "2026-05-10",
				LastSyncedAt:   "2026-05-10T12:00:00Z",
			}); err != nil {
				t.Fatalf("RecordSyncCoverage(vanguard balances): %v", err)
			}
			if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
				SourceID:       "cash-agg",
				Domain:         DataSourceDomainTaxLots,
				TargetRef:      "account:vanguard-taxable",
				Status:         SyncCoverageStatusComplete,
				CoveredFrom:    "2026-04-01",
				CoveredThrough: "2026-04-15",
				LastSyncedAt:   "2026-04-15T12:00:00Z",
			}); err != nil {
				t.Fatalf("RecordSyncCoverage(vanguard tax_lots): %v", err)
			}

			// Also add an active budget income entry.
			if _, err := h.SaveEntry(ctx, Entry{
				ID:        "salary-primary",
				Name:      "Primary Salary",
				Kind:      "income",
				Amount:    USDFromCents(850000),
				Frequency: "monthly",
				StartDate: "2026-01-01",
			}, ""); err != nil {
				t.Fatalf("SaveEntry(salary-primary): %v", err)
			}

			res := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{AsOf: "2026-06-30"})
			if res.Complete {
				t.Fatalf("expected Complete == false across populated household")
			}

			// Scope 1: estate_ownership
			for _, tc := range []struct {
				target EvidenceTargetRef
				path   string
			}{
				{"instrument:inst-trust", "/documentRefId"},
				{"instrument:inst-trust", "/effectiveDate"},
				{"instrument:inst-trust", "/trusteeEntityIds"},
				{"instrument:inst-will", "/documentRefId"},
				{"instrument:inst-will", "/effectiveDate"},
				{"instrument:inst-will", "/executorEntityIds"},
				{"account:retire-401k", "/ownershipEdge"},
				{"account:retire-401k", "/beneficiaries"},
				{"account:uni-403b", "/ownershipEdge"},
				{"account:uni-403b", "/beneficiaries"},
				{"policy:life-term", "/ownershipEdge"},
				{"policy:life-term", "/beneficiaries"},
				{"property:home-1", "/ownershipEdge"},
			} {
				item := mustFindMissingItem(t, res, EvidenceScopeEstateOwnership, tc.target, tc.path, MissingEvidenceCodeMissing)
				if !slices.Equal(item.AffectedCalculations, []string{"audit-ownership", "check-documents"}) {
					t.Fatalf("estate_ownership calcs mismatch on %s %s: %v", tc.target, tc.path, item.AffectedCalculations)
				}
				if !item.RequiresHumanApproval || !item.RequiresVerification {
					t.Fatalf("estate_ownership item must require human approval & verification: %+v", item)
				}
			}
			// Trust must NOT ask for /executorEntityIds; will must NOT ask for /trusteeEntityIds.
			if _, found := findMissingItem(res, EvidenceScopeEstateOwnership, "instrument:inst-trust", "/executorEntityIds", MissingEvidenceCodeMissing); found {
				t.Fatalf("trust instrument must not require /executorEntityIds")
			}
			if _, found := findMissingItem(res, EvidenceScopeEstateOwnership, "instrument:inst-will", "/trusteeEntityIds", MissingEvidenceCodeMissing); found {
				t.Fatalf("will instrument must not require /trusteeEntityIds")
			}
			// Taxable brokerage must NOT ask for retirement /beneficiaries.
			if _, found := findMissingItem(res, EvidenceScopeEstateOwnership, "account:vanguard-taxable", "/beneficiaries", MissingEvidenceCodeMissing); found {
				t.Fatalf("taxable brokerage must not require retirement /beneficiaries")
			}

			// Scope 2: insurance_risk
			for _, fp := range []string{"/coverageAmount", "/annualPremium", "/expiresOn"} {
				item := mustFindMissingItem(t, res, EvidenceScopeInsuranceRisk, "policy:life-term", fp, MissingEvidenceCodeMissing)
				if !slices.Equal(item.AffectedCalculations, []string{"assess-household-risk", "evaluate-mandate", "household-opportunity-brief"}) {
					t.Fatalf("insurance_risk calcs mismatch: %v", item.AffectedCalculations)
				}
				if !item.RequiresHumanApproval || !item.RequiresVerification {
					t.Fatalf("insurance_risk item must require human approval & verification: %+v", item)
				}
				if !slices.Equal(item.CandidateProfiles, []ExtractionDocumentProfile{ExtractionProfileInsurancePolicy}) {
					t.Fatalf("insurance_risk candidateProfiles = %v", item.CandidateProfiles)
				}
			}

			// Scope 3: real_estate_debt
			for _, tc := range []struct {
				target  EvidenceTargetRef
				path    string
				profile ExtractionDocumentProfile
			}{
				{"property:home-1", "/purchasePrice", ExtractionProfilePropertyDeed},
				{"property:home-1", "/currentValue", ExtractionProfilePropertyDeed},
				{"property:home-1", "/deedDocumentRefId", ExtractionProfilePropertyDeed},
				{"loan:mortgage-1", "/interestRateBps", ExtractionProfileLoanStatement},
				{"loan:mortgage-1", "/remainingBalance", ExtractionProfileLoanStatement},
				{"loan:mortgage-1", "/maturityDate", ExtractionProfileLoanStatement},
			} {
				item := mustFindMissingItem(t, res, EvidenceScopeRealEstateDebt, tc.target, tc.path, MissingEvidenceCodeMissing)
				if !slices.Equal(item.AffectedCalculations, []string{
					"compare-debt-payoff",
					"compare-debt-vs-invest",
					"compare-mortgage-refinance",
					"net-worth-bridge",
					"project-real-estate",
					"property-summary",
				}) {
					t.Fatalf("real_estate_debt calcs mismatch: %v", item.AffectedCalculations)
				}
				if !slices.Equal(item.CandidateProfiles, []ExtractionDocumentProfile{tc.profile}) {
					t.Fatalf("real_estate_debt candidateProfiles = %v, want [%s]", item.CandidateProfiles, tc.profile)
				}
			}

			// Scope 4: retirement_tax
			retireCalcs := []string{
				"compare-retirement-strategy",
				"compare-rmd-schedule",
				"compare-roth-conversions",
				"forecast-with-accounts",
				"household-opportunity-brief",
				"screen-tax-loss-harvesting",
			}
			item401k := mustFindMissingItem(t, res, EvidenceScopeRetirementTax, "account:retire-401k", "/balance", MissingEvidenceCodeMissing)
			if !slices.Equal(item401k.AffectedCalculations, retireCalcs) {
				t.Fatalf("retirement_tax calcs mismatch: %v", item401k.AffectedCalculations)
			}
			vgBal := mustFindMissingItem(t, res, EvidenceScopeRetirementTax, "account:vanguard-taxable", "/balance", MissingEvidenceCodeStaleSourceCoverage)
			if !slices.Equal(vgBal.CandidateDataSourceIDs, []string{"cash-agg"}) {
				t.Fatalf("vanguard balances candidateDataSourceIds = %v", vgBal.CandidateDataSourceIDs)
			}
			vgLots := mustFindMissingItem(t, res, EvidenceScopeRetirementTax, "account:vanguard-taxable", "/taxLots", MissingEvidenceCodeStaleSourceCoverage)
			if !slices.Equal(vgLots.CandidateDataSourceIDs, []string{"cash-agg"}) {
				t.Fatalf("vanguard tax_lots candidateDataSourceIds = %v", vgLots.CandidateDataSourceIDs)
			}
			for _, fp := range []string{"/filingStatus", "/adjustedGrossIncome"} {
				taxItem := mustFindMissingItem(t, res, EvidenceScopeRetirementTax, "tax:2025", fp, MissingEvidenceCodeMissing)
				if !slices.Equal(taxItem.AffectedCalculations, retireCalcs) {
					t.Fatalf("tax item calcs mismatch: %v", taxItem.AffectedCalculations)
				}
				if !taxItem.RequiresHumanApproval || !taxItem.RequiresVerification {
					t.Fatalf("tax item must require human approval & verification: %+v", taxItem)
				}
				if !slices.Equal(taxItem.CandidateProfiles, []ExtractionDocumentProfile{ExtractionProfileTaxDocument}) {
					t.Fatalf("tax item candidateProfiles = %v", taxItem.CandidateProfiles)
				}
			}

			// Scope 5: cash_ingestion (all 5 gap statuses surfaced)
			cashCalcs := []string{"budget-month", "investable-surplus", "monthly-close-status", "project-cash-calendar"}
			for _, tc := range []struct {
				target EvidenceTargetRef
				status string
			}{
				{"bank:checking-never", "never_synced"},
				{"card:card-stale", "stale"},
				{"card:card-incomplete", "incomplete_history"},
				{"card:card-partial", "partial_failure"},
				{"card:card-unavail", "unavailable"},
			} {
				cashItem := mustFindMissingItem(t, res, EvidenceScopeCashIngestion, tc.target, "/transactions", MissingEvidenceCodeStaleSourceCoverage)
				if !slices.Equal(cashItem.AffectedCalculations, cashCalcs) {
					t.Fatalf("cash_ingestion calcs mismatch on %s: %v", tc.target, cashItem.AffectedCalculations)
				}
				if !strings.Contains(cashItem.FactDescription, tc.status) {
					t.Fatalf("cash_ingestion %s description %q should name status %q", tc.target, cashItem.FactDescription, tc.status)
				}
				if !slices.Equal(cashItem.CandidateDataSourceIDs, []string{"cash-agg"}) {
					t.Fatalf("cash_ingestion %s candidateDataSourceIds = %v", tc.target, cashItem.CandidateDataSourceIDs)
				}
			}

			// Scope 6: payroll_income
			payrollCalcs := []string{"check-paycheck-pace", "investable-surplus"}
			for _, fp := range []string{"/grossPay", "/ytdWithholding"} {
				payItem := mustFindMissingItem(t, res, EvidenceScopePayrollIncome, "entity:alex", fp, MissingEvidenceCodeMissing)
				if !slices.Equal(payItem.AffectedCalculations, payrollCalcs) {
					t.Fatalf("payroll_income calcs mismatch: %v", payItem.AffectedCalculations)
				}
				if !slices.Equal(payItem.CandidateProfiles, []ExtractionDocumentProfile{ExtractionProfilePayrollRecord}) {
					t.Fatalf("payroll_income candidateProfiles = %v", payItem.CandidateProfiles)
				}
			}
			mustFindMissingItem(t, res, EvidenceScopePayrollIncome, "entity:alex", "/payroll", MissingEvidenceCodeStaleSourceCoverage)

			assertStoreVerifiesClean(t, st)
		})
	}
}

func TestDiscoverMissingEvidenceScopeAndTargetFiltering(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, _ := openDataSourceTestHousehold(t, backend)
			fix := seedEvidenceTestHousehold(t, h)

			// Scope filter: insurance_risk only.
			insRes := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{
				AsOf:   "2026-06-30",
				Scopes: []EvidenceScope{EvidenceScopeInsuranceRisk},
			})
			if len(insRes.Items) != 3 {
				t.Fatalf("insurance_risk scope returned %d items, want 3: %+v", len(insRes.Items), insRes.Items)
			}
			for _, item := range insRes.Items {
				if item.Scope != EvidenceScopeInsuranceRisk {
					t.Fatalf("unexpected scope %q in insurance_risk filter", item.Scope)
				}
			}

			// Target filter: loan:<id> only.
			loanRef := mustFormatEvidenceTarget(t, EvidenceTargetLoan, fix.loanID)
			loanRes := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{
				AsOf:       "2026-06-30",
				TargetRefs: []EvidenceTargetRef{loanRef},
			})
			if len(loanRes.Items) != 3 {
				t.Fatalf("loan target filter returned %d items, want 3: %+v", len(loanRes.Items), loanRes.Items)
			}
			for _, item := range loanRes.Items {
				if item.TargetRef != loanRef {
					t.Fatalf("unexpected targetRef %q, want %q", item.TargetRef, loanRef)
				}
			}

			// Disjoint scope + target filter returns complete: true with empty items [].
			emptyRes := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{
				AsOf:       "2026-06-30",
				Scopes:     []EvidenceScope{EvidenceScopeInsuranceRisk},
				TargetRefs: []EvidenceTargetRef{loanRef},
			})
			if !emptyRes.Complete || len(emptyRes.Items) != 0 {
				t.Fatalf("expected complete empty result for disjoint filter, got %+v", emptyRes)
			}

			// Invalid requests fail closed with ErrInvalidInput.
			for _, badReq := range []DiscoverMissingEvidenceRequest{
				{AsOf: "not-a-date"},
				{AsOf: "2026-06-30", Scopes: []EvidenceScope{"bogus_scope"}},
				{AsOf: "2026-06-30", Scopes: []EvidenceScope{EvidenceScopeInsuranceRisk, EvidenceScopeInsuranceRisk}},
				{AsOf: "2026-06-30", TargetRefs: []EvidenceTargetRef{"badref"}},
			} {
				if _, err := h.DiscoverMissingEvidence(ctx, badReq); !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("DiscoverMissingEvidence(%+v) error = %v, want ErrInvalidInput", badReq, err)
				}
			}
		})
	}
}

// TestDiscoverMissingEvidenceFinancialCase1ModelConfidence verifies Financial
// Case 1: LLM extraction at modelConfidenceBps == 10000 never promotes to
// verified truth or mutates canonical InsurancePolicy, DiscoverMissingEvidence
// flags both fields with requiresVerification: true and requiresHumanApproval: true,
// and a competing OCR extraction surfaces conflicting_evidence_requires_resolution
// with zero influence from modelConfidenceBps.
func TestDiscoverMissingEvidenceFinancialCase1ModelConfidence(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, st := openDataSourceTestHousehold(t, backend)

			if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
				Payload:     HouseholdEntity{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity: %v", err)
			}
			docPolicy, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
				Payload: DocumentRef{
					ID:            "doc-policy-2026",
					Kind:          DocumentKindPolicyDec,
					Title:         "2026 Policy Declarations",
					URI:           "file:///Users/alex/Private/TermLife2026.pdf",
					SHA256:        strings.Repeat("1", 64),
					EffectiveDate: "2026-06-01",
					VerifiedAt:    "2026-06-01T12:00:00Z",
					LinkedRefs:    []AssetRef{"entity:alex"},
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatalf("SaveDocumentRef: %v", err)
			}
			savedPolicy, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "term-20y",
					Kind:              InsurancePolicyTermLife,
					Carrier:           "Northwind Life",
					PolicyNumber:      "POL-20Y-001",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(100000000), // $1,000,000.00
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(120000),
					RenewalDate:       "2027-06-01",
					TermEndDate:       "2046-06-01",
					DocumentRefIDs:    []string{docPolicy.Payload.ID},
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy: %v", err)
			}

			// Submit LLM extraction with 100.00% confidence (10000 bps) + staged C6 proposal.
			p1 := 1
			conf10000 := 10000
			updatedPol := savedPolicy.Payload
			updatedPol.CoverageAmount = USDFromCents(150000000) // $1,500,000.00
			updatedPol.AnnualPremium = USDFromCents(142575)     // $1,425.75
			updatedPolRaw, err := json.Marshal(updatedPol)
			if err != nil {
				t.Fatalf("marshal updated policy: %v", err)
			}

			intakeRes, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-policy-llm-1",
				DocumentRefID:    docPolicy.Payload.ID,
				DocumentProfile:  ExtractionProfileInsurancePolicy,
				ExtractionMethod: EvidenceMethodLLMExtraction,
				ExtractionAgent:  "llm-extractor/v1",
				Completeness:     IntakeCompletenessPartial,
				ObservedAt:       "2026-06-15T10:00:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:          "policy:term-20y",
						FieldPath:          "/coverageAmount",
						Value:              usdVal(150000000),
						EffectiveDate:      "2026-06-15",
						Locator:            EvidenceLocator{PageStart: &p1, Section: "Declarations"},
						ModelConfidenceBps: &conf10000,
					},
					{
						TargetRef:          "policy:term-20y",
						FieldPath:          "/annualPremium",
						Value:              usdVal(142575),
						EffectiveDate:      "2026-06-15",
						Locator:            EvidenceLocator{PageStart: &p1, Section: "Declarations"},
						ModelConfidenceBps: &conf10000,
					},
				},
				ProposedChanges: &ExtractionStagedProposal{
					ID:            "prop-policy-update-1",
					Title:         "Update term-20y coverage and premium",
					Summary:       "Stage extracted policy declarations update",
					ProposedBy:    "llm-extractor/v1",
					EffectiveAt:   "2026-06-15",
					ActorEntityID: "alex",
					Operations: []ChangeProposalOperation{
						{
							Op:               ChangeProposalOpSaveInsurancePolicy,
							TargetRef:        AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{"term-20y"}},
							ExpectedRevision: savedPolicy.Revision,
							EffectiveAt:      "2026-06-15",
							Payload:          updatedPolRaw,
						},
					},
				},
			})
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction: %v", err)
			}
			if intakeRes.StagedProposal == nil || intakeRes.StagedProposal.Proposal.Payload.Status != ChangeProposalStatusPending {
				t.Fatalf("expected pending staged C6 proposal, got %+v", intakeRes.StagedProposal)
			}

			// Canonical policy MUST remain untouched at $1,000,000.00.
			gotPolicy, err := h.GetInsurancePolicy(ctx, "term-20y")
			if err != nil {
				t.Fatalf("GetInsurancePolicy: %v", err)
			}
			if gotPolicy.Payload.CoverageAmount.Cents() != 100000000 {
				t.Fatalf("canonical coverageAmount mutated to %s, want $1,000,000.00", gotPolicy.Payload.CoverageAmount)
			}

			// DiscoverMissingEvidence flags both extracted fields as unverified_extraction_requires_review.
			res := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{
				AsOf:       "2026-06-30",
				Scopes:     []EvidenceScope{EvidenceScopeInsuranceRisk},
				TargetRefs: []EvidenceTargetRef{"policy:term-20y"},
			})
			if res.Complete {
				t.Fatalf("expected Complete == false")
			}
			if res.Summary.UnverifiedCount != 2 || res.Summary.MissingCount != 1 || res.Summary.HumanApprovalRequiredCount != 3 {
				t.Fatalf("unexpected summary: %+v", res.Summary)
			}
			for _, fp := range []string{"/coverageAmount", "/annualPremium"} {
				item := mustFindMissingItem(t, res, EvidenceScopeInsuranceRisk, "policy:term-20y", fp, MissingEvidenceCodeUnverifiedReview)
				if item.CurrentState != EffectiveEvidenceUnverifiedExtraction {
					t.Fatalf("%s currentState = %q, want unverified_extraction", fp, item.CurrentState)
				}
				if !item.RequiresVerification || !item.RequiresHumanApproval {
					t.Fatalf("%s must require verification and human approval: %+v", fp, item)
				}
				if len(item.ExistingEvidenceIDs) != 1 {
					t.Fatalf("%s existingEvidenceIds = %v, want 1", fp, item.ExistingEvidenceIDs)
				}
				if !slices.Equal(item.CandidateDocumentRefIDs, []string{"doc-policy-2026"}) {
					t.Fatalf("%s candidateDocumentRefIds = %v", fp, item.CandidateDocumentRefIDs)
				}
			}
			mustFindMissingItem(t, res, EvidenceScopeInsuranceRisk, "policy:term-20y", "/expiresOn", MissingEvidenceCodeMissing)

			// Second competing OCR extraction ($1,250,000.00 at 5500 bps) -> conflicting_evidence_requires_resolution.
			conf5500 := 5500
			if _, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-policy-ocr-2",
				DocumentRefID:    docPolicy.Payload.ID,
				DocumentProfile:  ExtractionProfileInsurancePolicy,
				ExtractionMethod: EvidenceMethodOCRExtraction,
				ExtractionAgent:  "ocr-extractor/v1",
				Completeness:     IntakeCompletenessPartial,
				ObservedAt:       "2026-06-15T11:00:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:          "policy:term-20y",
						FieldPath:          "/coverageAmount",
						Value:              usdVal(125000000),
						EffectiveDate:      "2026-06-15",
						Locator:            EvidenceLocator{PageStart: &p1, Section: "Declarations"},
						ModelConfidenceBps: &conf5500,
					},
				},
			}); err != nil {
				t.Fatalf("IntakeDocumentExtraction(ocr): %v", err)
			}

			resConflict := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{
				AsOf:       "2026-06-30",
				Scopes:     []EvidenceScope{EvidenceScopeInsuranceRisk},
				TargetRefs: []EvidenceTargetRef{"policy:term-20y"},
			})
			confItem := mustFindMissingItem(t, resConflict, EvidenceScopeInsuranceRisk, "policy:term-20y", "/coverageAmount", MissingEvidenceCodeConflictingResolve)
			if confItem.Priority != MissingEvidencePriorityCritical {
				t.Fatalf("conflict priority = %q, want critical", confItem.Priority)
			}
			if confItem.CurrentState != EffectiveEvidenceConflicting || !confItem.RequiresHumanApproval || len(confItem.ExistingEvidenceIDs) != 2 {
				t.Fatalf("unexpected conflict item: %+v", confItem)
			}
			if resConflict.Summary.ConflictingCount != 1 {
				t.Fatalf("ConflictingCount = %d, want 1", resConflict.Summary.ConflictingCount)
			}

			// Verify zero local URI leakage.
			raw, _ := json.Marshal(resConflict)
			if bytes.Contains(raw, []byte("TermLife2026.pdf")) || bytes.Contains(raw, []byte("file:///")) {
				t.Fatalf("local URI leaked into DiscoverMissingEvidenceResult: %s", raw)
			}

			// Verify swapping modelConfidenceBps (10000 <-> 5500) yields byte-identical DiscoverMissingEvidence output.
			hSwapped, _ := openDataSourceTestHousehold(t, backend)
			if _, err := hSwapped.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
				Payload:     HouseholdEntity{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity(swapped): %v", err)
			}
			if _, err := hSwapped.SaveDocumentRef(ctx, SaveDocumentRefRequest{
				Payload:     docPolicy.Payload,
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveDocumentRef(swapped): %v", err)
			}
			if _, err := hSwapped.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload:     savedPolicy.Payload,
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(swapped): %v", err)
			}
			if _, err := hSwapped.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-policy-llm-1",
				DocumentRefID:    docPolicy.Payload.ID,
				DocumentProfile:  ExtractionProfileInsurancePolicy,
				ExtractionMethod: EvidenceMethodLLMExtraction,
				ExtractionAgent:  "llm-extractor/v1",
				Completeness:     IntakeCompletenessPartial,
				ObservedAt:       "2026-06-15T10:00:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:          "policy:term-20y",
						FieldPath:          "/coverageAmount",
						Value:              usdVal(150000000),
						EffectiveDate:      "2026-06-15",
						Locator:            EvidenceLocator{PageStart: &p1, Section: "Declarations"},
						ModelConfidenceBps: &conf5500,
					},
					{
						TargetRef:          "policy:term-20y",
						FieldPath:          "/annualPremium",
						Value:              usdVal(142575),
						EffectiveDate:      "2026-06-15",
						Locator:            EvidenceLocator{PageStart: &p1, Section: "Declarations"},
						ModelConfidenceBps: &conf5500,
					},
				},
			}); err != nil {
				t.Fatalf("IntakeDocumentExtraction(swapped llm): %v", err)
			}
			if _, err := hSwapped.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-policy-ocr-2",
				DocumentRefID:    docPolicy.Payload.ID,
				DocumentProfile:  ExtractionProfileInsurancePolicy,
				ExtractionMethod: EvidenceMethodOCRExtraction,
				ExtractionAgent:  "ocr-extractor/v1",
				Completeness:     IntakeCompletenessPartial,
				ObservedAt:       "2026-06-15T11:00:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:          "policy:term-20y",
						FieldPath:          "/coverageAmount",
						Value:              usdVal(125000000),
						EffectiveDate:      "2026-06-15",
						Locator:            EvidenceLocator{PageStart: &p1, Section: "Declarations"},
						ModelConfidenceBps: &conf10000,
					},
				},
			}); err != nil {
				t.Fatalf("IntakeDocumentExtraction(swapped ocr): %v", err)
			}
			resSwapped := mustDiscoverMissingEvidence(t, hSwapped, DiscoverMissingEvidenceRequest{
				AsOf:       "2026-06-30",
				Scopes:     []EvidenceScope{EvidenceScopeInsuranceRisk},
				TargetRefs: []EvidenceTargetRef{"policy:term-20y"},
			})
			rawSwapped, _ := json.Marshal(resSwapped)
			if !bytes.Equal(raw, rawSwapped) {
				t.Fatalf("modelConfidenceBps affected DiscoverMissingEvidence output:\norig:    %s\nswapped: %s", raw, rawSwapped)
			}

			assertStoreVerifiesClean(t, st)
		})
	}
}

// TestDiscoverMissingEvidenceFinancialCase4DocumentDriftAndBiTemporal verifies
// Financial Case 4: partial extraction -> incremental update -> DocumentRef
// SHA-256 change surfaces source_document_changed on asOf >= change date while
// earlier bi-temporal asOf replays cleanly with zero drift.
func TestDiscoverMissingEvidenceFinancialCase4DocumentDriftAndBiTemporal(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, st := openDataSourceTestHousehold(t, backend)

			if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
				Payload:     HouseholdEntity{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity(alex): %v", err)
			}
			if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
				Payload:     HouseholdEntity{ID: "rivera-trust", Kind: HouseholdEntityTrust, DisplayName: "Rivera Family Trust"},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity(rivera-trust): %v", err)
			}
			if _, err := h.SaveEstateInstrument(ctx, SaveEstateInstrumentRequest{
				Payload: EstateInstrument{
					ID:          "trust-1",
					Kind:        EstateInstrumentRevocableTrust,
					SubjectRefs: []AssetRef{"entity:rivera-trust"},
					Appointments: []EstateAppointment{
						{Role: EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
					},
				},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveEstateInstrument: %v", err)
			}
			docTrust, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
				Payload: DocumentRef{
					ID:            "doc-trust-1",
					Kind:          DocumentKindTrust,
					Title:         "Rivera Trust Instrument",
					URI:           "file:///Users/alex/Private/RiveraTrust.pdf",
					SHA256:        strings.Repeat("a", 64),
					EffectiveDate: "2024-03-15",
					VerifiedAt:    "2026-06-01T12:00:00Z",
					LinkedRefs:    []AssetRef{"entity:rivera-trust"},
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatalf("SaveDocumentRef: %v", err)
			}

			// Partial intake extracting /effectiveDate, then incremental update adding /trusteeEntityIds/0.
			p1 := 1
			p2 := 2
			intake1, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-trust-1",
				DocumentRefID:    docTrust.Payload.ID,
				DocumentProfile:  ExtractionProfileTrust,
				ExtractionMethod: EvidenceMethodStructuredParser,
				ExtractionAgent:  "trust-parser/v1",
				Completeness:     IntakeCompletenessPartial,
				ObservedAt:       "2026-06-15T10:00:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:     "instrument:trust-1",
						FieldPath:     "/effectiveDate",
						Value:         dateVal("2024-03-15"),
						EffectiveDate: "2026-06-15",
						Locator:       EvidenceLocator{PageStart: &p1, Section: "Article I"},
					},
				},
			})
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction(partial): %v", err)
			}
			intake2, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-trust-1",
				ExpectedRevision: intake1.Intake.Revision,
				DocumentRefID:    docTrust.Payload.ID,
				DocumentProfile:  ExtractionProfileTrust,
				ExtractionMethod: EvidenceMethodStructuredParser,
				ExtractionAgent:  "trust-parser/v1",
				Completeness:     IntakeCompletenessComplete,
				ObservedAt:       "2026-06-15T11:00:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:     "instrument:trust-1",
						FieldPath:     "/effectiveDate",
						Value:         dateVal("2024-03-15"),
						EffectiveDate: "2026-06-15",
						Locator:       EvidenceLocator{PageStart: &p1, Section: "Article I"},
					},
					{
						TargetRef:     "instrument:trust-1",
						FieldPath:     "/trusteeEntityIds/0",
						Value:         strVal("alex"),
						EffectiveDate: "2026-06-15",
						Locator:       EvidenceLocator{PageStart: &p2, Section: "Article III"},
					},
				},
			})
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction(incremental): %v", err)
			}

			// Verify both extracted EvidenceRefs on 2026-06-20.
			for _, evID := range intake2.Intake.Payload.ExtractedEvidenceIDs {
				curEv, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: evID})
				if err != nil {
					t.Fatalf("GetEvidenceRef(%s): %v", evID, err)
				}
				if _, err := h.VerifyEvidenceRef(ctx, VerifyEvidenceRefRequest{
					ID:                  evID,
					Action:              VerifyEvidenceActionVerify,
					VerifiedByEntityID:  "alex",
					VerifiedAt:          "2026-06-20T12:00:00Z",
					PromoteQualityState: EvidenceQualityAuthoritativeObserved,
					VerificationNote:    "Verified against executed trust",
					ExpectedRevision:    curEv.Revision,
				}); err != nil {
					t.Fatalf("VerifyEvidenceRef(%s): %v", evID, err)
				}
			}

			// As of 2026-06-30 (before SHA-256 change): estate_ownership for instrument:trust-1 is 100% complete!
			beforeRes := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{
				AsOf:       "2026-06-30",
				Scopes:     []EvidenceScope{EvidenceScopeEstateOwnership},
				TargetRefs: []EvidenceTargetRef{"instrument:trust-1"},
			})
			if !beforeRes.Complete || len(beforeRes.Items) != 0 {
				t.Fatalf("expected Complete == true before doc SHA-256 change, got %+v", beforeRes)
			}

			// Update doc-trust-1 SHA-256 to bbb... on 2026-07-05 (amended trust).
			amendedDoc := docTrust.Payload
			amendedDoc.SHA256 = strings.Repeat("b", 64)
			amendedDoc.VerifiedAt = "2026-07-05T12:00:00Z"
			if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
				Payload:          amendedDoc,
				EffectiveAt:      "2026-07-05",
				ExpectedRevision: docTrust.Revision,
			}); err != nil {
				t.Fatalf("SaveDocumentRef(amended): %v", err)
			}

			// As of 2026-07-05: DiscoverMissingEvidence MUST emit source_document_changed for both fields!
			afterRes := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{
				AsOf:       "2026-07-05",
				Scopes:     []EvidenceScope{EvidenceScopeEstateOwnership},
				TargetRefs: []EvidenceTargetRef{"instrument:trust-1"},
			})
			if afterRes.Complete {
				t.Fatalf("expected Complete == false after doc SHA-256 drift")
			}
			if afterRes.Summary.StaleCount != 2 {
				t.Fatalf("expected StaleCount == 2 for 2 drifted fields, got %+v", afterRes.Summary)
			}
			for _, fp := range []string{"/effectiveDate", "/trusteeEntityIds/0"} {
				item := mustFindMissingItem(t, afterRes, EvidenceScopeEstateOwnership, "instrument:trust-1", fp, MissingEvidenceCodeDocumentChanged)
				if !item.RequiresVerification || !item.RequiresHumanApproval {
					t.Fatalf("drifted trust item must require verification and human approval: %+v", item)
				}
				if !slices.Equal(item.CandidateDocumentRefIDs, []string{"doc-trust-1"}) {
					t.Fatalf("drifted item candidateDocumentRefIds = %v", item.CandidateDocumentRefIDs)
				}
				if len(item.ExistingEvidenceIDs) != 1 {
					t.Fatalf("drifted item existingEvidenceIds = %v, want 1", item.ExistingEvidenceIDs)
				}
			}

			// Bi-temporal replay at 2026-06-30 (prior to amendment) STILL has zero drift!
			replayRes := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{
				AsOf:       "2026-06-30",
				Scopes:     []EvidenceScope{EvidenceScopeEstateOwnership},
				TargetRefs: []EvidenceTargetRef{"instrument:trust-1"},
			})
			if !replayRes.Complete || len(replayRes.Items) != 0 {
				t.Fatalf("bi-temporal replay at 2026-06-30 expected Complete == true, got %+v", replayRes)
			}

			// Privacy check: zero local URI leakage.
			raw, _ := json.Marshal(afterRes)
			if bytes.Contains(raw, []byte("RiveraTrust.pdf")) || bytes.Contains(raw, []byte("file:///")) {
				t.Fatalf("local URI leaked in Case 4 output: %s", raw)
			}

			assertStoreVerifiesClean(t, st)
		})
	}
}

// TestDiscoverMissingEvidenceFinancialCase5CompletenessAndPrivacy verifies
// Financial Case 5 end-to-end: synthetic household with missing property deed /
// purchasePrice, unverified policy /coverageAmount, stale A1 account coverage,
// canary local DocumentRef.URI, and canary AdvisorContact PII transitions
// cleanly from complete: false to complete: true (items: []) with strictly zero
// occurrences of local URI or advisor PII at any stage.
func TestDiscoverMissingEvidenceFinancialCase5CompletenessAndPrivacy(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, st := openDataSourceTestHousehold(t, backend)

			canaryURI := "file:///Users/alex/Private/SecretDeed.pdf"
			canaryEmail := "attorney@private.example"
			canaryAdvisorName := "Jordan Secret Counsel"
			canaryAdvisorFirm := "Canary Private LLP"
			canaryAdvisorPhone := "555-0199"

			// 1. Person entity.
			if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
				Payload:     HouseholdEntity{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity: %v", err)
			}

			// 2. Property home-1 (no verified deed, no /purchasePrice or /currentValue evidence).
			if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
				Property: RealEstateProperty{
					ID:                        "home-1",
					Name:                      "Main Residence",
					Kind:                      "primary_residence",
					Owner:                     "alex",
					PurchaseDate:              "2021-04-01",
					PrimaryResidenceStartDate: "2021-04-01",
					PrimaryResidenceEndDate:   "2026-06-30",
					PurchasePrice:             USDFromCents(65000000),
				},
			}); err != nil {
				t.Fatalf("SaveRealEstateProperty: %v", err)
			}

			// 3. Unverified deed draft with canary local URI.
			deedDraft, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
				Payload: DocumentRef{
					ID:            "deed-draft",
					Kind:          DocumentKindDeed,
					Title:         "Draft Property Deed",
					URI:           canaryURI,
					SHA256:        strings.Repeat("d", 64),
					EffectiveDate: "2021-04-01",
					LinkedRefs:    []AssetRef{"property:home-1"},
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatalf("SaveDocumentRef(deed-draft): %v", err)
			}

			// 4. AdvisorContact with canary PII linked to deed-draft & entity:alex.
			if _, err := h.SaveAdvisorContact(ctx, SaveAdvisorContactRequest{
				Payload: AdvisorContact{
					ID:         "estate-attorney",
					Role:       AdvisorRoleEstateAttorney,
					Name:       canaryAdvisorName,
					Firm:       canaryAdvisorFirm,
					Email:      canaryEmail,
					Phone:      canaryAdvisorPhone,
					LinkedRefs: []AssetRef{"doc:deed-draft", "entity:alex"},
				},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveAdvisorContact: %v", err)
			}

			// 5. Umbrella policy term-20y + policy declarations doc + unverified /coverageAmount extraction.
			docPolicy, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
				Payload: DocumentRef{
					ID:            "doc-policy-20y",
					Kind:          DocumentKindPolicyDec,
					Title:         "Policy Declarations",
					URI:           "file:///Users/alex/Private/PolicyDec-Secret.pdf",
					SHA256:        strings.Repeat("e", 64),
					EffectiveDate: "2026-06-01",
					VerifiedAt:    "2026-06-01T12:00:00Z",
					LinkedRefs:    []AssetRef{"entity:alex"},
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatalf("SaveDocumentRef(doc-policy-20y): %v", err)
			}
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "term-20y",
					Kind:              InsurancePolicyUmbrella,
					Carrier:           "Harbor Mutual",
					PolicyNumber:      "UMB-20Y",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(200000000),
					Deductible:        USDFromCents(50000),
					AnnualPremium:     USDFromCents(45000),
					RenewalDate:       "2027-06-01",
					DocumentRefIDs:    []string{docPolicy.Payload.ID},
				},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy: %v", err)
			}
			p1 := 1
			intakePol, err := h.IntakeDocumentExtraction(ctx, IntakeDocumentExtractionRequest{
				ID:               "intake-case5-pol",
				DocumentRefID:    docPolicy.Payload.ID,
				DocumentProfile:  ExtractionProfileInsurancePolicy,
				ExtractionMethod: EvidenceMethodOCRExtraction,
				ExtractionAgent:  "ocr/v1",
				Completeness:     IntakeCompletenessPartial,
				ObservedAt:       "2026-06-15T10:00:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:     "policy:term-20y",
						FieldPath:     "/coverageAmount",
						Value:         usdVal(200000000),
						EffectiveDate: "2026-06-15",
						Locator:       EvidenceLocator{PageStart: &p1, Section: "Declarations"},
					},
				},
			})
			if err != nil {
				t.Fatalf("IntakeDocumentExtraction: %v", err)
			}

			// 6. Taxable account vanguard-taxable with stale A1 balances coverage.
			if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
				Account: InvestmentAccount{
					ID:          "vanguard-taxable",
					Name:        "Vanguard Taxable",
					Owners:      []string{"alex"},
					Institution: "Vanguard",
					Kind:        "brokerage",
					AsOf:        "2026-06-01",
					Balance:     KnownBalance(USDFromCents(31000000)),
				},
			}); err != nil {
				t.Fatalf("SaveInvestmentAccount: %v", err)
			}
			if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
				Payload: DataSource{
					ID:               "vanguard-feed",
					Name:             "Vanguard Feed",
					Kind:             DataSourceKindAggregator,
					ValuationPolicy:  ValuationPolicyObserved,
					SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
					Bindings: []AccountSourceBinding{
						{
							TargetRef:         "account:vanguard-taxable",
							ExternalAccountID: "ext-vg-1",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
						},
					},
				},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveDataSource: %v", err)
			}
			if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
				SourceID:       "vanguard-feed",
				Domain:         DataSourceDomainBalances,
				TargetRef:      "account:vanguard-taxable",
				Status:         SyncCoverageStatusComplete,
				CoveredFrom:    "2026-05-01",
				CoveredThrough: "2026-05-15", // stale as of 2026-06-30 (> 7 days)
				LastSyncedAt:   "2026-05-15T12:00:00Z",
			}); err != nil {
				t.Fatalf("RecordSyncCoverage(stale): %v", err)
			}

			// Phase A: Before resolving gaps -> complete: false with missing, unverified, and stale items.
			before := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{AsOf: "2026-06-30"})
			if before.Complete {
				t.Fatalf("expected Complete == false before resolving gaps")
			}
			if before.Summary.MissingCount == 0 || before.Summary.UnverifiedCount == 0 || before.Summary.StaleCount == 0 {
				t.Fatalf("expected missing, unverified, and stale counts > 0, got %+v", before.Summary)
			}

			// Confirm key Case 5 items and candidateDocumentRefIds (IDs only!).
			deedItem := mustFindMissingItem(t, before, EvidenceScopeRealEstateDebt, "property:home-1", "/deedDocumentRefId", MissingEvidenceCodeMissing)
			if !slices.Equal(deedItem.CandidateDocumentRefIDs, []string{"deed-draft"}) {
				t.Fatalf("deed item candidateDocumentRefIds = %v, want [deed-draft]", deedItem.CandidateDocumentRefIDs)
			}
			mustFindMissingItem(t, before, EvidenceScopeRealEstateDebt, "property:home-1", "/purchasePrice", MissingEvidenceCodeMissing)
			mustFindMissingItem(t, before, EvidenceScopeInsuranceRisk, "policy:term-20y", "/coverageAmount", MissingEvidenceCodeUnverifiedReview)
			mustFindMissingItem(t, before, EvidenceScopeRetirementTax, "account:vanguard-taxable", "/balance", MissingEvidenceCodeStaleSourceCoverage)

			// Byte-level privacy assertion: zero occurrences of local URIs or advisor PII.
			assertNoPrivacyLeak := func(label string, res DiscoverMissingEvidenceResult) {
				t.Helper()
				raw, err := json.Marshal(res)
				if err != nil {
					t.Fatalf("marshal %s: %v", label, err)
				}
				for _, forbidden := range []string{
					canaryURI,
					"SecretDeed.pdf",
					"PolicyDec-Secret.pdf",
					"file:///",
					canaryEmail,
					canaryAdvisorName,
					canaryAdvisorFirm,
					canaryAdvisorPhone,
					"estate-attorney",
				} {
					if bytes.Contains(raw, []byte(forbidden)) {
						t.Fatalf("%s leaked forbidden string %q:\n%s", label, forbidden, raw)
					}
				}
			}
			assertNoPrivacyLeak("before-resolution", before)

			// Phase B: Resolve EVERY gap cleanly!
			// 1. Verify deed-draft + verify property /purchasePrice and /currentValue.
			verifiedDeed := deedDraft.Payload
			verifiedDeed.VerifiedAt = "2026-06-25T12:00:00Z"
			if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
				Payload:          verifiedDeed,
				EffectiveAt:      "2026-06-25",
				ExpectedRevision: deedDraft.Revision,
			}); err != nil {
				t.Fatalf("SaveDocumentRef(verify deed): %v", err)
			}
			mustSaveVerifiedEvidence(t, h, "ev-home-price", "property:home-1", "/purchasePrice", usdVal(65000000), "2026-06-25", "alex", "deed-draft")
			mustSaveVerifiedEvidence(t, h, "ev-home-val", "property:home-1", "/currentValue", usdVal(72000000), "2026-06-25", "alex", "")

			// 2. Verify unverified policy /coverageAmount + record verified /annualPremium and /expiresOn.
			polEvID := intakePol.Intake.Payload.ExtractedEvidenceIDs[0]
			polEv, err := h.GetEvidenceRef(ctx, GetEvidenceRefRequest{ID: polEvID})
			if err != nil {
				t.Fatalf("GetEvidenceRef(%s): %v", polEvID, err)
			}
			if _, err := h.VerifyEvidenceRef(ctx, VerifyEvidenceRefRequest{
				ID:                  polEvID,
				Action:              VerifyEvidenceActionVerify,
				VerifiedByEntityID:  "alex",
				VerifiedAt:          "2026-06-25T12:00:00Z",
				PromoteQualityState: EvidenceQualityAuthoritativeObserved,
				VerificationNote:    "Confirmed against policy declarations",
				ExpectedRevision:    polEv.Revision,
			}); err != nil {
				t.Fatalf("VerifyEvidenceRef(%s): %v", polEvID, err)
			}
			mustSaveVerifiedEvidence(t, h, "ev-pol-prem", "policy:term-20y", "/annualPremium", usdVal(45000), "2026-06-25", "alex", "doc-policy-20y")
			mustSaveVerifiedEvidence(t, h, "ev-pol-exp", "policy:term-20y", "/expiresOn", dateVal("2027-06-01"), "2026-06-25", "alex", "doc-policy-20y")

			// 3. Record OwnershipEdges for all 3 active ownable assets.
			indivTitle := OwnershipTitle{Kind: OwnershipTitleIndividual, HolderRefs: []AssetRef{"entity:alex"}}
			for _, ref := range []AssetRef{"account:vanguard-taxable", "policy:term-20y", "property:home-1"} {
				if _, err := h.SaveOwnershipEdge(ctx, SaveOwnershipEdgeRequest{
					Payload: OwnershipEdge{
						AssetRef:       ref,
						CurrentTitling: indivTitle,
						TargetTitling:  indivTitle,
						FundingStatus:  OwnershipFundingIntentionallyOutside,
						Owners:         []OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
						VerifiedAsOf:   "2026-06-25",
					},
					EffectiveAt: "2026-06-25",
				}); err != nil {
					t.Fatalf("SaveOwnershipEdge(%s): %v", ref, err)
				}
			}

			// 4. Refresh A1 balances coverage on vanguard-taxable so it is fresh as of 2026-06-30.
			if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
				SourceID:       "vanguard-feed",
				Domain:         DataSourceDomainBalances,
				TargetRef:      "account:vanguard-taxable",
				Status:         SyncCoverageStatusComplete,
				CoveredFrom:    "2026-05-16",
				CoveredThrough: "2026-06-29",
				LastSyncedAt:   "2026-06-29T18:00:00Z",
			}); err != nil {
				t.Fatalf("RecordSyncCoverage(fresh): %v", err)
			}

			// 5. Verify prior-year tax:2025 /filingStatus and /adjustedGrossIncome.
			mustSaveVerifiedEvidence(t, h, "ev-tax-status", "tax:2025", "/filingStatus", strVal("single"), "2026-06-25", "alex", "")
			mustSaveVerifiedEvidence(t, h, "ev-tax-agi", "tax:2025", "/adjustedGrossIncome", usdVal(18500000), "2026-06-25", "alex", "")

			// Phase C: Re-run DiscoverMissingEvidence -> complete: true, items: [], zero counts, zero PII!
			after := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{AsOf: "2026-06-30"})
			if !after.Complete || len(after.Items) != 0 {
				raw, _ := json.MarshalIndent(after, "", "  ")
				t.Fatalf("expected Complete == true and items == [] after resolving all gaps:\n%s", raw)
			}
			if after.Summary != (MissingEvidenceSummary{}) {
				t.Fatalf("expected all zero summary counts, got %+v", after.Summary)
			}
			assertNoPrivacyLeak("after-resolution", after)
			assertStoreVerifiesClean(t, st)
		})
	}
}

func TestDiscoverMissingEvidenceInsertionOrderInvariance(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			seedInOrder := func(reverse bool) []byte {
				ctx := context.Background()
				h, _ := openDataSourceTestHousehold(t, backend)

				entities := []HouseholdEntity{
					{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"},
					{ID: "sam", Kind: HouseholdEntityPerson, DisplayName: "Sam Rivera"},
					{ID: "trust-a", Kind: HouseholdEntityTrust, DisplayName: "Trust A"},
				}
				if reverse {
					slices.Reverse(entities)
				}
				for _, e := range entities {
					if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{Payload: e, EffectiveAt: "2026-06-01"}); err != nil {
						t.Fatalf("SaveHouseholdEntity(%s): %v", e.ID, err)
					}
				}

				policies := []InsurancePolicy{
					{
						ID:                "pol-a",
						Kind:              InsurancePolicyUmbrella,
						Carrier:           "Carrier A",
						PolicyNumber:      "POL-A",
						EmployerSponsored: false,
						InsuredEntityID:   "alex",
						OwnerEntityID:     "alex",
						CoverageAmount:    USDFromCents(100000000),
						Deductible:        USDFromCents(50000),
						AnnualPremium:     USDFromCents(35000),
						RenewalDate:       "2027-06-01",
					},
					{
						ID:                "pol-b",
						Kind:              InsurancePolicyUmbrella,
						Carrier:           "Carrier B",
						PolicyNumber:      "POL-B",
						EmployerSponsored: false,
						InsuredEntityID:   "sam",
						OwnerEntityID:     "sam",
						CoverageAmount:    USDFromCents(200000000),
						Deductible:        USDFromCents(50000),
						AnnualPremium:     USDFromCents(55000),
						RenewalDate:       "2027-06-01",
					},
				}
				if reverse {
					slices.Reverse(policies)
				}
				for _, p := range policies {
					if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{Payload: p, EffectiveAt: "2026-06-01"}); err != nil {
						t.Fatalf("SaveInsurancePolicy(%s): %v", p.ID, err)
					}
				}

				props := []RealEstateProperty{
					{ID: "prop-a", Name: "Prop A", Kind: "primary_residence", Owner: "alex", PurchaseDate: "2020-01-01", PrimaryResidenceStartDate: "2020-01-01", PrimaryResidenceEndDate: "2026-06-30", PurchasePrice: USDFromCents(40000000)},
					{ID: "prop-b", Name: "Prop B", Kind: "rental", Owner: "sam", PurchaseDate: "2021-01-01", InServiceDate: "2021-01-01", PurchasePrice: USDFromCents(30000000)},
				}
				if reverse {
					slices.Reverse(props)
				}
				for _, p := range props {
					if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{Property: p}); err != nil {
						t.Fatalf("SaveRealEstateProperty(%s): %v", p.ID, err)
					}
				}

				accounts := []InvestmentAccount{
					{ID: "acct-a", Name: "Acct A", Owners: []string{"alex"}, Institution: "Vanguard", Kind: "401k", AsOf: "2026-06-01", Balance: KnownBalance(USDFromCents(10000000))},
					{ID: "acct-b", Name: "Acct B", Owners: []string{"sam"}, Institution: "Fidelity", Kind: "brokerage", AsOf: "2026-06-01", Balance: KnownBalance(USDFromCents(20000000))},
				}
				if reverse {
					slices.Reverse(accounts)
				}
				for _, a := range accounts {
					if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: a}); err != nil {
						t.Fatalf("SaveInvestmentAccount(%s): %v", a.ID, err)
					}
				}

				res := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{AsOf: "2026-06-30"})
				raw, err := json.Marshal(res)
				if err != nil {
					t.Fatalf("marshal result: %v", err)
				}
				return raw
			}

			forwardJSON := seedInOrder(false)
			reverseJSON := seedInOrder(true)
			if !bytes.Equal(forwardJSON, reverseJSON) {
				t.Fatalf("insertion-order invariance violated:\nforward: %s\nreverse: %s", forwardJSON, reverseJSON)
			}
		})
	}
}

func TestDiscoverMissingEvidenceReadOnlyConcurrencyAndIsolation(t *testing.T) {
	// 1. AST import guard: planning/missing_evidence.go must never import network or filesystem packages.
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "missing_evidence.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse missing_evidence.go imports: %v", err)
	}
	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		switch path {
		case "net", "net/http", "net/url", "os", "os/exec", "io", "io/fs", "path/filepath":
			t.Fatalf("planning/missing_evidence.go must not import %q (zero filesystem/network I/O invariant)", path)
		}
	}

	// 2. Read-only snapshot + concurrent goroutine safety across memory and sqlite.
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, st := openDataSourceTestHousehold(t, backend)
			seedEvidenceTestHousehold(t, h)

			stateBefore, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(before): %v", err)
			}

			baseline := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{AsOf: "2026-06-30"})
			baselineJSON, err := json.Marshal(baseline)
			if err != nil {
				t.Fatalf("marshal baseline: %v", err)
			}

			const workers = 8
			var wg sync.WaitGroup
			errs := make(chan error, workers)
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					got, callErr := h.DiscoverMissingEvidence(ctx, DiscoverMissingEvidenceRequest{AsOf: "2026-06-30"})
					if callErr != nil {
						errs <- callErr
						return
					}
					gotJSON, mErr := json.Marshal(got)
					if mErr != nil {
						errs <- mErr
						return
					}
					if !bytes.Equal(gotJSON, baselineJSON) {
						errs <- errors.New("concurrent DiscoverMissingEvidence returned non-identical bytes")
					}
				}()
			}
			wg.Wait()
			close(errs)
			for callErr := range errs {
				t.Fatalf("concurrent DiscoverMissingEvidence error: %v", callErr)
			}

			stateAfter, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(after): %v", err)
			}
			if stateBefore.Digest != stateAfter.Digest {
				t.Fatalf("DiscoverMissingEvidence mutated household state: before=%s after=%s", stateBefore.Digest, stateAfter.Digest)
			}
			assertStoreVerifiesClean(t, st)
		})
	}
}

func TestDiscoverMissingEvidenceEmptyEstimatedAndPerPersonTax(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "memory")

	// Empty household -> complete: true, items: [].
	emptyRes := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{AsOf: "2026-06-30"})
	if !emptyRes.Complete || len(emptyRes.Items) != 0 || emptyRes.Summary != (MissingEvidenceSummary{}) {
		t.Fatalf("empty household expected complete empty result, got %+v", emptyRes)
	}

	// Add person + property with estimated /currentValue (not verified) -> surfaces missing_evidence with currentState == estimated.
	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		Payload:     HouseholdEntity{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
		Property: RealEstateProperty{
			ID:                        "home-est",
			Name:                      "Estimated Home",
			Kind:                      "primary_residence",
			Owner:                     "alex",
			PurchaseDate:              "2022-01-01",
			PrimaryResidenceStartDate: "2022-01-01",
			PrimaryResidenceEndDate:   "2026-06-30",
			PurchasePrice:             USDFromCents(45000000),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	estEv := saveTestEvidence(t, h, "2026-06-15", EvidenceRef{
		ID:                 "ev-est-val",
		TargetRef:          "property:home-est",
		FieldPath:          "/currentValue",
		Value:              usdVal(51000000),
		EffectiveDate:      "2026-06-15",
		ObservedAt:         "2026-06-15T12:00:00Z",
		ExtractionMethod:   EvidenceMethodManualEntry,
		QualityState:       EvidenceQualityEstimated,
		VerificationStatus: EvidenceVerificationUnverified,
	})

	estRes := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{
		AsOf:       "2026-06-30",
		Scopes:     []EvidenceScope{EvidenceScopeRealEstateDebt},
		TargetRefs: []EvidenceTargetRef{"property:home-est"},
	})
	valItem := mustFindMissingItem(t, estRes, EvidenceScopeRealEstateDebt, "property:home-est", "/currentValue", MissingEvidenceCodeMissing)
	if valItem.CurrentState != EffectiveEvidenceEstimated {
		t.Fatalf("estimated /currentValue CurrentState = %q, want estimated", valItem.CurrentState)
	}
	if !slices.Equal(valItem.ExistingEvidenceIDs, []string{estEv.Payload.ID}) {
		t.Fatalf("estimated /currentValue ExistingEvidenceIDs = %v, want [%s]", valItem.ExistingEvidenceIDs, estEv.Payload.ID)
	}

	// Verify per-person tax:2025/alex (percent-encoded as tax:2025%2Falex) satisfies prior-year retirement_tax requirement.
	personTaxRef := mustFormatEvidenceTarget(t, EvidenceTargetTax, "2025/alex")
	mustSaveVerifiedEvidence(t, h, "ev-tax-alex-status", personTaxRef, "/filingStatus", strVal("single"), "2026-06-20", "alex", "")
	mustSaveVerifiedEvidence(t, h, "ev-tax-alex-agi", personTaxRef, "/adjustedGrossIncome", usdVal(12500000), "2026-06-20", "alex", "")
	taxRes := mustDiscoverMissingEvidence(t, h, DiscoverMissingEvidenceRequest{
		AsOf:   "2026-06-30",
		Scopes: []EvidenceScope{EvidenceScopeRetirementTax},
	})
	if !taxRes.Complete || len(taxRes.Items) != 0 {
		t.Fatalf("per-person tax:2025/alex should satisfy retirement_tax, got %+v", taxRes)
	}
	assertStoreVerifiesClean(t, st)
}
