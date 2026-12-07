// Package specialist contains the Go implementations of PlanFi's specialist calculations.
package specialist

import (
	"context"
	"errors"
	"fmt"
	"github.com/KameronKales/planfi-cli/internal/jsmath"
	"github.com/KameronKales/planfi-cli/internal/projection"
	"github.com/KameronKales/planfi-cli/internal/rental"
	"github.com/KameronKales/planfi-cli/quotes"
	"math"
	"strings"
	"time"
)

// MarketData installs optional data for a single request. The callback receives the
// same shape as the backtest API, with all values normalized to JSON primitives.
type MarketData struct {
	Context          context.Context
	PurchaseEvidence func(*projection.Purchases)
	RothCapture      *RothConversionCapture
	AsOf             time.Time
	RentalMarkets    []rental.Record
	// NowMillis controls the goal solver deadline. The default uses wall-clock time.
	NowMillis func() int64
	Prices    map[string]float64
	Backtest  func(input map[string]any) (any, error)
}

type environment struct {
	MarketData
	backtesting historical
}
type historical struct {
	run func(map[string]any) (any, error)
}

func withMarket(m MarketData) environment { return environment{m, historical{m.Backtest}} }

type canceledCalculation struct{ err error }

func (e environment) checkContext() {
	if e.Context != nil {
		if err := e.Context.Err(); err != nil {
			panic(canceledCalculation{err})
		}
	}
}
func (e environment) now() value {
	if !e.AsOf.IsZero() {
		return float64(e.AsOf.UnixMilli())
	}
	return e.wallNow()
}

// Solver deadlines always use elapsed wall time.
func (e environment) wallNow() value {
	if e.NowMillis != nil {
		return float64(e.NowMillis())
	}
	return float64(time.Now().UnixMilli())
}
func (e environment) portfolioValue(args ...value) value {
	total := 0.0
	breakdown := arrayOf()
	for _, h := range elements(argument(args, 0)) {
		symbol := strings.ToUpper(text(get(h, "symbol")))
		shares := get(h, "shares")
		price, err := quotes.Price(e.Prices, symbol, number(shares))
		if err != nil {
			panic(err)
		}
		amount := mul(price, shares)
		total += number(amount)
		breakdown.items = append(breakdown.items, objectOf(entry{"symbol", symbol}, entry{"shares", shares}, entry{"price", price}, entry{"value", amount}))
	}
	return objectOf(entry{"total", total}, entry{"breakdown", breakdown})
}

type completion struct {
	returned bool
	result   value
}

func runTry(body func() completion, handler func(value) completion) (r completion) {
	defer func() {
		if p := recover(); p != nil {
			if e, ok := p.(failure); ok {
				r = handler(objectOf(entry{"message", e.message}))
				return
			}
			panic(p)
		}
	}()
	return body()
}
func isError(v value) bool { return !isUndefined(get(v, "message")) }

type usdCurrency struct{}

func forecastConstruct(name string, args ...value) value {
	switch name {
	case "Intl.NumberFormat":
		return usdCurrency{}
	case "WeakMap":
		return construct("Map")
	case "Array":
		n := number(argument(args, 0))
		if n < 0 || n != math.Trunc(n) || n > 1<<24 {
			panic(failure{"Invalid array length"})
		}
		v := &array{items: make([]value, int(n))}
		for i := range v.items {
			v.items[i] = undefined
		}
		return v
	}
	panic("unknown constructor " + name)
}
func forecastMethod(recv value, name string, args ...value) value {
	if nullish(recv) {
		return readProperty(recv, name)
	}
	a := argument(args, 0)
	switch x := recv.(type) {
	case historical:
		if name == "isDataLoaded" {
			return x.run != nil
		}
		if name == "runBacktestingSync" {
			if x.run == nil {
				return nil
			}
			result, e := x.run(map[string]any{"retirementBalance": plain(a), "annualSpending": plain(argument(args, 1)), "currentAge": plain(argument(args, 2)), "lifeExpectancy": plain(argument(args, 3)), "options": plain(argument(args, 4))})
			if e != nil {
				if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
					panic(canceledCalculation{e})
				}
				var unavailable *quotes.MarketDataError
				if errors.As(e, &unavailable) {
					panic(unavailable)
				}
				panic(failure{e.Error()})
			}
			return fromPlain(result)
		}
	case usdCurrency:
		if name == "format" {
			return jsmath.USD(number(a))
		}
	case builtin:
		switch string(x) + "." + name {
		case "Math.expm1":
			return jsmath.Expm1(number(a))
		case "Math.log1p":
			return jsmath.Log1p(number(a))
		case "logger.error":
			return undefined
		case "Object.entries":
			out := arrayOf()
			for _, k := range keys(a) {
				out.items = append(out.items, arrayOf(k, get(a, k)))
			}
			return out
		}
	case *array:
		switch name {
		case "fill":
			for i := range x.items {
				x.items[i] = a
			}
			return x
		case "entries":
			out := arrayOf()
			for i, v := range x.items {
				out.items = append(out.items, arrayOf(float64(i), v))
			}
			return out
		case "forEach", "every":
			for i, v := range x.items {
				r := call(a, v, float64(i), x)
				if name == "every" && !truth(r) {
					return false
				}
			}
			if name == "every" {
				return true
			}
			return undefined
		}
	case *collection:
		if name == "entries" {
			return arrayOf(elements(x)...)
		}
	}
	if nullish(recv) {
		return undefined
	}
	panic(fmt.Sprintf("unsupported forecast method %T.%s", recv, name))
}

// Forecast evaluates the full household model, including optional specialist inputs.
func Forecast(input any, monthly bool, months int, includeBacktesting bool, market MarketData, enteredSalary bool) (result any, err error) {
	ctx := newEvaluation(withMarket(market))
	ctx.enteredSalary = enteredSalary
	defer recoverFailure(&err)
	return plain(ctx.shared_model_NetWorthCalculator_calculateNetWorth(fromPlain(input), monthly, float64(months), includeBacktesting)), nil
}
