package cli

import (
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

const (
	sourcesIDPattern              = `^[a-z0-9][a-z0-9._-]{0,63}$`
	sourcesTargetRefPattern       = `^(?:bank|card|account|loan|property|other|grant|entity):(?:[A-Za-z0-9._~-]|%[0-9A-F]{2})+$`
	sourcesBankTargetRefPattern   = `^bank:(?:[A-Za-z0-9._~-]|%[0-9A-F]{2})+$`
	sourcesCardTargetRefPattern   = `^card:(?:[A-Za-z0-9._~-]|%[0-9A-F]{2})+$`
	sourcesAcctTargetRefPattern   = `^account:(?:[A-Za-z0-9._~-]|%[0-9A-F]{2})+$`
	sourcesValTargetRefPattern    = `^(?:account|other):(?:[A-Za-z0-9._~-]|%[0-9A-F]{2})+$`
	sourcesLoanTargetRefPattern   = `^loan:(?:[A-Za-z0-9._~-]|%[0-9A-F]{2})+$`
	sourcesEntityTargetRefPattern = `^entity:(?:[A-Za-z0-9._~-]|%[0-9A-F]{2})+$`
	sourcesCompositeKeyPattern    = `^[a-z0-9][a-z0-9._-]{0,63}\|(?:balances|transactions|holdings|tax_lots|statements|liabilities|payroll|prices)\|(?:(?:\*)|(?:(?:bank|card|account|loan|property|other|grant|entity):(?:[A-Za-z0-9._~-]|%[0-9A-F]{2})+))$`
	sourcesRecordKeyPattern       = `^[a-z0-9][a-z0-9._-]{0,63}\|(?:balances|transactions|holdings|tax_lots|statements|liabilities|payroll|prices)\|(?:[A-Za-z0-9._~-]|%[0-9A-F]{2})+$`
)

func init() {
	for _, name := range []string{
		"archive-data-source",
		"assess-source-coverage",
		"get-data-source",
		"ingest-normalized-batch",
		"list-data-sources",
		"record-sync-coverage",
		"save-data-source",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			sourcesContractSchema(root, opName, request)
		})
	}
}

func sourcesIDSchema() schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": 64,
		"pattern":   sourcesIDPattern,
	}
}

func sourcesTargetRefSchema(pattern string) schema {
	if pattern == "" {
		pattern = sourcesTargetRefPattern
	}
	return schema{
		"type":      "string",
		"minLength": 3,
		"pattern":   pattern,
	}
}

func sourcesDomainSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.DataSourceDomainBalances),
			string(planning.DataSourceDomainTransactions),
			string(planning.DataSourceDomainHoldings),
			string(planning.DataSourceDomainTaxLots),
			string(planning.DataSourceDomainStatements),
			string(planning.DataSourceDomainLiabilities),
			string(planning.DataSourceDomainPayroll),
			string(planning.DataSourceDomainPrices),
		},
	}
}

func sourcesBindingDomainSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.DataSourceDomainBalances),
			string(planning.DataSourceDomainTransactions),
			string(planning.DataSourceDomainHoldings),
			string(planning.DataSourceDomainTaxLots),
			string(planning.DataSourceDomainStatements),
			string(planning.DataSourceDomainLiabilities),
			string(planning.DataSourceDomainPayroll),
		},
	}
}

func sourcesValuationPolicySchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.ValuationPolicyObserved),
			string(planning.ValuationPolicyDerived),
			string(planning.ValuationPolicyEstimated),
			string(planning.ValuationPolicyManualAttested),
		},
	}
}

func sourcesKindSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.DataSourceKindAggregator),
			string(planning.DataSourceKindStatementFile),
			string(planning.DataSourceKindBrokerExport),
			string(planning.DataSourceKindPayrollExport),
			string(planning.DataSourceKindMarketFeed),
			string(planning.DataSourceKindManual),
			string(planning.DataSourceKindCustom),
		},
	}
}

func sourcesSyncCoverageStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.SyncCoverageStatusComplete),
			string(planning.SyncCoverageStatusNoActivity),
			string(planning.SyncCoverageStatusPartialFailure),
			string(planning.SyncCoverageStatusStale),
			string(planning.SyncCoverageStatusUnavailable),
			string(planning.SyncCoverageStatusUnsupported),
		},
	}
}

func sourcesEffectiveCoverageStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.EffectiveCoverageComplete),
			string(planning.EffectiveCoverageNoActivity),
			string(planning.EffectiveCoverageIncompleteHistory),
			string(planning.EffectiveCoveragePartialFailure),
			string(planning.EffectiveCoverageStale),
			string(planning.EffectiveCoverageUnavailable),
			string(planning.EffectiveCoverageNeverSynced),
			string(planning.EffectiveCoverageUnsupported),
		},
	}
}

func sourcesLifecycleStateSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.SourceRecordStatePending),
			string(planning.SourceRecordStatePosted),
			string(planning.SourceRecordStatePromoted),
			string(planning.SourceRecordStateExpired),
			string(planning.SourceRecordStateSuperseded),
		},
	}
}

func sourcesNormalizedTxStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.SourceRecordStatePending),
			string(planning.SourceRecordStatePosted),
			string(planning.SourceRecordStateExpired),
		},
	}
}

func sourcesConflictPolicySchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.IngestConflictPolicyFailClosed),
			string(planning.IngestConflictPolicyAuthoritativeSupersedes),
		},
	}
}

func sourcesAuthorityRankSchema() schema {
	return schema{
		"type":    "integer",
		"minimum": planning.DataSourceMinAuthorityRank,
		"maximum": planning.DataSourceMaxAuthorityRank,
	}
}

func sourcesNonNegativeIntSchema() schema {
	return schema{
		"type":    "integer",
		"minimum": 0,
	}
}

func sourcesNonZeroUSDSchema() schema {
	return schema{
		"allOf": []schema{
			planwire.USDSchema(),
			{"properties": schema{
				"amount": schema{
					"type": "string",
					"not":  schema{"pattern": `^-?0(\.0{1,2})?$`},
				},
			}},
		},
	}
}

func sourcesBoundedSingleLineSchema(maxBytes int) schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": maxBytes,
		"pattern":   ownershipLabelPattern,
	}
}

func sourcesProvenanceIDSchema() schema {
	return sourcesBoundedSingleLineSchema(128)
}

func sourcesDateRangeSchema() schema {
	return objectSchema(schema{
		"from":    otherAssetCivilDateSchema(),
		"through": otherAssetCivilDateSchema(),
	}, "from", "through")
}

func sourcesCoverageGapSchema() schema {
	return objectSchema(schema{
		"from":    otherAssetCivilDateSchema(),
		"through": otherAssetCivilDateSchema(),
		"reason": schema{
			"type": "string",
			"enum": []string{
				planning.CoverageGapReasonMissingWindow,
				planning.CoverageGapReasonPartialFailure,
				planning.CoverageGapReasonUnavailable,
			},
		},
	}, "from", "through", "reason")
}

func sourcesDomainFreshnessPolicySchema() schema {
	return objectSchema(schema{
		"maxStaleDays":        sourcesNonNegativeIntSchema(),
		"valuationPolicy":     sourcesValuationPolicySchema(),
		"globalAuthorityRank": sourcesAuthorityRankSchema(),
	})
}

func sourcesAccountBindingSchema() schema {
	binding := objectSchema(schema{
		"targetRef":         sourcesTargetRefSchema(""),
		"externalAccountId": sourcesBoundedSingleLineSchema(planning.AccountBindingMaxExternalIDBytes),
		"bankAccountKind": schema{
			"type": "string",
			"enum": []string{
				planning.BankAccountKindDeposit,
				planning.BankAccountKindCreditCard,
			},
		},
		"bankId": sourcesBoundedSingleLineSchema(planning.AccountBindingMaxBankIDBytes),
		"supportedDomains": schema{
			"type":        "array",
			"minItems":    1,
			"uniqueItems": true,
			"items":       sourcesBindingDomainSchema(),
		},
		"domainAuthority": schema{
			"type":                 "object",
			"minProperties":        1,
			"propertyNames":        sourcesBindingDomainSchema(),
			"additionalProperties": sourcesAuthorityRankSchema(),
		},
		"valuationPolicy": sourcesValuationPolicySchema(),
		"maxStaleDays":    sourcesNonNegativeIntSchema(),
	}, "targetRef", "externalAccountId", "supportedDomains", "domainAuthority")
	binding["if"] = schema{
		"properties": schema{
			"targetRef": schema{"pattern": sourcesBankTargetRefPattern},
		},
	}
	binding["then"] = schema{
		"required": []string{"bankAccountKind"},
	}
	binding["else"] = schema{
		"properties": schema{
			"bankAccountKind": false,
			"bankId":          false,
		},
	}
	return binding
}

func sourcesDataSourcePayloadSchema() schema {
	return objectSchema(schema{
		"id":            sourcesIDSchema(),
		"name":          sourcesBoundedSingleLineSchema(planning.DataSourceMaxNameBytes),
		"kind":          sourcesKindSchema(),
		"providerLabel": sourcesBoundedSingleLineSchema(planning.DataSourceMaxProviderLabelBytes),
		"supportedDomains": schema{
			"type":        "array",
			"minItems":    1,
			"uniqueItems": true,
			"items":       sourcesDomainSchema(),
		},
		"valuationPolicy": sourcesValuationPolicySchema(),
		"domainPolicies": schema{
			"type":                 "object",
			"propertyNames":        sourcesDomainSchema(),
			"additionalProperties": sourcesDomainFreshnessPolicySchema(),
		},
		"bindings": schema{
			"type":  "array",
			"items": sourcesAccountBindingSchema(),
		},
		"defaultMaxStaleDays": sourcesNonNegativeIntSchema(),
		"paused":              schema{"type": "boolean"},
		"notes": schema{
			"type":      "string",
			"maxLength": planning.DataSourceMaxNotesBytes,
		},
	}, "id", "name", "kind", "supportedDomains", "valuationPolicy")
}

