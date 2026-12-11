# Stress retirement spending with sampled returns

Use the development CLI or a build whose catalog includes `simulate-spending-paths`. The calculation runs offline without opening a household. The same request can be passed to `planning.SimulateSpendingPaths` in Go.

```sh
planfi --json ops simulate-spending-paths examples/retirement-sampling-months.json
planfi --json ops simulate-spending-paths examples/retirement-sampling-blocks.json
```

Both requests start with $200 and withdraw $90 at each of two month ends. The first observed stock return is −20% and the second is +25%. With seed 47, four independently sampled paths draw loss/loss, loss/gain, gain/loss and gain/gain. Two fully fund spending. The largest shortfall is $34. The average unpaid amount across all four is $9.13.

The second request sets `blockMonths` to 2. The only two-month source block is loss/gain, so each of the four paths has the same $2.50 shortfall. `assessment.distinctReturnSequences` is 1. Keeping adjacent months together changed both how often the bills were paid and the largest unpaid bill. The funded share describes the generated paths under the selected assumptions. It cannot establish a household’s actual probability of success.

## Enter your own assumptions

- Set `startingBalance` and each month’s `withdrawals` in today's USD. Each withdrawal occurs after that month's investment return and fees. Exact exhaustion after the last bill counts as funded.
- Omit `history` to use PlanFi’s bundled monthly real stock and bond total returns. For a custom history, provide its source name, first calendar month, consecutive monthly equity returns and, when bonds are held, a bond return for every stock observation. Use net-of-inflation decimal fractions. Monthly equity and bond returns are drawn from the same source month. No separate inflation or tax projection is implied.
- Set `equityAllocation` to the equity share of invested assets (default 1), `cashFraction` to the cash share of the whole portfolio (default 0), and optionally supply `annualFee` and `cashAnnualRealReturn`. These apply the same policies as `assess-spending-paths`.
- Optionally supply `spendingPolicy` (`guardrails`, `vpw`, `percent_of_portfolio`, or age-banded `smile`) to replace fixed monthly withdrawals with exact cent-rounded dynamic withdrawals and populate per-path `minMonthlySpending`, `totalSpendingDelivered`, and `maxSpendingCutPct` in `assessment.outcomes`. Omitting `spendingPolicy` preserves fixed-schedule behavior byte-for-byte.
- Set `seed` to an integer from 0 through 4294967295. `pathCount` allows 1 through 10,000, with at most 1,200 withdrawal months per path and one million generated months in total. A custom source supports up to 12,000 observations. Omit `blockMonths` for independent monthly draws.
- Longer blocks choose uniform starting positions from complete overlapping blocks, with replacement. Each path starts a fresh block and truncates only the last sampled block at its spending horizon. Blocks never wrap from the last observation to the first.

## Audit a result

The result records the generator version, seed, block length, source name, first and last **interval opening months**, and SHA-256 fingerprint of the stock and bond return arrays. For example, `1871-01` labels the bundled return from January to February 1871. A final opening label of `2026-09` denotes the return ending in October 2026. Custom histories use the same convention. `draws` identifies each path’s block start months in order. Join a draw to `assessment.outcomes` using its ID. Repeat the same request with the same source and algorithm to reproduce it. Keeping the seed fixed while changing only spending or allocation preserves all sampled months. A new seed can produce the same sequence by chance. Repeated sequences retain their sampled weight; inspect their count before interpreting the results.
