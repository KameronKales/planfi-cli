//go:build windows

package storage

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func supportsAtomicDirPublish() bool { return true }

func publishPrivateDirAtomic(srcAbs, destAbs string) error {
	srcInfo, err := os.Lstat(srcAbs)
	if err != nil {
		return fmt.Errorf("publish private directory: %w", err)
	}
	ensureFileIdentityLoaded(srcInfo)

	if err := verifyProtectedDACL(srcAbs, "publish", true); err != nil {
		return err
	}
	fromPtr, err := windows.UTF16PtrFromString(srcAbs)
	if err != nil {
		return fmt.Errorf("publish private directory: %w", err)
	}
	toPtr, err := windows.UTF16PtrFromString(destAbs)
	if err != nil {
		return fmt.Errorf("publish private directory: %w", err)
	}
	// Pass flags=0 strictly: never set MOVEFILE_REPLACE_EXISTING or MOVEFILE_COPY_ALLOWED.
	if err := windows.MoveFileEx(fromPtr, toPtr, 0); err != nil {
		return classifyWindowsDirPublishError(err, destAbs)
	}
	// Verify the published directory retained its protected owner-only DACL
	// after the move; fail closed if the target filesystem stripped it, rolling
	// back only if destAbs still refers to our moved directory.
	if err := verifyProtectedDACL(destAbs, "publish", true); err != nil {
		if rbErr := rollbackPublishedDir(destAbs, srcInfo); rbErr != nil {
			return errors.Join(err, rbErr)
		}
		return err
	}
	return nil
}

func classifyWindowsDirPublishError(err error, destAbs string) error {
	if errors.Is(err, os.ErrExist) ||
		errors.Is(err, windows.ERROR_ALREADY_EXISTS) ||
		errors.Is(err, windows.ERROR_FILE_EXISTS) {
		return fmt.Errorf("publish private directory: %w", ErrAlreadyExists)
	}
	if _, lstatErr := os.Lstat(destAbs); lstatErr == nil {
		return fmt.Errorf("publish private directory: %w", ErrAlreadyExists)
	}
	if errors.Is(err, windows.ERROR_NOT_SUPPORTED) ||
		errors.Is(err, windows.ERROR_INVALID_FUNCTION) ||
		errors.Is(err, windows.ERROR_NOT_SAME_DEVICE) ||
		errors.Is(err, windows.ERROR_CALL_NOT_IMPLEMENTED) {
		return fmt.Errorf("publish private directory: %w: %w", ErrPrivatePublishUnavailable, err)
	}
	return fmt.Errorf("publish private directory: %w", err)
}

func classifyLinkError(err error, destAbs string) error {
	if errors.Is(err, os.ErrExist) ||
		errors.Is(err, windows.ERROR_ALREADY_EXISTS) ||
		errors.Is(err, windows.ERROR_FILE_EXISTS) {
		return fmt.Errorf("publish private file: %w", ErrAlreadyExists)
	}
	if _, lstatErr := os.Lstat(destAbs); lstatErr == nil {
		return fmt.Errorf("publish private file: %w", ErrAlreadyExists)
	}
	if errors.Is(err, windows.ERROR_NOT_SUPPORTED) ||
		errors.Is(err, windows.ERROR_INVALID_FUNCTION) ||
		errors.Is(err, windows.ERROR_NOT_SAME_DEVICE) ||
		errors.Is(err, windows.ERROR_CALL_NOT_IMPLEMENTED) ||
		errors.Is(err, windows.ERROR_TOO_MANY_LINKS) {
		return fmt.Errorf("publish private file: %w: %w", ErrPrivatePublishUnavailable, err)
	}
	return fmt.Errorf("publish private file: %w", err)
}

func syncDir(string) error {
	return nil
}

func availableDiskSpace(dir string) (uint64, bool, error) {
	dirPtr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, false, err
	}
	var freeBytesAvailable, totalBytes, totalFreeBytes uint64
	if err := windows.GetDiskFreeSpaceEx(dirPtr, &freeBytesAvailable, &totalBytes, &totalFreeBytes); err != nil {
		if errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
			return 0, false, nil
		}
		return 0, false, err
	}
	if totalBytes == 0 && freeBytesAvailable == 0 {
		return 0, false, nil
	}
	return freeBytesAvailable, true, nil
}
