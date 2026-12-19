package planning

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func openDecisionRecordTestHousehold(t *testing.T, backend string) *Household {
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
		path := filepath.Join(t.TempDir(), "decision-record.sqlite")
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

func seedDecisionTestEntities(t *testing.T, h *Household, ids ...string) {
	t.Helper()
	ctx := t.Context()
	for _, id := range ids {
		if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
			Payload: HouseholdEntity{
				ID:          id,
				Kind:        HouseholdEntityPerson,
				DisplayName: "Entity " + id,
			},
			EffectiveAt: "2026-01-01",
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity(%s): %v", id, err)
		}
	}
}

func countDecisionRecordRows(t *testing.T, h *Household) (currentCount int, revisionCount int) {
	t.Helper()
	err := h.db.View(t.Context(), func(tx household.Reader) error {
		cur, err := storage.Scan(tx, decisionRecordCollection)
		if err != nil {
			return err
		}
		revs, err := storage.Scan(tx, "decisionrecordrev")
		if err != nil {
			return err
		}
		currentCount = len(cur)
		revisionCount = len(revs)
		return nil
	})
	if err != nil {
		t.Fatalf("countDecisionRecordRows: %v", err)
	}
	return currentCount, revisionCount
}

func TestDecisionRecordCRUDLifecycleAndOptimisticLocking(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openDecisionRecordTestHousehold(t, backend)
			seedDecisionTestEntities(t, h, "person-alex", "person-sam")

			// Empty store checks.
			if _, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: "dec-2026-07-auto-invest"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetDecisionRecord(empty) err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: "dec-2026-07-auto-invest", AsOf: "2026-07-01"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetDecisionRecord(asOf empty) err = %v, want ErrNotFound", err)
			}
			emptyList, err := h.ListDecisionRecords(ctx, ListDecisionRecordsRequest{})
			if err != nil || emptyList == nil || len(emptyList) != 0 {
				t.Fatalf("ListDecisionRecords(empty) = (%#v, %v), want non-nil empty slice", emptyList, err)
			}
			if _, err := h.ArchiveDecisionRecord(ctx, ArchiveDecisionRecordRequest{
				ID:               "dec-2026-07-auto-invest",
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
			}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("ArchiveDecisionRecord(empty) err = %v, want ErrNotFound", err)
			}
			if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          sampleApprovedDecisionRecord(),
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
			}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("SaveDecisionRecord(first create with expectedRevision) err = %v, want ErrNotFound", err)
			}
			if cur, revs := countDecisionRecordRows(t, h); cur != 0 || revs != 0 {
				t.Fatalf("failed first create left rows: cur=%d revs=%d", cur, revs)
			}

			// First create (omitted expectedRevision) -> rev 1 active with canonicalized ApprovedBy, trimmed text, and default matchMode.
			initial := sampleApprovedDecisionRecord()
			initial.Title = "  " + initial.Title + "  "
			initial.Summary = " " + initial.Summary + " "
			initial.Rationale = " " + initial.Rationale + " "
			initial.Alternatives[0].Title = "  Hold extra cash in HYSA  "
			initial.ApprovedBy = []string{"person-sam", "person-alex"}
			rev1, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:       initial,
				EffectiveAt:   "2026-07-01",
				ActorEntityID: "person-alex",
				SourceDocID:   "doc-minutes-2026-q3",
				ProposalID:    "prop-001",
			})
			if err != nil {
				t.Fatalf("SaveDecisionRecord(create): %v", err)
			}
			if rev1.SchemaVersion != DecisionRecordSchemaVersion || rev1.Revision != "1" || rev1.Status != EnvelopeStatusActive {
				t.Fatalf("unexpected rev1 header: %+v", rev1)
			}
			if rev1.EffectiveAt != "2026-07-01" || rev1.ActorEntityID != "person-alex" || rev1.SourceDocID != "doc-minutes-2026-q3" || rev1.ProposalID != "prop-001" {
				t.Fatalf("unexpected rev1 provenance: %+v", rev1)
			}
			if !slices.Equal(rev1.Payload.ApprovedBy, []string{"person-alex", "person-sam"}) {
				t.Fatalf("approvedBy not sorted ascending: %v", rev1.Payload.ApprovedBy)
			}
			if rev1.Payload.VerificationRule == nil || rev1.Payload.VerificationRule.MatchMode != DecisionVerificationMatchSingle {
				t.Fatalf("verificationRule matchMode not defaulted to single: %+v", rev1.Payload.VerificationRule)
			}
			if rev1.Payload.Title != sampleApprovedDecisionRecord().Title {
				t.Fatalf("title not trimmed: %q", rev1.Payload.Title)
			}

			got1, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: initial.ID})
			if err != nil || !reflect.DeepEqual(got1, rev1) {
				t.Fatalf("GetDecisionRecord() = (%+v, %v), want %+v", got1, err, rev1)
			}

			// Replace active without expectedRevision -> ErrAlreadyExists.
			if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:     sampleApprovedDecisionRecord(),
				EffectiveAt: "2026-07-02",
			}); !errors.Is(err, ErrAlreadyExists) {
				t.Fatalf("SaveDecisionRecord(active, empty expectedRevision) err = %v, want ErrAlreadyExists", err)
			}

			// Replace active with stale expectedRevision -> ErrRevisionConflict with 0 rows appended.
			if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          sampleApprovedDecisionRecord(),
				EffectiveAt:      "2026-07-02",
				ExpectedRevision: "2",
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("SaveDecisionRecord(active, stale expectedRevision) err = %v, want ErrRevisionConflict", err)
			}
			if cur, revs := countDecisionRecordRows(t, h); cur != 1 || revs != 1 {
				t.Fatalf("conflict write mutated store: cur=%d revs=%d", cur, revs)
			}

			// Guarded idempotent no-op: different input ordering + whitespace that canonicalize identically.
			noopPayload := sampleApprovedDecisionRecord()
			noopPayload.ApprovedBy = []string{"person-alex", "person-sam"}
			noopPayload.VerificationRule.MatchMode = DecisionVerificationMatchSingle
			noopPayload.Alternatives[0].Summary = "  " + noopPayload.Alternatives[0].Summary + "  "
			noopEnv, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          noopPayload,
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
				ActorEntityID:    "person-alex",
				SourceDocID:      "doc-minutes-2026-q3",
				ProposalID:       "prop-001",
			})
			if err != nil || !reflect.DeepEqual(noopEnv, rev1) {
				t.Fatalf("guarded no-op = (%+v, %v), want %+v", noopEnv, err, rev1)
			}
			if cur, revs := countDecisionRecordRows(t, h); cur != 1 || revs != 1 {
				t.Fatalf("guarded no-op appended rows: cur=%d revs=%d", cur, revs)
			}

			// Changing each individual envelope metadata field writes a new revision.
			rev2, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          noopPayload,
				EffectiveAt:      "2026-07-05",
				ExpectedRevision: "1",
				ActorEntityID:    "person-alex",
				SourceDocID:      "doc-minutes-2026-q3",
				ProposalID:       "prop-001",
			})
			if err != nil || rev2.Revision != "2" || rev2.EffectiveAt != "2026-07-05" {
				t.Fatalf("EffectiveAt update = (%+v, %v), want rev 2", rev2, err)
			}
			rev3, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          noopPayload,
				EffectiveAt:      "2026-07-05",
				ExpectedRevision: "2",
				ActorEntityID:    "person-sam",
				SourceDocID:      "doc-minutes-2026-q3",
				ProposalID:       "prop-001",
			})
			if err != nil || rev3.Revision != "3" || rev3.ActorEntityID != "person-sam" {
				t.Fatalf("ActorEntityID update = (%+v, %v), want rev 3", rev3, err)
			}
			rev4, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          noopPayload,
				EffectiveAt:      "2026-07-05",
				ExpectedRevision: "3",
				ActorEntityID:    "person-sam",
				SourceDocID:      "doc-minutes-2026-q3-v2",
				ProposalID:       "prop-001",
			})
			if err != nil || rev4.Revision != "4" || rev4.SourceDocID != "doc-minutes-2026-q3-v2" {
				t.Fatalf("SourceDocID update = (%+v, %v), want rev 4", rev4, err)
			}
			rev5, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          noopPayload,
				EffectiveAt:      "2026-07-05",
				ExpectedRevision: "4",
				ActorEntityID:    "person-sam",
				SourceDocID:      "doc-minutes-2026-q3-v2",
				ProposalID:       "prop-002",
			})
			if err != nil || rev5.Revision != "5" || rev5.ProposalID != "prop-002" {
				t.Fatalf("ProposalID update = (%+v, %v), want rev 5", rev5, err)
			}

			// Payload update transitioning approved -> verified with verifiedAt.
			verifiedPayload := sampleApprovedDecisionRecord()
			verifiedPayload.Status = DecisionStatusVerified
			verifiedPayload.VerifiedAt = "2026-07-20"
			verifiedPayload.Alternatives = nil
			rev6, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          verifiedPayload,
				EffectiveAt:      "2026-07-20",
				ExpectedRevision: "5",
			})
			if err != nil || rev6.Revision != "6" || rev6.Payload.Status != DecisionStatusVerified || rev6.Payload.VerifiedAt != "2026-07-20" {
				t.Fatalf("verified update = (%+v, %v), want rev 6 verified", rev6, err)
			}
			if rev6.Payload.Alternatives == nil || len(rev6.Payload.Alternatives) != 0 {
				t.Fatalf("expected non-nil empty Alternatives, got %#v", rev6.Payload.Alternatives)
			}
			assertStoreVerified(t, h)

			// Archive with missing expectedRevision -> ErrInvalidInput at /expectedRevision.
			if _, err := h.ArchiveDecisionRecord(ctx, ArchiveDecisionRecordRequest{
				ID:          initial.ID,
				EffectiveAt: "2026-08-01",
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("ArchiveDecisionRecord(missing expectedRevision) err = %v, want ErrInvalidInput", err)
			} else if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/expectedRevision" {
				t.Fatalf("ArchiveDecisionRecord(missing expectedRevision) ptr = (%q, %v), want /expectedRevision", ptr, ok)
			}

			// Archive with stale expectedRevision -> ErrRevisionConflict.
			if _, err := h.ArchiveDecisionRecord(ctx, ArchiveDecisionRecordRequest{
				ID:               initial.ID,
				EffectiveAt:      "2026-08-01",
				ExpectedRevision: "5",
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("ArchiveDecisionRecord(stale) err = %v, want ErrRevisionConflict", err)
			}

			// Archive active rev 6 -> tombstone rev 7, active row deleted, history preserved.
			tomb7, err := h.ArchiveDecisionRecord(ctx, ArchiveDecisionRecordRequest{
				ID:               initial.ID,
				EffectiveAt:      "2026-08-01",
				ExpectedRevision: "6",
				ActorEntityID:    "person-alex",
				SourceDocID:      "doc-archive-memo",
				ProposalID:       "prop-archive",
			})
			if err != nil {
				t.Fatalf("ArchiveDecisionRecord: %v", err)
			}
			if tomb7.Revision != "7" || tomb7.Status != EnvelopeStatusTombstoned || tomb7.EffectiveAt != "2026-08-01" {
				t.Fatalf("unexpected tombstone envelope: %+v", tomb7)
			}
			if tomb7.Payload.Status != DecisionStatusVerified || tomb7.Payload.VerifiedAt != "2026-07-20" {
				t.Fatalf("tombstone should carry archived payload, got %+v", tomb7.Payload)
			}
			if cur, revs := countDecisionRecordRows(t, h); cur != 0 || revs != 7 {
				t.Fatalf("after archive rows: cur=%d revs=%d, want cur=0 revs=7", cur, revs)
			}
			if _, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: initial.ID}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetDecisionRecord(archived) err = %v, want ErrNotFound", err)
			}
			if _, err := h.ArchiveDecisionRecord(ctx, ArchiveDecisionRecordRequest{
				ID:               initial.ID,
				EffectiveAt:      "2026-08-02",
				ExpectedRevision: "7",
			}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("ArchiveDecisionRecord(already archived) err = %v, want ErrNotFound", err)
			}
			assertStoreVerified(t, h)

			// Re-adopt after archive with mismatched expectedRevision -> ErrRevisionConflict.
			for _, badRev := range []Revision{"1", "6", "8", "99"} {
				if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
					Payload:          sampleApprovedDecisionRecord(),
					EffectiveAt:      "2026-09-01",
					ExpectedRevision: badRev,
				}); !errors.Is(err, ErrRevisionConflict) {
					t.Fatalf("re-adopt with expectedRevision %q err = %v, want ErrRevisionConflict", badRev, err)
				}
			}
			if cur, revs := countDecisionRecordRows(t, h); cur != 0 || revs != 7 {
				t.Fatalf("failed re-adopt mutated rows: cur=%d revs=%d", cur, revs)
			}

			// Re-adopt after archive with omitted expectedRevision -> writes active rev 8 preserving 1..7.
			rev8, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:     sampleApprovedDecisionRecord(),
				EffectiveAt: "2026-09-01",
			})
			if err != nil || rev8.Revision != "8" || rev8.Status != EnvelopeStatusActive {
				t.Fatalf("re-adopt (omitted expectedRevision) = (%+v, %v), want rev 8 active", rev8, err)
			}
			if cur, revs := countDecisionRecordRows(t, h); cur != 1 || revs != 8 {
				t.Fatalf("after re-adopt rev 8 rows: cur=%d revs=%d, want cur=1 revs=8", cur, revs)
			}
			assertStoreVerified(t, h)

			// Archive rev 8 -> tombstone rev 9, then re-adopt with explicit expectedRevision == "9" -> active rev 10.
			tomb9, err := h.ArchiveDecisionRecord(ctx, ArchiveDecisionRecordRequest{
				ID:               initial.ID,
				EffectiveAt:      "2026-10-01",
				ExpectedRevision: "8",
			})
			if err != nil || tomb9.Revision != "9" {
				t.Fatalf("ArchiveDecisionRecord(rev 8) = (%+v, %v), want rev 9", tomb9, err)
			}
			rev10, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          sampleApprovedDecisionRecord(),
				EffectiveAt:      "2026-10-01",
				ExpectedRevision: "9",
			})
			if err != nil || rev10.Revision != "10" || rev10.Status != EnvelopeStatusActive {
				t.Fatalf("re-adopt (expectedRevision=9) = (%+v, %v), want rev 10 active", rev10, err)
			}
			if cur, revs := countDecisionRecordRows(t, h); cur != 1 || revs != 10 {
				t.Fatalf("after re-adopt rev 10 rows: cur=%d revs=%d, want cur=1 revs=10", cur, revs)
			}
			got10, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: initial.ID})
			if err != nil || !reflect.DeepEqual(got10, rev10) {
				t.Fatalf("GetDecisionRecord after re-adopt = (%+v, %v), want %+v", got10, err, rev10)
			}
			assertStoreVerified(t, h)
		})
	}
}

