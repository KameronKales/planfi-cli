package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func assertNoLeftoverStaging(t *testing.T, parentDir, prefix string) {
	t.Helper()
	entries, err := os.ReadDir(parentDir)
	if err != nil {
		t.Fatalf("read parent dir %s: %v", parentDir, err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			t.Fatalf("leftover private staging entry found: %s", entry.Name())
		}
	}
}

func TestContinuityBundlePublish(t *testing.T) {
	ctx := context.Background()

	t.Run("private staging directory permissions and cleanup", func(t *testing.T) {
		parent := t.TempDir()
		dest := filepath.Join(parent, "family.plfibnd")
		stageDir, cleanup, err := CreatePrivateStagingDir(ctx, dest, ".planfi-bundle-")
		if err != nil {
			t.Fatalf("CreatePrivateStagingDir failed: %v", err)
		}
		if filepath.Dir(stageDir) != parent {
			t.Fatalf("staging dir parent = %s, want %s", filepath.Dir(stageDir), parent)
		}
		if err := verifyPrivateDirAccess(stageDir); err != nil {
			t.Fatalf("staging dir access verification failed: %v", err)
		}

		f, err := CreatePrivateStagingFile(ctx, stageDir, "payload.bin")
		if err != nil {
			t.Fatalf("CreatePrivateStagingFile failed: %v", err)
		}
		filePath := f.Name()
		if _, err := f.WriteString("private-payload"); err != nil {
			t.Fatalf("write staging file: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close staging file: %v", err)
		}
		if err := verifyPrivateFileAccess(filePath); err != nil {
			t.Fatalf("staging file access verification failed: %v", err)
		}

		if err := cleanup(); err != nil {
			t.Fatalf("cleanup failed: %v", err)
		}
		// Cleanup must be idempotent.
		if err := cleanup(); err != nil {
			t.Fatalf("second cleanup failed: %v", err)
		}
		assertNoLeftoverStaging(t, parent, ".planfi-bundle-")
	})

	t.Run("protectPrivateDir tightens permissive directory", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "permissive-dir")
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" {
			if err := os.Chmod(dir, 0755); err != nil {
				t.Fatal(err)
			}
		}
		if err := protectPrivateDir(dir, "bundle"); err != nil {
			t.Fatalf("protectPrivateDir failed: %v", err)
		}
		if err := verifyPrivateDirAccess(dir); err != nil {
			t.Fatalf("verifyPrivateDirAccess after tightening: %v", err)
		}
	})

	t.Run("publish file and directory tighten permissive staged modes", func(t *testing.T) {
		parent := t.TempDir()
		destFile := filepath.Join(parent, "published.plfibnd")
		stageDir, cleanup, err := CreatePrivateStagingDir(ctx, destFile, ".planfi-bundle-")
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()

		stagedFile := filepath.Join(stageDir, "loose.bin")
		if err := os.WriteFile(stagedFile, []byte("bundle-bytes"), 0644); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" {
			if err := os.Chmod(stagedFile, 0644); err != nil {
				t.Fatal(err)
			}
		}
		if err := PublishPrivateFile(ctx, stagedFile, destFile); err != nil {
			t.Fatalf("PublishPrivateFile failed: %v", err)
		}
		if err := cleanup(); err != nil {
			t.Fatal(err)
		}
		if err := verifyPrivateFileAccess(destFile); err != nil {
			t.Fatalf("published file access check failed: %v", err)
		}
		got, err := os.ReadFile(destFile)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "bundle-bytes" {
			t.Fatalf("published file bytes = %q, want %q", got, "bundle-bytes")
		}
		if _, err := os.Lstat(stagedFile); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("staged file still exists after publish: %v", err)
		}
		assertNoLeftoverStaging(t, parent, ".planfi-bundle-")

		// PublishPrivateDir with nested permissive directory and file.
		destDir := filepath.Join(parent, "extracted")
		dirStage, dirCleanup, err := CreatePrivateStagingDir(ctx, destDir, ".planfi-extract-")
		if err != nil {
			t.Fatal(err)
		}
		defer dirCleanup()

		subDir := filepath.Join(dirStage, "documents")
		if err := os.Mkdir(subDir, 0755); err != nil {
			t.Fatal(err)
		}
		nestedFile := filepath.Join(subDir, "continuity.html")
		if err := os.WriteFile(nestedFile, []byte("<html>continuity</html>"), 0644); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(subDir, 0755)
			_ = os.Chmod(nestedFile, 0644)
		}

		err = PublishPrivateDir(ctx, dirStage, destDir)
		if !supportsAtomicDirPublish() {
			if !errors.Is(err, ErrPrivatePublishUnavailable) {
				t.Fatalf("PublishPrivateDir on fallback GOOS %s = %v, want ErrPrivatePublishUnavailable", runtime.GOOS, err)
			}
			if _, statErr := os.Lstat(destDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("fallback GOOS %s created destination dir: %v", runtime.GOOS, statErr)
			}
			if _, statErr := os.Lstat(dirStage); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("fallback GOOS %s left staging dir behind: %v", runtime.GOOS, statErr)
			}
			assertNoLeftoverStaging(t, parent, ".planfi-extract-")
			return
		}
		if err != nil {
			t.Fatalf("PublishPrivateDir failed: %v", err)
		}
		if err := dirCleanup(); err != nil {
			t.Fatal(err)
		}
		if err := verifyPrivateDirAccess(destDir); err != nil {
			t.Fatalf("published dir access check failed: %v", err)
		}
		if err := verifyPrivateDirAccess(filepath.Join(destDir, "documents")); err != nil {
			t.Fatalf("published subdir access check failed: %v", err)
		}
		if err := verifyPrivateFileAccess(filepath.Join(destDir, "documents", "continuity.html")); err != nil {
			t.Fatalf("published nested file access check failed: %v", err)
		}
		assertNoLeftoverStaging(t, parent, ".planfi-extract-")
	})

	t.Run("concurrent file publishers yield exactly one winner and zero scratch", func(t *testing.T) {
		parent := t.TempDir()
		dest := filepath.Join(parent, "race.plfibnd")
		const workers = 12

		start := make(chan struct{})
		type outcome struct {
			id      int
			payload []byte
			err     error
		}
		results := make(chan outcome, workers)
		var wg sync.WaitGroup

		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				payload := []byte(fmt.Sprintf("winner-file-payload-%02d", id))
				stageDir, cleanup, err := CreatePrivateStagingDir(ctx, dest, ".planfi-race-file-")
				if err != nil {
					results <- outcome{id: id, err: err}
					return
				}
				defer func() { _ = cleanup() }()

				f, err := CreatePrivateStagingFile(ctx, stageDir, "bundle.plfibnd")
				if err != nil {
					results <- outcome{id: id, err: err}
					return
				}
				stagedPath := f.Name()
				if _, err := f.Write(payload); err != nil {
					_ = f.Close()
					results <- outcome{id: id, err: err}
					return
				}
				if err := f.Close(); err != nil {
					results <- outcome{id: id, err: err}
					return
				}

				<-start
				err = PublishPrivateFile(ctx, stagedPath, dest)
				results <- outcome{id: id, payload: payload, err: err}
			}(i)
		}

		close(start)
		wg.Wait()
		close(results)

		var winner *outcome
		losers := 0
		for r := range results {
			if r.err == nil {
				if winner != nil {
					t.Fatalf("multiple concurrent file winners: %d and %d", winner.id, r.id)
				}
				rc := r
				winner = &rc
			} else if errors.Is(r.err, ErrAlreadyExists) {
				losers++
			} else {
				t.Fatalf("worker %d returned unexpected error: %v", r.id, r.err)
			}
		}
		if winner == nil {
			t.Fatal("expected exactly one winning file publisher, got 0")
		}
		if losers != workers-1 {
			t.Fatalf("expected %d ErrAlreadyExists losers, got %d", workers-1, losers)
		}
		got, err := os.ReadFile(dest)
		if err != nil {
			t.Fatalf("read winning file: %v", err)
		}
		if !bytes.Equal(got, winner.payload) {
			t.Fatalf("published file content = %q, want winner %q", got, winner.payload)
		}
		if err := verifyPrivateFileAccess(dest); err != nil {
			t.Fatalf("winning file access verification failed: %v", err)
		}
		assertNoLeftoverStaging(t, parent, ".planfi-race-file-")
	})

	t.Run("concurrent directory publishers yield exactly one winner and zero scratch", func(t *testing.T) {
		parent := t.TempDir()
		dest := filepath.Join(parent, "race-dir")
		const workers = 12

		start := make(chan struct{})
		type outcome struct {
			id      int
			payload []byte
			err     error
		}
		results := make(chan outcome, workers)
		var wg sync.WaitGroup

		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				payload := []byte(fmt.Sprintf("winner-dir-payload-%02d", id))
				stageDir, cleanup, err := CreatePrivateStagingDir(ctx, dest, ".planfi-race-dir-")
				if err != nil {
					results <- outcome{id: id, err: err}
					return
				}
				defer func() { _ = cleanup() }()

				f, err := CreatePrivateStagingFile(ctx, stageDir, "continuity.html")
				if err != nil {
					results <- outcome{id: id, err: err}
					return
				}
				if _, err := f.Write(payload); err != nil {
					_ = f.Close()
					results <- outcome{id: id, err: err}
					return
				}
				if err := f.Close(); err != nil {
					results <- outcome{id: id, err: err}
					return
				}

				<-start
				err = PublishPrivateDir(ctx, stageDir, dest)
				results <- outcome{id: id, payload: payload, err: err}
			}(i)
		}

		close(start)
		wg.Wait()
		close(results)

		if !supportsAtomicDirPublish() {
			for r := range results {
				if !errors.Is(r.err, ErrPrivatePublishUnavailable) {
					t.Fatalf("worker %d on fallback GOOS %s returned %v, want ErrPrivatePublishUnavailable", r.id, runtime.GOOS, r.err)
				}
			}
			if _, statErr := os.Lstat(dest); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("fallback GOOS %s created destination dir: %v", runtime.GOOS, statErr)
			}
			assertNoLeftoverStaging(t, parent, ".planfi-race-dir-")
			return
		}

		var winner *outcome
		losers := 0
		for r := range results {
			if r.err == nil {
				if winner != nil {
					t.Fatalf("multiple concurrent directory winners: %d and %d", winner.id, r.id)
				}
				rc := r
				winner = &rc
			} else if errors.Is(r.err, ErrAlreadyExists) {
				losers++
			} else {
				t.Fatalf("worker %d returned unexpected error: %v", r.id, r.err)
			}
		}
		if winner == nil {
			t.Fatal("expected exactly one winning directory publisher, got 0")
		}
		if losers != workers-1 {
			t.Fatalf("expected %d ErrAlreadyExists losers, got %d", workers-1, losers)
		}
		got, err := os.ReadFile(filepath.Join(dest, "continuity.html"))
		if err != nil {
			t.Fatalf("read winning dir file: %v", err)
		}
		if !bytes.Equal(got, winner.payload) {
			t.Fatalf("published dir file content = %q, want winner %q", got, winner.payload)
		}
		if err := verifyPrivateDirAccess(dest); err != nil {
			t.Fatalf("winning dir access verification failed: %v", err)
		}
		if err := verifyPrivateFileAccess(filepath.Join(dest, "continuity.html")); err != nil {
			t.Fatalf("winning dir nested file access verification failed: %v", err)
		}
		assertNoLeftoverStaging(t, parent, ".planfi-race-dir-")
	})

	t.Run("pre-existing regular file, symlinks, and empty directory are preserved untouched", func(t *testing.T) {
		for _, mode := range []string{"file", "dir"} {
			t.Run(mode, func(t *testing.T) {
				wantErr := ErrAlreadyExists
				if mode == "dir" && !supportsAtomicDirPublish() {
					wantErr = ErrPrivatePublishUnavailable
				}
				publishAttempt := func(t *testing.T, dest string) error {
					t.Helper()
					stageDir, cleanup, err := CreatePrivateStagingDir(ctx, dest, ".planfi-preserve-")
					if err != nil {
						t.Fatalf("CreatePrivateStagingDir: %v", err)
					}
					defer func() {
						if cerr := cleanup(); cerr != nil {
							t.Fatalf("cleanup: %v", cerr)
						}
					}()
					f, err := CreatePrivateStagingFile(ctx, stageDir, "new.bin")
					if err != nil {
						t.Fatalf("CreatePrivateStagingFile: %v", err)
					}
					stagedPath := f.Name()
					if _, err := f.WriteString("new-content-must-not-replace"); err != nil {
						_ = f.Close()
						t.Fatal(err)
					}
					if err := f.Close(); err != nil {
						t.Fatal(err)
					}
					if mode == "file" {
						return PublishPrivateFile(ctx, stagedPath, dest)
					}
					return PublishPrivateDir(ctx, stageDir, dest)
				}

				t.Run("regular file", func(t *testing.T) {
					parent := t.TempDir()
					dest := filepath.Join(parent, "existing-file")
					origBytes := []byte("original-file-sentinel-bytes")
					if err := os.WriteFile(dest, origBytes, 0600); err != nil {
						t.Fatal(err)
					}
					beforeInfo, err := os.Lstat(dest)
					if err != nil {
						t.Fatal(err)
					}

					err = publishAttempt(t, dest)
					if !errors.Is(err, wantErr) {
						t.Fatalf("err = %v, want %v", err, wantErr)
					}
					afterInfo, err := os.Lstat(dest)
					if err != nil {
						t.Fatal(err)
					}
					if !os.SameFile(beforeInfo, afterInfo) {
						t.Fatal("pre-existing regular file identity/inode changed")
					}
					got, err := os.ReadFile(dest)
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(got, origBytes) {
						t.Fatalf("pre-existing file bytes altered: got %q, want %q", got, origBytes)
					}
					assertNoLeftoverStaging(t, parent, ".planfi-preserve-")
				})

				t.Run("empty directory", func(t *testing.T) {
					parent := t.TempDir()
					dest := filepath.Join(parent, "existing-empty-dir")
					if err := os.Mkdir(dest, 0700); err != nil {
						t.Fatal(err)
					}
					beforeInfo, err := os.Lstat(dest)
					if err != nil {
						t.Fatal(err)
					}

					err = publishAttempt(t, dest)
					if !errors.Is(err, wantErr) {
						t.Fatalf("err = %v, want %v", err, wantErr)
					}
					afterInfo, err := os.Lstat(dest)
					if err != nil {
						t.Fatal(err)
					}
					if !afterInfo.IsDir() || !os.SameFile(beforeInfo, afterInfo) {
						t.Fatal("pre-existing empty directory identity/inode changed")
					}
					entries, err := os.ReadDir(dest)
					if err != nil {
						t.Fatal(err)
					}
					if len(entries) != 0 {
						t.Fatalf("pre-existing empty directory was populated with %d entries", len(entries))
					}
					assertNoLeftoverStaging(t, parent, ".planfi-preserve-")
				})

				t.Run("valid symlink", func(t *testing.T) {
					parent := t.TempDir()
					target := filepath.Join(parent, "target.txt")
					origBytes := []byte("symlink-target-sentinel")
					if err := os.WriteFile(target, origBytes, 0600); err != nil {
						t.Fatal(err)
					}
					dest := filepath.Join(parent, "existing-symlink")
					if err := os.Symlink(target, dest); err != nil {
						if runtime.GOOS == "windows" {
							t.Skipf("symlink creation unavailable on unprivileged Windows: %v", err)
						}
						t.Fatal(err)
					}
					beforeInfo, err := os.Lstat(dest)
					if err != nil {
						t.Fatal(err)
					}

					err = publishAttempt(t, dest)
					if !errors.Is(err, wantErr) {
						t.Fatalf("err = %v, want %v", err, wantErr)
					}
					afterInfo, err := os.Lstat(dest)
					if err != nil {
						t.Fatal(err)
					}
					if afterInfo.Mode()&os.ModeSymlink == 0 || !os.SameFile(beforeInfo, afterInfo) {
						t.Fatal("pre-existing symlink identity or type changed")
					}
					linkTarget, err := os.Readlink(dest)
					if err != nil || linkTarget != target {
						t.Fatalf("symlink target = %q (err=%v), want %q", linkTarget, err, target)
					}
					got, err := os.ReadFile(target)
					if err != nil || !bytes.Equal(got, origBytes) {
						t.Fatalf("symlink target bytes altered: got %q (err=%v), want %q", got, err, origBytes)
					}
					assertNoLeftoverStaging(t, parent, ".planfi-preserve-")
				})

				t.Run("dangling symlink", func(t *testing.T) {
					parent := t.TempDir()
					missingTarget := filepath.Join(parent, "does-not-exist")
					dest := filepath.Join(parent, "dangling-symlink")
					if err := os.Symlink(missingTarget, dest); err != nil {
						if runtime.GOOS == "windows" {
							t.Skipf("symlink creation unavailable on unprivileged Windows: %v", err)
						}
						t.Fatal(err)
					}
					beforeInfo, err := os.Lstat(dest)
					if err != nil {
						t.Fatal(err)
					}

					err = publishAttempt(t, dest)
					if !errors.Is(err, wantErr) {
						t.Fatalf("err = %v, want %v", err, wantErr)
					}
					afterInfo, err := os.Lstat(dest)
					if err != nil {
						t.Fatal(err)
					}
					if afterInfo.Mode()&os.ModeSymlink == 0 || !os.SameFile(beforeInfo, afterInfo) {
						t.Fatal("dangling symlink identity or type changed")
					}
					if _, statErr := os.Lstat(missingTarget); !errors.Is(statErr, os.ErrNotExist) {
						t.Fatalf("dangling symlink target was unexpectedly created: %v", statErr)
					}
					assertNoLeftoverStaging(t, parent, ".planfi-preserve-")
				})
			})
		}
	})

	t.Run("same-entry non-lexical aliases preserve existing file and directory without mutation or deletion", func(t *testing.T) {
		t.Run("symlinked parent directory aliases", func(t *testing.T) {
			root := t.TempDir()
			realDir := filepath.Join(root, "real")
			aliasDir := filepath.Join(root, "alias")
			if err := os.Mkdir(realDir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(realDir, aliasDir); err != nil {
				if runtime.GOOS == "windows" {
					t.Skipf("symlink creation unavailable on unprivileged Windows: %v", err)
				}
				t.Fatal(err)
			}

			// File alias with intentionally permissive 0644 mode to confirm
			// PublishPrivateFile neither deletes nor mutates permissions.
			origBytes := []byte("preserve-same-file-alias")
			realFile := filepath.Join(realDir, "vault.plfibnd")
			if err := os.WriteFile(realFile, origBytes, 0644); err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" {
				if err := os.Chmod(realFile, 0644); err != nil {
					t.Fatal(err)
				}
			}
			beforeFile, err := os.Lstat(realFile)
			if err != nil {
				t.Fatal(err)
			}
			if err := PublishPrivateFile(ctx, filepath.Join(aliasDir, "vault.plfibnd"), realFile); err == nil {
				t.Fatal("expected PublishPrivateFile to reject symlinked-parent same-file alias")
			}
			afterFile, err := os.Lstat(realFile)
			if err != nil {
				t.Fatalf("existing file vanished after same-entry alias rejection: %v", err)
			}
			if !os.SameFile(beforeFile, afterFile) {
				t.Fatal("existing file identity changed after same-entry alias rejection")
			}
			if runtime.GOOS != "windows" && afterFile.Mode().Perm() != beforeFile.Mode().Perm() {
				t.Fatalf("existing file mode mutated from %04o to %04o", beforeFile.Mode().Perm(), afterFile.Mode().Perm())
			}
			got, err := os.ReadFile(realFile)
			if err != nil || !bytes.Equal(got, origBytes) {
				t.Fatalf("existing file bytes = %q (err=%v), want %q", got, err, origBytes)
			}

			// Directory alias (same dir and nested target through alias).
			realSub := filepath.Join(realDir, "existing-dir")
			if err := os.Mkdir(realSub, 0755); err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" {
				if err := os.Chmod(realSub, 0755); err != nil {
					t.Fatal(err)
				}
			}
			marker := filepath.Join(realSub, "keep.txt")
			if err := os.WriteFile(marker, []byte("keep-dir"), 0644); err != nil {
				t.Fatal(err)
			}
			beforeDir, err := os.Lstat(realSub)
			if err != nil {
				t.Fatal(err)
			}
			if err := PublishPrivateDir(ctx, filepath.Join(aliasDir, "existing-dir"), realSub); err == nil {
				t.Fatal("expected PublishPrivateDir to reject symlinked-parent same-dir alias")
			}
			if err := PublishPrivateDir(ctx, filepath.Join(aliasDir, "existing-dir"), filepath.Join(realSub, "nested-out")); err == nil {
				t.Fatal("expected PublishPrivateDir to reject nested destination through symlinked-parent alias")
			}
			afterDir, err := os.Lstat(realSub)
			if err != nil {
				t.Fatalf("existing dir vanished after same-entry alias rejection: %v", err)
			}
			if !os.SameFile(beforeDir, afterDir) {
				t.Fatal("existing dir identity changed after same-entry alias rejection")
			}
			if runtime.GOOS != "windows" && afterDir.Mode().Perm() != beforeDir.Mode().Perm() {
				t.Fatalf("existing dir mode mutated from %04o to %04o", beforeDir.Mode().Perm(), afterDir.Mode().Perm())
			}
			if gotMarker, err := os.ReadFile(marker); err != nil || string(gotMarker) != "keep-dir" {
				t.Fatalf("existing dir content altered: %q (err=%v)", gotMarker, err)
			}
		})

		t.Run("case-variant aliases on case-insensitive volume", func(t *testing.T) {
			parent := t.TempDir()
			upperFile := filepath.Join(parent, "Vault.plfibnd")
			lowerFile := filepath.Join(parent, "vault.plfibnd")
			if err := os.WriteFile(upperFile, []byte("case-file-sentinel"), 0644); err != nil {
				t.Fatal(err)
			}
			uInfo, err := os.Lstat(upperFile)
			if err != nil {
				t.Fatal(err)
			}
			lInfo, lErr := os.Lstat(lowerFile)
			if lErr != nil || !os.SameFile(uInfo, lInfo) {
				t.Skip("filesystem is case-sensitive")
			}
			if runtime.GOOS != "windows" {
				_ = os.Chmod(upperFile, 0644)
				uInfo, _ = os.Lstat(upperFile)
			}

			if err := PublishPrivateFile(ctx, lowerFile, upperFile); err == nil {
				t.Fatal("expected PublishPrivateFile to reject case-variant alias")
			}
			afterInfo, err := os.Lstat(upperFile)
			if err != nil {
				t.Fatalf("existing file vanished on case-variant alias: %v", err)
			}
			if !os.SameFile(uInfo, afterInfo) {
				t.Fatal("existing file identity changed on case-variant alias")
			}
			if runtime.GOOS != "windows" && afterInfo.Mode().Perm() != uInfo.Mode().Perm() {
				t.Fatalf("existing file mode mutated from %04o to %04o", uInfo.Mode().Perm(), afterInfo.Mode().Perm())
			}
			if got, err := os.ReadFile(upperFile); err != nil || string(got) != "case-file-sentinel" {
				t.Fatalf("existing file bytes altered: %q (err=%v)", got, err)
			}

			upperDir := filepath.Join(parent, "Recovered")
			lowerDir := filepath.Join(parent, "recovered")
			if err := os.Mkdir(upperDir, 0755); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(upperDir, "continuity.html")
			if err := os.WriteFile(marker, []byte("case-dir-sentinel"), 0644); err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" {
				_ = os.Chmod(upperDir, 0755)
			}
			beforeDir, err := os.Lstat(upperDir)
			if err != nil {
				t.Fatal(err)
			}

			if err := PublishPrivateDir(ctx, lowerDir, upperDir); err == nil {
				t.Fatal("expected PublishPrivateDir to reject case-variant dir alias")
			}
			if err := PublishPrivateDir(ctx, lowerDir, filepath.Join(upperDir, "child")); err == nil {
				t.Fatal("expected PublishPrivateDir to reject nested case-variant dir alias")
			}
			afterDir, err := os.Lstat(upperDir)
			if err != nil {
				t.Fatalf("existing dir vanished on case-variant alias: %v", err)
			}
			if !os.SameFile(beforeDir, afterDir) {
				t.Fatal("existing dir identity changed on case-variant alias")
			}
			if runtime.GOOS != "windows" && afterDir.Mode().Perm() != beforeDir.Mode().Perm() {
				t.Fatalf("existing dir mode mutated from %04o to %04o", beforeDir.Mode().Perm(), afterDir.Mode().Perm())
			}
			if got, err := os.ReadFile(marker); err != nil || string(got) != "case-dir-sentinel" {
				t.Fatalf("existing dir bytes altered: %q (err=%v)", got, err)
			}
		})
	})

	t.Run("context cancellation leaves zero destination and zero scratch immediately on return", func(t *testing.T) {
		parent := t.TempDir()
		canceled, cancel := context.WithCancel(ctx)
		cancel()

		destFile := filepath.Join(parent, "canceled.plfibnd")
		if _, _, err := CreatePrivateStagingDir(canceled, destFile, ".planfi-cancel-"); !errors.Is(err, context.Canceled) {
			t.Fatalf("CreatePrivateStagingDir(canceled) err = %v, want context.Canceled", err)
		}
		assertNoLeftoverStaging(t, parent, ".planfi-cancel-")

		if err := PreflightDiskSpace(canceled, destFile, 1024); !errors.Is(err, context.Canceled) {
			t.Fatalf("PreflightDiskSpace(canceled) err = %v, want context.Canceled", err)
		}

		// Canceled right before PublishPrivateFile: staged file must be gone
		// immediately on return, before invoking stageDir cleanup.
		stageDir, cleanup, err := CreatePrivateStagingDir(ctx, destFile, ".planfi-cancel-")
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

		if err := PublishPrivateFile(canceled, stagedPath, destFile); !errors.Is(err, context.Canceled) {
			t.Fatalf("PublishPrivateFile(canceled) err = %v, want context.Canceled", err)
		}
		if _, err := os.Lstat(stagedPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("canceled file publish left staged file behind immediately on return: %v", err)
		}
		if _, err := os.Lstat(destFile); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("canceled file publish created destination: %v", err)
		}
		if err := cleanup(); err != nil {
			t.Fatal(err)
		}
		assertNoLeftoverStaging(t, parent, ".planfi-cancel-")

		// Canceled right before PublishPrivateDir with restrictive 0500 child
		// directory and 0400 file inside: entire staging tree must be gone
		// IMMEDIATELY on return without invoking a second cleanup.
		destDir := filepath.Join(parent, "canceled-dir")
		stageDir2, cleanup2, err := CreatePrivateStagingDir(ctx, destDir, ".planfi-cancel-")
		if err != nil {
			t.Fatal(err)
		}
		restrictedSub := filepath.Join(stageDir2, "readonly-sub")
		if err := os.Mkdir(restrictedSub, 0700); err != nil {
			t.Fatal(err)
		}
		restrictedFile := filepath.Join(restrictedSub, "secret.txt")
		if err := os.WriteFile(restrictedFile, []byte("plaintext-secret"), 0600); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" {
			if err := os.Chmod(restrictedFile, 0400); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(restrictedSub, 0500); err != nil {
				t.Fatal(err)
			}
		}
		if err := PublishPrivateDir(canceled, stageDir2, destDir); !errors.Is(err, context.Canceled) {
			t.Fatalf("PublishPrivateDir(canceled) err = %v, want context.Canceled", err)
		}
		if _, err := os.Lstat(destDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("canceled dir publish created destination: %v", err)
		}
		if _, err := os.Lstat(stageDir2); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("canceled dir publish left staging dir behind immediately on return: %v", err)
		}
		assertNoLeftoverStaging(t, parent, ".planfi-cancel-")
		if err := cleanup2(); err != nil {
			t.Fatalf("idempotent cleanup after cancellation failed: %v", err)
		}
	})

	t.Run("cleanup failure is reported alongside original cause", func(t *testing.T) {
		origRemoveTree := removePrivateTreeFn
		t.Cleanup(func() { removePrivateTreeFn = origRemoveTree })

		cleanupErr := errors.New("simulated cleanup EACCES")
		removePrivateTreeFn = func(string) error { return cleanupErr }

		parent := t.TempDir()
		destDir := filepath.Join(parent, "cleanup-err-dir")
		stageDir, _, err := CreatePrivateStagingDir(ctx, destDir, ".planfi-cleanerr-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = removePrivateTree(stageDir) })

		canceled, cancel := context.WithCancel(ctx)
		cancel()

		err = PublishPrivateDir(canceled, stageDir, destDir)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want original context.Canceled", err)
		}
		if !errors.Is(err, cleanupErr) {
			t.Fatalf("err = %v, want joined cleanup failure %v", err, cleanupErr)
		}
	})

	t.Run("destination-parent sync failure rolls back published output and preserves independent destinations", func(t *testing.T) {
		t.Run("file publisher rolls back on destination-parent EIO", func(t *testing.T) {
			origSyncDir := syncDirFn
			t.Cleanup(func() { syncDirFn = origSyncDir })

			parent := t.TempDir()
			destFile := filepath.Join(parent, "parent-sync-fail.plfibnd")
			parentSyncErr := errors.New("simulated destination parent EIO")
			syncDirFn = func(dir string) error {
				if filepath.Clean(dir) == filepath.Clean(parent) {
					return parentSyncErr
				}
				return origSyncDir(dir)
			}

			stageDir, cleanup, err := CreatePrivateStagingDir(ctx, destFile, ".planfi-psync-")
			if err != nil {
				t.Fatal(err)
			}
			f, err := CreatePrivateStagingFile(ctx, stageDir, "bundle.plfibnd")
			if err != nil {
				t.Fatal(err)
			}
			stagedPath := f.Name()
			_, _ = f.WriteString("unconfirmed-file")
			_ = f.Close()

			err = PublishPrivateFile(ctx, stagedPath, destFile)
			if !errors.Is(err, parentSyncErr) {
				t.Fatalf("PublishPrivateFile err = %v, want %v", err, parentSyncErr)
			}
			if _, statErr := os.Lstat(destFile); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("destination file survived parent sync failure: %v", statErr)
			}
			if _, statErr := os.Lstat(stagedPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("staged file survived parent sync failure: %v", statErr)
			}
			if err := cleanup(); err != nil {
				t.Fatal(err)
			}
			assertNoLeftoverStaging(t, parent, ".planfi-psync-")
		})

		t.Run("file publisher rollback preserves independently replaced destination", func(t *testing.T) {
			origSyncDir := syncDirFn
			t.Cleanup(func() { syncDirFn = origSyncDir })

			parent := t.TempDir()
			destFile := filepath.Join(parent, "replaced-file.plfibnd")
			parentSyncErr := errors.New("simulated destination parent EIO")
			independentBytes := []byte("independently-owned-file")

			otherFile := filepath.Join(parent, "independent-source.bin")
			if err := os.WriteFile(otherFile, independentBytes, 0600); err != nil {
				t.Fatal(err)
			}
			movedAside := filepath.Join(parent, "moved-aside.bin")

			syncDirFn = func(dir string) error {
				if filepath.Clean(dir) == filepath.Clean(parent) {
					// Simulate an independent actor replacing destFile with a
					// distinct inode (moving our file aside first so the OS
					// cannot recycle its inode).
					if err := os.Rename(destFile, movedAside); err != nil {
						return err
					}
					if err := os.Rename(otherFile, destFile); err != nil {
						return err
					}
					return parentSyncErr
				}
				return origSyncDir(dir)
			}

			stageDir, cleanup, err := CreatePrivateStagingDir(ctx, destFile, ".planfi-psync-")
			if err != nil {
				t.Fatal(err)
			}
			f, err := CreatePrivateStagingFile(ctx, stageDir, "bundle.plfibnd")
			if err != nil {
				t.Fatal(err)
			}
			stagedPath := f.Name()
			_, _ = f.WriteString("our-staged-file")
			_ = f.Close()

			err = PublishPrivateFile(ctx, stagedPath, destFile)
			if !errors.Is(err, parentSyncErr) {
				t.Fatalf("PublishPrivateFile err = %v, want %v", err, parentSyncErr)
			}
			got, readErr := os.ReadFile(destFile)
			if readErr != nil || !bytes.Equal(got, independentBytes) {
				t.Fatalf("independently owned file not preserved: got %q (err=%v), want %q", got, readErr, independentBytes)
			}
			if err := cleanup(); err != nil {
				t.Fatal(err)
			}
			assertNoLeftoverStaging(t, parent, ".planfi-psync-")
		})

		t.Run("dir publisher rolls back on destination-parent EIO", func(t *testing.T) {
			if !supportsAtomicDirPublish() {
				t.Skipf("atomic directory publication unsupported on %s", runtime.GOOS)
			}
			origSyncDir := syncDirFn
			t.Cleanup(func() { syncDirFn = origSyncDir })

			parent := t.TempDir()
			destDir := filepath.Join(parent, "parent-sync-fail-dir")
			parentSyncErr := errors.New("simulated destination parent EIO")
			syncDirFn = func(dir string) error {
				if filepath.Clean(dir) == filepath.Clean(parent) {
					return parentSyncErr
				}
				return origSyncDir(dir)
			}

			stageDir, cleanup, err := CreatePrivateStagingDir(ctx, destDir, ".planfi-psync-")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stageDir, "continuity.html"), []byte("unconfirmed-dir"), 0600); err != nil {
				t.Fatal(err)
			}

			err = PublishPrivateDir(ctx, stageDir, destDir)
			if !errors.Is(err, parentSyncErr) {
				t.Fatalf("PublishPrivateDir err = %v, want %v", err, parentSyncErr)
			}
			if _, statErr := os.Lstat(destDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("destination dir survived parent sync failure: %v", statErr)
			}
			if _, statErr := os.Lstat(stageDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("staging dir survived parent sync failure: %v", statErr)
			}
			assertNoLeftoverStaging(t, parent, ".planfi-psync-")
			if err := cleanup(); err != nil {
				t.Fatal(err)
			}
		})

		t.Run("dir publisher rollback preserves independently replaced destination", func(t *testing.T) {
			if !supportsAtomicDirPublish() {
				t.Skipf("atomic directory publication unsupported on %s", runtime.GOOS)
			}
			origSyncDir := syncDirFn
			t.Cleanup(func() { syncDirFn = origSyncDir })

			parent := t.TempDir()
			destDir := filepath.Join(parent, "replaced-dir")
			parentSyncErr := errors.New("simulated destination parent EIO")
			independentBytes := []byte("independently-owned-dir")

			otherDir := filepath.Join(parent, "independent-source-dir")
			if err := os.Mkdir(otherDir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(otherDir, "owner.txt"), independentBytes, 0600); err != nil {
				t.Fatal(err)
			}
			movedAside := filepath.Join(parent, "moved-aside-dir")

			syncDirFn = func(dir string) error {
				if filepath.Clean(dir) == filepath.Clean(parent) {
					// Move our published dir aside before moving the
					// pre-created independent dir into place so the filesystem
					// cannot recycle the freed inode.
					if err := os.Rename(destDir, movedAside); err != nil {
						return err
					}
					if err := os.Rename(otherDir, destDir); err != nil {
						return err
					}
					return parentSyncErr
				}
				return origSyncDir(dir)
			}

			stageDir, cleanup, err := CreatePrivateStagingDir(ctx, destDir, ".planfi-psync-")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stageDir, "continuity.html"), []byte("our-dir"), 0600); err != nil {
				t.Fatal(err)
			}

			err = PublishPrivateDir(ctx, stageDir, destDir)
			if !errors.Is(err, parentSyncErr) {
				t.Fatalf("PublishPrivateDir err = %v, want %v", err, parentSyncErr)
			}
			got, readErr := os.ReadFile(filepath.Join(destDir, "owner.txt"))
			if readErr != nil || !bytes.Equal(got, independentBytes) {
				t.Fatalf("independently owned dir not preserved: got %q (err=%v), want %q", got, readErr, independentBytes)
			}
			assertNoLeftoverStaging(t, parent, ".planfi-psync-")
			if err := cleanup(); err != nil {
				t.Fatal(err)
			}
		})
	})

	t.Run("simulated unsupported filesystem, sync failures, and disk-full clean all scratch", func(t *testing.T) {
		t.Run("unsupported private dir permissions on staging", func(t *testing.T) {
			orig := protectPrivateDirFn
			t.Cleanup(func() { protectPrivateDirFn = orig })
			protectPrivateDirFn = func(_, label string) error {
				return fmt.Errorf("%s permissions unsupported: %w", label, ErrPrivatePublishUnavailable)
			}

			parent := t.TempDir()
			dest := filepath.Join(parent, "out.plfibnd")
			if _, _, err := CreatePrivateStagingDir(ctx, dest, ".planfi-unsup-"); !errors.Is(err, ErrPrivatePublishUnavailable) {
				t.Fatalf("err = %v, want ErrPrivatePublishUnavailable", err)
			}
			assertNoLeftoverStaging(t, parent, ".planfi-unsup-")
		})

		t.Run("unsupported private file permissions on staging and publish", func(t *testing.T) {
			origFile := protectPrivateFileFn
			origPath := protectPrivateFilePathFn
			t.Cleanup(func() {
				protectPrivateFileFn = origFile
				protectPrivateFilePathFn = origPath
			})

			parent := t.TempDir()
			dest := filepath.Join(parent, "out.plfibnd")
			stageDir, cleanup, err := CreatePrivateStagingDir(ctx, dest, ".planfi-unsup-")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cleanup() }()

			protectPrivateFileFn = func(_ *os.File, label string) error {
				return fmt.Errorf("%s permissions unsupported: %w", label, ErrPrivatePublishUnavailable)
			}
			if _, err := CreatePrivateStagingFile(ctx, stageDir, "denied.bin"); !errors.Is(err, ErrPrivatePublishUnavailable) {
				t.Fatalf("CreatePrivateStagingFile err = %v, want ErrPrivatePublishUnavailable", err)
			}
			if _, statErr := os.Lstat(filepath.Join(stageDir, "denied.bin")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("denied staging file was not cleaned up: %v", statErr)
			}

			// Restore staging creation and fail permission verification during PublishPrivateFile.
			protectPrivateFileFn = origFile
			f, err := CreatePrivateStagingFile(ctx, stageDir, "bundle.plfibnd")
			if err != nil {
				t.Fatal(err)
			}
			stagedPath := f.Name()
			_, _ = f.WriteString("secret")
			_ = f.Close()

			protectPrivateFilePathFn = func(_, label string) error {
				return fmt.Errorf("%s permissions unsupported: %w", label, ErrPrivatePublishUnavailable)
			}
			if err := PublishPrivateFile(ctx, stagedPath, dest); !errors.Is(err, ErrPrivatePublishUnavailable) {
				t.Fatalf("PublishPrivateFile err = %v, want ErrPrivatePublishUnavailable", err)
			}
			_ = cleanup()
			if _, statErr := os.Lstat(dest); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("destination created on unsupported permissions: %v", statErr)
			}
			assertNoLeftoverStaging(t, parent, ".planfi-unsup-")
		})

		t.Run("unsupported atomic no-replace directory primitive never falls back to rename", func(t *testing.T) {
			orig := publishPrivateDirAtomicFn
			t.Cleanup(func() { publishPrivateDirAtomicFn = orig })
			publishPrivateDirAtomicFn = func(_, _ string) error {
				return fmt.Errorf("filesystem lacks renameat2/RENAME_NOREPLACE: %w", ErrPrivatePublishUnavailable)
			}

			parent := t.TempDir()
			destDir := filepath.Join(parent, "extracted")
			stageDir, cleanup, err := CreatePrivateStagingDir(ctx, destDir, ".planfi-unsup-dir-")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stageDir, "continuity.html"), []byte("data"), 0600); err != nil {
				t.Fatal(err)
			}

			if err := PublishPrivateDir(ctx, stageDir, destDir); !errors.Is(err, ErrPrivatePublishUnavailable) {
				t.Fatalf("PublishPrivateDir err = %v, want ErrPrivatePublishUnavailable", err)
			}
			if _, statErr := os.Lstat(stageDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("staging dir left behind immediately on unsupported primitive: %v", statErr)
			}
			_ = cleanup()
			if _, statErr := os.Lstat(destDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("destination dir created despite unavailable atomic primitive: %v", statErr)
			}
			assertNoLeftoverStaging(t, parent, ".planfi-unsup-dir-")
		})

		t.Run("failed sync before file or directory publication leaves zero output and zero scratch", func(t *testing.T) {
			origSyncFile := syncFileFn
			origSyncDir := syncDirFn
			t.Cleanup(func() {
				syncFileFn = origSyncFile
				syncDirFn = origSyncDir
			})

			syncErr := errors.New("simulated EIO sync failure")
			syncFileFn = func(string) error { return syncErr }

			parent := t.TempDir()
			destFile := filepath.Join(parent, "sync-fail.plfibnd")
			stageDir, cleanup, err := CreatePrivateStagingDir(ctx, destFile, ".planfi-sync-")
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

			if err := PublishPrivateFile(ctx, stagedPath, destFile); !errors.Is(err, syncErr) {
				t.Fatalf("PublishPrivateFile sync failure err = %v, want %v", err, syncErr)
			}
			if _, statErr := os.Lstat(stagedPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("staged file left behind on sync failure: %v", statErr)
			}
			_ = cleanup()
			if _, statErr := os.Lstat(destFile); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("destination created despite failed file sync: %v", statErr)
			}
			assertNoLeftoverStaging(t, parent, ".planfi-sync-")

			// Failed directory sync on PublishPrivateDir.
			syncFileFn = origSyncFile
			dirSyncErr := errors.New("simulated ENOSPC dir sync failure")
			syncDirFn = func(string) error { return dirSyncErr }

			destDir := filepath.Join(parent, "sync-fail-dir")
			stageDir2, cleanup2, err := CreatePrivateStagingDir(ctx, destDir, ".planfi-sync-")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stageDir2, "index.html"), []byte("html"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := PublishPrivateDir(ctx, stageDir2, destDir); !errors.Is(err, dirSyncErr) {
				t.Fatalf("PublishPrivateDir dir sync failure err = %v, want %v", err, dirSyncErr)
			}
			if _, statErr := os.Lstat(stageDir2); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("staging dir left behind on sync failure: %v", statErr)
			}
			_ = cleanup2()
			if _, statErr := os.Lstat(destDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("destination dir created despite failed dir sync: %v", statErr)
			}
			assertNoLeftoverStaging(t, parent, ".planfi-sync-")
		})

		t.Run("simulated disk-full preflight and link failure", func(t *testing.T) {
			parent := t.TempDir()
			dest := filepath.Join(parent, "diskfull.plfibnd")

			// Real OS preflight checks on supported platforms.
			if err := PreflightDiskSpace(ctx, dest, 1); err != nil {
				t.Fatalf("PreflightDiskSpace(1 byte) unexpected error: %v", err)
			}
			if runtime.GOOS == "linux" || runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
				if err := PreflightDiskSpace(ctx, dest, math.MaxUint64); !errors.Is(err, ErrInsufficientDiskSpace) {
					t.Fatalf("PreflightDiskSpace(MaxUint64) err = %v, want ErrInsufficientDiskSpace", err)
				}
			}

			origSpace := availableDiskSpaceFn
			origLink := linkFileFn
			t.Cleanup(func() {
				availableDiskSpaceFn = origSpace
				linkFileFn = origLink
			})

			// Simulated tight free space.
			availableDiskSpaceFn = func(string) (uint64, bool, error) { return 4096, true, nil }
			if err := PreflightDiskSpace(ctx, dest, 8192); !errors.Is(err, ErrInsufficientDiskSpace) {
				t.Fatalf("simulated PreflightDiskSpace err = %v, want ErrInsufficientDiskSpace", err)
			}
			if err := PreflightDiskSpace(ctx, dest, 4096); err != nil {
				t.Fatalf("simulated PreflightDiskSpace exact boundary err = %v, want nil", err)
			}

			// Unsupported OS space reporting returns nil rather than failing closed.
			availableDiskSpaceFn = func(string) (uint64, bool, error) { return 0, false, nil }
			if err := PreflightDiskSpace(ctx, dest, 1<<30); err != nil {
				t.Fatalf("unsupported PreflightDiskSpace err = %v, want nil", err)
			}

			// Simulated disk-full during os.Link cleans up scratch and leaves zero output.
			diskFullErr := io.ErrShortWrite
			linkFileFn = func(_, _ string) error { return diskFullErr }
			stageDir, cleanup, err := CreatePrivateStagingDir(ctx, dest, ".planfi-diskfull-")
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

			err = PublishPrivateFile(ctx, stagedPath, dest)
			if !errors.Is(err, diskFullErr) {
				t.Fatalf("disk-full PublishPrivateFile err = %v, want %v", err, diskFullErr)
			}
			if errors.Is(err, ErrAlreadyExists) {
				t.Fatalf("disk-full error must not be misclassified as ErrAlreadyExists: %v", err)
			}
			_ = cleanup()
			if _, statErr := os.Lstat(dest); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("destination created on disk-full error: %v", statErr)
			}
			assertNoLeftoverStaging(t, parent, ".planfi-diskfull-")
		})

		t.Run("staged tree containing symlink is rejected and cleaned up", func(t *testing.T) {
			parent := t.TempDir()
			destDir := filepath.Join(parent, "symlink-staged")
			stageDir, cleanup, err := CreatePrivateStagingDir(ctx, destDir, ".planfi-sym-")
			if err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(parent, "outside.txt")
			if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(stageDir, "escape.txt")); err != nil {
				_ = cleanup()
				if runtime.GOOS == "windows" {
					t.Skipf("symlink creation unavailable on unprivileged Windows: %v", err)
				}
				t.Fatal(err)
			}
			if err := PublishPrivateDir(ctx, stageDir, destDir); err == nil {
				t.Fatal("expected PublishPrivateDir to reject symlink in staged tree")
			}
			if _, statErr := os.Lstat(stageDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("staging dir left behind after rejecting symlink tree: %v", statErr)
			}
			_ = cleanup()
			if _, statErr := os.Lstat(destDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("destination created for staged symlink tree: %v", statErr)
			}
			assertNoLeftoverStaging(t, parent, ".planfi-sym-")
		})
	})
}
