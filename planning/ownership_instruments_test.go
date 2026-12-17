package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func seedFamilyEntities(t *testing.T, ctx context.Context, h *planning.Household) {
	t.Helper()
	entities := []planning.HouseholdEntity{
		{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
		{ID: "ren", Kind: planning.HouseholdEntityPerson, DisplayName: "Ren Rivera"},
		{ID: "kit", Kind: planning.HouseholdEntityPerson, DisplayName: "Kit Rivera"},
		{ID: "jo", Kind: planning.HouseholdEntityPerson, DisplayName: "Jo Rivera"},
		{ID: "elm", Kind: planning.HouseholdEntityTrust, DisplayName: "Elm Revocable Living Trust"},
		{ID: "ilit", Kind: planning.HouseholdEntityTrust, DisplayName: "Rivera Irrevocable Life Insurance Trust"},
		{ID: "oak-llc", Kind: planning.HouseholdEntityLLC, DisplayName: "Oak Holdings LLC"},
		{ID: "est-1", Kind: planning.HouseholdEntityEstate, DisplayName: "Estate of Alex Rivera"},
		{ID: "A:B 1", Kind: planning.HouseholdEntityPerson, DisplayName: "Legacy Escaped Person"},
	}
	for _, e := range entities {
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			Payload:     e,
			EffectiveAt: "2026-06-01",
		}); err != nil {
			t.Fatalf("seed entity %s: %v", e.ID, err)
		}
	}
}

