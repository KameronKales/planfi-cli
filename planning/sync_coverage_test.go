package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func syncCovIntPtr(v int) *int    { return &v }
func syncCovBoolPtr(v bool) *bool { return &v }

func mustSaveSyncTestSource(t *testing.T, h *Household, ds DataSource) VersionedEnvelope[DataSource] {
	t.Helper()
	env, err := h.SaveDataSource(context.Background(), SaveDataSourceRequest{
		Payload:     ds,
		EffectiveAt: "2026-06-01",
	})
	if err != nil {
		t.Fatalf("SaveDataSource(%s): %v", ds.ID, err)
	}
	return env
}

func findSourceCoverage(t *testing.T, res AssessSourceCoverageResult, sourceID string, domain DataSourceDomain, targetRef SourceTargetRef) SourceDomainCoverage {
	t.Helper()
	for _, sc := range res.Sources {
		if sc.SourceID == sourceID && sc.Domain == domain && sc.TargetRef == targetRef {
			return sc
		}
	}
	t.Fatalf("source coverage (%s, %s, %s) not found in %+v", sourceID, domain, targetRef, res.Sources)
	return SourceDomainCoverage{}
}

func findTargetSummary(t *testing.T, res AssessSourceCoverageResult, targetRef SourceTargetRef, domain DataSourceDomain) TargetCoverageSummary {
	t.Helper()
	for _, ts := range res.Targets {
		if ts.TargetRef == targetRef && ts.Domain == domain {
			return ts
		}
	}
	t.Fatalf("target summary (%s, %s) not found in %+v", targetRef, domain, res.Targets)
	return TargetCoverageSummary{}
}

// TestSyncCoverageFinancialCase2A_NoActivityFreshnessCutoff verifies Financial
// Case 2A: no_activity with newRecordCount=0 is fresh=true, ready=true at
// stalenessDays == maxStaleDays and transitions to stale (fresh=false,
// ready=false) at stalenessDays == maxStaleDays + 1; no_activity with
// newRecordCount > 0 or non-empty errorCode fails closed.
func TestSyncCoverageFinancialCase2A_NoActivityFreshnessCutoff(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			h, st := openDataSourceTestHousehold(t, backend)
			fix := seedDataSourceTestHousehold(t, h)

			mustSaveSyncTestSource(t, h, DataSource{
				ID:               "chase-agg",
				Name:             "Chase Aggregator",
				Kind:             DataSourceKindAggregator,
				SupportedDomains: []DataSourceDomain{DataSourceDomainTransactions},
				ValuationPolicy:  ValuationPolicyObserved,
				Bindings: []AccountSourceBinding{{
					TargetRef:         SourceTargetRef("bank:" + fix.depositBankDest),
					ExternalAccountID: "ext-chase-chk-1",
					BankAccountKind:   BankAccountKindDeposit,
					SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 20},
					MaxStaleDays:      syncCovIntPtr(3),
				}},
			})

			// Reject no_activity with newRecordCount > 0.
			_, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
				SourceID:       "chase-agg",
				Domain:         DataSourceDomainTransactions,
				TargetRef:      SourceTargetRef("bank:" + fix.depositBankDest),
				Status:         SyncCoverageStatusNoActivity,
				CoveredFrom:    "2026-06-01",
				CoveredThrough: "2026-06-10",
				LastSyncedAt:   "2026-06-10T10:00:00Z",
				NewRecordCount: 1,
			})
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("no_activity with newRecordCount=1 err = %v, want ErrInvalidInput", err)
			}
			if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/newRecordCount" {
				t.Fatalf("no_activity newRecordCount pointer = (%q, %v), want /newRecordCount", ptr, ok)
			}

			// Reject no_activity with errorCode != "".
			_, err = h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
				SourceID:       "chase-agg",
				Domain:         DataSourceDomainTransactions,
				TargetRef:      SourceTargetRef("bank:" + fix.depositBankDest),
				Status:         SyncCoverageStatusNoActivity,
				CoveredFrom:    "2026-06-01",
				CoveredThrough: "2026-06-10",
				LastSyncedAt:   "2026-06-10T10:00:00Z",
				NewRecordCount: 0,
				ErrorCode:      "unexpected",
			})
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("no_activity with errorCode err = %v, want ErrInvalidInput", err)
			}
			if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/errorCode" {
				t.Fatalf("no_activity errorCode pointer = (%q, %v), want /errorCode", ptr, ok)
			}

			// Record clean no_activity sync on 2026-06-10 covering [2026-06-01, 2026-06-10].
			env, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
				SourceID:       "chase-agg",
				Domain:         DataSourceDomainTransactions,
				TargetRef:      SourceTargetRef("bank:" + fix.depositBankDest),
				Status:         SyncCoverageStatusNoActivity,
				CoveredFrom:    "2026-06-01",
				CoveredThrough: "2026-06-10",
				LastSyncedAt:   "2026-06-10T10:00:00Z",
				NewRecordCount: 0,
			})
			if err != nil {
				t.Fatalf("RecordSyncCoverage(no_activity): %v", err)
			}
			if env.Payload.ID != "chase-agg|transactions|bank:"+fix.depositBankDest {
				t.Fatalf("unexpected composite id %q", env.Payload.ID)
			}
			if env.Payload.LastSuccessfulSyncAt != "2026-06-10T10:00:00Z" {
				t.Fatalf("lastSuccessfulSyncAt = %q, want 2026-06-10T10:00:00Z", env.Payload.LastSuccessfulSyncAt)
			}

			// Exact cutoff boundary: asOf = 2026-06-13 -> stalenessDays == 3 == maxStaleDays -> fresh=true, ready=true.
			resFresh, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
				AsOf:                  "2026-06-13",
				IncludeUnboundTargets: syncCovBoolPtr(false),
			})
			if err != nil {
				t.Fatalf("AssessSourceCoverage(2026-06-13): %v", err)
			}
			if !resFresh.Ready {
				t.Fatalf("asOf=2026-06-13 overall Ready = false, want true")
			}
			if resFresh.EvaluatedAt != "2026-06-13T23:59:59Z" {
				t.Fatalf("default EvaluatedAt = %q, want 2026-06-13T23:59:59Z", resFresh.EvaluatedAt)
			}
			scFresh := findSourceCoverage(t, resFresh, "chase-agg", DataSourceDomainTransactions, SourceTargetRef("bank:"+fix.depositBankDest))
			if scFresh.EffectiveStatus != EffectiveCoverageNoActivity || !scFresh.Fresh || !scFresh.Ready || scFresh.RequiresAttention {
				t.Fatalf("cutoff day 3 unexpected: %+v", scFresh)
			}
			if scFresh.StalenessDays == nil || *scFresh.StalenessDays != 3 || scFresh.MaxStaleDays != 3 {
				t.Fatalf("cutoff day 3 staleness = (%v, max=%d), want (3, 3)", scFresh.StalenessDays, scFresh.MaxStaleDays)
			}
			tsFresh := findTargetSummary(t, resFresh, SourceTargetRef("bank:"+fix.depositBankDest), DataSourceDomainTransactions)
			if tsFresh.EffectiveStatus != EffectiveCoverageNoActivity || !tsFresh.Fresh || !tsFresh.Ready || tsFresh.SatisfiedBySourceID != "chase-agg" {
				t.Fatalf("cutoff day 3 target summary unexpected: %+v", tsFresh)
			}

			// One day past cutoff: asOf = 2026-06-14 -> stalenessDays == 4 > maxStaleDays -> stale, fresh=false, ready=false.
			resStale, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
				AsOf:                  "2026-06-14",
				IncludeUnboundTargets: syncCovBoolPtr(false),
			})
			if err != nil {
				t.Fatalf("AssessSourceCoverage(2026-06-14): %v", err)
			}
			if resStale.Ready {
				t.Fatalf("asOf=2026-06-14 overall Ready = true, want false")
			}
			scStale := findSourceCoverage(t, resStale, "chase-agg", DataSourceDomainTransactions, SourceTargetRef("bank:"+fix.depositBankDest))
			if scStale.EffectiveStatus != EffectiveCoverageStale || scStale.Fresh || scStale.Ready || !scStale.RequiresAttention {
				t.Fatalf("cutoff day 4 unexpected: %+v", scStale)
			}
			if scStale.StalenessDays == nil || *scStale.StalenessDays != 4 {
				t.Fatalf("cutoff day 4 staleness = %v, want 4", scStale.StalenessDays)
			}
			tsStale := findTargetSummary(t, resStale, SourceTargetRef("bank:"+fix.depositBankDest), DataSourceDomainTransactions)
			if tsStale.EffectiveStatus != EffectiveCoverageStale || tsStale.Fresh || tsStale.Ready || tsStale.SatisfiedBySourceID != "" {
				t.Fatalf("cutoff day 4 target summary unexpected: %+v", tsStale)
			}

			// Storage verifier must report zero integrity issues.
			if err := st.View(ctx, func(r household.Reader) error {
				_, issues, verr := storage.VerifyReader(r, storage.Version)
				if verr != nil {
					return verr
				}
				if len(issues) != 0 {
					t.Fatalf("VerifyReader issues: %+v", issues)
				}
				return nil
			}); err != nil {
				t.Fatalf("VerifyReader view: %v", err)
			}
		})
	}
}

