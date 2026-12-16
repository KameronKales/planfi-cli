// Package docs makes the release's user guides available in the standalone CLI.
package docs

import (
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"unicode/utf8"
)

//go:embed *.md walkthroughs/*.md
var guides embed.FS

// ErrInvalidTopic indicates a syntactically invalid guide or walkthrough topic name.
var ErrInvalidTopic = errors.New("invalid guide topic")

// ErrGuideNotFound indicates no embedded guide or walkthrough matches the topic.
var ErrGuideNotFound = errors.New("guide not found")

// ErrInvalidArgs indicates invalid guide CLI flags or argument combinations.
var ErrInvalidArgs = errors.New("invalid guide arguments")

type guideError struct {
	sentinel error
	msg      string
}

func (e *guideError) Error() string { return e.msg }
func (e *guideError) Unwrap() error { return e.sentinel }

// GuideInfo summarizes one embedded guide or walkthrough.
type GuideInfo struct {
	Topic string `json:"topic"`
	Title string `json:"title"`
}

// GuideIndex is the structured listing returned by planfi --json guide [-search TEXT].
type GuideIndex struct {
	Kind   string      `json:"kind"` // "guide" or "example"
	Guides []GuideInfo `json:"guides"`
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

func chooseTopicMessage(example bool) string {
	if example {
		return "choose one topic from planfi guide example"
	}
	return "choose one topic from planfi guide"
}

func unknownGuideMessage(topic string, example bool) string {
	if example {
		return fmt.Sprintf("unknown guide example %q; run planfi guide example to list topics", topic)
	}
	return fmt.Sprintf("unknown guide %q; run planfi guide to list topics", topic)
}

func guideTitle(page []byte) string {
	first, _, _ := strings.Cut(string(page), "\n")
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimRight(first, "\r"), "# "))
}

func canonicalTopic(name string, example bool) string {
	topic := strings.TrimSuffix(name, ".md")
	if !example && topic == "README" {
		return "start"
	}
	return topic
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
		items = append(items, GuideInfo{
			Topic: canonicalTopic(entry.Name(), example),
			Title: guideTitle(page),
		})
	}
	return items, nil
}

// Search returns embedded guides or walkthrough examples matching query case-insensitively
// against canonical topic, title, or full Markdown body. An empty or whitespace-only query
// returns the same entries as List(example). Always returns a non-nil slice on success.
func Search(query string, example bool) ([]GuideInfo, error) {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return List(example)
	}
	directory, _ := guideDirectoryAndKind(example)
	entries, err := guides.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	matches := make([]GuideInfo, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		page, err := guides.ReadFile(path.Join(directory, entry.Name()))
		if err != nil {
			return nil, err
		}
		topic := canonicalTopic(entry.Name(), example)
		title := guideTitle(page)
		if strings.Contains(strings.ToLower(topic), needle) ||
			strings.Contains(strings.ToLower(title), needle) ||
			strings.Contains(strings.ToLower(string(page)), needle) {
			matches = append(matches, GuideInfo{
				Topic: topic,
				Title: title,
			})
		}
	}
	return matches, nil
}

