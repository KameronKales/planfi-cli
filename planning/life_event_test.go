package planning

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func openLifeEventTestHousehold(t *testing.T, backend string) *Household {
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
		path := filepath.Join(t.TempDir(), "life-event.sqlite")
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

func countLifeEventRows(t *testing.T, h *Household) (currentCount int, revisionCount int) {
	t.Helper()
	err := h.db.View(t.Context(), func(tx household.Reader) error {
		cur, err := storage.Scan(tx, householdLifeEventCollection)
		if err != nil {
			return err
		}
		revs, err := storage.Scan(tx, "householdlifeeventrev")
		if err != nil {
			return err
		}
		currentCount = len(cur)
		revisionCount = len(revs)
		return nil
	})
	if err != nil {
		t.Fatalf("countLifeEventRows: %v", err)
	}
	return currentCount, revisionCount
}

func knownBalPtr(cents int64) *Balance {
	b := KnownBalance(USDFromCents(cents))
	return &b
}

func unknownBalPtr() *Balance {
	return &Balance{}
}

func intPtrLE(v int) *int       { return &v }
func boolPtrLE(v bool) *bool    { return &v }
func usdPtrLE(cents int64) *USD { u := USDFromCents(cents); return &u }

func allElevenLifeEventKinds() []HouseholdLifeEventKind {
	return []HouseholdLifeEventKind{
		LifeEventKindBirthAdoption,
		LifeEventKindEmploymentChange,
		LifeEventKindParentalLeave,
		LifeEventKindRelocation,
		LifeEventKindPropertyPurchase,
		LifeEventKindPropertySale,
		LifeEventKindRetirement,
		LifeEventKindMarriageSeparation,
		LifeEventKindInheritance,
		LifeEventKindMemberDeath,
		LifeEventKindDisabilityLTCShock,
	}
}

func sampleWorkedCase2ParentalLeave() HouseholdLifeEvent {
	return HouseholdLifeEvent{
		ID:                "ev-parental-leave",
		Name:              "Six-Month Parental Leave",
		Kind:              LifeEventKindParentalLeave,
		Status:            LifeEventStatusHypothetical,
		EventDate:         "2026-07-01",
		EndDate:           "2026-12-31",
		AffectedEntityIDs: []string{"pat"},
		AffectedGoalIDs:   []string{"goal-education", "goal-home-down-payment", "goal-retirement"},
		Impacts: LifeEventFinancialImpacts{
			MonthlyIncomeDelta:  knownBalPtr(-3000_00),
			MonthlyExpenseDelta: knownBalPtr(500_00),
			TaxTreatment:        LifeEventTaxNotApplicable,
		},
		InvestMapping: &LifeEventInvestMapping{
			EarnerIndex: intPtrLE(0),
		},
		Notes: "Worked Case 2 hypothetical six-month parental leave shock.",
	}
}

func saveSampleEntity(t *testing.T, h *Household, id, name, effectiveAt string) VersionedEnvelope[HouseholdEntity] {
	t.Helper()
	env, err := h.SaveHouseholdEntity(t.Context(), SaveHouseholdEntityRequest{
		Payload: HouseholdEntity{
			ID:          id,
			DisplayName: name,
			Kind:        HouseholdEntityPerson,
		},
		EffectiveAt: effectiveAt,
	})
	if err != nil {
		t.Fatalf("SaveHouseholdEntity(%s): %v", id, err)
	}
	return env
}

func TestLifeEventTypesStrictJSONAndValidation(t *testing.T) {
	// Verify all 11 canonical kinds, 4 statuses, 5 tax treatments, and 5 filing statuses.
	if got := len(allElevenLifeEventKinds()); got != 11 {
		t.Fatalf("expected 11 kinds, got %d", got)
	}
	for _, k := range allElevenLifeEventKinds() {
		if !k.IsValid() || k.String() == "" {
			t.Fatalf("kind %q should be valid", k)
		}
	}
	if HouseholdLifeEventKind("divorce_inferred").IsValid() {
		t.Fatal("unexpected unknown kind accepted")
	}

	for _, s := range []HouseholdLifeEventStatus{
		LifeEventStatusPlanned, LifeEventStatusHypothetical, LifeEventStatusOccurred, LifeEventStatusCanceled,
	} {
		if !s.IsValid() || s.String() == "" {
			t.Fatalf("status %q should be valid", s)
		}
	}
	if HouseholdLifeEventStatus("active").IsValid() {
		t.Fatal("unexpected status active accepted")
	}

	for _, tt := range []struct {
		v        LifeEventTaxTreatment
		requires bool
	}{
		{LifeEventTaxNotApplicable, false},
		{LifeEventTaxExempt, false},
		{LifeEventTaxOrdinaryIncome, true},
		{LifeEventTaxCapitalGain, true},
		{LifeEventTaxUnknown, true},
	} {
		if !tt.v.IsValid() || tt.v.RequiresExplicitTaxImpact() != tt.requires {
			t.Fatalf("taxTreatment %q: valid=%v requires=%v", tt.v, tt.v.IsValid(), tt.v.RequiresExplicitTaxImpact())
		}
	}
	if LifeEventTaxTreatment("estimated").IsValid() {
		t.Fatal("unexpected tax treatment accepted")
	}

	// Valid full JSON payload round-trips cleanly and sorts entity/goal slices canonically.
	rawValid := `{
		"id": "ev-parental-leave",
		"name": "  Parental Leave  ",
		"kind": "parental_leave",
		"status": "hypothetical",
		"eventDate": "2026-07-01",
		"endDate": "2026-12-31",
		"affectedEntityIds": ["sam", "pat"],
		"affectedGoalIds": ["goal-retirement", "goal-education"],
		"impacts": {
			"monthlyIncomeDelta": {"status": "known", "value": {"currency": "USD", "amount": "-3000.00"}},
			"monthlyExpenseDelta": {"status": "known", "value": {"currency": "USD", "amount": "500.00"}},
			"oneTimeCashFlow": {"status": "known", "value": {"currency": "USD", "amount": "-1500.25"}},
			"oneTimeTaxImpact": {"status": "unknown"},
			"taxTreatment": "not_applicable",
			"assetValuationDelta": {"status": "known", "value": {"currency": "USD", "amount": "0.00"}},
			"liabilityPrincipalDelta": {"status": "known", "value": {"currency": "USD", "amount": "-250.50"}},
			"liabilityMonthlyPaymentDelta": {"status": "known", "value": {"currency": "USD", "amount": "125.00"}},
			"taxFilingStatusAfter": "married_joint"
		},
		"investMapping": {
			"earnerIndex": 0,
			"newAnnualSalary": {"currency": "USD", "amount": "120000.00"},
			"survivorSpendingFactorBps": 8000,
			"lifeInsuranceLumpSum": {"currency": "USD", "amount": "500000.00"},
			"ssSurvivorAnnualBenefit": {"currency": "USD", "amount": "24000.00"},
			"ltdAnnualBenefit": {"currency": "USD", "amount": "60000.00"},
			"ltdIsTaxable": false
		},
		"notes": "  Six-month parental leave.  "
	}`
	var decoded HouseholdLifeEvent
	if err := json.Unmarshal([]byte(rawValid), &decoded); err != nil {
		t.Fatalf("Unmarshal valid HouseholdLifeEvent: %v", err)
	}
	if decoded.Name != "Parental Leave" || decoded.Notes != "Six-month parental leave." {
		t.Fatalf("unexpected trimming: name=%q notes=%q", decoded.Name, decoded.Notes)
	}
	if !slices.Equal(decoded.AffectedEntityIDs, []string{"pat", "sam"}) {
		t.Fatalf("affectedEntityIds not sorted: %v", decoded.AffectedEntityIDs)
	}
	if !slices.Equal(decoded.AffectedGoalIDs, []string{"goal-education", "goal-retirement"}) {
		t.Fatalf("affectedGoalIds not sorted: %v", decoded.AffectedGoalIDs)
	}
	// Marshal nil-slice struct normalizes to [] JSON arrays and round-trips.
	minimal := HouseholdLifeEvent{
		ID:        "ev-min",
		Name:      "Minimal",
		Kind:      LifeEventKindRelocation,
		Status:    LifeEventStatusPlanned,
		EventDate: "2026-09-01",
		Impacts:   LifeEventFinancialImpacts{TaxTreatment: LifeEventTaxNotApplicable},
	}
	marshaled, err := json.Marshal(minimal)
	if err != nil {
		t.Fatalf("Marshal minimal: %v", err)
	}
	var roundTripped HouseholdLifeEvent
	if err := json.Unmarshal(marshaled, &roundTripped); err != nil {
		t.Fatalf("Unmarshal minimal round-trip: %v", err)
	}
	if roundTripped.AffectedEntityIDs == nil || roundTripped.AffectedGoalIDs == nil {
		t.Fatalf("expected non-nil empty slices after round-trip: %#v", roundTripped)
	}

	// Strict rejection cases with RFC 6901 pointer verification.
	invalidCases := []struct {
		name        string
		raw         string
		wantPointer string
	}{
		{
			name:        "unknown_top_level_field",
			raw:         `{"id":"ev-1","name":"E","kind":"relocation","status":"planned","eventDate":"2026-07-01","impacts":{"taxTreatment":"not_applicable"},"extra":1}`,
			wantPointer: "/extra",
		},
		{
			name:        "duplicate_key",
			raw:         `{"id":"ev-1","id":"ev-2","name":"E","kind":"relocation","status":"planned","eventDate":"2026-07-01","impacts":{"taxTreatment":"not_applicable"}}`,
			wantPointer: "/id",
		},
		{
			name:        "explicit_null_end_date",
			raw:         `{"id":"ev-1","name":"E","kind":"relocation","status":"planned","eventDate":"2026-07-01","endDate":null,"impacts":{"taxTreatment":"not_applicable"}}`,
			wantPointer: "/endDate",
		},
		{
			name:        "blank_end_date",
			raw:         `{"id":"ev-1","name":"E","kind":"relocation","status":"planned","eventDate":"2026-07-01","endDate":"  ","impacts":{"taxTreatment":"not_applicable"}}`,
			wantPointer: "/endDate",
		},
		{
			name:        "end_date_before_event_date",
			raw:         `{"id":"ev-1","name":"E","kind":"parental_leave","status":"planned","eventDate":"2026-07-01","endDate":"2026-06-30","impacts":{"taxTreatment":"not_applicable"}}`,
			wantPointer: "/endDate",
		},
		{
			name:        "invalid_civil_date",
			raw:         `{"id":"ev-1","name":"E","kind":"relocation","status":"planned","eventDate":"2026-02-29","impacts":{"taxTreatment":"not_applicable"}}`,
			wantPointer: "/eventDate",
		},
		{
			name:        "invalid_kind",
			raw:         `{"id":"ev-1","name":"E","kind":"lottery","status":"planned","eventDate":"2026-07-01","impacts":{"taxTreatment":"not_applicable"}}`,
			wantPointer: "/kind",
		},
		{
			name:        "invalid_status",
			raw:         `{"id":"ev-1","name":"E","kind":"relocation","status":"active","eventDate":"2026-07-01","impacts":{"taxTreatment":"not_applicable"}}`,
			wantPointer: "/status",
		},
		{
			name:        "missing_tax_treatment",
			raw:         `{"id":"ev-1","name":"E","kind":"relocation","status":"planned","eventDate":"2026-07-01","impacts":{}}`,
			wantPointer: "/impacts/taxTreatment",
		},
		{
			name:        "invalid_filing_status",
			raw:         `{"id":"ev-1","name":"E","kind":"marriage_separation","status":"planned","eventDate":"2026-07-01","impacts":{"taxTreatment":"not_applicable","taxFilingStatusAfter":"divorced"}}`,
			wantPointer: "/impacts/taxFilingStatusAfter",
		},
		{
			name:        "unknown_impacts_field",
			raw:         `{"id":"ev-1","name":"E","kind":"relocation","status":"planned","eventDate":"2026-07-01","impacts":{"taxTreatment":"not_applicable","inferredStateTax":100}}`,
			wantPointer: "/impacts/inferredStateTax",
		},
		{
			name:        "earner_index_out_of_range",
			raw:         `{"id":"ev-1","name":"E","kind":"employment_change","status":"planned","eventDate":"2026-07-01","impacts":{"taxTreatment":"not_applicable"},"investMapping":{"earnerIndex":2}}`,
			wantPointer: "/investMapping/earnerIndex",
		},
		{
			name:        "negative_new_annual_salary",
			raw:         `{"id":"ev-1","name":"E","kind":"employment_change","status":"planned","eventDate":"2026-07-01","impacts":{"taxTreatment":"not_applicable"},"investMapping":{"earnerIndex":0,"newAnnualSalary":{"currency":"USD","amount":"-1.00"}}}`,
			wantPointer: "/investMapping/newAnnualSalary",
		},
		{
			name:        "survivor_factor_out_of_range",
			raw:         `{"id":"ev-1","name":"E","kind":"member_death","status":"planned","eventDate":"2026-07-01","impacts":{"taxTreatment":"tax_exempt"},"investMapping":{"earnerIndex":0,"survivorSpendingFactorBps":20001}}`,
			wantPointer: "/investMapping/survivorSpendingFactorBps",
		},
		{
			name:        "duplicate_affected_entity",
			raw:         `{"id":"ev-1","name":"E","kind":"relocation","status":"planned","eventDate":"2026-07-01","affectedEntityIds":["pat","pat"],"impacts":{"taxTreatment":"not_applicable"}}`,
			wantPointer: "/affectedEntityIds/1",
		},
		{
			name:        "duplicate_affected_goal",
			raw:         `{"id":"ev-1","name":"E","kind":"relocation","status":"planned","eventDate":"2026-07-01","affectedGoalIds":["g1","g1"],"impacts":{"taxTreatment":"not_applicable"}}`,
			wantPointer: "/affectedGoalIds/1",
		},
		{
			name:        "secret_material_in_notes",
			raw:         `{"id":"ev-1","name":"E","kind":"relocation","status":"planned","eventDate":"2026-07-01","impacts":{"taxTreatment":"not_applicable"},"notes":"abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"}`,
			wantPointer: "/notes",
		},
		{
			name:        "secret_material_in_name",
			raw:         `{"id":"ev-1","name":"-----BEGIN PRIVATE KEY-----","kind":"relocation","status":"planned","eventDate":"2026-07-01","impacts":{"taxTreatment":"not_applicable"}}`,
			wantPointer: "/name",
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			var ev HouseholdLifeEvent
			err := json.Unmarshal([]byte(tc.raw), &ev)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("got err=%v, want ErrInvalidInput", err)
			}
			ptr, ok := contractjson.Pointer(err)
			if !ok || ptr != tc.wantPointer {
				t.Fatalf("pointer = (%q, %v), want %q (err=%v)", ptr, ok, tc.wantPointer, err)
			}
		})
	}

	// ComposeLifeEventsRequest strict JSON decoding & defaults.
	var compReq ComposeLifeEventsRequest
	if err := json.Unmarshal([]byte(`{"asOf":"2026-06-30"}`), &compReq); err != nil {
		t.Fatalf("Unmarshal minimal ComposeLifeEventsRequest: %v", err)
	}
	if compReq.HorizonMonths != HouseholdLifeEventDefaultHorizonMonths {
		t.Fatalf("default HorizonMonths = %d, want %d", compReq.HorizonMonths, HouseholdLifeEventDefaultHorizonMonths)
	}
	for _, tc := range []struct {
		name string
		raw  string
		ptr  string
	}{
		{"zero_horizon", `{"asOf":"2026-06-30","horizonMonths":0}`, "/horizonMonths"},
		{"excess_horizon", `{"asOf":"2026-06-30","horizonMonths":721}`, "/horizonMonths"},
		{"dup_event_ids", `{"asOf":"2026-06-30","eventIds":["ev-1","ev-1"]}`, "/eventIds/1"},
		{"invalid_status", `{"asOf":"2026-06-30","includeStatuses":["active"]}`, "/includeStatuses/0"},
		{"unknown_field", `{"asOf":"2026-06-30","bogus":true}`, "/bogus"},
	} {
		t.Run("compose_req_"+tc.name, func(t *testing.T) {
			var r ComposeLifeEventsRequest
			err := json.Unmarshal([]byte(tc.raw), &r)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("got err=%v, want ErrInvalidInput", err)
			}
			if ptr, ok := contractjson.Pointer(err); !ok || ptr != tc.ptr {
				t.Fatalf("pointer = (%q, %v), want %q (err=%v)", ptr, ok, tc.ptr, err)
			}
		})
	}

	// CRUD request types strict JSON decoding (valid + invalid).
	var saveReq SaveLifeEventRequest
	if err := json.Unmarshal([]byte(`{"payload":`+rawValid+`,"effectiveAt":"2026-06-30","expectedRevision":"1","actorEntityId":"pat","sourceDocId":"doc-1","proposalId":"prop-1"}`), &saveReq); err != nil {
		t.Fatalf("Unmarshal valid SaveLifeEventRequest: %v", err)
	}
	if saveReq.ExpectedRevision != "1" || saveReq.ActorEntityID != "pat" {
		t.Fatalf("unexpected decoded SaveLifeEventRequest: %+v", saveReq)
	}
	var badSave SaveLifeEventRequest
	if err := json.Unmarshal([]byte(`{"payload":`+rawValid+`,"effectiveAt":"2026-06-30","expectedRevision":"0"}`), &badSave); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad expectedRevision err = %v, want ErrInvalidInput", err)
	}

	var getReq GetLifeEventRequest
	if err := json.Unmarshal([]byte(`{"id":"ev-parental-leave","asOf":"2026-06-30"}`), &getReq); err != nil {
		t.Fatalf("Unmarshal valid GetLifeEventRequest: %v", err)
	}
	var badGet GetLifeEventRequest
	if err := json.Unmarshal([]byte(`{"id":"ev-parental-leave","asOf":""}`), &badGet); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("blank asOf err = %v, want ErrInvalidInput", err)
	}

	var listReq ListLifeEventsRequest
	if err := json.Unmarshal([]byte(`{"asOf":"2026-06-30","kind":"parental_leave","status":"hypothetical","entityId":"pat","goalId":"goal-retirement","includeArchived":true}`), &listReq); err != nil {
		t.Fatalf("Unmarshal valid ListLifeEventsRequest: %v", err)
	}
	var badList ListLifeEventsRequest
	if err := json.Unmarshal([]byte(`{"kind":"  "}`), &badList); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("blank kind filter err = %v, want ErrInvalidInput", err)
	}

	var archReq ArchiveLifeEventRequest
	if err := json.Unmarshal([]byte(`{"id":"ev-parental-leave","effectiveAt":"2026-07-01","expectedRevision":"2","actorEntityId":"pat"}`), &archReq); err != nil {
		t.Fatalf("Unmarshal valid ArchiveLifeEventRequest: %v", err)
	}
	var badArch ArchiveLifeEventRequest
	if err := json.Unmarshal([]byte(`{"id":"ev-parental-leave","effectiveAt":"2026-07-01","expectedRevision":"2","extra":1}`), &badArch); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown field on ArchiveLifeEventRequest err = %v, want ErrInvalidInput", err)
	}
}

