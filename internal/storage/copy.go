package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Keep the existing verification receipt names independent of an adapter's tables.
// Parent collections (scenario, dataset, inventory) precede every referencing
// child collection so VerifyReader can validate cross-collection references in
// a single streaming pass.
type collection struct {
	name, receipt string
	since         int
}

var collections = []collection{
	{"scenario", "scenario", 1}, {"assumption", "scenario_assumption", 1}, {"account", "scenario_account", 1},
	{"scenario_rev", "scenario_revision", 13},
	{"quote", "quote", 1}, {"quote_obs", "quote_observation", 13},
	{"original", "browser_backup", 1}, {"receipt", "import_receipt", 1},
	{"start", "history_start", 0}, {"budget", "plan", 0}, {"history", "plan_history", 0},
	{"reference", "reference_data", 3}, {"dataset", "review_dataset", 4}, {"review", "household_review", 4},
	{"hsareceipt", "hsa_receipt", 12}, {"hsareceipt_rev", "hsa_receipt_revision", 13},
	{"realestate", "real_estate_property", 11}, {"realestate_rev", "real_estate_property_revision", 13},
	{"equitygrant", "equity_grant", 10}, {"equitygrant_rev", "equity_grant_revision", 13},
	{"currency", "household_currency_record", 9}, {"currency_rev", "household_currency_revision", 13},
	{"inventory", "investment_account", 7}, {"valuation", "investment_valuation", 8}, {"investflow", "investment_flow", 8},
	{"transfer", "account_transfer", 5}, {"statement", "brokerage_statement", 5},
	{"householdentity", "household_entity", 14}, {"householdentityrev", "household_entity_revision", 14},
	{"estateinstrument", "estate_instrument", 14}, {"estateinstrumentrev", "estate_instrument_revision", 14},
	{"ownershipedge", "ownership_edge", 14}, {"ownershipedgerev", "ownership_edge_revision", 14},
	{"documentref", "document_ref", 15}, {"documentrefrev", "document_ref_revision", 15},
	{"advisorcontact", "advisor_contact", 15}, {"advisorcontactrev", "advisor_contact_revision", 15},
	{"otherasset", "other_asset", 16}, {"otherassetrev", "other_asset_revision", 16},
	{"insurancepolicy", "insurance_policy", 17}, {"insurancepolicyrev", "insurance_policy_revision", 17},
	{"householdmandate", "household_mandate", 18}, {"householdmandaterev", "household_mandate_revision", 18},
}

type revisionCollectionSpec struct {
	parentName           string
	parentReceipt        string
	entityPartCount      int
	strictCurrentHistory bool
}

var revisionCollections = map[string]revisionCollectionSpec{
	"quote_obs":           {parentName: "quote", parentReceipt: "quote", entityPartCount: 1},
	"scenario_rev":        {parentName: "scenario", parentReceipt: "scenario", entityPartCount: 1},
	"equitygrant_rev":     {parentName: "equitygrant", parentReceipt: "equity_grant", entityPartCount: 1},
	"realestate_rev":      {parentName: "realestate", parentReceipt: "real_estate_property", entityPartCount: 1},
	"hsareceipt_rev":      {parentName: "hsareceipt", parentReceipt: "hsa_receipt", entityPartCount: 1},
	"currency_rev":        {parentName: "currency", parentReceipt: "household_currency_record", entityPartCount: 2},
	"householdentityrev":  {parentName: "householdentity", parentReceipt: "household_entity", entityPartCount: 1, strictCurrentHistory: true},
	"estateinstrumentrev": {parentName: "estateinstrument", parentReceipt: "estate_instrument", entityPartCount: 1, strictCurrentHistory: true},
	"ownershipedgerev":    {parentName: "ownershipedge", parentReceipt: "ownership_edge", entityPartCount: 1, strictCurrentHistory: true},
	"documentrefrev":      {parentName: "documentref", parentReceipt: "document_ref", entityPartCount: 1, strictCurrentHistory: true},
	"advisorcontactrev":   {parentName: "advisorcontact", parentReceipt: "advisor_contact", entityPartCount: 1, strictCurrentHistory: true},
	"otherassetrev":       {parentName: "otherasset", parentReceipt: "other_asset", entityPartCount: 1, strictCurrentHistory: true},
	"insurancepolicyrev":  {parentName: "insurancepolicy", parentReceipt: "insurance_policy", entityPartCount: 1, strictCurrentHistory: true},
	"householdmandaterev": {parentName: "householdmandate", parentReceipt: "household_mandate", entityPartCount: 1, strictCurrentHistory: true},
}

// IntegrityIssue describes one invalid JSON payload, malformed key, or broken
// cross-collection reference discovered while verifying a household snapshot.
type IntegrityIssue struct {
	Code       string   `json:"code"`
	Collection string   `json:"collection"`
	Key        []string `json:"key"`
	Field      string   `json:"field,omitempty"`
	Target     string   `json:"target,omitempty"`
	TargetKey  string   `json:"targetKey,omitempty"`
	Message    string   `json:"message"`
}

type jsonStringField struct {
	field    string
	nullable bool
}

var embeddedJSONFields = map[string][]jsonStringField{
	"assumption":          {{field: "value"}},
	"account":             {{field: "assumptions"}},
	"budget":              {{field: "payload"}},
	"history":             {{field: "old_payload", nullable: true}, {field: "new_payload", nullable: true}},
	"statement":           {{field: "statement_json"}},
	"inventory":           {{field: "account_json"}},
	"valuation":           {{field: "account_json"}},
	"investflow":          {{field: "flow_json"}},
	"currency":            {{field: "document"}},
	"equitygrant":         {{field: "grant_json"}},
	"realestate":          {{field: "property_json"}},
	"hsareceipt":          {{field: "receipt_json"}},
	"quote_obs":           {{field: "envelope_json"}},
	"scenario_rev":        {{field: "envelope_json"}},
	"equitygrant_rev":     {{field: "envelope_json"}},
	"realestate_rev":      {{field: "envelope_json"}},
	"hsareceipt_rev":      {{field: "envelope_json"}},
	"currency_rev":        {{field: "envelope_json"}},
	"householdentity":     {{field: "envelope_json"}},
	"householdentityrev":  {{field: "envelope_json"}},
	"estateinstrument":    {{field: "envelope_json"}},
	"estateinstrumentrev": {{field: "envelope_json"}},
	"ownershipedge":       {{field: "envelope_json"}},
	"ownershipedgerev":    {{field: "envelope_json"}},
	"documentref":         {{field: "envelope_json"}},
	"documentrefrev":      {{field: "envelope_json"}},
	"advisorcontact":      {{field: "envelope_json"}},
	"advisorcontactrev":   {{field: "envelope_json"}},
	"otherasset":          {{field: "envelope_json"}},
	"otherassetrev":       {{field: "envelope_json"}},
	"insurancepolicy":     {{field: "envelope_json"}},
	"insurancepolicyrev":  {{field: "envelope_json"}},
	"householdmandate":    {{field: "envelope_json"}},
	"householdmandaterev": {{field: "envelope_json"}},
}

// VerifyReader validates JSON payloads and cross-collection referential
// integrity across all logical collections visible at schemaVersion in one
// read-only snapshot. Storage read errors are returned as error; data
// integrity violations are returned in deterministic order in issues.
func VerifyReader(r Reader, schemaVersion int) (map[string]int64, []IntegrityIssue, error) {
	records := make(map[string]int64, len(collections))
	issues := []IntegrityIssue{}
	scenarios := map[string]struct{}{}
	datasets := map[string]struct{}{}
	inventories := map[string]struct{}{}
	currentEntities := map[string]map[string]struct{}{
		"quote":            {},
		"scenario":         {},
		"equitygrant":      {},
		"realestate":       {},
		"hsareceipt":       {},
		"currency":         {},
		"householdentity":  {},
		"estateinstrument": {},
		"ownershipedge":    {},
		"documentref":      {},
		"advisorcontact":   {},
		"otherasset":       {},
		"insurancepolicy":  {},
		"householdmandate": {},
	}
	c1Current := map[string]map[string]c1CurrentState{
		"householdentity":  {},
		"estateinstrument": {},
		"ownershipedge":    {},
		"documentref":      {},
		"advisorcontact":   {},
		"otherasset":       {},
		"insurancepolicy":  {},
		"householdmandate": {},
	}
	activeHouseholdEntities := map[string]struct{}{}

	for _, c := range collections {
		if schemaVersion < c.since {
			continue
		}
		name := c.name
		receipt := c.receipt
		expectedParts := len(relations["v1/"+name].keys)
		revSpec, isRevCollection := revisionCollections[name]
		var latestByEntity map[string]latestRevisionState
		var revisionsByEntity map[string]map[int64]c1RevisionEntry
		if isRevCollection {
			latestByEntity = map[string]latestRevisionState{}
			if revSpec.strictCurrentHistory {
				revisionsByEntity = map[string]map[int64]c1RevisionEntry{}
			}
		}
		var count int64
		err := walk(r, name, func(row Record) error {
			count++
			parts := slices.Clone(row.Parts)
			if parts == nil {
				parts = []string{}
			}
			if expectedParts > 0 && len(parts) != expectedParts {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_key",
					Collection: receipt,
					Key:        parts,
					Message:    fmt.Sprintf("%s %s has %d key parts, want %d", receipt, formatRecordKey(parts), len(parts), expectedParts),
				})
			}

			switch name {
			case "scenario":
				if len(parts) == 1 && parts[0] != "" {
					scenarios[parts[0]] = struct{}{}
					currentEntities["scenario"][entityKeyID(parts)] = struct{}{}
				}
			case "dataset":
				if len(parts) == 1 && parts[0] != "" {
					datasets[parts[0]] = struct{}{}
				}
			case "inventory":
				if len(parts) == 1 && parts[0] != "" {
					inventories[parts[0]] = struct{}{}
				}
			case "quote", "equitygrant", "realestate", "hsareceipt", "currency":
				if len(parts) == expectedParts {
					currentEntities[name][entityKeyID(parts)] = struct{}{}
				}
			case "householdentity", "estateinstrument", "ownershipedge", "documentref", "advisorcontact", "otherasset", "insurancepolicy", "householdmandate":
				if len(parts) == expectedParts {
					currentEntities[name][entityKeyID(parts)] = struct{}{}
				}
			}

			var fields map[string]json.RawMessage
			embeddedBad := false
			if !json.Valid(row.Value) || json.Unmarshal(row.Value, &fields) != nil || fields == nil {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Message:    fmt.Sprintf("invalid %s JSON record at %s", receipt, formatRecordKey(parts)),
				})
				fields = nil
			} else {
				for _, spec := range embeddedJSONFields[name] {
					if issue, bad := checkEmbeddedJSONField(receipt, parts, fields, spec); bad {
						issues = append(issues, issue)
						embeddedBad = true
					}
				}
			}

			if isRevCollection {
				if revSpec.strictCurrentHistory {
					issues = append(issues, validateC1RevisionKey(name, receipt, parts, expectedParts)...)
				}
				revInfo, revIssues := validateRevisionRow(receipt, parts, fields, expectedParts, embeddedBad)
				issues = append(issues, revIssues...)
				if revInfo.valid {
					eParts := parts[:revSpec.entityPartCount]
					eKey := entityKeyID(eParts)
					prev, seen := latestByEntity[eKey]
					if !seen || revInfo.rev > prev.rev {
						latestByEntity[eKey] = latestRevisionState{
							rev:         revInfo.rev,
							parts:       parts,
							entityParts: eParts,
							status:      revInfo.status,
						}
					}
					if revSpec.strictCurrentHistory {
						if revisionsByEntity[eKey] == nil {
							revisionsByEntity[eKey] = map[int64]c1RevisionEntry{}
						}
						revisionsByEntity[eKey][revInfo.rev] = c1RevisionEntry{
							status:    revInfo.status,
							envDigest: revInfo.envDigest,
							parts:     parts,
						}
						switch name {
						case "ownershipedgerev":
							if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateOwnershipEdgePayload(receipt, parts, eParts[0], revInfo.rawPayload, nil)...)
							}
						case "documentrefrev":
							if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateDocumentRefPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "advisorcontactrev":
							if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateAdvisorContactPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "otherassetrev":
							if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateOtherAssetPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "insurancepolicyrev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateInsurancePolicyPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "householdmandaterev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateHouseholdMandatePayload(receipt, parts, revInfo.rawPayload)...)
							}
						}
					}
				}
				return nil
			}

			switch name {
			case "householdentity", "estateinstrument", "ownershipedge", "documentref", "advisorcontact", "otherasset", "insurancepolicy", "householdmandate":
				curState, curIssues := validateC1CurrentRow(name, receipt, parts, fields, expectedParts, embeddedBad, activeHouseholdEntities)
				issues = append(issues, curIssues...)
				if len(parts) == expectedParts {
					eKey := entityKeyID(parts)
					c1Current[name][eKey] = curState
					if name == "householdentity" && curState.isActive && parts[0] != "" {
						activeHouseholdEntities[parts[0]] = struct{}{}
					}
				}
			case "assumption", "account", "statement":
				if len(parts) >= 1 {
					if _, ok := scenarios[parts[0]]; !ok {
						issues = append(issues, orphanIssue(receipt, parts, "", "scenario", parts[0]))
					}
				}
			case "review":
				if len(parts) >= 1 {
					if _, ok := scenarios[parts[0]]; !ok {
						issues = append(issues, orphanIssue(receipt, parts, "", "scenario", parts[0]))
					}
				}
				if fields != nil {
					if issue, bad := checkFieldRef(receipt, parts, fields, "history_digest", "review_dataset", datasets); bad {
						issues = append(issues, issue)
					}
				}
			case "transfer":
				if fields != nil {
					if issue, bad := checkFieldRef(receipt, parts, fields, "scenario_id", "scenario", scenarios); bad {
						issues = append(issues, issue)
					}
				}
			case "valuation":
				if len(parts) >= 1 {
					if _, ok := inventories[parts[0]]; !ok {
						issues = append(issues, orphanIssue(receipt, parts, "", "investment_account", parts[0]))
					}
				}
			}
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
		if isRevCollection {
			if revSpec.strictCurrentHistory {
				issues = append(issues, checkStrictCurrentHistory(receipt, revSpec, c1Current[revSpec.parentName], latestByEntity, revisionsByEntity)...)
			} else {
				parents := currentEntities[revSpec.parentName]
				for eKey, state := range latestByEntity {
					_, existsInCurrent := parents[eKey]
					targetKey := formatTargetKey(state.entityParts)
					switch state.status {
					case EnvelopeStatusActive:
						if !existsInCurrent {
							issues = append(issues, orphanIssue(receipt, state.parts, "", revSpec.parentReceipt, targetKey))
						}
					case EnvelopeStatusTombstoned:
						if existsInCurrent {
							issues = append(issues, tombstoneCurrentMismatchIssue(receipt, state.parts, revSpec.parentReceipt, targetKey))
						}
					}
				}
			}
		}
		records[receipt] = count
	}

	sort.Slice(issues, func(i, j int) bool {
		a, b := issues[i], issues[j]
		if a.Collection != b.Collection {
			return a.Collection < b.Collection
		}
		if cmp := slices.Compare(a.Key, b.Key); cmp != 0 {
			return cmp < 0
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		if a.Field != b.Field {
			return a.Field < b.Field
		}
		if a.Target != b.Target {
			return a.Target < b.Target
		}
		return a.TargetKey < b.TargetKey
	})
	return records, issues, nil
}

