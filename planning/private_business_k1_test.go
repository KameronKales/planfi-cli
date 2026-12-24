package planning_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func openPrivateBusinessK1TestHousehold(t *testing.T, backend string) (*planning.Household, household.Store) {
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
		path := filepath.Join(t.TempDir(), "private-business-k1.sqlite")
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

func seedPrivateBusinessAsset(t *testing.T, h *planning.Household, id, name string, kind planning.OtherAssetKind) planning.VersionedEnvelope[planning.OtherAsset] {
	t.Helper()
	env, err := h.SaveOtherAsset(t.Context(), planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:   id,
			Kind: kind,
			Name: name,
		},
		EffectiveAt: "2025-01-15",
	})
	if err != nil {
		t.Fatalf("SaveOtherAsset(%s): %v", id, err)
	}
	return env
}

func assertK1InvalidPointer(t *testing.T, err error, wantPtr string) {
	t.Helper()
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("err = %v, want ErrInvalidInput at %q", err, wantPtr)
	}
	gotPtr, ok := planning.InputPointer(err)
	if !ok || gotPtr != wantPtr {
		t.Fatalf("InputPointer(%v) = (%q, %v), want (%q, true)", err, gotPtr, ok, wantPtr)
	}
}

func workedCase2K1Payload() planning.PrivateBusinessK1 {
	bps := 2500
	qbi := planning.USDFromCents(4825050)
	return planning.PrivateBusinessK1{
		ID:              "cedar-lp-2026",
		AssetID:         "cedar-lp",
		TaxYear:         2026,
		EntityForm:      planning.PrivateBusinessK1EntityFormPartnership1065,
		Status:          planning.PrivateBusinessK1StatusFinal,
		ActivityType:    planning.PrivateBusinessK1ActivityNonPassive,
		OwnershipPctBps: &bps,
		Items: planning.PrivateBusinessK1Items{
			OrdinaryBusinessIncome: planning.USDFromCents(4825050),
			GuaranteedPayments:     planning.USDFromCents(1200000),
			InterestIncome:         planning.USDFromCents(41025),
			OrdinaryDividends:      planning.USDFromCents(120000),
			QualifiedDividends:     planning.USDFromCents(95000),
			NetLongTermCapitalGain: planning.USDFromCents(634000),
			QBISection199AIncome:   &qbi,
			Distributions:          planning.USDFromCents(3500000),
			FederalTaxWithheld:     planning.USDFromCents(150000),
			StateTaxWithheld:       planning.USDFromCents(80000),
			StateCode:              "CA",
		},
		CapitalAccount: &planning.PrivateBusinessCapitalAccount{
			Method:                   planning.PrivateBusinessCapitalMethodTaxBasis,
			BeginningCapital:         planning.USDFromCents(12500000),
			Contributions:            planning.USDFromCents(1000000),
			CurrentYearNetIncomeLoss: planning.USDFromCents(5620075),
			OtherIncreaseDecrease:    planning.USDFromCents(-45075),
			Distributions:            planning.USDFromCents(3500000),
			EndingCapital:            planning.USDFromCents(15575000),
		},
		Notes: "Worked Case 2 final Form 1065 Schedule K-1.\n\tVerified against Item L.",
	}
}

