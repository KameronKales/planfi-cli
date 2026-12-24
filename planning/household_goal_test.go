package planning

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func openHouseholdGoalTestHousehold(t *testing.T, backend string) *Household {
	t.Helper()
	ctx := t.Context()
	switch backend {
	case "memory":
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore(memory): %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	case "sqlite":
		requireSQLite(t)
		path := filepath.Join(t.TempDir(), "household-goal.sqlite")
		h, err := Open(ctx, path)
		if err != nil {
			t.Fatalf("Open(sqlite): %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	default:
		t.Fatalf("unknown backend %q", backend)
		return nil
	}
}

func countHouseholdGoalRows(t *testing.T, h *Household) (currentCount int, revisionCount int) {
	t.Helper()
	err := h.db.View(t.Context(), func(tx household.Reader) error {
		cur, err := storage.Scan(tx, householdGoalCollection)
		if err != nil {
			return err
		}
		revs, err := storage.Scan(tx, "householdgoalrev")
		if err != nil {
			return err
		}
		currentCount = len(cur)
		revisionCount = len(revs)
		return nil
	})
	if err != nil {
		t.Fatalf("countHouseholdGoalRows: %v", err)
	}
	return currentCount, revisionCount
}

func sampleCRUDHouseholdGoal(id string) HouseholdGoal {
	monthlyContrib := USDFromCents(1500_00)
	retBps := 600
	minAccept := USDFromCents(550000_00)
	return HouseholdGoal{
		ID:                id,
		Name:              "Retirement Nest Egg",
		Category:          GoalCategoryRetirement,
		Status:            GoalStatusActive,
		Priority:          GoalPriorityEssential,
		PriorityRank:      1,
		Cadence:           GoalCadenceOneTime,
		TargetAmount:      KnownBalance(USDFromCents(600000_00)),
		TargetAmountBasis: GoalTargetBasisNominal,
		TargetDate:        "2036-06-30",
		Flexibility: GoalFlexibility{
			AmountFlexibility:   GoalAmountFlexibilityFlexible,
			MinAcceptableAmount: &minAccept,
			TimingFlexibility:   GoalTimingFlexibilityFlexibleYears,
			MaxDelayMonths:      24,
		},
		OwnerEntityIDs:       []string{"person-alex", "person-sam"},
		BeneficiaryEntityIDs: []string{"person-alex", "person-sam"},
		FundingSources: []GoalFundingSource{
			{
				SourceKind:                 GoalFundingSourceInvestmentAccount,
				SourceRef:                  "ira-401k",
				AllocationBps:              10000,
				PlannedMonthlyContribution: &monthlyContrib,
				ExpectedAnnualReturnBps:    &retBps,
			},
		},
		DependsOnGoalIDs: []string{},
		LinkedScenarioID: "baseline-retire",
		Notes:            "Core family retirement objective.",
	}
}

func TestHouseholdGoalCRUDLifecycleOptimisticLockingAndVerify(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openHouseholdGoalTestHousehold(t, backend)

			// Empty store checks.
			if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-retirement"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetHouseholdGoal(empty) err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-retirement", AsOf: "2026-06-30"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetHouseholdGoal(asOf empty) err = %v, want ErrNotFound", err)
			}
			emptyList, err := h.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{})
			if err != nil || emptyList == nil || len(emptyList) != 0 {
				t.Fatalf("ListHouseholdGoals(empty) = (%#v, %v), want non-nil empty slice", emptyList, err)
			}
			if _, err := h.ArchiveHouseholdGoal(ctx, ArchiveHouseholdGoalRequest{
				ID:               "goal-retirement",
				EffectiveAt:      "2026-06-30",
				ExpectedRevision: "1",
			}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("ArchiveHouseholdGoal(empty) err = %v, want ErrNotFound", err)
			}
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          sampleCRUDHouseholdGoal("goal-retirement"),
				EffectiveAt:      "2026-06-30",
				ExpectedRevision: "1",
			}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("SaveHouseholdGoal(first create with expectedRevision) err = %v, want ErrNotFound", err)
			}
			if cur, revs := countHouseholdGoalRows(t, h); cur != 0 || revs != 0 {
				t.Fatalf("failed first create left rows: cur=%d revs=%d", cur, revs)
			}

			// First create with non-canonical ordering/whitespace -> canonicalized at rev 1.
			rawGoal := sampleCRUDHouseholdGoal("goal-retirement")
			rawGoal.Name = "  Retirement Nest Egg  "
			rawGoal.Notes = "  Core family retirement objective.  "
			rawGoal.TargetAmountBasis = "" // defaults to "nominal"
			rawGoal.OwnerEntityIDs = []string{"person-sam", "person-alex"}
			rawGoal.BeneficiaryEntityIDs = []string{"person-sam", "person-alex"}
			rawGoal.DependsOnGoalIDs = nil

			rev1, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:       rawGoal,
				EffectiveAt:   "2026-01-15",
				ActorEntityID: "person-alex",
				SourceDocID:   "doc-ips-2026",
				ProposalID:    "prop-001",
			})
			if err != nil {
				t.Fatalf("SaveHouseholdGoal(create): %v", err)
			}
			if rev1.SchemaVersion != HouseholdGoalSchemaVersion || rev1.Revision != "1" || rev1.Status != EnvelopeStatusActive {
				t.Fatalf("rev1 header = %+v, want schema=1 rev=1 active", rev1)
			}
			if rev1.EffectiveAt != "2026-01-15" || rev1.ActorEntityID != "person-alex" || rev1.SourceDocID != "doc-ips-2026" || rev1.ProposalID != "prop-001" {
				t.Fatalf("rev1 metadata = %+v", rev1)
			}
			if rev1.Payload.Name != "Retirement Nest Egg" || rev1.Payload.Notes != "Core family retirement objective." {
				t.Fatalf("expected trimmed name/notes, got %q / %q", rev1.Payload.Name, rev1.Payload.Notes)
			}
			if rev1.Payload.TargetAmountBasis != GoalTargetBasisNominal {
				t.Fatalf("targetAmountBasis = %q, want nominal", rev1.Payload.TargetAmountBasis)
			}
			if !slices.Equal(rev1.Payload.OwnerEntityIDs, []string{"person-alex", "person-sam"}) {
				t.Fatalf("ownerEntityIds = %v, want sorted", rev1.Payload.OwnerEntityIDs)
			}
			if rev1.Payload.DependsOnGoalIDs == nil || len(rev1.Payload.DependsOnGoalIDs) != 0 {
				t.Fatalf("dependsOnGoalIds = %#v, want non-nil empty slice", rev1.Payload.DependsOnGoalIDs)
			}

			// Duplicate create without expectedRevision -> ErrAlreadyExists, zero mutation.
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:     sampleCRUDHouseholdGoal("goal-retirement"),
				EffectiveAt: "2026-01-15",
			}); !errors.Is(err, ErrAlreadyExists) {
				t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
			}
			if cur, revs := countHouseholdGoalRows(t, h); cur != 1 || revs != 1 {
				t.Fatalf("after duplicate create rows = (%d, %d), want (1, 1)", cur, revs)
			}

			// Guarded idempotent no-op with canonically-equivalent input and matching metadata.
			noopEnv, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          rawGoal,
				EffectiveAt:      "2026-01-15",
				ExpectedRevision: "1",
				ActorEntityID:    "person-alex",
				SourceDocID:      "doc-ips-2026",
				ProposalID:       "prop-001",
			})
			if err != nil {
				t.Fatalf("idempotent save: %v", err)
			}
			if noopEnv.Revision != "1" || noopEnv.RecordedAt != rev1.RecordedAt {
				t.Fatalf("idempotent save mutated envelope: got rev=%s recordedAt=%s, want rev=1 recordedAt=%s", noopEnv.Revision, noopEnv.RecordedAt, rev1.RecordedAt)
			}
			if cur, revs := countHouseholdGoalRows(t, h); cur != 1 || revs != 1 {
				t.Fatalf("idempotent save wrote rows: (%d, %d), want (1, 1)", cur, revs)
			}

			// Metadata-only change (different EffectiveAt) advances revision to 2.
			rev2, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          rev1.Payload,
				EffectiveAt:      "2026-02-01",
				ExpectedRevision: "1",
				ActorEntityID:    "person-alex",
				SourceDocID:      "doc-ips-2026",
				ProposalID:       "prop-001",
			})
			if err != nil {
				t.Fatalf("metadata update: %v", err)
			}
			if rev2.Revision != "2" || rev2.EffectiveAt != "2026-02-01" {
				t.Fatalf("rev2 = %+v, want rev=2 effectiveAt=2026-02-01", rev2)
			}

			// Payload update advances revision to 3.
			updated := rev2.Payload
			updated.TargetAmount = KnownBalance(USDFromCents(650000_00))
			rev3, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          updated,
				EffectiveAt:      "2026-03-15",
				ExpectedRevision: "2",
				ActorEntityID:    "person-sam",
			})
			if err != nil {
				t.Fatalf("payload update: %v", err)
			}
			if rev3.Revision != "3" || rev3.Payload.TargetAmount != KnownBalance(USDFromCents(650000_00)) {
				t.Fatalf("rev3 = %+v, want rev=3 target=650000.00", rev3)
			}

			// Stale expectedRevision on SaveHouseholdGoal -> ErrRevisionConflict, zero mutation.
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          updated,
				EffectiveAt:      "2026-04-01",
				ExpectedRevision: "2",
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("stale save err = %v, want ErrRevisionConflict", err)
			}
			if cur, revs := countHouseholdGoalRows(t, h); cur != 1 || revs != 3 {
				t.Fatalf("stale save mutated rows: (%d, %d), want (1, 3)", cur, revs)
			}

			// Stale expectedRevision on ArchiveHouseholdGoal -> ErrRevisionConflict, zero mutation.
			if _, err := h.ArchiveHouseholdGoal(ctx, ArchiveHouseholdGoalRequest{
				ID:               "goal-retirement",
				EffectiveAt:      "2026-05-01",
				ExpectedRevision: "2",
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("stale archive err = %v, want ErrRevisionConflict", err)
			}
			if cur, revs := countHouseholdGoalRows(t, h); cur != 1 || revs != 3 {
				t.Fatalf("stale archive mutated rows: (%d, %d), want (1, 3)", cur, revs)
			}

			// Verify active state before archive.
			verActive, err := h.Verify(ctx)
			if err != nil {
				t.Fatalf("Verify(active): %v", err)
			}
			if !verActive.Valid || len(verActive.Issues) != 0 {
				t.Fatalf("Verify(active) issues = %+v", verActive.Issues)
			}
			if verActive.Records["household_goal"] != 1 || verActive.Records["household_goal_revision"] != 3 {
				t.Fatalf("Verify(active) records = %+v", verActive.Records)
			}

			// Archive at revision 3 -> tombstoned rev 4.
			archived, err := h.ArchiveHouseholdGoal(ctx, ArchiveHouseholdGoalRequest{
				ID:               "goal-retirement",
				EffectiveAt:      "2026-05-01",
				ExpectedRevision: "3",
				ActorEntityID:    "person-alex",
			})
			if err != nil {
				t.Fatalf("ArchiveHouseholdGoal: %v", err)
			}
			if archived.Revision != "4" || archived.Status != EnvelopeStatusTombstoned || archived.EffectiveAt != "2026-05-01" {
				t.Fatalf("archived = %+v, want rev=4 tombstoned", archived)
			}
			if cur, revs := countHouseholdGoalRows(t, h); cur != 0 || revs != 4 {
				t.Fatalf("after archive rows = (%d, %d), want (0, 4)", cur, revs)
			}
			if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-retirement"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetHouseholdGoal(archived) err = %v, want ErrNotFound", err)
			}
			if _, err := h.ArchiveHouseholdGoal(ctx, ArchiveHouseholdGoalRequest{
				ID:               "goal-retirement",
				EffectiveAt:      "2026-05-02",
				ExpectedRevision: "4",
			}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("double archive err = %v, want ErrNotFound", err)
			}

			// Hidden by default, visible with IncludeArchived=true.
			activeOnly, err := h.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{})
			if err != nil || len(activeOnly) != 0 {
				t.Fatalf("ListHouseholdGoals(active) = (%+v, %v), want empty", activeOnly, err)
			}
			withArch, err := h.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{IncludeArchived: true})
			if err != nil || len(withArch) != 1 || withArch[0].Revision != "4" || withArch[0].Status != EnvelopeStatusTombstoned {
				t.Fatalf("ListHouseholdGoals(includeArchived) = (%+v, %v), want tombstoned rev 4", withArch, err)
			}

			// Verify archived state.
			verArchived, err := h.Verify(ctx)
			if err != nil {
				t.Fatalf("Verify(archived): %v", err)
			}
			if !verArchived.Valid || len(verArchived.Issues) != 0 {
				t.Fatalf("Verify(archived) issues = %+v", verArchived.Issues)
			}
			if verArchived.Records["household_goal"] != 0 || verArchived.Records["household_goal_revision"] != 4 {
				t.Fatalf("Verify(archived) records = %+v", verArchived.Records)
			}

			// Re-adopt after archive: stale expectedRevision fails closed.
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          updated,
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: "3",
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("re-adopt stale rev err = %v, want ErrRevisionConflict", err)
			}

			// Re-adopt with explicit tombstoned revision "4" -> active rev 5.
			rev5, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          updated,
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: "4",
			})
			if err != nil {
				t.Fatalf("re-adopt with expectedRevision=4: %v", err)
			}
			if rev5.Revision != "5" || rev5.Status != EnvelopeStatusActive {
				t.Fatalf("rev5 = %+v, want rev=5 active", rev5)
			}

			// Archive again (rev 6) and re-adopt with omitted expectedRevision -> active rev 7.
			if _, err := h.ArchiveHouseholdGoal(ctx, ArchiveHouseholdGoalRequest{
				ID:               "goal-retirement",
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "5",
			}); err != nil {
				t.Fatalf("second archive: %v", err)
			}
			rev7, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:     updated,
				EffectiveAt: "2026-08-01",
			})
			if err != nil {
				t.Fatalf("re-adopt with omitted expectedRevision: %v", err)
			}
			if rev7.Revision != "7" || rev7.Status != EnvelopeStatusActive {
				t.Fatalf("rev7 = %+v, want rev=7 active", rev7)
			}

			got, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-retirement"})
			if err != nil {
				t.Fatalf("GetHouseholdGoal(re-adopted): %v", err)
			}
			if !reflect.DeepEqual(got, rev7) {
				t.Fatalf("GetHouseholdGoal mismatch:\ngot  %+v\nwant %+v", got, rev7)
			}

			verFinal, err := h.Verify(ctx)
			if err != nil {
				t.Fatalf("Verify(final): %v", err)
			}
			if !verFinal.Valid || len(verFinal.Issues) != 0 {
				t.Fatalf("Verify(final) issues = %+v", verFinal.Issues)
			}
			if verFinal.Records["household_goal"] != 1 || verFinal.Records["household_goal_revision"] != 7 {
				t.Fatalf("Verify(final) records = %+v", verFinal.Records)
			}
		})
	}
}

