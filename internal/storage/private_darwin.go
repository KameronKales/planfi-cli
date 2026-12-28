//go:build darwin

package storage

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	darwinAttrBitMapCount   uint16 = 5
	darwinKauthFilesecMagic uint32 = 0x012cc16d
	darwinKauthFilesecNoACL uint32 = ^uint32(0)
	darwinKauthACLNoInherit uint32 = 1 << 17
	darwinKauthUIDNone      uint32 = ^uint32(0) - 100
	darwinKauthGIDNone      uint32 = ^uint32(0) - 100
	darwinKauthFilesecSize0        = 44
	darwinMaxAttrBufSize           = 1 << 20
)

var darwinKauthNullGUID = [16]byte{
	0xab, 0xcd, 0xef, 0xab, 0xcd, 0xef, 0xab, 0xcd,
	0xef, 0xab, 0xcd, 0xef, 0x00, 0x00, 0x00, 0x00,
}

type darwinKauthFilesec struct {
	magic         uint32
	owner         [16]byte
	group         [16]byte
	aclEntryCount uint32
	aclFlags      uint32
}

func newDarwinFilesecNoInherit() darwinKauthFilesec {
	return darwinKauthFilesec{
		magic:         darwinKauthFilesecMagic,
		owner:         darwinKauthNullGUID,
		group:         darwinKauthNullGUID,
		aclEntryCount: 0,
		aclFlags:      darwinKauthACLNoInherit,
	}
}

func newDarwinFilesecNoACL() darwinKauthFilesec {
	return darwinKauthFilesec{
		magic:         darwinKauthFilesecMagic,
		owner:         darwinKauthNullGUID,
		group:         darwinKauthNullGUID,
		aclEntryCount: darwinKauthFilesecNoACL,
		aclFlags:      0,
	}
}

// createPrivateStagingDir creates a unique sibling directory using Darwin's
// mkdir_extended with KAUTH_ACL_NO_INHERIT so inheritable parent ACLs are never
// applied at creation time, then removes the empty ACL container and sets exact
// 0700 mode via chmod_extended.
func createPrivateStagingDir(parentDir, pattern string) (string, error) {
	fsec := newDarwinFilesecNoInherit()
	for attempt := 0; attempt < 1000; attempt++ {
		name, err := formatRandomStagingName(pattern)
		if err != nil {
			return "", err
		}
		candidate := filepath.Join(parentDir, name)
		pathBytes, err := unix.BytePtrFromString(candidate)
		if err != nil {
			return "", err
		}
		_, _, errno := syscall.Syscall6(
			unix.SYS_MKDIR_EXTENDED,
			uintptr(unsafe.Pointer(pathBytes)),
			uintptr(darwinKauthUIDNone),
			uintptr(darwinKauthGIDNone),
			uintptr(0700),
			uintptr(unsafe.Pointer(&fsec)),
			0,
		)
		runtime.KeepAlive(pathBytes)
		runtime.KeepAlive(&fsec)
		if errno == unix.EEXIST {
			continue
		}
		if errno != 0 {
			if errors.Is(errno, unix.ENOTSUP) || errors.Is(errno, unix.EOPNOTSUPP) ||
				errors.Is(errno, unix.ENOSYS) || errors.Is(errno, unix.EINVAL) {
				return "", fmt.Errorf("create private staging directory: %w: %w", ErrPrivatePublishUnavailable, errno)
			}
			return "", errno
		}
		// Immediately replace the empty KAUTH_ACL_NO_INHERIT container with
		// KAUTH_FILESEC_NOACL and exact 0700 mode so no ACL remains attached.
		if err := clearDarwinACLPath(candidate, "staging", 0700); err != nil {
			_ = removePrivateTree(candidate)
			return "", err
		}
		return candidate, nil
	}
	return "", errors.New("exhausted unique staging directory attempts")
}

