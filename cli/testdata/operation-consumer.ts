import type { Request as CashRequest, Response as CashResponse } from './set-opening-cash';
import type { Response as RecordsResponse } from './budget-records';
import type { Request as Selection } from './use-budget-cash';
import type { Request as Forecast, Response as ForecastResponse } from './forecast';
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
const linkWithStringRevision: Selection = { action: 'link', scenario: 'demo', revision: '1', month: '2026-01' };
// @ts-expect-error revisions on the wire are canonical strings, never numbers
const linkWithNumericRevision: Selection = { action: 'link', scenario: 'demo', revision: 1, month: '2026-01' };
void linkWithStringRevision;
void linkWithNumericRevision;
declare const forecastReply: ForecastResponse;
if (!forecastReply.ok) {
  const source: string | undefined = forecastReply.error.source;
  const line: number | undefined = forecastReply.error.line;
  const column: number | undefined = forecastReply.error.column;
  // @ts-expect-error a source label is a filename or stdin
  const numericSource: number | undefined = forecastReply.error.source;
  // @ts-expect-error semantic errors can omit a syntax location
  const requiredLine: number = forecastReply.error.line;
}
declare const projection: Forecast;
if ('plan' in projection) {
  const horizon: number = projection.months;
}

const interest: Interest['interest']['amount'] = { currency: 'USD', amount: '0.01' };
// @ts-expect-error brokerage interest is also a decimal string, with its positive range checked by the CLI
const badInterest: Interest['interest']['amount'] = { currency: 'USD', amount: 0.01 };

import type { Response as HouseholdCurrencyResponse } from './household-currency-report';
declare const currencyResponse: HouseholdCurrencyResponse;
if (currencyResponse.ok) {
  const value = currencyResponse.result.netWorth;
  if (value.status === 'known') {
    const amount: string = value.value.amount;
    // @ts-expect-error a known amount has no missing-input reason
    value.reason;
    void amount;
  } else {
    const reason: string = value.reason;
    // @ts-expect-error an unknown amount does not carry a value
    value.value;
    void reason;
  }
}

import type { Result as CurrencySecurityReport } from './currency-security-report';
declare const securityReport: CurrencySecurityReport;
const perSecurityAmount: string = securityReport.rows[0].gain.amount;
const annualReturn: number | undefined = securityReport.rows[0].annualizedMoneyWeightedReturn;
if (securityReport.filteredGain.status === 'known') {
  const subtotalCurrency: string = securityReport.filteredGain.value.currency;
} else {
  // @ts-expect-error an unknown translated gain has no monetary value
  securityReport.filteredGain.value.amount;
}

import type { Request as ClaimingRequest, Response as ClaimingResponse } from './compare-social-security-claiming';
const claimingRequest: ClaimingRequest = {
  spouses: [
    { birthDate: '1964-01-02', monthlyPia: { currency: 'USD', amount: '3000.00' }, deathMonth: '2044-01' },
    { birthDate: '1964-01-02', monthlyPia: { currency: 'USD', amount: '1000.00' }, deathMonth: '2055-01' },
  ],
  claimPairs: [{ aAgeMonths: 840, bAgeMonths: 744 }],
  annualRealDiscountRate: 0,
};
const singleClaimingRequest: ClaimingRequest = {
  spouses: [
    { birthDate: '1964-01-02', monthlyPia: { currency: 'USD', amount: '3000.00' }, deathMonth: '2044-01' },
  ],
  claimPairs: [{ aAgeMonths: 804 }],
};
void claimingRequest;
void singleClaimingRequest;
declare const claimingResponse: ClaimingResponse;
if (claimingResponse.ok) {
  const firstClaimRow = claimingResponse.result.pairs[0];
  if (firstClaimRow.status === 'complete') {
    const breakEven: string | null = firstClaimRow.breakEvenVsEarliestMonth;
    // @ts-expect-error breakEvenVsEarliestMonth is nullable when complete
    const nonNullBreakEven: string = firstClaimRow.breakEvenVsEarliestMonth;
    void breakEven;
    void nonNullBreakEven;
  } else {
    // @ts-expect-error unsupported rows omit breakEvenVsEarliestMonth
    const unsupportedBreakEven: string | null = firstClaimRow.breakEvenVsEarliestMonth;
    void unsupportedBreakEven;
  }
  if (claimingResponse.result.status === 'complete') {
    const aAge: number = claimingResponse.result.bestPair.aAgeMonths;
    if (claimingResponse.result.forecastInputs.status === 'available') {
      const origin: string = claimingResponse.result.forecastInputs.originMonth;
      void origin;
    } else {
      const reason: 'schedule_not_representable' = claimingResponse.result.forecastInputs.reason;
      // @ts-expect-error unavailable exports omit Plan arrays
      const badEarners: number = claimingResponse.result.forecastInputs.earners.length;
      void reason;
      void badEarners;
    }
    void aAge;
  } else {
    // @ts-expect-error unsupported comparisons withhold bestPair
    const missingBest: number = claimingResponse.result.bestPair.aAgeMonths;
    void missingBest;
  }
}

