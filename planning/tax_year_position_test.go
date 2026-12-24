package planning_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func openTaxYearPositionTestHousehold(t *testing.T, backend string) (*planning.Household, household.Store) {
	t.Helper()
	ctx := t.Context()
	switch backend {
	case "memory":
		st := memory.New()
		h, err := planning.WithStore(st)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h, st
	case "sqlite":
		requireSQLite(t)
		path := filepath.Join(t.TempDir(), "tax-year-position.sqlite")
		st, err := storage.OpenStore(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		h, err := planning.WithStore(st)
		if err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h, st
	default:
		t.Fatalf("unknown backend %q", backend)
		return nil, nil
	}
}

func taxUSDPtr(cents int64) *planning.USD {
	v := planning.USDFromCents(cents)
	return &v
}

func seedTaxYearDocument(t *testing.T, h *planning.Household, id string, kind planning.DocumentKind, taxYear int) planning.VersionedEnvelope[planning.DocumentRef] {
	t.Helper()
	env, err := h.SaveDocumentRef(t.Context(), planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            id,
			Kind:          kind,
			Title:         "Synthetic tax doc " + id,
			URI:           "file:///demo/tax/" + id + ".pdf",
			SHA256:        testDocSHA1,
			EffectiveDate: "2026-04-15",
			TaxYear:       taxYear,
			LinkedRefs:    []planning.AssetRef{},
		},
		EffectiveAt: "2026-04-15",
	})
	if err != nil {
		t.Fatalf("seedTaxYearDocument(%s): %v", id, err)
	}
	return env
}

func assertTaxInvalidPointer(t *testing.T, err error, wantPtr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ErrInvalidInput at %q, got nil", wantPtr)
	}
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput at %q, got %v", wantPtr, err)
	}
	gotPtr, ok := contractjson.Pointer(err)
	if !ok || gotPtr != wantPtr {
		t.Fatalf("expected pointer %q, got %q (ok=%v, err=%v)", wantPtr, gotPtr, ok, err)
	}
}

func validTaxYearPosition2026() planning.TaxYearPosition {
	return planning.TaxYearPosition{
		TaxYear:      2026,
		FilingStatus: planning.TaxYearFilingStatusMarriedJoint,
		PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
			ReturnFiled:         true,
			TotalTax:            planning.USDFromCents(4200000),
			AGI:                 planning.USDFromCents(21500000),
			SourceDocumentRefID: "doc-1040-2025",
		},
		Carryforwards: &planning.TaxYearCarryforwards{
			ShortTermCapitalLoss: taxUSDPtr(0), // known $0.00 distinct from nil
			LongTermCapitalLoss:  taxUSDPtr(1250050),
			CharitableDeduction:  nil, // omitted/unknown
			PassiveActivityLoss:  taxUSDPtr(300000),
			SourceDocumentRefID:  "doc-1040-2025",
		},
		EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
			{
				ID:               "ca-q2",
				Jurisdiction:     planning.TaxJurisdictionState,
				StateCode:        "CA",
				Quarter:          2,
				PaymentDate:      "2026-06-15",
				Amount:           planning.USDFromCents(250000),
				BankPostingFITID: "fitid-ca-q2",
				DocumentRefID:    "doc-est-ca-q2",
				Notes:            "CA Q2 FTB payment",
			},
			{
				ID:            "fed-q2",
				Jurisdiction:  planning.TaxJurisdictionFederal,
				Quarter:       2,
				PaymentDate:   "2026-06-15",
				Amount:        planning.USDFromCents(500000),
				DocumentRefID: "doc-est-fed-q2",
			},
			{
				ID:            "fed-q1",
				Jurisdiction:  planning.TaxJurisdictionFederal,
				Quarter:       1,
				PaymentDate:   "2026-04-15",
				Amount:        planning.USDFromCents(500000),
				DocumentRefID: "doc-est-fed-q1",
			},
		},
		WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
			{
				ID:                         "w2-fed-q2",
				Source:                     planning.TaxWithholdingSourceW2,
				Jurisdiction:               planning.TaxJurisdictionFederal,
				AsOf:                       "2026-06-30",
				GrossIncome:                taxUSDPtr(14000000),
				TaxWithheld:                planning.USDFromCents(2600000),
				AdditionalMedicareWithheld: taxUSDPtr(0), // known $0.00 allowed on federal+w2
				EarnerID:                   "alex",
				DocumentRefID:              "doc-paystub-2026-06",
			},
			{
				ID:            "1099-div-fed",
				Source:        planning.TaxWithholdingSource1099Div,
				Jurisdiction:  planning.TaxJurisdictionFederal,
				AsOf:          "2026-12-31",
				GrossIncome:   taxUSDPtr(0),
				TaxWithheld:   planning.USDFromCents(0),
				DocumentRefID: "doc-1099-div-2026",
			},
		},
		DeductionsAndCredits: &planning.TaxYearDeductionsAndCredits{
			AboveTheLineDeductions:        taxUSDPtr(430000),
			StateAndLocalTaxesPaid:        taxUSDPtr(1000000),
			NonBrokerageCharitableCash:    taxUSDPtr(0),
			NonBrokerageCharitableNonCash: nil,
			OtherItemizedDeductions:       taxUSDPtr(1850000),
			NonrefundableTaxCredits:       taxUSDPtr(200000),
			RefundableTaxCredits:          taxUSDPtr(0),
		},
		EstimatedCurrentYearFederalTax: taxUSDPtr(5123456),
		DocumentRefIDs:                 []string{"doc-k1-2026", "doc-1040-2025"},
		Notes:                          "Mid-year 2026 tax position.\nReviewed with CPA.",
	}
}