func TestDecisionRecordApprovedByEntityValidationAndArchivalAllowance(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openDecisionRecordTestHousehold(t, backend)

			// Proposed/deferred/rejected decisions with empty approvedBy succeed even with zero HouseholdEntities.
			proposed := DecisionRecord{
				ID:             "dec-proposed-empty",
				Title:          "Evaluate Roth conversion ladder",
				Status:         DecisionStatusProposed,
				Category:       DecisionCategoryTax,
				SnapshotDigest: testDecisionSnapshotDigest,
				Summary:        "Draft proposal awaiting joint review.",
				Rationale:      "Bracket headroom may open after bonus vests.",
			}
			propEnv, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:     proposed,
				EffectiveAt: "2026-06-01",
			})
			if err != nil || propEnv.Revision != "1" || len(propEnv.Payload.ApprovedBy) != 0 {
				t.Fatalf("SaveDecisionRecord(proposed empty approvedBy) = (%+v, %v)", propEnv, err)
			}

			// Seed active entities person-alex, person-sam, plus archived entity person-archived.
			seedDecisionTestEntities(t, h, "person-alex", "person-sam", "person-archived")
			if _, err := h.ArchiveHouseholdEntity(ctx, ArchiveHouseholdEntityRequest{
				ID:               "person-archived",
				EffectiveAt:      "2026-06-05",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatalf("ArchiveHouseholdEntity(person-archived): %v", err)
			}

			// Nonexistent entity in approvedBy fails at caller's original index (/payload/approvedBy/1 even when unsorted).
			badMissing := sampleApprovedDecisionRecord()
			badMissing.ApprovedBy = []string{"person-sam", "person-ghost"}
			_, err = h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:     badMissing,
				EffectiveAt: "2026-07-01",
			})
			assertDecisionInvalidPointer(t, err, "/payload/approvedBy/1")
			if cur, revs := countDecisionRecordRows(t, h); cur != 1 || revs != 1 {
				t.Fatalf("failed missing-entity save mutated rows: cur=%d revs=%d", cur, revs)
			}

			// Already-archived entity in approvedBy fails at /payload/approvedBy/0 and leaves zero rows.
			badArchived := sampleApprovedDecisionRecord()
			badArchived.ApprovedBy = []string{"person-archived", "person-alex"}
			_, err = h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:     badArchived,
				EffectiveAt: "2026-07-01",
			})
			assertDecisionInvalidPointer(t, err, "/payload/approvedBy/0")
			if cur, revs := countDecisionRecordRows(t, h); cur != 1 || revs != 1 {
				t.Fatalf("failed archived-entity save mutated rows: cur=%d revs=%d", cur, revs)
			}

			// Save approved decision referencing active person-alex and person-sam -> succeeds.
			approved := sampleApprovedDecisionRecord()
			approved.ApprovedBy = []string{"person-sam", "person-alex"}
			rev1, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:       approved,
				EffectiveAt:   "2026-07-01",
				ActorEntityID: "person-alex",
			})
			if err != nil || rev1.Revision != "1" {
				t.Fatalf("SaveDecisionRecord(valid active entities) = (%+v, %v)", rev1, err)
			}

			// Archiving person-sam MUST NOT be blocked by the active DecisionRecord!
			archSam, err := h.ArchiveHouseholdEntity(ctx, ArchiveHouseholdEntityRequest{
				ID:               "person-sam",
				EffectiveAt:      "2026-07-15",
				ExpectedRevision: "1",
			})
			if err != nil || archSam.Status != EnvelopeStatusTombstoned {
				t.Fatalf("ArchiveHouseholdEntity(person-sam referenced by DecisionRecord) = (%+v, %v), want success", archSam, err)
			}
			assertStoreVerified(t, h)

			// Historical DecisionRecord remains readable via current Get, bi-temporal Get, and List.
			gotCur, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: approved.ID})
			if err != nil || !reflect.DeepEqual(gotCur, rev1) {
				t.Fatalf("GetDecisionRecord after entity archive = (%+v, %v), want %+v", gotCur, err, rev1)
			}
			gotAsOf, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: approved.ID, AsOf: "2026-07-15"})
			if err != nil || !reflect.DeepEqual(gotAsOf, rev1) {
				t.Fatalf("GetDecisionRecord(asOf) after entity archive = (%+v, %v), want %+v", gotAsOf, err, rev1)
			}
			listed, err := h.ListDecisionRecords(ctx, ListDecisionRecordsRequest{Status: DecisionStatusApproved})
			if err != nil || len(listed) != 1 || listed[0].Payload.ID != approved.ID {
				t.Fatalf("ListDecisionRecords after entity archive = (%+v, %v)", listed, err)
			}

			// Guarded idempotent no-op retry of rev 1 still succeeds cleanly without appending a revision.
			noop, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          approved,
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
				ActorEntityID:    "person-alex",
			})
			if err != nil || !reflect.DeepEqual(noop, rev1) {
				t.Fatalf("idempotent no-op after entity archive = (%+v, %v), want %+v", noop, err, rev1)
			}

			// A NEW write referencing the now-archived person-sam fails closed at /payload/approvedBy/1.
			modStillArchived := sampleApprovedDecisionRecord()
			modStillArchived.Status = DecisionStatusExecuted
			modStillArchived.ApprovedBy = []string{"person-alex", "person-sam"}
			_, err = h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          modStillArchived,
				EffectiveAt:      "2026-07-20",
				ExpectedRevision: "1",
			})
			assertDecisionInvalidPointer(t, err, "/payload/approvedBy/1")

			// Replacing with only active person-alex succeeds.
			modActiveOnly := sampleApprovedDecisionRecord()
			modActiveOnly.Status = DecisionStatusExecuted
			modActiveOnly.ApprovedBy = []string{"person-alex"}
			rev2, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          modActiveOnly,
				EffectiveAt:      "2026-07-20",
				ExpectedRevision: "1",
			})
			if err != nil || rev2.Revision != "2" || !slices.Equal(rev2.Payload.ApprovedBy, []string{"person-alex"}) {
				t.Fatalf("SaveDecisionRecord(active-only update) = (%+v, %v)", rev2, err)
			}

			// Archive remaining entity person-alex, then archive the DecisionRecord itself -> succeeds.
			if _, err := h.ArchiveHouseholdEntity(ctx, ArchiveHouseholdEntityRequest{
				ID:               "person-alex",
				EffectiveAt:      "2026-07-25",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatalf("ArchiveHouseholdEntity(person-alex): %v", err)
			}
			tomb3, err := h.ArchiveDecisionRecord(ctx, ArchiveDecisionRecordRequest{
				ID:               approved.ID,
				EffectiveAt:      "2026-07-30",
				ExpectedRevision: "2",
			})
			if err != nil || tomb3.Revision != "3" || tomb3.Status != EnvelopeStatusTombstoned {
				t.Fatalf("ArchiveDecisionRecord after approving entity archived = (%+v, %v)", tomb3, err)
			}
			assertStoreVerified(t, h)
		})
	}
}

