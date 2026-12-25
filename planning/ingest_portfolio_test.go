package planning

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
)

func mustPortfolioShares(t *testing.T, raw string) *ShareQuantity {
	t.Helper()
	q, err := ParseShareQuantity(raw)
	if err != nil {
		t.Fatalf("ParseShareQuantity(%q): %v", raw, err)
	}
	return &q
}

func mustPortfolioUnitPrice(t *testing.T, raw string) UnitPrice {
	t.Helper()
	p, err := ParseUnitPrice(raw)
	if err != nil {
		t.Fatalf("ParseUnitPrice(%q): %v", raw, err)
	}
	return p
}

func portfolioUSDPtr(cents int64) *USD {
	v := USDFromCents(cents)
	return &v
}

func savePortfolioTestAccount(t *testing.T, h *Household, acct InvestmentAccount) InvestmentAccountDetail {
	t.Helper()
	detail, err := h.SaveInvestmentAccount(t.Context(), SaveInvestmentAccountRequest{
		Account: acct,
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(%s): %v", acct.ID, err)
	}
	return detail
}

func savePortfolioTestOtherAsset(t *testing.T, h *Household, id, name string, val *USD, asOf string) VersionedEnvelope[OtherAsset] {
	t.Helper()
	env, err := h.SaveOtherAsset(t.Context(), SaveOtherAssetRequest{
		EffectiveAt: "2026-06-01",
		Payload: OtherAsset{
			ID:           id,
			Kind:         OtherAssetCryptoCustody,
			Name:         name,
			ValuationUSD: val,
			ValuedAsOf:   asOf,
		},
	})
	if err != nil {
		t.Fatalf("SaveOtherAsset(%s): %v", id, err)
	}
	return env
}

func savePortfolioTestEntity(t *testing.T, h *Household, id, name string) VersionedEnvelope[HouseholdEntity] {
	t.Helper()
	env, err := h.SaveHouseholdEntity(t.Context(), SaveHouseholdEntityRequest{
		EffectiveAt: "2026-06-01",
		Payload: HouseholdEntity{
			ID:          id,
			Kind:        HouseholdEntityPerson,
			DisplayName: name,
		},
	})
	if err != nil {
		t.Fatalf("SaveHouseholdEntity(%s): %v", id, err)
	}
	return env
}

// TestMultiSourceConflictAccountValuationsFinancialCase3 verifies Financial
// Case 3 end-to-end across memory and SQLite stores:
//   - Single account:vanguard-taxable ($10,000.00 on 2026-06-01) bound to
//     vanguard-stmt (rank 10) and agg-feed (rank 20)
//   - vanguard-stmt posts 2026-06-30 balance $10,450.25 -> applied
//   - (a) agg-feed submits $10,449.80 for 2026-06-30 -> authority_conflict,
//     rollback, balance fixed at $10,450.25
//   - (b) agg-feed submits $10,450.25 for 2026-06-30 -> corroborated, zero drift
//   - (c) out-of-order 2026-06-15 valuation $10,200.00 -> ignored_stale_observation,
//     balance remains $10,450.25 as of 2026-06-30
//   - Higher-authority supersession (authority_override_required vs authoritative_supersedes)
//   - OtherAsset (other:*) valuation updates, stale guard, and conflict handling
func TestMultiSourceConflictAccountValuationsFinancialCase3(t *testing.T) {
	for _, useSQLite := range []bool{false, true} {
		name := "memory"
		if useSQLite {
			name = "sqlite"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			h, store := openIngestTestHousehold(t, useSQLite)

			savePortfolioTestAccount(t, h, InvestmentAccount{
				ID:          "vanguard-taxable",
				Name:        "Vanguard Taxable",
				Owners:      []string{"Alex"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-01",
				Balance:     KnownBalance(USDFromCents(1_000_000)), // $10,000.00
			})
			savePortfolioTestOtherAsset(t, h, "cold-vault", "Cold Vault Custody", portfolioUSDPtr(500_000), "2026-06-01")
			saveIngestTestDocRef(t, h, "doc-vg-june")

			saveIngestTestSource(t, h, "vanguard-stmt", DataSourceKindStatementFile, ValuationPolicyObserved,
				[]DataSourceDomain{DataSourceDomainBalances, DataSourceDomainHoldings},
				[]AccountSourceBinding{
					{
						TargetRef:         "account:vanguard-taxable",
						ExternalAccountID: "vg-001",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainHoldings},
						DomainAuthority: map[DataSourceDomain]int{
							DataSourceDomainBalances: 10,
							DataSourceDomainHoldings: 10,
						},
					},
					{
						TargetRef:         "other:cold-vault",
						ExternalAccountID: "vault-001",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
						DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
					},
				},
			)
			saveIngestTestSource(t, h, "agg-feed", DataSourceKindAggregator, ValuationPolicyObserved,
				[]DataSourceDomain{DataSourceDomainBalances, DataSourceDomainHoldings},
				[]AccountSourceBinding{
					{
						TargetRef:         "account:vanguard-taxable",
						ExternalAccountID: "agg-vg-001",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainHoldings},
						DomainAuthority: map[DataSourceDomain]int{
							DataSourceDomainBalances: 20,
							DataSourceDomainHoldings: 20,
						},
					},
					{
						TargetRef:         "other:cold-vault",
						ExternalAccountID: "agg-vault-001",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
						DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 20},
					},
				},
			)

			// 1. Authoritative vanguard-stmt (rank 10) posts 2026-06-30 balance $10,450.25.
			res1, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID:    "vanguard-stmt",
				SourceDocID: "doc-vg-june",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "vg-bal-2026-06-30",
					TargetRef:        "account:vanguard-taxable",
					EffectiveDate:    "2026-06-30",
					Balance:          USDFromCents(1_045_025), // $10,450.25
					ObservedAt:       "2026-06-30T21:00:00Z",
				}},
			})
			if err != nil {
				t.Fatalf("vanguard-stmt valuation ingest: %v", err)
			}
			if !res1.Ready || !res1.Applied || res1.AppliedCount != 1 {
				t.Fatalf("expected applied valuation, got %+v", res1)
			}
			acct, err := h.InvestmentAccount(ctx, "vanguard-taxable")
			if err != nil {
				t.Fatalf("InvestmentAccount: %v", err)
			}
			gotBal, known := acct.Account.Balance.Value()
			if !known || gotBal.Cents() != 1_045_025 || acct.Account.AsOf != "2026-06-30" {
				t.Fatalf("expected $10,450.25 as of 2026-06-30, got known=%v bal=%s asOf=%s", known, gotBal, acct.Account.AsOf)
			}

			// 2. Case 3(a): agg-feed (rank 20) submits $10,449.80 for 2026-06-30 -> authority_conflict.
			res3a, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "agg-feed",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "agg-bal-2026-06-30-bad",
					TargetRef:        "account:vanguard-taxable",
					EffectiveDate:    "2026-06-30",
					Balance:          USDFromCents(1_044_980), // $10,449.80
					ObservedAt:       "2026-06-30T21:05:00Z",
				}},
			})
			if err != nil {
				t.Fatalf("agg-feed conflict ingest: %v", err)
			}
			if res3a.Ready || res3a.Applied || res3a.ConflictCount != 1 || len(res3a.Conflicts) != 1 {
				t.Fatalf("expected 1 conflict & rollback, got %+v", res3a)
			}
			c := res3a.Conflicts[0]
			if c.Code != IngestConflictAuthorityConflict || c.FieldPath != "/balance" ||
				c.ExistingSourceID != "vanguard-stmt" || c.ExistingAuthorityRank != 10 || c.ExistingValue != "10450.25" ||
				c.IncomingSourceID != "agg-feed" || c.IncomingAuthorityRank != 20 || c.IncomingValue != "10449.80" {
				t.Fatalf("unexpected Case 3(a) conflict payload: %+v", c)
			}
			// Verify balance remains fixed at $10,450.25.
			acct, _ = h.InvestmentAccount(ctx, "vanguard-taxable")
			gotBal, _ = acct.Account.Balance.Value()
			if gotBal.Cents() != 1_045_025 || acct.Account.AsOf != "2026-06-30" {
				t.Fatalf("balance drifted after authority_conflict: %s asOf=%s", gotBal, acct.Account.AsOf)
			}

			// 3. Case 3(b): agg-feed submits exact-cent $10,450.25 -> corroborated, zero balance drift.
			revBefore := acct.Revision
			res3b, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "agg-feed",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "agg-bal-2026-06-30-ok",
					TargetRef:        "account:vanguard-taxable",
					EffectiveDate:    "2026-06-30",
					Balance:          USDFromCents(1_045_025),
					ObservedAt:       "2026-06-30T21:10:00Z",
				}},
			})
			if err != nil {
				t.Fatalf("agg-feed corroboration ingest: %v", err)
			}
			if !res3b.Ready || !res3b.Applied || res3b.CorroboratedCount != 1 || res3b.AppliedCount != 0 {
				t.Fatalf("expected corroborated valuation, got %+v", res3b)
			}
			acct, _ = h.InvestmentAccount(ctx, "vanguard-taxable")
			if acct.Revision != revBefore {
				t.Fatalf("corroboration must not advance account revision: got %s want %s", acct.Revision, revBefore)
			}

			// 4. Case 3(c): Out-of-order 2026-06-15 valuation $10,200.00 -> ignored_stale_observation.
			res3c, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "agg-feed",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "agg-bal-2026-06-15-old",
					TargetRef:        "account:vanguard-taxable",
					EffectiveDate:    "2026-06-15",
					Balance:          USDFromCents(1_020_000), // $10,200.00
					ObservedAt:       "2026-06-30T21:15:00Z",
				}},
			})
			if err != nil {
				t.Fatalf("out-of-order stale valuation ingest: %v", err)
			}
			if !res3c.Ready || !res3c.Applied || res3c.IgnoredStaleCount != 1 || res3c.Items[0].Status != IngestItemStatusIgnoredStaleObservation {
				t.Fatalf("expected ignored_stale_observation, got %+v", res3c)
			}
			acct, _ = h.InvestmentAccount(ctx, "vanguard-taxable")
			gotBal, _ = acct.Account.Balance.Value()
			if gotBal.Cents() != 1_045_025 || acct.Account.AsOf != "2026-06-30" {
				t.Fatalf("stale valuation regressed balance: %s asOf=%s", gotBal, acct.Account.AsOf)
			}

			// 5. Higher-authority supersession flow on 2026-07-05:
			// agg-feed (rank 20) posts $10,600.00 first, then vanguard-stmt (rank 10) submits $10,612.50.
			if res, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "agg-feed",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "agg-bal-2026-07-05",
					TargetRef:        "account:vanguard-taxable",
					EffectiveDate:    "2026-07-05",
					Balance:          USDFromCents(1_060_000),
					ObservedAt:       "2026-07-05T20:00:00Z",
				}},
			}); err != nil || !res.Ready || !res.Applied {
				t.Fatalf("agg-feed 2026-07-05 valuation failed: res=%+v err=%v", res, err)
			}

			// Default fail_closed returns authority_override_required.
			overrideReq, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "vanguard-stmt",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "vg-bal-2026-07-05",
					TargetRef:        "account:vanguard-taxable",
					EffectiveDate:    "2026-07-05",
					Balance:          USDFromCents(1_061_250),
					ObservedAt:       "2026-07-05T21:00:00Z",
				}},
			})
			if err != nil {
				t.Fatalf("vanguard-stmt fail_closed override check: %v", err)
			}
			if overrideReq.Ready || overrideReq.ConflictCount != 1 || overrideReq.Conflicts[0].Code != IngestConflictAuthorityOverrideReq {
				t.Fatalf("expected authority_override_required, got %+v", overrideReq)
			}

			// Retrying with authoritative_supersedes succeeds and updates canonical balance to $10,612.50.
			supRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID:       "vanguard-stmt",
				ConflictPolicy: IngestConflictPolicyAuthoritativeSupersedes,
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "vg-bal-2026-07-05",
					TargetRef:        "account:vanguard-taxable",
					EffectiveDate:    "2026-07-05",
					Balance:          USDFromCents(1_061_250),
					ObservedAt:       "2026-07-05T21:00:00Z",
				}},
			})
			if err != nil || !supRes.Ready || !supRes.Applied || supRes.AppliedCount != 1 {
				t.Fatalf("expected authoritative_supersedes apply, res=%+v err=%v", supRes, err)
			}
			acct, _ = h.InvestmentAccount(ctx, "vanguard-taxable")
			gotBal, _ = acct.Account.Balance.Value()
			if gotBal.Cents() != 1_061_250 {
				t.Fatalf("expected superseded balance $10,612.50, got %s", gotBal)
			}

			// 5b. Multi-source holdings enrichment on same date: agg-feed posts balance-only
			// $10,800.00 on 2026-07-10, then vanguard-stmt posts matching $10,800.00 with
			// itemized holdings -> holdings are attached without changing the balance.
			if res, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "agg-feed",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "agg-bal-2026-07-10",
					TargetRef:        "account:vanguard-taxable",
					EffectiveDate:    "2026-07-10",
					Balance:          USDFromCents(1_080_000),
					ObservedAt:       "2026-07-10T20:00:00Z",
				}},
			}); err != nil || !res.Ready || !res.Applied {
				t.Fatalf("agg-feed 2026-07-10 balance-only ingest failed: res=%+v err=%v", res, err)
			}
			enrichRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "vanguard-stmt",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "vg-hold-2026-07-10",
					TargetRef:        "account:vanguard-taxable",
					EffectiveDate:    "2026-07-10",
					Balance:          USDFromCents(1_080_000),
					Holdings: []InvestmentHolding{
						{Name: "USD Cash", AssetClass: "cash", Value: USDFromCents(80_000)},
						{Name: "Vanguard Total Stock", Symbol: "VTI", AssetClass: "us_equity", Value: USDFromCents(1_000_000)},
					},
					ObservedAt: "2026-07-10T21:00:00Z",
				}},
			})
			if err != nil || !enrichRes.Ready || !enrichRes.Applied || enrichRes.AppliedCount != 1 {
				t.Fatalf("expected same-date holdings enrichment to apply, res=%+v err=%v", enrichRes, err)
			}
			acct, _ = h.InvestmentAccount(ctx, "vanguard-taxable")
			if len(acct.Account.Holdings) != 2 || acct.HoldingsStatus != "reconciled" {
				t.Fatalf("expected 2 reconciled holdings after enrichment, got len=%d status=%s", len(acct.Account.Holdings), acct.HoldingsStatus)
			}

			// 6. OtherAsset (other:cold-vault) valuation update + out-of-order guard + conflict.
			otherRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "vanguard-stmt",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "vault-bal-2026-06-30",
					TargetRef:        "other:cold-vault",
					EffectiveDate:    "2026-06-30",
					Balance:          USDFromCents(625_000), // $6,250.00
					ObservedAt:       "2026-06-30T22:00:00Z",
				}},
			})
			if err != nil || !otherRes.Ready || !otherRes.Applied {
				t.Fatalf("other asset valuation ingest failed: res=%+v err=%v", otherRes, err)
			}
			otherEnv, err := h.GetOtherAsset(ctx, "cold-vault")
			if err != nil {
				t.Fatalf("GetOtherAsset: %v", err)
			}
			if otherEnv.Payload.ValuationUSD == nil || otherEnv.Payload.ValuationUSD.Cents() != 625_000 || otherEnv.Payload.ValuedAsOf != "2026-06-30" {
				t.Fatalf("unexpected OtherAsset valuation: %+v", otherEnv.Payload)
			}

			// Stale OtherAsset valuation returns ignored_stale_observation without regressing.
			staleOther, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "agg-feed",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "agg-vault-old",
					TargetRef:        "other:cold-vault",
					EffectiveDate:    "2026-06-15",
					Balance:          USDFromCents(550_000),
					ObservedAt:       "2026-06-30T22:05:00Z",
				}},
			})
			if err != nil || !staleOther.Ready || staleOther.IgnoredStaleCount != 1 {
				t.Fatalf("expected ignored_stale_observation for OtherAsset, res=%+v err=%v", staleOther, err)
			}

			verifyStoreIntegrityForTest(t, ctx, store)
		})
	}
}

