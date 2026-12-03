const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const assert = require('node:assert/strict');
const packageName = process.env.ACTUAL_API || '@actual-app/api';
const api = require(packageName);
const { version } = require(packageName + '/package.json');
assert.equal(version, '26.12.0');
async function main() {
 const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'planfi-review-budget-peer-'));
 try {
   await api.init({dataDir: dir});
   let checking;
   await api.runImport('Reviewed spending', async () => {
     checking = await api.createAccount({name: 'Checking'});
     const expenses = await api.createCategoryGroup({name: 'Household expenses', is_income: false});
     const groceries = await api.createCategory({name:'Groceries', group_id:expenses});
     const roof = await api.createCategory({name:'Roof', group_id:expenses});
     const group = (await api.getCategoryGroups()).find(g => g.is_income);
     const wage = await api.createCategory({name:'Wages', group_id: group.id, is_income:true});
     await api.addTransactions(checking, [
       {date:'2026-01-01',payee_name:'Opening',amount:300000,category:wage},
       {date:'2026-01-15',payee_name:'Grocer',amount:-60000,category:groceries},
       {date:'2026-02-02',payee_name:'Grocer',amount:-50000,category:groceries},
       {date:'2026-02-24',payee_name:'Grocer refund',amount:5000,category:groceries},
       {date:'2026-02-26',payee_name:'Roof repair',amount:-100000,category:roof},
     ]);
   });
   const [jan, feb] = await Promise.all(['2026-01','2026-02'].map(m => api.getBudgetMonth(m)));
   const net = (m,c) => -m.categoryGroups.flatMap(g=>g.categories||[]).find(row=>row.name===c).spent;
   const money = await api.getAccountBalance(checking,new Date('2026-02-28T12:00:00Z'));
   const ledger = {source:'Actual Budget '+version, janGroceryCents:net(jan,'Groceries'), febGroceryCents:net(feb,'Groceries'), febRoofCents:net(feb,'Roof'), febClosingCents:money};
   assert.deepEqual([ledger.janGroceryCents,ledger.febGroceryCents,ledger.febRoofCents,money],[60000,45000,100000,95000]);
   console.log(JSON.stringify(ledger));
 } finally {await api.shutdown();fs.rmSync(dir,{recursive:true,force:true});}
}
main().catch(e=>{console.error(e);process.exitCode=1;});
