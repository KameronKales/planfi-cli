package planning

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

func assertInvalidPointer(t *testing.T, err error, wantPtr string) {
	t.Helper()
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("err = %v, want ErrInvalidInput", err)
	}
	gotPtr, ok := contractjson.Pointer(err)
	if !ok || gotPtr != wantPtr {
		t.Fatalf("pointer = (%q, %v), want (%q, true); err = %v", gotPtr, ok, wantPtr, err)
	}
}

func TestHouseholdEntityValidationAndJSON(t *testing.T) {
	// All four kinds are valid; coincident display names across distinct IDs are allowed.
	valid := []HouseholdEntity{
		{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"},
		{ID: "alex-jr", Kind: HouseholdEntityPerson, DisplayName: "Alex Rivera"},
		{ID: "elm", Kind: HouseholdEntityTrust, DisplayName: "Elm Revocable Living Trust"},
		{ID: "oak-llc", Kind: HouseholdEntityLLC, DisplayName: "Oak Holdings LLC"},
		{ID: "est-1", Kind: HouseholdEntityEstate, DisplayName: "Estate of Alex Rivera"},
	}
	for _, e := range valid {
		if err := e.Validate(); err != nil {
			t.Fatalf("HouseholdEntity(%+v).Validate() failed: %v", e, err)
		}
		ref, err := e.Ref()
		if err != nil {
			t.Fatalf("HouseholdEntity(%+v).Ref() failed: %v", e, err)
		}
		if ref.Kind() != AssetRefEntity {
			t.Fatalf("Ref() kind = %q, want entity", ref.Kind())
		}
		raw, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("Marshal failed: %v", err)
		}
		var decoded HouseholdEntity
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("Unmarshal failed: %v", err)
		}
		if decoded != e {
			t.Fatalf("round-trip %+v != %+v", decoded, e)
		}
	}

	// Invalid entity cases with exact JSON pointers.
	bad := []struct {
		name    string
		entity  HouseholdEntity
		wantPtr string
	}{
		{"empty_id", HouseholdEntity{ID: "", Kind: HouseholdEntityPerson, DisplayName: "Alex"}, "/id"},
		{"whitespace_id", HouseholdEntity{ID: " alex", Kind: HouseholdEntityPerson, DisplayName: "Alex"}, "/id"},
		{"control_id", HouseholdEntity{ID: "a\nb", Kind: HouseholdEntityPerson, DisplayName: "Alex"}, "/id"},
		{"invalid_kind", HouseholdEntity{ID: "alex", Kind: "individual", DisplayName: "Alex"}, "/kind"},
		{"empty_kind", HouseholdEntity{ID: "alex", Kind: "", DisplayName: "Alex"}, "/kind"},
		{"empty_name", HouseholdEntity{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: ""}, "/displayName"},
		{"whitespace_name", HouseholdEntity{ID: "alex", Kind: HouseholdEntityPerson, DisplayName: "Alex "}, "/displayName"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			assertInvalidPointer(t, tc.entity.Validate(), tc.wantPtr)
		})
	}

	// Strict JSON contract checks (unknown field, null, missing required field).
	var e HouseholdEntity
	assertInvalidPointer(t, json.Unmarshal([]byte(`{"id":"alex","kind":"person","displayName":"Alex","extra":true}`), &e), "/extra")
	assertInvalidPointer(t, json.Unmarshal([]byte(`{"id":"alex","kind":null,"displayName":"Alex"}`), &e), "/kind")
	assertInvalidPointer(t, json.Unmarshal([]byte(`{"id":"alex","kind":"person"}`), &e), "/displayName")
}

