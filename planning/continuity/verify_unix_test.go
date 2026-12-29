//go:build !windows

package continuity

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestContinuityBundleNamedPipeRejectedWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "bundle.fifo")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("syscall.Mkfifo: %v", err)
	}
	fifoSymlink := filepath.Join(dir, "bundle-link.fifo")
	if err := os.Symlink(fifoPath, fifoSymlink); err != nil {
		t.Fatalf("os.Symlink: %v", err)
	}

	pass := []byte("named-pipe-test-passphrase")

	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "direct_fifo", path: fifoPath},
		{name: "symlink_to_fifo", path: fifoSymlink},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runBounded := func(opName string, fn func(context.Context) error) error {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
				defer cancel()

				done := make(chan error, 1)
				go func() {
					done <- fn(ctx)
				}()

				select {
				case err := <-done:
					return err
				case <-time.After(500 * time.Millisecond):
					// Unblock a hung reader if a regression occurs so the goroutine exits cleanly.
					go func() {
						if w, err := os.OpenFile(fifoPath, os.O_WRONLY, 0); err == nil {
							_ = w.Close()
						}
					}()
					t.Fatalf("%s blocked on named pipe without a writer past 500ms (100ms context deadline ignored)", opName)
					return nil
				}
			}

			verErr := runBounded("Verify", func(ctx context.Context) error {
				_, err := Verify(ctx, tc.path, pass)
				return err
			})
			if CodeOf(verErr) != ErrorCodeInvalidInput {
				t.Fatalf("Verify(%s) error = %v (code=%q), want %q", tc.name, verErr, CodeOf(verErr), ErrorCodeInvalidInput)
			}

			destDir := filepath.Join(dir, "extract-"+tc.name)
			extErr := runBounded("Extract", func(ctx context.Context) error {
				_, err := Extract(ctx, tc.path, destDir, pass)
				return err
			})
			if CodeOf(extErr) != ErrorCodeInvalidInput {
				t.Fatalf("Extract(%s) error = %v (code=%q), want %q", tc.name, extErr, CodeOf(extErr), ErrorCodeInvalidInput)
			}
			if _, statErr := os.Lstat(destDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("Extract(%s) created destination on named pipe: statErr=%v", tc.name, statErr)
			}
		})
	}
}
