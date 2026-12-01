# Follow one cash balance from Budget into Invest

Try this when you want to see exactly which cash figure a forecast used. You’ll start with two different assumptions, link them, then reopen a saved review after removing the link. Use a new empty directory so the practice database is separate from your normal household. The commands assume `planfi` is on your PATH.

## Create two sample balances

```sh
planfi invest example plan | planfi --db tutorial.sqlite data migrate -
planfi --db tutorial.sqlite budget start
```

The first command imports a synthetic Invest scenario with $25,000 in stocks and $5,000 in cash. At the Budget prompts, enter **2024-01-01** for the opening date and **1400** for cash in dollars. Choose **4** to leave the menu. No income or bills are scheduled, so Budget’s projected closing cash for January is $1,400. Both figures are available in the practice database.

## Select January cash and save the evidence

```sh
planfi --db tutorial.sqlite invest use-budget-cash -month 2024-01 -link
planfi --db tutorial.sqlite review -as-of 2024-01-31 -save
```

The review shows **$26,400 net worth**, comprising $25,000 in investments and $1,400 in cash. Its cash line identifies the Budget projection and its date. In your own household, confirming a month-end in Budget supplies an actual closing balance. If you want a one-time copy of a month’s balance, omit `-link` when selecting it.

## Remove the link and replay the review

```sh
planfi --db tutorial.sqlite invest use-budget-cash -unlink
planfi --db tutorial.sqlite review -as-of 2024-01-31
planfi --db tutorial.sqlite review -replay 2024-01-31
```

The fresh review uses the scenario’s original $5,000 cash assumption and shows **$30,000**. The replay uses the saved inputs and shows **$26,400**. The difference of $3,600 comes entirely from which cash balance was used. A scenario has one saved review per date. To repeat the tutorial from the beginning, use another new directory.

Read this walkthrough offline with `planfi guide walkthrough`. [Monthly reviews](review.md) · [Cash selection and linking](invest.md) · [Backups](storage.md)