// TestSyncCoverageFinancialCase2B_PartialFailureAndCoalescing verifies
// Financial Case 2B: partial_failure requires errorCode, preserves
// CoveredThrough and LastSuccessfulSyncAt, retains resumeCursor; disjoint
// windows emit incomplete_history with exact calendar gap dates; overlapping
// backfill coalesces cleanly into a single gap-free window and clears errors.
func TestSyncCoverageFinancialCase2B_PartialFailureAndCoalescing(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "memory")
	fix := seedDataSourceTestHousehold(t, h)
	target := SourceTargetRef("account:" + fix.accountID)

	mustSaveSyncTestSource(t, h, DataSource{
		ID:               "vanguard-csv",
		Name:             "Vanguard CSV Export",
		Kind:             DataSourceKindBrokerExport,
		SupportedDomains: []DataSourceDomain{DataSourceDomainTransactions},
		ValuationPolicy:  ValuationPolicyObserved,
		Bindings: []AccountSourceBinding{{
			TargetRef:         target,
			ExternalAccountID: "vg-taxable-1",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
			MaxStaleDays:      syncCovIntPtr(30),
		}},
	})

	// Step 1: complete [2026-01-01, 2026-03-31].
	env1, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "vanguard-csv",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      target,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-01-01",
		CoveredThrough: "2026-03-31",
		LastSyncedAt:   "2026-04-01T08:00:00Z",
		NewRecordCount: 42,
		SourceDocID:    fix.docID,
		ActorEntityID:  fix.entityID,
	})
	if err != nil {
		t.Fatalf("Step 1 RecordSyncCoverage: %v", err)
	}
	if env1.Revision != RevisionFromInt64(1) || env1.Payload.CoveredFrom != "2026-01-01" || env1.Payload.CoveredThrough != "2026-03-31" {
		t.Fatalf("Step 1 unexpected envelope: %+v", env1)
	}

	// Reject partial_failure without errorCode.
	_, err = h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:            "vanguard-csv",
		Domain:              DataSourceDomainTransactions,
		TargetRef:           target,
		Status:              SyncCoverageStatusPartialFailure,
		FailedWindowFrom:    "2026-04-01",
		FailedWindowThrough: "2026-04-30",
		LastSyncedAt:        "2026-05-01T08:00:00Z",
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("partial_failure without errorCode err = %v, want ErrInvalidInput", err)
	}
	if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/errorCode" {
		t.Fatalf("partial_failure errorCode pointer = (%q, %v), want /errorCode", ptr, ok)
	}

	// Step 2: partial_failure on [2026-04-01, 2026-04-30] even if caller erroneously passes coveredFrom/coveredThrough.
	env2, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:            "vanguard-csv",
		Domain:              DataSourceDomainTransactions,
		TargetRef:           target,
		Status:              SyncCoverageStatusPartialFailure,
		CoveredFrom:         "2026-04-01",
		CoveredThrough:      "2026-04-15",
		FailedWindowFrom:    "2026-04-01",
		FailedWindowThrough: "2026-04-30",
		LastSyncedAt:        "2026-05-01T08:00:00Z",
		ErrorCode:           "timeout",
		ErrorMessage:        "upstream export timed out on April page 3",
		ResumeCursor:        "page-token-apr-3",
	})
	if err != nil {
		t.Fatalf("Step 2 RecordSyncCoverage(partial_failure): %v", err)
	}
	if env2.Payload.CoveredFrom != "2026-01-01" || env2.Payload.CoveredThrough != "2026-03-31" {
		t.Fatalf("partial_failure clobbered covered bounds: %s..%s", env2.Payload.CoveredFrom, env2.Payload.CoveredThrough)
	}
	if len(env2.Payload.CoveredWindows) != 1 || env2.Payload.CoveredWindows[0] != (DateRange{From: "2026-01-01", Through: "2026-03-31"}) {
		t.Fatalf("partial_failure mutated coveredWindows: %+v", env2.Payload.CoveredWindows)
	}
	if env2.Payload.LastSuccessfulSyncAt != "2026-04-01T08:00:00Z" {
		t.Fatalf("partial_failure clobbered lastSuccessfulSyncAt: %q", env2.Payload.LastSuccessfulSyncAt)
	}
	if env2.Payload.ResumeCursor != "page-token-apr-3" || env2.Payload.ErrorCode != "timeout" {
		t.Fatalf("partial_failure did not preserve error/cursor: %+v", env2.Payload)
	}
	wantAprGap := CoverageGap{From: "2026-04-01", Through: "2026-04-30", Reason: CoverageGapReasonPartialFailure}
	if !slices.Equal(env2.Payload.Gaps, []CoverageGap{wantAprGap}) {
		t.Fatalf("Step 2 gaps = %+v, want [%+v]", env2.Payload.Gaps, wantAprGap)
	}

	// Assess after Step 2 -> partial_failure (Level 5 precedence).
	assess2, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-05-01",
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(Step 2): %v", err)
	}
	sc2 := findSourceCoverage(t, assess2, "vanguard-csv", DataSourceDomainTransactions, target)
	if sc2.EffectiveStatus != EffectiveCoveragePartialFailure || sc2.Fresh || sc2.Ready || !sc2.RequiresAttention {
		t.Fatalf("Step 2 assess unexpected: %+v", sc2)
	}
	if sc2.ResumeCursor != "page-token-apr-3" || sc2.ErrorCode != "timeout" {
		t.Fatalf("Step 2 assess lost cursor/errorCode: %+v", sc2)
	}

	// Step 3: complete [2026-05-01, 2026-06-15] -> disjoint windows, April gap remains!
	env3, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "vanguard-csv",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      target,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-05-01",
		CoveredThrough: "2026-06-15",
		LastSyncedAt:   "2026-06-15T12:00:00Z",
		NewRecordCount: 19,
	})
	if err != nil {
		t.Fatalf("Step 3 RecordSyncCoverage: %v", err)
	}
	wantWindows3 := []DateRange{
		{From: "2026-01-01", Through: "2026-03-31"},
		{From: "2026-05-01", Through: "2026-06-15"},
	}
	if !slices.Equal(env3.Payload.CoveredWindows, wantWindows3) {
		t.Fatalf("Step 3 coveredWindows = %+v, want %+v", env3.Payload.CoveredWindows, wantWindows3)
	}
	if env3.Payload.CoveredFrom != "2026-01-01" || env3.Payload.CoveredThrough != "2026-06-15" {
		t.Fatalf("Step 3 covered bounds = %s..%s, want 2026-01-01..2026-06-15", env3.Payload.CoveredFrom, env3.Payload.CoveredThrough)
	}
	if !slices.Equal(env3.Payload.Gaps, []CoverageGap{wantAprGap}) {
		t.Fatalf("Step 3 gaps = %+v, want [%+v]", env3.Payload.Gaps, wantAprGap)
	}
	if env3.Payload.ResumeCursor != "page-token-apr-3" {
		t.Fatalf("Step 3 should preserve resumeCursor while April failure gap remains uncovered; got %q", env3.Payload.ResumeCursor)
	}

	// Assess for [2026-01-01, 2026-06-15] at asOf=2026-06-20 (staleness=5 <= 30) -> incomplete_history with exact April gap and fresh=true, ready=false!
	assess3, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-20",
		WindowFrom:            "2026-01-01",
		WindowThrough:         "2026-06-15",
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(Step 3): %v", err)
	}
	if assess3.Ready {
		t.Fatalf("Step 3 overall Ready = true, want false")
	}
	sc3 := findSourceCoverage(t, assess3, "vanguard-csv", DataSourceDomainTransactions, target)
	if sc3.EffectiveStatus != EffectiveCoverageIncompleteHistory || !sc3.Fresh || sc3.Ready || !sc3.RequiresAttention {
		t.Fatalf("Step 3 assess unexpected: %+v", sc3)
	}
	if !slices.Equal(sc3.Gaps, []CoverageGap{wantAprGap}) {
		t.Fatalf("Step 3 assess gaps = %+v, want [%+v]", sc3.Gaps, wantAprGap)
	}
	// Also verify internal gap detection even when WindowFrom/WindowThrough are omitted.
	assess3NoWin, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-20",
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(Step 3 no window): %v", err)
	}
	sc3NoWin := findSourceCoverage(t, assess3NoWin, "vanguard-csv", DataSourceDomainTransactions, target)
	if sc3NoWin.EffectiveStatus != EffectiveCoverageIncompleteHistory || !slices.Equal(sc3NoWin.Gaps, []CoverageGap{wantAprGap}) {
		t.Fatalf("Step 3 no-window assess unexpected: %+v", sc3NoWin)
	}

	// Step 4: overlapping backfill [2026-03-28, 2026-05-03] coalesces into one gap-free window and clears error/cursor.
	env4, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "vanguard-csv",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      target,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-03-28",
		CoveredThrough: "2026-05-03",
		LastSyncedAt:   "2026-06-16T09:00:00Z",
		NewRecordCount: 11,
	})
	if err != nil {
		t.Fatalf("Step 4 RecordSyncCoverage(backfill): %v", err)
	}
	wantWindows4 := []DateRange{{From: "2026-01-01", Through: "2026-06-15"}}
	if !slices.Equal(env4.Payload.CoveredWindows, wantWindows4) {
		t.Fatalf("Step 4 coveredWindows = %+v, want %+v", env4.Payload.CoveredWindows, wantWindows4)
	}
	if len(env4.Payload.Gaps) != 0 {
		t.Fatalf("Step 4 gaps = %+v, want empty", env4.Payload.Gaps)
	}
	if env4.Payload.ErrorCode != "" || env4.Payload.ErrorMessage != "" || env4.Payload.ResumeCursor != "" {
		t.Fatalf("Step 4 expected cleared error/cursor after gap resolution, got code=%q msg=%q cursor=%q",
			env4.Payload.ErrorCode, env4.Payload.ErrorMessage, env4.Payload.ResumeCursor)
	}

	assess4, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-20",
		WindowFrom:            "2026-01-01",
		WindowThrough:         "2026-06-15",
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(Step 4): %v", err)
	}
	if !assess4.Ready {
		t.Fatalf("Step 4 overall Ready = false, want true")
	}
	sc4 := findSourceCoverage(t, assess4, "vanguard-csv", DataSourceDomainTransactions, target)
	if sc4.EffectiveStatus != EffectiveCoverageComplete || !sc4.Fresh || !sc4.Ready || sc4.RequiresAttention || len(sc4.Gaps) != 0 {
		t.Fatalf("Step 4 assess unexpected: %+v", sc4)
	}

	// Verify 21-domain AuditLog and VerifyReader after 4 monotonic revisions.
	auditRes, err := h.AuditLog(ctx, AuditLogRequest{
		TargetRef: &AuditLogTargetRef{
			Domain:   "sync-coverage",
			KeyParts: []string{env1.Payload.ID},
		},
	})
	if err != nil {
		t.Fatalf("AuditLog(sync-coverage): %v", err)
	}
	if len(auditRes.Entries) != 4 {
		t.Fatalf("AuditLog sync-coverage entries = %d, want 4", len(auditRes.Entries))
	}
	if err := st.View(ctx, func(r household.Reader) error {
		_, issues, verr := storage.VerifyReader(r, storage.Version)
		if verr != nil {
			return verr
		}
		if len(issues) != 0 {
			t.Fatalf("VerifyReader issues: %+v", issues)
		}
		return nil
	}); err != nil {
		t.Fatalf("VerifyReader view: %v", err)
	}
}

