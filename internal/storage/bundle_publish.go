package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

var (
	// ErrAlreadyExists reports that a publication destination already exists
	// (regular file, symlink, or directory) and was left untouched.
	ErrAlreadyExists = errors.New("destination already exists")

	// ErrPrivatePublishUnavailable reports that the host platform or target
	// filesystem does not enforce owner-only permissions/ACLs or does not
	// support atomic no-replace publication.
	ErrPrivatePublishUnavailable = errors.New("private atomic no-replace publication is unavailable on this platform or filesystem")

	// ErrInsufficientDiskSpace reports that OS-reported free space on the
	// destination filesystem is below the required threshold.
	ErrInsufficientDiskSpace = errors.New("insufficient available disk space")
)

// Package-level seams allow deterministic tests for filesystem/OS failure modes
// without weakening production behavior.
var (
	createPrivateStagingDirFn  = createPrivateStagingDir
	createPrivateStagingFileFn = createPrivateStagingFile
	protectPrivateDirFn        = protectPrivateDir
	protectPrivateFileFn       = protectPrivateFile
	protectPrivateFilePathFn   = protectPrivateFilePath
	linkFileFn                 = os.Link
	publishPrivateDirAtomicFn  = publishPrivateDirAtomic
	syncFileFn                 = syncPrivateFile
	syncDirFn                  = syncDir
	availableDiskSpaceFn       = availableDiskSpace
	removePrivateFileFn        = removePrivateFile
	removePrivateTreeFn        = removePrivateTree
)

func noopCleanup() error { return nil }

