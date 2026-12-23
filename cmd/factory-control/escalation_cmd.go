package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/factorycontrol"
)

func runEvaluateEscalation(
	fixturePath, repo, apiURL string,
	issueNum int,
	epochsPath, policyPath string,
	includeP0 bool,
	format, outputPath string,
	failOnDeadlock bool,
	stdout, stderr io.Writer,
) int {
	fmtNorm := strings.ToLower(strings.TrimSpace(format))
	switch fmtNorm {
	case "", "json", "markdown", "md":
	default:
		fmt.Fprintf(stderr, "factory-control: unsupported --format %q (use json or markdown)\n", format)
		return 2
	}
	if (fixturePath == "" && repo == "") || (fixturePath != "" && repo != "") {
		fmt.Fprintln(stderr, "factory-control: evaluate-escalation requires exactly one of --fixture FILE or --repo OWNER/REPO")
		return 2
	}
	if issueNum < 0 {
		fmt.Fprintf(stderr, "factory-control: invalid --issue %d\n", issueNum)
		return 2
	}

	policy := factorycontrol.DefaultEscalationPolicy()
	policyExplicit := false
	if strings.TrimSpace(policyPath) != "" {
		raw, err := os.ReadFile(policyPath)
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: read --policy: %v\n", err)
			return 1
		}
		if err := json.Unmarshal(raw, &policy); err != nil {
			fmt.Fprintf(stderr, "factory-control: invalid --policy JSON: %v\n", err)
			return 2
		}
		if err := factorycontrol.ValidateEscalationPolicy(policy); err != nil {
			fmt.Fprintf(stderr, "factory-control: %v\n", err)
			return 2
		}
		policyExplicit = true
	}

	var exportOverride *factorycontrol.ControllerObservationExport
	if strings.TrimSpace(epochsPath) != "" {
		raw, err := os.ReadFile(epochsPath)
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: read --epochs: %v\n", err)
			return 1
		}
		var exp factorycontrol.ControllerObservationExport
		if err := json.Unmarshal(raw, &exp); err != nil {
			fmt.Fprintf(stderr, "factory-control: invalid --epochs JSON: %v\n", err)
			return 2
		}
		if exp.Schema != "" && exp.Schema != factorycontrol.ControllerObservationExportSchemaV1 {
			fmt.Fprintf(stderr, "factory-control: unsupported --epochs schema %q (want %q)\n", exp.Schema, factorycontrol.ControllerObservationExportSchemaV1)
			return 2
		}
		exportOverride = &exp
	}

	var snap factorycontrol.Snapshot
	var targetIssues []int
	if fixturePath != "" {
		raw, err := os.ReadFile(fixturePath)
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: read --fixture: %v\n", err)
			return 1
		}
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(raw, &probe); err != nil {
			fmt.Fprintf(stderr, "factory-control: invalid --fixture JSON: %v\n", err)
			return 2
		}
		if _, hasSnap := probe["snapshot"]; hasSnap {
			var wrapped factorycontrol.EscalationGoldenFixtureInput
			if err := json.Unmarshal(raw, &wrapped); err != nil {
				fmt.Fprintf(stderr, "factory-control: invalid golden fixture JSON: %v\n", err)
				return 2
			}
			if wrapped.Schema != "" && wrapped.Schema != factorycontrol.EscalationGoldenCorpusSchemaV1 {
				fmt.Fprintf(stderr, "factory-control: unsupported fixture schema %q\n", wrapped.Schema)
				return 2
			}
			snap = wrapped.Snapshot
			targetIssues = wrapped.TargetIssues
			if !policyExplicit && wrapped.Policy != nil {
				policy = *wrapped.Policy
			}
		} else {
			if err := json.Unmarshal(raw, &snap); err != nil {
				fmt.Fprintf(stderr, "factory-control: invalid snapshot JSON: %v\n", err)
				return 2
			}
		}
	} else {
		var opts factorycontrol.EscalationSnapshotOptions
		if issueNum > 0 {
			opts.TargetIssues = []int{issueNum}
		}
		fetched, err := loadSnapshotWithFetch(context.Background(), "", repo, apiURL, func(client *factorycontrol.GitHubClient) (factorycontrol.Snapshot, error) {
			return client.FetchEscalationSnapshot(context.Background(), repo, opts)
		})
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: fetch escalation snapshot: %v\n", err)
			return 1
		}
		snap = fetched
	}

	if err := factorycontrol.ValidateEscalationPolicy(policy); err != nil {
		fmt.Fprintf(stderr, "factory-control: %v\n", err)
		return 2
	}

	export := exportOverride
	if export == nil {
		export = snap.ControllerExport
	}
	if export != nil && export.Schema != "" && export.Schema != factorycontrol.ControllerObservationExportSchemaV1 {
		fmt.Fprintf(stderr, "factory-control: unsupported controller_export schema %q\n", export.Schema)
		return 2
	}

	if issueNum > 0 {
		found := false
		for _, iss := range snap.Issues {
			if iss.Number == issueNum {
				found = true
				break
			}
		}
		if !found {
			fmt.Fprintf(stderr, "factory-control: issue #%d not found in snapshot\n", issueNum)
			return 2
		}
	}

	report, err := factorycontrol.EvaluateReviewEscalation(snap, export, policy)
	if err != nil {
		fmt.Fprintf(stderr, "factory-control: evaluate-escalation: %v\n", err)
		return 2
	}
	report.DryRun = true

	if issueNum > 0 {
		filtered := make([]factorycontrol.EscalationIssueRow, 0, 1)
		for _, row := range report.Issues {
			if row.Issue == issueNum {
				filtered = append(filtered, row)
			}
		}
		report.Issues = filtered
	} else if len(targetIssues) > 0 {
		want := make(map[int]bool, len(targetIssues))
		for _, n := range targetIssues {
			want[n] = true
		}
		filtered := make([]factorycontrol.EscalationIssueRow, 0, len(targetIssues))
		for _, row := range report.Issues {
			if want[row.Issue] {
				filtered = append(filtered, row)
			}
		}
		report.Issues = filtered
	}

	if includeP0 || failOnDeadlock {
		p0 := factorycontrol.EvaluatePriorityP0Gate(snap, export, report.Issues)
		report.PriorityP0 = &p0
	}

	exitCode := 0
	if failOnDeadlock && report.PriorityP0 != nil && report.PriorityP0.GateState == factorycontrol.P0GateStateDeadlocked {
		exitCode = 2
	}

	if fmtNorm == "markdown" || fmtNorm == "md" {
		rendered := factorycontrol.FormatEscalationMarkdown(report)
		if outputPath != "" {
			if err := os.WriteFile(outputPath, []byte(rendered), 0o600); err != nil {
				fmt.Fprintf(stderr, "factory-control: write output: %v\n", err)
				return 1
			}
		}
		_, _ = io.WriteString(stdout, rendered)
		return exitCode
	}
	return writeJSONOutput(report, outputPath, stdout, stderr, exitCode)
}
