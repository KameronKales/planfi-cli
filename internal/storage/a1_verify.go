package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	a1MinAuthorityRank = 1
	a1MaxAuthorityRank = 1000

	a1DataSourceMaxNameBytes           = 120
	a1DataSourceMaxProviderLabelBytes  = 80
	a1DataSourceMaxNotesBytes          = 500
	a1AccountBindingMaxExternalIDBytes = 128
	a1AccountBindingMaxBankIDBytes     = 64
	a1SyncCoverageMaxErrorCodeBytes    = 64
	a1SyncCoverageMaxErrorMessageBytes = 240
	a1SyncCoverageMaxResumeCursorBytes = 256
	a1SourceRecordMaxExternalIDBytes   = 256
	a1SourceRecordMaxCanonicalRefBytes = 256

	a1UpperHexDigits = "0123456789ABCDEF"
)

var (
	a1DataSourceAllowedFields = map[string]struct{}{
		"id": {}, "name": {}, "kind": {}, "providerLabel": {},
		"supportedDomains": {}, "valuationPolicy": {}, "domainPolicies": {},
		"bindings": {}, "defaultMaxStaleDays": {}, "paused": {}, "notes": {},
	}
	a1DomainFreshnessPolicyAllowedFields = map[string]struct{}{
		"maxStaleDays": {}, "valuationPolicy": {}, "globalAuthorityRank": {},
	}
	a1AccountSourceBindingAllowedFields = map[string]struct{}{
		"targetRef": {}, "externalAccountId": {}, "bankAccountKind": {}, "bankId": {},
		"supportedDomains": {}, "domainAuthority": {}, "valuationPolicy": {}, "maxStaleDays": {},
	}
	a1SyncCoverageAllowedFields = map[string]struct{}{
		"id": {}, "sourceId": {}, "domain": {}, "targetRef": {}, "status": {},
		"coveredFrom": {}, "coveredThrough": {}, "coveredWindows": {}, "gaps": {},
		"lastSyncedAt": {}, "lastSuccessfulSyncAt": {}, "newRecordCount": {},
		"unchangedRecordCount": {}, "errorCode": {}, "errorMessage": {},
		"resumeCursor": {}, "sourceDocId": {},
	}
	a1DateRangeAllowedFields = map[string]struct{}{
		"from": {}, "through": {},
	}
	a1CoverageGapAllowedFields = map[string]struct{}{
		"from": {}, "through": {}, "reason": {},
	}
	a1SourceRecordAllowedFields = map[string]struct{}{
		"id": {}, "sourceId": {}, "externalRecordId": {}, "targetRef": {}, "domain": {},
		"lifecycleState": {}, "replacesPendingExternalId": {}, "promotedToExternalId": {},
		"effectiveDate": {}, "authorizedDate": {}, "observedAt": {}, "importedAt": {},
		"sourceDocId": {}, "valuationPolicy": {}, "authorityRank": {}, "amount": {},
		"canonicalRecordRef": {}, "payloadDigest": {}, "fieldProvenance": {},
		"payrollBreakdown": {},
	}
	a1PayrollSourceBreakdownAllowedFields = map[string]struct{}{
		"employer": {}, "grossPay": {}, "netPay": {},
		"federalTaxWithheld": {}, "stateTaxWithheld": {}, "socialSecurityTax": {},
		"medicareTax": {}, "preTaxRetirement": {}, "rothRetirement": {},
		"hsaContribution": {}, "healthInsurance": {}, "otherDeductions": {},
	}
	a1FieldProvenanceEntryAllowedFields = map[string]struct{}{
		"sourceId": {}, "externalRecordId": {}, "observedAt": {}, "effectiveDate": {},
		"valuationPolicy": {}, "authorityRank": {}, "sourceDocId": {},
	}
)

func isValidA1DataSourceID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	first := id[0]
	if !(('a' <= first && first <= 'z') || ('0' <= first && first <= '9')) {
		return false
	}
	for i := 1; i < len(id); i++ {
		b := id[i]
		if !(('a' <= b && b <= 'z') || ('0' <= b && b <= '9') || b == '.' || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

func isValidA1BankSlug(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	first := id[0]
	if !(('a' <= first && first <= 'z') || ('0' <= first && first <= '9')) {
		return false
	}
	for i := 1; i < len(id); i++ {
		b := id[i]
		if !(('a' <= b && b <= 'z') || ('0' <= b && b <= '9') || b == '-') {
			return false
		}
	}
	return true
}

func isValidA1Domain(d string) bool {
	switch d {
	case "balances", "transactions", "holdings", "tax_lots", "statements", "liabilities", "payroll", "prices":
		return true
	default:
		return false
	}
}

func isA1GlobalDomain(d string) bool {
	return d == "prices"
}

func isValidA1ValuationPolicy(p string) bool {
	switch p {
	case "observed", "derived", "estimated", "manual_attested":
		return true
	default:
		return false
	}
}

func isValidA1DataSourceKind(k string) bool {
	switch k {
	case "aggregator", "statement_file", "broker_export", "payroll_export", "market_feed", "manual", "custom":
		return true
	default:
		return false
	}
}

func isValidA1SyncCoverageStatus(s string) bool {
	switch s {
	case "complete", "no_activity", "partial_failure", "stale", "unavailable", "unsupported":
		return true
	default:
		return false
	}
}

func isValidA1CoverageGapReason(r string) bool {
	switch r {
	case "missing_window", "partial_failure", "unavailable":
		return true
	default:
		return false
	}
}

func isValidA1LifecycleState(s string) bool {
	switch s {
	case "pending", "posted", "promoted", "expired", "superseded":
		return true
	default:
		return false
	}
}

func encodeA1PercentUnreserved(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if isCanonicalAssetRefUnreserved(c) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(a1UpperHexDigits[c>>4])
			b.WriteByte(a1UpperHexDigits[c&0x0F])
		}
	}
	return b.String()
}

func decodeA1PercentUnreserved(encoded string) (string, error) {
	if encoded == "" {
		return "", errors.New("encoded component must be nonempty")
	}
	decoded := make([]byte, 0, len(encoded))
	for i := 0; i < len(encoded); i++ {
		c := encoded[i]
		switch {
		case isCanonicalAssetRefUnreserved(c):
			decoded = append(decoded, c)
		case c == '%':
			if i+2 >= len(encoded) {
				return "", errors.New("truncated percent-encoding")
			}
			hi, okHi := fromCanonicalUpperHex(encoded[i+1])
			lo, okLo := fromCanonicalUpperHex(encoded[i+2])
			if !okHi || !okLo {
				return "", errors.New("percent-encoding must use uppercase hex")
			}
			val := (hi << 4) | lo
			if isCanonicalAssetRefUnreserved(val) {
				return "", errors.New("must not percent-encode unreserved byte")
			}
			decoded = append(decoded, val)
			i += 2
		default:
			return "", fmt.Errorf("contains unencoded non-unreserved byte 0x%02X", c)
		}
	}
	if !utf8.Valid(decoded) {
		return "", errors.New("decoded value must be valid UTF-8")
	}
	return string(decoded), nil
}

func parseCanonicalA1SourceTargetRef(raw string) (string, string, error) {
	if !utf8.ValidString(raw) {
		return "", "", errors.New("source target reference must be valid UTF-8")
	}
	prefix, encoded, ok := strings.Cut(raw, ":")
	if !ok {
		return "", "", errors.New("source target reference must have format <kind>:<encoded-id>")
	}
	switch prefix {
	case "bank", "card", "account", "loan", "property", "other", "grant", "entity":
	default:
		return "", "", fmt.Errorf("unknown source target prefix %q", prefix)
	}
	if encoded == "" {
		return "", "", errors.New("source target reference ID must be nonempty")
	}
	if strings.ContainsRune(encoded, ':') {
		return "", "", errors.New("source target reference must not contain extra raw colons")
	}
	id, err := decodeA1PercentUnreserved(encoded)
	if err != nil {
		return "", "", err
	}
	if id == "" || strings.TrimSpace(id) != id || strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return "", "", errors.New("invalid decoded source target reference ID")
	}
	return prefix, id, nil
}

