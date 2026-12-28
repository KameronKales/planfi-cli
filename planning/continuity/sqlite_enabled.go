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
