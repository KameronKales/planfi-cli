package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/docs"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/KameronKales/planfi-cli/planning/continuity"
	"github.com/google/jsonschema-go/jsonschema"
)

func extractSingleJSONCodeBlock(t *testing.T, markdown string) []byte {
	t.Helper()
	var blocks []string
	lines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")
	inJSON := false
	var current []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inJSON {
			if trimmed == "```json" {
				inJSON = true
				current = current[:0]
			}
			continue
		}
		if trimmed == "```" {
			blocks = append(blocks, strings.Join(current, "\n"))
			inJSON = false
			continue
		}
		current = append(current, line)
	}
	if inJSON {
		t.Fatal("unterminated ```json code block in bundle-receipt-schema guide")
	}
	if len(blocks) != 1 {
		t.Fatalf("expected exactly 1 ```json code block in bundle-receipt-schema guide, got %d", len(blocks))
	}
	return []byte(blocks[0])
}

func loadInstalledBundleReceiptSchema(t *testing.T) (*jsonschema.Resolved, *jsonschema.Resolved, *jsonschema.Resolved) {
	t.Helper()

	var humanOut bytes.Buffer
	if err := Run(context.Background(), []string{"guide", "bundle-receipt-schema"}, nil, &humanOut); err != nil {
		t.Fatalf("planfi guide bundle-receipt-schema: %v", err)
	}

	var jsonOut bytes.Buffer
	if err := Run(context.Background(), []string{"--json", "guide", "bundle-receipt-schema"}, nil, &jsonOut); err != nil {
		t.Fatalf("planfi --json guide bundle-receipt-schema: %v", err)
	}

	var guideEnv struct {
		APIVersion int                `json:"apiVersion"`
		OK         bool               `json:"ok"`
		Result     docs.GuideDocument `json:"result"`
	}
	if err := json.Unmarshal(jsonOut.Bytes(), &guideEnv); err != nil {
		t.Fatalf("decode guide envelope: %v\nraw=%s", err, jsonOut.String())
	}
	if guideEnv.APIVersion != 1 || !guideEnv.OK {
		t.Fatalf("unexpected guide envelope: %+v", guideEnv)
	}
	if guideEnv.Result.Kind != "guide" || guideEnv.Result.Topic != "bundle-receipt-schema" {
		t.Fatalf("unexpected guide metadata: %+v", guideEnv.Result)
	}
	if guideEnv.Result.Markdown != humanOut.String() {
		t.Fatal("planfi --json guide bundle-receipt-schema markdown differed from human guide output")
	}

	rawSchema := extractSingleJSONCodeBlock(t, guideEnv.Result.Markdown)

	var meta struct {
		Schema string `json:"$schema"`
		ID     string `json:"$id"`
	}
	if err := json.Unmarshal(rawSchema, &meta); err != nil {
		t.Fatalf("unmarshal schema meta: %v", err)
	}
	if meta.Schema != "https://json-schema.org/draft/2020-12/schema" {
		t.Fatalf("$schema = %q, want Draft 2020-12", meta.Schema)
	}
	if meta.ID != "urn:planfi:schema:BundleReceipt:v1" {
		t.Fatalf("$id = %q, want urn:planfi:schema:BundleReceipt:v1", meta.ID)
	}

	var rootSchema jsonschema.Schema
	if err := json.Unmarshal(rawSchema, &rootSchema); err != nil {
		t.Fatalf("unmarshal jsonschema.Schema: %v", err)
	}
	resolvedRoot, err := rootSchema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve BundleReceipt/v1 root schema: %v", err)
	}

	resolveDef := func(defName string) *jsonschema.Resolved {
		t.Helper()
		var wrapper jsonschema.Schema
		wrapperJSON := `{"$schema":"https://json-schema.org/draft/2020-12/schema","$ref":"urn:planfi:schema:BundleReceipt:v1#/$defs/` + defName + `"}`
		if err := json.Unmarshal([]byte(wrapperJSON), &wrapper); err != nil {
			t.Fatalf("unmarshal %s ref schema: %v", defName, err)
		}
		resolved, err := wrapper.Resolve(&jsonschema.ResolveOptions{
			Loader: func(u *url.URL) (*jsonschema.Schema, error) {
				if u.String() == "urn:planfi:schema:BundleReceipt:v1" {
					var copySchema jsonschema.Schema
					if err := json.Unmarshal(rawSchema, &copySchema); err != nil {
						return nil, err
					}
					return &copySchema, nil
				}
				return nil, errors.New("unexpected schema URI")
			},
		})
		if err != nil {
			t.Fatalf("resolve %s schema: %v", defName, err)
		}
		return resolved
	}

	return resolvedRoot, resolveDef("BundleReceipt"), resolveDef("BundleError")
}

func runCLIWithContext(ctx context.Context, stdin string, args ...string) (string, error) {
	var out bytes.Buffer
	err := Run(ctx, args, strings.NewReader(stdin), &out)
	return out.String(), err
}

func validateJSONAgainstSchema(t *testing.T, label string, schema *jsonschema.Resolved, raw []byte) map[string]any {
	t.Helper()
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("%s: invalid JSON: %v\nraw=%s", label, err, string(raw))
	}
	if err := schema.Validate(doc); err != nil {
		t.Fatalf("%s: Draft 2020-12 schema validation failed: %v\nraw=%s", label, err, string(raw))
	}
	m, ok := doc.(map[string]any)
	if !ok {
		t.Fatalf("%s: expected JSON object, got %T", label, doc)
	}
	return m
}

