package planning

import (
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
)

func TestAdapterConformanceFileHasZeroTestingOrNetImports(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "adapter_conformance.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse adapter_conformance.go imports: %v", err)
	}
	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if path == "testing" || strings.HasPrefix(path, "testing/") ||
			path == "net" || path == "net/http" || strings.HasPrefix(path, "net/") {
			t.Fatalf("adapter_conformance.go must not import forbidden package %q", path)
		}
	}
}

func sampleComprehensiveAdapterSource() DataSource {
	maxStale3 := 3
	priceRank10 := 10
	return DataSource{
		ID:            "synthetic-primary",
		Name:          "Synthetic Primary Feed",
		Kind:          DataSourceKindAggregator,
		ProviderLabel: "synthetic-offline",
		SupportedDomains: []DataSourceDomain{
			DataSourceDomainTransactions,
			DataSourceDomainBalances,
			DataSourceDomainStatements,
			DataSourceDomainHoldings,
			DataSourceDomainTaxLots,
			DataSourceDomainPrices,
			DataSourceDomainLiabilities,
			DataSourceDomainPayroll,
		},
		ValuationPolicy: ValuationPolicyObserved,
		DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
			DataSourceDomainPrices: {
				GlobalAuthorityRank: &priceRank10,
			},
		},
		Bindings: []AccountSourceBinding{
			{
				TargetRef:         "bank:checking",
				ExternalAccountID: "ext-chk-1",
				BankAccountKind:   BankAccountKindDeposit,
				SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
				DomainAuthority: map[DataSourceDomain]int{
					DataSourceDomainTransactions: 10,
					DataSourceDomainBalances:     10,
				},
				MaxStaleDays: &maxStale3,
			},
			{
				TargetRef:         "card:sapphire",
				ExternalAccountID: "ext-card-1",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainStatements},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainStatements: 10},
			},
			{
				TargetRef:         "account:vanguard-taxable",
				ExternalAccountID: "ext-vg-1",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances, DataSourceDomainHoldings, DataSourceDomainTaxLots},
				DomainAuthority: map[DataSourceDomain]int{
					DataSourceDomainTransactions: 10,
					DataSourceDomainBalances:     10,
					DataSourceDomainHoldings:     10,
					DataSourceDomainTaxLots:      10,
				},
			},
			{
				TargetRef:         "other:cold-vault",
				ExternalAccountID: "ext-other-1",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
			},
			{
				TargetRef:         "loan:mortgage-1",
				ExternalAccountID: "ext-loan-1",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainLiabilities},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainLiabilities: 10},
			},
			{
				TargetRef:         "entity:alex",
				ExternalAccountID: "ext-pay-1",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainPayroll},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainPayroll: 10},
			},
		},
	}
}

