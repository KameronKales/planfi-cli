package cli

func init() {
	registerOperationSchema("investable-surplus", surplusReadinessSchema)
}

func surplusReadinessSchema(root schema, request bool) {
	if request {
		return
	}
	fields := root["properties"].(schema)
	fields["readiness"] = schema{"type": "string", "enum": []string{"ready", "provisional"}}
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
