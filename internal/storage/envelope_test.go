package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
)

type testEnvelopePayloadV1 struct {
	Amount string `json:"amount"`
}

type testEnvelopePayloadV2 struct {
	Amount     string `json:"amount"`
	BasisCents int64  `json:"basisCents"`
}

type testEnvelopePayloadV3 struct {
	Amount     string `json:"amount"`
	BasisCents int64  `json:"basisCents"`
	Currency   string `json:"currency"`
}

func TestVersionedEnvelopeRevisionKeyFormattingAndParsing(t *testing.T) {
	cases := []struct {
		rev  int64
		want string
	}{
		{1, "00000000000000000001"},
		{2, "00000000000000000002"},
		{10, "00000000000000000010"},
		{999999, "00000000000000999999"},
		{math.MaxInt64, "09223372036854775807"},
	}
	for _, tc := range cases {
		got := FormatRevisionKey(tc.rev)
		if got != tc.want {
			t.Fatalf("FormatRevisionKey(%d) = %q, want %q", tc.rev, got, tc.want)
		}
		parsed, err := ParseRevisionKey(got)
		if err != nil {
			t.Fatalf("ParseRevisionKey(%q) unexpected error: %v", got, err)
		}
		if parsed != tc.rev {
			t.Fatalf("ParseRevisionKey(%q) = %d, want %d", got, parsed, tc.rev)
		}
	}

	if !(FormatRevisionKey(2) < FormatRevisionKey(10) && FormatRevisionKey(10) < FormatRevisionKey(100)) {
		t.Fatalf("zero-padded revision keys must sort in numeric order")
	}

	invalidKeys := []string{
		"",
		"1",
		"0000000000000000000",   // 19 digits
		"000000000000000000001", // 21 digits
		"00000000000000000000",  // zero
		"-0000000000000000001",  // negative
		"+0000000000000000001",  // leading plus
		"0000000000000000001a",  // non-digit
		"99999999999999999999",  // overflows int64
	}
	for _, key := range invalidKeys {
		if rev, err := ParseRevisionKey(key); err == nil {
			t.Fatalf("ParseRevisionKey(%q) succeeded with %d, want error", key, rev)
		}
	}
}

func TestVersionedEnvelopeEncodeRoundTrip(t *testing.T) {
	env := VersionedEnvelope[testEnvelopePayloadV1]{
		SchemaVersion: 1,
		Revision:      "1",
		Status:        EnvelopeStatusActive,
		EffectiveAt:   "2026-06-15",
		RecordedAt:    "2026-06-15T14:30:00.123456789Z",
		ActorEntityID: "person-alex",
		SourceDocID:   "doc-stmt-2026-06",
		ProposalID:    "prop-42",
		Payload:       testEnvelopePayloadV1{Amount: "123.45"},
	}

	encoded, err := EncodeEnvelope(env)
	if err != nil {
		t.Fatalf("EncodeEnvelope failed: %v", err)
	}
	decoded, err := DecodeVersioned[testEnvelopePayloadV1](encoded, 1, nil)
	if err != nil {
		t.Fatalf("DecodeVersioned failed: %v", err)
	}
	if decoded != env {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", decoded, env)
	}

	// Verify optional provenance fields omit when empty and max int64 revision works.
	minimal := VersionedEnvelope[testEnvelopePayloadV1]{
		SchemaVersion: 1,
		Revision:      strconv.FormatInt(math.MaxInt64, 10),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   "2024-02-29", // valid leap day
		RecordedAt:    "2024-02-29T23:59:59Z",
		Payload:       testEnvelopePayloadV1{Amount: "1000.00"},
	}
	minBytes, err := EncodeEnvelope(minimal)
	if err != nil {
		t.Fatalf("EncodeEnvelope minimal failed: %v", err)
	}
	for _, omitted := range []string{"actorEntityId", "sourceDocId", "proposalId"} {
		if bytes.Contains(minBytes, []byte(omitted)) {
			t.Fatalf("expected %q to be omitted from minimal envelope JSON: %s", omitted, minBytes)
		}
	}
	minDecoded, err := DecodeVersioned[testEnvelopePayloadV1](minBytes, 1, nil)
	if err != nil {
		t.Fatalf("DecodeVersioned minimal failed: %v", err)
	}
	if minDecoded != minimal {
		t.Fatalf("minimal round-trip mismatch: got %+v, want %+v", minDecoded, minimal)
	}

	// EncodeEnvelope rejects invalid metadata and active null payload.
	badEnvelopes := []struct {
		name string
		env  VersionedEnvelope[json.RawMessage]
	}{
		{
			name: "zero schemaVersion",
			env: VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 0, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-01-01", RecordedAt: "2026-01-01T00:00:00Z", Payload: json.RawMessage(`{}`),
			},
		},
		{
			name: "zero revision",
			env: VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "0", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-01-01", RecordedAt: "2026-01-01T00:00:00Z", Payload: json.RawMessage(`{}`),
			},
		},
		{
			name: "active null payload",
			env: VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-01-01", RecordedAt: "2026-01-01T00:00:00Z", Payload: nil,
			},
		},
		{
			name: "invalid date",
			env: VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-02-30", RecordedAt: "2026-01-01T00:00:00Z", Payload: json.RawMessage(`{}`),
			},
		},
		{
			name: "control char provenance",
			env: VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-01-01", RecordedAt: "2026-01-01T00:00:00Z",
				ActorEntityID: "bad\nid", Payload: json.RawMessage(`{}`),
			},
		},
		{
			name: "active raw json invalid utf8 string",
			env: VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-01-01", RecordedAt: "2026-01-01T00:00:00Z",
				Payload: json.RawMessage{'"', 0xff, '"'},
			},
		},
		{
			name: "active raw json object invalid utf8",
			env: VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-01-01", RecordedAt: "2026-01-01T00:00:00Z",
				Payload: json.RawMessage(`{"amount":"` + string([]byte{0xff}) + `"}`),
			},
		},
		{
			name: "tombstoned raw json invalid utf8 string",
			env: VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusTombstoned,
				EffectiveAt: "2026-01-01", RecordedAt: "2026-01-01T00:00:00Z",
				Payload: json.RawMessage{'"', 0xff, '"'},
			},
		},
		{
			name: "recordedAt invalid offset +24:60",
			env: VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-01-01", RecordedAt: "2026-01-01T12:00:00+24:60",
				Payload: json.RawMessage(`{}`),
			},
		},
		{
			name: "recordedAt invalid offset -24:00",
			env: VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-01-01", RecordedAt: "2026-01-01T12:00:00-24:00",
				Payload: json.RawMessage(`{}`),
			},
		},
		{
			name: "recordedAt invalid offset +00:60",
			env: VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-01-01", RecordedAt: "2026-01-01T12:00:00+00:60",
				Payload: json.RawMessage(`{}`),
			},
		},
		{
			name: "recordedAt comma fractional separator",
			env: VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-01-01", RecordedAt: "2026-01-01T12:00:00,5Z",
				Payload: json.RawMessage(`{}`),
			},
		},
	}
	for _, tc := range badEnvelopes {
		if _, err := EncodeEnvelope(tc.env); err == nil {
			t.Fatalf("EncodeEnvelope(%s) succeeded, want error", tc.name)
		}
	}

	// Verify EncodeEnvelope marshals the payload exactly once and serializes those validated bytes.
	calls := 0
	countingPayload := &countingMarshaler{
		calls: &calls,
		data:  []byte(`{"amount":"42.00"}`),
	}
	encodedOnce, err := EncodeEnvelope(VersionedEnvelope[*countingMarshaler]{
		SchemaVersion: 1,
		Revision:      "1",
		Status:        EnvelopeStatusActive,
		EffectiveAt:   "2026-01-01",
		RecordedAt:    "2026-01-01T12:00:00+23:59",
		Payload:       countingPayload,
	})
	if err != nil {
		t.Fatalf("EncodeEnvelope(countingMarshaler) failed: %v", err)
	}
	if calls != 1 {
		t.Fatalf("EncodeEnvelope marshaled payload %d times, want 1", calls)
	}
	decodedOnce, err := DecodeVersioned[testEnvelopePayloadV1](encodedOnce, 1, nil)
	if err != nil {
		t.Fatalf("DecodeVersioned(encodedOnce) failed: %v", err)
	}
	if decodedOnce.Payload.Amount != "42.00" {
		t.Fatalf("decodedOnce.Payload.Amount = %q, want 42.00", decodedOnce.Payload.Amount)
	}
}

