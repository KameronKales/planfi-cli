package storage

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// Windows ignores Unix owner-only mode bits. Install a protected ACL on the
// empty file before SQLite writes to it, including when the parent is shared.
func protectPrivateFile(file *os.File, label string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("%s permissions: %w", label, err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;FA;;;SY)")
	if err != nil {
		return fmt.Errorf("%s permissions: %w", label, err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("%s permissions: %w", label, err)
	}
	if err := windows.SetNamedSecurityInfo(file.Name(), windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		return fmt.Errorf("%s permissions: %w", label, err)
	}
	return nil
}

func protectBackup(file *os.File) error {
	return protectPrivateFile(file, "backup")
}

func tightenSidecars(string) {}