func TestHouseholdGoalBiTemporalAsOfQueries(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openHouseholdGoalTestHousehold(t, backend)

			g1 := sampleCRUDHouseholdGoal("goal-home")
			g1.Category = GoalCategoryHomePurchase
			g1.TargetAmount = KnownBalance(USDFromCents(100000_00))
			g1.Flexibility.MinAcceptableAmount = nil

			// Rev 1 effective 2026-01-15.
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:     g1,
				EffectiveAt: "2026-01-15",
			}); err != nil {
				t.Fatalf("save rev1: %v", err)
			}

			// Rev 2 effective 2026-03-01 ($120k).
			g2 := g1
			g2.TargetAmount = KnownBalance(USDFromCents(120000_00))
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          g2,
				EffectiveAt:      "2026-03-01",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatalf("save rev2: %v", err)
			}

			// Rev 3 same effectiveAt 2026-03-01 ($125k) — higher revision wins on same date.
			g3 := g2
			g3.TargetAmount = KnownBalance(USDFromCents(125000_00))
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          g3,
				EffectiveAt:      "2026-03-01",
				ExpectedRevision: "2",
			}); err != nil {
				t.Fatalf("save rev3: %v", err)
			}

			// Rev 4 archived effective 2026-05-01.
			if _, err := h.ArchiveHouseholdGoal(ctx, ArchiveHouseholdGoalRequest{
				ID:               "goal-home",
				EffectiveAt:      "2026-05-01",
				ExpectedRevision: "3",
			}); err != nil {
				t.Fatalf("archive rev4: %v", err)
			}

			// Rev 5 re-adopted effective 2026-07-01 ($150k).
			g5 := g3
			g5.TargetAmount = KnownBalance(USDFromCents(150000_00))
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          g5,
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "4",
			}); err != nil {
				t.Fatalf("re-adopt rev5: %v", err)
			}

			// Before first effectiveAt -> ErrNotFound and empty list (even with IncludeArchived).
			if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-home", AsOf: "2026-01-14"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("Get(2026-01-14) err = %v, want ErrNotFound", err)
			}
			beforeList, err := h.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{AsOf: "2026-01-14", IncludeArchived: true})
			if err != nil || len(beforeList) != 0 {
				t.Fatalf("List(2026-01-14, includeArchived) = (%+v, %v), want empty", beforeList, err)
			}

			// As of 2026-02-01 -> rev 1 ($100k).
			envFeb, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-home", AsOf: "2026-02-01"})
			if err != nil {
				t.Fatalf("Get(2026-02-01): %v", err)
			}
			if envFeb.Revision != "1" || envFeb.Payload.TargetAmount != KnownBalance(USDFromCents(100000_00)) {
				t.Fatalf("Get(2026-02-01) = rev %s amount %+v, want rev 1 $100k", envFeb.Revision, envFeb.Payload.TargetAmount)
			}

			// As of 2026-03-01 -> rev 3 ($125k beats rev 2 on same effectiveAt).
			envMar, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-home", AsOf: "2026-03-01"})
			if err != nil {
				t.Fatalf("Get(2026-03-01): %v", err)
			}
			if envMar.Revision != "3" || envMar.Payload.TargetAmount != KnownBalance(USDFromCents(125000_00)) {
				t.Fatalf("Get(2026-03-01) = rev %s amount %+v, want rev 3 $125k", envMar.Revision, envMar.Payload.TargetAmount)
			}

			// As of 2026-06-01 (tombstoned at rev 4): Get returns ErrNotFound, List omits unless IncludeArchived=true.
			if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-home", AsOf: "2026-06-01"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("Get(2026-06-01) err = %v, want ErrNotFound", err)
			}
			listJunActive, err := h.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{AsOf: "2026-06-01"})
			if err != nil || len(listJunActive) != 0 {
				t.Fatalf("List(2026-06-01) = (%+v, %v), want empty", listJunActive, err)
			}
			listJunArch, err := h.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{AsOf: "2026-06-01", IncludeArchived: true})
			if err != nil || len(listJunArch) != 1 || listJunArch[0].Revision != "4" || listJunArch[0].Status != EnvelopeStatusTombstoned {
				t.Fatalf("List(2026-06-01, includeArchived) = (%+v, %v), want rev 4 tombstoned", listJunArch, err)
			}

			// As of 2026-07-01 -> rev 5 active ($150k).
			envJul, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-home", AsOf: "2026-07-01"})
			if err != nil {
				t.Fatalf("Get(2026-07-01): %v", err)
			}
			if envJul.Revision != "5" || envJul.Status != EnvelopeStatusActive || envJul.Payload.TargetAmount != KnownBalance(USDFromCents(150000_00)) {
				t.Fatalf("Get(2026-07-01) = %+v, want rev 5 active $150k", envJul)
			}

			// Bi-temporal asOf combined with priority/status/category/entityId filters:
			// update priority from essential -> important effective 2026-08-01 (rev 6).
			g6 := envJul.Payload
			g6.Priority = GoalPriorityImportant
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          g6,
				EffectiveAt:      "2026-08-01",
				ExpectedRevision: "5",
			}); err != nil {
				t.Fatalf("save rev6 priority change: %v", err)
			}
			if got, err := h.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{
				AsOf:     "2026-07-15",
				Priority: GoalPriorityEssential,
				Category: GoalCategoryHomePurchase,
				EntityID: "person-alex",
			}); err != nil || len(got) != 1 || got[0].Revision != "5" {
				t.Fatalf("List(2026-07-15, essential) = (%+v, %v), want rev 5", got, err)
			}
			if got, err := h.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{
				AsOf:     "2026-08-01",
				Priority: GoalPriorityEssential,
			}); err != nil || len(got) != 0 {
				t.Fatalf("List(2026-08-01, essential) = (%+v, %v), want empty", got, err)
			}
			if got, err := h.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{
				AsOf:     "2026-08-01",
				Priority: GoalPriorityImportant,
				Status:   GoalStatusActive,
			}); err != nil || len(got) != 1 || got[0].Revision != "6" {
				t.Fatalf("List(2026-08-01, important) = (%+v, %v), want rev 6", got, err)
			}
		})
	}
}

