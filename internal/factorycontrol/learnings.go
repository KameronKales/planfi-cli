package factorycontrol

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	// MaxLearningsActiveEntries is the hard cap on active entries in docs/factory-learnings.md.
	MaxLearningsActiveEntries = 30
	// MaxLearningsLines is the hard cap on total lines in docs/factory-learnings.md.
	MaxLearningsLines = 150
)

// LedgerHealth captures telemetry stats for docs/factory-learnings.md.
type LedgerHealth struct {
	ActiveEntries         int `json:"active_entries"`
	PromotedEntries       int `json:"promoted_entries"`
	LineCount             int `json:"line_count"`
	OldestActiveEntryDays int `json:"oldest_active_entry_days"`
}

var (
	validLearningAreas = map[string]bool{
		"cli":       true,
		"planning":  true,
		"storage":   true,
		"invest":    true,
		"ci":        true,
		"packaging": true,
	}
	ledgerDateRe    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	ledgerPrivacyRe = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(?:ghp_[A-Za-z0-9_]{8,}|github_pat_[A-Za-z0-9_]{8,}|sk-[a-z0-9]{16,}|AKIA[0-9A-Z]{16})\b`),
		regexp.MustCompile(`\b(?:10\.\d{1,3}\.\d{1,3}\.\d{1,3}|192\.168\.\d{1,3}\.\d{1,3}|172\.(?:1[6-9]|2\d|3[01])\.\d{1,3}\.\d{1,3})\b`),
		regexp.MustCompile(`(?i)(?:/Users/[A-Za-z0-9._-]+|/home/[A-Za-z0-9._-]+|C:\\Users\\[A-Za-z0-9._-]+)`),
	}
)

// AuditLearningsLedger validates docs/factory-learnings.md against its hard
// line/entry caps, required column schema, and secret/household privacy rules,
// returning structured LedgerHealth telemetry.
func AuditLearningsLedger(path string, now time.Time) (LedgerHealth, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return LedgerHealth{}, fmt.Errorf("read learnings ledger: %w", err)
	}
	return auditLearningsContent(string(raw), now)
}

func auditLearningsContent(content string, now time.Time) (LedgerHealth, error) {
	trimmed := strings.TrimSuffix(content, "\n")
	lines := strings.Split(trimmed, "\n")
	if len(lines) > MaxLearningsLines {
		return LedgerHealth{}, fmt.Errorf("learnings ledger exceeds %d-line cap (%d lines)", MaxLearningsLines, len(lines))
	}
	for _, pat := range ledgerPrivacyRe {
		if m := pat.FindString(content); m != "" {
			return LedgerHealth{}, fmt.Errorf("learnings ledger contains disallowed private/secret pattern %q", m)
		}
	}

	var health LedgerHealth
	health.LineCount = len(lines)
	var oldestActive time.Time
	inTable := false
	parsedRows := 0

	for idx, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") {
			inTable = false
			continue
		}
		cells := splitMarkdownRow(line)
		if len(cells) != 5 {
			return LedgerHealth{}, fmt.Errorf("line %d: expected 5 table columns, got %d", idx+1, len(cells))
		}
		// Header row
		if strings.EqualFold(cells[0], "Date") && strings.EqualFold(cells[1], "Area") {
			inTable = true
			continue
		}
		// Separator row
		if inTable && strings.HasPrefix(cells[0], "---") {
			continue
		}
		if !inTable {
			continue
		}

		dateStr, area, trigger, rule, status := cells[0], cells[1], cells[2], cells[3], cells[4]
		if !ledgerDateRe.MatchString(dateStr) {
			return LedgerHealth{}, fmt.Errorf("line %d: invalid Date %q (expected YYYY-MM-DD)", idx+1, dateStr)
		}
		parsedDate, err := time.Parse("2006-01-02", dateStr)
		if err != nil {
			return LedgerHealth{}, fmt.Errorf("line %d: invalid Date %q: %w", idx+1, dateStr, err)
		}
		if !validLearningAreas[area] {
			return LedgerHealth{}, fmt.Errorf("line %d: invalid Area %q", idx+1, area)
		}
		if trigger == "" || rule == "" {
			return LedgerHealth{}, fmt.Errorf("line %d: Trigger/Symptom and Rule/Fix must be non-empty", idx+1)
		}

		switch {
		case status == "active":
			health.ActiveEntries++
			if oldestActive.IsZero() || parsedDate.Before(oldestActive) {
				oldestActive = parsedDate
			}
		case strings.HasPrefix(status, "promoted:") && len(strings.TrimPrefix(status, "promoted:")) > 0:
			health.PromotedEntries++
		default:
			return LedgerHealth{}, fmt.Errorf("line %d: invalid Promotion Status %q (expected active or promoted:<path>)", idx+1, status)
		}
		parsedRows++
	}

	if parsedRows == 0 {
		return LedgerHealth{}, fmt.Errorf("learnings ledger contains no structured entries")
	}
	if health.ActiveEntries > MaxLearningsActiveEntries {
		return LedgerHealth{}, fmt.Errorf("learnings ledger exceeds %d active entries (%d)", MaxLearningsActiveEntries, health.ActiveEntries)
	}
	if !oldestActive.IsZero() && !now.IsZero() {
		days := int(now.UTC().Sub(oldestActive).Hours() / 24)
		if days < 0 {
			days = 0
		}
		health.OldestActiveEntryDays = days
	}
	return health, nil
}

func splitMarkdownRow(line string) []string {
	inner := strings.TrimPrefix(line, "|")
	inner = strings.TrimSuffix(inner, "|")
	parts := strings.Split(inner, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}
