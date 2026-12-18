package planning

import (
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/examples"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func sampleCRUDMandate() HouseholdMandate {
	return HouseholdMandate{
		CashReserveFloor:    USDFromCents(2500000),
		CashReserveTarget:   USDFromCents(4000000),
		MonthlyInvestTarget: USDFromCents(350000),
		AllocationTargets: []MandateAllocationTarget{
			{AssetClass: "bonds", TargetBps: 2000, BandBps: 300},
			{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
			{AssetClass: "intl_equity", TargetBps: 2000, BandBps: 300},
		},
		MaxSingleStockBps:           1000,
		MinUmbrellaCoverageRatioBps: 15000,
		TaxPriorityOrder: []string{
			TaxPriorityEmergencyCash,
			TaxPriority401kMatch,
			TaxPriorityHSA,
			TaxPriorityRothIRA,
			TaxPriority401kMax,
			TaxPriorityTaxableBrokerage,
		},
		AlertMaterialityUSD: USDFromCents(50000),
		FamilyPriorities: []string{
			"Protect 6 months liquid emergency runway",
			"Max tax-advantaged accounts before taxable brokerage",
		},
	}
}

func countMandateRows(t *testing.T, h *Household) (currentCount int, revisionCount int) {
	t.Helper()
	err := h.db.View(t.Context(), func(tx household.Reader) error {
		cur, err := storage.Scan(tx, householdMandateCollection)
		if err != nil {
			return err
		}
		revs, err := storage.Scan(tx, "householdmandaterev")
		if err != nil {
			return err
		}
		currentCount = len(cur)
		revisionCount = len(revs)
		return nil
	})
	if err != nil {
		t.Fatalf("countMandateRows: %v", err)
	}
	return currentCount, revisionCount
}

func assertStoreVerified(t *testing.T, h *Household) {
	t.Helper()
	res, err := h.Verify(t.Context())
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if len(res.Issues) != 0 {
		t.Fatalf("Verify reported %d issues: %+v", len(res.Issues), res.Issues)
	}
}

func TestHouseholdMandateCRUDLifecycleAndOptimisticLocking(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	// Empty store checks: reads and archive return ErrNotFound; create with non-empty expectedRevision returns ErrNotFound.
	if _, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetHouseholdMandate(empty) err = %v, want ErrNotFound", err)
	}
	if _, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{AsOf: "2026-05-01"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetHouseholdMandate(asOf empty) err = %v, want ErrNotFound", err)
	}
	if _, err := h.ArchiveHouseholdMandate(ctx, ArchiveHouseholdMandateRequest{
		EffectiveAt:      "2026-05-01",
		ExpectedRevision: "1",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ArchiveHouseholdMandate(empty) err = %v, want ErrNotFound", err)
	}
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          sampleCRUDMandate(),
		EffectiveAt:      "2026-05-01",
		ExpectedRevision: "1",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SaveHouseholdMandate(first create with expectedRevision) err = %v, want ErrNotFound", err)
	}
	if cur, revs := countMandateRows(t, h); cur != 0 || revs != 0 {
		t.Fatalf("failed first create left rows: cur=%d revs=%d", cur, revs)
	}

	// First create (omitted expectedRevision) -> revision 1 with canonicalized AllocationTargets and trimmed FamilyPriorities.
	initial := sampleCRUDMandate()
	initial.FamilyPriorities = []string{
		"  Protect 6 months liquid emergency runway  ",
		"Max tax-advantaged accounts before taxable brokerage",
	}
	rev1, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:       initial,
		EffectiveAt:   "2026-05-01",
		ActorEntityID: "alex",
		SourceDocID:   "ips-2026",
		ProposalID:    "prop-001",
	})
	if err != nil {
		t.Fatalf("SaveHouseholdMandate(create): %v", err)
	}
	if rev1.SchemaVersion != HouseholdMandateSchemaVersion || rev1.Revision != "1" || rev1.Status != EnvelopeStatusActive {
		t.Fatalf("unexpected rev1 envelope header: %+v", rev1)
	}
	if rev1.EffectiveAt != "2026-05-01" || rev1.ActorEntityID != "alex" || rev1.SourceDocID != "ips-2026" || rev1.ProposalID != "prop-001" {
		t.Fatalf("unexpected rev1 metadata: %+v", rev1)
	}
	if rev1.Payload.AllocationTargets[0].AssetClass != "bonds" ||
		rev1.Payload.AllocationTargets[1].AssetClass != "intl_equity" ||
		rev1.Payload.AllocationTargets[2].AssetClass != "us_equity" {
		t.Fatalf("allocationTargets not canonicalized ascending: %+v", rev1.Payload.AllocationTargets)
	}
	if rev1.Payload.FamilyPriorities[0] != "Protect 6 months liquid emergency runway" {
		t.Fatalf("familyPriorities not trimmed: %+v", rev1.Payload.FamilyPriorities)
	}
	if !reflect.DeepEqual(rev1.Payload.TaxPriorityOrder, initial.TaxPriorityOrder) {
		t.Fatalf("taxPriorityOrder order not preserved: got=%v want=%v", rev1.Payload.TaxPriorityOrder, initial.TaxPriorityOrder)
	}

	got1, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{})
	if err != nil || !reflect.DeepEqual(got1, rev1) {
		t.Fatalf("GetHouseholdMandate() = (%+v, %v), want %+v", got1, err, rev1)
	}

	// Replace active without expectedRevision -> ErrAlreadyExists.
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:     sampleCRUDMandate(),
		EffectiveAt: "2026-05-02",
	}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("SaveHouseholdMandate(active, empty expectedRevision) err = %v, want ErrAlreadyExists", err)
	}

	// Replace active with wrong expectedRevision -> ErrRevisionConflict with zero revisions appended.
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          sampleCRUDMandate(),
		EffectiveAt:      "2026-05-02",
		ExpectedRevision: "2",
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("SaveHouseholdMandate(active, stale expectedRevision) err = %v, want ErrRevisionConflict", err)
	}
	if cur, revs := countMandateRows(t, h); cur != 1 || revs != 1 {
		t.Fatalf("conflict write mutated store: cur=%d revs=%d", cur, revs)
	}

	// Guarded idempotent no-op: different input ordering + surrounding whitespace that canonicalize identically.
	noopPayload := sampleCRUDMandate()
	noopPayload.AllocationTargets = []MandateAllocationTarget{
		{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
		{AssetClass: "intl_equity", TargetBps: 2000, BandBps: 300},
		{AssetClass: "bonds", TargetBps: 2000, BandBps: 300},
	}
	noopPayload.FamilyPriorities = []string{
		"Protect 6 months liquid emergency runway",
		"  Max tax-advantaged accounts before taxable brokerage  ",
	}
	noopEnv, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          noopPayload,
		EffectiveAt:      "2026-05-01",
		ExpectedRevision: "1",
		ActorEntityID:    "alex",
		SourceDocID:      "ips-2026",
		ProposalID:       "prop-001",
	})
	if err != nil || !reflect.DeepEqual(noopEnv, rev1) {
		t.Fatalf("guarded no-op = (%+v, %v), want %+v", noopEnv, err, rev1)
	}
	if cur, revs := countMandateRows(t, h); cur != 1 || revs != 1 {
		t.Fatalf("guarded no-op appended rows: cur=%d revs=%d", cur, revs)
	}

	// Changing any single envelope metadata field (EffectiveAt, ActorEntityID, SourceDocID, ProposalID) MUST write a new revision.
	rev2, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          noopPayload,
		EffectiveAt:      "2026-05-10",
		ExpectedRevision: "1",
		ActorEntityID:    "alex",
		SourceDocID:      "ips-2026",
		ProposalID:       "prop-001",
	})
	if err != nil || rev2.Revision != "2" || rev2.EffectiveAt != "2026-05-10" {
		t.Fatalf("EffectiveAt update = (%+v, %v), want rev 2", rev2, err)
	}
	rev3, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          noopPayload,
		EffectiveAt:      "2026-05-10",
		ExpectedRevision: "2",
		ActorEntityID:    "sam",
		SourceDocID:      "ips-2026",
		ProposalID:       "prop-001",
	})
	if err != nil || rev3.Revision != "3" || rev3.ActorEntityID != "sam" {
		t.Fatalf("ActorEntityID update = (%+v, %v), want rev 3", rev3, err)
	}
	rev4, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          noopPayload,
		EffectiveAt:      "2026-05-10",
		ExpectedRevision: "3",
		ActorEntityID:    "sam",
		SourceDocID:      "ips-2026-v2",
		ProposalID:       "prop-001",
	})
	if err != nil || rev4.Revision != "4" || rev4.SourceDocID != "ips-2026-v2" {
		t.Fatalf("SourceDocID update = (%+v, %v), want rev 4", rev4, err)
	}
	rev5, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          noopPayload,
		EffectiveAt:      "2026-05-10",
		ExpectedRevision: "4",
		ActorEntityID:    "sam",
		SourceDocID:      "ips-2026-v2",
		ProposalID:       "prop-002",
	})
	if err != nil || rev5.Revision != "5" || rev5.ProposalID != "prop-002" {
		t.Fatalf("ProposalID update = (%+v, %v), want rev 5", rev5, err)
	}

	// Payload update with empty FamilyPriorities normalizes to non-nil [].
	updatedPayload := sampleCRUDMandate()
	updatedPayload.CashReserveTarget = USDFromCents(4500000)
	updatedPayload.FamilyPriorities = nil
	rev6, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          updatedPayload,
		EffectiveAt:      "2026-05-15",
		ExpectedRevision: "5",
	})
	if err != nil || rev6.Revision != "6" || rev6.Payload.CashReserveTarget.Cents() != 4500000 {
		t.Fatalf("payload update = (%+v, %v), want rev 6", rev6, err)
	}
	if rev6.Payload.FamilyPriorities == nil || len(rev6.Payload.FamilyPriorities) != 0 {
		t.Fatalf("expected non-nil empty FamilyPriorities, got %#v", rev6.Payload.FamilyPriorities)
	}
	assertStoreVerified(t, h)

	// Archive with wrong expectedRevision -> ErrRevisionConflict.
	if _, err := h.ArchiveHouseholdMandate(ctx, ArchiveHouseholdMandateRequest{
		EffectiveAt:      "2026-06-01",
		ExpectedRevision: "5",
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("ArchiveHouseholdMandate(stale) err = %v, want ErrRevisionConflict", err)
	}

	// Archive active rev 6 -> tombstone rev 7, active row deleted, history preserved.
	tomb7, err := h.ArchiveHouseholdMandate(ctx, ArchiveHouseholdMandateRequest{
		EffectiveAt:      "2026-06-01",
		ExpectedRevision: "6",
		ActorEntityID:    "alex",
		SourceDocID:      "archive-memo",
		ProposalID:       "prop-archive",
	})
	if err != nil {
		t.Fatalf("ArchiveHouseholdMandate: %v", err)
	}
	if tomb7.Revision != "7" || tomb7.Status != EnvelopeStatusTombstoned || tomb7.EffectiveAt != "2026-06-01" {
		t.Fatalf("unexpected tombstone envelope: %+v", tomb7)
	}
	if tomb7.Payload.CashReserveTarget.Cents() != 4500000 {
		t.Fatalf("tombstone should carry archived payload, got %+v", tomb7.Payload)
	}
	if cur, revs := countMandateRows(t, h); cur != 0 || revs != 7 {
		t.Fatalf("after archive rows: cur=%d revs=%d, want cur=0 revs=7", cur, revs)
	}
	if _, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetHouseholdMandate(archived) err = %v, want ErrNotFound", err)
	}
	if _, err := h.ArchiveHouseholdMandate(ctx, ArchiveHouseholdMandateRequest{
		EffectiveAt:      "2026-06-02",
		ExpectedRevision: "7",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ArchiveHouseholdMandate(already archived) err = %v, want ErrNotFound", err)
	}
	assertStoreVerified(t, h)

	// AuditLog preserves all 7 revisions under household-mandate.
	auditRes, err := h.AuditLog(ctx, AuditLogRequest{
		TargetRef: &AuditLogTargetRef{
			Domain:   "household-mandate",
			KeyParts: []string{HouseholdMandateDefaultID},
		},
		Limit: 20,
	})
	if err != nil {
		t.Fatalf("AuditLog(household-mandate): %v", err)
	}
	if len(auditRes.Entries) != 7 {
		t.Fatalf("AuditLog entry count = %d, want 7", len(auditRes.Entries))
	}
	if auditRes.Entries[0].Revision != "1" || auditRes.Entries[0].Status != EnvelopeStatusActive {
		t.Fatalf("oldest audit entry = %+v, want rev 1 active", auditRes.Entries[0])
	}
	if auditRes.Entries[6].Revision != "7" || auditRes.Entries[6].Status != EnvelopeStatusTombstoned {
		t.Fatalf("newest audit entry = %+v, want rev 7 tombstoned", auditRes.Entries[6])
	}

	// Re-adopt after archive with mismatched expectedRevision -> ErrRevisionConflict.
	for _, badRev := range []Revision{"1", "6", "8", "99"} {
		if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
			Payload:          sampleCRUDMandate(),
			EffectiveAt:      "2026-07-01",
			ExpectedRevision: badRev,
		}); !errors.Is(err, ErrRevisionConflict) {
			t.Fatalf("re-adopt with expectedRevision %q err = %v, want ErrRevisionConflict", badRev, err)
		}
	}
	if cur, revs := countMandateRows(t, h); cur != 0 || revs != 7 {
		t.Fatalf("failed re-adopt mutated rows: cur=%d revs=%d", cur, revs)
	}

	// Re-adopt after archive with omitted expectedRevision -> writes active rev 8 preserving 1..7.
	rev8, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:     sampleCRUDMandate(),
		EffectiveAt: "2026-07-01",
	})
	if err != nil || rev8.Revision != "8" || rev8.Status != EnvelopeStatusActive {
		t.Fatalf("re-adopt (omitted expectedRevision) = (%+v, %v), want rev 8 active", rev8, err)
	}
	if cur, revs := countMandateRows(t, h); cur != 1 || revs != 8 {
		t.Fatalf("after re-adopt rev 8 rows: cur=%d revs=%d, want cur=1 revs=8", cur, revs)
	}
	assertStoreVerified(t, h)

	// Archive rev 8 -> tombstone rev 9, then re-adopt with explicit expectedRevision == "9" -> active rev 10 (even with identical payload).
	tomb9, err := h.ArchiveHouseholdMandate(ctx, ArchiveHouseholdMandateRequest{
		EffectiveAt:      "2026-08-01",
		ExpectedRevision: "8",
	})
	if err != nil || tomb9.Revision != "9" {
		t.Fatalf("ArchiveHouseholdMandate(rev 8) = (%+v, %v), want rev 9", tomb9, err)
	}
	rev10, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          sampleCRUDMandate(),
		EffectiveAt:      "2026-08-01",
		ExpectedRevision: "9",
	})
	if err != nil || rev10.Revision != "10" || rev10.Status != EnvelopeStatusActive {
		t.Fatalf("re-adopt (expectedRevision=9) = (%+v, %v), want rev 10 active", rev10, err)
	}
	if cur, revs := countMandateRows(t, h); cur != 1 || revs != 10 {
		t.Fatalf("after re-adopt rev 10 rows: cur=%d revs=%d, want cur=1 revs=10", cur, revs)
	}
	got10, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{})
	if err != nil || !reflect.DeepEqual(got10, rev10) {
		t.Fatalf("GetHouseholdMandate after re-adopt = (%+v, %v), want %+v", got10, err, rev10)
	}
	assertStoreVerified(t, h)
}

