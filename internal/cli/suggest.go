package cli

import (
	"fmt"
	"strings"
)

// UnknownName suggests a command only when one registered name is a close
// match. Prefix and listing contain trusted command names supplied by the caller.
func UnknownName(kind, name, prefix string, names []string, listing string) error {
	needle := strings.ToLower(strings.ReplaceAll(name, "_", "-"))
	best := ""
	ambiguous := false
	for _, candidate := range names {
		if needle == candidate {
			best = candidate
			ambiguous = false
			break
		}
		if len(needle) >= 3 && oneEdit(needle, candidate) {
			if best != "" && best != candidate {
				ambiguous = true
			}
			best = candidate
		}
	}
	if best != "" && !ambiguous {
		return fmt.Errorf("unknown %s %q; did you mean %s %s? See %s", kind, name, prefix, best, listing)
	}
	return fmt.Errorf("unknown %s %q; see %s", kind, name, listing)
}

// Command names are ASCII. Skip their common prefix, then compare the suffix
// after one insertion, deletion, substitution or adjacent transposition.
func oneEdit(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) > 1 {
		return false
	}
	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	if len(a) < len(b) {
		return a[i:] == b[i+1:]
	}
	if i == len(a) {
		return true
	}
	return a[i+1:] == b[i+1:] || (i+1 < len(a) && a[i] == b[i+1] && a[i+1] == b[i] && a[i+2:] == b[i+2:])
}
