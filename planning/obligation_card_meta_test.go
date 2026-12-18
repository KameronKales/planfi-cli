package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func boolRef(v bool) *bool { return &v }

func openObligationCardStores() []struct {
	name string
	open func(t *testing.T) (*planning.Household, household.Store, string)
} {
	return []struct {
		name string
		open func(t *testing.T) (*planning.Household, household.Store, string)
	}{
		{"memory", func(t *testing.T) (*planning.Household, household.Store, string) {
			st := memory.New()
			h, err := planning.WithStore(st)
			if err != nil {
				t.Fatal(err)
			}
			return h, st, ""
		}},
		{"sqlite", func(t *testing.T) (*planning.Household, household.Store, string) {
			requireSQLite(t)
			dbPath := filepath.Join(t.TempDir(), "obligation-card-meta.sqlite")
			h, err := planning.Open(t.Context(), dbPath)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = h.Close() })
			return h, nil, dbPath
		}},
	}
}

func assertPlanningInvalidPointer(t *testing.T, err error, wantPtr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ErrInvalidInput at %s, got nil", wantPtr)
	}
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput at %s, got %T: %v", wantPtr, err, err)
	}
	gotPtr, ok := planning.InputPointer(err)
	if !ok || gotPtr != wantPtr {
		t.Fatalf("pointer = %q (ok=%v), want %q (err=%v)", gotPtr, ok, wantPtr, err)
	}
}

func saveTestPersonEntity(t *testing.T, ctx context.Context, h *planning.Household, id, name string) planning.VersionedEnvelope[planning.HouseholdEntity] {
	t.Helper()
	env, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: id, Kind: planning.HouseholdEntityPerson, DisplayName: name},
		EffectiveAt: "2026-01-01",
	})
	if err != nil {
		t.Fatalf("SaveHouseholdEntity(%s): %v", id, err)
	}
	return env
}

