package planning_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/internal/tzdb"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestClosePolicyZeroTimeNowCallsInSource(t *testing.T) {
	for _, filename := range []string{
		"close_policy.go",
		"close_policy_types.go",
		filepath.Join("..", "internal", "storage", "close_policy_verify.go"),
		filepath.Join("..", "internal", "tzdb", "tzdb.go"),
	} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, filename, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", filename, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.SelectorExpr:
				if ident, ok := node.X.(*ast.Ident); ok && ident.Name == "time" && (node.Sel.Name == "Now" || node.Sel.Name == "LoadLocation") {
					pos := fset.Position(node.Pos())
					t.Errorf("%s:%d calls time.%s(); ClosePolicy must use host-supplied timestamps and pinned internal/tzdb", filename, pos.Line, node.Sel.Name)
				}
			case *ast.Ident:
				if node.Name == "normalizeTxNow" {
					pos := fset.Position(node.Pos())
					t.Errorf("%s:%d references normalizeTxNow (wall-clock fallback); ClosePolicy must require an explicit host timestamp", filename, pos.Line)
				}
			}
			return true
		})
	}
}

func TestClosePolicyJSONDefaultsAndValidation(t *testing.T) {
	t.Run("defaults_applied_when_omitted", func(t *testing.T) {
		raw := `{"reportingTimezone":"America/New_York","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10}`
		var got planning.ClosePolicy
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatalf("Unmarshal default ClosePolicy: %v", err)
		}
		if got.ReportingTimezone != "America/New_York" ||
			got.EarliestEligibleDay != 2 ||
			got.TargetCloseDay != 5 ||
			got.EscalationDay != 10 ||
			!got.RequireFinancialCompleteness ||
			!got.AllowAuthorizedExceptions ||
			got.QuoteMaxAgeDays != 7 ||
			len(got.ExcludedCompletenessDomains) != 0 ||
			len(got.ExcludedCompletenessTargets) != 0 {
			t.Fatalf("unexpected defaulted ClosePolicy: %+v", got)
		}
	})

	t.Run("explicit_false_and_zero_preserved_and_canonical_sorted", func(t *testing.T) {
		raw := `{
			"reportingTimezone": "UTC",
			"earliestEligibleDay": 1,
			"targetCloseDay": 1,
			"escalationDay": 28,
			"requireFinancialCompleteness": false,
			"allowAuthorizedExceptions": false,
			"quoteMaxAgeDays": 0,
			"excludedCompletenessDomains": ["payroll", "budget", "checking_savings", "credit_cards", "brokerage", "retirement", "hsa", "loans"],
			"excludedCompletenessTargets": ["card:card-b", "bank:checking-a"]
		}`
		var got planning.ClosePolicy
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatalf("Unmarshal explicit ClosePolicy: %v", err)
		}
		if got.RequireFinancialCompleteness || got.AllowAuthorizedExceptions || got.QuoteMaxAgeDays != 0 {
			t.Fatalf("explicit false/0 not preserved: %+v", got)
		}
		wantDomains := []string{"brokerage", "budget", "checking_savings", "credit_cards", "hsa", "loans", "payroll", "retirement"}
		if !reflect.DeepEqual(got.ExcludedCompletenessDomains, wantDomains) {
			t.Fatalf("ExcludedCompletenessDomains = %v, want %v", got.ExcludedCompletenessDomains, wantDomains)
		}
		wantTargets := []planning.SourceTargetRef{"bank:checking-a", "card:card-b"}
		if !reflect.DeepEqual(got.ExcludedCompletenessTargets, wantTargets) {
			t.Fatalf("ExcludedCompletenessTargets = %v, want %v", got.ExcludedCompletenessTargets, wantTargets)
		}
	})

	t.Run("rejects_materiality_limits_unknown_fields_and_invalid_bounds", func(t *testing.T) {
		badCases := []struct {
			name string
			raw  string
		}{
			{"materiality_single_rejected", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"restatementSingleMaterialityLimit":{"currency":"USD","amount":"50.00"}}`},
			{"materiality_cumulative_rejected", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"restatementCumulativeMaterialityLimit":{"currency":"USD","amount":"75.00"}}`},
			{"cutoff_time_rejected", `{"reportingTimezone":"UTC","cutoffTime":"23:59","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10}`},
			{"require_standing_auth_rejected", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireStandingAuthorizationForAuto":true}`},
			{"duplicate_key", `{"reportingTimezone":"UTC","reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10}`},
			{"null_optional_bool", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":null}`},
			{"null_optional_quote_age", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"quoteMaxAgeDays":null}`},
			{"null_domain_element", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"excludedCompletenessDomains":[null]}`},
			{"tz_empty", `{"reportingTimezone":"","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10}`},
			{"tz_local_rejected", `{"reportingTimezone":"Local","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10}`},
			{"tz_local_lower_rejected", `{"reportingTimezone":"local","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10}`},
			{"tz_localtime_rejected", `{"reportingTimezone":"localtime","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10}`},
			{"tz_invalid_iana", `{"reportingTimezone":"Mars/Olympus","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10}`},
			{"tz_path_traversal", `{"reportingTimezone":"../UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10}`},
			{"tz_whitespace", `{"reportingTimezone":" UTC ","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10}`},
			{"earliest_day_0", `{"reportingTimezone":"UTC","earliestEligibleDay":0,"targetCloseDay":5,"escalationDay":10}`},
			{"earliest_day_29", `{"reportingTimezone":"UTC","earliestEligibleDay":29,"targetCloseDay":29,"escalationDay":29}`},
			{"target_before_earliest", `{"reportingTimezone":"UTC","earliestEligibleDay":5,"targetCloseDay":4,"escalationDay":10}`},
			{"escalation_before_target", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":10,"escalationDay":9}`},
			{"escalation_day_29", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":10,"escalationDay":29}`},
			{"quote_age_negative", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"quoteMaxAgeDays":-1}`},
			{"quote_age_91", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"quoteMaxAgeDays":91}`},
			{"unknown_domain", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"excludedCompletenessDomains":["investments"]}`},
			{"duplicate_domain", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"excludedCompletenessDomains":["loans","loans"]}`},
			{"invalid_target_ref", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"excludedCompletenessTargets":["not-a-ref"]}`},
			{"duplicate_target_ref", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"excludedCompletenessTargets":["bank:chk","bank:chk"]}`},
			{"secret_in_target_ref", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"excludedCompletenessTargets":["bank:sk_live_0123456789abcdef0123456789"]}`},
			{"pem_key_in_target_ref", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"excludedCompletenessTargets":["bank:-----BEGIN PRIVATE KEY-----"]}`},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				var p planning.ClosePolicy
				err := json.Unmarshal([]byte(tc.raw), &p)
				if !errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("case %s err = %v, want ErrInvalidInput", tc.name, err)
				}
			})
		}
	})

	t.Run("provenance_secret_material_rejected", func(t *testing.T) {
		validPolicy := planning.ClosePolicy{
			ReportingTimezone:            "America/New_York",
			EarliestEligibleDay:          2,
			TargetCloseDay:               5,
			EscalationDay:                10,
			RequireFinancialCompleteness: true,
			AllowAuthorizedExceptions:    true,
			QuoteMaxAgeDays:              7,
		}
		for _, tc := range []struct {
			name string
			req  planning.SaveClosePolicyRequest
		}{
			{
				name: "live_api_key_in_actorEntityId",
				req: planning.SaveClosePolicyRequest{
					Payload:       validPolicy,
					EffectiveAt:   "2026-06-01",
					ActorEntityID: "sk_live_0123456789abcdef0123456789",
				},
			},
			{
				name: "pem_key_in_sourceDocId",
				req: planning.SaveClosePolicyRequest{
					Payload:     validPolicy,
					EffectiveAt: "2026-06-01",
					SourceDocID: "-----BEGIN PRIVATE KEY-----",
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if err := tc.req.Validate(); !errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("expected secret in %s to fail with ErrInvalidInput, got %v", tc.name, err)
				}
			})
		}
	})
}

