package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("evidence", runEvidenceOperationContracts)
}

func seedEvidenceContractHousehold(h *contractHarness) {
	type object = contractObject
	h.run("save-household-entity", object{
		"effectiveAt": "2026-01-01",
		"payload": object{
			"id":          "alex",
			"kind":        "person",
			"displayName": "Alex Rivera",
		},
	})
	h.run("save-household-entity", object{
		"effectiveAt": "2026-01-01",
		"payload": object{
			"id":          "sam",
			"kind":        "person",
			"displayName": "Sam Rivera",
		},
	})
	h.run("save-insurance-policy", object{
		"effectiveAt": "2026-06-01",
		"payload": object{
			"id":                "term-20y",
			"kind":              "term_life",
			"carrier":           "Example Mutual Life",
			"policyNumber":      "TL-2026-0099",
			"employerSponsored": false,
			"insuredEntityId":   "alex",
			"ownerEntityId":     "alex",
			"coverageAmount":    object{"currency": "USD", "amount": "1500000.00"},
			"deductible":        object{"currency": "USD", "amount": "500.00"},
			"annualPremium":     object{"currency": "USD", "amount": "1420.50"},
			"renewalDate":       "2026-06-01",
			"termEndDate":       "2046-06-01",
			"beneficiaries": object{
				"primary": []any{
					object{"entityId": "sam", "bps": 10000},
				},
			},
		},
	})
	h.run("save-document-ref", object{
		"effectiveAt": "2026-06-15",
		"payload": object{
			"id":            "doc-policy-dec-2026",
			"kind":          "policy_dec",
			"title":         "Example Mutual 20-Year Term Declarations",
			"uri":           "file:///demo/private-term-20y-dec-2026.pdf",
			"sha256":        strings.Repeat("a", 64),
			"effectiveDate": "2026-06-15",
			"linkedRefs":    []any{"policy:term-20y"},
		},
	})
}

func runEvidenceOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	seedEvidenceContractHousehold(h)

	// 1-5: save-evidence-ref -> get-evidence-ref -> list-evidence-refs -> verify-evidence-ref -> archive-evidence-ref.
	savedRef := h.run("save-evidence-ref", h.examples["save-evidence-ref"]).(object)
	if savedRef["status"] != "active" || savedRef["revision"] != "1" {
		t.Fatalf("unexpected save-evidence-ref result: %+v", savedRef)
	}
	savedPayload := savedRef["payload"].(object)
	if savedPayload["canonicalValue"] != "usd:150000000" || savedPayload["documentSha256"] != strings.Repeat("a", 64) {
		t.Fatalf("unexpected save-evidence-ref payload: %+v", savedPayload)
	}

	gotRef := h.run("get-evidence-ref", h.examples["get-evidence-ref"]).(object)
	if gotRef["revision"] != "1" || gotRef["payload"].(object)["id"] != "ev-policy-death-benefit" {
		t.Fatalf("unexpected get-evidence-ref result: %+v", gotRef)
	}

	listedRefs := h.run("list-evidence-refs", h.examples["list-evidence-refs"]).([]any)
	if len(listedRefs) != 1 {
		t.Fatalf("list-evidence-refs len = %d, want 1", len(listedRefs))
	}

	verifiedRef := h.run("verify-evidence-ref", h.examples["verify-evidence-ref"]).(object)
	if verifiedRef["revision"] != "2" || verifiedRef["payload"].(object)["verificationStatus"] != "verified" ||
		verifiedRef["payload"].(object)["qualityState"] != "authoritative_observed" {
		t.Fatalf("unexpected verify-evidence-ref result: %+v", verifiedRef)
	}

	archivedRef := h.run("archive-evidence-ref", h.examples["archive-evidence-ref"]).(object)
	if archivedRef["status"] != "tombstoned" || archivedRef["revision"] != "3" {
		t.Fatalf("unexpected archive-evidence-ref result: %+v", archivedRef)
	}

	// 6-8: intake-document-extraction -> get-extraction-intake -> list-extraction-intakes.
	intakeRes := h.run("intake-document-extraction", h.examples["intake-document-extraction"]).(object)
	if intakeRes["status"] != "created" || intakeRes["dryRun"] != false || intakeRes["createdEvidenceCount"] != float64(1) {
		t.Fatalf("unexpected intake-document-extraction result: %+v", intakeRes)
	}
	gotIntake := h.run("get-extraction-intake", h.examples["get-extraction-intake"]).(object)
	if gotIntake["revision"] != "1" || gotIntake["payload"].(object)["id"] != "intake-policy-dec-2026" {
		t.Fatalf("unexpected get-extraction-intake result: %+v", gotIntake)
	}
	listedIntakes := h.run("list-extraction-intakes", h.examples["list-extraction-intakes"]).([]any)
	if len(listedIntakes) != 1 {
		t.Fatalf("list-extraction-intakes len = %d, want 1", len(listedIntakes))
	}

	// 9-10: Seed two conflicting observations on /annualPremiumUsd, then assess-evidence-conflicts and resolve-evidence-conflict.
	h.run("save-evidence-ref", object{
		"effectiveAt":   "2026-06-15",
		"actorEntityId": "alex",
		"payload": object{
			"id":                 "ev-premium-verified",
			"targetRef":          "policy:term-20y",
			"fieldPath":          "/annualPremiumUsd",
			"value":              object{"kind": "usd", "usd": object{"currency": "USD", "amount": "1420.50"}},
			"documentRefId":      "doc-policy-dec-2026",
			"locator":            object{"pageStart": 1, "section": "Premium Schedule"},
			"effectiveDate":      "2026-06-15",
			"observedAt":         "2026-06-15T12:00:00Z",
			"extractionMethod":   "ocr_extraction",
			"qualityState":       "unverified_extraction",
			"verificationStatus": "unverified",
		},
	})
	h.run("save-evidence-ref", object{
		"effectiveAt":   "2026-06-15",
		"actorEntityId": "alex",
		"payload": object{
			"id":                 "ev-premium-alt",
			"targetRef":          "policy:term-20y",
			"fieldPath":          "/annualPremiumUsd",
			"value":              object{"kind": "usd", "usd": object{"currency": "USD", "amount": "1766.17"}},
			"documentRefId":      "doc-policy-dec-2026",
			"locator":            object{"pageStart": 2, "section": "Billing Summary"},
			"effectiveDate":      "2026-06-15",
			"observedAt":         "2026-06-15T12:05:00Z",
			"extractionMethod":   "llm_extraction",
			"qualityState":       "unverified_extraction",
			"verificationStatus": "unverified",
		},
	})

	assessed := h.run("assess-evidence-conflicts", h.examples["assess-evidence-conflicts"]).(object)
	summary := assessed["summary"].(object)
	if summary["conflictingFields"] != float64(1) {
		t.Fatalf("assess-evidence-conflicts summary = %+v, want conflictingFields=1", summary)
	}
	var foundPremiumConflict bool
	for _, rawField := range assessed["fields"].([]any) {
		f := rawField.(object)
		if f["fieldPath"] == "/annualPremiumUsd" {
			foundPremiumConflict = true
			if f["effectiveState"] != "conflicting" || f["requiresHumanApproval"] != true {
				t.Fatalf("unexpected /annualPremiumUsd assessment: %+v", f)
			}
			delta := f["disagreementDeltaUsd"].(object)
			if delta["currency"] != "USD" || delta["amount"] != "345.67" {
				t.Fatalf("disagreementDeltaUsd = %+v, want $345.67", delta)
			}
		}
	}
	if !foundPremiumConflict {
		t.Fatalf("assess-evidence-conflicts did not return /annualPremiumUsd conflict: %+v", assessed)
	}

	resolved := h.run("resolve-evidence-conflict", h.examples["resolve-evidence-conflict"]).(object)
	winEnv := resolved["winningEvidence"].(object)
	if winEnv["revision"] != "2" || winEnv["payload"].(object)["id"] != "ev-premium-verified" ||
		winEnv["payload"].(object)["verificationStatus"] != "verified" {
		t.Fatalf("unexpected resolve-evidence-conflict winningEvidence: %+v", winEnv)
	}
	losers := resolved["updatedLosers"].([]any)
	if len(losers) != 1 || losers[0].(object)["payload"].(object)["verificationStatus"] != "superseded" {
		t.Fatalf("unexpected resolve-evidence-conflict updatedLosers: %+v", losers)
	}

	// 11: discover-missing-evidence (strictly URI-free and PII-free).
	missing := h.run("discover-missing-evidence", h.examples["discover-missing-evidence"]).(object)
	missingBytes, err := json.Marshal(missing)
	if err != nil {
		t.Fatal(err)
	}
	missingText := string(missingBytes)
	if strings.Contains(missingText, "file:///") || strings.Contains(missingText, `"uri"`) {
		t.Fatalf("discover-missing-evidence leaked document URI: %s", missingText)
	}
}