func TestDecisionRecordBiTemporalAsOfAndListFilters(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openDecisionRecordTestHousehold(t, backend)
			seedDecisionTestEntities(t, h, "person-alex")

			// Input validation pointers on Get/List.
			_, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: "bad id"})
			assertDecisionInvalidPointer(t, err, "/id")
			_, err = h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: "dec-a", AsOf: "2026-02-30"})
			assertDecisionInvalidPointer(t, err, "/asOf")
			_, err = h.ListDecisionRecords(ctx, ListDecisionRecordsRequest{Status: "unknown"})
			assertDecisionInvalidPointer(t, err, "/status")
			_, err = h.ListDecisionRecords(ctx, ListDecisionRecordsRequest{Category: "crypto"})
			assertDecisionInvalidPointer(t, err, "/category")
			_, err = h.ListDecisionRecords(ctx, ListDecisionRecordsRequest{AsOf: "2026-02-29"})
			assertDecisionInvalidPointer(t, err, "/asOf")

			makeRec := func(id string, status DecisionStatus, cat DecisionCategory, title string) DecisionRecord {
				r := DecisionRecord{
					ID:             id,
					Title:          title,
					Status:         status,
					Category:       cat,
					SnapshotDigest: testDecisionSnapshotDigest,
					Summary:        "Summary for " + id,
					Rationale:      "Rationale for " + id,
				}
				if status == DecisionStatusApproved || status == DecisionStatusExecuted || status == DecisionStatusVerified {
					r.ApprovedBy = []string{"person-alex"}
					r.DecidedAt = "2026-03-01"
				} else if status == DecisionStatusDeferred || status == DecisionStatusRejected {
					r.DecidedAt = "2026-03-01"
				}
				if status == DecisionStatusVerified {
					r.VerifiedAt = "2026-08-01"
				}
				return r
			}

			// Insert out of alphabetical order to verify deterministic ascending ID sorting.
			// dec-c: rev 1 on 2026-01-15 (proposed, tax)
			if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:     makeRec("dec-c", DecisionStatusProposed, DecisionCategoryTax, "Tax rev1"),
				EffectiveAt: "2026-01-15",
			}); err != nil {
				t.Fatalf("save dec-c rev1: %v", err)
			}
			// dec-a: rev 1 on 2026-01-01 (proposed, investing), rev 2 on 2026-03-01 (approved),
			// rev 3 same-day 2026-03-01 (approved amended title -> wins tie-breaker),
			// rev 4 archived on 2026-06-01, rev 5 re-adopted on 2026-08-01 (verified, investing).
			if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:     makeRec("dec-a", DecisionStatusProposed, DecisionCategoryInvesting, "A rev1"),
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("save dec-a rev1: %v", err)
			}
			if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          makeRec("dec-a", DecisionStatusApproved, DecisionCategoryInvesting, "A rev2"),
				EffectiveAt:      "2026-03-01",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatalf("save dec-a rev2: %v", err)
			}
			if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          makeRec("dec-a", DecisionStatusApproved, DecisionCategoryInvesting, "A rev3 same-day"),
				EffectiveAt:      "2026-03-01",
				ExpectedRevision: "2",
			}); err != nil {
				t.Fatalf("save dec-a rev3: %v", err)
			}
			if _, err := h.ArchiveDecisionRecord(ctx, ArchiveDecisionRecordRequest{
				ID:               "dec-a",
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: "3",
			}); err != nil {
				t.Fatalf("archive dec-a rev4: %v", err)
			}
			if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:          makeRec("dec-a", DecisionStatusVerified, DecisionCategoryInvesting, "A rev5 readopted"),
				EffectiveAt:      "2026-08-01",
				ExpectedRevision: "4",
			}); err != nil {
				t.Fatalf("readopt dec-a rev5: %v", err)
			}
			// dec-b: rev 1 on 2026-02-01 (deferred, investing)
			if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
				Payload:     makeRec("dec-b", DecisionStatusDeferred, DecisionCategoryInvesting, "B rev1"),
				EffectiveAt: "2026-02-01",
			}); err != nil {
				t.Fatalf("save dec-b rev1: %v", err)
			}

			// Bi-temporal Get checks on dec-a across every boundary.
			if _, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: "dec-a", AsOf: "2025-12-31"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("dec-a before rev1 err = %v, want ErrNotFound", err)
			}
			for _, tc := range []struct {
				asOf      string
				wantRev   Revision
				wantTitle string
			}{
				{"2026-01-01", "1", "A rev1"},
				{"2026-02-28", "1", "A rev1"},
				{"2026-03-01", "3", "A rev3 same-day"},
				{"2026-05-31", "3", "A rev3 same-day"},
				{"2026-08-01", "5", "A rev5 readopted"},
				{"2026-12-31", "5", "A rev5 readopted"},
			} {
				got, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: "dec-a", AsOf: tc.asOf})
				if err != nil || got.Revision != tc.wantRev || got.Payload.Title != tc.wantTitle {
					t.Fatalf("dec-a asOf %s = (rev=%q title=%q, %v), want rev=%q title=%q", tc.asOf, got.Revision, got.Payload.Title, err, tc.wantRev, tc.wantTitle)
				}
			}
			for _, tombDate := range []string{"2026-06-01", "2026-07-31"} {
				if _, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: "dec-a", AsOf: tombDate}); !errors.Is(err, ErrNotFound) {
					t.Fatalf("dec-a tombstoned asOf %s err = %v, want ErrNotFound", tombDate, err)
				}
			}

			// Current ListDecisionRecords sorted ascending by id.
			allCur, err := h.ListDecisionRecords(ctx, ListDecisionRecordsRequest{})
			if err != nil || len(allCur) != 3 {
				t.Fatalf("ListDecisionRecords(current) len=%d err=%v, want 3", len(allCur), err)
			}
			gotIDs := []string{allCur[0].Payload.ID, allCur[1].Payload.ID, allCur[2].Payload.ID}
			if !slices.Equal(gotIDs, []string{"dec-a", "dec-b", "dec-c"}) {
				t.Fatalf("ListDecisionRecords order = %v, want [dec-a dec-b dec-c]", gotIDs)
			}

			// Bi-temporal ListDecisionRecords across windows and combined status/category filters.
			asOfJan20, err := h.ListDecisionRecords(ctx, ListDecisionRecordsRequest{AsOf: "2026-01-20"})
			if err != nil || len(asOfJan20) != 2 || asOfJan20[0].Payload.ID != "dec-a" || asOfJan20[1].Payload.ID != "dec-c" {
				t.Fatalf("ListDecisionRecords(asOf 2026-01-20) = (%+v, %v)", asOfJan20, err)
			}
			asOfJune15, err := h.ListDecisionRecords(ctx, ListDecisionRecordsRequest{AsOf: "2026-06-15"})
			if err != nil || len(asOfJune15) != 2 || asOfJune15[0].Payload.ID != "dec-b" || asOfJune15[1].Payload.ID != "dec-c" {
				t.Fatalf("ListDecisionRecords(asOf 2026-06-15, dec-a tombstoned) = (%+v, %v)", asOfJune15, err)
			}
			filteredAsOfMar, err := h.ListDecisionRecords(ctx, ListDecisionRecordsRequest{
				Status:   DecisionStatusApproved,
				Category: DecisionCategoryInvesting,
				AsOf:     "2026-04-01",
			})
			if err != nil || len(filteredAsOfMar) != 1 || filteredAsOfMar[0].Payload.ID != "dec-a" || filteredAsOfMar[0].Revision != "3" {
				t.Fatalf("ListDecisionRecords(approved+investing+asOf 2026-04-01) = (%+v, %v)", filteredAsOfMar, err)
			}
			filteredNone, err := h.ListDecisionRecords(ctx, ListDecisionRecordsRequest{
				Status:   DecisionStatusApproved,
				Category: DecisionCategoryTax,
			})
			if err != nil || filteredNone == nil || len(filteredNone) != 0 {
				t.Fatalf("ListDecisionRecords(no match) = (%#v, %v), want non-nil empty slice", filteredNone, err)
			}
		})
	}
}

