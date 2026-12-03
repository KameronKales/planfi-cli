# Build a daily cash forecast

A month can close at $1,300 even if rent sends cash to −$200 for ten days. Use the daily cash calendar to show the dates, the bills and income that post, and the amount needed to stay above a chosen reserve. The calendar models the household’s total cash in USD and compares closing cash after all postings on each civil date.

## Try the same household with two paydays

From an extracted ZIP on macOS or Linux, run the following. In PowerShell use `.\planfi.exe` for each invocation.

```sh
./planfi budget example cash-calendar | ./planfi --json ops project-cash-calendar
```

The fictional household opens January 2030 with $1,000. Rent posts on January 5 and payday is January 15. The household chooses a $500 floor.

| Date | Posting | Closing cash | Reserve result |
| --- | --- | ---: | --- |
| Jan 1 | Opening cash | $1,000 | Above floor |
| Jan 5 | $1,200 rent | −$200 | $700 below floor |
| Jan 6–14 | No cash movement | −$200 | Remains below floor |
| Jan 15 | $1,500 paycheck | $1,300 | Recovered |
| Jan 31 | No cash movement | $1,300 | Above floor |

Edit the paycheck’s `startDate` to `2030-01-03` in the bundled `examples/cash-calendar.json` and run it again. The $1,300 closing balance stays the same. The number of days below the reserve falls from ten to zero. [Run either schedule on the website](https://planfi.app/#daily-cash)

## Choose your inputs

- **Supplied schedule.** Send `month`, `reserveFloor` and `entries` to `project-cash-calendar`. Optionally supply `openingCash` with its date and amount. This operation runs offline without a database. Use `entries: []` for an empty schedule. Add an optional inclusive `throughMonth` to follow a shortfall across months.
- **Saved household.** Send `month`, optional `throughMonth` and `reserveFloor` to `budget-calendar`. One read uses the saved opening cash, recurring schedules, bill overrides, card payments and allowances, brokerage transfers, and confirmed month-end balances. Individual operating-account balances and intraday settlement order are outside this model.
- **Precision and dates.** Every amount is a typed USD object, for example `{"currency":"USD","amount":"500.00"}`. The reserve floor can be zero. Income and expense postings have positive amounts and a separate kind. Transfers use their signed change to household cash. The interval covers up to 121 calendar months, allowing both partial endpoint months of a ten-year balance forecast. The opening observation applies before that date’s postings.

```sh
./planfi --json ops schema project-cash-calendar
echo '{"month":"2030-01","throughMonth":"2030-03","reserveFloor":{"currency":"USD","amount":"500.00"}}' | ./planfi --json --db household.sqlite ops budget-calendar
```

## Read results in your app

Use each day’s `postings` for explanation and `netChange` for the signed total of scheduled cash movements. Days with no postings carry an empty list. A reconciled day uses the confirmed amount for its closing cash. Its reconciliation preserves the original forecast, actual and variance. The actual close carries into the next day.

The `reserve` section covers only dates with known closing cash. It gives the lowest closing cash, the first date attaining that low, the total count of days below the floor and each continuous breach. A breach’s `from` and `through` are inclusive. Its `peakGap` is the largest difference between the floor and closing cash during that episode. Equality with the floor counts as recovery. `recoveredOn` is absent if the calendar ends before a recovery is observed. Starting below the floor before the first known close can leave the actual start of an episode outside the reported interval.

If the opening observation is missing or outside coverage, the day still lists scheduled postings. Its balance has `{"status":"unknown"}`. A known zero has `{"status":"known","value":{"currency":"USD","amount":"0.00"}}`. A calendar with zero covered days omits `reserve`. A fully observed calendar with zero breaches returns an empty `breaches` list.

In Go, decode the request into `planning.CashCalendarRequest` and call the engine directly.

```go
var request planning.CashCalendarRequest
if err := json.Unmarshal(input, &request); err != nil {
    return err
}
calendar, err := planning.ProjectCashCalendar(ctx, request)
if err != nil {
    return err
}
if r := calendar.Reserve; r != nil {
    fmt.Printf("%d days below reserve, lowest cash %s on %s\n",
        r.DaysBelow, r.LowestCash, r.LowestOn)
}
```

A saved household offers `h.CashCalendar(ctx, planning.CashCalendarPeriod{Month: request.Month, ThroughMonth: request.ThroughMonth, ReserveFloor: request.ReserveFloor})`. Both interfaces return the same calendar type. [Cash scheduling and reconciliation](budget.md) · [JSON operations](operations.md)

## Will the account paying rent have enough cash?

`planfi budget example account-cash | planfi --json ops project-account-cash` runs a two-account forecast offline. In Go, call `planning.ProjectAccountCash(ctx, request)` with a `planning.AccountCashRequest`. Each account has an ID, reserve floor, optional opening observation and its own income and expense schedule. Supply each planned transfer once with an ID, source, destination, positive USD amount and posting date.

Checking starts with $300 and savings with $2,000. Rent of $800.07 on January 5 leaves checking at −$500.07, even though the household has $1,499.93. Moving $600 from savings on January 7 brings checking to $99.93. Move the transfer to January 5 to eliminate the two-day overdraft. Both dates give the same household closing balance.

Read `result.accounts.checking.reserve.breaches` for the gap and recovery date. Each account shows its signed transfer leg under the same posting ID. Household `netChange` counts external movements, and `closing` becomes known when all accounts have a covered closing balance. The forecast assumes transfers settle in both accounts on the specified date and measures cash after all postings that day. Applications can store these inputs and run alternatives without writing to the saved Budget household.

## Schedule less frequent bills and weekly pay

Set an entry’s `frequency` to `weekly`, `quarterly` or `annual` for either income or expenses. Weekly repeats every seven days from `startDate`. Quarterly and annual repeat every three or twelve calendar months. January 31 quarterly posts on April 30 and July 31. February 29 annually posts on February 28 in a non-leap year and returns to February 29 in a leap year.

For these schedules, `previousWeekday: true` moves a weekend occurrence to Friday. Start and end dates are inclusive and apply to the nominal date before the adjustment. For example, a quarterly bill starting March 1, 2024 and ending June 1 posts on March 1 and May 31 with the adjustment. Enter the amount per occurrence. The same rule applies in the Go API, saved Budget plans and both standalone calendars.

### Settle a weekend bill on Monday

Set `nextWeekday: true` on a weekly, monthly, semimonthly, quarterly or annual entry. Saturday and Sunday move to the following Monday. Choose `previousWeekday: true` for the prior Friday, or omit both for the nominal date. Weekdays are Monday through Friday without a holiday calendar. One-time and biweekly entries use their stated dates. The legacy Budget JSON field is `next_weekday`; Go callers set `planning.Entry.NextWeekday`.

The [three-month utility schedule](../examples/next-weekday.json) opens with $1,000 cash and an $800 reserve. Run it directly:

```sh
planfi --json ops project-cash-calendar examples/next-weekday.json
```

January 31, 2026 falls on Saturday. January closes at $1,000. The $250.75 bill settles February 2 and cash first breaches the reserve at $749.25. February's nominal occurrence settles March 2 at $498.50. The March 31 debit closes at $247.75. Removing the election places the first breach on January 31. Start and end dates and bill-override months refer to the nominal occurrence; each cash report and bank match uses its posting date. If two paydays land on the same Monday, each remains a separate cash flow and a confirmed bank deposit settles one occurrence.

## How much can I spend before payday?

Each eligible day includes `spendingCapacity.amount`, the extra one-time amount you could spend after that day’s scheduled postings while keeping all remaining daily closes at or above the reserve through the requested end month. `limitingDate` is the first date with the lowest remaining close. With $1,000 in checking, a $700.07 bill tomorrow and a $200 floor, today’s capacity is $99.93. Spending $99.94 would leave tomorrow’s balance one cent below the floor.

Choose an end month that includes the bills you need to cover. The estimate assumes the supplied schedule settles as projected. Each day answers a separate purchase decision. After choosing a purchase, add it to the schedule and rerun before planning another. A known baseline at or below the floor returns zero. The field is omitted for closed Budget months and when any remaining daily close lacks coverage. The same calculation is available per account in `project-account-cash`.
