//go:build !planfi_nosqlite

package storage

import _ "modernc.org/sqlite"

const sqliteEnabled = true
