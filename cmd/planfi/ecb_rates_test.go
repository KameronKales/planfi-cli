package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestECBRateImport(t *testing.T) {
	c := isolatedCLI(t)
	file := filepath.Join("..", "..", "examples", "ecb-household-rates.xml")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	rates := string(data)
	base := []string{"data", "exchange-rates", "-currencies", "USD,GBP", "-from", "2026-01-08", "-through", "2026-01-09", "-file"}
	for _, bad := range []string{rates[:len(rates)-7], strings.Replace(rates, "0.80", "-0.80", 1)} {
		if _, err := c.call(bad, append(base, "-")...); err == nil {
			t.Fatal("invalid import succeeded")
		}
		if _, err := os.Stat(os.Getenv("PLANFI_DB")); !os.IsNotExist(err) {
			t.Fatalf("invalid feed opened household: %v", err)
		}
	}
	first := operationResult(t, c, "", append(base, file)...)
	if field[int](t, first, "saved") != 4 || field[int](t, first, "unchanged") != 0 {
		t.Fatal(string(first))
	}
	next := operationResult(t, c, rates, append(base, "-")...)
	if field[int](t, next, "saved") != 0 || field[int](t, next, "unchanged") != 4 {
		t.Fatal(string(next))
	}
	// New CAD observations ahead of the conflicting trailing GBP row must roll back.
	conflict := strings.ReplaceAll(rates, `<Cube currency="USD"`, `<Cube currency="CAD" rate="1.50"/><Cube currency="USD"`)
	all := []string{"data", "exchange-rates", "-currencies", "CAD,USD,GBP", "-from", "2026-01-08", "-through", "2026-01-09", "-file", "-"}
	if _, err := c.call(strings.Replace(conflict, "0.75", "0.76", 1), all...); err == nil {
		t.Fatal("conflict accepted")
	}
	correct := operationResult(t, c, conflict, all...)
	if field[int](t, correct, "saved") != 2 || field[int](t, correct, "unchanged") != 4 {
		t.Fatal(string(correct))
	}
	if out := c.must("", "help", "data", "exchange-rates"); !strings.Contains(out, "-through") {
		t.Fatal(out)
	}
}