func TestEstateInstrumentValidationAndJSON(t *testing.T) {
	jointTrust := EstateInstrument{
		ID:          "elm-trust",
		Kind:        EstateInstrumentRevocableTrust,
		SubjectRefs: []AssetRef{"entity:elm"},
		Appointments: []EstateAppointment{
			{Role: EstateRoleGrantor, EntityRef: "entity:alex", Priority: 1},
			{Role: EstateRoleGrantor, EntityRef: "entity:ren", Priority: 1},
			{Role: EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
			{Role: EstateRoleTrustee, EntityRef: "entity:ren", Priority: 1},
			{Role: EstateRoleSuccessorTrustee, EntityRef: "entity:jo", Priority: 2},
		},
	}
	irrevTrust := EstateInstrument{
		ID:          "ilit-1",
		Kind:        EstateInstrumentIrrevocableTrust,
		SubjectRefs: []AssetRef{"entity:ilit"},
		Appointments: []EstateAppointment{
			{Role: EstateRoleGrantor, EntityRef: "entity:alex", Priority: 1},
			{Role: EstateRoleTrustee, EntityRef: "entity:jo", Priority: 1},
			{Role: EstateRoleSuccessorTrustee, EntityRef: "entity:pat", Priority: 2},
		},
	}
	will := EstateInstrument{
		ID:          "alex-will",
		Kind:        EstateInstrumentWill,
		SubjectRefs: []AssetRef{"entity:alex"},
		Appointments: []EstateAppointment{
			{Role: EstateRoleExecutor, EntityRef: "entity:ren", Priority: 1},
			{Role: EstateRoleExecutor, EntityRef: "entity:jo", Priority: 2},
			{Role: EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1, WardRef: "entity:kit"},
			{Role: EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1, WardRef: "entity:sam"},
			{Role: EstateRoleGuardian, EntityRef: "entity:pat", Priority: 2, WardRef: "entity:kit"},
		},
	}
	finPOA := EstateInstrument{
		ID:          "alex-fin-poa",
		Kind:        EstateInstrumentFinPOA,
		SubjectRefs: []AssetRef{"entity:alex"},
		Appointments: []EstateAppointment{
			{Role: EstateRoleAgent, EntityRef: "entity:ren", Priority: 1},
			{Role: EstateRoleAgent, EntityRef: "entity:jo", Priority: 2},
		},
	}
	medPOA := EstateInstrument{
		ID:          "alex-med-poa",
		Kind:        EstateInstrumentMedPOA,
		SubjectRefs: []AssetRef{"entity:alex"},
		Appointments: []EstateAppointment{
			{Role: EstateRoleAgent, EntityRef: "entity:ren", Priority: 1},
		},
	}

	for _, inst := range []EstateInstrument{jointTrust, irrevTrust, will, finPOA, medPOA} {
		if err := inst.Validate(); err != nil {
			t.Fatalf("EstateInstrument(%s).Validate() failed: %v", inst.ID, err)
		}
		raw, err := json.Marshal(inst)
		if err != nil {
			t.Fatalf("Marshal(%s) failed: %v", inst.ID, err)
		}
		var decoded EstateInstrument
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("Unmarshal(%s) failed: %v", inst.ID, err)
		}
		if err := decoded.Validate(); err != nil {
			t.Fatalf("decoded.Validate(%s) failed: %v", inst.ID, err)
		}
	}

	// RequiredSubjectEntityKind checks.
	if EstateInstrumentRevocableTrust.RequiredSubjectEntityKind() != HouseholdEntityTrust ||
		EstateInstrumentIrrevocableTrust.RequiredSubjectEntityKind() != HouseholdEntityTrust ||
		EstateInstrumentWill.RequiredSubjectEntityKind() != HouseholdEntityPerson ||
		EstateInstrumentFinPOA.RequiredSubjectEntityKind() != HouseholdEntityPerson ||
		EstateInstrumentMedPOA.RequiredSubjectEntityKind() != HouseholdEntityPerson {
		t.Fatalf("unexpected RequiredSubjectEntityKind mapping")
	}

	// Negative validation cases with exact JSON pointers.
	bad := []struct {
		name    string
		inst    EstateInstrument
		wantPtr string
	}{
		{
			name:    "empty_id",
			inst:    EstateInstrument{ID: "", Kind: EstateInstrumentWill, SubjectRefs: []AssetRef{"entity:alex"}, Appointments: []EstateAppointment{}},
			wantPtr: "/id",
		},
		{
			name:    "invalid_kind",
			inst:    EstateInstrument{ID: "doc1", Kind: "living_will", SubjectRefs: []AssetRef{"entity:alex"}, Appointments: []EstateAppointment{}},
			wantPtr: "/kind",
		},
		{
			name:    "empty_subjects",
			inst:    EstateInstrument{ID: "doc1", Kind: EstateInstrumentWill, SubjectRefs: []AssetRef{}, Appointments: []EstateAppointment{}},
			wantPtr: "/subjectRefs",
		},
		{
			name:    "trust_two_subjects",
			inst:    EstateInstrument{ID: "t1", Kind: EstateInstrumentRevocableTrust, SubjectRefs: []AssetRef{"entity:elm", "entity:oak"}, Appointments: []EstateAppointment{}},
			wantPtr: "/subjectRefs",
		},
		{
			name:    "non_entity_subject",
			inst:    EstateInstrument{ID: "w1", Kind: EstateInstrumentWill, SubjectRefs: []AssetRef{"property:home"}, Appointments: []EstateAppointment{}},
			wantPtr: "/subjectRefs/0",
		},
		{
			name:    "duplicate_subject",
			inst:    EstateInstrument{ID: "w1", Kind: EstateInstrumentWill, SubjectRefs: []AssetRef{"entity:alex", "entity:alex"}, Appointments: []EstateAppointment{}},
			wantPtr: "/subjectRefs/1",
		},
		{
			name: "executor_on_trust",
			inst: EstateInstrument{
				ID:          "t1",
				Kind:        EstateInstrumentRevocableTrust,
				SubjectRefs: []AssetRef{"entity:elm"},
				Appointments: []EstateAppointment{
					{Role: EstateRoleExecutor, EntityRef: "entity:alex", Priority: 1},
				},
			},
			wantPtr: "/appointments/0/role",
		},
		{
			name: "trustee_on_will",
			inst: EstateInstrument{
				ID:          "w1",
				Kind:        EstateInstrumentWill,
				SubjectRefs: []AssetRef{"entity:alex"},
				Appointments: []EstateAppointment{
					{Role: EstateRoleTrustee, EntityRef: "entity:ren", Priority: 1},
				},
			},
			wantPtr: "/appointments/0/role",
		},
		{
			name: "guardian_on_poa",
			inst: EstateInstrument{
				ID:          "p1",
				Kind:        EstateInstrumentFinPOA,
				SubjectRefs: []AssetRef{"entity:alex"},
				Appointments: []EstateAppointment{
					{Role: EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1, WardRef: "entity:kit"},
				},
			},
			wantPtr: "/appointments/0/role",
		},
		{
			name: "trust_appoints_itself",
			inst: EstateInstrument{
				ID:          "t1",
				Kind:        EstateInstrumentRevocableTrust,
				SubjectRefs: []AssetRef{"entity:elm"},
				Appointments: []EstateAppointment{
					{Role: EstateRoleTrustee, EntityRef: "entity:elm", Priority: 1},
				},
			},
			wantPtr: "/appointments/0/entityRef",
		},
		{
			name: "priority_zero",
			inst: EstateInstrument{
				ID:          "p1",
				Kind:        EstateInstrumentMedPOA,
				SubjectRefs: []AssetRef{"entity:alex"},
				Appointments: []EstateAppointment{
					{Role: EstateRoleAgent, EntityRef: "entity:ren", Priority: 0},
				},
			},
			wantPtr: "/appointments/0/priority",
		},
		{
			name: "priority_negative",
			inst: EstateInstrument{
				ID:          "p1",
				Kind:        EstateInstrumentMedPOA,
				SubjectRefs: []AssetRef{"entity:alex"},
				Appointments: []EstateAppointment{
					{Role: EstateRoleAgent, EntityRef: "entity:ren", Priority: -1},
				},
			},
			wantPtr: "/appointments/0/priority",
		},
		{
			name: "guardian_missing_ward",
			inst: EstateInstrument{
				ID:          "w1",
				Kind:        EstateInstrumentWill,
				SubjectRefs: []AssetRef{"entity:alex"},
				Appointments: []EstateAppointment{
					{Role: EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1},
				},
			},
			wantPtr: "/appointments/0/wardRef",
		},
		{
			name: "guardian_self_ward",
			inst: EstateInstrument{
				ID:          "w1",
				Kind:        EstateInstrumentWill,
				SubjectRefs: []AssetRef{"entity:alex"},
				Appointments: []EstateAppointment{
					{Role: EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1, WardRef: "entity:jo"},
				},
			},
			wantPtr: "/appointments/0/wardRef",
		},
		{
			name: "guardian_non_entity_ward",
			inst: EstateInstrument{
				ID:          "w1",
				Kind:        EstateInstrumentWill,
				SubjectRefs: []AssetRef{"entity:alex"},
				Appointments: []EstateAppointment{
					{Role: EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1, WardRef: "account:kid"},
				},
			},
			wantPtr: "/appointments/0/wardRef",
		},
		{
			name: "non_guardian_with_ward",
			inst: EstateInstrument{
				ID:          "w1",
				Kind:        EstateInstrumentWill,
				SubjectRefs: []AssetRef{"entity:alex"},
				Appointments: []EstateAppointment{
					{Role: EstateRoleExecutor, EntityRef: "entity:jo", Priority: 1, WardRef: "entity:kit"},
				},
			},
			wantPtr: "/appointments/0/wardRef",
		},
		{
			name: "duplicate_exact_appointment",
			inst: EstateInstrument{
				ID:          "t1",
				Kind:        EstateInstrumentRevocableTrust,
				SubjectRefs: []AssetRef{"entity:elm"},
				Appointments: []EstateAppointment{
					{Role: EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
					{Role: EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
				},
			},
			wantPtr: "/appointments/1",
		},
		{
			name: "duplicate_same_role_different_priority",
			inst: EstateInstrument{
				ID:          "t1",
				Kind:        EstateInstrumentRevocableTrust,
				SubjectRefs: []AssetRef{"entity:elm"},
				Appointments: []EstateAppointment{
					{Role: EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
					{Role: EstateRoleTrustee, EntityRef: "entity:alex", Priority: 2},
				},
			},
			wantPtr: "/appointments/1",
		},
		{
			name: "duplicate_guardian_same_ward",
			inst: EstateInstrument{
				ID:          "w1",
				Kind:        EstateInstrumentWill,
				SubjectRefs: []AssetRef{"entity:alex"},
				Appointments: []EstateAppointment{
					{Role: EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1, WardRef: "entity:kit"},
					{Role: EstateRoleGuardian, EntityRef: "entity:jo", Priority: 2, WardRef: "entity:kit"},
				},
			},
			wantPtr: "/appointments/1",
		},
	}

	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			assertInvalidPointer(t, tc.inst.Validate(), tc.wantPtr)
		})
	}

	// Fractional priority rejected at JSON wire boundary.
	var decoded EstateInstrument
	assertInvalidPointer(t, json.Unmarshal([]byte(`{"id":"p1","kind":"fin_poa","subjectRefs":["entity:alex"],"appointments":[{"role":"agent","entityRef":"entity:ren","priority":1.5}]}`), &decoded), "/appointments/0/priority")
	assertInvalidPointer(t, json.Unmarshal([]byte(`{"id":"w1","kind":"will","subjectRefs":["entity:alex"],"appointments":[{"role":"executor","entityRef":"entity:ren","priority":1,"wardRef":""}]}`), &decoded), "/appointments/0/wardRef")
}

