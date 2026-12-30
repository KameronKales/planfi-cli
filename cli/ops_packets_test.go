package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("packets", runPacketsOperationContracts)
}

func runPacketsOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// Seed minimal synthetic household data so both published packets samples
	// validate and execute end-to-end inside TestOperationContracts.
	h.run("save-household-entity", object{
		"effectiveAt": "2026-05-01",
		"payload": object{
			"id":          "packets-alex",
			"kind":        "person",
			"displayName": "Alex Rivera",
		},
	})
	h.run("set-opening-cash", object{
		"date":   "2026-05-01",
		"amount": object{"currency": "USD", "amount": "15000.00"},
	})

	graph := h.run("household-graph", h.examples["household-graph"]).(object)
	if graph["asOf"] != "2026-06-15" || graph["schemaVersion"] != float64(1) {
		t.Fatalf("unexpected household-graph result: %+v", graph)
	}
	if sm, ok := graph["scopeMeta"].(object); !ok || sm["viewScope"] != "full" || sm["policyDigest"] != nil {
		t.Fatalf("unexpected preset household-graph scopeMeta: %+v", graph["scopeMeta"])
	}

	customPolicy := object{
		"schemaVersion":              1,
		"baseScope":                  "cpa",
		"allowDomains":               []any{"document-ref", "household-entity"},
		"denyDomains":                []any{"insurance-policy"},
		"allowFieldGroups":           []any{"account_tax_basis"},
		"denyFieldGroups":            []any{"document_uri"},
		"allowGraphNodeKinds":        []any{"entity"},
		"denyGraphNodeKinds":         []any{"policy"},
		"allowGraphEdgeKinds":        []any{"ownership"},
		"denyGraphEdgeKinds":         []any{"insured_by"},
		"allowHealthFlagCategories":  []any{"documents"},
		"denyHealthFlagCategories":   []any{"coverage"},
		"allowDocumentKinds":         []any{"1040"},
		"denyDocumentKinds":          []any{"poa"},
		"allowEstateInstrumentKinds": []any{"revocable_trust"},
		"denyEstateInstrumentKinds":  []any{"med_poa"},
		"allowAdvisorRoles":          []any{"cpa"},
		"denyAdvisorRoles":           []any{"insurance"},
		"allowDecisionCategories":    []any{"tax"},
		"denyDecisionCategories":     []any{"insurance"},
		"allowOtherAssetKinds":       []any{"vehicle"},
		"denyOtherAssetKinds":        []any{"crypto_custody"},
		"allowAssetRefs":             []any{"entity:packets-alex"},
		"denyAssetRefs":              []any{"entity:excluded"},
		"taxYears":                   []any{2026},
		"effectiveRange":             object{"from": "2026-01-01", "until": "2026-12-31"},
	}

	customGraph := h.run("household-graph", object{
		"asOf":             "2026-06-15",
		"visibilityPolicy": customPolicy,
	}).(object)
	if sm, ok := customGraph["scopeMeta"].(object); !ok || sm["viewScope"] != "custom" {
		t.Fatalf("unexpected custom household-graph scopeMeta: %+v", customGraph["scopeMeta"])
	} else if digest, ok := sm["policyDigest"].(string); !ok || len(digest) != 64 {
		t.Fatalf("unexpected custom household-graph policyDigest: %+v", sm["policyDigest"])
	}

	pkt := h.run("export-packet", h.examples["export-packet"]).(object)
	if pkt["kind"] != "spouse" || pkt["format"] != "json" || pkt["asOf"] != "2026-06-15" {
		t.Fatalf("unexpected export-packet result: %+v", pkt)
	}
	if sm, ok := pkt["scopeMeta"].(object); !ok || sm["viewScope"] != "spouse" || sm["policyDigest"] != nil {
		t.Fatalf("unexpected preset export-packet scopeMeta: %+v", pkt["scopeMeta"])
	}

	customPkt := h.run("export-packet", object{
		"kind":             "cpa",
		"asOf":             "2026-06-15",
		"taxYear":          2026,
		"format":           "json",
		"visibilityPolicy": customPolicy,
	}).(object)
	if sm, ok := customPkt["scopeMeta"].(object); !ok || sm["viewScope"] != "custom" {
		t.Fatalf("unexpected custom export-packet scopeMeta: %+v", customPkt["scopeMeta"])
	} else if digest, ok := sm["policyDigest"].(string); !ok || len(digest) != 64 {
		t.Fatalf("unexpected custom export-packet policyDigest: %+v", sm["policyDigest"])
	}

	// Negative Draft 2020-12 contract fixtures for VisibilityPolicy/v1 and ScopeProjectionMeta/v1.
	for _, tc := range []struct {
		name string
		op   string
		body object
	}{
		{"household-graph viewScope custom on input", "household-graph", object{"asOf": "2026-06-15", "viewScope": "custom"}},
		{"household-graph baseScope custom on input", "household-graph", object{"asOf": "2026-06-15", "visibilityPolicy": object{"schemaVersion": 1, "baseScope": "custom"}}},
		{"household-graph simultaneous viewScope+visibilityPolicy", "household-graph", object{"asOf": "2026-06-15", "viewScope": "cpa", "visibilityPolicy": object{"schemaVersion": 1, "baseScope": "cpa"}}},
		{"household-graph unknown policy field", "household-graph", object{"asOf": "2026-06-15", "visibilityPolicy": object{"schemaVersion": 1, "unknownField": true}}},
		{"household-graph unknown effectiveRange field", "household-graph", object{"asOf": "2026-06-15", "visibilityPolicy": object{"schemaVersion": 1, "effectiveRange": object{"from": "2026-01-01", "extra": true}}}},
		{"household-graph empty effectiveRange", "household-graph", object{"asOf": "2026-06-15", "visibilityPolicy": object{"schemaVersion": 1, "effectiveRange": object{}}}},
		{"household-graph empty taxYears", "household-graph", object{"asOf": "2026-06-15", "visibilityPolicy": object{"schemaVersion": 1, "taxYears": []any{}}}},
		{"household-graph unknown domain", "household-graph", object{"asOf": "2026-06-15", "visibilityPolicy": object{"schemaVersion": 1, "allowDomains": []any{"bogus-domain"}}}},
		{"export-packet viewScope custom on input", "export-packet", object{"kind": "cpa", "asOf": "2026-06-15", "taxYear": 2026, "viewScope": "custom"}},
		{"export-packet simultaneous viewScope+visibilityPolicy", "export-packet", object{"kind": "cpa", "asOf": "2026-06-15", "taxYear": 2026, "viewScope": "cpa", "visibilityPolicy": object{"schemaVersion": 1, "baseScope": "cpa"}}},
		{"export-packet unknown policy field", "export-packet", object{"kind": "spouse", "asOf": "2026-06-15", "visibilityPolicy": object{"schemaVersion": 1, "extra": 1}}},
	} {
		if err := h.validateRequest(tc.op, tc.body); err == nil {
			t.Errorf("%s: request schema unexpectedly accepted %+v", tc.name, tc.body)
		}
	}

	// Negative ScopeProjectionMeta result fixtures: custom requires 64-hex policyDigest, presets forbid policyDigest.
	cloneGraph := func(sm object) object {
		cp := object{}
		for k, v := range customGraph {
			cp[k] = v
		}
		cp["scopeMeta"] = sm
		return cp
	}
	for _, tc := range []struct {
		name string
		meta object
	}{
		{"custom missing policyDigest", object{"viewScope": "custom", "policyOmittedDomains": []any{}, "authorizationBoundaryNotice": planning.ViewScopeAuthorizationBoundaryNotice}},
		{"custom bad policyDigest", object{"viewScope": "custom", "policyDigest": "not-64-hex", "policyOmittedDomains": []any{}, "authorizationBoundaryNotice": planning.ViewScopeAuthorizationBoundaryNotice}},
		{"preset with policyDigest", object{"viewScope": "cpa", "policyDigest": strings.Repeat("a", 64), "policyOmittedDomains": []any{}, "authorizationBoundaryNotice": planning.ViewScopeAuthorizationBoundaryNotice}},
		{"unknown viewScope in result", object{"viewScope": "admin", "policyOmittedDomains": []any{}, "authorizationBoundaryNotice": planning.ViewScopeAuthorizationBoundaryNotice}},
	} {
		if err := h.validateResult("household-graph", cloneGraph(tc.meta)); err == nil {
			t.Errorf("household-graph result schema unexpectedly accepted %s: %+v", tc.name, tc.meta)
		}
	}
}

