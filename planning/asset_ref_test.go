package planning

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

func TestAssetRefAllPrefixesAndRoundTrip(t *testing.T) {
	cases := []struct {
		kind        AssetRefKind
		id          string
		wantRef     AssetRef
		wantAsset   bool
		wantNative  bool
		wantDeclare bool
	}{
		{AssetRefAccount, "vanguard-401k", "account:vanguard-401k", true, true, false},
		{AssetRefAccount, "A:B 1", "account:A%3AB%201", true, true, false},
		{AssetRefProperty, "home.main_1~v2", "property:home.main_1~v2", true, true, false},
		{AssetRefPolicy, "term life/2026", "policy:term%20life%2F2026", true, false, true},
		{AssetRefGrant, "rsu-2026", "grant:rsu-2026", true, true, false},
		{AssetRefOther, "safe+box#1", "other:safe%2Bbox%231", true, false, true},
		{AssetRefEntity, "alex", "entity:alex", false, false, false},
		{AssetRefDoc, "deed 2026:v1", "doc:deed%202026%3Av1", false, false, false},
		// Single-decode invariant: literal percent sequences must survive lossless round-trip.
		{AssetRefAccount, "A%20B", "account:A%2520B", true, true, false},
		{AssetRefAccount, "100%", "account:100%25", true, true, false},
		// Multi-byte UTF-8 IDs encode as uppercase %HH UTF-8 bytes.
		{AssetRefEntity, "Jos\u00e9", "entity:Jos%C3%A9", false, false, false},
		{AssetRefOther, "\u5bb6/home", "other:%E5%AE%B6%2Fhome", true, false, true},
		// All RFC 3986 unreserved characters remain literal.
		{AssetRefAccount, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~", "account:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~", true, true, false},
	}

	for _, tc := range cases {
		if !tc.kind.IsValid() {
			t.Fatalf("expected kind %q to be valid", tc.kind)
		}
		if tc.kind.IsAsset() != tc.wantAsset {
			t.Fatalf("kind %q IsAsset() = %v, want %v", tc.kind, tc.kind.IsAsset(), tc.wantAsset)
		}
		if tc.kind.IsNativeAsset() != tc.wantNative {
			t.Fatalf("kind %q IsNativeAsset() = %v, want %v", tc.kind, tc.kind.IsNativeAsset(), tc.wantNative)
		}
		if tc.kind.IsDeclaredAsset() != tc.wantDeclare {
			t.Fatalf("kind %q IsDeclaredAsset() = %v, want %v", tc.kind, tc.kind.IsDeclaredAsset(), tc.wantDeclare)
		}

		ref, err := FormatAssetRef(tc.kind, tc.id)
		if err != nil {
			t.Fatalf("FormatAssetRef(%q, %q) failed: %v", tc.kind, tc.id, err)
		}
		if ref != tc.wantRef {
			t.Fatalf("FormatAssetRef(%q, %q) = %q, want %q", tc.kind, tc.id, ref, tc.wantRef)
		}

		parsed, err := ParseAssetRef(string(ref))
		if err != nil {
			t.Fatalf("ParseAssetRef(%q) failed: %v", ref, err)
		}
		if parsed != tc.wantRef {
			t.Fatalf("ParseAssetRef(%q) = %q, want %q", ref, parsed, tc.wantRef)
		}

		gotKind, gotID, err := parsed.Split()
		if err != nil {
			t.Fatalf("Split(%q) failed: %v", parsed, err)
		}
		if gotKind != tc.kind || gotID != tc.id {
			t.Fatalf("Split(%q) = (%q, %q), want (%q, %q)", parsed, gotKind, gotID, tc.kind, tc.id)
		}
		if parsed.Kind() != tc.kind {
			t.Fatalf("Kind(%q) = %q, want %q", parsed, parsed.Kind(), tc.kind)
		}
		idVal, err := parsed.ID()
		if err != nil || idVal != tc.id {
			t.Fatalf("ID(%q) = (%q, %v), want (%q, nil)", parsed, idVal, err, tc.id)
		}
		if !parsed.IsValid() {
			t.Fatalf("IsValid(%q) = false, want true", parsed)
		}

		// JSON round-trip.
		wire, err := json.Marshal(parsed)
		if err != nil {
			t.Fatalf("json.Marshal(%q) failed: %v", parsed, err)
		}
		var roundTripped AssetRef
		if err := json.Unmarshal(wire, &roundTripped); err != nil {
			t.Fatalf("json.Unmarshal(%s) failed: %v", wire, err)
		}
		if !roundTripped.Equal(parsed) {
			t.Fatalf("JSON round-trip %q != %q", roundTripped, parsed)
		}
	}
}

func TestAssetRefDecodesExactlyOnce(t *testing.T) {
	ref, err := ParseAssetRef("account:A%2520B")
	if err != nil {
		t.Fatalf("ParseAssetRef failed: %v", err)
	}
	id, err := ref.ID()
	if err != nil {
		t.Fatalf("ID() failed: %v", err)
	}
	if id != "A%20B" {
		t.Fatalf("expected single decode to %q, got %q", "A%20B", id)
	}
	reformatted, err := FormatAssetRef(AssetRefAccount, id)
	if err != nil {
		t.Fatalf("FormatAssetRef failed: %v", err)
	}
	if reformatted != ref {
		t.Fatalf("reformatted = %q, want %q", reformatted, ref)
	}
}

func TestAssetRefRejectsInvalidInputs(t *testing.T) {
	invalidFormat := []struct {
		name string
		kind AssetRefKind
		id   string
	}{
		{"empty_kind", "", "alex"},
		{"unknown_kind", "loan", "mortgage-1"},
		{"uppercase_kind", "Account", "vanguard"},
		{"empty_id", AssetRefAccount, ""},
		{"whitespace_only_id", AssetRefAccount, "   "},
		{"leading_space", AssetRefAccount, " A"},
		{"trailing_space", AssetRefAccount, "A "},
		{"leading_nbsp", AssetRefAccount, "\u00a0A"},
		{"trailing_nbsp", AssetRefAccount, "A\u00a0"},
		{"nul_control", AssetRefAccount, "a\x00b"},
		{"newline_control", AssetRefAccount, "a\nb"},
		{"cr_control", AssetRefAccount, "a\rb"},
		{"tab_control", AssetRefAccount, "a\tb"},
		{"del_control", AssetRefAccount, "a\x7fb"},
		{"c1_nel_control", AssetRefAccount, "a\u0085b"},
		{"invalid_utf8_ff", AssetRefAccount, string([]byte{0xff, 0xfe})},
		{"invalid_utf8_mid", AssetRefAccount, "a\x80b"},
	}

	for _, tc := range invalidFormat {
		t.Run("format/"+tc.name, func(t *testing.T) {
			if _, err := FormatAssetRef(tc.kind, tc.id); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("FormatAssetRef(%q, %q) err = %v, want ErrInvalidInput", tc.kind, tc.id, err)
			}
		})
	}

	invalidParse := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"missing_colon", "account"},
		{"missing_id", "account:"},
		{"missing_prefix", ":abc"},
		{"unknown_prefix", "loan:abc"},
		{"uppercase_prefix", "Account:abc"},
		{"allcaps_prefix", "ACCOUNT:abc"},
		{"leading_space_prefix", " account:abc"},
		{"extra_raw_colon", "account:A:B"},
		{"double_colon", "account::abc"},
		{"trailing_colon", "account:abc:"},
		{"raw_space", "account:A B"},
		{"raw_slash", "account:A/B"},
		{"raw_plus", "account:A+B"},
		{"raw_utf8_non_ascii", "entity:Jos\u00e9"},
		{"raw_invalid_utf8", "account:a\xffb"},
		{"escaped_unreserved_A", "account:%41"},
		{"escaped_unreserved_a", "account:%61"},
		{"escaped_unreserved_0", "account:%30"},
		{"escaped_unreserved_dash", "account:%2D"},
		{"escaped_unreserved_dot", "account:%2E"},
		{"escaped_unreserved_underscore", "account:%5F"},
		{"escaped_unreserved_tilde", "account:%7E"},
		{"lowercase_hex_colon", "account:A%3aB"},
		{"lowercase_hex_utf8", "entity:Jos%c3%a9"},
		{"truncated_percent", "account:A%"},
		{"truncated_percent_one_digit", "account:A%2"},
		{"invalid_hex_digit", "account:A%2G"},
		{"double_percent_unencoded", "account:A%%20"},
		{"encoded_leading_space", "account:%20A"},
		{"encoded_trailing_space", "account:A%20"},
		{"encoded_only_space", "account:%20"},
		{"encoded_leading_nbsp", "account:%C2%A0A"},
		{"encoded_nul", "account:a%00b"},
		{"encoded_lf", "account:a%0Ab"},
		{"encoded_tab", "account:a%09b"},
		{"encoded_del", "account:a%7Fb"},
		{"encoded_c1_control", "account:a%C2%85b"},
		{"encoded_invalid_utf8_ff", "account:%FF"},
		{"encoded_invalid_utf8_seq", "account:%C3%28"},
		{"encoded_overlong_utf8", "account:%E0%80%AF"},
	}

	for _, tc := range invalidParse {
		t.Run("parse/"+tc.name, func(t *testing.T) {
			if _, err := ParseAssetRef(tc.raw); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("ParseAssetRef(%q) err = %v, want ErrInvalidInput", tc.raw, err)
			}
			ref := AssetRef(tc.raw)
			if ref.IsValid() {
				t.Fatalf("AssetRef(%q).IsValid() = true, want false", tc.raw)
			}
			if ref.Kind() != "" {
				t.Fatalf("AssetRef(%q).Kind() = %q, want empty", tc.raw, ref.Kind())
			}
			if _, err := json.Marshal(ref); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("json.Marshal(AssetRef(%q)) err = %v, want ErrInvalidInput", tc.raw, err)
			}
		})
	}
}

