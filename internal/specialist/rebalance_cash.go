package specialist

// Trades in this specialist are quoted in whole dollars. Fund purchases from
// the sale dollars actually shown in the trade list, one account at a time.
type rebalanceCash struct {
	accounts  []string
	available map[string]float64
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