// TestSyncCoverageOutOfOrderAndAllowBackfill verifies out-of-order LastSyncedAt
// rejection unless allowBackfill=true, which merges historical CoveredWindows
// without regressing Status or LastSyncedAt, plus adjacent & leap-year coalescing.
func TestSyncCoverageOutOfOrderAndAllowBackfill(t *testing.T) {
	ctx := context.Background()
	h, _ := openDataSourceTestHousehold(t, "memory")
	fix := seedDataSourceTestHousehold(t, h)
	target := SourceTargetRef("bank:" + fix.depositBankDest)

	mustSaveSyncTestSource(t, h, DataSource{
		ID:               "ofx-bank",
		Name:             "Bank OFX",
		Kind:             DataSourceKindStatementFile,
		SupportedDomains: []DataSourceDomain{DataSourceDomainTransactions},
		ValuationPolicy:  ValuationPolicyObserved,
		Bindings: []AccountSourceBinding{{
			TargetRef:         target,
			ExternalAccountID: "ofx-chk-1",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
		}},
	})

	// Initial sync on 2026-06-15 covering [2026-05-01, 2026-06-15] with status no_activity.
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "ofx-bank",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      target,
		Status:         SyncCoverageStatusNoActivity,
		CoveredFrom:    "2026-05-01",
		CoveredThrough: "2026-06-15",
		LastSyncedAt:   "2026-06-15T12:00:00Z",
		NewRecordCount: 0,
	}); err != nil {
		t.Fatalf("initial RecordSyncCoverage: %v", err)
	}

	// Out-of-order LastSyncedAt WITHOUT allowBackfill must fail closed at /lastSyncedAt.
	_, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "ofx-bank",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      target,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-03-01",
		CoveredThrough: "2026-04-30",
		LastSyncedAt:   "2026-05-01T00:00:00Z",
		NewRecordCount: 25,
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("out-of-order without allowBackfill err = %v, want ErrInvalidInput", err)
	}
	if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/lastSyncedAt" {
		t.Fatalf("out-of-order pointer = (%q, %v), want /lastSyncedAt", ptr, ok)
	}

	// allowBackfill=true with partial_failure must fail closed at /allowBackfill.
	_, err = h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:      "ofx-bank",
		Domain:        DataSourceDomainTransactions,
		TargetRef:     target,
		Status:        SyncCoverageStatusPartialFailure,
		LastSyncedAt:  "2026-05-01T00:00:00Z",
		ErrorCode:     "err",
		AllowBackfill: true,
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("allowBackfill with partial_failure err = %v, want ErrInvalidInput", err)
	}
	if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/allowBackfill" {
		t.Fatalf("allowBackfill pointer = (%q, %v), want /allowBackfill", ptr, ok)
	}

	// Out-of-order allowBackfill=true merges adjacent [2026-03-01, 2026-04-30] WITHOUT regressing Status (no_activity) or LastSyncedAt (2026-06-15T12:00:00Z).
	backfilled, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "ofx-bank",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      target,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-03-01",
		CoveredThrough: "2026-04-30",
		LastSyncedAt:   "2026-05-01T00:00:00Z",
		NewRecordCount: 25,
		AllowBackfill:  true,
	})
	if err != nil {
		t.Fatalf("RecordSyncCoverage(allowBackfill): %v", err)
	}
	if backfilled.Payload.Status != SyncCoverageStatusNoActivity {
		t.Fatalf("allowBackfill regressed status to %q, want no_activity", backfilled.Payload.Status)
	}
	if backfilled.Payload.LastSyncedAt != "2026-06-15T12:00:00Z" || backfilled.Payload.LastSuccessfulSyncAt != "2026-06-15T12:00:00Z" {
		t.Fatalf("allowBackfill regressed timestamps: lastSyncedAt=%q lastSuccess=%q", backfilled.Payload.LastSyncedAt, backfilled.Payload.LastSuccessfulSyncAt)
	}
	if backfilled.Payload.NewRecordCount != 0 {
		t.Fatalf("allowBackfill broke no_activity newRecordCount=0 invariant: got %d", backfilled.Payload.NewRecordCount)
	}
	wantMerged := []DateRange{{From: "2026-03-01", Through: "2026-06-15"}}
	if !slices.Equal(backfilled.Payload.CoveredWindows, wantMerged) {
		t.Fatalf("allowBackfill adjacent coalesce = %+v, want %+v", backfilled.Payload.CoveredWindows, wantMerged)
	}

	// Non-leap year adjacency: [2026-01-01, 2026-02-28] + [2026-03-01, 2026-06-15] -> coalesces cleanly with zero gaps.
	nonLeap, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "ofx-bank",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      target,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-01-01",
		CoveredThrough: "2026-02-28",
		LastSyncedAt:   "2026-03-01T00:00:00Z",
		NewRecordCount: 10,
		AllowBackfill:  true,
	})
	if err != nil {
		t.Fatalf("non-leap backfill: %v", err)
	}
	if !slices.Equal(nonLeap.Payload.CoveredWindows, []DateRange{{From: "2026-01-01", Through: "2026-06-15"}}) || len(nonLeap.Payload.Gaps) != 0 {
		t.Fatalf("non-leap adjacent coalesce failed: windows=%+v gaps=%+v", nonLeap.Payload.CoveredWindows, nonLeap.Payload.Gaps)
	}

	// Leap-year gap detection: 2024-02-01..2024-02-28 and 2024-03-01..2024-03-31 must expose exact 2024-02-29 gap.
	hLeap, _ := openDataSourceTestHousehold(t, "memory")
	fixLeap := seedDataSourceTestHousehold(t, hLeap)
	leapTarget := SourceTargetRef("bank:" + fixLeap.depositBankDest)
	mustSaveSyncTestSource(t, hLeap, DataSource{
		ID:               "leap-src",
		Name:             "Leap Source",
		Kind:             DataSourceKindStatementFile,
		SupportedDomains: []DataSourceDomain{DataSourceDomainTransactions},
		ValuationPolicy:  ValuationPolicyObserved,
		Bindings: []AccountSourceBinding{{
			TargetRef:         leapTarget,
			ExternalAccountID: "leap-1",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
		}},
	})
	if _, err := hLeap.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "leap-src",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      leapTarget,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2024-02-01",
		CoveredThrough: "2024-02-28",
		LastSyncedAt:   "2024-02-28T23:00:00Z",
		NewRecordCount: 5,
	}); err != nil {
		t.Fatalf("leap feb1..28: %v", err)
	}
	leapEnv, err := hLeap.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "leap-src",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      leapTarget,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2024-03-01",
		CoveredThrough: "2024-03-31",
		LastSyncedAt:   "2024-04-01T00:00:00Z",
		NewRecordCount: 7,
	})
	if err != nil {
		t.Fatalf("leap mar1..31: %v", err)
	}
	wantLeapGap := []CoverageGap{{From: "2024-02-29", Through: "2024-02-29", Reason: CoverageGapReasonMissingWindow}}
	if !slices.Equal(leapEnv.Payload.Gaps, wantLeapGap) {
		t.Fatalf("leap year gap = %+v, want %+v", leapEnv.Payload.Gaps, wantLeapGap)
	}

	// Out-of-order backfill while existing status is partial_failure preserves partial_failure + errorCode.
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:            "ofx-bank",
		Domain:              DataSourceDomainTransactions,
		TargetRef:           target,
		Status:              SyncCoverageStatusPartialFailure,
		FailedWindowFrom:    "2026-06-16",
		FailedWindowThrough: "2026-06-30",
		LastSyncedAt:        "2026-07-01T00:00:00Z",
		ErrorCode:           "http_503",
		ResumeCursor:        "cur-jun",
	}); err != nil {
		t.Fatalf("partial_failure before out-of-order backfill: %v", err)
	}
	backfillDuringFailure, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "ofx-bank",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      target,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2025-12-01",
		CoveredThrough: "2025-12-31",
		LastSyncedAt:   "2026-01-02T00:00:00Z",
		NewRecordCount: 8,
		AllowBackfill:  true,
	})
	if err != nil {
		t.Fatalf("out-of-order backfill during partial_failure: %v", err)
	}
	if backfillDuringFailure.Payload.Status != SyncCoverageStatusPartialFailure || backfillDuringFailure.Payload.ErrorCode != "http_503" || backfillDuringFailure.Payload.ResumeCursor != "cur-jun" {
		t.Fatalf("backfill during partial_failure regressed status/error: %+v", backfillDuringFailure.Payload)
	}
	if backfillDuringFailure.Payload.CoveredFrom != "2025-12-01" || backfillDuringFailure.Payload.CoveredThrough != "2026-06-15" {
		t.Fatalf("backfill during partial_failure did not extend historical window: %s..%s", backfillDuringFailure.Payload.CoveredFrom, backfillDuringFailure.Payload.CoveredThrough)
	}
}