func isValidA1ExternalID(id string, maxBytes int) bool {
	if id == "" || !utf8.ValidString(id) || strings.TrimSpace(id) != id {
		return false
	}
	if strings.IndexFunc(id, unicode.IsControl) >= 0 || len(id) > maxBytes {
		return false
	}
	return true
}

func isValidA1BoundedSingleLine(s string, maxBytes int, allowEmpty bool) bool {
	if s == "" {
		return allowEmpty
	}
	return utf8.ValidString(s) && strings.TrimSpace(s) == s &&
		strings.IndexFunc(s, unicode.IsControl) < 0 && len(s) <= maxBytes
}

func isValidA1MultilineNote(s string, maxBytes int) bool {
	if s == "" {
		return true
	}
	if !utf8.ValidString(s) || len(s) > maxBytes {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return false
		}
	}
	return true
}

func isValidA1SyncCoverageKey(key string) bool {
	parts := strings.Split(key, "|")
	if len(parts) != 3 {
		return false
	}
	sourceID, domain, scope := parts[0], parts[1], parts[2]
	if !isValidA1DataSourceID(sourceID) || !isValidA1Domain(domain) {
		return false
	}
	if scope == "*" {
		return true
	}
	if isA1GlobalDomain(domain) {
		return false
	}
	_, _, err := parseCanonicalA1SourceTargetRef(scope)
	return err == nil
}

func isValidA1SourceRecordKey(key string) bool {
	parts := strings.Split(key, "|")
	if len(parts) != 3 {
		return false
	}
	sourceID, domain, encodedExtID := parts[0], parts[1], parts[2]
	if !isValidA1DataSourceID(sourceID) || !isValidA1Domain(domain) {
		return false
	}
	extID, err := decodeA1PercentUnreserved(encodedExtID)
	if err != nil {
		return false
	}
	return isValidA1ExternalID(extID, a1SourceRecordMaxExternalIDBytes)
}

func validateA1RecordedAt(receipt string, parts []string, field string, raw json.RawMessage) (string, *IntegrityIssue) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must be an RFC3339 timestamp string", receipt, formatRecordKey(parts), field),
		}
	}
	if _, err := ValidateRecordedAt(s); err != nil {
		return "", &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s has invalid %s: %v", receipt, formatRecordKey(parts), field, err),
		}
	}
	return s, nil
}

func validateA1DomainSlice(receipt string, parts []string, field string, raw json.RawMessage, allowGlobal bool) (map[string]struct{}, []IntegrityIssue) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || items == nil {
		return nil, []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must be a JSON array", receipt, formatRecordKey(parts), field),
		}}
	}
	if len(items) == 0 {
		return nil, []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must contain at least one domain", receipt, formatRecordKey(parts), field),
		}}
	}
	seen := make(map[string]struct{}, len(items))
	var issues []IntegrityIssue
	for i, item := range items {
		elemField := fmt.Sprintf("%s[%d]", field, i)
		if bytes.Equal(bytes.TrimSpace(item), []byte("null")) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      elemField,
				Message:    fmt.Sprintf("%s %s field %s must not be null", receipt, formatRecordKey(parts), elemField),
			})
			continue
		}
		var d string
		if err := json.Unmarshal(item, &d); err != nil || !isValidA1Domain(d) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      elemField,
				Message:    fmt.Sprintf("%s %s has invalid domain in %s", receipt, formatRecordKey(parts), elemField),
			})
			continue
		}
		if !allowGlobal && isA1GlobalDomain(d) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      elemField,
				Message:    fmt.Sprintf("%s %s field %s must not include global domain %q", receipt, formatRecordKey(parts), elemField, d),
			})
			continue
		}
		if _, dup := seen[d]; dup {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      elemField,
				Message:    fmt.Sprintf("%s %s has duplicate domain %q in %s", receipt, formatRecordKey(parts), d, elemField),
			})
			continue
		}
		seen[d] = struct{}{}
	}
	return seen, issues
}

func validateDataSourcePayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "payload",
			Message:    fmt.Sprintf("%s %s payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "", rawFields, a1DataSourceAllowedFields)

	if rawID, ok := rawFields["id"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s missing required field id", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["id"] {
		var id string
		if err := json.Unmarshal(rawID, &id); err != nil || !isValidA1DataSourceID(id) {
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
				Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), id, parts[0]),
			})
		}
	}

	if rawName, ok := rawFields["name"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "name",
			Message:    fmt.Sprintf("%s %s missing required field name", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["name"] {
		if iss := validateC6TextField(receipt, parts, "name", rawName, a1DataSourceMaxNameBytes); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawKind, ok := rawFields["kind"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "kind",
			Message:    fmt.Sprintf("%s %s missing required field kind", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["kind"] {
		var kind string
		if err := json.Unmarshal(rawKind, &kind); err != nil || !isValidA1DataSourceKind(kind) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "kind",
				Message:    fmt.Sprintf("%s %s has invalid kind", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawLabel, ok := rawFields["providerLabel"]; ok && !nullField["providerLabel"] {
		if iss := validateC6TextField(receipt, parts, "providerLabel", rawLabel, a1DataSourceMaxProviderLabelBytes); iss != nil {
			issues = append(issues, *iss)
		}
	}

	var parentDomains map[string]struct{}
	if rawDomains, ok := rawFields["supportedDomains"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "supportedDomains",
			Message:    fmt.Sprintf("%s %s missing required field supportedDomains", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["supportedDomains"] {
		var dIssues []IntegrityIssue
		parentDomains, dIssues = validateA1DomainSlice(receipt, parts, "supportedDomains", rawDomains, true)
		issues = append(issues, dIssues...)
	}

	if rawVP, ok := rawFields["valuationPolicy"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "valuationPolicy",
			Message:    fmt.Sprintf("%s %s missing required field valuationPolicy", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["valuationPolicy"] {
		var vp string
		if err := json.Unmarshal(rawVP, &vp); err != nil || !isValidA1ValuationPolicy(vp) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "valuationPolicy",
				Message:    fmt.Sprintf("%s %s has invalid valuationPolicy", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawPols, ok := rawFields["domainPolicies"]; ok && !nullField["domainPolicies"] {
		var polMap map[string]json.RawMessage
		if err := json.Unmarshal(rawPols, &polMap); err != nil || polMap == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "domainPolicies",
				Message:    fmt.Sprintf("%s %s field domainPolicies must be a JSON object", receipt, formatRecordKey(parts)),
			})
		} else {
			keys := make([]string, 0, len(polMap))
			for k := range polMap {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, dom := range keys {
				pPrefix := "domainPolicies." + dom
				if !isValidA1Domain(dom) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      pPrefix,
						Message:    fmt.Sprintf("%s %s has invalid domainPolicies key %q", receipt, formatRecordKey(parts), dom),
					})
					continue
				}
				if parentDomains != nil {
					if _, declared := parentDomains[dom]; !declared {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      pPrefix,
							Message:    fmt.Sprintf("%s %s domainPolicies key %q is not declared in supportedDomains", receipt, formatRecordKey(parts), dom),
						})
					}
				}
				var pf map[string]json.RawMessage
				if err := json.Unmarshal(polMap[dom], &pf); err != nil || pf == nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      pPrefix,
						Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), pPrefix),
					})
					continue
				}
				pfNull, pfIssues := checkC6ObjectFields(receipt, parts, pPrefix, pf, a1DomainFreshnessPolicyAllowedFields)
				issues = append(issues, pfIssues...)
				if rawMSD, ok := pf["maxStaleDays"]; ok && !pfNull["maxStaleDays"] {
					if _, err := parseExactNonNegativeInt64(rawMSD); err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      pPrefix + ".maxStaleDays",
							Message:    fmt.Sprintf("%s %s field %s.maxStaleDays must be a nonnegative integer", receipt, formatRecordKey(parts), pPrefix),
						})
					}
				}
				if rawPVP, ok := pf["valuationPolicy"]; ok && !pfNull["valuationPolicy"] {
					var pvp string
					if err := json.Unmarshal(rawPVP, &pvp); err != nil || !isValidA1ValuationPolicy(pvp) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      pPrefix + ".valuationPolicy",
							Message:    fmt.Sprintf("%s %s has invalid %s.valuationPolicy", receipt, formatRecordKey(parts), pPrefix),
						})
					}
				}
				if rawRank, ok := pf["globalAuthorityRank"]; ok && !pfNull["globalAuthorityRank"] {
					rank, err := parseExactPositiveInt64(rawRank)
					if err != nil || rank < a1MinAuthorityRank || rank > a1MaxAuthorityRank {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      pPrefix + ".globalAuthorityRank",
							Message:    fmt.Sprintf("%s %s field %s.globalAuthorityRank must be between 1 and 1000", receipt, formatRecordKey(parts), pPrefix),
						})
					} else if !isA1GlobalDomain(dom) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      pPrefix + ".globalAuthorityRank",
							Message:    fmt.Sprintf("%s %s field %s.globalAuthorityRank is only permitted for global domain prices", receipt, formatRecordKey(parts), pPrefix),
						})
					}
				}
			}
		}
	}

	if rawBindings, ok := rawFields["bindings"]; ok && !nullField["bindings"] {
		var bItems []json.RawMessage
		if err := json.Unmarshal(rawBindings, &bItems); err != nil || bItems == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "bindings",
				Message:    fmt.Sprintf("%s %s field bindings must be a JSON array", receipt, formatRecordKey(parts)),
			})
		} else {
			seenTargets := map[string]struct{}{}
			seenExtIDs := map[string]struct{}{}
			for i, item := range bItems {
				bPrefix := fmt.Sprintf("bindings[%d]", i)
				var bf map[string]json.RawMessage
				if err := json.Unmarshal(item, &bf); err != nil || bf == nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      bPrefix,
						Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), bPrefix),
					})
					continue
				}
				bfNull, bfIssues := checkC6ObjectFields(receipt, parts, bPrefix, bf, a1AccountSourceBindingAllowedFields)
				issues = append(issues, bfIssues...)

				var targetKind, targetID string
				if rawTR, ok := bf["targetRef"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      bPrefix + ".targetRef",
						Message:    fmt.Sprintf("%s %s missing required field %s.targetRef", receipt, formatRecordKey(parts), bPrefix),
					})
				} else if !bfNull["targetRef"] {
					var tr string
					if err := json.Unmarshal(rawTR, &tr); err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      bPrefix + ".targetRef",
							Message:    fmt.Sprintf("%s %s field %s.targetRef must be a string", receipt, formatRecordKey(parts), bPrefix),
						})
					} else if k, tid, err := parseCanonicalA1SourceTargetRef(tr); err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      bPrefix + ".targetRef",
							Message:    fmt.Sprintf("%s %s has invalid %s.targetRef: %v", receipt, formatRecordKey(parts), bPrefix, err),
						})
					} else {
						targetKind = k
						targetID = tid
						if k == "bank" && !isValidA1BankSlug(tid) {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      bPrefix + ".targetRef",
								Message:    fmt.Sprintf("%s %s field %s.targetRef bank destination %q must be a valid slug", receipt, formatRecordKey(parts), bPrefix, tid),
							})
						}
						if _, dup := seenTargets[tr]; dup {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      bPrefix + ".targetRef",
								Message:    fmt.Sprintf("%s %s has duplicate %s.targetRef %q", receipt, formatRecordKey(parts), bPrefix, tr),
							})
						} else {
							seenTargets[tr] = struct{}{}
						}
					}
				}
				_ = targetID

				if rawExt, ok := bf["externalAccountId"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      bPrefix + ".externalAccountId",
						Message:    fmt.Sprintf("%s %s missing required field %s.externalAccountId", receipt, formatRecordKey(parts), bPrefix),
					})
				} else if !bfNull["externalAccountId"] {
					var extID string
					if err := json.Unmarshal(rawExt, &extID); err != nil || !isValidA1ExternalID(extID, a1AccountBindingMaxExternalIDBytes) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      bPrefix + ".externalAccountId",
							Message:    fmt.Sprintf("%s %s has invalid %s.externalAccountId", receipt, formatRecordKey(parts), bPrefix),
						})
					} else if _, dup := seenExtIDs[extID]; dup {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      bPrefix + ".externalAccountId",
							Message:    fmt.Sprintf("%s %s has duplicate %s.externalAccountId %q", receipt, formatRecordKey(parts), bPrefix, extID),
						})
					} else {
						seenExtIDs[extID] = struct{}{}
					}
				}

				rawBankKind, hasBankKind := bf["bankAccountKind"]
				rawBankID, hasBankID := bf["bankId"]
				if targetKind == "bank" {
					if !hasBankKind {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      bPrefix + ".bankAccountKind",
							Message:    fmt.Sprintf("%s %s missing required field %s.bankAccountKind for bank binding", receipt, formatRecordKey(parts), bPrefix),
						})
					} else if !bfNull["bankAccountKind"] {
						var bk string
						if err := json.Unmarshal(rawBankKind, &bk); err != nil || (bk != "deposit" && bk != "credit-card") {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      bPrefix + ".bankAccountKind",
								Message:    fmt.Sprintf("%s %s field %s.bankAccountKind must be deposit or credit-card", receipt, formatRecordKey(parts), bPrefix),
							})
						}
					}
					if hasBankID && !bfNull["bankId"] {
						var bid string
						if err := json.Unmarshal(rawBankID, &bid); err != nil || !isValidA1BoundedSingleLine(bid, a1AccountBindingMaxBankIDBytes, false) {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      bPrefix + ".bankId",
								Message:    fmt.Sprintf("%s %s has invalid %s.bankId", receipt, formatRecordKey(parts), bPrefix),
							})
						}
					}
				} else if targetKind != "" {
					if hasBankKind && !bfNull["bankAccountKind"] {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      bPrefix + ".bankAccountKind",
							Message:    fmt.Sprintf("%s %s field %s.bankAccountKind is only permitted for bank:* bindings", receipt, formatRecordKey(parts), bPrefix),
						})
					}
					if hasBankID && !bfNull["bankId"] {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      bPrefix + ".bankId",
							Message:    fmt.Sprintf("%s %s field %s.bankId is only permitted for bank:* bindings", receipt, formatRecordKey(parts), bPrefix),
						})
					}
				}

				var bindingDomains map[string]struct{}
				if rawBD, ok := bf["supportedDomains"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      bPrefix + ".supportedDomains",
						Message:    fmt.Sprintf("%s %s missing required field %s.supportedDomains", receipt, formatRecordKey(parts), bPrefix),
					})
				} else if !bfNull["supportedDomains"] {
					var bdIssues []IntegrityIssue
					bindingDomains, bdIssues = validateA1DomainSlice(receipt, parts, bPrefix+".supportedDomains", rawBD, false)
					issues = append(issues, bdIssues...)
					if parentDomains != nil {
						bDomKeys := make([]string, 0, len(bindingDomains))
						for d := range bindingDomains {
							bDomKeys = append(bDomKeys, d)
						}
						sort.Strings(bDomKeys)
						for _, d := range bDomKeys {
							if _, ok := parentDomains[d]; !ok {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      bPrefix + ".supportedDomains",
									Message:    fmt.Sprintf("%s %s binding domain %q is not declared in parent supportedDomains", receipt, formatRecordKey(parts), d),
								})
							}
						}
					}
				}

				if rawAuth, ok := bf["domainAuthority"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      bPrefix + ".domainAuthority",
						Message:    fmt.Sprintf("%s %s missing required field %s.domainAuthority", receipt, formatRecordKey(parts), bPrefix),
					})
				} else if !bfNull["domainAuthority"] {
					var authMap map[string]json.RawMessage
					if err := json.Unmarshal(rawAuth, &authMap); err != nil || authMap == nil || len(authMap) == 0 {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      bPrefix + ".domainAuthority",
							Message:    fmt.Sprintf("%s %s field %s.domainAuthority must be a nonempty JSON object", receipt, formatRecordKey(parts), bPrefix),
						})
					} else {
						authKeys := make([]string, 0, len(authMap))
						for k := range authMap {
							authKeys = append(authKeys, k)
						}
						sort.Strings(authKeys)
						for _, dom := range authKeys {
							aField := bPrefix + ".domainAuthority." + dom
							if !isValidA1Domain(dom) {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      aField,
									Message:    fmt.Sprintf("%s %s has invalid domainAuthority key %q", receipt, formatRecordKey(parts), dom),
								})
								continue
							}
							if bindingDomains != nil {
								if _, declared := bindingDomains[dom]; !declared {
									issues = append(issues, IntegrityIssue{
										Code:       "invalid_json",
										Collection: receipt,
										Key:        parts,
										Field:      aField,
										Message:    fmt.Sprintf("%s %s domainAuthority key %q is not declared in binding supportedDomains", receipt, formatRecordKey(parts), dom),
									})
								}
							}
							rank, err := parseExactPositiveInt64(authMap[dom])
							if err != nil || rank < a1MinAuthorityRank || rank > a1MaxAuthorityRank {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      aField,
									Message:    fmt.Sprintf("%s %s field %s must be an integer between 1 and 1000", receipt, formatRecordKey(parts), aField),
								})
							}
						}
						if bindingDomains != nil {
							bDomKeys := make([]string, 0, len(bindingDomains))
							for d := range bindingDomains {
								bDomKeys = append(bDomKeys, d)
							}
							sort.Strings(bDomKeys)
							for _, dom := range bDomKeys {
								if _, hasRank := authMap[dom]; !hasRank {
									issues = append(issues, IntegrityIssue{
										Code:       "invalid_json",
										Collection: receipt,
										Key:        parts,
										Field:      bPrefix + ".domainAuthority." + dom,
										Message:    fmt.Sprintf("%s %s missing authority rank for binding domain %q", receipt, formatRecordKey(parts), dom),
									})
								}
							}
						}
					}
				}

				if rawBVP, ok := bf["valuationPolicy"]; ok && !bfNull["valuationPolicy"] {
					var bvp string
					if err := json.Unmarshal(rawBVP, &bvp); err != nil || !isValidA1ValuationPolicy(bvp) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      bPrefix + ".valuationPolicy",
							Message:    fmt.Sprintf("%s %s has invalid %s.valuationPolicy", receipt, formatRecordKey(parts), bPrefix),
						})
					}
				}
				if rawBMSD, ok := bf["maxStaleDays"]; ok && !bfNull["maxStaleDays"] {
					if _, err := parseExactNonNegativeInt64(rawBMSD); err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      bPrefix + ".maxStaleDays",
							Message:    fmt.Sprintf("%s %s field %s.maxStaleDays must be a nonnegative integer", receipt, formatRecordKey(parts), bPrefix),
						})
					}
				}
			}
		}
	}

	if rawDMSD, ok := rawFields["defaultMaxStaleDays"]; ok && !nullField["defaultMaxStaleDays"] {
		if _, err := parseExactNonNegativeInt64(rawDMSD); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "defaultMaxStaleDays",
				Message:    fmt.Sprintf("%s %s field defaultMaxStaleDays must be a nonnegative integer", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawPaused, ok := rawFields["paused"]; ok && !nullField["paused"] {
		var paused bool
		if err := json.Unmarshal(rawPaused, &paused); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "paused",
				Message:    fmt.Sprintf("%s %s field paused must be a boolean", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawNotes, ok := rawFields["notes"]; ok && !nullField["notes"] {
		var notes string
		if err := json.Unmarshal(rawNotes, &notes); err != nil || !isValidA1MultilineNote(notes, a1DataSourceMaxNotesBytes) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "notes",
				Message:    fmt.Sprintf("%s %s has invalid notes", receipt, formatRecordKey(parts)),
			})
		}
	}

	return issues
}

func validateSyncCoveragePayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "payload",
			Message:    fmt.Sprintf("%s %s payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "", rawFields, a1SyncCoverageAllowedFields)

	var idVal, sourceIDVal, domainVal, targetRefVal, statusVal string
	var idValid, sourceIDValid, domainValid, targetRefValid bool

	if rawID, ok := rawFields["id"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s missing required field id", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["id"] {
		if err := json.Unmarshal(rawID, &idVal); err != nil || !isValidA1SyncCoverageKey(idVal) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s has invalid id", receipt, formatRecordKey(parts)),
			})
		} else {
			idValid = true
			if len(parts) > 0 && idVal != parts[0] {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "id",
					Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), idVal, parts[0]),
				})
			}
		}
	}

	if rawSrc, ok := rawFields["sourceId"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "sourceId",
			Message:    fmt.Sprintf("%s %s missing required field sourceId", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["sourceId"] {
		if err := json.Unmarshal(rawSrc, &sourceIDVal); err != nil || !isValidA1DataSourceID(sourceIDVal) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "sourceId",
				Message:    fmt.Sprintf("%s %s has invalid sourceId", receipt, formatRecordKey(parts)),
			})
		} else {
			sourceIDValid = true
		}
	}

	if rawDom, ok := rawFields["domain"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "domain",
			Message:    fmt.Sprintf("%s %s missing required field domain", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["domain"] {
		if err := json.Unmarshal(rawDom, &domainVal); err != nil || !isValidA1Domain(domainVal) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "domain",
				Message:    fmt.Sprintf("%s %s has invalid domain", receipt, formatRecordKey(parts)),
			})
		} else {
			domainValid = true
		}
	}

	if rawTR, ok := rawFields["targetRef"]; ok && !nullField["targetRef"] {
		if err := json.Unmarshal(rawTR, &targetRefVal); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "targetRef",
				Message:    fmt.Sprintf("%s %s field targetRef must be a string", receipt, formatRecordKey(parts)),
			})
		} else if _, _, err := parseCanonicalA1SourceTargetRef(targetRefVal); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "targetRef",
				Message:    fmt.Sprintf("%s %s has invalid targetRef: %v", receipt, formatRecordKey(parts), err),
			})
		} else if domainValid && isA1GlobalDomain(domainVal) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "targetRef",
				Message:    fmt.Sprintf("%s %s targetRef must be omitted for global domain %q", receipt, formatRecordKey(parts), domainVal),
			})
		} else {
			targetRefValid = true
		}
	} else if !ok {
		targetRefValid = true
	}

	if idValid && sourceIDValid && domainValid && targetRefValid {
		scope := "*"
		if targetRefVal != "" {
			scope = targetRefVal
		}
		wantID := sourceIDVal + "|" + domainVal + "|" + scope
		if idVal != wantID {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s payload id %q does not match canonical composite key %q", receipt, formatRecordKey(parts), idVal, wantID),
			})
		}
	}

	if rawStatus, ok := rawFields["status"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "status",
			Message:    fmt.Sprintf("%s %s missing required field status", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["status"] {
		if err := json.Unmarshal(rawStatus, &statusVal); err != nil || !isValidA1SyncCoverageStatus(statusVal) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "status",
				Message:    fmt.Sprintf("%s %s has invalid status", receipt, formatRecordKey(parts)),
			})
			statusVal = ""
		}
	}

	var coveredFrom, coveredThrough string
	hasFrom := false
	hasThrough := false
	if rawFrom, ok := rawFields["coveredFrom"]; ok && !nullField["coveredFrom"] {
		hasFrom = true
		d, iss := validateC6CivilDate(receipt, parts, "coveredFrom", rawFrom)
		if iss != nil {
			issues = append(issues, *iss)
		} else {
			coveredFrom = d
		}
	}
	if rawThrough, ok := rawFields["coveredThrough"]; ok && !nullField["coveredThrough"] {
		hasThrough = true
		d, iss := validateC6CivilDate(receipt, parts, "coveredThrough", rawThrough)
		if iss != nil {
			issues = append(issues, *iss)
		} else {
			coveredThrough = d
		}
	}
	if hasFrom && !hasThrough {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "coveredThrough",
			Message:    fmt.Sprintf("%s %s coveredThrough is required when coveredFrom is supplied", receipt, formatRecordKey(parts)),
		})
	} else if !hasFrom && hasThrough {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "coveredFrom",
			Message:    fmt.Sprintf("%s %s coveredFrom is required when coveredThrough is supplied", receipt, formatRecordKey(parts)),
		})
	} else if coveredFrom != "" && coveredThrough != "" && coveredFrom > coveredThrough {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "coveredThrough",
			Message:    fmt.Sprintf("%s %s coveredThrough %s precedes coveredFrom %s", receipt, formatRecordKey(parts), coveredThrough, coveredFrom),
		})
	}

	if rawWindows, ok := rawFields["coveredWindows"]; ok && !nullField["coveredWindows"] {
		var wItems []json.RawMessage
		if err := json.Unmarshal(rawWindows, &wItems); err != nil || wItems == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "coveredWindows",
				Message:    fmt.Sprintf("%s %s field coveredWindows must be a JSON array", receipt, formatRecordKey(parts)),
			})
		} else {
			type win struct{ from, through string }
			parsed := make([]win, 0, len(wItems))
			allValid := true
			for i, item := range wItems {
				wPrefix := fmt.Sprintf("coveredWindows[%d]", i)
				var wf map[string]json.RawMessage
				if err := json.Unmarshal(item, &wf); err != nil || wf == nil {
					allValid = false
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      wPrefix,
						Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), wPrefix),
					})
					continue
				}
				wfNull, wfIssues := checkC6ObjectFields(receipt, parts, wPrefix, wf, a1DateRangeAllowedFields)
				issues = append(issues, wfIssues...)
				var fDate, tDate string
				if rf, ok := wf["from"]; !ok {
					allValid = false
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      wPrefix + ".from",
						Message:    fmt.Sprintf("%s %s missing required field %s.from", receipt, formatRecordKey(parts), wPrefix),
					})
				} else if !wfNull["from"] {
					d, iss := validateC6CivilDate(receipt, parts, wPrefix+".from", rf)
					if iss != nil {
						allValid = false
						issues = append(issues, *iss)
					} else {
						fDate = d
					}
				}
				if rt, ok := wf["through"]; !ok {
					allValid = false
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      wPrefix + ".through",
						Message:    fmt.Sprintf("%s %s missing required field %s.through", receipt, formatRecordKey(parts), wPrefix),
					})
				} else if !wfNull["through"] {
					d, iss := validateC6CivilDate(receipt, parts, wPrefix+".through", rt)
					if iss != nil {
						allValid = false
						issues = append(issues, *iss)
					} else {
						tDate = d
					}
				}
				if fDate != "" && tDate != "" {
					if fDate > tDate {
						allValid = false
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      wPrefix + ".through",
							Message:    fmt.Sprintf("%s %s field %s.through %s precedes from %s", receipt, formatRecordKey(parts), wPrefix, tDate, fDate),
						})
					} else {
						parsed = append(parsed, win{from: fDate, through: tDate})
					}
				}
			}
			if allValid && len(parsed) > 0 {
				sort.Slice(parsed, func(i, j int) bool {
					if parsed[i].from != parsed[j].from {
						return parsed[i].from < parsed[j].from
					}
					return parsed[i].through < parsed[j].through
				})
				for i := 1; i < len(parsed); i++ {
					if parsed[i].from <= parsed[i-1].through {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      fmt.Sprintf("coveredWindows[%d]", i),
							Message:    fmt.Sprintf("%s %s coveredWindows must be disjoint and coalesced", receipt, formatRecordKey(parts)),
						})
					}
				}
				if coveredFrom != parsed[0].from {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "coveredFrom",
						Message:    fmt.Sprintf("%s %s coveredFrom %q must match earliest covered window %q", receipt, formatRecordKey(parts), coveredFrom, parsed[0].from),
					})
				}
				if coveredThrough != parsed[len(parsed)-1].through {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "coveredThrough",
						Message:    fmt.Sprintf("%s %s coveredThrough %q must match latest covered window %q", receipt, formatRecordKey(parts), coveredThrough, parsed[len(parsed)-1].through),
					})
				}
			}
		}
	}

	if rawGaps, ok := rawFields["gaps"]; ok && !nullField["gaps"] {
		var gItems []json.RawMessage
		if err := json.Unmarshal(rawGaps, &gItems); err != nil || gItems == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "gaps",
				Message:    fmt.Sprintf("%s %s field gaps must be a JSON array", receipt, formatRecordKey(parts)),
			})
		} else {
			for i, item := range gItems {
				gPrefix := fmt.Sprintf("gaps[%d]", i)
				var gf map[string]json.RawMessage
				if err := json.Unmarshal(item, &gf); err != nil || gf == nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      gPrefix,
						Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), gPrefix),
					})
					continue
				}
				gfNull, gfIssues := checkC6ObjectFields(receipt, parts, gPrefix, gf, a1CoverageGapAllowedFields)
				issues = append(issues, gfIssues...)
				var fDate, tDate string
				if rf, ok := gf["from"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      gPrefix + ".from",
						Message:    fmt.Sprintf("%s %s missing required field %s.from", receipt, formatRecordKey(parts), gPrefix),
					})
				} else if !gfNull["from"] {
					d, iss := validateC6CivilDate(receipt, parts, gPrefix+".from", rf)
					if iss != nil {
						issues = append(issues, *iss)
					} else {
						fDate = d
					}
				}
				if rt, ok := gf["through"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      gPrefix + ".through",
						Message:    fmt.Sprintf("%s %s missing required field %s.through", receipt, formatRecordKey(parts), gPrefix),
					})
				} else if !gfNull["through"] {
					d, iss := validateC6CivilDate(receipt, parts, gPrefix+".through", rt)
					if iss != nil {
						issues = append(issues, *iss)
					} else {
						tDate = d
					}
				}
				if fDate != "" && tDate != "" && fDate > tDate {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      gPrefix + ".through",
						Message:    fmt.Sprintf("%s %s field %s.through %s precedes from %s", receipt, formatRecordKey(parts), gPrefix, tDate, fDate),
					})
				}
				if rr, ok := gf["reason"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      gPrefix + ".reason",
						Message:    fmt.Sprintf("%s %s missing required field %s.reason", receipt, formatRecordKey(parts), gPrefix),
					})
				} else if !gfNull["reason"] {
					var reason string
					if err := json.Unmarshal(rr, &reason); err != nil || !isValidA1CoverageGapReason(reason) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      gPrefix + ".reason",
							Message:    fmt.Sprintf("%s %s has invalid %s.reason", receipt, formatRecordKey(parts), gPrefix),
						})
					}
				}
			}
		}
	}

	if rawLast, ok := rawFields["lastSyncedAt"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "lastSyncedAt",
			Message:    fmt.Sprintf("%s %s missing required field lastSyncedAt", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["lastSyncedAt"] {
		if _, iss := validateA1RecordedAt(receipt, parts, "lastSyncedAt", rawLast); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawLastSucc, ok := rawFields["lastSuccessfulSyncAt"]; ok && !nullField["lastSuccessfulSyncAt"] {
		if _, iss := validateA1RecordedAt(receipt, parts, "lastSuccessfulSyncAt", rawLastSucc); iss != nil {
			issues = append(issues, *iss)
		}
	}

	var newCount int64
	hasNewCount := false
	if rawNew, ok := rawFields["newRecordCount"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "newRecordCount",
			Message:    fmt.Sprintf("%s %s missing required field newRecordCount", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["newRecordCount"] {
		v, err := parseExactNonNegativeInt64(rawNew)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "newRecordCount",
				Message:    fmt.Sprintf("%s %s field newRecordCount must be a nonnegative integer", receipt, formatRecordKey(parts)),
			})
		} else {
			newCount = v
			hasNewCount = true
		}
	}

	if rawUnchanged, ok := rawFields["unchangedRecordCount"]; ok && !nullField["unchangedRecordCount"] {
		if _, err := parseExactNonNegativeInt64(rawUnchanged); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "unchangedRecordCount",
				Message:    fmt.Sprintf("%s %s field unchangedRecordCount must be a nonnegative integer", receipt, formatRecordKey(parts)),
			})
		}
	}

	var errorCodeVal string
	if rawErrCode, ok := rawFields["errorCode"]; ok && !nullField["errorCode"] {
		if err := json.Unmarshal(rawErrCode, &errorCodeVal); err != nil || !isValidA1BoundedSingleLine(errorCodeVal, a1SyncCoverageMaxErrorCodeBytes, false) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "errorCode",
				Message:    fmt.Sprintf("%s %s has invalid errorCode", receipt, formatRecordKey(parts)),
			})
			errorCodeVal = ""
		}
	}

	if statusVal == "no_activity" {
		if hasNewCount && newCount != 0 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "newRecordCount",
				Message:    fmt.Sprintf("%s %s newRecordCount must be 0 when status is no_activity", receipt, formatRecordKey(parts)),
			})
		}
		if errorCodeVal != "" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "errorCode",
				Message:    fmt.Sprintf("%s %s errorCode must be omitted when status is no_activity", receipt, formatRecordKey(parts)),
			})
		}
	}
	if (statusVal == "partial_failure" || statusVal == "unavailable") && errorCodeVal == "" {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "errorCode",
			Message:    fmt.Sprintf("%s %s errorCode is required when status is %s", receipt, formatRecordKey(parts), statusVal),
		})
	}

	if rawErrMsg, ok := rawFields["errorMessage"]; ok && !nullField["errorMessage"] {
		var msg string
		if err := json.Unmarshal(rawErrMsg, &msg); err != nil || !isValidA1MultilineNote(msg, a1SyncCoverageMaxErrorMessageBytes) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "errorMessage",
				Message:    fmt.Sprintf("%s %s has invalid errorMessage", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawCursor, ok := rawFields["resumeCursor"]; ok && !nullField["resumeCursor"] {
		var cur string
		if err := json.Unmarshal(rawCursor, &cur); err != nil || !isValidA1BoundedSingleLine(cur, a1SyncCoverageMaxResumeCursorBytes, false) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "resumeCursor",
				Message:    fmt.Sprintf("%s %s has invalid resumeCursor", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawDoc, ok := rawFields["sourceDocId"]; ok && !nullField["sourceDocId"] {
		var docID string
		if err := json.Unmarshal(rawDoc, &docID); err != nil || !isValidC6DocumentID(docID) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "sourceDocId",
				Message:    fmt.Sprintf("%s %s has invalid sourceDocId", receipt, formatRecordKey(parts)),
			})
		}
	}

	return issues
}

func validateSourceRecordPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "payload",
			Message:    fmt.Sprintf("%s %s payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "", rawFields, a1SourceRecordAllowedFields)

	var idVal, sourceIDVal, domainVal, extIDVal string
	var idValid, sourceIDValid, domainValid, extIDValid bool

	if rawID, ok := rawFields["id"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s missing required field id", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["id"] {
		if err := json.Unmarshal(rawID, &idVal); err != nil || !isValidA1SourceRecordKey(idVal) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s has invalid id", receipt, formatRecordKey(parts)),
			})
		} else {
			idValid = true
			if len(parts) > 0 && idVal != parts[0] {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "id",
					Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), idVal, parts[0]),
				})
			}
		}
	}

	if rawSrc, ok := rawFields["sourceId"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "sourceId",
			Message:    fmt.Sprintf("%s %s missing required field sourceId", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["sourceId"] {
		if err := json.Unmarshal(rawSrc, &sourceIDVal); err != nil || !isValidA1DataSourceID(sourceIDVal) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "sourceId",
				Message:    fmt.Sprintf("%s %s has invalid sourceId", receipt, formatRecordKey(parts)),
			})
		} else {
			sourceIDValid = true
		}
	}

	if rawExt, ok := rawFields["externalRecordId"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "externalRecordId",
			Message:    fmt.Sprintf("%s %s missing required field externalRecordId", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["externalRecordId"] {
		if err := json.Unmarshal(rawExt, &extIDVal); err != nil || !isValidA1ExternalID(extIDVal, a1SourceRecordMaxExternalIDBytes) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "externalRecordId",
				Message:    fmt.Sprintf("%s %s has invalid externalRecordId", receipt, formatRecordKey(parts)),
			})
		} else {
			extIDValid = true
		}
	}

	if rawDom, ok := rawFields["domain"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "domain",
			Message:    fmt.Sprintf("%s %s missing required field domain", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["domain"] {
		if err := json.Unmarshal(rawDom, &domainVal); err != nil || !isValidA1Domain(domainVal) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "domain",
				Message:    fmt.Sprintf("%s %s has invalid domain", receipt, formatRecordKey(parts)),
			})
		} else {
			domainValid = true
		}
	}

	if idValid && sourceIDValid && domainValid && extIDValid {
		wantID := sourceIDVal + "|" + domainVal + "|" + encodeA1PercentUnreserved(extIDVal)
		if idVal != wantID {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s payload id %q does not match canonical composite key %q", receipt, formatRecordKey(parts), idVal, wantID),
			})
		}
	}

	if rawTR, ok := rawFields["targetRef"]; ok && !nullField["targetRef"] {
		var tr string
		if err := json.Unmarshal(rawTR, &tr); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "targetRef",
				Message:    fmt.Sprintf("%s %s field targetRef must be a string", receipt, formatRecordKey(parts)),
			})
		} else if _, _, err := parseCanonicalA1SourceTargetRef(tr); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "targetRef",
				Message:    fmt.Sprintf("%s %s has invalid targetRef: %v", receipt, formatRecordKey(parts), err),
			})
		} else if domainValid && isA1GlobalDomain(domainVal) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "targetRef",
				Message:    fmt.Sprintf("%s %s targetRef must be omitted for global domain %q", receipt, formatRecordKey(parts), domainVal),
			})
		}
	}

	if rawState, ok := rawFields["lifecycleState"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "lifecycleState",
			Message:    fmt.Sprintf("%s %s missing required field lifecycleState", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["lifecycleState"] {
		var st string
		if err := json.Unmarshal(rawState, &st); err != nil || !isValidA1LifecycleState(st) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "lifecycleState",
				Message:    fmt.Sprintf("%s %s has invalid lifecycleState", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawRep, ok := rawFields["replacesPendingExternalId"]; ok && !nullField["replacesPendingExternalId"] {
		var rep string
		if err := json.Unmarshal(rawRep, &rep); err != nil || !isValidA1ExternalID(rep, a1SourceRecordMaxExternalIDBytes) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "replacesPendingExternalId",
				Message:    fmt.Sprintf("%s %s has invalid replacesPendingExternalId", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawProm, ok := rawFields["promotedToExternalId"]; ok && !nullField["promotedToExternalId"] {
		var prom string
		if err := json.Unmarshal(rawProm, &prom); err != nil || !isValidA1ExternalID(prom, a1SourceRecordMaxExternalIDBytes) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "promotedToExternalId",
				Message:    fmt.Sprintf("%s %s has invalid promotedToExternalId", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawEff, ok := rawFields["effectiveDate"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "effectiveDate",
			Message:    fmt.Sprintf("%s %s missing required field effectiveDate", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["effectiveDate"] {
		if _, iss := validateC6CivilDate(receipt, parts, "effectiveDate", rawEff); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawAuth, ok := rawFields["authorizedDate"]; ok && !nullField["authorizedDate"] {
		if _, iss := validateC6CivilDate(receipt, parts, "authorizedDate", rawAuth); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawObs, ok := rawFields["observedAt"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "observedAt",
			Message:    fmt.Sprintf("%s %s missing required field observedAt", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["observedAt"] {
		if _, iss := validateA1RecordedAt(receipt, parts, "observedAt", rawObs); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawImp, ok := rawFields["importedAt"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "importedAt",
			Message:    fmt.Sprintf("%s %s missing required field importedAt", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["importedAt"] {
		if _, iss := validateA1RecordedAt(receipt, parts, "importedAt", rawImp); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawDoc, ok := rawFields["sourceDocId"]; ok && !nullField["sourceDocId"] {
		var docID string
		if err := json.Unmarshal(rawDoc, &docID); err != nil || !isValidC6DocumentID(docID) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "sourceDocId",
				Message:    fmt.Sprintf("%s %s has invalid sourceDocId", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawVP, ok := rawFields["valuationPolicy"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "valuationPolicy",
			Message:    fmt.Sprintf("%s %s missing required field valuationPolicy", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["valuationPolicy"] {
		var vp string
		if err := json.Unmarshal(rawVP, &vp); err != nil || !isValidA1ValuationPolicy(vp) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "valuationPolicy",
				Message:    fmt.Sprintf("%s %s has invalid valuationPolicy", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawRank, ok := rawFields["authorityRank"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "authorityRank",
			Message:    fmt.Sprintf("%s %s missing required field authorityRank", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["authorityRank"] {
		rank, err := parseExactPositiveInt64(rawRank)
		if err != nil || rank < a1MinAuthorityRank || rank > a1MaxAuthorityRank {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "authorityRank",
				Message:    fmt.Sprintf("%s %s field authorityRank must be an integer between 1 and 1000", receipt, formatRecordKey(parts)),
			})
		}
	}

	var (
		amountCents int64
		hasAmount   bool
	)
	if rawAmt, ok := rawFields["amount"]; ok && !nullField["amount"] {
		parsedAmt, err := parseStoredSignedUSD(rawAmt)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "amount",
				Message:    fmt.Sprintf("%s %s has invalid amount: %v", receipt, formatRecordKey(parts), err),
			})
		} else {
			amountCents = parsedAmt
			hasAmount = true
		}
	}

	if rawRef, ok := rawFields["canonicalRecordRef"]; ok && !nullField["canonicalRecordRef"] {
		var ref string
		if err := json.Unmarshal(rawRef, &ref); err != nil || !isValidA1BoundedSingleLine(ref, a1SourceRecordMaxCanonicalRefBytes, false) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "canonicalRecordRef",
				Message:    fmt.Sprintf("%s %s has invalid canonicalRecordRef", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawDigest, ok := rawFields["payloadDigest"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "payloadDigest",
			Message:    fmt.Sprintf("%s %s missing required field payloadDigest", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["payloadDigest"] {
		var digest string
		if err := json.Unmarshal(rawDigest, &digest); err != nil || !isLowerHex64(digest) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "payloadDigest",
				Message:    fmt.Sprintf("%s %s payloadDigest must be a 64-character lowercase hex SHA-256 digest", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawProv, ok := rawFields["fieldProvenance"]; ok && !nullField["fieldProvenance"] {
		var provMap map[string]json.RawMessage
		if err := json.Unmarshal(rawProv, &provMap); err != nil || provMap == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "fieldProvenance",
				Message:    fmt.Sprintf("%s %s field fieldProvenance must be a JSON object", receipt, formatRecordKey(parts)),
			})
		} else {
			keys := make([]string, 0, len(provMap))
			for k := range provMap {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, fpKey := range keys {
				fpPrefix := "fieldProvenance." + fpKey
				if strings.TrimSpace(fpKey) == "" || strings.TrimSpace(fpKey) != fpKey || strings.IndexFunc(fpKey, unicode.IsControl) >= 0 {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fpPrefix,
						Message:    fmt.Sprintf("%s %s has invalid fieldProvenance key %q", receipt, formatRecordKey(parts), fpKey),
					})
					continue
				}
				var ef map[string]json.RawMessage
				if err := json.Unmarshal(provMap[fpKey], &ef); err != nil || ef == nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fpPrefix,
						Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), fpPrefix),
					})
					continue
				}
				efNull, efIssues := checkC6ObjectFields(receipt, parts, fpPrefix, ef, a1FieldProvenanceEntryAllowedFields)
				issues = append(issues, efIssues...)

				if rawESrc, ok := ef["sourceId"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fpPrefix + ".sourceId",
						Message:    fmt.Sprintf("%s %s missing required field %s.sourceId", receipt, formatRecordKey(parts), fpPrefix),
					})
				} else if !efNull["sourceId"] {
					var s string
					if err := json.Unmarshal(rawESrc, &s); err != nil || !isValidA1DataSourceID(s) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      fpPrefix + ".sourceId",
							Message:    fmt.Sprintf("%s %s has invalid %s.sourceId", receipt, formatRecordKey(parts), fpPrefix),
						})
					}
				}
				if rawEExt, ok := ef["externalRecordId"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fpPrefix + ".externalRecordId",
						Message:    fmt.Sprintf("%s %s missing required field %s.externalRecordId", receipt, formatRecordKey(parts), fpPrefix),
					})
				} else if !efNull["externalRecordId"] {
					var s string
					if err := json.Unmarshal(rawEExt, &s); err != nil || !isValidA1ExternalID(s, a1SourceRecordMaxExternalIDBytes) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      fpPrefix + ".externalRecordId",
							Message:    fmt.Sprintf("%s %s has invalid %s.externalRecordId", receipt, formatRecordKey(parts), fpPrefix),
						})
					}
				}
				if rawEObs, ok := ef["observedAt"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fpPrefix + ".observedAt",
						Message:    fmt.Sprintf("%s %s missing required field %s.observedAt", receipt, formatRecordKey(parts), fpPrefix),
					})
				} else if !efNull["observedAt"] {
					if _, iss := validateA1RecordedAt(receipt, parts, fpPrefix+".observedAt", rawEObs); iss != nil {
						issues = append(issues, *iss)
					}
				}
				if rawEEff, ok := ef["effectiveDate"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fpPrefix + ".effectiveDate",
						Message:    fmt.Sprintf("%s %s missing required field %s.effectiveDate", receipt, formatRecordKey(parts), fpPrefix),
					})
				} else if !efNull["effectiveDate"] {
					if _, iss := validateC6CivilDate(receipt, parts, fpPrefix+".effectiveDate", rawEEff); iss != nil {
						issues = append(issues, *iss)
					}
				}
				if rawEVP, ok := ef["valuationPolicy"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fpPrefix + ".valuationPolicy",
						Message:    fmt.Sprintf("%s %s missing required field %s.valuationPolicy", receipt, formatRecordKey(parts), fpPrefix),
					})
				} else if !efNull["valuationPolicy"] {
					var vp string
					if err := json.Unmarshal(rawEVP, &vp); err != nil || !isValidA1ValuationPolicy(vp) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      fpPrefix + ".valuationPolicy",
							Message:    fmt.Sprintf("%s %s has invalid %s.valuationPolicy", receipt, formatRecordKey(parts), fpPrefix),
						})
					}
				}
				if rawERank, ok := ef["authorityRank"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fpPrefix + ".authorityRank",
						Message:    fmt.Sprintf("%s %s missing required field %s.authorityRank", receipt, formatRecordKey(parts), fpPrefix),
					})
				} else if !efNull["authorityRank"] {
					rank, err := parseExactPositiveInt64(rawERank)
					if err != nil || rank < a1MinAuthorityRank || rank > a1MaxAuthorityRank {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      fpPrefix + ".authorityRank",
							Message:    fmt.Sprintf("%s %s field %s.authorityRank must be an integer between 1 and 1000", receipt, formatRecordKey(parts), fpPrefix),
						})
					}
				}
				if rawEDoc, ok := ef["sourceDocId"]; ok && !efNull["sourceDocId"] {
					var docID string
					if err := json.Unmarshal(rawEDoc, &docID); err != nil || !isValidC6DocumentID(docID) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      fpPrefix + ".sourceDocId",
							Message:    fmt.Sprintf("%s %s has invalid %s.sourceDocId", receipt, formatRecordKey(parts), fpPrefix),
						})
					}
				}
			}
		}
	}

	if rawPB, ok := rawFields["payrollBreakdown"]; ok && !nullField["payrollBreakdown"] {
		if domainValid && domainVal != "payroll" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "payrollBreakdown",
				Message:    fmt.Sprintf("%s %s payrollBreakdown is only permitted for domain payroll", receipt, formatRecordKey(parts)),
			})
		} else {
			issues = append(issues, validateA1PayrollBreakdown(receipt, parts, rawPB, hasAmount, amountCents)...)
		}
	}

	return issues
}