func seedPacketsTestHousehold(t *testing.T, dbPath string) {
	t.Helper()
	ctx := context.Background()
	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() {
		if cerr := h.Close(); cerr != nil {
			t.Fatalf("close db: %v", cerr)
		}
	}()

	for _, ent := range []planning.HouseholdEntity{
		{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
		{ID: "ren", Kind: planning.HouseholdEntityPerson, DisplayName: "Ren Rivera"},
		{ID: "rivera-trust", Kind: planning.HouseholdEntityTrust, DisplayName: "Rivera Living Trust"},
	} {
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-01",
			Payload:     ent,
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity(%s): %v", ent.ID, err)
		}
	}

	if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.EstateInstrument{
			ID:          "trust-1",
			Kind:        planning.EstateInstrumentRevocableTrust,
			SubjectRefs: []planning.AssetRef{"entity:rivera-trust"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleGrantor, Priority: 1, EntityRef: "entity:alex"},
				{Role: planning.EstateRoleTrustee, Priority: 1, EntityRef: "entity:alex"},
				{Role: planning.EstateRoleSuccessorTrustee, Priority: 2, EntityRef: "entity:ren"},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEstateInstrument(trust): %v", err)
	}
	if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.EstateInstrument{
			ID:          "med-poa-canary",
			Kind:        planning.EstateInstrumentMedPOA,
			SubjectRefs: []planning.AssetRef{"entity:alex"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleAgent, Priority: 1, EntityRef: "entity:ren"},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEstateInstrument(med_poa): %v", err)
	}

	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Elm Street Home",
			Kind:                      "primary_residence",
			Owner:                     "Alex & Ren",
			PurchaseDate:              "2021-05-01",
			PurchasePrice:             planning.USDFromCents(400000_00),
			PrimaryResidenceStartDate: "2021-05-01",
			PrimaryResidenceEndDate:   "2026-06-15",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}

	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(12500_00), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	autopayFalse := false
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "home-water",
		Kind:      planning.Expense,
		Name:      "City Water",
		Amount:    planning.USDFromCents(95_00),
		Frequency: planning.Monthly,
		StartDate: "2026-01-10",
		ObligationMeta: &planning.RecurringObligationMeta{
			LinkedPropertyID:   "home",
			Provider:           "City Water Utility",
			AccountNumberLast4: "7391",
			Autopay:            &autopayFalse,
			PortalURL:          "https://canary-util.example/pay",
			Notes:              "CANARY_BILL_NOTE",
		},
	}, ""); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}

	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "manual-canary-1",
		Destination: "checking",
		Date:        "2026-03-12",
		Payee:       "CANARY_CARD_SWIPE_PHARMACY",
		Amount:      planning.USDFromCents(-48_50),
		Category:    "pharmacy",
	}); err != nil {
		t.Fatalf("SaveManualPosting: %v", err)
	}

	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-taxable",
			Name:        "Joint Taxable Brokerage",
			Kind:        "brokerage",
			Institution: "Vanguard",
			Owners:      []string{"alex", "ren"},
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(100000_00)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(brokerage): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "hsa-acct",
			Name:        "Family HSA",
			Kind:        "hsa",
			Institution: "Fidelity",
			Owners:      []string{"alex"},
			OpenedOn:    "2020-01-01",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(12000_00)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(hsa): %v", err)
	}
	if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
		Receipt: planning.HSAReceipt{
			ID:           "hsa-1",
			HSAAccountID: "hsa-acct",
			ServiceDate:  "2026-04-10",
			Provider:     "Community Dental",
			Description:  "Annual checkup",
			Amount:       planning.USDFromCents(850_25),
		},
	}); err != nil {
		t.Fatalf("SaveHSAReceipt: %v", err)
	}

	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:         "home-mortgage",
		Date:       "2026-06-01",
		PropertyID: "home",
		Principal:  planning.USDFromCents(200000_00),
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}

	zeroUSD := planning.USDFromCents(0)
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2026-06-15",
		Payload: planning.OtherAsset{
			ID:           "vehicle-1",
			Kind:         planning.OtherAssetVehicle,
			Name:         "Family Sedan",
			ValuationUSD: &zeroUSD,
			ValuedAsOf:   "2026-06-15",
			CustodyNote:  "CANARY_CUSTODY_SAFE_LOCATION",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}

	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.InsurancePolicy{
			ID:                "life-alex",
			Kind:              planning.InsurancePolicyTermLife,
			Carrier:           "Synthetic Life",
			PolicyNumber:      "CANARY_POL_44210",
			EmployerSponsored: true,
			InsuredEntityID:   "alex",
			OwnerEntityID:     "alex",
			CoverageAmount:    planning.USDFromCents(1000000_00),
			Deductible:        planning.USDFromCents(0),
			AnnualPremium:     planning.USDFromCents(900_00),
			RenewalDate:       "2026-12-01",
			TermEndDate:       "2036-12-01",
			Beneficiaries: &planning.PolicyBeneficiaries{
				Primary: []planning.PolicyBeneficiaryShare{{EntityID: "ren", Bps: 10000}},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}

	if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.OwnershipEdge{
			AssetRef: "property:home",
			CurrentTitling: planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleJoint,
				HolderRefs: []planning.AssetRef{"entity:alex", "entity:ren"},
			},
			TargetTitling: planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleTrust,
				HolderRefs: []planning.AssetRef{"entity:rivera-trust"},
			},
			FundingStatus:    planning.OwnershipFundingPending,
			Owners:           []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 5000}, {EntityRef: "entity:ren", Bps: 5000}},
			Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
			TransferEvidence: planning.TransferEvidenceNone,
		},
	}); err != nil {
		t.Fatalf("SaveOwnershipEdge: %v", err)
	}

	sha := strings.Repeat("a", 64)
	for _, doc := range []planning.DocumentRef{
		{
			ID:            "doc-deed",
			Kind:          planning.DocumentKindDeed,
			Title:         "Elm Street Deed",
			URI:           "file:///demo/CANARY_LOCAL_URI_deed.pdf",
			SHA256:        sha,
			EffectiveDate: "2021-05-01",
			VerifiedAt:    "2026-05-01T12:00:00Z",
			LinkedRefs:    []planning.AssetRef{"property:home"},
		},
		{
			ID:            "doc-1040",
			Kind:          planning.DocumentKind1040,
			Title:         "2025 Form 1040",
			URI:           "file:///demo/CANARY_LOCAL_URI_1040.pdf",
			SHA256:        strings.Repeat("b", 64),
			EffectiveDate: "2026-04-15",
			TaxYear:       2025,
			LinkedRefs:    []planning.AssetRef{"entity:alex"},
		},
		{
			ID:            "doc-med-poa",
			Kind:          planning.DocumentKindPOA,
			POAType:       planning.POATypeMedical,
			Title:         "CANARY_MED_POA_DIRECTIVE",
			URI:           "file:///demo/CANARY_LOCAL_URI_medpoa.pdf",
			SHA256:        strings.Repeat("c", 64),
			EffectiveDate: "2026-01-15",
			LinkedRefs:    []planning.AssetRef{"entity:alex"},
		},
	} {
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			EffectiveAt: "2026-01-15",
			Payload:     doc,
		}); err != nil {
			t.Fatalf("SaveDocumentRef(%s): %v", doc.ID, err)
		}
	}

	for _, contact := range []planning.AdvisorContact{
		{
			ID:         "cpa-1",
			Role:       planning.AdvisorRoleCPA,
			Name:       "Jordan Lee CPA",
			Firm:       "Rivera Tax Advisory",
			Email:      "cpa@example.test",
			Phone:      "555-0101",
			Notes:      "CANARY_ADVISOR_PRIVATE_NOTE",
			LinkedRefs: []planning.AssetRef{"entity:alex"},
		},
		{
			ID:         "attorney-1",
			Role:       planning.AdvisorRoleEstateAttorney,
			Name:       "Morgan Patel Esq",
			Firm:       "Patel Estate Law",
			Email:      "estate@example.test",
			Phone:      "555-0102",
			Notes:      "CANARY_ADVISOR_PRIVATE_NOTE",
			LinkedRefs: []planning.AssetRef{"entity:rivera-trust"},
		},
	} {
		if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
			EffectiveAt: "2026-01-15",
			Payload:     contact,
		}); err != nil {
			t.Fatalf("SaveAdvisorContact(%s): %v", contact.ID, err)
		}
	}
}