func TestOwnershipTitleCanonicalizationAndEquality(t *testing.T) {
	validTitles := []OwnershipTitle{
		{Kind: OwnershipTitleIndividual, HolderRefs: []AssetRef{"entity:alex"}},
		{Kind: OwnershipTitleJoint, HolderRefs: []AssetRef{"entity:ren", "entity:alex"}},
		{Kind: OwnershipTitleTrust, HolderRefs: []AssetRef{"entity:elm"}},
		{Kind: OwnershipTitleLLC, HolderRefs: []AssetRef{"entity:oak"}},
		{Kind: OwnershipTitleEstate, HolderRefs: []AssetRef{"entity:est"}},
		{Kind: OwnershipTitleUGMA, HolderRefs: []AssetRef{"entity:kit"}, CustodianRef: "entity:alex"},
		{Kind: OwnershipTitleUTMA, HolderRefs: []AssetRef{"entity:kit"}, CustodianRef: "entity:ren"},
	}
	for _, title := range validTitles {
		if err := title.Validate(); err != nil {
			t.Fatalf("OwnershipTitle(%+v).Validate() failed: %v", title, err)
		}
		raw, err := json.Marshal(title)
		if err != nil {
			t.Fatalf("Marshal(%+v) failed: %v", title, err)
		}
		var decoded OwnershipTitle
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("Unmarshal(%s) failed: %v", raw, err)
		}
		if !decoded.Equal(title) {
			t.Fatalf("round-trip title %+v != %+v", decoded, title)
		}
	}

	// Order-independent equality for joint titles.
	j1 := OwnershipTitle{Kind: OwnershipTitleJoint, HolderRefs: []AssetRef{"entity:ren", "entity:alex", "entity:jo"}}
	j2 := OwnershipTitle{Kind: OwnershipTitleJoint, HolderRefs: []AssetRef{"entity:alex", "entity:jo", "entity:ren"}}
	if !j1.Equal(j2) {
		t.Fatalf("expected order-independent joint title equality")
	}
	canon := j1.Canonical()
	if !slices.Equal(canon.HolderRefs, []AssetRef{"entity:alex", "entity:jo", "entity:ren"}) {
		t.Fatalf("Canonical().HolderRefs = %v", canon.HolderRefs)
	}
	// Canonical must not mutate the receiver slice.
	if j1.HolderRefs[0] != "entity:ren" {
		t.Fatalf("Canonical() mutated receiver slice")
	}

	// Distinct kinds/holders/custodians must not compare equal.
	ugmaA := OwnershipTitle{Kind: OwnershipTitleUGMA, HolderRefs: []AssetRef{"entity:kit"}, CustodianRef: "entity:alex"}
	ugmaR := OwnershipTitle{Kind: OwnershipTitleUGMA, HolderRefs: []AssetRef{"entity:kit"}, CustodianRef: "entity:ren"}
	utmaA := OwnershipTitle{Kind: OwnershipTitleUTMA, HolderRefs: []AssetRef{"entity:kit"}, CustodianRef: "entity:alex"}
	if ugmaA.Equal(ugmaR) || ugmaA.Equal(utmaA) {
		t.Fatalf("titles with different custodian or kind must not compare equal")
	}

	// Invalid titles never compare equal, even to themselves.
	invalidTitle := OwnershipTitle{Kind: OwnershipTitleJoint, HolderRefs: []AssetRef{"entity:alex"}}
	if invalidTitle.Equal(invalidTitle) {
		t.Fatalf("invalid titles must not compare equal")
	}

	bad := []struct {
		name    string
		title   OwnershipTitle
		wantPtr string
	}{
		{"invalid_kind", OwnershipTitle{Kind: "community", HolderRefs: []AssetRef{"entity:alex"}}, "/kind"},
		{"individual_two_holders", OwnershipTitle{Kind: OwnershipTitleIndividual, HolderRefs: []AssetRef{"entity:alex", "entity:ren"}}, "/holderRefs"},
		{"joint_one_holder", OwnershipTitle{Kind: OwnershipTitleJoint, HolderRefs: []AssetRef{"entity:alex"}}, "/holderRefs"},
		{"joint_duplicate_holder", OwnershipTitle{Kind: OwnershipTitleJoint, HolderRefs: []AssetRef{"entity:alex", "entity:alex"}}, "/holderRefs/1"},
		{"non_entity_holder", OwnershipTitle{Kind: OwnershipTitleIndividual, HolderRefs: []AssetRef{"account:1"}}, "/holderRefs/0"},
		{"ugma_missing_custodian", OwnershipTitle{Kind: OwnershipTitleUGMA, HolderRefs: []AssetRef{"entity:kit"}}, "/custodianRef"},
		{"utma_self_custodian", OwnershipTitle{Kind: OwnershipTitleUTMA, HolderRefs: []AssetRef{"entity:kit"}, CustodianRef: "entity:kit"}, "/custodianRef"},
		{"utma_non_entity_custodian", OwnershipTitle{Kind: OwnershipTitleUTMA, HolderRefs: []AssetRef{"entity:kit"}, CustodianRef: "property:home"}, "/custodianRef"},
		{"individual_with_custodian", OwnershipTitle{Kind: OwnershipTitleIndividual, HolderRefs: []AssetRef{"entity:alex"}, CustodianRef: "entity:ren"}, "/custodianRef"},
		{"trust_empty_holders", OwnershipTitle{Kind: OwnershipTitleTrust, HolderRefs: []AssetRef{}}, "/holderRefs"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			assertInvalidPointer(t, tc.title.Validate(), tc.wantPtr)
		})
	}
}

