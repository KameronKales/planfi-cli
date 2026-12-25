package planning

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func openExceptionStateTestHousehold(t *testing.T, backend string) *Household {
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
		path := filepath.Join(t.TempDir(), "exception-state.sqlite")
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

func countExceptionStateRows(t *testing.T, h *Household) (currentCount int, revisionCount int) {
	t.Helper()
	err := h.db.View(t.Context(), func(tx household.Reader) error {
		cur, err := storage.Scan(tx, exceptionStateCollection)
		if err != nil {
			return err
		}
		revs, err := storage.Scan(tx, "exceptionstaterev")
		if err != nil {
			return err
		}
		currentCount = len(cur)
		revisionCount = len(revs)
		return nil
	})
	if err != nil {
		t.Fatalf("countExceptionStateRows: %v", err)
	}
	return currentCount, revisionCount
}

func TestExceptionStateCRUDLifecycleAndOptimisticLocking(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openExceptionStateTestHousehold(t, backend)
			fp := sampleExceptionStateSnoozed().Fingerprint

			// Empty store checks.
			if _, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: fp}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetExceptionState(empty) err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: fp, AsOf: "2026-07-01"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetExceptionState(asOf empty) err = %v, want ErrNotFound", err)
			}
			emptyList, err := h.ListExceptionStates(ctx, ListExceptionStatesRequest{})
			if err != nil || emptyList == nil || len(emptyList) != 0 {
				t.Fatalf("ListExceptionStates(empty) = (%#v, %v), want non-nil empty slice", emptyList, err)
			}
			if _, err := h.ArchiveExceptionState(ctx, ArchiveExceptionStateRequest{
				Fingerprint:      fp,
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
			}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("ArchiveExceptionState(empty) err = %v, want ErrNotFound", err)
			}
			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:          sampleExceptionStateSnoozed(),
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
			}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("SaveExceptionState(first create with expectedRevision) err = %v, want ErrNotFound", err)
			}
			if cur, revs := countExceptionStateRows(t, h); cur != 0 || revs != 0 {
				t.Fatalf("failed first create left rows: cur=%d revs=%d", cur, revs)
			}

			// First create (omitted expectedRevision) -> rev 1 active with trimmed Note.
			initial := sampleExceptionStateSnoozed()
			initial.Note = "  " + initial.Note + "  "
			rev1, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:       initial,
				EffectiveAt:   "2026-07-01",
				ActorEntityID: "person-alex",
				SourceDocID:   "doc-review-2026-07",
				ProposalID:    "prop-exc-1",
			})
			if err != nil {
				t.Fatalf("SaveExceptionState(create): %v", err)
			}
			if rev1.SchemaVersion != ExceptionStateSchemaVersion || rev1.Revision != "1" || rev1.Status != EnvelopeStatusActive {
				t.Fatalf("unexpected rev1 header: %+v", rev1)
			}
			if rev1.EffectiveAt != "2026-07-01" || rev1.ActorEntityID != "person-alex" || rev1.SourceDocID != "doc-review-2026-07" || rev1.ProposalID != "prop-exc-1" {
				t.Fatalf("unexpected rev1 provenance: %+v", rev1)
			}
			if rev1.Payload.Note != sampleExceptionStateSnoozed().Note {
				t.Fatalf("note not trimmed: %q", rev1.Payload.Note)
			}

			got1, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: fp})
			if err != nil || !reflect.DeepEqual(got1, rev1) {
				t.Fatalf("GetExceptionState() = (%+v, %v), want %+v", got1, err, rev1)
			}

			// Replace active without expectedRevision -> ErrAlreadyExists.
			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:     sampleExceptionStateSnoozed(),
				EffectiveAt: "2026-07-02",
			}); !errors.Is(err, ErrAlreadyExists) {
				t.Fatalf("SaveExceptionState(active, empty expectedRevision) err = %v, want ErrAlreadyExists", err)
			}

			// Replace active with stale expectedRevision -> ErrRevisionConflict with 0 rows appended.
			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:          sampleExceptionStateSnoozed(),
				EffectiveAt:      "2026-07-02",
				ExpectedRevision: "2",
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("SaveExceptionState(active, stale expectedRevision) err = %v, want ErrRevisionConflict", err)
			}
			if cur, revs := countExceptionStateRows(t, h); cur != 1 || revs != 1 {
				t.Fatalf("conflict write mutated store: cur=%d revs=%d", cur, revs)
			}

			// Guarded idempotent no-op with whitespace-differing Note that canonicalizes identically.
			noopPayload := sampleExceptionStateSnoozed()
			noopPayload.Note = "   " + noopPayload.Note + "   "
			noopEnv, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:          noopPayload,
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
				ActorEntityID:    "person-alex",
				SourceDocID:      "doc-review-2026-07",
				ProposalID:       "prop-exc-1",
			})
			if err != nil || !reflect.DeepEqual(noopEnv, rev1) {
				t.Fatalf("guarded no-op = (%+v, %v), want %+v", noopEnv, err, rev1)
			}
			if cur, revs := countExceptionStateRows(t, h); cur != 1 || revs != 1 {
				t.Fatalf("guarded no-op appended rows: cur=%d revs=%d", cur, revs)
			}

			// Changing each individual envelope metadata field writes a new revision.
			rev2, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:          sampleExceptionStateSnoozed(),
				EffectiveAt:      "2026-07-05",
				ExpectedRevision: "1",
				ActorEntityID:    "person-alex",
				SourceDocID:      "doc-review-2026-07",
				ProposalID:       "prop-exc-1",
			})
			if err != nil || rev2.Revision != "2" || rev2.EffectiveAt != "2026-07-05" {
				t.Fatalf("EffectiveAt update = (%+v, %v), want rev 2", rev2, err)
			}
			rev3, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:          sampleExceptionStateSnoozed(),
				EffectiveAt:      "2026-07-05",
				ExpectedRevision: "2",
				ActorEntityID:    "person-sam",
				SourceDocID:      "doc-review-2026-07",
				ProposalID:       "prop-exc-1",
			})
			if err != nil || rev3.Revision != "3" || rev3.ActorEntityID != "person-sam" {
				t.Fatalf("ActorEntityID update = (%+v, %v), want rev 3", rev3, err)
			}
			rev4, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:          sampleExceptionStateSnoozed(),
				EffectiveAt:      "2026-07-05",
				ExpectedRevision: "3",
				ActorEntityID:    "person-sam",
				SourceDocID:      "doc-review-2026-07-v2",
				ProposalID:       "prop-exc-1",
			})
			if err != nil || rev4.Revision != "4" || rev4.SourceDocID != "doc-review-2026-07-v2" {
				t.Fatalf("SourceDocID update = (%+v, %v), want rev 4", rev4, err)
			}
			rev5, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:          sampleExceptionStateSnoozed(),
				EffectiveAt:      "2026-07-05",
				ExpectedRevision: "4",
				ActorEntityID:    "person-sam",
				SourceDocID:      "doc-review-2026-07-v2",
				ProposalID:       "prop-exc-2",
			})
			if err != nil || rev5.Revision != "5" || rev5.ProposalID != "prop-exc-2" {
				t.Fatalf("ProposalID update = (%+v, %v), want rev 5", rev5, err)
			}

			// Transition snoozed -> resolved (clearing snoozedUntil).
			resolvedPayload := ExceptionState{
				Fingerprint: fp,
				Status:      ExceptionStatusResolved,
				Note:        "Rent check cleared on 2026-07-16",
				UpdatedBy:   "person-alex",
			}
			rev6, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:          resolvedPayload,
				EffectiveAt:      "2026-07-16",
				ExpectedRevision: "5",
			})
			if err != nil || rev6.Revision != "6" || rev6.Payload.Status != ExceptionStatusResolved || rev6.Payload.SnoozedUntil != "" {
				t.Fatalf("resolved update = (%+v, %v), want rev 6 resolved", rev6, err)
			}
			assertStoreVerified(t, h)

			// Archive with missing expectedRevision -> ErrInvalidInput at /expectedRevision.
			if _, err := h.ArchiveExceptionState(ctx, ArchiveExceptionStateRequest{
				Fingerprint: fp,
				EffectiveAt: "2026-08-01",
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("ArchiveExceptionState(missing expectedRevision) err = %v, want ErrInvalidInput", err)
			} else if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/expectedRevision" {
				t.Fatalf("ArchiveExceptionState(missing expectedRevision) ptr = (%q, %v), want /expectedRevision", ptr, ok)
			}

			// Archive with stale expectedRevision -> ErrRevisionConflict.
			if _, err := h.ArchiveExceptionState(ctx, ArchiveExceptionStateRequest{
				Fingerprint:      fp,
				EffectiveAt:      "2026-08-01",
				ExpectedRevision: "5",
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("ArchiveExceptionState(stale) err = %v, want ErrRevisionConflict", err)
			}

			// Archive active rev 6 -> tombstone rev 7.
			tomb7, err := h.ArchiveExceptionState(ctx, ArchiveExceptionStateRequest{
				Fingerprint:      fp,
				EffectiveAt:      "2026-08-01",
				ExpectedRevision: "6",
				ActorEntityID:    "person-alex",
			})
			if err != nil || tomb7.Revision != "7" || tomb7.Status != EnvelopeStatusTombstoned || tomb7.Payload.Status != ExceptionStatusResolved {
				t.Fatalf("ArchiveExceptionState = (%+v, %v)", tomb7, err)
			}
			if cur, revs := countExceptionStateRows(t, h); cur != 0 || revs != 7 {
				t.Fatalf("after archive rows: cur=%d revs=%d, want cur=0 revs=7", cur, revs)
			}
			if _, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: fp}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetExceptionState(archived) err = %v, want ErrNotFound", err)
			}
			if _, err := h.ArchiveExceptionState(ctx, ArchiveExceptionStateRequest{
				Fingerprint:      fp,
				EffectiveAt:      "2026-08-02",
				ExpectedRevision: "7",
			}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("ArchiveExceptionState(already archived) err = %v, want ErrNotFound", err)
			}
			assertStoreVerified(t, h)

			// Re-adopt after archive with mismatched expectedRevision -> ErrRevisionConflict.
			for _, badRev := range []Revision{"1", "6", "8", "99"} {
				if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
					Payload:          ExceptionState{Fingerprint: fp, Status: ExceptionStatusOpen},
					EffectiveAt:      "2026-09-01",
					ExpectedRevision: badRev,
				}); !errors.Is(err, ErrRevisionConflict) {
					t.Fatalf("re-adopt with expectedRevision %q err = %v, want ErrRevisionConflict", badRev, err)
				}
			}
			if cur, revs := countExceptionStateRows(t, h); cur != 0 || revs != 7 {
				t.Fatalf("failed re-adopt mutated rows: cur=%d revs=%d", cur, revs)
			}

			// Re-adopt with omitted expectedRevision -> rev 8 active preserving 1..7.
			rev8, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:     ExceptionState{Fingerprint: fp, Status: ExceptionStatusAcknowledged, Note: "Re-opened after duplicate charge"},
				EffectiveAt: "2026-09-01",
			})
			if err != nil || rev8.Revision != "8" || rev8.Status != EnvelopeStatusActive {
				t.Fatalf("re-adopt (omitted expectedRevision) = (%+v, %v), want rev 8 active", rev8, err)
			}
			if cur, revs := countExceptionStateRows(t, h); cur != 1 || revs != 8 {
				t.Fatalf("after re-adopt rev 8 rows: cur=%d revs=%d, want cur=1 revs=8", cur, revs)
			}
			assertStoreVerified(t, h)

			// Archive rev 8 -> tombstone rev 9, then re-adopt with explicit expectedRevision == "9" -> rev 10 active.
			tomb9, err := h.ArchiveExceptionState(ctx, ArchiveExceptionStateRequest{
				Fingerprint:      fp,
				EffectiveAt:      "2026-10-01",
				ExpectedRevision: "8",
			})
			if err != nil || tomb9.Revision != "9" {
				t.Fatalf("ArchiveExceptionState(rev 8) = (%+v, %v), want rev 9", tomb9, err)
			}
			rev10, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:          sampleExceptionStateSnoozed(),
				EffectiveAt:      "2026-10-01",
				ExpectedRevision: "9",
			})
			if err != nil || rev10.Revision != "10" || rev10.Status != EnvelopeStatusActive {
				t.Fatalf("re-adopt (expectedRevision=9) = (%+v, %v), want rev 10 active", rev10, err)
			}
			got10, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: fp})
			if err != nil || !reflect.DeepEqual(got10, rev10) {
				t.Fatalf("GetExceptionState after re-adopt = (%+v, %v), want %+v", got10, err, rev10)
			}
			assertStoreVerified(t, h)
		})
	}
}

