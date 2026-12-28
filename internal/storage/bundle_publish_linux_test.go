//go:build linux

package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestContinuityBundlePublish_LinuxErrorClassification(t *testing.T) {
	ctx := context.Background()

	t.Run("directory renameat2 error classification", func(t *testing.T) {
		for _, code := range []unix.Errno{unix.EEXIST, unix.ENOTEMPTY} {
			if err := classifyLinuxDirPublishError(code); !errors.Is(err, ErrAlreadyExists) {
				t.Fatalf("classifyLinuxDirPublishError(%v) = %v, want ErrAlreadyExists", code, err)
			}
		}
		for _, code := range []unix.Errno{unix.EINVAL, unix.ENOSYS, unix.EOPNOTSUPP, unix.ENOTSUP, unix.EXDEV} {
			if err := classifyLinuxDirPublishError(code); !errors.Is(err, ErrPrivatePublishUnavailable) {
				t.Fatalf("classifyLinuxDirPublishError(%v) = %v, want ErrPrivatePublishUnavailable", code, err)
			}
		}
		if err := classifyLinuxDirPublishError(unix.ENOSPC); errors.Is(err, ErrAlreadyExists) || errors.Is(err, ErrPrivatePublishUnavailable) {
			t.Fatalf("ENOSPC misclassified: %v", err)
		}
	})

	t.Run("file hard-link error classification", func(t *testing.T) {
		parent := t.TempDir()
		missingDest := filepath.Join(parent, "missing.plfibnd")

		if err := classifyLinkError(unix.EEXIST, missingDest); !errors.Is(err, ErrAlreadyExists) {
			t.Fatalf("EEXIST = %v, want ErrAlreadyExists", err)
		}
		for _, code := range []unix.Errno{unix.EOPNOTSUPP, unix.ENOTSUP, unix.ENOSYS, unix.EXDEV, unix.EPERM, unix.EMLINK, unix.EINVAL} {
			if err := classifyLinkError(code, missingDest); !errors.Is(err, ErrPrivatePublishUnavailable) {
				t.Fatalf("classifyLinkError(%v) = %v, want ErrPrivatePublishUnavailable", code, err)
			}
		}
		if err := classifyLinkError(unix.ENOSPC, missingDest); errors.Is(err, ErrAlreadyExists) || errors.Is(err, ErrPrivatePublishUnavailable) {
			t.Fatalf("ENOSPC misclassified: %v", err)
		}

		// Simulated unsupported hard-link fs fails closed through PublishPrivateFile.
		origLink := linkFileFn
		t.Cleanup(func() { linkFileFn = origLink })
		linkFileFn = func(_, _ string) error { return unix.EPERM }

		dest := filepath.Join(parent, "vfat.plfibnd")
		stageDir, cleanup, err := CreatePrivateStagingDir(ctx, dest, ".planfi-vfat-")
		if err != nil {
			t.Fatal(err)
		}
		f, err := CreatePrivateStagingFile(ctx, stageDir, "bundle.plfibnd")
		if err != nil {
			t.Fatal(err)
		}
		stagedPath := f.Name()
		_, _ = f.WriteString("payload")
		_ = f.Close()

		if err := PublishPrivateFile(ctx, stagedPath, dest); !errors.Is(err, ErrPrivatePublishUnavailable) {
			t.Fatalf("PublishPrivateFile(vfat EPERM) = %v, want ErrPrivatePublishUnavailable", err)
		}
		_ = cleanup()
		if _, statErr := os.Lstat(dest); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("destination created on vfat EPERM: %v", statErr)
		}
		assertNoLeftoverStaging(t, parent, ".planfi-vfat-")
	})
}
