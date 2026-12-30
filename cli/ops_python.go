package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

var pythonKeywords = map[string]bool{
	"False":    true,
	"None":     true,
	"True":     true,
	"and":      true,
	"as":       true,
	"assert":   true,
	"async":    true,
	"await":    true,
	"break":    true,
	"class":    true,
	"continue": true,
	"def":      true,
	"del":      true,
	"elif":     true,
	"else":     true,
	"except":   true,
	"finally":  true,
	"for":      true,
	"from":     true,
	"global":   true,
	"if":       true,
	"import":   true,
	"in":       true,
	"is":       true,
	"lambda":   true,
	"nonlocal": true,
	"not":      true,
	"or":       true,
	"pass":     true,
	"raise":    true,
	"return":   true,
	"try":      true,
	"while":    true,
	"with":     true,
	"yield":    true,
}

var pythonPrimitiveTypes = map[string]string{
	"null":    "None",
	"boolean": "bool",
	"string":  "str",
	"integer": "int",
	"number":  "float",
}

type pyEmitter struct {
	bundled             bool
	needsUSD            bool
	needsCurrencyAmount bool
	decls               []string
	usedNames           map[string]bool
	definedNames        map[string]bool
	sharedDefs          map[string]bool
}

var reservedBundledPyNames = map[string]bool{
	"Json":              true,
	"NonNullJson":       true,
	"USD":               true,
	"CurrencyAmount":    true,
	"ErrorDetail":       true,
	"SuccessResponse":   true,
	"ErrorResponse":     true,
	"OperationResponse": true,
	"OperationSpec":     true,
	"OperationMap":      true,
	"OperationName":     true,
	"TRequest":          true,
	"TResult":           true,
	"Generic":           true,
	"Literal":           true,
	"Never":             true,
	"NotRequired":       true,
	"TypeAlias":         true,
	"TypedDict":         true,
	"TypeVar":           true,
}

func newBundledPyEmitter(sharedDefs map[string]bool) *pyEmitter {
	return &pyEmitter{
		bundled:      true,
		usedNames:    maps.Clone(reservedBundledPyNames),
		definedNames: map[string]bool{"Json": true, "NonNullJson": true, "USD": true, "CurrencyAmount": true},
		sharedDefs:   sharedDefs,
	}
}

func newPyEmitter() *pyEmitter {
	reserved := map[string]bool{
		"Json":            true,
		"NonNullJson":     true,
		"USD":             true,
		"CurrencyAmount":  true,
		"Request":         true,
		"Result":          true,
		"ErrorDetail":     true,
		"SuccessResponse": true,
		"ErrorResponse":   true,
		"Response":        true,
		"Literal":         true,
		"Never":           true,
		"NotRequired":     true,
		"TypeAlias":       true,
		"TypedDict":       true,
	}
	return &pyEmitter{
		usedNames:    reserved,
		definedNames: map[string]bool{"Json": true, "NonNullJson": true, "USD": true, "CurrencyAmount": true},
	}
}

