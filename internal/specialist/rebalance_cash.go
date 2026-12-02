package specialist

import (
	"math"
	"math/big"
	"sort"
	"strconv"
)

// Compare the entered decimal amounts and weights exactly at the policy boundary.
// A binary-float subtraction can put 55% outside a 50% ± 5-point band.
type rebalanceBand struct {
	balances map[string]*big.Rat
	total    big.Rat
	width    *big.Rat
}

func rebalanceDecimal(n float64) *big.Rat {
	// Each argument comes from a validated finite input or a directed cash amount.
	r, ok := new(big.Rat).SetString(strconv.FormatFloat(n, 'g', -1, 64))
	if !ok {
		panic("non-finite portfolio value")
	}
	return r
}

func newRebalanceBand(holdings value, width float64) *rebalanceBand {
	b := &rebalanceBand{balances: make(map[string]*big.Rat), width: rebalanceDecimal(width)}
	for _, lot := range elements(holdings) {
		b.add(text(get(lot, "assetClass")), number(get(lot, "marketValue")))
	}
	return b
}

func (b *rebalanceBand) add(asset string, amount float64) {
	if b.balances[asset] == nil {
		b.balances[asset] = new(big.Rat)
	}
	cash := rebalanceDecimal(amount)
	b.balances[asset].Add(b.balances[asset], cash)
	b.total.Add(&b.total, cash)
}

func (b *rebalanceBand) outside(asset string, target float64) bool {
	var weight, drift big.Rat
	if balance := b.balances[asset]; balance != nil && b.total.Sign() > 0 {
		weight.Quo(balance, &b.total)
	}
	drift.Sub(&weight, rebalanceDecimal(target))
	return drift.Abs(&drift).Cmp(b.width) > 0
}

// Trades in this specialist are quoted in whole dollars. Fund purchases from
// the sale dollars actually shown in the trade list, one account at a time.
type rebalanceCash struct {
	accounts  []string
	available map[string]float64
}

// The trade list reports whole dollars. If rounding a sale would oversell the
// lot, keep the fractional dollar in the source holding.
func saleWithinHolding(wanted, available float64) float64 {
	amount := min(wanted, available)
	if math.Round(amount) > available {
		return math.Floor(available)
	}
	return amount
}

func proceedsFromTrades(trades value) rebalanceCash {
	cash := rebalanceCash{available: map[string]float64{}}
	for _, trade := range elements(trades) {
		if get(trade, "action") != "sell" {
			continue
		}
		account := text(get(trade, "account"))
		if _, ok := cash.available[account]; !ok {
			cash.accounts = append(cash.accounts, account)
		}
		cash.available[account] += number(get(trade, "amount"))
	}
	return cash
}

func (cash rebalanceCash) buy(trades value, asset value, preferred string, amount float64) {
	spend := func(account string) {
		used := min(amount, cash.available[account])
		if used <= 0 {
			return
		}
		method(trades, "push", objectOf(entry{"action", "buy"}, entry{"assetClass", asset}, entry{"account", account}, entry{"amount", used}, entry{"rationale", "Buy with sale proceeds held in this account."}))
		cash.available[account] -= used
		amount -= used
	}
	spend(preferred)
	for _, account := range cash.accounts {
		if amount == 0 {
			break
		}
		if account != preferred {
			spend(account)
		}
	}
}

func (cash rebalanceCash) remaining() value {
	out := objectOf()
	for _, account := range cash.accounts {
		if dollars := cash.available[account]; dollars > 0 {
			set(out, account, dollars)
		}
	}
	return out
}

// directContributions funds the largest target deficits at the post-deposit value.
// Round cumulative allocations so individual directions reconcile to the deposit.
func directContributions(opening value, total, deposit float64, band *rebalanceBand, holding, account value) (float64, value, value) {
	directed := arrayOf()
	cents := math.Round(deposit * 100)
	if cents <= 0 {
		return 0, directed, opening
	}
	deposit = cents / 100
	postTotal := total + deposit
	rows := elements(opening)
	type deficit struct {
		asset  string
		amount float64
	}
	var deficits []deficit
	// Accepted targets may sum to one within the schema's tolerance.
	var targetSum float64
	for _, row := range rows {
		targetSum += number(get(row, "targetPct"))
	}
	for _, row := range rows {
		asset := text(get(row, "assetClass"))
		need := postTotal*number(get(row, "targetPct"))/targetSum - number(call(holding, asset))
		if need > 0 {
			deficits = append(deficits, deficit{asset, need})
		}
	}
	sort.SliceStable(deficits, func(i, j int) bool { return deficits[i].amount > deficits[j].amount })
	allocated := map[string]float64{}
	var cumulative, assigned float64
	for i, d := range deficits {
		cumulative += d.amount * 100
		next := min(cents, math.Round(cumulative))
		if i == len(deficits)-1 {
			next = cents
		}
		amount := (next - assigned) / 100
		if amount > 0 {
			allocated[d.asset] = amount
			band.add(d.asset, amount)
			method(directed, "push", objectOf(entry{"assetClass", d.asset}, entry{"account", call(account, d.asset)}, entry{"amount", amount}))
		}
		assigned = next
		if assigned == cents {
			break
		}
	}
	after := arrayOf()
	for _, row := range rows {
		asset := text(get(row, "assetClass"))
		balance := number(call(holding, asset)) + allocated[asset]
		target := number(get(row, "targetPct"))
		delta := balance/postTotal - target
		method(after, "push", objectOf(entry{"assetClass", asset}, entry{"currentPct", balance / postTotal}, entry{"targetPct", target}, entry{"driftPct", delta}, entry{"dollarsOff", math.Round(balance - target*postTotal)}, entry{"beyondBand", band.outside(asset, target)}))
	}
	return deposit, directed, after
}