func TestResolveCloseAsOfDateOfflineTZDataAndCaseF1Boundaries(t *testing.T) {
	nyPolicy := &planning.ClosePolicy{
		ReportingTimezone:            "America/New_York",
		EarliestEligibleDay:          2,
		TargetCloseDay:               5,
		EscalationDay:                10,
		RequireFinancialCompleteness: true,
		AllowAuthorizedExceptions:    true,
		QuoteMaxAgeDays:              7,
	}
	tokyoPolicy := &planning.ClosePolicy{
		ReportingTimezone:            "Asia/Tokyo",
		EarliestEligibleDay:          2,
		TargetCloseDay:               5,
		EscalationDay:                10,
		RequireFinancialCompleteness: true,
		AllowAuthorizedExceptions:    true,
		QuoteMaxAgeDays:              7,
	}
	kolkataPolicy := &planning.ClosePolicy{
		ReportingTimezone:            "Asia/Kolkata",
		EarliestEligibleDay:          2,
		TargetCloseDay:               5,
		EscalationDay:                10,
		RequireFinancialCompleteness: true,
		AllowAuthorizedExceptions:    true,
		QuoteMaxAgeDays:              7,
	}

	cases := []struct {
		name        string
		asOf        string
		asOfInstant string
		policy      *planning.ClosePolicy
		wantAsOf    string
		wantTZ      string
	}{
		// Case F1 America/New_York EDT (UTC-4) boundaries
		{
			name:        "case_f1_ny_edt_before_midnight_local",
			asOfInstant: "2026-06-02T01:30:00Z",
			policy:      nyPolicy,
			wantAsOf:    "2026-06-01",
			wantTZ:      "America/New_York",
		},
		{
			name:        "case_f1_ny_edt_1s_before_midnight_local",
			asOfInstant: "2026-06-02T03:59:59Z",
			policy:      nyPolicy,
			wantAsOf:    "2026-06-01",
			wantTZ:      "America/New_York",
		},
		{
			name:        "case_f1_ny_edt_exact_midnight_local",
			asOfInstant: "2026-06-02T04:00:00Z",
			policy:      nyPolicy,
			wantAsOf:    "2026-06-02",
			wantTZ:      "America/New_York",
		},
		// America/New_York EST (UTC-5) winter boundaries
		{
			name:        "ny_est_winter_before_midnight_local",
			asOfInstant: "2026-01-02T04:59:59Z",
			policy:      nyPolicy,
			wantAsOf:    "2026-01-01",
			wantTZ:      "America/New_York",
		},
		{
			name:        "ny_est_winter_exact_midnight_local",
			asOfInstant: "2026-01-02T05:00:00Z",
			policy:      nyPolicy,
			wantAsOf:    "2026-01-02",
			wantTZ:      "America/New_York",
		},
		// DST spring-forward (2026-03-08) & fall-back (2026-11-01)
		{
			name:        "ny_dst_spring_forward_day",
			asOfInstant: "2026-03-09T03:59:59Z", // now EDT (UTC-4) -> 2026-03-08 23:59:59
			policy:      nyPolicy,
			wantAsOf:    "2026-03-08",
			wantTZ:      "America/New_York",
		},
		{
			name:        "ny_dst_fall_back_day",
			asOfInstant: "2026-11-02T04:30:00Z", // now EST (UTC-5) -> 2026-11-01 23:30:00
			policy:      nyPolicy,
			wantAsOf:    "2026-11-01",
			wantTZ:      "America/New_York",
		},
		// Positive and half-hour offsets + non-Z RFC 3339 offsets
		{
			name:        "asia_tokyo_utc_plus_9",
			asOfInstant: "2026-06-01T15:00:00Z",
			policy:      tokyoPolicy,
			wantAsOf:    "2026-06-02",
			wantTZ:      "Asia/Tokyo",
		},
		{
			name:        "asia_kolkata_utc_plus_530",
			asOfInstant: "2026-06-01T18:30:00Z",
			policy:      kolkataPolicy,
			wantAsOf:    "2026-06-02",
			wantTZ:      "Asia/Kolkata",
		},
		{
			name:        "non_z_offset_converted_to_policy_tz",
			asOfInstant: "2026-06-02T05:30:00+02:00", // 03:30:00Z -> 2026-06-01 23:30 EDT
			policy:      nyPolicy,
			wantAsOf:    "2026-06-01",
			wantTZ:      "America/New_York",
		},
		// Default UTC when policy is nil
		{
			name:        "nil_policy_defaults_to_utc",
			asOfInstant: "2026-06-02T01:30:00Z",
			policy:      nil,
			wantAsOf:    "2026-06-02",
			wantTZ:      "UTC",
		},
		// Direct civil date passthrough
		{
			name:     "direct_as_of_with_policy",
			asOf:     "2026-06-02",
			policy:   nyPolicy,
			wantAsOf: "2026-06-02",
			wantTZ:   "America/New_York",
		},
		{
			name:     "direct_as_of_nil_policy",
			asOf:     "2026-06-02",
			policy:   nil,
			wantAsOf: "2026-06-02",
			wantTZ:   "UTC",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := planning.ResolveCloseAsOfDate(tc.asOf, tc.asOfInstant, tc.policy)
			if err != nil {
				t.Fatalf("ResolveCloseAsOfDate(%q, %q): %v", tc.asOf, tc.asOfInstant, err)
			}
			if got.AsOf != tc.wantAsOf || got.ReportingTimezone != tc.wantTZ {
				t.Fatalf("got %+v, want {AsOf:%q ReportingTimezone:%q}", got, tc.wantAsOf, tc.wantTZ)
			}
		})
	}

	// ResolveCloseInstant parity for Case F1 timestamps
	f1Before, err := planning.ResolveCloseInstant(time.Date(2026, 6, 2, 1, 30, 0, 0, time.UTC), nyPolicy)
	if err != nil || f1Before.AsOf != "2026-06-01" || f1Before.ReportingTimezone != "America/New_York" {
		t.Fatalf("ResolveCloseInstant(F1 before) = (%+v, %v)", f1Before, err)
	}
	f1At, err := planning.ResolveCloseInstant(time.Date(2026, 6, 2, 4, 0, 0, 0, time.UTC), nyPolicy)
	if err != nil || f1At.AsOf != "2026-06-02" || f1At.ReportingTimezone != "America/New_York" {
		t.Fatalf("ResolveCloseInstant(F1 at) = (%+v, %v)", f1At, err)
	}
	if _, err := planning.ResolveCloseInstant(time.Time{}, nyPolicy); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("ResolveCloseInstant(zero) err = %v, want ErrInvalidInput", err)
	}

	// Mutually exclusive & invalid input rejection
	badResolves := []struct {
		name        string
		asOf        string
		asOfInstant string
		policy      *planning.ClosePolicy
	}{
		{"neither_supplied", "", "", nyPolicy},
		{"both_supplied", "2026-06-02", "2026-06-02T04:00:00Z", nyPolicy},
		{"invalid_as_of_calendar", "2026-02-29", "", nyPolicy},
		{"invalid_as_of_instant_no_offset", "", "2026-06-02T04:00:00", nyPolicy},
		{"invalid_as_of_instant_date_only", "", "2026-06-02", nyPolicy},
		{"invalid_policy_tz", "2026-06-02", "", &planning.ClosePolicy{ReportingTimezone: "Local"}},
	}
	for _, tc := range badResolves {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if _, err := planning.ResolveCloseAsOfDate(tc.asOf, tc.asOfInstant, tc.policy); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("ResolveCloseAsOfDate(%s) err = %v, want ErrInvalidInput", tc.name, err)
			}
		})
	}
}