func TestHouseholdGoalListFiltersAndDomainVariants(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openHouseholdGoalTestHousehold(t, backend)

			// 1. Unknown-target emergency goal (Balance{Known: false}), owner=person-alex.
			gEmerg := HouseholdGoal{
				ID:                   "goal-z-emergency",
				Name:                 "Emergency Reserve TBD",
				Category:             GoalCategoryEmergencyReserve,
				Status:               GoalStatusActive,
				Priority:             GoalPriorityEssential,
				PriorityRank:         1,
				Cadence:              GoalCadenceOneTime,
				TargetAmount:         Balance{},
				Flexibility:          GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
				OwnerEntityIDs:       []string{"person-alex"},
				BeneficiaryEntityIDs: []string{},
				FundingSources: []GoalFundingSource{
					{SourceKind: GoalFundingSourceBudgetCash, SourceRef: HouseholdGoalBudgetCashRef, AllocationBps: 10000},
				},
				DependsOnGoalIDs: []string{},
			}

			// 2. Recurring college tuition goal (beneficiary=person-maya, owner=person-sam).
			monthlyEdu := USDFromCents(400_00)
			overrideBal := USDFromCents(10000_00)
			gEdu := HouseholdGoal{
				ID:       "goal-a-education",
				Name:     "Maya 4-Year College Tuition",
				Category: GoalCategoryEducation,
				Status:   GoalStatusActive,
				Priority: GoalPriorityImportant,
				Cadence:  GoalCadenceRecurring,
				Recurrence: &GoalRecurrence{
					Frequency:          GoalRecurrenceAnnual,
					OccurrenceCount:    4,
					AnnualInflationBps: 400,
				},
				TargetAmount:         KnownBalance(USDFromCents(25000_00)),
				TargetDate:           "2030-06-30",
				Flexibility:          GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFlexible, TimingFlexibility: GoalTimingFlexibilityFixed},
				OwnerEntityIDs:       []string{"person-sam"},
				BeneficiaryEntityIDs: []string{"person-maya"},
				FundingSources: []GoalFundingSource{
					{
						SourceKind:                 GoalFundingSourceDedicatedCashOverride,
						SourceRef:                  "college-reserve",
						AllocationBps:              10000,
						PlannedMonthlyContribution: &monthlyEdu,
						OverrideBalance:            &overrideBal,
					},
				},
				ManualProgressOverride: &GoalManualProgress{
					Amount: KnownBalance(USDFromCents(12500_00)),
					AsOf:   "2026-06-30",
				},
				DependsOnGoalIDs: []string{"goal-z-emergency"},
			}

			// 3. real_today home goal with targetDateRange, deferred, aspirational.
			gHome := HouseholdGoal{
				ID:                     "goal-m-home",
				Name:                   "Vacation Cabin",
				Category:               GoalCategoryHomePurchase,
				Status:                 GoalStatusDeferred,
				Priority:               GoalPriorityAspirational,
				Cadence:                GoalCadenceOneTime,
				TargetAmount:           KnownBalance(USDFromCents(100000_00)),
				TargetAmountBasis:      GoalTargetBasisRealToday,
				InflationReferenceDate: "2026-06-30",
				TargetDate:             "2031-06-30",
				TargetDateRange:        &GoalDateRange{Earliest: "2030-06-30", Latest: "2032-06-30"},
				Flexibility:            GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityDiscretionary, TimingFlexibility: GoalTimingFlexibilityFlexibleYears, MaxDelayMonths: 24},
				OwnerEntityIDs:         []string{"person-alex", "person-sam"},
				BeneficiaryEntityIDs:   []string{"person-maya"},
				FundingSources:         []GoalFundingSource{},
				DependsOnGoalIDs:       []string{},
			}

			// 4. Superseded goal pointing to goal-a-education (valid supersededByGoalId != id), then archived.
			gOld := HouseholdGoal{
				ID:                   "goal-b-old-edu",
				Name:                 "Legacy College Goal",
				Category:             GoalCategoryEducation,
				Status:               GoalStatusSuperseded,
				SupersededByGoalID:   "goal-a-education",
				Priority:             GoalPriorityImportant,
				Cadence:              GoalCadenceOneTime,
				TargetAmount:         KnownBalance(USDFromCents(80000_00)),
				Flexibility:          GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
				OwnerEntityIDs:       []string{"person-alex"},
				BeneficiaryEntityIDs: []string{"person-maya"},
				FundingSources:       []GoalFundingSource{},
				DependsOnGoalIDs:     []string{},
			}

			// Save in deliberately unsorted ID order.
			for _, g := range []HouseholdGoal{gEmerg, gHome, gOld, gEdu} {
				if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
					Payload:     g,
					EffectiveAt: "2026-06-30",
				}); err != nil {
					t.Fatalf("SaveHouseholdGoal(%s): %v", g.ID, err)
				}
			}

			// Verify Balance{Known: false} round-trip and that changing to Known $0.00 is NOT a no-op.
			gotEmerg, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-z-emergency"})
			if err != nil {
				t.Fatalf("GetHouseholdGoal(goal-z-emergency): %v", err)
			}
			if _, ok := gotEmerg.Payload.TargetAmount.Value(); ok {
				t.Fatalf("expected unknown TargetAmount, got %+v", gotEmerg.Payload.TargetAmount)
			}
			gEmergZero := gotEmerg.Payload
			gEmergZero.TargetAmount = KnownBalance(USDFromCents(0))
			rev2Emerg, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          gEmergZero,
				EffectiveAt:      "2026-06-30",
				ExpectedRevision: "1",
			})
			if err != nil {
				t.Fatalf("update Balance{} -> Known($0): %v", err)
			}
			if amt, ok := rev2Emerg.Payload.TargetAmount.Value(); rev2Emerg.Revision != "2" || !ok || amt.Cents() != 0 {
				t.Fatalf("expected rev 2 Known($0), got %+v", rev2Emerg)
			}
			// Restore back to unknown Balance{} at rev 3 so Verify also checks unknown balance.
			gEmergUnknown := rev2Emerg.Payload
			gEmergUnknown.TargetAmount = Balance{}
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          gEmergUnknown,
				EffectiveAt:      "2026-06-30",
				ExpectedRevision: "2",
			}); err != nil {
				t.Fatalf("restore Balance{Known:false}: %v", err)
			}

			// Verify recurring and real_today fields persisted accurately.
			gotEdu, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-a-education"})
			if err != nil {
				t.Fatalf("GetHouseholdGoal(goal-a-education): %v", err)
			}
			if gotEdu.Payload.Cadence != GoalCadenceRecurring || gotEdu.Payload.Recurrence == nil ||
				gotEdu.Payload.Recurrence.Frequency != GoalRecurrenceAnnual ||
				gotEdu.Payload.Recurrence.OccurrenceCount != 4 ||
				gotEdu.Payload.Recurrence.AnnualInflationBps != 400 {
				t.Fatalf("recurring goal mismatch: %+v", gotEdu.Payload)
			}
			gotHome, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-m-home"})
			if err != nil {
				t.Fatalf("GetHouseholdGoal(goal-m-home): %v", err)
			}
			if gotHome.Payload.TargetAmountBasis != GoalTargetBasisRealToday || gotHome.Payload.InflationReferenceDate != "2026-06-30" {
				t.Fatalf("real_today goal mismatch: %+v", gotHome.Payload)
			}

			// Archive goal-b-old-edu so IncludeArchived can be exercised.
			if _, err := h.ArchiveHouseholdGoal(ctx, ArchiveHouseholdGoalRequest{
				ID:               "goal-b-old-edu",
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatalf("ArchiveHouseholdGoal(goal-b-old-edu): %v", err)
			}

			// Default sort order: ascending by ID, active only.
			listIDs := func(req ListHouseholdGoalsRequest) []string {
				t.Helper()
				items, err := h.ListHouseholdGoals(ctx, req)
				if err != nil {
					t.Fatalf("ListHouseholdGoals(%+v): %v", req, err)
				}
				if items == nil {
					t.Fatalf("ListHouseholdGoals(%+v) returned nil slice", req)
				}
				ids := make([]string, len(items))
				for i, item := range items {
					ids[i] = item.Payload.ID
				}
				return ids
			}

			if got := listIDs(ListHouseholdGoalsRequest{}); !slices.Equal(got, []string{"goal-a-education", "goal-m-home", "goal-z-emergency"}) {
				t.Fatalf("default list = %v", got)
			}
			if got := listIDs(ListHouseholdGoalsRequest{IncludeArchived: true}); !slices.Equal(got, []string{"goal-a-education", "goal-b-old-edu", "goal-m-home", "goal-z-emergency"}) {
				t.Fatalf("includeArchived list = %v", got)
			}
			if got := listIDs(ListHouseholdGoalsRequest{Category: GoalCategoryEducation}); !slices.Equal(got, []string{"goal-a-education"}) {
				t.Fatalf("category=education = %v", got)
			}
			if got := listIDs(ListHouseholdGoalsRequest{Category: GoalCategoryEducation, IncludeArchived: true}); !slices.Equal(got, []string{"goal-a-education", "goal-b-old-edu"}) {
				t.Fatalf("category=education+includeArchived = %v", got)
			}
			if got := listIDs(ListHouseholdGoalsRequest{Status: GoalStatusDeferred}); !slices.Equal(got, []string{"goal-m-home"}) {
				t.Fatalf("status=deferred = %v", got)
			}
			if got := listIDs(ListHouseholdGoalsRequest{Status: GoalStatusSuperseded, IncludeArchived: true}); !slices.Equal(got, []string{"goal-b-old-edu"}) {
				t.Fatalf("status=superseded+includeArchived = %v", got)
			}
			if got := listIDs(ListHouseholdGoalsRequest{Priority: GoalPriorityEssential}); !slices.Equal(got, []string{"goal-z-emergency"}) {
				t.Fatalf("priority=essential = %v", got)
			}
			// entityId matches ownerEntityIds OR beneficiaryEntityIds.
			if got := listIDs(ListHouseholdGoalsRequest{EntityID: "person-maya"}); !slices.Equal(got, []string{"goal-a-education", "goal-m-home"}) {
				t.Fatalf("entityId=person-maya (beneficiary) = %v", got)
			}
			if got := listIDs(ListHouseholdGoalsRequest{EntityID: "person-alex"}); !slices.Equal(got, []string{"goal-m-home", "goal-z-emergency"}) {
				t.Fatalf("entityId=person-alex (owner) = %v", got)
			}
			if got := listIDs(ListHouseholdGoalsRequest{EntityID: "person-sam", Status: GoalStatusActive, Priority: GoalPriorityImportant}); !slices.Equal(got, []string{"goal-a-education"}) {
				t.Fatalf("conjunctive filter = %v", got)
			}
			if got := listIDs(ListHouseholdGoalsRequest{Category: GoalCategoryDebtRepayment}); len(got) != 0 {
				t.Fatalf("zero-match filter = %v, want empty", got)
			}

			// Verify household integrity passes cleanly with all domain variants.
			ver, err := h.Verify(ctx)
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if !ver.Valid || len(ver.Issues) != 0 {
				t.Fatalf("Verify issues = %+v", ver.Issues)
			}
		})
	}
}

