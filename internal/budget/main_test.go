package budget

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLocalBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cash #1.sqlite")
	call := func(command, body string) (map[string]any, error) {
		var out bytes.Buffer
		err := Run(context.Background(), []string{"-db", path, command, "-"}, strings.NewReader(body), &out)
		if err != nil {
			return nil, err
		}
		var v map[string]any
		err = json.Unmarshal(out.Bytes(), &v)
		return v, err
	}
	must := func(command, body string) map[string]any {
		t.Helper()
		v, err := call(command, body)
		if err != nil {
			t.Fatal(command, err)
		}
		return v
	}
	must("set-starting-cash", `{"as_of":"2024-01-01","cash_cents":100000}`)
	_, err := call("set-starting-cash", `{"as_of":"2024-01-01"}`)
	if err == nil {
		t.Fatal("accepted missing cash")
	}
	receipt := must("save-entry", `{"id":"rent","name":"Rent","kind":"expense","amount_cents":10000,"frequency":"monthly","start_date":"2024-01-02"}`)
	change := fmt.Sprintf(`{"id":"rent","month":"2024-01","amount_cents":8000,"revision":%q}`, receipt["revision"])
	errs := make(chan error, 2)
	for i := range 2 {
		go func() {
			_, err := call("set-bill-override", strings.Replace(change, "8000", fmt.Sprint(8000+i), 1))
			errs <- err
		}()
	}
	first, second := <-errs, <-errs
	if !((first == nil && errors.Is(second, ErrRevisionConflict)) || (second == nil && errors.Is(first, ErrRevisionConflict))) {
		t.Fatalf("concurrent revisions: %v, %v", first, second)
	}
	must("save-card", `{"id":"card","name":"Card","closing_day":10,"payment_day":5}`)
	must("set-card-allowance", `{"card_id":"card","payment_month":"2024-01","amount_cents":5000}`)
	must("save-card-statement", `{"card_id":"card","payment_month":"2024-01","amount_cents":6000}`)
	forecast := must("forecast-cash", `{"through":"2024-01-31"}`)
	if forecast["cash_on_hand_cents"] != float64(86000) && forecast["cash_on_hand_cents"] != float64(85999) {
		t.Fatal(forecast)
	}
	must("confirm-month-end", `{"month":"2024-01","actual_cash_cents":87000}`)
	history := must("forecast-history", `{"month":"2024-01","after_sequence":0}`)
	if len(history["changes"].([]any)) != 7 {
		t.Fatal(history)
	}
	for _, name := range []string{"month-calendar", "monthly-overview", "year-calendar", "compare-months"} {
		must(name, `{"month":"2024-02"}`)
	}
	must("what-if-cash", `{"from_month":"2024-02","through_month":"2024-03","changes":[{"id":"rent","amount_cents":5000}]}`)
	plan := must("list-plan", "{}")
	for _, raw := range plan["entries"].([]any) {
		e := raw.(map[string]any)
		if e["id"] == "rent" {
			must("remove-entry", fmt.Sprintf(`{"id":"rent","revision":%q}`, e["revision"]))
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("database permissions", err)
		}
	}
}

func TestGuidedCloseShowsOriginalActualAndVariance(t *testing.T) {
	db := filepath.Join(t.TempDir(), "guided.sqlite")
	run := func(input string) string {
		t.Helper()
		var out bytes.Buffer
		if err := Run(context.Background(), []string{"-db", db}, strings.NewReader(input), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	first := run("2024-01-01\n100\n3\n2024-01\n5\n150\n4\n")
	for _, line := range []string{"Originally projected closing cash $100.00", "Confirmed closing cash $150.00", "Variance +$50.00"} {
		if !strings.Contains(first, line) {
			t.Errorf("missing %q: %s", line, first)
		}
	}
	amended := run("3\n2024-01\n5\n80\n4\n")
	if !strings.Contains(amended, "Variance -$20.00") || !strings.Contains(amended, "Confirmed closing cash $80.00") {
		t.Fatal(amended)
	}
}
