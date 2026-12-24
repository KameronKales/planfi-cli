package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const testDocSHA256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func validDeedDocument() DocumentRef {
	return DocumentRef{
		ID:            "deed-a",
		Kind:          DocumentKindDeed,
		Title:         "Demo home deed",
		URI:           "file:///demo/home-deed.pdf",
		SHA256:        testDocSHA256,
		EffectiveDate: "2026-05-01",
		VerifiedAt:    "2026-05-02T12:00:00Z",
		LinkedRefs:    []AssetRef{"property:home"},
	}
}

func validEstateAttorneyContact() AdvisorContact {
	return AdvisorContact{
		ID:         "pat",
		Role:       AdvisorRoleEstateAttorney,
		Name:       "Pat Rivera",
		Firm:       "Rivera Estate Law",
		Email:      "pat@example.test",
		Phone:      "555-0100",
		Notes:      "Drafted joint trust\nCall before sending revisions",
		LinkedRefs: []AssetRef{"doc:deed-a"},
	}
}

func TestDocumentURINoOSOrNetImports(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "document_uri.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse document_uri.go imports: %v", err)
	}
	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if path == "os" || path == "net" || strings.HasPrefix(path, "net/") || path == "path/filepath" || path == "io/fs" {
			t.Fatalf("document_uri.go must perform zero filesystem or network I/O, found forbidden import %q", path)
		}
	}
}

func TestDocumentURIValidation(t *testing.T) {
	exact2048 := "file:///demo/" + strings.Repeat("a", MaxDocumentURIBytes-len("file:///demo/")-4) + ".pdf"
	if len(exact2048) != MaxDocumentURIBytes {
		t.Fatalf("expected test URI length %d, got %d", MaxDocumentURIBytes, len(exact2048))
	}
	over2048 := exact2048 + "x"

	validURIs := []string{
		"file:///demo/home-deed.pdf",
		"file:///C:/Users/family/Documents/home-deed.pdf",
		"file:///c:/docs/2025%20return.pdf",
		"file:///C%3A/Users/family/deed.pdf",
		"file:///vault/estate/2025.1040.final.pdf",
		"file:///vault/a..b/trust_v2.pdf",
		"file:///vault/caf%C3%A9/deed.pdf",
		"file:///vault/café/deed.pdf",
		exact2048,
	}
	for _, uri := range validURIs {
		if err := ValidateLocalDocumentURI(uri); err != nil {
			t.Errorf("ValidateLocalDocumentURI(%q) unexpected error: %v", uri, err)
		}
	}

	invalidURIs := []struct {
		name string
		uri  string
	}{
		{name: "empty", uri: ""},
		{name: "root only", uri: "file:///"},
		{name: "windows drive only", uri: "file:///C:"},
		{name: "windows drive trailing slash", uri: "file:///C:/"},
		{name: "trailing slash", uri: "file:///demo/"},
		{name: "empty interior segment", uri: "file:///demo//deed.pdf"},
		{name: "localhost authority", uri: "file://localhost/demo/deed.pdf"},
		{name: "remote host authority", uri: "file://server/share/deed.pdf"},
		{name: "remote IP authority", uri: "file://192.168.1.10/share/deed.pdf"},
		{name: "remote userinfo authority", uri: "file://user@host/demo/deed.pdf"},
		{name: "missing third slash on drive", uri: "file://C:/demo/deed.pdf"},
		{name: "missing authority slashes", uri: "file:/demo/deed.pdf"},
		{name: "uppercase scheme", uri: "FILE:///demo/deed.pdf"},
		{name: "http scheme", uri: "http://example.com/deed.pdf"},
		{name: "https scheme", uri: "https://example.com/deed.pdf"},
		{name: "data URI", uri: "data:application/pdf;base64,JVBERi0="},
		{name: "ftp scheme", uri: "ftp://files.example.com/deed.pdf"},
		{name: "bare unix path", uri: "/demo/deed.pdf"},
		{name: "bare windows path", uri: `C:\demo\deed.pdf`},
		{name: "UNC quadruple slash", uri: "file:////server/share/deed.pdf"},
		{name: "encoded lowercase double leading slash", uri: "file:///%2fserver/share/deed.pdf"},
		{name: "encoded uppercase double leading slash", uri: "file:///%2Fserver/share/deed.pdf"},
		{name: "query string", uri: "file:///demo/deed.pdf?download=1"},
		{name: "fragment", uri: "file:///demo/deed.pdf#page=2"},
		{name: "raw dot traversal", uri: "file:///demo/./deed.pdf"},
		{name: "raw dotdot traversal", uri: "file:///demo/../secret.pdf"},
		{name: "trailing dotdot traversal", uri: "file:///demo/.."},
		{name: "encoded lowercase dot traversal", uri: "file:///demo/%2e/deed.pdf"},
		{name: "encoded lowercase dotdot traversal", uri: "file:///demo/%2e%2e/secret.pdf"},
		{name: "encoded uppercase dotdot traversal", uri: "file:///demo/%2E%2E/secret.pdf"},
		{name: "mixed encoded dotdot traversal", uri: "file:///demo/.%2e/secret.pdf"},
		{name: "encoded slash traversal", uri: "file:///demo/..%2fsecret.pdf"},
		{name: "raw backslash", uri: `file:///demo\deed.pdf`},
		{name: "decoded lowercase backslash", uri: "file:///demo%5cdeed.pdf"},
		{name: "decoded uppercase backslash", uri: "file:///demo%5Cdeed.pdf"},
		{name: "raw NUL control char", uri: "file:///demo/deed\x00.pdf"},
		{name: "raw BEL control char", uri: "file:///demo/deed\x07.pdf"},
		{name: "decoded NUL control char", uri: "file:///demo/deed%00.pdf"},
		{name: "decoded LF control char", uri: "file:///demo/deed%0a.pdf"},
		{name: "decoded DEL control char", uri: "file:///demo/deed%7f.pdf"},
		{name: "raw space", uri: "file:///demo/home deed.pdf"},
		{name: "leading space", uri: " file:///demo/deed.pdf"},
		{name: "trailing space", uri: "file:///demo/deed.pdf "},
		{name: "invalid UTF-8 raw", uri: "file:///demo/bad\xff.pdf"},
		{name: "invalid UTF-8 after percent decode", uri: "file:///demo/%FF/deed.pdf"},
		{name: "truncated percent encoding", uri: "file:///demo/deed%2.pdf"},
		{name: "invalid percent hex", uri: "file:///demo/deed%ZZ.pdf"},
		{name: "exceeds 2048 bytes", uri: over2048},
	}
	for _, tc := range invalidURIs {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateLocalDocumentURI(tc.uri)
			if err == nil {
				t.Fatalf("expected ValidateLocalDocumentURI(%q) to fail", tc.uri)
			}
			if !errors.Is(err, contractjson.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
		})
	}
}