type countingMarshaler struct {
	calls *int
	data  []byte
}

func (c *countingMarshaler) MarshalJSON() ([]byte, error) {
	*c.calls++
	return c.data, nil
}

func TestDecodeVersionedUpcastersAndFailClosed(t *testing.T) {
	// Worked Case T-5: frozen v1 envelope decoded twice with pure v1->v2 upcaster
	// adding basisCents: 12345; stored bytes remain untouched; v3 fails closed.
	frozenV1 := []byte(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-01-15","recordedAt":"2026-01-15T12:00:00Z","payload":{"amount":"123.45"}}`)
	originalCopy := append([]byte(nil), frozenV1...)

	v1ToV2 := func(payload json.RawMessage) (json.RawMessage, error) {
		var p testEnvelopePayloadV1
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, err
		}
		// Mutate the received slice to prove DecodeVersioned clones buffers before calling upcasters.
		for i := range payload {
			payload[i] = 'X'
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
		return json.Marshal(testEnvelopePayloadV2{
			Amount:     p.Amount,
			BasisCents: d*100 + c,
		})
	}
	v2ToV3 := func(payload json.RawMessage) (json.RawMessage, error) {
		var p testEnvelopePayloadV2
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, err
		}
		return json.Marshal(testEnvelopePayloadV3{
			Amount:     p.Amount,
			BasisCents: p.BasisCents,
			Currency:   "USD",
		})
	}

	upcastersV2 := map[int]UpcasterFunc{1: v1ToV2}
	first, err := DecodeVersioned[testEnvelopePayloadV2](frozenV1, 2, upcastersV2)
	if err != nil {
		t.Fatalf("first DecodeVersioned v1->v2 failed: %v", err)
	}
	second, err := DecodeVersioned[testEnvelopePayloadV2](frozenV1, 2, upcastersV2)
	if err != nil {
		t.Fatalf("second DecodeVersioned v1->v2 failed: %v", err)
	}
	if !bytes.Equal(frozenV1, originalCopy) {
		t.Fatalf("DecodeVersioned mutated caller raw bytes: got %s, want %s", frozenV1, originalCopy)
	}
	if first != second {
		t.Fatalf("non-deterministic upcast: first=%+v second=%+v", first, second)
	}
	if first.SchemaVersion != 2 {
		t.Fatalf("returned SchemaVersion = %d, want 2", first.SchemaVersion)
	}
	if first.Payload.Amount != "123.45" || first.Payload.BasisCents != 12345 {
		t.Fatalf("unexpected upcast payload: %+v", first.Payload)
	}
	enc1, err := EncodeEnvelope(first)
	if err != nil {
		t.Fatalf("EncodeEnvelope(first) failed: %v", err)
	}
	enc2, err := EncodeEnvelope(second)
	if err != nil {
		t.Fatalf("EncodeEnvelope(second) failed: %v", err)
	}
	if !bytes.Equal(enc1, enc2) {
		t.Fatalf("re-encoded v2 bytes differ: %s vs %s", enc1, enc2)
	}

	// Chained v1 -> v2 -> v3 upcaster.
	upcastersV3 := map[int]UpcasterFunc{1: v1ToV2, 2: v2ToV3}
	chained, err := DecodeVersioned[testEnvelopePayloadV3](frozenV1, 3, upcastersV3)
	if err != nil {
		t.Fatalf("chained v1->v2->v3 failed: %v", err)
	}
	if chained.SchemaVersion != 3 || chained.Payload.BasisCents != 12345 || chained.Payload.Currency != "USD" {
		t.Fatalf("unexpected chained v3 envelope: %+v", chained)
	}
	if !bytes.Equal(frozenV1, originalCopy) {
		t.Fatalf("chained DecodeVersioned mutated caller raw bytes")
	}

	// Case T-5 future schemaVersion (v3 decoded with targetVersion 2) fails closed.
	futureV3 := []byte(`{"schemaVersion":3,"revision":"2","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T00:00:00Z","payload":{"amount":"123.45","basisCents":12345,"currency":"USD"}}`)
	if _, err := DecodeVersioned[testEnvelopePayloadV2](futureV3, 2, upcastersV2); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("future v3 decode error = %v, want ErrUnsupportedSchemaVersion", err)
	}

	// Missing intermediate step (v1 -> v3 with step 2 missing or nil) fails closed.
	if _, err := DecodeVersioned[testEnvelopePayloadV3](frozenV1, 3, map[int]UpcasterFunc{1: v1ToV2}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("missing v2->v3 upcaster error = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := DecodeVersioned[testEnvelopePayloadV3](frozenV1, 3, map[int]UpcasterFunc{1: v1ToV2, 2: nil}); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("nil v2->v3 upcaster error = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := DecodeVersioned[testEnvelopePayloadV2](frozenV1, 2, nil); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("nil upcaster map error = %v, want ErrUnsupportedSchemaVersion", err)
	}

	// Tombstone payload handling (omitted, null, {}, and non-empty payload + upcasting).
	tombstones := []struct {
		name string
		raw  string
		want testEnvelopePayloadV2
	}{
		{
			name: "omitted payload",
			raw:  `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z"}`,
			want: testEnvelopePayloadV2{},
		},
		{
			name: "null payload",
			raw:  `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":null}`,
			want: testEnvelopePayloadV2{},
		},
		{
			name: "empty object payload",
			raw:  `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":{ }}`,
			want: testEnvelopePayloadV2{},
		},
		{
			name: "non-empty payload upcast",
			raw:  `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":{"amount":"1000.00"}}`,
			want: testEnvelopePayloadV2{Amount: "1000.00", BasisCents: 100000},
		},
	}
	for _, tc := range tombstones {
		got, err := DecodeVersioned[testEnvelopePayloadV2]([]byte(tc.raw), 2, upcastersV2)
		if err != nil {
			t.Fatalf("tombstone (%s) failed: %v", tc.name, err)
		}
		if got.Status != EnvelopeStatusTombstoned || got.SchemaVersion != 2 || got.Payload != tc.want {
			t.Fatalf("tombstone (%s) got %+v, want status=tombstoned schemaVersion=2 payload=%+v", tc.name, got, tc.want)
		}
		// Missing upcaster still fails closed even on tombstone with empty payload.
		if _, err := DecodeVersioned[testEnvelopePayloadV2]([]byte(tc.raw), 2, nil); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("tombstone (%s) missing upcaster err = %v, want ErrUnsupportedSchemaVersion", tc.name, err)
		}
	}

	// Future tombstoned v3 fails closed with ErrUnsupportedSchemaVersion.
	futureTombstone := []byte(`{"schemaVersion":3,"revision":"2","status":"tombstoned","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":null}`)
	if _, err := DecodeVersioned[testEnvelopePayloadV2](futureTombstone, 2, upcastersV2); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("future tombstone error = %v, want ErrUnsupportedSchemaVersion", err)
	}

	// Broken upcaster outputs fail cleanly.
	errUpcaster := errors.New("boom")
	badUpcasters := []struct {
		name string
		fn   UpcasterFunc
	}{
		{"returns error", func(json.RawMessage) (json.RawMessage, error) { return nil, errUpcaster }},
		{"returns invalid json", func(json.RawMessage) (json.RawMessage, error) { return json.RawMessage(`{bad`), nil }},
		{"returns non-utf8", func(json.RawMessage) (json.RawMessage, error) { return json.RawMessage{'"', 0xff, '"'}, nil }},
		{"returns null for active", func(json.RawMessage) (json.RawMessage, error) { return json.RawMessage(`null`), nil }},
	}
	for _, tc := range badUpcasters {
		if _, err := DecodeVersioned[testEnvelopePayloadV2](frozenV1, 2, map[int]UpcasterFunc{1: tc.fn}); err == nil {
			t.Fatalf("bad upcaster (%s) succeeded, want error", tc.name)
		}
	}
}

