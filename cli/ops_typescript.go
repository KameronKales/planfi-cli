package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// tsSchema is the structural subset of the published operation schemas. Dates,
// money precision, field patterns and numeric bounds remain runtime checks.
type tsSchema struct {
	Bool                 *bool                `json:"-"`
	Type                 string               `json:"type"`
	Pattern              string               `json:"pattern"`
	Ref                  string               `json:"$ref"`
	Defs                 map[string]*tsSchema `json:"$defs"`
	Properties           map[string]*tsSchema `json:"properties"`
	Required             []string             `json:"required"`
	AdditionalProperties json.RawMessage      `json:"additionalProperties"`
	Items                *tsSchema            `json:"items"`
	PrefixItems          []*tsSchema          `json:"prefixItems"`
	MinItems             int                  `json:"minItems"`
	MaxItems             int                  `json:"maxItems"`
	Const                json.RawMessage      `json:"const"`
	Enum                 []json.RawMessage    `json:"enum"`
	OneOf                []*tsSchema          `json:"oneOf"`
	AnyOf                []*tsSchema          `json:"anyOf"`
	AllOf                []*tsSchema          `json:"allOf"`
	Not                  *tsSchema            `json:"not"`
}

func (s *tsSchema) UnmarshalJSON(raw []byte) error {
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		s.Bool = &b
		return nil
	}
	type alias tsSchema
	return json.Unmarshal(raw, (*alias)(s))
}

func operationTypeScript(name string, out io.Writer) error {
	contract, err := describeOperation(name, false)
	if err != nil {
		return err
	}
	var file strings.Builder
	fmt.Fprintf(&file, "// PlanFi operation %s. Generated from the installed CLI.\n", name)
	file.WriteString("type Json = null | boolean | number | string | Json[] | { [key: string]: Json };\n")
	for _, part := range []struct {
		name string
		body schema
	}{{"Request", contract.Request}, {"Result", contract.Result}} {
		// Decode the actual wire schema, including the plan schema's custom types.
		root, err := decodeTSSchema(part.body)
		if err != nil {
			return err
		}
		resolveRef := func(key string) string { return part.name + key }
		for _, key := range slices.Sorted(maps.Keys(root.Defs)) {
			t, err := root.Defs[key].typeString(resolveRef)
			if err != nil {
				return err
			}
			fmt.Fprintf(&file, "type %s%s = %s;\n", part.name, key, t)
		}
		t, err := root.typeString(resolveRef)
		if err != nil {
			return err
		}
		fmt.Fprintf(&file, "export type %s = %s;\n", part.name, t)
	}
	file.WriteString("export type Response =\n  | { apiVersion: 1; ok: true; result: Result }\n  | { apiVersion: 1; ok: false; error: { code: string; message: string; path?: string; pointer?: string; source?: string; line?: number; column?: number } };\n")
	_, err = io.WriteString(out, file.String())
	return err
}

var reservedBundledTSNames = map[string]bool{
	"Json":                true,
	"PlanFiErrorResponse": true,
	"OperationResponse":   true,
	"OperationMap":        true,
	"OperationName":       true,
}

