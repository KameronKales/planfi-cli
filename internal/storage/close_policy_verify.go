package storage

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/KameronKales/planfi-cli/internal/tzdb"
)

const (
	closePolicyDefaultID          = "default"
	closePolicyMinDay             = 1
	closePolicyMaxDay             = 28
	closePolicyMinQuoteMaxAgeDays = 0
	closePolicyMaxQuoteMaxAgeDays = 90
	closePolicyMaxExcludedEntries = 256
)

var closePolicyAllowedFields = map[string]struct{}{
	"reportingTimezone":            {},
	"earliestEligibleDay":          {},
	"targetCloseDay":               {},
	"escalationDay":                {},
	"requireFinancialCompleteness": {},
	"allowAuthorizedExceptions":    {},
	"quoteMaxAgeDays":              {},
	"excludedCompletenessDomains":  {},
	"excludedCompletenessTargets":  {},
}

func isValidClosePolicyCompletenessDomain(domain string) bool {
	switch domain {
	case "checking_savings",
		"credit_cards",
		"brokerage",
		"retirement",
		"hsa",
		"payroll",
		"loans",
		"budget":
		return true
	default:
		return false
	}
}

// isValidClosePolicyTimezone validates tz strictly against PlanFi's embedded
// pinned IANA zoneinfo archive (internal/tzdb), rejecting blank strings,
// "Local", "localtime", control characters, surrounding whitespace, path
// traversal tokens, embedded credentials, and any host-only timezone aliases.
func isValidClosePolicyTimezone(tz string) bool {
	if _, bad := DetectStoredCredentialMaterial(tz); bad {
		return false
	}
	return tzdb.IsValid(tz)
}

func validateClosePolicyRevisionPayload(receipt string, parts []string, revInfo validatedRevision) []IntegrityIssue {
	if revInfo.schemaVersion > 1 {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
		}}
	}
	if revInfo.schemaVersion != 1 {
		return nil
	}
	switch revInfo.status {
	case EnvelopeStatusActive:
		return validateClosePolicyPayload(receipt, parts, revInfo.rawPayload)
	case EnvelopeStatusTombstoned:
		if isEmptyTombstonePayload(len(revInfo.rawPayload) > 0, revInfo.rawPayload) {
			return nil
		}
		return validateClosePolicyPayload(receipt, parts, revInfo.rawPayload)
	default:
		return nil
	}
}

