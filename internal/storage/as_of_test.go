package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

type asOfTestPayloadV1 struct {
	Amount string `json:"amount"`
}

type asOfTestPayloadV2 struct {
	Amount     string `json:"amount"`
	BasisCents int64  `json:"basisCents"`
}

func mustUTC(t *testing.T, ts string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		t.Fatalf("parse timestamp %q: %v", ts, err)
	}
	return parsed.UTC()
}

func mustWriteRev(
	t *testing.T,
	st household.Store,
	currentCol, revCol string,
	entityParts []string,
	schemaVersion int,
	rev int64,
	status EnvelopeStatus,
	effectiveAt string,
	recordedAt time.Time,
	payload json.RawMessage,
) {
	t.Helper()
	err := st.Update(t.Context(), func(tx household.Writer) error {
		req := DualWriteRequest{
			CurrentCollection:  currentCol,
			RevisionCollection: revCol,
			EntityParts:        entityParts,
			CurrentValue:       payload,
			SchemaVersion:      schemaVersion,
			Revision:           rev,
			EffectiveAt:        effectiveAt,
			RecordedAt:         recordedAt,
			Payload:            payload,
		}
		if status == EnvelopeStatusTombstoned {
			return TombstoneDual(tx, req)
		}
		return WriteDual(tx, req)
	})
	if err != nil {
		t.Fatalf("write rev %d for %v: %v", rev, entityParts, err)
	}
}

func TestAsOfQueryValidation(t *testing.T) {
	zeroTime := time.Time{}
	year10000 := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)

	invalidQueries := []struct {
		name  string
		query AsOfQuery
	}{
		{"empty_effective_date", AsOfQuery{EffectiveDate: ""}},
		{"short_month", AsOfQuery{EffectiveDate: "2026-6-1"}},
		{"slash_format", AsOfQuery{EffectiveDate: "2026/01/01"}},
		{"feb_30", AsOfQuery{EffectiveDate: "2026-02-30"}},
		{"non_leap_feb_29", AsOfQuery{EffectiveDate: "2025-02-29"}},
		{"year_zero", AsOfQuery{EffectiveDate: "0000-01-01"}},
		{"zero_recorded_cutoff", AsOfQuery{EffectiveDate: "2026-01-01", RecordedCutoff: &zeroTime}},
		{"out_of_range_cutoff", AsOfQuery{EffectiveDate: "2026-01-01", RecordedCutoff: &year10000}},
	}

	st := memory.New()
	defer st.Close()

	for _, tc := range invalidQueries {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ValidateAsOfQuery(tc.query); !errors.Is(err, contractjson.ErrInvalidInput) {
				t.Fatalf("ValidateAsOfQuery(%+v) err = %v, want ErrInvalidInput", tc.query, err)
			}
			err := st.View(t.Context(), func(r household.Reader) error {
				if _, err := ReadAsOf[asOfTestPayloadV1](r, "v1/test_rev", []string{"e1"}, tc.query, 1, nil); !errors.Is(err, contractjson.ErrInvalidInput) {
					t.Fatalf("ReadAsOf(%+v) err = %v, want ErrInvalidInput", tc.query, err)
				}
				if _, err := ScanAsOf[asOfTestPayloadV1](r, "v1/test_rev", nil, tc.query, 1, nil); !errors.Is(err, contractjson.ErrInvalidInput) {
					t.Fatalf("ScanAsOf(%+v) err = %v, want ErrInvalidInput", tc.query, err)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("View: %v", err)
			}
		})
	}

	// Non-UTC RecordedCutoff is normalized to UTC.
	loc := time.FixedZone("UTC+2", 2*3600)
	nonUTC := time.Date(2026, 1, 1, 2, 0, 0, 0, loc)
	cutoff, err := ValidateAsOfQuery(AsOfQuery{EffectiveDate: "2026-01-01", RecordedCutoff: &nonUTC})
	if err != nil {
		t.Fatalf("ValidateAsOfQuery non-UTC: %v", err)
	}
	wantUTC := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if cutoff == nil || !cutoff.Equal(wantUTC) || cutoff.Location() != time.UTC {
		t.Fatalf("normalized cutoff = %v, want %v UTC", cutoff, wantUTC)
	}

	// Invalid reader/collection/entity/targetVersion inputs fail with ErrInvalidInput.
	validQ := AsOfQuery{EffectiveDate: "2026-01-01"}
	if _, err := ReadAsOf[asOfTestPayloadV1](nil, "v1/test_rev", []string{"e1"}, validQ, 1, nil); !errors.Is(err, contractjson.ErrInvalidInput) {
		t.Fatalf("nil reader ReadAsOf err = %v, want ErrInvalidInput", err)
	}
	if _, err := ScanAsOf[asOfTestPayloadV1](nil, "v1/test_rev", nil, validQ, 1, nil); !errors.Is(err, contractjson.ErrInvalidInput) {
		t.Fatalf("nil reader ScanAsOf err = %v, want ErrInvalidInput", err)
	}
	_ = st.View(t.Context(), func(r household.Reader) error {
		if _, err := ReadAsOf[asOfTestPayloadV1](r, "", []string{"e1"}, validQ, 1, nil); !errors.Is(err, contractjson.ErrInvalidInput) {
			t.Fatalf("empty revCollection ReadAsOf err = %v, want ErrInvalidInput", err)
		}
		if _, err := ReadAsOf[asOfTestPayloadV1](r, "v1/test_rev", nil, validQ, 1, nil); !errors.Is(err, contractjson.ErrInvalidInput) {
			t.Fatalf("empty entityParts ReadAsOf err = %v, want ErrInvalidInput", err)
		}
		if _, err := ReadAsOf[asOfTestPayloadV1](r, "v1/test_rev", []string{"e1"}, validQ, 0, nil); !errors.Is(err, contractjson.ErrInvalidInput) {
			t.Fatalf("targetVersion=0 ReadAsOf err = %v, want ErrInvalidInput", err)
		}
		if _, err := ScanAsOf[asOfTestPayloadV1](r, "", nil, validQ, 1, nil); !errors.Is(err, contractjson.ErrInvalidInput) {
			t.Fatalf("empty revCollection ScanAsOf err = %v, want ErrInvalidInput", err)
		}
		if _, err := ScanAsOf[asOfTestPayloadV1](r, "v1/test_rev", nil, validQ, 0, nil); !errors.Is(err, contractjson.ErrInvalidInput) {
			t.Fatalf("targetVersion=0 ScanAsOf err = %v, want ErrInvalidInput", err)
		}
		return nil
	})
}

