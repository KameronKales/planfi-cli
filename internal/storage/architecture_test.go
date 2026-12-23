package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var canonicalMigrationFileRe = regexp.MustCompile(`^(\d{3})\.sql$`)

// validateMigrationSequence enforces strict 3-digit monotonic migration naming
// (001.sql..NNN.sql), non-empty SQL contents, and 1:1 byte parity between
// on-disk migration files and the registered migrations slice.
func validateMigrationSequence(dir string, registered []string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read migration directory %q: %w", dir, err)
	}

	type sqlFile struct {
		num  int
		name string
	}
	var found []sqlFile
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".sql") {
			continue
		}
		m := canonicalMigrationFileRe.FindStringSubmatch(name)
		if len(m) != 2 {
			return fmt.Errorf("non-canonical SQL migration filename %q (expected NNN.sql, e.g. 024.sql)", name)
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= 0 {
			return fmt.Errorf("invalid migration number in %q", name)
		}
		found = append(found, sqlFile{num: n, name: name})
	}
	if len(found) == 0 {
		return fmt.Errorf("no NNN.sql migration files found in %q", dir)
	}

	sort.Slice(found, func(i, j int) bool {
		if found[i].num != found[j].num {
			return found[i].num < found[j].num
		}
		return found[i].name < found[j].name
	})

	for i, f := range found {
		want := i + 1
		if f.num != want {
			return fmt.Errorf("migration sequence gap or duplicate at index %d: got %s (version %d), expected %03d.sql", i, f.name, f.num, want)
		}
	}

	if len(registered) != len(found) {
		return fmt.Errorf("registered migrations count (%d) does not match on-disk NNN.sql count (%d)", len(registered), len(found))
	}

	for i, f := range found {
		raw, err := os.ReadFile(filepath.Join(dir, f.name))
		if err != nil {
			return fmt.Errorf("read %s: %w", f.name, err)
		}
		if strings.TrimSpace(string(raw)) == "" {
			return fmt.Errorf("migration %s is empty", f.name)
		}
		if registered[i] != string(raw) {
			return fmt.Errorf("registered migrations[%d] does not match %s byte-for-byte", i, f.name)
		}
	}
	return nil
}

func TestSQLiteMigrationSequenceUniquenessAndMonotonicity(t *testing.T) {
	if Version != len(migrations) {
		t.Fatalf("storage.Version = %d, want len(migrations) = %d", Version, len(migrations))
	}
	if err := validateMigrationSequence(".", migrations[:]); err != nil {
		t.Fatalf("repository migration sequence invalid: %v", err)
	}

	t.Run("valid_monotonic_fixture", func(t *testing.T) {
		dir := t.TempDir()
		sql1 := "CREATE TABLE t1 (id TEXT PRIMARY KEY);\n"
		sql2 := "CREATE TABLE t2 (id TEXT PRIMARY KEY);\n"
		if err := os.WriteFile(filepath.Join(dir, "001.sql"), []byte(sql1), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "002.sql"), []byte(sql2), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := validateMigrationSequence(dir, []string{sql1, sql2}); err != nil {
			t.Fatalf("expected valid fixture to pass, got: %v", err)
		}
	})

	t.Run("negative_numbering_gap", func(t *testing.T) {
		dir := t.TempDir()
		sql1 := "CREATE TABLE t1 (id TEXT PRIMARY KEY);\n"
		sql3 := "CREATE TABLE t3 (id TEXT PRIMARY KEY);\n"
		_ = os.WriteFile(filepath.Join(dir, "001.sql"), []byte(sql1), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "003.sql"), []byte(sql3), 0o600)
		if err := validateMigrationSequence(dir, []string{sql1, sql3}); err == nil {
			t.Fatalf("expected error on numbering gap (001.sql, 003.sql), got nil")
		}
	})

	t.Run("negative_colliding_non_canonical_filename", func(t *testing.T) {
		dir := t.TempDir()
		sql1 := "CREATE TABLE t1 (id TEXT PRIMARY KEY);\n"
		sql2 := "CREATE TABLE t2 (id TEXT PRIMARY KEY);\n"
		_ = os.WriteFile(filepath.Join(dir, "001.sql"), []byte(sql1), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "002.sql"), []byte(sql2), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "002_alt.sql"), []byte(sql2), 0o600)
		if err := validateMigrationSequence(dir, []string{sql1, sql2}); err == nil {
			t.Fatalf("expected error on colliding filename 002_alt.sql, got nil")
		}
	})

	t.Run("negative_unregistered_sql_file", func(t *testing.T) {
		dir := t.TempDir()
		sql1 := "CREATE TABLE t1 (id TEXT PRIMARY KEY);\n"
		sql2 := "CREATE TABLE t2 (id TEXT PRIMARY KEY);\n"
		_ = os.WriteFile(filepath.Join(dir, "001.sql"), []byte(sql1), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "002.sql"), []byte(sql2), 0o600)
		if err := validateMigrationSequence(dir, []string{sql1}); err == nil {
			t.Fatalf("expected error when 002.sql is not registered, got nil")
		}
	})

	t.Run("negative_duplicate_registered_entry", func(t *testing.T) {
		dir := t.TempDir()
		sql1 := "CREATE TABLE t1 (id TEXT PRIMARY KEY);\n"
		sql2 := "CREATE TABLE t2 (id TEXT PRIMARY KEY);\n"
		_ = os.WriteFile(filepath.Join(dir, "001.sql"), []byte(sql1), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "002.sql"), []byte(sql2), 0o600)
		if err := validateMigrationSequence(dir, []string{sql1, sql1}); err == nil {
			t.Fatalf("expected error when registered slice duplicates sql1, got nil")
		}
	})

	t.Run("negative_empty_sql_file", func(t *testing.T) {
		dir := t.TempDir()
		sql1 := "   \n\t\n"
		_ = os.WriteFile(filepath.Join(dir, "001.sql"), []byte(sql1), 0o600)
		if err := validateMigrationSequence(dir, []string{sql1}); err == nil {
			t.Fatalf("expected error on whitespace-only migration file, got nil")
		}
	})
}