// TestAssessSourceCoverage_All8StatesPausedAndDomainDefaults exercises all 6
// stored SyncCoverageStatus values, all 8 evaluated EffectiveCoverageStatus
// values, paused source overlay, domain default maxStaleDays (7/31/35) with
// source/domain/binding overrides (including 0), and non-windowed anchor dates.
func TestAssessSourceCoverage_All8StatesPausedAndDomainDefaults(t *testing.T) {
	ctx := context.Background()
	h, _ := openDataSourceTestHousehold(t, "memory")
	fix := seedDataSourceTestHousehold(t, h)

	bankRef := SourceTargetRef("bank:" + fix.depositBankDest)
	cardRef := SourceTargetRef("card:" + fix.cardID)
	acctRef := SourceTargetRef("account:" + fix.accountID)
	loanRef := SourceTargetRef("loan:" + fix.loanID)
	entityRef := SourceTargetRef("entity:" + fix.entityID)

	// Source 1: active multi-domain source covering bank (balances, transactions),
	// card (statements), account (holdings, tax_lots), loan (liabilities), entity (payroll), and global prices.
	mustSaveSyncTestSource(t, h, DataSource{
		ID:   "main-feed",
		Name: "Main Multi-Domain Feed",
		Kind: DataSourceKindAggregator,
		SupportedDomains: []DataSourceDomain{
			DataSourceDomainBalances,
			DataSourceDomainTransactions,
			DataSourceDomainHoldings,
			DataSourceDomainTaxLots,
			DataSourceDomainStatements,
			DataSourceDomainLiabilities,
			DataSourceDomainPayroll,
			DataSourceDomainPrices,
		},
		ValuationPolicy: ValuationPolicyObserved,
		DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
			DataSourceDomainPrices: {GlobalAuthorityRank: syncCovIntPtr(10)},
		},
		Bindings: []AccountSourceBinding{
			{
				TargetRef:         bankRef,
				ExternalAccountID: "ext-bank",
				BankAccountKind:   BankAccountKindDeposit,
				SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainTransactions},
				DomainAuthority: map[DataSourceDomain]int{
					DataSourceDomainBalances:     10,
					DataSourceDomainTransactions: 10,
				},
			},
			{
				TargetRef:         cardRef,
				ExternalAccountID: "ext-card",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainStatements},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainStatements: 10},
			},
			{
				TargetRef:         acctRef,
				ExternalAccountID: "ext-acct",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainHoldings, DataSourceDomainTaxLots},
				DomainAuthority: map[DataSourceDomain]int{
					DataSourceDomainHoldings: 10,
					DataSourceDomainTaxLots:  10,
				},
			},
			{
				TargetRef:         loanRef,
				ExternalAccountID: "ext-loan",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainLiabilities},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainLiabilities: 10},
			},
			{
				TargetRef:         entityRef,
				ExternalAccountID: "ext-emp",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainPayroll},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainPayroll: 10},
			},
		},
	})

	// Source 2: paused source bound to bankRef (balances) with fresh complete sync.
	mustSaveSyncTestSource(t, h, DataSource{
		ID:               "paused-feed",
		Name:             "Paused Backup Feed",
		Kind:             DataSourceKindCustom,
		SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
		ValuationPolicy:  ValuationPolicyEstimated,
		Paused:           true,
		Bindings: []AccountSourceBinding{{
			TargetRef:         bankRef,
			ExternalAccountID: "ext-paused-bank",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 50},
		}},
	})

	// Populate each of the 6 stored statuses:
	// 1) complete (bank balances)
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "main-feed",
		Domain:         DataSourceDomainBalances,
		TargetRef:      bankRef,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-06-01",
		CoveredThrough: "2026-06-23", // 7 days before 2026-06-30 == default 7 -> fresh!
		LastSyncedAt:   "2026-06-23T18:00:00Z",
		NewRecordCount: 1,
	}); err != nil {
		t.Fatalf("record bank balances complete: %v", err)
	}
	// 2) no_activity (global prices, non-windowed -> anchor from UTCDate(lastSuccessfulSyncAt))
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "main-feed",
		Domain:         DataSourceDomainPrices,
		Status:         SyncCoverageStatusNoActivity,
		LastSyncedAt:   "2026-06-24T01:00:00Z", // 6 days before 2026-06-30 <= default 7 -> fresh!
		NewRecordCount: 0,
	}); err != nil {
		t.Fatalf("record prices no_activity: %v", err)
	}
	// 3) partial_failure (account holdings)
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:            "main-feed",
		Domain:              DataSourceDomainHoldings,
		TargetRef:           acctRef,
		Status:              SyncCoverageStatusPartialFailure,
		FailedWindowFrom:    "2026-06-01",
		FailedWindowThrough: "2026-06-30",
		LastSyncedAt:        "2026-06-30T09:00:00Z",
		ErrorCode:           "rate_limited",
		ResumeCursor:        "cur-hold-2",
	}); err != nil {
		t.Fatalf("record holdings partial_failure: %v", err)
	}
	// 4) unavailable (loan liabilities)
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:     "main-feed",
		Domain:       DataSourceDomainLiabilities,
		TargetRef:    loanRef,
		Status:       SyncCoverageStatusUnavailable,
		LastSyncedAt: "2026-06-30T09:00:00Z",
		ErrorCode:    "institution_maintenance",
		ErrorMessage: "lender portal down for maintenance",
	}); err != nil {
		t.Fatalf("record liabilities unavailable: %v", err)
	}
	// 5) stored stale (card statements)
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "main-feed",
		Domain:         DataSourceDomainStatements,
		TargetRef:      cardRef,
		Status:         SyncCoverageStatusStale,
		LastSyncedAt:   "2026-06-30T09:00:00Z",
		NewRecordCount: 0,
	}); err != nil {
		t.Fatalf("record statements stale: %v", err)
	}
	// 6) stored unsupported (bank tax_lots, even though main-feed does not declare tax_lots on bankRef!)
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "main-feed",
		Domain:         DataSourceDomainTaxLots,
		TargetRef:      bankRef,
		Status:         SyncCoverageStatusUnsupported,
		LastSyncedAt:   "2026-06-30T09:00:00Z",
		NewRecordCount: 0,
	}); err != nil {
		t.Fatalf("record bank tax_lots unsupported: %v", err)
	}
	// 7) incomplete_history (bank transactions: disjoint windows)
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "main-feed",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      bankRef,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-05-01",
		CoveredThrough: "2026-05-15",
		LastSyncedAt:   "2026-05-16T00:00:00Z",
		NewRecordCount: 4,
	}); err != nil {
		t.Fatalf("record tx win 1: %v", err)
	}
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "main-feed",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      bankRef,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-06-01",
		CoveredThrough: "2026-06-30",
		LastSyncedAt:   "2026-06-30T09:00:00Z",
		NewRecordCount: 6,
	}); err != nil {
		t.Fatalf("record tx win 2: %v", err)
	}
	// 8) never_synced: account tax_lots & entity payroll have ZERO SyncCoverage rows!
	// Also record complete on paused-feed to verify paused overlay forces ready=false while showing underlying complete.
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "paused-feed",
		Domain:         DataSourceDomainBalances,
		TargetRef:      bankRef,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-06-01",
		CoveredThrough: "2026-06-30",
		LastSyncedAt:   "2026-06-30T09:00:00Z",
		NewRecordCount: 1,
	}); err != nil {
		t.Fatalf("record paused-feed complete: %v", err)
	}

	res, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-30",
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage: %v", err)
	}
	if res.Ready {
		t.Fatalf("expected overall Ready=false with degraded domains")
	}

	// Verify all 8 EffectiveCoverageStatus values and domain default maxStaleDays!
	checks := []struct {
		sourceID     string
		domain       DataSourceDomain
		targetRef    SourceTargetRef
		wantStatus   EffectiveCoverageStatus
		wantFresh    bool
		wantReady    bool
		wantPaused   bool
		wantAttent   bool
		wantMaxStale int
	}{
		{"main-feed", DataSourceDomainBalances, bankRef, EffectiveCoverageComplete, true, true, false, false, 7},
		{"main-feed", DataSourceDomainPrices, "", EffectiveCoverageNoActivity, true, true, false, false, 7},
		{"main-feed", DataSourceDomainTransactions, bankRef, EffectiveCoverageIncompleteHistory, true, false, false, true, 7},
		{"main-feed", DataSourceDomainHoldings, acctRef, EffectiveCoveragePartialFailure, false, false, false, true, 31},
		{"main-feed", DataSourceDomainStatements, cardRef, EffectiveCoverageStale, false, false, false, true, 35},
		{"main-feed", DataSourceDomainLiabilities, loanRef, EffectiveCoverageUnavailable, false, false, false, true, 35},
		{"main-feed", DataSourceDomainTaxLots, acctRef, EffectiveCoverageNeverSynced, false, false, false, true, 31},
		{"main-feed", DataSourceDomainPayroll, entityRef, EffectiveCoverageNeverSynced, false, false, false, true, 35},
		{"main-feed", DataSourceDomainTaxLots, bankRef, EffectiveCoverageUnsupported, false, false, false, false, 31},
		{"paused-feed", DataSourceDomainBalances, bankRef, EffectiveCoverageComplete, true, false, true, false, 7},
	}

	seenStatuses := make(map[EffectiveCoverageStatus]bool)
	for _, tc := range checks {
		sc := findSourceCoverage(t, res, tc.sourceID, tc.domain, tc.targetRef)
		seenStatuses[sc.EffectiveStatus] = true
		if sc.EffectiveStatus != tc.wantStatus || sc.Fresh != tc.wantFresh || sc.Ready != tc.wantReady ||
			sc.Paused != tc.wantPaused || sc.RequiresAttention != tc.wantAttent || sc.MaxStaleDays != tc.wantMaxStale {
			t.Errorf("(%s, %s, %s) got status=%s fresh=%v ready=%v paused=%v attn=%v maxStale=%d; want status=%s fresh=%v ready=%v paused=%v attn=%v maxStale=%d",
				tc.sourceID, tc.domain, tc.targetRef,
				sc.EffectiveStatus, sc.Fresh, sc.Ready, sc.Paused, sc.RequiresAttention, sc.MaxStaleDays,
				tc.wantStatus, tc.wantFresh, tc.wantReady, tc.wantPaused, tc.wantAttent, tc.wantMaxStale)
		}
	}
	if len(seenStatuses) != 8 {
		t.Fatalf("expected all 8 EffectiveCoverageStatus values covered, got %d: %+v", len(seenStatuses), seenStatuses)
	}

	// Explicit query for an undeclared domain on a bound target without stored record also yields unsupported.
	unsupQuery, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-30",
		TargetRefs:            []SourceTargetRef{bankRef},
		Domains:               []DataSourceDomain{DataSourceDomainPayroll},
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(explicit unsupported query): %v", err)
	}
	if unsupQuery.Ready {
		t.Fatalf("explicit unsupported query Ready = true, want false")
	}
	scUnsup := findSourceCoverage(t, unsupQuery, "main-feed", DataSourceDomainPayroll, bankRef)
	if scUnsup.EffectiveStatus != EffectiveCoverageUnsupported || scUnsup.Ready || scUnsup.Fresh {
		t.Fatalf("explicit unsupported query result unexpected: %+v", scUnsup)
	}

	// Verify paused-only filter makes overall Ready=false and emits source_paused warning.
	pausedOnly, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-30",
		SourceIDs:             []string{"paused-feed"},
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(paused-only): %v", err)
	}
	if pausedOnly.Ready {
		t.Fatalf("paused-only Ready = true, want false")
	}
	tsPaused := findTargetSummary(t, pausedOnly, bankRef, DataSourceDomainBalances)
	if tsPaused.Ready || !slices.Contains(tsPaused.Warnings, "source_paused:paused-feed") {
		t.Fatalf("paused-only target summary unexpected: %+v", tsPaused)
	}
}