func TestEstateInstrumentFamilyScenarioAndCRUD(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)
			seedFamilyEntities(t, ctx, h)

			// Empty list returns non-nil empty slice.
			initial, err := h.ListEstateInstruments(ctx)
			if err != nil || initial == nil || len(initial) != 0 {
				t.Fatalf("initial ListEstateInstruments = (%v, %v), want non-nil empty slice", initial, err)
			}

			// Create all 5 instrument kinds in unsorted order, including joint trust with
			// priority-1 co-grantors/co-trustees, priority-2 successor trustee, will with
			// executor + Kit guardian, fin_poa, med_poa, and nil Appointments normalization.
			instruments := []planning.EstateInstrument{
				{
					ID:          "ren-med-poa",
					Kind:        planning.EstateInstrumentMedPOA,
					SubjectRefs: []planning.AssetRef{"entity:ren"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleAgent, EntityRef: "entity:alex", Priority: 1},
						{Role: planning.EstateRoleAgent, EntityRef: "entity:jo", Priority: 2},
					},
				},
				{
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
				{
					ID:          "alex-will",
					Kind:        planning.EstateInstrumentWill,
					SubjectRefs: []planning.AssetRef{"entity:alex"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleExecutor, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleExecutor, EntityRef: "entity:jo", Priority: 2},
						{Role: planning.EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1, WardRef: "entity:kit"},
					},
				},
				{
					ID:          "alex-fin-poa",
					Kind:        planning.EstateInstrumentFinPOA,
					SubjectRefs: []planning.AssetRef{"entity:alex"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleAgent, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleAgent, EntityRef: "entity:jo", Priority: 2},
					},
				},
				{
					ID:          "ilit-trust",
					Kind:        planning.EstateInstrumentIrrevocableTrust,
					SubjectRefs: []planning.AssetRef{"entity:ilit"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleGrantor, EntityRef: "entity:alex", Priority: 1},
						{Role: planning.EstateRoleTrustee, EntityRef: "entity:jo", Priority: 1},
					},
				},
				{
					ID:           "escaped-poa",
					Kind:         planning.EstateInstrumentFinPOA,
					SubjectRefs:  []planning.AssetRef{"entity:A%3AB%201"},
					Appointments: nil, // verifies nil slice normalizes to []
				},
			}

			for _, inst := range instruments {
				saved, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
					Payload:       inst,
					EffectiveAt:   "2026-06-01",
					ActorEntityID: "entity:alex",
					SourceDocID:   "doc:signing-packet",
					ProposalID:    "prop-estate-1",
				})
				if err != nil {
					t.Fatalf("SaveEstateInstrument(%s): %v", inst.ID, err)
				}
				wantPayload := inst
				if wantPayload.Appointments == nil {
					wantPayload.Appointments = []planning.EstateAppointment{}
				}
				if saved.SchemaVersion != 1 || saved.Revision != "1" || saved.Status != planning.EnvelopeStatusActive ||
					saved.EffectiveAt != "2026-06-01" || saved.ActorEntityID != "entity:alex" ||
					saved.SourceDocID != "doc:signing-packet" || saved.ProposalID != "prop-estate-1" ||
					!reflect.DeepEqual(saved.Payload, wantPayload) {
					t.Fatalf("unexpected saved instrument %s: %+v", inst.ID, saved)
				}
				got, err := h.GetEstateInstrument(ctx, inst.ID)
				if err != nil || !reflect.DeepEqual(got, saved) {
					t.Fatalf("GetEstateInstrument(%s) = (%+v, %v), want %+v", inst.ID, got, err, saved)
				}
			}

			// List returns active instruments in ascending ID order.
			list, err := h.ListEstateInstruments(ctx)
			if err != nil {
				t.Fatalf("ListEstateInstruments: %v", err)
			}
			wantOrder := []string{"alex-fin-poa", "alex-will", "elm-trust", "escaped-poa", "ilit-trust", "ren-med-poa"}
			if len(list) != len(wantOrder) {
				t.Fatalf("list len = %d, want %d", len(list), len(wantOrder))
			}
			for i, wantID := range wantOrder {
				if list[i].Payload.ID != wantID {
					t.Fatalf("list[%d].ID = %q, want %q", i, list[i].Payload.ID, wantID)
				}
			}

			// Replace alex-will at rev "1" -> rev "2" adding secondary guardian; rev 1 stays immutable.
			updatedWill := planning.EstateInstrument{
				ID:          "alex-will",
				Kind:        planning.EstateInstrumentWill,
				SubjectRefs: []planning.AssetRef{"entity:alex"},
				Appointments: []planning.EstateAppointment{
					{Role: planning.EstateRoleExecutor, EntityRef: "entity:ren", Priority: 1},
					{Role: planning.EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1, WardRef: "entity:kit"},
					{Role: planning.EstateRoleGuardian, EntityRef: "entity:ren", Priority: 2, WardRef: "entity:kit"},
				},
			}
			rev2, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload:          updatedWill,
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: "1",
			})
			if err != nil || rev2.Revision != "2" || !reflect.DeepEqual(rev2.Payload, updatedWill) {
				t.Fatalf("replace alex-will = (%+v, %v)", rev2, err)
			}
			willRevs := readOwnershipRevisions[planning.EstateInstrument](t, ctx, st, "v1/estateinstrumentrev", "alex-will")
			if len(willRevs) != 2 || len(willRevs[0].Payload.Appointments) != 3 || willRevs[0].Payload.Appointments[1].Role != planning.EstateRoleExecutor ||
				willRevs[1].Revision != "2" || willRevs[1].Payload.Appointments[2].Role != planning.EstateRoleGuardian {
				t.Fatalf("unexpected alex-will history: %+v", willRevs)
			}

			// Duplicate create -> ErrAlreadyExists; stale replace -> ErrRevisionConflict; missing replace/get/archive -> ErrNotFound.
			stateBefore := mustHouseholdState(t, ctx, h)
			if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload:     updatedWill,
				EffectiveAt: "2026-06-20",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("duplicate create instrument err = %v, want ErrAlreadyExists", err)
			}
			if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload:          updatedWill,
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale replace instrument err = %v, want ErrRevisionConflict", err)
			}
			if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload: planning.EstateInstrument{
					ID:           "missing-will",
					Kind:         planning.EstateInstrumentWill,
					SubjectRefs:  []planning.AssetRef{"entity:alex"},
					Appointments: []planning.EstateAppointment{},
				},
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("replace missing instrument err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetEstateInstrument(ctx, "missing-will"); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("Get missing instrument err = %v, want ErrNotFound", err)
			}
			if _, err := h.ArchiveEstateInstrument(ctx, planning.ArchiveEstateInstrumentRequest{
				ID:               "missing-will",
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("Archive missing instrument err = %v, want ErrNotFound", err)
			}
			if _, err := h.ArchiveEstateInstrument(ctx, planning.ArchiveEstateInstrumentRequest{
				ID:               "alex-will",
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("Archive stale instrument err = %v, want ErrRevisionConflict", err)
			}
			if got := mustHouseholdState(t, ctx, h); got.Digest != stateBefore.Digest {
				t.Fatalf("failed instrument writes mutated HouseholdState")
			}

			// Archive escaped-poa -> rev "2" tombstoned, hidden from Get/List, ID remains reserved.
			archived, err := h.ArchiveEstateInstrument(ctx, planning.ArchiveEstateInstrumentRequest{
				ID:               "escaped-poa",
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
				ActorEntityID:    "entity:alex",
			})
			if err != nil || archived.Revision != "2" || archived.Status != planning.EnvelopeStatusTombstoned || archived.Payload.ID != "escaped-poa" {
				t.Fatalf("ArchiveEstateInstrument(escaped-poa) = (%+v, %v)", archived, err)
			}
			if _, err := h.GetEstateInstrument(ctx, "escaped-poa"); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("Get archived instrument err = %v, want ErrNotFound", err)
			}
			afterList, err := h.ListEstateInstruments(ctx)
			if err != nil || len(afterList) != len(wantOrder)-1 {
				t.Fatalf("ListEstateInstruments after archive = (%d, %v), want %d", len(afterList), err, len(wantOrder)-1)
			}
			if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload: planning.EstateInstrument{
					ID:           "escaped-poa",
					Kind:         planning.EstateInstrumentFinPOA,
					SubjectRefs:  []planning.AssetRef{"entity:alex"},
					Appointments: []planning.EstateAppointment{},
				},
				EffectiveAt: "2026-07-02",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("recreate archived instrument ID err = %v, want ErrAlreadyExists", err)
			}
			if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload: planning.EstateInstrument{
					ID:           "escaped-poa",
					Kind:         planning.EstateInstrumentFinPOA,
					SubjectRefs:  []planning.AssetRef{"entity:alex"},
					Appointments: []planning.EstateAppointment{},
				},
				EffectiveAt:      "2026-07-02",
				ExpectedRevision: "2",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("replace archived instrument ID err = %v, want ErrNotFound", err)
			}

			assertStoreClean(t, ctx, st)
		})
	}
}