func TestTaxYearPositionValidationAndCanonicalSorting(t *testing.T) {
	pos := validTaxYearPosition2026()
	canon, err := pos.Canonical()
	if err != nil {
		t.Fatalf("valid TaxYearPosition Canonical failed: %v", err)
	}

	// EstimatedTaxPayments sorted by (jurisdiction, stateCode, quarter, paymentDate, id).
	wantPayOrder := []string{"fed-q1", "fed-q2", "ca-q2"}
	gotPayOrder := make([]string, len(canon.EstimatedTaxPayments))
	for i, p := range canon.EstimatedTaxPayments {
		gotPayOrder[i] = p.ID
	}
	if !reflect.DeepEqual(gotPayOrder, wantPayOrder) {
		t.Fatalf("EstimatedTaxPayments order = %v, want %v", gotPayOrder, wantPayOrder)
	}

	// WithholdingSnapshots sorted by (source, jurisdiction, stateCode, asOf, id).
	wantSnapOrder := []string{"1099-div-fed", "w2-fed-q2"}
	gotSnapOrder := make([]string, len(canon.WithholdingSnapshots))
	for i, s := range canon.WithholdingSnapshots {
		gotSnapOrder[i] = s.ID
	}
	if !reflect.DeepEqual(gotSnapOrder, wantSnapOrder) {
		t.Fatalf("WithholdingSnapshots order = %v, want %v", gotSnapOrder, wantSnapOrder)
	}

	// DocumentRefIDs sorted ascending byte order.
	wantDocs := []string{"doc-1040-2025", "doc-k1-2026"}
	if !reflect.DeepEqual(canon.DocumentRefIDs, wantDocs) {
		t.Fatalf("DocumentRefIDs = %v, want %v", canon.DocumentRefIDs, wantDocs)
	}

	// Known $0.00 pointers remain non-nil and distinct from nil after JSON round-trip.
	raw, err := json.Marshal(canon)
	if err != nil {
		t.Fatalf("Marshal TaxYearPosition: %v", err)
	}
	var decoded planning.TaxYearPosition
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal TaxYearPosition: %v", err)
	}
	if decoded.Carryforwards == nil || decoded.Carryforwards.ShortTermCapitalLoss == nil || decoded.Carryforwards.ShortTermCapitalLoss.Cents() != 0 {
		t.Fatalf("expected known $0.00 shortTermCapitalLoss preserved, got %+v", decoded.Carryforwards)
	}
	if decoded.Carryforwards.CharitableDeduction != nil {
		t.Fatalf("expected nil charitableDeduction preserved, got %+v", decoded.Carryforwards.CharitableDeduction)
	}
	if decoded.WithholdingSnapshots[1].AdditionalMedicareWithheld == nil || decoded.WithholdingSnapshots[1].AdditionalMedicareWithheld.Cents() != 0 {
		t.Fatalf("expected known $0.00 additionalMedicareWithheld preserved, got %+v", decoded.WithholdingSnapshots[1])
	}
	if decoded.DeductionsAndCredits.NonBrokerageCharitableCash == nil || decoded.DeductionsAndCredits.NonBrokerageCharitableCash.Cents() != 0 {
		t.Fatalf("expected known $0.00 nonBrokerageCharitableCash preserved")
	}
	if decoded.DeductionsAndCredits.NonBrokerageCharitableNonCash != nil {
		t.Fatalf("expected nil nonBrokerageCharitableNonCash preserved")
	}

	// IRC §6654(e)(2): returnFiled=true with $0.00 totalTax and $0.00 AGI is valid.
	zeroFiled := planning.TaxYearPosition{
		TaxYear: 2026,
		PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
			ReturnFiled: true,
			TotalTax:    planning.USDFromCents(0),
			AGI:         planning.USDFromCents(0),
		},
	}
	if err := zeroFiled.Validate(); err != nil {
		t.Fatalf("returnFiled=true with $0.00 should be valid: %v", err)
	}

	// returnFiled=false with $0.00 totalTax and $0.00 AGI is valid.
	unfiledZero := planning.TaxYearPosition{
		TaxYear: 2026,
		PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
			ReturnFiled: false,
			TotalTax:    planning.USDFromCents(0),
			AGI:         planning.USDFromCents(0),
		},
	}
	if err := unfiledZero.Validate(); err != nil {
		t.Fatalf("returnFiled=false with $0.00 should be valid: %v", err)
	}

	// Payment date inclusive endpoints [2026-01-01, 2027-04-30] and withholding asOf endpoints [2026-01-01, 2027-12-31].
	boundsPos := planning.TaxYearPosition{
		TaxYear: 2026,
		EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
			{ID: "p-min", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-01-01", Amount: planning.USDFromCents(1)},
			{ID: "p-max", Jurisdiction: planning.TaxJurisdictionState, StateCode: "DC", Quarter: 4, PaymentDate: "2027-04-30", Amount: planning.USDFromCents(planning.TaxYearPositionMaxAmountCents)},
		},
		WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
			{ID: "w-min", Source: planning.TaxWithholdingSourceW2, Jurisdiction: planning.TaxJurisdictionFederal, AsOf: "2026-01-01", TaxWithheld: planning.USDFromCents(0)},
			{ID: "w-max", Source: planning.TaxWithholdingSourceOther, Jurisdiction: planning.TaxJurisdictionState, StateCode: "NY", AsOf: "2027-12-31", TaxWithheld: planning.USDFromCents(planning.TaxYearPositionMaxAmountCents)},
		},
	}
	if err := boundsPos.Validate(); err != nil {
		t.Fatalf("inclusive boundary dates and max cents should be valid: %v", err)
	}

	// Exact caps: 64 payments, 64 withholding snapshots, 100 documentRefIds.
	capped := planning.TaxYearPosition{TaxYear: 2026}
	for i := 0; i < planning.TaxYearPositionMaxEstimatedPayments; i++ {
		capped.EstimatedTaxPayments = append(capped.EstimatedTaxPayments, planning.EstimatedTaxPaymentRecord{
			ID:           fmt.Sprintf("pay-%02d", i),
			Jurisdiction: planning.TaxJurisdictionFederal,
			Quarter:      (i % 4) + 1,
			PaymentDate:  "2026-04-15",
			Amount:       planning.USDFromCents(100),
		})
	}
	for i := 0; i < planning.TaxYearPositionMaxWithholdingSnapshots; i++ {
		capped.WithholdingSnapshots = append(capped.WithholdingSnapshots, planning.TaxWithholdingSnapshot{
			ID:           fmt.Sprintf("wh-%02d", i),
			Source:       planning.TaxWithholdingSourceW2,
			Jurisdiction: planning.TaxJurisdictionFederal,
			AsOf:         "2026-06-30",
			TaxWithheld:  planning.USDFromCents(100),
		})
	}
	for i := 0; i < planning.TaxYearPositionMaxDocumentRefIDs; i++ {
		capped.DocumentRefIDs = append(capped.DocumentRefIDs, fmt.Sprintf("doc-%03d", i))
	}
	if err := capped.Validate(); err != nil {
		t.Fatalf("exact cap TaxYearPosition should be valid: %v", err)
	}
}

