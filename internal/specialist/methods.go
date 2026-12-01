package specialist

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/jsmath"
)

type date struct {
	ms   float64
	zone *time.Location
}

func call(f value, args ...value) value {
	a := argument(args, 0)
	if fn, ok := f.(func(...value) value); ok {
		return fn(args...)
	}
	switch f {
	case builtin("parseFloat"):
		return parseFloatValue(a)
	case builtin("Number"):
		return number(a)
	case builtin("String"):
		return text(a)
	case builtin("Boolean"):
		return truth(a)
	case builtin("isNaN"):
		return math.IsNaN(number(a))
	}
	panic(failure{fmt.Sprintf("unsupported function %v", f)})
}

func dateMilliseconds(v value) float64 {
	if s, ok := v.(string); ok {
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02", "2006-01", "2006"} {
			if d, e := time.Parse(layout, s); e == nil {
				return float64(d.UnixMilli())
			}
		}
		return math.NaN()
	}
	return number(v)
}
func construct(name string, args ...value) value {
	a := argument(args, 0)
	switch name {
	case "Date":
		if len(args) == 0 {
			return date{float64(time.Now().UnixMilli()), time.Local}
		}
		return date{dateMilliseconds(a), time.Local}
	case "Map", "Set", "LRUCache":
		c := &collection{values: make(map[value]value), isSet: name == "Set"}
		if name == "LRUCache" {
			c.limit = int(number(a))
			return c
		}
		for _, v := range elements(a) {
			if c.isSet {
				c.put(v, v)
			} else {
				c.put(get(v, 0), get(v, 1))
			}
		}
		return c
	}
	panic(failure{"unsupported constructor " + name})
}
func (c *collection) put(k, v value) {
	if _, exists := c.values[k]; !exists {
		c.keys = append(c.keys, k)
	}
	c.values[k] = v
	if c.limit > 0 && len(c.keys) > c.limit {
		c.remove(c.keys[0])
	}
}
func (c *collection) remove(k value) bool {
	if _, exists := c.values[k]; !exists {
		return false
	}
	delete(c.values, k)
	for i, x := range c.keys {
		if equal(x, k) {
			c.keys = append(c.keys[:i], c.keys[i+1:]...)
			break
		}
	}
	return true
}

// ECMA-262 toFixed chooses the larger integer on an exact decimal tie.
// Round the exact binary fraction before inserting the decimal point.
func fixed(x float64, digits int) string {
	if digits < 0 || digits > 100 {
		panic(failure{"toFixed digits out of range"})
	}
	if math.IsInf(x, 0) || math.IsNaN(x) || math.Abs(x) >= 1e21 {
		return numberString(x)
	}
	sign := ""
	if x < 0 {
		sign = "-"
		x = -x
	}
	r := new(big.Rat).SetFloat64(x)
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil)
	numerator := new(big.Int).Mul(r.Num(), scale)
	n, rem := new(big.Int), new(big.Int)
	n.QuoRem(numerator, r.Denom(), rem)
	if rem.Lsh(rem, 1).Cmp(r.Denom()) >= 0 {
		n.Add(n, big.NewInt(1))
	}
	s := n.String()
	if digits == 0 {
		return sign + s
	}
	if len(s) <= digits {
		s = strings.Repeat("0", digits+1-len(s)) + s
	}
	return sign + s[:len(s)-digits] + "." + s[len(s)-digits:]
}
func grouped(s string) string {
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign = "-"
		s = s[1:]
	}
	integer, frac, has := strings.Cut(s, ".")
	for i := len(integer) - 3; i > 0; i -= 3 {
		integer = integer[:i] + "," + integer[i:]
	}
	if has {
		integer += "." + frac
	}
	return sign + integer
}
func localeNumber(x float64) string {
	if math.IsInf(x, 1) {
		return "∞"
	}
	if math.IsInf(x, -1) {
		return "-∞"
	}
	if math.IsNaN(x) {
		return "NaN"
	}
	s := strings.TrimRight(strings.TrimRight(fixed(x, 3), "0"), ".")
	return grouped(s)
}
func jsRound(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) || x == 0 {
		return x
	}
	f := math.Floor(x)
	if x-f >= .5 {
		f++
	}
	if f == 0 && x < 0 {
		return math.Copysign(0, -1)
	}
	return f
}
func sliceBounds(n int, args []value) (int, int) {
	bound := func(v value, d int) int {
		if isUndefined(v) {
			return d
		}
		i := int(number(v))
		if i < 0 {
			i += n
		}
		return max(0, min(n, i))
	}
	lo := bound(argument(args, 0), 0)
	return lo, max(lo, bound(argument(args, 1), n))
}

