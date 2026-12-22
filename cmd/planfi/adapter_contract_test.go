package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

// syntheticExternalAdapter demonstrates an external Go adapter (e.g.
// planfi-adapters) built exclusively against the public planning and household
// packages with zero internal/* imports and zero network I/O.
type syntheticExternalAdapter struct {
	primarySourceID   string
	secondarySourceID string
}

func newSyntheticExternalAdapter() syntheticExternalAdapter {
	return syntheticExternalAdapter{
		primarySourceID:   "ext-broker-stmt",
		secondarySourceID: "ext-fast-agg",
	}
}

func (a syntheticExternalAdapter) primaryDataSource() planning.DataSource {
	maxStale3 := 3
	priceRank10 := 10
	return planning.DataSource{
		ID:            a.primarySourceID,
		Name:          "External Statement & Payroll Adapter",
		Kind:          planning.DataSourceKindStatementFile,
		ProviderLabel: "synthetic-external-go",
		SupportedDomains: []planning.DataSourceDomain{
			planning.DataSourceDomainTransactions,
			planning.DataSourceDomainBalances,
			planning.DataSourceDomainHoldings,
			planning.DataSourceDomainPrices,
			planning.DataSourceDomainPayroll,
		},
		ValuationPolicy: planning.ValuationPolicyObserved,
		DomainPolicies: map[planning.DataSourceDomain]planning.DomainFreshnessPolicy{
			planning.DataSourceDomainPrices: {GlobalAuthorityRank: &priceRank10},
		},
		Bindings: []planning.AccountSourceBinding{
			{
				TargetRef:         "bank:checking",
				ExternalAccountID: "ext-bank-checking-01",
				BankAccountKind:   planning.BankAccountKindDeposit,
				SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainTransactions, planning.DataSourceDomainBalances},
				DomainAuthority: map[planning.DataSourceDomain]int{
					planning.DataSourceDomainTransactions: 10,
					planning.DataSourceDomainBalances:     10,
				},
				MaxStaleDays: &maxStale3,
			},
			{
				TargetRef:         "account:taxable-main",
				ExternalAccountID: "ext-acct-taxable-01",
				SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainBalances, planning.DataSourceDomainHoldings},
				DomainAuthority: map[planning.DataSourceDomain]int{
					planning.DataSourceDomainBalances: 10,
					planning.DataSourceDomainHoldings: 10,
				},
				MaxStaleDays: &maxStale3,
			},
			{
				TargetRef:         "entity:alex",
				ExternalAccountID: "ext-payroll-alex-01",
				SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainPayroll},
				DomainAuthority: map[planning.DataSourceDomain]int{
					planning.DataSourceDomainPayroll: 10,
				},
			},
		},
	}
}

func (a syntheticExternalAdapter) secondaryDataSource() planning.DataSource {
	maxStale3 := 3
	return planning.DataSource{
		ID:            a.secondarySourceID,
		Name:          "External Fast Aggregator Adapter",
		Kind:          planning.DataSourceKindAggregator,
		ProviderLabel: "synthetic-external-agg",
		SupportedDomains: []planning.DataSourceDomain{
			planning.DataSourceDomainTransactions,
			planning.DataSourceDomainBalances,
			planning.DataSourceDomainHoldings,
		},
		ValuationPolicy: planning.ValuationPolicyObserved,
		Bindings: []planning.AccountSourceBinding{
			{
				TargetRef:         "bank:checking",
				ExternalAccountID: "agg-bank-checking-01",
				BankAccountKind:   planning.BankAccountKindDeposit,
				SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainTransactions, planning.DataSourceDomainBalances},
				DomainAuthority: map[planning.DataSourceDomain]int{
					planning.DataSourceDomainTransactions: 20,
					planning.DataSourceDomainBalances:     20,
				},
				MaxStaleDays: &maxStale3,
			},
			{
				TargetRef:         "account:taxable-main",
				ExternalAccountID: "agg-acct-taxable-01",
				SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainBalances, planning.DataSourceDomainHoldings},
				DomainAuthority: map[planning.DataSourceDomain]int{
					planning.DataSourceDomainBalances: 20,
					planning.DataSourceDomainHoldings: 20,
				},
				MaxStaleDays: &maxStale3,
			},
		},
	}
}

