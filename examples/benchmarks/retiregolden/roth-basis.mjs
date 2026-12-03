// Point RETIREGOLDEN_ROTH at the pinned peer's compiled rothBasis.ts module.
import { pathToFileURL } from 'node:url';
const { splitRothWithdrawal } = await import(pathToFileURL(process.env.RETIREGOLDEN_ROTH));
const cases = [];
for (const age of [50, 60]) {
  for (const gross of [9000, 10000, 11000]) {
    const state = {contributionBasis: 10000, conversionLayers: [], fiveYearPeriodStartYear: 2015};
    const result = splitRothWithdrawal(state, gross, 2026, age);
    cases.push({age, gross, regular: result.contributions, taxable: result.taxableOrdinary,
      additional: result.penalty, remaining: result.next.contributionBasis});
  }
}
console.log(JSON.stringify(cases, null, 2));
