package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func openRMDScheduleTestHousehold(t *testing.T, backend string) *planning.Household {
	t.Helper()
	var (
		h   *planning.Household
		err error
	)
	switch backend {
	case "memory":
		h, err = planning.WithStore(memory.New())
	case "sqlite":
		requireSQLite(t)
		h, err = planning.Open(t.Context(), filepath.Join(t.TempDir(), "rmd.sqlite"))
	default:
		t.Fatalf("unknown backend %q", backend)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func rmdUSD(t *testing.T, s string) *planning.USD {
	t.Helper()
	v, err := planning.ParseUSD(s)
	if err != nil {
		t.Fatal(s, err)
	}
	return &v
}

func rmdStrPtr(s string) *string     { return &s }
func rmdBoolPtr(b bool) *bool        { return &b }
func rmdFloatPtr(f float64) *float64 { return &f }
func rmdIntPtr(n int64) *planning.Integer {
	v := planning.Integer(n)
	return &v
}

// patchStoredScenarioAssumption updates one stored scenario assumption field
// in the backing store to simulate legacy or future-edition stored records.
func patchStoredScenarioAssumption(t *testing.T, store household.Store, scenID, field string, value any) {
	t.Helper()
	rawVal, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(struct {
		Value string `json:"value"`
	}{Value: string(rawVal)})
	if err != nil {
		t.Fatal(err)
	}
	err = store.Update(t.Context(), func(tx household.Writer) error {
		return tx.Put(household.Key{Collection: "v1/assumption", Parts: []string{scenID, field}}, payload)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func baseRMDTestPlan(t *testing.T) planning.Plan {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "examples", "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p planning.Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	p.HouseholdRMD = nil
	p.HouseholdBenefits = nil
	return p
}

func TestCompareRMDScheduleHouseholdW1AndW2(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openRMDScheduleTestHousehold(t, backend)

			// Save initial 2025-12-31 IRA statement, then newer 2026-06-30 statement,
			// then a backdated 2025-12-31 correction ($265,010.07) that must win.
			rev1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "ira-main",
					Name:        "Main Traditional IRA",
					Owners:      []string{"Juniper"},
					Institution: "Example Custodian",
					Kind:        "traditional-ira",
					AsOf:        "2025-12-31",
					Balance:     planning.KnownBalance(*rmdUSD(t, "260000.00")),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			rev2, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Revision: rev1.Revision,
				Account: planning.InvestmentAccount{
					ID:          "ira-main",
					Name:        "Main Traditional IRA",
					Owners:      []string{"Juniper"},
					Institution: "Example Custodian",
					Kind:        "traditional-ira",
					AsOf:        "2026-06-30",
					Balance:     planning.KnownBalance(*rmdUSD(t, "290000.00")),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Revision: rev2.Revision,
				Account: planning.InvestmentAccount{
					ID:          "ira-main",
					Name:        "Main Traditional IRA",
					Owners:      []string{"Juniper"},
					Institution: "Example Custodian",
					Kind:        "traditional-ira",
					AsOf:        "2025-12-31",
					Balance:     planning.KnownBalance(*rmdUSD(t, "265010.07")),
				},
			}); err != nil {
				t.Fatal(err)
			}

			// Save 401(k) with $100,010.07 total and $15,000.00 designated Roth -> $85,010.07 pretax.
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:                    "old-401k",
					Name:                  "Former Employer 401(k)",
					Owners:                []string{"Juniper"},
					Institution:           "Example Plan",
					Employer:              "Pine Partners",
					Kind:                  "401k",
					AsOf:                  "2025-12-31",
					Balance:               planning.KnownBalance(*rmdUSD(t, "100010.07")),
					DesignatedRothBalance: rmdUSD(t, "15000.00"),
				},
			}); err != nil {
				t.Fatal(err)
			}

			// Also verify 403b and 457b resolve as workplace_pretax.
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "uni-403b",
					Name:        "University 403(b)",
					Owners:      []string{"Juniper"},
					Institution: "Example Plan",
					Kind:        "403b",
					AsOf:        "2025-12-31",
					Balance:     planning.KnownBalance(*rmdUSD(t, "26500.00")),
				},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "city-457b",
					Name:        "Municipal 457(b)",
					Owners:      []string{"Juniper"},
					Institution: "Example Plan",
					Kind:        "457b",
					AsOf:        "2025-12-31",
					Balance:     planning.KnownBalance(*rmdUSD(t, "26500.00")),
				},
			}); err != nil {
				t.Fatal(err)
			}

			got, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				AccountIDs:        []string{"ira-main", "old-401k"},
				OwnerBirthDate:    "1953-01-02",
				FirstCalendarYear: 2026,
				Years:             2,
				QCDElections: []planning.RMDScheduleQCDElection{{
					AccountID:     "ira-main",
					Date:          "2026-01-01",
					Amount:        rmdUSD(t, "4010.07"),
					Qualification: planning.QCDQualificationDirectNoOffset,
				}},
			})
			if err != nil {
				t.Fatal(err)
			}

			want, err := planning.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				OwnerBirthDate:    "1953-01-02",
				FirstCalendarYear: 2026,
				Years:             2,
				Accounts: []planning.RMDScheduleAccount{
					{
						ID:                   "ira-main",
						Type:                 planning.RMDAccountTraditionalIRA,
						PriorDecemberBalance: rmdUSD(t, "265010.07"),
					},
					{
						ID:                   "old-401k",
						Type:                 planning.RMDAccountWorkplacePretax,
						PriorDecemberBalance: rmdUSD(t, "85010.07"),
					},
				},
				QCDElections: []planning.RMDScheduleQCDElection{{
					AccountID:     "ira-main",
					Date:          "2026-01-01",
					Amount:        rmdUSD(t, "4010.07"),
					Qualification: planning.QCDQualificationDirectNoOffset,
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("saved-account parity mismatch:\ngot=%+v\nwant=%+v", got, want)
			}

			// Independently derived W1 worked amounts.
			if got.Status != "complete" || len(got.Rows) != 4 {
				t.Fatalf("unexpected W1 shape: %+v", got)
			}
			r2026IRA := got.Rows[0]
			if r2026IRA.AccountID != "ira-main" ||
				r2026IRA.WithQCD.GrossRMD != *rmdUSD(t, "10000.38") ||
				r2026IRA.WithQCD.AppliedQCD != *rmdUSD(t, "4010.07") ||
				r2026IRA.WithQCD.TaxableRMD != *rmdUSD(t, "5990.31") ||
				r2026IRA.WithQCD.EndingBalance != *rmdUSD(t, "255009.69") {
				t.Fatalf("unexpected W1 2026 ira-main row: %+v", r2026IRA)
			}
			r2026Plan := got.Rows[1]
			if r2026Plan.AccountID != "old-401k" ||
				r2026Plan.WithQCD.PriorDecemberBalance != *rmdUSD(t, "85010.07") ||
				r2026Plan.WithQCD.GrossRMD != *rmdUSD(t, "3207.93") ||
				r2026Plan.WithQCD.TaxableRMD != *rmdUSD(t, "3207.93") ||
				r2026Plan.WithQCD.EndingBalance != *rmdUSD(t, "81802.14") {
				t.Fatalf("unexpected W1 2026 old-401k row: %+v", r2026Plan)
			}
			r2027IRA := got.Rows[2]
			if r2027IRA.AccountID != "ira-main" ||
				r2027IRA.WithQCD.GrossRMD != *rmdUSD(t, "10000.38") ||
				r2027IRA.WithQCD.EndingBalance != *rmdUSD(t, "245009.31") {
				t.Fatalf("unexpected W1 2027 ira-main row: %+v", r2027IRA)
			}

			// Hybrid accountIds + inline accounts: saved accounts precede inline accounts, exact parity.
			hybrid, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				AccountIDs:        []string{"ira-main", "uni-403b", "city-457b"},
				OwnerBirthDate:    "1953-01-02",
				FirstCalendarYear: 2026,
				Years:             1,
				Accounts: []planning.RMDScheduleAccount{{
					ID:                   "inline-ira",
					Type:                 planning.RMDAccountTraditionalIRA,
					PriorDecemberBalance: rmdUSD(t, "53000.00"),
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			hybridWant, err := planning.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				OwnerBirthDate:    "1953-01-02",
				FirstCalendarYear: 2026,
				Years:             1,
				Accounts: []planning.RMDScheduleAccount{
					{ID: "ira-main", Type: planning.RMDAccountTraditionalIRA, PriorDecemberBalance: rmdUSD(t, "265010.07")},
					{ID: "uni-403b", Type: planning.RMDAccountWorkplacePretax, PriorDecemberBalance: rmdUSD(t, "26500.00")},
					{ID: "city-457b", Type: planning.RMDAccountWorkplacePretax, PriorDecemberBalance: rmdUSD(t, "26500.00")},
					{ID: "inline-ira", Type: planning.RMDAccountTraditionalIRA, PriorDecemberBalance: rmdUSD(t, "53000.00")},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(hybrid, hybridWant) {
				t.Fatalf("hybrid parity mismatch:\ngot=%+v\nwant=%+v", hybrid, hybridWant)
			}

			// W2: 100% Designated Roth 401(k) -> known $0.00 pretax balance and $0.00 RMD.
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:                    "roth-only-401k",
					Name:                  "Roth-Only 401(k)",
					Owners:                []string{"Juniper"},
					Institution:           "Example Plan",
					Kind:                  "401k",
					AsOf:                  "2025-12-31",
					Balance:               planning.KnownBalance(*rmdUSD(t, "100000.00")),
					DesignatedRothBalance: rmdUSD(t, "100000.00"),
				},
			}); err != nil {
				t.Fatal(err)
			}
			w2, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				AccountIDs:        []string{"roth-only-401k"},
				OwnerBirthDate:    "1953-01-02",
				FirstCalendarYear: 2026,
				Years:             1,
			})
			if err != nil {
				t.Fatal(err)
			}
			zero := *rmdUSD(t, "0.00")
			if w2.Status != "complete" || len(w2.Rows) != 1 ||
				w2.Rows[0].Baseline.PriorDecemberBalance != zero ||
				w2.Rows[0].Baseline.GrossRMD != zero ||
				w2.Rows[0].Baseline.TaxableRMD != zero ||
				w2.Rows[0].Baseline.EndingBalance != zero ||
				w2.Rows[0].WithQCD.PriorDecemberBalance != zero ||
				w2.Rows[0].WithQCD.GrossRMD != zero ||
				w2.Rows[0].WithQCD.TaxableRMD != zero ||
				w2.Rows[0].WithQCD.EndingBalance != zero {
				t.Fatalf("unexpected W2 result: %+v", w2)
			}

			// Verify read-only: calling CompareRMDSchedule leaves h.StateSummary unchanged.
			stateBefore, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				AccountIDs:        []string{"ira-main"},
				OwnerBirthDate:    "1953-01-02",
				FirstCalendarYear: 2026,
				Years:             1,
			}); err != nil {
				t.Fatal(err)
			}
			stateAfter, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(stateBefore, stateAfter) {
				t.Fatalf("read-only CompareRMDSchedule mutated state: before=%+v after=%+v", stateBefore, stateAfter)
			}

			// Inline-only delegation through Household works identically to standalone.
			inlineOnly, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				OwnerBirthDate:    "1953-01-02",
				FirstCalendarYear: 2026,
				Years:             2,
				Accounts: []planning.RMDScheduleAccount{
					{ID: "ira-main", Type: planning.RMDAccountTraditionalIRA, PriorDecemberBalance: rmdUSD(t, "265010.07")},
					{ID: "old-401k", Type: planning.RMDAccountWorkplacePretax, PriorDecemberBalance: rmdUSD(t, "85010.07")},
				},
				QCDElections: []planning.RMDScheduleQCDElection{{
					AccountID:     "ira-main",
					Date:          "2026-01-01",
					Amount:        rmdUSD(t, "4010.07"),
					Qualification: planning.QCDQualificationDirectNoOffset,
				}},
			})
			if err != nil || !reflect.DeepEqual(inlineOnly, want) {
				t.Fatalf("inline delegation mismatch: err=%v got=%+v", err, inlineOnly)
			}
		})
	}
}

