// Package specialist contains compiled Go implementations of the household financial calculators.
package specialist

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/jsmath"
)

// JavaScript distinguishes a missing property (omitted by JSON.stringify)
// from an explicit null. Preserve that distinction through calculation.
type value = any
type missing struct{}

var undefined = missing{}
var positiveInfinity = math.Inf(1)
var notANumber = math.NaN()

type failure struct{ message string }
type object struct {
	fields map[string]value
	keys   []string
}
type array struct{ items []value }
type entry struct{ key, val value }
type spread struct{ val value }
type builtin string
type regex string
type collection struct {
	keys   []value
	values map[value]value
	isSet  bool
	limit  int
}
type iterator struct {
	items []value
	next  int
}

func argument(args []value, i int) value {
	if i >= 0 && i < len(args) {
		return args[i]
	}
	return undefined
}
func isUndefined(v value) bool { _, ok := v.(missing); return ok }
func nullish(v value) bool     { return v == nil || isUndefined(v) }
func defaultValue(v value, other func() value) value {
	if isUndefined(v) {
		return other()
	}
	return v
}
func coalesce(v value, other func() value) value {
	if nullish(v) {
		return other()
	}
	return v
}
func and(v value, other func() value) value {
	if truth(v) {
		return other()
	}
	return v
}
func or(v value, other func() value) value {
	if truth(v) {
		return v
	}
	return other()
}
func discard(v value) value { return undefined }
func typeof(v value) string {
	switch v.(type) {
	case missing:
		return "undefined"
	case bool:
		return "boolean"
	case string:
		return "string"
	case int, float64:
		return "number"
	case func(...value) value:
		return "function"
	}
	return "object"
}
func truth(v value) bool {
	switch x := v.(type) {
	case nil, missing:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case int:
		return x != 0
	case float64:
		return x != 0 && !math.IsNaN(x)
	}
	return true
}
func number(v value) float64 {
	switch x := v.(type) {
	case date:
		return x.ms
	case nil:
		return 0
	case bool:
		if x {
			return 1
		}
		return 0
	case float64:
		return x
	case int:
		return float64(x)
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0
		}
		f, e := strconv.ParseFloat(s, 64)
		if e == nil {
			return f
		}
	case *array:
		return number(text(x))
	}
	return math.NaN()
}
func numberString(f float64) string {
	if math.IsNaN(f) {
		return "NaN"
	}
	if math.IsInf(f, 1) {
		return "Infinity"
	}
	if math.IsInf(f, -1) {
		return "-Infinity"
	}
	if f == 0 {
		return "0"
	}
	b, _ := json.Marshal(f)
	return string(b)
}
func text(v value) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return numberString(x)
	case int:
		return strconv.Itoa(x)
	case bool:
		return strconv.FormatBool(x)
	case nil:
		return "null"
	case missing:
		return "undefined"
	case *array:
		parts := make([]string, len(x.items))
		for i, e := range x.items {
			if !nullish(e) {
				parts[i] = text(e)
			}
		}
		return strings.Join(parts, ",")
	case builtin:
		return string(x)
	default:
		return "[object Object]"
	}
}
func concat(values ...value) string {
	var s strings.Builder
	for _, v := range values {
		s.WriteString(text(v))
	}
	return s.String()
}
func add(a, b value) value {
	if _, ok := a.(string); ok {
		return text(a) + text(b)
	}
	if _, ok := b.(string); ok {
		return text(a) + text(b)
	}
	return number(a) + number(b)
}
func mul(a, b value) float64    { return jsmath.Mul(number(a), number(b)) }
func div(a, b value) float64    { return number(a) / number(b) }
func sub(a, b value) float64    { return number(a) - number(b) }
func modulo(a, b value) float64 { return math.Mod(number(a), number(b)) }
func power(a, b value) float64  { return jsmath.Pow(number(a), number(b)) }
func equal(a, b value) bool {
	if typeof(a) != typeof(b) {
		return false
	}
	if typeof(a) == "number" {
		return number(a) == number(b)
	}
	if reflect.TypeOf(a) != nil && !reflect.TypeOf(a).Comparable() {
		return false
	}
	return a == b
}