func operationPython(name string, out io.Writer) error {
	contract, err := describeOperation(name, false)
	if err != nil {
		return err
	}
	e := newPyEmitter()
	for _, part := range []struct {
		name string
		body schema
	}{{"Request", contract.Request}, {"Result", contract.Result}} {
		raw, err := json.Marshal(part.body)
		if err != nil {
			return err
		}
		var root tsSchema
		if err := json.Unmarshal(raw, &root); err != nil {
			return err
		}
		defKeys := slices.Sorted(maps.Keys(root.Defs))
		for _, key := range defKeys {
			e.usedNames[part.name+key] = true
		}
		for _, key := range defKeys {
			target := part.name + key
			if err := e.emitNamed(root.Defs[key], part.name, target); err != nil {
				return err
			}
		}
		if err := e.emitNamed(&root, part.name, part.name); err != nil {
			return err
		}
	}

	var file strings.Builder
	fmt.Fprintf(&file, "# PlanFi operation %s. Generated from the installed CLI.\n", name)
	file.WriteString("from __future__ import annotations\n\n")
	file.WriteString("from typing import Literal, Never, NotRequired, TypeAlias, TypedDict\n\n")
	file.WriteString("Json: TypeAlias = None | bool | int | float | str | list[\"Json\"] | dict[str, \"Json\"]\n")
	file.WriteString("NonNullJson: TypeAlias = bool | int | float | str | list[\"Json\"] | dict[str, \"Json\"]\n")
	if e.needsUSD {
		file.WriteString("\n\nclass USD(TypedDict):\n    currency: Literal[\"USD\"]\n    amount: str\n")
	}
	if e.needsCurrencyAmount {
		file.WriteString("\n\nclass CurrencyAmount(TypedDict):\n    currency: str\n    amount: str\n")
	}
	for _, decl := range e.decls {
		file.WriteString("\n\n")
		file.WriteString(decl)
		file.WriteString("\n")
	}
	file.WriteString("\n\nclass ErrorDetail(TypedDict):\n")
	file.WriteString("    code: str\n")
	file.WriteString("    message: str\n")
	file.WriteString("    path: NotRequired[str]\n")
	file.WriteString("    pointer: NotRequired[str]\n")
	file.WriteString("    source: NotRequired[str]\n")
	file.WriteString("    line: NotRequired[int]\n")
	file.WriteString("    column: NotRequired[int]\n\n\n")
	file.WriteString("class SuccessResponse(TypedDict):\n")
	file.WriteString("    apiVersion: Literal[1]\n")
	file.WriteString("    ok: Literal[True]\n")
	file.WriteString("    result: Result\n\n\n")
	file.WriteString("class ErrorResponse(TypedDict):\n")
	file.WriteString("    apiVersion: Literal[1]\n")
	file.WriteString("    ok: Literal[False]\n")
	file.WriteString("    error: ErrorDetail\n\n\n")
	file.WriteString("Response: TypeAlias = SuccessResponse | ErrorResponse\n")
	_, err = io.WriteString(out, file.String())
	return err
}

