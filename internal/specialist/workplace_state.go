package specialist

import "time"

type workplaceStatePolicy struct {
	opening, to, date string
	accounts          map[string]bool
	maIncome, maTax   float64
}

type statePayment struct {
	account, date, state string
	gross, taxable, tax  float64
}

func workplaceStateElection(cfg value) *workplaceStatePolicy {
	if nullish(cfg) {
		return nil
	}
	p := &workplaceStatePolicy{opening: text(get(cfg, "openingState")), accounts: map[string]bool{}}
	if move := get(cfg, "move"); !nullish(move) {
		p.to, p.date = text(get(move, "to")), text(get(move, "date"))
	}
	for _, id := range elements(get(cfg, "privatePretax401kIds")) {
		p.accounts[text(id)] = true
	}
	return p
}

// Selected, fully pretax distributions post on the last day of the calendar
// month. A domicile change is effective at the start of its stated day.
func (p *workplaceStatePolicy) post(ctx *evaluation, year, month int, r *benefitRow) *statePayment {
	if p == nil || !p.accounts[r.id] || r.taxable == 0 {
		return nil
	}
	date := time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	state := p.opening
	if p.date != "" && date >= p.date {
		state = p.to
	}
	payment := &statePayment{account: r.id, date: date, state: state, gross: r.taxable}
	if state == "MA" {
		payment.taxable = r.taxable
		p.maIncome = quotedCents(p.maIncome + r.taxable)
		// Both filing statuses have the same ordinary rate and surtax threshold.
		threshold := number(get(elements(get(get(state_tax_STATE_SURCHARGES, "MA"), "single"))[0], "threshold"))
		if p.maIncome > threshold {
			benefitError(r.id, year, month, "selected Massachusetts payments exceed the below-surtax treatment")
		}
		tax := quotedCents(number(get(ctx.state_tax_stateIncomeTax(p.maIncome, float64(0), "single", "MA"), "tax")))
		payment.tax = quotedCents(tax - p.maTax)
		p.maTax = tax
		r.cashChange = quotedCents(r.cashChange - payment.tax)
	}
	return payment
}

func writeWorkplaceStateTaxes(row *object, period []benefitMonth) {
	if len(period) == 0 || !period[0].stateElected {
		return
	}
	payments := arrayOf()
	type total struct{ gross, taxable, tax float64 }
	totals := map[string]total{}
	for _, m := range period {
		for _, p := range m.payments {
			t := totals[p.state]
			t.gross += p.gross
			t.taxable += p.taxable
			t.tax += p.tax
			totals[p.state] = t
			payments.items = append(payments.items, objectOf(entry{"accountId", p.account}, entry{"date", p.date}, entry{"state", p.state}, entry{"distribution", p.gross}, entry{"taxable", p.taxable}, entry{"tax", p.tax}))
		}
	}
	states := arrayOf()
	for _, id := range []string{"MA", "FL"} {
		t := totals[id]

		source := "https://www.mass.gov/info-details/tax-rates"
		if id == "FL" {
			source = "https://floridarevenue.com/faq/Pages/FAQDetails.aspx?FAQID=1466"
		}
		states.items = append(states.items, objectOf(entry{"state", id}, entry{"policySource", source}, entry{"distributions", quotedCents(t.gross)}, entry{"taxable", quotedCents(t.taxable)}, entry{"liability", quotedCents(t.tax)}))
	}
	set(row, "workplaceStateTax", objectOf(entry{"policyYear", float64(2026)}, entry{"states", states}, entry{"payments", payments}))
}