func TestOwnershipSharesExactBpsBoundaries(t *testing.T) {
	// Baseline 3333 + 3333 + 3334 = 10000 passes on owners, primary, and contingent independently.
	threeWay := []OwnershipShare{
		{EntityRef: "entity:alex", Bps: 3333},
		{EntityRef: "entity:ren", Bps: 3333},
		{EntityRef: "entity:kit", Bps: 3334},
	}
	for _, field := range []string{"owners", "primary", "contingent"} {
		if err := ValidateOwnershipShares(field, threeWay, true); err != nil {
			t.Fatalf("ValidateOwnershipShares(%s, 10000) failed: %v", field, err)
		}
	}

	// Optional empty tier passes; required empty group fails.
	if err := ValidateOwnershipShares("primary", nil, false); err != nil {
		t.Fatalf("optional empty shares failed: %v", err)
	}
	assertInvalidPointer(t, ValidateOwnershipShares("owners", nil, true), "/owners")

	// Exact 9999 and 10001 boundaries, 0, negative, oversized, duplicate entity rows.
	badGroups := []struct {
		name    string
		shares  []OwnershipShare
		wantPtr string
	}{
		{
			name: "sum_9999",
			shares: []OwnershipShare{
				{EntityRef: "entity:alex", Bps: 3333},
				{EntityRef: "entity:ren", Bps: 3333},
				{EntityRef: "entity:kit", Bps: 3333},
			},
			wantPtr: "/primary",
		},
		{
			name: "sum_10001",
			shares: []OwnershipShare{
				{EntityRef: "entity:alex", Bps: 3334},
				{EntityRef: "entity:ren", Bps: 3334},
				{EntityRef: "entity:kit", Bps: 3333},
			},
			wantPtr: "/primary",
		},
		{
			name: "zero_bps",
			shares: []OwnershipShare{
				{EntityRef: "entity:alex", Bps: 10000},
				{EntityRef: "entity:ren", Bps: 0},
			},
			wantPtr: "/primary/1/bps",
		},
		{
			name: "negative_bps",
			shares: []OwnershipShare{
				{EntityRef: "entity:alex", Bps: 10000},
				{EntityRef: "entity:ren", Bps: -1},
			},
			wantPtr: "/primary/1/bps",
		},
		{
			name: "single_over_10000",
			shares: []OwnershipShare{
				{EntityRef: "entity:alex", Bps: 10001},
			},
			wantPtr: "/primary/0/bps",
		},
		{
			name: "oversized_max_int",
			shares: []OwnershipShare{
				{EntityRef: "entity:alex", Bps: math.MaxInt},
			},
			wantPtr: "/primary/0/bps",
		},
		{
			name: "duplicate_entity",
			shares: []OwnershipShare{
				{EntityRef: "entity:alex", Bps: 5000},
				{EntityRef: "entity:alex", Bps: 5000},
			},
			wantPtr: "/primary/1/entityRef",
		},
		{
			name: "non_entity_ref",
			shares: []OwnershipShare{
				{EntityRef: "account:401k", Bps: 10000},
			},
			wantPtr: "/primary/0/entityRef",
		},
	}
	for _, tc := range badGroups {
		t.Run(tc.name, func(t *testing.T) {
			assertInvalidPointer(t, ValidateOwnershipShares("primary", tc.shares, true), tc.wantPtr)
		})
	}

	// Fractional, scientific, string, null, and overflowing JSON numbers fail with JSON Pointer.
	badJSON := []string{
		`{"entityRef":"entity:alex","bps":5000.5}`,
		`{"entityRef":"entity:alex","bps":5000.0}`,
		`{"entityRef":"entity:alex","bps":1e4}`,
		`{"entityRef":"entity:alex","bps":"10000"}`,
		`{"entityRef":"entity:alex","bps":null}`,
		`{"entityRef":"entity:alex","bps":999999999999999999999999}`,
	}
	for _, raw := range badJSON {
		var s OwnershipShare
		assertInvalidPointer(t, json.Unmarshal([]byte(raw), &s), "/bps")
	}
}