func TestCompareRMDScheduleHouseholdW3AndW4(t *testing.T) {
	ctx := t.Context()
	h := openRMDScheduleTestHousehold(t, "sqlite")

	// W3: Saved scenario mirroring examples/qualified-charitable-distribution.json with 5% return,
	// known $0.00 nondeductible basis, saved 2026 $4,000.00 QCD, plus a historical 2025 QCD that must be ignored.
	w3Plan := baseRMDTestPlan(t)
	w3Plan.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusSingle,
		OtherOrdinaryIncome: *rmdUSD(t, "55000.00"),
		Accounts: []planning.HouseholdIRA{{
			ID:                        rmdStrPtr("traditional"),
			OwnerID:                   rmdStrPtr("Juniper"),
			BirthYear:                 1953,
			PriorDecemberBalance:      *rmdUSD(t, "265000.00"),
			AnnualReturn:              0.05,
			OpeningNondeductibleBasis: rmdUSD(t, "0.00"),
		}},
		SeniorDeductions: &planning.SeniorDeductions{
			TaxpayerBirthDates: []string{"1953-01-02"},
		},
		QualifiedCharitableDistributions: []planning.QualifiedCharitableDistribution{
			{
				ID:             "library-gift",
				SourceID:       "traditional",
				OwnerID:        "Juniper",
				OwnerBirthDate: "1953-01-02",
				Date:           "2026-01-01",
				Recipient:      "Town Library Foundation",
				Amount:         *rmdUSD(t, "4000.00"),
				Qualification:  planning.HouseholdRMDQualifiedCharitableDistributionsQualificationKindDirectEligibleCharityNoOffset,
			},
		},
	}
	if _, err := h.CreateScenario(ctx, "retire-w3", w3Plan); err != nil {
		t.Fatal(err)
	}

	// Historical saved QCD check: querying 2027 with 2026-12-31 inventory statement skips 2026-01-01 saved QCD.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "traditional",
			Name:        "Traditional IRA",
			Owners:      []string{"Juniper"},
			Institution: "Example Custodian",
			Kind:        "traditional-ira",
			AsOf:        "2026-12-31",
			Balance:     planning.KnownBalance(*rmdUSD(t, "255000.00")),
		},
	}); err != nil {
		t.Fatal(err)
	}
	w3Hist, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "retire-w3",
		AccountIDs:        []string{"traditional"},
		FirstCalendarYear: 2027,
		Years:             1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if w3Hist.Status != "complete" || len(w3Hist.Rows) != 1 ||
		w3Hist.Rows[0].WithQCD.PaidToCharity != *rmdUSD(t, "0.00") ||
		w3Hist.Rows[0].WithQCD.TaxableRMD != *rmdUSD(t, "10000.00") {
		t.Fatalf("expected historical 2026 QCD skipped in 2027 projection: %+v", w3Hist)
	}

	// Default (omitted qcdElections & omitted includeSavedQcds) loads saved 2026 QCD only.
	w3Default, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "retire-w3",
		FirstCalendarYear: 2026,
		Years:             1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if w3Default.Status != "complete" || len(w3Default.Rows) != 1 {
		t.Fatalf("unexpected W3 default: %+v", w3Default)
	}
	row := w3Default.Rows[0]
	if row.AccountID != "traditional" ||
		row.WithQCD.GrossRMD != *rmdUSD(t, "10000.00") ||
		row.WithQCD.PaidToCharity != *rmdUSD(t, "4000.00") ||
		row.WithQCD.AppliedQCD != *rmdUSD(t, "4000.00") ||
		row.WithQCD.TaxableRMD != *rmdUSD(t, "6000.00") ||
		row.WithQCD.EndingBalance != *rmdUSD(t, "267750.00") {
		t.Fatalf("unexpected W3 default row: %+v", row)
	}

	// includeSavedQcds: true with omitted qcdElections matches default.
	w3True, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "retire-w3",
		FirstCalendarYear: 2026,
		Years:             1,
		IncludeSavedQCDs:  rmdBoolPtr(true),
	})
	if err != nil || !reflect.DeepEqual(w3True, w3Default) {
		t.Fatalf("W3 includeSavedQcds=true mismatch: err=%v got=%+v", err, w3True)
	}

	// includeSavedQcds: false with omitted qcdElections -> baseline-only ($0.00 QCD).
	w3False, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "retire-w3",
		FirstCalendarYear: 2026,
		Years:             1,
		IncludeSavedQCDs:  rmdBoolPtr(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	if w3False.Rows[0].WithQCD.PaidToCharity != *rmdUSD(t, "0.00") ||
		w3False.Rows[0].WithQCD.TaxableRMD != *rmdUSD(t, "10000.00") ||
		w3False.Rows[0].WithQCD.EndingBalance != *rmdUSD(t, "267750.00") {
		t.Fatalf("unexpected W3 includeSavedQcds=false row: %+v", w3False.Rows[0])
	}

	// Inline $10,000.00 QCD with omitted includeSavedQcds -> inline overrides saved (no double count).
	w3Override, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "retire-w3",
		FirstCalendarYear: 2026,
		Years:             1,
		QCDElections: []planning.RMDScheduleQCDElection{{
			AccountID:     "traditional",
			Date:          "2026-02-01",
			Amount:        rmdUSD(t, "10000.00"),
			Qualification: planning.QCDQualificationDirectNoOffset,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if w3Override.Rows[0].WithQCD.PaidToCharity != *rmdUSD(t, "10000.00") ||
		w3Override.Rows[0].WithQCD.TaxableRMD != *rmdUSD(t, "0.00") {
		t.Fatalf("unexpected W3 inline override row: %+v", w3Override.Rows[0])
	}

	// Inline $10,000.00 QCD with includeSavedQcds: false -> identical to override.
	w3OverrideFalse, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "retire-w3",
		FirstCalendarYear: 2026,
		Years:             1,
		IncludeSavedQCDs:  rmdBoolPtr(false),
		QCDElections: []planning.RMDScheduleQCDElection{{
			AccountID:     "traditional",
			Date:          "2026-02-01",
			Amount:        rmdUSD(t, "10000.00"),
			Qualification: planning.QCDQualificationDirectNoOffset,
		}},
	})
	if err != nil || !reflect.DeepEqual(w3OverrideFalse, w3Override) {
		t.Fatalf("W3 override with false mismatch: err=%v got=%+v", err, w3OverrideFalse)
	}

	// includeSavedQcds: true + inline $2,000.00 QCD -> combined $6,000.00 to charity, $4,000.00 taxable.
	w3Combined, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "retire-w3",
		FirstCalendarYear: 2026,
		Years:             1,
		IncludeSavedQCDs:  rmdBoolPtr(true),
		QCDElections: []planning.RMDScheduleQCDElection{{
			AccountID:     "traditional",
			Date:          "2026-02-01",
			Amount:        rmdUSD(t, "2000.00"),
			Qualification: planning.QCDQualificationDirectNoOffset,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if w3Combined.Rows[0].WithQCD.PaidToCharity != *rmdUSD(t, "6000.00") ||
		w3Combined.Rows[0].WithQCD.AppliedQCD != *rmdUSD(t, "6000.00") ||
		w3Combined.Rows[0].WithQCD.TaxableRMD != *rmdUSD(t, "4000.00") {
		t.Fatalf("unexpected W3 combined row: %+v", w3Combined.Rows[0])
	}

	// Combined 2026 QCD cap rejection ($4,000.00 saved + $107,000.01 inline = $111,000.01) -> /qcdElections/0/amount.
	_, err = h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "retire-w3",
		FirstCalendarYear: 2026,
		Years:             1,
		IncludeSavedQCDs:  rmdBoolPtr(true),
		QCDElections: []planning.RMDScheduleQCDElection{{
			AccountID:     "traditional",
			Date:          "2026-02-01",
			Amount:        rmdUSD(t, "107000.01"),
			Qualification: planning.QCDQualificationDirectNoOffset,
		}},
	})
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("want ErrInvalidInput for combined cap breach, got %v", err)
	}
	if ptr, ok := planning.InputPointer(err); !ok || ptr != "/qcdElections/0/amount" {
		t.Fatalf("want pointer /qcdElections/0/amount, got %q (%v)", ptr, err)
	}

	// W4: scenarioId + accountIds override & enrichment (Table II + householdBenefits DOB).
	empFormer := planning.HouseholdBenefitsAccountsEmploymentKindFormer
	w4Plan := baseRMDTestPlan(t)
	w4Plan.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusMarriedJoint,
		OtherOrdinaryIncome: *rmdUSD(t, "40000.00"),
		Accounts: []planning.HouseholdIRA{{
			ID:                   rmdStrPtr("owner-ira"),
			OwnerID:              rmdStrPtr("Juniper"),
			BirthYear:            1951,
			PriorDecemberBalance: *rmdUSD(t, "200000.00"),
			AnnualReturn:         0.05,
			Beneficiary: &planning.RMDBeneficiary{
				Designation:     planning.RMDBeneficiaryDesignationSoleSpouse,
				SpouseID:        rmdStrPtr("Rowan"),
				SpouseBirthDate: rmdStrPtr("1966-05-12"),
				ThroughYear:     rmdIntPtr(2026),
			},
		}},
	}
	w4Plan.HouseholdBenefits = &planning.HouseholdBenefits{
		FirstCalendarYear: 2026,
		Accounts: []planning.BenefitAccount{{
			ID:             "pine-401k",
			Kind:           planning.HouseholdBenefitsAccountsKindKind401K,
			OwnerID:        "Juniper",
			Employer:       rmdStrPtr("Pine Partners"),
			BirthDate:      "1951-06-15",
			OpeningBalance: *rmdUSD(t, "50000.00"),
			AnnualReturn:   0.04,
			Employment:     &empFormer,
		}},
	}
	if _, err := h.CreateScenario(ctx, "retire-w4", w4Plan); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "owner-ira",
			Name:        "Owner IRA",
			Owners:      []string{"Juniper"},
			Institution: "Example Custodian",
			Kind:        "traditional-ira",
			AsOf:        "2025-12-31",
			Balance:     planning.KnownBalance(*rmdUSD(t, "283000.00")),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "unmodeled-ira",
			Name:        "Unmodeled IRA",
			Owners:      []string{"Juniper"},
			Institution: "Example Custodian",
			Kind:        "traditional-ira",
			AsOf:        "2025-12-31",
			Balance:     planning.KnownBalance(*rmdUSD(t, "24600.00")),
		},
	}); err != nil {
		t.Fatal(err)
	}

	w4, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "retire-w4",
		AccountIDs:        []string{"owner-ira"},
		FirstCalendarYear: 2026,
		Years:             1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if w4.Status != "complete" || len(w4.Rows) != 1 ||
		w4.Rows[0].OwnerAge != 75 || w4.Rows[0].Table != "II" || w4.Rows[0].Divisor == nil || *w4.Rows[0].Divisor != 28.3 ||
		w4.Rows[0].Baseline.PriorDecemberBalance != *rmdUSD(t, "283000.00") ||
		w4.Rows[0].Baseline.GrossRMD != *rmdUSD(t, "10000.00") ||
		w4.Rows[0].Baseline.EndingBalance != *rmdUSD(t, "286650.00") {
		t.Fatalf("unexpected W4 result: %+v", w4)
	}

	// Unmodeled accountId belonging to same owner resolves with 0 bps & Table III alongside modeled owner-ira.
	w4Plus, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "retire-w4",
		AccountIDs:        []string{"owner-ira", "unmodeled-ira"},
		FirstCalendarYear: 2026,
		Years:             1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(w4Plus.Rows) != 2 || w4Plus.Rows[1].AccountID != "unmodeled-ira" || w4Plus.Rows[1].Table != "III" ||
		w4Plus.Rows[1].Baseline.GrossRMD != *rmdUSD(t, "1000.00") ||
		w4Plus.Rows[1].Baseline.EndingBalance != *rmdUSD(t, "23600.00") {
		t.Fatalf("unexpected W4 unmodeled account row: %+v", w4Plus.Rows)
	}

	// Scenario-only mode with designated Roth inside householdBenefits 401(k) subtracts Roth opening balance.
	w4RothPlan := baseRMDTestPlan(t)
	w4RothPlan.HouseholdBenefits = &planning.HouseholdBenefits{
		FirstCalendarYear:    2026,
		OrdinaryMarginalRate: rmdFloatPtr(0.22),
		Accounts: []planning.BenefitAccount{{
			ID:             "roth-mix-401k",
			Kind:           planning.HouseholdBenefitsAccountsKindKind401K,
			OwnerID:        "Rowan",
			Employer:       rmdStrPtr("Pine Partners"),
			BirthDate:      "1952-06-01",
			OpeningBalance: *rmdUSD(t, "40500.00"),
			AnnualReturn:   0,
			Employment:     &empFormer,
			DesignatedRoth: &planning.HouseholdBenefitsAccountsDesignatedRoth{
				OpeningBalance: *rmdUSD(t, "15000.00"),
			},
		}},
	}
	if _, err := h.CreateScenario(ctx, "retire-401k-roth", w4RothPlan); err != nil {
		t.Fatal(err)
	}
	w4RothRes, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "retire-401k-roth",
		FirstCalendarYear: 2026,
		Years:             1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if w4RothRes.Rows[0].Baseline.PriorDecemberBalance != *rmdUSD(t, "25500.00") ||
		w4RothRes.Rows[0].Baseline.GrossRMD != *rmdUSD(t, "1000.00") {
		t.Fatalf("unexpected scenario 401k designated Roth subtraction: %+v", w4RothRes.Rows[0])
	}

	// Multi-owner scenario: ownerId filters to selected owner; SeniorDeductions fallback resolves unambiguous DOB.
	multiPlan := baseRMDTestPlan(t)
	multiPlan.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusMarriedJoint,
		OtherOrdinaryIncome: *rmdUSD(t, "0.00"),
		Accounts: []planning.HouseholdIRA{
			{ID: rmdStrPtr("j-ira"), OwnerID: rmdStrPtr("Juniper"), BirthYear: 1953, PriorDecemberBalance: *rmdUSD(t, "26500.00"), AnnualReturn: 0},
			{ID: rmdStrPtr("r-ira"), OwnerID: rmdStrPtr("Rowan"), BirthYear: 1952, PriorDecemberBalance: *rmdUSD(t, "25500.00"), AnnualReturn: 0},
		},
		SeniorDeductions: &planning.SeniorDeductions{
			TaxpayerBirthDates: []string{"1953-01-02", "1952-06-01"},
		},
	}
	if _, err := h.CreateScenario(ctx, "couple", multiPlan); err != nil {
		t.Fatal(err)
	}
	coupleJ, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "couple",
		OwnerID:           "Juniper",
		FirstCalendarYear: 2026,
		Years:             1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(coupleJ.Rows) != 1 || coupleJ.Rows[0].AccountID != "j-ira" || coupleJ.Rows[0].OwnerAge != 73 ||
		coupleJ.Rows[0].Baseline.GrossRMD != *rmdUSD(t, "1000.00") {
		t.Fatalf("unexpected multi-owner Juniper result: %+v", coupleJ)
	}
}