import type { Request as RMDScheduleRequest, Response as RMDScheduleResponse } from './compare-rmd-schedule';
const rmdRequest: RMDScheduleRequest = {
  ownerBirthDate: '1953-01-02',
  firstCalendarYear: 2026,
  years: 2,
  accounts: [
    {
      id: 'ira',
      type: 'traditional_ira',
      priorDecemberBalance: { currency: 'USD', amount: '265000.00' },
      annualReturnBps: 0,
    },
  ],
  qcdElections: [
    {
      accountId: 'ira',
      date: '2026-01-01',
      amount: { currency: 'USD', amount: '4000.00' },
      qualification: 'direct_eligible_charity_no_offset',
    },
  ],
};
const dualRmdRequest: RMDScheduleRequest = {
  owners: [
    { id: 'spouse-a', birthDate: '1953-01-02' },
    { id: 'spouse-b', birthDate: '1960-01-01' },
  ],
  firstCalendarYear: 2026,
  years: 1,
  accounts: [
    {
      id: 'ira-a',
      ownerId: 'spouse-a',
      type: 'traditional_ira',
      priorDecemberBalance: { currency: 'USD', amount: '265000.00' },
    },
    {
      id: 'ira-b',
      ownerId: 'spouse-b',
      type: 'traditional_ira',
      priorDecemberBalance: { currency: 'USD', amount: '246000.00' },
    },
  ],
};
void rmdRequest;
void dualRmdRequest;
declare const rmdResponse: RMDScheduleResponse;
if (rmdResponse.ok) {
  if (rmdResponse.result.status === 'complete') {
    const taxable: string = rmdResponse.result.totals.withQcd.taxableRmd.amount;
    const divisor: number | undefined = rmdResponse.result.rows[0].divisor;
    const ownerId: string | undefined = rmdResponse.result.rows[0].ownerId;
    void taxable;
    void divisor;
    void ownerId;
  } else {
    const code: string = rmdResponse.result.unsupportedElections[0].code;
    // @ts-expect-error unsupported RMD schedule comparisons omit totals
    const missingTotals: string = rmdResponse.result.totals.baseline.taxableRmd.amount;
    void code;
    void missingTotals;
  }
}

import type { Request as InheritedIRARequest, Response as InheritedIRAResponse } from './compare-inherited-ira';
const inheritedIRARequest: InheritedIRARequest = {
  accountType: 'traditional',
  priorDecemberBalance: { currency: 'USD', amount: '316000.00' },
  annualReturnBps: 0,
  ownerBirthDate: '1952-06-15',
  ownerDeathDate: '2026-04-01',
  beneficiaryBirthDate: '1972-06-15',
  beneficiaryClass: 'non_edb',
};
void inheritedIRARequest;
declare const inheritedIRAResponse: InheritedIRAResponse;
if (inheritedIRAResponse.ok) {
  if (inheritedIRAResponse.result.status === 'complete') {
    const rbd: boolean = inheritedIRAResponse.result.ruleSummary.ownerReachedRbd;
    const strat: 'minimum_only' | 'level_10_year' | 'lump_sum_year_10' = inheritedIRAResponse.result.schedules[0].strategy;
    const wd: string = inheritedIRAResponse.result.schedules[0].rows[0].withdrawal.amount;
    void rbd;
    void strat;
    void wd;
  } else {
    const code: string = inheritedIRAResponse.result.unsupportedElections[0].code;
    // @ts-expect-error unsupported inherited IRA results omit ruleSummary
    const missingSummary: boolean = inheritedIRAResponse.result.ruleSummary.ownerReachedRbd;
    void code;
    void missingSummary;
  }
}

