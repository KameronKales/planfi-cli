package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("governance", runGovernanceOperationContracts)
}

func runGovernanceOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// Seed prerequisite active entity and document reference so all 15 published
	// governance samples execute cleanly in dependency order.
	h.run("save-household-entity", object{
		"effectiveAt": "2026-06-01",
		"payload": object{
			"id":          "alex",
			"kind":        "person",
			"displayName": "Alex Rivera",
		},
	})
	h.run("save-document-ref", object{
		"effectiveAt": "2026-06-01",
		"payload": object{
			"id":            "doc-cpa-letter",
			"kind":          "statement",
			"title":         "Synthetic CPA Onboarding Letter",
			"uri":           "file:///demo/cpa-onboarding-letter.pdf",
			"sha256":        strings.Repeat("a", 64),
			"effectiveDate": "2026-06-01",
			"linkedRefs":    []any{"entity:alex"},
		},
	})

	// 1. ChangeProposal lifecycle (stage -> preview -> get -> list -> commit).
	staged := h.run("stage-change-proposal", h.examples["stage-change-proposal"]).(object)
	stagedProp := staged["proposal"].(object)
	if stagedProp["status"] != "active" || stagedProp["revision"] != "1" {
		t.Fatalf("unexpected stage-change-proposal envelope: %+v", stagedProp)
	}
	preview := h.run("preview-change-proposal", h.examples["preview-change-proposal"]).(object)
	if preview["valid"] != true || preview["proposalId"] != "prop-entity-01" {
		t.Fatalf("unexpected preview-change-proposal result: %+v", preview)
	}
	gotProp := h.run("get-change-proposal", h.examples["get-change-proposal"]).(object)
	if gotProp["revision"] != "1" {
		t.Fatalf("unexpected get-change-proposal result: %+v", gotProp)
	}
	listedProps := h.run("list-change-proposals", h.examples["list-change-proposals"]).([]any)
	if len(listedProps) != 1 {
		t.Fatalf("list-change-proposals len = %d, want 1", len(listedProps))
	}
	committed := h.run("commit-change-proposal", h.examples["commit-change-proposal"]).(object)
	committedProp := committed["proposal"].(object)
	if committedProp["revision"] != "2" || committedProp["payload"].(object)["status"] != "committed" {
		t.Fatalf("unexpected commit-change-proposal result: %+v", committed)
	}

	// Stage a second proposal so the published reject-change-proposal sample executes cleanly.
	h.run("stage-change-proposal", object{
		"id":          "prop-reject-01",
		"title":       "Stage alternate entity for rejection check",
		"proposedBy":  "extractor:synthetic",
		"effectiveAt": "2026-06-01",
		"operations": []any{
			object{
				"op": "save-household-entity",
				"targetRef": object{
					"domain":   "household-entity",
					"keyParts": []any{"jordan"},
				},
				"payload": object{
					"id":          "jordan",
					"kind":        "person",
					"displayName": "Jordan Rivera",
				},
			},
		},
	})
	rejected := h.run("reject-change-proposal", h.examples["reject-change-proposal"]).(object)
	if rejected["revision"] != "2" || rejected["payload"].(object)["status"] != "rejected" {
		t.Fatalf("unexpected reject-change-proposal result: %+v", rejected)
	}

	// 2. DecisionRecord CRUD and VerifyDecisionExecution.
	savedDec := h.run("save-decision-record", h.examples["save-decision-record"]).(object)
	if savedDec["status"] != "active" || savedDec["revision"] != "1" {
		t.Fatalf("unexpected save-decision-record result: %+v", savedDec)
	}
	gotDec := h.run("get-decision-record", h.examples["get-decision-record"]).(object)
	if gotDec["revision"] != "1" {
		t.Fatalf("unexpected get-decision-record result: %+v", gotDec)
	}
	listedDecs := h.run("list-decision-records", h.examples["list-decision-records"]).([]any)
	if len(listedDecs) != 1 {
		t.Fatalf("list-decision-records len = %d, want 1", len(listedDecs))
	}
	verified := h.run("verify-decision-execution", h.examples["verify-decision-execution"]).(object)
	verItems := verified["items"].([]any)
	if len(verItems) != 1 || verItems[0].(object)["status"] != "verified" {
		t.Fatalf("unexpected verify-decision-execution result: %+v", verified)
	}
	archivedDec := h.run("archive-decision-record", h.examples["archive-decision-record"]).(object)
	if archivedDec["status"] != "tombstoned" || archivedDec["revision"] != "2" {
		t.Fatalf("unexpected archive-decision-record result: %+v", archivedDec)
	}

	// 3. ExceptionState CRUD.
	savedExc := h.run("save-exception-state", h.examples["save-exception-state"]).(object)
	if savedExc["status"] != "active" || savedExc["revision"] != "1" {
		t.Fatalf("unexpected save-exception-state result: %+v", savedExc)
	}
	gotExc := h.run("get-exception-state", h.examples["get-exception-state"]).(object)
	if gotExc["revision"] != "1" {
		t.Fatalf("unexpected get-exception-state result: %+v", gotExc)
	}
	listedExc := h.run("list-exception-states", h.examples["list-exception-states"]).([]any)
	if len(listedExc) != 1 {
		t.Fatalf("list-exception-states len = %d, want 1", len(listedExc))
	}
	archivedExc := h.run("archive-exception-state", h.examples["archive-exception-state"]).(object)
	if archivedExc["status"] != "tombstoned" || archivedExc["revision"] != "2" {
		t.Fatalf("unexpected archive-exception-state result: %+v", archivedExc)
	}

	// 4. StandingAuthorization CRUD and EvaluateAuthorization.
	savedAuth := h.run("save-standing-authorization", h.examples["save-standing-authorization"]).(object)
	if savedAuth["status"] != "active" || savedAuth["revision"] != "1" {
		t.Fatalf("unexpected save-standing-authorization result: %+v", savedAuth)
	}
	gotAuth := h.run("get-standing-authorization", h.examples["get-standing-authorization"]).(object)
	if gotAuth["revision"] != "1" {
		t.Fatalf("unexpected get-standing-authorization result: %+v", gotAuth)
	}
	listedAuth := h.run("list-standing-authorizations", h.examples["list-standing-authorizations"]).([]any)
	if len(listedAuth) != 1 {
		t.Fatalf("list-standing-authorizations len = %d, want 1", len(listedAuth))
	}
	evalAuth := h.run("evaluate-authorization", h.examples["evaluate-authorization"]).(object)
	if evalAuth["decision"] != "authorized" {
		t.Fatalf("unexpected evaluate-authorization result: %+v", evalAuth)
	}
	revokedAuth := h.run("revoke-standing-authorization", h.examples["revoke-standing-authorization"]).(object)
	if revokedAuth["revision"] != "2" {
		t.Fatalf("unexpected revoke-standing-authorization result: %+v", revokedAuth)
	}
}