// TestAssessSourceCoverage_MultiSourceRollupAndPendingSummary verifies
// deterministic multi-source TargetCoverageSummary selection (highest-authority
// ready source, degradedSources, higher_authority_source_stale warning) and
// pending SourceRecord counts/exact-cent net amounts from v1/sourcerecord.
func TestAssessSourceCoverage_MultiSourceRollupAndPendingSummary(t *testing.T) {
	ctx := context.Background()
	h, _ := openDataSourceTestHousehold(t, "memory")
	fix := seedDataSourceTestHousehold(t, h)
	bankRef := SourceTargetRef("bank:" + fix.depositBankDest)

	// Two sources bound to the SAME canonical bank:checking-1 target:
	// primary-ofx (rank 10, maxStaleDays=5) and secondary-agg (rank 20, maxStaleDays=7).
	mustSaveSyncTestSource(t, h, DataSource{
		ID:               "primary-ofx",
		Name:             "Primary OFX",
		Kind:             DataSourceKindStatementFile,
		SupportedDomains: []DataSourceDomain{DataSourceDomainTransactions},
		ValuationPolicy:  ValuationPolicyObserved,
		Bindings: []AccountSourceBinding{{
			TargetRef:         bankRef,
			ExternalAccountID: "ofx-checking-1",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
			MaxStaleDays:      syncCovIntPtr(5),
		}},
	})
	mustSaveSyncTestSource(t, h, DataSource{
		ID:               "secondary-agg",
		Name:             "Secondary Aggregator",
		Kind:             DataSourceKindAggregator,
		SupportedDomains: []DataSourceDomain{DataSourceDomainTransactions},
		ValuationPolicy:  ValuationPolicyObserved,
		Bindings: []AccountSourceBinding{{
			TargetRef:         bankRef,
			ExternalAccountID: "agg-checking-1",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 20},
			MaxStaleDays:      syncCovIntPtr(7),
		}},
	})

	// Ingest 2 pending bank transactions via real IngestNormalizedBatch (-$50.00 and -$250.00 = -$300.00).
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:   "secondary-agg",
		ImportedAt: "2026-06-10T12:00:00Z",
		BankTransactions: []NormalizedBankTransaction{
			{
				ExternalRecordID: "ext-pend-1",
				TargetRef:        bankRef,
				Status:           SourceRecordStatePending,
				EffectiveDate:    "2026-06-10",
				Amount:           USDFromCents(-5000),
				Payee:            "BISTRO ALPHA",
				ObservedAt:       "2026-06-10T11:00:00Z",
			},
			{
				ExternalRecordID: "ext-pend-2",
				TargetRef:        bankRef,
				Status:           SourceRecordStatePending,
				EffectiveDate:    "2026-06-10",
				Amount:           USDFromCents(-25000),
				Payee:            "GRAND HOTEL HOLD",
				ObservedAt:       "2026-06-10T11:05:00Z",
			},
		},
	}); err != nil {
		t.Fatalf("IngestNormalizedBatch(pending): %v", err)
	}

	// Scenario A: primary is complete & fresh, secondary is unavailable.
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "primary-ofx",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      bankRef,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-06-01",
		CoveredThrough: "2026-06-10",
		LastSyncedAt:   "2026-06-10T12:00:00Z",
		NewRecordCount: 3,
	}); err != nil {
		t.Fatalf("record primary complete: %v", err)
	}
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:     "secondary-agg",
		Domain:       DataSourceDomainTransactions,
		TargetRef:    bankRef,
		Status:       SyncCoverageStatusUnavailable,
		LastSyncedAt: "2026-06-10T12:05:00Z",
		ErrorCode:    "bridge_down",
	}); err != nil {
		t.Fatalf("record secondary unavailable: %v", err)
	}

	resA, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-12",
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(Scenario A): %v", err)
	}
	if !resA.Ready {
		t.Fatalf("Scenario A overall Ready = false, want true")
	}
	tsA := findTargetSummary(t, resA, bankRef, DataSourceDomainTransactions)
	if !tsA.Ready || !tsA.Fresh || tsA.SatisfiedBySourceID != "primary-ofx" ||
		tsA.AuthoritativeSourceID != "primary-ofx" || !tsA.AuthoritativeSourceFresh {
		t.Fatalf("Scenario A target summary unexpected: %+v", tsA)
	}
	if !slices.Equal(tsA.DegradedSources, []string{"secondary-agg"}) {
		t.Fatalf("Scenario A degradedSources = %+v, want [secondary-agg]", tsA.DegradedSources)
	}
	if tsA.PendingCount != 2 || tsA.PendingNetAmount == nil || tsA.PendingNetAmount.Cents() != -30000 {
		t.Fatalf("Scenario A pending summary = (count=%d, net=%v), want (2, -$300.00)", tsA.PendingCount, tsA.PendingNetAmount)
	}

	// Scenario B: secondary recovers & is fresh through 2026-06-20; primary (through 2026-06-10, maxStale=5) is now STALE as of 2026-06-20!
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "secondary-agg",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      bankRef,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-06-01",
		CoveredThrough: "2026-06-20",
		LastSyncedAt:   "2026-06-20T12:00:00Z",
		NewRecordCount: 2,
	}); err != nil {
		t.Fatalf("record secondary complete: %v", err)
	}

	resB, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-20",
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(Scenario B): %v", err)
	}
	if !resB.Ready {
		t.Fatalf("Scenario B overall Ready = false, want true (satisfied by secondary-agg)")
	}
	tsB := findTargetSummary(t, resB, bankRef, DataSourceDomainTransactions)
	if !tsB.Ready || !tsB.Fresh || tsB.SatisfiedBySourceID != "secondary-agg" ||
		tsB.AuthoritativeSourceID != "primary-ofx" || tsB.AuthoritativeSourceFresh {
		t.Fatalf("Scenario B target summary unexpected: %+v", tsB)
	}
	if !slices.Equal(tsB.DegradedSources, []string{"primary-ofx"}) {
		t.Fatalf("Scenario B degradedSources = %+v, want [primary-ofx]", tsB.DegradedSources)
	}
	if !slices.Equal(tsB.Warnings, []string{"higher_authority_source_stale:primary-ofx"}) {
		t.Fatalf("Scenario B warnings = %+v, want [higher_authority_source_stale:primary-ofx]", tsB.Warnings)
	}
	if !slices.Contains(resB.Warnings, "higher_authority_source_stale:primary-ofx") {
		t.Fatalf("Scenario B top-level warnings = %+v, expected higher_authority_source_stale:primary-ofx", resB.Warnings)
	}

	// Promote ext-pend-1 and expire ext-pend-2 -> pendingCount drops to 0 and pendingNetAmount == $0.00!
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:   "secondary-agg",
		ImportedAt: "2026-06-20T13:00:00Z",
		BankTransactions: []NormalizedBankTransaction{
			{
				ExternalRecordID:          "ext-post-1",
				ReplacesPendingExternalID: "ext-pend-1",
				TargetRef:                 bankRef,
				Status:                    SourceRecordStatePosted,
				EffectiveDate:             "2026-06-12",
				Amount:                    USDFromCents(-6125),
				Payee:                     "BISTRO ALPHA",
				ObservedAt:                "2026-06-12T10:00:00Z",
			},
			{
				ExternalRecordID: "ext-pend-2",
				TargetRef:        bankRef,
				Status:           SourceRecordStateExpired,
				EffectiveDate:    "2026-06-12",
				Amount:           USDFromCents(-25000),
				Payee:            "GRAND HOTEL HOLD",
				ObservedAt:       "2026-06-12T10:00:00Z",
			},
		},
	}); err != nil {
		t.Fatalf("IngestNormalizedBatch(promote+expire): %v", err)
	}

	resC, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-20",
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(Scenario C): %v", err)
	}
	tsC := findTargetSummary(t, resC, bankRef, DataSourceDomainTransactions)
	if tsC.PendingCount != 0 || tsC.PendingNetAmount == nil || tsC.PendingNetAmount.Cents() != 0 {
		t.Fatalf("Scenario C pending summary = (count=%d, net=%v), want (0, $0.00)", tsC.PendingCount, tsC.PendingNetAmount)
	}
}