func operationTypePrefix(name string) string {
	var b strings.Builder
	upperNext := true
	for i := 0; i < len(name); i++ {
		c := name[i]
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

func decodeTSSchema(body schema) (tsSchema, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return tsSchema{}, err
	}
	var root tsSchema
	if err := json.Unmarshal(raw, &root); err != nil {
		return tsSchema{}, err
	}
	return root, nil
}

func collectTSSchemaRefs(s *tsSchema, refs map[string]bool) {
	if s == nil {
		return
	}
	if key, ok := strings.CutPrefix(s.Ref, "#/$defs/"); ok {
		refs[key] = true
	}
	for _, prop := range s.Properties {
		collectTSSchemaRefs(prop, refs)
	}
	collectTSSchemaRefs(s.Items, refs)
	for _, elem := range s.PrefixItems {
		collectTSSchemaRefs(elem, refs)
	}
	for _, option := range s.OneOf {
		collectTSSchemaRefs(option, refs)
	}
	for _, option := range s.AnyOf {
		collectTSSchemaRefs(option, refs)
	}
	for _, option := range s.AllOf {
		collectTSSchemaRefs(option, refs)
	}
	collectTSSchemaRefs(s.Not, refs)
	if len(s.AdditionalProperties) > 0 && string(s.AdditionalProperties) != "true" && string(s.AdditionalProperties) != "false" {
		var extras tsSchema
		if err := json.Unmarshal(s.AdditionalProperties, &extras); err == nil {
			collectTSSchemaRefs(&extras, refs)
		}
	}
}

func operationsTypeScript(domain string, out io.Writer) error {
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
			return fmt.Errorf("operation %q produced an empty TypeScript type prefix", op.Name)
		}
		if prev, exists := seenPrefixes[prefix]; exists {
			return fmt.Errorf("TypeScript type prefix collision %q between operations %q and %q", prefix, prev, op.Name)
		}
		seenPrefixes[prefix] = op.Name
		for _, suffix := range []string{"Request", "Result"} {
			typeName := prefix + suffix
			if reservedBundledTSNames[typeName] {
				return fmt.Errorf("operation %q TypeScript type %q collides with reserved identifier", op.Name, typeName)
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
		if defConflict[key] || reservedBundledTSNames[key] || emittedOpTypes[key] {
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

	var file strings.Builder
	if domain == "" {
		file.WriteString("// PlanFi operations (all). Generated from the installed CLI.\n")
	} else {
		fmt.Fprintf(&file, "// PlanFi operations (domain: %s). Generated from the installed CLI.\n", domain)
	}
	file.WriteString("type Json = null | boolean | number | string | Json[] | { [key: string]: Json };\n")
	file.WriteString("export type PlanFiErrorResponse = { code: string; message: string; path?: string; pointer?: string; source?: string; line?: number; column?: number };\n")
	file.WriteString("export type OperationResponse<TResult> =\n  | { apiVersion: 1; ok: true; result: TResult }\n  | { apiVersion: 1; ok: false; error: PlanFiErrorResponse };\n")

	sharedRef := func(key string) string { return key }
	for _, key := range slices.Sorted(maps.Keys(sharedDefs)) {
		body, err := defSample[key].typeString(sharedRef)
		if err != nil {
			return err
		}
		fmt.Fprintf(&file, "export type %s = %s;\n", key, body)
	}

	for _, op := range ops {
		for _, part := range []struct {
			name string
			root *tsSchema
		}{{"Request", &op.request}, {"Result", &op.result}} {
			resolveRef := func(key string) string {
				if sharedDefs[key] {
					return key
				}
				return op.prefix + part.name + key
			}
			for _, key := range slices.Sorted(maps.Keys(part.root.Defs)) {
				if sharedDefs[key] {
					continue
				}
				body, err := part.root.Defs[key].typeString(resolveRef)
				if err != nil {
					return err
				}
				fmt.Fprintf(&file, "type %s%s%s = %s;\n", op.prefix, part.name, key, body)
			}
			body, err := part.root.typeString(resolveRef)
			if err != nil {
				return err
			}
			fmt.Fprintf(&file, "export type %s%s = %s;\n", op.prefix, part.name, body)
		}
	}

	file.WriteString("export interface OperationMap {\n")
	for _, op := range ops {
		fmt.Fprintf(&file, "  %s: { request: %sRequest; result: %sResult };\n", strconv.Quote(op.name), op.prefix, op.prefix)
	}
	file.WriteString("}\n")
	file.WriteString("export type OperationName = keyof OperationMap;\n")

	_, err := io.WriteString(out, file.String())
	return err
}

func (s *tsSchema) typeString(resolveRef func(string) string) (string, error) {
	base, err := s.baseType(resolveRef)
	if err != nil {
		return "", err
	}
	var terms []string
	if base != "" {
		terms = append(terms, base)
	}
	for _, group := range []struct {
		options []*tsSchema
		join    string
	}{{s.OneOf, " | "}, {s.AnyOf, " | "}, {s.AllOf, " & "}} {
		if len(group.options) == 0 {
			continue
		}
		var types []string
		for _, option := range group.options {
			t, err := option.typeString(resolveRef)
			if err != nil {
				return "", err
			}
			types = append(types, t)
		}
		terms = append(terms, "("+strings.Join(types, group.join)+")")
	}
	if len(terms) == 0 {
		return "Json", nil
	}
	return strings.Join(terms, " & "), nil
}

func (s *tsSchema) isObjectRequiredExclusion() bool {
	return s != nil &&
		s.Not != nil &&
		len(s.Not.Required) > 0 &&
		s.Not.Bool == nil &&
		s.Not.Type == "" &&
		s.Not.Pattern == "" &&
		s.Not.Ref == "" &&
		s.Not.Const == nil &&
		s.Not.Enum == nil &&
		s.Not.Properties == nil &&
		len(s.Not.OneOf) == 0 &&
		len(s.Not.AnyOf) == 0 &&
		len(s.Not.AllOf) == 0 &&
		s.Not.Not == nil &&
		(s.Type == "object" || s.Properties != nil || len(s.Required) > 0)
}

func (s *tsSchema) baseType(resolveRef func(string) string) (string, error) {
	if s.Bool != nil {
		if *s.Bool {
			return "Json", nil
		}
		return "never", nil
	}
	if s.Ref != "" {
		if key, ok := strings.CutPrefix(s.Ref, "#/$defs/"); ok {
			return resolveRef(key), nil
		}
		return "", fmt.Errorf("unsupported TypeScript schema reference %q", s.Ref)
	}
	if s.Const != nil {
		return string(s.Const), nil
	}
	if s.Enum != nil {
		values := make([]string, len(s.Enum))
		for i, v := range s.Enum {
			values[i] = string(v)
		}
		return "(" + strings.Join(values, " | ") + ")", nil
	}
	if s.Not != nil {
		if s.Not.Type == "null" {
			return "Exclude<Json, null>", nil
		}
		// A negated string pattern is still a string. The JSON validator
		// checks exclusions such as zero or negative interest at runtime.
		if s.Not.Pattern != "" {
			return "string", nil
		}
		// Object-level mutual-exclusivity constraints (not: {required: [...]})
		// are validated at runtime and do not alter the structural object type.
		if !s.isObjectRequiredExclusion() {
			return "", fmt.Errorf("unsupported TypeScript schema exclusion")
		}
	}
	if s.Type == "object" || s.Properties != nil || len(s.Required) > 0 {
		return s.objectType(resolveRef)
	}
	switch s.Type {
	case "", "null", "boolean", "string", "number":
		return s.Type, nil
	case "integer":
		return "number", nil
	case "array":
		if len(s.PrefixItems) != 0 {
			if s.MinItems != len(s.PrefixItems) || s.MaxItems != len(s.PrefixItems) {
				return "", fmt.Errorf("unsupported variable-length TypeScript tuple")
			}
			fields := make([]string, len(s.PrefixItems))
			for i, elem := range s.PrefixItems {
				t, err := elem.typeString(resolveRef)
				if err != nil {
					return "", err
				}
				fields[i] = t
			}
			return "[" + strings.Join(fields, ", ") + "]", nil
		}
		item := "Json"
		if s.Items != nil {
			t, err := s.Items.typeString(resolveRef)
			if err != nil {
				return "", err
			}
			item = t
		}
		return "Array<" + item + ">", nil
	default:
		return "", fmt.Errorf("unsupported TypeScript schema type %q", s.Type)
	}
}

func (s *tsSchema) objectType(resolveRef func(string) string) (string, error) {
	var fields []string
	for _, key := range slices.Sorted(maps.Keys(s.Properties)) {
		t, err := s.Properties[key].typeString(resolveRef)
		if err != nil {
			return "", err
		}
		name := strconv.Quote(key)
		if !slices.Contains(s.Required, key) {
			name += "?"
		}
		fields = append(fields, name+": "+t)
	}
	for _, key := range s.Required {
		if _, exists := s.Properties[key]; !exists {
			fields = append(fields, strconv.Quote(key)+": ({} | null)")
		}
	}
	switch string(s.AdditionalProperties) {
	case "false":
		if len(fields) == 0 {
			return "Record<string, never>", nil
		}
	case "", "true":
		// Open constraints inside an intersection are deliberately structural.
		if len(fields) == 0 {
			return "Record<string, Json>", nil
		}
	default:
		var extras tsSchema
		if err := json.Unmarshal(s.AdditionalProperties, &extras); err != nil {
			return "", err
		}
		t, err := extras.typeString(resolveRef)
		if err != nil {
			return "", err
		}
		fields = append(fields, "[key: string]: "+t)
	}
	return "{ " + strings.Join(fields, "; ") + " }", nil
}