func TestHouseholdGoalDependencyCycleAndValidationEnforcement(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openHouseholdGoalTestHousehold(t, backend)

			// 1. Self-referential supersededByGoalId rejected with ErrInvalidInput and zero mutation.
			badSup := sampleCRUDHouseholdGoal("goal-self-sup")
			badSup.Status = GoalStatusSuperseded
			badSup.SupersededByGoalID = "goal-self-sup"
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:     badSup,
				EffectiveAt: "2026-06-30",
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("self supersededByGoalId err = %v, want ErrInvalidInput", err)
			}

			// 2. Self-dependency rejected with ErrInvalidInput and zero mutation.
			badSelfDep := sampleCRUDHouseholdGoal("goal-self-dep")
			badSelfDep.DependsOnGoalIDs = []string{"goal-self-dep"}
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:     badSelfDep,
				EffectiveAt: "2026-06-30",
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("self dependsOnGoalIds err = %v, want ErrInvalidInput", err)
			}
			if cur, revs := countHouseholdGoalRows(t, h); cur != 0 || revs != 0 {
				t.Fatalf("invalid saves left rows: (%d, %d)", cur, revs)
			}

			// 3. 2-node direct cycle on update: A (no deps), B -> A, then update A -> B rejected.
			goalA := sampleCRUDHouseholdGoal("goal-a")
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:     goalA,
				EffectiveAt: "2026-06-30",
			}); err != nil {
				t.Fatalf("save goal-a: %v", err)
			}
			goalB := sampleCRUDHouseholdGoal("goal-b")
			goalB.DependsOnGoalIDs = []string{"goal-a"}
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:     goalB,
				EffectiveAt: "2026-06-30",
			}); err != nil {
				t.Fatalf("save goal-b: %v", err)
			}

			goalACycle := goalA
			goalACycle.DependsOnGoalIDs = []string{"goal-b"}
			_, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          goalACycle,
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
			})
			assertGoalInvalidPointer(t, err, "/payload/dependsOnGoalIds")
			if cur, revs := countHouseholdGoalRows(t, h); cur != 2 || revs != 2 {
				t.Fatalf("2-node cycle mutated rows: (%d, %d), want (2, 2)", cur, revs)
			}

			// 4. 3-node transitive cycle: C -> B -> A, then update A -> C rejected with zero mutation.
			goalC := sampleCRUDHouseholdGoal("goal-c")
			goalC.DependsOnGoalIDs = []string{"goal-b"}
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:     goalC,
				EffectiveAt: "2026-06-30",
			}); err != nil {
				t.Fatalf("save goal-c: %v", err)
			}
			goalA3Cycle := goalA
			goalA3Cycle.DependsOnGoalIDs = []string{"goal-c"}
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          goalA3Cycle,
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("3-node cycle err = %v, want ErrInvalidInput", err)
			}
			if cur, revs := countHouseholdGoalRows(t, h); cur != 3 || revs != 3 {
				t.Fatalf("3-node cycle mutated rows: (%d, %d), want (3, 3)", cur, revs)
			}

			// 5. Acyclic diamond DAG (D -> B, D -> C, C -> B, B -> A) is accepted.
			goalD := sampleCRUDHouseholdGoal("goal-d")
			goalD.DependsOnGoalIDs = []string{"goal-b", "goal-c"}
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:     goalD,
				EffectiveAt: "2026-06-30",
			}); err != nil {
				t.Fatalf("acyclic diamond save goal-d: %v", err)
			}

			// 6. Create-time 2-node cycle (forward ref X -> Y before Y exists, then Y -> X rejected).
			goalX := sampleCRUDHouseholdGoal("goal-x")
			goalX.DependsOnGoalIDs = []string{"goal-y"}
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:     goalX,
				EffectiveAt: "2026-06-30",
			}); err != nil {
				t.Fatalf("save forward-ref goal-x: %v", err)
			}
			goalY := sampleCRUDHouseholdGoal("goal-y")
			goalY.DependsOnGoalIDs = []string{"goal-x"}
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:     goalY,
				EffectiveAt: "2026-06-30",
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("create-time 2-node cycle err = %v, want ErrInvalidInput", err)
			}
			if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-y"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("rejected goal-y should not exist, err = %v", err)
			}

			// 7. Archived goal is excluded from active DAG, and re-adopting it into a cycle is rejected.
			if _, err := h.ArchiveHouseholdGoal(ctx, ArchiveHouseholdGoalRequest{
				ID:               "goal-b",
				EffectiveAt:      "2026-07-02",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatalf("archive goal-b: %v", err)
			}
			// Now goal-a -> goal-b is acyclic because goal-b is archived.
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:          goalACycle,
				EffectiveAt:      "2026-07-03",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatalf("save goal-a -> archived goal-b: %v", err)
			}
			// Re-adopting goal-b with dependsOn=[goal-a] would form A -> B -> A -> rejected!
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:     goalB,
				EffectiveAt: "2026-07-04",
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("re-adopt cycle err = %v, want ErrInvalidInput", err)
			}
			if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-b"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("rejected re-adopt of goal-b should leave it archived, err = %v", err)
			}

			ver, err := h.Verify(ctx)
			if err != nil || !ver.Valid {
				t.Fatalf("Verify after cycle rejections = (%+v, %v), want valid", ver, err)
			}
		})
	}
}

