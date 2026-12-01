package specialist

import (
	"fmt"
	"github.com/KameronKales/planfi-cli/internal/validation"
	"github.com/KameronKales/planfi-cli/quotes"
)

func parseSchema(name string, v value, safe bool) value {
	normalized, e := validation.Normalize(name, plain(v))
	if e != nil {
		if safe {
			return objectOf(entry{"success", false}, entry{"error", objectOf(entry{"message", e.Error()})})
		}
		panic(failure{e.Error()})
	}
	result := fromPlain(normalized)
	if safe {
		return objectOf(entry{"success", true}, entry{"data", result})
	}
	return result
}

// Calculate accepts a normalized JSON value and returns a JSON-compatible result.
func Calculate(name string, input any) (any, error) {
	return CalculateWithMarket(name, input, MarketData{}, false)
}
func CalculateWithMarket(name string, input any, market MarketData, enteredSalary bool) (result any, err error) {
	defer recoverFailure(&err)
	ctx := newEvaluation(withMarket(market))
	ctx.enteredSalary = enteredSalary
	fn := ctx.calculator(name)
	if fn == nil {
		return nil, fmt.Errorf("unknown specialist calculator %q", name)
	}
	return plain(fn(fromPlain(input))), nil
}

func recoverFailure(err *error) {
	if r := recover(); r != nil {
		if stopped, ok := r.(canceledCalculation); ok {
			*err = stopped.err
			return
		}
		if inputErr, ok := r.(*validation.Error); ok {
			*err = inputErr
			return
		}
		if m, ok := r.(*quotes.MarketDataError); ok {
			*err = m
			return
		}
		if f, ok := r.(failure); ok {
			*err = fmt.Errorf("%s", f.message)
			return
		}
		panic(r)
	}
}

// RoutineNames returns the stable module-qualified names of standalone UI calculations.
func RoutineNames() []string { return append([]string(nil), routineNames...) }

// Routine keeps the positional arguments, optional results and defaults of the original function.
func Routine(name string, args []any, market MarketData, enteredSalary bool) (result any, err error) {
	defer recoverFailure(&err)
	ctx := newEvaluation(withMarket(market))
	ctx.enteredSalary = enteredSalary
	fn := ctx.routine(name)
	if fn == nil {
		return nil, fmt.Errorf("unknown financial routine %q", name)
	}
	values := make([]value, len(args))
	for i, a := range args {
		values[i] = fromPlain(a)
	}
	return plain(fn(values...)), nil
}