func validClosePolicyKey(name string, parts []string, expectedParts int) bool {
	switch name {
	case "closepolicy", "closepolicyrev":
		if len(parts) != expectedParts || parts[0] != closePolicyDefaultID {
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

func validateClosePolicyPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	issue := func(field, message string) []IntegrityIssue {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    message,
		}}
	}

	fields, err := parseStandingAuthObject(rawPayload, closePolicyAllowedFields)
	if err != nil {
		return issue("envelope_json", fmt.Sprintf("%s %s has invalid ClosePolicy payload: %v", receipt, formatRecordKey(parts), err))
	}

	var issues []IntegrityIssue

	// reportingTimezone (required valid IANA TZ)
	rawTZ, ok := fields["reportingTimezone"]
	if !ok {
		issues = append(issues, issue("reportingTimezone", fmt.Sprintf("%s %s missing required field reportingTimezone", receipt, formatRecordKey(parts)))...)
	} else {
		var tz string
		if err := json.Unmarshal(rawTZ, &tz); err != nil || !isValidClosePolicyTimezone(tz) {
			issues = append(issues, issue("reportingTimezone", fmt.Sprintf("%s %s field reportingTimezone must be a valid IANA timezone identifier", receipt, formatRecordKey(parts)))...)
		}
	}

	// earliestEligibleDay, targetCloseDay, escalationDay (required integers 1..28, monotonic)
	earliestDay, earliestOK := 0, false
	if rawEarliest, ok := fields["earliestEligibleDay"]; !ok {
		issues = append(issues, issue("earliestEligibleDay", fmt.Sprintf("%s %s missing required field earliestEligibleDay", receipt, formatRecordKey(parts)))...)
	} else if n, err := parseStrictBoundedInt(rawEarliest, closePolicyMinDay, closePolicyMaxDay); err != nil {
		issues = append(issues, issue("earliestEligibleDay", fmt.Sprintf("%s %s field earliestEligibleDay %v", receipt, formatRecordKey(parts), err))...)
	} else {
		earliestDay, earliestOK = n, true
	}

	targetDay, targetOK := 0, false
	if rawTarget, ok := fields["targetCloseDay"]; !ok {
		issues = append(issues, issue("targetCloseDay", fmt.Sprintf("%s %s missing required field targetCloseDay", receipt, formatRecordKey(parts)))...)
	} else if n, err := parseStrictBoundedInt(rawTarget, closePolicyMinDay, closePolicyMaxDay); err != nil {
		issues = append(issues, issue("targetCloseDay", fmt.Sprintf("%s %s field targetCloseDay %v", receipt, formatRecordKey(parts), err))...)
	} else {
		targetDay, targetOK = n, true
	}

	escalationDay, escalationOK := 0, false
	if rawEscalation, ok := fields["escalationDay"]; !ok {
		issues = append(issues, issue("escalationDay", fmt.Sprintf("%s %s missing required field escalationDay", receipt, formatRecordKey(parts)))...)
	} else if n, err := parseStrictBoundedInt(rawEscalation, closePolicyMinDay, closePolicyMaxDay); err != nil {
		issues = append(issues, issue("escalationDay", fmt.Sprintf("%s %s field escalationDay %v", receipt, formatRecordKey(parts), err))...)
	} else {
		escalationDay, escalationOK = n, true
	}

	if earliestOK && targetOK && targetDay < earliestDay {
		issues = append(issues, issue("targetCloseDay", fmt.Sprintf("%s %s field targetCloseDay (%d) must be >= earliestEligibleDay (%d)", receipt, formatRecordKey(parts), targetDay, earliestDay))...)
	}
	if targetOK && escalationOK && escalationDay < targetDay {
		issues = append(issues, issue("escalationDay", fmt.Sprintf("%s %s field escalationDay (%d) must be >= targetCloseDay (%d)", receipt, formatRecordKey(parts), escalationDay, targetDay))...)
	}

	// requireFinancialCompleteness (required boolean)
	if rawReq, ok := fields["requireFinancialCompleteness"]; !ok {
		issues = append(issues, issue("requireFinancialCompleteness", fmt.Sprintf("%s %s missing required field requireFinancialCompleteness", receipt, formatRecordKey(parts)))...)
	} else {
		trimmed := bytes.TrimSpace(rawReq)
		if !bytes.Equal(trimmed, []byte("true")) && !bytes.Equal(trimmed, []byte("false")) {
			issues = append(issues, issue("requireFinancialCompleteness", fmt.Sprintf("%s %s field requireFinancialCompleteness must be a boolean", receipt, formatRecordKey(parts)))...)
		}
	}

	// allowAuthorizedExceptions (required boolean)
	if rawAllow, ok := fields["allowAuthorizedExceptions"]; !ok {
		issues = append(issues, issue("allowAuthorizedExceptions", fmt.Sprintf("%s %s missing required field allowAuthorizedExceptions", receipt, formatRecordKey(parts)))...)
	} else {
		trimmed := bytes.TrimSpace(rawAllow)
		if !bytes.Equal(trimmed, []byte("true")) && !bytes.Equal(trimmed, []byte("false")) {
			issues = append(issues, issue("allowAuthorizedExceptions", fmt.Sprintf("%s %s field allowAuthorizedExceptions must be a boolean", receipt, formatRecordKey(parts)))...)
		}
	}

	// quoteMaxAgeDays (required integer 0..90)
	if rawQuoteAge, ok := fields["quoteMaxAgeDays"]; !ok {
		issues = append(issues, issue("quoteMaxAgeDays", fmt.Sprintf("%s %s missing required field quoteMaxAgeDays", receipt, formatRecordKey(parts)))...)
	} else if _, err := parseStrictBoundedInt(rawQuoteAge, closePolicyMinQuoteMaxAgeDays, closePolicyMaxQuoteMaxAgeDays); err != nil {
		issues = append(issues, issue("quoteMaxAgeDays", fmt.Sprintf("%s %s field quoteMaxAgeDays %v", receipt, formatRecordKey(parts), err))...)
	}

	// excludedCompletenessDomains (optional sorted unique subset of A2 8 canonical domains)
	if rawDomains, ok := fields["excludedCompletenessDomains"]; ok {
		domains, domIssues := validateStandingAuthSortedUniqueStrings(
			receipt, parts, "excludedCompletenessDomains", rawDomains, false,
			func(item string) string {
				if !isValidClosePolicyCompletenessDomain(item) {
					return "must be one of the 8 canonical completeness domains"
				}
				return ""
			},
		)
		issues = append(issues, domIssues...)
		if len(domains) > closePolicyMaxExcludedEntries {
			issues = append(issues, issue("excludedCompletenessDomains", fmt.Sprintf("%s %s field excludedCompletenessDomains exceeds maximum entries", receipt, formatRecordKey(parts)))...)
		}
	}

	// excludedCompletenessTargets (optional sorted unique canonical SourceTargetRef entries)
	if rawTargets, ok := fields["excludedCompletenessTargets"]; ok {
		targets, tgtIssues := validateStandingAuthSortedUniqueStrings(
			receipt, parts, "excludedCompletenessTargets", rawTargets, false,
			func(item string) string {
				if _, bad := DetectStoredCredentialMaterial(item); bad {
					return "contains credential material"
				}
				if _, _, err := parseCanonicalA1SourceTargetRef(item); err != nil {
					return "must be a canonical SourceTargetRef"
				}
				return ""
			},
		)
		issues = append(issues, tgtIssues...)
		if len(targets) > closePolicyMaxExcludedEntries {
			issues = append(issues, issue("excludedCompletenessTargets", fmt.Sprintf("%s %s field excludedCompletenessTargets exceeds maximum entries", receipt, formatRecordKey(parts)))...)
		}
	}

	return issues
}
