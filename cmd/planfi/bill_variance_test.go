package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestBillVarianceCLIAndGoParity(t *testing.T) {
	c := isolatedCLI(t)
	ctx := t.Context()

	// Seed a synthetic household via real CLI ops with non-round USD amounts.
	operationResult(t, c, `{"date":"2026-01-01","amount":{"currency":"USD","amount":"8500.00"}}`, "ops", "set-opening-cash")
	for _, entryJSON := range []string{
		`{"entry":{"id":"bv-fiber","name":"Fiber Net","kind":"expense","frequency":"monthly","startDate":"2026-01-05","category":"utilities","amount":{"currency":"USD","amount":"64.37"}}}`,
		`{"entry":{"id":"bv-clean","name":"Weekly Yard","kind":"expense","frequency":"weekly","startDate":"2026-01-04","category":"home","amount":{"currency":"USD","amount":"37.50"}}}`,
		`{"entry":{"id":"bv-gym","name":"Peak Gym","kind":"expense","frequency":"monthly","startDate":"2026-01-12","category":"fitness","amount":{"currency":"USD","amount":"42.15"}}}`,
		`{"entry":{"id":"bv-rent","name":"Maple Rent","kind":"expense","frequency":"monthly","startDate":"2026-01-31","category":"housing","amount":{"currency":"USD","amount":"1750.00"}}}`,
	} {
		operationResult(t, c, entryJSON, "ops", "save-entry")
	}

	// Zero-posting guard before any bank postings exist.
	emptyCLI := operationResult(t, c, `{"month":"2026-01","asOf":"2026-01-20"}`, "ops", "bill-variance")
	var emptyRep planning.BillVarianceReport
	if err := json.Unmarshal(emptyCLI, &emptyRep); err != nil {
		t.Fatal(err)
	}
	if emptyRep.EvidenceStatus != "no_bank_postings" || emptyRep.BankPostingCount != 0 || emptyRep.ActualTotal.Cents() != 0 {
		t.Fatalf("expected no_bank_postings before imports, got %+v", emptyRep)
	}

	// Record postings across Jan-Feb 2026:
	// - bv-fiber: Jan -$64.37 (split across 2 categories), Feb -$72.87 (+$8.50 drift -> +$102.00/yr)
	// - bv-clean: all 4 Jan Sundays matched at -$37.50
	// - bv-rent: Jan 31 scheduled rent clears Feb 2 (month-boundary shift, +2 days)
	// - Unmatched recurring: CloudMusic #101 (Jan -$11.99) & CloudMusic #202 (Feb -$11.99)
	for _, postJSON := range []string{
		`{"id":"fit-fiber-jan","destination":"checking","date":"2026-01-05","payee":"Fiber Net Autopay","amount":{"currency":"USD","amount":"-64.37"},"allocations":[{"category":"utilities","amount":{"currency":"USD","amount":"44.37"}},{"category":"office","amount":{"currency":"USD","amount":"20.00"}}]}`,
		`{"id":"fit-fiber-feb","destination":"checking","date":"2026-02-05","payee":"Fiber Net Autopay","amount":{"currency":"USD","amount":"-72.87"}}`,
		`{"id":"fit-yard-1","destination":"checking","date":"2026-01-04","payee":"Weekly Yard Care","amount":{"currency":"USD","amount":"-37.50"}}`,
		`{"id":"fit-yard-2","destination":"checking","date":"2026-01-11","payee":"Weekly Yard Care","amount":{"currency":"USD","amount":"-37.50"}}`,
		`{"id":"fit-yard-3","destination":"checking","date":"2026-01-18","payee":"Weekly Yard Care","amount":{"currency":"USD","amount":"-37.50"}}`,
		`{"id":"fit-yard-4","destination":"checking","date":"2026-01-25","payee":"Weekly Yard Care","amount":{"currency":"USD","amount":"-37.50"}}`,
		`{"id":"fit-rent-feb2","destination":"checking","date":"2026-02-02","payee":"Maple Rent LLC","amount":{"currency":"USD","amount":"-1750.00"}}`,
		`{"id":"fit-music-jan","destination":"checking","date":"2026-01-16","payee":"CloudMusic #101","amount":{"currency":"USD","amount":"-11.99"}}`,
		`{"id":"fit-music-feb","destination":"checking","date":"2026-02-16","payee":"CloudMusic #202","amount":{"currency":"USD","amount":"-11.99"}}`,
	} {
		operationResult(t, c, postJSON, "ops", "save-manual-posting")
	}

	h, err := planning.Open(ctx, os.Getenv("PLANFI_DB"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	window1 := 1
	cases := []struct {
		name string
		req  planning.BillVarianceRequest
	}{
		{name: "mid-month", req: planning.BillVarianceRequest{Month: "2026-01", AsOf: "2026-01-20"}},
		{name: "full-month-boundary", req: planning.BillVarianceRequest{Month: "2026-01"}},
		{name: "tight-window", req: planning.BillVarianceRequest{Month: "2026-01", DateWindowDays: &window1}},
		{name: "two-month-range", req: planning.BillVarianceRequest{Month: "2026-01", ThroughMonth: "2026-02"}},
	}

	var beforeState json.RawMessage = operationResult(t, c, `{}`, "ops", "household-state")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			goRep, err := h.BillVariance(ctx, tc.req)
			if err != nil {
				t.Fatal(err)
			}
			reqBytes, err := json.Marshal(tc.req)
			if err != nil {
				t.Fatal(err)
			}
			cliRaw := operationResult(t, c, string(reqBytes), "ops", "bill-variance")
			var cliRep planning.BillVarianceReport
			if err := json.Unmarshal(cliRaw, &cliRep); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(cliRep, goRep) {
				t.Fatalf("CLI vs Go mismatch:\nCLI=%+v\nGo =%+v", cliRep, goRep)
			}
		})
	}

	// Verify specific financial outcomes on full-month and multi-month reports.
	janRep, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01"})
	if err != nil {
		t.Fatal(err)
	}
	// Scheduled Jan: 64.37 + 4*37.50 (150.00) + 42.15 + 1750.00 = 2006.52 (200652 cents)
	// Actual Jan: 64.37 + 150.00 + 1750.00 = 1964.37 (196437 cents)
	if janRep.ScheduledTotal.Cents() != 200652 || janRep.ActualTotal.Cents() != 196437 || janRep.EvidenceStatus != "complete" {
		t.Fatalf("unexpected Jan totals/status: %+v", janRep)
	}

	rangeRep, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01", ThroughMonth: "2026-02"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rangeRep.PriceDrift) != 1 || rangeRep.PriceDrift[0].EntryID != "bv-fiber" ||
		rangeRep.PriceDrift[0].MonthlyDelta.Cents() != 850 || rangeRep.PriceDrift[0].AnnualizedImpact.Cents() != 10200 {
		t.Fatalf("unexpected priceDrift: %+v", rangeRep.PriceDrift)
	}
	if len(rangeRep.UnmatchedRecurring) != 1 || rangeRep.UnmatchedRecurring[0].Merchant != "CloudMusic" ||
		rangeRep.UnmatchedRecurring[0].EstimatedAnnualCost.Cents() != 14388 {
		t.Fatalf("unexpected unmatchedRecurring: %+v", rangeRep.UnmatchedRecurring)
	}

	// Read-only check: household state is unchanged after bill-variance queries.
	afterState := operationResult(t, c, `{}`, "ops", "household-state")
	if string(beforeState) != string(afterState) {
		t.Fatalf("bill-variance mutated household state:\nbefore=%s\nafter =%s", beforeState, afterState)
	}

	// Structured invalid input errors via CLI JSON and Go API.
	for _, bad := range []struct {
		body    string
		pointer string
	}{
		{body: `{"month":"2026-13"}`, pointer: "/month"},
		{body: `{"month":"2026-02","throughMonth":"2026-01"}`, pointer: "/throughMonth"},
		{body: `{"month":"2026-01","throughMonth":"2027-01"}`, pointer: "/throughMonth"},
		{body: `{"month":"2026-01","asOf":"2026/01/15"}`, pointer: "/asOf"},
		{body: `{"month":"2026-01","dateWindowDays":15}`, pointer: "/dateWindowDays"},
		{body: `{"month":"2026-01","extraField":true}`, pointer: "/extraField"},
	} {
		out, err := c.call(bad.body, "--json", "ops", "bill-variance")
		if err == nil {
			t.Fatalf("expected error for %s, got %s", bad.body, out)
		}
		var env envelope
		if json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "invalid_input" || env.Error.Pointer != bad.pointer {
			t.Fatalf("expected invalid_input at %s for %s, got %s", bad.pointer, bad.body, out)
		}
	}
	if _, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01", ThroughMonth: "2027-02"}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for >12 month span, got %v", err)
	}
}

