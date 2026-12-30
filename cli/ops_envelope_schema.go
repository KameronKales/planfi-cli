package cli

import "github.com/KameronKales/planfi-cli/planning"

// Shared Draft 2020-12 JSON Schema builders for planning.VersionedEnvelope[T]
// revision-envelope contracts and domain-agnostic wire primitives.
//
// Note: This file owns versioned record envelopes (schemaVersion, revision,
// status, effectiveAt, recordedAt, provenance, payload) and is unrelated to
// budget category envelopes in cli/ops_envelopes.go and cli/ops_envelope_funding.go.

const (
	sharedTrimmedSingleLinePattern    = `^\S(?:.*\S)?$`
	sharedTrimmedMultilinePattern     = `^\S(?:[\s\S]*\S)?$`
	sharedISODatePattern              = `^[0-9]{4}-[0-9]{2}-[0-9]{2}$`
	sharedCivilDatePattern            = `^(19[0-9]{2}|20[0-9]{2}|21[0-9]{2})-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$`
	sharedCounterRevisionPattern      = `^[1-9][0-9]*$`
	sharedRFC3339DateTimePattern      = `^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,9})?(?:Z|[+-][0-9]{2}:[0-9]{2})$`
	sharedUTCInstantPattern           = `^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,9})?Z$`
	sharedCanonicalIDPattern          = `^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$`
	sharedLowercaseCanonicalIDPattern = `^[a-z0-9][a-z0-9._:-]{0,63}$`
	sharedLowercaseSlugPattern        = `^[a-z0-9][a-z0-9._-]{0,63}$`
	sharedSHA256HexPattern            = `^[0-9a-f]{64}$`
)

func sharedCounterRevisionSchema() schema {
	return schema{
		"type":    "string",
		"pattern": sharedCounterRevisionPattern,
	}
}

func sharedISODateSchema() schema {
	return schema{
		"type":    "string",
		"format":  "date",
		"pattern": sharedISODatePattern,
	}
}

func sharedCivilDateSchema() schema {
	return schema{
		"type":    "string",
		"format":  "date",
		"pattern": sharedCivilDatePattern,
	}
}

func sharedRFC3339DateTimeSchema() schema {
	return schema{
		"type":    "string",
		"format":  "date-time",
		"pattern": sharedRFC3339DateTimePattern,
	}
}

func sharedUTCInstantSchema() schema {
	return schema{
		"type":    "string",
		"format":  "date-time",
		"pattern": sharedUTCInstantPattern,
	}
}

func sharedDateTimeSchema() schema {
	return schema{
		"type":   "string",
		"format": "date-time",
	}
}

func sharedTrimmedSingleLineSchema() schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"pattern":   sharedTrimmedSingleLinePattern,
	}
}

func sharedBoundedSingleLineTextSchema(maxBytes int) schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": maxBytes,
		"pattern":   sharedTrimmedSingleLinePattern,
	}
}

func sharedBoundedMultilineTextSchema(maxBytes int) schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": maxBytes,
		"pattern":   sharedTrimmedMultilinePattern,
	}
}

func sharedNonBlankStringSchema() schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"pattern":   `\S`,
	}
}

func sharedNonBlankTextSchema(maxBytes int) schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": maxBytes,
		"pattern":   `\S`,
	}
}

func sharedProvenanceIDSchema() schema {
	return sharedBoundedSingleLineTextSchema(planning.MaxDocumentIDChars)
}

func sharedPatternIDSchema(maxBytes int, pattern string) schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": maxBytes,
		"pattern":   pattern,
	}
}

func sharedCanonicalIDSchema() schema {
	return sharedPatternIDSchema(planning.ChangeProposalMaxIDBytes, sharedCanonicalIDPattern)
}

func sharedSHA256HexSchema() schema {
	return schema{
		"type":      "string",
		"minLength": planning.DocumentSHA256HexLen,
		"maxLength": planning.DocumentSHA256HexLen,
		"pattern":   sharedSHA256HexPattern,
	}
}

