package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/docs"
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

func TestOperationsGuidePinsEngineVersion(t *testing.T) {
	var guide bytes.Buffer
	if err := docs.Show([]string{"operations"}, &guide); err != nil {
		t.Fatal(err)
	}
	want := "\ngo get github.com/KameronKales/planfi-cli/planning@v" + engine.Version() + "\n"
	if !strings.Contains(guide.String(), want) {
		t.Fatalf("embedded Go installation guide should pin %s", want)
	}
}