// TestAssessSourceCoverage_UnboundTargetsAll8Kinds verifies read-only detection
// of unbound active canonical targets across all 8 SourceTargetKind domains
// without fabricating bindings, excluding archived records and bound targets.
func TestAssessSourceCoverage_UnboundTargetsAll8Kinds(t *testing.T) {
	ctx := context.Background()
	h, _ := openDataSourceTestHousehold(t, "memory")
	fix := seedDataSourceTestHousehold(t, h)

	// Bind ONLY bank:checking-1; leave all other 7 kinds + bank:amex-register + account:A%3AB%201 unbound.
	boundBank := SourceTargetRef("bank:" + fix.depositBankDest)
	mustSaveSyncTestSource(t, h, DataSource{
		ID:               "only-checking",
		Name:             "Checking Feed",
		Kind:             DataSourceKindAggregator,
		SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
		ValuationPolicy:  ValuationPolicyObserved,
		Bindings: []AccountSourceBinding{{
			TargetRef:         boundBank,
			ExternalAccountID: "chk-1",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
		}},
	})
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "only-checking",
		Domain:         DataSourceDomainBalances,
		TargetRef:      boundBank,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-06-01",
		CoveredThrough: "2026-06-30",
		LastSyncedAt:   "2026-06-30T10:00:00Z",
		NewRecordCount: 1,
	}); err != nil {
		t.Fatalf("record checking complete: %v", err)
	}

	res, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf: "2026-06-30",
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(unbound): %v", err)
	}
	if !res.Ready {
		t.Fatalf("expected Ready=true when bound targets are ready even with read-only unboundTargets")
	}

	encodedAcctRef, err := FormatSourceTargetRef(SourceTargetAccount, fix.encodedAccountID)
	if err != nil {
		t.Fatalf("FormatSourceTargetRef: %v", err)
	}
	wantPresent := []SourceTargetRef{
		SourceTargetRef("account:" + fix.accountID),
		encodedAcctRef,
		SourceTargetRef("bank:" + fix.cardBankDest),
		SourceTargetRef("card:" + fix.cardID),
		SourceTargetRef("entity:" + fix.entityID),
		SourceTargetRef("grant:" + fix.grantID),
		SourceTargetRef("loan:" + fix.loanID),
		SourceTargetRef("other:" + fix.otherAssetID),
		SourceTargetRef("property:" + fix.propertyID),
	}
	gotSet := make(map[SourceTargetRef]string, len(res.UnboundTargets))
	for _, u := range res.UnboundTargets {
		gotSet[u.TargetRef] = u.Name
	}
	for _, want := range wantPresent {
		if _, ok := gotSet[want]; !ok {
			t.Errorf("expected unbound target %q in %+v", want, res.UnboundTargets)
		}
	}
	// Bound target and archived targets must NOT appear in unboundTargets.
	mustBeAbsent := []SourceTargetRef{
		boundBank,
		SourceTargetRef("account:" + fix.archivedAccountID),
		SourceTargetRef("loan:" + fix.archivedLoanID),
		SourceTargetRef("property:" + fix.archivedPropID),
		SourceTargetRef("other:" + fix.archivedOtherID),
		SourceTargetRef("grant:" + fix.archivedGrantID),
		SourceTargetRef("entity:" + fix.archivedEntityID),
	}
	for _, absent := range mustBeAbsent {
		if _, ok := gotSet[absent]; ok {
			t.Errorf("bound or archived target %q must not appear in unboundTargets", absent)
		}
	}

	// Verify includeUnboundTargets=false omits unboundTargets.
	resNoUnbound, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-30",
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(includeUnboundTargets=false): %v", err)
	}
	if len(resNoUnbound.UnboundTargets) != 0 {
		t.Fatalf("expected empty unboundTargets when includeUnboundTargets=false, got %+v", resNoUnbound.UnboundTargets)
	}

	// Confirm AssessSourceCoverage fabricated zero bindings on the stored DataSource.
	dsAfter, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: "only-checking"})
	if err != nil {
		t.Fatalf("GetDataSource: %v", err)
	}
	if len(dsAfter.Payload.Bindings) != 1 || dsAfter.Payload.Bindings[0].TargetRef != boundBank {
		t.Fatalf("AssessSourceCoverage mutated DataSource bindings: %+v", dsAfter.Payload.Bindings)
	}
}

