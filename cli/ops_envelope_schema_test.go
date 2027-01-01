package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestVersionedEnvelopeSchemaHelpers(t *testing.T) {
	t.Run("status const vs enum", func(t *testing.T) {
		payload := schema{"type": "object"}

		active := versionedEnvelopeObjectSchema(payload, civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		activeProps := active["properties"].(schema)
		if !reflect.DeepEqual(activeProps["status"], schema{"type": "string", "const": "active"}) {
			t.Fatalf("active status = %#v, want const active", activeProps["status"])
		}

		tombstoned := versionedEnvelopeObjectSchema(payload, civilDateEnvelopeOptions(string(planning.EnvelopeStatusTombstoned)))
		tombProps := tombstoned["properties"].(schema)
		if !reflect.DeepEqual(tombProps["status"], schema{"type": "string", "const": "tombstoned"}) {
			t.Fatalf("tombstoned status = %#v, want const tombstoned", tombProps["status"])
		}

		anyStatus := versionedEnvelopeObjectSchema(payload, civilDateEnvelopeOptions(""))
		anyProps := anyStatus["properties"].(schema)
		wantEnum := schema{"type": "string", "enum": []string{"active", "tombstoned"}}
		if !reflect.DeepEqual(anyProps["status"], wantEnum) {
			t.Fatalf("empty status = %#v, want %#v", anyProps["status"], wantEnum)
		}

		wantRequired := []string{"schemaVersion", "revision", "status", "effectiveAt", "recordedAt", "payload"}
		if !reflect.DeepEqual(anyStatus["required"], wantRequired) {
			t.Fatalf("required = %#v, want %#v", anyStatus["required"], wantRequired)
		}
		if anyStatus["additionalProperties"] != false {
			t.Fatalf("additionalProperties = %#v, want false", anyStatus["additionalProperties"])
		}
	})

	t.Run("domain profiles match exact wire contracts", func(t *testing.T) {
		payload := schema{"type": "object"}
		cases := []struct {
			name           string
			opts           versionedEnvelopeSchemaOptions
			wantEffective  schema
			wantRecorded   schema
			wantProvenance schema
		}{
			{
				name:           "civil-date default profile",
				opts:           civilDateEnvelopeOptions("active"),
				wantEffective:  sharedCivilDateSchema(),
				wantRecorded:   sharedRFC3339DateTimeSchema(),
				wantProvenance: sharedProvenanceIDSchema(),
			},
			{
				name:           "iso-date profile",
				opts:           isoDateEnvelopeOptions("active"),
				wantEffective:  sharedISODateSchema(),
				wantRecorded:   sharedRFC3339DateTimeSchema(),
				wantProvenance: sharedProvenanceIDSchema(),
			},
			{
				name:           "ownership legacy profile",
				opts:           ownershipEnvelopeOptions("active"),
				wantEffective:  sharedISODateSchema(),
				wantRecorded:   sharedDateTimeSchema(),
				wantProvenance: schema{"type": "string", "maxLength": 128},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				target := schema{"type": "object", "properties": schema{}}
				refineVersionedEnvelopeSchema(target, payload, tc.opts)
				props := target["properties"].(schema)

				if !reflect.DeepEqual(props["schemaVersion"], schema{"type": "integer", "const": 1}) {
					t.Fatalf("schemaVersion = %#v", props["schemaVersion"])
				}
				if !reflect.DeepEqual(props["revision"], sharedCounterRevisionSchema()) {
					t.Fatalf("revision = %#v", props["revision"])
				}
				if !reflect.DeepEqual(props["effectiveAt"], tc.wantEffective) {
					t.Fatalf("effectiveAt = %#v, want %#v", props["effectiveAt"], tc.wantEffective)
				}
				if !reflect.DeepEqual(props["recordedAt"], tc.wantRecorded) {
					t.Fatalf("recordedAt = %#v, want %#v", props["recordedAt"], tc.wantRecorded)
				}
				for _, field := range []string{"actorEntityId", "sourceDocId", "proposalId"} {
					if !reflect.DeepEqual(props[field], tc.wantProvenance) {
						t.Fatalf("%s = %#v, want %#v", field, props[field], tc.wantProvenance)
					}
				}
				if !reflect.DeepEqual(props["payload"], payload) {
					t.Fatalf("payload = %#v, want %#v", props["payload"], payload)
				}

				mutFields := schema{}
				refineVersionedMutationEnvelopeFields(mutFields, tc.opts)
				if !reflect.DeepEqual(mutFields["effectiveAt"], tc.wantEffective) {
					t.Fatalf("mutation effectiveAt = %#v, want %#v", mutFields["effectiveAt"], tc.wantEffective)
				}
				if !reflect.DeepEqual(mutFields["expectedRevision"], sharedCounterRevisionSchema()) {
					t.Fatalf("mutation expectedRevision = %#v", mutFields["expectedRevision"])
				}
				for _, field := range []string{"actorEntityId", "sourceDocId", "proposalId"} {
					if !reflect.DeepEqual(mutFields[field], tc.wantProvenance) {
						t.Fatalf("mutation %s = %#v, want %#v", field, mutFields[field], tc.wantProvenance)
					}
				}
			})
		}
	})

	t.Run("non-aliasing across provenance fields", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			opts versionedEnvelopeSchemaOptions
		}{
			{"civil", civilDateEnvelopeOptions("active")},
			{"iso", isoDateEnvelopeOptions("active")},
			{"ownership", ownershipEnvelopeOptions("active")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				target := schema{"type": "object", "properties": schema{}}
				refineVersionedEnvelopeSchema(target, schema{"type": "object"}, tc.opts)
				props := target["properties"].(schema)
				props["actorEntityId"].(schema)["description"] = "mutated-actor"
				if _, leaked := props["sourceDocId"].(schema)["description"]; leaked {
					t.Fatalf("envelope mutation leaked from actorEntityId into sourceDocId")
				}
				if _, leaked := props["proposalId"].(schema)["description"]; leaked {
					t.Fatalf("envelope mutation leaked from actorEntityId into proposalId")
				}

				mutFields := schema{}
				refineVersionedMutationEnvelopeFields(mutFields, tc.opts)
				mutFields["actorEntityId"].(schema)["description"] = "mutated-mutation-actor"
				if _, leaked := mutFields["sourceDocId"].(schema)["description"]; leaked {
					t.Fatalf("mutation field leaked from actorEntityId into sourceDocId")
				}
				if _, leaked := mutFields["proposalId"].(schema)["description"]; leaked {
					t.Fatalf("mutation field leaked from actorEntityId into proposalId")
				}
			})
		}
	})

	t.Run("primitive builders and regex distinctions", func(t *testing.T) {
		single := sharedBoundedSingleLineTextSchema(64)
		multi := sharedBoundedMultilineTextSchema(64)
		nonBlank := sharedNonBlankTextSchema(64)

		if single["pattern"] != sharedTrimmedSingleLinePattern {
			t.Fatalf("single-line pattern = %#v, want %q", single["pattern"], sharedTrimmedSingleLinePattern)
		}
		if multi["pattern"] != sharedTrimmedMultilinePattern {
			t.Fatalf("multiline pattern = %#v, want %q", multi["pattern"], sharedTrimmedMultilinePattern)
		}
		if nonBlank["pattern"] != `\S` {
			t.Fatalf("non-blank pattern = %#v, want %q", nonBlank["pattern"], `\S`)
		}
		if single["pattern"] == nonBlank["pattern"] {
			t.Fatalf("expected distinct patterns between trimmed single-line and non-blank text schemas")
		}

		if got := sharedTrimmedSingleLineSchema(); !reflect.DeepEqual(got, schema{
			"type":      "string",
			"minLength": 1,
			"pattern":   sharedTrimmedSingleLinePattern,
		}) {
			t.Fatalf("sharedTrimmedSingleLineSchema() = %#v", got)
		}
		if got := sharedNonBlankStringSchema(); !reflect.DeepEqual(got, schema{
			"type":      "string",
			"minLength": 1,
			"pattern":   `\S`,
		}) {
			t.Fatalf("sharedNonBlankStringSchema() = %#v", got)
		}
		if got := sharedCanonicalIDSchema(); !reflect.DeepEqual(got, schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.ChangeProposalMaxIDBytes,
			"pattern":   sharedCanonicalIDPattern,
		}) {
			t.Fatalf("sharedCanonicalIDSchema() = %#v", got)
		}
		if got := sharedUTCInstantSchema(); !reflect.DeepEqual(got, schema{
			"type":    "string",
			"format":  "date-time",
			"pattern": sharedUTCInstantPattern,
		}) {
			t.Fatalf("sharedUTCInstantSchema() = %#v", got)
		}
		if got := sharedSHA256HexSchema(); !reflect.DeepEqual(got, schema{
			"type":      "string",
			"minLength": planning.DocumentSHA256HexLen,
			"maxLength": planning.DocumentSHA256HexLen,
			"pattern":   sharedSHA256HexPattern,
		}) {
			t.Fatalf("sharedSHA256HexSchema() = %#v", got)
		}
		if got := sharedNonNegativeIntSchema(); !reflect.DeepEqual(got, schema{
			"type":    "integer",
			"minimum": 0,
		}) {
			t.Fatalf("sharedNonNegativeIntSchema() = %#v", got)
		}
	})
}