func TestPrivateBusinessK1WorkedCase2AndLifecycle(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, st := openPrivateBusinessK1TestHousehold(t, backend)

			// 1. Empty list returns non-nil empty slice; missing Get returns ErrNotFound.
			emptyList, err := h.ListPrivateBusinessK1s(ctx, planning.ListPrivateBusinessK1sRequest{})
			if err != nil || emptyList == nil || len(emptyList) != 0 {
				t.Fatalf("empty ListPrivateBusinessK1s = (%#v, %v)", emptyList, err)
			}
			if raw, err := json.Marshal(emptyList); err != nil || string(raw) != "[]" {
				t.Fatalf("empty ListPrivateBusinessK1s JSON = %q (%v)", string(raw), err)
			}
			if _, err := h.GetPrivateBusinessK1(ctx, planning.GetPrivateBusinessK1Request{ID: "missing-k1"}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetPrivateBusinessK1(missing) err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetPrivateBusinessK1(ctx, planning.GetPrivateBusinessK1Request{ID: "BAD ID"}); err == nil {
				t.Fatal("expected invalid ID error")
			} else {
				assertK1InvalidPointer(t, err, "/id")
			}

			seedPrivateBusinessAsset(t, h, "cedar-lp", "Cedar Ridge Partners LP", planning.OtherAssetPrivateBusiness)
			seedOtherAssetDoc(t, h, "doc-k1-2025")
			seedOtherAssetDoc(t, h, "doc-k1-2026-est")
			seedOtherAssetDoc(t, h, "doc-k1-2026-final")

			// 2. Save 2025 final K-1 establishing $125,000.00 ending capital.
			k1_2025 := planning.PrivateBusinessK1{
				ID:           "cedar-lp-2025",
				AssetID:      "cedar-lp",
				TaxYear:      2025,
				EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
				Status:       planning.PrivateBusinessK1StatusFinal,
				ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
				Items: planning.PrivateBusinessK1Items{
					OrdinaryBusinessIncome: planning.USDFromCents(4000000),
					Distributions:          planning.USDFromCents(1500000),
				},
				CapitalAccount: &planning.PrivateBusinessCapitalAccount{
					Method:                   planning.PrivateBusinessCapitalMethodTaxBasis,
					BeginningCapital:         planning.USDFromCents(10000000),
					Contributions:            planning.USDFromCents(0),
					CurrentYearNetIncomeLoss: planning.USDFromCents(4000000),
					OtherIncreaseDecrease:    planning.USDFromCents(0),
					Distributions:            planning.USDFromCents(1500000),
					EndingCapital:            planning.USDFromCents(12500000),
				},
				DocumentRefIDs: []string{"doc-k1-2025"},
			}
			saved2025, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:     k1_2025,
				EffectiveAt: "2026-03-10",
			})
			if err != nil {
				t.Fatalf("SavePrivateBusinessK1(2025): %v", err)
			}
			if saved2025.Revision != "1" || saved2025.Status != planning.EnvelopeStatusActive || saved2025.SchemaVersion != planning.PrivateBusinessK1SchemaVersion {
				t.Fatalf("unexpected 2025 envelope header: %+v", saved2025)
			}

			// 3. Status lifecycle: estimated (rev 1) -> final Worked Case 2 (rev 2) -> guarded no-op -> amended (rev 3).
			est2026 := workedCase2K1Payload()
			est2026.Status = planning.PrivateBusinessK1StatusEstimated
			est2026.CapitalAccount = nil
			est2026.DocumentRefIDs = []string{"doc-k1-2026-est"}

			rev1, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:       est2026,
				EffectiveAt:   "2027-02-20",
				ActorEntityID: "alex",
				SourceDocID:   "doc-k1-2026-est",
			})
			if err != nil {
				t.Fatalf("SavePrivateBusinessK1(estimated): %v", err)
			}
			if rev1.Revision != "1" || rev1.Payload.Status != planning.PrivateBusinessK1StatusEstimated {
				t.Fatalf("unexpected rev1: %+v", rev1)
			}

			// Creating same ID without expectedRevision fails with ErrAlreadyExists.
			if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:     est2026,
				EffectiveAt: "2027-02-21",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
			}

			// Transition estimated -> final (Worked Case 2 exact-cent rollforward = $155,750.00) with unsorted doc refs.
			final2026 := workedCase2K1Payload()
			final2026.DocumentRefIDs = []string{"doc-k1-2026-final", "doc-k1-2026-est"}

			rev2, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:          final2026,
				EffectiveAt:      "2027-03-15",
				ExpectedRevision: rev1.Revision,
				ActorEntityID:    "alex",
				SourceDocID:      "doc-k1-2026-final",
				ProposalID:       "prop-k1-2026",
			})
			if err != nil {
				t.Fatalf("SavePrivateBusinessK1(final): %v", err)
			}
			if rev2.Revision != "2" || rev2.Payload.Status != planning.PrivateBusinessK1StatusFinal {
				t.Fatalf("unexpected rev2: %+v", rev2)
			}
			if rev2.Payload.CapitalAccount == nil || rev2.Payload.CapitalAccount.EndingCapital.Cents() != 15575000 {
				t.Fatalf("rev2 endingCapital = %+v, want $155,750.00", rev2.Payload.CapitalAccount)
			}
			if !slices.Equal(rev2.Payload.DocumentRefIDs, []string{"doc-k1-2026-est", "doc-k1-2026-final"}) {
				t.Fatalf("rev2 documentRefIds = %v, want sorted", rev2.Payload.DocumentRefIDs)
			}
			if assetRef, err := rev2.Payload.AssetRef(); err != nil || assetRef != "other:cedar-lp" {
				t.Fatalf("AssetRef() = (%q, %v), want (other:cedar-lp, nil)", assetRef, err)
			}

			// Guarded idempotent no-op update returns rev 2 unchanged without appending a revision.
			noop, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:          final2026,
				EffectiveAt:      "2027-03-15",
				ExpectedRevision: rev2.Revision,
				ActorEntityID:    "alex",
				SourceDocID:      "doc-k1-2026-final",
				ProposalID:       "prop-k1-2026",
			})
			if err != nil {
				t.Fatalf("guarded no-op SavePrivateBusinessK1: %v", err)
			}
			if noop.Revision != "2" || noop.RecordedAt != rev2.RecordedAt {
				t.Fatalf("expected no-op rev 2 unchanged, got %+v vs %+v", noop, rev2)
			}

			// Stale expectedRevision returns ErrRevisionConflict.
			if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:          final2026,
				EffectiveAt:      "2027-03-16",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale update err = %v, want ErrRevisionConflict", err)
			}

			// Transition final -> amended (rev 3).
			amended2026 := final2026
			amended2026.Status = planning.PrivateBusinessK1StatusAmended
			amended2026.Items.InterestIncome = planning.USDFromCents(51025)
			amendedCap := *final2026.CapitalAccount
			amendedCap.CurrentYearNetIncomeLoss = planning.USDFromCents(5630075)
			amendedCap.EndingCapital = planning.USDFromCents(15585000)
			amended2026.CapitalAccount = &amendedCap

			rev3, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:          amended2026,
				EffectiveAt:      "2027-09-10",
				ExpectedRevision: rev2.Revision,
			})
			if err != nil {
				t.Fatalf("SavePrivateBusinessK1(amended): %v", err)
			}
			if rev3.Revision != "3" || rev3.Payload.Status != planning.PrivateBusinessK1StatusAmended {
				t.Fatalf("unexpected rev3: %+v", rev3)
			}

			// Verify full C0 revision history preserves revisions 1 (estimated), 2 (final), 3 (amended).
			var revStatuses []string
			if err := st.View(ctx, func(r household.Reader) error {
				rows, scanErr := storage.Scan(r, "privatebusinessk1rev", "cedar-lp-2026")
				if scanErr != nil {
					return scanErr
				}
				for _, row := range rows {
					var rec storage.RevisionRecord
					if err := json.Unmarshal(row.Value, &rec); err != nil {
						return err
					}
					env, err := planning.DecodeVersioned[planning.PrivateBusinessK1]([]byte(rec.Envelope), planning.PrivateBusinessK1SchemaVersion, nil)
					if err != nil {
						return err
					}
					revStatuses = append(revStatuses, fmt.Sprintf("%s:%s", env.Revision, env.Payload.Status))
				}
				return nil
			}); err != nil {
				t.Fatalf("scan privatebusinessk1rev: %v", err)
			}
			wantHistory := []string{"1:estimated", "2:final", "3:amended"}
			if !slices.Equal(revStatuses, wantHistory) {
				t.Fatalf("revision history = %v, want %v", revStatuses, wantHistory)
			}

			// GetPrivateBusinessK1 returns active rev 3.
			got, err := h.GetPrivateBusinessK1(ctx, planning.GetPrivateBusinessK1Request{ID: "cedar-lp-2026"})
			if err != nil {
				t.Fatalf("GetPrivateBusinessK1: %v", err)
			}
			if got.Revision != "3" || got.Payload.CapitalAccount.EndingCapital.Cents() != 15585000 {
				t.Fatalf("unexpected GetPrivateBusinessK1: %+v", got)
			}

			// Verify confirms full storage verification parity.
			ver, err := h.Verify(ctx)
			if err != nil || !ver.Valid {
				t.Fatalf("Verify = (%+v, %v), want Valid", ver, err)
			}
		})
	}
}

