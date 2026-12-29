//go:build !windows

package continuity

import (
	"os"
	"syscall"
)

func openBundleFileNonBlocking(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