func checkEmbeddedJSONField(receipt string, parts []string, fields map[string]json.RawMessage, spec jsonStringField) (IntegrityIssue, bool) {
	raw, exists := fields[spec.field]
	trimmed := bytes.TrimSpace(raw)
	if !exists || len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		if spec.nullable {
			return IntegrityIssue{}, false
		}
		return IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      spec.field,
			Message:    fmt.Sprintf("invalid %s.%s JSON payload at %s", receipt, spec.field, formatRecordKey(parts)),
		}, true
	}
	var payload string
	if err := json.Unmarshal(trimmed, &payload); err != nil || !json.Valid([]byte(payload)) {
		return IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      spec.field,
			Message:    fmt.Sprintf("invalid %s.%s JSON payload at %s", receipt, spec.field, formatRecordKey(parts)),
		}, true
	}
	return IntegrityIssue{}, false
}

func checkFieldRef(receipt string, parts []string, fields map[string]json.RawMessage, field, target string, valid map[string]struct{}) (IntegrityIssue, bool) {
	raw, exists := fields[field]
	trimmed := bytes.TrimSpace(raw)
	if !exists || len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return orphanIssue(receipt, parts, field, target, ""), true
	}
	var ref string
	if err := json.Unmarshal(trimmed, &ref); err != nil {
		return IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("invalid %s.%s reference value at %s", receipt, field, formatRecordKey(parts)),
		}, true
	}
	if ref == "" {
		return orphanIssue(receipt, parts, field, target, ""), true
	}
	if _, ok := valid[ref]; !ok {
		return orphanIssue(receipt, parts, field, target, ref), true
	}
	return IntegrityIssue{}, false
}

func orphanIssue(receipt string, parts []string, field, target, targetKey string) IntegrityIssue {
	var msg string
	if field != "" {
		msg = fmt.Sprintf("%s %s field %s references missing %s %q", receipt, formatRecordKey(parts), field, target, targetKey)
	} else {
		msg = fmt.Sprintf("%s %s references missing %s %q", receipt, formatRecordKey(parts), target, targetKey)
	}
	return IntegrityIssue{
		Code:       "orphan_reference",
		Collection: receipt,
		Key:        parts,
		Field:      field,
		Target:     target,
		TargetKey:  targetKey,
		Message:    msg,
	}
}

func tombstoneCurrentMismatchIssue(receipt string, parts []string, target, targetKey string) IntegrityIssue {
	return IntegrityIssue{
		Code:       "tombstone_current_mismatch",
		Collection: receipt,
		Key:        parts,
		Target:     target,
		TargetKey:  targetKey,
		Message:    fmt.Sprintf("%s %s highest revision is tombstoned but %s %q still exists", receipt, formatRecordKey(parts), target, targetKey),
	}
}

type latestRevisionState struct {
	rev         int64
	parts       []string
	entityParts []string
	status      EnvelopeStatus
}

func entityKeyID(parts []string) string {
	return strings.Join(parts, "\x00")
}

func formatTargetKey(parts []string) string {
	return strings.Join(parts, "/")
}

func parseExactPositiveInt64(raw json.RawMessage) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] < '1' || trimmed[0] > '9' {
		return 0, errors.New("revision must be a positive integer")
	}
	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, errors.New("revision must be a positive integer")
		}
	}
	n, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil || n <= 0 {
		return 0, errors.New("revision must be a positive int64")
	}
	return n, nil
}

type validatedRevision struct {
	rev           int64
	status        EnvelopeStatus
	schemaVersion int
	envDigest     [32]byte
	rawPayload    json.RawMessage
	valid         bool
}

type c1CurrentState struct {
	parts     []string
	rev       int64
	hasRev    bool
	isActive  bool
	envDigest [32]byte
	hasDigest bool
}

type c1RevisionEntry struct {
	status    EnvelopeStatus
	envDigest [32]byte
	parts     []string
}

func canonicalEnvelopeDigest(raw []byte) ([32]byte, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return [32]byte{}, false
	}
	canon, err := json.Marshal(v)
	if err != nil {
		return [32]byte{}, false
	}
	return sha256.Sum256(canon), true
}

func validateRevisionRow(
	receipt string,
	parts []string,
	fields map[string]json.RawMessage,
	expectedParts int,
	embeddedBad bool,
) (validatedRevision, []IntegrityIssue) {
	var issues []IntegrityIssue
	var revKey int64
	var revKeyStr string
	keyValid := false

	if len(parts) == expectedParts {
		revKeyStr = parts[len(parts)-1]
		parsed, err := ParseRevisionKey(revKeyStr)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has invalid revision_key: %v", receipt, formatRecordKey(parts), err),
			})
		} else {
			revKey = parsed
			keyValid = true
		}
	}

	if fields == nil {
		return validatedRevision{}, issues
	}

	revCol, revColErr := parseExactPositiveInt64(fields["revision"])
	if revColErr != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "revision",
			Message:    fmt.Sprintf("invalid %s.revision at %s: %v", receipt, formatRecordKey(parts), revColErr),
		})
	} else if keyValid && revCol != revKey {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Field:      "revision",
			Message:    fmt.Sprintf("%s %s revision %d does not match revision_key %q", receipt, formatRecordKey(parts), revCol, revKeyStr),
		})
	}

	if embeddedBad {
		return validatedRevision{}, issues
	}

	var envStr string
	if err := json.Unmarshal(bytes.TrimSpace(fields["envelope_json"]), &envStr); err != nil {
		return validatedRevision{}, issues
	}
	rawEnv := []byte(envStr)
	if !utf8.Valid(rawEnv) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: must be valid UTF-8", receipt, formatRecordKey(parts)),
		})
		return validatedRevision{}, issues
	}

	hdr, rawPayload, hasPayload, hasSchemaVersion, err := decodeRawEnvelope(rawEnv)
	if err != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: %v", receipt, formatRecordKey(parts), err),
		})
		return validatedRevision{}, issues
	}
	if !hasSchemaVersion || hdr.SchemaVersion < 1 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: schemaVersion must be >= 1", receipt, formatRecordKey(parts)),
		})
		return validatedRevision{}, issues
	}
	if err := validateEnvelopeFields(
		hdr.Revision,
		hdr.Status,
		hdr.EffectiveAt,
		hdr.RecordedAt,
		hdr.ActorEntityID,
		hdr.SourceDocID,
		hdr.ProposalID,
	); err != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: %v", receipt, formatRecordKey(parts), err),
		})
		return validatedRevision{}, issues
	}

	trimmedPayload := bytes.TrimSpace(rawPayload)
	if hdr.Status == EnvelopeStatusActive {
		if !hasPayload || len(trimmedPayload) == 0 || bytes.Equal(trimmedPayload, []byte("null")) || !utf8.Valid(trimmedPayload) || !json.Valid(trimmedPayload) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "envelope_json",
				Message:    fmt.Sprintf("invalid %s.envelope_json at %s: active envelope requires non-null valid JSON payload", receipt, formatRecordKey(parts)),
			})
			return validatedRevision{}, issues
		}
	} else if hasPayload && len(trimmedPayload) > 0 && (!utf8.Valid(trimmedPayload) || !json.Valid(trimmedPayload)) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: tombstoned envelope payload must be valid JSON", receipt, formatRecordKey(parts)),
		})
		return validatedRevision{}, issues
	}

	envRev, _ := ParseCanonicalRevision(hdr.Revision)
	if keyValid && envRev != revKey {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("%s %s envelope revision %d does not match revision_key %q", receipt, formatRecordKey(parts), envRev, revKeyStr),
		})
	} else if revColErr == nil && envRev != revCol {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("%s %s envelope revision %d does not match revision column %d", receipt, formatRecordKey(parts), envRev, revCol),
		})
	}

	if !keyValid {
		return validatedRevision{}, issues
	}
	digest, _ := canonicalEnvelopeDigest(rawEnv)
	return validatedRevision{
		rev:           revKey,
		status:        hdr.Status,
		schemaVersion: hdr.SchemaVersion,
		envDigest:     digest,
		rawPayload:    trimmedPayload,
		valid:         true,
	}, issues
}

