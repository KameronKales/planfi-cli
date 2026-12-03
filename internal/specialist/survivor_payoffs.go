package specialist

// The plan validator resolves each name to one nonmortgage obligation. Report
// the exact balances being discharged without mutating the household debts.
func selectedSurvivorDebts(plan, profile value) (*object, float64) {
	names, selected := readProperty(profile, "debtPayoffs").(*array)
	if !selected {
		return objectOf(), 0
	}
	debts, _ := readProperty(plan, "debts").(*array)
	lines := arrayOf()
	var total float64
	for _, name := range names.items {
		for _, debt := range debts.items {
			if readProperty(debt, "name") == name {
				balance := number(readProperty(debt, "balance"))
				total += balance
				lines.items = append(lines.items, objectOf(entry{"name", name}, entry{"balance", balance}))
				break
			}
		}
	}
	return objectOf(entry{"selectedDebts", lines}, entry{"selectedDebtPayoff", total}), total
}
