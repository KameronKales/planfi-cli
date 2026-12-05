package factorycontrol

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const maxNestedAgentsLines = 60

var privateContextPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:ghp_[A-Za-z0-9_]{8,}|github_pat_[A-Za-z0-9_]{8,}|sk-[a-z0-9]{16,}|AKIA[0-9A-Z]{16})\b`),
	regexp.MustCompile(`\b(?:10\.\d{1,3}\.\d{1,3}\.\d{1,3}|192\.168\.\d{1,3}\.\d{1,3}|172\.(?:1[6-9]|2\d|3[01])\.\d{1,3}\.\d{1,3})\b`),
	regexp.MustCompile(`(?i)\.(?:internal|corp|lan|localdomain|ts\.net)\b`),
	regexp.MustCompile(`(?i)(?:/Users/[A-Za-z0-9._-]+|/home/[A-Za-z0-9._-]+|C:\\Users\\[A-Za-z0-9._-]+)`),
}

func validateAgentsFile(path string, maxLines int) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	content := string(raw)
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	if maxLines > 0 && len(lines) > maxLines {
		return &agentsBudgetError{path: path, lines: len(lines), limit: maxLines}
	}
	for _, pat := range privateContextPatterns {
		if match := pat.FindString(content); match != "" {
			return &agentsPrivacyError{path: path, match: match}
		}
	}
	return nil
}

type agentsBudgetError struct {
	path         string
	lines, limit int
}

func (e *agentsBudgetError) Error() string {
	return e.path + " exceeds nested AGENTS.md line budget"
}

type agentsPrivacyError struct {
	path, match string
}

func (e *agentsPrivacyError) Error() string {
	return e.path + " contains disallowed private reference: " + e.match
}

func TestNestedAgentsContextBudgetAndPrivacy(t *testing.T) {
	root := filepath.Join("..", "..")
	if err := validateAgentsFile(filepath.Join(root, "AGENTS.md"), 0); err != nil {
		t.Fatal(err)
	}

	nested := []string{
		"planning/AGENTS.md",
		"cli/AGENTS.md",
		"cmd/planfi/AGENTS.md",
		"internal/budget/AGENTS.md",
		"internal/invest/AGENTS.md",
		"internal/specialist/AGENTS.md",
		"internal/storage/AGENTS.md",
		"internal/validation/AGENTS.md",
	}
	for _, rel := range nested {
		if err := validateAgentsFile(filepath.Join(root, rel), maxNestedAgentsLines); err != nil {
			t.Fatal(err)
		}
	}

	// Negative control: oversized nested AGENTS.md must fail budget validation.
	oversized := filepath.Join(t.TempDir(), "AGENTS.md")
	var lines []string
	for i := 0; i < maxNestedAgentsLines+5; i++ {
		lines = append(lines, "- rule")
	}
	if err := os.WriteFile(oversized, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateAgentsFile(oversized, maxNestedAgentsLines); err == nil {
		t.Fatal("expected oversized nested AGENTS.md to fail line-budget check")
	}

	// Negative control: private IP/hostname/credential must fail privacy check.
	for _, sample := range []string{
		"Connect to 192.168.1.42",
		"Host db.prod.internal",
		"Token ghp_abcdefghijklmnopqrstuvwx",
		"Read /Users/alice/household.sqlite",
	} {
		bad := filepath.Join(t.TempDir(), "AGENTS.md")
		if err := os.WriteFile(bad, []byte(sample+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := validateAgentsFile(bad, maxNestedAgentsLines); err == nil {
			t.Fatalf("expected privacy check failure for %q", sample)
		}
	}
}