// looseEqual is used by TypeScript's == and != operators, most commonly the
// null check that deliberately matches both null and an absent property.
func looseEqual(a, b value) bool {
	if nullish(a) || nullish(b) {
		return nullish(a) && nullish(b)
	}
	if typeof(a) == typeof(b) {
		return equal(a, b)
	}
	if typeof(a) == "boolean" {
		return looseEqual(number(a), b)
	}
	if typeof(b) == "boolean" {
		return looseEqual(a, number(b))
	}
	if typeof(a) == "number" && typeof(b) == "string" || typeof(a) == "string" && typeof(b) == "number" {
		return number(a) == number(b)
	}
	if typeof(a) == "object" && (typeof(b) == "string" || typeof(b) == "number") {
		return looseEqual(text(a), b)
	}
	if typeof(b) == "object" && (typeof(a) == "string" || typeof(a) == "number") {
		return looseEqual(a, text(b))
	}
	return false
}

func less(a, b value) bool {
	if x, ok := a.(string); ok {
		if y, ok := b.(string); ok {
			return x < y
		}
	}
	return number(a) < number(b)
}
func greater(a, b value) bool { return less(b, a) }
func lessEqual(a, b value) bool {
	if x, ok := a.(string); ok {
		if y, ok := b.(string); ok {
			return x <= y
		}
	}
	return number(a) <= number(b)
}
func greaterEqual(a, b value) bool  { return lessEqual(b, a) }
func bitOr(a, b value) float64      { return float64(int32(number(a)) | int32(number(b))) }
func bitAnd(a, b value) float64     { return float64(int32(number(a)) & int32(number(b))) }
func shiftLeft(a, b value) float64  { return float64(int32(number(a)) << uint32(int64(number(b))&31)) }
func shiftRight(a, b value) float64 { return float64(int32(number(a)) >> uint32(int64(number(b))&31)) }
func arrayOf(items ...value) *array {
	a := &array{items: make([]value, 0, len(items))}
	for _, v := range items {
		if s, ok := v.(spread); ok {
			a.items = append(a.items, elements(s.val)...)
		} else {
			a.items = append(a.items, v)
		}
	}
	return a
}
func objectOf(props ...value) *object {
	o := &object{fields: make(map[string]value, len(props))}
	for _, p := range props {
		switch x := p.(type) {
		case entry:
			set(o, x.key, x.val)
		case spread:
			for _, k := range keys(x.val) {
				set(o, k, get(x.val, k))
			}
		}
	}
	return o
}
func elements(v value) []value {
	switch x := v.(type) {
	case *array:
		return x.items
	case *collection:
		if x.isSet {
			return x.keys
		}
		r := make([]value, 0, len(x.keys))
		for _, k := range x.keys {
			r = append(r, arrayOf(k, x.values[k]))
		}
		return r
	case string:
		var r []value
		for _, c := range x {
			r = append(r, string(c))
		}
		return r
	case *object:
		if l := get(x, "length"); !isUndefined(l) {
			n := int(number(l))
			if n < 0 || n > 1<<20 {
				panic(failure{"invalid array length"})
			}
			out := make([]value, n)
			for i := range out {
				out[i] = get(x, i)
			}
			return out
		}
	}
	if nullish(v) {
		return nil
	}
	panic(failure{fmt.Sprintf("expected array, got %T", v)})
}
func index(k value) (int, bool) { i, e := strconv.Atoi(text(k)); return i, e == nil && i >= 0 }

