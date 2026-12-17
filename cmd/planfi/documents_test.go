package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestDocumentsGoAndBinaryParity(t *testing.T) {
	c := isolatedCLI(t)
	ctx := context.Background()

	goDB := filepath.Join(c.dir, "go-documents.sqlite")
	cliDB := filepath.Join(c.dir, "cli-documents.sqlite")

	// Seed identical prerequisite property, entities, and $10.07 Budget opening cash
	// in both DBs to verify C2 operations do not interfere with Budget/Invest state.
	seedPrereqs := func(dbPath string) {
		t.Helper()
		h, err := planning.Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("open %s: %v", dbPath, err)
		}
		defer h.Close()

		if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(10_07), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
			Property: planning.RealEstateProperty{
				ID:                        "home",
				Name:                      "Elm Street Home",
				Kind:                      "primary_residence",
				Owner:                     "Alex & Ren",
				PurchaseDate:              "2020-05-01",
				PurchasePrice:             planning.USDFromCents(550000_00),
				PrimaryResidenceStartDate: "2020-05-01",
				PrimaryResidenceEndDate:   "2026-06-01",
			},
		}); err != nil {
			t.Fatalf("SaveRealEstateProperty: %v", err)
		}
		for _, ent := range []planning.HouseholdEntity{
			{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
			{ID: "ren", Kind: planning.HouseholdEntityPerson, DisplayName: "Ren Rivera"},
		} {
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     ent,
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity(%s): %v", ent.ID, err)
			}
		}
	}
	seedPrereqs(goDB)
	seedPrereqs(cliDB)

	cliOp := func(op, body string) json.RawMessage {
		t.Helper()
		return operationResult(t, c, body, "--db", cliDB, "ops", op, "-")
	}
	type cliErrDetail struct {
		Code, Message, Path, Pointer string
	}
	cliErr := func(op, body string) cliErrDetail {
		t.Helper()
		out, err := c.call(body, "--json", "--db", cliDB, "ops", op, "-")
		if err == nil {
			t.Fatalf("expected CLI error for %s, got success: %s", op, out)
		}
		var env envelope
		if uerr := json.Unmarshal([]byte(out), &env); uerr != nil || env.APIVersion != 1 || env.OK || env.Error == nil {
			t.Fatalf("invalid error envelope for %s: %s (unmarshal=%v)", op, out, uerr)
		}
		return cliErrDetail{
			Code:    env.Error.Code,
			Message: env.Error.Message,
			Path:    env.Error.Path,
			Pointer: env.Error.Pointer,
		}
	}

	h, err := planning.Open(ctx, goDB)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	sha1 := strings.Repeat("1", 64)
	sha2 := strings.Repeat("2", 64)
	sha3 := strings.Repeat("3", 64)

	// 1. Save DocumentRefs covering AC-1 & AC-2 cases (inclusive expiry, unverified deed, financial POA).
	docReqs := []planning.SaveDocumentRefRequest{
		{
			EffectiveAt:   "2026-06-01",
			ActorEntityID: "alex",
			Payload: planning.DocumentRef{
				ID:            "policy-home-2026",
				Kind:          planning.DocumentKindPolicyDec,
				Title:         "Homeowners Policy Declarations",
				URI:           "file:///demo/home-policy-2026.pdf",
				SHA256:        sha1,
				EffectiveDate: "2026-06-01",
				ExpiresOn:     "2026-06-30",
				VerifiedAt:    "2026-06-01T12:00:00Z",
				LinkedRefs:    []planning.AssetRef{"policy:home"},
			},
		},
		{
			EffectiveAt:   "2026-06-01",
			ActorEntityID: "alex",
			Payload: planning.DocumentRef{
				ID:            "home-deed-2026",
				Kind:          planning.DocumentKindDeed,
				Title:         "Elm Street Home Recorded Deed",
				URI:           "file:///demo/home-deed.pdf",
				SHA256:        sha2,
				EffectiveDate: "2026-06-01",
				LinkedRefs:    []planning.AssetRef{"property:home"},
			},
		},
		{
			EffectiveAt:   "2026-06-01",
			ActorEntityID: "alex",
			Payload: planning.DocumentRef{
				ID:            "alex-fin-poa",
				Kind:          planning.DocumentKindPOA,
				Title:         "Alex Financial Power of Attorney",
				URI:           "file:///demo/alex-fin-poa.pdf",
				SHA256:        sha3,
				EffectiveDate: "2026-06-01",
				VerifiedAt:    "2026-06-01T12:30:00Z",
				POAType:       planning.POATypeFinancial,
				LinkedRefs:    []planning.AssetRef{"entity:alex"},
			},
		},
	}
	for _, req := range docReqs {
		goEnv, err := h.SaveDocumentRef(ctx, req)
		if err != nil {
			t.Fatalf("Go SaveDocumentRef(%s): %v", req.Payload.ID, err)
		}
		rawReq, _ := json.Marshal(req)
		var cliEnv planning.VersionedEnvelope[planning.DocumentRef]
		if err := json.Unmarshal(cliOp("save-document-ref", string(rawReq)), &cliEnv); err != nil {
			t.Fatal(err)
		}
		if cliEnv.Revision != goEnv.Revision || cliEnv.Status != goEnv.Status || cliEnv.Payload.ID != goEnv.Payload.ID || cliEnv.Payload.SHA256 != goEnv.Payload.SHA256 {
			t.Fatalf("document %s mismatch: go=%+v cli=%+v", req.Payload.ID, goEnv, cliEnv)
		}
	}

	// Verify get-document-ref and list-document-refs (filtered) parity.
	goDocs, err := h.ListDocumentRefs(ctx, planning.ListDocumentRefsRequest{LinkedRef: "property:home"})
	if err != nil {
		t.Fatal(err)
	}
	var cliDocs []planning.VersionedEnvelope[planning.DocumentRef]
	if err := json.Unmarshal(cliOp("list-document-refs", `{"linkedRef":"property:home"}`), &cliDocs); err != nil {
		t.Fatal(err)
	}
	if len(goDocs) != 1 || len(cliDocs) != 1 || cliDocs[0].Payload.ID != goDocs[0].Payload.ID {
		t.Fatalf("list-document-refs mismatch: go=%+v cli=%+v", goDocs, cliDocs)
	}
	var cliGotDoc planning.VersionedEnvelope[planning.DocumentRef]
	if err := json.Unmarshal(cliOp("get-document-ref", `{"id":"home-deed-2026"}`), &cliGotDoc); err != nil {
		t.Fatal(err)
	}
	if cliGotDoc.Payload.URI != "file:///demo/home-deed.pdf" {
		t.Fatalf("unexpected get-document-ref payload: %+v", cliGotDoc.Payload)
	}

	// 2. Save AdvisorContact with sourceDocId provenance linking back to home-deed-2026.
	advReq := planning.SaveAdvisorContactRequest{
		EffectiveAt:   "2026-06-01",
		ActorEntityID: "alex",
		SourceDocID:   "home-deed-2026",
		Payload: planning.AdvisorContact{
			ID:         "cpa-pat",
			Role:       planning.AdvisorRoleCPA,
			Name:       "Pat Chen",
			Firm:       "Example Tax Advisory",
			Email:      "pat@example.invalid",
			Phone:      "555-0100",
			Notes:      "Annual federal return review.",
			LinkedRefs: []planning.AssetRef{"property:home", "doc:home-deed-2026"},
		},
	}
	goAdv, err := h.SaveAdvisorContact(ctx, advReq)
	if err != nil {
		t.Fatal(err)
	}
	rawAdvReq, _ := json.Marshal(advReq)
	var cliAdv planning.VersionedEnvelope[planning.AdvisorContact]
	if err := json.Unmarshal(cliOp("save-advisor-contact", string(rawAdvReq)), &cliAdv); err != nil {
		t.Fatal(err)
	}
	if cliAdv.Revision != goAdv.Revision || cliAdv.Payload.ID != goAdv.Payload.ID || len(cliAdv.Payload.LinkedRefs) != 2 {
		t.Fatalf("advisor mismatch: go=%+v cli=%+v", goAdv, cliAdv)
	}

	var cliAdvs []planning.VersionedEnvelope[planning.AdvisorContact]
	if err := json.Unmarshal(cliOp("list-advisor-contacts", `{"role":"cpa","linkedRef":"doc:home-deed-2026"}`), &cliAdvs); err != nil {
		t.Fatal(err)
	}
	if len(cliAdvs) != 1 || cliAdvs[0].Payload.ID != "cpa-pat" {
		t.Fatalf("list-advisor-contacts mismatch: %+v", cliAdvs)
	}
	var cliGotAdv planning.VersionedEnvelope[planning.AdvisorContact]
	if err := json.Unmarshal(cliOp("get-advisor-contact", `{"id":"cpa-pat"}`), &cliGotAdv); err != nil {
		t.Fatal(err)
	}
	if cliGotAdv.Payload.Email != "pat@example.invalid" {
		t.Fatalf("unexpected get-advisor-contact payload: %+v", cliGotAdv.Payload)
	}

	// 3. CheckDocuments parity across June 30 (inclusive expiry) and July 1 (expired)
	//    plus unverified, missing, and unknown_target statuses.
	checkReq1 := planning.CheckDocumentsRequest{
		AsOf: "2026-06-30",
		Requirements: []planning.CheckDocumentRequirement{
			{Kind: planning.DocumentKindPolicyDec, LinkedRef: "policy:home"},
			{Kind: planning.DocumentKindDeed, LinkedRef: "property:home"},
			{Kind: planning.DocumentKindPOA, LinkedRef: "entity:alex", POAType: planning.POATypeFinancial},
			{Kind: planning.DocumentKind1040, LinkedRef: "entity:ren", TaxYear: 2025},
			{Kind: planning.DocumentKindDeed, LinkedRef: "property:missing"},
		},
	}
	goCheck1, err := h.CheckDocuments(ctx, checkReq1)
	if err != nil {
		t.Fatal(err)
	}
	goCheck1Bytes, _ := json.Marshal(goCheck1)
	rawCheckReq1, _ := json.Marshal(checkReq1)
	cliCheck1Raw := cliOp("check-documents", string(rawCheckReq1))
	if !bytes.Equal(goCheck1Bytes, cliCheck1Raw) {
		t.Fatalf("June 30 check-documents mismatch:\nGo : %s\nCLI: %s", string(goCheck1Bytes), string(cliCheck1Raw))
	}
	if goCheck1.Complete ||
		goCheck1.Checks[0].Status != planning.CheckDocumentStatusCurrent ||
		goCheck1.Checks[1].Status != planning.CheckDocumentStatusUnverified ||
		goCheck1.Checks[2].Status != planning.CheckDocumentStatusCurrent ||
		goCheck1.Checks[3].Status != planning.CheckDocumentStatusMissing ||
		goCheck1.Checks[4].Status != planning.CheckDocumentStatusUnknownTarget {
		t.Fatalf("unexpected June 30 check-documents result: %+v", goCheck1)
	}
	for _, secret := range []string{"file:///", "pat@example.invalid", "555-0100"} {
		if strings.Contains(string(cliCheck1Raw), secret) {
			t.Fatalf("check-documents output leaked private detail %q: %s", secret, string(cliCheck1Raw))
		}
	}

	// July 1 crosses policy:home expiry boundary.
	checkReq2 := planning.CheckDocumentsRequest{
		AsOf: "2026-07-01",
		Requirements: []planning.CheckDocumentRequirement{
			{Kind: planning.DocumentKindPolicyDec, LinkedRef: "policy:home"},
		},
	}
	goCheck2, err := h.CheckDocuments(ctx, checkReq2)
	if err != nil {
		t.Fatal(err)
	}
	goCheck2Bytes, _ := json.Marshal(goCheck2)
	rawCheckReq2, _ := json.Marshal(checkReq2)
	cliCheck2Raw := cliOp("check-documents", string(rawCheckReq2))
	if !bytes.Equal(goCheck2Bytes, cliCheck2Raw) {
		t.Fatalf("July 1 check-documents mismatch:\nGo : %s\nCLI: %s", string(goCheck2Bytes), string(cliCheck2Raw))
	}
	if goCheck2.Complete || goCheck2.Checks[0].Status != planning.CheckDocumentStatusExpired {
		t.Fatalf("expected policy:home expired on 2026-07-01, got %+v", goCheck2)
	}

	// Renew policy and verify deed -> complete: true on 2026-07-01.
	renewPolicyReq := planning.SaveDocumentRefRequest{
		EffectiveAt:      "2026-07-01",
		ExpectedRevision: "1",
		ActorEntityID:    "alex",
		Payload: planning.DocumentRef{
			ID:            "policy-home-2026",
			Kind:          planning.DocumentKindPolicyDec,
			Title:         "Homeowners Policy Declarations Renewed",
			URI:           "file:///demo/home-policy-2027.pdf",
			SHA256:        strings.Repeat("4", 64),
			EffectiveDate: "2026-07-01",
			ExpiresOn:     "2027-06-30",
			VerifiedAt:    "2026-07-01T09:00:00Z",
			LinkedRefs:    []planning.AssetRef{"policy:home"},
		},
	}
	verifyDeedReq := planning.SaveDocumentRefRequest{
		EffectiveAt:      "2026-07-01",
		ExpectedRevision: "1",
		ActorEntityID:    "alex",
		Payload: planning.DocumentRef{
			ID:            "home-deed-2026",
			Kind:          planning.DocumentKindDeed,
			Title:         "Elm Street Home Recorded Deed",
			URI:           "file:///demo/home-deed.pdf",
			SHA256:        sha2,
			EffectiveDate: "2026-06-01",
			VerifiedAt:    "2026-07-01T09:05:00Z",
			LinkedRefs:    []planning.AssetRef{"property:home"},
		},
	}
	for _, req := range []planning.SaveDocumentRefRequest{renewPolicyReq, verifyDeedReq} {
		if _, err := h.SaveDocumentRef(ctx, req); err != nil {
			t.Fatal(err)
		}
		rawReq, _ := json.Marshal(req)
		cliOp("save-document-ref", string(rawReq))
	}

	checkReq3 := planning.CheckDocumentsRequest{
		AsOf: "2026-07-01",
		Requirements: []planning.CheckDocumentRequirement{
			{Kind: planning.DocumentKindPolicyDec, LinkedRef: "policy:home"},
			{Kind: planning.DocumentKindDeed, LinkedRef: "property:home"},
		},
	}
	goCheck3, err := h.CheckDocuments(ctx, checkReq3)
	if err != nil {
		t.Fatal(err)
	}
	goCheck3Bytes, _ := json.Marshal(goCheck3)
	rawCheckReq3, _ := json.Marshal(checkReq3)
	cliCheck3Raw := cliOp("check-documents", string(rawCheckReq3))
	if !bytes.Equal(goCheck3Bytes, cliCheck3Raw) || !goCheck3.Complete {
		t.Fatalf("renewed check-documents mismatch or incomplete:\nGo : %s\nCLI: %s", string(goCheck3Bytes), string(cliCheck3Raw))
	}

	// 4. AuditLog parity: filtered by sourceDocId and limit-1 cursor pagination across domains.
	srcAuditReq := planning.AuditLogRequest{SourceDocID: "home-deed-2026"}
	goSrcAudit, err := h.AuditLog(ctx, srcAuditReq)
	if err != nil {
		t.Fatal(err)
	}
	var cliSrcAudit planning.AuditLogResult
	if err := json.Unmarshal(cliOp("audit-log", `{"sourceDocId":"home-deed-2026"}`), &cliSrcAudit); err != nil {
		t.Fatal(err)
	}
	if len(goSrcAudit.Entries) != 1 || len(cliSrcAudit.Entries) != 1 ||
		cliSrcAudit.Entries[0].TargetRef.Domain != "advisor-contact" ||
		cliSrcAudit.Entries[0].TargetRef.KeyParts[0] != "cpa-pat" ||
		len(cliSrcAudit.CoveredDomains) != len(goSrcAudit.CoveredDomains) {
		t.Fatalf("sourceDocId audit-log mismatch: go=%+v cli=%+v", goSrcAudit, cliSrcAudit)
	}

	// Walk all actorEntityId="alex" revisions one page at a time (limit: 1) via CLI and compare count & targets with Go.
	goAllAlex, err := h.AuditLog(ctx, planning.AuditLogRequest{ActorEntityID: "alex"})
	if err != nil {
		t.Fatal(err)
	}
	var cliPaginated []planning.AuditLogEntry
	cursor := ""
	for {
		req := planning.AuditLogRequest{ActorEntityID: "alex", Limit: 1, After: cursor}
		rawReq, _ := json.Marshal(req)
		pageRaw := cliOp("audit-log", string(rawReq))
		for _, secret := range []string{"file:///", "pat@example.invalid", "555-0100"} {
			if strings.Contains(string(pageRaw), secret) {
				t.Fatalf("audit-log output leaked private detail %q: %s", secret, string(pageRaw))
			}
		}
		var page planning.AuditLogResult
		if err := json.Unmarshal(pageRaw, &page); err != nil {
			t.Fatal(err)
		}
		cliPaginated = append(cliPaginated, page.Entries...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if len(cliPaginated) != len(goAllAlex.Entries) || len(cliPaginated) != 6 {
		t.Fatalf("paginated audit-log len mismatch: cli=%d go=%d (want 6)", len(cliPaginated), len(goAllAlex.Entries))
	}

	// 5. Canonical structured errors on CLI binary.
	dupErr := cliErr("save-advisor-contact", `{"effectiveAt":"2026-07-01","payload":{"id":"cpa-pat","role":"cpa","name":"Dup","linkedRefs":[]}}`)
	if dupErr.Code != "already_exists" {
		t.Fatalf("duplicate advisor error = %+v, want already_exists", dupErr)
	}
	notFoundErr := cliErr("get-document-ref", `{"id":"no-such-doc"}`)
	if notFoundErr.Code != "not_found" {
		t.Fatalf("missing doc error = %+v, want not_found", notFoundErr)
	}
	conflictErr := cliErr("archive-document-ref", `{"id":"home-deed-2026","effectiveAt":"2026-07-02","expectedRevision":"1"}`)
	if conflictErr.Code != "revision_conflict" {
		t.Fatalf("stale archive doc error = %+v, want revision_conflict", conflictErr)
	}
	uriErr := cliErr("save-document-ref", `{"effectiveAt":"2026-07-01","payload":{"id":"bad","kind":"deed","title":"Bad","uri":"https://example.invalid/bad.pdf","sha256":"`+sha1+`","effectiveDate":"2026-07-01","linkedRefs":[]}}`)
	if uriErr.Code != "invalid_input" || uriErr.Pointer != "/payload/uri" {
		t.Fatalf("bad URI error = %+v, want invalid_input at /payload/uri", uriErr)
	}

	// 6. Archive lifecycle + verify existing apiVersion: 1 consumers remain intact.
	goArchAdv, err := h.ArchiveAdvisorContact(ctx, planning.ArchiveAdvisorContactRequest{
		ID:               "cpa-pat",
		EffectiveAt:      "2026-07-02",
		ExpectedRevision: "1",
		ActorEntityID:    "alex",
	})
	if err != nil {
		t.Fatal(err)
	}
	var cliArchAdv planning.VersionedEnvelope[planning.AdvisorContact]
	if err := json.Unmarshal(cliOp("archive-advisor-contact", `{"id":"cpa-pat","effectiveAt":"2026-07-02","expectedRevision":"1","actorEntityId":"alex"}`), &cliArchAdv); err != nil {
		t.Fatal(err)
	}
	if cliArchAdv.Status != planning.EnvelopeStatusTombstoned || cliArchAdv.Revision != "2" || cliArchAdv.Revision != goArchAdv.Revision {
		t.Fatalf("archive advisor mismatch: go=%+v cli=%+v", goArchAdv, cliArchAdv)
	}

	goArchDoc, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
		ID:               "home-deed-2026",
		EffectiveAt:      "2026-07-02",
		ExpectedRevision: "2",
		ActorEntityID:    "alex",
	})
	if err != nil {
		t.Fatal(err)
	}
	var cliArchDoc planning.VersionedEnvelope[planning.DocumentRef]
	if err := json.Unmarshal(cliOp("archive-document-ref", `{"id":"home-deed-2026","effectiveAt":"2026-07-02","expectedRevision":"2","actorEntityId":"alex"}`), &cliArchDoc); err != nil {
		t.Fatal(err)
	}
	if cliArchDoc.Status != planning.EnvelopeStatusTombstoned || cliArchDoc.Revision != "3" || cliArchDoc.Revision != goArchDoc.Revision {
		t.Fatalf("archive doc mismatch: go=%+v cli=%+v", goArchDoc, cliArchDoc)
	}

	// Verify Budget $10.07 opening cash, apiVersion: 1 forecast, and HouseholdState C2 counts remain intact.
	var month planning.BudgetMonth
	if err := json.Unmarshal(cliOp("budget-month", `{"month":"2026-06"}`), &month); err != nil {
		t.Fatal(err)
	}
	if openVal, ok := month.Opening.Value(); !ok || openVal != planning.USDFromCents(10_07) {
		t.Fatalf("Budget opening cash mutated: %+v", month.Opening)
	}

	sampleForecast := c.must("", "ops", "sample", "forecast")
	forecastRaw := operationResult(t, c, sampleForecast, "ops", "forecast", "-")
	var rows []planning.MonthBalance
	if err := json.Unmarshal(forecastRaw, &rows); err != nil || len(rows) != 13 {
		t.Fatalf("existing apiVersion: 1 forecast consumer failed: len=%d err=%v", len(rows), err)
	}

	goState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var cliState planning.HouseholdState
	if err := json.Unmarshal(cliOp("household-state", `{}`), &cliState); err != nil {
		t.Fatal(err)
	}
	if cliState.Documents.Count != goState.Documents.Count || cliState.Advisors.Count != goState.Advisors.Count {
		t.Fatalf("HouseholdState C2 count mismatch: go=%+v cli=%+v", goState, cliState)
	}
	// Current-table counts: 2 active docs (policy-home-2026, alex-fin-poa) and 0 active advisors.
	if cliState.Documents.Count != 2 || cliState.Advisors.Count != 0 {
		t.Fatalf("unexpected HouseholdState C2 counts: docs=%d advisors=%d", cliState.Documents.Count, cliState.Advisors.Count)
	}
	// Verify immutable revision history retains all 8 actor="alex" revisions including both tombstones.
	var postArchiveAudit planning.AuditLogResult
	if err := json.Unmarshal(cliOp("audit-log", `{"actorEntityId":"alex"}`), &postArchiveAudit); err != nil {
		t.Fatal(err)
	}
	if len(postArchiveAudit.Entries) != 8 {
		t.Fatalf("expected 8 immutable revisions for actor alex (incl. 2 tombstones), got %d", len(postArchiveAudit.Entries))
	}
}