func TestHouseholdMandateBiTemporalAsOf(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	// Invalid asOf returns ErrInvalidInput at /asOf.
	if _, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{AsOf: "2026-02-30"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid asOf err = %v, want ErrInvalidInput", err)
	} else if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/asOf" {
		t.Fatalf("invalid asOf pointer = (%q, %v), want /asOf", ptr, ok)
	}

	// Rev 1: effective 2026-01-01 ($30k target)
	p1 := sampleCRUDMandate()
	p1.CashReserveTarget = USDFromCents(3000000)
	rev1, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:     p1,
		EffectiveAt: "2026-01-01",
	})
	if err != nil {
		t.Fatalf("save rev1: %v", err)
	}

	// Rev 2: effective 2026-03-01 ($35k target)
	p2 := sampleCRUDMandate()
	p2.CashReserveTarget = USDFromCents(3500000)
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          p2,
		EffectiveAt:      "2026-03-01",
		ExpectedRevision: "1",
	}); err != nil {
		t.Fatalf("save rev2: %v", err)
	}

	// Rev 3: same-day amendment effective 2026-03-01 ($38k target) -> wins tie-breaker over rev 2
	p3 := sampleCRUDMandate()
	p3.CashReserveTarget = USDFromCents(3800000)
	rev3, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          p3,
		EffectiveAt:      "2026-03-01",
		ExpectedRevision: "2",
	})
	if err != nil {
		t.Fatalf("save rev3: %v", err)
	}

	// Rev 4: archived effective 2026-06-01
	if _, err := h.ArchiveHouseholdMandate(ctx, ArchiveHouseholdMandateRequest{
		EffectiveAt:      "2026-06-01",
		ExpectedRevision: "3",
	}); err != nil {
		t.Fatalf("archive rev4: %v", err)
	}

	// Rev 5: re-adopted effective 2026-08-01 ($50k target)
	p5 := sampleCRUDMandate()
	p5.CashReserveTarget = USDFromCents(5000000)
	rev5, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          p5,
		EffectiveAt:      "2026-08-01",
		ExpectedRevision: "4",
	})
	if err != nil {
		t.Fatalf("re-adopt rev5: %v", err)
	}

	// Check every bi-temporal window.
	if _, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{AsOf: "2025-12-31"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("asOf before rev1 err = %v, want ErrNotFound", err)
	}
	for _, date := range []string{"2026-01-01", "2026-02-28"} {
		got, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{AsOf: date})
		if err != nil || got.Revision != "1" || got.Payload.CashReserveTarget.Cents() != rev1.Payload.CashReserveTarget.Cents() {
			t.Fatalf("asOf %s = (%+v, %v), want rev 1", date, got, err)
		}
	}
	for _, date := range []string{"2026-03-01", "2026-05-31"} {
		got, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{AsOf: date})
		if err != nil || got.Revision != "3" || got.Payload.CashReserveTarget.Cents() != rev3.Payload.CashReserveTarget.Cents() {
			t.Fatalf("asOf %s = (%+v, %v), want rev 3 (same-day tie-breaker)", date, got, err)
		}
	}
	for _, date := range []string{"2026-06-01", "2026-07-31"} {
		if _, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{AsOf: date}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("asOf %s (tombstoned window) err = %v, want ErrNotFound", date, err)
		}
	}
	for _, date := range []string{"2026-08-01", "2026-12-31"} {
		got, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{AsOf: date})
		if err != nil || got.Revision != "5" || got.Payload.CashReserveTarget.Cents() != rev5.Payload.CashReserveTarget.Cents() {
			t.Fatalf("asOf %s = (%+v, %v), want rev 5 (re-adopted)", date, got, err)
		}
	}
}

