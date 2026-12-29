package continuity

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/storage"
)

// Verify authenticates a FamilyContinuityBundle/v1 file through EOF, validates
// its PLFIBND1 discriminator, bounds, restricted USTAR archive, manifest, and
// member SHA-256 digests, restores household-snapshot.json into a fresh private
// disposable store for canonical storage.Verify, and (on SQLite-enabled builds
// when household.sqlite is present) independently verifies household.sqlite and
// checks logical SQLite-vs-snapshot parity.
//
// Verify never opens PLANFI_DB or any default household database, never opens
// any referenced document URI, and never mutates the caller's passphrase slice.
func Verify(ctx context.Context, file string, passphrase []byte) (Receipt, error) {
	return verifyOrExtract(ctx, file, "", false, passphrase)
}

// Extract performs full Verify validation on file and atomically publishes the
// verified bundle directory to newDir with owner-only permissions/ACLs and
// no-replace semantics only after all cryptographic, archive, manifest,
// restore, and parity checks pass.
//
// On any error or context cancellation, newDir is never created or modified and
// all private staging directories are removed before returning.
func Extract(ctx context.Context, file, newDir string, passphrase []byte) (Receipt, error) {
	return verifyOrExtract(ctx, file, newDir, true, passphrase)
}

func verifyOrExtract(ctx context.Context, file, newDir string, extract bool, passphrase []byte) (Receipt, error) {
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

	if strings.TrimSpace(file) == "" {
		return Receipt{}, newError(ErrorCodeInvalidInput, "bundle file path is required")
	}
	if storage.Scheme(file) != "" {
		return Receipt{}, newError(ErrorCodeInvalidInput, "bundle file must be a local filesystem path")
	}
	fileAbs, err := filepath.Abs(file)
	if err != nil {
		return Receipt{}, newError(ErrorCodeInvalidInput, "invalid bundle file path")
	}

	var destAbs string
	if extract {
		if strings.TrimSpace(newDir) == "" {
			return Receipt{}, newError(ErrorCodeInvalidInput, "extraction destination directory is required")
		}
		if storage.Scheme(newDir) != "" {
			return Receipt{}, newError(ErrorCodeInvalidInput, "extraction destination must be a local filesystem path")
		}
		destAbs, err = filepath.Abs(newDir)
		if err != nil {
			return Receipt{}, newError(ErrorCodeInvalidInput, "invalid extraction destination directory")
		}
		// Fast preflight existence check; atomic no-replace is still enforced by
		// storage.PublishPrivateDir.
		if _, lstatErr := os.Lstat(destAbs); lstatErr == nil {
			return Receipt{}, newError(ErrorCodeAlreadyExists, "destination already exists")
		} else if !errors.Is(lstatErr, os.ErrNotExist) {
			return Receipt{}, classifyError(lstatErr, "failed to inspect extraction destination")
		}
	}

	preInfo, err := os.Stat(fileAbs)
	if err != nil {
		return Receipt{}, classifyError(err, "failed to inspect continuity bundle file")
	}
	if !preInfo.Mode().IsRegular() {
		return Receipt{}, newError(ErrorCodeInvalidInput, "bundle path must be a regular file")
	}

	bundleFile, err := openBundleFileNonBlocking(fileAbs)
	if err != nil {
		return Receipt{}, classifyError(err, "failed to open continuity bundle file")
	}
	defer bundleFile.Close()

	fileInfo, err := bundleFile.Stat()
	if err != nil {
		return Receipt{}, classifyError(err, "failed to inspect continuity bundle file")
	}
	if !fileInfo.Mode().IsRegular() {
		return Receipt{}, newError(ErrorCodeInvalidInput, "bundle path must be a regular file")
	}
	if extract && fileInfo.Size() > 0 {
		if err := storage.PreflightDiskSpace(ctx, destAbs, uint64(fileInfo.Size())); err != nil {
			return Receipt{}, classifyError(err, "insufficient available disk space for continuity bundle extraction")
		}
	}

	var (
		workDir        string
		cleanupWork    = func() error { return nil }
		publishDir     string
		cleanupPublish = func() error { return nil }
		published      bool
	)
	defer func() {
		_ = cleanupWork()
		if !published {
			_ = cleanupPublish()
		}
	}()

	ensureWorkDir := func() (string, error) {
		if workDir != "" {
			return workDir, nil
		}
		anchor := filepath.Join(os.TempDir(), "planfi-verify")
		if extract {
			anchor = destAbs
		}
		dir, cleanup, err := storage.CreatePrivateStagingDir(ctx, anchor, ".planfi-verify-")
		if err != nil {
			return "", classifyError(err, "failed to create private verification staging directory")
		}
		workDir = dir
		cleanupWork = cleanup
		return workDir, nil
	}

	ensurePublishDir := func() (string, error) {
		if publishDir != "" {
			return publishDir, nil
		}
		dir, cleanup, err := storage.CreatePrivateStagingDir(ctx, destAbs, ".planfi-extract-")
		if err != nil {
			return "", classifyError(err, "failed to create private extraction staging directory")
		}
		publishDir = dir
		cleanupPublish = cleanup
		return publishDir, nil
	}

	var (
		snapshotBytes    []byte
		stagedSQLitePath string
	)
	defer func() {
		clear(snapshotBytes)
	}()

	manifest, manifestRaw, err := storage.DecryptAndReadBundle(
		ctx,
		bundleFile,
		passCopy,
		bundleManifestOpts(),
		func(art storage.BundleArtifact, body io.Reader) error {
			if err := ctx.Err(); err != nil {
				return newError(ErrorCodeCanceled, "continuity bundle operation canceled")
			}

			if extract {
				pubDir, err := ensurePublishDir()
				if err != nil {
					return err
				}
				var snapBuf *boundedBuffer
				reader := body
				if art.Kind == storage.BundleArtifactKindSnapshot {
					snapBuf = &boundedBuffer{limit: storage.MaxBundleSnapshotBytes}
					reader = io.TeeReader(body, snapBuf)
				}
				dstPath, err := stageExtractedMember(ctx, pubDir, art.Path, reader)
				if err != nil {
					if snapBuf != nil {
						clear(snapBuf.buf.Bytes())
					}
					return err
				}
				if snapBuf != nil {
					snapshotBytes = snapBuf.buf.Bytes()
				}
				if art.Kind == storage.BundleArtifactKindSQLite {
					stagedSQLitePath = dstPath
				}
				return nil
			}

			// Verify-only path: never writes HTML or embedded PDFs to disk.
			switch art.Kind {
			case storage.BundleArtifactKindSnapshot:
				snapBuf := &boundedBuffer{limit: storage.MaxBundleSnapshotBytes}
				if err := copyBoundedCleared(ctx, snapBuf, body); err != nil {
					clear(snapBuf.buf.Bytes())
					return err
				}
				snapshotBytes = snapBuf.buf.Bytes()
			case storage.BundleArtifactKindSQLite:
				if !sqliteEnabled {
					// On -tags planfi_nosqlite builds, DecryptAndReadBundle still
					// drains and SHA-256 verifies household.sqlite without staging it.
					return nil
				}
				wDir, err := ensureWorkDir()
				if err != nil {
					return err
				}
				dstPath, err := stageExtractedMember(ctx, wDir, storage.BundleSQLitePath, body)
				if err != nil {
					return err
				}
				stagedSQLitePath = dstPath
			}
			return nil
		},
	)
	if err != nil {
		return Receipt{}, classifyError(err, "failed to decrypt and verify continuity bundle")
	}
	defer clear(manifestRaw)

	if len(snapshotBytes) == 0 {
		return Receipt{}, newError(ErrorCodeInvalidBundle, "continuity bundle is missing portable household snapshot")
	}

	sqliteCheck, err := verifyBundleDatabases(ctx, ensureWorkDir, snapshotBytes, stagedSQLitePath, manifest.SQLiteIncluded)
	if err != nil {
		return Receipt{}, err
	}

	if extract {
		pubDir, err := ensurePublishDir()
		if err != nil {
			return Receipt{}, err
		}
		if err := writePrivateStagedBytes(ctx, pubDir, storage.BundleManifestPath, manifestRaw); err != nil {
			return Receipt{}, err
		}
		if err := ctx.Err(); err != nil {
			return Receipt{}, newError(ErrorCodeCanceled, "continuity bundle operation canceled")
		}
		if err := storage.PublishPrivateDir(ctx, pubDir, destAbs); err != nil {
			return Receipt{}, classifyError(err, "failed to publish extracted continuity bundle directory")
		}
		published = true
	}

	return Receipt{
		Format:          FormatV1,
		AsOf:            manifest.AsOf,
		Encrypted:       true,
		PortableRestore: PortableRestoreVerified,
		SQLiteCheck:     sqliteCheck,
	}, nil
}