func TestExceptionStateSnoozedUntilBoundariesAndSecretRejection(t *testing.T) {
	ctx := t.Context()
	h := openExceptionStateTestHousehold(t, "memory")

	badCases := []struct {
		name    string
		req     SaveExceptionStateRequest
		wantPtr string
	}{
		{
			name: "snoozed_missing_snoozedUntil",
			req: SaveExceptionStateRequest{
				Payload: ExceptionState{
					Fingerprint: "bill_variance:missing:rent:2026-07-01",
					Status:      ExceptionStatusSnoozed,
				},
				EffectiveAt: "2026-07-01",
			},
			wantPtr: "/payload/snoozedUntil",
		},
		{
			name: "snoozed_non_leap_feb_29",
			req: SaveExceptionStateRequest{
				Payload: ExceptionState{
					Fingerprint:  "bill_variance:missing:rent:2026-07-01",
					Status:       ExceptionStatusSnoozed,
					SnoozedUntil: "2026-02-29",
				},
				EffectiveAt: "2026-07-01",
			},
			wantPtr: "/payload/snoozedUntil",
		},
		{
			name: "open_forbids_snoozedUntil",
			req: SaveExceptionStateRequest{
				Payload: ExceptionState{
					Fingerprint:  "bill_variance:missing:rent:2026-07-01",
					Status:       ExceptionStatusOpen,
					SnoozedUntil: "2026-07-15",
				},
				EffectiveAt: "2026-07-01",
			},
			wantPtr: "/payload/snoozedUntil",
		},
		{
			name: "acknowledged_forbids_snoozedUntil",
			req: SaveExceptionStateRequest{
				Payload: ExceptionState{
					Fingerprint:  "bill_variance:missing:rent:2026-07-01",
					Status:       ExceptionStatusAcknowledged,
					SnoozedUntil: "2026-07-15",
				},
				EffectiveAt: "2026-07-01",
			},
			wantPtr: "/payload/snoozedUntil",
		},
		{
			name: "resolved_forbids_snoozedUntil",
			req: SaveExceptionStateRequest{
				Payload: ExceptionState{
					Fingerprint:  "bill_variance:missing:rent:2026-07-01",
					Status:       ExceptionStatusResolved,
					SnoozedUntil: "2026-07-15",
				},
				EffectiveAt: "2026-07-01",
			},
			wantPtr: "/payload/snoozedUntil",
		},
		{
			name: "secret_bip39_in_note",
			req: SaveExceptionStateRequest{
				Payload: ExceptionState{
					Fingerprint: "bill_variance:missing:rent:2026-07-01",
					Status:      ExceptionStatusAcknowledged,
					Note:        testDecisionSecretBIP39,
				},
				EffectiveAt: "2026-07-01",
			},
			wantPtr: "/payload/note",
		},
		{
			name: "secret_hex64_in_updatedBy",
			req: SaveExceptionStateRequest{
				Payload: ExceptionState{
					Fingerprint: "bill_variance:missing:rent:2026-07-01",
					Status:      ExceptionStatusAcknowledged,
					UpdatedBy:   testDecisionSecretHex64,
				},
				EffectiveAt: "2026-07-01",
			},
			wantPtr: "/payload/updatedBy",
		},
		{
			name: "invalid_effective_at",
			req: SaveExceptionStateRequest{
				Payload:     sampleExceptionStateSnoozed(),
				EffectiveAt: "2026-02-29",
			},
			wantPtr: "/effectiveAt",
		},
	}

	for _, tc := range badCases {
		t.Run("empty_"+tc.name, func(t *testing.T) {
			_, err := h.SaveExceptionState(ctx, tc.req)
			assertDecisionInvalidPointer(t, err, tc.wantPtr)
			if cur, revs := countExceptionStateRows(t, h); cur != 0 || revs != 0 {
				t.Fatalf("invalid write left rows: cur=%d revs=%d", cur, revs)
			}
		})
	}

	// Valid leap-year snoozedUntil ("2028-02-29") succeeds.
	leapPayload := ExceptionState{
		Fingerprint:  "cash_calendar:breach:2026-07-15",
		Status:       ExceptionStatusSnoozed,
		SnoozedUntil: "2028-02-29",
		Note:         "Leap year boundary valid",
	}
	rev1, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
		Payload:     leapPayload,
		EffectiveAt: "2026-07-01",
	})
	if err != nil || rev1.Revision != "1" || rev1.Payload.SnoozedUntil != "2028-02-29" {
		t.Fatalf("SaveExceptionState(leap year snoozedUntil) = (%+v, %v)", rev1, err)
	}

	// Failed update with secret or forbidden snoozedUntil leaves rev 1 untouched.
	_, err = h.SaveExceptionState(ctx, SaveExceptionStateRequest{
		Payload: ExceptionState{
			Fingerprint:  leapPayload.Fingerprint,
			Status:       ExceptionStatusResolved,
			SnoozedUntil: "2028-02-29",
		},
		EffectiveAt:      "2026-07-02",
		ExpectedRevision: "1",
	})
	assertDecisionInvalidPointer(t, err, "/payload/snoozedUntil")
	_, err = h.SaveExceptionState(ctx, SaveExceptionStateRequest{
		Payload: ExceptionState{
			Fingerprint: leapPayload.Fingerprint,
			Status:      ExceptionStatusAcknowledged,
			Note:        testDecisionSecretPEM,
		},
		EffectiveAt:      "2026-07-02",
		ExpectedRevision: "1",
	})
	assertDecisionInvalidPointer(t, err, "/payload/note")
	if cur, revs := countExceptionStateRows(t, h); cur != 1 || revs != 1 {
		t.Fatalf("failed update mutated rows: cur=%d revs=%d", cur, revs)
	}
	got, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: leapPayload.Fingerprint})
	if err != nil || !reflect.DeepEqual(got, rev1) {
		t.Fatalf("rev1 altered after failed updates: got=%+v want=%+v err=%v", got, rev1, err)
	}
}

