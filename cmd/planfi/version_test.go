package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestReleaseVersion(t *testing.T) {
	for _, flag := range []string{"version", "--version", "-V"} {
		var out bytes.Buffer
		if err := run(context.Background(), []string{flag}, nil, &out); err != nil {
			t.Fatal(err)
		}
		want := "planfi " + strings.TrimSpace(releaseVersion) + "\n"
		if out.String() != want {
			t.Fatalf("got %q, want %q", out.String(), want)
		}
	}
}
