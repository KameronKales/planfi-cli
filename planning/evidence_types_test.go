package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"math"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

func evidenceIntPtr(v int) *int       { return &v }
func evidenceInt64Ptr(v int64) *int64 { return &v }
func evidenceBoolPtr(v bool) *bool    { return &v }
func evidenceStrPtr(v string) *string { return &v }

const testEvidenceSHA256A = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const testEvidenceSHA256B = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func TestEvidenceTargetRef(t *testing.T) {
	allKinds := []struct {
		kind         EvidenceTargetKind
		rawID        string
		wantEncoded  string
		isAsset      bool
		isSource     bool
		humanApprove bool
	}{
		{EvidenceTargetBank, "checking-1", "bank:checking-1", false, true, false},
		{EvidenceTargetCard, "sapphire:2026", "card:sapphire%3A2026", false, true, false},
		{EvidenceTargetAccount, "vanguard taxable", "account:vanguard%20taxable", true, true, false},
		{EvidenceTargetLoan, "mortgage/1", "loan:mortgage%2F1", false, true, false},
		{EvidenceTargetProperty, "home-main", "property:home-main", true, true, false},
		{EvidenceTargetOther, "art 100%", "other:art%20100%25", true, true, false},
		{EvidenceTargetGrant, "rsu-2026", "grant:rsu-2026", true, true, false},
		{EvidenceTargetEntity, "entity-alex", "entity:entity-alex", true, true, false},
		{EvidenceTargetPolicy, "term-20y", "policy:term-20y", true, false, true},
		{EvidenceTargetInstrument, "trust-family", "instrument:trust-family", false, false, true},
		{EvidenceTargetOwnership, "account:vanguard", "ownership:account%3Avanguard", false, false, true},
		{EvidenceTargetMandate, "household-ips", "mandate:household-ips", false, false, true},
		{EvidenceTargetDoc, "doc-1040-2025", "doc:doc-1040-2025", true, false, false},
		{EvidenceTargetTax, "2025/entity-alex", "tax:2025%2Fentity-alex", false, false, true},
		{EvidenceTargetScenario, "base-retire", "scenario:base-retire", false, false, false},
	}

	if len(allKinds) != 15 {
		t.Fatalf("expected 15 EvidenceTargetKind cases, got %d", len(allKinds))
	}

	for _, tc := range allKinds {
		if !tc.kind.IsValid() {
			t.Fatalf("kind %q should be valid", tc.kind)
		}
		if tc.kind.RequiresHumanApproval() != tc.humanApprove {
			t.Fatalf("kind %q RequiresHumanApproval() = %v, want %v", tc.kind, tc.kind.RequiresHumanApproval(), tc.humanApprove)
		}
		ref, err := FormatEvidenceTargetRef(tc.kind, tc.rawID)
		if err != nil {
			t.Fatalf("FormatEvidenceTargetRef(%q, %q): %v", tc.kind, tc.rawID, err)
		}
		if ref.String() != tc.wantEncoded {
			t.Fatalf("FormatEvidenceTargetRef(%q, %q) = %q, want %q", tc.kind, tc.rawID, ref, tc.wantEncoded)
		}
		parsed, err := ParseEvidenceTargetRef(ref.String())
		if err != nil {
			t.Fatalf("ParseEvidenceTargetRef(%q): %v", ref, err)
		}
		if !parsed.Equal(ref) || !parsed.IsValid() {
			t.Fatalf("parsed ref %q does not equal %q", parsed, ref)
		}
		gotKind, gotID, err := parsed.Split()
		if err != nil || gotKind != tc.kind || gotID != tc.rawID {
			t.Fatalf("Split(%q) = (%q, %q, %v), want (%q, %q, nil)", parsed, gotKind, gotID, err, tc.kind, tc.rawID)
		}

		// JSON round-trip.
		rawJSON, err := json.Marshal(ref)
		if err != nil {
			t.Fatalf("Marshal(%q): %v", ref, err)
		}
		var decoded EvidenceTargetRef
		if err := json.Unmarshal(rawJSON, &decoded); err != nil {
			t.Fatalf("Unmarshal(%s): %v", rawJSON, err)
		}
		if decoded != ref {
			t.Fatalf("JSON round-trip = %q, want %q", decoded, ref)
		}

		// AssetRef lossless round-trip parity.
		assetRef, okAsset := ref.AssetRef()
		if okAsset != tc.isAsset {
			t.Fatalf("ref %q AssetRef() ok = %v, want %v", ref, okAsset, tc.isAsset)
		}
		if tc.isAsset {
			assetKind, ok := tc.kind.ToAssetRefKind()
			if !ok {
				t.Fatalf("kind %q ToAssetRefKind() failed", tc.kind)
			}
			formattedAsset, err := FormatAssetRef(assetKind, tc.rawID)
			if err != nil {
				t.Fatalf("FormatAssetRef(%q, %q): %v", assetKind, tc.rawID, err)
			}
			if string(formattedAsset) != string(ref) || assetRef != formattedAsset {
				t.Fatalf("AssetRef byte mismatch: EvidenceTargetRef=%q AssetRef=%q", ref, formattedAsset)
			}
			back, err := EvidenceTargetFromAssetRef(formattedAsset)
			if err != nil || back != ref {
				t.Fatalf("EvidenceTargetFromAssetRef(%q) = (%q, %v), want (%q, nil)", formattedAsset, back, err, ref)
			}
		}

		// SourceTargetRef lossless round-trip parity.
		sourceRef, okSource := SourceTargetFromEvidenceTarget(ref)
		if okSource != tc.isSource {
			t.Fatalf("SourceTargetFromEvidenceTarget(%q) ok = %v, want %v", ref, okSource, tc.isSource)
		}
		if tc.isSource {
			srcKind, ok := tc.kind.ToSourceTargetKind()
			if !ok {
				t.Fatalf("kind %q ToSourceTargetKind() failed", tc.kind)
			}
			formattedSrc, err := FormatSourceTargetRef(srcKind, tc.rawID)
			if err != nil {
				t.Fatalf("FormatSourceTargetRef(%q, %q): %v", srcKind, tc.rawID, err)
			}
			if string(formattedSrc) != string(ref) || sourceRef != formattedSrc {
				t.Fatalf("SourceTargetRef byte mismatch: EvidenceTargetRef=%q SourceTargetRef=%q", ref, formattedSrc)
			}
			back, err := EvidenceTargetFromSourceTargetRef(formattedSrc)
			if err != nil || back != ref {
				t.Fatalf("EvidenceTargetFromSourceTargetRef(%q) = (%q, %v), want (%q, nil)", formattedSrc, back, err, ref)
			}
		}
	}

	// Tax target year-only & boundary years.
	for _, validTax := range []struct {
		raw        string
		wantYear   int
		wantEntity string
	}{
		{"tax:1900", 1900, ""},
		{"tax:2025", 2025, ""},
		{"tax:2200", 2200, ""},
		{"tax:2025%2Fentity-alex", 2025, "entity-alex"},
	} {
		ref, err := ParseEvidenceTargetRef(validTax.raw)
		if err != nil {
			t.Fatalf("ParseEvidenceTargetRef(%q): %v", validTax.raw, err)
		}
		id, err := ref.ID()
		if err != nil {
			t.Fatalf("ref.ID(%q): %v", validTax.raw, err)
		}
		yr, ent, err := ParseTaxEvidenceTargetID(id)
		if err != nil || yr != validTax.wantYear || ent != validTax.wantEntity {
			t.Fatalf("ParseTaxEvidenceTargetID(%q) = (%d, %q, %v), want (%d, %q, nil)", id, yr, ent, err, validTax.wantYear, validTax.wantEntity)
		}
	}

	// Malformed refs must fail closed with ErrInvalidInput.
	invalidRefs := []string{
		"",
		"account",
		":abc",
		"unknown:abc",
		"Account:abc",
		"account:",
		"account:a:b",
		"account:%61",
		"account:a%2fb",
		"account:a%2",
		"account:a b",
		"account:%20abc",
		"account:abc%00",
		"tax:1899",
		"tax:2201",
		"tax:202",
		"tax:02025",
		"tax:abcd",
		"tax:2025/entity-alex",
		"tax:2025%2F",
		"tax:2025%2Fa%2Fb",
	}
	for _, bad := range invalidRefs {
		if _, err := ParseEvidenceTargetRef(bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("ParseEvidenceTargetRef(%q) err = %v, want ErrInvalidInput", bad, err)
		}
	}

	if _, err := FormatEvidenceTargetRef(EvidenceTargetKind("bogus"), "id-1"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("FormatEvidenceTargetRef invalid kind err = %v, want ErrInvalidInput", err)
	}
	if _, err := FormatEvidenceTargetRef(EvidenceTargetAccount, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("FormatEvidenceTargetRef empty ID err = %v, want ErrInvalidInput", err)
	}
	if _, err := FormatEvidenceTargetRef(EvidenceTargetTax, "1899"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("FormatEvidenceTargetRef out-of-range tax year err = %v, want ErrInvalidInput", err)
	}
}

