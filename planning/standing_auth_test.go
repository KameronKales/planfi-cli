package planning

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func saUSDPtr(cents int64) *USD {
	u := USDFromCents(cents)
	return &u
}

func saIntPtr(v int) *int {
	return &v
}

func sampleStandingAuthPayload(id string) StandingAuthorization {
	return StandingAuthorization{
		ID:    id,
		Title: "Quarterly Autonomous Bookkeeping",
		Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
			StandingAuthClassStatementIngestion: {
				Single:     saUSDPtr(15000_00),
				Cumulative: saUSDPtr(50000_00),
			},
			StandingAuthClassQuoteUpdate: {
				Single:     saUSDPtr(5000_00),
				Cumulative: saUSDPtr(10000_00),
			},
			StandingAuthClassTransferPairing: {
				Single:     saUSDPtr(25_00),
				Cumulative: saUSDPtr(50_00),
			},
			StandingAuthClassImmaterialRestatement: {
				Single:     saUSDPtr(50_00),
				Cumulative: saUSDPtr(75_00),
			},
			StandingAuthClassMonthlyClose:                {},
			StandingAuthClassMerchantRuleApplication:     {},
			StandingAuthClassReconciliationExceptionSync: {},
			StandingAuthClassRoutineProposalCommit:       {},
		},
		AuthorizedActors:  []string{"agent:bookkeeper", "agent:closer"},
		PermittedDomains:  []string{"bank", "brokerage"},
		PermittedAccounts: []SourceTargetRef{"account:vanguard-1", "bank:checking-main"},
		RequiredEvidence: StandingAuthorizationEvidence{
			RequireSourceDocID:            true,
			RequireCompletenessCloseReady: true,
			RequireVerifiedEvidenceRefs:   false,
			MinAuthorityRank:              saIntPtr(25),
			RequiredSourceDomains:         []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainTransactions},
		},
		CumulativePeriod:  StandingAuthPeriodMonthly,
		EffectiveFrom:     "2026-01-01",
		ExpiresAt:         "2026-12-31",
		ProhibitedActions: StandingAuthPermanentProhibitedActions(),
		ApprovedBy:        []string{"entity-alex", "entity-jordan"},
		SnapshotDigest:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
}

func seedStandingAuthEntities(t *testing.T, h *Household) {
	t.Helper()
	ctx := t.Context()
	for _, ent := range []HouseholdEntity{
		{ID: "entity-alex", Kind: HouseholdEntityKind("person"), DisplayName: "Alex Rivera"},
		{ID: "entity-jordan", Kind: HouseholdEntityKind("person"), DisplayName: "Jordan Rivera"},
	} {
		if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-01",
			Payload:     ent,
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity(%s): %v", ent.ID, err)
		}
	}
}

func openStandingAuthTestHousehold(t *testing.T, backend string) (*Household, household.Store) {
	t.Helper()
	ctx := t.Context()
	var (
		st  household.Store
		err error
	)
	switch backend {
	case "memory":
		st = memory.New()
	case "sqlite":
		requireSQLite(t)
		st, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "standing-auth.sqlite"))
		if err != nil {
			t.Fatalf("storage.OpenStore: %v", err)
		}
	default:
		t.Fatalf("unknown backend %q", backend)
	}
	t.Cleanup(func() { _ = st.Close() })
	h, err := WithStore(st)
	if err != nil {
		t.Fatalf("WithStore(%s): %v", backend, err)
	}
	return h, st
}

