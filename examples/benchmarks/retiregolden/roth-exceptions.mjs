// Bundle the pinned RetireGolden rothBasis.ts and point RETIREGOLDEN_ROTH at it.
import { readFile } from "node:fs/promises";
import { pathToFileURL } from "node:url";

const { splitRothWithdrawal } = await import(pathToFileURL(process.env.RETIREGOLDEN_ROTH));
const observed = [];
for (const sample of ["education", "home-seasoned", "home-unseasoned"]) {
  const { plan } = JSON.parse(await readFile(new URL("../../roth-exception-" + sample + ".json", import.meta.url)));
  const cfg = plan.householdRmd;
  const state = { contributionBasis: 0, conversionLayers: [], fiveYearPeriodStartYear: cfg.withdrawalOrder[0].firstRothContributionYear };
  const result = splitRothWithdrawal(state, Number(cfg.rothAccounts[0].openingBalance.amount), cfg.firstCalendarYear, plan.age);
  observed.push({sample, taxableEarnings: result.taxableOrdinary, additionalTax: result.penalty});
}
console.log(JSON.stringify({revision:"2e0955c0ec77d6df743cd5262bd1e23251f36308",observed}, null, 2));
