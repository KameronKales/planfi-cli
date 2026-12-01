package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/cli"
)

func TestReleaseVersion(t *testing.T) {
	for _, flag := range []string{"version", "--version", "-V"} {
		var out bytes.Buffer
		if err := cli.Run(context.Background(), []string{flag}, nil, &out); err != nil {
			t.Fatal(err)
		}
		want := "planfi " + strings.TrimSpace(engine.Version()) + "\n"
		if out.String() != want {
			t.Fatalf("got %q, want %q", out.String(), want)
		}
	}
}