func TestObligationMetaLegacyDeserializationAndCaseF3ZeroDelta(t *testing.T) {
	ctx := t.Context()

	// Strict JSON decoding checks on planning.Entry and planning.RecurringObligationMeta.
	for _, badJSON := range []string{
		`{"id":"elec","name":"Electric","kind":"expense","frequency":"monthly","startDate":"2026-05-01","amount":{"currency":"USD","amount":"149.99"},"obligationMeta":null}`,
		`{"id":"elec","name":"Electric","kind":"expense","frequency":"monthly","startDate":"2026-05-01","amount":{"currency":"USD","amount":"149.99"},"obligationMeta":{"autopay":null}}`,
		`{"id":"elec","name":"Electric","kind":"expense","frequency":"monthly","startDate":"2026-05-01","amount":{"currency":"USD","amount":"149.99"},"obligationMeta":{"unknownKey":"x"}}`,
	} {
		var tmp planning.Entry
		if err := json.Unmarshal([]byte(badJSON), &tmp); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for %s, got %v", badJSON, err)
		}
	}

	// Legacy raw v1/budget Entry and Card rows deserialize with nil ObligationMeta and empty card metadata.
	t.Run("legacy v1/budget payload deserialization", func(t *testing.T) {
		st := memory.New()
		if err := st.Update(ctx, func(tx household.Writer) error {
			cardRow, _ := json.Marshal(map[string]string{
				"revision": "rev-card-1",
				"payload":  `{"id":"everyday","name":"Everyday Card","closing_day":26,"payment_day":20}`,
			})
			if err := tx.Put(storage.K("budget", "@card/everyday"), cardRow); err != nil {
				return err
			}
			entryRow, _ := json.Marshal(map[string]string{
				"revision": "rev-entry-1",
				"payload":  `{"id":"electric","name":"Electric","kind":"expense","amount_cents":14999,"frequency":"monthly","start_date":"2026-05-05","card_id":"everyday"}`,
			})
			return tx.Put(storage.K("budget", "electric"), entryRow)
		}); err != nil {
			t.Fatalf("seed legacy v1/budget rows: %v", err)
		}
		h, err := planning.WithStore(st)
		if err != nil {
			t.Fatal(err)
		}
		records, err := h.BudgetRecords(ctx)
		if err != nil {
			t.Fatalf("BudgetRecords: %v", err)
		}
		if len(records.Entries) != 1 || records.Entries[0].Entry.ObligationMeta != nil {
			t.Fatalf("expected legacy entry with ObligationMeta == nil, got %+v", records.Entries)
		}
		recJSON, err := json.Marshal(records)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(recJSON), "obligationMeta") {
			t.Fatalf("expected omitempty for nil ObligationMeta in BudgetRecords JSON: %s", string(recJSON))
		}
		if strings.Contains(string(recJSON), `"cards"`) {
			t.Fatalf("BudgetRecords wire shape must not contain cards field: %s", string(recJSON))
		}
		cards, err := h.ListCards(ctx)
		if err != nil {
			t.Fatalf("ListCards: %v", err)
		}
		if len(cards) != 1 || cards[0].ID != "everyday" ||
			cards[0].AutopayAccountID != "" || cards[0].PrimaryHolderEntityRef != "" || cards[0].AuthorizedUserEntityRefs != nil {
			t.Fatalf("expected legacy card with empty metadata, got %+v", cards)
		}
	})

	planRaw, err := os.ReadFile(filepath.Join("..", "examples", "plan.json"))
	if err != nil {
		t.Fatalf("read examples/plan.json: %v", err)
	}

	// Case F-3: Exact 0-cent replay delta across BudgetMonth, CashCalendar, BillVariance,
	// UpcomingCardStatements, ListBudgetRecords, and Review before vs after attaching
	// ObligationMeta and Card metadata.
	for _, st := range openObligationCardStores() {
		t.Run("case_f3_zero_delta/"+st.name, func(t *testing.T) {
			h, _, _ := st.open(t)

			// Seed active property and person entities for linkage.
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID:                        "main-home",
					Name:                      "Main Home",
					Kind:                      "primary_residence",
					Owner:                     "Alice",
					PurchaseDate:              "2021-06-01",
					PurchasePrice:             planning.USDFromCents(50000000),
					PrimaryResidenceStartDate: "2021-06-01",
					PrimaryResidenceEndDate:   "2026-06-01",
				},
			}); err != nil {
				t.Fatalf("SaveRealEstateProperty: %v", err)
			}
			saveTestPersonEntity(t, ctx, h, "alice", "Alice")
			saveTestPersonEntity(t, ctx, h, "bob", "Bob")

			// Seed Case F-3 baseline: opening cash $1,000.07 (2026-05-01), card everyday,
			// monthly card bill electric ($149.99), direct monthly bill water ($65.43),
			// booked card statement, and actual bank posting for BillVariance.
			if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(100007), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			// Seed scenario linked to Budget cash so Review exercises Budget cash projection.
			scenInfo, err := h.CreateScenarioDocument(ctx, "baseline", planRaw)
			if err != nil {
				t.Fatalf("CreateScenarioDocument: %v", err)
			}
			if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
				Scenario: "baseline",
				Action:   planning.LinkBudgetCash,
				Month:    "2026-05",
				Revision: scenInfo.Revision,
			}); err != nil {
				t.Fatalf("UseBudgetCash: %v", err)
			}
			cardBefore, err := h.SaveCard(ctx, planning.SaveCardRequest{
				ID: "everyday", Name: "Everyday Card", ClosingDay: 26, PaymentDay: 20,
			})
			if err != nil {
				t.Fatalf("SaveCard baseline: %v", err)
			}
			electricRev, err := h.SaveEntry(ctx, planning.Entry{
				ID: "electric", Name: "Electric", Kind: planning.Expense, Frequency: planning.Monthly,
				StartDate: "2026-05-05", CardID: "everyday", Amount: planning.USDFromCents(14999),
			}, "")
			if err != nil {
				t.Fatalf("SaveEntry electric baseline: %v", err)
			}
			waterRev, err := h.SaveEntry(ctx, planning.Entry{
				ID: "water", Name: "City Water", Kind: planning.Expense, Frequency: planning.Monthly,
				StartDate: "2026-05-10", Amount: planning.USDFromCents(6543),
			}, "")
			if err != nil {
				t.Fatalf("SaveEntry water baseline: %v", err)
			}
			if _, err := h.SaveCardStatement(ctx, planning.SaveCardStatementRequest{
				CardID: "everyday", PaymentMonth: "2026-06", Amount: planning.USDFromCents(14999),
			}); err != nil {
				t.Fatalf("SaveCardStatement baseline: %v", err)
			}
			if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID: "water-may", Destination: "checking", Date: "2026-05-10",
				Payee: "City Water", Amount: planning.USDFromCents(-6543),
			}); err != nil {
				t.Fatalf("SaveManualPosting baseline: %v", err)
			}

			// Snapshot all baseline financial reads.
			bmBefore, err := h.MonthlyBudget(ctx, "2026-05")
			if err != nil {
				t.Fatalf("MonthlyBudget before: %v", err)
			}
			bmJunBefore, err := h.MonthlyBudget(ctx, "2026-06")
			if err != nil {
				t.Fatalf("MonthlyBudget June before: %v", err)
			}
			calBefore, err := h.CashCalendar(ctx, planning.CashCalendarPeriod{
				Month: "2026-05", ThroughMonth: "2026-06", ReserveFloor: planning.USDFromCents(10000),
			})
			if err != nil {
				t.Fatalf("CashCalendar before: %v", err)
			}
			bvBefore, err := h.BillVariance(ctx, planning.BillVarianceRequest{
				Month: "2026-05", ThroughMonth: "2026-05",
			})
			if err != nil {
				t.Fatalf("BillVariance before: %v", err)
			}
			ucsBefore, err := h.UpcomingCardStatements(ctx, "2026-06")
			if err != nil {
				t.Fatalf("UpcomingCardStatements before: %v", err)
			}
			revBefore, err := h.Review(ctx, "baseline", "2026-05-31")
			if err != nil {
				t.Fatalf("Review before: %v", err)
			}

			// Now attach full Card metadata and full RecurringObligationMeta on both bills.
			cardAfter, err := h.SaveCard(ctx, planning.SaveCardRequest{
				ID: "everyday", Name: "Everyday Card", ClosingDay: 26, PaymentDay: 20,
				AutopayAccountID:         "checking-main",
				PrimaryHolderEntityRef:   "entity:alice",
				AuthorizedUserEntityRefs: []string{"entity:bob"},
				Revision:                 cardBefore.Revision,
			})
			if err != nil {
				t.Fatalf("SaveCard with metadata: %v", err)
			}
			if cardAfter.Revision == cardBefore.Revision {
				t.Fatal("expected SaveCard metadata edit to bump revision")
			}

			electricMeta := &planning.RecurringObligationMeta{
				LinkedPropertyID:   "main-home",
				Provider:           "Austin Energy",
				AccountNumberLast4: "4821",
				Autopay:            boolRef(true),
				PaymentMethodRef:   "card:everyday",
				PortalURL:          "https://austinenergy.example.com/portal",
				Notes:              "Auto-billed to everyday card",
			}
			electricRev2, err := h.SaveEntry(ctx, planning.Entry{
				ID: "electric", Name: "Electric", Kind: planning.Expense, Frequency: planning.Monthly,
				StartDate: "2026-05-05", CardID: "everyday", Amount: planning.USDFromCents(14999),
				ObligationMeta: electricMeta,
			}, electricRev)
			if err != nil {
				t.Fatalf("SaveEntry electric with meta: %v", err)
			}

			waterMeta := &planning.RecurringObligationMeta{
				LinkedPropertyID:   "main-home",
				Provider:           "City Water Utility",
				AccountNumberLast4: "0099",
				Autopay:            boolRef(false),
				PaymentMethodRef:   "account:checking-main",
				PortalURL:          "https://water.example.com/pay",
				Notes:              "Manual ACH on the 10th\n\tConfirm meter reading",
			}
			waterRev2, err := h.SaveEntry(ctx, planning.Entry{
				ID: "water", Name: "City Water", Kind: planning.Expense, Frequency: planning.Monthly,
				StartDate: "2026-05-10", Amount: planning.USDFromCents(6543),
				ObligationMeta: waterMeta,
			}, waterRev)
			if err != nil {
				t.Fatalf("SaveEntry water with meta: %v", err)
			}

			// Re-run every financial read and assert exact 0-cent replay delta.
			bmAfter, err := h.MonthlyBudget(ctx, "2026-05")
			if err != nil {
				t.Fatalf("MonthlyBudget after: %v", err)
			}
			bmJunAfter, err := h.MonthlyBudget(ctx, "2026-06")
			if err != nil {
				t.Fatalf("MonthlyBudget June after: %v", err)
			}
			calAfter, err := h.CashCalendar(ctx, planning.CashCalendarPeriod{
				Month: "2026-05", ThroughMonth: "2026-06", ReserveFloor: planning.USDFromCents(10000),
			})
			if err != nil {
				t.Fatalf("CashCalendar after: %v", err)
			}
			bvAfter, err := h.BillVariance(ctx, planning.BillVarianceRequest{
				Month: "2026-05", ThroughMonth: "2026-05",
			})
			if err != nil {
				t.Fatalf("BillVariance after: %v", err)
			}
			ucsAfter, err := h.UpcomingCardStatements(ctx, "2026-06")
			if err != nil {
				t.Fatalf("UpcomingCardStatements after: %v", err)
			}
			revAfter, err := h.Review(ctx, "baseline", "2026-05-31")
			if err != nil {
				t.Fatalf("Review after: %v", err)
			}

			if !reflect.DeepEqual(bmBefore, bmAfter) {
				t.Fatalf("MonthlyBudget 2026-05 delta:\nbefore=%+v\nafter =%+v", bmBefore, bmAfter)
			}
			if !reflect.DeepEqual(bmJunBefore, bmJunAfter) {
				t.Fatalf("MonthlyBudget 2026-06 delta:\nbefore=%+v\nafter =%+v", bmJunBefore, bmJunAfter)
			}
			if !reflect.DeepEqual(calBefore, calAfter) {
				t.Fatalf("CashCalendar delta:\nbefore=%+v\nafter =%+v", calBefore, calAfter)
			}
			if !reflect.DeepEqual(bvBefore, bvAfter) {
				t.Fatalf("BillVariance delta:\nbefore=%+v\nafter =%+v", bvBefore, bvAfter)
			}
			if !reflect.DeepEqual(ucsBefore, ucsAfter) {
				t.Fatalf("UpcomingCardStatements delta:\nbefore=%+v\nafter =%+v", ucsBefore, ucsAfter)
			}
			if !reflect.DeepEqual(revBefore, revAfter) {
				t.Fatalf("Review delta:\nbefore=%+v\nafter =%+v", revBefore, revAfter)
			}

			// BudgetRecords round-trips ObligationMeta verbatim and omits when nil.
			records, err := h.BudgetRecords(ctx)
			if err != nil {
				t.Fatalf("BudgetRecords after: %v", err)
			}
			byID := make(map[string]planning.EntryRecord, len(records.Entries))
			for _, rec := range records.Entries {
				byID[rec.Entry.ID] = rec
			}
			if !reflect.DeepEqual(byID["electric"].Entry.ObligationMeta, electricMeta) {
				t.Fatalf("electric ObligationMeta round-trip mismatch:\ngot =%+v\nwant=%+v", byID["electric"].Entry.ObligationMeta, electricMeta)
			}
			if !reflect.DeepEqual(byID["water"].Entry.ObligationMeta, waterMeta) {
				t.Fatalf("water ObligationMeta round-trip mismatch:\ngot =%+v\nwant=%+v", byID["water"].Entry.ObligationMeta, waterMeta)
			}

			// Verify revision conflict and bill-override preservation across metadata edits & clearing.
			overrideAmt := planning.USDFromCents(7777)
			waterRev3, err := h.SetBillOverride(ctx, planning.BillOverrideRequest{
				ID: "water", Month: "2026-06", Amount: &overrideAmt, Revision: waterRev2,
			})
			if err != nil {
				t.Fatalf("SetBillOverride: %v", err)
			}
			// Stale revision rejected with ErrRevisionConflict and zero mutation.
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID: "electric", Name: "Electric", Kind: planning.Expense, Frequency: planning.Monthly,
				StartDate: "2026-05-05", CardID: "everyday", Amount: planning.USDFromCents(14999),
			}, electricRev); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict for stale revision, got %v", err)
			}
			_ = electricRev2
			// Clear ObligationMeta by omitting it while preserving the 2026-06 bill override ($77.77).
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID: "water", Name: "City Water", Kind: planning.Expense, Frequency: planning.Monthly,
				StartDate: "2026-05-10", Amount: planning.USDFromCents(6543),
			}, waterRev3); err != nil {
				t.Fatalf("SaveEntry clear ObligationMeta: %v", err)
			}
			recordsCleared, err := h.BudgetRecords(ctx)
			if err != nil {
				t.Fatalf("BudgetRecords cleared: %v", err)
			}
			for _, rec := range recordsCleared.Entries {
				if rec.Entry.ID == "water" {
					if rec.Entry.ObligationMeta != nil {
						t.Fatalf("expected nil ObligationMeta after clearing, got %+v", rec.Entry.ObligationMeta)
					}
					raw, _ := json.Marshal(rec.Entry)
					if strings.Contains(string(raw), "obligationMeta") {
						t.Fatalf("expected obligationMeta omitted from JSON after clear, got %s", string(raw))
					}
				}
			}
			bmOverride, err := h.MonthlyBudget(ctx, "2026-06")
			if err != nil {
				t.Fatalf("MonthlyBudget after clear: %v", err)
			}
			// June expenses should reflect the $77.77 water override instead of $65.43 (+$12.34).
			wantJunExpenses := bmJunBefore.Expenses.Cents() + (7777 - 6543)
			if bmOverride.Expenses.Cents() != wantJunExpenses {
				t.Fatalf("expected bill override preserved across metadata clear: expenses=%d, want %d", bmOverride.Expenses.Cents(), wantJunExpenses)
			}
		})
	}
}