func validateC1RevisionKey(name, receipt string, parts []string, expectedParts int) []IntegrityIssue {
	if len(parts) != expectedParts {
		return nil
	}
	if parts[0] == "" {
		return []IntegrityIssue{{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Message:    fmt.Sprintf("%s %s has empty key", receipt, formatRecordKey(parts)),
		}}
	}
	if name == "ownershipedgerev" {
		kind, _, err := parseCanonicalAssetRef(parts[0])
		if err != nil || !isCanonicalAssetKind(kind) {
			return []IntegrityIssue{{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has invalid asset_ref key: must be canonical account|property|policy|grant|other:<encoded-id>", receipt, formatRecordKey(parts)),
			}}
		}
	}
	if name == "householdmandaterev" && parts[0] != "default" {
		return []IntegrityIssue{{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Message:    fmt.Sprintf("%s %s has non-singleton key %q: must be \"default\"", receipt, formatRecordKey(parts), parts[0]),
		}}
	}
	return nil
}

func validateC1CurrentRow(
	name string,
	receipt string,
	parts []string,
	fields map[string]json.RawMessage,
	expectedParts int,
	embeddedBad bool,
	activeEntities map[string]struct{},
) (c1CurrentState, []IntegrityIssue) {
	state := c1CurrentState{parts: parts}
	var issues []IntegrityIssue

	if len(parts) == expectedParts {
		if parts[0] == "" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has empty key", receipt, formatRecordKey(parts)),
			})
		} else if name == "ownershipedge" {
			kind, _, err := parseCanonicalAssetRef(parts[0])
			if err != nil || !isCanonicalAssetKind(kind) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_key",
					Collection: receipt,
					Key:        parts,
					Message:    fmt.Sprintf("%s %s has invalid asset_ref key: must be canonical account|property|policy|grant|other:<encoded-id>", receipt, formatRecordKey(parts)),
				})
			}
		} else if name == "householdmandate" && parts[0] != "default" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has non-singleton key %q: must be \"default\"", receipt, formatRecordKey(parts), parts[0]),
			})
		}
	}

	if fields == nil {
		return state, issues
	}

	revCol, revColErr := parseExactPositiveInt64(fields["revision"])
	if revColErr != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "revision",
			Message:    fmt.Sprintf("invalid %s.revision at %s: %v", receipt, formatRecordKey(parts), revColErr),
		})
	} else {
		state.rev = revCol
		state.hasRev = true
	}

	if embeddedBad {
		return state, issues
	}

	var envStr string
	if err := json.Unmarshal(bytes.TrimSpace(fields["envelope_json"]), &envStr); err != nil {
		return state, issues
	}
	rawEnv := []byte(envStr)
	if !utf8.Valid(rawEnv) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: must be valid UTF-8", receipt, formatRecordKey(parts)),
		})
		return state, issues
	}

	hdr, rawPayload, hasPayload, hasSchemaVersion, err := decodeRawEnvelope(rawEnv)
	if err != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: %v", receipt, formatRecordKey(parts), err),
		})
		return state, issues
	}
	if !hasSchemaVersion || hdr.SchemaVersion < 1 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: schemaVersion must be >= 1", receipt, formatRecordKey(parts)),
		})
		return state, issues
	}
	if err := validateEnvelopeFields(
		hdr.Revision,
		hdr.Status,
		hdr.EffectiveAt,
		hdr.RecordedAt,
		hdr.ActorEntityID,
		hdr.SourceDocID,
		hdr.ProposalID,
	); err != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: %v", receipt, formatRecordKey(parts), err),
		})
		return state, issues
	}

	if hdr.Status != EnvelopeStatusActive {
		issues = append(issues, IntegrityIssue{
			Code:       "tombstone_current_mismatch",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("%s %s current row has non-active status %q", receipt, formatRecordKey(parts), hdr.Status),
		})
		return state, issues
	}
	state.isActive = true

	trimmedPayload := bytes.TrimSpace(rawPayload)
	if !hasPayload || len(trimmedPayload) == 0 || bytes.Equal(trimmedPayload, []byte("null")) || !utf8.Valid(trimmedPayload) || !json.Valid(trimmedPayload) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: active envelope requires non-null valid JSON payload", receipt, formatRecordKey(parts)),
		})
		return state, issues
	}

	envRev, _ := ParseCanonicalRevision(hdr.Revision)
	if revColErr == nil && envRev != revCol {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("%s %s envelope revision %d does not match revision column %d", receipt, formatRecordKey(parts), envRev, revCol),
		})
	}

	if digest, ok := canonicalEnvelopeDigest(rawEnv); ok {
		state.envDigest = digest
		state.hasDigest = true
	}

	if (name == "insurancepolicy" || name == "householdmandate") && hdr.SchemaVersion > 1 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), hdr.SchemaVersion),
		})
	}

	if hdr.SchemaVersion == 1 && len(parts) == expectedParts {
		switch name {
		case "householdentity":
			issues = append(issues, validateHouseholdEntityPayload(receipt, parts, trimmedPayload)...)
		case "estateinstrument":
			issues = append(issues, validateEstateInstrumentPayload(receipt, parts, trimmedPayload, activeEntities)...)
		case "ownershipedge":
			issues = append(issues, validateOwnershipEdgePayload(receipt, parts, parts[0], trimmedPayload, activeEntities)...)
		case "documentref":
			issues = append(issues, validateDocumentRefPayload(receipt, parts, trimmedPayload)...)
		case "advisorcontact":
			issues = append(issues, validateAdvisorContactPayload(receipt, parts, trimmedPayload)...)
		case "otherasset":
			issues = append(issues, validateOtherAssetPayload(receipt, parts, trimmedPayload)...)
		case "insurancepolicy":
			issues = append(issues, validateInsurancePolicyPayload(receipt, parts, trimmedPayload)...)
		case "householdmandate":
			issues = append(issues, validateHouseholdMandatePayload(receipt, parts, trimmedPayload)...)
		}
	}
	return state, issues
}

func checkStrictCurrentHistory(
	receipt string,
	revSpec revisionCollectionSpec,
	currentByEntity map[string]c1CurrentState,
	latestByEntity map[string]latestRevisionState,
	revisionsByEntity map[string]map[int64]c1RevisionEntry,
) []IntegrityIssue {
	var issues []IntegrityIssue

	latestKeys := make([]string, 0, len(latestByEntity))
	for k := range latestByEntity {
		latestKeys = append(latestKeys, k)
	}
	sort.Strings(latestKeys)
	for _, eKey := range latestKeys {
		state := latestByEntity[eKey]
		cur, existsInCurrent := currentByEntity[eKey]
		targetKey := formatTargetKey(state.entityParts)
		switch state.status {
		case EnvelopeStatusActive:
			if !existsInCurrent {
				issues = append(issues, orphanIssue(receipt, state.parts, "", revSpec.parentReceipt, targetKey))
			} else if cur.hasRev && cur.rev != state.rev {
				if _, hasCurRev := revisionsByEntity[eKey][cur.rev]; hasCurRev {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_key",
						Collection: revSpec.parentReceipt,
						Key:        cur.parts,
						Field:      "revision",
						Target:     receipt,
						TargetKey:  formatTargetKey(state.parts),
						Message:    fmt.Sprintf("%s %s current revision %d diverges from latest %s revision %d", revSpec.parentReceipt, formatRecordKey(cur.parts), cur.rev, receipt, state.rev),
					})
				}
			}
		case EnvelopeStatusTombstoned:
			if existsInCurrent {
				issues = append(issues, tombstoneCurrentMismatchIssue(receipt, state.parts, revSpec.parentReceipt, targetKey))
			}
		}
	}

	currentKeys := make([]string, 0, len(currentByEntity))
	for k := range currentByEntity {
		currentKeys = append(currentKeys, k)
	}
	sort.Strings(currentKeys)
	for _, eKey := range currentKeys {
		cur := currentByEntity[eKey]
		if !cur.hasRev {
			continue
		}
		entry, ok := revisionsByEntity[eKey][cur.rev]
		if !ok {
			wantParts := append(slices.Clone(cur.parts), FormatRevisionKey(cur.rev))
			issues = append(issues, orphanIssue(revSpec.parentReceipt, cur.parts, "revision", receipt, formatTargetKey(wantParts)))
			continue
		}
		if entry.status == EnvelopeStatusTombstoned {
			if latest, okLatest := latestByEntity[eKey]; !okLatest || latest.status != EnvelopeStatusTombstoned {
				issues = append(issues, tombstoneCurrentMismatchIssue(revSpec.parentReceipt, cur.parts, receipt, formatTargetKey(entry.parts)))
			}
			continue
		}
		if cur.hasDigest && entry.envDigest != cur.envDigest {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: revSpec.parentReceipt,
				Key:        cur.parts,
				Field:      "envelope_json",
				Target:     receipt,
				TargetKey:  formatTargetKey(entry.parts),
				Message:    fmt.Sprintf("%s %s envelope_json diverges from %s %s", revSpec.parentReceipt, formatRecordKey(cur.parts), receipt, formatTargetKey(entry.parts)),
			})
		}
	}

	return issues
}

func isCanonicalAssetRefUnreserved(b byte) bool {
	return ('A' <= b && b <= 'Z') ||
		('a' <= b && b <= 'z') ||
		('0' <= b && b <= '9') ||
		b == '-' || b == '.' || b == '_' || b == '~'
}

