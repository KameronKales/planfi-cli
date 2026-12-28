package continuity

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

type stagedPDF struct {
	archivePath string
	stagedPath  string
	byteLength  int64
	sha256      string
}

type documentIndexResult struct {
	documents []storage.BundleDocument
	pdfs      []stagedPDF
}

func validateEmbedInputs(documentRoot string, embedIDs []string) ([]string, error) {
	if len(embedIDs) == 0 {
		return nil, nil
	}
	if strings.TrimSpace(documentRoot) == "" {
		return nil, newError(ErrorCodeInvalidInput, "document root is required when embedding documents")
	}
	if storage.Scheme(documentRoot) != "" {
		return nil, newError(ErrorCodeInvalidInput, "document root must be a local filesystem directory")
	}
	seen := make(map[string]struct{}, len(embedIDs))
	out := make([]string, 0, len(embedIDs))
	for _, id := range embedIDs {
		if err := storage.ValidateDocumentID(id); err != nil {
			return nil, newError(ErrorCodeInvalidInput, "invalid embedded document identifier")
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

// indexAndStageDocuments filters active DocumentRefs as of asOf to canonical
// local .pdf records. When embedIDs is empty, it emits reference_only entries
// and performs zero filesystem calls. When embedIDs is non-empty, it resolves
// each selected document component-by-component under documentRoot, rejects
// symlinks/reparse points/root escapes/non-regular/non-PDF inputs, reads each
// selected file once within MaxBundlePDFBytes, verifies recorded SHA-256 over
// the exact packaged bytes, and deduplicates equal bytes at
// documents/<lowercase-sha256>.pdf.
func indexAndStageDocuments(
	ctx context.Context,
	refs []planning.DocumentRef,
	documentRoot string,
	embedIDs []string,
	stageDir string,
) (documentIndexResult, error) {
	if err := ctx.Err(); err != nil {
		return documentIndexResult{}, newError(ErrorCodeCanceled, "continuity bundle operation canceled")
	}

	embedSet := make(map[string]struct{}, len(embedIDs))
	for _, id := range embedIDs {
		embedSet[id] = struct{}{}
	}

	// Build active local PDF list while checking that every requested embedID
	// refers to an active local PDF DocumentRef as of asOf.
	allByID := make(map[string]planning.DocumentRef, len(refs))
	pdfRefs := make([]planning.DocumentRef, 0, len(refs))
	pdfByID := make(map[string]struct{}, len(refs))
	for _, doc := range refs {
		allByID[doc.ID] = doc
		if storage.ValidateLocalPDFDocumentURI(doc.URI) == nil {
			pdfRefs = append(pdfRefs, doc)
			pdfByID[doc.ID] = struct{}{}
		}
	}

	for _, id := range embedIDs {
		if _, exists := allByID[id]; !exists {
			return documentIndexResult{}, newError(ErrorCodeInvalidInput, "requested embedded document is not active as of bundle date")
		}
		if _, isPDF := pdfByID[id]; !isPDF {
			return documentIndexResult{}, newError(ErrorCodeInvalidInput, "requested embedded document is not a local PDF")
		}
	}

	// Default reference_only path: strictly zero filesystem opens or stats.
	if len(embedSet) == 0 {
		docs := make([]storage.BundleDocument, 0, len(pdfRefs))
		for _, doc := range pdfRefs {
			docs = append(docs, storage.BundleDocument{
				ID:     doc.ID,
				URI:    doc.URI,
				SHA256: doc.SHA256,
				Status: storage.BundleDocumentStatusReferenceOnly,
			})
		}
		return documentIndexResult{documents: docs}, nil
	}

	rootAbs, rootEval, err := validateDocumentRootDir(documentRoot)
	if err != nil {
		return documentIndexResult{}, err
	}

	docs := make([]storage.BundleDocument, 0, len(pdfRefs))
	stagedBySHA := make(map[string]stagedPDF, len(embedSet))

	for _, doc := range pdfRefs {
		if err := ctx.Err(); err != nil {
			return documentIndexResult{}, newError(ErrorCodeCanceled, "continuity bundle operation canceled")
		}
		if _, selected := embedSet[doc.ID]; !selected {
			docs = append(docs, storage.BundleDocument{
				ID:     doc.ID,
				URI:    doc.URI,
				SHA256: doc.SHA256,
				Status: storage.BundleDocumentStatusReferenceOnly,
			})
			continue
		}

		archivePath := "documents/" + doc.SHA256 + ".pdf"
		alreadyStaged, dup := stagedBySHA[doc.SHA256]

		staged, err := readVerifyAndStagePDF(ctx, rootAbs, rootEval, doc, stageDir, dup)
		if err != nil {
			return documentIndexResult{}, err
		}
		if dup {
			if staged.byteLength != alreadyStaged.byteLength {
				return documentIndexResult{}, newError(ErrorCodeInvalidInput, "embedded document bytes disagree with duplicate digest")
			}
		} else {
			staged.archivePath = archivePath
			stagedBySHA[doc.SHA256] = staged
		}

		docs = append(docs, storage.BundleDocument{
			ID:     doc.ID,
			URI:    doc.URI,
			SHA256: doc.SHA256,
			Status: storage.BundleDocumentStatusEmbedded,
			Path:   archivePath,
		})
	}

	pdfs := make([]stagedPDF, 0, len(stagedBySHA))
	for _, p := range stagedBySHA {
		pdfs = append(pdfs, p)
	}
	slices.SortFunc(pdfs, func(a, b stagedPDF) int {
		return strings.Compare(a.archivePath, b.archivePath)
	})

	return documentIndexResult{
		documents: docs,
		pdfs:      pdfs,
	}, nil
}

func validateDocumentRootDir(documentRoot string) (string, string, error) {
	rootAbs, err := filepath.Abs(documentRoot)
	if err != nil {
		return "", "", newError(ErrorCodeInvalidInput, "invalid document root directory")
	}
	rootClean := filepath.Clean(rootAbs)
	rootInfo, err := os.Lstat(rootClean)
	if err != nil {
		return "", "", newError(ErrorCodeInvalidInput, "document root directory is missing or unreadable")
	}
	reparse, err := storage.IsReparsePoint(rootClean)
	if err != nil || reparse {
		return "", "", newError(ErrorCodeInvalidInput, "document root must not be a link or reparse point")
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return "", "", newError(ErrorCodeInvalidInput, "document root must be a local directory")
	}

	// Resolve OS-level ancestor symlinks (for example /var -> /private/var on
	// macOS) while verifying the resolved directory is the exact same directory.
	rootEval, err := filepath.EvalSymlinks(rootClean)
	if err != nil {
		return "", "", newError(ErrorCodeInvalidInput, "document root directory could not be resolved")
	}
	rootEval = filepath.Clean(rootEval)
	evalInfo, err := os.Lstat(rootEval)
	if err != nil || !evalInfo.IsDir() || !os.SameFile(rootInfo, evalInfo) {
		return "", "", newError(ErrorCodeInvalidInput, "document root directory could not be verified")
	}
	return rootClean, rootEval, nil
}

func localPathFromDocumentURI(uri string) (string, error) {
	segs, err := storage.ParseLocalDocumentURISegments(uri)
	if err != nil || len(segs) == 0 {
		return "", newError(ErrorCodeInvalidInput, "invalid local document URI")
	}
	if runtime.GOOS == "windows" {
		if len(segs) < 2 || !isWindowsDriveSeg(segs[0]) {
			return "", newError(ErrorCodeInvalidInput, "embedded document URI is not a valid local Windows path")
		}
		drive := strings.ToUpper(segs[0])
		return filepath.Clean(drive + `\` + filepath.Join(segs[1:]...)), nil
	}
	if isWindowsDriveSeg(segs[0]) {
		return "", newError(ErrorCodeInvalidInput, "embedded document URI is outside document root")
	}
	return filepath.Clean("/" + filepath.Join(segs...)), nil
}

func isWindowsDriveSeg(seg string) bool {
	return len(seg) == 2 &&
		((seg[0] >= 'A' && seg[0] <= 'Z') || (seg[0] >= 'a' && seg[0] <= 'z')) &&
		seg[1] == ':'
}

func relPathStrictlyUnderRoot(rootAbs, rootEval, docPath string) (string, string, bool) {
	for _, base := range []string{rootAbs, rootEval} {
		if base == "" {
			continue
		}
		if runtime.GOOS == "windows" {
			if !strings.EqualFold(filepath.VolumeName(base), filepath.VolumeName(docPath)) {
				continue
			}
		}
		rel, err := filepath.Rel(base, docPath)
		if err != nil {
			continue
		}
		if rel == "" || rel == "." || rel == ".." || filepath.IsAbs(rel) {
			continue
		}
		if strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		return base, rel, true
	}
	return "", "", false
}

func readVerifyAndStagePDF(
	ctx context.Context,
	rootAbs string,
	rootEval string,
	doc planning.DocumentRef,
	stageDir string,
	alreadyStaged bool,
) (stagedPDF, error) {
	docPath, err := localPathFromDocumentURI(doc.URI)
	if err != nil {
		return stagedPDF{}, err
	}
	baseDir, relPath, ok := relPathStrictlyUnderRoot(rootAbs, rootEval, docPath)
	if !ok {
		return stagedPDF{}, newError(ErrorCodeInvalidInput, "embedded document path is outside document root")
	}

	// Component-by-component walk from trusted root down to leaf file,
	// rejecting symlinks, Windows reparse points, non-directories along the
	// prefix, and non-regular leaf files.
	relSlash := filepath.ToSlash(relPath)
	parts := strings.Split(relSlash, "/")
	if len(parts) == 0 {
		return stagedPDF{}, newError(ErrorCodeInvalidInput, "embedded document path is outside document root")
	}
	cur := baseDir
	var leafInfo os.FileInfo
	for i, part := range parts {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, `/\`) {
			return stagedPDF{}, newError(ErrorCodeInvalidInput, "embedded document path contains disallowed segment")
		}
		cur = filepath.Join(cur, part)
		info, lstatErr := os.Lstat(cur)
		if lstatErr != nil {
			return stagedPDF{}, newError(ErrorCodeInvalidInput, "embedded document file is missing or unreadable")
		}
		reparse, rpErr := storage.IsReparsePoint(cur)
		if rpErr != nil || reparse {
			return stagedPDF{}, newError(ErrorCodeInvalidInput, "embedded document path traverses a link or reparse point")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return stagedPDF{}, newError(ErrorCodeInvalidInput, "embedded document path traverses a link or reparse point")
		}
		if i < len(parts)-1 {
			if !info.IsDir() {
				return stagedPDF{}, newError(ErrorCodeInvalidInput, "embedded document path is not a regular file under document root")
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return stagedPDF{}, newError(ErrorCodeInvalidInput, "embedded document path is not a regular file under document root")
		}
		if info.Size() > storage.MaxBundlePDFBytes {
			return stagedPDF{}, newError(ErrorCodeLimitExceeded, "embedded PDF exceeds maximum size limit")
		}
		leafInfo = info
	}

	// Open strictly beneath baseDir using os.OpenRoot (kernel-enforced
	// no-symlink / no-escape open) and verify file identity matches lstat.
	rootFS, err := os.OpenRoot(baseDir)
	if err != nil {
		return stagedPDF{}, newError(ErrorCodeInvalidInput, "document root directory is unreadable")
	}
	defer rootFS.Close()

	srcFile, err := rootFS.Open(relSlash)
	if err != nil {
		return stagedPDF{}, newError(ErrorCodeInvalidInput, "embedded document file is missing, unsafe, or unreadable")
	}
	defer srcFile.Close()

	fdInfo, err := srcFile.Stat()
	if err != nil {
		return stagedPDF{}, newError(ErrorCodeInvalidInput, "embedded document file could not be inspected")
	}
	if !fdInfo.Mode().IsRegular() || !os.SameFile(leafInfo, fdInfo) {
		return stagedPDF{}, newError(ErrorCodeInvalidInput, "embedded document path changed or is not a regular file")
	}
	if fdInfo.Size() > storage.MaxBundlePDFBytes {
		return stagedPDF{}, newError(ErrorCodeLimitExceeded, "embedded PDF exceeds maximum size limit")
	}

	var dstFile *os.File
	var stagedPath string
	if !alreadyStaged {
		stageName := "pdf-" + doc.SHA256 + ".pdf"
		dstFile, err = storage.CreatePrivateStagingFile(ctx, stageDir, stageName)
		if err != nil {
			return stagedPDF{}, classifyError(err, "failed to create private staging file for embedded PDF")
		}
		stagedPath = filepath.Join(stageDir, stageName)
	}
	cleanupStaged := func() {
		if dstFile != nil {
			_ = dstFile.Close()
			dstFile = nil
		}
		if stagedPath != "" {
			_ = os.Remove(stagedPath)
		}
	}

	hasher := sha256.New()
	buf := make([]byte, 32*1024)
	defer clear(buf)

	var total int64
	for {
		if err := ctx.Err(); err != nil {
			cleanupStaged()
			return stagedPDF{}, newError(ErrorCodeCanceled, "continuity bundle operation canceled")
		}
		n, readErr := srcFile.Read(buf)
		if n > 0 {
			if total+int64(n) > storage.MaxBundlePDFBytes {
				cleanupStaged()
				return stagedPDF{}, newError(ErrorCodeLimitExceeded, "embedded PDF exceeds maximum size limit")
			}
			_, _ = hasher.Write(buf[:n])
			if dstFile != nil {
				if _, werr := dstFile.Write(buf[:n]); werr != nil {
					cleanupStaged()
					return stagedPDF{}, classifyError(werr, "failed to write staged embedded PDF")
				}
			}
			total += int64(n)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			cleanupStaged()
			return stagedPDF{}, newError(ErrorCodeInvalidInput, "failed to read embedded document file")
		}
	}

	if total <= 0 {
		cleanupStaged()
		return stagedPDF{}, newError(ErrorCodeInvalidInput, "embedded document file is empty")
	}

	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(gotSHA), []byte(doc.SHA256)) != 1 {
		cleanupStaged()
		return stagedPDF{}, newError(ErrorCodeInvalidInput, "embedded document sha256 does not match recorded digest")
	}

	if dstFile != nil {
		if err := dstFile.Sync(); err != nil {
			cleanupStaged()
			return stagedPDF{}, classifyError(err, "failed to sync staged embedded PDF")
		}
		if err := dstFile.Close(); err != nil {
			dstFile = nil
			cleanupStaged()
			return stagedPDF{}, classifyError(err, "failed to close staged embedded PDF")
		}
		dstFile = nil
	}

	return stagedPDF{
		stagedPath: stagedPath,
		byteLength: total,
		sha256:     gotSHA,
	}, nil
}