import type { Request as DebtPayoffRequest, Response as DebtPayoffResponse } from './compare-debt-payoff';
const debtPayoffRequest: DebtPayoffRequest = {
  asOf: '2026-01-31',
  extraMonthlyPayment: { currency: 'USD', amount: '200.00' },
  customOrder: ['auto-small'],
  lumpSumPayments: [{ month: '2026-04', amount: { currency: 'USD', amount: '500.00' } }],
  inlineLoans: [
    {
      id: 'auto-small',
      balance: { currency: 'USD', amount: '2000.00' },
      apr: 0,
      minPayment: { currency: 'USD', amount: '100.00' },
      promo: { postPromoApr: 0.24, promoEndMonth: '2026-07', deferredInterest: true },
    },
  ],
};
void debtPayoffRequest;
declare const debtPayoffResponse: DebtPayoffResponse;
if (debtPayoffResponse.ok) {
  const av = debtPayoffResponse.result.avalanche;
  if (av.status === 'paid_off') {
    const months: number = av.monthsToDebtFree;
    const interest: string = av.totalInterestPaid.amount;
    const saved: string | null = av.interestSavedVsBaseline ? av.interestSavedVsBaseline.amount : null;
    void months;
    void interest;
    void saved;
  } else {
    const nullMonths: null = av.monthsToDebtFree;
    const nullSaved: null = av.interestSavedVsBaseline;
    // @ts-expect-error incomplete strategies have null totalInterestPaid
    const badInterest: string = av.totalInterestPaid.amount;
    void nullMonths;
    void nullSaved;
    void badInterest;
  }
  const custom = debtPayoffResponse.result.custom;
  if (custom && custom.status === 'paid_off') {
    const customMonths: number = custom.monthsToDebtFree;
    void customMonths;
  }
}

import type { Request as DebtVsInvestRequest, Response as DebtVsInvestResponse } from './compare-debt-vs-invest';
const debtVsInvestRequest: DebtVsInvestRequest = {
  asOf: '2026-01-31',
  extraMonthlyPayment: { currency: 'USD', amount: '200.00' },
  expectedAnnualReturnBps: 700,
  capitalGainsTaxRateBps: 1500,
  inlineLoans: [
    {
      id: 'mortgage',
      balance: { currency: 'USD', amount: '25000.00' },
      apr: 0.065,
      minPayment: { currency: 'USD', amount: '500.00' },
      marginalTaxDeductionRateBps: 2400,
    },
  ],
};
void debtVsInvestRequest;
declare const debtVsInvestResponse: DebtVsInvestResponse;
if (debtVsInvestResponse.ok) {
  const res = debtVsInvestResponse.result;
  if (res.status === 'complete') {
    const horizon: number = res.horizonMonths;
    const winner: 'pay_debt_first' | 'invest_extra' | 'tie' = res.winner;
    const delta: string = res.netWorthDelta.amount;
    const payNW: string = res.payDebtFirst.endingNetWorth.amount;
    const invNW: string = res.investExtra.endingNetWorth.amount;
    void horizon;
    void winner;
    void delta;
    void payNW;
    void invNW;
  } else {
    const nullHorizon: null = res.horizonMonths;
    const nullDelta: null = res.netWorthDelta;
    // @ts-expect-error incomplete debt-vs-invest results have null netWorthDelta
    const badDelta: string = res.netWorthDelta.amount;
    void nullHorizon;
    void nullDelta;
    void badDelta;
  }
}