func assertNoSentinels(t *testing.T, label string, sentinels []string, out string, err error) {
	t.Helper()
	errText := ""
	if err != nil {
		errText = err.Error()
	}
	for _, s := range sentinels {
		if s == "" {
			continue
		}
		if strings.Contains(out, s) {
			t.Fatalf("%s: stdout/JSON leaked sentinel %q\noutput=%s", label, s, out)
		}
		if strings.Contains(errText, s) {
			t.Fatalf("%s: error/stderr leaked sentinel %q\nerr=%s", label, s, errText)
		}
	}
}

func writeSyntheticPDF(t *testing.T, path string, size int) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	body := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n")
	if size > len(body) {
		padded := make([]byte, size)
		copy(padded, body)
		body = padded
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func buildTestFileURI(absPath string) string {
	slashed := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := &url.URL{Scheme: "file", Path: slashed}
	return u.String()
}

func buildCustomEncryptedBundle(t *testing.T, destPath string, pass []byte, snapBytes []byte) {
	t.Helper()
	ctx := context.Background()
	contHTML := []byte("<!doctype html><html><body>continuity</body></html>")
	spouseHTML := []byte("<!doctype html><html><body>spouse</body></html>")
	sumHex := func(b []byte) string {
		s := sha256.Sum256(b)
		return hex.EncodeToString(s[:])
	}
	artifacts := []storage.BundleArtifact{
		{
			Kind:       storage.BundleArtifactKindPacket,
			Path:       storage.BundleContinuityPacketPath,
			ByteLength: int64(len(contHTML)),
			SHA256:     sumHex(contHTML),
			PacketKind: string(planning.PacketKindContinuity),
			ViewScope:  string(planning.ViewScopeExecutor),
		},
		{
			Kind:       storage.BundleArtifactKindSnapshot,
			Path:       storage.BundleSnapshotPath,
			ByteLength: int64(len(snapBytes)),
			SHA256:     sumHex(snapBytes),
		},
		{
			Kind:       storage.BundleArtifactKindPacket,
			Path:       storage.BundleSpousePacketPath,
			ByteLength: int64(len(spouseHTML)),
			SHA256:     sumHex(spouseHTML),
			PacketKind: string(planning.PacketKindSpouse),
			ViewScope:  string(planning.ViewScopeSpouse),
		},
	}
	opts := storage.BundleManifestOptions{
		ValidPacketKind:       func(s string) bool { return planning.PacketKind(s).IsValid() },
		ValidViewScope:        func(s string) bool { return planning.ViewScope(s).IsValid() },
		RequireFamilyBaseline: true,
	}
	manifest := storage.BundleManifest{
		Format:         continuity.FormatV1,
		AsOf:           "2026-06-15",
		EngineVersion:  "test",
		SQLiteIncluded: false,
		Artifacts:      artifacts,
		Documents:      []storage.BundleDocument{},
	}
	manifestRaw, err := storage.EncodeBundleManifest(manifest, opts)
	if err != nil {
		t.Fatalf("EncodeBundleManifest: %v", err)
	}
	entries := []storage.BundleArchiveEntry{
		{Path: storage.BundleContinuityPacketPath, Size: int64(len(contHTML)), Body: bytes.NewReader(contHTML)},
		{Path: storage.BundleSnapshotPath, Size: int64(len(snapBytes)), Body: bytes.NewReader(snapBytes)},
		{Path: storage.BundleSpousePacketPath, Size: int64(len(spouseHTML)), Body: bytes.NewReader(spouseHTML)},
	}
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("create custom bundle: %v", err)
	}
	defer f.Close()
	if err := storage.EncryptBundleStream(ctx, f, pass, manifestRaw, opts, entries); err != nil {
		t.Fatalf("EncryptBundleStream: %v", err)
	}
}

