package engine

import (
	_ "embed"
	"strings"
)

//go:embed cmd/planfi/VERSION
var releaseVersion string

// Version returns the release of the engine compiled into the calling program.
func Version() string { return strings.TrimSpace(releaseVersion) }
