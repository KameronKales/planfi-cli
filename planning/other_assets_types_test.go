package planning

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestOtherAssetKindsAndCanonicalValid(t *testing.T) {
	t.Parallel()

	kinds := []OtherAssetKind{
		OtherAssetPrivateBusiness,
		OtherAssetVehicle,
		OtherAssetBoat,
		OtherAssetCollectible,
		OtherAssetCryptoCustody,
		OtherAssetNote,
	}
	for _, kind := range kinds {
		if !kind.IsValid() {
			t.Fatalf("expected kind %q to be valid", kind)
		}
		val := USDFromCents(2500007)
		basis := USDFromCents(1000000)
		asset := OtherAsset{
			ID:             "asset-" + string(kind),
			Kind:           kind,
			Name:           "  Synthetic " + string(kind) + "  ",
			ValuationUSD:   &val,
			ValuedAsOf:     "2026-03-01",
			CostBasisUSD:   &basis,
			CustodyNote:    "Title and appraisal in home safe.\n\tBackup copy with attorney.",
			DocumentRefIDs: []string{"doc-b", "doc-a"},
		}

		canon, err := asset.Canonical()
		if err != nil {
			t.Fatalf("kind %q: unexpected validation error: %v", kind, err)
		}
		if canon.Name != "Synthetic "+string(kind) {
			t.Fatalf("kind %q: got trimmed name %q", kind, canon.Name)
		}
		if !slices.Equal(canon.DocumentRefIDs, []string{"doc-a", "doc-b"}) {
			t.Fatalf("kind %q: got sorted documentRefIds %v", kind, canon.DocumentRefIDs)
		}
		// Ensure caller slice and pointers were not aliased.
		asset.DocumentRefIDs[0] = "mutated"
		val = USDFromCents(99)
		basis = USDFromCents(88)
		if canon.DocumentRefIDs[0] != "doc-a" || canon.ValuationUSD.Cents() != 2500007 || canon.CostBasisUSD.Cents() != 1000000 {
			t.Fatalf("kind %q: canonical copy aliased caller memory", kind)
		}

		ref, err := canon.Ref()
		if err != nil {
			t.Fatalf("kind %q: Ref failed: %v", kind, err)
		}
		if wantRef := AssetRef("other:asset-" + string(kind)); ref != wantRef {
			t.Fatalf("kind %q: got Ref %q, want %q", kind, ref, wantRef)
		}

		raw, err := json.Marshal(canon)
		if err != nil {
			t.Fatalf("kind %q: marshal failed: %v", kind, err)
		}
		var roundTrip OtherAsset
		if err := json.Unmarshal(raw, &roundTrip); err != nil {
			t.Fatalf("kind %q: unmarshal failed: %v", kind, err)
		}
		if err := roundTrip.Validate(); err != nil {
			t.Fatalf("kind %q: round-trip Validate failed: %v", kind, err)
		}
		if roundTrip.ValuationUSD == nil || roundTrip.ValuationUSD.Cents() != 2500007 {
			t.Fatalf("kind %q: round-trip valuation mismatch: %+v", kind, roundTrip.ValuationUSD)
		}
	}

	bad := OtherAsset{ID: "gold-1", Kind: OtherAssetKind("precious_metal"), Name: "Gold"}
	if bad.Kind.IsValid() {
		t.Fatal("expected unknown kind to be invalid")
	}
	err := bad.Validate()
	assertOtherAssetInvalidPointer(t, err, "/kind")
}