func TestClosePolicyLifecycleAuditLogViewScopeHouseholdStateAndNoC7Drift(t *testing.T) {
	ctx := t.Context()

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var (
				rawStore   household.Store
				sqlitePath string
				err        error
			)
			if backend == "memory" {
				rawStore = memory.New()
			} else {
				requireSQLite(t)
				sqlitePath = filepath.Join(t.TempDir(), "close-policy.sqlite")
				rawStore, err = storage.OpenStore(ctx, sqlitePath)
				if err != nil {
					t.Fatal(err)
				}
			}
			h, err := planning.WithStore(rawStore)
			if err != nil {
				rawStore.Close()
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Seed a clean C7 MonthlyClose for 2026-05 so we can prove ClosePolicy mutations never flip changedSinceClose.
			if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(100000), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(100000), ""); err != nil {
				t.Fatalf("ReconcileMonth: %v", err)
			}
			if _, err := h.CloseMonth(ctx, planning.CloseMonthRequest{Month: "2026-05", AsOf: "2026-06-01"}); err != nil {
				t.Fatalf("CloseMonth: %v", err)
			}

			// Zero-existence-oracle baseline: capture restricted ViewScope AuditLog & ScopeProjectionMeta after CloseMonth and before any ClosePolicy exists.
			restrictedScopes := []planning.ViewScope{
				planning.ViewScopeSpouse,
				planning.ViewScopeExecutor,
				planning.ViewScopeEstateAttorney,
				planning.ViewScopeCPA,
				planning.ViewScopeInsuranceBroker,
			}
			preAuditJSON := make(map[planning.ViewScope][]byte, len(restrictedScopes))
			for _, scope := range restrictedScopes {
				meta, err := planning.NewScopeProjectionMeta(scope)
				if err != nil {
					t.Fatalf("NewScopeProjectionMeta(%s): %v", scope, err)
				}
				if !slices.Contains(meta.PolicyOmittedDomains, "close-policy") {
					t.Fatalf("scope %s missing static close-policy in PolicyOmittedDomains: %v", scope, meta.PolicyOmittedDomains)
				}
				res, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: scope})
				if err != nil {
					t.Fatalf("pre AuditLog(%s): %v", scope, err)
				}
				if slices.Contains(res.CoveredDomains, "close-policy") {
					t.Fatalf("scope %s unexpectedly includes close-policy in CoveredDomains: %v", scope, res.CoveredDomains)
				}
				rawRes, err := json.Marshal(res)
				if err != nil {
					t.Fatal(err)
				}
				preAuditJSON[scope] = rawRes
			}

			// Capture pre-A3 legacy HouseholdState token (closePolicy omitted while empty).
			beforeState, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if beforeState.ClosePolicy.Count != 0 {
				t.Fatalf("initial ClosePolicy.Count = %d, want 0", beforeState.ClosePolicy.Count)
			}
			preA3Token := makePreA3ClosePolicyLegacyStateToken(t, beforeState)
			noDiff, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preA3Token})
			if err != nil {
				t.Fatalf("Changes(pre-A3 token before close-policy write): %v", err)
			}
			if noDiff.FullResyncRequired || len(noDiff.ChangedDomains) != 0 {
				t.Fatalf("expected zero false diffs on pre-A3 token when closePolicy is empty, got %+v", noDiff)
			}

			// 2. Get before create returns ErrNotFound; create with expectedRevision returns ErrNotFound.
			if _, err := h.GetClosePolicy(ctx, planning.GetClosePolicyRequest{}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetClosePolicy(empty) err = %v, want ErrNotFound", err)
			}
			polV1 := planning.ClosePolicy{
				ReportingTimezone:            "America/New_York",
				EarliestEligibleDay:          2,
				TargetCloseDay:               5,
				EscalationDay:                10,
				RequireFinancialCompleteness: true,
				AllowAuthorizedExceptions:    true,
				QuoteMaxAgeDays:              7,
				ExcludedCompletenessDomains:  []string{"payroll", "loans"},
				ExcludedCompletenessTargets:  []planning.SourceTargetRef{"bank:checking-old"},
			}
			edt := time.FixedZone("EDT", -4*3600)
			tRev1 := time.Date(2026, 6, 1, 10, 15, 30, 123456000, edt) // 2026-06-01T14:15:30.123456Z
			tRev2 := time.Date(2026, 6, 15, 11, 0, 0, 0, edt)          // 2026-06-15T15:00:00Z
			tRev3 := time.Date(2026, 7, 1, 8, 5, 6, 789000000, edt)    // 2026-07-01T12:05:06.789Z
			tRev4 := time.Date(2026, 7, 15, 9, 0, 0, 0, time.UTC)      // 2026-07-15T09:00:00Z

			// Zero host recording instant fails closed with zero mutations.
			if _, err := h.SaveClosePolicy(ctx, time.Time{}, planning.SaveClosePolicyRequest{
				Payload:     polV1,
				EffectiveAt: "2026-06-01",
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("SaveClosePolicy(zero time) err = %v, want ErrInvalidInput", err)
			}
			if _, err := h.SaveClosePolicy(ctx, tRev1, planning.SaveClosePolicyRequest{
				Payload:          polV1,
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: planning.RevisionFromInt64(1),
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("create with expectedRevision err = %v, want ErrNotFound", err)
			}

			// 3. Create rev 1 with fixed host clock (assert exact UTC stored & returned timestamp).
			saved1, err := h.SaveClosePolicy(ctx, tRev1, planning.SaveClosePolicyRequest{
				Payload:       polV1,
				EffectiveAt:   "2026-06-01",
				ActorEntityID: "entity:alex",
			})
			if err != nil {
				t.Fatalf("SaveClosePolicy(v1): %v", err)
			}
			if saved1.Revision != planning.RevisionFromInt64(1) || saved1.Status != planning.EnvelopeStatusActive {
				t.Fatalf("unexpected rev1 envelope: %+v", saved1)
			}
			if want := tRev1.UTC().Format(time.RFC3339Nano); saved1.RecordedAt != want {
				t.Fatalf("SaveClosePolicy(v1) RecordedAt = %q, want %q", saved1.RecordedAt, want)
			}
			gotAfterV1, err := h.GetClosePolicy(ctx, planning.GetClosePolicyRequest{})
			if err != nil || gotAfterV1.RecordedAt != tRev1.UTC().Format(time.RFC3339Nano) {
				t.Fatalf("stored v1 RecordedAt = (%q, %v), want %q", gotAfterV1.RecordedAt, err, tRev1.UTC().Format(time.RFC3339Nano))
			}
			if !reflect.DeepEqual(saved1.Payload.ExcludedCompletenessDomains, []string{"loans", "payroll"}) {
				t.Fatalf("excludedCompletenessDomains not sorted: %v", saved1.Payload.ExcludedCompletenessDomains)
			}

			// Duplicate create without expectedRevision -> ErrAlreadyExists; wrong rev -> ErrRevisionConflict.
			if _, err := h.SaveClosePolicy(ctx, tRev1, planning.SaveClosePolicyRequest{
				Payload:     polV1,
				EffectiveAt: "2026-06-01",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
			}
			if _, err := h.SaveClosePolicy(ctx, tRev1, planning.SaveClosePolicyRequest{
				Payload:          polV1,
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: planning.RevisionFromInt64(9),
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale expectedRevision err = %v, want ErrRevisionConflict", err)
			}

			// Idempotent no-op with identical canonical payload & provenance returns rev 1 unchanged (preserving original RecordedAt).
			idem, err := h.SaveClosePolicy(ctx, tRev2, planning.SaveClosePolicyRequest{
				Payload:          polV1,
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: planning.RevisionFromInt64(1),
				ActorEntityID:    "entity:alex",
			})
			if err != nil || idem.Revision != planning.RevisionFromInt64(1) || idem.RecordedAt != saved1.RecordedAt {
				t.Fatalf("idempotent save = (%+v, %v), want rev 1 unchanged with RecordedAt=%q", idem, err, saved1.RecordedAt)
			}

			// 4. Update to rev 2.
			polV2 := planning.ClosePolicy{
				ReportingTimezone:            "America/Chicago",
				EarliestEligibleDay:          3,
				TargetCloseDay:               6,
				EscalationDay:                12,
				RequireFinancialCompleteness: true,
				AllowAuthorizedExceptions:    false,
				QuoteMaxAgeDays:              5,
			}
			saved2, err := h.SaveClosePolicy(ctx, tRev2, planning.SaveClosePolicyRequest{
				Payload:          polV2,
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: planning.RevisionFromInt64(1),
				ActorEntityID:    "entity:alex",
			})
			if err != nil || saved2.Revision != planning.RevisionFromInt64(2) || saved2.RecordedAt != tRev2.UTC().Format(time.RFC3339Nano) {
				t.Fatalf("SaveClosePolicy(v2) = (%+v, %v), want rev 2 with RecordedAt=%q", saved2, err, tRev2.UTC().Format(time.RFC3339Nano))
			}

			// Bi-temporal GetClosePolicy checks.
			gotActive, err := h.GetClosePolicy(ctx, planning.GetClosePolicyRequest{})
			if err != nil || gotActive.Revision != planning.RevisionFromInt64(2) || gotActive.Payload.ReportingTimezone != "America/Chicago" || gotActive.RecordedAt != tRev2.UTC().Format(time.RFC3339Nano) {
				t.Fatalf("GetClosePolicy(active) = (%+v, %v)", gotActive, err)
			}
			gotHist1, err := h.GetClosePolicy(ctx, planning.GetClosePolicyRequest{AsOf: "2026-06-10"})
			if err != nil || gotHist1.Revision != planning.RevisionFromInt64(1) || gotHist1.Payload.ReportingTimezone != "America/New_York" || gotHist1.RecordedAt != tRev1.UTC().Format(time.RFC3339Nano) {
				t.Fatalf("GetClosePolicy(2026-06-10) = (%+v, %v)", gotHist1, err)
			}

			// 5. Archive at rev 2 -> tombstoned rev 3 (zero time fails closed; fixed clock stored verbatim).
			if _, err := h.ArchiveClosePolicy(ctx, time.Time{}, planning.ArchiveClosePolicyRequest{
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: planning.RevisionFromInt64(2),
				ActorEntityID:    "entity:alex",
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("ArchiveClosePolicy(zero time) err = %v, want ErrInvalidInput", err)
			}
			archived, err := h.ArchiveClosePolicy(ctx, tRev3, planning.ArchiveClosePolicyRequest{
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: planning.RevisionFromInt64(2),
				ActorEntityID:    "entity:alex",
			})
			if err != nil || archived.Revision != planning.RevisionFromInt64(3) || archived.Status != planning.EnvelopeStatusTombstoned || archived.RecordedAt != tRev3.UTC().Format(time.RFC3339Nano) {
				t.Fatalf("ArchiveClosePolicy = (%+v, %v), want tombstoned rev 3 with RecordedAt=%q", archived, err, tRev3.UTC().Format(time.RFC3339Nano))
			}
			if _, err := h.GetClosePolicy(ctx, planning.GetClosePolicyRequest{}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetClosePolicy(after archive) err = %v, want ErrNotFound", err)
			}
			gotBeforeArchive, err := h.GetClosePolicy(ctx, planning.GetClosePolicyRequest{AsOf: "2026-06-20"})
			if err != nil || gotBeforeArchive.Revision != planning.RevisionFromInt64(2) {
				t.Fatalf("GetClosePolicy(before archive) = (%+v, %v), want rev 2", gotBeforeArchive, err)
			}
			if _, err := h.GetClosePolicy(ctx, planning.GetClosePolicyRequest{AsOf: "2026-07-05"}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetClosePolicy(after archive asOf) err = %v, want ErrNotFound", err)
			}

			// 6. Re-adopt monotonically -> rev 4.
			readopted, err := h.SaveClosePolicy(ctx, tRev4, planning.SaveClosePolicyRequest{
				Payload:       polV1,
				EffectiveAt:   "2026-07-15",
				ActorEntityID: "entity:alex",
			})
			if err != nil || readopted.Revision != planning.RevisionFromInt64(4) || readopted.Status != planning.EnvelopeStatusActive || readopted.RecordedAt != tRev4.UTC().Format(time.RFC3339Nano) {
				t.Fatalf("re-adopt SaveClosePolicy = (%+v, %v), want active rev 4 with RecordedAt=%q", readopted, err, tRev4.UTC().Format(time.RFC3339Nano))
			}

			// 7. HouseholdState isolation & incremental Changes from pre-A3 token.
			afterState, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "closePolicy", beforeState, afterState)
			if afterState.ClosePolicy.Count != 1 {
				t.Fatalf("afterState.ClosePolicy.Count = %d, want 1", afterState.ClosePolicy.Count)
			}
			diffRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preA3Token})
			if err != nil {
				t.Fatalf("Changes(pre-A3 token after close-policy write): %v", err)
			}
			if diffRes.FullResyncRequired || !reflect.DeepEqual(diffRes.ChangedDomains, []string{"closePolicy"}) {
				t.Fatalf("Changes(pre-A3 token) = %+v, want ChangedDomains=[closePolicy]", diffRes)
			}

			// 8. C7 MonthlyCloseStatus must NOT report changedSinceClose after ClosePolicy create/update/archive/re-adopt.
			closeStatus, err := h.MonthlyCloseStatus(ctx, planning.MonthlyCloseStatusRequest{Month: "2026-05", AsOf: "2026-06-01"})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus: %v", err)
			}
			if closeStatus.Status != planning.MonthlyCloseStatusClosed || closeStatus.ChangedSinceClose || len(closeStatus.ChangedDomainsSinceClose) != 0 {
				t.Fatalf("ClosePolicy writes polluted C7 MonthlyCloseStatus: %+v", closeStatus)
			}

			// 9. AuditLog indexes close-policy under ViewScopeFull, and omits statically across all 5 restricted scopes.
			fullAudit, err := h.AuditLog(ctx, planning.AuditLogRequest{
				ViewScope: planning.ViewScopeFull,
				TargetRef: &planning.AuditLogTargetRef{Domain: "close-policy", KeyParts: []string{"default"}},
			})
			if err != nil {
				t.Fatalf("AuditLog(full, close-policy): %v", err)
			}
			if len(fullAudit.Entries) != 4 {
				t.Fatalf("AuditLog(full, close-policy) len = %d, want 4", len(fullAudit.Entries))
			}
			wantRecorded := []string{
				tRev1.UTC().Format(time.RFC3339Nano),
				tRev2.UTC().Format(time.RFC3339Nano),
				tRev3.UTC().Format(time.RFC3339Nano),
				tRev4.UTC().Format(time.RFC3339Nano),
			}
			for i, want := range wantRecorded {
				if fullAudit.Entries[i].RecordedAt != want {
					t.Fatalf("AuditLog entry %d RecordedAt = %q, want %q", i, fullAudit.Entries[i].RecordedAt, want)
				}
			}
			for _, scope := range restrictedScopes {
				postRes, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: scope})
				if err != nil {
					t.Fatalf("post AuditLog(%s): %v", scope, err)
				}
				for _, entry := range postRes.Entries {
					if entry.TargetRef.Domain == "close-policy" {
						t.Fatalf("scope %s leaked close-policy audit entry: %+v", scope, entry)
					}
				}
				postRaw, err := json.Marshal(postRes)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(preAuditJSON[scope], postRaw) {
					t.Fatalf("scope %s AuditLog changed after ClosePolicy mutations (existence oracle violation):\nbefore=%s\nafter =%s", scope, preAuditJSON[scope], postRaw)
				}
				metaAfter, err := planning.NewScopeProjectionMeta(scope)
				if err != nil {
					t.Fatalf("post NewScopeProjectionMeta(%s): %v", scope, err)
				}
				if !slices.Contains(metaAfter.PolicyOmittedDomains, "close-policy") {
					t.Fatalf("scope %s lost static close-policy in PolicyOmittedDomains", scope)
				}
				directRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
					ViewScope: scope,
					TargetRef: &planning.AuditLogTargetRef{Domain: "close-policy", KeyParts: []string{"default"}},
				})
				if err != nil {
					t.Fatalf("direct targetRef AuditLog(%s, close-policy): %v", scope, err)
				}
				if len(directRes.Entries) != 0 {
					t.Fatalf("direct targetRef AuditLog(%s, close-policy) returned %d entries, want 0", scope, len(directRes.Entries))
				}
			}

			// 9b. Storage VerifyStore accepts all planning-written ClosePolicy current + revision rows.
			if sqlitePath != "" {
				vr, err := storage.VerifyStore(ctx, sqlitePath)
				if err != nil {
					t.Fatalf("VerifyStore after planning ClosePolicy lifecycle: %v", err)
				}
				if vr.Records["close_policy"] != 1 || vr.Records["close_policy_revision"] != 4 {
					t.Fatalf("VerifyStore close_policy counts = (%d, %d), want (1, 4)", vr.Records["close_policy"], vr.Records["close_policy_revision"])
				}
			}

			// 10. Stored future schemaVersion=2 fails closed with ErrUnsupportedSchemaVersion.
			futureEnv := `{"schemaVersion":2,"revision":"5","status":"active","effectiveAt":"2026-08-01","recordedAt":"2026-08-01T12:00:00Z","payload":{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}}`
			futureRow, err := json.Marshal(storage.RevisionRecord{Revision: 5, Envelope: futureEnv})
			if err != nil {
				t.Fatal(err)
			}
			if err := rawStore.Update(ctx, func(w household.Writer) error {
				if err := w.Put(storage.K("closepolicy", "default"), futureRow); err != nil {
					return err
				}
				return w.Put(storage.K("closepolicyrev", "default", storage.FormatRevisionKey(5)), futureRow)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.GetClosePolicy(ctx, planning.GetClosePolicyRequest{}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("GetClosePolicy(active schemaVersion=2) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.GetClosePolicy(ctx, planning.GetClosePolicyRequest{AsOf: "2026-08-05"}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("GetClosePolicy(asOf schemaVersion=2) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
		})
	}
}