func TestPacketsOperationsCatalogSchemaAndErrors(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	// 1. Verify catalog domain and operation counts (packets adds 2 read-only ops,
	//    advancing canonical catalog to 207 ops across 17 domains).
	var canonicalCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
		DeprecatedFor   string `json:"deprecatedFor,omitempty"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-exclude-deprecated"), &canonicalCatalog); err != nil {
		t.Fatal(err)
	}
	if len(canonicalCatalog) < 207 {
		t.Fatalf("canonical catalog (-exclude-deprecated) len = %d, want >= 207", len(canonicalCatalog))
	}
	var fullCatalog []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog"), &fullCatalog); err != nil {
		t.Fatal(err)
	}
	if len(fullCatalog) != len(canonicalCatalog)+7 {
		t.Fatalf("full catalog len = %d, want %d (%d canonical + 7 deprecated aliases)", len(fullCatalog), len(canonicalCatalog)+7, len(canonicalCatalog))
	}
	domains := map[string]int{}
	for _, op := range canonicalCatalog {
		domains[op.Domain]++
	}
	if len(domains) < 17 {
		t.Fatalf("canonical catalog domain count = %d (%v), want >= 17", len(domains), domains)
	}
	if domains["packets"] != 2 {
		t.Fatalf("packets domain count = %d, want 2", domains["packets"])
	}

	var packetsCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "packets"), &packetsCatalog); err != nil {
		t.Fatal(err)
	}
	wantPacketsOps := []struct {
		name   string
		access string
	}{
		{"export-packet", "read"},
		{"household-graph", "read"},
	}
	if len(packetsCatalog) != len(wantPacketsOps) {
		t.Fatalf("packets catalog len = %d, want %d: %+v", len(packetsCatalog), len(wantPacketsOps), packetsCatalog)
	}
	for i, want := range wantPacketsOps {
		got := packetsCatalog[i]
		if got.Name != want.name || got.Domain != "packets" || got.HouseholdAccess != want.access {
			t.Fatalf("packets catalog[%d] = %+v, want {Name:%s Domain:packets HouseholdAccess:%s}", i, got, want.name, want.access)
		}
	}

	// 2. Verify published samples are privacy-safe and resolve Draft 2020-12 schemas.
	for _, opName := range []string{"household-graph", "export-packet"} {
		rawSample := string(mustCommand(t, cfg, "", "", "ops", "sample", opName))
		for _, forbidden := range []string{"/Users/", "/home/", `C:\Users\`, "https://", "http://", "@gmail.com"} {
			if strings.Contains(rawSample, forbidden) {
				t.Fatalf("sample %q contains forbidden pattern %q: %s", opName, forbidden, rawSample)
			}
		}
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

	graphReqSchema, graphResSchema := loadSchema("household-graph")
	packetReqSchema, packetResSchema := loadSchema("export-packet")
	auditReqSchema, auditResSchema := loadSchema("audit-log")

	db := filepath.Join(t.TempDir(), "packets.sqlite")
	seedPacketsTestHousehold(t, db)

	decodeJSON := func(raw []byte) any {
		t.Helper()
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("unmarshal json: %v\nraw=%s", err, string(raw))
		}
		return v
	}

	// 3. Validate live household-graph responses across omitted viewScope and all 6 ViewScopes.
	for _, scope := range append([]planning.ViewScope{""}, planning.AllViewScopes()...) {
		req := map[string]any{
			"asOf": "2026-06-15",
		}
		if scope != "" {
			req["viewScope"] = string(scope)
		}
		reqBytes, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := graphReqSchema.Validate(decodeJSON(reqBytes)); err != nil {
			t.Fatalf("household-graph request schema rejected valid scope %q: %v", scope, err)
		}
		resBytes := mustCommand(t, cfg, db, string(reqBytes), "ops", "household-graph")
		if err := graphResSchema.Validate(decodeJSON(resBytes)); err != nil {
			t.Fatalf("household-graph result schema rejected live response for scope %q: %v", scope, err)
		}
		var got planning.HouseholdGraphResult
		if err := json.Unmarshal(resBytes, &got); err != nil {
			t.Fatalf("unmarshal household-graph result (%q): %v", scope, err)
		}
		wantScope := scope
		if wantScope == "" {
			wantScope = planning.ViewScopeFull
		}
		if got.ScopeMeta.ViewScope != wantScope {
			t.Fatalf("household-graph scope = %q, want %q", got.ScopeMeta.ViewScope, wantScope)
		}
		if got.ScopeMeta.AuthorizationBoundaryNotice != planning.ViewScopeAuthorizationBoundaryNotice {
			t.Fatalf("household-graph boundary notice mismatch: %q", got.ScopeMeta.AuthorizationBoundaryNotice)
		}
		if wantScope == planning.ViewScopeCPA {
			resText := string(resBytes)
			for _, canary := range []string{"CANARY_MED_POA", "CANARY_LOCAL_URI", "CANARY_CARD_SWIPE", "CANARY_POL_44210", "CANARY_ADVISOR_PRIVATE_NOTE", "CANARY_CUSTODY", "CANARY_BILL_NOTE"} {
				if strings.Contains(resText, canary) {
					t.Fatalf("cpa household-graph leaked canary %q", canary)
				}
			}
		}
	}

	// 4. Validate live export-packet responses across all 5 packet kinds, json/html/svg formats, and all 6 scopes.
	for _, kind := range planning.AllPacketKinds() {
		formats := []planning.PacketFormat{"", planning.PacketFormatJSON, planning.PacketFormatHTML}
		if kind.SupportsSVG() {
			formats = append(formats, planning.PacketFormatSVG)
		}
		for _, format := range formats {
			req := map[string]any{
				"kind": string(kind),
				"asOf": "2026-06-15",
			}
			if format != "" {
				req["format"] = string(format)
			}
			if kind == planning.PacketKindCPA {
				req["taxYear"] = 2026
			}
			if kind == planning.PacketKindSpouse {
				req["realEstateMarketValues"] = map[string]any{
					"home": map[string]any{"currency": "USD", "amount": "450000.00"},
				}
			}
			reqBytes, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			if err := packetReqSchema.Validate(decodeJSON(reqBytes)); err != nil {
				t.Fatalf("export-packet request schema rejected valid (%s/%s): %v", kind, format, err)
			}
			resBytes := mustCommand(t, cfg, db, string(reqBytes), "ops", "export-packet")
			if err := packetResSchema.Validate(decodeJSON(resBytes)); err != nil {
				t.Fatalf("export-packet result schema rejected live response (%s/%s): %v", kind, format, err)
			}

			var got planning.ExportPacketResult
			if err := json.Unmarshal(resBytes, &got); err != nil {
				t.Fatalf("unmarshal export-packet (%s/%s): %v", kind, format, err)
			}
			wantFmt := format
			if wantFmt == "" {
				wantFmt = planning.PacketFormatJSON
			}
			if got.Kind != kind || got.Format != wantFmt {
				t.Fatalf("export-packet (%s/%s): got kind=%q format=%q", kind, format, got.Kind, got.Format)
			}
			switch wantFmt {
			case planning.PacketFormatHTML:
				if got.HTML == "" {
					t.Fatalf("export-packet (%s/html): empty HTML", kind)
				}
				if !strings.Contains(got.HTML, "Content-Security-Policy") || strings.Contains(strings.ToLower(got.HTML), "<script") {
					t.Fatalf("export-packet (%s/html): CSP/script invariant failed", kind)
				}
				wantDigest := planning.ComputePacketPayloadDigest([]byte(got.HTML))
				if got.PacketDigest != wantDigest {
					t.Fatalf("export-packet (%s/html): packetDigest=%s, want sha256(html)=%s", kind, got.PacketDigest, wantDigest)
				}
				// Verify exact HTML/digest parity with top-level `planfi --json packet <kind> --format html`.
				cliArgs := []string{"packet", string(kind), "--as-of", "2026-06-15", "--format", "html"}
				if kind == planning.PacketKindCPA {
					cliArgs = append(cliArgs, "--tax-year", "2026")
				}
				if kind != planning.PacketKindSpouse {
					cliBytes := mustCommand(t, cfg, db, "", cliArgs...)
					var cliRes planning.ExportPacketResult
					if err := json.Unmarshal(cliBytes, &cliRes); err != nil {
						t.Fatalf("unmarshal planfi packet (%s): %v", kind, err)
					}
					if cliRes.HTML != got.HTML || cliRes.PacketDigest != got.PacketDigest {
						t.Fatalf("export-packet vs planfi packet HTML mismatch for %s", kind)
					}
				}
			case planning.PacketFormatSVG:
				if !strings.Contains(got.SVG, "<svg") {
					t.Fatalf("export-packet (%s/svg): missing <svg payload", kind)
				}
				wantDigest := planning.ComputePacketPayloadDigest([]byte(got.SVG))
				if got.PacketDigest != wantDigest {
					t.Fatalf("export-packet (%s/svg): packetDigest=%s, want sha256(svg)=%s", kind, got.PacketDigest, wantDigest)
				}
			case planning.PacketFormatJSON:
				if got.HTML != "" || got.SVG != "" {
					t.Fatalf("export-packet (%s/json): unexpected html/svg fields populated", kind)
				}
			}

			if kind == planning.PacketKindCPA {
				resText := string(resBytes)
				for _, canary := range []string{"CANARY_MED_POA", "CANARY_LOCAL_URI", "CANARY_CARD_SWIPE", "CANARY_POL_44210", "CANARY_ADVISOR_PRIVATE_NOTE", "CANARY_CUSTODY", "CANARY_BILL_NOTE"} {
					if strings.Contains(resText, canary) {
						t.Fatalf("cpa export-packet (%s) leaked canary %q", wantFmt, canary)
					}
				}
			}
		}
	}

	// Verify export-packet across all 6 ViewScope values against Draft 2020-12 schema.
	for _, scope := range planning.AllViewScopes() {
		reqBytes, _ := json.Marshal(map[string]any{
			"kind":      "ownership",
			"asOf":      "2026-06-15",
			"format":    "json",
			"viewScope": string(scope),
		})
		if err := packetReqSchema.Validate(decodeJSON(reqBytes)); err != nil {
			t.Fatalf("export-packet request schema rejected scope %q: %v", scope, err)
		}
		resBytes := mustCommand(t, cfg, db, string(reqBytes), "ops", "export-packet")
		if err := packetResSchema.Validate(decodeJSON(resBytes)); err != nil {
			t.Fatalf("export-packet result schema rejected scope %q: %v", scope, err)
		}
	}

	// 5. Validate audit-log backward-compatible omitted viewScope AND explicit viewScope across all 6 scopes.
	for _, scope := range append([]planning.ViewScope{""}, planning.AllViewScopes()...) {
		req := map[string]any{"limit": 50}
		if scope != "" {
			req["viewScope"] = string(scope)
		}
		reqBytes, _ := json.Marshal(req)
		if err := auditReqSchema.Validate(decodeJSON(reqBytes)); err != nil {
			t.Fatalf("audit-log request schema rejected scope %q: %v", scope, err)
		}
		resBytes := mustCommand(t, cfg, db, string(reqBytes), "ops", "audit-log")
		if err := auditResSchema.Validate(decodeJSON(resBytes)); err != nil {
			t.Fatalf("audit-log result schema rejected live response for scope %q: %v", scope, err)
		}
		if scope == planning.ViewScopeCPA {
			resText := string(resBytes)
			if strings.Contains(resText, "med-poa-canary") || strings.Contains(resText, "doc-med-poa") {
				t.Fatalf("cpa audit-log leaked medical POA entry: %s", resText)
			}
		}
	}

	// 6. Negative schema & live CLI rejection checks with RFC 6901 pointers.
	type badCase struct {
		name        string
		op          string
		schema      *jsonschema.Resolved
		body        map[string]any
		wantPointer string
		schemaMust  bool // true when Draft 2020-12 schema itself must also reject
	}
	badCases := []badCase{
		{"household-graph invalid viewScope", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "viewScope": "admin"}, "/viewScope", true},
		{"household-graph output-only custom viewScope", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "viewScope": "custom"}, "/viewScope", true},
		{"household-graph blank viewScope", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "viewScope": ""}, "/viewScope", true},
		{"household-graph uppercase viewScope", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "viewScope": "FULL"}, "/viewScope", true},
		{"household-graph null viewScope", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "viewScope": nil}, "/viewScope", true},
		{"household-graph invalid asOf", "household-graph", graphReqSchema, map[string]any{"asOf": "not-a-date"}, "/asOf", true},
		{"household-graph unknown property", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "extra": true}, "", true},
		{"household-graph simultaneous viewScope+visibilityPolicy", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "viewScope": "cpa", "visibilityPolicy": map[string]any{"schemaVersion": 1, "baseScope": "cpa"}}, "/visibilityPolicy", true},
		{"household-graph policy wrong schemaVersion", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "visibilityPolicy": map[string]any{"schemaVersion": 2}}, "/visibilityPolicy/schemaVersion", true},
		{"household-graph policy custom baseScope", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "visibilityPolicy": map[string]any{"schemaVersion": 1, "baseScope": "custom"}}, "/visibilityPolicy/baseScope", true},
		{"household-graph policy unknown property", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "visibilityPolicy": map[string]any{"schemaVersion": 1, "bogus": true}}, "", true},
		{"household-graph policy unknown domain", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "visibilityPolicy": map[string]any{"schemaVersion": 1, "allowDomains": []any{"nope"}}}, "/visibilityPolicy/allowDomains/0", true},
		{"household-graph policy unknown fieldGroup", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "visibilityPolicy": map[string]any{"schemaVersion": 1, "denyFieldGroups": []any{"nope"}}}, "/visibilityPolicy/denyFieldGroups/0", true},
		{"household-graph policy duplicate allowDomains", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "visibilityPolicy": map[string]any{"schemaVersion": 1, "allowDomains": []any{"document-ref", "document-ref"}}}, "/visibilityPolicy/allowDomains/1", true},
		{"household-graph policy invalid assetRef", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "visibilityPolicy": map[string]any{"schemaVersion": 1, "allowAssetRefs": []any{"bogus:123"}}}, "/visibilityPolicy/allowAssetRefs/0", true},
		{"household-graph policy empty taxYears", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "visibilityPolicy": map[string]any{"schemaVersion": 1, "taxYears": []any{}}}, "/visibilityPolicy/taxYears", true},
		{"household-graph policy taxYear out of range", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "visibilityPolicy": map[string]any{"schemaVersion": 1, "taxYears": []any{1899}}}, "/visibilityPolicy/taxYears/0", true},
		{"household-graph policy empty effectiveRange", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "visibilityPolicy": map[string]any{"schemaVersion": 1, "effectiveRange": map[string]any{}}}, "/visibilityPolicy/effectiveRange", true},
		{"household-graph policy bad effectiveRange bound", "household-graph", graphReqSchema, map[string]any{"asOf": "2026-06-15", "visibilityPolicy": map[string]any{"schemaVersion": 1, "effectiveRange": map[string]any{"from": "not-a-date"}}}, "/visibilityPolicy/effectiveRange/from", true},

		{"export-packet invalid viewScope", "export-packet", packetReqSchema, map[string]any{"kind": "spouse", "asOf": "2026-06-15", "viewScope": "root"}, "/viewScope", true},
		{"export-packet output-only custom viewScope", "export-packet", packetReqSchema, map[string]any{"kind": "spouse", "asOf": "2026-06-15", "viewScope": "custom"}, "/viewScope", true},
		{"export-packet simultaneous viewScope+visibilityPolicy", "export-packet", packetReqSchema, map[string]any{"kind": "spouse", "asOf": "2026-06-15", "viewScope": "spouse", "visibilityPolicy": map[string]any{"schemaVersion": 1, "baseScope": "spouse"}}, "/visibilityPolicy", true},
		{"export-packet policy unknown field", "export-packet", packetReqSchema, map[string]any{"kind": "cpa", "asOf": "2026-06-15", "taxYear": 2026, "visibilityPolicy": map[string]any{"schemaVersion": 1, "unknownField": true}}, "", true},
		{"export-packet invalid format", "export-packet", packetReqSchema, map[string]any{"kind": "spouse", "asOf": "2026-06-15", "format": "pdf"}, "/format", true},
		{"export-packet svg on spouse", "export-packet", packetReqSchema, map[string]any{"kind": "spouse", "asOf": "2026-06-15", "format": "svg"}, "/format", true},
		{"export-packet svg on continuity", "export-packet", packetReqSchema, map[string]any{"kind": "continuity", "asOf": "2026-06-15", "format": "svg"}, "/format", true},
		{"export-packet svg on cpa", "export-packet", packetReqSchema, map[string]any{"kind": "cpa", "asOf": "2026-06-15", "format": "svg"}, "/format", true},
		{"export-packet taxYear on spouse", "export-packet", packetReqSchema, map[string]any{"kind": "spouse", "asOf": "2026-06-15", "taxYear": 2026}, "/taxYear", true},
		{"export-packet taxYear on continuity", "export-packet", packetReqSchema, map[string]any{"kind": "continuity", "asOf": "2026-06-15", "taxYear": 2026}, "/taxYear", true},
		{"export-packet taxYear on ownership", "export-packet", packetReqSchema, map[string]any{"kind": "ownership", "asOf": "2026-06-15", "taxYear": 2026}, "/taxYear", true},
		{"export-packet taxYear on estate", "export-packet", packetReqSchema, map[string]any{"kind": "estate", "asOf": "2026-06-15", "taxYear": 2026}, "/taxYear", true},
		{"export-packet taxYear out of range", "export-packet", packetReqSchema, map[string]any{"kind": "cpa", "asOf": "2026-06-15", "taxYear": 1899}, "/taxYear", true},
		{"export-packet taxYear after asOf year", "export-packet", packetReqSchema, map[string]any{"kind": "cpa", "asOf": "2026-06-15", "taxYear": 2027}, "/taxYear", false},
		{"export-packet scenario on cpa", "export-packet", packetReqSchema, map[string]any{"kind": "cpa", "asOf": "2026-06-15", "scenario": "base"}, "/scenario", true},
		{"export-packet fromDate on ownership", "export-packet", packetReqSchema, map[string]any{"kind": "ownership", "asOf": "2026-06-15", "fromDate": "2026-01-01"}, "/fromDate", true},
		{"export-packet unknown property", "export-packet", packetReqSchema, map[string]any{"kind": "spouse", "asOf": "2026-06-15", "extra": 1}, "", true},

		{"audit-log invalid viewScope", "audit-log", auditReqSchema, map[string]any{"viewScope": "superuser"}, "/viewScope", true},
		{"audit-log output-only custom viewScope", "audit-log", auditReqSchema, map[string]any{"viewScope": "custom"}, "/viewScope", true},
		{"audit-log blank viewScope", "audit-log", auditReqSchema, map[string]any{"viewScope": ""}, "/viewScope", true},
		{"audit-log null viewScope", "audit-log", auditReqSchema, map[string]any{"viewScope": nil}, "/viewScope", true},
		{"audit-log simultaneous viewScope+visibilityPolicy", "audit-log", auditReqSchema, map[string]any{"viewScope": "cpa", "visibilityPolicy": map[string]any{"schemaVersion": 1, "baseScope": "cpa"}}, "/visibilityPolicy", true},
		{"audit-log policy unknown field", "audit-log", auditReqSchema, map[string]any{"visibilityPolicy": map[string]any{"schemaVersion": 1, "unknownField": true}}, "", true},
		{"audit-log policy unknown decisionCategory", "audit-log", auditReqSchema, map[string]any{"visibilityPolicy": map[string]any{"schemaVersion": 1, "allowDecisionCategories": []any{"bogus"}}}, "/visibilityPolicy/allowDecisionCategories/0", true},
		{"audit-log policy unknown otherAssetKind", "audit-log", auditReqSchema, map[string]any{"visibilityPolicy": map[string]any{"schemaVersion": 1, "allowOtherAssetKinds": []any{"bogus"}}}, "/visibilityPolicy/allowOtherAssetKinds/0", true},
	}
	for _, tc := range badCases {
		raw, err := json.Marshal(tc.body)
		if err != nil {
			t.Fatal(err)
		}
		if tc.schemaMust {
			if err := tc.schema.Validate(decodeJSON(raw)); err == nil {
				t.Errorf("%s: Draft 2020-12 schema unexpectedly accepted %s", tc.name, string(raw))
			}
		}
		rep, err := command(t, cfg, db, string(raw), "ops", tc.op)
		if err == nil || rep.Error == nil || rep.Error.Code != "invalid_input" {
			t.Errorf("%s: live CLI expected invalid_input, got rep=%+v err=%v", tc.name, rep, err)
			continue
		}
		if tc.wantPointer != "" && rep.Error.Pointer != tc.wantPointer {
			t.Errorf("%s: live CLI pointer = %q, want %q (message=%q)", tc.name, rep.Error.Pointer, tc.wantPointer, rep.Error.Message)
		}
	}

	// 7. Go API vs CLI JSON exact parity for household-graph, export-packet, and scoped audit-log.
	ctx := context.Background()
	hRO, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer hRO.Close()

	goGraph, err := hRO.HouseholdGraph(ctx, planning.HouseholdGraphRequest{AsOf: "2026-06-15", ViewScope: planning.ViewScopeEstateAttorney})
	if err != nil {
		t.Fatal(err)
	}
	cliGraphRaw := mustCommand(t, cfg, db, `{"asOf":"2026-06-15","viewScope":"estate_attorney"}`, "ops", "household-graph")
	var cliGraph planning.HouseholdGraphResult
	if err := json.Unmarshal(cliGraphRaw, &cliGraph); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(goGraph, cliGraph) {
		t.Fatalf("Go vs CLI household-graph mismatch")
	}

	goPacket, err := hRO.ExportPacket(ctx, planning.ExportPacketRequest{Kind: planning.PacketKindCPA, AsOf: "2026-06-15", TaxYear: 2026})
	if err != nil {
		t.Fatal(err)
	}
	cliPacketRaw := mustCommand(t, cfg, db, `{"kind":"cpa","asOf":"2026-06-15","taxYear":2026}`, "ops", "export-packet")
	var cliPacket planning.ExportPacketResult
	if err := json.Unmarshal(cliPacketRaw, &cliPacket); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(goPacket, cliPacket) {
		t.Fatalf("Go vs CLI export-packet mismatch")
	}

	goAudit, err := hRO.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeCPA, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	cliAuditRaw := mustCommand(t, cfg, db, `{"viewScope":"cpa","limit":50}`, "ops", "audit-log")
	var cliAudit planning.AuditLogResult
	if err := json.Unmarshal(cliAuditRaw, &cliAudit); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(goAudit, cliAudit) {
		t.Fatalf("Go vs CLI scoped audit-log mismatch")
	}
}

func TestPacketsMCPReadOnlyControlsAndAuditLogParity(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "packets-mcp.sqlite")
	seedPacketsTestHousehold(t, db)

	beforeBytes, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	hBefore, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	beforeState, err := hBefore.StateSummary(ctx)
	_ = hBefore.Close()
	if err != nil {
		t.Fatal(err)
	}

	// Capture CLI reference outputs for audit-log parity check.
	cliAuditCPARaw := mustCommand(t, cli.Config{}, db, `{"viewScope":"cpa","limit":50}`, "ops", "audit-log")
	cliAuditPage1Raw := mustCommand(t, cli.Config{}, db, `{"viewScope":"full","limit":1}`, "ops", "audit-log")
	var page1 planning.AuditLogResult
	if err := json.Unmarshal(cliAuditPage1Raw, &page1); err != nil {
		t.Fatal(err)
	}
	if page1.NextCursor == "" {
		t.Fatalf("expected non-empty nextCursor for limit=1 full audit-log")
	}
	crossScopeCursorReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "planfi_run_op",
			"arguments": map[string]any{
				"operation": "audit-log",
				"request": map[string]any{
					"viewScope": "cpa",
					"limit":     1,
					"after":     page1.NextCursor,
				},
			},
		},
	})

	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"packets"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_schema","arguments":{"operation":"export-packet","includeExample":true}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15","viewScope":"cpa"}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"export-packet","request":{"kind":"spouse","asOf":"2026-06-15","format":"html"}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"export-packet","request":{"kind":"ownership","asOf":"2026-06-15","format":"svg"}}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"audit-log","request":{"limit":50}}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"audit-log","request":{"viewScope":"cpa","limit":50}}}}`,
		string(crossScopeCursorReq),
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-household-entity","request":{"viewScope":"full","effectiveAt":"2026-06-15","payload":{"id":"blocked","kind":"person","displayName":"Blocked"}}}}}`,
	}

	var stdout bytes.Buffer
	if err := (cli.Config{}).Run(ctx, []string{"--db", db, "mcp"}, strings.NewReader(strings.Join(requests, "\n")+"\n"), &stdout); err != nil {
		t.Fatalf("mcp session failed: %v", err)
	}

	type rpcResp struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	resps := map[int]rpcResp{}
	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r rpcResp
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("decode rpc response %q: %v", line, err)
		}
		if r.Error != nil {
			t.Fatalf("unexpected protocol error on id=%d: %+v", r.ID, r.Error)
		}
		resps[r.ID] = r
	}
	if len(resps) != 11 {
		t.Fatalf("got %d MCP responses, want 11", len(resps))
	}

	// 1. Initialize instructions must document the ViewScope redaction-vs-authorization boundary.
	var initRes struct {
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(resps[1].Result, &initRes); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"viewScope", "household-graph", "export-packet", "audit-log", "redaction", "authentication", "write authorization"} {
		if !strings.Contains(strings.ToLower(initRes.Instructions), strings.ToLower(want)) {
			t.Errorf("MCP initialize instructions missing %q: %q", want, initRes.Instructions)
		}
	}

	// 2. Preserve the exact 7 curated MCP tools and ReadOnlyHint=true in default mode.
	var toolsRes struct {
		Tools []struct {
			Name        string `json:"name"`
			Annotations struct {
				ReadOnlyHint    bool `json:"readOnlyHint"`
				DestructiveHint bool `json:"destructiveHint"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(resps[2].Result, &toolsRes); err != nil {
		t.Fatal(err)
	}
	gotTools := make([]string, len(toolsRes.Tools))
	for i, tool := range toolsRes.Tools {
		gotTools[i] = tool.Name
		if !tool.Annotations.ReadOnlyHint || tool.Annotations.DestructiveHint {
			t.Errorf("MCP tool %q in read-only mode has annotations %+v, want readOnlyHint=true destructiveHint=false", tool.Name, tool.Annotations)
		}
	}
	slices.Sort(gotTools)
	wantTools := []string{
		"planfi_guide",
		"planfi_household_review",
		"planfi_opportunity_brief",
		"planfi_ops_catalog",
		"planfi_ops_sample",
		"planfi_ops_schema",
		"planfi_run_op",
	}
	if !slices.Equal(gotTools, wantTools) {
		t.Fatalf("MCP tools = %v, want exact 7 curated tools %v", gotTools, wantTools)
	}

	extractToolJSON := func(id int) (json.RawMessage, bool) {
		t.Helper()
		var callRes struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal(resps[id].Result, &callRes); err != nil {
			t.Fatalf("decode tool call id=%d: %v", id, err)
		}
		if len(callRes.Content) == 0 {
			t.Fatalf("tool call id=%d returned empty content", id)
		}
		return json.RawMessage(callRes.Content[0].Text), callRes.IsError
	}

	// 3. Catalog returns packets/export-packet and packets/household-graph as read + permitted=true.
	catRaw, isErr := extractToolJSON(3)
	if isErr {
		t.Fatalf("planfi_ops_catalog(packets) failed: %s", catRaw)
	}
	var cat struct {
		Count      int `json:"count"`
		Operations []struct {
			Name            string `json:"name"`
			Domain          string `json:"domain"`
			HouseholdAccess string `json:"householdAccess"`
			Permitted       bool   `json:"permitted"`
		} `json:"operations"`
	}
	if err := json.Unmarshal(catRaw, &cat); err != nil {
		t.Fatal(err)
	}
	if cat.Count != 2 || len(cat.Operations) != 2 {
		t.Fatalf("MCP packets catalog = %+v, want 2 ops", cat)
	}
	for _, op := range cat.Operations {
		if op.Domain != "packets" || op.HouseholdAccess != "read" || !op.Permitted {
			t.Fatalf("unexpected MCP packets catalog entry: %+v", op)
		}
	}

	// 4. Schema returns permitted=true for export-packet with example.
	schemaRaw, isErr := extractToolJSON(4)
	if isErr {
		t.Fatalf("planfi_ops_schema(export-packet) failed: %s", schemaRaw)
	}
	if !strings.Contains(string(schemaRaw), `"permitted":true`) || !strings.Contains(string(schemaRaw), `"ViewScope"`) {
		t.Fatalf("unexpected MCP export-packet schema payload: %s", schemaRaw)
	}

	// 5-7. household-graph, export-packet (html), and export-packet (svg) succeed read-only.
	for _, id := range []int{5, 6, 7, 8} {
		raw, isErr := extractToolJSON(id)
		if isErr {
			t.Fatalf("MCP read-only call id=%d unexpectedly failed: %s", id, raw)
		}
	}
	spouseHTMLRaw, _ := extractToolJSON(6)
	var spouseWrap struct {
		Operation string                      `json:"operation"`
		Result    planning.ExportPacketResult `json:"result"`
	}
	if err := json.Unmarshal(spouseHTMLRaw, &spouseWrap); err != nil {
		t.Fatalf("unmarshal MCP spouse html result: %v", err)
	}
	if spouseWrap.Result.Format != planning.PacketFormatHTML || !strings.Contains(spouseWrap.Result.HTML, "Content-Security-Policy") {
		t.Fatalf("MCP export-packet spouse html missing CSP header")
	}
	if spouseWrap.Result.PacketDigest != planning.ComputePacketPayloadDigest([]byte(spouseWrap.Result.HTML)) {
		t.Fatalf("MCP export-packet spouse html digest mismatch")
	}

	ownSVGRaw, _ := extractToolJSON(7)
	var ownWrap struct {
		Operation string                      `json:"operation"`
		Result    planning.ExportPacketResult `json:"result"`
	}
	if err := json.Unmarshal(ownSVGRaw, &ownWrap); err != nil {
		t.Fatalf("unmarshal MCP ownership svg result: %v", err)
	}
	if ownWrap.Result.Format != planning.PacketFormatSVG || !strings.Contains(ownWrap.Result.SVG, "<svg") {
		t.Fatalf("MCP export-packet ownership svg missing <svg")
	}
	if ownWrap.Result.PacketDigest != planning.ComputePacketPayloadDigest([]byte(ownWrap.Result.SVG)) {
		t.Fatalf("MCP export-packet ownership svg digest mismatch")
	}

	// 9. Scoped audit-log over MCP matches CLI JSON output identically.
	mcpAuditRaw, isErr := extractToolJSON(9)
	if isErr {
		t.Fatalf("MCP scoped audit-log failed: %s", mcpAuditRaw)
	}
	var mcpAuditWrap struct {
		Operation string                  `json:"operation"`
		Result    planning.AuditLogResult `json:"result"`
	}
	if err := json.Unmarshal(mcpAuditRaw, &mcpAuditWrap); err != nil {
		t.Fatal(err)
	}
	var cliAudit planning.AuditLogResult
	if err := json.Unmarshal(cliAuditCPARaw, &cliAudit); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(mcpAuditWrap.Result, cliAudit) {
		t.Fatalf("MCP vs CLI scoped audit-log mismatch:\nmcp=%+v\ncli=%+v", mcpAuditWrap.Result, cliAudit)
	}

	// 10. Cross-scope cursor replay fails closed with invalid_input.
	cursorErrRaw, isErr := extractToolJSON(10)
	if !isErr || !strings.Contains(string(cursorErrRaw), `"code":"invalid_input"`) {
		t.Fatalf("cross-scope audit-log cursor replay expected invalid_input, got isErr=%v body=%s", isErr, cursorErrRaw)
	}

	// 11. Write op with viewScope injected still fails closed with write_not_permitted.
	writeErrRaw, isErr := extractToolJSON(11)
	if !isErr || !strings.Contains(string(writeErrRaw), `"code":"write_not_permitted"`) {
		t.Fatalf("write op under read-only MCP expected write_not_permitted, got isErr=%v body=%s", isErr, writeErrRaw)
	}

	// Verify zero SQLite mutation across the entire read-only MCP session.
	afterBytes, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Fatal("SQLite bytes changed during read-only MCP session")
	}
	hAfter, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	afterState, err := hAfter.StateSummary(ctx)
	_ = hAfter.Close()
	if err != nil {
		t.Fatal(err)
	}
	if afterState.Digest != beforeState.Digest {
		t.Fatalf("HouseholdState.Digest changed from %s to %s during read-only MCP session", beforeState.Digest, afterState.Digest)
	}
}

func TestPacketsCompactSchemaResolution(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "packets-compact.sqlite")
	seedPacketsTestHousehold(t, db)

	resolveCompact := func(name string) (*jsonschema.Resolved, *jsonschema.Resolved) {
		t.Helper()
		var compact struct {
			RequestSchema jsonschema.Schema `json:"requestSchema"`
			ResultSchema  jsonschema.Schema `json:"resultSchema"`
		}
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "-compact", name), &compact); err != nil {
			t.Fatalf("ops schema -compact %s: %v", name, err)
		}
		opts := &jsonschema.ResolveOptions{Loader: func(u *url.URL) (*jsonschema.Schema, error) {
			if u.String() == "urn:planfi:schema:"+name+":result" {
				var res jsonschema.Schema
				if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "-result", name), &res); err != nil {
					return nil, err
				}
				return &res, nil
			}
			return nil, fmt.Errorf("unexpected schema reference %s", u)
		}}
		req, err := compact.RequestSchema.Resolve(opts)
		if err != nil {
			t.Fatalf("resolve compact request %s: %v", name, err)
		}
		res, err := compact.ResultSchema.Resolve(opts)
		if err != nil {
			t.Fatalf("resolve compact result %s: %v", name, err)
		}
		return req, res
	}

	decode := func(raw []byte) any {
		t.Helper()
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	graphReq, graphRes := resolveCompact("household-graph")
	reqBody := `{"asOf":"2026-06-15","viewScope":"cpa"}`
	if err := graphReq.Validate(decode([]byte(reqBody))); err != nil {
		t.Fatalf("compact household-graph request validation failed: %v", err)
	}
	graphOut := mustCommand(t, cfg, db, reqBody, "ops", "household-graph")
	if err := graphRes.Validate(decode(graphOut)); err != nil {
		t.Fatalf("compact household-graph result validation failed: %v", err)
	}

	pktReq, pktRes := resolveCompact("export-packet")
	for _, kind := range planning.AllPacketKinds() {
		reqObj := map[string]any{"kind": string(kind), "asOf": "2026-06-15"}
		if kind == planning.PacketKindCPA {
			reqObj["taxYear"] = 2026
		}
		rawReq, err := json.Marshal(reqObj)
		if err != nil {
			t.Fatal(err)
		}
		if err := pktReq.Validate(decode(rawReq)); err != nil {
			t.Fatalf("compact export-packet (%s) request validation failed: %v", kind, err)
		}
		out := mustCommand(t, cfg, db, string(rawReq), "ops", "export-packet")
		if err := pktRes.Validate(decode(out)); err != nil {
			t.Fatalf("compact export-packet (%s) result validation failed: %v", kind, err)
		}
	}
}

func TestExportCPAPacketTaxYearPositionJSONAndHTML(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "cpa-tax-year.sqlite")
	ctx := t.Context()

	var contract struct {
		ResultSchema json.RawMessage `json:"resultSchema"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "export-packet"), &contract); err != nil {
		t.Fatalf("ops schema export-packet: %v", err)
	}
	var resS jsonschema.Schema
	if err := json.Unmarshal(contract.ResultSchema, &resS); err != nil {
		t.Fatalf("unmarshal resultSchema: %v", err)
	}
	resSchema, err := resS.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve resultSchema: %v", err)
	}

	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	val := planning.USDFromCents(200_000_00)
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.OtherAsset{
			ID:           "cedar-lp",
			Name:         "Cedar <script>alert(1)</script> LP",
			Kind:         planning.OtherAssetPrivateBusiness,
			ValuationUSD: &val,
			ValuedAsOf:   "2026-01-01",
		},
	}); err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt: "2026-04-15",
		Payload: planning.PrivateBusinessK1{
			ID:           "k1-cedar-2026",
			AssetID:      "cedar-lp",
			TaxYear:      2026,
			EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
			Status:       planning.PrivateBusinessK1StatusFinal,
			ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			Items: planning.PrivateBusinessK1Items{
				OrdinaryBusinessIncome: planning.USDFromCents(48_250_50),
				Distributions:          planning.USDFromCents(15_000_00),
			},
		},
	}); err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	if _, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2026-01-15",
		Payload: planning.TaxYearPosition{
			TaxYear:      2026,
			FilingStatus: planning.TaxYearFilingStatusSingle,
			PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
				ReturnFiled: true,
				AGI:         planning.USDFromCents(120_000_00),
				TotalTax:    planning.USDFromCents(20_000_00),
			},
			EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
				{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-14", Amount: planning.USDFromCents(5_000_00)},
			},
		},
	}); err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	_ = h.Close()

	// JSON export validates against Draft 2020-12 schema and embeds taxYearPosition.
	jsonRaw := mustCommand(t, cfg, db, `{"kind":"cpa","asOf":"2026-06-20","taxYear":2026,"format":"json"}`, "ops", "export-packet")
	var jsonAny any
	if err := json.Unmarshal(jsonRaw, &jsonAny); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(jsonAny); err != nil {
		t.Fatalf("export-packet(cpa, json) with taxYearPosition failed schema: %v\n%s", err, jsonRaw)
	}
	var res planning.ExportPacketResult
	if err := json.Unmarshal(jsonRaw, &res); err != nil {
		t.Fatal(err)
	}
	if res.CPA == nil || res.CPA.TaxYearPosition == nil || res.CPA.TaxYearPosition.Payments.FederalEstimatedTotal.Cents() != 5_000_00 {
		t.Fatalf("unexpected CPA TaxYearPosition in export-packet JSON: %+v", res.CPA)
	}

	// HTML export renders escaped tax-year position section with strict CSP and zero <script>.
	htmlRaw := mustCommand(t, cfg, db, `{"kind":"cpa","asOf":"2026-06-20","taxYear":2026,"format":"html"}`, "ops", "export-packet")
	var htmlRes planning.ExportPacketResult
	if err := json.Unmarshal(htmlRaw, &htmlRes); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(htmlRes.HTML, `id="tax-year-position"`) ||
		!strings.Contains(htmlRes.HTML, `$5,000.00`) ||
		!strings.Contains(htmlRes.HTML, `Cedar &lt;script&gt;alert(1)&lt;/script&gt; LP`) {
		t.Fatalf("CPA HTML missing expected tax-year position content")
	}
	if strings.Contains(strings.ToLower(htmlRes.HTML), "<script") {
		t.Fatalf("CPA HTML contained unescaped <script> tag")
	}
}