func TestStandingAuthLimitsAndProhibitedActions(t *testing.T) {
	// Valid full 8-class payload round-trips through strict JSON decoding.
	valid := sampleStandingAuthPayload("grant-valid-1")
	raw, err := json.Marshal(valid)
	if err != nil {
		t.Fatalf("marshal valid: %v", err)
	}
	var decoded StandingAuthorization
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal valid: %v", err)
	}
	if len(decoded.Limits) != 8 {
		t.Fatalf("decoded limits len = %d, want 8", len(decoded.Limits))
	}

	// Verify closed 8-class enum classification (4 monetary, 4 ungated).
	classes := AllStandingAuthorizationClasses()
	if len(classes) != 8 {
		t.Fatalf("AllStandingAuthorizationClasses len = %d, want 8", len(classes))
	}
	monetaryCount, ungatedCount := 0, 0
	for _, c := range classes {
		if !c.IsValid() {
			t.Fatalf("class %q not valid", c)
		}
		if c.ImpactRequired() {
			monetaryCount++
		} else {
			ungatedCount++
		}
	}
	if monetaryCount != 4 || ungatedCount != 4 {
		t.Fatalf("monetary=%d ungated=%d, want 4/4", monetaryCount, ungatedCount)
	}

	// Missing any single one of the 12 permanent prohibited probes fails closed.
	all12 := StandingAuthPermanentProhibitedActions()
	if len(all12) != 12 {
		t.Fatalf("permanent prohibited count = %d, want 12", len(all12))
	}
	for i, dropped := range all12 {
		g := sampleStandingAuthPayload("grant-drop-probe")
		subset := make([]string, 0, len(all12)-1)
		subset = append(subset, all12[:i]...)
		subset = append(subset, all12[i+1:]...)
		g.ProhibitedActions = subset
		err := g.Validate()
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("missing permanent probe %q: err=%v, want ErrInvalidInput", dropped, err)
		}
	}

	// Monetary vs ungated Limits rules & strict JSON rejection.
	badCases := []struct {
		name      string
		mutate    func(*StandingAuthorization)
		wantPtr   string
		rawJSON   string
		noEchoSec string
	}{
		{
			name: "empty_limits",
			mutate: func(g *StandingAuthorization) {
				g.Limits = map[StandingAuthorizationClass]StandingAuthorizationClassLimit{}
			},
			wantPtr: "/limits",
		},
		{
			name: "unknown_class_key_redacts_secret",
			rawJSON: func() string {
				b, _ := json.Marshal(sampleStandingAuthPayload("grant-bad-cls"))
				return strings.Replace(string(b), `"monthly_close":{}`, `"sk_live_SuperSecretClassKey9999":{}`, 1)
			}(),
			wantPtr:   "/limits",
			noEchoSec: "sk_live_SuperSecretClassKey9999",
		},
		{
			name: "monetary_missing_single",
			mutate: func(g *StandingAuthorization) {
				g.Limits[StandingAuthClassStatementIngestion] = StandingAuthorizationClassLimit{Cumulative: saUSDPtr(100_00)}
			},
			wantPtr: "/limits/statement_ingestion/single",
		},
		{
			name: "monetary_missing_cumulative",
			mutate: func(g *StandingAuthorization) {
				g.Limits[StandingAuthClassQuoteUpdate] = StandingAuthorizationClassLimit{Single: saUSDPtr(100_00)}
			},
			wantPtr: "/limits/quote_update/cumulative",
		},
		{
			name: "monetary_negative_single",
			mutate: func(g *StandingAuthorization) {
				g.Limits[StandingAuthClassTransferPairing] = StandingAuthorizationClassLimit{Single: saUSDPtr(-1), Cumulative: saUSDPtr(100_00)}
			},
			wantPtr: "/limits/transfer_pairing/single",
		},
		{
			name: "monetary_cumulative_lt_single",
			mutate: func(g *StandingAuthorization) {
				g.Limits[StandingAuthClassImmaterialRestatement] = StandingAuthorizationClassLimit{Single: saUSDPtr(100_00), Cumulative: saUSDPtr(99_99)}
			},
			wantPtr: "/limits/immaterial_restatement/cumulative",
		},
		{
			name: "ungated_monthly_close_forbids_caps",
			mutate: func(g *StandingAuthorization) {
				g.Limits[StandingAuthClassMonthlyClose] = StandingAuthorizationClassLimit{Single: saUSDPtr(0), Cumulative: saUSDPtr(0)}
			},
			wantPtr: "/limits/monthly_close/single",
		},
		{
			name: "ungated_merchant_rule_forbids_caps",
			mutate: func(g *StandingAuthorization) {
				g.Limits[StandingAuthClassMerchantRuleApplication] = StandingAuthorizationClassLimit{Single: saUSDPtr(10_00), Cumulative: saUSDPtr(10_00)}
			},
			wantPtr: "/limits/merchant_rule_application/single",
		},
		{
			name: "ungated_reconciliation_sync_forbids_caps",
			mutate: func(g *StandingAuthorization) {
				g.Limits[StandingAuthClassReconciliationExceptionSync] = StandingAuthorizationClassLimit{Cumulative: saUSDPtr(10_00)}
			},
			wantPtr: "/limits/reconciliation_exception_sync/cumulative",
		},
		{
			name: "ungated_routine_proposal_forbids_caps",
			mutate: func(g *StandingAuthorization) {
				g.Limits[StandingAuthClassRoutineProposalCommit] = StandingAuthorizationClassLimit{Single: saUSDPtr(0), Cumulative: saUSDPtr(0)}
			},
			wantPtr: "/limits/routine_proposal_commit/single",
		},
		{
			name:      "secret_in_title_rejected_without_echo",
			mutate:    func(g *StandingAuthorization) { g.Title = "Grant with sk_live_TopSecretToken98765" },
			wantPtr:   "/title",
			noEchoSec: "sk_live_TopSecretToken98765",
		},
		{
			name: "unknown_json_field_rejected",
			rawJSON: func() string {
				b, _ := json.Marshal(sampleStandingAuthPayload("grant-unk"))
				return strings.TrimSuffix(string(b), "}") + `,"unknownField":true}`
			}(),
		},
		{
			name: "null_single_in_limit_rejected",
			rawJSON: func() string {
				b, _ := json.Marshal(sampleStandingAuthPayload("grant-null-cap"))
				return strings.Replace(string(b), `"monthly_close":{}`, `"monthly_close":{"single":null}`, 1)
			}(),
		},
		{
			name: "null_snapshot_digest_rejected",
			rawJSON: func() string {
				g := sampleStandingAuthPayload("grant-null-digest")
				g.SnapshotDigest = ""
				b, _ := json.Marshal(g)
				return strings.TrimSuffix(string(b), "}") + `,"snapshotDigest":null}`
			}(),
			wantPtr: "/snapshotDigest",
		},
		{
			name: "null_revoked_at_rejected",
			rawJSON: func() string {
				b, _ := json.Marshal(sampleStandingAuthPayload("grant-null-revoked"))
				return strings.TrimSuffix(string(b), "}") + `,"revokedAt":null}`
			}(),
			wantPtr: "/revokedAt",
		},
		{
			name:    "expires_before_effective",
			mutate:  func(g *StandingAuthorization) { g.EffectiveFrom = "2026-06-01"; g.ExpiresAt = "2026-05-31" },
			wantPtr: "/expiresAt",
		},
		{
			name:    "zero_approved_by",
			mutate:  func(g *StandingAuthorization) { g.ApprovedBy = nil },
			wantPtr: "/approvedBy",
		},
		{
			name: "eleven_approved_by",
			mutate: func(g *StandingAuthorization) {
				g.ApprovedBy = []string{"e1", "e2", "e3", "e4", "e5", "e6", "e7", "e8", "e9", "e10", "e11"}
			},
			wantPtr: "/approvedBy",
		},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.rawJSON != "" {
				var g StandingAuthorization
				err = json.Unmarshal([]byte(tc.rawJSON), &g)
			} else {
				g := sampleStandingAuthPayload("grant-neg")
				tc.mutate(&g)
				err = g.Validate()
			}
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("%s: err = %v, want ErrInvalidInput", tc.name, err)
			}
			if tc.wantPtr != "" {
				if ptr, ok := contractjson.Pointer(err); !ok || ptr != tc.wantPtr {
					t.Fatalf("%s: pointer = %q (ok=%v, err=%v), want %q", tc.name, ptr, ok, err, tc.wantPtr)
				}
			}
			if tc.noEchoSec != "" && strings.Contains(err.Error(), tc.noEchoSec) {
				t.Fatalf("%s: error leaked secret material: %v", tc.name, err)
			}
		})
	}
}

