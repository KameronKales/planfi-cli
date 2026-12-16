// Package docs makes the release's user guides available in the standalone CLI.
package docs

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
)

//go:embed *.md walkthroughs/*.md
var guides embed.FS

// ErrInvalidTopic indicates a syntactically invalid guide or walkthrough topic name.
var ErrInvalidTopic = errors.New("invalid guide topic")

// ErrGuideNotFound indicates no embedded guide or walkthrough matches the topic.
var ErrGuideNotFound = errors.New("guide not found")

// GuideInfo summarizes one embedded guide or walkthrough.
type GuideInfo struct {
	Topic string `json:"topic"`
	Title string `json:"title"`
}

// GuideDocument holds one embedded guide or walkthrough and its Markdown text.
type GuideDocument struct {
	Kind     string `json:"kind"` // "guide" or "example"
	Topic    string `json:"topic"`
	Title    string `json:"title"`
	Markdown string `json:"markdown"`
}

func guideDirectoryAndKind(example bool) (directory, kind string) {
	if example {
		return "walkthroughs", "example"
	}
	return ".", "guide"
}

func guideTitle(page []byte) string {
	title, _, _ := strings.Cut(string(page), "\n")
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimRight(title, "\r"), "# "))
}

// List returns the embedded guides (when example is false) or walkthrough
// examples (when example is true) in deterministic directory order.
func List(example bool) ([]GuideInfo, error) {
	directory, _ := guideDirectoryAndKind(example)
	entries, err := guides.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	items := make([]GuideInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		page, err := guides.ReadFile(path.Join(directory, entry.Name()))
		if err != nil {
			return nil, err
		}
		topic := strings.TrimSuffix(entry.Name(), ".md")
		if !example && topic == "README" {
			topic = "start"
		}
		items = append(items, GuideInfo{
			Topic: topic,
			Title: guideTitle(page),
		})
	}
	return items, nil
}

// Read returns one embedded guide (when example is false) or walkthrough
// example (when example is true) by exact topic name.
func Read(topic string, example bool) (GuideDocument, error) {
	if topic == "" || topic == "." || !fs.ValidPath(topic) || strings.ContainsAny(topic, `/\`) || strings.TrimSpace(topic) != topic {
		return GuideDocument{}, fmt.Errorf("%w: choose one topic from planfi guide", ErrInvalidTopic)
	}
	directory, kind := guideDirectoryAndKind(example)
	if !example && topic == "README" {
		return GuideDocument{}, fmt.Errorf("%w: unknown guide %q; run planfi guide to list topics", ErrGuideNotFound, topic)
	}
	filename := topic + ".md"
	if !example && topic == "start" {
		filename = "README.md"
	}
	page, err := guides.ReadFile(path.Join(directory, filename))
	if err != nil {
		if example {
			return GuideDocument{}, fmt.Errorf("%w: unknown guide example %q; run planfi guide example to list topics", ErrGuideNotFound, topic)
		}
		return GuideDocument{}, fmt.Errorf("%w: unknown guide %q; run planfi guide to list topics", ErrGuideNotFound, topic)
	}
	return GuideDocument{
		Kind:     kind,
		Topic:    topic,
		Title:    guideTitle(page),
		Markdown: string(page),
	}, nil
}

// Show prints the topic directory or the Markdown text of one guide.
func Show(args []string, out io.Writer) error {
	example := false
	if len(args) > 0 && args[0] == "example" {
		example = true
		args = args[1:]
	}
	if len(args) == 0 || len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		if example {
			fmt.Fprint(out, "Usage: planfi guide example NAME\n\n")
		} else {
			fmt.Fprint(out, "Usage: planfi guide TOPIC\n\nNew here? Run planfi guide start. For worked CLI examples, run planfi guide example.\n\n")
		}
		items, err := List(example)
		if err != nil {
			return err
		}
		for _, item := range items {
			fmt.Fprintf(out, "  %-14s %s\n", item.Topic, item.Title)
		}
		return nil
	}
	if len(args) != 1 {
		return fmt.Errorf("%w: choose one topic from planfi guide", ErrInvalidTopic)
	}
	doc, err := Read(args[0], example)
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, doc.Markdown)
	return err
}