func sourcesSyncCoveragePayloadSchema() schema {
	return objectSchema(schema{
		"id": schema{
			"type":    "string",
			"pattern": sourcesCompositeKeyPattern,
		},
		"sourceId":       sourcesIDSchema(),
		"domain":         sourcesDomainSchema(),
		"targetRef":      sourcesTargetRefSchema(""),
		"status":         sourcesSyncCoverageStatusSchema(),
		"coveredFrom":    otherAssetCivilDateSchema(),
		"coveredThrough": otherAssetCivilDateSchema(),
		"coveredWindows": schema{
			"type":  "array",
			"items": sourcesDateRangeSchema(),
		},
		"gaps": schema{
			"type":  "array",
			"items": sourcesCoverageGapSchema(),
		},
		"lastSyncedAt":         documentRecordedAtSchema(),
		"lastSuccessfulSyncAt": documentRecordedAtSchema(),
		"newRecordCount":       sourcesNonNegativeIntSchema(),
		"unchangedRecordCount": sourcesNonNegativeIntSchema(),
		"errorCode":            sourcesBoundedSingleLineSchema(planning.SyncCoverageMaxErrorCodeBytes),
		"errorMessage": schema{
			"type":      "string",
			"maxLength": planning.SyncCoverageMaxErrorMessageBytes,
		},
		"resumeCursor": sourcesBoundedSingleLineSchema(planning.SyncCoverageMaxResumeCursorBytes),
		"sourceDocId":  sourcesProvenanceIDSchema(),
	}, "id", "sourceId", "domain", "status", "lastSyncedAt", "newRecordCount")
}

func refineSourcesEnvelopeSchema(target schema, payload schema, status string) {
	fields := target["properties"].(schema)
	fields["schemaVersion"] = schema{"type": "integer", "const": 1}
	fields["revision"] = ownershipCounterRevisionSchema()
	if status != "" {
		fields["status"] = schema{"type": "string", "const": status}
	} else {
		fields["status"] = schema{"type": "string", "enum": []string{
			string(planning.EnvelopeStatusActive),
			string(planning.EnvelopeStatusTombstoned),
		}}
	}
	fields["effectiveAt"] = otherAssetCivilDateSchema()
	fields["recordedAt"] = documentRecordedAtSchema()
	fields["actorEntityId"] = sourcesProvenanceIDSchema()
	fields["sourceDocId"] = sourcesProvenanceIDSchema()
	fields["proposalId"] = sourcesProvenanceIDSchema()
	fields["payload"] = payload
}

func sourcesSyncCoverageEnvelopeSchema(status string) schema {
	env := objectSchema(schema{
		"schemaVersion": schema{"type": "integer", "const": 1},
		"revision":      ownershipCounterRevisionSchema(),
		"status":        schema{"type": "string", "const": status},
		"effectiveAt":   otherAssetCivilDateSchema(),
		"recordedAt":    documentRecordedAtSchema(),
		"actorEntityId": sourcesProvenanceIDSchema(),
		"sourceDocId":   sourcesProvenanceIDSchema(),
		"proposalId":    sourcesProvenanceIDSchema(),
		"payload":       sourcesSyncCoveragePayloadSchema(),
	}, "schemaVersion", "revision", "status", "effectiveAt", "recordedAt", "payload")
	if status == "" {
		env["properties"].(schema)["status"] = schema{
			"type": "string",
			"enum": []string{
				string(planning.EnvelopeStatusActive),
				string(planning.EnvelopeStatusTombstoned),
			},
		}
	}
	return env
}