func TestOtherAssetValuationAndDatePairing(t *testing.T) {
	t.Parallel()

	t.Run("explicit zero valuation preserved and observable", func(t *testing.T) {
		zero := USDFromCents(0)
		asset := OtherAsset{
			ID:           "boat-1",
			Kind:         OtherAssetBoat,
			Name:         "Project Sailboat",
			ValuationUSD: &zero,
			ValuedAsOf:   "2026-04-01",
			CostBasisUSD: &zero,
		}
		canon, err := asset.Canonical()
		if err != nil {
			t.Fatalf("explicit $0.00 should be valid: %v", err)
		}
		if canon.ValuationUSD == nil || canon.ValuationUSD.Cents() != 0 {
			t.Fatalf("expected non-nil $0.00 valuation, got %+v", canon.ValuationUSD)
		}
		if canon.CostBasisUSD == nil || canon.CostBasisUSD.Cents() != 0 {
			t.Fatalf("expected non-nil $0.00 costBasisUsd, got %+v", canon.CostBasisUSD)
		}
		raw, err := json.Marshal(canon)
		if err != nil {
			t.Fatalf("marshal failed: %v", err)
		}
		if !strings.Contains(string(raw), `"valuationUsd":{"currency":"USD","amount":"0.00"}`) {
			t.Fatalf("expected observable $0.00 valuationUsd in JSON, got %s", raw)
		}
		if !strings.Contains(string(raw), `"costBasisUsd":{"currency":"USD","amount":"0.00"}`) {
			t.Fatalf("expected observable $0.00 costBasisUsd in JSON, got %s", raw)
		}
	})

	t.Run("omitted valuation and date stay unvalued", func(t *testing.T) {
		var asset OtherAsset
		raw := `{"id":"note-1","kind":"note","name":"Family Promissory Note"}`
		if err := json.Unmarshal([]byte(raw), &asset); err != nil {
			t.Fatalf("unmarshal failed: %v", err)
		}
		canon, err := asset.Canonical()
		if err != nil {
			t.Fatalf("unvalued asset should be valid: %v", err)
		}
		if canon.ValuationUSD != nil || canon.ValuedAsOf != "" || canon.CostBasisUSD != nil {
			t.Fatalf("expected omitted valuation/date/basis, got %+v", canon)
		}
		out, err := json.Marshal(canon)
		if err != nil {
			t.Fatalf("marshal failed: %v", err)
		}
		if strings.Contains(string(out), "valuationUsd") || strings.Contains(string(out), "valuedAsOf") || strings.Contains(string(out), "costBasisUsd") {
			t.Fatalf("expected omitted fields absent from JSON, got %s", out)
		}
	})

	t.Run("max amount and civil date boundaries accepted", func(t *testing.T) {
		maxAmt := USDFromCents(OtherAssetMaxAmountCents)
		for _, date := range []string{"1900-01-01", "2000-02-29", "2024-02-29", "2199-12-31"} {
			asset := OtherAsset{
				ID:           "llc-1",
				Kind:         OtherAssetPrivateBusiness,
				Name:         "Oak Ridge Holdings LLC",
				ValuationUSD: &maxAmt,
				ValuedAsOf:   date,
				CostBasisUSD: &maxAmt,
			}
			if err := asset.Validate(); err != nil {
				t.Fatalf("date %s with max amount should be valid: %v", date, err)
			}
		}
	})

	t.Run("paired and range violations fail with JSON pointers", func(t *testing.T) {
		pos := USDFromCents(100)
		neg := USDFromCents(-1)
		over := USDFromCents(OtherAssetMaxAmountCents + 1)

		cases := []struct {
			name        string
			asset       OtherAsset
			wantPointer string
		}{
			{
				name:        "valuation without valuedAsOf",
				asset:       OtherAsset{ID: "a1", Kind: OtherAssetVehicle, Name: "Car", ValuationUSD: &pos},
				wantPointer: "/valuedAsOf",
			},
			{
				name:        "valuedAsOf without valuation",
				asset:       OtherAsset{ID: "a1", Kind: OtherAssetVehicle, Name: "Car", ValuedAsOf: "2026-05-01"},
				wantPointer: "/valuationUsd",
			},
			{
				name:        "negative valuationUsd",
				asset:       OtherAsset{ID: "a1", Kind: OtherAssetVehicle, Name: "Car", ValuationUSD: &neg, ValuedAsOf: "2026-05-01"},
				wantPointer: "/valuationUsd",
			},
			{
				name:        "valuationUsd over maxAmount",
				asset:       OtherAsset{ID: "a1", Kind: OtherAssetVehicle, Name: "Car", ValuationUSD: &over, ValuedAsOf: "2026-05-01"},
				wantPointer: "/valuationUsd",
			},
			{
				name:        "negative costBasisUsd",
				asset:       OtherAsset{ID: "a1", Kind: OtherAssetVehicle, Name: "Car", CostBasisUSD: &neg},
				wantPointer: "/costBasisUsd",
			},
			{
				name:        "costBasisUsd over maxAmount",
				asset:       OtherAsset{ID: "a1", Kind: OtherAssetVehicle, Name: "Car", CostBasisUSD: &over},
				wantPointer: "/costBasisUsd",
			},
			{
				name:        "valuedAsOf before 1900",
				asset:       OtherAsset{ID: "a1", Kind: OtherAssetCollectible, Name: "Art", ValuationUSD: &pos, ValuedAsOf: "1899-12-31"},
				wantPointer: "/valuedAsOf",
			},
			{
				name:        "valuedAsOf after 2199",
				asset:       OtherAsset{ID: "a1", Kind: OtherAssetCollectible, Name: "Art", ValuationUSD: &pos, ValuedAsOf: "2200-01-01"},
				wantPointer: "/valuedAsOf",
			},
			{
				name:        "valuedAsOf non-leap Feb 29 (1900)",
				asset:       OtherAsset{ID: "a1", Kind: OtherAssetCollectible, Name: "Art", ValuationUSD: &pos, ValuedAsOf: "1900-02-29"},
				wantPointer: "/valuedAsOf",
			},
			{
				name:        "valuedAsOf non-leap Feb 29 (2026)",
				asset:       OtherAsset{ID: "a1", Kind: OtherAssetCollectible, Name: "Art", ValuationUSD: &pos, ValuedAsOf: "2026-02-29"},
				wantPointer: "/valuedAsOf",
			},
			{
				name:        "valuedAsOf invalid calendar day",
				asset:       OtherAsset{ID: "a1", Kind: OtherAssetCollectible, Name: "Art", ValuationUSD: &pos, ValuedAsOf: "2026-04-31"},
				wantPointer: "/valuedAsOf",
			},
			{
				name:        "valuedAsOf wrong separator",
				asset:       OtherAsset{ID: "a1", Kind: OtherAssetCollectible, Name: "Art", ValuationUSD: &pos, ValuedAsOf: "2026/04/01"},
				wantPointer: "/valuedAsOf",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := tc.asset.Validate()
				assertOtherAssetInvalidPointer(t, err, tc.wantPointer)
			})
		}
	})
}

