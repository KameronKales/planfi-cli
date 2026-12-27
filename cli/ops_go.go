package cli

import (
	"fmt"
	"go/format"
	"go/token"
	"io"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"encoding/json"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/planning"
)

var (
	goPlanningPkgPath = reflect.TypeFor[planning.USD]().PkgPath()
	goCLIPkgPath      = reflect.TypeFor[forecastValidation]().PkgPath()
)

// reservedGoSDKNames contains package-level identifiers defined in sdk/go/types.go
// and sdk/go/transport.go that generated wire types must never collide with.
var reservedGoSDKNames = map[string]bool{
	// Canonical wire types in sdk/go/types.go
	"USD":               true,
	"UnitPrice":         true,
	"CurrencyAmount":    true,
	"ShareQuantity":     true,
	"Observation":       true,
	"Balance":           true,
	"CurrencyValue":     true,
	"VersionedEnvelope": true,
	"EnvelopeStatus":    true,
	"Revision":          true,
	"LifestyleGoal":     true,
	"ForecastInput":     true,
	// Constructors / helpers in sdk/go/types.go
	"NewUSD":            true,
	"USDFromCents":      true,
	"NewCurrencyAmount": true,
	"NewUnitPrice":      true,
	"Known":             true,
	"Unknown":           true,
	// Transport / client types & constructors in sdk/go/transport.go
	"Transport":         true,
	"MetadataTransport": true,
	"HTTPTransport":     true,
	"CLITransport":      true,
	"Client":            true,
	"APIError":          true,
	"CatalogFilter":     true,
	"OperationInfo":     true,
	"SchemaOptions":     true,
	"NewClient":         true,
	"DecodeEnvelope":    true,
}

// reservedGoClientMethods contains non-generated method names on *Client in sdk/go/transport.go.
var reservedGoClientMethods = map[string]bool{
	"CallRaw":      true,
	"Call":         true,
	"Version":      true,
	"HasOperation": true,
	"Catalog":      true,
	"Schema":       true,
	"Sample":       true,
}

func isValidGoPackageName(name string) bool {
	return name != "" && name != "_" && token.IsIdentifier(name) && !token.Lookup(name).IsKeyword()
}

func isEmptyStructType(t reflect.Type) bool {
	return t != nil && t.Kind() == reflect.Struct && t.Name() == "" && t.NumField() == 0
}

func isForecastDualFormOp(name string) bool {
	switch name {
	case "forecast", "forecast-summary", "validate-forecast":
		return true
	default:
		return false
	}
}

func upperFirstASCII(s string) string {
	if s == "" {
		return ""
	}
	r := rune(s[0])
	if r >= 'a' && r <= 'z' {
		return string(unicode.ToUpper(r)) + s[1:]
	}
	return s
}

type goCodegen struct {
	pkgName    string
	singleOp   bool
	needsJSON  bool
	nameToType map[string]reflect.Type
	typeToName map[reflect.Type]string
	decls      map[string]string
	visiting   map[reflect.Type]bool
}

func newGoCodegen(pkgName string, singleOp bool) *goCodegen {
	return &goCodegen{
		pkgName:    pkgName,
		singleOp:   singleOp,
		nameToType: make(map[string]reflect.Type),
		typeToName: make(map[reflect.Type]string),
		decls:      make(map[string]string),
		visiting:   make(map[reflect.Type]bool),
	}
}

func operationGo(name, pkgName string, out io.Writer) error {
	op, ok := findOperation(name)
	if !ok {
		return unknownOperation(name, "planfi ops")
	}
	return generateGoOperations([]operationDefinition{op}, pkgName, true, out)
}

func operationsGo(domain, pkgName string, out io.Writer) error {
	var selected []operationDefinition
	for _, op := range operationDefinitions {
		if domain != "" && op.Domain != domain {
			continue
		}
		selected = append(selected, op)
	}
	slices.SortFunc(selected, func(a, b operationDefinition) int {
		return strings.Compare(a.Name, b.Name)
	})
	return generateGoOperations(selected, pkgName, false, out)
}

