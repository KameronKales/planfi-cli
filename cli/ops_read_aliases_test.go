package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
)

type readOpAliasPair struct {
	domain    string
	canonical string
	alias     string
}

var canonicalReadOpAliases = []readOpAliasPair{
	{domain: "budget", canonical: "list-budget-records", alias: "budget-records"},
	{domain: "bank", canonical: "list-merchant-rules", alias: "merchant-rules"},
	{domain: "bank", canonical: "list-bank-reconciliations", alias: "bank-reconciliations"},
	{domain: "bank", canonical: "list-bank-transfers", alias: "bank-transfers"},
	{domain: "brokerage", canonical: "list-investment-valuations", alias: "investment-valuations"},
	{domain: "loans", canonical: "get-loan-register", alias: "loan-register"},
	{domain: "loans", canonical: "list-reimbursement-claims", alias: "reimbursement-claims"},
}

func TestDeprecatedReadOpAliasesSurfaceParity(t *testing.T) {
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "unopened.sqlite")

	// 1. Catalog parity: deprecatedFor set on aliases, omitted on all canonical ops.
	catalogRaw := mustCommand(t, cfg, db, "", "ops", "catalog")
	var rawEntries []map[string]any
	if err := json.Unmarshal(catalogRaw, &rawEntries); err != nil {
		t.Fatalf("unmarshal catalog: %v", err)
	}
	byName := make(map[string]map[string]any, len(rawEntries))
	for _, entry := range rawEntries {
		name, _ := entry["name"].(string)
		byName[name] = entry
	}
	expectedDeprecated := make(map[string]string, len(canonicalReadOpAliases))
	for _, pair := range canonicalReadOpAliases {
		expectedDeprecated[pair.alias] = pair.canonical
	}
	for _, entry := range rawEntries {
		name, _ := entry["name"].(string)
		wantCanonical, isAlias := expectedDeprecated[name]
		gotVal, hasKey := entry["deprecatedFor"]
		if !isAlias {
			if hasKey {
				t.Errorf("canonical catalog entry %q must omit deprecatedFor, got %v", name, gotVal)
			}
			continue
		}
		if !hasKey || gotVal != wantCanonical {
			t.Errorf("deprecated catalog entry %q deprecatedFor = %v (present=%v), want %q", name, gotVal, hasKey, wantCanonical)
		}
	}

	for _, pair := range canonicalReadOpAliases {
		canonicalEntry, ok := byName[pair.canonical]
		if !ok {
			t.Fatalf("canonical operation %q missing from ops catalog", pair.canonical)
		}
		aliasEntry, ok := byName[pair.alias]
		if !ok {
			t.Fatalf("legacy alias %q missing from ops catalog", pair.alias)
		}
		if canonicalEntry["domain"] != pair.domain || aliasEntry["domain"] != pair.domain {
			t.Errorf("pair %s/%s domains = (%v, %v), want %q", pair.canonical, pair.alias, canonicalEntry["domain"], aliasEntry["domain"], pair.domain)
		}
		if canonicalEntry["householdAccess"] != aliasEntry["householdAccess"] {
			t.Errorf("pair %s/%s householdAccess = (%v, %v)", pair.canonical, pair.alias, canonicalEntry["householdAccess"], aliasEntry["householdAccess"])
		}

		// 2. Schema parity (full, compact, -result URI) and sample parity.
		var canonicalSchema, aliasSchema map[string]any
		if err := json.Unmarshal(mustCommand(t, cfg, db, "", "ops", "schema", pair.canonical), &canonicalSchema); err != nil {
			t.Fatalf("schema %s: %v", pair.canonical, err)
		}
		if err := json.Unmarshal(mustCommand(t, cfg, db, "", "ops", "schema", pair.alias), &aliasSchema); err != nil {
			t.Fatalf("schema %s: %v", pair.alias, err)
		}
		if _, hasKey := canonicalSchema["deprecatedFor"]; hasKey {
			t.Errorf("ops schema %s must omit deprecatedFor", pair.canonical)
		}
		if aliasSchema["deprecatedFor"] != pair.canonical {
			t.Errorf("ops schema %s deprecatedFor = %v, want %q", pair.alias, aliasSchema["deprecatedFor"], pair.canonical)
		}
		if !reflect.DeepEqual(canonicalSchema["requestSchema"], aliasSchema["requestSchema"]) {
			t.Errorf("requestSchema mismatch between %s and %s", pair.canonical, pair.alias)
		}
		if !reflect.DeepEqual(canonicalSchema["resultSchema"], aliasSchema["resultSchema"]) {
			t.Errorf("resultSchema mismatch between %s and %s", pair.canonical, pair.alias)
		}

		for _, name := range []string{pair.canonical, pair.alias} {
			var resultDoc map[string]any
			if err := json.Unmarshal(mustCommand(t, cfg, db, "", "ops", "schema", "-result", name), &resultDoc); err != nil {
				t.Fatalf("schema -result %s: %v", name, err)
			}
			wantID := "urn:planfi:schema:" + name + ":result"
			if resultDoc["$id"] != wantID {
				t.Errorf("ops schema -result %s $id = %v, want %q", name, resultDoc["$id"], wantID)
			}
		}

		canonicalSample := mustCommand(t, cfg, db, "", "ops", "sample", pair.canonical)
		aliasSample := mustCommand(t, cfg, db, "", "ops", "sample", pair.alias)
		if !bytes.Equal(canonicalSample, aliasSample) {
			t.Errorf("ops sample mismatch for %s (%s) vs %s (%s)", pair.canonical, canonicalSample, pair.alias, aliasSample)
		}
	}

	// 3. TypeScript & Python bundled codegen coverage.
	var tsAll string
	if err := json.Unmarshal(mustCommand(t, cfg, db, "", "ops", "typescript", "-all"), &tsAll); err != nil {
		t.Fatalf("ops typescript -all: %v", err)
	}
	var pyAll string
	if err := json.Unmarshal(mustCommand(t, cfg, db, "", "ops", "python", "-all"), &pyAll); err != nil {
		t.Fatalf("ops python -all: %v", err)
	}
	for _, pair := range canonicalReadOpAliases {
		for _, name := range []string{pair.canonical, pair.alias} {
			if !strings.Contains(tsAll, `"`+name+`": { request: `) {
				t.Errorf("ops typescript -all missing OperationMap entry for %q", name)
			}
			if !strings.Contains(pyAll, `"`+name+`": OperationSpec[`) {
				t.Errorf("ops python -all missing OperationMap entry for %q", name)
			}
		}
	}

	// 4. formatOpsUsage() output via `ops help`.
	var helpOut bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"ops", "help"}, strings.NewReader(""), &helpOut); err != nil {
		t.Fatalf("ops help: %v", err)
	}
	helpLines := strings.Split(helpOut.String(), "\n")
	for _, pair := range canonicalReadOpAliases {
		var canonicalLine, aliasLine string
		for _, line := range helpLines {
			if strings.HasPrefix(line, "  "+pair.canonical+" ") {
				canonicalLine = line
			}
			if strings.HasPrefix(line, "  "+pair.alias+" ") {
				aliasLine = line
			}
		}
		if canonicalLine == "" {
			t.Errorf("ops help missing canonical operation %q", pair.canonical)
		} else if strings.Contains(canonicalLine, "(deprecated; use ") {
			t.Errorf("ops help marked canonical operation %q as deprecated: %q", pair.canonical, canonicalLine)
		}
		wantNotice := "(deprecated; use " + pair.canonical + ")"
		if aliasLine == "" {
			t.Errorf("ops help missing deprecated alias %q", pair.alias)
		} else if !strings.Contains(aliasLine, wantNotice) {
			t.Errorf("ops help line for %q = %q, want substring %q", pair.alias, aliasLine, wantNotice)
		}
	}

	// 5. TypeScript SDK OperationInfo includes optional deprecatedFor?: string.
	tsClientBytes, err := os.ReadFile(filepath.Join("..", "sdk", "typescript", "client.ts"))
	if err != nil {
		t.Fatalf("read sdk/typescript/client.ts: %v", err)
	}
	_, opInfoSection, ok := strings.Cut(string(tsClientBytes), "export interface OperationInfo {")
	if !ok {
		t.Fatal("sdk/typescript/client.ts missing OperationInfo interface")
	}
	opInfoBody, _, _ := strings.Cut(opInfoSection, "}")
	if !strings.Contains(opInfoBody, "deprecatedFor?: string;") {
		t.Errorf("OperationInfo in sdk/typescript/client.ts missing optional deprecatedFor?: string:\n%s", opInfoBody)
	}
}

