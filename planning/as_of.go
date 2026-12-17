package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

const (
	quoteRevisionCollection    = "v1/quote_obs"
	scenarioRevisionCollection = "v1/scenario_rev"
)

// AsOfQuery specifies the bi-temporal coordinates for a historical snapshot read.
// EffectiveDate is a required strict civil calendar date (YYYY-MM-DD).
// RecordedCutoff is an optional non-zero UTC instant bounding knowledge time.
// When IncludeTombstoned is false (default), entities whose winning revision
// has status "tombstoned" are treated as absent.
type AsOfQuery struct {
	EffectiveDate     string     `json:"effectiveDate"`
	RecordedCutoff    *time.Time `json:"recordedCutoff,omitempty"`
	IncludeTombstoned bool       `json:"includeTombstoned,omitempty"`
}

func (q *AsOfQuery) UnmarshalJSON(raw []byte) error {
	type wire AsOfQuery
	return contractjson.Object(raw, (*wire)(q))
}

// AsOfRecord pairs an entity's logical key parts with its resolved versioned envelope.
type AsOfRecord[T any] struct {
	EntityParts []string             `json:"entityParts"`
	Envelope    VersionedEnvelope[T] `json:"envelope"`
}

// HouseholdAsOfSnapshot is a single-transaction bi-temporal reconstruction of
// household domains as of Query. Domain slices are non-nil and sorted in
// ascending key order; archived records are retained with their Archived flag
// so callers can inspect archival transitions over time.
type HouseholdAsOfSnapshot struct {
	Query                AsOfQuery                  `json:"query"`
	ReportingCurrency    string                     `json:"reportingCurrency"`
	Quotes               []QuoteObservation         `json:"quotes"`
	Scenarios            []ScenarioRecord           `json:"scenarios"`
	EquityGrants         []EquityGrantRecord        `json:"equityGrants"`
	RealEstateProperties []RealEstatePropertyRecord `json:"realEstateProperties"`
	HSAReceipts          []HSAReceiptRecord         `json:"hsaReceipts"`
	InvestmentAccounts   []InvestmentAccountDetail  `json:"investmentAccounts"`
}

func toStorageAsOfQuery(query AsOfQuery) (storage.AsOfQuery, *time.Time, error) {
	sq := storage.AsOfQuery{
		EffectiveDate:     query.EffectiveDate,
		RecordedCutoff:    query.RecordedCutoff,
		IncludeTombstoned: query.IncludeTombstoned,
	}
	cutoff, err := storage.ValidateAsOfQuery(sq)
	if err != nil {
		return storage.AsOfQuery{}, nil, err
	}
	sq.RecordedCutoff = cutoff
	return sq, cutoff, nil
}

func normalizedAsOfQuery(sq storage.AsOfQuery) AsOfQuery {
	var cutoff *time.Time
	if sq.RecordedCutoff != nil {
		t := sq.RecordedCutoff.UTC()
		cutoff = &t
	}
	return AsOfQuery{
		EffectiveDate:     sq.EffectiveDate,
		RecordedCutoff:    cutoff,
		IncludeTombstoned: sq.IncludeTombstoned,
	}
}

func toStorageUpcasters(upcasters map[int]UpcasterFunc) map[int]storage.UpcasterFunc {
	if len(upcasters) == 0 {
		return nil
	}
	out := make(map[int]storage.UpcasterFunc, len(upcasters))
	for v, fn := range upcasters {
		if fn != nil {
			out[v] = storage.UpcasterFunc(fn)
		}
	}
	return out
}

func fromStorageEnvelope[T any](env storage.VersionedEnvelope[T]) VersionedEnvelope[T] {
	return VersionedEnvelope[T]{
		SchemaVersion: env.SchemaVersion,
		Revision:      Revision(env.Revision),
		Status:        EnvelopeStatus(env.Status),
		EffectiveAt:   env.EffectiveAt,
		RecordedAt:    env.RecordedAt,
		ActorEntityID: env.ActorEntityID,
		SourceDocID:   env.SourceDocID,
		ProposalID:    env.ProposalID,
		Payload:       env.Payload,
	}
}

