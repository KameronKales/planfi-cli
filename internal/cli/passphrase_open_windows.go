//go:build windows

package cli

import "os"

func openPassphraseFileNonBlocking(path string) (*os.File, error) {
	return os.Open(path)
}