// readProperty models a source-level member read. The runtime's get helper
// also serves internal lookups where a missing value is the expected result.
func readProperty(obj, key value) value {
	if nullish(obj) {
		panic(failure{"Cannot read properties of " + text(obj) + " (reading '" + text(key) + "')"})
	}
	return get(obj, key)
}

func optionalValue(obj value, rest func(value) value) value {
	if nullish(obj) {
		return undefined
	}
	return rest(obj)
}

func get(obj, k value) value {
	switch x := obj.(type) {
	case *object:
		if v, ok := x.fields[text(k)]; ok {
			return v
		}
	case *array:
		if k == "length" {
			return float64(len(x.items))
		}
		if i, ok := index(k); ok && i < len(x.items) {
			return x.items[i]
		}
	case string:
		if k == "toUpperCase" {
			return func(args ...value) value { return strings.ToUpper(x) }
		}
		if k == "length" {
			return float64(len([]rune(x)))
		}
	case *collection:
		if k == "size" {
			return float64(len(x.keys))
		}
	case builtin:
		switch string(x) + "." + text(k) {
		case "Number.MAX_SAFE_INTEGER":
			return float64(9007199254740991)
		case "Number.POSITIVE_INFINITY":
			return positiveInfinity
		case "Number.NEGATIVE_INFINITY":
			return math.Inf(-1)
		case "Math.floor":
			return func(args ...value) value { return method(x, "floor", args...) }
		case "Math.PI":
			return math.Pi
		}
	}
	return undefined
}
func set(obj, k, v value) {
	switch x := obj.(type) {
	case *object:
		key := text(k)
		if _, ok := x.fields[key]; !ok {
			x.keys = append(x.keys, key)
		}
		x.fields[key] = v
	case *array:
		if i, ok := index(k); ok {
			for len(x.items) <= i {
				x.items = append(x.items, undefined)
			}
			x.items[i] = v
			return
		}
		panic(failure{"invalid array index"})
	default:
		panic(failure{fmt.Sprintf("cannot set %s on %T", text(k), obj)})
	}
}
func hasKey(k, obj value) bool {
	switch o := obj.(type) {
	case *object:
		_, ok := o.fields[text(k)]
		return ok
	default:
		return !isUndefined(get(obj, k))
	}
}
func keys(obj value) []string {
	switch o := obj.(type) {
	case *object:
		// Property enumeration visits canonical array indices before string keys.
		result := append([]string(nil), o.keys...)
		arrayIndex := func(s string) uint64 {
			n, e := strconv.ParseUint(s, 10, 32)
			if e != nil || strconv.FormatUint(n, 10) != s || n >= 4294967295 {
				return 1 << 32
			}
			return n
		}
		sort.SliceStable(result, func(i, j int) bool { return arrayIndex(result[i]) < arrayIndex(result[j]) })
		return result
	case *array:
		out := make([]string, len(o.items))
		for i := range out {
			out[i] = strconv.Itoa(i)
		}
		return out
	}
	return nil
}
func fromPlain(x any) value {
	switch v := x.(type) {
	case map[string]any:
		ks := make([]string, 0, len(v))
		for k := range v {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		o := objectOf()
		for _, k := range ks {
			set(o, k, fromPlain(v[k]))
		}
		return o
	case []any:
		a := arrayOf()
		for _, e := range v {
			a.items = append(a.items, fromPlain(e))
		}
		return a
	case json.Number:
		n, _ := v.Float64()
		return n
	default:
		return v
	}
}
func plain(v value) any {
	switch x := v.(type) {
	case *object:
		o := make(map[string]any, len(x.fields))
		for k, w := range x.fields {
			if !isUndefined(w) {
				o[k] = plain(w)
			}
		}
		return o
	case *array:
		a := make([]any, len(x.items))
		for i, w := range x.items {
			a[i] = plain(w)
		}
		return a
	case missing:
		return nil
	case float64:
		if math.IsInf(x, 0) || math.IsNaN(x) {
			return nil
		}
		return x
	default:
		return x
	}
}
