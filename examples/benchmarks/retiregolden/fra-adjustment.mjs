// Compile the two pinned RetireGolden modules as documented in the benchmark guide.
import { pathToFileURL } from 'node:url';
const { earningsTestYear, excessEarnings } = await import(pathToFileURL(process.env.RETIREGOLDEN_EARNINGS));
const { creditedAgeMonths, claimFactor } = await import(pathToFileURL(process.env.RETIREGOLDEN_CLAIM));
const year = 2026;
const fraMonthIndex = year * 12 + 6;
const claimMonths = 64 * 12;
const fraMonths = 66 * 12 + 10;
const observations = [];
for (const annualWages of [139080, 139086]) {
  const excess = excessEarnings({ wages: annualWages, year, fraMonthIndex,
    belowFraExemptAnnual: 24480, fraYearExemptAnnual: 65160 });
  let credits = 0;
  const paid = earningsTestYear({
    year, people: [{ id: 'worker', excess, fraMonthIndex }], workerId: null,
    credit() { credits++; },
    due(month) {
      const age = creditedAgeMonths(claimMonths, credits, year * 12 + month, fraMonthIndex, fraMonths);
      const own = 1800 * claimFactor(1959, 9, 2, {years: Math.floor(age / 12), months: age % 12});
      return new Map([['worker', { own, auxiliary: 0, auxiliaryWorkerId: null, ownEntitled: true,
        auxiliaryEntitled: false, ownInReductionPeriod: month < 6, auxiliaryInReductionPeriod: false }]]);
    }
  });
  observations.push({annualWages, excess, credits, paid: paid.paidByMonth.get('worker')});
}
console.log(JSON.stringify(observations));