func TestStandingAuthStructuralDiffNarrowing(t *testing.T) {
	ctx := t.Context()
	h, _ := openStandingAuthTestHousehold(t, "memory")
	seedStandingAuthEntities(t, h)

	base := sampleStandingAuthPayload("grant-narrow-1")
	base.SnapshotDigest = ""
	base.PermittedDomains = []string{"bank", "brokerage"}
	base.PermittedAccounts = []SourceTargetRef{"account:vanguard-1", "bank:checking-main"}
	base.ProhibitedActions = append(StandingAuthPermanentProhibitedActions(), "z_extra_household_ban")
	// Omit one ungated class so we can test sneaking it back in during a title-only edit.
	delete(base.Limits, StandingAuthClassRoutineProposalCommit)

	rev1, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt:   "2026-01-01",
		ActorEntityID: "entity-alex",
		Payload:       base,
	})
	if err != nil {
		t.Fatalf("create rev 1: %v", err)
	}
	if rev1.Revision != "1" {
		t.Fatalf("rev1 = %q, want 1", rev1.Revision)
	}

	// Widening cases MUST ALL fail closed with ErrInvalidInput + grant_widening_requires_new_grant_id.
	wideningCases := []struct {
		name    string
		mutate  func(*StandingAuthorization)
		wantPtr string
	}{
		{
			name: "title_only_edit_sneaking_in_added_limits_key",
			mutate: func(g *StandingAuthorization) {
				g.Title = "Harmless Title Clarification"
				g.Limits[StandingAuthClassRoutineProposalCommit] = StandingAuthorizationClassLimit{}
			},
			wantPtr: "/payload/limits/routine_proposal_commit",
		},
		{
			name: "title_only_edit_sneaking_in_swapped_limits_key",
			mutate: func(g *StandingAuthorization) {
				g.Title = "Harmless Title Clarification"
				delete(g.Limits, StandingAuthClassMonthlyClose)
				g.Limits[StandingAuthClassRoutineProposalCommit] = StandingAuthorizationClassLimit{}
			},
			wantPtr: "/payload/limits/routine_proposal_commit",
		},
		{
			name: "title_only_edit_sneaking_in_higher_single_cap",
			mutate: func(g *StandingAuthorization) {
				g.Title = "Harmless Title Clarification"
				g.Limits[StandingAuthClassImmaterialRestatement] = StandingAuthorizationClassLimit{
					Single:     saUSDPtr(50_01),
					Cumulative: saUSDPtr(75_00),
				}
			},
			wantPtr: "/payload/limits/immaterial_restatement/single",
		},
		{
			name: "increase_cumulative_cap_by_one_cent",
			mutate: func(g *StandingAuthorization) {
				g.Limits[StandingAuthClassImmaterialRestatement] = StandingAuthorizationClassLimit{
					Single:     saUSDPtr(50_00),
					Cumulative: saUSDPtr(75_01),
				}
			},
			wantPtr: "/payload/limits/immaterial_restatement/cumulative",
		},
		{
			name: "add_authorized_actor",
			mutate: func(g *StandingAuthorization) {
				g.AuthorizedActors = append(g.AuthorizedActors, "agent:rogue")
			},
			wantPtr: "/payload/authorizedActors",
		},
		{
			name: "add_permitted_domain",
			mutate: func(g *StandingAuthorization) {
				g.PermittedDomains = append(g.PermittedDomains, "tax")
			},
			wantPtr: "/payload/permittedDomains",
		},
		{
			name: "clear_permitted_domains",
			mutate: func(g *StandingAuthorization) {
				g.PermittedDomains = nil
			},
			wantPtr: "/payload/permittedDomains",
		},
		{
			name: "add_permitted_account",
			mutate: func(g *StandingAuthorization) {
				g.PermittedAccounts = append(g.PermittedAccounts, "bank:savings-extra")
			},
			wantPtr: "/payload/permittedAccounts",
		},
		{
			name: "clear_permitted_accounts",
			mutate: func(g *StandingAuthorization) {
				g.PermittedAccounts = nil
			},
			wantPtr: "/payload/permittedAccounts",
		},
		{
			name: "disable_require_source_doc_id",
			mutate: func(g *StandingAuthorization) {
				g.RequiredEvidence.RequireSourceDocID = false
			},
			wantPtr: "/payload/requiredEvidence/requireSourceDocId",
		},
		{
			name: "disable_require_completeness_close_ready",
			mutate: func(g *StandingAuthorization) {
				g.RequiredEvidence.RequireCompletenessCloseReady = false
			},
			wantPtr: "/payload/requiredEvidence/requireCompletenessCloseReady",
		},
		{
			name: "loosen_min_authority_rank",
			mutate: func(g *StandingAuthorization) {
				g.RequiredEvidence.MinAuthorityRank = saIntPtr(26)
			},
			wantPtr: "/payload/requiredEvidence/minAuthorityRank",
		},
		{
			name: "clear_min_authority_rank",
			mutate: func(g *StandingAuthorization) {
				g.RequiredEvidence.MinAuthorityRank = nil
			},
			wantPtr: "/payload/requiredEvidence/minAuthorityRank",
		},
		{
			name: "remove_required_source_domain",
			mutate: func(g *StandingAuthorization) {
				g.RequiredEvidence.RequiredSourceDomains = []DataSourceDomain{DataSourceDomainBalances}
			},
			wantPtr: "/payload/requiredEvidence/requiredSourceDomains",
		},
		{
			name: "change_cumulative_period",
			mutate: func(g *StandingAuthorization) {
				g.CumulativePeriod = StandingAuthPeriodQuarterly
			},
			wantPtr: "/payload/cumulativePeriod",
		},
		{
			name: "move_effective_from_earlier",
			mutate: func(g *StandingAuthorization) {
				g.EffectiveFrom = "2025-12-31"
			},
			wantPtr: "/payload/effectiveFrom",
		},
		{
			name: "extend_expires_at_later",
			mutate: func(g *StandingAuthorization) {
				g.ExpiresAt = "2027-01-01"
			},
			wantPtr: "/payload/expiresAt",
		},
		{
			name: "remove_custom_prohibited_action",
			mutate: func(g *StandingAuthorization) {
				g.ProhibitedActions = StandingAuthPermanentProhibitedActions()
			},
			wantPtr: "/payload/prohibitedActions",
		},
	}

	for _, tc := range wideningCases {
		t.Run(tc.name, func(t *testing.T) {
			candidate := cloneStandingAuthorization(rev1.Payload)
			tc.mutate(&candidate)
			_, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
				EffectiveAt:      "2026-02-01",
				ExpectedRevision: rev1.Revision,
				ActorEntityID:    "entity-alex",
				Payload:          candidate,
			})
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("%s: err = %v, want ErrInvalidInput", tc.name, err)
			}
			if !strings.Contains(err.Error(), StandingAuthReasonGrantWideningRequiresNewGrantID) {
				t.Fatalf("%s: error %q missing reason %q", tc.name, err.Error(), StandingAuthReasonGrantWideningRequiresNewGrantID)
			}
			if ptr, ok := contractjson.Pointer(err); !ok || ptr != tc.wantPtr {
				t.Fatalf("%s: pointer = %q (ok=%v, err=%v), want %q", tc.name, ptr, ok, err, tc.wantPtr)
			}
		})
	}

	// Confirm rev 1 was untouched after all rejected widening attempts.
	gotAfterRejects, err := h.GetStandingAuthorization(ctx, GetStandingAuthorizationRequest{ID: "grant-narrow-1"})
	if err != nil || gotAfterRejects.Revision != "1" {
		t.Fatalf("after widening rejects: got rev=%q err=%v, want rev 1", gotAfterRejects.Revision, err)
	}

	// Pure title-only edit (zero other changes) succeeds as rev 2.
	titleOnly := cloneStandingAuthorization(rev1.Payload)
	titleOnly.Title = "Renamed Quarterly Bookkeeping Grant"
	rev2, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt:      "2026-02-01",
		ExpectedRevision: "1",
		ActorEntityID:    "entity-alex",
		Payload:          titleOnly,
	})
	if err != nil || rev2.Revision != "2" || rev2.Payload.Title != "Renamed Quarterly Bookkeeping Grant" {
		t.Fatalf("title-only edit: rev=%q title=%q err=%v", rev2.Revision, rev2.Payload.Title, err)
	}

	// Legitimate multi-axis narrowing succeeds as rev 3 (including pinning SnapshotDigest).
	narrowed := cloneStandingAuthorization(rev2.Payload)
	delete(narrowed.Limits, StandingAuthClassQuoteUpdate)
	narrowed.Limits[StandingAuthClassImmaterialRestatement] = StandingAuthorizationClassLimit{
		Single:     saUSDPtr(40_00),
		Cumulative: saUSDPtr(45_00),
	}
	narrowed.AuthorizedActors = []string{"agent:bookkeeper"}
	narrowed.PermittedDomains = []string{"bank"}
	narrowed.PermittedAccounts = []SourceTargetRef{"bank:checking-main"}
	narrowed.RequiredEvidence.RequireVerifiedEvidenceRefs = true
	narrowed.RequiredEvidence.MinAuthorityRank = saIntPtr(10)
	narrowed.RequiredEvidence.RequiredSourceDomains = []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainStatements, DataSourceDomainTransactions}
	narrowed.EffectiveFrom = "2026-02-01"
	narrowed.ExpiresAt = "2026-06-30"
	narrowed.ProhibitedActions = append(narrowed.ProhibitedActions, "z_second_ban")
	narrowed.SnapshotDigest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	rev3, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt:      "2026-02-15",
		ExpectedRevision: "2",
		ActorEntityID:    "entity-alex",
		Payload:          narrowed,
	})
	if err != nil || rev3.Revision != "3" {
		t.Fatalf("multi-axis narrowing: rev=%q err=%v", rev3.Revision, err)
	}

	// Clearing or swapping an existing SnapshotDigest pin fails closed.
	for _, badDigest := range []string{"", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"} {
		cand := cloneStandingAuthorization(rev3.Payload)
		cand.SnapshotDigest = badDigest
		_, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
			EffectiveAt:      "2026-02-20",
			ExpectedRevision: "3",
			ActorEntityID:    "entity-alex",
			Payload:          cand,
		})
		if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), StandingAuthReasonGrantWideningRequiresNewGrantID) {
			t.Fatalf("snapshotDigest %q: err=%v, want ErrInvalidInput(%s)", badDigest, err, StandingAuthReasonGrantWideningRequiresNewGrantID)
		}
	}

	// Guarded idempotent no-op with identical payload & metadata stays at rev 3.
	idem, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt:      "2026-02-15",
		ExpectedRevision: "3",
		ActorEntityID:    "entity-alex",
		Payload:          rev3.Payload,
	})
	if err != nil || idem.Revision != "3" {
		t.Fatalf("idempotent save: rev=%q err=%v, want rev 3", idem.Revision, err)
	}
}