// createPrivateStagingFile creates an exclusive file using Darwin's
// open_extended with KAUTH_ACL_NO_INHERIT so inheritable parent ACLs are never
// applied at creation time, then strips the empty ACL container via
// fchmod_extended and sets exact 0600 mode.
func createPrivateStagingFile(stageDir, name string) (*os.File, error) {
	fullPath := filepath.Join(stageDir, name)
	pathBytes, err := unix.BytePtrFromString(fullPath)
	if err != nil {
		return nil, err
	}
	fsec := newDarwinFilesecNoInherit()
	flags := unix.O_CREAT | unix.O_EXCL | unix.O_RDWR | unix.O_CLOEXEC
	fd, _, errno := syscall.Syscall6(
		unix.SYS_OPEN_EXTENDED,
		uintptr(unsafe.Pointer(pathBytes)),
		uintptr(flags),
		uintptr(darwinKauthUIDNone),
		uintptr(darwinKauthGIDNone),
		uintptr(0600),
		uintptr(unsafe.Pointer(&fsec)),
	)
	runtime.KeepAlive(pathBytes)
	runtime.KeepAlive(&fsec)
	if errno != 0 {
		if errors.Is(errno, unix.ENOTSUP) || errors.Is(errno, unix.EOPNOTSUPP) ||
			errors.Is(errno, unix.ENOSYS) || errors.Is(errno, unix.EINVAL) {
			return nil, fmt.Errorf("create private staging file: %w: %w", ErrPrivatePublishUnavailable, errno)
		}
		return nil, errno
	}
	file := os.NewFile(fd, fullPath)
	if err := clearDarwinACLFD(int(file.Fd()), "staging", 0600); err != nil {
		_ = file.Close()
		_ = os.Remove(fullPath)
		return nil, err
	}
	return file, nil
}

func protectPrivateFileFDPlatform(file *os.File, label string) error {
	fd := int(file.Fd())
	if err := clearDarwinACLFD(fd, label, 0600); err != nil {
		return err
	}
	return verifyDarwinNoACLFD(fd, label)
}

func protectPrivatePathPlatform(path, label string, mode uint32) error {
	if err := clearDarwinACLPath(path, label, mode); err != nil {
		return err
	}
	return verifyDarwinNoACLPath(path, label)
}

func verifyPrivateAccessPlatform(path, label string) error {
	return verifyDarwinNoACLPath(path, label)
}

func clearDarwinACLPath(path, label string, mode uint32) error {
	pathBytes, err := unix.BytePtrFromString(path)
	if err != nil {
		return fmt.Errorf("%s permissions: %w: %w", label, ErrPrivatePublishUnavailable, err)
	}
	fsec := newDarwinFilesecNoACL()
	_, _, errno := syscall.Syscall6(
		unix.SYS_CHMOD_EXTENDED,
		uintptr(unsafe.Pointer(pathBytes)),
		uintptr(darwinKauthUIDNone),
		uintptr(darwinKauthGIDNone),
		uintptr(mode),
		uintptr(unsafe.Pointer(&fsec)),
		0,
	)
	runtime.KeepAlive(pathBytes)
	runtime.KeepAlive(&fsec)
	if errno != 0 {
		return fmt.Errorf("%s destination does not enforce private ACLs: %w: %w", label, ErrPrivatePublishUnavailable, errno)
	}
	return nil
}

func clearDarwinACLFD(fd int, label string, mode uint32) error {
	fsec := newDarwinFilesecNoACL()
	_, _, errno := syscall.Syscall6(
		unix.SYS_FCHMOD_EXTENDED,
		uintptr(fd),
		uintptr(darwinKauthUIDNone),
		uintptr(darwinKauthGIDNone),
		uintptr(mode),
		uintptr(unsafe.Pointer(&fsec)),
		0,
	)
	runtime.KeepAlive(&fsec)
	if errno != 0 {
		return fmt.Errorf("%s destination does not enforce private ACLs: %w: %w", label, ErrPrivatePublishUnavailable, errno)
	}
	return nil
}