func TestExceptionStateBiTemporalAsOfAndListFilters(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openExceptionStateTestHousehold(t, backend)

			// Validation pointers on Get/List.
			_, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: "bad fp!"})
			assertDecisionInvalidPointer(t, err, "/fingerprint")
			_, err = h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: "bill_variance:a", AsOf: "2026-02-30"})
			assertDecisionInvalidPointer(t, err, "/asOf")
			_, err = h.ListExceptionStates(ctx, ListExceptionStatesRequest{Status: "unknown"})
			assertDecisionInvalidPointer(t, err, "/status")
			_, err = h.ListExceptionStates(ctx, ListExceptionStatesRequest{Prefix: "bad prefix!"})
			assertDecisionInvalidPointer(t, err, "/prefix")
			_, err = h.ListExceptionStates(ctx, ListExceptionStatesRequest{AsOf: "2026-02-29"})
			assertDecisionInvalidPointer(t, err, "/asOf")

			// Seed 4 fingerprints out of order with multi-revision history on bill_variance:missing:rent:2026-07-01.
			fpRent := "bill_variance:missing:rent:2026-07-01"
			fpUtil := "bill_variance:late:utilities:2026-07-05"
			fpCash := "cash_calendar:breach:2026-07-15"
			fpRisk := "household_risk:umbrella_liability_gap"

			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:     ExceptionState{Fingerprint: fpRisk, Status: ExceptionStatusAcknowledged, Note: "Quoted umbrella increase"},
				EffectiveAt: "2026-01-15",
			}); err != nil {
				t.Fatalf("save fpRisk: %v", err)
			}
			// fpRent: rev 1 on 2026-01-01 (open), rev 2 on 2026-03-01 (snoozed until 2026-04-01),
			// rev 3 same-day 2026-03-01 (snoozed until 2026-05-01 -> wins tie-breaker),
			// rev 4 archived on 2026-06-01, rev 5 re-adopted on 2026-08-01 (resolved).
			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:     ExceptionState{Fingerprint: fpRent, Status: ExceptionStatusOpen, Note: "rev1"},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("save fpRent rev1: %v", err)
			}
			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:          ExceptionState{Fingerprint: fpRent, Status: ExceptionStatusSnoozed, SnoozedUntil: "2026-04-01", Note: "rev2"},
				EffectiveAt:      "2026-03-01",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatalf("save fpRent rev2: %v", err)
			}
			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:          ExceptionState{Fingerprint: fpRent, Status: ExceptionStatusSnoozed, SnoozedUntil: "2026-05-01", Note: "rev3 same-day"},
				EffectiveAt:      "2026-03-01",
				ExpectedRevision: "2",
			}); err != nil {
				t.Fatalf("save fpRent rev3: %v", err)
			}
			if _, err := h.ArchiveExceptionState(ctx, ArchiveExceptionStateRequest{
				Fingerprint:      fpRent,
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: "3",
			}); err != nil {
				t.Fatalf("archive fpRent rev4: %v", err)
			}
			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:          ExceptionState{Fingerprint: fpRent, Status: ExceptionStatusResolved, Note: "rev5 readopted"},
				EffectiveAt:      "2026-08-01",
				ExpectedRevision: "4",
			}); err != nil {
				t.Fatalf("readopt fpRent rev5: %v", err)
			}
			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:     ExceptionState{Fingerprint: fpCash, Status: ExceptionStatusSnoozed, SnoozedUntil: "2026-07-20"},
				EffectiveAt: "2026-02-01",
			}); err != nil {
				t.Fatalf("save fpCash: %v", err)
			}
			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				Payload:     ExceptionState{Fingerprint: fpUtil, Status: ExceptionStatusSnoozed, SnoozedUntil: "2026-07-10"},
				EffectiveAt: "2026-02-15",
			}); err != nil {
				t.Fatalf("save fpUtil: %v", err)
			}

			// Bi-temporal Get checks on fpRent.
			if _, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: fpRent, AsOf: "2025-12-31"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("fpRent before rev1 err = %v, want ErrNotFound", err)
			}
			for _, tc := range []struct {
				asOf     string
				wantRev  Revision
				wantNote string
			}{
				{"2026-01-01", "1", "rev1"},
				{"2026-02-28", "1", "rev1"},
				{"2026-03-01", "3", "rev3 same-day"},
				{"2026-05-31", "3", "rev3 same-day"},
				{"2026-08-01", "5", "rev5 readopted"},
				{"2026-12-31", "5", "rev5 readopted"},
			} {
				got, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: fpRent, AsOf: tc.asOf})
				if err != nil || got.Revision != tc.wantRev || got.Payload.Note != tc.wantNote {
					t.Fatalf("fpRent asOf %s = (rev=%q note=%q, %v), want rev=%q note=%q", tc.asOf, got.Revision, got.Payload.Note, err, tc.wantRev, tc.wantNote)
				}
			}
			for _, tombDate := range []string{"2026-06-01", "2026-07-31"} {
				if _, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: fpRent, AsOf: tombDate}); !errors.Is(err, ErrNotFound) {
					t.Fatalf("fpRent tombstoned asOf %s err = %v, want ErrNotFound", tombDate, err)
				}
			}

			// Current ListExceptionStates sorted ascending by fingerprint.
			allCur, err := h.ListExceptionStates(ctx, ListExceptionStatesRequest{})
			if err != nil || len(allCur) != 4 {
				t.Fatalf("ListExceptionStates(current) len=%d err=%v, want 4", len(allCur), err)
			}
			gotFPs := []string{
				allCur[0].Payload.Fingerprint,
				allCur[1].Payload.Fingerprint,
				allCur[2].Payload.Fingerprint,
				allCur[3].Payload.Fingerprint,
			}
			if !slices.Equal(gotFPs, []string{fpUtil, fpRent, fpCash, fpRisk}) {
				t.Fatalf("ListExceptionStates order = %v, want [%s %s %s %s]", gotFPs, fpUtil, fpRent, fpCash, fpRisk)
			}

			// Prefix filter.
			byPrefix, err := h.ListExceptionStates(ctx, ListExceptionStatesRequest{Prefix: "bill_variance:"})
			if err != nil || len(byPrefix) != 2 || byPrefix[0].Payload.Fingerprint != fpUtil || byPrefix[1].Payload.Fingerprint != fpRent {
				t.Fatalf("ListExceptionStates(prefix bill_variance:) = (%+v, %v)", byPrefix, err)
			}

			// Combined status + prefix + asOf filter: on 2026-04-01 both fpUtil and fpRent are snoozed.
			combinedApr, err := h.ListExceptionStates(ctx, ListExceptionStatesRequest{
				Status: ExceptionStatusSnoozed,
				Prefix: "bill_variance:",
				AsOf:   "2026-04-01",
			})
			if err != nil || len(combinedApr) != 2 || combinedApr[0].Payload.Fingerprint != fpUtil || combinedApr[1].Payload.Fingerprint != fpRent || combinedApr[1].Revision != "3" {
				t.Fatalf("ListExceptionStates(snoozed+prefix+2026-04-01) = (%+v, %v)", combinedApr, err)
			}

			// On 2026-06-15, fpRent is tombstoned so only fpUtil matches bill_variance:.
			combinedJun, err := h.ListExceptionStates(ctx, ListExceptionStatesRequest{
				Prefix: "bill_variance:",
				AsOf:   "2026-06-15",
			})
			if err != nil || len(combinedJun) != 1 || combinedJun[0].Payload.Fingerprint != fpUtil {
				t.Fatalf("ListExceptionStates(prefix+2026-06-15) = (%+v, %v)", combinedJun, err)
			}

			// Non-matching filter returns non-nil empty slice.
			none, err := h.ListExceptionStates(ctx, ListExceptionStatesRequest{Prefix: "nonexistent:"})
			if err != nil || none == nil || len(none) != 0 {
				t.Fatalf("ListExceptionStates(no match) = (%#v, %v), want non-nil empty slice", none, err)
			}
		})
	}
}

