package cli

import (
	"strings"
	"testing"
)

func TestNameSuggestions(t *testing.T) {
	for _, tc := range []struct {
		name       string
		candidates []string
		want       string
	}{
		{"forcast", []string{"forecast"}, "did you mean planfi forecast?"},
		{"froecast", []string{"forecast"}, "did you mean planfi forecast?"},
		{"tax_lots", []string{"tax-lots"}, "did you mean planfi tax-lots?"},
		{"cot", []string{"cat", "cut"}, "; see planfi help"},
		{"op", []string{"ops"}, "; see planfi help"},
		{"different", []string{"forecast"}, "; see planfi help"},
	} {
		got := UnknownName("command", tc.name, "planfi", tc.candidates, "planfi help").Error()
		if !strings.Contains(got, tc.want) {
			t.Fatal(got)
		}
	}
}
