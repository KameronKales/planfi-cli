package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	standingAuthMaxGrantIDBytes        = 64
	standingAuthMaxUsageIDBytes        = 96
	standingAuthMaxTitleBytes          = 200
	standingAuthMaxActorIDBytes        = 128
	standingAuthMaxDomainBytes         = 64
	standingAuthMaxProhibitedBytes     = 128
	standingAuthMaxRevocationBytes     = 512
	standingAuthMaxOpNameBytes         = 128
	standingAuthMaxIdempotencyKeyBytes = 128
	standingAuthMaxTargetRefBytes      = 256
	standingAuthMinAuthorityRank       = 1
	standingAuthMaxAuthorityRank       = 1000
	standingAuthMinApprovedBy          = 1
	standingAuthMaxApprovedBy          = 10
)

var (
	standingAuthAllowedFields = map[string]struct{}{
		"id":                {},
		"title":             {},
		"limits":            {},
		"authorizedActors":  {},
		"permittedDomains":  {},
		"permittedAccounts": {},
		"requiredEvidence":  {},
		"cumulativePeriod":  {},
		"effectiveFrom":     {},
		"expiresAt":         {},
		"revokedAt":         {},
		"revokedBy":         {},
		"revocationReason":  {},
		"prohibitedActions": {},
		"approvedBy":        {},
		"snapshotDigest":    {},
	}

	standingAuthClassLimitAllowedFields = map[string]struct{}{
		"single":     {},
		"cumulative": {},
	}

	standingAuthEvidenceAllowedFields = map[string]struct{}{
		"requireSourceDocId":            {},
		"requireCompletenessCloseReady": {},
		"requireVerifiedEvidenceRefs":   {},
		"minAuthorityRank":              {},
		"requiredSourceDomains":         {},
	}

	standingAuthUsageAllowedFields = map[string]struct{}{
		"id":             {},
		"grantId":        {},
		"grantRevision":  {},
		"periodKey":      {},
		"actorId":        {},
		"operationClass": {},
		"operationName":  {},
		"idempotencyKey": {},
		"absImpact":      {},
		"evidenceDigest": {},
		"targetRefs":     {},
		"recordedAsOf":   {},
	}

	// Permanent prohibited action probes required as a subset of every
	// StandingAuthorization.prohibitedActions (ADR-0007 INV-0007-02 / INV-0007-04).
	standingAuthPermanentProhibitedActions = []string{
		"external_money_movement",
		"institution_beneficiary_change",
		"legal_arrangement_change",
		"mutate_beneficiaries",
		"mutate_close_policy",
		"mutate_estate_instrument",
		"mutate_household_entity",
		"mutate_household_mandate",
		"mutate_ownership_edge",
		"mutate_standing_authorization",
		"mutate_strategic_plan",
		"securities_trade_execution",
	}
)

// Reject malformed ledger keys before generic history checks can include
// the rejected key components in a structured issue or error.
func validStandingAuthKey(name string, parts []string, expectedParts int) bool {
	switch name {
	case "standingauthorization", "standingauthorizationrev":
		if len(parts) != expectedParts || !isValidStandingAuthGrantID(parts[0]) {
			return false
		}
	case "standingauthusage", "standingauthusagerev":
		if len(parts) != expectedParts || !isValidStandingAuthUsageID(parts[0]) {
			return false
		}
	default:
		return true
	}
	if expectedParts == 2 {
		_, err := ParseRevisionKey(parts[1])
		return err == nil
	}
	return true
}

func isValidStandingAuthGrantID(id string) bool {
	if !isValidC6RecordID(id) || len(id) > standingAuthMaxGrantIDBytes {
		return false
	}
	_, bad := DetectStoredCredentialMaterial(id)
	return !bad
}

func isValidStandingAuthUsageID(id string) bool {
	if len(id) == 0 || len(id) > standingAuthMaxUsageIDBytes || !isASCIIAlnum(id[0]) {
		return false
	}
	for i := 1; i < len(id); i++ {
		b := id[i]
		if !isASCIIAlnum(b) && b != '.' && b != '_' && b != ':' && b != '-' {
			return false
		}
	}
	_, bad := DetectStoredCredentialMaterial(id)
	return !bad
}

func isValidStandingAuthActorID(id string) bool {
	if len(id) == 0 || len(id) > standingAuthMaxActorIDBytes {
		return false
	}
	for i := 0; i < len(id); i++ {
		b := id[i]
		if b < 0x21 || b > 0x7e {
			return false
		}
	}
	_, bad := DetectStoredCredentialMaterial(id)
	return !bad
}

