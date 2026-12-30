package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/docs"
	"github.com/KameronKales/planfi-cli/internal/packethtml"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/KameronKales/planfi-cli/planning/continuity"
	"github.com/google/jsonschema-go/jsonschema"
)

func continuitySQLiteEnabled(t *testing.T) bool {
	t.Helper()
	probe := filepath.Join(t.TempDir(), "sqlite-probe.sqlite")
	h, err := planning.Open(t.Context(), probe)
	if err != nil {
		if strings.Contains(err.Error(), "this build omits SQLite") {
			return false
		}
		t.Fatalf("unexpected error probing SQLite support: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close SQLite probe: %v", err)
	}
	return true
}

func runCLIRaw(ctx context.Context, stdin string, args ...string) (string, error) {
	var out bytes.Buffer
	err := cli.Run(ctx, args, strings.NewReader(stdin), &out)
	return out.String(), err
}

func loadInstalledBundleReceiptSchemaForDrill(t *testing.T) *jsonschema.Resolved {
	t.Helper()

	plainOut, err := runCLIRaw(t.Context(), "", "guide", "bundle-receipt-schema")
	if err != nil {
		t.Fatalf("planfi guide bundle-receipt-schema: %v", err)
	}
	jsonOut, err := runCLIRaw(t.Context(), "", "--json", "guide", "bundle-receipt-schema")
	if err != nil {
		t.Fatalf("planfi --json guide bundle-receipt-schema: %v", err)
	}

	var env struct {
		APIVersion int                `json:"apiVersion"`
		OK         bool               `json:"ok"`
		Result     docs.GuideDocument `json:"result"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &env); err != nil {
		t.Fatalf("decode bundle-receipt-schema JSON envelope: %v\nraw=%s", err, jsonOut)
	}
	if env.APIVersion != 1 || !env.OK || env.Result.Topic != "bundle-receipt-schema" {
		t.Fatalf("unexpected bundle-receipt-schema envelope: %+v", env)
	}
	if env.Result.Markdown != plainOut {
		t.Fatal("bundle-receipt-schema plain and --json guide markdown differed")
	}

	rawSchema := extractSingleJSONBlock(t, env.Result.Markdown)
	var schema jsonschema.Schema
	if err := json.Unmarshal(rawSchema, &schema); err != nil {
		t.Fatalf("unmarshal BundleReceipt/v1 schema: %v", err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve BundleReceipt/v1 schema: %v", err)
	}
	return resolved
}

func extractSingleJSONBlock(t *testing.T, markdown string) []byte {
	t.Helper()
	lines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")
	var blocks []string
	var cur []string
	inBlock := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inBlock {
			if trimmed == "```json" {
				inBlock = true
				cur = cur[:0]
			}
			continue
		}
		if trimmed == "```" {
			blocks = append(blocks, strings.Join(cur, "\n"))
			inBlock = false
			continue
		}
		cur = append(cur, line)
	}
	if inBlock || len(blocks) != 1 {
		t.Fatalf("expected exactly one ```json code block in bundle-receipt-schema, got %d (unterminated=%t)", len(blocks), inBlock)
	}
	return []byte(blocks[0])
}

func validateBundleEnvelope(t *testing.T, label string, schema *jsonschema.Resolved, raw string) {
	t.Helper()
	var doc any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("%s: invalid JSON: %v\nraw=%s", label, err, raw)
	}
	if err := schema.Validate(doc); err != nil {
		t.Fatalf("%s: BundleReceipt/v1 schema validation failed: %v\nraw=%s", label, err, raw)
	}
}

func decodeBundleSuccessReceipt(t *testing.T, label string, schema *jsonschema.Resolved, raw string) continuity.Receipt {
	t.Helper()
	validateBundleEnvelope(t, label, schema, raw)
	var env struct {
		APIVersion int                `json:"apiVersion"`
		OK         bool               `json:"ok"`
		Result     continuity.Receipt `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatalf("%s: decode success envelope: %v\nraw=%s", label, err, raw)
	}
	if env.APIVersion != 1 || !env.OK {
		t.Fatalf("%s: expected ok=true apiVersion=1, got %+v", label, env)
	}
	return env.Result
}

func decodeBundleErrorCode(t *testing.T, label string, schema *jsonschema.Resolved, raw string) continuity.ErrorCode {
	t.Helper()
	validateBundleEnvelope(t, label, schema, raw)
	var env struct {
		APIVersion int              `json:"apiVersion"`
		OK         bool             `json:"ok"`
		Error      continuity.Error `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatalf("%s: decode error envelope: %v\nraw=%s", label, err, raw)
	}
	if env.APIVersion != 1 || env.OK {
		t.Fatalf("%s: expected ok=false apiVersion=1, got %+v", label, env)
	}
	return env.Error.Code
}

func drillLocalFileURI(p string) string {
	slashed := filepath.ToSlash(p)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	segs := strings.Split(slashed[1:], "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
		if i == 0 && len(s) == 2 && s[1] == ':' {
			segs[i] = s
		}
	}
	return "file:///" + strings.Join(segs, "/")
}

