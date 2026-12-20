package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func openDataSourceTestHousehold(t *testing.T, backend string) (*Household, household.Store) {
	t.Helper()
	ctx := context.Background()
	switch backend {
	case "memory":
		st := memory.New()
		h, err := WithStore(st)
		if err != nil {
			t.Fatalf("WithStore(memory): %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h, st
	case "sqlite":
		requireSQLite(t)
		st, err := storage.OpenStore(ctx, filepath.Join(t.TempDir(), "data-source.sqlite"))
		if err != nil {
			t.Fatalf("storage.OpenStore(sqlite): %v", err)
		}
		h, err := WithStore(st)
		if err != nil {
			_ = st.Close()
			t.Fatalf("WithStore(sqlite): %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h, st
	default:
		t.Fatalf("unknown backend %q", backend)
		return nil, nil
	}
}

type dataSourceTestFixture struct {
	accountID         string
	encodedAccountID  string
	archivedAccountID string
	cardID            string
	loanID            string
	archivedLoanID    string
	propertyID        string
	archivedPropID    string
	otherAssetID      string
	archivedOtherID   string
	grantID           string
	archivedGrantID   string
	entityID          string
	archivedEntityID  string
	docID             string
	archivedDocID     string
	depositBankDest   string
	cardBankDest      string
	emptyBankDest     string
}

func seedDataSourceTestHousehold(t *testing.T, h *Household) dataSourceTestFixture {
	t.Helper()
	ctx := context.Background()

	fix := dataSourceTestFixture{
		accountID:         "vanguard-taxable",
		encodedAccountID:  "A:B 1",
		archivedAccountID: "old-brokerage",
		cardID:            "sapphire",
		loanID:            "mortgage-1",
		archivedLoanID:    "old-loan",
		propertyID:        "home-1",
		archivedPropID:    "old-home",
		otherAssetID:      "gold-vault",
		archivedOtherID:   "old-other",
		grantID:           "rsu-2026",
		archivedGrantID:   "old-grant",
		entityID:          "alex",
		archivedEntityID:  "old-entity",
		docID:             "doc-setup",
		archivedDocID:     "old-doc",
		depositBankDest:   "checking-1",
		cardBankDest:      "amex-register",
		emptyBankDest:     "checking-fresh",
	}

	// 1. Entities (C1): active + archived.
	for _, ent := range []HouseholdEntity{
		{ID: fix.entityID, DisplayName: "Alex Rivera", Kind: HouseholdEntityPerson},
		{ID: fix.archivedEntityID, DisplayName: "Former Entity", Kind: HouseholdEntityPerson},
	} {
		saved, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
			Payload:     ent,
			EffectiveAt: "2026-06-01",
		})
		if err != nil {
			t.Fatalf("SaveHouseholdEntity(%s): %v", ent.ID, err)
		}
		if ent.ID == fix.archivedEntityID {
			if _, err := h.ArchiveHouseholdEntity(ctx, ArchiveHouseholdEntityRequest{
				ID:               ent.ID,
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: saved.Revision,
			}); err != nil {
				t.Fatalf("ArchiveHouseholdEntity(%s): %v", ent.ID, err)
			}
		}
	}

	// 2. DocumentRefs (C2): active + archived.
	for _, doc := range []DocumentRef{
		{
			ID:            fix.docID,
			Title:         "Setup Policy",
			Kind:          DocumentKindStatement,
			URI:           "file:///docs/setup.pdf",
			SHA256:        strings.Repeat("a", 64),
			EffectiveDate: "2026-06-01",
			LinkedRefs:    []AssetRef{AssetRef("entity:" + fix.entityID)},
		},
		{
			ID:            fix.archivedDocID,
			Title:         "Old Setup",
			Kind:          DocumentKindStatement,
			URI:           "file:///docs/old.pdf",
			SHA256:        strings.Repeat("b", 64),
			EffectiveDate: "2026-06-01",
			LinkedRefs:    []AssetRef{AssetRef("entity:" + fix.entityID)},
		},
	} {
		saved, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
			Payload:     doc,
			EffectiveAt: "2026-06-01",
		})
		if err != nil {
			t.Fatalf("SaveDocumentRef(%s): %v", doc.ID, err)
		}
		if doc.ID == fix.archivedDocID {
			if _, err := h.ArchiveDocumentRef(ctx, ArchiveDocumentRefRequest{
				ID:               doc.ID,
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: saved.Revision,
			}); err != nil {
				t.Fatalf("ArchiveDocumentRef(%s): %v", doc.ID, err)
			}
		}
	}

	// 3. Saved Budget Card (card:*).
	if _, err := h.SaveCard(ctx, SaveCardRequest{
		ID:         fix.cardID,
		Name:       "Sapphire Reserve",
		ClosingDay: 15,
		PaymentDay: 10,
	}); err != nil {
		t.Fatalf("SaveCard(%s): %v", fix.cardID, err)
	}

	// 4. Deposit BankPosting (bank:checking-1 -> CreditCard=false) and CreditCard BankPosting (bank:amex-register -> CreditCard=true).
	if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
		ID:          "dep-1",
		Destination: fix.depositBankDest,
		Date:        "2026-06-05",
		Payee:       "Employer Payroll",
		Amount:      USDFromCents(250000),
		Category:    "income",
	}); err != nil {
		t.Fatalf("SaveManualPosting(deposit): %v", err)
	}
	amexCSV := strings.Join([]string{
		"Date,Description,Amount,Reference",
		"06/05/2026,CORNER GROCERY,45.50,320260050000000001",
	}, "\n")
	amexRes, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "amex",
		AccountID:   "card-1001",
		Destination: fix.cardBankDest,
		CSVPreset:   "amex-card",
		Statement:   amexCSV,
		Allocations: map[string][]PostingAllocation{
			"320260050000000001": {{Category: "groceries", Amount: USDFromCents(4550)}},
		},
	})
	if err != nil || !amexRes.Ready {
		t.Fatalf("ImportBankStatement(amex): res=%+v err=%v", amexRes, err)
	}

	// 5. Investment Accounts (account:*): active, percent-encoded active, and archived.
	for _, acct := range []InvestmentAccount{
		{
			ID:          fix.accountID,
			Name:        "Vanguard Taxable",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-01",
			Balance:     KnownBalance(USDFromCents(1000000)),
		},
		{
			ID:          fix.encodedAccountID,
			Name:        "Escaped Account",
			Owners:      []string{"Alex"},
			Institution: "Custodian",
			Kind:        "brokerage",
			AsOf:        "2026-06-01",
			Balance:     KnownBalance(USDFromCents(500000)),
		},
		{
			ID:          fix.archivedAccountID,
			Name:        "Closed Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-01-01",
			Balance:     KnownBalance(USDFromCents(0)),
		},
	} {
		saved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: acct})
		if err != nil {
			t.Fatalf("SaveInvestmentAccount(%s): %v", acct.ID, err)
		}
		if acct.ID == fix.archivedAccountID {
			if _, err := h.ArchiveInvestmentAccount(ctx, acct.ID, saved.Revision); err != nil {
				t.Fatalf("ArchiveInvestmentAccount(%s): %v", acct.ID, err)
			}
		}
	}

	// 6. Lender Loans (loan:*): active + archived.
	escrow2k := USDFromCents(200000)
	escrowZero := USDFromCents(0)
	for _, loan := range []LenderLoan{
		{ID: fix.loanID, Date: "2026-06-01", Principal: USDFromCents(35000000), OpeningEscrow: &escrow2k},
		{ID: fix.archivedLoanID, Date: "2020-01-01", Principal: USDFromCents(15000000), OpeningEscrow: &escrowZero},
	} {
		saved, err := h.SaveLenderLoan(ctx, loan)
		if err != nil {
			t.Fatalf("SaveLenderLoan(%s): %v", loan.ID, err)
		}
		if loan.ID == fix.archivedLoanID {
			if _, err := h.ArchiveLenderLoan(ctx, loan.ID, saved.Revision); err != nil {
				t.Fatalf("ArchiveLenderLoan(%s): %v", loan.ID, err)
			}
		}
	}

	// 7. Real Estate Properties (property:*): active + archived.
	for _, prop := range []RealEstateProperty{
		{
			ID:                        fix.propertyID,
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alex",
			PurchaseDate:              "2020-05-01",
			PurchasePrice:             USDFromCents(65000000),
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2026-06-01",
		},
		{
			ID:                        fix.archivedPropID,
			Name:                      "Sold Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alex",
			PurchaseDate:              "2015-05-01",
			PurchasePrice:             USDFromCents(35000000),
			PrimaryResidenceStartDate: "2015-05-01",
			PrimaryResidenceEndDate:   "2020-05-01",
		},
	} {
		saved, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{Property: prop})
		if err != nil {
			t.Fatalf("SaveRealEstateProperty(%s): %v", prop.ID, err)
		}
		if prop.ID == fix.archivedPropID {
			if _, err := h.ArchiveRealEstateProperty(ctx, prop.ID, saved.Revision); err != nil {
				t.Fatalf("ArchiveRealEstateProperty(%s): %v", prop.ID, err)
			}
		}
	}

	// 8. Other Assets (other:*): active + archived.
	val50k := USDFromCents(5000000)
	val10k := USDFromCents(1000000)
	for _, oa := range []OtherAsset{
		{
			ID:           fix.otherAssetID,
			Name:         "Gold Vault",
			Kind:         OtherAssetCollectible,
			ValuationUSD: &val50k,
			ValuedAsOf:   "2026-06-01",
		},
		{
			ID:           fix.archivedOtherID,
			Name:         "Sold Collectible",
			Kind:         OtherAssetCollectible,
			ValuationUSD: &val10k,
			ValuedAsOf:   "2025-06-01",
		},
	} {
		saved, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
			Payload:     oa,
			EffectiveAt: "2026-06-01",
		})
		if err != nil {
			t.Fatalf("SaveOtherAsset(%s): %v", oa.ID, err)
		}
		if oa.ID == fix.archivedOtherID {
			if _, err := h.ArchiveOtherAsset(ctx, ArchiveOtherAssetRequest{
				ID:               oa.ID,
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: saved.Revision,
			}); err != nil {
				t.Fatalf("ArchiveOtherAsset(%s): %v", oa.ID, err)
			}
		}
	}

	// 9. Equity Grants (grant:*): active + archived.
	shares100, err := ParseShareQuantity("100")
	if err != nil {
		t.Fatalf("ParseShareQuantity: %v", err)
	}
	for _, g := range []EquityGrant{
		{
			ID:          fix.grantID,
			Kind:        "rsu",
			Symbol:      "ACME",
			Owner:       "Alex",
			GrantDate:   "2025-01-15",
			TotalShares: shares100,
			VestingSchedule: []EquityVestTranche{
				{ID: "t1", VestDate: "2026-01-15", Shares: shares100},
			},
		},
		{
			ID:          fix.archivedGrantID,
			Kind:        "rsu",
			Symbol:      "ACME",
			Owner:       "Alex",
			GrantDate:   "2022-01-15",
			TotalShares: shares100,
			VestingSchedule: []EquityVestTranche{
				{ID: "t1", VestDate: "2023-01-15", Shares: shares100},
			},
		},
	} {
		saved, err := h.SaveEquityGrant(ctx, SaveEquityGrantRequest{Grant: g})
		if err != nil {
			t.Fatalf("SaveEquityGrant(%s): %v", g.ID, err)
		}
		if g.ID == fix.archivedGrantID {
			if _, err := h.ArchiveEquityGrant(ctx, g.ID, saved.Revision); err != nil {
				t.Fatalf("ArchiveEquityGrant(%s): %v", g.ID, err)
			}
		}
	}

	return fix
}