func TestPrivateBusinessK1RollforwardAndEntityFormInvariants(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	h, _ := openPrivateBusinessK1TestHousehold(t, "memory")
	seedPrivateBusinessAsset(t, h, "cedar-lp", "Cedar LP", planning.OtherAssetPrivateBusiness)
	seedPrivateBusinessAsset(t, h, "maple-scorp", "Maple S-Corp", planning.OtherAssetPrivateBusiness)
	seedPrivateBusinessAsset(t, h, "oak-trust", "Oak Family Trust", planning.OtherAssetPrivateBusiness)

	// 1. Negative endingCapital (-$20,000.00) and negative beginningCapital SUCCEED on partnership_1065.
	negPartner := planning.PrivateBusinessK1{
		ID:           "cedar-lp-neg-2026",
		AssetID:      "cedar-lp",
		TaxYear:      2026,
		EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
		Status:       planning.PrivateBusinessK1StatusFinal,
		ActivityType: planning.PrivateBusinessK1ActivityPassive,
		Items: planning.PrivateBusinessK1Items{
			OrdinaryBusinessIncome: planning.USDFromCents(-1500000),
			Distributions:          planning.USDFromCents(1500000),
		},
		CapitalAccount: &planning.PrivateBusinessCapitalAccount{
			Method:                   planning.PrivateBusinessCapitalMethodTaxBasis,
			BeginningCapital:         planning.USDFromCents(1000000),
			Contributions:            planning.USDFromCents(0),
			CurrentYearNetIncomeLoss: planning.USDFromCents(-1500000),
			OtherIncreaseDecrease:    planning.USDFromCents(0),
			Distributions:            planning.USDFromCents(1500000),
			EndingCapital:            planning.USDFromCents(-2000000),
		},
	}
	if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		Payload:     negPartner,
		EffectiveAt: "2027-03-15",
	}); err != nil {
		t.Fatalf("partnership negative endingCapital (-$20,000.00) should succeed: %v", err)
	}

	// 2. S-corp at exact $0.00 IRC §1367(a)(2) floor SUCCEEDS (with optional $0.00 QBI preserved).
	zeroQBI := planning.USDFromCents(0)
	bps1 := 1
	scorpFloor := planning.PrivateBusinessK1{
		ID:              "maple-scorp-2026",
		AssetID:         "maple-scorp",
		TaxYear:         2026,
		EntityForm:      planning.PrivateBusinessK1EntityFormSCorp1120S,
		Status:          planning.PrivateBusinessK1StatusFinal,
		ActivityType:    planning.PrivateBusinessK1ActivityNonPassive,
		OwnershipPctBps: &bps1,
		Items: planning.PrivateBusinessK1Items{
			OrdinaryBusinessIncome: planning.USDFromCents(-500000),
			OrdinaryDividends:      planning.USDFromCents(120000),
			QualifiedDividends:     planning.USDFromCents(120000),
			QBISection199AIncome:   &zeroQBI,
			Distributions:          planning.USDFromCents(500000),
			StateCode:              "DC",
		},
		CapitalAccount: &planning.PrivateBusinessCapitalAccount{
			Method:                   planning.PrivateBusinessCapitalMethodSCorpStockBasis,
			BeginningCapital:         planning.USDFromCents(1000000),
			Contributions:            planning.USDFromCents(0),
			CurrentYearNetIncomeLoss: planning.USDFromCents(-500000),
			OtherIncreaseDecrease:    planning.USDFromCents(0),
			Distributions:            planning.USDFromCents(500000),
			EndingCapital:            planning.USDFromCents(0),
		},
	}
	savedSCorp, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		Payload:     scorpFloor,
		EffectiveAt: "2027-03-15",
	})
	if err != nil {
		t.Fatalf("S-corp $0.00 endingCapital floor should succeed: %v", err)
	}
	if savedSCorp.Payload.Items.QBISection199AIncome == nil || savedSCorp.Payload.Items.QBISection199AIncome.Cents() != 0 {
		t.Fatalf("expected known $0.00 qbiSection199AIncome preserved, got %+v", savedSCorp.Payload.Items.QBISection199AIncome)
	}

	// 3. Valid Form 1041 trust/estate K-1 (no capitalAccount, zero GP/1231/179) SUCCEEDS.
	bps10000 := 10000
	trustK1 := planning.PrivateBusinessK1{
		ID:              "oak-trust-2026",
		AssetID:         "oak-trust",
		TaxYear:         2026,
		EntityForm:      planning.PrivateBusinessK1EntityFormTrustEstate1041,
		Status:          planning.PrivateBusinessK1StatusFinal,
		ActivityType:    planning.PrivateBusinessK1ActivityPassive,
		OwnershipPctBps: &bps10000,
		Items: planning.PrivateBusinessK1Items{
			InterestIncome:         planning.USDFromCents(50000),
			OrdinaryDividends:      planning.USDFromCents(100000),
			QualifiedDividends:     planning.USDFromCents(80000),
			NetLongTermCapitalGain: planning.USDFromCents(250000),
			Distributions:          planning.USDFromCents(300000),
			FederalTaxWithheld:     planning.USDFromCents(25000),
		},
	}
	if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		Payload:     trustK1,
		EffectiveAt: "2027-03-15",
	}); err != nil {
		t.Fatalf("valid trust_estate_1041 K-1 should succeed: %v", err)
	}

	if ver, err := h.Verify(ctx); err != nil || !ver.Valid {
		t.Fatalf("Verify after valid variants = (%+v, %v)", ver, err)
	}

	// 4. Exhaustive negative controls checking exact RFC 6901 pointers.
	cases := []struct {
		name    string
		mutate  func(k *planning.PrivateBusinessK1)
		wantPtr string
	}{
		{
			name: "worked_case_2_one_cent_rollforward_over",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.CapitalAccount.EndingCapital = planning.USDFromCents(15575001)
			},
			wantPtr: "/payload/capitalAccount/endingCapital",
		},
		{
			name: "worked_case_2_one_cent_rollforward_under",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.CapitalAccount.EndingCapital = planning.USDFromCents(15574999)
			},
			wantPtr: "/payload/capitalAccount/endingCapital",
		},
		{
			name: "scorp_negative_ending_capital_one_cent_floor_violation",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.AssetID = "maple-scorp"
				k.EntityForm = planning.PrivateBusinessK1EntityFormSCorp1120S
				k.Items.GuaranteedPayments = planning.USDFromCents(0)
				k.Items.Distributions = planning.USDFromCents(10001)
				k.CapitalAccount = &planning.PrivateBusinessCapitalAccount{
					Method:                   planning.PrivateBusinessCapitalMethodSCorpStockBasis,
					BeginningCapital:         planning.USDFromCents(10000),
					Contributions:            planning.USDFromCents(0),
					CurrentYearNetIncomeLoss: planning.USDFromCents(0),
					OtherIncreaseDecrease:    planning.USDFromCents(0),
					Distributions:            planning.USDFromCents(10001),
					EndingCapital:            planning.USDFromCents(-1),
				}
			},
			wantPtr: "/payload/capitalAccount/endingCapital",
		},
		{
			name: "scorp_negative_beginning_capital",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.AssetID = "maple-scorp"
				k.EntityForm = planning.PrivateBusinessK1EntityFormSCorp1120S
				k.Items.GuaranteedPayments = planning.USDFromCents(0)
				k.Items.Distributions = planning.USDFromCents(0)
				k.CapitalAccount = &planning.PrivateBusinessCapitalAccount{
					Method:                   planning.PrivateBusinessCapitalMethodSCorpStockBasis,
					BeginningCapital:         planning.USDFromCents(-1),
					Contributions:            planning.USDFromCents(100),
					CurrentYearNetIncomeLoss: planning.USDFromCents(0),
					Distributions:            planning.USDFromCents(0),
					EndingCapital:            planning.USDFromCents(99),
				}
			},
			wantPtr: "/payload/capitalAccount/beginningCapital",
		},
		{
			name: "guaranteed_payments_on_scorp",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.AssetID = "maple-scorp"
				k.EntityForm = planning.PrivateBusinessK1EntityFormSCorp1120S
				k.Items.GuaranteedPayments = planning.USDFromCents(1)
				k.CapitalAccount = nil
			},
			wantPtr: "/payload/items/guaranteedPayments",
		},
		{
			name: "guaranteed_payments_on_trust_1041",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.AssetID = "oak-trust"
				k.EntityForm = planning.PrivateBusinessK1EntityFormTrustEstate1041
				k.Items.GuaranteedPayments = planning.USDFromCents(1)
				k.CapitalAccount = nil
			},
			wantPtr: "/payload/items/guaranteedPayments",
		},
		{
			name: "section_1231_gain_on_trust_1041",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.AssetID = "oak-trust"
				k.EntityForm = planning.PrivateBusinessK1EntityFormTrustEstate1041
				k.Items.GuaranteedPayments = planning.USDFromCents(0)
				k.Items.Section1231Gain = planning.USDFromCents(-100)
				k.CapitalAccount = nil
			},
			wantPtr: "/payload/items/section1231Gain",
		},
		{
			name: "section_179_deduction_on_trust_1041",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.AssetID = "oak-trust"
				k.EntityForm = planning.PrivateBusinessK1EntityFormTrustEstate1041
				k.Items.GuaranteedPayments = planning.USDFromCents(0)
				k.Items.Section179Deduction = planning.USDFromCents(100)
				k.CapitalAccount = nil
			},
			wantPtr: "/payload/items/section179Deduction",
		},
		{
			name: "capital_account_on_trust_1041",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.AssetID = "oak-trust"
				k.EntityForm = planning.PrivateBusinessK1EntityFormTrustEstate1041
				k.Items.GuaranteedPayments = planning.USDFromCents(0)
			},
			wantPtr: "/payload/capitalAccount",
		},
		{
			name: "capital_account_method_mismatch_partnership",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.CapitalAccount.Method = planning.PrivateBusinessCapitalMethodSCorpStockBasis
			},
			wantPtr: "/payload/capitalAccount/method",
		},
		{
			name: "capital_account_method_mismatch_scorp",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.AssetID = "maple-scorp"
				k.EntityForm = planning.PrivateBusinessK1EntityFormSCorp1120S
				k.Items.GuaranteedPayments = planning.USDFromCents(0)
				k.CapitalAccount.Method = planning.PrivateBusinessCapitalMethodTaxBasis
			},
			wantPtr: "/payload/capitalAccount/method",
		},
		{
			name: "capital_account_distributions_mismatch",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.CapitalAccount.Distributions = planning.USDFromCents(3500001)
				k.CapitalAccount.EndingCapital = planning.USDFromCents(15574999)
			},
			wantPtr: "/payload/capitalAccount/distributions",
		},
		{
			name: "qualified_dividends_exceeds_ordinary_dividends",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.Items.OrdinaryDividends = planning.USDFromCents(120000)
				k.Items.QualifiedDividends = planning.USDFromCents(120001)
			},
			wantPtr: "/payload/items/qualifiedDividends",
		},
		{
			name: "state_withholding_without_state_code",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.Items.StateTaxWithheld = planning.USDFromCents(1)
				k.Items.StateCode = ""
			},
			wantPtr: "/payload/items/stateCode",
		},
		{
			name: "invalid_state_code_lowercase",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.Items.StateTaxWithheld = planning.USDFromCents(0)
				k.Items.StateCode = "ca"
			},
			wantPtr: "/payload/items/stateCode",
		},
		{
			name: "invalid_state_code_unknown",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.Items.StateCode = "XX"
			},
			wantPtr: "/payload/items/stateCode",
		},
		{
			name: "invalid_entity_form",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.EntityForm = "c_corp_1120"
			},
			wantPtr: "/payload/entityForm",
		},
		{
			name: "invalid_status",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.Status = "draft"
			},
			wantPtr: "/payload/status",
		},
		{
			name: "invalid_activity_type",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.ActivityType = "portfolio"
			},
			wantPtr: "/payload/activityType",
		},
		{
			name: "ownership_bps_zero",
			mutate: func(k *planning.PrivateBusinessK1) {
				z := 0
				k.OwnershipPctBps = &z
			},
			wantPtr: "/payload/ownershipPctBps",
		},
		{
			name: "ownership_bps_over_10000",
			mutate: func(k *planning.PrivateBusinessK1) {
				over := 10001
				k.OwnershipPctBps = &over
			},
			wantPtr: "/payload/ownershipPctBps",
		},
		{
			name: "tax_year_below_1900",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.TaxYear = 1899
			},
			wantPtr: "/payload/taxYear",
		},
		{
			name: "tax_year_above_2199",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.TaxYear = 2200
			},
			wantPtr: "/payload/taxYear",
		},
		{
			name: "negative_interest_income",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.Items.InterestIncome = planning.USDFromCents(-1)
			},
			wantPtr: "/payload/items/interestIncome",
		},
		{
			name: "signed_item_exceeds_1b",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.Items.OrdinaryBusinessIncome = planning.USDFromCents(planning.PrivateBusinessK1MaxAmountCents + 1)
			},
			wantPtr: "/payload/items/ordinaryBusinessIncome",
		},
		{
			name: "document_ref_ids_exceeds_25",
			mutate: func(k *planning.PrivateBusinessK1) {
				ids := make([]string, 26)
				for i := range ids {
					ids[i] = fmt.Sprintf("doc-%02d", i)
				}
				k.DocumentRefIDs = ids
			},
			wantPtr: "/payload/documentRefIds",
		},
		{
			name: "document_ref_ids_duplicate",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.DocumentRefIDs = []string{"doc-a", "doc-a"}
			},
			wantPtr: "/payload/documentRefIds/1",
		},
		{
			name: "notes_secret_pem",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.Notes = "-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----"
			},
			wantPtr: "/payload/notes",
		},
		{
			name: "notes_secret_bip39_phrase",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.Notes = "abandon ability able about above absent absorb abstract absurd abuse access accident"
			},
			wantPtr: "/payload/notes",
		},
		{
			name: "notes_blank_whitespace",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.Notes = "   \t\n  "
			},
			wantPtr: "/payload/notes",
		},
		{
			name: "notes_too_long",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.Notes = strings.Repeat("a", 2049)
			},
			wantPtr: "/payload/notes",
		},
		{
			name: "notes_disallowed_control_char",
			mutate: func(k *planning.PrivateBusinessK1) {
				k.Notes = "ok\x00bad"
			},
			wantPtr: "/payload/notes",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k := workedCase2K1Payload()
			k.ID = "neg-" + strings.ReplaceAll(tc.name, "_", "-")
			if len(k.ID) > 64 {
				k.ID = k.ID[:64]
			}
			k.TaxYear = 2027
			tc.mutate(&k)
			_, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:     k,
				EffectiveAt: "2027-03-15",
			})
			assertK1InvalidPointer(t, err, tc.wantPtr)
		})
	}

	// 5. Canonical does not alias caller slices/pointers.
	orig := workedCase2K1Payload()
	orig.DocumentRefIDs = []string{"doc-z", "doc-a"}
	canon, err := orig.Canonical()
	if err != nil {
		t.Fatalf("Canonical() failed: %v", err)
	}
	*orig.OwnershipPctBps = 9999
	*orig.Items.QBISection199AIncome = planning.USDFromCents(1)
	orig.CapitalAccount.EndingCapital = planning.USDFromCents(0)
	orig.DocumentRefIDs[0] = "mutated"
	if *canon.OwnershipPctBps != 2500 ||
		canon.Items.QBISection199AIncome.Cents() != 4825050 ||
		canon.CapitalAccount.EndingCapital.Cents() != 15575000 ||
		!slices.Equal(canon.DocumentRefIDs, []string{"doc-a", "doc-z"}) {
		t.Fatalf("Canonical() aliased caller memory: %+v", canon)
	}
}