func TestHouseholdMandateTxHelpers(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	// Nil reader fails closed with ErrInvalidInput.
	if _, _, err := readActiveMandateTx(nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("readActiveMandateTx(nil) err = %v, want ErrInvalidInput", err)
	}
	if _, _, err := readMandateAsOfTx(nil, "2026-05-01"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("readMandateAsOfTx(nil) err = %v, want ErrInvalidInput", err)
	}

	// Empty store returns (nil, false, nil) for both helpers.
	if err := h.db.View(ctx, func(tx household.Reader) error {
		env, ok, err := readActiveMandateTx(tx)
		if err != nil || ok || env != nil {
			t.Fatalf("readActiveMandateTx(empty) = (%+v, %v, %v)", env, ok, err)
		}
		env, ok, err = readMandateAsOfTx(tx, "2026-05-01")
		if err != nil || ok || env != nil {
			t.Fatalf("readMandateAsOfTx(empty) = (%+v, %v, %v)", env, ok, err)
		}
		if _, _, err := readMandateAsOfTx(tx, "not-a-date"); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("readMandateAsOfTx(bad date) err = %v, want ErrInvalidInput", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("View(empty): %v", err)
	}

	// Create rev 1 (2026-02-01), archive rev 2 (2026-04-01).
	rev1, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:     sampleCRUDMandate(),
		EffectiveAt: "2026-02-01",
	})
	if err != nil {
		t.Fatalf("save rev1: %v", err)
	}

	if err := h.db.View(ctx, func(tx household.Reader) error {
		env, ok, err := readActiveMandateTx(tx)
		if err != nil || !ok || env == nil || !reflect.DeepEqual(*env, rev1) {
			t.Fatalf("readActiveMandateTx(active) = (%+v, %v, %v), want %+v", env, ok, err, rev1)
		}
		// Mutate returned slice and ensure subsequent read is unaffected.
		env.Payload.AllocationTargets[0].TargetBps = 9999
		env2, ok2, err := readActiveMandateTx(tx)
		if err != nil || !ok2 || env2.Payload.AllocationTargets[0].TargetBps != 2000 {
			t.Fatalf("readActiveMandateTx aliased caller slice: %+v", env2)
		}
		return nil
	}); err != nil {
		t.Fatalf("View(active): %v", err)
	}

	if _, err := h.ArchiveHouseholdMandate(ctx, ArchiveHouseholdMandateRequest{
		EffectiveAt:      "2026-04-01",
		ExpectedRevision: "1",
	}); err != nil {
		t.Fatalf("archive rev2: %v", err)
	}

	if err := h.db.View(ctx, func(tx household.Reader) error {
		env, ok, err := readActiveMandateTx(tx)
		if err != nil || ok || env != nil {
			t.Fatalf("readActiveMandateTx(archived) = (%+v, %v, %v), want (nil, false, nil)", env, ok, err)
		}
		histEnv, ok, err := readMandateAsOfTx(tx, "2026-03-15")
		if err != nil || !ok || histEnv == nil || !reflect.DeepEqual(*histEnv, rev1) {
			t.Fatalf("readMandateAsOfTx(2026-03-15) = (%+v, %v, %v), want %+v", histEnv, ok, err, rev1)
		}
		tombEnv, ok, err := readMandateAsOfTx(tx, "2026-04-01")
		if err != nil || ok || tombEnv != nil {
			t.Fatalf("readMandateAsOfTx(2026-04-01) = (%+v, %v, %v), want (nil, false, nil)", tombEnv, ok, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("View(archived): %v", err)
	}
}

func TestHouseholdMandateFailClosedFutureSchemaVersion(t *testing.T) {
	ctx := t.Context()

	injectFutureRow := func(t *testing.T, h *Household, status storage.EnvelopeStatus, writeCurrent bool) {
		t.Helper()
		payloadRaw, err := json.Marshal(sampleCRUDMandate())
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		envJSON, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: HouseholdMandateSchemaVersion + 1,
			Revision:      "1",
			Status:        status,
			EffectiveAt:   "2026-05-01",
			RecordedAt:    time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC).Format(time.RFC3339Nano),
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
				Collection: householdMandateRevisionCollection,
				Parts:      []string{HouseholdMandateDefaultID, storage.FormatRevisionKey(1)},
			}
			if err := tx.Put(revKey, recBytes); err != nil {
				return err
			}
			if writeCurrent {
				return tx.Put(storage.K(householdMandateCollection, HouseholdMandateDefaultID), recBytes)
			}
			return nil
		}); err != nil {
			t.Fatalf("inject future schemaVersion row: %v", err)
		}
	}

	t.Run("active_future_v2", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()
		injectFutureRow(t, h, storage.EnvelopeStatusActive, true)

		if _, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("GetHouseholdMandate(current v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{AsOf: "2026-06-01"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("GetHouseholdMandate(asOf v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{AsOf: "2026-01-01"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("GetHouseholdMandate(earlier asOf v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
			Payload:          sampleCRUDMandate(),
			EffectiveAt:      "2026-06-01",
			ExpectedRevision: "1",
		}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("SaveHouseholdMandate(v2 active) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.ArchiveHouseholdMandate(ctx, ArchiveHouseholdMandateRequest{
			EffectiveAt:      "2026-06-01",
			ExpectedRevision: "1",
		}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("ArchiveHouseholdMandate(v2 active) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
	})

	t.Run("tombstoned_future_v2", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()
		injectFutureRow(t, h, storage.EnvelopeStatusTombstoned, false)

		if _, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{AsOf: "2026-06-01"}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("GetHouseholdMandate(asOf tombstoned v2) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
			Payload:     sampleCRUDMandate(),
			EffectiveAt: "2026-06-01",
		}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("SaveHouseholdMandate(re-adopt over v2 tombstone) err = %v, want ErrUnsupportedSchemaVersion", err)
		}
	})
}