func assertDataSourcePointerErr(t *testing.T, err error, wantPtr, wantSubstr string) {
	t.Helper()
	assertDataSourceInvalidPointer(t, err, wantPtr)
	if wantSubstr != "" && !strings.Contains(err.Error(), wantSubstr) {
		t.Fatalf("error %q does not contain %q", err.Error(), wantSubstr)
	}
}

func TestDataSourceCRUDAndMultiSourceAllEightTargetKinds(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, _ := openDataSourceTestHousehold(t, backend)
			fix := seedDataSourceTestHousehold(t, h)

			// Verify empty list returns non-nil empty slice.
			emptyList, err := h.ListDataSources(ctx, ListDataSourcesRequest{})
			if err != nil {
				t.Fatalf("ListDataSources(empty): %v", err)
			}
			if emptyList == nil || len(emptyList) != 0 {
				t.Fatalf("ListDataSources(empty) = %#v, want empty non-nil slice", emptyList)
			}

			encodedAcctRef, err := FormatSourceTargetRef(SourceTargetAccount, fix.encodedAccountID)
			if err != nil {
				t.Fatalf("FormatSourceTargetRef: %v", err)
			}
			if encodedAcctRef != "account:A%3AB%201" {
				t.Fatalf("encodedAcctRef = %q, want account:A%%3AB%%201", encodedAcctRef)
			}

			rank10 := 10
			rank20 := 20
			stale2 := 2

			// Source 1: statement/broker authoritative feed binding all 8 target kinds.
			src1, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
				Payload: DataSource{
					ID:            "primary-exports",
					Name:          "  Primary Authoritative Exports  ",
					Kind:          DataSourceKindBrokerExport,
					ProviderLabel: "  local-exports  ",
					SupportedDomains: []DataSourceDomain{
						DataSourceDomainTransactions,
						DataSourceDomainBalances,
						DataSourceDomainHoldings,
						DataSourceDomainTaxLots,
						DataSourceDomainStatements,
						DataSourceDomainLiabilities,
						DataSourceDomainPayroll,
						DataSourceDomainPrices,
					},
					ValuationPolicy: ValuationPolicyObserved,
					DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
						DataSourceDomainPrices: {
							MaxStaleDays:        &stale2,
							ValuationPolicy:     ValuationPolicyObserved,
							GlobalAuthorityRank: &rank10,
						},
					},
					Bindings: []AccountSourceBinding{
						{
							TargetRef:         SourceTargetRef("bank:" + fix.depositBankDest),
							ExternalAccountID: "ofx-chk-1",
							BankAccountKind:   BankAccountKindDeposit,
							BankID:            "021000021",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
							DomainAuthority: map[DataSourceDomain]int{
								DataSourceDomainTransactions: 10,
								DataSourceDomainBalances:     10,
							},
						},
						{
							TargetRef:         SourceTargetRef("bank:" + fix.cardBankDest),
							ExternalAccountID: "ofx-amex-1",
							BankAccountKind:   BankAccountKindCreditCard,
							SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
						},
						{
							TargetRef:         SourceTargetRef("card:" + fix.cardID),
							ExternalAccountID: "stmt-sapphire-1",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainStatements},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainStatements: 10},
						},
						{
							TargetRef:         SourceTargetRef("account:" + fix.accountID),
							ExternalAccountID: "vg-csv-1",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainTaxLots, DataSourceDomainBalances, DataSourceDomainHoldings},
							DomainAuthority: map[DataSourceDomain]int{
								DataSourceDomainBalances: 10,
								DataSourceDomainHoldings: 10,
								DataSourceDomainTaxLots:  10,
							},
						},
						{
							TargetRef:         encodedAcctRef,
							ExternalAccountID: "esc-csv-1",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
						},
						{
							TargetRef:         SourceTargetRef("loan:" + fix.loanID),
							ExternalAccountID: "loan-stmt-1",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainLiabilities},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainLiabilities: 10},
						},
						{
							TargetRef:         SourceTargetRef("property:" + fix.propertyID),
							ExternalAccountID: "prop-val-1",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
						},
						{
							TargetRef:         SourceTargetRef("other:" + fix.otherAssetID),
							ExternalAccountID: "other-val-1",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
						},
						{
							TargetRef:         SourceTargetRef("grant:" + fix.grantID),
							ExternalAccountID: "grant-stmt-1",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainHoldings},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainHoldings: 10},
						},
						{
							TargetRef:         SourceTargetRef("entity:" + fix.entityID),
							ExternalAccountID: "payroll-alex-1",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainPayroll},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainPayroll: 10},
						},
					},
					DefaultMaxStaleDays: 7,
					Notes:               "Authoritative statements and CSVs.",
				},
				EffectiveAt:   "2026-06-01",
				ActorEntityID: fix.entityID,
				SourceDocID:   fix.docID,
			})
			if err != nil {
				t.Fatalf("SaveDataSource(primary-exports): %v", err)
			}
			if src1.SchemaVersion != 1 || src1.Revision != "1" || src1.Status != EnvelopeStatusActive {
				t.Fatalf("unexpected src1 envelope metadata: %+v", src1)
			}
			if src1.Payload.Name != "Primary Authoritative Exports" || src1.Payload.ProviderLabel != "local-exports" {
				t.Fatalf("expected trimmed strings, got name=%q providerLabel=%q", src1.Payload.Name, src1.Payload.ProviderLabel)
			}
			if src1.ActorEntityID != fix.entityID || src1.SourceDocID != fix.docID {
				t.Fatalf("provenance mismatch: %+v", src1)
			}

			// Source 2: aggregator feed binding the SAME canonical accounts with distinct rank 20 (zero duplicate accounts!).
			src2, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
				Payload: DataSource{
					ID:               "agg-daily",
					Name:             "Daily Aggregator Feed",
					Kind:             DataSourceKindAggregator,
					ProviderLabel:    "simplefin-bridge",
					SupportedDomains: []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainTransactions, DataSourceDomainPrices},
					ValuationPolicy:  ValuationPolicyObserved,
					DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
						DataSourceDomainPrices: {
							GlobalAuthorityRank: &rank20,
						},
					},
					Bindings: []AccountSourceBinding{
						{
							TargetRef:         SourceTargetRef("bank:" + fix.depositBankDest),
							ExternalAccountID: "agg-chk-99",
							BankAccountKind:   BankAccountKindDeposit,
							SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainTransactions},
							DomainAuthority: map[DataSourceDomain]int{
								DataSourceDomainBalances:     20,
								DataSourceDomainTransactions: 20,
							},
						},
						{
							TargetRef:         SourceTargetRef("account:" + fix.accountID),
							ExternalAccountID: "agg-vg-99",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 20},
						},
						{
							TargetRef:         SourceTargetRef("bank:" + fix.emptyBankDest),
							ExternalAccountID: "agg-fresh-99",
							BankAccountKind:   BankAccountKindDeposit,
							SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 1},
						},
					},
				},
				EffectiveAt: "2026-06-05",
			})
			if err != nil {
				t.Fatalf("SaveDataSource(agg-daily): %v", err)
			}
			if src2.Revision != "1" {
				t.Fatalf("src2 revision = %q, want 1", src2.Revision)
			}

			// Guarded idempotent no-op returns exact current envelope without bumping revision.
			noopEnv, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
				Payload:          src2.Payload,
				EffectiveAt:      src2.EffectiveAt,
				ExpectedRevision: src2.Revision,
			})
			if err != nil {
				t.Fatalf("SaveDataSource(no-op): %v", err)
			}
			if noopEnv.Revision != "1" || noopEnv.RecordedAt != src2.RecordedAt {
				t.Fatalf("expected guarded no-op rev 1, got %+v", noopEnv)
			}

			// Update src2 keeping its own authority ranks (must not conflict with itself!).
			updatedPayload := src2.Payload
			updatedPayload.Notes = "Updated daily aggregator note."
			src2Rev2, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
				Payload:          updatedPayload,
				EffectiveAt:      "2026-06-10",
				ExpectedRevision: src2.Revision,
			})
			if err != nil {
				t.Fatalf("SaveDataSource(update src2): %v", err)
			}
			if src2Rev2.Revision != "2" || src2Rev2.Payload.Notes != "Updated daily aggregator note." {
				t.Fatalf("unexpected src2Rev2: %+v", src2Rev2)
			}

			// GetDataSource current + bi-temporal AsOf.
			gotCur, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: "agg-daily"})
			if err != nil || gotCur.Revision != "2" {
				t.Fatalf("GetDataSource(current) = (%+v, %v)", gotCur, err)
			}
			gotAsOfRev1, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: "agg-daily", AsOf: "2026-06-07"})
			if err != nil || gotAsOfRev1.Revision != "1" || gotAsOfRev1.Payload.Notes != "" {
				t.Fatalf("GetDataSource(asOf=2026-06-07) = (%+v, %v), want rev 1", gotAsOfRev1, err)
			}
			if _, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: "agg-daily", AsOf: "2026-06-04"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetDataSource(before create) err = %v, want ErrNotFound", err)
			}

			// ListDataSources sorting and filtering.
			allActive, err := h.ListDataSources(ctx, ListDataSourcesRequest{})
			if err != nil {
				t.Fatalf("ListDataSources(all): %v", err)
			}
			if len(allActive) != 2 || allActive[0].Payload.ID != "agg-daily" || allActive[1].Payload.ID != "primary-exports" {
				t.Fatalf("unexpected ListDataSources order: %+v", allActive)
			}

			// Filter by targetRef only.
			byAcct, err := h.ListDataSources(ctx, ListDataSourcesRequest{
				TargetRef: SourceTargetRef("account:" + fix.accountID),
			})
			if err != nil || len(byAcct) != 2 {
				t.Fatalf("ListDataSources(account) = (%d, %v), want 2", len(byAcct), err)
			}

			// Combined targetRef + domain filter: agg-daily supports transactions on checking-1
			// and balances on vanguard-taxable, NOT transactions on vanguard-taxable!
			byAcctTx, err := h.ListDataSources(ctx, ListDataSourcesRequest{
				TargetRef: SourceTargetRef("account:" + fix.accountID),
				Domain:    DataSourceDomainTransactions,
			})
			if err != nil || byAcctTx == nil || len(byAcctTx) != 0 {
				t.Fatalf("ListDataSources(account + transactions) = (%#v, %v), want empty non-nil", byAcctTx, err)
			}

			// Combined targetRef + holdings matches only primary-exports.
			byAcctHoldings, err := h.ListDataSources(ctx, ListDataSourcesRequest{
				TargetRef: SourceTargetRef("account:" + fix.accountID),
				Domain:    DataSourceDomainHoldings,
			})
			if err != nil || len(byAcctHoldings) != 1 || byAcctHoldings[0].Payload.ID != "primary-exports" {
				t.Fatalf("ListDataSources(account + holdings) = (%+v, %v)", byAcctHoldings, err)
			}

			// Domain-only filter (global prices).
			byPrices, err := h.ListDataSources(ctx, ListDataSourcesRequest{Domain: DataSourceDomainPrices})
			if err != nil || len(byPrices) != 2 {
				t.Fatalf("ListDataSources(prices) = (%d, %v), want 2", len(byPrices), err)
			}

			// Kind filter.
			byKind, err := h.ListDataSources(ctx, ListDataSourcesRequest{Kind: DataSourceKindAggregator})
			if err != nil || len(byKind) != 1 || byKind[0].Payload.ID != "agg-daily" {
				t.Fatalf("ListDataSources(kind=aggregator) = (%+v, %v)", byKind, err)
			}

			// Verify storage integrity (021.sql + a1_verify.go) end-to-end!
			ver, err := h.Verify(ctx)
			if err != nil {
				t.Fatalf("VerifyHousehold: %v", err)
			}
			if !ver.Valid {
				t.Fatalf("VerifyHousehold not OK: %+v", ver)
			}
		})
	}
}