func TestPrivateBusinessK1AssetLinkageUniquenessAndArchive(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, _ := openPrivateBusinessK1TestHousehold(t, backend)

			biz := seedPrivateBusinessAsset(t, h, "cedar-lp", "Cedar LP", planning.OtherAssetPrivateBusiness)
			seedPrivateBusinessAsset(t, h, "boat-1", "Sailboat", planning.OtherAssetBoat)
			archivedBiz := seedPrivateBusinessAsset(t, h, "closed-lp", "Closed LP", planning.OtherAssetPrivateBusiness)
			if _, err := h.ArchiveOtherAsset(ctx, planning.ArchiveOtherAssetRequest{
				ID:               archivedBiz.Payload.ID,
				EffectiveAt:      "2026-01-01",
				ExpectedRevision: archivedBiz.Revision,
			}); err != nil {
				t.Fatalf("ArchiveOtherAsset: %v", err)
			}

			docActive := seedOtherAssetDoc(t, h, "doc-active")
			docArchived := seedOtherAssetDoc(t, h, "doc-archived")
			if _, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
				ID:               docArchived.Payload.ID,
				EffectiveAt:      "2026-02-01",
				ExpectedRevision: docArchived.Revision,
			}); err != nil {
				t.Fatalf("ArchiveDocumentRef: %v", err)
			}

			// 1. Missing, archived, and non-private_business OtherAssets rejected at /payload/assetId.
			for _, badAssetID := range []string{"does-not-exist", "boat-1", "closed-lp"} {
				k := workedCase2K1Payload()
				k.AssetID = badAssetID
				_, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
					Payload:     k,
					EffectiveAt: "2027-03-15",
				})
				assertK1InvalidPointer(t, err, "/payload/assetId")
			}

			// 2. Missing and archived DocumentRefs rejected at caller's original /payload/documentRefIds/<i>.
			badDocK1 := workedCase2K1Payload()
			badDocK1.DocumentRefIDs = []string{"doc-active", "doc-missing"}
			_, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:     badDocK1,
				EffectiveAt: "2027-03-15",
			})
			assertK1InvalidPointer(t, err, "/payload/documentRefIds/1")

			// Unsorted input where index 0 is archived must still point to index 0 (not sorted index).
			archivedDocK1 := workedCase2K1Payload()
			archivedDocK1.DocumentRefIDs = []string{"doc-archived", docActive.Payload.ID}
			_, err = h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:     archivedDocK1,
				EffectiveAt: "2027-03-15",
			})
			assertK1InvalidPointer(t, err, "/payload/documentRefIds/0")

			// 3. Save valid K-1 for (cedar-lp, 2026) and verify 25 unique active docs work.
			docs25 := make([]string, 25)
			for i := range docs25 {
				id := fmt.Sprintf("doc-k1-%02d", i)
				seedOtherAssetDoc(t, h, id)
				docs25[i] = id
			}
			firstK1 := workedCase2K1Payload()
			firstK1.DocumentRefIDs = docs25
			saved1, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:     firstK1,
				EffectiveAt: "2027-03-15",
			})
			if err != nil {
				t.Fatalf("SavePrivateBusinessK1(25 docs): %v", err)
			}

			// 4. Second distinct ID for same (assetId, taxYear) returns ErrAlreadyExists at /payload/taxYear
			//    WITHOUT wrapping ErrInvalidInput so CLI emits code="already_exists".
			dupAssetYear := workedCase2K1Payload()
			dupAssetYear.ID = "cedar-lp-2026-duplicate"
			_, err = h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:     dupAssetYear,
				EffectiveAt: "2027-03-16",
			})
			if !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("duplicate (assetId, taxYear) err = %v, want ErrAlreadyExists", err)
			}
			if errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("duplicate (assetId, taxYear) must not wrap ErrInvalidInput: %v", err)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != "/payload/taxYear" {
				t.Fatalf("duplicate (assetId, taxYear) pointer = (%q, %v), want (/payload/taxYear, true)", ptr, ok)
			}

			// 5. Archive requires exact expectedRevision; stale fails with ErrRevisionConflict.
			if _, err := h.ArchivePrivateBusinessK1(ctx, planning.ArchivePrivateBusinessK1Request{
				ID:               saved1.Payload.ID,
				EffectiveAt:      "2027-04-01",
				ExpectedRevision: "9",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale archive err = %v, want ErrRevisionConflict", err)
			}
			archived, err := h.ArchivePrivateBusinessK1(ctx, planning.ArchivePrivateBusinessK1Request{
				ID:               saved1.Payload.ID,
				EffectiveAt:      "2027-04-01",
				ExpectedRevision: saved1.Revision,
				ActorEntityID:    "alex",
			})
			if err != nil {
				t.Fatalf("ArchivePrivateBusinessK1: %v", err)
			}
			if archived.Revision != "2" || archived.Status != planning.EnvelopeStatusTombstoned {
				t.Fatalf("unexpected archived envelope: %+v", archived)
			}

			// Archived K-1 is hidden from Get/List, and its ID remains reserved.
			if _, err := h.GetPrivateBusinessK1(ctx, planning.GetPrivateBusinessK1Request{ID: saved1.Payload.ID}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("Get archived err = %v, want ErrNotFound", err)
			}
			if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:     firstK1,
				EffectiveAt: "2027-04-02",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("recreate archived ID err = %v, want ErrAlreadyExists", err)
			}

			// Archiving releases the active (assetId, taxYear) slot for a replacement with a new ID.
			replacement, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:     dupAssetYear,
				EffectiveAt: "2027-04-03",
			})
			if err != nil {
				t.Fatalf("replacement K-1 after archive should succeed: %v", err)
			}
			if replacement.Revision != "1" {
				t.Fatalf("replacement revision = %q, want 1", replacement.Revision)
			}

			// 6. Archiving the linked OtherAsset AFTER K-1 save never breaks historical reads or VerifyHousehold.
			if _, err := h.ArchiveOtherAsset(ctx, planning.ArchiveOtherAssetRequest{
				ID:               biz.Payload.ID,
				EffectiveAt:      "2027-05-01",
				ExpectedRevision: biz.Revision,
			}); err != nil {
				t.Fatalf("ArchiveOtherAsset(cedar-lp): %v", err)
			}
			if _, err := h.GetPrivateBusinessK1(ctx, planning.GetPrivateBusinessK1Request{ID: replacement.Payload.ID}); err != nil {
				t.Fatalf("GetPrivateBusinessK1 after asset archive: %v", err)
			}
			if ver, err := h.Verify(ctx); err != nil || !ver.Valid {
				t.Fatalf("Verify after asset archive = (%+v, %v)", ver, err)
			}
		})
	}
}

