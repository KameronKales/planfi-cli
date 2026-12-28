package continuity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/packethtml"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

var (
	exportNow = time.Now

	// Unexported test-only synchronization hooks (always nil in production).
	testHookAfterSQLiteVacuum   func()
	testHookAfterSnapshotInRead func()
	testHookAfterSingleReadExit func()
)

type sqliteArtifact struct {
	included   bool
	filePath   string
	byteLength int64
	sha256     string
	check      SQLiteCheckStatus
}

type capturedState struct {
	snapshotBytes []byte
	continuityPkt planning.ContinuityPacket
	spousePkt     planning.SpousePacket
	documentRefs  []planning.DocumentRef
}

type boundedBuffer struct {
	limit int64
	buf   bytes.Buffer
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if int64(len(p)) > b.limit-int64(b.buf.Len()) {
		return 0, storage.ErrBundleLimitExceeded
	}
	return b.buf.Write(p)
}

// Export captures one consistent committed household state from req.Source and
// publishes a passphrase-encrypted FamilyContinuityBundle/v1 file to
// req.Destination without modifying the source or replacing an existing
// destination.
//
// The caller's passphrase slice is borrowed read-only and never mutated; all
// internal copies and plaintext staging buffers are cleared before return.
func Export(ctx context.Context, req ExportRequest, passphrase []byte) (Receipt, error) {
	if err := ctx.Err(); err != nil {
		return Receipt{}, newError(ErrorCodeCanceled, "continuity bundle operation canceled")
	}

	// Borrow passphrase read-only; keep an internal copy cleared on exit.
	passCopy := append([]byte(nil), passphrase...)
	defer clear(passCopy)

	if len(passCopy) == 0 {
		return Receipt{}, newError(ErrorCodeInvalidInput, "bundle passphrase must not be empty")
	}
	if len(passCopy) > storage.MaxPassphraseBytes {
		return Receipt{}, newError(ErrorCodeInvalidInput, "bundle passphrase exceeds maximum length")
	}

	if strings.TrimSpace(req.Source) == "" {
		return Receipt{}, newError(ErrorCodeInvalidInput, "source household is required")
	}
	if strings.TrimSpace(req.Destination) == "" {
		return Receipt{}, newError(ErrorCodeInvalidInput, "destination bundle path is required")
	}
	if storage.Scheme(req.Destination) != "" {
		return Receipt{}, newError(ErrorCodeInvalidInput, "destination must be a local file path")
	}

	destAbs, err := filepath.Abs(req.Destination)
	if err != nil {
		return Receipt{}, newError(ErrorCodeInvalidInput, "invalid destination bundle path")
	}

	asOf := req.AsOf
	if asOf == "" {
		asOf = exportNow().Format("2006-01-02")
	} else if err := storage.ValidateEffectiveAt(asOf); err != nil {
		return Receipt{}, newError(ErrorCodeInvalidInput, "asOf must be a valid YYYY-MM-DD civil date")
	}

	embedIDs, err := validateEmbedInputs(req.DocumentRoot, req.EmbedDocumentIDs)
	if err != nil {
		return Receipt{}, err
	}

	isSQLiteSource := storage.Scheme(req.Source) == ""
	if isSQLiteSource && !sqliteEnabled {
		return Receipt{}, newError(ErrorCodeInvalidInput, "SQLite household sources are unsupported in this build")
	}

	// Fast preflight existence check; atomic no-replace enforcement is still
	// performed by storage.PublishPrivateFile (exclusive os.Link).
	if _, lstatErr := os.Lstat(destAbs); lstatErr == nil {
		return Receipt{}, newError(ErrorCodeAlreadyExists, "destination already exists")
	} else if !errors.Is(lstatErr, os.ErrNotExist) {
		return Receipt{}, classifyError(lstatErr, "failed to inspect destination path")
	}

	stageDir, cleanupStage, err := storage.CreatePrivateStagingDir(ctx, destAbs, ".planfi-bundle-")
	if err != nil {
		return Receipt{}, classifyError(err, "failed to create private staging directory")
	}
	defer func() {
		_ = cleanupStage()
	}()

	var (
		captured  capturedState
		sqliteArt sqliteArtifact
	)

	if isSQLiteSource {
		// Step 1: Take one private verified VACUUM INTO copy (including committed WAL).
		sqliteArt, err = captureSQLiteFrozenCopy(ctx, req.Source, stageDir)
		if err != nil {
			return Receipt{}, err
		}
		if testHookAfterSQLiteVacuum != nil {
			testHookAfterSQLiteVacuum()
		}
		// Step 2: Read ONLY the frozen copy; never reopen the live source.
		captured, err = captureFromReader(ctx, sqliteArt.filePath, asOf, false)
		if err != nil {
			return Receipt{}, err
		}
	} else {
		// Non-SQLite store (memory, PostgreSQL, or registered store): capture
		// everything inside ONE storage.InspectRecords read transaction.
		captured, err = captureFromReader(ctx, req.Source, asOf, true)
		if err != nil {
			return Receipt{}, err
		}
		if testHookAfterSingleReadExit != nil {
			testHookAfterSingleReadExit()
		}
		// SQLite-enabled builds import the captured snapshot into a new private
		// SQLite file and verify it; planfi_nosqlite omits SQLite cleanly.
		sqliteArt, err = buildSQLiteFromSnapshot(ctx, stageDir, captured.snapshotBytes)
		if err != nil {
			return Receipt{}, err
		}
	}
	defer clear(captured.snapshotBytes)

	engineVersion := strings.TrimSpace(engine.Version())
	if engineVersion == "" {
		return Receipt{}, newError(ErrorCodeCommandFailed, "engine version is unavailable")
	}

	// Render continuity.html and spouse.html deterministically via internal/packethtml.
	contHTML, err := renderContinuityHTMLBounded(captured.continuityPkt, engineVersion)
	if err != nil {
		return Receipt{}, err
	}
	defer clear(contHTML)

	spouseHTML, err := renderSpouseHTMLBounded(captured.spousePkt, engineVersion)
	if err != nil {
		return Receipt{}, err
	}
	defer clear(spouseHTML)

	// Index active local PDF DocumentRefs and handle opt-in PDF embedding.
	docResult, err := indexAndStageDocuments(ctx, captured.documentRefs, req.DocumentRoot, embedIDs, stageDir)
	if err != nil {
		return Receipt{}, err
	}

	// Assemble artifacts sorted in strictly ascending ASCII path order.
	snapSum := sha256Hex(captured.snapshotBytes)
	contSum := sha256Hex(contHTML)
	spouseSum := sha256Hex(spouseHTML)

	artifacts := make([]storage.BundleArtifact, 0, 4+len(docResult.pdfs))
	artifacts = append(artifacts,
		storage.BundleArtifact{
			Kind:       storage.BundleArtifactKindPacket,
			Path:       storage.BundleContinuityPacketPath,
			ByteLength: int64(len(contHTML)),
			SHA256:     contSum,
			PacketKind: string(planning.PacketKindContinuity),
			ViewScope:  string(planning.ViewScopeExecutor),
		},
		storage.BundleArtifact{
			Kind:       storage.BundleArtifactKindSnapshot,
			Path:       storage.BundleSnapshotPath,
			ByteLength: int64(len(captured.snapshotBytes)),
			SHA256:     snapSum,
		},
		storage.BundleArtifact{
			Kind:       storage.BundleArtifactKindPacket,
			Path:       storage.BundleSpousePacketPath,
			ByteLength: int64(len(spouseHTML)),
			SHA256:     spouseSum,
			PacketKind: string(planning.PacketKindSpouse),
			ViewScope:  string(planning.ViewScopeSpouse),
		},
	)
	if sqliteArt.included {
		artifacts = append(artifacts, storage.BundleArtifact{
			Kind:       storage.BundleArtifactKindSQLite,
			Path:       storage.BundleSQLitePath,
			ByteLength: sqliteArt.byteLength,
			SHA256:     sqliteArt.sha256,
		})
	}
	for _, pdf := range docResult.pdfs {
		artifacts = append(artifacts, storage.BundleArtifact{
			Kind:       storage.BundleArtifactKindPDF,
			Path:       pdf.archivePath,
			ByteLength: pdf.byteLength,
			SHA256:     pdf.sha256,
		})
	}

	slices.SortFunc(artifacts, func(a, b storage.BundleArtifact) int {
		return strings.Compare(a.Path, b.Path)
	})

	manifest := storage.BundleManifest{
		Format:         FormatV1,
		AsOf:           asOf,
		EngineVersion:  engineVersion,
		SQLiteIncluded: sqliteArt.included,
		Artifacts:      artifacts,
		Documents:      docResult.documents,
	}
	opts := bundleManifestOpts()
	manifestRaw, err := storage.EncodeBundleManifest(manifest, opts)
	if err != nil {
		return Receipt{}, classifyError(err, "failed to encode bundle manifest")
	}
	defer clear(manifestRaw)

	// Preflight available disk space when OS-reported.
	requiredBytes := estimateEncryptedBundleBytes(int64(len(manifestRaw)), artifacts)
	if err := storage.PreflightDiskSpace(ctx, destAbs, requiredBytes); err != nil {
		return Receipt{}, classifyError(err, "insufficient available disk space for continuity bundle")
	}

	// Stream-encrypt all verified members into a private staged bundle file,
	// closing every file handle before publication or staging cleanup.
	stagedBundlePath, err := writeEncryptedStagedBundle(
		ctx,
		stageDir,
		passCopy,
		manifestRaw,
		opts,
		artifacts,
		captured.snapshotBytes,
		contHTML,
		spouseHTML,
		sqliteArt,
		docResult.pdfs,
	)
	if err != nil {
		return Receipt{}, err
	}

	if err := storage.PublishPrivateFile(ctx, stagedBundlePath, destAbs); err != nil {
		return Receipt{}, classifyError(err, "failed to publish continuity bundle")
	}

	return Receipt{
		Format:          FormatV1,
		AsOf:            asOf,
		Encrypted:       true,
		PortableRestore: PortableRestoreVerified,
		SQLiteCheck:     sqliteArt.check,
	}, nil
}