func TestExceptionStateTxHelpers(t *testing.T) {
	ctx := t.Context()
	h := openExceptionStateTestHousehold(t, "memory")

	// Nil reader fails closed with ErrInvalidInput.
	if _, err := readActiveExceptionStatesTx(nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("readActiveExceptionStatesTx(nil) err = %v, want ErrInvalidInput", err)
	}
	if _, _, err := readExceptionStateAsOfTx(nil, "bill_variance:a", "2026-07-01"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("readExceptionStateAsOfTx(nil) err = %v, want ErrInvalidInput", err)
	}
	if _, err := listExceptionStatesAsOfTx(nil, "2026-07-01"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("listExceptionStatesAsOfTx(nil) err = %v, want ErrInvalidInput", err)
	}

	// Empty store inside single View transaction returns non-nil empty map.
	if err := h.db.View(ctx, func(tx household.Reader) error {
		m, err := readActiveExceptionStatesTx(tx)
		if err != nil || m == nil || len(m) != 0 {
			t.Fatalf("readActiveExceptionStatesTx(empty) = (%#v, %v)", m, err)
		}
		env, ok, err := readExceptionStateAsOfTx(tx, "bill_variance:a", "2026-07-01")
		if err != nil || ok || env != nil {
			t.Fatalf("readExceptionStateAsOfTx(empty) = (%+v, %v, %v)", env, ok, err)
		}
		if _, _, err := readExceptionStateAsOfTx(tx, "bad fp!", "2026-07-01"); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("readExceptionStateAsOfTx(bad fp) err = %v, want ErrInvalidInput", err)
		}
		if _, _, err := readExceptionStateAsOfTx(tx, "bill_variance:a", "not-a-date"); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("readExceptionStateAsOfTx(bad date) err = %v, want ErrInvalidInput", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("View(empty): %v", err)
	}

	// Seed two active states and one archived state; verify map contains only active states.
	s1 := sampleExceptionStateSnoozed()
	s2 := ExceptionState{
		Fingerprint: "household_risk:umbrella_liability_gap",
		Status:      ExceptionStatusAcknowledged,
		Note:        "In progress",
	}
	sArch := ExceptionState{
		Fingerprint: "cash_calendar:breach:2026-07-15",
		Status:      ExceptionStatusResolved,
	}
	if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{Payload: s1, EffectiveAt: "2026-07-01"}); err != nil {
		t.Fatalf("save s1: %v", err)
	}
	if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{Payload: s2, EffectiveAt: "2026-07-01"}); err != nil {
		t.Fatalf("save s2: %v", err)
	}
	if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{Payload: sArch, EffectiveAt: "2026-07-01"}); err != nil {
		t.Fatalf("save sArch: %v", err)
	}
	if _, err := h.ArchiveExceptionState(ctx, ArchiveExceptionStateRequest{
		Fingerprint:      sArch.Fingerprint,
		EffectiveAt:      "2026-07-02",
		ExpectedRevision: "1",
	}); err != nil {
		t.Fatalf("archive sArch: %v", err)
	}

	if err := h.db.View(ctx, func(tx household.Reader) error {
		m, err := readActiveExceptionStatesTx(tx)
		if err != nil || len(m) != 2 {
			t.Fatalf("readActiveExceptionStatesTx = (%+v, %v), want 2 entries", m, err)
		}
		if !reflect.DeepEqual(m[s1.Fingerprint], s1) || !reflect.DeepEqual(m[s2.Fingerprint], s2) {
			t.Fatalf("unexpected map entries: %+v", m)
		}
		if _, found := m[sArch.Fingerprint]; found {
			t.Fatalf("archived exception state leaked into readActiveExceptionStatesTx")
		}
		// Mutating returned map must not affect subsequent reads.
		delete(m, s1.Fingerprint)
		m2, err := readActiveExceptionStatesTx(tx)
		if err != nil || len(m2) != 2 {
			t.Fatalf("readActiveExceptionStatesTx aliased map: %+v", m2)
		}
		return nil
	}); err != nil {
		t.Fatalf("View(active): %v", err)
	}
}