// TestPayrollConservationFinancialCase4AndZeroValuations verifies Financial Case 4:
//   - Payroll grossPay=$5,000.00 with itemized deductions=$2,500.00:
//   - netPay=$2,500.00 accepted (applied + full fieldProvenance)
//   - netPay=$2,500.01 rejected with arithmetic_contradiction and zero write
//   - netPay=$2,499.99 rejected with arithmetic_contradiction and zero write
//   - Multi-source payroll corroboration vs authority_conflict
//   - Explicit $0.00 account valuation preserved as observed zero on both
//     account:* (InvestmentAccount) and other:* (OtherAsset)
func TestPayrollConservationFinancialCase4AndZeroValuations(t *testing.T) {
	for _, useSQLite := range []bool{false, true} {
		name := "memory"
		if useSQLite {
			name = "sqlite"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			h, store := openIngestTestHousehold(t, useSQLite)

			savePortfolioTestEntity(t, h, "alex", "Alex Rivera")
			savePortfolioTestAccount(t, h, InvestmentAccount{
				ID:          "closed-out-ira",
				Name:        "Closed Out IRA",
				Owners:      []string{"Alex"},
				Institution: "Fidelity",
				Kind:        "roth-ira",
				AsOf:        "2026-06-01",
				Balance:     KnownBalance(USDFromCents(50_000)),
			})
			savePortfolioTestOtherAsset(t, h, "paid-note", "Repaid Private Note", portfolioUSDPtr(100_000), "2026-06-01")

			saveIngestTestSource(t, h, "adp-payroll", DataSourceKindManual, ValuationPolicyObserved,
				[]DataSourceDomain{DataSourceDomainPayroll, DataSourceDomainBalances},
				[]AccountSourceBinding{
					{
						TargetRef:         "entity:alex",
						ExternalAccountID: "emp-alex",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainPayroll},
						DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainPayroll: 10},
					},
					{
						TargetRef:         "account:closed-out-ira",
						ExternalAccountID: "fid-ira-1",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
						DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
					},
					{
						TargetRef:         "other:paid-note",
						ExternalAccountID: "note-1",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
						DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
					},
				},
			)
			saveIngestTestSource(t, h, "agg-payroll", DataSourceKindAggregator, ValuationPolicyEstimated,
				[]DataSourceDomain{DataSourceDomainPayroll},
				[]AccountSourceBinding{{
					TargetRef:         "entity:alex",
					ExternalAccountID: "agg-emp-alex",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainPayroll},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainPayroll: 20},
				}},
			)

			// 1. Reject adjacent netPay=$2,500.01 (1 cent off) with arithmetic_contradiction and zero write.
			badPayRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "adp-payroll",
				PayrollObservations: []NormalizedPayrollObservation{{
					ExternalRecordID:   "pay-2026-06-15-bad",
					TargetRef:          "entity:alex",
					EffectiveDate:      "2026-06-15",
					Employer:           "Acme Corp",
					GrossPay:           USDFromCents(500_000),    // $5,000.00
					NetPay:             USDFromCents(250_001),    // $2,500.01 (contradicts $2,500.00 deductions)
					FederalTaxWithheld: portfolioUSDPtr(100_000), // $1,000.00
					StateTaxWithheld:   portfolioUSDPtr(30_000),  // $300.00
					SocialSecurityTax:  portfolioUSDPtr(31_000),  // $310.00
					MedicareTax:        portfolioUSDPtr(7_250),   // $72.50
					PreTaxRetirement:   portfolioUSDPtr(50_000),  // $500.00
					HSAContribution:    portfolioUSDPtr(15_000),  // $150.00
					HealthInsurance:    portfolioUSDPtr(16_750),  // $167.50 -> sum = $2,500.00
					ObservedAt:         "2026-06-15T12:00:00Z",
				}},
			})
			if err != nil {
				t.Fatalf("bad payroll ingest returned error instead of conflict result: %v", err)
			}
			if badPayRes.Ready || badPayRes.Applied || badPayRes.ConflictCount != 1 || len(badPayRes.Conflicts) != 1 {
				t.Fatalf("expected arithmetic_contradiction conflict, got %+v", badPayRes)
			}
			c := badPayRes.Conflicts[0]
			if c.Code != IngestConflictArithmeticContradiction || c.FieldPath != "/netPay" ||
				c.ExistingValue != "2500.00" || c.IncomingValue != "2500.01" {
				t.Fatalf("unexpected arithmetic_contradiction conflict: %+v", c)
			}

			// Verify zero SourceRecord was persisted on rollback.
			if err := store.View(ctx, func(tx household.Reader) error {
				recs, err := listActiveSourceRecordsTx(tx)
				if err != nil {
					return err
				}
				if len(recs) != 0 {
					return fmt.Errorf("expected 0 SourceRecords after arithmetic_contradiction rollback, got %d", len(recs))
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			// 2. Reject 1 cent under ($2,499.99) as well.
			underPayRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "adp-payroll",
				PayrollObservations: []NormalizedPayrollObservation{{
					ExternalRecordID:   "pay-2026-06-15-under",
					TargetRef:          "entity:alex",
					EffectiveDate:      "2026-06-15",
					Employer:           "Acme Corp",
					GrossPay:           USDFromCents(500_000),
					NetPay:             USDFromCents(249_999),
					FederalTaxWithheld: portfolioUSDPtr(250_000),
					ObservedAt:         "2026-06-15T12:00:00Z",
				}},
			})
			if err != nil || underPayRes.Ready || underPayRes.Conflicts[0].Code != IngestConflictArithmeticContradiction {
				t.Fatalf("expected arithmetic_contradiction for $2,499.99, res=%+v err=%v", underPayRes, err)
			}

			// 3. Accept exact-cent netPay=$2,500.00 + explicit $0.00 valuations on account:* and other:*.
			goodPay := NormalizedPayrollObservation{
				ExternalRecordID:   "pay-2026-06-15",
				TargetRef:          "entity:alex",
				EffectiveDate:      "2026-06-15",
				Employer:           "Acme Corp",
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
			}
			okRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID:            "adp-payroll",
				PayrollObservations: []NormalizedPayrollObservation{goodPay},
				AccountValuations: []NormalizedAccountValuation{
					{
						ExternalRecordID: "ira-zero-2026-06-15",
						TargetRef:        "account:closed-out-ira",
						EffectiveDate:    "2026-06-15",
						Balance:          USDFromCents(0), // explicit $0.00
						ObservedAt:       "2026-06-15T18:00:00Z",
					},
					{
						ExternalRecordID: "note-zero-2026-06-15",
						TargetRef:        "other:paid-note",
						EffectiveDate:    "2026-06-15",
						Balance:          USDFromCents(0), // explicit $0.00
						ObservedAt:       "2026-06-15T18:00:00Z",
					},
				},
			})
			if err != nil {
				t.Fatalf("valid payroll + $0.00 valuation ingest: %v", err)
			}
			if !okRes.Ready || !okRes.Applied || okRes.AppliedCount != 3 {
				t.Fatalf("expected 3 applied items, got %+v", okRes)
			}

			// Verify explicit $0.00 preserved as observed zero (known=true, cents=0) on both targets.
			ira, err := h.InvestmentAccount(ctx, "closed-out-ira")
			if err != nil {
				t.Fatalf("InvestmentAccount(closed-out-ira): %v", err)
			}
			iraBal, iraKnown := ira.Account.Balance.Value()
			if !iraKnown || iraBal.Cents() != 0 || ira.Account.AsOf != "2026-06-15" {
				t.Fatalf("expected known $0.00 on closed-out-ira, got known=%v bal=%s asOf=%s", iraKnown, iraBal, ira.Account.AsOf)
			}
			note, err := h.GetOtherAsset(ctx, "paid-note")
			if err != nil {
				t.Fatalf("GetOtherAsset(paid-note): %v", err)
			}
			if note.Payload.ValuationUSD == nil || note.Payload.ValuationUSD.Cents() != 0 || note.Payload.ValuedAsOf != "2026-06-15" {
				t.Fatalf("expected non-nil $0.00 ValuationUSD on paid-note, got %+v", note.Payload)
			}

			// 4. Exact replay returns duplicate; second payroll source corroborates identical payload and conflicts on mismatch.
			dupRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID:            "adp-payroll",
				PayrollObservations: []NormalizedPayrollObservation{goodPay},
			})
			if err != nil || !dupRes.Ready || dupRes.DuplicateCount != 1 {
				t.Fatalf("expected duplicate on payroll replay, res=%+v err=%v", dupRes, err)
			}

			corrPay := goodPay
			corrPay.ExternalRecordID = "agg-pay-2026-06-15"
			corrRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID:            "agg-payroll",
				PayrollObservations: []NormalizedPayrollObservation{corrPay},
			})
			if err != nil || !corrRes.Ready || corrRes.CorroboratedCount != 1 {
				t.Fatalf("expected payroll corroboration, res=%+v err=%v", corrRes, err)
			}

			conflictPay := goodPay
			conflictPay.ExternalRecordID = "agg-pay-2026-06-15-diff"
			conflictPay.NetPay = USDFromCents(240_000)
			conflictPay.OtherDeductions = portfolioUSDPtr(10_000)
			confRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID:            "agg-payroll",
				PayrollObservations: []NormalizedPayrollObservation{conflictPay},
			})
			if err != nil || confRes.Ready || confRes.ConflictCount != 1 || confRes.Conflicts[0].Code != IngestConflictAuthorityConflict {
				t.Fatalf("expected authority_conflict on lower-authority payroll divergence, res=%+v err=%v", confRes, err)
			}

			verifyStoreIntegrityForTest(t, ctx, store)
		})
	}
}

