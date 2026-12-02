const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const api = require(process.env.ACTUAL_API || '@actual-app/api');

async function main() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'planfi-envelope-'));
  try {
    await api.init({dataDir:dir});
    let bank, car, groceries;
    await api.runImport('Fund categories', async () => {
      bank = await api.createAccount({name:'Checking'});
      const group = await api.createCategoryGroup({name:'Household purposes'});
      car = await api.createCategory({group_id:group,name:'Car repairs'});
      groceries = await api.createCategory({group_id:group,name:'Food'});
      const incomeGroup = (await api.getCategoryGroups()).find(g => g.is_income);
      const income = await api.createCategory({group_id:incomeGroup.id,name:'Household income',is_income:true});
      await api.addTransactions(bank,[{date:'2024-01-01',payee_name:'Opening',amount:100000,category:income},
        {date:'2024-01-15',payee_name:'Shop',amount:-15000,category:groceries}]);
    });
    await api.setBudgetAmount('2024-01',car,30000);
    await api.setBudgetAmount('2024-01',groceries,20000);
    await api.setBudgetAmount('2024-02',car,-2500);
    await api.setBudgetAmount('2024-02',groceries,2500);
    for (const [month,a,b] of [['2024-01',30000,5000],['2024-02',27500,7500]]) {
      const data = await api.getBudgetMonth(month);
      const cats = data.categoryGroups.flatMap(g=>g.categories || []);
      assert.equal(cats.find(c=>c.id===car).balance,a);
      assert.equal(cats.find(c=>c.id===groceries).balance,b);
      assert.equal(data.toBudget,50000);
    }
    assert.equal(await api.getAccountBalance(bank,new Date('2024-02-29T12:00:00Z')),85000);
    console.log('PASS Actual 26.12.0: $850 cash = $500 unassigned + $275 repairs + $75 groceries after rollover and move');
  } finally {
    await api.shutdown();
    fs.rmSync(dir,{recursive:true,force:true});
  }
}
main().catch(e=>{console.error(e);process.exitCode=1;});
