package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
)

const reviewHTMLStrictCSP = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'none'; img-src 'none'; connect-src 'none'; font-src 'none'; base-uri 'none'; form-action 'none'">`

func TestReviewHTMLFlagConflicts(t *testing.T) {
	c := isolatedCLI(t)
	c.must("", "data", "migrate", c.write("plan.json", example(t)))

	cases := []struct {
		name     string
		args     []string
		jsonMode bool
	}{
		{name: "global_json_with_html_flag", args: []string{"--json", "review", "--html"}, jsonMode: true},
		{name: "global_json_with_format_html", args: []string{"--json", "review", "-format", "html"}, jsonMode: true},
		{name: "html_with_format_json", args: []string{"review", "--html", "-format", "json"}},
		{name: "format_json_with_html", args: []string{"review", "-format", "json", "--html"}},
		{name: "html_with_format_text", args: []string{"review", "--html", "-format", "text"}},
		{name: "html_with_list", args: []string{"review", "--html", "-list"}},
		{name: "format_html_with_list", args: []string{"review", "-format", "html", "-list"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := cli.Run(context.Background(), tc.args, strings.NewReader(""), &out)
			if err == nil {
				t.Fatalf("expected ErrInvalidInput for %v, got nil (stdout: %s)", tc.args, out.String())
			}
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected planning.ErrInvalidInput for %v, got %v", tc.args, err)
			}
			if tc.jsonMode {
				var env struct {
					OK    bool `json:"ok"`
					Error *struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				if uerr := json.Unmarshal(out.Bytes(), &env); uerr != nil {
					t.Fatalf("decode json error envelope: %v (%s)", uerr, out.String())
				}
				if env.OK || env.Error == nil || env.Error.Code != "invalid_input" {
					t.Fatalf("expected invalid_input JSON error for %v, got %s", tc.args, out.String())
				}
			}
		})
	}
}