func TestDocumentRefAllKindsAndKindSpecificRules(t *testing.T) {
	allKinds := []DocumentKind{
		DocumentKindTrust,
		DocumentKindWill,
		DocumentKindPOA,
		DocumentKindDeed,
		DocumentKindPolicyDec,
		DocumentKind1040,
		DocumentKindW2,
		DocumentKindPaystub,
		DocumentKindStatement,
		DocumentKindCapitalImprovement,
		DocumentKindK1,
		DocumentKind1099,
		DocumentKindEstimatedTaxReceipt,
	}
	for _, kind := range allKinds {
		if !kind.IsValid() {
			t.Fatalf("expected kind %q to be valid", kind)
		}
		doc := validDeedDocument()
		doc.ID = "doc-" + string(kind)
		doc.Kind = kind
		switch kind {
		case DocumentKind1040, DocumentKindK1, DocumentKind1099, DocumentKindEstimatedTaxReceipt:
			doc.TaxYear = 2025
		}
		if kind == DocumentKindPOA {
			doc.POAType = POATypeFinancial
		}
		if kind == DocumentKindCapitalImprovement {
			doc.Title = "2026 roof replacement receipt"
			doc.LinkedRefs = []AssetRef{"property:home"}
		}
		canon, err := doc.Canonical()
		if err != nil {
			t.Fatalf("kind %q unexpected Canonical error: %v", kind, err)
		}
		if canon.Kind != kind {
			t.Fatalf("expected kind %q, got %q", kind, canon.Kind)
		}
	}

	// IsCoreCheckKind stays unchanged (exactly the 6 core kinds).
	wantCore := map[DocumentKind]bool{
		DocumentKindTrust:     true,
		DocumentKindWill:      true,
		DocumentKindPOA:       true,
		DocumentKindDeed:      true,
		DocumentKindPolicyDec: true,
		DocumentKind1040:      true,
	}
	for _, kind := range allKinds {
		if got := kind.IsCoreCheckKind(); got != wantCore[kind] {
			t.Fatalf("DocumentKind(%q).IsCoreCheckKind() = %v, want %v", kind, got, wantCore[kind])
		}
	}

	// POA supports both financial and medical.
	for _, pt := range []POAType{POATypeFinancial, POATypeMedical} {
		doc := validDeedDocument()
		doc.Kind = DocumentKindPOA
		doc.POAType = pt
		if err := doc.Validate(); err != nil {
			t.Fatalf("poaType %q unexpected error: %v", pt, err)
		}
	}

	// Required 4-digit taxYear on 1040, k1, 1099, and estimated_tax_receipt.
	for _, kind := range []DocumentKind{DocumentKind1040, DocumentKindK1, DocumentKind1099, DocumentKindEstimatedTaxReceipt} {
		missing := validDeedDocument()
		missing.Kind = kind
		assertInvalidPointer(t, missing.Validate(), "/taxYear")

		for _, yr := range []int{-2025, 0, 99, 999, 10000} {
			d := validDeedDocument()
			d.Kind = kind
			d.TaxYear = yr
			assertInvalidPointer(t, d.Validate(), "/taxYear")
		}
	}

	// Optional 4-digit taxYear on w2, paystub, statement, and capital_improvement.
	for _, kind := range []DocumentKind{DocumentKindW2, DocumentKindPaystub, DocumentKindStatement, DocumentKindCapitalImprovement} {
		withYear := validDeedDocument()
		withYear.Kind = kind
		withYear.TaxYear = 2026
		if err := withYear.Validate(); err != nil {
			t.Fatalf("kind %q with valid taxYear failed: %v", kind, err)
		}
		rawWithYear, err := json.Marshal(withYear)
		if err != nil {
			t.Fatal(err)
		}
		var rt DocumentRef
		if err := json.Unmarshal(rawWithYear, &rt); err != nil || rt.TaxYear != 2026 {
			t.Fatalf("kind %q taxYear round-trip = (%+v, %v)", kind, rt, err)
		}

		badYear := validDeedDocument()
		badYear.Kind = kind
		badYear.TaxYear = 999
		assertInvalidPointer(t, badYear.Validate(), "/taxYear")

		// Explicit JSON taxYear: 0 is rejected at /taxYear even on optional kinds.
		zeroJSON := fmt.Sprintf(`{"id":"doc-z","kind":%q,"title":"Zero Year","uri":"file:///demo/a.pdf","sha256":%q,"effectiveDate":"2026-05-01","taxYear":0,"linkedRefs":[]}`, kind, testDocSHA256)
		var decoded DocumentRef
		assertInvalidPointer(t, json.Unmarshal([]byte(zeroJSON), &decoded), "/taxYear")
	}

	// taxYear forbidden on non-tax kinds (trust, will, poa, deed, policy_dec).
	for _, kind := range []DocumentKind{DocumentKindTrust, DocumentKindWill, DocumentKindPOA, DocumentKindDeed, DocumentKindPolicyDec} {
		d := validDeedDocument()
		d.Kind = kind
		if kind == DocumentKindPOA {
			d.POAType = POATypeMedical
		}
		d.TaxYear = 2025
		assertInvalidPointer(t, d.Validate(), "/taxYear")

		rawBad := fmt.Sprintf(`{"id":"doc-nt","kind":%q,"title":"Non Tax","uri":"file:///demo/a.pdf","sha256":%q,"effectiveDate":"2026-05-01","taxYear":2025,"linkedRefs":[]}`, kind, testDocSHA256)
		var decoded DocumentRef
		assertInvalidPointer(t, json.Unmarshal([]byte(rawBad), &decoded), "/taxYear")
	}

	// Missing or invalid poaType on poa.
	docPOA := validDeedDocument()
	docPOA.Kind = DocumentKindPOA
	assertInvalidPointer(t, docPOA.Validate(), "/poaType")
	docPOA.POAType = "durable"
	assertInvalidPointer(t, docPOA.Validate(), "/poaType")

	// poaType forbidden on non-poa kinds.
	for _, kind := range []DocumentKind{DocumentKindWill, DocumentKind1040, DocumentKindK1, DocumentKind1099, DocumentKindEstimatedTaxReceipt, DocumentKindDeed, DocumentKindCapitalImprovement} {
		d := validDeedDocument()
		d.Kind = kind
		if kind.requiresTaxYear() {
			d.TaxYear = 2025
		}
		d.POAType = POATypeFinancial
		assertInvalidPointer(t, d.Validate(), "/poaType")
	}

	// Unknown kind rejected.
	badKind := validDeedDocument()
	badKind.Kind = "invoice"
	assertInvalidPointer(t, badKind.Validate(), "/kind")
}