func sharedNonNegativeIntSchema() schema {
	return schema{
		"type":    "integer",
		"minimum": 0,
	}
}

// versionedEnvelopeSchemaOptions configures the per-domain wire profile for
// planning.VersionedEnvelope[T] schemas and mutation envelope fields.
// All factories are called fresh per property so sibling fields never alias a map.
type versionedEnvelopeSchemaOptions struct {
	Status      string        // "" => enum ["active", "tombstoned"]; non-empty => const Status
	EffectiveAt func() schema // nil => sharedCivilDateSchema
	RecordedAt  func() schema // nil => sharedRFC3339DateTimeSchema
	Provenance  func() schema // nil => sharedProvenanceIDSchema
}

func (o versionedEnvelopeSchemaOptions) effectiveAtFactory() func() schema {
	if o.EffectiveAt != nil {
		return o.EffectiveAt
	}
	return sharedCivilDateSchema
}

func (o versionedEnvelopeSchemaOptions) recordedAtFactory() func() schema {
	if o.RecordedAt != nil {
		return o.RecordedAt
	}
	return sharedRFC3339DateTimeSchema
}

func (o versionedEnvelopeSchemaOptions) provenanceFactory() func() schema {
	if o.Provenance != nil {
		return o.Provenance
	}
	return sharedProvenanceIDSchema
}

func civilDateEnvelopeOptions(status string) versionedEnvelopeSchemaOptions {
	return versionedEnvelopeSchemaOptions{Status: status}
}

func isoDateEnvelopeOptions(status string) versionedEnvelopeSchemaOptions {
	return versionedEnvelopeSchemaOptions{
		Status:      status,
		EffectiveAt: sharedISODateSchema,
	}
}

func ownershipEnvelopeOptions(status string) versionedEnvelopeSchemaOptions {
	return versionedEnvelopeSchemaOptions{
		Status:      status,
		EffectiveAt: sharedISODateSchema,
		RecordedAt:  sharedDateTimeSchema,
		Provenance: func() schema {
			return schema{"type": "string", "maxLength": 128}
		},
	}
}

func refineVersionedEnvelopeSchema(target schema, payload schema, opts versionedEnvelopeSchemaOptions) {
	fields := target["properties"].(schema)
	fields["schemaVersion"] = schema{"type": "integer", "const": 1}
	fields["revision"] = sharedCounterRevisionSchema()
	if opts.Status != "" {
		fields["status"] = schema{"type": "string", "const": opts.Status}
	} else {
		fields["status"] = schema{
			"type": "string",
			"enum": []string{
				string(planning.EnvelopeStatusActive),
				string(planning.EnvelopeStatusTombstoned),
			},
		}
	}
	effectiveAt := opts.effectiveAtFactory()
	recordedAt := opts.recordedAtFactory()
	provenance := opts.provenanceFactory()
	fields["effectiveAt"] = effectiveAt()
	fields["recordedAt"] = recordedAt()
	fields["actorEntityId"] = provenance()
	fields["sourceDocId"] = provenance()
	fields["proposalId"] = provenance()
	fields["payload"] = payload
}

func versionedEnvelopeObjectSchema(payload schema, opts versionedEnvelopeSchemaOptions) schema {
	env := objectSchema(schema{}, "schemaVersion", "revision", "status", "effectiveAt", "recordedAt", "payload")
	refineVersionedEnvelopeSchema(env, payload, opts)
	return env
}

func refineVersionedMutationEnvelopeFields(fields schema, opts versionedEnvelopeSchemaOptions) {
	effectiveAt := opts.effectiveAtFactory()
	provenance := opts.provenanceFactory()
	fields["effectiveAt"] = effectiveAt()
	fields["expectedRevision"] = sharedCounterRevisionSchema()
	fields["actorEntityId"] = provenance()
	fields["sourceDocId"] = provenance()
	fields["proposalId"] = provenance()
}