func validateA1PayrollBreakdown(receipt string, parts []string, rawPB json.RawMessage, hasAmount bool, amountCents int64) []IntegrityIssue {
	var pf map[string]json.RawMessage
	if err := json.Unmarshal(rawPB, &pf); err != nil || pf == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "payrollBreakdown",
			Message:    fmt.Sprintf("%s %s field payrollBreakdown must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	pfNull, issues := checkC6ObjectFields(receipt, parts, "payrollBreakdown", pf, a1PayrollSourceBreakdownAllowedFields)

	if rawEmp, ok := pf["employer"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "payrollBreakdown.employer",
			Message:    fmt.Sprintf("%s %s missing required field payrollBreakdown.employer", receipt, formatRecordKey(parts)),
		})
	} else if !pfNull["employer"] {
		var emp string
		if err := json.Unmarshal(rawEmp, &emp); err != nil || !isValidA1BoundedSingleLine(emp, 160, false) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "payrollBreakdown.employer",
				Message:    fmt.Sprintf("%s %s has invalid payrollBreakdown.employer", receipt, formatRecordKey(parts)),
			})
		}
	}

	var (
		grossCents int64
		grossOK    bool
		netCents   int64
		netOK      bool
	)
	if rawGross, ok := pf["grossPay"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "payrollBreakdown.grossPay",
			Message:    fmt.Sprintf("%s %s missing required field payrollBreakdown.grossPay", receipt, formatRecordKey(parts)),
		})
	} else if !pfNull["grossPay"] {
		c, err := parseStoredSignedUSD(rawGross)
		if err != nil || c < 0 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "payrollBreakdown.grossPay",
				Message:    fmt.Sprintf("%s %s has invalid payrollBreakdown.grossPay", receipt, formatRecordKey(parts)),
			})
		} else {
			grossCents = c
			grossOK = true
		}
	}

	if rawNet, ok := pf["netPay"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "payrollBreakdown.netPay",
			Message:    fmt.Sprintf("%s %s missing required field payrollBreakdown.netPay", receipt, formatRecordKey(parts)),
		})
	} else if !pfNull["netPay"] {
		c, err := parseStoredSignedUSD(rawNet)
		if err != nil || c < 0 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "payrollBreakdown.netPay",
				Message:    fmt.Sprintf("%s %s has invalid payrollBreakdown.netPay", receipt, formatRecordKey(parts)),
			})
		} else {
			netCents = c
			netOK = true
			if !hasAmount || netCents != amountCents {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "payrollBreakdown.netPay",
					Message:    fmt.Sprintf("%s %s payrollBreakdown.netPay must equal SourceRecord amount", receipt, formatRecordKey(parts)),
				})
			}
		}
	}

	var deductionSum int64
	anyItemized := false
	deductionsOK := true
	for _, field := range []string{
		"federalTaxWithheld",
		"stateTaxWithheld",
		"socialSecurityTax",
		"medicareTax",
		"preTaxRetirement",
		"rothRetirement",
		"hsaContribution",
		"healthInsurance",
		"otherDeductions",
	} {
		rawDed, ok := pf[field]
		if !ok || pfNull[field] {
			continue
		}
		anyItemized = true
		c, err := parseStoredSignedUSD(rawDed)
		if err != nil || c < 0 {
			deductionsOK = false
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "payrollBreakdown." + field,
				Message:    fmt.Sprintf("%s %s has invalid payrollBreakdown.%s", receipt, formatRecordKey(parts), field),
			})
			continue
		}
		if c > math.MaxInt64-deductionSum {
			deductionsOK = false
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "payrollBreakdown." + field,
				Message:    fmt.Sprintf("%s %s payrollBreakdown deductions overflow", receipt, formatRecordKey(parts)),
			})
			continue
		}
		deductionSum += c
	}

	if grossOK && netOK && deductionsOK {
		if anyItemized {
			if grossCents-deductionSum != netCents {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "payrollBreakdown.netPay",
					Message:    fmt.Sprintf("%s %s payrollBreakdown.netPay must equal grossPay minus itemized deductions", receipt, formatRecordKey(parts)),
				})
			}
		} else if netCents > grossCents {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "payrollBreakdown.netPay",
				Message:    fmt.Sprintf("%s %s payrollBreakdown.netPay cannot exceed grossPay", receipt, formatRecordKey(parts)),
			})
		}
	}

	return issues
}
