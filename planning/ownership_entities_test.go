package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

type ownershipTestBackend struct {
	name string
	open func(t *testing.T) (*planning.Household, household.Store)
}

func ownershipTestBackends() []ownershipTestBackend {
	return []ownershipTestBackend{
		{
			name: "memory",
			open: func(t *testing.T) (*planning.Household, household.Store) {
				t.Helper()
				st := memory.New()
				h, err := planning.WithStore(st)
				if err != nil {
					t.Fatalf("WithStore: %v", err)
				}
				t.Cleanup(func() { _ = h.Close() })
				return h, st
			},
		},
		{
			name: "sqlite",
			open: func(t *testing.T) (*planning.Household, household.Store) {
				t.Helper()
				requireSQLite(t)
				path := filepath.Join(t.TempDir(), "ownership.sqlite")
				st, err := storage.OpenStore(t.Context(), path)
				if err != nil {
					t.Fatalf("OpenStore: %v", err)
				}
				h, err := planning.WithStore(st)
				if err != nil {
					_ = st.Close()
					t.Fatalf("WithStore: %v", err)
				}
				t.Cleanup(func() { _ = h.Close() })
				return h, st
			},
		},
	}
}

func assertOwnershipInvalidPointer(t *testing.T, err error, wantPtr string) {
	t.Helper()
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("err = %v, want ErrInvalidInput", err)
	}
	gotPtr, ok := planning.InputPointer(err)
	if !ok || gotPtr != wantPtr {
		t.Fatalf("pointer = (%q, %v), want (%q, true); err = %v", gotPtr, ok, wantPtr, err)
	}
}

func assertStoreClean(t *testing.T, ctx context.Context, st household.Store) {
	t.Helper()
	if err := st.View(ctx, func(r household.Reader) error {
		_, issues, err := storage.VerifyReader(r, storage.Version)
		if err != nil {
			return err
		}
		if len(issues) != 0 {
			t.Fatalf("VerifyReader reported %d issues: %+v", len(issues), issues)
		}
		return nil
	}); err != nil {
		t.Fatalf("VerifyReader View: %v", err)
	}
}

func readOwnershipRevisions[T any](t *testing.T, ctx context.Context, st household.Store, revCollection, key string) []planning.VersionedEnvelope[T] {
	t.Helper()
	var out []planning.VersionedEnvelope[T]
	if err := st.View(ctx, func(r household.Reader) error {
		rows, err := r.Scan(revCollection, household.ScanOptions{Prefix: []string{key}})
		if err != nil {
			return err
		}
		for _, row := range rows {
			var rec storage.RevisionRecord
			if err := json.Unmarshal(row.Value, &rec); err != nil {
				return err
			}
			env, err := planning.DecodeVersioned[T]([]byte(rec.Envelope), 1, nil)
			if err != nil {
				return err
			}
			out = append(out, env)
		}
		return nil
	}); err != nil {
		t.Fatalf("readOwnershipRevisions(%s, %q): %v", revCollection, key, err)
	}
	return out
}

func mustHouseholdState(t *testing.T, ctx context.Context, h *planning.Household) planning.HouseholdState {
	t.Helper()
	st, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	return st
}

