// Install @actual-app/api@26.12.0 beside this script or set ACTUAL_API to its path.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const api = require(process.env.ACTUAL_API || '@actual-app/api');

async function main() {
  const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'planfi-actual-'));
  try {
    await api.init({dataDir});
    let checking;
    await api.runImport('Split and refund', async () => {
      checking = await api.createAccount({name: 'Checking'});
      const group = await api.createCategoryGroup({name: 'Household expenses', is_income: false});
      const food = await api.createCategory({name: 'Food', group_id: group});
      const household = await api.createCategory({name: 'Household', group_id: group});
      const incomeGroup = (await api.getCategoryGroups()).find(g => g.is_income);
      const wage = await api.createCategory({name: 'Wages', group_id: incomeGroup.id, is_income: true});
      await api.addTransactions(checking, [
        {date:'2024-01-01', payee_name:'Opening', amount:100000, category:wage},
        {date:'2024-01-10', payee_name:'Pay', amount:20000, category:wage},
        {date:'2024-01-16', payee_name:'Market', amount:-7550,
          subtransactions:[{amount:-5000, category:food}, {amount:-2550, category:household}]},
        {date:'2024-01-20', payee_name:'Market refund', amount:1000, category:food}
      ]);
    });
    const result = await api.getBudgetMonth('2024-01');
    const cats = result.categoryGroups.flatMap(g => g.categories || []);
    assert.equal(cats.find(c => c.name === 'Food').spent, -4000);
    assert.equal(cats.find(c => c.name === 'Household').spent, -2550);
    assert.equal(result.totalSpent, -6550);
    assert.equal(await api.getAccountBalance(checking, new Date('2024-01-31T12:00:00Z')), 113450);
    console.log('PASS Actual 26.12.0: $40 food, $25.50 household, $65.50 net spending, $1,134.50 cash');
  } finally {
    await api.shutdown();
    fs.rmSync(dataDir, {recursive:true, force:true});
  }
}
main().catch(err => { console.error(err); process.exitCode = 1; });
