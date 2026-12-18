package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("property_summary", runPropertySummaryOperationContracts)
}

func runPropertySummaryOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// Seed C1 entities, property with costBasisAdjustmentUsd, mortgage with propertyId/autopayAccountId,
	// card with autopay/holders, recurring bill with obligationMeta, C2 deed + capital_improvement docs,
	// and C1 ownership edge so property-summary exercises every nested object against Draft 2020-12.
	h.run("save-household-entity", object{
		"effectiveAt": "2026-01-01",
		"payload":     object{"id": "alex", "kind": "person", "displayName": "Alex Rivera"},
	})
	h.run("save-household-entity", object{
		"effectiveAt": "2026-01-01",
		"payload":     object{"id": "ren", "kind": "person", "displayName": "Ren Rivera"},
	})
	h.run("save-real-estate-property", object{
		"property": object{
			"id":                        "home-oak-ave",
			"name":                      "Oak Avenue Residence",
			"kind":                      "primary_residence",
			"owner":                     "Alex & Ren",
			"purchaseDate":              "2024-06-01",
			"purchasePrice":             object{"currency": "USD", "amount": "500000.00"},
			"closingCosts":              object{"currency": "USD", "amount": "12500.00"},
			"capitalImprovements":       object{"currency": "USD", "amount": "15000.00"},
			"costBasisAdjustmentUsd":    object{"currency": "USD", "amount": "3250.50"},
			"primaryResidenceStartDate": "2024-06-01",
			"primaryResidenceEndDate":   "2026-06-15",
		},
	})
	h.run("save-lender-loan", object{
		"id":                 "oak-mtg",
		"date":               "2024-06-01",
		"principal":          object{"currency": "USD", "amount": "400000.00"},
		"openingEscrow":      object{"currency": "USD", "amount": "2400.00"},
		"originalTermMonths": 360,
		"monthlyPI":          object{"currency": "USD", "amount": "2398.20"},
		"pmi":                object{"monthly": object{"currency": "USD", "amount": "125.00"}, "months": 24},
		"propertyId":         "home-oak-ave",
		"autopayAccountId":   "joint-checking",
	})
	h.run("save-card", object{
		"id":                       "everyday",
		"name":                     "Everyday Rewards",
		"closingDay":               25,
		"paymentDay":               18,
		"autopayAccountId":         "joint-checking",
		"primaryHolderEntityRef":   "entity:alex",
		"authorizedUserEntityRefs": []any{"entity:ren"},
	})
	cards := h.run("list-cards", h.examples["list-cards"]).([]any)
	if len(cards) != 1 {
		t.Fatalf("expected 1 card from list-cards, got %+v", cards)
	}
	h.run("save-entry", object{
		"entry": object{
			"id":        "electric",
			"name":      "City Electric",
			"kind":      "expense",
			"category":  "utilities",
			"cardId":    "everyday",
			"frequency": "monthly",
			"startDate": "2026-01-01",
			"amount":    object{"currency": "USD", "amount": "149.99"},
			"obligationMeta": object{
				"linkedPropertyId":   "home-oak-ave",
				"provider":           "City Power Co.",
				"accountNumberLast4": "4821",
				"autopay":            true,
				"paymentMethodRef":   "card:everyday",
				"portalUrl":          "https://power.example.invalid/pay",
				"notes":              "Autopay via Everyday card.",
			},
		},
	})
	h.run("list-budget-records", object{})
	h.run("list-lender-loans", object{})
	h.run("get-real-estate-property", object{"id": "home-oak-ave"})
	h.run("list-real-estate-properties", object{})

	sha1 := strings.Repeat("1", 64)
	sha2 := strings.Repeat("2", 64)
	h.run("save-document-ref", object{
		"effectiveAt": "2026-06-01",
		"payload": object{
			"id":            "oak-deed",
			"kind":          "deed",
			"title":         "Oak Avenue Recorded Deed",
			"uri":           "file:///demo/oak-deed.pdf",
			"sha256":        sha1,
			"effectiveDate": "2024-06-01",
			"verifiedAt":    "2026-06-01T12:00:00Z",
			"linkedRefs":    []any{"property:home-oak-ave"},
		},
	})
	h.run("save-document-ref", object{
		"effectiveAt": "2026-06-01",
		"payload": object{
			"id":            "oak-roof-2025",
			"kind":          "capital_improvement",
			"title":         "Oak Avenue Roof Replacement Invoice",
			"uri":           "file:///demo/oak-roof-2025.pdf",
			"sha256":        sha2,
			"effectiveDate": "2025-07-01",
			"verifiedAt":    "2026-06-01T12:00:00Z",
			"linkedRefs":    []any{"property:home-oak-ave"},
		},
	})
	h.run("save-ownership-edge", object{
		"effectiveAt": "2026-06-01",
		"payload": object{
			"assetRef":       "property:home-oak-ave",
			"currentTitling": object{"kind": "joint", "holderRefs": []any{"entity:alex", "entity:ren"}},
			"targetTitling":  object{"kind": "joint", "holderRefs": []any{"entity:alex", "entity:ren"}},
			"fundingStatus":  "intentionally_outside",
			"owners": []any{
				object{"entityRef": "entity:alex", "bps": 5000},
				object{"entityRef": "entity:ren", "bps": 5000},
			},
			"beneficiaries":    object{"applicability": "not_applicable", "primary": []any{}, "contingent": []any{}},
			"transferEvidence": "survivorship",
			"verifiedAsOf":     "2026-06-01",
		},
	})

	// Run published property-summary sample and verify schema + zero URI leakage.
	res := h.run("property-summary", h.examples["property-summary"]).(object)
	rawRes, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawRes), "file:///") || strings.Contains(string(rawRes), `"uri"`) {
		t.Fatalf("property-summary leaked raw DocumentRef.uri: %s", rawRes)
	}
	props := res["properties"].([]any)
	if len(props) != 1 {
		t.Fatalf("expected 1 property in summary, got %+v", props)
	}
	item := props[0].(object)
	if item["completeness"].(object)["complete"] != true {
		t.Fatalf("expected complete property summary, got %+v", item["completeness"])
	}
}