func TestHouseholdEntityCRUDAndHistory(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)

			// Empty list returns non-nil empty slice.
			initial, err := h.ListHouseholdEntities(ctx)
			if err != nil || initial == nil || len(initial) != 0 {
				t.Fatalf("initial ListHouseholdEntities = (%v, %v), want non-nil empty slice", initial, err)
			}

			// Create synthetic family entities in non-sorted insertion order, including
			// coincident display names and an ID needing AssetRef percent-escaping.
			seeds := []planning.HouseholdEntity{
				{ID: "ren", Kind: planning.HouseholdEntityPerson, DisplayName: "Ren Rivera"},
				{ID: "elm", Kind: planning.HouseholdEntityTrust, DisplayName: "Elm Revocable Living Trust"},
				{ID: "kit", Kind: planning.HouseholdEntityPerson, DisplayName: "Kit Rivera"},
				{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				{ID: "alex-jr", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				{ID: "jo", Kind: planning.HouseholdEntityPerson, DisplayName: "Jo Rivera"},
				{ID: "oak-llc", Kind: planning.HouseholdEntityLLC, DisplayName: "Oak Holdings LLC"},
				{ID: "est-1", Kind: planning.HouseholdEntityEstate, DisplayName: "Estate of Alex Rivera"},
				{ID: "A:B 1", Kind: planning.HouseholdEntityPerson, DisplayName: "Legacy Escaped Person"},
			}
			for _, ent := range seeds {
				saved, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
					Payload:       ent,
					EffectiveAt:   "2026-06-01",
					ActorEntityID: "entity:alex",
					SourceDocID:   "doc:intake-2026",
					ProposalID:    "prop-1",
				})
				if err != nil {
					t.Fatalf("SaveHouseholdEntity(%s): %v", ent.ID, err)
				}
				if saved.SchemaVersion != 1 || saved.Revision != "1" || saved.Status != planning.EnvelopeStatusActive ||
					saved.EffectiveAt != "2026-06-01" || saved.ActorEntityID != "entity:alex" ||
					saved.SourceDocID != "doc:intake-2026" || saved.ProposalID != "prop-1" || saved.Payload != ent {
					t.Fatalf("unexpected saved envelope for %s: %+v", ent.ID, saved)
				}
				if _, err := storage.ValidateRecordedAt(saved.RecordedAt); err != nil {
					t.Fatalf("invalid recordedAt %q: %v", saved.RecordedAt, err)
				}
				got, err := h.GetHouseholdEntity(ctx, ent.ID)
				if err != nil || got != saved {
					t.Fatalf("GetHouseholdEntity(%s) = (%+v, %v), want %+v", ent.ID, got, err, saved)
				}
			}

			// List returns active records in ascending ID order.
			list, err := h.ListHouseholdEntities(ctx)
			if err != nil {
				t.Fatalf("ListHouseholdEntities: %v", err)
			}
			wantOrder := []string{"A:B 1", "alex", "alex-jr", "elm", "est-1", "jo", "kit", "oak-llc", "ren"}
			if len(list) != len(wantOrder) {
				t.Fatalf("list len = %d, want %d", len(list), len(wantOrder))
			}
			for i, wantID := range wantOrder {
				if list[i].Payload.ID != wantID {
					t.Fatalf("list[%d].ID = %q, want %q", i, list[i].Payload.ID, wantID)
				}
			}

			// Replace Alex at revision "1" -> revision "2" while preserving immutable rev "1".
			updatedAlex := planning.HouseholdEntity{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex M. Rivera"}
			rev2, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:          updatedAlex,
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: "1",
				ActorEntityID:    "entity:ren",
				SourceDocID:      "doc:amendment-1",
			})
			if err != nil {
				t.Fatalf("replace alex: %v", err)
			}
			if rev2.Revision != "2" || rev2.Status != planning.EnvelopeStatusActive || rev2.Payload != updatedAlex || rev2.EffectiveAt != "2026-06-15" {
				t.Fatalf("unexpected rev2: %+v", rev2)
			}

			// Immutable revision history preserves rev 1 untouched and supports bi-temporal ReadAsOf.
			revs := readOwnershipRevisions[planning.HouseholdEntity](t, ctx, st, "v1/householdentityrev", "alex")
			if len(revs) != 2 || revs[0].Revision != "1" || revs[0].Payload.DisplayName != "Alex Rivera" ||
				revs[1].Revision != "2" || revs[1].Payload.DisplayName != "Alex M. Rivera" {
				t.Fatalf("unexpected revision history for alex: %+v", revs)
			}
			if err := st.View(ctx, func(r household.Reader) error {
				asOfJune1, err := planning.ReadAsOf[planning.HouseholdEntity](r, "v1/householdentityrev", []string{"alex"}, planning.AsOfQuery{EffectiveDate: "2026-06-01"}, 1, nil)
				if err != nil || asOfJune1.Revision != "1" || asOfJune1.Payload.DisplayName != "Alex Rivera" {
					t.Fatalf("ReadAsOf 2026-06-01 = (%+v, %v)", asOfJune1, err)
				}
				asOfJune15, err := planning.ReadAsOf[planning.HouseholdEntity](r, "v1/householdentityrev", []string{"alex"}, planning.AsOfQuery{EffectiveDate: "2026-06-15"}, 1, nil)
				if err != nil || asOfJune15.Revision != "2" || asOfJune15.Payload.DisplayName != "Alex M. Rivera" {
					t.Fatalf("ReadAsOf 2026-06-15 = (%+v, %v)", asOfJune15, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			// Capture state before error cases to assert failed-write immutability.
			stateBefore := mustHouseholdState(t, ctx, h)

			// Duplicate create on active entity -> ErrAlreadyExists (aliased to ErrScenarioExists).
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     updatedAlex,
				EffectiveAt: "2026-06-20",
			}); !errors.Is(err, planning.ErrAlreadyExists) || !errors.Is(err, planning.ErrScenarioExists) {
				t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
			}

			// Stale revision replace -> ErrRevisionConflict.
			for _, stale := range []planning.Revision{"1", "99", "stale-token"} {
				if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
					Payload:          updatedAlex,
					EffectiveAt:      "2026-06-20",
					ExpectedRevision: stale,
				}); !errors.Is(err, planning.ErrRevisionConflict) || errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("stale replace (%q) err = %v, want ErrRevisionConflict only", stale, err)
				}
			}

			// Replace missing entity -> ErrNotFound.
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:          planning.HouseholdEntity{ID: "ghost", Kind: planning.HouseholdEntityPerson, DisplayName: "Ghost"},
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrNotFound) || !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("replace missing err = %v, want ErrNotFound", err)
			}

			// Get / Archive missing entity -> ErrNotFound.
			if _, err := h.GetHouseholdEntity(ctx, "ghost"); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("Get missing err = %v, want ErrNotFound", err)
			}
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "ghost",
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("Archive missing err = %v, want ErrNotFound", err)
			}

			// Stale archive -> ErrRevisionConflict.
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "alex",
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("Archive stale err = %v, want ErrRevisionConflict", err)
			}

			// Failed writes must not change HouseholdState digest or counts.
			stateAfterFailures := mustHouseholdState(t, ctx, h)
			if stateAfterFailures.HouseholdEntities != stateBefore.HouseholdEntities || stateAfterFailures.Digest != stateBefore.Digest {
				t.Fatalf("failed writes mutated HouseholdState: before=%+v after=%+v", stateBefore.HouseholdEntities, stateAfterFailures.HouseholdEntities)
			}

			// Archive oak-llc at rev "1" -> rev "2" tombstoned; hidden from Get/List; ID stays reserved.
			archived, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "oak-llc",
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
				ActorEntityID:    "entity:alex",
				ProposalID:       "prop-archive-llc",
			})
			if err != nil {
				t.Fatalf("ArchiveHouseholdEntity(oak-llc): %v", err)
			}
			if archived.SchemaVersion != 1 || archived.Revision != "2" || archived.Status != planning.EnvelopeStatusTombstoned ||
				archived.EffectiveAt != "2026-07-01" || archived.Payload.ID != "oak-llc" || archived.ActorEntityID != "entity:alex" {
				t.Fatalf("unexpected archived envelope: %+v", archived)
			}
			// Archived envelope marshals and decodes cleanly.
			archivedJSON, err := json.Marshal(archived)
			if err != nil {
				t.Fatalf("marshal archived envelope: %v", err)
			}
			if decoded, err := planning.DecodeVersioned[planning.HouseholdEntity](archivedJSON, 1, nil); err != nil || decoded != archived {
				t.Fatalf("round-trip archived envelope = (%+v, %v), want %+v", decoded, err, archived)
			}

			// Get hides tombstones -> ErrNotFound.
			if _, err := h.GetHouseholdEntity(ctx, "oak-llc"); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("Get archived err = %v, want ErrNotFound", err)
			}
			// List hides tombstones.
			afterArchiveList, err := h.ListHouseholdEntities(ctx)
			if err != nil {
				t.Fatalf("ListHouseholdEntities after archive: %v", err)
			}
			if len(afterArchiveList) != len(wantOrder)-1 {
				t.Fatalf("list len after archive = %d, want %d", len(afterArchiveList), len(wantOrder)-1)
			}
			for _, row := range afterArchiveList {
				if row.Payload.ID == "oak-llc" {
					t.Fatalf("archived oak-llc leaked into ListHouseholdEntities")
				}
			}

			// Archived ID remains reserved: duplicate create -> ErrAlreadyExists; replace/re-archive -> ErrNotFound.
			stateArchived := mustHouseholdState(t, ctx, h)
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "oak-llc", Kind: planning.HouseholdEntityLLC, DisplayName: "Oak Reborn LLC"},
				EffectiveAt: "2026-07-02",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("recreate archived ID err = %v, want ErrAlreadyExists", err)
			}
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:          planning.HouseholdEntity{ID: "oak-llc", Kind: planning.HouseholdEntityLLC, DisplayName: "Oak Reborn LLC"},
				EffectiveAt:      "2026-07-02",
				ExpectedRevision: "2",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("replace archived ID err = %v, want ErrNotFound", err)
			}
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "oak-llc",
				EffectiveAt:      "2026-07-02",
				ExpectedRevision: "2",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("re-archive archived ID err = %v, want ErrNotFound", err)
			}
			if gotState := mustHouseholdState(t, ctx, h); gotState.Digest != stateArchived.Digest {
				t.Fatalf("rejected operations on archived ID mutated HouseholdState")
			}

			// History for oak-llc retains rev 1 (active) + rev 2 (tombstoned).
			llcRevs := readOwnershipRevisions[planning.HouseholdEntity](t, ctx, st, "v1/householdentityrev", "oak-llc")
			if len(llcRevs) != 2 || llcRevs[0].Status != planning.EnvelopeStatusActive || llcRevs[1].Status != planning.EnvelopeStatusTombstoned {
				t.Fatalf("unexpected oak-llc revisions: %+v", llcRevs)
			}

			// Read-only wrapper permits reads and rejects writes.
			ro, err := planning.WithReadOnlyStore(st)
			if err != nil {
				t.Fatalf("WithReadOnlyStore: %v", err)
			}
			if _, err := ro.GetHouseholdEntity(ctx, "alex"); err != nil {
				t.Fatalf("read-only GetHouseholdEntity: %v", err)
			}
			if _, err := ro.ListHouseholdEntities(ctx); err != nil {
				t.Fatalf("read-only ListHouseholdEntities: %v", err)
			}
			if _, err := ro.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "pat", Kind: planning.HouseholdEntityPerson, DisplayName: "Pat"},
				EffectiveAt: "2026-07-02",
			}); !errors.Is(err, planning.ErrWriteNotPermitted) {
				t.Fatalf("read-only SaveHouseholdEntity err = %v, want ErrWriteNotPermitted", err)
			}

			assertStoreClean(t, ctx, st)
		})
	}
}

