package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/google/jsonschema-go/jsonschema"
)

type contractObject = map[string]any

type contractSchemaPair struct{ request, result *jsonschema.Resolved }

type contractHarness struct {
	t         *testing.T
	cfg       cli.Config
	db        string
	contracts map[string]contractSchemaPair
	examples  map[string]any
	samples   *json.Encoder
	visited   map[string]bool
	example   contractObject
	plan      any
	usd       contractObject
}

type operationContractSuite struct {
	name string
	run  func(h *contractHarness)
}

var registeredContractSuites []operationContractSuite

func registerOperationContractSuite(name string, fn func(h *contractHarness)) {
	if name == "" || fn == nil {
		panic("operation contract suite requires non-empty name and non-nil func")
	}
	for _, existing := range registeredContractSuites {
		if existing.name == name {
			panic("duplicate operation contract suite: " + name)
		}
	}
	registeredContractSuites = append(registeredContractSuites, operationContractSuite{name: name, run: fn})
}

func (h *contractHarness) contract(name string) contractSchemaPair {
	h.t.Helper()
	c, ok := h.contracts[name]
	if !ok {
		h.t.Fatal("operation missing from catalog", name)
	}
	return c
}

func (h *contractHarness) decode(raw []byte) any {
	h.t.Helper()
	var result any
	if err := json.Unmarshal(raw, &result); err != nil {
		h.t.Fatal(err)
	}
	return result
}

func (h *contractHarness) run(name string, body any) any {
	h.t.Helper()
	c := h.contract(name)
	raw, err := json.Marshal(body)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := c.request.Validate(h.decode(raw)); err != nil {
		h.t.Fatal(name, "request", err)
	}
	resultRaw := mustCommand(h.t, h.cfg, h.db, string(raw), "ops", name)
	result := h.decode(resultRaw)
	if err := c.result.Validate(result); err != nil {
		h.t.Fatal(name, "result", err)
	}
	if h.samples != nil {
		if err := h.samples.Encode(map[string]any{"operation": name, "request": json.RawMessage(raw), "result": json.RawMessage(resultRaw)}); err != nil {
			h.t.Fatal(err)
		}
	}
	h.visited[name] = true
	return result
}

func (h *contractHarness) validateRequest(name string, body any) error {
	h.t.Helper()
	return h.contract(name).request.Validate(body)
}

func (h *contractHarness) validateResult(name string, body any) error {
	h.t.Helper()
	return h.contract(name).result.Validate(body)
}

func (h *contractHarness) mustCommand(stdin string, args ...string) []byte {
	h.t.Helper()
	return mustCommand(h.t, h.cfg, h.db, stdin, args...)
}

func (h *contractHarness) command(stdin string, args ...string) (reply, error) {
	h.t.Helper()
	return command(h.t, h.cfg, h.db, stdin, args...)
}

