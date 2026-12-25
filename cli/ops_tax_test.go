package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("tax", runTaxOperationContracts)
}

func runTaxOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// Seed an active entity, private_business OtherAsset, and tax-year DocumentRef
	// so all 9 published tax samples execute cleanly in dependency order and
	// validate against Draft 2020-12 request/result schemas.
	h.run("save-household-entity", object{
		"effectiveAt": "2026-01-01",
		"payload": object{
			"id":          "alex",
			"kind":        "person",
			"displayName": "Alex Rivera",
		},
	})
	h.run("save-other-asset", object{
		"effectiveAt": "2025-01-01",
		"payload": object{
			"id":           "cedar-lp",
			"kind":         "private_business",
			"name":         "Cedar Ventures LP",
			"valuationUsd": object{"currency": "USD", "amount": "146200.75"},
			"valuedAsOf":   "2026-06-15",
		},
	})
	h.run("save-document-ref", object{
		"effectiveAt": "2026-06-15",
		"payload": object{
			"id":            "doc-k1-cedar-2026",
			"kind":          "k1",
			"title":         "Cedar Ventures LP 2026 Schedule K-1",
			"uri":           "file:///demo/cedar-lp-k1-2026.pdf",
			"sha256":        strings.Repeat("a", 64),
			"effectiveDate": "2026-06-15",
			"taxYear":       2026,
			"linkedRefs":    []any{"other:cedar-lp"},
		},
	})

	// 1-3: TaxYearPosition create, get, list.
	savedPos := h.run("save-tax-year-position", h.examples["save-tax-year-position"]).(object)
	if savedPos["status"] != "active" || savedPos["revision"] != "1" {
		t.Fatalf("unexpected save-tax-year-position result: %+v", savedPos)
	}
	gotPos := h.run("get-tax-year-position", h.examples["get-tax-year-position"]).(object)
	if gotPos["revision"] != "1" || gotPos["payload"].(object)["taxYear"] != float64(2026) {
		t.Fatalf("unexpected get-tax-year-position result: %+v", gotPos)
	}
	listedPos := h.run("list-tax-year-positions", h.examples["list-tax-year-positions"]).([]any)
	if len(listedPos) != 1 {
		t.Fatalf("list-tax-year-positions len = %d, want 1", len(listedPos))
	}

	// 4-6: PrivateBusinessK1 create, get, list.
	savedK1 := h.run("save-private-business-k1", h.examples["save-private-business-k1"]).(object)
	if savedK1["status"] != "active" || savedK1["revision"] != "1" {
		t.Fatalf("unexpected save-private-business-k1 result: %+v", savedK1)
	}
	gotK1 := h.run("get-private-business-k1", h.examples["get-private-business-k1"]).(object)
	if gotK1["revision"] != "1" || gotK1["payload"].(object)["id"] != "k1-cedar-lp-2026" {
		t.Fatalf("unexpected get-private-business-k1 result: %+v", gotK1)
	}
	listedK1s := h.run("list-private-business-k1s", h.examples["list-private-business-k1s"]).([]any)
	if len(listedK1s) != 1 {
		t.Fatalf("list-private-business-k1s len = %d, want 1", len(listedK1s))
	}

	// 7: project-tax-year-position (must be strictly URI-free and exact-cent).
	proj := h.run("project-tax-year-position", h.examples["project-tax-year-position"]).(object)
	projBytes, err := json.Marshal(proj)
	if err != nil {
		t.Fatal(err)
	}
	projText := string(projBytes)
	if strings.Contains(projText, "file:///") || strings.Contains(projText, `"uri"`) {
		t.Fatalf("project-tax-year-position leaked local URI: %s", projText)
	}
	if proj["positionFound"] != true || proj["completeness"] != planning.TaxYearCompletenessComplete {
		t.Fatalf("unexpected project-tax-year-position summary: %+v", proj)
	}
	docs := proj["documents"].([]any)
	if len(docs) != 1 || docs[0].(object)["id"] != "doc-k1-cedar-2026" {
		t.Fatalf("unexpected project-tax-year-position documents: %+v", docs)
	}

	// 8-9: Archive PrivateBusinessK1 and TaxYearPosition.
	archK1 := h.run("archive-private-business-k1", h.examples["archive-private-business-k1"]).(object)
	if archK1["status"] != "tombstoned" || archK1["revision"] != "2" {
		t.Fatalf("unexpected archive-private-business-k1 result: %+v", archK1)
	}
	archPos := h.run("archive-tax-year-position", h.examples["archive-tax-year-position"]).(object)
	if archPos["status"] != "tombstoned" || archPos["revision"] != "2" {
		t.Fatalf("unexpected archive-tax-year-position result: %+v", archPos)
	}
}