func TestHouseholdMandateInvalidAndSecretWritesLeaveZeroRows(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	badCases := []struct {
		name    string
		req     SaveHouseholdMandateRequest
		wantPtr string
	}{
		{
			name: "allocation_sum_not_10000",
			req: func() SaveHouseholdMandateRequest {
				p := sampleCRUDMandate()
				p.AllocationTargets[0].TargetBps = 2500
				return SaveHouseholdMandateRequest{Payload: p, EffectiveAt: "2026-05-01"}
			}(),
			wantPtr: "/payload/allocationTargets",
		},
		{
			name: "target_below_floor",
			req: func() SaveHouseholdMandateRequest {
				p := sampleCRUDMandate()
				p.CashReserveTarget = USDFromCents(2000000)
				return SaveHouseholdMandateRequest{Payload: p, EffectiveAt: "2026-05-01"}
			}(),
			wantPtr: "/payload/cashReserveTarget",
		},
		{
			name: "secret_hex_private_key_in_family_priorities",
			req: func() SaveHouseholdMandateRequest {
				p := sampleCRUDMandate()
				p.FamilyPriorities = []string{"Key 0x0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
				return SaveHouseholdMandateRequest{Payload: p, EffectiveAt: "2026-05-01"}
			}(),
			wantPtr: "/payload/familyPriorities/0",
		},
		{
			name: "secret_bip39_mnemonic_in_family_priorities",
			req: func() SaveHouseholdMandateRequest {
				p := sampleCRUDMandate()
				p.FamilyPriorities = []string{"abandon ability able about above absent absorb abstract absurd abuse access accident"}
				return SaveHouseholdMandateRequest{Payload: p, EffectiveAt: "2026-05-01"}
			}(),
			wantPtr: "/payload/familyPriorities/0",
		},
		{
			name: "invalid_effective_at",
			req: SaveHouseholdMandateRequest{
				Payload:     sampleCRUDMandate(),
				EffectiveAt: "2026-02-29",
			},
			wantPtr: "/effectiveAt",
		},
		{
			name: "invalid_expected_revision_zero",
			req: SaveHouseholdMandateRequest{
				Payload:          sampleCRUDMandate(),
				EffectiveAt:      "2026-05-01",
				ExpectedRevision: "0",
			},
			wantPtr: "/expectedRevision",
		},
	}

	for _, tc := range badCases {
		t.Run("empty_"+tc.name, func(t *testing.T) {
			if _, err := h.SaveHouseholdMandate(ctx, tc.req); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			} else if ptr, ok := contractjson.Pointer(err); !ok || ptr != tc.wantPtr {
				t.Fatalf("pointer = (%q, %v), want %q", ptr, ok, tc.wantPtr)
			}
			if cur, revs := countMandateRows(t, h); cur != 0 || revs != 0 {
				t.Fatalf("invalid write left rows: cur=%d revs=%d", cur, revs)
			}
		})
	}

	// Now create valid rev 1, and ensure invalid/secret update with matching expectedRevision leaves rev 1 untouched.
	rev1, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:     sampleCRUDMandate(),
		EffectiveAt: "2026-05-01",
	})
	if err != nil {
		t.Fatalf("SaveHouseholdMandate(valid rev1): %v", err)
	}

	secretUpdate := sampleCRUDMandate()
	secretUpdate.FamilyPriorities = []string{"-----BEGIN " + "PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0\n-----END " + "PRIVATE KEY-----"}
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          secretUpdate,
		EffectiveAt:      "2026-05-02",
		ExpectedRevision: "1",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("secret update err = %v, want ErrInvalidInput", err)
	}
	if cur, revs := countMandateRows(t, h); cur != 1 || revs != 1 {
		t.Fatalf("secret update left partial rows: cur=%d revs=%d", cur, revs)
	}
	got, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{})
	if err != nil || !reflect.DeepEqual(got, rev1) {
		t.Fatalf("rev1 altered after failed secret update: got=%+v want=%+v err=%v", got, rev1, err)
	}
}