func operationsPython(domain string, out io.Writer) error {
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

	type decodedOp struct {
		name    string
		prefix  string
		request tsSchema
		result  tsSchema
	}

	seenPrefixes := make(map[string]string, len(selected))
	emittedOpTypes := make(map[string]bool, len(selected)*2)
	ops := make([]decodedOp, 0, len(selected))

	defCanonical := make(map[string]string)
	defConflict := make(map[string]bool)
	defSample := make(map[string]*tsSchema)
	canonicalRef := func(key string) string { return "#/$defs/" + key }

	for _, op := range selected {
		prefix := operationTypePrefix(op.Name)
		if prefix == "" {
			return fmt.Errorf("operation %q produced an empty Python type prefix", op.Name)
		}
		if reservedBundledPyNames[prefix] {
			return fmt.Errorf("operation %q Python type prefix %q collides with reserved identifier", op.Name, prefix)
		}
		if prev, exists := seenPrefixes[prefix]; exists {
			return fmt.Errorf("Python type prefix collision %q between operations %q and %q", prefix, prev, op.Name)
		}
		seenPrefixes[prefix] = op.Name
		for _, suffix := range []string{"Request", "Result"} {
			typeName := prefix + suffix
			if reservedBundledPyNames[typeName] {
				return fmt.Errorf("operation %q Python type %q collides with reserved identifier", op.Name, typeName)
			}
			emittedOpTypes[typeName] = true
		}

		contract, err := describeOperation(op.Name, false)
		if err != nil {
			return err
		}
		reqRoot, err := decodeTSSchema(contract.Request)
		if err != nil {
			return err
		}
		resRoot, err := decodeTSSchema(contract.Result)
		if err != nil {
			return err
		}
		for _, root := range []*tsSchema{&reqRoot, &resRoot} {
			for _, key := range slices.Sorted(maps.Keys(root.Defs)) {
				body, err := root.Defs[key].typeString(canonicalRef)
				if err != nil {
					return err
				}
				if prev, exists := defCanonical[key]; !exists {
					defCanonical[key] = body
					defSample[key] = root.Defs[key]
				} else if prev != body {
					defConflict[key] = true
				}
			}
		}
		ops = append(ops, decodedOp{
			name:    op.Name,
			prefix:  prefix,
			request: reqRoot,
			result:  resRoot,
		})
	}

	sharedDefs := make(map[string]bool)
	for key := range defCanonical {
		if defConflict[key] || reservedBundledPyNames[key] || emittedOpTypes[key] || pythonKeywords[key] {
			continue
		}
		sharedDefs[key] = true
	}
	for changed := true; changed; {
		changed = false
		for key := range sharedDefs {
			refs := make(map[string]bool)
			collectTSSchemaRefs(defSample[key], refs)
			for refKey := range refs {
				if !sharedDefs[refKey] {
					delete(sharedDefs, key)
					changed = true
					break
				}
			}
		}
	}

	e := newBundledPyEmitter(sharedDefs)
	sortedShared := slices.Sorted(maps.Keys(sharedDefs))
	for _, key := range sortedShared {
		e.usedNames[key] = true
	}
	for _, op := range ops {
		e.usedNames[op.prefix+"Request"] = true
		e.usedNames[op.prefix+"Result"] = true
		for _, part := range []struct {
			name string
			root *tsSchema
		}{{"Request", &op.request}, {"Result", &op.result}} {
			partPrefix := op.prefix + part.name
			for _, key := range slices.Sorted(maps.Keys(part.root.Defs)) {
				if sharedDefs[key] {
					continue
				}
				e.usedNames[partPrefix+key] = true
			}
		}
	}

	for _, key := range sortedShared {
		if err := e.emitNamed(defSample[key], "", key); err != nil {
			return err
		}
	}
	for _, op := range ops {
		for _, part := range []struct {
			name string
			root *tsSchema
		}{{"Request", &op.request}, {"Result", &op.result}} {
			partPrefix := op.prefix + part.name
			for _, key := range slices.Sorted(maps.Keys(part.root.Defs)) {
				if sharedDefs[key] {
					continue
				}
				target := partPrefix + key
				if err := e.emitNamed(part.root.Defs[key], partPrefix, target); err != nil {
					return err
				}
			}
			if err := e.emitNamed(part.root, partPrefix, partPrefix); err != nil {
				return err
			}
		}
	}

	var file strings.Builder
	if domain == "" {
		file.WriteString("# PlanFi operations (all). Generated from the installed CLI.\n")
	} else {
		fmt.Fprintf(&file, "# PlanFi operations (domain: %s). Generated from the installed CLI.\n", domain)
	}
	file.WriteString("from __future__ import annotations\n\n")
	file.WriteString("from typing import Generic, Literal, Never, NotRequired, TypeAlias, TypedDict, TypeVar\n\n")
	file.WriteString("Json: TypeAlias = None | bool | int | float | str | list[\"Json\"] | dict[str, \"Json\"]\n")
	file.WriteString("NonNullJson: TypeAlias = bool | int | float | str | list[\"Json\"] | dict[str, \"Json\"]\n")
	file.WriteString("TRequest = TypeVar(\"TRequest\")\n")
	file.WriteString("TResult = TypeVar(\"TResult\")\n")
	if e.needsUSD {
		file.WriteString("\n\nclass USD(TypedDict):\n    currency: Literal[\"USD\"]\n    amount: str\n")
	}
	if e.needsCurrencyAmount {
		file.WriteString("\n\nclass CurrencyAmount(TypedDict):\n    currency: str\n    amount: str\n")
	}
	for _, decl := range e.decls {
		file.WriteString("\n\n")
		file.WriteString(decl)
		file.WriteString("\n")
	}
	file.WriteString(`

ErrorDetail = TypedDict("ErrorDetail", {
    "code": str,
    "message": str,
    "path": NotRequired[str],
    "pointer": NotRequired[str],
    "source": NotRequired[str],
    "line": NotRequired[int],
    "column": NotRequired[int],
}, total=True)


`)
	file.WriteString("class SuccessResponse(TypedDict, Generic[TResult]):\n")
	file.WriteString("    apiVersion: Literal[1]\n")
	file.WriteString("    ok: Literal[True]\n")
	file.WriteString("    result: TResult\n\n\n")
	file.WriteString("class ErrorResponse(TypedDict):\n")
	file.WriteString("    apiVersion: Literal[1]\n")
	file.WriteString("    ok: Literal[False]\n")
	file.WriteString("    error: ErrorDetail\n\n\n")
	file.WriteString("OperationResponse: TypeAlias = SuccessResponse[TResult] | ErrorResponse\n\n\n")
	file.WriteString("class OperationSpec(TypedDict, Generic[TRequest, TResult]):\n")
	file.WriteString("    request: TRequest\n")
	file.WriteString("    result: TResult\n\n\n")
	file.WriteString("OperationMap = TypedDict(\"OperationMap\", {\n")
	for _, op := range ops {
		fmt.Fprintf(&file, "    %s: OperationSpec[%sRequest, %sResult],\n", strconv.Quote(op.name), op.prefix, op.prefix)
	}
	file.WriteString("}, total=True)\n\n\n")
	if len(ops) == 0 {
		file.WriteString("OperationName: TypeAlias = Never\n")
	} else {
		opNames := make([]string, len(ops))
		for i, op := range ops {
			opNames[i] = strconv.Quote(op.name)
		}
		fmt.Fprintf(&file, "OperationName: TypeAlias = Literal[%s]\n", strings.Join(opNames, ", "))
	}
	_, err := io.WriteString(out, file.String())
	return err
}