func TestEstateInstrumentEntityResolutionAndKindValidation(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)
			seedFamilyEntities(t, ctx, h)

			// Seed and archive one person and one trust so we test archived refs specifically.
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "gone-person", Kind: planning.HouseholdEntityPerson, DisplayName: "Gone Person"},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "gone-person",
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "gone-trust", Kind: planning.HouseholdEntityTrust, DisplayName: "Gone Trust"},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "gone-trust",
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatal(err)
			}

			stateBefore := mustHouseholdState(t, ctx, h)

			cases := []struct {
				name    string
				req     planning.SaveEstateInstrumentRequest
				wantPtr string
			}{
				{
					name: "unresolvable_subject",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:           "bad-1",
							Kind:         planning.EstateInstrumentWill,
							SubjectRefs:  []planning.AssetRef{"entity:unknown"},
							Appointments: []planning.EstateAppointment{},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/subjectRefs/0",
				},
				{
					name: "archived_subject",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:           "bad-2",
							Kind:         planning.EstateInstrumentRevocableTrust,
							SubjectRefs:  []planning.AssetRef{"entity:gone-trust"},
							Appointments: []planning.EstateAppointment{},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/subjectRefs/0",
				},
				{
					name: "person_as_revocable_trust_subject",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:           "bad-3",
							Kind:         planning.EstateInstrumentRevocableTrust,
							SubjectRefs:  []planning.AssetRef{"entity:alex"},
							Appointments: []planning.EstateAppointment{},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/subjectRefs/0",
				},
				{
					name: "llc_as_irrevocable_trust_subject",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:           "bad-4",
							Kind:         planning.EstateInstrumentIrrevocableTrust,
							SubjectRefs:  []planning.AssetRef{"entity:oak-llc"},
							Appointments: []planning.EstateAppointment{},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/subjectRefs/0",
				},
				{
					name: "trust_as_will_principal",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:           "bad-5",
							Kind:         planning.EstateInstrumentWill,
							SubjectRefs:  []planning.AssetRef{"entity:elm"},
							Appointments: []planning.EstateAppointment{},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/subjectRefs/0",
				},
				{
					name: "estate_as_fin_poa_principal",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:           "bad-6",
							Kind:         planning.EstateInstrumentFinPOA,
							SubjectRefs:  []planning.AssetRef{"entity:est-1"},
							Appointments: []planning.EstateAppointment{},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/subjectRefs/0",
				},
				{
					name: "trust_as_med_poa_principal",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:           "bad-7",
							Kind:         planning.EstateInstrumentMedPOA,
							SubjectRefs:  []planning.AssetRef{"entity:elm"},
							Appointments: []planning.EstateAppointment{},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/subjectRefs/0",
				},
				{
					name: "unresolvable_appointment_entity",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:          "bad-8",
							Kind:        planning.EstateInstrumentRevocableTrust,
							SubjectRefs: []planning.AssetRef{"entity:elm"},
							Appointments: []planning.EstateAppointment{
								{Role: planning.EstateRoleTrustee, EntityRef: "entity:missing", Priority: 1},
							},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/appointments/0/entityRef",
				},
				{
					name: "archived_appointment_entity",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:          "bad-9",
							Kind:        planning.EstateInstrumentWill,
							SubjectRefs: []planning.AssetRef{"entity:alex"},
							Appointments: []planning.EstateAppointment{
								{Role: planning.EstateRoleExecutor, EntityRef: "entity:gone-person", Priority: 1},
							},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/appointments/0/entityRef",
				},
				{
					name: "non_person_appointment_entity",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:          "bad-10",
							Kind:        planning.EstateInstrumentRevocableTrust,
							SubjectRefs: []planning.AssetRef{"entity:elm"},
							Appointments: []planning.EstateAppointment{
								{Role: planning.EstateRoleTrustee, EntityRef: "entity:oak-llc", Priority: 1},
							},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/appointments/0/entityRef",
				},
				{
					name: "unresolvable_guardian_ward",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:          "bad-11",
							Kind:        planning.EstateInstrumentWill,
							SubjectRefs: []planning.AssetRef{"entity:alex"},
							Appointments: []planning.EstateAppointment{
								{Role: planning.EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1, WardRef: "entity:missing-kid"},
							},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/appointments/0/wardRef",
				},
				{
					name: "archived_guardian_ward",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:          "bad-12",
							Kind:        planning.EstateInstrumentWill,
							SubjectRefs: []planning.AssetRef{"entity:alex"},
							Appointments: []planning.EstateAppointment{
								{Role: planning.EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1, WardRef: "entity:gone-person"},
							},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/appointments/0/wardRef",
				},
				{
					name: "non_person_guardian_ward",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:          "bad-13",
							Kind:        planning.EstateInstrumentWill,
							SubjectRefs: []planning.AssetRef{"entity:alex"},
							Appointments: []planning.EstateAppointment{
								{Role: planning.EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1, WardRef: "entity:elm"},
							},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/appointments/0/wardRef",
				},
				{
					name: "duplicate_appointment",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:          "bad-14",
							Kind:        planning.EstateInstrumentRevocableTrust,
							SubjectRefs: []planning.AssetRef{"entity:elm"},
							Appointments: []planning.EstateAppointment{
								{Role: planning.EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
								{Role: planning.EstateRoleTrustee, EntityRef: "entity:alex", Priority: 2},
							},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/appointments/1",
				},
				{
					name: "wrong_role_for_kind",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:          "bad-15",
							Kind:        planning.EstateInstrumentFinPOA,
							SubjectRefs: []planning.AssetRef{"entity:alex"},
							Appointments: []planning.EstateAppointment{
								{Role: planning.EstateRoleExecutor, EntityRef: "entity:ren", Priority: 1},
							},
						},
						EffectiveAt: "2026-06-03",
					},
					wantPtr: "/payload/appointments/0/role",
				},
				{
					name: "bad_effective_at",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:           "bad-16",
							Kind:         planning.EstateInstrumentWill,
							SubjectRefs:  []planning.AssetRef{"entity:alex"},
							Appointments: []planning.EstateAppointment{},
						},
						EffectiveAt: "2026-13-01",
					},
					wantPtr: "/effectiveAt",
				},
				{
					name: "zero_expected_revision",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:           "bad-17",
							Kind:         planning.EstateInstrumentWill,
							SubjectRefs:  []planning.AssetRef{"entity:alex"},
							Appointments: []planning.EstateAppointment{},
						},
						EffectiveAt:      "2026-06-03",
						ExpectedRevision: "0",
					},
					wantPtr: "/expectedRevision",
				},
				{
					name: "long_provenance",
					req: planning.SaveEstateInstrumentRequest{
						Payload: planning.EstateInstrument{
							ID:           "bad-18",
							Kind:         planning.EstateInstrumentWill,
							SubjectRefs:  []planning.AssetRef{"entity:alex"},
							Appointments: []planning.EstateAppointment{},
						},
						EffectiveAt: "2026-06-03",
						SourceDocID: strings.Repeat("d", 129),
					},
					wantPtr: "/sourceDocId",
				},
			}

			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					_, err := h.SaveEstateInstrument(ctx, tc.req)
					assertOwnershipInvalidPointer(t, err, tc.wantPtr)
				})
			}

			// Verify zero mutations occurred to current, revision, or HouseholdState.
			stateAfter := mustHouseholdState(t, ctx, h)
			if stateAfter.Digest != stateBefore.Digest || stateAfter.EstateInstruments.Count != 0 {
				t.Fatalf("rejected instrument saves mutated state: before=%+v after=%+v", stateBefore.EstateInstruments, stateAfter.EstateInstruments)
			}
			assertStoreClean(t, ctx, st)
		})
	}
}