// ReadAsOf returns the deterministic winning VersionedEnvelope[T] for entityParts
// in revCollection as of query.
//
// Eligibility requires effectiveAt <= query.EffectiveDate (inclusive) and, when
// query.RecordedCutoff is set, recordedAt <= query.RecordedCutoff.UTC() (inclusive).
// Among eligible revisions, the highest (effectiveAt, revision) tuple wins.
// Future-version revisions fail closed with ErrUnsupportedSchemaVersion.
func ReadAsOf[T any](
	tx household.Reader,
	revCollection string,
	entityParts []string,
	query AsOfQuery,
	targetVersion int,
	upcasters map[int]UpcasterFunc,
) (VersionedEnvelope[T], error) {
	sq, _, err := toStorageAsOfQuery(query)
	if err != nil {
		return VersionedEnvelope[T]{}, err
	}
	env, err := storage.ReadAsOf[T](tx, revCollection, entityParts, sq, targetVersion, toStorageUpcasters(upcasters))
	if err != nil {
		return VersionedEnvelope[T]{}, err
	}
	return fromStorageEnvelope(env), nil
}

// ScanAsOf returns the deterministic winning AsOfRecord[T] for every entity in
// revCollection matching prefix as of query, ordered by ascending EntityParts.
func ScanAsOf[T any](
	tx household.Reader,
	revCollection string,
	prefix []string,
	query AsOfQuery,
	targetVersion int,
	upcasters map[int]UpcasterFunc,
) ([]AsOfRecord[T], error) {
	sq, _, err := toStorageAsOfQuery(query)
	if err != nil {
		return nil, err
	}
	rows, err := storage.ScanAsOf[T](tx, revCollection, prefix, sq, targetVersion, toStorageUpcasters(upcasters))
	if err != nil {
		return nil, err
	}
	out := make([]AsOfRecord[T], 0, len(rows))
	for _, row := range rows {
		out = append(out, AsOfRecord[T]{
			EntityParts: row.EntityParts,
			Envelope:    fromStorageEnvelope(row.Envelope),
		})
	}
	return out, nil
}

func seedEligible(effectiveAt string, sq storage.AsOfQuery, cutoff *time.Time) bool {
	if storage.ValidateEffectiveAt(effectiveAt) != nil {
		effectiveAt = storage.BackfillFallbackEffectiveAt
	}
	if effectiveAt > sq.EffectiveDate {
		return false
	}
	if cutoff != nil && storage.BackfillRecordedTime.After(*cutoff) {
		return false
	}
	return true
}

func quoteObservationFromStorage(symbol string, item storage.Quote) (QuoteObservation, bool, error) {
	if item.AsOf == nil {
		return QuoteObservation{}, false, nil
	}
	stamp, err := time.Parse(time.RFC3339Nano, *item.AsOf)
	if err != nil {
		return QuoteObservation{}, false, err
	}
	price, err := ParseUnitPrice(strconv.FormatFloat(item.Price, 'f', -1, 64))
	if err != nil {
		return QuoteObservation{}, false, err
	}
	return QuoteObservation{
		Symbol: symbol,
		Price:  price,
		AsOf:   stamp.UTC(),
		Source: item.Source,
	}, true, nil
}

func normalizeQuoteSymbols(symbols []string) ([]string, error) {
	if len(symbols) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(symbols))
	out := make([]string, 0, len(symbols))
	for i, raw := range symbols {
		symbol, err := quotes.NormalizeSymbol(raw)
		if err != nil {
			return nil, contractjson.At("symbols", contractjson.At(strconv.Itoa(i), err))
		}
		if !seen[symbol] {
			seen[symbol] = true
			out = append(out, symbol)
		}
	}
	slices.Sort(out)
	return out, nil
}

// QuotesAsOf reconstructs dated quote observations in symbol order as of query
// inside one read-only snapshot transaction. An empty symbols slice selects all
// dated quotes effective as of query; when symbols are supplied, any requested
// symbol without an eligible dated quote returns household.ErrNotFound.
func (h *Household) QuotesAsOf(ctx context.Context, query AsOfQuery, symbols []string) ([]QuoteObservation, error) {
	sq, cutoff, err := toStorageAsOfQuery(query)
	if err != nil {
		return nil, err
	}
	wanted, err := normalizeQuoteSymbols(symbols)
	if err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]QuoteObservation, error) {
		return quotesAsOfTx(tx, sq, cutoff, wanted)
	})
}