import type { Request as RefinanceRequest, Response as RefinanceResponse } from './compare-mortgage-refinance';
const refinanceInline: RefinanceRequest = {
  asOf: '2026-01-31',
  currentBalance: { currency: 'USD', amount: '300000.00' },
  currentAnnualRate: 0.07,
  currentRemainingMonths: 264,
  newAnnualRate: 0.0575,
  newTermMonths: 360,
  closingCostMode: 'upfront_cash',
  closingCosts: { currency: 'USD', amount: '5000.00' },
  discountPoints: { currency: 'USD', amount: '1000.00' },
  currentPMI: { monthly: { currency: 'USD', amount: '0.00' }, months: 0 },
  newPMI: { monthly: { currency: 'USD', amount: '0.00' }, months: 0 },
  horizonMonths: 60,
  annualOpportunityRate: 0.05,
  federalTax: {
    marginalRateBps: 2400,
    itemizing: true,
    acquisitionDebtLimit: { currency: 'USD', amount: '750000.00' },
    unamortizedOldPoints: { currency: 'USD', amount: '2400.00' },
  },
};
const refinanceSaved: RefinanceRequest = {
  asOf: '2026-01-31',
  loanId: 'birch',
  currentAnnualRate: 0.07,
  currentRemainingMonths: 264,
  newAnnualRate: 0.0575,
  newTermMonths: 360,
  closingCostMode: 'rolled_in',
  closingCosts: { currency: 'USD', amount: '5000.00' },
  horizonMonths: 60,
};
const refinanceCashOutHPA: RefinanceRequest = {
  asOf: '2026-01-31',
  currentBalance: { currency: 'USD', amount: '300000.00' },
  currentAnnualRate: 0.07,
  currentRemainingMonths: 264,
  newAnnualRate: 0.0575,
  newTermMonths: 360,
  closingCostMode: 'upfront_cash',
  closingCosts: { currency: 'USD', amount: '5000.00' },
  cashOutAmount: { currency: 'USD', amount: '50000.00' },
  appraisedValue: { currency: 'USD', amount: '400000.00' },
  pmiDropRule: 'hpa_78_scheduled',
  currentPMI: { monthly: { currency: 'USD', amount: '0.00' }, months: 0 },
  newPMI: { monthly: { currency: 'USD', amount: '180.00' } },
  horizonMonths: 60,
};
// @ts-expect-error hpa_78_scheduled requires appraisedValue
const refinanceHPAMissingValue: RefinanceRequest = {
  asOf: '2026-01-31',
  currentBalance: { currency: 'USD', amount: '300000.00' },
  currentAnnualRate: 0.07,
  currentRemainingMonths: 264,
  newAnnualRate: 0.0575,
  newTermMonths: 360,
  closingCostMode: 'upfront_cash',
  closingCosts: { currency: 'USD', amount: '5000.00' },
  pmiDropRule: 'hpa_78_scheduled',
  horizonMonths: 60,
};
void refinanceCashOutHPA;
void refinanceHPAMissingValue;
const refinanceBoth: RefinanceRequest = {
  asOf: '2026-01-31',
  loanId: 'birch',
  // @ts-expect-error loanId and currentBalance are mutually exclusive
  currentBalance: { currency: 'USD', amount: '300000.00' },
  currentAnnualRate: 0.07,
  currentRemainingMonths: 264,
  newAnnualRate: 0.0575,
  newTermMonths: 360,
  closingCostMode: 'rolled_in',
  closingCosts: { currency: 'USD', amount: '5000.00' },
  horizonMonths: 60,
};
// @ts-expect-error a principal source is required
const refinanceNeither: RefinanceRequest = {
  asOf: '2026-01-31',
  currentAnnualRate: 0.07,
  currentRemainingMonths: 264,
  newAnnualRate: 0.0575,
  newTermMonths: 360,
  closingCostMode: 'rolled_in',
  closingCosts: { currency: 'USD', amount: '5000.00' },
  horizonMonths: 60,
};
void refinanceInline;
void refinanceSaved;
void refinanceBoth;
void refinanceNeither;
declare const refinanceResponse: RefinanceResponse;
if (refinanceResponse.ok) {
  const res = refinanceResponse.result;
  if (res.status === 'complete') {
    const horizonSaving: string = res.atHorizon.netWorthSavings.amount;
    const horizonNPV: string | undefined = res.atHorizon.npvSavings?.amount;
    const horizonAfterTax: string | undefined = res.atHorizon.afterTaxNetWorthSavings?.amount;
    const rev: number | null = res.netWorthReversalMonth;
    const npvRev: number | null | undefined = res.npvReversalMonth;
    const afterTaxBE: number | null | undefined = res.afterTaxBreakEvenMonth;
    const afterTaxRev: number | null | undefined = res.afterTaxReversalMonth;
    const proceeds: string | undefined = res.netCashProceeds?.amount;
    const ltvBps: number | undefined = res.newLtvBps;
    const derivedPmiMonths: number | undefined = res.derivedNewPmiMonths;
    // @ts-expect-error netWorthReversalMonth is nullable when complete
    const nonNullRev: number = res.netWorthReversalMonth;
    void horizonSaving;
    void horizonNPV;
    void horizonAfterTax;
    void rev;
    void npvRev;
    void afterTaxBE;
    void afterTaxRev;
    void proceeds;
    void ltvBps;
    void derivedPmiMonths;
    void nonNullRev;
  } else if (res.status === 'insufficient_input') {
    const missingPaths: Array<'/currentPMI' | '/newPMI'> = res.missing;
    // @ts-expect-error insufficient_input withholds savings
    const noHorizon: string = res.atHorizon.netWorthSavings.amount;
    // @ts-expect-error insufficient_input withholds newLtvBps
    const noLtv: number = res.newLtvBps;
    void missingPaths;
    void noHorizon;
    void noLtv;
  } else if (res.status === 'unsupported') {
    const reasonCodes: string[] = res.reasons;
    // @ts-expect-error unsupported withholds keep totals
    const noKeep: string = res.keep.monthlyPI.amount;
    void reasonCodes;
    void noKeep;
  } else {
    // @ts-expect-error no_outstanding_balance withholds savings
    const noRefi: string = res.refinance.monthlyPI.amount;
    void noRefi;
  }
}