func (a syntheticExternalAdapter) buildContractFixture(t *testing.T) planning.AdapterContractFixture {
	t.Helper()

	quotePrice, err := planning.ParseUnitPrice("284.25")
	if err != nil {
		t.Fatalf("ParseUnitPrice: %v", err)
	}
	fedTax := planning.USDFromCents(100_000)
	stateTax := planning.USDFromCents(30_000)
	ssTax := planning.USDFromCents(31_000)
	medTax := planning.USDFromCents(7_250)
	preTax401k := planning.USDFromCents(50_000)
	hsaContrib := planning.USDFromCents(15_000)
	healthIns := planning.USDFromCents(16_750)

	bridgeSecret := "SyntheticExternalBridgePass8811"
	bearerSecret := "tok_ext_adapter_secret_5544"

	dupRankSource := planning.SaveDataSourceRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.DataSource{
			ID:               "ext-dup-rank",
			Name:             "Duplicate Rank Adapter",
			Kind:             planning.DataSourceKindCustom,
			SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainBalances},
			ValuationPolicy:  planning.ValuationPolicyObserved,
			Bindings: []planning.AccountSourceBinding{{
				TargetRef:         "account:taxable-main",
				ExternalAccountID: "dup-acct-01",
				SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainBalances},
				DomainAuthority:   map[planning.DataSourceDomain]int{planning.DataSourceDomainBalances: 10},
			}},
		},
	}

	secretSource := planning.SaveDataSourceRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.DataSource{
			ID:               "ext-secret-source",
			Name:             "Credential Leaking Adapter",
			Kind:             planning.DataSourceKindAggregator,
			SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
			ValuationPolicy:  planning.ValuationPolicyObserved,
			Notes:            "https://bridgeUser:" + bridgeSecret + "@bridge.example.org/simplefin",
		},
	}

	return planning.AdapterContractFixture{
		SeedHousehold: func(ctx context.Context, h *planning.Household) error {
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "taxable-main",
					Name:        "Taxable Brokerage",
					Owners:      []string{"Alex"},
					Institution: "Example Brokerage",
					Kind:        "brokerage",
					AsOf:        "2026-06-01",
					Balance:     planning.KnownBalance(planning.USDFromCents(1_000_000)),
				},
			}); err != nil {
				return err
			}
			_, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				EffectiveAt: "2026-01-01",
				Payload: planning.HouseholdEntity{
					ID:          "alex",
					Kind:        planning.HouseholdEntityPerson,
					DisplayName: "Alex",
				},
			})
			return err
		},
		Sources: []planning.SaveDataSourceRequest{
			{EffectiveAt: "2026-01-01", Payload: a.primaryDataSource()},
			{EffectiveAt: "2026-01-01", Payload: a.secondaryDataSource()},
		},
		IdempotencyReplay: &planning.AdapterIdempotencyScenario{
			Batch: planning.IngestNormalizedBatchRequest{
				SourceID: a.primarySourceID,
				BankTransactions: []planning.NormalizedBankTransaction{{
					ExternalRecordID: "ext-idem-tx-1",
					TargetRef:        "bank:checking",
					Status:           planning.SourceRecordStatePosted,
					EffectiveDate:    "2026-06-05",
					Amount:           planning.USDFromCents(-4275),
					Payee:            "Neighborhood Grocer",
					ObservedAt:       "2026-06-05T14:00:00Z",
				}},
				Quotes: []planning.NormalizedQuote{{
					ExternalRecordID: "ext-idem-quote-1",
					Symbol:           "VTI",
					Price:            quotePrice,
					AsOf:             "2026-06-05T20:00:00Z",
					ObservedAt:       "2026-06-05T20:05:00Z",
				}},
				PayrollObservations: []planning.NormalizedPayrollObservation{{
					ExternalRecordID:   "ext-idem-pay-1",
					TargetRef:          "entity:alex",
					EffectiveDate:      "2026-06-15",
					Employer:           "Example Corp",
					GrossPay:           planning.USDFromCents(500_000),
					NetPay:             planning.USDFromCents(250_000),
					FederalTaxWithheld: &fedTax,
					StateTaxWithheld:   &stateTax,
					SocialSecurityTax:  &ssTax,
					MedicareTax:        &medTax,
					PreTaxRetirement:   &preTax401k,
					HSAContribution:    &hsaContrib,
					HealthInsurance:    &healthIns,
					ObservedAt:         "2026-06-15T12:00:00Z",
				}},
			},
		},
		OverlappingWindowCoalescing: &planning.AdapterCoverageCoalescingScenario{
			DisjointWindows: []planning.RecordSyncCoverageRequest{
				{
					SourceID:       a.primarySourceID,
					Domain:         planning.DataSourceDomainTransactions,
					TargetRef:      "bank:checking",
					CoveredFrom:    "2026-01-01",
					CoveredThrough: "2026-01-31",
					LastSyncedAt:   "2026-02-01T10:00:00Z",
					Status:         planning.SyncCoverageStatusComplete,
					NewRecordCount: 8,
				},
				{
					SourceID:       a.primarySourceID,
					Domain:         planning.DataSourceDomainTransactions,
					TargetRef:      "bank:checking",
					CoveredFrom:    "2026-03-01",
					CoveredThrough: "2026-03-31",
					LastSyncedAt:   "2026-04-01T10:00:00Z",
					Status:         planning.SyncCoverageStatusComplete,
					NewRecordCount: 11,
				},
			},
			BackfillWindow: planning.RecordSyncCoverageRequest{
				SourceID:       a.primarySourceID,
				Domain:         planning.DataSourceDomainTransactions,
				TargetRef:      "bank:checking",
				CoveredFrom:    "2026-01-20",
				CoveredThrough: "2026-03-10",
				LastSyncedAt:   "2026-04-01T12:00:00Z",
				Status:         planning.SyncCoverageStatusComplete,
				NewRecordCount: 9,
				AllowBackfill:  true,
			},
			AssessRequest: planning.AssessSourceCoverageRequest{
				AsOf:          "2026-04-02",
				WindowFrom:    "2026-01-01",
				WindowThrough: "2026-03-31",
				SourceIDs:     []string{a.primarySourceID},
				TargetRefs:    []planning.SourceTargetRef{"bank:checking"},
				Domains:       []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
			},
			ExpectedMergedFrom:    "2026-01-01",
			ExpectedMergedThrough: "2026-03-31",
		},
		OutOfOrderObservations: &planning.AdapterOutOfOrderScenario{
			NewerBatch: planning.IngestNormalizedBatchRequest{
				SourceID: a.primarySourceID,
				BankTransactions: []planning.NormalizedBankTransaction{{
					ExternalRecordID:          "ext-post-ooo",
					TargetRef:                 "bank:checking",
					Status:                    planning.SourceRecordStatePosted,
					ReplacesPendingExternalID: "ext-pend-ooo",
					EffectiveDate:             "2026-06-12",
					Amount:                    planning.USDFromCents(-7125),
					Payee:                     "Hardware Supply",
					ObservedAt:                "2026-06-12T11:00:00Z",
				}},
				AccountValuations: []planning.NormalizedAccountValuation{{
					ExternalRecordID: "ext-val-0630",
					TargetRef:        "account:taxable-main",
					EffectiveDate:    "2026-06-30",
					Balance:          planning.USDFromCents(1_045_025),
					ObservedAt:       "2026-06-30T21:00:00Z",
				}},
			},
			StaleBatch: planning.IngestNormalizedBatchRequest{
				SourceID: a.primarySourceID,
				BankTransactions: []planning.NormalizedBankTransaction{{
					ExternalRecordID: "ext-pend-ooo",
					TargetRef:        "bank:checking",
					Status:           planning.SourceRecordStatePending,
					EffectiveDate:    "2026-06-11",
					Amount:           planning.USDFromCents(-7125),
					Payee:            "Hardware Supply",
					ObservedAt:       "2026-06-12T12:00:00Z",
				}},
				AccountValuations: []planning.NormalizedAccountValuation{{
					ExternalRecordID: "ext-val-0615",
					TargetRef:        "account:taxable-main",
					EffectiveDate:    "2026-06-15",
					Balance:          planning.USDFromCents(1_020_000),
					ObservedAt:       "2026-06-30T22:00:00Z",
				}},
			},
		},
		PendingToPostedAndExpiry: &planning.AdapterPendingLifecycleScenario{
			PendingBatch: planning.IngestNormalizedBatchRequest{
				SourceID: a.primarySourceID,
				BankTransactions: []planning.NormalizedBankTransaction{
					{
						ExternalRecordID: "ext-auth-1",
						TargetRef:        "bank:checking",
						Status:           planning.SourceRecordStatePending,
						EffectiveDate:    "2026-06-08",
						AuthorizedDate:   "2026-06-08",
						Amount:           planning.USDFromCents(-4500),
						Payee:            "Local Cafe",
						ObservedAt:       "2026-06-08T19:00:00Z",
					},
					{
						ExternalRecordID: "ext-hold-1",
						TargetRef:        "bank:checking",
						Status:           planning.SourceRecordStatePending,
						EffectiveDate:    "2026-06-08",
						AuthorizedDate:   "2026-06-08",
						Amount:           planning.USDFromCents(-10_000),
						Payee:            "Station Hold",
						ObservedAt:       "2026-06-08T19:30:00Z",
					},
				},
			},
			SettlementBatch: planning.IngestNormalizedBatchRequest{
				SourceID: a.primarySourceID,
				BankTransactions: []planning.NormalizedBankTransaction{
					{
						ExternalRecordID:          "ext-settled-1",
						TargetRef:                 "bank:checking",
						Status:                    planning.SourceRecordStatePosted,
						ReplacesPendingExternalID: "ext-auth-1",
						EffectiveDate:             "2026-06-10",
						AuthorizedDate:            "2026-06-08",
						Amount:                    planning.USDFromCents(-5400),
						Payee:                     "Local Cafe",
						ObservedAt:                "2026-06-10T09:00:00Z",
					},
					{
						ExternalRecordID: "ext-hold-1",
						TargetRef:        "bank:checking",
						Status:           planning.SourceRecordStateExpired,
						EffectiveDate:    "2026-06-10",
						AuthorizedDate:   "2026-06-08",
						Amount:           planning.USDFromCents(-10_000),
						Payee:            "Station Hold",
						ObservedAt:       "2026-06-10T09:00:00Z",
					},
				},
			},
			TargetRef: "bank:checking",
			Domain:    planning.DataSourceDomainTransactions,
			AsOf:      "2026-06-10",
		},
		StaleVsNoActivityFreshness: &planning.AdapterFreshnessScenario{
			NoActivityUpdate: planning.RecordSyncCoverageRequest{
				SourceID:       a.secondarySourceID,
				Domain:         planning.DataSourceDomainTransactions,
				TargetRef:      "bank:checking",
				CoveredFrom:    "2026-06-01",
				CoveredThrough: "2026-06-10",
				LastSyncedAt:   "2026-06-10T18:00:00Z",
				Status:         planning.SyncCoverageStatusNoActivity,
				NewRecordCount: 0,
			},
			FreshAsOf: "2026-06-13",
			StaleAsOf: "2026-06-14",
			PartialFailureUpdate: &planning.RecordSyncCoverageRequest{
				SourceID:       a.secondarySourceID,
				Domain:         planning.DataSourceDomainTransactions,
				TargetRef:      "bank:checking",
				LastSyncedAt:   "2026-06-11T18:00:00Z",
				Status:         planning.SyncCoverageStatusPartialFailure,
				NewRecordCount: 0,
				ErrorCode:      "RATE_LIMITED",
				ErrorMessage:   "upstream rate limited",
				ResumeCursor:   "page-cursor-02",
			},
		},
		MultiSourcePrecedence: &planning.AdapterMultiSourceScenario{
			AuthoritativeBatch: planning.IngestNormalizedBatchRequest{
				SourceID: a.primarySourceID,
				AccountValuations: []planning.NormalizedAccountValuation{{
					ExternalRecordID: "prim-val-0630",
					TargetRef:        "account:taxable-main",
					EffectiveDate:    "2026-06-30",
					Balance:          planning.USDFromCents(1_045_025),
					ObservedAt:       "2026-06-30T21:00:00Z",
				}},
			},
			CorroboratingBatch: planning.IngestNormalizedBatchRequest{
				SourceID: a.secondarySourceID,
				AccountValuations: []planning.NormalizedAccountValuation{{
					ExternalRecordID: "agg-val-match-0630",
					TargetRef:        "account:taxable-main",
					EffectiveDate:    "2026-06-30",
					Balance:          planning.USDFromCents(1_045_025),
					ObservedAt:       "2026-06-30T21:30:00Z",
				}},
			},
			ConflictingBatch: planning.IngestNormalizedBatchRequest{
				SourceID: a.secondarySourceID,
				AccountValuations: []planning.NormalizedAccountValuation{{
					ExternalRecordID: "agg-val-conflict-0630",
					TargetRef:        "account:taxable-main",
					EffectiveDate:    "2026-06-30",
					Balance:          planning.USDFromCents(1_044_980),
					ObservedAt:       "2026-06-30T22:00:00Z",
				}},
			},
			DuplicateRankSource: &dupRankSource,
		},
		SecretCredentialRejection: &planning.AdapterSecretRejectionScenario{
			SecretBatch: planning.IngestNormalizedBatchRequest{
				SourceID: a.secondarySourceID,
				BankTransactions: []planning.NormalizedBankTransaction{{
					ExternalRecordID: "ext-secret-tx",
					TargetRef:        "bank:checking",
					Status:           planning.SourceRecordStatePosted,
					EffectiveDate:    "2026-06-10",
					Amount:           planning.USDFromCents(-1995),
					Payee:            "Authorization: Bearer " + bearerSecret,
					Memo:             "https://bridgeUser:" + bridgeSecret + "@bridge.example.org/simplefin",
					ObservedAt:       "2026-06-10T12:00:00Z",
				}},
			},
			SecretTokens: []string{bridgeSecret, bearerSecret},
			SecretSource: &secretSource,
		},
		FailClosedConflictRollback: &planning.AdapterConflictRollbackScenario{
			SetupBatches: []planning.IngestNormalizedBatchRequest{{
				SourceID: a.primarySourceID,
				BankTransactions: []planning.NormalizedBankTransaction{{
					ExternalRecordID: "ext-locked-tx",
					TargetRef:        "bank:checking",
					Status:           planning.SourceRecordStatePosted,
					EffectiveDate:    "2026-06-05",
					Amount:           planning.USDFromCents(-3500),
					Payee:            "Utility Co",
					ObservedAt:       "2026-06-05T12:00:00Z",
				}},
			}},
			ConflictingBatch: planning.IngestNormalizedBatchRequest{
				SourceID: a.primarySourceID,
				BankTransactions: []planning.NormalizedBankTransaction{
					{
						ExternalRecordID: "ext-sibling-rollback",
						TargetRef:        "bank:checking",
						Status:           planning.SourceRecordStatePosted,
						EffectiveDate:    "2026-06-06",
						Amount:           planning.USDFromCents(-1800),
						Payee:            "Bookstore",
						ObservedAt:       "2026-06-06T12:00:00Z",
					},
					{
						ExternalRecordID: "ext-locked-tx",
						TargetRef:        "bank:checking",
						Status:           planning.SourceRecordStatePosted,
						EffectiveDate:    "2026-06-05",
						Amount:           planning.USDFromCents(-3600),
						Payee:            "Utility Co",
						ObservedAt:       "2026-06-06T12:00:00Z",
					},
				},
				CoverageUpdate: &planning.RecordSyncCoverageRequest{
					SourceID:       a.primarySourceID,
					Domain:         planning.DataSourceDomainTransactions,
					TargetRef:      "bank:checking",
					CoveredFrom:    "2026-06-01",
					CoveredThrough: "2026-06-06",
					LastSyncedAt:   "2026-06-06T12:05:00Z",
					Status:         planning.SyncCoverageStatusComplete,
					NewRecordCount: 2,
				},
			},
		},
	}
}

