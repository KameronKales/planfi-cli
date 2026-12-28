//go:build !linux && !darwin && !windows

package storage

import (
	"errors"
	"fmt"
	"os"
	"runtime"
)

func supportsAtomicDirPublish() bool { return false }

func publishPrivateDirAtomic(string, string) error {
	return fmt.Errorf("atomic no-replace directory publication unsupported on %s: %w", runtime.GOOS, ErrPrivatePublishUnavailable)
}

func classifyLinkError(err error, destAbs string) error {
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("publish private file: %w", ErrAlreadyExists)
	}
	if _, lstatErr := os.Lstat(destAbs); lstatErr == nil {
		return fmt.Errorf("publish private file: %w", ErrAlreadyExists)
	}
	if errors.Is(err, errors.ErrUnsupported) {
		return fmt.Errorf("publish private file: %w: %w", ErrPrivatePublishUnavailable, err)
	}
	return fmt.Errorf("publish private file: %w", err)
}

func syncDir(string) error {
	return nil
}

func availableDiskSpace(string) (uint64, bool, error) {
	return 0, false, nil
}