func TestEstateInstrumentStrictRequestJSON(t *testing.T) {
	ctx := t.Context()
	st := memory.New()
	h, err := planning.WithStore(st)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	var saveReq planning.SaveEstateInstrumentRequest
	assertOwnershipInvalidPointer(t, json.Unmarshal([]byte(`{"payload":{"id":"w","kind":"will","subjectRefs":["entity:alex"],"appointments":[]},"effectiveAt":"2026-06-01","unknown":1}`), &saveReq), "/unknown")
	assertOwnershipInvalidPointer(t, json.Unmarshal([]byte(`{"payload":{"id":"w","kind":"will","subjectRefs":["entity:alex"],"appointments":[]}}`), &saveReq), "/effectiveAt")

	var archReq planning.ArchiveEstateInstrumentRequest
	assertOwnershipInvalidPointer(t, json.Unmarshal([]byte(`{"id":"w","effectiveAt":"2026-06-01"}`), &archReq), "/expectedRevision")
	assertOwnershipInvalidPointer(t, json.Unmarshal([]byte(`{"id":"w","effectiveAt":"2026-06-01","expectedRevision":"1","extra":1}`), &archReq), "/extra")

	_, err = h.GetEstateInstrument(ctx, "")
	assertOwnershipInvalidPointer(t, err, "/id")
	_, err = h.ArchiveEstateInstrument(ctx, planning.ArchiveEstateInstrumentRequest{ID: "w", EffectiveAt: "2026-06-01", ExpectedRevision: ""})
	assertOwnershipInvalidPointer(t, err, "/expectedRevision")
}

