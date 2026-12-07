package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/factorycontrol"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printUsage(stdout)
		return 0
	}

	subcmd := args[0]
	switch subcmd {
	case "status", "plan", "drill", "brief":
	default:
		fmt.Fprintf(stderr, "factory-control: unknown command %q\n", subcmd)
		printUsage(stderr)
		return 2
	}

	fs := flag.NewFlagSet(subcmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fixturePath := fs.String("fixture", "", "Path to an offline JSON snapshot fixture")
	repo := fs.String("repo", "", "GitHub repository in OWNER/REPO form for live evaluation")
	apiURL := fs.String("api-url", "", "Optional GitHub REST API base URL override")
	prometheus := fs.Bool("prometheus", false, "Emit Prometheus exposition text format instead of JSON")
	maxAttempts := fs.Int("max-attempts", 3, "Maximum autonomous attempts per ticket before escalating")
	outputPath := fs.String("output", "", "Optional file path to write the rendered output")
	failOnOpen := fs.Bool("fail-on-open", false, "Exit with status 2 when the circuit breaker is open")
	issueNum := fs.Int("issue", 0, "Target issue number for the brief subcommand")
	format := fs.String("format", "json", "Output format for brief: json or markdown")
	maxBytes := fs.Int("max-bytes", factorycontrol.DefaultMaxBriefBytes, "Maximum byte budget for failure-attempt brief")

	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}

	var snap factorycontrol.Snapshot
	var err error

	if subcmd == "drill" && *fixturePath == "" && *repo == "" {
		snap = builtInCircuitBreakerDrill()
	} else {
		snap, err = loadSnapshot(context.Background(), *fixturePath, *repo, *apiURL)
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: %v\n", err)
			return 1
		}
	}

	if subcmd == "brief" {
		if *issueNum <= 0 {
			fmt.Fprintln(stderr, "factory-control: --issue N is required for brief")
			return 2
		}
		brief := factorycontrol.BuildFailureBrief(snap, *issueNum, factorycontrol.BriefOptions{
			MaxAttempts: *maxAttempts,
			MaxBytes:    *maxBytes,
		})
		var rendered string
		switch strings.ToLower(strings.TrimSpace(*format)) {
		case "markdown", "md":
			rendered = brief.Markdown
		case "json", "":
			raw, err := json.MarshalIndent(brief, "", "  ")
			if err != nil {
				fmt.Fprintf(stderr, "factory-control: marshal brief: %v\n", err)
				return 1
			}
			rendered = string(raw) + "\n"
		default:
			fmt.Fprintf(stderr, "factory-control: unsupported --format %q (use json or markdown)\n", *format)
			return 2
		}
		if *outputPath != "" {
			if err := os.WriteFile(*outputPath, []byte(rendered), 0o600); err != nil {
				fmt.Fprintf(stderr, "factory-control: write output: %v\n", err)
				return 1
			}
		}
		if _, err := io.WriteString(stdout, rendered); err != nil {
			fmt.Fprintf(stderr, "factory-control: write stdout: %v\n", err)
			return 1
		}
		return 0
	}

	cfg := factorycontrol.DefaultConfig()
	if *maxAttempts > 0 {
		cfg.MaxAttempts = *maxAttempts
	}

	decision, err := factorycontrol.Evaluate(snap, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "factory-control: %v\n", err)
		return 1
	}

	var rendered string
	if *prometheus {
		rendered = factorycontrol.FormatPrometheus(decision.Metrics)
	} else {
		raw, err := json.MarshalIndent(decision, "", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: marshal decision: %v\n", err)
			return 1
		}
		rendered = string(raw) + "\n"
	}

	if *outputPath != "" {
		if err := os.WriteFile(*outputPath, []byte(rendered), 0o600); err != nil {
			fmt.Fprintf(stderr, "factory-control: write output: %v\n", err)
			return 1
		}
	}
	if _, err := io.WriteString(stdout, rendered); err != nil {
		fmt.Fprintf(stderr, "factory-control: write stdout: %v\n", err)
		return 1
	}

	if subcmd == "drill" {
		if decision.CircuitBreaker != "open" || decision.Action != "incident_triage" {
			fmt.Fprintf(stderr, "factory-control: circuit-breaker drill failed: breaker=%s action=%s\n",
				decision.CircuitBreaker, decision.Action)
			return 1
		}
		return 0
	}

	if *failOnOpen && decision.CircuitBreaker == "open" {
		return 2
	}
	return 0
}

func loadSnapshot(ctx context.Context, fixturePath, repo, apiURL string) (factorycontrol.Snapshot, error) {
	if fixturePath != "" && repo != "" {
		return factorycontrol.Snapshot{}, errors.New("specify either --fixture or --repo, not both")
	}
	if fixturePath != "" {
		raw, err := os.ReadFile(fixturePath)
		if err != nil {
			return factorycontrol.Snapshot{}, fmt.Errorf("read fixture: %w", err)
		}
		var snap factorycontrol.Snapshot
		if err := json.Unmarshal(raw, &snap); err != nil {
			return factorycontrol.Snapshot{}, fmt.Errorf("parse fixture JSON: %w", err)
		}
		return snap, nil
	}
	if repo == "" {
		return factorycontrol.Snapshot{}, errors.New("one of --fixture or --repo is required")
	}
	token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
	}
	if token == "" && apiURL == "" {
		if out, err := exec.CommandContext(ctx, "gh", "auth", "token").Output(); err == nil {
			token = strings.TrimSpace(string(out))
		}
	}
	client := &factorycontrol.GitHubClient{
		BaseURL: apiURL,
		Token:   token,
	}
	return client.FetchSnapshot(ctx, repo)
}

func builtInCircuitBreakerDrill() factorycontrol.Snapshot {
	return factorycontrol.Snapshot{
		Repository: "synthetic/planfi-drill",
		MainRuns: []factorycontrol.WorkflowRun{
			{
				ID:         9001,
				Name:       "Contributor checks",
				Status:     "completed",
				Conclusion: "failure",
				HeadSHA:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
		},
		Issues: []factorycontrol.Issue{
			{
				Number: 101,
				Title:  "Synthetic feature blocked during circuit-breaker drill",
				State:  "open",
				Labels: []string{"stage:ready", "mix:feature"},
			},
		},
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: factory-control <status|plan|drill|brief> [flags]

Deterministic control plane for the PlanFi autonomous software factory.

Commands:
  status   Evaluate current circuit-breaker, work-mix, WIP and telemetry state
  plan     Select the next eligible factory action (incident_triage, resume_pr, merge_pr, review_pr, fix_pr, dispatch_issue)
  drill    Run the offline circuit-breaker drill proving red main blocks feature dispatch
  brief    Generate a bounded failure-attempt handoff summary for a retry dispatch

Flags:
  --fixture FILE     Evaluate an offline JSON snapshot fixture (no network)
  --repo OWNER/REPO  Fetch live repository state via the GitHub REST API
  --api-url URL      Override the GitHub REST API base URL
  --prometheus       Output Prometheus text exposition format instead of JSON
  --max-attempts N   Maximum autonomous attempts before escalating (default 3)
  --output FILE      Write rendered output to FILE in addition to stdout
  --fail-on-open     Exit 2 when the circuit breaker is open
  --issue N          Target issue number for brief
  --format FMT       Output format for brief: json or markdown (default json)
  --max-bytes N      Maximum byte budget for brief Markdown (default 4096)`)
}