func TestOwnershipEdgeValidationAndJSON(t *testing.T) {
	// Exact PRD worked JSON example must unmarshal, validate, and round-trip.
	prdExample := `{
		"assetRef": "property:home",
		"currentTitling": {"kind": "joint", "holderRefs": ["entity:alex", "entity:ren"]},
		"targetTitling": {"kind": "trust", "holderRefs": ["entity:elm"]},
		"fundingStatus": "pending",
		"owners": [{"entityRef": "entity:alex", "bps": 5000}, {"entityRef": "entity:ren", "bps": 5000}],
		"beneficiaries": {"applicability": "not_applicable", "primary": [], "contingent": []},
		"transferEvidence": "survivorship",
		"verifiedAsOf": "2026-06-01"
	}`
	var edge OwnershipEdge
	if err := json.Unmarshal([]byte(prdExample), &edge); err != nil {
		t.Fatalf("Unmarshal PRD example failed: %v", err)
	}
	if err := edge.Validate(); err != nil {
		t.Fatalf("PRD example Validate() failed: %v", err)
	}
	if edge.EffectiveTransferEvidence() != TransferEvidenceSurvivorship {
		t.Fatalf("EffectiveTransferEvidence() = %q", edge.EffectiveTransferEvidence())
	}

	// Funded trust edge (after deed update).
	funded := OwnershipEdge{
		AssetRef:       "property:home",
		CurrentTitling: OwnershipTitle{Kind: OwnershipTitleTrust, HolderRefs: []AssetRef{"entity:elm"}},
		TargetTitling:  OwnershipTitle{Kind: OwnershipTitleTrust, HolderRefs: []AssetRef{"entity:elm"}},
		FundingStatus:  OwnershipFundingFunded,
		Owners:         []OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
		Beneficiaries:  BeneficiaryDesignations{Applicability: BeneficiaryApplicabilityNotApplicable},
		VerifiedAsOf:   "2024-02-29", // valid leap day
	}
	if err := funded.Validate(); err != nil {
		t.Fatalf("funded edge Validate() failed: %v", err)
	}
	if funded.EffectiveTransferEvidence() != TransferEvidenceUnknown {
		t.Fatalf("omitted transferEvidence should map to unknown, got %q", funded.EffectiveTransferEvidence())
	}

	// Intentionally outside with order-independent joint titles + designated primary & contingent tiers.
	outsideJoint := OwnershipEdge{
		AssetRef:       "policy:life-1",
		CurrentTitling: OwnershipTitle{Kind: OwnershipTitleJoint, HolderRefs: []AssetRef{"entity:ren", "entity:alex"}},
		TargetTitling:  OwnershipTitle{Kind: OwnershipTitleJoint, HolderRefs: []AssetRef{"entity:alex", "entity:ren"}},
		FundingStatus:  OwnershipFundingIntentionallyOutside,
		Owners: []OwnershipShare{
			{EntityRef: "entity:alex", Bps: 5000},
			{EntityRef: "entity:ren", Bps: 5000},
		},
		Beneficiaries: BeneficiaryDesignations{
			Applicability: BeneficiaryApplicabilityDesignated,
			Primary: []OwnershipShare{
				{EntityRef: "entity:kit", Bps: 3333},
				{EntityRef: "entity:jo", Bps: 3333},
				{EntityRef: "entity:pat", Bps: 3334},
			},
			Contingent: []OwnershipShare{
				{EntityRef: "entity:elm", Bps: 10000},
			},
		},
		TransferEvidence: TransferEvidencePODTOD,
	}
	if err := outsideJoint.Validate(); err != nil {
		t.Fatalf("outsideJoint Validate() failed: %v", err)
	}

	// Omitted beneficiaries maps to unknown and validates when empty.
	omittedBeneficiaries := `{
		"assetRef": "account:A%3AB%201",
		"currentTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
		"targetTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
		"fundingStatus": "intentionally_outside",
		"owners": [{"entityRef": "entity:alex", "bps": 10000}]
	}`
	var edge2 OwnershipEdge
	if err := json.Unmarshal([]byte(omittedBeneficiaries), &edge2); err != nil {
		t.Fatalf("Unmarshal omitted beneficiaries failed: %v", err)
	}
	if err := edge2.Validate(); err != nil {
		t.Fatalf("edge2 Validate() failed: %v", err)
	}
	if edge2.Beneficiaries.EffectiveApplicability() != BeneficiaryApplicabilityUnknown {
		t.Fatalf("EffectiveApplicability = %q, want unknown", edge2.Beneficiaries.EffectiveApplicability())
	}

	// Independent 9999/10001 checks on owners, primary, and contingent + all fundingStatus contradictions + date/ref checks.
	base := func() OwnershipEdge {
		return OwnershipEdge{
			AssetRef:       "account:vanguard-ira",
			CurrentTitling: OwnershipTitle{Kind: OwnershipTitleIndividual, HolderRefs: []AssetRef{"entity:alex"}},
			TargetTitling:  OwnershipTitle{Kind: OwnershipTitleIndividual, HolderRefs: []AssetRef{"entity:alex"}},
			FundingStatus:  OwnershipFundingIntentionallyOutside,
			Owners:         []OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
			Beneficiaries: BeneficiaryDesignations{
				Applicability: BeneficiaryApplicabilityDesignated,
				Primary:       []OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
				Contingent:    []OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
			},
			TransferEvidence: TransferEvidenceNone,
			VerifiedAsOf:     "2026-06-01",
		}
	}

	badEdges := []struct {
		name    string
		mutate  func(*OwnershipEdge)
		wantPtr string
	}{
		{
			name:    "entity_asset_ref_rejected",
			mutate:  func(e *OwnershipEdge) { e.AssetRef = "entity:alex" },
			wantPtr: "/assetRef",
		},
		{
			name:    "doc_asset_ref_rejected",
			mutate:  func(e *OwnershipEdge) { e.AssetRef = "doc:deed-1" },
			wantPtr: "/assetRef",
		},
		{
			name: "pending_same_trust_contradiction",
			mutate: func(e *OwnershipEdge) {
				e.CurrentTitling = OwnershipTitle{Kind: OwnershipTitleTrust, HolderRefs: []AssetRef{"entity:elm"}}
				e.TargetTitling = OwnershipTitle{Kind: OwnershipTitleTrust, HolderRefs: []AssetRef{"entity:elm"}}
				e.FundingStatus = OwnershipFundingPending
				e.Owners = []OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}}
			},
			wantPtr: "/fundingStatus",
		},
		{
			name: "pending_non_trust_target_contradiction",
			mutate: func(e *OwnershipEdge) {
				e.TargetTitling = OwnershipTitle{Kind: OwnershipTitleJoint, HolderRefs: []AssetRef{"entity:alex", "entity:ren"}}
				e.FundingStatus = OwnershipFundingPending
			},
			wantPtr: "/fundingStatus",
		},
		{
			name: "funded_different_trust_contradiction",
			mutate: func(e *OwnershipEdge) {
				e.CurrentTitling = OwnershipTitle{Kind: OwnershipTitleTrust, HolderRefs: []AssetRef{"entity:elm"}}
				e.TargetTitling = OwnershipTitle{Kind: OwnershipTitleTrust, HolderRefs: []AssetRef{"entity:oak"}}
				e.FundingStatus = OwnershipFundingFunded
				e.Owners = []OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}}
			},
			wantPtr: "/fundingStatus",
		},
		{
			name: "funded_non_trust_contradiction",
			mutate: func(e *OwnershipEdge) {
				e.FundingStatus = OwnershipFundingFunded
			},
			wantPtr: "/fundingStatus",
		},
		{
			name: "outside_trust_contradiction",
			mutate: func(e *OwnershipEdge) {
				e.CurrentTitling = OwnershipTitle{Kind: OwnershipTitleTrust, HolderRefs: []AssetRef{"entity:elm"}}
				e.TargetTitling = OwnershipTitle{Kind: OwnershipTitleTrust, HolderRefs: []AssetRef{"entity:elm"}}
				e.FundingStatus = OwnershipFundingIntentionallyOutside
				e.Owners = []OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}}
			},
			wantPtr: "/fundingStatus",
		},
		{
			name: "outside_mismatched_titles_contradiction",
			mutate: func(e *OwnershipEdge) {
				e.TargetTitling = OwnershipTitle{Kind: OwnershipTitleJoint, HolderRefs: []AssetRef{"entity:alex", "entity:ren"}}
				e.FundingStatus = OwnershipFundingIntentionallyOutside
			},
			wantPtr: "/fundingStatus",
		},
		{
			name: "owners_sum_9999",
			mutate: func(e *OwnershipEdge) {
				e.Owners = []OwnershipShare{{EntityRef: "entity:alex", Bps: 9999}}
			},
			wantPtr: "/owners",
		},
		{
			name: "owners_sum_10001",
			mutate: func(e *OwnershipEdge) {
				e.CurrentTitling = OwnershipTitle{Kind: OwnershipTitleJoint, HolderRefs: []AssetRef{"entity:alex", "entity:ren"}}
				e.TargetTitling = OwnershipTitle{Kind: OwnershipTitleJoint, HolderRefs: []AssetRef{"entity:alex", "entity:ren"}}
				e.Owners = []OwnershipShare{
					{EntityRef: "entity:alex", Bps: 5001},
					{EntityRef: "entity:ren", Bps: 5000},
				}
			},
			wantPtr: "/owners",
		},
		{
			name: "owners_mismatch_holder",
			mutate: func(e *OwnershipEdge) {
				e.Owners = []OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}}
			},
			wantPtr: "/owners/0/entityRef",
		},
		{
			name: "owners_missing_joint_holder",
			mutate: func(e *OwnershipEdge) {
				e.CurrentTitling = OwnershipTitle{Kind: OwnershipTitleJoint, HolderRefs: []AssetRef{"entity:alex", "entity:ren"}}
				e.TargetTitling = OwnershipTitle{Kind: OwnershipTitleJoint, HolderRefs: []AssetRef{"entity:alex", "entity:ren"}}
				e.Owners = []OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}}
			},
			wantPtr: "/owners",
		},
		{
			name: "primary_sum_9999",
			mutate: func(e *OwnershipEdge) {
				e.Beneficiaries.Primary = []OwnershipShare{{EntityRef: "entity:ren", Bps: 9999}}
			},
			wantPtr: "/beneficiaries/primary",
		},
		{
			name: "primary_sum_10001",
			mutate: func(e *OwnershipEdge) {
				e.Beneficiaries.Primary = []OwnershipShare{
					{EntityRef: "entity:ren", Bps: 5001},
					{EntityRef: "entity:kit", Bps: 5000},
				}
			},
			wantPtr: "/beneficiaries/primary",
		},
		{
			name: "contingent_sum_9999",
			mutate: func(e *OwnershipEdge) {
				e.Beneficiaries.Contingent = []OwnershipShare{{EntityRef: "entity:kit", Bps: 9999}}
			},
			wantPtr: "/beneficiaries/contingent",
		},
		{
			name: "contingent_sum_10001",
			mutate: func(e *OwnershipEdge) {
				e.Beneficiaries.Contingent = []OwnershipShare{
					{EntityRef: "entity:kit", Bps: 5001},
					{EntityRef: "entity:jo", Bps: 5000},
				}
			},
			wantPtr: "/beneficiaries/contingent",
		},
		{
			name: "populated_primary_when_not_applicable",
			mutate: func(e *OwnershipEdge) {
				e.Beneficiaries = BeneficiaryDesignations{
					Applicability: BeneficiaryApplicabilityNotApplicable,
					Primary:       []OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
				}
			},
			wantPtr: "/beneficiaries/primary",
		},
		{
			name: "populated_contingent_when_unknown",
			mutate: func(e *OwnershipEdge) {
				e.Beneficiaries = BeneficiaryDesignations{
					Applicability: BeneficiaryApplicabilityUnknown,
					Contingent:    []OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
				}
			},
			wantPtr: "/beneficiaries/contingent",
		},
		{
			name: "populated_primary_when_applicability_omitted",
			mutate: func(e *OwnershipEdge) {
				e.Beneficiaries = BeneficiaryDesignations{
					Primary: []OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
				}
			},
			wantPtr: "/beneficiaries/primary",
		},
		{
			name: "invalid_transfer_evidence",
			mutate: func(e *OwnershipEdge) {
				e.TransferEvidence = "joint_tenancy"
			},
			wantPtr: "/transferEvidence",
		},
		{
			name: "invalid_verified_date_non_leap",
			mutate: func(e *OwnershipEdge) {
				e.VerifiedAsOf = "2026-02-29"
			},
			wantPtr: "/verifiedAsOf",
		},
		{
			name: "invalid_verified_date_month",
			mutate: func(e *OwnershipEdge) {
				e.VerifiedAsOf = "2026-13-01"
			},
			wantPtr: "/verifiedAsOf",
		},
		{
			name: "invalid_verified_date_short",
			mutate: func(e *OwnershipEdge) {
				e.VerifiedAsOf = "2026-6-1"
			},
			wantPtr: "/verifiedAsOf",
		},
		{
			name: "invalid_verified_date_timestamp",
			mutate: func(e *OwnershipEdge) {
				e.VerifiedAsOf = "2026-06-01T00:00:00Z"
			},
			wantPtr: "/verifiedAsOf",
		},
	}

	for _, tc := range badEdges {
		t.Run(tc.name, func(t *testing.T) {
			e := base()
			tc.mutate(&e)
			assertInvalidPointer(t, e.Validate(), tc.wantPtr)
		})
	}

	// Explicit empty applicability or transferEvidence rejected on wire.
	var decoded OwnershipEdge
	assertInvalidPointer(t, json.Unmarshal([]byte(`{
		"assetRef": "property:home",
		"currentTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
		"targetTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
		"fundingStatus": "intentionally_outside",
		"owners": [{"entityRef": "entity:alex", "bps": 10000}],
		"beneficiaries": {"applicability": ""}
	}`), &decoded), "/beneficiaries/applicability")

	assertInvalidPointer(t, json.Unmarshal([]byte(`{
		"assetRef": "property:home",
		"currentTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
		"targetTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
		"fundingStatus": "intentionally_outside",
		"owners": [{"entityRef": "entity:alex", "bps": 10000}],
		"transferEvidence": ""
	}`), &decoded), "/transferEvidence")
}