// TestIngestPortfolioBrokeragePendingToPostedAndLotRelief verifies:
//   - Strict pending segregation from InvestmentAccount.Balance and BrokerageLot
//   - Pending buy promotion via replacesPendingExternalId + pending hold expiry
//   - Cash dividend, DRIP dividend reinvestment (creating a second lot), interest,
//     2:1 stock split, single-lot sell (lotId), and multi-lot sell (lotSelections)
//     with exact-cent basis/gain/cash conservation
//   - Replay idempotency, stale pending replay, and mutated posted rejection
func TestIngestPortfolioBrokeragePendingToPostedAndLotRelief(t *testing.T) {
	for _, useSQLite := range []bool{false, true} {
		name := "memory"
		if useSQLite {
			name = "sqlite"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			h, store := openIngestTestHousehold(t, useSQLite)

			// Seed fully itemized taxable brokerage with $10,000.00 settled USD cash.
			initial := savePortfolioTestAccount(t, h, InvestmentAccount{
				ID:          "taxable-main",
				Name:        "Main Taxable Brokerage",
				Owners:      []string{"Alex"},
				Institution: "Fidelity",
				Kind:        "brokerage",
				AsOf:        "2026-06-01",
				Balance:     KnownBalance(USDFromCents(1_000_000)),
				Holdings: []InvestmentHolding{{
					Name:       "USD Cash",
					AssetClass: "cash",
					Value:      USDFromCents(1_000_000),
				}},
			})

			saveIngestTestSource(t, h, "fid-brokerage", DataSourceKindAggregator, ValuationPolicyObserved,
				[]DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainTaxLots},
				[]AccountSourceBinding{{
					TargetRef:         "account:taxable-main",
					ExternalAccountID: "fid-main-1",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainTaxLots},
					DomainAuthority: map[DataSourceDomain]int{
						DataSourceDomainTransactions: 10,
						DataSourceDomainTaxLots:      10,
					},
				}},
			)

			// Batch 1: Two pending buy orders -> MUST NOT mutate InvestmentAccount.Balance or BrokerageLots!
			pendRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "fid-brokerage",
				BrokerageActivities: []NormalizedBrokerageActivity{
					{
						ExternalRecordID: "ord-pend-buy-1",
						TargetRef:        "account:taxable-main",
						Status:           SourceRecordStatePending,
						Kind:             NormalizedBrokerageKindBuy,
						EffectiveDate:    "2026-06-10",
						Symbol:           "VTI",
						Shares:           mustPortfolioShares(t, "10"),
						Price:            portfolioUSDPtr(25_000), // $250.00 -> -$2,500.00 pending
						ObservedAt:       "2026-06-10T14:00:00Z",
					},
					{
						ExternalRecordID: "ord-pend-buy-cancel",
						TargetRef:        "account:taxable-main",
						Status:           SourceRecordStatePending,
						Kind:             NormalizedBrokerageKindBuy,
						EffectiveDate:    "2026-06-10",
						Symbol:           "VTI",
						Shares:           mustPortfolioShares(t, "5"),
						Price:            portfolioUSDPtr(25_000), // -$1,250.00 pending
						ObservedAt:       "2026-06-10T14:05:00Z",
					},
				},
			})
			if err != nil {
				t.Fatalf("pending brokerage batch: %v", err)
			}
			if !pendRes.Ready || !pendRes.Applied || pendRes.PendingCount != 2 || pendRes.AppliedCount != 0 {
				t.Fatalf("expected 2 pending brokerage orders, got %+v", pendRes)
			}

			acctAfterPend, err := h.InvestmentAccount(ctx, "taxable-main")
			if err != nil {
				t.Fatalf("InvestmentAccount after pending: %v", err)
			}
			if acctAfterPend.Revision != initial.Revision || len(acctAfterPend.Account.Holdings) != 1 {
				t.Fatalf("pending brokerage orders mutated settled account! rev=%s holdings=%d", acctAfterPend.Revision, len(acctAfterPend.Account.Holdings))
			}
			pCount, pNet := readPendingSummaryForTest(t, ctx, store, "account:taxable-main", DataSourceDomainTransactions)
			if pCount != 2 || pNet.Cents() != -375_000 {
				t.Fatalf("expected pendingCount=2 pendingNet=-$3,750.00, got count=%d net=%s", pCount, pNet)
			}

			// Batch 2: Promote ord-pend-buy-1 to posted fill (10 sh @ $251.00 + $1.00 comm = $2,511.00)
			// and expire ord-pend-buy-cancel.
			promRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "fid-brokerage",
				BrokerageActivities: []NormalizedBrokerageActivity{
					{
						ExternalRecordID:          "fill-buy-1",
						ReplacesPendingExternalID: "ord-pend-buy-1",
						TargetRef:                 "account:taxable-main",
						Status:                    SourceRecordStatePosted,
						Kind:                      NormalizedBrokerageKindBuy,
						EffectiveDate:             "2026-06-11",
						Symbol:                    "VTI",
						Shares:                    mustPortfolioShares(t, "10"),
						Price:                     portfolioUSDPtr(25_100), // $251.00
						Commission:                portfolioUSDPtr(100),    // $1.00 -> cost basis $2,511.00
						ObservedAt:                "2026-06-11T16:00:00Z",
					},
					{
						ExternalRecordID: "ord-pend-buy-cancel",
						TargetRef:        "account:taxable-main",
						Status:           SourceRecordStateExpired,
						Kind:             NormalizedBrokerageKindBuy,
						EffectiveDate:    "2026-06-10",
						Symbol:           "VTI",
						Shares:           mustPortfolioShares(t, "5"),
						Price:            portfolioUSDPtr(25_000),
						ObservedAt:       "2026-06-11T16:05:00Z",
					},
				},
			})
			if err != nil {
				t.Fatalf("promote brokerage batch: %v", err)
			}
			if !promRes.Ready || !promRes.Applied || promRes.PromotedCount != 1 || promRes.ExpiredCount != 1 {
				t.Fatalf("expected 1 promoted and 1 expired, got %+v", promRes)
			}

			acctAfterFill, _ := h.InvestmentAccount(ctx, "taxable-main")
			// Settled cash = $10,000.00 - $2,511.00 = $7,489.00; VTI lot value = 10 * $251.00 = $2,510.00; total = $9,999.00.
			balFill, _ := acctAfterFill.Account.Balance.Value()
			if balFill.Cents() != 999_900 || len(acctAfterFill.Account.Holdings) != 2 {
				t.Fatalf("unexpected account after buy fill: bal=%s holdings=%+v", balFill, acctAfterFill.Account.Holdings)
			}
			if acctAfterFill.Account.Holdings[0].Value.Cents() != 748_900 {
				t.Fatalf("expected settled cash $7,489.00, got %s", acctAfterFill.Account.Holdings[0].Value)
			}
			lot1 := acctAfterFill.Account.Holdings[1]
			if lot1.Lot == nil || lot1.Lot.ID != "fill-buy-1" || lot1.Lot.Quantity().String() != "10" || lot1.CostBasis.Cents() != 251_100 {
				t.Fatalf("unexpected created lot: %+v", lot1)
			}
			pCount, pNet = readPendingSummaryForTest(t, ctx, store, "account:taxable-main", DataSourceDomainTransactions)
			if pCount != 0 || pNet.Cents() != 0 {
				t.Fatalf("expected 0 pending after promote+expire, got count=%d net=%s", pCount, pNet)
			}

			// Stale replay of promoted pending order -> ignored_stale_pending.
			stalePend, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "fid-brokerage",
				BrokerageActivities: []NormalizedBrokerageActivity{{
					ExternalRecordID: "ord-pend-buy-1",
					TargetRef:        "account:taxable-main",
					Status:           SourceRecordStatePending,
					Kind:             NormalizedBrokerageKindBuy,
					EffectiveDate:    "2026-06-10",
					Symbol:           "VTI",
					Shares:           mustPortfolioShares(t, "10"),
					Price:            portfolioUSDPtr(25_000),
					ObservedAt:       "2026-06-12T10:00:00Z",
				}},
			})
			if err != nil || !stalePend.Ready || stalePend.IgnoredStaleCount != 1 {
				t.Fatalf("expected ignored_stale_pending, res=%+v err=%v", stalePend, err)
			}

			// Batch 3: Second buy (lot-2: 5 sh @ $260.00 = $1,300.00), qualified dividend ($45.00),
			// cash interest ($12.50), 2:1 split (lot-1 -> 20 sh, lot-2 -> 10 sh), and
			// multi-lot sell via lotSelections (15 sh from fill-buy-1 + 5 sh from lot-2 = 20 sh @ $140.00, $2.00 comm).
			multiRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "fid-brokerage",
				BrokerageActivities: []NormalizedBrokerageActivity{
					{
						ExternalRecordID: "fill-buy-2",
						LotID:            "lot-2",
						TargetRef:        "account:taxable-main",
						Status:           SourceRecordStatePosted,
						Kind:             NormalizedBrokerageKindBuy,
						EffectiveDate:    "2026-06-12",
						Symbol:           "VTI",
						Shares:           mustPortfolioShares(t, "5"),
						Price:            portfolioUSDPtr(26_000), // $260.00 -> $1,300.00
						ObservedAt:       "2026-06-12T15:00:00Z",
					},
					{
						ExternalRecordID: "div-2026-06-15",
						TargetRef:        "account:taxable-main",
						Status:           SourceRecordStatePosted,
						Kind:             NormalizedBrokerageKindDividend,
						EffectiveDate:    "2026-06-15",
						Symbol:           "VTI",
						Amount:           portfolioUSDPtr(4_500), // $45.00
						TaxCharacter:     "qualified",
						ObservedAt:       "2026-06-15T15:00:00Z",
					},
					{
						ExternalRecordID: "int-2026-06-20",
						TargetRef:        "account:taxable-main",
						Status:           SourceRecordStatePosted,
						Kind:             NormalizedBrokerageKindInterest,
						EffectiveDate:    "2026-06-20",
						Amount:           portfolioUSDPtr(1_250), // $12.50
						ObservedAt:       "2026-06-20T15:00:00Z",
					},
					{
						ExternalRecordID: "split-vti-2for1",
						TargetRef:        "account:taxable-main",
						Status:           SourceRecordStatePosted,
						Kind:             NormalizedBrokerageKindSplit,
						EffectiveDate:    "2026-06-22",
						Symbol:           "VTI",
						NewShares:        2,
						OldShares:        1,
						ObservedAt:       "2026-06-22T15:00:00Z",
					},
					{
						ExternalRecordID: "sell-multi-1",
						TargetRef:        "account:taxable-main",
						Status:           SourceRecordStatePosted,
						Kind:             NormalizedBrokerageKindSell,
						EffectiveDate:    "2026-06-25",
						Symbol:           "VTI",
						Shares:           mustPortfolioShares(t, "20"),
						Price:            portfolioUSDPtr(14_000), // $140.00 -> gross $2,800.00, comm $2.00 -> net proceeds $2,798.00
						Commission:       portfolioUSDPtr(200),
						LotSelections: []BrokerageLotSelection{
							{LotID: "fill-buy-1", Shares: *mustPortfolioShares(t, "15")},
							{LotID: "lot-2", Shares: *mustPortfolioShares(t, "5")},
						},
						ObservedAt: "2026-06-25T15:00:00Z",
					},
				},
			})
			if err != nil {
				t.Fatalf("multi-activity brokerage batch: %v", err)
			}
			if !multiRes.Ready || !multiRes.Applied || multiRes.AppliedCount != 5 {
				t.Fatalf("expected 5 applied brokerage activities, got %+v", multiRes)
			}

			// Independently verify final settled cash and remaining lots:
			// Opening cash: $10,000.00
			// - fill-buy-1: -$2,511.00 -> $7,489.00
			// - fill-buy-2: -$1,300.00 -> $6,189.00
			// + div:        +$45.00    -> $6,234.00
			// + interest:   +$12.50    -> $6,246.50
			// + sell-multi: +$2,798.00 -> $9,044.50 (904_450 cents)
			// Remaining lots:
			//   fill-buy-1: 20 - 15 = 5 shares (marked @ $140 = $700.00)
			//   lot-2:      10 - 5  = 5 shares (marked @ $140 = $700.00)
			// Total account balance: $9,044.50 + $1,400.00 = $10,444.50 (1_044_450 cents)
			acctFinal, err := h.InvestmentAccount(ctx, "taxable-main")
			if err != nil {
				t.Fatalf("InvestmentAccount final: %v", err)
			}
			finalBal, _ := acctFinal.Account.Balance.Value()
			if finalBal.Cents() != 1_044_450 {
				t.Fatalf("expected final balance $10,444.50, got %s", finalBal)
			}
			if len(acctFinal.Account.Holdings) != 3 {
				t.Fatalf("expected cash + 2 remaining lots, got %+v", acctFinal.Account.Holdings)
			}
			if acctFinal.Account.Holdings[0].Value.Cents() != 904_450 {
				t.Fatalf("expected settled cash $9,044.50, got %s", acctFinal.Account.Holdings[0].Value)
			}
			if acctFinal.Account.Holdings[1].Lot.Quantity().String() != "5" || acctFinal.Account.Holdings[2].Lot.Quantity().String() != "5" {
				t.Fatalf("expected 5 shares remaining in each lot, got %+v and %+v", acctFinal.Account.Holdings[1].Lot, acctFinal.Account.Holdings[2].Lot)
			}

			// Verify every historical valuation revision persisted cleanly without slice aliasing corruption.
			valsAfterMulti, err := h.InvestmentValuations(ctx, "taxable-main")
			if err != nil {
				t.Fatalf("InvestmentValuations after multi-activity batch: %v", err)
			}
			if len(valsAfterMulti) != 8 {
				t.Fatalf("expected 8 historical valuations (initial + fill-buy-1 + 4 activities + 2 sell legs), got %d", len(valsAfterMulti))
			}
			for _, v := range valsAfterMulti {
				if v.HoldingsStatus != "reconciled" {
					t.Fatalf("revision %s corrupted: holdingsStatus=%q balance=%+v itemized=%s", v.Revision, v.HoldingsStatus, v.Account.Balance, v.ItemizedValue)
				}
			}

			// Batch 4: DRIP dividend reinvestment ($140.00 -> 1 sh VTI @ $140.00) + 2-leg sell
			// exhausting lot-2 completely (5 sh) and reducing fill-buy-1 by 2 sh, then single-lot sell via lotId.
			batch4Res, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "fid-brokerage",
				BrokerageActivities: []NormalizedBrokerageActivity{
					{
						ExternalRecordID: "drip-2026-06-26",
						TargetRef:        "account:taxable-main",
						Status:           SourceRecordStatePosted,
						Kind:             NormalizedBrokerageKindDividend,
						EffectiveDate:    "2026-06-26",
						Symbol:           "VTI",
						Amount:           portfolioUSDPtr(14_000), // $140.00
						Shares:           mustPortfolioShares(t, "1"),
						Price:            portfolioUSDPtr(14_000), // $140.00 -> opens lot "drip-2026-06-26"
						TaxCharacter:     "qualified",
						ObservedAt:       "2026-06-26T15:00:00Z",
					},
					{
						ExternalRecordID: "sell-exhaust-lot2",
						TargetRef:        "account:taxable-main",
						Status:           SourceRecordStatePosted,
						Kind:             NormalizedBrokerageKindSell,
						EffectiveDate:    "2026-06-27",
						Symbol:           "VTI",
						Shares:           mustPortfolioShares(t, "7"),
						Price:            portfolioUSDPtr(14_500), // $145.00 -> $1,015.00 proceeds
						LotSelections: []BrokerageLotSelection{
							{LotID: "fill-buy-1", Shares: *mustPortfolioShares(t, "2")},
							{LotID: "lot-2", Shares: *mustPortfolioShares(t, "5")}, // completely exhausts lot-2
						},
						ObservedAt: "2026-06-27T15:00:00Z",
					},
					{
						ExternalRecordID: "sell-drip-lot",
						TargetRef:        "account:taxable-main",
						Status:           SourceRecordStatePosted,
						Kind:             NormalizedBrokerageKindSell,
						EffectiveDate:    "2026-06-28",
						Symbol:           "VTI",
						Shares:           mustPortfolioShares(t, "1"),
						Price:            portfolioUSDPtr(15_000), // $150.00 proceeds
						LotID:            "drip-2026-06-26",
						ObservedAt:       "2026-06-28T15:00:00Z",
					},
				},
			})
			if err != nil {
				t.Fatalf("batch 4 (DRIP + lot exhaustion + single-lot sell): %v", err)
			}
			if !batch4Res.Ready || !batch4Res.Applied || batch4Res.AppliedCount != 3 {
				t.Fatalf("expected 3 applied items in batch 4, got %+v", batch4Res)
			}
			valsAfterBatch4, err := h.InvestmentValuations(ctx, "taxable-main")
			if err != nil {
				t.Fatalf("InvestmentValuations after batch 4: %v", err)
			}
			for _, v := range valsAfterBatch4 {
				if v.HoldingsStatus != "reconciled" {
					t.Fatalf("batch 4 revision %s corrupted: holdingsStatus=%q balance=%+v itemized=%s", v.Revision, v.HoldingsStatus, v.Account.Balance, v.ItemizedValue)
				}
			}
			// Final cash: $9,044.50 + $0.00 (DRIP) + $1,015.00 + $150.00 = $10,209.50 (1_020_950 cents)
			// Final lot: fill-buy-1 with 3 shares @ $150.00 = $450.00 -> total $10,659.50 (1_065_950 cents).
			acctB4, err := h.InvestmentAccount(ctx, "taxable-main")
			if err != nil {
				t.Fatalf("InvestmentAccount after batch 4: %v", err)
			}
			b4Bal, _ := acctB4.Account.Balance.Value()
			if b4Bal.Cents() != 1_065_950 || len(acctB4.Account.Holdings) != 2 || acctB4.Account.Holdings[0].Value.Cents() != 1_020_950 || acctB4.Account.Holdings[1].Lot.Quantity().String() != "3" {
				t.Fatalf("unexpected account after batch 4: bal=%s holdings=%+v", b4Bal, acctB4.Account.Holdings)
			}

			// Mutating a posted brokerage activity fails closed with mutated_posted_record.
			mutRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "fid-brokerage",
				BrokerageActivities: []NormalizedBrokerageActivity{{
					ExternalRecordID: "int-2026-06-20",
					TargetRef:        "account:taxable-main",
					Status:           SourceRecordStatePosted,
					Kind:             NormalizedBrokerageKindInterest,
					EffectiveDate:    "2026-06-20",
					Amount:           portfolioUSDPtr(1_500), // mutated from $12.50 to $15.00
					ObservedAt:       "2026-06-26T10:00:00Z",
				}},
			})
			if err != nil || mutRes.Ready || mutRes.ConflictCount != 1 || mutRes.Conflicts[0].Code != IngestConflictMutatedPostedRecord {
				t.Fatalf("expected mutated_posted_record conflict, res=%+v err=%v", mutRes, err)
			}

			verifyStoreIntegrityForTest(t, ctx, store)
		})
	}
}

