const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const api = require(process.env.ACTUAL_API || '@actual-app/api');

async function main() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'planfi-monthly-target-'));
  try {
    await api.init({dataDir: dir});
    let food;
    await api.runImport('Monthly target and funding', async () => {
      const bank = await api.createAccount({name: 'Checking'});
      const group = await api.createCategoryGroup({name: 'Family'});
      food = await api.createCategory({name: 'Groceries', group_id: group});
      const incomeGroup = (await api.getCategoryGroups()).find(g => g.is_income);
      const wages = await api.createCategory({name: 'Household inflows', group_id: incomeGroup.id, is_income: true});
      await api.addTransactions(bank, [
        {date: '2025-12-01', payee_name: 'Opening', amount: 100000, category: wages},
        {date: '2026-01-03', payee_name: 'Grocer', amount: -41000, category: food},
        {date: '2026-01-15', payee_name: 'Refund', amount: 2000, category: food},
      ]);
    });
    await api.setBudgetAmount('2025-12', food, 7500);
    await api.setBudgetAmount('2026-01', food, 25000);
    await api.updateNote(food, '#template 400');
    const jan = await api.getBudgetMonth('2026-01');
    const category = jan.categoryGroups.flatMap(g => g.categories || []).find(c => c.id === food);
    assert.equal(-category.spent, 39000);
    assert.equal(category.balance, -6500);
    assert.equal(await api.getCategoryTemplateAmount('2026-01', food), 40000);
    // This household compares a separately chosen monthly spending limit to the posted amount.
    assert.equal(40000 + category.spent, 1000);
    console.log('PASS Actual 26.12.0: $400 reviewed target input, $390 net spending, $10 variance and a $65 envelope deficit.');
  } finally {
    await api.shutdown();
    fs.rmSync(dir, {recursive: true, force: true});
  }
}
main().catch(error => {console.error(error); process.exitCode = 1;});
