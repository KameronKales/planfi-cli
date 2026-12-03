// Point RETIREGOLDEN_EARNINGS at the pinned peer's compiled ES module.
import { pathToFileURL } from 'node:url';
const { earningsTestYear, excessEarnings } = await import(pathToFileURL(process.env.RETIREGOLDEN_EARNINGS));
const results = [];
const worker = 'Alex';
const entitlement = { own: 1200, auxiliary: 0, auxiliaryWorkerId: null, ownEntitled: true,
  auxiliaryEntitled: false, ownInReductionPeriod: true, auxiliaryInReductionPeriod: false };
const midyear = process.argv.includes("--midyear");
for (const wages of (midyear ? [24480, 40000] : [24480, 38880])) {
  const year = 2026, fraMonthIndex = 2030 * 12;
  const excess = excessEarnings({ wages, year, fraMonthIndex, belowFraExemptAnnual: 24480, fraYearExemptAnnual: 65160 });
  const result = earningsTestYear({ year, people: [{ id: worker, excess, fraMonthIndex }], workerId: null,
    credit() {}, due: (month) => new Map([[worker, midyear && month < 6 ?
      { ...entitlement, own: 0, ownEntitled: false } : entitlement]]) });
  const months = result.paidByMonth.get(worker);
  results.push({ wages, months, paid: months.reduce((sum, amount) => sum + amount),
    withheld: result.withheldByPerson.get(worker) });
}
console.log(JSON.stringify(results));