func TestCompareRMDScheduleHouseholdAC3UnsupportedGuardrails(t *testing.T) {
	ctx := t.Context()
	store := memory.New()
	h, err := planning.WithStore(store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	empCurrent := planning.HouseholdBenefitsAccountsEmploymentKindCurrent
	empFormer := planning.HouseholdBenefitsAccountsEmploymentKindFormer

	// W5: HouseholdBenefits current 401(k) with stillWorkingDeferral: true, former 401(k), and HSAs (skipped).
	w5Plan := baseRMDTestPlan(t)
	w5Plan.HouseholdBenefits = &planning.HouseholdBenefits{
		FirstCalendarYear:    2026,
		OrdinaryMarginalRate: rmdFloatPtr(0.22),
		Accounts: []planning.BenefitAccount{
			{
				ID:                       "spruce-401k",
				Kind:                     planning.HouseholdBenefitsAccountsKindKind401K,
				OwnerID:                  "Rowan",
				Employer:                 rmdStrPtr("Spruce Group"),
				BirthDate:                "1952-06-01",
				OpeningBalance:           *rmdUSD(t, "10000.00"),
				AnnualReturn:             0,
				Employment:               &empCurrent,
				StillWorkingDeferral:     rmdBoolPtr(true),
				MoreThanFivePercentOwner: rmdBoolPtr(false),
			},
			{
				ID:             "pine-401k",
				Kind:           planning.HouseholdBenefitsAccountsKindKind401K,
				OwnerID:        "Rowan",
				Employer:       rmdStrPtr("Pine Partners"),
				BirthDate:      "1952-06-01",
				OpeningBalance: *rmdUSD(t, "25500.00"),
				AnnualReturn:   0,
				Employment:     &empFormer,
			},
			{
				ID:             "maple-hsa",
				Kind:           planning.HouseholdBenefitsAccountsKindKindHSA,
				OwnerID:        "Rowan",
				BirthDate:      "1952-06-01",
				OpeningBalance: *rmdUSD(t, "1000.00"),
				AnnualReturn:   0,
			},
		},
	}
	if _, err := h.CreateScenario(ctx, "w5", w5Plan); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "pine-401k",
			Name:        "Pine 401(k)",
			Owners:      []string{"Rowan"},
			Institution: "Pine Partners",
			Kind:        "401k",
			AsOf:        "2025-12-31",
			Balance:     planning.KnownBalance(*rmdUSD(t, "25500.00")),
		},
	}); err != nil {
		t.Fatal(err)
	}

	w5Unsup, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "w5",
		FirstCalendarYear: 2026,
		Years:             1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if w5Unsup.Status != "unsupported" || len(w5Unsup.Rows) != 0 || w5Unsup.Totals != nil ||
		len(w5Unsup.UnsupportedElections) != 1 ||
		w5Unsup.UnsupportedElections[0].Code != "still_working_deferral" ||
		w5Unsup.UnsupportedElections[0].Pointer != "/scenarioId" {
		t.Fatalf("unexpected W5 unsupported result: %+v", w5Unsup)
	}

	w5Pine, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "w5",
		AccountIDs:        []string{"pine-401k"},
		FirstCalendarYear: 2026,
		Years:             1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if w5Pine.Status != "complete" || len(w5Pine.Rows) != 1 ||
		w5Pine.Rows[0].OwnerAge != 74 || w5Pine.Rows[0].Table != "III" || w5Pine.Rows[0].Divisor == nil || *w5Pine.Rows[0].Divisor != 25.5 ||
		w5Pine.Rows[0].Baseline.GrossRMD != *rmdUSD(t, "1000.00") ||
		w5Pine.Rows[0].Baseline.EndingBalance != *rmdUSD(t, "24500.00") {
		t.Fatalf("unexpected W5 pine-401k complete result: %+v", w5Pine)
	}

	// Guardrails: mixed_ira_basis (>0 vs $0.00), first_year_april_deferral, beneficiary_change, qcd_year_unsupported.
	for _, tc := range []struct {
		name      string
		setup     func(p *planning.Plan)
		patch     func(scenID string)
		years     int
		wantCodes []string
		wantDone  bool
	}{
		{
			name: "mixed_ira_basis positive",
			setup: func(p *planning.Plan) {
				p.HouseholdRMD.Accounts[0].OpeningNondeductibleBasis = rmdUSD(t, "0.01")
			},
			years:     1,
			wantCodes: []string{"mixed_ira_basis"},
		},
		{
			name: "mixed_ira_basis known zero is complete",
			setup: func(p *planning.Plan) {
				p.HouseholdRMD.Accounts[0].OpeningNondeductibleBasis = rmdUSD(t, "0.00")
			},
			years:    1,
			wantDone: true,
		},
		{
			name: "deferFirstRmd true on saved IRAs is complete",
			setup: func(p *planning.Plan) {
				p.HouseholdRMD.Accounts[0].DeferFirstRMD = rmdBoolPtr(true)
				second := p.HouseholdRMD.Accounts[0]
				second.ID = rmdStrPtr("ira-2")
				p.HouseholdRMD.Accounts = append(p.HouseholdRMD.Accounts, second)
			},
			years:    2,
			wantDone: true,
		},
		{
			name: "beneficiary_change when throughYear < lastCalendarYear",
			setup: func(p *planning.Plan) {
				p.HouseholdRMD.Accounts[0].Beneficiary = &planning.RMDBeneficiary{
					Designation:     planning.RMDBeneficiaryDesignationSoleSpouse,
					SpouseID:        rmdStrPtr("Rowan"),
					SpouseBirthDate: rmdStrPtr("1966-05-12"),
					ThroughYear:     rmdIntPtr(2026),
				}
			},
			years:     2,
			wantCodes: []string{"beneficiary_change"},
		},
		{
			name: "in-horizon 2027 saved QCD produces qcd_year_unsupported",
			patch: func(scenID string) {
				// Stored scenario from a future tax-year edition with a 2027 QCD.
				patchStoredScenarioAssumption(t, store, scenID, "householdRmd", map[string]any{
					"firstCalendarYear":   2026,
					"filingStatus":        "single",
					"otherOrdinaryIncome": 0,
					"accounts": []map[string]any{{
						"id":                   "ira-1",
						"ownerId":              "Juniper",
						"birthYear":            1953,
						"priorDecemberBalance": 265000,
						"annualReturn":         0,
					}},
					"seniorDeductions": map[string]any{
						"taxpayerBirthDates": []string{"1953-01-02"},
					},
					"qualifiedCharitableDistributions": []map[string]any{
						{
							"id":             "hist-2025",
							"sourceId":       "ira-1",
							"ownerId":        "Juniper",
							"ownerBirthDate": "1953-01-02",
							"date":           "2025-11-15",
							"recipient":      "Library",
							"amount":         500,
							"qualification":  "direct_eligible_charity_no_offset",
						},
						{
							"id":             "gift-2027",
							"sourceId":       "ira-1",
							"ownerId":        "Juniper",
							"ownerBirthDate": "1953-01-02",
							"date":           "2027-01-15",
							"recipient":      "Library",
							"amount":         1000,
							"qualification":  "direct_eligible_charity_no_offset",
						},
					},
				})
			},
			years:     2,
			wantCodes: []string{"qcd_year_unsupported"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := baseRMDTestPlan(t)
			p.HouseholdRMD = &planning.HouseholdRMD{
				FirstCalendarYear:   2026,
				FilingStatus:        planning.FilingStatusSingle,
				OtherOrdinaryIncome: *rmdUSD(t, "0.00"),
				Accounts: []planning.HouseholdIRA{{
					ID:                   rmdStrPtr("ira-1"),
					OwnerID:              rmdStrPtr("Juniper"),
					BirthYear:            1953,
					PriorDecemberBalance: *rmdUSD(t, "265000.00"),
					AnnualReturn:         0,
				}},
				SeniorDeductions: &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1953-01-02"}},
			}
			if tc.setup != nil {
				tc.setup(&p)
			}
			scenID := "guardrail-" + tc.name
			if _, err := h.CreateScenario(ctx, scenID, p); err != nil {
				t.Fatal(err)
			}
			if tc.patch != nil {
				tc.patch(scenID)
			}
			res, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				ScenarioID:        scenID,
				FirstCalendarYear: 2026,
				Years:             tc.years,
			})
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantDone {
				if res.Status != "complete" || res.Totals == nil || len(res.UnsupportedElections) != 0 {
					t.Fatalf("want complete, got %+v", res)
				}
				if tc.name == "deferFirstRmd true on saved IRAs is complete" {
					if len(res.Rows) != 4 || res.Rows[0].Baseline.GrossRMD.Cents() != 0 || res.Rows[2].Baseline.GrossRMD.Cents() != 2039216 {
						t.Fatalf("expected Year-1 $0.00 and Year-2 $20,392.16 deferred RMDs, got %+v", res.Rows)
					}
				}
				return
			}
			if res.Status != "unsupported" || len(res.Rows) != 0 || res.Totals != nil || len(res.UnsupportedElections) != len(tc.wantCodes) {
				t.Fatalf("unexpected unsupported result: %+v", res)
			}
			for i, wantCode := range tc.wantCodes {
				u := res.UnsupportedElections[i]
				if u.Code != wantCode || u.Pointer != "/scenarioId" {
					t.Fatalf("unsupported[%d] = %+v, want code=%q pointer=/scenarioId", i, u, wantCode)
				}
			}
		})
	}
}