func TestPacketsOpsHouseholdGraphVisibilityPolicy(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "packets-vis-policy.sqlite")
	cfg := cli.Config{}
	seedPacketsTestHousehold(t, db)

	// Add a non-round dollar account to verify exact Go API == CLI JSON parity.
	hRW, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hRW.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-trust-scoped",
			Name:        "Trust Scoped Brokerage",
			Kind:        "brokerage",
			Institution: "Vanguard",
			Owners:      []string{"alex"},
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(25_000_037)),
		},
	}); err != nil {
		_ = hRW.Close()
		t.Fatal(err)
	}
	if err := hRW.Close(); err != nil {
		t.Fatal(err)
	}

	policy := &planning.VisibilityPolicy{
		SchemaVersion: planning.VisibilityPolicySchemaVersion,
		BaseScope:     planning.ViewScopeFull,
		AllowAssetRefs: []planning.AssetRef{
			"entity:alex",
			"entity:rivera-trust",
			"account:acct-trust-scoped",
		},
		DenyDomains: []string{"insurance-policy"},
		EffectiveRange: &planning.VisibilityEffectiveRange{
			From:  "2026-01-01",
			Until: "2026-12-31",
		},
	}

	hRO, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hRO.Close() }()

	req := planning.HouseholdGraphRequest{
		AsOf:             "2026-06-15",
		VisibilityPolicy: policy,
	}
	goGraph, err := hRO.HouseholdGraph(ctx, req)
	if err != nil {
		t.Fatalf("Go HouseholdGraph(visibilityPolicy): %v", err)
	}

	reqRaw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	cliRaw := mustCommand(t, cfg, db, string(reqRaw), "ops", "household-graph")
	var cliGraph planning.HouseholdGraphResult
	if err := json.Unmarshal(cliRaw, &cliGraph); err != nil {
		t.Fatalf("unmarshal CLI household-graph: %v", err)
	}
	if !reflect.DeepEqual(goGraph, cliGraph) {
		t.Fatalf("Go vs CLI household-graph visibilityPolicy mismatch")
	}
	if cliGraph.ScopeMeta.ViewScope != planning.ViewScopeCustom {
		t.Fatalf("scopeMeta.viewScope = %q, want custom", cliGraph.ScopeMeta.ViewScope)
	}
	if len(cliGraph.ScopeMeta.PolicyDigest) != 64 {
		t.Fatalf("scopeMeta.policyDigest len = %d, want 64", len(cliGraph.ScopeMeta.PolicyDigest))
	}
	if !slices.Contains(cliGraph.ScopeMeta.PolicyOmittedDomains, "asset-ref-subset") ||
		!slices.Contains(cliGraph.ScopeMeta.PolicyOmittedDomains, "effective-date-window") {
		t.Fatalf("unexpected policyOmittedDomains: %v", cliGraph.ScopeMeta.PolicyOmittedDomains)
	}
	if err := cliGraph.Validate(); err != nil {
		t.Fatalf("cliGraph.Validate(): %v", err)
	}

	var sawScopedAcct bool
	for _, n := range cliGraph.Nodes {
		if n.ID == "account:acct-trust-scoped" {
			sawScopedAcct = true
			if n.Valuation == nil {
				t.Fatalf("expected valuation on account:acct-trust-scoped")
			}
			val, known := n.Valuation.Value()
			if !known || val.Cents() != 25_000_037 {
				t.Fatalf("account:acct-trust-scoped valuation = (%v, %v), want $250,000.37", val, known)
			}
		}
		if n.ID == "account:acct-taxable" || n.ID == "account:hsa-acct" || n.ID == "property:home" {
			t.Fatalf("excluded node %q leaked in CLI household-graph", n.ID)
		}
	}
	if !sawScopedAcct {
		t.Fatalf("expected account:acct-trust-scoped in CLI household-graph")
	}

	// Simultaneous viewScope + visibilityPolicy fails closed at /visibilityPolicy.
	rep, err := command(t, cfg, db, `{"asOf":"2026-06-15","viewScope":"cpa","visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa"}}`, "ops", "household-graph")
	if err == nil || rep.Error == nil || rep.Error.Code != "invalid_input" || rep.Error.Pointer != "/visibilityPolicy" {
		t.Fatalf("expected invalid_input at /visibilityPolicy, got rep=%+v err=%v", rep, err)
	}

	// asOf outside effectiveRange fails closed at /asOf.
	rep, err = command(t, cfg, db, `{"asOf":"2025-12-31","visibilityPolicy":{"schemaVersion":1,"baseScope":"full","effectiveRange":{"from":"2026-01-01","until":"2026-12-31"}}}`, "ops", "household-graph")
	if err == nil || rep.Error == nil || rep.Error.Code != "invalid_input" || rep.Error.Pointer != "/asOf" {
		t.Fatalf("expected invalid_input at /asOf, got rep=%+v err=%v", rep, err)
	}
}