func captureFromReader(ctx context.Context, target, asOf string, verifySource bool) (capturedState, error) {
	var out capturedState
	err := storage.InspectRecords(ctx, target, func(r storage.Reader, schemaVersion int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if verifySource {
			_, issues, verifyErr := storage.VerifyReader(r, schemaVersion)
			if verifyErr != nil {
				return verifyErr
			}
			if len(issues) > 0 {
				return newError(ErrorCodeCommandFailed, "source household failed integrity verification")
			}
		}

		snapBuf := &boundedBuffer{limit: storage.MaxBundleSnapshotBytes}
		if _, err := storage.ExportSnapshotFromReader(ctx, r, schemaVersion, snapBuf); err != nil {
			return err
		}
		out.snapshotBytes = snapBuf.buf.Bytes()

		if verifySource && testHookAfterSnapshotInRead != nil {
			testHookAfterSnapshotInRead()
		}

		contRes, err := planning.ExportPacketFromReader(ctx, r, planning.ExportPacketRequest{
			Kind:   planning.PacketKindContinuity,
			AsOf:   asOf,
			Format: planning.PacketFormatHTML,
		})
		if err != nil {
			return err
		}
		if contRes.Continuity == nil {
			return newError(ErrorCodeCommandFailed, "continuity packet payload is missing")
		}
		out.continuityPkt = *contRes.Continuity

		spouseRes, err := planning.ExportPacketFromReader(ctx, r, planning.ExportPacketRequest{
			Kind:   planning.PacketKindSpouse,
			AsOf:   asOf,
			Format: planning.PacketFormatHTML,
		})
		if err != nil {
			return err
		}
		if spouseRes.Spouse == nil {
			return newError(ErrorCodeCommandFailed, "spouse packet payload is missing")
		}
		out.spousePkt = *spouseRes.Spouse

		refs, err := planning.DocumentRefsAsOfFromReader(ctx, r, asOf)
		if err != nil {
			return err
		}
		out.documentRefs = refs
		return nil
	})
	if err != nil {
		clear(out.snapshotBytes)
		return capturedState{}, classifyError(err, "failed to capture household state")
	}
	return out, nil
}

