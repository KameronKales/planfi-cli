package storage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	taxYearPositionMinYear               = 1900
	taxYearPositionMaxYear               = 2199
	taxYearPositionMaxAmountCents  int64 = 100_000_000_000 // $1,000,000,000.00
	taxYearPositionMaxPayments           = 64
	taxYearPositionMaxWithholdings       = 64
	taxYearPositionMaxDocumentRefs       = 100
	taxYearPositionMaxFITIDRunes         = 128
	taxYearPositionMaxEarnerRunes        = 64
	taxYearPositionMaxPaymentNotes       = 512
	taxYearPositionMaxNotesBytes         = 2048

	storageBIP39MinPhraseWords = 12
	storageBIP39MinWordLen     = 3
	storageBIP39MaxWordLen     = 8
)

var (
	taxYearPositionAllowedFields = map[string]struct{}{
		"taxYear":                        {},
		"filingStatus":                   {},
		"priorYearSafeHarbor":            {},
		"carryforwards":                  {},
		"estimatedTaxPayments":           {},
		"withholdingSnapshots":           {},
		"deductionsAndCredits":           {},
		"estimatedCurrentYearFederalTax": {},
		"documentRefIds":                 {},
		"notes":                          {},
	}
	taxYearPriorSafeHarborAllowedFields = map[string]struct{}{
		"returnFiled":         {},
		"totalTax":            {},
		"agi":                 {},
		"sourceDocumentRefId": {},
	}
	taxYearCarryforwardsAllowedFields = map[string]struct{}{
		"shortTermCapitalLoss": {},
		"longTermCapitalLoss":  {},
		"charitableDeduction":  {},
		"passiveActivityLoss":  {},
		"sourceDocumentRefId":  {},
	}
	taxYearEstimatedPaymentAllowedFields = map[string]struct{}{
		"id":               {},
		"jurisdiction":     {},
		"stateCode":        {},
		"quarter":          {},
		"paymentDate":      {},
		"amount":           {},
		"bankPostingFitid": {},
		"documentRefId":    {},
		"notes":            {},
	}
	taxYearWithholdingSnapshotAllowedFields = map[string]struct{}{
		"id":                         {},
		"source":                     {},
		"jurisdiction":               {},
		"stateCode":                  {},
		"asOf":                       {},
		"grossIncome":                {},
		"taxWithheld":                {},
		"additionalMedicareWithheld": {},
		"earnerId":                   {},
		"documentRefId":              {},
	}
	taxYearDeductionsAndCreditsAllowedFields = map[string]struct{}{
		"aboveTheLineDeductions":        {},
		"stateAndLocalTaxesPaid":        {},
		"nonBrokerageCharitableCash":    {},
		"nonBrokerageCharitableNonCash": {},
		"otherItemizedDeductions":       {},
		"nonrefundableTaxCredits":       {},
		"refundableTaxCredits":          {},
	}

	validTaxYearUSStateCodes = map[string]struct{}{
		"AL": {}, "AK": {}, "AZ": {}, "AR": {}, "CA": {}, "CO": {}, "CT": {}, "DE": {}, "DC": {}, "FL": {},
		"GA": {}, "HI": {}, "ID": {}, "IL": {}, "IN": {}, "IA": {}, "KS": {}, "KY": {}, "LA": {}, "ME": {},
		"MD": {}, "MA": {}, "MI": {}, "MN": {}, "MS": {}, "MO": {}, "MT": {}, "NE": {}, "NV": {}, "NH": {},
		"NJ": {}, "NM": {}, "NY": {}, "NC": {}, "ND": {}, "OH": {}, "OK": {}, "OR": {}, "PA": {}, "RI": {},
		"SC": {}, "SD": {}, "TN": {}, "TX": {}, "UT": {}, "VT": {}, "VA": {}, "WA": {}, "WV": {}, "WI": {},
		"WY": {},
	}

	storageSecretPEMPrivateKeyRe  = regexp.MustCompile(`(?i)-----(?:BEGIN|END)(?:\s+[A-Z0-9-]+)*\s+PRIVATE\s+KEY(?:\s+BLOCK)?-----`)
	storageSecretHDPrivateKeyRe   = regexp.MustCompile(`(?:^|[^A-Za-z0-9])(?:xprv|yprv|zprv|tprv|Lprv|Kprv|Yprv|Zprv|uprv|vprv|Uprv|Vprv)[1-9A-HJ-NP-Za-km-z]{40,}(?:$|[^A-Za-z0-9])`)
	storageSecretWIFPrivateKeyRe  = regexp.MustCompile(`(?:^|[^A-Za-z0-9])[5KL][1-9A-HJ-NP-Za-km-z]{50,51}(?:$|[^A-Za-z0-9])`)
	storageSecretNostrKeyRe       = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])nsec1[02-9ac-hj-np-z]{50,}(?:$|[^A-Za-z0-9])`)
	storageSecretAgeKeyRe         = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])AGE-SECRET-KEY-1[A-Z0-9]{50,}(?:$|[^A-Za-z0-9])`)
	storageSecretHex256KeyRe      = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:0x)?[0-9a-f]{64}(?:$|[^A-Za-z0-9])`)
	storageSecretExplicitLabelRe  = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:seed[\s_-]*phrase|recovery[\s_-]*phrase|mnemonic|private[\s_-]*key)\s*[:=]`)
	storageBIP39EnglishWordSetMap map[string]struct{}
)

func init() {
	words := strings.Fields(storageBIP39EnglishWordlistRaw)
	storageBIP39EnglishWordSetMap = make(map[string]struct{}, len(words))
	for _, w := range words {
		storageBIP39EnglishWordSetMap[w] = struct{}{}
	}
}

func isValidTaxYearKey(s string) bool {
	if len(s) != 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	year, err := strconv.Atoi(s)
	if err != nil {
		return false
	}
	return year >= taxYearPositionMinYear && year <= taxYearPositionMaxYear
}

func isValidTaxYearSlug(id string) bool {
	return isValidA1DataSourceID(id)
}

func isValidTaxYearFilingStatus(s string) bool {
	switch s {
	case "single", "married_joint", "married_separate", "head_of_household":
		return true
	default:
		return false
	}
}