func isValidStandingAuthToken(s string, maxBytes int) bool {
	if len(s) == 0 || len(s) > maxBytes || !isASCIIAlnum(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		b := s[i]
		if !isASCIIAlnum(b) && b != '.' && b != '_' && b != ':' && b != '-' {
			return false
		}
	}
	_, bad := DetectStoredCredentialMaterial(s)
	return !bad
}

func isValidStandingAuthClass(class string) (impactRequired bool, ok bool) {
	switch class {
	case "statement_ingestion", "quote_update", "transfer_pairing", "immaterial_restatement":
		return true, true
	case "monthly_close", "merchant_rule_application", "reconciliation_exception_sync", "routine_proposal_commit":
		return false, true
	default:
		return false, false
	}
}

func isValidStandingAuthCumulativePeriod(period string) bool {
	switch period {
	case "monthly", "quarterly", "annual":
		return true
	default:
		return false
	}
}

func isValidStandingAuthPeriodKey(key string) bool {
	switch len(key) {
	case 4:
		year, err := parseExact4DigitYear(key)
		return err == nil && year >= 1 && year <= 9999
	case 7:
		year, err := parseExact4DigitYear(key[:4])
		if err != nil || year < 1 || year > 9999 || key[4] != '-' {
			return false
		}
		if key[5] == 'Q' {
			return key[6] >= '1' && key[6] <= '4'
		}
		if key[5] < '0' || key[5] > '9' || key[6] < '0' || key[6] > '9' {
			return false
		}
		month, err := strconv.Atoi(key[5:7])
		return err == nil && month >= 1 && month <= 12
	default:
		return false
	}
}

func parseExact4DigitYear(s string) (int, error) {
	if len(s) != 4 {
		return 0, errors.New("year must be 4 digits")
	}
	for i := 0; i < 4; i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("year must contain only ASCII digits")
		}
	}
	return strconv.Atoi(s)
}

// Grant history precedes usage in the canonical collection order. Retain
// just the period of each active revision, including superseded revisions.
type standingAuthGrantRevision struct{ id, revision string }
type standingAuthGrantPeriods map[standingAuthGrantRevision]string

func (periods standingAuthGrantPeriods) validateRevision(name, receipt string, parts []string, rev validatedRevision) []IntegrityIssue {
	issue := func(code, field, message string) []IntegrityIssue {
		return []IntegrityIssue{{Code: code, Collection: receipt, Key: parts, Field: field, Message: message}}
	}
	if rev.schemaVersion > 1 {
		return issue("invalid_json", "envelope_json", fmt.Sprintf("%s has unsupported schemaVersion %d (max supported 1)", receipt, rev.schemaVersion))
	}
	if name == "standingauthorizationrev" {
		if rev.status != EnvelopeStatusActive {
			return nil
		}
		if issues := validateStandingAuthorizationPayload(receipt, parts, rev.rawPayload); len(issues) > 0 {
			return issues
		}
		var grant struct {
			CumulativePeriod string `json:"cumulativePeriod"`
		}
		if err := json.Unmarshal(rev.rawPayload, &grant); err != nil {
			return issue("invalid_json", "cumulativePeriod", "invalid grant cumulative period")
		}
		periods[standingAuthGrantRevision{parts[0], strconv.FormatInt(rev.rev, 10)}] = grant.CumulativePeriod
		return nil
	}
	if rev.rev != 1 || rev.status != EnvelopeStatusActive {
		return issue("invalid_json", "envelope_json", "usage receipt must be an active revision 1")
	}
	if issues := validateStandingAuthUsagePayload(receipt, parts, rev.rawPayload); len(issues) > 0 {
		return issues
	}
	var usage struct {
		GrantID       string `json:"grantId"`
		GrantRevision string `json:"grantRevision"`
		RecordedAsOf  string `json:"recordedAsOf"`
		PeriodKey     string `json:"periodKey"`
	}
	if err := json.Unmarshal(rev.rawPayload, &usage); err != nil {
		return issue("invalid_json", "envelope_json", "invalid usage receipt")
	}
	period, ok := periods[standingAuthGrantRevision{usage.GrantID, usage.GrantRevision}]
	if !ok {
		return issue("orphan_reference", "grantRevision", "usage receipt references a missing active grant revision")
	}
	date, err := time.Parse(time.DateOnly, usage.RecordedAsOf)
	if err != nil {
		return issue("invalid_json", "recordedAsOf", "invalid receipt date")
	}
	var key string
	switch period {
	case "monthly":
		key = date.Format("2006-01")
	case "quarterly":
		key = fmt.Sprintf("%04d-Q%d", date.Year(), (date.Month()-1)/3+1)
	case "annual":
		key = date.Format("2006")
	}
	if usage.PeriodKey != key {
		return issue("invalid_json", "periodKey", "periodKey must match recordedAsOf and the referenced grant period")
	}
	return nil
}