func refineRecordSyncCoverageRequestFields(fields schema, root schema, useDefs bool) {
	idRef := func() schema {
		if useDefs {
			return schema{"$ref": "#/$defs/SourceID"}
		}
		return sourcesIDSchema()
	}
	domainRef := func() schema {
		if useDefs {
			return schema{"$ref": "#/$defs/SourceDomain"}
		}
		return sourcesDomainSchema()
	}
	dateRef := func() schema {
		if useDefs {
			return schema{"$ref": "#/$defs/SourceCivilDate"}
		}
		return otherAssetCivilDateSchema()
	}
	recRef := func() schema {
		if useDefs {
			return schema{"$ref": "#/$defs/SourceRecordedAt"}
		}
		return documentRecordedAtSchema()
	}
	provRef := func() schema {
		if useDefs {
			return schema{"$ref": "#/$defs/SourceProvenanceID"}
		}
		return sourcesProvenanceIDSchema()
	}

	fields["sourceId"] = idRef()
	fields["domain"] = domainRef()
	fields["targetRef"] = sourcesTargetRefSchema("")
	fields["status"] = sourcesSyncCoverageStatusSchema()
	fields["coveredFrom"] = dateRef()
	fields["coveredThrough"] = dateRef()
	fields["failedWindowFrom"] = dateRef()
	fields["failedWindowThrough"] = dateRef()
	fields["lastSyncedAt"] = recRef()
	fields["newRecordCount"] = sourcesNonNegativeIntSchema()
	fields["unchangedRecordCount"] = sourcesNonNegativeIntSchema()
	fields["errorCode"] = sourcesBoundedSingleLineSchema(planning.SyncCoverageMaxErrorCodeBytes)
	fields["errorMessage"] = schema{"type": "string", "maxLength": planning.SyncCoverageMaxErrorMessageBytes}
	fields["resumeCursor"] = sourcesBoundedSingleLineSchema(planning.SyncCoverageMaxResumeCursorBytes)
	fields["allowBackfill"] = schema{"type": "boolean"}
	fields["effectiveAt"] = dateRef()
	fields["actorEntityId"] = provRef()
	fields["sourceDocId"] = provRef()
	fields["proposalId"] = provRef()

	root["dependentRequired"] = schema{
		"coveredFrom":         []string{"coveredThrough"},
		"coveredThrough":      []string{"coveredFrom"},
		"failedWindowFrom":    []string{"failedWindowThrough"},
		"failedWindowThrough": []string{"failedWindowFrom"},
	}
	root["if"] = schema{
		"properties": schema{
			"status": schema{"enum": []string{
				string(planning.SyncCoverageStatusPartialFailure),
				string(planning.SyncCoverageStatusUnavailable),
			}},
		},
	}
	root["then"] = schema{
		"required": []string{"errorCode"},
	}
	root["else"] = schema{
		"if": schema{
			"properties": schema{
				"status": schema{"const": string(planning.SyncCoverageStatusNoActivity)},
			},
		},
		"then": schema{
			"properties": schema{
				"newRecordCount": schema{"type": "integer", "const": 0},
				"errorCode":      false,
			},
		},
	}
}

func sourcesDomainCoverageSchema() schema {
	return objectSchema(schema{
		"sourceId":        sourcesIDSchema(),
		"sourceName":      sourcesBoundedSingleLineSchema(planning.DataSourceMaxNameBytes),
		"domain":          sourcesDomainSchema(),
		"targetRef":       sourcesTargetRefSchema(""),
		"authorityRank":   sourcesAuthorityRankSchema(),
		"valuationPolicy": sourcesValuationPolicySchema(),
		"paused":          schema{"type": "boolean"},
		"storedStatus":    sourcesSyncCoverageStatusSchema(),
		"effectiveStatus": sourcesEffectiveCoverageStatusSchema(),
		"fresh":           schema{"type": "boolean"},
		"ready":           schema{"type": "boolean"},
		"requiresAttention": schema{
			"type": "boolean",
		},
		"maxStaleDays":   sourcesNonNegativeIntSchema(),
		"stalenessDays":  sourcesNonNegativeIntSchema(),
		"coveredFrom":    otherAssetCivilDateSchema(),
		"coveredThrough": otherAssetCivilDateSchema(),
		"coveredWindows": schema{
			"type":  "array",
			"items": sourcesDateRangeSchema(),
		},
		"gaps": schema{
			"type":  "array",
			"items": sourcesCoverageGapSchema(),
		},
		"lastSyncedAt":         documentRecordedAtSchema(),
		"lastSuccessfulSyncAt": documentRecordedAtSchema(),
		"errorCode":            sourcesBoundedSingleLineSchema(planning.SyncCoverageMaxErrorCodeBytes),
		"errorMessage": schema{
			"type":      "string",
			"maxLength": planning.SyncCoverageMaxErrorMessageBytes,
		},
		"resumeCursor": sourcesBoundedSingleLineSchema(planning.SyncCoverageMaxResumeCursorBytes),
		"sourceDocId":  sourcesProvenanceIDSchema(),
	}, "sourceId", "sourceName", "domain", "valuationPolicy", "effectiveStatus", "fresh", "ready", "requiresAttention", "maxStaleDays")
}