func isValidTaxYearJurisdiction(s string) bool {
	return s == "federal" || s == "state"
}

func isValidTaxYearUSStateCode(code string) bool {
	_, ok := validTaxYearUSStateCodes[code]
	return ok
}

func isValidTaxYearWithholdingSource(s string) bool {
	switch s {
	case "w2", "1099_int", "1099_div", "1099_b", "1099_r", "1099_nec", "k1", "other":
		return true
	default:
		return false
	}
}

func parseStoredExactInt(raw json.RawMessage) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false
	}
	s := string(trimmed)
	start := 0
	if s[0] == '-' {
		start = 1
		if len(s) == 1 {
			return 0, false
		}
	}
	if len(s)-start > 1 && s[start] == '0' {
		return 0, false
	}
	for i := start; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return v, true
}

func detectStoredSecretMaterial(text string) (string, bool) {
	if text == "" {
		return "", false
	}
	if storageSecretPEMPrivateKeyRe.MatchString(text) {
		return "must not contain PEM or armored private key material", true
	}
	if storageSecretHDPrivateKeyRe.MatchString(text) {
		return "must not contain HD extended private key material", true
	}
	if storageSecretWIFPrivateKeyRe.MatchString(text) {
		return "must not contain WIF private key material", true
	}
	if storageSecretNostrKeyRe.MatchString(text) {
		return "must not contain Nostr secret key material", true
	}
	if storageSecretAgeKeyRe.MatchString(text) {
		return "must not contain age secret key material", true
	}
	if storageSecretHex256KeyRe.MatchString(text) {
		return "must not contain 256-bit hexadecimal private key material", true
	}
	if storageContainsBIP39SeedPhrase(text) {
		return "must not contain BIP-39 seed phrase or mnemonic material", true
	}
	if storageSecretExplicitLabelRe.MatchString(text) {
		return "must not contain seed phrase, mnemonic, or private key labels", true
	}
	return "", false
}

func storageContainsBIP39SeedPhrase(text string) bool {
	tokens := strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || r == ','
	})
	if len(tokens) < storageBIP39MinPhraseWords {
		return false
	}
	run := 0
	for _, raw := range tokens {
		tok := strings.TrimLeft(raw, `"'`+"`"+`([{`)
		if len(tok) != len(raw) {
			run = 0
		}
		if idx := strings.LastIndexAny(tok, ":="); idx >= 0 && idx < len(tok)-1 {
			tok = strings.TrimLeft(tok[idx+1:], `"'`+"`"+`([{`)
			run = 0
		}
		trimmed := strings.TrimRight(tok, `.;:!?`+`"'`+"`"+`)]}`)
		hadTrailing := len(trimmed) != len(tok)
		if storageIsBIP39EnglishWord(trimmed) {
			run++
			if run >= storageBIP39MinPhraseWords {
				return true
			}
		} else {
			run = 0
		}
		if hadTrailing {
			run = 0
		}
	}
	return false
}

func storageIsBIP39EnglishWord(word string) bool {
	n := len(word)
	if n < storageBIP39MinWordLen || n > storageBIP39MaxWordLen {
		return false
	}
	var buf [storageBIP39MaxWordLen]byte
	for i := 0; i < n; i++ {
		c := word[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c < 'a' || c > 'z' {
			return false
		}
		buf[i] = c
	}
	_, ok := storageBIP39EnglishWordSetMap[string(buf[:n])]
	return ok
}

func validateTaxYearOptionalSingleLineSecretField(
	receipt string,
	parts []string,
	field string,
	raw json.RawMessage,
	maxRunes int,
) *IntegrityIssue {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must be a string", receipt, formatRecordKey(parts), field),
		}
	}
	if !utf8.ValidString(s) || strings.TrimSpace(s) == "" || strings.IndexFunc(s, unicode.IsControl) >= 0 || utf8.RuneCountInString(s) > maxRunes {
		return &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s has invalid %s", receipt, formatRecordKey(parts), field),
		}
	}
	if reason, found := detectStoredSecretMaterial(s); found {
		return &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s %s", receipt, formatRecordKey(parts), field, reason),
		}
	}
	return nil
}

func validateTaxYearOptionalNotesField(
	receipt string,
	parts []string,
	field string,
	raw json.RawMessage,
	maxBytes int,
) *IntegrityIssue {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must be a string", receipt, formatRecordKey(parts), field),
		}
	}
	if !utf8.ValidString(s) || strings.TrimSpace(s) == "" || len(s) > maxBytes {
		return &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s has invalid %s", receipt, formatRecordKey(parts), field),
		}
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return &IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s field %s contains disallowed control characters", receipt, formatRecordKey(parts), field),
			}
		}
	}
	if reason, found := detectStoredSecretMaterial(s); found {
		return &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s %s", receipt, formatRecordKey(parts), field, reason),
		}
	}
	return nil
}

