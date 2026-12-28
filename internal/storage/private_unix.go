//go:build !windows

package storage

import (
	"fmt"
	"os"
)

// The file is created empty with mode 0600. Verify that the target filesystem
// honors exact owner-only 0600 permissions (and no extended ACLs on platforms
// that support them) before asking SQLite or callers to write household data.
func protectPrivateFile(file *os.File, label string) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s destination is not a regular file", label)
	}
	if info.Mode().Perm() != 0600 {
		if err := file.Chmod(0600); err != nil {
			return fmt.Errorf("%s destination does not enforce private file permissions: %w: %w", label, ErrPrivatePublishUnavailable, err)
		}
		info, err = file.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s destination is not a regular file", label)
		}
		if info.Mode().Perm() != 0600 {
			return fmt.Errorf("%s destination does not enforce private file permissions: %w", label, ErrPrivatePublishUnavailable)
		}
	}
	if err := protectPrivateFileFDPlatform(file, label); err != nil {
		return err
	}
	// Re-verify exact mode after platform ACL sanitization.
	info, err = file.Stat()
	if err != nil {
		return err
	}
	if info.Mode().Perm() != 0600 {
		return fmt.Errorf("%s destination does not enforce private file permissions: %w", label, ErrPrivatePublishUnavailable)
	}
	return nil
}

// protectPrivateFilePath verifies that path is a regular non-symlink file with
// exact owner-only 0600 permissions (and no extended ACLs on platforms that
// support them), tightening if needed and failing closed with
// ErrPrivatePublishUnavailable when the filesystem refuses.
func protectPrivateFilePath(path, label string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("%s destination is not a regular file", label)
	}
	if info.Mode().Perm() != 0600 {
		if err := os.Chmod(path, 0600); err != nil {
			return fmt.Errorf("%s destination does not enforce private file permissions: %w: %w", label, ErrPrivatePublishUnavailable, err)
		}
	}
	if err := protectPrivatePathPlatform(path, label, 0600); err != nil {
		return err
	}
	info, err = os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("%s destination is not a regular file", label)
	}
	if info.Mode().Perm() != 0600 {
		return fmt.Errorf("%s destination does not enforce private file permissions: %w", label, ErrPrivatePublishUnavailable)
	}
	return nil
}

// protectPrivateDir verifies that path is a non-symlink directory with exact
// owner-only 0700 permissions (and no extended ACLs on platforms that support
// them), tightening if needed and failing closed with
// ErrPrivatePublishUnavailable when the filesystem refuses.
func protectPrivateDir(path, label string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%s destination is not a directory", label)
	}
	if info.Mode().Perm() != 0700 {
		if err := os.Chmod(path, 0700); err != nil {
			return fmt.Errorf("%s destination does not enforce private directory permissions: %w: %w", label, ErrPrivatePublishUnavailable, err)
		}
	}
	if err := protectPrivatePathPlatform(path, label, 0700); err != nil {
		return err
	}
	info, err = os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%s destination is not a directory", label)
	}
	if info.Mode().Perm() != 0700 {
		return fmt.Errorf("%s destination does not enforce private directory permissions: %w", label, ErrPrivatePublishUnavailable)
	}
	return nil
}

func isReparsePoint(string) (bool, error) {
	return false, nil
}

func makeEntryRemovable(path string, isDir bool) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	if isDir {
		_ = os.Chmod(path, 0700)
	} else {
		_ = os.Chmod(path, 0600)
	}
}

func verifyPrivateFileAccess(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("expected regular file, got mode %v", info.Mode())
	}
	if info.Mode().Perm() != 0600 {
		return fmt.Errorf("file mode = %04o, want 0600", info.Mode().Perm())
	}
	return verifyPrivateAccessPlatform(path, "file")
}

func verifyPrivateDirAccess(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("expected directory, got mode %v", info.Mode())
	}
	if info.Mode().Perm() != 0700 {
		return fmt.Errorf("directory mode = %04o, want 0700", info.Mode().Perm())
	}
	return verifyPrivateAccessPlatform(path, "directory")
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