func TestGovernanceOperationsCatalogAndSchemas(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	// 1. Verify catalog counts include governance operations (at least 197 canonical ops via -exclude-deprecated,
	//    plus 7 deprecated aliases in the full catalog).
	var canonicalCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-exclude-deprecated"), &canonicalCatalog); err != nil {
		t.Fatal(err)
	}
	if len(canonicalCatalog) < 197 {
		t.Fatalf("canonical catalog (-exclude-deprecated) len = %d, want >= 197", len(canonicalCatalog))
	}
	var fullCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog"), &fullCatalog); err != nil {
		t.Fatal(err)
	}
	if len(fullCatalog) != len(canonicalCatalog)+7 {
		t.Fatalf("full catalog len = %d, want %d (%d canonical + 7 deprecated aliases)", len(fullCatalog), len(canonicalCatalog)+7, len(canonicalCatalog))
	}

	// 2. Verify all 15 governance operations in exact alphabetical order with read/write householdAccess.
	wantOps := []struct {
		name   string
		access string
	}{
		{"archive-decision-record", "write"},
		{"archive-exception-state", "write"},
		{"commit-change-proposal", "write"},
		{"evaluate-authorization", "read"},
		{"get-change-proposal", "read"},
		{"get-decision-record", "read"},
		{"get-exception-state", "read"},
		{"get-standing-authorization", "read"},
		{"list-change-proposals", "read"},
		{"list-decision-records", "read"},
		{"list-exception-states", "read"},
		{"list-standing-authorizations", "read"},
		{"preview-change-proposal", "read"},
		{"reject-change-proposal", "write"},
		{"revoke-standing-authorization", "write"},
		{"save-decision-record", "write"},
		{"save-exception-state", "write"},
		{"save-standing-authorization", "write"},
		{"stage-change-proposal", "write"},
		{"verify-decision-execution", "read"},
	}

	var govCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "governance"), &govCatalog); err != nil {
		t.Fatal(err)
	}
	if len(govCatalog) != len(wantOps) {
		t.Fatalf("governance catalog len = %d, want %d: %+v", len(govCatalog), len(wantOps), govCatalog)
	}
	for i, want := range wantOps {
		got := govCatalog[i]
		if got.Name != want.name || got.Domain != "governance" || got.HouseholdAccess != want.access {
			t.Errorf("governance catalog[%d] = %+v, want {Name:%s Domain:governance HouseholdAccess:%s}", i, got, want.name, want.access)
		}
	}

	// 3. Verify all 15 published samples are privacy-safe synthetic records and validate under Draft 2020-12.
	loadSchema := func(name string) (*jsonschema.Resolved, *jsonschema.Resolved) {
		t.Helper()
		var spec struct {
			RequestSchema jsonschema.Schema `json:"requestSchema"`
			ResultSchema  jsonschema.Schema `json:"resultSchema"`
		}
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", name), &spec); err != nil {
			t.Fatalf("schema %s: %v", name, err)
		}
		req, err := spec.RequestSchema.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve requestSchema %s: %v", name, err)
		}
		res, err := spec.ResultSchema.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve resultSchema %s: %v", name, err)
		}
		return req, res
	}

	reqSchemas := make(map[string]*jsonschema.Resolved, len(wantOps))
	resSchemas := make(map[string]*jsonschema.Resolved, len(wantOps))
	for _, op := range wantOps {
		reqS, resS := loadSchema(op.name)
		reqSchemas[op.name] = reqS
		resSchemas[op.name] = resS

		rawSample := mustCommand(t, cfg, "", "", "ops", "sample", op.name)
		for _, forbidden := range []string{"/Users/", "/home/", `C:\Users\`, "@gmail.com", "https://", "http://"} {
			if strings.Contains(string(rawSample), forbidden) {
				t.Errorf("sample %q contains forbidden pattern %q: %s", op.name, forbidden, string(rawSample))
			}
		}
		var sampleObj any
		if err := json.Unmarshal(rawSample, &sampleObj); err != nil {
			t.Fatalf("unmarshal sample %q: %v", op.name, err)
		}
		if err := reqS.Validate(sampleObj); err != nil {
			t.Errorf("requestSchema(%s) rejected published sample: %v", op.name, err)
		}
	}

	// 4. Positive schema checks covering alternative valid variants (inline draft, all 4 rule kinds, invalid diffPreview).
	type object = map[string]any
	validDigest := strings.Repeat("b", 64)
	validOp := object{
		"op":        "save-household-entity",
		"targetRef": object{"domain": "household-entity", "keyParts": []any{"alex"}},
		"payload":   object{"id": "alex", "kind": "person", "displayName": "Alex Rivera"},
	}
	validArchiveOp := object{
		"op":               "archive-household-entity",
		"targetRef":        object{"domain": "household-entity", "keyParts": []any{"alex"}},
		"expectedRevision": "1",
	}
	validCases := []struct {
		name   string
		schema *jsonschema.Resolved
		doc    any
	}{
		{
			"stage with archive op",
			reqSchemas["stage-change-proposal"],
			object{
				"id":          "prop-arch-1",
				"title":       "Archive unused entity",
				"proposedBy":  "extractor:synthetic",
				"effectiveAt": "2026-06-05",
				"operations":  []any{validArchiveOp},
			},
		},
		{
			"preview with inline draft",
			reqSchemas["preview-change-proposal"],
			object{
				"draft": object{
					"id":          "prop-draft-1",
					"title":       "Preview draft",
					"proposedBy":  "extractor:synthetic",
					"effectiveAt": "2026-06-05",
					"operations":  []any{validOp},
				},
			},
		},
		{
			"preview result valid=false with validationErrors",
			resSchemas["preview-change-proposal"],
			object{
				"valid":          false,
				"operationCount": 1,
				"operations":     []any{},
				"validationErrors": []any{
					object{
						"operationIndex": 0,
						"pointer":        "/operations/0/expectedRevision",
						"code":           "conflict",
						"message":        "Revision mismatch",
					},
				},
			},
		},
		{
			"decision with bank_posting rule",
			reqSchemas["save-decision-record"],
			object{
				"effectiveAt": "2026-06-01",
				"payload": object{
					"id":             "dec-bank-1",
					"title":          "Pay estimated tax",
					"status":         "approved",
					"category":       "tax",
					"snapshotDigest": validDigest,
					"summary":        "Send Q2 federal estimated payment.",
					"rationale":      "Avoid underpayment penalty.",
					"alternatives":   []any{},
					"approvedBy":     []any{"alex"},
					"decidedAt":      "2026-06-01",
					"verificationRule": object{
						"kind":           "bank_posting",
						"windowStart":    "2026-06-01",
						"windowEnd":      "2026-06-15",
						"expectedAmount": object{"currency": "USD", "amount": "2500.00"},
						"direction":      "outflow",
						"destination":    "checking",
					},
				},
			},
		},
		{
			"decision with brokerage_flow rule",
			reqSchemas["save-decision-record"],
			object{
				"effectiveAt": "2026-06-01",
				"payload": object{
					"id":             "dec-flow-1",
					"title":          "Transfer monthly surplus",
					"status":         "proposed",
					"category":       "investing",
					"snapshotDigest": validDigest,
					"summary":        "Move surplus cash to taxable brokerage.",
					"rationale":      "Cash above reserve target.",
					"alternatives":   []any{},
					"approvedBy":     []any{},
					"verificationRule": object{
						"kind":           "brokerage_flow",
						"windowStart":    "2026-06-01",
						"windowEnd":      "2026-06-30",
						"expectedAmount": object{"currency": "USD", "amount": "2000.00"},
						"matchMode":      "aggregate",
						"toAccount":      "taxable",
					},
				},
			},
		},
		{
			"decision with brokerage_trade rule",
			reqSchemas["save-decision-record"],
			object{
				"effectiveAt": "2026-06-01",
				"payload": object{
					"id":             "dec-trade-1",
					"title":          "Buy total market index",
					"status":         "verified",
					"category":       "rebalancing",
					"snapshotDigest": validDigest,
					"summary":        "Purchase VTI in taxable account.",
					"rationale":      "Bring US equity back to target band.",
					"alternatives":   []any{},
					"approvedBy":     []any{"alex"},
					"decidedAt":      "2026-06-01",
					"verifiedAt":     "2026-06-10",
					"verificationRule": object{
						"kind":           "brokerage_trade",
						"windowStart":    "2026-06-01",
						"windowEnd":      "2026-06-15",
						"expectedAmount": object{"currency": "USD", "amount": "1500.00"},
						"accountId":      "taxable",
						"side":           "buy",
						"symbol":         "VTI",
					},
				},
			},
		},
		{
			"exception state acknowledged without snoozedUntil",
			reqSchemas["save-exception-state"],
			object{
				"effectiveAt": "2026-06-01",
				"payload": object{
					"fingerprint": "mandate:max_single_stock:warn",
					"status":      "acknowledged",
					"note":        "Reviewed concentration during blackout window.",
				},
			},
		},
		{
			"stage with all 6 C10 save and archive ops",
			reqSchemas["stage-change-proposal"],
			object{
				"id":          "prop-c10-schema-1",
				"title":       "Stage all 6 C10 target verbs",
				"proposedBy":  "cfo-agent",
				"effectiveAt": "2026-06-15",
				"operations": []any{
					object{"op": "save-household-goal", "targetRef": object{"domain": "household-goal", "keyParts": []any{"goal-retire"}}, "payload": object{"id": "goal-retire"}},
					object{"op": "archive-household-goal", "targetRef": object{"domain": "household-goal", "keyParts": []any{"goal-old"}}, "expectedRevision": "1"},
					object{"op": "save-life-event", "targetRef": object{"domain": "household-life-event", "keyParts": []any{"ev-leave"}}, "payload": object{"id": "ev-leave"}},
					object{"op": "archive-life-event", "targetRef": object{"domain": "household-life-event", "keyParts": []any{"ev-old"}}, "expectedRevision": "1"},
					object{"op": "save-baseline-plan", "targetRef": object{"domain": "baseline-plan", "keyParts": []any{"default"}}, "payload": object{"id": "default"}},
					object{"op": "archive-baseline-plan", "targetRef": object{"domain": "baseline-plan", "keyParts": []any{"legacy"}}, "expectedRevision": "1"},
				},
			},
		},
	}
	for _, tc := range validCases {
		if err := tc.schema.Validate(tc.doc); err != nil {
			t.Errorf("valid schema case %q failed: %v", tc.name, err)
		}
	}

	// 5. Negative schema checks across all 15 governance operations.
	invalidCases := []struct {
		name   string
		schema *jsonschema.Resolved
		doc    any
	}{
		{"stage unknown field", reqSchemas["stage-change-proposal"], object{"id": "p1", "title": "T", "proposedBy": "a", "effectiveAt": "2026-06-01", "operations": []any{validOp}, "extra": 1}},
		{"stage invalid op verb", reqSchemas["stage-change-proposal"], object{"id": "p1", "title": "T", "proposedBy": "a", "effectiveAt": "2026-06-01", "operations": []any{object{"op": "save-entry", "targetRef": object{"domain": "household-entity", "keyParts": []any{"alex"}}, "payload": object{}}}}},
		{"stage invalid targetRef domain", reqSchemas["stage-change-proposal"], object{"id": "p1", "title": "T", "proposedBy": "a", "effectiveAt": "2026-06-01", "operations": []any{object{"op": "save-household-entity", "targetRef": object{"domain": "change-proposal", "keyParts": []any{"alex"}}, "payload": object{}}}}},
		{"stage empty operations", reqSchemas["stage-change-proposal"], object{"id": "p1", "title": "T", "proposedBy": "a", "effectiveAt": "2026-06-01", "operations": []any{}}},
		{"stage save missing payload", reqSchemas["stage-change-proposal"], object{"id": "p1", "title": "T", "proposedBy": "a", "effectiveAt": "2026-06-01", "operations": []any{object{"op": "save-household-entity", "targetRef": object{"domain": "household-entity", "keyParts": []any{"alex"}}}}}},
		{"stage archive with payload", reqSchemas["stage-change-proposal"], object{"id": "p1", "title": "T", "proposedBy": "a", "effectiveAt": "2026-06-01", "operations": []any{object{"op": "archive-household-entity", "targetRef": object{"domain": "household-entity", "keyParts": []any{"alex"}}, "expectedRevision": "1", "payload": object{}}}}},
		{"stage archive missing expectedRevision", reqSchemas["stage-change-proposal"], object{"id": "p1", "title": "T", "proposedBy": "a", "effectiveAt": "2026-06-01", "operations": []any{object{"op": "archive-household-entity", "targetRef": object{"domain": "household-entity", "keyParts": []any{"alex"}}}}}},
		{"stage c10 save-household-goal missing payload", reqSchemas["stage-change-proposal"], object{"id": "p1", "title": "T", "proposedBy": "a", "effectiveAt": "2026-06-01", "operations": []any{object{"op": "save-household-goal", "targetRef": object{"domain": "household-goal", "keyParts": []any{"goal-1"}}}}}},
		{"stage c10 archive-household-goal with payload", reqSchemas["stage-change-proposal"], object{"id": "p1", "title": "T", "proposedBy": "a", "effectiveAt": "2026-06-01", "operations": []any{object{"op": "archive-household-goal", "targetRef": object{"domain": "household-goal", "keyParts": []any{"goal-1"}}, "expectedRevision": "1", "payload": object{}}}}},
		{"stage c10 archive-life-event missing expectedRevision", reqSchemas["stage-change-proposal"], object{"id": "p1", "title": "T", "proposedBy": "a", "effectiveAt": "2026-06-01", "operations": []any{object{"op": "archive-life-event", "targetRef": object{"domain": "household-life-event", "keyParts": []any{"ev-1"}}}}}},
		{"stage c10 archive-baseline-plan with payload", reqSchemas["stage-change-proposal"], object{"id": "p1", "title": "T", "proposedBy": "a", "effectiveAt": "2026-06-01", "operations": []any{object{"op": "archive-baseline-plan", "targetRef": object{"domain": "baseline-plan", "keyParts": []any{"default"}}, "expectedRevision": "1", "payload": object{}}}}},
		{"stage malformed id", reqSchemas["stage-change-proposal"], object{"id": "-bad-id", "title": "T", "proposedBy": "a", "effectiveAt": "2026-06-01", "operations": []any{validOp}}},
		{"stage malformed effectiveAt", reqSchemas["stage-change-proposal"], object{"id": "p1", "title": "T", "proposedBy": "a", "effectiveAt": "2026-13-01", "operations": []any{validOp}}},
		{"preview empty object", reqSchemas["preview-change-proposal"], object{}},
		{"preview both proposalId and draft", reqSchemas["preview-change-proposal"], object{"proposalId": "p1", "draft": object{"id": "p1", "title": "T", "proposedBy": "a", "effectiveAt": "2026-06-01", "operations": []any{validOp}}}},
		{"preview unknown field", reqSchemas["preview-change-proposal"], object{"proposalId": "p1", "extra": true}},
		{"get-change-proposal malformed date", reqSchemas["get-change-proposal"], object{"id": "p1", "asOf": "2026/06/01"}},
		{"get-change-proposal unknown field", reqSchemas["get-change-proposal"], object{"id": "p1", "extra": 1}},
		{"list-change-proposals invalid status", reqSchemas["list-change-proposals"], object{"status": "archived"}},
		{"list-change-proposals unknown field", reqSchemas["list-change-proposals"], object{"extra": 1}},
		{"commit empty approvedBy", reqSchemas["commit-change-proposal"], object{"id": "p1", "expectedRevision": "1", "approvedBy": []any{}}},
		{"commit zero revision", reqSchemas["commit-change-proposal"], object{"id": "p1", "expectedRevision": "0", "approvedBy": []any{"alex"}}},
		{"commit unknown field", reqSchemas["commit-change-proposal"], object{"id": "p1", "expectedRevision": "1", "approvedBy": []any{"alex"}, "extra": 1}},
		{"reject missing rejectedBy", reqSchemas["reject-change-proposal"], object{"id": "p1", "expectedRevision": "1"}},
		{"reject unknown field", reqSchemas["reject-change-proposal"], object{"id": "p1", "expectedRevision": "1", "rejectedBy": "alex", "extra": 1}},
		{"save-decision invalid status", reqSchemas["save-decision-record"], object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "title": "T", "status": "open", "category": "tax", "snapshotDigest": validDigest, "summary": "S", "rationale": "R", "alternatives": []any{}, "approvedBy": []any{}}}},
		{"save-decision invalid category", reqSchemas["save-decision-record"], object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "title": "T", "status": "proposed", "category": "crypto", "snapshotDigest": validDigest, "summary": "S", "rationale": "R", "alternatives": []any{}, "approvedBy": []any{}}}},
		{"save-decision uppercase snapshotDigest", reqSchemas["save-decision-record"], object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "title": "T", "status": "proposed", "category": "tax", "snapshotDigest": strings.Repeat("A", 64), "summary": "S", "rationale": "R", "alternatives": []any{}, "approvedBy": []any{}}}},
		{"save-decision approved without decidedAt", reqSchemas["save-decision-record"], object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "title": "T", "status": "approved", "category": "tax", "snapshotDigest": validDigest, "summary": "S", "rationale": "R", "alternatives": []any{}, "approvedBy": []any{"alex"}}}},
		{"save-decision approved without approvedBy", reqSchemas["save-decision-record"], object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "title": "T", "status": "approved", "category": "tax", "snapshotDigest": validDigest, "summary": "S", "rationale": "R", "alternatives": []any{}, "approvedBy": []any{}, "decidedAt": "2026-06-01"}}},
		{"save-decision verified without verifiedAt", reqSchemas["save-decision-record"], object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "title": "T", "status": "verified", "category": "tax", "snapshotDigest": validDigest, "summary": "S", "rationale": "R", "alternatives": []any{}, "approvedBy": []any{"alex"}, "decidedAt": "2026-06-01"}}},
		{"save-decision proposed with verifiedAt", reqSchemas["save-decision-record"], object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "title": "T", "status": "proposed", "category": "tax", "snapshotDigest": validDigest, "summary": "S", "rationale": "R", "alternatives": []any{}, "approvedBy": []any{}, "verifiedAt": "2026-06-02"}}},
		{"save-decision invalid rule kind", reqSchemas["save-decision-record"], object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "title": "T", "status": "proposed", "category": "tax", "snapshotDigest": validDigest, "summary": "S", "rationale": "R", "alternatives": []any{}, "approvedBy": []any{}, "verificationRule": object{"kind": "manual", "windowStart": "2026-06-01", "windowEnd": "2026-06-30", "expectedAmount": object{"currency": "USD", "amount": "100.00"}}}}},
		{"save-decision bank_posting cross-variant field", reqSchemas["save-decision-record"], object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "title": "T", "status": "proposed", "category": "tax", "snapshotDigest": validDigest, "summary": "S", "rationale": "R", "alternatives": []any{}, "approvedBy": []any{}, "verificationRule": object{"kind": "bank_posting", "windowStart": "2026-06-01", "windowEnd": "2026-06-30", "expectedAmount": object{"currency": "USD", "amount": "100.00"}, "direction": "outflow", "symbol": "VTI"}}}},
		{"save-decision bank_posting zero expectedAmount", reqSchemas["save-decision-record"], object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "title": "T", "status": "proposed", "category": "tax", "snapshotDigest": validDigest, "summary": "S", "rationale": "R", "alternatives": []any{}, "approvedBy": []any{}, "verificationRule": object{"kind": "bank_posting", "windowStart": "2026-06-01", "windowEnd": "2026-06-30", "expectedAmount": object{"currency": "USD", "amount": "0.00"}, "direction": "outflow"}}}},
		{"save-decision paycheck_actuals aggregate matchMode", reqSchemas["save-decision-record"], object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "title": "T", "status": "proposed", "category": "tax", "snapshotDigest": validDigest, "summary": "S", "rationale": "R", "alternatives": []any{}, "approvedBy": []any{}, "verificationRule": object{"kind": "paycheck_actuals", "windowStart": "2026-06-01", "windowEnd": "2026-06-30", "expectedAmount": object{"currency": "USD", "amount": "100.00"}, "matchMode": "aggregate", "earnerId": "alex", "metric": "k401_employee_per_paycheck"}}}},
		{"save-decision brokerage_flow missing accounts", reqSchemas["save-decision-record"], object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "title": "T", "status": "proposed", "category": "tax", "snapshotDigest": validDigest, "summary": "S", "rationale": "R", "alternatives": []any{}, "approvedBy": []any{}, "verificationRule": object{"kind": "brokerage_flow", "windowStart": "2026-06-01", "windowEnd": "2026-06-30", "expectedAmount": object{"currency": "USD", "amount": "100.00"}}}}},
		{"get-decision-record bad id", reqSchemas["get-decision-record"], object{"id": "bad id with space"}},
		{"list-decision-records bad category", reqSchemas["list-decision-records"], object{"category": "invalid"}},
		{"archive-decision-record missing expectedRevision", reqSchemas["archive-decision-record"], object{"id": "dec-1", "effectiveAt": "2026-06-30"}},
		{"verify-decision-execution empty statuses", reqSchemas["verify-decision-execution"], object{"asOf": "2026-06-15", "statuses": []any{}}},
		{"verify-decision-execution negative paycheck amount", reqSchemas["verify-decision-execution"], object{"asOf": "2026-06-15", "paycheckObservations": []any{object{"earnerId": "alex", "observedDate": "2026-06-12", "metric": "k401_employee_per_paycheck", "amount": object{"currency": "USD", "amount": "-10.00"}}}}},
		{"verify-decision-execution malformed asOf", reqSchemas["verify-decision-execution"], object{"asOf": "2026-06-1"}},
		{"save-exception-state invalid status", reqSchemas["save-exception-state"], object{"effectiveAt": "2026-06-01", "payload": object{"fingerprint": "mandate:cash_reserve:warn", "status": "dismissed"}}},
		{"save-exception-state snoozed without snoozedUntil", reqSchemas["save-exception-state"], object{"effectiveAt": "2026-06-01", "payload": object{"fingerprint": "mandate:cash_reserve:warn", "status": "snoozed"}}},
		{"save-exception-state open with snoozedUntil", reqSchemas["save-exception-state"], object{"effectiveAt": "2026-06-01", "payload": object{"fingerprint": "mandate:cash_reserve:warn", "status": "open", "snoozedUntil": "2026-09-01"}}},
		{"save-exception-state malformed fingerprint", reqSchemas["save-exception-state"], object{"effectiveAt": "2026-06-01", "payload": object{"fingerprint": "/leading-slash", "status": "open"}}},
		{"get-exception-state unknown field", reqSchemas["get-exception-state"], object{"fingerprint": "mandate:cash_reserve:warn", "extra": 1}},
		{"list-exception-states invalid status", reqSchemas["list-exception-states"], object{"status": "muted"}},
		{"archive-exception-state missing expectedRevision", reqSchemas["archive-exception-state"], object{"fingerprint": "mandate:cash_reserve:warn", "effectiveAt": "2026-06-30"}},
		{"preview result valid=true with validationErrors", resSchemas["preview-change-proposal"], object{"valid": true, "operationCount": 1, "operations": []any{object{"index": 0, "op": "save-household-entity", "targetRef": object{"domain": "household-entity", "keyParts": []any{"alex"}}, "action": "create", "effectiveAt": "2026-06-01", "fieldChanges": []any{}}}, "validationErrors": []any{object{"code": "invalid_input", "message": "should not be present"}}}},
		{"preview result valid=false with empty validationErrors", resSchemas["preview-change-proposal"], object{"valid": false, "operationCount": 1, "operations": []any{}, "validationErrors": []any{}}},
		{"preview result fieldChange add with before", resSchemas["preview-change-proposal"], object{"valid": true, "operationCount": 1, "operations": []any{object{"index": 0, "op": "save-household-entity", "targetRef": object{"domain": "household-entity", "keyParts": []any{"alex"}}, "action": "create", "effectiveAt": "2026-06-01", "fieldChanges": []any{object{"pointer": "/id", "kind": "add", "before": "x", "after": "alex"}}}}, "validationErrors": []any{}}},
	}
	for _, tc := range invalidCases {
		if err := tc.schema.Validate(tc.doc); err == nil {
			t.Errorf("schema unexpectedly accepted invalid case %q: %+v", tc.name, tc.doc)
		}
	}
}

func TestGovernanceEndToEndWorkflowAndGoCLIParity(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "governance-e2e.sqlite")

	// Read-only governance op must never auto-create a missing SQLite database.
	missingDB := filepath.Join(t.TempDir(), "does-not-exist.sqlite")
	if _, err := command(t, cfg, missingDB, `{}`, "ops", "list-change-proposals"); err == nil {
		t.Fatal("expected error reading missing DB")
	}
	if _, err := os.Stat(missingDB); !os.IsNotExist(err) {
		t.Fatalf("read-only governance op created missing DB %q", missingDB)
	}

	// Seed prerequisite entity, document ref, mandate, and bank cash for quiet-mode brief.
	mustCommand(t, cfg, db, `{
		"effectiveAt": "2026-06-01",
		"payload": {"id": "alex", "kind": "person", "displayName": "Alex Rivera"}
	}`, "ops", "save-household-entity")
	mustCommand(t, cfg, db, `{
		"effectiveAt": "2026-06-01",
		"payload": {
			"id": "doc-intake-01",
			"kind": "statement",
			"title": "Synthetic Intake Statement",
			"uri": "file:///demo/intake.pdf",
			"sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"effectiveDate": "2026-06-01",
			"linkedRefs": ["entity:alex"]
		}
	}`, "ops", "save-document-ref")
	mustCommand(t, cfg, db, `{
		"effectiveAt": "2026-06-01",
		"payload": {
			"cashReserveFloor": {"currency": "USD", "amount": "30000.00"},
			"cashReserveTarget": {"currency": "USD", "amount": "45000.00"},
			"monthlyInvestTarget": {"currency": "USD", "amount": "2000.00"},
			"allocationTargets": [
				{"assetClass": "bonds", "targetBps": 3000, "bandBps": 500},
				{"assetClass": "us_equity", "targetBps": 7000, "bandBps": 500}
			],
			"maxSingleStockBps": 1000,
			"minUmbrellaCoverageRatioBps": 0,
			"taxPriorityOrder": ["emergency_cash", "401k_match", "taxable_brokerage"],
			"alertMaterialityUsd": {"currency": "USD", "amount": "500.00"},
			"familyPriorities": ["Maintain reserve"]
		}
	}`, "ops", "save-household-mandate")
	mustCommand(t, cfg, db, `{"date":"2026-06-01","amount":{"currency":"USD","amount":"35000.00"}}`, "ops", "set-opening-cash")

	// 1. Stage -> Preview -> Commit -> AuditLog(proposalId) workflow via CLI.
	stageReqJSON := `{
		"id": "prop-e2e-01",
		"title": "Add spouse entity and CPA advisor",
		"summary": "Multi-op intake batch for end-to-end provenance verification.",
		"sourceDocumentRefId": "doc-intake-01",
		"proposedBy": "extractor:synthetic",
		"effectiveAt": "2026-06-02",
		"operations": [
			{
				"op": "save-household-entity",
				"targetRef": {"domain": "household-entity", "keyParts": ["ren"]},
				"payload": {"id": "ren", "kind": "person", "displayName": "Ren Rivera"}
			},
			{
				"op": "save-advisor-contact",
				"targetRef": {"domain": "advisor-contact", "keyParts": ["cpa-main"]},
				"payload": {
					"id": "cpa-main",
					"role": "cpa",
					"name": "Pat Chen",
					"firm": "Northwind Tax",
					"linkedRefs": ["entity:alex", "entity:ren"]
				}
			}
		]
	}`
	stageRaw := mustCommand(t, cfg, db, stageReqJSON, "ops", "stage-change-proposal")
	var stageRes planning.StageChangeProposalResult
	if err := json.Unmarshal(stageRaw, &stageRes); err != nil {
		t.Fatalf("unmarshal stage-change-proposal: %v", err)
	}
	if stageRes.Proposal.Payload.Status != planning.ChangeProposalStatusPending || !stageRes.DiffPreview.Valid || len(stageRes.DiffPreview.Operations) != 2 {
		t.Fatalf("unexpected stage result: %+v", stageRes)
	}

	previewRaw := mustCommand(t, cfg, db, `{"proposalId":"prop-e2e-01"}`, "ops", "preview-change-proposal")
	var previewRes planning.ChangeProposalDiffPreview
	if err := json.Unmarshal(previewRaw, &previewRes); err != nil {
		t.Fatalf("unmarshal preview-change-proposal: %v", err)
	}
	if !previewRes.Valid || previewRes.OperationCount != 2 {
		t.Fatalf("unexpected preview result: %+v", previewRes)
	}

	commitRaw := mustCommand(t, cfg, db, `{
		"id": "prop-e2e-01",
		"expectedRevision": "1",
		"approvedBy": ["alex"],
		"actorEntityId": "alex",
		"effectiveAt": "2026-06-03"
	}`, "ops", "commit-change-proposal")
	var commitRes planning.CommitChangeProposalResult
	if err := json.Unmarshal(commitRaw, &commitRes); err != nil {
		t.Fatalf("unmarshal commit-change-proposal: %v", err)
	}
	if commitRes.Proposal.Payload.Status != planning.ChangeProposalStatusCommitted || len(commitRes.CommittedRevisions) != 2 {
		t.Fatalf("unexpected commit result: %+v", commitRes)
	}

	// Verify audit-log filtered by proposalId traces both committed C0 records and sourceDocId provenance.
	auditRaw := mustCommand(t, cfg, db, `{"proposalId":"prop-e2e-01"}`, "ops", "audit-log")
	var auditRes planning.AuditLogResult
	if err := json.Unmarshal(auditRaw, &auditRes); err != nil {
		t.Fatalf("unmarshal audit-log: %v", err)
	}
	if len(auditRes.Entries) != 2 {
		t.Fatalf("audit-log(proposalId=prop-e2e-01) entries len = %d, want 2: %+v", len(auditRes.Entries), auditRes.Entries)
	}
	gotDomains := []string{auditRes.Entries[0].TargetRef.Domain, auditRes.Entries[1].TargetRef.Domain}
	slices.Sort(gotDomains)
	if !slices.Equal(gotDomains, []string{"advisor-contact", "household-entity"}) {
		t.Fatalf("audit-log domains = %v, want [advisor-contact household-entity]", gotDomains)
	}
	for _, entry := range auditRes.Entries {
		if entry.ProposalID != "prop-e2e-01" || entry.SourceDocID != "doc-intake-01" {
			t.Errorf("audit entry missing stamped provenance: %+v", entry)
		}
	}

	// 2. Save DecisionRecord + VerifyDecisionExecution via CLI.
	mustCommand(t, cfg, db, `{
		"effectiveAt": "2026-06-01",
		"actorEntityId": "alex",
		"payload": {
			"id": "dec-hsa-2026",
			"title": "Maintain $350 per-paycheck HSA contribution",
			"status": "approved",
			"category": "healthcare",
			"snapshotDigest": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			"summary": "Verify employee HSA deferral matches target.",
			"rationale": "Maximize triple-tax-advantaged healthcare savings.",
			"alternatives": [],
			"approvedBy": ["alex"],
			"decidedAt": "2026-06-01",
			"verificationRule": {
				"kind": "paycheck_actuals",
				"windowStart": "2026-06-01",
				"windowEnd": "2026-06-30",
				"expectedAmount": {"currency": "USD", "amount": "350.00"},
				"tolerance": {"currency": "USD", "amount": "5.00"},
				"matchMode": "single",
				"earnerId": "alex",
				"metric": "hsa_employee_per_paycheck"
			}
		}
	}`, "ops", "save-decision-record")

	verifyReqJSON := `{
		"asOf": "2026-06-15",
		"decisionId": "dec-hsa-2026",
		"paycheckObservations": [
			{
				"earnerId": "alex",
				"observedDate": "2026-06-12",
				"metric": "hsa_employee_per_paycheck",
				"amount": {"currency": "USD", "amount": "350.00"}
			}
		]
	}`
	verifyCLIRaw := mustCommand(t, cfg, db, verifyReqJSON, "ops", "verify-decision-execution")
	var verifyRes planning.VerifyDecisionExecutionResult
	if err := json.Unmarshal(verifyCLIRaw, &verifyRes); err != nil {
		t.Fatalf("unmarshal verify-decision-execution: %v", err)
	}
	if len(verifyRes.Items) != 1 || verifyRes.Items[0].Status != planning.DecisionVerificationVerified || verifyRes.Summary.Verified != 1 {
		t.Fatalf("unexpected verify-decision-execution result: %+v", verifyRes)
	}

	// 3. Save ExceptionState for an OpportunityBrief item -> verify quietMode suppression via CLI.
	loudBriefRaw := mustCommand(t, cfg, db, `{"asOf":"2026-06-15","householdRisk":{"netWorthOverrideUsd":{"currency":"USD","amount":"1000000.00"},"minUmbrellaCoverageRatioBps":10000}}`, "ops", "household-opportunity-brief")
	var loudBrief planning.OpportunityBriefResult
	if err := json.Unmarshal(loudBriefRaw, &loudBrief); err != nil {
		t.Fatalf("unmarshal loud brief: %v", err)
	}
	var targetItemID string
	for _, item := range loudBrief.Opportunities {
		if item.ID != "" && !strings.HasPrefix(item.ID, "cash_overdraft") {
			targetItemID = item.ID
			break
		}
	}
	if targetItemID == "" {
		t.Fatalf("expected at least one suppressible OpportunityBrief item, got %+v", loudBrief)
	}

	excReqBytes, err := json.Marshal(map[string]any{
		"effectiveAt":   "2026-06-01",
		"actorEntityId": "alex",
		"payload": map[string]any{
			"fingerprint":  targetItemID,
			"status":       "snoozed",
			"snoozedUntil": "2026-09-01",
			"note":         "Snoozed until Q3 bonus clears",
			"updatedBy":    "alex",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, string(excReqBytes), "ops", "save-exception-state")

	quietBriefReqJSON := `{"asOf":"2026-06-15","quietMode":true,"includeSuppressed":true,"householdRisk":{"netWorthOverrideUsd":{"currency":"USD","amount":"1000000.00"},"minUmbrellaCoverageRatioBps":10000}}`
	quietBriefRaw := mustCommand(t, cfg, db, quietBriefReqJSON, "ops", "household-opportunity-brief")
	var quietBrief planning.OpportunityBriefResult
	if err := json.Unmarshal(quietBriefRaw, &quietBrief); err != nil {
		t.Fatalf("unmarshal quiet brief: %v", err)
	}
	if quietBrief.QuietSummary == nil || quietBrief.QuietSummary.SuppressedCount < 1 {
		t.Fatalf("expected quietMode to suppress snoozed item %q, got quietSummary=%+v", targetItemID, quietBrief.QuietSummary)
	}

	// 4. Byte-for-byte Go vs CLI parity across governance read operations on the same snapshot.
	h, err := planning.OpenReadOnly(t.Context(), db)
	if err != nil {
		t.Fatalf("planning.OpenReadOnly: %v", err)
	}
	defer h.Close()

	assertParity := func(name string, cliRaw []byte, goVal any, goErr error) {
		t.Helper()
		if goErr != nil {
			t.Fatalf("%s Go call failed: %v", name, goErr)
		}
		goBytes, err := json.Marshal(goVal)
		if err != nil {
			t.Fatalf("%s marshal Go result: %v", name, err)
		}
		cliBytes := bytes.TrimSpace(cliRaw)
		if !bytes.Equal(cliBytes, goBytes) {
			t.Fatalf("%s CLI/Go byte mismatch:\nCLI: %s\nGo:  %s", name, cliBytes, goBytes)
		}
	}

	// get-change-proposal
	gotPropGo, err := h.GetChangeProposal(t.Context(), planning.GetChangeProposalRequest{ID: "prop-e2e-01"})
	assertParity("get-change-proposal", mustCommand(t, cfg, db, `{"id":"prop-e2e-01"}`, "ops", "get-change-proposal"), gotPropGo, err)

	// list-change-proposals
	listPropsGo, err := h.ListChangeProposals(t.Context(), planning.ListChangeProposalsRequest{Status: planning.ChangeProposalStatusCommitted})
	assertParity("list-change-proposals", mustCommand(t, cfg, db, `{"status":"committed"}`, "ops", "list-change-proposals"), listPropsGo, err)

	// preview-change-proposal (inline draft)
	inlineDraftReq := planning.PreviewChangeProposalRequest{
		Draft: &planning.StageChangeProposalRequest{
			ID:          "prop-parity-draft",
			Title:       "Parity draft preview",
			ProposedBy:  "extractor:synthetic",
			EffectiveAt: "2026-06-15",
			Operations: []planning.ChangeProposalOperation{
				{
					Op:        planning.ChangeProposalOpSaveHouseholdEntity,
					TargetRef: planning.AuditLogTargetRef{Domain: "household-entity", KeyParts: []string{"sam"}},
					Payload:   json.RawMessage(`{"id":"sam","kind":"person","displayName":"Sam Rivera"}`),
				},
			},
		},
	}
	inlineDraftJSON, err := json.Marshal(inlineDraftReq)
	if err != nil {
		t.Fatal(err)
	}
	previewGo, err := h.PreviewChangeProposal(t.Context(), inlineDraftReq)
	assertParity("preview-change-proposal", mustCommand(t, cfg, db, string(inlineDraftJSON), "ops", "preview-change-proposal"), previewGo, err)

	// get-decision-record
	gotDecGo, err := h.GetDecisionRecord(t.Context(), planning.GetDecisionRecordRequest{ID: "dec-hsa-2026", AsOf: "2026-06-15"})
	assertParity("get-decision-record", mustCommand(t, cfg, db, `{"id":"dec-hsa-2026","asOf":"2026-06-15"}`, "ops", "get-decision-record"), gotDecGo, err)

	// list-decision-records
	listDecsGo, err := h.ListDecisionRecords(t.Context(), planning.ListDecisionRecordsRequest{Status: planning.DecisionStatusApproved, Category: planning.DecisionCategoryHealthcare})
	assertParity("list-decision-records", mustCommand(t, cfg, db, `{"status":"approved","category":"healthcare"}`, "ops", "list-decision-records"), listDecsGo, err)

	// verify-decision-execution
	var verifyReq planning.VerifyDecisionExecutionRequest
	if err := json.Unmarshal([]byte(verifyReqJSON), &verifyReq); err != nil {
		t.Fatal(err)
	}
	verifyGo, err := h.VerifyDecisionExecution(t.Context(), verifyReq)
	assertParity("verify-decision-execution", mustCommand(t, cfg, db, verifyReqJSON, "ops", "verify-decision-execution"), verifyGo, err)

	// get-exception-state
	getExcReqBytes, err := json.Marshal(planning.GetExceptionStateRequest{Fingerprint: targetItemID, AsOf: "2026-06-15"})
	if err != nil {
		t.Fatal(err)
	}
	gotExcGo, err := h.GetExceptionState(t.Context(), planning.GetExceptionStateRequest{Fingerprint: targetItemID, AsOf: "2026-06-15"})
	assertParity("get-exception-state", mustCommand(t, cfg, db, string(getExcReqBytes), "ops", "get-exception-state"), gotExcGo, err)

	// list-exception-states
	listExcGo, err := h.ListExceptionStates(t.Context(), planning.ListExceptionStatesRequest{Status: planning.ExceptionStatusSnoozed, AsOf: "2026-06-15"})
	assertParity("list-exception-states", mustCommand(t, cfg, db, `{"status":"snoozed","asOf":"2026-06-15"}`, "ops", "list-exception-states"), listExcGo, err)

	// household-opportunity-brief (quietMode parity)
	var quietBriefReq planning.OpportunityBriefRequest
	if err := json.Unmarshal([]byte(quietBriefReqJSON), &quietBriefReq); err != nil {
		t.Fatal(err)
	}
	quietBriefGo, err := h.OpportunityBrief(t.Context(), quietBriefReq)
	assertParity("household-opportunity-brief(quietMode)", quietBriefRaw, quietBriefGo, err)
}

func TestGovernanceC10ChangeProposalLifecycleAndParity(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "governance-c10.sqlite")

	// Seed prerequisite entity and source document.
	mustCommand(t, cfg, db, `{
		"effectiveAt": "2026-06-01",
		"payload": {"id": "alex", "kind": "person", "displayName": "Alex Rivera"}
	}`, "ops", "save-household-entity")
	mustCommand(t, cfg, db, `{
		"effectiveAt": "2026-06-01",
		"payload": {
			"id": "doc-c10-ips",
			"kind": "statement",
			"title": "Synthetic C10 Planning Brief",
			"uri": "file:///demo/c10-brief.pdf",
			"sha256": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			"effectiveDate": "2026-06-01",
			"linkedRefs": ["entity:alex"]
		}
	}`, "ops", "save-document-ref")

	// 1. Stage C10 save-* proposal across HouseholdGoal, HouseholdLifeEvent, and BaselineFinancialPlan.
	stageC10Req := `{
		"id": "prop-c10-cli-01",
		"title": "Adopt C10 goal, life event, and baseline plan",
		"sourceDocumentRefId": "doc-c10-ips",
		"proposedBy": "cfo-agent",
		"effectiveAt": "2026-06-15",
		"operations": [
			{
				"op": "save-household-goal",
				"targetRef": {"domain": "household-goal", "keyParts": ["goal-retire"]},
				"payload": {
					"id": "goal-retire",
					"name": "Retirement Target",
					"category": "retirement",
					"status": "active",
					"priority": "essential",
					"priorityRank": 1,
					"cadence": "one_time",
					"targetAmount": {"status": "known", "value": {"currency": "USD", "amount": "600000.00"}},
					"targetAmountBasis": "nominal",
					"targetDate": "2036-06-30",
					"flexibility": {
						"amountFlexibility": "flexible",
						"timingFlexibility": "flexible_years",
						"maxDelayMonths": 24
					},
					"ownerEntityIds": ["alex"],
					"beneficiaryEntityIds": ["alex"],
					"fundingSources": [],
					"dependsOnGoalIds": []
				}
			},
			{
				"op": "save-life-event",
				"targetRef": {"domain": "household-life-event", "keyParts": ["ev-leave"]},
				"payload": {
					"id": "ev-leave",
					"name": "Parental Leave",
					"kind": "parental_leave",
					"status": "hypothetical",
					"eventDate": "2026-07-01",
					"endDate": "2026-12-31",
					"affectedEntityIds": ["alex"],
					"affectedGoalIds": ["goal-retire"],
					"impacts": {
						"monthlyIncomeDelta": {"status": "known", "value": {"currency": "USD", "amount": "-3000.00"}},
						"monthlyExpenseDelta": {"status": "known", "value": {"currency": "USD", "amount": "500.00"}},
						"taxTreatment": "not_applicable"
					}
				}
			},
			{
				"op": "save-baseline-plan",
				"targetRef": {"domain": "baseline-plan", "keyParts": ["default"]},
				"payload": {
					"id": "default",
					"name": "Primary Baseline Plan",
					"status": "active",
					"bindings": {
						"budgetCashMode": "live_budget_cash",
						"bindAllActiveGoals": true,
						"bindAllPlannedLifeEvents": true,
						"incomeSource": "assumption_only",
						"expenseSource": "assumption_only"
					},
					"assumptions": {
						"assumptionsReviewedAt": "2026-06-01",
						"maxAssumptionAgeDays": 180,
						"maxObservationAgeDays": 45,
						"horizonMonths": 120,
						"inflationBps": 250,
						"assumedMonthlyIncome": {"currency": "USD", "amount": "14000.00"},
						"assumedMonthlyExpenses": {"currency": "USD", "amount": "9000.00"}
					}
				}
			}
		]
	}`

	stageRaw := mustCommand(t, cfg, db, stageC10Req, "ops", "stage-change-proposal")
	var stageRes planning.StageChangeProposalResult
	if err := json.Unmarshal(stageRaw, &stageRes); err != nil {
		t.Fatalf("unmarshal stage-change-proposal(c10): %v", err)
	}
	if !stageRes.DiffPreview.Valid || len(stageRes.DiffPreview.Operations) != 3 {
		t.Fatalf("unexpected c10 stage result: %+v", stageRes)
	}

	// Preview must remain read-only and valid.
	previewRaw := mustCommand(t, cfg, db, `{"proposalId":"prop-c10-cli-01"}`, "ops", "preview-change-proposal")
	var previewRes planning.ChangeProposalDiffPreview
	if err := json.Unmarshal(previewRaw, &previewRes); err != nil {
		t.Fatalf("unmarshal preview-change-proposal(c10): %v", err)
	}
	if !previewRes.Valid || previewRes.OperationCount != 3 {
		t.Fatalf("unexpected c10 preview result: %+v", previewRes)
	}

	// Commit atomically.
	commitRaw := mustCommand(t, cfg, db, `{
		"id": "prop-c10-cli-01",
		"expectedRevision": "1",
		"approvedBy": ["alex"],
		"actorEntityId": "alex",
		"effectiveAt": "2026-06-15"
	}`, "ops", "commit-change-proposal")
	var commitRes planning.CommitChangeProposalResult
	if err := json.Unmarshal(commitRaw, &commitRes); err != nil {
		t.Fatalf("unmarshal commit-change-proposal(c10): %v", err)
	}
	if commitRes.Proposal.Payload.Status != planning.ChangeProposalStatusCommitted || len(commitRes.CommittedRevisions) != 3 {
		t.Fatalf("unexpected c10 commit result: %+v", commitRes)
	}

	// Audit-log filtered by proposalId traces all 3 C10 domains with stamped provenance.
	auditRaw := mustCommand(t, cfg, db, `{"proposalId":"prop-c10-cli-01"}`, "ops", "audit-log")
	var auditRes planning.AuditLogResult
	if err := json.Unmarshal(auditRaw, &auditRes); err != nil {
		t.Fatalf("unmarshal audit-log(c10): %v", err)
	}
	if len(auditRes.Entries) != 3 {
		t.Fatalf("audit-log(proposalId=prop-c10-cli-01) len = %d, want 3: %+v", len(auditRes.Entries), auditRes.Entries)
	}
	gotDomains := []string{
		auditRes.Entries[0].TargetRef.Domain,
		auditRes.Entries[1].TargetRef.Domain,
		auditRes.Entries[2].TargetRef.Domain,
	}
	slices.Sort(gotDomains)
	if !slices.Equal(gotDomains, []string{"baseline-plan", "household-goal", "household-life-event"}) {
		t.Fatalf("c10 audit-log domains = %v, want [baseline-plan household-goal household-life-event]", gotDomains)
	}

	// 2. Stage & reject a C10 archive proposal without mutating canonical records.
	archiveStageReq := `{
		"id": "prop-c10-cli-reject",
		"title": "Draft archive to be rejected",
		"proposedBy": "cfo-agent",
		"effectiveAt": "2026-06-16",
		"operations": [
			{"op": "archive-household-goal", "targetRef": {"domain": "household-goal", "keyParts": ["goal-retire"]}, "expectedRevision": "1"},
			{"op": "archive-life-event", "targetRef": {"domain": "household-life-event", "keyParts": ["ev-leave"]}, "expectedRevision": "1"},
			{"op": "archive-baseline-plan", "targetRef": {"domain": "baseline-plan", "keyParts": ["default"]}, "expectedRevision": "1"}
		]
	}`
	mustCommand(t, cfg, db, archiveStageReq, "ops", "stage-change-proposal")
	rejRaw := mustCommand(t, cfg, db, `{
		"id": "prop-c10-cli-reject",
		"expectedRevision": "1",
		"rejectedBy": "alex",
		"rejectionReason": "Keep active C10 plan"
	}`, "ops", "reject-change-proposal")
	var rejEnv planning.VersionedEnvelope[planning.ChangeProposal]
	if err := json.Unmarshal(rejRaw, &rejEnv); err != nil {
		t.Fatalf("unmarshal reject-change-proposal(c10): %v", err)
	}
	if rejEnv.Payload.Status != planning.ChangeProposalStatusRejected {
		t.Fatalf("expected rejected status, got %q", rejEnv.Payload.Status)
	}

	// 3. Stage & commit all 3 C10 archive-* verbs and verify household integrity.
	archiveCommitStageReq := strings.Replace(archiveStageReq, `"prop-c10-cli-reject"`, `"prop-c10-cli-archive"`, 1)
	mustCommand(t, cfg, db, archiveCommitStageReq, "ops", "stage-change-proposal")
	archiveCommitRaw := mustCommand(t, cfg, db, `{
		"id": "prop-c10-cli-archive",
		"expectedRevision": "1",
		"approvedBy": ["alex"]
	}`, "ops", "commit-change-proposal")
	var archiveCommitRes planning.CommitChangeProposalResult
	if err := json.Unmarshal(archiveCommitRaw, &archiveCommitRes); err != nil {
		t.Fatalf("unmarshal commit-change-proposal(c10 archive): %v", err)
	}
	if len(archiveCommitRes.CommittedRevisions) != 3 {
		t.Fatalf("expected 3 archived revisions, got %+v", archiveCommitRes.CommittedRevisions)
	}
	for i, rev := range archiveCommitRes.CommittedRevisions {
		if rev.Status != planning.EnvelopeStatusTombstoned {
			t.Fatalf("archive rev[%d] status = %q, want tombstoned", i, rev.Status)
		}
	}

	// Verify household passes integrity checks and Go vs CLI parity on get-change-proposal.
	verifyRaw := mustCommand(t, cfg, db, `{}`, "ops", "verify-household")
	var verifyRes planning.HouseholdVerification
	if err := json.Unmarshal(verifyRaw, &verifyRes); err != nil {
		t.Fatalf("unmarshal verify-household: %v", err)
	}
	if !verifyRes.Valid {
		t.Fatalf("verify-household after C10 proposals invalid: %+v", verifyRes)
	}

	h, err := planning.OpenReadOnly(t.Context(), db)
	if err != nil {
		t.Fatalf("planning.OpenReadOnly: %v", err)
	}
	defer h.Close()
	gotGo, err := h.GetChangeProposal(t.Context(), planning.GetChangeProposalRequest{ID: "prop-c10-cli-archive"})
	if err != nil {
		t.Fatalf("GetChangeProposal(Go): %v", err)
	}
	goBytes, err := json.Marshal(gotGo)
	if err != nil {
		t.Fatal(err)
	}
	cliBytes := bytes.TrimSpace(mustCommand(t, cfg, db, `{"id":"prop-c10-cli-archive"}`, "ops", "get-change-proposal"))
	if !bytes.Equal(cliBytes, goBytes) {
		t.Fatalf("get-change-proposal(c10) CLI/Go mismatch:\nCLI: %s\nGo:  %s", cliBytes, goBytes)
	}
}