func method(recv value, name string, args ...value) value {
	if nullish(recv) {
		return readProperty(recv, name)
	}
	a, b := argument(args, 0), argument(args, 1)
	switch v := recv.(type) {
	case builtin:
		switch string(v) + "." + name {
		case "Math.max":
			x := math.Inf(-1)
			for _, v := range args {
				x = math.Max(x, number(v))
			}
			return x
		case "Math.min":
			x := math.Inf(1)
			for _, v := range args {
				x = math.Min(x, number(v))
			}
			return x
		case "Math.abs":
			return math.Abs(number(a))
		case "Math.floor":
			return math.Floor(number(a))
		case "Math.ceil":
			return math.Ceil(number(a))
		case "Math.round":
			return jsRound(number(a))
		case "Math.log":
			return math.Log(number(a))
		case "Math.sqrt":
			return math.Sqrt(number(a))
		case "Math.pow":
			return jsmath.Pow(number(a), number(b))
		case "Number.isFinite":
			n, ok := a.(float64)
			return ok && !math.IsNaN(n) && !math.IsInf(n, 0)
		case "Number.isNaN":
			n, ok := a.(float64)
			return ok && math.IsNaN(n)
		case "Date.now":
			return float64(time.Now().UnixMilli())
		case "Date.parse":
			return dateMilliseconds(a)
		case "Object.keys":
			o := arrayOf()
			for _, k := range keys(a) {
				o.items = append(o.items, k)
			}
			return o
		case "Array.isArray":
			_, ok := a.(*array)
			return ok
		case "Array.from":
			out := arrayOf()
			for i, v := range elements(a) {
				if !isUndefined(b) {
					v = call(b, v, float64(i))
				}
				out.items = append(out.items, v)
			}
			return out
		case "JSON.stringify":
			buf, e := json.Marshal(plain(a))
			if e != nil {
				panic(failure{e.Error()})
			}
			return string(buf)
		}
	case *collection:
		switch name {
		case "clear":
			clear(v.values)
			v.keys = nil
			return undefined

		case "has":
			_, ok := v.values[a]
			return ok
		case "get":
			x, ok := v.values[a]
			if !ok {
				return undefined
			}
			return x
		case "add":
			v.put(a, a)
			return v
		case "set":
			v.put(a, b)
			return v
		case "delete":
			return v.remove(a)
		case "keys":
			return &iterator{items: v.keys}
		}
	case *iterator:
		if name == "next" {
			if v.next >= len(v.items) {
				return objectOf(entry{"done", true})
			}
			out := v.items[v.next]
			v.next++
			return objectOf(entry{"done", false}, entry{"value", out})
		}
	case *array:
		switch name {
		case "push":
			v.items = append(v.items, args...)
			return float64(len(v.items))
		case "slice":
			lo, hi := sliceBounds(len(v.items), args)
			return arrayOf(v.items[lo:hi]...)
		case "sort":
			sort.SliceStable(v.items, func(i, j int) bool {
				if isUndefined(a) {
					return text(v.items[i]) < text(v.items[j])
				}
				return number(call(a, v.items[i], v.items[j])) < 0
			})
			return v
		case "includes":
			for _, e := range v.items {
				if equal(e, a) {
					return true
				}
			}
			return false
		case "reduce":
			i := 0
			acc := b
			if len(args) < 2 {
				if len(v.items) == 0 {
					panic(failure{"empty array reduce"})
				}
				i = 1
				acc = v.items[0]
			}
			for ; i < len(v.items); i++ {
				acc = call(a, acc, v.items[i], float64(i), v)
			}
			return acc
		case "join":
			sep := ","
			if len(args) > 0 {
				sep = text(a)
			}
			items := make([]string, len(v.items))
			for i, e := range v.items {
				if !nullish(e) {
					items[i] = text(e)
				}
			}
			return strings.Join(items, sep)
		case "map", "filter", "some", "find", "findIndex":
			out := arrayOf()
			for i, e := range v.items {
				x := call(a, e, float64(i), v)
				switch name {
				case "map":
					out.items = append(out.items, x)
				case "filter":
					if truth(x) {
						out.items = append(out.items, e)
					}
				case "some":
					if truth(x) {
						return true
					}
				case "find":
					if truth(x) {
						return e
					}
				case "findIndex":
					if truth(x) {
						return float64(i)
					}
				}
			}
			switch name {
			case "some":
				return false
			case "find":
				return undefined
			case "findIndex":
				return float64(-1)
			}
			return out
		}
	case date:
		t := time.UnixMilli(int64(v.ms)).UTC()
		switch name {
		case "getTime":
			return v.ms
		case "getFullYear":
			return float64(t.In(v.zone).Year())
		case "toISOString":
			if math.IsNaN(v.ms) {
				panic(failure{"Invalid time value"})
			}
			return t.Format("2006-01-02T15:04:05.000Z")
		}
	case string:
		switch name {
		case "slice":
			s := []rune(v)
			lo, hi := sliceBounds(len(s), args)
			return string(s[lo:hi])
		case "includes":
			return strings.Contains(v, text(a))
		case "toUpperCase":
			return strings.ToUpper(v)
		case "replace":
			if r, ok := a.(regex); ok {
				raw := string(r)
				end := strings.LastIndex(raw, "/")
				return regexp.MustCompile(raw[1:end]).ReplaceAllString(v, text(b))
			}
			return strings.Replace(v, text(a), text(b), 1)
		}
	case float64, int:
		switch name {
		case "toFixed":
			digits := 0
			if len(args) > 0 {
				digits = int(number(a))
			}
			return fixed(number(v), digits)
		case "toLocaleString":
			return localeNumber(number(v))
		}
	case *object:
		if f := get(v, name); !isUndefined(f) {
			return call(f, args...)
		}
	}
	if nullish(recv) {
		return undefined
	}
	if out, ok := routineMethod(recv, name, args); ok {
		return out
	}
	panic(failure{fmt.Sprintf("unsupported method %T.%s", recv, name)})
}

var _ = strconv.IntSize