func TestEvidenceFieldPath(t *testing.T) {
	validPaths := []string{
		"/a",
		"/coverageAmount",
		"/interestRateBps",
		"/primaryBeneficiaries/0/shareBps",
		"/adjustedGrossIncome",
		"/a~0b/c~1d",
		"/" + strings.Repeat("x", EvidenceMaxFieldPathBytes-1),
	}
	for _, p := range validPaths {
		if err := ValidateEvidenceFieldPath(p); err != nil {
			t.Fatalf("ValidateEvidenceFieldPath(%q) unexpected error: %v", p, err)
		}
	}

	invalidPaths := []string{
		"",
		"/",
		"coverageAmount",
		"//coverageAmount",
		"/coverageAmount/",
		"/a//b",
		"/a~2b",
		"/a~",
		" /coverageAmount",
		"/coverageAmount ",
		"/coverage\nAmount",
		"/coverage\x00Amount",
		"/" + strings.Repeat("x", EvidenceMaxFieldPathBytes),
		string([]byte{'/', 0xff, 0xfe}),
	}
	for _, p := range invalidPaths {
		if err := ValidateEvidenceFieldPath(p); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("ValidateEvidenceFieldPath(%q) err = %v, want ErrInvalidInput", p, err)
		}
	}
}

func TestEvidenceValue(t *testing.T) {
	usd1 := USDFromCents(14238743)
	usd2 := USDFromCents(14238742)
	usdZero := USDFromCents(0)
	usdNeg := USDFromCents(-1)
	eurVal := CurrencyAmount{Currency: "EUR", Amount: "1234.5"}
	jpyVal := CurrencyAmount{Currency: "JPY", Amount: "500"}

	cases := []struct {
		name          string
		val           EvidenceValue
		wantCanonical string
	}{
		{"usd_positive", EvidenceValue{Kind: EvidenceValueUSD, USD: &usd1}, "usd:14238743"},
		{"usd_zero", EvidenceValue{Kind: EvidenceValueUSD, USD: &usdZero}, "usd:0"},
		{"usd_negative_cent", EvidenceValue{Kind: EvidenceValueUSD, USD: &usdNeg}, "usd:-1"},
		{"currency_eur", EvidenceValue{Kind: EvidenceValueCurrencyAmount, CurrencyAmount: &eurVal}, "currency:EUR:123450"},
		{"currency_jpy", EvidenceValue{Kind: EvidenceValueCurrencyAmount, CurrencyAmount: &jpyVal}, "currency:JPY:500"},
		{"bps_612", EvidenceValue{Kind: EvidenceValueBps, Bps: evidenceIntPtr(612)}, "bps:612"},
		{"bps_zero", EvidenceValue{Kind: EvidenceValueBps, Bps: evidenceIntPtr(0)}, "bps:0"},
		{"date", EvidenceValue{Kind: EvidenceValueDate, Date: "2026-06-30"}, "date:2026-06-30"},
		{"integer", EvidenceValue{Kind: EvidenceValueInteger, Integer: evidenceInt64Ptr(-42)}, "int:-42"},
		{"boolean_true", EvidenceValue{Kind: EvidenceValueBoolean, Boolean: evidenceBoolPtr(true)}, "bool:true"},
		{"boolean_false", EvidenceValue{Kind: EvidenceValueBoolean, Boolean: evidenceBoolPtr(false)}, "bool:false"},
		{"string_trimmed", EvidenceValue{Kind: EvidenceValueString, String: evidenceStrPtr("  MFJ  ")}, "str:MFJ"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.val.CanonicalValue()
			if err != nil {
				t.Fatalf("CanonicalValue(): %v", err)
			}
			if got != tc.wantCanonical {
				t.Fatalf("CanonicalValue() = %q, want %q", got, tc.wantCanonical)
			}
			raw, err := json.Marshal(tc.val)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			var decoded EvidenceValue
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("Unmarshal(%s): %v", raw, err)
			}
			gotAfter, err := decoded.CanonicalValue()
			if err != nil || gotAfter != tc.wantCanonical {
				t.Fatalf("round-trip CanonicalValue() = (%q, %v), want %q", gotAfter, err, tc.wantCanonical)
			}
		})
	}

	// Exactly-one typed field & unknown-field rejections.
	badJSONs := []string{
		`{"kind":"usd"}`,
		`{"kind":"usd","usd":{"currency":"USD","amount":"10.00"},"bps":100}`,
		`{"kind":"currency_amount","currencyAmount":{"currency":"EUR","amount":"10.00","attachment":"base64"}}`,
		`{"kind":"bps","bps":612,"integer":612}`,
		`{"kind":"date","date":"2026-02-30"}`,
		`{"kind":"date","date":""}`,
		`{"kind":"integer"}`,
		`{"kind":"boolean"}`,
		`{"kind":"string","string":"   "}`,
		`{"kind":"usd","usd":{"currency":"USD","amount":"10.00"},"rawBytes":"AAAA"}`,
		`{"kind":"float","usd":{"currency":"USD","amount":"10.00"}}`,
	}
	for _, raw := range badJSONs {
		var v EvidenceValue
		if err := json.Unmarshal([]byte(raw), &v); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("Unmarshal(%s) err = %v, want ErrInvalidInput", raw, err)
		}
	}

	// Exact-cent disagreement deltas (Case 2: 1-cent boundary $142,387.43 vs $142,387.42).
	deltaUSD, ok, err := EvidenceUSDDisagreementDelta(
		EvidenceValue{Kind: EvidenceValueUSD, USD: &usd1},
		EvidenceValue{Kind: EvidenceValueUSD, USD: &usd2},
	)
	if err != nil || !ok || deltaUSD.Cents() != 1 || deltaUSD.String() != "0.01" {
		t.Fatalf("1-cent delta = (%s, %v, %v), want (0.01, true, nil)", deltaUSD, ok, err)
	}

	sliceDeltaUSD, ok, err := EvidenceSliceUSDDisagreementDelta([]EvidenceValue{
		{Kind: EvidenceValueUSD, USD: &usd1},
		{Kind: EvidenceValueUSD, USD: &usd2},
		{Kind: EvidenceValueUSD, USD: &usdZero},
	})
	if err != nil || !ok || sliceDeltaUSD == nil || sliceDeltaUSD.Cents() != 14238743 {
		t.Fatalf("slice USD delta = (%v, %v, %v), want 14238743 cents", sliceDeltaUSD, ok, err)
	}

	// Overflow-safe check on extreme int64 USD spread.
	maxUSD := USDFromCents(math.MaxInt64)
	minUSD := USDFromCents(math.MinInt64)
	if _, _, err := EvidenceUSDDisagreementDelta(
		EvidenceValue{Kind: EvidenceValueUSD, USD: &maxUSD},
		EvidenceValue{Kind: EvidenceValueUSD, USD: &minUSD},
	); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("overflow USD delta err = %v, want ErrInvalidInput", err)
	}

	// Exact-bps disagreement deltas (Case 2: 5000 vs 10000; Case 3: 612 vs 6125).
	deltaBps, ok, err := EvidenceBpsDisagreementDelta(
		EvidenceValue{Kind: EvidenceValueBps, Bps: evidenceIntPtr(612)},
		EvidenceValue{Kind: EvidenceValueBps, Bps: evidenceIntPtr(6125)},
	)
	if err != nil || !ok || deltaBps != 5513 {
		t.Fatalf("bps delta = (%d, %v, %v), want (5513, true, nil)", deltaBps, ok, err)
	}

	sliceDeltaBps, ok, err := EvidenceSliceBpsDisagreementDelta([]EvidenceValue{
		{Kind: EvidenceValueBps, Bps: evidenceIntPtr(5000)},
		{Kind: EvidenceValueBps, Bps: evidenceIntPtr(10000)},
		{Kind: EvidenceValueBps, Bps: evidenceIntPtr(7500)},
	})
	if err != nil || !ok || sliceDeltaBps == nil || *sliceDeltaBps != 5000 {
		t.Fatalf("slice bps delta = (%v, %v, %v), want 5000", sliceDeltaBps, ok, err)
	}

	// Non-matching kinds return ok=false cleanly.
	if _, ok, err := EvidenceUSDDisagreementDelta(
		EvidenceValue{Kind: EvidenceValueUSD, USD: &usd1},
		EvidenceValue{Kind: EvidenceValueBps, Bps: evidenceIntPtr(100)},
	); err != nil || ok {
		t.Fatalf("mismatched kind USD delta = (%v, %v), want (false, nil)", ok, err)
	}
	if _, ok, err := EvidenceBpsDisagreementDelta(
		EvidenceValue{Kind: EvidenceValueBps, Bps: evidenceIntPtr(100)},
		EvidenceValue{Kind: EvidenceValueDate, Date: "2026-06-30"},
	); err != nil || ok {
		t.Fatalf("mismatched kind bps delta = (%v, %v), want (false, nil)", ok, err)
	}
}