func TestDataSourceAuthorityPrecedenceAndFinancialCase3Boundary(t *testing.T) {
	ctx := context.Background()
	h, _ := openDataSourceTestHousehold(t, "memory")
	fix := seedDataSourceTestHousehold(t, h)

	rank10 := 10
	rank20 := 20

	// Financial Case 3 setup: single account:vanguard-taxable bound to vanguard-stmt (rank 10) and agg-feed (rank 20).
	vgStmt, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload: DataSource{
			ID:               "vanguard-stmt",
			Name:             "Vanguard Statements",
			Kind:             DataSourceKindBrokerExport,
			SupportedDomains: []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainPrices},
			ValuationPolicy:  ValuationPolicyObserved,
			DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
				DataSourceDomainPrices: {GlobalAuthorityRank: &rank10},
			},
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         SourceTargetRef("account:" + fix.accountID),
					ExternalAccountID: "vg-acct-1",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
				},
			},
		},
		EffectiveAt: "2026-06-01",
	})
	if err != nil {
		t.Fatalf("SaveDataSource(vanguard-stmt): %v", err)
	}

	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload: DataSource{
			ID:               "agg-feed",
			Name:             "Aggregator Feed",
			Kind:             DataSourceKindAggregator,
			SupportedDomains: []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainPrices},
			ValuationPolicy:  ValuationPolicyObserved,
			DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
				DataSourceDomainPrices: {GlobalAuthorityRank: &rank20},
			},
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         SourceTargetRef("account:" + fix.accountID),
					ExternalAccountID: "agg-acct-1",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 20},
				},
			},
		},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveDataSource(agg-feed): %v", err)
	}

	// Duplicate (account:vanguard-taxable, balances, 10) must fail closed naming "vanguard-stmt".
	// Also pass bindings in reverse sorted order [other:gold-vault, account:vanguard-taxable]
	// to verify RFC 6901 pointer preserves caller index 1 (not sorted index 0).
	_, err = h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload: DataSource{
			ID:               "dup-rank-source",
			Name:             "Conflicting Source",
			Kind:             DataSourceKindCustom,
			SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
			ValuationPolicy:  ValuationPolicyObserved,
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         SourceTargetRef("other:" + fix.otherAssetID),
					ExternalAccountID: "ext-other",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 5},
				},
				{
					TargetRef:         SourceTargetRef("account:" + fix.accountID),
					ExternalAccountID: "ext-vg-dup",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
				},
			},
		},
		EffectiveAt: "2026-06-02",
	})
	assertDataSourcePointerErr(t, err, "/payload/bindings/1/domainAuthority/balances", "vanguard-stmt")

	// Verify atomic failure left zero rows for dup-rank-source.
	if _, getErr := h.GetDataSource(ctx, GetDataSourceRequest{ID: "dup-rank-source"}); !errors.Is(getErr, ErrNotFound) {
		t.Fatalf("dup-rank-source should not exist after conflict, got %v", getErr)
	}

	// Duplicate global (prices, globalAuthorityRank=10) must fail closed naming "vanguard-stmt".
	_, err = h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload: DataSource{
			ID:               "dup-prices-source",
			Name:             "Conflicting Prices Feed",
			Kind:             DataSourceKindMarketFeed,
			SupportedDomains: []DataSourceDomain{DataSourceDomainPrices},
			ValuationPolicy:  ValuationPolicyObserved,
			DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
				DataSourceDomainPrices: {GlobalAuthorityRank: &rank10},
			},
		},
		EffectiveAt: "2026-06-02",
	})
	assertDataSourcePointerErr(t, err, "/payload/domainPolicies/prices/globalAuthorityRank", "vanguard-stmt")

	// Pausing vanguard-stmt (still active) MUST continue reserving rank 10.
	pausedPayload := vgStmt.Payload
	pausedPayload.Paused = true
	vgStmtPaused, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload:          pausedPayload,
		EffectiveAt:      "2026-06-03",
		ExpectedRevision: vgStmt.Revision,
	})
	if err != nil {
		t.Fatalf("SaveDataSource(pause vanguard-stmt): %v", err)
	}
	_, err = h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload: DataSource{
			ID:               "takeover-while-paused",
			Name:             "Takeover Attempt",
			Kind:             DataSourceKindBrokerExport,
			SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
			ValuationPolicy:  ValuationPolicyObserved,
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         SourceTargetRef("account:" + fix.accountID),
					ExternalAccountID: "ext-takeover",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
				},
			},
		},
		EffectiveAt: "2026-06-04",
	})
	assertDataSourcePointerErr(t, err, "/payload/bindings/0/domainAuthority/balances", "vanguard-stmt")

	// Archiving vanguard-stmt writes tombstone rev 3 and frees rank 10 (both binding and prices)!
	tomb, err := h.ArchiveDataSource(ctx, ArchiveDataSourceRequest{
		ID:               "vanguard-stmt",
		EffectiveAt:      "2026-06-05",
		ExpectedRevision: vgStmtPaused.Revision,
		ActorEntityID:    fix.entityID,
		SourceDocID:      fix.docID,
	})
	if err != nil {
		t.Fatalf("ArchiveDataSource(vanguard-stmt): %v", err)
	}
	if tomb.Revision != "3" || tomb.Status != EnvelopeStatusTombstoned {
		t.Fatalf("unexpected tombstone envelope: %+v", tomb)
	}

	// Archived source is hidden from default ListDataSources, visible with IncludeArchived=true.
	activeOnly, err := h.ListDataSources(ctx, ListDataSourcesRequest{})
	if err != nil || len(activeOnly) != 1 || activeOnly[0].Payload.ID != "agg-feed" {
		t.Fatalf("ListDataSources(active only) = (%+v, %v)", activeOnly, err)
	}
	withArchived, err := h.ListDataSources(ctx, ListDataSourcesRequest{IncludeArchived: true})
	if err != nil || len(withArchived) != 2 || withArchived[1].Payload.ID != "vanguard-stmt" || withArchived[1].Status != EnvelopeStatusTombstoned {
		t.Fatalf("ListDataSources(includeArchived) = (%+v, %v)", withArchived, err)
	}

	// New active source can now claim freed rank 10 for both (account:vanguard-taxable, balances) and (prices, 10)!
	vgNew, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload: DataSource{
			ID:               "vanguard-v2",
			Name:             "Vanguard Statements v2",
			Kind:             DataSourceKindBrokerExport,
			SupportedDomains: []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainPrices},
			ValuationPolicy:  ValuationPolicyObserved,
			DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
				DataSourceDomainPrices: {GlobalAuthorityRank: &rank10},
			},
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         SourceTargetRef("account:" + fix.accountID),
					ExternalAccountID: "vg-v2-acct-1",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
				},
			},
		},
		EffectiveAt: "2026-06-06",
	})
	if err != nil || vgNew.Revision != "1" {
		t.Fatalf("SaveDataSource(vanguard-v2 after archive): (%+v, %v)", vgNew, err)
	}

	// Attempting to re-adopt archived vanguard-stmt while vanguard-v2 holds rank 10 must fail closed!
	_, err = h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload:          vgStmt.Payload,
		EffectiveAt:      "2026-06-07",
		ExpectedRevision: tomb.Revision,
	})
	assertDataSourcePointerErr(t, err, "/payload/domainPolicies/prices/globalAuthorityRank", "vanguard-v2")

	// Verify household integrity after tombstone + replacement.
	ver, err := h.Verify(ctx)
	if err != nil || !ver.Valid {
		t.Fatalf("VerifyHousehold after archive/reclaim: ver=%+v err=%v", ver, err)
	}
}

