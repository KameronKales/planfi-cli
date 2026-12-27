package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/docs"
)

type guideEnvelope struct {
	APIVersion int             `json:"apiVersion"`
	OK         bool            `json:"ok"`
	Result     json.RawMessage `json:"result"`
	Error      *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type failReader struct{}

func (failReader) Read([]byte) (int, error) {
	return 0, errors.New("stdin must not be read")
}

func TestGuidePlainTextAlignmentAndSearch(t *testing.T) {
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"guide"}, nil, &out); err != nil {
		t.Fatalf("planfi guide: %v", err)
	}
	allGuides, err := docs.List(false)
	if err != nil {
		t.Fatalf("docs.List(false): %v", err)
	}
	maxWidth := 0
	for _, g := range allGuides {
		if w := utf8.RuneCountInString(g.Topic); w > maxWidth {
			maxWidth = w
		}
	}
	wantCol := maxWidth + 4
	rowCount := 0
	for _, line := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		if !strings.HasPrefix(line, "  ") {
			continue
		}
		g := allGuides[rowCount]
		rowCount++
		prefix := "  " + g.Topic
		if !strings.HasPrefix(line, prefix) {
			t.Fatalf("row %d = %q, want prefix %q", rowCount-1, line, prefix)
		}
		gap := strings.Index(line[len(prefix):], g.Title)
		if gap < 2 {
			t.Fatalf("row %s has <2 spaces gap: %q", g.Topic, line)
		}
		if col := utf8.RuneCountInString(line[:len(prefix)+gap]); col != wantCol {
			t.Fatalf("row %s title column = %d, want %d", g.Topic, col, wantCol)
		}
	}
	if rowCount != len(allGuides) {
		t.Fatalf("printed %d rows, want %d", rowCount, len(allGuides))
	}

	// Search case-insensitivity across body, topic, and examples.
	var lowerOut, upperOut bytes.Buffer
	if err := Run(context.Background(), []string{"guide", "-search", "wash sale"}, nil, &lowerOut); err != nil {
		t.Fatalf("guide -search wash sale: %v", err)
	}
	if err := Run(context.Background(), []string{"guide", "-search", "WASH SALE"}, nil, &upperOut); err != nil {
		t.Fatalf("guide -search WASH SALE: %v", err)
	}
	if lowerOut.String() != upperOut.String() {
		t.Fatalf("case-insensitive search output differs:\n%s\nvs\n%s", lowerOut.String(), upperOut.String())
	}
	if !strings.Contains(lowerOut.String(), "invest-brokerage") {
		t.Fatalf("wash sale search missing invest-brokerage:\n%s", lowerOut.String())
	}

	// Empty and whitespace search return full list with exit 0.
	for _, q := range []string{"", "   "} {
		out.Reset()
		if err := Run(context.Background(), []string{"guide", "-search", q}, nil, &out); err != nil {
			t.Fatalf("guide -search %q: %v", q, err)
		}
		if !strings.Contains(out.String(), "  start") || !strings.Contains(out.String(), "  operations") {
			t.Fatalf("guide -search %q missing expected topics", q)
		}
	}

	// Zero-match plain text exits 0 with clear message.
	out.Reset()
	if err := Run(context.Background(), []string{"guide", "-search", "zzznomatch999"}, nil, &out); err != nil {
		t.Fatalf("guide -search zzznomatch999: %v", err)
	}
	if got, want := out.String(), "No guides matching \"zzznomatch999\".\n"; got != want {
		t.Fatalf("zero-match output = %q, want %q", got, want)
	}

	out.Reset()
	if err := Run(context.Background(), []string{"guide", "example", "-search", "zzznomatch999"}, nil, &out); err != nil {
		t.Fatalf("guide example -search zzznomatch999: %v", err)
	}
	if got, want := out.String(), "No guide examples matching \"zzznomatch999\".\n"; got != want {
		t.Fatalf("example zero-match output = %q, want %q", got, want)
	}
}