func TestEvidenceOps(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	t.Run("catalog_and_draft_2020_12_schemas", func(t *testing.T) {
		var catalog []struct {
			Name            string `json:"name"`
			Domain          string `json:"domain"`
			HouseholdAccess string `json:"householdAccess"`
			Description     string `json:"description"`
		}
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "evidence"), &catalog); err != nil {
			t.Fatal(err)
		}

		wantOps := []struct {
			name   string
			access string
		}{
			{"archive-evidence-ref", "write"},
			{"assess-evidence-conflicts", "read"},
			{"discover-missing-evidence", "read"},
			{"get-evidence-ref", "read"},
			{"get-extraction-intake", "read"},
			{"intake-document-extraction", "write"},
			{"list-evidence-refs", "read"},
			{"list-extraction-intakes", "read"},
			{"resolve-evidence-conflict", "write"},
			{"save-evidence-ref", "write"},
			{"verify-evidence-ref", "write"},
		}
		if len(catalog) != len(wantOps) {
			t.Fatalf("evidence catalog len = %d, want %d: %+v", len(catalog), len(wantOps), catalog)
		}
		readCount, writeCount := 0, 0
		for i, want := range wantOps {
			got := catalog[i]
			if got.Name != want.name || got.Domain != "evidence" || got.HouseholdAccess != want.access || got.Description == "" {
				t.Fatalf("evidence catalog[%d] = %+v, want name=%s domain=evidence access=%s", i, got, want.name, want.access)
			}
			if got.HouseholdAccess == "read" {
				readCount++
			} else if got.HouseholdAccess == "write" {
				writeCount++
			}
		}
		if readCount != 6 || writeCount != 5 {
			t.Fatalf("evidence read=%d write=%d, want 6 read and 5 write", readCount, writeCount)
		}

		schemas := make(map[string]struct{ req, res *jsonschema.Resolved }, len(wantOps))
		for _, op := range wantOps {
			var fullSpec struct {
				RequestSchema jsonschema.Schema `json:"requestSchema"`
				ResultSchema  jsonschema.Schema `json:"resultSchema"`
			}
			fullRaw := mustCommand(t, cfg, "", "", "ops", "schema", op.name)
			if err := json.Unmarshal(fullRaw, &fullSpec); err != nil {
				t.Fatalf("%s full schema unmarshal: %v", op.name, err)
			}
			if fullSpec.RequestSchema.Schema != "https://json-schema.org/draft/2020-12/schema" ||
				fullSpec.ResultSchema.Schema != "https://json-schema.org/draft/2020-12/schema" {
				t.Fatalf("%s schema not Draft 2020-12", op.name)
			}
			reqResolved, err := fullSpec.RequestSchema.Resolve(nil)
			if err != nil {
				t.Fatalf("%s request schema resolve: %v", op.name, err)
			}
			resResolved, err := fullSpec.ResultSchema.Resolve(nil)
			if err != nil {
				t.Fatalf("%s result schema resolve: %v", op.name, err)
			}
			schemas[op.name] = struct{ req, res *jsonschema.Resolved }{req: reqResolved, res: resResolved}

			var sample any
			if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "sample", op.name), &sample); err != nil {
				t.Fatalf("%s sample unmarshal: %v", op.name, err)
			}
			if err := reqResolved.Validate(sample); err != nil {
				t.Fatalf("%s sample failed request schema validation: %v", op.name, err)
			}

			var compactSpec map[string]any
			if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "-compact", op.name), &compactSpec); err != nil {
				t.Fatalf("%s compact schema unmarshal: %v", op.name, err)
			}
		}

		// Negative Draft 2020-12 schema assertions.
		if err := schemas["save-evidence-ref"].req.Validate(map[string]any{
			"effectiveAt":  "2026-06-15",
			"rawPdfBase64": "JVBERi0xLjQ=",
			"payload": map[string]any{
				"id":                 "ev-extra",
				"targetRef":          "policy:term-20y",
				"fieldPath":          "/coverageUsd",
				"value":              map[string]any{"kind": "usd", "usd": map[string]any{"currency": "USD", "amount": "100.00"}},
				"effectiveDate":      "2026-06-15",
				"observedAt":         "2026-06-15T12:00:00Z",
				"extractionMethod":   "manual_entry",
				"qualityState":       "estimated",
				"verificationStatus": "unverified",
			},
		}); err == nil {
			t.Fatal("save-evidence-ref request schema accepted unknown top-level rawPdfBase64 field")
		}

		if err := schemas["save-evidence-ref"].req.Validate(map[string]any{
			"effectiveAt": "2026-06-15",
			"payload": map[string]any{
				"id":                 "ev-bad-val",
				"targetRef":          "policy:term-20y",
				"fieldPath":          "/coverageUsd",
				"value":              map[string]any{"kind": "usd", "usd": map[string]any{"currency": "USD", "amount": "100.00"}, "bps": 500},
				"effectiveDate":      "2026-06-15",
				"observedAt":         "2026-06-15T12:00:00Z",
				"extractionMethod":   "manual_entry",
				"qualityState":       "estimated",
				"verificationStatus": "unverified",
			},
		}); err == nil {
			t.Fatal("save-evidence-ref request schema accepted EvidenceValue with multiple typed fields")
		}

		if err := schemas["verify-evidence-ref"].req.Validate(map[string]any{
			"id":                  "ev-1",
			"action":              "reject",
			"verifiedByEntityId":  "alex",
			"verifiedAt":          "2026-06-16T09:00:00Z",
			"promoteQualityState": "authoritative_observed",
			"expectedRevision":    "1",
		}); err == nil {
			t.Fatal("verify-evidence-ref request schema accepted promoteQualityState with action=reject")
		}

		if err := schemas["resolve-evidence-conflict"].req.Validate(map[string]any{
			"targetRef":          "policy:term-20y",
			"fieldPath":          "/annualPremiumUsd",
			"effectiveDate":      "2026-06-15",
			"rejectAll":          true,
			"winningEvidenceId":  "ev-1",
			"resolutionPolicy":   "human_approval",
			"resolvedByEntityId": "alex",
			"resolvedAt":         "2026-06-16T10:00:00Z",
			"reason":             "Invalid combination.",
			"expectedRevisions":  map[string]any{"ev-1": "1"},
		}); err == nil {
			t.Fatal("resolve-evidence-conflict request schema accepted rejectAll=true with winningEvidenceId")
		}

		if err := schemas["discover-missing-evidence"].res.Validate(map[string]any{
			"asOf":     "2026-06-16",
			"complete": false,
			"summary": map[string]any{
				"totalItems":                 1,
				"missingCount":               1,
				"unverifiedCount":            0,
				"conflictingCount":           0,
				"staleCount":                 0,
				"humanApprovalRequiredCount": 0,
			},
			"items": []any{
				map[string]any{
					"code":                  "missing_evidence",
					"priority":              "high",
					"scope":                 "insurance_risk",
					"targetRef":             "policy:term-20y",
					"fieldPath":             "/coverageUsd",
					"currentState":          "missing",
					"factDescription":       "Missing coverage evidence",
					"whyRequired":           "Needed for risk audit",
					"affectedCalculations":  []any{"assess-household-risk"},
					"requiresVerification":  true,
					"requiresHumanApproval": false,
					"suggestedAction":       "Upload policy dec",
					"uri":                   "file:///leaked.pdf",
				},
			},
		}); err == nil {
			t.Fatal("discover-missing-evidence result schema accepted unexpected uri field")
		}
	})

	t.Run("wire_round_trips_exact_cents_and_rejections", func(t *testing.T) {
		db := filepath.Join(t.TempDir(), "evidence-wire.sqlite")

		// Seed entities, policy, advisor (with PII canary), and document (with URI canary).
		mustCommand(t, cfg, db, `{"effectiveAt":"2026-01-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}`, "ops", "save-household-entity")
		mustCommand(t, cfg, db, `{"effectiveAt":"2026-01-01","payload":{"id":"sam","kind":"person","displayName":"Sam Rivera"}}`, "ops", "save-household-entity")
		mustCommand(t, cfg, db, `{"effectiveAt":"2026-06-01","payload":{"id":"term-20y","kind":"term_life","carrier":"Example Mutual","policyNumber":"TL-99","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1234567.89"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"1420.50"},"renewalDate":"2026-06-01","termEndDate":"2046-06-01","beneficiaries":{"primary":[{"entityId":"sam","bps":10000}]}}}`, "ops", "save-insurance-policy")
		mustCommand(t, cfg, db, `{"effectiveAt":"2026-06-01","payload":{"id":"doc-dec-1","kind":"policy_dec","title":"Policy Declarations 2026","uri":"file:///demo/canary-secret-path-999.pdf","sha256":"`+strings.Repeat("b", 64)+`","effectiveDate":"2026-06-01","linkedRefs":["policy:term-20y"]}}`, "ops", "save-document-ref")
		mustCommand(t, cfg, db, `{"effectiveAt":"2026-06-01","payload":{"id":"adv-ins","role":"insurance","name":"Canary Broker","firm":"Canary Agency","email":"canary-broker@example.invalid","phone":"555-0199","linkedRefs":["policy:term-20y"]}}`, "ops", "save-advisor-contact")

		// Exact-cent USD wire fidelity on save-evidence-ref + get-evidence-ref + list-evidence-refs.
		savedRaw := mustCommand(t, cfg, db, `{
			"effectiveAt": "2026-06-15",
			"actorEntityId": "alex",
			"payload": {
				"id": "ev-cent-exact",
				"targetRef": "policy:term-20y",
				"fieldPath": "/coverageUsd",
				"value": {"kind": "usd", "usd": {"currency": "USD", "amount": "1234567.89"}},
				"documentRefId": "doc-dec-1",
				"locator": {"pageStart": 1, "section": "Declarations", "lineOrBox": "Face Amount"},
				"effectiveDate": "2026-06-15",
				"observedAt": "2026-06-15T12:00:00Z",
				"extractionMethod": "ocr_extraction",
				"qualityState": "unverified_extraction",
				"verificationStatus": "unverified",
				"modelConfidenceBps": 9850
			}
		}`, "ops", "save-evidence-ref")
		var saved map[string]any
		if err := json.Unmarshal(savedRaw, &saved); err != nil {
			t.Fatal(err)
		}
		payload := saved["payload"].(map[string]any)
		val := payload["value"].(map[string]any)["usd"].(map[string]any)
		if val["amount"] != "1234567.89" || payload["canonicalValue"] != "usd:123456789" {
			t.Fatalf("exact-cent fidelity failed: val=%+v canonicalValue=%v", val, payload["canonicalValue"])
		}

		// Dry-run intake-document-extraction must not mutate SQLite bytes.
		beforeDryRun, err := os.ReadFile(db)
		if err != nil {
			t.Fatal(err)
		}
		dryIntakeRaw := mustCommand(t, cfg, db, `{
			"id": "intake-dry-1",
			"effectiveAt": "2026-06-15",
			"documentRefId": "doc-dec-1",
			"documentProfile": "insurance_policy",
			"extractionMethod": "llm_extraction",
			"extractionAgent": "local-v1",
			"completeness": "partial",
			"observedAt": "2026-06-15T13:00:00Z",
			"facts": [{
				"targetRef": "policy:term-20y",
				"fieldPath": "/annualPremiumUsd",
				"value": {"kind": "usd", "usd": {"currency": "USD", "amount": "1420.51"}},
				"effectiveDate": "2026-06-15",
				"locator": {"pageStart": 1, "section": "Premiums"}
			}],
			"dryRun": true
		}`, "ops", "intake-document-extraction")
		var dryIntake map[string]any
		if err := json.Unmarshal(dryIntakeRaw, &dryIntake); err != nil {
			t.Fatal(err)
		}
		if dryIntake["status"] != "preview" || dryIntake["dryRun"] != true {
			t.Fatalf("dry-run intake = %+v, want status=preview dryRun=true", dryIntake)
		}
		afterDryRun, err := os.ReadFile(db)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(beforeDryRun, afterDryRun) {
			t.Fatal("dry-run intake-document-extraction mutated SQLite bytes")
		}

		// Real intake-document-extraction creates strictly unverified_extraction even with 10000 bps confidence.
		realIntakeRaw := mustCommand(t, cfg, db, `{
			"id": "intake-real-1",
			"effectiveAt": "2026-06-15",
			"documentRefId": "doc-dec-1",
			"documentProfile": "insurance_policy",
			"extractionMethod": "llm_extraction",
			"extractionAgent": "local-v1",
			"completeness": "partial",
			"observedAt": "2026-06-15T13:05:00Z",
			"facts": [{
				"targetRef": "policy:term-20y",
				"fieldPath": "/annualPremiumUsd",
				"value": {"kind": "usd", "usd": {"currency": "USD", "amount": "1420.51"}},
				"effectiveDate": "2026-06-15",
				"locator": {"pageStart": 1, "section": "Premiums"},
				"modelConfidenceBps": 10000
			}]
		}`, "ops", "intake-document-extraction")
		var realIntake map[string]any
		if err := json.Unmarshal(realIntakeRaw, &realIntake); err != nil {
			t.Fatal(err)
		}
		createdRefs := realIntake["createdEvidenceRefs"].([]any)
		if len(createdRefs) != 1 {
			t.Fatalf("createdEvidenceRefs len = %d, want 1", len(createdRefs))
		}
		createdPayload := createdRefs[0].(map[string]any)["payload"].(map[string]any)
		if createdPayload["qualityState"] != "unverified_extraction" || createdPayload["verificationStatus"] != "unverified" {
			t.Fatalf("intake created non-unverified ref: %+v", createdPayload)
		}

		// Discover missing evidence must never leak DocumentRef.URI or AdvisorContact PII.
		discRaw := mustCommand(t, cfg, db, `{"asOf":"2026-06-16"}`, "ops", "discover-missing-evidence")
		discText := string(discRaw)
		for _, forbidden := range []string{"canary-secret-path-999.pdf", "file:///", "canary-broker@example.invalid", "555-0199", "Canary Broker"} {
			if strings.Contains(discText, forbidden) {
				t.Fatalf("discover-missing-evidence leaked %q: %s", forbidden, discText)
			}
		}

		// Unknown-field rejection across read and write ops.
		for _, tc := range []struct {
			op   string
			body string
		}{
			{"save-evidence-ref", `{"effectiveAt":"2026-06-15","rawAttachment":"abc","payload":{"id":"ev-x","targetRef":"policy:term-20y","fieldPath":"/coverageUsd","value":{"kind":"usd","usd":{"currency":"USD","amount":"1.00"}},"effectiveDate":"2026-06-15","observedAt":"2026-06-15T00:00:00Z","extractionMethod":"manual_entry","qualityState":"estimated","verificationStatus":"unverified"}}`},
			{"get-evidence-ref", `{"id":"ev-cent-exact","unexpected":true}`},
			{"list-evidence-refs", `{"unknownFilter":"bad"}`},
			{"archive-evidence-ref", `{"id":"ev-cent-exact","effectiveAt":"2026-06-16","expectedRevision":"1","extra":1}`},
			{"verify-evidence-ref", `{"id":"ev-cent-exact","action":"verify","verifiedByEntityId":"alex","verifiedAt":"2026-06-16T09:00:00Z","expectedRevision":"1","extra":1}`},
			{"assess-evidence-conflicts", `{"asOf":"2026-06-16","extra":1}`},
			{"resolve-evidence-conflict", `{"targetRef":"policy:term-20y","fieldPath":"/coverageUsd","effectiveDate":"2026-06-15","winningEvidenceId":"ev-cent-exact","resolutionPolicy":"human_approval","resolvedByEntityId":"alex","resolvedAt":"2026-06-16T10:00:00Z","reason":"ok","expectedRevisions":{"ev-cent-exact":"1"},"extra":1}`},
			{"intake-document-extraction", `{"id":"intake-bad","documentRefId":"doc-dec-1","documentProfile":"insurance_policy","extractionMethod":"llm_extraction","extractionAgent":"a","completeness":"partial","observedAt":"2026-06-15T00:00:00Z","facts":[{"targetRef":"policy:term-20y","fieldPath":"/coverageUsd","value":{"kind":"usd","usd":{"currency":"USD","amount":"1.00"}},"effectiveDate":"2026-06-15","locator":{"pageStart":1}}],"rawPdfBytes":"JVBERi0="}`},
			{"get-extraction-intake", `{"id":"intake-real-1","extra":1}`},
			{"list-extraction-intakes", `{"extra":1}`},
			{"discover-missing-evidence", `{"asOf":"2026-06-16","extra":1}`},
		} {
			resp, err := command(t, cfg, db, tc.body, "ops", tc.op)
			if err == nil || resp.Error == nil || resp.Error.Code != "invalid_input" {
				t.Fatalf("%s unknown-field input = (%+v, %v), want invalid_input", tc.op, resp, err)
			}
		}

		// Embedded secret material must be rejected with invalid_input and zero secret echo.
		const secretCanary = "Bearer synthetic-top-secret-token-999888777"
		secretResp, err := command(t, cfg, db, `{
			"effectiveAt": "2026-06-15",
			"payload": {
				"id": "ev-secret-test",
				"targetRef": "policy:term-20y",
				"fieldPath": "/coverageUsd",
				"value": {"kind": "usd", "usd": {"currency": "USD", "amount": "100.00"}},
				"effectiveDate": "2026-06-15",
				"observedAt": "2026-06-15T12:00:00Z",
				"extractionMethod": "manual_entry",
				"qualityState": "estimated",
				"verificationStatus": "unverified",
				"notes": "Authorization: `+secretCanary+`"
			}
		}`, "ops", "save-evidence-ref")
		if err == nil || secretResp.Error == nil || secretResp.Error.Code != "invalid_input" {
			t.Fatalf("secret rejection = (%+v, %v), want invalid_input", secretResp, err)
		}
		if strings.Contains(secretResp.Error.Message, secretCanary) {
			t.Fatalf("error message echoed secret material: %s", secretResp.Error.Message)
		}

		// Stale revision returns revision_conflict.
		staleResp, err := command(t, cfg, db, `{"id":"ev-cent-exact","effectiveAt":"2026-06-20","expectedRevision":"99"}`, "ops", "archive-evidence-ref")
		if err == nil || staleResp.Error == nil || staleResp.Error.Code != "revision_conflict" {
			t.Fatalf("stale archive = (%+v, %v), want revision_conflict", staleResp, err)
		}

		// Verify context-driven read-only behavior: read ops work against an existing DB without mutating bytes.
		beforeRO, err := os.ReadFile(db)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := cfg.Run(context.Background(), []string{"--db", db, "--json", "ops", "list-evidence-refs"}, strings.NewReader(`{}`), &out); err != nil {
			t.Fatalf("list-evidence-refs failed: %v", err)
		}
		afterRO, err := os.ReadFile(db)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(beforeRO, afterRO) {
			t.Fatal("read-only list-evidence-refs mutated SQLite bytes")
		}
	})
}
