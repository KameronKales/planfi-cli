package planning

import (
	"encoding/base64"
	"errors"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func TestValidateNoCredentialMaterialBenign(t *testing.T) {
	t.Parallel()

	benign := []string{
		"",
		"simplefin-bridge",
		"vanguard-csv",
		"Basic checking account at First National Bank",
		"Basic Checking monthly OFX import",
		"Bearer bond certificate stored in bank vault #412",
		"Bearer instrument held in custody",
		"https://example.com/statements/2026-06",
		"https://example.com/users/advisor@example.com/export",
		"Contact advisor@example.com for annual statement copy",
		"Never store your password, api key, access token, or bridge url inside PlanFi",
		"cursor-2026-06-30-page-0002",
		"TIMEOUT_UPSTREAM",
		"sync-window-2026-04-01..2026-06-30",
		"Watch-only xpub6CUGRUonZSQ4TWtTMmzXdrXDtypWKiKrhko4egpiMZbpiaQL2jkwSB1icqYh2cfDfVxdx4df189oLKnC5fSwqPfgyP3hooxujYzAu3fDVmz",
	}

	for _, input := range benign {
		if err := ValidateNoCredentialMaterial("notes", input); err != nil {
			t.Fatalf("ValidateNoCredentialMaterial(%q) unexpectedly failed: %v", input, err)
		}
		if err := ValidateNoCredentialMaterial("", input); err != nil {
			t.Fatalf("ValidateNoCredentialMaterial(\"\", %q) unexpectedly failed: %v", input, err)
		}
	}
}

func TestValidateNoCredentialMaterialRejectsSecretsWithoutEcho(t *testing.T) {
	t.Parallel()

	// Synthetic non-real tokens assembled dynamically for offline unit tests.
	base58Tail50 := "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqr"
	base58Tail51 := "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrs"
	hex64 := "4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318"
	bip12 := "abandon ability able about above absent absorb abstract absurd abuse access accident"
	basicUnpadded := base64.RawStdEncoding.EncodeToString([]byte("demoUser:syntheticPass99"))
	basicPadded := base64.StdEncoding.EncodeToString([]byte("admin:secretPass1"))
	syntheticJWT := "eyJhbGciOiJIUzI1NiJ9" + "." + "eyJzdWIiOiJzeW50aGV0aWMtMTIzIn0" + "." + "syntheticSigTokenXYZ987"
	simpleFINPass := "SyntheticBridgePass9876"

	cases := []struct {
		name        string
		input       string
		secretToken string
	}{
		// Credential-bearing URLs
		{
			name:        "SimpleFIN access URL",
			input:       "https://AABBCCDD:" + simpleFINPass + "@beta-bridge.simplefin.org/simplefin",
			secretToken: simpleFINPass,
		},
		{
			name:        "HTTP basic auth URL",
			input:       "sync from http://acctuser:" + "MySecretPass42" + "@localhost:8080/feed",
			secretToken: "MySecretPass42",
		},
		{
			name:        "empty-user password URL",
			input:       "https://:" + "OnlySecretTok77" + "@bridge.example.org/v1",
			secretToken: "OnlySecretTok77",
		},
		{
			name:        "sftp credential URL",
			input:       "sftp://vault:" + "SftpSecret88" + "@files.example.org/statements",
			secretToken: "SftpSecret88",
		},

		// Sensitive query parameters
		{
			name:        "query access_token",
			input:       "https://api.example.org/v1/sync?access_token=" + "tok_secret_9911",
			secretToken: "tok_secret_9911",
		},
		{
			name:        "query api_key",
			input:       "https://api.example.org/v1/quotes?symbol=VTI&api_key=" + "key_secret_8822",
			secretToken: "key_secret_8822",
		},
		{
			name:        "query client_secret",
			input:       "https://api.example.org/oauth?client_id=abc&client_secret=" + "cs_secret_7733",
			secretToken: "cs_secret_7733",
		},
		{
			name:        "query password",
			input:       "https://api.example.org/login?user=alex&password=" + "pw_secret_6644",
			secretToken: "pw_secret_6644",
		},
		{
			name:        "query refresh_token",
			input:       "https://api.example.org/oauth?refresh_token=" + "rt_secret_5555",
			secretToken: "rt_secret_5555",
		},
		{
			name:        "query secret",
			input:       "https://api.example.org/hook?secret=" + "wh_secret_4466",
			secretToken: "wh_secret_4466",
		},
		{
			name:        "query token",
			input:       "https://api.example.org/feed?account=1&token=" + "qt_secret_3377",
			secretToken: "qt_secret_3377",
		},

		// Auth headers / Bearer / Basic / JWT / Plaid / Live API keys
		{
			name:        "Authorization Bearer header",
			input:       "Authorization: Bearer " + "hdr_secret_tok_123456",
			secretToken: "hdr_secret_tok_123456",
		},
		{
			name:        "Authorization Basic header",
			input:       "Authorization: Basic " + basicPadded,
			secretToken: basicPadded,
		},
		{
			name:        "standalone Bearer token with digits",
			input:       "use Bearer " + "opaqueToken987654",
			secretToken: "opaqueToken987654",
		},
		{
			name:        "standalone Bearer token with underscore",
			input:       "Bearer " + "tok_synthetic_secret",
			secretToken: "tok_synthetic_secret",
		},
		{
			name:        "standalone Basic unpadded base64 user:pass",
			input:       "Basic " + basicUnpadded,
			secretToken: basicUnpadded,
		},
		{
			name:        "standalone Basic padded base64",
			input:       "Basic " + basicPadded,
			secretToken: basicPadded,
		},
		{
			name:        "JWT token",
			input:       "session " + syntheticJWT + " expired",
			secretToken: "syntheticSigTokenXYZ987",
		},
		{
			name:        "Plaid access-production token",
			input:       "item " + "access-production-" + "11223344-5566-7788-99aa-bbccddeeff00",
			secretToken: "bbccddeeff00",
		},
		{
			name:        "Plaid access-sandbox token",
			input:       "access-sandbox-" + "aabbccdd-1122-3344-5566-77889900aabb",
			secretToken: "77889900aabb",
		},
		{
			name:        "Stripe sk_live key",
			input:       "key " + "sk_live_" + "syntheticSecret998877",
			secretToken: "syntheticSecret998877",
		},
		{
			name:        "Stripe pk_live key",
			input:       "key " + "pk_live_" + "syntheticPubLive445566",
			secretToken: "syntheticPubLive445566",
		},

		// Explicit credential labels
		{
			name:        "explicit password colon label",
			input:       "password: " + "Hunter2Synthetic",
			secretToken: "Hunter2Synthetic",
		},
		{
			name:        "explicit api_key colon label",
			input:       "api_key: " + "ApiKeyVal9988",
			secretToken: "ApiKeyVal9988",
		},
		{
			name:        "explicit access_token equals label",
			input:       "access_token=" + "AccessTokVal7766",
			secretToken: "AccessTokVal7766",
		},
		{
			name:        "explicit client_secret colon label",
			input:       "client_secret: " + "ClientSecVal5544",
			secretToken: "ClientSecVal5544",
		},
		{
			name:        "explicit refresh_token colon label",
			input:       "refresh_token: " + "RefreshTokVal3322",
			secretToken: "RefreshTokVal3322",
		},
		{
			name:        "explicit bridge_url colon label",
			input:       "bridge_url: " + "https://bridge.example.org/secretpath99",
			secretToken: "secretpath99",
		},

		// Composed ValidateNoSecretMaterial checks (PEM, BIP-32, WIF, hex256, BIP-39, explicit secret labels)
		{
			name:        "composed PEM private key",
			input:       "-----BEGIN " + "PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0\n-----END " + "PRIVATE KEY-----",
			secretToken: "MIIEvQIBADANBgkqhkiG9w0",
		},
		{
			name:        "composed BIP-32 xprv key",
			input:       "xprv" + base58Tail50,
			secretToken: "xprv" + base58Tail50,
		},
		{
			name:        "composed WIF key",
			input:       "K" + base58Tail51,
			secretToken: "K" + base58Tail51,
		},
		{
			name:        "composed 256-bit hex key",
			input:       "0x" + hex64,
			secretToken: hex64,
		},
		{
			name:        "composed BIP-39 seed phrase",
			input:       bip12,
			secretToken: "abandon",
		},
		{
			name:        "composed explicit seed phrase label",
			input:       "seed phrase: alpha beta gamma delta",
			secretToken: "alpha",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateNoCredentialMaterial("notes", tc.input)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for %q, got %v", tc.name, err)
			}
			ptr, ok := InputPointer(err)
			if !ok || ptr != "/notes" {
				t.Fatalf("expected RFC 6901 pointer /notes, got (%q, %v) from %v", ptr, ok, err)
			}
			if strings.Contains(err.Error(), tc.secretToken) {
				t.Fatalf("error echoed secret token %q: %v", tc.secretToken, err)
			}

			// Empty field still returns ErrInvalidInput with zero echo and no pointer.
			errNoField := ValidateNoCredentialMaterial("", tc.input)
			if !errors.Is(errNoField, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput with empty field, got %v", errNoField)
			}
			if gotPtr, hasPtr := InputPointer(errNoField); hasPtr {
				t.Fatalf("expected no pointer with empty field, got %q", gotPtr)
			}
			if strings.Contains(errNoField.Error(), tc.secretToken) {
				t.Fatalf("no-field error echoed secret token %q: %v", tc.secretToken, errNoField)
			}
		})
	}
}

func TestA1ContractFilesHaveZeroNetHTTPImports(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()
	for _, filename := range []string{
		"credential_hygiene.go",
		"source_target_ref.go",
		"data_source_types.go",
		"sync_coverage_types.go",
		"source_record_types.go",
		"ingest_batch_types.go",
	} {
		file, err := parser.ParseFile(fset, filename, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s imports: %v", filename, err)
		}
		for _, imp := range file.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == "net/http" || strings.HasPrefix(path, "net/") || path == "net" {
				t.Fatalf("%s must not import network package %q", filename, path)
			}
		}
	}
}