func TestOtherAssetFieldLimitsAndDocumentRefIDs(t *testing.T) {
	t.Parallel()

	t.Run("id validation", func(t *testing.T) {
		for _, okID := range []string{"a", "0", "llc-1", "boat_2.0", strings.Repeat("a", 64)} {
			a := OtherAsset{ID: okID, Kind: OtherAssetNote, Name: "Valid"}
			if err := a.Validate(); err != nil {
				t.Fatalf("id %q should be valid: %v", okID, err)
			}
		}
		for _, badID := range []string{"", "LLC-1", "-lead", ".lead", "_lead", "bad/id", "bad:id", "bad id", strings.Repeat("a", 65)} {
			a := OtherAsset{ID: badID, Kind: OtherAssetNote, Name: "Valid"}
			assertOtherAssetInvalidPointer(t, a.Validate(), "/id")
		}
	})

	t.Run("name UTF-8 byte cap and control chars", func(t *testing.T) {
		// 160 ASCII bytes and 40 x 4-byte emoji (160 UTF-8 bytes) are valid.
		for _, okName := range []string{strings.Repeat("x", 160), strings.Repeat("\U0001F6A4", 40)} {
			a := OtherAsset{ID: "b1", Kind: OtherAssetBoat, Name: okName}
			if err := a.Validate(); err != nil {
				t.Fatalf("expected 160-byte name to pass: %v", err)
			}
		}
		// 161 ASCII bytes, 41 x 4-byte emoji (164 bytes), blank, control chars, invalid UTF-8 fail.
		for _, badName := range []string{
			"",
			"   ",
			strings.Repeat("x", 161),
			strings.Repeat("\U0001F6A4", 41),
			"Line1\nLine2",
			"Tab\tName",
			"Null\x00Byte",
			string([]byte{0xff, 0xfe}),
		} {
			a := OtherAsset{ID: "b1", Kind: OtherAssetBoat, Name: badName}
			assertOtherAssetInvalidPointer(t, a.Validate(), "/name")
		}
	})

	t.Run("custodyNote UTF-8 byte cap and control chars", func(t *testing.T) {
		// Exactly 2048 bytes with \n and \t is allowed.
		okNote := "Line 1\n\t" + strings.Repeat("a", 2048-8)
		a := OtherAsset{ID: "c1", Kind: OtherAssetCryptoCustody, Name: "Cold Wallet", CustodyNote: okNote}
		if err := a.Validate(); err != nil {
			t.Fatalf("expected 2048-byte custodyNote with newline/tab to pass: %v", err)
		}
		// 2049 bytes (ASCII or multibyte) and forbidden control chars (\r, NUL, ESC, DEL, C1) fail.
		for _, badNote := range []string{
			strings.Repeat("a", 2049),
			strings.Repeat("é", 1025), // 2050 UTF-8 bytes
			"CRLF not allowed\r\n",
			"Null\x00byte",
			"Escape\x1bseq",
			"Del\x7fchar",
			"C1\u0085control",
			string([]byte{0xff, 0xfe}),
		} {
			a := OtherAsset{ID: "c1", Kind: OtherAssetCryptoCustody, Name: "Cold Wallet", CustodyNote: badNote}
			assertOtherAssetInvalidPointer(t, a.Validate(), "/custodyNote")
		}
	})

	t.Run("documentRefIds sorting, uniqueness, and 100-item cap", func(t *testing.T) {
		hundred := make([]string, 100)
		for i := range hundred {
			hundred[i] = fmt.Sprintf("doc-%03d", 99-i)
		}
		a := OtherAsset{ID: "llc-1", Kind: OtherAssetPrivateBusiness, Name: "LLC", DocumentRefIDs: hundred}
		canon, err := a.Canonical()
		if err != nil {
			t.Fatalf("100 unique documentRefIds should pass: %v", err)
		}
		if len(canon.DocumentRefIDs) != 100 || canon.DocumentRefIDs[0] != "doc-000" || canon.DocumentRefIDs[99] != "doc-099" {
			t.Fatalf("documentRefIds not canonically sorted: first=%q last=%q", canon.DocumentRefIDs[0], canon.DocumentRefIDs[99])
		}

		// Ascending byte order distinguishes uppercase ASCII before lowercase ASCII.
		mixed := OtherAsset{ID: "llc-1", Kind: OtherAssetPrivateBusiness, Name: "LLC", DocumentRefIDs: []string{"z-doc", "A-doc", "a-doc"}}
		canonMixed, err := mixed.Canonical()
		if err != nil {
			t.Fatalf("mixed documentRefIds should pass: %v", err)
		}
		if !slices.Equal(canonMixed.DocumentRefIDs, []string{"A-doc", "a-doc", "z-doc"}) {
			t.Fatalf("expected ascending byte order, got %v", canonMixed.DocumentRefIDs)
		}

		// 101 IDs rejected.
		tooMany := append(slices.Clone(hundred), "doc-100")
		assertOtherAssetInvalidPointer(t, OtherAsset{ID: "llc-1", Kind: OtherAssetPrivateBusiness, Name: "LLC", DocumentRefIDs: tooMany}.Validate(), "/documentRefIds")

		// Duplicate rejected at its index.
		assertOtherAssetInvalidPointer(t, OtherAsset{ID: "llc-1", Kind: OtherAssetPrivateBusiness, Name: "LLC", DocumentRefIDs: []string{"doc-1", "doc-2", "doc-1"}}.Validate(), "/documentRefIds/2")

		// Blank, surrounding whitespace, control chars, >128 runes, invalid UTF-8 rejected at index.
		for _, badRef := range []string{"", "   ", " doc-1", "doc-1 ", "doc\n1", strings.Repeat("d", 129), string([]byte{0xff})} {
			assertOtherAssetInvalidPointer(t, OtherAsset{ID: "llc-1", Kind: OtherAssetPrivateBusiness, Name: "LLC", DocumentRefIDs: []string{"doc-ok", badRef}}.Validate(), "/documentRefIds/1")
		}
	})
}