func TestPropertySummaryAndExtendedSchemas(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	// Verify catalog entries for property-summary and list-cards.
	var loansCat, budgetCat []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "loans"), &loansCat); err != nil {
		t.Fatal(err)
	}
	foundSummary := false
	for _, entry := range loansCat {
		if entry.Name == "property-summary" {
			foundSummary = true
			if entry.HouseholdAccess != "read" {
				t.Fatalf("property-summary householdAccess = %q, want read", entry.HouseholdAccess)
			}
		}
	}
	if !foundSummary {
		t.Fatal("property-summary missing from loans catalog")
	}

	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "budget"), &budgetCat); err != nil {
		t.Fatal(err)
	}
	foundListCards := false
	for _, entry := range budgetCat {
		if entry.Name == "list-cards" {
			foundListCards = true
			if entry.HouseholdAccess != "read" {
				t.Fatalf("list-cards householdAccess = %q, want read", entry.HouseholdAccess)
			}
		}
	}
	if !foundListCards {
		t.Fatal("list-cards missing from budget catalog")
	}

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

	type object = map[string]any
	propSumReq, propSumRes := loadSchema("property-summary")
	saveEntryReq, _ := loadSchema("save-entry")
	saveCardReq, _ := loadSchema("save-card")
	saveLoanReq, _ := loadSchema("save-lender-loan")

	// Verify property-summary result schema strictly rejects any raw uri field on PropertyDocumentSummary.
	docWithURI := object{
		"asOf": "2026-06-15",
		"properties": []any{
			object{
				"property": object{
					"id": "home-oak-ave", "name": "Oak", "kind": "primary_residence",
					"owner": "Alex", "purchaseDate": "2024-06-01", "archived": false, "revision": "1",
				},
				"costBasis": object{
					"purchasePriceUsd":       object{"currency": "USD", "amount": "500000.00"},
					"closingCostsUsd":        object{"currency": "USD", "amount": "0.00"},
					"capitalImprovementsUsd": object{"currency": "USD", "amount": "0.00"},
					"adjustedBasisUsd":       object{"currency": "USD", "amount": "500000.00"},
					"capitalImprovementDocs": []any{},
					"basisAuditStatus":       "documented",
				},
				"deedDocs": []any{
					object{
						"id": "oak-deed", "kind": "deed", "title": "Deed",
						"effectiveDate": "2024-06-01", "status": "current",
						"uri": "file:///demo/leaked.pdf",
					},
				},
				"otherLinkedDocs":      []any{},
				"mortgages":            []any{},
				"totalMortgageDebtUsd": object{"currency": "USD", "amount": "0.00"},
				"recurringBills":       []any{},
				"recurringCostSummary": object{
					"activeBillCount":                    0,
					"annualizedRecurringBillsUsd":        object{"currency": "USD", "amount": "0.00"},
					"monthlyEquivalentRecurringBillsUsd": object{"currency": "USD", "amount": "0.00"},
					"categoryBreakdown":                  []any{},
				},
				"paymentPlumbing": object{"accounts": []any{}, "cards": []any{}},
				"completeness":    object{"complete": true, "gaps": []any{}},
			},
		},
	}
	if err := propSumRes.Validate(docWithURI); err == nil {
		t.Fatal("property-summary resultSchema unexpectedly accepted raw DocumentRef.uri")
	}

	usd100 := object{"currency": "USD", "amount": "100.00"}
	invalidCases := []struct {
		name   string
		schema *jsonschema.Resolved
		body   object
	}{
		{"property-summary missing asOf", propSumReq, object{}},
		{"property-summary invalid asOf", propSumReq, object{"asOf": "2026-06"}},
		{"property-summary invalid propertyId", propSumReq, object{"asOf": "2026-06-15", "propertyId": "BAD ID"}},
		{"save-entry empty obligationMeta", saveEntryReq, object{"entry": object{"id": "b1", "name": "Bill", "kind": "expense", "frequency": "monthly", "startDate": "2026-01-01", "amount": usd100, "obligationMeta": object{}}}},
		{"save-entry obligationMeta on income", saveEntryReq, object{"entry": object{"id": "p1", "name": "Pay", "kind": "income", "frequency": "monthly", "startDate": "2026-01-01", "amount": usd100, "obligationMeta": object{"provider": "Employer"}}}},
		{"save-entry obligationMeta on once", saveEntryReq, object{"entry": object{"id": "b1", "name": "Once", "kind": "expense", "frequency": "once", "startDate": "2026-01-01", "amount": usd100, "obligationMeta": object{"provider": "Vendor"}}}},
		{"save-entry 5-digit accountNumberLast4", saveEntryReq, object{"entry": object{"id": "b1", "name": "Bill", "kind": "expense", "frequency": "monthly", "startDate": "2026-01-01", "amount": usd100, "obligationMeta": object{"accountNumberLast4": "12345"}}}},
		{"save-entry http portalUrl", saveEntryReq, object{"entry": object{"id": "b1", "name": "Bill", "kind": "expense", "frequency": "monthly", "startDate": "2026-01-01", "amount": usd100, "obligationMeta": object{"portalUrl": "http://example.invalid/pay"}}}},
		{"save-entry javascript portalUrl", saveEntryReq, object{"entry": object{"id": "b1", "name": "Bill", "kind": "expense", "frequency": "monthly", "startDate": "2026-01-01", "amount": usd100, "obligationMeta": object{"portalUrl": "javascript:alert(1)"}}}},
		{"save-entry creds in portalUrl", saveEntryReq, object{"entry": object{"id": "b1", "name": "Bill", "kind": "expense", "frequency": "monthly", "startDate": "2026-01-01", "amount": usd100, "obligationMeta": object{"portalUrl": "https://user:pass@example.invalid/pay"}}}},
		{"save-entry bad paymentMethodRef", saveEntryReq, object{"entry": object{"id": "b1", "name": "Bill", "kind": "expense", "frequency": "monthly", "startDate": "2026-01-01", "amount": usd100, "obligationMeta": object{"paymentMethodRef": "wire:checking"}}}},
		{"save-card bad autopayAccountId", saveCardReq, object{"id": "everyday", "name": "Card", "closingDay": 25, "paymentDay": 18, "autopayAccountId": "BAD ID"}},
		{"save-card bad primaryHolderEntityRef", saveCardReq, object{"id": "everyday", "name": "Card", "closingDay": 25, "paymentDay": 18, "primaryHolderEntityRef": "person:alex"}},
		{"save-card duplicate authorizedUserEntityRefs", saveCardReq, object{"id": "everyday", "name": "Card", "closingDay": 25, "paymentDay": 18, "authorizedUserEntityRefs": []any{"entity:ren", "entity:ren"}}},
		{"save-lender-loan bad propertyId", saveLoanReq, object{"id": "mtg-1", "date": "2026-01-01", "principal": usd100, "propertyId": "BAD PROP"}},
		{"save-lender-loan bad autopayAccountId", saveLoanReq, object{"id": "mtg-1", "date": "2026-01-01", "principal": usd100, "autopayAccountId": "BAD ACCT"}},
	}
	for _, tc := range invalidCases {
		if err := tc.schema.Validate(tc.body); err == nil {
			t.Errorf("schema unexpectedly accepted invalid case %q: %+v", tc.name, tc.body)
		}
	}

	// Read-only DB isolation: calling property-summary and list-cards on missing DB must not create it.
	missingDB := filepath.Join(t.TempDir(), "never-created.sqlite")
	for _, tc := range []struct {
		op, body string
	}{
		{"property-summary", `{"asOf":"2026-06-15"}`},
		{"list-cards", `{}`},
	} {
		r, err := command(t, cfg, missingDB, tc.body, "ops", tc.op)
		if err == nil || r.Error == nil {
			t.Fatalf("%s on missing DB unexpectedly succeeded: %+v", tc.op, r)
		}
		if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
			t.Fatalf("%s created missing DB file: %v", tc.op, statErr)
		}
	}

	// Live CLI JSON error envelope for unknown propertyId -> not_found.
	db := filepath.Join(t.TempDir(), "prop-summary-errors.sqlite")
	mustCommand(t, cfg, db, `{"date":"2026-01-01","amount":{"currency":"USD","amount":"100.00"}}`, "ops", "set-opening-cash")
	r, err := command(t, cfg, db, `{"asOf":"2026-06-15","propertyId":"nonexistent"}`, "ops", "property-summary")
	if err == nil || r.Error == nil || r.Error.Code != "not_found" {
		t.Fatalf("missing property-summary = %+v (err=%v), want not_found", r.Error, err)
	}
}
