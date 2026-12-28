//go:build windows

package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func setWindowsSDDL(t *testing.T, path, sddl string, protected bool) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatalf("SecurityDescriptorFromString(%q): %v", sddl, err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatalf("sd.DACL: %v", err)
	}
	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	if protected {
		info |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	} else {
		info |= windows.UNPROTECTED_DACL_SECURITY_INFORMATION
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, info, nil, nil, acl, nil); err != nil {
		t.Fatalf("SetNamedSecurityInfo(%s): %v", path, err)
	}
}

func assertWindowsDACLIndependent(t *testing.T, path string, isDir bool, ownerSID, systemSID, forbiddenSID *windows.SID) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo(%s): %v", path, err)
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		t.Fatalf("sd.Control(%s): %v", path, err)
	}
	if ctrl&windows.SE_DACL_PRESENT == 0 || ctrl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("independent DACL check: %s missing SE_DACL_PRESENT|SE_DACL_PROTECTED (ctrl=0x%x)", path, ctrl)
	}
	acl, defaulted, err := sd.DACL()
	if err != nil || acl == nil || defaulted || acl.AceCount == 0 {
		t.Fatalf("independent DACL check: %s invalid DACL (err=%v, acl=%v, defaulted=%v)", path, err, acl, defaulted)
	}
	wantFlags := uint8(0)
	if isDir {
		wantFlags = uint8(windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE)
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			t.Fatalf("GetAce(%s, %d): %v", path, i, err)
		}
		aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if forbiddenSID != nil && aceSID.Equals(forbiddenSID) {
			t.Fatalf("independent DACL check: %s grants access to forbidden trustee %s", path, aceSID.String())
		}
		if !aceSID.Equals(ownerSID) && !aceSID.Equals(systemSID) {
			t.Fatalf("independent DACL check: %s grants access to unexpected trustee %s", path, aceSID.String())
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			t.Fatalf("independent DACL check: %s unexpected ACE type %d", path, ace.Header.AceType)
		}
		if ace.Header.AceFlags != wantFlags {
			t.Fatalf("independent DACL check: %s ACE flags = 0x%x, want 0x%x", path, ace.Header.AceFlags, wantFlags)
		}
		if ace.Mask != fileAllAccess {
			t.Fatalf("independent DACL check: %s ACE mask = 0x%x, want 0x%x", path, ace.Mask, fileAllAccess)
		}
	}
}

