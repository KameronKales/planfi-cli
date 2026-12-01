package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/cli"
)

func welcome(ctx context.Context, o options, in io.Reader, out io.Writer) error {
	session := cli.NewSession(in)
	lines := cli.Lines(session)
	fmt.Fprintln(out, "Welcome to PlanFi.")
	fmt.Fprintln(out, "Try a sample first, or choose Invest or Budget to start a local household.")
	for {
		fmt.Fprint(out, "\n  demo   Compare two savings plans\n  cash   See whether rent clears before payday\n\n1  Invest · create or reopen a financial plan\n2  Budget · plan income, bills and cash flow\n3  Review · check progress on a saved plan\n4  Use PlanFi in an app or script\n5  Exit\n\nChoose demo, cash, or 1–5: ")
		if !lines.Scan() {
			fmt.Fprintln(out)
			return lines.Err()
		}
		var cmd string
		switch strings.ToLower(strings.TrimSpace(lines.Text())) {
		case "demo":
			cmd = "demo"
		case "cash":
			if err := dispatch(ctx, o, []string{"demo", "budget"}, session, out); err != nil {
				return err
			}
			continue
		case "1", "invest":
			cmd = "invest"
		case "2", "budget":
			cmd = "budget"
		case "3", "review":
			cmd = "review"
		case "4", "app", "script":
			fmt.Fprintln(out, "Run planfi --json version to check the integration. Use --json before a command for one JSON response, and - for JSON input. Try planfi --json demo budget. Read the contract with planfi guide integration.")
			continue
		case "5", "q", "quit", "exit":
			return nil
		default:
			fmt.Fprintln(out, "Enter a number from 1 to 5, demo, cash, or exit.")
			continue
		}
		if err := dispatch(ctx, o, []string{cmd}, session, out); err != nil {
			if errors.Is(err, io.EOF) {
				fmt.Fprintln(out, "Session ended before setup was complete.")
				return err
			}
			fmt.Fprintln(out, "PlanFi:", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}
