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
	"strings"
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
	{"quote", "quote", 1}, {"original", "browser_backup", 1}, {"receipt", "import_receipt", 1},
	{"start", "history_start", 0}, {"budget", "plan", 0}, {"history", "plan_history", 0},
	{"reference", "reference_data", 3}, {"dataset", "review_dataset", 4}, {"review", "household_review", 4},
	{"hsareceipt", "hsa_receipt", 12},
	{"realestate", "real_estate_property", 11},
	{"equitygrant", "equity_grant", 10},
	{"currency", "household_currency_record", 9},
	{"inventory", "investment_account", 7}, {"valuation", "investment_valuation", 8}, {"investflow", "investment_flow", 8},
	{"transfer", "account_transfer", 5}, {"statement", "brokerage_statement", 5},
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
	"assumption":  {{field: "value"}},
	"account":     {{field: "assumptions"}},
	"budget":      {{field: "payload"}},
	"history":     {{field: "old_payload", nullable: true}, {field: "new_payload", nullable: true}},
	"statement":   {{field: "statement_json"}},
	"inventory":   {{field: "account_json"}},
	"valuation":   {{field: "account_json"}},
	"investflow":  {{field: "flow_json"}},
	"currency":    {{field: "document"}},
	"equitygrant": {{field: "grant_json"}},
	"realestate":  {{field: "property_json"}},
	"hsareceipt":  {{field: "receipt_json"}},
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

	for _, c := range collections {
		if schemaVersion < c.since {
			continue
		}
		name := c.name
		receipt := c.receipt
		expectedParts := len(relations["v1/"+name].keys)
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
				}
			case "dataset":
				if len(parts) == 1 && parts[0] != "" {
					datasets[parts[0]] = struct{}{}
				}
			case "inventory":
				if len(parts) == 1 && parts[0] != "" {
					inventories[parts[0]] = struct{}{}
				}
			}

			var fields map[string]json.RawMessage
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
					}
				}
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