func fromCanonicalUpperHex(b byte) (byte, bool) {
	switch {
	case '0' <= b && b <= '9':
		return b - '0', true
	case 'A' <= b && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func isCanonicalAssetKind(kind string) bool {
	switch kind {
	case "account", "property", "policy", "grant", "other":
		return true
	default:
		return false
	}
}

func parseCanonicalAssetRef(raw string) (string, string, error) {
	if !utf8.ValidString(raw) {
		return "", "", errors.New("reference must be valid UTF-8")
	}
	prefix, encoded, ok := strings.Cut(raw, ":")
	if !ok {
		return "", "", errors.New("reference must have format <kind>:<encoded-id>")
	}
	switch prefix {
	case "account", "property", "policy", "grant", "other", "entity", "doc":
	default:
		return "", "", fmt.Errorf("unknown reference prefix %q", prefix)
	}
	if encoded == "" {
		return "", "", errors.New("reference ID must be nonempty")
	}
	decoded := make([]byte, 0, len(encoded))
	for i := 0; i < len(encoded); i++ {
		c := encoded[i]
		switch {
		case c == ':':
			return "", "", errors.New("reference must not contain extra raw colons")
		case isCanonicalAssetRefUnreserved(c):
			decoded = append(decoded, c)
		case c == '%':
			if i+2 >= len(encoded) {
				return "", "", errors.New("reference has truncated percent-encoding")
			}
			hi, okHi := fromCanonicalUpperHex(encoded[i+1])
			lo, okLo := fromCanonicalUpperHex(encoded[i+2])
			if !okHi || !okLo {
				return "", "", errors.New("reference percent-encoding must use uppercase hex")
			}
			val := (hi << 4) | lo
			if isCanonicalAssetRefUnreserved(val) {
				return "", "", errors.New("reference must not percent-encode unreserved bytes")
			}
			decoded = append(decoded, val)
			i += 2
		default:
			return "", "", fmt.Errorf("reference contains unencoded byte 0x%02X", c)
		}
	}
	if !utf8.Valid(decoded) {
		return "", "", errors.New("decoded reference ID must be valid UTF-8")
	}
	id := string(decoded)
	if id == "" || strings.TrimSpace(id) != id || strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return "", "", errors.New("invalid decoded reference ID")
	}
	return prefix, id, nil
}

func checkC1EntityRef(receipt string, parts []string, field, rawRef string, activeEntities map[string]struct{}) (string, *IntegrityIssue) {
	kind, id, err := parseCanonicalAssetRef(rawRef)
	if err != nil || kind != "entity" {
		issue := IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("invalid %s.%s entity reference %q at %s", receipt, field, rawRef, formatRecordKey(parts)),
		}
		return "", &issue
	}
	if activeEntities != nil {
		if _, ok := activeEntities[id]; !ok {
			issue := orphanIssue(receipt, parts, field, "household_entity", id)
			return id, &issue
		}
	}
	return id, nil
}

func validateHouseholdEntityPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var payload struct {
		ID          string `json:"id"`
		Kind        string `json:"kind"`
		DisplayName string `json:"displayName"`
	}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	var issues []IntegrityIssue
	if payload.ID != parts[0] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), payload.ID, parts[0]),
		})
	}
	switch payload.Kind {
	case "person", "trust", "llc", "estate":
	default:
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "kind",
			Message:    fmt.Sprintf("%s %s has invalid entity kind %q", receipt, formatRecordKey(parts), payload.Kind),
		})
	}
	if strings.TrimSpace(payload.DisplayName) == "" {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "displayName",
			Message:    fmt.Sprintf("%s %s has empty displayName", receipt, formatRecordKey(parts)),
		})
	}
	return issues
}

func validateEstateInstrumentPayload(receipt string, parts []string, rawPayload []byte, activeEntities map[string]struct{}) []IntegrityIssue {
	var payload struct {
		ID           string   `json:"id"`
		Kind         string   `json:"kind"`
		SubjectRefs  []string `json:"subjectRefs"`
		Appointments []struct {
			EntityRef string `json:"entityRef"`
			WardRef   string `json:"wardRef"`
		} `json:"appointments"`
	}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	var issues []IntegrityIssue
	if payload.ID != parts[0] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), payload.ID, parts[0]),
		})
	}
	switch payload.Kind {
	case "revocable_trust", "irrevocable_trust", "will", "fin_poa", "med_poa":
	default:
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "kind",
			Message:    fmt.Sprintf("%s %s has invalid estate instrument kind %q", receipt, formatRecordKey(parts), payload.Kind),
		})
	}
	for i, ref := range payload.SubjectRefs {
		if _, issue := checkC1EntityRef(receipt, parts, fmt.Sprintf("subjectRefs[%d]", i), ref, activeEntities); issue != nil {
			issues = append(issues, *issue)
		}
	}
	for i, appt := range payload.Appointments {
		if _, issue := checkC1EntityRef(receipt, parts, fmt.Sprintf("appointments[%d].entityRef", i), appt.EntityRef, activeEntities); issue != nil {
			issues = append(issues, *issue)
		}
		if appt.WardRef != "" {
			if _, issue := checkC1EntityRef(receipt, parts, fmt.Sprintf("appointments[%d].wardRef", i), appt.WardRef, activeEntities); issue != nil {
				issues = append(issues, *issue)
			}
		}
	}
	return issues
}

type rawOwnershipShare struct {
	EntityRef string          `json:"entityRef"`
	Bps       json.RawMessage `json:"bps"`
}

func parseExactShareBps(raw json.RawMessage) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] < '1' || trimmed[0] > '9' {
		return 0, errors.New("bps must be a positive integer between 1 and 10000")
	}
	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, errors.New("bps must be an exact integer between 1 and 10000")
		}
	}
	n, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil || n < 1 || n > 10000 {
		return 0, errors.New("bps must be an integer between 1 and 10000")
	}
	return n, nil
}

func validateC1ShareGroup(receipt string, parts []string, field string, shares []rawOwnershipShare, required bool, activeEntities map[string]struct{}) []IntegrityIssue {
	if len(shares) == 0 {
		if required {
			return []IntegrityIssue{{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s field %s must be nonempty", receipt, formatRecordKey(parts), field),
			}}
		}
		return nil
	}
	var issues []IntegrityIssue
	seen := make(map[string]struct{}, len(shares))
	var total int64
	allBpsValid := true
	for i, share := range shares {
		entityField := fmt.Sprintf("%s[%d].entityRef", field, i)
		bpsField := fmt.Sprintf("%s[%d].bps", field, i)
		id, issue := checkC1EntityRef(receipt, parts, entityField, share.EntityRef, activeEntities)
		if issue != nil {
			issues = append(issues, *issue)
		}
		if id != "" {
			if _, dup := seen[id]; dup {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      entityField,
					Message:    fmt.Sprintf("%s %s field %s has duplicate entity reference %q", receipt, formatRecordKey(parts), entityField, share.EntityRef),
				})
			} else {
				seen[id] = struct{}{}
			}
		}
		bps, err := parseExactShareBps(share.Bps)
		if err != nil {
			allBpsValid = false
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      bpsField,
				Message:    fmt.Sprintf("%s %s field %s has corrupt basis-point share: %v", receipt, formatRecordKey(parts), bpsField, err),
			})
			continue
		}
		if total > math.MaxInt64-bps {
			allBpsValid = false
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s field %s basis-point share sum overflows integer bounds", receipt, formatRecordKey(parts), field),
			})
			continue
		}
		total += bps
	}
	if allBpsValid && total != 10000 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s basis-point shares must sum to exactly 10000, got %d", receipt, formatRecordKey(parts), field, total),
		})
	}
	return issues
}

func validateOwnershipEdgePayload(receipt string, parts []string, expectedAssetRef string, rawPayload []byte, activeEntities map[string]struct{}) []IntegrityIssue {
	var payload struct {
		AssetRef       string `json:"assetRef"`
		CurrentTitling struct {
			HolderRefs   []string `json:"holderRefs"`
			CustodianRef string   `json:"custodianRef"`
		} `json:"currentTitling"`
		TargetTitling struct {
			HolderRefs   []string `json:"holderRefs"`
			CustodianRef string   `json:"custodianRef"`
		} `json:"targetTitling"`
		Owners        []rawOwnershipShare `json:"owners"`
		Beneficiaries *struct {
			Applicability string              `json:"applicability"`
			Primary       []rawOwnershipShare `json:"primary"`
			Contingent    []rawOwnershipShare `json:"contingent"`
		} `json:"beneficiaries"`
	}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	var issues []IntegrityIssue
	if payload.AssetRef != expectedAssetRef {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "assetRef",
			Message:    fmt.Sprintf("%s %s payload assetRef %q does not match key %q", receipt, formatRecordKey(parts), payload.AssetRef, expectedAssetRef),
		})
	}
	for i, ref := range payload.CurrentTitling.HolderRefs {
		if _, issue := checkC1EntityRef(receipt, parts, fmt.Sprintf("currentTitling.holderRefs[%d]", i), ref, activeEntities); issue != nil {
			issues = append(issues, *issue)
		}
	}
	if payload.CurrentTitling.CustodianRef != "" {
		if _, issue := checkC1EntityRef(receipt, parts, "currentTitling.custodianRef", payload.CurrentTitling.CustodianRef, activeEntities); issue != nil {
			issues = append(issues, *issue)
		}
	}
	for i, ref := range payload.TargetTitling.HolderRefs {
		if _, issue := checkC1EntityRef(receipt, parts, fmt.Sprintf("targetTitling.holderRefs[%d]", i), ref, activeEntities); issue != nil {
			issues = append(issues, *issue)
		}
	}
	if payload.TargetTitling.CustodianRef != "" {
		if _, issue := checkC1EntityRef(receipt, parts, "targetTitling.custodianRef", payload.TargetTitling.CustodianRef, activeEntities); issue != nil {
			issues = append(issues, *issue)
		}
	}
	issues = append(issues, validateC1ShareGroup(receipt, parts, "owners", payload.Owners, true, activeEntities)...)
	if payload.Beneficiaries != nil {
		switch payload.Beneficiaries.Applicability {
		case "designated":
			issues = append(issues, validateC1ShareGroup(receipt, parts, "beneficiaries.primary", payload.Beneficiaries.Primary, false, activeEntities)...)
			issues = append(issues, validateC1ShareGroup(receipt, parts, "beneficiaries.contingent", payload.Beneficiaries.Contingent, false, activeEntities)...)
		case "", "unknown", "not_applicable":
			if len(payload.Beneficiaries.Primary) > 0 {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "beneficiaries.primary",
					Message:    fmt.Sprintf("%s %s field beneficiaries.primary must be empty when applicability is %q", receipt, formatRecordKey(parts), payload.Beneficiaries.Applicability),
				})
			}
			if len(payload.Beneficiaries.Contingent) > 0 {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "beneficiaries.contingent",
					Message:    fmt.Sprintf("%s %s field beneficiaries.contingent must be empty when applicability is %q", receipt, formatRecordKey(parts), payload.Beneficiaries.Applicability),
				})
			}
		default:
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "beneficiaries.applicability",
				Message:    fmt.Sprintf("%s %s has invalid beneficiaries.applicability %q", receipt, formatRecordKey(parts), payload.Beneficiaries.Applicability),
			})
		}
	}
	return issues
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')) {
			return false
		}
	}
	return true
}

