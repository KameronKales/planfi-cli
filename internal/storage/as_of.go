package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// BackfillRecordedTime is the parsed UTC instant of BackfillRecordedAt
// ("1970-01-01T00:00:00Z") used for pre-v13 seed revisions.
var BackfillRecordedTime = time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)

// AsOfQuery specifies bi-temporal coordinates for a historical snapshot read.
// EffectiveDate is a required strict civil calendar date (YYYY-MM-DD).
// RecordedCutoff is an optional non-zero UTC instant bounding knowledge time.
// When IncludeTombstoned is false (default), entities whose winning revision
// has status "tombstoned" are treated as absent.
type AsOfQuery struct {
	EffectiveDate     string     `json:"effectiveDate"`
	RecordedCutoff    *time.Time `json:"recordedCutoff,omitempty"`
	IncludeTombstoned bool       `json:"includeTombstoned,omitempty"`
}

// AsOfRecord pairs an entity's logical key parts with its winning versioned envelope.
type AsOfRecord[T any] struct {
	EntityParts []string             `json:"entityParts"`
	Envelope    VersionedEnvelope[T] `json:"envelope"`
}

// ValidateAsOfQuery strictly validates query.EffectiveDate (YYYY-MM-DD) and
// optional query.RecordedCutoff (non-zero UTC instant with year in [1, 9999]).
// Invalid inputs return an error matching contractjson.ErrInvalidInput.
func ValidateAsOfQuery(query AsOfQuery) (*time.Time, error) {
	if err := ValidateEffectiveAt(query.EffectiveDate); err != nil {
		return nil, contractjson.At("effectiveDate", err)
	}
	if query.RecordedCutoff == nil {
		return nil, nil
	}
	if query.RecordedCutoff.IsZero() {
		return nil, contractjson.At("recordedCutoff", errors.New("recordedCutoff must be a non-zero timestamp"))
	}
	utc := query.RecordedCutoff.UTC()
	if utc.Year() < 1 || utc.Year() > 9999 {
		return nil, contractjson.At("recordedCutoff", fmt.Errorf("recordedCutoff year %d must be in [1, 9999]", utc.Year()))
	}
	return &utc, nil
}

// EntityKeyID returns a canonical delimiter-safe identifier for logical entity key parts.
func EntityKeyID(parts []string) string {
	return entityKeyID(parts)
}

type evaluatedRevision struct {
	rev         int64
	effectiveAt string
	recordedAt  time.Time
	status      EnvelopeStatus
	rawEnvelope string
}

func (e evaluatedRevision) eligible(effectiveDate string, cutoff *time.Time) bool {
	if e.effectiveAt > effectiveDate {
		return false
	}
	if cutoff != nil && e.recordedAt.After(*cutoff) {
		return false
	}
	return true
}

func (e evaluatedRevision) beats(other evaluatedRevision) bool {
	if e.effectiveAt != other.effectiveAt {
		return e.effectiveAt > other.effectiveAt
	}
	return e.rev > other.rev
}

func evalRevisionRow(revCollection string, row household.Record, targetVersion int) (evaluatedRevision, error) {
	if len(row.Parts) < 2 {
		return evaluatedRevision{}, fmt.Errorf("unexpected revision key shape in %q: got %d parts, want >= 2", revCollection, len(row.Parts))
	}
	revKeyPart := row.Parts[len(row.Parts)-1]
	keyRev, err := ParseRevisionKey(revKeyPart)
	if err != nil {
		return evaluatedRevision{}, fmt.Errorf("invalid revision key in %q %v: %w", revCollection, row.Parts, err)
	}

	var rec RevisionRecord
	if err := json.Unmarshal(row.Value, &rec); err != nil {
		return evaluatedRevision{}, fmt.Errorf("decode revision record in %q %v: %w", revCollection, row.Parts, err)
	}
	if rec.Revision != keyRev {
		return evaluatedRevision{}, fmt.Errorf("revision mismatch in %q %v: key=%d record=%d", revCollection, row.Parts, keyRev, rec.Revision)
	}
	rawBytes := []byte(rec.Envelope)
	if !utf8.Valid(rawBytes) {
		return evaluatedRevision{}, fmt.Errorf("invalid UTF-8 envelope in %q %v", revCollection, row.Parts)
	}

	hdr, _, _, hasSchemaVersion, err := decodeRawEnvelope(rawBytes)
	if err != nil {
		return evaluatedRevision{}, fmt.Errorf("decode envelope header in %q %v: %w", revCollection, row.Parts, err)
	}
	if !hasSchemaVersion || hdr.SchemaVersion < 1 {
		return evaluatedRevision{}, fmt.Errorf("invalid record schema version %d in %q %v", hdr.SchemaVersion, revCollection, row.Parts)
	}
	if hdr.SchemaVersion > targetVersion {
		return evaluatedRevision{}, fmt.Errorf("%w: record schemaVersion %d exceeds supported version %d", ErrUnsupportedSchemaVersion, hdr.SchemaVersion, targetVersion)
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
		return evaluatedRevision{}, fmt.Errorf("invalid envelope metadata in %q %v: %w", revCollection, row.Parts, err)
	}
	envRev, err := ParseCanonicalRevision(hdr.Revision)
	if err != nil {
		return evaluatedRevision{}, err
	}
	if envRev != keyRev {
		return evaluatedRevision{}, fmt.Errorf("envelope revision mismatch in %q %v: key=%d envelope=%d", revCollection, row.Parts, keyRev, envRev)
	}
	recordedUTC, err := ValidateRecordedAt(hdr.RecordedAt)
	if err != nil {
		return evaluatedRevision{}, err
	}

	return evaluatedRevision{
		rev:         keyRev,
		effectiveAt: hdr.EffectiveAt,
		recordedAt:  recordedUTC,
		status:      hdr.Status,
		rawEnvelope: rec.Envelope,
	}, nil
}

