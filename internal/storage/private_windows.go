//go:build windows

package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fileAllAccess is the Windows FILE_ALL_ACCESS mask (FA in SDDL):
// STANDARD_RIGHTS_REQUIRED | SYNCHRONIZE | 0x1FF.
const fileAllAccess windows.ACCESS_MASK = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1FF

func currentPrivatePolicySIDs(label string) (*windows.SID, *windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, nil, fmt.Errorf("%s permissions: %w: %w", label, ErrPrivatePublishUnavailable, err)
	}
	systemSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, nil, fmt.Errorf("%s permissions: %w: %w", label, ErrPrivatePublishUnavailable, err)
	}
	return user.User.Sid, systemSID, nil
}

func buildProtectedOwnerSD(label string, isDir bool) (*windows.SECURITY_DESCRIPTOR, error) {
	ownerSID, systemSID, err := currentPrivatePolicySIDs(label)
	if err != nil {
		return nil, err
	}
	inherit := ""
	if isDir {
		inherit = "OICI"
	}
	var sddl string
	if ownerSID.Equals(systemSID) {
		sddl = fmt.Sprintf("D:P(A;%s;FA;;;SY)", inherit)
	} else {
		sddl = fmt.Sprintf("D:P(A;%s;FA;;;%s)(A;%s;FA;;;SY)", inherit, ownerSID.String(), inherit)
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, fmt.Errorf("%s permissions: %w: %w", label, ErrPrivatePublishUnavailable, err)
	}
	return sd, nil
}

// createPrivateStagingDir creates a unique sibling directory with a protected
// owner-only + SYSTEM DACL passed directly in CreateDirectory's
// SECURITY_ATTRIBUTES so the directory never inherits permissive parent ACEs.
func createPrivateStagingDir(parentDir, pattern string) (string, error) {
	sd, err := buildProtectedOwnerSD("staging", true)
	if err != nil {
		return "", err
	}
	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}
	for attempt := 0; attempt < 1000; attempt++ {
		name, err := formatRandomStagingName(pattern)
		if err != nil {
			return "", err
		}
		candidate := filepath.Join(parentDir, name)
		pathPtr, err := windows.UTF16PtrFromString(candidate)
		if err != nil {
			return "", err
		}
		if err := windows.CreateDirectory(pathPtr, &sa); err != nil {
			if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
				continue
			}
			return "", err
		}
		return candidate, nil
	}
	return "", errors.New("exhausted unique staging directory attempts")
}

// createPrivateStagingFile creates an exclusive staging file with a protected
// owner-only + SYSTEM DACL passed directly in CreateFile's SECURITY_ATTRIBUTES.
func createPrivateStagingFile(stageDir, name string) (*os.File, error) {
	sd, err := buildProtectedOwnerSD("staging", false)
	if err != nil {
		return nil, err
	}
	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}
	fullPath := filepath.Join(stageDir, name)
	pathPtr, err := windows.UTF16PtrFromString(fullPath)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(
		pathPtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		&sa,
		windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), fullPath), nil
}

// Windows ignores Unix owner-only mode bits. Install a protected ACL on the
// empty file before SQLite or callers write to it, including when the parent is
// shared, and verify the filesystem enforced the protected DACL.
func protectPrivateFile(file *os.File, label string) error {
	return installProtectedOwnerACL(file.Name(), label, false)
}

func protectPrivateFilePath(path, label string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	reparse, err := isReparsePoint(path)
	if err != nil {
		return err
	}
	if reparse || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("%s destination is not a regular file", label)
	}
	return installProtectedOwnerACL(path, label, false)
}

// protectPrivateDir verifies that path is a real non-reparse directory and
// installs a protected owner-only + SYSTEM DACL with object/container
// inheritance so children do not inherit permissive parent ACEs.
func protectPrivateDir(path, label string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	reparse, err := isReparsePoint(path)
	if err != nil {
		return err
	}
	if reparse || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%s destination is not a directory", label)
	}
	return installProtectedOwnerACL(path, label, true)
}

func installProtectedOwnerACL(path, label string, isDir bool) error {
	sd, err := buildProtectedOwnerSD(label, isDir)
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("%s permissions: %w: %w", label, ErrPrivatePublishUnavailable, err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		return fmt.Errorf("%s permissions: %w: %w", label, ErrPrivatePublishUnavailable, err)
	}
	return verifyProtectedDACL(path, label, isDir)
}

