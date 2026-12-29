//go:build !windows

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestReadBackupPassphraseRejectsNamedPipeWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "passphrase.fifo")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("syscall.Mkfifo: %v", err)
	}
	fifoLink := filepath.Join(dir, "passphrase-link.fifo")
	if err := os.Symlink(fifoPath, fifoLink); err != nil {
		t.Fatalf("os.Symlink: %v", err)
	}

	unblockFIFO := func() {
		go func() {
			if w, err := os.OpenFile(fifoPath, os.O_WRONLY, 0); err == nil {
				_ = w.Close()
			}
		}()
	}

	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "direct_fifo", path: fifoPath},
		{name: "symlink_to_fifo", path: fifoLink},
	} {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan error, 1)
			go func() {
				_, err := ReadBackupPassphrase(PassphraseOptions{HasFile: true, File: tc.path}, nil)
				done <- err
			}()

			select {
			case err := <-done:
				if !errors.Is(err, ErrPassphraseChannel) {
					t.Fatalf("ReadBackupPassphrase(%s) err = %v, want ErrPassphraseChannel", tc.name, err)
				}
			case <-time.After(500 * time.Millisecond):
				unblockFIFO()
				t.Fatalf("ReadBackupPassphrase(%s) blocked on FIFO with no writer past 500ms", tc.name)
			}

			// Verify openPassphraseFileNonBlocking itself never blocks on a FIFO even
			// if a regular file were swapped for a FIFO after pre-open stat (TOCTOU).
			openDone := make(chan error, 1)
			go func() {
				f, err := openPassphraseFileNonBlocking(tc.path)
				if err != nil {
					openDone <- err
					return
				}
				defer f.Close()
				info, statErr := f.Stat()
				if statErr != nil {
					openDone <- statErr
					return
				}
				if info.Mode().IsRegular() {
					openDone <- errors.New("FIFO unexpectedly reported as regular file")
					return
				}
				openDone <- nil
			}()

			select {
			case err := <-openDone:
				if err != nil {
					t.Fatalf("openPassphraseFileNonBlocking(%s): %v", tc.name, err)
				}
			case <-time.After(500 * time.Millisecond):
				unblockFIFO()
				t.Fatalf("openPassphraseFileNonBlocking(%s) blocked on FIFO with no writer past 500ms", tc.name)
			}
		})
	}
}
