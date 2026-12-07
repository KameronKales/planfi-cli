# Record an exception to the early-distribution tax on workplace Roth cash

Start with the [workplace Roth payout example](invest-roth-workplace.md#split-a-workplace-401k-statement-into-pre-tax-and-designated-roth-money). Use the administrator's gross payment, Roth investment in the contract, participation year and plan access terms. An exception can reduce the federal 10% additional tax. Taxable earnings still enter the recipient's ordinary income. A payment after the participant's death uses the beneficiary election.

On a $1,000 nonqualified distribution with $200 taxable earnings and no rollover recapture, a documented $100 medical exception leaves $100 exposed to the additional tax. At a 12% ordinary rate that gives $24 regular tax, $10 additional tax and $966 projected after-tax proceeds. Add this object inside the existing event's `rothCashPayout`.

```json
{
  "penaltyException": {
    "code": "05",
    "amount": {"currency": "USD", "amount": "100.00"}
  }
}
```

Age, qualifying disability, death and eligible separation from the distributing employer are evaluated from the documented dates and service. An employer plan's separation rule uses the calendar year of separation. For an eligible public safety employee or private-sector firefighter, identify the applicable employment category and completed service under the plan.

| Election | Evidence for this payment |
| --- | --- |
| `05` | The qualified unreimbursed medical amount above 7.5% of annual adjusted gross income. |
| `10` | A direct IRS levy. Also enter `rothCashPayout.directLevyPayment` as the gross amount sent to the IRS. The report shows amounts paid to the IRS and to the recipient separately. |
| `02` | An established, compliant series of substantially equal periodic payments that began after separation. Enter the series start date. A later modification may require recapture on the return. |
| `11` | A qualifying reservist distribution of elective deferrals during the period covered by qualifying active-duty orders. Enter the date the qualifying duty began. |
| `19` | The birth or qualifying adoption date and a private `eventId` for the child. The one-year window and $5,000 per-parent, per-child maximum apply. |
| `20` | The date of the physician's certification of a condition expected to result in death within 84 months. |
| `22` | A qualifying domestic-abuse event date within the preceding year and the vested plan value. The cap is the lesser of 50% of the vested benefit or $10,500 in 2026 ($10,900 in 2027). Confirm plan eligibility, including the applicable survivor annuity restrictions. |
| `23` | An eligible personal or family emergency, qualifying date and vested plan value. The maximum is the lesser of $1,000 or the vested benefit above $1,000. Only one distribution per person per calendar year qualifies. Check the three-calendar-year restriction after a previous distribution from the same plan, including qualifying repayments or new contributions. For a modeled repeat within that period, record the applicable evidence with `interveningRepaymentOrContributionsConfirmed: true`. |
| `qualified_disaster_full_current_year` | A qualifying federally declared disaster, a private `eventId`, a dated eligibility record and the election to include all taxable earnings in the distribution year. The qualified gross limit is $22,000 per person per disaster. Three-year income spreading and subsequent repayments require separate tax-return treatment. |
| `qualified_long_term_care` | Dated certification for eligible long-term-care premiums and vested plan value. In 2026 the cap is the least of eligible premiums, 10% of the vested benefit or $2,600 ($2,700 in 2027). When coverage is for a spouse, confirm a joint return. |

For the last eight elections enter `eligibilityConfirmed: true`, `evidenceDate`, and `eligibleGross`. Enter `amount` as the eligible amount of the additional-tax base from the actual distribution. Enter `eligibleGross` as the qualifying part of the gross payment, limited by the available entitlement after prior payments, including payments from other plans. For codes 22, 23 and long-term care, enter `vestedBalance` for the distributing plan. For code 22 and long-term care outside 2026–2027 also enter the actual published `indexedDollarLimit` for the payment year. Record the dated eligibility determination and available entitlement with the plan or return. Use private labels in shared scenarios.

If $500 of a $1,000 payment with $200 earnings qualifies as an emergency distribution, its taxable share is $100. The remaining $100 of earnings incurs $10 of additional tax. A $500 direct IRS levy follows the same proportional calculation. For a payment with both ordinary basis and recently converted taxable principal, the plan can confirm the amount of otherwise recapturable principal assigned to the qualifying part in `eligibleRecaptureAmount`. Without that figure, PlanFi credits only the recapture that must belong to the qualifying part. The medical exception uses the eligible medical dollars directly.

The access election describes why the plan can pay cash. Use `administrator_confirmed_distributable_event` only for a distribution the plan has established is permissible. A hardship, emergency or terminal illness alone does not establish both plan permission and federal tax treatment. A QDRO payment to an alternate payee, an outbound rollover, a corrective return of contributions and a withdrawal from a pension-linked emergency savings account use different recipient, account or transaction rules.

[IRS Form 5329 instructions, Part I](https://www.irs.gov/instructions/i5329) · [IRS Notice 2026-13, employer plan distribution notices](https://www.irs.gov/pub/irs-drop/n-26-13.pdf) · [2026 indexed limits in IRS Notice 2025-67](https://www.irs.gov/pub/irs-drop/n-25-67.pdf) · [2027 indexed limits in IRS Notice 2026-66](https://www.irs.gov/pub/irs-drop/n-26-66.pdf) · [26 USC §72(t)](https://www.law.cornell.edu/uscode/text/26/72) · [IRS disaster distributions and repayments](https://www.irs.gov/newsroom/disaster-relief-frequent-questions-retirement-plans-and-iras-under-the-secure-20-act-of-2022)