func TestBiTemporalWinnerSelectionAndTombstoneT4(t *testing.T) {
	ctx := t.Context()
	st := memory.New()
	defer st.Close()

	// T-4: Generic dual-write entity e1:
	// Rev 1 active (effectiveAt 2025-01-01, $1,000.00)
	// Rev 2 tombstoned (effectiveAt 2026-01-01, recordedAt 2026-01-02T00:00:00Z)
	mustWriteRev(t, st, "v1/custom_cur", "v1/custom_rev", []string{"e1"}, 1, 1, EnvelopeStatusActive,
		"2025-01-01", mustUTC(t, "2025-01-01T09:00:00Z"), json.RawMessage(`{"amount":"1000.00"}`))
	mustWriteRev(t, st, "v1/custom_cur", "v1/custom_rev", []string{"e1"}, 1, 2, EnvelopeStatusTombstoned,
		"2026-01-01", mustUTC(t, "2026-01-02T00:00:00Z"), nil)

	// Confirm e1 was deleted from *_current while history remains in *_revision.
	if err := st.View(ctx, func(r household.Reader) error {
		if _, err := r.Get(household.Key{Collection: "v1/custom_cur", Parts: []string{"e1"}}); !errors.Is(err, household.ErrNotFound) {
			t.Fatalf("expected e1 absent from *_current after tombstone, got err=%v", err)
		}

		// Before Rev 1 effectiveAt -> ErrNotFound.
		if _, err := ReadAsOf[asOfTestPayloadV1](r, "v1/custom_rev", []string{"e1"}, AsOfQuery{EffectiveDate: "2024-12-31"}, 1, nil); !errors.Is(err, household.ErrNotFound) {
			t.Fatalf("before creation ReadAsOf err = %v, want ErrNotFound", err)
		}

		// T-4(a): ("2025-12-31", nil) -> Active Rev 1 ($1,000.00).
		envA, err := ReadAsOf[asOfTestPayloadV1](r, "v1/custom_rev", []string{"e1"}, AsOfQuery{EffectiveDate: "2025-12-31"}, 1, nil)
		if err != nil {
			t.Fatalf("T-4(a) ReadAsOf: %v", err)
		}
		if envA.Revision != "1" || envA.Status != EnvelopeStatusActive || envA.Payload.Amount != "1000.00" {
			t.Fatalf("T-4(a) got %+v, want rev 1 active 1000.00", envA)
		}
		scanA, err := ScanAsOf[asOfTestPayloadV1](r, "v1/custom_rev", nil, AsOfQuery{EffectiveDate: "2025-12-31"}, 1, nil)
		if err != nil || len(scanA) != 1 || scanA[0].Envelope.Payload.Amount != "1000.00" {
			t.Fatalf("T-4(a) ScanAsOf = (%+v, %v)", scanA, err)
		}

		// T-4(b): ("2026-01-01", nil) -> ErrNotFound / absent from scan.
		if _, err := ReadAsOf[asOfTestPayloadV1](r, "v1/custom_rev", []string{"e1"}, AsOfQuery{EffectiveDate: "2026-01-01"}, 1, nil); !errors.Is(err, household.ErrNotFound) {
			t.Fatalf("T-4(b) ReadAsOf err = %v, want ErrNotFound", err)
		}
		scanB, err := ScanAsOf[asOfTestPayloadV1](r, "v1/custom_rev", nil, AsOfQuery{EffectiveDate: "2026-01-01"}, 1, nil)
		if err != nil || len(scanB) != 0 {
			t.Fatalf("T-4(b) ScanAsOf = (%+v, %v), want empty", scanB, err)
		}

		// T-4(b) with recordedCutoff BEFORE tombstone recordedAt -> still sees Active Rev 1.
		beforeDelete := mustUTC(t, "2026-01-01T23:59:59Z")
		envBeforeCutoff, err := ReadAsOf[asOfTestPayloadV1](r, "v1/custom_rev", []string{"e1"}, AsOfQuery{
			EffectiveDate:  "2026-01-01",
			RecordedCutoff: &beforeDelete,
		}, 1, nil)
		if err != nil || envBeforeCutoff.Revision != "1" || envBeforeCutoff.Status != EnvelopeStatusActive {
			t.Fatalf("before delete recordedCutoff got (%+v, %v), want rev 1 active", envBeforeCutoff, err)
		}

		// T-4(c): ("2026-01-01", nil, IncludeTombstoned: true) -> Rev 2 tombstoned.
		envC, err := ReadAsOf[asOfTestPayloadV1](r, "v1/custom_rev", []string{"e1"}, AsOfQuery{
			EffectiveDate:     "2026-01-01",
			IncludeTombstoned: true,
		}, 1, nil)
		if err != nil {
			t.Fatalf("T-4(c) ReadAsOf: %v", err)
		}
		if envC.Revision != "2" || envC.Status != EnvelopeStatusTombstoned || envC.Payload != (asOfTestPayloadV1{}) {
			t.Fatalf("T-4(c) got %+v, want rev 2 tombstoned zero payload", envC)
		}
		scanC, err := ScanAsOf[asOfTestPayloadV1](r, "v1/custom_rev", nil, AsOfQuery{
			EffectiveDate:     "2026-01-01",
			IncludeTombstoned: true,
		}, 1, nil)
		if err != nil || len(scanC) != 1 || scanC[0].Envelope.Revision != "2" || scanC[0].Envelope.Status != EnvelopeStatusTombstoned {
			t.Fatalf("T-4(c) ScanAsOf = (%+v, %v)", scanC, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAsOfUpcasterAndFutureVersionFailClosedT5(t *testing.T) {
	ctx := t.Context()
	st := memory.New()
	defer st.Close()

	// T-5: Frozen v1 envelope ("123.45") + adjacent v3 envelope on another entity,
	// plus a multi-revision entity with v1 Rev 1 and v3 Rev 2.
	mustWriteRev(t, st, "v1/upcast_cur", "v1/upcast_rev", []string{"good-v1"}, 1, 1, EnvelopeStatusActive,
		"2025-05-01", mustUTC(t, "2025-05-01T10:00:00Z"), json.RawMessage(`{"amount":"123.45"}`))
	mustWriteRev(t, st, "v1/upcast_cur", "v1/upcast_rev", []string{"future-v3"}, 3, 1, EnvelopeStatusActive,
		"2025-05-01", mustUTC(t, "2025-05-01T10:00:00Z"), json.RawMessage(`{"amount":"999.99"}`))
	mustWriteRev(t, st, "v1/upcast_cur", "v1/upcast_rev", []string{"mixed-v1-v3"}, 1, 1, EnvelopeStatusActive,
		"2025-01-01", mustUTC(t, "2025-01-01T10:00:00Z"), json.RawMessage(`{"amount":"100.00"}`))
	mustWriteRev(t, st, "v1/upcast_cur", "v1/upcast_rev", []string{"mixed-v1-v3"}, 3, 2, EnvelopeStatusActive,
		"2026-06-01", mustUTC(t, "2026-06-01T10:00:00Z"), json.RawMessage(`{"amount":"250.00"}`))

	upcasters := map[int]UpcasterFunc{
		1: func(raw json.RawMessage) (json.RawMessage, error) {
			var v1 asOfTestPayloadV1
			if err := json.Unmarshal(raw, &v1); err != nil {
				return nil, err
			}
			// Pure deterministic derivation: "123.45" -> 12345 cents.
			v2 := asOfTestPayloadV2{Amount: v1.Amount, BasisCents: 12345}
			return json.Marshal(v2)
		},
	}

	var storedBefore []byte
	if err := st.View(ctx, func(r household.Reader) error {
		var err error
		storedBefore, err = r.Get(household.Key{
			Collection: "v1/upcast_rev",
			Parts:      []string{"good-v1", FormatRevisionKey(1)},
		})
		if err != nil {
			return err
		}

		// Read good-v1 twice with targetVersion=2 -> byte-identical deterministic v2 output.
		q := AsOfQuery{EffectiveDate: "2025-06-01"}
		env1, err := ReadAsOf[asOfTestPayloadV2](r, "v1/upcast_rev", []string{"good-v1"}, q, 2, upcasters)
		if err != nil {
			t.Fatalf("first ReadAsOf v1->v2: %v", err)
		}
		env2, err := ReadAsOf[asOfTestPayloadV2](r, "v1/upcast_rev", []string{"good-v1"}, q, 2, upcasters)
		if err != nil {
			t.Fatalf("second ReadAsOf v1->v2: %v", err)
		}
		if env1.SchemaVersion != 2 || env1.Payload.Amount != "123.45" || env1.Payload.BasisCents != 12345 {
			t.Fatalf("unexpected upcast result: %+v", env1)
		}
		b1, _ := json.Marshal(env1)
		b2, _ := json.Marshal(env2)
		if !bytes.Equal(b1, b2) {
			t.Fatalf("non-deterministic upcast output:\n1=%s\n2=%s", b1, b2)
		}

		// Stored bytes remain untouched at schemaVersion: 1.
		storedAfter, err := r.Get(household.Key{
			Collection: "v1/upcast_rev",
			Parts:      []string{"good-v1", FormatRevisionKey(1)},
		})
		if err != nil {
			return err
		}
		if !bytes.Equal(storedBefore, storedAfter) {
			t.Fatalf("ReadAsOf mutated stored bytes:\nbefore=%s\nafter=%s", storedBefore, storedAfter)
		}

		// Missing upcaster fails closed with ErrUnsupportedSchemaVersion.
		if _, err := ReadAsOf[asOfTestPayloadV2](r, "v1/upcast_rev", []string{"good-v1"}, q, 2, nil); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("missing upcaster err = %v, want ErrUnsupportedSchemaVersion", err)
		}

		// Direct v3 entity fails closed with ErrUnsupportedSchemaVersion.
		if _, err := ReadAsOf[asOfTestPayloadV2](r, "v1/upcast_rev", []string{"future-v3"}, q, 2, upcasters); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("v3 ReadAsOf err = %v, want ErrUnsupportedSchemaVersion", err)
		}

		// Multi-revision entity with v1 Rev 1 + v3 Rev 2 fails closed on BOTH later and earlier queries
		// (never silently falling back to stale v1 Rev 1).
		for _, date := range []string{"2026-06-15", "2025-06-01"} {
			if _, err := ReadAsOf[asOfTestPayloadV2](r, "v1/upcast_rev", []string{"mixed-v1-v3"}, AsOfQuery{EffectiveDate: date}, 2, upcasters); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("mixed v1/v3 ReadAsOf(%s) err = %v, want ErrUnsupportedSchemaVersion", date, err)
			}
		}

		// ScanAsOf covering a prefix with a v3 revision fails closed with ErrUnsupportedSchemaVersion.
		if _, err := ScanAsOf[asOfTestPayloadV2](r, "v1/upcast_rev", nil, q, 2, upcasters); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("ScanAsOf with v3 row err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBiTemporalCompositeKeysAndPagination(t *testing.T) {
	ctx := t.Context()
	st := memory.New()
	defer st.Close()

	// Write > 150 revision rows across composite keys (kind, id) to exercise pagination (Limit: 128).
	for i := 1; i <= 140; i++ {
		id := fmt.Sprintf("rec-%03d", i)
		mustWriteRev(t, st, "v1/comp_cur", "v1/comp_rev", []string{"rate", id}, 1, 1, EnvelopeStatusActive,
			"2025-01-01", mustUTC(t, "2025-01-01T00:00:00Z"), json.RawMessage(fmt.Sprintf(`{"amount":"%d.00"}`, i)))
	}
	// Add a second revision for rec-001 and a different kind ("settings").
	mustWriteRev(t, st, "v1/comp_cur", "v1/comp_rev", []string{"rate", "rec-001"}, 1, 2, EnvelopeStatusActive,
		"2026-01-01", mustUTC(t, "2026-01-01T00:00:00Z"), json.RawMessage(`{"amount":"999.00"}`))
	mustWriteRev(t, st, "v1/comp_cur", "v1/comp_rev", []string{"settings", "reporting"}, 1, 1, EnvelopeStatusActive,
		"2025-06-01", mustUTC(t, "2025-06-01T00:00:00Z"), json.RawMessage(`{"amount":"0.00"}`))

	if err := st.View(ctx, func(r household.Reader) error {
		rateRows, err := ScanAsOf[asOfTestPayloadV1](r, "v1/comp_rev", []string{"rate"}, AsOfQuery{EffectiveDate: "2026-01-01"}, 1, nil)
		if err != nil {
			t.Fatalf("ScanAsOf(rate): %v", err)
		}
		if len(rateRows) != 140 {
			t.Fatalf("ScanAsOf(rate) count = %d, want 140", len(rateRows))
		}
		if !reflect.DeepEqual(rateRows[0].EntityParts, []string{"rate", "rec-001"}) || rateRows[0].Envelope.Payload.Amount != "999.00" {
			t.Fatalf("first rate row = %+v, want rec-001 rev 2 amount 999.00", rateRows[0])
		}
		if !reflect.DeepEqual(rateRows[139].EntityParts, []string{"rate", "rec-140"}) || rateRows[139].Envelope.Payload.Amount != "140.00" {
			t.Fatalf("last rate row = %+v, want rec-140 amount 140.00", rateRows[139])
		}

		// Earlier date sees rec-001 rev 1 ("1.00") and excludes settings ("2025-06-01").
		all2025, err := ScanAsOf[asOfTestPayloadV1](r, "v1/comp_rev", nil, AsOfQuery{EffectiveDate: "2025-05-31"}, 1, nil)
		if err != nil {
			t.Fatalf("ScanAsOf(all, 2025-05-31): %v", err)
		}
		if len(all2025) != 140 || all2025[0].Envelope.Payload.Amount != "1.00" {
			t.Fatalf("ScanAsOf(all, 2025-05-31) count=%d first=%+v", len(all2025), all2025[0])
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