func TestHouseholdEntityValidationAndJSONPointers(t *testing.T) {
	ctx := t.Context()
	st := memory.New()
	h, err := planning.WithStore(st)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Strict request JSON decoding errors with pointers.
	var saveReq planning.SaveHouseholdEntityRequest
	assertOwnershipInvalidPointer(t, json.Unmarshal([]byte(`{"payload":{"id":"a","kind":"person","displayName":"A"},"effectiveAt":"2026-06-01","extra":1}`), &saveReq), "/extra")
	assertOwnershipInvalidPointer(t, json.Unmarshal([]byte(`{"payload":{"id":"a","kind":"person","displayName":"A"}}`), &saveReq), "/effectiveAt")
	assertOwnershipInvalidPointer(t, json.Unmarshal([]byte(`{"payload":{"id":"a","kind":"person","displayName":"A"},"effectiveAt":"2026-06-01","expectedRevision":null}`), &saveReq), "/expectedRevision")

	var archReq planning.ArchiveHouseholdEntityRequest
	assertOwnershipInvalidPointer(t, json.Unmarshal([]byte(`{"id":"a","effectiveAt":"2026-06-01"}`), &archReq), "/expectedRevision")
	assertOwnershipInvalidPointer(t, json.Unmarshal([]byte(`{"id":"a","effectiveAt":"2026-06-01","expectedRevision":"1","extra":true}`), &archReq), "/extra")

	validPayload := planning.HouseholdEntity{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"}
	tooLong := strings.Repeat("x", 129)

	badSaves := []struct {
		name    string
		req     planning.SaveHouseholdEntityRequest
		wantPtr string
	}{
		{"empty_id", planning.SaveHouseholdEntityRequest{Payload: planning.HouseholdEntity{ID: "", Kind: planning.HouseholdEntityPerson, DisplayName: "A"}, EffectiveAt: "2026-06-01"}, "/payload/id"},
		{"bad_kind", planning.SaveHouseholdEntityRequest{Payload: planning.HouseholdEntity{ID: "a", Kind: "joint", DisplayName: "A"}, EffectiveAt: "2026-06-01"}, "/payload/kind"},
		{"empty_display_name", planning.SaveHouseholdEntityRequest{Payload: planning.HouseholdEntity{ID: "a", Kind: planning.HouseholdEntityPerson, DisplayName: ""}, EffectiveAt: "2026-06-01"}, "/payload/displayName"},
		{"bad_effective_at", planning.SaveHouseholdEntityRequest{Payload: validPayload, EffectiveAt: "2026-02-30"}, "/effectiveAt"},
		{"zero_revision_literal", planning.SaveHouseholdEntityRequest{Payload: validPayload, EffectiveAt: "2026-06-01", ExpectedRevision: "0"}, "/expectedRevision"},
		{"control_actor", planning.SaveHouseholdEntityRequest{Payload: validPayload, EffectiveAt: "2026-06-01", ActorEntityID: "bad\nid"}, "/actorEntityId"},
		{"long_source_doc", planning.SaveHouseholdEntityRequest{Payload: validPayload, EffectiveAt: "2026-06-01", SourceDocID: tooLong}, "/sourceDocId"},
		{"control_proposal", planning.SaveHouseholdEntityRequest{Payload: validPayload, EffectiveAt: "2026-06-01", ProposalID: "p\x001"}, "/proposalId"},
	}
	stateBefore := mustHouseholdState(t, ctx, h)
	for _, tc := range badSaves {
		t.Run("save_"+tc.name, func(t *testing.T) {
			_, err := h.SaveHouseholdEntity(ctx, tc.req)
			assertOwnershipInvalidPointer(t, err, tc.wantPtr)
		})
	}

	badArchives := []struct {
		name    string
		req     planning.ArchiveHouseholdEntityRequest
		wantPtr string
	}{
		{"empty_id", planning.ArchiveHouseholdEntityRequest{ID: "", EffectiveAt: "2026-06-01", ExpectedRevision: "1"}, "/id"},
		{"bad_effective_at", planning.ArchiveHouseholdEntityRequest{ID: "alex", EffectiveAt: "bad", ExpectedRevision: "1"}, "/effectiveAt"},
		{"empty_revision", planning.ArchiveHouseholdEntityRequest{ID: "alex", EffectiveAt: "2026-06-01", ExpectedRevision: ""}, "/expectedRevision"},
		{"zero_revision", planning.ArchiveHouseholdEntityRequest{ID: "alex", EffectiveAt: "2026-06-01", ExpectedRevision: "0"}, "/expectedRevision"},
		{"bad_provenance", planning.ArchiveHouseholdEntityRequest{ID: "alex", EffectiveAt: "2026-06-01", ExpectedRevision: "1", ProposalID: tooLong}, "/proposalId"},
	}
	for _, tc := range badArchives {
		t.Run("archive_"+tc.name, func(t *testing.T) {
			_, err := h.ArchiveHouseholdEntity(ctx, tc.req)
			assertOwnershipInvalidPointer(t, err, tc.wantPtr)
		})
	}

	_, err = h.GetHouseholdEntity(ctx, " bad ")
	assertOwnershipInvalidPointer(t, err, "/id")

	stateAfter := mustHouseholdState(t, ctx, h)
	if stateAfter.Digest != stateBefore.Digest || stateAfter.HouseholdEntities.Count != 0 {
		t.Fatalf("invalid operations mutated store state: before=%+v after=%+v", stateBefore.HouseholdEntities, stateAfter.HouseholdEntities)
	}
}

func TestHouseholdEntityConcurrentReplaceAndCreate(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)

			const workers = 8
			// 1. Concurrent create at empty expectedRevision: exactly one winner, rest ErrAlreadyExists.
			startCreate := make(chan struct{})
			createErrs := make([]error, workers)
			var wg sync.WaitGroup
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					<-startCreate
					_, createErrs[idx] = h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
						Payload:     planning.HouseholdEntity{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex"},
						EffectiveAt: "2026-06-01",
					})
				}(i)
			}
			close(startCreate)
			wg.Wait()

			createWins, alreadyCount := 0, 0
			for _, err := range createErrs {
				switch {
				case err == nil:
					createWins++
				case errors.Is(err, planning.ErrAlreadyExists):
					alreadyCount++
				default:
					t.Fatalf("unexpected concurrent create err: %v", err)
				}
			}
			if createWins != 1 || alreadyCount != workers-1 {
				t.Fatalf("concurrent create: wins=%d already=%d, want 1 and %d", createWins, alreadyCount, workers-1)
			}

			// 2. Concurrent replace at revision "1": exactly one winner (rev "2"), rest ErrRevisionConflict.
			startReplace := make(chan struct{})
			replaceErrs := make([]error, workers)
			winners := make([]string, workers)
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					name := "Alex Worker " + string(rune('A'+idx))
					<-startReplace
					env, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
						Payload:          planning.HouseholdEntity{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: name},
						EffectiveAt:      "2026-06-02",
						ExpectedRevision: "1",
					})
					replaceErrs[idx] = err
					if err == nil {
						winners[idx] = env.Payload.DisplayName
					}
				}(i)
			}
			close(startReplace)
			wg.Wait()

			replaceWins, conflictCount := 0, 0
			var winnerName string
			for i, err := range replaceErrs {
				switch {
				case err == nil:
					replaceWins++
					winnerName = winners[i]
				case errors.Is(err, planning.ErrRevisionConflict):
					conflictCount++
				default:
					t.Fatalf("unexpected concurrent replace err: %v", err)
				}
			}
			if replaceWins != 1 || conflictCount != workers-1 {
				t.Fatalf("concurrent replace: wins=%d conflicts=%d, want 1 and %d", replaceWins, conflictCount, workers-1)
			}

			// Stale retry with observed rev "2" succeeds at rev "3".
			got, err := h.GetHouseholdEntity(ctx, "alex")
			if err != nil || got.Revision != "2" || got.Payload.DisplayName != winnerName {
				t.Fatalf("GetHouseholdEntity after concurrent replace = (%+v, %v), want rev 2 %q", got, err, winnerName)
			}
			retried, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:          planning.HouseholdEntity{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Final"},
				EffectiveAt:      "2026-06-03",
				ExpectedRevision: got.Revision,
			})
			if err != nil || retried.Revision != "3" || retried.Payload.DisplayName != "Alex Final" {
				t.Fatalf("retry replace = (%+v, %v), want rev 3", retried, err)
			}

			revs := readOwnershipRevisions[planning.HouseholdEntity](t, ctx, st, "v1/householdentityrev", "alex")
			if len(revs) != 3 {
				t.Fatalf("expected 3 revisions in history, got %d", len(revs))
			}
			assertStoreClean(t, ctx, st)
		})
	}
}