func TestEstateInstrumentConcurrentReplaceAndStaleRetry(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)
			seedFamilyEntities(t, ctx, h)

			const workers = 8
			base := planning.EstateInstrument{
				ID:          "elm-trust",
				Kind:        planning.EstateInstrumentRevocableTrust,
				SubjectRefs: []planning.AssetRef{"entity:elm"},
				Appointments: []planning.EstateAppointment{
					{Role: planning.EstateRoleGrantor, EntityRef: "entity:alex", Priority: 1},
					{Role: planning.EstateRoleGrantor, EntityRef: "entity:ren", Priority: 1},
					{Role: planning.EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
					{Role: planning.EstateRoleTrustee, EntityRef: "entity:ren", Priority: 1},
				},
			}

			// 1. Concurrent create: 1 winner, N-1 ErrAlreadyExists.
			startCreate := make(chan struct{})
			createErrs := make([]error, workers)
			var wg sync.WaitGroup
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					<-startCreate
					_, createErrs[idx] = h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
						Payload:     base,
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

			// 2. Concurrent replace at rev "1": 1 winner (rev "2"), N-1 ErrRevisionConflict.
			startReplace := make(chan struct{})
			replaceErrs := make([]error, workers)
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					edited := base
					edited.Appointments = append(append([]planning.EstateAppointment(nil), base.Appointments...),
						planning.EstateAppointment{Role: planning.EstateRoleSuccessorTrustee, EntityRef: "entity:jo", Priority: idx + 2})
					<-startReplace
					_, replaceErrs[idx] = h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
						Payload:          edited,
						EffectiveAt:      "2026-06-02",
						ExpectedRevision: "1",
					})
				}(i)
			}
			close(startReplace)
			wg.Wait()

			replaceWins, conflicts := 0, 0
			for _, err := range replaceErrs {
				switch {
				case err == nil:
					replaceWins++
				case errors.Is(err, planning.ErrRevisionConflict):
					conflicts++
				default:
					t.Fatalf("unexpected concurrent replace err: %v", err)
				}
			}
			if replaceWins != 1 || conflicts != workers-1 {
				t.Fatalf("concurrent replace: wins=%d conflicts=%d, want 1 and %d", replaceWins, conflicts, workers-1)
			}

			// Stale retry after re-reading rev "2" succeeds at rev "3".
			cur, err := h.GetEstateInstrument(ctx, "elm-trust")
			if err != nil || cur.Revision != "2" {
				t.Fatalf("GetEstateInstrument after concurrent replace = (%+v, %v), want rev 2", cur, err)
			}
			finalInst := base
			finalInst.Appointments = append(append([]planning.EstateAppointment(nil), base.Appointments...),
				planning.EstateAppointment{Role: planning.EstateRoleSuccessorTrustee, EntityRef: "entity:jo", Priority: 2})
			retried, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload:          finalInst,
				EffectiveAt:      "2026-06-03",
				ExpectedRevision: cur.Revision,
			})
			if err != nil || retried.Revision != "3" {
				t.Fatalf("retry replace = (%+v, %v), want rev 3", retried, err)
			}

			revs := readOwnershipRevisions[planning.EstateInstrument](t, ctx, st, "v1/estateinstrumentrev", "elm-trust")
			if len(revs) != 3 {
				t.Fatalf("expected 3 revisions in history, got %d", len(revs))
			}
			assertStoreClean(t, ctx, st)
		})
	}
}