func TestCompareRMDScheduleHouseholdAC4ErrorsAndPointers(t *testing.T) {
	ctx := t.Context()
	h := openRMDScheduleTestHousehold(t, "sqlite")

	// Seed accounts & scenarios for negative tests.
	saveAcct := func(a planning.InvestmentAccount) planning.Revision {
		t.Helper()
		d, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: a})
		if err != nil {
			t.Fatal(err)
		}
		return d.Revision
	}

	saveAcct(planning.InvestmentAccount{
		ID: "ira-juniper", Name: "Juniper IRA", Owners: []string{"Juniper"}, Institution: "Custodian",
		Kind: "traditional-ira", AsOf: "2025-12-31", Balance: planning.KnownBalance(*rmdUSD(t, "100000.00")),
	})
	saveAcct(planning.InvestmentAccount{
		ID: "ira-rowan", Name: "Rowan IRA", Owners: []string{"Rowan"}, Institution: "Custodian",
		Kind: "traditional-ira", AsOf: "2025-12-31", Balance: planning.KnownBalance(*rmdUSD(t, "100000.00")),
	})
	archRev := saveAcct(planning.InvestmentAccount{
		ID: "ira-archived", Name: "Archived IRA", Owners: []string{"Juniper"}, Institution: "Custodian",
		Kind: "traditional-ira", AsOf: "2025-12-31", Balance: planning.KnownBalance(*rmdUSD(t, "100000.00")),
	})
	if _, err := h.ArchiveInvestmentAccount(ctx, "ira-archived", archRev); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"roth-ira", "hsa", "brokerage", "other"} {
		saveAcct(planning.InvestmentAccount{
			ID: "ineligible-" + kind, Name: "Ineligible " + kind, Owners: []string{"Juniper"}, Institution: "Custodian",
			Kind: kind, AsOf: "2025-12-31", Balance: planning.KnownBalance(*rmdUSD(t, "50000.00")),
		})
	}
	saveAcct(planning.InvestmentAccount{
		ID: "stale-sept", Name: "Stale Sept IRA", Owners: []string{"Juniper"}, Institution: "Custodian",
		Kind: "traditional-ira", AsOf: "2025-09-30", Balance: planning.KnownBalance(*rmdUSD(t, "50000.00")),
	})
	saveAcct(planning.InvestmentAccount{
		ID: "later-june", Name: "Later June IRA", Owners: []string{"Juniper"}, Institution: "Custodian",
		Kind: "traditional-ira", AsOf: "2026-06-30", Balance: planning.KnownBalance(*rmdUSD(t, "50000.00")),
	})
	saveAcct(planning.InvestmentAccount{
		ID: "unknown-bal", Name: "Unknown Balance IRA", Owners: []string{"Juniper"}, Institution: "Custodian",
		Kind: "traditional-ira", AsOf: "2025-12-31",
	})
	saveAcct(planning.InvestmentAccount{
		ID: "plan-conflict", Name: "Conflict 401k", Owners: []string{"Juniper"}, Institution: "Custodian",
		Kind: "401k", AsOf: "2025-12-31", Balance: planning.KnownBalance(*rmdUSD(t, "50000.00")),
	})

	// Archived scenario
	archScen, err := h.CreateScenario(ctx, "archived-scen", baseRMDTestPlan(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ArchiveScenario(ctx, "archived-scen", archScen.Revision); err != nil {
		t.Fatal(err)
	}
	// Empty scenario (no retirement accounts)
	if _, err := h.CreateScenario(ctx, "empty-scen", baseRMDTestPlan(t)); err != nil {
		t.Fatal(err)
	}
	// BirthYear-only scenario (no exact DOB)
	byOnly := baseRMDTestPlan(t)
	byOnly.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusSingle,
		OtherOrdinaryIncome: *rmdUSD(t, "0.00"),
		Accounts: []planning.HouseholdIRA{{
			ID:                   rmdStrPtr("ira-juniper"),
			OwnerID:              rmdStrPtr("Juniper"),
			BirthYear:            1953,
			PriorDecemberBalance: *rmdUSD(t, "100000.00"),
			AnnualReturn:         0,
		}},
	}
	if _, err := h.CreateScenario(ctx, "birthyear-only", byOnly); err != nil {
		t.Fatal(err)
	}
	// Scenario with unnamed IRA
	unnamed := baseRMDTestPlan(t)
	unnamed.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusSingle,
		OtherOrdinaryIncome: *rmdUSD(t, "0.00"),
		Accounts: []planning.HouseholdIRA{{
			OwnerID:              rmdStrPtr("Juniper"),
			BirthYear:            1953,
			PriorDecemberBalance: *rmdUSD(t, "100000.00"),
			AnnualReturn:         0,
		}},
		SeniorDeductions: &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1953-01-02"}},
	}
	if _, err := h.CreateScenario(ctx, "unnamed-ira", unnamed); err != nil {
		t.Fatal(err)
	}
	// Multi-owner scenario with an account missing ownerId (ambiguous owner mapping)
	multiMissingOwner := baseRMDTestPlan(t)
	multiMissingOwner.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusMarriedJoint,
		OtherOrdinaryIncome: *rmdUSD(t, "0.00"),
		Accounts: []planning.HouseholdIRA{
			{ID: rmdStrPtr("j-1"), OwnerID: rmdStrPtr("Juniper"), BirthYear: 1953, PriorDecemberBalance: *rmdUSD(t, "100000.00"), AnnualReturn: 0},
			{ID: rmdStrPtr("r-unowned"), BirthYear: 1952, PriorDecemberBalance: *rmdUSD(t, "100000.00"), AnnualReturn: 0},
		},
		SeniorDeductions: &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1953-01-02", "1952-06-01"}},
	}
	if _, err := h.CreateScenario(ctx, "multi-missing-owner", multiMissingOwner); err != nil {
		t.Fatal(err)
	}
	// Multi-owner scenario with same birthYear in SeniorDeductions (ambiguous DOB mapping)
	multiSameYear := baseRMDTestPlan(t)
	multiSameYear.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusMarriedJoint,
		OtherOrdinaryIncome: *rmdUSD(t, "0.00"),
		Accounts: []planning.HouseholdIRA{
			{ID: rmdStrPtr("j-1"), OwnerID: rmdStrPtr("Juniper"), BirthYear: 1953, PriorDecemberBalance: *rmdUSD(t, "100000.00"), AnnualReturn: 0},
			{ID: rmdStrPtr("r-1"), OwnerID: rmdStrPtr("Rowan"), BirthYear: 1953, PriorDecemberBalance: *rmdUSD(t, "100000.00"), AnnualReturn: 0},
		},
		SeniorDeductions: &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1953-01-02", "1953-08-15"}},
	}
	if _, err := h.CreateScenario(ctx, "multi-same-year", multiSameYear); err != nil {
		t.Fatal(err)
	}
	// Multi-owner scenario
	multi := baseRMDTestPlan(t)
	multi.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusMarriedJoint,
		OtherOrdinaryIncome: *rmdUSD(t, "0.00"),
		Accounts: []planning.HouseholdIRA{
			{ID: rmdStrPtr("j-1"), OwnerID: rmdStrPtr("Juniper"), BirthYear: 1953, PriorDecemberBalance: *rmdUSD(t, "100000.00"), AnnualReturn: 0},
			{ID: rmdStrPtr("r-1"), OwnerID: rmdStrPtr("Rowan"), BirthYear: 1952, PriorDecemberBalance: *rmdUSD(t, "100000.00"), AnnualReturn: 0},
		},
		SeniorDeductions: &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1953-01-02", "1952-06-01"}},
	}
	if _, err := h.CreateScenario(ctx, "multi-owner", multi); err != nil {
		t.Fatal(err)
	}
	// Contradictory birth dates in scenario
	contra := baseRMDTestPlan(t)
	empFormer := planning.HouseholdBenefitsAccountsEmploymentKindFormer
	contra.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusSingle,
		OtherOrdinaryIncome: *rmdUSD(t, "0.00"),
		Accounts: []planning.HouseholdIRA{{
			ID:                   rmdStrPtr("ira-juniper"),
			OwnerID:              rmdStrPtr("Juniper"),
			BirthYear:            1953,
			PriorDecemberBalance: *rmdUSD(t, "100000.00"),
			AnnualReturn:         0,
		}},
	}
	contra.HouseholdBenefits = &planning.HouseholdBenefits{
		FirstCalendarYear: 2026,
		Accounts: []planning.BenefitAccount{{
			ID:             "b-1",
			Kind:           planning.HouseholdBenefitsAccountsKindKind401K,
			OwnerID:        "Juniper",
			Employer:       rmdStrPtr("Pine Partners"),
			BirthDate:      "1952-01-02",
			OpeningBalance: *rmdUSD(t, "10000.00"),
			AnnualReturn:   0,
			Employment:     &empFormer,
		}},
	}
	if _, err := h.CreateScenario(ctx, "contradictory-dob", contra); err != nil {
		t.Fatal(err)
	}
	// Sub-basis-point annualReturn scenario
	subBps := baseRMDTestPlan(t)
	subBps.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusSingle,
		OtherOrdinaryIncome: *rmdUSD(t, "0.00"),
		Accounts: []planning.HouseholdIRA{{
			ID:                   rmdStrPtr("ira-juniper"),
			OwnerID:              rmdStrPtr("Juniper"),
			BirthYear:            1953,
			PriorDecemberBalance: *rmdUSD(t, "100000.00"),
			AnnualReturn:         0.05125,
		}},
		SeniorDeductions: &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1953-01-02"}},
	}
	if _, err := h.CreateScenario(ctx, "sub-bps", subBps); err != nil {
		t.Fatal(err)
	}
	// Kind conflict scenario (models "plan-conflict" as traditional IRA while inventory has 401k)
	kindConflict := baseRMDTestPlan(t)
	kindConflict.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusSingle,
		OtherOrdinaryIncome: *rmdUSD(t, "0.00"),
		Accounts: []planning.HouseholdIRA{{
			ID:                   rmdStrPtr("plan-conflict"),
			OwnerID:              rmdStrPtr("Juniper"),
			BirthYear:            1953,
			PriorDecemberBalance: *rmdUSD(t, "50000.00"),
			AnnualReturn:         0,
		}},
		SeniorDeductions: &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1953-01-02"}},
	}
	if _, err := h.CreateScenario(ctx, "kind-conflict", kindConflict); err != nil {
		t.Fatal(err)
	}
	// Owner conflict scenario (models "ira-juniper" as owned by Rowan while inventory has Juniper)
	ownerConflict := baseRMDTestPlan(t)
	ownerConflict.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusSingle,
		OtherOrdinaryIncome: *rmdUSD(t, "0.00"),
		Accounts: []planning.HouseholdIRA{{
			ID:                   rmdStrPtr("ira-juniper"),
			OwnerID:              rmdStrPtr("Rowan"),
			BirthYear:            1953,
			PriorDecemberBalance: *rmdUSD(t, "100000.00"),
			AnnualReturn:         0,
		}},
		SeniorDeductions: &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1953-01-02"}},
	}
	if _, err := h.CreateScenario(ctx, "owner-conflict", ownerConflict); err != nil {
		t.Fatal(err)
	}

	// Table of household-backed error expectations.
	for _, tc := range []struct {
		name        string
		req         planning.RMDScheduleRequest
		wantErr     error
		notInvalid  bool
		wantPointer string
	}{
		{
			name:        "unknown scenarioId",
			req:         planning.RMDScheduleRequest{ScenarioID: "does-not-exist", FirstCalendarYear: 2026, Years: 1},
			wantErr:     household.ErrNotFound,
			notInvalid:  true,
			wantPointer: "/scenarioId",
		},
		{
			name:        "archived scenarioId",
			req:         planning.RMDScheduleRequest{ScenarioID: "archived-scen", FirstCalendarYear: 2026, Years: 1},
			wantErr:     household.ErrNotFound,
			notInvalid:  true,
			wantPointer: "/scenarioId",
		},
		{
			name:        "unknown accountIds[1]",
			req:         planning.RMDScheduleRequest{AccountIDs: []string{"ira-juniper", "missing-acct"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     household.ErrNotFound,
			notInvalid:  true,
			wantPointer: "/accountIds/1",
		},
		{
			name:        "archived accountIds[0]",
			req:         planning.RMDScheduleRequest{AccountIDs: []string{"ira-archived"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accountIds/0",
		},
		{
			name:        "ineligible roth-ira",
			req:         planning.RMDScheduleRequest{AccountIDs: []string{"ineligible-roth-ira"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accountIds/0",
		},
		{
			name:        "ineligible hsa",
			req:         planning.RMDScheduleRequest{AccountIDs: []string{"ineligible-hsa"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accountIds/0",
		},
		{
			name:        "ineligible brokerage",
			req:         planning.RMDScheduleRequest{AccountIDs: []string{"ineligible-brokerage"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accountIds/0",
		},
		{
			name:        "ineligible other",
			req:         planning.RMDScheduleRequest{AccountIDs: []string{"ineligible-other"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accountIds/0",
		},
		{
			name:        "stale 2025-09-30 valuation",
			req:         planning.RMDScheduleRequest{AccountIDs: []string{"stale-sept"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accountIds/0",
		},
		{
			name:        "later 2026-06-30 valuation only",
			req:         planning.RMDScheduleRequest{AccountIDs: []string{"later-june"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accountIds/0",
		},
		{
			name:        "unknown balance on 2025-12-31",
			req:         planning.RMDScheduleRequest{AccountIDs: []string{"unknown-bal"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accountIds/0",
		},
		{
			name:        "duplicate accountIds[1]",
			req:         planning.RMDScheduleRequest{AccountIDs: []string{"ira-juniper", "ira-juniper"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accountIds/1",
		},
		{
			name:        "mixed owners across accountIds",
			req:         planning.RMDScheduleRequest{AccountIDs: []string{"ira-juniper", "ira-rowan"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accountIds/1",
		},
		{
			name:        "ownerId mismatch with accountIds[0]",
			req:         planning.RMDScheduleRequest{OwnerID: "Rowan", AccountIDs: []string{"ira-juniper"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accountIds/0",
		},
		{
			name:        "kind conflict between accountIds[0] and scenarioId",
			req:         planning.RMDScheduleRequest{ScenarioID: "kind-conflict", AccountIDs: []string{"plan-conflict"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accountIds/0",
		},
		{
			name:        "owner conflict between accountIds[0] and scenarioId",
			req:         planning.RMDScheduleRequest{ScenarioID: "owner-conflict", AccountIDs: []string{"ira-juniper"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accountIds/0",
		},
		{
			name: "duplicate ID between saved account and inline accounts[0]",
			req: planning.RMDScheduleRequest{
				AccountIDs:        []string{"ira-juniper"},
				OwnerBirthDate:    "1953-01-02",
				FirstCalendarYear: 2026,
				Years:             1,
				Accounts: []planning.RMDScheduleAccount{{
					ID:                   "ira-juniper",
					Type:                 planning.RMDAccountTraditionalIRA,
					PriorDecemberBalance: rmdUSD(t, "100000.00"),
				}},
			},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accounts/0/id",
		},
		{
			name:        "scenario firstCalendarYear mismatch",
			req:         planning.RMDScheduleRequest{ScenarioID: "birthyear-only", OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2027, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/firstCalendarYear",
		},
		{
			name:        "multi-owner scenario with ambiguous missing ownerId",
			req:         planning.RMDScheduleRequest{ScenarioID: "multi-missing-owner", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/scenarioId",
		},
		{
			name:        "multi-owner scenario with ambiguous same-birthYear DOBs",
			req:         planning.RMDScheduleRequest{ScenarioID: "multi-same-year", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/owners",
		},
		{
			name:        "multi-owner scenario with ownerBirthDate",
			req:         planning.RMDScheduleRequest{ScenarioID: "multi-owner", OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/ownerBirthDate",
		},
		{
			name:        "owners combined with ownerId",
			req:         planning.RMDScheduleRequest{ScenarioID: "multi-owner", OwnerID: "Juniper", Owners: []planning.RMDScheduleOwner{{ID: "Juniper", BirthDate: "1953-01-02"}}, FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/ownerId",
		},
		{
			name:        "owners combined with ownerBirthDate",
			req:         planning.RMDScheduleRequest{AccountIDs: []string{"ira-juniper"}, OwnerBirthDate: "1953-01-02", Owners: []planning.RMDScheduleOwner{{ID: "Juniper", BirthDate: "1953-01-02"}}, FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/owners",
		},
		{
			name:        "accountIds owner not listed in owners",
			req:         planning.RMDScheduleRequest{AccountIDs: []string{"ira-juniper", "ira-rowan"}, Owners: []planning.RMDScheduleOwner{{ID: "Juniper", BirthDate: "1953-01-02"}}, FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accountIds/1",
		},
		{
			name: "hybrid multi-owner scenario with inline account missing ownerId",
			req: planning.RMDScheduleRequest{
				ScenarioID:        "multi-owner",
				FirstCalendarYear: 2026,
				Years:             1,
				Accounts: []planning.RMDScheduleAccount{{
					ID:                   "extra-ira",
					Type:                 planning.RMDAccountTraditionalIRA,
					PriorDecemberBalance: rmdUSD(t, "10000.00"),
				}},
			},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accounts/0/ownerId",
		},
		{
			name:        "scenario owners birthDate disagrees with scenario birthYear",
			req:         planning.RMDScheduleRequest{ScenarioID: "multi-owner", Owners: []planning.RMDScheduleOwner{{ID: "Juniper", BirthDate: "1954-01-02"}, {ID: "Rowan", BirthDate: "1952-06-01"}}, FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/owners/0/birthDate",
		},
		{
			name:        "zero eligible retirement accounts in scenario",
			req:         planning.RMDScheduleRequest{ScenarioID: "empty-scen", OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/scenarioId",
		},
		{
			name:        "unnamed IRA in scenario",
			req:         planning.RMDScheduleRequest{ScenarioID: "unnamed-ira", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/scenarioId",
		},
		{
			name:        "contradictory birth dates in scenario",
			req:         planning.RMDScheduleRequest{ScenarioID: "contradictory-dob", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/scenarioId",
		},
		{
			name:        "sub-basis-point annualReturn in scenario",
			req:         planning.RMDScheduleRequest{ScenarioID: "sub-bps", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/scenarioId",
		},
		{
			name:        "ownerId matches no accounts in scenario",
			req:         planning.RMDScheduleRequest{ScenarioID: "multi-owner", OwnerID: "Cedar", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/ownerId",
		},
		{
			name:        "missing exact DOB (only birthYear in scenario)",
			req:         planning.RMDScheduleRequest{ScenarioID: "birthyear-only", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/ownerBirthDate",
		},
		{
			name:        "caller ownerBirthDate year disagrees with scenario birthYear",
			req:         planning.RMDScheduleRequest{ScenarioID: "birthyear-only", OwnerBirthDate: "1954-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/ownerBirthDate",
		},
		{
			name:        "includeSavedQcds without scenarioId",
			req:         planning.RMDScheduleRequest{AccountIDs: []string{"ira-juniper"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1, IncludeSavedQCDs: rmdBoolPtr(true)},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/includeSavedQcds",
		},
		{
			name:        "ownerId without scenarioId or accountIds",
			req:         planning.RMDScheduleRequest{OwnerID: "Juniper", OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/ownerId",
		},
		{
			name:        "neither accounts, accountIds, nor scenarioId supplied",
			req:         planning.RMDScheduleRequest{OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/accounts",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.CompareRMDSchedule(ctx, tc.req)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err=%v, want %v", err, tc.wantErr)
			}
			if tc.notInvalid && errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected not_found without ErrInvalidInput, got %v", err)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.wantPointer {
				t.Fatalf("got pointer=%q (ok=%v), want %q (err=%v)", ptr, ok, tc.wantPointer, err)
			}
		})
	}

	// Standalone CompareRMDSchedule rejects household-only fields with exact pointers.
	for _, tc := range []struct {
		name        string
		req         planning.RMDScheduleRequest
		wantPointer string
	}{
		{"standalone scenarioId", planning.RMDScheduleRequest{ScenarioID: "birthyear-only", FirstCalendarYear: 2026, Years: 1}, "/scenarioId"},
		{"standalone accountIds", planning.RMDScheduleRequest{AccountIDs: []string{"ira-juniper"}, OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1}, "/accountIds"},
		{"standalone ownerId", planning.RMDScheduleRequest{OwnerID: "Juniper", OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1}, "/ownerId"},
		{"standalone includeSavedQcds", planning.RMDScheduleRequest{IncludeSavedQCDs: rmdBoolPtr(false), OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1}, "/includeSavedQcds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := planning.CompareRMDSchedule(ctx, tc.req)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("got %v, want ErrInvalidInput", err)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.wantPointer {
				t.Fatalf("got pointer=%q, want %q (%v)", ptr, tc.wantPointer, err)
			}
		})
	}

	// Strict JSON decoding: explicit empty strings and empty account arrays fail at exact pointers;
	// empty qcdElections and specialCircumstances remain valid.
	for _, tc := range []struct {
		name        string
		raw         string
		wantPointer string
	}{
		{"empty scenarioId", `{"scenarioId":"","firstCalendarYear":2026,"years":1}`, "/scenarioId"},
		{"empty ownerId", `{"ownerId":"","firstCalendarYear":2026,"years":1}`, "/ownerId"},
		{"empty ownerBirthDate", `{"ownerBirthDate":"","firstCalendarYear":2026,"years":1}`, "/ownerBirthDate"},
		{"empty accountIds", `{"accountIds":[],"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1}`, "/accountIds"},
		{"empty accounts", `{"accounts":[],"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1}`, "/accounts"},
		{"empty owners", `{"owners":[],"firstCalendarYear":2026,"years":1}`, "/owners"},
		{"empty account ownerId", `{"owners":[{"id":"Juniper","birthDate":"1953-01-02"}],"firstCalendarYear":2026,"years":1,"accounts":[{"id":"ira","ownerId":"","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"100.00"}}]}`, "/accounts/0/ownerId"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var q planning.RMDScheduleRequest
			err := json.Unmarshal([]byte(tc.raw), &q)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("got %v, want ErrInvalidInput", err)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.wantPointer {
				t.Fatalf("got pointer=%q, want %q (%v)", ptr, tc.wantPointer, err)
			}
		})
	}
	var validEmptyArrays planning.RMDScheduleRequest
	if err := json.Unmarshal([]byte(`{"scenarioId":"birthyear-only","firstCalendarYear":2026,"years":1,"qcdElections":[],"specialCircumstances":[]}`), &validEmptyArrays); err != nil {
		t.Fatalf("expected empty qcdElections/specialCircumstances to decode, got %v", err)
	}

	// Canceled context returns context.Canceled.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := h.CompareRMDSchedule(canceled, planning.RMDScheduleRequest{
		ScenarioID:        "birthyear-only",
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             1,
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

func TestCompareRMDScheduleHouseholdDualSpouse(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openRMDScheduleTestHousehold(t, backend)

			// 1. Saved multi-owner scenario without ownerId:
			// Juniper (1953-01-02, start age 73) & Rowan (1952-06-15, start age 73) each with $111,000.00 2026 QCDs ($222,000.00 combined).
			couplePlan := baseRMDTestPlan(t)
			couplePlan.HouseholdRMD = &planning.HouseholdRMD{
				FirstCalendarYear:   2026,
				FilingStatus:        planning.FilingStatusMarriedJoint,
				OtherOrdinaryIncome: *rmdUSD(t, "0.00"),
				Accounts: []planning.HouseholdIRA{
					{ID: rmdStrPtr("j-ira"), OwnerID: rmdStrPtr("Juniper"), BirthYear: 1953, PriorDecemberBalance: *rmdUSD(t, "2650000.00"), AnnualReturn: 0},
					{ID: rmdStrPtr("r-ira"), OwnerID: rmdStrPtr("Rowan"), BirthYear: 1952, PriorDecemberBalance: *rmdUSD(t, "2550000.00"), AnnualReturn: 0},
				},
				QualifiedCharitableDistributions: []planning.QualifiedCharitableDistribution{
					{
						ID:             "qcd-j",
						SourceID:       "j-ira",
						OwnerID:        "Juniper",
						OwnerBirthDate: "1953-01-02",
						Date:           "2026-03-01",
						Recipient:      "Civic Library",
						Amount:         *rmdUSD(t, "111000.00"),
						Qualification:  planning.QCDQualificationDirectNoOffset,
					},
					{
						ID:             "qcd-r",
						SourceID:       "r-ira",
						OwnerID:        "Rowan",
						OwnerBirthDate: "1952-06-15",
						Date:           "2026-03-01",
						Recipient:      "Civic Food Bank",
						Amount:         *rmdUSD(t, "111000.00"),
						Qualification:  planning.QCDQualificationDirectNoOffset,
					},
				},
			}
			if _, err := h.CreateScenario(ctx, "couple-222k", couplePlan); err != nil {
				t.Fatal(err)
			}

			gotSaved, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				ScenarioID:        "couple-222k",
				FirstCalendarYear: 2026,
				Years:             1,
			})
			if err != nil {
				t.Fatal(err)
			}
			wantInline, err := planning.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				Owners: []planning.RMDScheduleOwner{
					{ID: "Juniper", BirthDate: "1953-01-02"},
					{ID: "Rowan", BirthDate: "1952-06-15"},
				},
				FirstCalendarYear: 2026,
				Years:             1,
				Accounts: []planning.RMDScheduleAccount{
					{ID: "j-ira", OwnerID: "Juniper", Type: planning.RMDAccountTraditionalIRA, PriorDecemberBalance: rmdUSD(t, "2650000.00")},
					{ID: "r-ira", OwnerID: "Rowan", Type: planning.RMDAccountTraditionalIRA, PriorDecemberBalance: rmdUSD(t, "2550000.00")},
				},
				QCDElections: []planning.RMDScheduleQCDElection{
					{AccountID: "j-ira", Date: "2026-03-01", Amount: rmdUSD(t, "111000.00"), Qualification: planning.QCDQualificationDirectNoOffset},
					{AccountID: "r-ira", Date: "2026-03-01", Amount: rmdUSD(t, "111000.00"), Qualification: planning.QCDQualificationDirectNoOffset},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(gotSaved, wantInline) {
				t.Fatalf("saved multi-owner scenario parity mismatch:\ngot=%+v\nwant=%+v", gotSaved, wantInline)
			}
			if gotSaved.Totals.WithQCD.PaidToCharity != *rmdUSD(t, "222000.00") ||
				gotSaved.Totals.WithQCD.AppliedQCD != *rmdUSD(t, "200000.00") ||
				gotSaved.Totals.WithQCD.TaxableRMD != *rmdUSD(t, "0.00") {
				t.Fatalf("unexpected combined $222k totals: %+v", gotSaved.Totals)
			}

			// Adding $0.01 inline QCD to Rowan on top of saved $111,000.00 rejects at /qcdElections/0/amount.
			_, err = h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				ScenarioID:        "couple-222k",
				FirstCalendarYear: 2026,
				Years:             1,
				IncludeSavedQCDs:  rmdBoolPtr(true),
				QCDElections: []planning.RMDScheduleQCDElection{{
					AccountID:     "r-ira",
					Date:          "2026-04-01",
					Amount:        rmdUSD(t, "0.01"),
					Qualification: planning.QCDQualificationDirectNoOffset,
				}},
			})
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected invalid_input for Rowan $111,000.01, got %v", err)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != "/qcdElections/0/amount" {
				t.Fatalf("want pointer /qcdElections/0/amount, got %q (%v)", ptr, err)
			}

			// 2. Saved multi-owner scenario with mixed 1959 (start 73) & 1960 (start 75) cohorts resolved via SeniorDeductions.
			cohortPlan := baseRMDTestPlan(t)
			cohortPlan.HouseholdRMD = &planning.HouseholdRMD{
				FirstCalendarYear:   2032,
				FilingStatus:        planning.FilingStatusMarriedJoint,
				OtherOrdinaryIncome: *rmdUSD(t, "0.00"),
				Accounts: []planning.HouseholdIRA{
					{ID: rmdStrPtr("j-1959"), OwnerID: rmdStrPtr("Juniper"), BirthYear: 1959, PriorDecemberBalance: *rmdUSD(t, "265000.00"), AnnualReturn: 0},
					{ID: rmdStrPtr("r-1960"), OwnerID: rmdStrPtr("Rowan"), BirthYear: 1960, PriorDecemberBalance: *rmdUSD(t, "246000.00"), AnnualReturn: 0},
				},
				SeniorDeductions: &planning.SeniorDeductions{
					TaxpayerBirthDates: []string{"1959-12-31", "1960-01-01"},
				},
			}
			if _, err := h.CreateScenario(ctx, "couple-cohorts", cohortPlan); err != nil {
				t.Fatal(err)
			}
			cohortRes, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				ScenarioID:        "couple-cohorts",
				FirstCalendarYear: 2032,
				Years:             4,
			})
			if err != nil || cohortRes.Status != "complete" || len(cohortRes.Rows) != 8 {
				t.Fatalf("saved cohort scenario failed: %+v (%v)", cohortRes, err)
			}
			if cohortRes.Rows[0].OwnerID != "Juniper" || cohortRes.Rows[0].OwnerAge != 73 || cohortRes.Rows[0].Baseline.GrossRMD != *rmdUSD(t, "10000.00") ||
				cohortRes.Rows[1].OwnerID != "Rowan" || cohortRes.Rows[1].OwnerAge != 72 || cohortRes.Rows[1].Baseline.GrossRMD != *rmdUSD(t, "0.00") ||
				cohortRes.Rows[7].OwnerID != "Rowan" || cohortRes.Rows[7].OwnerAge != 75 || cohortRes.Rows[7].Baseline.GrossRMD != *rmdUSD(t, "10000.00") ||
				cohortRes.Totals.Baseline.GrossRMD != *rmdUSD(t, "49876.68") {
				t.Fatalf("unexpected saved cohort result: rows=%+v totals=%+v", cohortRes.Rows, cohortRes.Totals)
			}

			// 3. Multi-owner saved accountIds with owners[] (non-round $265,010.07 & $200,010.07).
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "inv-j-ira",
					Name:        "Juniper IRA",
					Owners:      []string{"Juniper"},
					Institution: "Example Custodian",
					Kind:        "traditional-ira",
					AsOf:        "2025-12-31",
					Balance:     planning.KnownBalance(*rmdUSD(t, "265010.07")),
				},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "inv-r-401k",
					Name:        "Rowan 401(k)",
					Owners:      []string{"Rowan"},
					Institution: "Example Plan",
					Kind:        "401k",
					AsOf:        "2025-12-31",
					Balance:     planning.KnownBalance(*rmdUSD(t, "200010.07")),
				},
			}); err != nil {
				t.Fatal(err)
			}
			invRes, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				AccountIDs: []string{"inv-j-ira", "inv-r-401k"},
				Owners: []planning.RMDScheduleOwner{
					{ID: "Juniper", BirthDate: "1953-01-02"},
					{ID: "Rowan", BirthDate: "1960-01-01"},
				},
				FirstCalendarYear: 2026,
				Years:             1,
				QCDElections: []planning.RMDScheduleQCDElection{{
					AccountID:     "inv-j-ira",
					Date:          "2026-04-01",
					Amount:        rmdUSD(t, "4010.07"),
					Qualification: planning.QCDQualificationDirectNoOffset,
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			invWant, err := planning.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				Owners: []planning.RMDScheduleOwner{
					{ID: "Juniper", BirthDate: "1953-01-02"},
					{ID: "Rowan", BirthDate: "1960-01-01"},
				},
				FirstCalendarYear: 2026,
				Years:             1,
				Accounts: []planning.RMDScheduleAccount{
					{ID: "inv-j-ira", OwnerID: "Juniper", Type: planning.RMDAccountTraditionalIRA, PriorDecemberBalance: rmdUSD(t, "265010.07")},
					{ID: "inv-r-401k", OwnerID: "Rowan", Type: planning.RMDAccountWorkplacePretax, PriorDecemberBalance: rmdUSD(t, "200010.07")},
				},
				QCDElections: []planning.RMDScheduleQCDElection{{
					AccountID:     "inv-j-ira",
					Date:          "2026-04-01",
					Amount:        rmdUSD(t, "4010.07"),
					Qualification: planning.QCDQualificationDirectNoOffset,
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(invRes, invWant) {
				t.Fatalf("multi-owner accountIds parity mismatch:\ngot=%+v\nwant=%+v", invRes, invWant)
			}
		})
	}
}
