//go:build planfi_nosqlite

package continuity

import "context"

const sqliteEnabled = false

func captureSQLiteFrozenCopy(_ context.Context, _, _ string) (sqliteArtifact, error) {
	return sqliteArtifact{}, newError(ErrorCodeInvalidInput, "SQLite household sources are unsupported in this build")
}

func buildSQLiteFromSnapshot(_ context.Context, _ string, _ []byte) (sqliteArtifact, error) {
	return sqliteArtifact{
		included: false,
		check:    SQLiteCheckOmitted,
	}, nil
}

func verifyBundleDatabases(
	ctx context.Context,
	_ func() (string, error),
	snapBytes []byte,
	_ string,
	sqliteIncluded bool,
) (SQLiteCheckStatus, error) {
	if err := verifyPortableSnapshotInMemory(ctx, snapBytes); err != nil {
		return "", err
	}
	if sqliteIncluded {
		return SQLiteCheckUnsupported, nil
	}
	return SQLiteCheckOmitted, nil
}
