package planning_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

type planningEnvelopePayloadV1 struct {
	Amount string `json:"amount"`
}

type planningEnvelopePayloadV2 struct {
	Amount     string `json:"amount"`
	BasisCents int64  `json:"basisCents"`
}

type planningEnvelopePayloadV3 struct {
	Amount     string `json:"amount"`
	BasisCents int64  `json:"basisCents"`
	Currency   string `json:"currency"`
}

func TestVersionedEnvelopeWireParityBetweenPlanningAndStorage(t *testing.T) {
	cases := []struct {
		name  string
		rev   int64
		actor string
		doc   string
		prop  string
	}{
		{
			name:  "full provenance",
			rev:   1,
			actor: "entity-trust-1",
			doc:   "doc-2026-001",
			prop:  "proposal-9",
		},
		{
			name: "minimal max int64 revision",
			rev:  math.MaxInt64,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pEnv := planning.VersionedEnvelope[planningEnvelopePayloadV1]{
				SchemaVersion: 1,
				Revision:      planning.RevisionFromInt64(tc.rev),
				Status:        planning.EnvelopeStatusActive,
				EffectiveAt:   "2026-06-15",
				RecordedAt:    "2026-06-15T12:00:00Z",
				ActorEntityID: tc.actor,
				SourceDocID:   tc.doc,
				ProposalID:    tc.prop,
				Payload:       planningEnvelopePayloadV1{Amount: "123.45"},
			}
			sEnv := storage.VersionedEnvelope[planningEnvelopePayloadV1]{
				SchemaVersion: 1,
				Revision:      strconv.FormatInt(tc.rev, 10),
				Status:        storage.EnvelopeStatusActive,
				EffectiveAt:   "2026-06-15",
				RecordedAt:    "2026-06-15T12:00:00Z",
				ActorEntityID: tc.actor,
				SourceDocID:   tc.doc,
				ProposalID:    tc.prop,
				Payload:       planningEnvelopePayloadV1{Amount: "123.45"},
			}

			pEnc, err := planning.EncodeEnvelope(pEnv)
			if err != nil {
				t.Fatalf("planning.EncodeEnvelope failed: %v", err)
			}
			pMarshal, err := json.Marshal(pEnv)
			if err != nil {
				t.Fatalf("json.Marshal(pEnv) failed: %v", err)
			}
			sEnc, err := storage.EncodeEnvelope(sEnv)
			if err != nil {
				t.Fatalf("storage.EncodeEnvelope failed: %v", err)
			}
			sMarshal, err := json.Marshal(sEnv)
			if err != nil {
				t.Fatalf("json.Marshal(sEnv) failed: %v", err)
			}

			if !bytes.Equal(pEnc, sEnc) || !bytes.Equal(pMarshal, sMarshal) || !bytes.Equal(pEnc, pMarshal) {
				t.Fatalf("wire JSON mismatch:\nplanning.EncodeEnvelope: %s\njson.Marshal(planning):  %s\nstorage.EncodeEnvelope:  %s\njson.Marshal(storage):   %s",
					pEnc, pMarshal, sEnc, sMarshal)
			}

			// Cross-package round-trip: storage -> planning and planning -> storage.
			gotP, err := planning.DecodeVersioned[planningEnvelopePayloadV1](sEnc, 1, nil)
			if err != nil {
				t.Fatalf("planning.DecodeVersioned(storage bytes) failed: %v", err)
			}
			if gotP != pEnv {
				t.Fatalf("planning decode mismatch: got %+v, want %+v", gotP, pEnv)
			}
			gotS, err := storage.DecodeVersioned[planningEnvelopePayloadV1](pEnc, 1, nil)
			if err != nil {
				t.Fatalf("storage.DecodeVersioned(planning bytes) failed: %v", err)
			}
			if gotS != sEnv {
				t.Fatalf("storage decode mismatch: got %+v, want %+v", gotS, sEnv)
			}
		})
	}

	// Verify EnvelopeMetadata omits empty fields cleanly.
	metaBytes, err := json.Marshal(planning.EnvelopeMetadata{EffectiveAt: "2026-06-15", ActorEntityID: "person-1"})
	if err != nil {
		t.Fatalf("json.Marshal(EnvelopeMetadata) failed: %v", err)
	}
	wantMeta := `{"effectiveAt":"2026-06-15","actorEntityId":"person-1"}`
	if string(metaBytes) != wantMeta {
		t.Fatalf("EnvelopeMetadata JSON = %s, want %s", metaBytes, wantMeta)
	}
}