func TestStandingAuthTerminalRevocationAndBiTemporalLifecycle(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, _ := openStandingAuthTestHousehold(t, backend)
			seedStandingAuthEntities(t, h)

			// SaveStandingAuthorization forbids setting revocation fields directly.
			badPayload := sampleStandingAuthPayload("grant-rev-direct")
			badPayload.RevokedAt = "2026-03-01T12:00:00Z"
			badPayload.RevokedBy = "entity-alex"
			if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
				EffectiveAt: "2026-03-01",
				Payload:     badPayload,
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("direct revokedAt save: err=%v, want ErrInvalidInput", err)
			}

			// Create rev 1.
			p1 := sampleStandingAuthPayload("grant-life-1")
			r1, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
				EffectiveAt:   "2026-01-15",
				ActorEntityID: "entity-alex",
				Payload:       p1,
			})
			if err != nil || r1.Revision != "1" {
				t.Fatalf("create rev 1: rev=%q err=%v", r1.Revision, err)
			}

			// Missing expectedRevision on existing active grant fails with ErrAlreadyExists.
			if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
				EffectiveAt: "2026-02-01",
				Payload:     p1,
			}); !errors.Is(err, ErrAlreadyExists) {
				t.Fatalf("duplicate create without expectedRevision: err=%v, want ErrAlreadyExists", err)
			}

			// Stale expectedRevision on revocation fails with ErrRevisionConflict.
			if _, err := h.RevokeStandingAuthorization(ctx, RevokeStandingAuthorizationRequest{
				ID:               "grant-life-1",
				ExpectedRevision: "99",
				RevokedAt:        "2026-03-10T15:00:00Z",
				RevokedBy:        "entity-alex",
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("stale revoke: err=%v, want ErrRevisionConflict", err)
			}

			// Unknown revoking entity fails with ErrInvalidInput.
			if _, err := h.RevokeStandingAuthorization(ctx, RevokeStandingAuthorizationRequest{
				ID:               "grant-life-1",
				ExpectedRevision: "1",
				RevokedAt:        "2026-03-10T15:00:00Z",
				RevokedBy:        "entity-missing",
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("unknown revokedBy: err=%v, want ErrInvalidInput", err)
			}

			// Valid revocation writes terminal rev 2.
			r2, err := h.RevokeStandingAuthorization(ctx, RevokeStandingAuthorizationRequest{
				ID:               "grant-life-1",
				ExpectedRevision: "1",
				RevokedAt:        "2026-03-10T15:00:00Z",
				RevokedBy:        "entity-jordan",
				RevocationReason: "Rotated to Q2 grant.",
				ActorEntityID:    "entity-jordan",
			})
			if err != nil || r2.Revision != "2" || r2.Payload.RevokedAt != "2026-03-10T15:00:00Z" || r2.Payload.RevokedBy != "entity-jordan" || r2.EffectiveAt != "2026-03-10" {
				t.Fatalf("revoke: env=%+v err=%v", r2, err)
			}

			// Re-saving revoked grant (with matching, stale, or omitted expectedRevision) MUST fail with ErrRevisionConflict.
			for _, expRev := range []Revision{"2", "1", ""} {
				pEdit := cloneStandingAuthorization(p1)
				pEdit.Title = "Attempted Revive"
				if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
					EffectiveAt:      "2026-04-01",
					ExpectedRevision: expRev,
					Payload:          pEdit,
				}); !errors.Is(err, ErrRevisionConflict) {
					t.Fatalf("re-save revoked grant (expectedRevision=%q): err=%v, want ErrRevisionConflict", expRev, err)
				}
			}

			// Re-revoking an already-revoked grant fails with ErrRevisionConflict.
			if _, err := h.RevokeStandingAuthorization(ctx, RevokeStandingAuthorizationRequest{
				ID:               "grant-life-1",
				ExpectedRevision: "2",
				RevokedAt:        "2026-03-11T15:00:00Z",
				RevokedBy:        "entity-alex",
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("double revoke: err=%v, want ErrRevisionConflict", err)
			}

			// List excludes revoked by default and includes when IncludeRevoked=true.
			activeList, err := h.ListStandingAuthorizations(ctx, ListStandingAuthorizationsRequest{})
			if err != nil || len(activeList) != 0 {
				t.Fatalf("default list after revoke: len=%d err=%v, want 0", len(activeList), err)
			}
			allList, err := h.ListStandingAuthorizations(ctx, ListStandingAuthorizationsRequest{IncludeRevoked: true})
			if err != nil || len(allList) != 1 || allList[0].Revision != "2" {
				t.Fatalf("includeRevoked list: %+v err=%v", allList, err)
			}

			// Bi-temporal AsOf resolves unrevoked rev 1 before 2026-03-10 and revoked rev 2 on/after.
			asOfFeb, err := h.GetStandingAuthorization(ctx, GetStandingAuthorizationRequest{ID: "grant-life-1", AsOf: "2026-02-01"})
			if err != nil || asOfFeb.Revision != "1" || asOfFeb.Payload.RevokedAt != "" {
				t.Fatalf("Get AsOf 2026-02-01: %+v err=%v", asOfFeb, err)
			}
			asOfMar, err := h.GetStandingAuthorization(ctx, GetStandingAuthorizationRequest{ID: "grant-life-1", AsOf: "2026-03-10"})
			if err != nil || asOfMar.Revision != "2" || asOfMar.Payload.RevokedAt == "" {
				t.Fatalf("Get AsOf 2026-03-10: %+v err=%v", asOfMar, err)
			}

			// VerifyHousehold confirms zero storage integrity issues.
			ver, err := h.Verify(ctx)
			if err != nil || !ver.Valid || len(ver.Issues) != 0 {
				t.Fatalf("VerifyHousehold after lifecycle: valid=%v issues=%+v err=%v", ver.Valid, ver.Issues, err)
			}
		})
	}
}