import type { Request as RetirementStrategyRequest, Response as RetirementStrategyResponse } from './compare-retirement-strategy';
const rsInline: RetirementStrategyRequest = {
  firstCalendarYear: 2026,
  years: 1,
  household: {
    filingStatus: 'single',
    taxpayerBirthDates: ['1958-06-15'],
    baseAnnualSpending: { currency: 'USD', amount: '60000.00' },
  },
  strategies: [{ id: 'baseline', withdrawalOrder: 'taxable_first' }],
};
const rsSaved: RetirementStrategyRequest = {
  scenario: 'retire-base',
  strategies: [{ id: 'baseline', withdrawalOrder: 'taxable_first' }],
};
// @ts-expect-error scenario and household are mutually exclusive
const rsBoth: RetirementStrategyRequest = { ...rsInline, scenario: rsSaved.scenario };
// @ts-expect-error either scenario or household is required
const rsNeither: RetirementStrategyRequest = {
  firstCalendarYear: 2026,
  years: 1,
  strategies: [{ id: 'baseline', withdrawalOrder: 'taxable_first' }],
};
void rsInline;
void rsSaved;
void rsBoth;
void rsNeither;
declare const rsResponse: RetirementStrategyResponse;
if (rsResponse.ok) {
  const res = rsResponse.result;
  if (res.status === 'complete') {
    const firstYear: number = res.firstCalendarYear;
    const afterTax: string = res.strategies[0].summary.endingAfterTaxWealth.amount;
    const basis: 'statutory' | 'projected_indexed' = res.strategies[0].years[0].taxRuleBasis.federalBrackets;
    void firstYear;
    void afterTax;
    void basis;
  } else {
    const issueCode: string = res.issues[0].code;
    void issueCode;
  }
}

import type { Request as ProjectEquityCompRequest, Response as ProjectEquityCompResponse } from './project-equity-comp';
const eqInline: ProjectEquityCompRequest = {
  grant: {
    id: 'rsu-acme-2025',
    kind: 'rsu',
    symbol: 'ACME',
    owner: 'Alex',
    grantDate: '2025-02-15',
    totalShares: 1000,
    vestingSchedule: [{ id: 't1', vestDate: '2026-02-15', shares: 250 }],
  },
  taxContext: {
    taxYear: 2026,
    filingStatus: 'single',
    baselineOrdinaryTaxableIncome: { currency: 'USD', amount: '180000.00' },
  },
  event: {
    kind: 'rsu_vest',
    trancheIds: ['t1'],
    vestFmv: { currency: 'USD', amount: '210.03' },
  },
};
const eqSaved: ProjectEquityCompRequest = {
  grantId: 'rsu-acme-2025',
  taxContext: {
    taxYear: 2026,
    filingStatus: 'single',
    baselineOrdinaryTaxableIncome: { currency: 'USD', amount: '180000.00' },
  },
  event: {
    kind: 'rsu_vest',
    vestFmv: { currency: 'USD', amount: '210.03' },
  },
};
// @ts-expect-error grantId and grant are mutually exclusive
const eqBoth: ProjectEquityCompRequest = { ...eqInline, grantId: eqSaved.grantId };
// @ts-expect-error either grantId or grant is required
const eqNeither: ProjectEquityCompRequest = {
  taxContext: eqSaved.taxContext,
  event: eqSaved.event,
};
void eqInline;
void eqSaved;
void eqBoth;
void eqNeither;
declare const eqResponse: ProjectEquityCompResponse;
if (eqResponse.ok) {
  const res = eqResponse.result;
  if (res.status === 'complete') {
    if (res.eventKind === 'rsu_vest') {
      const gap: string = res.rsuVest.withholdingGap.amount;
      void gap;
    } else if (res.eventKind === 'iso_exercise_hold') {
      const amt: string = res.isoExerciseHold.amtOwed.amount;
      void amt;
    } else if (res.eventKind === 'iso_qualifying_sale') {
      const net: string = res.isoQualifyingSale.netSaleProceeds.amount;
      void net;
    } else {
      const disp: 'qualifying' | 'disqualifying' = res.esppSale.disposition;
      void disp;
    }
  } else {
    const code: string = res.issues[0].code;
    void code;
  }
}