func (e *pyEmitter) uniqueName(hint string) string {
	base := pyPascal(hint)
	if base == "" || pythonKeywords[base] {
		base = "Object"
	}
	if !e.usedNames[base] {
		e.usedNames[base] = true
		return base
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s%d", base, i)
		if !e.usedNames[candidate] {
			e.usedNames[candidate] = true
			return candidate
		}
	}
}

func (e *pyEmitter) emitNamed(s *tsSchema, prefix, targetName string) error {
	if obj, ok := e.asStandaloneObject(s); ok {
		if isCanonicalUSD(obj) {
			e.needsUSD = true
			e.decls = append(e.decls, fmt.Sprintf("%s: TypeAlias = USD", targetName))
			e.definedNames[targetName] = true
			return nil
		}
		if isCanonicalCurrencyAmount(obj) {
			e.needsCurrencyAmount = true
			e.decls = append(e.decls, fmt.Sprintf("%s: TypeAlias = CurrencyAmount", targetName))
			e.definedNames[targetName] = true
			return nil
		}
		if !isPureMapObject(obj) {
			decl, err := e.buildTypedDict(obj, prefix, targetName)
			if err != nil {
				return err
			}
			e.decls = append(e.decls, decl)
			e.definedNames[targetName] = true
			return nil
		}
	}
	t, err := e.typeExpr(s, prefix, targetName)
	if err != nil {
		return err
	}
	e.decls = append(e.decls, fmt.Sprintf("%s: TypeAlias = %s", targetName, t))
	e.definedNames[targetName] = true
	return nil
}

func (e *pyEmitter) asStandaloneObject(s *tsSchema) (*tsSchema, bool) {
	if s.Bool != nil || s.Ref != "" || s.Const != nil || s.Enum != nil || (s.Not != nil && !s.isObjectRequiredExclusion()) {
		return nil, false
	}
	if len(s.OneOf) > 0 || len(s.AnyOf) > 0 {
		return nil, false
	}
	if len(s.AllOf) > 0 {
		branches, err := expandSchemaAllOf(s)
		if err != nil || len(branches) != 1 {
			return nil, false
		}
		return e.asStandaloneObject(branches[0])
	}
	if isObjectSchema(s) {
		return s, true
	}
	return nil, false
}

func (e *pyEmitter) typeExpr(s *tsSchema, prefix, hint string) (string, error) {
	if s.Bool != nil {
		if *s.Bool {
			return "Json", nil
		}
		return "Never", nil
	}
	if s.Ref != "" {
		if key, ok := strings.CutPrefix(s.Ref, "#/$defs/"); ok {
			if e.sharedDefs[key] {
				return key, nil
			}
			return prefix + key, nil
		}
		return "", fmt.Errorf("unsupported Python schema reference %q", s.Ref)
	}
	if s.Const != nil {
		return pyLiteralValue(s.Const)
	}
	if s.Enum != nil {
		return pyEnumExpr(s.Enum)
	}
	if s.Not != nil {
		if s.Not.Type == "null" {
			return "NonNullJson", nil
		}
		if s.Not.Pattern != "" {
			return "str", nil
		}
		if !s.isObjectRequiredExclusion() {
			return "", fmt.Errorf("unsupported Python schema exclusion")
		}
	}

	if len(s.AllOf) > 0 {
		branches, err := expandSchemaAllOf(s)
		if err != nil {
			return "", err
		}
		if len(branches) == 1 {
			return e.typeExpr(branches[0], prefix, hint)
		}
		return e.emitUnion(branches, prefix, hint)
	}

	hasUnion := len(s.OneOf) > 0 || len(s.AnyOf) > 0
	if hasUnion && isObjectSchema(s) {
		branches, err := expandObjectUnion(s)
		if err != nil {
			return "", err
		}
		return e.emitUnion(branches, prefix, hint)
	}
	if hasUnion {
		var branches []*tsSchema
		if len(s.OneOf) > 0 {
			branches = s.OneOf
		} else {
			branches = s.AnyOf
		}
		return e.emitUnion(branches, prefix, hint)
	}

	if isObjectSchema(s) {
		return e.objectExpr(s, prefix, hint)
	}
	if s.Type == "" {
		return "Json", nil
	}
	if prim, ok := pythonPrimitiveTypes[s.Type]; ok {
		return prim, nil
	}
	if s.Type == "array" {
		if len(s.PrefixItems) != 0 {
			if s.MinItems != len(s.PrefixItems) || s.MaxItems != len(s.PrefixItems) {
				return "", fmt.Errorf("unsupported variable-length Python tuple")
			}
			var itemTypes []string
			for i, elem := range s.PrefixItems {
				t, err := e.typeExpr(elem, prefix, fmt.Sprintf("%sItem%d", hint, i+1))
				if err != nil {
					return "", err
				}
				if !slices.Contains(itemTypes, t) {
					itemTypes = append(itemTypes, t)
				}
			}
			return "list[" + strings.Join(itemTypes, " | ") + "]", nil
		}
		item := "Json"
		if s.Items != nil {
			t, err := e.typeExpr(s.Items, prefix, hint+"Item")
			if err != nil {
				return "", err
			}
			item = t
		}
		return "list[" + item + "]", nil
	}
	return "", fmt.Errorf("unsupported Python schema type %q", s.Type)
}

