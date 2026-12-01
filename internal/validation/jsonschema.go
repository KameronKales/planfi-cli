package validation

import (
	"fmt"
)

// JSONSchema describes the validation graph as JSON Schema. At each node of an
// embedded Invest plan, adapt may replace the engine scalar with its public type.
func JSONSchema(name string, adapt func(string, map[string]any) map[string]any) (map[string]any, error) {
	root, ok := schemas.Names[name]
	if !ok {
		return nil, fmt.Errorf("unknown input schema %q", name)
	}
	var walk func(int, string, bool) map[string]any
	walk = func(id int, path string, plan bool) map[string]any {
		if id == schemas.Names["NetWorthInputSchema"] {
			plan = true
			path = ""
		}
		n := schemas.Nodes[id]
		out := map[string]any{}
		switch n.Kind {
		case "optional", "default", "nullable":
			return walk(n.Inner, path, plan)
		case "object":
			props := map[string]any{}
			var required []string
			for _, f := range n.Fields {
				props[f.Name] = walk(f.Schema, childPath(path, f.Name), plan)
				kind := schemas.Nodes[f.Schema].Kind
				if kind != "optional" && kind != "default" {
					required = append(required, f.Name)
				}
			}
			out["type"] = "object"
			out["properties"] = props
			out["additionalProperties"] = false
			if len(required) > 0 {
				out["required"] = required
			}
		case "array":
			out["type"] = "array"
			out["items"] = walk(n.Inner, path+"[]", plan)
		case "tuple":
			var items []map[string]any
			for _, c := range n.Children {
				items = append(items, walk(c, path+"[]", plan))
			}
			out["type"] = "array"
			out["prefixItems"] = items
			out["minItems"] = len(items)
			out["maxItems"] = len(items)
		case "union":
			var cases []map[string]any
			for _, c := range n.Children {
				cases = append(cases, walk(c, path, plan))
			}
			out["anyOf"] = cases
		case "enum", "literal":
			out["enum"] = n.Values
		default:
			out["type"] = n.Kind
		}
		for _, c := range n.Checks {
			switch c.Kind {
			case "number_format":
				out["type"] = "integer"
			case "greater_than":
				if c.Inclusive {
					out["minimum"] = c.Value
				} else {
					out["exclusiveMinimum"] = c.Value
				}
			case "less_than":
				if c.Inclusive {
					out["maximum"] = c.Value
				} else {
					out["exclusiveMaximum"] = c.Value
				}
			case "min_length", "max_length", "length_equals":
				minimum, maximum := "minLength", "maxLength"
				if n.Kind == "array" {
					minimum, maximum = "minItems", "maxItems"
				}
				if c.Kind != "max_length" {
					out[minimum] = c.Value
				}
				if c.Kind != "min_length" {
					out[maximum] = c.Value
				}
			}
		}
		if plan {
			return adapt(path, out)
		}
		return out
	}
	result := walk(root, "", false)
	result["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	return result, nil
}