func TestTaxYearPositionValidationErrorsAndStrictJSON(t *testing.T) {
	t.Run("domain_validation_pointers", func(t *testing.T) {
		cases := []struct {
			name    string
			pos     planning.TaxYearPosition
			wantPtr string
		}{
			{
				name:    "taxYear_below_min",
				pos:     planning.TaxYearPosition{TaxYear: 1899},
				wantPtr: "/taxYear",
			},
			{
				name:    "taxYear_above_max",
				pos:     planning.TaxYearPosition{TaxYear: 2200},
				wantPtr: "/taxYear",
			},
			{
				name:    "invalid_filingStatus",
				pos:     planning.TaxYearPosition{TaxYear: 2026, FilingStatus: "widower"},
				wantPtr: "/filingStatus",
			},
			{
				name: "prior_unfiled_nonzero_totalTax",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
						ReturnFiled: false,
						TotalTax:    planning.USDFromCents(100),
						AGI:         planning.USDFromCents(0),
					},
				},
				wantPtr: "/priorYearSafeHarbor/totalTax",
			},
			{
				name: "prior_unfiled_nonzero_agi",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
						ReturnFiled: false,
						TotalTax:    planning.USDFromCents(0),
						AGI:         planning.USDFromCents(100),
					},
				},
				wantPtr: "/priorYearSafeHarbor/agi",
			},
			{
				name: "prior_negative_totalTax",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
						ReturnFiled: true,
						TotalTax:    planning.USDFromCents(-1),
						AGI:         planning.USDFromCents(0),
					},
				},
				wantPtr: "/priorYearSafeHarbor/totalTax",
			},
			{
				name: "carryforward_negative_st_loss",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					Carryforwards: &planning.TaxYearCarryforwards{
						ShortTermCapitalLoss: taxUSDPtr(-1),
					},
				},
				wantPtr: "/carryforwards/shortTermCapitalLoss",
			},
			{
				name: "payment_duplicate_id",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
						{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-15", Amount: planning.USDFromCents(100)},
						{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 2, PaymentDate: "2026-06-15", Amount: planning.USDFromCents(100)},
					},
				},
				wantPtr: "/estimatedTaxPayments/1/id",
			},
			{
				name: "payment_bad_slug",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
						{ID: "Bad Slug", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-15", Amount: planning.USDFromCents(100)},
					},
				},
				wantPtr: "/estimatedTaxPayments/0/id",
			},
			{
				name: "payment_federal_with_stateCode",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
						{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, StateCode: "CA", Quarter: 1, PaymentDate: "2026-04-15", Amount: planning.USDFromCents(100)},
					},
				},
				wantPtr: "/estimatedTaxPayments/0/stateCode",
			},
			{
				name: "payment_state_missing_stateCode",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
						{ID: "q1", Jurisdiction: planning.TaxJurisdictionState, Quarter: 1, PaymentDate: "2026-04-15", Amount: planning.USDFromCents(100)},
					},
				},
				wantPtr: "/estimatedTaxPayments/0/stateCode",
			},
			{
				name: "payment_state_invalid_stateCode",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
						{ID: "q1", Jurisdiction: planning.TaxJurisdictionState, StateCode: "XX", Quarter: 1, PaymentDate: "2026-04-15", Amount: planning.USDFromCents(100)},
					},
				},
				wantPtr: "/estimatedTaxPayments/0/stateCode",
			},
			{
				name: "payment_invalid_quarter",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
						{ID: "q5", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 5, PaymentDate: "2026-04-15", Amount: planning.USDFromCents(100)},
					},
				},
				wantPtr: "/estimatedTaxPayments/0/quarter",
			},
			{
				name: "payment_date_before_window",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
						{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2025-12-31", Amount: planning.USDFromCents(100)},
					},
				},
				wantPtr: "/estimatedTaxPayments/0/paymentDate",
			},
			{
				name: "payment_date_after_window",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
						{ID: "q4", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 4, PaymentDate: "2027-05-01", Amount: planning.USDFromCents(100)},
					},
				},
				wantPtr: "/estimatedTaxPayments/0/paymentDate",
			},
			{
				name: "payment_zero_amount",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
						{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-15", Amount: planning.USDFromCents(0)},
					},
				},
				wantPtr: "/estimatedTaxPayments/0/amount",
			},
			{
				name: "payment_fitid_too_long",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
						{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-15", Amount: planning.USDFromCents(100), BankPostingFITID: strings.Repeat("f", 129)},
					},
				},
				wantPtr: "/estimatedTaxPayments/0/bankPostingFitid",
			},
			{
				name: "payment_notes_too_long",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
						{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-15", Amount: planning.USDFromCents(100), Notes: strings.Repeat("n", 513)},
					},
				},
				wantPtr: "/estimatedTaxPayments/0/notes",
			},
			{
				name: "withholding_invalid_source",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
						{ID: "w1", Source: "1040", Jurisdiction: planning.TaxJurisdictionFederal, AsOf: "2026-06-30", TaxWithheld: planning.USDFromCents(100)},
					},
				},
				wantPtr: "/withholdingSnapshots/0/source",
			},
			{
				name: "withholding_asof_after_window",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
						{ID: "w1", Source: planning.TaxWithholdingSourceW2, Jurisdiction: planning.TaxJurisdictionFederal, AsOf: "2028-01-01", TaxWithheld: planning.USDFromCents(100)},
					},
				},
				wantPtr: "/withholdingSnapshots/0/asOf",
			},
			{
				name: "withholding_addl_medicare_on_state_w2",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
						{ID: "w1", Source: planning.TaxWithholdingSourceW2, Jurisdiction: planning.TaxJurisdictionState, StateCode: "CA", AsOf: "2026-06-30", TaxWithheld: planning.USDFromCents(100), AdditionalMedicareWithheld: taxUSDPtr(50)},
					},
				},
				wantPtr: "/withholdingSnapshots/0/additionalMedicareWithheld",
			},
			{
				name: "withholding_addl_medicare_on_federal_1099",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
						{ID: "w1", Source: planning.TaxWithholdingSource1099NEC, Jurisdiction: planning.TaxJurisdictionFederal, AsOf: "2026-06-30", TaxWithheld: planning.USDFromCents(100), AdditionalMedicareWithheld: taxUSDPtr(0)},
					},
				},
				wantPtr: "/withholdingSnapshots/0/additionalMedicareWithheld",
			},
			{
				name: "withholding_negative_grossIncome",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
						{ID: "w1", Source: planning.TaxWithholdingSourceW2, Jurisdiction: planning.TaxJurisdictionFederal, AsOf: "2026-06-30", GrossIncome: taxUSDPtr(-1), TaxWithheld: planning.USDFromCents(0)},
					},
				},
				wantPtr: "/withholdingSnapshots/0/grossIncome",
			},
			{
				name: "withholding_earner_too_long",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
						{ID: "w1", Source: planning.TaxWithholdingSourceW2, Jurisdiction: planning.TaxJurisdictionFederal, AsOf: "2026-06-30", TaxWithheld: planning.USDFromCents(0), EarnerID: strings.Repeat("e", 65)},
					},
				},
				wantPtr: "/withholdingSnapshots/0/earnerId",
			},
			{
				name: "deductions_negative_credit",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					DeductionsAndCredits: &planning.TaxYearDeductionsAndCredits{
						RefundableTaxCredits: taxUSDPtr(-1),
					},
				},
				wantPtr: "/deductionsAndCredits/refundableTaxCredits",
			},
			{
				name: "estimatedCurrentYearFederalTax_above_max",
				pos: planning.TaxYearPosition{
					TaxYear:                        2026,
					EstimatedCurrentYearFederalTax: taxUSDPtr(planning.TaxYearPositionMaxAmountCents + 1),
				},
				wantPtr: "/estimatedCurrentYearFederalTax",
			},
			{
				name: "duplicate_documentRefId",
				pos: planning.TaxYearPosition{
					TaxYear:        2026,
					DocumentRefIDs: []string{"doc-a", "doc-a"},
				},
				wantPtr: "/documentRefIds/1",
			},
			{
				name: "notes_too_long",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					Notes:   strings.Repeat("x", 2049),
				},
				wantPtr: "/notes",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assertTaxInvalidPointer(t, tc.pos.Validate(), tc.wantPtr)
			})
		}

		// Cap overflow checks: 65 payments, 65 withholdings, 101 documentRefIds.
		overPay := planning.TaxYearPosition{TaxYear: 2026}
		for i := 0; i <= planning.TaxYearPositionMaxEstimatedPayments; i++ {
			overPay.EstimatedTaxPayments = append(overPay.EstimatedTaxPayments, planning.EstimatedTaxPaymentRecord{
				ID: fmt.Sprintf("p-%02d", i), Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-15", Amount: planning.USDFromCents(100),
			})
		}
		assertTaxInvalidPointer(t, overPay.Validate(), "/estimatedTaxPayments")

		overSnap := planning.TaxYearPosition{TaxYear: 2026}
		for i := 0; i <= planning.TaxYearPositionMaxWithholdingSnapshots; i++ {
			overSnap.WithholdingSnapshots = append(overSnap.WithholdingSnapshots, planning.TaxWithholdingSnapshot{
				ID: fmt.Sprintf("w-%02d", i), Source: planning.TaxWithholdingSourceW2, Jurisdiction: planning.TaxJurisdictionFederal, AsOf: "2026-06-30", TaxWithheld: planning.USDFromCents(100),
			})
		}
		assertTaxInvalidPointer(t, overSnap.Validate(), "/withholdingSnapshots")

		overDocs := planning.TaxYearPosition{TaxYear: 2026}
		for i := 0; i <= planning.TaxYearPositionMaxDocumentRefIDs; i++ {
			overDocs.DocumentRefIDs = append(overDocs.DocumentRefIDs, fmt.Sprintf("doc-%03d", i))
		}
		assertTaxInvalidPointer(t, overDocs.Validate(), "/documentRefIds")
	})

	t.Run("secret_material_screening_never_echoes_secret", func(t *testing.T) {
		bip39 := "abandon ability able about above absent absorb abstract absurd abuse access accident"
		pem := "-----BEGIN PRIVATE KEY-----"
		hexKey := "0x0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

		secretCases := []struct {
			name    string
			pos     planning.TaxYearPosition
			wantPtr string
			secret  string
		}{
			{
				name:    "top_level_notes_bip39",
				pos:     planning.TaxYearPosition{TaxYear: 2026, Notes: "Backup: " + bip39},
				wantPtr: "/notes",
				secret:  bip39,
			},
			{
				name: "payment_notes_pem",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
						{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-15", Amount: planning.USDFromCents(100), Notes: pem},
					},
				},
				wantPtr: "/estimatedTaxPayments/0/notes",
				secret:  pem,
			},
			{
				name: "payment_fitid_hex256",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
						{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-15", Amount: planning.USDFromCents(100), BankPostingFITID: hexKey},
					},
				},
				wantPtr: "/estimatedTaxPayments/0/bankPostingFitid",
				secret:  hexKey,
			},
			{
				name: "withholding_earner_label",
				pos: planning.TaxYearPosition{
					TaxYear: 2026,
					WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
						{ID: "w1", Source: planning.TaxWithholdingSourceW2, Jurisdiction: planning.TaxJurisdictionFederal, AsOf: "2026-06-30", TaxWithheld: planning.USDFromCents(100), EarnerID: "mnemonic: secret-words"},
					},
				},
				wantPtr: "/withholdingSnapshots/0/earnerId",
				secret:  "secret-words",
			},
		}
		for _, tc := range secretCases {
			t.Run(tc.name, func(t *testing.T) {
				err := tc.pos.Validate()
				assertTaxInvalidPointer(t, err, tc.wantPtr)
				if strings.Contains(err.Error(), tc.secret) {
					t.Fatalf("error echoed rejected secret material: %v", err)
				}
			})
		}
	})

	t.Run("strict_json_decoding", func(t *testing.T) {
		jsonCases := []struct {
			name    string
			raw     string
			target  func() any
			wantPtr string
		}{
			{
				name:    "unknown_field_on_position",
				raw:     `{"taxYear":2026,"extra":1}`,
				target:  func() any { return &planning.TaxYearPosition{} },
				wantPtr: "/extra",
			},
			{
				name:    "duplicate_key_on_position",
				raw:     `{"taxYear":2026,"taxYear":2026}`,
				target:  func() any { return &planning.TaxYearPosition{} },
				wantPtr: "/taxYear",
			},
			{
				name:    "null_optional_field",
				raw:     `{"taxYear":2026,"filingStatus":null}`,
				target:  func() any { return &planning.TaxYearPosition{} },
				wantPtr: "/filingStatus",
			},
			{
				name:    "blank_filingStatus",
				raw:     `{"taxYear":2026,"filingStatus":"   "}`,
				target:  func() any { return &planning.TaxYearPosition{} },
				wantPtr: "/filingStatus",
			},
			{
				name:    "null_documentRefIds_entry",
				raw:     `{"taxYear":2026,"documentRefIds":["doc-1",null]}`,
				target:  func() any { return &planning.TaxYearPosition{} },
				wantPtr: "/documentRefIds/1",
			},
			{
				name:    "missing_required_prior_totalTax",
				raw:     `{"taxYear":2026,"priorYearSafeHarbor":{"returnFiled":true,"agi":{"currency":"USD","amount":"100.00"}}}`,
				target:  func() any { return &planning.TaxYearPosition{} },
				wantPtr: "/priorYearSafeHarbor/totalTax",
			},
			{
				name:    "list_explicit_zero_fromTaxYear",
				raw:     `{"fromTaxYear":0}`,
				target:  func() any { return &planning.ListTaxYearPositionsRequest{} },
				wantPtr: "/fromTaxYear",
			},
			{
				name:    "list_null_throughTaxYear",
				raw:     `{"throughTaxYear":null}`,
				target:  func() any { return &planning.ListTaxYearPositionsRequest{} },
				wantPtr: "/throughTaxYear",
			},
			{
				name:    "archive_missing_expectedRevision",
				raw:     `{"taxYear":2026,"effectiveAt":"2026-06-30"}`,
				target:  func() any { return &planning.ArchiveTaxYearPositionRequest{} },
				wantPtr: "/expectedRevision",
			},
		}
		for _, tc := range jsonCases {
			t.Run(tc.name, func(t *testing.T) {
				err := json.Unmarshal([]byte(tc.raw), tc.target())
				assertTaxInvalidPointer(t, err, tc.wantPtr)
			})
		}

		// List bounds ordering check: fromTaxYear > throughTaxYear rejected at /throughTaxYear.
		badRange := planning.ListTaxYearPositionsRequest{FromTaxYear: 2027, ThroughTaxYear: 2026}
		assertTaxInvalidPointer(t, badRange.Validate(), "/throughTaxYear")
	})
}