func TestContinuityBundleReceiptSchema(t *testing.T) {
	t.Setenv("PLANFI_DB", "")
	t.Setenv("PLANFI_BACKUP_PASSPHRASE", "")

	rootSchema, receiptSchema, errorSchema := loadInstalledBundleReceiptSchema(t)

	const (
		secretSentinel  = "PASSPHRASE_SENTINEL_9f8e7d6c"
		wrongSecret     = "WRONG_SECRET_SENTINEL_0a1b2c"
		pathSentinel    = "PATH_SENTINEL_5b4a3c2d"
		uriSentinel     = "URI_SENTINEL_1a2b3c4d"
		dsnSentinel     = "DSN_SENTINEL_7e6d5c4b"
		recIDSentinel   = "RECID_SENTINEL_3f2e1d0c"
		balanceSentinel = "123456.78"
	)
	allSentinels := []string{
		secretSentinel,
		wrongSecret,
		pathSentinel,
		uriSentinel,
		dsnSentinel,
		recIDSentinel,
		balanceSentinel,
		"12345678",
	}

	workRoot := filepath.Join(t.TempDir(), pathSentinel)
	docRoot := filepath.Join(workRoot, "vault")
	pdfPath := filepath.Join(docRoot, uriSentinel+".pdf")
	pdfSHA := writeSyntheticPDF(t, pdfPath, 256)
	overPDFPath := filepath.Join(docRoot, "oversized-"+uriSentinel+".pdf")
	overPDFSHA := writeSyntheticPDF(t, overPDFPath, int(storage.MaxBundlePDFBytes)+1)

	h, memTarget := newPacketTestHousehold(t)
	ctx := context.Background()
	if _, err := h.SetOpeningCash(ctx, "2026-06-15", planning.USDFromCents(123456_78), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.HouseholdEntity{
			ID:          "alex-bundle",
			Kind:        planning.HouseholdEntityPerson,
			DisplayName: "Alex Rivera",
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.DocumentRef{
			ID:            recIDSentinel,
			Title:         "Synthetic Will",
			Kind:          planning.DocumentKindWill,
			URI:           buildTestFileURI(pdfPath),
			SHA256:        pdfSHA,
			EffectiveDate: "2026-01-01",
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(valid): %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.DocumentRef{
			ID:            "over-" + recIDSentinel,
			Title:         "Oversized Synthetic PDF",
			Kind:          planning.DocumentKindDeed,
			URI:           buildTestFileURI(overPDFPath),
			SHA256:        overPDFSHA,
			EffectiveDate: "2026-01-01",
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(oversized): %v", err)
	}

	// 1. Live CLI --json success round-trip (export -> verify -> extract), plus
	//    verifying PLANFI_DB is never opened during verify-bundle, and existing
	//    planfi packet continuity (non-bundle) still works unchanged.
	bundlePath := filepath.Join(workRoot, "family-json.bundle")
	out, err := runCLIWithContext(ctx, secretSentinel+"\n",
		"--db", memTarget, "--json",
		"packet", "continuity",
		"--as-of", "2026-06-15",
		"--passphrase-stdin",
		"--bundle", bundlePath,
	)
	if err != nil {
		t.Fatalf("export --json failed: %v\nout=%s", err, out)
	}
	assertNoSentinels(t, "export --json", allSentinels, out, nil)
	env := validateJSONAgainstSchema(t, "export --json", rootSchema, []byte(out))
	if env["ok"] != true {
		t.Fatalf("export --json ok = %v, want true", env["ok"])
	}

	// Poison PLANFI_DB so any accidental DB open during verify-bundle fails.
	t.Setenv("PLANFI_DB", filepath.Join(workRoot, "nonexistent-"+pathSentinel+".sqlite"))

	out, err = runCLIWithContext(ctx, secretSentinel+"\n",
		"--json", "packet", "verify-bundle", "--passphrase-stdin", bundlePath,
	)
	if err != nil {
		t.Fatalf("verify-bundle --json failed: %v\nout=%s", err, out)
	}
	assertNoSentinels(t, "verify-bundle --json", allSentinels, out, nil)
	validateJSONAgainstSchema(t, "verify-bundle --json", rootSchema, []byte(out))

	extractDir := filepath.Join(workRoot, "extracted-json")
	out, err = runCLIWithContext(ctx, secretSentinel+"\n",
		"--json", "packet", "verify-bundle", "--passphrase-stdin", "--extract", extractDir, bundlePath,
	)
	if err != nil {
		t.Fatalf("verify-bundle --extract --json failed: %v\nout=%s", err, out)
	}
	assertNoSentinels(t, "verify-bundle --extract --json", allSentinels, out, nil)
	validateJSONAgainstSchema(t, "verify-bundle --extract --json", rootSchema, []byte(out))
	for _, member := range []string{"bundle-manifest.json", "continuity.html", "spouse.html", "household-snapshot.json"} {
		if _, statErr := os.Stat(filepath.Join(extractDir, member)); statErr != nil {
			t.Fatalf("missing extracted member %s: %v", member, statErr)
		}
	}

	// Human mode export + embed-document + verify + extract (also checking zero sentinels).
	humanBundle := filepath.Join(workRoot, "family-human.bundle")
	passFile := filepath.Join(workRoot, "pass-"+pathSentinel+".txt")
	if err := os.WriteFile(passFile, []byte(secretSentinel+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = runCLIWithContext(ctx, "",
		"--db", memTarget,
		"packet", "continuity",
		"--as-of", "2026-06-15",
		"--embed-document", recIDSentinel,
		"--document-root", docRoot,
		"--passphrase-file", passFile,
		"--bundle", humanBundle,
	)
	if err != nil {
		t.Fatalf("human export with --embed-document failed: %v\nout=%s", err, out)
	}
	assertNoSentinels(t, "human export", allSentinels, out, nil)
	if !strings.Contains(out, "Exported FamilyContinuityBundle/v1") {
		t.Fatalf("unexpected human export output: %q", out)
	}

	t.Setenv("PLANFI_TEST_BUNDLE_ENV", secretSentinel)
	out, err = runCLIWithContext(ctx, "",
		"packet", "verify-bundle", "--passphrase-env", "PLANFI_TEST_BUNDLE_ENV", humanBundle,
	)
	if err != nil {
		t.Fatalf("human verify-bundle --passphrase-env failed: %v\nout=%s", err, out)
	}
	assertNoSentinels(t, "human verify-bundle", allSentinels, out, nil)
	if !strings.Contains(out, "Verified FamilyContinuityBundle/v1") {
		t.Fatalf("unexpected human verify output: %q", out)
	}

	humanExtract := filepath.Join(workRoot, "extracted-human")
	t.Setenv("PLANFI_BACKUP_PASSPHRASE", secretSentinel)
	out, err = runCLIWithContext(ctx, "",
		"packet", "verify-bundle", "--extract", humanExtract, humanBundle,
	)
	if err != nil {
		t.Fatalf("human extract with PLANFI_BACKUP_PASSPHRASE failed: %v\nout=%s", err, out)
	}
	assertNoSentinels(t, "human extract", allSentinels, out, nil)
	if !strings.Contains(out, "Extracted FamilyContinuityBundle/v1") {
		t.Fatalf("unexpected human extract output: %q", out)
	}
	if _, statErr := os.Stat(filepath.Join(humanExtract, "documents", pdfSHA+".pdf")); statErr != nil {
		t.Fatalf("expected embedded PDF in extracted directory: %v", statErr)
	}
	t.Setenv("PLANFI_BACKUP_PASSPHRASE", "")

	// Help commands succeed cleanly with flag.ErrHelp and clearly state the ADR-0006
	// custody boundary (full-household recovery vs ViewScope on rendered packets).
	if out, err := runCLIWithContext(ctx, "", "help", "packet"); err != nil {
		t.Fatalf("help packet: err=%v out=%q", err, out)
	} else {
		for _, want := range []string{
			"anyone with the bundle and passphrase can recover the entire household",
			"ViewScope applies only to the rendered packets",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("help packet missing custody distinction %q:\n%s", want, out)
			}
		}
	}
	if out, err := runCLIWithContext(ctx, "", "packet", "verify-bundle", "--help"); !errors.Is(err, flag.ErrHelp) || !strings.Contains(out, "verify-bundle") || !strings.Contains(out, "full household snapshot") {
		t.Fatalf("packet verify-bundle --help: err=%v out=%q", err, out)
	}
	if out, err := runCLIWithContext(ctx, "", "help", "packet", "verify-bundle"); err != nil || !strings.Contains(out, "verify-bundle") || !strings.Contains(out, "full household snapshot") {
		t.Fatalf("help packet verify-bundle: err=%v out=%q", err, out)
	}

	// Existing planfi packet continuity (non-bundle) still works unchanged.
	plainOut, err := runCLIWithContext(ctx, "", "--db", memTarget, "--json", "packet", "continuity", "--as-of", "2026-06-15", "--format", "json")
	if err != nil {
		t.Fatalf("non-bundle packet continuity failed: %v\nout=%s", err, plainOut)
	}
	if !strings.Contains(plainOut, `"kind":"continuity"`) {
		t.Fatalf("unexpected non-bundle packet output: %s", plainOut)
	}

	// 2. Passphrase length boundary tests: 0 (fail), 4096 (succeed), 4097 (fail).
	maxPass := strings.Repeat("A", storage.MaxPassphraseBytes)
	overPass := maxPass + "B"

	maxBundle := filepath.Join(workRoot, "max-pass.bundle")
	out, err = runCLIWithContext(ctx, maxPass+"\r\n",
		"--db", memTarget, "--json",
		"packet", "continuity", "--as-of", "2026-06-15", "--passphrase-stdin", "--bundle", maxBundle,
	)
	if err != nil {
		t.Fatalf("4096-byte passphrase export failed: %v\nout=%s", err, out)
	}
	validateJSONAgainstSchema(t, "4096-byte export", rootSchema, []byte(out))
	if strings.Contains(out, maxPass) {
		t.Fatal("4096-byte passphrase echoed in export output")
	}

	out, err = runCLIWithContext(ctx, maxPass+"\n",
		"--json", "packet", "verify-bundle", "--passphrase-stdin", maxBundle,
	)
	if err != nil {
		t.Fatalf("4096-byte passphrase verify failed: %v\nout=%s", err, out)
	}
	validateJSONAgainstSchema(t, "4096-byte verify", rootSchema, []byte(out))

	// 3. Validate Go continuity.Receipt and continuity.Error directly and in envelopes.
	goBundle := filepath.Join(workRoot, "go-api.bundle")
	goReceipt, err := continuity.Export(ctx, continuity.ExportRequest{
		Source:      memTarget,
		Destination: goBundle,
		AsOf:        "2026-06-15",
	}, []byte(secretSentinel))
	if err != nil {
		t.Fatalf("Go continuity.Export: %v", err)
	}
	rawGoReceipt, err := json.Marshal(goReceipt)
	if err != nil {
		t.Fatal(err)
	}
	validateJSONAgainstSchema(t, "Go Receipt", receiptSchema, rawGoReceipt)
	for _, sqliteStatus := range []continuity.SQLiteCheckStatus{
		continuity.SQLiteCheckVerified,
		continuity.SQLiteCheckUnsupported,
		continuity.SQLiteCheckOmitted,
	} {
		r := goReceipt
		r.SQLiteCheck = sqliteStatus
		rawEnv, err := json.Marshal(map[string]any{"apiVersion": 1, "ok": true, "result": r})
		if err != nil {
			t.Fatal(err)
		}
		validateJSONAgainstSchema(t, "Go Receipt sqliteCheck="+string(sqliteStatus), rootSchema, rawEnv)
	}

	// 4. Exhaustive failure cases covering ALL 9 error codes through live CLI
	//    responses, conflicting flags/channels, passphrase 0/4097 bounds, and
	//    zero sentinel leakage. Track CLI coverage independently from Go examples.
	observedCLICodes := map[continuity.ErrorCode]bool{}

	assertCLIError := func(t *testing.T, name string, runCtx context.Context, stdin string, wantCode continuity.ErrorCode, args ...string) {
		t.Helper()
		out, err := runCLIWithContext(runCtx, stdin, args...)
		if err == nil {
			t.Fatalf("%s: expected error %q, got success: %s", name, wantCode, out)
		}
		assertNoSentinels(t, name, allSentinels, out, err)
		env := validateJSONAgainstSchema(t, name, rootSchema, []byte(out))
		if env["ok"] != false {
			t.Fatalf("%s: ok = %v, want false", name, env["ok"])
		}
		errObj := env["error"].(map[string]any)
		if gotCode := errObj["code"].(string); gotCode != string(wantCode) {
			t.Fatalf("%s: error.code = %q, want %q (out=%s)", name, gotCode, wantCode, out)
		}
		observedCLICodes[wantCode] = true
	}

	// 4a. invalid_input: conflicting flags, passphrase 0/4097, conflicting channels,
	//     literal --passphrase, missing --document-root, --db on verify-bundle.
	invalidCases := []struct {
		name  string
		stdin string
		args  []string
	}{
		{"conflict_scope", secretSentinel + "\n", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c1.bundle"), "--passphrase-stdin", "--scope", "spouse"}},
		{"conflict_view_scope", secretSentinel + "\n", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c2.bundle"), "--passphrase-stdin", "--view-scope", "executor"}},
		{"conflict_format", secretSentinel + "\n", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c3.bundle"), "--passphrase-stdin", "--format", "json"}},
		{"conflict_out", secretSentinel + "\n", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c4.bundle"), "--passphrase-stdin", "--out", filepath.Join(workRoot, "out.html")}},
		{"conflict_force", secretSentinel + "\n", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c5.bundle"), "--passphrase-stdin", "--force"}},
		{"wrong_packet_kind", secretSentinel + "\n", []string{"--db", memTarget, "--json", "packet", "spouse", "--bundle", filepath.Join(workRoot, "c6.bundle"), "--passphrase-stdin"}},
		{"missing_doc_root", secretSentinel + "\n", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c7.bundle"), "--passphrase-stdin", "--embed-document", recIDSentinel}},
		{"empty_passphrase_stdin", "", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c8.bundle"), "--passphrase-stdin"}},
		{"empty_passphrase_newline", "\n", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c9.bundle"), "--passphrase-stdin"}},
		{"over_4097_passphrase_stdin", overPass + "\n", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c10.bundle"), "--passphrase-stdin"}},
		{"missing_passphrase_all_channels", "", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c11.bundle")}},
		{"conflict_channels_file_stdin", secretSentinel + "\n", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c12.bundle"), "--passphrase-file", passFile, "--passphrase-stdin"}},
		{"conflict_channels_file_env", "", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c13.bundle"), "--passphrase-file", passFile, "--passphrase-env", "PLANFI_TEST_BUNDLE_ENV"}},
		{"conflict_channels_env_stdin", secretSentinel + "\n", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c14.bundle"), "--passphrase-env", "PLANFI_TEST_BUNDLE_ENV", "--passphrase-stdin"}},
		{"literal_passphrase_flag_export", "", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c15.bundle"), "--passphrase", secretSentinel}},
		{"literal_passphrase_flag_verify", "", []string{"--json", "packet", "verify-bundle", "--passphrase", secretSentinel, bundlePath}},
		{"missing_passphrase_file_sentinel", "", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c16.bundle"), "--passphrase-file", filepath.Join(workRoot, "missing-"+pathSentinel+".txt")}},
		{"unset_passphrase_env_sentinel", "", []string{"--db", memTarget, "--json", "packet", "continuity", "--bundle", filepath.Join(workRoot, "c17.bundle"), "--passphrase-env", "UNSET_" + secretSentinel}},
		{"verify_bundle_rejects_global_db", secretSentinel + "\n", []string{"--db", "postgres://user:" + dsnSentinel + "@localhost/db", "--json", "packet", "verify-bundle", "--passphrase-stdin", bundlePath}},
		{"verify_bundle_rejects_sub_db", secretSentinel + "\n", []string{"--json", "packet", "verify-bundle", "--db", "postgres://user:" + dsnSentinel + "@localhost/db", "--passphrase-stdin", bundlePath}},
		{"verify_bundle_missing_file", secretSentinel + "\n", []string{"--json", "packet", "verify-bundle", "--passphrase-stdin"}},
		{"verify_bundle_empty_extract", secretSentinel + "\n", []string{"--json", "packet", "verify-bundle", "--passphrase-stdin", "--extract", "", bundlePath}},
		{"verify_bundle_over_4097_pass", overPass + "\n", []string{"--json", "packet", "verify-bundle", "--passphrase-stdin", bundlePath}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			assertCLIError(t, tc.name, ctx, tc.stdin, continuity.ErrorCodeInvalidInput, tc.args...)
		})
	}

	// 4b. authentication_failed: wrong passphrase on verify-bundle.
	assertCLIError(t, "authentication_failed", ctx, wrongSecret+"\n", continuity.ErrorCodeAuthenticationFailed,
		"--json", "packet", "verify-bundle", "--passphrase-stdin", bundlePath)

	// 4c. incompatible_version: bundle with unsupported snapshot schema version.
	incompatBundle := filepath.Join(workRoot, "incompat.bundle")
	buildCustomEncryptedBundle(t, incompatBundle, []byte(secretSentinel), []byte(`{"format":"HouseholdSnapshot/v1","schema_version":999,"sha256":"`+strings.Repeat("a", 64)+`","collections":[]}`))
	assertCLIError(t, "incompatible_version", ctx, secretSentinel+"\n", continuity.ErrorCodeIncompatibleVersion,
		"--json", "packet", "verify-bundle", "--passphrase-stdin", incompatBundle)

	// 4d. invalid_bundle: authenticated bundle whose snapshot payload is corrupt JSON.
	corruptBundle := filepath.Join(workRoot, "corrupt.bundle")
	buildCustomEncryptedBundle(t, corruptBundle, []byte(secretSentinel), []byte(`{not valid json`))
	assertCLIError(t, "invalid_bundle", ctx, secretSentinel+"\n", continuity.ErrorCodeInvalidBundle,
		"--json", "packet", "verify-bundle", "--passphrase-stdin", corruptBundle)

	// 4e. limit_exceeded: embedding a PDF exceeding MaxBundlePDFBytes (16 MiB + 1).
	limitBundle := filepath.Join(workRoot, "limit.bundle")
	assertCLIError(t, "limit_exceeded", ctx, secretSentinel+"\n", continuity.ErrorCodeLimitExceeded,
		"--db", memTarget, "--json", "packet", "continuity",
		"--as-of", "2026-06-15",
		"--embed-document", "over-"+recIDSentinel,
		"--document-root", docRoot,
		"--passphrase-stdin",
		"--bundle", limitBundle,
	)

	// 4f. already_exists: existing destination bundle file & existing extract dir.
	assertCLIError(t, "already_exists_export", ctx, secretSentinel+"\n", continuity.ErrorCodeAlreadyExists,
		"--db", memTarget, "--json", "packet", "continuity",
		"--as-of", "2026-06-15", "--passphrase-stdin", "--bundle", bundlePath)
	assertCLIError(t, "already_exists_extract", ctx, secretSentinel+"\n", continuity.ErrorCodeAlreadyExists,
		"--json", "packet", "verify-bundle", "--passphrase-stdin", "--extract", extractDir, bundlePath)

	// 4g. canceled: pre-canceled context.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	assertCLIError(t, "canceled_export", canceledCtx, secretSentinel+"\n", continuity.ErrorCodeCanceled,
		"--db", memTarget, "--json", "packet", "continuity",
		"--as-of", "2026-06-15", "--passphrase-stdin", "--bundle", filepath.Join(workRoot, "canceled.bundle"))
	assertCLIError(t, "canceled_verify", canceledCtx, secretSentinel+"\n", continuity.ErrorCodeCanceled,
		"--json", "packet", "verify-bundle", "--passphrase-stdin", bundlePath)

	// 4h. command_failed: missing bundle file / nonexistent DSN source.
	assertCLIError(t, "command_failed_missing_bundle", ctx, secretSentinel+"\n", continuity.ErrorCodeCommandFailed,
		"--json", "packet", "verify-bundle", "--passphrase-stdin", filepath.Join(workRoot, "does-not-exist-"+pathSentinel+".bundle"))
	assertCLIError(t, "command_failed_bad_dsn", ctx, secretSentinel+"\n", continuity.ErrorCodeCommandFailed,
		"--db", "postgres://user:"+dsnSentinel+"@127.0.0.1:1/db", "--json",
		"packet", "continuity", "--as-of", "2026-06-15", "--passphrase-stdin", "--bundle", filepath.Join(workRoot, "dsn.bundle"))

	// 4i. private_publish_unavailable: drive deterministic unsupported-publication
	//     failures through both export and extract CLI response paths (JSON + human)
	//     and verify unsanitized fallback errors strip all sentinels.
	t.Run("private_publish_unavailable_cli", func(t *testing.T) {
		origExport := continuityExportFn
		origExtract := continuityExtractFn
		defer func() {
			continuityExportFn = origExport
			continuityExtractFn = origExtract
		}()

		continuityExportFn = func(ctx context.Context, req continuity.ExportRequest, passphrase []byte) (continuity.Receipt, error) {
			return continuity.Receipt{}, &continuity.Error{
				Code:    continuity.ErrorCodePrivatePublishUnavailable,
				Message: "target filesystem does not support private atomic no-replace publication",
			}
		}
		continuityExtractFn = func(ctx context.Context, file, newDir string, passphrase []byte) (continuity.Receipt, error) {
			return continuity.Receipt{}, &continuity.Error{
				Code:    continuity.ErrorCodePrivatePublishUnavailable,
				Message: "target filesystem does not support private atomic no-replace publication",
			}
		}

		assertCLIError(t, "private_publish_unavailable_export", ctx, secretSentinel+"\n", continuity.ErrorCodePrivatePublishUnavailable,
			"--db", memTarget, "--json",
			"packet", "continuity", "--as-of", "2026-06-15", "--passphrase-stdin",
			"--bundle", filepath.Join(workRoot, "unsup-export-"+pathSentinel+".bundle"))

		assertCLIError(t, "private_publish_unavailable_extract", ctx, secretSentinel+"\n", continuity.ErrorCodePrivatePublishUnavailable,
			"--json", "packet", "verify-bundle", "--passphrase-stdin",
			"--extract", filepath.Join(workRoot, "unsup-extract-"+pathSentinel), bundlePath)

		humanOut, humanErr := runCLIWithContext(ctx, secretSentinel+"\n",
			"packet", "verify-bundle", "--passphrase-stdin",
			"--extract", filepath.Join(workRoot, "unsup-extract-human-"+pathSentinel), bundlePath)
		if humanErr == nil {
			t.Fatalf("human private_publish_unavailable_extract unexpectedly succeeded: %s", humanOut)
		}
		if continuity.CodeOf(humanErr) != continuity.ErrorCodePrivatePublishUnavailable {
			t.Fatalf("human private_publish_unavailable_extract code = %q, want %q", continuity.CodeOf(humanErr), continuity.ErrorCodePrivatePublishUnavailable)
		}
		assertNoSentinels(t, "human private_publish_unavailable_extract", allSentinels, humanOut, humanErr)

		// Unsanitized non-continuity errors returned from the seam must be sanitized
		// to command_failed without leaking any sentinels.
		continuityExportFn = func(ctx context.Context, req continuity.ExportRequest, passphrase []byte) (continuity.Receipt, error) {
			return continuity.Receipt{}, errors.New("raw error: " + secretSentinel + " " + pathSentinel + " " + dsnSentinel)
		}
		assertCLIError(t, "unsanitized_error_fallback", ctx, secretSentinel+"\n", continuity.ErrorCodeCommandFailed,
			"--db", memTarget, "--json",
			"packet", "continuity", "--as-of", "2026-06-15", "--passphrase-stdin",
			"--bundle", filepath.Join(workRoot, "unsanitized-"+pathSentinel+".bundle"))
	})

	for _, code := range continuity.AllErrorCodes() {
		if !observedCLICodes[code] {
			t.Fatalf("CLI error envelope coverage missing canonical error code %q (observed=%v)", code, observedCLICodes)
		}
	}
	if len(observedCLICodes) != len(continuity.AllErrorCodes()) {
		t.Fatalf("observed %d distinct CLI error codes, want %d", len(observedCLICodes), len(continuity.AllErrorCodes()))
	}

	// 4j. Independently validate all 9 Go continuity.Error codes directly against
	//     #/$defs/BundleError and as apiVersion: 1 envelopes.
	validatedGoCodes := map[continuity.ErrorCode]bool{}
	for _, code := range continuity.AllErrorCodes() {
		goErr := &continuity.Error{
			Code:    code,
			Message: "sanitized failure for " + string(code),
		}
		rawErr, err := json.Marshal(goErr)
		if err != nil {
			t.Fatal(err)
		}
		validateJSONAgainstSchema(t, "Go Error "+string(code), errorSchema, rawErr)

		rawEnv, err := json.Marshal(map[string]any{
			"apiVersion": 1,
			"ok":         false,
			"error":      goErr,
		})
		if err != nil {
			t.Fatal(err)
		}
		validateJSONAgainstSchema(t, "Envelope Error "+string(code), rootSchema, rawEnv)
		validatedGoCodes[code] = true
	}
	if len(validatedGoCodes) != len(continuity.AllErrorCodes()) {
		t.Fatalf("validated %d Go error codes, want %d", len(validatedGoCodes), len(continuity.AllErrorCodes()))
	}

	// 5. Negative schema validation checks (malformed envelopes must be rejected).
	badDocs := []struct {
		name string
		raw  string
	}{
		{"wrong_api_version", `{"apiVersion":2,"ok":true,"result":{"format":"FamilyContinuityBundle/v1","asOf":"2026-06-15","encrypted":true,"portableRestore":"verified","sqliteCheck":"verified"}}`},
		{"unknown_error_code", `{"apiVersion":1,"ok":false,"error":{"code":"unknown_code","message":"bad"}}`},
		{"extra_path_field_on_error", `{"apiVersion":1,"ok":false,"error":{"code":"invalid_input","message":"bad","path":"/secret"}}`},
		{"extra_field_on_receipt", `{"apiVersion":1,"ok":true,"result":{"format":"FamilyContinuityBundle/v1","asOf":"2026-06-15","encrypted":true,"portableRestore":"verified","sqliteCheck":"verified","file":"/tmp/a"}}`},
		{"ok_true_with_error", `{"apiVersion":1,"ok":true,"error":{"code":"invalid_input","message":"bad"}}`},
		{"ok_false_with_result", `{"apiVersion":1,"ok":false,"result":{"format":"FamilyContinuityBundle/v1","asOf":"2026-06-15","encrypted":true,"portableRestore":"verified","sqliteCheck":"verified"}}`},
		{"encrypted_false", `{"apiVersion":1,"ok":true,"result":{"format":"FamilyContinuityBundle/v1","asOf":"2026-06-15","encrypted":false,"portableRestore":"verified","sqliteCheck":"verified"}}`},
		{"invalid_sqlite_check", `{"apiVersion":1,"ok":true,"result":{"format":"FamilyContinuityBundle/v1","asOf":"2026-06-15","encrypted":true,"portableRestore":"verified","sqliteCheck":"maybe"}}`},
		{"invalid_as_of", `{"apiVersion":1,"ok":true,"result":{"format":"FamilyContinuityBundle/v1","asOf":"not-a-date","encrypted":true,"portableRestore":"verified","sqliteCheck":"verified"}}`},
		{"empty_error_message", `{"apiVersion":1,"ok":false,"error":{"code":"invalid_input","message":""}}`},
	}
	for _, tc := range badDocs {
		var v any
		if err := json.Unmarshal([]byte(tc.raw), &v); err != nil {
			t.Fatalf("%s: unmarshal: %v", tc.name, err)
		}
		if err := rootSchema.Validate(v); err == nil {
			t.Fatalf("negative schema case %s unexpectedly passed validation", tc.name)
		}
	}

	// 6. Verify path- and passphrase-bearing bundle verbs stay strictly off
	//    ops catalog and planfi mcp tool definitions.
	catalogOut, err := runCLIWithContext(ctx, "", "--json", "ops", "catalog")
	if err != nil {
		t.Fatalf("ops catalog: %v", err)
	}
	var catalogEnv struct {
		OK     bool `json:"ok"`
		Result []struct {
			Name        string `json:"name"`
			Domain      string `json:"domain"`
			Description string `json:"description"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(catalogOut), &catalogEnv); err != nil {
		t.Fatalf("decode ops catalog: %v", err)
	}
	forbiddenTokens := []string{"verify-bundle", "continuity-bundle", "--bundle", "passphrase"}
	for _, op := range catalogEnv.Result {
		combined := strings.ToLower(op.Name + " " + op.Description)
		for _, tok := range forbiddenTokens {
			if strings.Contains(combined, tok) {
				t.Fatalf("ops catalog exposed forbidden continuity bundle token %q in op %q", tok, op.Name)
			}
		}
	}

	mcpReq := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
	}, "\n") + "\n"
	mcpOut, err := runCLIWithContext(ctx, mcpReq, "mcp")
	if err != nil {
		t.Fatalf("planfi mcp tools/list: %v\nout=%s", err, mcpOut)
	}
	var sawRunOp, sawGuide bool
	for _, line := range strings.Split(strings.TrimSpace(mcpOut), "\n") {
		var rpc struct {
			ID     int `json:"id"`
			Result struct {
				Tools []struct {
					Name        string `json:"name"`
					Description string `json:"description"`
				} `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &rpc); err != nil {
			t.Fatalf("decode mcp line: %v\nline=%s", err, line)
		}
		if rpc.ID != 2 {
			continue
		}
		for _, tool := range rpc.Result.Tools {
			switch tool.Name {
			case "planfi_run_op":
				sawRunOp = true
			case "planfi_guide":
				sawGuide = true
			}
			combined := strings.ToLower(tool.Name + " " + tool.Description)
			for _, tok := range forbiddenTokens {
				if strings.Contains(combined, tok) {
					t.Fatalf("planfi mcp exposed forbidden continuity bundle token %q in tool %q", tok, tool.Name)
				}
			}
		}
	}
	if !sawRunOp || !sawGuide {
		t.Fatalf("expected planfi_run_op and planfi_guide in planfi mcp tools/list (sawRunOp=%v sawGuide=%v)", sawRunOp, sawGuide)
	}

	// Verify guide listing includes bundle-receipt-schema.
	guideListOut, err := runCLIWithContext(ctx, "", "--json", "guide")
	if err != nil {
		t.Fatalf("planfi --json guide: %v", err)
	}
	var listEnv struct {
		Result docs.GuideIndex `json:"result"`
	}
	if err := json.Unmarshal([]byte(guideListOut), &listEnv); err != nil {
		t.Fatalf("decode guide list: %v", err)
	}
	if !slices.ContainsFunc(listEnv.Result.Guides, func(g docs.GuideInfo) bool {
		return g.Topic == "bundle-receipt-schema"
	}) {
		t.Fatal("planfi --json guide index missing bundle-receipt-schema")
	}
}

func TestContinuityBundleCLISQLiteRoundTripAndLegacyDiscriminator(t *testing.T) {
	requireSQLite(t)
	t.Setenv("PLANFI_DB", "")
	t.Setenv("PLANFI_BACKUP_PASSPHRASE", "")

	rootSchema, _, _ := loadInstalledBundleReceiptSchema(t)
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "household.sqlite")

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-06-15", planning.USDFromCents(25000_00), ""); err != nil {
		h.Close()
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	pass := "SQLiteRoundTripPass#2026"
	bundlePath := filepath.Join(dir, "family-sqlite.bundle")
	out, err := runCLIWithContext(ctx, pass+"\n",
		"--db", dbPath, "--json",
		"packet", "continuity", "--as-of", "2026-06-15", "--passphrase-stdin", "--bundle", bundlePath,
	)
	if err != nil {
		t.Fatalf("sqlite export failed: %v\nout=%s", err, out)
	}
	env := validateJSONAgainstSchema(t, "sqlite export", rootSchema, []byte(out))
	res := env["result"].(map[string]any)
	if res["sqliteCheck"] != "verified" {
		t.Fatalf("sqliteCheck = %v, want verified", res["sqliteCheck"])
	}

	extractDir := filepath.Join(dir, "recovered")
	out, err = runCLIWithContext(ctx, pass+"\n",
		"--json", "packet", "verify-bundle", "--passphrase-stdin", "--extract", extractDir, bundlePath,
	)
	if err != nil {
		t.Fatalf("sqlite verify-bundle --extract failed: %v\nout=%s", err, out)
	}
	env = validateJSONAgainstSchema(t, "sqlite extract", rootSchema, []byte(out))
	if env["result"].(map[string]any)["sqliteCheck"] != "verified" {
		t.Fatalf("extract sqliteCheck = %v, want verified", env["result"].(map[string]any)["sqliteCheck"])
	}
	if _, err := storage.Verify(ctx, filepath.Join(extractDir, "household.sqlite")); err != nil {
		t.Fatalf("storage.Verify extracted household.sqlite: %v", err)
	}

	// Legacy encrypted SQLite backup passed to verify-bundle fails closed with incompatible_version.
	legacyBackup := filepath.Join(dir, "legacy.plfienc")
	if _, err := storage.BackupEncrypted(ctx, dbPath, legacyBackup, []byte(pass)); err != nil {
		t.Fatalf("BackupEncrypted: %v", err)
	}
	out, err = runCLIWithContext(ctx, pass+"\n",
		"--json", "packet", "verify-bundle", "--passphrase-stdin", legacyBackup,
	)
	if err == nil {
		t.Fatalf("expected incompatible_version on legacy SQLite backup, got success: %s", out)
	}
	errEnv := validateJSONAgainstSchema(t, "legacy backup discriminator", rootSchema, []byte(out))
	if errEnv["error"].(map[string]any)["code"] != string(continuity.ErrorCodeIncompatibleVersion) {
		t.Fatalf("legacy backup error.code = %v, want incompatible_version", errEnv["error"])
	}
}
