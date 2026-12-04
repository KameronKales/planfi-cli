//go:build planfi_nosqlite

package cli_test

import "testing"

func requireSQLite(t testing.TB) {
	t.Helper()
	t.Skip("requires SQLite build")
}