func TestDataSourceReferentialIntegrityAndBankKindValidation(t *testing.T) {
	ctx := context.Background()
	h, _ := openDataSourceTestHousehold(t, "memory")
	fix := seedDataSourceTestHousehold(t, h)

	mkSingleBindingReq := func(id string, b AccountSourceBinding) SaveDataSourceRequest {
		return SaveDataSourceRequest{
			Payload: DataSource{
				ID:               id,
				Name:             "Test Source " + id,
				Kind:             DataSourceKindCustom,
				SupportedDomains: b.SupportedDomains,
				ValuationPolicy:  ValuationPolicyObserved,
				Bindings:         []AccountSourceBinding{b},
			},
			EffectiveAt: "2026-06-10",
		}
	}

	// 1. Nonexistent & archived targets across all 7 non-bank kinds.
	badTargetCases := []struct {
		name      string
		targetRef SourceTargetRef
		domain    DataSourceDomain
		wantMsg   string
	}{
		{"missing card", "card:no-such-card", DataSourceDomainStatements, "does not exist"},
		{"missing account", "account:no-such-acct", DataSourceDomainBalances, "does not exist"},
		{"archived account", SourceTargetRef("account:" + fix.archivedAccountID), DataSourceDomainBalances, "is archived"},
		{"missing loan", "loan:no-such-loan", DataSourceDomainLiabilities, "does not exist"},
		{"archived loan", SourceTargetRef("loan:" + fix.archivedLoanID), DataSourceDomainLiabilities, "is archived"},
		{"missing property", "property:no-such-prop", DataSourceDomainBalances, "does not exist"},
		{"archived property", SourceTargetRef("property:" + fix.archivedPropID), DataSourceDomainBalances, "is archived"},
		{"missing other", "other:no-such-other", DataSourceDomainBalances, "does not exist or is archived"},
		{"archived other", SourceTargetRef("other:" + fix.archivedOtherID), DataSourceDomainBalances, "does not exist or is archived"},
		{"missing grant", "grant:no-such-grant", DataSourceDomainHoldings, "does not exist"},
		{"archived grant", SourceTargetRef("grant:" + fix.archivedGrantID), DataSourceDomainHoldings, "is archived"},
		{"missing entity", "entity:no-such-entity", DataSourceDomainPayroll, "does not exist or is archived"},
		{"archived entity", SourceTargetRef("entity:" + fix.archivedEntityID), DataSourceDomainPayroll, "does not exist or is archived"},
	}

	for i, tc := range badTargetCases {
		t.Run(tc.name, func(t *testing.T) {
			id := fmt.Sprintf("bad-target-%d", i)
			req := mkSingleBindingReq(id, AccountSourceBinding{
				TargetRef:         tc.targetRef,
				ExternalAccountID: "ext-1",
				SupportedDomains:  []DataSourceDomain{tc.domain},
				DomainAuthority:   map[DataSourceDomain]int{tc.domain: 10},
			})
			_, err := h.SaveDataSource(ctx, req)
			assertDataSourcePointerErr(t, err, "/payload/bindings/0/targetRef", tc.wantMsg)
			if _, getErr := h.GetDataSource(ctx, GetDataSourceRequest{ID: id}); !errors.Is(getErr, ErrNotFound) {
				t.Fatalf("failed save mutated store for %s: %v", id, getErr)
			}
		})
	}

	// 2. Bank destination slug + bankAccountKind mismatches vs existing BankPostings.CreditCard.
	t.Run("invalid bank slug", func(t *testing.T) {
		req := mkSingleBindingReq("bad-bank-slug", AccountSourceBinding{
			TargetRef:         "bank:BAD_SLUG",
			ExternalAccountID: "ext-1",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
		})
		_, err := h.SaveDataSource(ctx, req)
		assertDataSourcePointerErr(t, err, "/payload/bindings/0/targetRef", "valid budget destination slug")
	})

	t.Run("bank deposit destination rejected as credit-card", func(t *testing.T) {
		req := mkSingleBindingReq("bad-bank-kind-1", AccountSourceBinding{
			TargetRef:         SourceTargetRef("bank:" + fix.depositBankDest),
			ExternalAccountID: "ext-1",
			BankAccountKind:   BankAccountKindCreditCard,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
		})
		_, err := h.SaveDataSource(ctx, req)
		assertDataSourcePointerErr(t, err, "/payload/bindings/0/bankAccountKind", "conflicts with existing deposit postings")
	})

	t.Run("bank credit-card destination rejected as deposit", func(t *testing.T) {
		req := mkSingleBindingReq("bad-bank-kind-2", AccountSourceBinding{
			TargetRef:         SourceTargetRef("bank:" + fix.cardBankDest),
			ExternalAccountID: "ext-1",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
		})
		_, err := h.SaveDataSource(ctx, req)
		assertDataSourcePointerErr(t, err, "/payload/bindings/0/bankAccountKind", "conflicts with existing credit-card postings")
	})

	t.Run("posting-free bank destination rejects conflicting bankAccountKind across active sources", func(t *testing.T) {
		if _, err := h.SaveDataSource(ctx, mkSingleBindingReq("fresh-bank-dep", AccountSourceBinding{
			TargetRef:         SourceTargetRef("bank:" + fix.emptyBankDest),
			ExternalAccountID: "ext-dep-1",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
		})); err != nil {
			t.Fatalf("SaveDataSource(fresh-bank-dep): %v", err)
		}
		_, err := h.SaveDataSource(ctx, mkSingleBindingReq("fresh-bank-cc", AccountSourceBinding{
			TargetRef:         SourceTargetRef("bank:" + fix.emptyBankDest),
			ExternalAccountID: "ext-cc-1",
			BankAccountKind:   BankAccountKindCreditCard,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 20},
		}))
		assertDataSourcePointerErr(t, err, "/payload/bindings/0/bankAccountKind", "fresh-bank-dep")
	})

	// 3. Invalid/archived C1 ActorEntityID and C2 SourceDocID on SaveDataSource and ArchiveDataSource.
	baseReq := mkSingleBindingReq("prov-check", AccountSourceBinding{
		TargetRef:         SourceTargetRef("account:" + fix.accountID),
		ExternalAccountID: "ext-prov-1",
		SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
		DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 30},
	})
	for _, tc := range []struct {
		name    string
		actor   string
		doc     string
		wantPtr string
	}{
		{"missing actorEntityId", "missing-actor", "", "/actorEntityId"},
		{"archived actorEntityId", fix.archivedEntityID, "", "/actorEntityId"},
		{"missing sourceDocId", "", "missing-doc", "/sourceDocId"},
		{"archived sourceDocId", "", fix.archivedDocID, "/sourceDocId"},
	} {
		t.Run("save "+tc.name, func(t *testing.T) {
			req := baseReq
			req.ActorEntityID = tc.actor
			req.SourceDocID = tc.doc
			_, err := h.SaveDataSource(ctx, req)
			assertDataSourcePointerErr(t, err, tc.wantPtr, "does not exist or is archived")
		})
	}

	// Save validly, then verify ArchiveDataSource also rejects bad/archived actorEntityId & sourceDocId atomically.
	saved, err := h.SaveDataSource(ctx, baseReq)
	if err != nil {
		t.Fatalf("SaveDataSource(prov-check): %v", err)
	}
	_, err = h.ArchiveDataSource(ctx, ArchiveDataSourceRequest{
		ID:               "prov-check",
		EffectiveAt:      "2026-06-11",
		ExpectedRevision: saved.Revision,
		ActorEntityID:    fix.archivedEntityID,
	})
	assertDataSourcePointerErr(t, err, "/actorEntityId", "does not exist or is archived")
	_, err = h.ArchiveDataSource(ctx, ArchiveDataSourceRequest{
		ID:               "prov-check",
		EffectiveAt:      "2026-06-11",
		ExpectedRevision: saved.Revision,
		SourceDocID:      fix.archivedDocID,
	})
	assertDataSourcePointerErr(t, err, "/sourceDocId", "does not exist or is archived")
	if got, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: "prov-check"}); err != nil || got.Revision != "1" {
		t.Fatalf("prov-check should remain active rev 1 after failed archive, got (%+v, %v)", got, err)
	}

	// 4. Duplicate TargetRef and duplicate ExternalAccountID within one DataSource.
	t.Run("duplicate targetRef within one DataSource", func(t *testing.T) {
		_, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
			Payload: DataSource{
				ID:               "dup-internal-target",
				Name:             "Dup Target",
				Kind:             DataSourceKindCustom,
				SupportedDomains: []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainHoldings},
				ValuationPolicy:  ValuationPolicyObserved,
				Bindings: []AccountSourceBinding{
					{
						TargetRef:         SourceTargetRef("account:" + fix.accountID),
						ExternalAccountID: "ext-a",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
						DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 50},
					},
					{
						TargetRef:         SourceTargetRef("account:" + fix.accountID),
						ExternalAccountID: "ext-b",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainHoldings},
						DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainHoldings: 50},
					},
				},
			},
			EffectiveAt: "2026-06-10",
		})
		assertDataSourcePointerErr(t, err, "/payload/bindings/1/targetRef", "duplicate targetRef")
	})

	t.Run("duplicate externalAccountId within one DataSource", func(t *testing.T) {
		_, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
			Payload: DataSource{
				ID:               "dup-internal-ext",
				Name:             "Dup External ID",
				Kind:             DataSourceKindCustom,
				SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
				ValuationPolicy:  ValuationPolicyObserved,
				Bindings: []AccountSourceBinding{
					{
						TargetRef:         SourceTargetRef("account:" + fix.accountID),
						ExternalAccountID: "same-ext-id",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
						DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 51},
					},
					{
						TargetRef:         SourceTargetRef("other:" + fix.otherAssetID),
						ExternalAccountID: "same-ext-id",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
						DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 51},
					},
				},
			},
			EffectiveAt: "2026-06-10",
		})
		assertDataSourcePointerErr(t, err, "/payload/bindings/1/externalAccountId", "duplicate externalAccountId")
	})
}