func renderContinuityHTMLBounded(pkt planning.ContinuityPacket, engineVersion string) ([]byte, error) {
	buf := &boundedBuffer{limit: storage.MaxBundlePacketBytes}
	if err := packethtml.RenderContinuity(buf, pkt, engineVersion); err != nil {
		return nil, classifyError(err, "failed to render continuity packet HTML")
	}
	if buf.buf.Len() == 0 {
		return nil, newError(ErrorCodeCommandFailed, "rendered continuity packet HTML is empty")
	}
	return buf.buf.Bytes(), nil
}

func renderSpouseHTMLBounded(pkt planning.SpousePacket, engineVersion string) ([]byte, error) {
	buf := &boundedBuffer{limit: storage.MaxBundlePacketBytes}
	if err := packethtml.RenderSpouse(buf, pkt, engineVersion); err != nil {
		return nil, classifyError(err, "failed to render spouse packet HTML")
	}
	if buf.buf.Len() == 0 {
		return nil, newError(ErrorCodeCommandFailed, "rendered spouse packet HTML is empty")
	}
	return buf.buf.Bytes(), nil
}

func writeEncryptedStagedBundle(
	ctx context.Context,
	stageDir string,
	passphrase []byte,
	manifestRaw []byte,
	opts storage.BundleManifestOptions,
	artifacts []storage.BundleArtifact,
	snapBytes []byte,
	contHTML []byte,
	spouseHTML []byte,
	sqliteArt sqliteArtifact,
	pdfs []stagedPDF,
) (string, error) {
	pdfByPath := make(map[string]stagedPDF, len(pdfs))
	for _, p := range pdfs {
		pdfByPath[p.archivePath] = p
	}

	openFiles := make([]*os.File, 0, 1+len(pdfs))
	closeAll := func() {
		for _, f := range openFiles {
			_ = f.Close()
		}
	}
	defer closeAll()

	entries := make([]storage.BundleArchiveEntry, 0, len(artifacts))
	for _, art := range artifacts {
		var body io.Reader
		switch art.Path {
		case storage.BundleSnapshotPath:
			body = bytes.NewReader(snapBytes)
		case storage.BundleContinuityPacketPath:
			body = bytes.NewReader(contHTML)
		case storage.BundleSpousePacketPath:
			body = bytes.NewReader(spouseHTML)
		case storage.BundleSQLitePath:
			f, err := os.Open(sqliteArt.filePath)
			if err != nil {
				return "", classifyError(err, "failed to open staged SQLite database")
			}
			openFiles = append(openFiles, f)
			body = f
		default:
			pdf, ok := pdfByPath[art.Path]
			if !ok {
				return "", newError(ErrorCodeCommandFailed, "staged embedded PDF is missing")
			}
			f, err := os.Open(pdf.stagedPath)
			if err != nil {
				return "", classifyError(err, "failed to open staged embedded PDF")
			}
			openFiles = append(openFiles, f)
			body = f
		}
		entries = append(entries, storage.BundleArchiveEntry{
			Path: art.Path,
			Size: art.ByteLength,
			Body: body,
		})
	}

	const stagedBundleName = "bundle.plfibnd"
	bundleFile, err := storage.CreatePrivateStagingFile(ctx, stageDir, stagedBundleName)
	if err != nil {
		return "", classifyError(err, "failed to create staged continuity bundle file")
	}
	stagedPath := filepath.Join(stageDir, stagedBundleName)
	bundleClosed := false
	defer func() {
		if !bundleClosed {
			_ = bundleFile.Close()
		}
	}()

	if err := storage.EncryptBundleStream(ctx, bundleFile, passphrase, manifestRaw, opts, entries); err != nil {
		return "", classifyError(err, "failed to encrypt continuity bundle")
	}
	if err := bundleFile.Sync(); err != nil {
		return "", classifyError(err, "failed to sync staged continuity bundle")
	}
	if err := bundleFile.Close(); err != nil {
		bundleClosed = true
		return "", classifyError(err, "failed to close staged continuity bundle")
	}
	bundleClosed = true
	return stagedPath, nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hashFileBounded(ctx context.Context, path string, maxBytes int64) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, classifyError(err, "failed to read staged household artifact")
	}
	defer f.Close()

	h := sha256.New()
	buf := make([]byte, 32*1024)
	defer clear(buf)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return "", 0, newError(ErrorCodeCanceled, "continuity bundle operation canceled")
		}
		n, readErr := f.Read(buf)
		if n > 0 {
			if total+int64(n) > maxBytes {
				return "", 0, newError(ErrorCodeLimitExceeded, "bundle artifact exceeds maximum size limit")
			}
			_, _ = h.Write(buf[:n])
			total += int64(n)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return "", 0, classifyError(readErr, "failed to hash staged household artifact")
		}
	}
	return hex.EncodeToString(h.Sum(nil)), total, nil
}

func tarSpan(size int64) int64 {
	const block = 512
	rem := size % block
	pad := int64(0)
	if rem != 0 {
		pad = block - rem
	}
	return block + size + pad
}

func estimateEncryptedBundleBytes(manifestLen int64, artifacts []storage.BundleArtifact) uint64 {
	// 8-byte PLFIBND1 magic + 2*512-byte EOF blocks + manifest & artifact USTAR spans.
	plain := int64(8) + 1024 + tarSpan(manifestLen)
	for _, a := range artifacts {
		plain += tarSpan(a.ByteLength)
	}
	// PLFIENC v1 header (48B) + per-64KiB chunk frame header (5B) + GCM tag (16B).
	chunks := (plain / 65536) + 2
	total := plain + 48 + chunks*21
	if total < 0 {
		return 0
	}
	return uint64(total)
}