func TestAdapterContractOfflineZeroHTTPAndLifecycle(t *testing.T) {
	previous := http.DefaultTransport
	http.DefaultTransport = offlineTransport{t}
	defer func() { http.DefaultTransport = previous }()

	adapter := newSyntheticExternalAdapter()
	fixture := adapter.buildContractFixture(t)

	// Step 1: Pure offline dry-run validation with zero DB and zero HTTP.
	valReport, err := planning.ValidateNormalizedBatchOffline(
		adapter.primaryDataSource(),
		fixture.IdempotencyReplay.Batch,
	)
	if err != nil {
		t.Fatalf("ValidateNormalizedBatchOffline unexpected error: %v", err)
	}
	if !valReport.Valid || valReport.SecretRejected || len(valReport.Issues) != 0 || valReport.TotalItems != 3 {
		t.Fatalf("expected valid 3-item offline report, got %+v", valReport)
	}

	// Step 2: Full 8-check deterministic offline conformance harness against
	// isolated in-memory stores.
	newStore := func() household.Store { return memory.New() }
	report, err := planning.VerifyAdapterContract(t.Context(), newStore, fixture)
	if err != nil {
		t.Fatalf("VerifyAdapterContract unexpected error: %v", err)
	}
	if !report.Passed || report.TotalChecks != 8 || report.PassedCount != 8 || report.FailedCount != 0 {
		t.Fatalf("expected all 8 adapter contract checks to pass offline, got %+v", report)
	}
}

