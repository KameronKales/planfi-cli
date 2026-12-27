package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/factorycontrol"
)

// runArchMetrics executes the strictly read-only `factory-control arch-metrics`
// subcommand exposing ONLY the 14 AC-backed flags (ADR-0003, INV-0003-01):
//
//	--fixture, --repo, --api-url, --controller-export, --git-root,
//	--git-history, --shipped-anchor, --structural-scan, --since, --until,
//	--window-days, --max-commits, --format, --output
//
// Exit codes:
//   - 0: valid (including indeterminate) report rendered
//   - 1: I/O, git, structural-scan, or GitHub fetch error
//   - 2: invalid CLI flags, schema mismatch, or malformed JSON
func runArchMetrics(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("arch-metrics", flag.ContinueOnError)
	fs.SetOutput(stderr)

	fixtureFlag := fs.String("fixture", "", "Path to an offline JSON snapshot or golden arch-metrics fixture")
	repoFlag := fs.String("repo", "", "GitHub repository in OWNER/REPO form for read-only live evaluation")
	apiURLFlag := fs.String("api-url", "", "Optional GitHub REST API base URL override")
	controllerExportFlag := fs.String("controller-export", "", "Path to an optional controller-observation-export/v1 JSON file")
	gitRootFlag := fs.String("git-root", "", "Path to local Git repository root for bounded contract-churn and structural collection")
	gitHistoryFlag := fs.String("git-history", "", "Path to a pre-collected factory-git-contract-window/v1 JSON file")
	shippedAnchorFlag := fs.String("shipped-anchor", "", "Optional explicit git ref/SHA shipped baseline anchor (requires --git-root)")
	structuralScanFlag := fs.String("structural-scan", "", "Path to a pre-collected factory-structural-duplicate-scan/v1 JSON file")
	sinceFlag := fs.String("since", "", "Window start timestamp in RFC3339 format")
	untilFlag := fs.String("until", "", "Window end timestamp in RFC3339 format")
	windowDaysFlag := fs.Int("window-days", factorycontrol.DefaultArchMetricsWindowDays, "Rolling window length in days (1..365)")
	maxCommitsFlag := fs.Int("max-commits", factorycontrol.DefaultGitContractMaxCommits, "Maximum first-parent commits to analyze for --git-root (1..5000)")
	formatFlag := fs.String("format", "json", "Output format: json, markdown (md), or prometheus (prom)")
	outputFlag := fs.String("output", "", "Optional file path to write the rendered output")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "factory-control: arch-metrics does not accept positional arguments: %v\n", fs.Args())
		return 2
	}

	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	fmtNorm := strings.ToLower(strings.TrimSpace(*formatFlag))
	switch fmtNorm {
	case "", "json", "markdown", "md", "prometheus", "prom":
	default:
		fmt.Fprintf(stderr, "factory-control: unsupported --format %q (use json, markdown, or prometheus)\n", *formatFlag)
		return 2
	}

	fixturePath := strings.TrimSpace(*fixtureFlag)
	repo := strings.TrimSpace(*repoFlag)
	if (fixturePath == "" && repo == "") || (fixturePath != "" && repo != "") {
		fmt.Fprintln(stderr, "factory-control: arch-metrics requires exactly one of --fixture FILE or --repo OWNER/REPO")
		return 2
	}

	gitRoot := strings.TrimSpace(*gitRootFlag)
	gitHistoryPath := strings.TrimSpace(*gitHistoryFlag)
	if gitRoot != "" && gitHistoryPath != "" {
		fmt.Fprintln(stderr, "factory-control: --git-root and --git-history are mutually exclusive")
		return 2
	}

	shippedAnchor := strings.TrimSpace(*shippedAnchorFlag)
	if shippedAnchor != "" && gitRoot == "" {
		fmt.Fprintln(stderr, "factory-control: --shipped-anchor requires --git-root")
		return 2
	}

	windowDays := *windowDaysFlag
	if windowDays < 1 || windowDays > 365 {
		fmt.Fprintf(stderr, "factory-control: --window-days must be in 1..365, got %d\n", windowDays)
		return 2
	}

	maxCommits := *maxCommitsFlag
	if maxCommits < 1 || maxCommits > factorycontrol.MaxGitContractMaxCommits {
		fmt.Fprintf(stderr, "factory-control: --max-commits must be in 1..%d, got %d\n", factorycontrol.MaxGitContractMaxCommits, maxCommits)
		return 2
	}

	var sinceTime, untilTime time.Time
	if s := strings.TrimSpace(*sinceFlag); s != "" {
		parsed, err := time.Parse(time.RFC3339, s)
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: invalid --since %q (expected RFC3339): %v\n", *sinceFlag, err)
			return 2
		}
		sinceTime = parsed.UTC()
	}
	if u := strings.TrimSpace(*untilFlag); u != "" {
		parsed, err := time.Parse(time.RFC3339, u)
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: invalid --until %q (expected RFC3339): %v\n", *untilFlag, err)
			return 2
		}
		untilTime = parsed.UTC()
	}
	if !sinceTime.IsZero() && !untilTime.IsZero() && !sinceTime.Before(untilTime) {
		fmt.Fprintf(stderr, "factory-control: --since (%s) must be before --until (%s)\n", sinceTime.Format(time.RFC3339), untilTime.Format(time.RFC3339))
		return 2
	}

	var controllerExportOverride *factorycontrol.ControllerObservationExport
	if p := strings.TrimSpace(*controllerExportFlag); p != "" {
		raw, err := os.ReadFile(p)
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: read --controller-export: %v\n", err)
			return 1
		}
		var exp factorycontrol.ControllerObservationExport
		if err := json.Unmarshal(raw, &exp); err != nil {
			fmt.Fprintf(stderr, "factory-control: invalid --controller-export JSON: %v\n", err)
			return 2
		}
		if exp.Schema != factorycontrol.ControllerObservationExportSchemaV1 {
			fmt.Fprintf(stderr, "factory-control: unsupported --controller-export schema %q (want %q)\n", exp.Schema, factorycontrol.ControllerObservationExportSchemaV1)
			return 2
		}
		controllerExportOverride = &exp
	}

	var gitHistory *factorycontrol.GitContractWindow
	if gitHistoryPath != "" {
		raw, err := os.ReadFile(gitHistoryPath)
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: read --git-history: %v\n", err)
			return 1
		}
		var gw factorycontrol.GitContractWindow
		if err := json.Unmarshal(raw, &gw); err != nil {
			fmt.Fprintf(stderr, "factory-control: invalid --git-history JSON: %v\n", err)
			return 2
		}
		if gw.Schema != factorycontrol.FactoryGitContractWindowSchemaV1 {
			fmt.Fprintf(stderr, "factory-control: unsupported --git-history schema %q (want %q)\n", gw.Schema, factorycontrol.FactoryGitContractWindowSchemaV1)
			return 2
		}
		gitHistory = &gw
	}

	var structuralScan *factorycontrol.StructuralDuplicateScan
	if p := strings.TrimSpace(*structuralScanFlag); p != "" {
		raw, err := os.ReadFile(p)
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: read --structural-scan: %v\n", err)
			return 1
		}
		var scan factorycontrol.StructuralDuplicateScan
		if err := json.Unmarshal(raw, &scan); err != nil {
			fmt.Fprintf(stderr, "factory-control: invalid --structural-scan JSON: %v\n", err)
			return 2
		}
		if scan.Schema != factorycontrol.FactoryStructuralDuplicateScanSchemaV1 {
			fmt.Fprintf(stderr, "factory-control: unsupported --structural-scan schema %q (want %q)\n", scan.Schema, factorycontrol.FactoryStructuralDuplicateScanSchemaV1)
			return 2
		}
		structuralScan = &scan
	}

	var snap factorycontrol.Snapshot
	explicitWindowDays := visited["window-days"]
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
			var wrapped factorycontrol.ArchMetricsGoldenFixtureInput
			if err := json.Unmarshal(raw, &wrapped); err != nil {
				fmt.Fprintf(stderr, "factory-control: invalid arch-metrics golden fixture JSON: %v\n", err)
				return 2
			}
			if wrapped.Schema != "" && wrapped.Schema != factorycontrol.ArchMetricsGoldenCorpusSchemaV1 {
				fmt.Fprintf(stderr, "factory-control: unsupported fixture schema %q (want %q)\n", wrapped.Schema, factorycontrol.ArchMetricsGoldenCorpusSchemaV1)
				return 2
			}
			snap = wrapped.Snapshot
			if !visited["since"] && wrapped.Since != nil && !wrapped.Since.IsZero() {
				sinceTime = wrapped.Since.UTC()
			}
			if !visited["until"] && wrapped.Until != nil && !wrapped.Until.IsZero() {
				untilTime = wrapped.Until.UTC()
			}
			if !visited["window-days"] && wrapped.WindowDays > 0 {
				if wrapped.WindowDays < 1 || wrapped.WindowDays > 365 {
					fmt.Fprintf(stderr, "factory-control: fixture window_days must be in 1..365, got %d\n", wrapped.WindowDays)
					return 2
				}
				windowDays = wrapped.WindowDays
				explicitWindowDays = true
			}
			if gitHistory == nil && gitRoot == "" && wrapped.GitContractWindow != nil {
				gitHistory = wrapped.GitContractWindow
			}
			if structuralScan == nil && gitRoot == "" && wrapped.StructuralDuplicateScan != nil {
				structuralScan = wrapped.StructuralDuplicateScan
			}
			if controllerExportOverride == nil && wrapped.ControllerExport != nil {
				controllerExportOverride = wrapped.ControllerExport
			}
		} else {
			if rawSchema, hasSchema := probe["schema"]; hasSchema {
				var schemaVal string
				if err := json.Unmarshal(rawSchema, &schemaVal); err != nil || (schemaVal != "" && schemaVal != factorycontrol.ArchMetricsGoldenCorpusSchemaV1) {
					fmt.Fprintf(stderr, "factory-control: unsupported fixture schema %q (want %q)\n", schemaVal, factorycontrol.ArchMetricsGoldenCorpusSchemaV1)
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
		fetchOpts := factorycontrol.EscalationSnapshotOptions{
			IncludeClosedIssues: true,
			ControllerExport:    controllerExportOverride,
		}
		fetched, err := loadSnapshotWithFetch(context.Background(), "", repo, strings.TrimSpace(*apiURLFlag), func(client *factorycontrol.GitHubClient) (factorycontrol.Snapshot, error) {
			return client.FetchEscalationSnapshot(context.Background(), repo, fetchOpts)
		})
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: fetch arch-metrics snapshot: %v\n", err)
			return 1
		}
		snap = fetched
	}

	export := controllerExportOverride
	if export == nil {
		export = snap.ControllerExport
	}
	if export != nil && export.Schema != "" && export.Schema != factorycontrol.ControllerObservationExportSchemaV1 {
		fmt.Fprintf(stderr, "factory-control: unsupported controller_export schema %q (want %q)\n", export.Schema, factorycontrol.ControllerObservationExportSchemaV1)
		return 2
	}

	effectiveWindowDays := 0
	if explicitWindowDays {
		effectiveWindowDays = windowDays
	}

	evalOpts := factorycontrol.ArchMetricsOptions{
		Since:                   sinceTime,
		Until:                   untilTime,
		WindowDays:              effectiveWindowDays,
		GitContractWindow:       gitHistory,
		StructuralDuplicateScan: structuralScan,
		ControllerExport:        export,
	}

	if gitRoot != "" {
		win, err := factorycontrol.ResolveArchMetricsWindow(snap, evalOpts)
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: arch-metrics window: %v\n", err)
			return 2
		}
		gw, err := factorycontrol.CollectGitContractWindow(gitRoot, factorycontrol.GitContractWindowOptions{
			Since:            win.Start,
			Until:            win.End,
			MaxCommits:       maxCommits,
			ShippedAnchorRef: shippedAnchor,
		})
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: collect git contract window: %v\n", err)
			return 1
		}
		evalOpts.GitContractWindow = &gw

		if evalOpts.StructuralDuplicateScan == nil {
			scan, err := factorycontrol.CollectStructuralDuplicateScan(gitRoot, factorycontrol.StructuralDuplicateScanOptions{})
			if err != nil {
				fmt.Fprintf(stderr, "factory-control: collect structural duplicate scan: %v\n", err)
				return 1
			}
			evalOpts.StructuralDuplicateScan = &scan
		}
	}

	report, err := factorycontrol.EvaluateArchMetrics(snap, evalOpts)
	if err != nil {
		fmt.Fprintf(stderr, "factory-control: arch-metrics: %v\n", err)
		return 2
	}
	if !report.DryRun {
		fmt.Fprintln(stderr, "factory-control: arch-metrics invariant violated: report.dry_run must be true")
		return 2
	}

	outputPath := strings.TrimSpace(*outputFlag)
	switch fmtNorm {
	case "markdown", "md":
		rendered := factorycontrol.FormatArchMetricsMarkdown(report)
		return writeTextOutput(rendered, outputPath, stdout, stderr, 0)
	case "prometheus", "prom":
		rendered := factorycontrol.FormatArchMetricsPrometheus(report)
		return writeTextOutput(rendered, outputPath, stdout, stderr, 0)
	default:
		return writeJSONOutput(report, outputPath, stdout, stderr, 0)
	}
}

func writeTextOutput(rendered, outputPath string, stdout, stderr io.Writer, exitCode int) int {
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