func TestEvidenceDigest(t *testing.T) {
	amt := USDFromCents(150000000)
	base := EvidenceRef{
		ID:                 "ev-policy-cov-1",
		TargetRef:          EvidenceTargetRef("policy:term-20y"),
		FieldPath:          "/coverageAmount",
		Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
		DocumentRefID:      "doc-policy-2026",
		DocumentSHA256:     testEvidenceSHA256A,
		Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T14:00:00Z",
		ExtractionMethod:   EvidenceMethodLLMExtraction,
		QualityState:       EvidenceQualityUnverifiedExtraction,
		VerificationStatus: EvidenceVerificationUnverified,
		ModelConfidenceBps: evidenceIntPtr(10000),
		RelatedRevisions: []EvidenceRelatedRevision{
			{TargetRef: AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{"term-20y"}}, Revision: "2"},
			{TargetRef: AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-policy-2026"}}, Revision: "1"},
		},
	}

	canon1, err := base.Canonical()
	if err != nil {
		t.Fatalf("Canonical(): %v", err)
	}
	if !isLowerHex64(canon1.EvidenceDigest) {
		t.Fatalf("EvidenceDigest %q is not 64-char lowercase hex", canon1.EvidenceDigest)
	}

	// Swapping modelConfidenceBps, verification metadata, notes, and RelatedRevisions order MUST produce an identical digest.
	variant := base
	variant.ModelConfidenceBps = evidenceIntPtr(5500)
	variant.QualityState = EvidenceQualityAuthoritativeObserved
	variant.VerificationStatus = EvidenceVerificationVerified
	variant.VerifiedByEntityID = "entity-alex"
	variant.VerifiedAt = "2026-07-01T09:00:00Z"
	variant.Notes = "verified against declarations page"
	variant.ObservedAt = "2026-06-30T14:00:00.000Z"
	variant.RelatedRevisions = []EvidenceRelatedRevision{
		base.RelatedRevisions[1],
		base.RelatedRevisions[0],
	}
	canon2, err := variant.Canonical()
	if err != nil {
		t.Fatalf("variant.Canonical(): %v", err)
	}
	if canon2.EvidenceDigest != canon1.EvidenceDigest {
		t.Fatalf("EvidenceDigest drifted on advisory/order change: %q != %q", canon2.EvidenceDigest, canon1.EvidenceDigest)
	}
	// RelatedRevisions must be deterministically sorted.
	if canon1.RelatedRevisions[0].TargetRef.Domain != "document-ref" || canon2.RelatedRevisions[0].TargetRef.Domain != "document-ref" {
		t.Fatalf("RelatedRevisions not sorted canonically: %+v", canon1.RelatedRevisions)
	}

	// Changing value by 1 cent MUST change EvidenceDigest.
	amtPlus1 := USDFromCents(150000001)
	changed := base
	changed.Value = EvidenceValue{Kind: EvidenceValueUSD, USD: &amtPlus1}
	canon3, err := changed.Canonical()
	if err != nil {
		t.Fatalf("changed.Canonical(): %v", err)
	}
	if canon3.EvidenceDigest == canon1.EvidenceDigest {
		t.Fatalf("EvidenceDigest failed to change on 1-cent value difference")
	}

	// ExtractionIntake ContentDigest: invariant to slice order, JSON key order, and modelConfidenceBps.
	prem := USDFromCents(142575)
	reqA := IntakeDocumentExtractionRequest{
		ID:               "intake-policy-1",
		DocumentRefID:    "doc-policy-2026",
		DocumentProfile:  ExtractionProfileInsurancePolicy,
		ExtractionMethod: EvidenceMethodLLMExtraction,
		ExtractionAgent:  "external-ocr-v1",
		Completeness:     IntakeCompletenessPartial,
		ObservedAt:       "2026-06-30T14:00:00Z",
		Facts: []ExtractedFieldFact{
			{
				TargetRef:          EvidenceTargetRef("policy:term-20y"),
				FieldPath:          "/coverageAmount",
				Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
				EffectiveDate:      "2026-06-30",
				Locator:            EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
				ModelConfidenceBps: evidenceIntPtr(10000),
			},
			{
				TargetRef:          EvidenceTargetRef("policy:term-20y"),
				FieldPath:          "/annualPremium",
				Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &prem},
				EffectiveDate:      "2026-06-30",
				Locator:            EvidenceLocator{PageStart: evidenceIntPtr(1), Section: "Declarations"},
				ModelConfidenceBps: evidenceIntPtr(9900),
			},
		},
		UnextractedFields: []string{"/expiresOn", "/beneficiaries"},
		ProposedChanges: &ExtractionStagedProposal{
			ID:          "prop-policy-1",
			Title:       "Stage declarations update",
			ProposedBy:  "external-ocr-v1",
			EffectiveAt: "2026-06-30",
			Operations: []ChangeProposalOperation{
				{
					Op:        ChangeProposalOpSaveInsurancePolicy,
					TargetRef: AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{"term-20y"}},
					Payload:   json.RawMessage(`{"b":2,"a":1}`),
				},
			},
		},
	}

	reqB := reqA
	reqB.Facts = []ExtractedFieldFact{
		{
			TargetRef:          reqA.Facts[1].TargetRef,
			FieldPath:          reqA.Facts[1].FieldPath,
			Value:              reqA.Facts[1].Value,
			EffectiveDate:      reqA.Facts[1].EffectiveDate,
			Locator:            reqA.Facts[1].Locator,
			ModelConfidenceBps: evidenceIntPtr(1200),
		},
		{
			TargetRef:          reqA.Facts[0].TargetRef,
			FieldPath:          reqA.Facts[0].FieldPath,
			Value:              reqA.Facts[0].Value,
			EffectiveDate:      reqA.Facts[0].EffectiveDate,
			Locator:            reqA.Facts[0].Locator,
			ModelConfidenceBps: nil,
		},
	}
	reqB.UnextractedFields = []string{"/beneficiaries", "/expiresOn"}
	reqB.ProposedChanges = &ExtractionStagedProposal{
		ID:          "prop-policy-1",
		Title:       "Stage declarations update",
		ProposedBy:  "external-ocr-v1",
		EffectiveAt: "2026-06-30",
		Operations: []ChangeProposalOperation{
			{
				Op:        ChangeProposalOpSaveInsurancePolicy,
				TargetRef: AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{"term-20y"}},
				Payload:   json.RawMessage(`{"a":1,"b":2}`),
			},
		},
	}

	digestA, err := ComputeExtractionIntakeContentDigest(reqA, testEvidenceSHA256A)
	if err != nil {
		t.Fatalf("ComputeExtractionIntakeContentDigest(reqA): %v", err)
	}
	if !isLowerHex64(digestA) {
		t.Fatalf("ContentDigest %q is not 64-char lowercase hex", digestA)
	}
	digestB, err := ComputeExtractionIntakeContentDigest(reqB, testEvidenceSHA256A)
	if err != nil {
		t.Fatalf("ComputeExtractionIntakeContentDigest(reqB): %v", err)
	}
	if digestA != digestB {
		t.Fatalf("ContentDigest not invariant to slice/map order or modelConfidenceBps: %q != %q", digestA, digestB)
	}

	// Different document SHA-256 MUST change ContentDigest.
	digestDiffDoc, err := ComputeExtractionIntakeContentDigest(reqA, testEvidenceSHA256B)
	if err != nil {
		t.Fatalf("ComputeExtractionIntakeContentDigest(diff doc): %v", err)
	}
	if digestDiffDoc == digestA {
		t.Fatalf("ContentDigest failed to change when documentSha256 changed")
	}
}

