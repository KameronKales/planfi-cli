package docs

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestListAndReadGuides(t *testing.T) {
	guideList, err := List(false)
	if err != nil {
		t.Fatalf("List(false) failed: %v", err)
	}
	if len(guideList) < 44 {
		t.Fatalf("List(false) returned %d guides, want >= 44", len(guideList))
	}
	if guideList[0].Topic != "start" || guideList[0].Title != "Your first session" {
		t.Fatalf("List(false)[0] = %+v, want {Topic:start Title:Your first session}", guideList[0])
	}

	for _, item := range guideList {
		if strings.Contains(item.Title, "\r") {
			t.Fatalf("guide %q title contains CR: %q", item.Topic, item.Title)
		}
		doc, err := Read(item.Topic, false)
		if err != nil {
			t.Fatalf("Read(%q, false) failed: %v", item.Topic, err)
		}
		if doc.Kind != "guide" || doc.Topic != item.Topic || doc.Title != item.Title {
			t.Fatalf("Read(%q, false) metadata mismatch: got %+v, want kind=guide topic=%q title=%q", item.Topic, doc, item.Topic, item.Title)
		}
		if strings.TrimSpace(doc.Markdown) == "" {
			t.Fatalf("Read(%q, false) returned empty markdown", item.Topic)
		}
	}

	// Spot-check specific guides required by AC-1.
	for _, topic := range []string{"start", "integration"} {
		doc, err := Read(topic, false)
		if err != nil {
			t.Fatalf("Read(%q, false) failed: %v", topic, err)
		}
		if doc.Kind != "guide" || doc.Topic != topic || strings.TrimSpace(doc.Markdown) == "" {
			t.Fatalf("unexpected guide doc for %q: %+v", topic, doc)
		}
	}
}

func TestListAndReadExamples(t *testing.T) {
	exampleList, err := List(true)
	if err != nil {
		t.Fatalf("List(true) failed: %v", err)
	}
	if len(exampleList) < 55 {
		t.Fatalf("List(true) returned %d examples, want >= 55", len(exampleList))
	}

	sawDatedHousehold := false
	for _, item := range exampleList {
		if strings.Contains(item.Title, "\r") {
			t.Fatalf("example %q title contains CR: %q", item.Topic, item.Title)
		}
		if item.Topic == "dated-household" {
			sawDatedHousehold = true
		}
		doc, err := Read(item.Topic, true)
		if err != nil {
			t.Fatalf("Read(%q, true) failed: %v", item.Topic, err)
		}
		if doc.Kind != "example" || doc.Topic != item.Topic || doc.Title != item.Title {
			t.Fatalf("Read(%q, true) metadata mismatch: got %+v, want kind=example topic=%q title=%q", item.Topic, doc, item.Topic, item.Title)
		}
		if strings.TrimSpace(doc.Markdown) == "" {
			t.Fatalf("Read(%q, true) returned empty markdown", item.Topic)
		}
	}
	if !sawDatedHousehold {
		t.Fatal("List(true) did not include dated-household")
	}
}

func TestReadInvalidAndNotFoundTopics(t *testing.T) {
	invalidCases := []struct {
		topic   string
		example bool
	}{
		{topic: "", example: false},
		{topic: "   ", example: false},
		{topic: " start ", example: false},
		{topic: "../AGENTS", example: false},
		{topic: "walkthroughs/dated-household", example: false},
		{topic: `a\b`, example: false},
		{topic: ".", example: false},
		{topic: "..", example: true},
	}
	for _, tc := range invalidCases {
		_, err := Read(tc.topic, tc.example)
		if !errors.Is(err, ErrInvalidTopic) {
			t.Fatalf("Read(%q, %v) err = %v, want ErrInvalidTopic", tc.topic, tc.example, err)
		}
	}

	notFoundCases := []struct {
		topic   string
		example bool
	}{
		{topic: "README", example: false},
		{topic: "no-such-guide", example: false},
		{topic: "operations.md", example: false},
		{topic: "operations", example: true},
		{topic: "start", example: true},
		{topic: "dated-household", example: false},
	}
	for _, tc := range notFoundCases {
		_, err := Read(tc.topic, tc.example)
		if !errors.Is(err, ErrGuideNotFound) {
			t.Fatalf("Read(%q, %v) err = %v, want ErrGuideNotFound", tc.topic, tc.example, err)
		}
	}
}

func TestGuideTitleCRLFSafe(t *testing.T) {
	got := guideTitle([]byte("# Your first session\r\n\r\nBody text\r\n"))
	if got != "Your first session" {
		t.Fatalf("guideTitle CRLF = %q, want %q", got, "Your first session")
	}
}

func TestShowPreservesPlainTextBehavior(t *testing.T) {
	var buf bytes.Buffer
	if err := Show(nil, &buf); err != nil {
		t.Fatalf("Show(nil) failed: %v", err)
	}
	if !strings.Contains(buf.String(), "Usage: planfi guide TOPIC") || !strings.Contains(buf.String(), "start") {
		t.Fatalf("unexpected Show(nil) output: %s", buf.String())
	}

	buf.Reset()
	if err := Show([]string{"start"}, &buf); err != nil {
		t.Fatalf("Show([start]) failed: %v", err)
	}
	doc, err := Read("start", false)
	if err != nil {
		t.Fatalf("Read(start, false) failed: %v", err)
	}
	if buf.String() != doc.Markdown {
		t.Fatal("Show([start]) output did not match Read(start, false).Markdown")
	}

	buf.Reset()
	if err := Show([]string{"example", "dated-household"}, &buf); err != nil {
		t.Fatalf("Show([example dated-household]) failed: %v", err)
	}
	exDoc, err := Read("dated-household", true)
	if err != nil {
		t.Fatalf("Read(dated-household, true) failed: %v", err)
	}
	if buf.String() != exDoc.Markdown {
		t.Fatal("Show([example dated-household]) output did not match Read(dated-household, true).Markdown")
	}
}