func TestTaxYearPositionCRUDLifecycleAndDocumentLinkVerification(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, st := openTaxYearPositionTestHousehold(t, backend)

			// 1. Empty list returns non-nil [] (JSON "[]", never "null").
			empty, err := h.ListTaxYearPositions(ctx, planning.ListTaxYearPositionsRequest{})
			if err != nil || empty == nil || len(empty) != 0 {
				t.Fatalf("empty ListTaxYearPositions = (%#v, %v)", empty, err)
			}
			if raw, err := json.Marshal(empty); err != nil || string(raw) != "[]" {
				t.Fatalf("empty ListTaxYearPositions JSON = %q (%v)", string(raw), err)
			}

			// Missing Get returns ErrNotFound.
			if _, err := h.GetTaxYearPosition(ctx, planning.GetTaxYearPositionRequest{TaxYear: 2026}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("missing GetTaxYearPosition err = %v, want ErrNotFound", err)
			}

			// Seed active supporting DocumentRefs (including DocumentRef/v1.1 kinds k1, 1099, estimated_tax_receipt).
			seedTaxYearDocument(t, h, "doc-1040-2025", planning.DocumentKind1040, 2025)
			seedTaxYearDocument(t, h, "doc-est-fed-q1", planning.DocumentKindEstimatedTaxReceipt, 2026)
			seedTaxYearDocument(t, h, "doc-est-fed-q2", planning.DocumentKindEstimatedTaxReceipt, 2026)
			seedTaxYearDocument(t, h, "doc-est-ca-q2", planning.DocumentKindEstimatedTaxReceipt, 2026)
			seedTaxYearDocument(t, h, "doc-paystub-2026-06", planning.DocumentKindPaystub, 2026)
			seedTaxYearDocument(t, h, "doc-1099-div-2026", planning.DocumentKind1099, 2026)
			k1Doc := seedTaxYearDocument(t, h, "doc-k1-2026", planning.DocumentKindK1, 2026)

			// 2. Verify active DocumentRef enforcement across ALL 5 reference sites (before sorting, preserving caller indices!).
			missingRefCases := []struct {
				name    string
				mutate  func(*planning.TaxYearPosition)
				wantPtr string
			}{
				{
					name: "priorYearSafeHarbor_sourceDocumentRefId",
					mutate: func(p *planning.TaxYearPosition) {
						p.PriorYearSafeHarbor.SourceDocumentRefID = "doc-missing"
					},
					wantPtr: "/payload/priorYearSafeHarbor/sourceDocumentRefId",
				},
				{
					name: "carryforwards_sourceDocumentRefId",
					mutate: func(p *planning.TaxYearPosition) {
						p.Carryforwards.SourceDocumentRefID = "doc-missing"
					},
					wantPtr: "/payload/carryforwards/sourceDocumentRefId",
				},
				{
					name: "estimatedTaxPayments_caller_index_before_sort",
					mutate: func(p *planning.TaxYearPosition) {
						// Index 0 ("ca-q2") sorts to index 2 canonically, but error must report caller index 0!
						p.EstimatedTaxPayments[0].DocumentRefID = "doc-missing"
					},
					wantPtr: "/payload/estimatedTaxPayments/0/documentRefId",
				},
				{
					name: "withholdingSnapshots_caller_index_before_sort",
					mutate: func(p *planning.TaxYearPosition) {
						// Index 0 ("w2-fed-q2") sorts to index 1 canonically, but error must report caller index 0!
						p.WithholdingSnapshots[0].DocumentRefID = "doc-missing"
					},
					wantPtr: "/payload/withholdingSnapshots/0/documentRefId",
				},
				{
					name: "documentRefIds_caller_index_before_sort",
					mutate: func(p *planning.TaxYearPosition) {
						// Index 0 ("doc-k1-2026") sorts after "doc-1040-2025", error must report caller index 0!
						p.DocumentRefIDs[0] = "doc-missing"
					},
					wantPtr: "/payload/documentRefIds/0",
				},
			}
			for _, tc := range missingRefCases {
				t.Run("missing_doc_"+tc.name, func(t *testing.T) {
					bad := validTaxYearPosition2026()
					tc.mutate(&bad)
					_, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
						Payload:     bad,
						EffectiveAt: "2026-06-30",
					})
					assertTaxInvalidPointer(t, err, tc.wantPtr)
				})
			}
			if n := countCollectionRows(t, st, "v1/taxyearpositionrev", "2026"); n != 0 {
				t.Fatalf("failed creates appended %d revisions, want 0", n)
			}

			// 3. Create 2026 position (rev 1).
			pos2026 := validTaxYearPosition2026()
			rev1, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
				Payload:       pos2026,
				EffectiveAt:   "2026-06-30",
				ActorEntityID: "alex",
				SourceDocID:   "doc-1040-2025",
				ProposalID:    "prop-tax-2026",
			})
			if err != nil {
				t.Fatalf("SaveTaxYearPosition(2026) rev1: %v", err)
			}
			if rev1.SchemaVersion != 1 || rev1.Revision != "1" || rev1.Status != planning.EnvelopeStatusActive ||
				rev1.EffectiveAt != "2026-06-30" || rev1.RecordedAt == "" ||
				rev1.ActorEntityID != "alex" || rev1.SourceDocID != "doc-1040-2025" || rev1.ProposalID != "prop-tax-2026" {
				t.Fatalf("unexpected rev1 envelope: %+v", rev1)
			}

			got1, err := h.GetTaxYearPosition(ctx, planning.GetTaxYearPositionRequest{TaxYear: 2026})
			if err != nil || !reflect.DeepEqual(got1, rev1) {
				t.Fatalf("GetTaxYearPosition(2026) = (%+v, %v), want %+v", got1, err, rev1)
			}

			// Duplicate create without expectedRevision -> ErrAlreadyExists with 0 revisions appended.
			if _, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
				Payload:     pos2026,
				EffectiveAt: "2026-06-30",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
			}
			if n := countCollectionRows(t, st, "v1/taxyearpositionrev", "2026"); n != 1 {
				t.Fatalf("duplicate create appended revisions: got %d, want 1", n)
			}

			// Stale expectedRevision -> ErrRevisionConflict with 0 revisions appended.
			if _, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
				Payload:          pos2026,
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "99",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale replace err = %v, want ErrRevisionConflict", err)
			}

			// Guarded idempotent no-op returns rev 1 unchanged with 0 revisions appended.
			noopEnv, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
				Payload:          pos2026,
				EffectiveAt:      "2026-06-30",
				ExpectedRevision: rev1.Revision,
				ActorEntityID:    "alex",
				SourceDocID:      "doc-1040-2025",
				ProposalID:       "prop-tax-2026",
			})
			if err != nil || !reflect.DeepEqual(noopEnv, rev1) {
				t.Fatalf("idempotent no-op = (%+v, %v), want %+v", noopEnv, err, rev1)
			}
			if n := countCollectionRows(t, st, "v1/taxyearpositionrev", "2026"); n != 1 {
				t.Fatalf("idempotent no-op appended revisions: got %d, want 1", n)
			}

			// Changing CharitableDeduction from nil (unknown) to $0.00 (known zero) MUST trigger rev 2!
			pos2026v2 := rev1.Payload
			cfCopy := *pos2026v2.Carryforwards
			cfCopy.CharitableDeduction = taxUSDPtr(0)
			pos2026v2.Carryforwards = &cfCopy
			rev2, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
				Payload:          pos2026v2,
				EffectiveAt:      "2026-07-15",
				ExpectedRevision: rev1.Revision,
			})
			if err != nil {
				t.Fatalf("SaveTaxYearPosition(2026) rev2: %v", err)
			}
			if rev2.Revision != "2" || rev2.Payload.Carryforwards.CharitableDeduction == nil || rev2.Payload.Carryforwards.CharitableDeduction.Cents() != 0 {
				t.Fatalf("unexpected rev2 after nil -> $0.00 change: %+v", rev2)
			}

			// Archiving a referenced DocumentRef causes subsequent saves referencing it to fail closed.
			if _, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
				ID:               "doc-k1-2026",
				EffectiveAt:      "2026-07-16",
				ExpectedRevision: k1Doc.Revision,
			}); err != nil {
				t.Fatalf("ArchiveDocumentRef(doc-k1-2026): %v", err)
			}
			posWithArchivedDoc := rev2.Payload
			posWithArchivedDoc.Notes = "Attempt save with archived doc-k1-2026"
			_, err = h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
				Payload:          posWithArchivedDoc,
				EffectiveAt:      "2026-07-17",
				ExpectedRevision: rev2.Revision,
			})
			assertTaxInvalidPointer(t, err, "/payload/documentRefIds/1")

			// 4. Create additional years (2024, 2027, 2025) out of order and verify ascending sort + bounds.
			for _, yr := range []int{2027, 2024, 2025} {
				if _, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
					Payload:     planning.TaxYearPosition{TaxYear: yr},
					EffectiveAt: fmt.Sprintf("%04d-12-31", yr),
				}); err != nil {
					t.Fatalf("SaveTaxYearPosition(%d): %v", yr, err)
				}
			}

			allPos, err := h.ListTaxYearPositions(ctx, planning.ListTaxYearPositionsRequest{})
			if err != nil {
				t.Fatalf("ListTaxYearPositions all: %v", err)
			}
			gotYears := make([]int, len(allPos))
			for i, e := range allPos {
				gotYears[i] = e.Payload.TaxYear
			}
			if !reflect.DeepEqual(gotYears, []int{2024, 2025, 2026, 2027}) {
				t.Fatalf("ListTaxYearPositions order = %v, want [2024 2025 2026 2027]", gotYears)
			}

			from2025, err := h.ListTaxYearPositions(ctx, planning.ListTaxYearPositionsRequest{FromTaxYear: 2025})
			if err != nil || len(from2025) != 3 || from2025[0].Payload.TaxYear != 2025 || from2025[2].Payload.TaxYear != 2027 {
				t.Fatalf("ListTaxYearPositions from=2025 = (%d, %v)", len(from2025), err)
			}
			through2025, err := h.ListTaxYearPositions(ctx, planning.ListTaxYearPositionsRequest{ThroughTaxYear: 2025})
			if err != nil || len(through2025) != 2 || through2025[0].Payload.TaxYear != 2024 || through2025[1].Payload.TaxYear != 2025 {
				t.Fatalf("ListTaxYearPositions through=2025 = (%d, %v)", len(through2025), err)
			}
			bounded, err := h.ListTaxYearPositions(ctx, planning.ListTaxYearPositionsRequest{FromTaxYear: 2025, ThroughTaxYear: 2026})
			if err != nil || len(bounded) != 2 || bounded[0].Payload.TaxYear != 2025 || bounded[1].Payload.TaxYear != 2026 {
				t.Fatalf("ListTaxYearPositions 2025..2026 = (%d, %v)", len(bounded), err)
			}

			// 5. Archive 2026 with stale revision -> ErrRevisionConflict, then correct revision -> rev 3 tombstoned.
			if _, err := h.ArchiveTaxYearPosition(ctx, planning.ArchiveTaxYearPositionRequest{
				TaxYear:          2026,
				EffectiveAt:      "2026-08-01",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale archive err = %v, want ErrRevisionConflict", err)
			}

			archEnv, err := h.ArchiveTaxYearPosition(ctx, planning.ArchiveTaxYearPositionRequest{
				TaxYear:          2026,
				EffectiveAt:      "2026-08-01",
				ExpectedRevision: rev2.Revision,
				ActorEntityID:    "alex",
			})
			if err != nil {
				t.Fatalf("ArchiveTaxYearPosition(2026): %v", err)
			}
			if archEnv.Revision != "3" || archEnv.Status != planning.EnvelopeStatusTombstoned {
				t.Fatalf("unexpected archive envelope: %+v", archEnv)
			}
			if _, err := h.GetTaxYearPosition(ctx, planning.GetTaxYearPositionRequest{TaxYear: 2026}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetTaxYearPosition after archive = %v, want ErrNotFound", err)
			}
			if _, err := h.ArchiveTaxYearPosition(ctx, planning.ArchiveTaxYearPositionRequest{
				TaxYear:          2026,
				EffectiveAt:      "2026-08-02",
				ExpectedRevision: "3",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("second archive err = %v, want ErrNotFound", err)
			}

			afterArch, err := h.ListTaxYearPositions(ctx, planning.ListTaxYearPositionsRequest{})
			if err != nil || len(afterArch) != 3 {
				t.Fatalf("ListTaxYearPositions after archive = (%d, %v), want 3", len(afterArch), err)
			}

			// 6. Recreating archived natural-key taxYear continues monotonic C0 revision history (rev 4).
			if _, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
				Payload:          planning.TaxYearPosition{TaxYear: 2026, FilingStatus: planning.TaxYearFilingStatusSingle},
				EffectiveAt:      "2026-08-03",
				ExpectedRevision: "2", // stale tombstone rev
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("recreate with stale revision err = %v, want ErrRevisionConflict", err)
			}

			rev4, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
				Payload:          planning.TaxYearPosition{TaxYear: 2026, FilingStatus: planning.TaxYearFilingStatusSingle},
				EffectiveAt:      "2026-08-03",
				ExpectedRevision: archEnv.Revision,
			})
			if err != nil {
				t.Fatalf("recreate archived 2026 position: %v", err)
			}
			if rev4.Revision != "4" || rev4.Status != planning.EnvelopeStatusActive || rev4.Payload.FilingStatus != planning.TaxYearFilingStatusSingle {
				t.Fatalf("unexpected recreated rev4 envelope: %+v", rev4)
			}
			if n := countCollectionRows(t, st, "v1/taxyearpositionrev", "2026"); n != 4 {
				t.Fatalf("expected 4 immutable revisions for 2026, got %d", n)
			}

			// 7. VerifyReader confirms full storage integrity with zero issues!
			if err := st.View(ctx, func(r household.Reader) error {
				_, issues, verifyErr := storage.VerifyReader(r, storage.Version)
				if verifyErr != nil {
					return verifyErr
				}
				if len(issues) != 0 {
					return fmt.Errorf("VerifyReader reported %d issues: %+v", len(issues), issues)
				}
				return nil
			}); err != nil {
				t.Fatalf("VerifyReader failed after TaxYearPosition CRUD: %v", err)
			}
		})
	}
}

func TestTaxYearPositionFutureSchemaVersionFailsClosed(t *testing.T) {
	ctx := t.Context()
	h, st := openTaxYearPositionTestHousehold(t, "memory")

	futureEnvJSON := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"2026-06-30","recordedAt":"2026-06-30T00:00:00Z","payload":{"taxYear":2026}}`
	rawRec, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnvJSON})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(ctx, func(w household.Writer) error {
		return w.Put(storage.K("taxyearposition", "2026"), rawRec)
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := h.GetTaxYearPosition(ctx, planning.GetTaxYearPositionRequest{TaxYear: 2026}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("GetTaxYearPosition future schema = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.ListTaxYearPositions(ctx, planning.ListTaxYearPositionsRequest{}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("ListTaxYearPositions future schema = %v, want ErrUnsupportedSchemaVersion", err)
	}
}
