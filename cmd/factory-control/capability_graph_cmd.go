package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/factorycontrol"
)

// runEvaluateCapabilityGraph executes the strictly offline
// `factory-control evaluate-capability-graph` subcommand with zero network
// calls so CI and the companion controller can replay capability-graph/v1
// corpus fixtures deterministically.
//
// Flags:
//   - --fixture FILE: path to a capability-graph-corpus/v1 or capability-graph/v1 JSON fixture (required)
//   - --format json|markdown: output format (default "json")
//   - --output FILE: optional file path to write rendered output in addition to stdout
//
// Exit codes:
//   - 0: fixture evaluated and rendered deterministically
//   - 1: I/O error reading --fixture or writing --output/stdout
//   - 2: invalid flags, unsupported format/schema, malformed JSON, or invalid input/policy
func runEvaluateCapabilityGraph(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("evaluate-capability-graph", flag.ContinueOnError)
	fs.SetOutput(stderr)

	fixtureFlag := fs.String("fixture", "", "Path to an offline capability-graph-corpus/v1 or capability-graph/v1 JSON fixture")
	formatFlag := fs.String("format", "json", "Output format: json or markdown (md)")
	outputFlag := fs.String("output", "", "Optional file path to write the rendered output")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "factory-control: evaluate-capability-graph does not accept positional arguments: %v\n", fs.Args())
		return 2
	}

	fmtNorm := strings.ToLower(strings.TrimSpace(*formatFlag))
	switch fmtNorm {
	case "", "json", "markdown", "md":
	default:
		fmt.Fprintf(stderr, "factory-control: unsupported --format %q (use json or markdown)\n", *formatFlag)
		return 2
	}

	fixturePath := strings.TrimSpace(*fixtureFlag)
	if fixturePath == "" {
		fmt.Fprintln(stderr, "factory-control: evaluate-capability-graph requires --fixture FILE (strictly offline)")
		return 2
	}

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

	var input factorycontrol.CapabilityGraphInput
	if _, hasWrappedInput := probe["input"]; hasWrappedInput {
		var wrapped factorycontrol.CapabilityGraphCorpusFixtureInput
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			fmt.Fprintf(stderr, "factory-control: invalid capability-graph corpus fixture JSON: %v\n", err)
			return 2
		}
		if wrapped.Schema != "" && wrapped.Schema != factorycontrol.CapabilityGraphCorpusSchemaV1 {
			fmt.Fprintf(stderr, "factory-control: unsupported corpus fixture schema %q (want %q)\n",
				wrapped.Schema, factorycontrol.CapabilityGraphCorpusSchemaV1)
			return 2
		}
		input = wrapped.Input
	} else {
		if rawSchema, hasSchema := probe["schema"]; hasSchema {
			var schemaVal string
			if err := json.Unmarshal(rawSchema, &schemaVal); err != nil {
				fmt.Fprintf(stderr, "factory-control: invalid schema field in fixture: %v\n", err)
				return 2
			}
			if schemaVal == factorycontrol.CapabilityGraphCorpusSchemaV1 {
				fmt.Fprintln(stderr, "factory-control: corpus fixture missing required input object")
				return 2
			}
			if schemaVal != "" && schemaVal != factorycontrol.CapabilityGraphSchemaV1 {
				fmt.Fprintf(stderr, "factory-control: unsupported fixture schema %q (want %q or %q)\n",
					schemaVal, factorycontrol.CapabilityGraphCorpusSchemaV1, factorycontrol.CapabilityGraphSchemaV1)
				return 2
			}
		}
		if err := json.Unmarshal(raw, &input); err != nil {
			fmt.Fprintf(stderr, "factory-control: invalid capability-graph input JSON: %v\n", err)
			return 2
		}
	}

	result, err := factorycontrol.EvaluateCapabilityGraph(input)
	if err != nil {
		fmt.Fprintf(stderr, "factory-control: evaluate-capability-graph: %v\n", err)
		return 2
	}

	outputPath := strings.TrimSpace(*outputFlag)
	if fmtNorm == "markdown" || fmtNorm == "md" {
		rendered := factorycontrol.FormatCapabilityGraphMarkdown(result)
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
		return 0
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(result); err != nil {
		fmt.Fprintf(stderr, "factory-control: marshal output: %v\n", err)
		return 1
	}
	rendered := buf.Bytes()
	if outputPath != "" {
		if err := os.WriteFile(outputPath, rendered, 0o600); err != nil {
			fmt.Fprintf(stderr, "factory-control: write output: %v\n", err)
			return 1
		}
	}
	if _, err := stdout.Write(rendered); err != nil {
		fmt.Fprintf(stderr, "factory-control: write stdout: %v\n", err)
		return 1
	}
	return 0
}
