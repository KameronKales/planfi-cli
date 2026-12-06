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
		raw, err := json.Marshal(part.body)
		if err != nil {
			return err
		}
		var root tsSchema
		if err := json.Unmarshal(raw, &root); err != nil {
			return err
		}
		for _, key := range slices.Sorted(maps.Keys(root.Defs)) {
			t, err := root.Defs[key].typeString(part.name)
			if err != nil {
				return err
			}
			fmt.Fprintf(&file, "type %s%s = %s;\n", part.name, key, t)
		}
		t, err := root.typeString(part.name)
		if err != nil {
			return err
		}
		fmt.Fprintf(&file, "export type %s = %s;\n", part.name, t)
	}
	file.WriteString("export type Response =\n  | { apiVersion: 1; ok: true; result: Result }\n  | { apiVersion: 1; ok: false; error: { code: string; message: string; path?: string; pointer?: string; source?: string; line?: number; column?: number } };\n")
	_, err = io.WriteString(out, file.String())
	return err
}

func (s *tsSchema) typeString(prefix string) (string, error) {
	base, err := s.baseType(prefix)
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
			t, err := option.typeString(prefix)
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

func (s *tsSchema) baseType(prefix string) (string, error) {
	if s.Bool != nil {
		if *s.Bool {
			return "Json", nil
		}
		return "never", nil
	}
	if s.Ref != "" {
		if key, ok := strings.CutPrefix(s.Ref, "#/$defs/"); ok {
			return prefix + key, nil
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
		return "", fmt.Errorf("unsupported TypeScript schema exclusion")
	}
	if s.Type == "object" || s.Properties != nil || len(s.Required) > 0 {
		return s.objectType(prefix)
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
				t, err := elem.typeString(prefix)
				if err != nil {
					return "", err
				}
				fields[i] = t
			}
			return "[" + strings.Join(fields, ", ") + "]", nil
		}
		item := "Json"
		if s.Items != nil {
			t, err := s.Items.typeString(prefix)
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

func (s *tsSchema) objectType(prefix string) (string, error) {
	var fields []string
	for _, key := range slices.Sorted(maps.Keys(s.Properties)) {
		t, err := s.Properties[key].typeString(prefix)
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
		t, err := extras.typeString(prefix)
		if err != nil {
			return "", err
		}
		fields = append(fields, "[key: string]: "+t)
	}
	return "{ " + strings.Join(fields, "; ") + " }", nil
}