func TestDecodeVersionedRejectsMalformedInputs(t *testing.T) {
	validBase := func(overrides map[string]string) []byte {
		fields := map[string]string{
			"schemaVersion": `1`,
			"revision":      `"1"`,
			"status":        `"active"`,
			"effectiveAt":   `"2026-06-15"`,
			"recordedAt":    `"2026-06-15T12:00:00Z"`,
			"payload":       `{"amount":"10.00"}`,
		}
		for k, v := range overrides {
			if v == "" {
				delete(fields, k)
			} else {
				fields[k] = v
			}
		}
		parts := make([]string, 0, len(fields))
		for k, v := range fields {
			parts = append(parts, fmt.Sprintf("%q:%s", k, v))
		}
		return []byte("{" + strings.Join(parts, ",") + "}")
	}

	// 128 multi-byte runes should pass; 129 runes must fail.
	valid128 := strings.Repeat("é", 128)
	if _, err := DecodeVersioned[testEnvelopePayloadV1](validBase(map[string]string{"actorEntityId": fmt.Sprintf("%q", valid128)}), 1, nil); err != nil {
		t.Fatalf("128-rune UTF-8 provenance unexpectedly rejected: %v", err)
	}

	// RFC3339 with valid offsets (including boundary ±23:59 and ±00:00) is valid.
	for _, validTS := range []string{
		"2026-06-15T12:00:00-04:00",
		"2026-06-15T12:00:00+23:59",
		"2026-06-15T12:00:00-23:59",
		"2026-06-15T12:00:00+00:00",
		"2026-06-15T12:00:00-00:00",
	} {
		if _, err := DecodeVersioned[testEnvelopePayloadV1](validBase(map[string]string{"recordedAt": fmt.Sprintf("%q", validTS)}), 1, nil); err != nil {
			t.Fatalf("valid RFC3339 recordedAt %q unexpectedly rejected: %v", validTS, err)
		}
	}

	cases := []struct {
		name          string
		raw           []byte
		targetVersion int
	}{
		{"non-utf8 raw", []byte{0xff, 0xfe}, 1},
		{"non-utf8 inside string", []byte(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-15","recordedAt":"2026-06-15T12:00:00Z","actorEntityId":"` + string([]byte{0xff}) + `","payload":{"amount":"1.00"}}`), 1},
		{"empty input", []byte(""), 1},
		{"invalid json", []byte(`{"schemaVersion":1`), 1},
		{"null document", []byte(`null`), 1},
		{"array document", []byte(`[]`), 1},
		{"trailing json object", append(validBase(nil), []byte(` {}`)...), 1},
		{"trailing scalar", append(validBase(nil), []byte(` 123`)...), 1},
		{"unknown top-level key", validBase(map[string]string{"extraKey": `"nope"`}), 1},
		{"case mismatched top-level key", []byte(`{"SchemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-15","recordedAt":"2026-06-15T12:00:00Z","payload":{"amount":"1.00"}}`), 1},
		{"duplicate top-level key", []byte(`{"schemaVersion":1,"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-15","recordedAt":"2026-06-15T12:00:00Z","payload":{"amount":"1.00"}}`), 1},
		{"targetVersion zero", validBase(nil), 0},
		{"targetVersion negative", validBase(nil), -2},
		{"schemaVersion missing", validBase(map[string]string{"schemaVersion": ""}), 1},
		{"schemaVersion zero", validBase(map[string]string{"schemaVersion": `0`}), 1},
		{"schemaVersion negative", validBase(map[string]string{"schemaVersion": `-1`}), 1},
		{"schemaVersion float", validBase(map[string]string{"schemaVersion": `1.5`}), 1},
		{"schemaVersion null", validBase(map[string]string{"schemaVersion": `null`}), 1},
		{"revision empty", validBase(map[string]string{"revision": `""`}), 1},
		{"revision zero", validBase(map[string]string{"revision": `"0"`}), 1},
		{"revision leading zero", validBase(map[string]string{"revision": `"01"`}), 1},
		{"revision negative", validBase(map[string]string{"revision": `"-1"`}), 1},
		{"revision plus sign", validBase(map[string]string{"revision": `"+1"`}), 1},
		{"revision non-numeric", validBase(map[string]string{"revision": `"abc"`}), 1},
		{"revision overflow", validBase(map[string]string{"revision": `"9223372036854775808"`}), 1},
		{"revision json integer", validBase(map[string]string{"revision": `1`}), 1},
		{"revision null", validBase(map[string]string{"revision": `null`}), 1},
		{"effectiveAt empty", validBase(map[string]string{"effectiveAt": `""`}), 1},
		{"effectiveAt invalid calendar Feb 30", validBase(map[string]string{"effectiveAt": `"2026-02-30"`}), 1},
		{"effectiveAt invalid non-leap Feb 29", validBase(map[string]string{"effectiveAt": `"2026-02-29"`}), 1},
		{"effectiveAt unpadded month/day", validBase(map[string]string{"effectiveAt": `"2026-6-1"`}), 1},
		{"effectiveAt year zero", validBase(map[string]string{"effectiveAt": `"0000-01-01"`}), 1},
		{"status empty", validBase(map[string]string{"status": `""`}), 1},
		{"status invalid", validBase(map[string]string{"status": `"deleted"`}), 1},
		{"status uppercase", validBase(map[string]string{"status": `"ACTIVE"`}), 1},
		{"recordedAt empty", validBase(map[string]string{"recordedAt": `""`}), 1},
		{"recordedAt date only", validBase(map[string]string{"recordedAt": `"2026-06-15"`}), 1},
		{"recordedAt space separator", validBase(map[string]string{"recordedAt": `"2026-06-15 12:00:00Z"`}), 1},
		{"recordedAt year zero", validBase(map[string]string{"recordedAt": `"0000-01-01T00:00:00Z"`}), 1},
		{"recordedAt utc year underflow", validBase(map[string]string{"recordedAt": `"0001-01-01T00:00:00+01:00"`}), 1},
		{"recordedAt utc year overflow", validBase(map[string]string{"recordedAt": `"9999-12-31T23:30:00-01:00"`}), 1},
		{"recordedAt invalid offset +24:60", validBase(map[string]string{"recordedAt": `"2026-01-01T12:00:00+24:60"`}), 1},
		{"recordedAt invalid offset +24:00", validBase(map[string]string{"recordedAt": `"2026-01-01T12:00:00+24:00"`}), 1},
		{"recordedAt invalid offset -24:00", validBase(map[string]string{"recordedAt": `"2026-01-01T12:00:00-24:00"`}), 1},
		{"recordedAt invalid offset +00:60", validBase(map[string]string{"recordedAt": `"2026-01-01T12:00:00+00:60"`}), 1},
		{"recordedAt invalid offset -05:60", validBase(map[string]string{"recordedAt": `"2026-01-01T12:00:00-05:60"`}), 1},
		{"recordedAt invalid offset +99:99", validBase(map[string]string{"recordedAt": `"2026-01-01T12:00:00+99:99"`}), 1},
		{"recordedAt offset missing colon", validBase(map[string]string{"recordedAt": `"2026-01-01T12:00:00+0500"`}), 1},
		{"recordedAt offset with seconds", validBase(map[string]string{"recordedAt": `"2026-01-01T12:00:00+05:00:00"`}), 1},
		{"recordedAt lowercase t", validBase(map[string]string{"recordedAt": `"2026-01-01t12:00:00Z"`}), 1},
		{"recordedAt lowercase z", validBase(map[string]string{"recordedAt": `"2026-01-01T12:00:00z"`}), 1},
		{"recordedAt comma decimal", validBase(map[string]string{"recordedAt": `"2026-01-01T12:00:00,5Z"`}), 1},
		{"recordedAt empty fraction", validBase(map[string]string{"recordedAt": `"2026-01-01T12:00:00.Z"`}), 1},
		{"recordedAt 10 frac digits", validBase(map[string]string{"recordedAt": `"2026-01-01T12:00:00.1234567890Z"`}), 1},
		{"actorEntityId nul", validBase(map[string]string{"actorEntityId": `"a\u0000b"`}), 1},
		{"sourceDocId newline", validBase(map[string]string{"sourceDocId": `"doc\n1"`}), 1},
		{"proposalId tab", validBase(map[string]string{"proposalId": `"prop\t1"`}), 1},
		{"actorEntityId del control", validBase(map[string]string{"actorEntityId": `"a\u007fb"`}), 1},
		{"actorEntityId null", validBase(map[string]string{"actorEntityId": `null`}), 1},
		{"actorEntityId >128 ascii runes", validBase(map[string]string{"actorEntityId": fmt.Sprintf("%q", strings.Repeat("a", 129))}), 1},
		{"sourceDocId >128 utf8 runes", validBase(map[string]string{"sourceDocId": fmt.Sprintf("%q", strings.Repeat("é", 129))}), 1},
		{"proposalId >128 runes", validBase(map[string]string{"proposalId": fmt.Sprintf("%q", strings.Repeat("p", 129))}), 1},
		{"active missing payload", validBase(map[string]string{"payload": ""}), 1},
		{"active null payload", validBase(map[string]string{"payload": `null`}), 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := DecodeVersioned[testEnvelopePayloadV1](tc.raw, tc.targetVersion, nil); err == nil {
				t.Fatalf("expected error for %s, got %+v", tc.name, got)
			}
		})
	}
}

type dualStoreFixture struct {
	name            string
	store           household.Store
	singleCurrent   string
	singleRev       string
	compCurrent     string
	compRev         string
	currentRowBytes func(doc string) []byte
}

func openDualStoreFixtures(t *testing.T) []dualStoreFixture {
	t.Helper()
	fixtures := []dualStoreFixture{
		{
			name:          "memory",
			store:         memory.New(),
			singleCurrent: "v1/test_entity",
			singleRev:     "v1/test_entity_rev",
			compCurrent:   "v1/test_comp_entity",
			compRev:       "v1/test_comp_entity_rev",
			currentRowBytes: func(doc string) []byte {
				b, _ := json.Marshal(map[string]string{"document": doc})
				return b
			},
		},
	}
	if sqliteEnabled {
		ctx := context.Background()
		dbPath := filepath.Join(t.TempDir(), "dual-envelope.sqlite")
		sqlDB, err := Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("Open sqlite test db failed: %v", err)
		}
		t.Cleanup(func() { _ = sqlDB.Close() })

		ddl := `
CREATE TABLE test_dual_current (
  id TEXT PRIMARY KEY,
  document TEXT NOT NULL CHECK (json_valid(document))
) STRICT;
CREATE TABLE test_dual_rev (
  id TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (id, revision_key)
) STRICT;
CREATE TABLE test_dual_comp_current (
  kind TEXT NOT NULL,
  id TEXT NOT NULL,
  document TEXT NOT NULL CHECK (json_valid(document)),
  PRIMARY KEY (kind, id)
) STRICT;
CREATE TABLE test_dual_comp_rev (
  kind TEXT NOT NULL,
  id TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (kind, id, revision_key)
) STRICT;`
		if _, err := sqlDB.ExecContext(ctx, ddl); err != nil {
			t.Fatalf("create test dual tables failed: %v", err)
		}

		const (
			sCur = "v1/test_dual_current"
			sRev = "v1/test_dual_rev"
			cCur = "v1/test_dual_comp_current"
			cRev = "v1/test_dual_comp_rev"
		)
		relations[sCur] = table("test_dual_current", "id", "document", "")
		relations[sRev] = table("test_dual_rev", "id revision_key", "revision envelope_json", "")
		relations[cCur] = table("test_dual_comp_current", "kind id", "document", "")
		relations[cRev] = table("test_dual_comp_rev", "kind id revision_key", "revision envelope_json", "")
		t.Cleanup(func() {
			delete(relations, sCur)
			delete(relations, sRev)
			delete(relations, cCur)
			delete(relations, cRev)
		})

		fixtures = append(fixtures, dualStoreFixture{
			name:          "sqlite",
			store:         &sqliteStore{db: sqlDB},
			singleCurrent: sCur,
			singleRev:     sRev,
			compCurrent:   cCur,
			compRev:       cRev,
			currentRowBytes: func(doc string) []byte {
				b, _ := json.Marshal(map[string]string{"document": doc})
				return b
			},
		})
	}
	return fixtures
}

