package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/KameronKales/planfi-cli/household"
)

const (
	// BackfillRecordedAt is the deterministic UTC sentinel recordedAt timestamp
	// written by 013.sql and BackfillRevisions for legacy pre-v13 seed rows.
	BackfillRecordedAt = "1970-01-01T00:00:00Z"
	// BackfillFallbackEffectiveAt is the deterministic civil date fallback used
	// when a legacy record has no valid domain effective date.
	BackfillFallbackEffectiveAt = "1970-01-01"
)

// ScenarioRevisionPayload is the versioned envelope payload persisted in
// v1/scenario_rev, embedding the scenario header and merged input JSON object.
type ScenarioRevisionPayload struct {
	Name       string          `json:"name"`
	CashSource *string         `json:"budget_cash_source"`
	ArchivedAt *string         `json:"archived_at"`
	Input      json.RawMessage `json:"input"`
}

var errNeedsRevisionBackfill = errors.New("revision backfill needed")

type backfillDomain struct {
	parentName string
	revName    string
}

var backfillDomains = []backfillDomain{
	{parentName: "quote", revName: "quote_obs"},
	{parentName: "scenario", revName: "scenario_rev"},
	{parentName: "equitygrant", revName: "equitygrant_rev"},
	{parentName: "realestate", revName: "realestate_rev"},
	{parentName: "hsareceipt", revName: "hsareceipt_rev"},
	{parentName: "currency", revName: "currency_rev"},
}

// BackfillRevisions idempotently seeds missing v1 revision envelopes for all 6
// mutable legacy collections (quote, scenario, equity_grant, real_estate_property,
// hsa_receipt, household_currency_record) on any household.Store (Memory,
// PostgreSQL, or SQLite), matching the deterministic 013.sql seed format byte-for-byte.
//
// It performs a fast read-only scan first and returns nil without acquiring a
// write transaction when every existing entity already has at least one revision.
func BackfillRevisions(ctx context.Context, store household.Store) error {
	if store == nil {
		return errors.New("household store is required")
	}
	needsBackfill := false
	err := store.View(ctx, func(r household.Reader) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		needed, err := needsRevisionBackfill(r)
		if err != nil {
			return err
		}
		needsBackfill = needed
		return nil
	})
	if err != nil {
		return err
	}
	if !needsBackfill {
		return nil
	}
	return store.Update(ctx, func(tx household.Writer) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return BackfillRevisionsTx(tx)
	})
}

func needsRevisionBackfill(r household.Reader) (bool, error) {
	for _, d := range backfillDomains {
		err := walk(r, d.parentName, func(row Record) error {
			seeded, err := hasAnyRevision(r, d.revName, row.Parts)
			if err != nil {
				return err
			}
			if !seeded {
				return errNeedsRevisionBackfill
			}
			return nil
		})
		if errors.Is(err, errNeedsRevisionBackfill) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
	}
	return false, nil
}

// BackfillRevisionsTx idempotently seeds missing v1 revision envelopes inside
// an existing write transaction, mirroring the deterministic 013.sql backfill rules.
func BackfillRevisionsTx(tx household.Writer) error {
	if tx == nil {
		return errors.New("household writer is required")
	}
	if err := backfillQuotesTx(tx); err != nil {
		return err
	}
	if err := backfillScenariosTx(tx); err != nil {
		return err
	}
	if err := backfillDocumentDomainTx(tx, "equitygrant", "equitygrant_rev", "grant_json", "grantDate"); err != nil {
		return err
	}
	if err := backfillDocumentDomainTx(tx, "realestate", "realestate_rev", "property_json", "purchaseDate"); err != nil {
		return err
	}
	if err := backfillDocumentDomainTx(tx, "hsareceipt", "hsareceipt_rev", "receipt_json", "serviceDate"); err != nil {
		return err
	}
	return backfillCurrencyTx(tx)
}