// TestIngestPortfolioQuotesMonotonicityAndAuthority verifies global prices
// ingestion composing invest.SaveDatedQuote with out-of-order stale-quote
// protection and globalAuthorityRank conflict/corroboration/supersession.
func TestIngestPortfolioQuotesMonotonicityAndAuthority(t *testing.T) {
	ctx := t.Context()
	h, store := openIngestTestHousehold(t, false)

	rank10 := 10
	rank20 := 20
	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		EffectiveAt: "2026-06-01",
		Payload: DataSource{
			ID:               "primary-prices",
			Name:             "Primary Market Feed",
			Kind:             DataSourceKindMarketFeed,
			ProviderLabel:    "primary-mkt",
			SupportedDomains: []DataSourceDomain{DataSourceDomainPrices},
			ValuationPolicy:  ValuationPolicyObserved,
			DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
				DataSourceDomainPrices: {GlobalAuthorityRank: &rank10},
			},
		},
	}); err != nil {
		t.Fatalf("SaveDataSource(primary-prices): %v", err)
	}
	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		EffectiveAt: "2026-06-01",
		Payload: DataSource{
			ID:               "secondary-prices",
			Name:             "Secondary Market Feed",
			Kind:             DataSourceKindMarketFeed,
			ProviderLabel:    "secondary-mkt",
			SupportedDomains: []DataSourceDomain{DataSourceDomainPrices},
			ValuationPolicy:  ValuationPolicyObserved,
			DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
				DataSourceDomainPrices: {GlobalAuthorityRank: &rank20},
			},
		},
	}); err != nil {
		t.Fatalf("SaveDataSource(secondary-prices): %v", err)
	}

	// 1. Primary posts VTI $250.125 at 2026-06-30T20:00:00Z.
	res1, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "primary-prices",
		Quotes: []NormalizedQuote{{
			ExternalRecordID: "q-vti-0630",
			Symbol:           "vti", // normalized to VTI
			Price:            mustPortfolioUnitPrice(t, "250.125"),
			AsOf:             "2026-06-30T20:00:00Z",
			ObservedAt:       "2026-06-30T20:01:00Z",
		}},
	})
	if err != nil || !res1.Ready || !res1.Applied || res1.AppliedCount != 1 {
		t.Fatalf("primary quote ingest failed: res=%+v err=%v", res1, err)
	}
	qs, err := h.Quotes(ctx, []string{"VTI"})
	if err != nil || len(qs) != 1 || qs[0].Price.String() != "250.125" || qs[0].Source != "primary-prices" {
		t.Fatalf("unexpected persisted quote: qs=%+v err=%v", qs, err)
	}

	// 2. Out-of-order older quote (2026-06-29) returns ignored_stale_observation and preserves newer quote.
	staleRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "secondary-prices",
		Quotes: []NormalizedQuote{{
			ExternalRecordID: "q-vti-0629-old",
			Symbol:           "VTI",
			Price:            mustPortfolioUnitPrice(t, "248.00"),
			AsOf:             "2026-06-29T20:00:00Z",
			ObservedAt:       "2026-06-30T20:05:00Z",
		}},
	})
	if err != nil || !staleRes.Ready || staleRes.IgnoredStaleCount != 1 || staleRes.Items[0].Status != IngestItemStatusIgnoredStaleObservation {
		t.Fatalf("expected ignored_stale_observation for older quote, res=%+v err=%v", staleRes, err)
	}
	qs, _ = h.Quotes(ctx, []string{"VTI"})
	if qs[0].Price.String() != "250.125" || !qs[0].AsOf.Equal(time.Date(2026, 6, 30, 20, 0, 0, 0, time.UTC)) {
		t.Fatalf("older quote regressed stored quote: %+v", qs[0])
	}

	// 3. Lower-authority disagreeing quote at same timestamp -> authority_conflict.
	confRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "secondary-prices",
		Quotes: []NormalizedQuote{{
			ExternalRecordID: "q-vti-0630-bad",
			Symbol:           "VTI",
			Price:            mustPortfolioUnitPrice(t, "250.50"),
			AsOf:             "2026-06-30T20:00:00Z",
			ObservedAt:       "2026-06-30T20:06:00Z",
		}},
	})
	if err != nil || confRes.Ready || confRes.ConflictCount != 1 || confRes.Conflicts[0].Code != IngestConflictAuthorityConflict {
		t.Fatalf("expected authority_conflict on lower-authority quote, res=%+v err=%v", confRes, err)
	}

	// 4. Lower-authority exact-match quote at same timestamp -> corroborated.
	corrRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "secondary-prices",
		Quotes: []NormalizedQuote{{
			ExternalRecordID: "q-vti-0630-ok",
			Symbol:           "VTI",
			Price:            mustPortfolioUnitPrice(t, "250.125"),
			AsOf:             "2026-06-30T20:00:00Z",
			ObservedAt:       "2026-06-30T20:07:00Z",
		}},
	})
	if err != nil || !corrRes.Ready || corrRes.CorroboratedCount != 1 {
		t.Fatalf("expected quote corroboration, res=%+v err=%v", corrRes, err)
	}

	// 5. Higher-authority supersession on newer timestamp 2026-07-01T20:00:00Z.
	if res, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "secondary-prices",
		Quotes: []NormalizedQuote{{
			ExternalRecordID: "q-vti-0701-sec",
			Symbol:           "VTI",
			Price:            mustPortfolioUnitPrice(t, "252.00"),
			AsOf:             "2026-07-01T20:00:00Z",
			ObservedAt:       "2026-07-01T20:01:00Z",
		}},
	}); err != nil || !res.Ready || !res.Applied {
		t.Fatalf("secondary 2026-07-01 quote failed: res=%+v err=%v", res, err)
	}

	// Primary with fail_closed -> authority_override_required.
	reqOv, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "primary-prices",
		Quotes: []NormalizedQuote{{
			ExternalRecordID: "q-vti-0701-pri",
			Symbol:           "VTI",
			Price:            mustPortfolioUnitPrice(t, "252.25"),
			AsOf:             "2026-07-01T20:00:00Z",
			ObservedAt:       "2026-07-01T20:02:00Z",
		}},
	})
	if err != nil || reqOv.Ready || reqOv.Conflicts[0].Code != IngestConflictAuthorityOverrideReq {
		t.Fatalf("expected authority_override_required, res=%+v err=%v", reqOv, err)
	}

	// Primary with authoritative_supersedes -> updates stored quote cleanly.
	supRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:       "primary-prices",
		ConflictPolicy: IngestConflictPolicyAuthoritativeSupersedes,
		Quotes: []NormalizedQuote{{
			ExternalRecordID: "q-vti-0701-pri",
			Symbol:           "VTI",
			Price:            mustPortfolioUnitPrice(t, "252.25"),
			AsOf:             "2026-07-01T20:00:00Z",
			ObservedAt:       "2026-07-01T20:02:00Z",
		}},
	})
	if err != nil || !supRes.Ready || !supRes.Applied || supRes.AppliedCount != 1 {
		t.Fatalf("expected authoritative_supersedes quote apply, res=%+v err=%v", supRes, err)
	}
	qs, _ = h.Quotes(ctx, []string{"VTI"})
	if qs[0].Price.String() != "252.25" || qs[0].Source != "primary-prices" {
		t.Fatalf("expected superseded quote 252.25 from primary-prices, got %+v", qs[0])
	}

	verifyStoreIntegrityForTest(t, ctx, store)
}

