//go:build !windows

package cli

import (
	"os"
	"syscall"
)

func openPassphraseFileNonBlocking(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
