package specialist

type benefitMonth struct {
	hsaRooms            []spouseHSARoom
	stateElected        bool
	payments            []statePayment
	accounts            []benefitRow
	balance, cashChange float64
}

type benefitRow struct {
	hasRoth                                                                                    bool
	rothBalance, preTaxBalance, rothEmployee, rothWithdrawal                                   float64
	id, kind                                                                                   string
	balance, employee, employer, required, qualified, other, taxable, tax, penalty, cashChange float64
}

// Each closing balance is a snapshot. Flows cover the requested month or year.
func (r benefitMonth) writeForecast(row *object, period []benefitMonth) {
	writeWorkplaceStateTaxes(row, period)
	out := arrayOf()
	var benefitTax float64
	for i, closing := range r.accounts {
		var total benefitRow
		for _, month := range period {
			a := month.accounts[i]
			total.rothEmployee += a.rothEmployee
			total.rothWithdrawal += a.rothWithdrawal
			total.employee += a.employee
			total.employer += a.employer
			total.required += a.required
			total.qualified += a.qualified
			total.other += a.other
			total.taxable += a.taxable
			total.tax += a.tax
			total.penalty += a.penalty
			total.cashChange += a.cashChange
		}
		benefitTax += total.tax
		account := objectOf(
			entry{"id", closing.id}, entry{"kind", closing.kind}, entry{"balance", quotedCents(closing.balance)},
			entry{"employee", quotedCents(total.employee)}, entry{"employer", quotedCents(total.employer)},
			entry{"required", quotedCents(total.required)}, entry{"qualified", quotedCents(total.qualified)},
			entry{"other", quotedCents(total.other)}, entry{"taxable", quotedCents(total.taxable)},
			entry{"tax", quotedCents(total.tax)}, entry{"penalty", quotedCents(total.penalty)}, entry{"cashChange", quotedCents(total.cashChange)})
		if closing.hasRoth {
			set(account, "designatedRoth", objectOf(entry{"balance", closing.rothBalance}, entry{"preTaxBalance", closing.preTaxBalance}, entry{"employee", quotedCents(total.rothEmployee)}, entry{"withdrawal", quotedCents(total.rothWithdrawal)}))
		}
		out.items = append(out.items, account)
	}
	set(row, "benefitAccounts", out)
	if len(r.hsaRooms) > 0 {
		rooms := arrayOf()
		for _, owner := range r.hsaRooms {
			rooms.items = append(rooms.items, objectOf(entry{"ownerId", owner.owner}, entry{"year", float64(owner.year)}, entry{"limit", float64(owner.limit) / 100}, entry{"contributed", float64(owner.contributed) / 100}, entry{"remaining", float64(owner.limit-owner.contributed) / 100}))
		}
		set(row, "hsaContributionRoom", rooms)
	}
	// If the household elected to fund its baseline income tax, its total
	// liability also includes progressive tax on these benefits. The tax
	// already left cash at payment time.
	numeric := get(row, "_num").(*object)
	if base := get(numeric, "incomeTotalLiability"); !nullish(base) {
		set(numeric, "incomeTotalLiability", quotedCents(number(base)+benefitTax))
	}
}