func TestLifeEventCRUDAll11KindsBiTemporalRevisionAndVerify(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openLifeEventTestHousehold(t, backend)

			// Empty store checks.
			if _, err := h.GetLifeEvent(ctx, GetLifeEventRequest{ID: "ev-parental-leave"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetLifeEvent(empty) err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetLifeEvent(ctx, GetLifeEventRequest{ID: "ev-parental-leave", AsOf: "2026-06-30"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetLifeEvent(asOf empty) err = %v, want ErrNotFound", err)
			}
			emptyList, err := h.ListLifeEvents(ctx, ListLifeEventsRequest{})
			if err != nil || emptyList == nil || len(emptyList) != 0 {
				t.Fatalf("ListLifeEvents(empty) = (%#v, %v), want non-nil empty slice", emptyList, err)
			}
			if _, err := h.ArchiveLifeEvent(ctx, ArchiveLifeEventRequest{
				ID:               "ev-parental-leave",
				EffectiveAt:      "2026-06-30",
				ExpectedRevision: Revision("1"),
			}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("ArchiveLifeEvent(empty) err = %v, want ErrNotFound", err)
			}

			// First create with non-empty expectedRevision fails with ErrNotFound.
			ev := sampleWorkedCase2ParentalLeave()
			if _, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{
				Payload:          ev,
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: Revision("1"),
			}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("SaveLifeEvent(nonexistent with expectedRev) err = %v, want ErrNotFound", err)
			}

			// Create rev 1.
			rev1, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{
				Payload:       ev,
				EffectiveAt:   "2026-06-01",
				ActorEntityID: "pat",
				SourceDocID:   "doc-plan-1",
				ProposalID:    "prop-1",
			})
			if err != nil {
				t.Fatalf("SaveLifeEvent(create): %v", err)
			}
			if rev1.SchemaVersion != HouseholdLifeEventSchemaVersion || rev1.Revision != "1" || rev1.Status != EnvelopeStatusActive {
				t.Fatalf("unexpected rev1 envelope: %+v", rev1)
			}

			// Duplicate create without expectedRevision returns ErrAlreadyExists.
			if _, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{
				Payload:     ev,
				EffectiveAt: "2026-06-01",
			}); !errors.Is(err, ErrAlreadyExists) {
				t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
			}

			// Stale expectedRevision returns ErrRevisionConflict.
			if _, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{
				Payload:          ev,
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: Revision("99"),
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("stale expectedRevision err = %v, want ErrRevisionConflict", err)
			}

			// Guarded idempotent no-op returns rev 1 unchanged without adding revision row.
			noopEnv, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{
				Payload:          ev,
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: Revision("1"),
				ActorEntityID:    "pat",
				SourceDocID:      "doc-plan-1",
				ProposalID:       "prop-1",
			})
			if err != nil {
				t.Fatalf("idempotent save err: %v", err)
			}
			if noopEnv.Revision != "1" || noopEnv.RecordedAt != rev1.RecordedAt {
				t.Fatalf("idempotent save mutated revision/timestamp: got %+v want %+v", noopEnv, rev1)
			}
			if curCnt, revCnt := countLifeEventRows(t, h); curCnt != 1 || revCnt != 1 {
				t.Fatalf("after noop counts = (%d, %d), want (1, 1)", curCnt, revCnt)
			}

			// Update to rev 2 at later effectiveAt (status hypothetical -> planned, expense +$600).
			ev2 := ev
			ev2.Status = LifeEventStatusPlanned
			ev2.Impacts.MonthlyExpenseDelta = knownBalPtr(600_00)
			rev2, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{
				Payload:          ev2,
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: Revision("1"),
			})
			if err != nil {
				t.Fatalf("SaveLifeEvent(rev2): %v", err)
			}
			if rev2.Revision != "2" {
				t.Fatalf("rev2.Revision = %q, want 2", rev2.Revision)
			}

			// Bi-temporal GetLifeEvent(asOf).
			if _, err := h.GetLifeEvent(ctx, GetLifeEventRequest{ID: ev.ID, AsOf: "2026-05-31"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetLifeEvent(before rev1) err = %v, want ErrNotFound", err)
			}
			asOfRev1, err := h.GetLifeEvent(ctx, GetLifeEventRequest{ID: ev.ID, AsOf: "2026-06-10"})
			if err != nil {
				t.Fatalf("GetLifeEvent(asOf rev1): %v", err)
			}
			if asOfRev1.Revision != "1" || asOfRev1.Payload.Status != LifeEventStatusHypothetical {
				t.Fatalf("asOf 2026-06-10 got rev=%q status=%q, want rev=1 hypothetical", asOfRev1.Revision, asOfRev1.Payload.Status)
			}
			asOfRev2, err := h.GetLifeEvent(ctx, GetLifeEventRequest{ID: ev.ID, AsOf: "2026-06-15"})
			if err != nil {
				t.Fatalf("GetLifeEvent(asOf rev2): %v", err)
			}
			if asOfRev2.Revision != "2" || asOfRev2.Payload.Status != LifeEventStatusPlanned {
				t.Fatalf("asOf 2026-06-15 got rev=%q status=%q, want rev=2 planned", asOfRev2.Revision, asOfRev2.Payload.Status)
			}

			// Archive rev 2 -> tombstoned rev 3.
			if _, err := h.ArchiveLifeEvent(ctx, ArchiveLifeEventRequest{
				ID:               ev.ID,
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: Revision("1"),
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("ArchiveLifeEvent(stale rev) err = %v, want ErrRevisionConflict", err)
			}
			rev3, err := h.ArchiveLifeEvent(ctx, ArchiveLifeEventRequest{
				ID:               ev.ID,
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: Revision("2"),
			})
			if err != nil {
				t.Fatalf("ArchiveLifeEvent: %v", err)
			}
			if rev3.Revision != "3" || rev3.Status != EnvelopeStatusTombstoned {
				t.Fatalf("unexpected rev3 tombstone: %+v", rev3)
			}
			if _, err := h.GetLifeEvent(ctx, GetLifeEventRequest{ID: ev.ID}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetLifeEvent(archived) err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetLifeEvent(ctx, GetLifeEventRequest{ID: ev.ID, AsOf: "2026-06-20"}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetLifeEvent(asOf archived) err = %v, want ErrNotFound", err)
			}
			// Bi-temporal replay prior to archive still returns rev 2.
			beforeArchive, err := h.GetLifeEvent(ctx, GetLifeEventRequest{ID: ev.ID, AsOf: "2026-06-19"})
			if err != nil || beforeArchive.Revision != "2" {
				t.Fatalf("GetLifeEvent(before archive) = (%+v, %v), want rev 2", beforeArchive, err)
			}
			// ListLifeEvents(includeArchived: true) surfaces tombstoned rev 3.
			withArchived, err := h.ListLifeEvents(ctx, ListLifeEventsRequest{IncludeArchived: true})
			if err != nil || len(withArchived) != 1 || withArchived[0].Status != EnvelopeStatusTombstoned || withArchived[0].Revision != "3" {
				t.Fatalf("ListLifeEvents(includeArchived) = (%+v, %v), want 1 tombstoned rev 3", withArchived, err)
			}

			// Re-adopt after archive: wrong expectedRevision conflicts; omitted writes rev 4.
			if _, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{
				Payload:          ev,
				EffectiveAt:      "2026-06-25",
				ExpectedRevision: Revision("2"),
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("re-adopt stale expectedRevision err = %v, want ErrRevisionConflict", err)
			}
			rev4, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{
				Payload:     ev,
				EffectiveAt: "2026-06-25",
			})
			if err != nil || rev4.Revision != "4" || rev4.Status != EnvelopeStatusActive {
				t.Fatalf("re-adopt got (%+v, %v), want active rev 4", rev4, err)
			}

			// Persist all 11 event kinds across all 4 statuses and verify conjunctive list filters.
			statuses := []HouseholdLifeEventStatus{
				LifeEventStatusPlanned, LifeEventStatusHypothetical, LifeEventStatusOccurred, LifeEventStatusCanceled,
			}
			for i, kind := range allElevenLifeEventKinds() {
				item := HouseholdLifeEvent{
					ID:                "ev-kind-" + string(kind),
					Name:              "Event " + string(kind),
					Kind:              kind,
					Status:            statuses[i%len(statuses)],
					EventDate:         "2026-08-01",
					AffectedEntityIDs: []string{"ent-" + string(kind)},
					AffectedGoalIDs:   []string{"goal-" + string(kind)},
					Impacts:           LifeEventFinancialImpacts{TaxTreatment: LifeEventTaxNotApplicable},
				}
				if _, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{
					Payload:     item,
					EffectiveAt: "2026-06-30",
				}); err != nil {
					t.Fatalf("SaveLifeEvent(%s): %v", kind, err)
				}
			}

			allActive, err := h.ListLifeEvents(ctx, ListLifeEventsRequest{})
			if err != nil || len(allActive) != 12 {
				t.Fatalf("ListLifeEvents(all active) len=%d err=%v, want 12", len(allActive), err)
			}
			// Verify ascending ID sort.
			for i := 1; i < len(allActive); i++ {
				if allActive[i-1].Payload.ID >= allActive[i].Payload.ID {
					t.Fatalf("ListLifeEvents not sorted ascending: %q >= %q", allActive[i-1].Payload.ID, allActive[i].Payload.ID)
				}
			}
			// Filter by kind, status, entityId, goalId, asOf.
			filtered, err := h.ListLifeEvents(ctx, ListLifeEventsRequest{
				AsOf:     "2026-06-30",
				Kind:     LifeEventKindInheritance,
				Status:   LifeEventStatusPlanned,
				EntityID: "ent-inheritance",
				GoalID:   "goal-inheritance",
			})
			if err != nil || len(filtered) != 1 || filtered[0].Payload.ID != "ev-kind-inheritance" {
				t.Fatalf("conjunctive filter got (%+v, %v), want [ev-kind-inheritance]", filtered, err)
			}

			// Verify package-internal *Tx helpers work directly inside one transaction.
			err = h.db.Update(ctx, func(tx household.Writer) error {
				now := time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)
				txSaved, err := saveLifeEventTx(tx, now, SaveLifeEventRequest{
					Payload: HouseholdLifeEvent{
						ID:        "ev-tx-direct",
						Name:      "Direct Tx Event",
						Kind:      LifeEventKindRelocation,
						Status:    LifeEventStatusPlanned,
						EventDate: "2026-09-01",
						Impacts: LifeEventFinancialImpacts{
							OneTimeCashFlow: knownBalPtr(-4500_00),
							TaxTreatment:    LifeEventTaxNotApplicable,
						},
					},
					EffectiveAt: "2026-06-30",
				})
				if err != nil {
					return err
				}
				gotTx, err := getLifeEventTx(tx, GetLifeEventRequest{ID: "ev-tx-direct"})
				if err != nil || gotTx.Revision != txSaved.Revision {
					t.Fatalf("getLifeEventTx = (%+v, %v)", gotTx, err)
				}
				listTx, err := listLifeEventsTx(tx, ListLifeEventsRequest{Kind: LifeEventKindRelocation})
				if err != nil || len(listTx) < 1 {
					t.Fatalf("listLifeEventsTx = (%d, %v)", len(listTx), err)
				}
				compTx, err := composeLifeEventsTx(tx, ComposeLifeEventsRequest{
					AsOf:          "2026-06-30",
					EventIDs:      []string{"ev-tx-direct"},
					HorizonMonths: 12,
				})
				if err != nil || len(compTx.MonthlyImpacts) != 1 || compTx.MonthlyImpacts[0].OneTimeCashFlow.Cents() != -4500_00 {
					t.Fatalf("composeLifeEventsTx = (%+v, %v)", compTx, err)
				}
				archTx, err := archiveLifeEventTx(tx, now, ArchiveLifeEventRequest{
					ID:               "ev-tx-direct",
					EffectiveAt:      "2026-07-01",
					ExpectedRevision: txSaved.Revision,
				})
				if err != nil || archTx.Status != EnvelopeStatusTombstoned {
					t.Fatalf("archiveLifeEventTx = (%+v, %v)", archTx, err)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("*Tx helper transaction failed: %v", err)
			}

			// Verify full C10 storage integrity (internal/storage/verify_c10.go parity).
			ver, err := h.Verify(ctx)
			if err != nil {
				t.Fatalf("h.Verify: %v", err)
			}
			if !ver.Valid {
				t.Fatalf("h.Verify failed with issues: %+v", ver.Issues)
			}

			// Verify future schemaVersion fails closed with ErrUnsupportedSchemaVersion.
			futureEnvJSON := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"2026-06-30","recordedAt":"2026-06-30T12:00:00Z","payload":{"id":"ev-future","name":"Future","kind":"relocation","status":"planned","eventDate":"2026-08-01","affectedEntityIds":[],"affectedGoalIds":[],"impacts":{"taxTreatment":"not_applicable"}}}`
			futureRow, _ := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnvJSON})
			if err := h.db.Update(ctx, func(tx household.Writer) error {
				if err := tx.Put(storage.K(householdLifeEventCollection, "ev-future"), futureRow); err != nil {
					return err
				}
				return tx.Put(household.Key{
					Collection: householdLifeEventRevisionCollection,
					Parts:      []string{"ev-future", storage.FormatRevisionKey(1)},
				}, futureRow)
			}); err != nil {
				t.Fatalf("seed future schemaVersion row: %v", err)
			}
			if _, err := h.GetLifeEvent(ctx, GetLifeEventRequest{ID: "ev-future"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("GetLifeEvent(future schema) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.GetLifeEvent(ctx, GetLifeEventRequest{ID: "ev-future", AsOf: "2026-06-30"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("GetLifeEvent(future schema asOf) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.ListLifeEvents(ctx, ListLifeEventsRequest{}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("ListLifeEvents(future schema) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
		})
	}
}

func TestComposeLifeEventsWorkedCase2ParentalLeave(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openLifeEventTestHousehold(t, backend)

			// Seed C1 entity "pat" so affectedEntityIds resolves cleanly.
			saveSampleEntity(t, h, "pat", "Pat", "2026-01-01")

			if _, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{
				Payload:     sampleWorkedCase2ParentalLeave(),
				EffectiveAt: "2026-06-30",
			}); err != nil {
				t.Fatalf("SaveLifeEvent: %v", err)
			}

			// Default ComposeLifeEvents excludes hypothetical events.
			defaultRes, err := h.ComposeLifeEvents(ctx, ComposeLifeEventsRequest{
				AsOf:          "2026-06-30",
				HorizonMonths: 12,
			})
			if err != nil {
				t.Fatalf("ComposeLifeEvents(default): %v", err)
			}
			if len(defaultRes.AppliedEventIDs) != 0 || len(defaultRes.MonthlyImpacts) != 0 || defaultRes.Completeness != "complete" {
				t.Fatalf("default compose should exclude hypothetical event: %+v", defaultRes)
			}

			// Including hypothetical status (or explicit EventIDs) reproduces Worked Case 2 exactly.
			res, err := h.ComposeLifeEvents(ctx, ComposeLifeEventsRequest{
				AsOf:            "2026-06-30",
				IncludeStatuses: []HouseholdLifeEventStatus{LifeEventStatusPlanned, LifeEventStatusHypothetical},
				HorizonMonths:   12,
			})
			if err != nil {
				t.Fatalf("ComposeLifeEvents(Worked Case 2): %v", err)
			}
			if res.Completeness != "complete" || len(res.MissingInputs) != 0 {
				t.Fatalf("expected complete result with zero missingInputs, got completeness=%q missing=%v", res.Completeness, res.MissingInputs)
			}
			if !slices.Equal(res.AppliedEventIDs, []string{"ev-parental-leave"}) {
				t.Fatalf("appliedEventIds = %v", res.AppliedEventIDs)
			}
			if len(res.MonthlyImpacts) != 6 {
				t.Fatalf("len(monthlyImpacts) = %d, want 6 (months 1..6)", len(res.MonthlyImpacts))
			}
			wantMonths := []string{"2026-07", "2026-08", "2026-09", "2026-10", "2026-11", "2026-12"}
			for i, wantMonth := range wantMonths {
				got := res.MonthlyImpacts[i]
				if got.MonthOffset != i+1 || got.Month != wantMonth {
					t.Fatalf("impact[%d] offset/month = (%d, %q), want (%d, %q)", i, got.MonthOffset, got.Month, i+1, wantMonth)
				}
				if got.IncomeDelta.Cents() != -3000_00 ||
					got.ExpenseDelta.Cents() != 500_00 ||
					got.DebtPaymentDelta.Cents() != 0 ||
					got.OneTimeCashFlow.Cents() != 0 ||
					got.OneTimeTaxImpact.Cents() != 0 ||
					got.NetMonthlyCapacityDelta.Cents() != -3500_00 {
					t.Fatalf("impact[%d] amounts = %+v, want income=-3000.00 expense=500.00 netCapacity=-3500.00", i, got)
				}
				if !slices.Equal(got.EventIDs, []string{"ev-parental-leave"}) {
					t.Fatalf("impact[%d] eventIds = %v", i, got.EventIDs)
				}
			}

			// Verify Invest LifeEvent mapping for parental_leave -> career_break (Year=1/12, Duration=0.5).
			if len(res.InvestLifeEvents) != 1 || len(res.UnmappedEventDiagnostics) != 0 {
				t.Fatalf("investLifeEvents=%+v unmapped=%+v", res.InvestLifeEvents, res.UnmappedEventDiagnostics)
			}
			ie := res.InvestLifeEvents[0]
			if ie.Type != LifeEventsTypeKindCareerBreak || ie.EarnerIndex != 0 || math.Abs(ie.Year-1.0/12.0) > 1e-12 {
				t.Fatalf("unexpected career_break event: %+v", ie)
			}
			if ie.Parameters == nil || ie.Parameters.Duration == nil || math.Abs(*ie.Parameters.Duration-0.5) > 1e-12 {
				t.Fatalf("expected duration=0.5 years for 6-month parental leave, got %+v", ie.Parameters)
			}

			// Explicit EventIDs selection also includes hypothetical without IncludeStatuses.
			byID, err := h.ComposeLifeEvents(ctx, ComposeLifeEventsRequest{
				AsOf:          "2026-06-30",
				EventIDs:      []string{"ev-parental-leave"},
				HorizonMonths: 12,
			})
			if err != nil {
				t.Fatalf("ComposeLifeEvents(byID): %v", err)
			}
			if !reflect.DeepEqual(byID, res) {
				t.Fatalf("byID compose differed from status-filtered compose:\nbyID=%+v\nres =%+v", byID, res)
			}
		})
	}
}

func TestComposeLifeEventsBoundary2BTaxNonFabricationAndDanglingEntity(t *testing.T) {
	ctx := t.Context()
	h := openLifeEventTestHousehold(t, "sqlite")

	patEnv := saveSampleEntity(t, h, "pat", "Pat", "2026-01-01")

	// Boundary 2B: property_sale with oneTimeCashFlow +$80,000, taxTreatment capital_gain, oneTimeTaxImpact nil.
	propSale := HouseholdLifeEvent{
		ID:                "ev-prop-sale",
		Name:              "Primary Home Sale",
		Kind:              LifeEventKindPropertySale,
		Status:            LifeEventStatusPlanned,
		EventDate:         "2026-08-15",
		AffectedEntityIDs: []string{"pat"},
		Impacts: LifeEventFinancialImpacts{
			OneTimeCashFlow: knownBalPtr(80000_00),
			TaxTreatment:    LifeEventTaxCapitalGain,
		},
	}
	if _, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{
		Payload:     propSale,
		EffectiveAt: "2026-06-30",
	}); err != nil {
		t.Fatalf("SaveLifeEvent(ev-prop-sale): %v", err)
	}

	res2B, err := h.ComposeLifeEvents(ctx, ComposeLifeEventsRequest{
		AsOf:          "2026-06-30",
		EventIDs:      []string{"ev-prop-sale"},
		HorizonMonths: 12,
	})
	if err != nil {
		t.Fatalf("ComposeLifeEvents(Boundary 2B): %v", err)
	}
	if res2B.Completeness != "partial" {
		t.Fatalf("Completeness = %q, want partial", res2B.Completeness)
	}
	if !slices.Equal(res2B.MissingInputs, []string{"life_event_tax_impact:ev-prop-sale"}) {
		t.Fatalf("MissingInputs = %v, want [life_event_tax_impact:ev-prop-sale]", res2B.MissingInputs)
	}
	if len(res2B.MonthlyImpacts) != 1 ||
		res2B.MonthlyImpacts[0].MonthOffset != 2 ||
		res2B.MonthlyImpacts[0].Month != "2026-08" ||
		res2B.MonthlyImpacts[0].OneTimeCashFlow.Cents() != 80000_00 ||
		res2B.MonthlyImpacts[0].OneTimeTaxImpact.Cents() != 0 {
		t.Fatalf("unexpected Boundary 2B monthlyImpacts: %+v", res2B.MonthlyImpacts)
	}
	if len(res2B.InvestLifeEvents) != 0 || len(res2B.UnmappedEventDiagnostics) != 1 ||
		res2B.UnmappedEventDiagnostics[0].Reason != LifeEventUnmappedHouseholdLayerOnly {
		t.Fatalf("expected household_layer_only diagnostic for property_sale: invest=%+v unmapped=%+v", res2B.InvestLifeEvents, res2B.UnmappedEventDiagnostics)
	}

	// Verify all tax-treatment boundaries:
	// 1. capital_gain with explicit Known $0.00 tax (e.g. IRC 121 exclusion) -> NO missing tax input.
	// 2. ordinary_income with unknown Balance{} -> emits life_event_tax_impact.
	// 3. unknown taxTreatment with nil -> emits life_event_tax_impact.
	// 4. tax_exempt with nil -> NO missing tax input.
	// 5. Dangling entity + unknown monthlyIncomeDelta -> emits both tokens.
	for _, ev := range []HouseholdLifeEvent{
		{
			ID:        "ev-capgain-zero-tax",
			Name:      "Excluded Home Sale",
			Kind:      LifeEventKindPropertySale,
			Status:    LifeEventStatusPlanned,
			EventDate: "2026-09-01",
			Impacts: LifeEventFinancialImpacts{
				OneTimeCashFlow:  knownBalPtr(50000_00),
				OneTimeTaxImpact: knownBalPtr(0),
				TaxTreatment:     LifeEventTaxCapitalGain,
			},
		},
		{
			ID:        "ev-ord-unknown-tax",
			Name:      "Severance Payout",
			Kind:      LifeEventKindEmploymentChange,
			Status:    LifeEventStatusPlanned,
			EventDate: "2026-09-01",
			Impacts: LifeEventFinancialImpacts{
				OneTimeCashFlow:  knownBalPtr(20000_00),
				OneTimeTaxImpact: unknownBalPtr(),
				TaxTreatment:     LifeEventTaxOrdinaryIncome,
			},
		},
		{
			ID:        "ev-unknown-treatment",
			Name:      "Complex Settlement",
			Kind:      LifeEventKindInheritance,
			Status:    LifeEventStatusPlanned,
			EventDate: "2026-10-01",
			Impacts: LifeEventFinancialImpacts{
				OneTimeCashFlow: knownBalPtr(10000_00),
				TaxTreatment:    LifeEventTaxUnknown,
			},
		},
		{
			ID:        "ev-tax-exempt",
			Name:      "Tax-Free Inheritance",
			Kind:      LifeEventKindInheritance,
			Status:    LifeEventStatusPlanned,
			EventDate: "2026-10-01",
			Impacts: LifeEventFinancialImpacts{
				OneTimeCashFlow: knownBalPtr(25000_00),
				TaxTreatment:    LifeEventTaxExempt,
			},
		},
		{
			ID:                "ev-dangling-and-unknown-inc",
			Name:              "Relocation With Unknown Salary Shift",
			Kind:              LifeEventKindRelocation,
			Status:            LifeEventStatusPlanned,
			EventDate:         "2026-11-01",
			AffectedEntityIDs: []string{"pat", "ghost-entity"},
			Impacts: LifeEventFinancialImpacts{
				MonthlyIncomeDelta: unknownBalPtr(),
				TaxTreatment:       LifeEventTaxNotApplicable,
			},
		},
	} {
		if _, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{Payload: ev, EffectiveAt: "2026-06-30"}); err != nil {
			t.Fatalf("SaveLifeEvent(%s): %v", ev.ID, err)
		}
	}

	// Known zero tax & tax_exempt are complete.
	completePair, err := h.ComposeLifeEvents(ctx, ComposeLifeEventsRequest{
		AsOf:          "2026-06-30",
		EventIDs:      []string{"ev-capgain-zero-tax", "ev-tax-exempt"},
		HorizonMonths: 12,
	})
	if err != nil {
		t.Fatalf("ComposeLifeEvents(completePair): %v", err)
	}
	if completePair.Completeness != "complete" || len(completePair.MissingInputs) != 0 {
		t.Fatalf("expected complete for known-$0 tax & tax_exempt, got completeness=%q missing=%v", completePair.Completeness, completePair.MissingInputs)
	}

	// All combined emit exact sorted unique missingInputs.
	allMissing, err := h.ComposeLifeEvents(ctx, ComposeLifeEventsRequest{
		AsOf:          "2026-06-30",
		HorizonMonths: 12,
	})
	if err != nil {
		t.Fatalf("ComposeLifeEvents(allMissing): %v", err)
	}
	wantMissing := []string{
		"dangling_entity:ghost-entity",
		"life_event_monthly_income_delta:ev-dangling-and-unknown-inc",
		"life_event_tax_impact:ev-ord-unknown-tax",
		"life_event_tax_impact:ev-prop-sale",
		"life_event_tax_impact:ev-unknown-treatment",
	}
	if allMissing.Completeness != "partial" || !slices.Equal(allMissing.MissingInputs, wantMissing) {
		t.Fatalf("MissingInputs = %v (completeness=%q), want %v", allMissing.MissingInputs, allMissing.Completeness, wantMissing)
	}

	// Archiving "pat" effective 2026-06-15 causes "dangling_entity:pat" as of 2026-06-30.
	if _, err := h.ArchiveHouseholdEntity(ctx, ArchiveHouseholdEntityRequest{
		ID:               "pat",
		EffectiveAt:      "2026-06-15",
		ExpectedRevision: patEnv.Revision,
	}); err != nil {
		t.Fatalf("ArchiveHouseholdEntity(pat): %v", err)
	}
	afterArchiveEnt, err := h.ComposeLifeEvents(ctx, ComposeLifeEventsRequest{
		AsOf:          "2026-06-30",
		EventIDs:      []string{"ev-prop-sale"},
		HorizonMonths: 12,
	})
	if err != nil {
		t.Fatalf("ComposeLifeEvents(after archive pat): %v", err)
	}
	if !slices.Equal(afterArchiveEnt.MissingInputs, []string{"dangling_entity:pat", "life_event_tax_impact:ev-prop-sale"}) {
		t.Fatalf("expected dangling_entity:pat after archive, got %v", afterArchiveEnt.MissingInputs)
	}
}

func TestComposeLifeEventsInvestMappingOverlapAndScenarioNonMutation(t *testing.T) {
	ctx := t.Context()
	h := openLifeEventTestHousehold(t, "sqlite")

	// Seed a real saved scenario from examples/plan.json.
	rawPlan, err := os.ReadFile(filepath.Join("..", "examples", "plan.json"))
	if err != nil {
		t.Fatalf("read examples/plan.json: %v", err)
	}
	var basePlan Plan
	if err := json.Unmarshal(rawPlan, &basePlan); err != nil {
		t.Fatalf("unmarshal examples/plan.json: %v", err)
	}
	if _, err := h.CreateScenario(ctx, "base", basePlan); err != nil {
		t.Fatalf("CreateScenario(base): %v", err)
	}
	origScenario, err := h.GetScenario(ctx, "base")
	if err != nil {
		t.Fatalf("GetScenario(base): %v", err)
	}
	origLifeEventsCount := len(origScenario.Plan.LifeEvents)

	// Save events exercising:
	// - All 5 Invest-mappable kinds (employment_change salary_change + quit_job, parental_leave, birth_adoption, member_death, disability_ltc_shock)
	// - An Invest-mappable kind WITHOUT earnerIndex (emits missing_earner_index)
	// - Household-layer-only kinds (relocation, property_purchase, retirement, marriage_separation)
	// - Ongoing event started before asOf (recurring applies months 1..2, Invest emits already_started)
	// - Beyond-horizon event (emits outside_horizon)
	// - Overlapping non-round dollar amounts in 2026-08 (monthOffset 2)
	events := []HouseholdLifeEvent{
		{
			ID:        "ev-salary-up",
			Name:      "Promotion",
			Kind:      LifeEventKindEmploymentChange,
			Status:    LifeEventStatusPlanned,
			EventDate: "2026-08-01",
			EndDate:   "2026-09-30",
			Impacts: LifeEventFinancialImpacts{
				MonthlyIncomeDelta: knownBalPtr(1234_56),
				TaxTreatment:       LifeEventTaxNotApplicable,
			},
			InvestMapping: &LifeEventInvestMapping{
				EarnerIndex:     intPtrLE(0),
				NewAnnualSalary: usdPtrLE(150000_00),
			},
		},
		{
			ID:        "ev-quit",
			Name:      "Sabbatical Quit",
			Kind:      LifeEventKindEmploymentChange,
			Status:    LifeEventStatusPlanned,
			EventDate: "2026-09-01",
			Impacts: LifeEventFinancialImpacts{
				TaxTreatment: LifeEventTaxNotApplicable,
			},
			InvestMapping: &LifeEventInvestMapping{
				EarnerIndex: intPtrLE(0),
			},
		},
		{
			ID:        "ev-birth",
			Name:      "Second Child",
			Kind:      LifeEventKindBirthAdoption,
			Status:    LifeEventStatusPlanned,
			EventDate: "2026-08-01",
			EndDate:   "2026-08-31",
			Impacts: LifeEventFinancialImpacts{
				MonthlyExpenseDelta:          knownBalPtr(875_25),
				LiabilityMonthlyPaymentDelta: knownBalPtr(100_11),
				OneTimeCashFlow:              knownBalPtr(-2500_05),
				OneTimeTaxImpact:             knownBalPtr(-2000_00),
				TaxTreatment:                 LifeEventTaxNotApplicable,
			},
			InvestMapping: &LifeEventInvestMapping{
				EarnerIndex: intPtrLE(0),
			},
		},
		{
			ID:        "ev-death",
			Name:      "Mortality Stress",
			Kind:      LifeEventKindMemberDeath,
			Status:    LifeEventStatusHypothetical,
			EventDate: "2026-12-01",
			Impacts: LifeEventFinancialImpacts{
				TaxTreatment:         LifeEventTaxExempt,
				TaxFilingStatusAfter: LifeEventFilingStatusQualifyingSurvivingSpouse,
			},
			InvestMapping: &LifeEventInvestMapping{
				EarnerIndex:               intPtrLE(0),
				LifeInsuranceLumpSum:      usdPtrLE(500000_00),
				SSSurvivorAnnualBenefit:   usdPtrLE(24000_00),
				SurvivorSpendingFactorBps: intPtrLE(8000),
			},
		},
		{
			ID:        "ev-disability",
			Name:      "Disability Shock",
			Kind:      LifeEventKindDisabilityLTCShock,
			Status:    LifeEventStatusHypothetical,
			EventDate: "2027-01-01",
			Impacts: LifeEventFinancialImpacts{
				TaxTreatment: LifeEventTaxExempt,
			},
			InvestMapping: &LifeEventInvestMapping{
				EarnerIndex:      intPtrLE(0),
				LTDAnnualBenefit: usdPtrLE(60000_00),
				LTDIsTaxable:     boolPtrLE(false),
			},
		},
		{
			ID:        "ev-no-earner",
			Name:      "Leave Without Earner Index",
			Kind:      LifeEventKindParentalLeave,
			Status:    LifeEventStatusPlanned,
			EventDate: "2026-10-01",
			EndDate:   "2026-10-31",
			Impacts: LifeEventFinancialImpacts{
				MonthlyIncomeDelta: knownBalPtr(-1000_00),
				TaxTreatment:       LifeEventTaxNotApplicable,
			},
		},
		{
			ID:        "ev-ongoing",
			Name:      "Ongoing Leave",
			Kind:      LifeEventKindParentalLeave,
			Status:    LifeEventStatusOccurred,
			EventDate: "2026-05-01",
			EndDate:   "2026-08-31",
			Impacts: LifeEventFinancialImpacts{
				MonthlyIncomeDelta: knownBalPtr(-500_00),
				OneTimeCashFlow:    knownBalPtr(-999_00), // past one-time; must NOT apply
				TaxTreatment:       LifeEventTaxNotApplicable,
			},
			InvestMapping: &LifeEventInvestMapping{EarnerIndex: intPtrLE(0)},
		},
		{
			ID:        "ev-reloc",
			Name:      "Move to Austin",
			Kind:      LifeEventKindRelocation,
			Status:    LifeEventStatusPlanned,
			EventDate: "2026-11-01",
			Impacts:   LifeEventFinancialImpacts{TaxTreatment: LifeEventTaxNotApplicable},
		},
		{
			ID:        "ev-purchase",
			Name:      "Buy Home",
			Kind:      LifeEventKindPropertyPurchase,
			Status:    LifeEventStatusPlanned,
			EventDate: "2026-11-01",
			Impacts:   LifeEventFinancialImpacts{TaxTreatment: LifeEventTaxNotApplicable},
		},
		{
			ID:        "ev-retire",
			Name:      "Target Retirement",
			Kind:      LifeEventKindRetirement,
			Status:    LifeEventStatusPlanned,
			EventDate: "2026-11-01",
			Impacts:   LifeEventFinancialImpacts{TaxTreatment: LifeEventTaxNotApplicable},
		},
		{
			ID:        "ev-marriage",
			Name:      "Marriage",
			Kind:      LifeEventKindMarriageSeparation,
			Status:    LifeEventStatusPlanned,
			EventDate: "2026-11-01",
			Impacts:   LifeEventFinancialImpacts{TaxTreatment: LifeEventTaxNotApplicable},
		},
		{
			ID:        "ev-far-future",
			Name:      "Far Future Event",
			Kind:      LifeEventKindRetirement,
			Status:    LifeEventStatusPlanned,
			EventDate: "2035-01-01",
			Impacts:   LifeEventFinancialImpacts{TaxTreatment: LifeEventTaxNotApplicable},
		},
	}
	for _, ev := range events {
		if _, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{Payload: ev, EffectiveAt: "2026-06-30"}); err != nil {
			t.Fatalf("SaveLifeEvent(%s): %v", ev.ID, err)
		}
	}

	res, err := h.ComposeLifeEvents(ctx, ComposeLifeEventsRequest{
		AsOf:            "2026-06-30",
		ScenarioID:      "base",
		IncludeStatuses: []HouseholdLifeEventStatus{LifeEventStatusPlanned, LifeEventStatusHypothetical, LifeEventStatusOccurred},
		HorizonMonths:   12,
	})
	if err != nil {
		t.Fatalf("ComposeLifeEvents: %v", err)
	}
	if res.Completeness != "complete" || len(res.MissingInputs) != 0 {
		t.Fatalf("expected complete result, got completeness=%q missing=%v", res.Completeness, res.MissingInputs)
	}
	if res.ScenarioID != "base" || res.ScenarioRevision != origScenario.Revision || res.ComposedPlan == nil {
		t.Fatalf("unexpected scenario overlay metadata: id=%q rev=%q planNil=%v", res.ScenarioID, res.ScenarioRevision, res.ComposedPlan == nil)
	}

	// Check overlapping month 2 (2026-08): ev-salary-up (+$1,234.56 inc), ev-ongoing (-$500.00 inc),
	// ev-birth (+$875.25 exp, +$100.11 debt, -$2,500.05 oneTimeCash, -$2,000.00 oneTimeTax).
	// Net income = +734.56, exp = +875.25, debt = +100.11 -> netMonthlyCapacityDelta = 734.56 - 875.25 - 100.11 = -240.80.
	var aug *LifeEventMonthlyImpact
	for i := range res.MonthlyImpacts {
		if res.MonthlyImpacts[i].Month == "2026-08" {
			aug = &res.MonthlyImpacts[i]
			break
		}
	}
	if aug == nil {
		t.Fatalf("missing 2026-08 monthly impact in %+v", res.MonthlyImpacts)
	}
	if aug.MonthOffset != 2 ||
		aug.IncomeDelta.Cents() != 734_56 ||
		aug.ExpenseDelta.Cents() != 875_25 ||
		aug.DebtPaymentDelta.Cents() != 100_11 ||
		aug.OneTimeCashFlow.Cents() != -2500_05 ||
		aug.OneTimeTaxImpact.Cents() != -2000_00 ||
		aug.NetMonthlyCapacityDelta.Cents() != -240_80 {
		t.Fatalf("unexpected 2026-08 aggregate: %+v", *aug)
	}
	if !slices.Equal(aug.EventIDs, []string{"ev-birth", "ev-ongoing", "ev-salary-up"}) {
		t.Fatalf("2026-08 eventIds = %v", aug.EventIDs)
	}

	// Verify ongoing event started before asOf applies to month 1 (2026-07) with -$500.00 and NO past one-time cash.
	if res.MonthlyImpacts[0].MonthOffset != 1 || res.MonthlyImpacts[0].Month != "2026-07" ||
		res.MonthlyImpacts[0].IncomeDelta.Cents() != -500_00 ||
		res.MonthlyImpacts[0].OneTimeCashFlow.Cents() != 0 {
		t.Fatalf("unexpected 2026-07 ongoing impact: %+v", res.MonthlyImpacts[0])
	}

	// Verify all 5 mapped Invest LifeEvents.
	if len(res.InvestLifeEvents) != 5 {
		t.Fatalf("len(investLifeEvents) = %d, want 5: %+v", len(res.InvestLifeEvents), res.InvestLifeEvents)
	}
	byInvestID := make(map[string]LifeEvent, len(res.InvestLifeEvents))
	for _, ie := range res.InvestLifeEvents {
		byInvestID[*ie.ID] = ie
	}
	if ie := byInvestID["ev-salary-up"]; ie.Type != LifeEventsTypeKindSalaryChange || ie.Parameters == nil || ie.Parameters.NewSalary.Cents() != 150000_00 || math.Abs(ie.Year-2.0/12.0) > 1e-12 {
		t.Fatalf("bad ev-salary-up mapping: %+v", ie)
	}
	if ie := byInvestID["ev-quit"]; ie.Type != LifeEventsTypeKindQuitJob || ie.Parameters != nil || math.Abs(ie.Year-3.0/12.0) > 1e-12 {
		t.Fatalf("bad ev-quit mapping: %+v", ie)
	}
	if ie := byInvestID["ev-birth"]; ie.Type != LifeEventsTypeKindHaveChildren || ie.Parameters == nil || ie.Parameters.SpendingChange.Cents() != 875_25*12 {
		t.Fatalf("bad ev-birth mapping: %+v", ie)
	}
	if ie := byInvestID["ev-death"]; ie.Type != LifeEventsTypeKindEarnerDeath || ie.Parameters == nil ||
		ie.Parameters.LifeInsuranceLumpSum.Cents() != 500000_00 ||
		ie.Parameters.SSSurvivorAnnualBenefit.Cents() != 24000_00 ||
		math.Abs(*ie.Parameters.SurvivorSpendingFactor-0.8) > 1e-12 ||
		math.Abs(ie.Year-6.0/12.0) > 1e-12 {
		t.Fatalf("bad ev-death mapping: %+v", ie)
	}
	if ie := byInvestID["ev-disability"]; ie.Type != LifeEventsTypeKindEarnerDisability || ie.Parameters == nil ||
		ie.Parameters.LTDAnnualBenefit.Cents() != 60000_00 ||
		ie.Parameters.LTDIsTaxable == nil || *ie.Parameters.LTDIsTaxable != false ||
		math.Abs(ie.Year-7.0/12.0) > 1e-12 {
		t.Fatalf("bad ev-disability mapping: %+v", ie)
	}

	// Verify explicit unmappedEventDiagnostics cover all 7 non-Invest-mapped events.
	diagByID := make(map[string]UnmappedLifeEventDiagnostic, len(res.UnmappedEventDiagnostics))
	for _, d := range res.UnmappedEventDiagnostics {
		diagByID[d.EventID] = d
	}
	wantReasons := map[string]string{
		"ev-no-earner":  LifeEventUnmappedMissingEarnerIndex,
		"ev-ongoing":    LifeEventUnmappedAlreadyStarted,
		"ev-reloc":      LifeEventUnmappedHouseholdLayerOnly,
		"ev-purchase":   LifeEventUnmappedHouseholdLayerOnly,
		"ev-retire":     LifeEventUnmappedHouseholdLayerOnly,
		"ev-marriage":   LifeEventUnmappedHouseholdLayerOnly,
		"ev-far-future": LifeEventUnmappedOutsideHorizon,
	}
	if len(diagByID) != len(wantReasons) {
		t.Fatalf("unmapped diagnostics = %+v, want %d entries", res.UnmappedEventDiagnostics, len(wantReasons))
	}
	for id, wantReason := range wantReasons {
		if d, ok := diagByID[id]; !ok || d.Reason != wantReason || !strings.Contains(d.Message, id) {
			t.Fatalf("diagnostic for %q = (%+v, %v), want reason %q", id, d, ok, wantReason)
		}
	}

	// Verify ComposedPlan merges events cleanly, executes Forecast without error,
	// and NEVER mutates the stored scenario.
	if len(res.ComposedPlan.LifeEvents) != origLifeEventsCount+len(res.InvestLifeEvents) {
		t.Fatalf("ComposedPlan.LifeEvents len = %d, want %d", len(res.ComposedPlan.LifeEvents), origLifeEventsCount+len(res.InvestLifeEvents))
	}
	rows, err := Forecast(ctx, *res.ComposedPlan, 12)
	if err != nil {
		t.Fatalf("Forecast(ComposedPlan): %v", err)
	}
	if len(rows) != 13 {
		t.Fatalf("Forecast(ComposedPlan) rows = %d, want 13", len(rows))
	}
	afterScenario, err := h.GetScenario(ctx, "base")
	if err != nil {
		t.Fatalf("GetScenario(base after compose): %v", err)
	}
	if afterScenario.Revision != origScenario.Revision || len(afterScenario.Plan.LifeEvents) != origLifeEventsCount {
		t.Fatalf("ComposeLifeEvents mutated stored scenario! before rev=%q events=%d, after rev=%q events=%d",
			origScenario.Revision, origLifeEventsCount, afterScenario.Revision, len(afterScenario.Plan.LifeEvents))
	}

	// Missing scenarioId and missing eventId return ErrNotFound.
	if _, err := h.ComposeLifeEvents(ctx, ComposeLifeEventsRequest{
		AsOf:       "2026-06-30",
		ScenarioID: "does-not-exist",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing scenarioId err = %v, want ErrNotFound", err)
	}
	if _, err := h.ComposeLifeEvents(ctx, ComposeLifeEventsRequest{
		AsOf:     "2026-06-30",
		EventIDs: []string{"ev-missing"},
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing eventId err = %v, want ErrNotFound", err)
	}
}