func TestHouseholdEntityArchiveProtectionAndKindChangeGuard(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)

			// Seed Alex, Ren, Kit, Jo, Elm Trust, and escaped-ID person "A:B 1".
			for _, ent := range []planning.HouseholdEntity{
				{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				{ID: "ren", Kind: planning.HouseholdEntityPerson, DisplayName: "Ren Rivera"},
				{ID: "kit", Kind: planning.HouseholdEntityPerson, DisplayName: "Kit Rivera"},
				{ID: "jo", Kind: planning.HouseholdEntityPerson, DisplayName: "Jo Rivera"},
				{ID: "elm", Kind: planning.HouseholdEntityTrust, DisplayName: "Elm Trust"},
				{ID: "A:B 1", Kind: planning.HouseholdEntityPerson, DisplayName: "Escaped Principal"},
			} {
				if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
					Payload:     ent,
					EffectiveAt: "2026-06-01",
				}); err != nil {
					t.Fatalf("seed %s: %v", ent.ID, err)
				}
			}

			// Create joint trust referencing elm (subject), alex & ren (grantor/trustee), jo (successor_trustee).
			trustEnv, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload: planning.EstateInstrument{
					ID:          "elm-trust",
					Kind:        planning.EstateInstrumentRevocableTrust,
					SubjectRefs: []planning.AssetRef{"entity:elm"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleGrantor, EntityRef: "entity:alex", Priority: 1},
						{Role: planning.EstateRoleGrantor, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
						{Role: planning.EstateRoleTrustee, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleSuccessorTrustee, EntityRef: "entity:jo", Priority: 2},
					},
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatalf("save elm-trust: %v", err)
			}

			// Create will referencing "A:B 1" (subject), ren (executor), jo (guardian), kit (ward).
			willEnv, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload: planning.EstateInstrument{
					ID:          "escaped-will",
					Kind:        planning.EstateInstrumentWill,
					SubjectRefs: []planning.AssetRef{"entity:A%3AB%201"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleExecutor, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1, WardRef: "entity:kit"},
					},
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatalf("save escaped-will: %v", err)
			}

			stateBefore := mustHouseholdState(t, ctx, h)

			// Archiving any referenced entity (subject, appointee, ward, escaped-ID) is rejected atomically.
			for _, id := range []string{"elm", "alex", "ren", "jo", "kit", "A:B 1"} {
				_, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
					ID:               id,
					EffectiveAt:      "2026-06-05",
					ExpectedRevision: "1",
				})
				assertOwnershipInvalidPointer(t, err, "/id")
			}

			// Changing kind of referenced entity to an incompatible kind is rejected atomically.
			_, err = h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:          planning.HouseholdEntity{ID: "elm", Kind: planning.HouseholdEntityPerson, DisplayName: "Elm"},
				EffectiveAt:      "2026-06-05",
				ExpectedRevision: "1",
			})
			assertOwnershipInvalidPointer(t, err, "/payload/kind")

			_, err = h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:          planning.HouseholdEntity{ID: "kit", Kind: planning.HouseholdEntityTrust, DisplayName: "Kit"},
				EffectiveAt:      "2026-06-05",
				ExpectedRevision: "1",
			})
			assertOwnershipInvalidPointer(t, err, "/payload/kind")

			_, err = h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:          planning.HouseholdEntity{ID: "jo", Kind: planning.HouseholdEntityLLC, DisplayName: "Jo"},
				EffectiveAt:      "2026-06-05",
				ExpectedRevision: "1",
			})
			assertOwnershipInvalidPointer(t, err, "/payload/kind")

			// All failed writes must leave state unchanged.
			if got := mustHouseholdState(t, ctx, h); got.Digest != stateBefore.Digest {
				t.Fatalf("rejected archive/kind-change mutated state")
			}

			// Once the referencing instrument is archived, archiving the unreferenced entity succeeds.
			if _, err := h.ArchiveEstateInstrument(ctx, planning.ArchiveEstateInstrumentRequest{
				ID:               willEnv.Payload.ID,
				EffectiveAt:      "2026-06-10",
				ExpectedRevision: willEnv.Revision,
			}); err != nil {
				t.Fatalf("archive escaped-will: %v", err)
			}
			// kit and A:B 1 are no longer referenced; jo is still referenced by elm-trust.
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "kit",
				EffectiveAt:      "2026-06-10",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatalf("archive unreferenced kit: %v", err)
			}
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "A:B 1",
				EffectiveAt:      "2026-06-10",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatalf("archive unreferenced A:B 1: %v", err)
			}
			_, err = h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "jo",
				EffectiveAt:      "2026-06-10",
				ExpectedRevision: "1",
			})
			assertOwnershipInvalidPointer(t, err, "/id")

			// Archive elm-trust, then jo and elm can be archived cleanly.
			if _, err := h.ArchiveEstateInstrument(ctx, planning.ArchiveEstateInstrumentRequest{
				ID:               trustEnv.Payload.ID,
				EffectiveAt:      "2026-06-11",
				ExpectedRevision: trustEnv.Revision,
			}); err != nil {
				t.Fatalf("archive elm-trust: %v", err)
			}
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "elm",
				EffectiveAt:      "2026-06-11",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatalf("archive elm after trust archived: %v", err)
			}
			assertStoreClean(t, ctx, st)
		})
	}
}

