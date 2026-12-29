//go:build darwin

package storage

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runDarwinChmodACL(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("/bin/chmod", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("chmod %v failed: %v: %s", args, err, string(out))
	}
}

func darwinLSExtended(t *testing.T, path string) (string, []string) {
	t.Helper()
	cmd := exec.Command("/bin/ls", "-lde", path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ls -lde %s failed: %v: %s", path, err, string(out))
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		t.Fatalf("ls -lde %s produced empty output", path)
	}
	fields := strings.Fields(lines[0])
	if len(fields) == 0 {
		t.Fatalf("ls -lde %s unexpected first line: %q", path, lines[0])
	}
	return fields[0], lines[1:]
}

func assertDarwinNoACLIndependent(t *testing.T, path string) {
	t.Helper()
	modeField, aclLines := darwinLSExtended(t, path)
	if strings.Contains(modeField, "+") || len(aclLines) > 0 {
		t.Fatalf("independent ls -lde check found ACL on %s: mode=%q acl=%q", path, modeField, aclLines)
	}
}

func assertDarwinHasACLIndependent(t *testing.T, path string) {
	t.Helper()
	modeField, aclLines := darwinLSExtended(t, path)
	// macOS ls -lde displays '@' instead of '+' when both extended attributes
	// (such as com.apple.provenance) and an ACL are present on the path.
	if (!strings.Contains(modeField, "+") && !strings.Contains(modeField, "@")) || len(aclLines) == 0 {
		t.Fatalf("expected ACL on %s, got mode=%q acl=%q", path, modeField, aclLines)
	}
}

func TestContinuityBundlePublish_DarwinInheritedACL(t *testing.T) {
	ctx := context.Background()

	parent := filepath.Join(t.TempDir(), "acl-parent")
	if err := os.Mkdir(parent, 0755); err != nil {
		t.Fatal(err)
	}
	// Apply an inheritable non-owner grant to the parent directory.
	runDarwinChmodACL(t, "+a", "everyone allow read,file_inherit,directory_inherit", parent)
	assertDarwinHasACLIndependent(t, parent)

	// Confirm the filesystem actually inherits the non-owner ACL onto a
	// standard os.Mkdir child before exercising our private primitives.
	controlDir := filepath.Join(parent, "control-child")
	if err := os.Mkdir(controlDir, 0700); err != nil {
		t.Fatal(err)
	}
	assertDarwinHasACLIndependent(t, controlDir)
	if err := verifyPrivateDirAccess(controlDir); !errors.Is(err, ErrPrivatePublishUnavailable) {
		t.Fatalf("verifyPrivateDirAccess accepted 0700 dir with inherited ACL: err=%v, want ErrPrivatePublishUnavailable", err)
	}

	controlFile := filepath.Join(parent, "control.bin")
	if err := os.WriteFile(controlFile, []byte("control"), 0600); err != nil {
		t.Fatal(err)
	}
	assertDarwinHasACLIndependent(t, controlFile)
	if err := verifyPrivateFileAccess(controlFile); !errors.Is(err, ErrPrivatePublishUnavailable) {
		t.Fatalf("verifyPrivateFileAccess accepted 0600 file with inherited ACL: err=%v, want ErrPrivatePublishUnavailable", err)
	}

	// Verify createPrivateStagingDir creates the directory without inheriting
	// the parent's non-owner ACL even before protectPrivateDir runs.
	rawStage, err := createPrivateStagingDir(parent, ".planfi-darwin-raw-*")
	if err != nil {
		t.Fatalf("createPrivateStagingDir under ACL parent failed: %v", err)
	}
	t.Cleanup(func() { _ = removePrivateTree(rawStage) })
	assertDarwinNoACLIndependent(t, rawStage)
	if err := verifyPrivateDirAccess(rawStage); err != nil {
		t.Fatalf("raw staging dir failed private access check: %v", err)
	}

	// End-to-end file staging and publication under the inheritable ACL parent.
	destFile := filepath.Join(parent, "bundle.plfibnd")
	stageDir, cleanup, err := CreatePrivateStagingDir(ctx, destFile, ".planfi-darwin-file-")
	if err != nil {
		t.Fatalf("CreatePrivateStagingDir failed: %v", err)
	}
	defer func() { _ = cleanup() }()
	assertDarwinNoACLIndependent(t, stageDir)

	sf, err := CreatePrivateStagingFile(ctx, stageDir, "payload.plfibnd")
	if err != nil {
		t.Fatalf("CreatePrivateStagingFile failed: %v", err)
	}
	stagedPath := sf.Name()
	if _, err := sf.WriteString("darwin-private-file"); err != nil {
		_ = sf.Close()
		t.Fatal(err)
	}
	if err := sf.Close(); err != nil {
		t.Fatal(err)
	}
	assertDarwinNoACLIndependent(t, stagedPath)

	if err := PublishPrivateFile(ctx, stagedPath, destFile); err != nil {
		t.Fatalf("PublishPrivateFile under ACL parent failed: %v", err)
	}
	assertDarwinNoACLIndependent(t, destFile)
	if err := verifyPrivateFileAccess(destFile); err != nil {
		t.Fatalf("published file failed private access check: %v", err)
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}

	// End-to-end directory publication including a child that initially carries
	// an explicit non-owner ACL (must be stripped before publication).
	destDir := filepath.Join(parent, "extracted")
	dirStage, dirCleanup, err := CreatePrivateStagingDir(ctx, destDir, ".planfi-darwin-dir-")
	if err != nil {
		t.Fatalf("CreatePrivateStagingDir(dir) failed: %v", err)
	}
	defer func() { _ = dirCleanup() }()

	nestedDir := filepath.Join(dirStage, "docs")
	if err := os.Mkdir(nestedDir, 0700); err != nil {
		t.Fatal(err)
	}
	nestedFile := filepath.Join(nestedDir, "continuity.html")
	if err := os.WriteFile(nestedFile, []byte("<html>darwin</html>"), 0600); err != nil {
		t.Fatal(err)
	}
	runDarwinChmodACL(t, "+a", "everyone allow read", nestedDir)
	runDarwinChmodACL(t, "+a", "everyone allow read", nestedFile)
	assertDarwinHasACLIndependent(t, nestedDir)
	assertDarwinHasACLIndependent(t, nestedFile)

	if err := PublishPrivateDir(ctx, dirStage, destDir); err != nil {
		t.Fatalf("PublishPrivateDir under ACL parent failed: %v", err)
	}
	assertDarwinNoACLIndependent(t, destDir)
	assertDarwinNoACLIndependent(t, filepath.Join(destDir, "docs"))
	assertDarwinNoACLIndependent(t, filepath.Join(destDir, "docs", "continuity.html"))
	if err := verifyPrivateDirAccess(destDir); err != nil {
		t.Fatalf("published dir access check failed: %v", err)
	}
	if err := verifyPrivateDirAccess(filepath.Join(destDir, "docs")); err != nil {
		t.Fatalf("published nested dir access check failed: %v", err)
	}
	if err := verifyPrivateFileAccess(filepath.Join(destDir, "docs", "continuity.html")); err != nil {
		t.Fatalf("published nested file access check failed: %v", err)
	}
}