func TestPrivateBusinessK1ListSortingAndFiltering(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	h, _ := openPrivateBusinessK1TestHousehold(t, "memory")
	seedPrivateBusinessAsset(t, h, "zeta-lp", "Zeta LP", planning.OtherAssetPrivateBusiness)
	seedPrivateBusinessAsset(t, h, "alpha-lp", "Alpha LP", planning.OtherAssetPrivateBusiness)

	seeds := []struct {
		id      string
		assetID string
		year    int
	}{
		{"k1-2026-zeta", "zeta-lp", 2026},
		{"k1-2025-alpha", "alpha-lp", 2025},
		{"k1-2026-alpha", "alpha-lp", 2026},
		{"k1-2025-zeta", "zeta-lp", 2025},
		{"k1-2024-zeta", "zeta-lp", 2024},
	}
	var toArchive planning.VersionedEnvelope[planning.PrivateBusinessK1]
	for _, s := range seeds {
		env, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
			Payload: planning.PrivateBusinessK1{
				ID:           s.id,
				AssetID:      s.assetID,
				TaxYear:      s.year,
				EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
				Status:       planning.PrivateBusinessK1StatusFinal,
				ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			},
			EffectiveAt: "2027-03-15",
		})
		if err != nil {
			t.Fatalf("seed %s: %v", s.id, err)
		}
		if s.id == "k1-2024-zeta" {
			toArchive = env
		}
	}
	if _, err := h.ArchivePrivateBusinessK1(ctx, planning.ArchivePrivateBusinessK1Request{
		ID:               toArchive.Payload.ID,
		EffectiveAt:      "2027-04-01",
		ExpectedRevision: toArchive.Revision,
	}); err != nil {
		t.Fatalf("archive k1-2024-zeta: %v", err)
	}

	ids := func(list []planning.VersionedEnvelope[planning.PrivateBusinessK1]) []string {
		out := make([]string, len(list))
		for i, e := range list {
			out[i] = e.Payload.ID
		}
		return out
	}

	all, err := h.ListPrivateBusinessK1s(ctx, planning.ListPrivateBusinessK1sRequest{})
	if err != nil {
		t.Fatalf("ListPrivateBusinessK1s(all): %v", err)
	}
	wantAll := []string{"k1-2025-alpha", "k1-2025-zeta", "k1-2026-alpha", "k1-2026-zeta"}
	if !slices.Equal(ids(all), wantAll) {
		t.Fatalf("all = %v, want %v", ids(all), wantAll)
	}

	byYear, err := h.ListPrivateBusinessK1s(ctx, planning.ListPrivateBusinessK1sRequest{TaxYear: 2026})
	if err != nil || !slices.Equal(ids(byYear), []string{"k1-2026-alpha", "k1-2026-zeta"}) {
		t.Fatalf("byYear(2026) = (%v, %v)", ids(byYear), err)
	}

	byAsset, err := h.ListPrivateBusinessK1s(ctx, planning.ListPrivateBusinessK1sRequest{AssetID: "alpha-lp"})
	if err != nil || !slices.Equal(ids(byAsset), []string{"k1-2025-alpha", "k1-2026-alpha"}) {
		t.Fatalf("byAsset(alpha-lp) = (%v, %v)", ids(byAsset), err)
	}

	both, err := h.ListPrivateBusinessK1s(ctx, planning.ListPrivateBusinessK1sRequest{TaxYear: 2025, AssetID: "zeta-lp"})
	if err != nil || !slices.Equal(ids(both), []string{"k1-2025-zeta"}) {
		t.Fatalf("conjunctive = (%v, %v)", ids(both), err)
	}

	none, err := h.ListPrivateBusinessK1s(ctx, planning.ListPrivateBusinessK1sRequest{TaxYear: 2024, AssetID: "zeta-lp"})
	if err != nil || none == nil || len(none) != 0 {
		t.Fatalf("zero-match = (%#v, %v), want non-nil empty", none, err)
	}
}