// CreatePrivateStagingDir creates a new owner-only sibling staging directory
// inside filepath.Dir(destination), verifies private permissions/ACLs, and
// returns its absolute path together with an idempotent cleanup function.
//
// On error or context cancellation, no staging directory is left behind.
func CreatePrivateStagingDir(ctx context.Context, destination, prefix string) (string, func() error, error) {
	if err := ctx.Err(); err != nil {
		return "", noopCleanup, err
	}
	destAbs, err := resolveLocalPublishPath(destination, "destination")
	if err != nil {
		return "", noopCleanup, err
	}
	parentDir := filepath.Dir(destAbs)
	parentInfo, err := os.Stat(parentDir)
	if err != nil {
		return "", noopCleanup, fmt.Errorf("staging parent directory: %w", err)
	}
	if !parentInfo.IsDir() {
		return "", noopCleanup, fmt.Errorf("staging parent is not a directory")
	}

	pattern := strings.TrimSpace(prefix)
	if pattern == "" {
		pattern = ".planfi-stage-"
	}
	if strings.ContainsAny(pattern, `/\`) || strings.Contains(pattern, "..") {
		return "", noopCleanup, fmt.Errorf("invalid staging prefix")
	}
	if !strings.HasSuffix(pattern, "*") {
		pattern += "*"
	}

	dir, err := createPrivateStagingDirFn(parentDir, pattern)
	if err != nil {
		return "", noopCleanup, fmt.Errorf("create private staging directory: %w", err)
	}
	cleanup := func() error {
		return removePrivateTreeFn(dir)
	}

	if err := protectPrivateDirFn(dir, "staging"); err != nil {
		if rmErr := cleanup(); rmErr != nil {
			return "", noopCleanup, errors.Join(err, fmt.Errorf("cleanup staging directory: %w", rmErr))
		}
		return "", noopCleanup, err
	}
	if err := ctx.Err(); err != nil {
		if rmErr := cleanup(); rmErr != nil {
			return "", noopCleanup, errors.Join(err, fmt.Errorf("cleanup staging directory: %w", rmErr))
		}
		return "", noopCleanup, err
	}
	return dir, cleanup, nil
}

// CreatePrivateStagingFile creates an exclusive owner-only file inside stageDir
// and verifies private permissions/ACLs before returning the open handle.
//
// On error or context cancellation, any created file is closed and removed.
func CreatePrivateStagingFile(ctx context.Context, stageDir, name string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return nil, errors.New("invalid staging file name")
	}
	stageAbs, err := resolveLocalPublishPath(stageDir, "staging directory")
	if err != nil {
		return nil, err
	}
	fullPath := filepath.Join(stageAbs, name)
	file, err := createPrivateStagingFileFn(stageAbs, name)
	if err != nil {
		return nil, fmt.Errorf("create private staging file: %w", err)
	}
	if err := protectPrivateFileFn(file, "staging"); err != nil {
		_ = file.Close()
		if rmErr := removePrivateFileFn(fullPath); rmErr != nil {
			return nil, errors.Join(err, fmt.Errorf("cleanup staging file: %w", rmErr))
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = file.Close()
		if rmErr := removePrivateFileFn(fullPath); rmErr != nil {
			return nil, errors.Join(err, fmt.Errorf("cleanup staging file: %w", rmErr))
		}
		return nil, err
	}
	return file, nil
}

// PreflightDiskSpace checks OS-reported free space on the filesystem containing
// destination (or its parent directory). When the OS reports available bytes
// and available < requiredBytes, it returns ErrInsufficientDiskSpace. When the
// OS or filesystem does not report free space, it returns nil so callers rely
// on streaming write and sync error handling.
func PreflightDiskSpace(ctx context.Context, destination string, requiredBytes uint64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	destAbs, err := resolveLocalPublishPath(destination, "destination")
	if err != nil {
		return err
	}
	if requiredBytes == 0 {
		return nil
	}
	targetDir := destAbs
	info, statErr := os.Stat(destAbs)
	if statErr != nil || !info.IsDir() {
		targetDir = filepath.Dir(destAbs)
	}
	available, supported, err := availableDiskSpaceFn(targetDir)
	if err != nil {
		return fmt.Errorf("preflight disk space: %w", err)
	}
	if !supported {
		return nil
	}
	if available < requiredBytes {
		return fmt.Errorf("preflight disk space: need %d bytes, %d bytes available: %w",
			requiredBytes, available, ErrInsufficientDiskSpace)
	}
	return nil
}

// PublishPrivateFile verifies owner-only permissions/ACLs on stagedFile, syncs
// it to storage, and atomically publishes it to destination via an exclusive
// hard link (os.Link) without replacing any pre-existing file, symlink, or
// directory.
//
// stagedFile is always removed before PublishPrivateFile returns (whether
// publication succeeds, loses a race, fails, or is canceled), unless stagedFile
// and destination refer to the same filesystem entry. Callers that created a
// sibling staging directory should still invoke its cleanup function.
func PublishPrivateFile(ctx context.Context, stagedFile, destination string) (retErr error) {
	srcAbs, err := resolveLocalPublishPath(stagedFile, "staged file")
	if err != nil {
		return err
	}
	destAbs, err := resolveLocalPublishPath(destination, "destination")
	if err != nil {
		return err
	}
	if srcAbs == destAbs {
		return errors.New("staged file and destination must differ")
	}

	srcInfo, err := os.Lstat(srcAbs)
	if err != nil {
		return fmt.Errorf("stat staged file: %w", err)
	}
	reparse, err := isReparsePoint(srcAbs)
	if err != nil {
		return fmt.Errorf("inspect staged file: %w", err)
	}
	if reparse || srcInfo.Mode()&os.ModeSymlink != 0 || !srcInfo.Mode().IsRegular() {
		return errors.New("staged path is not a regular file")
	}
	ensureFileIdentityLoaded(srcInfo)

	// Guard against non-lexical aliases (case-insensitive spellings, symlinked
	// parent paths, or hard links to the same entry) before mutating permissions
	// or taking destructive cleanup ownership.
	if destInfo, lstatErr := os.Lstat(destAbs); lstatErr == nil && os.SameFile(srcInfo, destInfo) {
		return errors.New("staged file and destination must differ")
	}

	defer func() {
		if rmErr := removePrivateFileFn(srcAbs); rmErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("cleanup staged file: %w", rmErr))
		}
	}()

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := protectPrivateFilePathFn(srcAbs, "publish"); err != nil {
		return err
	}
	if err := syncFileFn(srcAbs); err != nil {
		return fmt.Errorf("sync staged file: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := linkFileFn(srcAbs, destAbs); err != nil {
		return classifyLinkError(err, destAbs)
	}
	if err := syncDirFn(filepath.Dir(destAbs)); err != nil {
		syncErr := fmt.Errorf("sync destination parent directory: %w", err)
		if rbErr := rollbackPublishedFile(destAbs, srcInfo); rbErr != nil {
			return errors.Join(syncErr, rbErr)
		}
		return syncErr
	}
	return nil
}

// PublishPrivateDir verifies owner-only permissions/ACLs across the entire
// stagedDir tree, syncs all staged files and directories, and atomically
// publishes stagedDir to destination without replacing any pre-existing file,
// symlink, or directory (including empty directories).
//
// On any error or context cancellation, stagedDir is removed and destination
// remains completely untouched (unless stagedDir and destination refer to the
// same or nested filesystem entry, which is rejected before any mutation or
// cleanup registration).
func PublishPrivateDir(ctx context.Context, stagedDir, destination string) (retErr error) {
	srcAbs, err := resolveLocalPublishPath(stagedDir, "staged directory")
	if err != nil {
		return err
	}
	destAbs, err := resolveLocalPublishPath(destination, "destination")
	if err != nil {
		return err
	}
	if srcAbs == filepath.Dir(srcAbs) || destAbs == filepath.Dir(destAbs) {
		return errors.New("cannot publish to or from filesystem root")
	}
	if srcAbs == destAbs {
		return errors.New("staged directory and destination must differ")
	}
	rel, relErr := filepath.Rel(srcAbs, destAbs)
	if relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("destination cannot be inside staged directory")
	}

	srcInfo, err := os.Lstat(srcAbs)
	if err != nil {
		return fmt.Errorf("stat staged directory: %w", err)
	}
	reparse, err := isReparsePoint(srcAbs)
	if err != nil {
		return fmt.Errorf("inspect staged directory: %w", err)
	}
	if reparse || srcInfo.Mode()&os.ModeSymlink != 0 || !srcInfo.IsDir() {
		return errors.New("staged path is not a directory")
	}
	ensureFileIdentityLoaded(srcInfo)

	// Guard against non-lexical aliases (case-insensitive spellings or symlinked
	// parent paths) referring to the same entry or a child inside stagedDir
	// before mutating permissions or taking destructive cleanup ownership.
	if err := verifyDistinctDirTarget(srcInfo, destAbs); err != nil {
		return err
	}

	published := false
	defer func() {
		if !published {
			if rmErr := removePrivateTreeFn(srcAbs); rmErr != nil {
				retErr = errors.Join(retErr, fmt.Errorf("cleanup staged directory: %w", rmErr))
			}
		}
	}()

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := protectAndSyncPrivateTree(ctx, srcAbs); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := publishPrivateDirAtomicFn(srcAbs, destAbs); err != nil {
		return err
	}
	published = true
	if err := syncDirFn(filepath.Dir(destAbs)); err != nil {
		syncErr := fmt.Errorf("sync destination parent directory: %w", err)
		if rbErr := rollbackPublishedDir(destAbs, srcInfo); rbErr != nil {
			return errors.Join(syncErr, rbErr)
		}
		return syncErr
	}
	return nil
}

func ensureFileIdentityLoaded(info os.FileInfo) {
	// On Windows, os.FileInfo loads volume/index identifiers lazily inside
	// os.SameFile. Calling SameFile(info, info) while the path still exists at
	// its original location caches identity before any atomic rename/move.
	_ = os.SameFile(info, info)
}

func verifyDistinctDirTarget(srcInfo os.FileInfo, destAbs string) error {
	cur := destAbs
	for {
		if curInfo, err := os.Lstat(cur); err == nil && os.SameFile(srcInfo, curInfo) {
			if cur == destAbs {
				return errors.New("staged directory and destination must differ")
			}
			return errors.New("destination cannot be inside staged directory")
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil
		}
		cur = parent
	}
}

func rollbackPublishedFile(destAbs string, expectedInfo os.FileInfo) error {
	destInfo, err := os.Lstat(destAbs)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("rollback destination file inspection: %w", err)
	}
	reparse, err := isReparsePoint(destAbs)
	if err != nil {
		return fmt.Errorf("rollback destination file inspection: %w", err)
	}
	if reparse || destInfo.Mode()&os.ModeSymlink != 0 || !destInfo.Mode().IsRegular() || !os.SameFile(expectedInfo, destInfo) {
		return errors.New("rollback skipped: destination identity changed after publish")
	}
	if err := removePrivateFileFn(destAbs); err != nil {
		return fmt.Errorf("rollback destination file: %w", err)
	}
	return nil
}

func rollbackPublishedDir(destAbs string, expectedInfo os.FileInfo) error {
	destInfo, err := os.Lstat(destAbs)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("rollback destination directory inspection: %w", err)
	}
	reparse, err := isReparsePoint(destAbs)
	if err != nil {
		return fmt.Errorf("rollback destination directory inspection: %w", err)
	}
	if reparse || destInfo.Mode()&os.ModeSymlink != 0 || !destInfo.IsDir() || !os.SameFile(expectedInfo, destInfo) {
		return errors.New("rollback skipped: destination identity changed after publish")
	}
	if err := removePrivateTreeFn(destAbs); err != nil {
		return fmt.Errorf("rollback destination directory: %w", err)
	}
	return nil
}

func removePrivateFile(path string) error {
	err := os.Remove(path)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	makeEntryRemovable(path, false)
	err = os.Remove(path)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func removePrivateTree(root string) error {
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := os.RemoveAll(root); err == nil {
		return nil
	}
	makeTreeRemovable(root)
	err := os.RemoveAll(root)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func makeTreeRemovable(path string) {
	info, err := os.Lstat(path)
	if err != nil {
		return
	}
	reparse, err := isReparsePoint(path)
	if err != nil || reparse || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	if !info.IsDir() {
		makeEntryRemovable(path, false)
		return
	}
	makeEntryRemovable(path, true)
	entries, err := os.ReadDir(path)
	if err != nil {
		return
	}
	for _, entry := range entries {
		makeTreeRemovable(filepath.Join(path, entry.Name()))
	}
}

func formatRandomStagingName(pattern string) (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate staging suffix: %w", err)
	}
	suffix := hex.EncodeToString(raw[:])
	if idx := strings.LastIndexByte(pattern, '*'); idx >= 0 {
		return pattern[:idx] + suffix + pattern[idx+1:], nil
	}
	return pattern + suffix, nil
}

func protectAndSyncPrivateTree(ctx context.Context, root string) error {
	var dirs []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		reparse, err := isReparsePoint(path)
		if err != nil {
			return err
		}
		if reparse || d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("staged tree contains unsupported link or reparse point")
		}
		if d.IsDir() {
			if err := protectPrivateDirFn(path, "publish"); err != nil {
				return err
			}
			dirs = append(dirs, path)
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("staged tree contains non-regular file")
		}
		if err := protectPrivateFilePathFn(path, "publish"); err != nil {
			return err
		}
		if err := syncFileFn(path); err != nil {
			return fmt.Errorf("sync staged file: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Sync directories bottom-up so nested entries are flushed before parent dirs.
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := syncDirFn(dirs[i]); err != nil {
			return fmt.Errorf("sync staged directory: %w", err)
		}
	}
	return nil
}

// IsReparsePoint reports whether path is a Windows reparse point (including
// symlinks, junctions, and mount points). On non-Windows platforms it returns
// false, nil because symlinks are detected via os.Lstat.
func IsReparsePoint(path string) (bool, error) {
	return isReparsePoint(path)
}

func resolveLocalPublishPath(raw, label string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", fmt.Errorf("%s path is required", label)
	}
	if Scheme(raw) != "" {
		return "", fmt.Errorf("%s must be a local filesystem path", label)
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("resolve %s path: %w", label, err)
	}
	return abs, nil
}

func syncPrivateFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	info, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		return statErr
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return errors.New("staged path is not a regular file")
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}
