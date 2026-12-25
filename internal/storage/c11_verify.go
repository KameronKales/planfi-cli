package storage

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	c11MinTaxYear                 = 1900
	c11MaxTaxYear                 = 2200
	c11MinAuthorityRank           = 1
	c11MaxAuthorityRank           = 1000
	c11MinModelConfidenceBps      = 0
	c11MaxModelConfidenceBps      = 10000
	c11MaxIDBytes                 = 64
	c11MinFieldPathBytes          = 2
	c11MaxFieldPathBytes          = 256
	c11MaxStringValueBytes        = 500
	c11MaxLocatorSectionBytes     = 160
	c11MaxLocatorLineOrBoxBytes   = 80
	c11MaxLocatorAnchorBytes      = 160
	c11MaxExtractionAgentBytes    = 80
	c11MaxNoteBytes               = 500
	c11MaxSourceRecordIDBytes     = 384
	c11MaxRelatedRevisions        = 64
	c11MaxAuditKeyPartBytes       = 2048
	c11IntakeMinEvidenceIDs       = 1
	c11IntakeMaxEvidenceIDs       = 500
	c11IntakeMaxUnextractedFields = 256
	c11IntakeMaxWarnings          = 128
	c11IntakeMaxWarningBytes      = 500
)

var (
	c11StatementDecimalRe = regexp.MustCompile(`^(0|[1-9][0-9]{0,19})(\.[0-9]{1,12})?$`)
	c11CharacterSpanRe    = regexp.MustCompile(`^[0-9]+:[0-9]+$`)

	// Credential-hygiene patterns kept in parity with planning/credential_hygiene.go
	// (enforced by planning/c11_storage_parity_test.go).
	c11CredentialURLUserInfoRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9+.-])[a-z][a-z0-9+.-]*://[^\s/@?#]*:[^\s/@?#]+@[^\s/?#]+`)
	c11CredentialQueryParamRe  = regexp.MustCompile(`(?i)[?&;](?:access[_-]?token|api[_-]?key|client[_-]?secret|password|refresh[_-]?token|secret|token)\s*=`)
	c11CredentialAuthHeaderRe  = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])authorization\s*[:=]\s*(?:bearer|basic|token|digest)\s+\S+`)
	c11CredentialBearerSeqRe   = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])bearer[ \t]+([A-Za-z0-9._~+/=-]+)`)
	c11CredentialBasicSeqRe    = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])basic[ \t]+([A-Za-z0-9+/=_-]+)`)
	c11CredentialJWTRe         = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])eyJ[A-Za-z0-9_-]{3,}\.eyJ[A-Za-z0-9_-]{3,}\.[A-Za-z0-9_-]*`)
	c11CredentialPlaidTokenRe  = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_-])access-(?:production|sandbox|development)-[A-Za-z0-9_-]{4,}`)
	c11CredentialLiveAPIKeyRe  = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_])(?:sk_live_|pk_live_|rk_live_)[A-Za-z0-9_-]{4,}`)
	c11CredentialExplicitLabRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:password|passwd|api[\s_-]*key|access[\s_-]*token|client[\s_-]*secret|refresh[\s_-]*token|bridge[\s_-]*url)\s*[:=]`)

	c11EvidenceRefAllowedFields = map[string]struct{}{
		"id":                     {},
		"targetRef":              {},
		"fieldPath":              {},
		"value":                  {},
		"canonicalValue":         {},
		"documentRefId":          {},
		"documentSha256":         {},
		"dataSourceId":           {},
		"dataSourceDomain":       {},
		"sourceRecordId":         {},
		"locator":                {},
		"effectiveDate":          {},
		"observedAt":             {},
		"extractionMethod":       {},
		"qualityState":           {},
		"verificationStatus":     {},
		"authorityRank":          {},
		"modelConfidenceBps":     {},
		"extractionAgent":        {},
		"intakeId":               {},
		"verifiedAt":             {},
		"verifiedByEntityId":     {},
		"verificationNote":       {},
		"supersededByEvidenceId": {},
		"relatedRevisions":       {},
		"evidenceDigest":         {},
		"notes":                  {},
	}

	c11EvidenceValueAllowedFields = map[string]struct{}{
		"kind":           {},
		"usd":            {},
		"currencyAmount": {},
		"bps":            {},
		"date":           {},
		"integer":        {},
		"boolean":        {},
		"string":         {},
	}

	c11EvidenceLocatorAllowedFields = map[string]struct{}{
		"pageStart":     {},
		"pageEnd":       {},
		"section":       {},
		"lineOrBox":     {},
		"anchorLabel":   {},
		"characterSpan": {},
	}

	c11RelatedRevisionAllowedFields = map[string]struct{}{
		"targetRef": {},
		"revision":  {},
	}

	c11AuditTargetRefAllowedFields = map[string]struct{}{
		"domain":   {},
		"keyParts": {},
	}

	c11ExtractionIntakeAllowedFields = map[string]struct{}{
		"id":                   {},
		"documentRefId":        {},
		"documentSha256":       {},
		"documentProfile":      {},
		"dataSourceId":         {},
		"extractionMethod":     {},
		"extractionAgent":      {},
		"completeness":         {},
		"contentDigest":        {},
		"extractedEvidenceIds": {},
		"unextractedFields":    {},
		"stagedProposalId":     {},
		"conflictCount":        {},
		"warnings":             {},
		"observedAt":           {},
		"notes":                {},
	}
)

// C11NativeCurrencyPrecision returns the ISO 4217 minor-unit decimal precision
// for currency, kept in parity with planning/native_valuation.go (enforced by
// planning/c11_storage_parity_test.go).
func C11NativeCurrencyPrecision(currency string) (int, bool) {
	switch currency {
	case "BIF", "CLP", "DJF", "GNF", "ISK", "JPY", "KMF", "KRW", "PYG", "RWF", "UGX", "UYI",
		"VND", "VUV", "XAF", "XOF", "XPF":
		return 0, true
	case "AED", "AFN", "ALL", "AMD", "AOA", "ARS", "AUD", "AWG", "AZN", "BAM", "BBD", "BDT",
		"BMD", "BND", "BOB", "BOV", "BRL", "BSD", "BTN", "BWP", "BYN", "BZD", "CAD", "CDF",
		"CHE", "CHF", "CHW", "CNY", "COP", "COU", "CRC", "CUP", "CVE", "CZK", "DKK", "DOP",
		"DZD", "EGP", "ERN", "ETB", "EUR", "FJD", "FKP", "GBP", "GEL", "GHS", "GIP", "GMD",
		"GTQ", "GYD", "HKD", "HNL", "HTG", "HUF", "IDR", "ILS", "INR", "IRR", "JMD", "KES",
		"KGS", "KHR", "KPW", "KYD", "KZT", "LAK", "LBP", "LKR", "LRD", "LSL", "MAD", "MDL",
		"MGA", "MKD", "MMK", "MNT", "MOP", "MRU", "MUR", "MVR", "MWK", "MXN", "MXV", "MYR",
		"MZN", "NAD", "NGN", "NIO", "NOK", "NPR", "NZD", "PAB", "PEN", "PGK", "PHP", "PKR",
		"PLN", "QAR", "RON", "RSD", "RUB", "SAR", "SBD", "SCR", "SDG", "SEK", "SGD", "SHP",
		"SLE", "SOS", "SRD", "SSP", "STN", "SVC", "SYP", "SZL", "THB", "TJS", "TMT", "TOP",
		"TRY", "TTD", "TWD", "TZS", "UAH", "USD", "USN", "UYU", "UZS", "VED", "VES", "WST",
		"XAD", "XCD", "XCG", "YER", "ZAR", "ZMW", "ZWG":
		return 2, true
	case "BHD", "IQD", "JOD", "KWD", "LYD", "OMR", "TND":
		return 3, true
	case "CLF", "UYW":
		return 4, true
	}
	return 0, false
}

// DetectStoredCredentialMaterial runs offline secret and credential hygiene
// screening matching planning.ValidateNoCredentialMaterial without importing
// planning. Returned reasons never echo any rejected substring.
func DetectStoredCredentialMaterial(text string) (string, bool) {
	if text == "" {
		return "", false
	}
	if reason, bad := detectStoredSecretMaterial(text); bad {
		return reason, true
	}
	if c11CredentialURLUserInfoRe.MatchString(text) {
		return "must not contain credential-bearing URLs", true
	}
	if c11CredentialQueryParamRe.MatchString(text) {
		return "must not contain sensitive credential query parameters", true
	}
	if c11CredentialAuthHeaderRe.MatchString(text) || c11ContainsBearerCredential(text) || c11ContainsBasicCredential(text) {
		return "must not contain authorization headers or bearer/basic credentials", true
	}
	if c11CredentialJWTRe.MatchString(text) {
		return "must not contain JWT credentials", true
	}
	if c11CredentialPlaidTokenRe.MatchString(text) || c11CredentialLiveAPIKeyRe.MatchString(text) {
		return "must not contain provider API tokens or live keys", true
	}
	if c11CredentialExplicitLabRe.MatchString(text) {
		return "must not contain credential assignment labels", true
	}
	return "", false
}

func c11ContainsBearerCredential(text string) bool {
	matches := c11CredentialBearerSeqRe.FindAllStringSubmatch(text, -1)
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		tok := strings.TrimRight(m[1], ".,;:")
		if c11LooksLikeBearerToken(tok) {
			return true
		}
	}
	return false
}

func c11LooksLikeBearerToken(tok string) bool {
	if len(tok) < 8 {
		return false
	}
	var hasLower, hasUpper, hasDigit, hasTokenPunct bool
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		switch {
		case 'a' <= c && c <= 'z':
			hasLower = true
		case 'A' <= c && c <= 'Z':
			hasUpper = true
		case '0' <= c && c <= '9':
			hasDigit = true
		case c == '-' || c == '_' || c == '.' || c == '+' || c == '/' || c == '=' || c == '~':
			hasTokenPunct = true
		}
	}
	if hasDigit || hasTokenPunct {
		return true
	}
	if len(tok) >= 20 {
		return true
	}
	if hasUpper && hasLower && !c11IsTitleWord(tok) {
		return true
	}
	return false
}

func c11ContainsBasicCredential(text string) bool {
	matches := c11CredentialBasicSeqRe.FindAllStringSubmatch(text, -1)
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		tok := strings.TrimRight(m[1], ".,;:")
		if c11LooksLikeBasicToken(tok) {
			return true
		}
	}
	return false
}

func c11LooksLikeBasicToken(tok string) bool {
	if len(tok) < 8 {
		return false
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		decoded, err := enc.DecodeString(tok)
		if err == nil && len(decoded) >= 3 && c11IsPrintableBasicPair(decoded) {
			return true
		}
	}
	if strings.HasSuffix(tok, "=") {
		return true
	}
	var hasDigit, hasB64Punct, hasUpper, hasLower bool
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		switch {
		case 'a' <= c && c <= 'z':
			hasLower = true
		case 'A' <= c && c <= 'Z':
			hasUpper = true
		case '0' <= c && c <= '9':
			hasDigit = true
		case c == '+' || c == '/':
			hasB64Punct = true
		}
	}
	return (hasB64Punct && (hasDigit || (hasUpper && hasLower))) || (hasDigit && hasUpper && hasLower && len(tok) >= 12)
}

func c11IsPrintableBasicPair(b []byte) bool {
	colonIdx := -1
	for i, c := range b {
		if c < 0x20 || c > 0x7e {
			return false
		}
		if c == ':' && colonIdx < 0 {
			colonIdx = i
		}
	}
	return colonIdx >= 0 && colonIdx < len(b)-1
}

func c11IsTitleWord(s string) bool {
	if len(s) == 0 || s[0] < 'A' || s[0] > 'Z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}

func isValidC11RecordID(id string) bool {
	if len(id) == 0 || len(id) > c11MaxIDBytes {
		return false
	}
	first := id[0]
	if !(('a' <= first && first <= 'z') || ('0' <= first && first <= '9')) {
		return false
	}
	for i := 1; i < len(id); i++ {
		b := id[i]
		if !(('a' <= b && b <= 'z') || ('0' <= b && b <= '9') || b == '.' || b == '_' || b == ':' || b == '-') {
			return false
		}
	}
	_, bad := DetectStoredCredentialMaterial(id)
	return !bad
}

func isValidC11LowerHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < 64; i++ {
		c := s[i]
		if !(('0' <= c && c <= '9') || ('a' <= c && c <= 'f')) {
			return false
		}
	}
	return true
}

func isValidC11TargetKind(kind string) bool {
	switch kind {
	case "bank", "card", "account", "loan", "property", "other", "grant", "entity",
		"policy", "instrument", "ownership", "mandate", "doc", "tax", "scenario":
		return true
	default:
		return false
	}
}

func parseCanonicalC11TargetRef(raw string) (string, string, error) {
	if !utf8.ValidString(raw) {
		return "", "", errors.New("evidence target reference must be valid UTF-8")
	}
	prefix, encoded, ok := strings.Cut(raw, ":")
	if !ok {
		return "", "", errors.New("evidence target reference must have format <kind>:<encoded-id>")
	}
	if !isValidC11TargetKind(prefix) {
		return "", "", fmt.Errorf("evidence target reference prefix %q is not one of the 15 supported kinds", prefix)
	}
	if encoded == "" {
		return "", "", errors.New("evidence target reference ID must be nonempty")
	}
	if strings.ContainsRune(encoded, ':') {
		return "", "", errors.New("evidence target reference must not contain extra raw colons")
	}
	id, err := decodeA1PercentUnreserved(encoded)
	if err != nil {
		return "", "", err
	}
	if id == "" || !utf8.ValidString(id) || strings.TrimSpace(id) != id || strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return "", "", errors.New("invalid decoded evidence target reference ID")
	}
	if prefix == "tax" {
		yearStr, entityID, hasSlash := strings.Cut(id, "/")
		if len(yearStr) != 4 {
			return "", "", errors.New("tax target year must be a 4-digit integer")
		}
		for i := 0; i < 4; i++ {
			if yearStr[i] < '0' || yearStr[i] > '9' {
				return "", "", errors.New("tax target year must be a 4-digit integer")
			}
		}
		year, err := strconv.Atoi(yearStr)
		if err != nil || year < c11MinTaxYear || year > c11MaxTaxYear {
			return "", "", fmt.Errorf("tax target year must be between %d and %d", c11MinTaxYear, c11MaxTaxYear)
		}
		if hasSlash {
			if entityID == "" || strings.Contains(entityID, "/") || strings.TrimSpace(entityID) != entityID || !utf8.ValidString(entityID) || strings.IndexFunc(entityID, unicode.IsControl) >= 0 {
				return "", "", errors.New("tax target entityId must be a nonempty label without '/' or control characters")
			}
			if reason, bad := DetectStoredCredentialMaterial(entityID); bad {
				return "", "", errors.New(reason)
			}
		}
	}
	return prefix, id, nil
}

func isValidC11FieldPath(p string) bool {
	if !utf8.ValidString(p) || strings.TrimSpace(p) != p {
		return false
	}
	if len(p) < c11MinFieldPathBytes || len(p) > c11MaxFieldPathBytes {
		return false
	}
	if strings.IndexFunc(p, unicode.IsControl) >= 0 || p[0] != '/' {
		return false
	}
	segments := strings.Split(p[1:], "/")
	for _, seg := range segments {
		if seg == "" {
			return false
		}
		for i := 0; i < len(seg); i++ {
			if seg[i] == '~' {
				if i+1 >= len(seg) || (seg[i+1] != '0' && seg[i+1] != '1') {
					return false
				}
				i++
			}
		}
	}
	_, bad := DetectStoredCredentialMaterial(p)
	return !bad
}

func isValidC11ExtractionMethod(m string) bool {
	switch m {
	case "authoritative_feed", "structured_parser", "ocr_extraction",
		"llm_extraction", "hybrid_extraction", "manual_entry", "derived_calculation":
		return true
	default:
		return false
	}
}

func isC11AutomatedExtractionMethod(m string) bool {
	switch m {
	case "ocr_extraction", "llm_extraction", "hybrid_extraction":
		return true
	default:
		return false
	}
}

func c11MethodRequiresLocatorWithDocument(m string) bool {
	switch m {
	case "structured_parser", "ocr_extraction", "llm_extraction", "hybrid_extraction":
		return true
	default:
		return false
	}
}

func isValidC11IntakeExtractionMethod(m string) bool {
	switch m {
	case "structured_parser", "ocr_extraction", "llm_extraction", "hybrid_extraction", "manual_entry":
		return true
	default:
		return false
	}
}

func isValidC11QualityState(s string) bool {
	switch s {
	case "authoritative_observed", "manual_attested", "inferred", "estimated", "unverified_extraction":
		return true
	default:
		return false
	}
}

func isValidC11VerificationStatus(s string) bool {
	switch s {
	case "unverified", "verified", "rejected", "superseded":
		return true
	default:
		return false
	}
}

func isValidC11DocumentProfile(p string) bool {
	switch p {
	case "trust", "will", "property_deed", "insurance_policy",
		"brokerage_statement", "payroll_record", "tax_document", "loan_statement":
		return true
	default:
		return false
	}
}

func isValidC11Completeness(c string) bool {
	return c == "partial" || c == "complete"
}

// parseC11StrictJSONObject parses a single JSON object rejecting duplicate keys
// and trailing tokens.
func parseC11StrictJSONObject(raw []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, errors.New("must be a JSON object")
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, errors.New("must be a JSON object")
	}
	out := map[string]json.RawMessage{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, errors.New("invalid JSON object key")
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errors.New("JSON object key must be a string")
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("duplicate JSON key %q", key)
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, fmt.Errorf("invalid JSON value for key %q", key)
		}
		out[key] = val
	}
	endTok, err := dec.Token()
	if err != nil {
		return nil, errors.New("unterminated JSON object")
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
		return nil, errors.New("expected closing brace for JSON object")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("unexpected trailing tokens after JSON object")
	}
	return out, nil
}

// parseStoredC11CurrencyMinorUnits parses a strict 2-field {currency, amount}
// JSON object into exact ISO currency code and signed int64 minor units without
// floating-point arithmetic.
func parseStoredC11CurrencyMinorUnits(raw json.RawMessage) (string, int64, error) {
	fields, err := parseC11StrictJSONObject(raw)
	if err != nil {
		return "", 0, errors.New("currencyAmount must be a JSON object")
	}
	if len(fields) != 2 {
		return "", 0, errors.New("currencyAmount must contain exactly currency and amount")
	}
	rawCcy, hasCcy := fields["currency"]
	rawAmt, hasAmt := fields["amount"]
	if !hasCcy || !hasAmt || bytes.Equal(bytes.TrimSpace(rawCcy), []byte("null")) || bytes.Equal(bytes.TrimSpace(rawAmt), []byte("null")) {
		return "", 0, errors.New("currencyAmount requires non-null currency and amount")
	}
	var currency, amount string
	if err := json.Unmarshal(rawCcy, &currency); err != nil {
		return "", 0, errors.New("currencyAmount.currency must be a string")
	}
	precision, supported := C11NativeCurrencyPrecision(currency)
	if !supported {
		return "", 0, fmt.Errorf("unsupported ISO currency %q", currency)
	}
	if err := json.Unmarshal(rawAmt, &amount); err != nil || amount == "" {
		return "", 0, errors.New("currencyAmount.amount must be a decimal string")
	}
	unsigned := strings.TrimPrefix(amount, "-")
	if !c11StatementDecimalRe.MatchString(unsigned) {
		return "", 0, errors.New("currencyAmount.amount must be a canonical signed decimal string")
	}
	whole, frac, _ := strings.Cut(unsigned, ".")
	if len(frac) > precision {
		return "", 0, fmt.Errorf("%s uses at most %d fractional digits", currency, precision)
	}
	digits := whole + frac + strings.Repeat("0", precision-len(frac))
	if strings.HasPrefix(amount, "-") {
		digits = "-" + digits
	}
	minor, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return "", 0, errors.New("currencyAmount exceeds signed 64-bit minor units")
	}
	return currency, minor, nil
}

func c11ParseStrictBoolean(raw json.RawMessage) (bool, bool) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("true")) {
		return true, true
	}
	if bytes.Equal(trimmed, []byte("false")) {
		return false, true
	}
	return false, false
}

func validateC11EvidenceValue(receipt string, parts []string, raw json.RawMessage) (string, []IntegrityIssue) {
	fields, err := parseC11StrictJSONObject(raw)
	if err != nil {
		return "", []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "value",
			Message:    fmt.Sprintf("%s %s value %v", receipt, formatRecordKey(parts), err),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "value.", fields, c11EvidenceValueAllowedFields)

	rawKind, hasKind := fields["kind"]
	if !hasKind {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "value.kind",
			Message:    fmt.Sprintf("%s %s missing required field value.kind", receipt, formatRecordKey(parts)),
		})
		return "", issues
	}
	if nullField["kind"] {
		return "", issues
	}
	var kind string
	if err := json.Unmarshal(rawKind, &kind); err != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "value.kind",
			Message:    fmt.Sprintf("%s %s value.kind must be a string", receipt, formatRecordKey(parts)),
		})
		return "", issues
	}

	kindField := map[string]string{
		"usd":             "usd",
		"currency_amount": "currencyAmount",
		"bps":             "bps",
		"date":            "date",
		"integer":         "integer",
		"boolean":         "boolean",
		"string":          "string",
	}
	activeField, okKind := kindField[kind]
	if !okKind {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "value.kind",
			Message:    fmt.Sprintf("%s %s has invalid value.kind %q", receipt, formatRecordKey(parts), kind),
		})
		return "", issues
	}

	// Enforce exact 1-to-1 field presence matching kind.
	for _, f := range []string{"usd", "currencyAmount", "bps", "date", "integer", "boolean", "string"} {
		if f == activeField {
			continue
		}
		if _, present := fields[f]; present {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "value." + f,
				Message:    fmt.Sprintf("%s %s value.%s must be omitted when value.kind is %q", receipt, formatRecordKey(parts), f, kind),
			})
		}
	}

	rawVal, hasVal := fields[activeField]
	if !hasVal {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "value." + activeField,
			Message:    fmt.Sprintf("%s %s missing required field value.%s for kind %q", receipt, formatRecordKey(parts), activeField, kind),
		})
		return "", issues
	}
	if nullField[activeField] {
		return "", issues
	}

	var canonicalVal string
	switch kind {
	case "usd":
		if _, objErr := parseC11StrictJSONObject(rawVal); objErr != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "value.usd",
				Message:    fmt.Sprintf("%s %s value.usd %v", receipt, formatRecordKey(parts), objErr),
			})
			return "", issues
		}
		cents, err := parseStoredSignedUSD(rawVal)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "value.usd",
				Message:    fmt.Sprintf("%s %s has invalid value.usd: %v", receipt, formatRecordKey(parts), err),
			})
			return "", issues
		}
		canonicalVal = fmt.Sprintf("usd:%d", cents)

	case "currency_amount":
		ccy, minor, err := parseStoredC11CurrencyMinorUnits(rawVal)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "value.currencyAmount",
				Message:    fmt.Sprintf("%s %s has invalid value.currencyAmount: %v", receipt, formatRecordKey(parts), err),
			})
			return "", issues
		}
		canonicalVal = fmt.Sprintf("currency:%s:%d", ccy, minor)

	case "bps":
		bps, err := parseExactSignedInt64(rawVal)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "value.bps",
				Message:    fmt.Sprintf("%s %s value.bps must be an exact signed integer", receipt, formatRecordKey(parts)),
			})
			return "", issues
		}
		canonicalVal = fmt.Sprintf("bps:%d", bps)

	case "date":
		var d string
		if err := json.Unmarshal(rawVal, &d); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "value.date",
				Message:    fmt.Sprintf("%s %s value.date must be a YYYY-MM-DD string", receipt, formatRecordKey(parts)),
			})
			return "", issues
		}
		if iss := validateStoredCivilDate(receipt, parts, "value.date", d); iss != nil {
			issues = append(issues, *iss)
			return "", issues
		}
		canonicalVal = "date:" + d

	case "integer":
		n, err := parseExactSignedInt64(rawVal)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "value.integer",
				Message:    fmt.Sprintf("%s %s value.integer must be an exact signed integer", receipt, formatRecordKey(parts)),
			})
			return "", issues
		}
		canonicalVal = fmt.Sprintf("int:%d", n)

	case "boolean":
		b, okBool := c11ParseStrictBoolean(rawVal)
		if !okBool {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "value.boolean",
				Message:    fmt.Sprintf("%s %s value.boolean must be a JSON boolean", receipt, formatRecordKey(parts)),
			})
			return "", issues
		}
		if b {
			canonicalVal = "bool:true"
		} else {
			canonicalVal = "bool:false"
		}

	case "string":
		var s string
		if err := json.Unmarshal(rawVal, &s); err != nil || !utf8.ValidString(s) || s == "" || strings.TrimSpace(s) != s || len(s) > c11MaxStringValueBytes {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "value.string",
				Message:    fmt.Sprintf("%s %s value.string must be a nonempty trimmed UTF-8 string of at most %d bytes", receipt, formatRecordKey(parts), c11MaxStringValueBytes),
			})
			return "", issues
		}
		for _, r := range s {
			if unicode.IsControl(r) && r != '\n' && r != '\t' {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "value.string",
					Message:    fmt.Sprintf("%s %s value.string must not contain control characters other than newline and tab", receipt, formatRecordKey(parts)),
				})
				return "", issues
			}
		}
		if reason, bad := DetectStoredCredentialMaterial(s); bad {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "value.string",
				Message:    fmt.Sprintf("%s %s field value.string %s", receipt, formatRecordKey(parts), reason),
			})
			return "", issues
		}
		canonicalVal = "str:" + s
	}

	return canonicalVal, issues
}

func validateC11EvidenceLocator(receipt string, parts []string, raw json.RawMessage) []IntegrityIssue {
	fields, err := parseC11StrictJSONObject(raw)
	if err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "locator",
			Message:    fmt.Sprintf("%s %s locator %v", receipt, formatRecordKey(parts), err),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "locator.", fields, c11EvidenceLocatorAllowedFields)

	populated := 0
	var pageStart int64
	hasPageStart := false
	if rawPS, ok := fields["pageStart"]; ok && !nullField["pageStart"] {
		n, err := parseExactPositiveInt64(rawPS)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "locator.pageStart",
				Message:    fmt.Sprintf("%s %s locator.pageStart must be a positive integer", receipt, formatRecordKey(parts)),
			})
		} else {
			pageStart = n
			hasPageStart = true
			populated++
		}
	}
	if rawPE, ok := fields["pageEnd"]; ok && !nullField["pageEnd"] {
		n, err := parseExactPositiveInt64(rawPE)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "locator.pageEnd",
				Message:    fmt.Sprintf("%s %s locator.pageEnd must be a positive integer", receipt, formatRecordKey(parts)),
			})
		} else if !hasPageStart {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "locator.pageEnd",
				Message:    fmt.Sprintf("%s %s locator.pageEnd requires locator.pageStart", receipt, formatRecordKey(parts)),
			})
		} else if n < pageStart {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "locator.pageEnd",
				Message:    fmt.Sprintf("%s %s locator.pageEnd must be >= locator.pageStart", receipt, formatRecordKey(parts)),
			})
		} else {
			populated++
		}
	}

	for _, spec := range []struct {
		field    string
		maxBytes int
	}{
		{"section", c11MaxLocatorSectionBytes},
		{"lineOrBox", c11MaxLocatorLineOrBoxBytes},
		{"anchorLabel", c11MaxLocatorAnchorBytes},
	} {
		if rawStr, ok := fields[spec.field]; ok && !nullField[spec.field] {
			var s string
			if err := json.Unmarshal(rawStr, &s); err != nil || !isValidA1BoundedSingleLine(s, spec.maxBytes, false) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "locator." + spec.field,
					Message:    fmt.Sprintf("%s %s locator.%s must be a nonempty single-line string of at most %d bytes", receipt, formatRecordKey(parts), spec.field, spec.maxBytes),
				})
			} else if reason, bad := DetectStoredCredentialMaterial(s); bad {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "locator." + spec.field,
					Message:    fmt.Sprintf("%s %s field locator.%s %s", receipt, formatRecordKey(parts), spec.field, reason),
				})
			} else {
				populated++
			}
		}
	}

	if rawSpan, ok := fields["characterSpan"]; ok && !nullField["characterSpan"] {
		var span string
		if err := json.Unmarshal(rawSpan, &span); err != nil || !c11CharacterSpanRe.MatchString(span) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "locator.characterSpan",
				Message:    fmt.Sprintf("%s %s locator.characterSpan must match ^[0-9]+:[0-9]+$", receipt, formatRecordKey(parts)),
			})
		} else {
			startStr, endStr, _ := strings.Cut(span, ":")
			startOff, errStart := strconv.ParseInt(startStr, 10, 64)
			endOff, errEnd := strconv.ParseInt(endStr, 10, 64)
			if errStart != nil || errEnd != nil || startOff < 0 || endOff < startOff {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "locator.characterSpan",
					Message:    fmt.Sprintf("%s %s locator.characterSpan must have valid int64 bounds with start <= end", receipt, formatRecordKey(parts)),
				})
			} else {
				populated++
			}
		}
	}

	if populated == 0 && len(issues) == 0 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "locator",
			Message:    fmt.Sprintf("%s %s locator must populate at least one field", receipt, formatRecordKey(parts)),
		})
	}
	return issues
}

type c11ParsedRelatedRevision struct {
	domain   string
	keyParts []string
	rev      int64
}

func compareC11RelatedRevision(a, b c11ParsedRelatedRevision) int {
	if c := strings.Compare(a.domain, b.domain); c != 0 {
		return c
	}
	if c := slices.Compare(a.keyParts, b.keyParts); c != 0 {
		return c
	}
	return cmp.Compare(a.rev, b.rev)
}

func validateC11RelatedRevisions(receipt string, parts []string, raw json.RawMessage) []IntegrityIssue {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || items == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "relatedRevisions",
			Message:    fmt.Sprintf("%s %s relatedRevisions must be a JSON array", receipt, formatRecordKey(parts)),
		}}
	}
	if len(items) > c11MaxRelatedRevisions {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "relatedRevisions",
			Message:    fmt.Sprintf("%s %s relatedRevisions exceeds maximum of %d entries", receipt, formatRecordKey(parts), c11MaxRelatedRevisions),
		}}
	}

	var issues []IntegrityIssue
	parsed := make([]c11ParsedRelatedRevision, 0, len(items))
	allValid := true

	for idx, rawItem := range items {
		prefix := fmt.Sprintf("relatedRevisions[%d].", idx)
		itemFields, err := parseC11StrictJSONObject(rawItem)
		if err != nil {
			allValid = false
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      fmt.Sprintf("relatedRevisions[%d]", idx),
				Message:    fmt.Sprintf("%s %s relatedRevisions[%d] %v", receipt, formatRecordKey(parts), idx, err),
			})
			continue
		}
		itemNull, itemIssues := checkC6ObjectFields(receipt, parts, prefix, itemFields, c11RelatedRevisionAllowedFields)
		if len(itemIssues) > 0 {
			allValid = false
			issues = append(issues, itemIssues...)
		}

		var entry c11ParsedRelatedRevision
		entryValid := len(itemIssues) == 0

		rawTR, hasTR := itemFields["targetRef"]
		if !hasTR {
			entryValid = false
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + "targetRef",
				Message:    fmt.Sprintf("%s %s missing required field %stargetRef", receipt, formatRecordKey(parts), prefix),
			})
		} else if !itemNull["targetRef"] {
			trFields, err := parseC11StrictJSONObject(rawTR)
			if err != nil {
				entryValid = false
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + "targetRef",
					Message:    fmt.Sprintf("%s %s %stargetRef %v", receipt, formatRecordKey(parts), prefix, err),
				})
			} else {
				trPrefix := prefix + "targetRef."
				trNull, trIssues := checkC6ObjectFields(receipt, parts, trPrefix, trFields, c11AuditTargetRefAllowedFields)
				if len(trIssues) > 0 {
					entryValid = false
					issues = append(issues, trIssues...)
				}
				if rawDom, ok := trFields["domain"]; !ok {
					entryValid = false
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      trPrefix + "domain",
						Message:    fmt.Sprintf("%s %s missing required field %sdomain", receipt, formatRecordKey(parts), trPrefix),
					})
				} else if !trNull["domain"] {
					var dom string
					if err := json.Unmarshal(rawDom, &dom); err != nil || !isValidC6DocumentID(dom) {
						entryValid = false
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      trPrefix + "domain",
							Message:    fmt.Sprintf("%s %s has invalid %sdomain", receipt, formatRecordKey(parts), trPrefix),
						})
					} else if reason, bad := DetectStoredCredentialMaterial(dom); bad {
						entryValid = false
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      trPrefix + "domain",
							Message:    fmt.Sprintf("%s %s field %sdomain %s", receipt, formatRecordKey(parts), trPrefix, reason),
						})
					} else {
						entry.domain = dom
					}
				}
				if rawKP, ok := trFields["keyParts"]; !ok {
					entryValid = false
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      trPrefix + "keyParts",
						Message:    fmt.Sprintf("%s %s missing required field %skeyParts", receipt, formatRecordKey(parts), trPrefix),
					})
				} else if !trNull["keyParts"] {
					var kpRaw []json.RawMessage
					if err := json.Unmarshal(rawKP, &kpRaw); err != nil || len(kpRaw) == 0 {
						entryValid = false
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      trPrefix + "keyParts",
							Message:    fmt.Sprintf("%s %s %skeyParts must be a nonempty array of strings", receipt, formatRecordKey(parts), trPrefix),
						})
					} else {
						kp := make([]string, 0, len(kpRaw))
						for j, elem := range kpRaw {
							var p string
							if err := json.Unmarshal(elem, &p); err != nil || p == "" || !utf8.ValidString(p) || strings.IndexFunc(p, unicode.IsControl) >= 0 || len(p) > c11MaxAuditKeyPartBytes {
								entryValid = false
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      fmt.Sprintf("%skeyParts[%d]", trPrefix, j),
									Message:    fmt.Sprintf("%s %s %skeyParts[%d] must be a nonempty UTF-8 string without control characters", receipt, formatRecordKey(parts), trPrefix, j),
								})
								continue
							}
							if reason, bad := DetectStoredCredentialMaterial(p); bad {
								entryValid = false
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      fmt.Sprintf("%skeyParts[%d]", trPrefix, j),
									Message:    fmt.Sprintf("%s %s field %skeyParts[%d] %s", receipt, formatRecordKey(parts), trPrefix, j, reason),
								})
								continue
							}
							kp = append(kp, p)
						}
						entry.keyParts = kp
					}
				}
			}
		} else {
			entryValid = false
		}

		if rawRev, ok := itemFields["revision"]; !ok {
			entryValid = false
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + "revision",
				Message:    fmt.Sprintf("%s %s missing required field %srevision", receipt, formatRecordKey(parts), prefix),
			})
		} else if !itemNull["revision"] {
			var revStr string
			if err := json.Unmarshal(rawRev, &revStr); err != nil {
				entryValid = false
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + "revision",
					Message:    fmt.Sprintf("%s %s %srevision must be a canonical revision string", receipt, formatRecordKey(parts), prefix),
				})
			} else if revNum, err := ParseCanonicalRevision(revStr); err != nil {
				entryValid = false
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + "revision",
					Message:    fmt.Sprintf("%s %s %srevision must be a canonical positive integer revision", receipt, formatRecordKey(parts), prefix),
				})
			} else {
				entry.rev = revNum
			}
		} else {
			entryValid = false
		}

		if !entryValid {
			allValid = false
		} else {
			parsed = append(parsed, entry)
		}
	}

	if allValid {
		for i := 1; i < len(parsed); i++ {
			cmpRes := compareC11RelatedRevision(parsed[i-1], parsed[i])
			if cmpRes == 0 {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "relatedRevisions",
					Message:    fmt.Sprintf("%s %s relatedRevisions must not contain duplicate entries", receipt, formatRecordKey(parts)),
				})
				break
			}
			if cmpRes > 0 {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "relatedRevisions",
					Message:    fmt.Sprintf("%s %s relatedRevisions must be in canonical sorted order", receipt, formatRecordKey(parts)),
				})
				break
			}
		}
	}
	return issues
}

// validateEvidenceRefPayload validates a stored C11 EvidenceRef/v1 payload.
// Live cross-entity existence checks (DocumentRef, DataSource, HouseholdEntity,
// canonical targets) remain write-time policy so archiving an entity/document
// later never invalidates historical provenance during VerifyReader or ImportSnapshot.
func validateEvidenceRefPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	rawFields, err := parseC11StrictJSONObject(rawPayload)
	if err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "payload",
			Message:    fmt.Sprintf("%s %s payload %v", receipt, formatRecordKey(parts), err),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "", rawFields, c11EvidenceRefAllowedFields)

	// 1. id (required C11 record ID, must match parts[0]).
	var id string
	if rawID, ok := rawFields["id"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s missing required field id", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["id"] {
		if err := json.Unmarshal(rawID, &id); err != nil || !isValidC11RecordID(id) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s has invalid id", receipt, formatRecordKey(parts)),
			})
			id = ""
		} else if len(parts) > 0 && isValidC11RecordID(parts[0]) && id != parts[0] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), id, parts[0]),
			})
		}
	}

	// 2. targetRef (required canonical 15-kind EvidenceTargetRef).
	if rawTR, ok := rawFields["targetRef"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "targetRef",
			Message:    fmt.Sprintf("%s %s missing required field targetRef", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["targetRef"] {
		var tr string
		if err := json.Unmarshal(rawTR, &tr); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "targetRef",
				Message:    fmt.Sprintf("%s %s targetRef must be a string", receipt, formatRecordKey(parts)),
			})
		} else if _, _, err := parseCanonicalC11TargetRef(tr); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "targetRef",
				Message:    fmt.Sprintf("%s %s has invalid targetRef: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}

	// 3. fieldPath (required strict RFC 6901 JSON Pointer).
	if rawFP, ok := rawFields["fieldPath"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "fieldPath",
			Message:    fmt.Sprintf("%s %s missing required field fieldPath", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["fieldPath"] {
		var fp string
		if err := json.Unmarshal(rawFP, &fp); err != nil || !isValidC11FieldPath(fp) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "fieldPath",
				Message:    fmt.Sprintf("%s %s has invalid fieldPath", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 4. value & 5. canonicalValue (exact 1-to-1 typed value & canonical agreement).
	var expectedCanonicalValue string
	hasExpectedCanonical := false
	if rawVal, ok := rawFields["value"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "value",
			Message:    fmt.Sprintf("%s %s missing required field value", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["value"] {
		cv, valIssues := validateC11EvidenceValue(receipt, parts, rawVal)
		issues = append(issues, valIssues...)
		if len(valIssues) == 0 && cv != "" {
			expectedCanonicalValue = cv
			hasExpectedCanonical = true
		}
	}

	if rawCV, ok := rawFields["canonicalValue"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "canonicalValue",
			Message:    fmt.Sprintf("%s %s missing required field canonicalValue", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["canonicalValue"] {
		var cv string
		if err := json.Unmarshal(rawCV, &cv); err != nil || cv == "" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "canonicalValue",
				Message:    fmt.Sprintf("%s %s canonicalValue must be a nonempty string", receipt, formatRecordKey(parts)),
			})
		} else if reason, bad := DetectStoredCredentialMaterial(cv); bad {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "canonicalValue",
				Message:    fmt.Sprintf("%s %s field canonicalValue %s", receipt, formatRecordKey(parts), reason),
			})
		} else if hasExpectedCanonical && cv != expectedCanonicalValue {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "canonicalValue",
				Message:    fmt.Sprintf("%s %s canonicalValue does not match typed value encoding", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 6. documentRefId & 7. documentSha256 (paired).
	var docRefID string
	if rawDocID, ok := rawFields["documentRefId"]; ok && !nullField["documentRefId"] {
		if err := json.Unmarshal(rawDocID, &docRefID); err != nil || !isValidC6DocumentID(docRefID) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "documentRefId",
				Message:    fmt.Sprintf("%s %s has invalid documentRefId", receipt, formatRecordKey(parts)),
			})
			docRefID = ""
		} else if reason, bad := DetectStoredCredentialMaterial(docRefID); bad {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "documentRefId",
				Message:    fmt.Sprintf("%s %s field documentRefId %s", receipt, formatRecordKey(parts), reason),
			})
		}
	}
	rawDocSHA, hasDocSHA := rawFields["documentSha256"]
	if docRefID != "" {
		if !hasDocSHA {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "documentSha256",
				Message:    fmt.Sprintf("%s %s requires documentSha256 when documentRefId is set", receipt, formatRecordKey(parts)),
			})
		} else if !nullField["documentSha256"] {
			var sha string
			if err := json.Unmarshal(rawDocSHA, &sha); err != nil || !isValidC11LowerHexSHA256(sha) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "documentSha256",
					Message:    fmt.Sprintf("%s %s documentSha256 must be a 64-character lowercase hex SHA-256 digest", receipt, formatRecordKey(parts)),
				})
			}
		}
	} else if hasDocSHA && !nullField["documentSha256"] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "documentSha256",
			Message:    fmt.Sprintf("%s %s documentSha256 requires documentRefId", receipt, formatRecordKey(parts)),
		})
	}

	// 8. dataSourceId, 9. dataSourceDomain, 10. sourceRecordId (paired).
	var dataSourceID string
	if rawDSID, ok := rawFields["dataSourceId"]; ok && !nullField["dataSourceId"] {
		if err := json.Unmarshal(rawDSID, &dataSourceID); err != nil || !isValidA1DataSourceID(dataSourceID) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "dataSourceId",
				Message:    fmt.Sprintf("%s %s has invalid dataSourceId", receipt, formatRecordKey(parts)),
			})
			dataSourceID = ""
		}
	}
	rawDSDomain, hasDSDomain := rawFields["dataSourceDomain"]
	rawSRID, hasSRID := rawFields["sourceRecordId"]
	if dataSourceID != "" {
		if !hasDSDomain {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "dataSourceDomain",
				Message:    fmt.Sprintf("%s %s requires dataSourceDomain when dataSourceId is set", receipt, formatRecordKey(parts)),
			})
		} else if !nullField["dataSourceDomain"] {
			var dom string
			if err := json.Unmarshal(rawDSDomain, &dom); err != nil || !isValidA1Domain(dom) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "dataSourceDomain",
					Message:    fmt.Sprintf("%s %s has invalid dataSourceDomain", receipt, formatRecordKey(parts)),
				})
			}
		}
		if hasSRID && !nullField["sourceRecordId"] {
			var srid string
			if err := json.Unmarshal(rawSRID, &srid); err != nil || !isValidA1ExternalID(srid, c11MaxSourceRecordIDBytes) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "sourceRecordId",
					Message:    fmt.Sprintf("%s %s sourceRecordId must be a nonempty single-line string of at most %d bytes", receipt, formatRecordKey(parts), c11MaxSourceRecordIDBytes),
				})
			} else if reason, bad := DetectStoredCredentialMaterial(srid); bad {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "sourceRecordId",
					Message:    fmt.Sprintf("%s %s field sourceRecordId %s", receipt, formatRecordKey(parts), reason),
				})
			}
		}
	} else {
		if hasDSDomain && !nullField["dataSourceDomain"] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "dataSourceDomain",
				Message:    fmt.Sprintf("%s %s dataSourceDomain requires dataSourceId", receipt, formatRecordKey(parts)),
			})
		}
		if hasSRID && !nullField["sourceRecordId"] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "sourceRecordId",
				Message:    fmt.Sprintf("%s %s sourceRecordId requires dataSourceId", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 12. effectiveDate & 13. observedAt.
	if rawED, ok := rawFields["effectiveDate"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "effectiveDate",
			Message:    fmt.Sprintf("%s %s missing required field effectiveDate", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["effectiveDate"] {
		var ed string
		if err := json.Unmarshal(rawED, &ed); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "effectiveDate",
				Message:    fmt.Sprintf("%s %s effectiveDate must be a YYYY-MM-DD string", receipt, formatRecordKey(parts)),
			})
		} else if iss := validateStoredCivilDate(receipt, parts, "effectiveDate", ed); iss != nil {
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

	// 14. extractionMethod, 15. qualityState, 16. verificationStatus.
	var extractionMethod string
	if rawEM, ok := rawFields["extractionMethod"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "extractionMethod",
			Message:    fmt.Sprintf("%s %s missing required field extractionMethod", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["extractionMethod"] {
		if err := json.Unmarshal(rawEM, &extractionMethod); err != nil || !isValidC11ExtractionMethod(extractionMethod) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "extractionMethod",
				Message:    fmt.Sprintf("%s %s has invalid extractionMethod", receipt, formatRecordKey(parts)),
			})
			extractionMethod = ""
		}
	}

	if extractionMethod != "" && docRefID == "" && dataSourceID == "" &&
		extractionMethod != "manual_entry" && extractionMethod != "derived_calculation" {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "extractionMethod",
			Message:    fmt.Sprintf("%s %s requires documentRefId, dataSourceId, or manual_entry/derived_calculation extractionMethod", receipt, formatRecordKey(parts)),
		})
	}

	// 11. locator (validated when present; required for document-backed structured/automated methods).
	rawLoc, hasLoc := rawFields["locator"]
	if hasLoc && !nullField["locator"] {
		issues = append(issues, validateC11EvidenceLocator(receipt, parts, rawLoc)...)
	} else if !hasLoc && docRefID != "" && c11MethodRequiresLocatorWithDocument(extractionMethod) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "locator",
			Message:    fmt.Sprintf("%s %s locator is required for document-backed %s evidence", receipt, formatRecordKey(parts), extractionMethod),
		})
	}

	var qualityState string
	if rawQS, ok := rawFields["qualityState"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "qualityState",
			Message:    fmt.Sprintf("%s %s missing required field qualityState", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["qualityState"] {
		if err := json.Unmarshal(rawQS, &qualityState); err != nil || !isValidC11QualityState(qualityState) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "qualityState",
				Message:    fmt.Sprintf("%s %s has invalid qualityState", receipt, formatRecordKey(parts)),
			})
			qualityState = ""
		}
	}

	var verificationStatus string
	if rawVS, ok := rawFields["verificationStatus"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "verificationStatus",
			Message:    fmt.Sprintf("%s %s missing required field verificationStatus", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["verificationStatus"] {
		if err := json.Unmarshal(rawVS, &verificationStatus); err != nil || !isValidC11VerificationStatus(verificationStatus) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "verificationStatus",
				Message:    fmt.Sprintf("%s %s has invalid verificationStatus", receipt, formatRecordKey(parts)),
			})
			verificationStatus = ""
		}
	}

	// 17. authorityRank (optional 1..1000) & 18. modelConfidenceBps (optional 0..10000).
	if rawRank, ok := rawFields["authorityRank"]; ok && !nullField["authorityRank"] {
		rank, okInt := parseStoredExactInt(rawRank)
		if !okInt || rank < c11MinAuthorityRank || rank > c11MaxAuthorityRank {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "authorityRank",
				Message:    fmt.Sprintf("%s %s authorityRank must be an integer between %d and %d", receipt, formatRecordKey(parts), c11MinAuthorityRank, c11MaxAuthorityRank),
			})
		}
	}
	if rawConf, ok := rawFields["modelConfidenceBps"]; ok && !nullField["modelConfidenceBps"] {
		conf, okInt := parseStoredExactInt(rawConf)
		if !okInt || conf < c11MinModelConfidenceBps || conf > c11MaxModelConfidenceBps {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "modelConfidenceBps",
				Message:    fmt.Sprintf("%s %s modelConfidenceBps must be an integer between %d and %d", receipt, formatRecordKey(parts), c11MinModelConfidenceBps, c11MaxModelConfidenceBps),
			})
		}
	}

	// 19. extractionAgent (optional single-line <= 80 bytes, credential-screened).
	if rawAgent, ok := rawFields["extractionAgent"]; ok && !nullField["extractionAgent"] {
		var agent string
		if err := json.Unmarshal(rawAgent, &agent); err != nil || !isValidA1BoundedSingleLine(agent, c11MaxExtractionAgentBytes, false) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "extractionAgent",
				Message:    fmt.Sprintf("%s %s extractionAgent must be a nonempty single-line string of at most %d bytes", receipt, formatRecordKey(parts), c11MaxExtractionAgentBytes),
			})
		} else if reason, bad := DetectStoredCredentialMaterial(agent); bad {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "extractionAgent",
				Message:    fmt.Sprintf("%s %s field extractionAgent %s", receipt, formatRecordKey(parts), reason),
			})
		}
	}

	// 20. intakeId (optional C11 record ID).
	if rawIntakeID, ok := rawFields["intakeId"]; ok && !nullField["intakeId"] {
		var intakeID string
		if err := json.Unmarshal(rawIntakeID, &intakeID); err != nil || !isValidC11RecordID(intakeID) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "intakeId",
				Message:    fmt.Sprintf("%s %s has invalid intakeId", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 21. verifiedAt & 22. verifiedByEntityId.
	var verifiedAt string
	if rawVA, ok := rawFields["verifiedAt"]; ok && !nullField["verifiedAt"] {
		va, iss := validateA1RecordedAt(receipt, parts, "verifiedAt", rawVA)
		if iss != nil {
			issues = append(issues, *iss)
		} else {
			verifiedAt = va
		}
	}
	var verifiedByEntityID string
	if rawVBE, ok := rawFields["verifiedByEntityId"]; ok && !nullField["verifiedByEntityId"] {
		if err := json.Unmarshal(rawVBE, &verifiedByEntityID); err != nil || !isValidC6DocumentID(verifiedByEntityID) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "verifiedByEntityId",
				Message:    fmt.Sprintf("%s %s has invalid verifiedByEntityId", receipt, formatRecordKey(parts)),
			})
			verifiedByEntityID = ""
		} else if reason, bad := DetectStoredCredentialMaterial(verifiedByEntityID); bad {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "verifiedByEntityId",
				Message:    fmt.Sprintf("%s %s field verifiedByEntityId %s", receipt, formatRecordKey(parts), reason),
			})
		}
	}

	// 23. verificationNote & 27. notes (optional multiline <= 500 bytes, credential-screened).
	for _, field := range []string{"verificationNote", "notes"} {
		if rawNote, ok := rawFields[field]; ok && !nullField[field] {
			var note string
			if err := json.Unmarshal(rawNote, &note); err != nil || !isValidA1MultilineNote(note, c11MaxNoteBytes) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      field,
					Message:    fmt.Sprintf("%s %s %s must be a valid UTF-8 string of at most %d bytes without disallowed control characters", receipt, formatRecordKey(parts), field, c11MaxNoteBytes),
				})
			} else if reason, bad := DetectStoredCredentialMaterial(note); bad {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      field,
					Message:    fmt.Sprintf("%s %s field %s %s", receipt, formatRecordKey(parts), field, reason),
				})
			}
		}
	}

	// 24. supersededByEvidenceId (required iff verificationStatus == "superseded", != id).
	rawSup, hasSup := rawFields["supersededByEvidenceId"]
	if verificationStatus == "superseded" {
		if !hasSup {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "supersededByEvidenceId",
				Message:    fmt.Sprintf("%s %s requires supersededByEvidenceId when verificationStatus is superseded", receipt, formatRecordKey(parts)),
			})
		} else if !nullField["supersededByEvidenceId"] {
			var sup string
			if err := json.Unmarshal(rawSup, &sup); err != nil || !isValidC11RecordID(sup) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "supersededByEvidenceId",
					Message:    fmt.Sprintf("%s %s has invalid supersededByEvidenceId", receipt, formatRecordKey(parts)),
				})
			} else if id != "" && sup == id {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "supersededByEvidenceId",
					Message:    fmt.Sprintf("%s %s supersededByEvidenceId must not reference self", receipt, formatRecordKey(parts)),
				})
			}
		}
	} else if hasSup && !nullField["supersededByEvidenceId"] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "supersededByEvidenceId",
			Message:    fmt.Sprintf("%s %s supersededByEvidenceId is only allowed when verificationStatus is superseded", receipt, formatRecordKey(parts)),
		})
	}

	// State & verification structural invariants at rest (aligned 1:1 with planning/evidence_types.go).
	hasVerifiedAt := verifiedAt != ""
	hasVerifiedBy := verifiedByEntityID != ""
	if hasVerifiedAt != hasVerifiedBy {
		if !hasVerifiedAt {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "verifiedAt",
				Message:    fmt.Sprintf("%s %s verifiedAt is required when verifiedByEntityId is set", receipt, formatRecordKey(parts)),
			})
		} else {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "verifiedByEntityId",
				Message:    fmt.Sprintf("%s %s verifiedByEntityId is required when verifiedAt is set", receipt, formatRecordKey(parts)),
			})
		}
	}
	hasHumanVerification := hasVerifiedAt && hasVerifiedBy

	if verificationStatus == "unverified" && hasHumanVerification {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "verifiedAt",
			Message:    fmt.Sprintf("%s %s verifiedAt and verifiedByEntityId must be omitted when verificationStatus is unverified", receipt, formatRecordKey(parts)),
		})
	}
	if verificationStatus == "rejected" && !hasHumanVerification {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "verifiedByEntityId",
			Message:    fmt.Sprintf("%s %s rejected evidence requires both verifiedByEntityId and verifiedAt", receipt, formatRecordKey(parts)),
		})
	}
	if qualityState == "unverified_extraction" && verificationStatus == "verified" {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "verificationStatus",
			Message:    fmt.Sprintf("%s %s unverified_extraction cannot have verificationStatus verified", receipt, formatRecordKey(parts)),
		})
	}
	if isC11AutomatedExtractionMethod(extractionMethod) && verificationStatus == "verified" && !hasHumanVerification {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "verifiedByEntityId",
			Message:    fmt.Sprintf("%s %s automated extraction requires explicit human verification to be verified", receipt, formatRecordKey(parts)),
		})
	}
	if qualityState == "authoritative_observed" {
		if verificationStatus == "unverified" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "verificationStatus",
				Message:    fmt.Sprintf("%s %s authoritative_observed cannot have verificationStatus unverified", receipt, formatRecordKey(parts)),
			})
		}
		if dataSourceID == "" && !(docRefID != "" && hasHumanVerification) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "qualityState",
				Message:    fmt.Sprintf("%s %s authoritative_observed requires dataSourceId or documentRefId with human verification", receipt, formatRecordKey(parts)),
			})
		}
	}
	if qualityState == "manual_attested" {
		if verificationStatus == "unverified" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "verificationStatus",
				Message:    fmt.Sprintf("%s %s manual_attested cannot have verificationStatus unverified", receipt, formatRecordKey(parts)),
			})
		}
		if !hasHumanVerification {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "verifiedByEntityId",
				Message:    fmt.Sprintf("%s %s manual_attested requires both verifiedByEntityId and verifiedAt", receipt, formatRecordKey(parts)),
			})
		}
	}
	if verificationStatus == "verified" && dataSourceID == "" && !hasHumanVerification {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "verifiedByEntityId",
			Message:    fmt.Sprintf("%s %s verified evidence without dataSourceId requires both verifiedByEntityId and verifiedAt", receipt, formatRecordKey(parts)),
		})
	}

	// 25. relatedRevisions (optional sorted unique array).
	if rawRel, ok := rawFields["relatedRevisions"]; ok && !nullField["relatedRevisions"] {
		issues = append(issues, validateC11RelatedRevisions(receipt, parts, rawRel)...)
	}

	// 26. evidenceDigest (required 64-char lowercase hex SHA-256).
	if rawDig, ok := rawFields["evidenceDigest"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "evidenceDigest",
			Message:    fmt.Sprintf("%s %s missing required field evidenceDigest", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["evidenceDigest"] {
		var dig string
		if err := json.Unmarshal(rawDig, &dig); err != nil || !isValidC11LowerHexSHA256(dig) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "evidenceDigest",
				Message:    fmt.Sprintf("%s %s evidenceDigest must be a 64-character lowercase hex SHA-256 digest", receipt, formatRecordKey(parts)),
			})
		}
	}

	return issues
}

// validateExtractionIntakePayload validates a stored C11 ExtractionIntake/v1 payload.
func validateExtractionIntakePayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	rawFields, err := parseC11StrictJSONObject(rawPayload)
	if err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "payload",
			Message:    fmt.Sprintf("%s %s payload %v", receipt, formatRecordKey(parts), err),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "", rawFields, c11ExtractionIntakeAllowedFields)

	// 1. id (required C11 record ID, must match parts[0]).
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
		if err := json.Unmarshal(rawID, &id); err != nil || !isValidC11RecordID(id) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s has invalid id", receipt, formatRecordKey(parts)),
			})
		} else if len(parts) > 0 && isValidC11RecordID(parts[0]) && id != parts[0] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), id, parts[0]),
			})
		}
	}

	// 2. documentRefId (required C2 DocumentRef ID).
	if rawDocID, ok := rawFields["documentRefId"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "documentRefId",
			Message:    fmt.Sprintf("%s %s missing required field documentRefId", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["documentRefId"] {
		var docID string
		if err := json.Unmarshal(rawDocID, &docID); err != nil || !isValidC6DocumentID(docID) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "documentRefId",
				Message:    fmt.Sprintf("%s %s has invalid documentRefId", receipt, formatRecordKey(parts)),
			})
		} else if reason, bad := DetectStoredCredentialMaterial(docID); bad {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "documentRefId",
				Message:    fmt.Sprintf("%s %s field documentRefId %s", receipt, formatRecordKey(parts), reason),
			})
		}
	}

	// 3. documentSha256 (required 64-char lowercase hex SHA-256).
	if rawDocSHA, ok := rawFields["documentSha256"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "documentSha256",
			Message:    fmt.Sprintf("%s %s missing required field documentSha256", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["documentSha256"] {
		var sha string
		if err := json.Unmarshal(rawDocSHA, &sha); err != nil || !isValidC11LowerHexSHA256(sha) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "documentSha256",
				Message:    fmt.Sprintf("%s %s documentSha256 must be a 64-character lowercase hex SHA-256 digest", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 4. documentProfile (required 8-value closed enum).
	if rawProf, ok := rawFields["documentProfile"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "documentProfile",
			Message:    fmt.Sprintf("%s %s missing required field documentProfile", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["documentProfile"] {
		var prof string
		if err := json.Unmarshal(rawProf, &prof); err != nil || !isValidC11DocumentProfile(prof) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "documentProfile",
				Message:    fmt.Sprintf("%s %s has invalid documentProfile", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 5. dataSourceId (optional A1 DataSource ID).
	if rawDSID, ok := rawFields["dataSourceId"]; ok && !nullField["dataSourceId"] {
		var dsid string
		if err := json.Unmarshal(rawDSID, &dsid); err != nil || !isValidA1DataSourceID(dsid) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "dataSourceId",
				Message:    fmt.Sprintf("%s %s has invalid dataSourceId", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 6. extractionMethod (required 5-value closed intake enum).
	if rawEM, ok := rawFields["extractionMethod"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "extractionMethod",
			Message:    fmt.Sprintf("%s %s missing required field extractionMethod", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["extractionMethod"] {
		var em string
		if err := json.Unmarshal(rawEM, &em); err != nil || !isValidC11IntakeExtractionMethod(em) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "extractionMethod",
				Message:    fmt.Sprintf("%s %s has invalid extractionMethod", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 7. extractionAgent (required single-line <= 80 bytes, credential-screened).
	if rawAgent, ok := rawFields["extractionAgent"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "extractionAgent",
			Message:    fmt.Sprintf("%s %s missing required field extractionAgent", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["extractionAgent"] {
		var agent string
		if err := json.Unmarshal(rawAgent, &agent); err != nil || !isValidA1BoundedSingleLine(agent, c11MaxExtractionAgentBytes, false) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "extractionAgent",
				Message:    fmt.Sprintf("%s %s extractionAgent must be a nonempty single-line string of at most %d bytes", receipt, formatRecordKey(parts), c11MaxExtractionAgentBytes),
			})
		} else if reason, bad := DetectStoredCredentialMaterial(agent); bad {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "extractionAgent",
				Message:    fmt.Sprintf("%s %s field extractionAgent %s", receipt, formatRecordKey(parts), reason),
			})
		}
	}

	// 8. completeness (required partial | complete).
	if rawComp, ok := rawFields["completeness"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "completeness",
			Message:    fmt.Sprintf("%s %s missing required field completeness", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["completeness"] {
		var comp string
		if err := json.Unmarshal(rawComp, &comp); err != nil || !isValidC11Completeness(comp) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "completeness",
				Message:    fmt.Sprintf("%s %s has invalid completeness", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 9. contentDigest (required 64-char lowercase hex SHA-256).
	if rawCD, ok := rawFields["contentDigest"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "contentDigest",
			Message:    fmt.Sprintf("%s %s missing required field contentDigest", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["contentDigest"] {
		var cd string
		if err := json.Unmarshal(rawCD, &cd); err != nil || !isValidC11LowerHexSHA256(cd) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "contentDigest",
				Message:    fmt.Sprintf("%s %s contentDigest must be a 64-character lowercase hex SHA-256 digest", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 10. extractedEvidenceIds (required JSON array of 1..500 unique valid C11 record IDs).
	if rawEIDs, ok := rawFields["extractedEvidenceIds"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "extractedEvidenceIds",
			Message:    fmt.Sprintf("%s %s missing required field extractedEvidenceIds", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["extractedEvidenceIds"] {
		var items []json.RawMessage
		if err := json.Unmarshal(rawEIDs, &items); err != nil || len(items) < c11IntakeMinEvidenceIDs || len(items) > c11IntakeMaxEvidenceIDs {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "extractedEvidenceIds",
				Message:    fmt.Sprintf("%s %s extractedEvidenceIds must be a JSON array of %d..%d IDs", receipt, formatRecordKey(parts), c11IntakeMinEvidenceIDs, c11IntakeMaxEvidenceIDs),
			})
		} else {
			seen := make(map[string]struct{}, len(items))
			for idx, elem := range items {
				var eid string
				if err := json.Unmarshal(elem, &eid); err != nil || !isValidC11RecordID(eid) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fmt.Sprintf("extractedEvidenceIds[%d]", idx),
						Message:    fmt.Sprintf("%s %s has invalid extractedEvidenceIds[%d]", receipt, formatRecordKey(parts), idx),
					})
					continue
				}
				if _, dup := seen[eid]; dup {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fmt.Sprintf("extractedEvidenceIds[%d]", idx),
						Message:    fmt.Sprintf("%s %s extractedEvidenceIds contains duplicate ID", receipt, formatRecordKey(parts)),
					})
					continue
				}
				seen[eid] = struct{}{}
			}
		}
	}

	// 11. unextractedFields (optional JSON array of <= 256 unique valid field paths).
	if rawUF, ok := rawFields["unextractedFields"]; ok && !nullField["unextractedFields"] {
		var items []json.RawMessage
		if err := json.Unmarshal(rawUF, &items); err != nil || items == nil || len(items) > c11IntakeMaxUnextractedFields {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "unextractedFields",
				Message:    fmt.Sprintf("%s %s unextractedFields must be a JSON array of at most %d field paths", receipt, formatRecordKey(parts), c11IntakeMaxUnextractedFields),
			})
		} else {
			seen := make(map[string]struct{}, len(items))
			for idx, elem := range items {
				var fp string
				if err := json.Unmarshal(elem, &fp); err != nil || !isValidC11FieldPath(fp) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fmt.Sprintf("unextractedFields[%d]", idx),
						Message:    fmt.Sprintf("%s %s has invalid unextractedFields[%d]", receipt, formatRecordKey(parts), idx),
					})
					continue
				}
				if _, dup := seen[fp]; dup {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fmt.Sprintf("unextractedFields[%d]", idx),
						Message:    fmt.Sprintf("%s %s unextractedFields contains duplicate field path", receipt, formatRecordKey(parts)),
					})
					continue
				}
				seen[fp] = struct{}{}
			}
		}
	}

	// 12. stagedProposalId (optional C6 ChangeProposal ID, credential-screened).
	if rawPID, ok := rawFields["stagedProposalId"]; ok && !nullField["stagedProposalId"] {
		var pid string
		if err := json.Unmarshal(rawPID, &pid); err != nil || !isValidC6RecordID(pid) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "stagedProposalId",
				Message:    fmt.Sprintf("%s %s has invalid stagedProposalId", receipt, formatRecordKey(parts)),
			})
		} else if reason, bad := DetectStoredCredentialMaterial(pid); bad {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "stagedProposalId",
				Message:    fmt.Sprintf("%s %s field stagedProposalId %s", receipt, formatRecordKey(parts), reason),
			})
		}
	}

	// 13. conflictCount (required exact non-negative integer).
	if rawCC, ok := rawFields["conflictCount"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "conflictCount",
			Message:    fmt.Sprintf("%s %s missing required field conflictCount", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["conflictCount"] {
		if _, err := parseExactNonNegativeInt64(rawCC); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "conflictCount",
				Message:    fmt.Sprintf("%s %s conflictCount must be a nonnegative integer", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 14. warnings (optional JSON array of <= 128 bounded single-line strings, credential-screened).
	if rawWarn, ok := rawFields["warnings"]; ok && !nullField["warnings"] {
		var items []json.RawMessage
		if err := json.Unmarshal(rawWarn, &items); err != nil || items == nil || len(items) > c11IntakeMaxWarnings {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "warnings",
				Message:    fmt.Sprintf("%s %s warnings must be a JSON array of at most %d strings", receipt, formatRecordKey(parts), c11IntakeMaxWarnings),
			})
		} else {
			for idx, elem := range items {
				var w string
				if err := json.Unmarshal(elem, &w); err != nil || !isValidA1BoundedSingleLine(w, c11IntakeMaxWarningBytes, false) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fmt.Sprintf("warnings[%d]", idx),
						Message:    fmt.Sprintf("%s %s warnings[%d] must be a nonempty single-line string of at most %d bytes", receipt, formatRecordKey(parts), idx, c11IntakeMaxWarningBytes),
					})
					continue
				}
				if reason, bad := DetectStoredCredentialMaterial(w); bad {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fmt.Sprintf("warnings[%d]", idx),
						Message:    fmt.Sprintf("%s %s field warnings[%d] %s", receipt, formatRecordKey(parts), idx, reason),
					})
				}
			}
		}
	}

	// 15. observedAt (required UTC RFC3339).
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

	// 16. notes (optional multiline <= 500 bytes, credential-screened).
	if rawNotes, ok := rawFields["notes"]; ok && !nullField["notes"] {
		var notes string
		if err := json.Unmarshal(rawNotes, &notes); err != nil || !isValidA1MultilineNote(notes, c11MaxNoteBytes) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "notes",
				Message:    fmt.Sprintf("%s %s notes must be a valid UTF-8 string of at most %d bytes without disallowed control characters", receipt, formatRecordKey(parts), c11MaxNoteBytes),
			})
		} else if reason, bad := DetectStoredCredentialMaterial(notes); bad {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "notes",
				Message:    fmt.Sprintf("%s %s field notes %s", receipt, formatRecordKey(parts), reason),
			})
		}
	}

	return issues
}