func stageExtractedMember(ctx context.Context, rootDir, archivePath string, r io.Reader) (string, error) {
	parts := strings.Split(archivePath, "/")
	if len(parts) == 0 {
		return "", newError(ErrorCodeInvalidBundle, "archive member path is empty")
	}
	parentDir := rootDir
	if len(parts) > 1 {
		for _, dirSeg := range parts[:len(parts)-1] {
			parentDir = filepath.Join(parentDir, dirSeg)
			if err := os.MkdirAll(parentDir, 0o700); err != nil {
				return "", classifyError(err, "failed to create private extraction subdirectory")
			}
		}
	}
	name := parts[len(parts)-1]
	dstFile, err := storage.CreatePrivateStagingFile(ctx, parentDir, name)
	if err != nil {
		return "", classifyError(err, "failed to create private staged bundle member")
	}
	dstPath := filepath.Join(parentDir, name)
	closed := false
	defer func() {
		if !closed {
			_ = dstFile.Close()
		}
	}()

	if err := copyBoundedCleared(ctx, dstFile, r); err != nil {
		return "", err
	}
	if err := dstFile.Sync(); err != nil {
		return "", classifyError(err, "failed to sync staged bundle member")
	}
	if err := dstFile.Close(); err != nil {
		closed = true
		return "", classifyError(err, "failed to close staged bundle member")
	}
	closed = true
	return dstPath, nil
}