type failingCurrentWriter struct {
	household.Writer
	failCollection string
	failErr        error
}

func (w failingCurrentWriter) Put(k household.Key, v []byte) error {
	if k.Collection == w.failCollection {
		return w.failErr
	}
	return w.Writer.Put(k, v)
}

func (w failingCurrentWriter) Delete(k household.Key) error {
	if k.Collection == w.failCollection {
		return w.failErr
	}
	return w.Writer.Delete(k)
}

func TestDualWriteAtomicityCompositeAndSeedPrior(t *testing.T) {
	ctx := context.Background()
	est := time.FixedZone("EST", -5*3600)
	recorded1 := time.Date(2025, 1, 1, 9, 30, 0, 0, est) // 14:30:00Z
	recorded2 := time.Date(2025, 6, 1, 12, 0, 0, 500, time.UTC)

	for _, fx := range openDualStoreFixtures(t) {
		t.Run(fx.name, func(t *testing.T) {
			// 1. Single-part key lifecycle: LatestRevision 0 -> 1 -> 2 -> 10 (numeric order).
			err := fx.store.View(ctx, func(r household.Reader) error {
				latest, err := LatestRevision(r, fx.singleRev, []string{"e1"})
				if err != nil {
					return err
				}
				if latest != 0 {
					t.Fatalf("initial LatestRevision = %d, want 0", latest)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("initial view failed: %v", err)
			}

			for _, step := range []struct {
				rev   int64
				effAt string
				recAt time.Time
				amt   string
			}{
				{1, "2025-01-01", recorded1, "1000.00"},
				{2, "2025-06-01", recorded2, "1250.50"},
				{10, "2025-12-01", recorded2.Add(time.Hour), "1500.00"},
			} {
				payload := json.RawMessage(fmt.Sprintf(`{"amount":%q}`, step.amt))
				err := fx.store.Update(ctx, func(tx household.Writer) error {
					return WriteDual(tx, DualWriteRequest{
						CurrentCollection:  fx.singleCurrent,
						RevisionCollection: fx.singleRev,
						EntityParts:        []string{"e1"},
						CurrentValue:       fx.currentRowBytes(string(payload)),
						SchemaVersion:      1,
						Revision:           step.rev,
						EffectiveAt:        step.effAt,
						RecordedAt:         step.recAt,
						ActorEntityID:      "actor-1",
						SourceDocID:        "doc-1",
						ProposalID:         "prop-1",
						Payload:            payload,
					})
				})
				if err != nil {
					t.Fatalf("WriteDual rev %d failed: %v", step.rev, err)
				}
			}

			// Verify LatestRevision returns 10 (not 2!), UTC normalization, and revision decoding.
			err = fx.store.View(ctx, func(r household.Reader) error {
				latest, err := LatestRevision(r, fx.singleRev, []string{"e1"})
				if err != nil {
					return err
				}
				if latest != 10 {
					t.Fatalf("LatestRevision = %d, want 10", latest)
				}
				rec, err := Get[RevisionRecord](r, household.Key{
					Collection: fx.singleRev,
					Parts:      []string{"e1", FormatRevisionKey(1)},
				})
				if err != nil {
					return err
				}
				if rec.Revision != 1 {
					t.Fatalf("stored RevisionRecord.Revision = %d, want 1", rec.Revision)
				}
				env, err := DecodeVersioned[testEnvelopePayloadV1]([]byte(rec.Envelope), 1, nil)
				if err != nil {
					return err
				}
				if env.RecordedAt != "2025-01-01T14:30:00Z" {
					t.Fatalf("RecordedAt = %q, want UTC normalized 2025-01-01T14:30:00Z", env.RecordedAt)
				}
				if env.Payload.Amount != "1000.00" || env.ActorEntityID != "actor-1" || env.SourceDocID != "doc-1" || env.ProposalID != "prop-1" {
					t.Fatalf("unexpected rev 1 envelope: %+v", env)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("verify single-part reads failed: %v", err)
			}

			// 2. Duplicate revision key fails with ErrRevisionConflict without altering state.
			err = fx.store.Update(ctx, func(tx household.Writer) error {
				return WriteDual(tx, DualWriteRequest{
					CurrentCollection:  fx.singleCurrent,
					RevisionCollection: fx.singleRev,
					EntityParts:        []string{"e1"},
					CurrentValue:       fx.currentRowBytes(`{"amount":"9999.99"}`),
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2025-06-02",
					RecordedAt:         recorded2,
					Payload:            json.RawMessage(`{"amount":"9999.99"}`),
				})
			})
			if !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("duplicate rev 2 err = %v, want ErrRevisionConflict", err)
			}

			// 3. Mid-transaction rollback (both failing current write and post-WriteDual callback error).
			injectedErr := errors.New("injected current write failure")
			err = fx.store.Update(ctx, func(tx household.Writer) error {
				wrapped := failingCurrentWriter{Writer: tx, failCollection: fx.singleCurrent, failErr: injectedErr}
				return WriteDual(wrapped, DualWriteRequest{
					CurrentCollection:  fx.singleCurrent,
					RevisionCollection: fx.singleRev,
					EntityParts:        []string{"rollback-1"},
					CurrentValue:       fx.currentRowBytes(`{"amount":"50.00"}`),
					SchemaVersion:      1,
					Revision:           1,
					EffectiveAt:        "2025-07-01",
					RecordedAt:         recorded2,
					Payload:            json.RawMessage(`{"amount":"50.00"}`),
				})
			})
			if !errors.Is(err, injectedErr) {
				t.Fatalf("failingCurrentWriter err = %v, want injectedErr", err)
			}

			postErr := errors.New("mid-tx abort after WriteDual")
			err = fx.store.Update(ctx, func(tx household.Writer) error {
				if err := WriteDual(tx, DualWriteRequest{
					CurrentCollection:  fx.singleCurrent,
					RevisionCollection: fx.singleRev,
					EntityParts:        []string{"rollback-2"},
					CurrentValue:       fx.currentRowBytes(`{"amount":"75.00"}`),
					SchemaVersion:      1,
					Revision:           1,
					EffectiveAt:        "2025-07-02",
					RecordedAt:         recorded2,
					Payload:            json.RawMessage(`{"amount":"75.00"}`),
				}); err != nil {
					return err
				}
				return postErr
			})
			if !errors.Is(err, postErr) {
				t.Fatalf("post-WriteDual error = %v, want postErr", err)
			}

			// Confirm neither rollback-1 nor rollback-2 leaked into *_current or *_revision.
			err = fx.store.View(ctx, func(r household.Reader) error {
				for _, id := range []string{"rollback-1", "rollback-2"} {
					existsCur, err := Exists(r, household.Key{Collection: fx.singleCurrent, Parts: []string{id}})
					if err != nil {
						return err
					}
					if existsCur {
						t.Fatalf("rolled-back entity %q leaked into %s", id, fx.singleCurrent)
					}
					latest, err := LatestRevision(r, fx.singleRev, []string{id})
					if err != nil {
						return err
					}
					if latest != 0 {
						t.Fatalf("rolled-back entity %q leaked revision %d into %s", id, latest, fx.singleRev)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatalf("rollback verification failed: %v", err)
			}

			// 4. Composite EntityParts + SeedPrior running before append.
			// Pre-populate legacy *_current row without revision history.
			err = fx.store.Update(ctx, func(tx household.Writer) error {
				return tx.Put(household.Key{Collection: fx.compCurrent, Parts: []string{"rate", "EUR"}}, fx.currentRowBytes(`{"amount":"1.08"}`))
			})
			if err != nil {
				t.Fatalf("seed legacy current row failed: %v", err)
			}

			seedCalled := false
			err = fx.store.Update(ctx, func(tx household.Writer) error {
				return WriteDual(tx, DualWriteRequest{
					CurrentCollection:  fx.compCurrent,
					RevisionCollection: fx.compRev,
					EntityParts:        []string{"rate", "EUR"},
					CurrentValue:       fx.currentRowBytes(`{"amount":"1.12"}`),
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-03-01",
					RecordedAt:         recorded2,
					Payload:            json.RawMessage(`{"amount":"1.12"}`),
					SeedPrior: func(seedTx household.Writer) error {
						seedCalled = true
						// Verify rev 2 has NOT been appended yet when SeedPrior executes.
						has2, err := Exists(seedTx, household.Key{Collection: fx.compRev, Parts: []string{"rate", "EUR", FormatRevisionKey(2)}})
						if err != nil {
							return err
						}
						if has2 {
							return errors.New("revision 2 already existed during SeedPrior")
						}
						seedEnv, err := EncodeEnvelope(VersionedEnvelope[testEnvelopePayloadV1]{
							SchemaVersion: 1,
							Revision:      "1",
							Status:        EnvelopeStatusActive,
							EffectiveAt:   "1970-01-01",
							RecordedAt:    "1970-01-01T00:00:00Z",
							Payload:       testEnvelopePayloadV1{Amount: "1.08"},
						})
						if err != nil {
							return err
						}
						return Put(seedTx, household.Key{Collection: fx.compRev, Parts: []string{"rate", "EUR", FormatRevisionKey(1)}}, RevisionRecord{
							Revision: 1,
							Envelope: string(seedEnv),
						})
					},
				})
			})
			if err != nil {
				t.Fatalf("composite WriteDual with SeedPrior failed: %v", err)
			}
			if !seedCalled {
				t.Fatalf("expected SeedPrior to run")
			}

			// Verify composite prefix isolation and seeded rev 1 + rev 2.
			err = fx.store.View(ctx, func(r household.Reader) error {
				latestEUR, err := LatestRevision(r, fx.compRev, []string{"rate", "EUR"})
				if err != nil {
					return err
				}
				if latestEUR != 2 {
					t.Fatalf("LatestRevision(rate, EUR) = %d, want 2", latestEUR)
				}
				latestGBP, err := LatestRevision(r, fx.compRev, []string{"rate", "GBP"})
				if err != nil {
					return err
				}
				if latestGBP != 0 {
					t.Fatalf("LatestRevision(rate, GBP) = %d, want 0", latestGBP)
				}
				rows, err := r.Scan(fx.compRev, household.ScanOptions{Prefix: []string{"rate", "EUR"}})
				if err != nil {
					return err
				}
				if len(rows) != 2 {
					t.Fatalf("expected 2 revisions for (rate, EUR), got %d", len(rows))
				}
				return nil
			})
			if err != nil {
				t.Fatalf("composite verify failed: %v", err)
			}

			// 5. SeedPrior writing colliding revision fails with ErrRevisionConflict and rolls back.
			err = fx.store.Update(ctx, func(tx household.Writer) error {
				return WriteDual(tx, DualWriteRequest{
					CurrentCollection:  fx.compCurrent,
					RevisionCollection: fx.compRev,
					EntityParts:        []string{"rate", "CAD"},
					CurrentValue:       fx.currentRowBytes(`{"amount":"0.73"}`),
					SchemaVersion:      1,
					Revision:           1,
					EffectiveAt:        "2026-03-01",
					RecordedAt:         recorded2,
					Payload:            json.RawMessage(`{"amount":"0.73"}`),
					SeedPrior: func(seedTx household.Writer) error {
						return Put(seedTx, household.Key{Collection: fx.compRev, Parts: []string{"rate", "CAD", FormatRevisionKey(1)}}, RevisionRecord{
							Revision: 1,
							Envelope: `{}`,
						})
					},
				})
			})
			if !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("SeedPrior collision err = %v, want ErrRevisionConflict", err)
			}

			// 6. SeedPrior seeding a higher revision than incoming rev fails with ErrRevisionConflict and rolls back.
			err = fx.store.Update(ctx, func(tx household.Writer) error {
				return WriteDual(tx, DualWriteRequest{
					CurrentCollection:  fx.compCurrent,
					RevisionCollection: fx.compRev,
					EntityParts:        []string{"rate", "JPY"},
					CurrentValue:       fx.currentRowBytes(`{"amount":"0.0067"}`),
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-03-01",
					RecordedAt:         recorded2,
					Payload:            json.RawMessage(`{"amount":"0.0067"}`),
					SeedPrior: func(seedTx household.Writer) error {
						return Put(seedTx, household.Key{Collection: fx.compRev, Parts: []string{"rate", "JPY", FormatRevisionKey(3)}}, RevisionRecord{
							Revision: 3,
							Envelope: `{}`,
						})
					},
				})
			})
			if !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("SeedPrior newer-revision err = %v, want ErrRevisionConflict", err)
			}
			err = fx.store.View(ctx, func(r household.Reader) error {
				existsCur, err := Exists(r, household.Key{Collection: fx.compCurrent, Parts: []string{"rate", "JPY"}})
				if err != nil {
					return err
				}
				if existsCur {
					t.Fatalf("rolled-back (rate, JPY) leaked into %s", fx.compCurrent)
				}
				latest, err := LatestRevision(r, fx.compRev, []string{"rate", "JPY"})
				if err != nil {
					return err
				}
				if latest != 0 {
					t.Fatalf("rolled-back (rate, JPY) leaked revision %d into %s", latest, fx.compRev)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("verify SeedPrior newer-revision rollback failed: %v", err)
			}
		})
	}
}

func TestDualWriteAndTombstoneRejectOutOfOrderRevisions(t *testing.T) {
	ctx := context.Background()
	rec1 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	rec2 := time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC)
	rec3 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	for _, fx := range openDualStoreFixtures(t) {
		t.Run(fx.name, func(t *testing.T) {
			rev1Row := fx.currentRowBytes(`{"amount":"1000.00"}`)
			rev3Row := fx.currentRowBytes(`{"amount":"3000.00"}`)

			// Write active revisions 1 and 3 with the same effective date.
			for _, step := range []struct {
				rev     int64
				row     []byte
				payload string
				recAt   time.Time
			}{
				{1, rev1Row, `{"amount":"1000.00"}`, rec1},
				{3, rev3Row, `{"amount":"3000.00"}`, rec3},
			} {
				err := fx.store.Update(ctx, func(tx household.Writer) error {
					return WriteDual(tx, DualWriteRequest{
						CurrentCollection:  fx.singleCurrent,
						RevisionCollection: fx.singleRev,
						EntityParts:        []string{"out-of-order"},
						CurrentValue:       step.row,
						SchemaVersion:      1,
						Revision:           step.rev,
						EffectiveAt:        "2026-01-01",
						RecordedAt:         step.recAt,
						Payload:            json.RawMessage(step.payload),
					})
				})
				if err != nil {
					t.Fatalf("WriteDual rev %d failed: %v", step.rev, err)
				}
			}

			assertRev3Intact := func(label string) {
				t.Helper()
				err := fx.store.View(ctx, func(r household.Reader) error {
					gotCur, err := r.Get(household.Key{Collection: fx.singleCurrent, Parts: []string{"out-of-order"}})
					if err != nil {
						return fmt.Errorf("%s: current row missing: %w", label, err)
					}
					if !bytes.Equal(gotCur, rev3Row) {
						return fmt.Errorf("%s: current row = %s, want %s", label, gotCur, rev3Row)
					}
					latest, err := LatestRevision(r, fx.singleRev, []string{"out-of-order"})
					if err != nil {
						return err
					}
					if latest != 3 {
						return fmt.Errorf("%s: LatestRevision = %d, want 3", label, latest)
					}
					rows, err := r.Scan(fx.singleRev, household.ScanOptions{Prefix: []string{"out-of-order"}})
					if err != nil {
						return err
					}
					if len(rows) != 2 {
						return fmt.Errorf("%s: revision row count = %d, want 2", label, len(rows))
					}
					if rows[0].Parts[1] != FormatRevisionKey(1) || rows[1].Parts[1] != FormatRevisionKey(3) {
						return fmt.Errorf("%s: unexpected revision keys: %v, %v", label, rows[0].Parts, rows[1].Parts)
					}
					var rec RevisionRecord
					if err := json.Unmarshal(rows[1].Value, &rec); err != nil {
						return err
					}
					env, err := DecodeVersioned[testEnvelopePayloadV1]([]byte(rec.Envelope), 1, nil)
					if err != nil {
						return err
					}
					if env.Status != EnvelopeStatusActive || env.Payload.Amount != "3000.00" {
						return fmt.Errorf("%s: rev 3 envelope mutated: %+v", label, env)
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}

			// Out-of-order TombstoneDual with rev 2 (< latest 3) must fail with ErrRevisionConflict.
			err := fx.store.Update(ctx, func(tx household.Writer) error {
				return TombstoneDual(tx, DualWriteRequest{
					CurrentCollection:  fx.singleCurrent,
					RevisionCollection: fx.singleRev,
					EntityParts:        []string{"out-of-order"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-01-01",
					RecordedAt:         rec2,
				})
			})
			if !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("stale TombstoneDual rev 2 err = %v, want ErrRevisionConflict", err)
			}
			assertRev3Intact("after stale TombstoneDual rev 2")

			// Out-of-order WriteDual with rev 2 (< latest 3) must fail with ErrRevisionConflict.
			err = fx.store.Update(ctx, func(tx household.Writer) error {
				return WriteDual(tx, DualWriteRequest{
					CurrentCollection:  fx.singleCurrent,
					RevisionCollection: fx.singleRev,
					EntityParts:        []string{"out-of-order"},
					CurrentValue:       fx.currentRowBytes(`{"amount":"2000.00"}`),
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-01-01",
					RecordedAt:         rec2,
					Payload:            json.RawMessage(`{"amount":"2000.00"}`),
				})
			})
			if !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("stale WriteDual rev 2 err = %v, want ErrRevisionConflict", err)
			}
			assertRev3Intact("after stale WriteDual rev 2")

			// Stale TombstoneDual with rev 3 (== latest 3) must also fail with ErrRevisionConflict.
			err = fx.store.Update(ctx, func(tx household.Writer) error {
				return TombstoneDual(tx, DualWriteRequest{
					CurrentCollection:  fx.singleCurrent,
					RevisionCollection: fx.singleRev,
					EntityParts:        []string{"out-of-order"},
					SchemaVersion:      1,
					Revision:           3,
					EffectiveAt:        "2026-01-01",
					RecordedAt:         rec3,
				})
			})
			if !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("duplicate TombstoneDual rev 3 err = %v, want ErrRevisionConflict", err)
			}
			assertRev3Intact("after duplicate TombstoneDual rev 3")
		})
	}
}

func TestTombstoneDualLifecycleAndRollback(t *testing.T) {
	ctx := context.Background()
	rec1 := time.Date(2025, 1, 1, 10, 0, 0, 0, time.UTC)
	rec2 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	for _, fx := range openDualStoreFixtures(t) {
		t.Run(fx.name, func(t *testing.T) {
			// Worked Case T-4:
			// Rev 1 active (effectiveAt 2025-01-01, amount $1,000.00),
			// Rev 2 tombstoned (effectiveAt 2026-01-01).
			err := fx.store.Update(ctx, func(tx household.Writer) error {
				return WriteDual(tx, DualWriteRequest{
					CurrentCollection:  fx.singleCurrent,
					RevisionCollection: fx.singleRev,
					EntityParts:        []string{"e1"},
					CurrentValue:       fx.currentRowBytes(`{"amount":"1000.00"}`),
					SchemaVersion:      1,
					Revision:           1,
					EffectiveAt:        "2025-01-01",
					RecordedAt:         rec1,
					Payload:            json.RawMessage(`{"amount":"1000.00"}`),
				})
			})
			if err != nil {
				t.Fatalf("WriteDual rev 1 failed: %v", err)
			}

			// First verify a mid-transaction failure during TombstoneDual rolls back BOTH delete and append.
			deleteFail := errors.New("injected delete failure")
			err = fx.store.Update(ctx, func(tx household.Writer) error {
				wrapped := failingCurrentWriter{Writer: tx, failCollection: fx.singleCurrent, failErr: deleteFail}
				return TombstoneDual(wrapped, DualWriteRequest{
					CurrentCollection:  fx.singleCurrent,
					RevisionCollection: fx.singleRev,
					EntityParts:        []string{"e1"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-01-01",
					RecordedAt:         rec2,
				})
			})
			if !errors.Is(err, deleteFail) {
				t.Fatalf("TombstoneDual rollback err = %v, want deleteFail", err)
			}
			err = fx.store.View(ctx, func(r household.Reader) error {
				exists, err := Exists(r, household.Key{Collection: fx.singleCurrent, Parts: []string{"e1"}})
				if err != nil {
					return err
				}
				if !exists {
					t.Fatalf("e1 was unexpectedly removed from %s after failed TombstoneDual", fx.singleCurrent)
				}
				latest, err := LatestRevision(r, fx.singleRev, []string{"e1"})
				if err != nil {
					return err
				}
				if latest != 1 {
					t.Fatalf("LatestRevision after failed TombstoneDual = %d, want 1", latest)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("verify post-rollback state failed: %v", err)
			}

			// Now commit Rev 2 tombstone.
			err = fx.store.Update(ctx, func(tx household.Writer) error {
				return TombstoneDual(tx, DualWriteRequest{
					CurrentCollection:  fx.singleCurrent,
					RevisionCollection: fx.singleRev,
					EntityParts:        []string{"e1"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-01-01",
					RecordedAt:         rec2,
					ActorEntityID:      "actor-delete",
				})
			})
			if err != nil {
				t.Fatalf("TombstoneDual rev 2 failed: %v", err)
			}

			// Verify e1 is absent from *_current while BOTH rev 1 (active) and rev 2 (tombstoned) stay in *_revision.
			err = fx.store.View(ctx, func(r household.Reader) error {
				exists, err := Exists(r, household.Key{Collection: fx.singleCurrent, Parts: []string{"e1"}})
				if err != nil {
					return err
				}
				if exists {
					t.Fatalf("tombstoned entity e1 still present in %s", fx.singleCurrent)
				}
				latest, err := LatestRevision(r, fx.singleRev, []string{"e1"})
				if err != nil {
					return err
				}
				if latest != 2 {
					t.Fatalf("LatestRevision after TombstoneDual = %d, want 2", latest)
				}
				rows, err := r.Scan(fx.singleRev, household.ScanOptions{Prefix: []string{"e1"}})
				if err != nil {
					return err
				}
				if len(rows) != 2 {
					t.Fatalf("expected 2 preserved revisions in %s, got %d", fx.singleRev, len(rows))
				}

				var r1, r2 RevisionRecord
				if err := json.Unmarshal(rows[0].Value, &r1); err != nil {
					return err
				}
				if err := json.Unmarshal(rows[1].Value, &r2); err != nil {
					return err
				}
				env1, err := DecodeVersioned[testEnvelopePayloadV1]([]byte(r1.Envelope), 1, nil)
				if err != nil {
					return err
				}
				env2, err := DecodeVersioned[testEnvelopePayloadV1]([]byte(r2.Envelope), 1, nil)
				if err != nil {
					return err
				}
				if env1.Status != EnvelopeStatusActive || env1.EffectiveAt != "2025-01-01" || env1.Payload.Amount != "1000.00" {
					t.Fatalf("unexpected rev 1 envelope: %+v", env1)
				}
				if env2.Status != EnvelopeStatusTombstoned || env2.EffectiveAt != "2026-01-01" || env2.ActorEntityID != "actor-delete" || env2.Payload != (testEnvelopePayloadV1{}) {
					t.Fatalf("unexpected rev 2 tombstone envelope: %+v", env2)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("verify T-4 tombstone state failed: %v", err)
			}

			// Duplicate tombstone revision key fails with ErrRevisionConflict.
			err = fx.store.Update(ctx, func(tx household.Writer) error {
				return TombstoneDual(tx, DualWriteRequest{
					CurrentCollection:  fx.singleCurrent,
					RevisionCollection: fx.singleRev,
					EntityParts:        []string{"e1"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-01-01",
					RecordedAt:         rec2,
				})
			})
			if !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("duplicate tombstone rev 2 err = %v, want ErrRevisionConflict", err)
			}

			// Composite key TombstoneDual with non-empty payload.
			err = fx.store.Update(ctx, func(tx household.Writer) error {
				if err := WriteDual(tx, DualWriteRequest{
					CurrentCollection:  fx.compCurrent,
					RevisionCollection: fx.compRev,
					EntityParts:        []string{"target", "groceries"},
					CurrentValue:       fx.currentRowBytes(`{"amount":"600.00"}`),
					SchemaVersion:      1,
					Revision:           1,
					EffectiveAt:        "2025-01-01",
					RecordedAt:         rec1,
					Payload:            json.RawMessage(`{"amount":"600.00"}`),
				}); err != nil {
					return err
				}
				return TombstoneDual(tx, DualWriteRequest{
					CurrentCollection:  fx.compCurrent,
					RevisionCollection: fx.compRev,
					EntityParts:        []string{"target", "groceries"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-01-01",
					RecordedAt:         rec2,
					Payload:            json.RawMessage(`{"amount":"600.00"}`),
				})
			})
			if err != nil {
				t.Fatalf("composite TombstoneDual failed: %v", err)
			}
			err = fx.store.View(ctx, func(r household.Reader) error {
				exists, err := Exists(r, household.Key{Collection: fx.compCurrent, Parts: []string{"target", "groceries"}})
				if err != nil {
					return err
				}
				if exists {
					t.Fatalf("composite tombstoned entity still exists in %s", fx.compCurrent)
				}
				rec, err := Get[RevisionRecord](r, household.Key{Collection: fx.compRev, Parts: []string{"target", "groceries", FormatRevisionKey(2)}})
				if err != nil {
					return err
				}
				env, err := DecodeVersioned[testEnvelopePayloadV1]([]byte(rec.Envelope), 1, nil)
				if err != nil {
					return err
				}
				if env.Status != EnvelopeStatusTombstoned || env.Payload.Amount != "600.00" {
					t.Fatalf("unexpected composite tombstone envelope: %+v", env)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("verify composite tombstone failed: %v", err)
			}
		})
	}
}

func TestDualWriteConcurrentRace(t *testing.T) {
	ctx := context.Background()
	recorded := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	for _, fx := range openDualStoreFixtures(t) {
		t.Run(fx.name, func(t *testing.T) {
			const workers = 8
			var (
				wg        sync.WaitGroup
				mu        sync.Mutex
				winners   int
				conflicts int
			)
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					payload := json.RawMessage(fmt.Sprintf(`{"amount":"%d.00"}`, idx+1))
					err := fx.store.Update(ctx, func(tx household.Writer) error {
						return WriteDual(tx, DualWriteRequest{
							CurrentCollection:  fx.singleCurrent,
							RevisionCollection: fx.singleRev,
							EntityParts:        []string{"contended"},
							CurrentValue:       fx.currentRowBytes(string(payload)),
							SchemaVersion:      1,
							Revision:           1,
							EffectiveAt:        "2026-06-15",
							RecordedAt:         recorded,
							Payload:            payload,
						})
					})
					mu.Lock()
					defer mu.Unlock()
					if err == nil {
						winners++
					} else if errors.Is(err, ErrRevisionConflict) {
						conflicts++
					} else {
						t.Errorf("worker %d unexpected error: %v", idx, err)
					}
				}(i)
			}
			wg.Wait()

			if winners != 1 || conflicts != workers-1 {
				t.Fatalf("contended rev 1 results: winners=%d conflicts=%d, want winners=1 conflicts=%d", winners, conflicts, workers-1)
			}
		})
	}
}