func TestHouseholdGoalFutureSchemaVersionFailsClosed(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openHouseholdGoalTestHousehold(t, backend)

			// Seed a valid v1 goal first.
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload:     sampleCRUDHouseholdGoal("goal-ok"),
				EffectiveAt: "2026-06-30",
			}); err != nil {
				t.Fatalf("SaveHouseholdGoal(goal-ok): %v", err)
			}

			// Inject a future schemaVersion=2 envelope into current and revision collections.
			payloadRaw, err := json.Marshal(sampleCRUDHouseholdGoal("goal-future"))
			if err != nil {
				t.Fatalf("marshal payload: %v", err)
			}
			futureEnvJSON, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 2,
				Revision:      "1",
				Status:        storage.EnvelopeStatusActive,
				EffectiveAt:   "2026-06-30",
				RecordedAt:    time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC).Format(time.RFC3339Nano),
				Payload:       payloadRaw,
			})
			if err != nil {
				t.Fatalf("EncodeEnvelope(v2): %v", err)
			}
			recBytes, err := json.Marshal(storage.RevisionRecord{
				Revision: 1,
				Envelope: string(futureEnvJSON),
			})
			if err != nil {
				t.Fatalf("marshal RevisionRecord: %v", err)
			}
			if err := h.db.Update(ctx, func(tx household.Writer) error {
				if err := tx.Put(storage.K(householdGoalCollection, "goal-future"), recBytes); err != nil {
					return err
				}
				return tx.Put(household.Key{
					Collection: householdGoalRevisionCollection,
					Parts:      []string{"goal-future", storage.FormatRevisionKey(1)},
				}, recBytes)
			}); err != nil {
				t.Fatalf("inject v2 row: %v", err)
			}

			if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-future"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("Get(current v2) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-future", AsOf: "2026-06-30"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("Get(asOf v2) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("List(active v2) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{IncludeArchived: true}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("List(includeArchived v2) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{AsOf: "2026-06-30"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("List(asOf v2) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
		})
	}
}