func TestValidateNormalizedBatchOfflinePassAndFailures(t *testing.T) {
	t.Parallel()

	src := sampleComprehensiveAdapterSource()
	shares := mustPortfolioShares(t, "10")
	tradePrice := USDFromCents(10_000)
	quotePrice := mustPortfolioUnitPrice(t, "275.50")

	validBatch := IngestNormalizedBatchRequest{
		SourceID: src.ID,
		DryRun:   true,
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "tx-1",
			TargetRef:        "bank:checking",
			Status:           SourceRecordStatePosted,
			EffectiveDate:    "2026-06-10",
			Amount:           USDFromCents(-4500),
			Payee:            "Neighborhood Bistro",
			ObservedAt:       "2026-06-10T12:00:00Z",
		}},
		BankBalances: []NormalizedBankBalance{{
			ExternalRecordID: "bal-1",
			TargetRef:        "bank:checking",
			EffectiveDate:    "2026-06-10",
			Balance:          USDFromCents(250_000),
			ObservedAt:       "2026-06-10T12:00:00Z",
		}},
		CardStatements: []NormalizedCardStatement{{
			ExternalRecordID:   "stmt-1",
			TargetRef:          "card:sapphire",
			StatementCloseDate: "2026-06-05",
			PaymentDate:        "2026-06-25",
			StatementBalance:   USDFromCents(0),
			ObservedAt:         "2026-06-10T12:00:00Z",
		}},
		BrokerageActivities: []NormalizedBrokerageActivity{{
			ExternalRecordID: "brok-1",
			TargetRef:        "account:vanguard-taxable",
			Status:           SourceRecordStatePosted,
			Kind:             NormalizedBrokerageKindBuy,
			EffectiveDate:    "2026-06-10",
			Symbol:           "VTI",
			Shares:           shares,
			Price:            &tradePrice,
			ObservedAt:       "2026-06-10T12:00:00Z",
		}},
		AccountValuations: []NormalizedAccountValuation{{
			ExternalRecordID: "val-1",
			TargetRef:        "account:vanguard-taxable",
			EffectiveDate:    "2026-06-10",
			Balance:          USDFromCents(1_045_025),
			ObservedAt:       "2026-06-10T12:00:00Z",
		}},
		Quotes: []NormalizedQuote{{
			ExternalRecordID: "q-1",
			Symbol:           "VTI",
			Price:            quotePrice,
			AsOf:             "2026-06-10T20:00:00Z",
			ObservedAt:       "2026-06-10T20:05:00Z",
		}},
		LiabilityBalances: []NormalizedLiabilityBalance{{
			ExternalRecordID: "loan-1",
			TargetRef:        "loan:mortgage-1",
			EffectiveDate:    "2026-06-10",
			RemainingBalance: USDFromCents(35_000_000),
			ObservedAt:       "2026-06-10T12:00:00Z",
		}},
		PayrollObservations: []NormalizedPayrollObservation{{
			ExternalRecordID:   "pay-1",
			TargetRef:          "entity:alex",
			EffectiveDate:      "2026-06-15",
			Employer:           "Acme Labs",
			GrossPay:           USDFromCents(500_000),
			NetPay:             USDFromCents(250_000),
			FederalTaxWithheld: portfolioUSDPtr(100_000),
			StateTaxWithheld:   portfolioUSDPtr(30_000),
			SocialSecurityTax:  portfolioUSDPtr(31_000),
			MedicareTax:        portfolioUSDPtr(7_250),
			PreTaxRetirement:   portfolioUSDPtr(50_000),
			HSAContribution:    portfolioUSDPtr(15_000),
			HealthInsurance:    portfolioUSDPtr(16_750),
			ObservedAt:         "2026-06-15T12:00:00Z",
		}},
		CoverageUpdate: &RecordSyncCoverageRequest{
			SourceID:       src.ID,
			Domain:         DataSourceDomainTransactions,
			TargetRef:      "bank:checking",
			CoveredFrom:    "2026-06-01",
			CoveredThrough: "2026-06-10",
			LastSyncedAt:   "2026-06-10T12:05:00Z",
			Status:         SyncCoverageStatusComplete,
			NewRecordCount: 1,
		},
	}

	t.Run("valid comprehensive batch passes cleanly", func(t *testing.T) {
		rep, err := ValidateNormalizedBatchOffline(src, validBatch)
		if err != nil {
			t.Fatalf("ValidateNormalizedBatchOffline unexpected error: %v", err)
		}
		if !rep.Valid || rep.SecretRejected || len(rep.Issues) != 0 || rep.TotalItems != 8 || !rep.HasCoverage || rep.SourceID != src.ID {
			t.Fatalf("expected valid 8-item report with coverage, got %+v", rep)
		}
	})

	t.Run("structured failures on malformed, unbound, duplicate, and payroll contradiction", func(t *testing.T) {
		badBatch := IngestNormalizedBatchRequest{
			SourceID: "wrong-source",
			BankTransactions: []NormalizedBankTransaction{
				{
					ExternalRecordID: "dup-tx",
					TargetRef:        "bank:checking",
					Status:           SourceRecordStatePosted,
					EffectiveDate:    "2026-06-10",
					Amount:           USDFromCents(-1000),
					Payee:            "Coffee Shop",
					ObservedAt:       "2026-06-10T12:00:00Z",
				},
				{
					ExternalRecordID: "dup-tx",
					TargetRef:        "bank:checking",
					Status:           SourceRecordStatePosted,
					EffectiveDate:    "2026-06-10",
					Amount:           USDFromCents(-1000),
					Payee:            "Coffee Shop",
					ObservedAt:       "2026-06-10T12:00:00Z",
				},
				{
					ExternalRecordID: "unbound-tx",
					TargetRef:        "bank:savings-unbound",
					Status:           SourceRecordStatePosted,
					EffectiveDate:    "2026-06-10",
					Amount:           USDFromCents(-500),
					Payee:            "Bakery",
					ObservedAt:       "2026-06-10T12:00:00Z",
				},
			},
			BrokerageActivities: []NormalizedBrokerageActivity{{
				ExternalRecordID: "bad-buy",
				TargetRef:        "account:vanguard-taxable",
				Status:           SourceRecordStatePosted,
				Kind:             NormalizedBrokerageKindBuy,
				EffectiveDate:    "2026-06-10",
				Symbol:           "VTI",
				// Missing required Shares and Price for buy
				ObservedAt: "2026-06-10T12:00:00Z",
			}},
			AccountValuations: []NormalizedAccountValuation{{
				ExternalRecordID: "bad-other-holdings",
				TargetRef:        "other:cold-vault",
				EffectiveDate:    "2026-06-10",
				Balance:          USDFromCents(500_000),
				Holdings:         []InvestmentHolding{{Name: "VTI", Symbol: "VTI", Value: USDFromCents(500_000)}},
				ObservedAt:       "2026-06-10T12:00:00Z",
			}},
			Quotes: []NormalizedQuote{{
				ExternalRecordID: "bad-quote-zero",
				Symbol:           "VTI",
				Price:            mustPortfolioUnitPrice(t, "0"),
				AsOf:             "2026-06-10T20:00:00Z",
				ObservedAt:       "2026-06-10T20:05:00Z",
			}},
			PayrollObservations: []NormalizedPayrollObservation{{
				// Financial Case 4 contradiction: $5,000.00 - $2,500.00 != $2,499.99
				ExternalRecordID:   "bad-pay",
				TargetRef:          "entity:alex",
				EffectiveDate:      "2026-06-15",
				Employer:           "Acme Labs",
				GrossPay:           USDFromCents(500_000),
				NetPay:             USDFromCents(249_999),
				FederalTaxWithheld: portfolioUSDPtr(250_000),
				ObservedAt:         "2026-06-15T12:00:00Z",
			}},
		}

		rep, err := ValidateNormalizedBatchOffline(src, badBatch)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Valid || rep.SecretRejected {
			t.Fatalf("expected Valid=false SecretRejected=false, got %+v", rep)
		}
		codes := make(map[string]bool)
		for _, issue := range rep.Issues {
			codes[issue.Code] = true
		}
		for _, want := range []string{
			AdapterValidationCodeSourceIDMismatch,
			AdapterValidationCodeDuplicateExternalID,
			AdapterValidationCodeUnboundTarget,
			AdapterValidationCodeInvalidItemPayload,
			AdapterValidationCodeArithmeticContradiction,
		} {
			if !codes[want] {
				t.Fatalf("expected issue code %q in report, got issues: %+v", want, rep.Issues)
			}
		}
	})

	t.Run("unsupported domain on source and coverageUpdate", func(t *testing.T) {
		limited := src
		limited.SupportedDomains = []DataSourceDomain{DataSourceDomainTransactions}
		limited.DomainPolicies = nil
		limited.Bindings = []AccountSourceBinding{{
			TargetRef:         "bank:checking",
			ExternalAccountID: "ext-chk-1",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
		}}
		batch := IngestNormalizedBatchRequest{
			SourceID: limited.ID,
			Quotes: []NormalizedQuote{{
				ExternalRecordID: "q-unsupported",
				Symbol:           "VTI",
				Price:            quotePrice,
				AsOf:             "2026-06-10T20:00:00Z",
				ObservedAt:       "2026-06-10T20:05:00Z",
			}},
			CoverageUpdate: &RecordSyncCoverageRequest{
				SourceID:       limited.ID,
				Domain:         DataSourceDomainBalances,
				TargetRef:      "bank:checking",
				CoveredFrom:    "2026-06-01",
				CoveredThrough: "2026-06-10",
				LastSyncedAt:   "2026-06-10T12:05:00Z",
				Status:         SyncCoverageStatusComplete,
				NewRecordCount: 1,
			},
		}
		rep, err := ValidateNormalizedBatchOffline(limited, batch)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Valid || len(rep.Issues) < 2 {
			t.Fatalf("expected >=2 unsupported_domain issues, got %+v", rep)
		}
		for _, issue := range rep.Issues {
			if issue.Code != AdapterValidationCodeUnsupportedDomain {
				t.Fatalf("expected unsupported_domain, got %+v", issue)
			}
		}
	})

	t.Run("secret and credential material rejected with zero token echo", func(t *testing.T) {
		bridgePass := "SyntheticBridgePass9876"
		bearerTok := "tok_synthetic_bearer_9911"
		plaidTok := "access-production-" + "11223344-5566-7788-99aa-bbccddeeff00"
		queryKey := "key_synthetic_8822"

		badSrc := src
		badSrc.Notes = "https://AABBCC:" + bridgePass + "@beta-bridge.example.org/simplefin"

		secretBatch := IngestNormalizedBatchRequest{
			SourceID: src.ID,
			BankTransactions: []NormalizedBankTransaction{
				{
					ExternalRecordID: plaidTok,
					TargetRef:        "bank:checking",
					Status:           SourceRecordStatePosted,
					EffectiveDate:    "2026-06-10",
					Amount:           USDFromCents(-1200),
					Payee:            "Authorization: Bearer " + bearerTok,
					ObservedAt:       "2026-06-10T12:00:00Z",
				},
			},
			CoverageUpdate: &RecordSyncCoverageRequest{
				SourceID:       src.ID,
				Domain:         DataSourceDomainTransactions,
				TargetRef:      "bank:checking",
				LastSyncedAt:   "2026-06-10T12:05:00Z",
				Status:         SyncCoverageStatusPartialFailure,
				NewRecordCount: 0,
				ErrorCode:      "UPSTREAM_ERR",
				ErrorMessage:   "failed at https://api.example.org/sync?api_key=" + queryKey,
			},
		}

		rep, err := ValidateNormalizedBatchOffline(badSrc, secretBatch)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Valid || !rep.SecretRejected {
			t.Fatalf("expected Valid=false SecretRejected=true, got %+v", rep)
		}
		if len(rep.Issues) < 3 {
			t.Fatalf("expected >=3 secret issues across source, tx, coverageUpdate, got %+v", rep.Issues)
		}
		raw, err := json.Marshal(rep)
		if err != nil {
			t.Fatalf("marshal report: %v", err)
		}
		encoded := string(raw)
		for _, tok := range []string{bridgePass, bearerTok, plaidTok, "bbccddeeff00", queryKey} {
			if strings.Contains(encoded, tok) {
				t.Fatalf("AdapterValidationReport echoed secret token %q: %s", tok, encoded)
			}
		}
	})

	t.Run("empty batch fails cleanly", func(t *testing.T) {
		rep, err := ValidateNormalizedBatchOffline(src, IngestNormalizedBatchRequest{SourceID: src.ID})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Valid || len(rep.Issues) != 1 || rep.Issues[0].Code != AdapterValidationCodeInvalidBatch {
			t.Fatalf("expected invalid_batch on empty request, got %+v", rep)
		}
	})
}

