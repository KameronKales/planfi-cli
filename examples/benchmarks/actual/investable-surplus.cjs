// Attach Actual 26.12.0 from ACTUAL_API or install the pinned package locally.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const packageName = process.env.ACTUAL_API || '@actual-app/api';
const api = require(packageName);
const version = require(packageName + '/package.json').version;

async function run() {
  assert.equal(version, '26.12.0');
  const scratch = fs.mkdtempSync(path.join(os.tmpdir(), 'planfi-surplus-'));
  let checking, rent, roof;
  try {
    await api.init({dataDir: scratch});
    await api.runImport('Operating cash and protected funds', async () => {
      checking = await api.createAccount({name:'Checking'});
      const group = await api.createCategoryGroup({name:'Expenses'});
      rent = await api.createCategory({group_id:group,name:'Rent'});
      roof = await api.createCategory({group_id:group,name:'Roof'});
      const incomeGroup = (await api.getCategoryGroups()).find(g => g.is_income);
      const income = await api.createCategory({group_id:incomeGroup.id,name:'Opening balance',is_income:true});
      await api.addTransactions(checking,[
        {date:'2026-01-01',payee_name:'Opening',amount:250000,category:income},
        {date:'2026-01-05',payee_name:'January rent',amount:-110000,category:rent}
      ]);
    });
    await api.setBudgetAmount('2026-01',rent,110000);
    await api.setBudgetAmount('2026-01',roof,20000);
    const budget = await api.getBudgetMonth('2026-01');
    const purposes = budget.categoryGroups.flatMap(g=>g.categories||[]);
    const result = {
      peer:'Actual Budget '+version,
      closingCashCents:await api.getAccountBalance(checking,new Date('2026-01-31T12:00:00Z')),
      toBudgetCents:budget.toBudget,
      rentCents:purposes.find(c=>c.id===rent).balance,
      roofCents:purposes.find(c=>c.id===roof).balance
    };
    assert.deepEqual([result.closingCashCents,result.toBudgetCents,result.rentCents,result.roofCents],[140000,120000,0,20000]);
    console.log(JSON.stringify(result));
  } finally {
    await api.shutdown();
    fs.rmSync(scratch,{recursive:true,force:true});
  }
}
run().catch(err=>{console.error(err);process.exitCode=1;});