func TestGuideJSONIndexAndSearch(t *testing.T) {
	decodeIndex := func(t *testing.T, args []string) (guideEnvelope, docs.GuideIndex, string) {
		t.Helper()
		var out bytes.Buffer
		if err := Run(context.Background(), args, nil, &out); err != nil {
			t.Fatalf("Run(%v): %v\nout=%s", args, err, out.String())
		}
		var env guideEnvelope
		if err := json.Unmarshal(out.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal envelope for %v: %v\nraw=%s", args, err, out.String())
		}
		if env.APIVersion != 1 || !env.OK || env.Error != nil {
			t.Fatalf("unexpected envelope for %v: %+v", args, env)
		}
		var idx docs.GuideIndex
		if err := json.Unmarshal(env.Result, &idx); err != nil {
			t.Fatalf("unmarshal GuideIndex for %v: %v\nresult=%s", args, err, string(env.Result))
		}
		return env, idx, out.String()
	}

	hasTopic := func(items []docs.GuideInfo, topic string) bool {
		for _, g := range items {
			if g.Topic == topic {
				return true
			}
		}
		return false
	}

	// 1. planfi --json guide
	_, idx, _ := decodeIndex(t, []string{"--json", "guide"})
	if idx.Kind != "guide" || len(idx.Guides) < 45 || idx.Guides[0].Topic != "start" {
		t.Fatalf("unexpected guide index: kind=%q len=%d first=%+v", idx.Kind, len(idx.Guides), idx.Guides[0])
	}
	if !hasTopic(idx.Guides, "architecture-principles") || !hasTopic(idx.Guides, "mission") {
		t.Fatalf("guide index missing architecture-principles or mission: %+v", idx.Guides)
	}
	for _, g := range idx.Guides {
		if g.Topic == "README" {
			t.Fatalf("guide index exposed README")
		}
		if strings.Contains(g.Title, "\r") || strings.HasPrefix(g.Title, "# ") {
			t.Fatalf("malformed title for %s: %q", g.Topic, g.Title)
		}
	}

	// 2. planfi --json guide -search "wash sale"
	_, washIdx, _ := decodeIndex(t, []string{"--json", "guide", "-search", "wash sale"})
	if washIdx.Kind != "guide" || !hasTopic(washIdx.Guides, "invest") || !hasTopic(washIdx.Guides, "invest-brokerage") {
		t.Fatalf("wash sale JSON index missing expected guides: %+v", washIdx)
	}

	// 3. planfi --json guide example
	_, exIdx, _ := decodeIndex(t, []string{"--json", "guide", "example"})
	if exIdx.Kind != "example" || len(exIdx.Guides) < 55 || !hasTopic(exIdx.Guides, "dated-household") {
		t.Fatalf("unexpected example index: kind=%q len=%d", exIdx.Kind, len(exIdx.Guides))
	}

	// 4. planfi --json guide example -search "529"
	_, ex529, _ := decodeIndex(t, []string{"--json", "guide", "example", "-search", "529"})
	if ex529.Kind != "example" || !hasTopic(ex529.Guides, "529-rollover-window") {
		t.Fatalf("example -search 529 missing 529-rollover-window: %+v", ex529)
	}

	// 5. planfi --json guide -search "zzznomatch999" -> literal []
	_, emptyIdx, rawEmpty := decodeIndex(t, []string{"--json", "guide", "-search", "zzznomatch999"})
	if emptyIdx.Kind != "guide" || len(emptyIdx.Guides) != 0 || !strings.Contains(rawEmpty, `"guides":[]`) {
		t.Fatalf("zero-match JSON = %s", rawEmpty)
	}

	// 6. planfi --json guide --help and planfi --json help guide
	_, helpFlagIdx, _ := decodeIndex(t, []string{"--json", "guide", "--help"})
	_, helpCmdIdx, _ := decodeIndex(t, []string{"--json", "help", "guide"})
	if helpFlagIdx.Kind != "guide" || len(helpFlagIdx.Guides) != len(idx.Guides) {
		t.Fatalf("--json guide --help mismatch")
	}
	if helpCmdIdx.Kind != "guide" || len(helpCmdIdx.Guides) != len(idx.Guides) {
		t.Fatalf("--json help guide mismatch")
	}
}