// Exercise the public subprocess wire format without importing a planning type.
// The independent Draft 2020-12 validator is a test dependency only.
func TestOperationContracts(t *testing.T) {
	requireSQLite(t)
	db := filepath.Join(t.TempDir(), "synthetic.sqlite")
	cfg := cli.Config{}
	var catalog []struct{ Name, Description, HouseholdAccess string }
	if err := json.Unmarshal(mustCommand(t, cfg, db, "", "ops", "catalog"), &catalog); err != nil {
		t.Fatal(err)
	}
	contracts := map[string]contractSchemaPair{}
	examples := map[string]any{}
	for _, entry := range catalog {
		var spec struct{ RequestSchema, ResultSchema jsonschema.Schema }
		if err := json.Unmarshal(mustCommand(t, cfg, db, "", "ops", "schema", entry.Name), &spec); err != nil {
			t.Fatal(entry.Name, err)
		}
		req, err := spec.RequestSchema.Resolve(nil)
		if err != nil {
			t.Fatal(entry.Name, "request", err)
		}
		result, err := spec.ResultSchema.Resolve(nil)
		if err != nil {
			t.Fatal(entry.Name, "result", err)
		}
		if _, found := contracts[entry.Name]; found || entry.Description == "" || entry.HouseholdAccess == "" {
			t.Fatalf("invalid catalog entry %+v", entry)
		}
		sample := mustCommand(t, cfg, db, "", "ops", "sample", entry.Name)
		var value any
		if err := json.Unmarshal(sample, &value); err != nil {
			t.Fatal(entry.Name, err)
		}
		if err := req.Validate(value); err != nil {
			t.Fatal(entry.Name, "published example", err)
		}
		examples[entry.Name] = json.RawMessage(sample)
		if entry.Name == "replay-forecast" {
			var rows []any
			if err := json.Unmarshal(mustCommand(t, cfg, "", string(sample), "ops", "replay-forecast"), &rows); err != nil || len(rows) != 2 {
				t.Fatalf("bundled receipt did not replay: %v, rows %d", err, len(rows))
			}
		}
		for _, flags := range [][]string{nil, {"-compact"}} {
			args := append([]string{"ops", "schema"}, flags...)
			var both, plain map[string]any
			if err := json.Unmarshal(mustCommand(t, cfg, db, "", append(args, entry.Name)...), &plain); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(mustCommand(t, cfg, db, "", append(args, "-example", entry.Name)...), &both); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(both["exampleRequest"], value) {
				t.Fatal(entry.Name, "sample differs from schema example")
			}
			delete(both, "exampleRequest")
			if !reflect.DeepEqual(plain, both) {
				t.Fatal(entry.Name, "opt-in example changed the schema")
			}
		}
		contracts[entry.Name] = contractSchemaPair{request: req, result: result}
	}
	// The release gate replays these same synthetic wire values against both
	// schema representations using an independent Draft 2020-12 validator.
	var samples *json.Encoder
	if path := os.Getenv("PLANFI_CONTRACT_SAMPLES"); path != "" {
		file, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := file.Close(); err != nil {
				t.Error(err)
			}
		})
		samples = json.NewEncoder(file)
	}
	if len(registeredContractSuites) == 0 {
		t.Fatal("no operation contract suites registered")
	}
	suites := append([]operationContractSuite(nil), registeredContractSuites...)
	sort.Slice(suites, func(i, j int) bool { return suites[i].name < suites[j].name })
	for i := 1; i < len(suites); i++ {
		if suites[i].name == suites[i-1].name {
			t.Fatalf("duplicate operation contract suite %q", suites[i].name)
		}
	}

	exampleRaw := mustCommand(t, cfg, db, "", "ops", "example")
	visited := map[string]bool{}
	suitesRun := 0
	for _, suite := range suites {
		t.Run(suite.name, func(t *testing.T) {
			suitesRun++
			var example contractObject
			if err := json.Unmarshal(exampleRaw, &example); err != nil {
				t.Fatal(err)
			}
			suite.run(&contractHarness{
				t: t, cfg: cfg, db: filepath.Join(t.TempDir(), suite.name+".sqlite"),
				contracts: contracts, examples: examples, samples: samples, visited: visited,
				example: example, plan: example["plan"], usd: contractObject{"currency": "USD", "amount": "100.01"},
			})
		})
	}
	if suitesRun == len(suites) || samples != nil {
		for op := range contracts {
			if !visited[op] {
				t.Errorf("no fixture for published operation %s", op)
			}
		}
	}
}