func TestHouseholdEntityFailClosedFutureSchemaVersion(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)

			futureEnvJSON := `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T00:00:00Z","payload":{"id":"future-ent","kind":"person","displayName":"Future Person"}}`
			futureRow, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnvJSON})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(tx household.Writer) error {
				if err := tx.Put(household.Key{Collection: "v1/householdentity", Parts: []string{"future-ent"}}, futureRow); err != nil {
					return err
				}
				return tx.Put(household.Key{Collection: "v1/householdentityrev", Parts: []string{"future-ent", storage.FormatRevisionKey(1)}}, futureRow)
			}); err != nil {
				t.Fatal(err)
			}

			stateBefore := mustHouseholdState(t, ctx, h)

			if _, err := h.GetHouseholdEntity(ctx, "future-ent"); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("Get v99 err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.ListHouseholdEntities(ctx); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("List v99 err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:          planning.HouseholdEntity{ID: "future-ent", Kind: planning.HouseholdEntityPerson, DisplayName: "Overwrite"},
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("Save replace v99 err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "future-ent", Kind: planning.HouseholdEntityPerson, DisplayName: "Recreate"},
				EffectiveAt: "2026-06-02",
			}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("Save create v99 err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "future-ent",
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("Archive v99 err = %v, want ErrUnsupportedSchemaVersion", err)
			}

			// Tombstoned v99 record in history only (absent from current) also fails closed on create.
			futureTombJSON := `{"schemaVersion":99,"revision":"2","status":"tombstoned","effectiveAt":"2026-06-02","recordedAt":"2026-06-02T00:00:00Z","payload":null}`
			futureTombRow, err := json.Marshal(storage.RevisionRecord{Revision: 2, Envelope: futureTombJSON})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(tx household.Writer) error {
				return tx.Put(household.Key{Collection: "v1/householdentityrev", Parts: []string{"future-tomb", storage.FormatRevisionKey(2)}}, futureTombRow)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "future-tomb", Kind: planning.HouseholdEntityPerson, DisplayName: "Tomb"},
				EffectiveAt: "2026-06-03",
			}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("Save create over v99 tombstone err = %v, want ErrUnsupportedSchemaVersion", err)
			}

			// Verify future-ent row itself was never modified.
			if err := st.View(ctx, func(r household.Reader) error {
				raw, err := r.Get(household.Key{Collection: "v1/householdentity", Parts: []string{"future-ent"}})
				if err != nil {
					return err
				}
				var rec storage.RevisionRecord
				if err := json.Unmarshal(raw, &rec); err != nil {
					return err
				}
				if rec.Revision != 1 || rec.Envelope != futureEnvJSON {
					t.Fatalf("future-ent row was mutated: %+v", rec)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if stateBefore.HouseholdEntities.Count != 2 { // 1 current + 1 revision before future-tomb added
				t.Fatalf("unexpected initial entity count = %d", stateBefore.HouseholdEntities.Count)
			}
		})
	}
}