func TestGuideJSONSingleDocumentAndPlainParity(t *testing.T) {
	cases := []struct {
		name      string
		plainArgs []string
		jsonArgs  []string
		wantKind  string
		wantTopic string
	}{
		{"start", []string{"guide", "start"}, []string{"--json", "guide", "start"}, "guide", "start"},
		{"operations", []string{"guide", "operations"}, []string{"--json", "guide", "operations"}, "guide", "operations"},
		{"tax-year-position", []string{"guide", "tax-year-position"}, []string{"--json", "guide", "tax-year-position"}, "guide", "tax-year-position"},
		{"architecture-principles", []string{"guide", "architecture-principles"}, []string{"--json", "guide", "architecture-principles"}, "guide", "architecture-principles"},
		{"factory-retry-recovery", []string{"guide", "factory-retry-recovery"}, []string{"--json", "guide", "factory-retry-recovery"}, "guide", "factory-retry-recovery"},
		{"dated-household", []string{"guide", "example", "dated-household"}, []string{"--json", "guide", "example", "dated-household"}, "example", "dated-household"},
		{"household-reconciliation", []string{"guide", "example", "household-reconciliation"}, []string{"--json", "guide", "example", "household-reconciliation"}, "example", "household-reconciliation"},
		{"field-level-evidence-intake", []string{"guide", "example", "field-level-evidence-intake"}, []string{"--json", "guide", "example", "field-level-evidence-intake"}, "example", "field-level-evidence-intake"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var plainOut bytes.Buffer
			if err := Run(context.Background(), tc.plainArgs, nil, &plainOut); err != nil {
				t.Fatalf("plain Run(%v): %v", tc.plainArgs, err)
			}

			var jsonOut bytes.Buffer
			if err := Run(context.Background(), tc.jsonArgs, nil, &jsonOut); err != nil {
				t.Fatalf("json Run(%v): %v", tc.jsonArgs, err)
			}

			var env guideEnvelope
			if err := json.Unmarshal(jsonOut.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal envelope: %v", err)
			}
			if env.APIVersion != 1 || !env.OK || env.Error != nil {
				t.Fatalf("unexpected envelope: %+v", env)
			}
			var doc docs.GuideDocument
			if err := json.Unmarshal(env.Result, &doc); err != nil {
				t.Fatalf("unmarshal GuideDocument: %v", err)
			}
			if doc.Kind != tc.wantKind || doc.Topic != tc.wantTopic || doc.Title == "" {
				t.Fatalf("unexpected doc fields: %+v", doc)
			}
			if doc.Markdown != plainOut.String() {
				t.Fatalf("JSON markdown differs from plain-text output")
			}
		})
	}

	// planfi --json help guide operations == planfi --json guide operations
	var guideOut, helpOut bytes.Buffer
	if err := Run(context.Background(), []string{"--json", "guide", "operations"}, nil, &guideOut); err != nil {
		t.Fatalf("--json guide operations: %v", err)
	}
	if err := Run(context.Background(), []string{"--json", "help", "guide", "operations"}, nil, &helpOut); err != nil {
		t.Fatalf("--json help guide operations: %v", err)
	}
	if guideOut.String() != helpOut.String() {
		t.Fatalf("help guide operations envelope differs from guide operations")
	}
}

func TestGuideFailClosedErrors(t *testing.T) {
	badArgs := [][]string{
		{"guide", "nonexistent-topic-xyz"},
		{"guide", "example", "nonexistent-example-xyz"},
		{"guide", "dated-household"},
		{"guide", "example", "operations"},
		{"guide", "README"},
		{"guide", "../README"},
		{"guide", "walkthroughs/forecast"},
		{"guide", "."},
		{"guide", " start"},
		{"guide", "-bogus"},
		{"guide", "-search"},
		{"guide", "-search", "529", "operations"},
		{"guide", "a", "b"},
		{"guide", "example", "a", "b"},
	}

	for _, args := range badArgs {
		var plainOut bytes.Buffer
		if err := Run(context.Background(), args, nil, &plainOut); err == nil {
			t.Fatalf("plain Run(%v) succeeded, want error", args)
		}

		var jsonOut bytes.Buffer
		jsonArgs := append([]string{"--json"}, args...)
		err := Run(context.Background(), jsonArgs, nil, &jsonOut)
		if err == nil {
			t.Fatalf("json Run(%v) succeeded, want error", jsonArgs)
		}
		var env guideEnvelope
		if uerr := json.Unmarshal(jsonOut.Bytes(), &env); uerr != nil {
			t.Fatalf("unmarshal error envelope for %v: %v\nraw=%s", jsonArgs, uerr, jsonOut.String())
		}
		if env.APIVersion != 1 || env.OK || env.Error == nil {
			t.Fatalf("unexpected error envelope for %v: %+v", jsonArgs, env)
		}
		if env.Error.Code != "invalid_input" || strings.TrimSpace(env.Error.Message) == "" {
			t.Fatalf("error detail for %v = %+v, want code=invalid_input and non-empty message", jsonArgs, env.Error)
		}
	}
}

func TestGuideDatabaseAndStdinIsolation(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "must-not-exist.sqlite")
	invocations := []struct {
		args    []string
		wantErr bool
	}{
		{[]string{"--db", dbPath, "--json", "guide"}, false},
		{[]string{"--db", dbPath, "--json", "guide", "-search", "529"}, false},
		{[]string{"--db", dbPath, "--json", "guide", "operations"}, false},
		{[]string{"--db", dbPath, "--json", "guide", "bogus"}, true},
	}

	for _, tc := range invocations {
		var out bytes.Buffer
		err := Run(context.Background(), tc.args, failReader{}, &out)
		if tc.wantErr && err == nil {
			t.Fatalf("Run(%v) succeeded, want error", tc.args)
		}
		if !tc.wantErr && err != nil {
			t.Fatalf("Run(%v): %v", tc.args, err)
		}
		if _, statErr := os.Stat(dbPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("Run(%v) created or touched db %s (statErr=%v)", tc.args, dbPath, statErr)
		}
	}
}
