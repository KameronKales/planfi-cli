package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
)

// The SQLite adapter maps logical records to the existing relational schema.
// Column names are static; all key components and values are bound parameters.
type relation struct {
	table        string
	keys, fields []string
	blobs        string
}

func table(name, keys, values, blobs string) relation {
	return relation{name, strings.Fields(keys), strings.Fields(values), blobs}
}

var relationSince = func() map[string]int {
	m := make(map[string]int, len(collections))
	for _, c := range collections {
		m["v1/"+c.name] = c.since
	}
	return m
}()

var relations = map[string]relation{
	"v1/hsareceipt":               table("hsa_receipt", "id", "revision receipt_json", ""),
	"v1/hsareceipt_rev":           table("hsa_receipt_revision", "receipt_id revision_key", "revision envelope_json", ""),
	"v1/realestate":               table("real_estate_property", "id", "revision property_json", ""),
	"v1/realestate_rev":           table("real_estate_property_revision", "property_id revision_key", "revision envelope_json", ""),
	"v1/equitygrant":              table("equity_grant", "id", "revision grant_json", ""),
	"v1/equitygrant_rev":          table("equity_grant_revision", "grant_id revision_key", "revision envelope_json", ""),
	"v1/currency":                 table("household_currency_record", "kind id", "document", ""),
	"v1/currency_rev":             table("household_currency_revision", "kind record_id revision_key", "revision envelope_json", ""),
	"v1/valuation":                table("investment_valuation", "account_id revision_key", "revision account_json", ""),
	"v1/investflow":               table("investment_flow", "id", "flow_json", ""),
	"v1/inventory":                table("investment_account", "id", "revision account_json", ""),
	"v1/scenario":                 table("scenario", "id", "name revision budget_cash_source archived_at", ""),
	"v1/scenario_rev":             table("scenario_revision", "scenario_id revision_key", "revision envelope_json", ""),
	"v1/assumption":               table("scenario_assumption", "scenario_id field", "value", ""),
	"v1/account":                  table("scenario_account", "scenario_id kind", "assumptions", ""),
	"v1/budget":                   table("plan", "id", "revision payload", ""),
	"v1/start":                    table("history_start", "singleton", "since_ms", ""),
	"v1/history":                  table("plan_history", "seq", "at_ms actor id old_payload new_payload", ""),
	"v1/quote":                    table("quote", "symbol", "price_usd as_of source", ""),
	"v1/quote_obs":                table("quote_observation", "symbol revision_key", "revision envelope_json", ""),
	"v1/reference":                table("reference_data", "kind", "provider loaded_at payload", "payload"),
	"v1/receipt":                  table("import_receipt", "kind target sha256", "", ""),
	"v1/original":                 table("browser_backup", "sha256", "original", "original"),
	"v1/dataset":                  table("review_dataset", "digest", "payload", "payload"),
	"v1/review":                   table("household_review", "scenario_id as_of", "history_digest report", "report"),
	"v1/transfer":                 table("account_transfer", "id", "scenario_id posted_on from_account to_account amount_cents", ""),
	"v1/statement":                table("brokerage_statement", "scenario_id as_of", "statement_json", ""),
	"v1/householdentity":          table("household_entity", "id", "revision envelope_json", ""),
	"v1/householdentityrev":       table("household_entity_revision", "id revision_key", "revision envelope_json", ""),
	"v1/estateinstrument":         table("estate_instrument", "id", "revision envelope_json", ""),
	"v1/estateinstrumentrev":      table("estate_instrument_revision", "id revision_key", "revision envelope_json", ""),
	"v1/ownershipedge":            table("ownership_edge", "asset_ref", "revision envelope_json", ""),
	"v1/ownershipedgerev":         table("ownership_edge_revision", "asset_ref revision_key", "revision envelope_json", ""),
	"v1/documentref":              table("document_ref", "id", "revision envelope_json", ""),
	"v1/documentrefrev":           table("document_ref_revision", "id revision_key", "revision envelope_json", ""),
	"v1/advisorcontact":           table("advisor_contact", "id", "revision envelope_json", ""),
	"v1/advisorcontactrev":        table("advisor_contact_revision", "id revision_key", "revision envelope_json", ""),
	"v1/otherasset":               table("other_asset", "id", "revision envelope_json", ""),
	"v1/otherassetrev":            table("other_asset_revision", "id revision_key", "revision envelope_json", ""),
	"v1/insurancepolicy":          table("insurance_policy", "id", "revision envelope_json", ""),
	"v1/insurancepolicyrev":       table("insurance_policy_revision", "id revision_key", "revision envelope_json", ""),
	"v1/householdmandate":         table("household_mandate", "id", "revision envelope_json", ""),
	"v1/householdmandaterev":      table("household_mandate_revision", "id revision_key", "revision envelope_json", ""),
	"v1/changeproposal":           table("change_proposal", "id", "revision envelope_json", ""),
	"v1/changeproposalrev":        table("change_proposal_revision", "id revision_key", "revision envelope_json", ""),
	"v1/decisionrecord":           table("decision_record", "id", "revision envelope_json", ""),
	"v1/decisionrecordrev":        table("decision_record_revision", "id revision_key", "revision envelope_json", ""),
	"v1/exceptionstate":           table("exception_state", "id", "revision envelope_json", ""),
	"v1/exceptionstaterev":        table("exception_state_revision", "id revision_key", "revision envelope_json", ""),
	"v1/monthlyclose":             table("monthly_close", "id", "revision envelope_json", ""),
	"v1/monthlycloserev":          table("monthly_close_revision", "id revision_key", "revision envelope_json", ""),
	"v1/datasource":               table("data_source", "id", "revision envelope_json", ""),
	"v1/datasourcerev":            table("data_source_revision", "id revision_key", "revision envelope_json", ""),
	"v1/synccoverage":             table("sync_coverage", "id", "revision envelope_json", ""),
	"v1/synccoveragerev":          table("sync_coverage_revision", "id revision_key", "revision envelope_json", ""),
	"v1/sourcerecord":             table("source_record", "id", "revision envelope_json", ""),
	"v1/sourcerecordrev":          table("source_record_revision", "id revision_key", "revision envelope_json", ""),
	"v1/householdgoal":            table("household_goal", "id", "revision envelope_json", ""),
	"v1/householdgoalrev":         table("household_goal_revision", "id revision_key", "revision envelope_json", ""),
	"v1/householdlifeevent":       table("household_life_event", "id", "revision envelope_json", ""),
	"v1/householdlifeeventrev":    table("household_life_event_revision", "id revision_key", "revision envelope_json", ""),
	"v1/baselineplan":             table("baseline_plan", "id", "revision envelope_json", ""),
	"v1/baselineplanrev":          table("baseline_plan_revision", "id revision_key", "revision envelope_json", ""),
	"v1/taxyearposition":          table("tax_year_position", "id", "revision envelope_json", ""),
	"v1/taxyearpositionrev":       table("tax_year_position_revision", "id revision_key", "revision envelope_json", ""),
	"v1/privatebusinessk1":        table("private_business_k1", "id", "revision envelope_json", ""),
	"v1/privatebusinessk1rev":     table("private_business_k1_revision", "id revision_key", "revision envelope_json", ""),
	"v1/evidenceref":              table("evidence_ref", "id", "revision envelope_json", ""),
	"v1/evidencerefrev":           table("evidence_ref_revision", "id revision_key", "revision envelope_json", ""),
	"v1/extractionintake":         table("extraction_intake", "id", "revision envelope_json", ""),
	"v1/extractionintakerev":      table("extraction_intake_revision", "id revision_key", "revision envelope_json", ""),
	"v1/standingauthorization":    table("standing_authorization", "id", "revision envelope_json", ""),
	"v1/standingauthorizationrev": table("standing_authorization_revision", "id revision_key", "revision envelope_json", ""),
	"v1/standingauthusage":        table("standing_auth_usage", "id", "revision envelope_json", ""),
	"v1/standingauthusagerev":     table("standing_auth_usage_revision", "id revision_key", "revision envelope_json", ""),
	"v1/closepolicy":              table("close_policy", "id", "revision envelope_json", ""),
	"v1/closepolicyrev":           table("close_policy_revision", "id revision_key", "revision envelope_json", ""),
}