// verifyProtectedDACL inspects the actual DACL control flags and every ACE on
// path, rejecting non-protected DACLs, inherited ACEs, unrelated trustees,
// unexpected ACE types, missing owner/SYSTEM grants, or missing OICI
// inheritance on directories.
func verifyProtectedDACL(path, label string, isDir bool) error {
	ownerSID, systemSID, err := currentPrivatePolicySIDs(label)
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("%s permissions verification: %w: %w", label, ErrPrivatePublishUnavailable, err)
	}
	if sd == nil {
		return fmt.Errorf("%s destination does not enforce a protected owner-only DACL: %w", label, ErrPrivatePublishUnavailable)
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		return fmt.Errorf("%s permissions verification: %w: %w", label, ErrPrivatePublishUnavailable, err)
	}
	if ctrl&windows.SE_DACL_PRESENT == 0 || ctrl&windows.SE_DACL_PROTECTED == 0 || ctrl&windows.SE_DACL_DEFAULTED != 0 {
		return fmt.Errorf("%s destination does not enforce a protected owner-only DACL: %w", label, ErrPrivatePublishUnavailable)
	}
	acl, defaulted, err := sd.DACL()
	if err != nil || acl == nil || defaulted || acl.AceCount == 0 {
		return fmt.Errorf("%s destination does not enforce a protected owner-only DACL: %w", label, ErrPrivatePublishUnavailable)
	}

	expectedFlags := uint8(0)
	if isDir {
		expectedFlags = uint8(windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE)
	}
	var seenOwner, seenSystem bool
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil || ace == nil {
			return fmt.Errorf("%s permissions verification failed reading ACE %d: %w", label, i, ErrPrivatePublishUnavailable)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return fmt.Errorf("%s destination DACL contains unexpected ACE type %d: %w", label, ace.Header.AceType, ErrPrivatePublishUnavailable)
		}
		if ace.Header.AceFlags != expectedFlags {
			return fmt.Errorf("%s destination DACL has unexpected ACE flags 0x%x (want 0x%x): %w", label, ace.Header.AceFlags, expectedFlags, ErrPrivatePublishUnavailable)
		}
		if ace.Mask != fileAllAccess {
			return fmt.Errorf("%s destination DACL has unexpected access mask 0x%x: %w", label, ace.Mask, ErrPrivatePublishUnavailable)
		}
		aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !aceSID.IsValid() {
			return fmt.Errorf("%s destination DACL contains invalid trustee SID: %w", label, ErrPrivatePublishUnavailable)
		}
		switch {
		case aceSID.Equals(ownerSID):
			if seenOwner {
				return fmt.Errorf("%s destination DACL contains duplicate owner ACE: %w", label, ErrPrivatePublishUnavailable)
			}
			seenOwner = true
			if ownerSID.Equals(systemSID) {
				seenSystem = true
			}
		case aceSID.Equals(systemSID):
			if seenSystem {
				return fmt.Errorf("%s destination DACL contains duplicate SYSTEM ACE: %w", label, ErrPrivatePublishUnavailable)
			}
			seenSystem = true
		default:
			return fmt.Errorf("%s destination DACL grants access to unexpected trustee: %w", label, ErrPrivatePublishUnavailable)
		}
	}
	if !seenOwner || !seenSystem {
		return fmt.Errorf("%s destination DACL is missing required owner/SYSTEM policy entries: %w", label, ErrPrivatePublishUnavailable)
	}
	return nil
}

func isReparsePoint(path string) (bool, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return false, err
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

func makeEntryRemovable(path string, _ bool) {
	reparse, err := isReparsePoint(path)
	if err != nil || reparse {
		return
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return
	}
	if attrs&windows.FILE_ATTRIBUTE_READONLY != 0 {
		_ = windows.SetFileAttributes(p, attrs&^windows.FILE_ATTRIBUTE_READONLY)
	}
}

func verifyPrivateFileAccess(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	reparse, err := isReparsePoint(path)
	if err != nil {
		return err
	}
	if reparse || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("expected regular file, got mode %v", info.Mode())
	}
	return verifyProtectedDACL(path, "file", false)
}

func verifyPrivateDirAccess(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	reparse, err := isReparsePoint(path)
	if err != nil {
		return err
	}
	if reparse || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("expected directory, got mode %v", info.Mode())
	}
	return verifyProtectedDACL(path, "directory", true)
}

func protectBackup(file *os.File) error {
	return protectPrivateFile(file, "backup")
}

func tightenSidecars(string) {}
