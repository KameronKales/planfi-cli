package cli

func init() {
	registerOperationSchema("investable-surplus", investableSurplusResultSchema)
}

func investableSurplusResultSchema(root schema, request bool) {
	if request {
		return
	}
	fields := root["properties"].(schema)
	fields["readiness"] = schema{"type": "string", "enum": []string{"ready", "provisional"}}
	fields["reserveBasis"] = schema{"type": "string", "const": "unassigned_cash"}
	fields["fundingAccountStatus"] = schema{"type": "string", "enum": []string{"unavailable", "checked"}}
	fields["limitingConstraint"] = schema{"type": "string", "enum": []string{"household", "source", "both"}}
	fields["operatingCashLimit"].(schema)["properties"].(schema)["date"] = schema{"type": "string", "format": "date"}
	coverage := fields["cashCoverage"].(schema)["properties"].(schema)
	coverage["status"] = schema{"type": "string", "enum": []string{"complete", "incomplete"}}
	for _, key := range []string{"from", "through", "firstUncoveredDate"} {
		coverage[key] = schema{"type": "string", "format": "date"}
	}
	card := fields["cardInputs"].(schema)["items"].(schema)["properties"].(schema)
	card["status"] = schema{"type": "string", "enum": []string{"entered", "entered_zero", "estimated", "missing"}}
	for _, key := range []string{"paymentDate", "statementCloseDate"} {
		card[key] = schema{"type": "string", "format": "date"}
	}
}
