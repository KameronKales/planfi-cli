//go:build !windows && !darwin

package storage

import (
	"os"
	"path/filepath"
)

func createPrivateStagingDir(parentDir, pattern string) (string, error) {
	return os.MkdirTemp(parentDir, pattern)
}

func createPrivateStagingFile(stageDir, name string) (*os.File, error) {
	fullPath := filepath.Join(stageDir, name)
	return os.OpenFile(fullPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
}

func protectPrivateFileFDPlatform(*os.File, string) error {
	return nil
}

func protectPrivatePathPlatform(string, string, uint32) error {
	return nil
}

func verifyPrivateAccessPlatform(string, string) error {
	return nil
}