func TestReviewHTMLCLILiveKnownZeroUnavailableAndArchived(t *testing.T) {
	// 1. Missing Budget opening cash renders literally Unavailable (Case F-5).
	cMissing := isolatedCLI(t)
	cMissing.must("", "data", "migrate", cMissing.write("plan.json", example(t)))
	htmlMissing := cMissing.must("", "review", "--html", "-as-of", "2024-11-15")
	htmlFormatAlias := cMissing.must("", "review", "-format", "html", "-as-of", "2024-11-15")
	if htmlMissing != htmlFormatAlias {
		t.Fatalf("--html and -format html produced different documents")
	}
	for _, want := range []string{
		"<!doctype html>",
		reviewHTMLStrictCSP,
		`data-metric="budget-opening-cash">Unavailable</div>`,
		`data-metric="budget-closing-cash">Unavailable</div>`,
		`data-metric="reserve-lowest-cash">Unavailable</div>`,
		`Missing Budget opening cash`,
		`id="bills-empty"`,
		`<details class="completeness" id="domain-completeness">`,
		`data-section="cash_calendar"`,
		`data-section="healthcare_bridge"`,
		`data-section="household_risk"`,
		`data-section="goal_feasibility"`,
		`data-section="tax_year_position"`,
	} {
		if !strings.Contains(htmlMissing, want) {
			t.Fatalf("missing-cash HTML missing %q", want)
		}
	}
	if strings.Contains(strings.ToLower(htmlMissing), "<script") || strings.Contains(htmlMissing, "http://") || strings.Contains(htmlMissing, "https://") {
		t.Fatalf("HTML digest violated zero-script / zero-external-URL security posture")
	}

	// 2. Known $0.00 Budget opening cash renders literally $0.00 (Case F-5).
	cZero := isolatedCLI(t)
	cZero.must("", "data", "migrate", cZero.write("plan.json", example(t)))
	cZero.must(`{"as_of":"2024-11-01","cash_cents":0}`, "budget", "set-starting-cash", "-")
	htmlZero := cZero.must("", "review", "--html", "-as-of", "2024-11-15")
	for _, want := range []string{
		`data-metric="budget-opening-cash">$0.00</div>`,
		`data-metric="budget-closing-cash">$0.00</div>`,
		`data-metric="reserve-lowest-cash">$0.00</div>`,
		`data-metric="reserve-lowest-date">2024-11-15</div>`,
	} {
		if !strings.Contains(htmlZero, want) {
			t.Fatalf("known-$0.00 HTML missing %q", want)
		}
	}

	// 3. Complete live household with overdraft, upcoming 30-day bills, bill variance, -no-brief, -save, -show, and -replay.
	c := isolatedCLI(t)
	c.must("", "data", "migrate", c.write("plan.json", example(t)))
	c.must(`{"as_of":"2024-11-01","cash_cents":10000}`, "budget", "set-starting-cash", "-")
	c.must(`{"id":"internet","kind":"expense","name":"Internet","amount_cents":6500,"frequency":"once","start_date":"2024-11-05"}`, "budget", "save-entry", "-")
	c.must(`{"id":"tax","kind":"expense","name":"Tax Draft","amount_cents":15000,"frequency":"once","start_date":"2024-11-20"}`, "budget", "save-entry", "-")
	c.must(`{"id":"edge30","kind":"expense","name":"Day 30 Bill","amount_cents":2500,"frequency":"once","start_date":"2024-12-15"}`, "budget", "save-entry", "-")
	c.must(`{"id":"edge31","kind":"expense","name":"Day 31 Bill","amount_cents":9900,"frequency":"once","start_date":"2024-12-16"}`, "budget", "save-entry", "-")
	importReq := `{"destination":"checking","bankId":"b1","accountId":"a1","statement":"Date,Payee,Ref,Amount\n2024-11-05,Internet Autopay,fit-1,-80.07\n","csvMapping":{"accountType":"deposit","currency":"USD","dateFormat":"YYYY-MM-DD","dateColumn":"Date","payeeColumn":"Payee","referenceColumn":"Ref","amountColumn":"Amount"}}`
	c.must(importReq, "--json", "ops", "import-bank-statement")

	liveHTML := c.must("", "review", "--html", "-as-of", "2024-11-15", "-save")
	for _, want := range []string{
		reviewHTMLStrictCSP,
		`Saved immutable review`,
		`Reserve Breach / Projected Overdraft`,
		`<td>Tax Draft</td>`,
		`<td>Day 30 Bill</td>`,
		`Total (2 scheduled)`,
		`$175.00`,
		`data-priority-tier="liquidity_risk"`,
		`data-priority-tier="cash_flow_variance"`,
		`&#43;$15.07`,
		`<details class="completeness" id="domain-completeness">`,
	} {
		if !strings.Contains(liveHTML, want) {
			t.Fatalf("live HTML missing %q", want)
		}
	}
	if strings.Contains(liveHTML, "Day 31 Bill") {
		t.Fatalf("live HTML included bill beyond asOf+30d")
	}
	if strings.Index(liveHTML, `data-priority-tier="liquidity_risk"`) > strings.Index(liveHTML, `data-priority-tier="cash_flow_variance"`) {
		t.Fatalf("expected liquidity_risk before cash_flow_variance in HTML")
	}

	// -no-brief omits live opportunity brief while keeping cash flow and upcoming bills.
	noBriefHTML := c.must("", "review", "--html", "-as-of", "2024-11-15", "-no-brief")
	if !strings.Contains(noBriefHTML, `id="brief-omitted"`) ||
		strings.Contains(noBriefHTML, `id="domain-completeness"`) ||
		!strings.Contains(noBriefHTML, `<td>Tax Draft</td>`) {
		t.Fatalf("-no-brief HTML unexpected")
	}

	// Mutate live budget after saving review, then verify -show and -replay HTML omit live queries and render archived banner.
	c.must(`{"id":"later","kind":"expense","name":"Live Only Mutation Bill","amount_cents":33300,"frequency":"once","start_date":"2024-11-25"}`, "budget", "save-entry", "-")

	showHTML := c.must("", "review", "-show", "2024-11-15", "--html")
	for _, want := range []string{
		reviewHTMLStrictCSP,
		`id="archived-banner"`,
		`Archived Snapshot View (-show 2024-11-15)`,
		`Live monthly cash flow and 30-day reserve health queries are omitted`,
		`Live 14-domain opportunity brief is omitted for archived review snapshots`,
	} {
		if !strings.Contains(showHTML, want) {
			t.Fatalf("-show HTML missing %q", want)
		}
	}
	for _, omitted := range []string{"Live Only Mutation Bill", `id="domain-completeness"`, `data-metric="budget-opening-cash"`} {
		if strings.Contains(showHTML, omitted) {
			t.Fatalf("-show HTML unexpectedly ran live query content %q", omitted)
		}
	}

	replayHTML := c.must("", "review", "-replay", "2024-11-15", "-format", "html")
	for _, want := range []string{
		reviewHTMLStrictCSP,
		`id="archived-banner"`,
		`Archived Snapshot View (-replay 2024-11-15)`,
		`Verified against the saved results using frozen inputs.`,
	} {
		if !strings.Contains(replayHTML, want) {
			t.Fatalf("-replay HTML missing %q", want)
		}
	}
	if strings.Contains(replayHTML, "Live Only Mutation Bill") || strings.Contains(replayHTML, `id="domain-completeness"`) {
		t.Fatalf("-replay HTML unexpectedly included live queries")
	}

	// Archived HTML must not create a missing database file.
	absentDB := filepath.Join(c.dir, "absent-html.sqlite")
	for _, args := range [][]string{
		{"review", "-db", absentDB, "-show", "2024-11-15", "--html"},
		{"review", "-db", absentDB, "-replay", "2024-11-15", "--html"},
	} {
		if _, err := c.call("", args...); err == nil {
			t.Fatalf("expected error on absent DB for %v", args)
		}
		if _, err := os.Stat(absentDB); !os.IsNotExist(err) {
			t.Fatalf("archived HTML review created absent database: %v", err)
		}
	}
}

