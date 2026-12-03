const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const api = require(process.env.ACTUAL_API || '@actual-app/api');

// June's inclusive Actual target month corresponds to PlanFi's exclusive July 1 due date.
async function main() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'planfi-dated-envelope-'));
  try {
    await api.init({ dataDir: dir });
    let roof, rent;
    await api.runImport('Dated envelope target', async () => {
      const bank = await api.createAccount({ name: 'Checking' });
      const group = await api.createCategoryGroup({ name: 'Bills' });
      roof = await api.createCategory({ group_id: group, name: 'Roof' });
      rent = await api.createCategory({ group_id: group, name: 'Rent' });
      const incomeGroup = (await api.getCategoryGroups()).find(group => group.is_income);
      const income = await api.createCategory({group_id: incomeGroup.id, name: 'Household inflows', is_income: true});
      await api.addTransactions(bank, [{date: '2026-03-31', payee_name: 'Opening', amount: 100000, category: income}]);
    });
    await api.setBudgetAmount('2026-03', roof, 20000);
    await api.setBudgetAmount('2026-03', rent, 62500);
    await api.updateNote(roof, '#template 1000 by 2026-06');
    const april = await api.getBudgetMonth('2026-04');
    const first = await api.getCategoryTemplateAmount('2026-04', roof);
    assert.equal(april.toBudget, 17500);
    assert.equal(first, 26667);
    await api.setBudgetAmount('2026-04', roof, 17500);
    const next = await api.getCategoryTemplateAmount('2026-05', roof);
    assert.equal(next, 31250);
    console.log('PASS Actual 26.12.0: $266.67 needed, $175 assignable, then $312.50 needed in May.');
  } finally {
    await api.shutdown();
    fs.rmSync(dir, {recursive: true, force: true});
  }
}
main().catch(error => { console.error(error); process.exitCode = 1; });