func TestOwnershipAuditContracts(t *testing.T) {
	// OwnershipAuditRequest accepts {} and rejects unknown fields or non-objects.
	var req OwnershipAuditRequest
	if err := json.Unmarshal([]byte(`{}`), &req); err != nil {
		t.Fatalf("Unmarshal {} failed: %v", err)
	}
	assertInvalidPointer(t, json.Unmarshal([]byte(`{"extra":1}`), &req), "/extra")
	if err := json.Unmarshal([]byte(`null`), &req); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for null request, got %v", err)
	}

	// CanonicalizeOwnershipAuditFindings orders by (ref, code, path) and deduplicates.
	empty := CanonicalizeOwnershipAuditFindings(nil)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty findings slice")
	}
	emptyJSON, err := json.Marshal(OwnershipAuditResult{Complete: false, AssetsReviewed: 0, Findings: empty})
	if err != nil {
		t.Fatalf("Marshal empty result failed: %v", err)
	}
	if string(emptyJSON) != `{"complete":false,"assetsReviewed":0,"findings":[]}` {
		t.Fatalf("unexpected empty audit JSON: %s", emptyJSON)
	}

	unsorted := []OwnershipAuditFinding{
		{Ref: "property:home", Code: OwnershipFindingPendingTrustRetitling, Path: "/currentTitling"},
		{Ref: "account:ira", Code: OwnershipFindingMissingPrimary, Path: "/beneficiaries/primary"},
		{Ref: "property:home", Code: OwnershipFindingPendingTrustRetitling, Path: "/currentTitling"},
		{Ref: "account:ira", Code: OwnershipFindingMissingContingent, Path: "/beneficiaries/contingent"},
		{Ref: "account:401k", Code: OwnershipFindingMissingEdge, Path: ""},
	}
	got := CanonicalizeOwnershipAuditFindings(unsorted)
	want := []OwnershipAuditFinding{
		{Ref: "account:401k", Code: OwnershipFindingMissingEdge, Path: ""},
		{Ref: "account:ira", Code: OwnershipFindingMissingContingent, Path: "/beneficiaries/contingent"},
		{Ref: "account:ira", Code: OwnershipFindingMissingPrimary, Path: "/beneficiaries/primary"},
		{Ref: "property:home", Code: OwnershipFindingPendingTrustRetitling, Path: "/currentTitling"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("CanonicalizeOwnershipAuditFindings = %+v, want %+v", got, want)
	}
	for _, f := range got {
		if err := f.Validate(); err != nil {
			t.Fatalf("finding %+v Validate() failed: %v", f, err)
		}
	}

	// Finding validation errors.
	assertInvalidPointer(t, OwnershipAuditFinding{Ref: "bad", Code: OwnershipFindingMissingEdge, Path: ""}.Validate(), "/ref")
	assertInvalidPointer(t, OwnershipAuditFinding{Ref: "property:home", Code: "unknown_code", Path: ""}.Validate(), "/code")
	assertInvalidPointer(t, OwnershipAuditFinding{Ref: "property:home", Code: OwnershipFindingUnverifiedTitle, Path: "verifiedAsOf"}.Validate(), "/path")
}
