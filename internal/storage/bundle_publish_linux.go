//go:build linux

package storage

import (
	"errors"
	"fmt"
	"math"
	"os"

	"golang.org/x/sys/unix"
)

func supportsAtomicDirPublish() bool { return true }

func publishPrivateDirAtomic(srcAbs, destAbs string) error {
	err := unix.Renameat2(unix.AT_FDCWD, srcAbs, unix.AT_FDCWD, destAbs, unix.RENAME_NOREPLACE)
	if err == nil {
		return nil
	}
	return classifyLinuxDirPublishError(err)
}

func classifyLinuxDirPublishError(err error) error {
	if errors.Is(err, os.ErrExist) || errors.Is(err, unix.EEXIST) || errors.Is(err, unix.ENOTEMPTY) {
		return fmt.Errorf("publish private directory: %w", ErrAlreadyExists)
	}
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) ||
		errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTSUP) ||
		errors.Is(err, unix.EXDEV) {
		return fmt.Errorf("publish private directory: %w: %w", ErrPrivatePublishUnavailable, err)
	}
	return fmt.Errorf("publish private directory: %w", err)
}

func classifyLinkError(err error, destAbs string) error {
	if errors.Is(err, os.ErrExist) || errors.Is(err, unix.EEXIST) {
		return fmt.Errorf("publish private file: %w", ErrAlreadyExists)
	}
	if _, lstatErr := os.Lstat(destAbs); lstatErr == nil {
		return fmt.Errorf("publish private file: %w", ErrAlreadyExists)
	}
	if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTSUP) ||
		errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EXDEV) ||
		errors.Is(err, unix.EPERM) || errors.Is(err, unix.EMLINK) ||
		errors.Is(err, unix.EINVAL) {
		return fmt.Errorf("publish private file: %w: %w", ErrPrivatePublishUnavailable, err)
	}
	return fmt.Errorf("publish private file: %w", err)
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if syncErr != nil {
		if errors.Is(syncErr, unix.EINVAL) || errors.Is(syncErr, unix.EBADF) ||
			errors.Is(syncErr, unix.EOPNOTSUPP) || errors.Is(syncErr, unix.ENOTSUP) ||
			errors.Is(syncErr, unix.EROFS) {
			return closeErr
		}
		return syncErr
	}
	return closeErr
}

func availableDiskSpace(dir string) (uint64, bool, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTSUP) {
			return 0, false, nil
		}
		return 0, false, err
	}
	if st.Blocks == 0 && st.Bavail == 0 {
		return 0, false, nil
	}
	var blockSize uint64
	if st.Frsize > 0 {
		blockSize = uint64(st.Frsize)
	} else if st.Bsize > 0 {
		blockSize = uint64(st.Bsize)
	} else {
		return 0, false, nil
	}
	if st.Bavail > math.MaxUint64/blockSize {
		return math.MaxUint64, true, nil
	}
	return st.Bavail * blockSize, true, nil
}
