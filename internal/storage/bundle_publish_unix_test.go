//go:build !windows

package storage

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestContinuityBundlePublish_UnixUmask(t *testing.T) {
	ctx := context.Background()

	for _, mask := range []int{0277, 0000} {
		t.Run("umask_"+maskName(mask), func(t *testing.T) {
			parent := t.TempDir()
			dest := filepath.Join(parent, "umask.plfibnd")

			prev := unix.Umask(mask)
			t.Cleanup(func() { unix.Umask(prev) })

			stageDir, cleanup, err := CreatePrivateStagingDir(ctx, dest, ".planfi-umask-")
			if err != nil {
				t.Fatalf("CreatePrivateStagingDir under umask %04o failed: %v", mask, err)
			}
			defer func() { _ = cleanup() }()

			if err := verifyPrivateDirAccess(stageDir); err != nil {
				t.Fatalf("staging dir mode under umask %04o invalid: %v", mask, err)
			}

			f, err := CreatePrivateStagingFile(ctx, stageDir, "bundle.plfibnd")
			if err != nil {
				t.Fatalf("CreatePrivateStagingFile under umask %04o failed: %v", mask, err)
			}
			stagedPath := f.Name()
			if _, err := f.WriteString("first-write"); err != nil {
				_ = f.Close()
				t.Fatalf("write staging file under umask %04o: %v", mask, err)
			}
			if err := f.Close(); err != nil {
				t.Fatalf("close staging file under umask %04o: %v", mask, err)
			}

			if err := verifyPrivateFileAccess(stagedPath); err != nil {
				t.Fatalf("staging file mode under umask %04o invalid: %v", mask, err)
			}

			// Reopening the closed staging file for writing must succeed
			// (requires exact 0600, not 0400 under umask 0277).
			reopened, err := os.OpenFile(stagedPath, os.O_RDWR|os.O_APPEND, 0)
			if err != nil {
				t.Fatalf("reopen staging file O_RDWR under umask %04o failed: %v", mask, err)
			}
			if _, err := reopened.WriteString("-reopened"); err != nil {
				_ = reopened.Close()
				t.Fatalf("write reopened staging file under umask %04o: %v", mask, err)
			}
			if err := reopened.Close(); err != nil {
				t.Fatalf("close reopened staging file under umask %04o: %v", mask, err)
			}

			if err := PublishPrivateFile(ctx, stagedPath, dest); err != nil {
				t.Fatalf("PublishPrivateFile under umask %04o failed: %v", mask, err)
			}
			if err := verifyPrivateFileAccess(dest); err != nil {
				t.Fatalf("published file mode under umask %04o invalid: %v", mask, err)
			}
			got, err := os.ReadFile(dest)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != "first-write-reopened" {
				t.Fatalf("published content = %q, want %q", got, "first-write-reopened")
			}
		})
	}
}

func maskName(mask int) string {
	switch mask {
	case 0277:
		return "0277"
	case 0000:
		return "0000"
	default:
		return "custom"
	}
}