func TestHouseholdGoalTransactionalHelpers(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 6, 30, 15, 0, 0, 0, time.UTC)

	// Nil reader/writer checks.
	if _, err := saveHouseholdGoalTx(nil, now, SaveHouseholdGoalRequest{Payload: sampleCRUDHouseholdGoal("g1"), EffectiveAt: "2026-06-30"}); !errors.Is(err, contractjson.ErrInvalidInput) {
		t.Fatalf("saveHouseholdGoalTx(nil) err = %v, want ErrInvalidInput", err)
	}
	if _, err := getHouseholdGoalTx(nil, GetHouseholdGoalRequest{ID: "g1"}); !errors.Is(err, contractjson.ErrInvalidInput) {
		t.Fatalf("getHouseholdGoalTx(nil) err = %v, want ErrInvalidInput", err)
	}
	if _, err := listHouseholdGoalsTx(nil, ListHouseholdGoalsRequest{}); !errors.Is(err, contractjson.ErrInvalidInput) {
		t.Fatalf("listHouseholdGoalsTx(nil) err = %v, want ErrInvalidInput", err)
	}
	if _, err := archiveHouseholdGoalTx(nil, now, ArchiveHouseholdGoalRequest{ID: "g1", EffectiveAt: "2026-06-30", ExpectedRevision: "1"}); !errors.Is(err, contractjson.ErrInvalidInput) {
		t.Fatalf("archiveHouseholdGoalTx(nil) err = %v, want ErrInvalidInput", err)
	}

	h := openHouseholdGoalTestHousehold(t, "sqlite")

	// Atomic multi-step composition inside a single Update transaction.
	err := h.db.Update(ctx, func(tx household.Writer) error {
		saved, err := saveHouseholdGoalTx(tx, now, SaveHouseholdGoalRequest{
			Payload:     sampleCRUDHouseholdGoal("goal-tx-1"),
			EffectiveAt: "2026-06-30",
		})
		if err != nil {
			return err
		}
		got, err := getHouseholdGoalTx(tx, GetHouseholdGoalRequest{ID: "goal-tx-1"})
		if err != nil {
			return err
		}
		if got.Revision != saved.Revision || got.Payload.ID != "goal-tx-1" {
			t.Fatalf("getHouseholdGoalTx mismatch: %+v", got)
		}
		listed, err := listHouseholdGoalsTx(tx, ListHouseholdGoalsRequest{Category: GoalCategoryRetirement})
		if err != nil {
			return err
		}
		if len(listed) != 1 || listed[0].Payload.ID != "goal-tx-1" {
			t.Fatalf("listHouseholdGoalsTx = %+v, want 1 item", listed)
		}
		archived, err := archiveHouseholdGoalTx(tx, now.Add(time.Second), ArchiveHouseholdGoalRequest{
			ID:               "goal-tx-1",
			EffectiveAt:      "2026-07-01",
			ExpectedRevision: "1",
		})
		if err != nil {
			return err
		}
		if archived.Status != EnvelopeStatusTombstoned || archived.Revision != "2" {
			t.Fatalf("archiveHouseholdGoalTx = %+v, want tombstoned rev 2", archived)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("atomic tx helpers: %v", err)
	}

	// Verify transaction rollback leaves zero partial rows when a later step fails.
	sentinelErr := errors.New("abort transaction")
	err = h.db.Update(ctx, func(tx household.Writer) error {
		if _, err := saveHouseholdGoalTx(tx, now, SaveHouseholdGoalRequest{
			Payload:     sampleCRUDHouseholdGoal("goal-tx-rollback"),
			EffectiveAt: "2026-06-30",
		}); err != nil {
			return err
		}
		return sentinelErr
	})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("expected sentinelErr, got %v", err)
	}
	if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-tx-rollback"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rolled-back goal should not exist, err = %v", err)
	}
}