func (e *pyEmitter) emitUnion(branches []*tsSchema, prefix, hint string) (string, error) {
	var terms []string
	for i, branch := range branches {
		branchHint := fmt.Sprintf("%sOption%d", hint, i+1)
		t, err := e.typeExpr(branch, prefix, branchHint)
		if err != nil {
			return "", err
		}
		if !slices.Contains(terms, t) {
			terms = append(terms, t)
		}
	}
	if len(terms) == 0 {
		return "Json", nil
	}
	return strings.Join(terms, " | "), nil
}

func (e *pyEmitter) objectExpr(s *tsSchema, prefix, hint string) (string, error) {
	if isCanonicalUSD(s) {
		e.needsUSD = true
		return "USD", nil
	}
	if isCanonicalCurrencyAmount(s) {
		e.needsCurrencyAmount = true
		return "CurrencyAmount", nil
	}
	if isPureMapObject(s) {
		ap := string(bytes.TrimSpace(s.AdditionalProperties))
		if ap == "" || ap == "true" {
			return "dict[str, Json]", nil
		}
		var extras tsSchema
		if err := json.Unmarshal(s.AdditionalProperties, &extras); err != nil {
			return "", err
		}
		t, err := e.typeExpr(&extras, prefix, hint+"Value")
		if err != nil {
			return "", err
		}
		return "dict[str, " + t + "]", nil
	}
	name := e.uniqueName(hint)
	decl, err := e.buildTypedDict(s, prefix, name)
	if err != nil {
		return "", err
	}
	e.decls = append(e.decls, decl)
	e.definedNames[name] = true
	return name, nil
}

func (e *pyEmitter) buildTypedDict(s *tsSchema, prefix, name string) (string, error) {
	type fieldSpec struct {
		key      string
		typeExpr string
		required bool
	}
	var fields []fieldSpec
	propKeys := slices.Sorted(maps.Keys(s.Properties))
	for _, key := range propKeys {
		prop := s.Properties[key]
		t, err := e.typeExpr(prop, prefix, name+pyPascal(key))
		if err != nil {
			return "", err
		}
		req := slices.Contains(s.Required, key)
		if prop.Bool != nil && !*prop.Bool {
			req = false
		}
		fields = append(fields, fieldSpec{key: key, typeExpr: t, required: req})
	}
	var extraRequired []string
	for _, key := range s.Required {
		if _, exists := s.Properties[key]; !exists && !slices.Contains(extraRequired, key) {
			extraRequired = append(extraRequired, key)
		}
	}
	slices.Sort(extraRequired)
	for _, key := range extraRequired {
		fields = append(fields, fieldSpec{key: key, typeExpr: "Json", required: true})
	}

	if len(fields) == 0 {
		return fmt.Sprintf("class %s(TypedDict):\n    pass", name), nil
	}

	useFunctional := false
	for _, f := range fields {
		// Class annotations are postponed, so TypedDict cannot inspect NotRequired.
		if !isValidPyIdentifier(f.key) || (e.bundled && !f.required) {
			useFunctional = true
			break
		}
	}

	var b strings.Builder
	if useFunctional {
		fmt.Fprintf(&b, "%s = TypedDict(%s, {", name, strconv.Quote(name))
		b.WriteString("\n")
		for _, f := range fields {
			ann := e.wrapFieldType(f.typeExpr, f.required, true)
			fmt.Fprintf(&b, "    %s: %s,\n", strconv.Quote(f.key), ann)
		}
		b.WriteString("}, total=True)")
		return b.String(), nil
	}

	fmt.Fprintf(&b, "class %s(TypedDict):\n", name)
	for i, f := range fields {
		ann := e.wrapFieldType(f.typeExpr, f.required, false)
		fmt.Fprintf(&b, "    %s: %s", f.key, ann)
		if i+1 < len(fields) {
			b.WriteString("\n")
		}
	}
	return b.String(), nil
}