func TestOtherAssetStrictJSONUnknownFieldsAndNulls(t *testing.T) {
	t.Parallel()

	unknownFieldPayloads := []struct {
		name        string
		raw         string
		wantPointer string
	}{
		{
			name:        "unknown privateKey field",
			raw:         `{"id":"btc-1","kind":"crypto_custody","name":"BTC Vault","privateKey":"abc"}`,
			wantPointer: "/privateKey",
		},
		{
			name:        "unknown seedPhrase field",
			raw:         `{"id":"btc-1","kind":"crypto_custody","name":"BTC Vault","seedPhrase":"abc"}`,
			wantPointer: "/seedPhrase",
		},
		{
			name:        "unknown mnemonic field",
			raw:         `{"id":"btc-1","kind":"crypto_custody","name":"BTC Vault","mnemonic":"abc"}`,
			wantPointer: "/mnemonic",
		},
		{
			name:        "unknown wif field",
			raw:         `{"id":"btc-1","kind":"crypto_custody","name":"BTC Vault","wif":"abc"}`,
			wantPointer: "/wif",
		},
		{
			name:        "unknown attachments field",
			raw:         `{"id":"btc-1","kind":"crypto_custody","name":"BTC Vault","attachments":[]}`,
			wantPointer: "/attachments",
		},
		{
			name:        "null valuationUsd",
			raw:         `{"id":"btc-1","kind":"crypto_custody","name":"BTC Vault","valuationUsd":null}`,
			wantPointer: "/valuationUsd",
		},
		{
			name:        "explicit empty valuedAsOf",
			raw:         `{"id":"btc-1","kind":"crypto_custody","name":"BTC Vault","valuedAsOf":""}`,
			wantPointer: "/valuedAsOf",
		},
		{
			name:        "null documentRefIds",
			raw:         `{"id":"btc-1","kind":"crypto_custody","name":"BTC Vault","documentRefIds":null}`,
			wantPointer: "/documentRefIds",
		},
	}

	for _, tc := range unknownFieldPayloads {
		t.Run(tc.name, func(t *testing.T) {
			var asset OtherAsset
			err := json.Unmarshal([]byte(tc.raw), &asset)
			assertOtherAssetInvalidPointer(t, err, tc.wantPointer)
		})
	}

	// Verify nested unknown field inside SaveOtherAssetRequest reports /payload/seedPhrase.
	var saveReq SaveOtherAssetRequest
	err := json.Unmarshal([]byte(`{
		"payload": {"id":"btc-1","kind":"crypto_custody","name":"BTC Vault","seedPhrase":"never"},
		"effectiveAt": "2026-06-01"
	}`), &saveReq)
	assertOtherAssetInvalidPointer(t, err, "/payload/seedPhrase")
}

