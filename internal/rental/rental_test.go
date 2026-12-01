package rental

import (
	"strings"
	"testing"
)

const sample = `{"city":"Sample City","state":"nc","adr":120,"occupancy":0,"source":"Property survey","asOf":"2026-10"}`

func TestRentalSnapshotValidation(t *testing.T) {
	wrap := func(rows string) string { return `{"schemaVersion":1,"markets":[` + rows + `]}` }
	ok, err := Decode([]byte(wrap(sample)))
	if err != nil || len(ok) != 1 || ok[0].MarketKey != "sample-city-nc" || ok[0].Occupancy != 0 || ok[0].ADR != 120 {
		t.Fatal(ok, err)
	}
	cases := []string{
		strings.Replace(wrap(sample), `"schemaVersion":1`, `"schemaVersion":2`, 1),
		wrap(sample + "," + sample),
		wrap(strings.Replace(sample, `"occupancy":0,`, "", 1)),
		wrap(strings.Replace(sample, `"adr":120,`, "", 1)),
		wrap(strings.Replace(sample, `"occupancy":0`, `"occupancy":1.1`, 1)),
		wrap(strings.Replace(sample, `"asOf":"2026-10"`, `"asOf":"2026-13"`, 1)),
		wrap(strings.Replace(sample, `"state":"nc"`, `"state":"XX"`, 1)),
		wrap(strings.Replace(sample, `"source":"Property survey"`, `"source":""`, 1)),
		wrap(strings.Replace(sample, `"adr":120`, `"amount":120`, 1)),
		wrap(sample) + `{}`,
	}
	for _, input := range cases {
		if _, err := Decode([]byte(input)); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
}
