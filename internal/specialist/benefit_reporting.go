package specialist

type benefitMonth struct {
	hsaRooms            []spouseHSARoom
	stateElected        bool
	payments            []statePayment
	accounts            []benefitRow
	balance, cashChange float64
}

type benefitRow struct {
	beneficiaryTaxRecipient, beneficiaryRecipientID                                            string
	hasReceipt                                                                                 bool
	receivedValue, receivedBasis, deathRequired, deathSatisfied                                float64
	hasRothBasis, isBeneficiary                                                                bool
	rothBasis, beneficiaryRequired, beneficiarySatisfied                                       float64
	beneficiaryDeadline                                                                        int
	rothPayout                                                                                 workplaceRothPayout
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
			total.receivedValue += a.receivedValue
			total.receivedBasis += a.receivedBasis
			total.rothPayout.gross += a.rothPayout.gross
			total.rothPayout.basisReturned += a.rothPayout.basisReturned
			total.rothPayout.taxableEarnings += a.rothPayout.taxableEarnings
			total.rothPayout.qualifiedAmount += a.rothPayout.qualifiedAmount
			total.rothPayout.recaptureAmount += a.rothPayout.recaptureAmount
			total.rothPayout.penaltyExempt += a.rothPayout.penaltyExempt
			total.rothPayout.additionalTax += a.rothPayout.additionalTax
			total.rothPayout.paidToIRS += a.rothPayout.paidToIRS
			total.rothPayout.paidToRecipient += a.rothPayout.paidToRecipient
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
			roth := objectOf(entry{"balance", closing.rothBalance}, entry{"preTaxBalance", closing.preTaxBalance}, entry{"employee", quotedCents(total.rothEmployee)}, entry{"withdrawal", quotedCents(total.rothWithdrawal)})
			if closing.hasRothBasis {
				set(roth, "remainingBasis", closing.rothBasis)
			}
			if total.rothPayout.gross > 0 {
				set(roth, "payout", objectOf(entry{"gross", quotedCents(total.rothPayout.gross)},
					entry{"basisReturned", quotedCents(total.rothPayout.basisReturned)},
					entry{"taxableEarnings", quotedCents(total.rothPayout.taxableEarnings)},
					entry{"qualifiedAmount", quotedCents(total.rothPayout.qualifiedAmount)},
					entry{"recaptureAmount", quotedCents(total.rothPayout.recaptureAmount)},
					entry{"penaltyExempt", quotedCents(total.rothPayout.penaltyExempt)},
					entry{"additionalTax", quotedCents(total.rothPayout.additionalTax)},
					entry{"paidToIRS", quotedCents(total.rothPayout.paidToIRS)},
					entry{"paidToRecipient", quotedCents(total.rothPayout.paidToRecipient)}))
			}
			if closing.isBeneficiary {
				b := objectOf(entry{"annualRequired", closing.beneficiaryRequired}, entry{"satisfied", closing.beneficiarySatisfied}, entry{"deadlineYear", float64(closing.beneficiaryDeadline)})
				if closing.beneficiaryTaxRecipient != "" {
					set(b, "taxRecipient", closing.beneficiaryTaxRecipient)
					set(b, "recipientId", closing.beneficiaryRecipientID)
				}
				if closing.hasReceipt {
					set(b, "receivedValue", quotedCents(total.receivedValue))
					set(b, "receivedBasis", quotedCents(total.receivedBasis))
					set(b, "deathYearRequired", closing.deathRequired)
					set(b, "deathYearSatisfied", closing.deathSatisfied)
				}
				set(roth, "beneficiary", b)
			}
			set(account, "designatedRoth", roth)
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