// validateTaxYearPositionPayload validates a stored TaxYearPosition/v1 payload.
// Active DocumentRef existence is enforced at save time by planning.SaveTaxYearPosition
// (matching OtherAsset, InsurancePolicy, ChangeProposal, and A1 collections so archiving
// an older DocumentRef never invalidates historical provenance on Verify/Snapshot).
func validateTaxYearPositionPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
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
	nullField, issues := checkC6ObjectFields(receipt, parts, "", rawFields, taxYearPositionAllowedFields)

	// 1. taxYear (required [1900, 2199], must match canonical key YYYY).
	taxYear := 0
	taxYearValid := false
	if rawYear, ok := rawFields["taxYear"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "taxYear",
			Message:    fmt.Sprintf("%s %s missing required field taxYear", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["taxYear"] {
		y, okInt := parseStoredExactInt(rawYear)
		if !okInt || y < taxYearPositionMinYear || y > taxYearPositionMaxYear {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "taxYear",
				Message:    fmt.Sprintf("%s %s taxYear must be an integer between %d and %d", receipt, formatRecordKey(parts), taxYearPositionMinYear, taxYearPositionMaxYear),
			})
		} else {
			taxYear = y
			taxYearValid = true
			if len(parts) > 0 && isValidTaxYearKey(parts[0]) && strconv.Itoa(taxYear) != parts[0] {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "taxYear",
					Message:    fmt.Sprintf("%s %s payload taxYear %d does not match key %q", receipt, formatRecordKey(parts), taxYear, parts[0]),
				})
			}
		}
	}

	// 2. filingStatus (optional: single | married_joint | married_separate | head_of_household).
	if rawStatus, ok := rawFields["filingStatus"]; ok && !nullField["filingStatus"] {
		var status string
		if err := json.Unmarshal(rawStatus, &status); err != nil || !isValidTaxYearFilingStatus(status) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "filingStatus",
				Message:    fmt.Sprintf("%s %s has invalid filingStatus", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 3. priorYearSafeHarbor (optional object).
	if rawSH, ok := rawFields["priorYearSafeHarbor"]; ok && !nullField["priorYearSafeHarbor"] {
		var shFields map[string]json.RawMessage
		if err := json.Unmarshal(rawSH, &shFields); err != nil || shFields == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "priorYearSafeHarbor",
				Message:    fmt.Sprintf("%s %s priorYearSafeHarbor must be a JSON object", receipt, formatRecordKey(parts)),
			})
		} else {
			shNull, shIssues := checkC6ObjectFields(receipt, parts, "priorYearSafeHarbor", shFields, taxYearPriorSafeHarborAllowedFields)
			issues = append(issues, shIssues...)

			var returnFiled bool
			hasReturnFiled := false
			if rawRF, ok := shFields["returnFiled"]; !ok {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "priorYearSafeHarbor.returnFiled",
					Message:    fmt.Sprintf("%s %s missing required field priorYearSafeHarbor.returnFiled", receipt, formatRecordKey(parts)),
				})
			} else if !shNull["returnFiled"] {
				if err := json.Unmarshal(rawRF, &returnFiled); err != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "priorYearSafeHarbor.returnFiled",
						Message:    fmt.Sprintf("%s %s field priorYearSafeHarbor.returnFiled must be a boolean", receipt, formatRecordKey(parts)),
					})
				} else {
					hasReturnFiled = true
				}
			}

			if rawTT, ok := shFields["totalTax"]; !ok {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "priorYearSafeHarbor.totalTax",
					Message:    fmt.Sprintf("%s %s missing required field priorYearSafeHarbor.totalTax", receipt, formatRecordKey(parts)),
				})
			} else if !shNull["totalTax"] {
				cents, err := parseStoredNonNegativeUSD(rawTT, taxYearPositionMaxAmountCents)
				if err != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "priorYearSafeHarbor.totalTax",
						Message:    fmt.Sprintf("%s %s field priorYearSafeHarbor.totalTax invalid: %v", receipt, formatRecordKey(parts), err),
					})
				} else if hasReturnFiled && !returnFiled && cents != 0 {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "priorYearSafeHarbor.totalTax",
						Message:    fmt.Sprintf("%s %s field priorYearSafeHarbor.totalTax must be $0.00 when returnFiled is false", receipt, formatRecordKey(parts)),
					})
				}
			}

			if rawAGI, ok := shFields["agi"]; !ok {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "priorYearSafeHarbor.agi",
					Message:    fmt.Sprintf("%s %s missing required field priorYearSafeHarbor.agi", receipt, formatRecordKey(parts)),
				})
			} else if !shNull["agi"] {
				cents, err := parseStoredNonNegativeUSD(rawAGI, taxYearPositionMaxAmountCents)
				if err != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "priorYearSafeHarbor.agi",
						Message:    fmt.Sprintf("%s %s field priorYearSafeHarbor.agi invalid: %v", receipt, formatRecordKey(parts), err),
					})
				} else if hasReturnFiled && !returnFiled && cents != 0 {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "priorYearSafeHarbor.agi",
						Message:    fmt.Sprintf("%s %s field priorYearSafeHarbor.agi must be $0.00 when returnFiled is false", receipt, formatRecordKey(parts)),
					})
				}
			}

			if rawDoc, ok := shFields["sourceDocumentRefId"]; ok && !shNull["sourceDocumentRefId"] {
				var docID string
				if err := json.Unmarshal(rawDoc, &docID); err != nil || !isValidC6DocumentID(docID) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "priorYearSafeHarbor.sourceDocumentRefId",
						Message:    fmt.Sprintf("%s %s has invalid priorYearSafeHarbor.sourceDocumentRefId", receipt, formatRecordKey(parts)),
					})
				}
			}
		}
	}

	// 4. carryforwards (optional object).
	if rawCF, ok := rawFields["carryforwards"]; ok && !nullField["carryforwards"] {
		var cfFields map[string]json.RawMessage
		if err := json.Unmarshal(rawCF, &cfFields); err != nil || cfFields == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "carryforwards",
				Message:    fmt.Sprintf("%s %s carryforwards must be a JSON object", receipt, formatRecordKey(parts)),
			})
		} else {
			cfNull, cfIssues := checkC6ObjectFields(receipt, parts, "carryforwards", cfFields, taxYearCarryforwardsAllowedFields)
			issues = append(issues, cfIssues...)
			for _, f := range []string{"shortTermCapitalLoss", "longTermCapitalLoss", "charitableDeduction", "passiveActivityLoss"} {
				if rawAmt, exists := cfFields[f]; exists && !cfNull[f] {
					if _, err := parseStoredNonNegativeUSD(rawAmt, taxYearPositionMaxAmountCents); err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      "carryforwards." + f,
							Message:    fmt.Sprintf("%s %s field carryforwards.%s invalid: %v", receipt, formatRecordKey(parts), f, err),
						})
					}
				}
			}
			if rawDoc, exists := cfFields["sourceDocumentRefId"]; exists && !cfNull["sourceDocumentRefId"] {
				var docID string
				if err := json.Unmarshal(rawDoc, &docID); err != nil || !isValidC6DocumentID(docID) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "carryforwards.sourceDocumentRefId",
						Message:    fmt.Sprintf("%s %s has invalid carryforwards.sourceDocumentRefId", receipt, formatRecordKey(parts)),
					})
				}
			}
		}
	}

	// 5. estimatedTaxPayments (optional array, max 64, unique id).
	if rawPayments, ok := rawFields["estimatedTaxPayments"]; ok && !nullField["estimatedTaxPayments"] {
		var entries []json.RawMessage
		if err := json.Unmarshal(rawPayments, &entries); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "estimatedTaxPayments",
				Message:    fmt.Sprintf("%s %s estimatedTaxPayments must be an array", receipt, formatRecordKey(parts)),
			})
		} else {
			if len(entries) > taxYearPositionMaxPayments {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "estimatedTaxPayments",
					Message:    fmt.Sprintf("%s %s estimatedTaxPayments exceeds maximum of %d entries", receipt, formatRecordKey(parts), taxYearPositionMaxPayments),
				})
			}
			seenIDs := make(map[string]struct{}, len(entries))
			minPayDate := ""
			maxPayDate := ""
			if taxYearValid {
				minPayDate = fmt.Sprintf("%04d-01-01", taxYear)
				maxPayDate = fmt.Sprintf("%04d-04-30", taxYear+1)
			}
			for i, rawEntry := range entries {
				prefix := fmt.Sprintf("estimatedTaxPayments[%d]", i)
				var ef map[string]json.RawMessage
				if err := json.Unmarshal(rawEntry, &ef); err != nil || ef == nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix,
						Message:    fmt.Sprintf("%s %s %s must be a JSON object", receipt, formatRecordKey(parts), prefix),
					})
					continue
				}
				eNull, eIssues := checkC6ObjectFields(receipt, parts, prefix, ef, taxYearEstimatedPaymentAllowedFields)
				issues = append(issues, eIssues...)

				if rawID, ok := ef["id"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".id",
						Message:    fmt.Sprintf("%s %s missing required field %s.id", receipt, formatRecordKey(parts), prefix),
					})
				} else if !eNull["id"] {
					var id string
					if err := json.Unmarshal(rawID, &id); err != nil || !isValidTaxYearSlug(id) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".id",
							Message:    fmt.Sprintf("%s %s has invalid %s.id", receipt, formatRecordKey(parts), prefix),
						})
					} else if _, dup := seenIDs[id]; dup {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".id",
							Message:    fmt.Sprintf("%s %s has duplicate %s.id %q", receipt, formatRecordKey(parts), prefix, id),
						})
					} else {
						seenIDs[id] = struct{}{}
					}
				}

				jurisdiction := ""
				if rawJur, ok := ef["jurisdiction"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".jurisdiction",
						Message:    fmt.Sprintf("%s %s missing required field %s.jurisdiction", receipt, formatRecordKey(parts), prefix),
					})
				} else if !eNull["jurisdiction"] {
					var jur string
					if err := json.Unmarshal(rawJur, &jur); err != nil || !isValidTaxYearJurisdiction(jur) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".jurisdiction",
							Message:    fmt.Sprintf("%s %s has invalid %s.jurisdiction", receipt, formatRecordKey(parts), prefix),
						})
					} else {
						jurisdiction = jur
					}
				}

				rawState, hasState := ef["stateCode"]
				switch jurisdiction {
				case "state":
					if !hasState {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".stateCode",
							Message:    fmt.Sprintf("%s %s field %s.stateCode is required when jurisdiction is state", receipt, formatRecordKey(parts), prefix),
						})
					} else if !eNull["stateCode"] {
						var sc string
						if err := json.Unmarshal(rawState, &sc); err != nil || !isValidTaxYearUSStateCode(sc) {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      prefix + ".stateCode",
								Message:    fmt.Sprintf("%s %s has invalid %s.stateCode", receipt, formatRecordKey(parts), prefix),
							})
						}
					}
				case "federal":
					if hasState && !eNull["stateCode"] {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".stateCode",
							Message:    fmt.Sprintf("%s %s field %s.stateCode is not allowed when jurisdiction is federal", receipt, formatRecordKey(parts), prefix),
						})
					}
				default:
					if hasState && !eNull["stateCode"] {
						var sc string
						if err := json.Unmarshal(rawState, &sc); err != nil || !isValidTaxYearUSStateCode(sc) {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      prefix + ".stateCode",
								Message:    fmt.Sprintf("%s %s has invalid %s.stateCode", receipt, formatRecordKey(parts), prefix),
							})
						}
					}
				}

				if rawQ, ok := ef["quarter"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".quarter",
						Message:    fmt.Sprintf("%s %s missing required field %s.quarter", receipt, formatRecordKey(parts), prefix),
					})
				} else if !eNull["quarter"] {
					q, okQ := parseStoredExactInt(rawQ)
					if !okQ || q < 1 || q > 4 {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".quarter",
							Message:    fmt.Sprintf("%s %s field %s.quarter must be 1, 2, 3, or 4", receipt, formatRecordKey(parts), prefix),
						})
					}
				}

				if rawDate, ok := ef["paymentDate"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".paymentDate",
						Message:    fmt.Sprintf("%s %s missing required field %s.paymentDate", receipt, formatRecordKey(parts), prefix),
					})
				} else if !eNull["paymentDate"] {
					d, iss := validateC6CivilDate(receipt, parts, prefix+".paymentDate", rawDate)
					if iss != nil {
						issues = append(issues, *iss)
					} else if taxYearValid && (d < minPayDate || d > maxPayDate) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".paymentDate",
							Message:    fmt.Sprintf("%s %s field %s.paymentDate %q must be within [%s, %s]", receipt, formatRecordKey(parts), prefix, d, minPayDate, maxPayDate),
						})
					}
				}

				if rawAmt, ok := ef["amount"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".amount",
						Message:    fmt.Sprintf("%s %s missing required field %s.amount", receipt, formatRecordKey(parts), prefix),
					})
				} else if !eNull["amount"] {
					cents, err := parseStoredNonNegativeUSD(rawAmt, taxYearPositionMaxAmountCents)
					if err != nil || cents <= 0 {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".amount",
							Message:    fmt.Sprintf("%s %s field %s.amount must be strictly positive USD up to $1,000,000,000.00", receipt, formatRecordKey(parts), prefix),
						})
					}
				}

				if rawFITID, ok := ef["bankPostingFitid"]; ok && !eNull["bankPostingFitid"] {
					if iss := validateTaxYearOptionalSingleLineSecretField(receipt, parts, prefix+".bankPostingFitid", rawFITID, taxYearPositionMaxFITIDRunes); iss != nil {
						issues = append(issues, *iss)
					}
				}

				if rawDoc, ok := ef["documentRefId"]; ok && !eNull["documentRefId"] {
					var docID string
					if err := json.Unmarshal(rawDoc, &docID); err != nil || !isValidC6DocumentID(docID) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".documentRefId",
							Message:    fmt.Sprintf("%s %s has invalid %s.documentRefId", receipt, formatRecordKey(parts), prefix),
						})
					}
				}

				if rawNotes, ok := ef["notes"]; ok && !eNull["notes"] {
					if iss := validateTaxYearOptionalNotesField(receipt, parts, prefix+".notes", rawNotes, taxYearPositionMaxPaymentNotes); iss != nil {
						issues = append(issues, *iss)
					}
				}
			}
		}
	}

	// 6. withholdingSnapshots (optional array, max 64, unique id).
	if rawSnaps, ok := rawFields["withholdingSnapshots"]; ok && !nullField["withholdingSnapshots"] {
		var entries []json.RawMessage
		if err := json.Unmarshal(rawSnaps, &entries); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "withholdingSnapshots",
				Message:    fmt.Sprintf("%s %s withholdingSnapshots must be an array", receipt, formatRecordKey(parts)),
			})
		} else {
			if len(entries) > taxYearPositionMaxWithholdings {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "withholdingSnapshots",
					Message:    fmt.Sprintf("%s %s withholdingSnapshots exceeds maximum of %d entries", receipt, formatRecordKey(parts), taxYearPositionMaxWithholdings),
				})
			}
			seenIDs := make(map[string]struct{}, len(entries))
			minAsOf := ""
			maxAsOf := ""
			if taxYearValid {
				minAsOf = fmt.Sprintf("%04d-01-01", taxYear)
				maxAsOf = fmt.Sprintf("%04d-12-31", taxYear+1)
			}
			for i, rawEntry := range entries {
				prefix := fmt.Sprintf("withholdingSnapshots[%d]", i)
				var ef map[string]json.RawMessage
				if err := json.Unmarshal(rawEntry, &ef); err != nil || ef == nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix,
						Message:    fmt.Sprintf("%s %s %s must be a JSON object", receipt, formatRecordKey(parts), prefix),
					})
					continue
				}
				eNull, eIssues := checkC6ObjectFields(receipt, parts, prefix, ef, taxYearWithholdingSnapshotAllowedFields)
				issues = append(issues, eIssues...)

				if rawID, ok := ef["id"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".id",
						Message:    fmt.Sprintf("%s %s missing required field %s.id", receipt, formatRecordKey(parts), prefix),
					})
				} else if !eNull["id"] {
					var id string
					if err := json.Unmarshal(rawID, &id); err != nil || !isValidTaxYearSlug(id) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".id",
							Message:    fmt.Sprintf("%s %s has invalid %s.id", receipt, formatRecordKey(parts), prefix),
						})
					} else if _, dup := seenIDs[id]; dup {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".id",
							Message:    fmt.Sprintf("%s %s has duplicate %s.id %q", receipt, formatRecordKey(parts), prefix, id),
						})
					} else {
						seenIDs[id] = struct{}{}
					}
				}

				source := ""
				if rawSrc, ok := ef["source"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".source",
						Message:    fmt.Sprintf("%s %s missing required field %s.source", receipt, formatRecordKey(parts), prefix),
					})
				} else if !eNull["source"] {
					var src string
					if err := json.Unmarshal(rawSrc, &src); err != nil || !isValidTaxYearWithholdingSource(src) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".source",
							Message:    fmt.Sprintf("%s %s has invalid %s.source", receipt, formatRecordKey(parts), prefix),
						})
					} else {
						source = src
					}
				}

				jurisdiction := ""
				if rawJur, ok := ef["jurisdiction"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".jurisdiction",
						Message:    fmt.Sprintf("%s %s missing required field %s.jurisdiction", receipt, formatRecordKey(parts), prefix),
					})
				} else if !eNull["jurisdiction"] {
					var jur string
					if err := json.Unmarshal(rawJur, &jur); err != nil || !isValidTaxYearJurisdiction(jur) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".jurisdiction",
							Message:    fmt.Sprintf("%s %s has invalid %s.jurisdiction", receipt, formatRecordKey(parts), prefix),
						})
					} else {
						jurisdiction = jur
					}
				}

				rawState, hasState := ef["stateCode"]
				switch jurisdiction {
				case "state":
					if !hasState {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".stateCode",
							Message:    fmt.Sprintf("%s %s field %s.stateCode is required when jurisdiction is state", receipt, formatRecordKey(parts), prefix),
						})
					} else if !eNull["stateCode"] {
						var sc string
						if err := json.Unmarshal(rawState, &sc); err != nil || !isValidTaxYearUSStateCode(sc) {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      prefix + ".stateCode",
								Message:    fmt.Sprintf("%s %s has invalid %s.stateCode", receipt, formatRecordKey(parts), prefix),
							})
						}
					}
				case "federal":
					if hasState && !eNull["stateCode"] {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".stateCode",
							Message:    fmt.Sprintf("%s %s field %s.stateCode is not allowed when jurisdiction is federal", receipt, formatRecordKey(parts), prefix),
						})
					}
				default:
					if hasState && !eNull["stateCode"] {
						var sc string
						if err := json.Unmarshal(rawState, &sc); err != nil || !isValidTaxYearUSStateCode(sc) {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      prefix + ".stateCode",
								Message:    fmt.Sprintf("%s %s has invalid %s.stateCode", receipt, formatRecordKey(parts), prefix),
							})
						}
					}
				}

				if rawAsOf, ok := ef["asOf"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".asOf",
						Message:    fmt.Sprintf("%s %s missing required field %s.asOf", receipt, formatRecordKey(parts), prefix),
					})
				} else if !eNull["asOf"] {
					d, iss := validateC6CivilDate(receipt, parts, prefix+".asOf", rawAsOf)
					if iss != nil {
						issues = append(issues, *iss)
					} else if taxYearValid && (d < minAsOf || d > maxAsOf) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".asOf",
							Message:    fmt.Sprintf("%s %s field %s.asOf %q must be within [%s, %s]", receipt, formatRecordKey(parts), prefix, d, minAsOf, maxAsOf),
						})
					}
				}

				if rawGross, ok := ef["grossIncome"]; ok && !eNull["grossIncome"] {
					if _, err := parseStoredNonNegativeUSD(rawGross, taxYearPositionMaxAmountCents); err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".grossIncome",
							Message:    fmt.Sprintf("%s %s field %s.grossIncome invalid: %v", receipt, formatRecordKey(parts), prefix, err),
						})
					}
				}

				if rawWithheld, ok := ef["taxWithheld"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".taxWithheld",
						Message:    fmt.Sprintf("%s %s missing required field %s.taxWithheld", receipt, formatRecordKey(parts), prefix),
					})
				} else if !eNull["taxWithheld"] {
					if _, err := parseStoredNonNegativeUSD(rawWithheld, taxYearPositionMaxAmountCents); err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".taxWithheld",
							Message:    fmt.Sprintf("%s %s field %s.taxWithheld invalid: %v", receipt, formatRecordKey(parts), prefix, err),
						})
					}
				}

				if rawAddMed, ok := ef["additionalMedicareWithheld"]; ok && !eNull["additionalMedicareWithheld"] {
					if (jurisdiction != "" && jurisdiction != "federal") || (source != "" && source != "w2") {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".additionalMedicareWithheld",
							Message:    fmt.Sprintf("%s %s field %s.additionalMedicareWithheld is only allowed for federal w2 withholding snapshots", receipt, formatRecordKey(parts), prefix),
						})
					} else if _, err := parseStoredNonNegativeUSD(rawAddMed, taxYearPositionMaxAmountCents); err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".additionalMedicareWithheld",
							Message:    fmt.Sprintf("%s %s field %s.additionalMedicareWithheld invalid: %v", receipt, formatRecordKey(parts), prefix, err),
						})
					}
				}

				if rawEarner, ok := ef["earnerId"]; ok && !eNull["earnerId"] {
					if iss := validateTaxYearOptionalSingleLineSecretField(receipt, parts, prefix+".earnerId", rawEarner, taxYearPositionMaxEarnerRunes); iss != nil {
						issues = append(issues, *iss)
					}
				}

				if rawDoc, ok := ef["documentRefId"]; ok && !eNull["documentRefId"] {
					var docID string
					if err := json.Unmarshal(rawDoc, &docID); err != nil || !isValidC6DocumentID(docID) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".documentRefId",
							Message:    fmt.Sprintf("%s %s has invalid %s.documentRefId", receipt, formatRecordKey(parts), prefix),
						})
					}
				}
			}
		}
	}

	// 7. deductionsAndCredits (optional object).
	if rawDC, ok := rawFields["deductionsAndCredits"]; ok && !nullField["deductionsAndCredits"] {
		var dcFields map[string]json.RawMessage
		if err := json.Unmarshal(rawDC, &dcFields); err != nil || dcFields == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "deductionsAndCredits",
				Message:    fmt.Sprintf("%s %s deductionsAndCredits must be a JSON object", receipt, formatRecordKey(parts)),
			})
		} else {
			dcNull, dcIssues := checkC6ObjectFields(receipt, parts, "deductionsAndCredits", dcFields, taxYearDeductionsAndCreditsAllowedFields)
			issues = append(issues, dcIssues...)
			for _, f := range []string{
				"aboveTheLineDeductions",
				"stateAndLocalTaxesPaid",
				"nonBrokerageCharitableCash",
				"nonBrokerageCharitableNonCash",
				"otherItemizedDeductions",
				"nonrefundableTaxCredits",
				"refundableTaxCredits",
			} {
				if rawAmt, exists := dcFields[f]; exists && !dcNull[f] {
					if _, err := parseStoredNonNegativeUSD(rawAmt, taxYearPositionMaxAmountCents); err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      "deductionsAndCredits." + f,
							Message:    fmt.Sprintf("%s %s field deductionsAndCredits.%s invalid: %v", receipt, formatRecordKey(parts), f, err),
						})
					}
				}
			}
		}
	}

	// 8. estimatedCurrentYearFederalTax (optional nonnegative USD).
	if rawEstTax, ok := rawFields["estimatedCurrentYearFederalTax"]; ok && !nullField["estimatedCurrentYearFederalTax"] {
		if _, err := parseStoredNonNegativeUSD(rawEstTax, taxYearPositionMaxAmountCents); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "estimatedCurrentYearFederalTax",
				Message:    fmt.Sprintf("%s %s field estimatedCurrentYearFederalTax invalid: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}

	// 9. documentRefIds (optional array, max 100 unique valid DocumentRef IDs).
	if rawDocIDs, ok := rawFields["documentRefIds"]; ok && !nullField["documentRefIds"] {
		var docIDs []json.RawMessage
		if err := json.Unmarshal(rawDocIDs, &docIDs); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "documentRefIds",
				Message:    fmt.Sprintf("%s %s documentRefIds must be an array", receipt, formatRecordKey(parts)),
			})
		} else {
			if len(docIDs) > taxYearPositionMaxDocumentRefs {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "documentRefIds",
					Message:    fmt.Sprintf("%s %s documentRefIds exceeds maximum of %d entries", receipt, formatRecordKey(parts), taxYearPositionMaxDocumentRefs),
				})
			}
			seenDocs := make(map[string]struct{}, len(docIDs))
			for i, rawID := range docIDs {
				field := fmt.Sprintf("documentRefIds[%d]", i)
				var docID string
				if err := json.Unmarshal(rawID, &docID); err != nil || !isValidC6DocumentID(docID) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s has invalid %s", receipt, formatRecordKey(parts), field),
					})
					continue
				}
				if _, dup := seenDocs[docID]; dup {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s has duplicate %s %q", receipt, formatRecordKey(parts), field, docID),
					})
					continue
				}
				seenDocs[docID] = struct{}{}
			}
		}
	}

	// 10. notes (optional string, max 2048 bytes, secret-screened).
	if rawNotes, ok := rawFields["notes"]; ok && !nullField["notes"] {
		if iss := validateTaxYearOptionalNotesField(receipt, parts, "notes", rawNotes, taxYearPositionMaxNotesBytes); iss != nil {
			issues = append(issues, *iss)
		}
	}

	return issues
}

