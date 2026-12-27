package cli_test

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	planfisdk "github.com/KameronKales/planfi-cli/sdk/go"
	"github.com/google/jsonschema-go/jsonschema"
)

type sdkOpBinding struct {
	methodName    string
	parameterless bool
	reqType       reflect.Type
	resType       reflect.Type
}

var sdkNonOpClientMethods = map[string]bool{
	"CallRaw":      true,
	"Call":         true,
	"Version":      true,
	"HasOperation": true,
	"Catalog":      true,
	"Schema":       true,
	"Sample":       true,
}

func goSDKMethodName(opName string) string {
	var b strings.Builder
	upperNext := true
	for i := 0; i < len(opName); i++ {
		c := opName[i]
		if c == '-' || c == '_' {
			upperNext = true
			continue
		}
		if upperNext && c >= 'a' && c <= 'z' {
			b.WriteByte(c - ('a' - 'A'))
			upperNext = false
			continue
		}
		b.WriteByte(c)
		upperNext = false
	}
	return b.String()
}

func discoverGoSDKBindings(t *testing.T, opNames []string) map[string]sdkOpBinding {
	t.Helper()
	clientType := reflect.TypeFor[*planfisdk.Client]()
	methods := make(map[string]reflect.Method)
	for i := 0; i < clientType.NumMethod(); i++ {
		m := clientType.Method(i)
		if sdkNonOpClientMethods[m.Name] {
			continue
		}
		methods[m.Name] = m
	}

	bindings := make(map[string]sdkOpBinding, len(opNames))
	seenMethods := make(map[string]bool, len(opNames))
	for _, opName := range opNames {
		methodName := goSDKMethodName(opName)
		m, ok := methods[methodName]
		if !ok {
			t.Fatalf("sdk/go.*Client is missing generated method %q for catalog operation %q", methodName, opName)
		}
		seenMethods[methodName] = true
		if m.Type.NumOut() != 2 {
			t.Fatalf("sdk/go.*Client.%s returns %d values, want 2 (res, error)", methodName, m.Type.NumOut())
		}
		switch m.Type.NumIn() {
		case 2:
			bindings[opName] = sdkOpBinding{
				methodName:    methodName,
				parameterless: true,
				resType:       m.Type.Out(0),
			}
		case 3:
			bindings[opName] = sdkOpBinding{
				methodName: methodName,
				reqType:    m.Type.In(2),
				resType:    m.Type.Out(0),
			}
		default:
			t.Fatalf("sdk/go.*Client.%s takes %d inputs, want 2 or 3", methodName, m.Type.NumIn())
		}
	}

	for methodName := range methods {
		if !seenMethods[methodName] {
			t.Errorf("sdk/go.*Client has extra generated method %q with no matching catalog operation", methodName)
		}
	}
	return bindings
}

func strictSDKRoundTrip(t *testing.T, label string, raw []byte, targetType reflect.Type, schema *jsonschema.Resolved) {
	t.Helper()
	if targetType == nil {
		// Parameterless operation (struct{}): must decode strictly as {} and re-validate as {}.
		var empty struct{}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&empty); err != nil {
			t.Errorf("%s: strict decode into struct{} failed: %v\nraw: %s", label, err, string(raw))
			return
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			t.Errorf("%s: unexpected trailing JSON data after struct{}", label)
			return
		}
		remarshaled, err := json.Marshal(empty)
		if err != nil {
			t.Errorf("%s: marshal struct{} failed: %v", label, err)
			return
		}
		var generic any
		if err := json.Unmarshal(remarshaled, &generic); err != nil {
			t.Errorf("%s: unmarshal remarshaled JSON failed: %v", label, err)
			return
		}
		if err := schema.Validate(generic); err != nil {
			t.Errorf("%s: Draft 2020-12 schema validation failed after round-trip: %v\nremarshaled: %s", label, err, string(remarshaled))
		}
		return
	}

	ptr := reflect.New(targetType)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(ptr.Interface()); err != nil {
		t.Errorf("%s: strict decode into %s failed (possible dropped/unmapped field): %v\nraw: %s", label, targetType, err, string(raw))
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		t.Errorf("%s: unexpected trailing JSON data after %s", label, targetType)
		return
	}

	remarshaled, err := json.Marshal(ptr.Elem().Interface())
	if err != nil {
		t.Errorf("%s: marshal %s failed: %v", label, targetType, err)
		return
	}
	var generic any
	if err := json.Unmarshal(remarshaled, &generic); err != nil {
		t.Errorf("%s: unmarshal remarshaled %s failed: %v", label, targetType, err)
		return
	}
	if err := schema.Validate(generic); err != nil {
		t.Errorf("%s: Draft 2020-12 schema validation failed after %s round-trip: %v\norig:        %s\nremarshaled: %s",
			label, targetType, err, string(raw), string(remarshaled))
	}
}