func TestVersionedEnvelopePublicRejectsInvalidUTF8AndMalformedOffsets(t *testing.T) {
	// Public EncodeEnvelope must never emit bytes that DecodeVersioned rejects.
	badPayloads := []struct {
		name    string
		status  planning.EnvelopeStatus
		payload json.RawMessage
	}{
		{
			name:    "active raw string with 0xff",
			status:  planning.EnvelopeStatusActive,
			payload: json.RawMessage{'"', 0xff, '"'},
		},
		{
			name:    "active raw object with 0xff",
			status:  planning.EnvelopeStatusActive,
			payload: json.RawMessage(`{"amount":"` + string([]byte{0xff}) + `"}`),
		},
		{
			name:    "tombstoned raw string with 0xff",
			status:  planning.EnvelopeStatusTombstoned,
			payload: json.RawMessage{'"', 0xff, '"'},
		},
	}
	for _, tc := range badPayloads {
		t.Run(tc.name, func(t *testing.T) {
			env := planning.VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1,
				Revision:      planning.RevisionFromInt64(1),
				Status:        tc.status,
				EffectiveAt:   "2026-01-01",
				RecordedAt:    "2026-01-01T12:00:00Z",
				Payload:       tc.payload,
			}
			encoded, err := planning.EncodeEnvelope(env)
			if err == nil {
				t.Fatalf("planning.EncodeEnvelope(%s) unexpectedly succeeded with %x", tc.name, encoded)
			}
		})
	}

	// Public EncodeEnvelope and DecodeVersioned must reject malformed RFC3339 offsets.
	malformedTimestamps := []string{
		"2026-01-01T12:00:00+24:60",
		"2026-01-01T12:00:00+24:00",
		"2026-01-01T12:00:00-24:00",
		"2026-01-01T12:00:00+00:60",
		"2026-01-01T12:00:00-05:60",
		"2026-01-01T12:00:00+0500",
		"2026-01-01T12:00:00,5Z",
		"2026-01-01t12:00:00Z",
		"2026-01-01T12:00:00z",
		"0001-01-01T00:00:00+01:00",
	}
	for _, ts := range malformedTimestamps {
		t.Run("malformed_offset_"+ts, func(t *testing.T) {
			env := planning.VersionedEnvelope[planningEnvelopePayloadV1]{
				SchemaVersion: 1,
				Revision:      planning.RevisionFromInt64(1),
				Status:        planning.EnvelopeStatusActive,
				EffectiveAt:   "2026-01-01",
				RecordedAt:    ts,
				Payload:       planningEnvelopePayloadV1{Amount: "10.00"},
			}
			if _, err := planning.EncodeEnvelope(env); err == nil {
				t.Fatalf("planning.EncodeEnvelope accepted malformed recordedAt %q", ts)
			}
			raw := []byte(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-01-01","recordedAt":"` + ts + `","payload":{"amount":"10.00"}}`)
			if _, err := planning.DecodeVersioned[planningEnvelopePayloadV1](raw, 1, nil); err == nil {
				t.Fatalf("planning.DecodeVersioned accepted malformed recordedAt %q", ts)
			}
		})
	}

	// Valid boundary offsets must round-trip cleanly through public EncodeEnvelope -> DecodeVersioned.
	for _, ts := range []string{
		"2026-01-01T12:00:00Z",
		"2026-01-01T12:00:00.123456789+23:59",
		"2026-01-01T12:00:00-23:59",
		"2026-01-01T12:00:00-00:00",
	} {
		env := planning.VersionedEnvelope[planningEnvelopePayloadV1]{
			SchemaVersion: 1,
			Revision:      planning.RevisionFromInt64(1),
			Status:        planning.EnvelopeStatusActive,
			EffectiveAt:   "2026-01-01",
			RecordedAt:    ts,
			Payload:       planningEnvelopePayloadV1{Amount: "10.00"},
		}
		encoded, err := planning.EncodeEnvelope(env)
		if err != nil {
			t.Fatalf("planning.EncodeEnvelope(%q) failed: %v", ts, err)
		}
		decoded, err := planning.DecodeVersioned[planningEnvelopePayloadV1](encoded, 1, nil)
		if err != nil {
			t.Fatalf("planning.DecodeVersioned(%q) failed: %v", ts, err)
		}
		if decoded != env {
			t.Fatalf("round-trip mismatch for %q: got %+v, want %+v", ts, decoded, env)
		}
	}
}