func TestDecisionRecordTxHelpers(t *testing.T) {
	ctx := t.Context()
	h := openDecisionRecordTestHousehold(t, "memory")
	seedDecisionTestEntities(t, h, "person-alex", "person-sam")

	// Nil reader fails closed with ErrInvalidInput.
	if _, err := readActiveDecisionRecordsTx(nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("readActiveDecisionRecordsTx(nil) err = %v, want ErrInvalidInput", err)
	}
	if _, _, err := readDecisionRecordAsOfTx(nil, "dec-1", "2026-07-01"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("readDecisionRecordAsOfTx(nil) err = %v, want ErrInvalidInput", err)
	}
	if _, err := listDecisionRecordsAsOfTx(nil, "2026-07-01"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("listDecisionRecordsAsOfTx(nil) err = %v, want ErrInvalidInput", err)
	}

	// Empty store inside single View transaction.
	if err := h.db.View(ctx, func(tx household.Reader) error {
		rows, err := readActiveDecisionRecordsTx(tx)
		if err != nil || rows == nil || len(rows) != 0 {
			t.Fatalf("readActiveDecisionRecordsTx(empty) = (%#v, %v)", rows, err)
		}
		env, ok, err := readDecisionRecordAsOfTx(tx, "dec-1", "2026-07-01")
		if err != nil || ok || env != nil {
			t.Fatalf("readDecisionRecordAsOfTx(empty) = (%+v, %v, %v)", env, ok, err)
		}
		if _, _, err := readDecisionRecordAsOfTx(tx, "bad id", "2026-07-01"); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("readDecisionRecordAsOfTx(bad id) err = %v, want ErrInvalidInput", err)
		}
		if _, _, err := readDecisionRecordAsOfTx(tx, "dec-1", "not-a-date"); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("readDecisionRecordAsOfTx(bad date) err = %v, want ErrInvalidInput", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("View(empty): %v", err)
	}

	// Save two records and archive one; verify readActiveDecisionRecordsTx returns only active sorted ascending and isolates slices/pointers.
	rB := sampleApprovedDecisionRecord()
	rB.ID = "dec-b"
	revB, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{Payload: rB, EffectiveAt: "2026-07-01"})
	if err != nil {
		t.Fatalf("save dec-b: %v", err)
	}
	rA := sampleApprovedDecisionRecord()
	rA.ID = "dec-a"
	revA, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{Payload: rA, EffectiveAt: "2026-07-01"})
	if err != nil {
		t.Fatalf("save dec-a: %v", err)
	}
	rArch := sampleApprovedDecisionRecord()
	rArch.ID = "dec-archived"
	if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{Payload: rArch, EffectiveAt: "2026-07-01"}); err != nil {
		t.Fatalf("save dec-archived: %v", err)
	}
	if _, err := h.ArchiveDecisionRecord(ctx, ArchiveDecisionRecordRequest{
		ID:               "dec-archived",
		EffectiveAt:      "2026-07-02",
		ExpectedRevision: "1",
	}); err != nil {
		t.Fatalf("archive dec-archived: %v", err)
	}

	if err := h.db.View(ctx, func(tx household.Reader) error {
		rows, err := readActiveDecisionRecordsTx(tx)
		if err != nil || len(rows) != 2 {
			t.Fatalf("readActiveDecisionRecordsTx = (%d, %v), want 2", len(rows), err)
		}
		if !reflect.DeepEqual(rows[0], revA) || !reflect.DeepEqual(rows[1], revB) {
			t.Fatalf("unexpected active records: %+v", rows)
		}
		// Mutate returned slices/pointer and verify subsequent call is unaffected.
		rows[0].Payload.ApprovedBy[0] = "mutated"
		rows[0].Payload.VerificationRule.Direction = "mutated"
		rows2, err := readActiveDecisionRecordsTx(tx)
		if err != nil || rows2[0].Payload.ApprovedBy[0] != "person-alex" || rows2[0].Payload.VerificationRule.Direction != DecisionVerificationDirectionOutflow {
			t.Fatalf("readActiveDecisionRecordsTx aliased caller state: %+v", rows2)
		}
		return nil
	}); err != nil {
		t.Fatalf("View(active): %v", err)
	}
}

