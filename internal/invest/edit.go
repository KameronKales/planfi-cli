package invest

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// An edit may address an array element or add a model field, for example
// stocks.monthlyContribution or earners.0.annualSalary.
func setValue(document any, path string, value any) error {
	parts := strings.Split(path, ".")
	for i, part := range parts {
		if part == "" {
			return errors.New("use a nonempty field path")
		}
		switch node := document.(type) {
		case map[string]any:
			if i == len(parts)-1 {
				node[part] = value
				return nil
			}
			document = node[part]
		case []any:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(node) {
				return fmt.Errorf("invalid array index %q", part)
			}
			if i == len(parts)-1 {
				node[index] = value
				return nil
			}
			document = node[index]
		default:
			return fmt.Errorf("no object or array at %q", strings.Join(parts[:i], "."))
		}
	}
	return nil
}

func (a app) edit(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("edit", flag.ContinueOnError)
	file := flags.String("file", "", "Input plan file (default: your saved plan)")
	output := flags.String("out", "", "Save as a new scenario file (default: update the input file)")
	id := flags.String("plan", "", "Database scenario ID")
	as := flags.String("as", "", "Create a named database scenario")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 2 {
		return errors.New("usage: planfi invest edit [-file FILE] [-out NEWFILE] field.path JSON_VALUE")
	}
	path := *file
	if path != "" && *id != "" || *as != "" && *output != "" {
		return errors.New("choose one input and one output")
	}
	var stored storage.Scenario
	var original []byte
	var err error
	if path != "" {
		original, err = os.ReadFile(path)
	} else {
		stored, err = a.load(*id, *as != "" || *output != "")
		original = stored.Input
	}
	if err != nil {
		return err
	}
	var wire json.RawMessage
	var horizon *int
	if path == "" {
		wire, err = planwire.FromEngine(original)
	} else {
		wire, horizon, err = planwire.Unwrap(original)
		if err == nil {
			_, err = planwire.ToEngine(wire)
		}
	}
	if err != nil {
		return err
	}
	field := flags.Arg(0)
	raw, err := EditPlanField(wire, field, json.RawMessage(flags.Arg(1)))
	if err != nil {
		return err
	}
	if *output != "" || (path != "" && *as == "") {
		wire, err = planwire.FromEngine(raw)
		if err != nil {
			return err
		}
		// An edited request keeps its horizon in a new file or in place.
		if horizon != nil {
			wire, err = json.Marshal(map[string]any{"plan": wire, "months": *horizon})
			if err != nil {
				return err
			}
		}
	}
	if *output != "" {
		if err = saveNewPlan(*output, wire); err != nil {
			return err
		}
		if a.mode == cli.JSON {
			return json.NewEncoder(out).Encode(map[string]any{"file": *output, "field": field})
		}
		fmt.Fprintln(out, "Saved", *output)
		if evidence := EffectiveBudgetCash(raw); evidence != nil {
			fmt.Fprintf(out, "Starting cash snapshot: %s.\n", evidence)
		}
		return nil
	}
	if *as != "" || path == "" {
		if *as != "" {
			stored = storage.Scenario{ID: *as}
		}
		stored.Input = raw
		if err = a.save(stored); err != nil {
			return err
		}
		if a.mode == cli.JSON {
			return json.NewEncoder(out).Encode(map[string]any{"scenario": stored.ID, "field": field})
		}
		fmt.Fprintln(out, "Saved scenario:", stored.ID)
		if *as != "" {
			if evidence := EffectiveBudgetCash(raw); evidence != nil {
				fmt.Fprintf(out, "Starting cash snapshot: %s.\n", evidence)
			}
		} else if stored.CashSource != "" && changesOpeningCash(field) {
			fmt.Fprintln(out, "Updated the independent assumption. Forecasts use linked Budget cash until you run use-budget-cash -unlink.")
		}
		return nil
	}
	if err = replacePlan(path, original, wire); err != nil {
		return err
	}
	if a.mode == cli.JSON {
		return json.NewEncoder(out).Encode(map[string]any{"file": path, "field": field})
	}
	fmt.Fprintln(out, "Updated", path)
	return nil
}
func changesOpeningCash(field string) bool {
	return field == "cash" || field == "cash.initialValue" || strings.HasPrefix(field, "cash.initialValue.")
}

// EditPlanField applies one canonical field edit and returns the validated engine document.
func EditPlanField(wire json.RawMessage, field string, value json.RawMessage) (json.RawMessage, error) {
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(wire))
	decoder.UseNumber()
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}
	if !json.Valid(value) {
		return nil, contractjson.Invalid(errors.New("invalid JSON value"))
	}
	if err := setValue(doc, field, value); err != nil {
		return nil, contractjson.Invalid(err)
	}
	wire, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	raw, err := planwire.ToEngine(wire)
	if err != nil {
		return nil, err
	}
	if changesOpeningCash(field) {
		var parts map[string]json.RawMessage
		if err = json.Unmarshal(raw, &parts); err != nil {
			return nil, err
		}
		var cash map[string]json.RawMessage
		if err = json.Unmarshal(parts["cash"], &cash); err != nil {
			return nil, err
		}
		delete(cash, "budgetObservation")
		delete(cash, "manualObservation")
		parts["cash"], err = json.Marshal(cash)
		if err != nil {
			return nil, err
		}
		raw, err = json.Marshal(parts)
		if err != nil {
			return nil, err
		}
	}
	return raw, nil
}

func replacePlan(path string, original, raw []byte) error {
	// Hold the lock only during compare-and-replace, never during a prompt.
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("could not lock plan for editing: %w", err)
	}
	defer os.Remove(lock.Name())
	if err = lock.Close(); err != nil {
		return err
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, original) {
		return errors.New("plan changed during edit; retry using the latest file")
	}
	staged, err := os.CreateTemp(filepath.Dir(path), ".plan-*")
	if err != nil {
		return err
	}
	defer os.Remove(staged.Name())
	if _, err = staged.Write(append(raw, '\n')); err != nil {
		staged.Close()
		return err
	}
	if err = staged.Close(); err != nil {
		return err
	}
	return os.Rename(staged.Name(), path)
}