func TestNoDuplicateEnvelopeOrCrossDomainPrimitiveSchemas(t *testing.T) {
	files, err := filepath.Glob("ops*.go")
	if err != nil {
		t.Fatalf("glob ops*.go: %v", err)
	}
	if len(files) == 0 {
		t.Fatalf("expected ops*.go files in package cli")
	}

	duplicateEnvelopeDecl := regexp.MustCompile(`^refine.*EnvelopeSchema$`)
	duplicateMutationDecl := regexp.MustCompile(`^refine.*Mutation(Envelope)?Fields$`)
	retiredHelpers := map[string]bool{
		"otherAssetCivilDateSchema":             true,
		"ownershipCounterRevisionSchema":        true,
		"ownershipDateSchema":                   true,
		"ownershipLabelSchema":                  true,
		"refineDocumentEnvelopeSchema":          true,
		"refineGovernanceEnvelopeSchema":        true,
		"refineOwnershipEnvelopeSchema":         true,
		"refineEvidenceEnvelopeSchema":          true,
		"refineSourcesEnvelopeSchema":           true,
		"refineDocumentMutationEnvelopeFields":  true,
		"refineOwnershipMutationEnvelopeFields": true,
		"refineEvidenceMutationFields":          true,
		"evidenceEnvelopeSchema":                true,
		"sourcesSyncCoverageEnvelopeSchema":     true,
		"documentIDSchema":                      true,
		"documentRecordedAtSchema":              true,
		"documentUTCInstantSchema":              true,
		"documentSHA256Schema":                  true,
		"documentTextSchema":                    true,
		"governanceTextSchema":                  true,
		"governanceCanonicalIDSchema":           true,
		"goalsCanonicalIDSchema":                true,
		"closeNonBlankStringSchema":             true,
		"sourcesNonNegativeIntSchema":           true,
		"sourcesProvenanceIDSchema":             true,
		"evidenceSingleLineTextSchema":          true,
		"evidenceMultilineNoteSchema":           true,
		"sourcesBoundedSingleLineSchema":        true,
	}

	fset := token.NewFileSet()
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}

		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.FuncDecl:
				if node.Recv != nil {
					return true
				}
				name := node.Name.Name
				if path != "ops_envelope_schema.go" {
					if duplicateEnvelopeDecl.MatchString(name) || duplicateMutationDecl.MatchString(name) {
						t.Errorf("%s: duplicate envelope refiner %s must live in ops_envelope_schema.go", path, name)
					}
					if retiredHelpers[name] {
						t.Errorf("%s: retired private helper %s must not be redefined; use ops_envelope_schema.go", path, name)
					}
				}
			case *ast.CallExpr:
				ident, ok := node.Fun.(*ast.Ident)
				if !ok {
					return true
				}
				if retiredHelpers[ident.Name] {
					pos := fset.Position(ident.Pos())
					t.Errorf("%s:%d: call to retired private helper %s; use ops_envelope_schema.go", path, pos.Line, ident.Name)
				}
			}
			return true
		})
	}
}