func writePrivateStagedBytes(ctx context.Context, dir, name string, data []byte) error {
	f, err := storage.CreatePrivateStagingFile(ctx, dir, name)
	if err != nil {
		return classifyError(err, "failed to create staged bundle manifest")
	}
	closed := false
	defer func() {
		if !closed {
			_ = f.Close()
		}
	}()
	if _, err := f.Write(data); err != nil {
		return classifyError(err, "failed to write staged bundle manifest")
	}
	if err := f.Sync(); err != nil {
		return classifyError(err, "failed to sync staged bundle manifest")
	}
	if err := f.Close(); err != nil {
		closed = true
		return classifyError(err, "failed to close staged bundle manifest")
	}
	closed = true
	return nil
}

func copyBoundedCleared(ctx context.Context, dst io.Writer, src io.Reader) error {
	buf := make([]byte, 32*1024)
	defer clear(buf)
	for {
		if err := ctx.Err(); err != nil {
			return newError(ErrorCodeCanceled, "continuity bundle operation canceled")
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return classifyError(werr, "failed to write staged bundle member")
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return classifyError(readErr, "failed to read continuity bundle member")
		}
	}
}

func classifyBundleIntegrityError(err error, msg string) error {
	if err == nil {
		return nil
	}
	var ce *Error
	if errors.As(err, &ce) && ce != nil && ce.Code.IsValid() {
		return ce
	}
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return newError(ErrorCodeCanceled, "continuity bundle operation canceled")
	case errors.Is(err, storage.ErrBundleIncompatibleVersion),
		errors.Is(err, storage.ErrUnsupportedSchemaVersion),
		strings.Contains(err.Error(), "unsupported snapshot schema version"),
		strings.Contains(err.Error(), "unsupported database identity"):
		return newError(ErrorCodeIncompatibleVersion, "incompatible continuity bundle or schema version")
	case errors.Is(err, storage.ErrBundleLimitExceeded):
		return newError(ErrorCodeLimitExceeded, "continuity bundle size or member limit exceeded")
	case errors.Is(err, storage.ErrPrivatePublishUnavailable):
		return newError(ErrorCodePrivatePublishUnavailable, "target filesystem does not support private atomic no-replace publication")
	case errors.Is(err, storage.ErrInsufficientDiskSpace):
		return newError(ErrorCodeCommandFailed, "insufficient available disk space for continuity bundle")
	default:
		if msg == "" {
			msg = "continuity bundle failed integrity validation"
		}
		return newError(ErrorCodeInvalidBundle, msg)
	}
}
