package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var canonicalMigrationFilenameRE = regexp.MustCompile(`^\d{3}\.sql$`)

func validateMigrationSequence(dir string, registered []string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read migration directory %q: %w", dir, err)
	}

	var sqlNames []string
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".sql") {
			continue
		}
		if entry.IsDir() {
			return fmt.Errorf("SQLite migration entry %q is a directory, want canonical NNN.sql file", name)
		}
		if !canonicalMigrationFilenameRE.MatchString(name) {
			return fmt.Errorf("non-canonical SQLite migration filename %q: must strictly match ^\\d{3}\\.sql$", name)
		}
		sqlNames = append(sqlNames, name)
	}

	if len(sqlNames) == 0 {
		return fmt.Errorf("no SQLite migration .sql files found in %q", dir)
	}

	versions := make([]int, 0, len(sqlNames))
	for _, name := range sqlNames {
		v, err := strconv.Atoi(name[:3])
		if err != nil {
			return fmt.Errorf("parse SQLite migration version from %q: %w", name, err)
		}
		versions = append(versions, v)
	}
	slices.Sort(versions)

	for i, v := range versions {
		want := i + 1
		if i > 0 && v == versions[i-1] {
			return fmt.Errorf("duplicate SQLite migration version %03d.sql", v)
		}
		if v != want {
			if i == 0 {
				return fmt.Errorf("SQLite migration sequence must start at 001.sql, found %03d.sql", v)
			}
			return fmt.Errorf("SQLite migration sequence gap: expected %03d.sql, found %03d.sql", want, v)
		}
	}

	if len(registered) != len(versions) {
		return fmt.Errorf("registered migrations count (%d) does not match sequential .sql files on disk (%d)", len(registered), len(versions))
	}

	for i := range versions {
		name := fmt.Sprintf("%03d.sql", i+1)
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return fmt.Errorf("read SQLite migration %s: %w", name, err)
		}
		if strings.TrimSpace(string(raw)) == "" {
			return fmt.Errorf("SQLite migration %s is empty or whitespace-only", name)
		}
		if registered[i] != string(raw) {
			return fmt.Errorf("migrations[%d] does not match %s on disk (check //go:embed schemaV%d and migrations ordering in internal/storage/db.go)", i, name, i+1)
		}
	}

	return nil
}

func writeTestMigrationFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write fixture %s: %v", name, err)
		}
	}
}

