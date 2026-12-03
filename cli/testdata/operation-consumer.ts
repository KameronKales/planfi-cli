import type { Request as CashRequest, Response as CashResponse } from './set-opening-cash';
import type { Response as RecordsResponse } from './budget-records';
import type { Request as Selection } from './use-budget-cash';
import type { Request as Forecast } from './forecast';
import type { Request as Interest } from './post-brokerage-interest';

const cash: CashRequest = { date: '2026-01-01', amount: { currency: 'USD', amount: '100.01' } };
// @ts-expect-error amounts on this operation are decimal strings
const numeric: CashRequest = { date: cash.date, amount: { currency: 'USD', amount: 10001 } };
// @ts-expect-error USD is the only valid opening-cash currency
const euro: CashRequest = { date: cash.date, amount: { currency: 'EUR', amount: '100.01' } };

declare const reply: RecordsResponse;
if (reply.ok && reply.result.openingCash.status === 'known') {
  const amount: string = reply.result.openingCash.value.amount.amount;
}
if (reply.ok && reply.result.openingCash.status === 'unknown') {
  // @ts-expect-error an unknown observation has no observed value
  reply.result.openingCash.value;
}
declare const save: CashResponse;
if (!save.ok) {
  const code: string = save.error.code;
  // @ts-expect-error error envelopes carry no result
  save.result;
}
const status: Selection = { action: 'status', scenario: 'demo' };
// @ts-expect-error a linking write requires a revision
const link: Selection = { action: 'link', scenario: 'demo' };
declare const projection: Forecast;
if ('plan' in projection) {
  const horizon: number = projection.months;
}

const interest: Interest['interest']['amount'] = { currency: 'USD', amount: '0.01' };
// @ts-expect-error brokerage interest is also a decimal string, with its positive range checked by the CLI
const badInterest: Interest['interest']['amount'] = { currency: 'USD', amount: 0.01 };
