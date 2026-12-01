package specialist

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func omitFields(v value, excluded ...string) *object {
	o := objectOf()
	for _, k := range keys(v) {
		skip := false
		for _, x := range excluded {
			if x == k {
				skip = true
				break
			}
		}
		if !skip {
			set(o, k, get(v, k))
		}
	}
	return o
}

var decimalPrefix = regexp.MustCompile(`^[+-]?(?:Infinity|(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?)`)

func parseFloatValue(v value) value {
	s := decimalPrefix.FindString(strings.TrimSpace(text(v)))
	if s == "Infinity" || s == "+Infinity" {
		return math.Inf(1)
	}
	if s == "-Infinity" {
		return math.Inf(-1)
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil && s == "" {
		return math.NaN()
	}
	return n
}
func (e environment) date(args ...value) value {
	zone := time.Local
	if !e.AsOf.IsZero() {
		zone = time.UTC
	}
	if len(args) == 0 {
		return date{number(e.now()), zone}
	}
	if len(args) == 1 {
		return date{dateMilliseconds(args[0]), zone}
	}
	vals := []int{0, 0, 1, 0, 0, 0, 0}
	for i, v := range args {
		if i >= len(vals) {
			break
		}
		n := number(v)
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return date{math.NaN(), zone}
		}
		vals[i] = int(n)
	}
	if vals[0] >= 0 && vals[0] <= 99 {
		vals[0] += 1900
	}
	return date{float64(time.Date(vals[0], time.Month(vals[1]+1), vals[2], vals[3], vals[4], vals[5], vals[6]*int(time.Millisecond), zone).UnixMilli()), zone}
}

func routineMethod(recv value, name string, args []value) (value, bool) {
	a := argument(args, 0)
	switch v := recv.(type) {
	case builtin:
		if v == "JSON" && name == "parse" {
			var parsed any
			if err := json.Unmarshal([]byte(text(a)), &parsed); err != nil {
				panic(failure{err.Error()})
			}
			return fromPlain(parsed), true
		}
		if v == "Object" && name == "values" {
			out := arrayOf()
			for _, k := range keys(a) {
				out.items = append(out.items, get(a, k))
			}
			return out, true
		}
	case *array:
		switch name {
		case "pop":
			n := len(v.items)
			if n == 0 {
				return undefined, true
			}
			item := v.items[n-1]
			v.items = v.items[:n-1]
			return item, true
		case "flatMap":
			out := arrayOf()
			for i, x := range v.items {
				mapped := call(a, x, float64(i), v)
				if arr, ok := mapped.(*array); ok {
					out.items = append(out.items, arr.items...)
				} else {
					out.items = append(out.items, mapped)
				}
			}
			return out, true
		}
	case date:
		if math.IsNaN(v.ms) {
			return math.NaN(), true
		}
		d := time.UnixMilli(int64(v.ms)).In(v.zone)
		switch name {
		case "getMonth":
			return float64(d.Month() - 1), true
		case "getDate":
			return float64(d.Day()), true
		}
	case string:
		switch name {
		case "trim":
			return strings.TrimSpace(v), true
		case "endsWith":
			return strings.HasSuffix(v, text(a)), true
		case "toLowerCase":
			return strings.ToLower(v), true
		case "split":
			out := arrayOf()
			for _, s := range strings.Split(v, text(a)) {
				out.items = append(out.items, s)
			}
			return out, true
		}
	}
	return nil, false
}
