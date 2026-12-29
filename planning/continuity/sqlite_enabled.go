//go:build !planfi_nosqlite

package continuity

import (
	"bytes"
	"context"
	"os"
	"path/filepath"

	"github.com/KameronKales/planfi-cli/internal/storage"
)

const sqliteEnabled = true

func captureSQLiteFrozenCopy(ctx context.Context, source, stageDir string) (sqliteArtifact, error) {
	frozenPath := filepath.Join(stageDir, storage.BundleSQLitePath)
	if _, err := storage.SnapshotSQLiteToFile(ctx, source, frozenPath); err != nil {
		return sqliteArtifact{}, classifyError(err, "failed to snapshot SQLite household source")
	}
	info, err := os.Stat(frozenPath)
	if err != nil {
		return sqliteArtifact{}, classifyError(err, "failed to inspect frozen SQLite snapshot")
	}
	if info.Size() <= 0 {
		return sqliteArtifact{}, newError(ErrorCodeCommandFailed, "frozen SQLite snapshot is empty")
	}
	if info.Size() > storage.MaxBundleSQLiteBytes {
		return sqliteArtifact{}, newError(ErrorCodeLimitExceeded, "SQLite household snapshot exceeds maximum bundle limit")
	}
	sumHex, size, err := hashFileBounded(ctx, frozenPath, storage.MaxBundleSQLiteBytes)
	if err != nil {
		return sqliteArtifact{}, err
	}
	return sqliteArtifact{
		included:   true,
		filePath:   frozenPath,
		byteLength: size,
		sha256:     sumHex,
		check:      SQLiteCheckVerified,
	}, nil
}

func buildSQLiteFromSnapshot(ctx context.Context, stageDir string, snapBytes []byte) (sqliteArtifact, error) {
	sqlitePath := filepath.Join(stageDir, storage.BundleSQLitePath)
	if _, err := storage.ImportSnapshot(ctx, sqlitePath, bytes.NewReader(snapBytes)); err != nil {
		return sqliteArtifact{}, classifyError(err, "failed to import household snapshot into private SQLite database")
	}
	if _, err := storage.Verify(ctx, sqlitePath); err != nil {
		return sqliteArtifact{}, classifyError(err, "failed to verify imported SQLite database")
	}
	info, err := os.Stat(sqlitePath)
	if err != nil {
		return sqliteArtifact{}, classifyError(err, "failed to inspect imported SQLite database")
	}
	if info.Size() <= 0 {
		return sqliteArtifact{}, newError(ErrorCodeCommandFailed, "imported SQLite database is empty")
	}
	if info.Size() > storage.MaxBundleSQLiteBytes {
		return sqliteArtifact{}, newError(ErrorCodeLimitExceeded, "imported SQLite database exceeds maximum bundle limit")
	}
	sumHex, size, err := hashFileBounded(ctx, sqlitePath, storage.MaxBundleSQLiteBytes)
	if err != nil {
		return sqliteArtifact{}, err
	}
	return sqliteArtifact{
		included:   true,
		filePath:   sqlitePath,
		byteLength: size,
		sha256:     sumHex,
		check:      SQLiteCheckVerified,
	}, nil
}

func verifyBundleDatabases(
	ctx context.Context,
	ensureWorkDir func() (string, error),
	snapBytes []byte,
	stagedSQLitePath string,
	sqliteIncluded bool,
) (SQLiteCheckStatus, error) {
	workDir, err := ensureWorkDir()
	if err != nil {
		return "", err
	}

	portableSQLitePath := filepath.Join(workDir, "portable-verify.sqlite")
	if _, err := storage.ImportSnapshot(ctx, portableSQLitePath, bytes.NewReader(snapBytes)); err != nil {
		return "", classifyBundleIntegrityError(err, "portable household snapshot failed validation")
	}
	if _, err := storage.Verify(ctx, portableSQLitePath); err != nil {
		return "", classifyBundleIntegrityError(err, "portable household snapshot failed verification")
	}

	if !sqliteIncluded {
		return SQLiteCheckOmitted, nil
	}
	if stagedSQLitePath == "" {
		return "", newError(ErrorCodeInvalidBundle, "continuity bundle is missing declared SQLite database")
	}

	// Always run SQLite verification and snapshot export on a disposable work copy
	// inside workDir rather than opening stagedSQLitePath in the publish directory,
	// because even a read-only SQLite connection can materialize -wal/-shm sidecars
	// for a WAL-mode database.
	sqliteWorkPath := stagedSQLitePath
	if filepath.Dir(stagedSQLitePath) != workDir {
		sqliteWorkPath, err = copySQLiteToPrivateWorkFile(ctx, workDir, stagedSQLitePath, "sqlite-verify.sqlite")
		if err != nil {
			return "", err
		}
	}

	sqliteVerify, err := storage.Verify(ctx, sqliteWorkPath)
	if err != nil {
		return "", classifyBundleIntegrityError(err, "SQLite household database failed verification")
	}

	if err := verifySQLiteSnapshotParity(ctx, workDir, snapBytes, portableSQLitePath, sqliteWorkPath, sqliteVerify.SchemaVersion); err != nil {
		return "", err
	}
	return SQLiteCheckVerified, nil
}