func TestObligationMetaValidationPointersAndZeroMutation(t *testing.T) {
	ctx := t.Context()

	for _, st := range openObligationCardStores() {
		t.Run(st.name, func(t *testing.T) {
			h, _, _ := st.open(t)

			// Seed one active property, one archived property, and one saved card.
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID: "active-home", Name: "Active Home", Kind: "primary_residence",
					Owner: "Alice", PurchaseDate: "2021-01-01", PurchasePrice: planning.USDFromCents(40000000),
					PrimaryResidenceStartDate: "2021-01-01", PrimaryResidenceEndDate: "2026-06-01",
				},
			}); err != nil {
				t.Fatalf("SaveRealEstateProperty active: %v", err)
			}
			archRec, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID: "old-home", Name: "Old Home", Kind: "primary_residence",
					Owner: "Alice", PurchaseDate: "2018-01-01", PurchasePrice: planning.USDFromCents(30000000),
					PrimaryResidenceStartDate: "2018-01-01", PrimaryResidenceEndDate: "2021-01-01",
				},
			})
			if err != nil {
				t.Fatalf("SaveRealEstateProperty old: %v", err)
			}
			if _, err := h.ArchiveRealEstateProperty(ctx, "old-home", archRec.Revision); err != nil {
				t.Fatalf("ArchiveRealEstateProperty: %v", err)
			}
			if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
				ID: "everyday", Name: "Everyday", ClosingDay: 26, PaymentDay: 20,
			}); err != nil {
				t.Fatalf("SaveCard: %v", err)
			}

			baseExpense := func(m *planning.RecurringObligationMeta) planning.Entry {
				return planning.Entry{
					ID: "test-bill", Name: "Test Bill", Kind: planning.Expense, Frequency: planning.Monthly,
					StartDate: "2026-05-01", Amount: planning.USDFromCents(10000), ObligationMeta: m,
				}
			}

			bip39Seed := "abandon ability able about above absent absorb abstract absurd abuse access accident"
			pemKey := "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7\n-----END PRIVATE KEY-----"
			hex256 := "0x0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
			xprv := "xprv9s21ZrQH143K3QTDL4LXw2F7HEK3wJUD2nW2nRk4stbPy6cq3jPPqjiChkVvvNKmPGJxWUtg6LnF5kejMRNNU3TGtRBeJgk33yuGBxrMPHi"

			for _, tc := range []struct {
				name       string
				entry      planning.Entry
				pointer    string
				noEchoText string
			}{
				{
					name: "income rejected",
					entry: planning.Entry{
						ID: "paycheck", Name: "Paycheck", Kind: planning.Income, Frequency: planning.Monthly,
						StartDate: "2026-05-01", Amount: planning.USDFromCents(500000),
						ObligationMeta: &planning.RecurringObligationMeta{Provider: "Acme"},
					},
					pointer: "/obligationMeta",
				},
				{
					name: "once expense rejected",
					entry: planning.Entry{
						ID: "one-time", Name: "One Time", Kind: planning.Expense, Frequency: planning.Once,
						StartDate: "2026-05-01", Amount: planning.USDFromCents(10000),
						ObligationMeta: &planning.RecurringObligationMeta{Provider: "Acme"},
					},
					pointer: "/obligationMeta",
				},
				{
					name:    "empty object rejected",
					entry:   baseExpense(&planning.RecurringObligationMeta{}),
					pointer: "/obligationMeta",
				},
				{
					name:    "missing linkedPropertyId rejected",
					entry:   baseExpense(&planning.RecurringObligationMeta{LinkedPropertyID: "nonexistent-home"}),
					pointer: "/obligationMeta/linkedPropertyId",
				},
				{
					name:    "archived linkedPropertyId rejected",
					entry:   baseExpense(&planning.RecurringObligationMeta{LinkedPropertyID: "old-home"}),
					pointer: "/obligationMeta/linkedPropertyId",
				},
				{
					name:    "invalid linkedPropertyId regex rejected",
					entry:   baseExpense(&planning.RecurringObligationMeta{LinkedPropertyID: "Bad_ID"}),
					pointer: "/obligationMeta/linkedPropertyId",
				},
				{
					name:    "non-4-digit accountNumberLast4 rejected",
					entry:   baseExpense(&planning.RecurringObligationMeta{AccountNumberLast4: "12345"}),
					pointer: "/obligationMeta/accountNumberLast4",
				},
				{
					name:    "http portalUrl rejected",
					entry:   baseExpense(&planning.RecurringObligationMeta{PortalURL: "http://example.com"}),
					pointer: "/obligationMeta/portalUrl",
				},
				{
					name:    "javascript portalUrl rejected",
					entry:   baseExpense(&planning.RecurringObligationMeta{PortalURL: "javascript:alert(1)"}),
					pointer: "/obligationMeta/portalUrl",
				},
				{
					name:    "data portalUrl rejected",
					entry:   baseExpense(&planning.RecurringObligationMeta{PortalURL: "data:text/plain,hello"}),
					pointer: "/obligationMeta/portalUrl",
				},
				{
					name:    "file portalUrl rejected",
					entry:   baseExpense(&planning.RecurringObligationMeta{PortalURL: "file:///etc/hosts"}),
					pointer: "/obligationMeta/portalUrl",
				},
				{
					name:    "credentialed portalUrl rejected",
					entry:   baseExpense(&planning.RecurringObligationMeta{PortalURL: "https://u:p@h.example.com"}),
					pointer: "/obligationMeta/portalUrl",
				},
				{
					name:    "missing card paymentMethodRef rejected",
					entry:   baseExpense(&planning.RecurringObligationMeta{PaymentMethodRef: "card:unknown-card"}),
					pointer: "/obligationMeta/paymentMethodRef",
				},
				{
					name: "CardID vs account paymentMethodRef contradiction",
					entry: planning.Entry{
						ID: "contradict-acct", Name: "Bill", Kind: planning.Expense, Frequency: planning.Monthly,
						StartDate: "2026-05-01", CardID: "everyday", Amount: planning.USDFromCents(10000),
						ObligationMeta: &planning.RecurringObligationMeta{PaymentMethodRef: "account:checking"},
					},
					pointer: "/obligationMeta/paymentMethodRef",
				},
				{
					name: "CardID vs different card paymentMethodRef contradiction",
					entry: planning.Entry{
						ID: "contradict-card", Name: "Bill", Kind: planning.Expense, Frequency: planning.Monthly,
						StartDate: "2026-05-01", CardID: "everyday", Amount: planning.USDFromCents(10000),
						ObligationMeta: &planning.RecurringObligationMeta{PaymentMethodRef: "card:other"},
					},
					pointer: "/obligationMeta/paymentMethodRef",
				},
				{
					name:       "BIP-39 seed phrase in notes rejected without echo",
					entry:      baseExpense(&planning.RecurringObligationMeta{Notes: "Backup: " + bip39Seed}),
					pointer:    "/obligationMeta/notes",
					noEchoText: "abandon",
				},
				{
					name:       "PEM private key in notes rejected without echo",
					entry:      baseExpense(&planning.RecurringObligationMeta{Notes: pemKey}),
					pointer:    "/obligationMeta/notes",
					noEchoText: "MIIEvQIB",
				},
				{
					name:       "hex 256-bit key in notes rejected without echo",
					entry:      baseExpense(&planning.RecurringObligationMeta{Notes: "key " + hex256}),
					pointer:    "/obligationMeta/notes",
					noEchoText: "0123456789abcdef",
				},
				{
					name:       "HD xprv key in notes rejected without echo",
					entry:      baseExpense(&planning.RecurringObligationMeta{Notes: xprv}),
					pointer:    "/obligationMeta/notes",
					noEchoText: "xprv9s21",
				},
				{
					name:       "explicit seed phrase label in notes rejected",
					entry:      baseExpense(&planning.RecurringObligationMeta{Notes: "seed phrase: stored in safe"}),
					pointer:    "/obligationMeta/notes",
					noEchoText: "stored in safe",
				},
			} {
				t.Run(tc.name, func(t *testing.T) {
					_, err := h.SaveEntry(ctx, tc.entry, "")
					assertPlanningInvalidPointer(t, err, tc.pointer)
					if tc.noEchoText != "" && strings.Contains(err.Error(), tc.noEchoText) {
						t.Fatalf("error message echoed sensitive material %q: %v", tc.noEchoText, err)
					}
					records, recErr := h.BudgetRecords(ctx)
					if recErr != nil {
						t.Fatalf("BudgetRecords after failed write: %v", recErr)
					}
					if len(records.Entries) != 0 {
						t.Fatalf("expected zero DB mutation after rejected write, got %d entries", len(records.Entries))
					}
				})
			}

			// Valid entry referencing active property + saved card succeeds cleanly.
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID: "electric-ok", Name: "Electric", Kind: planning.Expense, Frequency: planning.Monthly,
				StartDate: "2026-05-01", CardID: "everyday", Amount: planning.USDFromCents(12000),
				ObligationMeta: &planning.RecurringObligationMeta{
					LinkedPropertyID:   "active-home",
					Provider:           "Austin Energy",
					AccountNumberLast4: "9012",
					Autopay:            boolRef(true),
					PaymentMethodRef:   "card:everyday",
					PortalURL:          "https://portal.example.com/pay",
					Notes:              "Safe operational note",
				},
			}, ""); err != nil {
				t.Fatalf("valid SaveEntry failed: %v", err)
			}
		})
	}
}