func makePreA3ClosePolicyLegacyStateToken(t *testing.T, state planning.HouseholdState) planning.HouseholdState {
	t.Helper()
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "closePolicy")
	delete(m, "standingAuthorizations")
	delete(m, "standingAuthUsages")
	m["digest"] = c11EvidenceOverallDigest(state)
	legacyRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var legacy planning.HouseholdState
	if err := json.Unmarshal(legacyRaw, &legacy); err != nil {
		t.Fatal(err)
	}
	return legacy
}

func TestResolveCloseAsOfDateConflictingHostZoneinfoInFreshProcess(t *testing.T) {
	const childEnv = "PLANFI_CLOSE_POLICY_HOST_ZONEINFO_CHILD"
	if os.Getenv(childEnv) == "1" {
		// Confirm the conflicting host ZONEINFO actually poisons stdlib time.LoadLocation.
		poisonedNY, err := time.LoadLocation("America/New_York")
		if err != nil {
			t.Fatalf("expected poisoned time.LoadLocation(America/New_York) to succeed: %v", err)
		}
		caseF1Before := time.Date(2026, 6, 2, 1, 30, 0, 0, time.UTC)
		if got := caseF1Before.In(poisonedNY).Format(time.DateOnly); got != "2026-06-02" {
			t.Fatalf("poisoned host ZONEINFO did not shift America/New_York to UTC: got %s, want 2026-06-02", got)
		}
		if _, err := time.LoadLocation("localtime"); err != nil {
			t.Fatalf("expected poisoned time.LoadLocation(localtime) to succeed: %v", err)
		}

		// Case F1 must resolve identically from PlanFi's pinned embedded IANA zoneinfo.
		nyPolicy := &planning.ClosePolicy{
			ReportingTimezone:   "America/New_York",
			EarliestEligibleDay: 2,
			TargetCloseDay:      5,
			EscalationDay:       10,
		}
		got1, err := planning.ResolveCloseAsOfDate("", "2026-06-02T01:30:00Z", nyPolicy)
		if err != nil {
			t.Fatalf("ResolveCloseAsOfDate(Case F1 before cutoff): %v", err)
		}
		if got1.AsOf != "2026-06-01" || got1.ReportingTimezone != "America/New_York" {
			t.Fatalf("Case F1 before cutoff = %+v, want {2026-06-01 America/New_York}", got1)
		}
		got2, err := planning.ResolveCloseAsOfDate("", "2026-06-02T04:00:00Z", nyPolicy)
		if err != nil {
			t.Fatalf("ResolveCloseAsOfDate(Case F1 at cutoff): %v", err)
		}
		if got2.AsOf != "2026-06-02" || got2.ReportingTimezone != "America/New_York" {
			t.Fatalf("Case F1 at cutoff = %+v, want {2026-06-02 America/New_York}", got2)
		}
		if _, err := planning.LoadClosePolicyLocation("localtime"); err == nil {
			t.Fatal("LoadClosePolicyLocation(localtime) unexpectedly succeeded under poisoned host ZONEINFO")
		}
		return
	}

	utcBytes, err := tzdb.ReadTZData("UTC")
	if err != nil {
		t.Fatalf("tzdb.ReadTZData(UTC): %v", err)
	}
	poisonDir := t.TempDir()
	nyPath := filepath.Join(poisonDir, "America", "New_York")
	if err := os.MkdirAll(filepath.Dir(nyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nyPath, utcBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(poisonDir, "localtime"), utcBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestResolveCloseAsOfDateConflictingHostZoneinfoInFreshProcess$")
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(key, "ZONEINFO") || key == childEnv {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, childEnv+"=1", "ZONEINFO="+poisonDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fresh-process Case F1 host ZONEINFO isolation failed: %v\n%s", err, string(out))
	}
}

type closePolicyNonClosingStore struct {
	household.Store
}

func (closePolicyNonClosingStore) Close() error { return nil }

func TestClosePolicyTombstoneValidationParityWithReadoption(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)

	validActiveEnv := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}}`
	validActiveRow, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: validActiveEnv})
	if err != nil {
		t.Fatal(err)
	}

	registerMem := func(t *testing.T, suffix string) (string, *memory.Store) {
		t.Helper()
		mem := memory.New()
		raw := "memcp" + t.Name() + suffix
		var clean []byte
		for i := 0; i < len(raw); i++ {
			c := raw[i]
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
				clean = append(clean, c)
			} else if c >= 'A' && c <= 'Z' {
				clean = append(clean, c+('a'-'A'))
			}
		}
		s := string(clean)
		if err := storage.Register(s, func(context.Context, string) (household.Store, error) {
			return closePolicyNonClosingStore{mem}, nil
		}); err != nil {
			t.Fatalf("Register(%s): %v", s, err)
		}
		return s + "://db", mem
	}

	seedTombstone := func(t *testing.T, tombstoneEnv string) (string, *memory.Store) {
		t.Helper()
		target, mem := registerMem(t, "src")
		tombRow, err := json.Marshal(storage.RevisionRecord{Revision: 2, Envelope: tombstoneEnv})
		if err != nil {
			t.Fatal(err)
		}
		if err := mem.Update(ctx, func(w household.Writer) error {
			if err := w.Put(storage.K("closepolicyrev", "default", storage.FormatRevisionKey(1)), validActiveRow); err != nil {
				return err
			}
			return w.Put(storage.K("closepolicyrev", "default", storage.FormatRevisionKey(2)), tombRow)
		}); err != nil {
			t.Fatal(err)
		}
		return target, mem
	}
	_ = t1

	validCases := []struct {
		name string
		env  string
	}{
		{"omitted_payload", `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-07-01","recordedAt":"2026-07-01T12:00:00Z"}`},
		{"null_payload", `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-07-01","recordedAt":"2026-07-01T12:00:00Z","payload":null}`},
		{"empty_object_payload", `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-07-01","recordedAt":"2026-07-01T12:00:00Z","payload":{}}`},
		{"whitespace_empty_object_payload", `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-07-01","recordedAt":"2026-07-01T12:00:00Z","payload":{   }}`},
		{"valid_full_payload", `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-07-01","recordedAt":"2026-07-01T12:00:00Z","payload":{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}}`},
	}

	for _, tc := range validCases {
		t.Run("valid_"+tc.name, func(t *testing.T) {
			srcTarget, mem := seedTombstone(t, tc.env)
			if _, err := storage.VerifyStore(ctx, srcTarget); err != nil {
				t.Fatalf("VerifyStore(%s): %v", tc.name, err)
			}
			dstTarget, _ := registerMem(t, "copy")
			if err := storage.Copy(ctx, srcTarget, dstTarget); err != nil {
				t.Fatalf("Copy(%s): %v", tc.name, err)
			}
			var snapBuf bytes.Buffer
			if _, err := storage.ExportSnapshot(ctx, srcTarget, &snapBuf); err != nil {
				t.Fatalf("ExportSnapshot(%s): %v", tc.name, err)
			}
			snapTarget, _ := registerMem(t, "snap")
			if _, err := storage.ImportSnapshot(ctx, snapTarget, bytes.NewReader(snapBuf.Bytes())); err != nil {
				t.Fatalf("ImportSnapshot(%s): %v", tc.name, err)
			}
			h, err := planning.WithStore(mem)
			if err != nil {
				t.Fatal(err)
			}
			if gotBefore, err := h.GetClosePolicy(ctx, planning.GetClosePolicyRequest{AsOf: "2026-06-15"}); err != nil || gotBefore.Revision != planning.RevisionFromInt64(1) {
				t.Fatalf("GetClosePolicy(AsOf 2026-06-15, %s) = (%+v, %v), want rev 1", tc.name, gotBefore, err)
			}
			if _, err := h.GetClosePolicy(ctx, planning.GetClosePolicyRequest{AsOf: "2026-07-05"}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetClosePolicy(AsOf 2026-07-05, %s) err = %v, want ErrNotFound", tc.name, err)
			}
			readopted, err := h.SaveClosePolicy(ctx, t3, planning.SaveClosePolicyRequest{
				Payload: planning.ClosePolicy{
					ReportingTimezone:            "America/New_York",
					EarliestEligibleDay:          2,
					TargetCloseDay:               5,
					EscalationDay:                10,
					RequireFinancialCompleteness: true,
					AllowAuthorizedExceptions:    true,
					QuoteMaxAgeDays:              7,
				},
				EffectiveAt: "2026-07-15",
			})
			if err != nil || readopted.Revision != planning.RevisionFromInt64(3) {
				t.Fatalf("SaveClosePolicy re-adoption(%s) = (%+v, %v), want rev 3", tc.name, readopted, err)
			}
		})
	}

	invalidCases := []struct {
		name string
		env  string
	}{
		{"unexpected_field", `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-07-01","recordedAt":"2026-07-01T12:00:00Z","payload":{"unexpectedField":true}}`},
		{"materiality_limit_field", `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-07-01","recordedAt":"2026-07-01T12:00:00Z","payload":{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7,"restatementSingleMaterialityLimit":{"currency":"USD","amount":"50.00"}}}`},
		{"invalid_tz_localtime", `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-07-01","recordedAt":"2026-07-01T12:00:00Z","payload":{"reportingTimezone":"localtime","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}}`},
	}

	for _, tc := range invalidCases {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			srcTarget, mem := seedTombstone(t, tc.env)
			if _, err := storage.VerifyStore(ctx, srcTarget); err == nil {
				t.Fatalf("VerifyStore(%s) unexpectedly accepted corrupt nonempty tombstone", tc.name)
			}
			dstTarget, _ := registerMem(t, "copy")
			if err := storage.Copy(ctx, srcTarget, dstTarget); err == nil {
				t.Fatalf("Copy(%s) unexpectedly accepted corrupt nonempty tombstone", tc.name)
			}
			var snapBuf bytes.Buffer
			if _, err := storage.ExportSnapshot(ctx, srcTarget, &snapBuf); err != nil {
				t.Fatalf("ExportSnapshot(%s): %v", tc.name, err)
			}
			snapTarget, _ := registerMem(t, "snap")
			if _, err := storage.ImportSnapshot(ctx, snapTarget, bytes.NewReader(snapBuf.Bytes())); err == nil {
				t.Fatalf("ImportSnapshot(%s) unexpectedly accepted corrupt nonempty tombstone", tc.name)
			}
			h, err := planning.WithStore(mem)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveClosePolicy(ctx, t3, planning.SaveClosePolicyRequest{
				Payload: planning.ClosePolicy{
					ReportingTimezone:            "America/New_York",
					EarliestEligibleDay:          2,
					TargetCloseDay:               5,
					EscalationDay:                10,
					RequireFinancialCompleteness: true,
					AllowAuthorizedExceptions:    true,
					QuoteMaxAgeDays:              7,
				},
				EffectiveAt: "2026-07-15",
			}); err == nil {
				t.Fatalf("SaveClosePolicy re-adoption(%s) unexpectedly succeeded on corrupt nonempty tombstone", tc.name)
			}
		})
	}
}