func TestDecodeVersionedPlanningUpcasterAndFailClosed(t *testing.T) {
	// Worked Case T-5 through public planning.DecodeVersioned.
	frozenV1 := []byte(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-01-15","recordedAt":"2026-01-15T12:00:00Z","payload":{"amount":"123.45"}}`)
	orig := append([]byte(nil), frozenV1...)

	upcastV1ToV2 := func(raw json.RawMessage) (json.RawMessage, error) {
		var p planningEnvelopePayloadV1
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		for i := range raw {
			raw[i] = 'Z'
		}
		dollars, cents, ok := strings.Cut(p.Amount, ".")
		if !ok {
			return nil, errors.New("expected decimal amount")
		}
		d, err := strconv.ParseInt(dollars, 10, 64)
		if err != nil {
			return nil, err
		}
		c, err := strconv.ParseInt(cents, 10, 64)
		if err != nil {
			return nil, err
		}
		return json.Marshal(planningEnvelopePayloadV2{
			Amount:     p.Amount,
			BasisCents: d*100 + c,
		})
	}
	upcastV2ToV3 := func(raw json.RawMessage) (json.RawMessage, error) {
		var p planningEnvelopePayloadV2
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return json.Marshal(planningEnvelopePayloadV3{
			Amount:     p.Amount,
			BasisCents: p.BasisCents,
			Currency:   "USD",
		})
	}

	got1, err := planning.DecodeVersioned[planningEnvelopePayloadV2](frozenV1, 2, map[int]planning.UpcasterFunc{1: upcastV1ToV2})
	if err != nil {
		t.Fatalf("planning.DecodeVersioned v1->v2 first call failed: %v", err)
	}
	got2, err := planning.DecodeVersioned[planningEnvelopePayloadV2](frozenV1, 2, map[int]planning.UpcasterFunc{1: upcastV1ToV2})
	if err != nil {
		t.Fatalf("planning.DecodeVersioned v1->v2 second call failed: %v", err)
	}
	if !bytes.Equal(frozenV1, orig) {
		t.Fatalf("caller buffer mutated: got %s, want %s", frozenV1, orig)
	}
	if got1 != got2 || got1.SchemaVersion != 2 || got1.Revision != planning.Revision("1") || got1.Payload.BasisCents != 12345 {
		t.Fatalf("unexpected upcast result: got1=%+v got2=%+v", got1, got2)
	}

	// Chained v1 -> v2 -> v3.
	got3, err := planning.DecodeVersioned[planningEnvelopePayloadV3](frozenV1, 3, map[int]planning.UpcasterFunc{
		1: upcastV1ToV2,
		2: upcastV2ToV3,
	})
	if err != nil {
		t.Fatalf("chained planning.DecodeVersioned v1->v3 failed: %v", err)
	}
	if got3.SchemaVersion != 3 || got3.Payload.BasisCents != 12345 || got3.Payload.Currency != "USD" {
		t.Fatalf("unexpected chained v3 result: %+v", got3)
	}

	// Sentinel identity across planning and internal/storage for future v3 and missing steps.
	futureV3 := []byte(`{"schemaVersion":3,"revision":"2","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T00:00:00Z","payload":{"amount":"123.45","basisCents":12345,"currency":"USD"}}`)
	_, err = planning.DecodeVersioned[planningEnvelopePayloadV2](futureV3, 2, map[int]planning.UpcasterFunc{1: upcastV1ToV2})
	if !errors.Is(err, planning.ErrUnsupportedSchemaVersion) || !errors.Is(err, storage.ErrUnsupportedSchemaVersion) {
		t.Fatalf("future v3 error = %v, want planning & storage ErrUnsupportedSchemaVersion", err)
	}

	// Explicit nil upcaster entry must still fail closed with ErrUnsupportedSchemaVersion.
	_, err = planning.DecodeVersioned[planningEnvelopePayloadV3](frozenV1, 3, map[int]planning.UpcasterFunc{
		1: upcastV1ToV2,
		2: nil,
	})
	if !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("nil v2->v3 upcaster error = %v, want planning.ErrUnsupportedSchemaVersion", err)
	}
}