func TestOtherAssetRequestEnvelopesAndC0Alignment(t *testing.T) {
	t.Parallel()

	t.Run("SaveOtherAssetRequest create and update round-trip", func(t *testing.T) {
		rawCreate := `{
			"payload": {
				"id": "llc-1",
				"kind": "private_business",
				"name": "  Oak Ridge Holdings LLC  ",
				"valuationUsd": {"currency": "USD", "amount": "25000.07"},
				"valuedAsOf": "2026-03-01",
				"costBasisUsd": {"currency": "USD", "amount": "10000.00"},
				"custodyNote": "Operating agreement and K-1 held with CPA.",
				"documentRefIds": ["doc-k1", "doc-oa"]
			},
			"effectiveAt": "2026-03-01",
			"actorEntityId": "person-alex",
			"sourceDocId": "doc-oa",
			"proposalId": "prop-1"
		}`
		var req SaveOtherAssetRequest
		if err := json.Unmarshal([]byte(rawCreate), &req); err != nil {
			t.Fatalf("unmarshal create request failed: %v", err)
		}
		canon, err := req.Canonical()
		if err != nil {
			t.Fatalf("canonical create request failed: %v", err)
		}
		if canon.Payload.Name != "Oak Ridge Holdings LLC" || !slices.Equal(canon.Payload.DocumentRefIDs, []string{"doc-k1", "doc-oa"}) {
			t.Fatalf("unexpected canonical payload: %+v", canon.Payload)
		}
		if !canon.ExpectedRevision.IsEmpty() {
			t.Fatalf("expected empty revision on create, got %q", canon.ExpectedRevision)
		}

		// Verify C0 VersionedEnvelope[OtherAsset] encode + decode parity.
		env := VersionedEnvelope[OtherAsset]{
			SchemaVersion: OtherAssetSchemaVersion,
			Revision:      Revision("1"),
			Status:        EnvelopeStatusActive,
			EffectiveAt:   canon.EffectiveAt,
			RecordedAt:    "2026-03-01T12:00:00Z",
			ActorEntityID: canon.ActorEntityID,
			SourceDocID:   canon.SourceDocID,
			ProposalID:    canon.ProposalID,
			Payload:       canon.Payload,
		}
		encoded, err := EncodeEnvelope(env)
		if err != nil {
			t.Fatalf("EncodeEnvelope failed: %v", err)
		}
		decoded, err := DecodeVersioned[OtherAsset](encoded, OtherAssetSchemaVersion, nil)
		if err != nil {
			t.Fatalf("DecodeVersioned failed: %v", err)
		}
		if decoded.Payload.ID != "llc-1" || decoded.Payload.ValuationUSD == nil || decoded.Payload.ValuationUSD.Cents() != 2500007 {
			t.Fatalf("unexpected decoded envelope payload: %+v", decoded.Payload)
		}
	})

	t.Run("SaveOtherAssetRequest validation errors", func(t *testing.T) {
		var bad SaveOtherAssetRequest
		assertOtherAssetInvalidPointer(t, json.Unmarshal([]byte(`{"payload":{"id":"a1","kind":"note","name":"N"},"effectiveAt":"2026-03-01","expectedRevision":""}`), &bad), "/expectedRevision")
		assertOtherAssetInvalidPointer(t, json.Unmarshal([]byte(`{"payload":{"id":"a1","kind":"note","name":"N"},"effectiveAt":"2026-03-01","actorEntityId":"  "}`), &bad), "/actorEntityId")
		assertOtherAssetInvalidPointer(t, json.Unmarshal([]byte(`{"payload":{"id":"a1","kind":"note","name":"N"},"effectiveAt":"2026-03-01","unknown":true}`), &bad), "/unknown")

		base := SaveOtherAssetRequest{
			Payload:     OtherAsset{ID: "a1", Kind: OtherAssetNote, Name: "Note"},
			EffectiveAt: "2026-03-01",
		}
		r := base
		r.EffectiveAt = "2026-02-29"
		assertOtherAssetInvalidPointer(t, r.Validate(), "/effectiveAt")

		for _, badRev := range []Revision{"0", "01", "-1", "abc"} {
			r = base
			r.ExpectedRevision = badRev
			assertOtherAssetInvalidPointer(t, r.Validate(), "/expectedRevision")
		}

		r = base
		r.SourceDocID = " doc-1"
		assertOtherAssetInvalidPointer(t, r.Validate(), "/sourceDocId")

		r = base
		r.ProposalID = "bad\nprop"
		assertOtherAssetInvalidPointer(t, r.Validate(), "/proposalId")
	})

	t.Run("ListOtherAssetsRequest validation", func(t *testing.T) {
		var req ListOtherAssetsRequest
		if err := json.Unmarshal([]byte(`{}`), &req); err != nil {
			t.Fatalf("empty list request should unmarshal: %v", err)
		}
		if err := req.Validate(); err != nil {
			t.Fatalf("empty list request should validate: %v", err)
		}
		if err := json.Unmarshal([]byte(`{"kind":"crypto_custody"}`), &req); err != nil {
			t.Fatalf("filtered list request should unmarshal: %v", err)
		}
		if err := req.Validate(); err != nil || req.Kind != OtherAssetCryptoCustody {
			t.Fatalf("filtered list request failed: kind=%q err=%v", req.Kind, err)
		}
		assertOtherAssetInvalidPointer(t, json.Unmarshal([]byte(`{"kind":""}`), &req), "/kind")
		assertOtherAssetInvalidPointer(t, json.Unmarshal([]byte(`{"kind":null}`), &req), "/kind")
		assertOtherAssetInvalidPointer(t, json.Unmarshal([]byte(`{"extra":1}`), &req), "/extra")
		assertOtherAssetInvalidPointer(t, ListOtherAssetsRequest{Kind: OtherAssetKind("bogus")}.Validate(), "/kind")
	})

	t.Run("ArchiveOtherAssetRequest validation", func(t *testing.T) {
		var req ArchiveOtherAssetRequest
		raw := `{"id":"boat-1","effectiveAt":"2026-06-15","expectedRevision":"2","actorEntityId":"person-alex"}`
		if err := json.Unmarshal([]byte(raw), &req); err != nil {
			t.Fatalf("archive request unmarshal failed: %v", err)
		}
		if err := req.Validate(); err != nil {
			t.Fatalf("archive request validate failed: %v", err)
		}

		assertOtherAssetInvalidPointer(t, json.Unmarshal([]byte(`{"id":"boat-1","effectiveAt":"2026-06-15"}`), &req), "/expectedRevision")
		assertOtherAssetInvalidPointer(t, json.Unmarshal([]byte(`{"id":"boat-1","effectiveAt":"2026-06-15","expectedRevision":"1","sourceDocId":""}`), &req), "/sourceDocId")
		assertOtherAssetInvalidPointer(t, ArchiveOtherAssetRequest{ID: "BAD", EffectiveAt: "2026-06-15", ExpectedRevision: "1"}.Validate(), "/id")
		assertOtherAssetInvalidPointer(t, ArchiveOtherAssetRequest{ID: "boat-1", EffectiveAt: "2026-13-01", ExpectedRevision: "1"}.Validate(), "/effectiveAt")
		assertOtherAssetInvalidPointer(t, ArchiveOtherAssetRequest{ID: "boat-1", EffectiveAt: "2026-06-15", ExpectedRevision: ""}.Validate(), "/expectedRevision")
		assertOtherAssetInvalidPointer(t, ArchiveOtherAssetRequest{ID: "boat-1", EffectiveAt: "2026-06-15", ExpectedRevision: "0"}.Validate(), "/expectedRevision")
	})
}