func fromAnyHexByte(b byte) (byte, bool) {
	switch {
	case '0' <= b && b <= '9':
		return b - '0', true
	case 'a' <= b && b <= 'f':
		return b - 'a' + 10, true
	case 'A' <= b && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func isStoredLocalFileURI(raw string) bool {
	if !utf8.ValidString(raw) || len(raw) == 0 || len(raw) > 2048 || !strings.HasPrefix(raw, "file:///") {
		return false
	}
	if strings.TrimSpace(raw) != raw {
		return false
	}
	for _, r := range raw {
		if r == 0 || unicode.IsControl(r) || unicode.IsSpace(r) || r == '?' || r == '#' || r == '\\' {
			return false
		}
	}
	rest := raw[len("file:///"):]
	if rest == "" || strings.HasPrefix(rest, "/") {
		return false
	}
	segments := strings.Split(rest, "/")
	for i, seg := range segments {
		if seg == "" {
			return false
		}
		buf := make([]byte, 0, len(seg))
		for j := 0; j < len(seg); j++ {
			if seg[j] != '%' {
				buf = append(buf, seg[j])
				continue
			}
			if j+2 >= len(seg) {
				return false
			}
			hi, okHi := fromAnyHexByte(seg[j+1])
			lo, okLo := fromAnyHexByte(seg[j+2])
			if !okHi || !okLo {
				return false
			}
			buf = append(buf, (hi<<4)|lo)
			j += 2
		}
		if !utf8.Valid(buf) {
			return false
		}
		decoded := string(buf)
		for _, r := range decoded {
			if r == 0 || unicode.IsControl(r) || r == '\\' || r == '/' {
				return false
			}
		}
		if decoded == "." || decoded == ".." {
			return false
		}
		if i == 0 && len(segments) == 1 && len(decoded) == 2 &&
			(('A' <= decoded[0] && decoded[0] <= 'Z') || ('a' <= decoded[0] && decoded[0] <= 'z')) &&
			decoded[1] == ':' {
			return false
		}
	}
	return true
}

func validateC2LinkedRefs(receipt string, parts []string, refs []string) []IntegrityIssue {
	var issues []IntegrityIssue
	if len(refs) > 100 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "linkedRefs",
			Message:    fmt.Sprintf("%s %s linkedRefs exceeds maximum of 100 links", receipt, formatRecordKey(parts)),
		})
	}
	seen := make(map[string]struct{}, len(refs))
	for i, ref := range refs {
		field := fmt.Sprintf("linkedRefs[%d]", i)
		if _, _, err := parseCanonicalAssetRef(ref); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("invalid %s.%s reference %q at %s: %v", receipt, field, ref, formatRecordKey(parts), err),
			})
			continue
		}
		if _, dup := seen[ref]; dup {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s field %s has duplicate reference %q", receipt, formatRecordKey(parts), field, ref),
			})
			continue
		}
		seen[ref] = struct{}{}
	}
	return issues
}

func validateDocumentRefPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var payload struct {
		ID            string   `json:"id"`
		Kind          string   `json:"kind"`
		Title         string   `json:"title"`
		URI           string   `json:"uri"`
		SHA256        string   `json:"sha256"`
		EffectiveDate string   `json:"effectiveDate"`
		ExpiresOn     string   `json:"expiresOn"`
		VerifiedAt    string   `json:"verifiedAt"`
		TaxYear       int      `json:"taxYear"`
		POAType       string   `json:"poaType"`
		LinkedRefs    []string `json:"linkedRefs"`
	}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	var issues []IntegrityIssue
	if payload.ID != parts[0] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), payload.ID, parts[0]),
		})
	}
	switch payload.Kind {
	case "trust", "will", "poa", "deed", "policy_dec", "1040", "w2", "paystub", "statement", "capital_improvement":
	default:
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "kind",
			Message:    fmt.Sprintf("%s %s has invalid document kind %q", receipt, formatRecordKey(parts), payload.Kind),
		})
	}
	if strings.TrimSpace(payload.Title) == "" {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "title",
			Message:    fmt.Sprintf("%s %s has empty title", receipt, formatRecordKey(parts)),
		})
	}
	if !isStoredLocalFileURI(payload.URI) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "uri",
			Message:    fmt.Sprintf("%s %s has invalid local document uri", receipt, formatRecordKey(parts)),
		})
	}
	if !isLowerHex64(payload.SHA256) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "sha256",
			Message:    fmt.Sprintf("%s %s has invalid sha256 digest", receipt, formatRecordKey(parts)),
		})
	}
	effErr := ValidateEffectiveAt(payload.EffectiveDate)
	if effErr != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "effectiveDate",
			Message:    fmt.Sprintf("%s %s has invalid effectiveDate: %v", receipt, formatRecordKey(parts), effErr),
		})
	}
	if payload.ExpiresOn != "" {
		if err := ValidateEffectiveAt(payload.ExpiresOn); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "expiresOn",
				Message:    fmt.Sprintf("%s %s has invalid expiresOn: %v", receipt, formatRecordKey(parts), err),
			})
		} else if effErr == nil && payload.ExpiresOn < payload.EffectiveDate {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "expiresOn",
				Message:    fmt.Sprintf("%s %s expiresOn %q precedes effectiveDate %q", receipt, formatRecordKey(parts), payload.ExpiresOn, payload.EffectiveDate),
			})
		}
	}
	if payload.VerifiedAt != "" {
		if !strings.HasSuffix(payload.VerifiedAt, "Z") {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "verifiedAt",
				Message:    fmt.Sprintf("%s %s verifiedAt %q must be a UTC RFC3339 instant ending in 'Z'", receipt, formatRecordKey(parts), payload.VerifiedAt),
			})
		} else if _, err := ValidateRecordedAt(payload.VerifiedAt); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "verifiedAt",
				Message:    fmt.Sprintf("%s %s has invalid verifiedAt: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}
	if payload.Kind == "1040" {
		if payload.TaxYear < 1000 || payload.TaxYear > 9999 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "taxYear",
				Message:    fmt.Sprintf("%s %s 1040 document requires 4-digit taxYear", receipt, formatRecordKey(parts)),
			})
		}
	} else if payload.TaxYear != 0 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "taxYear",
			Message:    fmt.Sprintf("%s %s taxYear is only allowed for 1040 documents", receipt, formatRecordKey(parts)),
		})
	}
	if payload.Kind == "poa" {
		if payload.POAType != "financial" && payload.POAType != "medical" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "poaType",
				Message:    fmt.Sprintf("%s %s poa document requires financial or medical poaType", receipt, formatRecordKey(parts)),
			})
		}
	} else if payload.POAType != "" {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "poaType",
			Message:    fmt.Sprintf("%s %s poaType is only allowed for poa documents", receipt, formatRecordKey(parts)),
		})
	}
	issues = append(issues, validateC2LinkedRefs(receipt, parts, payload.LinkedRefs)...)
	return issues
}

func validateAdvisorContactPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var payload struct {
		ID         string   `json:"id"`
		Role       string   `json:"role"`
		Name       string   `json:"name"`
		LinkedRefs []string `json:"linkedRefs"`
	}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	var issues []IntegrityIssue
	if payload.ID != parts[0] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), payload.ID, parts[0]),
		})
	}
	switch payload.Role {
	case "cpa", "estate_attorney", "insurance", "advisor", "hr":
	default:
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "role",
			Message:    fmt.Sprintf("%s %s has invalid advisor role %q", receipt, formatRecordKey(parts), payload.Role),
		})
	}
	if strings.TrimSpace(payload.Name) == "" {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "name",
			Message:    fmt.Sprintf("%s %s has empty name", receipt, formatRecordKey(parts)),
		})
	}
	issues = append(issues, validateC2LinkedRefs(receipt, parts, payload.LinkedRefs)...)
	return issues
}

func isOtherAssetSlug(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	b0 := id[0]
	if !((b0 >= 'a' && b0 <= 'z') || (b0 >= '0' && b0 <= '9')) {
		return false
	}
	for i := 1; i < len(id); i++ {
		b := id[i]
		if !((b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '.' || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

func parseStoredNonNegativeUSD(raw json.RawMessage, maxAmountCents int64) (int64, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return 0, errors.New("USD amount must be a JSON object")
	}
	if len(fields) != 2 {
		return 0, errors.New("USD amount must contain exactly currency and amount")
	}
	var currency, amount string
	if err := json.Unmarshal(fields["currency"], &currency); err != nil || currency != "USD" {
		return 0, errors.New("expected currency USD")
	}
	if err := json.Unmarshal(fields["amount"], &amount); err != nil || amount == "" {
		return 0, errors.New("USD amount must be a decimal string")
	}
	if strings.HasPrefix(amount, "-") {
		return 0, errors.New("USD amount must be non-negative")
	}
	whole, frac, hasDot := strings.Cut(amount, ".")
	if whole == "" || (len(whole) > 1 && whole[0] == '0') {
		return 0, errors.New("USD amount must be a canonical non-negative decimal")
	}
	for i := 0; i < len(whole); i++ {
		if whole[i] < '0' || whole[i] > '9' {
			return 0, errors.New("USD amount must contain only digits")
		}
	}
	if hasDot {
		if len(frac) < 1 || len(frac) > 2 {
			return 0, errors.New("USD amount must have at most two fractional digits")
		}
		for i := 0; i < len(frac); i++ {
			if frac[i] < '0' || frac[i] > '9' {
				return 0, errors.New("USD amount fractional part must contain only digits")
			}
		}
	}
	cents, err := strconv.ParseInt(whole+(frac + "00")[:2], 10, 64)
	if err != nil || cents < 0 || cents > maxAmountCents {
		if maxAmountCents == 100_000_000_000 {
			return 0, errors.New("USD amount must be between $0.00 and $1,000,000,000.00")
		}
		return 0, errors.New("USD amount out of non-negative 64-bit cent bounds")
	}
	return cents, nil
}

func parseStoredOtherAssetUSD(raw json.RawMessage) (int64, error) {
	return parseStoredNonNegativeUSD(raw, 100_000_000_000)
}

func validateOtherAssetPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	var payload struct {
		ID             string           `json:"id"`
		Kind           string           `json:"kind"`
		Name           string           `json:"name"`
		ValuationUSD   *json.RawMessage `json:"valuationUsd"`
		ValuedAsOf     *string          `json:"valuedAsOf"`
		CostBasisUSD   *json.RawMessage `json:"costBasisUsd"`
		CustodyNote    string           `json:"custodyNote"`
		DocumentRefIDs []string         `json:"documentRefIds"`
	}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	var issues []IntegrityIssue
	rawKeys := make([]string, 0, len(rawFields))
	for key := range rawFields {
		rawKeys = append(rawKeys, key)
	}
	sort.Strings(rawKeys)
	for _, key := range rawKeys {
		val := rawFields[key]
		switch key {
		case "id", "kind", "name", "valuationUsd", "valuedAsOf", "costBasisUsd", "custodyNote", "documentRefIds":
			if bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      key,
					Message:    fmt.Sprintf("%s %s field %q must not be null", receipt, formatRecordKey(parts), key),
				})
			}
		default:
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      key,
				Message:    fmt.Sprintf("%s %s has unknown field %q", receipt, formatRecordKey(parts), key),
			})
		}
	}
	if payload.ID != parts[0] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), payload.ID, parts[0]),
		})
	} else if !isOtherAssetSlug(payload.ID) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s has invalid other asset id %q", receipt, formatRecordKey(parts), payload.ID),
		})
	}
	switch payload.Kind {
	case "private_business", "vehicle", "boat", "collectible", "crypto_custody", "note":
	default:
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "kind",
			Message:    fmt.Sprintf("%s %s has invalid other asset kind %q", receipt, formatRecordKey(parts), payload.Kind),
		})
	}
	trimmedName := strings.TrimSpace(payload.Name)
	if !utf8.ValidString(payload.Name) || strings.IndexFunc(payload.Name, unicode.IsControl) >= 0 || trimmedName == "" || len(trimmedName) > 160 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "name",
			Message:    fmt.Sprintf("%s %s has invalid name", receipt, formatRecordKey(parts)),
		})
	}

	hasValuation := payload.ValuationUSD != nil
	hasValuedAsOf := payload.ValuedAsOf != nil
	if hasValuation && !hasValuedAsOf {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "valuedAsOf",
			Message:    fmt.Sprintf("%s %s requires valuedAsOf when valuationUsd is supplied", receipt, formatRecordKey(parts)),
		})
	} else if !hasValuation && hasValuedAsOf {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "valuationUsd",
			Message:    fmt.Sprintf("%s %s requires valuationUsd when valuedAsOf is supplied", receipt, formatRecordKey(parts)),
		})
	}
	if hasValuation {
		if _, err := parseStoredOtherAssetUSD(*payload.ValuationUSD); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "valuationUsd",
				Message:    fmt.Sprintf("%s %s has invalid valuationUsd: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}
	if hasValuedAsOf {
		valuedAsOf := *payload.ValuedAsOf
		if err := ValidateEffectiveAt(valuedAsOf); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "valuedAsOf",
				Message:    fmt.Sprintf("%s %s has invalid valuedAsOf: %v", receipt, formatRecordKey(parts), err),
			})
		} else if year, err := strconv.Atoi(valuedAsOf[:4]); err != nil || year < 1900 || year > 2199 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "valuedAsOf",
				Message:    fmt.Sprintf("%s %s valuedAsOf year out of range [1900, 2199]", receipt, formatRecordKey(parts)),
			})
		}
	}
	if payload.CostBasisUSD != nil {
		if _, err := parseStoredOtherAssetUSD(*payload.CostBasisUSD); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "costBasisUsd",
				Message:    fmt.Sprintf("%s %s has invalid costBasisUsd: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}
	if payload.CustodyNote != "" {
		badNote := !utf8.ValidString(payload.CustodyNote) || len(payload.CustodyNote) > 2048
		if !badNote {
			for _, r := range payload.CustodyNote {
				if unicode.IsControl(r) && r != '\n' && r != '\t' {
					badNote = true
					break
				}
			}
		}
		if badNote {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "custodyNote",
				Message:    fmt.Sprintf("%s %s has invalid custodyNote", receipt, formatRecordKey(parts)),
			})
		}
	}
	if len(payload.DocumentRefIDs) > 100 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "documentRefIds",
			Message:    fmt.Sprintf("%s %s documentRefIds exceeds maximum of 100 entries", receipt, formatRecordKey(parts)),
		})
	}
	seenDocs := make(map[string]struct{}, len(payload.DocumentRefIDs))
	for i, docID := range payload.DocumentRefIDs {
		field := fmt.Sprintf("documentRefIds[%d]", i)
		if docID == "" || !utf8.ValidString(docID) || strings.TrimSpace(docID) != docID ||
			strings.IndexFunc(docID, unicode.IsControl) >= 0 || utf8.RuneCountInString(docID) > 128 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s has invalid %s", receipt, formatRecordKey(parts), field),
			})
			continue
		}
		if _, dup := seenDocs[docID]; dup {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s has duplicate %s %q", receipt, formatRecordKey(parts), field, docID),
			})
			continue
		}
		seenDocs[docID] = struct{}{}
	}
	return issues
}
func isStoredInventoryLabel(value string) bool {
	return value != "" && strings.TrimSpace(value) == value && utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0
}