func TestReviewHTMLCLIScenarioBriefAndXSS(t *testing.T) {
	c := isolatedCLI(t)
	xssScenario := `plan-<script>alert(1)</script>" onmouseover="x`
	xssBill := `Cable <script>alert(1)</script>" onmouseover="x`

	// Create two non-default scenarios so live review MUST pass the resolved scenario ID
	// to OpportunityBriefRequest{AsOf, Scenario} to avoid ambiguous_scenario.
	planJSON := example(t)
	createReq := func(id string) string {
		b, err := json.Marshal(map[string]any{
			"scenario": id,
			"plan":     json.RawMessage(planJSON),
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	c.must(createReq(xssScenario), "--json", "ops", "create-scenario")
	c.must(createReq("alt-plan"), "--json", "ops", "create-scenario")
	c.must(`{"as_of":"2024-11-01","cash_cents":50000}`, "budget", "set-starting-cash", "-")

	entryPayload, err := json.Marshal(map[string]any{
		"id":           "cable",
		"kind":         "expense",
		"name":         xssBill,
		"amount_cents": 8500,
		"frequency":    "once",
		"start_date":   "2024-11-20",
	})
	if err != nil {
		t.Fatal(err)
	}
	c.must(string(entryPayload), "budget", "save-entry", "-")

	// Live HTML review with explicit -plan must escape XSS and resolve scenario in OpportunityBrief.
	outHTML := c.must("", "review", "-plan", xssScenario, "-as-of", "2024-11-15", "--html")
	if strings.Contains(strings.ToLower(outHTML), "<script") {
		t.Fatalf("CLI HTML digest contained unescaped <script> tag")
	}
	if strings.Contains(outHTML, `" onmouseover="x`) {
		t.Fatalf("CLI HTML digest contained unescaped attribute injection")
	}
	if strings.Contains(outHTML, "http://") || strings.Contains(outHTML, "https://") {
		t.Fatalf("CLI HTML digest contained external URL")
	}
	for _, want := range []string{
		reviewHTMLStrictCSP,
		`plan-&lt;script&gt;alert(1)&lt;/script&gt;&#34; onmouseover=&#34;x`,
		`Cable &lt;script&gt;alert(1)&lt;/script&gt;&#34; onmouseover=&#34;x`,
	} {
		if !strings.Contains(outHTML, want) {
			t.Fatalf("CLI HTML digest missing escaped value %q", want)
		}
	}
	if strings.Contains(outHTML, "ambiguous_scenario") {
		t.Fatalf("live HTML review failed to pass resolved scenario ID into OpportunityBrief:\n%s", outHTML)
	}

	// Live text review with explicit -plan must also pass resolved scenario ID into OpportunityBrief.
	outText := c.must("", "review", "-plan", "alt-plan", "-as-of", "2024-11-15")
	if strings.Contains(outText, "ambiguous_scenario") {
		t.Fatalf("live text review failed to pass resolved scenario ID into OpportunityBrief:\n%s", outText)
	}
}

func TestReviewHTMLCLIHouseholdRiskBrief(t *testing.T) {
	c := isolatedCLI(t)
	c.must("", "data", "migrate", c.write("plan.json", example(t)))
	c.must(`{"as_of":"2026-06-01","cash_cents":1000000}`, "budget", "set-starting-cash", "-")
	c.must(`{"id":"salary","kind":"income","name":"Salary","amount_cents":1500000,"frequency":"monthly","start_date":"2026-01-01"}`, "budget", "save-entry", "-")
	c.must(`{"id":"housing","kind":"expense","name":"Housing","amount_cents":500000,"frequency":"monthly","start_date":"2026-01-01"}`, "budget", "save-entry", "-")
	c.must(`{"effectiveAt":"2026-01-01","payload":{"id":"alex","kind":"person","displayName":"Alex"}}`, "--json", "ops", "save-household-entity")
	c.must(`{"effectiveAt":"2026-01-01","payload":{"id":"jordan","kind":"person","displayName":"Jordan"}}`, "--json", "ops", "save-household-entity")
	c.must(`{"effectiveAt":"2026-01-01","payload":{"id":"term-port","kind":"term_life","carrier":"TermCo","policyNumber":"TL-001","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"0.00"},"renewalDate":"2027-01-01","termEndDate":"2028-06-15","beneficiaries":{"primary":[{"entityId":"jordan","bps":10000}]}}}`, "--json", "ops", "save-insurance-policy")

	htmlOut := c.must("", "review", "--html", "-as-of", "2026-06-15")
	for _, want := range []string{
		reviewHTMLStrictCSP,
		`Live 14-Domain Opportunity Brief`,
		`data-priority-tier="liquidity_risk"`,
		`data-priority-tier="risk_protection"`,
		`<strong>Risk Protection</strong>`,
		`data-section="household_risk" data-status="ready"`,
		`<strong>Household Risk</strong>`,
		`planfi --json ops assess-household-risk`,
	} {
		if !strings.Contains(htmlOut, want) {
			t.Fatalf("household_risk review --html missing %q", want)
		}
	}
	if strings.Contains(strings.ToLower(htmlOut), "<script") || strings.Contains(htmlOut, "http://") || strings.Contains(htmlOut, "https://") {
		t.Fatalf("household_risk review --html violated zero-script / zero-external-URL security posture")
	}
}