// TestSyncCoverageValidationSecretsAndTxRollback verifies active DataSource/
// domain/binding/C1/C2 validation, credential scanning without secret echo,
// and atomic rollback of recordSyncCoverageTx inside a failed parent tx.
func TestSyncCoverageValidationSecretsAndTxRollback(t *testing.T) {
	ctx := context.Background()
	h, st := openDataSourceTestHousehold(t, "memory")
	fix := seedDataSourceTestHousehold(t, h)
	bankRef := SourceTargetRef("bank:" + fix.depositBankDest)
	acctRef := SourceTargetRef("account:" + fix.accountID)

	src := mustSaveSyncTestSource(t, h, DataSource{
		ID:               "sec-src",
		Name:             "Secure Source",
		Kind:             DataSourceKindAggregator,
		SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
		ValuationPolicy:  ValuationPolicyObserved,
		Bindings: []AccountSourceBinding{{
			TargetRef:         bankRef,
			ExternalAccountID: "ext-sec-1",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
		}},
	})

	// 1. Nonexistent DataSource fails closed with ErrNotFound.
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:     "no-such-source",
		Domain:       DataSourceDomainBalances,
		TargetRef:    bankRef,
		Status:       SyncCoverageStatusComplete,
		LastSyncedAt: "2026-06-10T10:00:00Z",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nonexistent source err = %v, want ErrNotFound", err)
	}

	// 2. Undeclared domain fails closed (unless status == unsupported).
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:     "sec-src",
		Domain:       DataSourceDomainTransactions,
		TargetRef:    bankRef,
		Status:       SyncCoverageStatusComplete,
		LastSyncedAt: "2026-06-10T10:00:00Z",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("undeclared domain err = %v, want ErrInvalidInput", err)
	}

	// 3. Unbound target fails closed (unless status == unsupported).
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:     "sec-src",
		Domain:       DataSourceDomainBalances,
		TargetRef:    acctRef,
		Status:       SyncCoverageStatusComplete,
		LastSyncedAt: "2026-06-10T10:00:00Z",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unbound target err = %v, want ErrInvalidInput", err)
	}

	// 4. Archived C2 SourceDocID fails closed.
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:     "sec-src",
		Domain:       DataSourceDomainBalances,
		TargetRef:    bankRef,
		Status:       SyncCoverageStatusComplete,
		LastSyncedAt: "2026-06-10T10:00:00Z",
		SourceDocID:  fix.archivedDocID,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("archived sourceDocId err = %v, want ErrInvalidInput", err)
	}

	// 5. Credential / secret rejection on errorMessage and resumeCursor without echoing secret!
	secretURL := "https://alice:supersecret99@bridge.example/api"
	_, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:     "sec-src",
		Domain:       DataSourceDomainBalances,
		TargetRef:    bankRef,
		Status:       SyncCoverageStatusUnavailable,
		LastSyncedAt: "2026-06-10T10:00:00Z",
		ErrorCode:    "auth_failed",
		ErrorMessage: "failed connecting to " + secretURL,
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("secret in errorMessage err = %v, want ErrInvalidInput", err)
	}
	if strings.Contains(err.Error(), "supersecret99") {
		t.Fatalf("secret leaked in error message: %v", err)
	}

	bearerSecret := "Bearer sk_live_0123456789abcdef0123456789"
	_, err = h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:     "sec-src",
		Domain:       DataSourceDomainBalances,
		TargetRef:    bankRef,
		Status:       SyncCoverageStatusPartialFailure,
		LastSyncedAt: "2026-06-10T10:00:00Z",
		ErrorCode:    "partial",
		ResumeCursor: bearerSecret,
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("secret in resumeCursor err = %v, want ErrInvalidInput", err)
	}
	if strings.Contains(err.Error(), "sk_live_0123456789") {
		t.Fatalf("secret leaked in resumeCursor error: %v", err)
	}

	// 6. Transactional helper recordSyncCoverageTx rolls back atomically when enclosing Update fails.
	rollbackSentinel := errors.New("parent batch conflict rollback")
	txErr := st.Update(ctx, func(w household.Writer) error {
		if _, err := recordSyncCoverageTx(ctx, w, RecordSyncCoverageRequest{
			SourceID:       "sec-src",
			Domain:         DataSourceDomainBalances,
			TargetRef:      bankRef,
			Status:         SyncCoverageStatusComplete,
			CoveredFrom:    "2026-06-01",
			CoveredThrough: "2026-06-10",
			LastSyncedAt:   "2026-06-10T10:00:00Z",
			NewRecordCount: 2,
		}); err != nil {
			t.Fatalf("recordSyncCoverageTx inside Update: %v", err)
		}
		return rollbackSentinel
	})
	if !errors.Is(txErr, rollbackSentinel) {
		t.Fatalf("expected rollbackSentinel, got %v", txErr)
	}
	// Coverage must remain never_synced after rollback!
	resAfterRollback, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-10",
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage after rollback: %v", err)
	}
	scAfterRollback := findSourceCoverage(t, resAfterRollback, "sec-src", DataSourceDomainBalances, bankRef)
	if scAfterRollback.EffectiveStatus != EffectiveCoverageNeverSynced {
		t.Fatalf("expected never_synced after rolled-back tx, got %+v", scAfterRollback)
	}

	// 7. Archived DataSource fails closed with ErrNotFound.
	if _, err := h.ArchiveDataSource(ctx, ArchiveDataSourceRequest{
		ID:               "sec-src",
		EffectiveAt:      "2026-06-11",
		ExpectedRevision: src.Revision,
	}); err != nil {
		t.Fatalf("ArchiveDataSource: %v", err)
	}
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:     "sec-src",
		Domain:       DataSourceDomainBalances,
		TargetRef:    bankRef,
		Status:       SyncCoverageStatusComplete,
		LastSyncedAt: "2026-06-11T10:00:00Z",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("archived source RecordSyncCoverage err = %v, want ErrNotFound", err)
	}
}

// TestSyncCoverageRaceSafety exercises concurrent RecordSyncCoverage and
// AssessSourceCoverage calls under go test -race across distinct sources.
func TestSyncCoverageRaceSafety(t *testing.T) {
	ctx := context.Background()
	h, _ := openDataSourceTestHousehold(t, "memory")
	fix := seedDataSourceTestHousehold(t, h)
	bankRef := SourceTargetRef("bank:" + fix.depositBankDest)

	const workers = 6
	for i := 0; i < workers; i++ {
		id := fmt.Sprintf("race-src-%d", i)
		mustSaveSyncTestSource(t, h, DataSource{
			ID:               id,
			Name:             fmt.Sprintf("Race Source %d", i),
			Kind:             DataSourceKindAggregator,
			SupportedDomains: []DataSourceDomain{DataSourceDomainBalances},
			ValuationPolicy:  ValuationPolicyObserved,
			Bindings: []AccountSourceBinding{{
				TargetRef:         bankRef,
				ExternalAccountID: fmt.Sprintf("ext-race-%d", i),
				BankAccountKind:   BankAccountKindDeposit,
				SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10 + i},
			}},
		})
	}

	var wg sync.WaitGroup
	errCh := make(chan error, workers*3)
	for i := 0; i < workers; i++ {
		i := i
		id := fmt.Sprintf("race-src-%d", i)
		wg.Add(2)
		go func() {
			defer wg.Done()
			for day := 1; day <= 4; day++ {
				date := fmt.Sprintf("2026-06-%02d", day)
				if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
					SourceID:       id,
					Domain:         DataSourceDomainBalances,
					TargetRef:      bankRef,
					Status:         SyncCoverageStatusComplete,
					CoveredFrom:    date,
					CoveredThrough: date,
					LastSyncedAt:   date + "T12:00:00Z",
					NewRecordCount: 1,
				}); err != nil {
					errCh <- fmt.Errorf("worker %d day %d: %w", i, day, err)
					return
				}
			}
		}()
		go func() {
			defer wg.Done()
			for k := 0; k < 4; k++ {
				if _, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
					AsOf: "2026-06-05",
				}); err != nil {
					errCh <- fmt.Errorf("reader %d iter %d: %w", i, k, err)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	res, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-05",
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("final AssessSourceCoverage: %v", err)
	}
	if !res.Ready || len(res.Sources) != workers {
		t.Fatalf("final assess unexpected: ready=%v sources=%d", res.Ready, len(res.Sources))
	}
	for i := 0; i < workers; i++ {
		id := fmt.Sprintf("race-src-%d", i)
		sc := findSourceCoverage(t, res, id, DataSourceDomainBalances, bankRef)
		if sc.CoveredFrom != "2026-06-01" || sc.CoveredThrough != "2026-06-04" || len(sc.CoveredWindows) != 1 || len(sc.Gaps) != 0 {
			t.Fatalf("worker %s failed to coalesce contiguous days: %+v", id, sc)
		}
	}
}