func TestEvidenceTypes(t *testing.T) {
	// Verify collection and schema constants align with 022.sql / c11_verify.go.
	if EvidenceRefSchemaVersion != 1 || ExtractionIntakeSchemaVersion != 1 {
		t.Fatalf("unexpected C11 schema versions: %d, %d", EvidenceRefSchemaVersion, ExtractionIntakeSchemaVersion)
	}
	if EvidenceRefCollection != "v1/evidenceref" ||
		EvidenceRefRevisionCollection != "v1/evidencerefrev" ||
		ExtractionIntakeCollection != "v1/extractionintake" ||
		ExtractionIntakeRevisionCollection != "v1/extractionintakerev" {
		t.Fatalf("unexpected C11 collection names")
	}

	// Verify all 7 EffectiveEvidenceState values.
	effectiveStates := []EffectiveEvidenceState{
		EffectiveEvidenceAuthoritativeObserved,
		EffectiveEvidenceManualAttested,
		EffectiveEvidenceInferred,
		EffectiveEvidenceEstimated,
		EffectiveEvidenceUnverifiedExtraction,
		EffectiveEvidenceConflicting,
		EffectiveEvidenceMissing,
	}
	for _, s := range effectiveStates {
		if !s.IsValid() {
			t.Fatalf("EffectiveEvidenceState %q should be valid", s)
		}
	}
	if EffectiveEvidenceState("guessed").IsValid() {
		t.Fatalf("invalid EffectiveEvidenceState accepted")
	}

	// Verify automated extraction cannot be persisted as verified/authoritative_observed without human verification.
	amt := USDFromCents(100000000)
	unverifiedAutomated := EvidenceRef{
		ID:                 "ev-bad-auto",
		TargetRef:          EvidenceTargetRef("policy:term-20y"),
		FieldPath:          "/coverageAmount",
		Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
		DocumentRefID:      "doc-policy-2026",
		DocumentSHA256:     testEvidenceSHA256A,
		Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
		EffectiveDate:      "2026-06-30",
		ObservedAt:         "2026-06-30T14:00:00Z",
		ExtractionMethod:   EvidenceMethodLLMExtraction,
		QualityState:       EvidenceQualityAuthoritativeObserved,
		VerificationStatus: EvidenceVerificationVerified,
		ModelConfidenceBps: evidenceIntPtr(10000),
	}
	if err := unverifiedAutomated.Validate(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("automated extraction without human verification err = %v, want ErrInvalidInput", err)
	}

	// Verify unknown/raw-binary attachment fields fail closed across C11 requests.
	unknownFieldCases := []struct {
		name string
		dst  any
		raw  string
	}{
		{
			name: "evidence_ref_raw_pdf",
			dst:  &EvidenceRef{},
			raw:  `{"id":"ev-1","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","value":{"kind":"usd","usd":{"currency":"USD","amount":"100.00"}},"documentRefId":"doc-1","locator":{"pageStart":1},"effectiveDate":"2026-06-30","observedAt":"2026-06-30T14:00:00Z","extractionMethod":"ocr_extraction","qualityState":"unverified_extraction","verificationStatus":"unverified","rawPdfBase64":"JVBERi0xLjQ="}`,
		},
		{
			name: "save_evidence_ref_attachment",
			dst:  &SaveEvidenceRefRequest{},
			raw:  `{"payload":{"id":"ev-1","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","value":{"kind":"usd","usd":{"currency":"USD","amount":"100.00"}},"documentRefId":"doc-1","locator":{"pageStart":1},"effectiveDate":"2026-06-30","observedAt":"2026-06-30T14:00:00Z","extractionMethod":"ocr_extraction","qualityState":"unverified_extraction","verificationStatus":"unverified"},"effectiveAt":"2026-06-30","attachmentBytes":"AAAA"}`,
		},
		{
			name: "verify_evidence_ref_extra",
			dst:  &VerifyEvidenceRefRequest{},
			raw:  `{"id":"ev-1","action":"verify","verifiedByEntityId":"entity-alex","verifiedAt":"2026-07-01T00:00:00Z","expectedRevision":"1","extra":true}`,
		},
		{
			name: "assess_conflicts_extra",
			dst:  &AssessEvidenceConflictsRequest{},
			raw:  `{"asOf":"2026-06-30","unexpected":1}`,
		},
		{
			name: "resolve_conflict_extra",
			dst:  &ResolveEvidenceConflictRequest{},
			raw:  `{"targetRef":"account:vanguard","fieldPath":"/balance","effectiveDate":"2026-06-30","winningEvidenceId":"ev-1","resolutionPolicy":"authority_precedence","resolvedAt":"2026-07-01T00:00:00Z","reason":"rank 10 wins","expectedRevisions":{"ev-1":"1","ev-2":"1"},"binaryBlob":"AAAA"}`,
		},
		{
			name: "intake_request_raw_image",
			dst:  &IntakeDocumentExtractionRequest{},
			raw:  `{"id":"intake-1","documentRefId":"doc-1","documentProfile":"trust","extractionMethod":"ocr_extraction","extractionAgent":"ocr-v1","completeness":"partial","observedAt":"2026-06-30T14:00:00Z","facts":[{"targetRef":"instrument:trust-1","fieldPath":"/effectiveDate","value":{"kind":"date","date":"2024-03-15"},"effectiveDate":"2024-03-15","locator":{"pageStart":1}}],"imageBase64":"iVBORw0KGgo="}`,
		},
		{
			name: "discover_missing_extra",
			dst:  &DiscoverMissingEvidenceRequest{},
			raw:  `{"asOf":"2026-06-30","unknownField":"x"}`,
		},
	}
	for _, tc := range unknownFieldCases {
		if err := json.Unmarshal([]byte(tc.raw), tc.dst); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s: expected ErrInvalidInput for unknown field, got %v", tc.name, err)
		}
	}

	// Verify ResolveEvidenceConflictRequest valid round-trip & policy guards.
	resolveReqJSON := `{"targetRef":"account:vanguard","fieldPath":"/balance","effectiveDate":"2026-06-30","winningEvidenceId":"ev-vanguard","resolutionPolicy":"authority_precedence","resolvedAt":"2026-07-01T12:00:00Z","reason":"Custodian statement rank 10 supersedes aggregator rank 20","expectedRevisions":{"ev-vanguard":"1","ev-agg":"1"}}`
	var resolveReq ResolveEvidenceConflictRequest
	if err := json.Unmarshal([]byte(resolveReqJSON), &resolveReq); err != nil {
		t.Fatalf("ResolveEvidenceConflictRequest unmarshal: %v", err)
	}
	if resolveReq.EffectiveLoserAction() != EvidenceLoserActionSuperseded {
		t.Fatalf("default loserAction = %q, want superseded", resolveReq.EffectiveLoserAction())
	}

	// Verify rejectAll requires human_approval and omits winningEvidenceId.
	if err := json.Unmarshal([]byte(`{"targetRef":"account:vanguard","fieldPath":"/balance","effectiveDate":"2026-06-30","rejectAll":true,"resolutionPolicy":"authority_precedence","resolvedAt":"2026-07-01T12:00:00Z","reason":"reject all","expectedRevisions":{"ev-1":"1"}}`), &resolveReq); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("rejectAll with authority_precedence err = %v, want ErrInvalidInput", err)
	}

	// Verify Save/Get/List/Archive/Verify/Assess/Discover request & result JSON round-trips.
	var saveReq SaveEvidenceRefRequest
	if err := json.Unmarshal([]byte(`{"payload":{"id":"ev-1","targetRef":"account:vanguard","fieldPath":"/balance","value":{"kind":"usd","usd":{"currency":"USD","amount":"142387.43"}},"dataSourceId":"vanguard-stmt","dataSourceDomain":"balances","effectiveDate":"2026-06-30","observedAt":"2026-06-30T20:00:00Z","extractionMethod":"authoritative_feed","qualityState":"authoritative_observed","verificationStatus":"verified","authorityRank":10},"effectiveAt":"2026-06-30"}`), &saveReq); err != nil {
		t.Fatalf("SaveEvidenceRefRequest unmarshal: %v", err)
	}
	if err := saveReq.Payload.ValidateStored(); err != nil {
		t.Fatalf("ValidateStored() on canonical A1 evidence: %v", err)
	}
	var getEvReq GetEvidenceRefRequest
	if err := json.Unmarshal([]byte(`{"id":"ev-1","asOf":"2026-06-30"}`), &getEvReq); err != nil {
		t.Fatalf("GetEvidenceRefRequest unmarshal: %v", err)
	}
	var listEvReq ListEvidenceRefsRequest
	if err := json.Unmarshal([]byte(`{"targetRef":"account:vanguard","fieldPath":"/balance","qualityState":"authoritative_observed","verificationStatus":"verified","asOf":"2026-06-30"}`), &listEvReq); err != nil {
		t.Fatalf("ListEvidenceRefsRequest unmarshal: %v", err)
	}
	var archEvReq ArchiveEvidenceRefRequest
	if err := json.Unmarshal([]byte(`{"id":"ev-1","effectiveAt":"2026-07-01","expectedRevision":"1"}`), &archEvReq); err != nil {
		t.Fatalf("ArchiveEvidenceRefRequest unmarshal: %v", err)
	}
	var verEvReq VerifyEvidenceRefRequest
	if err := json.Unmarshal([]byte(`{"id":"ev-1","action":"verify","verifiedByEntityId":"entity-alex","verifiedAt":"2026-07-01T10:00:00Z","promoteQualityState":"authoritative_observed","expectedRevision":"1"}`), &verEvReq); err != nil {
		t.Fatalf("VerifyEvidenceRefRequest unmarshal: %v", err)
	}
	var assessReq AssessEvidenceConflictsRequest
	if err := json.Unmarshal([]byte(`{"asOf":"2026-06-30","targetRefs":["account:vanguard"],"fieldPaths":["/balance"]}`), &assessReq); err != nil {
		t.Fatalf("AssessEvidenceConflictsRequest unmarshal: %v", err)
	}
	if !assessReq.EffectiveIncludeSourceRecords() {
		t.Fatalf("EffectiveIncludeSourceRecords() default = false, want true")
	}
	var assessRes AssessEvidenceConflictsResult
	if err := json.Unmarshal([]byte(`{"asOf":"2026-06-30","summary":{"totalFields":1,"conflictingFields":1,"authorityResolvableFields":1,"humanApprovalRequiredCount":0,"corroboratedFields":0,"documentDigestDriftFields":0},"fields":[{"targetRef":"account:vanguard","fieldPath":"/balance","effectiveDate":"2026-06-30","effectiveState":"conflicting","conflictStatus":"authority_resolvable","conflictCode":"value_disagreement","conflictCount":1,"recommendedWinnerEvidenceId":"ev-vanguard","requiresHumanApproval":false,"disagreementDeltaUsd":{"currency":"USD","amount":"0.01"},"observations":[]}]}`), &assessRes); err != nil {
		t.Fatalf("AssessEvidenceConflictsResult unmarshal: %v", err)
	}
	var discoverReq DiscoverMissingEvidenceRequest
	if err := json.Unmarshal([]byte(`{"asOf":"2026-06-30","scopes":["insurance_risk","estate_ownership"]}`), &discoverReq); err != nil {
		t.Fatalf("DiscoverMissingEvidenceRequest unmarshal: %v", err)
	}
	if discoverReq.Scopes[0] != EvidenceScopeEstateOwnership {
		t.Fatalf("DiscoverMissingEvidenceRequest scopes not sorted: %v", discoverReq.Scopes)
	}
	var discoverRes DiscoverMissingEvidenceResult
	if err := json.Unmarshal([]byte(`{"asOf":"2026-06-30","complete":true,"summary":{"totalItems":0,"missingCount":0,"unverifiedCount":0,"conflictingCount":0,"staleCount":0,"humanApprovalRequiredCount":0},"items":[]}`), &discoverRes); err != nil {
		t.Fatalf("DiscoverMissingEvidenceResult unmarshal: %v", err)
	}

	// SortMissingEvidenceItems deterministic ordering.
	items := []MissingEvidenceItem{
		{Priority: MissingEvidencePriorityMedium, Scope: EvidenceScopeRetirementTax, TargetRef: "account:ira", FieldPath: "/balance", Code: MissingEvidenceCodeMissing},
		{Priority: MissingEvidencePriorityCritical, Scope: EvidenceScopeInsuranceRisk, TargetRef: "policy:term-20y", FieldPath: "/coverageAmount", Code: MissingEvidenceCodeUnverifiedReview},
		{Priority: MissingEvidencePriorityCritical, Scope: EvidenceScopeEstateOwnership, TargetRef: "instrument:trust-1", FieldPath: "/effectiveDate", Code: MissingEvidenceCodeMissing},
	}
	SortMissingEvidenceItems(items)
	if items[0].Scope != EvidenceScopeEstateOwnership || items[1].Scope != EvidenceScopeInsuranceRisk || items[2].Scope != EvidenceScopeRetirementTax {
		t.Fatalf("SortMissingEvidenceItems order incorrect: %+v", items)
	}

	// Verify ZERO OCR, PDF/image, LLM, or net/http imports exist across all five
	// decomposed planning/evidence*_types.go files.
	evidenceTypeFiles := []string{
		"evidence_types.go",
		"evidence_ref_types.go",
		"evidence_intake_types.go",
		"evidence_conflict_types.go",
		"evidence_discovery_types.go",
	}
	for _, filename := range evidenceTypeFiles {
		if err := checkEvidenceFileImports(filename, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkEvidenceFileImports("evidence_nonexistent_types.go", nil); err == nil {
		t.Fatal("expected checkEvidenceFileImports to fail on missing file")
	}
	if err := checkEvidenceFileImports("synthetic_forbidden.go", "package planning\nimport _ \"net/http\"\n"); err == nil {
		t.Fatal("expected checkEvidenceFileImports to fail on forbidden import")
	}
}

func checkEvidenceFileImports(filename string, src any) error {
	fset := token.NewFileSet()
	astFile, err := parser.ParseFile(fset, filename, src, parser.ImportsOnly)
	if err != nil {
		return fmt.Errorf("parse %s imports: %w", filename, err)
	}
	forbiddenSubstrings := []string{"net/http", "ocr", "tesseract", "pdf", "image", "openai", "anthropic", "genai", "llm"}
	for _, imp := range astFile.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		lower := strings.ToLower(path)
		for _, bad := range forbiddenSubstrings {
			if strings.Contains(lower, bad) {
				return fmt.Errorf("forbidden import %q found in planning/%s (matched %q)", path, filename, bad)
			}
		}
	}
	return nil
}