func generateGoOperations(selected []operationDefinition, pkgName string, singleOp bool, out io.Writer) error {
	if !isValidGoPackageName(pkgName) {
		return fmt.Errorf("invalid Go package name %q", pkgName)
	}
	g := newGoCodegen(pkgName, singleOp)

	type renderedOp struct {
		name          string
		method        string
		description   string
		deprecatedFor string
		parameterless bool
		reqType       string
		resType       string
	}

	seenMethods := make(map[string]string, len(selected))
	rendered := make([]renderedOp, 0, len(selected))

	for _, op := range selected {
		method := operationTypePrefix(op.Name)
		if method == "" || !token.IsIdentifier(method) || token.Lookup(method).IsKeyword() {
			return fmt.Errorf("operation %q produced invalid Go method name %q", op.Name, method)
		}
		if reservedGoClientMethods[method] {
			return fmt.Errorf("operation %q Go method name %q collides with reserved Client method", op.Name, method)
		}
		if prev, exists := seenMethods[method]; exists {
			return fmt.Errorf("Go method name collision %q between operations %q and %q", method, prev, op.Name)
		}
		seenMethods[method] = op.Name

		var reqExpr string
		var parameterless bool
		var err error
		if isForecastDualFormOp(op.Name) {
			reqExpr = "ForecastInput"
			// ForecastInput wraps Plan, so ensure Plan and its transitive types are emitted.
			if _, err := g.typeExpr(reflect.TypeFor[planning.Plan]()); err != nil {
				return fmt.Errorf("operation %q request: %w", op.Name, err)
			}
		} else if isEmptyStructType(op.input) {
			parameterless = true
			reqExpr = "struct{}"
		} else {
			reqExpr, err = g.typeExpr(op.input)
			if err != nil {
				return fmt.Errorf("operation %q request: %w", op.Name, err)
			}
		}

		resExpr, err := g.typeExpr(op.output)
		if err != nil {
			return fmt.Errorf("operation %q result: %w", op.Name, err)
		}

		rendered = append(rendered, renderedOp{
			name:          op.Name,
			method:        method,
			description:   op.Description,
			deprecatedFor: op.DeprecatedFor,
			parameterless: parameterless,
			reqType:       reqExpr,
			resType:       resExpr,
		})
	}

	var b strings.Builder
	b.WriteString("// Code generated by planfi ops go; DO NOT EDIT.\n\n")
	fmt.Fprintf(&b, "package %s\n\n", pkgName)

	var imports []string
	if len(rendered) > 0 {
		imports = append(imports, "context")
	}
	if g.needsJSON {
		imports = append(imports, "encoding/json")
	}
	if len(imports) > 0 {
		slices.Sort(imports)
		b.WriteString("import (\n")
		for _, imp := range imports {
			fmt.Fprintf(&b, "\t%s\n", strconv.Quote(imp))
		}
		b.WriteString(")\n\n")
	}

	for _, name := range slices.Sorted(maps.Keys(g.decls)) {
		b.WriteString(g.decls[name])
		b.WriteString("\n\n")
	}

	if singleOp && len(rendered) == 1 {
		op := rendered[0]
		fmt.Fprintf(&b, "type Request = %s\n", op.reqType)
		fmt.Fprintf(&b, "type Result = %s\n\n", op.resType)
	}

	for _, op := range rendered {
		if op.description != "" {
			fmt.Fprintf(&b, "// %s calls the %q operation.\n", op.method, op.name)
		}
		if op.deprecatedFor != "" {
			fmt.Fprintf(&b, "//\n// Deprecated: use %s instead.\n", operationTypePrefix(op.deprecatedFor))
		}
		if op.parameterless {
			fmt.Fprintf(&b, "func (c *Client) %s(ctx context.Context) (%s, error) {\n", op.method, op.resType)
			fmt.Fprintf(&b, "\tvar res %s\n", op.resType)
			fmt.Fprintf(&b, "\terr := c.Call(ctx, %s, struct{}{}, &res)\n", strconv.Quote(op.name))
			b.WriteString("\treturn res, err\n")
			b.WriteString("}\n\n")
		} else {
			fmt.Fprintf(&b, "func (c *Client) %s(ctx context.Context, req %s) (%s, error) {\n", op.method, op.reqType, op.resType)
			fmt.Fprintf(&b, "\tvar res %s\n", op.resType)
			fmt.Fprintf(&b, "\terr := c.Call(ctx, %s, req, &res)\n", strconv.Quote(op.name))
			b.WriteString("\treturn res, err\n")
			b.WriteString("}\n\n")
		}
	}

	formatted, err := format.Source([]byte(b.String()))
	if err != nil {
		return fmt.Errorf("format generated Go source: %w", err)
	}
	// Guarantee LF-only line endings across platforms.
	outStr := strings.ReplaceAll(string(formatted), "\r\n", "\n")
	_, err = io.WriteString(out, outStr)
	return err
}