func walkCollection(r household.Reader, collection string, prefix []string, visit func(household.Record) error) error {
	opts := household.ScanOptions{
		Prefix: cloneStrings(prefix),
		Limit:  128,
	}
	for {
		rows, err := r.Scan(collection, opts)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err := visit(row); err != nil {
				return err
			}
		}
		if len(rows) < opts.Limit {
			return nil
		}
		opts.After = rows[len(rows)-1].Parts
	}
}

// ReadAsOf returns the deterministic winning VersionedEnvelope[T] for entityParts
// in revCollection as of query.
//
// Eligibility requires effectiveAt <= query.EffectiveDate (inclusive) and, when
// query.RecordedCutoff is set, recordedAt <= query.RecordedCutoff.UTC() (inclusive).
// Among eligible revisions, the highest (effectiveAt, revision) tuple wins.
// If any evaluated revision has schemaVersion > targetVersion, ReadAsOf fails closed
// with ErrUnsupportedSchemaVersion. If no revision is eligible or the winning revision
// is tombstoned (and !query.IncludeTombstoned), ReadAsOf returns household.ErrNotFound.
func ReadAsOf[T any](
	tx household.Reader,
	revCollection string,
	entityParts []string,
	query AsOfQuery,
	targetVersion int,
	upcasters map[int]UpcasterFunc,
) (VersionedEnvelope[T], error) {
	env, _, err := ReadAsOfChecked[T](tx, revCollection, entityParts, query, targetVersion, upcasters)
	return env, err
}