func TestExtractionIntakeTypes(t *testing.T) {
	// Verify all 8 ExtractionDocumentProfile -> C2 DocumentKind mappings.
	profileExpectations := []struct {
		profile  ExtractionDocumentProfile
		allowed  []DocumentKind
		rejected DocumentKind
	}{
		{ExtractionProfileTrust, []DocumentKind{DocumentKindTrust}, DocumentKind1040},
		{ExtractionProfileWill, []DocumentKind{DocumentKindWill}, DocumentKindTrust},
		{ExtractionProfilePropertyDeed, []DocumentKind{DocumentKindDeed}, DocumentKindStatement},
		{ExtractionProfileInsurancePolicy, []DocumentKind{DocumentKindPolicyDec}, DocumentKindWill},
		{ExtractionProfileBrokerageStatement, []DocumentKind{DocumentKindStatement}, DocumentKindPaystub},
		{ExtractionProfilePayrollRecord, []DocumentKind{DocumentKindPaystub, DocumentKindW2}, DocumentKind1040},
		{ExtractionProfileTaxDocument, []DocumentKind{DocumentKind1040, DocumentKindW2}, DocumentKindPaystub},
		{ExtractionProfileLoanStatement, []DocumentKind{DocumentKindStatement}, DocumentKindDeed},
	}
	if len(profileExpectations) != 8 {
		t.Fatalf("expected 8 profiles, got %d", len(profileExpectations))
	}
	for _, tc := range profileExpectations {
		if !tc.profile.IsValid() {
			t.Fatalf("profile %q should be valid", tc.profile)
		}
		for _, k := range tc.allowed {
			if !tc.profile.MatchesDocumentKind(k) {
				t.Fatalf("profile %q should match DocumentKind %q", tc.profile, k)
			}
		}
		if tc.profile.MatchesDocumentKind(tc.rejected) {
			t.Fatalf("profile %q must NOT match DocumentKind %q", tc.profile, tc.rejected)
		}
	}

	// ExtractionIntake valid JSON round-trip & deterministic sorting.
	intakeRaw := `{
		"id": "intake-trust-1",
		"documentRefId": "doc-trust-1",
		"documentSha256": "` + testEvidenceSHA256A + `",
		"documentProfile": "trust",
		"extractionMethod": "ocr_extraction",
		"extractionAgent": "local-ocr-v2",
		"completeness": "partial",
		"contentDigest": "` + testEvidenceSHA256B + `",
		"extractedEvidenceIds": ["ev-2", "ev-1"],
		"unextractedFields": ["/trusteeEntityIds", "/effectiveDate"],
		"conflictCount": 0,
		"observedAt": "2026-06-30T15:00:00Z"
	}`
	var intake ExtractionIntake
	if err := json.Unmarshal([]byte(intakeRaw), &intake); err != nil {
		t.Fatalf("ExtractionIntake unmarshal: %v", err)
	}
	if intake.ExtractedEvidenceIDs[0] != "ev-1" || intake.UnextractedFields[0] != "/effectiveDate" {
		t.Fatalf("ExtractionIntake slices not sorted: ids=%v unextracted=%v", intake.ExtractedEvidenceIDs, intake.UnextractedFields)
	}

	// ExtractionMethod authoritative_feed is disallowed on ExtractionIntake.
	badIntake := intake
	badIntake.ExtractionMethod = EvidenceMethodAuthoritativeFeed
	if err := badIntake.Validate(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("authoritative_feed on ExtractionIntake err = %v, want ErrInvalidInput", err)
	}

	// GetExtractionIntakeRequest & ListExtractionIntakesRequest round-trip.
	var getReq GetExtractionIntakeRequest
	if err := json.Unmarshal([]byte(`{"id":"intake-trust-1","asOf":"2026-06-30"}`), &getReq); err != nil {
		t.Fatalf("GetExtractionIntakeRequest unmarshal: %v", err)
	}
	var listReq ListExtractionIntakesRequest
	if err := json.Unmarshal([]byte(`{"documentProfile":"trust","completeness":"partial","asOf":"2026-06-30"}`), &listReq); err != nil {
		t.Fatalf("ListExtractionIntakesRequest unmarshal: %v", err)
	}
}