func quotesAsOfTx(tx household.Reader, sq storage.AsOfQuery, cutoff *time.Time, wanted []string) ([]QuoteObservation, error) {
	if len(wanted) > 0 {
		result := make([]QuoteObservation, 0, len(wanted))
		for _, symbol := range wanted {
			env, hasRows, err := storage.ReadAsOfChecked[storage.Quote](tx, quoteRevisionCollection, []string{symbol}, sq, 1, nil)
			if err != nil && !errors.Is(err, household.ErrNotFound) {
				return nil, err
			}
			var item storage.Quote
			var found bool
			if hasRows {
				if err == nil && (env.Status == storage.EnvelopeStatusActive || env.Payload.AsOf != nil) {
					item = env.Payload
					found = true
				}
			} else {
				legacy, getErr := storage.Get[storage.Quote](tx, storage.K("quote", symbol))
				if getErr != nil && !errors.Is(getErr, household.ErrNotFound) {
					return nil, getErr
				}
				if getErr == nil && seedEligible(storage.QuoteEffectiveAt(legacy.AsOf), sq, cutoff) {
					item = legacy
					found = true
				}
			}
			if !found {
				return nil, fmt.Errorf("no dated quote for %s: %w", symbol, household.ErrNotFound)
			}
			obs, ok, err := quoteObservationFromStorage(symbol, item)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, fmt.Errorf("no dated quote for %s: %w", symbol, household.ErrNotFound)
			}
			result = append(result, obs)
		}
		return result, nil
	}

	winners, seen, err := storage.ScanAsOfWithSeen[storage.Quote](tx, quoteRevisionCollection, nil, sq, 1, nil)
	if err != nil {
		return nil, err
	}
	result := make([]QuoteObservation, 0, len(winners))
	for _, rec := range winners {
		if len(rec.EntityParts) != 1 {
			return nil, fmt.Errorf("unexpected quote entity key %v", rec.EntityParts)
		}
		if rec.Envelope.Status == storage.EnvelopeStatusTombstoned && rec.Envelope.Payload.AsOf == nil {
			continue
		}
		obs, ok, err := quoteObservationFromStorage(rec.EntityParts[0], rec.Envelope.Payload)
		if err != nil {
			return nil, err
		}
		if ok {
			result = append(result, obs)
		}
	}

	legacyRows, err := storage.Scan(tx, "quote")
	if err != nil {
		return nil, err
	}
	for _, row := range legacyRows {
		if len(row.Parts) != 1 {
			return nil, fmt.Errorf("unexpected quote key %v", row.Parts)
		}
		if _, ok := seen[storage.EntityKeyID(row.Parts)]; ok {
			continue
		}
		var item storage.Quote
		if err := json.Unmarshal(row.Value, &item); err != nil {
			return nil, err
		}
		if !seedEligible(storage.QuoteEffectiveAt(item.AsOf), sq, cutoff) {
			continue
		}
		obs, ok, err := quoteObservationFromStorage(row.Parts[0], item)
		if err != nil {
			return nil, err
		}
		if ok {
			result = append(result, obs)
		}
	}

	slices.SortFunc(result, func(a, b QuoteObservation) int {
		return strings.Compare(a.Symbol, b.Symbol)
	})
	return result, nil
}

func scenarioRecordFromEnvelope(id string, env storage.VersionedEnvelope[storage.ScenarioRevisionPayload]) (ScenarioRecord, error) {
	revInt, err := storage.ParseCanonicalRevision(env.Revision)
	if err != nil {
		return ScenarioRecord{}, err
	}
	plan, err := decodeStoredPlan(env.Payload.Input)
	if err != nil {
		return ScenarioRecord{}, err
	}
	header := storage.ScenarioHeader{
		Name:       env.Payload.Name,
		Revision:   revInt,
		CashSource: env.Payload.CashSource,
		ArchivedAt: env.Payload.ArchivedAt,
	}
	return ScenarioRecord{
		ScenarioInfo: scenarioInfo(id, header),
		Plan:         plan,
	}, nil
}