// TestIngestPortfolioLiabilityReconciliationMismatch verifies liabilityBalances
// validating against the canonical LenderLoan register (principal + escrow)
// and surfacing reconciliation_mismatch on any divergence.
func TestIngestPortfolioLiabilityReconciliationMismatch(t *testing.T) {
	ctx := t.Context()
	h, store := openIngestTestHousehold(t, false)

	// Seed a canonical LenderLoan with opening principal $300,000.00 and escrow $2,400.00,
	// plus one attributed bank loan payment on 2026-06-01 ($1,250.00 principal, $950.00 interest, $450.00 escrow).
	if _, err := h.SaveLenderLoan(ctx, LenderLoan{
		ID:            "home-mortgage",
		Date:          "2026-01-01",
		Principal:     USDFromCents(30_000_000), // $300,000.00
		OpeningEscrow: portfolioUSDPtr(240_000), // $2,400.00
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	ofx := depositOFXStatement("BANK1", "CHK1", "loan-pmt-1", "20260601", "-2650.00", "MORTGAGE SERVICER")
	stmtRes, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "BANK1",
		AccountID:   "CHK1",
		Destination: "checking-1",
		Statement:   ofx,
	})
	if err != nil || !stmtRes.Ready {
		t.Fatalf("ImportBankStatement: res=%+v err=%v", stmtRes, err)
	}
	planAfterStmt := readBudgetPlanForTest(t, ctx, store)
	if len(planAfterStmt.BankPostings) != 1 {
		t.Fatalf("expected 1 bank posting after statement import, got %d", len(planAfterStmt.BankPostings))
	}
	if _, err := h.RecordLoanPayment(ctx, RecordLoanPaymentRequest{
		Destination: "checking-1",
		FITID:       "loan-pmt-1",
		Revision:    Revision(planAfterStmt.BankPostings[0].Revision),
		LoanID:      "home-mortgage",
		Principal:   USDFromCents(125_000), // $1,250.00 -> remaining $298,750.00
		Interest:    USDFromCents(95_000),
		Escrow:      portfolioUSDPtr(45_000), // $450.00 -> escrow $2,850.00
	}); err != nil {
		t.Fatalf("RecordLoanPayment: %v", err)
	}

	saveIngestTestSource(t, h, "servicer-feed", DataSourceKindAggregator, ValuationPolicyObserved,
		[]DataSourceDomain{DataSourceDomainLiabilities},
		[]AccountSourceBinding{{
			TargetRef:         "loan:home-mortgage",
			ExternalAccountID: "mtg-001",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainLiabilities},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainLiabilities: 10},
		}},
	)
	saveIngestTestSource(t, h, "servicer-stmt", DataSourceKindStatementFile, ValuationPolicyObserved,
		[]DataSourceDomain{DataSourceDomainLiabilities},
		[]AccountSourceBinding{{
			TargetRef:         "loan:home-mortgage",
			ExternalAccountID: "mtg-stmt-001",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainLiabilities},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainLiabilities: 5},
		}},
	)

	// 1. Principal divergence ($298,749.99 vs canonical $298,750.00) -> reconciliation_mismatch.
	divPrincipal, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "servicer-feed",
		LiabilityBalances: []NormalizedLiabilityBalance{{
			ExternalRecordID: "liab-2026-06-15-bad-prin",
			TargetRef:        "loan:home-mortgage",
			EffectiveDate:    "2026-06-15",
			RemainingBalance: USDFromCents(29_874_999),
			EscrowBalance:    portfolioUSDPtr(285_000),
			ObservedAt:       "2026-06-15T12:00:00Z",
		}},
	})
	if err != nil {
		t.Fatalf("principal divergence ingest: %v", err)
	}
	if divPrincipal.Ready || divPrincipal.Applied || divPrincipal.ConflictCount != 1 {
		t.Fatalf("expected reconciliation_mismatch on principal divergence, got %+v", divPrincipal)
	}
	c := divPrincipal.Conflicts[0]
	if c.Code != IngestConflictReconciliationMismatch || c.FieldPath != "/remainingBalance" ||
		c.ExistingValue != "298750.00" || c.IncomingValue != "298749.99" {
		t.Fatalf("unexpected principal reconciliation_mismatch conflict: %+v", c)
	}

	// 2. Escrow divergence ($2,800.00 vs canonical $2,850.00) -> reconciliation_mismatch.
	divEscrow, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "servicer-feed",
		LiabilityBalances: []NormalizedLiabilityBalance{{
			ExternalRecordID: "liab-2026-06-15-bad-esc",
			TargetRef:        "loan:home-mortgage",
			EffectiveDate:    "2026-06-15",
			RemainingBalance: USDFromCents(29_875_000),
			EscrowBalance:    portfolioUSDPtr(280_000),
			ObservedAt:       "2026-06-15T12:00:00Z",
		}},
	})
	if err != nil || divEscrow.Ready || divEscrow.ConflictCount != 1 {
		t.Fatalf("expected reconciliation_mismatch on escrow divergence, res=%+v err=%v", divEscrow, err)
	}
	if divEscrow.Conflicts[0].Code != IngestConflictReconciliationMismatch || divEscrow.Conflicts[0].FieldPath != "/escrowBalance" ||
		divEscrow.Conflicts[0].ExistingValue != "2850.00" || divEscrow.Conflicts[0].IncomingValue != "2800.00" {
		t.Fatalf("unexpected escrow reconciliation_mismatch conflict: %+v", divEscrow.Conflicts[0])
	}

	// 3. Exact canonical match -> applied; second source matching -> corroborated.
	okLiab, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "servicer-feed",
		LiabilityBalances: []NormalizedLiabilityBalance{{
			ExternalRecordID: "liab-2026-06-15-ok",
			TargetRef:        "loan:home-mortgage",
			EffectiveDate:    "2026-06-15",
			RemainingBalance: USDFromCents(29_875_000),
			EscrowBalance:    portfolioUSDPtr(285_000),
			ObservedAt:       "2026-06-15T12:00:00Z",
		}},
	})
	if err != nil || !okLiab.Ready || !okLiab.Applied || okLiab.AppliedCount != 1 {
		t.Fatalf("expected reconciled liability balance apply, res=%+v err=%v", okLiab, err)
	}

	corrLiab, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "servicer-stmt",
		LiabilityBalances: []NormalizedLiabilityBalance{{
			ExternalRecordID: "stmt-liab-2026-06-15",
			TargetRef:        "loan:home-mortgage",
			EffectiveDate:    "2026-06-15",
			RemainingBalance: USDFromCents(29_875_000),
			EscrowBalance:    portfolioUSDPtr(285_000),
			ObservedAt:       "2026-06-15T18:00:00Z",
		}},
	})
	if err != nil || !corrLiab.Ready || corrLiab.CorroboratedCount != 1 {
		t.Fatalf("expected liability corroboration from second source, res=%+v err=%v", corrLiab, err)
	}

	verifyStoreIntegrityForTest(t, ctx, store)
}