func TestAdapterContractCatchesMalformedAndSecretPayloadsOffline(t *testing.T) {
	previous := http.DefaultTransport
	http.DefaultTransport = offlineTransport{t}
	defer func() { http.DefaultTransport = previous }()

	adapter := newSyntheticExternalAdapter()
	primary := adapter.primaryDataSource()

	t.Run("ValidateNormalizedBatchOffline catches unbound, duplicate, payroll contradiction, and credentials without echo", func(t *testing.T) {
		secretPass := "SyntheticContractSecret9900"
		ded := planning.USDFromCents(200_000)

		malformed := planning.IngestNormalizedBatchRequest{
			SourceID: primary.ID,
			BankTransactions: []planning.NormalizedBankTransaction{
				{
					ExternalRecordID: "dup-1",
					TargetRef:        "bank:checking",
					Status:           planning.SourceRecordStatePosted,
					EffectiveDate:    "2026-06-10",
					Amount:           planning.USDFromCents(-1000),
					Payee:            "Valid Store",
					ObservedAt:       "2026-06-10T12:00:00Z",
				},
				{
					ExternalRecordID: "dup-1",
					TargetRef:        "bank:checking",
					Status:           planning.SourceRecordStatePosted,
					EffectiveDate:    "2026-06-10",
					Amount:           planning.USDFromCents(-1000),
					Payee:            "Valid Store",
					ObservedAt:       "2026-06-10T12:00:00Z",
				},
				{
					ExternalRecordID: "unbound-1",
					TargetRef:        "bank:missing-account",
					Status:           planning.SourceRecordStatePosted,
					EffectiveDate:    "2026-06-10",
					Amount:           planning.USDFromCents(-500),
					Payee:            "Other Store",
					ObservedAt:       "2026-06-10T12:00:00Z",
				},
				{
					ExternalRecordID: "secret-1",
					TargetRef:        "bank:checking",
					Status:           planning.SourceRecordStatePosted,
					EffectiveDate:    "2026-06-10",
					Amount:           planning.USDFromCents(-500),
					Payee:            "Store",
					Memo:             "https://user:" + secretPass + "@bridge.example.org/v1",
					ObservedAt:       "2026-06-10T12:00:00Z",
				},
			},
			PayrollObservations: []planning.NormalizedPayrollObservation{{
				ExternalRecordID:   "pay-bad-1",
				TargetRef:          "entity:alex",
				EffectiveDate:      "2026-06-15",
				Employer:           "Example Corp",
				GrossPay:           planning.USDFromCents(500_000),
				NetPay:             planning.USDFromCents(299_999), // off by $0.01
				FederalTaxWithheld: &ded,
				ObservedAt:         "2026-06-15T12:00:00Z",
			}},
		}

		rep, err := planning.ValidateNormalizedBatchOffline(primary, malformed)
		if err != nil {
			t.Fatalf("ValidateNormalizedBatchOffline unexpected error: %v", err)
		}
		if rep.Valid || !rep.SecretRejected {
			t.Fatalf("expected Valid=false SecretRejected=true, got %+v", rep)
		}
		gotCodes := map[string]bool{}
		for _, issue := range rep.Issues {
			gotCodes[issue.Code] = true
		}
		for _, want := range []string{
			planning.AdapterValidationCodeDuplicateExternalID,
			planning.AdapterValidationCodeUnboundTarget,
			planning.AdapterValidationCodeSecretMaterialRejected,
			planning.AdapterValidationCodeArithmeticContradiction,
		} {
			if !gotCodes[want] {
				t.Fatalf("expected code %q in offline validation report, got %+v", want, rep.Issues)
			}
		}
		encoded, err := json.Marshal(rep)
		if err != nil {
			t.Fatalf("marshal report: %v", err)
		}
		if strings.Contains(string(encoded), secretPass) {
			t.Fatalf("offline validation report echoed secret token: %s", string(encoded))
		}
	})

	t.Run("VerifyAdapterContract catches broken adapter fixture deterministically", func(t *testing.T) {
		broken := adapter.buildContractFixture(t)
		// Break two independent invariants: unbound idempotency target and missing rollback conflict.
		broken.IdempotencyReplay.Batch.BankTransactions[0].TargetRef = "bank:unknown"
		broken.FailClosedConflictRollback.ConflictingBatch.BankTransactions[1].ExternalRecordID = "non-conflicting-tx"

		newStore := func() household.Store { return memory.New() }
		rep, err := planning.VerifyAdapterContract(t.Context(), newStore, broken)
		if err != nil {
			t.Fatalf("VerifyAdapterContract unexpected error: %v", err)
		}
		if rep.Passed || rep.FailedCount != 2 || rep.PassedCount != 6 {
			t.Fatalf("expected 6 passed / 2 failed, got %+v", rep)
		}
		failed := map[string]bool{}
		for _, chk := range rep.Checks {
			if !chk.Passed {
				if chk.Failure == "" {
					t.Fatalf("failed check %q missing failure diagnostic", chk.Name)
				}
				failed[chk.Name] = true
			}
		}
		if !failed[planning.AdapterCheckIdempotencyReplay] || !failed[planning.AdapterCheckFailClosedConflictRollback] {
			t.Fatalf("expected idempotency_replay and fail_closed_conflict_rollback to fail, got %+v", failed)
		}
	})
}
