package cli

import (
	"slices"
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

func TestFormatOpsUsageDomainCoverage(t *testing.T) {
	usage := formatOpsUsage()
	lines := strings.Split(usage, "\n")

	orderIndex := make(map[string]int, len(opsUsageDomainOrder))
	for i, domain := range opsUsageDomainOrder {
		if prev, dup := orderIndex[domain]; dup {
			t.Fatalf("duplicate domain %q in opsUsageDomainOrder (indices %d and %d)", domain, prev, i)
		}
		orderIndex[domain] = i
	}

	for _, domain := range operationDomains {
		if _, ok := orderIndex[domain]; !ok {
			t.Errorf("domain %q in operationDomains is missing from opsUsageDomainOrder", domain)
		}
	}

	domainLine := make(map[string]int, len(operationDomains))
	for idx, line := range lines {
		if slices.Contains(operationDomains, line) {
			if _, exists := domainLine[line]; exists {
				t.Errorf("domain header %q appears more than once in formatOpsUsage()", line)
			}
			domainLine[line] = idx
		}
	}

	prevLine := -1
	for _, domain := range opsUsageDomainOrder {
		lineIdx, ok := domainLine[domain]
		if !ok {
			t.Errorf("domain %q in opsUsageDomainOrder is missing as a header in formatOpsUsage()", domain)
			continue
		}
		if lineIdx <= prevLine {
			t.Errorf("domain %q appeared at line %d, out of canonical opsUsageDomainOrder (previous line %d)", domain, lineIdx, prevLine)
		}
		prevLine = lineIdx
	}
}

func TestFormatOpsUsageGroupedAndSortedByDomain(t *testing.T) {
	usage := formatOpsUsage()
	domainSet := make(map[string]bool, len(operationDomains))
	for _, d := range operationDomains {
		domainSet[d] = true
	}

	opsByDomain := make(map[string][]string)
	currentDomain := ""
	for _, line := range strings.Split(usage, "\n") {
		if domainSet[line] {
			currentDomain = line
			continue
		}
		if line == "" {
			currentDomain = ""
			continue
		}
		if currentDomain == "" {
			continue
		}
		// Operation lines start with exactly two leading spaces followed by the operation name.
		// Indented footnote continuation lines start with four or more spaces.
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") {
			fields := strings.Fields(line)
			if len(fields) > 0 {
				opsByDomain[currentDomain] = append(opsByDomain[currentDomain], fields[0])
			}
		}
	}

	// Verify alphabetical sorting within each domain section.
	for domain, names := range opsByDomain {
		if !slices.IsSorted(names) {
			t.Errorf("operations in domain %q are not sorted alphabetically: %v", domain, names)
		}
	}

	// Verify every registered operation appears under its own domain header.
	opDomainFound := make(map[string]string, len(operationDefinitions))
	for domain, names := range opsByDomain {
		for _, name := range names {
			if prev, dup := opDomainFound[name]; dup {
				t.Errorf("operation %q appeared under multiple domains (%q and %q) in formatOpsUsage()", name, prev, domain)
			}
			opDomainFound[name] = domain
		}
	}
	for _, op := range operationDefinitions {
		gotDomain, ok := opDomainFound[op.Name]
		if !ok {
			t.Errorf("registered operation %q (domain %q) not found under any domain header in formatOpsUsage()", op.Name, op.Domain)
			continue
		}
		if gotDomain != op.Domain {
			t.Errorf("registered operation %q appeared under domain %q, want %q", op.Name, gotDomain, op.Domain)
		}
	}
}

func TestFormatOpsUsageFootnotesValidAndRendered(t *testing.T) {
	registered := make(map[string]bool, len(operationDefinitions))
	for _, op := range operationDefinitions {
		registered[op.Name] = true
	}

	for opName, notes := range opsUsageFootnotes {
		if !registered[opName] {
			t.Errorf("opsUsageFootnotes key %q does not exist in operationDefinitions", opName)
		}
		if len(notes) == 0 {
			t.Errorf("opsUsageFootnotes key %q has no footnote lines", opName)
		}
	}

	requiredFootnoteOps := []string{
		"forecast",
		"saved-forecast-receipt",
		"use-budget-cash",
		"project-cash-calendar",
		"preview-bank-statement",
	}
	for _, opName := range requiredFootnoteOps {
		if len(opsUsageFootnotes[opName]) == 0 {
			t.Errorf("expected custom footnotes for %q in opsUsageFootnotes", opName)
		}
	}

	usage := formatOpsUsage()
	lines := strings.Split(usage, "\n")
	for opName, notes := range opsUsageFootnotes {
		prefix := "  " + opName + " "
		opIdx := -1
		for i, line := range lines {
			if strings.HasPrefix(line, prefix) {
				opIdx = i
				break
			}
		}
		if opIdx < 0 {
			t.Errorf("operation %q with footnotes not found in formatOpsUsage()", opName)
			continue
		}
		for j, note := range notes {
			idx := opIdx + 1 + j
			if idx >= len(lines) || strings.TrimSpace(lines[idx]) != note {
				got := "<EOF>"
				if idx < len(lines) {
					got = lines[idx]
				}
				t.Errorf("footnote %d for %q: got line %q, want %q", j, opName, got, note)
			}
		}
	}
}

func TestFormatOpsUsageNoAdditionalFallback(t *testing.T) {
	usage := formatOpsUsage()
	if strings.Contains(usage, "Additional registered operations") {
		t.Errorf("formatOpsUsage() must not contain the legacy 'Additional registered operations' fallback section")
	}
	if !strings.HasPrefix(usage, opsUsageHeader) {
		t.Errorf("formatOpsUsage() does not start with opsUsageHeader")
	}
	if !strings.HasSuffix(usage, opsUsageFooter) {
		t.Errorf("formatOpsUsage() does not end with opsUsageFooter")
	}
}
