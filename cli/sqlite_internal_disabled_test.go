//go:build planfi_nosqlite

package cli

import "testing"

func requireSQLite(t testing.TB) {
	t.Helper()
	t.Skip("requires SQLite build")
}
