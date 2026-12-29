package planning

import (
	"encoding/base64"
	"regexp"
	"strings"
)

var (
	// Matches credential-bearing URLs of the form scheme://user:pass@host (or
	// scheme://:pass@host), including SimpleFIN access URLs and database DSNs.
	credentialURLUserInfoRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9+.-])[a-z][a-z0-9+.-]*://[^\s/@?#]*:[^\s/@?#]+@[^\s/?#]+`)

	// Matches sensitive credential query parameters in URLs or query strings.
	credentialQueryParamRe = regexp.MustCompile(`(?i)[?&;](?:access[_-]?token|api[_-]?key|client[_-]?secret|password|refresh[_-]?token|secret|token)\s*=`)

	// Matches explicit HTTP Authorization headers carrying credentials.
	credentialAuthHeaderRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])authorization\s*[:=]\s*(?:bearer|basic|token|digest)\s+\S+`)

	// Matches standalone "Bearer <token>" or "Basic <base64>" sequences for
	// further disambiguation against benign English phrases ("Basic checking",
	// "Bearer bond").
	credentialBearerSeqRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])bearer[ \t]+([A-Za-z0-9._~+/=-]+)`)
	credentialBasicSeqRe  = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])basic[ \t]+([A-Za-z0-9+/=_-]+)`)

	// Matches three-part JWTs (eyJ...\.eyJ...\.<sig>).
	credentialJWTRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])eyJ[A-Za-z0-9_-]{3,}\.eyJ[A-Za-z0-9_-]{3,}\.[A-Za-z0-9_-]*`)

	// Matches Plaid access tokens (access-production-*, access-sandbox-*,
	// access-development-*) and live Stripe-style API keys (sk_live_*, pk_live_*).
	credentialPlaidTokenRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_-])access-(?:production|sandbox|development)-[A-Za-z0-9_-]{4,}`)
	credentialLiveAPIKeyRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_])(?:sk_live_|pk_live_|rk_live_)[A-Za-z0-9_-]{4,}`)

	// Matches explicit credential assignment labels (password:, api_key:,
	// access_token:, client_secret:, refresh_token:, bridge_url:, and '=' forms).
	credentialExplicitLabelRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:password|passwd|api[\s_-]*key|access[\s_-]*token|client[\s_-]*secret|refresh[\s_-]*token|bridge[\s_-]*url)\s*[:=]`)
)

// ValidateNoCredentialMaterial runs 100% offline with zero network or
// filesystem access and fails closed with a sanitized ErrInvalidInput error
// (never echoing the rejected credential or secret value) if text contains:
//   - any key/mnemonic/seed material rejected by ValidateNoSecretMaterial
//     (PEM/armored private keys, BIP-32/SLIP-132 HD keys, WIF keys, Nostr/age
//     keys, 256-bit hex keys, BIP-39 seed phrases, explicit seed/mnemonic/
//     private-key labels);
//   - credential-bearing URLs (scheme://user:pass@host, including SimpleFIN
//     access URLs);
//   - sensitive URL query parameters (access_token=, api_key=, client_secret=,
//     password=, refresh_token=, secret=, token=);
//   - Authorization headers, Bearer/Basic auth tokens, JWTs, Plaid access
//     tokens (access-production-/access-sandbox-/access-development-), or live
//     API keys (sk_live_/pk_live_);
//   - explicit credential assignment labels (password:, api_key:,
//     access_token:, client_secret:, refresh_token:, bridge_url:).
//
// When field is non-empty, the returned error carries an RFC 6901 JSON Pointer
// rooted at /<field>.
func ValidateNoCredentialMaterial(field, text string) error {
	if text == "" {
		return nil
	}
	if err := ValidateNoSecretMaterial(field, text); err != nil {
		return err
	}
	if credentialURLUserInfoRe.MatchString(text) {
		return secretMaterialError(field, "must not contain credential-bearing URLs")
	}
	if credentialQueryParamRe.MatchString(text) {
		return secretMaterialError(field, "must not contain sensitive credential query parameters")
	}
	if credentialAuthHeaderRe.MatchString(text) || containsBearerCredential(text) || containsBasicCredential(text) {
		return secretMaterialError(field, "must not contain authorization headers or bearer/basic credentials")
	}
	if credentialJWTRe.MatchString(text) {
		return secretMaterialError(field, "must not contain JWT credentials")
	}
	if credentialPlaidTokenRe.MatchString(text) || credentialLiveAPIKeyRe.MatchString(text) {
		return secretMaterialError(field, "must not contain provider API tokens or live keys")
	}
	if credentialExplicitLabelRe.MatchString(text) {
		return secretMaterialError(field, "must not contain credential assignment labels")
	}
	return nil
}

func containsBearerCredential(text string) bool {
	return containsAuthSchemeToken(text, credentialBearerSeqRe, looksLikeBearerToken)
}

func containsAuthSchemeToken(text string, re *regexp.Regexp, match func(string) bool) bool {
	for offset := 0; offset < len(text); {
		idx := re.FindStringSubmatchIndex(text[offset:])
		if idx == nil || len(idx) < 4 || idx[2] < 0 || idx[3] < 0 {
			return false
		}
		tok := strings.TrimRight(text[offset+idx[2]:offset+idx[3]], ".,;:")
		if match(tok) {
			return true
		}
		// Advance only to the delimiter immediately preceding the captured token
		// so overlapping sequences like "Bearer Bearer <token>" or
		// "Basic Basic <base64>" cannot bypass detection.
		step := idx[2] - 1
		if step < 1 {
			step = 1
		}
		offset += step
	}
	return false
}

// looksLikeBearerToken distinguishes opaque bearer tokens from ordinary English
// phrases such as "Bearer bond" or "bearer certificate".
func looksLikeBearerToken(tok string) bool {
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
	// Reject mixed-case non-title-case tokens (e.g., "aBcDeFgHiJ") or long
	// unbroken opaque strings (>= 20 chars).
	if len(tok) >= 20 {
		return true
	}
	if hasUpper && hasLower && !isTitleWord(tok) {
		return true
	}
	return false
}

func containsBasicCredential(text string) bool {
	return containsAuthSchemeToken(text, credentialBasicSeqRe, looksLikeBasicToken)
}

// looksLikeBasicToken distinguishes HTTP Basic base64 credentials (e.g.
// "Basic dXNlcjpwYXNz") from ordinary English phrases like "Basic checking" or
// "Basic Checking".
func looksLikeBasicToken(tok string) bool {
	if len(tok) < 8 {
		return false
	}
	// If it decodes as base64 (standard, raw, or URL-safe) to printable
	// "user:pass" containing ':', treat it as a Basic credential.
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		decoded, err := enc.DecodeString(tok)
		if err == nil && len(decoded) >= 3 && isPrintableBasicPair(decoded) {
			return true
		}
	}
	// Also reject tokens ending with base64 padding '=' (len >= 8) or containing
	// base64-specific punctuation '+'/'/' alongside mixed case or digits.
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

func isPrintableBasicPair(b []byte) bool {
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

func isTitleWord(s string) bool {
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