func TestCompactOperationSchema(t *testing.T) {
	cfg := cli.Config{}
	var stdout bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"--json", "ops", "schema", "-compact", "-example", "replay-forecast"}, strings.NewReader(""), &stdout); err != nil {
		t.Fatal(err)
	}
	if stdout.Len() >= 15000 {
		t.Fatalf("compact replay response including envelope and example is %d bytes", stdout.Len())
	}

	rawPlan := mustCommand(t, cfg, "", "", "ops", "schema", "plan")
	var plan jsonschema.Schema
	if err := json.Unmarshal(rawPlan, &plan); err != nil || plan.Schema != "https://json-schema.org/draft/2020-12/schema" {
		t.Fatal(err)
	}
	type contract struct{ RequestSchema, ResultSchema jsonschema.Schema }
	for _, name := range []string{"forecast", "create-scenario", "get-scenario", "extract-scenario", "saved-forecast-receipt", "replay-forecast", "compare-plans", "validate-forecast", "forecast-summary", "compare-debt-payoff", "compare-debt-vs-invest"} {
		t.Run(name, func(t *testing.T) {
			var full, compact contract
			fullRaw := mustCommand(t, cfg, "", "", "ops", "schema", name)
			raw := mustCommand(t, cfg, "", "", "ops", "schema", "-compact", name)
			if (name == "forecast" || name == "create-scenario") && len(raw)+50 >= 10000 {
				t.Fatalf("compact schema is %d bytes", len(raw))
			}
			withExample := mustCommand(t, cfg, "", "", "ops", "schema", "-compact", "-example", name)
			var sampleWrap struct {
				ExampleRequest json.RawMessage `json:"exampleRequest"`
			}
			if err := json.Unmarshal(withExample, &sampleWrap); err != nil {
				t.Fatal(err)
			}
			if len(sampleWrap.ExampleRequest) == 0 || len(sampleWrap.ExampleRequest) >= 10000 {
				t.Fatalf("exampleRequest for %s is %d bytes (want 1..9999)", name, len(sampleWrap.ExampleRequest))
			}
			if err := json.Unmarshal(fullRaw, &full); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &compact); err != nil {
				t.Fatal(err)
			}
			opts := &jsonschema.ResolveOptions{Loader: func(u *url.URL) (*jsonschema.Schema, error) {
				switch u.String() {
				case "urn:planfi:schema:plan":
					return &plan, nil
				case "urn:planfi:schema:" + name + ":result":
					var result jsonschema.Schema
					err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "-result", name), &result)
					return &result, err
				default:
					return nil, fmt.Errorf("unexpected reference %s", u)
				}
			}}
			request, err := compact.RequestSchema.Resolve(opts)
			if err != nil {
				t.Fatal(err)
			}
			result, err := compact.ResultSchema.Resolve(opts)
			if err != nil {
				t.Fatal(err)
			}
			if name == "replay-forecast" {
				fullRequest, err := full.RequestSchema.Resolve(nil)
				if err != nil {
					t.Fatal(err)
				}
				checkReplayReceipt(t, cfg, sampleWrap.ExampleRequest, fullRequest, request)
			}
			if name == "forecast" {
				sample := mustCommand(t, cfg, "", "", "ops", "example")
				var valid any
				if err := json.Unmarshal(sample, &valid); err != nil {
					t.Fatal(err)
				}
				if err := request.Validate(valid); err != nil {
					t.Fatal(err)
				}
				if err := request.Validate(map[string]any{"plan": map[string]any{}, "months": 12}); err == nil {
					t.Fatal("compact schema accepted an empty plan")
				}
				rows := mustCommand(t, cfg, "", string(sample), "ops", "forecast")
				if err := json.Unmarshal(rows, &valid); err != nil {
					t.Fatal(err)
				}
				if err := result.Validate(valid); err != nil {
					t.Fatal(err)
				}
				valid.([]any)[0].(map[string]any)["debtService"] = "invalid"
				if err := result.Validate(valid); err == nil {
					t.Fatal("nested result reference lost its constraints")
				}
				if !reflect.DeepEqual(full.RequestSchema.Defs["Plan"], &plan) {
					t.Fatal("standalone Plan differs from full contract")
				}
			}
		})
	}
	for _, args := range [][]string{{"-compact"}, {"-bogus", "forecast"}, {"-compact", "missing"}, {"forecast", "extra"}, {"-result", "-compact", "forecast"}, {"-result", "-example", "forecast"}, {"-result", "missing"}} {
		r, err := command(t, cfg, "", "", append([]string{"ops", "schema"}, args...)...)
		if err == nil || r.Error == nil || r.Error.Code != "invalid_input" {
			t.Fatal(args, r, err)
		}
	}
}

// Every catalog operation gets exactly one row in the embedded operations reference.
func TestOperationReferenceCoverage(t *testing.T) {
	cfg := cli.Config{}
	var catalog []struct{ Name, Domain string }
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog"), &catalog); err != nil {
		t.Fatal(err)
	}
	guide, err := os.ReadFile("../docs/operations.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(guide), "## Operation reference\n")
	if !found {
		t.Fatal("missing operation reference")
	}
	table, _, _ := strings.Cut(section, "\n### Reload a Budget edit")
	headings := map[string]string{"Forecasts": "forecast", "Scenarios and Reviews": "scenarios", "Budget and Cash Calendar": "budget", "Bank Statements and Reconciliation": "bank", "Category Envelopes": "envelopes", "Brokerage and Portfolio": "brokerage", "Quotes": "quotes", "Loans and Reimbursements": "loans", "Multi-Currency": "currency", "Ownership and Estate": "ownership", "Documents, Advisors, and Audit Log": "documents", "Insurance and Risk Management": "risk", "Household Mandate": "mandate", "Governance": "governance", "Close": "close", "Packets": "packets", "Sources": "sources", "Goals": "goals", "Tax": "tax", "Evidence": "evidence"}
	counts := map[string]int{}
	domains := map[string]string{}
	domain := ""
	for line := range strings.SplitSeq(table, "\n") {
		if title, ok := strings.CutPrefix(line, "### "); ok {
			domain = headings[title]
			if domain == "" {
				t.Fatal("unrecognized reference heading", title)
			}
		}
		cell, ok := strings.CutPrefix(line, "| `")
		if !ok {
			continue
		}
		name, _, ok := strings.Cut(cell, "` |")
		if !ok {
			t.Fatalf("malformed operation row %q", line)
		}
		domains[name] = domain
		counts[name]++
	}
	for _, op := range catalog {
		if domains[op.Name] != op.Domain {
			t.Errorf("%s documented in %q, catalog has %q", op.Name, domains[op.Name], op.Domain)
		}
		if counts[op.Name] != 1 {
			t.Errorf("operation %q has %d reference rows", op.Name, counts[op.Name])
		}
		delete(counts, op.Name)
	}
	for name := range counts {
		t.Errorf("unregistered operation %q in reference table", name)
	}
}

