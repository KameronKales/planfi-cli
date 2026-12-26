package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/factorycontrol"
)

func runEvaluateRetries(
	fixturePath, repo, apiURL string,
	epochsPath, policyPath string,
	targetKey string,
	targetFlagSet bool,
	includeP0 bool,
	format, outputPath string,
	failOnQuarantine bool,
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
		fmt.Fprintln(stderr, "factory-control: evaluate-retries requires exactly one of --fixture FILE or --repo OWNER/REPO")
		return 2
	}

	normTarget := strings.ToLower(strings.TrimSpace(targetKey))
	if targetFlagSet && normTarget == "" {
		fmt.Fprintln(stderr, "factory-control: --target must be non-empty when specified")
		return 2
	}

	policy := factorycontrol.DefaultWorkItemRetryPolicy()
	policyExplicit := false
	if strings.TrimSpace(policyPath) != "" {
		raw, err := os.ReadFile(policyPath)
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: read --policy: %v\n", err)
			return 1
		}
		var parsed factorycontrol.WorkItemRetryPolicy
		if err := json.Unmarshal(raw, &parsed); err != nil {
			fmt.Fprintf(stderr, "factory-control: invalid --policy JSON: %v\n", err)
			return 2
		}
		if err := factorycontrol.ValidateWorkItemRetryPolicy(parsed); err != nil {
			fmt.Fprintf(stderr, "factory-control: %v\n", err)
			return 2
		}
		policy = parsed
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
	var wrappedTargets []string
	var wrappedIncludeP0 bool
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
			var wrapped factorycontrol.RetryGoldenFixtureInput
			if err := json.Unmarshal(raw, &wrapped); err != nil {
				fmt.Fprintf(stderr, "factory-control: invalid golden fixture JSON: %v\n", err)
				return 2
			}
			if wrapped.Schema != "" && wrapped.Schema != factorycontrol.RetryGoldenCorpusSchemaV1 {
				fmt.Fprintf(stderr, "factory-control: unsupported fixture schema %q (want %q)\n", wrapped.Schema, factorycontrol.RetryGoldenCorpusSchemaV1)
				return 2
			}
			snap = wrapped.Snapshot
			wrappedTargets = wrapped.TargetKeys
			wrappedIncludeP0 = wrapped.IncludeP0
			if !policyExplicit && wrapped.Policy != nil {
				policy = *wrapped.Policy
			}
		} else {
			if rawSchema, hasSchema := probe["schema"]; hasSchema {
				var schemaVal string
				if err := json.Unmarshal(rawSchema, &schemaVal); err != nil || (schemaVal != "" && schemaVal != factorycontrol.RetryGoldenCorpusSchemaV1) {
					fmt.Fprintf(stderr, "factory-control: unsupported fixture schema %q (want %q)\n", schemaVal, factorycontrol.RetryGoldenCorpusSchemaV1)
					return 2
				}
				fmt.Fprintln(stderr, "factory-control: golden fixture missing required snapshot object")
				return 2
			}
			if err := json.Unmarshal(raw, &snap); err != nil {
				fmt.Fprintf(stderr, "factory-control: invalid snapshot JSON: %v\n", err)
				return 2
			}
		}
	} else {
		var opts factorycontrol.EscalationSnapshotOptions
		if issNum := parseTargetIssueNumber(normTarget); issNum > 0 {
			opts.TargetIssues = []int{issNum}
		}
		fetched, err := loadSnapshotWithFetch(context.Background(), "", repo, apiURL, func(client *factorycontrol.GitHubClient) (factorycontrol.Snapshot, error) {
			return client.FetchEscalationSnapshot(context.Background(), repo, opts)
		})
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: fetch retry snapshot: %v\n", err)
			return 1
		}
		snap = fetched
	}

	if err := factorycontrol.ValidateWorkItemRetryPolicy(policy); err != nil {
		fmt.Fprintf(stderr, "factory-control: %v\n", err)
		return 2
	}

	export := exportOverride
	if export == nil {
		export = snap.ControllerExport
	}
	if export != nil && export.Schema != "" && export.Schema != factorycontrol.ControllerObservationExportSchemaV1 {
		fmt.Fprintf(stderr, "factory-control: unsupported controller_export schema %q (want %q)\n", export.Schema, factorycontrol.ControllerObservationExportSchemaV1)
		return 2
	}

	if normTarget != "" && !targetExistsInRetryInputs(normTarget, snap, export) {
		fmt.Fprintf(stderr, "factory-control: target %q not found in snapshot or controller export\n", targetKey)
		return 2
	}

	var filterTargets []string
	if normTarget != "" {
		filterTargets = []string{normTarget}
	} else if len(wrappedTargets) > 0 {
		filterTargets = wrappedTargets
	}

	report, err := factorycontrol.EvaluateWorkItemRetries(snap, factorycontrol.WorkItemRetryOptions{
		Policy:     &policy,
		Export:     export,
		TargetKeys: filterTargets,
		IncludeP0:  includeP0 || wrappedIncludeP0,
	})
	if err != nil {
		fmt.Fprintf(stderr, "factory-control: evaluate-retries: %v\n", err)
		return 2
	}
	if !report.DryRun {
		fmt.Fprintln(stderr, "factory-control: evaluate-retries invariant violated: report.dry_run must be true")
		return 2
	}

	exitCode := 0
	if failOnQuarantine {
		for _, d := range report.Decisions {
			if d.Quarantined {
				exitCode = 2
				break
			}
		}
	}

	if fmtNorm == "markdown" || fmtNorm == "md" {
		rendered := factorycontrol.FormatWorkItemRetryMarkdown(report)
		if outputPath != "" {
			if err := os.WriteFile(outputPath, []byte(rendered), 0o600); err != nil {
				fmt.Fprintf(stderr, "factory-control: write output: %v\n", err)
				return 1
			}
		}
		if _, err := io.WriteString(stdout, rendered); err != nil {
			fmt.Fprintf(stderr, "factory-control: write stdout: %v\n", err)
			return 1
		}
		return exitCode
	}
	return writeJSONOutput(report, outputPath, stdout, stderr, exitCode)
}

func parseTargetIssueNumber(normTarget string) int {
	if !strings.HasPrefix(normTarget, "issue-") {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimPrefix(normTarget, "issue-"))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func targetExistsInRetryInputs(normTarget string, snap factorycontrol.Snapshot, export *factorycontrol.ControllerObservationExport) bool {
	for _, iss := range snap.Issues {
		if iss.Number > 0 && fmt.Sprintf("issue-%d", iss.Number) == normTarget {
			return true
		}
	}
	if export != nil {
		for _, exec := range export.WorkItemExecutions {
			if strings.ToLower(strings.TrimSpace(exec.TargetKey)) == normTarget {
				return true
			}
			if exec.Issue > 0 && fmt.Sprintf("issue-%d", exec.Issue) == normTarget {
				return true
			}
		}
		for _, ep := range export.Epochs {
			if ep.Issue > 0 && fmt.Sprintf("issue-%d", ep.Issue) == normTarget {
				return true
			}
		}
		for _, rcpt := range export.DecisionReceipts {
			if rcpt.Issue > 0 && fmt.Sprintf("issue-%d", rcpt.Issue) == normTarget {
				return true
			}
		}
	}
	return false
}