func TestContinuityBundlePublish_WindowsACLCreationAndVerification(t *testing.T) {
	ctx := context.Background()

	ownerSID, systemSID, err := currentPrivatePolicySIDs("test")
	if err != nil {
		t.Fatal(err)
	}
	everyoneSID, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("staging dir and file are created private at creation time under shared parent with inheritable Everyone grant", func(t *testing.T) {
		parent := filepath.Join(t.TempDir(), "shared-parent")
		if err := os.Mkdir(parent, 0755); err != nil {
			t.Fatal(err)
		}
		sharedParentSDDL := fmt.Sprintf("D:P(A;OICI;FA;;;%s)(A;OICI;FA;;;SY)(A;OICI;FR;;;WD)", ownerSID.String())
		setWindowsSDDL(t, parent, sharedParentSDDL, true)

		// Control: a plain os.Mkdir child inherits Everyone read and MUST fail
		// verifyPrivateDirAccess.
		controlDir := filepath.Join(parent, "control-inherited")
		if err := os.Mkdir(controlDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := verifyPrivateDirAccess(controlDir); !errors.Is(err, ErrPrivatePublishUnavailable) {
			t.Fatalf("verifyPrivateDirAccess accepted inherited Everyone grant on %s: err=%v", controlDir, err)
		}

		// Test createPrivateStagingDir DIRECTLY (before protectPrivateDir) to
		// prove CreateDirectory received the protected SD at creation time.
		rawStage, err := createPrivateStagingDir(parent, ".planfi-win-birth-*")
		if err != nil {
			t.Fatalf("createPrivateStagingDir failed: %v", err)
		}
		t.Cleanup(func() { _ = removePrivateTree(rawStage) })
		assertWindowsDACLIndependent(t, rawStage, true, ownerSID, systemSID, everyoneSID)
		if err := verifyPrivateDirAccess(rawStage); err != nil {
			t.Fatalf("raw staging dir failed verifyPrivateDirAccess: %v", err)
		}

		// Test createPrivateStagingFile DIRECTLY directly inside the shared
		// parent to prove CreateFile also creates with a protected SD at birth.
		rawFile, err := createPrivateStagingFile(parent, "birth-file.bin")
		if err != nil {
			t.Fatalf("createPrivateStagingFile failed: %v", err)
		}
		rawFilePath := rawFile.Name()
		_ = rawFile.Close()
		t.Cleanup(func() { _ = os.Remove(rawFilePath) })
		assertWindowsDACLIndependent(t, rawFilePath, false, ownerSID, systemSID, everyoneSID)
		if err := verifyPrivateFileAccess(rawFilePath); err != nil {
			t.Fatalf("raw staging file failed verifyPrivateFileAccess: %v", err)
		}

		// End-to-end file & directory publication under the shared parent.
		destFile := filepath.Join(parent, "bundle.plfibnd")
		stageDir, cleanup, err := CreatePrivateStagingDir(ctx, destFile, ".planfi-win-file-")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = cleanup() }()
		f, err := CreatePrivateStagingFile(ctx, stageDir, "payload.plfibnd")
		if err != nil {
			t.Fatal(err)
		}
		stagedPath := f.Name()
		_, _ = f.WriteString("win-private-file")
		_ = f.Close()
		if err := PublishPrivateFile(ctx, stagedPath, destFile); err != nil {
			t.Fatalf("PublishPrivateFile failed: %v", err)
		}
		assertWindowsDACLIndependent(t, destFile, false, ownerSID, systemSID, everyoneSID)

		destDir := filepath.Join(parent, "extracted")
		dirStage, dirCleanup, err := CreatePrivateStagingDir(ctx, destDir, ".planfi-win-dir-")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = dirCleanup() }()
		if err := os.WriteFile(filepath.Join(dirStage, "continuity.html"), []byte("<html>win</html>"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := PublishPrivateDir(ctx, dirStage, destDir); err != nil {
			t.Fatalf("PublishPrivateDir failed: %v", err)
		}
		assertWindowsDACLIndependent(t, destDir, true, ownerSID, systemSID, everyoneSID)
		assertWindowsDACLIndependent(t, filepath.Join(destDir, "continuity.html"), false, ownerSID, systemSID, everyoneSID)
	})

	t.Run("negative assertions reject protected DACLs with extra trustee or missing directory inheritance", func(t *testing.T) {
		root := t.TempDir()

		// 1. Protected file DACL with an extra Everyone read grant must fail.
		extraFile := filepath.Join(root, "protected-extra-grant.bin")
		if err := os.WriteFile(extraFile, []byte("secret"), 0600); err != nil {
			t.Fatal(err)
		}
		setWindowsSDDL(t, extraFile, fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FA;;;SY)(A;;FR;;;WD)", ownerSID.String()), true)
		if err := verifyProtectedDACL(extraFile, "file", false); !errors.Is(err, ErrPrivatePublishUnavailable) {
			t.Fatalf("verifyProtectedDACL accepted protected file DACL with extra Everyone grant: err=%v", err)
		}
		if err := verifyPrivateFileAccess(extraFile); !errors.Is(err, ErrPrivatePublishUnavailable) {
			t.Fatalf("verifyPrivateFileAccess accepted protected file DACL with extra Everyone grant: err=%v", err)
		}

		// 2. Protected dir DACL with an extra Everyone read grant must fail.
		extraDir := filepath.Join(root, "protected-extra-grant-dir")
		if err := os.Mkdir(extraDir, 0700); err != nil {
			t.Fatal(err)
		}
		setWindowsSDDL(t, extraDir, fmt.Sprintf("D:P(A;OICI;FA;;;%s)(A;OICI;FA;;;SY)(A;OICI;FR;;;WD)", ownerSID.String()), true)
		if err := verifyProtectedDACL(extraDir, "directory", true); !errors.Is(err, ErrPrivatePublishUnavailable) {
			t.Fatalf("verifyProtectedDACL accepted protected dir DACL with extra Everyone grant: err=%v", err)
		}
		if err := verifyPrivateDirAccess(extraDir); !errors.Is(err, ErrPrivatePublishUnavailable) {
			t.Fatalf("verifyPrivateDirAccess accepted protected dir DACL with extra Everyone grant: err=%v", err)
		}

		// 3. Protected dir DACL missing OICI inheritance flags must fail.
		noInheritDir := filepath.Join(root, "protected-no-oici-dir")
		if err := os.Mkdir(noInheritDir, 0700); err != nil {
			t.Fatal(err)
		}
		setWindowsSDDL(t, noInheritDir, fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FA;;;SY)", ownerSID.String()), true)
		if err := verifyProtectedDACL(noInheritDir, "directory", true); !errors.Is(err, ErrPrivatePublishUnavailable) {
			t.Fatalf("verifyProtectedDACL accepted dir DACL missing OICI inheritance: err=%v", err)
		}
		if err := verifyPrivateDirAccess(noInheritDir); !errors.Is(err, ErrPrivatePublishUnavailable) {
			t.Fatalf("verifyPrivateDirAccess accepted dir DACL missing OICI inheritance: err=%v", err)
		}
	})
}