func TestExceptionStateFailClosedFutureSchemaVersion(t *testing.T) {
	ctx := t.Context()

	injectFutureRow := func(t *testing.T, h *Household, fp string, status storage.EnvelopeStatus, writeCurrent bool) {
		t.Helper()
		p := ExceptionState{
			Fingerprint: fp,
			Status:      ExceptionStatusAcknowledged,
		}
		payloadRaw, err := json.Marshal(p)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		envJSON, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: ExceptionStateSchemaVersion + 1,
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
				Collection: exceptionStateRevisionCollection,
				Parts:      []string{fp, storage.FormatRevisionKey(1)},
			}
			if err := tx.Put(revKey, recBytes); err != nil {
				return err
			}
			if writeCurrent {
				return tx.Put(storage.K(exceptionStateCollection, fp), recBytes)
			}
			return nil
		}); err != nil {
			t.Fatalf("inject future schemaVersion row: %v", err)
		}
	}

	t.Run("active_future_v2", func(t *testing.T) {
		h := openExceptionStateTestHousehold(t, "memory")
		injectFutureRow(t, h, "opp:v2", storage.EnvelopeStatusActive, true)

		if _, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: "opp:v2"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("GetExceptionState(current v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: "opp:v2", AsOf: "2026-07-15"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("GetExceptionState(asOf v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.ListExceptionStates(ctx, ListExceptionStatesRequest{}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("ListExceptionStates(current v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.ListExceptionStates(ctx, ListExceptionStatesRequest{AsOf: "2026-07-15"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("ListExceptionStates(asOf v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if err := h.db.View(ctx, func(tx household.Reader) error {
			_, err := readActiveExceptionStatesTx(tx)
			return err
		}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("readActiveExceptionStatesTx(v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
			Payload:          ExceptionState{Fingerprint: "opp:v2", Status: ExceptionStatusOpen},
			EffectiveAt:      "2026-07-15",
			ExpectedRevision: "1",
		}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("SaveExceptionState(v2 active) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.ArchiveExceptionState(ctx, ArchiveExceptionStateRequest{
			Fingerprint:      "opp:v2",
			EffectiveAt:      "2026-07-15",
			ExpectedRevision: "1",
		}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("ArchiveExceptionState(v2 active) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
	})

	t.Run("tombstoned_future_v2", func(t *testing.T) {
		h := openExceptionStateTestHousehold(t, "memory")
		injectFutureRow(t, h, "opp:v2-tomb", storage.EnvelopeStatusTombstoned, false)

		if _, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: "opp:v2-tomb", AsOf: "2026-07-15"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("GetExceptionState(asOf tombstoned v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
			Payload:     ExceptionState{Fingerprint: "opp:v2-tomb", Status: ExceptionStatusOpen},
			EffectiveAt: "2026-07-15",
		}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("SaveExceptionState(re-adopt over v2 tombstone) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
	})
}

func TestExceptionStateConcurrentOptimisticLocking(t *testing.T) {
	ctx := t.Context()
	h := openExceptionStateTestHousehold(t, "memory")
	fp := sampleExceptionStateSnoozed().Fingerprint

	type res struct {
		env VersionedEnvelope[ExceptionState]
		err error
	}
	runRace := func(fn func(idx int) (VersionedEnvelope[ExceptionState], error)) []res {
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
	createRes := runRace(func(idx int) (VersionedEnvelope[ExceptionState], error) {
		p := sampleExceptionStateSnoozed()
		if idx == 1 {
			p.Note = "Competing create"
		}
		return h.SaveExceptionState(ctx, SaveExceptionStateRequest{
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
	updateRes := runRace(func(idx int) (VersionedEnvelope[ExceptionState], error) {
		p := sampleExceptionStateSnoozed()
		if idx == 0 {
			p.Note = "Branch A"
		} else {
			p.Note = "Branch B"
		}
		return h.SaveExceptionState(ctx, SaveExceptionStateRequest{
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
	if _, err := h.ArchiveExceptionState(ctx, ArchiveExceptionStateRequest{
		Fingerprint:      fp,
		EffectiveAt:      "2026-08-01",
		ExpectedRevision: "2",
	}); err != nil {
		t.Fatalf("archive rev 2: %v", err)
	}
	readoptRes := runRace(func(idx int) (VersionedEnvelope[ExceptionState], error) {
		p := ExceptionState{
			Fingerprint: fp,
			Status:      ExceptionStatusAcknowledged,
			Note:        "Re-adopt A",
		}
		if idx == 1 {
			p.Note = "Re-adopt B"
		}
		return h.SaveExceptionState(ctx, SaveExceptionStateRequest{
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

func TestExceptionStateFinancialDetailValidationAndFingerprints(t *testing.T) {
	t.Parallel()

	period := DateRange{From: "2026-06-01", Through: "2026-06-30"}

	// 1. All 13 canonical categories and 3 severities validate cleanly.
	categories := []string{
		FinancialExceptionCategoryUnreconciledBalance,
		FinancialExceptionCategoryMissingSyncCoverage,
		FinancialExceptionCategoryStaleSyncCoverage,
		FinancialExceptionCategoryAwaitingSettlement,
		FinancialExceptionCategoryAwaitingSync,
		FinancialExceptionCategoryAmbiguousTransfer,
		FinancialExceptionCategoryUnmatchedTransferLeg,
		FinancialExceptionCategoryPayrollMismatch,
		FinancialExceptionCategoryPositionMismatch,
		FinancialExceptionCategoryLoanPaymentDiscrepancy,
		FinancialExceptionCategoryBudgetUnreconciled,
		FinancialExceptionCategoryMerchantRuleConflict,
		FinancialExceptionCategoryUnsupportedDomain,
	}
	if len(categories) != 13 {
		t.Fatalf("expected 13 categories, got %d", len(categories))
	}
	if FinancialExceptionSourceReconcileHousehold != "reconcile-household" {
		t.Fatalf("unexpected FinancialExceptionSourceReconcileHousehold: %q", FinancialExceptionSourceReconcileHousehold)
	}
	for _, cat := range categories {
		if !IsValidFinancialExceptionCategory(cat) {
			t.Fatalf("category %q should be valid", cat)
		}
		fp, err := FormatReconciliationExceptionFingerprint(cat, period, []SourceTargetRef{"bank:checking"})
		if err != nil {
			t.Fatalf("FormatReconciliationExceptionFingerprint(%q) failed: %v", cat, err)
		}
		if err := ValidateExceptionFingerprint(fp); err != nil {
			t.Fatalf("fingerprint %q failed ValidateExceptionFingerprint: %v", fp, err)
		}
		if len(fp) > ExceptionStateMaxFingerprintBytes {
			t.Fatalf("fingerprint %q length %d > %d", fp, len(fp), ExceptionStateMaxFingerprintBytes)
		}
		if !strings.HasPrefix(fp, "recon:"+cat+":2026-06-01_2026-06-30:") {
			t.Fatalf("fingerprint %q missing expected prefix", fp)
		}
		if strings.Contains(fp, "%") {
			t.Fatalf("fingerprint %q must never contain '%%'", fp)
		}
	}
	if IsValidFinancialExceptionCategory("bogus_category") {
		t.Fatal("bogus_category must be invalid")
	}
	for _, sev := range []string{FinancialExceptionSeverityInfo, FinancialExceptionSeverityWarning, FinancialExceptionSeverityBlocking} {
		if !IsValidFinancialExceptionSeverity(sev) {
			t.Fatalf("severity %q should be valid", sev)
		}
	}
	if IsValidFinancialExceptionSeverity("critical") {
		t.Fatal("critical severity must be invalid")
	}

	// 2. Percent-encoded, Unicode, very long, and multi-target SourceTargetRefs
	// produce deterministic, collision-free, <=128-byte ASCII fingerprints with zero '%'.
	encodedBank, err := FormatSourceTargetRef(SourceTargetBank, "chase:checking 1")
	if err != nil {
		t.Fatalf("FormatSourceTargetRef(encodedBank): %v", err)
	}
	encodedEntity, err := FormatSourceTargetRef(SourceTargetEntity, "Jos\u00e9 100%")
	if err != nil {
		t.Fatalf("FormatSourceTargetRef(encodedEntity): %v", err)
	}
	longAcct, err := FormatSourceTargetRef(SourceTargetAccount, strings.Repeat("Vanguard:Taxable 100%/", 12))
	if err != nil {
		t.Fatalf("FormatSourceTargetRef(longAcct): %v", err)
	}
	for _, refs := range [][]SourceTargetRef{
		{encodedBank},
		{encodedEntity},
		{longAcct},
		{encodedBank, encodedEntity, longAcct},
		nil,
	} {
		fp1, err := FormatReconciliationExceptionFingerprint(FinancialExceptionCategoryLoanPaymentDiscrepancy, period, refs, "leg-1")
		if err != nil {
			t.Fatalf("FormatReconciliationExceptionFingerprint(%v) failed: %v", refs, err)
		}
		fp2, err := FormatReconciliationExceptionFingerprint(FinancialExceptionCategoryLoanPaymentDiscrepancy, period, refs, "leg-1")
		if err != nil || fp1 != fp2 {
			t.Fatalf("non-deterministic fingerprint: %q vs %q (err=%v)", fp1, fp2, err)
		}
		if err := ValidateExceptionFingerprint(fp1); err != nil {
			t.Fatalf("ValidateExceptionFingerprint(%q): %v", fp1, err)
		}
		if len(fp1) > ExceptionStateMaxFingerprintBytes || strings.Contains(fp1, "%") {
			t.Fatalf("fingerprint %q violated length or percent invariant", fp1)
		}
	}

	// Order invariance for multi-target fingerprints.
	fpOrderA, err := FormatReconciliationExceptionFingerprint(FinancialExceptionCategoryAmbiguousTransfer, period, []SourceTargetRef{"account:roth-ira", "bank:checking"})
	if err != nil {
		t.Fatalf("fpOrderA: %v", err)
	}
	fpOrderB, err := FormatReconciliationExceptionFingerprint(FinancialExceptionCategoryAmbiguousTransfer, period, []SourceTargetRef{"bank:checking", "account:roth-ira", "bank:checking"})
	if err != nil {
		t.Fatalf("fpOrderB: %v", err)
	}
	if fpOrderA != fpOrderB {
		t.Fatalf("expected order-invariant fingerprint, got %q vs %q", fpOrderA, fpOrderB)
	}

	// Collision-freedom even when sanitized slugs match (chase:checking vs chase_checking).
	colonRef, _ := FormatSourceTargetRef(SourceTargetBank, "chase:checking")
	underRef, _ := FormatSourceTargetRef(SourceTargetBank, "chase_checking")
	fpColon, err := FormatReconciliationExceptionFingerprint(FinancialExceptionCategoryUnreconciledBalance, period, []SourceTargetRef{colonRef})
	if err != nil {
		t.Fatalf("fpColon: %v", err)
	}
	fpUnder, err := FormatReconciliationExceptionFingerprint(FinancialExceptionCategoryUnreconciledBalance, period, []SourceTargetRef{underRef})
	if err != nil {
		t.Fatalf("fpUnder: %v", err)
	}
	if fpColon == fpUnder {
		t.Fatalf("expected collision-free fingerprints for %q vs %q, both got %q", colonRef, underRef, fpColon)
	}

	// Reject invalid fingerprint inputs.
	if _, err := FormatReconciliationExceptionFingerprint("bad", period, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid category, got %v", err)
	}
	if _, err := FormatReconciliationExceptionFingerprint(FinancialExceptionCategoryBudgetUnreconciled, DateRange{From: "2026-06-30", Through: "2026-06-01"}, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for inverted period, got %v", err)
	}
	if _, err := FormatReconciliationExceptionFingerprint(FinancialExceptionCategoryBudgetUnreconciled, period, []SourceTargetRef{"bad:ref"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid target, got %v", err)
	}
	if _, err := FormatReconciliationExceptionFingerprint(FinancialExceptionCategoryBudgetUnreconciled, period, nil, "   "); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for blank qualifier, got %v", err)
	}

	// 3. FinancialExceptionDetail strict contractjson decoding, validation,
	// secret scanning, and unknown financialImpact omission.
	assertInvalidPtr := func(t *testing.T, err error, wantPtr string) {
		t.Helper()
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput, got %v", err)
		}
		if gotPtr, ok := contractjson.Pointer(err); !ok || gotPtr != wantPtr {
			t.Fatalf("expected pointer %q, got (%q, %v) from %v", wantPtr, gotPtr, ok, err)
		}
	}

	validNoImpact := ExceptionState{
		Fingerprint: fpColon,
		Status:      ExceptionStatusOpen,
		Financial: &FinancialExceptionDetail{
			Category:        FinancialExceptionCategoryMissingSyncCoverage,
			Domain:          "checking_savings",
			Severity:        FinancialExceptionSeverityBlocking,
			CloseBlocking:   true,
			FinancialImpact: nil, // unknown -> omitted, never $0.00
			Period:          period,
			AffectedTargets: []SourceTargetRef{"bank:savings", "bank:checking", "bank:savings"},
			EvidenceSummary: "  No active A1 DataSource binding covers checking transactions.  ",
			SourceRule:      FinancialExceptionSourceReconcileHousehold,
		},
	}
	canonNoImpact, err := validNoImpact.Canonical()
	if err != nil {
		t.Fatalf("validNoImpact.Canonical(): %v", err)
	}
	if canonNoImpact.Financial.FinancialImpact != nil {
		t.Fatalf("expected nil FinancialImpact, got %+v", canonNoImpact.Financial.FinancialImpact)
	}
	if !slices.Equal(canonNoImpact.Financial.AffectedTargets, []SourceTargetRef{"bank:checking", "bank:savings"}) {
		t.Fatalf("unexpected sorted/deduped AffectedTargets: %v", canonNoImpact.Financial.AffectedTargets)
	}
	if canonNoImpact.Financial.EvidenceSummary != "No active A1 DataSource binding covers checking transactions." {
		t.Fatalf("EvidenceSummary not trimmed: %q", canonNoImpact.Financial.EvidenceSummary)
	}
	marshaledNoImpact, err := json.Marshal(canonNoImpact)
	if err != nil {
		t.Fatalf("marshal canonNoImpact: %v", err)
	}
	if strings.Contains(string(marshaledNoImpact), "financialImpact") {
		t.Fatalf("unknown FinancialImpact must be omitted from JSON, got %s", marshaledNoImpact)
	}
	var unmarshaledNoImpact ExceptionState
	if err := json.Unmarshal(marshaledNoImpact, &unmarshaledNoImpact); err != nil {
		t.Fatalf("unmarshal canonNoImpact: %v", err)
	}
	if !reflect.DeepEqual(unmarshaledNoImpact, canonNoImpact) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", unmarshaledNoImpact, canonNoImpact)
	}

	// autoResolved=true requires resolvedReason AND status == resolved.
	autoMissingReason := canonNoImpact
	autoMissingReason.Status = ExceptionStatusResolved
	finCopy := *canonNoImpact.Financial
	finCopy.AutoResolved = true
	autoMissingReason.Financial = &finCopy
	assertInvalidPtr(t, autoMissingReason.Validate(), "/financial/resolvedReason")

	autoOpenStatus := canonNoImpact
	finCopy2 := *canonNoImpact.Financial
	finCopy2.AutoResolved = true
	finCopy2.ResolvedReason = "Reconciled to $0.00 on 2026-07-06"
	autoOpenStatus.Financial = &finCopy2
	assertInvalidPtr(t, autoOpenStatus.Validate(), "/financial/autoResolved")

	autoValid := autoOpenStatus
	autoValid.Status = ExceptionStatusResolved
	if err := autoValid.Validate(); err != nil {
		t.Fatalf("valid auto-resolved ExceptionState failed: %v", err)
	}

	// Length bounds & secret scanning without echo.
	overEvidence := *canonNoImpact.Financial
	overEvidence.EvidenceSummary = strings.Repeat("e", FinancialExceptionMaxEvidenceSummaryBytes+1)
	assertInvalidPtr(t, overEvidence.Validate(), "/evidenceSummary")

	overReason := *canonNoImpact.Financial
	overReason.AutoResolved = true
	overReason.ResolvedReason = strings.Repeat("r", FinancialExceptionMaxResolvedReasonBytes+1)
	assertInvalidPtr(t, overReason.Validate(), "/resolvedReason")

	secretToken := "sk_live_9876543210abcdef"
	secretEvidence := *canonNoImpact.Financial
	secretEvidence.EvidenceSummary = "Sync failed using " + secretToken
	secErr := secretEvidence.Validate()
	assertInvalidPtr(t, secErr, "/evidenceSummary")
	if strings.Contains(secErr.Error(), secretToken) {
		t.Fatalf("secret leaked in evidenceSummary error: %v", secErr)
	}

	secretReason := *canonNoImpact.Financial
	secretReason.AutoResolved = true
	secretReason.ResolvedReason = "Cleared with " + secretToken
	secReasonErr := secretReason.Validate()
	assertInvalidPtr(t, secReasonErr, "/resolvedReason")
	if strings.Contains(secReasonErr.Error(), secretToken) {
		t.Fatalf("secret leaked in resolvedReason error: %v", secReasonErr)
	}

	// Strict contractjson rejections.
	var badEx ExceptionState
	assertInvalidPtr(t, json.Unmarshal([]byte(`{"fingerprint":"`+fpColon+`","status":"open","financial":null}`), &badEx), "/financial")
	assertInvalidPtr(t, json.Unmarshal([]byte(`{
		"fingerprint":"`+fpColon+`",
		"status":"open",
		"financial":{
			"category":"unreconciled_balance",
			"domain":"checking_savings",
			"severity":"blocking",
			"closeBlocking":true,
			"financialImpact":null,
			"period":{"from":"2026-06-01","through":"2026-06-30"},
			"affectedTargets":["bank:checking"],
			"evidenceSummary":"Off by $10.00",
			"sourceRule":"reconcile-household"
		}
	}`), &badEx), "/financial/financialImpact")
	assertInvalidPtr(t, json.Unmarshal([]byte(`{
		"fingerprint":"`+fpColon+`",
		"status":"open",
		"financial":{
			"category":"unreconciled_balance",
			"domain":"checking_savings",
			"severity":"blocking",
			"closeBlocking":true,
			"period":{"from":"2026-06-01","through":"2026-06-30"},
			"affectedTargets":[null],
			"evidenceSummary":"Off by $10.00",
			"sourceRule":"reconcile-household"
		}
	}`), &badEx), "/financial/affectedTargets/0")
	assertInvalidPtr(t, json.Unmarshal([]byte(`{
		"fingerprint":"`+fpColon+`",
		"status":"resolved",
		"financial":{
			"category":"unreconciled_balance",
			"domain":"checking_savings",
			"severity":"blocking",
			"closeBlocking":false,
			"period":{"from":"2026-06-01","through":"2026-06-30"},
			"affectedTargets":["bank:checking"],
			"evidenceSummary":"Reconciled",
			"sourceRule":"reconcile-household",
			"autoResolved":true,
			"resolvedReason":""
		}
	}`), &badEx), "/financial/resolvedReason")
	assertInvalidPtr(t, json.Unmarshal([]byte(`{
		"fingerprint":"`+fpColon+`",
		"status":"open",
		"financial":{
			"category":"unreconciled_balance",
			"domain":"checking_savings",
			"severity":"blocking",
			"closeBlocking":true,
			"period":{"from":"2026-06-01","through":"2026-06-30"},
			"affectedTargets":["bank:checking"],
			"evidenceSummary":"Off by $10.00",
			"sourceRule":"reconcile-household",
			"unknownField":1
		}
	}`), &badEx), "/financial/unknownField")
}

func TestExceptionStateFinancialRoundTripAndOpportunityBriefCompat(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openExceptionStateTestHousehold(t, backend)

			period := DateRange{From: "2026-06-01", Through: "2026-06-30"}
			fp, err := FormatReconciliationExceptionFingerprint(
				FinancialExceptionCategoryUnreconciledBalance,
				period,
				[]SourceTargetRef{"bank:checking"},
			)
			if err != nil {
				t.Fatalf("FormatReconciliationExceptionFingerprint: %v", err)
			}

			// 1. Save rev 1 (open, $125.43 impact).
			impact1 := USDFromCents(12_543)
			rev1, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				EffectiveAt: "2026-07-02",
				Payload: ExceptionState{
					Fingerprint: fp,
					Status:      ExceptionStatusOpen,
					Note:        "Missing deposit",
					Financial: &FinancialExceptionDetail{
						Category:        FinancialExceptionCategoryUnreconciledBalance,
						Domain:          "checking_savings",
						Severity:        FinancialExceptionSeverityBlocking,
						CloseBlocking:   true,
						FinancialImpact: &impact1,
						Period:          period,
						AffectedTargets: []SourceTargetRef{"bank:checking"},
						EvidenceSummary: "Observed closing $11,392.22 differs from expected $11,517.65 by -$125.43.",
						SourceRule:      FinancialExceptionSourceReconcileHousehold,
					},
				},
			})
			if err != nil {
				t.Fatalf("SaveExceptionState(rev 1): %v", err)
			}
			if rev1.Revision != "1" || rev1.SchemaVersion != ExceptionStateSchemaVersion || rev1.Payload.Financial == nil {
				t.Fatalf("unexpected rev1: %+v", rev1)
			}

			// Guarded idempotent no-op preserves rev 1 with zero row churn.
			noopEnv, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				EffectiveAt:      "2026-07-02",
				ExpectedRevision: "1",
				Payload:          rev1.Payload,
			})
			if err != nil || !reflect.DeepEqual(noopEnv, rev1) {
				t.Fatalf("guarded no-op = (%+v, %v), want %+v", noopEnv, err, rev1)
			}
			if cur, revs := countExceptionStateRows(t, h); cur != 1 || revs != 1 {
				t.Fatalf("guarded no-op churned rows: cur=%d revs=%d", cur, revs)
			}

			// 2. Update rev 2 (open, $25.43 impact).
			impact2 := USDFromCents(2_543)
			rev2, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				EffectiveAt:      "2026-07-04",
				ExpectedRevision: "1",
				Payload: ExceptionState{
					Fingerprint: fp,
					Status:      ExceptionStatusOpen,
					Financial: &FinancialExceptionDetail{
						Category:        FinancialExceptionCategoryUnreconciledBalance,
						Domain:          "checking_savings",
						Severity:        FinancialExceptionSeverityBlocking,
						CloseBlocking:   true,
						FinancialImpact: &impact2,
						Period:          period,
						AffectedTargets: []SourceTargetRef{"bank:checking"},
						EvidenceSummary: "Remaining unexplained difference is $25.43.",
						SourceRule:      FinancialExceptionSourceReconcileHousehold,
					},
				},
			})
			if err != nil || rev2.Revision != "2" {
				t.Fatalf("SaveExceptionState(rev 2) = (%+v, %v)", rev2, err)
			}

			// 3. Auto-resolve rev 3 (status=resolved, autoResolved=true, resolvedReason set, financialImpact omitted).
			rev3, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				EffectiveAt:      "2026-07-06",
				ExpectedRevision: "2",
				Payload: ExceptionState{
					Fingerprint: fp,
					Status:      ExceptionStatusResolved,
					Financial: &FinancialExceptionDetail{
						Category:        FinancialExceptionCategoryUnreconciledBalance,
						Domain:          "checking_savings",
						Severity:        FinancialExceptionSeverityInfo,
						CloseBlocking:   false,
						Period:          period,
						AffectedTargets: []SourceTargetRef{"bank:checking"},
						EvidenceSummary: "Bank reconciliation completed at $0.00 difference.",
						SourceRule:      FinancialExceptionSourceReconcileHousehold,
						AutoResolved:    true,
						ResolvedReason:  "Reconciled to $0.00 with authoritative statement evidence.",
					},
				},
			})
			if err != nil || rev3.Revision != "3" || !rev3.Payload.Financial.AutoResolved || rev3.Payload.Financial.FinancialImpact != nil {
				t.Fatalf("SaveExceptionState(rev 3) = (%+v, %v)", rev3, err)
			}

			// Active read & list round-trip Financial cleanly.
			gotCur, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: fp})
			if err != nil || !reflect.DeepEqual(gotCur, rev3) {
				t.Fatalf("GetExceptionState(current) = (%+v, %v), want %+v", gotCur, err, rev3)
			}
			listedCur, err := h.ListExceptionStates(ctx, ListExceptionStatesRequest{Prefix: "recon:"})
			if err != nil || len(listedCur) != 1 || !reflect.DeepEqual(listedCur[0], rev3) {
				t.Fatalf("ListExceptionStates(current) = (%+v, %v)", listedCur, err)
			}

			// Bi-temporal asOf read & list preserve exact historical Financial payloads.
			gotAsOf1, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: fp, AsOf: "2026-07-03"})
			if err != nil || !reflect.DeepEqual(gotAsOf1, rev1) {
				t.Fatalf("GetExceptionState(asOf=2026-07-03) = (%+v, %v), want rev1", gotAsOf1, err)
			}
			listedAsOf2, err := h.ListExceptionStates(ctx, ListExceptionStatesRequest{AsOf: "2026-07-05"})
			if err != nil || len(listedAsOf2) != 1 || !reflect.DeepEqual(listedAsOf2[0], rev2) {
				t.Fatalf("ListExceptionStates(asOf=2026-07-05) = (%+v, %v), want [rev2]", listedAsOf2, err)
			}

			// 4. Non-financial ExceptionState + OpportunityBrief quiet mode remain 100% byte-compatible.
			legacyNonFin, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				EffectiveAt: "2026-07-01",
				Payload:     sampleExceptionStateSnoozed(),
			})
			if err != nil {
				t.Fatalf("SaveExceptionState(non-financial): %v", err)
			}
			legacyBytes, err := json.Marshal(legacyNonFin.Payload)
			if err != nil || strings.Contains(string(legacyBytes), "financial") {
				t.Fatalf("non-financial ExceptionState must omit financial key: %s (err=%v)", legacyBytes, err)
			}

			quietTrue := true
			includeSuppressed := true
			briefReq := OpportunityBriefRequest{
				AsOf:              "2026-07-05",
				QuietMode:         &quietTrue,
				IncludeSuppressed: &includeSuppressed,
			}
			briefBefore, err := h.OpportunityBrief(ctx, briefReq)
			if err != nil {
				t.Fatalf("OpportunityBrief(before): %v", err)
			}
			// Add another recon:* financial exception and verify OpportunityBrief quiet mode is byte-identical.
			fp2, err := FormatReconciliationExceptionFingerprint(
				FinancialExceptionCategoryMissingSyncCoverage,
				period,
				[]SourceTargetRef{"account:vanguard-taxable"},
			)
			if err != nil {
				t.Fatalf("FormatReconciliationExceptionFingerprint(fp2): %v", err)
			}
			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				EffectiveAt: "2026-07-02",
				Payload: ExceptionState{
					Fingerprint: fp2,
					Status:      ExceptionStatusOpen,
					Financial: &FinancialExceptionDetail{
						Category:        FinancialExceptionCategoryMissingSyncCoverage,
						Domain:          "brokerage",
						Severity:        FinancialExceptionSeverityBlocking,
						CloseBlocking:   true,
						Period:          period,
						AffectedTargets: []SourceTargetRef{"account:vanguard-taxable"},
						EvidenceSummary: "Account account:vanguard-taxable has no active A1 binding.",
						SourceRule:      FinancialExceptionSourceReconcileHousehold,
					},
				},
			}); err != nil {
				t.Fatalf("SaveExceptionState(fp2): %v", err)
			}
			briefAfter, err := h.OpportunityBrief(ctx, briefReq)
			if err != nil {
				t.Fatalf("OpportunityBrief(after): %v", err)
			}
			if briefAfter.SnapshotDigest == briefBefore.SnapshotDigest {
				t.Fatalf("expected SnapshotDigest to reflect new recon:* ExceptionState row")
			}
			// Compare everything except SnapshotDigest: quiet-mode filtering,
			// sections, opportunities, and suppressedOpportunities must remain byte-identical.
			briefBeforeNorm := briefBefore
			briefAfterNorm := briefAfter
			briefBeforeNorm.SnapshotDigest = ""
			briefAfterNorm.SnapshotDigest = ""
			beforeJSON, err := json.Marshal(briefBeforeNorm)
			if err != nil {
				t.Fatalf("marshal briefBefore: %v", err)
			}
			afterJSON, err := json.Marshal(briefAfterNorm)
			if err != nil {
				t.Fatalf("marshal briefAfter: %v", err)
			}
			if string(beforeJSON) != string(afterJSON) {
				t.Fatalf("OpportunityBrief quiet mode changed after storing recon:* financial exception:\nbefore: %s\nafter:  %s", beforeJSON, afterJSON)
			}

			assertStoreVerified(t, h)
		})
	}
}