// backfillValuationsTx idempotently seeds missing investment_valuation rows from
// investment_account inside an existing write transaction, mirroring the
// deterministic 008.sql migration backfill for pre-v8 snapshots.
func backfillValuationsTx(tx household.Writer) error {
	if tx == nil {
		return errors.New("household writer is required")
	}
	return walk(tx, "inventory", func(row Record) error {
		if len(row.Parts) != 1 {
			return fmt.Errorf("invalid inventory key %v", row.Parts)
		}
		seeded, err := hasAnyRevision(tx, "valuation", row.Parts)
		if err != nil || seeded {
			return err
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(row.Value, &fields); err != nil {
			return fmt.Errorf("decode inventory %q for valuation backfill: %w", row.Parts[0], err)
		}
		rev, err := parseExactPositiveInt64(fields["revision"])
		if err != nil {
			return fmt.Errorf("decode inventory %q revision: %w", row.Parts[0], err)
		}
		var accountJSON string
		if err := json.Unmarshal(fields["account_json"], &accountJSON); err != nil {
			return fmt.Errorf("decode inventory %q account_json: %w", row.Parts[0], err)
		}
		if !json.Valid([]byte(accountJSON)) {
			return fmt.Errorf("invalid inventory %q account_json", row.Parts[0])
		}
		valBytes, err := marshalNoEscapeHTML(struct {
			AccountJSON string `json:"account_json"`
			Revision    int64  `json:"revision"`
		}{
			AccountJSON: accountJSON,
			Revision:    rev,
		})
		if err != nil {
			return fmt.Errorf("encode valuation %q: %w", row.Parts[0], err)
		}
		return tx.Put(K("valuation", row.Parts[0], FormatRevisionKey(rev)), valBytes)
	})
}

func hasAnyRevision(r household.Reader, revName string, entityParts []string) (bool, error) {
	rows, err := r.Scan("v1/"+revName, ScanOptions{
		Prefix: cloneStrings(entityParts),
		Limit:  1,
	})
	if err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}

// QuoteEffectiveAt extracts the strict YYYY-MM-DD civil date prefix from asOf,
// falling back to BackfillFallbackEffectiveAt ("1970-01-01") when asOf is nil
// or does not start with a valid civil calendar date.
func QuoteEffectiveAt(asOf *string) string {
	if asOf != nil && len(*asOf) >= 10 {
		candidate := (*asOf)[:10]
		if ValidateEffectiveAt(candidate) == nil {
			return candidate
		}
	}
	return BackfillFallbackEffectiveAt
}

// SeedPriorQuote lazily seeds an unbackfilled pre-v13 quote row into
// v1/quote_obs at revision 1 using deterministic backfill metadata.
// It is a no-op when v1/quote_obs already contains any revision for symbol.
func SeedPriorQuote(tx Writer, symbol string, prior Quote) error {
	seeded, err := hasAnyRevision(tx, "quote_obs", []string{symbol})
	if err != nil || seeded {
		return err
	}
	payload, err := marshalNoEscapeHTML(prior)
	if err != nil {
		return fmt.Errorf("encode quote %q payload: %w", symbol, err)
	}
	return putBackfillRevision(tx, "quote_obs", []string{symbol}, 1, QuoteEffectiveAt(prior.AsOf), payload)
}

func backfillQuotesTx(tx household.Writer) error {
	return walk(tx, "quote", func(row Record) error {
		if len(row.Parts) != 1 {
			return fmt.Errorf("invalid quote key %v", row.Parts)
		}
		var q Quote
		if err := json.Unmarshal(row.Value, &q); err != nil {
			return fmt.Errorf("decode quote %q for backfill: %w", row.Parts[0], err)
		}
		return SeedPriorQuote(tx, row.Parts[0], q)
	})
}

// ScenarioInputJSON reads and merges a scenario's scenario_assumption and
// scenario_account rows into a canonical key-sorted compact JSON object.
func ScenarioInputJSON(r Reader, id string) (json.RawMessage, error) {
	inputMap := map[string]json.RawMessage{}
	for _, bucket := range []string{"assumption", "account"} {
		children, err := Scan(r, bucket, id)
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			if len(child.Parts) != 2 {
				return nil, fmt.Errorf("invalid %s key %v", bucket, child.Parts)
			}
			var rawVal string
			if bucket == "account" {
				var a account
				if err := json.Unmarshal(child.Value, &a); err != nil {
					return nil, fmt.Errorf("decode scenario_account %v: %w", child.Parts, err)
				}
				rawVal = a.Value
			} else {
				var a assumption
				if err := json.Unmarshal(child.Value, &a); err != nil {
					return nil, fmt.Errorf("decode scenario_assumption %v: %w", child.Parts, err)
				}
				rawVal = a.Value
			}
			compacted, err := compactJSONBytes([]byte(rawVal))
			if err != nil {
				return nil, fmt.Errorf("compact scenario %q field %q: %w", id, child.Parts[1], err)
			}
			inputMap[child.Parts[1]] = compacted
		}
	}
	inputJSON, err := marshalNoEscapeHTML(inputMap)
	if err != nil {
		return nil, fmt.Errorf("encode scenario %q input: %w", id, err)
	}
	return json.RawMessage(inputJSON), nil
}

