//go:build planfi_nosqlite

package continuity

import (
	"database/sql"
	"testing"
)

func openRawSQLiteForTest(t *testing.T, _ string) *sql.DB {
	t.Helper()
	t.Skip("requires SQLite build")
	return nil
}

func createLegacyBudgetSQLiteV0(t *testing.T, _ int64, _ string) string {
	t.Helper()
	t.Skip("requires SQLite build")
	return ""
}

func readSQLiteUserVersion(t *testing.T, _ string) int {
	t.Helper()
	t.Skip("requires SQLite build")
	return 0
}
