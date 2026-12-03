// Run with @actual-app/api 26.12.0, independent of the PlanFi executable.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const api = require("@actual-app/api");

async function main() {
  const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), "merchant-rules-"));
  try {
    await api.init({dataDir});
    let checking, groceries;
    await api.runImport("Repeat merchant categories", async () => {
      checking = await api.createAccount({name: "Checking"});
      const group = await api.createCategoryGroup({name: "Household"});
      groceries = await api.createCategory({name: "Groceries", group_id: group});
      const income = (await api.getCategoryGroups()).find(item => item.is_income);
      const opening = await api.createCategory({name: "Opening funds", group_id: income.id, is_income: true});
      await api.addTransactions(checking, [{date: "2024-01-01", amount: 50000, payee_name: "Opening", category: opening}]);
    });
    await api.createRule({
      stage: null, conditionsOp: "and",
      conditions: [{field: "imported_payee", op: "contains", value: "Rowan Market"}],
      actions: [{field: "category", op: "set", value: groceries}],
    });
    const purchases = [
      {date: "2024-01-08", imported_id: "MARKET01", amount: -3200, imported_payee: "Rowan Market POS 0001"},
      {date: "2024-01-16", imported_id: "MARKET02", amount: -4800, imported_payee: "Rowan Market POS 0002"},
    ];
    for (const purchase of [...purchases, purchases[1]]) {
      const result = await api.importTransactions(checking, [{...purchase, payee_name: purchase.imported_payee}]);
      assert.deepEqual(result.errors, []);
    }
    const month = await api.getBudgetMonth("2024-01");
    const category = month.categoryGroups.flatMap(group => group.categories || []).find(item => item.id === groceries);
    const balance = await api.getAccountBalance(checking, new Date("2024-01-31T12:00:00Z"));
    assert.equal(category.spent, -8000);
    assert.equal(balance, 42000);
    console.log("Actual Budget 26.12.0: groceries spent 8000 cents; account cash 42000 cents after replay");
  } finally {
    await api.shutdown();
    fs.rmSync(dataDir, {recursive: true, force: true});
  }
}
main().catch(error => { console.error(error); process.exitCode = 1; });
