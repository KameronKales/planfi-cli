//go:build !windows

package storage

import (
	"fmt"
	"os"
)

// The file is created empty with mode 0600. Check that the target filesystem
// honors it before asking SQLite to write any household data.
func protectBackup(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("backup destination does not enforce private file permissions")
	}
	return nil
}