func TestDocumentRefDatesDigestVerificationAndCanonicalLinks(t *testing.T) {
	// Absent verifiedAt stays observable and omitted in JSON.
	doc := validDeedDocument()
	doc.VerifiedAt = ""
	doc.ExpiresOn = "2026-05-01" // equal to effectiveDate is allowed
	doc.LinkedRefs = []AssetRef{"property:home", "account:brokerage-1", "entity:ren"}
	canon, err := doc.Canonical()
	if err != nil {
		t.Fatalf("Canonical error: %v", err)
	}
	wantLinks := []AssetRef{"account:brokerage-1", "entity:ren", "property:home"}
	if !slices.Equal(canon.LinkedRefs, wantLinks) {
		t.Fatalf("expected sorted links %v, got %v", wantLinks, canon.LinkedRefs)
	}
	raw, err := json.Marshal(canon)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}
	if strings.Contains(string(raw), `"verifiedAt"`) {
		t.Fatalf("expected absent verifiedAt to be omitted in JSON, got %s", raw)
	}
	var roundTrip DocumentRef
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatalf("round-trip unmarshal error: %v", err)
	}
	if roundTrip.VerifiedAt != "" {
		t.Fatalf("expected absent verifiedAt after round-trip, got %q", roundTrip.VerifiedAt)
	}

	// Empty linkedRefs represents household-wide record and serializes as [].
	wide := validDeedDocument()
	wide.LinkedRefs = nil
	wideCanon, err := wide.Canonical()
	if err != nil {
		t.Fatalf("household-wide Canonical error: %v", err)
	}
	wideJSON, err := json.Marshal(wideCanon)
	if err != nil {
		t.Fatalf("marshal household-wide error: %v", err)
	}
	if !strings.Contains(string(wideJSON), `"linkedRefs":[]`) {
		t.Fatalf("expected empty linkedRefs to serialize as [], got %s", wideJSON)
	}

	// Ref() helper produces canonical doc:<encoded-id>.
	docRef, err := canon.Ref()
	if err != nil || docRef != AssetRef("doc:deed-a") {
		t.Fatalf("expected doc:deed-a, got %q (err=%v)", docRef, err)
	}

	// Invalid SHA-256 digests.
	for _, badSHA := range []string{
		"",
		strings.Repeat("a", 63),
		strings.Repeat("a", 65),
		strings.ToUpper(testDocSHA256),
		"g" + testDocSHA256[1:],
		" " + testDocSHA256[:63],
	} {
		d := validDeedDocument()
		d.SHA256 = badSHA
		assertInvalidPointer(t, d.Validate(), "/sha256")
	}

	// Invalid civil dates and expiresOn < effectiveDate.
	for _, badDate := range []string{"", "2026-02-29", "2026-13-01", "2026/05/01", "2026-5-1", "2026-05-01T00:00:00Z"} {
		d := validDeedDocument()
		d.EffectiveDate = badDate
		assertInvalidPointer(t, d.Validate(), "/effectiveDate")
	}
	badExp := validDeedDocument()
	badExp.ExpiresOn = "2026-04-30"
	assertInvalidPointer(t, badExp.Validate(), "/expiresOn")

	invalidExp := validDeedDocument()
	invalidExp.ExpiresOn = "2026-02-29"
	assertInvalidPointer(t, invalidExp.Validate(), "/expiresOn")

	// VerifiedAt requires strict UTC RFC3339 ending in Z.
	for _, badVer := range []string{
		"2026-05-02",
		"2026-05-02T12:00:00",
		"2026-05-02T12:00:00-05:00",
		"2026-05-02T12:00:00+00:00",
		"2026-05-02 12:00:00Z",
		"2026-05-02t12:00:00z",
		"2026-02-29T12:00:00Z",
	} {
		d := validDeedDocument()
		d.VerifiedAt = badVer
		assertInvalidPointer(t, d.Validate(), "/verifiedAt")
	}

	// Fractional seconds UTC RFC3339Nano is valid.
	nanoVer := validDeedDocument()
	nanoVer.VerifiedAt = "2026-05-02T12:00:00.123456789Z"
	if err := nanoVer.Validate(); err != nil {
		t.Fatalf("RFC3339Nano UTC verifiedAt unexpected error: %v", err)
	}

	// Duplicate and malformed linkedRefs.
	dupLink := validDeedDocument()
	dupLink.LinkedRefs = []AssetRef{"property:home", "property:home"}
	assertInvalidPointer(t, dupLink.Validate(), "/linkedRefs/1")

	badLink := validDeedDocument()
	badLink.LinkedRefs = []AssetRef{"property:home", "invalid-ref"}
	assertInvalidPointer(t, badLink.Validate(), "/linkedRefs/1")

	// Size caps: ID <= 128 chars, Title <= 256 UTF-8 bytes, LinkedRefs <= 100.
	maxID := validDeedDocument()
	maxID.ID = strings.Repeat("é", MaxDocumentIDChars)
	if err := maxID.Validate(); err != nil {
		t.Fatalf("128-rune ID unexpected error: %v", err)
	}
	overID := validDeedDocument()
	overID.ID = strings.Repeat("a", MaxDocumentIDChars+1)
	assertInvalidPointer(t, overID.Validate(), "/id")

	maxTitle := validDeedDocument()
	maxTitle.Title = strings.Repeat("t", MaxDocumentTextBytes)
	if err := maxTitle.Validate(); err != nil {
		t.Fatalf("256-byte title unexpected error: %v", err)
	}
	overTitle := validDeedDocument()
	overTitle.Title = strings.Repeat("t", MaxDocumentTextBytes+1)
	assertInvalidPointer(t, overTitle.Validate(), "/title")

	exactLinks := make([]AssetRef, MaxDocumentLinkedRefs)
	for i := range exactLinks {
		exactLinks[i] = AssetRef(fmt.Sprintf("property:p-%03d", i))
	}
	maxLinksDoc := validDeedDocument()
	maxLinksDoc.LinkedRefs = exactLinks
	if err := maxLinksDoc.Validate(); err != nil {
		t.Fatalf("100 linkedRefs unexpected error: %v", err)
	}
	overLinksDoc := validDeedDocument()
	overLinksDoc.LinkedRefs = append(slices.Clone(exactLinks), "property:p-overflow")
	assertInvalidPointer(t, overLinksDoc.Validate(), "/linkedRefs")
}

