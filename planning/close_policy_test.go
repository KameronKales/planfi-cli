package planning_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestClosePolicyZeroTimeNowCallsInSource(t *testing.T) {
	for _, filename := range []string{"close_policy.go", "close_policy_types.go"} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, filename, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", filename, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if ident, ok := sel.X.(*ast.Ident); ok && ident.Name == "time" && sel.Sel.Name == "Now" {
				pos := fset.Position(sel.Pos())
				t.Errorf("%s:%d calls time.Now(); ClosePolicy and ResolveCloseAsOfDate must be zero-clock deterministic", filename, pos.Line)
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
			if _, err := h.SaveClosePolicy(ctx, planning.SaveClosePolicyRequest{
				Payload:          polV1,
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: planning.RevisionFromInt64(1),
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("create with expectedRevision err = %v, want ErrNotFound", err)
			}

			// 3. Create rev 1.
			saved1, err := h.SaveClosePolicy(ctx, planning.SaveClosePolicyRequest{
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
			if !reflect.DeepEqual(saved1.Payload.ExcludedCompletenessDomains, []string{"loans", "payroll"}) {
				t.Fatalf("excludedCompletenessDomains not sorted: %v", saved1.Payload.ExcludedCompletenessDomains)
			}

			// Duplicate create without expectedRevision -> ErrAlreadyExists; wrong rev -> ErrRevisionConflict.
			if _, err := h.SaveClosePolicy(ctx, planning.SaveClosePolicyRequest{
				Payload:     polV1,
				EffectiveAt: "2026-06-01",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
			}
			if _, err := h.SaveClosePolicy(ctx, planning.SaveClosePolicyRequest{
				Payload:          polV1,
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: planning.RevisionFromInt64(9),
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale expectedRevision err = %v, want ErrRevisionConflict", err)
			}

			// Idempotent no-op with identical canonical payload & provenance returns rev 1 unchanged.
			idem, err := h.SaveClosePolicy(ctx, planning.SaveClosePolicyRequest{
				Payload:          polV1,
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: planning.RevisionFromInt64(1),
				ActorEntityID:    "entity:alex",
			})
			if err != nil || idem.Revision != planning.RevisionFromInt64(1) || idem.RecordedAt != saved1.RecordedAt {
				t.Fatalf("idempotent save = (%+v, %v), want rev 1 unchanged", idem, err)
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
			saved2, err := h.SaveClosePolicy(ctx, planning.SaveClosePolicyRequest{
				Payload:          polV2,
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: planning.RevisionFromInt64(1),
				ActorEntityID:    "entity:alex",
			})
			if err != nil || saved2.Revision != planning.RevisionFromInt64(2) {
				t.Fatalf("SaveClosePolicy(v2) = (%+v, %v), want rev 2", saved2, err)
			}

			// Bi-temporal GetClosePolicy checks.
			gotActive, err := h.GetClosePolicy(ctx, planning.GetClosePolicyRequest{})
			if err != nil || gotActive.Revision != planning.RevisionFromInt64(2) || gotActive.Payload.ReportingTimezone != "America/Chicago" {
				t.Fatalf("GetClosePolicy(active) = (%+v, %v)", gotActive, err)
			}
			gotHist1, err := h.GetClosePolicy(ctx, planning.GetClosePolicyRequest{AsOf: "2026-06-10"})
			if err != nil || gotHist1.Revision != planning.RevisionFromInt64(1) || gotHist1.Payload.ReportingTimezone != "America/New_York" {
				t.Fatalf("GetClosePolicy(2026-06-10) = (%+v, %v)", gotHist1, err)
			}

			// 5. Archive at rev 2 -> tombstoned rev 3.
			archived, err := h.ArchiveClosePolicy(ctx, planning.ArchiveClosePolicyRequest{
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: planning.RevisionFromInt64(2),
				ActorEntityID:    "entity:alex",
			})
			if err != nil || archived.Revision != planning.RevisionFromInt64(3) || archived.Status != planning.EnvelopeStatusTombstoned {
				t.Fatalf("ArchiveClosePolicy = (%+v, %v)", archived, err)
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
			readopted, err := h.SaveClosePolicy(ctx, planning.SaveClosePolicyRequest{
				Payload:       polV1,
				EffectiveAt:   "2026-07-15",
				ActorEntityID: "entity:alex",
			})
			if err != nil || readopted.Revision != planning.RevisionFromInt64(4) || readopted.Status != planning.EnvelopeStatusActive {
				t.Fatalf("re-adopt SaveClosePolicy = (%+v, %v), want active rev 4", readopted, err)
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