func TestCatalogDiscovery(t *testing.T) {
	cfg := cli.Config{}
	type entry struct{ Name, Description, HouseholdAccess, Domain string }
	catalog := func(args ...string) []entry {
		t.Helper()
		var entries []entry
		raw := mustCommand(t, cfg, "", "", append([]string{"ops", "catalog"}, args...)...)
		if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
			t.Fatal(err, string(raw))
		}
		return entries
	}
	all := catalog()
	domains := map[string]bool{}
	for i, e := range all {
		domains[e.Domain] = true
		if i > 0 && (all[i-1].Domain > e.Domain || all[i-1].Domain == e.Domain && all[i-1].Name >= e.Name) {
			t.Fatal("unordered catalog", e)
		}
	}
	for _, d := range strings.Fields("bank brokerage budget close currency documents envelopes evidence forecast goals governance loans mandate ownership packets quotes risk scenarios sources tax") {
		if !domains[d] {
			t.Fatal(d)
		}
	}
	if len(domains) != 20 {
		t.Fatal(domains)
	}
	if len(all) != 268 {
		t.Fatalf("catalog len = %d, want 268 (261 canonical + 7 deprecated aliases)", len(all))
	}
	canonical := catalog("-exclude-deprecated")
	if len(canonical) != 261 {
		t.Fatalf("canonical catalog (-exclude-deprecated) len = %d, want 261", len(canonical))
	}
	evidenceOps := catalog("-domain", "evidence")
	if len(evidenceOps) != 11 {
		t.Fatalf("evidence domain len = %d, want 11: %+v", len(evidenceOps), evidenceOps)
	}
	closeOps := catalog("-domain", "close")
	if len(closeOps) != 14 {
		t.Fatalf("close domain len = %d, want 14: %+v", len(closeOps), closeOps)
	}
	quotes := catalog("-domain", "quotes")
	if len(quotes) != 2 || quotes[0].Name != "list-quotes" || quotes[1].Name != "save-quotes" {
		t.Fatal(quotes)
	}
	match := catalog("-search", "UNIT PRICES", "-domain", "quotes")
	if len(match) != 1 || match[0].Name != "save-quotes" {
		t.Fatal(match)
	}
	if got := catalog("-search", "QUOTES"); len(got) < 2 {
		t.Fatal(got)
	}
	if got := catalog("-domain", "bank", "-search", "no-such-match"); len(got) != 0 {
		t.Fatal(got)
	}
	for _, args := range [][]string{{"-domain", "missing"}, {"-unknown"}, {"extra"}, {"-search"}} {
		r, err := command(t, cfg, "", "", append([]string{"ops", "catalog"}, args...)...)
		if err == nil || r.Error == nil || r.Error.Code != "invalid_input" {
			t.Fatal(args, r, err)
		}
	}
}

