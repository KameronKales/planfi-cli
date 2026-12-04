//go:build !planfi_nosqlite

package planning

import "testing"

func requireSQLite(testing.TB) {}