// TestIngestPortfolioAtomicCoverageUpdateCommitAndRollback verifies that
// optional coverageUpdate in IngestNormalizedBatchRequest:
//   - Writes zero coverage changes on dryRun=true while validating coverageUpdate
//   - Commits atomically in the SAME h.db.Update transaction when ready=true
//   - Rolls back completely (zero watermark advance, zero canonical writes)
//     whenever ANY batch item conflicts or coverageUpdate validation fails
func TestIngestPortfolioAtomicCoverageUpdateCommitAndRollback(t *testing.T) {
	for _, useSQLite := range []bool{false, true} {
		name := "memory"
		if useSQLite {
			name = "sqlite"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			h, store := openIngestTestHousehold(t, useSQLite)

			savePortfolioTestAccount(t, h, InvestmentAccount{
				ID:          "acct-cov-1",
				Name:        "Coverage Test Brokerage",
				Owners:      []string{"Alex"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-01",
				Balance:     KnownBalance(USDFromCents(500_000)),
			})
			savePortfolioTestEntity(t, h, "alex", "Alex Rivera")

			saveIngestTestSource(t, h, "vg-sync", DataSourceKindAggregator, ValuationPolicyObserved,
				[]DataSourceDomain{DataSourceDomainBalances, DataSourceDomainPayroll},
				[]AccountSourceBinding{
					{
						TargetRef:         "account:acct-cov-1",
						ExternalAccountID: "vg-cov-1",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
						DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
					},
					{
						TargetRef:         "entity:alex",
						ExternalAccountID: "emp-cov-1",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainPayroll},
						DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainPayroll: 10},
					},
				},
			)

			// 1. dryRun=true with valid valuation + valid coverageUpdate writes ZERO bytes.
			dryRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "vg-sync",
				DryRun:   true,
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "val-0610",
					TargetRef:        "account:acct-cov-1",
					EffectiveDate:    "2026-06-10",
					Balance:          USDFromCents(525_000),
					ObservedAt:       "2026-06-10T20:00:00Z",
				}},
				CoverageUpdate: &RecordSyncCoverageRequest{
					SourceID:       "vg-sync",
					Domain:         DataSourceDomainBalances,
					TargetRef:      "account:acct-cov-1",
					Status:         SyncCoverageStatusComplete,
					CoveredFrom:    "2026-06-01",
					CoveredThrough: "2026-06-10",
					LastSyncedAt:   "2026-06-10T20:05:00Z",
					NewRecordCount: 1,
				},
			})
			if err != nil {
				t.Fatalf("dryRun with coverageUpdate: %v", err)
			}
			if !dryRes.Ready || !dryRes.DryRun || dryRes.Applied || dryRes.AppliedCount != 0 || dryRes.Coverage != nil {
				t.Fatalf("unexpected dryRun result: %+v", dryRes)
			}
			// Verify zero SyncCoverage rows exist and account balance unchanged.
			assessBefore, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
				AsOf:      "2026-06-10",
				SourceIDs: []string{"vg-sync"},
			})
			if err != nil {
				t.Fatalf("AssessSourceCoverage before commit: %v", err)
			}
			if assessBefore.Ready {
				t.Fatalf("expected coverage not ready after dryRun, got %+v", assessBefore)
			}

			// 2. Commit valid valuation + coverageUpdate in ONE atomic transaction.
			commitRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "vg-sync",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "val-0610",
					TargetRef:        "account:acct-cov-1",
					EffectiveDate:    "2026-06-10",
					Balance:          USDFromCents(525_000),
					ObservedAt:       "2026-06-10T20:00:00Z",
				}},
				CoverageUpdate: &RecordSyncCoverageRequest{
					SourceID:       "vg-sync",
					Domain:         DataSourceDomainBalances,
					TargetRef:      "account:acct-cov-1",
					Status:         SyncCoverageStatusComplete,
					CoveredFrom:    "2026-06-01",
					CoveredThrough: "2026-06-10",
					LastSyncedAt:   "2026-06-10T20:05:00Z",
					NewRecordCount: 1,
				},
			})
			if err != nil {
				t.Fatalf("commit with coverageUpdate: %v", err)
			}
			if !commitRes.Ready || !commitRes.Applied || commitRes.AppliedCount != 1 || commitRes.Coverage == nil {
				t.Fatalf("expected atomic commit with coverage, got %+v", commitRes)
			}
			if commitRes.Coverage.Revision != "1" || commitRes.Coverage.Payload.CoveredThrough != "2026-06-10" {
				t.Fatalf("unexpected committed coverage envelope: %+v", commitRes.Coverage)
			}

			// 3. Batch with 1 valid valuation ($550,000 on 2026-06-20) + 1 conflicting payroll
			// ($2,500.01 arithmetic_contradiction) + valid coverageUpdate advancing to 2026-06-20:
			// MUST roll back ALL writes including zero watermark advance!
			rbRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "vg-sync",
				AccountValuations: []NormalizedAccountValuation{{
					ExternalRecordID: "val-0620-should-rollback",
					TargetRef:        "account:acct-cov-1",
					EffectiveDate:    "2026-06-20",
					Balance:          USDFromCents(550_000),
					ObservedAt:       "2026-06-20T20:00:00Z",
				}},
				PayrollObservations: []NormalizedPayrollObservation{{
					ExternalRecordID:   "pay-bad-rollback",
					TargetRef:          "entity:alex",
					EffectiveDate:      "2026-06-20",
					Employer:           "Acme Corp",
					GrossPay:           USDFromCents(500_000),
					NetPay:             USDFromCents(250_001),
					FederalTaxWithheld: portfolioUSDPtr(250_000),
					ObservedAt:         "2026-06-20T20:00:00Z",
				}},
				CoverageUpdate: &RecordSyncCoverageRequest{
					SourceID:       "vg-sync",
					Domain:         DataSourceDomainBalances,
					TargetRef:      "account:acct-cov-1",
					Status:         SyncCoverageStatusComplete,
					CoveredFrom:    "2026-06-11",
					CoveredThrough: "2026-06-20",
					LastSyncedAt:   "2026-06-20T20:05:00Z",
					NewRecordCount: 1,
				},
			})
			if err != nil {
				t.Fatalf("conflict rollback batch returned error: %v", err)
			}
			if rbRes.Ready || rbRes.Applied || rbRes.AppliedCount != 0 || rbRes.Coverage != nil || rbRes.ConflictCount != 1 {
				t.Fatalf("expected atomic rollback with nil coverage, got %+v", rbRes)
			}

			// Verify account valuation remained at $5,250.00 (2026-06-10) AND SyncCoverage remained at rev 1 (2026-06-10).
			acct, _ := h.InvestmentAccount(ctx, "acct-cov-1")
			bal, _ := acct.Account.Balance.Value()
			if bal.Cents() != 525_000 || acct.Account.AsOf != "2026-06-10" {
				t.Fatalf("account valuation leaked past conflict rollback: bal=%s asOf=%s", bal, acct.Account.AsOf)
			}
			covID, _ := FormatSyncCoverageID("vg-sync", DataSourceDomainBalances, "account:acct-cov-1")
			if err := store.View(ctx, func(tx household.Reader) error {
				rev, env, exists, err := loadSyncCoverageTx(tx, covID)
				if err != nil {
					return err
				}
				if !exists || rev != 1 || env.Payload.CoveredThrough != "2026-06-10" {
					return fmt.Errorf("coverage watermark advanced on rollback! exists=%v rev=%d through=%s", exists, rev, env.Payload.CoveredThrough)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			// 4. Invalid coverageUpdate (out-of-order lastSyncedAt without allowBackfill) fails closed in BOTH dryRun and commit
			// and rolls back valid batch items!
			for _, dry := range []bool{true, false} {
				_, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
					SourceID: "vg-sync",
					DryRun:   dry,
					AccountValuations: []NormalizedAccountValuation{{
						ExternalRecordID: "val-0625-invalid-cov",
						TargetRef:        "account:acct-cov-1",
						EffectiveDate:    "2026-06-25",
						Balance:          USDFromCents(560_000),
						ObservedAt:       "2026-06-25T20:00:00Z",
					}},
					CoverageUpdate: &RecordSyncCoverageRequest{
						SourceID:       "vg-sync",
						Domain:         DataSourceDomainBalances,
						TargetRef:      "account:acct-cov-1",
						Status:         SyncCoverageStatusComplete,
						CoveredFrom:    "2026-06-01",
						CoveredThrough: "2026-06-05",
						LastSyncedAt:   "2026-06-05T20:05:00Z", // precedes existing 2026-06-10T20:05:00Z
						NewRecordCount: 1,
					},
				})
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("dryRun=%v: expected ErrInvalidInput for out-of-order coverageUpdate, got %v", dry, err)
				}
			}
			acct, _ = h.InvestmentAccount(ctx, "acct-cov-1")
			bal, _ = acct.Account.Balance.Value()
			if bal.Cents() != 525_000 || acct.Account.AsOf != "2026-06-10" {
				t.Fatalf("account valuation leaked when coverageUpdate failed: bal=%s asOf=%s", bal, acct.Account.AsOf)
			}

			verifyStoreIntegrityForTest(t, ctx, store)
		})
	}
}

