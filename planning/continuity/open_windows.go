//go:build windows

package continuity

import "os"

func openBundleFileNonBlocking(path string) (*os.File, error) {
	return os.Open(path)
}
