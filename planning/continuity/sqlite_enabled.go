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

	sqliteVerify, err := storage.Verify(ctx, stagedSQLitePath)
	if err != nil {
		return "", classifyBundleIntegrityError(err, "SQLite household database failed verification")
	}

	if err := verifySQLiteSnapshotParity(ctx, workDir, snapBytes, portableSQLitePath, stagedSQLitePath, sqliteVerify.SchemaVersion); err != nil {
		return "", err
	}
	return SQLiteCheckVerified, nil
}

func verifySQLiteSnapshotParity(
	ctx context.Context,
	workDir string,
	origSnapBytes []byte,
	portableSQLitePath string,
	stagedSQLitePath string,
	sqliteSchemaVersion int,
) error {
	origSnap, err := decodeCanonicalSnapshot(origSnapBytes)
	if err != nil {
		return err
	}
	origHasStart := snapshotHasRecords(origSnap, "start")

	if sqliteSchemaVersion < storage.Version {
		if sqliteSchemaVersion == origSnap.SchemaVersion {
			var nativeBuf bytes.Buffer
			if _, err := storage.ExportSnapshot(ctx, stagedSQLitePath, &nativeBuf); err != nil {
				return classifyBundleIntegrityError(err, "failed to export native SQLite database snapshot")
			}
			defer clear(nativeBuf.Bytes())
			nativeSnap, err := decodeCanonicalSnapshot(nativeBuf.Bytes())
			if err != nil {
				return err
			}
			if err := compareCanonicalSnapshots(origSnap, nativeSnap, false, true); err != nil {
				return err
			}
		}

		// Upgrade a private disposable copy so stagedSQLitePath remains untouched
		// and byte-identical to its manifest digest.
		upgradedPath, err := copySQLiteToPrivateWorkFile(ctx, workDir, stagedSQLitePath, "sqlite-upgraded.sqlite")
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

		if origSnap.SchemaVersion < 13 {
			st, err := storage.OpenStore(ctx, portableSQLitePath)
			if err != nil {
				return classifyBundleIntegrityError(err, "failed to open portable verification database")
			}
			backfillErr := storage.BackfillRevisions(ctx, st)
			closeErr := st.Close()
			if backfillErr != nil {
				return classifyBundleIntegrityError(backfillErr, "failed to backfill legacy portable snapshot revisions")
			}
			if closeErr != nil {
				return classifyError(closeErr, "failed to close portable verification database")
			}
			if _, err := storage.Verify(ctx, portableSQLitePath); err != nil {
				return classifyBundleIntegrityError(err, "portable household snapshot failed post-backfill verification")
			}
		}

		if sqliteSchemaVersion == 0 || sqliteSchemaVersion >= 8 || sqliteSchemaVersion != origSnap.SchemaVersion {
			portableSnap, err := exportCanonicalSQLiteSnapshot(ctx, portableSQLitePath)
			if err != nil {
				return err
			}
			upgradedSnap, err := exportCanonicalSQLiteSnapshot(ctx, upgradedPath)
			if err != nil {
				return err
			}
			return compareCanonicalSnapshots(portableSnap, upgradedSnap, !origHasStart, false)
		}
		return nil
	}

	portableSnap, err := exportCanonicalSQLiteSnapshot(ctx, portableSQLitePath)
	if err != nil {
		return err
	}
	sqliteSnap, err := exportCanonicalSQLiteSnapshot(ctx, stagedSQLitePath)
	if err != nil {
		return err
	}
	return compareCanonicalSnapshots(portableSnap, sqliteSnap, !origHasStart, false)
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