func TestDocumentRefStrictJSONRejection(t *testing.T) {
	cases := []struct {
		name    string
		json    string
		wantPtr string
	}{
		{
			name:    "attachment field rejected",
			json:    `{"id":"deed-a","kind":"deed","title":"Deed","uri":"file:///demo/home-deed.pdf","sha256":"` + testDocSHA256 + `","effectiveDate":"2026-05-01","linkedRefs":[],"attachment":"JVBERi0="}`,
			wantPtr: "/attachment",
		},
		{
			name:    "unknown field rejected",
			json:    `{"id":"deed-a","kind":"deed","title":"Deed","uri":"file:///demo/home-deed.pdf","sha256":"` + testDocSHA256 + `","effectiveDate":"2026-05-01","linkedRefs":[],"extra":true}`,
			wantPtr: "/extra",
		},
		{
			name:    "explicit zero taxYear on deed rejected",
			json:    `{"id":"deed-a","kind":"deed","title":"Deed","uri":"file:///demo/home-deed.pdf","sha256":"` + testDocSHA256 + `","effectiveDate":"2026-05-01","taxYear":0,"linkedRefs":[]}`,
			wantPtr: "/taxYear",
		},
		{
			name:    "explicit blank verifiedAt rejected",
			json:    `{"id":"deed-a","kind":"deed","title":"Deed","uri":"file:///demo/home-deed.pdf","sha256":"` + testDocSHA256 + `","effectiveDate":"2026-05-01","verifiedAt":"","linkedRefs":[]}`,
			wantPtr: "/verifiedAt",
		},
		{
			name:    "null optional expiresOn rejected",
			json:    `{"id":"deed-a","kind":"deed","title":"Deed","uri":"file:///demo/home-deed.pdf","sha256":"` + testDocSHA256 + `","effectiveDate":"2026-05-01","expiresOn":null,"linkedRefs":[]}`,
			wantPtr: "/expiresOn",
		},
		{
			name:    "missing required linkedRefs rejected",
			json:    `{"id":"deed-a","kind":"deed","title":"Deed","uri":"file:///demo/home-deed.pdf","sha256":"` + testDocSHA256 + `","effectiveDate":"2026-05-01"}`,
			wantPtr: "/linkedRefs",
		},
		{
			name:    "malformed AssetRef element pointer",
			json:    `{"id":"deed-a","kind":"deed","title":"Deed","uri":"file:///demo/home-deed.pdf","sha256":"` + testDocSHA256 + `","effectiveDate":"2026-05-01","linkedRefs":["property:home","bad:ref"]}`,
			wantPtr: "/linkedRefs/1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var doc DocumentRef
			err := json.Unmarshal([]byte(tc.json), &doc)
			assertInvalidPointer(t, err, tc.wantPtr)
		})
	}
}