func verifySQLiteSnapshotParity(
	ctx context.Context,
	workDir string,
	origSnapBytes []byte,
	portableSQLitePath string,
	sqliteWorkPath string,
	sqliteSchemaVersion int,
) error {
	origSnap, err := decodeCanonicalSnapshot(origSnapBytes)
	if err != nil {
		return err
	}

	// Verify the actual non-SQLite (memory) portable recovery path as well so any
	// key-collapsing or representation loss between portable JSON and SQLite is
	// caught before issuing a verified receipt.
	portableMemSnap, err := verifyAndExportPortableSnapshotInMemory(ctx, origSnapBytes)
	if err != nil {
		return err
	}

	legacyBackfillParity := sqliteSchemaVersion < 13 || origSnap.SchemaVersion < 13
	migratedMode := snapshotParityMode{
		canonicalizeValues:                  true,
		canonicalizeLegacyBackfillEnvelopes: legacyBackfillParity,
	}

	if sqliteSchemaVersion < storage.Version {
		if sqliteSchemaVersion == origSnap.SchemaVersion {
			var nativeBuf bytes.Buffer
			if _, err := storage.ExportSnapshot(ctx, sqliteWorkPath, &nativeBuf); err != nil {
				return classifyBundleIntegrityError(err, "failed to export native SQLite database snapshot")
			}
			defer clear(nativeBuf.Bytes())
			nativeSnap, err := decodeCanonicalSnapshot(nativeBuf.Bytes())
			if err != nil {
				return err
			}
			if err := compareCanonicalSnapshots(origSnap, nativeSnap, true); err != nil {
				return err
			}
		}

		// Upgrade a separate private disposable copy to storage.Version and compare
		// all actual recovery paths (upgraded SQLite, SQLite-imported snapshot, and
		// memory-imported snapshot) at the same schema version without modifying any
		// extracted artifact.
		upgradedPath, err := copySQLiteToPrivateWorkFile(ctx, workDir, sqliteWorkPath, "sqlite-upgraded.sqlite")
		if err != nil {
			return err
		}
		db, err := storage.Open(ctx, upgradedPath)
		if err != nil {
			return classifyBundleIntegrityError(err, "SQLite household database failed migration verification")
		}
		if err := db.Close(); err != nil {
			return classifyError(err, "failed to close upgraded SQLite verification database")
		}
		if _, err := storage.Verify(ctx, upgradedPath); err != nil {
			return classifyBundleIntegrityError(err, "upgraded SQLite household database failed verification")
		}

		portableSnap, err := exportCanonicalSQLiteSnapshot(ctx, portableSQLitePath)
		if err != nil {
			return err
		}
		upgradedSnap, err := exportCanonicalSQLiteSnapshot(ctx, upgradedPath)
		if err != nil {
			return err
		}
		if err := compareCanonicalSnapshotsWithMode(portableSnap, upgradedSnap, migratedMode); err != nil {
			return err
		}
		return compareCanonicalSnapshotsWithMode(portableMemSnap, upgradedSnap, migratedMode)
	}

	portableSnap, err := exportCanonicalSQLiteSnapshot(ctx, portableSQLitePath)
	if err != nil {
		return err
	}
	sqliteSnap, err := exportCanonicalSQLiteSnapshot(ctx, sqliteWorkPath)
	if err != nil {
		return err
	}
	if origSnap.SchemaVersion == storage.Version {
		if err := compareCanonicalSnapshots(origSnap, sqliteSnap, true); err != nil {
			return err
		}
	}
	if err := compareCanonicalSnapshotsWithMode(portableSnap, sqliteSnap, snapshotParityMode{
		canonicalizeValues:                  legacyBackfillParity,
		canonicalizeLegacyBackfillEnvelopes: legacyBackfillParity,
	}); err != nil {
		return err
	}
	return compareCanonicalSnapshotsWithMode(portableMemSnap, sqliteSnap, migratedMode)
}

func exportCanonicalSQLiteSnapshot(ctx context.Context, sqlitePath string) (storage.Snapshot, error) {
	var buf bytes.Buffer
	if _, err := storage.ExportSnapshot(ctx, sqlitePath, &buf); err != nil {
		return storage.Snapshot{}, classifyBundleIntegrityError(err, "failed to export SQLite database snapshot")
	}
	defer clear(buf.Bytes())
	return decodeCanonicalSnapshot(buf.Bytes())
}

func copySQLiteToPrivateWorkFile(ctx context.Context, workDir, srcPath, dstName string) (string, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return "", classifyError(err, "failed to open staged SQLite database")
	}
	defer src.Close()

	dst, err := storage.CreatePrivateStagingFile(ctx, workDir, dstName)
	if err != nil {
		return "", classifyError(err, "failed to create private SQLite upgrade copy")
	}
	dstPath := filepath.Join(workDir, dstName)
	closed := false
	defer func() {
		if !closed {
			_ = dst.Close()
		}
	}()
	if err := copyBoundedCleared(ctx, dst, src); err != nil {
		return "", err
	}
	if err := dst.Sync(); err != nil {
		return "", classifyError(err, "failed to sync private SQLite upgrade copy")
	}
	if err := dst.Close(); err != nil {
		closed = true
		return "", classifyError(err, "failed to close private SQLite upgrade copy")
	}
	closed = true
	return dstPath, nil
}