// ScenarioAsOf reconstructs one saved scenario and its plan as of query inside
// one read-only snapshot transaction.
func (h *Household) ScenarioAsOf(ctx context.Context, id string, query AsOfQuery) (ScenarioRecord, error) {
	if err := validScenarioID(id); err != nil {
		return ScenarioRecord{}, err
	}
	sq, cutoff, err := toStorageAsOfQuery(query)
	if err != nil {
		return ScenarioRecord{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (ScenarioRecord, error) {
		return scenarioAsOfTx(tx, id, sq, cutoff)
	})
}

func scenarioAsOfTx(tx household.Reader, id string, sq storage.AsOfQuery, cutoff *time.Time) (ScenarioRecord, error) {
	env, hasRows, err := storage.ReadAsOfChecked[storage.ScenarioRevisionPayload](tx, scenarioRevisionCollection, []string{id}, sq, 1, nil)
	if err != nil && !errors.Is(err, household.ErrNotFound) {
		return ScenarioRecord{}, err
	}
	if hasRows {
		if err != nil {
			return ScenarioRecord{}, err
		}
		if env.Status == storage.EnvelopeStatusTombstoned && len(env.Payload.Input) == 0 {
			return ScenarioRecord{}, household.ErrNotFound
		}
		return scenarioRecordFromEnvelope(id, env)
	}

	// Pre-v13 read-only fallback: synthesize seed revision without mutating store.
	header, err := storage.Get[storage.ScenarioHeader](tx, storage.K("scenario", id))
	if err != nil {
		return ScenarioRecord{}, err
	}
	if !seedEligible(storage.BackfillFallbackEffectiveAt, sq, cutoff) {
		return ScenarioRecord{}, household.ErrNotFound
	}
	s, err := storage.ReadWithHeader(tx, id, header)
	if err != nil {
		return ScenarioRecord{}, err
	}
	plan, err := decodeStoredPlan(s.Input)
	if err != nil {
		return ScenarioRecord{}, err
	}
	return ScenarioRecord{ScenarioInfo: scenarioInfo(id, header), Plan: plan}, nil
}

func scenariosAsOfTx(tx household.Reader, sq storage.AsOfQuery, cutoff *time.Time) ([]ScenarioRecord, error) {
	winners, seen, err := storage.ScanAsOfWithSeen[storage.ScenarioRevisionPayload](tx, scenarioRevisionCollection, nil, sq, 1, nil)
	if err != nil {
		return nil, err
	}
	out := make([]ScenarioRecord, 0, len(winners))
	for _, rec := range winners {
		if len(rec.EntityParts) != 1 {
			return nil, fmt.Errorf("unexpected scenario entity key %v", rec.EntityParts)
		}
		if rec.Envelope.Status == storage.EnvelopeStatusTombstoned && len(rec.Envelope.Payload.Input) == 0 {
			continue
		}
		sr, err := scenarioRecordFromEnvelope(rec.EntityParts[0], rec.Envelope)
		if err != nil {
			return nil, err
		}
		out = append(out, sr)
	}

	headers, err := storage.ScenarioHeaders(tx, true)
	if err != nil {
		return nil, err
	}
	for _, header := range headers {
		if _, ok := seen[storage.EntityKeyID([]string{header.ID})]; ok {
			continue
		}
		if !seedEligible(storage.BackfillFallbackEffectiveAt, sq, cutoff) {
			continue
		}
		s, err := storage.ReadWithHeader(tx, header.ID, header.ScenarioHeader)
		if err != nil {
			return nil, err
		}
		plan, err := decodeStoredPlan(s.Input)
		if err != nil {
			return nil, err
		}
		out = append(out, ScenarioRecord{
			ScenarioInfo: scenarioInfo(header.ID, header.ScenarioHeader),
			Plan:         plan,
		})
	}

	slices.SortFunc(out, func(a, b ScenarioRecord) int {
		return strings.Compare(a.Scenario, b.Scenario)
	})
	return out, nil
}

// EquityGrantsAsOf reconstructs saved equity grants matching filter as of query
// sorted by ascending grant ID inside one read-only snapshot transaction.
func (h *Household) EquityGrantsAsOf(ctx context.Context, query AsOfQuery, filter EquityGrantFilter) ([]EquityGrantRecord, error) {
	sq, cutoff, err := toStorageAsOfQuery(query)
	if err != nil {
		return nil, err
	}
	if filter.Kind != "" && !validEquityGrantKind(filter.Kind) {
		return nil, contractjson.At("kind", errors.New("kind filter must be rsu, iso, or espp"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]EquityGrantRecord, error) {
		return equityGrantsAsOfTx(tx, sq, cutoff, filter)
	})
}

func equityGrantsAsOfTx(tx household.Reader, sq storage.AsOfQuery, cutoff *time.Time, filter EquityGrantFilter) ([]EquityGrantRecord, error) {
	winners, seen, err := storage.ScanAsOfWithSeen[EquityGrant](tx, equityGrantRevisionCollection, nil, sq, 1, nil)
	if err != nil {
		return nil, err
	}
	out := make([]EquityGrantRecord, 0, len(winners))
	for _, rec := range winners {
		if len(rec.EntityParts) != 1 {
			return nil, fmt.Errorf("unexpected equity grant entity key %v", rec.EntityParts)
		}
		id := rec.EntityParts[0]
		if rec.Envelope.Status == storage.EnvelopeStatusTombstoned && rec.Envelope.Payload.ID == "" {
			continue
		}
		if rec.Envelope.Payload.ID != id {
			return nil, errors.New("invalid stored equity grant identity")
		}
		normalized, err := normalizeAndValidateEquityGrant(rec.Envelope.Payload)
		if err != nil {
			return nil, err
		}
		if filter.matches(normalized) {
			out = append(out, EquityGrantRecord{
				Grant:    normalized,
				Revision: Revision(rec.Envelope.Revision),
			})
		}
	}

	legacyRows, err := storage.Scan(tx, equityGrantCollection)
	if err != nil {
		return nil, err
	}
	for _, row := range legacyRows {
		if len(row.Parts) != 1 {
			return nil, fmt.Errorf("unexpected equity grant key %v", row.Parts)
		}
		if _, ok := seen[storage.EntityKeyID(row.Parts)]; ok {
			continue
		}
		var stored equityGrantStoredRecord
		if err := json.Unmarshal(row.Value, &stored); err != nil {
			return nil, err
		}
		decoded, err := stored.decode(row.Parts[0])
		if err != nil {
			return nil, err
		}
		if !seedEligible(decoded.Grant.GrantDate, sq, cutoff) {
			continue
		}
		if filter.matches(decoded.Grant) {
			out = append(out, decoded)
		}
	}

	slices.SortFunc(out, func(a, b EquityGrantRecord) int {
		return strings.Compare(a.Grant.ID, b.Grant.ID)
	})
	return out, nil
}

// RealEstatePropertiesAsOf reconstructs saved real estate properties matching
// filter as of query sorted by ascending property ID inside one read-only
// snapshot transaction.
func (h *Household) RealEstatePropertiesAsOf(ctx context.Context, query AsOfQuery, filter RealEstatePropertyFilter) ([]RealEstatePropertyRecord, error) {
	sq, cutoff, err := toStorageAsOfQuery(query)
	if err != nil {
		return nil, err
	}
	if filter.Kind != "" && !validRealEstateKind(filter.Kind) {
		return nil, contractjson.At("kind", errors.New("kind filter must be primary_residence, rental, or converted_residence"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]RealEstatePropertyRecord, error) {
		return realEstatePropertiesAsOfTx(tx, sq, cutoff, filter)
	})
}

func realEstatePropertiesAsOfTx(tx household.Reader, sq storage.AsOfQuery, cutoff *time.Time, filter RealEstatePropertyFilter) ([]RealEstatePropertyRecord, error) {
	winners, seen, err := storage.ScanAsOfWithSeen[RealEstateProperty](tx, realEstateRevisionCollection, nil, sq, 1, nil)
	if err != nil {
		return nil, err
	}
	out := make([]RealEstatePropertyRecord, 0, len(winners))
	for _, rec := range winners {
		if len(rec.EntityParts) != 1 {
			return nil, fmt.Errorf("unexpected real estate property entity key %v", rec.EntityParts)
		}
		id := rec.EntityParts[0]
		if rec.Envelope.Status == storage.EnvelopeStatusTombstoned && rec.Envelope.Payload.ID == "" {
			continue
		}
		if rec.Envelope.Payload.ID != id {
			return nil, errors.New("invalid stored real estate property identity")
		}
		normalized, err := normalizeAndValidateRealEstateProperty(rec.Envelope.Payload)
		if err != nil {
			return nil, err
		}
		if filter.matches(normalized) {
			out = append(out, RealEstatePropertyRecord{
				Property: normalized,
				Revision: Revision(rec.Envelope.Revision),
			})
		}
	}

	legacyRows, err := storage.Scan(tx, realEstateCollection)
	if err != nil {
		return nil, err
	}
	for _, row := range legacyRows {
		if len(row.Parts) != 1 {
			return nil, fmt.Errorf("unexpected real estate property key %v", row.Parts)
		}
		if _, ok := seen[storage.EntityKeyID(row.Parts)]; ok {
			continue
		}
		var stored realEstateStoredRecord
		if err := json.Unmarshal(row.Value, &stored); err != nil {
			return nil, err
		}
		decoded, err := stored.decode(row.Parts[0])
		if err != nil {
			return nil, err
		}
		if !seedEligible(decoded.Property.PurchaseDate, sq, cutoff) {
			continue
		}
		if filter.matches(decoded.Property) {
			out = append(out, decoded)
		}
	}

	slices.SortFunc(out, func(a, b RealEstatePropertyRecord) int {
		return strings.Compare(a.Property.ID, b.Property.ID)
	})
	return out, nil
}

// HSAReceiptsAsOf reconstructs saved HSA qualified medical expense receipts
// matching filter as of query sorted by ascending receipt ID inside one
// read-only snapshot transaction.
func (h *Household) HSAReceiptsAsOf(ctx context.Context, query AsOfQuery, filter HSAReceiptFilter) ([]HSAReceiptRecord, error) {
	sq, cutoff, err := toStorageAsOfQuery(query)
	if err != nil {
		return nil, err
	}
	if filter.HSAAccountID != "" && !inventoryLabel(filter.HSAAccountID) {
		return nil, contractjson.At("hsaAccountId", errors.New("supply a nonempty HSA account ID without surrounding whitespace or control characters"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]HSAReceiptRecord, error) {
		return hsaReceiptsAsOfTx(tx, sq, cutoff, filter)
	})
}

func hsaReceiptsAsOfTx(tx household.Reader, sq storage.AsOfQuery, cutoff *time.Time, filter HSAReceiptFilter) ([]HSAReceiptRecord, error) {
	winners, seen, err := storage.ScanAsOfWithSeen[HSAReceipt](tx, hsaReceiptRevisionCollection, nil, sq, 1, nil)
	if err != nil {
		return nil, err
	}
	out := make([]HSAReceiptRecord, 0, len(winners))
	for _, rec := range winners {
		if len(rec.EntityParts) != 1 {
			return nil, fmt.Errorf("unexpected HSA receipt entity key %v", rec.EntityParts)
		}
		id := rec.EntityParts[0]
		if rec.Envelope.Status == storage.EnvelopeStatusTombstoned && rec.Envelope.Payload.ID == "" {
			continue
		}
		if rec.Envelope.Payload.ID != id {
			return nil, errors.New("invalid stored HSA receipt identity")
		}
		normalized, unreimbursed, err := normalizeAndValidateHSAReceipt(rec.Envelope.Payload)
		if err != nil {
			return nil, err
		}
		record := HSAReceiptRecord{
			Receipt:            normalized,
			Revision:           Revision(rec.Envelope.Revision),
			UnreimbursedAmount: unreimbursed,
		}
		if filter.matches(record) {
			out = append(out, record)
		}
	}

	legacyRows, err := storage.Scan(tx, hsaReceiptCollection)
	if err != nil {
		return nil, err
	}
	for _, row := range legacyRows {
		if len(row.Parts) != 1 {
			return nil, fmt.Errorf("unexpected HSA receipt key %v", row.Parts)
		}
		if _, ok := seen[storage.EntityKeyID(row.Parts)]; ok {
			continue
		}
		var stored hsaReceiptStoredRecord
		if err := json.Unmarshal(row.Value, &stored); err != nil {
			return nil, err
		}
		decoded, err := stored.decode(row.Parts[0])
		if err != nil {
			return nil, err
		}
		if !seedEligible(decoded.Receipt.ServiceDate, sq, cutoff) {
			continue
		}
		if filter.matches(decoded) {
			out = append(out, decoded)
		}
	}

	slices.SortFunc(out, func(a, b HSAReceiptRecord) int {
		return strings.Compare(a.Receipt.ID, b.Receipt.ID)
	})
	return out, nil
}

// ReportingCurrencyAsOf reconstructs the household reporting currency as of
// query inside one read-only snapshot transaction, defaulting to "USD" when no
// reporting currency setting was effective or recorded as of query.
func (h *Household) ReportingCurrencyAsOf(ctx context.Context, query AsOfQuery) (string, error) {
	sq, cutoff, err := toStorageAsOfQuery(query)
	if err != nil {
		return "", err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (string, error) {
		return reportingCurrencyAsOfTx(tx, sq, cutoff)
	})
}

func reportingCurrencyAsOfTx(tx household.Reader, sq storage.AsOfQuery, cutoff *time.Time) (string, error) {
	env, hasRows, err := storage.ReadAsOfChecked[ReportingCurrency](tx, currencyRevisionCollection, []string{"settings", "reporting"}, sq, 1, nil)
	if err != nil && !errors.Is(err, household.ErrNotFound) {
		return "", err
	}
	if hasRows {
		if err != nil || env.Status == storage.EnvelopeStatusTombstoned || env.Payload.Currency == "" {
			return "USD", nil
		}
		return env.Payload.Currency, nil
	}

	// Pre-v13 read-only fallback: synthesize seed revision without mutating store.
	b, err := tx.Get(currencyKey("settings", "reporting"))
	if errors.Is(err, household.ErrNotFound) {
		return "USD", nil
	}
	if err != nil {
		return "", err
	}
	if !seedEligible(storage.BackfillFallbackEffectiveAt, sq, cutoff) {
		return "USD", nil
	}
	var q ReportingCurrency
	if err := decodeCurrencyRecord(b, &q); err != nil {
		return "", err
	}
	if q.Currency == "" {
		return "USD", nil
	}
	return q.Currency, nil
}

func investmentAccountsAsOfTx(tx household.Reader, sq storage.AsOfQuery, cutoff *time.Time) ([]InvestmentAccountDetail, error) {
	if cutoff != nil && storage.BackfillRecordedTime.After(*cutoff) {
		return []InvestmentAccountDetail{}, nil
	}
	out := []InvestmentAccountDetail{}
	err := scanInvestmentAccounts(tx, func(d InvestmentAccountDetail) error {
		revisions, err := readValuations(tx, d.Account.ID)
		if err != nil {
			return err
		}
		selected, found := valuationAsOf(revisions, sq.EffectiveDate)
		if !found {
			return nil
		}
		out = append(out, selected)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b InvestmentAccountDetail) int {
		return strings.Compare(a.Account.ID, b.Account.ID)
	})
	return out, nil
}

// HouseholdSnapshotAsOf reconstructs quotes, scenarios, equity grants, real
// estate properties, HSA receipts, reporting currency, and v1/valuation
// investment accounts as of query in one consistent read-only snapshot transaction.
func (h *Household) HouseholdSnapshotAsOf(ctx context.Context, query AsOfQuery) (HouseholdAsOfSnapshot, error) {
	sq, cutoff, err := toStorageAsOfQuery(query)
	if err != nil {
		return HouseholdAsOfSnapshot{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (HouseholdAsOfSnapshot, error) {
		currency, err := reportingCurrencyAsOfTx(tx, sq, cutoff)
		if err != nil {
			return HouseholdAsOfSnapshot{}, err
		}
		quoteList, err := quotesAsOfTx(tx, sq, cutoff, nil)
		if err != nil {
			return HouseholdAsOfSnapshot{}, err
		}
		scenarios, err := scenariosAsOfTx(tx, sq, cutoff)
		if err != nil {
			return HouseholdAsOfSnapshot{}, err
		}
		grants, err := equityGrantsAsOfTx(tx, sq, cutoff, EquityGrantFilter{IncludeArchived: true})
		if err != nil {
			return HouseholdAsOfSnapshot{}, err
		}
		properties, err := realEstatePropertiesAsOfTx(tx, sq, cutoff, RealEstatePropertyFilter{IncludeArchived: true})
		if err != nil {
			return HouseholdAsOfSnapshot{}, err
		}
		receipts, err := hsaReceiptsAsOfTx(tx, sq, cutoff, HSAReceiptFilter{IncludeArchived: true})
		if err != nil {
			return HouseholdAsOfSnapshot{}, err
		}
		accounts, err := investmentAccountsAsOfTx(tx, sq, cutoff)
		if err != nil {
			return HouseholdAsOfSnapshot{}, err
		}
		return HouseholdAsOfSnapshot{
			Query:                normalizedAsOfQuery(sq),
			ReportingCurrency:    currency,
			Quotes:               quoteList,
			Scenarios:            scenarios,
			EquityGrants:         grants,
			RealEstateProperties: properties,
			HSAReceipts:          receipts,
			InvestmentAccounts:   accounts,
		}, nil
	})
}