func TestAdvisorContactValidationAndOmission(t *testing.T) {
	roles := []AdvisorRole{
		AdvisorRoleCPA,
		AdvisorRoleEstateAttorney,
		AdvisorRoleInsurance,
		AdvisorRoleAdvisor,
		AdvisorRoleHR,
	}
	for _, role := range roles {
		if !role.IsValid() {
			t.Fatalf("expected role %q to be valid", role)
		}
		c := validEstateAttorneyContact()
		c.ID = "adv-" + string(role)
		c.Role = role
		c.LinkedRefs = []AssetRef{"property:home", "doc:deed-a"}
		canon, err := c.Canonical()
		if err != nil {
			t.Fatalf("role %q unexpected Canonical error: %v", role, err)
		}
		if !slices.Equal(canon.LinkedRefs, []AssetRef{"doc:deed-a", "property:home"}) {
			t.Fatalf("expected sorted links, got %v", canon.LinkedRefs)
		}
	}

	// Duplicate display names across distinct IDs are allowed; absent optional fields stay omitted.
	minimal1 := AdvisorContact{ID: "adv-1", Role: AdvisorRoleCPA, Name: "Alex Kim", LinkedRefs: []AssetRef{}}
	minimal2 := AdvisorContact{ID: "adv-2", Role: AdvisorRoleCPA, Name: "Alex Kim", LinkedRefs: []AssetRef{}}
	for _, c := range []AdvisorContact{minimal1, minimal2} {
		canon, err := c.Canonical()
		if err != nil {
			t.Fatalf("minimal advisor error: %v", err)
		}
		raw, err := json.Marshal(canon)
		if err != nil {
			t.Fatalf("marshal minimal advisor error: %v", err)
		}
		for _, omitted := range []string{`"firm"`, `"email"`, `"phone"`, `"notes"`} {
			if strings.Contains(string(raw), omitted) {
				t.Fatalf("expected absent field %s to be omitted, got %s", omitted, raw)
			}
		}
	}

	// Size caps: notes <= 4096 bytes, firm/email/phone/name <= 256 bytes, id <= 128 chars.
	maxNotes := validEstateAttorneyContact()
	maxNotes.Notes = strings.Repeat("n", MaxAdvisorNotesBytes)
	if err := maxNotes.Validate(); err != nil {
		t.Fatalf("4096-byte notes unexpected error: %v", err)
	}
	overNotes := validEstateAttorneyContact()
	overNotes.Notes = strings.Repeat("n", MaxAdvisorNotesBytes+1)
	assertInvalidPointer(t, overNotes.Validate(), "/notes")

	badNotesCtrl := validEstateAttorneyContact()
	badNotesCtrl.Notes = "bad\x00note"
	assertInvalidPointer(t, badNotesCtrl.Validate(), "/notes")

	overFirm := validEstateAttorneyContact()
	overFirm.Firm = strings.Repeat("f", MaxDocumentTextBytes+1)
	assertInvalidPointer(t, overFirm.Validate(), "/firm")

	overEmail := validEstateAttorneyContact()
	overEmail.Email = strings.Repeat("e", MaxDocumentTextBytes+1)
	assertInvalidPointer(t, overEmail.Validate(), "/email")

	overPhone := validEstateAttorneyContact()
	overPhone.Phone = strings.Repeat("p", MaxDocumentTextBytes+1)
	assertInvalidPointer(t, overPhone.Validate(), "/phone")

	badRole := validEstateAttorneyContact()
	badRole.Role = "broker"
	assertInvalidPointer(t, badRole.Validate(), "/role")

	overID := validEstateAttorneyContact()
	overID.ID = strings.Repeat("x", MaxDocumentIDChars+1)
	assertInvalidPointer(t, overID.Validate(), "/id")

	// Unknown field & explicit blank optional fields rejected on JSON unmarshal.
	var decoded AdvisorContact
	err := json.Unmarshal([]byte(`{"id":"pat","role":"cpa","name":"Pat","linkedRefs":[],"attachment":"abc"}`), &decoded)
	assertInvalidPointer(t, err, "/attachment")

	err = json.Unmarshal([]byte(`{"id":"pat","role":"cpa","name":"Pat","email":"","linkedRefs":[]}`), &decoded)
	assertInvalidPointer(t, err, "/email")
}