// TestIngestPortfolioConcurrencyRace exercises concurrent dryRun, commit,
// AssessSourceCoverage, and Quotes reads under -race.
func TestIngestPortfolioConcurrencyRace(t *testing.T) {
	ctx := t.Context()
	h, store := openIngestTestHousehold(t, false)

	savePortfolioTestEntity(t, h, "alex", "Alex Rivera")
	rank10 := 10
	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		EffectiveAt: "2026-06-01",
		Payload: DataSource{
			ID:               "race-src",
			Name:             "Race Test Source",
			Kind:             DataSourceKindAggregator,
			ProviderLabel:    "race-adapter",
			SupportedDomains: []DataSourceDomain{DataSourceDomainPayroll, DataSourceDomainPrices},
			ValuationPolicy:  ValuationPolicyObserved,
			DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
				DataSourceDomainPrices: {GlobalAuthorityRank: &rank10},
			},
			Bindings: []AccountSourceBinding{{
				TargetRef:         "entity:alex",
				ExternalAccountID: "race-alex",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainPayroll},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainPayroll: 10},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveDataSource: %v", err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for g := range 6 {
		g := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			day := fmt.Sprintf("2026-06-%02d", 10+g)
			res, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID: "race-src",
				PayrollObservations: []NormalizedPayrollObservation{{
					ExternalRecordID:   fmt.Sprintf("race-pay-%d", g),
					TargetRef:          "entity:alex",
					EffectiveDate:      day,
					Employer:           "Race Corp",
					GrossPay:           USDFromCents(400_000),
					NetPay:             USDFromCents(300_000),
					FederalTaxWithheld: portfolioUSDPtr(100_000),
					ObservedAt:         day + "T12:00:00Z",
				}},
				Quotes: []NormalizedQuote{{
					ExternalRecordID: fmt.Sprintf("race-q-%d", g),
					Symbol:           fmt.Sprintf("SYM%d", g),
					Price:            mustPortfolioUnitPrice(t, fmt.Sprintf("%d.25", 100+g)),
					AsOf:             day + "T20:00:00Z",
					ObservedAt:       day + "T20:01:00Z",
				}},
			})
			if err != nil {
				errCh <- fmt.Errorf("goroutine %d ingest: %w", g, err)
				return
			}
			if !res.Ready || !res.Applied {
				errCh <- fmt.Errorf("goroutine %d unexpected result: %+v", g, res)
				return
			}
			if _, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
				AsOf:      "2026-06-20",
				SourceIDs: []string{"race-src"},
			}); err != nil {
				errCh <- fmt.Errorf("goroutine %d assess: %w", g, err)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	verifyStoreIntegrityForTest(t, ctx, store)
}