func (g *goCodegen) typeExpr(t reflect.Type) (string, error) {
	if t == nil {
		return "", fmt.Errorf("nil reflect.Type")
	}

	// Canonical wire type substitutions (never re-emitted).
	switch t {
	case reflect.TypeFor[planning.USD]():
		return "USD", nil
	case reflect.TypeFor[planning.UnitPrice]():
		return "UnitPrice", nil
	case reflect.TypeFor[planning.CurrencyAmount]():
		return "CurrencyAmount", nil
	case reflect.TypeFor[planning.ShareQuantity]():
		return "ShareQuantity", nil
	case reflect.TypeFor[planning.CurrencyValue]():
		// CurrencyValue references []StatementQuote in sdk/go/types.go.
		if _, err := g.typeExpr(reflect.TypeFor[planning.StatementQuote]()); err != nil {
			return "", err
		}
		return "CurrencyValue", nil
	case reflect.TypeFor[planning.EnvelopeStatus]():
		return "EnvelopeStatus", nil
	case reflect.TypeFor[planning.Revision]():
		return "Revision", nil
	case reflect.TypeFor[planning.LifestyleGoal]():
		return "LifestyleGoal", nil
	case reflect.TypeFor[time.Time]():
		return "string", nil
	case reflect.TypeFor[json.RawMessage]():
		g.needsJSON = true
		return "json.RawMessage", nil
	}

	// Generic instantiations: allow only planning.Observation[T] and planning.VersionedEnvelope[T].
	if strings.Contains(t.Name(), "[") {
		if t.PkgPath() == goPlanningPkgPath && strings.HasPrefix(t.Name(), "Observation[") {
			method, ok := t.MethodByName("Value")
			if !ok || method.Type.NumOut() < 1 {
				return "", fmt.Errorf("unsupported generic type %s.%s", t.PkgPath(), t.Name())
			}
			elemExpr, err := g.typeExpr(method.Type.Out(0))
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Observation[%s]", elemExpr), nil
		}
		if t.PkgPath() == goPlanningPkgPath && strings.HasPrefix(t.Name(), "VersionedEnvelope[") {
			field, ok := t.FieldByName("Payload")
			if !ok {
				return "", fmt.Errorf("unsupported generic type %s.%s", t.PkgPath(), t.Name())
			}
			elemExpr, err := g.typeExpr(field.Type)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("VersionedEnvelope[%s]", elemExpr), nil
		}
		return "", fmt.Errorf("unsupported generic type %s.%s", t.PkgPath(), t.Name())
	}

	// Named non-builtin types.
	if t.Name() != "" && t.PkgPath() != "" {
		return g.emitNamedType(t)
	}

	switch t.Kind() {
	case reflect.Pointer:
		elem, err := g.typeExpr(t.Elem())
		if err != nil {
			return "", err
		}
		return "*" + elem, nil
	case reflect.Slice:
		elem, err := g.typeExpr(t.Elem())
		if err != nil {
			return "", err
		}
		return "[]" + elem, nil
	case reflect.Array:
		elem, err := g.typeExpr(t.Elem())
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("[%d]%s", t.Len(), elem), nil
	case reflect.Map:
		k, err := g.typeExpr(t.Key())
		if err != nil {
			return "", err
		}
		v, err := g.typeExpr(t.Elem())
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("map[%s]%s", k, v), nil
	case reflect.Struct:
		return g.structBody(t)
	case reflect.Interface:
		if t.NumMethod() == 0 {
			return "any", nil
		}
		return "", fmt.Errorf("unsupported interface type %s", t)
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return t.Kind().String(), nil
	default:
		return "", fmt.Errorf("unsupported Go type %s (kind %s)", t, t.Kind())
	}
}

