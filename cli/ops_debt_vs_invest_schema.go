package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

func init() {
	registerOperationSchema("compare-debt-vs-invest", debtVsInvestContractSchema)
}

func debtVsInvestContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	loanID := schema{"type": "string", "pattern": "^[a-z0-9][a-z0-9-]{0,63}$"}
	month := schema{"type": "string", "pattern": "^[0-9]{4}-(0[1-9]|1[0-2])$"}
	apr := schema{"type": "number", "minimum": 0, "maximum": 1, "multipleOf": 0.000001}
	bpsInt := schema{"type": "integer", "minimum": 0, "maximum": 10000}
	nonnegUSD := func() schema {
		return objectSchema(schema{
			"currency": schema{"type": "string", "const": "USD"},
			"amount":   schema{"type": "string", "pattern": `^((0|[1-9][0-9]*)(\.[0-9]{1,2})?|-0(\.0{1,2})?)$`},
		}, "currency", "amount")
	}
	positiveUSD := func() schema {
		return schema{"allOf": []schema{planwire.USDSchema(), {"properties": schema{"amount": schema{"not": schema{"pattern": `^(-|0(\.0{1,2})?$)`}}}}}}
	}
	nullable := func(inner schema) schema {
		return schema{"oneOf": []schema{inner, {"type": "null"}}}
	}

	fields["asOf"] = schema{"type": "string", "format": "date"}
	fields["expectedAnnualReturnBps"] = bpsInt
	fields["capitalGainsTaxRateBps"] = bpsInt

	if request {
		fields["extraMonthlyPayment"] = nonnegUSD()
		saved := fields["savedLoans"].(schema)["items"].(schema)["properties"].(schema)
		saved["loanId"] = loanID
		saved["apr"] = apr
		saved["minPayment"] = nonnegUSD()
		saved["marginalTaxDeductionRateBps"] = bpsInt
		inline := fields["inlineLoans"].(schema)["items"].(schema)["properties"].(schema)
		inline["id"] = loanID
		inline["balance"] = positiveUSD()
		inline["apr"] = apr
		inline["minPayment"] = nonnegUSD()
		inline["marginalTaxDeductionRateBps"] = bpsInt
		root["anyOf"] = []schema{
			{"required": []string{"savedLoans"}},
			{"required": []string{"inlineLoans"}},
		}
		return
	}

	monthsInt := schema{"type": "integer", "minimum": 1, "maximum": 1200}
	winnerEnum := schema{"type": "string", "enum": []string{"pay_debt_first", "invest_extra", "tie"}}

	refinePath := func(s schema) schema {
		pf := s["properties"].(schema)
		pf["monthsToDebtFree"] = monthsInt
		pf["debtFreeMonth"] = month
		pf["totalInterestPaid"] = nonnegUSD()
		pf["totalInterestTaxSavings"] = nonnegUSD()
		pf["netInterestCost"] = nonnegUSD()
		pf["totalInvested"] = nonnegUSD()
		pf["endingInvestmentGross"] = nonnegUSD()
		pf["endingUnrealizedGain"] = nonnegUSD()
		pf["capitalGainsTax"] = nonnegUSD()
		pf["endingInvestmentAfterTax"] = nonnegUSD()
		pf["endingDebtBalance"] = nonnegUSD()
		pf["endingNetWorth"] = planwire.USDSchema()
		return s
	}

	payDebtSchema := refinePath(fields["payDebtFirst"].(schema))
	investExtraSchema := refinePath(fields["investExtra"].(schema))

	fields["status"] = schema{"type": "string", "enum": []string{"complete", "insufficient_payment", "horizon_exceeded"}}
	fields["monthlyBudget"] = nonnegUSD()
	fields["horizonMonths"] = nullable(monthsInt)
	fields["horizonMonth"] = nullable(month)
	fields["monthsSimulated"] = schema{"type": "integer", "minimum": 0, "maximum": 1200}
	fields["winner"] = nullable(winnerEnum)
	fields["netWorthDelta"] = nullable(planwire.USDSchema())
	fields["payDebtFirst"] = nullable(payDebtSchema)
	fields["investExtra"] = nullable(investExtraSchema)
	fields["remainingLoanIds"] = schema{"type": "array", "items": loanID}
	fields["exclusions"] = schema{"type": "array", "minItems": 2, "items": schema{"type": "string"}}

	root["oneOf"] = []schema{
		{
			"properties": schema{
				"status":           schema{"const": "complete"},
				"horizonMonths":    monthsInt,
				"horizonMonth":     month,
				"winner":           winnerEnum,
				"netWorthDelta":    planwire.USDSchema(),
				"payDebtFirst":     payDebtSchema,
				"investExtra":      investExtraSchema,
				"remainingLoanIds": schema{"type": "array", "maxItems": 0, "items": loanID},
			},
			"required": []string{"status", "horizonMonths", "horizonMonth", "winner", "netWorthDelta", "payDebtFirst", "investExtra", "remainingLoanIds"},
		},
		{
			"properties": schema{
				"status":           schema{"type": "string", "enum": []string{"insufficient_payment", "horizon_exceeded"}},
				"horizonMonths":    schema{"type": "null"},
				"horizonMonth":     schema{"type": "null"},
				"winner":           schema{"type": "null"},
				"netWorthDelta":    schema{"type": "null"},
				"payDebtFirst":     schema{"type": "null"},
				"investExtra":      schema{"type": "null"},
				"remainingLoanIds": schema{"type": "array", "minItems": 1, "items": loanID},
			},
			"required": []string{"status", "horizonMonths", "horizonMonth", "winner", "netWorthDelta", "payDebtFirst", "investExtra", "remainingLoanIds"},
		},
	}
}