func TestSecretMaterialBIP39WordlistIntegrity(t *testing.T) {
	t.Parallel()

	words := strings.Fields(bip39EnglishWordlistRaw)
	if len(words) != 2048 {
		t.Fatalf("expected 2048 BIP-39 English words, got %d", len(words))
	}
	if len(bip39EnglishWordSet) != 2048 {
		t.Fatalf("expected 2048 unique BIP-39 English words in set, got %d", len(bip39EnglishWordSet))
	}
	if !slices.IsSorted(words) {
		t.Fatal("expected embedded BIP-39 wordlist to be sorted")
	}
	sum := sha256.Sum256([]byte(strings.Join(words, "\n") + "\n"))
	got := hex.EncodeToString(sum[:])
	const wantSHA256 = "2f5eed53a4727b4bf8880d8f3f199efc90e58503646d9ff8eff3a2ed3b24dbda"
	if got != wantSHA256 {
		t.Fatalf("embedded BIP-39 English wordlist SHA-256 = %s, want %s", got, wantSHA256)
	}
}

func TestValidateNoSecretMaterialCaseF2(t *testing.T) {
	t.Parallel()

	t.Run("benign custody notes pass", func(t *testing.T) {
		benign := []string{
			"",
			"Ledger Nano X in home safe; steel backup plate in Chase safe deposit box #412 (2-of-3 multisig with estate attorney).",
			"2-of-3 Casa multisig: hardware wallet 1 in home safe, key 2 in bank vault, key 3 held by recovery custodian.",
			"Public watch-only Ethereum address 0x742d35Cc6634C0532925a3b844Bc454e4438f44e for balance reconciliation only.",
			"Watch-only Bitcoin extended public key xpub6CUGRUonZSQ4TWtTMmzXdrXDtypWKiKrhko4egpiMZbpiaQL2jkwSB1icqYh2cfDfVxdx4df189oLKnC5fSwqPfgyP3hooxujYzAu3fDVmz.",
			"Public Nostr npub1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq234567 and age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq234567.",
			"Public certificate header -----BEGIN PUBLIC KEY----- for verification only.",
			"VIN 1HGCM82633A004352; title held in garage fireproof box; spare key with spouse.",
			"Never store your recovery phrase or seed phrase in software; see sealed metal plate in bank safe deposit box.",
			"Short 11-word list is below BIP-39 12-word threshold: abandon ability able about above absent absorb abstract absurd abuse access.",
			"Two short sentences separated by period: abandon ability able about above absent. absorb abstract absurd abuse access accident.",
		}
		for _, note := range benign {
			if err := ValidateNoSecretMaterial("custodyNote", note); err != nil {
				t.Fatalf("expected benign note %q to pass, got %v", note, err)
			}
			// Also verify full SaveOtherAssetRequest succeeds for crypto_custody (Case F-2a).
			req := SaveOtherAssetRequest{
				Payload: OtherAsset{
					ID:          "btc-vault",
					Kind:        OtherAssetCryptoCustody,
					Name:        "Self-Custody BTC",
					CustodyNote: note,
				},
				EffectiveAt: "2026-06-01",
			}
			if err := req.Validate(); err != nil {
				t.Fatalf("Case F-2a benign note %q failed SaveOtherAssetRequest validation: %v", note, err)
			}
		}
	})

	t.Run("Case F-2 secret material rejected with sanitized zero-echo errors", func(t *testing.T) {
		// Synthetic non-real test tokens constructed solely to exercise rejection patterns.
		base58Tail50 := "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqr"  // 50 base58 chars
		base58Tail51 := "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrs" // 51 base58 chars
		hex64 := "4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318"
		nostrKey := "nsec1" + strings.Repeat("q", 58)
		ageKey := "AGE-SECRET-KEY-1" + strings.Repeat("Q", 58)

		bip12 := "abandon ability able about above absent absorb abstract absurd abuse access accident"
		bip15 := bip12 + " account accuse achieve"
		bip18 := bip15 + " acid acoustic acquire"
		bip21 := bip18 + " across act action"
		bip24 := bip21 + " actor actress actual"

		cases := []struct {
			name        string
			input       string
			secretToken string
		}{
			{
				name:        "PEM PKCS8 private key",
				input:       "Stored:\n-----BEGIN " + "PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0\n-----END " + "PRIVATE KEY-----",
				secretToken: "MIIEvQIBADANBgkqhkiG9w0",
			},
			{
				name:        "PEM RSA private key",
				input:       "-----BEGIN RSA " + "PRIVATE KEY-----\nSYNTHETICRSABODY999\n-----END RSA " + "PRIVATE KEY-----",
				secretToken: "SYNTHETICRSABODY999",
			},
			{
				name:        "PEM EC private key",
				input:       "-----BEGIN EC " + "PRIVATE KEY-----\nSYNTHETICECBODY999\n-----END EC " + "PRIVATE KEY-----",
				secretToken: "SYNTHETICECBODY999",
			},
			{
				name:        "PEM OpenSSH private key",
				input:       "-----BEGIN OPENSSH " + "PRIVATE KEY-----\nSYNTHETICSSHBODY999\n-----END OPENSSH " + "PRIVATE KEY-----",
				secretToken: "SYNTHETICSSHBODY999",
			},
			{
				name:        "PGP private key block",
				input:       "-----BEGIN PGP " + "PRIVATE KEY BLOCK-----\nlQOYBGTestKeyBody\n-----END PGP " + "PRIVATE KEY BLOCK-----",
				secretToken: "lQOYBGTestKeyBody",
			},
			{
				name:        "HD xprv key",
				input:       "backup xprv" + base58Tail50 + " end",
				secretToken: "xprv" + base58Tail50,
			},
			{
				name:        "HD yprv key",
				input:       "yprv" + base58Tail50,
				secretToken: "yprv" + base58Tail50,
			},
			{
				name:        "HD zprv key",
				input:       "zprv" + base58Tail50,
				secretToken: "zprv" + base58Tail50,
			},
			{
				name:        "HD tprv key",
				input:       "tprv" + base58Tail50,
				secretToken: "tprv" + base58Tail50,
			},
			{
				name:        "HD Lprv key",
				input:       "Lprv" + base58Tail50,
				secretToken: "Lprv" + base58Tail50,
			},
			{
				name:        "HD Kprv key",
				input:       "Kprv" + base58Tail50,
				secretToken: "Kprv" + base58Tail50,
			},
			{
				name:        "WIF uncompressed 5-prefix key",
				input:       "wallet 5" + base58Tail50,
				secretToken: "5" + base58Tail50,
			},
			{
				name:        "WIF compressed K-prefix key",
				input:       "wallet K" + base58Tail51,
				secretToken: "K" + base58Tail51,
			},
			{
				name:        "WIF compressed L-prefix key",
				input:       "wallet L" + base58Tail51,
				secretToken: "L" + base58Tail51,
			},
			{
				name:        "Nostr nsec1 secret key",
				input:       "nostr " + nostrKey,
				secretToken: nostrKey,
			},
			{
				name:        "age secret key",
				input:       "encrypted with " + ageKey,
				secretToken: ageKey,
			},
			{
				name:        "standalone 64-char hex key",
				input:       "key " + hex64 + " in safe",
				secretToken: hex64,
			},
			{
				name:        "0x-prefixed 64-char hex key",
				input:       "eth (0x" + hex64 + ")",
				secretToken: hex64,
			},
			{
				name:        "0X-prefixed uppercase 64-char hex key",
				input:       "0X" + strings.ToUpper(hex64),
				secretToken: strings.ToUpper(hex64),
			},
			{
				name:        "12-word BIP-39 space separated",
				input:       bip12,
				secretToken: "abandon",
			},
			{
				name:        "12-word BIP-39 comma separated",
				input:       strings.ReplaceAll(bip12, " ", ","),
				secretToken: "accident",
			},
			{
				name:        "12-word BIP-39 comma+space quoted in prose",
				input:       `Vault backup: "` + strings.ReplaceAll(bip12, " ", ", ") + `."`,
				secretToken: "abandon",
			},
			{
				name:        "12-word BIP-39 mixed case and newlines",
				input:       strings.ReplaceAll(strings.ToUpper(bip12), " ", "\n\t"),
				secretToken: "ABANDON",
			},
			{
				name:        "12-word BIP-39 prefixed with colon",
				input:       "backup:" + bip12,
				secretToken: "abandon",
			},
			{
				name:        "15-word BIP-39",
				input:       bip15,
				secretToken: "achieve",
			},
			{
				name:        "18-word BIP-39",
				input:       bip18,
				secretToken: "acquire",
			},
			{
				name:        "21-word BIP-39",
				input:       bip21,
				secretToken: "action",
			},
			{
				name:        "24-word BIP-39",
				input:       bip24,
				secretToken: "actual",
			},
			{
				name:        "explicit seed phrase label",
				input:       "seed phrase: alpha beta gamma delta",
				secretToken: "alpha",
			},
			{
				name:        "explicit recovery phrase label",
				input:       "Recovery Phrase: alpha beta gamma",
				secretToken: "alpha",
			},
			{
				name:        "explicit mnemonic label",
				input:       "mnemonic: secret-words-here",
				secretToken: "secret-words-here",
			},
			{
				name:        "explicit private key label",
				input:       "Private Key: super-secret-token-xyz",
				secretToken: "super-secret-token-xyz",
			},
			{
				name:        "explicit private_key equals label",
				input:       "private_key=super-secret-token-xyz",
				secretToken: "super-secret-token-xyz",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := ValidateNoSecretMaterial("custodyNote", tc.input)
				assertOtherAssetInvalidPointer(t, err, "/custodyNote")
				if strings.Contains(err.Error(), tc.secretToken) {
					t.Fatalf("error echoed secret token %q: %v", tc.secretToken, err)
				}

				// Verify empty field returns ErrInvalidInput with no pointer and zero echo.
				errNoField := ValidateNoSecretMaterial("", tc.input)
				if !errors.Is(errNoField, ErrInvalidInput) {
					t.Fatalf("expected ErrInvalidInput with empty field, got %v", errNoField)
				}
				if ptr, ok := InputPointer(errNoField); ok {
					t.Fatalf("expected no pointer with empty field, got %q", ptr)
				}
				if strings.Contains(errNoField.Error(), tc.secretToken) {
					t.Fatalf("empty-field error echoed secret token %q: %v", tc.secretToken, errNoField)
				}

				// Verify SaveOtherAssetRequest rejects secret in /payload/custodyNote.
				saveCustody := SaveOtherAssetRequest{
					Payload: OtherAsset{
						ID:          "btc-1",
						Kind:        OtherAssetCryptoCustody,
						Name:        "Hardware Vault",
						CustodyNote: tc.input,
					},
					EffectiveAt: "2026-06-01",
				}
				errSave := saveCustody.Validate()
				assertOtherAssetInvalidPointer(t, errSave, "/payload/custodyNote")
				if strings.Contains(errSave.Error(), tc.secretToken) {
					t.Fatalf("SaveOtherAssetRequest custodyNote error echoed secret token %q: %v", tc.secretToken, errSave)
				}

				// Verify secret in /payload/name is also rejected across non-crypto kinds (single-line inputs <= 160 bytes).
				if !strings.ContainsAny(tc.input, "\n\t") && len(tc.input) <= otherAssetMaxNameBytes {
					saveName := SaveOtherAssetRequest{
						Payload: OtherAsset{
							ID:   "llc-1",
							Kind: OtherAssetPrivateBusiness,
							Name: tc.input,
						},
						EffectiveAt: "2026-06-01",
					}
					errName := saveName.Validate()
					assertOtherAssetInvalidPointer(t, errName, "/payload/name")
					if strings.Contains(errName.Error(), tc.secretToken) {
						t.Fatalf("SaveOtherAssetRequest name error echoed secret token %q: %v", tc.secretToken, errName)
					}
				}
			})
		}
	})
}

func assertOtherAssetInvalidPointer(t *testing.T, err error, wantPointer string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ErrInvalidInput at %q, got nil", wantPointer)
	}
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput at %q, got %v", wantPointer, err)
	}
	gotPtr, ok := InputPointer(err)
	if !ok || gotPtr != wantPointer {
		t.Fatalf("got pointer %q (ok=%v), want %q (err=%v)", gotPtr, ok, wantPointer, err)
	}
}