func verifyDarwinNoACLPath(path, label string) error {
	pathBytes, err := unix.BytePtrFromString(path)
	if err != nil {
		return fmt.Errorf("%s ACL verification: %w: %w", label, ErrPrivatePublishUnavailable, err)
	}
	attrList := unix.Attrlist{
		Bitmapcount: darwinAttrBitMapCount,
		Commonattr:  unix.ATTR_CMN_RETURNED_ATTRS | unix.ATTR_CMN_EXTENDED_SECURITY,
	}
	options := uint32(unix.FSOPT_NOFOLLOW | unix.FSOPT_REPORT_FULLSIZE)

	buf := make([]byte, 512)
	for attempt := 0; attempt < 2; attempt++ {
		_, _, errno := syscall.Syscall6(
			unix.SYS_GETATTRLIST,
			uintptr(unsafe.Pointer(pathBytes)),
			uintptr(unsafe.Pointer(&attrList)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			uintptr(options),
			0,
		)
		runtime.KeepAlive(pathBytes)
		runtime.KeepAlive(&attrList)
		runtime.KeepAlive(buf)
		if errno != 0 {
			return fmt.Errorf("%s ACL verification unavailable: %w: %w", label, ErrPrivatePublishUnavailable, errno)
		}
		if len(buf) < 24 {
			return fmt.Errorf("%s ACL verification truncated: %w", label, ErrPrivatePublishUnavailable)
		}
		totalLen := binary.LittleEndian.Uint32(buf[0:4])
		if totalLen > uint32(len(buf)) {
			if totalLen > darwinMaxAttrBufSize {
				return fmt.Errorf("%s extended security attribute exceeds maximum inspection size: %w", label, ErrPrivatePublishUnavailable)
			}
			buf = make([]byte, totalLen)
			continue
		}
		return inspectDarwinExtendedSecurityAttr(buf[:totalLen], label)
	}
	return fmt.Errorf("%s ACL verification failed to stabilize buffer size: %w", label, ErrPrivatePublishUnavailable)
}

func verifyDarwinNoACLFD(fd int, label string) error {
	attrList := unix.Attrlist{
		Bitmapcount: darwinAttrBitMapCount,
		Commonattr:  unix.ATTR_CMN_RETURNED_ATTRS | unix.ATTR_CMN_EXTENDED_SECURITY,
	}
	options := uint32(unix.FSOPT_REPORT_FULLSIZE)

	buf := make([]byte, 512)
	for attempt := 0; attempt < 2; attempt++ {
		_, _, errno := syscall.Syscall6(
			unix.SYS_FGETATTRLIST,
			uintptr(fd),
			uintptr(unsafe.Pointer(&attrList)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			uintptr(options),
			0,
		)
		runtime.KeepAlive(&attrList)
		runtime.KeepAlive(buf)
		if errno != 0 {
			return fmt.Errorf("%s ACL verification unavailable: %w: %w", label, ErrPrivatePublishUnavailable, errno)
		}
		if len(buf) < 24 {
			return fmt.Errorf("%s ACL verification truncated: %w", label, ErrPrivatePublishUnavailable)
		}
		totalLen := binary.LittleEndian.Uint32(buf[0:4])
		if totalLen > uint32(len(buf)) {
			if totalLen > darwinMaxAttrBufSize {
				return fmt.Errorf("%s extended security attribute exceeds maximum inspection size: %w", label, ErrPrivatePublishUnavailable)
			}
			buf = make([]byte, totalLen)
			continue
		}
		return inspectDarwinExtendedSecurityAttr(buf[:totalLen], label)
	}
	return fmt.Errorf("%s ACL verification failed to stabilize buffer size: %w", label, ErrPrivatePublishUnavailable)
}

func inspectDarwinExtendedSecurityAttr(buf []byte, label string) error {
	if len(buf) < 24 {
		return fmt.Errorf("%s extended security response too short: %w", label, ErrPrivatePublishUnavailable)
	}
	returnedCommon := binary.LittleEndian.Uint32(buf[4:8])
	if returnedCommon&unix.ATTR_CMN_EXTENDED_SECURITY == 0 {
		// No extended security attribute exists on this object.
		return nil
	}
	const refOffset = 24
	if len(buf) < refOffset+8 {
		return fmt.Errorf("%s extended security attrreference truncated: %w", label, ErrPrivatePublishUnavailable)
	}
	dataOffset := int32(binary.LittleEndian.Uint32(buf[refOffset : refOffset+4]))
	dataLen := binary.LittleEndian.Uint32(buf[refOffset+4 : refOffset+8])
	if dataLen == 0 {
		return nil
	}
	start := refOffset + int(dataOffset)
	if start < refOffset+8 || dataLen < darwinKauthFilesecSize0 || start+int(dataLen) > len(buf) {
		return fmt.Errorf("%s extended security payload out of bounds: %w", label, ErrPrivatePublishUnavailable)
	}
	payload := buf[start : start+int(dataLen)]
	magic := binary.LittleEndian.Uint32(payload[0:4])
	if magic != darwinKauthFilesecMagic {
		return fmt.Errorf("%s extended security magic mismatch: %w", label, ErrPrivatePublishUnavailable)
	}
	entryCount := binary.LittleEndian.Uint32(payload[36:40])
	if entryCount != darwinKauthFilesecNoACL {
		return fmt.Errorf("%s destination carries an extended ACL (%d entries): %w", label, entryCount, ErrPrivatePublishUnavailable)
	}
	return nil
}