func TestSQLiteMigrationSequenceUniquenessAndMonotonicity(t *testing.T) {
	if Version != len(migrations) {
		t.Fatalf("storage.Version = %d, want len(migrations) = %d", Version, len(migrations))
	}
	if err := validateMigrationSequence(".", migrations[:]); err != nil {
		t.Fatalf("live SQLite migration sequence invalid: %v", err)
	}

	const (
		sql1 = "CREATE TABLE t1 (id TEXT PRIMARY KEY);\n"
		sql2 = "CREATE TABLE t2 (id TEXT PRIMARY KEY);\n"
		sql3 = "CREATE TABLE t3 (id TEXT PRIMARY KEY);\n"
	)

	t.Run("valid_monotonic_fixture", func(t *testing.T) {
		dir := t.TempDir()
		writeTestMigrationFiles(t, dir, map[string]string{
			"001.sql": sql1,
			"002.sql": sql2,
		})
		if err := validateMigrationSequence(dir, []string{sql1, sql2}); err != nil {
			t.Fatalf("expected clean monotonic fixture to pass, got: %v", err)
		}
	})

	t.Run("numbering_gap", func(t *testing.T) {
		dir := t.TempDir()
		writeTestMigrationFiles(t, dir, map[string]string{
			"001.sql": sql1,
			"003.sql": sql3,
		})
		err := validateMigrationSequence(dir, []string{sql1, sql3})
		if err == nil {
			t.Fatalf("expected error for migration numbering gap, got nil")
		}
		if !strings.Contains(err.Error(), "gap") || !strings.Contains(err.Error(), "002.sql") {
			t.Fatalf("expected descriptive gap error mentioning 002.sql, got: %v", err)
		}
	})

	t.Run("non_canonical_colliding_filename", func(t *testing.T) {
		dir := t.TempDir()
		writeTestMigrationFiles(t, dir, map[string]string{
			"001.sql":     sql1,
			"002.sql":     sql2,
			"002_alt.sql": sql3,
		})
		err := validateMigrationSequence(dir, []string{sql1, sql2, sql3})
		if err == nil {
			t.Fatalf("expected error for colliding filename 002_alt.sql, got nil")
		}
		if !strings.Contains(err.Error(), "002_alt.sql") {
			t.Fatalf("expected error mentioning 002_alt.sql, got: %v", err)
		}
	})

	t.Run("non_padded_filename", func(t *testing.T) {
		dir := t.TempDir()
		writeTestMigrationFiles(t, dir, map[string]string{
			"001.sql": sql1,
			"2.sql":   sql2,
		})
		err := validateMigrationSequence(dir, []string{sql1, sql2})
		if err == nil {
			t.Fatalf("expected error for non-padded filename 2.sql, got nil")
		}
		if !strings.Contains(err.Error(), "2.sql") {
			t.Fatalf("expected error mentioning 2.sql, got: %v", err)
		}
	})

	t.Run("unregistered_sql_file", func(t *testing.T) {
		dir := t.TempDir()
		writeTestMigrationFiles(t, dir, map[string]string{
			"001.sql": sql1,
			"002.sql": sql2,
		})
		err := validateMigrationSequence(dir, []string{sql1})
		if err == nil {
			t.Fatalf("expected error for unregistered .sql file on disk, got nil")
		}
		if !strings.Contains(err.Error(), "registered migrations count") {
			t.Fatalf("expected count mismatch error, got: %v", err)
		}
	})

	t.Run("duplicate_registered_entry", func(t *testing.T) {
		dir := t.TempDir()
		writeTestMigrationFiles(t, dir, map[string]string{
			"001.sql": sql1,
			"002.sql": sql2,
		})
		err := validateMigrationSequence(dir, []string{sql1, sql1})
		if err == nil {
			t.Fatalf("expected error for duplicate registered entry [sql1, sql1], got nil")
		}
		if !strings.Contains(err.Error(), "migrations[1]") || !strings.Contains(err.Error(), "002.sql") {
			t.Fatalf("expected mismatch error for migrations[1] / 002.sql, got: %v", err)
		}
	})

	t.Run("swapped_registered_entries", func(t *testing.T) {
		dir := t.TempDir()
		writeTestMigrationFiles(t, dir, map[string]string{
			"001.sql": sql1,
			"002.sql": sql2,
		})
		err := validateMigrationSequence(dir, []string{sql2, sql1})
		if err == nil {
			t.Fatalf("expected error for swapped registered entries [sql2, sql1], got nil")
		}
		if !strings.Contains(err.Error(), "migrations[0]") || !strings.Contains(err.Error(), "001.sql") {
			t.Fatalf("expected mismatch error for migrations[0] / 001.sql, got: %v", err)
		}
	})

	t.Run("whitespace_only_sql_file", func(t *testing.T) {
		dir := t.TempDir()
		const blank = "  \n\t\n"
		writeTestMigrationFiles(t, dir, map[string]string{
			"001.sql": blank,
			"002.sql": sql2,
		})
		err := validateMigrationSequence(dir, []string{blank, sql2})
		if err == nil {
			t.Fatalf("expected error for whitespace-only 001.sql, got nil")
		}
		if !strings.Contains(err.Error(), "001.sql") || !strings.Contains(err.Error(), "empty") {
			t.Fatalf("expected empty migration error for 001.sql, got: %v", err)
		}
	})

	t.Run("starts_at_zero", func(t *testing.T) {
		dir := t.TempDir()
		writeTestMigrationFiles(t, dir, map[string]string{
			"000.sql": sql1,
			"001.sql": sql2,
		})
		err := validateMigrationSequence(dir, []string{sql1, sql2})
		if err == nil {
			t.Fatalf("expected error for sequence starting at 000.sql, got nil")
		}
		if !strings.Contains(err.Error(), "001.sql") {
			t.Fatalf("expected error requiring start at 001.sql, got: %v", err)
		}
	})

	t.Run("empty_directory", func(t *testing.T) {
		dir := t.TempDir()
		err := validateMigrationSequence(dir, nil)
		if err == nil {
			t.Fatalf("expected error for empty migration directory, got nil")
		}
	})
}
