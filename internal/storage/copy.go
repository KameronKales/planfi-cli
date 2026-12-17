package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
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
}

type revisionCollectionSpec struct {
	parentName      string
	parentReceipt   string
	entityPartCount int
}

var revisionCollections = map[string]revisionCollectionSpec{
	"quote_obs":       {parentName: "quote", parentReceipt: "quote", entityPartCount: 1},
	"scenario_rev":    {parentName: "scenario", parentReceipt: "scenario", entityPartCount: 1},
	"equitygrant_rev": {parentName: "equitygrant", parentReceipt: "equity_grant", entityPartCount: 1},
	"realestate_rev":  {parentName: "realestate", parentReceipt: "real_estate_property", entityPartCount: 1},
	"hsareceipt_rev":  {parentName: "hsareceipt", parentReceipt: "hsa_receipt", entityPartCount: 1},
	"currency_rev":    {parentName: "currency", parentReceipt: "household_currency_record", entityPartCount: 2},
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
	"assumption":      {{field: "value"}},
	"account":         {{field: "assumptions"}},
	"budget":          {{field: "payload"}},
	"history":         {{field: "old_payload", nullable: true}, {field: "new_payload", nullable: true}},
	"statement":       {{field: "statement_json"}},
	"inventory":       {{field: "account_json"}},
	"valuation":       {{field: "account_json"}},
	"investflow":      {{field: "flow_json"}},
	"currency":        {{field: "document"}},
	"equitygrant":     {{field: "grant_json"}},
	"realestate":      {{field: "property_json"}},
	"hsareceipt":      {{field: "receipt_json"}},
	"quote_obs":       {{field: "envelope_json"}},
	"scenario_rev":    {{field: "envelope_json"}},
	"equitygrant_rev": {{field: "envelope_json"}},
	"realestate_rev":  {{field: "envelope_json"}},
	"hsareceipt_rev":  {{field: "envelope_json"}},
	"currency_rev":    {{field: "envelope_json"}},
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
		"quote":       {},
		"scenario":    {},
		"equitygrant": {},
		"realestate":  {},
		"hsareceipt":  {},
		"currency":    {},
	}

	for _, c := range collections {
		if schemaVersion < c.since {
			continue
		}
		name := c.name
		receipt := c.receipt
		expectedParts := len(relations["v1/"+name].keys)
		revSpec, isRevCollection := revisionCollections[name]
		var latestByEntity map[string]latestRevisionState
		if isRevCollection {
			latestByEntity = map[string]latestRevisionState{}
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
				revNum, status, hasState, revIssues := validateRevisionRow(receipt, parts, fields, expectedParts, embeddedBad)
				issues = append(issues, revIssues...)
				if hasState {
					eParts := parts[:revSpec.entityPartCount]
					eKey := entityKeyID(eParts)
					prev, seen := latestByEntity[eKey]
					if !seen || revNum > prev.rev {
						latestByEntity[eKey] = latestRevisionState{
							rev:         revNum,
							parts:       parts,
							entityParts: eParts,
							status:      status,
						}
					}
				}
				return nil
			}

			switch name {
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

func validateRevisionRow(
	receipt string,
	parts []string,
	fields map[string]json.RawMessage,
	expectedParts int,
	embeddedBad bool,
) (int64, EnvelopeStatus, bool, []IntegrityIssue) {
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
		return 0, "", false, issues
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
		return 0, "", false, issues
	}

	var envStr string
	if err := json.Unmarshal(bytes.TrimSpace(fields["envelope_json"]), &envStr); err != nil {
		return 0, "", false, issues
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
		return 0, "", false, issues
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
		return 0, "", false, issues
	}
	if !hasSchemaVersion || hdr.SchemaVersion < 1 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: schemaVersion must be >= 1", receipt, formatRecordKey(parts)),
		})
		return 0, "", false, issues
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
		return 0, "", false, issues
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
			return 0, "", false, issues
		}
	} else if hasPayload && len(trimmedPayload) > 0 && (!utf8.Valid(trimmedPayload) || !json.Valid(trimmedPayload)) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: tombstoned envelope payload must be valid JSON", receipt, formatRecordKey(parts)),
		})
		return 0, "", false, issues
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
		return 0, "", false, issues
	}
	return revKey, hdr.Status, true, issues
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