func (g *goCodegen) emitNamedType(t reflect.Type) (string, error) {
	if existing, ok := g.typeToName[t]; ok {
		return existing, nil
	}

	var name string
	switch {
	case t == reflect.TypeFor[engine.RentalMarket]():
		// engine.RentalMarket is a public alias for internal/rental.Record.
		name = "RentalMarket"
	case t.PkgPath() == goPlanningPkgPath:
		if !token.IsExported(t.Name()) {
			return "", fmt.Errorf("unexported planning type %s.%s cannot be emitted", t.PkgPath(), t.Name())
		}
		name = t.Name()
	case t.PkgPath() == goCLIPkgPath:
		name = upperFirstASCII(t.Name())
	default:
		return "", fmt.Errorf("unsupported package type %s.%s", t.PkgPath(), t.Name())
	}

	if !token.IsIdentifier(name) || token.Lookup(name).IsKeyword() || !token.IsExported(name) {
		return "", fmt.Errorf("type %s.%s produced invalid exported Go identifier %q", t.PkgPath(), t.Name(), name)
	}
	if reservedGoSDKNames[name] {
		return "", fmt.Errorf("Go type name %q (from %s.%s) collides with reserved SDK identifier", name, t.PkgPath(), t.Name())
	}
	if g.singleOp && (name == "Request" || name == "Result") {
		return "", fmt.Errorf("Go type name %q (from %s.%s) collides with single-operation alias", name, t.PkgPath(), t.Name())
	}
	if prev, exists := g.nameToType[name]; exists && prev != t {
		return "", fmt.Errorf("Go type name collision %q between %s.%s and %s.%s", name, prev.PkgPath(), prev.Name(), t.PkgPath(), t.Name())
	}

	g.nameToType[name] = t
	g.typeToName[t] = name

	if g.visiting[t] {
		return name, nil
	}
	g.visiting[t] = true

	var underlying string
	var err error
	switch t.Kind() {
	case reflect.Struct:
		underlying, err = g.structBody(t)
	case reflect.Slice:
		var elem string
		elem, err = g.typeExpr(t.Elem())
		if err == nil {
			underlying = "[]" + elem
		}
	case reflect.Map:
		var k, v string
		k, err = g.typeExpr(t.Key())
		if err == nil {
			v, err = g.typeExpr(t.Elem())
		}
		if err == nil {
			underlying = fmt.Sprintf("map[%s]%s", k, v)
		}
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		underlying = t.Kind().String()
	default:
		err = fmt.Errorf("unsupported named type %s.%s (kind %s)", t.PkgPath(), t.Name(), t.Kind())
	}
	if err != nil {
		return "", err
	}

	g.decls[name] = fmt.Sprintf("type %s %s", name, underlying)
	return name, nil
}

func (g *goCodegen) structBody(t reflect.Type) (string, error) {
	fields := reflect.VisibleFields(t)
	type renderedField struct {
		name     string
		typeExpr string
		jsonTag  string
	}
	var outFields []renderedField
	// Track embedded fields that carry an explicit json name so we don't also emit their promoted subfields.
	namedEmbedded := make(map[int]bool)
	for _, f := range fields {
		if !f.IsExported() || !f.Anonymous || len(f.Index) != 1 {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			namedEmbedded[f.Index[0]] = true
			continue
		}
		key, _, _ := strings.Cut(tag, ",")
		if key != "" {
			namedEmbedded[f.Index[0]] = true
		}
	}

	for _, f := range fields {
		if !f.IsExported() {
			continue
		}
		if len(f.Index) > 1 && namedEmbedded[f.Index[0]] {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		key, _, _ := strings.Cut(tag, ",")
		if f.Anonymous && key == "" {
			// Anonymous embedded struct without a json name: its promoted fields
			// appear separately in reflect.VisibleFields(t).
			continue
		}
		if key == "" {
			continue
		}
		if t == reflect.TypeFor[planning.EvidenceRef]() && (key == "canonicalValue" || key == "evidenceDigest") && !strings.Contains(tag, "omitempty") {
			tag += ",omitempty"
		}

		var expr string
		var err error
		if key == "shares" && (t == reflect.TypeFor[planning.BrokerageLot]() || t == reflect.TypeFor[planning.BrokerageTrade]() || t == reflect.TypeFor[planning.BrokerageReinvestment]()) {
			if f.Type.Kind() == reflect.Pointer {
				expr = "*ShareQuantity"
			} else {
				expr = "ShareQuantity"
			}
		} else {
			expr, err = g.typeExpr(f.Type)
			if err != nil {
				return "", fmt.Errorf("field %s.%s: %w", t, f.Name, err)
			}
		}

		outFields = append(outFields, renderedField{
			name:     f.Name,
			typeExpr: expr,
			jsonTag:  tag,
		})
	}

	if len(outFields) == 0 {
		return "struct{}", nil
	}
	var b strings.Builder
	b.WriteString("struct {\n")
	for _, f := range outFields {
		fmt.Fprintf(&b, "\t%s %s `json:%s`\n", f.name, f.typeExpr, strconv.Quote(f.jsonTag))
	}
	b.WriteString("}")
	return b.String(), nil
}