func validateStoredCivilDate(receipt string, parts []string, field, date string) *IntegrityIssue {
	if err := ValidateEffectiveAt(date); err != nil {
		return &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s has invalid %s: %v", receipt, formatRecordKey(parts), field, err),
		}
	}
	year, err := strconv.Atoi(date[:4])
	if err != nil || year < 1900 || year > 2199 {
		return &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s %s year out of range [1900, 2199]", receipt, formatRecordKey(parts), field),
		}
	}
	return nil
}

func validateInsurancePolicyBeneficiaryTier(receipt string, parts []string, field string, rawTier json.RawMessage, required bool) []IntegrityIssue {
	var rawShares []json.RawMessage
	if err := json.Unmarshal(rawTier, &rawShares); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must be an array", receipt, formatRecordKey(parts), field),
		}}
	}
	if len(rawShares) == 0 {
		if required {
			return []IntegrityIssue{{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s field %s must include at least one beneficiary", receipt, formatRecordKey(parts), field),
			}}
		}
		return nil
	}
	var issues []IntegrityIssue
	seen := make(map[string]struct{}, len(rawShares))
	var total int64
	allBpsValid := true
	for i, rawShare := range rawShares {
		prefix := fmt.Sprintf("%s[%d]", field, i)
		var shareFields map[string]json.RawMessage
		if err := json.Unmarshal(rawShare, &shareFields); err != nil || shareFields == nil {
			allBpsValid = false
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix,
				Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), prefix),
			})
			continue
		}
		shareKeys := make([]string, 0, len(shareFields))
		for k := range shareFields {
			shareKeys = append(shareKeys, k)
		}
		sort.Strings(shareKeys)
		for _, k := range shareKeys {
			switch k {
			case "entityId", "bps":
				if bytes.Equal(bytes.TrimSpace(shareFields[k]), []byte("null")) {
					if k == "bps" {
						allBpsValid = false
					}
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + "." + k,
						Message:    fmt.Sprintf("%s %s field %s.%s must not be null", receipt, formatRecordKey(parts), prefix, k),
					})
				}
			default:
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + "." + k,
					Message:    fmt.Sprintf("%s %s field %s has unknown field %q", receipt, formatRecordKey(parts), prefix, k),
				})
			}
		}
		rawEntity, hasEntity := shareFields["entityId"]
		if !hasEntity {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".entityId",
				Message:    fmt.Sprintf("%s %s missing required field %s.entityId", receipt, formatRecordKey(parts), prefix),
			})
		} else if !bytes.Equal(bytes.TrimSpace(rawEntity), []byte("null")) {
			var entityID string
			if err := json.Unmarshal(rawEntity, &entityID); err != nil || !isStoredInventoryLabel(entityID) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + ".entityId",
					Message:    fmt.Sprintf("%s %s has invalid %s.entityId", receipt, formatRecordKey(parts), prefix),
				})
			} else if _, dup := seen[entityID]; dup {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + ".entityId",
					Message:    fmt.Sprintf("%s %s has duplicate %s.entityId %q", receipt, formatRecordKey(parts), prefix, entityID),
				})
			} else {
				seen[entityID] = struct{}{}
			}
		}
		rawBps, hasBps := shareFields["bps"]
		if !hasBps {
			allBpsValid = false
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".bps",
				Message:    fmt.Sprintf("%s %s missing required field %s.bps", receipt, formatRecordKey(parts), prefix),
			})
		} else if !bytes.Equal(bytes.TrimSpace(rawBps), []byte("null")) {
			bps, err := parseExactPositiveInt64(rawBps)
			if err != nil || bps < 1 || bps > 10000 {
				allBpsValid = false
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + ".bps",
					Message:    fmt.Sprintf("%s %s field %s.bps must be an integer in [1, 10000]", receipt, formatRecordKey(parts), prefix),
				})
			} else {
				total += bps
			}
		}
	}
	if allBpsValid && total != 10000 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s basis-point shares must sum to exactly 10000, got %d", receipt, formatRecordKey(parts), field, total),
		})
	}
	return issues
}

func validateInsurancePolicyBeneficiaries(receipt string, parts []string, rawBeneficiaries json.RawMessage) []IntegrityIssue {
	var benefFields map[string]json.RawMessage
	if err := json.Unmarshal(rawBeneficiaries, &benefFields); err != nil || benefFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "beneficiaries",
			Message:    fmt.Sprintf("%s %s field beneficiaries must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	var issues []IntegrityIssue
	keys := make([]string, 0, len(benefFields))
	for k := range benefFields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch k {
		case "primary", "contingent":
			if bytes.Equal(bytes.TrimSpace(benefFields[k]), []byte("null")) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "beneficiaries." + k,
					Message:    fmt.Sprintf("%s %s field beneficiaries.%s must not be null", receipt, formatRecordKey(parts), k),
				})
			}
		default:
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "beneficiaries." + k,
				Message:    fmt.Sprintf("%s %s field beneficiaries has unknown field %q", receipt, formatRecordKey(parts), k),
			})
		}
	}
	rawPrimary, hasPrimary := benefFields["primary"]
	if !hasPrimary {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "beneficiaries.primary",
			Message:    fmt.Sprintf("%s %s beneficiaries must include at least one primary beneficiary", receipt, formatRecordKey(parts)),
		})
	} else if !bytes.Equal(bytes.TrimSpace(rawPrimary), []byte("null")) {
		issues = append(issues, validateInsurancePolicyBeneficiaryTier(receipt, parts, "beneficiaries.primary", rawPrimary, true)...)
	}
	if rawContingent, hasContingent := benefFields["contingent"]; hasContingent && !bytes.Equal(bytes.TrimSpace(rawContingent), []byte("null")) {
		issues = append(issues, validateInsurancePolicyBeneficiaryTier(receipt, parts, "beneficiaries.contingent", rawContingent, false)...)
	}
	return issues
}

func validateInsurancePolicyPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	var payload struct {
		ID                string           `json:"id"`
		Kind              string           `json:"kind"`
		Carrier           string           `json:"carrier"`
		PolicyNumber      string           `json:"policyNumber"`
		EmployerSponsored *bool            `json:"employerSponsored"`
		InsuredEntityID   string           `json:"insuredEntityId"`
		OwnerEntityID     string           `json:"ownerEntityId"`
		LinkedAssetRef    *string          `json:"linkedAssetRef"`
		LinkedExpenseID   *string          `json:"linkedExpenseId"`
		CoverageAmount    *json.RawMessage `json:"coverageAmount"`
		Deductible        *json.RawMessage `json:"deductible"`
		AnnualPremium     *json.RawMessage `json:"annualPremium"`
		RenewalDate       string           `json:"renewalDate"`
		TermEndDate       *string          `json:"termEndDate"`
		Beneficiaries     *json.RawMessage `json:"beneficiaries"`
		DocumentRefIDs    []string         `json:"documentRefIds"`
	}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	var issues []IntegrityIssue
	nullField := map[string]bool{}
	rawKeys := make([]string, 0, len(rawFields))
	for key := range rawFields {
		rawKeys = append(rawKeys, key)
	}
	sort.Strings(rawKeys)
	for _, key := range rawKeys {
		val := rawFields[key]
		switch key {
		case "id", "kind", "carrier", "policyNumber", "employerSponsored",
			"insuredEntityId", "ownerEntityId", "linkedAssetRef", "linkedExpenseId",
			"coverageAmount", "deductible", "annualPremium", "renewalDate",
			"termEndDate", "beneficiaries", "documentRefIds":
			if bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
				nullField[key] = true
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      key,
					Message:    fmt.Sprintf("%s %s field %q must not be null", receipt, formatRecordKey(parts), key),
				})
			}
		default:
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      key,
				Message:    fmt.Sprintf("%s %s has unknown field %q", receipt, formatRecordKey(parts), key),
			})
		}
	}

	if payload.ID != parts[0] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), payload.ID, parts[0]),
		})
	} else if !isOtherAssetSlug(payload.ID) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s has invalid insurance policy id %q", receipt, formatRecordKey(parts), payload.ID),
		})
	}

	switch payload.Kind {
	case "term_life", "perm_life", "disability", "umbrella", "home", "auto", "ltc":
	default:
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "kind",
			Message:    fmt.Sprintf("%s %s has invalid insurance policy kind %q", receipt, formatRecordKey(parts), payload.Kind),
		})
	}

	trimmedCarrier := strings.TrimSpace(payload.Carrier)
	if !utf8.ValidString(payload.Carrier) || strings.IndexFunc(payload.Carrier, unicode.IsControl) >= 0 || trimmedCarrier == "" || len(trimmedCarrier) > 120 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "carrier",
			Message:    fmt.Sprintf("%s %s has invalid carrier", receipt, formatRecordKey(parts)),
		})
	}

	trimmedPolicyNumber := strings.TrimSpace(payload.PolicyNumber)
	if !utf8.ValidString(payload.PolicyNumber) || strings.IndexFunc(payload.PolicyNumber, unicode.IsControl) >= 0 || trimmedPolicyNumber == "" || len(trimmedPolicyNumber) > 80 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "policyNumber",
			Message:    fmt.Sprintf("%s %s has invalid policyNumber", receipt, formatRecordKey(parts)),
		})
	}

	if payload.EmployerSponsored == nil && !nullField["employerSponsored"] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "employerSponsored",
			Message:    fmt.Sprintf("%s %s missing required boolean field employerSponsored", receipt, formatRecordKey(parts)),
		})
	}

	if !isStoredInventoryLabel(payload.InsuredEntityID) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "insuredEntityId",
			Message:    fmt.Sprintf("%s %s has invalid insuredEntityId", receipt, formatRecordKey(parts)),
		})
	}
	if !isStoredInventoryLabel(payload.OwnerEntityID) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "ownerEntityId",
			Message:    fmt.Sprintf("%s %s has invalid ownerEntityId", receipt, formatRecordKey(parts)),
		})
	}

	if payload.LinkedAssetRef != nil {
		kind, _, err := parseCanonicalAssetRef(*payload.LinkedAssetRef)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "linkedAssetRef",
				Message:    fmt.Sprintf("%s %s has invalid linkedAssetRef: %v", receipt, formatRecordKey(parts), err),
			})
		} else {
			switch kind {
			case "property", "other", "account", "grant":
			default:
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "linkedAssetRef",
					Message:    fmt.Sprintf("%s %s linkedAssetRef prefix %q must be property, other, account, or grant", receipt, formatRecordKey(parts), kind),
				})
			}
		}
	}

	if payload.LinkedExpenseID != nil && !isStoredInventoryLabel(*payload.LinkedExpenseID) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "linkedExpenseId",
			Message:    fmt.Sprintf("%s %s has invalid linkedExpenseId", receipt, formatRecordKey(parts)),
		})
	}

	if payload.CoverageAmount == nil {
		if !nullField["coverageAmount"] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "coverageAmount",
				Message:    fmt.Sprintf("%s %s missing required field coverageAmount", receipt, formatRecordKey(parts)),
			})
		}
	} else if cents, err := parseStoredNonNegativeUSD(*payload.CoverageAmount, 100_000_000_000); err != nil || cents <= 0 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "coverageAmount",
			Message:    fmt.Sprintf("%s %s has invalid coverageAmount: must be strictly greater than $0.00 and at most $1,000,000,000.00", receipt, formatRecordKey(parts)),
		})
	}

	if payload.Deductible == nil {
		if !nullField["deductible"] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "deductible",
				Message:    fmt.Sprintf("%s %s missing required field deductible", receipt, formatRecordKey(parts)),
			})
		}
	} else if _, err := parseStoredNonNegativeUSD(*payload.Deductible, math.MaxInt64); err != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "deductible",
			Message:    fmt.Sprintf("%s %s has invalid deductible: %v", receipt, formatRecordKey(parts), err),
		})
	}

	if payload.AnnualPremium == nil {
		if !nullField["annualPremium"] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "annualPremium",
				Message:    fmt.Sprintf("%s %s missing required field annualPremium", receipt, formatRecordKey(parts)),
			})
		}
	} else if _, err := parseStoredNonNegativeUSD(*payload.AnnualPremium, math.MaxInt64); err != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "annualPremium",
			Message:    fmt.Sprintf("%s %s has invalid annualPremium: %v", receipt, formatRecordKey(parts), err),
		})
	}

	if issue := validateStoredCivilDate(receipt, parts, "renewalDate", payload.RenewalDate); issue != nil {
		issues = append(issues, *issue)
	}

	switch payload.Kind {
	case "term_life":
		if payload.TermEndDate == nil {
			if !nullField["termEndDate"] {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "termEndDate",
					Message:    fmt.Sprintf("%s %s requires termEndDate for term_life policies", receipt, formatRecordKey(parts)),
				})
			}
		} else if issue := validateStoredCivilDate(receipt, parts, "termEndDate", *payload.TermEndDate); issue != nil {
			issues = append(issues, *issue)
		}
	case "perm_life":
		if payload.TermEndDate != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "termEndDate",
				Message:    fmt.Sprintf("%s %s must omit termEndDate for perm_life policies", receipt, formatRecordKey(parts)),
			})
		}
	default:
		if payload.TermEndDate != nil {
			if issue := validateStoredCivilDate(receipt, parts, "termEndDate", *payload.TermEndDate); issue != nil {
				issues = append(issues, *issue)
			}
		}
	}

	if payload.Beneficiaries != nil && !nullField["beneficiaries"] {
		issues = append(issues, validateInsurancePolicyBeneficiaries(receipt, parts, *payload.Beneficiaries)...)
	}

	if len(payload.DocumentRefIDs) > 100 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "documentRefIds",
			Message:    fmt.Sprintf("%s %s documentRefIds exceeds maximum of 100 entries", receipt, formatRecordKey(parts)),
		})
	}
	seenDocs := make(map[string]struct{}, len(payload.DocumentRefIDs))
	for i, docID := range payload.DocumentRefIDs {
		field := fmt.Sprintf("documentRefIds[%d]", i)
		if docID == "" || !utf8.ValidString(docID) || strings.TrimSpace(docID) != docID ||
			strings.IndexFunc(docID, unicode.IsControl) >= 0 || utf8.RuneCountInString(docID) > 128 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s has invalid %s", receipt, formatRecordKey(parts), field),
			})
			continue
		}
		if _, dup := seenDocs[docID]; dup {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s has duplicate %s %q", receipt, formatRecordKey(parts), field, docID),
			})
			continue
		}
		seenDocs[docID] = struct{}{}
	}
	return issues
}

func parseExactNonNegativeInt64(raw json.RawMessage) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, errors.New("value must be a non-negative integer")
	}
	if len(trimmed) == 1 && trimmed[0] == '0' {
		return 0, nil
	}
	if trimmed[0] < '1' || trimmed[0] > '9' {
		return 0, errors.New("value must be a non-negative integer")
	}
	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, errors.New("value must be a non-negative integer")
		}
	}
	n, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("value must be a non-negative int64")
	}
	return n, nil
}

func isStoredMandateAssetClass(assetClass string) bool {
	switch assetClass {
	case "us_equity", "intl_equity", "bonds", "reit", "cash", "other":
		return true
	default:
		return false
	}
}

func isStoredMandateTaxPriorityToken(token string) bool {
	switch token {
	case "emergency_cash", "high_interest_debt", "401k_match", "hsa", "roth_ira", "401k_max", "529", "taxable_brokerage":
		return true
	default:
		return false
	}
}

func validateHouseholdMandatePayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}

	const maxMandateUSDCents int64 = 100_000_000_000
	var issues []IntegrityIssue
	nullField := map[string]bool{}

	rawKeys := make([]string, 0, len(rawFields))
	for key := range rawFields {
		rawKeys = append(rawKeys, key)
	}
	sort.Strings(rawKeys)
	for _, key := range rawKeys {
		val := rawFields[key]
		switch key {
		case "cashReserveFloor", "cashReserveTarget", "monthlyInvestTarget",
			"allocationTargets", "maxSingleStockBps", "minUmbrellaCoverageRatioBps",
			"taxPriorityOrder", "alertMaterialityUsd", "familyPriorities":
			if bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
				nullField[key] = true
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      key,
					Message:    fmt.Sprintf("%s %s field %q must not be null", receipt, formatRecordKey(parts), key),
				})
			}
		default:
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      key,
				Message:    fmt.Sprintf("%s %s has unknown field %q", receipt, formatRecordKey(parts), key),
			})
		}
	}

	var floorCents, targetCents int64
	floorOK, targetOK := false, false
	if rawFloor, hasFloor := rawFields["cashReserveFloor"]; !hasFloor {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "cashReserveFloor",
			Message:    fmt.Sprintf("%s %s missing required field cashReserveFloor", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["cashReserveFloor"] {
		c, err := parseStoredNonNegativeUSD(rawFloor, maxMandateUSDCents)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "cashReserveFloor",
				Message:    fmt.Sprintf("%s %s has invalid cashReserveFloor: %v", receipt, formatRecordKey(parts), err),
			})
		} else {
			floorCents = c
			floorOK = true
		}
	}

	if rawTarget, hasTarget := rawFields["cashReserveTarget"]; !hasTarget {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "cashReserveTarget",
			Message:    fmt.Sprintf("%s %s missing required field cashReserveTarget", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["cashReserveTarget"] {
		c, err := parseStoredNonNegativeUSD(rawTarget, maxMandateUSDCents)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "cashReserveTarget",
				Message:    fmt.Sprintf("%s %s has invalid cashReserveTarget: %v", receipt, formatRecordKey(parts), err),
			})
		} else {
			targetCents = c
			targetOK = true
		}
	}

	if floorOK && targetOK && targetCents < floorCents {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "cashReserveTarget",
			Message:    fmt.Sprintf("%s %s cashReserveTarget must be greater than or equal to cashReserveFloor", receipt, formatRecordKey(parts)),
		})
	}

	if rawMonthly, hasMonthly := rawFields["monthlyInvestTarget"]; !hasMonthly {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "monthlyInvestTarget",
			Message:    fmt.Sprintf("%s %s missing required field monthlyInvestTarget", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["monthlyInvestTarget"] {
		if _, err := parseStoredNonNegativeUSD(rawMonthly, maxMandateUSDCents); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "monthlyInvestTarget",
				Message:    fmt.Sprintf("%s %s has invalid monthlyInvestTarget: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}

	if rawTargets, hasTargets := rawFields["allocationTargets"]; !hasTargets {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "allocationTargets",
			Message:    fmt.Sprintf("%s %s missing required field allocationTargets", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["allocationTargets"] {
		var rawItems []json.RawMessage
		if err := json.Unmarshal(rawTargets, &rawItems); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "allocationTargets",
				Message:    fmt.Sprintf("%s %s field allocationTargets must be an array", receipt, formatRecordKey(parts)),
			})
		} else if len(rawItems) < 1 || len(rawItems) > 6 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "allocationTargets",
				Message:    fmt.Sprintf("%s %s field allocationTargets must contain between 1 and 6 asset classes", receipt, formatRecordKey(parts)),
			})
		} else {
			seenClasses := make(map[string]struct{}, len(rawItems))
			var totalBps int64
			allTargetBpsValid := true
			for i, rawItem := range rawItems {
				prefix := fmt.Sprintf("allocationTargets[%d]", i)
				var itemFields map[string]json.RawMessage
				if err := json.Unmarshal(rawItem, &itemFields); err != nil || itemFields == nil {
					allTargetBpsValid = false
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix,
						Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), prefix),
					})
					continue
				}
				itemKeys := make([]string, 0, len(itemFields))
				for k := range itemFields {
					itemKeys = append(itemKeys, k)
				}
				sort.Strings(itemKeys)
				itemNull := map[string]bool{}
				for _, k := range itemKeys {
					switch k {
					case "assetClass", "targetBps", "bandBps":
						if bytes.Equal(bytes.TrimSpace(itemFields[k]), []byte("null")) {
							itemNull[k] = true
							if k == "targetBps" {
								allTargetBpsValid = false
							}
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      prefix + "." + k,
								Message:    fmt.Sprintf("%s %s field %s.%s must not be null", receipt, formatRecordKey(parts), prefix, k),
							})
						}
					default:
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + "." + k,
							Message:    fmt.Sprintf("%s %s field %s has unknown field %q", receipt, formatRecordKey(parts), prefix, k),
						})
					}
				}
				rawClass, hasClass := itemFields["assetClass"]
				if !hasClass {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".assetClass",
						Message:    fmt.Sprintf("%s %s missing required field %s.assetClass", receipt, formatRecordKey(parts), prefix),
					})
				} else if !itemNull["assetClass"] {
					var assetClass string
					if err := json.Unmarshal(rawClass, &assetClass); err != nil || !isStoredMandateAssetClass(assetClass) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".assetClass",
							Message:    fmt.Sprintf("%s %s has invalid %s.assetClass", receipt, formatRecordKey(parts), prefix),
						})
					} else if _, dup := seenClasses[assetClass]; dup {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".assetClass",
							Message:    fmt.Sprintf("%s %s has duplicate %s.assetClass %q", receipt, formatRecordKey(parts), prefix, assetClass),
						})
					} else {
						seenClasses[assetClass] = struct{}{}
					}
				}
				rawTargetBps, hasTargetBps := itemFields["targetBps"]
				if !hasTargetBps {
					allTargetBpsValid = false
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".targetBps",
						Message:    fmt.Sprintf("%s %s missing required field %s.targetBps", receipt, formatRecordKey(parts), prefix),
					})
				} else if !itemNull["targetBps"] {
					bps, err := parseExactNonNegativeInt64(rawTargetBps)
					if err != nil || bps > 10000 {
						allTargetBpsValid = false
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".targetBps",
							Message:    fmt.Sprintf("%s %s field %s.targetBps must be an integer in [0, 10000]", receipt, formatRecordKey(parts), prefix),
						})
					} else {
						totalBps += bps
					}
				}
				rawBandBps, hasBandBps := itemFields["bandBps"]
				if !hasBandBps {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".bandBps",
						Message:    fmt.Sprintf("%s %s missing required field %s.bandBps", receipt, formatRecordKey(parts), prefix),
					})
				} else if !itemNull["bandBps"] {
					bps, err := parseExactNonNegativeInt64(rawBandBps)
					if err != nil || bps > 10000 {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".bandBps",
							Message:    fmt.Sprintf("%s %s field %s.bandBps must be an integer in [0, 10000]", receipt, formatRecordKey(parts), prefix),
						})
					}
				}
			}
			if allTargetBpsValid && totalBps != 10000 {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "allocationTargets",
					Message:    fmt.Sprintf("%s %s field allocationTargets targetBps must sum to exactly 10000, got %d", receipt, formatRecordKey(parts), totalBps),
				})
			}
		}
	}

	if rawMaxStock, hasMaxStock := rawFields["maxSingleStockBps"]; !hasMaxStock {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "maxSingleStockBps",
			Message:    fmt.Sprintf("%s %s missing required field maxSingleStockBps", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["maxSingleStockBps"] {
		bps, err := parseExactPositiveInt64(rawMaxStock)
		if err != nil || bps < 1 || bps > 10000 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "maxSingleStockBps",
				Message:    fmt.Sprintf("%s %s field maxSingleStockBps must be an integer in [1, 10000]", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawUmbrella, hasUmbrella := rawFields["minUmbrellaCoverageRatioBps"]; !hasUmbrella {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "minUmbrellaCoverageRatioBps",
			Message:    fmt.Sprintf("%s %s missing required field minUmbrellaCoverageRatioBps", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["minUmbrellaCoverageRatioBps"] {
		bps, err := parseExactNonNegativeInt64(rawUmbrella)
		if err != nil || bps > 100000 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "minUmbrellaCoverageRatioBps",
				Message:    fmt.Sprintf("%s %s field minUmbrellaCoverageRatioBps must be an integer in [0, 100000]", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawTaxOrder, hasTaxOrder := rawFields["taxPriorityOrder"]; !hasTaxOrder {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "taxPriorityOrder",
			Message:    fmt.Sprintf("%s %s missing required field taxPriorityOrder", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["taxPriorityOrder"] {
		var rawTokens []json.RawMessage
		if err := json.Unmarshal(rawTaxOrder, &rawTokens); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "taxPriorityOrder",
				Message:    fmt.Sprintf("%s %s field taxPriorityOrder must be an array", receipt, formatRecordKey(parts)),
			})
		} else if len(rawTokens) < 1 || len(rawTokens) > 8 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "taxPriorityOrder",
				Message:    fmt.Sprintf("%s %s field taxPriorityOrder must contain between 1 and 8 canonical tokens", receipt, formatRecordKey(parts)),
			})
		} else {
			seenTokens := make(map[string]struct{}, len(rawTokens))
			for i, rawTok := range rawTokens {
				field := fmt.Sprintf("taxPriorityOrder[%d]", i)
				if bytes.Equal(bytes.TrimSpace(rawTok), []byte("null")) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s field %s must not be null", receipt, formatRecordKey(parts), field),
					})
					continue
				}
				var tok string
				if err := json.Unmarshal(rawTok, &tok); err != nil || !isStoredMandateTaxPriorityToken(tok) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s has invalid %s token", receipt, formatRecordKey(parts), field),
					})
					continue
				}
				if _, dup := seenTokens[tok]; dup {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s has duplicate %s token %q", receipt, formatRecordKey(parts), field, tok),
					})
					continue
				}
				seenTokens[tok] = struct{}{}
			}
		}
	}

	if rawMat, hasMat := rawFields["alertMaterialityUsd"]; !hasMat {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "alertMaterialityUsd",
			Message:    fmt.Sprintf("%s %s missing required field alertMaterialityUsd", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["alertMaterialityUsd"] {
		if _, err := parseStoredNonNegativeUSD(rawMat, maxMandateUSDCents); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "alertMaterialityUsd",
				Message:    fmt.Sprintf("%s %s has invalid alertMaterialityUsd: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}

	if rawPriorities, hasPriorities := rawFields["familyPriorities"]; !hasPriorities {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "familyPriorities",
			Message:    fmt.Sprintf("%s %s missing required field familyPriorities", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["familyPriorities"] {
		var rawItems []json.RawMessage
		if err := json.Unmarshal(rawPriorities, &rawItems); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "familyPriorities",
				Message:    fmt.Sprintf("%s %s field familyPriorities must be an array", receipt, formatRecordKey(parts)),
			})
		} else if len(rawItems) > 20 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "familyPriorities",
				Message:    fmt.Sprintf("%s %s field familyPriorities exceeds maximum of 20 entries", receipt, formatRecordKey(parts)),
			})
		} else {
			seenPriorities := make(map[string]struct{}, len(rawItems))
			for i, rawItem := range rawItems {
				field := fmt.Sprintf("familyPriorities[%d]", i)
				if bytes.Equal(bytes.TrimSpace(rawItem), []byte("null")) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s field %s must not be null", receipt, formatRecordKey(parts), field),
					})
					continue
				}
				var item string
				if err := json.Unmarshal(rawItem, &item); err != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s field %s must be a string", receipt, formatRecordKey(parts), field),
					})
					continue
				}
				trimmed := strings.TrimSpace(item)
				if !utf8.ValidString(item) || strings.IndexFunc(item, unicode.IsControl) >= 0 || len(trimmed) == 0 || len(trimmed) > 160 {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s has invalid %s", receipt, formatRecordKey(parts), field),
					})
					continue
				}
				if _, dup := seenPriorities[trimmed]; dup {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s has duplicate %s", receipt, formatRecordKey(parts), field),
					})
					continue
				}
				seenPriorities[trimmed] = struct{}{}
			}
		}
	}

	return issues
}

func formatRecordKey(parts []string) string {
	return "[" + strings.Join(parts, "/") + "]"
}

func formatIntegrityError(issues []IntegrityIssue) error {
	if len(issues) == 1 {
		return fmt.Errorf("household integrity check failed: %s", issues[0].Message)
	}
	return fmt.Errorf("household integrity check failed (%d issues; first: %s)", len(issues), issues[0].Message)
}

func VerifyStore(ctx context.Context, target string) (Verification, error) {
	report := Verification{Path: Display(target), Records: map[string]int64{}}
	var issues []IntegrityIssue
	err := InspectRecords(ctx, target, func(r Reader, v int) error {
		report.SchemaVersion = v
		records, found, err := VerifyReader(r, v)
		if err != nil {
			return err
		}
		report.Records = records
		issues = found
		return nil
	})
	if err != nil {
		return report, err
	}
	if len(issues) > 0 {
		return report, formatIntegrityError(issues)
	}
	return report, nil
}

// Copy transfers one committed snapshot into a logically empty target. A failed
// copy leaves the target's previous financial records unchanged.
func Copy(ctx context.Context, source, dest string) error {
	if dest == "" {
		return errors.New("supply a destination household")
	}
	if Target(source) == dest {
		return errors.New("source and destination are the same household")
	}
	if Scheme(source) == "" && Scheme(dest) == "" {
		a, err := Path(source)
		if err != nil {
			return err
		}
		b, err := filepath.Abs(dest)
		if err != nil {
			return err
		}
		src, _ := os.Stat(a)
		dst, _ := os.Stat(b)
		if a == b || src != nil && dst != nil && os.SameFile(src, dst) {
			return errors.New("source and destination are the same household")
		}
	}
	return InspectRecords(ctx, source, func(r Reader, version int) error {
		dst, err := OpenStore(ctx, dest)
		if err != nil {
			return err
		}
		defer dst.Close()
		return dst.Update(ctx, func(w Writer) error {
			for _, c := range collections {
				name := c.name
				if name == "start" {
					continue
				}
				rows, err := w.Scan("v1/"+name, ScanOptions{Limit: 1})
				if err != nil {
					return err
				}
				if len(rows) > 0 {
					return errors.New("destination already contains household records")
				}
			}
			for _, c := range collections {
				name := c.name
				if version < c.since {
					continue
				}
				err := walk(r, name, func(row Record) error {
					if err := ctx.Err(); err != nil {
						return err
					}
					if err := w.Put(K(name, row.Parts...), row.Value); err != nil {
						return fmt.Errorf("copy %s: %w", name, err)
					}
					return nil
				})
				if err != nil {
					return err
				}
			}
			return nil
		})
	})
}

func walk(r Reader, name string, visit func(Record) error) error {
	options := ScanOptions{Limit: 128}
	for {
		rows, err := r.Scan("v1/"+name, options)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err := visit(row); err != nil {
				return err
			}
		}
		if len(rows) < options.Limit {
			return nil
		}
		options.After = rows[len(rows)-1].Parts
	}
}
