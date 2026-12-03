// Bundle rothBasis.ts at the revision below and set RETIREGOLDEN_ROTH to its path.
import { readFile } from 'node:fs/promises';
import { pathToFileURL } from 'node:url';

const { splitRothWithdrawal } = await import(pathToFileURL(process.env.RETIREGOLDEN_ROTH));
const fixture = JSON.parse(await readFile(new URL('../../roth-conversion-recapture.json', import.meta.url)));
const input = fixture.plan.householdRmd;
const history = input.rothContributionBasis[0];
const asNumber = dollars => Number(dollars.amount);
const observations = [];
for (const year of [2026, 2027]) {
  const age = year - Number(input.withdrawalOrder[0].ownerBirthDate.slice(0, 4));
  let state = {
    contributionBasis: asNumber(history.remainingRegularContributions),
    conversionLayers: history.conversionLayers.map(layer => ({
      year: layer.year,
      amount: asNumber(layer.remainingTaxable) + asNumber(layer.remainingNontaxable),
      taxableAmount: asNumber(layer.remainingTaxable),
    })),
    fiveYearPeriodStartYear: input.withdrawalOrder[0].firstRothContributionYear,
  };
  const draws = [];
  for (const source of input.withdrawalOrder) {
    // Both accounts are exhausted funding the fixture's $700 bill.
    const account = input.rothAccounts.find(a => a.id === source.accountId);
    const gross = asNumber(account.openingBalance);
    const result = splitRothWithdrawal(state, gross, year, age);
    draws.push({ account: account.id, gross, taxableEarnings: result.taxableOrdinary,
      additionalTax: result.penalty, net: gross - result.penalty });
    state = result.next;
  }
  observations.push({ year, age, draws });
}
console.log(JSON.stringify({
  revision: '2e0955c0ec77d6df743cd5262bd1e23251f36308',
  sourceSha256: '60cbd4daa283e242356e93eced2b383693876def30b479ad5bb0492bb64c9a87',
  observations,
}, null, 2));