func TestAssetRefJSONErrorsAndOrdering(t *testing.T) {
	badJSON := []string{
		`null`,
		`123`,
		`true`,
		`{}`,
		`[]`,
		`""`,
		`"account:A:B"`,
		`"account:A%3aB"`,
		`"account:A\u003aB"`,
		`"loan:1"`,
	}
	for _, raw := range badJSON {
		var r AssetRef
		if err := json.Unmarshal([]byte(raw), &r); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("json.Unmarshal(%s) err = %v, want ErrInvalidInput", raw, err)
		}
	}

	// Equality and canonical ordering.
	a, _ := FormatAssetRef(AssetRefAccount, "A:B 1")
	b, _ := ParseAssetRef("account:A%3AB%201")
	if !a.Equal(b) {
		t.Fatalf("expected %q.Equal(%q) to be true", a, b)
	}
	if AssetRef("account:A:B").Equal(AssetRef("account:A:B")) {
		t.Fatalf("invalid AssetRefs must never compare equal")
	}

	refs := []AssetRef{
		"property:home",
		"account:b",
		"entity:alex",
		"account:A%3AB%201",
		"doc:trust",
	}
	SortAssetRefs(refs)
	want := []AssetRef{
		"account:A%3AB%201",
		"account:b",
		"doc:trust",
		"entity:alex",
		"property:home",
	}
	if !slices.Equal(refs, want) {
		t.Fatalf("SortAssetRefs = %v, want %v", refs, want)
	}
}
