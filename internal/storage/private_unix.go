//go:build !windows

package storage

import (
	"fmt"
	"os"
)

// The file is created empty with mode 0600. Verify that the target filesystem
// honors owner-only permissions (attempting chmod 0600 if permissive) before
// asking SQLite or callers to write any household data.
func protectPrivateFile(file *os.File, label string) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0077 != 0 {
		if err := file.Chmod(0600); err != nil {
			return fmt.Errorf("%s destination does not enforce private file permissions: %w", label, err)
		}
		info, err = file.Stat()
		if err != nil {
			return err
		}
		if info.Mode().Perm()&0077 != 0 {
			return fmt.Errorf("%s destination does not enforce private file permissions", label)
		}
	}
	return nil
}

func protectBackup(file *os.File) error {
	return protectPrivateFile(file, "backup")
}

// Best-effort tightening of SQLite WAL and SHM sidecars to owner-only 0600.
func tightenSidecars(absolute string) {
	for _, suffix := range []string{"-wal", "-shm"} {
		path := absolute + suffix
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if info.Mode().Perm()&0077 != 0 {
			_ = os.Chmod(path, 0600)
		}
	}
}