func TestCardMetadataAndListCards(t *testing.T) {
	ctx := t.Context()

	// Strict JSON decoding checks on SaveCardRequest.
	for _, badJSON := range []string{
		`{"id":"everyday","name":"Everyday","closingDay":26,"paymentDay":20,"autopayAccountId":null}`,
		`{"id":"everyday","name":"Everyday","closingDay":26,"paymentDay":20,"primaryHolderEntityRef":null}`,
		`{"id":"everyday","name":"Everyday","closingDay":26,"paymentDay":20,"authorizedUserEntityRefs":null}`,
		`{"id":"everyday","name":"Everyday","closingDay":26,"paymentDay":20,"unknown":1}`,
	} {
		var tmp planning.SaveCardRequest
		if err := json.Unmarshal([]byte(badJSON), &tmp); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for %s, got %v", badJSON, err)
		}
	}

	for _, st := range openObligationCardStores() {
		t.Run(st.name, func(t *testing.T) {
			h, memStore, dbPath := st.open(t)

			// Empty ListCards returns non-nil empty slice ([] in JSON).
			emptyCards, err := h.ListCards(ctx)
			if err != nil {
				t.Fatalf("ListCards empty: %v", err)
			}
			if emptyCards == nil || len(emptyCards) != 0 {
				t.Fatalf("expected non-nil empty slice from ListCards, got %#v", emptyCards)
			}
			emptyJSON, err := json.Marshal(emptyCards)
			if err != nil {
				t.Fatal(err)
			}
			if string(emptyJSON) != "[]" {
				t.Fatalf("expected JSON [] for empty ListCards, got %s", string(emptyJSON))
			}

			// Seed active person entities (including space-containing ID requiring C1 percent-encoding),
			// archived person entity, and non-person entities (trust, llc, estate).
			saveTestPersonEntity(t, ctx, h, "alice", "Alice")
			saveTestPersonEntity(t, ctx, h, "alice smith", "Alice Smith")
			saveTestPersonEntity(t, ctx, h, "bob", "Bob")
			saveTestPersonEntity(t, ctx, h, "zoe", "Zoe")
			archPerson := saveTestPersonEntity(t, ctx, h, "archived-person", "Archived Person")
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID: "archived-person", EffectiveAt: "2026-02-01", ExpectedRevision: archPerson.Revision,
			}); err != nil {
				t.Fatalf("ArchiveHouseholdEntity: %v", err)
			}
			for _, nonPerson := range []struct {
				id   string
				kind planning.HouseholdEntityKind
			}{
				{"family-trust", planning.HouseholdEntityTrust},
				{"holding-llc", planning.HouseholdEntityLLC},
				{"smith-estate", planning.HouseholdEntityEstate},
			} {
				if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
					Payload:     planning.HouseholdEntity{ID: nonPerson.id, Kind: nonPerson.kind, DisplayName: nonPerson.id},
					EffectiveAt: "2026-01-01",
				}); err != nil {
					t.Fatalf("SaveHouseholdEntity(%s): %v", nonPerson.id, err)
				}
			}

			// Seed 21 person entities to test exact 20-entry cap and 21-entry rejection.
			twentyRefs := make([]string, 20)
			for i := 0; i < 20; i++ {
				id := fmt.Sprintf("user-%02d", 20-i) // intentionally reverse order
				saveTestPersonEntity(t, ctx, h, id, "User "+id)
				twentyRefs[i] = "entity:" + id
			}
			saveTestPersonEntity(t, ctx, h, "user-21", "User 21")
			twentyOneRefs := append(append([]string(nil), twentyRefs...), "entity:user-21")

			// Negative SaveCard validation cases with exact JSON Pointers and zero mutation.
			for _, tc := range []struct {
				name    string
				req     planning.SaveCardRequest
				pointer string
			}{
				{
					name:    "invalid autopayAccountId",
					req:     planning.SaveCardRequest{ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15, AutopayAccountID: "BAD_ACCT"},
					pointer: "/autopayAccountId",
				},
				{
					name:    "primaryHolderEntityRef wrong AssetRef kind",
					req:     planning.SaveCardRequest{ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15, PrimaryHolderEntityRef: "property:main-home"},
					pointer: "/primaryHolderEntityRef",
				},
				{
					name:    "primaryHolderEntityRef noncanonical percent encoding",
					req:     planning.SaveCardRequest{ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15, PrimaryHolderEntityRef: "entity:alice%20smith%2a"},
					pointer: "/primaryHolderEntityRef",
				},
				{
					name:    "primaryHolderEntityRef missing entity",
					req:     planning.SaveCardRequest{ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15, PrimaryHolderEntityRef: "entity:ghost"},
					pointer: "/primaryHolderEntityRef",
				},
				{
					name:    "primaryHolderEntityRef archived person",
					req:     planning.SaveCardRequest{ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15, PrimaryHolderEntityRef: "entity:archived-person"},
					pointer: "/primaryHolderEntityRef",
				},
				{
					name:    "primaryHolderEntityRef trust entity rejected",
					req:     planning.SaveCardRequest{ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15, PrimaryHolderEntityRef: "entity:family-trust"},
					pointer: "/primaryHolderEntityRef",
				},
				{
					name:    "primaryHolderEntityRef llc entity rejected",
					req:     planning.SaveCardRequest{ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15, PrimaryHolderEntityRef: "entity:holding-llc"},
					pointer: "/primaryHolderEntityRef",
				},
				{
					name:    "primaryHolderEntityRef estate entity rejected",
					req:     planning.SaveCardRequest{ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15, PrimaryHolderEntityRef: "entity:smith-estate"},
					pointer: "/primaryHolderEntityRef",
				},
				{
					name:    "authorizedUserEntityRefs exceeds 20",
					req:     planning.SaveCardRequest{ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15, AuthorizedUserEntityRefs: twentyOneRefs},
					pointer: "/authorizedUserEntityRefs",
				},
				{
					name:    "authorizedUserEntityRefs wrong prefix at index 1",
					req:     planning.SaveCardRequest{ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15, AuthorizedUserEntityRefs: []string{"entity:zoe", "other:boat"}},
					pointer: "/authorizedUserEntityRefs/1",
				},
				{
					name:    "authorizedUserEntityRefs duplicate at index 2",
					req:     planning.SaveCardRequest{ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15, AuthorizedUserEntityRefs: []string{"entity:zoe", "entity:bob", "entity:zoe"}},
					pointer: "/authorizedUserEntityRefs/2",
				},
				{
					name: "authorizedUserEntityRefs contains primaryHolderEntityRef at index 1",
					req: planning.SaveCardRequest{
						ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15,
						PrimaryHolderEntityRef:   "entity:alice",
						AuthorizedUserEntityRefs: []string{"entity:zoe", "entity:alice"},
					},
					pointer: "/authorizedUserEntityRefs/1",
				},
				{
					name:    "authorizedUserEntityRefs missing entity at index 1 (unsorted preserves input index)",
					req:     planning.SaveCardRequest{ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15, AuthorizedUserEntityRefs: []string{"entity:zoe", "entity:missing"}},
					pointer: "/authorizedUserEntityRefs/1",
				},
				{
					name:    "authorizedUserEntityRefs archived person at index 1",
					req:     planning.SaveCardRequest{ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15, AuthorizedUserEntityRefs: []string{"entity:zoe", "entity:archived-person"}},
					pointer: "/authorizedUserEntityRefs/1",
				},
				{
					name:    "authorizedUserEntityRefs trust entity at index 1",
					req:     planning.SaveCardRequest{ID: "bad", Name: "Bad", ClosingDay: 20, PaymentDay: 15, AuthorizedUserEntityRefs: []string{"entity:zoe", "entity:family-trust"}},
					pointer: "/authorizedUserEntityRefs/1",
				},
			} {
				t.Run(tc.name, func(t *testing.T) {
					_, err := h.SaveCard(ctx, tc.req)
					assertPlanningInvalidPointer(t, err, tc.pointer)
					cards, listErr := h.ListCards(ctx)
					if listErr != nil {
						t.Fatalf("ListCards after failed write: %v", listErr)
					}
					if len(cards) != 0 {
						t.Fatalf("expected zero DB mutation after rejected SaveCard, got %d cards", len(cards))
					}
				})
			}

			// Save cards in unsorted ID order with unsorted authorized users and C1 percent-encoded ref.
			zCard, err := h.SaveCard(ctx, planning.SaveCardRequest{
				ID:                       "zeta-card",
				Name:                     "Zeta Rewards",
				ClosingDay:               25,
				PaymentDay:               18,
				AutopayAccountID:         "checking.main_01",
				PrimaryHolderEntityRef:   "entity:alice%20smith",
				AuthorizedUserEntityRefs: []string{"entity:zoe", "entity:bob"},
			})
			if err != nil {
				t.Fatalf("SaveCard zeta: %v", err)
			}
			wantAuth := []string{"entity:bob", "entity:zoe"}
			if !reflect.DeepEqual(zCard.AuthorizedUserEntityRefs, wantAuth) {
				t.Fatalf("expected sorted authorizedUserEntityRefs %v, got %v", wantAuth, zCard.AuthorizedUserEntityRefs)
			}

			aCard, err := h.SaveCard(ctx, planning.SaveCardRequest{
				ID:                       "alpha-card",
				Name:                     "Alpha Twenty",
				ClosingDay:               10,
				PaymentDay:               5,
				PrimaryHolderEntityRef:   "entity:alice",
				AuthorizedUserEntityRefs: twentyRefs,
			})
			if err != nil {
				t.Fatalf("SaveCard alpha (20 authorized users): %v", err)
			}
			if len(aCard.AuthorizedUserEntityRefs) != 20 || aCard.AuthorizedUserEntityRefs[0] != "entity:user-01" || aCard.AuthorizedUserEntityRefs[19] != "entity:user-20" {
				t.Fatalf("expected 20 sorted authorized users, got first=%q last=%q len=%d", aCard.AuthorizedUserEntityRefs[0], aCard.AuthorizedUserEntityRefs[19], len(aCard.AuthorizedUserEntityRefs))
			}

			mCard, err := h.SaveCard(ctx, planning.SaveCardRequest{
				ID: "mid-card", Name: "Mid Plain", ClosingDay: 15, PaymentDay: 12,
			})
			if err != nil {
				t.Fatalf("SaveCard mid: %v", err)
			}

			// ListCards returns saved cards in ascending ID order with all metadata intact.
			listed, err := h.ListCards(ctx)
			if err != nil {
				t.Fatalf("ListCards: %v", err)
			}
			if len(listed) != 3 || listed[0].ID != "alpha-card" || listed[1].ID != "mid-card" || listed[2].ID != "zeta-card" {
				t.Fatalf("expected ascending ID order [alpha-card, mid-card, zeta-card], got %+v", listed)
			}
			if !reflect.DeepEqual(listed[2], zCard) {
				t.Fatalf("zeta card round-trip mismatch:\ngot =%+v\nwant=%+v", listed[2], zCard)
			}
			midJSON, _ := json.Marshal(listed[1])
			for _, omitted := range []string{"autopayAccountId", "primaryHolderEntityRef", "authorizedUserEntityRefs"} {
				if strings.Contains(string(midJSON), omitted) {
					t.Fatalf("expected %s omitted on plain card JSON, got %s", omitted, string(midJSON))
				}
			}

			// Verify ListCards works on a read-only household.
			var roH *planning.Household
			if memStore != nil {
				roH, err = planning.WithReadOnlyStore(memStore)
			} else {
				roH, err = planning.OpenReadOnly(ctx, dbPath)
				if err == nil {
					t.Cleanup(func() { _ = roH.Close() })
				}
			}
			if err != nil {
				t.Fatalf("open read-only household: %v", err)
			}
			roCards, err := roH.ListCards(ctx)
			if err != nil {
				t.Fatalf("read-only ListCards: %v", err)
			}
			if !reflect.DeepEqual(roCards, listed) {
				t.Fatalf("read-only ListCards mismatch:\ngot =%+v\nwant=%+v", roCards, listed)
			}
			if _, err := roH.SaveCard(ctx, planning.SaveCardRequest{
				ID: "ro-fail", Name: "Fail", ClosingDay: 10, PaymentDay: 5,
			}); !errors.Is(err, planning.ErrWriteNotPermitted) {
				t.Fatalf("expected ErrWriteNotPermitted on read-only SaveCard, got %v", err)
			}

			// Stale revision edit fails with ErrRevisionConflict; valid edit clears metadata cleanly.
			if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
				ID: "zeta-card", Name: "Zeta Rewards", ClosingDay: 25, PaymentDay: 18,
				Revision: mCard.Revision, // wrong revision
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale SaveCard revision, got %v", err)
			}
			cleared, err := h.SaveCard(ctx, planning.SaveCardRequest{
				ID: "zeta-card", Name: "Zeta Rewards", ClosingDay: 25, PaymentDay: 18,
				Revision: zCard.Revision,
			})
			if err != nil {
				t.Fatalf("SaveCard clear metadata: %v", err)
			}
			if cleared.Revision == zCard.Revision || cleared.AutopayAccountID != "" ||
				cleared.PrimaryHolderEntityRef != "" || cleared.AuthorizedUserEntityRefs != nil {
				t.Fatalf("expected cleared metadata and bumped revision, got %+v", cleared)
			}
		})
	}
}