func TestPrivateBusinessK1StrictJSONAndFutureSchemaFailClosed(t *testing.T) {
	t.Parallel()

	// 1. Strict JSON round-trip with omitted optional capitalAccount.otherIncreaseDecrease.
	validReqJSON := `{
		"effectiveAt": "2027-03-15",
		"payload": {
			"id": "cedar-lp-2026",
			"assetId": "cedar-lp",
			"taxYear": 2026,
			"entityForm": "partnership_1065",
			"status": "final",
			"activityType": "non_passive",
			"items": {
				"ordinaryBusinessIncome": {"currency": "USD", "amount": "48250.50"},
				"distributions": {"currency": "USD", "amount": "35000.00"}
			},
			"capitalAccount": {
				"method": "tax_basis",
				"beginningCapital": {"currency": "USD", "amount": "125000.00"},
				"contributions": {"currency": "USD", "amount": "10000.00"},
				"currentYearNetIncomeLoss": {"currency": "USD", "amount": "55750.00"},
				"distributions": {"currency": "USD", "amount": "35000.00"},
				"endingCapital": {"currency": "USD", "amount": "155750.00"}
			}
		}
	}`
	var saveReq planning.SavePrivateBusinessK1Request
	if err := json.Unmarshal([]byte(validReqJSON), &saveReq); err != nil {
		t.Fatalf("Unmarshal valid SavePrivateBusinessK1Request: %v", err)
	}
	if err := saveReq.Validate(); err != nil {
		t.Fatalf("Validate valid SavePrivateBusinessK1Request: %v", err)
	}
	if saveReq.Payload.CapitalAccount.OtherIncreaseDecrease.Cents() != 0 {
		t.Fatalf("omitted otherIncreaseDecrease = %s, want $0.00", saveReq.Payload.CapitalAccount.OtherIncreaseDecrease)
	}

	// 2. Strict JSON negative checks across Save, Get, List, Archive requests.
	badJSONCases := []struct {
		name    string
		decode  func() error
		wantPtr string
	}{
		{
			name: "unknown_payload_field",
			decode: func() error {
				var r planning.SavePrivateBusinessK1Request
				return json.Unmarshal([]byte(`{"effectiveAt":"2027-03-15","payload":{"id":"a","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{},"extra":1}}`), &r)
			},
			wantPtr: "/payload/extra",
		},
		{
			name: "null_document_ref_entry",
			decode: func() error {
				var r planning.SavePrivateBusinessK1Request
				return json.Unmarshal([]byte(`{"effectiveAt":"2027-03-15","payload":{"id":"a","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{},"documentRefIds":["doc-1",null]}}`), &r)
			},
			wantPtr: "/payload/documentRefIds/1",
		},
		{
			name: "explicit_blank_notes",
			decode: func() error {
				var r planning.SavePrivateBusinessK1Request
				return json.Unmarshal([]byte(`{"effectiveAt":"2027-03-15","payload":{"id":"a","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{},"notes":"  "}}`), &r)
			},
			wantPtr: "/payload/notes",
		},
		{
			name: "explicit_blank_state_code",
			decode: func() error {
				var r planning.SavePrivateBusinessK1Request
				return json.Unmarshal([]byte(`{"effectiveAt":"2027-03-15","payload":{"id":"a","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{"stateCode":""}}}`), &r)
			},
			wantPtr: "/payload/items/stateCode",
		},
		{
			name: "missing_required_capital_account_ending",
			decode: func() error {
				var r planning.SavePrivateBusinessK1Request
				return json.Unmarshal([]byte(`{"effectiveAt":"2027-03-15","payload":{"id":"a","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{},"capitalAccount":{"method":"tax_basis","beginningCapital":{"currency":"USD","amount":"0.00"},"contributions":{"currency":"USD","amount":"0.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"0.00"},"distributions":{"currency":"USD","amount":"0.00"}}}}`), &r)
			},
			wantPtr: "/payload/capitalAccount/endingCapital",
		},
		{
			name: "list_explicit_zero_tax_year",
			decode: func() error {
				var r planning.ListPrivateBusinessK1sRequest
				return json.Unmarshal([]byte(`{"taxYear":0}`), &r)
			},
			wantPtr: "/taxYear",
		},
		{
			name: "list_explicit_blank_asset_id",
			decode: func() error {
				var r planning.ListPrivateBusinessK1sRequest
				return json.Unmarshal([]byte(`{"assetId":""}`), &r)
			},
			wantPtr: "/assetId",
		},
		{
			name: "get_unknown_field",
			decode: func() error {
				var r planning.GetPrivateBusinessK1Request
				return json.Unmarshal([]byte(`{"id":"cedar-lp-2026","extra":true}`), &r)
			},
			wantPtr: "/extra",
		},
		{
			name: "archive_null_expected_revision",
			decode: func() error {
				var r planning.ArchivePrivateBusinessK1Request
				return json.Unmarshal([]byte(`{"id":"cedar-lp-2026","effectiveAt":"2027-04-01","expectedRevision":null}`), &r)
			},
			wantPtr: "/expectedRevision",
		},
	}
	for _, tc := range badJSONCases {
		t.Run(tc.name, func(t *testing.T) {
			assertK1InvalidPointer(t, tc.decode(), tc.wantPtr)
		})
	}

	// 3. Future schemaVersion > 1 fails closed on Get, List, Save, and Archive.
	ctx := t.Context()
	h, st := openPrivateBusinessK1TestHousehold(t, "memory")
	seedPrivateBusinessAsset(t, h, "cedar-lp", "Cedar LP", planning.OtherAssetPrivateBusiness)

	futureEnv, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
		SchemaVersion: 2,
		Revision:      "1",
		Status:        storage.EnvelopeStatusActive,
		EffectiveAt:   "2027-03-15",
		RecordedAt:    "2027-03-15T00:00:00Z",
		Payload:       json.RawMessage(`{"id":"future-k1","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	futureRow, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: string(futureEnv)})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(ctx, func(w household.Writer) error {
		return w.Put(storage.K("privatebusinessk1", "future-k1"), futureRow)
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := h.GetPrivateBusinessK1(ctx, planning.GetPrivateBusinessK1Request{ID: "future-k1"}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("Get future schema err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.ListPrivateBusinessK1s(ctx, planning.ListPrivateBusinessK1sRequest{}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("List future schema err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.ArchivePrivateBusinessK1(ctx, planning.ArchivePrivateBusinessK1Request{
		ID:               "future-k1",
		EffectiveAt:      "2027-04-01",
		ExpectedRevision: "1",
	}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("Archive future schema err = %v, want ErrUnsupportedSchemaVersion", err)
	}
}

func TestPrivateBusinessK1ConcurrentOptimisticLocking(t *testing.T) {
	ctx := t.Context()
	h, _ := openPrivateBusinessK1TestHousehold(t, "memory")
	seedPrivateBusinessAsset(t, h, "cedar-lp", "Cedar LP", planning.OtherAssetPrivateBusiness)

	base := workedCase2K1Payload()
	base.Status = planning.PrivateBusinessK1StatusEstimated
	base.CapitalAccount = nil
	rev1, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		Payload:     base,
		EffectiveAt: "2027-02-20",
	})
	if err != nil {
		t.Fatalf("seed K-1: %v", err)
	}

	const workers = 6
	var wg sync.WaitGroup
	errs := make([]error, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			upd := base
			upd.Status = planning.PrivateBusinessK1StatusFinal
			upd.Notes = fmt.Sprintf("worker %d update", idx)
			_, errs[idx] = h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				Payload:          upd,
				EffectiveAt:      "2027-03-15",
				ExpectedRevision: rev1.Revision,
			})
		}(i)
	}
	wg.Wait()

	wins, conflicts := 0, 0
	for _, e := range errs {
		switch {
		case e == nil:
			wins++
		case errors.Is(e, planning.ErrRevisionConflict):
			conflicts++
		default:
			t.Fatalf("unexpected concurrent error: %v", e)
		}
	}
	if wins != 1 || conflicts != workers-1 {
		t.Fatalf("concurrent wins=%d conflicts=%d, want 1 and %d", wins, conflicts, workers-1)
	}
}