// SeedPriorScenario lazily seeds an unbackfilled pre-v13 scenario row into
// v1/scenario_rev at prior.Revision using deterministic backfill metadata.
// It is a no-op when v1/scenario_rev already contains any revision for id.
func SeedPriorScenario(tx Writer, id string, prior ScenarioHeader) error {
	seeded, err := hasAnyRevision(tx, "scenario_rev", []string{id})
	if err != nil || seeded {
		return err
	}
	if prior.Revision < 1 {
		return fmt.Errorf("invalid scenario %q revision %d", id, prior.Revision)
	}
	inputJSON, err := ScenarioInputJSON(tx, id)
	if err != nil {
		return err
	}
	payload, err := marshalNoEscapeHTML(ScenarioRevisionPayload{
		Name:       prior.Name,
		CashSource: prior.CashSource,
		ArchivedAt: prior.ArchivedAt,
		Input:      inputJSON,
	})
	if err != nil {
		return fmt.Errorf("encode scenario %q payload: %w", id, err)
	}
	return putBackfillRevision(tx, "scenario_rev", []string{id}, prior.Revision, BackfillFallbackEffectiveAt, payload)
}

func backfillScenariosTx(tx household.Writer) error {
	return walk(tx, "scenario", func(row Record) error {
		if len(row.Parts) != 1 {
			return fmt.Errorf("invalid scenario key %v", row.Parts)
		}
		var h ScenarioHeader
		if err := json.Unmarshal(row.Value, &h); err != nil {
			return fmt.Errorf("decode scenario %q for backfill: %w", row.Parts[0], err)
		}
		return SeedPriorScenario(tx, row.Parts[0], h)
	})
}

// SeedPriorDocument lazily seeds an unbackfilled pre-v13 revisioned document
// row (equity_grant, real_estate_property, or hsa_receipt) into its companion
// *_revision collection at rev using deterministic backfill metadata.
// It is a no-op when revName already contains any revision for id.
func SeedPriorDocument(tx Writer, revName, id string, rev int64, docJSON, dateField string) error {
	seeded, err := hasAnyRevision(tx, revName, []string{id})
	if err != nil || seeded {
		return err
	}
	if rev < 1 {
		return fmt.Errorf("invalid %s %q revision %d", revName, id, rev)
	}
	compacted, err := compactJSONBytes([]byte(docJSON))
	if err != nil {
		return fmt.Errorf("compact %s %q document: %w", revName, id, err)
	}
	effectiveAt := extractEffectiveDateField(compacted, dateField)
	return putBackfillRevision(tx, revName, []string{id}, rev, effectiveAt, compacted)
}

