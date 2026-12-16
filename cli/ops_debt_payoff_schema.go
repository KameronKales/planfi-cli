package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

func init() {
	registerOperationSchema("compare-debt-payoff", debtPayoffContractSchema)
}

func debtPayoffContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	loanID := schema{"type": "string", "pattern": "^[a-z0-9][a-z0-9-]{0,63}$"}
	month := schema{"type": "string", "pattern": "^[0-9]{4}-(0[1-9]|1[0-2])$"}
	apr := schema{"type": "number", "minimum": 0, "maximum": 1, "multipleOf": 0.000001}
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
	if request {
		promoSchema := func() schema {
			return objectSchema(schema{
				"postPromoApr":     apr,
				"promoEndMonth":    month,
				"deferredInterest": schema{"type": "boolean"},
			}, "postPromoApr", "promoEndMonth")
		}
		fields["extraMonthlyPayment"] = nonnegUSD()
		fields["customOrder"] = schema{"type": "array", "minItems": 1, "uniqueItems": true, "items": loanID}
		fields["lumpSumPayments"] = schema{"type": "array", "items": objectSchema(schema{
			"month":  month,
			"amount": positiveUSD(),
		}, "month", "amount")}
		saved := fields["savedLoans"].(schema)["items"].(schema)["properties"].(schema)
		saved["loanId"] = loanID
		saved["apr"] = apr
		saved["minPayment"] = nonnegUSD()
		saved["promo"] = promoSchema()
		inline := fields["inlineLoans"].(schema)["items"].(schema)["properties"].(schema)
		inline["id"] = loanID
		inline["balance"] = positiveUSD()
		inline["apr"] = apr
		inline["minPayment"] = nonnegUSD()
		inline["promo"] = promoSchema()
		root["anyOf"] = []schema{
			{"required": []string{"savedLoans"}},
			{"required": []string{"inlineLoans"}},
		}
		return
	}

	monthsInt := schema{"type": "integer", "minimum": 1, "maximum": 1200}
	for _, key := range []string{"baseline", "avalanche", "snowball", "custom"} {
		strat := fields[key].(schema)
		sf := strat["properties"].(schema)
		sf["status"] = schema{"type": "string", "enum": []string{"paid_off", "insufficient_payment", "horizon_exceeded"}}
		sf["monthsSimulated"] = schema{"type": "integer", "minimum": 0, "maximum": 1200}
		sf["monthsToDebtFree"] = nullable(monthsInt)
		sf["debtFreeMonth"] = nullable(month)
		sf["totalInterestPaid"] = nullable(nonnegUSD())
		sf["interestSavedVsBaseline"] = nullable(planwire.USDSchema())
		sf["monthsSavedVsBaseline"] = nullable(schema{"type": "integer"})
		ms := sf["milestones"].(schema)["items"].(schema)["properties"].(schema)
		ms["loanId"] = loanID
		ms["month"] = monthsInt
		ms["payoffMonth"] = month
		ms["interestPaid"] = nonnegUSD()
		ms["monthlyMinimumFreed"] = nonnegUSD()
		sf["remainingLoanIds"] = schema{"type": "array", "items": loanID}
		strat["oneOf"] = []schema{
			{
				"properties": schema{
					"status":            schema{"const": "paid_off"},
					"monthsToDebtFree":  monthsInt,
					"debtFreeMonth":     month,
					"totalInterestPaid": nonnegUSD(),
					"remainingLoanIds":  schema{"type": "array", "maxItems": 0, "items": loanID},
				},
				"required": []string{"status", "monthsToDebtFree", "debtFreeMonth", "totalInterestPaid", "remainingLoanIds"},
			},
			{
				"properties": schema{
					"status":                  schema{"type": "string", "enum": []string{"insufficient_payment", "horizon_exceeded"}},
					"monthsToDebtFree":        schema{"type": "null"},
					"debtFreeMonth":           schema{"type": "null"},
					"totalInterestPaid":       schema{"type": "null"},
					"interestSavedVsBaseline": schema{"type": "null"},
					"monthsSavedVsBaseline":   schema{"type": "null"},
					"remainingLoanIds":        schema{"type": "array", "minItems": 1, "items": loanID},
				},
				"required": []string{"status", "monthsToDebtFree", "debtFreeMonth", "totalInterestPaid", "interestSavedVsBaseline", "monthsSavedVsBaseline", "remainingLoanIds"},
			},
		}
	}
}
