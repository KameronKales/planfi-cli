package planning

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// Revision is an opaque optimistic-concurrency or content-provenance token.
// On the JSON wire it always serializes as a canonical string (never an integer).
// During the pre-v1.0.0 transition, UnmarshalJSON also accepts legacy non-negative
// JSON integer literals (0 -> "", 1..math.MaxInt64 -> base-10 string) while
// rejecting negative integers, fractional numbers, out-of-range integers,
// booleans, null (on non-pointer fields), arrays, and objects with ErrInvalidInput.
type Revision string

// RevisionFromInt64 converts an internal non-negative counter into its canonical
// wire Revision token. Non-positive values map to the empty Revision "".
func RevisionFromInt64(n int64) Revision {
	if n <= 0 {
		return ""
	}
	return Revision(strconv.FormatInt(n, 10))
}

// String returns the raw revision token string.
func (r Revision) String() string { return string(r) }

// IsEmpty reports whether the revision token is empty.
func (r Revision) IsEmpty() bool { return r == "" }

// MarshalJSON always emits a canonical JSON string.
func (r Revision) MarshalJSON() ([]byte, error) {
	return json.Marshal(string(r))
}

// UnmarshalJSON decodes any JSON string or pre-v1.0.0 legacy non-negative JSON
// integer literal (0 -> "", 1..math.MaxInt64 -> base-10 string). Negative
// numbers, fractional or scientific numbers, integers exceeding math.MaxInt64,
// booleans, null (for non-pointer fields), arrays, and objects are rejected
// with ErrInvalidInput.
func (r *Revision) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 {
		return contractjson.Invalid(errors.New("revision must be a JSON string or non-negative integer"))
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return contractjson.Invalid(fmt.Errorf("invalid revision string: %w", err))
		}
		*r = Revision(s)
		return nil
	case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		if len(trimmed) > 1 && trimmed[0] == '0' {
			return contractjson.Invalid(errors.New("revision integer must not have leading zeros"))
		}
		for _, b := range trimmed {
			if b < '0' || b > '9' {
				return contractjson.Invalid(errors.New("revision number must be a non-negative integer without fractional or exponent parts"))
			}
		}
		n, err := strconv.ParseInt(string(trimmed), 10, 64)
		if err != nil {
			return contractjson.Invalid(errors.New("revision integer must be between 0 and 9223372036854775807"))
		}
		*r = RevisionFromInt64(n)
		return nil
	default:
		return contractjson.Invalid(errors.New("revision must be a JSON string or non-negative integer"))
	}
}

// parseCanonicalCounterRevision parses a canonical positive base-10 counter revision.
// Non-canonical strings (empty, "0", leading zeros, negative, non-numeric, overflow)
// return 0.
func parseCanonicalCounterRevision(rev Revision) int64 {
	n, err := strconv.ParseInt(string(rev), 10, 64)
	if err != nil || n <= 0 || RevisionFromInt64(n) != rev {
		return 0
	}
	return n
}

// expectedRevisionsToInt64 validates a map of expected counter revisions and bridges
// them to legacy int64 callers until InventoryForecastRequest.ExpectedRevisions is migrated.
// Non-canonical opaque tokens map to math.MaxInt64 so downstream equality checks fail with
// ErrRevisionConflict rather than silently matching.
func expectedRevisionsToInt64(expected map[string]Revision) (map[string]int64, error) {
	if err := validateExpectedRevisions("expectedRevisions", expected); err != nil {
		return nil, err
	}
	if len(expected) == 0 {
		return nil, nil
	}
	out := make(map[string]int64, len(expected))
	for id, rev := range expected {
		if n := parseCanonicalCounterRevision(rev); n > 0 {
			out[id] = n
		} else {
			out[id] = math.MaxInt64
		}
	}
	return out, nil
}