func TestHouseholdEntityArchiveAndKindChangeBlockedByActiveInsurancePolicy(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)

			insuredEnv, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex"},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatal(err)
			}
			ownerEnv, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "trust-ilit", Kind: planning.HouseholdEntityTrust, DisplayName: "ILIT"},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatal(err)
			}
			primBenEnv, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "sam", Kind: planning.HouseholdEntityPerson, DisplayName: "Sam"},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatal(err)
			}
			contBenEnv, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "jordan", Kind: planning.HouseholdEntityPerson, DisplayName: "Jordan"},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatal(err)
			}

			polEnv, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload: planning.InsurancePolicy{
					ID:                "term-guard-1",
					Kind:              planning.InsurancePolicyTermLife,
					Carrier:           "Acme Life",
					PolicyNumber:      "TL-GUARD",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "trust-ilit",
					CoverageAmount:    planning.USDFromCents(100000000),
					Deductible:        planning.USDFromCents(0),
					AnnualPremium:     planning.USDFromCents(150000),
					RenewalDate:       "2027-06-01",
					TermEndDate:       "2046-06-01",
					Beneficiaries: &planning.PolicyBeneficiaries{
						Primary:    []planning.PolicyBeneficiaryShare{{EntityID: "sam", Bps: 10000}},
						Contingent: []planning.PolicyBeneficiaryShare{{EntityID: "jordan", Bps: 10000}},
					},
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy: %v", err)
			}

			entCountBefore := countCollectionRows(t, st, "v1/householdentity")
			entRevCountBefore := countCollectionRows(t, st, "v1/householdentityrev")

			// Archiving any entity referenced via insuredEntityId, ownerEntityId, primary, or contingent
			// must fail atomically with /id JSON Pointer and 0 mutations.
			for _, tc := range []struct {
				role string
				env  planning.VersionedEnvelope[planning.HouseholdEntity]
			}{
				{"insured", insuredEnv},
				{"owner", ownerEnv},
				{"primary_beneficiary", primBenEnv},
				{"contingent_beneficiary", contBenEnv},
			} {
				t.Run("archive_blocked_"+tc.role, func(t *testing.T) {
					_, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
						ID:               tc.env.Payload.ID,
						EffectiveAt:      "2026-06-05",
						ExpectedRevision: tc.env.Revision,
					})
					assertOwnershipInvalidPointer(t, err, "/id")
					if countCollectionRows(t, st, "v1/householdentity") != entCountBefore || countCollectionRows(t, st, "v1/householdentityrev") != entRevCountBefore {
						t.Fatalf("blocked archive (%s) mutated household entity tables", tc.role)
					}
				})
			}

			// Changing insured person's kind to trust while active term_life policy requires person -> rejected at /payload/kind with 0 mutations.
			_, err = h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:          planning.HouseholdEntity{ID: "alex", Kind: planning.HouseholdEntityTrust, DisplayName: "Alex Trust"},
				EffectiveAt:      "2026-06-05",
				ExpectedRevision: insuredEnv.Revision,
			})
			assertOwnershipInvalidPointer(t, err, "/payload/kind")
			if countCollectionRows(t, st, "v1/householdentityrev") != entRevCountBefore {
				t.Fatal("blocked kind change mutated householdentityrev")
			}

			// Changing owner trust's kind to llc is still allowed because ownerEntityId accepts any active entity kind.
			ownerRev2, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:          planning.HouseholdEntity{ID: "trust-ilit", Kind: planning.HouseholdEntityLLC, DisplayName: "ILIT LLC"},
				EffectiveAt:      "2026-06-06",
				ExpectedRevision: ownerEnv.Revision,
			})
			if err != nil {
				t.Fatalf("allowed owner kind change failed: %v", err)
			}

			// Once the InsurancePolicy is archived, all 4 referenced entities can be archived cleanly.
			if _, err := h.ArchiveInsurancePolicy(ctx, planning.ArchiveInsurancePolicyRequest{
				ID:               "term-guard-1",
				EffectiveAt:      "2026-06-10",
				ExpectedRevision: polEnv.Revision,
			}); err != nil {
				t.Fatalf("ArchiveInsurancePolicy: %v", err)
			}
			for _, env := range []planning.VersionedEnvelope[planning.HouseholdEntity]{insuredEnv, ownerRev2, primBenEnv, contBenEnv} {
				if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
					ID:               env.Payload.ID,
					EffectiveAt:      "2026-06-11",
					ExpectedRevision: env.Revision,
				}); err != nil {
					t.Fatalf("ArchiveHouseholdEntity(%s) after policy archive: %v", env.Payload.ID, err)
				}
			}
		})
	}
}