func TestStandingAuthUsageDeterministicIDAndImmutability(t *testing.T) {
	id1, err := StandingAuthUsageID("grant-1", "2026-06", StandingAuthClassStatementIngestion, "idem-001")
	if err != nil {
		t.Fatalf("StandingAuthUsageID: %v", err)
	}
	id2, err := StandingAuthUsageID("grant-1", "2026-06", StandingAuthClassStatementIngestion, "idem-001")
	if err != nil || id1 != id2 {
		t.Fatalf("StandingAuthUsageID not deterministic: %q vs %q (err=%v)", id1, id2, err)
	}
	idDiff, err := StandingAuthUsageID("grant-1", "2026-06", StandingAuthClassImmaterialRestatement, "idem-001")
	if err != nil || idDiff == id1 {
		t.Fatalf("distinct operationClass must yield distinct usage ID: %q vs %q", id1, idDiff)
	}
	if err := ValidateStandingAuthUsageID(id1); err != nil {
		t.Fatalf("derived usage ID failed validation: %v", err)
	}

	// Ungated class forbids non-zero absImpact.
	badUsage := StandingAuthorizationUsage{
		GrantID:        "grant-1",
		GrantRevision:  "1",
		PeriodKey:      "2026-06",
		ActorID:        "agent:closer",
		OperationClass: StandingAuthClassMonthlyClose,
		OperationName:  "close-month",
		IdempotencyKey: "close-2026-05",
		AbsImpact:      USDFromCents(1),
		EvidenceDigest: "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
		RecordedAsOf:   "2026-06-02",
	}
	if err := badUsage.Validate(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ungated non-zero absImpact: err=%v, want ErrInvalidInput", err)
	}
	var nullIDUsage StandingAuthorizationUsage
	if err := json.Unmarshal([]byte(`{"id":null,"grantId":"grant-1","grantRevision":"1","periodKey":"2026-06","actorId":"agent:closer","operationClass":"monthly_close","operationName":"close-month","idempotencyKey":"close-2026-05","absImpact":{"usd":"0.00"},"evidenceDigest":"fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210","recordedAsOf":"2026-06-02"}`), &nullIDUsage); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("null usage id: err=%v, want ErrInvalidInput", err)
	}

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, st := openStandingAuthTestHousehold(t, backend)
			seedStandingAuthEntities(t, h)

			if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
				EffectiveAt: "2026-01-01",
				Payload:     sampleStandingAuthPayload("grant-u-1"),
			}); err != nil {
				t.Fatalf("save grant: %v", err)
			}

			usage := StandingAuthorizationUsage{
				GrantID:        "grant-u-1",
				GrantRevision:  "1",
				PeriodKey:      "2026-06",
				ActorID:        "agent:bookkeeper",
				OperationClass: StandingAuthClassStatementIngestion,
				OperationName:  "import-bank-statement",
				IdempotencyKey: "stmt-2026-06-chk",
				AbsImpact:      USDFromCents(4215_67),
				EvidenceDigest: "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
				TargetRefs:     []string{"bank:checking-main"},
				RecordedAsOf:   "2026-06-05",
			}

			t1 := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
			var recorded VersionedEnvelope[StandingAuthorizationUsage]
			if err := st.Update(ctx, func(tx household.Writer) error {
				var txErr error
				recorded, txErr = recordStandingAuthorizationUsageTx(tx, t1, usage, "entity-alex", "", "")
				return txErr
			}); err != nil {
				t.Fatalf("record usage rev 1: %v", err)
			}
			if recorded.Revision != "1" || recorded.Payload.ID == "" {
				t.Fatalf("unexpected recorded usage: %+v", recorded)
			}

			// Identical replay is an idempotent no-op returning rev 1.
			if err := st.Update(ctx, func(tx household.Writer) error {
				again, txErr := recordStandingAuthorizationUsageTx(tx, t1.Add(time.Minute), usage, "entity-alex", "", "")
				if txErr != nil {
					return txErr
				}
				if again.Revision != "1" || again.Payload.ID != recorded.Payload.ID {
					t.Fatalf("replay mismatch: %+v", again)
				}
				return nil
			}); err != nil {
				t.Fatalf("idempotent usage replay: %v", err)
			}

			// Conflicting write to same deterministic usage ID fails with ErrRevisionConflict (immutable rev 1).
			conflicting := usage
			conflicting.AbsImpact = USDFromCents(9999_00)
			err := st.Update(ctx, func(tx household.Writer) error {
				_, txErr := recordStandingAuthorizationUsageTx(tx, t1.Add(2*time.Minute), conflicting, "entity-alex", "", "")
				return txErr
			})
			if !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("conflicting usage write: err=%v, want ErrRevisionConflict", err)
			}

			// VerifyHousehold passes with both grant and usage stored.
			ver, err := h.Verify(ctx)
			if err != nil || !ver.Valid || len(ver.Issues) != 0 {
				t.Fatalf("VerifyHousehold after usage: valid=%v issues=%+v err=%v", ver.Valid, ver.Issues, err)
			}
		})
	}
}

