package specialist

import (
	"cmp"
	"math"
	"slices"
	"time"
)

type charitablePayment struct {
	id, source, owner, date, recipient         string
	requested, paid, applied, excess, unfunded float64
}

type giftMonth struct {
	account string
	month   int
}

type giftSchedule struct {
	byAccountMonth map[giftMonth][]charitablePayment
	accounts       map[string]bool
	years          map[int]bool
}

func scheduledCharitablePayments(cfg value, firstYear int) giftSchedule {
	schedule := giftSchedule{byAccountMonth: map[giftMonth][]charitablePayment{}, accounts: map[string]bool{}, years: map[int]bool{}}
	for _, e := range elements(get(cfg, "qualifiedCharitableDistributions")) {
		gift := charitablePayment{id: text(get(e, "id")), source: text(get(e, "sourceId")), owner: text(get(e, "ownerId")), recipient: text(get(e, "recipient")), date: text(get(e, "date")), requested: number(get(e, "amount"))}
		date, _ := time.Parse(time.DateOnly, gift.date) // Validated in the plan schema.
		k := giftMonth{gift.source, (date.Year()-firstYear)*12 + int(date.Month())}
		schedule.byAccountMonth[k] = append(schedule.byAccountMonth[k], gift)
		schedule.accounts[gift.source] = true
		schedule.years[date.Year()] = true
	}
	for _, payments := range schedule.byAccountMonth {
		slices.SortStableFunc(payments, func(a, b charitablePayment) int { return cmp.Compare(a.date, b.date) })
	}
	return schedule
}

func (r *iraMonth) postCharitablePayment(a *iraAccount, gift charitablePayment, year, month int) {
	gift.paid = min(gift.requested, math.Floor(a.balance*100+1e-6)/100)
	gift.applied = a.applyRMD(gift.paid, year, month, false)
	gift.excess = quotedCents(gift.paid - gift.applied)
	gift.unfunded = quotedCents(gift.requested - gift.paid)
	a.balance = max(0, a.balance-gift.paid)
	r.gifts = append(r.gifts, gift)
}

func (r iraMonth) writeCharitablePayments(row *object, period []iraMonth) {
	details := arrayOf()
	for _, month := range period {
		for _, gift := range month.gifts {
			details.items = append(details.items, objectOf(entry{"id", gift.id}, entry{"sourceId", gift.source}, entry{"ownerId", gift.owner}, entry{"date", gift.date}, entry{"recipient", gift.recipient}, entry{"requested", gift.requested}, entry{"paidToCharity", gift.paid}, entry{"appliedToRmd", gift.applied}, entry{"beyondRmd", gift.excess}, entry{"unfunded", gift.unfunded}))
		}
	}
	if len(details.items) > 0 {
		set(row, "rmdCharitablePayments", details)
	}
	if r.giftYearMAGI != nil {
		set(row, "rmdCharitableYearMagi", *r.giftYearMAGI)
	}
}