func assertContinuityBundleGuideParity(t *testing.T, run func(args ...string) (string, error)) {
	t.Helper()
	plain, err := run("guide", "continuity-bundle")
	if err != nil {
		t.Fatalf("guide continuity-bundle: %v", err)
	}
	jsonOut, err := run("--json", "guide", "continuity-bundle")
	if err != nil {
		t.Fatalf("--json guide continuity-bundle: %v", err)
	}
	var env struct {
		APIVersion int                `json:"apiVersion"`
		OK         bool               `json:"ok"`
		Result     docs.GuideDocument `json:"result"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &env); err != nil {
		t.Fatalf("decode continuity-bundle guide JSON: %v\nraw=%s", err, jsonOut)
	}
	if env.APIVersion != 1 || !env.OK || env.Result.Topic != "continuity-bundle" || env.Result.Markdown != plain {
		t.Fatalf("unexpected continuity-bundle guide parity: ok=%t topic=%q", env.OK, env.Result.Topic)
	}
	for _, want := range []string{
		"private_publish_unavailable",
		"command-line unlock only (or embeddable Go library",
		"ViewScope",
		"--embed-document",
		"--document-root",
		"data verify",
		"data import",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("continuity-bundle guide missing %q", want)
		}
	}
}

func seedWorkedCase2HouseholdForDrill(t *testing.T, target string, cashCents int64) {
	t.Helper()
	ctx := t.Context()
	h, err := planning.Open(ctx, target)
	if err != nil {
		t.Fatalf("planning.Open(%s): %v", target, err)
	}
	defer h.Close()

	// Cash: $12,500.00 (Case 1) or $12,500.01 (Case 2).
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(cashCents), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}

	// Investments: $100,000.00 valued 2026-05-01 and 2026-06-15.
	savedInv, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-brokerage",
			Name:        "Joint Taxable Brokerage",
			Owners:      []string{"Alice", "Bob"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-05-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(10_000_000)),
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(May): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-brokerage",
			Name:        "Joint Taxable Brokerage",
			Owners:      []string{"Alice", "Bob"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(10_000_000)),
		},
		Revision: savedInv.Revision,
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(June): %v", err)
	}

	// Debt: $200,000.00 mortgage secured by primary residence "home".
	apr := 0.06
	term := 360
	pi := planning.USDFromCents(119_910)
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:                 "home-mortgage",
		Date:               "2020-05-01",
		Principal:          planning.USDFromCents(20_000_000),
		DefaultAPR:         &apr,
		OriginalTermMonths: &term,
		MonthlyPI:          &pi,
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}

	// Primary residence: purchase price $400,000.00, intentionally unvalued.
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             planning.USDFromCents(40_000_000),
			LenderLoanID:              "home-mortgage",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}

	// Vehicle: explicitly valued at $0.00 (known zero).
	usdZero := planning.USDFromCents(0)
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:           "car",
			Kind:         planning.OtherAssetVehicle,
			Name:         "Family Sedan",
			ValuationUSD: &usdZero,
			ValuedAsOf:   "2026-05-01",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}
}

func exportPacketViaCLI(t *testing.T, target string, req planning.ExportPacketRequest) planning.ExportPacketResult {
	t.Helper()
	rawReq, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal ExportPacketRequest: %v", err)
	}
	out, err := runCLIRaw(t.Context(), string(rawReq), "--db", target, "--json", "ops", "export-packet")
	if err != nil {
		t.Fatalf("ops export-packet (%s): %v\nout=%s", target, err, out)
	}
	var env struct {
		APIVersion int                         `json:"apiVersion"`
		OK         bool                        `json:"ok"`
		Result     planning.ExportPacketResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("decode ops export-packet envelope: %v\nraw=%s", err, out)
	}
	if env.APIVersion != 1 || !env.OK {
		t.Fatalf("unexpected ops export-packet envelope: %+v", env)
	}
	return env.Result
}

func TestContinuityBundleCLIDrill(t *testing.T) {
	ctx := t.Context()
	sqliteOK := continuitySQLiteEnabled(t)
	schema := loadInstalledBundleReceiptSchemaForDrill(t)
	assertContinuityBundleGuideParity(t, func(args ...string) (string, error) {
		return runCLIRaw(ctx, "", args...)
	})

	work := t.TempDir()
	sentinelDB := filepath.Join(work, "sentinel-untouched.sqlite")
	t.Setenv("PLANFI_DB", sentinelDB)

	var sourceTarget string
	var wantSQLiteCheck continuity.SQLiteCheckStatus
	if sqliteOK {
		sourceTarget = filepath.Join(work, "source.sqlite")
		wantSQLiteCheck = continuity.SQLiteCheckVerified
	} else {
		sourceTarget, _ = registerTestMemoryTarget(t)
		wantSQLiteCheck = continuity.SQLiteCheckOmitted
	}

	// 1. Seed synthetic opening cash ($12,500.01 on 2026-06-15) via ops.
	cashOut, err := runCLIRaw(ctx, `{"date":"2026-06-15","amount":{"currency":"USD","amount":"12500.01"}}`,
		"--db", sourceTarget, "--json", "ops", "set-opening-cash")
	if err != nil {
		t.Fatalf("ops set-opening-cash: %v\nout=%s", err, cashOut)
	}

	// 2. Save a local PDF DocumentRef to test both default reference_only and opt-in --embed-document.
	docsDir := filepath.Join(work, "docs")
	if err := os.MkdirAll(docsDir, 0o700); err != nil {
		t.Fatalf("mkdir docs: %v", err)
	}
	pdfBytes := []byte("%PDF-1.4\n% synthetic continuity drill pdf\n%%EOF\n")
	pdfPath := filepath.Join(docsDir, "estate-will.pdf")
	if err := os.WriteFile(pdfPath, pdfBytes, 0o600); err != nil {
		t.Fatalf("write synthetic pdf: %v", err)
	}
	pdfSum := sha256.Sum256(pdfBytes)
	pdfSHA := hex.EncodeToString(pdfSum[:])
	docReq, err := json.Marshal(planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "doc-will",
			Kind:          planning.DocumentKindWill,
			Title:         "Synthetic Estate Will",
			URI:           drillLocalFileURI(pdfPath),
			SHA256:        pdfSHA,
			EffectiveDate: "2026-01-01",
			LinkedRefs:    []planning.AssetRef{},
		},
		EffectiveAt: "2026-01-01",
	})
	if err != nil {
		t.Fatalf("marshal SaveDocumentRefRequest: %v", err)
	}
	if out, err := runCLIRaw(ctx, string(docReq), "--db", sourceTarget, "--json", "ops", "save-document-ref"); err != nil {
		t.Fatalf("ops save-document-ref: %v\nout=%s", err, out)
	}

	// 3. Export encrypted continuity bundle (default reference_only).
	bundlePath := filepath.Join(work, "family.bundle")
	passLine := "synthetic-only\n"
	exportOut, err := runCLIRaw(ctx, passLine,
		"--db", sourceTarget, "--json", "packet", "continuity",
		"--as-of", "2026-06-15", "--passphrase-stdin", "--bundle", bundlePath)
	if err != nil {
		t.Fatalf("packet continuity --bundle: %v\nout=%s", err, exportOut)
	}
	expReceipt := decodeBundleSuccessReceipt(t, "export", schema, exportOut)
	if expReceipt.Format != continuity.FormatV1 || expReceipt.AsOf != "2026-06-15" || !expReceipt.Encrypted ||
		expReceipt.PortableRestore != continuity.PortableRestoreVerified || expReceipt.SQLiteCheck != wantSQLiteCheck {
		t.Fatalf("unexpected export receipt: %+v (want sqliteCheck=%s)", expReceipt, wantSQLiteCheck)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(bundlePath)
		if err != nil {
			t.Fatalf("stat bundle: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("bundle mode = %o, want 0600", info.Mode().Perm())
		}
	}

	// 4. Verify offline without touching PLANFI_DB.
	verifyOut, err := runCLIRaw(ctx, passLine,
		"--json", "packet", "verify-bundle", "--passphrase-stdin", bundlePath)
	if err != nil {
		t.Fatalf("packet verify-bundle: %v\nout=%s", err, verifyOut)
	}
	verReceipt := decodeBundleSuccessReceipt(t, "verify", schema, verifyOut)
	if verReceipt != expReceipt {
		t.Fatalf("verify receipt %+v != export receipt %+v", verReceipt, expReceipt)
	}
	if _, err := os.Stat(sentinelDB); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verify-bundle touched PLANFI_DB sentinel %s: %v", sentinelDB, err)
	}

	// 5. Extract into fresh private directory.
	recoveredDir := filepath.Join(work, "recovered")
	extractOut, err := runCLIRaw(ctx, passLine,
		"--json", "packet", "verify-bundle", "--passphrase-stdin", "--extract", recoveredDir, bundlePath)
	if err != nil {
		t.Fatalf("packet verify-bundle --extract: %v\nout=%s", err, extractOut)
	}
	extReceipt := decodeBundleSuccessReceipt(t, "extract", schema, extractOut)
	if extReceipt != expReceipt {
		t.Fatalf("extract receipt %+v != export receipt %+v", extReceipt, expReceipt)
	}
	for _, member := range []string{
		storage.BundleManifestPath,
		storage.BundleSnapshotPath,
		storage.BundleContinuityPacketPath,
		storage.BundleSpousePacketPath,
	} {
		p := filepath.Join(recoveredDir, filepath.FromSlash(member))
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("missing extracted member %s: %v", member, err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("extracted member %s mode = %o, want 0600", member, info.Mode().Perm())
		}
	}
	if _, err := os.Stat(filepath.Join(recoveredDir, "documents")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("default reference_only export unexpectedly created documents directory: %v", err)
	}

	// 6. Verify SQLite restore (standard build) and portable snapshot restore (both builds).
	checkRestoredCash := func(t *testing.T, label, target string) {
		t.Helper()
		bmOut, err := runCLIRaw(ctx, `{"month":"2026-06"}`, "--db", target, "--json", "ops", "budget-month")
		if err != nil {
			t.Fatalf("%s ops budget-month: %v\nout=%s", label, err, bmOut)
		}
		var env struct {
			OK     bool                 `json:"ok"`
			Result planning.BudgetMonth `json:"result"`
		}
		if err := json.Unmarshal([]byte(bmOut), &env); err != nil || !env.OK {
			t.Fatalf("%s decode budget-month: %v\nout=%s", label, err, bmOut)
		}
		got, known := env.Result.Closing.Value()
		if !known || got.Cents() != 1_250_001 {
			t.Fatalf("%s restored closing cash = (%s, %t), want ($12500.01, true)", label, got, known)
		}
	}

	sqliteMember := filepath.Join(recoveredDir, storage.BundleSQLitePath)
	var portableDest string
	if sqliteOK {
		if out, err := runCLIRaw(ctx, "", "--db", sqliteMember, "data", "verify"); err != nil {
			t.Fatalf("data verify on extracted household.sqlite: %v\nout=%s", err, out)
		}
		checkRestoredCash(t, "sqlite-restore", sqliteMember)
		portableDest = filepath.Join(work, "from-json.sqlite")
	} else {
		if _, err := os.Stat(sqliteMember); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("planfi_nosqlite bundle unexpectedly extracted household.sqlite: %v", err)
		}
		portableDest, _ = registerTestMemoryTarget(t)
	}

	snapFile := filepath.Join(recoveredDir, storage.BundleSnapshotPath)
	if out, err := runCLIRaw(ctx, "", "--db", portableDest, "data", "import", snapFile); err != nil {
		t.Fatalf("data import extracted household-snapshot.json: %v\nout=%s", err, out)
	}
	if out, err := runCLIRaw(ctx, "", "--db", portableDest, "data", "verify"); err != nil {
		t.Fatalf("data verify on portable snapshot restore: %v\nout=%s", err, out)
	}
	checkRestoredCash(t, "portable-restore", portableDest)

	// 7. Opt-in PDF embedding round-trip (--document-root + --embed-document).
	pdfBundlePath := filepath.Join(work, "family-with-pdf.bundle")
	if out, err := runCLIRaw(ctx, passLine,
		"--db", sourceTarget, "--json", "packet", "continuity",
		"--as-of", "2026-06-15",
		"--document-root", docsDir,
		"--embed-document", "doc-will",
		"--passphrase-stdin", "--bundle", pdfBundlePath); err != nil {
		t.Fatalf("packet continuity --embed-document: %v\nout=%s", err, out)
	} else {
		decodeBundleSuccessReceipt(t, "embed-export", schema, out)
	}
	pdfExtractDir := filepath.Join(work, "recovered-with-pdf")
	if out, err := runCLIRaw(ctx, passLine,
		"--json", "packet", "verify-bundle", "--passphrase-stdin",
		"--extract", pdfExtractDir, pdfBundlePath); err != nil {
		t.Fatalf("verify-bundle --extract (with embedded pdf): %v\nout=%s", err, out)
	} else {
		decodeBundleSuccessReceipt(t, "embed-extract", schema, out)
	}
	gotPDF, err := os.ReadFile(filepath.Join(pdfExtractDir, "documents", pdfSHA+".pdf"))
	if err != nil {
		t.Fatalf("read extracted embedded pdf: %v", err)
	}
	if !bytes.Equal(gotPDF, pdfBytes) {
		t.Fatal("extracted embedded pdf bytes differ from source")
	}
	pdfManifestBytes, err := os.ReadFile(filepath.Join(pdfExtractDir, storage.BundleManifestPath))
	if err != nil {
		t.Fatalf("read embedded-pdf bundle-manifest.json: %v", err)
	}
	var pdfManifest storage.BundleManifest
	if err := json.Unmarshal(pdfManifestBytes, &pdfManifest); err != nil {
		t.Fatalf("decode embedded-pdf bundle-manifest.json: %v", err)
	}
	foundEmbeddedDoc := false
	for _, doc := range pdfManifest.Documents {
		if doc.ID == "doc-will" && doc.Status == storage.BundleDocumentStatusEmbedded && doc.Path == "documents/"+pdfSHA+".pdf" {
			foundEmbeddedDoc = true
		}
	}
	if !foundEmbeddedDoc {
		t.Fatalf("bundle-manifest.json missing embedded doc-will entry: %+v", pdfManifest.Documents)
	}

	// 8. Negative error envelopes validate against BundleReceipt/v1 and leak no paths/secrets.
	wrongOut, wrongErr := runCLIRaw(ctx, "wrong-secret-token\n",
		"--json", "packet", "verify-bundle", "--passphrase-stdin", bundlePath)
	if wrongErr == nil {
		t.Fatal("expected authentication_failed for wrong passphrase")
	}
	if code := decodeBundleErrorCode(t, "wrong-passphrase", schema, wrongOut); code != continuity.ErrorCodeAuthenticationFailed {
		t.Fatalf("wrong passphrase code = %q, want %q", code, continuity.ErrorCodeAuthenticationFailed)
	}
	if strings.Contains(wrongOut, "wrong-secret-token") || strings.Contains(wrongOut, bundlePath) {
		t.Fatalf("error envelope leaked secret or path: %s", wrongOut)
	}

	existsOut, existsErr := runCLIRaw(ctx, passLine,
		"--json", "packet", "verify-bundle", "--passphrase-stdin", "--extract", recoveredDir, bundlePath)
	if existsErr == nil {
		t.Fatal("expected already_exists for existing extract directory")
	}
	if code := decodeBundleErrorCode(t, "already-exists", schema, existsOut); code != continuity.ErrorCodeAlreadyExists {
		t.Fatalf("existing extract dir code = %q, want %q", code, continuity.ErrorCodeAlreadyExists)
	}

	dbRejectOut, dbRejectErr := runCLIRaw(ctx, passLine,
		"--db", sourceTarget, "--json", "packet", "verify-bundle", "--passphrase-stdin", bundlePath)
	if dbRejectErr == nil {
		t.Fatal("expected invalid_input when --db is passed to verify-bundle")
	}
	if code := decodeBundleErrorCode(t, "verify-with-db", schema, dbRejectOut); code != continuity.ErrorCodeInvalidInput {
		t.Fatalf("verify-bundle --db code = %q, want %q", code, continuity.ErrorCodeInvalidInput)
	}
}

func TestContinuityBundleFinancialWorkedCaseDrill(t *testing.T) {
	ctx := t.Context()
	sqliteOK := continuitySQLiteEnabled(t)
	schema := loadInstalledBundleReceiptSchemaForDrill(t)
	const (
		asOf     = "2026-06-15"
		passLine = "worked-case-drill-passphrase\n"
	)

	makeTarget := func(t *testing.T, name string) string {
		t.Helper()
		if sqliteOK {
			return filepath.Join(t.TempDir(), name+".sqlite")
		}
		target, _ := registerTestMemoryTarget(t)
		return target
	}

	assertUnvaluedWorkedCase := func(t *testing.T, label string, pkt planning.SpousePacket, wantKnownCents int64) {
		t.Helper()
		if pkt.Completeness.Complete {
			t.Fatalf("%s: completeness.complete = true, want false", label)
		}
		if !slices.Contains(pkt.Completeness.MissingInputs, "property:home") {
			t.Fatalf("%s: missingInputs = %v, want property:home", label, pkt.Completeness.MissingInputs)
		}
		if _, known := pkt.BalanceSheet.NetWorth.Value(); known {
			t.Fatalf("%s: netWorth must be unavailable, got %v", label, pkt.BalanceSheet.NetWorth)
		}
		knw, knwKnown := pkt.BalanceSheet.KnownNetWorth.Value()
		if !knwKnown || knw.Cents() != wantKnownCents {
			t.Fatalf("%s: knownNetWorth = (%s, %t), want (%d cents, true)", label, knw, knwKnown, wantKnownCents)
		}
		otherTot, otherKnown := pkt.BalanceSheet.OtherAssets.Total.Value()
		if !otherKnown || otherTot.Cents() != 0 {
			t.Fatalf("%s: otherAssets.total = (%s, %t), want ($0.00, true)", label, otherTot, otherKnown)
		}
	}

	// Case 1 ($12,500.00 cash -> knownNetWorth -$87,500.00, netWorth unavailable, car $0.00)
	// and Case 3 (caller-supplied home valuation $450,000.00 -> netWorth $362,500.00, non-mutating).
	t.Run("Case1BaselineAndCase3NonMutatingHomeMark", func(t *testing.T) {
		work := t.TempDir()
		src := makeTarget(t, "case1-source")
		seedWorkedCase2HouseholdForDrill(t, src, 1_250_000)

		beforeSpouse := exportPacketViaCLI(t, src, planning.ExportPacketRequest{
			Kind:   planning.PacketKindSpouse,
			AsOf:   asOf,
			Format: planning.PacketFormatJSON,
		})
		assertUnvaluedWorkedCase(t, "before-case1", *beforeSpouse.Spouse, -8_750_000)

		bundlePath := filepath.Join(work, "case1.bundle")
		expOut, err := runCLIRaw(ctx, passLine,
			"--db", src, "--json", "packet", "continuity",
			"--as-of", asOf, "--passphrase-stdin", "--bundle", bundlePath)
		if err != nil {
			t.Fatalf("export case1 bundle: %v\nout=%s", err, expOut)
		}
		decodeBundleSuccessReceipt(t, "case1-export", schema, expOut)

		extractDir := filepath.Join(work, "case1-recovered")
		extOut, err := runCLIRaw(ctx, passLine,
			"--json", "packet", "verify-bundle", "--passphrase-stdin", "--extract", extractDir, bundlePath)
		if err != nil {
			t.Fatalf("extract case1 bundle: %v\nout=%s", err, extOut)
		}
		decodeBundleSuccessReceipt(t, "case1-extract", schema, extOut)

		extractedManifestBytes, err := os.ReadFile(filepath.Join(extractDir, storage.BundleManifestPath))
		if err != nil {
			t.Fatalf("read extracted bundle-manifest.json: %v", err)
		}
		var extractedManifest storage.BundleManifest
		if err := json.Unmarshal(extractedManifestBytes, &extractedManifest); err != nil {
			t.Fatalf("decode extracted bundle-manifest.json: %v", err)
		}
		extractedSpouseHTML, err := os.ReadFile(filepath.Join(extractDir, storage.BundleSpousePacketPath))
		if err != nil {
			t.Fatalf("read extracted spouse.html: %v", err)
		}
		extractedContHTML, err := os.ReadFile(filepath.Join(extractDir, storage.BundleContinuityPacketPath))
		if err != nil {
			t.Fatalf("read extracted continuity.html: %v", err)
		}

		restoredTargets := []struct {
			name   string
			target string
		}{}
		if sqliteOK {
			sqlitePath := filepath.Join(extractDir, storage.BundleSQLitePath)
			if out, err := runCLIRaw(ctx, "", "--db", sqlitePath, "data", "verify"); err != nil {
				t.Fatalf("data verify case1 sqlite: %v\nout=%s", err, out)
			}
			restoredTargets = append(restoredTargets, struct {
				name   string
				target string
			}{"sqlite", sqlitePath})
		}

		portableTarget := makeTarget(t, "case1-portable")
		snapPath := filepath.Join(extractDir, storage.BundleSnapshotPath)
		if out, err := runCLIRaw(ctx, "", "--db", portableTarget, "data", "import", snapPath); err != nil {
			t.Fatalf("data import case1 snapshot: %v\nout=%s", err, out)
		}
		if out, err := runCLIRaw(ctx, "", "--db", portableTarget, "data", "verify"); err != nil {
			t.Fatalf("data verify case1 portable: %v\nout=%s", err, out)
		}
		restoredTargets = append(restoredTargets, struct {
			name   string
			target string
		}{"portable", portableTarget})

		for _, rt := range restoredTargets {
			gotSpouse := exportPacketViaCLI(t, rt.target, planning.ExportPacketRequest{
				Kind:   planning.PacketKindSpouse,
				AsOf:   asOf,
				Format: planning.PacketFormatJSON,
			})
			assertUnvaluedWorkedCase(t, rt.name+"-case1", *gotSpouse.Spouse, -8_750_000)

			// Byte-identical HTML parity between extracted bundle HTML and re-rendered HTML
			// using the manifest's recorded engineVersion (ADR-0006 INV-0006-05).
			var reSpouseBuf bytes.Buffer
			if err := packethtml.RenderSpouse(&reSpouseBuf, *gotSpouse.Spouse, extractedManifest.EngineVersion); err != nil {
				t.Fatalf("%s: RenderSpouse: %v", rt.name, err)
			}
			if !bytes.Equal(reSpouseBuf.Bytes(), extractedSpouseHTML) {
				t.Fatalf("%s: re-rendered spouse.html differs from extracted bundle spouse.html", rt.name)
			}
			reContHTML := exportPacketViaCLI(t, rt.target, planning.ExportPacketRequest{
				Kind:   planning.PacketKindContinuity,
				AsOf:   asOf,
				Format: planning.PacketFormatHTML,
			})
			if !bytes.Equal([]byte(reContHTML.HTML), extractedContHTML) {
				t.Fatalf("%s: re-rendered continuity.html differs from extracted bundle continuity.html", rt.name)
			}

			// Case 3: caller-supplied $450,000.00 home valuation -> $362,500.00 netWorth, non-mutating.
			gotValued := exportPacketViaCLI(t, rt.target, planning.ExportPacketRequest{
				Kind:   planning.PacketKindSpouse,
				AsOf:   asOf,
				Format: planning.PacketFormatJSON,
				RealEstateMarketValues: map[string]planning.USD{
					"home": planning.USDFromCents(45_000_000),
				},
			})
			if !gotValued.Spouse.Completeness.Complete {
				t.Fatalf("%s-case3: completeness.complete = false, want true", rt.name)
			}
			nw, nwKnown := gotValued.Spouse.BalanceSheet.NetWorth.Value()
			if !nwKnown || nw.Cents() != 36_250_000 {
				t.Fatalf("%s-case3: netWorth = (%s, %t), want ($362500.00, true)", rt.name, nw, nwKnown)
			}
			// Re-read without caller-supplied mark proves zero mutation of persisted data.
			afterUnmarked := exportPacketViaCLI(t, rt.target, planning.ExportPacketRequest{
				Kind:   planning.PacketKindSpouse,
				AsOf:   asOf,
				Format: planning.PacketFormatJSON,
			})
			assertUnvaluedWorkedCase(t, rt.name+"-after-case3-unmarked", *afterUnmarked.Spouse, -8_750_000)
		}
	})

	// Case 2: adjacent +1 cent cash ($12,500.01 -> knownNetWorth -$87,499.99, netWorth unavailable, car $0.00).
	t.Run("Case2AdjacentOneCentBoundary", func(t *testing.T) {
		work := t.TempDir()
		src := makeTarget(t, "case2-source")
		seedWorkedCase2HouseholdForDrill(t, src, 1_250_001)

		bundlePath := filepath.Join(work, "case2.bundle")
		expOut, err := runCLIRaw(ctx, passLine,
			"--db", src, "--json", "packet", "continuity",
			"--as-of", asOf, "--passphrase-stdin", "--bundle", bundlePath)
		if err != nil {
			t.Fatalf("export case2 bundle: %v\nout=%s", err, expOut)
		}
		decodeBundleSuccessReceipt(t, "case2-export", schema, expOut)

		extractDir := filepath.Join(work, "case2-recovered")
		extOut, err := runCLIRaw(ctx, passLine,
			"--json", "packet", "verify-bundle", "--passphrase-stdin", "--extract", extractDir, bundlePath)
		if err != nil {
			t.Fatalf("extract case2 bundle: %v\nout=%s", err, extOut)
		}
		decodeBundleSuccessReceipt(t, "case2-extract", schema, extOut)

		portableTarget := makeTarget(t, "case2-portable")
		snapPath := filepath.Join(extractDir, storage.BundleSnapshotPath)
		if out, err := runCLIRaw(ctx, "", "--db", portableTarget, "data", "import", snapPath); err != nil {
			t.Fatalf("data import case2 snapshot: %v\nout=%s", err, out)
		}
		if out, err := runCLIRaw(ctx, "", "--db", portableTarget, "data", "verify"); err != nil {
			t.Fatalf("data verify case2 portable: %v\nout=%s", err, out)
		}
		gotSpouse := exportPacketViaCLI(t, portableTarget, planning.ExportPacketRequest{
			Kind:   planning.PacketKindSpouse,
			AsOf:   asOf,
			Format: planning.PacketFormatJSON,
		})
		assertUnvaluedWorkedCase(t, "portable-case2", *gotSpouse.Spouse, -8_749_999)
	})
}

func TestContinuityBundleCLIBinarySubprocessDrill(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real CLI binary compilation drill in -short mode")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go binary not found on PATH")
	}
	ctx := t.Context()
	sqliteOK := continuitySQLiteEnabled(t)
	schema := loadInstalledBundleReceiptSchemaForDrill(t)
	work := t.TempDir()

	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}

	buildBin := func(t *testing.T, name string, extraArgs ...string) string {
		t.Helper()
		outPath := filepath.Join(work, name+ext)
		args := append([]string{"build", "-p", "1"}, extraArgs...)
		args = append(args, "-o", outPath, ".")
		cmd := exec.CommandContext(ctx, goBin, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %v failed: %v\n%s", args, err, string(out))
		}
		return outPath
	}

	runBin := func(t *testing.T, bin string, stdin string, extraEnv []string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Stdin = strings.NewReader(stdin)
		env := make([]string, 0, len(os.Environ())+len(extraEnv))
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "PLANFI_DB=") || strings.HasPrefix(kv, "PLANFI_BACKUP_PASSPHRASE=") {
				continue
			}
			env = append(env, kv)
		}
		cmd.Env = append(env, extraEnv...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v failed: %v\n%s", filepath.Base(bin), args, err, string(out))
		}
		return string(out)
	}

	if !sqliteOK {
		// Under -tags planfi_nosqlite: build the SQLite-free binary, create a portable
		// bundle from an in-process memory store, and verify/extract it via the real
		// compiled -tags planfi_nosqlite CLI binary.
		noSQLiteBin := buildBin(t, "planfi-nosqlite", "-tags", "planfi_nosqlite")

		assertContinuityBundleGuideParity(t, func(args ...string) (string, error) {
			cmd := exec.CommandContext(ctx, noSQLiteBin, args...)
			out, err := cmd.CombinedOutput()
			return string(out), err
		})
		_ = runBin(t, noSQLiteBin, "", nil, "guide", "bundle-receipt-schema")

		memTarget, _ := registerTestMemoryTarget(t)
		if out, err := runCLIRaw(ctx, `{"date":"2026-06-15","amount":{"currency":"USD","amount":"12500.01"}}`,
			"--db", memTarget, "--json", "ops", "set-opening-cash"); err != nil {
			t.Fatalf("ops set-opening-cash(memory): %v\nout=%s", err, out)
		}
		bundlePath := filepath.Join(work, "portable.bundle")
		if out, err := runCLIRaw(ctx, "synthetic-only\n",
			"--db", memTarget, "--json", "packet", "continuity",
			"--as-of", "2026-06-15", "--passphrase-stdin", "--bundle", bundlePath); err != nil {
			t.Fatalf("export portable bundle: %v\nout=%s", err, out)
		}

		extractDir := filepath.Join(work, "nosqlite-extracted")
		extOut := runBin(t, noSQLiteBin, "synthetic-only\n", nil,
			"--json", "packet", "verify-bundle", "--passphrase-stdin", "--extract", extractDir, bundlePath)
		rec := decodeBundleSuccessReceipt(t, "nosqlite-bin-extract", schema, extOut)
		if rec.PortableRestore != continuity.PortableRestoreVerified || rec.SQLiteCheck != continuity.SQLiteCheckOmitted {
			t.Fatalf("nosqlite binary extract receipt = %+v", rec)
		}
		if _, err := os.Stat(filepath.Join(extractDir, storage.BundleSQLitePath)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("portable bundle unexpectedly included household.sqlite: %v", err)
		}
		return
	}

	// Standard build: execute the exact PRD Section 5 CLI binary drill end to end,
	// plus cross-verify the resulting bundle with a freshly built -tags planfi_nosqlite binary.
	stdBin := buildBin(t, "planfi")

	sourceDB := filepath.Join(work, "source.sqlite")
	bundlePath := filepath.Join(work, "family.bundle")
	recoveredDir := filepath.Join(work, "recovered")
	fromJSONDB := filepath.Join(work, "from-json.sqlite")

	_ = runBin(t, stdBin, `{"date":"2026-06-15","amount":{"currency":"USD","amount":"12500.01"}}`, nil,
		"--db", sourceDB, "--json", "ops", "set-opening-cash")

	expOut := runBin(t, stdBin, "synthetic-only\n", nil,
		"--db", sourceDB, "--json", "packet", "continuity",
		"--as-of", "2026-06-15", "--passphrase-stdin", "--bundle", bundlePath)
	expRec := decodeBundleSuccessReceipt(t, "bin-export", schema, expOut)
	if expRec.PortableRestore != continuity.PortableRestoreVerified || expRec.SQLiteCheck != continuity.SQLiteCheckVerified {
		t.Fatalf("binary export receipt = %+v", expRec)
	}

	sentinelDB := filepath.Join(work, "must-not-create.sqlite")
	extOut := runBin(t, stdBin, "synthetic-only\n", []string{"PLANFI_DB=" + sentinelDB},
		"--json", "packet", "verify-bundle", "--passphrase-stdin", "--extract", recoveredDir, bundlePath)
	extRec := decodeBundleSuccessReceipt(t, "bin-extract", schema, extOut)
	if extRec != expRec {
		t.Fatalf("binary extract receipt %+v != export receipt %+v", extRec, expRec)
	}
	if _, err := os.Stat(sentinelDB); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("binary verify-bundle touched PLANFI_DB sentinel: %v", err)
	}

	_ = runBin(t, stdBin, "", nil, "--db", filepath.Join(recoveredDir, storage.BundleSQLitePath), "data", "verify")
	_ = runBin(t, stdBin, "", nil, "--db", fromJSONDB, "data", "import", filepath.Join(recoveredDir, storage.BundleSnapshotPath))
	_ = runBin(t, stdBin, "", nil, "--db", fromJSONDB, "data", "verify")
	_ = runBin(t, stdBin, "", nil, "guide", "bundle-receipt-schema")
	assertContinuityBundleGuideParity(t, func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, stdBin, args...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	})

	// Cross-build check: compile -tags planfi_nosqlite binary and verify the standard bundle
	// reports portableRestore="verified" and sqliteCheck="unsupported" while preserving household.sqlite.
	noSQLiteBin := buildBin(t, "planfi-nosqlite", "-tags", "planfi_nosqlite")
	noSQLiteExtractDir := filepath.Join(work, "recovered-by-nosqlite")
	noSQLiteOut := runBin(t, noSQLiteBin, "synthetic-only\n", []string{"PLANFI_DB=" + sentinelDB},
		"--json", "packet", "verify-bundle", "--passphrase-stdin", "--extract", noSQLiteExtractDir, bundlePath)
	noSQLiteRec := decodeBundleSuccessReceipt(t, "nosqlite-bin-verify-std-bundle", schema, noSQLiteOut)
	if noSQLiteRec.PortableRestore != continuity.PortableRestoreVerified || noSQLiteRec.SQLiteCheck != continuity.SQLiteCheckUnsupported {
		t.Fatalf("nosqlite binary on standard bundle receipt = %+v, want portableRestore=verified sqliteCheck=unsupported", noSQLiteRec)
	}
	stdSQLiteBytes, err := os.ReadFile(filepath.Join(recoveredDir, storage.BundleSQLitePath))
	if err != nil {
		t.Fatalf("read std extracted sqlite: %v", err)
	}
	noSQLiteExtractedBytes, err := os.ReadFile(filepath.Join(noSQLiteExtractDir, storage.BundleSQLitePath))
	if err != nil {
		t.Fatalf("read nosqlite extracted sqlite: %v", err)
	}
	if !bytes.Equal(stdSQLiteBytes, noSQLiteExtractedBytes) {
		t.Fatal("nosqlite binary extracted household.sqlite differs from standard binary output")
	}
}