// buildValidAdapterContractFixture constructs a complete offline fixture
// covering Financial Cases 1A, 1B, 2A, 2B, 3, and 4 across all 8 required
// VerifyAdapterContract invariants.
func buildValidAdapterContractFixture(t *testing.T) AdapterContractFixture {
	t.Helper()
	maxStale3 := 3
	priceRank10 := 10
	bridgeSecret := "SyntheticAdapterPass4321"
	bearerSecret := "tok_adapter_secret_7766"

	primarySource := SaveDataSourceRequest{
		EffectiveAt: "2026-01-01",
		Payload: DataSource{
			ID:            "vanguard-stmt",
			Name:          "Vanguard Statement & Primary Bank",
			Kind:          DataSourceKindStatementFile,
			ProviderLabel: "synthetic-primary",
			SupportedDomains: []DataSourceDomain{
				DataSourceDomainTransactions,
				DataSourceDomainBalances,
				DataSourceDomainHoldings,
				DataSourceDomainPrices,
			},
			ValuationPolicy: ValuationPolicyObserved,
			DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
				DataSourceDomainPrices: {GlobalAuthorityRank: &priceRank10},
			},
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         "bank:checking",
					ExternalAccountID: "prim-chk-01",
					BankAccountKind:   BankAccountKindDeposit,
					SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
					DomainAuthority: map[DataSourceDomain]int{
						DataSourceDomainTransactions: 10,
						DataSourceDomainBalances:     10,
					},
					MaxStaleDays: &maxStale3,
				},
				{
					TargetRef:         "account:vanguard-taxable",
					ExternalAccountID: "prim-vg-01",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainHoldings},
					DomainAuthority: map[DataSourceDomain]int{
						DataSourceDomainBalances: 10,
						DataSourceDomainHoldings: 10,
					},
					MaxStaleDays: &maxStale3,
				},
			},
		},
	}

	secondarySource := SaveDataSourceRequest{
		EffectiveAt: "2026-01-01",
		Payload: DataSource{
			ID:            "agg-feed",
			Name:          "Aggregator Feed",
			Kind:          DataSourceKindAggregator,
			ProviderLabel: "synthetic-agg",
			SupportedDomains: []DataSourceDomain{
				DataSourceDomainTransactions,
				DataSourceDomainBalances,
				DataSourceDomainHoldings,
			},
			ValuationPolicy: ValuationPolicyObserved,
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         "bank:checking",
					ExternalAccountID: "agg-chk-01",
					BankAccountKind:   BankAccountKindDeposit,
					SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
					DomainAuthority: map[DataSourceDomain]int{
						DataSourceDomainTransactions: 20,
						DataSourceDomainBalances:     20,
					},
					MaxStaleDays: &maxStale3,
				},
				{
					TargetRef:         "account:vanguard-taxable",
					ExternalAccountID: "agg-vg-01",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainHoldings},
					DomainAuthority: map[DataSourceDomain]int{
						DataSourceDomainBalances: 20,
						DataSourceDomainHoldings: 20,
					},
					MaxStaleDays: &maxStale3,
				},
			},
		},
	}

	duplicateRankSource := SaveDataSourceRequest{
		EffectiveAt: "2026-06-01",
		Payload: DataSource{
			ID:               "dup-rank-feed",
			Name:             "Conflicting Rank Feed",
			Kind:             DataSourceKindCustom,
			SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
			ValuationPolicy:  ValuationPolicyObserved,
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         "account:vanguard-taxable",
					ExternalAccountID: "dup-vg-01",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10}, // collides with vanguard-stmt rank 10
				},
			},
		},
	}

	secretSource := SaveDataSourceRequest{
		EffectiveAt: "2026-06-01",
		Payload: DataSource{
			ID:               "leaky-source",
			Name:             "Leaky Bridge Source",
			Kind:             DataSourceKindAggregator,
			SupportedDomains: []DataSourceDomain{DataSourceDomainTransactions},
			ValuationPolicy:  ValuationPolicyObserved,
			Notes:            "https://demo:" + bridgeSecret + "@bridge.example.org/simplefin",
		},
	}

	return AdapterContractFixture{
		SeedHousehold: func(ctx context.Context, h *Household) error {
			_, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
				Account: InvestmentAccount{
					ID:          "vanguard-taxable",
					Name:        "Vanguard Taxable",
					Owners:      []string{"Alex"},
					Institution: "Vanguard",
					Kind:        "brokerage",
					AsOf:        "2026-06-01",
					Balance:     KnownBalance(USDFromCents(1_000_000)), // $10,000.00
				},
			})
			return err
		},
		Sources: []SaveDataSourceRequest{primarySource, secondarySource},

		// 1. Idempotency replay
		IdempotencyReplay: &AdapterIdempotencyScenario{
			Batch: IngestNormalizedBatchRequest{
				SourceID: "vanguard-stmt",
				BankTransactions: []NormalizedBankTransaction{{
					ExternalRecordID: "idem-tx-1",
					TargetRef:        "bank:checking",
					Status:           SourceRecordStatePosted,
					EffectiveDate:    "2026-06-05",
					Amount:           USDFromCents(-8250),
					Payee:            "Corner Market",
					ObservedAt:       "2026-06-05T15:00:00Z",
				}},
				Quotes: []NormalizedQuote{{
					ExternalRecordID: "idem-q-1",
					Symbol:           "VTI",
					Price:            mustPortfolioUnitPrice(t, "275.50"),
					AsOf:             "2026-06-05T20:00:00Z",
					ObservedAt:       "2026-06-05T20:05:00Z",
				}},
			},
		},

		// 2. Overlapping window coalescing
		OverlappingWindowCoalescing: &AdapterCoverageCoalescingScenario{
			DisjointWindows: []RecordSyncCoverageRequest{
				{
					SourceID:       "vanguard-stmt",
					Domain:         DataSourceDomainTransactions,
					TargetRef:      "bank:checking",
					CoveredFrom:    "2026-01-01",
					CoveredThrough: "2026-01-31",
					LastSyncedAt:   "2026-02-01T10:00:00Z",
					Status:         SyncCoverageStatusComplete,
					NewRecordCount: 12,
				},
				{
					SourceID:       "vanguard-stmt",
					Domain:         DataSourceDomainTransactions,
					TargetRef:      "bank:checking",
					CoveredFrom:    "2026-03-01",
					CoveredThrough: "2026-03-31",
					LastSyncedAt:   "2026-04-01T10:00:00Z",
					Status:         SyncCoverageStatusComplete,
					NewRecordCount: 14,
				},
			},
			BackfillWindow: RecordSyncCoverageRequest{
				SourceID:       "vanguard-stmt",
				Domain:         DataSourceDomainTransactions,
				TargetRef:      "bank:checking",
				CoveredFrom:    "2026-01-15",
				CoveredThrough: "2026-03-15",
				LastSyncedAt:   "2026-04-01T12:00:00Z",
				Status:         SyncCoverageStatusComplete,
				NewRecordCount: 10,
				AllowBackfill:  true,
			},
			AssessRequest: AssessSourceCoverageRequest{
				AsOf:          "2026-04-02",
				WindowFrom:    "2026-01-01",
				WindowThrough: "2026-03-31",
				SourceIDs:     []string{"vanguard-stmt"},
				TargetRefs:    []SourceTargetRef{"bank:checking"},
				Domains:       []DataSourceDomain{DataSourceDomainTransactions},
			},
			ExpectedMergedFrom:    "2026-01-01",
			ExpectedMergedThrough: "2026-03-31",
		},

		// 3. Out-of-order observations (Case 1B posted-before-pending + Case 3 older valuation)
		OutOfOrderObservations: &AdapterOutOfOrderScenario{
			NewerBatch: IngestNormalizedBatchRequest{
				SourceID: "vanguard-stmt",
				BankTransactions: []NormalizedBankTransaction{{
					ExternalRecordID:          "ext-post-2",
					TargetRef:                 "bank:checking",
					Status:                    SourceRecordStatePosted,
					ReplacesPendingExternalID: "ext-pend-2",
					EffectiveDate:             "2026-06-12",
					Amount:                    USDFromCents(-6400),
					Payee:                     "City Grocer",
					ObservedAt:                "2026-06-12T10:00:00Z",
				}},
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "val-newer-0630",
					TargetRef:        "account:vanguard-taxable",
					EffectiveDate:    "2026-06-30",
					Balance:          USDFromCents(1_045_025),
					ObservedAt:       "2026-06-30T21:00:00Z",
				}},
			},
			StaleBatch: IngestNormalizedBatchRequest{
				SourceID: "vanguard-stmt",
				BankTransactions: []NormalizedBankTransaction{{
					ExternalRecordID: "ext-pend-2",
					TargetRef:        "bank:checking",
					Status:           SourceRecordStatePending,
					EffectiveDate:    "2026-06-11",
					Amount:           USDFromCents(-6400),
					Payee:            "City Grocer",
					ObservedAt:       "2026-06-12T11:00:00Z",
				}},
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "val-stale-0615",
					TargetRef:        "account:vanguard-taxable",
					EffectiveDate:    "2026-06-15",
					Balance:          USDFromCents(1_020_000),
					ObservedAt:       "2026-06-30T22:00:00Z",
				}},
			},
		},

		// 4. Pending-to-posted promotion & hold expiry (Financial Case 1A)
		PendingToPostedAndExpiry: &AdapterPendingLifecycleScenario{
			PendingBatch: IngestNormalizedBatchRequest{
				SourceID: "vanguard-stmt",
				BankTransactions: []NormalizedBankTransaction{
					{
						ExternalRecordID: "ext-pend-dinner",
						TargetRef:        "bank:checking",
						Status:           SourceRecordStatePending,
						EffectiveDate:    "2026-06-08",
						AuthorizedDate:   "2026-06-08",
						Amount:           USDFromCents(-4500),
						Payee:            "Bistro Verde",
						ObservedAt:       "2026-06-08T19:30:00Z",
					},
					{
						ExternalRecordID: "ext-hold-gas",
						TargetRef:        "bank:checking",
						Status:           SourceRecordStatePending,
						EffectiveDate:    "2026-06-08",
						AuthorizedDate:   "2026-06-08",
						Amount:           USDFromCents(-10_000),
						Payee:            "Fuel Pump Hold",
						ObservedAt:       "2026-06-08T20:00:00Z",
					},
				},
			},
			SettlementBatch: IngestNormalizedBatchRequest{
				SourceID: "vanguard-stmt",
				BankTransactions: []NormalizedBankTransaction{
					{
						ExternalRecordID:          "ext-post-dinner",
						TargetRef:                 "bank:checking",
						Status:                    SourceRecordStatePosted,
						ReplacesPendingExternalID: "ext-pend-dinner",
						EffectiveDate:             "2026-06-10",
						AuthorizedDate:            "2026-06-08",
						Amount:                    USDFromCents(-5400), // includes $9 tip
						Payee:                     "Bistro Verde",
						ObservedAt:                "2026-06-10T09:00:00Z",
					},
					{
						ExternalRecordID: "ext-hold-gas",
						TargetRef:        "bank:checking",
						Status:           SourceRecordStateExpired,
						EffectiveDate:    "2026-06-10",
						AuthorizedDate:   "2026-06-08",
						Amount:           USDFromCents(-10_000),
						Payee:            "Fuel Pump Hold",
						ObservedAt:       "2026-06-10T09:00:00Z",
					},
				},
			},
			TargetRef: "bank:checking",
			Domain:    DataSourceDomainTransactions,
			AsOf:      "2026-06-10",
		},

		// 5. Stale vs no_activity freshness cutoff (Financial Cases 2A & 2B)
		StaleVsNoActivityFreshness: &AdapterFreshnessScenario{
			NoActivityUpdate: RecordSyncCoverageRequest{
				SourceID:       "agg-feed",
				Domain:         DataSourceDomainTransactions,
				TargetRef:      "bank:checking",
				CoveredFrom:    "2026-06-01",
				CoveredThrough: "2026-06-10",
				LastSyncedAt:   "2026-06-10T18:00:00Z",
				Status:         SyncCoverageStatusNoActivity,
				NewRecordCount: 0,
			},
			FreshAsOf: "2026-06-13", // stalenessDays == 3 == maxStaleDays -> fresh=true
			StaleAsOf: "2026-06-14", // stalenessDays == 4 > maxStaleDays -> stale
			PartialFailureUpdate: &RecordSyncCoverageRequest{
				SourceID:       "agg-feed",
				Domain:         DataSourceDomainTransactions,
				TargetRef:      "bank:checking",
				LastSyncedAt:   "2026-06-11T18:00:00Z",
				Status:         SyncCoverageStatusPartialFailure,
				NewRecordCount: 0,
				ErrorCode:      "UPSTREAM_TIMEOUT",
				ErrorMessage:   "upstream institution timed out on page 2",
				ResumeCursor:   "cursor-2026-06-11-p2",
			},
		},

		// 6. Multi-source single-account precedence (Financial Case 3)
		MultiSourcePrecedence: &AdapterMultiSourceScenario{
			AuthoritativeBatch: IngestNormalizedBatchRequest{
				SourceID: "vanguard-stmt",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "vg-stmt-0630",
					TargetRef:        "account:vanguard-taxable",
					EffectiveDate:    "2026-06-30",
					Balance:          USDFromCents(1_045_025), // $10,450.25
					ObservedAt:       "2026-06-30T21:00:00Z",
				}},
			},
			CorroboratingBatch: IngestNormalizedBatchRequest{
				SourceID: "agg-feed",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "agg-corr-0630",
					TargetRef:        "account:vanguard-taxable",
					EffectiveDate:    "2026-06-30",
					Balance:          USDFromCents(1_045_025), // exact match -> corroborated
					ObservedAt:       "2026-06-30T21:30:00Z",
				}},
			},
			ConflictingBatch: IngestNormalizedBatchRequest{
				SourceID: "agg-feed",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "agg-conf-0630",
					TargetRef:        "account:vanguard-taxable",
					EffectiveDate:    "2026-06-30",
					Balance:          USDFromCents(1_044_980), // $10,449.80 -> authority_conflict
					ObservedAt:       "2026-06-30T22:00:00Z",
				}},
			},
			DuplicateRankSource: &duplicateRankSource,
		},

		// 7. Secret/credential rejection
		SecretCredentialRejection: &AdapterSecretRejectionScenario{
			SecretBatch: IngestNormalizedBatchRequest{
				SourceID: "agg-feed",
				BankTransactions: []NormalizedBankTransaction{{
					ExternalRecordID: "sec-tx-1",
					TargetRef:        "bank:checking",
					Status:           SourceRecordStatePosted,
					EffectiveDate:    "2026-06-10",
					Amount:           USDFromCents(-1500),
					Payee:            "Authorization: Bearer " + bearerSecret,
					Memo:             "https://user:" + bridgeSecret + "@bridge.example.org/simplefin",
					ObservedAt:       "2026-06-10T12:00:00Z",
				}},
			},
			SecretTokens: []string{bridgeSecret, bearerSecret},
			SecretSource: &secretSource,
		},

		// 8. Fail-closed conflict rollback (valid item + mutated posted item + coverageUpdate)
		FailClosedConflictRollback: &AdapterConflictRollbackScenario{
			SetupBatches: []IngestNormalizedBatchRequest{{
				SourceID: "vanguard-stmt",
				BankTransactions: []NormalizedBankTransaction{{
					ExternalRecordID: "posted-immutable-1",
					TargetRef:        "bank:checking",
					Status:           SourceRecordStatePosted,
					EffectiveDate:    "2026-06-05",
					Amount:           USDFromCents(-5000),
					Payee:            "Original Merchant",
					ObservedAt:       "2026-06-05T12:00:00Z",
				}},
			}},
			ConflictingBatch: IngestNormalizedBatchRequest{
				SourceID: "vanguard-stmt",
				BankTransactions: []NormalizedBankTransaction{
					{
						ExternalRecordID: "valid-sibling-should-rollback",
						TargetRef:        "bank:checking",
						Status:           SourceRecordStatePosted,
						EffectiveDate:    "2026-06-06",
						Amount:           USDFromCents(-2500),
						Payee:            "Innocent Sibling Tx",
						ObservedAt:       "2026-06-06T12:00:00Z",
					},
					{
						ExternalRecordID: "posted-immutable-1",
						TargetRef:        "bank:checking",
						Status:           SourceRecordStatePosted,
						EffectiveDate:    "2026-06-05",
						Amount:           USDFromCents(-5100), // mutated posted amount -> conflict
						Payee:            "Original Merchant",
						ObservedAt:       "2026-06-06T12:00:00Z",
					},
				},
				CoverageUpdate: &RecordSyncCoverageRequest{
					SourceID:       "vanguard-stmt",
					Domain:         DataSourceDomainTransactions,
					TargetRef:      "bank:checking",
					CoveredFrom:    "2026-06-01",
					CoveredThrough: "2026-06-06",
					LastSyncedAt:   "2026-06-06T12:05:00Z",
					Status:         SyncCoverageStatusComplete,
					NewRecordCount: 2,
				},
			},
		},
	}
}

