package cli

import (
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	for _, name := range []string{
		"save-close-policy",
		"get-close-policy",
		"archive-close-policy",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			closeAutonomousContractSchema(root, opName, request)
		})
	}
}

func closePolicyPayloadSchema(request bool) schema {
	required := []string{
		"reportingTimezone",
		"earliestEligibleDay",
		"targetCloseDay",
		"escalationDay",
	}
	if !request {
		required = append(required,
			"requireFinancialCompleteness",
			"allowAuthorizedExceptions",
			"quoteMaxAgeDays",
		)
	}
	return objectSchema(schema{
		"reportingTimezone": sharedNonBlankStringSchema(),
		"earliestEligibleDay": schema{
			"type":    "integer",
			"minimum": planning.MinClosePolicyDay,
			"maximum": planning.MaxClosePolicyDay,
		},
		"targetCloseDay": schema{
			"type":    "integer",
			"minimum": planning.MinClosePolicyDay,
			"maximum": planning.MaxClosePolicyDay,
		},
		"escalationDay": schema{
			"type":    "integer",
			"minimum": planning.MinClosePolicyDay,
			"maximum": planning.MaxClosePolicyDay,
		},
		"requireFinancialCompleteness": schema{"type": "boolean"},
		"allowAuthorizedExceptions":    schema{"type": "boolean"},
		"quoteMaxAgeDays": schema{
			"type":    "integer",
			"minimum": 0,
			"maximum": planning.MaxClosePolicyQuoteMaxAgeDays,
		},
		"excludedCompletenessDomains": schema{
			"type":     "array",
			"maxItems": reconciliationMaxFilterEntries,
			"items":    reconciliationCompletenessDomainSchema(),
		},
		"excludedCompletenessTargets": schema{
			"type":     "array",
			"maxItems": reconciliationMaxFilterEntries,
			"items":    sourcesTargetRefSchema(""),
		},
	}, required...)
}

func closeAutonomousContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "save-close-policy", "get-close-policy":
			refineVersionedEnvelopeSchema(root, closePolicyPayloadSchema(false), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "archive-close-policy":
			refineVersionedEnvelopeSchema(root, closePolicyPayloadSchema(false), civilDateEnvelopeOptions(string(planning.EnvelopeStatusTombstoned)))
		}
		return
	}

	fields, _ := root["properties"].(schema)
	if fields == nil {
		return
	}
	switch name {
	case "save-close-policy":
		fields["payload"] = closePolicyPayloadSchema(true)
		fields["effectiveAt"] = sharedCivilDateSchema()
		fields["expectedRevision"] = sharedCounterRevisionSchema()
		fields["actorEntityId"] = sharedProvenanceIDSchema()
		fields["sourceDocId"] = sharedProvenanceIDSchema()
		fields["proposalId"] = sharedProvenanceIDSchema()
	case "get-close-policy":
		fields["asOf"] = sharedCivilDateSchema()
	case "archive-close-policy":
		fields["effectiveAt"] = sharedCivilDateSchema()
		fields["expectedRevision"] = sharedCounterRevisionSchema()
		fields["actorEntityId"] = sharedProvenanceIDSchema()
		fields["sourceDocId"] = sharedProvenanceIDSchema()
		fields["proposalId"] = sharedProvenanceIDSchema()
	}
}
