//go:build planfi_nosqlite

package planning_test

import "testing"

func requireSQLite(t testing.TB) {
	t.Helper()
	t.Skip("requires SQLite build")
}