func TestEvidenceCredentialHygiene(t *testing.T) {
	secrets := []struct {
		name  string
		value string
		token string
	}{
		{"credential_url", "https://alice:SuperSecretPass99@ocr.example/extract", "SuperSecretPass99"},
		{"bearer_jwt", "Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJ1c2VyMSJ9.SecretSigXYZ123", "SecretSigXYZ123"},
		{"pem_key", "-----BEGIN PRIVATE KEY----- MIIEvgIBADANBg -----END PRIVATE KEY-----", "MIIEvgIBADANBg"},
		{"bip39_seed", "abandon ability able about above absent absorb abstract absurd abuse access accident", "abandon ability"},
		{"live_api_key", "using sk_live_SuperSecretStripeKey1234", "SuperSecretStripeKey1234"},
		{"explicit_label", "api_key=UltraSecretToken9876", "UltraSecretToken9876"},
	}

	assertSanitizedReject := func(t *testing.T, fieldName, secretToken string, err error) {
		t.Helper()
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s: expected ErrInvalidInput, got %v", fieldName, err)
		}
		ptr, ok := contractjson.Pointer(err)
		if !ok || !strings.HasPrefix(ptr, "/") {
			t.Fatalf("%s: expected RFC 6901 pointer, got (%q, %v) for err %v", fieldName, ptr, ok, err)
		}
		if strings.Contains(err.Error(), secretToken) {
			t.Fatalf("%s: error leaked secret token %q: %v", fieldName, secretToken, err)
		}
	}

	for _, sec := range secrets {
		t.Run(sec.name, func(t *testing.T) {
			// 1. EvidenceValue string variant.
			v := EvidenceValue{Kind: EvidenceValueString, String: evidenceStrPtr(sec.value)}
			assertSanitizedReject(t, "EvidenceValue.String", sec.token, v.Validate())

			// 2. EvidenceLocator free-text fields.
			assertSanitizedReject(t, "EvidenceLocator.Section", sec.token,
				EvidenceLocator{PageStart: evidenceIntPtr(1), Section: sec.value}.Validate())
			if len(sec.value) <= EvidenceMaxLocatorLineOrBoxBytes {
				assertSanitizedReject(t, "EvidenceLocator.LineOrBox", sec.token,
					EvidenceLocator{PageStart: evidenceIntPtr(1), LineOrBox: sec.value}.Validate())
			}
			assertSanitizedReject(t, "EvidenceLocator.AnchorLabel", sec.token,
				EvidenceLocator{PageStart: evidenceIntPtr(1), AnchorLabel: sec.value}.Validate())

			// 3. EvidenceRef agent, verificationNote, notes.
			amt := USDFromCents(10000)
			mkBase := func() EvidenceRef {
				return EvidenceRef{
					ID:                 "ev-hygiene-1",
					TargetRef:          EvidenceTargetRef("policy:term-20y"),
					FieldPath:          "/coverageAmount",
					Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
					DocumentRefID:      "doc-1",
					DocumentSHA256:     testEvidenceSHA256A,
					Locator:            &EvidenceLocator{PageStart: evidenceIntPtr(1)},
					EffectiveDate:      "2026-06-30",
					ObservedAt:         "2026-06-30T14:00:00Z",
					ExtractionMethod:   EvidenceMethodOCRExtraction,
					QualityState:       EvidenceQualityUnverifiedExtraction,
					VerificationStatus: EvidenceVerificationUnverified,
				}
			}
			if len(sec.value) <= EvidenceMaxExtractionAgentBytes {
				evAgent := mkBase()
				evAgent.ExtractionAgent = sec.value
				assertSanitizedReject(t, "EvidenceRef.ExtractionAgent", sec.token, evAgent.Validate())
			}
			evVerNote := mkBase()
			evVerNote.VerificationNote = sec.value
			assertSanitizedReject(t, "EvidenceRef.VerificationNote", sec.token, evVerNote.Validate())

			evNotes := mkBase()
			evNotes.Notes = sec.value
			assertSanitizedReject(t, "EvidenceRef.Notes", sec.token, evNotes.Validate())

			// 4. VerifyEvidenceRefRequest note.
			verReq := VerifyEvidenceRefRequest{
				ID:                 "ev-hygiene-1",
				Action:             VerifyEvidenceActionVerify,
				VerifiedByEntityID: "entity-alex",
				VerifiedAt:         "2026-07-01T00:00:00Z",
				VerificationNote:   sec.value,
				ExpectedRevision:   "1",
			}
			assertSanitizedReject(t, "VerifyEvidenceRefRequest.VerificationNote", sec.token, verReq.Validate())

			// 5. ResolveEvidenceConflictRequest reason.
			resReq := ResolveEvidenceConflictRequest{
				TargetRef:         EvidenceTargetRef("account:vanguard"),
				FieldPath:         "/balance",
				EffectiveDate:     "2026-06-30",
				WinningEvidenceID: "ev-1",
				ResolutionPolicy:  EvidenceResolutionPolicyAuthorityPrecedence,
				ResolvedAt:        "2026-07-01T00:00:00Z",
				Reason:            sec.value,
				ExpectedRevisions: map[string]Revision{"ev-1": "1", "ev-2": "1"},
			}
			assertSanitizedReject(t, "ResolveEvidenceConflictRequest.Reason", sec.token, resReq.Validate())

			// 6. ExtractedFieldFact notes & IntakeDocumentExtractionRequest notes.
			fact := ExtractedFieldFact{
				TargetRef:     EvidenceTargetRef("policy:term-20y"),
				FieldPath:     "/coverageAmount",
				Value:         EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
				EffectiveDate: "2026-06-30",
				Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1)},
				Notes:         sec.value,
			}
			assertSanitizedReject(t, "ExtractedFieldFact.Notes", sec.token, fact.Validate())

			intakeReq := IntakeDocumentExtractionRequest{
				ID:               "intake-hygiene-1",
				DocumentRefID:    "doc-1",
				DocumentProfile:  ExtractionProfileInsurancePolicy,
				ExtractionMethod: EvidenceMethodOCRExtraction,
				ExtractionAgent:  "local-ocr-v1",
				Completeness:     IntakeCompletenessPartial,
				ObservedAt:       "2026-06-30T14:00:00Z",
				Facts: []ExtractedFieldFact{
					{
						TargetRef:     EvidenceTargetRef("policy:term-20y"),
						FieldPath:     "/coverageAmount",
						Value:         EvidenceValue{Kind: EvidenceValueUSD, USD: &amt},
						EffectiveDate: "2026-06-30",
						Locator:       EvidenceLocator{PageStart: evidenceIntPtr(1)},
					},
				},
				Notes: sec.value,
			}
			assertSanitizedReject(t, "IntakeDocumentExtractionRequest.Notes", sec.token, intakeReq.Validate())

			// 7. MissingEvidenceItem free-text fields.
			item := MissingEvidenceItem{
				Code:            MissingEvidenceCodeMissing,
				Priority:        MissingEvidencePriorityHigh,
				Scope:           EvidenceScopeInsuranceRisk,
				TargetRef:       EvidenceTargetRef("policy:term-20y"),
				FieldPath:       "/coverageAmount",
				CurrentState:    EffectiveEvidenceMissing,
				FactDescription: sec.value,
				WhyRequired:     "Required for coverage assessment",
				SuggestedAction: "Upload declarations page",
			}
			assertSanitizedReject(t, "MissingEvidenceItem.FactDescription", sec.token, item.Validate())
		})
	}
}
