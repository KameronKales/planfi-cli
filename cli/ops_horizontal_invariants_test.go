package cli

import (
	"strings"
	"testing"
)

func TestAllRegisteredOpsVisibleInFormatOpsUsage(t *testing.T) {
	usage := formatOpsUsage()
	for _, op := range operationDefinitions {
		if !strings.Contains(usage, "  "+op.Name+" ") && !strings.Contains(usage, "  "+op.Name+"\n") {
			t.Errorf("registered operation %q (domain %q) is missing from formatOpsUsage()", op.Name, op.Domain)
		}
	}
}

func TestNoDuplicateRegisteredOpNames(t *testing.T) {
	seen := make(map[string]string, len(operationDefinitions))
	for _, op := range operationDefinitions {
		if prevDomain, exists := seen[op.Name]; exists {
			t.Errorf("duplicate registered operation name %q (domains %q and %q)", op.Name, prevDomain, op.Domain)
		}
		seen[op.Name] = op.Domain
	}
}