func TestTombstoneDualAndPlanningDecodeIntegration(t *testing.T) {
	// Worked Case T-4 integration: WriteDual rev 1 ($1,000.00) + TombstoneDual rev 2,
	// decoded via public planning.DecodeVersioned with planning.USD exact cents.
	type balancePayload struct {
		Value planning.USD `json:"value"`
	}

	ctx := context.Background()
	store := memory.New()
	const (
		curCol = "v1/test_balance"
		revCol = "v1/test_balance_rev"
	)

	payload1, err := json.Marshal(balancePayload{Value: planning.USDFromCents(100000)})
	if err != nil {
		t.Fatalf("marshal payload1 failed: %v", err)
	}
	err = store.Update(ctx, func(tx household.Writer) error {
		if err := storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  curCol,
			RevisionCollection: revCol,
			EntityParts:        []string{"e1"},
			CurrentValue:       payload1,
			SchemaVersion:      1,
			Revision:           1,
			EffectiveAt:        "2025-01-01",
			RecordedAt:         time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
			Payload:            payload1,
		}); err != nil {
			return err
		}
		return storage.TombstoneDual(tx, storage.DualWriteRequest{
			CurrentCollection:  curCol,
			RevisionCollection: revCol,
			EntityParts:        []string{"e1"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-01-01",
			RecordedAt:         time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		})
	})
	if err != nil {
		t.Fatalf("dual write + tombstone failed: %v", err)
	}

	err = store.View(ctx, func(r household.Reader) error {
		if _, err := r.Get(household.Key{Collection: curCol, Parts: []string{"e1"}}); !errors.Is(err, household.ErrNotFound) {
			t.Fatalf("expected e1 deleted from current collection, got err=%v", err)
		}
		rows, err := r.Scan(revCol, household.ScanOptions{Prefix: []string{"e1"}})
		if err != nil {
			return err
		}
		if len(rows) != 2 {
			t.Fatalf("expected 2 revisions preserved, got %d", len(rows))
		}
		var rec1, rec2 storage.RevisionRecord
		if err := json.Unmarshal(rows[0].Value, &rec1); err != nil {
			return err
		}
		if err := json.Unmarshal(rows[1].Value, &rec2); err != nil {
			return err
		}
		env1, err := planning.DecodeVersioned[balancePayload]([]byte(rec1.Envelope), 1, nil)
		if err != nil {
			return err
		}
		env2, err := planning.DecodeVersioned[balancePayload]([]byte(rec2.Envelope), 1, nil)
		if err != nil {
			return err
		}
		if env1.Revision != planning.Revision("1") || env1.Status != planning.EnvelopeStatusActive || env1.Payload.Value.Cents() != 100000 {
			t.Fatalf("unexpected rev 1 planning envelope: %+v", env1)
		}
		if env2.Revision != planning.Revision("2") || env2.Status != planning.EnvelopeStatusTombstoned || env2.Payload != (balancePayload{}) {
			t.Fatalf("unexpected rev 2 planning envelope: %+v", env2)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("verify T-4 planning decode failed: %v", err)
	}
}

func TestVersionedEnvelope(t *testing.T) {
	dir := filepath.Join("..", "testdata", "upgrade-corpus", "envelopes")
	readStrict := func(name string) []byte {
		t.Helper()
		p := filepath.Join(dir, name)
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) || bytes.Contains(raw, []byte("\r\n")) {
			t.Fatalf("fixture %s must be UTF-8 without BOM and LF line endings", name)
		}
		return raw
	}

	type v1Payload struct {
		ID     string `json:"id"`
		Amount string `json:"amount"`
	}
	type v2Payload struct {
		ID         string `json:"id"`
		Amount     string `json:"amount"`
		BasisCents int64  `json:"basisCents"`
	}

	upcasters := map[int]planning.UpcasterFunc{
		1: func(raw json.RawMessage) (json.RawMessage, error) {
			var v1 v1Payload
			if err := json.Unmarshal(raw, &v1); err != nil {
				return nil, err
			}
			usd, err := planning.ParseUSD(v1.Amount)
			if err != nil {
				return nil, err
			}
			return json.Marshal(v2Payload{
				ID:         v1.ID,
				Amount:     v1.Amount,
				BasisCents: usd.Cents(),
			})
		},
	}

	activeRaw := readStrict("v1-active.envelope.json")
	pass1, err := planning.DecodeVersioned[v2Payload](activeRaw, 2, upcasters)
	if err != nil {
		t.Fatalf("DecodeVersioned v1-active pass 1: %v", err)
	}
	pass2, err := planning.DecodeVersioned[v2Payload](activeRaw, 2, upcasters)
	if err != nil {
		t.Fatalf("DecodeVersioned v1-active pass 2: %v", err)
	}
	if pass1.SchemaVersion != 2 || pass1.Payload.BasisCents != 12345 || pass1 != pass2 {
		t.Fatalf("unexpected v1->v2 upcast result: pass1=%+v pass2=%+v", pass1, pass2)
	}
	if _, err := planning.DecodeVersioned[v2Payload](activeRaw, 2, nil); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("missing upcaster err = %v, want ErrUnsupportedSchemaVersion", err)
	}

	tombRaw := readStrict("v1-tombstoned.envelope.json")
	tomb, err := planning.DecodeVersioned[v2Payload](tombRaw, 2, upcasters)
	if err != nil {
		t.Fatalf("DecodeVersioned v1-tombstoned: %v", err)
	}
	if tomb.SchemaVersion != 2 || tomb.Revision != "2" || tomb.Status != planning.EnvelopeStatusTombstoned || tomb.Payload != (v2Payload{}) {
		t.Fatalf("unexpected v1-tombstoned result: %+v", tomb)
	}

	futureRaw := readStrict("v99-future.envelope.json")
	if _, err := planning.DecodeVersioned[v2Payload](futureRaw, 2, upcasters); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("v99-future err = %v, want ErrUnsupportedSchemaVersion", err)
	}
}