func TestDecisionRecordFailClosedFutureSchemaVersion(t *testing.T) {
	ctx := t.Context()

	injectFutureRow := func(t *testing.T, h *Household, id string, status storage.EnvelopeStatus, writeCurrent bool) {
		t.Helper()
		p := sampleApprovedDecisionRecord()
		p.ID = id
		payloadRaw, err := json.Marshal(p)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		envJSON, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: DecisionRecordSchemaVersion + 1,
			Revision:      "1",
			Status:        status,
			EffectiveAt:   "2026-07-01",
			RecordedAt:    time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC).Format(time.RFC3339Nano),
			Payload:       json.RawMessage(payloadRaw),
		})
		if err != nil {
			t.Fatalf("EncodeEnvelope: %v", err)
		}
		recBytes, err := json.Marshal(storage.RevisionRecord{
			Revision: 1,
			Envelope: string(envJSON),
		})
		if err != nil {
			t.Fatalf("marshal RevisionRecord: %v", err)
		}
		if err := h.db.Update(ctx, func(tx household.Writer) error {
			revKey := household.Key{
				Collection: decisionRecordRevisionCollection,
				Parts:      []string{id, storage.FormatRevisionKey(1)},
			}
			if err := tx.Put(revKey, recBytes); err != nil {
				return err
			}
			if writeCurrent {
				return tx.Put(storage.K(decisionRecordCollection, id), recBytes)
			}
			return nil
		}); err != nil {
			t.Fatalf("inject future schemaVersion row: %v", err)
		}
	}

	t.Run("active_future_v2", func(t *testing.T) {
		h := openDecisionRecordTestHousehold(t, "memory")
		seedDecisionTestEntities(t, h, "person-alex", "person-sam")
		injectFutureRow(t, h, "dec-v2", storage.EnvelopeStatusActive, true)

		if _, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: "dec-v2"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("GetDecisionRecord(current v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: "dec-v2", AsOf: "2026-07-15"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("GetDecisionRecord(asOf v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.ListDecisionRecords(ctx, ListDecisionRecordsRequest{}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("ListDecisionRecords(current v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.ListDecisionRecords(ctx, ListDecisionRecordsRequest{AsOf: "2026-07-15"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("ListDecisionRecords(asOf v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		p := sampleApprovedDecisionRecord()
		p.ID = "dec-v2"
		if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
			Payload:          p,
			EffectiveAt:      "2026-07-15",
			ExpectedRevision: "1",
		}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("SaveDecisionRecord(v2 active) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.ArchiveDecisionRecord(ctx, ArchiveDecisionRecordRequest{
			ID:               "dec-v2",
			EffectiveAt:      "2026-07-15",
			ExpectedRevision: "1",
		}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("ArchiveDecisionRecord(v2 active) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
	})

	t.Run("tombstoned_future_v2", func(t *testing.T) {
		h := openDecisionRecordTestHousehold(t, "memory")
		seedDecisionTestEntities(t, h, "person-alex", "person-sam")
		injectFutureRow(t, h, "dec-v2-tomb", storage.EnvelopeStatusTombstoned, false)

		if _, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: "dec-v2-tomb", AsOf: "2026-07-15"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("GetDecisionRecord(asOf tombstoned v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		p := sampleApprovedDecisionRecord()
		p.ID = "dec-v2-tomb"
		if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
			Payload:     p,
			EffectiveAt: "2026-07-15",
		}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("SaveDecisionRecord(re-adopt over v2 tombstone) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
	})
}

func TestDecisionRecordInvalidAndSecretWritesLeaveZeroRows(t *testing.T) {
	ctx := t.Context()
	h := openDecisionRecordTestHousehold(t, "memory")
	seedDecisionTestEntities(t, h, "person-alex", "person-sam")

	badCases := []struct {
		name    string
		req     SaveDecisionRecordRequest
		wantPtr string
	}{
		{
			name: "invalid_id",
			req: func() SaveDecisionRecordRequest {
				p := sampleApprovedDecisionRecord()
				p.ID = "bad id!"
				return SaveDecisionRecordRequest{Payload: p, EffectiveAt: "2026-07-01"}
			}(),
			wantPtr: "/payload/id",
		},
		{
			name: "approved_without_approvedBy",
			req: func() SaveDecisionRecordRequest {
				p := sampleApprovedDecisionRecord()
				p.ApprovedBy = nil
				return SaveDecisionRecordRequest{Payload: p, EffectiveAt: "2026-07-01"}
			}(),
			wantPtr: "/payload/approvedBy",
		},
		{
			name: "secret_bip39_in_rationale",
			req: func() SaveDecisionRecordRequest {
				p := sampleApprovedDecisionRecord()
				p.Rationale = testDecisionSecretBIP39
				return SaveDecisionRecordRequest{Payload: p, EffectiveAt: "2026-07-01"}
			}(),
			wantPtr: "/payload/rationale",
		},
		{
			name: "secret_hex64_in_summary",
			req: func() SaveDecisionRecordRequest {
				p := sampleApprovedDecisionRecord()
				p.Summary = "Key " + testDecisionSecretHex64
				return SaveDecisionRecordRequest{Payload: p, EffectiveAt: "2026-07-01"}
			}(),
			wantPtr: "/payload/summary",
		},
		{
			name: "secret_pem_in_alternative",
			req: func() SaveDecisionRecordRequest {
				p := sampleApprovedDecisionRecord()
				p.Alternatives[0].RejectedReason = testDecisionSecretPEM
				return SaveDecisionRecordRequest{Payload: p, EffectiveAt: "2026-07-01"}
			}(),
			wantPtr: "/payload/alternatives/0/rejectedReason",
		},
		{
			name: "invalid_effective_at",
			req: SaveDecisionRecordRequest{
				Payload:     sampleApprovedDecisionRecord(),
				EffectiveAt: "2026-02-29",
			},
			wantPtr: "/effectiveAt",
		},
	}

	for _, tc := range badCases {
		t.Run("empty_"+tc.name, func(t *testing.T) {
			_, err := h.SaveDecisionRecord(ctx, tc.req)
			assertDecisionInvalidPointer(t, err, tc.wantPtr)
			if cur, revs := countDecisionRecordRows(t, h); cur != 0 || revs != 0 {
				t.Fatalf("invalid write left rows: cur=%d revs=%d", cur, revs)
			}
		})
	}

	// Create valid rev 1, then ensure failed secret update leaves rev 1 untouched.
	rev1, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
		Payload:     sampleApprovedDecisionRecord(),
		EffectiveAt: "2026-07-01",
	})
	if err != nil {
		t.Fatalf("SaveDecisionRecord(valid rev1): %v", err)
	}
	secretUpdate := sampleApprovedDecisionRecord()
	secretUpdate.Title = "Backup " + testDecisionSecretXprv
	_, err = h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
		Payload:          secretUpdate,
		EffectiveAt:      "2026-07-02",
		ExpectedRevision: "1",
	})
	assertDecisionInvalidPointer(t, err, "/payload/title")
	if cur, revs := countDecisionRecordRows(t, h); cur != 1 || revs != 1 {
		t.Fatalf("secret update mutated rows: cur=%d revs=%d", cur, revs)
	}
	got, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: rev1.Payload.ID})
	if err != nil || !reflect.DeepEqual(got, rev1) {
		t.Fatalf("rev1 altered after failed secret update: got=%+v want=%+v err=%v", got, rev1, err)
	}
}

