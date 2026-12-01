package budget

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestWhatIfChildcareAndOneOff(t *testing.T) {
	p := Plan{Balance: &SavedBalance{Balance: Balance{"2027-04-17", 100000}}, Entries: []SavedEntry{{Entry: Entry{ID: "care", Name: "Daycare", Amount: 1000, Kind: "expense", Frequency: "monthly", Start: "2027-07-01"}}}}
	before, _ := json.Marshal(p)
	i := scenarioInput{From: "2027-05", Through: "2027-12", Changes: []ScenarioChange{{ID: "care", Start: "2027-05-01"}, {Add: &Entry{ID: "trip", Name: "Trip", Amount: 5000, Kind: "expense", Frequency: "once", Start: "2027-06-15"}}}}
	out, err := simulateCash(p, i)
	if err != nil || len(out.Months) != 8 || out.Months[0].Delta != -1000 || out.Months[1].Delta != -7000 || out.Lowest.Month != "2027-12" || out.Lowest.Scenario != 87000 || out.Lowest.ScenarioUnassigned != 87000 {
		t.Fatal(out, err)
	}
	after, _ := json.Marshal(p)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("saved plan mutated")
	}
	p.Closes = []MonthClose{{Month: "2027-06", Actual: 99000}}
	out, err = simulateCash(p, i)
	if err != nil || out.Months[1].Delta != 0 || out.Months[2].Delta != 0 {
		t.Fatal(out, err)
	}
}
func TestWhatIfValidation(t *testing.T) {
	p := overviewPlan()
	q := int64(30)
	for _, changes := range [][]ScenarioChange{nil, make([]ScenarioChange, 101), {{ID: "bill"}}, {{ID: "missing", Amount: &q}}, {{ID: "bill", Start: "bad"}}, {{ID: "bill", Amount: &q}, {ID: "bill", Amount: &q}}, {{Add: &p.Entries[0].Entry}}, {{Add: &p.Entries[0].Entry, ID: "bill"}}, {{Add: &Entry{ID: "oneoff", Name: "X", Kind: "expense", Frequency: "monthly", Amount: 10, Start: "2030-07-01", CardID: "unknown"}}}} {
		if _, err := scenarioPlan(p, changes); err == nil {
			t.Fatal(changes)
		}
	}
	for _, i := range []scenarioInput{{From: "bad"}, {From: "2030-06", Through: "bad"}, {From: "2030-06", Through: "2030-05"}, {From: "2030-05", Through: "2030-07"}, {From: "2030-06", Through: "2030-07"}, {From: "2030-06", Through: "2050-06", Changes: []ScenarioChange{{ID: "bill", Amount: &q}}}} {
		if _, err := simulateCash(p, i); err == nil {
			t.Fatal(i)
		}
	}
}