// ReadAsOfChecked behaves like ReadAsOf and additionally reports whether
// revCollection contained at least one persisted revision row for entityParts.
// Callers implementing pre-v13 read-only fallback use hasRows == false to
// distinguish unseeded legacy stores from post-v13 entities that were not yet
// effective or were tombstoned as of query.
func ReadAsOfChecked[T any](
	tx household.Reader,
	revCollection string,
	entityParts []string,
	query AsOfQuery,
	targetVersion int,
	upcasters map[int]UpcasterFunc,
) (VersionedEnvelope[T], bool, error) {
	var zero VersionedEnvelope[T]
	if tx == nil {
		return zero, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	if revCollection == "" {
		return zero, false, contractjson.Invalid(errors.New("revision collection is required"))
	}
	if len(entityParts) == 0 {
		return zero, false, contractjson.Invalid(errors.New("entity key parts are required"))
	}
	if err := household.ValidateScan(revCollection, household.ScanOptions{Prefix: entityParts}); err != nil {
		return zero, false, contractjson.Invalid(err)
	}
	if targetVersion < 1 {
		return zero, false, contractjson.Invalid(fmt.Errorf("invalid target schema version %d", targetVersion))
	}
	cutoff, err := ValidateAsOfQuery(query)
	if err != nil {
		return zero, false, err
	}

	var (
		hasRows   bool
		hasWinner bool
		winner    evaluatedRevision
	)
	wantParts := len(entityParts) + 1
	err = walkCollection(tx, revCollection, entityParts, func(row household.Record) error {
		if len(row.Parts) != wantParts {
			return fmt.Errorf("unexpected revision key shape in %q: got %d parts, want %d", revCollection, len(row.Parts), wantParts)
		}
		ev, err := evalRevisionRow(revCollection, row, targetVersion)
		if err != nil {
			return err
		}
		hasRows = true
		if ev.eligible(query.EffectiveDate, cutoff) && (!hasWinner || ev.beats(winner)) {
			winner = ev
			hasWinner = true
		}
		return nil
	})
	if err != nil {
		return zero, hasRows, err
	}
	if !hasWinner {
		return zero, hasRows, household.ErrNotFound
	}
	if winner.status == EnvelopeStatusTombstoned && !query.IncludeTombstoned {
		return zero, hasRows, household.ErrNotFound
	}
	env, err := DecodeVersioned[T]([]byte(winner.rawEnvelope), targetVersion, upcasters)
	if err != nil {
		return zero, hasRows, err
	}
	return env, hasRows, nil
}

// ScanAsOf returns the deterministic winning AsOfRecord[T] for every entity in
// revCollection matching prefix as of query, ordered by ascending EntityParts.
//
// Eligibility, highest (effectiveAt, revision) winner selection, tombstone exclusion,
// and fail-closed ErrUnsupportedSchemaVersion checks match ReadAsOf.
func ScanAsOf[T any](
	tx household.Reader,
	revCollection string,
	prefix []string,
	query AsOfQuery,
	targetVersion int,
	upcasters map[int]UpcasterFunc,
) ([]AsOfRecord[T], error) {
	records, _, err := ScanAsOfWithSeen[T](tx, revCollection, prefix, query, targetVersion, upcasters)
	return records, err
}

// ScanAsOfWithSeen behaves like ScanAsOf and additionally returns the set of
// canonical entity key IDs (via EntityKeyID) that had at least one persisted
// revision row in revCollection under prefix, enabling O(N) pre-v13 read-only fallback.
func ScanAsOfWithSeen[T any](
	tx household.Reader,
	revCollection string,
	prefix []string,
	query AsOfQuery,
	targetVersion int,
	upcasters map[int]UpcasterFunc,
) ([]AsOfRecord[T], map[string]struct{}, error) {
	if tx == nil {
		return nil, nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if revCollection == "" {
		return nil, nil, contractjson.Invalid(errors.New("revision collection is required"))
	}
	if err := household.ValidateScan(revCollection, household.ScanOptions{Prefix: prefix}); err != nil {
		return nil, nil, contractjson.Invalid(err)
	}
	if targetVersion < 1 {
		return nil, nil, contractjson.Invalid(fmt.Errorf("invalid target schema version %d", targetVersion))
	}
	cutoff, err := ValidateAsOfQuery(query)
	if err != nil {
		return nil, nil, err
	}

	type entityWinner struct {
		parts     []string
		hasWinner bool
		winner    evaluatedRevision
	}

	seen := map[string]struct{}{}
	byID := map[string]*entityWinner{}
	order := make([]*entityWinner, 0)

	err = walkCollection(tx, revCollection, prefix, func(row household.Record) error {
		if len(row.Parts) < 2 || len(row.Parts) <= len(prefix) {
			return fmt.Errorf("unexpected revision key shape in %q: got %d parts for prefix length %d", revCollection, len(row.Parts), len(prefix))
		}
		ev, err := evalRevisionRow(revCollection, row, targetVersion)
		if err != nil {
			return err
		}
		entityParts := row.Parts[:len(row.Parts)-1]
		id := entityKeyID(entityParts)
		seen[id] = struct{}{}

		slot := byID[id]
		if slot == nil {
			slot = &entityWinner{parts: cloneStrings(entityParts)}
			byID[id] = slot
			order = append(order, slot)
		}
		if ev.eligible(query.EffectiveDate, cutoff) && (!slot.hasWinner || ev.beats(slot.winner)) {
			slot.winner = ev
			slot.hasWinner = true
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	slices.SortFunc(order, func(a, b *entityWinner) int {
		return slices.Compare(a.parts, b.parts)
	})

	out := make([]AsOfRecord[T], 0, len(order))
	for _, slot := range order {
		if !slot.hasWinner {
			continue
		}
		if slot.winner.status == EnvelopeStatusTombstoned && !query.IncludeTombstoned {
			continue
		}
		env, err := DecodeVersioned[T]([]byte(slot.winner.rawEnvelope), targetVersion, upcasters)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, AsOfRecord[T]{
			EntityParts: slot.parts,
			Envelope:    env,
		})
	}
	return out, seen, nil
}