func TestEstateInstrumentFailClosedFutureSchemaVersion(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)
			seedFamilyEntities(t, ctx, h)

			futureInstJSON := `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T00:00:00Z","payload":{"id":"future-will","kind":"will","subjectRefs":["entity:alex"],"appointments":[]}}`
			futureInstRow, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureInstJSON})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(tx household.Writer) error {
				if err := tx.Put(household.Key{Collection: "v1/estateinstrument", Parts: []string{"future-will"}}, futureInstRow); err != nil {
					return err
				}
				return tx.Put(household.Key{Collection: "v1/estateinstrumentrev", Parts: []string{"future-will", storage.FormatRevisionKey(1)}}, futureInstRow)
			}); err != nil {
				t.Fatal(err)
			}

			if _, err := h.GetEstateInstrument(ctx, "future-will"); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("Get v99 instrument err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.ListEstateInstruments(ctx); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("List v99 instruments err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload: planning.EstateInstrument{
					ID:           "future-will",
					Kind:         planning.EstateInstrumentWill,
					SubjectRefs:  []planning.AssetRef{"entity:alex"},
					Appointments: []planning.EstateAppointment{},
				},
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("Save replace v99 instrument err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.ArchiveEstateInstrument(ctx, planning.ArchiveEstateInstrumentRequest{
				ID:               "future-will",
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("Archive v99 instrument err = %v, want ErrUnsupportedSchemaVersion", err)
			}

			// Archiving an entity when an active v99 instrument exists must fail closed!
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "alex",
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("ArchiveHouseholdEntity with v99 instrument err = %v, want ErrUnsupportedSchemaVersion", err)
			}

			// Saving an instrument that references a v99 entity must fail closed!
			futureEntJSON := `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T00:00:00Z","payload":{"id":"v99-person","kind":"person","displayName":"V99"}}`
			futureEntRow, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEntJSON})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(tx household.Writer) error {
				return tx.Put(household.Key{Collection: "v1/householdentity", Parts: []string{"v99-person"}}, futureEntRow)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload: planning.EstateInstrument{
					ID:           "new-will",
					Kind:         planning.EstateInstrumentWill,
					SubjectRefs:  []planning.AssetRef{"entity:v99-person"},
					Appointments: []planning.EstateAppointment{},
				},
				EffectiveAt: "2026-06-02",
			}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("Save instrument referencing v99 entity err = %v, want ErrUnsupportedSchemaVersion", err)
			}

			// Tombstoned v99 instrument in history only also fails closed on create.
			futureTombJSON := `{"schemaVersion":99,"revision":"2","status":"tombstoned","effectiveAt":"2026-06-02","recordedAt":"2026-06-02T00:00:00Z","payload":null}`
			futureTombRow, err := json.Marshal(storage.RevisionRecord{Revision: 2, Envelope: futureTombJSON})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(tx household.Writer) error {
				return tx.Put(household.Key{Collection: "v1/estateinstrumentrev", Parts: []string{"future-inst-tomb", storage.FormatRevisionKey(2)}}, futureTombRow)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload: planning.EstateInstrument{
					ID:           "future-inst-tomb",
					Kind:         planning.EstateInstrumentWill,
					SubjectRefs:  []planning.AssetRef{"entity:alex"},
					Appointments: []planning.EstateAppointment{},
				},
				EffectiveAt: "2026-06-03",
			}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("Save create over v99 instrument tombstone err = %v, want ErrUnsupportedSchemaVersion", err)
			}
		})
	}
}
