const peer = require(process.argv[2] || 'mortgage-js');
const cases = [
  ['standard', 100000, 19000, 0.012, 0],
  ['prepaid', 100000, 19000, 0.012, 500],
  ['20_percent_down', 100000, 20000, 0.012, 0],
  ['NerdWallet_lower_rate', 330000, 30000, 0.0046, 0],
  ['NerdWallet_upper_rate', 330000, 30000, 0.015, 0],
];
const result = {};
for (const [key, price, down, premiumRate, extra] of cases) {
  const quote = peer.calculatePayment(price, down, 0.06, 120, 0, 0, premiumRate, true, 0.20, extra);
  const rows = quote.paymentSchedule;
  result[key] = { openingInstallment: quote.total.toFixed(2), mortgageInsurance: quote.mortgageInsurance.toFixed(2), principalAndInterestWithExtra:quote.principalAndInterest.toFixed(2), firstSixPrincipal: rows.slice(0,6).map(row=>row.balance.toFixed(2)) };
}
console.log(JSON.stringify(result,null,2));