// Read returns one embedded guide (when example is false) or walkthrough
// example (when example is true) by exact canonical topic name.
func Read(topic string, example bool) (GuideDocument, error) {
	if topic == "" || topic == "." || !fs.ValidPath(topic) || strings.ContainsAny(topic, `/\`) || strings.TrimSpace(topic) != topic {
		return GuideDocument{}, &guideError{
			sentinel: ErrInvalidTopic,
			msg:      chooseTopicMessage(example),
		}
	}
	directory, kind := guideDirectoryAndKind(example)
	if !example && topic == "README" {
		return GuideDocument{}, &guideError{
			sentinel: ErrGuideNotFound,
			msg:      unknownGuideMessage(topic, example),
		}
	}
	filename := topic + ".md"
	if !example && topic == "start" {
		filename = "README.md"
	}
	page, err := guides.ReadFile(path.Join(directory, filename))
	if err != nil {
		return GuideDocument{}, &guideError{
			sentinel: ErrGuideNotFound,
			msg:      unknownGuideMessage(topic, example),
		}
	}
	return GuideDocument{
		Kind:     kind,
		Topic:    topic,
		Title:    guideTitle(page),
		Markdown: string(page),
	}, nil
}

type guideRequest struct {
	example   bool
	search    string
	searchSet bool
	topic     string
	hasTopic  bool
}

func parseGuideArgs(args []string) (guideRequest, error) {
	var req guideRequest
	if len(args) > 0 && args[0] == "example" {
		req.example = true
		args = args[1:]
	}
	flags := flag.NewFlagSet("guide", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&req.search, "search", "", "case-insensitive keyword filter")
	parseErr := flags.Parse(args)
	if errors.Is(parseErr, flag.ErrHelp) {
		return guideRequest{example: req.example}, nil
	}
	if parseErr != nil {
		return guideRequest{}, &guideError{
			sentinel: ErrInvalidArgs,
			msg:      parseErr.Error(),
		}
	}
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "search" {
			req.searchSet = true
		}
	})
	if req.searchSet && flags.NArg() > 0 {
		msg := "use -search without a topic; run planfi guide [-search TEXT]"
		if req.example {
			msg = "use -search without a topic; run planfi guide example [-search TEXT]"
		}
		return guideRequest{}, &guideError{
			sentinel: ErrInvalidArgs,
			msg:      msg,
		}
	}
	if flags.NArg() > 1 {
		return guideRequest{}, &guideError{
			sentinel: ErrInvalidArgs,
			msg:      chooseTopicMessage(req.example),
		}
	}
	if flags.NArg() == 1 {
		req.topic = flags.Arg(0)
		req.hasTopic = true
	}
	return req, nil
}

// Show prints the aligned plain-text index, search results, or verbatim Markdown of one guide.
func Show(args []string, out io.Writer) error {
	req, err := parseGuideArgs(args)
	if err != nil {
		return err
	}
	if req.hasTopic {
		doc, err := Read(req.topic, req.example)
		if err != nil {
			return err
		}
		_, err = io.WriteString(out, doc.Markdown)
		return err
	}
	var entries []GuideInfo
	if req.searchSet {
		entries, err = Search(req.search, req.example)
	} else {
		entries, err = List(req.example)
	}
	if err != nil {
		return err
	}
	if !req.searchSet {
		if req.example {
			if _, err := fmt.Fprint(out, "Usage: planfi guide example [-search TEXT] | planfi guide example NAME\n\n"); err != nil {
				return err
			}
		} else {
			if _, err := fmt.Fprint(out, "Usage: planfi guide [-search TEXT] | planfi guide TOPIC\n\nNew here? Run planfi guide start. For worked CLI examples, run planfi guide example.\n\n"); err != nil {
				return err
			}
		}
	}
	if req.searchSet && len(entries) == 0 {
		if req.example {
			_, err = fmt.Fprintf(out, "No guide examples matching %q.\n", req.search)
		} else {
			_, err = fmt.Fprintf(out, "No guides matching %q.\n", req.search)
		}
		return err
	}
	maxWidth := 0
	for _, g := range entries {
		if w := utf8.RuneCountInString(g.Topic); w > maxWidth {
			maxWidth = w
		}
	}
	for _, g := range entries {
		if _, err := fmt.Fprintf(out, "  %-*s  %s\n", maxWidth, g.Topic, g.Title); err != nil {
			return err
		}
	}
	return nil
}

// ShowJSON writes the structured JSON payload (GuideIndex or GuideDocument) for guide args.
func ShowJSON(args []string, out io.Writer) error {
	req, err := parseGuideArgs(args)
	if err != nil {
		return err
	}
	if req.hasTopic {
		doc, err := Read(req.topic, req.example)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(doc)
	}
	var entries []GuideInfo
	if req.searchSet {
		entries, err = Search(req.search, req.example)
	} else {
		entries, err = List(req.example)
	}
	if err != nil {
		return err
	}
	if entries == nil {
		entries = make([]GuideInfo, 0)
	}
	_, kind := guideDirectoryAndKind(req.example)
	return json.NewEncoder(out).Encode(GuideIndex{
		Kind:   kind,
		Guides: entries,
	})
}