func TestBillVarianceThreeStoreParity(t *testing.T) {
	var baseline *planning.BillVarianceReport
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "bill-variance.sqlite"))
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(600000), ""); err != nil {
				t.Fatal(err)
			}
			for _, entry := range []planning.Entry{
				{ID: "isp", Name: "North Fiber", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-05", Category: "utilities", Amount: planning.USDFromCents(6437)},
				{ID: "rent", Name: "Elm Rent", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-31", Category: "housing", Amount: planning.USDFromCents(165000)},
			} {
				if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
					t.Fatal(err)
				}
			}
			for _, post := range []planning.ManualPostingRequest{
				{ID: "fit-isp-1", Destination: "checking", Date: "2026-01-05", Payee: "North Fiber Autopay", Amount: planning.USDFromCents(-6437)},
				{ID: "fit-isp-2", Destination: "checking", Date: "2026-02-05", Payee: "North Fiber Autopay", Amount: planning.USDFromCents(-7037)},
				{ID: "fit-rent-1", Destination: "checking", Date: "2026-02-01", Payee: "Elm Rent LLC", Amount: planning.USDFromCents(-165000)},
				{ID: "fit-sub-1", Destination: "checking", Date: "2026-01-15", Payee: "CloudVault #881", Amount: planning.USDFromCents(-1299)},
				{ID: "fit-sub-2", Destination: "checking", Date: "2026-02-15", Payee: "CloudVault #992", Amount: planning.USDFromCents(-1299)},
			} {
				if _, err := h.SaveManualPosting(ctx, post); err != nil {
					t.Fatal(err)
				}
			}

			got, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01", ThroughMonth: "2026-02"})
			if err != nil {
				t.Fatal(err)
			}
			if baseline == nil {
				copyRep := got
				baseline = &copyRep
			} else if !reflect.DeepEqual(got, *baseline) {
				t.Fatalf("%s BillVariance diverged from baseline:\ngot =%+v\nwant=%+v", backend, got, *baseline)
			}
		})
	}
}