func TestDataSourceOptimisticConcurrencyArchiveAndFutureSchema(t *testing.T) {
	ctx := context.Background()
	h, store := openDataSourceTestHousehold(t, "memory")
	fix := seedDataSourceTestHousehold(t, h)

	mkReq := func(notes, eff string, rev Revision) SaveDataSourceRequest {
		return SaveDataSourceRequest{
			Payload: DataSource{
				ID:               "lifecycle-src",
				Name:             "Lifecycle Source",
				Kind:             DataSourceKindAggregator,
				SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
				ValuationPolicy:  ValuationPolicyObserved,
				Bindings: []AccountSourceBinding{
					{
						TargetRef:         SourceTargetRef("account:" + fix.accountID),
						ExternalAccountID: "life-ext-1",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
						DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 15},
					},
				},
				Notes: notes,
			},
			EffectiveAt:      eff,
			ExpectedRevision: rev,
		}
	}

	// Non-empty expectedRevision on non-existent ID -> ErrNotFound.
	if _, err := h.SaveDataSource(ctx, mkReq("v1", "2026-06-01", "1")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("create with expectedRevision err = %v, want ErrNotFound", err)
	}

	// Create rev 1.
	rev1, err := h.SaveDataSource(ctx, mkReq("v1", "2026-06-01", ""))
	if err != nil || rev1.Revision != "1" {
		t.Fatalf("create rev1 = (%+v, %v)", rev1, err)
	}

	// Duplicate create with empty expectedRevision -> ErrAlreadyExists.
	if _, err := h.SaveDataSource(ctx, mkReq("v1-dup", "2026-06-02", "")); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
	}

	// Update with stale revision -> ErrRevisionConflict.
	if _, err := h.SaveDataSource(ctx, mkReq("v2", "2026-06-02", "99")); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale update err = %v, want ErrRevisionConflict", err)
	}

	// Update to rev 2.
	rev2, err := h.SaveDataSource(ctx, mkReq("v2", "2026-06-05", "1"))
	if err != nil || rev2.Revision != "2" {
		t.Fatalf("update rev2 = (%+v, %v)", rev2, err)
	}

	// Archive with stale revision -> ErrRevisionConflict.
	if _, err := h.ArchiveDataSource(ctx, ArchiveDataSourceRequest{
		ID:               "lifecycle-src",
		EffectiveAt:      "2026-06-10",
		ExpectedRevision: "1",
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale archive err = %v, want ErrRevisionConflict", err)
	}

	// Archive rev 2 -> tombstone rev 3.
	tomb3, err := h.ArchiveDataSource(ctx, ArchiveDataSourceRequest{
		ID:               "lifecycle-src",
		EffectiveAt:      "2026-06-10",
		ExpectedRevision: "2",
	})
	if err != nil || tomb3.Revision != "3" || tomb3.Status != EnvelopeStatusTombstoned {
		t.Fatalf("archive tomb3 = (%+v, %v)", tomb3, err)
	}

	// Re-archive already archived -> ErrNotFound.
	if _, err := h.ArchiveDataSource(ctx, ArchiveDataSourceRequest{
		ID:               "lifecycle-src",
		EffectiveAt:      "2026-06-11",
		ExpectedRevision: "3",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("double archive err = %v, want ErrNotFound", err)
	}

	// Re-adopt with stale pre-archive revision -> ErrRevisionConflict.
	if _, err := h.SaveDataSource(ctx, mkReq("v4", "2026-06-15", "2")); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale re-adopt err = %v, want ErrRevisionConflict", err)
	}

	// Re-adopt with empty expectedRevision -> active rev 4 preserving 1..3.
	rev4, err := h.SaveDataSource(ctx, mkReq("v4", "2026-06-15", ""))
	if err != nil || rev4.Revision != "4" || rev4.Status != EnvelopeStatusActive {
		t.Fatalf("re-adopt rev4 = (%+v, %v)", rev4, err)
	}

	// Archive rev 4 -> tombstone rev 5, then re-adopt with explicit expectedRevision "5" -> active rev 6.
	tomb5, err := h.ArchiveDataSource(ctx, ArchiveDataSourceRequest{
		ID:               "lifecycle-src",
		EffectiveAt:      "2026-06-20",
		ExpectedRevision: "4",
	})
	if err != nil || tomb5.Revision != "5" {
		t.Fatalf("archive tomb5 = (%+v, %v)", tomb5, err)
	}
	rev6, err := h.SaveDataSource(ctx, mkReq("v6", "2026-06-25", "5"))
	if err != nil || rev6.Revision != "6" || rev6.Status != EnvelopeStatusActive {
		t.Fatalf("re-adopt explicit rev6 = (%+v, %v)", rev6, err)
	}

	// Bi-temporal GetDataSource across the full timeline.
	if g, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: "lifecycle-src", AsOf: "2026-06-03"}); err != nil || g.Revision != "1" {
		t.Fatalf("asOf 2026-06-03 = (%+v, %v), want rev 1", g, err)
	}
	if g, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: "lifecycle-src", AsOf: "2026-06-07"}); err != nil || g.Revision != "2" {
		t.Fatalf("asOf 2026-06-07 = (%+v, %v), want rev 2", g, err)
	}
	if _, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: "lifecycle-src", AsOf: "2026-06-12"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("asOf 2026-06-12 (tombstoned) err = %v, want ErrNotFound", err)
	}
	if g, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: "lifecycle-src", AsOf: "2026-06-17"}); err != nil || g.Revision != "4" {
		t.Fatalf("asOf 2026-06-17 = (%+v, %v), want rev 4", g, err)
	}
	if _, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: "lifecycle-src", AsOf: "2026-06-22"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("asOf 2026-06-22 (tombstoned) err = %v, want ErrNotFound", err)
	}
	if g, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: "lifecycle-src", AsOf: "2026-06-26"}); err != nil || g.Revision != "6" {
		t.Fatalf("asOf 2026-06-26 = (%+v, %v), want rev 6", g, err)
	}

	// Verify C0 current/history integrity across active -> tombstoned -> re-adopted revisions before injecting future schema row.
	if ver, err := h.Verify(ctx); err != nil || !ver.Valid {
		t.Fatalf("VerifyHousehold after multi-cycle archive/re-adopt: ver=%+v err=%v", ver, err)
	}

	// Inject future schemaVersion: 2 row and ensure all read/write surfaces fail closed with ErrUnsupportedSchemaVersion.
	futureEnvJSON := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"2026-07-01","recordedAt":"2026-07-01T00:00:00Z","payload":{"id":"future-src","name":"Future","kind":"custom","supportedDomains":["balances"],"valuationPolicy":"observed"}}`
	futureRecBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnvJSON})
	if err != nil {
		t.Fatalf("marshal future record: %v", err)
	}
	if err := store.Update(ctx, func(tx household.Writer) error {
		if err := tx.Put(household.Key{Collection: dataSourceCollection, Parts: []string{"future-src"}}, futureRecBytes); err != nil {
			return err
		}
		return tx.Put(household.Key{Collection: dataSourceRevisionCollection, Parts: []string{"future-src", storage.FormatRevisionKey(1)}}, futureRecBytes)
	}); err != nil {
		t.Fatalf("inject future row: %v", err)
	}

	if _, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: "future-src"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("GetDataSource(future) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: "future-src", AsOf: "2026-07-05"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("GetDataSource(future asOf) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.ListDataSources(ctx, ListDataSourcesRequest{}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("ListDataSources(future) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.ArchiveDataSource(ctx, ArchiveDataSourceRequest{ID: "future-src", EffectiveAt: "2026-07-02", ExpectedRevision: "1"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("ArchiveDataSource(future) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
}

func TestDataSourceCredentialAndSecretHygiene(t *testing.T) {
	ctx := context.Background()
	h, _ := openDataSourceTestHousehold(t, "memory")
	fix := seedDataSourceTestHousehold(t, h)

	cases := []struct {
		name        string
		secretToken string
		mutate      func(req *SaveDataSourceRequest)
		wantPtr     string
	}{
		{
			name:        "SimpleFIN credential URL in notes",
			secretToken: "https://user99:superSecretPass@bridge.simplefin.org/simplefin",
			mutate: func(req *SaveDataSourceRequest) {
				req.Payload.Notes = "Bridge: https://user99:superSecretPass@bridge.simplefin.org/simplefin"
			},
			wantPtr: "/payload/notes",
		},
		{
			name:        "Bearer JWT in providerLabel",
			secretToken: "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abc123def456",
			mutate: func(req *SaveDataSourceRequest) {
				req.Payload.ProviderLabel = "Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abc123def456"
			},
			wantPtr: "/payload/providerLabel",
		},
		{
			name:        "Plaid access token in externalAccountId",
			secretToken: "access-production-8a9b7c6d-1234",
			mutate: func(req *SaveDataSourceRequest) {
				req.Payload.Bindings[0].ExternalAccountID = "access-production-8a9b7c6d-1234"
			},
			wantPtr: "/payload/bindings/0/externalAccountId",
		},
		{
			name:        "Stripe live key in name",
			secretToken: "sk_live_51AbCdEfGhIjKlMnOp",
			mutate: func(req *SaveDataSourceRequest) {
				req.Payload.Name = "Feed sk_live_51AbCdEfGhIjKlMnOp"
			},
			wantPtr: "/payload/name",
		},
		{
			name:        "Explicit credential label in bankId",
			secretToken: "password:mySecretLogin123",
			mutate: func(req *SaveDataSourceRequest) {
				req.Payload.Bindings[0].BankID = "password:mySecretLogin123"
			},
			wantPtr: "/payload/bindings/0/bankId",
		},
		{
			name:        "BIP-39 seed phrase in notes",
			secretToken: "abandon ability able about above absent absorb abstract absurd abuse access accident",
			mutate: func(req *SaveDataSourceRequest) {
				req.Payload.Notes = "abandon ability able about above absent absorb abstract absurd abuse access accident"
			},
			wantPtr: "/payload/notes",
		},
		{
			name:        "Stripe live key in targetRef",
			secretToken: "sk_live_51AbCdEfGhIjKlMnOp",
			mutate: func(req *SaveDataSourceRequest) {
				req.Payload.Bindings[0].TargetRef = "account:sk_live_51AbCdEfGhIjKlMnOp"
				req.Payload.Bindings[0].BankAccountKind = ""
			},
			wantPtr: "/payload/bindings/0/targetRef",
		},
		{
			name:        "Plaid access token in proposalId",
			secretToken: "access-production-8a9b7c6d-1234",
			mutate: func(req *SaveDataSourceRequest) {
				req.ProposalID = "access-production-8a9b7c6d-1234"
			},
			wantPtr: "/proposalId",
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := SaveDataSourceRequest{
				Payload: DataSource{
					ID:               fmt.Sprintf("sec-src-%d", i),
					Name:             "Safe Name",
					Kind:             DataSourceKindAggregator,
					SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
					ValuationPolicy:  ValuationPolicyObserved,
					Bindings: []AccountSourceBinding{
						{
							TargetRef:         SourceTargetRef("bank:" + fix.depositBankDest),
							ExternalAccountID: "ext-safe-1",
							BankAccountKind:   BankAccountKindDeposit,
							SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 50 + i},
						},
					},
				},
				EffectiveAt: "2026-06-10",
			}
			tc.mutate(&req)

			_, err := h.SaveDataSource(ctx, req)
			assertDataSourcePointerErr(t, err, tc.wantPtr, "")
			if strings.Contains(err.Error(), tc.secretToken) {
				t.Fatalf("error echoed secret token! err=%q", err.Error())
			}
			// Verify zero rows written.
			list, listErr := h.ListDataSources(ctx, ListDataSourcesRequest{IncludeArchived: true})
			if listErr != nil || len(list) != 0 {
				t.Fatalf("secret rejection should leave store untouched, got len=%d err=%v", len(list), listErr)
			}
		})
	}
}

func TestDataSourceInternalTxHelpers(t *testing.T) {
	ctx := context.Background()
	h, store := openDataSourceTestHousehold(t, "memory")
	fix := seedDataSourceTestHousehold(t, h)

	zeroDays := 0
	threeDays := 3
	rank15 := 15

	// Source A: tests policy/staleness inheritance (binding > domainPolicy > defaultMaxStaleDays > domain default).
	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload: DataSource{
			ID:               "alpha-feed",
			Name:             "Alpha Feed",
			Kind:             DataSourceKindBrokerExport,
			SupportedDomains: []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainHoldings, DataSourceDomainTaxLots, DataSourceDomainPrices},
			ValuationPolicy:  ValuationPolicyDerived,
			DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
				DataSourceDomainHoldings: {
					MaxStaleDays:    &threeDays,
					ValuationPolicy: ValuationPolicyEstimated,
				},
				DataSourceDomainPrices: {
					GlobalAuthorityRank: &rank15,
				},
			},
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         SourceTargetRef("account:" + fix.accountID),
					ExternalAccountID: "alpha-1",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainHoldings, DataSourceDomainTaxLots},
					DomainAuthority: map[DataSourceDomain]int{
						DataSourceDomainBalances: 25,
						DataSourceDomainHoldings: 10,
						DataSourceDomainTaxLots:  10,
					},
					ValuationPolicy: ValuationPolicyObserved,
					MaxStaleDays:    &zeroDays,
				},
			},
			DefaultMaxStaleDays: 14,
		},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveDataSource(alpha-feed): %v", err)
	}

	// Source B: higher authority (rank 5) on balances, and prices without explicit globalAuthorityRank.
	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		Payload: DataSource{
			ID:               "beta-feed",
			Name:             "Beta Feed",
			Kind:             DataSourceKindMarketFeed,
			SupportedDomains: []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainPrices},
			ValuationPolicy:  ValuationPolicyManualAttested,
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         SourceTargetRef("account:" + fix.accountID),
					ExternalAccountID: "beta-1",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 5},
				},
			},
		},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveDataSource(beta-feed): %v", err)
	}

	if err := store.View(ctx, func(tx household.Reader) error {
		// 1. loadActiveDataSourceTx + listActiveDataSourcesTx.
		rev, env, err := loadActiveDataSourceTx(tx, "alpha-feed")
		if err != nil || rev != 1 || env.Payload.ID != "alpha-feed" {
			t.Fatalf("loadActiveDataSourceTx = (%d, %+v, %v)", rev, env, err)
		}
		all, err := listActiveDataSourcesTx(tx)
		if err != nil || len(all) != 2 || all[0].Payload.ID != "alpha-feed" || all[1].Payload.ID != "beta-feed" {
			t.Fatalf("listActiveDataSourcesTx = (%+v, %v)", all, err)
		}

		// 2. resolveBindingAuthorityTx on binding with explicit override (MaxStaleDays=0, ValuationPolicy=observed).
		resBal, err := resolveBindingAuthorityTx(tx, "alpha-feed", DataSourceDomainBalances, SourceTargetRef("account:"+fix.accountID))
		if err != nil {
			t.Fatalf("resolveBindingAuthorityTx(alpha balances): %v", err)
		}
		if resBal.AuthorityRank != 25 || !resBal.HasExplicitRank || resBal.MaxStaleDays != 0 || resBal.ValuationPolicy != ValuationPolicyObserved || resBal.Binding == nil {
			t.Fatalf("unexpected resBal: %+v", resBal)
		}

		// 3. resolveBindingAuthorityTx on beta-feed (inherits domain default maxStaleDays=7 and source policy=manual_attested).
		resBeta, err := resolveBindingAuthorityTx(tx, "beta-feed", DataSourceDomainBalances, SourceTargetRef("account:"+fix.accountID))
		if err != nil {
			t.Fatalf("resolveBindingAuthorityTx(beta balances): %v", err)
		}
		if resBeta.AuthorityRank != 5 || resBeta.MaxStaleDays != DefaultMaxStaleDaysDaily || resBeta.ValuationPolicy != ValuationPolicyManualAttested {
			t.Fatalf("unexpected resBeta: %+v", resBeta)
		}

		// 4. resolveBindingAuthorityTx on global prices (explicit vs omitted globalAuthorityRank).
		resAlphaPrices, err := resolveBindingAuthorityTx(tx, "alpha-feed", DataSourceDomainPrices, "")
		if err != nil {
			t.Fatalf("resolveBindingAuthorityTx(alpha prices): %v", err)
		}
		if resAlphaPrices.AuthorityRank != 15 || !resAlphaPrices.HasExplicitRank || resAlphaPrices.MaxStaleDays != 14 || resAlphaPrices.ValuationPolicy != ValuationPolicyDerived || resAlphaPrices.Binding != nil {
			t.Fatalf("unexpected resAlphaPrices: %+v", resAlphaPrices)
		}
		resBetaPrices, err := resolveBindingAuthorityTx(tx, "beta-feed", DataSourceDomainPrices, "")
		if err != nil {
			t.Fatalf("resolveBindingAuthorityTx(beta prices): %v", err)
		}
		if resBetaPrices.AuthorityRank != DataSourceMaxAuthorityRank || resBetaPrices.HasExplicitRank || resBetaPrices.MaxStaleDays != DefaultMaxStaleDaysDaily {
			t.Fatalf("unexpected resBetaPrices: %+v", resBetaPrices)
		}

		// 5. listTargetDomainAuthoritiesTx orders strictly by ascending AuthorityRank.
		rankedBal, err := listTargetDomainAuthoritiesTx(tx, DataSourceDomainBalances, SourceTargetRef("account:"+fix.accountID))
		if err != nil {
			t.Fatalf("listTargetDomainAuthoritiesTx(balances): %v", err)
		}
		if len(rankedBal) != 2 || rankedBal[0].Source.Payload.ID != "beta-feed" || rankedBal[0].AuthorityRank != 5 ||
			rankedBal[1].Source.Payload.ID != "alpha-feed" || rankedBal[1].AuthorityRank != 25 {
			t.Fatalf("unexpected rankedBal: %+v", rankedBal)
		}

		rankedPrices, err := listTargetDomainAuthoritiesTx(tx, DataSourceDomainPrices, "")
		if err != nil {
			t.Fatalf("listTargetDomainAuthoritiesTx(prices): %v", err)
		}
		if len(rankedPrices) != 2 || rankedPrices[0].Source.Payload.ID != "alpha-feed" || rankedPrices[1].Source.Payload.ID != "beta-feed" {
			t.Fatalf("unexpected rankedPrices: %+v", rankedPrices)
		}

		// 6. Negative error cases on resolveBindingAuthorityTx.
		if _, err := resolveBindingAuthorityTx(tx, "missing-src", DataSourceDomainBalances, SourceTargetRef("account:"+fix.accountID)); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing source err = %v, want ErrNotFound", err)
		}
		if _, err := resolveBindingAuthorityTx(tx, "beta-feed", DataSourceDomainHoldings, SourceTargetRef("account:"+fix.accountID)); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("unsupported domain err = %v, want ErrInvalidInput", err)
		}
		if _, err := resolveBindingAuthorityTx(tx, "beta-feed", DataSourceDomainBalances, SourceTargetRef("other:"+fix.otherAssetID)); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("unbound target err = %v, want ErrInvalidInput", err)
		}
		if _, err := resolveBindingAuthorityTx(tx, "alpha-feed", DataSourceDomainPrices, SourceTargetRef("account:"+fix.accountID)); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("targetRef on global prices err = %v, want ErrInvalidInput", err)
		}
		if _, err := resolveBindingAuthorityTx(tx, "alpha-feed", DataSourceDomainBalances, ""); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("empty targetRef on non-global domain err = %v, want ErrInvalidInput", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("store.View: %v", err)
	}
}

func TestDataSourceConcurrentRaceSafety(t *testing.T) {
	ctx := context.Background()
	h, _ := openDataSourceTestHousehold(t, "memory")
	fix := seedDataSourceTestHousehold(t, h)

	// 1. Concurrent creates competing for the same ID: exactly 1 wins, rest get ErrAlreadyExists.
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = h.SaveDataSource(ctx, SaveDataSourceRequest{
				Payload: DataSource{
					ID:               "race-same-id",
					Name:             fmt.Sprintf("Worker %d", i),
					Kind:             DataSourceKindAggregator,
					SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
					ValuationPolicy:  ValuationPolicyObserved,
					Bindings: []AccountSourceBinding{
						{
							TargetRef:         SourceTargetRef("account:" + fix.accountID),
							ExternalAccountID: "race-ext-same",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 100},
						},
					},
				},
				EffectiveAt: "2026-06-01",
			})
		}(i)
	}
	wg.Wait()
	wins, existsErrs := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, ErrAlreadyExists):
			existsErrs++
		default:
			t.Fatalf("unexpected concurrent same-ID create error: %v", err)
		}
	}
	if wins != 1 || existsErrs != workers-1 {
		t.Fatalf("concurrent same-ID creates: wins=%d exists=%d, want 1 and %d", wins, existsErrs, workers-1)
	}

	// 2. Concurrent creates on distinct IDs competing for the SAME (targetRef, domain, authorityRank):
	// exactly 1 wins, rest fail closed with ErrInvalidInput!
	errs = make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = h.SaveDataSource(ctx, SaveDataSourceRequest{
				Payload: DataSource{
					ID:               fmt.Sprintf("race-rank-%d", i),
					Name:             fmt.Sprintf("Rank Racer %d", i),
					Kind:             DataSourceKindCustom,
					SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
					ValuationPolicy:  ValuationPolicyObserved,
					Bindings: []AccountSourceBinding{
						{
							TargetRef:         SourceTargetRef("other:" + fix.otherAssetID),
							ExternalAccountID: fmt.Sprintf("race-other-%d", i),
							SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 42},
						},
					},
				},
				EffectiveAt: "2026-06-01",
			})
		}(i)
	}
	wg.Wait()
	wins = 0
	invalidErrs := 0
	for _, err := range errs {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, ErrInvalidInput):
			invalidErrs++
		default:
			t.Fatalf("unexpected concurrent rank race error: %v", err)
		}
	}
	if wins != 1 || invalidErrs != workers-1 {
		t.Fatalf("concurrent rank race: wins=%d invalid=%d, want 1 and %d", wins, invalidErrs, workers-1)
	}

	// 3. Concurrent updates against rev 1 of race-same-id + concurrent readers.
	errs = make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = h.ListDataSources(ctx, ListDataSourcesRequest{IncludeArchived: i%2 == 0})
			_, _ = h.GetDataSource(ctx, GetDataSourceRequest{ID: "race-same-id"})
			_, errs[i] = h.SaveDataSource(ctx, SaveDataSourceRequest{
				Payload: DataSource{
					ID:               "race-same-id",
					Name:             fmt.Sprintf("Updated %d", i),
					Kind:             DataSourceKindAggregator,
					SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
					ValuationPolicy:  ValuationPolicyObserved,
					Bindings: []AccountSourceBinding{
						{
							TargetRef:         SourceTargetRef("account:" + fix.accountID),
							ExternalAccountID: "race-ext-same",
							SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
							DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 100},
						},
					},
				},
				EffectiveAt:      "2026-06-05",
				ExpectedRevision: "1",
			})
		}(i)
	}
	wg.Wait()
	wins = 0
	conflicts := 0
	for _, err := range errs {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, ErrRevisionConflict):
			conflicts++
		default:
			t.Fatalf("unexpected concurrent update error: %v", err)
		}
	}
	if wins != 1 || conflicts != workers-1 {
		t.Fatalf("concurrent updates: wins=%d conflicts=%d, want 1 and %d", wins, conflicts, workers-1)
	}
}