func TestHouseholdGoalInvalidRequestsAndBackendParity(t *testing.T) {
	ctx := t.Context()

	// Invalid request validation fails closed before touching storage.
	h := openHouseholdGoalTestHousehold(t, "memory")
	badSecret := sampleCRUDHouseholdGoal("goal-secret")
	badSecret.Notes = "seed phrase: abandon ability able about above absent absorb abstract absurd abuse access accident"
	if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
		Payload:     badSecret,
		EffectiveAt: "2026-06-30",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("SaveHouseholdGoal(BIP-39 notes) err = %v, want ErrInvalidInput", err)
	}
	if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "-bad-id"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetHouseholdGoal(bad id) err = %v, want ErrInvalidInput", err)
	}
	if _, err := h.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-ok", AsOf: "2026-02-30"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetHouseholdGoal(bad asOf) err = %v, want ErrInvalidInput", err)
	}
	if _, err := h.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{Category: "invalid"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ListHouseholdGoals(bad category) err = %v, want ErrInvalidInput", err)
	}
	if _, err := h.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{AsOf: "not-a-date"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ListHouseholdGoals(bad asOf) err = %v, want ErrInvalidInput", err)
	}
	if _, err := h.ArchiveHouseholdGoal(ctx, ArchiveHouseholdGoalRequest{
		ID:               "goal-ok",
		EffectiveAt:      "2026-06-30",
		ExpectedRevision: "0",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ArchiveHouseholdGoal(bad revision) err = %v, want ErrInvalidInput", err)
	}
	if cur, revs := countHouseholdGoalRows(t, h); cur != 0 || revs != 0 {
		t.Fatalf("invalid requests mutated rows: (%d, %d)", cur, revs)
	}

	// Exact memory vs SQLite parity across identical CRUD, asOf, filter, and archive sequence.
	runSeq := func(backend string) ([]VersionedEnvelope[HouseholdGoal], VersionedEnvelope[HouseholdGoal], []VersionedEnvelope[HouseholdGoal]) {
		store := openHouseholdGoalTestHousehold(t, backend)
		g1 := sampleCRUDHouseholdGoal("goal-retire")
		g2 := sampleCRUDHouseholdGoal("goal-college")
		g2.Category = GoalCategoryEducation
		g2.Priority = GoalPriorityImportant
		g2.DependsOnGoalIDs = []string{"goal-retire"}

		if _, err := store.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{Payload: g1, EffectiveAt: "2026-01-10"}); err != nil {
			t.Fatalf("%s save g1: %v", backend, err)
		}
		if _, err := store.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{Payload: g2, EffectiveAt: "2026-02-10"}); err != nil {
			t.Fatalf("%s save g2: %v", backend, err)
		}
		g1v2 := g1
		g1v2.TargetAmount = KnownBalance(USDFromCents(700000_00))
		if _, err := store.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{Payload: g1v2, EffectiveAt: "2026-03-10", ExpectedRevision: "1"}); err != nil {
			t.Fatalf("%s update g1: %v", backend, err)
		}
		if _, err := store.ArchiveHouseholdGoal(ctx, ArchiveHouseholdGoalRequest{ID: "goal-college", EffectiveAt: "2026-04-10", ExpectedRevision: "1"}); err != nil {
			t.Fatalf("%s archive g2: %v", backend, err)
		}

		all, err := store.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{IncludeArchived: true})
		if err != nil {
			t.Fatalf("%s list all: %v", backend, err)
		}
		asOfGet, err := store.GetHouseholdGoal(ctx, GetHouseholdGoalRequest{ID: "goal-retire", AsOf: "2026-02-01"})
		if err != nil {
			t.Fatalf("%s get asOf: %v", backend, err)
		}
		asOfList, err := store.ListHouseholdGoals(ctx, ListHouseholdGoalsRequest{AsOf: "2026-03-15"})
		if err != nil {
			t.Fatalf("%s list asOf: %v", backend, err)
		}

		zeroRecordedAt := func(items []VersionedEnvelope[HouseholdGoal]) []VersionedEnvelope[HouseholdGoal] {
			out := slices.Clone(items)
			for i := range out {
				out[i].RecordedAt = ""
			}
			return out
		}
		asOfGet.RecordedAt = ""
		return zeroRecordedAt(all), asOfGet, zeroRecordedAt(asOfList)
	}

	memAll, memGet, memAsOf := runSeq("memory")
	sqlAll, sqlGet, sqlAsOf := runSeq("sqlite")
	if !reflect.DeepEqual(memAll, sqlAll) {
		t.Fatalf("memory vs sqlite List(IncludeArchived) mismatch:\nmem: %+v\nsql: %+v", memAll, sqlAll)
	}
	if !reflect.DeepEqual(memGet, sqlGet) {
		t.Fatalf("memory vs sqlite Get(AsOf) mismatch:\nmem: %+v\nsql: %+v", memGet, sqlGet)
	}
	if !reflect.DeepEqual(memAsOf, sqlAsOf) {
		t.Fatalf("memory vs sqlite List(AsOf) mismatch:\nmem: %+v\nsql: %+v", memAsOf, sqlAsOf)
	}
}