func TestDeprecatedReadOpAliasesRuntimeParity(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	runRawEnvelope := func(db, input, op string) ([]byte, error) {
		var out bytes.Buffer
		err := cfg.Run(t.Context(), []string{"--json", "--db", db, "ops", op}, strings.NewReader(input), &out)
		return out.Bytes(), err
	}

	// --- Case A: Empty household (unknown cash, empty slices, missing named entities) ---
	emptyDB := filepath.Join(t.TempDir(), "empty.sqlite")
	emptyRequests := map[string]string{
		"list-budget-records":        `{}`,
		"list-merchant-rules":        `{}`,
		"list-bank-reconciliations":  `{"destination":"checking"}`,
		"list-bank-transfers":        `{}`,
		"list-investment-valuations": `{"account":"missing-account"}`,
		"get-loan-register":          `{"loanId":"missing-loan","date":"2026-01-31"}`,
		"list-reimbursement-claims":  `{"date":"2026-01-31"}`,
	}
	for _, pair := range canonicalReadOpAliases {
		req := emptyRequests[pair.canonical]
		cOut, cErr := runRawEnvelope(emptyDB, req, pair.canonical)
		aOut, aErr := runRawEnvelope(emptyDB, req, pair.alias)
		if (cErr == nil) != (aErr == nil) {
			t.Fatalf("empty household error mismatch for %s (%v) vs %s (%v)", pair.canonical, cErr, pair.alias, aErr)
		}
		if !bytes.Equal(cOut, aOut) {
			t.Fatalf("empty household byte mismatch for %s vs %s:\ncanonical: %s\nalias:     %s", pair.canonical, pair.alias, cOut, aOut)
		}
		if pair.canonical == "list-budget-records" {
			if cErr != nil {
				t.Fatalf("empty list-budget-records failed: %v (%s)", cErr, cOut)
			}
			var env struct {
				Result struct {
					OpeningCash struct {
						Status string `json:"status"`
					} `json:"openingCash"`
					Entries []any `json:"entries"`
				} `json:"result"`
			}
			if err := json.Unmarshal(cOut, &env); err != nil {
				t.Fatalf("decode empty list-budget-records: %v", err)
			}
			if env.Result.OpeningCash.Status != "unknown" || len(env.Result.Entries) != 0 {
				t.Fatalf("expected unknown openingCash and empty entries, got %s", cOut)
			}
		}
	}

	// --- Case B: Populated household ($0.00 known balances and $10.07 non-round amounts) ---
	popDB := filepath.Join(t.TempDir(), "populated.sqlite")
	mustExec := func(op string, body any) map[string]any {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal %s: %v", op, err)
		}
		resRaw := mustCommand(t, cfg, popDB, string(raw), "ops", op)
		var decoded map[string]any
		_ = json.Unmarshal(resRaw, &decoded)
		return decoded
	}

	// 1. Budget: $0.00 known opening cash + $10.07 non-round scheduled entry.
	mustExec("set-opening-cash", map[string]any{
		"date":   "2026-01-01",
		"amount": map[string]any{"currency": "USD", "amount": "0.00"},
	})
	mustExec("save-entry", map[string]any{
		"entry": map[string]any{
			"id":        "alias-bill",
			"name":      "Alias Utility",
			"kind":      "expense",
			"frequency": "monthly",
			"startDate": "2026-01-10",
			"amount":    map[string]any{"currency": "USD", "amount": "10.07"},
		},
	})

	// 2. Bank: merchant rule, CSV import with $10.07 purchase, $10.07 loan payment, $10.07 transfer, and $0.00 closing reconciliation.
	mustExec("save-merchant-rule", map[string]any{
		"id":            "rule-coffee",
		"payeeContains": "Roasters",
		"category":      "coffee",
	})
	csvBody := strings.Join([]string{
		"Date,Reference,Payee,Amount",
		"2026-01-05,FIT-EXP,Roasters Supply,-10.07",
		"2026-01-06,FIT-LOAN,Lender Payment,-10.07",
		"2026-01-07,FIT-XFER,Transfer to Savings,-10.07",
	}, "\n") + "\n"
	mustExec("import-bank-statement", map[string]any{
		"bankId":      "alias-bank",
		"accountId":   "checking-1",
		"destination": "checking",
		"csvMapping": map[string]any{
			"dateColumn":      "Date",
			"referenceColumn": "Reference",
			"payeeColumn":     "Payee",
			"amountColumn":    "Amount",
			"dateFormat":      "YYYY-MM-DD",
			"currency":        "USD",
		},
		"statement": csvBody,
		"transfers": map[string]any{
			"FIT-XFER": map[string]any{
				"id":           "xfer-savings",
				"counterparty": "savings",
			},
		},
	})
	// Opening $30.21 minus three $10.07 debits => $0.00 exact known closing balance.
	mustExec("finish-bank-reconciliation", map[string]any{
		"destination": "checking",
		"date":        "2026-01-31",
		"opening": map[string]any{
			"date":   "2026-01-01",
			"amount": map[string]any{"currency": "USD", "amount": "30.21"},
		},
		"bankClose": map[string]any{"currency": "USD", "amount": "0.00"},
	})

	// 3. Brokerage: two valuation revisions ($0.00 known balance, then $10.07 non-round balance).
	acctV1 := mustExec("save-investment-account", map[string]any{
		"account": map[string]any{
			"id":          "alias-acct",
			"name":        "Alias Brokerage",
			"institution": "Synthetic Broker",
			"kind":        "brokerage",
			"owners":      []string{"Alex"},
			"asOf":        "2026-01-01",
			"balance": map[string]any{
				"status": "known",
				"value":  map[string]any{"currency": "USD", "amount": "0.00"},
			},
		},
	})
	mustExec("save-investment-account", map[string]any{
		"revision": acctV1["revision"],
		"account": map[string]any{
			"id":          "alias-acct",
			"name":        "Alias Brokerage",
			"institution": "Synthetic Broker",
			"kind":        "brokerage",
			"owners":      []string{"Alex"},
			"asOf":        "2026-01-15",
			"balance": map[string]any{
				"status": "known",
				"value":  map[string]any{"currency": "USD", "amount": "10.07"},
			},
		},
	})

	// 4. Loans & reimbursements: loan with $10.07 principal payment + reimbursement claim for $10.07.
	mustExec("save-lender-loan", map[string]any{
		"id":        "alias-loan",
		"date":      "2026-01-01",
		"principal": map[string]any{"currency": "USD", "amount": "100.07"},
	})
	spending := mustExec("category-spending", map[string]any{"month": "2026-01"})
	postings, _ := spending["postings"].([]any)
	var loanRev, expRev string
	for _, rawP := range postings {
		p, _ := rawP.(map[string]any)
		if p["fitId"] == "FIT-LOAN" {
			loanRev, _ = p["revision"].(string)
		}
		if p["fitId"] == "FIT-EXP" {
			expRev, _ = p["revision"].(string)
		}
	}
	if loanRev == "" || expRev == "" {
		t.Fatalf("missing imported postings FIT-LOAN=%q FIT-EXP=%q", loanRev, expRev)
	}
	mustExec("record-loan-payment", map[string]any{
		"loanId":      "alias-loan",
		"destination": "checking",
		"fitId":       "FIT-LOAN",
		"revision":    loanRev,
		"principal":   map[string]any{"currency": "USD", "amount": "10.07"},
		"interest":    map[string]any{"currency": "USD", "amount": "0.00"},
	})
	mustExec("save-reimbursement-claim", map[string]any{
		"revision": 0,
		"claim": map[string]any{
			"id":    "claim-coffee",
			"payer": "Example Employer",
			"expense": map[string]any{
				"destination": "checking",
				"fitId":       "FIT-EXP",
			},
			"claimedAmount": map[string]any{"currency": "USD", "amount": "10.07"},
		},
	})

	populatedRequests := map[string]struct {
		body            string
		mustContainSubs []string
	}{
		"list-budget-records": {
			body:            `{}`,
			mustContainSubs: []string{`"status":"known"`, `"amount":"0.00"`, `"amount":"10.07"`},
		},
		"list-merchant-rules": {
			body:            `{}`,
			mustContainSubs: []string{`"rule-coffee"`, `"Roasters"`},
		},
		"list-bank-reconciliations": {
			body:            `{"destination":"checking"}`,
			mustContainSubs: []string{`"checking"`, `"amount":"0.00"`},
		},
		"list-bank-transfers": {
			body:            `{}`,
			mustContainSubs: []string{`"xfer-savings"`, `"amount":"-10.07"`},
		},
		"list-investment-valuations": {
			body:            `{"account":"alias-acct"}`,
			mustContainSubs: []string{`"amount":"0.00"`, `"amount":"10.07"`},
		},
		"get-loan-register": {
			body:            `{"loanId":"alias-loan","date":"2026-01-31"}`,
			mustContainSubs: []string{`"alias-loan"`, `"amount":"10.07"`, `"amount":"90.00"`},
		},
		"list-reimbursement-claims": {
			body:            `{"date":"2026-01-31"}`,
			mustContainSubs: []string{`"claim-coffee"`, `"amount":"10.07"`},
		},
	}

	for _, pair := range canonicalReadOpAliases {
		tc := populatedRequests[pair.canonical]
		cOut, cErr := runRawEnvelope(popDB, tc.body, pair.canonical)
		if cErr != nil {
			t.Fatalf("populated %s failed: %v (%s)", pair.canonical, cErr, cOut)
		}
		aOut, aErr := runRawEnvelope(popDB, tc.body, pair.alias)
		if aErr != nil {
			t.Fatalf("populated %s failed: %v (%s)", pair.alias, aErr, aOut)
		}
		if !bytes.Equal(cOut, aOut) {
			t.Fatalf("populated household byte mismatch for %s vs %s:\ncanonical: %s\nalias:     %s", pair.canonical, pair.alias, cOut, aOut)
		}
		for _, sub := range tc.mustContainSubs {
			if !strings.Contains(string(cOut), sub) {
				t.Errorf("populated %s output missing %q: %s", pair.canonical, sub, cOut)
			}
		}
	}
}
