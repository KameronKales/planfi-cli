package validation

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// InputField describes an editable path. Array paths use index 0 as an example.
type InputField struct {
	Path, Type, Presence, Example string
}

func FieldGuide(name, search string, example any) ([]InputField, error) {
	id, ok := schemas.Names[name]
	if !ok {
		return nil, fmt.Errorf("unknown input schema %q; use planfi invest calculators to see calculator names", name)
	}
	query := strings.ToLower(strings.TrimSpace(search))
	var rows []InputField
	var walk func(int, string, any)
	walk = func(id int, path string, ex any) {
		node := schemas.Nodes[id]
		presence := "required"
		nullable := false
		for node.Kind == "default" || node.Kind == "optional" || node.Kind == "nullable" {
			switch node.Kind {
			case "optional":
				if presence == "required" {
					presence = "optional"
				}
			case "nullable":
				nullable = true
			case "default":
				switch {
				case node.IDPrefix != "":
					presence = "generated"
				case node.Default == nil:
					presence = "default null"
				default:
					encoded, _ := json.Marshal(node.Default)
					presence = "has default"
					if len(encoded) <= 32 {
						presence = "default " + string(encoded)
					}
				}
			}
			node = schemas.Nodes[node.Inner]
		}
		if path != "" && (query == "" || strings.Contains(strings.ToLower(path), query)) {
			kind := node.Kind
			switch node.Kind {
			case "enum", "literal":
				values := make([]string, 0, len(node.Values))
				for _, v := range node.Values {
					b, _ := json.Marshal(v)
					values = append(values, string(b))
				}
				kind = strings.Join(values, " | ")
			case "number":
				for _, c := range node.Checks {
					if c.Kind == "number_format" {
						kind = "integer"
					}
				}
			case "union":
				kind = "alternatives"
			}
			if nullable {
				kind += " or null"
			}
			sample := ""
			switch ex.(type) {
			case nil, []any, map[string]any:
			default:
				b, _ := json.Marshal(ex)
				sample = string(b)
			}
			row := InputField{path, kind, presence, sample}
			if !slices.Contains(rows, row) {
				rows = append(rows, row)
			}
		}
		if path != "" && query == "" {
			return
		}
		switch node.Kind {
		case "object":
			obj, _ := ex.(map[string]any)
			for _, f := range node.Fields {
				walk(f.Schema, childPath(path, f.Name), obj[f.Name])
			}
		case "array", "tuple":
			array, _ := ex.([]any)
			ids := node.Children
			if node.Kind == "array" {
				ids = []int{node.Inner}
			}
			for i, child := range ids {
				var elem any
				if i < len(array) {
					elem = array[i]
				}
				walk(child, childPath(path, strconv.Itoa(i)), elem)
			}
		case "union":
			for _, child := range node.Children {
				walk(child, path, ex)
			}
		}
	}
	walk(id, "", example)
	slices.SortStableFunc(rows, func(a, b InputField) int { return strings.Compare(a.Path, b.Path) })
	return rows, nil
}