func (e *pyEmitter) wrapFieldType(expr string, required, eager bool) string {
	rendered := expr
	if eager && e.hasUndefinedIdentifier(expr) {
		rendered = strconv.Quote(expr)
	}
	if required {
		return rendered
	}
	return "NotRequired[" + rendered + "]"
}

func (e *pyEmitter) hasUndefinedIdentifier(expr string) bool {
	// Functional TypedDict evaluates its dict values eagerly at runtime.
	// If an expression references a $defs symbol not yet emitted, quote it.
	inString := false
	escaped := false
	start := -1
	checkIdent := func(ident string) bool {
		if ident == "" || pythonKeywords[ident] {
			return false
		}
		if ident == "str" || ident == "int" || ident == "float" || ident == "bool" || ident == "list" || ident == "dict" ||
			ident == "Literal" || ident == "Never" || ident == "NotRequired" || ident == "TypedDict" || ident == "TypeAlias" {
			return false
		}
		return !e.definedNames[ident]
	}
	for i, r := range expr {
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' {
				escaped = true
				continue
			}
			if r == '"' {
				inString = false
			}
			continue
		}
		if r == '"' {
			if start >= 0 {
				if checkIdent(expr[start:i]) {
					return true
				}
				start = -1
			}
			inString = true
			continue
		}
		if unicode.IsLetter(r) || r == '_' || (start >= 0 && unicode.IsDigit(r)) {
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			if checkIdent(expr[start:i]) {
				return true
			}
			start = -1
		}
	}
	if start >= 0 {
		return checkIdent(expr[start:])
	}
	return false
}

func isObjectSchema(s *tsSchema) bool {
	return s.Type == "object" || s.Properties != nil || len(s.Required) > 0
}

func isPureMapObject(s *tsSchema) bool {
	if len(s.Properties) > 0 || len(s.Required) > 0 {
		return false
	}
	ap := string(bytes.TrimSpace(s.AdditionalProperties))
	return ap != "false"
}

func isPlainStringSchema(s *tsSchema) bool {
	if s == nil || s.Bool != nil || s.Ref != "" || s.Const != nil || s.Enum != nil {
		return false
	}
	if len(s.OneOf) > 0 || len(s.AnyOf) > 0 || len(s.AllOf) > 0 {
		return false
	}
	if s.Not != nil && s.Not.Pattern == "" {
		return false
	}
	return s.Type == "string"
}

func isUSDConst(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var v string
	return json.Unmarshal(raw, &v) == nil && v == "USD"
}

func isCanonicalUSD(s *tsSchema) bool {
	if s == nil || s.Bool != nil || s.Ref != "" || s.Const != nil || s.Enum != nil || s.Not != nil {
		return false
	}
	if len(s.OneOf) > 0 || len(s.AnyOf) > 0 || len(s.AllOf) > 0 {
		return false
	}
	if len(s.Properties) != 2 || len(s.Required) != 2 {
		return false
	}
	if string(bytes.TrimSpace(s.AdditionalProperties)) != "false" {
		return false
	}
	if !slices.Contains(s.Required, "amount") || !slices.Contains(s.Required, "currency") {
		return false
	}
	amountProp := s.Properties["amount"]
	currProp := s.Properties["currency"]
	if !isPlainStringSchema(amountProp) {
		return false
	}
	if currProp == nil || currProp.Bool != nil || currProp.Ref != "" || currProp.Enum != nil || currProp.Not != nil ||
		len(currProp.OneOf) > 0 || len(currProp.AnyOf) > 0 || len(currProp.AllOf) > 0 {
		return false
	}
	return isUSDConst(currProp.Const)
}

