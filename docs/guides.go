// Package docs makes the release's user guides available in the standalone CLI.
package docs

import (
	"embed"
	"fmt"
	"io"
	"io/fs"
	"strings"
)

//go:embed *.md
var guides embed.FS

// Show prints the topic directory or the Markdown text of one guide.
func Show(args []string, out io.Writer) error {
	if len(args) == 0 || len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(out, "Usage: planfi guide TOPIC\n\nNew here? Run planfi guide start.\n\n")
		entries, err := guides.ReadDir(".")
		if err != nil {
			return err
		}
		for _, entry := range entries {
			page, err := guides.ReadFile(entry.Name())
			if err != nil {
				return err
			}
			title, _, _ := strings.Cut(string(page), "\n")
			topic := strings.TrimSuffix(entry.Name(), ".md")
			if topic == "README" {
				topic = "start"
			}
			fmt.Fprintf(out, "  %-14s %s\n", topic, strings.TrimPrefix(title, "# "))
		}
		return nil
	}
	if len(args) != 1 || !fs.ValidPath(args[0]) || strings.Contains(args[0], "/") {
		return fmt.Errorf("choose one topic from planfi guide")
	}
	filename := args[0] + ".md"
	if args[0] == "start" {
		filename = "README.md"
	}
	page, err := guides.ReadFile(filename)
	if err != nil {
		return fmt.Errorf("unknown guide %q; run planfi guide to list topics", args[0])
	}
	_, err = out.Write(page)
	return err
}