// TestAssessSourceCoverage_OverridesFallbackAndWindowBounds verifies:
//   - maxStaleDays precedence: binding override (including explicit 0) >
//     domainPolicies override > source defaultMaxStaleDays > domain default;
//   - source-wide ("*") SyncCoverage fallback when no per-target record exists
//     and per-target override when both exist;
//   - requested [windowFrom, windowThrough] leading/trailing missing_window gaps
//     and clamping stalenessDays to 0 when asOf < coveredThrough;
//   - empty household / zero sources fails closed with Ready=false and non-nil
//     empty Sources/Targets slices.
func TestAssessSourceCoverage_OverridesFallbackAndWindowBounds(t *testing.T) {
	ctx := context.Background()
	h, _ := openDataSourceTestHousehold(t, "memory")
	fix := seedDataSourceTestHousehold(t, h)

	// 1. Zero sources registered -> Ready=false, non-nil slices, unboundTargets populated.
	emptyRes, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{AsOf: "2026-06-30"})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(empty): %v", err)
	}
	if emptyRes.Ready {
		t.Fatalf("empty household Ready = true, want false")
	}
	if emptyRes.Sources == nil || emptyRes.Targets == nil || len(emptyRes.Sources) != 0 || len(emptyRes.Targets) != 0 {
		t.Fatalf("expected non-nil empty Sources/Targets, got sources=%#v targets=%#v", emptyRes.Sources, emptyRes.Targets)
	}
	if len(emptyRes.UnboundTargets) == 0 {
		t.Fatalf("expected unbound canonical targets for empty household")
	}

	bankRef := SourceTargetRef("bank:" + fix.depositBankDest)
	cardBankRef := SourceTargetRef("bank:" + fix.cardBankDest)
	acctRef := SourceTargetRef("account:" + fix.accountID)

	// 2. Override precedence:
	//    - defaultMaxStaleDays = 14
	//    - domainPolicies[balances].maxStaleDays = 10
	//    - binding[bankRef].maxStaleDays = 0 (explicit same-day cutoff!)
	//    - binding[cardBankRef].maxStaleDays = nil (inherits domainPolicies=10 for balances, source default=14 for transactions)
	mustSaveSyncTestSource(t, h, DataSource{
		ID:                  "override-src",
		Name:                "Override Precedence Source",
		Kind:                DataSourceKindAggregator,
		SupportedDomains:    []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainTransactions, DataSourceDomainHoldings},
		ValuationPolicy:     ValuationPolicyObserved,
		DefaultMaxStaleDays: 14,
		DomainPolicies: map[DataSourceDomain]DomainFreshnessPolicy{
			DataSourceDomainBalances: {MaxStaleDays: syncCovIntPtr(10)},
		},
		Bindings: []AccountSourceBinding{
			{
				TargetRef:         bankRef,
				ExternalAccountID: "ov-chk",
				BankAccountKind:   BankAccountKindDeposit,
				SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainTransactions},
				DomainAuthority: map[DataSourceDomain]int{
					DataSourceDomainBalances:     10,
					DataSourceDomainTransactions: 10,
				},
				MaxStaleDays: syncCovIntPtr(0),
			},
			{
				TargetRef:         cardBankRef,
				ExternalAccountID: "ov-card",
				BankAccountKind:   BankAccountKindCreditCard,
				SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainTransactions},
				DomainAuthority: map[DataSourceDomain]int{
					DataSourceDomainBalances:     10,
					DataSourceDomainTransactions: 10,
				},
			},
			{
				TargetRef:         acctRef,
				ExternalAccountID: "ov-acct",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainHoldings},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainHoldings: 10},
			},
		},
	})

	// Source-wide transactions coverage covers [2026-06-05, 2026-06-20].
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "override-src",
		Domain:         DataSourceDomainTransactions,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-06-05",
		CoveredThrough: "2026-06-20",
		LastSyncedAt:   "2026-06-20T10:00:00Z",
		NewRecordCount: 5,
	}); err != nil {
		t.Fatalf("record source-wide transactions: %v", err)
	}
	// Per-target balances coverage on bankRef (maxStaleDays=0) through 2026-06-20.
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "override-src",
		Domain:         DataSourceDomainBalances,
		TargetRef:      bankRef,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-06-01",
		CoveredThrough: "2026-06-20",
		LastSyncedAt:   "2026-06-20T10:00:00Z",
		NewRecordCount: 1,
	}); err != nil {
		t.Fatalf("record bankRef balances: %v", err)
	}
	// Per-target balances on cardBankRef (inherits domain policy 10) through 2026-06-10.
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "override-src",
		Domain:         DataSourceDomainBalances,
		TargetRef:      cardBankRef,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-06-01",
		CoveredThrough: "2026-06-10",
		LastSyncedAt:   "2026-06-10T10:00:00Z",
		NewRecordCount: 1,
	}); err != nil {
		t.Fatalf("record cardBankRef balances: %v", err)
	}

	// Evaluate at asOf = 2026-06-20:
	// - bankRef balances: maxStale=0, staleness=0 -> complete, fresh, ready!
	// - cardBankRef balances: maxStale=10 (domainPolicies), staleness=10 -> complete, fresh, ready!
	// - cardBankRef transactions: maxStale=14 (defaultMaxStaleDays), inherits source-wide coverage -> complete!
	// - bankRef transactions: maxStale=0, inherits source-wide coverage -> complete!
	res20, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-20",
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(2026-06-20): %v", err)
	}
	scBankBal := findSourceCoverage(t, res20, "override-src", DataSourceDomainBalances, bankRef)
	if scBankBal.MaxStaleDays != 0 || scBankBal.StalenessDays == nil || *scBankBal.StalenessDays != 0 || scBankBal.EffectiveStatus != EffectiveCoverageComplete || !scBankBal.Ready {
		t.Fatalf("bankRef balances maxStale=0 at day 0 unexpected: %+v", scBankBal)
	}
	scCardBal := findSourceCoverage(t, res20, "override-src", DataSourceDomainBalances, cardBankRef)
	if scCardBal.MaxStaleDays != 10 || scCardBal.StalenessDays == nil || *scCardBal.StalenessDays != 10 || scCardBal.EffectiveStatus != EffectiveCoverageComplete || !scCardBal.Ready {
		t.Fatalf("cardBankRef balances domainPolicy=10 at day 10 unexpected: %+v", scCardBal)
	}
	scCardTx := findSourceCoverage(t, res20, "override-src", DataSourceDomainTransactions, cardBankRef)
	if scCardTx.MaxStaleDays != 14 || scCardTx.EffectiveStatus != EffectiveCoverageComplete || scCardTx.CoveredFrom != "2026-06-05" {
		t.Fatalf("cardBankRef transactions source-wide fallback unexpected: %+v", scCardTx)
	}

	// One day later (asOf = 2026-06-21): bankRef balances (maxStale=0, staleness=1) and cardBankRef balances (maxStale=10, staleness=11) both flip stale!
	res21, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-21",
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(2026-06-21): %v", err)
	}
	if sc := findSourceCoverage(t, res21, "override-src", DataSourceDomainBalances, bankRef); sc.EffectiveStatus != EffectiveCoverageStale || *sc.StalenessDays != 1 {
		t.Fatalf("bankRef balances day 1 > 0 should be stale, got %+v", sc)
	}
	if sc := findSourceCoverage(t, res21, "override-src", DataSourceDomainBalances, cardBankRef); sc.EffectiveStatus != EffectiveCoverageStale || *sc.StalenessDays != 11 {
		t.Fatalf("cardBankRef balances day 11 > 10 should be stale, got %+v", sc)
	}

	// Leading + trailing missing_window gaps when requested window [2026-06-01, 2026-06-25] exceeds [2026-06-05, 2026-06-20],
	// plus asOf < coveredThrough clamping stalenessDays to 0.
	resWin, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-15",
		WindowFrom:            "2026-06-01",
		WindowThrough:         "2026-06-25",
		TargetRefs:            []SourceTargetRef{cardBankRef},
		Domains:               []DataSourceDomain{DataSourceDomainTransactions},
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(window bounds): %v", err)
	}
	scWin := findSourceCoverage(t, resWin, "override-src", DataSourceDomainTransactions, cardBankRef)
	wantGaps := []CoverageGap{
		{From: "2026-06-01", Through: "2026-06-04", Reason: CoverageGapReasonMissingWindow},
		{From: "2026-06-21", Through: "2026-06-25", Reason: CoverageGapReasonMissingWindow},
	}
	if scWin.EffectiveStatus != EffectiveCoverageIncompleteHistory || !scWin.Fresh || scWin.Ready || scWin.StalenessDays == nil || *scWin.StalenessDays != 0 {
		t.Fatalf("window bounds status/staleness unexpected: %+v", scWin)
	}
	if !slices.Equal(scWin.Gaps, wantGaps) {
		t.Fatalf("window bounds gaps = %+v, want %+v", scWin.Gaps, wantGaps)
	}

	// Source-wide non-global coverage with zero bindings must satisfy its own target rollup.
	mustSaveSyncTestSource(t, h, DataSource{
		ID:               "source-wide-only",
		Name:             "Source-Wide Non-Global Feed",
		Kind:             DataSourceKindCustom,
		SupportedDomains: []DataSourceDomain{DataSourceDomainTransactions},
		ValuationPolicy:  ValuationPolicyObserved,
	})
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "source-wide-only",
		Domain:         DataSourceDomainTransactions,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-06-01",
		CoveredThrough: "2026-06-20",
		LastSyncedAt:   "2026-06-20T10:00:00Z",
		NewRecordCount: 3,
	}); err != nil {
		t.Fatalf("record source-wide-only transactions: %v", err)
	}
	resWide, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-20",
		SourceIDs:             []string{"source-wide-only"},
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(source-wide-only): %v", err)
	}
	if !resWide.Ready {
		t.Fatalf("source-wide-only overall Ready = false, want true")
	}
	tsWide := findTargetSummary(t, resWide, "", DataSourceDomainTransactions)
	if !tsWide.Ready || !tsWide.Fresh || tsWide.SatisfiedBySourceID != "source-wide-only" || tsWide.AuthoritativeSourceID != "source-wide-only" || len(tsWide.DegradedSources) != 0 {
		t.Fatalf("source-wide-only target summary unexpected: %+v", tsWide)
	}

	// Explicit stored unsupported on a higher-ranked binding must NOT mark that source degraded
	// or block a lower-ranked ready source from cleanly satisfying the target.
	mustSaveSyncTestSource(t, h, DataSource{
		ID:               "secondary-holdings",
		Name:             "Secondary Holdings Feed",
		Kind:             DataSourceKindBrokerExport,
		SupportedDomains: []DataSourceDomain{DataSourceDomainHoldings},
		ValuationPolicy:  ValuationPolicyObserved,
		Bindings: []AccountSourceBinding{{
			TargetRef:         acctRef,
			ExternalAccountID: "sec-acct-holdings",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainHoldings},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainHoldings: 20},
		}},
	})
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:     "override-src",
		Domain:       DataSourceDomainHoldings,
		TargetRef:    acctRef,
		Status:       SyncCoverageStatusUnsupported,
		LastSyncedAt: "2026-06-20T10:00:00Z",
	}); err != nil {
		t.Fatalf("record override-src holdings unsupported: %v", err)
	}
	if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "secondary-holdings",
		Domain:         DataSourceDomainHoldings,
		TargetRef:      acctRef,
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-06-01",
		CoveredThrough: "2026-06-20",
		LastSyncedAt:   "2026-06-20T10:00:00Z",
		NewRecordCount: 2,
	}); err != nil {
		t.Fatalf("record secondary-holdings complete: %v", err)
	}
	resUnsupFallback, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:                  "2026-06-20",
		TargetRefs:            []SourceTargetRef{acctRef},
		Domains:               []DataSourceDomain{DataSourceDomainHoldings},
		IncludeUnboundTargets: syncCovBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("AssessSourceCoverage(unsupported higher-rank fallback): %v", err)
	}
	if !resUnsupFallback.Ready {
		t.Fatalf("unsupported higher-rank fallback overall Ready = false, want true")
	}
	tsUnsupFallback := findTargetSummary(t, resUnsupFallback, acctRef, DataSourceDomainHoldings)
	if !tsUnsupFallback.Ready || tsUnsupFallback.SatisfiedBySourceID != "secondary-holdings" ||
		tsUnsupFallback.AuthoritativeSourceID != "secondary-holdings" || !tsUnsupFallback.AuthoritativeSourceFresh ||
		len(tsUnsupFallback.DegradedSources) != 0 || len(tsUnsupFallback.Warnings) != 0 {
		t.Fatalf("unsupported higher-rank fallback target summary unexpected: %+v", tsUnsupFallback)
	}
}
