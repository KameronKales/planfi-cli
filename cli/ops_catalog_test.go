package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/docs"
)

func TestOpsCatalogFilters(t *testing.T) {
	cfg := cli.Config{}
	type entry struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		Description     string `json:"description"`
		HouseholdAccess string `json:"householdAccess"`
		DeprecatedFor   string `json:"deprecatedFor,omitempty"`
	}
	catalog := func(args ...string) ([]entry, json.RawMessage) {
		t.Helper()
		raw := mustCommand(t, cfg, "", "", append([]string{"ops", "catalog"}, args...)...)
		var entries []entry
		if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
			t.Fatalf("ops catalog %v: err=%v raw=%s", args, err, string(raw))
		}
		return entries, raw
	}
	assertSorted := func(entries []entry) {
		t.Helper()
		for i := 1; i < len(entries); i++ {
			prev, cur := entries[i-1], entries[i]
			if prev.Domain > cur.Domain || (prev.Domain == cur.Domain && prev.Name >= cur.Name) {
				t.Fatalf("catalog not sorted at index %d: %+v then %+v", i, prev, cur)
			}
		}
	}
	hasName := func(entries []entry, name string) bool {
		for _, e := range entries {
			if e.Name == name {
				return true
			}
		}
		return false
	}

	all, allRaw := catalog()
	assertSorted(all)

	// AC-1: -access exact filtering & exhaustive partition.
	landmarks := map[string]string{
		"none":             "forecast",
		"read":             "budget-month",
		"write":            "save-entry",
		"action-dependent": "use-budget-cash",
	}
	seenByAccess := make(map[string]string, len(all))
	totalPartition := 0
	for _, mode := range []string{"none", "read", "write", "action-dependent"} {
		got, _ := catalog("-access", mode)
		assertSorted(got)
		if len(got) == 0 {
			t.Fatalf("-access %s returned empty list", mode)
		}
		if !hasName(got, landmarks[mode]) {
			t.Fatalf("-access %s missing expected operation %q", mode, landmarks[mode])
		}
		for _, e := range got {
			if e.HouseholdAccess != mode {
				t.Fatalf("-access %s returned operation %q with householdAccess %q", mode, e.Name, e.HouseholdAccess)
			}
			if prevMode, dup := seenByAccess[e.Name]; dup {
				t.Fatalf("operation %q appeared in both %q and %q", e.Name, prevMode, mode)
			}
			seenByAccess[e.Name] = mode
		}
		totalPartition += len(got)
	}
	if totalPartition != len(all) {
		t.Fatalf("partition count %d != total catalog count %d", totalPartition, len(all))
	}
	if _, emptyRaw := catalog("-access", ""); string(emptyRaw) != string(allRaw) {
		t.Fatal("-access '' should match unfiltered catalog")
	}

	// AC-2: -access fail-closed validation.
	for _, bad := range []string{"bogus", "READ", " read", "read,none"} {
		r, err := command(t, cfg, "", "", "ops", "catalog", "-access", bad)
		if err == nil || r.Error == nil || r.Error.Code != "invalid_input" {
			t.Fatalf("-access %q: expected invalid_input, got r=%+v err=%v", bad, r, err)
		}
		if !strings.Contains(r.Error.Message, "unknown access") || !strings.Contains(r.Error.Message, "none, read, write, action-dependent") {
			t.Fatalf("-access %q: unexpected error message %q", bad, r.Error.Message)
		}
	}
	if r, err := command(t, cfg, "", "", "ops", "catalog", "-access"); err == nil || r.Error == nil || r.Error.Code != "invalid_input" {
		t.Fatalf("-access missing arg: expected invalid_input, got r=%+v err=%v", r, err)
	}

	// AC-3: -exclude-deprecated filtering.
	canonical, _ := catalog("-exclude-deprecated")
	assertSorted(canonical)
	var expectedCanonical []entry
	for _, e := range all {
		if e.DeprecatedFor == "" {
			expectedCanonical = append(expectedCanonical, e)
		}
	}
	if len(canonical) != len(expectedCanonical) {
		t.Fatalf("-exclude-deprecated returned %d entries, want %d", len(canonical), len(expectedCanonical))
	}
	for i := range canonical {
		if canonical[i] != expectedCanonical[i] {
			t.Fatalf("-exclude-deprecated mismatch at %d: got %+v, want %+v", i, canonical[i], expectedCanonical[i])
		}
		if canonical[i].DeprecatedFor != "" {
			t.Fatalf("-exclude-deprecated returned deprecated entry %+v", canonical[i])
		}
	}
	deprecatedAliases := map[string]string{
		"bank-reconciliations":  "list-bank-reconciliations",
		"bank-transfers":        "list-bank-transfers",
		"budget-records":        "list-budget-records",
		"investment-valuations": "list-investment-valuations",
		"loan-register":         "get-loan-register",
		"merchant-rules":        "list-merchant-rules",
		"reimbursement-claims":  "list-reimbursement-claims",
	}
	for alias, replacement := range deprecatedAliases {
		if hasName(canonical, alias) {
			t.Errorf("-exclude-deprecated still contains deprecated alias %q", alias)
		}
		if !hasName(canonical, replacement) {
			t.Errorf("-exclude-deprecated missing canonical operation %q", replacement)
		}
	}
	if _, falseRaw := catalog("-exclude-deprecated=false"); string(falseRaw) != string(allRaw) {
		t.Fatal("-exclude-deprecated=false should match unfiltered catalog")
	}

	// AC-4: Filter composition & empty-match behavior.
	quotesWrite, _ := catalog("-domain", "quotes", "-access", "write")
	if len(quotesWrite) != 1 || quotesWrite[0].Name != "save-quotes" {
		t.Fatalf("-domain quotes -access write: got %+v", quotesWrite)
	}

	bankReadCanon, _ := catalog("-domain", "bank", "-access", "read", "-exclude-deprecated")
	assertSorted(bankReadCanon)
	var expectedBankReadCanon []entry
	for _, e := range all {
		if e.Domain == "bank" && e.HouseholdAccess == "read" && e.DeprecatedFor == "" {
			expectedBankReadCanon = append(expectedBankReadCanon, e)
		}
	}
	if len(bankReadCanon) != len(expectedBankReadCanon) {
		t.Fatalf("-domain bank -access read -exclude-deprecated: got %d entries, want %d", len(bankReadCanon), len(expectedBankReadCanon))
	}
	for i := range bankReadCanon {
		if bankReadCanon[i] != expectedBankReadCanon[i] {
			t.Fatalf("bank read canonical mismatch at %d: got %+v, want %+v", i, bankReadCanon[i], expectedBankReadCanon[i])
		}
	}
	for _, omitted := range []string{"bank-reconciliations", "bank-transfers", "merchant-rules"} {
		if hasName(bankReadCanon, omitted) {
			t.Errorf("bank read canonical unexpectedly contains %q", omitted)
		}
	}
	for _, retained := range []string{"list-bank-reconciliations", "list-bank-transfers", "list-merchant-rules"} {
		if !hasName(bankReadCanon, retained) {
			t.Errorf("bank read canonical missing %q", retained)
		}
	}

	bankTransfer, _ := catalog("-domain", "bank", "-access", "read", "-search", "transfer", "-exclude-deprecated")
	if !hasName(bankTransfer, "list-bank-transfers") || hasName(bankTransfer, "bank-transfers") {
		t.Fatalf("-domain bank -access read -search transfer -exclude-deprecated: got %+v", bankTransfer)
	}

	quotesNone, quotesNoneRaw := catalog("-domain", "quotes", "-access", "none")
	if len(quotesNone) != 0 || strings.TrimSpace(string(quotesNoneRaw)) != "[]" {
		t.Fatalf("-domain quotes -access none: expected empty JSON array [], got %s", string(quotesNoneRaw))
	}

	// AC-5: ops list parity and DB isolation.
	unusedDB := filepath.Join(t.TempDir(), "unused.sqlite")
	catFiltered := mustCommand(t, cfg, unusedDB, "", "ops", "catalog", "-access", "read", "-exclude-deprecated")
	listFiltered := mustCommand(t, cfg, unusedDB, "", "ops", "list", "-access", "read", "-exclude-deprecated")
	if string(catFiltered) != string(listFiltered) {
		t.Fatal("filtered ops list output differed from ops catalog")
	}
	if _, err := os.Stat(unusedDB); !os.IsNotExist(err) {
		t.Fatalf("ops catalog/list should not create DB %q", unusedDB)
	}

	// AC-6: Extra positional arg returns updated usage line.
	r, err := command(t, cfg, "", "", "ops", "catalog", "extra")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" ||
		!strings.Contains(r.Error.Message, "[-domain DOMAIN] [-access ACCESS] [-search TEXT] [-exclude-deprecated]") {
		t.Fatalf("extra arg: unexpected error r=%+v err=%v", r, err)
	}
}