func TestDocumentAndAdvisorCRUDRequests(t *testing.T) {
	// SaveDocumentRefRequest from #773 example.
	saveDocRaw := `{"effectiveAt":"2026-05-01","payload":{"id":"deed-a","kind":"deed","title":"Demo home deed","uri":"file:///demo/home-deed.pdf","sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","effectiveDate":"2026-05-01","verifiedAt":"2026-05-02T12:00:00Z","linkedRefs":["property:home","account:main"]}}`
	var saveDoc SaveDocumentRefRequest
	if err := json.Unmarshal([]byte(saveDocRaw), &saveDoc); err != nil {
		t.Fatalf("unmarshal SaveDocumentRefRequest: %v", err)
	}
	canonSave, err := saveDoc.Canonical()
	if err != nil {
		t.Fatalf("Canonical SaveDocumentRefRequest: %v", err)
	}
	if !slices.Equal(canonSave.Payload.LinkedRefs, []AssetRef{"account:main", "property:home"}) {
		t.Fatalf("expected canonical sorted links, got %v", canonSave.Payload.LinkedRefs)
	}

	// Invalid nested payload field carries full JSON Pointer /payload/uri.
	badSaveDoc := saveDoc
	badSaveDoc.Payload.URI = "https://example.com/deed.pdf"
	assertInvalidPointer(t, badSaveDoc.Validate(), "/payload/uri")

	// ArchiveDocumentRefRequest requires expectedRevision.
	var archDoc ArchiveDocumentRefRequest
	err = json.Unmarshal([]byte(`{"id":"deed-a","effectiveAt":"2026-06-01"}`), &archDoc)
	assertInvalidPointer(t, err, "/expectedRevision")

	err = json.Unmarshal([]byte(`{"id":"deed-a","effectiveAt":"2026-06-01","expectedRevision":"1","actorEntityId":"ren"}`), &archDoc)
	if err != nil {
		t.Fatalf("unmarshal valid ArchiveDocumentRefRequest: %v", err)
	}
	if err := archDoc.Validate(); err != nil {
		t.Fatalf("validate ArchiveDocumentRefRequest: %v", err)
	}

	// ListDocumentRefsRequest allows {}, canonical linkedRef, 4-digit taxYear, or both.
	var listDocs ListDocumentRefsRequest
	if err := json.Unmarshal([]byte(`{}`), &listDocs); err != nil || listDocs.Validate() != nil {
		t.Fatalf("empty ListDocumentRefsRequest should be valid: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"linkedRef":"property:home"}`), &listDocs); err != nil || listDocs.Validate() != nil {
		t.Fatalf("filtered ListDocumentRefsRequest should be valid: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"taxYear":2026}`), &listDocs); err != nil || listDocs.Validate() != nil || listDocs.TaxYear != 2026 {
		t.Fatalf("taxYear-filtered ListDocumentRefsRequest should be valid: (%+v, %v)", listDocs, err)
	}
	if err := json.Unmarshal([]byte(`{"linkedRef":"property:home","taxYear":2026}`), &listDocs); err != nil || listDocs.Validate() != nil {
		t.Fatalf("conjunctive ListDocumentRefsRequest should be valid: %v", err)
	}
	err = json.Unmarshal([]byte(`{"linkedRef":"bad"}`), &listDocs)
	assertInvalidPointer(t, err, "/linkedRef")
	err = json.Unmarshal([]byte(`{"taxYear":0}`), &listDocs)
	assertInvalidPointer(t, err, "/taxYear")
	err = json.Unmarshal([]byte(`{"taxYear":999}`), &listDocs)
	assertInvalidPointer(t, err, "/taxYear")
	err = json.Unmarshal([]byte(`{"taxYear":null}`), &listDocs)
	assertInvalidPointer(t, err, "/taxYear")
	assertInvalidPointer(t, (ListDocumentRefsRequest{TaxYear: 10000}).Validate(), "/taxYear")

	// SaveAdvisorContactRequest, GetAdvisorContactRequest, ListAdvisorContactsRequest, ArchiveAdvisorContactRequest.
	saveAdv := SaveAdvisorContactRequest{
		Payload:          validEstateAttorneyContact(),
		EffectiveAt:      "2026-05-01",
		ExpectedRevision: Revision("1"),
		ActorEntityID:    "ren",
		SourceDocID:      "deed-a",
		ProposalID:       "prop-1",
	}
	if err := saveAdv.Validate(); err != nil {
		t.Fatalf("SaveAdvisorContactRequest validate: %v", err)
	}

	var getAdv GetAdvisorContactRequest
	if err := json.Unmarshal([]byte(`{"id":"pat"}`), &getAdv); err != nil || getAdv.Validate() != nil {
		t.Fatalf("GetAdvisorContactRequest valid failed: %v", err)
	}

	var listAdv ListAdvisorContactsRequest
	if err := json.Unmarshal([]byte(`{"role":"estate_attorney","linkedRef":"doc:deed-a"}`), &listAdv); err != nil || listAdv.Validate() != nil {
		t.Fatalf("ListAdvisorContactsRequest valid failed: %v", err)
	}
	badListAdv := ListAdvisorContactsRequest{Role: "unknown"}
	assertInvalidPointer(t, badListAdv.Validate(), "/role")

	var archAdv ArchiveAdvisorContactRequest
	if err := json.Unmarshal([]byte(`{"id":"pat","effectiveAt":"2026-06-01","expectedRevision":"2"}`), &archAdv); err != nil || archAdv.Validate() != nil {
		t.Fatalf("ArchiveAdvisorContactRequest valid failed: %v", err)
	}
	badArchAdv := archAdv
	badArchAdv.ExpectedRevision = Revision("0")
	assertInvalidPointer(t, badArchAdv.Validate(), "/expectedRevision")
}

func TestCheckDocumentsRequestValidation(t *testing.T) {
	// Valid checklist covering all 6 core kinds, including both POA types for the same person.
	req := CheckDocumentsRequest{
		AsOf: "2026-06-30",
		Requirements: []CheckDocumentRequirement{
			{Kind: DocumentKindTrust, LinkedRef: "entity:elm"},
			{Kind: DocumentKindWill, LinkedRef: "entity:ren"},
			{Kind: DocumentKindPOA, LinkedRef: "entity:ren", POAType: POATypeFinancial},
			{Kind: DocumentKindPOA, LinkedRef: "entity:ren", POAType: POATypeMedical},
			{Kind: DocumentKindDeed, LinkedRef: "property:home"},
			{Kind: DocumentKindPolicyDec, LinkedRef: "policy:home"},
			{Kind: DocumentKind1040, LinkedRef: "entity:ren", TaxYear: 2025},
			{Kind: DocumentKind1040, LinkedRef: "entity:ren", TaxYear: 2024},
		},
	}
	if err := req.Validate(); err != nil {
		t.Fatalf("valid CheckDocumentsRequest failed: %v", err)
	}

	// Empty checklist rejected.
	empty := CheckDocumentsRequest{AsOf: "2026-06-30", Requirements: []CheckDocumentRequirement{}}
	assertInvalidPointer(t, empty.Validate(), "/requirements")

	// 100 unique requirements accepted, 101 rejected.
	hundred := make([]CheckDocumentRequirement, MaxCheckDocumentRequirements)
	for i := range hundred {
		hundred[i] = CheckDocumentRequirement{
			Kind:      DocumentKindDeed,
			LinkedRef: AssetRef(fmt.Sprintf("property:p-%03d", i)),
		}
	}
	if err := (CheckDocumentsRequest{AsOf: "2026-06-30", Requirements: hundred}).Validate(); err != nil {
		t.Fatalf("100 unique requirements unexpected error: %v", err)
	}
	overHundred := append(slices.Clone(hundred), CheckDocumentRequirement{Kind: DocumentKindDeed, LinkedRef: "property:overflow"})
	assertInvalidPointer(t, (CheckDocumentsRequest{AsOf: "2026-06-30", Requirements: overHundred}).Validate(), "/requirements")

	// Reject non-core kinds (w2, paystub, statement, capital_improvement, k1, 1099, estimated_tax_receipt, unknown).
	for _, kind := range []DocumentKind{DocumentKindW2, DocumentKindPaystub, DocumentKindStatement, DocumentKindCapitalImprovement, DocumentKindK1, DocumentKind1099, DocumentKindEstimatedTaxReceipt, "other"} {
		bad := CheckDocumentsRequest{
			AsOf:         "2026-06-30",
			Requirements: []CheckDocumentRequirement{{Kind: kind, LinkedRef: "property:home"}},
		}
		assertInvalidPointer(t, bad.Validate(), "/requirements/0/kind")
	}

	// Duplicate expectation rejected at /requirements/1.
	dup := CheckDocumentsRequest{
		AsOf: "2026-06-30",
		Requirements: []CheckDocumentRequirement{
			{Kind: DocumentKindDeed, LinkedRef: "property:home"},
			{Kind: DocumentKindDeed, LinkedRef: "property:home"},
		},
	}
	assertInvalidPointer(t, dup.Validate(), "/requirements/1")

	// Missing required poaType / taxYear in checklist.
	missingPOA := CheckDocumentsRequest{
		AsOf:         "2026-06-30",
		Requirements: []CheckDocumentRequirement{{Kind: DocumentKindPOA, LinkedRef: "entity:ren"}},
	}
	assertInvalidPointer(t, missingPOA.Validate(), "/requirements/0/poaType")

	missing1040 := CheckDocumentsRequest{
		AsOf:         "2026-06-30",
		Requirements: []CheckDocumentRequirement{{Kind: DocumentKind1040, LinkedRef: "entity:ren"}},
	}
	assertInvalidPointer(t, missing1040.Validate(), "/requirements/0/taxYear")

	// Forbidden poaType on non-poa, taxYear on non-1040.
	extraPOA := CheckDocumentsRequest{
		AsOf:         "2026-06-30",
		Requirements: []CheckDocumentRequirement{{Kind: DocumentKindWill, LinkedRef: "entity:ren", POAType: POATypeMedical}},
	}
	assertInvalidPointer(t, extraPOA.Validate(), "/requirements/0/poaType")

	extraTaxYear := CheckDocumentsRequest{
		AsOf:         "2026-06-30",
		Requirements: []CheckDocumentRequirement{{Kind: DocumentKindDeed, LinkedRef: "property:home", TaxYear: 2025}},
	}
	assertInvalidPointer(t, extraTaxYear.Validate(), "/requirements/0/taxYear")

	// Result validation and strict JSON check.
	res := CheckDocumentsResult{
		AsOf:     "2026-06-30",
		Complete: true,
		Checks: []CheckDocumentRow{
			{
				Requirement: CheckDocumentRequirement{Kind: DocumentKindDeed, LinkedRef: "property:home"},
				Status:      CheckDocumentStatusCurrent,
				DocumentIDs: []string{"deed-a"},
			},
		},
	}
	if err := res.Validate(); err != nil {
		t.Fatalf("CheckDocumentsResult validate: %v", err)
	}
	badRow := res
	badRow.Checks = []CheckDocumentRow{
		{
			Requirement: CheckDocumentRequirement{Kind: DocumentKindDeed, LinkedRef: "property:home"},
			Status:      CheckDocumentStatusMissing,
			DocumentIDs: []string{"deed-a"},
		},
	}
	assertInvalidPointer(t, badRow.Validate(), "/checks/0/documentIds")
}

func TestAuditLogTypesAndValidation(t *testing.T) {
	// Strict metadata-only field check on AuditLogEntry via reflection.
	entryType := reflect.TypeOf(AuditLogEntry{})
	gotTags := make([]string, 0, entryType.NumField())
	for i := 0; i < entryType.NumField(); i++ {
		name, _, _ := strings.Cut(entryType.Field(i).Tag.Get("json"), ",")
		gotTags = append(gotTags, name)
	}
	wantTags := []string{"targetRef", "revision", "status", "effectiveAt", "recordedAt", "actorEntityId", "sourceDocId", "proposalId"}
	if !slices.Equal(gotTags, wantTags) {
		t.Fatalf("AuditLogEntry JSON fields = %v, want strictly %v", gotTags, wantTags)
	}

	// Reject payload, uri, or contact fields on AuditLogEntry JSON unmarshal.
	for _, forbidden := range []string{"payload", "uri", "email", "phone", "notes"} {
		raw := fmt.Sprintf(`{"targetRef":{"domain":"document-ref","keyParts":["deed-a"]},"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z",%q:"leak"}`, forbidden)
		var entry AuditLogEntry
		err := json.Unmarshal([]byte(raw), &entry)
		assertInvalidPointer(t, err, "/"+forbidden)
	}

	// Valid AuditLogEntry round-trip with omitted provenance.
	entry := AuditLogEntry{
		TargetRef:   AuditLogTargetRef{Domain: "household-currency-record", KeyParts: []string{"income", "salary"}},
		Revision:    Revision("2"),
		Status:      EnvelopeStatusTombstoned,
		EffectiveAt: "2026-06-01",
		RecordedAt:  "2026-07-01T09:30:00Z",
	}
	if err := entry.Validate(); err != nil {
		t.Fatalf("valid AuditLogEntry error: %v", err)
	}
	entryJSON, err := json.Marshal(entry)
	if err != nil {
		t.Fatalf("marshal AuditLogEntry: %v", err)
	}
	for _, omitted := range []string{`"actorEntityId"`, `"sourceDocId"`, `"proposalId"`} {
		if strings.Contains(string(entryJSON), omitted) {
			t.Fatalf("expected %s omitted, got %s", omitted, entryJSON)
		}
	}

	// AuditLogRequest default limit (50) and valid bounds (1..200).
	var emptyReq AuditLogRequest
	if err := json.Unmarshal([]byte(`{}`), &emptyReq); err != nil {
		t.Fatalf("unmarshal empty AuditLogRequest: %v", err)
	}
	if err := emptyReq.Validate(); err != nil {
		t.Fatalf("validate empty AuditLogRequest: %v", err)
	}
	if emptyReq.EffectiveLimit() != DefaultAuditLogLimit || DefaultAuditLogLimit != 50 {
		t.Fatalf("expected default limit 50, got %d", emptyReq.EffectiveLimit())
	}

	for _, lim := range []int{1, 50, 200} {
		raw := fmt.Sprintf(`{"limit":%d}`, lim)
		var req AuditLogRequest
		if err := json.Unmarshal([]byte(raw), &req); err != nil || req.Validate() != nil {
			t.Fatalf("limit %d should be valid, err=%v", lim, err)
		}
		if req.EffectiveLimit() != lim {
			t.Fatalf("expected effective limit %d, got %d", lim, req.EffectiveLimit())
		}
	}

	// Explicit limit 0, negative, or > 200 rejected on JSON and Go Validate.
	for _, lim := range []int{-1, 0, 201} {
		raw := fmt.Sprintf(`{"limit":%d}`, lim)
		var req AuditLogRequest
		err := json.Unmarshal([]byte(raw), &req)
		assertInvalidPointer(t, err, "/limit")
	}
	assertInvalidPointer(t, (AuditLogRequest{Limit: -1}).Validate(), "/limit")
	assertInvalidPointer(t, (AuditLogRequest{Limit: 201}).Validate(), "/limit")

	// Half-open [recordedFrom, recordedUntil) validation: valid vs empty vs reversed.
	validRange := AuditLogRequest{
		RecordedFrom:  "2026-06-01T00:00:00Z",
		RecordedUntil: "2026-07-01T00:00:00Z",
		TargetRef:     &AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"deed-a"}},
		ActorEntityID: "ren",
		SourceDocID:   "deed-a",
		Limit:         25,
	}
	if err := validRange.Validate(); err != nil {
		t.Fatalf("valid AuditLogRequest range failed: %v", err)
	}

	// Empty interval (equal instants, including via timezone offset equivalence).
	emptyInterval := AuditLogRequest{
		RecordedFrom:  "2026-06-01T00:00:00Z",
		RecordedUntil: "2026-06-01T00:00:00Z",
	}
	assertInvalidPointer(t, emptyInterval.Validate(), "/recordedUntil")

	offsetEqual := AuditLogRequest{
		RecordedFrom:  "2026-06-01T00:00:00Z",
		RecordedUntil: "2026-06-01T02:00:00+02:00",
	}
	assertInvalidPointer(t, offsetEqual.Validate(), "/recordedUntil")

	// Reversed interval.
	reversed := AuditLogRequest{
		RecordedFrom:  "2026-07-01T00:00:00Z",
		RecordedUntil: "2026-06-01T00:00:00Z",
	}
	assertInvalidPointer(t, reversed.Validate(), "/recordedUntil")

	// Invalid targetRef keyParts.
	badTarget := AuditLogRequest{TargetRef: &AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{}}}
	assertInvalidPointer(t, badTarget.Validate(), "/targetRef/keyParts")

	// Deterministic tie-breaking order in CompareAuditLogEntry (including sub-second timestamps and numeric revision).
	e1 := AuditLogEntry{
		TargetRef:   AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"home"}},
		Revision:    Revision("2"),
		Status:      EnvelopeStatusActive,
		EffectiveAt: "2026-06-01",
		RecordedAt:  "2026-07-01T00:00:00Z",
	}
	e2 := AuditLogEntry{
		TargetRef:   AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"home"}},
		Revision:    Revision("10"),
		Status:      EnvelopeStatusActive,
		EffectiveAt: "2026-06-01",
		RecordedAt:  "2026-07-01T00:00:00Z",
	}
	e3 := AuditLogEntry{
		TargetRef:   AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"home"}},
		Revision:    Revision("1"),
		Status:      EnvelopeStatusActive,
		EffectiveAt: "2026-06-01",
		RecordedAt:  "2026-07-01T00:00:00.5Z",
	}
	e0 := AuditLogEntry{
		TargetRef:   AuditLogTargetRef{Domain: "advisor-contact", KeyParts: []string{"home"}},
		Revision:    Revision("1"),
		Status:      EnvelopeStatusActive,
		EffectiveAt: "2026-06-01",
		RecordedAt:  "2026-07-01T00:00:00Z",
	}
	rows := []AuditLogEntry{e3, e2, e1, e0}
	slices.SortFunc(rows, CompareAuditLogEntry)
	if rows[0].TargetRef.Domain != "advisor-contact" ||
		rows[1].Revision != Revision("2") ||
		rows[2].Revision != Revision("10") ||
		rows[3].RecordedAt != "2026-07-01T00:00:00.5Z" {
		t.Fatalf("unexpected CompareAuditLogEntry sort order: %+v", rows)
	}
}