func isCanonicalCurrencyAmount(s *tsSchema) bool {
	if s == nil || s.Bool != nil || s.Ref != "" || s.Const != nil || s.Enum != nil || s.Not != nil {
		return false
	}
	if len(s.OneOf) > 0 || len(s.AnyOf) > 0 || len(s.AllOf) > 0 {
		return false
	}
	if len(s.Properties) != 2 || len(s.Required) != 2 {
		return false
	}
	if string(bytes.TrimSpace(s.AdditionalProperties)) != "false" {
		return false
	}
	if !slices.Contains(s.Required, "amount") || !slices.Contains(s.Required, "currency") {
		return false
	}
	return isPlainStringSchema(s.Properties["amount"]) && isPlainStringSchema(s.Properties["currency"])
}

func isConstraintOnlyOverlay(s *tsSchema) bool {
	if s == nil {
		return false
	}
	if s.Bool != nil || s.Type != "" || s.Ref != "" || s.Const != nil || s.Enum != nil ||
		s.Properties != nil || len(s.Required) > 0 || s.Items != nil || len(s.PrefixItems) > 0 ||
		len(s.OneOf) > 0 || len(s.AnyOf) > 0 || len(s.AllOf) > 0 {
		return false
	}
	if s.Pattern != "" {
		return true
	}
	return s.Not != nil && s.Not.Pattern != ""
}

func cloneSchemaWithoutCombinators(s *tsSchema) *tsSchema {
	cp := *s
	cp.OneOf = nil
	cp.AnyOf = nil
	cp.AllOf = nil
	if s.Properties != nil {
		cp.Properties = maps.Clone(s.Properties)
	}
	if s.Required != nil {
		cp.Required = slices.Clone(s.Required)
	}
	return &cp
}

func mergeObject(base, overlay *tsSchema) *tsSchema {
	merged := cloneSchemaWithoutCombinators(base)
	if merged.Properties == nil && overlay.Properties != nil {
		merged.Properties = make(map[string]*tsSchema, len(overlay.Properties))
	}
	if merged.Type == "" && (overlay.Type == "object" || overlay.Properties != nil || len(overlay.Required) > 0) {
		merged.Type = "object"
	}
	for _, k := range slices.Sorted(maps.Keys(overlay.Properties)) {
		ov := overlay.Properties[k]
		if ov.Bool != nil && !*ov.Bool {
			merged.Properties[k] = ov
			continue
		}
		if bv, ok := merged.Properties[k]; ok {
			if len(bv.AllOf) > 0 {
				if expanded, err := expandSchemaAllOf(bv); err == nil && len(expanded) == 1 {
					bv = expanded[0]
				}
			}
			if len(ov.AllOf) > 0 {
				if expanded, err := expandSchemaAllOf(ov); err == nil && len(expanded) == 1 {
					ov = expanded[0]
				}
			}
			if bv.Properties != nil && ov.Properties != nil && bv.Const == nil && bv.Enum == nil && ov.Const == nil && ov.Enum == nil {
				merged.Properties[k] = mergeObject(bv, ov)
			} else if bv.Type == "array" && ov.Type == "array" && ov.Items == nil && len(ov.PrefixItems) == 0 && ov.Const == nil && ov.Enum == nil {
				merged.Properties[k] = bv
			} else if isConstraintOnlyOverlay(ov) {
				merged.Properties[k] = bv
			} else {
				merged.Properties[k] = ov
			}
		} else {
			merged.Properties[k] = ov
		}
	}
	reqSet := make([]string, 0, len(base.Required)+len(overlay.Required))
	for _, req := range append(slices.Clone(base.Required), overlay.Required...) {
		if prop, exists := merged.Properties[req]; exists && prop.Bool != nil && !*prop.Bool {
			continue
		}
		if !slices.Contains(reqSet, req) {
			reqSet = append(reqSet, req)
		}
	}
	merged.Required = reqSet

	baseAP := string(bytes.TrimSpace(base.AdditionalProperties))
	overAP := string(bytes.TrimSpace(overlay.AdditionalProperties))
	if baseAP == "false" || overAP == "false" {
		merged.AdditionalProperties = json.RawMessage("false")
	} else if overAP != "" {
		merged.AdditionalProperties = overlay.AdditionalProperties
	}
	return merged
}