import type { Request as ProjectRealEstateRequest, Response as ProjectRealEstateResponse } from './project-real-estate';
const reInline: ProjectRealEstateRequest = {
  property: {
    id: 'home-oak-ave',
    name: 'Oak Avenue Residence',
    kind: 'primary_residence',
    owner: 'Alex',
    purchaseDate: '2019-06-01',
    purchasePrice: { currency: 'USD', amount: '400000.00' },
    closingCosts: { currency: 'USD', amount: '10000.00' },
    landValue: { currency: 'USD', amount: '80000.00' },
    capitalImprovements: { currency: 'USD', amount: '40000.00' },
    primaryResidenceStartDate: '2019-06-01',
    primaryResidenceEndDate: '2026-07-15',
  },
  loanPayoffBalance: { currency: 'USD', amount: '220000.00' },
  taxContext: {
    taxYear: 2026,
    filingStatus: 'single',
    baselineOrdinaryTaxableIncome: { currency: 'USD', amount: '150000.00' },
    baselineMagi: { currency: 'USD', amount: '166100.00' },
  },
  sale: {
    saleDate: '2026-07-15',
    grossSaleProceeds: { currency: 'USD', amount: '850000.00' },
    sellingCosts: { currency: 'USD', amount: '50000.00' },
  },
};
const reSaved: ProjectRealEstateRequest = {
  propertyId: 'rental-maple-duplex',
  taxContext: {
    taxYear: 2026,
    filingStatus: 'single',
    baselineOrdinaryTaxableIncome: { currency: 'USD', amount: '180000.00' },
    baselineMagi: { currency: 'USD', amount: '196100.00' },
  },
  sale: {
    saleDate: '2026-06-15',
    grossSaleProceeds: { currency: 'USD', amount: '620000.00' },
    sellingCosts: { currency: 'USD', amount: '37200.00' },
  },
};
// @ts-expect-error propertyId and property are mutually exclusive
const reBoth: ProjectRealEstateRequest = { ...reInline, propertyId: reSaved.propertyId };
// @ts-expect-error either propertyId or property is required
const reNeither: ProjectRealEstateRequest = {
  taxContext: reSaved.taxContext,
  sale: reSaved.sale,
};
void reInline;
void reSaved;
void reBoth;
void reNeither;
declare const reResponse: ProjectRealEstateResponse;
if (reResponse.ok) {
  const res = reResponse.result;
  if (res.status === 'complete') {
    const net: string = res.projection.netSaleProceeds.amount;
    const term: 'long_term' | 'short_term' = res.projection.capitalGainTerm;
    const eligible: boolean = res.projection.section121Eligible;
    void net;
    void term;
    void eligible;
  } else {
    const code: string = res.issues[0].code;
    void code;
  }
}

import type { Response as SavedForecastReceiptResponse } from './saved-forecast-receipt';
import type { Request as ReplayForecastRequest } from './replay-forecast';
declare const receiptResponse: SavedForecastReceiptResponse;
if (receiptResponse.ok) {
  const receiptVersion: number = receiptResponse.result.receiptVersion;
  const scenarioRevision: string = receiptResponse.result.scenarioRevision;
  // @ts-expect-error scenarioRevision is a canonical string token, not a number
  const numericScenarioRevision: number = receiptResponse.result.scenarioRevision;
  const replayReq: ReplayForecastRequest = receiptResponse.result;
  void receiptVersion;
  void scenarioRevision;
  void numericScenarioRevision;
  void replayReq;
}