// validateCreateOrEditCounterRevision validates a revision token for counter-backed
// create-or-edit operations. Empty "" (from omitted field, "", or legacy JSON 0)
// means create; literal string "0" is rejected with ErrInvalidInput at /<field>;
// any other non-empty token is accepted for later comparison against storage.
func validateCreateOrEditCounterRevision(field string, rev Revision) error {
	if rev == "0" {
		return contractjson.At(field, errors.New("revision must be omitted or empty to create, or a positive observed revision to edit"))
	}
	return nil
}

// checkCreateOrEditCounterRevision checks expected against a stored counter
// (0 when the record does not yet exist, >= 1 when it exists) and returns the
// next counter revision. Literal "0" fails with ErrInvalidInput at /<field>;
// any mismatch (including duplicate create when current > 0 or non-matching
// opaque token) fails with ErrRevisionConflict.
func checkCreateOrEditCounterRevision(field string, expected Revision, current int64) (int64, error) {
	if err := validateCreateOrEditCounterRevision(field, expected); err != nil {
		return 0, err
	}
	if current < 0 {
		return 0, errors.New("invalid stored revision counter")
	}
	if expected != RevisionFromInt64(current) {
		return 0, ErrRevisionConflict
	}
	if current == math.MaxInt64 {
		return 0, contractjson.At(field, errors.New("revision exceeds maximum counter value"))
	}
	return current + 1, nil
}

// validateRequiredCounterRevision validates a revision token for counter-backed
// operations that require an existing record. Empty "" and literal "0" fail
// with ErrInvalidInput at /<field>.
func validateRequiredCounterRevision(field string, rev Revision) error {
	if rev == "" || rev == "0" {
		return contractjson.At(field, errors.New("supply the observed revision"))
	}
	return nil
}

// checkRequiredCounterRevision checks expected against a stored positive counter
// and returns the next counter revision. Empty "" or literal "0" fails with
// ErrInvalidInput at /<field>; any non-matching token fails with ErrRevisionConflict.
func checkRequiredCounterRevision(field string, expected Revision, current int64) (int64, error) {
	if err := validateRequiredCounterRevision(field, expected); err != nil {
		return 0, err
	}
	if current <= 0 {
		return 0, errors.New("invalid stored revision counter")
	}
	if expected != RevisionFromInt64(current) {
		return 0, ErrRevisionConflict
	}
	if current == math.MaxInt64 {
		return 0, contractjson.At(field, errors.New("revision exceeds maximum counter value"))
	}
	return current + 1, nil
}

// validateEmptyRevision rejects any non-empty revision token for read/status
// actions that disallow a concurrency token.
func validateEmptyRevision(field string, rev Revision) error {
	if rev != "" {
		return contractjson.At(field, errors.New("revision must be omitted or empty for this action"))
	}
	return nil
}

// validateExpectedRevisions checks every entry in an expected-revisions map in
// deterministic key order, rejecting empty "" and literal "0" values with
// ErrInvalidInput at /<field>/<id>.
func validateExpectedRevisions(field string, expected map[string]Revision) error {
	if len(expected) == 0 {
		return nil
	}
	keys := make([]string, 0, len(expected))
	for id := range expected {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	for _, id := range keys {
		if err := validateRequiredCounterRevision(id, expected[id]); err != nil {
			return contractjson.At(field, err)
		}
	}
	return nil
}

// checkExpectedRevision validates and compares expected[id] (when present) against
// the stored positive counter current. Empty "" or literal "0" fails with
// ErrInvalidInput at /<field>/<id>; a non-matching token fails with
// ErrRevisionConflict located at /<field>/<id>.
func checkExpectedRevision(field, id string, expected map[string]Revision, current int64) error {
	want, ok := expected[id]
	if !ok {
		return nil
	}
	if err := validateRequiredCounterRevision(id, want); err != nil {
		return contractjson.At(field, err)
	}
	if current <= 0 {
		return errors.New("invalid stored revision counter")
	}
	if want != RevisionFromInt64(current) {
		return &locatedError{
			pointer: "/" + contractjson.Escape(field) + "/" + contractjson.Escape(id),
			cause:   fmt.Errorf("%w: %q is at revision %s", ErrRevisionConflict, id, RevisionFromInt64(current)),
		}
	}
	return nil
}