func sourcesTargetCoverageSummarySchema() schema {
	return objectSchema(schema{
		"targetRef":                sourcesTargetRefSchema(""),
		"domain":                   sourcesDomainSchema(),
		"effectiveStatus":          sourcesEffectiveCoverageStatusSchema(),
		"ready":                    schema{"type": "boolean"},
		"fresh":                    schema{"type": "boolean"},
		"satisfiedBySourceId":      sourcesIDSchema(),
		"authoritativeSourceId":    sourcesIDSchema(),
		"authoritativeSourceFresh": schema{"type": "boolean"},
		"degradedSources": schema{
			"type":  "array",
			"items": sourcesIDSchema(),
		},
		"pendingCount":     sourcesNonNegativeIntSchema(),
		"pendingNetAmount": planwire.USDSchema(),
		"gaps": schema{
			"type":  "array",
			"items": sourcesCoverageGapSchema(),
		},
		"warnings": schema{
			"type":  "array",
			"items": schema{"type": "string"},
		},
	}, "domain", "effectiveStatus", "ready", "fresh", "authoritativeSourceFresh", "pendingCount")
}

func sourcesUnboundTargetSummarySchema() schema {
	return objectSchema(schema{
		"targetRef": sourcesTargetRefSchema(""),
		"name":      schema{"type": "string"},
	}, "targetRef")
}

func sourcesFieldProvenanceEntrySchema() schema {
	return objectSchema(schema{
		"sourceId":         sourcesIDSchema(),
		"externalRecordId": sourcesBoundedSingleLineSchema(planning.SourceRecordMaxExternalIDBytes),
		"observedAt":       documentRecordedAtSchema(),
		"effectiveDate":    otherAssetCivilDateSchema(),
		"valuationPolicy":  sourcesValuationPolicySchema(),
		"authorityRank":    sourcesAuthorityRankSchema(),
		"sourceDocId":      sourcesProvenanceIDSchema(),
	}, "sourceId", "externalRecordId", "observedAt", "effectiveDate", "valuationPolicy", "authorityRank")
}

func sourcesIngestItemConflictSchema() schema {
	return objectSchema(schema{
		"code": schema{
			"type": "string",
			"enum": []string{
				planning.IngestConflictMutatedPostedRecord,
				planning.IngestConflictAuthorityConflict,
				planning.IngestConflictAuthorityOverrideReq,
				planning.IngestConflictInvalidPendingTransition,
				planning.IngestConflictReconciliationMismatch,
				planning.IngestConflictDuplicateExternalIDBatch,
				planning.IngestConflictArithmeticContradiction,
			},
		},
		"fieldPath":             schema{"type": "string", "minLength": 1},
		"existingSourceId":      sourcesIDSchema(),
		"existingAuthorityRank": sourcesAuthorityRankSchema(),
		"existingValue":         schema{"type": "string"},
		"existingObservedAt":    documentRecordedAtSchema(),
		"incomingSourceId":      sourcesIDSchema(),
		"incomingAuthorityRank": sourcesAuthorityRankSchema(),
		"incomingValue":         schema{"type": "string"},
		"incomingObservedAt":    documentRecordedAtSchema(),
		"resolutionHint":        schema{"type": "string", "minLength": 1, "pattern": `\S`},
	}, "code", "incomingSourceId", "incomingAuthorityRank", "resolutionHint")
}

func sourcesIngestItemOutcomeSchema() schema {
	return objectSchema(schema{
		"itemType": schema{
			"type": "string",
			"enum": []string{
				planning.IngestItemTypeBankTransaction,
				planning.IngestItemTypeBankBalance,
				planning.IngestItemTypeCardStatement,
				planning.IngestItemTypeBrokerageActivity,
				planning.IngestItemTypeAccountValuation,
				planning.IngestItemTypeQuote,
				planning.IngestItemTypeLiabilityBalance,
				planning.IngestItemTypePayrollObservation,
			},
		},
		"domain":           sourcesDomainSchema(),
		"targetRef":        sourcesTargetRefSchema(""),
		"externalRecordId": sourcesBoundedSingleLineSchema(planning.SourceRecordMaxExternalIDBytes),
		"status": schema{
			"type": "string",
			"enum": []string{
				planning.IngestItemStatusApplied,
				planning.IngestItemStatusPendingRecorded,
				planning.IngestItemStatusPromoted,
				planning.IngestItemStatusExpired,
				planning.IngestItemStatusDuplicate,
				planning.IngestItemStatusCorroborated,
				planning.IngestItemStatusIgnoredStalePending,
				planning.IngestItemStatusIgnoredStaleObservation,
				planning.IngestItemStatusConflict,
				planning.IngestItemStatusInvalid,
			},
		},
		"lifecycleState":     sourcesLifecycleStateSchema(),
		"canonicalRecordRef": sourcesBoundedSingleLineSchema(planning.SourceRecordMaxCanonicalRefBytes),
		"sourceRecordId": schema{
			"type":    "string",
			"pattern": sourcesRecordKeyPattern,
		},
		"conflict": sourcesIngestItemConflictSchema(),
		"fieldProvenance": schema{
			"type":                 "object",
			"propertyNames":        schema{"type": "string", "minLength": 1, "pattern": ownershipLabelPattern},
			"additionalProperties": sourcesFieldProvenanceEntrySchema(),
		},
	}, "itemType", "domain", "externalRecordId", "status")
}