func TestTaxOperationsCatalogAndSchemas(t *testing.T) {
	cfg := cli.Config{}

	var taxCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
		Description     string `json:"description"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "tax"), &taxCatalog); err != nil {
		t.Fatal(err)
	}

	wantOps := []struct {
		name   string
		access string
	}{
		{"archive-private-business-k1", "write"},
		{"archive-tax-year-position", "write"},
		{"get-private-business-k1", "read"},
		{"get-tax-year-position", "read"},
		{"list-private-business-k1s", "read"},
		{"list-tax-year-positions", "read"},
		{"project-tax-year-position", "read"},
		{"save-private-business-k1", "write"},
		{"save-tax-year-position", "write"},
	}
	if len(taxCatalog) != len(wantOps) {
		t.Fatalf("tax catalog len = %d, want %d: %+v", len(taxCatalog), len(wantOps), taxCatalog)
	}
	for i, want := range wantOps {
		got := taxCatalog[i]
		if got.Name != want.name || got.Domain != "tax" || got.HouseholdAccess != want.access || got.Description == "" {
			t.Fatalf("tax catalog[%d] = %+v, want name=%s domain=tax access=%s", i, got, want.name, want.access)
		}
	}

	// Verify Draft 2020-12 full and compact schemas resolve for all 9 ops and
	// sample payloads validate against their request schemas.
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
		sampleRaw := mustCommand(t, cfg, "", "", "ops", "sample", op.name)
		if err := json.Unmarshal(sampleRaw, &sample); err != nil {
			t.Fatalf("%s sample unmarshal: %v", op.name, err)
		}
		if err := reqResolved.Validate(sample); err != nil {
			t.Fatalf("%s sample failed request schema validation: %v", op.name, err)
		}

		// Compact schema must also unmarshal cleanly.
		var compactSpec map[string]any
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "-compact", op.name), &compactSpec); err != nil {
			t.Fatalf("%s compact schema unmarshal: %v", op.name, err)
		}
	}

	// Verify project-tax-year-position result schema explicitly forbids uri on documents items.
	var projSchemaDoc map[string]any
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "project-tax-year-position"), &projSchemaDoc); err != nil {
		t.Fatal(err)
	}
	docItemProps := projSchemaDoc["resultSchema"].(map[string]any)["properties"].(map[string]any)["documents"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	if _, hasURI := docItemProps["uri"]; hasURI {
		t.Fatalf("project-tax-year-position documents schema must be strictly URI-free, found uri property: %+v", docItemProps)
	}

	// Negative Draft 2020-12 request schema validation checks.
	invalidRequests := []struct {
		op   string
		name string
		body map[string]any
	}{
		{
			op:   "save-tax-year-position",
			name: "out-of-range taxYear",
			body: map[string]any{"effectiveAt": "2026-06-15", "payload": map[string]any{"taxYear": 1899}},
		},
		{
			op:   "save-tax-year-position",
			name: "invalid filingStatus",
			body: map[string]any{"effectiveAt": "2026-06-15", "payload": map[string]any{"taxYear": 2026, "filingStatus": "widower"}},
		},
		{
			op:   "save-tax-year-position",
			name: "zero estimated payment amount",
			body: map[string]any{
				"effectiveAt": "2026-06-15",
				"payload": map[string]any{
					"taxYear": 2026,
					"estimatedTaxPayments": []any{
						map[string]any{
							"id":           "q1",
							"jurisdiction": "federal",
							"quarter":      1,
							"paymentDate":  "2026-04-15",
							"amount":       map[string]any{"currency": "USD", "amount": "0.00"},
						},
					},
				},
			},
		},
		{
			op:   "save-tax-year-position",
			name: "unknown top-level field",
			body: map[string]any{"effectiveAt": "2026-06-15", "payload": map[string]any{"taxYear": 2026}, "extra": true},
		},
		{
			op:   "save-private-business-k1",
			name: "invalid entityForm",
			body: map[string]any{
				"effectiveAt": "2026-06-15",
				"payload": map[string]any{
					"id":           "k1-bad",
					"assetId":      "cedar-lp",
					"taxYear":      2026,
					"entityForm":   "c_corp_1120",
					"status":       "final",
					"activityType": "non_passive",
					"items":        map[string]any{},
				},
			},
		},
		{
			op:   "save-private-business-k1",
			name: "ownershipPctBps above 10000",
			body: map[string]any{
				"effectiveAt": "2026-06-15",
				"payload": map[string]any{
					"id":              "k1-bad-bps",
					"assetId":         "cedar-lp",
					"taxYear":         2026,
					"entityForm":      "partnership_1065",
					"status":          "final",
					"activityType":    "non_passive",
					"ownershipPctBps": 10001,
					"items":           map[string]any{},
				},
			},
		},
		{
			op:   "project-tax-year-position",
			name: "missing asOf",
			body: map[string]any{"taxYear": 2026},
		},
		{
			op:   "get-private-business-k1",
			name: "invalid id pattern",
			body: map[string]any{"id": "BAD ID"},
		},
	}
	for _, tc := range invalidRequests {
		if err := schemas[tc.op].req.Validate(tc.body); err == nil {
			t.Errorf("%s (%s): request schema unexpectedly accepted invalid body %+v", tc.op, tc.name, tc.body)
		}
	}
}

func TestTaxOperationsWireRoundTripAndErrors(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	cfg := cli.Config{}
	dbPath := filepath.Join(t.TempDir(), "tax-wire.sqlite")

	// Seed active entity, private_business OtherAsset, and tax-year DocumentRef.
	mustCommand(t, cfg, dbPath, `{"effectiveAt":"2025-01-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}`, "ops", "save-household-entity")
	mustCommand(t, cfg, dbPath, `{"effectiveAt":"2025-01-01","payload":{"id":"cedar-lp","kind":"private_business","name":"Cedar Ventures LP","valuationUsd":{"currency":"USD","amount":"146200.75"},"valuedAsOf":"2026-06-15"}}`, "ops", "save-other-asset")
	mustCommand(t, cfg, dbPath, `{"effectiveAt":"2026-06-15","payload":{"id":"doc-2025-1040","kind":"1040","title":"2025 Form 1040","uri":"file:///demo/2025-1040.pdf","sha256":"`+strings.Repeat("b", 64)+`","effectiveDate":"2026-04-10","taxYear":2025,"linkedRefs":["entity:alex"]}}`, "ops", "save-document-ref")
	mustCommand(t, cfg, dbPath, `{"effectiveAt":"2026-06-15","payload":{"id":"doc-2026-k1","kind":"k1","title":"2026 Cedar LP K-1","uri":"file:///demo/2026-cedar-k1.pdf","sha256":"`+strings.Repeat("c", 64)+`","effectiveDate":"2026-06-15","taxYear":2026,"linkedRefs":["other:cedar-lp"]}}`, "ops", "save-document-ref")

	// 1. Save 2025 prior-year final K-1 and 2026 final K-1 (with exact-cent rollforward and continuity).
	k12025Req := `{
		"effectiveAt": "2026-03-15",
		"actorEntityId": "alex",
		"payload": {
			"id": "k1-cedar-lp-2025",
			"assetId": "cedar-lp",
			"taxYear": 2025,
			"entityForm": "partnership_1065",
			"status": "final",
			"activityType": "non_passive",
			"items": {
				"ordinaryBusinessIncome": {"currency": "USD", "amount": "40000.00"},
				"distributions": {"currency": "USD", "amount": "20000.00"}
			},
			"capitalAccount": {
				"method": "tax_basis",
				"beginningCapital": {"currency": "USD", "amount": "105000.00"},
				"contributions": {"currency": "USD", "amount": "0.00"},
				"currentYearNetIncomeLoss": {"currency": "USD", "amount": "40000.00"},
				"distributions": {"currency": "USD", "amount": "20000.00"},
				"endingCapital": {"currency": "USD", "amount": "125000.00"}
			}
		}
	}`
	mustCommand(t, cfg, dbPath, k12025Req, "ops", "save-private-business-k1")

	k12026Req := `{
		"effectiveAt": "2026-06-15",
		"actorEntityId": "alex",
		"sourceDocId": "doc-2026-k1",
		"payload": {
			"id": "k1-cedar-lp-2026",
			"assetId": "cedar-lp",
			"taxYear": 2026,
			"entityForm": "partnership_1065",
			"status": "final",
			"activityType": "non_passive",
			"ownershipPctBps": 2500,
			"items": {
				"ordinaryBusinessIncome": {"currency": "USD", "amount": "48250.50"},
				"guaranteedPayments": {"currency": "USD", "amount": "12000.00"},
				"interestIncome": {"currency": "USD", "amount": "410.25"},
				"ordinaryDividends": {"currency": "USD", "amount": "1200.00"},
				"qualifiedDividends": {"currency": "USD", "amount": "950.00"},
				"netLongTermCapitalGain": {"currency": "USD", "amount": "6340.00"},
				"distributions": {"currency": "USD", "amount": "35000.00"},
				"federalTaxWithheld": {"currency": "USD", "amount": "1500.00"},
				"stateTaxWithheld": {"currency": "USD", "amount": "800.00"},
				"stateCode": "CA"
			},
			"capitalAccount": {
				"method": "tax_basis",
				"beginningCapital": {"currency": "USD", "amount": "125000.00"},
				"contributions": {"currency": "USD", "amount": "0.00"},
				"currentYearNetIncomeLoss": {"currency": "USD", "amount": "56200.75"},
				"distributions": {"currency": "USD", "amount": "35000.00"},
				"endingCapital": {"currency": "USD", "amount": "146200.75"}
			},
			"documentRefIds": ["doc-2026-k1"]
		}
	}`
	var k1Env planning.VersionedEnvelope[planning.PrivateBusinessK1]
	if err := json.Unmarshal(mustCommand(t, cfg, dbPath, k12026Req, "ops", "save-private-business-k1"), &k1Env); err != nil {
		t.Fatal(err)
	}
	if k1Env.Revision != "1" || k1Env.Status != planning.EnvelopeStatusActive || k1Env.Payload.Items.OrdinaryBusinessIncome.Cents() != 48250_50 {
		t.Fatalf("unexpected saved K-1 envelope: %+v", k1Env)
	}

	// 2. Save 2026 TaxYearPosition (IRC §6654 high-income 1-cent boundary + cross-year Q4 payment).
	posReq := `{
		"effectiveAt": "2026-12-31",
		"actorEntityId": "alex",
		"payload": {
			"taxYear": 2026,
			"filingStatus": "married_joint",
			"priorYearSafeHarbor": {
				"returnFiled": true,
				"totalTax": {"currency": "USD", "amount": "40000.00"},
				"agi": {"currency": "USD", "amount": "150000.01"},
				"sourceDocumentRefId": "doc-2025-1040"
			},
			"carryforwards": {
				"shortTermCapitalLoss": {"currency": "USD", "amount": "0.00"},
				"longTermCapitalLoss": {"currency": "USD", "amount": "2500.00"},
				"sourceDocumentRefId": "doc-2025-1040"
			},
			"estimatedTaxPayments": [
				{"id": "q1", "jurisdiction": "federal", "quarter": 1, "paymentDate": "2026-04-15", "amount": {"currency": "USD", "amount": "3000.00"}},
				{"id": "q2", "jurisdiction": "federal", "quarter": 2, "paymentDate": "2026-06-15", "amount": {"currency": "USD", "amount": "3000.00"}},
				{"id": "q3", "jurisdiction": "federal", "quarter": 3, "paymentDate": "2026-09-15", "amount": {"currency": "USD", "amount": "3000.00"}},
				{"id": "q4", "jurisdiction": "federal", "quarter": 4, "paymentDate": "2027-01-15", "amount": {"currency": "USD", "amount": "1000.00"}}
			],
			"withholdingSnapshots": [
				{"id": "w2-alex", "source": "w2", "jurisdiction": "federal", "asOf": "2026-12-31", "taxWithheld": {"currency": "USD", "amount": "32500.00"}}
			],
			"estimatedCurrentYearFederalTax": {"currency": "USD", "amount": "52000.00"},
			"documentRefIds": ["doc-2026-k1"]
		}
	}`
	var posEnv planning.VersionedEnvelope[planning.TaxYearPosition]
	if err := json.Unmarshal(mustCommand(t, cfg, dbPath, posReq, "ops", "save-tax-year-position"), &posEnv); err != nil {
		t.Fatal(err)
	}
	if posEnv.Revision != "1" || posEnv.Payload.TaxYear != 2026 {
		t.Fatalf("unexpected saved TaxYearPosition envelope: %+v", posEnv)
	}

	// 3. Verify CLI project-tax-year-position matches Go API byte-for-byte, is URI-free,
	//    and crosses the Q4 payment boundary cleanly between 2027-01-14 and 2027-01-15.
	rawProjBefore := mustCommand(t, cfg, dbPath, `{"taxYear":2026,"asOf":"2027-01-14"}`, "ops", "project-tax-year-position")
	if strings.Contains(string(rawProjBefore), "file:///") || strings.Contains(string(rawProjBefore), `"uri"`) {
		t.Fatalf("project-tax-year-position leaked URI: %s", rawProjBefore)
	}
	var cliProjBefore planning.TaxYearPositionProjection
	if err := json.Unmarshal(rawProjBefore, &cliProjBefore); err != nil {
		t.Fatal(err)
	}
	rawProjOn := mustCommand(t, cfg, dbPath, `{"taxYear":2026,"asOf":"2027-01-15"}`, "ops", "project-tax-year-position")
	var cliProjOn planning.TaxYearPositionProjection
	if err := json.Unmarshal(rawProjOn, &cliProjOn); err != nil {
		t.Fatal(err)
	}

	h, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	goProjOn, err := h.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{TaxYear: 2026, AsOf: "2027-01-15"})
	_ = h.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cliProjOn, goProjOn) {
		t.Fatalf("CLI project-tax-year-position differs from Go API:\nCLI=%+v\nGo =%+v", cliProjOn, goProjOn)
	}
	// Federal withholding = $32,500 (W-2) + $1,500 (K-1) = $34,000.00.
	// Before Q4: estimated = $9,000 -> total = $43,000 < $44,000 (110% of $40,000) -> shortfall $1,000.
	if cliProjBefore.Payments.FederalWithholdingTotal.Cents() != 34000_00 ||
		cliProjBefore.Payments.FederalEstimatedTotal.Cents() != 9000_00 ||
		cliProjBefore.SafeHarbor.SafeHarborMet == nil || *cliProjBefore.SafeHarbor.SafeHarborMet ||
		cliProjBefore.SafeHarbor.SafeHarborShortfall.Cents() != 1000_00 {
		t.Fatalf("unexpected 2027-01-14 safe harbor: payments=%+v safeHarbor=%+v", cliProjBefore.Payments, cliProjBefore.SafeHarbor)
	}
	// On Q4 (2027-01-15): estimated = $10,000 -> total = $44,000 -> met, shortfall $0.00.
	if cliProjOn.Payments.FederalEstimatedTotal.Cents() != 10000_00 ||
		cliProjOn.Payments.TotalFederalPayments.Cents() != 44000_00 ||
		cliProjOn.SafeHarbor.SafeHarborMet == nil || !*cliProjOn.SafeHarbor.SafeHarborMet ||
		cliProjOn.SafeHarbor.SafeHarborShortfall.Cents() != 0 ||
		cliProjOn.PrivateBusinesses.Assets[0].CapitalContinuityDelta == nil ||
		cliProjOn.PrivateBusinesses.Assets[0].CapitalContinuityDelta.Cents() != 0 {
		t.Fatalf("unexpected 2027-01-15 projection: %+v", cliProjOn)
	}

	// 4. Snapshot DB bytes before invalid requests to guarantee zero partial writes.
	beforeInvalidBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	errCases := []struct {
		name        string
		op          string
		body        string
		wantCode    string
		wantPointer string
	}{
		{
			name:        "duplicate tax-year position",
			op:          "save-tax-year-position",
			body:        posReq,
			wantCode:    "already_exists",
			wantPointer: "",
		},
		{
			name:        "stale expectedRevision on tax-year position",
			op:          "save-tax-year-position",
			body:        `{"effectiveAt":"2026-12-31","expectedRevision":"9","payload":{"taxYear":2026}}`,
			wantCode:    "revision_conflict",
			wantPointer: "",
		},
		{
			name:        "state payment missing stateCode",
			op:          "save-tax-year-position",
			body:        `{"effectiveAt":"2026-12-31","expectedRevision":"1","payload":{"taxYear":2026,"estimatedTaxPayments":[{"id":"st-q1","jurisdiction":"state","quarter":1,"paymentDate":"2026-04-15","amount":{"currency":"USD","amount":"500.00"}}]}}`,
			wantCode:    "invalid_input",
			wantPointer: "/payload/estimatedTaxPayments/0/stateCode",
		},
		{
			name:        "additionalMedicareWithheld on non-w2",
			op:          "save-tax-year-position",
			body:        `{"effectiveAt":"2026-12-31","expectedRevision":"1","payload":{"taxYear":2026,"withholdingSnapshots":[{"id":"div1","source":"1099_div","jurisdiction":"federal","asOf":"2026-12-31","taxWithheld":{"currency":"USD","amount":"100.00"},"additionalMedicareWithheld":{"currency":"USD","amount":"10.00"}}]}}`,
			wantCode:    "invalid_input",
			wantPointer: "/payload/withholdingSnapshots/0/additionalMedicareWithheld",
		},
		{
			name:        "missing DocumentRef on tax-year position",
			op:          "save-tax-year-position",
			body:        `{"effectiveAt":"2026-12-31","expectedRevision":"1","payload":{"taxYear":2026,"documentRefIds":["no-such-doc"]}}`,
			wantCode:    "invalid_input",
			wantPointer: "/payload/documentRefIds/0",
		},
		{
			name:        "secret material in tax-year position notes",
			op:          "save-tax-year-position",
			body:        `{"effectiveAt":"2026-12-31","expectedRevision":"1","payload":{"taxYear":2026,"notes":"abandon ability able about above absent absorb abstract absurd abuse access accident"}}`,
			wantCode:    "invalid_input",
			wantPointer: "/payload/notes",
		},
		{
			name:        "K-1 capital account rollforward mismatch",
			op:          "save-private-business-k1",
			body:        `{"effectiveAt":"2026-06-15","payload":{"id":"k1-bad-roll","assetId":"cedar-lp","taxYear":2024,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{"distributions":{"currency":"USD","amount":"100.00"}},"capitalAccount":{"method":"tax_basis","beginningCapital":{"currency":"USD","amount":"1000.00"},"contributions":{"currency":"USD","amount":"0.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"200.00"},"distributions":{"currency":"USD","amount":"100.00"},"endingCapital":{"currency":"USD","amount":"1100.01"}}}}`,
			wantCode:    "invalid_input",
			wantPointer: "/payload/capitalAccount/endingCapital",
		},
		{
			name:        "K-1 qualifiedDividends exceeds ordinaryDividends",
			op:          "save-private-business-k1",
			body:        `{"effectiveAt":"2026-06-15","payload":{"id":"k1-bad-div","assetId":"cedar-lp","taxYear":2024,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{"ordinaryDividends":{"currency":"USD","amount":"100.00"},"qualifiedDividends":{"currency":"USD","amount":"100.01"}}}}`,
			wantCode:    "invalid_input",
			wantPointer: "/payload/items/qualifiedDividends",
		},
		{
			name:        "K-1 stateTaxWithheld without stateCode",
			op:          "save-private-business-k1",
			body:        `{"effectiveAt":"2026-06-15","payload":{"id":"k1-bad-state","assetId":"cedar-lp","taxYear":2024,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{"stateTaxWithheld":{"currency":"USD","amount":"10.00"}}}}`,
			wantCode:    "invalid_input",
			wantPointer: "/payload/items/stateCode",
		},
		{
			name:        "K-1 unknown assetId",
			op:          "save-private-business-k1",
			body:        `{"effectiveAt":"2026-06-15","payload":{"id":"k1-bad-asset","assetId":"missing-lp","taxYear":2024,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{}}}`,
			wantCode:    "invalid_input",
			wantPointer: "/payload/assetId",
		},
		{
			name:        "K-1 duplicate create",
			op:          "save-private-business-k1",
			body:        k12026Req,
			wantCode:    "already_exists",
			wantPointer: "",
		},
		{
			name:        "project-tax-year-position asOf before taxYear",
			op:          "project-tax-year-position",
			body:        `{"taxYear":2026,"asOf":"2025-12-31"}`,
			wantCode:    "invalid_input",
			wantPointer: "/asOf",
		},
		{
			name:        "list-tax-year-positions inverted range",
			op:          "list-tax-year-positions",
			body:        `{"fromTaxYear":2027,"throughTaxYear":2026}`,
			wantCode:    "invalid_input",
			wantPointer: "/throughTaxYear",
		},
		{
			name:        "get-tax-year-position not found",
			op:          "get-tax-year-position",
			body:        `{"taxYear":2020}`,
			wantCode:    "not_found",
			wantPointer: "",
		},
		{
			name:        "get-private-business-k1 not found",
			op:          "get-private-business-k1",
			body:        `{"id":"k1-missing"}`,
			wantCode:    "not_found",
			wantPointer: "",
		},
	}

	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := command(t, cfg, dbPath, tc.body, "ops", tc.op)
			if err == nil || rep.Error == nil {
				t.Fatalf("%s unexpectedly succeeded: %+v", tc.name, rep)
			}
			if rep.Error.Code != tc.wantCode {
				t.Fatalf("%s code = %q, want %q (msg=%q)", tc.name, rep.Error.Code, tc.wantCode, rep.Error.Message)
			}
			if tc.wantPointer != "" && rep.Error.Pointer != tc.wantPointer {
				t.Fatalf("%s pointer = %q, want %q (msg=%q)", tc.name, rep.Error.Pointer, tc.wantPointer, rep.Error.Message)
			}
			if strings.Contains(rep.Error.Message, "abandon") {
				t.Fatalf("%s leaked secret word in error message: %q", tc.name, rep.Error.Message)
			}
		})
	}

	afterInvalidBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeInvalidBytes, afterInvalidBytes) {
		t.Fatal("rejected tax operations mutated SQLite database bytes")
	}

	// 5. Verify archive + not_found + monotonic re-adoption on TaxYearPosition.
	var archPos planning.VersionedEnvelope[planning.TaxYearPosition]
	if err := json.Unmarshal(mustCommand(t, cfg, dbPath, `{"taxYear":2026,"effectiveAt":"2026-12-31","expectedRevision":"1"}`, "ops", "archive-tax-year-position"), &archPos); err != nil {
		t.Fatal(err)
	}
	if archPos.Status != planning.EnvelopeStatusTombstoned || archPos.Revision != "2" {
		t.Fatalf("unexpected archived tax-year position: %+v", archPos)
	}
	repNotFound, err := command(t, cfg, dbPath, `{"taxYear":2026}`, "ops", "get-tax-year-position")
	if err == nil || repNotFound.Error == nil || repNotFound.Error.Code != "not_found" {
		t.Fatalf("expected not_found after archive-tax-year-position, got err=%v rep=%+v", err, repNotFound)
	}
	var readoptPos planning.VersionedEnvelope[planning.TaxYearPosition]
	if err := json.Unmarshal(mustCommand(t, cfg, dbPath, `{"effectiveAt":"2027-01-02","payload":{"taxYear":2026,"filingStatus":"married_joint"}}`, "ops", "save-tax-year-position"), &readoptPos); err != nil {
		t.Fatal(err)
	}
	if readoptPos.Revision != "3" || readoptPos.Status != planning.EnvelopeStatusActive {
		t.Fatalf("expected revision 3 active on re-adoption, got %+v", readoptPos)
	}

	// 6. Verify read-only ops never create a missing database file.
	missingDB := filepath.Join(t.TempDir(), "never-created.sqlite")
	for _, tc := range []struct {
		op   string
		body string
	}{
		{"get-tax-year-position", `{"taxYear":2026}`},
		{"list-tax-year-positions", `{}`},
		{"get-private-business-k1", `{"id":"k1-x"}`},
		{"list-private-business-k1s", `{}`},
		{"project-tax-year-position", `{"taxYear":2026,"asOf":"2026-12-31"}`},
	} {
		_, _ = command(t, cfg, missingDB, tc.body, "ops", tc.op)
		if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
			t.Fatalf("read-only %s created missing database file", tc.op)
		}
	}
}