func TestIngestNormalizedBatchPayrollPopulatesBreakdownAndLegacyCompat(t *testing.T) {
	for _, useSQLite := range []bool{false, true} {
		name := "memory"
		if useSQLite {
			name = "sqlite"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			h, store := openIngestTestHousehold(t, useSQLite)

			savePortfolioTestEntity(t, h, "alex", "Alex Rivera")
			saveIngestTestSource(t, h, "adp-payroll", DataSourceKindPayrollExport, ValuationPolicyObserved,
				[]DataSourceDomain{DataSourceDomainPayroll},
				[]AccountSourceBinding{{
					TargetRef:         "entity:alex",
					ExternalAccountID: "emp-alex",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainPayroll},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainPayroll: 10},
				}},
			)
			saveIngestTestSource(t, h, "agg-payroll", DataSourceKindAggregator, ValuationPolicyEstimated,
				[]DataSourceDomain{DataSourceDomainPayroll},
				[]AccountSourceBinding{{
					TargetRef:         "entity:alex",
					ExternalAccountID: "agg-alex",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainPayroll},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainPayroll: 20},
				}},
			)

			// 1. Seed a legacy payroll SourceRecord without PayrollBreakdown and verify
			// it loads and validates identically alongside new records.
			legacyID, err := FormatSourceRecordID("adp-payroll", DataSourceDomainPayroll, "pay-legacy-2026-05-15")
			if err != nil {
				t.Fatalf("FormatSourceRecordID: %v", err)
			}
			legacyAmt := USDFromCents(310_000)
			if err := store.Update(ctx, func(tx household.Writer) error {
				_, err := writeSourceRecordTx(tx, time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC), SourceRecord{
					ID:                 legacyID,
					SourceID:           "adp-payroll",
					ExternalRecordID:   "pay-legacy-2026-05-15",
					TargetRef:          "entity:alex",
					Domain:             DataSourceDomainPayroll,
					LifecycleState:     SourceRecordStatePosted,
					EffectiveDate:      "2026-05-15",
					ObservedAt:         "2026-05-15T12:00:00Z",
					ImportedAt:         "2026-05-15T12:00:00Z",
					ValuationPolicy:    ValuationPolicyObserved,
					AuthorityRank:      10,
					Amount:             &legacyAmt,
					CanonicalRecordRef: "source-record:" + legacyID,
					PayloadDigest:      "1111111111111111111111111111111111111111111111111111111111111111",
				}, sourceRecordWriteMeta{EffectiveAt: "2026-05-15"})
				return err
			}); err != nil {
				t.Fatalf("seed legacy payroll SourceRecord: %v", err)
			}

			// 2. Ingest itemized payroll observation with preTaxRetirement, rothRetirement,
			// and hsaContribution -> SourceRecord.PayrollBreakdown is populated with exact cents.
			obs := NormalizedPayrollObservation{
				ExternalRecordID:   "pay-2026-06-05",
				TargetRef:          "entity:alex",
				EffectiveDate:      "2026-06-05",
				Employer:           "  Acme Corp  ",
				GrossPay:           USDFromCents(500_000), // $5,000.00
				NetPay:             USDFromCents(321_548), // $3,215.48
				FederalTaxWithheld: portfolioUSDPtr(55_000),
				StateTaxWithheld:   portfolioUSDPtr(20_000),
				SocialSecurityTax:  portfolioUSDPtr(31_000),
				MedicareTax:        portfolioUSDPtr(7_250),
				PreTaxRetirement:   portfolioUSDPtr(40_000), // $400.00
				RothRetirement:     portfolioUSDPtr(10_000), // $100.00
				HSAContribution:    portfolioUSDPtr(10_000), // $100.00
				HealthInsurance:    portfolioUSDPtr(5_202),  // $52.02
				ObservedAt:         "2026-06-05T12:00:00Z",
			}
			res, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID:            "adp-payroll",
				PayrollObservations: []NormalizedPayrollObservation{obs},
			})
			if err != nil || !res.Ready || !res.Applied || res.AppliedCount != 1 {
				t.Fatalf("payroll ingest failed: res=%+v err=%v", res, err)
			}

			// 3. Second payroll source corroborates identical payload -> corroborated record
			// also retains exact PayrollBreakdown.
			corrObs := obs
			corrObs.ExternalRecordID = "agg-pay-2026-06-05"
			corrRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID:            "agg-payroll",
				PayrollObservations: []NormalizedPayrollObservation{corrObs},
			})
			if err != nil || !corrRes.Ready || !corrRes.Applied || corrRes.CorroboratedCount != 1 {
				t.Fatalf("payroll corroboration failed: res=%+v err=%v", corrRes, err)
			}

			// 4. Lower-authority source posts 2026-06-19, then higher-authority source supersedes
			// with authoritative_supersedes -> superseding SourceRecord retains exact PayrollBreakdown.
			lowObs := NormalizedPayrollObservation{
				ExternalRecordID:   "agg-pay-2026-06-19",
				TargetRef:          "entity:alex",
				EffectiveDate:      "2026-06-19",
				Employer:           "Acme Corp",
				GrossPay:           USDFromCents(500_000),
				NetPay:             USDFromCents(320_000),
				FederalTaxWithheld: portfolioUSDPtr(180_000),
				ObservedAt:         "2026-06-19T12:00:00Z",
			}
			if lowRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID:            "agg-payroll",
				PayrollObservations: []NormalizedPayrollObservation{lowObs},
			}); err != nil || !lowRes.Ready || !lowRes.Applied {
				t.Fatalf("lower-authority payroll ingest failed: res=%+v err=%v", lowRes, err)
			}
			highObs := NormalizedPayrollObservation{
				ExternalRecordID:   "adp-pay-2026-06-19",
				TargetRef:          "entity:alex",
				EffectiveDate:      "2026-06-19",
				Employer:           "Acme Corp",
				GrossPay:           USDFromCents(500_000),
				NetPay:             USDFromCents(321_548),
				FederalTaxWithheld: portfolioUSDPtr(55_000),
				StateTaxWithheld:   portfolioUSDPtr(20_000),
				SocialSecurityTax:  portfolioUSDPtr(31_000),
				MedicareTax:        portfolioUSDPtr(7_250),
				PreTaxRetirement:   portfolioUSDPtr(40_000),
				RothRetirement:     portfolioUSDPtr(10_000),
				HSAContribution:    portfolioUSDPtr(10_000),
				HealthInsurance:    portfolioUSDPtr(5_202),
				ObservedAt:         "2026-06-19T13:00:00Z",
			}
			supRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID:            "adp-payroll",
				ConflictPolicy:      IngestConflictPolicyAuthoritativeSupersedes,
				PayrollObservations: []NormalizedPayrollObservation{highObs},
			})
			if err != nil || !supRes.Ready || !supRes.Applied || supRes.AppliedCount != 1 {
				t.Fatalf("authoritative_supersedes payroll ingest failed: res=%+v err=%v", supRes, err)
			}

			// Verify persisted SourceRecords across applied, corroborated, superseded, and legacy rows.
			if err := store.View(ctx, func(tx household.Reader) error {
				checkBreakdown := func(sourceID, extID string) error {
					_, env, ok, err := loadSourceRecordByPartsTx(tx, sourceID, DataSourceDomainPayroll, extID)
					if err != nil || !ok {
						return fmt.Errorf("load %s/%s: ok=%v err=%v", sourceID, extID, ok, err)
					}
					pb := env.Payload.PayrollBreakdown
					if pb == nil {
						return fmt.Errorf("%s/%s missing PayrollBreakdown", sourceID, extID)
					}
					if pb.Employer != "Acme Corp" ||
						pb.GrossPay.Cents() != 500_000 ||
						pb.NetPay.Cents() != 321_548 ||
						pb.PreTaxRetirement == nil || pb.PreTaxRetirement.Cents() != 40_000 ||
						pb.RothRetirement == nil || pb.RothRetirement.Cents() != 10_000 ||
						pb.HSAContribution == nil || pb.HSAContribution.Cents() != 10_000 ||
						pb.HealthInsurance == nil || pb.HealthInsurance.Cents() != 5_202 ||
						pb.OtherDeductions != nil {
						return fmt.Errorf("%s/%s unexpected PayrollBreakdown: %+v", sourceID, extID, pb)
					}
					return nil
				}
				for _, tc := range [][2]string{
					{"adp-payroll", "pay-2026-06-05"},
					{"agg-payroll", "agg-pay-2026-06-05"},
					{"adp-payroll", "adp-pay-2026-06-19"},
				} {
					if err := checkBreakdown(tc[0], tc[1]); err != nil {
						return err
					}
				}
				// Legacy record without PayrollBreakdown remains readable and valid.
				_, legEnv, ok, err := loadSourceRecordTx(tx, legacyID)
				if err != nil || !ok {
					return fmt.Errorf("load legacy record: ok=%v err=%v", ok, err)
				}
				if legEnv.Payload.PayrollBreakdown != nil || legEnv.Payload.Amount == nil || legEnv.Payload.Amount.Cents() != 310_000 {
					return fmt.Errorf("unexpected legacy record: %+v", legEnv.Payload)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			verifyStoreIntegrityForTest(t, ctx, store)
		})
	}
}
