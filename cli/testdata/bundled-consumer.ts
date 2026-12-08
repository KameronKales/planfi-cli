import { PlanFiClient, usd } from './client';
import type {
  BudgetRecordsResult,
  CompareMortgageRefinanceRequest,
  ForecastRequest,
  ForecastResult,
  HouseholdCurrencyReportResult,
  OperationMap,
  OperationName,
  OperationResponse,
  Plan,
  SetOpeningCashRequest,
  UseBudgetCashRequest,
} from './planfi-all';
import type {
  ForecastRequest as ForecastDomainRequest,
  ForecastResult as ForecastDomainResult,
  OperationMap as ForecastOperationMap,
  Plan as ForecastDomainPlan,
} from './planfi-forecast';

async function verifyUntypedClient(): Promise<void> {
  const client = new PlanFiClient();
  const opened: unknown = await client.call('set-opening-cash', {
    date: '2026-01-01',
    amount: usd('1500.00'),
  });
  const records: unknown = await client.call('budget-records');
  const sample = await client.sample<ForecastRequest>('forecast');
  const rows = await client.call<ForecastRequest, ForecastResult>('forecast', sample);
  const schema = await client.schema('plan');
  const netWorth: string = rows[0].netWorth.amount;
  void opened;
  void records;
  void schema;
  void netWorth;
}

async function verifyTypedAllClient(): Promise<void> {
  const client = new PlanFiClient<OperationMap>();
  const sample = await client.sample('forecast');
  const rows = await client.call('forecast', sample);
  const netWorth: string = rows[0].netWorth.amount;

  const records = await client.call('budget-records');
  if (records.openingCash.status === 'known') {
    const amount: string = records.openingCash.value.amount.amount;
    void amount;
  } else {
    // @ts-expect-error unknown openingCash has no value
    records.openingCash.value;
  }

  const activeScenarios = await client.call('list-scenarios');
  const allScenarios = await client.call('list-scenarios', { includeArchived: true });
  void activeScenarios;
  void allScenarios;

  const cashReq: SetOpeningCashRequest = {
    date: '2026-01-01',
    amount: usd('100.01'),
  };
  await client.call('set-opening-cash', cashReq);

  // @ts-expect-error set-opening-cash requires a request body
  await client.call('set-opening-cash');

  // @ts-expect-error amounts on USD operations are decimal strings
  await client.call('set-opening-cash', { date: '2026-01-01', amount: { currency: 'USD', amount: 100.01 } });

  // @ts-expect-error USD is the only valid opening-cash currency
  await client.call('set-opening-cash', { date: '2026-01-01', amount: { currency: 'EUR', amount: '100.01' } });

  // @ts-expect-error unknown operation name is rejected at compile time
  await client.call('typo', {});

  // @ts-expect-error unknown operation name is rejected for sample()
  await client.sample('typo');

  const planSchema = await client.schema('plan');
  void planSchema;
  void netWorth;
}

async function verifyTypedDomainClient(): Promise<void> {
  const client = new PlanFiClient<ForecastOperationMap>();
  const sample: ForecastDomainRequest = await client.sample('forecast');
  const rows: ForecastDomainResult = await client.call('forecast', sample);
  const netWorth: string = rows[0].netWorth.amount;

  // @ts-expect-error budget-records is outside the forecast domain bundle
  await client.call('budget-records');

  void netWorth;
}

const opName: OperationName = 'forecast';
// @ts-expect-error non-catalog operation name is not assignable to OperationName
const badOpName: OperationName = 'not-an-operation';
void opName;
void badOpName;

declare const sharedPlan: Plan;
const domainPlan: ForecastDomainPlan = sharedPlan;
void domainPlan;

declare const wrappedForecast: OperationResponse<ForecastResult>;
if (wrappedForecast.ok) {
  const rowCount: number = wrappedForecast.result.length;
  void rowCount;
} else {
  const code: string = wrappedForecast.error.code;
  // @ts-expect-error error envelope has no result
  wrappedForecast.result;
  void code;
}

declare const budgetRes: BudgetRecordsResult;
if (budgetRes.openingCash.status === 'known') {
  const opening: string = budgetRes.openingCash.value.amount.amount;
  void opening;
}

declare const currencyRes: HouseholdCurrencyReportResult;
if (currencyRes.netWorth.status === 'known') {
  const total: string = currencyRes.netWorth.value.amount;
  void total;
} else {
  const reason: string = currencyRes.netWorth.reason;
  // @ts-expect-error unknown CurrencyValue has no value
  currencyRes.netWorth.value;
  void reason;
}

const linkStatus: UseBudgetCashRequest = { action: 'status', scenario: 'demo' };
// @ts-expect-error linking write requires a revision
const linkMissingRev: UseBudgetCashRequest = { action: 'link', scenario: 'demo' };
void linkStatus;
void linkMissingRev;

// @ts-expect-error loanId and currentBalance are mutually exclusive
const refiBoth: CompareMortgageRefinanceRequest = {
  asOf: '2026-01-31',
  loanId: 'birch',
  currentBalance: usd('300000.00'),
  currentAnnualRate: 0.07,
  currentRemainingMonths: 264,
  newAnnualRate: 0.0575,
  newTermMonths: 360,
  closingCostMode: 'rolled_in',
  closingCosts: usd('5000.00'),
  horizonMonths: 60,
};
void refiBoth;

void verifyUntypedClient;
void verifyTypedAllClient;
void verifyTypedDomainClient;