func TestHouseholdMandateConcurrentOptimisticLocking(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	type res struct {
		env VersionedEnvelope[HouseholdMandate]
		err error
	}

	// 1. Concurrent first create: 1 wins (rev 1), 1 gets ErrAlreadyExists.
	runRace := func(fn func(idx int) (VersionedEnvelope[HouseholdMandate], error)) []res {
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

	createRes := runRace(func(idx int) (VersionedEnvelope[HouseholdMandate], error) {
		p := sampleCRUDMandate()
		p.CashReserveTarget = USDFromCents(4000000 + int64(idx)*100000)
		return h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
			Payload:     p,
			EffectiveAt: "2026-05-01",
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
	updateRes := runRace(func(idx int) (VersionedEnvelope[HouseholdMandate], error) {
		p := sampleCRUDMandate()
		p.MonthlyInvestTarget = USDFromCents(360000 + int64(idx)*5000)
		return h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
			Payload:          p,
			EffectiveAt:      "2026-05-05",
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
	if _, err := h.ArchiveHouseholdMandate(ctx, ArchiveHouseholdMandateRequest{
		EffectiveAt:      "2026-06-01",
		ExpectedRevision: "2",
	}); err != nil {
		t.Fatalf("archive rev 2: %v", err)
	}
	readoptRes := runRace(func(idx int) (VersionedEnvelope[HouseholdMandate], error) {
		p := sampleCRUDMandate()
		p.CashReserveTarget = USDFromCents(4200000 + int64(idx)*100000)
		return h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
			Payload:          p,
			EffectiveAt:      "2026-07-01",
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

func TestHouseholdMandateZeroCentReplayDelta(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(123457), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveEntry(ctx, Entry{
		ID:        "salary",
		Name:      "Monthly Salary",
		Kind:      Income,
		Frequency: Monthly,
		StartDate: "2026-05-01",
		Amount:    USDFromCents(750003),
	}, ""); err != nil {
		t.Fatalf("SaveEntry(salary): %v", err)
	}
	if _, err := h.SaveEntry(ctx, Entry{
		ID:        "rent",
		Name:      "Rent",
		Kind:      Expense,
		Frequency: Monthly,
		StartDate: "2026-05-05",
		Amount:    USDFromCents(240019),
	}, ""); err != nil {
		t.Fatalf("SaveEntry(rent): %v", err)
	}
	scen, err := h.CreateScenarioDocument(ctx, "baseline", []byte(examples.Plan))
	if err != nil {
		t.Fatalf("CreateScenarioDocument: %v", err)
	}
	if _, err := h.UseBudgetCash(ctx, BudgetCashRequest{
		Scenario: "baseline",
		Action:   LinkBudgetCash,
		Month:    "2026-05",
		Revision: scen.Revision,
	}); err != nil {
		t.Fatalf("UseBudgetCash: %v", err)
	}

	bmBefore, err := h.MonthlyBudget(ctx, "2026-05")
	if err != nil {
		t.Fatalf("MonthlyBudget before: %v", err)
	}
	calBefore, err := h.CashCalendar(ctx, CashCalendarPeriod{
		Month: "2026-05", ThroughMonth: "2026-06", ReserveFloor: USDFromCents(100000),
	})
	if err != nil {
		t.Fatalf("CashCalendar before: %v", err)
	}
	revBefore, err := h.Review(ctx, "baseline", "2026-05-31")
	if err != nil {
		t.Fatalf("Review before: %v", err)
	}
	fcBefore, err := h.Forecast(ctx, "baseline", 12)
	if err != nil {
		t.Fatalf("Forecast before: %v", err)
	}

	// Create, update, archive, and re-adopt HouseholdMandate.
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:     sampleCRUDMandate(),
		EffectiveAt: "2026-05-01",
	}); err != nil {
		t.Fatalf("save rev1: %v", err)
	}
	p2 := sampleCRUDMandate()
	p2.CashReserveTarget = USDFromCents(5000000)
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          p2,
		EffectiveAt:      "2026-05-10",
		ExpectedRevision: "1",
	}); err != nil {
		t.Fatalf("save rev2: %v", err)
	}
	if _, err := h.ArchiveHouseholdMandate(ctx, ArchiveHouseholdMandateRequest{
		EffectiveAt:      "2026-05-20",
		ExpectedRevision: "2",
	}); err != nil {
		t.Fatalf("archive rev3: %v", err)
	}
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload:          sampleCRUDMandate(),
		EffectiveAt:      "2026-05-25",
		ExpectedRevision: "3",
	}); err != nil {
		t.Fatalf("re-adopt rev4: %v", err)
	}

	bmAfter, err := h.MonthlyBudget(ctx, "2026-05")
	if err != nil || !reflect.DeepEqual(bmAfter, bmBefore) {
		t.Fatalf("MonthlyBudget diverged: err=%v", err)
	}
	calAfter, err := h.CashCalendar(ctx, CashCalendarPeriod{
		Month: "2026-05", ThroughMonth: "2026-06", ReserveFloor: USDFromCents(100000),
	})
	if err != nil || !reflect.DeepEqual(calAfter, calBefore) {
		t.Fatalf("CashCalendar diverged: err=%v", err)
	}
	revAfter, err := h.Review(ctx, "baseline", "2026-05-31")
	if err != nil || !reflect.DeepEqual(revAfter, revBefore) {
		t.Fatalf("Review diverged: err=%v", err)
	}
	fcAfter, err := h.Forecast(ctx, "baseline", 12)
	if err != nil || !reflect.DeepEqual(fcAfter, fcBefore) {
		t.Fatalf("Forecast diverged: err=%v", err)
	}
}