func TestArchitectureMapReflectsOpsCatalog(t *testing.T) {
	raw := mustCommand(t, cli.Config{}, "", "", "ops", "catalog")
	var entries []struct {
		Name   string `json:"name"`
		Domain string `json:"domain"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil || len(entries) == 0 {
		t.Fatalf("ops catalog unmarshal: err=%v len=%d", err, len(entries))
	}

	domainSet := make(map[string]struct{})
	for _, e := range entries {
		domainSet[e.Domain] = struct{}{}
	}
	wantDomains := make([]string, 0, len(domainSet))
	for d := range domainSet {
		wantDomains = append(wantDomains, d)
	}
	sort.Strings(wantDomains)

	doc, err := docs.Read("architecture-map", false)
	if err != nil {
		t.Fatalf("docs.Read(architecture-map): %v", err)
	}

	wantDomainSummary := fmt.Sprintf("(%d domains;", len(wantDomains))
	if !strings.Contains(doc.Markdown, wantDomainSummary) {
		t.Fatalf("docs/architecture-map.md missing live catalog domain count %q", wantDomainSummary)
	}

	const tableHeading = "### Registered `ops` Domains"
	idx := strings.Index(doc.Markdown, tableHeading)
	if idx < 0 {
		t.Fatalf("docs/architecture-map.md missing heading %q", tableHeading)
	}
	section := doc.Markdown[idx+len(tableHeading):]
	if next := strings.Index(section, "\n### "); next >= 0 {
		section = section[:next]
	}

	var gotDomains []string
	for _, line := range strings.Split(section, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		cells := strings.Split(line, "|")
		if len(cells) < 3 {
			continue
		}
		cell := strings.TrimSpace(cells[1])
		if strings.HasPrefix(cell, "`") && strings.HasSuffix(cell, "`") && len(cell) > 2 {
			gotDomains = append(gotDomains, cell[1:len(cell)-1])
		}
	}

	if !reflect.DeepEqual(gotDomains, wantDomains) {
		t.Fatalf("docs/architecture-map.md registered ops domains = %v, want live catalog domains %v", gotDomains, wantDomains)
	}
}