// Object keys may themselves contain credential material. Only allowlisted
// names may reach field paths, and decoder errors must not echo input.
func parseStandingAuthObject(raw []byte, allowed map[string]struct{}) (map[string]json.RawMessage, error) {
	fields, err := parseC11StrictJSONObject(raw)
	if err != nil {
		return nil, errors.New("expected a JSON object with unique keys")
	}
	if allowed != nil {
		for name := range fields {
			if _, ok := allowed[name]; !ok {
				return nil, errors.New("contains an unknown field")
			}
		}
	}
	return fields, nil
}

func parseStrictStoredNonNegativeUSD(raw json.RawMessage) (int64, error) {
	if _, err := parseStandingAuthObject(raw, nil); err != nil {
		return 0, err
	}
	return parseStoredNonNegativeUSD(raw, math.MaxInt64)
}

func parseStrictBoundedInt(raw json.RawMessage, minVal, maxVal int) (int, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] == '"' || bytes.ContainsAny(trimmed, ".eE") {
		return 0, errors.New("must be an exact integer")
	}
	n, err := strconv.Atoi(string(trimmed))
	if err != nil || n < minVal || n > maxVal {
		return 0, fmt.Errorf("must be an integer between %d and %d", minVal, maxVal)
	}
	if strconv.Itoa(n) != string(trimmed) {
		return 0, errors.New("must be a canonical integer")
	}
	return n, nil
}

func validateStandingAuthSortedUniqueStrings(
	receipt string,
	parts []string,
	field string,
	raw json.RawMessage,
	requiredNonEmpty bool,
	validateItem func(string) string,
) ([]string, []IntegrityIssue) {
	var rawItems []json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil || rawItems == nil {
		return nil, []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must be a JSON array", receipt, formatRecordKey(parts), field),
		}}
	}
	var issues []IntegrityIssue
	if requiredNonEmpty && len(rawItems) == 0 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must not be empty", receipt, formatRecordKey(parts), field),
		})
		return nil, issues
	}
	out := make([]string, 0, len(rawItems))
	prev := ""
	hasPrev := false
	for idx, rawItem := range rawItems {
		itemField := fmt.Sprintf("%s[%d]", field, idx)
		if bytes.Equal(bytes.TrimSpace(rawItem), []byte("null")) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      itemField,
				Message:    fmt.Sprintf("%s %s field %s must not be null", receipt, formatRecordKey(parts), itemField),
			})
			continue
		}
		var item string
		if err := json.Unmarshal(rawItem, &item); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      itemField,
				Message:    fmt.Sprintf("%s %s field %s must be a string", receipt, formatRecordKey(parts), itemField),
			})
			continue
		}
		if reason := validateItem(item); reason != "" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      itemField,
				Message:    fmt.Sprintf("%s %s field %s %s", receipt, formatRecordKey(parts), itemField, reason),
			})
			continue
		}
		if hasPrev {
			if item == prev {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      itemField,
					Message:    fmt.Sprintf("%s %s field %s contains duplicate entry", receipt, formatRecordKey(parts), field),
				})
				continue
			}
			if item < prev {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      field,
					Message:    fmt.Sprintf("%s %s field %s must be sorted in ascending lexicographic order", receipt, formatRecordKey(parts), field),
				})
			}
		}
		prev = item
		hasPrev = true
		out = append(out, item)
	}
	return out, issues
}

