package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestStoreAssetsCurrencyDualWriteThreeBackends(t *testing.T) {
	ctx := t.Context()

	type backendSummary struct {
		records map[string]int64
		state   planning.HouseholdState
	}
	var baseline *backendSummary

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var st household.Store
			var target string
			var err error
			switch backend {
			case "memory":
				st = memory.New()
			case "sqlite":
				target = filepath.Join(t.TempDir(), "assets-currency-dual.sqlite")
				st, err = storage.OpenStore(ctx, target)
				if err != nil && strings.Contains(err.Error(), "SQLite") {
					t.Skip(err)
				}
			case "postgres":
				target = disposablePostgres(t)
				st, err = storage.OpenStore(ctx, target)
			}
			if err != nil {
				t.Fatalf("OpenStore(%s): %v", backend, err)
			}
			h, err := planning.WithStore(st)
			if err != nil {
				st.Close()
				t.Fatalf("WithStore(%s): %v", backend, err)
			}
			defer h.Close()

			// 1. Equity grant multi-revision + archive.
			shares1, err := planning.ParseShareQuantity("100.25")
			if err != nil {
				t.Fatal(err)
			}
			shares2, err := planning.ParseShareQuantity("150.75")
			if err != nil {
				t.Fatal(err)
			}
			grant := planning.EquityGrant{
				ID:          "rsu-2025",
				Kind:        "rsu",
				Symbol:      "SYNTH",
				Owner:       "Alex",
				GrantDate:   "2025-01-15",
				TotalShares: shares1,
				VestingSchedule: []planning.EquityVestTranche{
					{ID: "t1", VestDate: "2026-01-15", Shares: shares1},
				},
			}
			g1, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: grant})
			if err != nil || g1.Revision != "1" {
				t.Fatalf("SaveEquityGrant create: (%+v, %v)", g1, err)
			}
			grant.TotalShares = shares2
			g2, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: grant, Revision: g1.Revision})
			if err != nil || g2.Revision != "2" {
				t.Fatalf("SaveEquityGrant edit: (%+v, %v)", g2, err)
			}
			if _, err := h.ArchiveEquityGrant(ctx, "rsu-2025", g2.Revision); err != nil {
				t.Fatalf("ArchiveEquityGrant: %v", err)
			}

			// 2. Real estate property multi-revision + archive.
			prop := planning.RealEstateProperty{
				ID:                        "primary-1",
				Name:                      "Oak Residence",
				Kind:                      "primary_residence",
				Owner:                     "Alex",
				PurchaseDate:              "2020-05-01",
				PurchasePrice:             planning.USDFromCents(45000025),
				ClosingCosts:              planning.USDFromCents(1150075),
				CapitalImprovements:       planning.USDFromCents(1250050),
				PrimaryResidenceStartDate: "2020-05-01",
				PrimaryResidenceEndDate:   "2026-05-01",
			}
			p1, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop})
			if err != nil || p1.Revision != "1" {
				t.Fatalf("SaveRealEstateProperty create: (%+v, %v)", p1, err)
			}
			prop.CapitalImprovements = planning.USDFromCents(2250099)
			p2, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop, Revision: p1.Revision})
			if err != nil || p2.Revision != "2" {
				t.Fatalf("SaveRealEstateProperty edit: (%+v, %v)", p2, err)
			}
			if _, err := h.ArchiveRealEstateProperty(ctx, "primary-1", p2.Revision); err != nil {
				t.Fatalf("ArchiveRealEstateProperty: %v", err)
			}

			// 3. HSA receipt multi-revision (reimbursedOn change + non-reimbursed edit) + archive.
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "hsa-1",
					Name:        "HSA",
					Kind:        "hsa",
					Institution: "Example HSA",
					Owners:      []string{"Alex"},
					OpenedOn:    "2023-01-01",
					AsOf:        "2026-01-01",
					Balance:     planning.KnownBalance(planning.USDFromCents(200000)),
				},
			}); err != nil {
				t.Fatalf("SaveInvestmentAccount: %v", err)
			}
			rx := planning.HSAReceipt{
				ID:           "rx-1",
				HSAAccountID: "hsa-1",
				ServiceDate:  "2024-04-10",
				Provider:     "Clinic",
				Amount:       planning.USDFromCents(62543),
			}
			r1, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{Receipt: rx})
			if err != nil || r1.Revision != "1" {
				t.Fatalf("SaveHSAReceipt create: (%+v, %v)", r1, err)
			}
			rx.ReimbursedAmount = planning.USDFromCents(25000)
			rx.ReimbursedOn = "2025-07-01"
			r2, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{Receipt: rx, Revision: r1.Revision})
			if err != nil || r2.Revision != "2" {
				t.Fatalf("SaveHSAReceipt edit: (%+v, %v)", r2, err)
			}
			if _, err := h.ArchiveHSAReceipt(ctx, "rx-1", r2.Revision); err != nil {
				t.Fatalf("ArchiveHSAReceipt: %v", err)
			}

			// 4. Currency settings, rates, accounts, postings, targets, CAS update, idempotent replay, unlink tombstone.
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "GBP", ExpectedCurrency: "EUR"}); err != nil {
				t.Fatal(err)
			}
			rate := planning.StatementQuote{
				Date:          "2026-02-15",
				BaseCurrency:  "EUR",
				QuoteCurrency: "USD",
				Rate:          "1.084250",
				Source:        "ecb",
			}
			if _, err := h.SaveExchangeRates(ctx, planning.SaveExchangeRatesRequest{Rates: []planning.StatementQuote{rate}}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveExchangeRates(ctx, planning.SaveExchangeRatesRequest{Rates: []planning.StatementQuote{rate}}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
				BankID:      "demo",
				AccountID:   "100",
				Destination: "usd-checking",
				Statement:   "Date,Payee,Amount,Ref\n2026-02-20,FX Wire,108.43,FX1\n",
				CSVMapping: &planning.BankCSVMapping{
					Currency:        "USD",
					DateFormat:      "YYYY-MM-DD",
					DateColumn:      "Date",
					PayeeColumn:     "Payee",
					AmountColumn:    "Amount",
					ReferenceColumn: "Ref",
				},
			}); err != nil {
				t.Fatal(err)
			}
			prevTarget := planning.CurrencyAmount{Currency: "EUR", Amount: "400.00"}
			if _, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				Accounts: []planning.CurrencyAccount{{
					ID:      "eur-checking",
					Date:    "2026-01-01",
					Opening: planning.CurrencyAmount{Currency: "EUR", Amount: "1500.25"},
				}},
				Postings: []planning.CurrencyPosting{
					{
						ID:       "eur-exp-1",
						Date:     "2026-02-18",
						Account:  "eur-checking",
						Kind:     "expense",
						Amount:   planning.CurrencyAmount{Currency: "EUR", Amount: "42.50"},
						Category: "groceries",
					},
					{
						ID:       "fx-link-1",
						Date:     "2026-02-20",
						Account:  "eur-checking",
						Kind:     "transfer",
						Amount:   planning.CurrencyAmount{Currency: "EUR", Amount: "100.00"},
						To:       "usd-checking",
						Received: &planning.CurrencyAmount{Currency: "USD", Amount: "108.43"},
						BankLeg:  &planning.CurrencyBankLeg{FITID: "FX1", Date: "2026-02-20"},
					},
				},
				Targets: []planning.CurrencyBudgetTarget{{
					Month:    "2026-03",
					Category: "groceries",
					Target:   prevTarget,
				}},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				UnlinkBankTransfers: []string{"fx-link-1"},
				Targets: []planning.CurrencyBudgetTarget{{
					Month:    "2026-03",
					Category: "groceries",
					Target:   planning.CurrencyAmount{Currency: "EUR", Amount: "475.50"},
					Previous: &prevTarget,
				}},
			}); err != nil {
				t.Fatal(err)
			}

			// 5. Lazy pre-v13 seeding across all 4 domains on every backend.
			legacyGrant := planning.EquityGrant{
				ID:          "pre-grant",
				Kind:        "rsu",
				Symbol:      "SYNTH",
				Owner:       "Alex",
				GrantDate:   "2022-02-01",
				TotalShares: shares1,
				VestingSchedule: []planning.EquityVestTranche{
					{ID: "t1", VestDate: "2023-02-01", Shares: shares1},
				},
			}
			legacyGrantRaw, err := json.Marshal(legacyGrant)
			if err != nil {
				t.Fatal(err)
			}
			legacyProp := planning.RealEstateProperty{
				ID:                        "pre-prop",
				Name:                      "Pre Prop",
				Kind:                      "primary_residence",
				Owner:                     "Alex",
				PurchaseDate:              "2018-04-01",
				PurchasePrice:             planning.USDFromCents(31000000),
				PrimaryResidenceStartDate: "2018-04-01",
				PrimaryResidenceEndDate:   "2026-04-01",
			}
			legacyPropRaw, err := json.Marshal(legacyProp)
			if err != nil {
				t.Fatal(err)
			}
			legacyRx := planning.HSAReceipt{
				ID:           "pre-rx",
				HSAAccountID: "hsa-1",
				ServiceDate:  "2024-02-01",
				Provider:     "Pre Clinic",
				Amount:       planning.USDFromCents(19995),
			}
			legacyRxRaw, err := json.Marshal(legacyRx)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(w household.Writer) error {
				if err := storage.Put(w, storage.K("equitygrant", "pre-grant"), map[string]any{"revision": int64(2), "grant_json": string(legacyGrantRaw)}); err != nil {
					return err
				}
				if err := storage.Put(w, storage.K("realestate", "pre-prop"), map[string]any{"revision": int64(2), "property_json": string(legacyPropRaw)}); err != nil {
					return err
				}
				if err := storage.Put(w, storage.K("hsareceipt", "pre-rx"), map[string]any{"revision": int64(2), "receipt_json": string(legacyRxRaw)}); err != nil {
					return err
				}
				return storage.Put(w, storage.K("currency", "target", "2026-04/travel"), map[string]string{
					"document": `{"month":"2026-04","category":"travel","target":{"currency":"EUR","amount":"200.00"}}`,
				})
			}); err != nil {
				t.Fatalf("seed pre-v13 rows: %v", err)
			}
			if _, err := h.ArchiveEquityGrant(ctx, "pre-grant", "2"); err != nil {
				t.Fatalf("archive pre-v13 grant: %v", err)
			}
			if _, err := h.ArchiveRealEstateProperty(ctx, "pre-prop", "2"); err != nil {
				t.Fatalf("archive pre-v13 prop: %v", err)
			}
			if _, err := h.ArchiveHSAReceipt(ctx, "pre-rx", "2"); err != nil {
				t.Fatalf("archive pre-v13 rx: %v", err)
			}
			prevTravel := planning.CurrencyAmount{Currency: "EUR", Amount: "200.00"}
			if _, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				Targets: []planning.CurrencyBudgetTarget{{
					Month:    "2026-04",
					Category: "travel",
					Target:   planning.CurrencyAmount{Currency: "EUR", Amount: "275.00"},
					Previous: &prevTravel,
				}},
			}); err != nil {
				t.Fatalf("CAS update pre-v13 target: %v", err)
			}

			// 6. Verify reports 0 issues and exact revision counts.
			ver, err := h.Verify(ctx)
			if err != nil || !ver.Valid || len(ver.Issues) != 0 {
				t.Fatalf("Verify(%s) = (%+v, %v), want valid with 0 issues", backend, ver, err)
			}
			wantCounts := map[string]int64{
				"equity_grant":                  2,
				"equity_grant_revision":         5, // 3 (rsu-2025) + 2 (pre-grant seed+archive)
				"real_estate_property":          2,
				"real_estate_property_revision": 5, // 3 (primary-1) + 2 (pre-prop seed+archive)
				"hsa_receipt":                   2,
				"hsa_receipt_revision":          5,  // 3 (rx-1) + 2 (pre-rx seed+archive)
				"household_currency_record":     6,  // reporting, rate, account, exp-1, target 03, target 04 (fx-link-1 tombstoned)
				"household_currency_revision":   11, // reporting(2) + rate(1) + acct(1) + exp(1) + fx-link(2: active+tombstone) + target03(2) + target04(2: seed+update)
			}
			for col, want := range wantCounts {
				if got := ver.Records[col]; got != want {
					t.Fatalf("%s count[%q] = %d, want %d (all=%+v)", backend, col, got, want, ver.Records)
				}
			}

			// 7. Copy and HouseholdSnapshot/v1 round-trip parity on file/URL backends.
			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(%s): %v", backend, err)
			}
			if target != "" {
				var snap bytes.Buffer
				if _, err := storage.ExportSnapshot(ctx, target, &snap); err != nil {
					t.Fatalf("ExportSnapshot(%s): %v", backend, err)
				}
				copyPath := filepath.Join(t.TempDir(), "copied.sqlite")
				if err := storage.Copy(ctx, target, copyPath); err != nil {
					t.Fatalf("Copy(%s -> sqlite): %v", backend, err)
				}
				copyVerify, err := storage.VerifyStore(ctx, copyPath)
				if err != nil {
					t.Fatalf("VerifyStore(copy): %v", err)
				}
				if !reflect.DeepEqual(copyVerify.Records, ver.Records) {
					t.Fatalf("Copy records mismatch:\ncopy=%+v\nsrc=%+v", copyVerify.Records, ver.Records)
				}

				snapPath := filepath.Join(t.TempDir(), "snap.sqlite")
				if _, err := storage.ImportSnapshot(ctx, snapPath, bytes.NewReader(snap.Bytes())); err != nil {
					t.Fatalf("ImportSnapshot(sqlite): %v", err)
				}
				snapVerify, err := storage.VerifyStore(ctx, snapPath)
				if err != nil {
					t.Fatalf("VerifyStore(snap): %v", err)
				}
				if !reflect.DeepEqual(snapVerify.Records, ver.Records) {
					t.Fatalf("Snapshot records mismatch:\nsnap=%+v\nsrc=%+v", snapVerify.Records, ver.Records)
				}
				restoredH, err := planning.Open(ctx, snapPath)
				if err != nil {
					t.Fatalf("Open(snap): %v", err)
				}
				defer restoredH.Close()
				restoredState, err := restoredH.StateSummary(ctx)
				if err != nil {
					t.Fatalf("restored StateSummary: %v", err)
				}
				if !reflect.DeepEqual(restoredState, state) {
					t.Fatalf("restored StateSummary mismatch:\ngot:  %+v\nwant: %+v", restoredState, state)
				}
			}

			if baseline == nil {
				baseline = &backendSummary{records: ver.Records, state: state}
			} else {
				if !reflect.DeepEqual(ver.Records, baseline.records) {
					t.Fatalf("%s records != memory baseline:\ngot:  %+v\nwant: %+v", backend, ver.Records, baseline.records)
				}
				if state.Accounts != baseline.state.Accounts || state.Currency != baseline.state.Currency || state.ReportingCurrency != baseline.state.ReportingCurrency {
					t.Fatalf("%s asset/currency StateSummary != memory baseline:\ngot:  %+v\nwant: %+v", backend, state, baseline.state)
				}
			}
		})
	}
}