func TestDecisionRecordConcurrentOptimisticLocking(t *testing.T) {
	ctx := t.Context()
	h := openDecisionRecordTestHousehold(t, "memory")
	seedDecisionTestEntities(t, h, "person-alex", "person-sam")

	type res struct {
		env VersionedEnvelope[DecisionRecord]
		err error
	}
	runRace := func(fn func(idx int) (VersionedEnvelope[DecisionRecord], error)) []res {
		var wg sync.WaitGroup
		gate := make(chan struct{})
		out := make([]res, 2)
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-gate
				env, err := fn(idx)
				out[idx] = res{env: env, err: err}
			}(i)
		}
		close(gate)
		wg.Wait()
		return out
	}

	// 1. Concurrent first create: 1 wins (rev 1), 1 gets ErrAlreadyExists.
	createRes := runRace(func(idx int) (VersionedEnvelope[DecisionRecord], error) {
		p := sampleApprovedDecisionRecord()
		if idx == 1 {
			p.Summary = "Competing concurrent create summary."
		}
		return h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
			Payload:     p,
			EffectiveAt: "2026-07-01",
		})
	})
	var wins, alreadyExists int
	for _, r := range createRes {
		switch {
		case r.err == nil && r.env.Revision == "1":
			wins++
		case errors.Is(r.err, ErrAlreadyExists):
			alreadyExists++
		default:
			t.Fatalf("unexpected concurrent create result: %+v", r)
		}
	}
	if wins != 1 || alreadyExists != 1 {
		t.Fatalf("concurrent create: wins=%d alreadyExists=%d", wins, alreadyExists)
	}

	// 2. Concurrent replace on rev 1: 1 wins (rev 2), 1 gets ErrRevisionConflict.
	updateRes := runRace(func(idx int) (VersionedEnvelope[DecisionRecord], error) {
		p := sampleApprovedDecisionRecord()
		if idx == 0 {
			p.Summary = "Update branch A"
		} else {
			p.Summary = "Update branch B"
		}
		return h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
			Payload:          p,
			EffectiveAt:      "2026-07-05",
			ExpectedRevision: "1",
		})
	})
	var updateWins, conflicts int
	for _, r := range updateRes {
		switch {
		case r.err == nil && r.env.Revision == "2":
			updateWins++
		case errors.Is(r.err, ErrRevisionConflict):
			conflicts++
		default:
			t.Fatalf("unexpected concurrent update result: %+v", r)
		}
	}
	if updateWins != 1 || conflicts != 1 {
		t.Fatalf("concurrent update: wins=%d conflicts=%d", updateWins, conflicts)
	}

	// 3. Archive rev 2 -> tombstone rev 3, then concurrent re-adopt with expectedRevision "3": 1 wins (rev 4), 1 gets ErrRevisionConflict.
	if _, err := h.ArchiveDecisionRecord(ctx, ArchiveDecisionRecordRequest{
		ID:               sampleApprovedDecisionRecord().ID,
		EffectiveAt:      "2026-08-01",
		ExpectedRevision: "2",
	}); err != nil {
		t.Fatalf("archive rev 2: %v", err)
	}
	readoptRes := runRace(func(idx int) (VersionedEnvelope[DecisionRecord], error) {
		p := sampleApprovedDecisionRecord()
		if idx == 0 {
			p.Summary = "Re-adopt branch A"
		} else {
			p.Summary = "Re-adopt branch B"
		}
		return h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
			Payload:          p,
			EffectiveAt:      "2026-09-01",
			ExpectedRevision: "3",
		})
	})
	var readoptWins, readoptConflicts int
	for _, r := range readoptRes {
		switch {
		case r.err == nil && r.env.Revision == "4":
			readoptWins++
		case errors.Is(r.err, ErrRevisionConflict):
			readoptConflicts++
		default:
			t.Fatalf("unexpected concurrent re-adopt result: %+v", r)
		}
	}
	if readoptWins != 1 || readoptConflicts != 1 {
		t.Fatalf("concurrent re-adopt: wins=%d conflicts=%d", readoptWins, readoptConflicts)
	}
	assertStoreVerified(t, h)
}