type sqliteStore struct{ db *sql.DB }

func (s *sqliteStore) Close() error { return s.db.Close() }
func (s *sqliteStore) View(ctx context.Context, fn func(Reader) error) error {
	return s.run(ctx, true, func(t sqliteRecords) error { return fn(struct{ Reader }{t}) })
}
func (s *sqliteStore) Update(ctx context.Context, fn func(Writer) error) error {
	return s.run(ctx, false, func(t sqliteRecords) error { return fn(t) })
}
func (s *sqliteStore) run(ctx context.Context, readOnly bool, fn func(sqliteRecords) error) error {
	var opts *sql.TxOptions
	if readOnly {
		opts = &sql.TxOptions{ReadOnly: true}
	}
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(sqliteRecords{tx, ctx, Version}); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

type sqliteRecords struct {
	tx      *sql.Tx
	ctx     context.Context
	version int
}

func conditions(keys []string, n int) string {
	if n == 0 {
		return ""
	}
	return " WHERE " + strings.Join(keys[:n], "=? AND ") + "=?"
}
func arguments(parts []string) []any {
	a := make([]any, len(parts))
	for i := range parts {
		a[i] = parts[i]
	}
	return a
}
func (t sqliteRecords) Get(k Key) ([]byte, error) {
	if err := household.ValidateKey(k); err != nil {
		return nil, err
	}
	r, ok := relations[k.Collection]
	if !ok || len(k.Parts) != len(r.keys) {
		return nil, errors.New("invalid household key")
	}
	rows, err := t.Scan(k.Collection, ScanOptions{Prefix: k.Parts, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	return rows[0].Value, nil
}
func (t sqliteRecords) Scan(name string, o ScanOptions) ([]household.Record, error) {
	if err := household.ValidateScan(name, o); err != nil {
		return nil, err
	}
	prefix, reverse, limit := o.Prefix, o.Reverse, o.Limit
	r, ok := relations[name]
	if !ok || len(prefix) > len(r.keys) || len(o.After) != 0 && len(o.After) != len(r.keys) {
		return nil, errors.New("invalid household scan")
	}
	if since, hasSince := relationSince[name]; hasSince && t.version < since {
		return []Record{}, nil
	}
	direction := " ASC"
	if reverse {
		direction = " DESC"
	}
	columns := append(append([]string{}, r.keys...), r.fields...)
	selectCols := append([]string(nil), columns...)
	if name == "v1/scenario" && t.version < 6 {
		selectCols[len(selectCols)-1] = "NULL"
		if t.version < 2 {
			selectCols[len(selectCols)-2] = "NULL"
		}
	}
	if name == "v1/quote" && t.version < 3 {
		selectCols[len(selectCols)-2] = "NULL"
		selectCols[len(selectCols)-1] = "'legacy'"
	}
	q := "SELECT " + strings.Join(selectCols, ",") + " FROM " + r.table + conditions(r.keys, len(prefix))
	args := arguments(prefix)
	if len(o.After) > 0 {
		join := " WHERE "
		if len(prefix) > 0 {
			join = " AND "
		}
		op := ">"
		if reverse {
			op = "<"
		}
		q += join + "(" + strings.Join(r.keys, ",") + ")" + op + "(" + strings.TrimSuffix(strings.Repeat("?,", len(r.keys)), ",") + ")"
		args = append(args, arguments(o.After)...)
	}
	q += " ORDER BY " + strings.Join(r.keys, direction+",") + direction
	if limit > 0 {
		q += " LIMIT " + strconv.Itoa(limit)
	}
	rows, err := t.tx.QueryContext(t.ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Record{}
	for rows.Next() {
		cells := make([]any, len(columns))
		ptr := make([]any, len(columns))
		for i := range cells {
			ptr[i] = &cells[i]
		}
		if err = rows.Scan(ptr...); err != nil {
			return nil, err
		}
		parts := make([]string, len(r.keys))
		for i := range parts {
			parts[i] = fmt.Sprint(cells[i])
		}
		if name == "v1/history" {
			parts[0] = fmt.Sprintf("%020d", cells[0])
		}
		fields := make(map[string]any, len(r.fields))
		for i, f := range r.fields {
			fields[f] = cells[len(parts)+i]
		}
		value, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		out = append(out, Record{Parts: parts, Value: value})
	}
	return out, rows.Err()
}
func (t sqliteRecords) Put(k Key, value []byte) error {
	if err := household.ValidateKey(k); err != nil {
		return err
	}
	r, ok := relations[k.Collection]
	if !ok || len(k.Parts) != len(r.keys) {
		return errors.New("invalid household key")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(value, &fields); err != nil {
		return err
	}
	cols := append(append([]string{}, r.keys...), r.fields...)
	args := arguments(k.Parts)
	updates := []string{}
	for _, f := range r.fields {
		var v any
		if raw := fields[f]; raw != nil {
			if f == r.blobs {
				var b []byte
				if err := json.Unmarshal(raw, &b); err != nil {
					return err
				}
				v = b
			} else {
				d := json.NewDecoder(strings.NewReader(string(raw)))
				d.UseNumber()
				if err := d.Decode(&v); err != nil {
					return err
				}
				if n, ok := v.(json.Number); ok {
					v = n.String()
				}
			}
		}
		args = append(args, v)
		updates = append(updates, f+"=excluded."+f)
	}
	q := "INSERT INTO " + r.table + "(" + strings.Join(cols, ",") + ") VALUES(" + strings.TrimSuffix(strings.Repeat("?,", len(cols)), ",") + ") ON CONFLICT(" + strings.Join(r.keys, ",") + ") DO "
	if len(updates) == 0 {
		q += "NOTHING"
	} else {
		q += "UPDATE SET " + strings.Join(updates, ",")
	}
	return t.execRecord(k, q, args...)
}
func (t sqliteRecords) Delete(k Key) error {
	if err := household.ValidateKey(k); err != nil {
		return err
	}
	r, ok := relations[k.Collection]
	if !ok || len(k.Parts) != len(r.keys) {
		return errors.New("invalid household key")
	}
	return t.execRecord(k, "DELETE FROM "+r.table+conditions(r.keys, len(k.Parts)), arguments(k.Parts)...)
}

// Legacy SQLite files audit direct table edits with triggers. Store operations
// write the portable audit record in the same transaction. Remove the implicit
// row produced by this statement so one record write changes exactly one key.
func (t sqliteRecords) execRecord(k Key, q string, args ...any) error {
	var before int64
	if k.Collection == "v1/budget" {
		if err := t.tx.QueryRowContext(t.ctx, "SELECT coalesce(max(seq),0) FROM plan_history").Scan(&before); err != nil {
			return err
		}
	}
	if _, err := t.tx.ExecContext(t.ctx, q, args...); err != nil {
		return err
	}
	if k.Collection == "v1/budget" {
		_, err := t.tx.ExecContext(t.ctx, "DELETE FROM plan_history WHERE seq>?", before)
		return err
	}
	return nil
}