func TestVerifyAdapterContractPass(t *testing.T) {
	t.Parallel()

	fixture := buildValidAdapterContractFixture(t)
	newStore := func() household.Store { return memory.New() }

	report, err := VerifyAdapterContract(t.Context(), newStore, fixture)
	if err != nil {
		t.Fatalf("VerifyAdapterContract returned unexpected error: %v", err)
	}
	if !report.Passed || report.TotalChecks != 8 || report.PassedCount != 8 || report.FailedCount != 0 {
		t.Fatalf("expected all 8 checks to pass, got report: %+v", report)
	}

	wantOrder := []string{
		AdapterCheckIdempotencyReplay,
		AdapterCheckOverlappingWindowCoalescing,
		AdapterCheckOutOfOrderObservations,
		AdapterCheckPendingToPostedAndExpiry,
		AdapterCheckStaleVsNoActivityFreshness,
		AdapterCheckMultiSourcePrecedence,
		AdapterCheckSecretCredentialRejection,
		AdapterCheckFailClosedConflictRollback,
	}
	if len(report.Checks) != len(wantOrder) {
		t.Fatalf("got %d checks, want %d", len(report.Checks), len(wantOrder))
	}
	for i, want := range wantOrder {
		got := report.Checks[i]
		if got.Name != want || !got.Passed || got.Detail == "" || got.Failure != "" {
			t.Fatalf("check[%d] mismatch: got %+v, want passed %q", i, got, want)
		}
	}
}