func TestGoSDKAllOperationsSchemaRoundTrip(t *testing.T) {
	requireSQLite(t)
	db := filepath.Join(t.TempDir(), "sdk-roundtrip.sqlite")
	cfg := cli.Config{}

	var catalog []struct {
		Name            string
		Description     string
		HouseholdAccess string
	}
	if err := json.Unmarshal(mustCommand(t, cfg, db, "", "ops", "catalog"), &catalog); err != nil {
		t.Fatalf("unmarshal ops catalog: %v", err)
	}
	if len(catalog) == 0 {
		t.Fatal("ops catalog is empty")
	}

	opNames := make([]string, 0, len(catalog))
	contracts := make(map[string]contractSchemaPair, len(catalog))
	examples := make(map[string]any, len(catalog))
	for _, entry := range catalog {
		opNames = append(opNames, entry.Name)
		var spec struct {
			RequestSchema jsonschema.Schema
			ResultSchema  jsonschema.Schema
		}
		if err := json.Unmarshal(mustCommand(t, cfg, db, "", "ops", "schema", entry.Name), &spec); err != nil {
			t.Fatalf("ops schema %s: %v", entry.Name, err)
		}
		reqSchema, err := spec.RequestSchema.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve %s requestSchema: %v", entry.Name, err)
		}
		resSchema, err := spec.ResultSchema.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve %s resultSchema: %v", entry.Name, err)
		}
		contracts[entry.Name] = contractSchemaPair{request: reqSchema, result: resSchema}
		examples[entry.Name] = json.RawMessage(mustCommand(t, cfg, db, "", "ops", "sample", entry.Name))
	}

	bindings := discoverGoSDKBindings(t, opNames)

	// Phase 1: Round-trip 100% of published sample requests through generated sdk/go types.
	sampleChecked := make(map[string]bool, len(opNames))
	for _, opName := range opNames {
		binding := bindings[opName]
		sampleRaw := examples[opName].(json.RawMessage)
		strictSDKRoundTrip(t, "sample/"+opName, sampleRaw, binding.reqType, contracts[opName].request)
		sampleChecked[opName] = true
	}

	// Phase 1b: Exercise both bare Plan and wrapped {"plan": Plan, "months": N} ForecastInput forms.
	exampleRaw := mustCommand(t, cfg, db, "", "ops", "example")
	var exampleObj contractObject
	if err := json.Unmarshal(exampleRaw, &exampleObj); err != nil {
		t.Fatalf("unmarshal ops example: %v", err)
	}
	barePlanRaw, err := json.Marshal(exampleObj["plan"])
	if err != nil {
		t.Fatalf("marshal bare plan: %v", err)
	}
	wrappedPlanRaw, err := json.Marshal(map[string]any{
		"plan":   exampleObj["plan"],
		"months": 12,
	})
	if err != nil {
		t.Fatalf("marshal wrapped plan: %v", err)
	}
	for _, opName := range []string{"forecast", "forecast-summary", "validate-forecast"} {
		binding := bindings[opName]
		strictSDKRoundTrip(t, "forecast-bare/"+opName, barePlanRaw, binding.reqType, contracts[opName].request)
		strictSDKRoundTrip(t, "forecast-wrapped/"+opName, wrappedPlanRaw, binding.reqType, contracts[opName].request)
	}

	// Phase 2: Reuse all TestOperationContracts suites to capture and round-trip 100% of live
	// requests and responses through generated sdk/go structs.
	if len(registeredContractSuites) == 0 {
		t.Fatal("no operation contract suites registered")
	}
	suites := append([]operationContractSuite(nil), registeredContractSuites...)
	sort.Slice(suites, func(i, j int) bool { return suites[i].name < suites[j].name })

	var samplesBuf bytes.Buffer
	samplesEnc := json.NewEncoder(&samplesBuf)
	visited := make(map[string]bool, len(opNames))
	for _, suite := range suites {
		t.Run("suite/"+suite.name, func(t *testing.T) {
			var example contractObject
			if err := json.Unmarshal(exampleRaw, &example); err != nil {
				t.Fatal(err)
			}
			suite.run(&contractHarness{
				t:         t,
				cfg:       cfg,
				db:        filepath.Join(t.TempDir(), suite.name+".sqlite"),
				contracts: contracts,
				examples:  examples,
				samples:   samplesEnc,
				visited:   visited,
				example:   example,
				plan:      example["plan"],
				usd:       contractObject{"currency": "USD", "amount": "100.01"},
			})
		})
	}

	liveReqChecked := make(map[string]bool, len(opNames))
	liveResChecked := make(map[string]bool, len(opNames))
	dec := json.NewDecoder(&samplesBuf)
	recordCount := 0
	for {
		var rec struct {
			Operation string          `json:"operation"`
			Request   json.RawMessage `json:"request"`
			Result    json.RawMessage `json:"result"`
		}
		if err := dec.Decode(&rec); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("decode captured contract sample #%d: %v", recordCount, err)
		}
		recordCount++
		binding, ok := bindings[rec.Operation]
		if !ok {
			t.Fatalf("captured unknown operation %q", rec.Operation)
		}
		pair := contracts[rec.Operation]
		strictSDKRoundTrip(t, "live-req/"+rec.Operation, rec.Request, binding.reqType, pair.request)
		strictSDKRoundTrip(t, "live-res/"+rec.Operation, rec.Result, binding.resType, pair.result)
		liveReqChecked[rec.Operation] = true
		liveResChecked[rec.Operation] = true
	}

	if recordCount == 0 {
		t.Fatal("captured zero live contract samples")
	}
	for _, opName := range opNames {
		if !sampleChecked[opName] {
			t.Errorf("operation %q was not sample-request round-tripped", opName)
		}
		if !visited[opName] {
			t.Errorf("operation %q was not visited by TestOperationContracts suites", opName)
		}
		if !liveReqChecked[opName] {
			t.Errorf("operation %q had no live request round-tripped through sdk/go", opName)
		}
		if !liveResChecked[opName] {
			t.Errorf("operation %q had no live response round-tripped through sdk/go", opName)
		}
	}
}