func expandSchemaAllOf(s *tsSchema) ([]*tsSchema, error) {
	var parts []*tsSchema
	base := cloneSchemaWithoutCombinators(s)
	if isObjectSchema(base) || base.AdditionalProperties != nil || base.Pattern != "" || base.Not != nil {
		parts = append(parts, base)
	}
	parts = append(parts, s.AllOf...)
	if len(parts) == 0 {
		return []*tsSchema{base}, nil
	}

	acc, err := expandSingleToBranches(parts[0])
	if err != nil {
		return nil, err
	}
	for _, p := range parts[1:] {
		nextBranches, err := expandSingleToBranches(p)
		if err != nil {
			return nil, err
		}
		var combined []*tsSchema
		for _, a := range acc {
			for _, b := range nextBranches {
				combined = append(combined, mergeObject(a, b))
			}
		}
		acc = combined
	}

	if len(s.OneOf) > 0 || len(s.AnyOf) > 0 {
		var result []*tsSchema
		for _, a := range acc {
			cp := *a
			cp.OneOf = s.OneOf
			cp.AnyOf = s.AnyOf
			expanded, err := expandObjectUnion(&cp)
			if err != nil {
				return nil, err
			}
			result = append(result, expanded...)
		}
		return result, nil
	}
	return acc, nil
}

func expandSingleToBranches(s *tsSchema) ([]*tsSchema, error) {
	if len(s.AllOf) > 0 {
		return expandSchemaAllOf(s)
	}
	if len(s.OneOf) > 0 || len(s.AnyOf) > 0 {
		if isObjectSchema(s) {
			return expandObjectUnion(s)
		}
		if len(s.OneOf) > 0 {
			return s.OneOf, nil
		}
		return s.AnyOf, nil
	}
	return []*tsSchema{s}, nil
}

func expandObjectUnion(s *tsSchema) ([]*tsSchema, error) {
	base := cloneSchemaWithoutCombinators(s)
	acc := []*tsSchema{base}
	for _, group := range [][]*tsSchema{s.OneOf, s.AnyOf} {
		if len(group) == 0 {
			continue
		}
		var next []*tsSchema
		for _, cur := range acc {
			for _, branch := range group {
				subBranches, err := expandSingleToBranches(branch)
				if err != nil {
					return nil, err
				}
				for _, sb := range subBranches {
					next = append(next, mergeObject(cur, sb))
				}
			}
		}
		acc = next
	}
	return acc, nil
}

func pyLiteralAtom(raw json.RawMessage) (atom string, kind string, err error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", "", fmt.Errorf("empty JSON literal")
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return "None", "none", nil
	}
	if bytes.Equal(trimmed, []byte("true")) {
		return "True", "literal", nil
	}
	if bytes.Equal(trimmed, []byte("false")) {
		return "False", "literal", nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return "", "", err
		}
		return strconv.Quote(s), "literal", nil
	}
	// JSON number: integer if no '.', 'e', or 'E'.
	var num json.Number
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&num); err != nil {
		return "", "", fmt.Errorf("unsupported Python literal %s: %w", string(trimmed), err)
	}
	ns := num.String()
	if strings.ContainsAny(ns, ".eE") {
		return "float", "float", nil
	}
	if _, err := strconv.ParseInt(ns, 10, 64); err != nil {
		return "float", "float", nil
	}
	return ns, "literal", nil
}

func pyLiteralValue(raw json.RawMessage) (string, error) {
	atom, kind, err := pyLiteralAtom(raw)
	if err != nil {
		return "", err
	}
	if kind == "literal" {
		return "Literal[" + atom + "]", nil
	}
	return atom, nil
}

func pyEnumExpr(values []json.RawMessage) (string, error) {
	var literals []string
	var extras []string
	for _, raw := range values {
		atom, kind, err := pyLiteralAtom(raw)
		if err != nil {
			return "", err
		}
		if kind == "literal" {
			if !slices.Contains(literals, atom) {
				literals = append(literals, atom)
			}
		} else {
			if !slices.Contains(extras, atom) {
				extras = append(extras, atom)
			}
		}
	}
	var terms []string
	if len(literals) > 0 {
		terms = append(terms, "Literal["+strings.Join(literals, ", ")+"]")
	}
	terms = append(terms, extras...)
	if len(terms) == 0 {
		return "Never", nil
	}
	return strings.Join(terms, " | "), nil
}

func isValidPyIdentifier(s string) bool {
	if s == "" || pythonKeywords[s] {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if !(unicode.IsLetter(r) || r == '_') {
				return false
			}
		} else if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_') {
			return false
		}
	}
	return true
}

func pyPascal(s string) string {
	var b strings.Builder
	upperNext := true
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if upperNext {
				b.WriteRune(unicode.ToUpper(r))
				upperNext = false
			} else {
				b.WriteRune(r)
			}
		} else {
			upperNext = true
		}
	}
	out := b.String()
	if out != "" && unicode.IsDigit(rune(out[0])) {
		out = "T" + out
	}
	return out
}