func TestVerifyAdapterContractStructuredFailures(t *testing.T) {
	t.Parallel()

	newStore := func() household.Store { return memory.New() }

	t.Run("infrastructure errors fail closed", func(t *testing.T) {
		if _, err := VerifyAdapterContract(nil, newStore, AdapterContractFixture{}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("nil context expected ErrInvalidInput, got %v", err)
		}
		canceledCtx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := VerifyAdapterContract(canceledCtx, newStore, AdapterContractFixture{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled context expected context.Canceled, got %v", err)
		}
		if _, err := VerifyAdapterContract(t.Context(), nil, AdapterContractFixture{}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("nil newStore expected ErrInvalidInput, got %v", err)
		}
		if _, err := VerifyAdapterContract(t.Context(), func() household.Store { return nil }, AdapterContractFixture{}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("nil store return expected ErrInvalidInput, got %v", err)
		}
	})

	t.Run("empty fixture fails all 8 checks deterministically", func(t *testing.T) {
		rep, err := VerifyAdapterContract(t.Context(), newStore, AdapterContractFixture{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Passed || rep.TotalChecks != 8 || rep.PassedCount != 0 || rep.FailedCount != 8 {
			t.Fatalf("expected 0/8 passed on empty fixture, got %+v", rep)
		}
	})

	t.Run("targeted malformed or broken scenarios isolate exact failing check", func(t *testing.T) {
		cases := []struct {
			name          string
			mutate        func(f *AdapterContractFixture)
			wantFailCheck string
		}{
			{
				name: "broken idempotency batch targeting unbound account",
				mutate: func(f *AdapterContractFixture) {
					f.IdempotencyReplay.Batch.BankTransactions[0].TargetRef = "bank:unbound"
				},
				wantFailCheck: AdapterCheckIdempotencyReplay,
			},
			{
				name: "contiguous windows fail disjoint gap requirement",
				mutate: func(f *AdapterContractFixture) {
					f.OverlappingWindowCoalescing.DisjointWindows[1].CoveredFrom = "2026-02-01"
				},
				wantFailCheck: AdapterCheckOverlappingWindowCoalescing,
			},
			{
				name: "non-stale second batch fails out-of-order check",
				mutate: func(f *AdapterContractFixture) {
					f.OutOfOrderObservations.StaleBatch.AccountValuations[0].EffectiveDate = "2026-07-05"
				},
				wantFailCheck: AdapterCheckOutOfOrderObservations,
			},
			{
				name: "missing hold expiration fails pending lifecycle check",
				mutate: func(f *AdapterContractFixture) {
					f.PendingToPostedAndExpiry.SettlementBatch.BankTransactions = f.PendingToPostedAndExpiry.SettlementBatch.BankTransactions[:1]
				},
				wantFailCheck: AdapterCheckPendingToPostedAndExpiry,
			},
			{
				name: "stale date inside cutoff fails freshness check",
				mutate: func(f *AdapterContractFixture) {
					f.StaleVsNoActivityFreshness.StaleAsOf = "2026-06-12"
				},
				wantFailCheck: AdapterCheckStaleVsNoActivityFreshness,
			},
			{
				name: "agreeing third batch fails multi-source conflict check",
				mutate: func(f *AdapterContractFixture) {
					f.MultiSourcePrecedence.ConflictingBatch.AccountValuations[0].Balance = USDFromCents(1_045_025)
				},
				wantFailCheck: AdapterCheckMultiSourcePrecedence,
			},
			{
				name: "benign batch fails secret rejection check",
				mutate: func(f *AdapterContractFixture) {
					f.SecretCredentialRejection.SecretBatch.BankTransactions[0].Payee = "Benign Coffee Shop"
					f.SecretCredentialRejection.SecretBatch.BankTransactions[0].Memo = "regular receipt"
				},
				wantFailCheck: AdapterCheckSecretCredentialRejection,
			},
			{
				name: "non-conflicting batch fails rollback check",
				mutate: func(f *AdapterContractFixture) {
					f.FailClosedConflictRollback.ConflictingBatch.BankTransactions[1].ExternalRecordID = "brand-new-tx-2"
				},
				wantFailCheck: AdapterCheckFailClosedConflictRollback,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := buildValidAdapterContractFixture(t)
				tc.mutate(&f)
				rep, err := VerifyAdapterContract(t.Context(), newStore, f)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if rep.Passed || rep.FailedCount != 1 || rep.PassedCount != 7 {
					t.Fatalf("expected exactly 1 failure (%s), got passed=%d failed=%d checks=%+v",
						tc.wantFailCheck, rep.PassedCount, rep.FailedCount, rep.Checks)
				}
				for _, chk := range rep.Checks {
					if chk.Name == tc.wantFailCheck {
						if chk.Passed || chk.Failure == "" {
							t.Fatalf("expected check %q to fail with diagnostic, got %+v", tc.wantFailCheck, chk)
						}
					} else if !chk.Passed {
						t.Fatalf("expected sibling check %q to pass, got %+v", chk.Name, chk)
					}
				}
			})
		}
	})
}