func validateStandingAuthLimits(receipt string, parts []string, raw json.RawMessage) []IntegrityIssue {
	limitFields, err := parseStandingAuthObject(raw, nil)
	if err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "limits",
			Message:    fmt.Sprintf("%s %s field limits %v", receipt, formatRecordKey(parts), err),
		}}
	}
	if len(limitFields) == 0 {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "limits",
			Message:    fmt.Sprintf("%s %s field limits must not be empty", receipt, formatRecordKey(parts)),
		}}
	}
	classes := make([]string, 0, len(limitFields))
	for cls := range limitFields {
		classes = append(classes, cls)
	}
	sort.Strings(classes)

	var issues []IntegrityIssue
	for _, cls := range classes {
		clsField := "limits." + cls
		impactRequired, ok := isValidStandingAuthClass(cls)
		if !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "limits",
				Message:    "limits contains an unknown operation class",
			})
			continue
		}
		entryFields, err := parseStandingAuthObject(limitFields[cls], standingAuthClassLimitAllowedFields)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      clsField,
				Message:    fmt.Sprintf("%s %s field %s %v", receipt, formatRecordKey(parts), clsField, err),
			})
			continue
		}
		entryNull, fieldIssues := checkC6ObjectFields(receipt, parts, clsField, entryFields, standingAuthClassLimitAllowedFields)
		issues = append(issues, fieldIssues...)

		rawSingle, hasSingle := entryFields["single"]
		rawCumulative, hasCumulative := entryFields["cumulative"]
		if !impactRequired {
			if hasSingle {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      clsField + ".single",
					Message:    fmt.Sprintf("%s %s ungated class %q forbids single materiality limit", receipt, formatRecordKey(parts), cls),
				})
			}
			if hasCumulative {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      clsField + ".cumulative",
					Message:    fmt.Sprintf("%s %s ungated class %q forbids cumulative materiality limit", receipt, formatRecordKey(parts), cls),
				})
			}
			continue
		}

		var singleCents, cumulativeCents int64
		singleValid := false
		cumulativeValid := false

		if !hasSingle {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      clsField + ".single",
				Message:    fmt.Sprintf("%s %s monetary class %q requires single materiality limit", receipt, formatRecordKey(parts), cls),
			})
		} else if !entryNull["single"] {
			c, err := parseStrictStoredNonNegativeUSD(rawSingle)
			if err != nil {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      clsField + ".single",
					Message:    fmt.Sprintf("%s %s field %s.single: %v", receipt, formatRecordKey(parts), clsField, err),
				})
			} else {
				singleCents = c
				singleValid = true
			}
		}

		if !hasCumulative {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      clsField + ".cumulative",
				Message:    fmt.Sprintf("%s %s monetary class %q requires cumulative materiality limit", receipt, formatRecordKey(parts), cls),
			})
		} else if !entryNull["cumulative"] {
			c, err := parseStrictStoredNonNegativeUSD(rawCumulative)
			if err != nil {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      clsField + ".cumulative",
					Message:    fmt.Sprintf("%s %s field %s.cumulative: %v", receipt, formatRecordKey(parts), clsField, err),
				})
			} else {
				cumulativeCents = c
				cumulativeValid = true
			}
		}

		if singleValid && cumulativeValid && cumulativeCents < singleCents {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      clsField + ".cumulative",
				Message:    fmt.Sprintf("%s %s field %s.cumulative must be >= single", receipt, formatRecordKey(parts), clsField),
			})
		}
	}
	return issues
}

func validateStandingAuthRequiredEvidence(receipt string, parts []string, raw json.RawMessage) []IntegrityIssue {
	fields, err := parseStandingAuthObject(raw, standingAuthEvidenceAllowedFields)
	if err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "requiredEvidence",
			Message:    fmt.Sprintf("%s %s field requiredEvidence %v", receipt, formatRecordKey(parts), err),
		}}
	}
	nullFields, issues := checkC6ObjectFields(receipt, parts, "requiredEvidence", fields, standingAuthEvidenceAllowedFields)

	for _, boolField := range []string{"requireSourceDocId", "requireCompletenessCloseReady", "requireVerifiedEvidenceRefs"} {
		if rawVal, ok := fields[boolField]; ok && !nullFields[boolField] {
			var b bool
			if err := json.Unmarshal(rawVal, &b); err != nil {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "requiredEvidence." + boolField,
					Message:    fmt.Sprintf("%s %s field requiredEvidence.%s must be a boolean", receipt, formatRecordKey(parts), boolField),
				})
			}
		}
	}

	if rawRank, ok := fields["minAuthorityRank"]; ok && !nullFields["minAuthorityRank"] {
		if _, err := parseStrictBoundedInt(rawRank, standingAuthMinAuthorityRank, standingAuthMaxAuthorityRank); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "requiredEvidence.minAuthorityRank",
				Message:    fmt.Sprintf("%s %s field requiredEvidence.minAuthorityRank %v", receipt, formatRecordKey(parts), err),
			})
		}
	}

	if rawDomains, ok := fields["requiredSourceDomains"]; ok && !nullFields["requiredSourceDomains"] {
		_, domIssues := validateStandingAuthSortedUniqueStrings(receipt, parts, "requiredEvidence.requiredSourceDomains", rawDomains, false, func(item string) string {
			if !isValidA1Domain(item) {
				return "must be a valid DataSourceDomain"
			}
			return ""
		})
		issues = append(issues, domIssues...)
	}

	return issues
}

func validateStandingAuthorizationPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	fields, err := parseStandingAuthObject(rawPayload, standingAuthAllowedFields)
	if err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	nullFields, issues := checkC6ObjectFields(receipt, parts, "", fields, standingAuthAllowedFields)

	// id (required, matches key)
	if rawID, ok := fields["id"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s missing required field id", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["id"] {
		var id string
		if err := json.Unmarshal(rawID, &id); err != nil || !isValidStandingAuthGrantID(id) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s has invalid id", receipt, formatRecordKey(parts)),
			})
		} else if len(parts) > 0 && id != parts[0] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    "payload id does not match the record key",
			})
		}
	}

	// title (required, bounded single-line text, no credentials/secrets)
	if rawTitle, ok := fields["title"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "title",
			Message:    fmt.Sprintf("%s %s missing required field title", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["title"] {
		var title string
		if err := json.Unmarshal(rawTitle, &title); err != nil || !isValidA1BoundedSingleLine(title, standingAuthMaxTitleBytes, false) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "title",
				Message:    fmt.Sprintf("%s %s has invalid title", receipt, formatRecordKey(parts)),
			})
		} else if reason, bad := DetectStoredCredentialMaterial(title); bad {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "title",
				Message:    fmt.Sprintf("%s %s field title %s", receipt, formatRecordKey(parts), reason),
			})
		}
	}

	// limits (required, non-empty closed 8-class map)
	if rawLimits, ok := fields["limits"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "limits",
			Message:    fmt.Sprintf("%s %s missing required field limits", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["limits"] {
		issues = append(issues, validateStandingAuthLimits(receipt, parts, rawLimits)...)
	}

	// authorizedActors (required, non-empty sorted unique ASCII actor IDs)
	if rawActors, ok := fields["authorizedActors"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "authorizedActors",
			Message:    fmt.Sprintf("%s %s missing required field authorizedActors", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["authorizedActors"] {
		_, actorIssues := validateStandingAuthSortedUniqueStrings(receipt, parts, "authorizedActors", rawActors, true, func(item string) string {
			if !isValidStandingAuthActorID(item) {
				return "must be a valid 1..128 ASCII actor ID without secrets"
			}
			return ""
		})
		issues = append(issues, actorIssues...)
	}

	// permittedDomains (optional, sorted unique)
	if rawDomains, ok := fields["permittedDomains"]; ok && !nullFields["permittedDomains"] {
		_, domIssues := validateStandingAuthSortedUniqueStrings(receipt, parts, "permittedDomains", rawDomains, false, func(item string) string {
			if !isValidStandingAuthToken(item, standingAuthMaxDomainBytes) {
				return "must be a valid domain identifier without secrets"
			}
			return ""
		})
		issues = append(issues, domIssues...)
	}

	// permittedAccounts (optional, sorted unique canonical SourceTargetRef)
	if rawAccounts, ok := fields["permittedAccounts"]; ok && !nullFields["permittedAccounts"] {
		_, acctIssues := validateStandingAuthSortedUniqueStrings(receipt, parts, "permittedAccounts", rawAccounts, false, func(item string) string {
			if _, _, err := parseCanonicalA1SourceTargetRef(item); err != nil {
				return "must be a canonical SourceTargetRef"
			}
			if reason, bad := DetectStoredCredentialMaterial(item); bad {
				return reason
			}
			return ""
		})
		issues = append(issues, acctIssues...)
	}

	// requiredEvidence (required struct)
	if rawEv, ok := fields["requiredEvidence"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "requiredEvidence",
			Message:    fmt.Sprintf("%s %s missing required field requiredEvidence", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["requiredEvidence"] {
		issues = append(issues, validateStandingAuthRequiredEvidence(receipt, parts, rawEv)...)
	}

	// cumulativePeriod (required)
	if rawPeriod, ok := fields["cumulativePeriod"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "cumulativePeriod",
			Message:    fmt.Sprintf("%s %s missing required field cumulativePeriod", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["cumulativePeriod"] {
		var period string
		if err := json.Unmarshal(rawPeriod, &period); err != nil || !isValidStandingAuthCumulativePeriod(period) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "cumulativePeriod",
				Message:    fmt.Sprintf("%s %s cumulativePeriod must be monthly, quarterly, or annual", receipt, formatRecordKey(parts)),
			})
		}
	}

	// effectiveFrom / expiresAt (required YYYY-MM-DD, expiresAt >= effectiveFrom)
	var effFrom, expAt string
	if rawEff, ok := fields["effectiveFrom"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "effectiveFrom",
			Message:    fmt.Sprintf("%s %s missing required field effectiveFrom", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["effectiveFrom"] {
		if d, iss := validateC6CivilDate(receipt, parts, "effectiveFrom", rawEff); iss != nil {
			iss.Message = "invalid effectiveFrom"
			issues = append(issues, *iss)
		} else {
			effFrom = d
		}
	}
	if rawExp, ok := fields["expiresAt"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "expiresAt",
			Message:    fmt.Sprintf("%s %s missing required field expiresAt", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["expiresAt"] {
		if d, iss := validateC6CivilDate(receipt, parts, "expiresAt", rawExp); iss != nil {
			iss.Message = "invalid expiresAt"
			issues = append(issues, *iss)
		} else {
			expAt = d
		}
	}
	if effFrom != "" && expAt != "" && expAt < effFrom {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "expiresAt",
			Message:    "expiresAt precedes effectiveFrom",
		})
	}

	// revokedAt / revokedBy / revocationReason
	rawRevokedAt, hasRevokedAt := fields["revokedAt"]
	rawRevokedBy, hasRevokedBy := fields["revokedBy"]
	rawRevokedReason, hasRevokedReason := fields["revocationReason"]
	if hasRevokedAt {
		if !nullFields["revokedAt"] {
			if _, iss := validateC6UTCInstant(receipt, parts, "revokedAt", rawRevokedAt); iss != nil {
				iss.Message = "invalid revokedAt"
				issues = append(issues, *iss)
			}
		}
		if !hasRevokedBy {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "revokedBy",
				Message:    fmt.Sprintf("%s %s revokedBy is required when revokedAt is set", receipt, formatRecordKey(parts)),
			})
		} else if !nullFields["revokedBy"] {
			var revokedBy string
			if err := json.Unmarshal(rawRevokedBy, &revokedBy); err != nil || !isValidC6DocumentID(revokedBy) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "revokedBy",
					Message:    fmt.Sprintf("%s %s has invalid revokedBy", receipt, formatRecordKey(parts)),
				})
			} else if reason, bad := DetectStoredCredentialMaterial(revokedBy); bad {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "revokedBy",
					Message:    fmt.Sprintf("%s %s field revokedBy %s", receipt, formatRecordKey(parts), reason),
				})
			}
		}
		if hasRevokedReason && !nullFields["revocationReason"] {
			var revReason string
			if err := json.Unmarshal(rawRevokedReason, &revReason); err != nil || revReason == "" || !isValidA1MultilineNote(revReason, standingAuthMaxRevocationBytes) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "revocationReason",
					Message:    fmt.Sprintf("%s %s has invalid revocationReason", receipt, formatRecordKey(parts)),
				})
			} else if reason, bad := DetectStoredCredentialMaterial(revReason); bad {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "revocationReason",
					Message:    fmt.Sprintf("%s %s field revocationReason %s", receipt, formatRecordKey(parts), reason),
				})
			}
		}
	} else {
		if hasRevokedBy {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "revokedBy",
				Message:    fmt.Sprintf("%s %s revokedBy is forbidden when revokedAt is unset", receipt, formatRecordKey(parts)),
			})
		}
		if hasRevokedReason {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "revocationReason",
				Message:    fmt.Sprintf("%s %s revocationReason is forbidden when revokedAt is unset", receipt, formatRecordKey(parts)),
			})
		}
	}

	// prohibitedActions (required sorted unique superset of all 12 permanent probes)
	if rawProhibited, ok := fields["prohibitedActions"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "prohibitedActions",
			Message:    fmt.Sprintf("%s %s missing required field prohibitedActions", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["prohibitedActions"] {
		items, pIssues := validateStandingAuthSortedUniqueStrings(receipt, parts, "prohibitedActions", rawProhibited, true, func(item string) string {
			if !isValidStandingAuthToken(item, standingAuthMaxProhibitedBytes) {
				return "must be a valid prohibited action identifier without secrets"
			}
			return ""
		})
		issues = append(issues, pIssues...)
		if len(pIssues) == 0 {
			present := make(map[string]struct{}, len(items))
			for _, it := range items {
				present[it] = struct{}{}
			}
			for _, reqProbe := range standingAuthPermanentProhibitedActions {
				if _, ok := present[reqProbe]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "prohibitedActions",
						Message:    fmt.Sprintf("%s %s prohibitedActions missing permanent probe %q", receipt, formatRecordKey(parts), reqProbe),
					})
				}
			}
		}
	}

	// approvedBy (required 1..10 entity IDs, unique, no secrets)
	if rawApprovedBy, ok := fields["approvedBy"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "approvedBy",
			Message:    fmt.Sprintf("%s %s missing required field approvedBy", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["approvedBy"] {
		approvers, appIssues := validateC6ApprovedBy(receipt, parts, "approvedBy", rawApprovedBy, standingAuthMinApprovedBy, standingAuthMaxApprovedBy)
		for i := range appIssues {
			appIssues[i].Message = "invalid " + appIssues[i].Field
		}
		issues = append(issues, appIssues...)
		for i, a := range approvers {
			if reason, bad := DetectStoredCredentialMaterial(a); bad {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      fmt.Sprintf("approvedBy[%d]", i),
					Message:    fmt.Sprintf("%s %s field approvedBy[%d] %s", receipt, formatRecordKey(parts), i, reason),
				})
			}
		}
	}

	// snapshotDigest (optional 64-hex SHA-256)
	if rawDigest, ok := fields["snapshotDigest"]; ok && !nullFields["snapshotDigest"] {
		var digest string
		if err := json.Unmarshal(rawDigest, &digest); err != nil || !isValidC11LowerHexSHA256(digest) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "snapshotDigest",
				Message:    fmt.Sprintf("%s %s snapshotDigest must be a 64-character lowercase hex SHA-256", receipt, formatRecordKey(parts)),
			})
		}
	}

	return issues
}

func validateStandingAuthUsagePayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	fields, err := parseStandingAuthObject(rawPayload, standingAuthUsageAllowedFields)
	if err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	nullFields, issues := checkC6ObjectFields(receipt, parts, "", fields, standingAuthUsageAllowedFields)

	// id (required, matches key)
	if rawID, ok := fields["id"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s missing required field id", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["id"] {
		var id string
		if err := json.Unmarshal(rawID, &id); err != nil || !isValidStandingAuthUsageID(id) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s has invalid id", receipt, formatRecordKey(parts)),
			})
		} else if len(parts) > 0 && id != parts[0] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    "payload id does not match the record key",
			})
		}
	}

	// grantId (required)
	if rawGrantID, ok := fields["grantId"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "grantId",
			Message:    fmt.Sprintf("%s %s missing required field grantId", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["grantId"] {
		var grantID string
		if err := json.Unmarshal(rawGrantID, &grantID); err != nil || !isValidStandingAuthGrantID(grantID) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "grantId",
				Message:    fmt.Sprintf("%s %s has invalid grantId", receipt, formatRecordKey(parts)),
			})
		}
	}

	// grantRevision (required canonical positive revision string)
	if rawRev, ok := fields["grantRevision"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "grantRevision",
			Message:    fmt.Sprintf("%s %s missing required field grantRevision", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["grantRevision"] {
		var revStr string
		if err := json.Unmarshal(rawRev, &revStr); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "grantRevision",
				Message:    fmt.Sprintf("%s %s grantRevision must be a canonical revision string", receipt, formatRecordKey(parts)),
			})
		} else if _, err := ParseCanonicalRevision(revStr); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "grantRevision",
				Message:    fmt.Sprintf("%s %s grantRevision must be a canonical positive integer revision", receipt, formatRecordKey(parts)),
			})
		}
	}

	// periodKey (required: YYYY-MM | YYYY-Q[1-4] | YYYY)
	var validPeriodKey string
	if rawPK, ok := fields["periodKey"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "periodKey",
			Message:    fmt.Sprintf("%s %s missing required field periodKey", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["periodKey"] {
		var pk string
		if err := json.Unmarshal(rawPK, &pk); err != nil || !isValidStandingAuthPeriodKey(pk) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "periodKey",
				Message:    fmt.Sprintf("%s %s periodKey must be YYYY-MM, YYYY-Q[1-4], or YYYY", receipt, formatRecordKey(parts)),
			})
		} else {
			validPeriodKey = pk
		}
	}

	// actorId (required)
	if rawActor, ok := fields["actorId"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "actorId",
			Message:    fmt.Sprintf("%s %s missing required field actorId", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["actorId"] {
		var actor string
		if err := json.Unmarshal(rawActor, &actor); err != nil || !isValidStandingAuthActorID(actor) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "actorId",
				Message:    fmt.Sprintf("%s %s has invalid actorId", receipt, formatRecordKey(parts)),
			})
		}
	}

	// operationClass (required closed 8-value enum)
	fixedZeroImpact := false
	if rawClass, ok := fields["operationClass"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "operationClass",
			Message:    fmt.Sprintf("%s %s missing required field operationClass", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["operationClass"] {
		var cls string
		if err := json.Unmarshal(rawClass, &cls); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "operationClass",
				Message:    fmt.Sprintf("%s %s operationClass must be a string", receipt, formatRecordKey(parts)),
			})
		} else if monetary, ok := isValidStandingAuthClass(cls); !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "operationClass",
				Message:    "unknown operationClass",
			})
		} else {
			fixedZeroImpact = !monetary
		}
	}

	// operationName (required)
	if rawOp, ok := fields["operationName"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "operationName",
			Message:    fmt.Sprintf("%s %s missing required field operationName", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["operationName"] {
		var opName string
		if err := json.Unmarshal(rawOp, &opName); err != nil || !isValidStandingAuthToken(opName, standingAuthMaxOpNameBytes) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "operationName",
				Message:    fmt.Sprintf("%s %s has invalid operationName", receipt, formatRecordKey(parts)),
			})
		}
	}

	// idempotencyKey (required)
	if rawIdemp, ok := fields["idempotencyKey"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "idempotencyKey",
			Message:    fmt.Sprintf("%s %s missing required field idempotencyKey", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["idempotencyKey"] {
		var idemp string
		if err := json.Unmarshal(rawIdemp, &idemp); err != nil || !isValidA1BoundedSingleLine(idemp, standingAuthMaxIdempotencyKeyBytes, false) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "idempotencyKey",
				Message:    fmt.Sprintf("%s %s has invalid idempotencyKey", receipt, formatRecordKey(parts)),
			})
		} else if reason, bad := DetectStoredCredentialMaterial(idemp); bad {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "idempotencyKey",
				Message:    fmt.Sprintf("%s %s field idempotencyKey %s", receipt, formatRecordKey(parts), reason),
			})
		}
	}

	// absImpact (required non-negative USD)
	if rawImpact, ok := fields["absImpact"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "absImpact",
			Message:    fmt.Sprintf("%s %s missing required field absImpact", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["absImpact"] {
		if cents, err := parseStrictStoredNonNegativeUSD(rawImpact); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "absImpact",
				Message:    fmt.Sprintf("%s %s field absImpact: %v", receipt, formatRecordKey(parts), err),
			})
		} else if fixedZeroImpact && cents != 0 {
			issues = append(issues, IntegrityIssue{Code: "invalid_json", Collection: receipt, Key: parts, Field: "absImpact", Message: "absImpact must be zero for this operation class"})
		}
	}

	// evidenceDigest (required 64-hex SHA-256)
	if rawDigest, ok := fields["evidenceDigest"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "evidenceDigest",
			Message:    fmt.Sprintf("%s %s missing required field evidenceDigest", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["evidenceDigest"] {
		var digest string
		if err := json.Unmarshal(rawDigest, &digest); err != nil || !isValidC11LowerHexSHA256(digest) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "evidenceDigest",
				Message:    fmt.Sprintf("%s %s evidenceDigest must be a 64-character lowercase hex SHA-256", receipt, formatRecordKey(parts)),
			})
		}
	}

	// targetRefs (optional unique bounded UTF-8 strings without control chars or secrets)
	if rawRefs, ok := fields["targetRefs"]; ok && !nullFields["targetRefs"] {
		var rawItems []json.RawMessage
		if err := json.Unmarshal(rawRefs, &rawItems); err != nil || rawItems == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "targetRefs",
				Message:    fmt.Sprintf("%s %s field targetRefs must be a JSON array", receipt, formatRecordKey(parts)),
			})
		} else {
			seen := make(map[string]struct{}, len(rawItems))
			for idx, rawItem := range rawItems {
				itemField := fmt.Sprintf("targetRefs[%d]", idx)
				if bytes.Equal(bytes.TrimSpace(rawItem), []byte("null")) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      itemField,
						Message:    fmt.Sprintf("%s %s field %s must not be null", receipt, formatRecordKey(parts), itemField),
					})
					continue
				}
				var ref string
				if err := json.Unmarshal(rawItem, &ref); err != nil || !utf8.ValidString(ref) || ref == "" || strings.TrimSpace(ref) != ref || len(ref) > standingAuthMaxTargetRefBytes || strings.IndexFunc(ref, unicode.IsControl) >= 0 {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      itemField,
						Message:    fmt.Sprintf("%s %s has invalid %s", receipt, formatRecordKey(parts), itemField),
					})
					continue
				}
				if reason, bad := DetectStoredCredentialMaterial(ref); bad {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      itemField,
						Message:    fmt.Sprintf("%s %s field %s %s", receipt, formatRecordKey(parts), itemField, reason),
					})
					continue
				}
				if _, dup := seen[ref]; dup {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      itemField,
						Message:    fmt.Sprintf("%s %s field targetRefs contains duplicate entry", receipt, formatRecordKey(parts)),
					})
					continue
				}
				seen[ref] = struct{}{}
			}
		}
	}

	// recordedAsOf (required YYYY-MM-DD)
	var validRecordedAsOf string
	if rawAsOf, ok := fields["recordedAsOf"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "recordedAsOf",
			Message:    fmt.Sprintf("%s %s missing required field recordedAsOf", receipt, formatRecordKey(parts)),
		})
	} else if !nullFields["recordedAsOf"] {
		if d, iss := validateC6CivilDate(receipt, parts, "recordedAsOf", rawAsOf); iss != nil {
			iss.Message = "invalid recordedAsOf"
			issues = append(issues, *iss)
		} else {
			validRecordedAsOf = d
		}
	}

	if validPeriodKey != "" && validRecordedAsOf != "" {
		if date, err := time.Parse(time.DateOnly, validRecordedAsOf); err == nil {
			var expected string
			switch {
			case len(validPeriodKey) == 4:
				expected = date.Format("2006")
			case len(validPeriodKey) == 7 && validPeriodKey[5] == 'Q':
				expected = fmt.Sprintf("%04d-Q%d", date.Year(), (date.Month()-1)/3+1)
			default:
				expected = date.Format("2006-01")
			}
			if validPeriodKey != expected {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "periodKey",
					Message:    "periodKey must match recordedAsOf",
				})
			}
		}
	}

	return issues
}