func checkReplayReceipt(t *testing.T, cfg cli.Config, example json.RawMessage, full, compact *jsonschema.Resolved) {
	t.Helper()
	type object = map[string]any
	cases := []struct {
		name   string
		valid  bool
		mutate func(receipt, row, cash object)
	}{
		{"example", true, nil},
		{"zero", true, func(_, _, cash object) { cash["amount"] = "0.00" }},
		{"missing rows", false, func(receipt, _, _ object) { delete(receipt, "rows") }},
		{"null rows", false, func(receipt, _, _ object) { receipt["rows"] = nil }},
		{"missing cash", false, func(_, row, _ object) { delete(row, "cash") }},
		{"extra property", false, func(_, row, _ object) { row["unexpected"] = true }},
		{"currency", false, func(_, _, cash object) { cash["currency"] = "EUR" }},
		{"precision", false, func(_, _, cash object) { cash["amount"] = "0.001" }},
		{"changed scenario", true, func(receipt, _, _ object) { receipt["scenario"] = "changed" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var receipt object
			if err := json.Unmarshal(example, &receipt); err != nil {
				t.Fatal(err)
			}
			rows := receipt["rows"].([]any)
			row := rows[0].(object)
			if tc.mutate != nil {
				tc.mutate(receipt, row, row["cash"].(object))
			}
			for mode, schema := range map[string]*jsonschema.Resolved{"full": full, "compact": compact} {
				if err := schema.Validate(receipt); (err == nil) != tc.valid {
					t.Fatalf("%s validation: %v", mode, err)
				}
			}
			switch tc.name {
			case "example":
				var replay []any
				if err := json.Unmarshal(mustCommand(t, cfg, "", string(example), "ops", "replay-forecast"), &replay); err != nil {
					t.Fatal(err)
				}
				if len(rows) != 2 || !reflect.DeepEqual(replay, rows) {
					t.Fatal("replay differs from captured rows")
				}
				for i, amount := range []string{"5000.00", "5104.15"} {
					r := replay[i].(object)
					if r["month"] != float64(i) || !reflect.DeepEqual(r["cash"], object{"currency": "USD", "amount": amount}) {
						t.Fatal(i, r["cash"])
					}
				}
			case "changed scenario":
				body, err := json.Marshal(receipt)
				if err != nil {
					t.Fatal(err)
				}
				response, err := command(t, cfg, "", string(body), "ops", "replay-forecast")
				if err == nil || response.Error == nil || response.Error.Code != "invalid_input" || !strings.Contains(response.Error.Message, "digest does not match") {
					t.Fatal(response, err)
				}
			}
		})
	}
}

// Resolve every external reference and JSON Pointer using only public CLI output.
func TestCompactSchemaReferenceTargets(t *testing.T) {
	cfg := cli.Config{}
	read := func(target any, args ...string) {
		t.Helper()
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", append([]string{"ops"}, args...)...), target); err != nil {
			t.Fatal(err)
		}
	}
	var catalog []struct{ Name string }
	read(&catalog, "catalog")
	docs := map[string]map[string]any{}
	var plan map[string]any
	read(&plan, "schema", "plan")
	docs["urn:planfi:schema:plan"] = plan
	for _, op := range catalog {
		var result map[string]any
		read(&result, "schema", "-result", op.Name)
		uri := "urn:planfi:schema:" + op.Name + ":result"
		if result["$id"] != uri {
			t.Fatal(op.Name, result["$id"])
		}
		if defs, ok := result["$defs"].(map[string]any); ok {
			if planDef, hasPlan := defs["Plan"]; hasPlan && !reflect.DeepEqual(planDef, map[string]any{"$ref": "urn:planfi:schema:plan"}) {
				t.Fatal(op.Name, "unexpected embedded Plan")
			}
		}
		docs[uri] = result
	}
	refs := map[string]bool{}
	var walk func(any)
	walk = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			if ref, ok := v["$ref"].(string); ok && strings.HasPrefix(ref, "urn:planfi:schema:") {
				refs[ref] = true
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	for _, op := range catalog {
		var doc any
		read(&doc, "schema", "-compact", op.Name)
		if op.Name == "replay-forecast" {
			rowItem := func(contract any) any {
				req := contract.(map[string]any)["requestSchema"].(map[string]any)
				rows := req["properties"].(map[string]any)["rows"].(map[string]any)
				return rows["items"]
			}
			uri := "urn:planfi:schema:replay-forecast:result"
			var full any
			read(&full, "schema", op.Name)
			if !reflect.DeepEqual(rowItem(doc), map[string]any{"$ref": uri + "#/items"}) ||
				!reflect.DeepEqual(rowItem(full), docs[uri]["items"]) {
				t.Fatal("compact replay rows must reference the full inline row definition")
			}
		}
		walk(doc)
	}
	if !refs["urn:planfi:schema:plan"] || !refs["urn:planfi:schema:replay-forecast:result#/items"] {
		t.Fatal("missing external references", refs)
	}
	for ref := range refs {
		uri, fragment, _ := strings.Cut(ref, "#")
		doc, ok := docs[uri]
		if !ok {
			t.Fatal("missing target", ref)
		}
		var node any = doc
		pointer, err := url.PathUnescape(fragment)
		if err != nil {
			t.Fatal(ref, err)
		}
		if pointer == "" {
			continue
		}
		for _, token := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
			key := strings.NewReplacer("~1", "/", "~0", "~").Replace(token)
			fields, ok := node.(map[string]any)
			if !ok {
				t.Fatal("expected object in schema path", ref, key)
			}
			node, ok = fields[key]
			if !ok {
				t.Fatal("missing schema path", ref, key)
			}
		}
	}
}