// storageBIP39EnglishWordlistRaw embeds the official 2,048-word English BIP-39 wordlist
// (matching planning/other_assets_secrets.go) so VerifyReader enforces identical offline
// seed-phrase screening without introducing a package dependency cycle.
const storageBIP39EnglishWordlistRaw = `abandon ability able about above absent absorb abstract absurd abuse access accident account accuse achieve acid
acoustic acquire across act action actor actress actual adapt add addict address adjust admit adult advance
advice aerobic affair afford afraid again age agent agree ahead aim air airport aisle alarm album
alcohol alert alien all alley allow almost alone alpha already also alter always amateur amazing among
amount amused analyst anchor ancient anger angle angry animal ankle announce annual another answer antenna antique
anxiety any apart apology appear apple approve april arch arctic area arena argue arm armed armor
army around arrange arrest arrive arrow art artefact artist artwork ask aspect assault asset assist assume
asthma athlete atom attack attend attitude attract auction audit august aunt author auto autumn average avocado
avoid awake aware away awesome awful awkward axis baby bachelor bacon badge bag balance balcony ball
bamboo banana banner bar barely bargain barrel base basic basket battle beach bean beauty because become
beef before begin behave behind believe below belt bench benefit best betray better between beyond bicycle
bid bike bind biology bird birth bitter black blade blame blanket blast bleak bless blind blood
blossom blouse blue blur blush board boat body boil bomb bone bonus book boost border boring
borrow boss bottom bounce box boy bracket brain brand brass brave bread breeze brick bridge brief
bright bring brisk broccoli broken bronze broom brother brown brush bubble buddy budget buffalo build bulb
bulk bullet bundle bunker burden burger burst bus business busy butter buyer buzz cabbage cabin cable
cactus cage cake call calm camera camp can canal cancel candy cannon canoe canvas canyon capable
capital captain car carbon card cargo carpet carry cart case cash casino castle casual cat catalog
catch category cattle caught cause caution cave ceiling celery cement census century cereal certain chair chalk
champion change chaos chapter charge chase chat cheap check cheese chef cherry chest chicken chief child
chimney choice choose chronic chuckle chunk churn cigar cinnamon circle citizen city civil claim clap clarify
claw clay clean clerk clever click client cliff climb clinic clip clock clog close cloth cloud
clown club clump cluster clutch coach coast coconut code coffee coil coin collect color column combine
come comfort comic common company concert conduct confirm congress connect consider control convince cook cool copper
copy coral core corn correct cost cotton couch country couple course cousin cover coyote crack cradle
craft cram crane crash crater crawl crazy cream credit creek crew cricket crime crisp critic crop
cross crouch crowd crucial cruel cruise crumble crunch crush cry crystal cube culture cup cupboard curious
current curtain curve cushion custom cute cycle dad damage damp dance danger daring dash daughter dawn
day deal debate debris decade december decide decline decorate decrease deer defense define defy degree delay
deliver demand demise denial dentist deny depart depend deposit depth deputy derive describe desert design desk
despair destroy detail detect develop device devote diagram dial diamond diary dice diesel diet differ digital
dignity dilemma dinner dinosaur direct dirt disagree discover disease dish dismiss disorder display distance divert divide
divorce dizzy doctor document dog doll dolphin domain donate donkey donor door dose double dove draft
dragon drama drastic draw dream dress drift drill drink drip drive drop drum dry duck dumb
dune during dust dutch duty dwarf dynamic eager eagle early earn earth easily east easy echo
ecology economy edge edit educate effort egg eight either elbow elder electric elegant element elephant elevator
elite else embark embody embrace emerge emotion employ empower empty enable enact end endless endorse enemy
energy enforce engage engine enhance enjoy enlist enough enrich enroll ensure enter entire entry envelope episode
equal equip era erase erode erosion error erupt escape essay essence estate eternal ethics evidence evil
evoke evolve exact example excess exchange excite exclude excuse execute exercise exhaust exhibit exile exist exit
exotic expand expect expire explain expose express extend extra eye eyebrow fabric face faculty fade faint
faith fall false fame family famous fan fancy fantasy farm fashion fat fatal father fatigue fault
favorite feature february federal fee feed feel female fence festival fetch fever few fiber fiction field
figure file film filter final find fine finger finish fire firm first fiscal fish fit fitness
fix flag flame flash flat flavor flee flight flip float flock floor flower fluid flush fly
foam focus fog foil fold follow food foot force forest forget fork fortune forum forward fossil
foster found fox fragile frame frequent fresh friend fringe frog front frost frown frozen fruit fuel
fun funny furnace fury future gadget gain galaxy gallery game gap garage garbage garden garlic garment
gas gasp gate gather gauge gaze general genius genre gentle genuine gesture ghost giant gift giggle
ginger giraffe girl give glad glance glare glass glide glimpse globe gloom glory glove glow glue
goat goddess gold good goose gorilla gospel gossip govern gown grab grace grain grant grape grass
gravity great green grid grief grit grocery group grow grunt guard guess guide guilt guitar gun
gym habit hair half hammer hamster hand happy harbor hard harsh harvest hat have hawk hazard
head health heart heavy hedgehog height hello helmet help hen hero hidden high hill hint hip
hire history hobby hockey hold hole holiday hollow home honey hood hope horn horror horse hospital
host hotel hour hover hub huge human humble humor hundred hungry hunt hurdle hurry hurt husband
hybrid ice icon idea identify idle ignore ill illegal illness image imitate immense immune impact impose
improve impulse inch include income increase index indicate indoor industry infant inflict inform inhale inherit initial
inject injury inmate inner innocent input inquiry insane insect inside inspire install intact interest into invest
invite involve iron island isolate issue item ivory jacket jaguar jar jazz jealous jeans jelly jewel
job join joke journey joy judge juice jump jungle junior junk just kangaroo keen keep ketchup
key kick kid kidney kind kingdom kiss kit kitchen kite kitten kiwi knee knife knock know
lab label labor ladder lady lake lamp language laptop large later latin laugh laundry lava law
lawn lawsuit layer lazy leader leaf learn leave lecture left leg legal legend leisure lemon lend
length lens leopard lesson letter level liar liberty library license life lift light like limb limit
link lion liquid list little live lizard load loan lobster local lock logic lonely long loop
lottery loud lounge love loyal lucky luggage lumber lunar lunch luxury lyrics machine mad magic magnet
maid mail main major make mammal man manage mandate mango mansion manual maple marble march margin
marine market marriage mask mass master match material math matrix matter maximum maze meadow mean measure
meat mechanic medal media melody melt member memory mention menu mercy merge merit merry mesh message
metal method middle midnight milk million mimic mind minimum minor minute miracle mirror misery miss mistake
mix mixed mixture mobile model modify mom moment monitor monkey monster month moon moral more morning
mosquito mother motion motor mountain mouse move movie much muffin mule multiply muscle museum mushroom music
must mutual myself mystery myth naive name napkin narrow nasty nation nature near neck need negative
neglect neither nephew nerve nest net network neutral never news next nice night noble noise nominee
noodle normal north nose notable note nothing notice novel now nuclear number nurse nut oak obey
object oblige obscure observe obtain obvious occur ocean october odor off offer office often oil okay
old olive olympic omit once one onion online only open opera opinion oppose option orange orbit
orchard order ordinary organ orient original orphan ostrich other outdoor outer output outside oval oven over
own owner oxygen oyster ozone pact paddle page pair palace palm panda panel panic panther paper
parade parent park parrot party pass patch path patient patrol pattern pause pave payment peace peanut
pear peasant pelican pen penalty pencil people pepper perfect permit person pet phone photo phrase physical
piano picnic picture piece pig pigeon pill pilot pink pioneer pipe pistol pitch pizza place planet
plastic plate play please pledge pluck plug plunge poem poet point polar pole police pond pony
pool popular portion position possible post potato pottery poverty powder power practice praise predict prefer prepare
present pretty prevent price pride primary print priority prison private prize problem process produce profit program
project promote proof property prosper protect proud provide public pudding pull pulp pulse pumpkin punch pupil
puppy purchase purity purpose purse push put puzzle pyramid quality quantum quarter question quick quit quiz
quote rabbit raccoon race rack radar radio rail rain raise rally ramp ranch random range rapid
rare rate rather raven raw razor ready real reason rebel rebuild recall receive recipe record recycle
reduce reflect reform refuse region regret regular reject relax release relief rely remain remember remind remove
render renew rent reopen repair repeat replace report require rescue resemble resist resource response result retire
retreat return reunion reveal review reward rhythm rib ribbon rice rich ride ridge rifle right rigid
ring riot ripple risk ritual rival river road roast robot robust rocket romance roof rookie room
rose rotate rough round route royal rubber rude rug rule run runway rural sad saddle sadness
safe sail salad salmon salon salt salute same sample sand satisfy satoshi sauce sausage save say
scale scan scare scatter scene scheme school science scissors scorpion scout scrap screen script scrub sea
search season seat second secret section security seed seek segment select sell seminar senior sense sentence
series service session settle setup seven shadow shaft shallow share shed shell sheriff shield shift shine
ship shiver shock shoe shoot shop short shoulder shove shrimp shrug shuffle shy sibling sick side
siege sight sign silent silk silly silver similar simple since sing siren sister situate six size
skate sketch ski skill skin skirt skull slab slam sleep slender slice slide slight slim slogan
slot slow slush small smart smile smoke smooth snack snake snap sniff snow soap soccer social
sock soda soft solar soldier solid solution solve someone song soon sorry sort soul sound soup
source south space spare spatial spawn speak special speed spell spend sphere spice spider spike spin
spirit split spoil sponsor spoon sport spot spray spread spring spy square squeeze squirrel stable stadium
staff stage stairs stamp stand start state stay steak steel stem step stereo stick still sting
stock stomach stone stool story stove strategy street strike strong struggle student stuff stumble style subject
submit subway success such sudden suffer sugar suggest suit summer sun sunny sunset super supply supreme
sure surface surge surprise surround survey suspect sustain swallow swamp swap swarm swear sweet swift swim
swing switch sword symbol symptom syrup system table tackle tag tail talent talk tank tape target
task taste tattoo taxi teach team tell ten tenant tennis tent term test text thank that
theme then theory there they thing this thought three thrive throw thumb thunder ticket tide tiger
tilt timber time tiny tip tired tissue title toast tobacco today toddler toe together toilet token
tomato tomorrow tone tongue tonight tool tooth top topic topple torch tornado tortoise toss total tourist
toward tower town toy track trade traffic tragic train transfer trap trash travel tray treat tree
trend trial tribe trick trigger trim trip trophy trouble truck true truly trumpet trust truth try
tube tuition tumble tuna tunnel turkey turn turtle twelve twenty twice twin twist two type typical
ugly umbrella unable unaware uncle uncover under undo unfair unfold unhappy uniform unique unit universe unknown
unlock until unusual unveil update upgrade uphold upon upper upset urban urge usage use used useful
useless usual utility vacant vacuum vague valid valley valve van vanish vapor various vast vault vehicle
velvet vendor venture venue verb verify version very vessel veteran viable vibrant vicious victory video view
village vintage violin virtual virus visa visit visual vital vivid vocal voice void volcano volume vote
voyage wage wagon wait walk wall walnut want warfare warm warrior wash wasp waste water wave
way wealth weapon wear weasel weather web wedding weekend weird welcome west wet whale what wheat
wheel when where whip whisper wide width wife wild will win window wine wing wink winner
winter wire wisdom wise wish witness wolf woman wonder wood wool word work world worry worth
wrap wreck wrestle wrist write wrong yard year yellow you young youth zebra zero zone zoo`