func backfillDocumentDomainTx(tx household.Writer, parentName, revName, docField, dateField string) error {
	return walk(tx, parentName, func(row Record) error {
		if len(row.Parts) != 1 {
			return fmt.Errorf("invalid %s key %v", parentName, row.Parts)
		}
		seeded, err := hasAnyRevision(tx, revName, row.Parts)
		if err != nil || seeded {
			return err
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(row.Value, &fields); err != nil {
			return fmt.Errorf("decode %s %q for backfill: %w", parentName, row.Parts[0], err)
		}
		rev, err := parseExactPositiveInt64(fields["revision"])
		if err != nil {
			return fmt.Errorf("decode %s %q revision: %w", parentName, row.Parts[0], err)
		}
		var docStr string
		if err := json.Unmarshal(fields[docField], &docStr); err != nil {
			return fmt.Errorf("decode %s %q %s: %w", parentName, row.Parts[0], docField, err)
		}
		return SeedPriorDocument(tx, revName, row.Parts[0], rev, docStr, dateField)
	})
}

// SeedPriorCurrencyRecord lazily seeds an unbackfilled pre-v13
// household_currency_record row into v1/currency_rev at revision 1 using
// deterministic backfill metadata. It is a no-op when v1/currency_rev already
// contains any revision for (kind, id).
func SeedPriorCurrencyRecord(tx Writer, kind, id, docJSON string) error {
	parts := []string{kind, id}
	seeded, err := hasAnyRevision(tx, "currency_rev", parts)
	if err != nil || seeded {
		return err
	}
	compacted, err := compactJSONBytes([]byte(docJSON))
	if err != nil {
		return fmt.Errorf("compact currency %v document: %w", parts, err)
	}
	effectiveAt := BackfillFallbackEffectiveAt
	switch kind {
	case "rate", "posting":
		effectiveAt = extractEffectiveDateField(compacted, "date")
	case "target":
		if month, ok := extractStringField(compacted, "month"); ok && len(month) == 7 {
			candidate := month + "-01"
			if ValidateEffectiveAt(candidate) == nil {
				effectiveAt = candidate
			}
		}
	}
	return putBackfillRevision(tx, "currency_rev", parts, 1, effectiveAt, compacted)
}

func backfillCurrencyTx(tx household.Writer) error {
	return walk(tx, "currency", func(row Record) error {
		if len(row.Parts) != 2 {
			return fmt.Errorf("invalid currency key %v", row.Parts)
		}
		seeded, err := hasAnyRevision(tx, "currency_rev", row.Parts)
		if err != nil || seeded {
			return err
		}
		var rec struct {
			Document string `json:"document"`
		}
		if err := json.Unmarshal(row.Value, &rec); err != nil {
			return fmt.Errorf("decode currency %v for backfill: %w", row.Parts, err)
		}
		return SeedPriorCurrencyRecord(tx, row.Parts[0], row.Parts[1], rec.Document)
	})
}

func extractEffectiveDateField(doc []byte, field string) string {
	val, ok := extractStringField(doc, field)
	if !ok {
		return BackfillFallbackEffectiveAt
	}
	if ValidateEffectiveAt(val) == nil {
		return val
	}
	return BackfillFallbackEffectiveAt
}

func extractStringField(doc []byte, field string) (string, bool) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(doc, &obj); err != nil {
		return "", false
	}
	raw, ok := obj[field]
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func putBackfillRevision(tx household.Writer, revName string, entityParts []string, rev int64, effectiveAt string, payload []byte) error {
	env := VersionedEnvelope[json.RawMessage]{
		SchemaVersion: 1,
		Revision:      strconv.FormatInt(rev, 10),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   effectiveAt,
		RecordedAt:    BackfillRecordedAt,
		Payload:       json.RawMessage(payload),
	}
	if _, err := EncodeEnvelope(env); err != nil {
		return err
	}
	envJSON, err := marshalNoEscapeHTML(env)
	if err != nil {
		return err
	}
	revBytes, err := marshalNoEscapeHTML(RevisionRecord{
		Revision: rev,
		Envelope: string(envJSON),
	})
	if err != nil {
		return err
	}
	parts := make([]string, len(entityParts)+1)
	copy(parts, entityParts)
	parts[len(entityParts)] = FormatRevisionKey(rev)
	return tx.Put(K(revName, parts...), revBytes)
}

func compactJSONBytes(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func marshalNoEscapeHTML(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if len(out) > 0 && out[len(out)-1] == '\n' {
		out = out[:len(out)-1]
	}
	return out, nil
}