func TestStandingAuthStateAuditViewScopeAndMonthlyCloseNonPollution(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, st := openStandingAuthTestHousehold(t, backend)
			seedStandingAuthEntities(t, h)

			// 1. Seed a clean closed month (2026-05) so we can prove C7 changedSinceClose non-pollution.
			if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(10000_00), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
				ID:          "chk-may-1",
				Destination: "checking-1",
				Date:        "2026-05-15",
				Amount:      USDFromCents(-125_45),
				Payee:       "Corner Market",
				Category:    "groceries",
			}); err != nil {
				t.Fatalf("SaveManualPosting: %v", err)
			}
			opening := USDFromCents(10000_00)
			closing := USDFromCents(9874_55)
			if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
				Destination: "checking-1",
				Date:        "2026-05-31",
				Opening:     &DatedCash{Date: "2026-05-01", Amount: opening},
				BankClose:   &closing,
			}); err != nil {
				t.Fatalf("FinishBankReconciliation: %v", err)
			}
			if _, err := h.ReconcileMonth(ctx, "2026-05", closing, ""); err != nil {
				t.Fatalf("ReconcileMonth: %v", err)
			}
			closedEnv, err := h.CloseMonth(ctx, CloseMonthRequest{
				Month:         "2026-05",
				AsOf:          "2026-06-02",
				ActorEntityID: "entity-alex",
			})
			if err != nil {
				t.Fatalf("CloseMonth(2026-05): %v", err)
			}

			// Capture pre-A3 HouseholdState tokens (32-domain omitting all A3 domains, and 33-domain omitting standing auth domains).
			stateBefore, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary before: %v", err)
			}
			preA3Token32 := makePreA3TokenInternal(t, stateBefore, true)
			preA3Token := makePreA3TokenInternal(t, stateBefore, false)

			// Both pre-A3 tokens with empty standing auth domains MUST emit zero false diffs.
			for _, tok := range []struct {
				label string
				state HouseholdState
			}{
				{"pre-A3 32-domain", preA3Token32},
				{"pre-A3 33-domain", preA3Token},
			} {
				emptyDiff, err := h.StateChanges(ctx, HouseholdChangesRequest{Since: &tok.state})
				if err != nil {
					t.Fatalf("StateChanges(%s empty): %v", tok.label, err)
				}
				if emptyDiff.FullResyncRequired || len(emptyDiff.ChangedDomains) != 0 {
					t.Fatalf("%s token when empty = (resync=%v, domains=%v), want (false, [])", tok.label, emptyDiff.FullResyncRequired, emptyDiff.ChangedDomains)
				}
			}

			// Capture restricted ViewScope AuditLog baselines BEFORE seeding grant/usage (zero-existence-oracle).
			restrictedScopes := []ViewScope{
				ViewScopeSpouse,
				ViewScopeExecutor,
				ViewScopeEstateAttorney,
				ViewScopeCPA,
				ViewScopeInsuranceBroker,
			}
			baselineAudit := make(map[ViewScope][]byte, len(restrictedScopes))
			baselineProbe := make(map[string][]byte, len(restrictedScopes)*2)
			for _, sc := range restrictedScopes {
				omitted := ScopePolicyOmittedDomains(sc)
				for _, dom := range []string{"standing-authorization", "standing-authorization-usage"} {
					if !slices.Contains(omitted, dom) {
						t.Fatalf("ScopePolicyOmittedDomains(%q) missing %q: %v", sc, dom, omitted)
					}
					if ScopeAllowsAuditDomain(sc, dom) {
						t.Fatalf("ScopeAllowsAuditDomain(%q, %q) = true, want false", sc, dom)
					}
				}
				res, err := h.AuditLog(ctx, AuditLogRequest{ViewScope: sc, Limit: 200})
				if err != nil {
					t.Fatalf("baseline AuditLog(%q): %v", sc, err)
				}
				baselineAudit[sc], _ = json.Marshal(res)
				for _, dom := range []string{"standing-authorization", "standing-authorization-usage"} {
					pRes, err := h.AuditLog(ctx, AuditLogRequest{
						ViewScope: sc,
						TargetRef: &AuditLogTargetRef{Domain: dom, KeyParts: []string{"grant-oracle-1"}},
					})
					if err != nil {
						t.Fatalf("baseline probe(%q, %q): %v", sc, dom, err)
					}
					baselineProbe[string(sc)+"/"+dom], _ = json.Marshal(pRes)
				}
			}

			// 2. Write StandingAuthorization (rev 1), narrow (rev 2), write StandingAuthorizationUsage (rev 1), then revoke (rev 3).
			grant := sampleStandingAuthPayload("grant-oracle-1")
			grant.Title = "CANARY_SECRET_GRANT_TITLE"
			r1, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
				EffectiveAt:   "2026-06-01",
				ActorEntityID: "entity-alex",
				Payload:       grant,
			})
			if err != nil {
				t.Fatalf("SaveStandingAuthorization rev 1: %v", err)
			}

			stateAfterGrant, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary after grant: %v", err)
			}
			diffGrant, err := h.StateChanges(ctx, HouseholdChangesRequest{Since: &preA3Token})
			if err != nil {
				t.Fatalf("StateChanges after grant: %v", err)
			}
			if diffGrant.FullResyncRequired || !slices.Equal(diffGrant.ChangedDomains, []string{"standingAuthorizations"}) {
				t.Fatalf("pre-A3 after grant = (resync=%v, domains=%v), want (false, [standingAuthorizations])", diffGrant.FullResyncRequired, diffGrant.ChangedDomains)
			}

			narrowGrant := cloneStandingAuthorization(r1.Payload)
			narrowGrant.ExpiresAt = "2026-09-30"
			r2, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: r1.Revision,
				ActorEntityID:    "entity-alex",
				Payload:          narrowGrant,
			})
			if err != nil {
				t.Fatalf("SaveStandingAuthorization rev 2: %v", err)
			}

			usage := StandingAuthorizationUsage{
				GrantID:        "grant-oracle-1",
				GrantRevision:  r2.Revision,
				PeriodKey:      "2026-06",
				ActorID:        "agent:bookkeeper",
				OperationClass: StandingAuthClassStatementIngestion,
				OperationName:  "import-bank-statement",
				IdempotencyKey: "oracle-stmt-1",
				AbsImpact:      USDFromCents(1234_56),
				EvidenceDigest: "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
				RecordedAsOf:   "2026-06-05",
			}
			var usageEnv VersionedEnvelope[StandingAuthorizationUsage]
			if err := st.Update(ctx, func(tx household.Writer) error {
				var txErr error
				usageEnv, txErr = recordStandingAuthorizationUsageTx(tx, time.Date(2026, 6, 5, 10, 0, 0, 0, time.UTC), usage, "entity-alex", "", "")
				return txErr
			}); err != nil {
				t.Fatalf("record usage: %v", err)
			}

			diffUsage, err := h.StateChanges(ctx, HouseholdChangesRequest{Since: &stateAfterGrant})
			if err != nil {
				t.Fatalf("StateChanges after usage: %v", err)
			}
			if diffUsage.FullResyncRequired || !slices.Equal(diffUsage.ChangedDomains, []string{"standingAuthUsages", "standingAuthorizations"}) {
				t.Fatalf("after narrow+usage = (resync=%v, domains=%v), want (false, [standingAuthUsages standingAuthorizations])", diffUsage.FullResyncRequired, diffUsage.ChangedDomains)
			}

			if _, err := h.RevokeStandingAuthorization(ctx, RevokeStandingAuthorizationRequest{
				ID:               "grant-oracle-1",
				ExpectedRevision: r2.Revision,
				RevokedAt:        "2026-06-10T18:00:00Z",
				RevokedBy:        "entity-jordan",
				RevocationReason: "CANARY_SECRET_REVOKE_REASON",
				ActorEntityID:    "entity-jordan",
			}); err != nil {
				t.Fatalf("RevokeStandingAuthorization: %v", err)
			}

			// 3. C7 MonthlyClose non-pollution: changedSinceClose MUST remain false and digest unchanged!
			status, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month: "2026-05",
				AsOf:  "2026-06-10",
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus after standing-auth writes: %v", err)
			}
			if status.ChangedSinceClose || len(status.ChangedDomainsSinceClose) != 0 {
				t.Fatalf("standing-auth writes polluted C7 MonthlyClose! changedSinceClose=%v domains=%v", status.ChangedSinceClose, status.ChangedDomainsSinceClose)
			}
			if status.ClosedRecord == nil || status.ClosedRecord.Payload.SnapshotDigest != closedEnv.Payload.SnapshotDigest {
				t.Fatalf("C7 ClosedRecord SnapshotDigest changed: got %+v, want %s", status.ClosedRecord, closedEnv.Payload.SnapshotDigest)
			}
			stateAfterAll, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary after all standing-auth writes: %v", err)
			}
			liveCloseDigest, _ := monthlyCloseDomainDigests(stateAfterAll)
			if liveCloseDigest != closedEnv.Payload.SnapshotDigest {
				t.Fatalf("live monthlyCloseDomainDigests changed: got %s, want %s", liveCloseDigest, closedEnv.Payload.SnapshotDigest)
			}

			// 4. AuditLog under ViewScopeFull sees 3 grant revisions + 1 usage revision metadata-only (zero canary leak).
			fullAudit, err := h.AuditLog(ctx, AuditLogRequest{ViewScope: ViewScopeFull, Limit: 200})
			if err != nil {
				t.Fatalf("AuditLog(full): %v", err)
			}
			grantEntries, usageEntries := 0, 0
			for _, e := range fullAudit.Entries {
				switch e.TargetRef.Domain {
				case "standing-authorization":
					if slices.Equal(e.TargetRef.KeyParts, []string{"grant-oracle-1"}) {
						grantEntries++
					}
				case "standing-authorization-usage":
					if slices.Equal(e.TargetRef.KeyParts, []string{usageEnv.Payload.ID}) {
						usageEntries++
					}
				}
			}
			if grantEntries != 3 || usageEntries != 1 {
				t.Fatalf("full AuditLog counts: grants=%d usage=%d, want 3 and 1", grantEntries, usageEntries)
			}
			fullWire, _ := json.Marshal(fullAudit)
			for _, canary := range []string{"CANARY_SECRET_GRANT_TITLE", "CANARY_SECRET_REVOKE_REASON"} {
				if strings.Contains(string(fullWire), canary) {
					t.Fatalf("AuditLog leaked payload canary %q", canary)
				}
			}

			// 5. All 5 restricted ViewScopes produce byte-identical output to pre-seed baselines (zero-existence-oracle).
			for _, sc := range restrictedScopes {
				afterRes, err := h.AuditLog(ctx, AuditLogRequest{ViewScope: sc, Limit: 200})
				if err != nil {
					t.Fatalf("after AuditLog(%q): %v", sc, err)
				}
				afterWire, _ := json.Marshal(afterRes)
				if !bytes.Equal(baselineAudit[sc], afterWire) {
					t.Fatalf("ViewScope %q leaked standing-auth existence!\nbefore=%s\nafter =%s", sc, baselineAudit[sc], afterWire)
				}
				for _, dom := range []string{"standing-authorization", "standing-authorization-usage"} {
					pRes, err := h.AuditLog(ctx, AuditLogRequest{
						ViewScope: sc,
						TargetRef: &AuditLogTargetRef{Domain: dom, KeyParts: []string{"grant-oracle-1"}},
					})
					if err != nil {
						t.Fatalf("after probe(%q, %q): %v", sc, dom, err)
					}
					pWire, _ := json.Marshal(pRes)
					if !bytes.Equal(baselineProbe[string(sc)+"/"+dom], pWire) {
						t.Fatalf("ViewScope %q TargetRef(%q) probe leaked existence!\nbefore=%s\nafter =%s", sc, dom, baselineProbe[string(sc)+"/"+dom], pWire)
					}
				}
			}
		})
	}
}

func makePreA3TokenInternal(t *testing.T, state HouseholdState, omitClosePolicy bool) HouseholdState {
	t.Helper()
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if omitClosePolicy {
		delete(m, "closePolicy")
	}
	delete(m, "standingAuthorizations")
	delete(m, "standingAuthUsages")
	var pre HouseholdState
	cleanedRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(cleanedRaw, &pre); err != nil {
		t.Fatal(err)
	}
	// Compute canonical pre-A3 digest over the domains present in this legacy token.
	pre.Digest = ""
	var digestBuf strings.Builder
	for _, d := range householdStateDomains {
		if d.name == "standingAuthorizations" || d.name == "standingAuthUsages" || (omitClosePolicy && d.name == "closePolicy") {
			continue
		}
		digestBuf.WriteString(d.name)
		digestBuf.WriteByte('=')
		digestBuf.WriteString(d.get(pre).Digest)
		digestBuf.WriteByte('\n')
	}
	m["digest"] = sha256HexString(digestBuf.String())
	finalRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var out HouseholdState
	if err := json.Unmarshal(finalRaw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func sha256HexString(s string) string {
	h := newDomainHasher()
	h.sum.Write([]byte(s))
	return h.finish().Digest
}