func refineIngestNormalizedBatchRequest(root schema) {
	root["$defs"] = schema{
		"SourceID":                        sourcesIDSchema(),
		"SourceCivilDate":                 otherAssetCivilDateSchema(),
		"SourceRecordedAt":                documentRecordedAtSchema(),
		"SourceExternalID":                sourcesBoundedSingleLineSchema(planning.SourceRecordMaxExternalIDBytes),
		"SourceProvenanceID":              sourcesProvenanceIDSchema(),
		"SourceDomain":                    sourcesDomainSchema(),
		"SourceUSD":                       planwire.USDSchema(),
		"SourceNonNegativeUSD":            nonNegativeUSDSchema(),
		"SourceNonZeroUSD":                sourcesNonZeroUSDSchema(),
		"SourceUnitPrice":                 planwire.UnitPriceSchema(),
		"SourceNormalizedLifecycleStatus": sourcesNormalizedTxStatusSchema(),
	}

	ref := func(name string) schema { return schema{"$ref": "#/$defs/" + name} }
	fields := root["properties"].(schema)

	fields["sourceId"] = ref("SourceID")
	fields["dryRun"] = schema{"type": "boolean"}
	fields["conflictPolicy"] = sourcesConflictPolicySchema()
	fields["importedAt"] = ref("SourceRecordedAt")
	fields["effectiveAt"] = ref("SourceCivilDate")
	fields["actorEntityId"] = ref("SourceProvenanceID")
	fields["sourceDocId"] = ref("SourceProvenanceID")
	fields["proposalId"] = ref("SourceProvenanceID")

	bankTxItem := objectSchema(schema{
		"externalRecordId":          ref("SourceExternalID"),
		"targetRef":                 sourcesTargetRefSchema(sourcesBankTargetRefPattern),
		"status":                    ref("SourceNormalizedLifecycleStatus"),
		"replacesPendingExternalId": ref("SourceExternalID"),
		"effectiveDate":             ref("SourceCivilDate"),
		"authorizedDate":            ref("SourceCivilDate"),
		"amount":                    ref("SourceNonZeroUSD"),
		"payee":                     sourcesBoundedSingleLineSchema(200),
		"bankKind":                  sourcesBoundedSingleLineSchema(64),
		"memo":                      schema{"type": "string", "maxLength": planning.DataSourceMaxNotesBytes},
		"observedAt":                ref("SourceRecordedAt"),
	}, "externalRecordId", "targetRef", "status", "effectiveDate", "amount", "payee", "observedAt")
	fields["bankTransactions"] = schema{
		"type":     "array",
		"maxItems": planning.IngestNormalizedBatchMaxItems,
		"items":    bankTxItem,
	}

	bankBalItem := objectSchema(schema{
		"externalRecordId": ref("SourceExternalID"),
		"targetRef":        sourcesTargetRefSchema(sourcesBankTargetRefPattern),
		"effectiveDate":    ref("SourceCivilDate"),
		"balance":          ref("SourceUSD"),
		"observedAt":       ref("SourceRecordedAt"),
	}, "externalRecordId", "targetRef", "effectiveDate", "balance", "observedAt")
	fields["bankBalances"] = schema{
		"type":     "array",
		"maxItems": planning.IngestNormalizedBatchMaxItems,
		"items":    bankBalItem,
	}

	cardStmtItem := objectSchema(schema{
		"externalRecordId":   ref("SourceExternalID"),
		"targetRef":          sourcesTargetRefSchema(sourcesCardTargetRefPattern),
		"statementCloseDate": ref("SourceCivilDate"),
		"paymentDate":        ref("SourceCivilDate"),
		"statementBalance":   ref("SourceNonNegativeUSD"),
		"observedAt":         ref("SourceRecordedAt"),
	}, "externalRecordId", "targetRef", "statementCloseDate", "paymentDate", "statementBalance", "observedAt")
	fields["cardStatements"] = schema{
		"type":     "array",
		"maxItems": planning.IngestNormalizedBatchMaxItems,
		"items":    cardStmtItem,
	}

	lotSelProps := fields["brokerageActivities"].(schema)["items"].(schema)["properties"].(schema)["lotSelections"]
	brokActItem := objectSchema(schema{
		"externalRecordId":          ref("SourceExternalID"),
		"targetRef":                 sourcesTargetRefSchema(sourcesAcctTargetRefPattern),
		"status":                    ref("SourceNormalizedLifecycleStatus"),
		"replacesPendingExternalId": ref("SourceExternalID"),
		"kind": schema{
			"type": "string",
			"enum": []string{
				planning.NormalizedBrokerageKindBuy,
				planning.NormalizedBrokerageKindSell,
				planning.NormalizedBrokerageKindDividend,
				planning.NormalizedBrokerageKindInterest,
				planning.NormalizedBrokerageKindSplit,
			},
		},
		"effectiveDate": ref("SourceCivilDate"),
		"symbol":        sourcesBoundedSingleLineSchema(32),
		"shares":        brokerageShareSchema(),
		"price":         ref("SourceNonNegativeUSD"),
		"commission":    ref("SourceNonNegativeUSD"),
		"amount":        ref("SourceUSD"),
		"taxCharacter": schema{
			"type": "string",
			"enum": []string{"unknown", "ordinary", "qualified"},
		},
		"lotId":         sourcesBoundedSingleLineSchema(128),
		"lotSelections": lotSelProps,
		"newShares":     schema{"type": "integer", "minimum": 1},
		"oldShares":     schema{"type": "integer", "minimum": 1},
		"observedAt":    ref("SourceRecordedAt"),
	}, "externalRecordId", "targetRef", "status", "kind", "effectiveDate", "observedAt")
	fields["brokerageActivities"] = schema{
		"type":     "array",
		"maxItems": planning.IngestNormalizedBatchMaxItems,
		"items":    brokActItem,
	}

	holdingsProp := fields["accountValuations"].(schema)["items"].(schema)["properties"].(schema)["holdings"]
	acctValItem := objectSchema(schema{
		"externalRecordId": ref("SourceExternalID"),
		"targetRef":        sourcesTargetRefSchema(sourcesValTargetRefPattern),
		"effectiveDate":    ref("SourceCivilDate"),
		"balance":          ref("SourceNonNegativeUSD"),
		"holdings":         holdingsProp,
		"observedAt":       ref("SourceRecordedAt"),
	}, "externalRecordId", "targetRef", "effectiveDate", "balance", "observedAt")
	fields["accountValuations"] = schema{
		"type":     "array",
		"maxItems": planning.IngestNormalizedBatchMaxItems,
		"items":    acctValItem,
	}

	quoteItem := objectSchema(schema{
		"externalRecordId": ref("SourceExternalID"),
		"symbol":           sourcesBoundedSingleLineSchema(32),
		"price":            ref("SourceUnitPrice"),
		"asOf":             ref("SourceRecordedAt"),
		"observedAt":       ref("SourceRecordedAt"),
	}, "externalRecordId", "symbol", "price", "asOf", "observedAt")
	fields["quotes"] = schema{
		"type":     "array",
		"maxItems": planning.IngestNormalizedBatchMaxItems,
		"items":    quoteItem,
	}

	liabBalItem := objectSchema(schema{
		"externalRecordId": ref("SourceExternalID"),
		"targetRef":        sourcesTargetRefSchema(sourcesLoanTargetRefPattern),
		"effectiveDate":    ref("SourceCivilDate"),
		"remainingBalance": ref("SourceNonNegativeUSD"),
		"escrowBalance":    ref("SourceUSD"),
		"observedAt":       ref("SourceRecordedAt"),
	}, "externalRecordId", "targetRef", "effectiveDate", "remainingBalance", "observedAt")
	fields["liabilityBalances"] = schema{
		"type":     "array",
		"maxItems": planning.IngestNormalizedBatchMaxItems,
		"items":    liabBalItem,
	}

	payrollItem := objectSchema(schema{
		"externalRecordId":   ref("SourceExternalID"),
		"targetRef":          sourcesTargetRefSchema(sourcesEntityTargetRefPattern),
		"effectiveDate":      ref("SourceCivilDate"),
		"employer":           sourcesBoundedSingleLineSchema(160),
		"grossPay":           ref("SourceNonNegativeUSD"),
		"netPay":             ref("SourceNonNegativeUSD"),
		"federalTaxWithheld": ref("SourceNonNegativeUSD"),
		"stateTaxWithheld":   ref("SourceNonNegativeUSD"),
		"socialSecurityTax":  ref("SourceNonNegativeUSD"),
		"medicareTax":        ref("SourceNonNegativeUSD"),
		"preTaxRetirement":   ref("SourceNonNegativeUSD"),
		"rothRetirement":     ref("SourceNonNegativeUSD"),
		"hsaContribution":    ref("SourceNonNegativeUSD"),
		"healthInsurance":    ref("SourceNonNegativeUSD"),
		"otherDeductions":    ref("SourceNonNegativeUSD"),
		"observedAt":         ref("SourceRecordedAt"),
	}, "externalRecordId", "targetRef", "effectiveDate", "employer", "grossPay", "netPay", "observedAt")
	fields["payrollObservations"] = schema{
		"type":     "array",
		"maxItems": planning.IngestNormalizedBatchMaxItems,
		"items":    payrollItem,
	}

	covObj := fields["coverageUpdate"].(schema)
	refineRecordSyncCoverageRequestFields(covObj["properties"].(schema), covObj, true)
}

func sourcesContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "save-data-source", "get-data-source":
			refineSourcesEnvelopeSchema(root, sourcesDataSourcePayloadSchema(), string(planning.EnvelopeStatusActive))
		case "list-data-sources":
			refineSourcesEnvelopeSchema(root["items"].(schema), sourcesDataSourcePayloadSchema(), "")
		case "archive-data-source":
			refineSourcesEnvelopeSchema(root, sourcesDataSourcePayloadSchema(), string(planning.EnvelopeStatusTombstoned))
		case "record-sync-coverage":
			refineSourcesEnvelopeSchema(root, sourcesSyncCoveragePayloadSchema(), string(planning.EnvelopeStatusActive))
		case "assess-source-coverage":
			fields := root["properties"].(schema)
			fields["asOf"] = otherAssetCivilDateSchema()
			fields["evaluatedAt"] = documentRecordedAtSchema()
			fields["windowFrom"] = otherAssetCivilDateSchema()
			fields["windowThrough"] = otherAssetCivilDateSchema()
			fields["ready"] = schema{"type": "boolean"}
			fields["sources"] = schema{
				"type":  "array",
				"items": sourcesDomainCoverageSchema(),
			}
			fields["targets"] = schema{
				"type":  "array",
				"items": sourcesTargetCoverageSummarySchema(),
			}
			fields["unboundTargets"] = schema{
				"type":  "array",
				"items": sourcesUnboundTargetSummarySchema(),
			}
			fields["warnings"] = schema{
				"type":  "array",
				"items": schema{"type": "string"},
			}
		case "ingest-normalized-batch":
			fields := root["properties"].(schema)
			fields["sourceId"] = sourcesIDSchema()
			fields["dryRun"] = schema{"type": "boolean"}
			fields["ready"] = schema{"type": "boolean"}
			fields["applied"] = schema{"type": "boolean"}
			for _, countField := range []string{
				"totalItems",
				"appliedCount",
				"pendingCount",
				"promotedCount",
				"expiredCount",
				"duplicateCount",
				"corroboratedCount",
				"ignoredStaleCount",
				"conflictCount",
			} {
				fields[countField] = sourcesNonNegativeIntSchema()
			}
			fields["items"] = schema{
				"type":  "array",
				"items": sourcesIngestItemOutcomeSchema(),
			}
			fields["conflicts"] = schema{
				"type":  "array",
				"items": sourcesIngestItemConflictSchema(),
			}
			fields["coverage"] = sourcesSyncCoverageEnvelopeSchema(string(planning.EnvelopeStatusActive))
		}
		return
	}

	fields := root["properties"].(schema)
	switch name {
	case "save-data-source":
		fields["payload"] = sourcesDataSourcePayloadSchema()
		fields["effectiveAt"] = otherAssetCivilDateSchema()
		fields["expectedRevision"] = ownershipCounterRevisionSchema()
		fields["actorEntityId"] = sourcesProvenanceIDSchema()
		fields["sourceDocId"] = sourcesProvenanceIDSchema()
		fields["proposalId"] = sourcesProvenanceIDSchema()
	case "get-data-source":
		fields["id"] = sourcesIDSchema()
		fields["asOf"] = otherAssetCivilDateSchema()
	case "list-data-sources":
		fields["targetRef"] = sourcesTargetRefSchema("")
		fields["domain"] = sourcesDomainSchema()
		fields["kind"] = sourcesKindSchema()
		fields["includeArchived"] = schema{"type": "boolean"}
	case "archive-data-source":
		fields["id"] = sourcesIDSchema()
		fields["effectiveAt"] = otherAssetCivilDateSchema()
		fields["expectedRevision"] = ownershipCounterRevisionSchema()
		fields["actorEntityId"] = sourcesProvenanceIDSchema()
		fields["sourceDocId"] = sourcesProvenanceIDSchema()
		fields["proposalId"] = sourcesProvenanceIDSchema()
	case "record-sync-coverage":
		refineRecordSyncCoverageRequestFields(fields, root, false)
	case "assess-source-coverage":
		fields["asOf"] = otherAssetCivilDateSchema()
		fields["evaluatedAt"] = documentRecordedAtSchema()
		fields["windowFrom"] = otherAssetCivilDateSchema()
		fields["windowThrough"] = otherAssetCivilDateSchema()
		fields["sourceIds"] = schema{
			"type":  "array",
			"items": sourcesIDSchema(),
		}
		fields["targetRefs"] = schema{
			"type":  "array",
			"items": sourcesTargetRefSchema(""),
		}
		fields["domains"] = schema{
			"type":  "array",
			"items": sourcesDomainSchema(),
		}
		fields["includeUnboundTargets"] = schema{"type": "boolean"}
		root["dependentRequired"] = schema{
			"windowFrom":    []string{"windowThrough"},
			"windowThrough": []string{"windowFrom"},
		}
	case "ingest-normalized-batch":
		refineIngestNormalizedBatchRequest(root)
	}
}
